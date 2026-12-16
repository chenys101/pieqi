package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestSandboxFields_DefaultsAndLegacyCompat 旧任务/需求 JSON 无新字段时默认 off/false。
func TestSandboxFields_DefaultsAndLegacyCompat(t *testing.T) {
	var task Task
	if err := json.Unmarshal([]byte(`{"id":"t1","prompt":"p"}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.SandboxMode != "" || task.IsSandbox() || task.EffectiveSandboxMode() != SandboxModeOff {
		t.Fatalf("legacy task sandbox mode = %q is=%v eff=%q, want empty/false/off",
			task.SandboxMode, task.IsSandbox(), task.EffectiveSandboxMode())
	}
	if task.FailureClass != "" {
		t.Fatalf("legacy task failure_class = %q, want empty", task.FailureClass)
	}
	var req Requirement
	if err := json.Unmarshal([]byte(`{"id":"r1","title":"t"}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.SandboxEnabled {
		t.Fatal("legacy requirement sandbox_enabled default must be false")
	}
	// 默认任务 marshal 不输出 sandbox_mode_at_start（omitempty）。
	b, err := json.Marshal(&Task{ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "sandbox_mode_at_start") {
		t.Fatalf("default task JSON must omit sandbox_mode_at_start: %s", string(b))
	}
}

// TestSandboxFields_JSONTagAndNormalize 字段 JSON 名为 sandbox_mode_at_start；模式归一。
func TestSandboxFields_JSONTagAndNormalize(t *testing.T) {
	in := `{"id":"t2","sandbox_mode_at_start":"sandbox","failure_class":"sandbox_denied"}`
	var task Task
	if err := json.Unmarshal([]byte(in), &task); err != nil {
		t.Fatal(err)
	}
	if !task.IsSandbox() || task.EffectiveSandboxMode() != SandboxModeSandbox {
		t.Fatalf("sandbox mode=%q is=%v", task.SandboxMode, task.IsSandbox())
	}
	if task.FailureClass != "sandbox_denied" {
		t.Fatalf("failure_class=%q", task.FailureClass)
	}
	out, _ := json.Marshal(&Task{ID: "t3", SandboxMode: SandboxModeSandbox})
	if !strings.Contains(string(out), `"sandbox_mode_at_start":"sandbox"`) {
		t.Fatalf("JSON missing sandbox_mode_at_start: %s", string(out))
	}
	for _, on := range []string{"sandbox", "on", "true", "enabled", "1"} {
		if NormalizeSandboxMode(on) != SandboxModeSandbox {
			t.Fatalf("NormalizeSandboxMode(%q) != sandbox", on)
		}
	}
	for _, off := range []string{"", "off", "false", "0", "bogus"} {
		if NormalizeSandboxMode(off) != SandboxModeOff {
			t.Fatalf("NormalizeSandboxMode(%q) != off", off)
		}
	}
}

// TestRequirement_SandboxEnabledJSON 需求 sandbox_enabled 默认 false/omitempty，显式 true 保留。
func TestRequirement_SandboxEnabledJSON(t *testing.T) {
	b, _ := json.Marshal(&Requirement{ID: "r1"})
	if strings.Contains(string(b), "sandbox_enabled") {
		t.Fatalf("default requirement JSON must omit sandbox_enabled: %s", string(b))
	}
	var req Requirement
	if err := json.Unmarshal([]byte(`{"id":"r2","sandbox_enabled":true}`), &req); err != nil {
		t.Fatal(err)
	}
	if !req.SandboxEnabled {
		t.Fatal("sandbox_enabled=true lost")
	}
}

// TestFailureClass_AlignedWithSandboxModeSnapshot M4-3：失败分类仅沙箱任务生效，
// 非沙箱/旧任务即使带 failure_class 也视为空；IsSandboxFailure 与模式快照对齐。
func TestFailureClass_AlignedWithSandboxModeSnapshot(t *testing.T) {
	sb := &Task{ID: "t-sb", SandboxMode: SandboxModeSandbox, FailureClass: FailureClassSandboxInitFailed}
	if sb.EffectiveFailureClass() != FailureClassSandboxInitFailed || !sb.IsSandboxFailure() {
		t.Fatalf("sandbox task failure class=%q effective=%q", sb.FailureClass, sb.EffectiveFailureClass())
	}
	for _, tk := range []*Task{
		{ID: "t-off", SandboxMode: SandboxModeOff, FailureClass: FailureClassSandboxDenied},
		{ID: "t-legacy", FailureClass: FailureClassSandboxDenied},
		{ID: "t-empty", SandboxMode: SandboxModeSandbox},
		nil,
	} {
		if got := tk.EffectiveFailureClass(); got != "" {
			t.Fatalf("task %+v effective failure class=%q, want empty", tk, got)
		}
		if tk != nil && tk.IsSandboxFailure() {
			t.Fatalf("task %+v reported sandbox failure", tk)
		}
	}
}
