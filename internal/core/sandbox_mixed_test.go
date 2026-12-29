package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func mixedTask(id, repo string, sandbox bool, status model.TaskStatus) *model.Task {
	mode := model.SandboxModeOff
	if sandbox {
		mode = model.SandboxModeSandbox
	}
	return &model.Task{
		ID: id, ProjectID: "p-" + repo, ProjectPath: repo, WorktreePath: repo,
		Status: status, SandboxMode: mode,
	}
}

// TestSandboxMixedMode_CheckTable 混合模式互斥纯规则：对称拒绝、忽略终态/planned、同模式与异仓放行。
func TestSandboxMixedMode_CheckTable(t *testing.T) {
	repoA := t.TempDir()
	repoB := t.TempDir()
	cases := []struct {
		name      string
		other     *model.Task
		task      *model.Task
		wantErr   bool
		wantCode  string
		wantOther string
	}{
		{
			name:      "sandbox running blocks non-sandbox pending",
			other:     mixedTask("sb", repoA, true, model.TaskRunning),
			task:      mixedTask("plain", repoA, false, model.TaskPending),
			wantErr:   true,
			wantCode:  SandboxMixedModeCode,
			wantOther: "sb",
		},
		{
			name:      "non-sandbox waiting_input blocks sandbox pending",
			other:     mixedTask("plain", repoA, false, model.TaskWaitingInput),
			task:      mixedTask("sb", repoA, true, model.TaskPending),
			wantErr:   true,
			wantCode:  SandboxMixedModeCode,
			wantOther: "plain",
		},
		{
			name:      "sandbox pending blocks non-sandbox running",
			other:     mixedTask("sb", repoA, true, model.TaskPending),
			task:      mixedTask("plain", repoA, false, model.TaskRunning),
			wantErr:   true,
			wantCode:  SandboxMixedModeCode,
			wantOther: "sb",
		},
		{
			name:  "different repos allowed",
			other: mixedTask("sb", repoA, true, model.TaskRunning),
			task:  mixedTask("plain", repoB, false, model.TaskPending),
		},
		{
			name:  "same mode sandbox allowed",
			other: mixedTask("sb1", repoA, true, model.TaskRunning),
			task:  mixedTask("sb2", repoA, true, model.TaskPending),
		},
		{
			name:  "same mode non-sandbox allowed (non-sandbox behavior unchanged)",
			other: mixedTask("p1", repoA, false, model.TaskRunning),
			task:  mixedTask("p2", repoA, false, model.TaskPending),
		},
		{
			name:  "planned other does not block",
			other: mixedTask("sb-planned", repoA, true, model.TaskPlanned),
			task:  mixedTask("plain", repoA, false, model.TaskPending),
		},
		{
			name:  "completed other does not block",
			other: mixedTask("sb-done", repoA, true, model.TaskCompleted),
			task:  mixedTask("plain", repoA, false, model.TaskPending),
		},
		{
			name:  "failed other does not block",
			other: mixedTask("sb-failed", repoA, true, model.TaskFailed),
			task:  mixedTask("plain", repoA, false, model.TaskPending),
		},
		{
			name:  "cancelled other does not block",
			other: mixedTask("sb-cancelled", repoA, true, model.TaskCancelled),
			task:  mixedTask("plain", repoA, false, model.TaskPending),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkSandboxMixedMode([]*model.Task{tc.other, tc.task}, tc.task)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected mixed mode error: %v", err)
				}
				return
			}
			var me *SandboxMixedModeError
			if !errors.As(err, &me) {
				t.Fatalf("err=%v, want *SandboxMixedModeError", err)
			}
			if me.Code != tc.wantCode || me.ReasonCode() != tc.wantCode {
				t.Fatalf("code=%q reason=%q, want %q", me.Code, me.ReasonCode(), tc.wantCode)
			}
			if me.ConflictTaskID != tc.wantOther {
				t.Fatalf("conflict task=%q, want %q", me.ConflictTaskID, tc.wantOther)
			}
			if !strings.Contains(me.Error(), SandboxMixedModeCode) || !strings.Contains(me.Error(), "mixed mode") {
				t.Fatalf("error message not structured: %s", me.Error())
			}
		})
	}
}

