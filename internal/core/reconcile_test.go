package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// reconcileBase 是补拉单测的固定"过去时刻"，用假时钟（reconcileOnceAt 的 now）
// 推进就绪时长，不去等墙钟（AC-1.1/1.2 的验法要求）。
var reconcileBase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// newReconcileRunner 造一个带 pinned plan 的补拉环境；startPlannedFn 拦掉真实 agent。
func newReconcileRunner(t *testing.T) (*TaskRunner, *TaskStore, *RequirementStore, *[]string, *model.Requirement) {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "reconcile", ProjectPath: t.TempDir(), Status: model.RequirementActive,
	})
	if err != nil {
		t.Fatalf("create requirement: %v", err)
	}
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.Status = model.RequirementActive
		r.PlanRevisions = []model.PlanRevision{{ID: "rev1", Nodes: []model.NodeRevision{{NodeID: "N1"}}}}
		r.ExecutionPin = &model.ExecutionPin{PlanRevisionID: "rev1"}
		return true
	}); err != nil {
		t.Fatalf("pin plan: %v", err)
	}
	started := new([]string)
	tr := &TaskRunner{
		logger: zap.NewNop(), store: ts, bus: NewEventBus(), requirements: rs,
		startPlannedFn: func(_ context.Context, task *model.Task) {
			*started = append(*started, task.ID)
		},
	}
	tr.SetReconcileConfig(ReconcileConfig{Enabled: true, Interval: 30 * time.Second, MinWait: 30 * time.Second})
	return tr, ts, rs, started, req
}

func newCompletedDep(t *testing.T, ts *TaskStore, reqID string, finished time.Time) *model.Task {
	t.Helper()
	tk, err := ts.Create(&model.Task{
		Status: model.TaskCompleted, RequirementID: reqID,
		Title: "dep", Role: model.RoleBackend, Agent: "cursor",
		FinishedAt: &finished,
	})
	if err != nil {
		t.Fatalf("create dep: %v", err)
	}
	return tk
}

func newPlannedCandidate(t *testing.T, ts *TaskStore, reqID string, deps []string, role model.TaskRole) *model.Task {
	t.Helper()
	tk, err := ts.Create(&model.Task{
		Status: model.TaskPlanned, RequirementID: reqID, NodeID: "N1",
		Role: role, Agent: "cursor", Prompt: "candidate", Title: "candidate",
		DependsOn: deps,
	})
	if err != nil {
		t.Fatalf("create candidate: %v", err)
	}
	return tk
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func reqEventTexts(t *testing.T, rs *RequirementStore, reqID string) []string {
	t.Helper()
	r, ok := rs.Get(reqID)
	if !ok {
		t.Fatalf("requirement %s missing", reqID)
	}
	out := make([]string, 0, len(r.Events))
	for _, ev := range r.Events {
		out = append(out, ev.Text)
	}
	return out
}

// AC-1.1：依赖全部 completed、自身 planned、就绪超阈值 → 一次补拉后 pending 并启动。
func TestReconcile_StartsStarvedPlanned(t *testing.T) {
	tr, ts, _, started, req := newReconcileRunner(t)
	dep := newCompletedDep(t, ts, req.ID, reconcileBase)
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)

	tr.reconcileOnceAt(context.Background(), reconcileBase.Add(31*time.Second))

	if !containsID(*started, cand.ID) {
		t.Fatalf("starved planned task not started; started=%v", *started)
	}
	if got := statusOf(t, ts, cand.ID); got != model.TaskPending {
		t.Fatalf("status=%s want pending", got)
	}
}

// AC-1.2：就绪只到阈值减 1 秒 → 不拉起，仍为 planned。
func TestReconcile_SkipsBelowThreshold(t *testing.T) {
	tr, ts, _, started, req := newReconcileRunner(t)
	dep := newCompletedDep(t, ts, req.ID, reconcileBase)
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)

	tr.reconcileOnceAt(context.Background(), reconcileBase.Add(29*time.Second))

	if len(*started) != 0 {
		t.Fatalf("started=%v want none below threshold", *started)
	}
	if got := statusOf(t, ts, cand.ID); got != model.TaskPlanned {
		t.Fatalf("status=%s want planned", got)
	}
}

// AC-1.3：前置未完成（running）的票，即使等很久也不补拉。
func TestReconcile_IgnoresUnsatisfiedDeps(t *testing.T) {
	tr, ts, _, started, req := newReconcileRunner(t)
	dep, err := ts.Create(&model.Task{
		Status: model.TaskRunning, RequirementID: req.ID,
		Title: "running dep", Role: model.RoleBackend, Agent: "cursor",
	})
	if err != nil {
		t.Fatalf("create running dep: %v", err)
	}
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)

	tr.reconcileOnceAt(context.Background(), reconcileBase.Add(10*time.Minute))

	if len(*started) != 0 {
		t.Fatalf("started=%v want none with unsatisfied deps", *started)
	}
	if got := statusOf(t, ts, cand.ID); got != model.TaskPlanned {
		t.Fatalf("status=%s want planned", got)
	}
}

