package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/sandbox"
)

type cliSetupElevation struct {
	elevated bool
	err      error
	calls    int
}

func (f *cliSetupElevation) IsElevated() (bool, error) {
	f.calls++
	return f.elevated, f.err
}

type cliSetupACL struct {
	states       map[string]sandbox.ACLState
	inspectCalls int
	hardenCalls  int
	restoreCalls int
	failHarden   string
}

func cliSetupOldSummary() sandbox.ACLSummary {
	return sandbox.ACLSummary{
		Protected:     false,
		Owner:         "other",
		InheritedACE:  true,
		NonAdminWrite: true,
		ACEs: []sandbox.ACLACE{
			{Type: "allow", Trustee: "Users", Access: "write", ReadExec: true, Write: true, Inherited: true},
		},
	}
}

func cliSetupHardenedSummary(sandboxSID string) sandbox.ACLSummary {
	s := sandbox.ACLSummary{
		Protected:     true,
		Owner:         "Administrators",
		UsersReadExec: true,
		ACEs: []sandbox.ACLACE{
			{Type: "allow", Trustee: "SYSTEM", Access: "full", ReadExec: true, Write: true},
			{Type: "allow", Trustee: "Administrators", Access: "full", ReadExec: true, Write: true},
			{Type: "allow", Trustee: "Users", Access: "read_execute", ReadExec: true},
		},
	}
	if strings.TrimSpace(sandboxSID) != "" {
		s.SandboxReadExec = true
		s.SandboxDenyWrite = true
		s.ACEs = append(s.ACEs,
			sandbox.ACLACE{Type: "deny", Trustee: "srt-sandbox", Access: "write", Write: true},
			sandbox.ACLACE{Type: "allow", Trustee: "srt-sandbox", Access: "read_execute", ReadExec: true},
		)
	}
	return s
}

func (f *cliSetupACL) Inspect(path, sandboxSID string) (sandbox.ACLState, error) {
	f.inspectCalls++
	st, ok := f.states[path]
	if !ok {
		return sandbox.ACLState{}, errors.New("no fake ACL state")
	}
	return st, nil
}

func (f *cliSetupACL) Harden(path string, opts sandbox.ACLHardenOptions) (sandbox.ACLState, error) {
	f.hardenCalls++
	if f.failHarden == path {
		return sandbox.ACLState{}, errors.New("injected harden failure")
	}
	st := sandbox.ACLState{SDDL: "hardened:" + path, Summary: cliSetupHardenedSummary(opts.SandboxSID)}
	f.states[path] = st
	return st, nil
}

func (f *cliSetupACL) Restore(path string, st sandbox.ACLState) error {
	f.restoreCalls++
	f.states[path] = st
	return nil
}

type cliSetupRegistry struct {
	contract     sandbox.SrtContract
	found        bool
	keyExists    bool
	ensureCalls  int
	deleteCalls  int
	writeCalls   int
	completeOnes int
	failWrite    string
}

func (f *cliSetupRegistry) Read() (sandbox.SrtContract, bool, error) {
	return f.contract, f.found, nil
}

func (f *cliSetupRegistry) EnsureKey() (bool, error) {
	f.ensureCalls++
	created := !f.keyExists
	f.keyExists = true
	if !f.found {
		f.found = true
		f.contract = sandbox.SrtContract{}
	}
	return created, nil
}

func (f *cliSetupRegistry) WriteDWORD(name string, value uint32) error {
	if err := f.recordWrite(name); err != nil {
		return err
	}
	switch name {
	case "Schema":
		f.contract.Schema = value
	case "Complete":
		f.contract.Complete = value
		if value == 1 {
			f.completeOnes++
		}
	}
	return nil
}

func (f *cliSetupRegistry) WriteString(name, value string) error {
	if err := f.recordWrite(name); err != nil {
		return err
	}
	switch name {
	case "InstallPath":
		f.contract.InstallPath = value
	case "Version":
		f.contract.Version = value
	case "ExeSHA256":
		f.contract.ExeSHA256 = value
	}
	return nil
}

