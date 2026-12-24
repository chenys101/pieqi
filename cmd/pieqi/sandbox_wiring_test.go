package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

func TestSandboxDoctorPortConfigInjectsListeners(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Port = 3000
	cfg.Auth.Access.Enabled = true
	pc := sandboxDoctorPortConfig(cfg)
	if pc == nil || len(pc.Listeners) != 1 {
		t.Fatalf("port config=%+v", pc)
	}
	l := pc.Listeners[0]
	if l.Address != ":3000" || l.Port != 3000 || !l.Sensitive || l.AuthMode != "cf_access" {
		t.Fatalf("listener=%+v", l)
	}
	// 档 A（lean）：回到 main 的 :port 通配监听；doctor 应给出敏感端口暴露告警（非 fail）。
	warnings := doctor.AnalyzeListeners(*pc)
	if len(warnings) != 1 || warnings[0].Code != "sensitive_port_exposed" {
		t.Fatalf("wildcard listener warnings=%+v, want 1 sensitive_port_exposed", warnings)
	}
}

func TestAssembleSandboxRuntimeForServer_DisabledNoSideEffects(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := &config.Config{}
	rt, err := assembleSandboxRuntimeForServer(context.Background(), cfg, dataRoot, zap.NewNop(), nil, "")
	if err != nil || rt != nil {
		t.Fatalf("disabled rt=%v err=%v, want nil,nil", rt, err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("disabled wiring created sandbox dir: %v", err)
	}
}

func TestAssembleSandboxRuntimeForServer_MissingSIDFailClosed(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_USER_SID", "")
	// SID 未显式配置时会尝试从已安装 srt-win 的 status 发现沙箱账户；注入 fake
	// 信任验证器通过、SID 发现失败，确认仍按 fail-closed 返回 ACL backend unavailable
	//（不依赖真实机器环境）。
	srtWin := filepath.Join(t.TempDir(), "srt-win-placeholder.exe")
	if err := os.WriteFile(srtWin, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	dataRoot := t.TempDir()
	store, err := core.NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = true
	deps := defaultSandboxWiringDeps()
	deps.SrtContractReader = cmdMissingSrtContractReader{}
	deps.Getenv = mapGetenv(map[string]string{
		sandboxEnvUserSID:    "",
		sandboxEnvSrtWinPath: srtWin,
	})
	deps.TrustVerifier = &cmdFakeTrustVerifier{}
	deps.SIDDiscoverer = cmdFailingSIDDiscoverer
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, os.Args[0], deps)
	if rt != nil {
		t.Fatal("runtime must be nil when sandbox ACL identity is missing")
	}
	if core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("err=%v code=%q", err, core.SandboxWiringErrorCode(err))
	}
}

