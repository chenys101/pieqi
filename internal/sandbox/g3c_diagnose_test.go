package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeG3CProbe struct {
	policyEnabled bool
	policyErr     error
	saclByPath    map[string]bool
	saclErr       error
	prepareErr    error
	triggerErr    error
	triggerCalls  int
	count         int
	countErr      error
	countStart    time.Time
	countEnd      time.Time
	cleanupCalled bool
}

func (f *fakeG3CProbe) PolicyFailureEnabled(policy, subcategory string) (bool, error) {
	return f.policyEnabled, f.policyErr
}

func (f *fakeG3CProbe) SACLFailureAuditConfigured(path string) (bool, error) {
	if f.saclErr != nil {
		return false, f.saclErr
	}
	if f.saclByPath != nil {
		if v, ok := f.saclByPath[path]; ok {
			return v, nil
		}
	}
	return false, nil
}

func (f *fakeG3CProbe) PrepareProbeFile(dir string) (string, func(), error) {
	if f.prepareErr != nil {
		return "", nil, f.prepareErr
	}
	return filepath.Join(dir, "probe.tmp"), func() { f.cleanupCalled = true }, nil
}

func (f *fakeG3CProbe) TriggerDeniedOpen(string) error {
	f.triggerCalls++
	return f.triggerErr
}

func (f *fakeG3CProbe) Count4656Failure(start, end time.Time) (int, error) {
	f.countStart = start
	f.countEnd = end
	return f.count, f.countErr
}

func TestClassifyG3CCoverage_Mapping(t *testing.T) {
	base := G3CDiagnosticObservation{PolicyEnabled: true, SaclConfigured: true, Attempts: 3, ObservedEvents: 2}
	cases := []struct {
		name       string
		mod        func(o *G3CDiagnosticObservation)
		wantStatus G3CCoverageStatus
		wantSkip   string
		wantSample int
		wantCover  int
	}{
		{
			name:       "covered_events_within_attempts",
			mod:        func(o *G3CDiagnosticObservation) {},
			wantStatus: G3CCoverageStatusCovered,
			wantSample: 3,
			wantCover:  2,
		},
		{
			name:       "covered_events_capped_at_sample",
			mod:        func(o *G3CDiagnosticObservation) { o.ObservedEvents = 9 },
			wantStatus: G3CCoverageStatusCovered,
			wantSample: 3,
			wantCover:  3,
		},
		{
			name:       "not_covered_zero_events",
			mod:        func(o *G3CDiagnosticObservation) { o.ObservedEvents = 0 },
			wantStatus: G3CCoverageStatusNotCovered,
			wantSample: 3,
			wantCover:  0,
		},
		{
			name:       "not_covered_negative_events_clamped",
			mod:        func(o *G3CDiagnosticObservation) { o.ObservedEvents = -1 },
			wantStatus: G3CCoverageStatusNotCovered,
			wantSample: 3,
			wantCover:  0,
		},
		{
			name:       "skipped_policy_disabled",
			mod:        func(o *G3CDiagnosticObservation) { o.PolicyEnabled = false },
			wantStatus: G3CCoverageStatusSkipped,
			wantSkip:   G3CSkipAuditPolicyDisabled,
		},
		{
			name:       "skipped_sacl_not_configured",
			mod:        func(o *G3CDiagnosticObservation) { o.SaclConfigured = false },
			wantStatus: G3CCoverageStatusSkipped,
			wantSkip:   G3CSkipSACLNotConfigured,
		},
		{
			name: "skipped_no_probe_attempted",
			mod: func(o *G3CDiagnosticObservation) {
				o.Attempts = 0
			},
			wantStatus: G3CCoverageStatusSkipped,
			wantSkip:   G3CSkipNoProbeAttempted,
		},
		{
			name:       "error_takes_precedence",
			mod:        func(o *G3CDiagnosticObservation) { o.ErrorCode = G3CErrorSecurityLogUnreadable },
			wantStatus: G3CCoverageStatusError,
			wantSkip:   G3CErrorSecurityLogUnreadable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs := base
			tc.mod(&obs)
			in := ClassifyG3CCoverage(obs)
			if in.Status != tc.wantStatus {
				t.Fatalf("status=%q want %q", in.Status, tc.wantStatus)
			}
			if in.SkipReason != tc.wantSkip {
				t.Fatalf("skip=%q want %q", in.SkipReason, tc.wantSkip)
			}
			if in.SampleCount != tc.wantSample || in.CoveredCount != tc.wantCover {
				t.Fatalf("sample/covered=%d/%d want %d/%d", in.SampleCount, in.CoveredCount, tc.wantSample, tc.wantCover)
			}
		})
	}
}

