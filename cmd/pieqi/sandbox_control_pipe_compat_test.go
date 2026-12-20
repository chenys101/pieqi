package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sandboxconfig "github.com/chenys101/pieqi/sandboxd/config"

	pieqiconfig "pieqi/internal/config"
)

const rootCompatSandboxSID = "S-1-5-21-1111111111-2222222222-3333333333-9999"

func uniqueCompatPipe(t *testing.T) string {
	t.Helper()
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return `\\.\pipe\pieqi-sandboxd-pieqi-compat-` + hex.EncodeToString(b[:])
}

func writeRootCompatConfig(t *testing.T, stateDir, pipe string) string {
	t.Helper()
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
	p := filepath.Join(t.TempDir(), "sandboxd-compat.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

// TestSandboxControlPipeCompatSandboxdConfig verifies that the sandboxd
// config pipe_name and pieqi's sandbox.control_plane_pipe /
// PIEQI_SANDBOX_CONTROL_PIPE_NAME resolve to the exact same validated local
// pipe name (no daemon or pipe is created here).
func TestSandboxControlPipeCompatSandboxdConfig(t *testing.T) {
	pipe := uniqueCompatPipe(t)
	stateDir := filepath.Join(t.TempDir(), "state-never-created")
	cfgPath := writeRootCompatConfig(t, stateDir, pipe)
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

	emptyEnv := func(string) string { return "" }
	pieqiCfg := &pieqiconfig.Config{Sandbox: pieqiconfig.SandboxConfig{ControlPlanePipeName: res.PipeName}}
	got, err := resolveSandboxControlPipeName(pieqiCfg, emptyEnv)
	if err != nil {
		t.Fatalf("resolveSandboxControlPipeName(config): %v", err)
	}
	if got != res.PipeName {
		t.Fatalf("pieqi pipe=%q sandboxd pipe=%q", got, res.PipeName)
	}

	envPipe := uniqueCompatPipe(t)
	gotEnv, err := resolveSandboxControlPipeName(pieqiCfg, func(k string) string {
		if k == sandboxEnvControlPipe {
			return envPipe
		}
		return ""
	})
	if err != nil || gotEnv != envPipe {
		t.Fatalf("pieqi env override pipe=%q err=%v want %q", gotEnv, err, envPipe)
	}

	// Invalid pipe names fail closed on both sides without leaking values.
	invalidPipe := "not-a-pipe-LEAK"
	if _, err := resolveSandboxControlPipeName(&pieqiconfig.Config{
		Sandbox: pieqiconfig.SandboxConfig{ControlPlanePipeName: invalidPipe},
	}, emptyEnv); err == nil {
		t.Fatal("pieqi accepted invalid control plane pipe")
	} else if strings.Contains(err.Error(), invalidPipe) {
		t.Fatalf("pieqi error leaked pipe value: %v", err)
	}
	badPath := writeRootCompatConfig(t, stateDir, invalidPipe)
	bf, err := sandboxconfig.LoadFile(badPath)
	if err != nil {
		t.Fatalf("sandboxd LoadFile invalid pipe: %v", err)
	}
	if _, err := sandboxconfig.Resolve(sandboxconfig.ResolveOptions{File: bf}); err == nil {
		t.Fatal("sandboxd accepted invalid pipe_name")
	}

	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config compatibility test created state dir or stat unexpected: %v", err)
	}
}
