package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func TestMigratePlanDocsOnBranchChangeWithFS_UsesFilesystemService(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	oldDir := filepath.Join(repo, "docs", "changes", "x", "old-slug")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "intent.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(repo, "docs", "changes", "y", "new-slug")
	newParent := filepath.Join(repo, "docs", "changes", "y")

	if err := MigratePlanDocsOnBranchChangeWithFS(ctx, repo, "feature/x/old-slug", "feature/y/new-slug", nil); err == nil {
		t.Fatal("nil filesystem must fail closed")
	}

	fake := &coreFakeFS{}
	tf := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: fake, Plan: coreFSPlan("t-mig", 1, repo), TaskID: "t-mig", Attempt: 1,
	})
	if err := MigratePlanDocsOnBranchChangeWithFS(ctx, repo, "feature/x/old-slug", "feature/y/new-slug", tf); err != nil {
		t.Fatalf("MigratePlanDocsOnBranchChangeWithFS: %v", err)
	}
	if len(fake.ensure) != 1 || !sameTestPath(fake.ensure[0].RequestedPath, newParent) {
		t.Fatalf("EnsureDir calls=%+v, want parent %q", fake.ensure, newParent)
	}
	if len(fake.renames) != 1 {
		t.Fatalf("Rename calls=%+v, want 1", fake.renames)
	}
	wantRename := oldDir + "->" + newDir
	if !sameTestPath(fake.renames[0], wantRename) {
		t.Fatalf("Rename=%q want %q", fake.renames[0], wantRename)
	}
	if fake.ensure[0].TaskID != "t-mig" || fake.ensure[0].Attempt != 1 ||
		fake.ensure[0].Principal != sandbox.AttemptPrincipal("t-mig", 1) {
		t.Fatalf("request identity wrong: %+v", fake.ensure[0])
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Fatalf("fake service should not move dir on disk: %v", err)
	}
	if _, err := os.Stat(newDir); !os.IsNotExist(err) {
		t.Fatalf("bare os rename occurred: %v", err)
	}

	outside := t.TempDir()
	outFake := &coreFakeFS{}
	outTF := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: outFake, Plan: coreFSPlan("t-mig", 1, outside), TaskID: "t-mig", Attempt: 1,
	})
	err := MigratePlanDocsOnBranchChangeWithFS(ctx, repo, "feature/x/old-slug", "feature/y/new-slug", outTF)
	if !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("out-of-lease err=%v, want %s", err, sandbox.FsCodeOutOfLease)
	}
	if len(outFake.ensure) != 0 || len(outFake.renames) != 0 {
		t.Fatalf("service called for out-of-lease migration: ensure=%d renames=%d", len(outFake.ensure), len(outFake.renames))
	}
}

func TestChangeIntegrationBranch_SandboxRequiresProvider(t *testing.T) {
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
		Title: "sandbox migrate", ProjectPath: repo, IntegrationBranch: oldBr,
	})
	if err != nil {
		t.Fatal(err)
	}
	relOld := filepath.FromSlash(PlanDocsDir(req))
	oldDocsDir := filepath.Join(oldWT, relOld)
	if err := os.MkdirAll(oldDocsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDocsDir, "intent.md"), []byte("# intent"), 0o644); err != nil {
		t.Fatal(err)
	}
	planTask, err := ts.Create(&model.Task{
		Title:         planSessionTitlePrefix + " sandbox migrate",
		Prompt:        planCharterMarker + " plan",
		RequirementID: req.ID,
		ProjectPath:   repo,
		WorktreePath:  oldWT,
		Status:        model.TaskCompleted,
		Source:        model.SourceHTTP,
		SandboxMode:   model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "branch", "-m", oldBr, newBr); err != nil {
		t.Fatal(err)
	}

	if _, err := rs.ChangeIntegrationBranch(req.ID, newBr); err == nil {
		t.Fatal("sandbox requirement branch change without provider must fail")
	}
	if got, ok := rs.Get(req.ID); !ok || got.IntegrationBranch != oldBr {
		t.Fatalf("branch should remain %q: %+v", oldBr, got)
	}
	if _, err := os.Stat(oldDocsDir); err != nil {
		t.Fatalf("old docs should remain after fail-closed: %v", err)
	}

	fake := &coreFakeFS{}
	rs.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		if tk == nil || tk.ID != planTask.ID {
			t.Fatalf("unexpected task for provider: %+v", tk)
		}
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, oldWT), TaskID: tk.ID, Attempt: 1,
		})
	})
	updated, err := rs.ChangeIntegrationBranch(req.ID, newBr)
	if err != nil {
		t.Fatalf("ChangeIntegrationBranch with provider: %v", err)
	}
	if updated.IntegrationBranch != newBr {
		t.Fatalf("branch=%q want %q", updated.IntegrationBranch, newBr)
	}
	if len(fake.ensure) == 0 || len(fake.renames) != 1 {
		t.Fatalf("expected Filesystem Service migration calls: ensure=%d renames=%d", len(fake.ensure), len(fake.renames))
	}
	wantOld := filepath.Join(oldWT, filepath.FromSlash("docs/changes/20261202/ofc-ofcnew-1336"))
	wantNew := filepath.Join(oldWT, filepath.FromSlash("docs/changes/20261202/ofc-1336"))
	if !sameTestPath(fake.renames[0], wantOld+"->"+wantNew) {
		t.Fatalf("rename=%q want %q", fake.renames[0], wantOld+"->"+wantNew)
	}
}

