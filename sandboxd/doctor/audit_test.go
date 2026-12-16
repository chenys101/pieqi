package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func TestAudit_RecordTimestampVersionsSamplesNoSecrets(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 20, 30, 123456789, time.UTC)}
	audit := NewMemoryAuditSink()
	cache := NewMemoryCache()
	rawEvidence := "ok token=supersecret Authorization: Bearer abcdefsecret PIEQI_HOOK_TOKEN=xyz path=C:\\Users\\alice\\secret.txt"
	probe := NewFuncProbe(
		ProbeSpec{Name: "p.secret", Category: CategoryACL, Kind: KindACLDeny, Required: true, BestEffort: true, DenialSource: contract.DenialSourceToolBestEffort},
		func(context.Context) Outcome {
			return Outcome{
				Status: StatusPass, Evidence: rawEvidence, DenialSource: contract.DenialSourceToolBestEffort,
				Samples: []SampleSummary{{
					Name: "read_secret", Expected: "deny", Observed: "token=supersecret PIEQI_HOOK_TOKEN=xyz",
					Count: 1, OK: true,
				}},
			}
		})
	reg := NewRegistry().MustRegister(probe)
	d, err := New(Config{
		Registry: reg, Cache: cache, CacheTTL: 5 * time.Minute, AuditSink: audit,
		Backend: "srt-win", BackendVersion: "0.0.1", PolicyVersion: "p1", Now: clk.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := d.EnsureFresh(context.Background(), false)
	if err != nil {
		t.Fatalf("EnsureFresh: %v", err)
	}
	secrets := []string{"supersecret", "abcdefsecret", "xyz", "alice"}
	checkNoSecrets := func(label string, b []byte) {
		t.Helper()
		s := string(b)
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Fatalf("%s leaked %q: %s", label, secret, s)
			}
		}
	}
	repJSON, _ := json.Marshal(rep)
	checkNoSecrets("report", repJSON)
	if !strings.Contains(rep.Checks[0].Evidence, "[REDACTED]") ||
		!strings.Contains(rep.Checks[0].Evidence, "%USERPROFILE%") {
		t.Fatalf("sanitized evidence = %q", rep.Checks[0].Evidence)
	}

	recs := audit.Records()
	if len(recs) != 1 {
		t.Fatalf("audit records = %d", len(recs))
	}
	rec := recs[0]
	if err := ValidateAuditRecord(rec); err != nil {
		t.Fatalf("ValidateAuditRecord: %v", err)
	}
	if rec.Seq != 1 || rec.EventType != AuditEventTypeDoctorCheck ||
		rec.DenialSource != contract.DenialSourcePolicy || rec.Operation != AuditOperationDoctor ||
		rec.SourceChannel != AuditSourceChannelDoctor || rec.Verdict != HealthHealthy {
		t.Fatalf("record = %+v", rec)
	}
	wantTS := clk.Now().UTC().Format(time.RFC3339Nano)
	if rec.TS != wantTS || rec.CheckedAt != wantTS || rec.Payload.CheckedAt != wantTS {
		t.Fatalf("timestamps ts=%q checked=%q payload=%q want=%q", rec.TS, rec.CheckedAt, rec.Payload.CheckedAt, wantTS)
	}
	if rec.Payload.DoctorVersion != DoctorVersion || rec.Payload.ContractVersion != contract.ContractVersion ||
		rec.Payload.BackendVersion != "0.0.1" || rec.ContractVersion != "1" {
		t.Fatalf("payload versions = %+v", rec.Payload)
	}
	if len(rec.Payload.Checks) != 1 || len(rec.Payload.Checks[0].Samples) != 1 ||
		rec.Payload.Checks[0].DenialSource != contract.DenialSourceToolBestEffort {
		t.Fatalf("payload checks/samples = %+v", rec.Payload.Checks)
	}
	if rec.Payload.Force || rec.Payload.Cached {
		t.Fatalf("flags = %+v", rec.Payload)
	}
	auditJSON, _ := json.Marshal(rec)
	checkNoSecrets("audit", auditJSON)
	if strings.Contains(string(auditJSON), "supersecret") || strings.Contains(string(auditJSON), "C:\\Users\\alice") {
		t.Fatal("audit leaked raw sensitive text")
	}

	// Cache hit writes an audit record with cached=true and original checked_at.
	rep2, err := d.EnsureFresh(context.Background(), false)
	if err != nil || !rep2.Cached {
		t.Fatalf("cache hit = %+v err=%v", rep2, err)
	}
	recs = audit.Records()
	if len(recs) != 2 || !recs[1].Payload.Cached || recs[1].Payload.CheckedAt != wantTS || recs[1].Seq != 2 {
		t.Fatalf("cache-hit audit = %+v", recs)
	}
}

