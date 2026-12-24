package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

func mapGetenv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

type cmdMissingSrtContractReader struct{}

func (cmdMissingSrtContractReader) ReadSrtContract() (sandbox.SrtContract, bool, error) {
	return sandbox.SrtContract{}, false, nil
}

type cmdFakeSrtWinResolver struct {
	mu     sync.Mutex
	result sandbox.ResolvedSrtWin
	err    error
	calls  int
}

func (f *cmdFakeSrtWinResolver) Resolve() (sandbox.ResolvedSrtWin, error) {
	f.mu.Lock()
	f.calls++
	res := f.result
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return sandbox.ResolvedSrtWin{}, err
	}
	return res, nil
}

func (f *cmdFakeSrtWinResolver) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func cmdTestSrtWinResolver(path string) *cmdFakeSrtWinResolver {
	return &cmdFakeSrtWinResolver{result: sandbox.ResolvedSrtWin{
		Path:    path,
		Source:  sandbox.SrtWinSourceRegistry,
		Version: "test",
		SHA256:  strings.Repeat("A", 64),
	}}
}

type cmdFakeTrustVerifier struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *cmdFakeTrustVerifier) Verify(path string) (sandbox.TrustedExec, error) {
	f.mu.Lock()
	f.calls++
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return sandbox.TrustedExec{}, err
	}
	return sandbox.TrustedExec{Path: path, SHA256: "fake"}, nil
}

func (f *cmdFakeTrustVerifier) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func cmdFakeSIDDiscoverer(sid string) func(string) (string, error) {
	return func(string) (string, error) { return sid, nil }
}

func cmdFailingSIDDiscoverer(string) (string, error) {
	return "", errors.New("fake sid discovery failure")
}

func writeSandboxTempFile(t *testing.T, path, content string, mode os.FileMode) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return path
}

func safeSandboxWiringProbes() []doctor.Probe {
	specs := doctor.StandardProbeSpecs()
	out := make([]doctor.Probe, 0, len(specs))
	for _, spec := range specs {
		s := spec
		out = append(out, doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
			return doctor.Outcome{
				Status:       doctor.StatusPass,
				Evidence:     "fake pass",
				DenialSource: s.DenialSource,
				Samples:      []doctor.SampleSummary{{Name: s.Name, Expected: "ok", Observed: "ok", Count: 1, OK: true}},
			}
		}))
	}
	return out
}

type sandboxACLCall struct {
	args  []string
	stdin string
}

func (c sandboxACLCall) joined() string { return strings.Join(c.args, " ") }

type sandboxFakeACLRunner struct {
	mu    sync.Mutex
	calls []sandboxACLCall
}

func (r *sandboxFakeACLRunner) Run(_ context.Context, _ string, args []string, stdin string, _ []string) (string, string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, sandboxACLCall{args: append([]string(nil), args...), stdin: stdin})
	r.mu.Unlock()
	if len(args) >= 2 && args[0] == "acl" {
		switch args[1] {
		case "revoke":
			return "[]", "", nil
		case "forget":
			path := ""
			for i, a := range args {
				if a == "--json" && i+1 < len(args) {
					path = args[i+1]
				}
			}
			if path == "" && len(args) > 0 {
				path = args[len(args)-1]
			}
			b, _ := json.Marshal([]map[string]string{{"path": path, "status": "removed"}})
			return string(b), "", nil
		}
	}
	return "", "", nil
}

func (r *sandboxFakeACLRunner) Calls() []sandboxACLCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sandboxACLCall(nil), r.calls...)
}

