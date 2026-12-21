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

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

const cmdWiringEnvPipe = "\\\\.\\pipe\\pieqi-doctor-env-test"
const cmdDoctorTestSID = "S-1-5-21-1-2-3-1001"

func writeCmdDoctorExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("placeholder"), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func cmdDoctorProbeSpecsHealthy(overrideName string, override func(doctor.ProbeSpec) doctor.Probe) []doctor.Probe {
	specs := doctor.StandardProbeSpecs()
	out := make([]doctor.Probe, 0, len(specs))
	for _, spec := range specs {
		s := spec
		if s.Name == overrideName && override != nil {
			out = append(out, override(s))
			continue
		}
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

func TestSandboxWiring_DoctorProbeConfigInjectionMapping(t *testing.T) {
	cases := []struct {
		name     string
		cfgPipe  string
		envPipe  string
		wantPipe string
	}{
		{"config pipe fallback", cmdWiringTestPipe, "", cmdWiringTestPipe},
		{"env pipe overrides config", cmdWiringTestPipe, cmdWiringEnvPipe, cmdWiringEnvPipe},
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
			cfg.Server.Port = 3999
			cfg.Sandbox.ControlPlanePipeName = tc.cfgPipe
			env := map[string]string{
				sandboxEnvUserSID:      cmdDoctorTestSID,
				sandboxEnvSrtWinPath:   srtWin,
				sandboxEnvFSHelperPath: fsHelper,
				sandboxEnvHolderPID:    "4242",
			}
			if tc.envPipe != "" {
				env[sandboxEnvControlPipe] = tc.envPipe
			}
			runner := &sandboxFakeACLRunner{}
			var captured core.SandboxWiringOptions
			called := false
			deps := sandboxWiringDeps{
				SrtContractReader: cmdMissingSrtContractReader{},
				Getenv:            mapGetenv(env),
				TrustVerifier:     &cmdFakeTrustVerifier{},
				SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
				ACLRunner:         runner,
				DoctorProbeBuilder: func(_ context.Context, opts core.SandboxWiringOptions) ([]doctor.Probe, error) {
					called = true
					captured = opts
					return cmdDoctorProbeSpecsHealthy("", nil), nil
				},
				Now: time.Now,
			}
			rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, "", deps)
			if err != nil || rt == nil {
				t.Fatalf("assemble with fake probes rt=%v err=%v", rt, err)
			}
			defer func() { _ = rt.Close() }()
			if !called {
				t.Fatal("DoctorProbeBuilder was not called")
			}
			if captured.DoctorFSHelperExe != fsHelper {
				t.Fatalf("DoctorFSHelperExe=%q want %q", captured.DoctorFSHelperExe, fsHelper)
			}
			if len(captured.DoctorFSHelperArgs) != 1 || captured.DoctorFSHelperArgs[0] != "fs-helper" {
				t.Fatalf("DoctorFSHelperArgs=%v want [fs-helper]", captured.DoctorFSHelperArgs)
			}
			if captured.DoctorTokenProbeExe != fsHelper {
				t.Fatalf("DoctorTokenProbeExe=%q want fallback helper %q", captured.DoctorTokenProbeExe, fsHelper)
			}
			if captured.DoctorControlPlanePipeName != tc.wantPipe {
				t.Fatalf("DoctorControlPlanePipeName=%q want %q", captured.DoctorControlPlanePipeName, tc.wantPipe)
			}
			if captured.DoctorSrtWinPath != srtWin {
				t.Fatalf("DoctorSrtWinPath=%q want %q", captured.DoctorSrtWinPath, srtWin)
			}
			if captured.DoctorSandboxSID != cmdDoctorTestSID {
				t.Fatalf("DoctorSandboxSID=%q want %q", captured.DoctorSandboxSID, cmdDoctorTestSID)
			}
			if captured.DoctorHolderPID != 4242 {
				t.Fatalf("DoctorHolderPID=%d want 4242", captured.DoctorHolderPID)
			}
			if captured.DoctorListeners == nil || len(captured.DoctorListeners.Listeners) != 1 ||
				captured.DoctorListeners.Listeners[0].Port != 3999 ||
				captured.DoctorListeners.Listeners[0].Address != ":3999" {
				t.Fatalf("DoctorListeners=%+v", captured.DoctorListeners)
			}
			if calls := runner.Calls(); len(calls) != 0 {
				t.Fatalf("fake probes assembly must not execute srt-win, calls=%+v", calls)
			}
		})
	}
}

