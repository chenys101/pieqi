package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	setupTestSHA        = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	setupTestLowerSHA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	setupTestSID        = "S-1-5-21-1111111111-2222222222-3333333333-1006"
	setupTestVersion    = "0.0.1"
	setupTestOldSDDLDir = "old-dir-sddl"
	setupTestOldSDDLExe = "old-exe-sddl"
)

type setupRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *setupRecorder) add(e string) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *setupRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *setupRecorder) indexOf(t *testing.T, want string) int {
	t.Helper()
	for i, e := range r.list() {
		if e == want {
			return i
		}
	}
	t.Fatalf("event %q not found in %v", want, r.list())
	return -1
}

func (r *setupRecorder) lastIndexOf(t *testing.T, want string) int {
	t.Helper()
	list := r.list()
	for i := len(list) - 1; i >= 0; i-- {
		if list[i] == want {
			return i
		}
	}
	t.Fatalf("event %q not found in %v", want, list)
	return -1
}

type fakeSetupElevation struct {
	rec   *setupRecorder
	value bool
	err   error
	calls int
}

func (f *fakeSetupElevation) IsElevated() (bool, error) {
	f.calls++
	if f.rec != nil {
		f.rec.add("elevation")
	}
	return f.value, f.err
}

type fakeACLCall struct {
	Op         string
	Path       string
	IsDir      bool
	SandboxSID string
}

type fakeSetupACL struct {
	rec         *setupRecorder
	mu          sync.Mutex
	states      map[string]ACLState
	calls       []fakeACLCall
	hardenFail  map[string]error
	inspectFail map[string]error
	restoreFail map[string]error
	hardenState func(path string, opts ACLHardenOptions, def ACLState) ACLState
}

func newFakeSetupACL(rec *setupRecorder, dir, exe string) *fakeSetupACL {
	old := insecureACLSummary()
	return &fakeSetupACL{
		rec: rec,
		states: map[string]ACLState{
			dir: {SDDL: setupTestOldSDDLDir, Summary: old},
			exe: {SDDL: setupTestOldSDDLExe, Summary: old},
		},
		hardenFail:  map[string]error{},
		inspectFail: map[string]error{},
		restoreFail: map[string]error{},
	}
}

func insecureACLSummary() ACLSummary {
	return ACLSummary{
		Protected:     false,
		Owner:         "other",
		InheritedACE:  true,
		NonAdminWrite: true,
		ACEs: []ACLACE{
			{Type: aclTypeAllow, Trustee: aclTrusteeUsers, Access: aclAccessWrite, ReadExec: true, Write: true, Inherited: true},
		},
	}
}

func hardenedACLSummary(isDir bool, sandboxSID string) ACLSummary {
	_ = isDir
	s := ACLSummary{
		Protected:     true,
		Owner:         aclTrusteeAdmins,
		UsersReadExec: true,
		ACEs: []ACLACE{
			{Type: aclTypeAllow, Trustee: aclTrusteeSystem, Access: aclAccessFull, ReadExec: true, Write: true},
			{Type: aclTypeAllow, Trustee: aclTrusteeAdmins, Access: aclAccessFull, ReadExec: true, Write: true},
			{Type: aclTypeAllow, Trustee: aclTrusteeUsers, Access: aclAccessReadExecute, ReadExec: true},
		},
	}
	if strings.TrimSpace(sandboxSID) != "" {
		s.SandboxReadExec = true
		s.SandboxDenyWrite = true
		s.ACEs = append(s.ACEs,
			ACLACE{Type: aclTypeDeny, Trustee: aclTrusteeSandbox, Access: aclAccessWrite, Write: true},
			ACLACE{Type: aclTypeAllow, Trustee: aclTrusteeSandbox, Access: aclAccessReadExecute, ReadExec: true},
		)
	}
	return s
}

func (f *fakeSetupACL) Inspect(path, sandboxSID string) (ACLState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeACLCall{Op: "inspect", Path: path, SandboxSID: sandboxSID})
	if f.rec != nil {
		f.rec.add("acl_inspect:" + filepath.Base(filepath.Dir(path)) + ":" + sandboxSID)
	}
	if err := f.inspectFail[path]; err != nil {
		return ACLState{}, err
	}
	st, ok := f.states[path]
	if !ok {
		return ACLState{}, errors.New("no fake ACL state for path")
	}
	return st, nil
}

