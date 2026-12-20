package core

import (
	"context"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// TestSandboxGate_StartPendingFailClosed 沙箱任务 + sdk-bridge 在 Start 时 fail-closed，不启动、不改传输。
func TestSandboxGate_StartPendingFailClosed(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{
		ID: "t-sb-start", ProjectID: "p", Prompt: "p", Agent: agent.AgentClaude,
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%q, want failed (fail-closed)", got.Status)
	}
	if !strings.Contains(got.Error, agent.SandboxUnsupportedTransportCode) {
		t.Fatalf("Error=%q, want contain %s", got.Error, agent.SandboxUnsupportedTransportCode)
	}
	if tr.effectiveClaudeTransport() != agent.TransportSDKBridge {
		t.Fatalf("transport changed silently to %q", tr.effectiveClaudeTransport())
	}
}

// TestSandboxGate_PlannedStartFailClosedThenAllowedWithPrint planned 沙箱票启动门禁。
func TestSandboxGate_PlannedStartFailClosedThenAllowedWithPrint(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	var started []string
	tr.startPlannedFn = func(_ context.Context, tk *model.Task) {
		started = append(started, tk.ID)
	}
	task, err := store.Create(&model.Task{
		ID: "t-sb-planned", Status: model.TaskPlanned, Prompt: "p",
		Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	skips := tr.startPlannedTasks("req-1", []*model.Task{task})
	if len(skips) != 1 || skips[0].Reason != startSkipSandboxUnsupportedTransport {
		t.Fatalf("skips=%+v, want sandbox_unsupported_transport", skips)
	}
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskPlanned {
		t.Fatalf("blocked planned task status=%q, want planned", got.Status)
	}
	if len(started) != 0 {
		t.Fatalf("blocked planned task was started: %v", started)
	}
	// 用户显式切 print 后才允许启动（配置/runner transport 由调用方显式设置，不自动改）。
	tr.SetClaudeTransport(agent.TransportPrint)
	skips = tr.startPlannedTasks("req-1", []*model.Task{task})
	if len(skips) != 0 {
		t.Fatalf("with print transport skips=%+v, want none", skips)
	}
	got, _ = store.Get(task.ID)
	if got.Status != model.TaskPending {
		t.Fatalf("allowed planned task status=%q, want pending", got.Status)
	}
	if len(started) != 1 || started[0] != task.ID {
		t.Fatalf("started=%v, want [%s]", started, task.ID)
	}
}

// TestSandboxGate_NonSandboxUnaffected 非沙箱任务默认行为不变（默认 sdk-bridge 仍可启动）。
func TestSandboxGate_NonSandboxUnaffected(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	var started []string
	tr.startPlannedFn = func(_ context.Context, tk *model.Task) { started = append(started, tk.ID) }
	task, err := store.Create(&model.Task{
		ID: "t-normal", Status: model.TaskPlanned, Prompt: "p", Agent: agent.AgentClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	skips := tr.startPlannedTasks("req-2", []*model.Task{task})
	if len(skips) != 0 {
		t.Fatalf("non-sandbox task skipped: %+v", skips)
	}
	if len(started) != 1 {
		t.Fatalf("non-sandbox task not started: %v", started)
	}
}
