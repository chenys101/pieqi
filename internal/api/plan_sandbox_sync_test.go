package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

func createReqForSandboxTest(t *testing.T, r http.Handler, proj string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"title": "sandbox-sync", "project_path": proj,
		"acceptance": []map[string]any{{"id": "ac1", "text": "ok", "verifiable": true}},
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/requirements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("create req status=%d body=%s", w.Code, w.Body.String())
	}
	var created model.Requirement
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatalf("empty requirement id: %s", w.Body.String())
	}
	return created.ID
}

func materializeReqTasks(t *testing.T, rs *core.RequirementStore, rid string, nodes []model.NodeRevision) []*model.Task {
	t.Helper()
	if _, err := rs.SavePlanDraft(rid, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: nodes,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(rid, "tester"); err != nil {
		t.Fatal(err)
	}
	out, err := rs.MaterializePinnedPlan(rid, false)
	if err != nil {
		t.Fatal(err)
	}
	return out.Tasks
}

func patchRequirementSandbox(t *testing.T, r http.Handler, rid string, on bool) model.Requirement {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"sandbox_enabled": on})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("PATCH", "/api/requirements/"+rid, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", w.Code, w.Body.String())
	}
	var out model.Requirement
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAPI_PatchRequirementSandboxSyncsPlanned PATCH 改需求沙箱开关时同步未启动票快照：
// planned 票切到 sandbox/worktree；已离开 planned 的不动；不支持的 agent 保持原快照
// 并写一条需求事件说明原因。
func TestAPI_PatchRequirementSandboxSyncsPlanned(t *testing.T) {
	_, rs, store, r := setupReqAPI(t)
	rid := createReqForSandboxTest(t, r, gitProjectPath(t))
	tasks := materializeReqTasks(t, rs, rid, []model.NodeRevision{
		{NodeID: "N1", Title: "done", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
		{NodeID: "N2", Title: "planned", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
		{NodeID: "N3", Title: "bridge", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "claude"},
	})
	var n1, n2, n3 *model.Task
	for _, tk := range tasks {
		switch tk.NodeID {
		case "N1":
			n1 = tk
		case "N2":
			n2 = tk
		case "N3":
			n3 = tk
		}
	}
	if n1 == nil || n2 == nil || n3 == nil {
		t.Fatalf("missing materialized tasks: %+v", tasks)
	}
	if _, err := store.Update(n1.ID, func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}

	updated := patchRequirementSandbox(t, r, rid, true)
	got2, _ := store.Get(n2.ID)
	if got2.SandboxMode != model.SandboxModeSandbox || got2.SandboxLayout != "worktree" {
		t.Fatalf("planned N2 snapshot=%q/%q want sandbox/worktree", got2.SandboxMode, got2.SandboxLayout)
	}
	got1, _ := store.Get(n1.ID)
	if got1.SandboxMode != "" || got1.SandboxLayout != "" {
		t.Fatalf("completed N1 must stay untouched, got %q/%q", got1.SandboxMode, got1.SandboxLayout)
	}
	// 默认 claude 传输是 sdk-bridge（测试 cfg 未配置）⇒ N3 不支持沙箱，快照保持 off。
	got3, _ := store.Get(n3.ID)
	if got3.SandboxMode != "" {
		t.Fatalf("unsupported agent N3 must keep off snapshot, got %q", got3.SandboxMode)
	}
	foundSkip := false
	for _, ev := range updated.Events {
		if strings.Contains(ev.Text, "N3") && strings.Contains(ev.Text, "sandbox_unsupported_transport") {
			foundSkip = true
			break
		}
	}
	if !foundSkip {
		t.Fatalf("expected skip event mentioning N3, events=%+v", updated.Events)
	}

	// 关回：planned 票回到非沙箱快照。
	patchRequirementSandbox(t, r, rid, false)
	got2, _ = store.Get(n2.ID)
	if got2.SandboxMode != "" || got2.SandboxLayout != "" {
		t.Fatalf("planned N2 after toggle off=%q/%q want empty/empty", got2.SandboxMode, got2.SandboxLayout)
	}
}

// TestAPI_StartPlan_ResyncsPlannedSandbox 开关早于同步逻辑变更（库里的需求已 true、
// 票仍是旧 off 快照）时，/plan/start 即使走 already_started 幂等分支也要重算快照。
func TestAPI_StartPlan_ResyncsPlannedSandbox(t *testing.T) {
	_, rs, store, r := setupReqAPI(t)
	rid := createReqForSandboxTest(t, r, gitProjectPath(t))
	tasks := materializeReqTasks(t, rs, rid, []model.NodeRevision{
		{NodeID: "N1", Title: "planned", Role: model.RoleBackend, CoversAC: []string{"ac1"}, Agent: "codebuddy"},
	})
	if len(tasks) != 1 {
		t.Fatalf("tasks=%d want 1", len(tasks))
	}
	// 模拟「开关早于物化变更」的历史数据：需求已是 true，票快照仍是 off。
	if _, err := rs.Update(rid, func(req *model.Requirement) bool {
		req.SandboxEnabled = true
		return true
	}); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/requirements/"+rid+"/plan/start", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("plan/start status=%d body=%s", w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out["already_started"] != true {
		t.Fatalf("expected already_started, got %v", out)
	}
	got, _ := store.Get(tasks[0].ID)
	if got.SandboxMode != model.SandboxModeSandbox || got.SandboxLayout != "worktree" {
		t.Fatalf("planned task snapshot=%q/%q want sandbox/worktree", got.SandboxMode, got.SandboxLayout)
	}
}
