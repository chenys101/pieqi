package core

import (
	"context"
	"strings"
	"testing"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// ---- NodeDone ----

func TestNodeDone(t *testing.T) {
	pass := &model.ArtifactCheck{Kind: string(DocVerdictPass)}
	fail := &model.ArtifactCheck{Kind: string(DocVerdictFail), Violations: []string{"x"}}
	fault := &model.ArtifactCheck{Kind: string(DocVerdictFault), Fault: "timeout"}

	cases := []struct {
		name string
		task *model.Task
		want bool
	}{
		{"nil", nil, false},
		{"completed_no_artifact", &model.Task{Status: model.TaskCompleted}, true},
		{"completed_pass", &model.Task{Status: model.TaskCompleted, ArtifactCheck: pass}, true},
		{"completed_fault", &model.Task{Status: model.TaskCompleted, ArtifactCheck: fault}, true},
		{"completed_fail", &model.Task{Status: model.TaskCompleted, ArtifactCheck: fail}, false},
		{"running_pass", &model.Task{Status: model.TaskRunning, ArtifactCheck: pass}, false},
		{"planned_pass", &model.Task{Status: model.TaskPlanned, ArtifactCheck: pass}, false},
		{"waiting_pass", &model.Task{Status: model.TaskWaitingInput, ArtifactCheck: pass}, false},
		{"failed_no_artifact", &model.Task{Status: model.TaskFailed}, false},
		{"unknown_kind", &model.Task{Status: model.TaskCompleted, ArtifactCheck: &model.ArtifactCheck{Kind: ""}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NodeDone(tc.task); got != tc.want {
				t.Fatalf("NodeDone=%v want %v", got, tc.want)
			}
		})
	}
}

// ---- NodeArtifacts ----

func TestNodeArtifacts(t *testing.T) {
	rev := &model.PlanRevision{Nodes: []model.NodeRevision{
		{NodeID: "N1", Tickets: []model.PlanTicket{
			{ID: "TK-1", Scope: "`docs/changes/x/design.md`"},
			{ID: "TK-2", Scope: "docs/changes/x/tasks.md；docs/changes/x/design.md"},
		}},
		{NodeID: "N2", Tickets: []model.PlanTicket{{ID: "TK-3", Scope: "internal/core/foo.go"}}},
		{NodeID: "N3", Tickets: []model.PlanTicket{{ID: "TK-4", Scope: "docs/changes/x/"}}},
		{NodeID: "N4"},
	}}

	t.Run("nil_rev", func(t *testing.T) {
		if d, p, f := NodeArtifacts(nil, "N1"); d || p != nil || f != "" {
			t.Fatalf("nil rev → declared=false, got d=%v p=%v f=%q", d, p, f)
		}
	})
	t.Run("empty_node", func(t *testing.T) {
		if d, _, _ := NodeArtifacts(rev, ""); d {
			t.Fatal("empty nodeID must not declare")
		}
	})
	t.Run("unknown_node", func(t *testing.T) {
		if d, _, _ := NodeArtifacts(rev, "N9"); d {
			t.Fatal("unknown node must not declare")
		}
	})
	t.Run("no_tickets", func(t *testing.T) {
		if d, _, _ := NodeArtifacts(rev, "N4"); d {
			t.Fatal("node without tickets must not declare")
		}
	})
	t.Run("code_scope", func(t *testing.T) {
		if d, _, _ := NodeArtifacts(rev, "N2"); d {
			t.Fatal("code-only node must not declare")
		}
	})
	t.Run("doc_paths_deduped", func(t *testing.T) {
		d, paths, fault := NodeArtifacts(rev, "N1")
		if !d || fault != "" {
			t.Fatalf("declared=%v fault=%q", d, fault)
		}
		if len(paths) != 2 {
			t.Fatalf("paths=%v want 2 deduped", paths)
		}
		for _, p := range paths {
			if !strings.HasSuffix(p, ".md") || strings.Contains(p, "\\") {
				t.Fatalf("bad path %q", p)
			}
		}
	})
	t.Run("declared_but_no_path", func(t *testing.T) {
		d, paths, fault := NodeArtifacts(rev, "N3")
		if !d || len(paths) != 0 || fault != artifactFaultUnresolvedPath {
			t.Fatalf("declared=%v paths=%v fault=%q want unresolved_path", d, paths, fault)
		}
	})
	t.Run("windows_backslash", func(t *testing.T) {
		r := &model.PlanRevision{Nodes: []model.NodeRevision{
			{NodeID: "N1", Tickets: []model.PlanTicket{{Scope: `docs\changes\x\design.md`}}},
		}}
		d, paths, fault := NodeArtifacts(r, "N1")
		if !d || fault != "" || len(paths) != 1 || paths[0] != "docs/changes/x/design.md" {
			t.Fatalf("declared=%v paths=%v fault=%q", d, paths, fault)
		}
	})
}

// ---- 节点完成 + 条件调度 ----

// artifactRunner 造一份带 pinned plan 的调度器；startPlannedFn 拦掉真实 agent，
// docValidatorFactory 注入 fake exec。
type artifactRunner struct {
	tr      *TaskRunner
	ts      *TaskStore
	req     *model.Requirement
	started *[]string
}

func newArtifactRunner(t *testing.T, nodes []model.NodeRevision, f *fakeDocValidatorRun) *artifactRunner {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "node completion", ProjectPath: t.TempDir(), Status: model.RequirementActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.PlanRevisions = []model.PlanRevision{{ID: "rev1", Nodes: nodes}}
		r.ExecutionPin = &model.ExecutionPin{PlanRevisionID: "rev1"}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	started := new([]string)
	factory := func(string) docValidator { return docValidator{run: f.run} }
	tr := &TaskRunner{
		logger:              zap.NewNop(),
		store:               ts,
		bus:                 NewEventBus(),
		requirements:        rs,
		docValidatorFactory: factory,
		startPlannedFn: func(_ context.Context, task *model.Task) {
			*started = append(*started, task.ID)
		},
	}
	return &artifactRunner{tr: tr, ts: ts, req: req, started: started}
}

func (a *artifactRunner) completedNode(t *testing.T, nodeID string) *model.Task {
	t.Helper()
	tk, err := a.ts.Create(&model.Task{
		Status: model.TaskCompleted, RequirementID: a.req.ID, NodeID: nodeID,
		Model: "", Agent: "cursor", Prompt: nodeID, Title: nodeID,
		ProjectPath: a.req.ProjectPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (a *artifactRunner) plannedNode(t *testing.T, nodeID string) *model.Task {
	t.Helper()
	tk, err := a.ts.Create(&model.Task{
		Status: model.TaskPlanned, RequirementID: a.req.ID, NodeID: nodeID,
		Agent: "cursor", Prompt: nodeID, Title: nodeID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func docNode(id, scope string) model.NodeRevision {
	return model.NodeRevision{NodeID: id, Tickets: []model.PlanTicket{{ID: "TK-" + id, Scope: scope}}}
}

func plainNode(id string) model.NodeRevision { return model.NodeRevision{NodeID: id} }

func statusOfID(t *testing.T, ts *TaskStore, id string) model.TaskStatus {
	t.Helper()
	tk, ok := ts.Get(id)
	if !ok {
		t.Fatalf("task %s missing", id)
	}
	return tk.Status
}

func hasWarnEvent(tk *model.Task) bool {
	for _, ev := range tk.Events {
		if strings.Contains(ev.Text, "warn") {
			return true
		}
	}
	return false
}

// AC-3.1：completed + 产物通过 → 节点完成、下游被推进。
func TestNodeCompletion_CompletedAndValidPasses(t *testing.T) {
	a := newArtifactRunner(t, []model.NodeRevision{
		docNode("N1", "docs/changes/x/design.md"),
		plainNode("N2"),
	}, &fakeDocValidatorRun{out: []byte(`{"ok":true}`), code: 0})

	n1 := a.completedNode(t, "N1")
	n2 := a.plannedNode(t, "N2")

	updated := a.tr.evaluateNodeArtifact(n1)
	if updated.ArtifactCheck == nil || updated.ArtifactCheck.Kind != string(DocVerdictPass) {
		t.Fatalf("artifact=%+v want pass", updated.ArtifactCheck)
	}
	if !NodeDone(updated) {
		t.Fatal("node should be done after passing check")
	}

	a.tr.scheduleReadyDependents(updated)

	if got := statusOfID(t, a.ts, n2.ID); got != model.TaskPending {
		t.Fatalf("downstream status=%s want pending", got)
	}
	if len(*a.started) != 1 || (*a.started)[0] != n2.ID {
		t.Fatalf("started=%v want only N2", *a.started)
	}
}

// AC-3.2：completed 但产物不通过 → 节点不算完成、下游不推进、留下逐条违规。
func TestNodeCompletion_InvalidArtifactBlocksNode(t *testing.T) {
	a := newArtifactRunner(t, []model.NodeRevision{
		docNode("N1", "docs/changes/x/design.md"),
		plainNode("N2"),
	}, &fakeDocValidatorRun{
		out:  []byte(`{"ok":false,"violations":["缺少验收章节","缺上下文"]}`),
		code: 1,
	})

	n1 := a.completedNode(t, "N1")
	n2 := a.plannedNode(t, "N2")

	updated := a.tr.evaluateNodeArtifact(n1)
	if updated.Status != model.TaskCompleted {
		t.Fatalf("artifact fail must NOT change status, got %s", updated.Status)
	}
	if updated.ArtifactCheck == nil || updated.ArtifactCheck.Kind != string(DocVerdictFail) {
		t.Fatalf("artifact=%+v want fail", updated.ArtifactCheck)
	}
	if len(updated.ArtifactCheck.Violations) < 1 {
		t.Fatal("fail must carry at least one violation")
	}
	if NodeDone(updated) {
		t.Fatal("node must not be done when artifact fails")
	}

	a.tr.scheduleReadyDependents(updated)

	if got := statusOfID(t, a.ts, n2.ID); got != model.TaskPlanned {
		t.Fatalf("downstream status=%s want planned", got)
	}
	if len(*a.started) != 0 {
		t.Fatalf("started=%v want empty", *a.started)
	}
}

// AC-3.3：未到终态（running / planned）时，即使产物当前能通过也不算完成。
func TestNodeCompletion_NonTerminalNeverDone(t *testing.T) {
	pass := &model.ArtifactCheck{Kind: string(DocVerdictPass)}
	for _, st := range []model.TaskStatus{model.TaskRunning, model.TaskPlanned, model.TaskPending, model.TaskWaitingInput} {
		if NodeDone(&model.Task{Status: st, ArtifactCheck: pass}) {
			t.Fatalf("status=%s must never be done", st)
		}
	}
}

// AC-4.4：无产物声明（代码类节点）→ 不调用校验器、按任务终态正常完成、下游推进。
func TestNodeCompletion_NoArtifactStaysComplete(t *testing.T) {
	a := newArtifactRunner(t, []model.NodeRevision{
		docNode("N1", "internal/core/node_completion.go"),
		plainNode("N2"),
	}, &fakeDocValidatorRun{out: []byte(`{"ok":true}`), code: 0})

	n1 := a.completedNode(t, "N1")
	n2 := a.plannedNode(t, "N2")

	updated := a.tr.evaluateNodeArtifact(n1)
	if updated.ArtifactCheck != nil {
		t.Fatalf("code node must not get ArtifactCheck, got %+v", updated.ArtifactCheck)
	}
	if !NodeDone(updated) {
		t.Fatal("no-artifact node must stay complete")
	}

	a.tr.scheduleReadyDependents(updated)
	if got := statusOfID(t, a.ts, n2.ID); got != model.TaskPending {
		t.Fatalf("downstream status=%s want pending", got)
	}
}

// AC-4.1 / AC-4.3：校验器故障 → 节点仍完成 + 留 warn；不通过 → 不完成。
func TestNodeCompletion_FaultStillDoneWithWarn(t *testing.T) {
	a := newArtifactRunner(t, []model.NodeRevision{
		docNode("N1", "docs/changes/x/design.md"),
	}, &fakeDocValidatorRun{out: []byte(`{"error":"usage"}`), code: 2})

	n1 := a.completedNode(t, "N1")
	updated := a.tr.evaluateNodeArtifact(n1)

	if updated.ArtifactCheck == nil || updated.ArtifactCheck.Kind != string(DocVerdictFault) {
		t.Fatalf("artifact=%+v want fault", updated.ArtifactCheck)
	}
	if updated.ArtifactCheck.Fault != DocFaultUsage {
		t.Fatalf("fault=%q want usage", updated.ArtifactCheck.Fault)
	}
	if !NodeDone(updated) {
		t.Fatal("fault must fail-open: node done")
	}
	got, _ := a.ts.Get(n1.ID)
	if !hasWarnEvent(got) {
		t.Fatalf("fault must leave a warn event, events=%+v", got.Events)
	}
}

// 声明了文档产物却抽不到路径 → fault/unresolved_path（fail-open + warn），不阻断完成。
func TestNodeCompletion_UnresolvedPathIsFault(t *testing.T) {
	a := newArtifactRunner(t, []model.NodeRevision{
		docNode("N1", "docs/changes/x/"),
	}, &fakeDocValidatorRun{out: []byte(`{"ok":true}`), code: 0})

	n1 := a.completedNode(t, "N1")
	updated := a.tr.evaluateNodeArtifact(n1)

	if updated.ArtifactCheck == nil || updated.ArtifactCheck.Kind != string(DocVerdictFault) {
		t.Fatalf("artifact=%+v want fault", updated.ArtifactCheck)
	}
	if updated.ArtifactCheck.Fault != artifactFaultUnresolvedPath {
		t.Fatalf("fault=%q want unresolved_path", updated.ArtifactCheck.Fault)
	}
	if !NodeDone(updated) {
		t.Fatal("unresolved_path must fail-open: node done")
	}
}

// DepsSatisfied 追加 NodeDone：completed 但产物失败的前置不算满足。
func TestDepsSatisfied_ArtifactFailBlocks(t *testing.T) {
	s := newTestTaskStore(t)
	dep, _ := s.Create(&model.Task{
		Prompt: "dep", Status: model.TaskCompleted,
		ArtifactCheck: &model.ArtifactCheck{Kind: string(DocVerdictFail), Violations: []string{"x"}},
	})
	child, _ := s.Create(&model.Task{Prompt: "child", Status: model.TaskPlanned, DependsOn: []string{dep.ID}})

	if DepsSatisfied(s, child) {
		t.Fatal("artifact-failed dep must not satisfy")
	}
	if _, err := s.Update(dep.ID, func(x *model.Task) bool {
		x.ArtifactCheck = &model.ArtifactCheck{Kind: string(DocVerdictPass)}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !DepsSatisfied(s, child) {
		t.Fatal("artifact-pass dep should satisfy")
	}
}
