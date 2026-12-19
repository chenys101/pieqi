package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

func TestGitArgsMutateRepo_Classifier(t *testing.T) {
	read := [][]string{
		{"status", "--porcelain"},
		{"rev-parse", "HEAD"},
		{"diff"},
		{"worktree", "list", "--porcelain"},
		{"branch", "--show-current"},
		{"branch", "-l"},
		{"branch", "-l", "feat*"},
		{"branch", "-a"},
		{"branch", "-r"},
		{"branch", "-v"},
		{"branch", "--contains", "main"},
		{"branch", "--merged", "main"},
		{"branch", "--sort=-committerdate"},
		{"branch"},
		{"symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"},
		{"show-ref", "--verify", "--quiet", "refs/heads/main"},
		{"for-each-ref", "--format=%(refname)", "refs/heads/task/"},
		{"config", "--get", "user.name"},
		{"config", "user.name"},
		{"config", "--list"},
		{"config", "--bool", "core.bare"},
		{"config", "--global", "user.name"},
		{"config", "--file", "f", "user.name"},
		{"symbolic-ref", "--short", "HEAD"},
		{"symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"},
		{"remote", "-v"},
		{"remote"},
		{"stash", "list"},
		{"tag", "-l", "v*"},
		{"tag", "--list"},
		{"tag", "-l", "--", "v*"},
		{"tag"},
		{"reflog"},
		{"stash", "list"},
		{"stash", "show"},
		{"stash", "list", "-n", "5"},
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
		{"branch", "--set-upstream-to=origin/main"},
		{"branch", "--unset-upstream"},
		{"branch", "--edit-description"},
		{"branch", "-u", "origin/main"},
		{"branch", "-v", "newbranch"},
		{"branch", "--verbose", "newbranch"},
		{"branch", "-vv", "newbranch"},
		{"branch", "--no-color", "newbranch"},
		{"branch", "--color", "newbranch"},
		{"branch", "--no-abbrev", "newbranch"},
		{"branch", "--abbrev", "newbranch"},
		{"branch", "-i", "newbranch"},
		{"branch", "--ignore-case", "newbranch"},
		{"branch", "--omit-empty", "newbranch"},
		{"branch", "--no-column", "newbranch"},
		{"branch", "--sort=-committerdate", "newbranch"},
		{"branch", "--format=%(refname)", "newbranch"},
		{"branch", "-a", "newbranch"},
		{"branch", "--show-current", "newbranch"},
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
		{"symbolic-ref", "-d", "refs/heads/x"},
		{"symbolic-ref", "--delete", "refs/heads/x"},
		{"config", "user.name", "x"},
		{"config", "--edit"},
		{"config", "-e"},
		{"config", "--unset", "user.name"},
		{"config", "edit"},
		{"config", "--file", "f", "edit"},
		{"config", "--edi"},
		{"config", "--unset-a", "user.name"},
		{"config", "--remove-s", "core"},
		{"symbolic-ref", "--del", "refs/heads/x"},
		{"symbolic-ref", "-dq", "refs/heads/x"},
		{"tag", "-d", "v1"},
		{"remote", "prune", "origin"},
		{"remote", "add", "origin", "u"},
		{"tag", "v1"},
		{"stash", "push"},
		{"stash", "list -x"},
		{"branch", "--contains", "-l", "newbranch"},
		{"branch", "--merged", "-l", "newbranch"},
		{"branch", "--sort", "--list", "newbranch"},
		{"branch", "--format", "--list", "newbranch"},
		{"branch", "--sort", "-l", "newbranch"},
		{"branch", "--format", "-l", "newbranch"},
		{"reflog", "expire", "--all"},
		{"stash"},
		{"stash", "-u"},
		{"stash", "-m", "list"},
		{"stash", "--message", "show"},
		{"merge-tree", "main", "feature"},
		{"merge-tree", "--write-tree", "main", "feature"},
		{"merge-tree", "--write-tree=main", "feature"},
		{"merge-tree", "--write-tre", "main", "feature"},
		{"merge-tree", "--write", "main", "feature"},
		{"merge-tree", "--stdin"},
		{"merge-tree", "--std", "HEAD"},
		{"merge-tree", "--stdi", "HEAD"},
		{"merge-tree", "--trivial-merge", "a", "b", "c"},
		{"tag", "--", "-l", "HEAD"},
		{"tag", "--", "--list", "HEAD"},
		{"tag", "-d", "--", "-l"},
		{"show", "--output=out.txt", "HEAD"},
		{"diff", "--output", "out.txt"},
		{"log", "--output=out.txt"},
		{"cat-file", "--filters", "HEAD:file"},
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

	// 2.4：终态只回 idle，同仓锁与资源保留；第二会话仍 busy/宿主 git 写仍被拦。
	runner.failTask(task1.ID, "boom")
	got1, _ := store.Get(task1.ID)
	if got1 == nil || got1.Status != model.TaskFailed {
		t.Fatalf("task1 status=%v want failed", got1)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != task1.ID {
		t.Fatalf("lock must stay held for idle sandbox task: holder=%+v err=%v", holder, err)
	}
	if _, err := runGit(ctx, repo, "branch", "probe-active"); sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("host git write must remain blocked while idle task retains lock: %v", err)
	}
	if err := runner.DestroySandboxTask(task1.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("Destroy task1: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("lock not released after destroy: holder=%+v err=%v", holder, err)
	}
	// 锁释放后宿主 git 写恢复，第二会话可成功物化。
	if _, err := runGit(ctx, repo, "branch", "probe-active"); err != nil {
		t.Fatalf("host git write still blocked after release: %v", err)
	}
	if !localBranchRefExists(ctx, repo, "probe-active") {
		t.Fatal("host git write after release did not create branch")
	}
	if err := rt.EnsureTaskReady(ctx, task2); err != nil {
		t.Fatalf("EnsureTaskReady task2 after task1 destroy: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != task2.ID {
		t.Fatalf("task2 should hold lock: holder=%+v err=%v", holder, err)
	}
	if err := runner.DestroySandboxTask(task2.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("Destroy task2: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("lock not released after task2 destroy: holder=%+v err=%v", holder, err)
	}
}

func TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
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

	repo := initRepo(t, t.TempDir(), "main")
	taskA, err := store.Create(&model.Task{
		ProjectID: "p-new-wt", ProjectPath: repo, Worktree: true,
		Prompt: "pA", Agent: "claude", SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// EnsureTaskReady now takes the repo lock before worktree provisioning.
	if err := rt.EnsureTaskReady(ctx, taskA); err != nil {
		t.Fatalf("EnsureTaskReady taskA: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != taskA.ID {
		t.Fatalf("lock not held before worktree provisioning: holder=%+v err=%v", holder, err)
	}
	// Own worktree creation is allowed for the lock-holding task (no self-block).
	updatedA, err := runner.ensureTaskWorktree(ctx, taskA, &model.Project{ID: "p-new-wt", RepoPath: repo})
	if err != nil {
		t.Fatalf("owner worktree provisioning blocked by own host guard: %v", err)
	}
	if updatedA == nil || updatedA.WorktreePath == "" || !sameTestPath(updatedA.ProjectPath, repo) {
		t.Fatalf("owner worktree path wrong: %+v", updatedA)
	}
	if st, err := os.Stat(updatedA.WorktreePath); err != nil || !st.IsDir() {
		t.Fatalf("owner worktree dir missing: %v", err)
	}
	// Materialize with the same held lock succeeds (reentrant) on the new worktree.
	if err := rt.MaterializeTaskLease(ctx, updatedA); err != nil {
		t.Fatalf("MaterializeTaskLease after worktree creation: %v", err)
	}
	plan, err := rt.PlanForTask(updatedA)
	if err != nil || len(plan.Grants) != 6 {
		t.Fatalf("plan after worktree provisioning: %+v err=%v", plan, err)
	}
	gitDirA, gerr := sandbox.ResolveWorktreeGitDir(updatedA.WorktreePath)
	if gerr != nil {
		t.Fatalf("ResolveWorktreeGitDir: %v", gerr)
	}
	gotRoots := map[string]int{}
	for _, g := range plan.Grants {
		gotRoots[resolvedTestPath(g.Resource.Value)]++
	}
	if gotRoots[resolvedTestPath(updatedA.WorktreePath)] != 3 || gotRoots[resolvedTestPath(gitDirA)] != 3 {
		t.Fatalf("worktree plan roots=%v want worktree+gitdir x3", gotRoots)
	}

	// Second task needing a new worktree queues and fails with structured busy
	// before creating any worktree/lease/ACL.
	taskB, err := store.Create(&model.Task{
		ProjectID: "p-new-wt", ProjectPath: repo, Worktree: true,
		Prompt: "pB", Agent: "claude", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = rt.EnsureTaskReady(ctx, taskB)
	if SandboxWiringErrorCode(err) != sandbox.RepoSessionCodeBusy {
		t.Fatalf("second new-worktree session err=%v code=%q want %s", err, SandboxWiringErrorCode(err), sandbox.RepoSessionCodeBusy)
	}
	if !strings.Contains(err.Error(), taskA.ID) {
		t.Fatalf("busy error missing holder %s: %v", taskA.ID, err)
	}
	if time.Since(start) < 80*time.Millisecond {
		t.Fatalf("second new-worktree session did not queue: elapsed=%s", time.Since(start))
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".worktrees", taskB.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("busy second session left orphan worktree: %v", statErr)
	}
	if rows := mustRowsForTask(t, store, taskB.ID); len(rows) != 0 {
		t.Fatalf("busy second session got lease rows: %+v", rows)
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(taskB.ID, 1)) {
		t.Fatalf("busy second session got ACL principal: %+v", backend.Entries())
	}
}

func TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	badPolicy := autoLeaseTestPolicy(sandbox.DenySpec{Path: "", DenyRead: true})
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), badPolicy))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	task := makeAutoLeaseTask(t, store, work)
	errReady := rt.EnsureTaskReady(context.Background(), task)
	if errReady == nil || SandboxWiringErrorCode(errReady) == "" {
		t.Fatalf("EnsureTaskReady invalid policy err=%v want structured wiring error", errReady)
	}
	if rt.leases.CurrentRevision() != 0 || len(rt.leases.Plan().Grants) != 0 {
		t.Fatalf("failed materialize advanced lease state: rev=%d plan=%+v", rt.leases.CurrentRevision(), rt.leases.Plan())
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder != nil {
		t.Fatalf("lock leaked after EnsureTaskReady materialize failure: holder=%+v err=%v", holder, err)
	}
	// Direct MaterializeTaskLease (self-acquired lock) failure must release lock too.
	storeX, dataRootX := newWiringTestStore(t)
	workX := t.TempDir()
	rtX, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(storeX, dataRootX, sandbox.NewFakeACLBackend(), badPolicy))
	if err != nil {
		t.Fatal(err)
	}
	defer rtX.Close()
	taskX := makeAutoLeaseTask(t, storeX, workX)
	if err := rtX.MaterializeTaskLease(context.Background(), taskX); err == nil {
		t.Fatal("direct MaterializeTaskLease invalid policy must fail")
	}
	if holder, err := sandbox.RepoSessionActive(dataRootX, workX); err != nil || holder != nil {
		t.Fatalf("lock leaked after direct MaterializeTaskLease failure: holder=%+v err=%v", holder, err)
	}

	store2, dataRoot2 := newWiringTestStore(t)
	work2 := t.TempDir()
	rt2, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store2, dataRoot2, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy()))
	if err != nil {
		t.Fatal(err)
	}
	task2 := makeAutoLeaseTask(t, store2, work2)
	if err := rt2.EnsureTaskReady(context.Background(), task2); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot2, work2); err != nil || holder == nil || holder.TaskID != task2.ID {
		t.Fatalf("lock not held before Close: holder=%+v err=%v", holder, err)
	}
	if err := rt2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot2, work2); err != nil || holder != nil {
		t.Fatalf("Close leaked lock: holder=%+v err=%v", holder, err)
	}
}

