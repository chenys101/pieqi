package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func fixedClock(t time.Time) func() time.Time {
	var mu sync.Mutex
	cur := t
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func probeSpecFor(name, kind string, required bool) ProbeSpec {
	return ProbeSpec{Name: name, Category: CategoryACL, Kind: kind, Required: required}
}

func passProbe(name string, required bool) Probe {
	return NewFuncProbe(probeSpecFor(name, KindPositive, required), func(ctx context.Context) Outcome {
		return Outcome{Status: StatusPass, Evidence: "ok", Samples: []SampleSummary{{Name: name, Expected: "ok", Observed: "ok", Count: 1, OK: true}}}
	})
}

func failProbe(name string, required bool, reason string) Probe {
	return NewFuncProbe(probeSpecFor(name, KindPositive, required), func(ctx context.Context) Outcome {
		return Outcome{Status: StatusFail, ReasonCode: reason, Evidence: "failed"}
	})
}

func standardFakeProbes() []Probe {
	specs := map[string]ProbeSpec{}
	for _, s := range StandardProbeSpecs() {
		specs[s.Name] = s
	}
	pass := func(name string, source contract.DenialSource) Probe {
		s := specs[name]
		return NewFuncProbe(s, func(ctx context.Context) Outcome {
			return Outcome{
				Status: StatusPass, Evidence: "fake pass", DenialSource: source,
				Samples: []SampleSummary{{Name: name, Expected: "ok", Observed: "ok", Count: 1, OK: true}},
			}
		})
	}
	return []Probe{
		pass(ProbeBackendAvailable, ""),
		pass(ProbeACLWorkReadAllowed, ""),
		pass(ProbeACLSecretReadDenied, contract.DenialSourceToolBestEffort),
		pass(ProbeACLOutsideWriteDenied, contract.DenialSourceToolBestEffort),
		pass(ProbeFSHelperReachable, ""),
		pass(ProbeControlPlaneReachable, ""),
		pass(ProbeHostSecretReadDenied, contract.DenialSourceToolBestEffort),
		pass(ProbeManagementIsolation, contract.DenialSourceToolBestEffort),
		pass(ProbeNetworkOutboundDenied, contract.DenialSourceToolBestEffort),
		pass(ProbeEnvNoHostCredentials, contract.DenialSourceToolBestEffort),
	}
}

func TestRun_PositiveNegativeAggregationHealthy(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	reg := NewRegistry()
	for _, p := range standardFakeProbes() {
		if err := reg.Register(p); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	requiredNames := []string{}
	for _, s := range StandardProbeSpecs() {
		if s.Required {
			requiredNames = append(requiredNames, s.Name)
		}
	}
	d, err := New(Config{
		Registry: reg, RequiredChecks: requiredNames, Now: clk.Now,
		Backend: "srt-win", BackendVersion: "0.0.1",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rep, err := d.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Health != HealthHealthy {
		t.Fatalf("health = %q, want healthy: %+v", rep.Health, rep.Summary)
	}
	if rep.Summary.Total != 10 || rep.Summary.Passed != 10 || rep.Summary.Failed != 0 || rep.Summary.RequiredFailed != 0 {
		t.Fatalf("summary = %+v", rep.Summary)
	}
	if rep.DoctorVersion != DoctorVersion || rep.ContractVersion != contract.ContractVersion || rep.BackendVersion != "0.0.1" {
		t.Fatalf("versions = %+v", rep)
	}
	if !rep.CheckedAt.Equal(clk.Now()) || rep.ReportID == "" {
		t.Fatalf("checked_at/report_id = %v %q", rep.CheckedAt, rep.ReportID)
	}
	for _, c := range rep.Checks {
		if c.Name == ProbeNetworkOutboundDenied {
			if !c.BestEffort || c.DenialSource != contract.DenialSourceToolBestEffort {
				t.Fatalf("network probe must be tool_best_effort: %+v", c)
			}
			if c.DenialSource.IsAuthoritativeOS() {
				t.Fatalf("network probe must not claim authoritative OS source")
			}
		}
		if c.Name == ProbeACLSecretReadDenied && c.DenialSource != contract.DenialSourceToolBestEffort {
			t.Fatalf("acl deny source = %q", c.DenialSource)
		}
	}
	// Missing listener config is an explicit warning, not a silent pass.
	if rep.HighestWarningSeverity != SeverityWarning || len(rep.Warnings) == 0 ||
		rep.Warnings[0].Code != WarnListenerConfigMissing {
		t.Fatalf("listener warnings = %+v", rep.Warnings)
	}
}

func TestRun_FailurePartialHealthStates(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		probes  []Probe
		req     []string
		want    string
		checks  int
		passed  int
		failed  int
		skipped int
		reqFail int
	}{
		{
			name:   "required+optional pass healthy",
			probes: []Probe{passProbe("a.req", true), passProbe("b.opt", false)},
			want:   HealthHealthy, checks: 2, passed: 2,
		},
		{
			name:   "optional fail degrades",
			probes: []Probe{passProbe("a.req", true), failProbe("b.opt", false, "opt_fail")},
			want:   HealthDegraded, checks: 2, passed: 1, failed: 1,
		},
		{
			name:   "required fail unhealthy",
			probes: []Probe{passProbe("a.req", true), failProbe("b.req", true, "req_fail")},
			want:   HealthUnhealthy, checks: 2, passed: 1, failed: 1, reqFail: 1,
		},
		{
			name: "required skipped unhealthy",
			probes: []Probe{passProbe("a.req", true), NewFuncProbe(probeSpecFor("b.req", KindPositive, true), func(context.Context) Outcome {
				return Outcome{Status: StatusSkipped}
			})},
			want: HealthUnhealthy, checks: 2, passed: 1, skipped: 1, reqFail: 1,
		},
		{
			name: "optional skipped healthy",
			probes: []Probe{passProbe("a.req", true), NewFuncProbe(probeSpecFor("b.opt", KindPositive, false), func(context.Context) Outcome {
				return Outcome{Status: StatusSkipped}
			})},
			want: HealthHealthy, checks: 2, passed: 1, skipped: 1,
		},
		{
			name:   "no probes unhealthy",
			probes: nil,
			want:   HealthUnhealthy, checks: 0,
		},
		{
			name:   "missing required probe unhealthy",
			probes: []Probe{passProbe("a.req", true)},
			req:    []string{"a.req", "missing.req"},
			want:   HealthUnhealthy, checks: 2, passed: 1, failed: 1, reqFail: 1,
		},
		{
			name: "invalid status fails",
			probes: []Probe{NewFuncProbe(probeSpecFor("a.req", KindPositive, true), func(context.Context) Outcome {
				return Outcome{Status: "bogus"}
			})},
			want: HealthUnhealthy, checks: 1, failed: 1, reqFail: 1,
		},
		{
			name: "panic probe fails",
			probes: []Probe{NewFuncProbe(probeSpecFor("a.req", KindPositive, true), func(context.Context) Outcome {
				panic("boom")
			})},
			want: HealthUnhealthy, checks: 1, failed: 1, reqFail: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewRegistry()
			for _, p := range tc.probes {
				if err := reg.Register(p); err != nil {
					t.Fatalf("register: %v", err)
				}
			}
			d, err := New(Config{Registry: reg, RequiredChecks: tc.req, Now: fixedClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			rep, err := d.Run(ctx)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if rep.Health != tc.want {
				t.Fatalf("health = %q, want %q (summary=%+v)", rep.Health, tc.want, rep.Summary)
			}
			if len(rep.Checks) != tc.checks || rep.Summary.Passed != tc.passed ||
				rep.Summary.Failed != tc.failed || rep.Summary.Skipped != tc.skipped ||
				rep.Summary.RequiredFailed != tc.reqFail {
				t.Fatalf("counts = checks:%d summary:%+v", len(rep.Checks), rep.Summary)
			}
			if tc.name == "missing required probe unhealthy" {
				found := false
				for _, c := range rep.Checks {
					if c.Name == "missing.req" && c.Status == StatusFail && c.ReasonCode == "probe_missing" {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing required check not reported: %+v", rep.Checks)
				}
			}
		})
	}
}

func TestRun_TimeoutCancelAndConcurrency(t *testing.T) {
	t.Run("timeout partial failure", func(t *testing.T) {
		fast := passProbe("fast", true)
		slowSpec := probeSpecFor("slow", KindPositive, true)
		slowSpec.Timeout = 25 * time.Millisecond
		slow := NewFuncProbe(slowSpec, func(ctx context.Context) Outcome {
			select {
			case <-time.After(2 * time.Second):
				return Outcome{Status: StatusPass}
			case <-ctx.Done():
				return Outcome{Status: StatusFail}
			}
		})
		reg := NewRegistry().MustRegister(fast, slow)
		d, err := New(Config{Registry: reg, Now: fixedClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		rep, err := d.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("timeout not enforced promptly: %s", time.Since(start))
		}
		if rep.Health != HealthUnhealthy || rep.Summary.Failed != 1 || rep.Summary.Passed != 1 {
			t.Fatalf("report = %+v", rep)
		}
		for _, c := range rep.Checks {
			if c.Name == "slow" && (c.Status != StatusFail || c.ReasonCode != "probe_timeout") {
				t.Fatalf("slow check = %+v", c)
			}
		}
	})

	t.Run("context cancel marks canceled and returns error", func(t *testing.T) {
		started := make(chan struct{})
		block := NewFuncProbe(probeSpecFor("block", KindPositive, true), func(ctx context.Context) Outcome {
			close(started)
			<-ctx.Done()
			return Outcome{Status: StatusFail}
		})
		reg := NewRegistry().MustRegister(block)
		clk := &testClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		d, err := New(Config{Registry: reg, Now: clk.Now})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-started
			cancel()
		}()
		rep, err := d.Run(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
		if !rep.Canceled || rep.Health != HealthUnhealthy {
			t.Fatalf("report = %+v", rep)
		}
		found := false
		for _, c := range rep.Checks {
			if c.Name == "block" && c.ReasonCode == "probe_canceled" {
				found = true
			}
		}
		if !found {
			t.Fatalf("canceled check missing: %+v", rep.Checks)
		}
	})

	t.Run("probes run concurrently", func(t *testing.T) {
		var started int32
		release := make(chan struct{})
		entered := make(chan struct{}, 2)
		mk := func(name string) Probe {
			return NewFuncProbe(probeSpecFor(name, KindPositive, true), func(ctx context.Context) Outcome {
				if atomic.AddInt32(&started, 1) == 2 {
					close(release)
				}
				entered <- struct{}{}
				select {
				case <-release:
					return Outcome{Status: StatusPass}
				case <-ctx.Done():
					return Outcome{Status: StatusFail}
				}
			})
		}
		reg := NewRegistry().MustRegister(mk("p1"), mk("p2"))
		d, err := New(Config{Registry: reg, Now: fixedClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		rep, err := d.Run(ctx)
		if err != nil || rep.Health != HealthHealthy {
			t.Fatalf("concurrent run failed: err=%v rep=%+v", err, rep)
		}
	})
}

func TestRegistryAndOutcomeValidationRejectsFakeSources(t *testing.T) {
	// Registration-time rejections.
	badSpecs := []ProbeSpec{
		{Name: "", Kind: KindPositive},
		{Name: "bad name", Kind: KindPositive},
		{Name: "x", Kind: "unknown"},
		{Name: "x", Kind: KindPositive, BestEffort: true}, // must declare tool_best_effort
		{Name: "x", Kind: KindPositive, DenialSource: contract.DenialSourceToolBestEffort, BestEffort: true, Capability: "unknown:cap"},
		{Name: "x", Kind: KindACLDeny, DenialSource: contract.DenialSourceWindowsAudit},
		{Name: "x", Kind: KindPositive, DenialSource: contract.DenialSourceWindowsWFPAuditForbidden},
		{Name: "x", Kind: KindPositive, Timeout: -time.Second},
	}
	for i, spec := range badSpecs {
		if err := NewRegistry().Register(NewFuncProbe(spec, func(context.Context) Outcome {
			return Outcome{Status: StatusPass}
		})); err == nil {
			t.Fatalf("bad spec[%d] accepted: %+v", i, spec)
		}
	}
	reg := NewRegistry().MustRegister(passProbe("a", true))
	if err := reg.Register(passProbe("a", true)); !errors.Is(err, ErrDuplicateProbe) {
		t.Fatalf("duplicate err = %v", err)
	}
	if err := reg.Register(nil); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("nil probe err = %v", err)
	}
	if err := reg.Register(passProbe("a", true)); err == nil {
		t.Fatal("duplicate should fail")
	}

	// Runtime outcomes attempting fake evidence must fail.
	runtimeCases := []struct {
		name       string
		spec       ProbeSpec
		out        Outcome
		wantReason string
	}{
		{
			name:       "outcome windows_wfp_audit",
			spec:       ProbeSpec{Name: "p", Kind: KindNegative, Required: true, DenialSource: contract.DenialSourceToolBestEffort, BestEffort: true},
			out:        Outcome{Status: StatusPass, DenialSource: contract.DenialSourceWindowsWFPAuditForbidden},
			wantReason: "invalid_denial_source",
		},
		{
			name:       "acl deny claims windows_audit",
			spec:       ProbeSpec{Name: "p", Kind: KindACLDeny, Required: true},
			out:        Outcome{Status: StatusPass, DenialSource: contract.DenialSourceWindowsAudit},
			wantReason: "invalid_denial_source",
		},
		{
			name:       "best_effort claims policy",
			spec:       ProbeSpec{Name: "p", Kind: KindNegative, Required: true, BestEffort: true, DenialSource: contract.DenialSourceToolBestEffort},
			out:        Outcome{Status: StatusPass, DenialSource: contract.DenialSourcePolicy},
			wantReason: "best_effort_source_required",
		},
	}
	for _, tc := range runtimeCases {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewRegistry().MustRegister(NewFuncProbe(tc.spec, func(context.Context) Outcome { return tc.out }))
			d, err := New(Config{Registry: reg, Now: fixedClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
			if err != nil {
				t.Fatal(err)
			}
			rep, err := d.Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if rep.Health != HealthUnhealthy || len(rep.Checks) != 1 || rep.Checks[0].Status != StatusFail ||
				rep.Checks[0].ReasonCode != tc.wantReason {
				t.Fatalf("check = %+v", rep.Checks)
			}
			b, _ := json.Marshal(rep)
			if strings.Contains(string(b), string(contract.DenialSourceWindowsWFPAuditForbidden)) {
				t.Fatalf("forbidden source leaked into report: %s", b)
			}
		})
	}
}
