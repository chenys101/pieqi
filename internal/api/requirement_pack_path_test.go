package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/workflow"
)

// 只改流程包、不动 path 时，path 必须跟着包走。
//
// 否则详情页改一次包，库里就会出现「path=s1 但包是 s2-dag」这种记录：
// 列表页角标写 S1、实际按 DAG 跑，两头都对不上。path 只是个标签，
// 包才是行为开关 —— 标签只能由包推出，不能各判一份。
func TestAPI_PatchWorkflowSyncsPath(t *testing.T) {
	srv, rs, _, r := setupReqAPI(t)
	reg := workflow.MustNewRegistry(t.TempDir(), "")
	srv.SetWorkflowRegistry(reg)
	rs.SetWorkflowRegistry(reg)
	proj := gitProjectPath(t)

	body, _ := json.Marshal(map[string]any{"title": "pack", "project_path": proj})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/requirements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	var created model.Requirement
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Path != model.PathS1 {
		t.Fatalf("没指定包时应落到默认 S1 包，got path=%q pack=%q", created.Path, created.WorkflowID)
	}

	// 只传 workflow_id，不传 path
	b, _ := json.Marshal(map[string]any{"workflow_id": "s2-dag"})
	rec := httptest.NewRecorder()
	rq, _ := http.NewRequest("PATCH", "/api/requirements/"+created.ID, bytes.NewReader(b))
	rq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, rq)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	var patched model.Requirement
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.WorkflowID != "s2-dag" {
		t.Fatalf("包没改成功：%q", patched.WorkflowID)
	}
	if patched.Path != model.PathS2 {
		t.Fatalf("path 应随包变成 s2，got %q", patched.Path)
	}
}