func (f *fakeSetupACL) Harden(path string, opts ACLHardenOptions) (ACLState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeACLCall{Op: "harden", Path: path, IsDir: opts.IsDir, SandboxSID: opts.SandboxSID})
	if f.rec != nil {
		tag := "exe"
		if opts.IsDir {
			tag = "dir"
		}
		sidTag := "nosid"
		if opts.SandboxSID != "" {
			sidTag = "sid"
		}
		f.rec.add("acl_harden:" + tag + ":" + sidTag)
	}
	if err := f.hardenFail[path]; err != nil {
		return ACLState{}, err
	}
	def := ACLState{SDDL: "new-sddl:" + path, Summary: hardenedACLSummary(opts.IsDir, opts.SandboxSID)}
	if f.hardenState != nil {
		def = f.hardenState(path, opts, def)
	}
	f.states[path] = def
	return def, nil
}

func (f *fakeSetupACL) Restore(path string, state ACLState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeACLCall{Op: "restore", Path: path})
	if f.rec != nil {
		f.rec.add("acl_restore:" + filepath.Base(filepath.Dir(path)))
	}
	if err := f.restoreFail[path]; err != nil {
		return err
	}
	f.states[path] = state
	return nil
}

func (f *fakeSetupACL) countOp(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Op == op {
			n++
		}
	}
	return n
}

func (f *fakeSetupACL) callsCopy() []fakeACLCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeACLCall(nil), f.calls...)
}

type fakeSetupTrustVerifier struct {
	rec   *setupRecorder
	mu    sync.Mutex
	sha   string
	err   error
	calls int
}

func (f *fakeSetupTrustVerifier) Verify(path string) (TrustedExec, error) {
	f.mu.Lock()
	f.calls++
	sha, err := f.sha, f.err
	f.mu.Unlock()
	if f.rec != nil {
		f.rec.add("trust")
	}
	if err != nil {
		return TrustedExec{}, err
	}
	return TrustedExec{Path: path, SHA256: sha}, nil
}

func (f *fakeSetupTrustVerifier) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type regWrite struct {
	Name  string
	Value any
}

type fakeSetupRegistry struct {
	rec         *setupRecorder
	mu          sync.Mutex
	contract    SrtContract
	found       bool
	keyExists   bool
	readErr     error
	ensureErr   error
	deleteErr   error
	deleteNoop  bool
	writeErr    map[string]error
	writeErrFn  func(name string, value any) error
	calls       []string
	writes      []regWrite
	ensureCalls int
	deleteCalls int
}

func newFakeSetupRegistry(rec *setupRecorder) *fakeSetupRegistry {
	return &fakeSetupRegistry{rec: rec, writeErr: map[string]error{}}
}

func (f *fakeSetupRegistry) Read() (SrtContract, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "read")
	if f.rec != nil {
		f.rec.add("registry_read")
	}
	if f.readErr != nil {
		return SrtContract{}, true, f.readErr
	}
	return f.contract, f.found, nil
}

func (f *fakeSetupRegistry) EnsureKey() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureCalls++
	f.calls = append(f.calls, "ensure_key")
	if f.rec != nil {
		f.rec.add("registry_ensure_key")
	}
	if f.ensureErr != nil {
		return false, f.ensureErr
	}
	created := !f.keyExists
	f.keyExists = true
	if !f.found {
		f.found = true
		f.contract = SrtContract{}
	}
	return created, nil
}

func (f *fakeSetupRegistry) WriteDWORD(name string, value uint32) error {
	return f.writeValue(name, value)
}

func (f *fakeSetupRegistry) WriteString(name, value string) error {
	return f.writeValue(name, value)
}

func (f *fakeSetupRegistry) writeValue(name string, value any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, regWrite{Name: name, Value: value})
	f.calls = append(f.calls, "write:"+name)
	if f.rec != nil {
		if name == "Complete" {
			f.rec.add(fmt.Sprintf("registry_write_complete_%v", value))
		} else {
			f.rec.add("registry_write_" + name)
		}
	}
	if err := f.writeErr[name]; err != nil {
		return err
	}
	if f.writeErrFn != nil {
		if err := f.writeErrFn(name, value); err != nil {
			return err
		}
	}
	if !f.keyExists {
		return errors.New("registry key does not exist")
	}
	switch name {
	case "Schema":
		f.contract.Schema = value.(uint32)
	case "Complete":
		f.contract.Complete = value.(uint32)
	case "InstallPath":
		f.contract.InstallPath = value.(string)
	case "Version":
		f.contract.Version = value.(string)
	case "ExeSHA256":
		f.contract.ExeSHA256 = value.(string)
	}
	return nil
}