func TestSandboxWiring_DoctorProbeConfigDefaultFSHelperUsesExecPath(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-self.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	var captured core.SandboxWiringOptions
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv: mapGetenv(map[string]string{
			sandboxEnvUserSID:    cmdDoctorTestSID,
			sandboxEnvSrtWinPath: srtWin,
		}),
		TrustVerifier: &cmdFakeTrustVerifier{},
		SIDDiscoverer: cmdFakeSIDDiscoverer(cmdDoctorTestSID),
		ACLRunner:     &sandboxFakeACLRunner{},
		DoctorProbeBuilder: func(_ context.Context, opts core.SandboxWiringOptions) ([]doctor.Probe, error) {
			captured = opts
			return cmdDoctorProbeSpecsHealthy("", nil), nil
		},
		Now: time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	if captured.DoctorFSHelperExe != fsHelper {
		t.Fatalf("default fs-helper exe=%q want execPath %q", captured.DoctorFSHelperExe, fsHelper)
	}
	if len(captured.DoctorFSHelperArgs) != 1 || captured.DoctorFSHelperArgs[0] != "fs-helper" {
		t.Fatalf("default fs-helper args=%v want [fs-helper]", captured.DoctorFSHelperArgs)
	}
	if captured.DoctorTokenProbeExe != fsHelper {
		t.Fatalf("default token probe exe=%q want execPath %q", captured.DoctorTokenProbeExe, fsHelper)
	}
}

func TestSandboxWiring_DoctorConfigPipeFailClosed(t *testing.T) {
	cases := []struct {
		name       string
		cfgPipe    string
		envPipe    string
		leak       string
		wantErrSub string
	}{
		{"missing-pipe", "", "", "", "control plane pipe name is not configured"},
		{"invalid-config-pipe", "not-a-pipe-LEAKME", "", "not-a-pipe-LEAKME", "control plane pipe name is invalid"},
		{"invalid-env-pipe", cmdWiringTestPipe, "SK-PIPE-SECRET-LEAKME", "SK-PIPE-SECRET-LEAKME", "control plane pipe name is invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newCmdWiringStore(t)
			tmp := t.TempDir()
			fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
			secretDir := filepath.Join(tmp, "secret-vault")
			if err := os.MkdirAll(secretDir, 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := cmdWiringConfig(secretDir)
			cfg.Sandbox.ControlPlanePipeName = tc.cfgPipe
			env := map[string]string{sandboxEnvFSHelperPath: fsHelper}
			if tc.envPipe != "" {
				env[sandboxEnvControlPipe] = tc.envPipe
			}
			probeCalls := 0
			sidDiscoverCalls := 0
			runner := &sandboxFakeACLRunner{}
			resolver := cmdTestSrtWinResolver(filepath.Join(tmp, "srt-win.exe"))
			deps := sandboxWiringDeps{
				SrtContractReader: cmdMissingSrtContractReader{},
				Getenv:            mapGetenv(env),
				TrustVerifier:     &cmdFakeTrustVerifier{},
				SrtWinResolver:    resolver,
				SIDDiscoverer: func(string) (string, error) {
					sidDiscoverCalls++
					return cmdDoctorTestSID, nil
				},
				ACLRunner: runner,
				ACLBackendFactory: func() (sandbox.ACLBackend, error) {
					return sandbox.NewFakeACLBackend(), nil
				},
				DoctorProbes: safeSandboxWiringProbes(),
				DoctorProbeBuilder: func(context.Context, core.SandboxWiringOptions) ([]doctor.Probe, error) {
					probeCalls++
					return safeSandboxWiringProbes(), nil
				},
				Now: time.Now,
			}
			rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, "", deps)
			if rt != nil || err == nil {
				t.Fatalf("expected fail-closed: rt=%v err=%v", rt, err)
			}
			if got := core.SandboxWiringErrorCode(err); got != core.SandboxWiringCodeDoctorConfigInvalid {
				t.Fatalf("code=%q want %q (err=%v)", got, core.SandboxWiringCodeDoctorConfigInvalid, err)
			}
			if !strings.Contains(err.Error(), tc.wantErrSub) {
				t.Fatalf("error %q does not prove pipe validation path ran (want %q)", err.Error(), tc.wantErrSub)
			}
			if sidDiscoverCalls != 1 {
				t.Fatalf("injected SID discoverer calls=%d want 1 (SID resolved before pipe validation)", sidDiscoverCalls)
			}
			if resolver.Calls() != 1 {
				t.Fatalf("injected resolver calls=%d want 1", resolver.Calls())
			}
			if calls := runner.Calls(); len(calls) != 0 {
				t.Fatalf("real srt-win runner called in injected path: %+v", calls)
			}
			if probeCalls != 0 {
				t.Fatalf("doctor probe builder called before config validation: %d", probeCalls)
			}
			if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
				t.Fatalf("doctor config failure created sandbox dir: %v", statErr)
			}
			if tc.leak != "" && strings.Contains(err.Error(), tc.leak) {
				t.Fatalf("error leaked pipe/config value %q: %q", tc.leak, err.Error())
			}
		})
	}
}

