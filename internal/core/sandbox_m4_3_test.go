package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// TestM43_CreateNextAttempt_SandboxDowngradeRequiresExplicitConfirm 沙箱 Attempt 降级为 off
// 必须显式确认；未确认拒绝且不落库、不改旧 Attempt；确认后新 Attempt 为 off 且不继承失败分类。
func TestM43_CreateNextAttempt_SandboxDowngradeRequiresExplicitConfirm(t *testing.T) {
	t.Setenv("PIEQI_HOME", testTempDir(t))
	ts := newTestTaskStore(t)
	off := model.SandboxModeOff

	src, err := ts.Create(&model.Task{
		ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "sandbox fail",
		Status: model.TaskFailed, SandboxMode: model.SandboxModeSandbox,
		FailureClass: model.FailureClassSandboxDenied, Error: "sandbox denied",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 未确认：拒绝，不新建任何 Attempt，旧 Attempt 不写接替关系。
	_, err = CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{SandboxMode: &off})
	var ae *AttemptError
	if !errors.As(err, &ae) || ae.Code != AttemptCodeSandboxDowngradeUnconfirmed {
		t.Fatalf("unconfirmed downgrade err=%v, want code %s", err, AttemptCodeSandboxDowngradeUnconfirmed)
	}
	count := 0
	for _, tk := range ts.List() {
		if tk.EffectiveLogicalTaskID() == src.EffectiveLogicalTaskID() {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("unconfirmed downgrade created attempts: count=%d", count)
	}
	old, _ := ts.Get(src.ID)
	if old.SupersededByTaskID != "" || old.Status != model.TaskFailed {
		t.Fatalf("source mutated on rejected downgrade: %+v", old)
	}

	// 显式确认：创建 Attempt+1，模式 off，失败分类不继承。
	res, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{
		SandboxMode:             &off,
		ConfirmSandboxDowngrade: true,
	})
	if err != nil {
		t.Fatalf("confirmed downgrade: %v", err)
	}
	next := res.Task
	if next.Attempt != 2 || next.LogicalTaskID != src.ID || next.Status != model.TaskPlanned {
		t.Fatalf("attempt identity wrong: %+v", next)
	}
	if next.SandboxMode != model.SandboxModeOff || next.IsSandbox() {
		t.Fatalf("downgraded sandbox_mode_at_start=%q want off", next.SandboxMode)
	}
	if next.FailureClass != "" || next.EffectiveFailureClass() != "" || next.IsSandboxFailure() {
		t.Fatalf("failure_class must not be inherited on new attempt: %q", next.FailureClass)
	}
	if res.Previous == nil || res.Previous.Status != model.TaskFailed || res.Previous.SupersededByTaskID != next.ID {
		t.Fatalf("source attempt after confirmed downgrade: %+v", res.Previous)
	}

	// 缺省继承沙箱不需要确认（不是降级）。
	src2, err := ts.Create(&model.Task{
		ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "inherit sandbox",
		Status: model.TaskFailed, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	inherit, err := CreateNextAttempt(context.Background(), ts, nil, src2.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("inherit sandbox attempt: %v", err)
	}
	if !inherit.Task.IsSandbox() || inherit.Task.SandboxMode != model.SandboxModeSandbox {
		t.Fatalf("inherit sandbox_mode_at_start=%q want sandbox", inherit.Task.SandboxMode)
	}

	// 显式保持沙箱也不需要确认。
	src3, err := ts.Create(&model.Task{
		ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "explicit sandbox",
		Status: model.TaskFailed, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	sb := model.SandboxModeSandbox
	same, err := CreateNextAttempt(context.Background(), ts, nil, src3.ID, AttemptCreateOptions{SandboxMode: &sb})
	if err != nil || !same.Task.IsSandbox() {
		t.Fatalf("explicit sandbox attempt: res=%+v err=%v", same, err)
	}

	// 非沙箱来源 / 旧任务（无 sandbox_mode_at_start、无 failure_class）：显式 off 无需确认，旧字段兼容。
	for _, legacy := range []*model.Task{
		{ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "non-sandbox", Status: model.TaskFailed, SandboxMode: model.SandboxModeOff},
		{ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "legacy", Status: model.TaskFailed},
	} {
		created, err := ts.Create(legacy)
		if err != nil {
			t.Fatal(err)
		}
		r, err := CreateNextAttempt(context.Background(), ts, nil, created.ID, AttemptCreateOptions{SandboxMode: &off})
		if err != nil {
			t.Fatalf("non-sandbox/legacy off override: %v", err)
		}
		if r.Task.IsSandbox() {
			t.Fatalf("non-sandbox/legacy attempt became sandbox: %+v", r.Task)
		}
	}
}

// TestM43_SandboxFailureClass_AlignedWithModeSnapshot 失败分类只在沙箱任务上生效：
// 初始化失败 → sandbox_init_failed，且不自动创建非沙箱 fallback Attempt；
// 传输/准入失败 → sandbox_denied；非沙箱任务即使误写分类也视为空。
func TestM43_SandboxFailureClass_AlignedWithModeSnapshot(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	store := newTestTaskStore(t)
	wm := NewWorktreeManager(zap.NewNop(), t.TempDir())
	bus := NewEventBus()
	hooks := NewHookService(5 * time.Second)
	work := t.TempDir()
	tr := NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "",
		"bypassPermissions", false, filepath.Join(dataRoot, "fake-pieqi.exe"), 39998,
		[]string{"Bash", "Write"}, 60, 0)
	tr.SetClaudeTransport(agent.TransportPrint)

	// 沙箱初始化失败（缺 provider）：fail-closed + failure_class=sandbox_init_failed。
	task, err := store.Create(&model.Task{
		ProjectID: "p-m43-init", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%q want failed", got.Status)
	}
	if got.FailureClass != model.FailureClassSandboxInitFailed || got.EffectiveFailureClass() != model.FailureClassSandboxInitFailed || !got.IsSandboxFailure() {
		t.Fatalf("failure_class=%q effective=%q, want %s", got.FailureClass, got.EffectiveFailureClass(), model.FailureClassSandboxInitFailed)
	}
	if !got.IsSandbox() {
		t.Fatalf("sandbox_mode_at_start lost on failure: %q", got.SandboxMode)
	}
	// 无自动 fallback：只存在原任务，不自动新建非沙箱 Attempt。
	attempts := 0
	for _, tk := range store.List() {
		if tk.EffectiveLogicalTaskID() == got.EffectiveLogicalTaskID() {
			attempts++
			if tk.ID != got.ID && !tk.IsSandbox() {
				t.Fatalf("auto non-sandbox fallback attempt created: %+v", tk)
			}
		}
	}
	if attempts != 1 {
		t.Fatalf("auto fallback attempt created: attempts=%d", attempts)
	}

	// 沙箱准入失败（传输不支持）→ sandbox_denied。
	tr.SetClaudeTransport(agent.TransportSDKBridge)
	taskGate, err := store.Create(&model.Task{
		ProjectID: "p-m43-gate", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.run(context.Background(), taskGate, "")
	gotGate, _ := store.Get(taskGate.ID)
	if gotGate.Status != model.TaskFailed || gotGate.FailureClass != model.FailureClassSandboxDenied {
		t.Fatalf("gate failure status=%q class=%q want failed/%s", gotGate.Status, gotGate.FailureClass, model.FailureClassSandboxDenied)
	}
	if !strings.Contains(gotGate.Error, agent.SandboxUnsupportedTransportCode) {
		t.Fatalf("gate error=%q want transport code", gotGate.Error)
	}

	// 非沙箱任务：失败分类恒为空（与 sandbox_mode_at_start=off 对齐）。
	plain, err := store.Create(&model.Task{
		ProjectID: "p-m43-plain", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.failTaskWithFailureClass(plain.ID, "boom", model.FailureClassSandboxDenied)
	gotPlain, _ := store.Get(plain.ID)
	if gotPlain.Status != model.TaskFailed || gotPlain.FailureClass != "" || gotPlain.EffectiveFailureClass() != "" || gotPlain.IsSandboxFailure() {
		t.Fatalf("non-sandbox failure_class=%q effective=%q, want empty", gotPlain.FailureClass, gotPlain.EffectiveFailureClass())
	}
	if (&model.Task{ID: "legacy", FailureClass: model.FailureClassSandboxDenied}).EffectiveFailureClass() != "" {
		t.Fatal("legacy non-sandbox task must not expose sandbox failure class")
	}
}
