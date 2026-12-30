package core

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// Phase 2 组 C 测试：池化会话认领（claim commit point）端到端（核心链路，不起真实 ACP 进程）。

// claimTestAdapter 在 fakeAgentAdapter 上补 BootstrapModeSetter，并在 Bootstrap 隔离期间
// 拒绝 SendPrompt（对齐 ACPAgent.promptOnce 的 fail-closed 语义）。
type claimTestAdapter struct {
	*fakeAgentAdapter
	bootstrap atomic.Bool
}

func (a *claimTestAdapter) SetBootstrapMode(on bool) bool {
	a.bootstrap.Store(on)
	return true
}

func (a *claimTestAdapter) SendPrompt(ctx context.Context, sessionID, prompt string) error {
	if a.bootstrap.Load() {
		return agent.ErrBootstrapMode
	}
	return a.fakeAgentAdapter.SendPrompt(ctx, sessionID, prompt)
}

func (a *claimTestAdapter) SendRichPrompt(ctx context.Context, sessionID, prompt string, images []agent.ImageInput) error {
	if a.bootstrap.Load() {
		return agent.ErrBootstrapMode
	}
	return a.fakeAgentAdapter.SendRichPrompt(ctx, sessionID, prompt, images)
}

// claimFakeRunner 实现 agentRunner + pooledSessionManager（ClaimPooledSession）。
type claimFakeRunner struct {
	mu         sync.Mutex
	adapters   map[string]agent.AgentAdapter
	sids       map[string]string
	claimed    []string
	claimErr   error
	openErr    error
	openCalls  []string
	runPrompts []string
	closed     []string
	onClosed   func(taskID, reason string)
}

var (
	_ agentRunner          = (*claimFakeRunner)(nil)
	_ pooledSessionManager = (*claimFakeRunner)(nil)
	_ pooledSessionOpener  = (*claimFakeRunner)(nil)
)

func newClaimFakeRunner() *claimFakeRunner {
	return &claimFakeRunner{
		adapters: map[string]agent.AgentAdapter{},
		sids:     map[string]string{},
	}
}

func (f *claimFakeRunner) putLeaseAdapter(leaseID string, ad *claimTestAdapter) {
	ad.bootstrap.Store(true)
	f.mu.Lock()
	f.adapters[leaseID] = ad
	f.sids[leaseID] = ad.sessionID
	f.mu.Unlock()
}

func (f *claimFakeRunner) Open(ctx context.Context, taskID, projectID string, cfg agent.SessionConfig) (agent.AgentAdapter, bool, error) {
	return nil, false, errors.New("claimFakeRunner: Open (cold start) must not be called on claim path")
}
func (f *claimFakeRunner) Run(ctx context.Context, taskID, prompt, turnModel string) error {
	return f.RunRich(ctx, taskID, prompt, turnModel, nil)
}
func (f *claimFakeRunner) RunRich(ctx context.Context, taskID, prompt, turnModel string, images []agent.ImageInput) error {
	f.mu.Lock()
	a := f.adapters[taskID]
	f.runPrompts = append(f.runPrompts, prompt)
	f.mu.Unlock()
	if a == nil {
		return errors.New("claimFakeRunner: no session for task " + taskID)
	}
	if len(images) > 0 {
		return a.(*claimTestAdapter).SendRichPrompt(ctx, f.SessionID(taskID), prompt, images)
	}
	return a.(*claimTestAdapter).SendPrompt(ctx, f.SessionID(taskID), prompt)
}
func (f *claimFakeRunner) Cancel(context.Context, string) error { return nil }
func (f *claimFakeRunner) Close(taskID string) error {
	return f.CloseWithReason(taskID, agent.SessionCloseOther)
}
func (f *claimFakeRunner) CloseWithReason(taskID, reason string) error {
	f.mu.Lock()
	a := f.adapters[taskID]
	delete(f.adapters, taskID)
	delete(f.sids, taskID)
	f.closed = append(f.closed, taskID+":"+reason)
	onClosed := f.onClosed
	f.mu.Unlock()
	if a != nil {
		_ = a.Close(context.Background())
	}
	if onClosed != nil {
		onClosed(taskID, reason)
	}
	return nil
}
func (f *claimFakeRunner) Adapter(taskID string) agent.AgentAdapter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.adapters[taskID]
}
func (f *claimFakeRunner) SessionID(taskID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sids[taskID]
}
func (f *claimFakeRunner) SupportsImagePrompt(string) bool { return false }
func (f *claimFakeRunner) SetOnSessionClosed(fn func(taskID, reason string)) {
	f.mu.Lock()
	f.onClosed = fn
	f.mu.Unlock()
}