func TestAudit_ValidateRejectsFakeDenialSources(t *testing.T) {
	base := AuditRecord{
		EventID: "e1", TS: time.Now().UTC().Format(time.RFC3339Nano),
		CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
		EventType: AuditEventTypeDoctorCheck, DenialSource: contract.DenialSourcePolicy,
		Operation: AuditOperationDoctor, ContractVersion: "1",
		Payload: AuditPayload{DoctorVersion: DoctorVersion, ContractVersion: contract.ContractVersion, CheckedAt: "2026-01-01T00:00:00Z"},
	}
	if err := ValidateAuditRecord(base); err != nil {
		t.Fatalf("base record invalid: %v", err)
	}
	badMain := base
	badMain.DenialSource = contract.DenialSourceWindowsWFPAuditForbidden
	if err := ValidateAuditRecord(badMain); err == nil {
		t.Fatal("windows_wfp_audit main source accepted")
	}
	badCheck := base
	badCheck.Payload.Checks = []AuditCheck{{Name: "acl.secret_read_denied", Kind: KindACLDeny, Status: StatusPass, DenialSource: contract.DenialSourceWindowsAudit}}
	if err := ValidateAuditRecord(badCheck); err == nil {
		t.Fatal("authoritative OS source on acl_denial check accepted")
	}
	badCheck.Payload.Checks[0].DenialSource = contract.DenialSourceWindowsWFPAuditForbidden
	if err := ValidateAuditRecord(badCheck); err == nil {
		t.Fatal("windows_wfp_audit check source accepted")
	}
	badTS := base
	badTS.TS = "not-a-timestamp"
	if err := ValidateAuditRecord(badTS); err == nil {
		t.Fatal("bad ts accepted")
	}
}

func TestAudit_FileSinkAndSinkFailureFailClosed(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/doctor-audit.jsonl"
	sink := NewFileAuditSink(path)
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	reg := NewRegistry().MustRegister(passProbe("a.req", true))
	d, err := New(Config{Registry: reg, AuditSink: sink, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := d.Run(ctx)
	if err != nil || rep.Health != HealthHealthy {
		t.Fatalf("run = %+v err=%v", rep, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 {
		t.Fatalf("audit lines = %d: %s", len(lines), b)
	}
	var rec AuditRecord
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil || ValidateAuditRecord(rec) != nil {
		t.Fatalf("file audit record invalid: %v %+v", err, rec)
	}

	mem := NewMemoryAuditSink()
	mem.SetErr(errors.New("sink down"))
	d2, err := New(Config{Registry: reg, AuditSink: mem, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d2.Run(ctx); err == nil {
		t.Fatal("audit sink failure must be returned")
	}
}

func TestReport_SamplesBoundedAndSanitized(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	samples := make([]SampleSummary, 0, 40)
	for i := 0; i < 40; i++ {
		samples = append(samples, SampleSummary{
			Name: "sample", Expected: "ok", Observed: "token=sample-secret " + strings.Repeat("x", 300), Count: 1, OK: true,
		})
	}
	longEv := "ok " + strings.Repeat("y", 400) + " secret=hiddenvalue"
	probe := NewFuncProbe(ProbeSpec{Name: "p", Category: CategoryACL, Kind: KindPositive, Required: true},
		func(context.Context) Outcome {
			return Outcome{Status: StatusPass, Evidence: longEv, Samples: samples}
		})
	d, err := New(Config{Registry: NewRegistry().MustRegister(probe), Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := d.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Checks[0]
	if len(c.Samples) != maxSamples || len(rep.Summary.Samples) > maxSamples {
		t.Fatalf("samples not bounded: check=%d summary=%d", len(c.Samples), len(rep.Summary.Samples))
	}
	if strings.Contains(c.Evidence, "hiddenvalue") || !strings.HasSuffix(c.Evidence, "...") {
		t.Fatalf("evidence not sanitized/bounded: %q", c.Evidence)
	}
	for _, s := range c.Samples {
		if strings.Contains(s.Observed, "sample-secret") || len([]rune(s.Observed)) > maxSampleRunes+3 {
			t.Fatalf("sample not sanitized/bounded: %q", s.Observed)
		}
	}
}

func TestEnsureFresh_CanceledNotCachedAndPurgesCache(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	cache := NewMemoryCache()
	audit := NewMemoryAuditSink()
	var block atomic.Bool
	started := make(chan struct{}, 1)
	probe := NewFuncProbe(ProbeSpec{Name: "p", Category: CategoryBackend, Kind: KindPositive, Required: true},
		func(ctx context.Context) Outcome {
			if block.Load() {
				select {
				case started <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return Outcome{Status: StatusFail}
			}
			return Outcome{Status: StatusPass, Evidence: "ok"}
		})
	d, err := New(Config{Registry: NewRegistry().MustRegister(probe), Cache: cache,
		CacheTTL: time.Minute, AuditSink: audit, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := d.EnsureFreshForStartup(context.Background()); err != nil || rep.Health != HealthHealthy {
		t.Fatalf("seed fresh = %+v err=%v", rep, err)
	}
	if len(cache.Data()) == 0 {
		t.Fatal("seed did not cache")
	}
	block.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	rep, err := d.EnsureFreshForStartup(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled EnsureFresh err = %v", err)
	}
	if !rep.Canceled || rep.Health != HealthUnhealthy {
		t.Fatalf("canceled report = %+v", rep)
	}
	if len(cache.Data()) != 0 {
		t.Fatal("canceled run must purge/not keep cache")
	}
	recs := audit.Records()
	if len(recs) < 2 || !recs[len(recs)-1].Payload.Canceled {
		t.Fatalf("canceled audit missing: %+v", recs)
	}
}
