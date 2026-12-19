package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M4-2 核心侧跨 Attempt 不继承探针：
//   - Attempt+1 仅复制规划上下文/Node 依赖/AC/AttemptBaseRef，不继承旧 Attempt 运行态；
//   - 旧 Attempt hook token 失效且新 Attempt token 独立；scoped session 绑 (LogicalTaskID, TaskID, Attempt)；
//   - 事件/审计归属 (LogicalTaskID, Attempt) 正确；
//   - 非沙箱路径行为不变（不涉及真实 agent 进程/3000/e2e/真实 ~/.pieqi）。

func TestM42_CreateNextAttempt_NoRuntimeInheritanceAndOldCredentialRetired(t *testing.T) {
	t.Setenv("PIEQI_HOME", testTempDir(t))
	store := newTestTaskStoreDir(t, testTempDir(t))
	defer func() { _ = store.Close() }()
	project := testTempDir(t)
	old, err := store.Create(&model.Task{
		ProjectID: "p", ProjectPath: project, Prompt: "m4-2 old", Title: "m4-2",
		Agent: "claude", Source: model.SourceHTTP, LogicalTaskID: "lt-m42",
		Attempt: 1, SandboxMode: model.SandboxModeOff,
	})
	if err != nil {
		t.Fatalf("create old: %v", err)
	}
	now := time.Now()
	updated, err := store.Update(old.ID, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		x.Error = "old failure"
		x.Output = "old output"
		x.WorktreePath = filepath.Join(project, ".worktrees", x.ID)
		x.ClaudeSessionID = "old-claude-session"
		x.ACPSessionID = "old-acp-session"
		x.CurrentDecision = &model.Decision{ID: "old-decision", Kind: model.DecisionKindApproval}
		x.Interventions = []model.Intervention{{ID: "iv-old", Kind: "append_prompt", Text: "old"}}
		x.Baseline = &model.TaskBaseline{HeadSHA: "old-sha", CapturedAt: now}
		x.DiffStat = &model.DiffStat{Files: 3, Additions: 4, Deletions: 5, CapturedAt: now}
		x.ArtifactCheck = &model.ArtifactCheck{Kind: "fail", CheckedAt: now}
		x.Usage = &model.TaskUsage{Used: 11, Size: 22, At: now}
		x.FailureClass = "old_failure_class"
		store.AppendEvent(x, model.TaskEvent{Type: model.EventText, Text: "old event"})
		return true
	})
	if err != nil {
		t.Fatalf("update old: %v", err)
	}
	if updated == nil || len(updated.Events) == 0 {
		t.Fatal("old attempt event not recorded")
	}
	oldEvent := updated.Events[len(updated.Events)-1]
	if oldEvent.LogicalTaskID != "lt-m42" || oldEvent.Attempt != 1 {
		t.Fatalf("old event identity wrong: %+v", oldEvent)
	}

	hooks := NewHookService(2 * time.Second)
	oldToken, err := hooks.IssueHookToken(old.ID, 1)
	if err != nil || oldToken == "" {
		t.Fatalf("issue old hook token: %q %v", oldToken, err)
	}

	res, err := CreateNextAttempt(context.Background(), store, nil, old.ID, AttemptCreateOptions{IdempotencyKey: "m42-key"})
	if err != nil {
		t.Fatalf("CreateNextAttempt: %v", err)
	}
	next := res.Task
	if next == nil || next.ID == old.ID || next.LogicalTaskID != "lt-m42" || next.Attempt != 2 {
		t.Fatalf("new attempt identity wrong: %+v", next)
	}
	if next.Status != model.TaskPlanned || next.WorktreePath != "" {
		t.Fatalf("new attempt runtime state leaked: status=%s worktree=%q", next.Status, next.WorktreePath)
	}
	if next.ClaudeSessionID == "old-claude-session" || next.ClaudeSessionID == "" ||
		next.ACPSessionID == "old-acp-session" {
		t.Fatalf("new attempt session inherited: claude=%q acp=%q", next.ClaudeSessionID, next.ACPSessionID)
	}
	if next.CurrentDecision != nil || len(next.Interventions) != 0 || next.Baseline != nil ||
		next.DiffStat != nil || next.ArtifactCheck != nil || next.Usage != nil ||
		next.FailureClass != "" || next.Output != "" || next.Error != "" || len(next.Events) != 0 {
		t.Fatalf("new attempt inherited old runtime state: %+v", next)
	}
	if next.AttemptBaseRef == nil || next.AttemptBaseRef.SourceTaskID != old.ID ||
		next.AttemptBaseRef.SourceAttempt != 1 || next.AttemptBaseRef.NodeStatus != model.TaskFailed {
		t.Fatalf("AttemptBaseRef wrong: %+v", next.AttemptBaseRef)
	}

	// 旧 Attempt 保持 failed 且标记被接替；旧 token 回收后不可用，新 Attempt token 独立。
	oldAfter, ok := store.Get(old.ID)
	if !ok || oldAfter.Status != model.TaskFailed || oldAfter.SupersededByTaskID != next.ID {
		t.Fatalf("old attempt mutated wrong: %+v", oldAfter)
	}
	hooks.RetireAttempt(old.ID, oldAfter.EffectiveAttempt())
	if _, _, ok := hooks.AuthenticateHookToken(oldToken); ok {
		t.Fatal("old attempt hook token still authenticates after retire")
	}
	if _, err := hooks.RegisterPendingWithToken(oldToken, HookPayload{RequestID: "old-req", ToolName: "Bash"}); !errors.Is(err, ErrHookTokenInvalid) {
		t.Fatalf("old hook token register err=%v want ErrHookTokenInvalid", err)
	}
	newToken, err := hooks.IssueHookToken(next.ID, next.Attempt)
	if err != nil || newToken == "" || newToken == oldToken {
		t.Fatalf("new attempt hook token wrong: %q err=%v", newToken, err)
	}
	taskID, attempt, ok := hooks.AuthenticateHookToken(newToken)
	if !ok || taskID != next.ID || attempt != 2 {
		t.Fatalf("new token binding=(%q,%d,%v) want (%q,2,true)", taskID, attempt, ok, next.ID)
	}
	// 跨 Attempt token 精确回收：同 taskID 的不同 attempt token 互不影响。
	tokA1, _ := hooks.IssueHookToken("task-same", 1)
	tokA2, _ := hooks.IssueHookToken("task-same", 2)
	hooks.RevokeHookTokensForAttempt("task-same", 1)
	if _, _, ok := hooks.AuthenticateHookToken(tokA1); ok {
		t.Fatal("attempt1 token not revoked by precise revoke")
	}
	if _, _, ok := hooks.AuthenticateHookToken(tokA2); !ok {
		t.Fatal("attempt2 token wrongly revoked by attempt1 precise revoke")
	}

	// 新 Attempt 事件与审计归属 (LogicalTaskID, Attempt=2)。
	if _, err := store.Update(next.ID, func(x *model.Task) bool {
		store.AppendEvent(x, model.TaskEvent{Type: model.EventText, Text: "new event"})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	gotNext, _ := store.Get(next.ID)
	if len(gotNext.Events) == 0 {
		t.Fatal("new attempt event missing")
	}
	for _, ev := range gotNext.Events {
		if ev.LogicalTaskID != "lt-m42" || ev.Attempt != 2 {
			t.Fatalf("new attempt event identity wrong: %+v", ev)
		}
	}
	auditReq := permReq("audit-req", "Edit", "edit", standardOptions())
	rec := buildPermissionAuditRecord(next.ID, gotNext, auditReq, sandbox.AuditEventTypePermissionEvaluation, "in_lease", "", nil)
	if rec.LogicalTaskID != "lt-m42" || rec.TaskID != next.ID || rec.Attempt != 2 ||
		rec.Principal != sandbox.AttemptPrincipal(next.ID, 2) {
		t.Fatalf("audit identity wrong for new attempt: %+v", rec)
	}
}

func TestM42_ScopedSessionBoundToLogicalTaskIDAndAttempt(t *testing.T) {
	bus := NewEventBus()
	store := newTestTaskStoreDir(t, testTempDir(t))
	defer func() { _ = store.Close() }()
	tt, err := store.Create(&model.Task{
		ProjectID: "p", Prompt: "scoped-m42", Status: model.TaskRunning,
		Agent: "claude", LogicalTaskID: "lt-scoped-m42", Attempt: 1,
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	fa := newFakePermAdapter()
	pw := WirePermission(fa, bus, store, tt.ID, nil, time.Minute, nil, nil)
	t.Cleanup(pw.Unwire)
	pw.SetSandbox(sandbox.NewLeaseSandbox(sandbox.NewMemoryLeaseManager(nil)))
	editReq := func(id, path string) agent.PermissionRequest {
		req := permReq(id, "Edit", "edit", standardOptions())
		raw, _ := json.Marshal(map[string]any{"file_path": path})
		req.RawInput = raw
		return req
	}

	// Attempt1 人工 approve_session 记住 scoped session。
	fa.emitPerm(editReq("m42-req-1", "D:/work/m42.go"))
	waitForStatus(t, store, tt.ID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("m42-req-1", "approve_session"); err != nil {
		t.Fatalf("resolve approve_session: %v", err)
	}
	// 同 Attempt1 同 scope 自动放行。
	fa.emitPerm(editReq("m42-req-2", "D:/work/m42.go"))
	if fa.approveCount() != 2 {
		t.Fatalf("same attempt scope should auto-pass: approveCount=%d want 2", fa.approveCount())
	}

	// 同 Attempt 编号但 LogicalTaskID 变化：scoped session 必须失效（绑 LogicalTaskID）。
	if _, err := store.Update(tt.ID, func(x *model.Task) bool {
		x.LogicalTaskID = "lt-scoped-m42-other"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	fa.emitPerm(editReq("m42-req-3", "D:/work/m42.go"))
	task, _ := store.Get(tt.ID)
	if task.CurrentDecision == nil || task.CurrentDecision.ID != "m42-req-3" {
		t.Fatalf("scoped session crossed logical task id: %+v", task.CurrentDecision)
	}
	if err := pw.Resolve("m42-req-3", "deny"); err != nil {
		t.Fatal(err)
	}

	// Attempt 递增后同样不继承。
	if _, err := store.Update(tt.ID, func(x *model.Task) bool {
		x.LogicalTaskID = "lt-scoped-m42"
		x.Attempt = 2
		return true
	}); err != nil {
		t.Fatal(err)
	}
	fa.emitPerm(editReq("m42-req-4", "D:/work/m42.go"))
	task, _ = store.Get(tt.ID)
	if task.CurrentDecision == nil || task.CurrentDecision.ID != "m42-req-4" {
		t.Fatalf("scoped session crossed attempt: %+v", task.CurrentDecision)
	}
	if err := pw.Resolve("m42-req-4", "deny"); err != nil {
		t.Fatal(err)
	}
	// ClearScopedSessions 显式清空（终态/失效边界）。
	pw.ClearScopedSessions()
	fa.emitPerm(editReq("m42-req-5", "D:/work/m42.go"))
	task, _ = store.Get(tt.ID)
	if task.CurrentDecision == nil || task.CurrentDecision.ID != "m42-req-5" {
		t.Fatalf("cleared scoped session still auto-passed: %+v", task.CurrentDecision)
	}
	if err := pw.Resolve("m42-req-5", "deny"); err != nil {
		t.Fatal(err)
	}
}
