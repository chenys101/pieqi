package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// TestSandboxInitGate_MissingProviderPrintFailClosed G11：沙箱任务缺 provider 时在启动前
// fail-closed（结构化错误），不启动 agent、不 Approve、不写 hook settings/私有目录、不裸写。
func TestSandboxInitGate_MissingProviderPrintFailClosed(t *testing.T) {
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

	task, err := store.Create(&model.Task{
		ProjectID: "p-sb-init", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	gateErr := tr.sandboxInitGate(task)
	var sie *SandboxInitError
	if !errors.As(gateErr, &sie) || sie.Code != SandboxInitCodeProviderUnavailable {
		t.Fatalf("sandboxInitGate err=%v, want structured %s", gateErr, SandboxInitCodeProviderUnavailable)
	}

	tr.run(context.Background(), task, "")
	got, ok := store.Get(task.ID)
	if !ok || got == nil {
		t.Fatal("task missing after failed sandbox init")
	}
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%q, want failed (fail-closed)", got.Status)
	}
	if !strings.Contains(got.Error, "sandbox initialization failed") ||
		!strings.Contains(got.Error, SandboxInitCodeProviderUnavailable) {
		t.Fatalf("Error=%q, want structured sandbox init failure", got.Error)
	}
	if got.CurrentDecision != nil {
		t.Fatalf("sandbox init failure must not leave approval card: %+v", got.CurrentDecision)
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings written despite missing provider: %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dataRoot, "sandbox", "tasks", "*")); len(matches) != 0 {
		t.Fatalf("sandbox private dirs created despite missing provider: %v", matches)
	}
}

// TestSandboxInitGate_MissingProviderACPFailClosed G11：ACP 沙箱任务缺 provider 时
// runACP 同样在 Open/启动 agent 前 fail-closed（不静默带 nil SandboxFS 启动）。
func TestSandboxInitGate_MissingProviderACPFailClosed(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	work := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "p-sb-acp-init", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: "qoder", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.runACP(context.Background(), task, "", "", nil)
	if fake.openCount() != 0 {
		t.Fatalf("agent Open called %d time(s) despite missing provider", fake.openCount())
	}
	got, ok := store.Get(task.ID)
	if !ok || got == nil {
		t.Fatal("task missing after failed ACP sandbox init")
	}
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%q, want failed (fail-closed)", got.Status)
	}
	if !strings.Contains(got.Error, "sandbox initialization failed") {
		t.Fatalf("Error=%q, want sandbox init failure", got.Error)
	}
}

// TestSandboxInitGate_NonSandboxUnaffected 非沙箱任务不受沙箱初始化门影响。
func TestSandboxInitGate_NonSandboxUnaffected(t *testing.T) {
	var tr TaskRunner
	if err := tr.sandboxInitGate(nil); err != nil {
		t.Fatalf("nil task err=%v, want nil", err)
	}
	if err := tr.sandboxInitGate(&model.Task{ID: "plain"}); err != nil {
		t.Fatalf("non-sandbox task err=%v, want nil", err)
	}
}
