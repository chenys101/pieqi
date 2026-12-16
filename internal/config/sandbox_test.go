package config

import (
	"os"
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

func TestConfig_SandboxEnableGateAndOnFailureBothWarnNeverFallback(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  enabled: true\n  on_failure: fallback\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled=true must stay gated off (no silent enable)")
	}
	if cfg.Sandbox.OnFailure != "" {
		t.Fatalf("sandbox.on_failure=fallback must be ignored, got %q", cfg.Sandbox.OnFailure)
	}
	hasEnable, hasFailure := false, false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.enabled") {
			hasEnable = true
		}
		if strings.Contains(d, "sandbox.on_failure") && strings.Contains(d, "fallback") {
			hasFailure = true
		}
	}
	if !hasEnable || !hasFailure {
		t.Fatalf("expected both enable gate and on_failure warnings, got %v", cfg.Deprecations)
	}
}

func TestConfig_ExampleHasNoSandboxOnFailure(t *testing.T) {
	b, err := os.ReadFile(exampleConfigPath)
	if err != nil {
		t.Fatalf("read example config: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "on_failure:") {
			t.Fatal("example config must not expose sandbox.on_failure")
		}
	}
}

// TestConfig_SandboxExplicitDisabledNoWarn 非沙箱显式关闭：保持关闭、不产生 sandbox 告警（非沙箱行为不变）。
func TestConfig_SandboxExplicitDisabledNoWarn(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  enabled: false\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("explicit sandbox.enabled=false must stay false")
	}
	if cfg.Sandbox.OnFailure != "" || cfg.Sandbox.G3CAudit.Enabled {
		t.Fatalf("sandbox defaults wrong: %+v", cfg.Sandbox)
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox") {
			t.Fatalf("explicit disabled config should not warn about sandbox: %s", d)
		}
	}
}

func TestConfig_SandboxG3CAuditExplicitEnabledPreserved(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: true\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Sandbox.G3CAudit.Enabled {
		t.Fatal("explicit sandbox.g3c_audit.enabled=true must be preserved (opt-in diagnostic flag)")
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled must stay false")
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.g3c_audit") {
			t.Fatalf("explicit valid g3c_audit should not warn, got %v", cfg.Deprecations)
		}
	}
}

func TestConfig_SandboxG3CAuditUnknownKeyWarnsAndIgnored(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: true\n    unknown_field: 1\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Sandbox.G3CAudit.Enabled {
		t.Fatal("valid enabled=true should stay true when unknown sibling key is ignored")
	}
	found := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.g3c_audit.unknown_field") && strings.Contains(d, "未知") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected unknown-field warning for sandbox.g3c_audit.unknown_field, got %v", cfg.Deprecations)
	}
}

func TestConfig_SandboxG3CAuditInvalidTypeWarnsAndDisabled(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"non_bool_string", "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: \"yes\"\n"},
		{"int_value", "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: 1\n"},
		{"list_value", "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: [true]\n"},
		{"section_bool", "server:\n  port: 3000\nsandbox:\n  g3c_audit: true\n"},
		{"section_string", "server:\n  port: 3000\nsandbox:\n  g3c_audit: \"bogus\"\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTestConfig(t, tc.body)
			cfg, err := Load(p)
			if err != nil {
				t.Fatalf("load should not fail on invalid g3c_audit type, got %v", err)
			}
			if cfg.Sandbox.G3CAudit.Enabled {
				t.Fatal("invalid g3c_audit value must be forced to false")
			}
			found := false
			for _, d := range cfg.Deprecations {
				if strings.Contains(d, "sandbox.g3c_audit") {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected warning for invalid g3c_audit config, got %v", cfg.Deprecations)
			}
		})
	}
}

func TestConfig_SandboxG3CAuditBoolStringAccepted(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  g3c_audit:\n    enabled: \"true\"\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Sandbox.G3CAudit.Enabled {
		t.Fatal("parseable bool string should be accepted")
	}
}
