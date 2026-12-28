package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

type attemptFixture struct {
	store *TaskStore
	rs    *RequirementStore
	req   *model.Requirement
	n1    *model.Task
	n2    *model.Task
	repo  string
	dir   string
}

func newAttemptFixture(t *testing.T) *attemptFixture {
	t.Helper()
	t.Setenv("PIEQI_HOME", testTempDir(t))
	dir := testTempDir(t)
	ts := newTestTaskStoreDir(t, dir)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	repo := gitProjectPath(t)
	req, err := rs.Create(&model.Requirement{
		Title:       "m4-1 attempt",
		ProjectPath: repo,
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "impl ok", Verifiable: true},
			{ID: "ac2", Text: "test ok", Verifiable: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{
			{NodeID: "N1", Title: "impl", Role: model.RoleBackend, Agent: "cursor",
				Prompt: "implement N1", CoversAC: []string{"ac1"}, Verify: model.VerifyAuto},
			{NodeID: "N2", Title: "test", Role: model.RoleTest, Agent: "cursor",
				Prompt: "test N2", CoversAC: []string{"ac2"}, Verify: model.VerifyHuman,
				DependsOnNodes: []string{"N1"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	out, err := rs.MaterializePinnedPlan(req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	byNode := map[string]*model.Task{}
	for _, tk := range out.Tasks {
		byNode[tk.NodeID] = tk
	}
	n1, n2 := byNode["N1"], byNode["N2"]
	if n1 == nil || n2 == nil {
		t.Fatalf("materialized nodes missing: %+v", byNode)
	}
	req, ok := rs.Get(req.ID)
	if !ok || req == nil {
		t.Fatal("requirement missing after materialize")
	}
	return &attemptFixture{store: ts, rs: rs, req: req, n1: n1, n2: n2, repo: repo, dir: dir}
}

func failTaskForAttempt(t *testing.T, ts *TaskStore, id string, mutate func(*model.Task)) *model.Task {
	t.Helper()
	now := time.Now()
	updated, err := ts.Update(id, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		x.Error = "boom"
		x.FinishedAt = &now
		if mutate != nil {
			mutate(x)
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func TestCreateNextAttempt_CopiesNodeDepsACAndBaseRef(t *testing.T) {
	fx := newAttemptFixture(t)
	old := failTaskForAttempt(t, fx.store, fx.n2.ID, func(x *model.Task) {
		x.WorktreePath = filepath.Join(fx.repo, ".worktrees", x.ID)
		x.Output = "old attempt output"
		x.SandboxMode = model.SandboxModeSandbox
		x.Skills = []string{"skill-a"}
		x.Baseline = &model.TaskBaseline{HeadSHA: "old-sha", CapturedAt: time.Now()}
		x.Interventions = []model.Intervention{{ID: "iv1", Kind: "append_prompt", Text: "hi"}}
	})
	oldSessionID := old.ClaudeSessionID

	res, err := CreateNextAttempt(context.Background(), fx.store, fx.rs, old.ID, AttemptCreateOptions{IdempotencyKey: "req-1"})
	if err != nil {
		t.Fatalf("CreateNextAttempt: %v", err)
	}
	if res.Idempotent {
		t.Fatal("first create must not be idempotent")
	}
	next := res.Task
	if next == nil || next.ID == "" || next.ID == old.ID {
		t.Fatalf("new task id=%v old=%s", next, old.ID)
	}
	if next.LogicalTaskID != old.LogicalTaskID {
		t.Fatalf("LogicalTaskID=%q want reuse %q", next.LogicalTaskID, old.LogicalTaskID)
	}
	if next.Attempt != old.EffectiveAttempt()+1 || next.Attempt != 2 {
		t.Fatalf("Attempt=%d want 2", next.Attempt)
	}
	if next.Status != model.TaskPlanned {
		t.Fatalf("new attempt status=%s want planned", next.Status)
	}
	if next.NodeID != old.NodeID || next.RequirementID != old.RequirementID || next.Role != old.Role {
		t.Fatalf("node identity not copied: %+v", next)
	}
	if next.Verify != old.Verify {
		t.Fatalf("verify=%q want %q", next.Verify, old.Verify)
	}
	if len(next.CoversAC) != 1 || next.CoversAC[0] != "ac2" {
		t.Fatalf("covers_ac=%v want [ac2]", next.CoversAC)
	}
	if len(next.DependsOn) != 1 || next.DependsOn[0] != fx.n1.ID {
		t.Fatalf("depends_on=%v want [%s]", next.DependsOn, fx.n1.ID)
	}
	if len(next.Skills) != 1 || next.Skills[0] != "skill-a" {
		t.Fatalf("skills=%v", next.Skills)
	}
	if next.Prompt != old.Prompt || next.Title != old.Title || next.Agent != old.Agent {
		t.Fatalf("planning context not copied: prompt=%q title=%q agent=%q", next.Prompt, next.Title, next.Agent)
	}
	if next.WorktreePath != "" {
		t.Fatalf("new attempt must not reuse old worktree: %q", next.WorktreePath)
	}
	if next.ClaudeSessionID == oldSessionID || next.ClaudeSessionID == "" {
		t.Fatalf("session id must be new: old=%q new=%q", oldSessionID, next.ClaudeSessionID)
	}
	if next.CurrentDecision != nil || len(next.Interventions) != 0 || len(next.Events) != 0 ||
		next.Output != "" || next.Baseline != nil || next.Error != "" {
		t.Fatalf("new attempt inherited old runtime state: %+v", next)
	}
	if !next.IsSandbox() {
		t.Fatalf("sandbox_mode_at_start=%q want copied sandbox", next.SandboxMode)
	}
	base := next.AttemptBaseRef
	if base == nil {
		t.Fatal("AttemptBaseRef missing")
	}
	if base.SourceTaskID != old.ID || base.SourceAttempt != 1 || base.NodeID != old.NodeID ||
		base.NodeStatus != model.TaskFailed || base.NodeCompleted {
		t.Fatalf("AttemptBaseRef source/node state wrong: %+v", base)
	}
	if base.BaseRef != fx.req.IntegrationBranch || base.BaseRef == "" {
		t.Fatalf("AttemptBaseRef.BaseRef=%q want %q", base.BaseRef, fx.req.IntegrationBranch)
	}
	wantCommit := strings.TrimSpace(fixtureGit(t, fx.repo, "rev-parse", fx.req.IntegrationBranch))
	if base.Commit == "" || base.Commit != wantCommit {
		t.Fatalf("AttemptBaseRef.Commit=%q want %q", base.Commit, wantCommit)
	}
	if base.CapturedAt.IsZero() {
		t.Fatal("AttemptBaseRef.CapturedAt zero")
	}

	oldAfter, ok := fx.store.Get(old.ID)
	if !ok {
		t.Fatal("old task missing")
	}
	if oldAfter.Status != model.TaskFailed {
		t.Fatalf("old attempt status=%s want failed (must not rewrite)", oldAfter.Status)
	}
	if oldAfter.SupersededByTaskID != next.ID || oldAfter.SupersededAt == nil {
		t.Fatalf("old superseded marker missing: %+v", oldAfter)
	}
	if oldAfter.Error != "boom" {
		t.Fatalf("old error changed: %q", oldAfter.Error)
	}
	if len(oldAfter.Events) == 0 {
		t.Fatal("old attempt missing superseded event")
	}
	last := oldAfter.Events[len(oldAfter.Events)-1]
	if last.LogicalTaskID != old.LogicalTaskID || last.Attempt != 1 || !strings.Contains(last.Text, "接替") {
		t.Fatalf("superseded event not bound/wrong: %+v", last)
	}

	if err := fx.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestTaskStoreDir(t, fx.dir)
	gotNew, ok := reopened.Get(next.ID)
	if !ok || gotNew == nil {
		t.Fatal("reopened new attempt missing")
	}
	if gotNew.Attempt != 2 || gotNew.LogicalTaskID != old.LogicalTaskID || gotNew.AttemptBaseRef == nil ||
		gotNew.AttemptBaseRef.SourceTaskID != old.ID || gotNew.AttemptBaseRef.Commit != wantCommit {
		t.Fatalf("persisted new attempt mismatch: %+v base=%+v", gotNew, gotNew.AttemptBaseRef)
	}
	gotOld, ok := reopened.Get(old.ID)
	if !ok || gotOld == nil || gotOld.Status != model.TaskFailed || gotOld.SupersededByTaskID != next.ID {
		t.Fatalf("persisted old attempt mismatch: %+v", gotOld)
	}
}

func TestCreateNextAttempt_DownstreamByNodeCompleted(t *testing.T) {
	fx := newAttemptFixture(t)
	failTaskForAttempt(t, fx.store, fx.n1.ID, nil)

	// 新 Attempt 尚未完成：节点未完成，下游仍不满足。
	res2, err := CreateNextAttempt(context.Background(), fx.store, fx.rs, fx.n1.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("attempt2: %v", err)
	}
	a2 := res2.Task
	if DepsSatisfied(fx.store, fx.n2) {
		t.Fatal("downstream must stay blocked while new attempt is planned")
	}
	for _, r := range ReadyPlannedTasks(fx.store, fx.req.ID) {
		if r.ID == fx.n2.ID {
			t.Fatalf("downstream N2 must not be ready before node completed: %+v", r)
		}
	}
	// 新 Attempt 再次失败：节点仍未完成。
	failTaskForAttempt(t, fx.store, a2.ID, nil)
	if DepsSatisfied(fx.store, fx.n2) {
		t.Fatal("downstream must stay blocked after attempt2 failed")
	}
	// Attempt+2（从最新 failed attempt2 创建）：Attempt=3，仍复用 LogicalTaskID。
	res3, err := CreateNextAttempt(context.Background(), fx.store, fx.rs, a2.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("attempt3: %v", err)
	}
	a3 := res3.Task
	if a3.Attempt != 3 || a3.LogicalTaskID != fx.n1.LogicalTaskID {
		t.Fatalf("attempt3 identity=%d/%q", a3.Attempt, a3.LogicalTaskID)
	}
	if DepsSatisfied(fx.store, fx.n2) {
		t.Fatal("downstream must stay blocked while attempt3 is planned")
	}
	// 新 Attempt 完成 → 节点 completed → 下游满足并可由调度器唤醒。
	if _, err := fx.store.Update(a3.ID, func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !DepsSatisfied(fx.store, fx.n2) {
		t.Fatalf("downstream should be satisfied after attempt3 completed; deps=%v", fx.n2.DependsOn)
	}
	if len(fx.n2.DependsOn) != 1 || fx.n2.DependsOn[0] != fx.n1.ID {
		t.Fatalf("downstream DependsOn should remain original edge: %v", fx.n2.DependsOn)
	}

	started := []string{}
	tr := &TaskRunner{
		logger:       zap.NewNop(),
		store:        fx.store,
		bus:          NewEventBus(),
		requirements: fx.rs,
		startPlannedFn: func(_ context.Context, task *model.Task) {
			started = append(started, task.ID)
		},
	}
	completed, _ := fx.store.Get(a3.ID)
	tr.scheduleReadyDependents(completed)
	n2After, _ := fx.store.Get(fx.n2.ID)
	if n2After.Status != model.TaskPending {
		t.Fatalf("downstream N2 status=%s want pending after node completed", n2After.Status)
	}
	if len(started) != 1 || started[0] != fx.n2.ID {
		t.Fatalf("started=%v want only N2", started)
	}
}

func attemptErrCode(err error) string {
	var ae *AttemptError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestCreateNextAttempt_RejectsInvalidStatesAndIdempotency(t *testing.T) {
	t.Setenv("PIEQI_HOME", testTempDir(t))
	ts := newTestTaskStore(t)

	// 非 failed/cancelled 状态拒绝（旧 Attempt 不就地改 completed，也不允许从活跃态派生）。
	for _, st := range []model.TaskStatus{
		model.TaskPlanned, model.TaskPending, model.TaskRunning, model.TaskWaitingInput,
		model.TaskCompleted,
	} {
		tk, err := ts.Create(&model.Task{ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "x", Status: st})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := CreateNextAttempt(context.Background(), ts, nil, tk.ID, AttemptCreateOptions{}); attemptErrCode(err) != AttemptCodeSourceNotFailed {
			t.Fatalf("status %s: code=%q err=%v, want %s", st, attemptErrCode(err), err, AttemptCodeSourceNotFailed)
		}
	}
	// cancelled（如用户拒绝审批）可显式创建 Attempt+1，旧 Attempt 保留 cancelled 留痕。
	cancelled, err := ts.Create(&model.Task{ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "denied", Status: model.TaskCancelled})
	if err != nil {
		t.Fatal(err)
	}
	cres, err := CreateNextAttempt(context.Background(), ts, nil, cancelled.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("cancelled source attempt: %v", err)
	}
	if cres.Task == nil || cres.Task.Attempt != 2 || cres.Task.Status != model.TaskPlanned {
		t.Fatalf("cancelled source next=%+v", cres.Task)
	}
	if old, _ := ts.Get(cancelled.ID); old == nil || old.Status != model.TaskCancelled || old.SupersededByTaskID != cres.Task.ID {
		t.Fatalf("cancelled source must stay cancelled and link successor: %+v", old)
	}
	// meta 编排任务不可重试。
	meta, err := ts.Create(&model.Task{ProjectID: "p", Prompt: "x", Title: "[plan] 需求", Status: model.TaskFailed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateNextAttempt(context.Background(), ts, nil, meta.ID, AttemptCreateOptions{}); attemptErrCode(err) != AttemptCodeMetaTask {
		t.Fatalf("meta task code=%q err=%v", attemptErrCode(err), err)
	}
	// 不存在。
	if _, err := CreateNextAttempt(context.Background(), ts, nil, "missing", AttemptCreateOptions{}); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("missing err=%v, want ErrTaskNotFound", err)
	}

	shortPath := t.TempDir()
	src, err := ts.Create(&model.Task{
		ProjectID: "p", ProjectPath: shortPath, WorktreePath: shortPath, Prompt: "retry me",
		Status: model.TaskFailed, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	res1, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{IdempotencyKey: "k1"})
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	a2 := res1.Task
	if a2.Attempt != 2 || a2.LogicalTaskID != src.ID || a2.Status != model.TaskPlanned {
		t.Fatalf("attempt2=%+v", a2)
	}
	if !a2.IsSandbox() {
		t.Fatalf("sandbox mode should inherit old when no override: %q", a2.SandboxMode)
	}
	// 同一幂等键重试：返回既有 Attempt，不新建。
	res2, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{IdempotencyKey: "k1"})
	if err != nil || !res2.Idempotent || res2.Task.ID != a2.ID {
		t.Fatalf("idempotent retry: res=%+v err=%v", res2, err)
	}
	// 不同幂等键：冲突。
	if _, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{IdempotencyKey: "k2"}); attemptErrCode(err) != AttemptCodeIdempotencyConflict {
		t.Fatalf("different key code=%q err=%v", attemptErrCode(err), err)
	}
	// 无幂等键且已有活跃 Attempt：in_progress。
	if _, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{}); attemptErrCode(err) != AttemptCodeInProgress {
		t.Fatalf("active attempt code=%q err=%v", attemptErrCode(err), err)
	}
	// 短路径 direct path（WorktreePath==ProjectPath）保持原路径语义。
	if a2.WorktreePath != src.WorktreePath || a2.WorktreePath != src.ProjectPath {
		t.Fatalf("short-path worktree=%q want %q", a2.WorktreePath, src.ProjectPath)
	}
	// Attempt2 失败后可从 Attempt2 创建 Attempt3；旧 Attempt1 已 stale。
	failTaskForAttempt(t, ts, a2.ID, nil)
	if _, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{}); attemptErrCode(err) != AttemptCodeAlreadyExists {
		t.Fatalf("stale source code=%q err=%v", attemptErrCode(err), err)
	}
	off := model.SandboxModeOff
	res3, err := CreateNextAttempt(context.Background(), ts, nil, a2.ID, AttemptCreateOptions{SandboxMode: &off, ConfirmSandboxDowngrade: true})
	if err != nil {
		t.Fatalf("attempt3: %v", err)
	}
	a3 := res3.Task
	if a3.Attempt != 3 || a3.LogicalTaskID != src.ID || a3.IsSandbox() {
		t.Fatalf("attempt3=%+v sandbox=%v", a3, a3.IsSandbox())
	}
	// 旧 Attempt 仍 failed，不就地改 completed。
	oldAfter, _ := ts.Get(src.ID)
	if oldAfter.Status != model.TaskFailed {
		t.Fatalf("old status=%s", oldAfter.Status)
	}

	// 并发同一幂等键：只创建一个 Attempt，其余幂等返回同一 ID。
	src2, _ := ts.Create(&model.Task{ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "race", Status: model.TaskFailed})
	const workers = 8
	var wg sync.WaitGroup
	ids := make([]string, workers)
	errs := make([]error, workers)
	idemFlags := make([]bool, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r, e := CreateNextAttempt(context.Background(), ts, nil, src2.ID, AttemptCreateOptions{IdempotencyKey: "same"})
			errs[i] = e
			if r != nil && r.Task != nil {
				ids[i] = r.Task.ID
				idemFlags[i] = r.Idempotent
			}
		}(i)
	}
	close(start)
	wg.Wait()
	createdCount := 0
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d err=%v", i, errs[i])
		}
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("worker %d id=%q want %q", i, ids[i], ids[0])
		}
		if !idemFlags[i] {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("non-idempotent successes=%d want 1", createdCount)
	}
	count := 0
	for _, tk := range ts.List() {
		if tk.EffectiveLogicalTaskID() == src2.ID {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("logical attempts count=%d want 2 (source + one new)", count)
	}
}

func TestProjectForTaskUsesAttemptBaseRefCommit(t *testing.T) {
	tr := &TaskRunner{}
	task := &model.Task{
		ProjectID: "p", ProjectPath: "D:/repo", RequirementID: "r",
		AttemptBaseRef: &model.AttemptBaseRef{Commit: "deadbeef"},
	}
	p := tr.projectForTask(task)
	if p.BaseRef != "deadbeef" {
		t.Fatalf("project BaseRef=%q want AttemptBaseRef.Commit", p.BaseRef)
	}
}

func TestAttemptIdentity_EventsAuditLeaseBound(t *testing.T) {
	t.Setenv("PIEQI_HOME", testTempDir(t))
	ts := newTestTaskStore(t)
	src, err := ts.Create(&model.Task{
		ProjectID: "p", ProjectPath: t.TempDir(), Prompt: "bind", Status: model.TaskFailed,
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := CreateNextAttempt(context.Background(), ts, nil, src.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	newTask := res.Task
	if _, err := ts.Update(newTask.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Update(newTask.ID, func(x *model.Task) bool {
		ts.AppendEvent(x, model.TaskEvent{Type: model.EventText, Text: "hello"})
		return true
	}); err != nil {
		t.Fatal(err)
	}

	// 权限事件 + 审计绑定 (LogicalTaskID, Attempt)。
	fa := newFakePermAdapter()
	bus := NewEventBus()
	pw := WirePermission(fa, bus, ts, newTask.ID, nil, time.Minute, []string{"edit"}, nil)
	defer pw.Unwire()
	audit := sandbox.NewMemoryAuditSink()
	pw.SetAuditSink(audit)
	req := permReq("req-bind", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
	fa.emitPerm(req)
	deadline := time.Now().Add(2 * time.Second)
	for audit.Count() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	recs := audit.Events()
	if len(recs) < 3 {
		t.Fatalf("audit records=%d want >=3", len(recs))
	}
	for _, rec := range recs {
		if rec.TaskID != newTask.ID || rec.LogicalTaskID != newTask.EffectiveLogicalTaskID() ||
			rec.Attempt != 2 || rec.Principal != sandbox.AttemptPrincipal(newTask.ID, 2) {
			t.Fatalf("audit identity not bound to attempt2: %+v", rec)
		}
	}
	got, _ := ts.Get(newTask.ID)
	if len(got.Events) == 0 {
		t.Fatal("new attempt events missing")
	}
	for _, ev := range got.Events {
		if ev.LogicalTaskID != src.EffectiveLogicalTaskID() || ev.Attempt != 2 {
			t.Fatalf("task event identity not bound: %+v", ev)
		}
	}

	// 租约绑定 (LogicalTaskID, Attempt)：旧 Attempt 租约不被新 Attempt 继承。
	classified := sandbox.DefaultResolver().Apply(req, "claude")
	oldTask, _ := ts.Get(src.ID)
	mgr := sandbox.NewMemoryLeaseManager(nil)
	if _, err := mgr.Grant(sandbox.LeaseGrant{
		LeaseID: "l-old", LogicalTaskID: oldTask.EffectiveLogicalTaskID(), TaskID: oldTask.ID, Attempt: 1,
		Principal: sandbox.AttemptPrincipal(oldTask.ID, 1),
		Resource:  sandbox.ResourceFromRequest(classified),
		Operation: sandbox.OperationFromCanonicalOp(classified.CanonicalOp),
		TTL:       time.Hour, PolicyVersion: "v5",
	}); err != nil {
		t.Fatal(err)
	}
	sb := sandbox.NewLeaseSandbox(mgr)
	newForLease, _ := ts.Get(newTask.ID)
	if gotVerdict := sb.Check(newForLease, classified); gotVerdict != sandbox.OutOfLease {
		t.Fatalf("old attempt lease leaked to new attempt: verdict=%v", gotVerdict)
	}
	if _, err := mgr.Grant(sandbox.LeaseGrant{
		LeaseID: "l-new", LogicalTaskID: newForLease.EffectiveLogicalTaskID(), TaskID: newForLease.ID, Attempt: 2,
		Principal: sandbox.AttemptPrincipal(newForLease.ID, 2),
		Resource:  sandbox.ResourceFromRequest(classified),
		Operation: sandbox.OperationFromCanonicalOp(classified.CanonicalOp),
		TTL:       time.Hour, PolicyVersion: "v5",
	}); err != nil {
		t.Fatal(err)
	}
	if gotVerdict := sb.Check(newForLease, classified); gotVerdict != sandbox.InLease {
		t.Fatalf("new attempt lease should match: verdict=%v", gotVerdict)
	}
	mismatch := mgr.CheckLease(sandbox.LeaseCheckRequest{
		TaskID: newForLease.ID, LogicalTaskID: "other-logical", Attempt: 2,
		Principal: sandbox.AttemptPrincipal(newForLease.ID, 2),
		Resource:  sandbox.ResourceFromRequest(classified),
		Operation: sandbox.OperationFromCanonicalOp(classified.CanonicalOp),
	})
	if mismatch.Allowed {
		t.Fatal("lease must not match mismatched LogicalTaskID")
	}
}

func TestCreateNextAttempt_CopiesWorktreeFlagAndResetsWorktreePath(t *testing.T) {
	dir := testTempDir(t)
	t.Setenv("PIEQI_HOME", dir)
	store := newTestTaskStoreDir(t, dir)
	repo := t.TempDir()
	old, err := store.Create(&model.Task{
		ProjectID: "p-attempt-wt", ProjectPath: repo, WorktreePath: t.TempDir(),
		Worktree: true, Prompt: "p", Agent: "claude",
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskFailed,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := CreateNextAttempt(context.Background(), store, nil, old.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("CreateNextAttempt: %v", err)
	}
	next := res.Task
	if next == nil {
		t.Fatal("nil next task")
	}
	if !next.Worktree {
		t.Fatalf("Worktree flag not propagated: %+v", next)
	}
	if next.WorktreePath != "" {
		t.Fatalf("WorktreePath=%q want empty (new attempt creates its own worktree)", next.WorktreePath)
	}
	if next.Attempt != 2 || next.ProjectPath != repo {
		t.Fatalf("next identity wrong: attempt=%d project=%q", next.Attempt, next.ProjectPath)
	}

	// 项目根布局任务（Worktree=false 且 WorktreePath==ProjectPath）保持原路径语义。
	root, err := store.Create(&model.Task{
		ProjectID: "p-attempt-root", ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: "claude", SandboxMode: model.SandboxModeSandbox, Status: model.TaskFailed,
	})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := CreateNextAttempt(context.Background(), store, nil, root.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("CreateNextAttempt root: %v", err)
	}
	if res2.Task == nil || res2.Task.Worktree || !sameTestPath(res2.Task.WorktreePath, repo) {
		t.Fatalf("root layout next attempt wrong: %+v", res2.Task)
	}
}

func TestBuildNextAttemptTask_SandboxLayoutSnapshot(t *testing.T) {
	repo := t.TempDir()
	now := time.Now()

	rootSrc := &model.Task{
		ID: "a1", ProjectPath: repo, WorktreePath: repo, Status: model.TaskFailed,
		SandboxMode: model.SandboxModeSandbox, SandboxLayout: "project_root",
	}
	if next := buildNextAttemptTask(rootSrc, "", "", AttemptCreateOptions{}, now); next.SandboxLayout != "project_root" {
		t.Fatalf("inherited sandbox layout=%q want project_root", next.SandboxLayout)
	}

	wtSrc := &model.Task{
		ID: "b1", ProjectPath: repo, Worktree: true, Status: model.TaskFailed,
		SandboxMode: model.SandboxModeSandbox, SandboxLayout: "worktree",
	}
	if next := buildNextAttemptTask(wtSrc, "", "", AttemptCreateOptions{}, now); next.SandboxLayout != "worktree" {
		t.Fatalf("worktree sandbox layout=%q want worktree", next.SandboxLayout)
	}

	// 显式降级：新 Attempt 的模式与布局都在同一时点按新值固化，不沿用旧 worktree 布局。
	off := model.SandboxModeOff
	nextOff := buildNextAttemptTask(wtSrc, "", "", AttemptCreateOptions{SandboxMode: &off, ConfirmSandboxDowngrade: true}, now)
	if nextOff.IsSandbox() || nextOff.SandboxLayout != "" {
		t.Fatalf("downgraded attempt mode=%q layout=%q want off/empty", nextOff.SandboxMode, nextOff.SandboxLayout)
	}

	plain := &model.Task{ID: "c1", ProjectPath: repo, WorktreePath: repo, Status: model.TaskFailed}
	if next := buildNextAttemptTask(plain, "", "", AttemptCreateOptions{}, now); next.SandboxLayout != "" {
		t.Fatalf("non-sandbox attempt layout=%q want empty", next.SandboxLayout)
	}
}