func TestSandboxWiring_ProductionACLBackendConstructionAndValidation(t *testing.T) {
	tmp := t.TempDir()
	srtWin := writeSandboxTempFile(t, filepath.Join(tmp, "srt-win.exe"), "placeholder", 0o755)
	const validSID = "S-1-5-21-1-2-3-1001"
	runner := &sandboxFakeACLRunner{}
	backend, err := productionSandboxACLBackendWith(mapGetenv(map[string]string{
		sandboxEnvUserSID:        validSID,
		sandboxEnvSrtWinPath:     srtWin,
		sandboxEnvSrtWinOverride: "1",
	}), runner, 4242, &cmdFakeTrustVerifier{}, cmdFailingSIDDiscoverer)
	if err != nil {
		t.Fatalf("production ACL backend: %v", err)
	}
	sw, ok := backend.(*sandbox.SrtWinACLBackend)
	if !ok {
		t.Fatalf("backend type=%T want *sandbox.SrtWinACLBackend", backend)
	}
	if sw.Binary != srtWin || sw.HolderPID != "4242" || sw.SandboxSID != validSID || sw.DenyHolderPID != "4242" || sw.Runner == nil {
		t.Fatalf("backend fields wrong: binary=%q holder=%q sid=%q deny=%q runner=%v",
			sw.Binary, sw.HolderPID, sw.SandboxSID, sw.DenyHolderPID, sw.Runner != nil)
	}
	backend2, err := productionSandboxACLBackendWith(mapGetenv(map[string]string{
		sandboxEnvUserSID:        validSID,
		sandboxEnvSrtWinPath:     srtWin,
		sandboxEnvSrtWinOverride: "1",
		sandboxEnvHolderPID:      "555",
		sandboxEnvDenyHolder:     "666",
	}), runner, 4242, &cmdFakeTrustVerifier{}, cmdFailingSIDDiscoverer)
	if err != nil {
		t.Fatalf("production ACL backend with holder overrides: %v", err)
	}
	sw2 := backend2.(*sandbox.SrtWinACLBackend)
	if sw2.HolderPID != "555" || sw2.DenyHolderPID != "666" {
		t.Fatalf("holder overrides ignored: holder=%q deny=%q", sw2.HolderPID, sw2.DenyHolderPID)
	}

	missingSrtWin := filepath.Join(tmp, "missing-srt-win.exe")
	badCases := []struct {
		name string
		env  map[string]string
	}{
		{"missing-sid", map[string]string{sandboxEnvSrtWinPath: srtWin}},
		{"empty-sid", map[string]string{sandboxEnvUserSID: "   ", sandboxEnvSrtWinPath: srtWin}},
		{"invalid-sid-text", map[string]string{sandboxEnvUserSID: "not-a-sid-LEAKME", sandboxEnvSrtWinPath: srtWin}},
		{"invalid-sid-nonnumeric", map[string]string{sandboxEnvUserSID: "S-1-5-21-SECRETSEG", sandboxEnvSrtWinPath: srtWin}},
		{"invalid-sid-revision", map[string]string{sandboxEnvUserSID: "S-2-5-18", sandboxEnvSrtWinPath: srtWin}},
		{"invalid-sid-short", map[string]string{sandboxEnvUserSID: "S-1-5", sandboxEnvSrtWinPath: srtWin}},
		{"missing-srtwin", map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: missingSrtWin}},
		{"srtwin-directory", map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: tmp}},
		{"invalid-holder-pid", map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin, sandboxEnvHolderPID: "abc"}},
		{"zero-holder-pid", map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin, sandboxEnvHolderPID: "0"}},
		{"invalid-deny-holder-pid", map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin, sandboxEnvDenyHolder: "-1"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{sandboxEnvSrtWinOverride: "1"}
			for k, v := range tc.env {
				env[k] = v
			}
			b, err := productionSandboxACLBackendWith(mapGetenv(env), runner, 4242, &cmdFakeTrustVerifier{}, cmdFailingSIDDiscoverer)
			if err == nil || b != nil {
				t.Fatalf("expected fail-closed error, backend=%v err=%v", b, err)
			}
			msg := err.Error()
			for _, leaked := range []string{validSID, "not-a-sid-LEAKME", "SECRETSEG", srtWin, missingSrtWin} {
				if leaked != "" && strings.Contains(msg, leaked) {
					t.Fatalf("error leaked value %q: %q", leaked, msg)
				}
			}
		})
	}
}