// TestSandboxMixedMode_StartRejectsMixedRepo Start 在落库任务 pending 阶段显式拒绝并 failTask，
// 不启动 agent/不建 worktree；两种方向都覆盖。
func TestSandboxMixedMode_StartRejectsMixedRepo(t *testing.T) {
	repo := t.TempDir()
	tr, store, _, _ := newTestTaskRunner(t)
	tr.SetClaudeTransport(agent.TransportPrint)
	if _, err := store.Create(mixedTask("sb-active", repo, true, model.TaskRunning)); err != nil {
		t.Fatal(err)
	}
	plain, err := store.Create(&model.Task{
		ID: "plain-blocked", ProjectID: "p", ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: agent.AgentClaude, Status: model.TaskPending,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), plain)
	got, _ := store.Get(plain.ID)
	if got == nil || got.Status != model.TaskFailed {
		t.Fatalf("mixed non-sandbox task status=%v, want failed", got)
	}
	if !strings.Contains(got.Error, SandboxMixedModeCode) {
		t.Fatalf("Error=%q, want contain %q", got.Error, SandboxMixedModeCode)
	}

	repo2 := t.TempDir()
	if _, err := store.Create(mixedTask("plain-active", repo2, false, model.TaskRunning)); err != nil {
		t.Fatal(err)
	}
	sb, err := store.Create(&model.Task{
		ID: "sb-blocked", ProjectID: "p2", ProjectPath: repo2, WorktreePath: repo2,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
		Status: model.TaskPending,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), sb)
	gotSb, _ := store.Get(sb.ID)
	if gotSb == nil || gotSb.Status != model.TaskFailed {
		t.Fatalf("mixed sandbox task status=%v, want failed", gotSb)
	}
	if !strings.Contains(gotSb.Error, SandboxMixedModeCode) {
		t.Fatalf("sandbox Error=%q, want contain %q", gotSb.Error, SandboxMixedModeCode)
	}
}

