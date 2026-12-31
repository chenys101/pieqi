package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/zap"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// 缺陷 2：新实例启动对账识别并回收旧实例遗留的终态（failed/completed/cancelled）
// 沙箱任务 worktree/分支与私有根；运行中/等待审批任务不受影响。
func TestStartupReconcile_ReclaimsTerminalSandboxTaskWorktreesAndKeepsActive(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	repo := initRepo(t, t.TempDir(), "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(t.TempDir(), "wt"))
	project := &model.Project{ID: "p-startup", RepoPath: repo}
	ctx := context.Background()

	type fixture struct {
		id         string
		status     model.TaskStatus
		decision   *model.Decision
		worktree   string
		privateDir string
		terminal   bool
	}
	mk := func(id string, status model.TaskStatus, decision *model.Decision, terminal bool) fixture {
		wt, err := wm.Create(ctx, project, id)
		if err != nil {
			t.Fatalf("create worktree %s: %v", id, err)
		}
		priv := sandbox.TaskPrivateRoot(dataRoot, id, 1)
		if err := os.MkdirAll(filepath.Join(priv, "tmp"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Create(&model.Task{
			ID: id, LogicalTaskID: id, ProjectID: "p-startup", ProjectPath: repo,
			WorktreePath: wt, Worktree: true, Prompt: "p", Agent: agent.AgentClaude,
			SandboxMode: model.SandboxModeSandbox, Status: status, Attempt: 1,
			CurrentDecision: decision,
		}); err != nil {
			t.Fatalf("create task %s: %v", id, err)
		}
		return fixture{id: id, status: status, decision: decision, worktree: wt, privateDir: priv, terminal: terminal}
	}

	fixtures := []fixture{
		mk("task-failed", model.TaskFailed, nil, true),
		mk("task-completed", model.TaskCompleted, nil, true),
		mk("task-cancelled", model.TaskCancelled, nil, true),
		mk("task-running", model.TaskRunning, nil, false),
		mk("task-waiting", model.TaskWaitingInput, &model.Decision{ID: "req-1", Kind: model.DecisionKindApproval}, false),
	}

	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
	if err != nil {
		t.Fatalf("assemble runtime: %v", err)
	}
	defer rt.Close()
	runner := NewTaskRunner(zap.NewNop(), store, wm, NewEventBus(), NewHookService(time.Second), "",
		"bypassPermissions", true, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	rt.AttachTaskRunner(runner) // 启动对账入口（后台异步）
	runner.sandboxStartupReconcileWG.Wait()

	for _, f := range fixtures {
		_, statErr := os.Stat(f.worktree)
		branchExistsNow := localBranchRefExists(ctx, repo, TaskWorktreeBranch(f.id))
		_, privErr := os.Stat(f.privateDir)
		if f.terminal {
			if !os.IsNotExist(statErr) {
				t.Fatalf("terminal task %s worktree not reclaimed: %v", f.id, statErr)
			}
			if branchExistsNow {
				t.Fatalf("terminal task %s branch not reclaimed", f.id)
			}
			if !os.IsNotExist(privErr) {
				t.Fatalf("terminal task %s private root not reclaimed: %v", f.id, privErr)
			}
			continue
		}
		if statErr != nil {
			t.Fatalf("non-terminal task %s worktree removed: %v", f.id, statErr)
		}
		if !branchExistsNow {
			t.Fatalf("non-terminal task %s branch removed", f.id)
		}
		if privErr != nil {
			t.Fatalf("non-terminal task %s private root removed: %v", f.id, privErr)
		}
	}
}

// 缺陷 2 重试：启动对账被同仓活跃会话锁阻塞时不丢任务，锁释放后 idle reaper tick
// 重试成功清理（不削弱宿主 git 写门禁）。
func TestStartupReconcile_RetriesTerminalWorktreeAfterLockRelease(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })

	repo := initRepo(t, t.TempDir(), "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(t.TempDir(), "wt"))
	project := &model.Project{ID: "p-retry", RepoPath: repo}
	ctx := context.Background()
	const taskID = "task-terminal-retry"
	wt, err := wm.Create(ctx, project, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(&model.Task{
		ID: taskID, LogicalTaskID: taskID, ProjectID: "p-retry", ProjectPath: repo,
		WorktreePath: wt, Worktree: true, Prompt: "p", Agent: agent.AgentClaude,
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskFailed, Attempt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	active := &model.Task{
		ID: "active-retry", ProjectID: "p-retry", ProjectPath: repo, WorktreePath: repo,
		Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	if _, err := rt.acquireRepoSessionLock(ctx, active); err != nil {
		t.Fatalf("acquire active lock: %v", err)
	}
	runner := NewTaskRunner(zap.NewNop(), store, wm, NewEventBus(), NewHookService(time.Second), "",
		"bypassPermissions", true, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	rt.AttachTaskRunner(runner)
	runner.sandboxStartupReconcileWG.Wait()
	if _, statErr := os.Stat(wt); statErr != nil {
		t.Fatalf("worktree must remain while startup cleanup blocked by active lock: %v", statErr)
	}

	rt.ReleaseTaskRepoSessionLock(active.ID)
	runner.ReapIdleSandboxTasks(time.Now())
	if _, statErr := os.Stat(wt); !os.IsNotExist(statErr) {
		t.Fatalf("worktree not reclaimed on retry after lock release: %v", statErr)
	}
	if localBranchRefExists(ctx, repo, TaskWorktreeBranch(taskID)) {
		t.Fatal("branch not reclaimed on retry after lock release")
	}
}

// 2026-12-31：git 侧已注销（目录内无 .git）但磁盘仍非空的终态任务 worktree 残留，
// 启动对账按受管路径边界递归清理并视为成功，不再永久卡在重试集合里。
func TestStartupReconcile_RemovesOrphanNonEmptyWorktreeDir(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	repo := initRepo(t, t.TempDir(), "main")
	wm := NewWorktreeManager(zap.NewNop(), "") // 默认 <repo>.worktrees/<taskID>
	project := &model.Project{ID: "p-orphan", RepoPath: repo}
	ctx := context.Background()
	const taskID = "task-orphan-nonempty"
	wt, err := wm.Create(ctx, project, taskID)
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	// 模拟线上 21 个失败目录的状态：git 已注销（.git 入口消失），磁盘仍有非空内容。
	if err := os.Remove(filepath.Join(wt, ".git")); err != nil {
		t.Fatalf("remove .git file: %v", err)
	}
	// 与线上一致：git worktree 注册表里也已没有该 worktree（.git 入口消失后 prune 掉）。
	mustGit(t, repo, "worktree", "prune")
	leftover := filepath.Join(wt, "leftover.txt")
	if err := os.WriteFile(leftover, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(&model.Task{
		ID: taskID, LogicalTaskID: taskID, ProjectID: "p-orphan", ProjectPath: repo,
		WorktreePath: wt, Worktree: true, Prompt: "p", Agent: agent.AgentClaude,
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskFailed, Attempt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
	if err != nil {
		t.Fatalf("assemble runtime: %v", err)
	}
	defer rt.Close()
	runner := NewTaskRunner(zap.NewNop(), store, wm, NewEventBus(), NewHookService(time.Second), "",
		"bypassPermissions", true, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	rt.AttachTaskRunner(runner)
	runner.sandboxStartupReconcileWG.Wait()

	if _, statErr := os.Stat(wt); !os.IsNotExist(statErr) {
		t.Fatalf("orphan non-empty worktree dir not removed: %v", statErr)
	}
	if localBranchRefExists(ctx, repo, TaskWorktreeBranch(taskID)) {
		t.Fatal("orphan task branch not reclaimed")
	}
	runner.sandboxStartupReclaimMu.Lock()
	pending := len(runner.sandboxStartupReclaimPending)
	runner.sandboxStartupReclaimMu.Unlock()
	if pending != 0 {
		t.Fatalf("orphan cleanup should not enter retry pending, got %d", pending)
	}
}

// 重试上限与退避：同仓活跃锁持续阻塞时，重试按 5m/10m 退避，最多 3 次后放弃；
// 放弃后即便锁释放也不再重试（避免对必然失败项无限刷日志/耗时）。
func TestStartupReconcile_RetryCapAndBackoff(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })

	repo := initRepo(t, t.TempDir(), "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(t.TempDir(), "wt"))
	project := &model.Project{ID: "p-cap", RepoPath: repo}
	ctx := context.Background()
	const taskID = "task-retry-cap"
	wt, err := wm.Create(ctx, project, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(&model.Task{
		ID: taskID, LogicalTaskID: taskID, ProjectID: "p-cap", ProjectPath: repo,
		WorktreePath: wt, Worktree: true, Prompt: "p", Agent: agent.AgentClaude,
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskFailed, Attempt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	active := &model.Task{
		ID: "active-cap", ProjectID: "p-cap", ProjectPath: repo, WorktreePath: repo,
		Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	if _, err := rt.acquireRepoSessionLock(ctx, active); err != nil {
		t.Fatalf("acquire active lock: %v", err)
	}
	runner := NewTaskRunner(zap.NewNop(), store, wm, NewEventBus(), NewHookService(time.Second), "",
		"bypassPermissions", true, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	rt.AttachTaskRunner(runner)
	runner.sandboxStartupReconcileWG.Wait()

	state := func() (count, attempts int) {
		runner.sandboxStartupReclaimMu.Lock()
		defer runner.sandboxStartupReclaimMu.Unlock()
		if e, ok := runner.sandboxStartupReclaimPending[taskID]; ok {
			return len(runner.sandboxStartupReclaimPending), e.attempts
		}
		return len(runner.sandboxStartupReclaimPending), -1
	}
	if c, a := state(); c != 1 || a != 0 {
		t.Fatalf("after startup reconcile want pending=1 attempts=0, got %d/%d", c, a)
	}
	t0 := time.Now()
	runner.retryStartupSandboxReclaimAt(t0) // 首次重试（仍被锁拒绝）→ attempts=1, nextAt=t0+5m
	if c, a := state(); c != 1 || a != 1 {
		t.Fatalf("after 1st retry want pending=1 attempts=1, got %d/%d", c, a)
	}
	runner.retryStartupSandboxReclaimAt(t0.Add(time.Minute)) // 退避期内跳过
	if c, a := state(); c != 1 || a != 1 {
		t.Fatalf("within backoff retry should be skipped, got %d/%d", c, a)
	}
	runner.retryStartupSandboxReclaimAt(t0.Add(6 * time.Minute)) // 第 2 次 → attempts=2, nextAt=+10m
	if c, a := state(); c != 1 || a != 2 {
		t.Fatalf("after 2nd retry want pending=1 attempts=2, got %d/%d", c, a)
	}
	runner.retryStartupSandboxReclaimAt(t0.Add(17 * time.Minute)) // 第 3 次 → 达上限放弃
	if c, a := state(); c != 0 || a != -1 {
		t.Fatalf("after 3rd retry want pending=0, got %d/%d", c, a)
	}
	// 放弃后锁释放也不再重试：worktree 保持原样。
	rt.ReleaseTaskRepoSessionLock(active.ID)
	runner.retryStartupSandboxReclaimAt(t0.Add(time.Hour))
	if _, statErr := os.Stat(wt); statErr != nil {
		t.Fatalf("gave-up worktree should remain untouched: %v", statErr)
	}
}