func (f *fakeSetupRegistry) DeleteKey() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteCalls++
	f.calls = append(f.calls, "delete_key")
	if f.rec != nil {
		f.rec.add("registry_delete_key")
	}
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if f.deleteNoop {
		return nil
	}
	f.keyExists = false
	f.found = false
	f.contract = SrtContract{}
	return nil
}

func (f *fakeSetupRegistry) writesCopy() []regWrite {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]regWrite(nil), f.writes...)
}

func (f *fakeSetupRegistry) state() (SrtContract, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contract, f.found
}

type fakeSetupResolver struct {
	rec      *setupRecorder
	resolved ResolvedSrtWin
	err      error
	calls    int
}

func (f *fakeSetupResolver) Resolve() (ResolvedSrtWin, error) {
	f.calls++
	if f.rec != nil {
		f.rec.add("resolver")
	}
	return f.resolved, f.err
}

type setupTestEnv struct {
	dir           string
	exe           string
	rec           *setupRecorder
	elevation     *fakeSetupElevation
	acl           *fakeSetupACL
	registry      *fakeSetupRegistry
	trust         *fakeSetupTrustVerifier
	resolver      *fakeSetupResolver
	env           map[string]string
	sidCalls      int
	statusCalls   int
	sidResult     string
	sidErr        error
	statusVersion string
	statusErr     error
	deps          SetupDeps
}

func newSetupTestEnv(t *testing.T) *setupTestEnv {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "srt-win.exe")
	if err := os.WriteFile(exe, []byte("fake-srt-win"), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := &setupRecorder{}
	e := &setupTestEnv{
		dir:           dir,
		exe:           exe,
		rec:           rec,
		elevation:     &fakeSetupElevation{rec: rec, value: true},
		acl:           newFakeSetupACL(rec, dir, exe),
		registry:      newFakeSetupRegistry(rec),
		trust:         &fakeSetupTrustVerifier{rec: rec, sha: setupTestSHA},
		env:           map[string]string{},
		sidResult:     setupTestSID,
		statusVersion: setupTestVersion,
	}
	e.deps = SetupDeps{
		Elevation:     e.elevation,
		ACL:           e.acl,
		Registry:      e.registry,
		TrustVerifier: e.trust,
		SIDDiscoverer: func(p string) (string, error) {
			e.sidCalls++
			rec.add("sid_discover")
			return e.sidResult, e.sidErr
		},
		ExeStatus: func(p string) (SrtWinStatus, error) {
			e.statusCalls++
			rec.add("exe_status")
			return SrtWinStatus{Version: e.statusVersion}, e.statusErr
		},
		Getenv: func(k string) string { return e.env[k] },
	}
	return e
}

func (e *setupTestEnv) withRegistryResolver(version string) {
	e.resolver = &fakeSetupResolver{
		rec: e.rec,
		resolved: ResolvedSrtWin{
			Path:    e.exe,
			Source:  SrtWinSourceRegistry,
			Version: version,
			SHA256:  setupTestLowerSHA,
		},
	}
	e.deps.Resolver = e.resolver
}

func (e *setupTestEnv) preloadHardenedACL(sandboxSID string) {
	e.acl.states[e.dir] = ACLState{SDDL: "new-dir", Summary: hardenedACLSummary(true, sandboxSID)}
	e.acl.states[e.exe] = ACLState{SDDL: "new-exe", Summary: hardenedACLSummary(false, sandboxSID)}
}

func (e *setupTestEnv) preloadRegistry(contract SrtContract) {
	e.registry.mu.Lock()
	e.registry.contract = contract
	e.registry.found = true
	e.registry.keyExists = true
	e.registry.mu.Unlock()
}

func TestRunSetup_NotElevatedZeroSideEffects(t *testing.T) {
	e := newSetupTestEnv(t)
	e.elevation.value = false
	res := RunSetup(SetupOptions{}, e.deps)
	if res.OK {
		t.Fatal("non-elevated setup succeeded")
	}
	if res.ReasonCode != SetupCodeElevationRequired {
		t.Fatalf("reason_code=%q want %q", res.ReasonCode, SetupCodeElevationRequired)
	}
	if !strings.Contains(res.Reason, "elevated") {
		t.Fatalf("reason not actionable: %q", res.Reason)
	}
	if len(res.Steps) != 1 || res.Steps[0].Name != "elevation" || res.Steps[0].Status != setupStepFailed {
		t.Fatalf("steps=%+v", res.Steps)
	}
	if e.acl.countOp("inspect") != 0 || e.acl.countOp("harden") != 0 || e.acl.countOp("restore") != 0 {
		t.Fatalf("ACL touched despite non-elevation: %+v", e.acl.callsCopy())
	}
	if e.registry.ensureCalls != 0 || len(e.registry.writesCopy()) != 0 || e.registry.deleteCalls != 0 {
		t.Fatalf("registry touched despite non-elevation: calls=%v writes=%+v", e.registry.calls, e.registry.writesCopy())
	}
	if e.trust.Calls() != 0 || e.sidCalls != 0 || e.statusCalls != 0 {
		t.Fatalf("trust/sid/status called despite non-elevation: trust=%d sid=%d status=%d", e.trust.Calls(), e.sidCalls, e.statusCalls)
	}
}

