package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/config"
	"pieqi/internal/core"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

func TestSandboxDoctorPortConfigInjectsListeners(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.ListenAddr = "127.0.0.1"
	cfg.Server.Port = 3000
	cfg.Auth.Access.Enabled = true
	pc := sandboxDoctorPortConfig(cfg)
	if pc == nil || len(pc.Listeners) != 1 {
		t.Fatalf("port config=%+v", pc)
	}
	l := pc.Listeners[0]
	if l.Address != "127.0.0.1:3000" || l.Port != 3000 || !l.Sensitive || l.AuthMode != "cf_access" {
		t.Fatalf("listener=%+v", l)
	}
	if warnings := doctor.AnalyzeListeners(*pc); len(warnings) != 0 {
		t.Fatalf("loopback authenticated listener should not warn: %+v", warnings)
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
	dataRoot := t.TempDir()
	store, err := core.NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := &config.Config{}
	cfg.Sandbox.Enabled = true
	rt, err := assembleSandboxRuntimeForServer(context.Background(), cfg, dataRoot, zap.NewNop(), store, os.Args[0])
	if rt != nil {
		t.Fatal("runtime must be nil when sandbox ACL identity is missing")
	}
	if core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("err=%v code=%q", err, core.SandboxWiringErrorCode(err))
	}
}
