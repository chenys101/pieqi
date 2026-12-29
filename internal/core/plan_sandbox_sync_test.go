package core

import (
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

func materializeSandboxSyncFixture(t *testing.T, sandboxOn bool, nodes []model.NodeRevision) (*RequirementStore, *TaskStore, *model.Requirement, []*model.Task) {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "pe", ProjectPath: gitProjectPath(t), SandboxEnabled: sandboxOn,
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "ok", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: nodes,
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
	return rs, ts, req, out.Tasks
}

func taskByNode(t *testing.T, tasks []*model.Task, node string) *model.Task {
	t.Helper()
	for _, tk := range tasks {
		if tk.NodeID == node {
			return tk
		}
	}
	t.Fatalf("node %s not found", node)
	return nil
}

// TestSyncPlannedSandboxSnapshots_TogglesPlannedOnly 需求开关变更后只重算 planned 票：
// 未启动的票切到沙箱（worktree 布局）；已离开 planned 的票快照不动；关回去同样重算。
func TestSyncPlannedSandboxSnapshots_TogglesPlannedOnly(t *testing.T) {
	rs, ts, req, tasks := materializeSandboxSyncFixture(t, false, []model.NodeRevision{
		{NodeID: "N1", Title: "impl1", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
		{NodeID: "N2", Title: "impl2", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
	})
	n1 := taskByNode(t, tasks, "N1")
	n2 := taskByNode(t, tasks, "N2")
	// N1 已离开 planned（模拟已完成的旧 Attempt），N2 仍未启动。
	if _, err := ts.Update(n1.ID, func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.SandboxEnabled = true
		return true
	}); err != nil {
		t.Fatal(err)
	}

	res, err := rs.SyncPlannedSandboxSnapshots(req.ID, agent.TransportSDKBridge)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 1 || len(res.Skipped) != 0 {
		t.Fatalf("updated=%d skipped=%d want 1/0", len(res.Updated), len(res.Skipped))
	}
	got2, _ := ts.Get(n2.ID)
	if got2.SandboxMode != model.SandboxModeSandbox || got2.SandboxLayout != "worktree" {
		t.Fatalf("planned N2 snapshot=%q/%q want sandbox/worktree", got2.SandboxMode, got2.SandboxLayout)
	}
	got1, _ := ts.Get(n1.ID)
	if got1.SandboxMode != "" || got1.SandboxLayout != "" {
		t.Fatalf("completed N1 must stay untouched, got %q/%q", got1.SandboxMode, got1.SandboxLayout)
	}

	// 幂等：再同步一次无变化。
	res, err = rs.SyncPlannedSandboxSnapshots(req.ID, agent.TransportSDKBridge)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 0 || len(res.Skipped) != 0 {
		t.Fatalf("second sync should be no-op: updated=%d skipped=%d", len(res.Updated), len(res.Skipped))
	}

	// 关回默认值：planned 票回到非沙箱、布局清空。
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.SandboxEnabled = false
		return true
	}); err != nil {
		t.Fatal(err)
	}
	res, err = rs.SyncPlannedSandboxSnapshots(req.ID, agent.TransportSDKBridge)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 1 {
		t.Fatalf("updated=%d want 1", len(res.Updated))
	}
	got2, _ = ts.Get(n2.ID)
	if got2.SandboxMode != "" || got2.SandboxLayout != "" {
		t.Fatalf("planned N2 after toggle off=%q/%q want empty/empty", got2.SandboxMode, got2.SandboxLayout)
	}
}