func TestRunSetup_ACLHardenFailureRollsBackAndSkipsRegistry(t *testing.T) {
	e := newSetupTestEnv(t)
	e.acl.hardenFail[e.exe] = errors.New("injected harden failure")
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if res.OK || res.ReasonCode != SetupCodeACLHardenFailed {
		t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeACLHardenFailed)
	}
	if e.acl.countOp("restore") != 2 {
		t.Fatalf("restore calls=%d want 2 (%+v)", e.acl.countOp("restore"), e.acl.callsCopy())
	}
	// Old DACL restored for both paths.
	if got := e.acl.states[e.dir].SDDL; got != setupTestOldSDDLDir {
		t.Fatalf("dir state not restored: %q", got)
	}
	if got := e.acl.states[e.exe].SDDL; got != setupTestOldSDDLExe {
		t.Fatalf("exe state not restored: %q", got)
	}
	if !res.ACL.Dir.RolledBack || !res.ACL.Exe.RolledBack {
		t.Fatalf("rollback flags=%+v/%+v", res.ACL.Dir, res.ACL.Exe)
	}
	if e.trust.Calls() != 0 || e.registry.ensureCalls != 0 || len(e.registry.writesCopy()) != 0 {
		t.Fatalf("trust/registry touched after ACL failure: trust=%d ensure=%d writes=%d", e.trust.Calls(), e.registry.ensureCalls, len(e.registry.writesCopy()))
	}
}

func TestRunSetup_ACLVerifyFailureRollsBack(t *testing.T) {
	e := newSetupTestEnv(t)
	e.acl.hardenState = func(path string, opts ACLHardenOptions, def ACLState) ACLState {
		// Return an insecure read-back summary (Users write remains).
		def.Summary = insecureACLSummary()
		return def
	}
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if res.OK || res.ReasonCode != SetupCodeACLVerifyFailed {
		t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeACLVerifyFailed)
	}
	if e.acl.countOp("restore") != 2 {
		t.Fatalf("restore calls=%d want 2", e.acl.countOp("restore"))
	}
	if e.trust.Calls() != 0 || e.registry.ensureCalls != 0 || len(e.registry.writesCopy()) != 0 {
		t.Fatalf("trust/registry touched after ACL verify failure")
	}
}

func TestRunSetup_TrustFailureRollsBackACL(t *testing.T) {
	e := newSetupTestEnv(t)
	e.trust.err = &TrustError{Code: TrustCodeACLInsecure, Reason: "injected"}
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if res.OK || res.ReasonCode != TrustCodeACLInsecure {
		t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, TrustCodeACLInsecure)
	}
	if e.acl.countOp("restore") != 2 {
		t.Fatalf("restore calls=%d want 2", e.acl.countOp("restore"))
	}
	if e.registry.ensureCalls != 0 || len(e.registry.writesCopy()) != 0 {
		t.Fatalf("registry touched after trust failure")
	}
	if e.rec.indexOf(t, "trust") < e.rec.indexOf(t, "acl_harden:dir:nosid") {
		t.Fatalf("trust verified before ACL hardening: %v", e.rec.list())
	}
}

