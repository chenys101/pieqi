package config

import (
	"testing"
	"time"
)

// TestConfig_ApprovalTimeoutDefaults 审批超时配置默认值：
// hook_timeout 沿用 2h 作为提醒间隔；approval_max_wait 默认 24h 作为总上限。
func TestConfig_ApprovalTimeoutDefaults(t *testing.T) {
	p := writeTestConfig(t, "server:\n  port: 3000\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Pieqi.HookTimeout != 2*time.Hour {
		t.Fatalf("hook_timeout default = %v, want 2h", cfg.Pieqi.HookTimeout)
	}
	if cfg.Pieqi.ApprovalMaxWait != 24*time.Hour {
		t.Fatalf("approval_max_wait default = %v, want 24h", cfg.Pieqi.ApprovalMaxWait)
	}
}

// TestConfig_ApprovalMaxWaitFromYAML 可配置覆盖：YAML 显式值生效。
func TestConfig_ApprovalMaxWaitFromYAML(t *testing.T) {
	p := writeTestConfig(t, "pieqi:\n  hook_timeout: 30m\n  approval_max_wait: 6h\n")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Pieqi.HookTimeout != 30*time.Minute {
		t.Fatalf("hook_timeout = %v, want 30m", cfg.Pieqi.HookTimeout)
	}
	if cfg.Pieqi.ApprovalMaxWait != 6*time.Hour {
		t.Fatalf("approval_max_wait = %v, want 6h", cfg.Pieqi.ApprovalMaxWait)
	}
}

// TestConfig_ExampleHasApprovalMaxWait 模板必须同步 approval_max_wait（防 copy 模板后缺失）。
func TestConfig_ExampleHasApprovalMaxWait(t *testing.T) {
	cfg, err := Load(exampleConfigPath)
	if err != nil {
		t.Fatalf("load example: %v", err)
	}
	if cfg.Pieqi.ApprovalMaxWait != 24*time.Hour {
		t.Fatalf("example approval_max_wait = %v, want 24h", cfg.Pieqi.ApprovalMaxWait)
	}
}