// AC-1.4：补拉命中但被实现类并行上限挡住 → 保持 planned、无 error、留下可查原因。
func TestReconcile_ParallelCapKeepsPlanned(t *testing.T) {
	tr, ts, rs, started, req := newReconcileRunner(t)
	// 一张正在跑的实现类票占满 maxImpl=1。
	if _, err := ts.Create(&model.Task{
		Status: model.TaskRunning, RequirementID: req.ID,
		Title: "active impl", Role: model.RoleBackend, Agent: "cursor",
	}); err != nil {
		t.Fatalf("create active impl: %v", err)
	}
	dep := newCompletedDep(t, ts, req.ID, reconcileBase)
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)

	tr.reconcileOnceAt(context.Background(), reconcileBase.Add(time.Minute))

	if len(*started) != 0 {
		t.Fatalf("started=%v want none (parallel cap)", *started)
	}
	got, _ := ts.Get(cand.ID)
	if got.Status != model.TaskPlanned {
		t.Fatalf("status=%s want planned", got.Status)
	}
	if got.Error != "" {
		t.Fatalf("error=%q want empty (not a failure)", got.Error)
	}
	found := false
	for _, text := range reqEventTexts(t, rs, req.ID) {
		if strings.Contains(text, "implement parallel cap") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing 'implement parallel cap' reason event; events=%v", reqEventTexts(t, rs, req.ID))
	}
}

// AC-1.5：补拉只按状态判定，不读事件日志 —— 零事件票同样被拉起，且任务事件保持为空。
func TestReconcile_NoEventHistoryStillStarts(t *testing.T) {
	tr, ts, _, started, req := newReconcileRunner(t)
	dep := newCompletedDep(t, ts, req.ID, reconcileBase)
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)
	if len(cand.Events) != 0 {
		t.Fatalf("fixture should have zero events, got %d", len(cand.Events))
	}

	tr.reconcileOnceAt(context.Background(), reconcileBase.Add(31*time.Second))

	if !containsID(*started, cand.ID) {
		t.Fatalf("zero-event planned task not started; started=%v", *started)
	}
	// 补拉事件写需求级，不污染任务事件流（否则本断言会因"零事件"前提被破坏）。
	if got, _ := ts.Get(cand.ID); len(got.Events) != 0 {
		t.Fatalf("task events=%d want 0 (reconcile must not append task events)", len(got.Events))
	}
}

// AC-2.2：连续两个周期不会对已在跑的票重复启动。
func TestReconcile_IdempotentAcrossTicks(t *testing.T) {
	tr, ts, _, started, req := newReconcileRunner(t)
	dep := newCompletedDep(t, ts, req.ID, reconcileBase)
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)

	now := reconcileBase.Add(31 * time.Second)
	tr.reconcileOnceAt(context.Background(), now)
	tr.reconcileOnceAt(context.Background(), now.Add(30*time.Second))

	if len(*started) != 1 {
		t.Fatalf("started=%v want exactly 1 across two ticks", *started)
	}
	if got := statusOf(t, ts, cand.ID); got != model.TaskPending && got != model.TaskRunning {
		t.Fatalf("status=%s want pending/running", got)
	}
}

// 补拉只扫 active 且有 pinned plan 的需求：未 pin 的即使依赖齐也不参与。
func TestReconcile_SkipsUnpinnedRequirement(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "no pin", ProjectPath: t.TempDir(), Status: model.RequirementActive,
	})
	if err != nil {
		t.Fatalf("create requirement: %v", err)
	}
	// Create 会把 Status 归为 draft；这里显式置 active，确保"不参与"只因缺 pinned plan。
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.Status = model.RequirementActive
		return true
	}); err != nil {
		t.Fatalf("activate requirement: %v", err)
	}
	started := new([]string)
	tr := &TaskRunner{
		logger: zap.NewNop(), store: ts, bus: NewEventBus(), requirements: rs,
		startPlannedFn: func(_ context.Context, task *model.Task) { *started = append(*started, task.ID) },
	}
	tr.SetReconcileConfig(ReconcileConfig{MinWait: 30 * time.Second})
	dep := newCompletedDep(t, ts, req.ID, reconcileBase)
	cand := newPlannedCandidate(t, ts, req.ID, []string{dep.ID}, model.RoleBackend)

	tr.reconcileOnceAt(context.Background(), reconcileBase.Add(time.Minute))

	if len(*started) != 0 {
		t.Fatalf("unpinned requirement should not reconcile; started=%v", *started)
	}
	if got := statusOf(t, ts, cand.ID); got != model.TaskPlanned {
		t.Fatalf("status=%s want planned", got)
	}
}