func TestRunSetup_SuccessOrderFieldsAndLowercaseHash(t *testing.T) {
	e := newSetupTestEnv(t)
	e.env[SetupEnvUserSID] = setupTestSID
	e.withRegistryResolver(setupTestVersion)
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if !res.OK {
		t.Fatalf("setup failed: code=%q reason=%q steps=%+v", res.ReasonCode, res.Reason, res.Steps)
	}
	if res.ExeSHA256 != setupTestLowerSHA {
		t.Fatalf("ExeSHA256=%q want lowercase %q", res.ExeSHA256, setupTestLowerSHA)
	}
	if res.Version != setupTestVersion || res.VersionSource != "status" {
		t.Fatalf("version=%q source=%q", res.Version, res.VersionSource)
	}
	if !res.ACL.SandboxSIDApplied || res.ACL.SandboxSIDSource != "env" {
		t.Fatalf("sandbox sid applied=%v source=%q", res.ACL.SandboxSIDApplied, res.ACL.SandboxSIDSource)
	}
	if !res.ACL.Dir.Hardened || !res.ACL.Exe.Hardened {
		t.Fatalf("ACL not hardened: dir=%+v exe=%+v", res.ACL.Dir, res.ACL.Exe)
	}
	if res.Registry == nil || res.Registry.Action != "created" || res.Registry.Security != "explicit" ||
		res.Registry.Schema != 1 || res.Registry.InstallPath != e.dir ||
		res.Registry.Version != setupTestVersion || res.Registry.ExeSHA256 != setupTestLowerSHA ||
		res.Registry.Complete != 1 {
		t.Fatalf("registry report=%+v", res.Registry)
	}
	if res.ResolverSource != string(SrtWinSourceRegistry) || res.FinalVerification == nil || !res.FinalVerification.OK {
		t.Fatalf("final=%+v resolver_source=%q", res.FinalVerification, res.ResolverSource)
	}
	if e.resolver.calls != 1 {
		t.Fatalf("resolver calls=%d want 1", e.resolver.calls)
	}
	// All 5 contract values + Complete=0 before fields, Complete=1 last.
	writes := e.registry.writesCopy()
	wantNames := []string{"Complete", "Schema", "InstallPath", "Version", "ExeSHA256", "Complete"}
	if len(writes) != len(wantNames) {
		t.Fatalf("writes=%+v want %v", writes, wantNames)
	}
	for i, w := range writes {
		if w.Name != wantNames[i] {
			t.Fatalf("write[%d]=%q want %q (all=%+v)", i, w.Name, wantNames[i], writes)
		}
	}
	if writes[0].Value != uint32(0) || writes[len(writes)-1].Value != uint32(1) {
		t.Fatalf("Complete write order/values wrong: %+v", writes)
	}
	if writes[1].Value != uint32(1) || writes[2].Value != e.dir || writes[3].Value != setupTestVersion || writes[4].Value != setupTestLowerSHA {
		t.Fatalf("contract values wrong: %+v", writes)
	}
	// Order across subsystems.
	if e.rec.indexOf(t, "acl_harden:dir:sid") > e.rec.indexOf(t, "trust") {
		t.Fatalf("ACL harden did not precede trust: %v", e.rec.list())
	}
	if e.rec.indexOf(t, "trust") > e.rec.indexOf(t, "exe_status") {
		t.Fatalf("trust did not precede status query: %v", e.rec.list())
	}
	if e.rec.indexOf(t, "registry_ensure_key") > e.rec.indexOf(t, "registry_write_complete_0") {
		t.Fatalf("registry security not applied before writes: %v", e.rec.list())
	}
	if e.rec.indexOf(t, "registry_write_complete_0") > e.rec.indexOf(t, "registry_write_Schema") ||
		e.rec.lastIndexOf(t, "registry_write_complete_1") < e.rec.indexOf(t, "registry_write_ExeSHA256") {
		t.Fatalf("Complete write order wrong: %v", e.rec.list())
	}
	if e.rec.indexOf(t, "resolver") < e.rec.lastIndexOf(t, "registry_write_complete_1") {
		t.Fatalf("resolver verified before Complete=1: %v", e.rec.list())
	}
	// Output must not leak sandbox SID plaintext.
	text := FormatSetupText(res)
	js, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{text, string(js)} {
		if strings.Contains(out, setupTestSID) {
			t.Fatalf("setup output leaked sandbox SID plaintext:\n%s", out)
		}
	}
}

