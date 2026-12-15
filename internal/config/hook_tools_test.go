package config

import (
	"strings"
	"testing"
)

// TestConfig_HookToolsDefaultsIncludePowerShell M0-6（P5）：默认 hook_tools 必须包含
// PowerShell，否则 Windows 上该工具的 PreToolUse hook 不触发、bypassPermissions 直接放行。
func TestConfig_HookToolsDefaultsIncludePowerShell(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	found := false
	for _, tool := range cfg.Pieqi.HookTools {
		if tool == "PowerShell" {
			found = true
		}
	}
	if !found {
		t.Fatalf("default hook_tools = %v, want include PowerShell", cfg.Pieqi.HookTools)
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "hook_tools") {
			t.Fatalf("default config should not warn about hook_tools: %s", d)
		}
	}
}

// TestConfig_ExplicitOldHookToolsWarnsWithoutOverride M0-6（P5）：显式旧四项列表
// 必须告警提示，但不能静默覆盖用户显式配置。
func TestConfig_ExplicitOldHookToolsWarnsWithoutOverride(t *testing.T) {
	p := writeTestConfig(t, "pieqi:\n  hook_tools: [Bash, Write, Edit, NotebookEdit]\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"Bash", "Write", "Edit", "NotebookEdit"}
	if len(cfg.Pieqi.HookTools) != len(want) {
		t.Fatalf("explicit hook_tools must not be silently overridden: got %v, want %v", cfg.Pieqi.HookTools, want)
	}
	for i, w := range want {
		if cfg.Pieqi.HookTools[i] != w {
			t.Fatalf("explicit hook_tools[%d] = %q, want %q", i, cfg.Pieqi.HookTools[i], w)
		}
	}
	found := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "hook_tools") && strings.Contains(d, "PowerShell") {
			found = true
		}
	}
	if !found {
		t.Fatalf("explicit old four hook_tools must warn about missing PowerShell, got %v", cfg.Deprecations)
	}
}

// TestConfig_ExplicitHookToolsWithPSNoWarn 已显式包含 PowerShell 的列表不告警。
func TestConfig_ExplicitHookToolsWithPSNoWarn(t *testing.T) {
	p := writeTestConfig(t, "pieqi:\n  hook_tools: [Bash, Write, Edit, NotebookEdit, PowerShell]\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "hook_tools") {
			t.Fatalf("hook_tools with PowerShell should not warn: %s", d)
		}
	}
}

// TestConfig_ExampleHookToolsIncludePS 模板也必须带 PowerShell。
func TestConfig_ExampleHookToolsIncludePS(t *testing.T) {
	cfg, err := Load(exampleConfigPath)
	if err != nil {
		t.Fatalf("load example: %v", err)
	}
	for _, tool := range cfg.Pieqi.HookTools {
		if tool == "PowerShell" {
			return
		}
	}
	t.Fatalf("config.example.yaml hook_tools = %v, want include PowerShell", cfg.Pieqi.HookTools)
}

// TestConfig_HookToolsEnvOverrideWithoutPSWarns M0-6（P5）：环境变量覆盖成旧四项
// 也要按最终生效值告警（不能只看配置文件显式键）。
func TestConfig_HookToolsEnvOverrideWithoutPSWarns(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\n")
	t.Setenv("PIEQI_PIEQI_HOOK_TOOLS", "Bash,Write,Edit,NotebookEdit")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load with env override: %v", err)
	}
	for _, tool := range cfg.Pieqi.HookTools {
		if tool == "PowerShell" {
			t.Fatalf("env override should not include PowerShell: %v", cfg.Pieqi.HookTools)
		}
	}
	found := false
	for _, d := range cfg.Deprecations {
		if strings.Contains(d, "hook_tools") && strings.Contains(d, "PowerShell") {
			found = true
		}
	}
	if !found {
		t.Fatalf("env-overridden hook_tools without PowerShell must warn, got %v", cfg.Deprecations)
	}
}