func (f *cliSetupRegistry) recordWrite(name string) error {
	f.writeCalls++
	if f.failWrite != "" && f.failWrite == name {
		return errors.New("injected registry write failure")
	}
	if !f.keyExists {
		return errors.New("registry key missing")
	}
	return nil
}

func (f *cliSetupRegistry) DeleteKey() error {
	f.deleteCalls++
	f.keyExists = false
	f.found = false
	f.contract = sandbox.SrtContract{}
	return nil
}

type cliSetupTrust struct {
	sha   string
	err   error
	calls int
}

func (f *cliSetupTrust) Verify(path string) (sandbox.TrustedExec, error) {
	f.calls++
	if f.err != nil {
		return sandbox.TrustedExec{}, f.err
	}
	return sandbox.TrustedExec{Path: path, SHA256: f.sha}, nil
}

type cliSetupEnv struct {
	dir      string
	exe      string
	elev     *cliSetupElevation
	acl      *cliSetupACL
	reg      *cliSetupRegistry
	trust    *cliSetupTrust
	resolver *cmdFakeSrtWinResolver
	deps     sandbox.SetupDeps
	env      map[string]string
}

func newCLISetupEnv(t *testing.T, elevated bool) *cliSetupEnv {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "srt-win.exe")
	if err := os.WriteFile(exe, []byte("fake-srt-win"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := cliSetupOldSummary()
	acl := &cliSetupACL{states: map[string]sandbox.ACLState{
		dir: {SDDL: "old-dir", Summary: old},
		exe: {SDDL: "old-exe", Summary: old},
	}}
	reg := &cliSetupRegistry{}
	shaUpper := strings.Repeat("A", 64)
	trust := &cliSetupTrust{sha: shaUpper}
	resolver := &cmdFakeSrtWinResolver{result: sandbox.ResolvedSrtWin{
		Path:    exe,
		Source:  sandbox.SrtWinSourceRegistry,
		Version: "0.0.1",
		SHA256:  shaUpper,
	}}
	env := map[string]string{}
	e := &cliSetupEnv{
		dir: dir, exe: exe,
		elev: &cliSetupElevation{elevated: elevated}, acl: acl, reg: reg, trust: trust, resolver: resolver,
		env: env,
	}
	e.deps = sandbox.SetupDeps{
		Elevation:     e.elev,
		ACL:           acl,
		Registry:      reg,
		TrustVerifier: trust,
		SIDDiscoverer: func(string) (string, error) { return cmdDoctorTestSID, nil },
		ExeStatus:     func(string) (sandbox.SrtWinStatus, error) { return sandbox.SrtWinStatus{Version: "0.0.1"}, nil },
		Resolver:      resolver,
		Getenv:        func(k string) string { return env[k] },
	}
	return e
}

func runCLISetup(t *testing.T, args []string, deps sandbox.SetupDeps) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runSandboxSetupWith(args, &out, &errOut, deps)
	return code, out.String(), errOut.String()
}

func TestSandboxSetupCLI_NotElevatedStructuredAndZeroSideEffects(t *testing.T) {
	e := newCLISetupEnv(t, false)
	code, out, errOut := runCLISetup(t, []string{"--json"}, e.deps)
	if code != 1 {
		t.Fatalf("non-elevated exit=%d want 1 (out=%s err=%s)", code, out, errOut)
	}
	var res sandbox.SetupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("setup json: %v out=%s", err, out)
	}
	if res.OK || res.ReasonCode != sandbox.SetupCodeElevationRequired {
		t.Fatalf("res ok=%v reason_code=%q", res.OK, res.ReasonCode)
	}
	if e.acl.inspectCalls != 0 || e.acl.hardenCalls != 0 || e.acl.restoreCalls != 0 ||
		e.reg.ensureCalls != 0 || e.reg.writeCalls != 0 || e.trust.calls != 0 {
		t.Fatalf("side effects on non-elevated: acl=%+v reg=%+v trust=%d", e.acl, e.reg, e.trust.calls)
	}

	code, out, _ = runCLISetup(t, nil, e.deps)
	if code != 1 {
		t.Fatalf("non-elevated text exit=%d want 1", code)
	}
	for _, want := range []string{"SANDBOX_SETUP=1", "STATUS=failed", "REASON_CODE=elevation_required", "STEP elevation failed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "not implemented") {
		t.Fatalf("unexpected not-implemented output:\n%s", out)
	}
}