func TestAssembleSandboxRuntimeForServer_MissingSecretDenyConfigUnconfigured(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_USER_SID", "S-1-5-21-1-2-3-1001")
	srtWin := filepath.Join(t.TempDir(), "srt-win-not-executed.exe")
	if err := os.WriteFile(srtWin, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIEQI_SANDBOX_SRTWIN_PATH", srtWin)
	dataRoot := t.TempDir()
	store, err := core.NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = true
	deps := defaultSandboxWiringDeps()
	deps.SrtContractReader = cmdMissingSrtContractReader{}
	deps.Getenv = mapGetenv(map[string]string{
		sandboxEnvUserSID:    "S-1-5-21-1-2-3-1001",
		sandboxEnvSrtWinPath: srtWin,
	})
	deps.TrustVerifier = &cmdFakeTrustVerifier{}
	deps.SIDDiscoverer = cmdFakeSIDDiscoverer("S-1-5-21-1-2-3-1001")
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, os.Args[0], deps)
	if rt != nil || err == nil {
		t.Fatalf("missing secret_deny must fail closed: rt=%v err=%v", rt, err)
	}
	if code := core.SandboxWiringErrorCode(err); code != core.SandboxWiringCodeSecretPolicyUnconfigured {
		t.Fatalf("code=%q want %s (err=%v)", code, core.SandboxWiringCodeSecretPolicyUnconfigured, err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("failed policy wiring created sandbox dir: %v", err)
	}
}

func TestAssembleSandboxRuntimeForServer_DisabledIgnoresSecretDenyConfig(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = false
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
		{Path: "relative/invalid-secret-path", DenyRead: true, DenyWrite: true},
	}
	rt, err := assembleSandboxRuntimeForServer(context.Background(), cfg, dataRoot, zap.NewNop(), nil, os.Args[0])
	if err != nil || rt != nil {
		t.Fatalf("disabled sandbox must ignore secret_deny config and return nil,nil: rt=%v err=%v", rt, err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("disabled sandbox created sandbox dir: %v", err)
	}
}

func TestAssembleSandboxRuntimeForServer_BuildsSecretPolicyFromConfig(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_USER_SID", "S-1-5-21-1-2-3-1001")
	srtWin := filepath.Join(t.TempDir(), "srt-win-not-executed.exe")
	if err := os.WriteFile(srtWin, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIEQI_SANDBOX_SRTWIN_PATH", srtWin)
	dataRoot := t.TempDir()
	store, err := core.NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = true
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
		{Path: filepath.Join(t.TempDir(), "vault"), DenyRead: true, DenyWrite: true, Reason: "configured"},
	}
	orig := sandboxSecretPolicyBuilder
	t.Cleanup(func() { sandboxSecretPolicyBuilder = orig })
	called := false
	sandboxSecretPolicyBuilder = func(c *config.Config, dr string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
		called = true
		if c != cfg || dr != dataRoot {
			t.Errorf("builder args = %v/%q, want cfg/%q", c == cfg, dr, dataRoot)
		}
		return nil, &core.SandboxWiringError{Code: "test_policy_builder_stop", Detail: "stop before core assembly"}
	}
	deps := defaultSandboxWiringDeps()
	deps.SrtContractReader = cmdMissingSrtContractReader{}
	deps.Getenv = mapGetenv(map[string]string{
		sandboxEnvUserSID:    "S-1-5-21-1-2-3-1001",
		sandboxEnvSrtWinPath: srtWin,
	})
	deps.TrustVerifier = &cmdFakeTrustVerifier{}
	deps.SIDDiscoverer = cmdFakeSIDDiscoverer("S-1-5-21-1-2-3-1001")
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, os.Args[0], deps)
	if !called {
		t.Fatal("production wiring did not invoke secret policy builder")
	}
	if rt != nil || core.SandboxWiringErrorCode(err) != "test_policy_builder_stop" {
		t.Fatalf("builder error not propagated fail-closed: rt=%v err=%v", rt, err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("policy builder failure still created sandbox dir: %v", err)
	}
}

func TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv(t *testing.T) {
	cases := []struct {
		name           string
		envVal         string
		idleCfg        time.Duration
		sandboxIdleCfg time.Duration
		wantIdle       time.Duration
		wantSettle     time.Duration
	}{
		{"default-settle", "", 7 * time.Minute, 0, 7 * time.Minute, core.DefaultSandboxCancelSettleTimeout},
		{"env-valid-settle", "250ms", 7 * time.Minute, 0, 7 * time.Minute, 250 * time.Millisecond},
		{"env-zero-falls-back", "0s", 7 * time.Minute, 0, 7 * time.Minute, core.DefaultSandboxCancelSettleTimeout},
		{"env-invalid-falls-back", "not-a-duration", 7 * time.Minute, 0, 7 * time.Minute, core.DefaultSandboxCancelSettleTimeout},
		{"cfg-zero-idle-uses-default", "", 0, 0, core.DefaultSandboxIdleTTL, core.DefaultSandboxCancelSettleTimeout},
		{"sandbox-idle-ttl-wins-over-acp", "", 7 * time.Minute, 120 * time.Hour, 120 * time.Hour, core.DefaultSandboxCancelSettleTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newCmdWiringStore(t)
			tmp := t.TempDir()
			srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
			fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
			secretDir := filepath.Join(tmp, "secret-vault")
			if err := os.MkdirAll(secretDir, 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := cmdWiringConfig(secretDir)
			cfg.Pieqi.ACP.IdleTimeout = tc.idleCfg
			cfg.Sandbox.IdleTTL = tc.sandboxIdleCfg
			env := map[string]string{
				sandboxEnvUserSID:                     cmdDoctorTestSID,
				sandboxEnvSrtWinPath:                  srtWin,
				sandboxEnvFSHelperPath:                fsHelper,
				sandboxEnvHolderPID:                   "4242",
				"PIEQI_SANDBOX_CANCEL_SETTLE_TIMEOUT": tc.envVal,
			}
			deps := sandboxWiringDeps{
				SrtContractReader: cmdMissingSrtContractReader{},
				Getenv:            mapGetenv(env),
				TrustVerifier:     &cmdFakeTrustVerifier{},
				SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
				ACLRunner:         &sandboxFakeACLRunner{},
				DoctorProbeBuilder: func(_ context.Context, opts core.SandboxWiringOptions) ([]doctor.Probe, error) {
					return cmdDoctorProbeSpecsHealthy("", nil), nil
				},
				Now: time.Now,
			}
			rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
			if err != nil || rt == nil {
				t.Fatalf("assemble rt=%v err=%v", rt, err)
			}
			defer func() { _ = rt.Close() }()
			idle, settle := rt.SandboxLifecycleTimings()
			if idle != tc.wantIdle || settle != tc.wantSettle {
				t.Fatalf("timings=(%s,%s) want (%s,%s)", idle, settle, tc.wantIdle, tc.wantSettle)
			}
		})
	}
}

func TestResolveSandboxUserSID_EnvOverrideAndDiscovery(t *testing.T) {
	const envSID = "S-1-5-21-1-2-3-1001"
	const discoveredSID = "S-1-5-21-9-8-7-1006"
	verifier := &cmdFakeTrustVerifier{}
	calls := 0
	discover := func(srtWin string) (string, error) {
		calls++
		return discoveredSID, nil
	}
	// 显式 env 优先，且不触发发现；但信任验证仍必须执行。
	got, err := resolveSandboxUserSID(mapGetenv(map[string]string{sandboxEnvUserSID: envSID}), "ignored", verifier, discover)
	if err != nil || got != envSID || calls != 0 {
		t.Fatalf("env override: sid=%q err=%v calls=%d", got, err, calls)
	}
	if verifier.Calls() == 0 {
		t.Fatal("trust verifier must run even with explicit PIEQI_SANDBOX_USER_SID")
	}
	// 未设置 env → 走发现。
	got, err = resolveSandboxUserSID(mapGetenv(nil), "srt-win.exe", verifier, discover)
	if err != nil || got != discoveredSID || calls != 1 {
		t.Fatalf("discovery: sid=%q err=%v calls=%d", got, err, calls)
	}
	// 发现失败 → fail-closed。
	failingDiscover := func(string) (string, error) { return "", errors.New("boom") }
	if sid, err := resolveSandboxUserSID(mapGetenv(map[string]string{sandboxEnvUserSID: "  "}), "srt-win.exe", verifier, failingDiscover); err == nil || sid != "" {
		t.Fatalf("discovery failure must fail closed: sid=%q err=%v", sid, err)
	}
	// 信任验证失败 → fail-closed，且不得调用 SID 发现（不执行 srt-win status）。
	discoverCalls := 0
	badVerifier := &cmdFakeTrustVerifier{err: &sandbox.TrustError{
		Code:   sandbox.TrustCodeHashMismatch,
		Reason: "injected",
	}}
	_, err = resolveSandboxUserSID(mapGetenv(nil), "srt-win.exe", badVerifier, func(string) (string, error) {
		discoverCalls++
		return discoveredSID, nil
	})
	if err == nil || discoverCalls != 0 {
		t.Fatalf("trust failure: err=%v discoverCalls=%d want error/0", err, discoverCalls)
	}
}

func TestCanonicalSandboxWiringDataRoot(t *testing.T) {
	if _, err := canonicalSandboxWiringDataRoot("   "); err == nil {
		t.Fatal("empty data root must fail closed")
	}
	if _, err := canonicalSandboxWiringDataRoot(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Fatal("unresolvable data root must fail closed")
	}
	root := t.TempDir()
	got, err := canonicalSandboxWiringDataRoot(root)
	if err != nil {
		t.Fatalf("canonical root: %v", err)
	}
	want, err := sandbox.ResolveHostRealPath(root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(got, filepath.Clean(want)) {
		t.Fatalf("canonical root=%q want %q", got, want)
	}
}

func TestSandboxWiring_TrustFailureFailsClosedBeforeSIDDiscovery(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	env := map[string]string{
		// SID not set: discovery would be required if trust verification passed.
		sandboxEnvSrtWinPath:   srtWin,
		sandboxEnvFSHelperPath: fsHelper,
		sandboxEnvHolderPID:    "4242",
	}
	discoverCalls := 0
	runner := &sandboxFakeACLRunner{}
	verifier := &cmdFakeTrustVerifier{err: &sandbox.TrustError{
		Code:   sandbox.TrustCodeHashMismatch,
		Reason: "injected trust failure",
	}}
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv:            mapGetenv(env),
		TrustVerifier:     verifier,
		SIDDiscoverer: func(string) (string, error) {
			discoverCalls++
			return cmdDoctorTestSID, nil
		},
		ACLRunner: runner,
		Now:       time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
	if rt != nil || err == nil {
		t.Fatalf("trust failure must fail closed: rt=%v err=%v", rt, err)
	}
	if got := core.SandboxWiringErrorCode(err); got != core.SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("code=%q want %q (err=%v)", got, core.SandboxWiringCodeACLBackendUnavailable, err)
	}
	if discoverCalls != 0 {
		t.Fatalf("SID discoverer called %d times despite trust failure", discoverCalls)
	}
	if verifier.Calls() == 0 {
		t.Fatal("trust verifier was not called")
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("srt-win runner called despite trust failure: %+v", runner.Calls())
	}
	msg := err.Error()
	if !strings.Contains(msg, sandbox.TrustCodeHashMismatch) {
		t.Fatalf("error missing trust reason code: %q", msg)
	}
	for _, leaked := range []string{srtWin, fsHelper, secretDir, cmdDoctorTestSID} {
		if leaked != "" && strings.Contains(msg, leaked) {
			t.Fatalf("error leaked %q: %q", leaked, msg)
		}
	}
	if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
		t.Fatalf("trust failure created sandbox dir: %v", statErr)
	}
}

