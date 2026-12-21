package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"pieqi/internal/sandbox"
)

type sandboxStatusFakeVerifier struct {
	mu    sync.Mutex
	calls int
	sha   string
	err   error
}

func (f *sandboxStatusFakeVerifier) Verify(path string) (sandbox.TrustedExec, error) {
	f.mu.Lock()
	f.calls++
	sha, err := f.sha, f.err
	f.mu.Unlock()
	if err != nil {
		return sandbox.TrustedExec{}, err
	}
	return sandbox.TrustedExec{Path: path, SHA256: sha}, nil
}

func (f *sandboxStatusFakeVerifier) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func sandboxStatusHealthyDeps(discoverCalls *int) (sandboxStatusDeps, *sandboxStatusFakeVerifier, *cmdFakeSrtWinResolver) {
	const sha = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	path := `C:\ProgramData\pqsrt\srt-win.exe`
	resolver := &cmdFakeSrtWinResolver{result: sandbox.ResolvedSrtWin{
		Path:    path,
		Source:  sandbox.SrtWinSourceRegistry,
		Version: "0.0.1",
		SHA256:  sha,
	}}
	verifier := &sandboxStatusFakeVerifier{sha: sha}
	deps := sandboxStatusDeps{
		Getenv:        mapGetenv(map[string]string{}),
		Resolver:      resolver,
		TrustVerifier: verifier,
		SIDDiscoverer: func(p string) (string, error) {
			if discoverCalls != nil {
				(*discoverCalls)++
			}
			if p != path {
				return "", &sandbox.SIDError{Code: sandbox.SIDCodeDiscoveryFailed, Reason: "unexpected path"}
			}
			return cmdDoctorTestSID, nil
		},
	}
	return deps, verifier, resolver
}

func runSandboxStatusCmd(t *testing.T, args []string, deps sandboxStatusDeps) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runSandboxStatusWith(args, &out, &errOut, deps)
	return code, out.String(), errOut.String()
}

func runSandboxDoctorCmd(t *testing.T, args []string, deps sandboxStatusDeps) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runSandboxDoctorWith(args, &out, &errOut, deps)
	return code, out.String(), errOut.String()
}

func TestSandboxStatusCLI_HealthyJSONAndText(t *testing.T) {
	deps, verifier, resolver := sandboxStatusHealthyDeps(nil)

	code, out, errOut := runSandboxStatusCmd(t, []string{"--json"}, deps)
	if code != 0 {
		t.Fatalf("status --json code=%d err=%s", code, errOut)
	}
	if resolver.Calls() != 1 || verifier.Calls() != 1 {
		t.Fatalf("resolver calls=%d verifier calls=%d", resolver.Calls(), verifier.Calls())
	}
	if strings.Contains(out, cmdDoctorTestSID) {
		t.Fatalf("status output leaked SID plaintext: %s", out)
	}
	var diag sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out), &diag); err != nil {
		t.Fatalf("status json: %v out=%s", err, out)
	}
	if !diag.Healthy || len(diag.ReasonCodes) != 0 {
		t.Fatalf("diag=%+v", diag)
	}
	if diag.Resolver.Status != sandboxCheckPass || diag.Resolver.Source != string(sandbox.SrtWinSourceRegistry) ||
		diag.Resolver.Path != `C:\ProgramData\pqsrt\srt-win.exe` || diag.Resolver.Version != "0.0.1" {
		t.Fatalf("resolver report=%+v", diag.Resolver)
	}
	if diag.Trust.Status != sandboxCheckPass || diag.Trust.SHA256 == "" {
		t.Fatalf("trust report=%+v", diag.Trust)
	}
	if diag.SID.Status != sandboxCheckPass || diag.SID.Source != "discovered" {
		t.Fatalf("sid report=%+v", diag.SID)
	}
	if len(diag.Checks) != 3 {
		t.Fatalf("checks=%+v", diag.Checks)
	}
	for _, c := range diag.Checks {
		if c.Status != sandboxCheckPass {
			t.Fatalf("check not pass: %+v", c)
		}
	}

	code, out, errOut = runSandboxStatusCmd(t, nil, deps)
	if code != 0 {
		t.Fatalf("status text code=%d err=%s", code, errOut)
	}
	for _, want := range []string{"SANDBOX_STATUS=1", "HEALTHY=true", "RESOLVER_SOURCE=registry", "TRUST_STATUS=PASS", "SID_STATUS=PASS", "SID_SOURCE=discovered"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status text missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, cmdDoctorTestSID) {
		t.Fatalf("status text leaked SID plaintext: %s", out)
	}
}

