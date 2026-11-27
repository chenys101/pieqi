package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pieqi/internal/model"
)

// C1「实现方式你现在有想法吗」三选一的落库契约。
//
// 它记的是用户脑子里的状态，不是系统里有几条路 —— 所以：
//   - 不传 = auto（旧客户端照旧能建）
//   - user_idea 必须带描述，否则是一个 agent 无法执行的状态
//   - 非 user_idea 不让一段描述挂上去，免得 Solution 章不知道该信谁
func TestAPI_CreateRequirement_SolutionPreference(t *testing.T) {
	_, _, _, r := setupReqAPI(t)
	proj := gitProjectPath(t)

	create := func(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		base := map[string]any{"project_path": proj}
		for k, v := range payload {
			base[k] = v
		}
		body, _ := json.Marshal(base)
		req, _ := http.NewRequest("POST", "/api/requirements", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	t.Run("default_auto", func(t *testing.T) {
		rec := create(t, map[string]any{"title": "pref default", "body": "b"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var got model.Requirement
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		// 不传就是 auto；写空串会让前端要再兜一层默认值
		if got.SolutionPreference != model.SolutionAuto {
			t.Fatalf("preference=%q want auto", got.SolutionPreference)
		}
		if got.SolutionIdea != "" {
			t.Fatalf("idea should be empty, got %q", got.SolutionIdea)
		}
	})

	t.Run("user_idea_keeps_text", func(t *testing.T) {
		rec := create(t, map[string]any{
			"title": "pref idea", "body": "b",
			"solution_preference": "user_idea",
			"solution_idea":       "  直接复用现成的 webhook 客户端，不引新依赖  ",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var got model.Requirement
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.SolutionPreference != model.SolutionUserIdea {
			t.Fatalf("preference=%q", got.SolutionPreference)
		}
		if got.SolutionIdea != "直接复用现成的 webhook 客户端，不引新依赖" {
			t.Fatalf("idea=%q（应 trim 后原样保存）", got.SolutionIdea)
		}
	})

	t.Run("user_idea_without_text_rejected", func(t *testing.T) {
		rec := create(t, map[string]any{
			"title": "pref idea empty", "body": "b",
			"solution_preference": "user_idea",
			"solution_idea":       "   ",
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var got map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if got["code"] != "solution_idea_required" {
			t.Fatalf("code=%v body=%s", got["code"], rec.Body.String())
		}
	})

	t.Run("unknown_value_rejected", func(t *testing.T) {
		rec := create(t, map[string]any{
			"title": "pref bogus", "body": "b",
			"solution_preference": "give_me_three",
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var got map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if got["code"] != "invalid_solution_preference" {
			t.Fatalf("code=%v body=%s", got["code"], rec.Body.String())
		}
	})

	t.Run("force_compare_drops_idea", func(t *testing.T) {
		rec := create(t, map[string]any{
			"title": "pref compare", "body": "b",
			"solution_preference": "force_compare",
			"solution_idea":       "这段不该被存下来",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var got model.Requirement
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.SolutionPreference != model.SolutionForceCompare {
			t.Fatalf("preference=%q", got.SolutionPreference)
		}
		if got.SolutionIdea != "" {
			t.Fatalf("force_compare 下不该留描述，got %q", got.SolutionIdea)
		}
	})
}