func TestSandboxWiring_ResolveFSHelperEnvAndFailClosed(t *testing.T) {
	existing := os.Args[0]
	exe, args, err := resolveSandboxFSHelper(existing, mapGetenv(nil))
	if err != nil || exe != existing || len(args) != 1 || args[0] != "fs-helper" {
		t.Fatalf("default helper resolution exe=%q args=%v err=%v", exe, args, err)
	}
	tmp := t.TempDir()
	override := writeSandboxTempFile(t, filepath.Join(tmp, "pieqi-override.exe"), "placeholder", 0o755)
	exe, args, err = resolveSandboxFSHelper("ignored-exec-path", mapGetenv(map[string]string{sandboxEnvFSHelperPath: override}))
	if err != nil || exe != override || len(args) != 1 || args[0] != "fs-helper" {
		t.Fatalf("env override resolution exe=%q args=%v err=%v", exe, args, err)
	}
	if _, _, err := resolveSandboxFSHelper("", mapGetenv(nil)); err == nil {
		t.Fatal("missing helper path must fail closed")
	}
	missing := filepath.Join(tmp, "missing-fs-helper.exe")
	_, _, err = resolveSandboxFSHelper(existing, mapGetenv(map[string]string{sandboxEnvFSHelperPath: missing}))
	if err == nil || strings.Contains(err.Error(), missing) {
		t.Fatalf("missing env helper err=%v must be non-nil and redact path", err)
	}
	_, _, err = resolveSandboxFSHelper(existing, mapGetenv(map[string]string{sandboxEnvFSHelperPath: tmp}))
	if err == nil || strings.Contains(err.Error(), tmp) {
		t.Fatalf("directory helper err=%v must be non-nil and redact path", err)
	}
	if runtime.GOOS != "windows" {
		nonExec := writeSandboxTempFile(t, filepath.Join(tmp, "not-executable-helper.sh"), "#!/bin/sh\n", 0o644)
		_, _, err = resolveSandboxFSHelper(existing, mapGetenv(map[string]string{sandboxEnvFSHelperPath: nonExec}))
		if err == nil || strings.Contains(err.Error(), nonExec) {
			t.Fatalf("non-executable helper err=%v must be non-nil and redact path", err)
		}
	}
}

func TestSandboxWiring_DisabledDoesNotReadEnvOrFactories(t *testing.T) {
	dataRoot := t.TempDir()
	getenvCalls, aclCalls, providerCalls, policyCalls := 0, 0, 0, 0
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv: func(string) string {
			getenvCalls++
			return "should-not-be-read"
		},
		ACLBackendFactory: func() (sandbox.ACLBackend, error) {
			aclCalls++
			return sandbox.NewFakeACLBackend(), nil
		},
		ProviderFactory: func(context.Context, *core.SandboxRuntime) (*core.SandboxFSProvider, error) {
			providerCalls++
			return core.NewSandboxFSProvider(context.Background(), core.SandboxFSProviderConfig{}), nil
		},
		SecretPolicyBuilder: func(*config.Config, string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
			policyCalls++
			return nil, nil
		},
	}
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = false
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), nil, "missing-exe", deps)
	if err != nil || rt != nil {
		t.Fatalf("disabled wiring rt=%v err=%v want nil,nil", rt, err)
	}
	if getenvCalls != 0 || aclCalls != 0 || providerCalls != 0 || policyCalls != 0 {
		t.Fatalf("disabled wiring touched deps: getenv=%d acl=%d provider=%d policy=%d",
			getenvCalls, aclCalls, providerCalls, policyCalls)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("disabled wiring created side effects: %v", err)
	}
}

func newCmdWiringStore(t *testing.T) (*core.TaskStore, string) {
	t.Helper()
	dataRoot := t.TempDir()
	store, err := core.NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, dataRoot
}

const cmdWiringTestPipe = "\\\\.\\pipe\\pieqi-doctor-wiring-test"

func cmdWiringConfig(secretDir string) *config.Config {
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = true
	cfg.Sandbox.ControlPlanePipeName = cmdWiringTestPipe
	if secretDir != "" {
		cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
			{Path: secretDir, DenyRead: true, DenyWrite: true, Reason: "configured"},
		}
	}
	return cfg
}

