package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// TestMigratePlanDocsOnBranchChange_RenamesDocsAndWorktree
// 复现：文档在旧短名目录，改分支后 ReadPlanDocs 必须仍能看见，且零产出判定为空。
func TestMigratePlanDocsOnBranchChange_RenamesDocsAndWorktree(t *testing.T) {
	repo := gitInitRepo(t, true)
	ctx := context.Background()
	oldBr := "feature/20261202/ofc-ofcnew-1336"
	newBr := "feature/20261202/ofc-1336"
	if err := EnsureIntegrationBranch(ctx, repo, oldBr); err != nil {
		t.Fatal(err)
	}
	oldWT, err := EnsureRequirementWorktree(ctx, repo, oldBr)
	if err != nil {
		t.Fatal(err)
	}

	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "ofc migrate", ProjectPath: repo, IntegrationBranch: oldBr,
	})
	if err != nil {
		t.Fatal(err)
	}

	relOld := filepath.FromSlash(PlanDocsDir(req))
	for _, name := range PlanDocNames {
		path := filepath.Join(oldWT, relOld, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("# "+name+"\n\nbody\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	planTask, err := ts.Create(&model.Task{
		Title:         planSessionTitlePrefix + " ofc migrate",
		Prompt:        planCharterMarker + "\nplan",
		RequirementID: req.ID,
		ProjectPath:   repo,
		WorktreePath:  oldWT,
		Status:        model.TaskCompleted,
		Source:        model.SourceHTTP,
		Output:        "请确认口径后再继续",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 把 git 分支改名到新名（模拟人/agent 的 branch -m），再改需求字段。
	if _, err := runGit(ctx, repo, "branch", "-m", oldBr, newBr); err != nil {
		t.Fatal(err)
	}

	updated, err := rs.ChangeIntegrationBranch(req.ID, newBr)
	if err != nil {
		t.Fatalf("ChangeIntegrationBranch: %v", err)
	}
	if updated.IntegrationBranch != newBr {
		t.Fatalf("branch=%q", updated.IntegrationBranch)
	}

	newWT := RequirementWorktreePath(repo, newBr)
	if st, err := os.Stat(newWT); err != nil || !st.IsDir() {
		t.Fatalf("worktree 应迁到 %s: %v", newWT, err)
	}
	if _, err := os.Stat(oldWT); !os.IsNotExist(err) {
		t.Fatalf("旧 worktree 应已搬走: %s err=%v", oldWT, err)
	}

	docs, err := rs.ReadPlanDocs(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if !d.Exists {
			t.Fatalf("%s 应存在于新短名下: %+v", d.Name, d)
		}
		if !strings.Contains(d.AbsPath, filepath.FromSlash("docs/changes/20261202/ofc-1336")) {
			t.Fatalf("%s 路径应含新短名: %s", d.Name, d.AbsPath)
		}
	}

	got, ok := ts.Get(planTask.ID)
	if !ok {
		t.Fatal("plan task missing")
	}
	if filepath.Clean(got.WorktreePath) != filepath.Clean(newWT) {
		t.Fatalf("plan WorktreePath=%q want %q", got.WorktreePath, newWT)
	}

	if reason := rs.PlanSessionStalled(got); reason != "" {
		t.Fatalf("迁完后不应判零产出: %s", reason)
	}
}

func TestMigratePlanDocsOnBranchChange_SameSlugNoop(t *testing.T) {
	repo := gitInitRepo(t, true)
	err := MigratePlanDocsOnBranchChange(context.Background(), repo,
		"feature/20261130/widget", "feature/20261202/widget")
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigratePlanDocsOnBranchChange_RefusesOverwrite(t *testing.T) {
	repo := gitInitRepo(t, true)
	// 落地路径取分支末两段：feature/x/old-slug → docs/changes/x/old-slug。
	oldDir := filepath.Join(repo, "docs", "changes", "x", "old-slug")
	newDir := filepath.Join(repo, "docs", "changes", "x", "new-slug")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "intent.md"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "intent.md"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := MigratePlanDocsOnBranchChange(context.Background(), repo,
		"feature/x/old-slug", "feature/x/new-slug")
	if err == nil {
		t.Fatal("目标已存在时应拒绝覆盖")
	}
}
