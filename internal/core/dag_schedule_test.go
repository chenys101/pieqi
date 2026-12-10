package core

import (
	"context"
	"errors"
	"sync"
	"testing"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

func TestDepsSatisfied_Empty(t *testing.T) {
	s := newTestTaskStore(t)
	tk, _ := s.Create(&model.Task{Prompt: "solo"})
	if !DepsSatisfied(s, tk) {
		t.Fatal("no deps should be satisfied")
	}
}

func TestActivatePlanned_BlockedUntilDepsComplete(t *testing.T) {
	s := newTestTaskStore(t)
	a, _ := s.Create(&model.Task{Prompt: "a", Status: model.TaskPlanned, RequirementID: "r1"})
	b, _ := s.Create(&model.Task{
		Prompt: "b", Status: model.TaskPlanned, RequirementID: "r1",
		DependsOn: []string{a.ID},
	})

	if _, err := s.ActivatePlanned(b.ID); !errors.Is(err, ErrDepsUnsatisfied) {
		t.Fatalf("expected ErrDepsUnsatisfied, got %v", err)
	}
	_, _ = s.Update(a.ID, func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	})
	got, err := s.ActivatePlanned(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.TaskPending {
		t.Fatalf("status=%s want pending", got.Status)
	}
}

func TestActivatePlanned_TaskNotFound(t *testing.T) {
	s := newTestTaskStore(t)
	if _, err := s.ActivatePlanned("missing"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}
}

// AC-2.1：并发激活同一张 planned 票只能有一个赢家。
//
// 旧实现 Get→判断→Update 分两次取锁，两个调用方可以都看到 planned 并各自
// 返回成功，把同一张票启动两次。CAS 之后输的一方必须拿到 ErrNotPlanned。
func TestActivatePlanned_ConcurrentOnlyOneWins(t *testing.T) {
	s := newTestTaskStore(t)
	tk, err := s.Create(&model.Task{
		Prompt: "race", Status: model.TaskPlanned, RequirementID: "r1",
	})
	if err != nil {
		t.Fatal(err)
	}

	const racers = 2
	var (
		mu                         sync.Mutex
		started, success, rejected int
		unexpected                 []error
	)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // 对齐起跑，尽量让两个调用都先看到 planned
			got, err := s.ActivatePlanned(tk.ID)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && got != nil && got.Status == model.TaskPending:
				success++
				started++
			case errors.Is(err, ErrNotPlanned):
				rejected++
			default:
				unexpected = append(unexpected, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(unexpected) > 0 {
		t.Fatalf("unexpected errors: %v", unexpected)
	}
	if started != 1 || success != 1 || rejected != 1 {
		t.Fatalf("started=%d success=%d rejected=%d, want 1/1/1", started, success, rejected)
	}
	if got := statusOf(t, s, tk.ID); got != model.TaskPending {
		t.Fatalf("final status=%s want pending", got)
	}
}

func TestReadyPlannedTasks(t *testing.T) {
	s := newTestTaskStore(t)
	a, _ := s.Create(&model.Task{Prompt: "a", Status: model.TaskPlanned, RequirementID: "r1"})
	_, _ = s.Create(&model.Task{
		Prompt: "b", Status: model.TaskPlanned, RequirementID: "r1",
		DependsOn: []string{a.ID},
	})
	ready := ReadyPlannedTasks(s, "r1")
	if len(ready) != 1 || ready[0].ID != a.ID {
		t.Fatalf("ready=%v want only a", ready)
	}
}

// newNodeOrderTestRunner 造一份带 pinned plan 的调度器；startPlannedFn 拦掉真实 agent。
func newNodeOrderTestRunner(t *testing.T, nodes ...string) (*TaskRunner, *TaskStore, *model.Requirement, *[]string) {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "node order", ProjectPath: t.TempDir(), Status: model.RequirementActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	planNodes := make([]model.NodeRevision, 0, len(nodes))
	for _, n := range nodes {
		planNodes = append(planNodes, model.NodeRevision{NodeID: n})
	}
	_, err = rs.Update(req.ID, func(r *model.Requirement) bool {
		r.PlanRevisions = []model.PlanRevision{{ID: "rev1", Nodes: planNodes}}
		r.ExecutionPin = &model.ExecutionPin{PlanRevisionID: "rev1"}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	started := new([]string)
	return &TaskRunner{
		logger:       zap.NewNop(),
		store:        ts,
		bus:          NewEventBus(),
		requirements: rs,
		startPlannedFn: func(_ context.Context, task *model.Task) {
			*started = append(*started, task.ID)
		},
	}, ts, req, started
}

func newPlannedForNode(t *testing.T, ts *TaskStore, reqID, nodeID string, role model.TaskRole) *model.Task {
	t.Helper()
	tk, err := ts.Create(&model.Task{
		Status: model.TaskPlanned, RequirementID: reqID, NodeID: nodeID,
		Role: role, Agent: "cursor", Prompt: nodeID, Title: nodeID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func completePlanned(t *testing.T, ts *TaskStore, id string) *model.Task {
	t.Helper()
	if _, err := ts.Update(id, func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	tk, ok := ts.Get(id)
	if !ok {
		t.Fatalf("task %s missing", id)
	}
	return tk
}

func statusOf(t *testing.T, ts *TaskStore, id string) model.TaskStatus {
	t.Helper()
	tk, ok := ts.Get(id)
	if !ok {
		t.Fatalf("task %s missing", id)
	}
	return tk.Status
}

// 从 tasks.md 导入的串行计划：N2/N3 票级 DependsOn 为空，N1 完成后必须靠节点顺序拉起 N2。
func TestScheduleReadyDependents_NodeOrderFallback(t *testing.T) {
	tr, ts, req, started := newNodeOrderTestRunner(t, "N1", "N2", "N3", "N4")
	n1 := newPlannedForNode(t, ts, req.ID, "N1", model.RoleBackend)
	n2 := newPlannedForNode(t, ts, req.ID, "N2", model.RoleBackend)
	n3 := newPlannedForNode(t, ts, req.ID, "N3", model.RoleBackend)
	n4 := newPlannedForNode(t, ts, req.ID, "N4", model.RoleTest)

	tr.scheduleReadyDependents(completePlanned(t, ts, n1.ID))

	if got := statusOf(t, ts, n2.ID); got != model.TaskPending {
		t.Fatalf("N2 status=%s want pending", got)
	}
	// 只推进紧邻一层；N3/N4 不能因为 N1 完成就抢跑。
	if got := statusOf(t, ts, n3.ID); got != model.TaskPlanned {
		t.Fatalf("N3 status=%s want planned", got)
	}
	if got := statusOf(t, ts, n4.ID); got != model.TaskPlanned {
		t.Fatalf("N4 status=%s want planned", got)
	}
	if len(*started) != 1 || (*started)[0] != n2.ID {
		t.Fatalf("started=%v want only N2", *started)
	}
}

// 显式 DependsOn 仍按 DAG 语义唤醒；没有 pinned plan 时不能瞎猜节点顺序。
func TestScheduleReadyDependents_ExplicitDependencyStillWorks(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{Title: "dag", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	a := newPlannedForNode(t, ts, req.ID, "", model.RoleBackend)
	b, err := ts.Create(&model.Task{
		Status: model.TaskPlanned, RequirementID: req.ID, Role: model.RoleBackend,
		Agent: "cursor", Prompt: "b", DependsOn: []string{a.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	started := new([]string)
	tr := &TaskRunner{
		logger: zap.NewNop(), store: ts, bus: NewEventBus(), requirements: rs,
		startPlannedFn: func(_ context.Context, task *model.Task) { *started = append(*started, task.ID) },
	}

	tr.scheduleReadyDependents(completePlanned(t, ts, a.ID))

	if got := statusOf(t, ts, b.ID); got != model.TaskPending {
		t.Fatalf("explicit dependent status=%s want pending", got)
	}
}

// 一个节点拆成多 task 时先把同节点剩余票跑完，再轮到下一节点。
func TestScheduleReadyDependents_SameNodeBeforeNext(t *testing.T) {
	tr, ts, req, _ := newNodeOrderTestRunner(t, "N1", "N2")
	a1 := newPlannedForNode(t, ts, req.ID, "N1", model.RoleBackend)
	a2 := newPlannedForNode(t, ts, req.ID, "N1", model.RoleBackend)
	b := newPlannedForNode(t, ts, req.ID, "N2", model.RoleBackend)

	tr.scheduleReadyDependents(completePlanned(t, ts, a1.ID))

	if got := statusOf(t, ts, a2.ID); got != model.TaskPending {
		t.Fatalf("same-node sibling status=%s want pending", got)
	}
	if got := statusOf(t, ts, b.ID); got != model.TaskPlanned {
		t.Fatalf("next node status=%s want planned (parallel cap)", got)
	}
}

// confirm 全量启动的行为不能因提取门禁 helper 而改变。
func TestStartReadyInRequirement_StillHonorsParallelCap(t *testing.T) {
	tr, ts, req, started := newNodeOrderTestRunner(t, "N1", "N2")
	n1 := newPlannedForNode(t, ts, req.ID, "N1", model.RoleBackend)
	n2 := newPlannedForNode(t, ts, req.ID, "N2", model.RoleBackend)

	tr.StartReadyInRequirement(req.ID)

	if got := statusOf(t, ts, n1.ID); got != model.TaskPending {
		t.Fatalf("N1 status=%s want pending", got)
	}
	if got := statusOf(t, ts, n2.ID); got != model.TaskPlanned {
		t.Fatalf("N2 status=%s want planned", got)
	}
	if len(*started) != 1 || (*started)[0] != n1.ID {
		t.Fatalf("started=%v want only N1", *started)
	}
}

// 回归：test 票失败 → OnTaskFailed 建 fix 票（planned、无依赖/节点）→ failTask 必须
// 主动拉起它。此前 failTask 只调 OnTaskFailed 就结束，而 scheduleReadyDependents
// 只在「完成」时跑且不认无依赖的 fix 票，导致 fix 永久 planned（页面看着「没自动启动」）。
func TestFailTask_AutoStartsFixTicket(t *testing.T) {
	tr, ts, _, _ := newTestTaskRunner(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	tr.requirements = rs

	req, err := rs.Create(&model.Requirement{
		Title: "fix autostart", ProjectPath: gitProjectPath(t), Status: model.RequirementActive,
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "works", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 一张正在跑的 test 票，带 agent（失败回流的 fix 会继承它）。
	testTask, err := ts.Create(&model.Task{
		Status: model.TaskRunning, RequirementID: req.ID, Role: model.RoleTest,
		Agent: "cursor", Prompt: "test", Title: "test", CoversAC: []string{"ac1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	started := new([]string)
	tr.startPlannedFn = func(_ context.Context, task *model.Task) {
		*started = append(*started, task.ID)
	}

	tr.failTask(testTask.ID, "test report: FAIL")

	r, _ := rs.Get(req.ID)
	if len(r.Issues) != 1 || r.Issues[0].FixTaskID == "" {
		t.Fatalf("blocker issue with fix task not created: %+v", r.Issues)
	}
	fixID := r.Issues[0].FixTaskID
	found := false
	for _, id := range *started {
		if id == fixID {
			found = true
		}
	}
	if !found {
		t.Fatalf("fix ticket %s was not auto-started; started=%v", fixID, *started)
	}
}
