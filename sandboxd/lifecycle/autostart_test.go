package lifecycle

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutostartFakeProvidersAndWindowsDisabledPlan(t *testing.T) {
	ctx := context.Background()
	now := func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	exe := filepath.Join(t.TempDir(), "sandboxd.exe")
	spec := AutostartSpec{
		User:           "tester",
		Mechanism:      MechanismScheduledTask,
		ExecutablePath: exe,
		Args:           []string{"--background"},
		DelayedStart:   true,
	}

	// Memory provider：注册/查询/幂等注销/拒绝非法 spec。
	mem := NewMemoryAutostartProvider(MechanismScheduledTask, "tester", now)
	if err := mem.Register(ctx, spec); err != nil {
		t.Fatalf("memory register: %v", err)
	}
	if err := mem.Register(ctx, spec); err != nil {
		t.Fatalf("memory register idempotent: %v", err)
	}
	entry, ok, err := mem.Status(ctx, "tester")
	if err != nil || !ok || entry.ExecutablePath != exe || entry.Mechanism != MechanismScheduledTask || !entry.DelayedStart {
		t.Fatalf("memory status = %+v ok=%v err=%v", entry, ok, err)
	}
	if err := mem.Unregister(ctx, "tester"); err != nil {
		t.Fatalf("memory unregister: %v", err)
	}
	if err := mem.Unregister(ctx, "tester"); err != nil {
		t.Fatalf("memory unregister idempotent: %v", err)
	}
	if _, ok, _ := mem.Status(ctx, "tester"); ok {
		t.Fatal("memory entry should be gone after unregister")
	}
	if mem.RegisterCount() != 2 || mem.UnregisterCount() != 2 {
		t.Fatalf("counts registers=%d unregisters=%d", mem.RegisterCount(), mem.UnregisterCount())
	}
	badSpecs := []AutostartSpec{
		{User: "other", Mechanism: MechanismScheduledTask, ExecutablePath: exe},
		{User: `NT AUTHORITY\SYSTEM`, Mechanism: MechanismScheduledTask, ExecutablePath: exe},
		{User: "tester", Mechanism: MechanismScheduledTask, ExecutablePath: "relative/sandboxd.exe"},
		{User: "tester", Mechanism: MechanismRunKey, ExecutablePath: exe},
		{User: "tester", Mechanism: "bogus", ExecutablePath: exe},
	}
	for i, bs := range badSpecs {
		if err := mem.Register(ctx, bs); err == nil {
			t.Fatalf("bad spec[%d] should be rejected", i)
		}
	}

	// File provider：跨实例持久化在临时目录，不写真实系统。
	dir := t.TempDir()
	fp, err := NewFileAutostartProvider(dir, MechanismScheduledTask, "tester", now)
	if err != nil {
		t.Fatalf("new file provider: %v", err)
	}
	if err := fp.Register(ctx, spec); err != nil {
		t.Fatalf("file register: %v", err)
	}
	fp2, err := NewFileAutostartProvider(dir, MechanismScheduledTask, "tester", now)
	if err != nil {
		t.Fatalf("new file provider 2: %v", err)
	}
	entry, ok, err = fp2.Status(ctx, "tester")
	if err != nil || !ok || entry.ExecutablePath != exe {
		t.Fatalf("file status after reopen = %+v ok=%v err=%v", entry, ok, err)
	}
	entries, err := fp2.AllEntries()
	if err != nil || len(entries) != 1 {
		t.Fatalf("AllEntries = %+v err=%v", entries, err)
	}
	if err := fp2.Unregister(ctx, "tester"); err != nil {
		t.Fatalf("file unregister: %v", err)
	}
	entries, _ = fp2.AllEntries()
	if len(entries) != 0 {
		t.Fatalf("file entries after unregister = %+v", entries)
	}

	// Windows provider 是禁用占位：任何方法都返回 ErrSystemMutationDisabled。
	win := WindowsAutostartProvider{MechanismName: MechanismScheduledTask}
	if win.Mechanism() != MechanismScheduledTask {
		t.Fatalf("windows mechanism = %s", win.Mechanism())
	}
	if err := win.Register(ctx, spec); !errors.Is(err, ErrSystemMutationDisabled) {
		t.Fatalf("windows register err=%v", err)
	}
	if err := win.Unregister(ctx, "tester"); !errors.Is(err, ErrSystemMutationDisabled) {
		t.Fatalf("windows unregister err=%v", err)
	}
	if _, _, err := win.Status(ctx, "tester"); !errors.Is(err, ErrSystemMutationDisabled) {
		t.Fatalf("windows status err=%v", err)
	}

	// Plan 仅生成描述，不执行任何命令。
	plan, err := PlanWindowsAutostart(spec, "tester")
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plan.Mechanism != MechanismScheduledTask || !strings.Contains(plan.Target, "Sandboxd-tester") {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	for _, want := range []string{"/SC ONLOGON", "/RL LIMITED", "/RU", "tester"} {
		if !strings.Contains(plan.Command, want) {
			t.Fatalf("plan command %q missing %q", plan.Command, want)
		}
	}
	if strings.Contains(strings.ToLower(plan.Command), "localsystem") {
		t.Fatalf("plan must not mention LocalSystem: %q", plan.Command)
	}
	runPlan, err := PlanWindowsAutostart(AutostartSpec{User: "tester", Mechanism: MechanismRunKey, ExecutablePath: exe}, "tester")
	if err != nil {
		t.Fatalf("run plan: %v", err)
	}
	if !strings.HasPrefix(runPlan.Target, `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\`) {
		t.Fatalf("run key plan target = %q", runPlan.Target)
	}
	startupPlan, err := PlanWindowsAutostart(AutostartSpec{User: "tester", Mechanism: MechanismStartupFolder, ExecutablePath: exe}, "tester")
	if err != nil {
		t.Fatalf("startup plan: %v", err)
	}
	if !strings.Contains(startupPlan.Target, `Start Menu\Programs\Startup`) {
		t.Fatalf("startup folder plan target = %q", startupPlan.Target)
	}
	if _, err := PlanWindowsAutostart(AutostartSpec{User: `NT AUTHORITY\SYSTEM`, Mechanism: MechanismScheduledTask, ExecutablePath: exe}, "tester"); !errors.Is(err, ErrSystemIdentityForbidden) {
		t.Fatalf("plan system account err=%v", err)
	}
	if RecommendedAutostartMechanism != MechanismScheduledTask {
		t.Fatalf("recommended mechanism = %s", RecommendedAutostartMechanism)
	}
}
