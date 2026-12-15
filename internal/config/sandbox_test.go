package config

import (
	"strings"
	"testing"
)

func TestConfig_SandboxDefaultsOff(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled default must be false")
	}
	if cfg.Sandbox.G3CAudit.Enabled {
		t.Fatal("sandbox.g3c_audit.enabled default must be false")
	}
	if cfg.Sandbox.OnFailure != "" {
		t.Fatalf("sandbox.on_failure default = %q, want empty", cfg.Sandbox.OnFailure)
	}
	if len(cfg.Sandbox.MCPReadonlyTools) != 0 {
		t.Fatalf("sandbox.mcp_readonly_tools default = %v, want empty", cfg.Sandbox.MCPReadonlyTools)
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox") {
			t.Fatalf("default config should not warn about sandbox: %s", d)
		}
	}
}

func TestConfig_SandboxOnFailureFallbackWarnsAndIgnored(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  on_failure: fallback\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.OnFailure != "" {
		t.Fatalf("on_failure must be ignored/cleared, got %q", cfg.Sandbox.OnFailure)
	}
	found := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.on_failure") && strings.Contains(d, "fallback") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected deprecation warning for sandbox.on_failure=fallback, got %v", cfg.Deprecations)
	}
}

func TestConfig_SandboxUnknownOnFailureWarnsAndIgnored(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  on_failure: retry_forever\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.OnFailure != "" {
		t.Fatalf("unknown on_failure must be cleared, got %q", cfg.Sandbox.OnFailure)
	}
	found := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.on_failure") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected deprecation warning for unknown sandbox.on_failure, got %v", cfg.Deprecations)
	}
}

func TestConfig_SandboxEnableGate(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  enabled: true\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled=true must be gated off in M0-M1")
	}
	found := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.enabled") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected gate warning for sandbox.enabled=true, got %v", cfg.Deprecations)
	}
}

func TestConfig_ExampleSandboxSection(t *testing.T) {
	cfg, err := Load(exampleConfigPath)
	if err != nil {
		t.Fatalf("load example: %v", err)
	}
	if cfg.Sandbox.Enabled || cfg.Sandbox.G3CAudit.Enabled {
		t.Fatalf("example sandbox defaults wrong: %+v", cfg.Sandbox)
	}
	if len(cfg.Sandbox.MCPReadonlyTools) != 0 {
		t.Fatalf("example sandbox.mcp_readonly_tools = %v, want empty", cfg.Sandbox.MCPReadonlyTools)
	}
	if len(cfg.Deprecations) != 0 {
		t.Fatalf("example should have no deprecations, got %v", cfg.Deprecations)
	}
}

func TestConfig_SandboxMCPReadonlyToolsExplicit(t *testing.T) {
	p := writeTestConfig(t, `server:
  port: 3000
sandbox:
  mcp_readonly_tools:
    - mcp__srv__read_only
`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.Sandbox.MCPReadonlyTools) != 1 || cfg.Sandbox.MCPReadonlyTools[0] != "mcp__srv__read_only" {
		t.Fatalf("mcp_readonly_tools = %v, want explicit entry", cfg.Sandbox.MCPReadonlyTools)
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled must stay false")
	}
}