func TestSandboxWiring_FailClosedConfigMatrix(t *testing.T) {
	const validSID = "S-1-5-21-1-2-3-1001"
	const invalidSID = "S-1-not-a-valid-sid-LEAKME"
	cases := []struct {
		name       string
		env        func(srtWin, secretDir, fsHelperMissing, fsHelperDir string) map[string]string
		execPath   func(srtWin string) string
		withSecret bool
		wantCode   string
	}{
		{
			name: "invalid-sid",
			env: func(srtWin, secretDir, missing, dir string) map[string]string {
				return map[string]string{sandboxEnvUserSID: invalidSID, sandboxEnvSrtWinPath: srtWin}
			},
			execPath:   func(string) string { return "" },
			withSecret: true,
			wantCode:   core.SandboxWiringCodeACLBackendUnavailable,
		},
		{
			name: "missing-srtwin-path",
			env: func(srtWin, secretDir, missing, dir string) map[string]string {
				return map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: missing}
			},
			execPath:   func(string) string { return "" },
			withSecret: true,
			wantCode:   core.SandboxWiringCodeACLBackendUnavailable,
		},
		{
			name: "missing-secret-policy",
			env: func(srtWin, secretDir, missing, dir string) map[string]string {
				return map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin}
			},
			execPath:   func(string) string { return "" },
			withSecret: false,
			wantCode:   core.SandboxWiringCodeSecretPolicyUnconfigured,
		},
		{
			name: "missing-fshelper-path",
			env: func(srtWin, secretDir, missing, dir string) map[string]string {
				return map[string]string{sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin}
			},
			execPath:   func(string) string { return "" },
			withSecret: true,
			wantCode:   core.SandboxWiringCodeProviderUnavailable,
		},
		{
			name: "fshelper-env-missing",
			env: func(srtWin, secretDir, missing, dir string) map[string]string {
				return map[string]string{
					sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin,
					sandboxEnvFSHelperPath: missing,
				}
			},
			execPath:   func(string) string { return "" },
			withSecret: true,
			wantCode:   core.SandboxWiringCodeProviderUnavailable,
		},
		{
			name: "fshelper-directory",
			env: func(srtWin, secretDir, missing, dir string) map[string]string {
				return map[string]string{
					sandboxEnvUserSID: validSID, sandboxEnvSrtWinPath: srtWin,
					sandboxEnvFSHelperPath: dir,
				}
			},
			execPath:   func(string) string { return "" },
			withSecret: true,
			wantCode:   core.SandboxWiringCodeProviderUnavailable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newCmdWiringStore(t)
			tmp := t.TempDir()
			srtWin := writeSandboxTempFile(t, filepath.Join(tmp, "srt-win.exe"), "placeholder", 0o755)
			secretDir := filepath.Join(tmp, "secret-vault")
			if err := os.MkdirAll(secretDir, 0o755); err != nil {
				t.Fatal(err)
			}
			fsHelperMissing := filepath.Join(tmp, "missing-fs-helper.exe")
			fsHelperDir := filepath.Join(tmp, "fs-helper-dir")
			if err := os.MkdirAll(fsHelperDir, 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := cmdWiringConfig("")
			if tc.withSecret {
				cfg = cmdWiringConfig(secretDir)
			}
			deps := sandboxWiringDeps{
				SrtContractReader: cmdMissingSrtContractReader{},
				Getenv:            mapGetenv(tc.env(srtWin, secretDir, fsHelperMissing, fsHelperDir)),
				TrustVerifier:     &cmdFakeTrustVerifier{},
				SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
				Now:               time.Now,
			}
			rt, err := assembleSandboxRuntimeForServerWithDeps(
				context.Background(), cfg, dataRoot, zap.NewNop(), store, tc.execPath(srtWin), deps)
			if rt != nil || err == nil {
				t.Fatalf("expected fail-closed: rt=%v err=%v", rt, err)
			}
			if got := core.SandboxWiringErrorCode(err); got != tc.wantCode {
				t.Fatalf("code=%q want %q (err=%v)", got, tc.wantCode, err)
			}
			msg := err.Error()
			for _, leaked := range []string{invalidSID, validSID, srtWin, fsHelperMissing, fsHelperDir, secretDir} {
				if leaked != "" && strings.Contains(msg, leaked) {
					t.Fatalf("error leaked value %q: %q", leaked, msg)
				}
			}
			if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
				t.Fatalf("failed assembly created sandbox dir: %v", statErr)
			}
		})
	}
}

