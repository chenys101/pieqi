package core

import (
	"context"
	"errors"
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
	if err != nil || len(planBefore.Grants) != 4 {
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
	if err != nil || planAfter.Revision != revBefore || len(planAfter.Grants) != 4 {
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
	if err != nil || len(plan1.Grants) != 4 {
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
	if len(rt.leases.Plan().Grants) != 4 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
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
	if len(rt.leases.Plan().Grants) != 4 {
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
	if err := runner.Resume(task.ID, "after ttl", ""); !errors.Is(err, errSandboxDestroyed) {
		t.Fatalf("Resume after TTL destroy err=%v want errSandboxDestroyed (fail-closed)", err)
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
	if err != nil || len(plan.Grants) != 4 {
		t.Fatalf("rebuilt plan=%+v err=%v", plan, err)
	}
	nextPrivate := sandbox.TaskPrivateRoot(dataRoot, next.ID, 2)
	for _, g := range plan.Grants {
		if g.TaskID != next.ID || g.Attempt != 2 {
			t.Fatalf("rebuilt grant wrong: %+v", g)
		}
		if g.Operation == sandbox.OperationRead {
			if !sameTestPath(g.Resource.Value, nextPrivate) {
				t.Fatalf("rebuilt read grant wrong: %+v", g)
			}
			continue
		}
		if !sameTestPath(g.Resource.Value, work2) {
			t.Fatalf("rebuilt write grant wrong: %+v", g)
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
	if len(rt.leases.Plan().Grants) != 4 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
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

func TestSandboxLifecycle_ACPSessionReaperKeepsResourcesUntilIdleTTL(t *testing.T) {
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
	// D1：ACP idle reaper 只关闭进程，不销毁沙箱资源（租约/ACL/私有根保留到 sandbox.idle_ttl），
	// 期间续问可 session/load 恢复上下文。
	_ = fake.CloseWithReason(task.ID, agent.SessionCloseReaper)
	time.Sleep(80 * time.Millisecond)
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("phase after ACP reaper close=%q want idle (resources retained until sandbox idle TTL)", ph)
	}
	if len(rt.leases.Plan().Grants) == 0 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		!rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("ACP reaper close must not destroy sandbox resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder != nil {
		t.Fatalf("terminal already released repo session lock (reaper close must not re-acquire): holder=%+v err=%v", holder, err)
	}
	// 沙箱空闲 TTL 到期后才按 0.1 顺序销毁并清理。
	if n := runner.ReapIdleSandboxTasks(time.Now().Add(rt.idleTTL + time.Minute)); n != 1 {
		t.Fatalf("idle TTL reaped=%d want 1", n)
	}
	waitFor(t, 2*time.Second, "idle ttl destroy", func() bool {
		return runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseDestroyed)
	})
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("idle TTL destroy cleanup incomplete: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder != nil {
		t.Fatalf("idle TTL destroy leaked lock: holder=%+v err=%v", holder, err)
	}
}

func TestSandboxLifecycle_CancelTimeoutKeepsLockAndResources(t *testing.T) {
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
	fake := newFakeAgentRunner(fakeScript{deltaText: "ok"}, false)
	runner := newLifecycleACPRunner(t, store, rt, fake)
	runner.ConfigureSandboxLifecycle(time.Minute, 100*time.Millisecond)

	task, err := store.Create(&model.Task{
		ProjectID: "p-lifecycle-cancel-timeout", ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != task.ID {
		t.Fatalf("precondition lock missing: holder=%+v err=%v", holder, err)
	}
	// 注册真实 fake adapter：超时强制 CloseWithReason 必须真正触发 onAgentSessionClosed，
	// 旧实现会在该回调释放同仓锁，本断言用于捕获该回归。
	if _, _, err := fake.Open(context.Background(), task.ID, task.ProjectID,
		agent.SessionConfig{TaskID: task.ID, Cwd: repo, Sandbox: true}); err != nil {
		t.Fatalf("register fake adapter: %v", err)
	}
	if fake.Adapter(task.ID) == nil {
		t.Fatal("fake adapter not registered")
	}
	if !runner.beginSandboxTurn(task) {
		t.Fatal("beginSandboxTurn rejected fresh task")
	}
	start := time.Now()
	if err := runner.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 80*time.Millisecond {
		t.Fatalf("cancel timeout wait too short: %s", elapsed)
	}
	// 取消 settle 超时强制关会话/打断当前轮（触发 onClosed），但必须保留沙箱资源与同仓锁。
	if fake.closeCount() != 1 || fake.Adapter(task.ID) != nil {
		t.Fatalf("force close not observed: closeCount=%d adapter=%v", fake.closeCount(), fake.Adapter(task.ID))
	}
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("phase=%q want idle after timeout", ph)
	}
	if len(rt.leases.Plan().Grants) != 4 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("cancel timeout dropped resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("cancel terminal must release repo lock (idle resources retained): holder=%+v err=%v", holder, err)
	}
	if _, err := runGit(context.Background(), repo, "branch", "after-cancel-timeout"); err != nil {
		t.Fatalf("host git write should be allowed after terminal lock release: %v", err)
	}
	// 强制关闭后 Resume（重开新会话）仍必须持有同仓锁且不重新 Grant/Deny。
	calls := len(backend.Calls())
	if err := runner.Resume(task.ID, "resume after timeout close", ""); err != nil {
		t.Fatalf("Resume after cancel-timeout close: %v", err)
	}
	waitFor(t, 2*time.Second, "reopen after timeout close completed idle", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCompleted &&
			fake.openCount() >= 2 && fake.Adapter(task.ID) != nil &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("reopen completed terminal must release repo lock again: holder=%+v err=%v", holder, err)
	}
	if _, err := runGit(context.Background(), repo, "branch", "after-cancel-reopen"); err != nil {
		t.Fatalf("host git write should be allowed after terminal lock release: %v", err)
	}
	if ops := backendCallOpsSince(backend, calls); len(ops) != 0 {
		t.Fatalf("reopen after cancel-timeout close re-issued backend calls: %v", ops)
	}
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("destroy did not release lock: holder=%+v err=%v", holder, err)
	}
}

func TestSandboxLifecycle_DeadAdapterReopenKeepsLock(t *testing.T) {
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
	fake := newFakeAgentRunner(fakeScript{deltaText: "ok"}, false)
	runner := newLifecycleACPRunner(t, store, rt, fake)

	task, err := store.Create(&model.Task{
		ProjectID: "p-lifecycle-dead", ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.Start(context.Background(), task)
	waitFor(t, 3*time.Second, "first completed idle", func() bool {
		cur, ok := store.Get(task.ID)
		return ok && cur != nil && cur.Status == model.TaskCompleted &&
			runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	first := fake.adapter(task.ID)
	if first == nil {
		t.Fatal("first adapter missing")
	}
	callsBefore := len(backend.Calls())
	// 模拟保活 adapter 进程死亡（done 关闭）；Resume 时 runACP 关闭死适配器并重开新会话。
	if err := first.Close(context.Background()); err != nil {
		t.Fatalf("close dead adapter: %v", err)
	}
	if err := runner.Resume(task.ID, "continue after dead adapter", ""); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, 3*time.Second, "reopened session completed idle", func() bool {
		a := fake.adapter(task.ID)
		cur, ok := store.Get(task.ID)
		return a != nil && a != first && fake.runCount() >= 2 && ok && cur != nil &&
			cur.Status == model.TaskCompleted && runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseIdle)
	})
	if fake.openCount() != 2 {
		t.Fatalf("dead adapter reopen opens=%d want 2", fake.openCount())
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("reopen completed terminal must release repo lock: holder=%+v err=%v", holder, err)
	}
	if _, err := runGit(context.Background(), repo, "branch", "after-dead-reopen"); err != nil {
		t.Fatalf("host git write should be allowed after terminal lock release: %v", err)
	}
	if ops := backendCallOpsSince(backend, callsBefore); len(ops) != 0 {
		t.Fatalf("reopen re-issued ACL/secret backend calls: %v", ops)
	}
	if len(rt.leases.Plan().Grants) != 4 {
		t.Fatalf("reopen dropped lease plan: %+v", rt.leases.Plan())
	}
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy: %v", err)
	}
}

func makePolicySecretDir(t *testing.T, base, name string) string {
	t.Helper()
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSandboxLifecycle_SecretPolicyChangeInvalidatesFastPath(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	base := t.TempDir()
	dirA := makePolicySecretDir(t, base, "a")
	dirB := makePolicySecretDir(t, base, "b")
	specA := sandbox.DenySpec{Path: dirA, DenyRead: true, DenyWrite: true, Reason: "a"}
	specB := sandbox.DenySpec{Path: dirB, DenyWrite: true, Reason: "b"}
	current := []sandbox.DenySpec{specA}
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, func(*model.Task) ([]sandbox.DenySpec, error) {
		return append([]sandbox.DenySpec(nil), current...), nil
	})
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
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
	holder := sandbox.SecretHolder(task.ID, 1)
	if !rt.secrets.HolderMatches(holder, specA) || rt.secrets.HolderMatches(holder) {
		t.Fatalf("initial secret deny not materialized: %+v", rt.secrets.Snapshot())
	}
	calls := len(backend.Calls())
	cur, _ := store.Get(task.ID)
	if err := rt.MaterializeTaskLease(context.Background(), cur); err != nil {
		t.Fatalf("unchanged MaterializeTaskLease: %v", err)
	}
	if err := rt.EnsureTaskReady(context.Background(), cur); err != nil {
		t.Fatalf("unchanged EnsureTaskReady: %v", err)
	}
	if ops := backendCallOpsSince(backend, calls); len(ops) != 0 {
		t.Fatalf("unchanged spec did not use fast path; backend calls: %v", ops)
	}

	// Policy change A -> B must invalidate fast path and converge holder to exactly B.
	current = []sandbox.DenySpec{specB}
	if err := rt.MaterializeTaskLease(context.Background(), cur); err != nil {
		t.Fatalf("MaterializeTaskLease after policy change: %v", err)
	}
	if ops := backendCallOpsSince(backend, calls); len(ops) == 0 {
		t.Fatal("policy change A->B skipped backend sync (fast path did not invalidate)")
	}
	if !rt.secrets.HolderMatches(holder, specB) || rt.secrets.HolderMatches(holder, specA) {
		t.Fatalf("secret holder not converged to B: %+v", rt.secrets.Snapshot())
	}
	if snap := rt.secrets.Snapshot(); len(snap) != 1 || snap[0].Path != dirB {
		t.Fatalf("snapshot after A->B=%+v want only %s", snap, dirB)
	}
	calls = len(backend.Calls())
	if err := rt.MaterializeTaskLease(context.Background(), cur); err != nil {
		t.Fatalf("re-materialize after B: %v", err)
	}
	if ops := backendCallOpsSince(backend, calls); len(ops) != 0 {
		t.Fatalf("converged B re-issued backend calls: %v", ops)
	}

	// Policy shrink B -> empty must release stale deny instead of fast-pathing.
	current = nil
	if err := rt.MaterializeTaskLease(context.Background(), cur); err != nil {
		t.Fatalf("MaterializeTaskLease after shrink empty: %v", err)
	}
	if ops := backendCallOpsSince(backend, calls); len(ops) == 0 {
		t.Fatal("policy shrink to empty skipped backend revoke (fast path did not invalidate)")
	}
	if !rt.secrets.HolderMatches(holder) || len(rt.secrets.Snapshot()) != 0 {
		t.Fatalf("empty policy did not release secret deny: %+v", rt.secrets.Snapshot())
	}
	calls = len(backend.Calls())
	if err := rt.MaterializeTaskLease(context.Background(), cur); err != nil {
		t.Fatalf("re-materialize after empty: %v", err)
	}
	if ops := backendCallOpsSince(backend, calls); len(ops) != 0 {
		t.Fatalf("empty converged policy re-issued backend calls: %v", ops)
	}
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy: %v", err)
	}
}

func TestSandboxLifecycle_TTLDestroyedCompletedTaskFailClosedAndNewTaskRebuild(t *testing.T) {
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
	runner.completeTask(task.ID, "done")
	if len(rt.leases.Plan().Grants) != 4 {
		t.Fatalf("completed terminal must retain resources before TTL: %+v", rt.leases.Plan())
	}
	if n := runner.ReapIdleSandboxTasks(time.Now().Add(2 * time.Hour)); n != 1 {
		t.Fatalf("TTL reaped=%d want 1 for completed idle task", n)
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("completed TTL destroy left resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	// 选项 B fail-closed：completed 任务 TTL 销毁后不可 Resume、不可 Attempt+1（源非 failed），只能新建任务。
	if err := runner.Resume(task.ID, "after ttl completed", ""); !errors.Is(err, errSandboxDestroyed) {
		t.Fatalf("completed Resume after TTL err=%v want errSandboxDestroyed", err)
	}
	if _, err := CreateNextAttempt(context.Background(), store, nil, task.ID, AttemptCreateOptions{}); err == nil {
		t.Fatal("completed task must not create Attempt+1 (source must be failed)")
	} else {
		var ae *AttemptError
		if !errors.As(err, &ae) || ae.Code != AttemptCodeSourceNotFailed {
			t.Fatalf("CreateNextAttempt completed err=%v want %s", err, AttemptCodeSourceNotFailed)
		}
	}
	fresh := makeAutoLeaseTask(t, store, work2)
	if _, err := store.Update(fresh.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), fresh); err != nil {
		t.Fatalf("fresh sandbox task after TTL destroy: %v", err)
	}
	if plan, err := rt.PlanForTask(fresh); err != nil || len(plan.Grants) != 4 {
		t.Fatalf("fresh rebuild plan=%+v err=%v", plan, err)
	}
	if err := runner.DestroySandboxTask(fresh.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy fresh: %v", err)
	}
}

func TestSandboxLifecycle_RestartOrphanReconcileFailsClosedAndRebuildsFresh(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work1, work2 := t.TempDir(), t.TempDir()
	workCompleted, workCancelled := t.TempDir(), t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec))
	rt1, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	runner1 := newWiringRunner(store)
	rt1.AttachTaskRunner(runner1)
	task := makeAutoLeaseTask(t, store, work1)
	if _, err := store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt1.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	root := sandbox.TaskPrivateRoot(dataRoot, task.ID, 1)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	mkRunning := func(work string) *model.Task {
		tk := makeAutoLeaseTask(t, store, work)
		if _, err := store.Update(tk.ID, func(x *model.Task) bool {
			x.Status = model.TaskRunning
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if err := rt1.EnsureTaskReady(context.Background(), tk); err != nil {
			t.Fatalf("EnsureTaskReady extra: %v", err)
		}
		return tk
	}
	taskCompleted := mkRunning(workCompleted)
	runner1.completeTask(taskCompleted.ID, "done")
	taskCancelled := mkRunning(workCancelled)
	if err := runner1.Cancel(taskCancelled.ID); err != nil {
		t.Fatalf("Cancel extra: %v", err)
	}
	if err := rt1.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		x.Error = "进程被重启打断"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	backend2 := sandbox.NewFakeACLBackend()
	opts2 := autoLeaseWiringOpts(store, dataRoot, backend2, autoLeaseTestPolicy(spec))
	opts2.ActiveAttempts = nil
	rt2, err := AssembleSandboxRuntime(context.Background(), opts2)
	if err != nil {
		t.Fatalf("reassemble: %v", err)
	}
	defer rt2.Close()
	runner2 := newWiringRunner(store)
	rt2.AttachTaskRunner(runner2)
	if _, err := rt2.PlanForTask(task); SandboxWiringErrorCode(err) != SandboxWiringCodeLeaseMissing {
		t.Fatalf("orphan lease still active after restart reconcile: err=%v code=%q", err, SandboxWiringErrorCode(err))
	}
	if rt2.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatal("orphan attempt not retired by restart reconcile")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("orphan private root not cleaned on restart reconcile: %v", err)
	}
	for _, tk := range []*model.Task{task, taskCompleted, taskCancelled} {
		if err := runner2.Resume(tk.ID, "resume after restart orphan", ""); !errors.Is(err, errSandboxDestroyed) {
			t.Fatalf("restart orphan Resume(%s) err=%v want errSandboxDestroyed (sync fail-closed)", tk.ID, err)
		}
	}
	if err := rt2.EnsureTaskReady(context.Background(), task); SandboxWiringErrorCode(err) != SandboxWiringCodeAttemptActivate {
		t.Fatalf("orphan EnsureTaskReady err=%v code=%q want %s", err, SandboxWiringErrorCode(err), SandboxWiringCodeAttemptActivate)
	}
	fresh := makeAutoLeaseTask(t, store, work2)
	if _, err := store.Update(fresh.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt2.EnsureTaskReady(context.Background(), fresh); err != nil {
		t.Fatalf("fresh task rebuild after orphan reconcile: %v", err)
	}
	if !backend2.HasPrincipal(sandbox.AttemptPrincipal(fresh.ID, 1)) {
		t.Fatal("fresh task principal missing after rebuild")
	}
}

func TestSandboxLifecycle_BackgroundIdleReaperTickDestroys(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	work := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec))
	opts.SandboxIdleTTL = 30 * time.Millisecond
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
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
	runner.failTask(task.ID, "boom")
	waitFor(t, 3*time.Second, "background idle reaper destroy", func() bool {
		return runner.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseDestroyed)
	})
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("background reaper left resources: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close idempotent: %v", err)
	}
}