func TestRunSetup_StatusSIDAfterTrustAndReharden(t *testing.T) {
	e := newSetupTestEnv(t)
	e.withRegistryResolver(setupTestVersion)
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if !res.OK {
		t.Fatalf("setup failed: code=%q reason=%q steps=%+v", res.ReasonCode, res.Reason, res.Steps)
	}
	if !res.ACL.SandboxSIDApplied || res.ACL.SandboxSIDSource != "discovered" {
		t.Fatalf("sandbox sid applied=%v source=%q", res.ACL.SandboxSIDApplied, res.ACL.SandboxSIDSource)
	}
	if e.sidCalls != 1 {
		t.Fatalf("sid discover calls=%d want 1", e.sidCalls)
	}
	if e.rec.indexOf(t, "trust") > e.rec.indexOf(t, "sid_discover") {
		t.Fatalf("SID discovery/status ran before trust: %v", e.rec.list())
	}
	if e.rec.indexOf(t, "trust") > e.rec.indexOf(t, "exe_status") {
		t.Fatalf("exe status ran before trust: %v", e.rec.list())
	}
	// Two harden passes: first without SID, second with discovered SID; trust re-verified.
	if e.rec.indexOf(t, "acl_harden:dir:nosid") < 0 || e.rec.indexOf(t, "acl_harden:dir:sid") < 0 {
		t.Fatalf("expected harden without and with sandbox SID: %v", e.rec.list())
	}
	if e.rec.indexOf(t, "acl_harden:dir:sid") < e.rec.indexOf(t, "sid_discover") {
		t.Fatalf("sandbox SID harden ran before SID discovery: %v", e.rec.list())
	}
	if e.trust.Calls() < 2 {
		t.Fatalf("trust verify calls=%d want >=2 after second ACL harden", e.trust.Calls())
	}
	// Final ACL summary includes sandbox ACE.
	if res.ACL.Dir.After == nil || !res.ACL.Dir.After.SandboxReadExec || !res.ACL.Dir.After.SandboxDenyWrite {
		t.Fatalf("after dir summary=%+v", res.ACL.Dir.After)
	}
}

func TestRunSetup_SIDUnavailableHardensWithoutSandboxAndWarns(t *testing.T) {
	e := newSetupTestEnv(t)
	e.sidErr = &SIDError{Code: SIDCodeDiscoveryFailed, Reason: "injected"}
	e.statusErr = errors.New("status unavailable")
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if !res.OK {
		t.Fatalf("setup failed: code=%q reason=%q steps=%+v", res.ReasonCode, res.Reason, res.Steps)
	}
	if res.ACL.SandboxSIDApplied {
		t.Fatal("sandbox SID marked applied without a SID")
	}
	if res.ACL.SandboxSIDNote == "" || !strings.Contains(res.ACL.SandboxSIDNote, "rerun") {
		t.Fatalf("missing actionable SID note: %q", res.ACL.SandboxSIDNote)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected warning for missing sandbox SID")
	}
	if res.Version != SetupVersionUnknown || res.VersionSource != "placeholder" {
		t.Fatalf("version=%q source=%q", res.Version, res.VersionSource)
	}
	if res.Registry == nil || res.Registry.Version != SetupVersionUnknown || res.Registry.Complete != 1 {
		t.Fatalf("registry=%+v", res.Registry)
	}
	// No harden call carried a sandbox SID.
	for _, c := range e.acl.callsCopy() {
		if c.Op == "harden" && c.SandboxSID != "" {
			t.Fatalf("unexpected sandbox SID in harden call: %+v", c)
		}
	}
	if text := FormatSetupText(res); !strings.Contains(text, "SANDBOX_SID_NOTE=") || !strings.Contains(text, "SANDBOX_SID_APPLIED=false") {
		t.Fatalf("text output missing SID note:\n%s", text)
	}
}

func TestRunSetup_InvalidEnvSIDFailsBeforeACL(t *testing.T) {
	for _, tc := range []struct {
		name string
		sid  string
		code string
	}{
		{"broad", "S-1-5-18", SIDCodeBroadRejected},
		{"invalid", "not-a-sid-LEAK", SIDCodeInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSetupTestEnv(t)
			e.env[SetupEnvUserSID] = tc.sid
			res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
			if res.OK || res.ReasonCode != tc.code {
				t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, tc.code)
			}
			if e.acl.countOp("inspect") != 0 || e.acl.countOp("harden") != 0 {
				t.Fatalf("ACL touched with invalid env SID: %+v", e.acl.callsCopy())
			}
			if e.trust.Calls() != 0 || e.registry.ensureCalls != 0 {
				t.Fatalf("trust/registry touched with invalid env SID")
			}
			if strings.Contains(res.Reason, tc.sid) {
				t.Fatalf("reason leaked SID: %q", res.Reason)
			}
		})
	}
}

