package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestPublishPlan_ImmutableAndPin(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{{NodeID: "n1", Title: "impl", Role: model.RoleBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := rs.PublishPlan(req.ID, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if !rev.Immutable || rev.Revision != 1 {
		t.Fatalf("rev=%+v", rev)
	}
	_, err = rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{{NodeID: "n1", Title: "changed", Role: model.RoleBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := rs.PinnedRevision(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Nodes[0].Title != "impl" {
		t.Fatalf("revision mutated: %q", pinned.Nodes[0].Title)
	}
}

func TestPublishPlan_BlockedByOpenQuestion(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Nodes: []model.NodeRevision{{NodeID: "n1", Title: "x", Role: model.RoleBackend}},
		Assertions: []model.PlanAssertion{{
			Kind: model.AssertOpenQuestion, Text: "?", BlocksPublish: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, ""); err == nil {
		t.Fatal("expected block")
	}
}

func TestMaterializePinnedPlan_SetsNodeID(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "pe", ProjectPath: gitProjectPath(t),
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "ok", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{
			{NodeID: "design", Title: "design", Role: model.RoleDesign, CoversAC: []string{"ac1"}},
			{NodeID: "impl", Title: "impl", Role: model.RoleBackend, DependsOnNodes: []string{"design"}, CoversAC: []string{"ac1"}},
		},
	})
	if err != nil {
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
		t.Fatalf("tasks=%d", len(out.Tasks))
	}
	byNode := map[string]*model.Task{}
	for _, tk := range out.Tasks {
		byNode[tk.NodeID] = tk
	}
	if byNode["impl"] == nil || len(byNode["impl"].DependsOn) != 1 || byNode["impl"].DependsOn[0] != byNode["design"].ID {
		t.Fatalf("deps broken: %+v", byNode)
	}
}

// TestMaterializePinnedPlan_SandboxLayoutSnapshot 复核：需求物化与短路径创建 / Attempt+1
// 同一时点固化 sandbox_layout。需求任务强制 worktree ⇒ 开启沙箱时快照为 "worktree"；
// 关闭（含旧数据缺省）时模式非沙箱 ⇒ 快照留空（omitempty，不下发）。
func TestMaterializePinnedPlan_SandboxLayoutSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sandboxOn  bool
		wantMode   model.SandboxMode
		wantLayout string
	}{
		{name: "sandbox on forces worktree", sandboxOn: true, wantMode: model.SandboxModeSandbox, wantLayout: "worktree"},
		{name: "sandbox off leaves layout empty", sandboxOn: false, wantMode: "", wantLayout: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestTaskStore(t)
			rs := NewRequirementStore(ts.Backend())
			rs.SetTaskStore(ts)
			req, err := rs.Create(&model.Requirement{
				Title: "pe", ProjectPath: gitProjectPath(t), SandboxEnabled: tc.sandboxOn,
				Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "ok", Verifiable: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
				Stage: model.PlanStageEngineering,
				Nodes: []model.NodeRevision{{NodeID: "impl", Title: "impl", Role: model.RoleBackend, CoversAC: []string{"ac1"}}},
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
			if len(out.Tasks) != 1 {
				t.Fatalf("tasks=%d", len(out.Tasks))
			}
			got := out.Tasks[0]
			if got.SandboxMode != tc.wantMode {
				t.Fatalf("SandboxMode=%q want %q", got.SandboxMode, tc.wantMode)
			}
			if got.SandboxLayout != tc.wantLayout {
				t.Fatalf("SandboxLayout=%q want %q", got.SandboxLayout, tc.wantLayout)
			}
		})
	}
}

func TestMaterialize_RequiresPin(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.MaterializePinnedPlan(req.ID, false); err == nil {
		t.Fatal("expected error")
	}
}

// TestMaterialize_IgnoresPlanSessionTask 主会话 [plan] 不是票。
//
// 回归 2026-11-29：四章在一条 [plan] 会话里跑完后，该会话是同需求下的 completed Task，
// WorkTaskIDs 把它当成「已推进的工作」⇒ 首次物化 409 要 force；而 force 会把主会话
// 标成 cancelled，StartPlanSession 跳过 cancelled ⇒ 下次「开始规划」不复用、历史断档。
func TestMaterialize_IgnoresPlanSessionTask(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "pe", ProjectPath: gitProjectPath(t),
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "ok", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	planTask, err := ts.Create(&model.Task{
		Title:         planSessionTitlePrefix + " pe",
		ProjectPath:   req.ProjectPath,
		WorktreePath:  req.ProjectPath,
		RequirementID: req.ID,
		Status:        model.TaskCompleted,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rs.HasProgressedWork(req.ID) {
		// 主会话不算推进：这里就该是 false，否则下面的物化必然要 force
		t.Fatal("plan session task must not count as progressed work")
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageSplit,
		Nodes: []model.NodeRevision{
			{NodeID: "N1", Title: "impl", Role: model.RoleBackend, CoversAC: []string{"ac1"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, "t"); err != nil {
		t.Fatal(err)
	}
	out, err := rs.MaterializePinnedPlan(req.ID, false)
	if err != nil {
		t.Fatalf("materialize without force should pass: %v", err)
	}
	if len(out.Tasks) != 1 {
		t.Fatalf("tasks=%d want 1", len(out.Tasks))
	}
	// 主会话不能被当成旧票废弃
	got, ok := ts.Get(planTask.ID)
	if !ok {
		t.Fatal("plan session task disappeared")
	}
	if got.Status != model.TaskCompleted || strings.Contains(got.Error, "abandoned") {
		t.Fatalf("plan session must survive materialize: status=%s err=%q", got.Status, got.Error)
	}
}