func TestSandboxWiring_DoctorTrustFailureFailsClosedBeforeSIDDiscovery(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	cfg := cmdWiringConfig("")
	env := map[string]string{
		sandboxEnvSrtWinPath:   srtWin,
		sandboxEnvFSHelperPath: fsHelper,
	}
	discoverCalls := 0
	verifier := &cmdFakeTrustVerifier{err: &sandbox.TrustError{
		Code:   sandbox.TrustCodeACLInsecure,
		Reason: "injected doctor trust failure",
	}}
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv:            mapGetenv(env),
		TrustVerifier:     verifier,
		SIDDiscoverer: func(string) (string, error) {
			discoverCalls++
			return cmdDoctorTestSID, nil
		},
		ACLBackendFactory: func() (sandbox.ACLBackend, error) {
			return sandbox.NewFakeACLBackend(), nil
		},
		SecretPolicyBuilder: func(*config.Config, string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
			return func(*model.Task) ([]sandbox.DenySpec, error) { return nil, nil }, nil
		},
		DoctorProbes: safeSandboxWiringProbes(),
		Now:          time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
	if rt != nil || err == nil {
		t.Fatalf("doctor trust failure must fail closed: rt=%v err=%v", rt, err)
	}
	if got := core.SandboxWiringErrorCode(err); got != core.SandboxWiringCodeDoctorConfigInvalid {
		t.Fatalf("code=%q want %q (err=%v)", got, core.SandboxWiringCodeDoctorConfigInvalid, err)
	}
	if discoverCalls != 0 {
		t.Fatalf("SID discoverer called %d times despite doctor trust failure", discoverCalls)
	}
	if verifier.Calls() == 0 {
		t.Fatal("trust verifier was not called")
	}
	if !strings.Contains(err.Error(), sandbox.TrustCodeACLInsecure) {
		t.Fatalf("error missing trust code: %q", err.Error())
	}
}

func TestSandboxWiring_FakeTrustAndSIDAvoidRealSrtWin(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	discoverCalls := 0
	runner := &sandboxFakeACLRunner{}
	verifier := &cmdFakeTrustVerifier{}
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv: mapGetenv(map[string]string{
			sandboxEnvSrtWinPath:   srtWin,
			sandboxEnvFSHelperPath: fsHelper,
			sandboxEnvHolderPID:    "4242",
		}),
		TrustVerifier: verifier,
		SIDDiscoverer: func(string) (string, error) {
			discoverCalls++
			return cmdDoctorTestSID, nil
		},
		ACLRunner:    runner,
		DoctorProbes: safeSandboxWiringProbes(),
		Now:          time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
	if err != nil || rt == nil {
		t.Fatalf("assemble with fake trust+SID rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	if verifier.Calls() == 0 {
		t.Fatal("trust verifier not called")
	}
	if discoverCalls == 0 {
		t.Fatal("fake SID discoverer not called")
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("assembly executed srt-win runner: %+v", runner.Calls())
	}
}