func TestRunSetup_RegistryMidWriteFailureLeavesNoCompleteOne(t *testing.T) {
	t.Run("created-key-deleted", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.env[SetupEnvUserSID] = setupTestSID
		e.registry.writeErr["ExeSHA256"] = errors.New("injected write failure")
		res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryWriteFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryWriteFailed)
		}
		contract, found := e.registry.state()
		if found && contract.Complete == 1 {
			t.Fatalf("failed setup left Complete=1: %+v", contract)
		}
		if e.registry.deleteCalls != 1 {
			t.Fatalf("created key not deleted on rollback: delete_calls=%d", e.registry.deleteCalls)
		}
		for _, w := range e.registry.writesCopy() {
			if w.Name == "Complete" && w.Value == uint32(1) {
				t.Fatalf("Complete=1 written despite failure: %+v", e.registry.writesCopy())
			}
		}
	})
	t.Run("existing-key-force-leaves-complete-zero", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.env[SetupEnvUserSID] = setupTestSID
		e.preloadRegistry(SrtContract{
			Schema:      1,
			InstallPath: `C:\Other`,
			Version:     "9.9.9",
			ExeSHA256:   strings.Repeat("B", 64),
			Complete:    1,
		})
		e.registry.writeErr["Version"] = errors.New("injected write failure")
		res := RunSetup(SetupOptions{InstallDir: e.dir, Force: true}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryWriteFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryWriteFailed)
		}
		contract, found := e.registry.state()
		if !found || contract.Complete != 0 {
			t.Fatalf("existing key after failure found=%v contract=%+v want Complete=0", found, contract)
		}
		if e.registry.deleteCalls != 0 {
			t.Fatalf("existing key should be kept with Complete=0, delete_calls=%d", e.registry.deleteCalls)
		}
		for _, w := range e.registry.writesCopy() {
			if w.Name == "Complete" && w.Value == uint32(1) {
				t.Fatalf("Complete=1 written despite failure: %+v", e.registry.writesCopy())
			}
		}
	})
	t.Run("complete-one-write-failure-leaves-complete-zero", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.env[SetupEnvUserSID] = setupTestSID
		e.preloadRegistry(SrtContract{
			Schema:      1,
			InstallPath: `C:\Other`,
			Version:     "9.9.9",
			ExeSHA256:   strings.Repeat("B", 64),
			Complete:    1,
		})
		e.registry.writeErrFn = func(name string, value any) error {
			if name == "Complete" && value == uint32(1) {
				return errors.New("injected Complete=1 failure")
			}
			return nil
		}
		res := RunSetup(SetupOptions{InstallDir: e.dir, Force: true}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryWriteFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryWriteFailed)
		}
		contract, found := e.registry.state()
		if !found || contract.Complete != 0 {
			t.Fatalf("existing key after Complete=1 failure found=%v contract=%+v want Complete=0", found, contract)
		}
	})
}

