//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	sandboxconfig "github.com/chenys101/pieqi/sandboxd/config"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/daemon"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"

	pieqiconfig "pieqi/internal/config"
)

// TestSandboxControlPipeCompatDaemonDial starts a foreground sandboxd daemon
// from a config file in this process using a temporary state dir + unique
// temporary named pipe, then verifies that pieqi's configured pipe name
// resolves identically and that the doctor controlplane.reachable probe dials
// it successfully with the current user. No real pieqi service, port 3000,
// srt-win or system service is touched.
func TestSandboxControlPipeCompatDaemonDial(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	pipe := uniqueCompatPipe(t)

	user, err := (lifecycle.OSProbe{}).CurrentUser()
	if err != nil {
		t.Fatalf("CurrentUser: %v", err)
	}
	store, err := lifecycle.NewStore(stateDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now()
	if err := store.Save(lifecycle.PersistedState{
		State:            lifecycle.StateInstalled,
		InstalledVersion: version.Version,
		ContractVersion:  version.ContractVersion(),
		UpdatedAt:        now,
		Consent:          &lifecycle.ConsentRecord{Version: lifecycle.ConsentVersion, User: user, GrantedAt: now},
	}); err != nil {
		t.Fatalf("Store.Save: %v", err)
	}

	m := map[string]any{
		"schema_version": 1,
		"state_dir":      stateDir,
		"pipe_name":      pipe,
		"sandbox_sids":   []string{rootCompatSandboxSID},
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "sandboxd-compat.json")
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	f, err := sandboxconfig.LoadFile(cfgPath)
	if err != nil {
		t.Fatalf("sandboxd LoadFile: %v", err)
	}
	res, err := sandboxconfig.Resolve(sandboxconfig.ResolveOptions{File: f})
	if err != nil {
		t.Fatalf("sandboxd Resolve: %v", err)
	}
	if res.PipeName != pipe {
		t.Fatalf("resolved pipe=%q want %q", res.PipeName, pipe)
	}

	pieqiCfg := &pieqiconfig.Config{Sandbox: pieqiconfig.SandboxConfig{ControlPlanePipeName: res.PipeName}}
	pieqiPipe, err := resolveSandboxControlPipeName(pieqiCfg, func(string) string { return "" })
	if err != nil {
		t.Fatalf("resolveSandboxControlPipeName: %v", err)
	}
	if pieqiPipe != pipe {
		t.Fatalf("pieqi pipe=%q sandboxd pipe=%q", pieqiPipe, pipe)
	}

	d, err := daemon.New(res.DaemonConfig())
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = d.Stop()
	})

	deadline := time.Now().Add(4 * time.Second)
	for {
		st, dialErr := controlpipe.Dial(pipe, 80*time.Millisecond)
		if dialErr == nil {
			_ = st.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("configured sandboxd pipe never became dialable: %v", dialErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	probes, err := doctor.RealWindowsProbes(doctor.RealProbeConfig{
		TempRoot:             t.TempDir(),
		ControlPlanePipeName: pieqiPipe,
		ControlPlaneTimeout:  2 * time.Second,
		SandboxSID:           rootCompatSandboxSID,
	})
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	var out doctor.Outcome
	found := false
	for _, p := range probes {
		if p.Spec().Name == doctor.ProbeControlPlaneReachable {
			found = true
			out = p.Run(context.Background())
			break
		}
	}
	if !found {
		t.Fatal("controlplane.reachable probe not found")
	}
	if out.Status != doctor.StatusPass {
		t.Fatalf("controlplane.reachable against configured daemon = %+v", out)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon Run error on cancel: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("daemon Run did not return after ctx cancel")
	}
	st, dialErr := controlpipe.Dial(pipe, 150*time.Millisecond)
	if dialErr == nil {
		_ = st.Close()
		t.Fatal("pipe still connectable after daemon stop")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "lifecycle.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lifecycle lock not released: %v", err)
	}
}