func TestRunG3CDiagnostic_Flows(t *testing.T) {
	probeDir := t.TempDir()

	covered := &fakeG3CProbe{
		policyEnabled: true,
		saclByPath:    map[string]bool{probeDir: true, filepath.Join(probeDir, "probe.tmp"): true},
		count:         2,
	}
	obs := runG3CDiagnosticWith(context.Background(), covered, G3CDiagnosticOptions{ProbeDir: probeDir, Samples: 3, Settle: 0})
	if obs.ErrorCode != "" || obs.Attempts != 3 || covered.triggerCalls != 3 || obs.ObservedEvents != 2 {
		t.Fatalf("covered obs=%+v calls=%d", obs, covered.triggerCalls)
	}
	if !covered.cleanupCalled {
		t.Fatal("probe cleanup not called")
	}
	if covered.countEnd.Before(covered.countStart) {
		t.Fatalf("bad count window %v..%v", covered.countStart, covered.countEnd)
	}

	policyOff := &fakeG3CProbe{policyEnabled: false}
	obs = runG3CDiagnosticWith(context.Background(), policyOff, G3CDiagnosticOptions{ProbeDir: probeDir})
	if obs.PolicyEnabled || obs.ErrorCode != "" || policyOff.triggerCalls != 0 {
		t.Fatalf("policyOff obs=%+v calls=%d", obs, policyOff.triggerCalls)
	}
	if in := ClassifyG3CCoverage(obs); in.Status != G3CCoverageStatusSkipped || in.SkipReason != G3CSkipAuditPolicyDisabled {
		t.Fatalf("policyOff classify=%+v", in)
	}

	noSACL := &fakeG3CProbe{policyEnabled: true, saclByPath: map[string]bool{probeDir: false}}
	obs = runG3CDiagnosticWith(context.Background(), noSACL, G3CDiagnosticOptions{ProbeDir: probeDir})
	if obs.ErrorCode != "" || obs.SaclConfigured || noSACL.triggerCalls != 0 {
		t.Fatalf("noSACL obs=%+v calls=%d", obs, noSACL.triggerCalls)
	}

	// 目录有 SACL 但探针文件未继承到 → skipped sacl_not_configured（不触发）。
	notInherited := &fakeG3CProbe{
		policyEnabled: true,
		saclByPath:    map[string]bool{probeDir: true, filepath.Join(probeDir, "probe.tmp"): false},
	}
	obs = runG3CDiagnosticWith(context.Background(), notInherited, G3CDiagnosticOptions{ProbeDir: probeDir})
	if obs.ErrorCode != "" || obs.SaclConfigured || notInherited.triggerCalls != 0 {
		t.Fatalf("notInherited obs=%+v calls=%d", obs, notInherited.triggerCalls)
	}
	if in := ClassifyG3CCoverage(obs); in.Status != G3CCoverageStatusSkipped || in.SkipReason != G3CSkipSACLNotConfigured {
		t.Fatalf("notInherited classify=%+v", in)
	}

	// 探针未被拒 → error probe_not_denied。
	notDenied := &fakeG3CProbe{
		policyEnabled: true,
		saclByPath:    map[string]bool{probeDir: true, filepath.Join(probeDir, "probe.tmp"): true},
		triggerErr:    errors.New("open succeeded"),
	}
	obs = runG3CDiagnosticWith(context.Background(), notDenied, G3CDiagnosticOptions{ProbeDir: probeDir})
	if obs.ErrorCode != G3CErrorProbeNotDenied {
		t.Fatalf("notDenied obs=%+v", obs)
	}

	// 事件日志不可读 → error security_log_unreadable（不是 not_covered）。
	logDenied := &fakeG3CProbe{
		policyEnabled: true,
		saclByPath:    map[string]bool{probeDir: true, filepath.Join(probeDir, "probe.tmp"): true},
		countErr:      errors.New("access denied"),
	}
	obs = runG3CDiagnosticWith(context.Background(), logDenied, G3CDiagnosticOptions{ProbeDir: probeDir})
	if obs.ErrorCode != G3CErrorSecurityLogUnreadable {
		t.Fatalf("logDenied obs=%+v", obs)
	}

	// 0 条 4656 → not_covered。
	zero := &fakeG3CProbe{
		policyEnabled: true,
		saclByPath:    map[string]bool{probeDir: true, filepath.Join(probeDir, "probe.tmp"): true},
		count:         0,
	}
	obs = runG3CDiagnosticWith(context.Background(), zero, G3CDiagnosticOptions{ProbeDir: probeDir})
	if in := ClassifyG3CCoverage(obs); in.Status != G3CCoverageStatusNotCovered || in.SampleCount != G3CDefaultSamples || in.CoveredCount != 0 {
		t.Fatalf("zero classify=%+v obs=%+v", in, obs)
	}
}