func TestSandboxDoctorCLI_HealthyAndUnhealthyExitCodes(t *testing.T) {
	deps, _, _ := sandboxStatusHealthyDeps(nil)
	code, out, errOut := runSandboxDoctorCmd(t, []string{"--json"}, deps)
	if code != 0 {
		t.Fatalf("doctor healthy code=%d err=%s", code, errOut)
	}
	var diag sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out), &diag); err != nil || !diag.Healthy {
		t.Fatalf("doctor healthy json err=%v diag=%+v", err, diag)
	}
	if strings.Contains(out, cmdDoctorTestSID) {
		t.Fatalf("doctor output leaked SID plaintext: %s", out)
	}

	code, out, errOut = runSandboxDoctorCmd(t, nil, deps)
	if code != 0 || !strings.Contains(out, "HEALTH=healthy") || !strings.Contains(out, "CHECK resolver PASS") {
		t.Fatalf("doctor text code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestSandboxDoctorCLI_ContractMissingAndIncomplete(t *testing.T) {
	cases := []struct {
		name     string
		code     string
		wantCode string
	}{
		{"contract missing", sandbox.ResolverCodeContractMissing, "srt_contract_missing"},
		{"contract incomplete", sandbox.ResolverCodeContractIncomplete, "srt_contract_incomplete"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			discoverCalls := 0
			deps, verifier, _ := sandboxStatusHealthyDeps(&discoverCalls)
			deps.Resolver = &cmdFakeSrtWinResolver{err: &sandbox.ResolverError{Code: tc.code, Reason: "injected"}}

			code, out, errOut := runSandboxDoctorCmd(t, []string{"--json"}, deps)
			if code != 1 {
				t.Fatalf("doctor code=%d want 1 err=%s", code, errOut)
			}
			if discoverCalls != 0 || verifier.Calls() != 0 {
				t.Fatalf("trust/sid must not run when resolver fails: discover=%d verify=%d", discoverCalls, verifier.Calls())
			}
			var diag sandboxDeploymentDiagnosis
			if err := json.Unmarshal([]byte(out), &diag); err != nil {
				t.Fatalf("doctor json: %v out=%s", err, out)
			}
			if diag.Healthy {
				t.Fatalf("contract failure marked healthy: %+v", diag)
			}
			if diag.Resolver.Status != sandboxCheckFail || diag.Resolver.ReasonCode != tc.wantCode {
				t.Fatalf("resolver=%+v want %s", diag.Resolver, tc.wantCode)
			}
			if diag.Trust.Status != sandboxCheckFail || diag.Trust.ReasonCode != "trust_not_verified" {
				t.Fatalf("trust=%+v", diag.Trust)
			}
			if diag.SID.Status != sandboxCheckFail || diag.SID.ReasonCode != "srt_unresolved" {
				t.Fatalf("sid=%+v", diag.SID)
			}
			if !containsString(diag.ReasonCodes, tc.wantCode) {
				t.Fatalf("reason codes=%v missing %s", diag.ReasonCodes, tc.wantCode)
			}

			// status stays informational (exit 0) but reports the structured failure.
			scode, sout, serr := runSandboxStatusCmd(t, []string{"--json"}, deps)
			if scode != 0 {
				t.Fatalf("status code=%d err=%s", scode, serr)
			}
			var sdiag sandboxDeploymentDiagnosis
			if err := json.Unmarshal([]byte(sout), &sdiag); err != nil || sdiag.Healthy || sdiag.Resolver.ReasonCode != tc.wantCode {
				t.Fatalf("status json err=%v diag=%+v", err, sdiag)
			}
		})
	}
}

