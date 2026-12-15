//go:build windows

package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"pieqi/internal/model"

	"pieqi/internal/sandbox"
)

func TestMigratePlanDocsOnBranchChangeWithFS_WindowsRealService(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	oldDir := filepath.Join(repo, "docs", "changes", "x", "old-slug")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "intent.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	tf := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: sandbox.NewFilesystemService(), Plan: coreFSPlan("t-mig", 1, repo),
		TaskID: "t-mig", Attempt: 1,
	})
	if err := MigratePlanDocsOnBranchChangeWithFS(ctx, repo, "feature/x/old-slug", "feature/y/new-slug", tf); err != nil {
		t.Fatalf("MigratePlanDocsOnBranchChangeWithFS real service: %v", err)
	}
	newDir := filepath.Join(repo, "docs", "changes", "y", "new-slug")
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("old dir still exists: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(newDir, "intent.md")); err != nil || string(got) != "old" {
		t.Fatalf("new dir content=%q err=%v", got, err)
	}
}

func TestReapRequirementWorktreesWithFS_WindowsRealService(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ctx := context.Background()
	repo := initRepo(t, testTempDir(t), "main")
	mustGit(t, repo, "checkout", "-b", "req/real-sb")
	if err := os.WriteFile(filepath.Join(repo, "z.txt"), []byte("z"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "z.txt")
	mustGit(t, repo, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "z")
	wt := filepath.Join(repo, ".worktrees", "t-real-sb")
	mustGit(t, repo, "worktree", "add", "-b", "task/t-real-sb", wt, "req/real-sb")
	if err := os.WriteFile(filepath.Join(wt, "w.txt"), []byte("w"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", "w.txt")
	mustGit(t, wt, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "w")
	mustGit(t, repo, "checkout", "req/real-sb")
	mustGit(t, repo, "merge", "--no-ff", "--no-edit", "task/t-real-sb")

	tasks := []*model.Task{{
		ID: "t-real-sb", Title: "real sandbox", Status: model.TaskCompleted,
		WorktreePath: wt, RequirementID: "r1", SandboxMode: model.SandboxModeSandbox,
	}}
	res := ReapRequirementWorktreesWithFS(ctx, repo, tasks, "req/real-sb", false,
		func(tk *model.Task) *sandbox.TaskFilesystem {
			return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
				Service: sandbox.NewFilesystemService(), Plan: coreFSPlan(tk.ID, 1, wt),
				TaskID: tk.ID, Attempt: 1,
			})
		})
	if len(res.Items) != 1 || res.Items[0].Action != "removed" || res.Removed != 1 {
		t.Fatalf("real sandbox reap: %+v", res)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still exists: %v", err)
	}
	if gitRefExists(ctx, repo, "task/t-real-sb") {
		t.Fatal("branch should be deleted after real sandbox directory removal")
	}
}