// TestSyncPlannedSandboxSnapshots_SkipsUnsupportedAgent 能力校验：agent 不支持沙箱传输
// 或尚未指派 agent 时不改快照、记入 Skipped（避免改了也永远过不了启动门禁）；
// 换成支持沙箱的传输（claude + print）后再次同步即可切换。
func TestSyncPlannedSandboxSnapshots_SkipsUnsupportedAgent(t *testing.T) {
	rs, ts, req, tasks := materializeSandboxSyncFixture(t, false, []model.NodeRevision{
		{NodeID: "N1", Title: "acp", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
		{NodeID: "N2", Title: "bridge", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "claude"},
		{NodeID: "N3", Title: "unset", Role: model.RoleBackend, CoversAC: []string{"ac1"}},
	})
	n1 := taskByNode(t, tasks, "N1")
	n2 := taskByNode(t, tasks, "N2")
	n3 := taskByNode(t, tasks, "N3")
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.SandboxEnabled = true
		return true
	}); err != nil {
		t.Fatal(err)
	}

	res, err := rs.SyncPlannedSandboxSnapshots(req.ID, agent.TransportSDKBridge)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 1 || res.Updated[0].ID != n1.ID {
		t.Fatalf("updated=%+v want only N1", res.Updated)
	}
	if len(res.Skipped) != 2 {
		t.Fatalf("skipped=%+v want N2+N3", res.Skipped)
	}
	skips := map[string]string{}
	for _, sk := range res.Skipped {
		skips[sk.NodeID] = sk.Reason
	}
	if skips["N2"] != agent.SandboxUnsupportedTransportCode {
		t.Fatalf("N2 skip reason=%q want %q", skips["N2"], agent.SandboxUnsupportedTransportCode)
	}
	if skips["N3"] != plannedSandboxSkipAgentUnset {
		t.Fatalf("N3 skip reason=%q want %q", skips["N3"], plannedSandboxSkipAgentUnset)
	}
	for _, id := range []string{n2.ID, n3.ID} {
		got, _ := ts.Get(id)
		if got.SandboxMode != "" {
			t.Fatalf("skipped task %s must keep off snapshot, got %q", got.ID, got.SandboxMode)
		}
	}

	// claude 切到 print 传输后支持沙箱：N2 可切换；N3 仍因缺 agent 跳过。
	res, err = rs.SyncPlannedSandboxSnapshots(req.ID, agent.TransportPrint)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 1 || res.Updated[0].ID != n2.ID {
		t.Fatalf("updated=%+v want only N2 with print transport", res.Updated)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].NodeID != "N3" {
		t.Fatalf("skipped=%+v want only N3", res.Skipped)
	}
	got2, _ := ts.Get(n2.ID)
	if got2.SandboxMode != model.SandboxModeSandbox || got2.SandboxLayout != "worktree" {
		t.Fatalf("N2 snapshot=%q/%q want sandbox/worktree", got2.SandboxMode, got2.SandboxLayout)
	}
}

// TestRunnerSyncPlannedSandbox_PublishesUpdates runner 启动前同步：按 runner 当前
// claude 传输重算，并把变更票通过总线广播（前端不用刷新就能看到徽标变化）。
func TestRunnerSyncPlannedSandbox_PublishesUpdates(t *testing.T) {
	rs, ts, req, tasks := materializeSandboxSyncFixture(t, false, []model.NodeRevision{
		{NodeID: "N1", Title: "acp", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
	})
	n1 := taskByNode(t, tasks, "N1")
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.SandboxEnabled = true
		return true
	}); err != nil {
		t.Fatal(err)
	}
	bus := NewEventBus()
	sub := bus.Subscribe(16)
	tr := NewTaskRunner(zap.NewNop(), ts, nil, bus, nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	tr.SetRequirementStore(rs)

	tr.syncPlannedSandbox(req.ID)

	got, _ := ts.Get(n1.ID)
	if got.SandboxMode != model.SandboxModeSandbox || got.SandboxLayout != "worktree" {
		t.Fatalf("N1 snapshot=%q/%q want sandbox/worktree", got.SandboxMode, got.SandboxLayout)
	}
	select {
	case ev := <-sub.Chan():
		if ev.Type != "task_updated" || ev.TaskID != n1.ID || ev.Task == nil || ev.Task.SandboxMode != model.SandboxModeSandbox {
			t.Fatalf("unexpected event: %+v", ev)
		}
	default:
		t.Fatal("expected task_updated event for synced planned task")
	}
}