func TestSandboxWiring_DoctorConfigFSHelperFailClosedWithProviderFactory(t *testing.T) {
	cases := []struct {
		name     string
		envValue func(tmp string) string
		execPath func(tmp string) string
		leak     string
	}{
		{"missing-env-and-exec", func(string) string { return "" }, func(string) string { return "" }, ""},
		{"missing-env-path", func(tmp string) string { return filepath.Join(tmp, "missing-helper.exe") }, func(string) string { return "" }, "missing-helper.exe"},
		{"helper-directory", func(tmp string) string { return tmp }, func(string) string { return "" }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newCmdWiringStore(t)
			tmp := t.TempDir()
			secretDir := filepath.Join(tmp, "secret-vault")
			if err := os.MkdirAll(secretDir, 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := cmdWiringConfig(secretDir)
			env := map[string]string{}
			if v := tc.envValue(tmp); v != "" {
				env[sandboxEnvFSHelperPath] = v
			}
			providerCalls := 0
			deps := sandboxWiringDeps{
				SrtContractReader: cmdMissingSrtContractReader{},
				Getenv:            mapGetenv(env),
				TrustVerifier:     &cmdFakeTrustVerifier{},
				SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
				ACLBackendFactory: func() (sandbox.ACLBackend, error) {
					return sandbox.NewFakeACLBackend(), nil
				},
				ProviderFactory: func(context.Context, *core.SandboxRuntime) (*core.SandboxFSProvider, error) {
					providerCalls++
					return nil, errors.New("provider factory must not be called")
				},
				DoctorProbes: safeSandboxWiringProbes(),
				Now:          time.Now,
			}
			rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, tc.execPath(tmp), deps)
			if rt != nil || err == nil {
				t.Fatalf("expected fail-closed: rt=%v err=%v", rt, err)
			}
			if got := core.SandboxWiringErrorCode(err); got != core.SandboxWiringCodeProviderUnavailable {
				t.Fatalf("code=%q want %q (err=%v)", got, core.SandboxWiringCodeProviderUnavailable, err)
			}
			if providerCalls != 0 {
				t.Fatalf("provider factory called despite helper resolution failure: %d", providerCalls)
			}
			if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
				t.Fatalf("doctor fs-helper config failure created sandbox dir: %v", statErr)
			}
			if tc.leak != "" && strings.Contains(err.Error(), tc.leak) {
				t.Fatalf("error leaked helper path %q: %q", tc.leak, err.Error())
			}
		})
	}
}

