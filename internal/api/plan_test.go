package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAPI_PlanPublishAndMaterialize(t *testing.T) {
	_, _, _, r := setupReqAPI(t)
	proj := gitProjectPath(t)
	body, _ := json.Marshal(map[string]any{
		"title": "plan-eng", "project_path": proj,
		"acceptance": []map[string]any{{"id": "ac1", "text": "ok", "verifiable": true}},
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/requirements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	var created map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	draft, _ := json.Marshal(map[string]any{
		"stage": "engineering",
		"nodes": []map[string]any{
			{"node_id": "n1", "title": "impl", "role": "backend", "covers_ac": []string{"ac1"}},
		},
	})
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("PUT", "/api/requirements/"+id+"/plan/draft", bytes.NewReader(draft))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("draft %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("POST", "/api/requirements/"+id+"/plan/publish?materialize=1", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("publish %d %s", w.Code, w.Body.String())
	}
}

func TestAPI_PlanPublish_Blocked(t *testing.T) {
	_, _, _, r := setupReqAPI(t)
	proj := gitProjectPath(t)
	body, _ := json.Marshal(map[string]any{"title": "plan-block", "project_path": proj})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/requirements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	var created map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id, _ := created["id"].(string)
	draft, _ := json.Marshal(map[string]any{
		"stage": "engineering",
		"nodes": []map[string]any{{"node_id": "n1", "title": "x", "role": "backend"}},
		"assertions": []map[string]any{
			{"kind": "open_question", "text": "?", "blocks_publish": true},
		},
	})
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("PUT", "/api/requirements/"+id+"/plan/draft", bytes.NewReader(draft))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("POST", "/api/requirements/"+id+"/plan/publish", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 got %d %s", w.Code, w.Body.String())
	}
}

// TestAPI_StartPlan_StepwiseAndIdempotent 「确认并开始」一次调用、逐步回报、点两次不重复建票。
//
// 守两个事故：
//  1. 按钮点了没反应 —— 发布/物化/补 agent/启动 四步散在四个调用点，任何一步静默失败
//     界面都毫无变化。现在每一步都有 ok/detail，卡在哪一步直接看得到。
//  2. 重复点击刷 revision —— 原来每点一次 PublishPlan 就 +1 个 revision，
//     第 2 次物化还得 force 把旧票废弃。现在已有活票时直接返回 already_started。
func TestAPI_StartPlan_StepwiseAndIdempotent(t *testing.T) {
	_, rs, _, r := setupReqAPI(t)
	proj := gitProjectPath(t)
	body, _ := json.Marshal(map[string]any{
		"title": "plan-start", "project_path": proj,
		"acceptance": []map[string]any{{"id": "ac1", "text": "ok", "verifiable": true}},
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/requirements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	var created map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	draft, _ := json.Marshal(map[string]any{
		"stage": "split",
		"nodes": []map[string]any{
			{"node_id": "N1", "title": "impl", "role": "backend", "covers_ac": []string{"ac1"}},
		},
	})
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("PUT", "/api/requirements/"+id+"/plan/draft", bytes.NewReader(draft))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("draft %d %s", w.Code, w.Body.String())
	}

	start := func() (int, map[string]any) {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("POST", "/api/requirements/"+id+"/plan/start", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	code, out := start()
	if code != http.StatusOK {
		t.Fatalf("start %d %v", code, out)
	}
	steps, _ := out["steps"].([]any)
	if len(steps) != 4 {
		t.Fatalf("steps=%d want 4（publish/materialize/assign_agent/start）: %v", len(steps), out["steps"])
	}
	for i, want := range []string{"publish", "materialize", "assign_agent", "start"} {
		m := steps[i].(map[string]any)
		if m["key"] != want {
			t.Fatalf("step[%d].key=%v want %s", i, m["key"], want)
		}
		if i < 2 && m["ok"] != true {
			t.Fatalf("step %s 应该成功：%v", want, m)
		}
	}

	// 第二次：票已存在 → 幂等返回，不再发新 revision。
	revsBefore := 0
	if got, ok := rs.Get(id); ok {
		revsBefore = len(got.PlanRevisions)
	}
	code, out = start()
	if code != http.StatusOK {
		t.Fatalf("second start %d %v", code, out)
	}
	if out["already_started"] != true {
		t.Fatalf("第二次应返回 already_started：%v", out)
	}
	if got, ok := rs.Get(id); ok && len(got.PlanRevisions) != revsBefore {
		t.Fatalf("重复点击不该多发 revision：%d -> %d", revsBefore, len(got.PlanRevisions))
	}
}