func TestRunSetup_RegistryConflictAndForce(t *testing.T) {
	e := newSetupTestEnv(t)
	e.env[SetupEnvUserSID] = setupTestSID
	e.withRegistryResolver(setupTestVersion)
	e.preloadRegistry(SrtContract{
		Schema:      1,
		InstallPath: `C:\Other`,
		Version:     "9.9.9",
		ExeSHA256:   strings.Repeat("B", 64),
		Complete:    1,
	})
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if res.OK || res.ReasonCode != SetupCodeRegistryConflict {
		t.Fatalf("conflict res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryConflict)
	}
	if e.registry.ensureCalls != 0 || len(e.registry.writesCopy()) != 0 {
		t.Fatalf("conflict overwrote registry: ensure=%d writes=%+v", e.registry.ensureCalls, e.registry.writesCopy())
	}
	contract, found := e.registry.state()
	if !found || contract.InstallPath != `C:\Other` || contract.Complete != 1 {
		t.Fatalf("conflict modified existing contract: %+v", contract)
	}

	e2 := newSetupTestEnv(t)
	e2.env[SetupEnvUserSID] = setupTestSID
	e2.withRegistryResolver(setupTestVersion)
	e2.preloadRegistry(SrtContract{
		Schema:      1,
		InstallPath: `C:\Other`,
		Version:     "9.9.9",
		ExeSHA256:   strings.Repeat("B", 64),
		Complete:    1,
	})
	res2 := RunSetup(SetupOptions{InstallDir: e2.dir, Force: true}, e2.deps)
	if !res2.OK {
		t.Fatalf("force setup failed: code=%q reason=%q steps=%+v", res2.ReasonCode, res2.Reason, res2.Steps)
	}
	if res2.Registry == nil || res2.Registry.Action != "updated" {
		t.Fatalf("force registry report=%+v", res2.Registry)
	}
	contract2, found2 := e2.registry.state()
	if !found2 || contract2.InstallPath != e2.dir || contract2.Version != setupTestVersion ||
		contract2.ExeSHA256 != setupTestLowerSHA || contract2.Complete != 1 {
		t.Fatalf("force contract=%+v", contract2)
	}
	writes := e2.registry.writesCopy()
	if len(writes) == 0 || writes[0].Name != "Complete" || writes[0].Value != uint32(0) ||
		writes[len(writes)-1].Name != "Complete" || writes[len(writes)-1].Value != uint32(1) {
		t.Fatalf("force write order wrong: %+v", writes)
	}
}

func TestRunSetup_RepeatRegistrationIdempotent(t *testing.T) {
	e := newSetupTestEnv(t)
	e.env[SetupEnvUserSID] = setupTestSID
	e.withRegistryResolver(setupTestVersion)
	e.preloadHardenedACL(setupTestSID)
	e.preloadRegistry(SrtContract{
		Schema:      1,
		InstallPath: e.dir,
		Version:     setupTestVersion,
		ExeSHA256:   setupTestLowerSHA,
		Complete:    1,
	})
	res := RunSetup(SetupOptions{InstallDir: e.dir}, e.deps)
	if !res.OK {
		t.Fatalf("idempotent setup failed: code=%q reason=%q steps=%+v", res.ReasonCode, res.Reason, res.Steps)
	}
	if res.Registry == nil || res.Registry.Action != "unchanged" {
		t.Fatalf("registry report=%+v", res.Registry)
	}
	if e.registry.ensureCalls != 0 || len(e.registry.writesCopy()) != 0 {
		t.Fatalf("idempotent run wrote registry: ensure=%d writes=%+v", e.registry.ensureCalls, e.registry.writesCopy())
	}
	if e.acl.countOp("harden") != 0 {
		t.Fatalf("already-hardened ACL was rewritten: %+v", e.acl.callsCopy())
	}
	if e.resolver.calls != 1 {
		t.Fatalf("resolver calls=%d want 1", e.resolver.calls)
	}
}

func TestVerifyHardenedACL_PolicyMatrix(t *testing.T) {
	good := hardenedACLSummary(true, "")
	cases := []struct {
		name    string
		mutate  func(*ACLSummary)
		sandbox bool
		wantOK  bool
	}{
		{"hardened-without-sandbox", func(s *ACLSummary) {}, false, true},
		{"not-protected", func(s *ACLSummary) { s.Protected = false }, false, false},
		{"untrusted-owner", func(s *ACLSummary) { s.Owner = "other" }, false, false},
		{"inherited-ace", func(s *ACLSummary) { s.InheritedACE = true }, false, false},
		{"non-admin-write-flag", func(s *ACLSummary) { s.NonAdminWrite = true }, false, false},
		{"users-write-ace", func(s *ACLSummary) {
			s.ACEs = append(s.ACEs, ACLACE{Type: aclTypeAllow, Trustee: aclTrusteeUsers, Access: aclAccessWrite, Write: true})
		}, false, false},
		{"missing-users-rx", func(s *ACLSummary) {
			s.UsersReadExec = false
			var out []ACLACE
			for _, a := range s.ACEs {
				if a.Trustee != aclTrusteeUsers {
					out = append(out, a)
				}
			}
			s.ACEs = out
		}, false, false},
		{"authenticated-users-rx-ok", func(s *ACLSummary) {
			for i := range s.ACEs {
				if s.ACEs[i].Trustee == aclTrusteeUsers {
					s.ACEs[i].Trustee = aclTrusteeAuthUsers
				}
			}
		}, false, true},
		{"sandbox-expected-missing", func(s *ACLSummary) {}, true, false},
		{"sandbox-expected-present", func(s *ACLSummary) {
			s.SandboxReadExec = true
			s.SandboxDenyWrite = true
			s.ACEs = append(s.ACEs,
				ACLACE{Type: aclTypeDeny, Trustee: aclTrusteeSandbox, Write: true},
				ACLACE{Type: aclTypeAllow, Trustee: aclTrusteeSandbox, ReadExec: true},
			)
		}, true, true},
		{"sandbox-allow-write-fails", func(s *ACLSummary) {
			s.SandboxReadExec = true
			s.SandboxDenyWrite = true
			s.ACEs = append(s.ACEs,
				ACLACE{Type: aclTypeDeny, Trustee: aclTrusteeSandbox, Write: true},
				ACLACE{Type: aclTypeAllow, Trustee: aclTrusteeSandbox, Write: true, ReadExec: true},
			)
		}, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := good
			s.ACEs = append([]ACLACE(nil), good.ACEs...)
			tc.mutate(&s)
			err := VerifyHardenedACL(s, tc.sandbox)
			if tc.wantOK && err != nil {
				t.Fatalf("expected pass, got %v", err)
			}
			if !tc.wantOK && err == nil {
				t.Fatal("expected failure, got pass")
			}
		})
	}
}