func TestSandboxDoctorCLI_TrustFailureSkipsSIDDiscovery(t *testing.T) {
	discoverCalls := 0
	deps, verifier, _ := sandboxStatusHealthyDeps(&discoverCalls)
	verifier.err = &sandbox.TrustError{Code: sandbox.TrustCodeHashMismatch, Reason: "injected"}

	code, out, errOut := runSandboxDoctorCmd(t, []string{"--json"}, deps)
	if code != 1 {
		t.Fatalf("doctor code=%d want 1 err=%s", code, errOut)
	}
	if discoverCalls != 0 {
		t.Fatalf("SID discovery ran despite trust failure: calls=%d", discoverCalls)
	}
	var diag sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out), &diag); err != nil {
		t.Fatalf("doctor json: %v out=%s", err, out)
	}
	if diag.Resolver.Status != sandboxCheckPass {
		t.Fatalf("resolver should resolve before trust: %+v", diag.Resolver)
	}
	if diag.Trust.Status != sandboxCheckFail || diag.Trust.ReasonCode != sandbox.TrustCodeHashMismatch {
		t.Fatalf("trust=%+v", diag.Trust)
	}
	if diag.SID.Status != sandboxCheckFail || diag.SID.ReasonCode != "srt_untrusted" {
		t.Fatalf("sid=%+v", diag.SID)
	}
	if diag.Healthy {
		t.Fatalf("trust failure marked healthy: %+v", diag)
	}

	// Resolver returning a trust error maps to the trust check code as well.
	deps2, _, _ := sandboxStatusHealthyDeps(nil)
	deps2.Resolver = &cmdFakeSrtWinResolver{err: &sandbox.TrustError{Code: sandbox.TrustCodeACLInsecure, Reason: "injected"}}
	code2, out2, _ := runSandboxDoctorCmd(t, []string{"--json"}, deps2)
	if code2 != 1 {
		t.Fatalf("resolver trust error code=%d want 1", code2)
	}
	var diag2 sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out2), &diag2); err != nil {
		t.Fatalf("doctor json: %v out=%s", err, out2)
	}
	if diag2.Resolver.ReasonCode != sandbox.TrustCodeACLInsecure || diag2.Trust.ReasonCode != sandbox.TrustCodeACLInsecure {
		t.Fatalf("resolver trust error diag=%+v", diag2)
	}
}

func TestSandboxDoctorCLI_SIDDiscoveryFailureAndEnvSource(t *testing.T) {
	discoverCalls := 0
	deps, _, _ := sandboxStatusHealthyDeps(&discoverCalls)
	deps.SIDDiscoverer = func(string) (string, error) {
		discoverCalls++
		return "", &sandbox.SIDError{Code: sandbox.SIDCodeDiscoveryFailed, Reason: "injected"}
	}
	code, out, errOut := runSandboxDoctorCmd(t, []string{"--json"}, deps)
	if code != 1 {
		t.Fatalf("doctor code=%d want 1 err=%s", code, errOut)
	}
	if discoverCalls != 1 {
		t.Fatalf("discover calls=%d want 1", discoverCalls)
	}
	var diag sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out), &diag); err != nil {
		t.Fatalf("doctor json: %v out=%s", err, out)
	}
	if diag.Resolver.Status != sandboxCheckPass || diag.Trust.Status != sandboxCheckPass {
		t.Fatalf("resolver/trust should pass: %+v", diag)
	}
	if diag.SID.Status != sandboxCheckFail || diag.SID.ReasonCode != sandbox.SIDCodeDiscoveryFailed {
		t.Fatalf("sid=%+v", diag.SID)
	}
	if strings.Contains(out, cmdDoctorTestSID) {
		t.Fatalf("doctor output leaked SID plaintext: %s", out)
	}

	// Invalid/broad discovered SID is rejected with a structured code.
	depsBroad, _, _ := sandboxStatusHealthyDeps(nil)
	depsBroad.SIDDiscoverer = cmdFakeSIDDiscoverer("S-1-5-18")
	codeB, outB, _ := runSandboxDoctorCmd(t, []string{"--json"}, depsBroad)
	if codeB != 1 {
		t.Fatalf("broad SID code=%d want 1", codeB)
	}
	var diagB sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(outB), &diagB); err != nil || diagB.SID.ReasonCode != sandbox.SIDCodeBroadRejected {
		t.Fatalf("broad sid diag err=%v diag=%+v out=%s", err, diagB, outB)
	}

	// Explicit env SID skips discovery and never prints the SID plaintext.
	envDiscoverCalls := 0
	depsEnv, _, _ := sandboxStatusHealthyDeps(&envDiscoverCalls)
	depsEnv.Getenv = mapGetenv(map[string]string{sandboxEnvUserSID: cmdDoctorTestSID})
	codeE, outE, errE := runSandboxDoctorCmd(t, []string{"--json"}, depsEnv)
	if codeE != 0 {
		t.Fatalf("env SID doctor code=%d want 0 err=%s", codeE, errE)
	}
	if envDiscoverCalls != 0 {
		t.Fatalf("discovery ran despite env SID: calls=%d", envDiscoverCalls)
	}
	var diagE sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(outE), &diagE); err != nil || diagE.SID.Source != "env" || diagE.SID.Status != sandboxCheckPass {
		t.Fatalf("env sid diag err=%v diag=%+v", err, diagE)
	}
	if strings.Contains(outE, cmdDoctorTestSID) {
		t.Fatalf("doctor output leaked env SID plaintext: %s", outE)
	}

	// Broad env SID is rejected.
	depsEnvBad, _, _ := sandboxStatusHealthyDeps(nil)
	depsEnvBad.Getenv = mapGetenv(map[string]string{sandboxEnvUserSID: "S-1-5-18"})
	codeEB, outEB, _ := runSandboxDoctorCmd(t, []string{"--json"}, depsEnvBad)
	if codeEB != 1 {
		t.Fatalf("broad env SID code=%d want 1", codeEB)
	}
	var diagEB sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(outEB), &diagEB); err != nil || diagEB.SID.ReasonCode != sandbox.SIDCodeBroadRejected || diagEB.SID.Source != "env" {
		t.Fatalf("broad env sid diag err=%v diag=%+v", err, diagEB)
	}
	if strings.Contains(outEB, "S-1-5-18") {
		t.Fatalf("doctor output leaked env SID plaintext: %s", outEB)
	}
}