func TestSandboxWiring_DoctorProbeFailureMatrixFailClosed(t *testing.T) {
	cases := []struct {
		name       string
		probeName  string
		makeProbe  func(doctor.ProbeSpec) doctor.Probe
		wantReason string
	}{
		{
			name:      "required-probe-fail",
			probeName: doctor.ProbeFSHelperReachable,
			makeProbe: func(s doctor.ProbeSpec) doctor.Probe {
				return doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
					return doctor.Outcome{Status: doctor.StatusFail, ReasonCode: "fshelper_timeout", Evidence: "fs-helper timed out"}
				})
			},
			wantReason: "fshelper_timeout",
		},
		{
			name:      "controlplane-unreachable",
			probeName: doctor.ProbeControlPlaneReachable,
			makeProbe: func(s doctor.ProbeSpec) doctor.Probe {
				return doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
					return doctor.Outcome{Status: doctor.StatusFail, ReasonCode: "controlplane_unreachable", Evidence: "dial failed"}
				})
			},
			wantReason: "controlplane_unreachable",
		},
		{
			name:      "network-no-host-baseline",
			probeName: doctor.ProbeNetworkOutboundDenied,
			makeProbe: func(s doctor.ProbeSpec) doctor.Probe {
				return doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
					return doctor.Outcome{
						Status:       doctor.StatusFail,
						ReasonCode:   "inconclusive_no_host_baseline",
						Evidence:     "inconclusive: host baseline unavailable",
						DenialSource: contract.DenialSourceToolBestEffort,
					}
				})
			},
			wantReason: "inconclusive_no_host_baseline",
		},
		{
			name:      "probe-timeout",
			probeName: doctor.ProbeControlPlaneReachable,
			makeProbe: func(s doctor.ProbeSpec) doctor.Probe {
				s.Timeout = 20 * time.Millisecond
				return doctor.NewFuncProbe(s, func(ctx context.Context) doctor.Outcome {
					<-ctx.Done()
					return doctor.Outcome{Status: doctor.StatusFail, ReasonCode: "late_failure"}
				})
			},
			wantReason: "probe_timeout",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newCmdWiringStore(t)
			tmp := t.TempDir()
			fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
			cfg := cmdWiringConfig("")
			providerCalls := 0
			deps := sandboxWiringDeps{
				SrtContractReader: cmdMissingSrtContractReader{},
				Getenv:            mapGetenv(map[string]string{sandboxEnvFSHelperPath: fsHelper}),
				TrustVerifier:     &cmdFakeTrustVerifier{},
				SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
				ACLBackendFactory: func() (sandbox.ACLBackend, error) {
					return sandbox.NewFakeACLBackend(), nil
				},
				SecretPolicyBuilder: func(*config.Config, string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
					return func(*model.Task) ([]sandbox.DenySpec, error) { return nil, nil }, nil
				},
				ProviderFactory: func(context.Context, *core.SandboxRuntime) (*core.SandboxFSProvider, error) {
					providerCalls++
					return nil, errors.New("provider must not be constructed on doctor failure")
				},
				DoctorProbes: cmdDoctorProbeSpecsHealthy(tc.probeName, tc.makeProbe),
				Now:          time.Now,
			}
			rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, "", deps)
			if rt != nil || err == nil {
				t.Fatalf("expected fail-closed: rt=%v err=%v", rt, err)
			}
			if got := core.SandboxWiringErrorCode(err); got != core.SandboxWiringCodeDoctorUnhealthy {
				t.Fatalf("code=%q want %q (err=%v)", got, core.SandboxWiringCodeDoctorUnhealthy, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.probeName) || !strings.Contains(msg, tc.wantReason) {
				t.Fatalf("error detail missing probe/reason: %q want %s/%s", msg, tc.probeName, tc.wantReason)
			}
			if providerCalls != 0 {
				t.Fatalf("provider constructed despite doctor failure: %d", providerCalls)
			}
			rows, _, lerr := store.SandboxLeaseRepo().ListSandboxLeases()
			if lerr != nil {
				t.Fatalf("list sandbox leases: %v", lerr)
			}
			if len(rows) != 0 {
				t.Fatalf("doctor failure persisted lease rows: %+v", rows)
			}
		})
	}
}

func TestSandboxWiring_DisabledIgnoresDoctorConfigAndDoesNotReadEnv(t *testing.T) {
	dataRoot := t.TempDir()
	getenvCalls := 0
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = false
	cfg.Sandbox.ControlPlanePipeName = "invalid-pipe-should-be-ignored"
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), nil, "",
		sandboxWiringDeps{Getenv: func(string) string {
			getenvCalls++
			return "should-not-be-read"
		}})
	if rt != nil || err != nil {
		t.Fatalf("disabled wiring rt=%v err=%v want nil,nil", rt, err)
	}
	if getenvCalls != 0 {
		t.Fatalf("disabled wiring read env %d times", getenvCalls)
	}
	if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
		t.Fatalf("disabled wiring created sandbox dir: %v", statErr)
	}
}

func TestSandboxWiring_DoctorSelfTestProviderSeam(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	deps := sandboxWiringDeps{
		SrtContractReader: cmdMissingSrtContractReader{},
		Getenv:            mapGetenv(map[string]string{sandboxEnvFSHelperPath: fsHelper}),
		TrustVerifier:     &cmdFakeTrustVerifier{},
		SIDDiscoverer:     cmdFakeSIDDiscoverer(cmdDoctorTestSID),
		ACLBackendFactory: func() (sandbox.ACLBackend, error) {
			return sandbox.NewFakeACLBackend(), nil
		},
		SecretPolicyBuilder: func(*config.Config, string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
			return func(*model.Task) ([]sandbox.DenySpec, error) { return nil, nil }, nil
		},
		DoctorProbes: cmdDoctorProbeSpecsHealthy("", nil),
		Now:          time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cmdWiringConfig(""), dataRoot, zap.NewNop(), store, "", deps)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	provider := rt.DoctorSelfTestProvider()
	if provider == nil {
		t.Fatal("runtime did not return doctor selftest provider seam")
	}
	rep, err := provider.RunSelfTest(context.Background(), contract.SelfTestRequest{RequestID: "st-wiring", TimeoutMS: 1000})
	if err != nil {
		t.Fatalf("RunSelfTest: %v", err)
	}
	if len(rep.Items) != len(doctor.StandardProbeSpecs()) {
		t.Fatalf("selftest items=%d want %d", len(rep.Items), len(doctor.StandardProbeSpecs()))
	}
	for _, it := range rep.Items {
		if it.Status != doctor.StatusPass {
			t.Fatalf("selftest item %s=%s", it.Name, it.Status)
		}
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("close runtime: %v", err)
	}
	if _, err := provider.RunSelfTest(context.Background(), contract.SelfTestRequest{RequestID: "st-closed", TimeoutMS: 1000}); err == nil {
		t.Fatal("closed runtime selftest provider must fail closed")
	}
	var nilRT *core.SandboxRuntime
	if _, err := nilRT.DoctorSelfTestProvider().RunSelfTest(context.Background(), contract.SelfTestRequest{RequestID: "st-nil", TimeoutMS: 1000}); err == nil {
		t.Fatal("nil runtime selftest provider must fail closed")
	}
}