// OpenPooled 模拟 AgentManager.OpenPooled：登记一个处于 Bootstrap 隔离、不占并发槽的池化会话。
func (f *claimFakeRunner) OpenPooled(_ context.Context, taskID, projectID string, cfg agent.SessionConfig) (agent.AgentAdapter, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls = append(f.openCalls, taskID)
	if f.openErr != nil {
		return nil, false, f.openErr
	}
	if _, exists := f.adapters[taskID]; exists {
		return nil, false, agent.ErrSessionBusy
	}
	ad := &claimTestAdapter{fakeAgentAdapter: &fakeAgentAdapter{
		sessionID:         "sess-" + taskID,
		realSessionID:     "real-" + taskID,
		deltaText:         "ok",
		imageCapable:      true,
		releaseOnce:       sync.Once{},
		closeOnce:         sync.Once{},
		permRelease:       make(chan struct{}),
		sendPromptStarted: make(chan struct{}, 1),
		done:              make(chan struct{}),
	}}
	ad.bootstrap.Store(true)
	f.adapters[taskID] = ad
	f.sids[taskID] = ad.sessionID
	return ad, false, nil
}

func (f *claimFakeRunner) ClaimPooledSession(_ context.Context, taskID, projectID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return f.claimErr
	}
	if _, ok := f.adapters[taskID]; !ok {
		return agent.ErrSessionNotPooled
	}
	f.claimed = append(f.claimed, taskID)
	return nil
}

