package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

// 登记需求分支不再要求「先在终端建好」：不存在就从默认基线拉一个。
// 命名规范是 feature/<小写·短横线>，人只该填名字，不该被要求先 git branch。
func TestAPI_PatchIntegrationBranch_CreatesWhenMissing(t *testing.T) {
	_, _, _, r := setupReqAPI(t)
	proj := gitProjectPath(t)

	body, _ := json.Marshal(map[string]any{"title": "branch", "project_path": proj})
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

	patch := func(branch string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{"integration_branch": branch})
		rec := httptest.NewRecorder()
		rq, _ := http.NewRequest("PATCH", "/api/requirements/"+created.ID, bytes.NewReader(b))
		rq.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, rq)
		return rec
	}

	br := "feature/check-create"
	if rec := patch(br); rec.Code != http.StatusOK {
		t.Fatalf("patch missing branch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !core.GitRefExists(context.Background(), proj, br) {
		t.Fatalf("branch %q should be created from base", br)
	}

	// 非法 ref 名不能让自动创建兜住 —— 否则会在仓库里留下一堆拼错的脏分支
	if rec := patch("feature/bad name"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid ref should 400, got %d body=%s", rec.Code, rec.Body.String())
	}
}

// 系统兜底生成的分支名走同一规范：feature/<年月日>/<id8>。
func TestIntegrationBranchNameUsesFeaturePrefix(t *testing.T) {
	got := core.IntegrationBranchName("5450ab88-dddc-4377-b3b2-9aa4785bafa0")
	want := "feature/" + time.Now().Format("20060102") + "/5450ab88"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
