package core

import (
	"testing"

	"pieqi/internal/model"
)

func TestAttemptNormalizeHelper(t *testing.T) {
	cases := map[int]int{-3: 1, 0: 1, 1: 1, 2: 2, 7: 7}
	for in, want := range cases {
		if got := model.NormalizeAttempt(in); got != want {
			t.Errorf("NormalizeAttempt(%d)=%d, want %d", in, got, want)
		}
	}
	var nilTask *model.Task
	if nilTask.EffectiveAttempt() != 1 || nilTask.EffectiveLogicalTaskID() != "" {
		t.Fatal("nil task helpers mismatch")
	}
	tk := &model.Task{ID: "task-1", LogicalTaskID: "lt-1", Attempt: 0}
	if tk.EffectiveAttempt() != 1 {
		t.Fatalf("EffectiveAttempt=%d, want 1", tk.EffectiveAttempt())
	}
	if tk.EffectiveLogicalTaskID() != "lt-1" {
		t.Fatalf("EffectiveLogicalTaskID=%q", tk.EffectiveLogicalTaskID())
	}
	lt, attempt := tk.NextAttempt()
	if lt != "lt-1" || attempt != 2 {
		t.Fatalf("NextAttempt=(%q,%d), want (lt-1,2)", lt, attempt)
	}
	// 旧任务缺 LogicalTaskID：Effective/Next 回退 TaskID。
	old := &model.Task{ID: "old-task", Attempt: 2}
	if old.EffectiveLogicalTaskID() != "old-task" {
		t.Fatalf("old EffectiveLogicalTaskID=%q", old.EffectiveLogicalTaskID())
	}
	if lt, attempt := old.NextAttempt(); lt != "old-task" || attempt != 3 {
		t.Fatalf("old NextAttempt=(%q,%d), want (old-task,3)", lt, attempt)
	}
}

func TestLogicalTaskID_ShortPathEqualsTaskID(t *testing.T) {
	ts := newTestTaskStoreDir(t, t.TempDir())
	task, err := ts.Create(&model.Task{ProjectID: "p", Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if task.ID == "" {
		t.Fatal("task ID empty")
	}
	if task.LogicalTaskID != task.ID {
		t.Fatalf("LogicalTaskID=%q, want TaskID=%q", task.LogicalTaskID, task.ID)
	}
	if task.EffectiveAttempt() != 1 {
		t.Fatalf("EffectiveAttempt=%d, want 1", task.EffectiveAttempt())
	}
}

func TestLogicalTaskID_LoadBackfillsOldTask(t *testing.T) {
	dir := t.TempDir()
	ts, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟旧版本落库：payload 里没有 logical_task_id（omitempty 省略）。
	old := &model.Task{ID: "old-task", ProjectID: "p", Prompt: "legacy", Status: model.TaskPending}
	if err := ts.Backend().UpsertTask(old); err != nil {
		t.Fatal(err)
	}
	if err := ts.Close(); err != nil {
		t.Fatal(err)
	}

	ts2, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := ts2.Get("old-task")
	if !ok || got == nil {
		t.Fatal("old task not loaded")
	}
	if got.LogicalTaskID != "old-task" {
		t.Fatalf("backfilled LogicalTaskID=%q, want old-task", got.LogicalTaskID)
	}
	if err := ts2.Close(); err != nil {
		t.Fatal(err)
	}

	// 回填已持久化：再次打开仍是同一值（幂等）。
	ts3, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ts3.Close()
	got3, ok := ts3.Get("old-task")
	if !ok || got3.LogicalTaskID != "old-task" {
		t.Fatalf("persisted backfill missing: %+v", got3)
	}
}

func TestLogicalTaskID_MaterializeUniqueAndReplace(t *testing.T) {
	ts := newTestTaskStoreDir(t, t.TempDir())
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "pe", ProjectPath: gitProjectPath(t),
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "ok", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{
			{NodeID: "N1", Title: "impl", Role: model.RoleBackend, CoversAC: []string{"ac1"}},
			{NodeID: "N2", Title: "test", Role: model.RoleTest, CoversAC: []string{"ac1"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, "t"); err != nil {
		t.Fatal(err)
	}
	out, err := rs.MaterializePinnedPlan(req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Tasks) != 2 {
		t.Fatalf("tasks=%d, want 2", len(out.Tasks))
	}
	first := map[string]bool{}
	for _, tk := range out.Tasks {
		if tk.LogicalTaskID == "" {
			t.Fatalf("task %s missing LogicalTaskID", tk.ID)
		}
		if tk.Attempt != 1 || tk.EffectiveAttempt() != 1 {
			t.Fatalf("task %s attempt=%d, want 1", tk.ID, tk.Attempt)
		}
		if first[tk.LogicalTaskID] {
			t.Fatalf("duplicate LogicalTaskID %q within materialize", tk.LogicalTaskID)
		}
		if tk.LogicalTaskID == tk.NodeID {
			t.Fatalf("LogicalTaskID must not reuse NodeID %q", tk.NodeID)
		}
		first[tk.LogicalTaskID] = true
	}

	// plan 替换（重建）生成新的 LogicalTaskID（不复用旧值）。
	out2, err := rs.MaterializePinnedPlan(req.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(out2.Tasks) != 2 {
		t.Fatalf("replacement tasks=%d, want 2", len(out2.Tasks))
	}
	for _, tk := range out2.Tasks {
		if tk.LogicalTaskID == "" {
			t.Fatalf("replacement task %s missing LogicalTaskID", tk.ID)
		}
		if first[tk.LogicalTaskID] {
			t.Fatalf("replacement reused old LogicalTaskID %q", tk.LogicalTaskID)
		}
		if tk.Attempt != 1 {
			t.Fatalf("replacement attempt=%d, want 1", tk.Attempt)
		}
	}

	// NodeID 不作全局键：另一需求的同名节点生成不同 LogicalTaskID。
	req2, err := rs.Create(&model.Requirement{
		Title: "pe2", ProjectPath: req.ProjectPath,
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "ok", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req2.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{
			{NodeID: "N1", Title: "impl", Role: model.RoleBackend, CoversAC: []string{"ac1"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req2.ID, "t"); err != nil {
		t.Fatal(err)
	}
	out3, err := rs.MaterializePinnedPlan(req2.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(out3.Tasks) != 1 {
		t.Fatalf("req2 tasks=%d", len(out3.Tasks))
	}
	if first[out3.Tasks[0].LogicalTaskID] {
		t.Fatalf("same NodeID across requirements must not share LogicalTaskID: %q", out3.Tasks[0].LogicalTaskID)
	}
}