func TestSandboxSetupCLI_SuccessJSONTextDisabledConfigAndAliases(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfg, []byte("server:\n  port: 3000\nsandbox:\n  enabled: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIEQI_CONFIG", cfg)

	e := newCLISetupEnv(t, true)
	code, out, errOut := runCLISetup(t, []string{"--register", "--install-dir", e.dir, "--json"}, e.deps)
	if code != 0 {
		t.Fatalf("setup --register exit=%d out=%s err=%s", code, out, errOut)
	}
	if strings.Contains(out, cmdDoctorTestSID) {
		t.Fatalf("setup output leaked sandbox SID plaintext: %s", out)
	}
	var res sandbox.SetupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("setup json: %v out=%s", err, out)
	}
	if !res.OK || res.ReasonCode != "" {
		t.Fatalf("setup failed: %+v", res)
	}
	if res.ExeSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("ExeSHA256=%q want lowercase", res.ExeSHA256)
	}
	if res.ACL.Dir.Before == nil || res.ACL.Dir.After == nil || res.ACL.Dir.Before.Protected ||
		!res.ACL.Dir.After.Protected || !res.ACL.SandboxSIDApplied || res.ACL.SandboxSIDSource != "discovered" {
		t.Fatalf("acl report=%+v", res.ACL)
	}
	if res.Registry == nil || res.Registry.Action != "created" || res.Registry.Complete != 1 ||
		res.Registry.Schema != 1 || res.Registry.InstallPath != e.dir || res.Registry.Version != "0.0.1" ||
		res.Registry.ExeSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("registry report=%+v", res.Registry)
	}
	if res.ResolverSource != "registry" || res.FinalVerification == nil || !res.FinalVerification.OK {
		t.Fatalf("final verification=%+v source=%q", res.FinalVerification, res.ResolverSource)
	}
	if e.reg.completeOnes != 1 {
		t.Fatalf("Complete=1 writes=%d want 1", e.reg.completeOnes)
	}

	// Default action (no action flag) + --migrate alias are both register.
	e2 := newCLISetupEnv(t, true)
	code, out, errOut = runCLISetup(t, []string{"--migrate", "--install-dir", e2.dir}, e2.deps)
	if code != 0 {
		t.Fatalf("setup --migrate exit=%d out=%s err=%s", code, out, errOut)
	}
	for _, want := range []string{
		"SANDBOX_SETUP=1", "STATUS=ok", "ACTION=register", "STEP acl_harden ok", "STEP trust_verify ok",
		"STEP registry_register ok", "STEP final_verify ok", "REGISTRY_ACTION=created", "RESOLVER_SOURCE=registry",
		"FINAL_VERIFICATION_OK=true",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("setup text missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, cmdDoctorTestSID) {
		t.Fatalf("setup text leaked sandbox SID plaintext:\n%s", out)
	}

	e3 := newCLISetupEnv(t, true)
	code, out, errOut = runCLISetup(t, []string{"--install-dir", e3.dir}, e3.deps)
	if code != 0 || !strings.Contains(out, "STATUS=ok") {
		t.Fatalf("default action exit=%d out=%s err=%s", code, out, errOut)
	}
}