func newClaimTestEnv(t *testing.T) (*TaskRunner, *TaskStore, *SandboxRuntime, *PreparedLeasePool, *claimFakeRunner, string) {
	t.Helper()
	ts, dataRoot := newWiringTestStore(t)
	backend := sandbox.NewFakeACLBackend()
	opts := baseWiringOpts(ts, dataRoot, backend, wiringFakeProbes(nil))
	opts.SecretDenyPolicy = autoLeaseTestPolicy()
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble runtime rt=%v err=%v", rt, err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	pool, err := NewPreparedLeasePool(newFakePoolRepo(), 10*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	wm := NewWorktreeManager(zap.NewNop(), t.TempDir())
	bus := NewEventBus()
	hooks := NewHookService(5 * time.Second)
	tr := NewTaskRunner(zap.NewNop(), ts, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	if rt.provider != nil {
		tr.SetSandboxFSProvider(rt.provider)
	}
	fake := newClaimFakeRunner()
	tr.SetAgentManager(fake, true, 0)
	tr.SetClaudeTransport("acp")
	tr.SetSandboxPool(pool)
	// 与生产接线一致：沙箱私有根与宿主 env 快照落在测试数据根，绝不回退到宿主 ~/.pieqi。
	tr.SetSandboxDataRoot(rt.dataRoot)
	tr.sandboxHostEnv = wiringTestHostEnv(dataRoot)
	tr.sandboxPoolMu.Lock()
	tr.sandboxRT = rt
	tr.sandboxPoolMu.Unlock()
	work := t.TempDir()
	return tr, ts, rt, pool, fake, work
}

// provisionPoolLeaseForTest 预置一个 ready 池 Lease 并挂上处于 Bootstrap 隔离的待命 adapter。
func provisionPoolLeaseForTest(t *testing.T, tr *TaskRunner, rt *SandboxRuntime, pool *PreparedLeasePool, fake *claimFakeRunner, leaseID, work string, in PoolClaimInput) SandboxPoolLease {
	t.Helper()
	key := tr.SandboxPoolKeyForCreate(in)
	priv := sandbox.TaskPrivateRoot(rt.dataRoot, leaseID, 1)
	if _, err := pool.Provisioning(leaseID, key, work, work, priv, 1); err != nil {
		t.Fatalf("Provisioning: %v", err)
	}
	l, err := pool.MarkReady(leaseID)
	if err != nil {
		t.Fatalf("MarkReady: %v", err)
	}
	ad := &claimTestAdapter{fakeAgentAdapter: &fakeAgentAdapter{
		sessionID:         "sess-" + leaseID,
		realSessionID:     "real-" + leaseID,
		deltaText:         "ok",
		imageCapable:      true,
		releaseOnce:       sync.Once{},
		closeOnce:         sync.Once{},
		permRelease:       make(chan struct{}),
		sendPromptStarted: make(chan struct{}, 1),
		done:              make(chan struct{}),
	}}
	fake.putLeaseAdapter(leaseID, ad)
	return l
}

// 认领成功全链路：CAS ready→claiming → 建任务(ID=leaseID) → 取同仓锁+并发槽 → 解除
// Bootstrap → 绑 wires → 持久化 SID → CAS claimed→active → 才发 prompt。
func TestClaimPooledSandbox_CommitBindingAndPrompt(t *testing.T) {
	tr, ts, rt, pool, fake, work := newClaimTestEnv(t)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy", Model: "m1", Mode: "default"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-commit", work, in)
	ad := fake.adapters[lease.LeaseID].(*claimTestAdapter)

	claimed, ok := tr.TryClaimPooledSandboxTask(context.Background(), in)
	if !ok || claimed.LeaseID != lease.LeaseID {
		t.Fatalf("TryClaimPooledSandboxTask ok=%v lease=%+v, want %s", ok, claimed, lease.LeaseID)
	}
	if claimed.State != PoolLeaseStateClaiming || claimed.Generation != lease.Generation+1 {
		t.Fatalf("claimed lease state=%q gen=%d, want claiming gen=%d", claimed.State, claimed.Generation, lease.Generation+1)
	}

	task, err := ts.Create(&model.Task{
		ID: claimed.LeaseID, LogicalTaskID: claimed.LeaseID, Source: model.SourceHTTP,
		ProjectID: "proj-claim", ProjectPath: work, WorktreePath: claimed.WorktreePath,
		Prompt: "111", Agent: "codebuddy", Model: "m1", Mode: "default",
		SandboxMode: model.SandboxModeSandbox,
		Events:      []model.TaskEvent{{Type: model.EventUser, Text: "111", Seq: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, ts, task.ID)

	// 池行进入 active：Owner=Task、TaskID=leaseID（Pool→Task 单向完成）。
	got, ok := pool.Get(lease.LeaseID)
	if !ok || got.State != PoolLeaseStateActive || got.OwnerKind != PoolOwnerTask || got.TaskID != lease.LeaseID {
		t.Fatalf("pool lease after claim = %+v ok=%v, want active/owner=task/task_id=%s", got, ok, lease.LeaseID)
	}
	// 认领时取并发槽一次。
	fake.mu.Lock()
	claimedIDs := append([]string(nil), fake.claimed...)
	prompts := append([]string(nil), fake.runPrompts...)
	fake.mu.Unlock()
	if len(claimedIDs) != 1 || claimedIDs[0] != lease.LeaseID {
		t.Fatalf("ClaimPooledSession calls=%v, want [%s]", claimedIDs, lease.LeaseID)
	}
	// Bootstrap 隔离已解除且已发出 prompt（中文原文）。
	if ad.bootstrap.Load() {
		t.Fatal("adapter still in bootstrap mode after claim commit")
	}
	if len(prompts) != 1 || prompts[0] != "111" {
		t.Fatalf("prompts=%v, want [111]", prompts)
	}
	// 真实 session ID 已持久化；wires 已绑定。
	final, _ := ts.Get(task.ID)
	if final == nil || final.ACPSessionID != "real-"+lease.LeaseID {
		t.Fatalf("ACPSessionID=%q, want real-%s", final.ACPSessionID, lease.LeaseID)
	}
	if tr.permWire(task.ID) == nil {
		t.Fatal("permission wire not bound at claim commit")
	}
	// 同仓会话锁在认领时取得（由任务终态 CleanupTask 释放，此处应仍持有）。
	rt.repoSessionMu.Lock()
	_, held := rt.repoSessionHeld[sandboxRepoSessionAttemptKey(task)]
	rt.repoSessionMu.Unlock()
	if !held {
		t.Fatal("same-repo session lock not acquired at claim")
	}
	_ = rt.CleanupTask(final)
}

// 认领失败（项目槽被抢/异常）：fail-closed → 回收 Lease（recycled）、释放同仓锁、不发 prompt、任务 failed。
func TestClaimPooledSandbox_SlotFailureAbortsLeaseFailClosed(t *testing.T) {
	tr, ts, rt, pool, fake, work := newClaimTestEnv(t)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-slotfail", work, in)
	fake.claimErr = errors.New("project slot rejected")

	claimed, ok := tr.TryClaimPooledSandboxTask(context.Background(), in)
	if !ok {
		t.Fatal("TryClaim should hit ready lease")
	}
	task, err := ts.Create(&model.Task{
		ID: claimed.LeaseID, LogicalTaskID: claimed.LeaseID, ProjectID: "proj-claim",
		ProjectPath: work, WorktreePath: claimed.WorktreePath, Prompt: "111",
		Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, ts, task.ID)

	final, _ := ts.Get(task.ID)
	if final == nil || final.Status != model.TaskFailed {
		t.Fatalf("task status=%v, want failed", final)
	}
	if got, ok := pool.Get(lease.LeaseID); ok && got.State != PoolLeaseStateRecycled {
		t.Fatalf("pool lease state=%q after claim failure, want recycled", got.State)
	}
	fake.mu.Lock()
	prompts := append([]string(nil), fake.runPrompts...)
	fake.mu.Unlock()
	if len(prompts) != 0 {
		t.Fatalf("prompt sent despite claim failure: %v", prompts)
	}
	rt.repoSessionMu.Lock()
	heldCount := len(rt.repoSessionHeld)
	rt.repoSessionMu.Unlock()
	if heldCount != 0 {
		t.Fatalf("same-repo lock leaked after claim failure: %d held", heldCount)
	}
}

// claim commit point 的 CAS fencing：认领后 Lease 被外部改写（generation/state 变化，如对账
// 回收）→ MarkClaimed 失败 → fail-closed：不发 prompt、回收、任务 failed。
func TestClaimPooledSandbox_CommitPointFencedByCAS(t *testing.T) {
	tr, ts, rt, pool, fake, work := newClaimTestEnv(t)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-fence", work, in)

	claimed, ok := tr.TryClaimPooledSandboxTask(context.Background(), in)
	if !ok {
		t.Fatal("TryClaim should hit ready lease")
	}
	// 模拟并发对账/回收改写：CAS 后 generation 推进且状态变为 recycling。
	if _, err := pool.Recycle(lease.LeaseID, "external_reclaim"); err != nil {
		t.Fatalf("external recycle: %v", err)
	}
	task, err := ts.Create(&model.Task{
		ID: claimed.LeaseID, LogicalTaskID: claimed.LeaseID, ProjectID: "proj-claim",
		ProjectPath: work, WorktreePath: claimed.WorktreePath, Prompt: "111",
		Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, ts, task.ID)

	final, _ := ts.Get(task.ID)
	if final == nil || final.Status != model.TaskFailed {
		t.Fatalf("task status=%v, want failed (fenced commit)", final)
	}
	fake.mu.Lock()
	prompts := append([]string(nil), fake.runPrompts...)
	fake.mu.Unlock()
	if len(prompts) != 0 {
		t.Fatalf("prompt sent after fenced commit point: %v", prompts)
	}
	if got, ok := pool.Get(lease.LeaseID); ok && got.State != PoolLeaseStateRecycled {
		t.Fatalf("pool lease state=%q, want recycled", got.State)
	}
}

// 待命进程已死：不认领（不可复用状态不明会话），按未命中退回冷启动并回收该 Lease。
func TestTryClaimPooledSandbox_DeadSessionRecycledAndMissed(t *testing.T) {
	tr, _, rt, pool, fake, work := newClaimTestEnv(t)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-dead", work, in)
	// 模拟待命 ACP 进程在池中退出：Done 关闭。
	deadAd := fake.adapters[lease.LeaseID].(*claimTestAdapter)
	deadAd.closeOnce.Do(func() { close(deadAd.done) })

	if _, ok := tr.TryClaimPooledSandboxTask(context.Background(), in); ok {
		t.Fatal("TryClaimPooledSandboxTask must miss when pooled adapter is dead")
	}
	got, exists := pool.Get(lease.LeaseID)
	if !exists || got.State != PoolLeaseStateRecycled {
		t.Fatalf("dead lease state=%q exists=%v, want recycled", got.State, exists)
	}
	if _, ok := fake.adapters[lease.LeaseID]; ok {
		t.Fatal("dead pooled adapter was not closed during recycle")
	}
	// 池已无 ready Lease：再次尝试自然未命中。
	if _, ok := tr.TryClaimPooledSandboxTask(context.Background(), in); ok {
		t.Fatal("second attempt must miss after dead lease recycled")
	}
}

// 组 D claim 门禁：同仓混合模式冲突（存在活跃非沙箱任务）→ 不认领、不消耗 Lease，
// 仍保持 ready（回冷启动链由同一门禁 fail-closed）。
func TestTryClaimPooledSandbox_MixedModeGateMissKeepsLeaseReady(t *testing.T) {
	tr, ts, rt, pool, fake, work := newClaimTestEnv(t)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy", Model: "m1", Mode: "default"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-mixed", work, in)
	if _, err := ts.Create(&model.Task{
		ID: "other-nonsandbox", ProjectID: "p-mixed", ProjectPath: work, WorktreePath: work,
		Prompt: "x", Agent: "claude", SandboxMode: model.SandboxModeOff, Status: model.TaskRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.TryClaimPooledSandboxTask(context.Background(), in); ok {
		t.Fatal("mixed-mode conflict must miss the pool claim")
	}
	got, ok := pool.Get(lease.LeaseID)
	if !ok || got.State != PoolLeaseStateReady {
		t.Fatalf("lease after gate miss = %+v ok=%v, want ready/untouched", got, ok)
	}
	fake.mu.Lock()
	claimed := append([]string(nil), fake.claimed...)
	fake.mu.Unlock()
	if len(claimed) != 0 {
		t.Fatalf("ClaimPooledSession called despite gate miss: %v", claimed)
	}
}

// 组 D claim 门禁（commit 时刻）：认领后待命 worktree 消失 → fail-closed 回收 Lease、
// 任务 failed、不发 prompt。
func TestClaimPooledSandbox_GateFailureRecyclesLeaseFailClosed(t *testing.T) {
	tr, ts, rt, pool, fake, work := newClaimTestEnv(t)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy", Model: "m1", Mode: "default"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-gatefail", work, in)
	claimed, ok := tr.TryClaimPooledSandboxTask(context.Background(), in)
	if !ok {
		t.Fatal("TryClaim should hit ready lease")
	}
	// 模拟认领后 worktree 被外部删除/不可用（门禁必须重验）。
	if err := os.RemoveAll(claimed.WorktreePath); err != nil {
		t.Fatal(err)
	}
	task, err := ts.Create(&model.Task{
		ID: claimed.LeaseID, LogicalTaskID: claimed.LeaseID, ProjectID: "proj-gatefail",
		ProjectPath: work, WorktreePath: claimed.WorktreePath, Prompt: "111",
		Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, ts, task.ID)

	final, _ := ts.Get(task.ID)
	if final == nil || final.Status != model.TaskFailed {
		t.Fatalf("task status=%v, want failed", final)
	}
	if got, ok := pool.Get(lease.LeaseID); !ok || got.State != PoolLeaseStateRecycled {
		t.Fatalf("lease state after gate failure=%+v ok=%v, want recycled", got, ok)
	}
	fake.mu.Lock()
	prompts := append([]string(nil), fake.runPrompts...)
	fake.mu.Unlock()
	if len(prompts) != 0 {
		t.Fatalf("prompt sent despite failed claim gate: %v", prompts)
	}
}