func TestSandboxWiring_DoctorTokenProbeExecPathAndFailClosed(t *testing.T) {
	tmp := t.TempDir()
	execPath := writeCmdDoctorExecutable(t, tmp, "pieqi-main.exe")
	helper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	cfg.Sandbox.ControlPlanePipeName = cmdWiringTestPipe
	env := map[string]string{
		sandboxEnvUserSID:      cmdDoctorTestSID,
		sandboxEnvFSHelperPath: helper,
	}
	doctorCfg, err := resolveSandboxDoctorWiringConfig(cfg, mapGetenv(env), helper, []string{"fs-helper"}, 4242, execPath, &cmdFakeTrustVerifier{}, cmdFakeSIDDiscoverer(cmdDoctorTestSID))
	if err != nil {
		t.Fatalf("resolveSandboxDoctorWiringConfig: %v", err)
	}
	if doctorCfg.TokenProbeExe != execPath {
		t.Fatalf("TokenProbeExe=%q want execPath %q", doctorCfg.TokenProbeExe, execPath)
	}
	if doctorCfg.FSHelperExe != helper {
		t.Fatalf("FSHelperExe=%q want env helper %q", doctorCfg.FSHelperExe, helper)
	}
	doctorCfg, err = resolveSandboxDoctorWiringConfig(cfg, mapGetenv(env), helper, []string{"fs-helper"}, 4242, "", &cmdFakeTrustVerifier{}, cmdFakeSIDDiscoverer(cmdDoctorTestSID))
	if err != nil {
		t.Fatalf("fallback resolve: %v", err)
	}
	if doctorCfg.TokenProbeExe != helper {
		t.Fatalf("fallback TokenProbeExe=%q want helper %q", doctorCfg.TokenProbeExe, helper)
	}
	if _, err := resolveSandboxDoctorWiringConfig(cfg, mapGetenv(env), filepath.Join(tmp, "missing.exe"), []string{"fs-helper"}, 4242, "", &cmdFakeTrustVerifier{}, cmdFakeSIDDiscoverer(cmdDoctorTestSID)); err == nil {
		t.Fatal("expected fail-closed when no token probe executable is available")
	}
}

func TestSandboxWiring_DoctorProbeTimeoutEnv(t *testing.T) {
	helper := writeCmdDoctorExecutable(t, t.TempDir(), "pieqi-helper.exe")
	base := map[string]string{
		sandboxEnvUserSID:     cmdDoctorTestSID,
		sandboxEnvSrtWinPath:  `C:\\ProgramData\\pqsrt\\srt-win.exe`,
		sandboxEnvControlPipe: cmdWiringTestPipe,
	}
	cases := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{"unset keeps default", "", 0, false},
		{"7s wired", "7s", 7 * time.Second, false},
		{"invalid fails closed", "nope", 0, true},
		{"non-positive fails closed", "0s", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range base {
				env[k] = v
			}
			if tc.raw != "" {
				env[sandboxEnvDoctorProbeTimeout] = tc.raw
			}
			cfg, err := resolveSandboxDoctorWiringConfig(cmdWiringConfig(t.TempDir()), mapGetenv(env), helper, []string{"fs-helper"}, 1, helper, &cmdFakeTrustVerifier{}, cmdFakeSIDDiscoverer(cmdDoctorTestSID))
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected fail-closed error for invalid probe timeout")
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if cfg.ProbeTimeout != tc.want {
				t.Fatalf("ProbeTimeout=%s want %s", cfg.ProbeTimeout, tc.want)
			}
		})
	}
}