func TestSandboxWiring_RealACLAdapterSequenceAndCleanup(t *testing.T) {
	const validSID = "S-1-5-21-1-2-3-1001"
	store, dataRoot := newCmdWiringStore(t)
	work := t.TempDir()
	tmp := t.TempDir()
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srtWin := writeSandboxTempFile(t, filepath.Join(tmp, "srt-win.exe"), "placeholder", 0o755)
	fsHelper := writeSandboxTempFile(t, filepath.Join(tmp, "pieqi-helper.exe"), "placeholder", 0o755)
	runner := &sandboxFakeACLRunner{}
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv: mapGetenv(map[string]string{
			sandboxEnvUserSID:      validSID,
			sandboxEnvSrtWinPath:   srtWin,
			sandboxEnvFSHelperPath: fsHelper,
			sandboxEnvHolderPID:    "4242",
			sandboxEnvDenyHolder:   "777",
		}),
		TrustVerifier: &cmdFakeTrustVerifier{},
		SIDDiscoverer: cmdFakeSIDDiscoverer(validSID),
		ACLRunner:     runner,
		DoctorProbes:  safeSandboxWiringProbes(),
		Now:           time.Now,
	}
	cfg := cmdWiringConfig(secretDir)
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, "", deps)
	if err != nil || rt == nil {
		t.Fatalf("assemble real wiring rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()

	task, err := store.Create(&model.Task{
		ProjectID: "p-provider-wire", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: "claude", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	calls := runner.Calls()
	firstStamp, lastStamp, firstGrant := -1, -1, -1
	// 3.2 方案 B：写根 = worktree + 私有根内状态目录（home/.codebuddy/projects、tmp）。
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())
	wantWrites := []string{
		work,
		filepath.Join(privateRoot, "home", ".codebuddy", "projects"),
		filepath.Join(privateRoot, "tmp"),
	}
	grantedWrites := map[string]bool{}
	for i, c := range calls {
		joined := c.joined()
		if strings.Contains(joined, "--path") {
			t.Fatalf("srt-win CLI received unsupported --path: %+v", c.args)
		}
		if len(c.args) < 2 || c.args[0] != "acl" {
			continue
		}
		switch c.args[1] {
		case "stamp":
			if !strings.Contains(joined, "--holder-pid 777") ||
				!strings.Contains(joined, "--sandbox-user-sid "+validSID) {
				t.Fatalf("deny stamp args wrong: %+v", c.args)
			}
			var payload map[string][]string
			if err := json.Unmarshal([]byte(c.stdin), &payload); err != nil {
				t.Fatalf("stamp stdin invalid json: %v (%s)", err, c.stdin)
			}
			if len(payload["denyRead"]) == 0 && len(payload["denyWrite"]) == 0 {
				t.Fatalf("stamp payload missing deny lists: %s", c.stdin)
			}
			if firstStamp < 0 {
				firstStamp = i
			}
			lastStamp = i
		case "grant":
			if !strings.Contains(joined, "grant --persistent --holder-pid 4242 --sandbox-user-sid "+validSID) {
				t.Fatalf("grant args wrong: %+v", c.args)
			}
			var payload map[string][]string
			if err := json.Unmarshal([]byte(c.stdin), &payload); err != nil {
				t.Fatalf("grant stdin invalid json: %v (%s)", err, c.stdin)
			}
			for _, w := range payload["write"] {
				grantedWrites[strings.ToLower(filepath.Clean(w))] = true
			}
			if firstGrant < 0 {
				firstGrant = i
			}
		}
	}
	if firstStamp < 0 || lastStamp < 0 || firstGrant < 0 {
		t.Fatalf("missing stamp/grant calls: calls=%+v", calls)
	}
	for _, want := range wantWrites {
		if !grantedWrites[strings.ToLower(filepath.Clean(want))] {
			t.Fatalf("grant write roots=%v missing %s", grantedWrites, want)
		}
	}
	if lastStamp >= firstGrant {
		t.Fatalf("secret deny must precede allow ACL: lastStamp=%d firstGrant=%d calls=%+v", lastStamp, firstGrant, calls)
	}
	rows, rev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	wantRows := len(wantWrites)*3 + 1 // 每个写根 write/delete/move 三条租约 + 私有根 1 条只读租约
	if err != nil || rev == 0 || len(rows) != wantRows {
		t.Fatalf("persisted lease rows=%d rev=%d err=%v want %d", len(rows), rev, err, wantRows)
	}
	for _, r := range rows {
		if r.TaskID != task.ID || r.Attempt != 1 || r.State != string(sandbox.LeaseActive) {
			t.Fatalf("persisted row wrong: %+v", r)
		}
	}
	beforeCleanup := len(runner.Calls())
	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("CleanupTask: %v", err)
	}
	cleanupCalls := runner.Calls()[beforeCleanup:]
	forgetIdx, restoreIdx := -1, -1
	for i, c := range cleanupCalls {
		joined := c.joined()
		if strings.Contains(joined, "--path") {
			t.Fatalf("cleanup srt-win CLI received unsupported --path: %+v", c.args)
		}
		if len(c.args) >= 2 && c.args[0] == "acl" && c.args[1] == "forget" &&
			len(c.args) == 4 && c.args[2] == "--json" && strings.EqualFold(filepath.Clean(c.args[3]), filepath.Clean(work)) {
			if forgetIdx < 0 {
				forgetIdx = i
			}
		}
		if len(c.args) >= 2 && c.args[0] == "acl" && c.args[1] == "restore" {
			if restoreIdx < 0 {
				restoreIdx = i
			}
		}
	}
	if forgetIdx < 0 || restoreIdx < 0 || forgetIdx >= restoreIdx {
		t.Fatalf("cleanup must revoke/forget allow before restore deny: forget=%d restore=%d calls=%+v",
			forgetIdx, restoreIdx, cleanupCalls)
	}
	rowsAfter, _, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rowsAfter {
		if r.TaskID == task.ID && r.State != string(sandbox.LeaseRevoked) {
			t.Fatalf("lease row not revoked after cleanup: %+v", r)
		}
	}
}

func TestSandboxWiring_InjectedFactoriesUsedAndErrorsFailClosed(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	aclCalls, providerCalls := 0, 0
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv:            mapGetenv(map[string]string{sandboxEnvFSHelperPath: os.Args[0]}),
		TrustVerifier:     &cmdFakeTrustVerifier{},
		SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
		ACLBackendFactory: func() (sandbox.ACLBackend, error) {
			aclCalls++
			return sandbox.NewFakeACLBackend(), nil
		},
		ProviderFactory: func(_ context.Context, rt *core.SandboxRuntime) (*core.SandboxFSProvider, error) {
			providerCalls++
			return core.NewSandboxFSProvider(context.Background(), core.SandboxFSProviderConfig{
				HelperExe: os.Args[0],
				PlanFor:   rt.PlanForTask,
			}), nil
		},
		SecretPolicyBuilder: func(*config.Config, string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
			return func(*model.Task) ([]sandbox.DenySpec, error) { return nil, nil }, nil
		},
		DoctorProbes: safeSandboxWiringProbes(),
		Now:          time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(
		context.Background(), cmdWiringConfig(""), dataRoot, zap.NewNop(), store, "must-not-be-used", deps)
	if err != nil || rt == nil {
		t.Fatalf("injected factories assemble rt=%v err=%v", rt, err)
	}
	if aclCalls != 1 || providerCalls != 1 {
		t.Fatalf("factory calls acl=%d provider=%d want 1/1", aclCalls, providerCalls)
	}
	_ = rt.Close()

	store2, dataRoot2 := newCmdWiringStore(t)
	const secret = "sk-FACTORYSECRET1234567890"
	errDeps := deps
	errDeps.ACLBackendFactory = func() (sandbox.ACLBackend, error) {
		return nil, errors.New("factory failed token=" + secret)
	}
	rt2, err := assembleSandboxRuntimeForServerWithDeps(
		context.Background(), cmdWiringConfig(""), dataRoot2, zap.NewNop(), store2, "", errDeps)
	if rt2 != nil || core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("factory error rt=%v err=%v code=%q", rt2, err, core.SandboxWiringErrorCode(err))
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("factory error leaked secret: %q", err.Error())
	}
	if _, statErr := os.Stat(filepath.Join(dataRoot2, "sandbox")); !os.IsNotExist(statErr) {
		t.Fatalf("factory error created sandbox dir: %v", statErr)
	}
}