func TestReapRequirementWorktreesWithFS_SandboxTaskUsesFilesystemService(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ctx := context.Background()
	repo := initRepo(t, testTempDir(t), "main")
	mustGit(t, repo, "checkout", "-b", "req/z")
	if err := os.WriteFile(filepath.Join(repo, "z.txt"), []byte("z"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "z.txt")
	mustGit(t, repo, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "z")

	wt := filepath.Join(repo, ".worktrees", "t-sb")
	mustGit(t, repo, "worktree", "add", "-b", "task/t-sb", wt, "req/z")
	if err := os.WriteFile(filepath.Join(wt, "w.txt"), []byte("w"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", "w.txt")
	mustGit(t, wt, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "w")
	mustGit(t, repo, "checkout", "req/z")
	mustGit(t, repo, "merge", "--no-ff", "--no-edit", "task/t-sb")

	tasks := []*model.Task{{
		ID: "t-sb", Title: "sandbox one", Status: model.TaskCompleted,
		WorktreePath: wt, RequirementID: "r1", SandboxMode: model.SandboxModeSandbox,
	}}

	res := ReapRequirementWorktrees(ctx, repo, tasks, "req/z", false)
	if len(res.Items) != 1 || res.Items[0].Action != "skipped" ||
		!strings.Contains(res.Items[0].Reason, "Filesystem Service") {
		t.Fatalf("missing provider should skip: %+v", res)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree must survive fail-closed skip: %v", err)
	}
	if !gitRefExists(ctx, repo, "task/t-sb") {
		t.Fatal("branch must survive fail-closed skip")
	}

	outside := t.TempDir()
	outFake := &coreFakeFS{}
	outRes := ReapRequirementWorktreesWithFS(ctx, repo, tasks, "req/z", false,
		func(tk *model.Task) *sandbox.TaskFilesystem {
			return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
				Service: outFake, Plan: coreFSPlan(tk.ID, 1, outside), TaskID: tk.ID, Attempt: 1,
			})
		})
	if len(outRes.Items) != 1 || outRes.Items[0].Action != "skipped" {
		t.Fatalf("out-of-lease should skip: %+v", outRes)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree must survive out-of-lease: %v", err)
	}
	if len(outFake.deletes) != 0 {
		t.Fatalf("service called for out-of-lease delete: %+v", outFake.deletes)
	}
	if !gitRefExists(ctx, repo, "task/t-sb") {
		t.Fatal("branch must survive out-of-lease precheck")
	}

	// 锁定 worktree 使 git worktree remove --force 失败，强制走 Filesystem Service 回退删除路径。
	mustGit(t, repo, "worktree", "lock", "--reason", "force-fs-fallback", wt)

	fake := &coreFakeFS{}
	res = ReapRequirementWorktreesWithFS(ctx, repo, tasks, "req/z", false,
		func(tk *model.Task) *sandbox.TaskFilesystem {
			return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
				Service: fake, Plan: coreFSPlan(tk.ID, 1, wt), TaskID: tk.ID, Attempt: 1,
			})
		})
	if len(res.Items) != 1 || res.Items[0].Action != "removed" || res.Removed != 1 {
		t.Fatalf("sandbox reap with provider: %+v", res)
	}
	if len(fake.deletes) == 0 {
		t.Fatal("expected Delete calls via Filesystem Service")
	}
	foundRoot := false
	for _, req := range fake.deletes {
		if sameTestPath(req.RequestedPath, wt) {
			foundRoot = true
		}
		if req.Operation != sandbox.OperationDelete || req.TaskID != "t-sb" || req.Attempt != 1 {
			t.Fatalf("delete request identity/operation wrong: %+v", req)
		}
	}
	if !foundRoot {
		t.Fatalf("root dir was not deleted via Filesystem Service: %+v", fake.deletes)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("fake service should not delete on disk (proves no bare RemoveAll): %v", err)
	}
}
