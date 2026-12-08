package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// TestPlanDocsSlug 目录名取分支末两段（年月日/短名）并清掉文件系统不友好字符。
func TestPlanDocsSlug(t *testing.T) {
	cases := map[string]string{
		"feature/20261130/sta-v1-0-2": "20261130/sta-v1-0-2",
		"feature/20261130/login":      "20261130/login",
		"main":                        "main",
		"":                            "unknown",
		"feature/20261130/":           "unknown",
		"feature/x/a b":               "x/a-b",
	}
	for in, want := range cases {
		if got := planDocsSlug(in); got != want {
			t.Errorf("planDocsSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPlanDocsDir_FromBranch 文档目录由分支名派生（不是需求 id）。
func TestPlanDocsDir_FromBranch(t *testing.T) {
	r := &model.Requirement{ID: "b42c84c7-1111-2222", IntegrationBranch: "feature/20261130/widget"}
	if got := PlanDocsDir(r); got != "docs/changes/20261130/widget" {
		t.Fatalf("got %q", got)
	}
	// 没登记分支：目录名退化，但不 panic、不拼出空段。
	if got := PlanDocsDir(&model.Requirement{ID: "x"}); got != "docs/changes/unknown" {
		t.Fatalf("no branch got %q", got)
	}
}

// TestReadPlanDocs_WorktreeThenMain 两级候选：worktree → 主工作区同一 docs/changes 路径。
//
// 不读 `.pieqi/requirements/`（ssdd-7：旧稿不兼容）。
func TestReadPlanDocs_WorktreeThenMain(t *testing.T) {
	repo := gitInitRepo(t, true)
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{
		Title: "doc roots", ProjectPath: repo, IntegrationBranch: "feature/20261130/widget",
	})
	if err != nil {
		t.Fatal(err)
	}

	writeAt := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wt := RequirementWorktreePath(repo, req.IntegrationBranch)
	relDir := filepath.FromSlash(PlanDocsDir(req))
	writeAt(filepath.Join(wt, relDir, "intent.md"), "# intent from worktree\n")
	writeAt(filepath.Join(repo, relDir, "requirement.md"), "# requirement from main\n")
	// 旧目录即使有文件也不该被读到。
	legacy := filepath.Join(repo, ".pieqi", "requirements", req.ID[:8])
	writeAt(filepath.Join(legacy, "design.md"), "# design from legacy\n")

	docs, err := rs.ReadPlanDocs(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]PlanDoc{}
	for _, d := range docs {
		byName[d.Name] = d
	}

	if d := byName["intent.md"]; !d.Exists || !strings.Contains(d.AbsPath, filepath.FromSlash(".worktrees")) {
		t.Fatalf("intent 应读 worktree：%+v", d)
	}
	if d := byName["requirement.md"]; !d.Exists || !strings.Contains(d.AbsPath, filepath.Join(repo, relDir)) {
		t.Fatalf("requirement 应回退主工作区：%+v", d)
	}
	if d := byName["design.md"]; d.Exists {
		t.Fatalf("design 不得回退旧 .pieqi/requirements：%+v", d)
	}
	if d := byName["tasks.md"]; d.Exists {
		t.Fatalf("tasks.md 不该存在：%+v", d)
	}

	if _, err := rs.ReadPlanDoc(req.ID, "design.md"); err == nil {
		t.Fatal("ReadPlanDoc(design) 不应读到旧目录")
	}
	if dir, err := rs.PlanDocsDirFor(req.ID); err != nil || !strings.Contains(dir, filepath.FromSlash(".worktrees")) {
		t.Fatalf("PlanDocsDirFor = %q, %v", dir, err)
	}
}

// TestEnsureRequirementWorktree 在需求分支上开 worktree：幂等、认出占位冲突。
func TestEnsureRequirementWorktree(t *testing.T) {
	repo := gitInitRepo(t, true)
	ctx := context.Background()
	branch := "feature/20261130/widget"
	if err := EnsureIntegrationBranch(ctx, repo, branch); err != nil {
		t.Fatal(err)
	}

	path, err := EnsureRequirementWorktree(ctx, repo, branch)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		t.Fatalf("worktree 应已创建：%s %v", path, err)
	}
	out, err := runGit(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || strings.TrimSpace(out) != branch {
		t.Fatalf("worktree 应检出需求分支，got %q err=%v", strings.TrimSpace(out), err)
	}

	// 幂等：第二次调用返回同一路径，不报「已存在」。
	again, err := EnsureRequirementWorktree(ctx, repo, branch)
	if err != nil || again != path {
		t.Fatalf("second call = %q, %v; want %q", again, err, path)
	}

	// 目录被检出在别的分支上 → 报错，而不是静默复用（会把两边改动搅在一起）。
	if _, err := runGit(ctx, path, "checkout", "-b", "other-wip"); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureRequirementWorktree(ctx, repo, branch); err == nil {
		t.Fatal("目录在别的分支上时应报错")
	}
}
