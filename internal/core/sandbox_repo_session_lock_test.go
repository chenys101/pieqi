package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func TestGitArgsMutateRepo_Classifier(t *testing.T) {
	read := [][]string{
		{"status", "--porcelain"},
		{"rev-parse", "HEAD"},
		{"diff"},
		{"worktree", "list", "--porcelain"},
		{"branch", "--show-current"},
		{"branch", "-l"},
		{"branch"},
		{"symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"},
		{"show-ref", "--verify", "--quiet", "refs/heads/main"},
		{"for-each-ref", "--format=%(refname)", "refs/heads/task/"},
		{"config", "--get", "user.name"},
		{"remote", "-v"},
		{"remote"},
		{"stash", "list"},
		{"tag", "-l", "v*"},
		{"reflog"},
		{"version"},
	}
	for _, args := range read {
		if gitArgsMutateRepo(args) {
			t.Fatalf("read-only args %v classified as mutating", args)
		}
	}
	write := [][]string{
		{"branch", "task/x", "main"},
		{"branch", "-D", "task/x"},
		{"branch", "-m", "old", "new"},
		{"worktree", "add", "-b", "task/x", "wt", "main"},
		{"worktree", "remove", "--force", "wt"},
		{"worktree", "prune"},
		{"worktree", "move", "a", "b"},
		{"merge", "--no-ff", "--no-edit", "-m", "m", "refs/heads/task/x"},
		{"merge", "--abort"},
		{"checkout", "-b", "x"},
		{"commit", "-m", "x"},
		{"add", "."},
		{"symbolic-ref", "HEAD", "refs/heads/x"},
		{"config", "user.name", "x"},
		{"remote", "add", "origin", "u"},
		{"tag", "v1"},
		{"stash", "push"},
		{"reflog", "expire", "--all"},
		{"unknown-mutating"},
	}
	for _, args := range write {
		if !gitArgsMutateRepo(args) {
			t.Fatalf("mutating args %v classified as read-only", args)
		}
	}
}

func TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })

	repo := initRepo(t, t.TempDir(), "main")
	wt1 := filepath.Join(repo, ".worktrees", "lock-wt1")
	mustGit(t, repo, "worktree", "add", "-b", "task/lock-wt1", wt1, "main")
	wt2 := filepath.Join(repo, ".worktrees", "lock-wt2")
	mustGit(t, repo, "worktree", "add", "-b", "task/lock-wt2", wt2, "main")

	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy())
	opts.RepoSessionLockTimeout = 120 * time.Millisecond
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)

	task1, err := store.Create(&model.Task{
		ProjectID: "p-repo-lock", ProjectPath: repo, WorktreePath: wt1, Worktree: true,
		Prompt: "p1", Agent: "claude", SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	task2, err := store.Create(&model.Task{
		ProjectID: "p-repo-lock", ProjectPath: repo, WorktreePath: wt2, Worktree: true,
		Prompt: "p2", Agent: "claude", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := rt.EnsureTaskReady(ctx, task1); err != nil {
		t.Fatalf("EnsureTaskReady task1: %v", err)
	}
	// 同任务重复物化可重入（不因同仓锁自锁）。
	if err := rt.MaterializeTaskLease(ctx, task1); err != nil {
		t.Fatalf("reentrant MaterializeTaskLease: %v", err)
	}
	holder, err := sandbox.RepoSessionActive(dataRoot, repo)
	if err != nil || holder == nil || holder.TaskID != task1.ID {
		t.Fatalf("repo session active holder=%+v err=%v want %s", holder, err, task1.ID)
	}
	holderWT, err := sandbox.RepoSessionActive(dataRoot, wt1)
	if err != nil || holderWT == nil || holderWT.TaskID != task1.ID {
		t.Fatalf("worktree view holder=%+v err=%v want %s", holderWT, err, task1.ID)
	}

	// 活跃沙箱会话期间：宿主只读 git 放行，宿主 git 写被 fail-closed 拒绝。
	if _, err := runGit(ctx, repo, "status", "--porcelain"); err != nil {
		t.Fatalf("host git read blocked during active session: %v", err)
	}
	_, err = runGit(ctx, repo, "branch", "probe-active")
	if sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("host git write err=%v code=%q want %s", err, sandbox.RepoSessionErrorCode(err), sandbox.RepoSessionCodeHostGitBlocked)
	}
	var re *sandbox.RepoSessionError
	if !errors.As(err, &re) || re.HolderTaskID != task1.ID {
		t.Fatalf("host git block error missing holder: %+v", err)
	}
	if localBranchRefExists(ctx, repo, "probe-active") {
		t.Fatal("blocked host git write created branch")
	}
	if _, err := runGit(ctx, repo, "worktree", "add", "-b", "probe-wt", filepath.Join(t.TempDir(), "probe"), "main"); sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("host git worktree add err=%v want %s", err, sandbox.RepoSessionCodeHostGitBlocked)
	}

	// 同仓第二沙箱会话排队到超时 → 结构化 busy（带 holder task）且不物化租约/ACL。
	start := time.Now()
	err = rt.EnsureTaskReady(ctx, task2)
	if SandboxWiringErrorCode(err) != sandbox.RepoSessionCodeBusy {
		t.Fatalf("second EnsureTaskReady err=%v code=%q want %s", err, SandboxWiringErrorCode(err), sandbox.RepoSessionCodeBusy)
	}
	if !strings.Contains(err.Error(), task1.ID) {
		t.Fatalf("busy error must name holder task %s: %v", task1.ID, err)
	}
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond {
		t.Fatalf("second session did not queue for timeout: elapsed=%s", elapsed)
	}
	if rows := mustRowsForTask(t, store, task2.ID); len(rows) != 0 {
		t.Fatalf("busy second task got lease rows: %+v", rows)
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(task2.ID, 1)) {
		t.Fatalf("busy second task got ACL principal: %+v", backend.Entries())
	}

	// 终态清理链路（runner failTask → finalize → CleanupTask）释放同仓锁。
	runner.failTask(task1.ID, "boom")
	got1, _ := store.Get(task1.ID)
	if got1 == nil || got1.Status != model.TaskFailed {
		t.Fatalf("task1 status=%v want failed", got1)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("lock not released after terminal cleanup: holder=%+v err=%v", holder, err)
	}
	// 锁释放后宿主 git 写恢复，第二会话可成功物化。
	if _, err := runGit(ctx, repo, "branch", "probe-active"); err != nil {
		t.Fatalf("host git write still blocked after release: %v", err)
	}
	if !localBranchRefExists(ctx, repo, "probe-active") {
		t.Fatal("host git write after release did not create branch")
	}
	if err := rt.EnsureTaskReady(ctx, task2); err != nil {
		t.Fatalf("EnsureTaskReady task2 after task1 cleanup: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != task2.ID {
		t.Fatalf("task2 should hold lock: holder=%+v err=%v", holder, err)
	}
	if err := rt.CleanupTask(task2); err != nil {
		t.Fatalf("CleanupTask task2: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("lock not released after task2 cleanup: holder=%+v err=%v", holder, err)
	}
}
