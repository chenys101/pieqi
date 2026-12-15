package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

func apiJSON(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		buf = bytes.NewReader(b)
	} else {
		buf = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, path, buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// 交付段：读状态 → 一键合入 → 批量人验 → 关单门开 → 度量。
// 一条链走完，是因为这几件事的语义互相咬合（合入不改验收，验收决定能不能关单）。
func TestAPI_RequirementGitMergeAndBatchVerify(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	_, rs, _, r := setupReqAPI(t)
	proj := gitProjectPath(t)
	req, err := rs.Create(&model.Requirement{
		Title:       "git 能力",
		ProjectPath: proj,
		Acceptance: []model.AcceptanceItem{
			{ID: "AC-1.1", Text: "能合", Verifiable: true},
			{ID: "AC-1.2", Text: "能验", Verifiable: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	branch := "task/api-git"
	gitIn(t, proj, "checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(proj, "feat.txt"), []byte("f"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, proj, "add", "feat.txt")
	gitIn(t, proj, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "feat")
	gitIn(t, proj, "checkout", "main")
	if _, err := rs.Update(req.ID, func(x *model.Requirement) bool {
		x.IntegrationBranch = branch
		return true
	}); err != nil {
		t.Fatal(err)
	}

	w := apiJSON(t, r, "GET", "/api/requirements/"+req.ID+"/git", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("git status=%d body=%s", w.Code, w.Body.String())
	}
	var st model.RequirementGitStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Error != "" || !st.BranchExists || st.Merged || st.Ahead != 1 || st.Base != "main" {
		t.Fatalf("status=%+v", st)
	}

	w = apiJSON(t, r, "POST", "/api/requirements/"+req.ID+"/git/merge", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("merge status=%d body=%s", w.Code, w.Body.String())
	}
	var merged struct {
		Result model.RequirementMergeResult `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &merged); err != nil {
		t.Fatal(err)
	}
	if !merged.Result.Merged || merged.Result.Commit == "" {
		t.Fatalf("merge result=%+v", merged.Result)
	}

	// 脏工作区不假装能合：409 + 原因。
	if err := os.WriteFile(filepath.Join(proj, "README.md"), []byte("dirty"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, proj, "checkout", "-b", "task/dirty")
	if err := os.WriteFile(filepath.Join(proj, "d.txt"), []byte("d"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, proj, "add", "d.txt")
	gitIn(t, proj, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "d")
	gitIn(t, proj, "checkout", "main")
	if _, err := rs.Update(req.ID, func(x *model.Requirement) bool {
		x.IntegrationBranch = "task/dirty"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "README.md"), []byte("dirty2"), 0644); err != nil {
		t.Fatal(err)
	}
	w = apiJSON(t, r, "POST", "/api/requirements/"+req.ID+"/git/merge", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("dirty merge should be 409, got %d body=%s", w.Code, w.Body.String())
	}
	if err := exec.Command("git", "-C", proj, "checkout", "--", "README.md").Run(); err != nil {
		t.Fatal(err)
	}

	// 批量人验：两条一起写，事件只留一行。
	w = apiJSON(t, r, "POST", "/api/requirements/"+req.ID+"/acceptance/verify", map[string]any{
		"items": []map[string]any{
			{"ac": "AC-1.1", "pass": true, "detail": "手工跑过导出"},
			{"ac": "AC-1.2", "pass": true},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("batch verify=%d body=%s", w.Code, w.Body.String())
	}
	w = apiJSON(t, r, "GET", "/api/requirements/"+req.ID+"/outcome", nil)
	var out model.RequirementOutcome
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.CanMarkDone {
		t.Fatalf("两条都有证据应可关单：%+v", out)
	}

	w = apiJSON(t, r, "GET", "/api/requirements/"+req.ID+"/metrics", nil)
	var m model.RequirementMetrics
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.AcceptanceTotal != 2 || m.WithEvidence != 2 || m.HumanVerifies != 1 {
		t.Fatalf("metrics=%+v", m)
	}
}
