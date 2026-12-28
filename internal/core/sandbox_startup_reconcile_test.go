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
	rt.AttachTaskRunner(runner) // 启动对账入口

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
