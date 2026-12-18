package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

func newLifecycleACPRunner(t *testing.T, store *TaskStore, rt *SandboxRuntime, fake *fakeAgentRunner) *TaskRunner {
	t.Helper()
	runner := NewTaskRunner(zap.NewNop(), store, NewWorktreeManager(zap.NewNop(), t.TempDir()), NewEventBus(),
		NewHookService(time.Second), "", "bypassPermissions", false, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	runner.SetAgentManager(fake, true, 0)
	rt.AttachTaskRunner(runner)
	return runner
}

func backendCallOpsSince(b *sandbox.FakeACLBackend, n int) []string {
	calls := b.Calls()
	if n >= len(calls) {
		return nil
	}
	out := make([]string, 0, len(calls)-n)
	for _, c := range calls[n:] {
		out = append(out, c.Op)
	}
	return out
}

func TestSandboxLifecycle_TerminalRetainsAndACPResumeReusesWithoutRegrant(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	repo := initRepo(t, t.TempDir(), "main")
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	fake := newFakeAgentRunner(fakeScript{deltaText: "ok"}, false)
	runner := newLifecycleACPRunner(t, store, rt, fake)

	task, err := store.Create(&model.Task{
		ProjectID: "p-lifecycle-reuse", ProjectPath: repo, WorktreePath: repo,
		Prompt: "first", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.Start(context.Background(), task)
	waitFor(t, 3*time.Second, "first turn completed idle", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCompleted &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	if fake.openCount() != 1 {
		t.Fatalf("open calls after first turn=%d want 1", fake.openCount())
	}
	adapter := fake.Adapter(task.ID)
	if adapter == nil {
		t.Fatal("completed sandbox turn closed agent session; idle must retain ACP session")
	}
	sessID := fake.SessionID(task.ID)
	planBefore, err := rt.PlanForTask(task)
	if err != nil || len(planBefore.Grants) != 3 {
		t.Fatalf("plan after terminal=%+v err=%v", planBefore, err)
	}
	revBefore := planBefore.Revision
	callsBefore := len(backend.Calls())
	entriesBefore := len(backend.Entries())
	secretsBefore := len(rt.secrets.Snapshot())
	if !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		!rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("terminal dropped ACL/secret: entries=%+v", backend.Entries())
	}

	// 已物化任务重复 Materialize/Ensure 走幂等快路径：不再发任何 Grant/Deny/ACL 调用。
	cur, _ := store.Get(task.ID)
	if err := rt.EnsureTaskReady(context.Background(), cur); err != nil {
		t.Fatalf("EnsureTaskReady idle: %v", err)
	}
	if err := rt.MaterializeTaskLease(context.Background(), cur); err != nil {
		t.Fatalf("MaterializeTaskLease idle: %v", err)
	}
	if ops := backendCallOpsSince(backend, callsBefore); len(ops) != 0 {
		t.Fatalf("idle reuse re-issued ACL/secret backend calls: %v", ops)
	}

	// 续问复用同一会话与租约：不 Open/spawn，不重新授权。
	if err := runner.Resume(task.ID, "follow up", ""); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, 3*time.Second, "second turn completed idle", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCompleted &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle) &&
			fake.runCount() >= 2
	})
	if fake.openCount() != 1 {
		t.Fatalf("reuse reopened agent session: open calls=%d want 1", fake.openCount())
	}
	if fake.SessionID(task.ID) != sessID {
		t.Fatalf("reuse changed session id: got %q want %q", fake.SessionID(task.ID), sessID)
	}
	if a := fake.Adapter(task.ID); a == nil || a != adapter {
		t.Fatalf("reuse replaced/closed retained adapter: got=%p want=%p", a, adapter)
	}
	if got := fake.lastPrompt(); got != "follow up" {
		t.Fatalf("second turn prompt=%q want follow up", got)
	}
	if ops := backendCallOpsSince(backend, callsBefore); len(ops) != 0 {
		t.Fatalf("resume re-issued ACL/secret backend calls: %v", ops)
	}
	if got := len(backend.Entries()); got != entriesBefore {
		t.Fatalf("entries changed on resume: got=%d want=%d", got, entriesBefore)
	}
	if got := len(rt.secrets.Snapshot()); got != secretsBefore {
		t.Fatalf("secrets changed on resume: got=%d want=%d", got, secretsBefore)
	}
	planAfter, err := rt.PlanForTask(task)
	if err != nil || planAfter.Revision != revBefore || len(planAfter.Grants) != 3 {
		t.Fatalf("resume regenerated lease plan: before rev=%d after=%+v err=%v", revBefore, planAfter, err)
	}
	if fake.Adapter(task.ID) == nil {
		t.Fatal("adapter should remain alive after reuse")
	}

	// 显式销毁才 Close + 清理。
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	if fake.Adapter(task.ID) != nil {
		t.Fatal("destroy did not close agent session")
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("destroy cleanup incomplete: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
}

func TestSandboxLifecycle_CancelThenResumeReusesSandbox(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	repo := initRepo(t, t.TempDir(), "main")
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	fake := newFakeAgentRunner(fakeScript{block: true}, false)
	runner := newLifecycleACPRunner(t, store, rt, fake)

	task, err := store.Create(&model.Task{
		ProjectID: "p-lifecycle-cancel", ProjectPath: repo, WorktreePath: repo,
		Prompt: "blocked", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.Start(context.Background(), task)
	a := waitACPAdapter(t, fake, task.ID)
	select {
	case <-a.sendPromptStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first turn prompt did not start")
	}
	plan1, err := rt.PlanForTask(task)
	if err != nil || len(plan1.Grants) != 3 {
		t.Fatalf("plan before cancel=%+v err=%v", plan1, err)
	}
	callsBefore := len(backend.Calls())

	if err := runner.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitFor(t, 2*time.Second, "cancelled idle with retained session", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCancelled &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	if fake.Adapter(task.ID) == nil {
		t.Fatal("cancel closed sandbox session (must retain idle for reuse)")
	}
	if len(rt.leases.Plan().Grants) != 3 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("cancel dropped sandbox resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}

	// 取消后直接续问：复用会话与已物化资源，不重新 Open/授权。
	if err := runner.Resume(task.ID, "resume after cancel", ""); err != nil {
		t.Fatalf("Resume after cancel: %v", err)
	}
	waitFor(t, 3*time.Second, "resumed turn running on retained adapter", func() bool {
		a2 := fake.adapter(task.ID)
		return fake.runCount() >= 2 && a2 != nil && a2.promptCount() >= 2
	})
	if fake.openCount() != 1 {
		t.Fatalf("resume after cancel reopened session: opens=%d want 1", fake.openCount())
	}
	if fake.lastPrompt() != "resume after cancel" {
		t.Fatalf("resume prompt=%q", fake.lastPrompt())
	}
	if ops := backendCallOpsSince(backend, callsBefore); len(ops) != 0 {
		t.Fatalf("resume after cancel re-issued ACL/secret calls: %v", ops)
	}
	if err := runner.Cancel(task.ID); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
	waitFor(t, 2*time.Second, "second cancel idle", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCancelled &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	if fake.Adapter(task.ID) != nil || len(rt.leases.Plan().Grants) != 0 {
		t.Fatalf("destroy incomplete: adapter=%v plan=%+v", fake.Adapter(task.ID), rt.leases.Plan())
	}
}

func TestSandboxLifecycle_CancelSettleTimeoutStateMachine(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	tr.ConfigureSandboxLifecycle(time.Minute, 150*time.Millisecond)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)
	// 模拟进行中的一轮（turnDone 未关闭）：取消应进入 settling 等待有界超时后强制关会话。
	tr.beginSandboxTurn(task)

	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- tr.Cancel(task.ID) }()
	waitFor(t, 2*time.Second, "cancel enters settling", func() bool {
		return tr.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseSettling)
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Cancel did not return after configured settle timeout")
	}
	elapsed := time.Since(start)
	if elapsed < 120*time.Millisecond {
		t.Fatalf("cancel settle did not wait configured timeout: elapsed=%s", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cancel settle not bounded: elapsed=%s", elapsed)
	}
	// 超时后强制关会话解开挂起，但保留沙箱资源（不清理）。
	if mgr.closeCount() != 1 {
		t.Fatalf("force close count=%d want 1 after settle timeout", mgr.closeCount())
	}
	if rec.count("cleanup") != 0 {
		t.Fatalf("cancel settle timeout cleaned resources: %v", rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("phase after settle timeout=%q want idle", ph)
	}
	tr.endSandboxTurn(task) // cleanup test state
}

func TestSandboxLifecycle_IdleTTLDestroyAndRebuildNextAttempt(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	work1, work2 := t.TempDir(), t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec))
	opts.SandboxIdleTTL = time.Hour
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)

	task := makeAutoLeaseTask(t, store, work1)
	if _, err := store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	runner.failTask(task.ID, "boom")
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("failed terminal phase=%q want idle", ph)
	}
	// 空闲未满 TTL：不销毁。
	if n := runner.ReapIdleSandboxTasks(time.Now().Add(30 * time.Minute)); n != 0 {
		t.Fatalf("reaped %d before idle TTL", n)
	}
	if len(rt.leases.Plan().Grants) != 3 {
		t.Fatalf("pre-TTL lease revoked: %+v", rt.leases.Plan())
	}
	// 超过 TTL：销毁会话/资源/锁/attempt（清理顺序走 0.1）。
	if n := runner.ReapIdleSandboxTasks(time.Now().Add(2 * time.Hour)); n != 1 {
		t.Fatalf("reaped=%d want 1 at idle TTL", n)
	}
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseDestroyed) {
		t.Fatalf("TTL destroy phase=%q want destroyed", ph)
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("TTL destroy left resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatal("TTL destroy did not retire old attempt")
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work1); err != nil || holder != nil {
		t.Fatalf("TTL destroy leaked repo session lock: holder=%+v err=%v", holder, err)
	}
	// TTL 销毁后重建：Attempt+1（新 worktree/新 lease/新 principal）可干净物化。
	res, err := CreateNextAttempt(context.Background(), store, nil, task.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("CreateNextAttempt after TTL destroy: %v", err)
	}
	next := res.Task
	if next == nil || next.Attempt != 2 || next.ID == task.ID {
		t.Fatalf("next attempt identity=%+v", next)
	}
	updated, err := store.Update(next.ID, func(x *model.Task) bool {
		x.WorktreePath = work2
		x.Status = model.TaskRunning
		return true
	})
	if err != nil || updated == nil {
		t.Fatalf("update next worktree: %v", err)
	}
	next = updated
	if err := rt.EnsureTaskReady(context.Background(), next); err != nil {
		t.Fatalf("EnsureTaskReady rebuilt attempt: %v", err)
	}
	plan, err := rt.PlanForTask(next)
	if err != nil || len(plan.Grants) != 3 {
		t.Fatalf("rebuilt plan=%+v err=%v", plan, err)
	}
	for _, g := range plan.Grants {
		if g.TaskID != next.ID || g.Attempt != 2 || !sameTestPath(g.Resource.Value, work2) {
			t.Fatalf("rebuilt grant wrong: %+v", g)
		}
	}
	if !backend.HasPrincipal(sandbox.AttemptPrincipal(next.ID, 2)) ||
		!rt.secrets.HasHolder(sandbox.SecretHolder(next.ID, 2)) {
		t.Fatalf("rebuilt resources missing: entries=%+v", backend.Entries())
	}
	if err := runner.DestroySandboxTask(next.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy rebuilt attempt: %v", err)
	}
}

func TestSandboxLifecycle_EnvProviderInvalidDestroyOnResume(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)

	task := makeAutoLeaseTask(t, store, work)
	if _, err := store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	runner.failTask(task.ID, "initial fail")
	if len(rt.leases.Plan().Grants) != 3 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("precondition failed/idle retained resources missing")
	}
	// 环境失效：provider 不可用，后续启动门失败 -> 销毁保留资源（fail-closed，不泄漏 grant/锁）。
	rt.mu.Lock()
	rt.provider = nil
	rt.mu.Unlock()
	cur, _ := store.Get(task.ID)
	runner.run(context.Background(), cur, "")
	if got, _ := store.Get(task.ID); got == nil || got.Status != model.TaskFailed {
		t.Fatalf("status=%v want failed", got)
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("env-invalid destroy leaked resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseDestroyed) {
		t.Fatalf("env-invalid phase=%q want destroyed", ph)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder != nil {
		t.Fatalf("env-invalid destroy leaked repo lock: holder=%+v err=%v", holder, err)
	}
}

func TestSandboxLifecycle_ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })
	repo := initRepo(t, t.TempDir(), "main")
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := NewTaskRunner(zap.NewNop(), store, NewWorktreeManager(zap.NewNop(), ""), NewEventBus(),
		NewHookService(time.Second), "", "bypassPermissions", true, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	rt.AttachTaskRunner(runner)

	task, err := store.Create(&model.Task{
		ProjectID: "p-lifecycle-delete", ProjectPath: repo, Worktree: true,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(repo, ".worktrees", task.ID)
	mustGit(t, repo, "worktree", "add", "-b", "task/"+task.ID, wt, "main")
	updated, err := store.Update(task.ID, func(x *model.Task) bool {
		x.WorktreePath = wt
		x.Status = model.TaskRunning
		return true
	})
	if err != nil || updated == nil {
		t.Fatalf("update task: %v", err)
	}
	task = updated
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	root := sandbox.TaskPrivateRoot(dataRoot, task.ID, 1)
	auth := filepath.Join(root, "home", "auth-copy")
	if err := os.MkdirAll(filepath.Dir(auth), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte("copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 显式删除入口：CloseAgentSession(delete) 触发销毁（不仅关会话）。
	runner.CloseAgentSession(task.ID)
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseDestroyed) {
		t.Fatalf("explicit delete phase=%q want destroyed", ph)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("delete leaked repo lock: holder=%+v err=%v", holder, err)
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("delete cleanup incomplete: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatal("delete did not retire attempt")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("delete left private root (auth copy): %v", err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("delete left worktree: %v", err)
	}
	if localBranchRefExists(context.Background(), repo, "task/"+task.ID) {
		t.Fatal("delete left task branch")
	}
	// 幂等重复销毁不报错/不复活资源。
	runner.CloseAgentSession(task.ID)
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("repeat delete resurrected resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
}

func TestSandboxLifecycle_ACPSessionReaperClosesThenDestroys(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	work := initRepo(t, t.TempDir(), "main")
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	fake := newFakeAgentRunner(fakeScript{deltaText: "ok"}, false)
	runner := newLifecycleACPRunner(t, store, rt, fake)

	task, err := store.Create(&model.Task{
		ProjectID: "p-lifecycle-reaper", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.Start(context.Background(), task)
	waitFor(t, 3*time.Second, "completed idle", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCompleted &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	if fake.Adapter(task.ID) == nil {
		t.Fatal("adapter missing before reaper close")
	}
	// ACP idle reaper 触发终态空闲任务销毁（终态资源释放顺序同 0.1）。
	_ = fake.CloseWithReason(task.ID, agent.SessionCloseReaper)
	waitFor(t, 2*time.Second, "reaper destroy", func() bool {
		return runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseDestroyed)
	})
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("reaper destroy cleanup incomplete: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder != nil {
		t.Fatalf("reaper destroy leaked lock: holder=%+v err=%v", holder, err)
	}
}
