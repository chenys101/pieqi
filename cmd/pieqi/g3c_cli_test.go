package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/sandbox"
)

func writeG3CTestConfig(t *testing.T, dir string, enabled bool) string {
	t.Helper()
	val := "false"
	if enabled {
		val = "true"
	}
	cfg := "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: " + val + "\n"
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func withG3CFakeDiagnostic(t *testing.T, fn func(context.Context, sandbox.G3CDiagnosticOptions) sandbox.G3CDiagnosticObservation) {
	t.Helper()
	orig := g3cHostDiagnostic
	g3cHostDiagnostic = fn
	t.Cleanup(func() { g3cHostDiagnostic = orig })
}

func TestSandboxG3CDiagnose_DisabledWritesNothing(t *testing.T) {
	base := t.TempDir()
	cfgPath := writeG3CTestConfig(t, base, false)
	dataRoot := filepath.Join(base, "data")
	probeDir := filepath.Join(base, "g3c-isolated-probe-dir-7f3a")
	for _, d := range []string{dataRoot, probeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	called := false
	withG3CFakeDiagnostic(t, func(context.Context, sandbox.G3CDiagnosticOptions) sandbox.G3CDiagnosticObservation {
		called = true
		return sandbox.G3CDiagnosticObservation{}
	})

	var out, errOut bytes.Buffer
	code := runSandboxWith([]string{"g3c", "diagnose", "--config", cfgPath, "--data-root", dataRoot, "--probe-dir", probeDir, "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
	if called {
		t.Fatal("disabled g3c_audit must not run host diagnostic")
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("disabled g3c_audit must not create audit dir: %v", err)
	}
	var res g3cDiagnoseOutput
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out.String())
	}
	if res.Enabled || res.AuditWritten {
		t.Fatalf("res=%+v", res)
	}
}

func TestSandboxG3CDiagnose_EnabledCoveredRecordsEvent(t *testing.T) {
	base := t.TempDir()
	cfgPath := writeG3CTestConfig(t, base, true)
	dataRoot := filepath.Join(base, "data")
	probeDir := filepath.Join(base, "g3c-isolated-probe-dir-7f3a")
	for _, d := range []string{dataRoot, probeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gotOpts := sandbox.G3CDiagnosticOptions{}
	withG3CFakeDiagnostic(t, func(_ context.Context, opts sandbox.G3CDiagnosticOptions) sandbox.G3CDiagnosticObservation {
		gotOpts = opts
		return sandbox.G3CDiagnosticObservation{
			PolicyEnabled: true, SaclConfigured: true, Attempts: 3, ObservedEvents: 2,
		}
	})

	var out, errOut bytes.Buffer
	code := runSandboxWith([]string{
		"g3c", "diagnose", "--config", cfgPath, "--data-root", dataRoot,
		"--probe-dir", probeDir, "--samples", "3", "--settle", "0s", "--task-id", "task-g3c-1", "--json",
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
	if gotOpts.ProbeDir != probeDir || gotOpts.Samples != 3 {
		t.Fatalf("opts=%+v", gotOpts)
	}
	var res g3cDiagnoseOutput
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out.String())
	}
	if !res.Enabled || !res.Recorded || !res.AuditWritten || res.Status != string(sandbox.G3CCoverageStatusCovered) {
		t.Fatalf("res=%+v", res)
	}
	if res.Stats.Total != 1 || res.Stats.Covered != 1 || res.Stats.SampleCount != 3 || res.Stats.CoveredSampleCount != 2 {
		t.Fatalf("stats=%+v", res.Stats)
	}
	if res.RecorderHealth.Failures != 0 || res.StoreHealth.WriteFailures != 0 || res.StoreHealth.Dropped != 0 {
		t.Fatalf("health recorder=%+v store=%+v", res.RecorderHealth, res.StoreHealth)
	}
	if strings.Contains(out.String(), probeDir) || strings.Contains(out.String(), strings.ReplaceAll(probeDir, "\\", "\\\\")) {
		t.Fatalf("output must not leak probe dir plaintext: %s", out.String())
	}

	// 重新打开隔离审计库核对记录字段与脱敏。
	store, err := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: filepath.Join(dataRoot, "sandbox", "audit")})
	if err != nil {
		t.Fatalf("reopen audit store: %v", err)
	}
	defer func() { _ = store.Close() }()
	page, err := store.Query(sandbox.AuditQuery{TaskID: "task-g3c-1", EventType: sandbox.AuditEventTypeG3CCoverage, Limit: 10})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(page.Events) != 1 {
		t.Fatalf("events=%d", len(page.Events))
	}
	rec := page.Events[0]
	if rec.EventType != sandbox.AuditEventTypeG3CCoverage || rec.ReasonCode != "g3c_coverage_covered" {
		t.Fatalf("rec=%+v", rec)
	}
	if rec.SourceChannel != "g3c_optin" || rec.Operation != "g3c_coverage" || rec.Verdict != "observe" {
		t.Fatalf("rec=%+v", rec)
	}
	if rec.ParserVersion != sandbox.G3CCoverageVersion || rec.Backend != "host" || rec.Resource != "" {
		t.Fatalf("rec=%+v", rec)
	}
	if rec.Payload["g3c_status"] != "covered" || rec.Payload["g3c_authoritative_os"] != false ||
		rec.Payload["g3c_event_id"] != float64(4656) || rec.Payload["g3c_coverage_version"] != sandbox.G3CCoverageVersion {
		t.Fatalf("payload=%+v", rec.Payload)
	}
	raw, _ := json.Marshal(rec.Payload)
	rawStr := string(raw)
	if strings.Contains(rawStr, probeDir) || strings.Contains(rawStr, filepath.Base(probeDir)) {
		t.Fatalf("payload must not contain probe dir plaintext: %s", rawStr)
	}
	if strings.Contains(rec.SourceChannel, "windows_") {
		t.Fatalf("g3c record must not fake OS source: %+v", rec)
	}
}

func TestSandboxG3CDiagnose_EnabledRequiresExplicitIsolation(t *testing.T) {
	base := t.TempDir()
	cfgPath := writeG3CTestConfig(t, base, true)
	probeDir := filepath.Join(base, "g3c-isolated-probe-dir-7f3a")
	if err := os.MkdirAll(probeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	withG3CFakeDiagnostic(t, func(context.Context, sandbox.G3CDiagnosticOptions) sandbox.G3CDiagnosticObservation {
		t.Fatal("host diagnostic must not run without explicit --data-root")
		return sandbox.G3CDiagnosticObservation{}
	})
	var out, errOut bytes.Buffer
	code := runSandboxWith([]string{"g3c", "diagnose", "--config", cfgPath, "--probe-dir", probeDir}, &out, &errOut)
	if code != 2 {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
	// 缺少 --probe-dir 同样拒绝。
	code = runSandboxWith([]string{"g3c", "diagnose", "--config", cfgPath, "--data-root", base}, &out, &errOut)
	if code != 2 {
		t.Fatalf("missing probe-dir code=%d", code)
	}
}

func TestSandboxG3CDiagnose_ErrorStatusRecorded(t *testing.T) {
	base := t.TempDir()
	cfgPath := writeG3CTestConfig(t, base, true)
	dataRoot := filepath.Join(base, "data")
	probeDir := filepath.Join(base, "g3c-isolated-probe-dir-7f3a")
	for _, d := range []string{dataRoot, probeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	withG3CFakeDiagnostic(t, func(context.Context, sandbox.G3CDiagnosticOptions) sandbox.G3CDiagnosticObservation {
		return sandbox.G3CDiagnosticObservation{
			PolicyEnabled: true, SaclConfigured: true, Attempts: 3,
			ErrorCode: sandbox.G3CErrorSecurityLogUnreadable,
		}
	})
	var out, errOut bytes.Buffer
	code := runSandboxWith([]string{"g3c", "diagnose", "--config", cfgPath, "--data-root", dataRoot, "--probe-dir", probeDir, "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
	var res g3cDiagnoseOutput
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out.String())
	}
	if res.Status != string(sandbox.G3CCoverageStatusError) || res.SkipReason != sandbox.G3CErrorSecurityLogUnreadable || !res.Recorded {
		t.Fatalf("res=%+v", res)
	}
	if res.Stats.Total != 1 || res.Stats.Error != 1 {
		t.Fatalf("stats=%+v", res.Stats)
	}
}

func TestSandboxG3C_UnknownActionUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runSandboxWith([]string{"g3c"}, &out, &errOut); code != 2 {
		t.Fatalf("code=%d", code)
	}
	if code := runSandboxWith([]string{"g3c", "bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("code=%d", code)
	}
}
