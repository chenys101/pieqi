package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestSandboxWiring_UnifiedResolverInjectedOnceAndFlows(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	resolver := cmdTestSrtWinResolver(srtWin)
	resolver.result.Source = sandbox.SrtWinSourceRegistry
	resolver.result.Version = "1.2.3"
	resolver.result.Warning = "test warning"
	discoverPath := ""
	runner := &sandboxFakeACLRunner{}
	var captured core.SandboxWiringOptions
	coreObs, logs := observer.New(zap.InfoLevel)
	logger := zap.New(coreObs)
	deps := sandboxWiringDeps{
		Getenv: mapGetenv(map[string]string{
			sandboxEnvFSHelperPath: fsHelper,
			sandboxEnvHolderPID:    "4242",
		}),
		TrustVerifier:  &cmdFakeTrustVerifier{},
		SrtWinResolver: resolver,
		SIDDiscoverer: func(path string) (string, error) {
			discoverPath = path
			return cmdDoctorTestSID, nil
		},
		ACLRunner: runner,
		ACLBackendFactory: func() (sandbox.ACLBackend, error) {
			return sandbox.NewFakeACLBackend(), nil
		},
		DoctorProbeBuilder: func(_ context.Context, opts core.SandboxWiringOptions) ([]doctor.Probe, error) {
			captured = opts
			return cmdDoctorProbeSpecsHealthy("", nil), nil
		},
		Now: time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, logger, store, fsHelper, deps)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	if resolver.Calls() != 1 {
		t.Fatalf("resolver calls=%d want 1", resolver.Calls())
	}
	if discoverPath != srtWin {
		t.Fatalf("SID discoverer path=%q want resolved %q", discoverPath, srtWin)
	}
	if captured.DoctorSrtWinPath != srtWin || captured.TransportSrtWinPath != srtWin {
		t.Fatalf("resolved path not propagated: doctor=%q transport=%q", captured.DoctorSrtWinPath, captured.TransportSrtWinPath)
	}
	if captured.DoctorSandboxSID != cmdDoctorTestSID || captured.TransportSandboxSID != cmdDoctorTestSID {
		t.Fatalf("resolved SID not propagated: doctor=%q transport=%q", captured.DoctorSandboxSID, captured.TransportSandboxSID)
	}
	if calls := runner.Calls(); len(calls) != 0 {
		t.Fatalf("assembly executed real srt-win runner: %+v", calls)
	}
	foundSource := false
	for _, e := range logs.All() {
		if strings.Contains(e.Message, "sandbox srt-win resolved") {
			if v, ok := e.ContextMap()["source"]; ok && v == string(sandbox.SrtWinSourceRegistry) {
				foundSource = true
			}
		}
	}
	if !foundSource {
		t.Fatalf("resolver source not logged; logs=%+v", logs.All())
	}
}

func TestSandboxWiring_ResolverFailureFailClosedCodes(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolver := &cmdFakeSrtWinResolver{err: &sandbox.ResolverError{
		Code:   sandbox.ResolverCodeContractIncomplete,
		Reason: "injected",
	}}
	deps := sandboxWiringDeps{
		Getenv: mapGetenv(map[string]string{
			sandboxEnvFSHelperPath: fsHelper,
			sandboxEnvHolderPID:    "4242",
		}),
		TrustVerifier:  &cmdFakeTrustVerifier{},
		SrtWinResolver: resolver,
		SIDDiscoverer:  cmdFakeSIDDiscoverer(cmdDoctorTestSID),
		ACLRunner:      &sandboxFakeACLRunner{},
		ACLBackendFactory: func() (sandbox.ACLBackend, error) {
			return sandbox.NewFakeACLBackend(), nil
		},
		DoctorProbeBuilder: func(context.Context, core.SandboxWiringOptions) ([]doctor.Probe, error) {
			return cmdDoctorProbeSpecsHealthy("", nil), nil
		},
		Now: time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cmdWiringConfig(secretDir), dataRoot, zap.NewNop(), store, fsHelper, deps)
	if rt != nil || core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeDoctorConfigInvalid {
		t.Fatalf("factory-injected resolver failure rt=%v err=%v code=%q", rt, err, core.SandboxWiringErrorCode(err))
	}
	if !strings.Contains(err.Error(), sandbox.ResolverCodeContractIncomplete) {
		t.Fatalf("error missing resolver code: %q", err.Error())
	}

	store2, dataRoot2 := newCmdWiringStore(t)
	deps2 := deps
	deps2.ACLBackendFactory = nil
	deps2.Getenv = mapGetenv(map[string]string{
		sandboxEnvUserSID:      cmdDoctorTestSID,
		sandboxEnvFSHelperPath: fsHelper,
		sandboxEnvHolderPID:    "4242",
	})
	rt2, err2 := assembleSandboxRuntimeForServerWithDeps(context.Background(), cmdWiringConfig(secretDir), dataRoot2, zap.NewNop(), store2, fsHelper, deps2)
	if rt2 != nil || core.SandboxWiringErrorCode(err2) != core.SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("production resolver failure rt=%v err=%v code=%q", rt2, err2, core.SandboxWiringErrorCode(err2))
	}
	if !strings.Contains(err2.Error(), sandbox.ResolverCodeContractIncomplete) {
		t.Fatalf("error missing resolver code: %q", err2.Error())
	}
}