// TestSandboxMixedMode_PlannedTaskSkippedNotActivated planned 票在同仓另一模式活跃时留在 planned。
func TestSandboxMixedMode_PlannedTaskSkippedNotActivated(t *testing.T) {
	repo := t.TempDir()
	tr, store, _, _ := newTestTaskRunner(t)
	if _, err := store.Create(mixedTask("sb-run", repo, true, model.TaskRunning)); err != nil {
		t.Fatal(err)
	}
	planned, err := store.Create(&model.Task{
		ID: "plain-planned", Status: model.TaskPlanned, Prompt: "p",
		Agent: agent.AgentClaude, ProjectID: "p-req", ProjectPath: repo, WorktreePath: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := 0
	tr.startPlannedFn = func(context.Context, *model.Task) { started++ }
	skips := tr.startPlannedTasks("req-mixed", []*model.Task{planned})
	if len(skips) != 1 || skips[0].TaskID != planned.ID || skips[0].Reason != startSkipSandboxMixedMode {
		t.Fatalf("skips=%+v, want %s", skips, startSkipSandboxMixedMode)
	}
	if started != 0 {
		t.Fatalf("blocked planned task started %d time(s)", started)
	}
	got, _ := store.Get(planned.ID)
	if got == nil || got.Status != model.TaskPlanned {
		t.Fatalf("blocked planned task status=%v, want planned", got)
	}
	if _, err := store.Update("sb-run", func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	skips = tr.startPlannedTasks("req-mixed", []*model.Task{planned})
	if len(skips) != 0 {
		t.Fatalf("after conflict terminal skips=%+v, want none", skips)
	}
	if started != 1 {
		t.Fatalf("started=%d, want 1", started)
	}
}

// TestSandboxMixedMode_GateNilSafeAndPlainUnaffected gate 对 nil/非沙箱同仓任务 no-op。
func TestSandboxMixedMode_GateNilSafeAndPlainUnaffected(t *testing.T) {
	var nilRunner *TaskRunner
	if err := nilRunner.sandboxMixedModeGate(nil); err != nil {
		t.Fatalf("nil runner gate err=%v", err)
	}
	repo := t.TempDir()
	tr, store, _, _ := newTestTaskRunner(t)
	for _, id := range []string{"p1", "p2"} {
		if _, err := store.Create(mixedTask(id, repo, false, model.TaskPending)); err != nil {
			t.Fatal(err)
		}
	}
	task, _ := store.Get("p2")
	if err := tr.sandboxMixedModeGate(task); err != nil {
		t.Fatalf("plain tasks same repo must pass mixed gate: %v", err)
	}
	if err := tr.sandboxMixedModeGate(nil); err != nil {
		t.Fatalf("nil task gate err=%v", err)
	}
}

// TestSandboxRepoSessionBusy_PlannedSkippedNotActivated 同仓已有活跃沙箱会话时，计划中的
// 沙箱票必须被调度器跳过并保持 planned（等活跃沙箱任务终态释放仓库会话锁后补拉再起），
// 而不是启动后等锁 30s 再 fail-closed（sandbox_repo_session_busy）。异仓同模式不受影响。
func TestSandboxRepoSessionBusy_PlannedSkippedNotActivated(t *testing.T) {
	repo := t.TempDir()
	otherRepo := t.TempDir()
	tr, store, _, _ := newTestTaskRunner(t)
	if _, err := store.Create(mixedTask("sb-run", repo, true, model.TaskRunning)); err != nil {
		t.Fatal(err)
	}
	planned, err := store.Create(&model.Task{
		ID: "sb-planned", Status: model.TaskPlanned, Prompt: "p", Agent: "codebuddy",
		SandboxMode: model.SandboxModeSandbox,
		ProjectID:   "p-req", ProjectPath: repo, WorktreePath: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := 0
	tr.startPlannedFn = func(context.Context, *model.Task) { started++ }

	skips := tr.startPlannedTasks("req-busy", []*model.Task{planned})
	if len(skips) != 1 || skips[0].TaskID != planned.ID || skips[0].Reason != startSkipSandboxRepoSessionBusy {
		t.Fatalf("skips=%+v, want %s", skips, startSkipSandboxRepoSessionBusy)
	}
	if started != 0 {
		t.Fatalf("blocked planned task started %d time(s)", started)
	}
	got, _ := store.Get(planned.ID)
	if got == nil || got.Status != model.TaskPlanned {
		t.Fatalf("blocked planned task status=%v, want planned", got)
	}

	// 异仓沙箱票不受同仓占用影响。
	farPlanned, err := store.Create(&model.Task{
		ID: "sb-far", Status: model.TaskPlanned, Prompt: "p", Agent: "codebuddy",
		SandboxMode: model.SandboxModeSandbox,
		ProjectID:   "p-far", ProjectPath: otherRepo, WorktreePath: otherRepo,
	})
	if err != nil {
		t.Fatal(err)
	}
	skips = tr.startPlannedTasks("req-busy", []*model.Task{farPlanned})
	if len(skips) != 0 {
		t.Fatalf("other repo same mode skips=%+v, want none", skips)
	}
	if started != 1 {
		t.Fatalf("started=%d, want 1 after other-repo candidate", started)
	}

	// 活跃沙箱任务到终态（释放仓库会话锁）后放行。
	if _, err := store.Update("sb-run", func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	skips = tr.startPlannedTasks("req-busy", []*model.Task{planned})
	if len(skips) != 0 {
		t.Fatalf("after active sandbox terminal skips=%+v, want none", skips)
	}
	if started != 2 {
		t.Fatalf("started=%d, want 2 after gate cleared", started)
	}
}