func TestSandboxCLI_StatusDoctorRunnableWhenDisabledAndSetupElevationRequired(t *testing.T) {
	base := t.TempDir()
	cfgPath := filepath.Join(base, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 3000\nsandbox:\n  enabled: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIEQI_CONFIG", cfgPath)

	deps, _, _ := sandboxStatusHealthyDeps(nil)
	orig := sandboxStatusDepsFactory
	sandboxStatusDepsFactory = func() sandboxStatusDeps { return deps }
	defer func() { sandboxStatusDepsFactory = orig }()

	var out, errOut bytes.Buffer
	if code := runSandboxWith([]string{"status", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("disabled status code=%d err=%s", code, errOut.String())
	}
	var diag sandboxDeploymentDiagnosis
	if err := json.Unmarshal(out.Bytes(), &diag); err != nil || !diag.Healthy {
		t.Fatalf("disabled status json err=%v diag=%+v", err, diag)
	}

	out.Reset()
	errOut.Reset()
	if code := runSandboxWith([]string{"doctor", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("disabled doctor code=%d err=%s", code, errOut.String())
	}

	origSetupDeps := sandboxSetupDepsFactory
	sandboxSetupDepsFactory = func() sandbox.SetupDeps { return newCLISetupEnv(t, false).deps }
	defer func() { sandboxSetupDepsFactory = origSetupDeps }()

	out.Reset()
	errOut.Reset()
	if code := runSandboxWith([]string{"setup"}, &out, &errOut); code != 1 {
		t.Fatalf("non-elevated setup code=%d want 1 out=%s err=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), sandbox.SetupCodeElevationRequired) {
		t.Fatalf("setup output missing elevation_required: out=%s err=%s", out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := runSandboxWith(nil, &out, &errOut); code != 2 {
		t.Fatalf("empty usage code=%d", code)
	}
	for _, want := range []string{"status", "doctor", "paths", "g3c"} {
		if !strings.Contains(errOut.String(), want) {
			t.Fatalf("usage missing %q: %q", want, errOut.String())
		}
	}

	out.Reset()
	errOut.Reset()
	if code := runSandboxWith([]string{"bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown subcommand code=%d", code)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