func TestRunG3CDiagnostic_InputValidation(t *testing.T) {
	probe := &fakeG3CProbe{policyEnabled: true}
	if obs := runG3CDiagnosticWith(context.Background(), nil, G3CDiagnosticOptions{ProbeDir: t.TempDir()}); obs.ErrorCode != G3CErrorProbeUnavailable {
		t.Fatalf("nil probe obs=%+v", obs)
	}
	if obs := runG3CDiagnosticWith(context.Background(), probe, G3CDiagnosticOptions{}); obs.ErrorCode != G3CErrorProbeDirMissing {
		t.Fatalf("missing dir obs=%+v", obs)
	}
	missing := filepath.Join(t.TempDir(), "absent")
	if obs := runG3CDiagnosticWith(context.Background(), probe, G3CDiagnosticOptions{ProbeDir: missing}); obs.ErrorCode != G3CErrorProbeDirInvalid {
		t.Fatalf("invalid dir obs=%+v", obs)
	}
	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if obs := runG3CDiagnosticWith(context.Background(), probe, G3CDiagnosticOptions{ProbeDir: file}); obs.ErrorCode != G3CErrorProbeDirInvalid {
		t.Fatalf("non-dir obs=%+v", obs)
	}
	if obs := runG3CDiagnosticWith(context.Background(), &fakeG3CProbe{policyErr: errors.New("denied")}, G3CDiagnosticOptions{ProbeDir: t.TempDir()}); obs.ErrorCode != G3CErrorPolicyQueryFailed {
		t.Fatalf("policy err obs=%+v", obs)
	}
	if obs := runG3CDiagnosticWith(context.Background(), &fakeG3CProbe{policyEnabled: true, saclErr: errors.New("denied")}, G3CDiagnosticOptions{ProbeDir: t.TempDir()}); obs.ErrorCode != G3CErrorSACLQueryFailed {
		t.Fatalf("sacl err obs=%+v", obs)
	}
}

func TestACLHasFailedAccessAuditAce_NilSafe(t *testing.T) {
	if aclHasFailedAccessAuditAce(nil) {
		t.Fatal("nil acl must be false")
	}
}