func TestSandboxSetupCLI_VersionFlagForceAndUsageErrors(t *testing.T) {
	e := newCLISetupEnv(t, true)
	e.resolver.result.Version = "1.2.3"
	code, out, errOut := runCLISetup(t, []string{"--install-dir", e.dir, "--version", "1.2.3", "--json"}, e.deps)
	if code != 0 {
		t.Fatalf("version flag exit=%d out=%s err=%s", code, out, errOut)
	}
	var res sandbox.SetupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	if res.Version != "1.2.3" || res.VersionSource != "flag" || res.Registry == nil || res.Registry.Version != "1.2.3" {
		t.Fatalf("version flag result=%+v registry=%+v", res, res.Registry)
	}

	// Conflicting existing contract requires --force.
	e2 := newCLISetupEnv(t, true)
	e2.reg.contract = sandbox.SrtContract{
		Schema: 1, InstallPath: `C:\Other`, Version: "9.9.9",
		ExeSHA256: strings.Repeat("B", 64), Complete: 1,
	}
	e2.reg.found = true
	e2.reg.keyExists = true
	code, out, errOut = runCLISetup(t, []string{"--install-dir", e2.dir, "--json"}, e2.deps)
	if code != 1 {
		t.Fatalf("conflict exit=%d want 1 (out=%s err=%s)", code, out, errOut)
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.ReasonCode != sandbox.SetupCodeRegistryConflict {
		t.Fatalf("conflict json err=%v res=%+v", err, res)
	}
	if e2.reg.ensureCalls != 0 || e2.reg.writeCalls != 0 {
		t.Fatalf("conflict wrote registry: ensure=%d writes=%d", e2.reg.ensureCalls, e2.reg.writeCalls)
	}

	// Usage errors exit 2.
	if code, _, _ := runCLISetup(t, []string{"extra"}, e.deps); code != 2 {
		t.Fatalf("positional arg exit=%d want 2", code)
	}
	if code, _, _ := runCLISetup(t, []string{"--bogus"}, e.deps); code != 2 {
		t.Fatalf("unknown flag exit=%d want 2", code)
	}
}

func TestSandboxStatusDoctorMigrationSourceAssertions(t *testing.T) {
	deps, _, resolver := sandboxStatusHealthyDeps(nil)
	resolver.result.Source = sandbox.SrtWinSourceLegacy
	resolver.result.Warning = "legacy srt-win path fallback (registry contract missing); migrate to HKLM\\SOFTWARE\\pieqi\\srt"
	code, out, errOut := runSandboxDoctorCmd(t, []string{"--json"}, deps)
	if code != 0 {
		t.Fatalf("legacy doctor exit=%d err=%s", code, errOut)
	}
	var legacyDiag sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out), &legacyDiag); err != nil {
		t.Fatalf("legacy doctor json: %v out=%s", err, out)
	}
	if legacyDiag.Resolver.Source != string(sandbox.SrtWinSourceLegacy) || legacyDiag.Resolver.Warning == "" {
		t.Fatalf("legacy resolver report=%+v", legacyDiag.Resolver)
	}

	resolver.result.Source = sandbox.SrtWinSourceRegistry
	resolver.result.Warning = ""
	code, out, errOut = runSandboxDoctorCmd(t, []string{"--json"}, deps)
	if code != 0 {
		t.Fatalf("registry doctor exit=%d err=%s", code, errOut)
	}
	var regDiag sandboxDeploymentDiagnosis
	if err := json.Unmarshal([]byte(out), &regDiag); err != nil {
		t.Fatalf("registry doctor json: %v out=%s", err, out)
	}
	if regDiag.Resolver.Source != string(sandbox.SrtWinSourceRegistry) || regDiag.Resolver.Warning != "" || !regDiag.Healthy {
		t.Fatalf("registry resolver report=%+v healthy=%v", regDiag.Resolver, regDiag.Healthy)
	}
}