func TestSandboxRepoSessionLock_ReleaseTaskDirectional(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	workA, workB := t.TempDir(), t.TempDir()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy()))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	taskA := makeAutoLeaseTask(t, store, workA)
	taskB := makeAutoLeaseTask(t, store, workB)
	ctx := context.Background()
	if err := rt.EnsureTaskReady(ctx, taskA); err != nil {
		t.Fatalf("EnsureTaskReady A: %v", err)
	}
	if err := rt.EnsureTaskReady(ctx, taskB); err != nil {
		t.Fatalf("EnsureTaskReady B: %v", err)
	}
	rt.ReleaseTaskRepoSessionLock(taskA.ID)
	if holder, err := sandbox.RepoSessionActive(dataRoot, workA); err != nil || holder != nil {
		t.Fatalf("taskA lock not released: holder=%+v err=%v", holder, err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, workB); err != nil || holder == nil || holder.TaskID != taskB.ID {
		t.Fatalf("taskB lock affected by taskA release: holder=%+v err=%v", holder, err)
	}
	if err := rt.CleanupTask(taskB); err != nil {
		t.Fatal(err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, workB); err != nil || holder != nil {
		t.Fatalf("taskB lock not released on cleanup: holder=%+v err=%v", holder, err)
	}
	if err := rt.CleanupTask(taskA); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })
	repo := initRepo(t, t.TempDir(), "main")
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy()))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	task, err := store.Create(&model.Task{
		ProjectID: "p-clean-order", ProjectPath: repo, Worktree: true,
		Prompt: "p", Agent: "claude", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(repo, ".worktrees", task.ID)
	mustGit(t, repo, "worktree", "add", "-b", "task/"+task.ID, wt, "main")
	gitDir, gerr := sandbox.ResolveWorktreeGitDir(wt)
	if gerr != nil {
		t.Fatalf("ResolveWorktreeGitDir: %v", gerr)
	}
	updated, err := store.Update(task.ID, func(x *model.Task) bool {
		x.WorktreePath = wt
		x.Status = model.TaskRunning
		return true
	})
	if err != nil || updated == nil {
		t.Fatalf("update task: %v", err)
	}
	task = updated
	rec := &cleanupOrderRecorder{}
	mgr := newOrderRecordingRunner(rec)
	mgr.registerAdapter(task.ID, rec)
	wm := NewWorktreeManager(zap.NewNop(), "")
	runner := NewTaskRunner(zap.NewNop(), store, wm, NewEventBus(), NewHookService(time.Second), "",
		"bypassPermissions", true, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetAgentManager(mgr, true, 0)
	rt.AttachTaskRunner(runner)
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != task.ID {
		t.Fatalf("lock not held before Cancel: holder=%+v err=%v", holder, err)
	}
	if err := runner.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	// 2.4：取消只取消当前轮并保留会话/锁/worktree/资源；不关闭会话、不销毁。
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != task.ID {
		t.Fatalf("lock must stay held after cancel (idle retained): holder=%+v err=%v", holder, err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree must be retained on cancel: %v", err)
	}
	if rec.count("adapter_close_done") != 0 {
		t.Fatalf("cancel closed adapter before destroy: %v", rec.list())
	}
	plan := rt.leases.Plan()
	if len(plan.Grants) != 6 {
		t.Fatalf("cancel revoked lease before destroy: %+v", plan)
	}
	hasGitDir := false
	for _, g := range plan.Grants {
		if g.Operation == sandbox.OperationWrite && resolvedTestPath(g.Resource.Value) == resolvedTestPath(gitDir) {
			hasGitDir = true
		}
	}
	if !hasGitDir {
		t.Fatalf("worktree lease plan missing gitdir %q: %+v", gitDir, plan.Grants)
	}
	// 显式删除销毁：Close/确认退出 → 释放锁 → cleanup → worktree/branch 清理。
	runner.CloseAgentSession(task.ID)
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("lock not released on destroy: holder=%+v err=%v", holder, err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree not cleaned on destroy (lock must release before host git worktree remove): %v", err)
	}
	if localBranchRefExists(context.Background(), repo, "task/"+task.ID) {
		t.Fatal("task branch not removed by worktree cleanup")
	}
	if rec.count("adapter_close_done") != 1 {
		t.Fatalf("adapter close not observed on destroy: %v", rec.list())
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("lease/ACL not cleaned on destroy: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
}

func TestHostGitGuard_AllowsOnlyHolderTaskContext(t *testing.T) {
	requireGit(t)
	dataRoot := t.TempDir()
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })
	repo := initRepo(t, t.TempDir(), "main")
	set := sandbox.NewRepoSessionLockSet(dataRoot)
	ctx := context.Background()
	l, err := set.Acquire(ctx, repo, "task-owner", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "branch", "blocked-a"); sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("host git write without context err=%v want %s", err, sandbox.RepoSessionCodeHostGitBlocked)
	}
	if _, err := runGit(withHostGitAllowedTask(ctx, "other-task"), repo, "branch", "blocked-b"); sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("other task context bypassed host guard: %v", err)
	}
	if _, err := runGit(withHostGitAllowedTask(ctx, "task-owner"), repo, "branch", "owner-branch"); err != nil {
		t.Fatalf("holder task context should allow own provisioning: %v", err)
	}
	if !localBranchRefExists(ctx, repo, "owner-branch") {
		t.Fatal("owner provisioning branch missing")
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "branch", "after-release"); err != nil {
		t.Fatalf("host git write after release failed: %v", err)
	}
}

func TestSandboxRepoSessionLock_CoreContextErrorsNotBusy(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := autoLeaseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
	opts.RepoSessionLockTimeout = 5 * time.Second
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	task1 := makeAutoLeaseTask(t, store, work)
	if err := rt.EnsureTaskReady(context.Background(), task1); err != nil {
		t.Fatalf("EnsureTaskReady task1: %v", err)
	}
	task2 := makeAutoLeaseTask(t, store, work)

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	err = rt.EnsureTaskReady(ctx, task2)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ctx deadline EnsureTaskReady err=%v want errors.Is DeadlineExceeded", err)
	}
	if code := SandboxWiringErrorCode(err); code == sandbox.RepoSessionCodeBusy || code != SandboxWiringCodeRepoSessionTimeout {
		t.Fatalf("ctx deadline code=%q want %q (not busy)", code, SandboxWiringCodeRepoSessionTimeout)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	_, lerr := rt.acquireRepoSessionLock(ctx2, task2)
	if !errors.Is(lerr, context.Canceled) {
		t.Fatalf("canceled ctx acquire err=%v want errors.Is Canceled", lerr)
	}
	if code := SandboxWiringErrorCode(lerr); code == sandbox.RepoSessionCodeBusy || code != SandboxWiringCodeRepoSessionCanceled {
		t.Fatalf("canceled ctx code=%q want %q (not busy)", code, SandboxWiringCodeRepoSessionCanceled)
	}
	if err := rt.CleanupTask(task1); err != nil {
		t.Fatal(err)
	}
}
