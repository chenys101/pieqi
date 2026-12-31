package config

import (
	"os"
	"path/filepath"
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
	if cfg.Sandbox.ControlPlanePipeName != "" {
		t.Fatalf("sandbox.control_plane_pipe default = %q, want empty (fail-closed)", cfg.Sandbox.ControlPlanePipeName)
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

func TestConfig_SandboxEnabledPreserved(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  enabled: true\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled=true must be preserved (M5-6 production wiring is fail-closed at startup)")
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.enabled") {
			t.Fatalf("unexpected deprecation for sandbox.enabled: %v", cfg.Deprecations)
		}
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
	if len(cfg.Sandbox.SecretDeny) != 0 {
		t.Fatalf("example sandbox.secret_deny default should be empty (documented as commented example), got %+v", cfg.Sandbox.SecretDeny)
	}
	if cfg.Sandbox.ControlPlanePipeName != "" {
		t.Fatalf("example sandbox.control_plane_pipe default = %q, want empty (fail-closed)", cfg.Sandbox.ControlPlanePipeName)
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

func TestConfig_SandboxEnabledAndOnFailureNoFallback(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  enabled: true\n  on_failure: fallback\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled=true must be preserved (no silent disable)")
	}
	if cfg.Sandbox.OnFailure != "" {
		t.Fatalf("sandbox.on_failure=fallback must be ignored, got %q", cfg.Sandbox.OnFailure)
	}
	hasFailure := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox.enabled") {
			t.Fatalf("unexpected enable deprecation: %v", cfg.Deprecations)
		}
		if strings.Contains(d, "sandbox.on_failure") && strings.Contains(d, "fallback") {
			hasFailure = true
		}
	}
	if !hasFailure {
		t.Fatalf("expected on_failure warning, got %v", cfg.Deprecations)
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

func TestConfig_SandboxControlPlanePipeExplicit(t *testing.T) {
	p := writeTestConfig(t, `server:
  port: 3000
sandbox:
  control_plane_pipe: '\\.\pipe\pieqi-sandboxd-test'
`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Sandbox.ControlPlanePipeName != `\\.\pipe\pieqi-sandboxd-test` {
		t.Fatalf("control_plane_pipe = %q, want explicit pipe name", cfg.Sandbox.ControlPlanePipeName)
	}
	if cfg.Sandbox.Enabled {
		t.Fatal("sandbox.enabled must stay false")
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "sandbox") {
			t.Fatalf("explicit control_plane_pipe should not warn about sandbox: %s", d)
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

func TestConfig_SandboxSecretDenyExplicitNormalization(t *testing.T) {
	p := writeTestConfig(t, `server:
  port: 3000
sandbox:
  enabled: true
  secret_deny:
    - path: "C:/Users/example/.pieqi/secrets"
      deny_read: true
      deny_write: true
      reason: host_private
    - path: "C:/Users/example/extra/../secret.txt"
      deny_write: "false"
`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.Deprecations) != 0 {
		t.Fatalf("valid secret_deny should not warn, got %v", cfg.Deprecations)
	}
	if len(cfg.Sandbox.SecretDeny) != 2 {
		t.Fatalf("secret_deny len=%d want 2: %+v", len(cfg.Sandbox.SecretDeny), cfg.Sandbox.SecretDeny)
	}
	first := cfg.Sandbox.SecretDeny[0]
	if first.Path != filepath.Clean("C:/Users/example/.pieqi/secrets") || !first.DenyRead || !first.DenyWrite || first.Reason != "host_private" {
		t.Fatalf("first spec=%+v", first)
	}
	second := cfg.Sandbox.SecretDeny[1]
	if second.Path != filepath.Clean("C:/Users/example/extra/../secret.txt") {
		t.Fatalf("second path=%q want cleaned", second.Path)
	}
	if !second.DenyRead || second.DenyWrite {
		t.Fatalf("second flags read=%v write=%v want true/false (omitted deny_read defaults true; explicit deny_write false)",
			second.DenyRead, second.DenyWrite)
	}
}

func TestConfig_SandboxSecretDenyUnknownAndInvalidWarnIgnore(t *testing.T) {
	p := writeTestConfig(t, `server:
  port: 3000
sandbox:
  secret_deny:
    - path: "C:/safe/one"
      unknown_field: 1
    - path: 123
    - path: ""
    - path: "C:/safe/two"
      deny_read: "bogus"
    - path: "C:/safe/three"
      deny_read: false
      deny_write: false
    - not_a_map
`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load should not fail on invalid secret_deny entries: %v", err)
	}
	if len(cfg.Sandbox.SecretDeny) != 2 {
		t.Fatalf("valid secret_deny entries=%d want 2: %+v", len(cfg.Sandbox.SecretDeny), cfg.Sandbox.SecretDeny)
	}
	for _, sp := range cfg.Sandbox.SecretDeny {
		if !sp.DenyRead || !sp.DenyWrite {
			t.Fatalf("safe defaults must keep read/write deny true: %+v", sp)
		}
	}
	joined := strings.Join(cfg.Deprecations, "\n")
	for _, want := range []string{
		"sandbox.secret_deny[0].unknown_field", "未知字段",
		"sandbox.secret_deny[1].path", "类型无效",
		"sandbox.secret_deny[2].path", "为空",
		"sandbox.secret_deny[3].deny_read", "安全默认",
		"sandbox.secret_deny[4]", "均为 false",
		"sandbox.secret_deny[5]", "需要映射",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing warning %q in %v", want, cfg.Deprecations)
		}
	}
}

func TestConfig_SandboxSecretDenyRootTypeInvalidWarnsIgnored(t *testing.T) {
	for _, body := range []string{
		"server:\n  port: 3000\nsandbox:\n  secret_deny: \"not_a_list\"\n",
		"server:\n  port: 3000\nsandbox:\n  secret_deny: {path: \"C:/x\"}\n",
		"server:\n  port: 3000\nsandbox:\n  secret_deny: true\n",
	} {
		p := writeTestConfig(t, body)
		cfg, err := Load(p)
		if err != nil {
			t.Fatalf("load invalid root type should not fail: %v", err)
		}
		if len(cfg.Sandbox.SecretDeny) != 0 {
			t.Fatalf("invalid root type must be ignored, got %+v", cfg.Sandbox.SecretDeny)
		}
		found := false
		for _, d := range cfg.Deprecations {
			if strings.Contains(d, "sandbox.secret_deny") && strings.Contains(d, "类型无效") {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected root type warning, got %v", cfg.Deprecations)
		}
	}
}

func TestConfig_SandboxSecretDenyRelativePreservedAndEmptyListUnconfigured(t *testing.T) {
	p := writeTestConfig(t, `server:
  port: 3000
sandbox:
  secret_deny:
    - path: "relative/../secret.txt"
`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sandbox.SecretDeny) != 1 || cfg.Sandbox.SecretDeny[0].Path != filepath.Clean("relative/../secret.txt") {
		t.Fatalf("relative path should be preserved for assembly-time fail-closed validation: %+v", cfg.Sandbox.SecretDeny)
	}
	p2 := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  secret_deny: []\n")
	cfg2, err := Load(p2)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg2.Sandbox.SecretDeny) != 0 {
		t.Fatalf("empty secret_deny list should stay empty, got %+v", cfg2.Sandbox.SecretDeny)
	}
	if len(cfg2.Deprecations) != 0 {
		t.Fatalf("empty secret_deny list should not warn, got %v", cfg2.Deprecations)
	}
}

func TestDefaultSandboxSecretDenySpecs_BaselineUnderTempDataRoot(t *testing.T) {
	root := t.TempDir()
	extra := filepath.Join(root, "custom_binding.json")
	specs := DefaultSandboxSecretDenySpecs(root, extra, extra)
	if len(specs) < 5 {
		t.Fatalf("default baseline too small: %+v", specs)
	}
	seen := map[string]bool{}
	for _, sp := range specs {
		if !sp.DenyRead || !sp.DenyWrite || sp.Reason != "host_private" {
			t.Fatalf("baseline spec must deny read+write: %+v", sp)
		}
		if !filepath.IsAbs(sp.Path) {
			t.Fatalf("baseline path not absolute: %q", sp.Path)
		}
		seen[filepath.Clean(sp.Path)] = true
	}
	for _, want := range []string{
		filepath.Join(root, "secrets"),
		filepath.Join(root, "feishu_binding.json"),
		filepath.Join(root, "lark_credentials.json"),
		filepath.Join(root, "cloudflared_token"),
		filepath.Join(root, "config.yaml"),
		extra,
	} {
		if !seen[filepath.Clean(want)] {
			t.Fatalf("default baseline missing %q: %+v", want, specs)
		}
	}
	if len(specs) != 6 {
		t.Fatalf("duplicate extra path should be deduped, got %d: %+v", len(specs), specs)
	}
}

func TestConfig_SandboxAllowConcurrentRepoDefaultTrue(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Sandbox.AllowConcurrentRepo {
		t.Fatal("sandbox.allow_concurrent_repo default must be true (personal concurrent mode)")
	}
	p2 := writeTestConfig(t, "server:\n  port: 3000\nsandbox:\n  allow_concurrent_repo: false\n")
	cfg2, err := Load(p2)
	if err != nil {
		t.Fatalf("load explicit false: %v", err)
	}
	if cfg2.Sandbox.AllowConcurrentRepo {
		t.Fatal("sandbox.allow_concurrent_repo=false must be preserved")
	}
}
