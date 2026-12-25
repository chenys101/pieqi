package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/zap"

	"pieqi/internal/model"
)

// Phase 2 组 D 测试：补池 worker（worktree 预置/清理/TTL）、布局与同仓空闲闸门、
// 启动对账接线、claim 门禁与关闭回收。

func poolTestWorktreeInput(repo string) PoolClaimInput {
	return PoolClaimInput{ProjectPath: repo, Worktree: true, Agent: "codebuddy", Model: "m1", Mode: "default"}
}

func poolTestProvisioner(env *claimTestEnv) *sandboxPoolProvisioner {
	p := newSandboxPoolProvisioner(env.tr, env.pool, 1, zap.NewNop())
	if p == nil {
		panic("nil provisioner")
	}
	p.retryInterval = time.Millisecond
	return p
}

// claimTestEnv 聚合测试环境，避免到处展开 6 个返回值。
type claimTestEnv struct {
	tr   *TaskRunner
	ts   *TaskStore
	rt   *SandboxRuntime
	pool *PreparedLeasePool
	fake *claimFakeRunner
	work string
}

func newPoolClaimTestEnv(t *testing.T) *claimTestEnv {
	t.Helper()
	tr, ts, rt, pool, fake, work := newClaimTestEnv(t)
	return &claimTestEnv{tr: tr, ts: ts, rt: rt, pool: pool, fake: fake, work: work}
}

// 预置 worker：按 demand 键建 worktree + 物化 ACL + StartW2 + OpenPooled → ready。
func TestSandboxPoolProvisioner_ProvisionsReadyWorktreeLease(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	env.tr.SetUseWorktrees(true)
	repo := initRepo(t, testTempDir(t), "main")
	key := env.tr.SandboxPoolKeyForCreate(poolTestWorktreeInput(repo))
	p := poolTestProvisioner(env)
	p.NoteKey(key)
	p.runOnce(context.Background())

	list := env.pool.List()
	if len(list) != 1 {
		t.Fatalf("pool leases=%d, want 1 ready", len(list))
	}
	lease := list[0]
	if lease.State != PoolLeaseStateReady || lease.OwnerKind != PoolOwnerPool {
		t.Fatalf("lease state=%q owner=%q, want ready/pool", lease.State, lease.OwnerKind)
	}
	if lease.LeaseID == "" || lease.WorktreePath == "" || samePoolHostPath(lease.WorktreePath, repo) {
		t.Fatalf("lease missing distinct worktree: %+v", lease)
	}
	if st, err := os.Stat(lease.WorktreePath); err != nil || !st.IsDir() {
		t.Fatalf("worktree dir missing: %v (%s)", err, lease.WorktreePath)
	}
	if !lease.ExpiresAt.After(time.Now()) {
		t.Fatalf("ready lease expires_at=%v not in future", lease.ExpiresAt)
	}
	// 池化会话登记为 Bootstrap 隔离（I8）。
	env.fake.mu.Lock()
	ad := env.fake.adapters[lease.LeaseID]
	openCalls := append([]string(nil), env.fake.openCalls...)
	env.fake.mu.Unlock()
	if len(openCalls) != 1 || openCalls[0] != lease.LeaseID {
		t.Fatalf("OpenPooled calls=%v, want [%s]", openCalls, lease.LeaseID)
	}
	cta, ok := ad.(*claimTestAdapter)
	if !ok || cta == nil || !cta.bootstrap.Load() {
		t.Fatalf("pooled adapter=%T bootstrap not enabled", ad)
	}

	// 关闭回收：ready Lease 全部回收并删除池行。
	env.rt.pool = env.pool
	env.rt.poolSize = 1
	env.rt.poolTR = env.tr
	env.rt.recyclePoolLeasesOnShutdown()
	if got := env.pool.List(); len(got) != 0 {
		t.Fatalf("pool leases after shutdown recycle=%d, want 0", len(got))
	}
	if st, err := os.Stat(lease.WorktreePath); err == nil && st.IsDir() {
		t.Fatalf("worktree not removed on shutdown recycle: %s", lease.WorktreePath)
	}
	env.fake.mu.Lock()
	_, alive := env.fake.adapters[lease.LeaseID]
	env.fake.mu.Unlock()
	if alive {
		t.Fatal("pooled adapter not closed on shutdown recycle")
	}
}

// G1 解禁：project_root 布局也可池化；预置不建 worktree，WorktreePath=项目根，
// 回收时绝不删除项目根。
func TestSandboxPoolProvisioner_ProvisionsProjectRootLease(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	env.tr.SetUseWorktrees(false)
	repo := initRepo(t, testTempDir(t), "main")
	key := env.tr.SandboxPoolKeyForCreate(PoolClaimInput{ProjectPath: repo, Worktree: false, Agent: "codebuddy", Model: "m1"})
	p := poolTestProvisioner(env)
	p.NoteKey(key)
	p.runOnce(context.Background())
	list := env.pool.List()
	if len(list) != 1 {
		t.Fatalf("project_root pool leases=%d, want 1 ready", len(list))
	}
	lease := list[0]
	if lease.State != PoolLeaseStateReady || lease.Key.Layout != "project_root" {
		t.Fatalf("lease state=%q layout=%q, want ready/project_root", lease.State, lease.Key.Layout)
	}
	if !samePoolHostPath(lease.WorktreePath, repo) {
		t.Fatalf("project_root lease WorktreePath=%q, want project root %q", lease.WorktreePath, repo)
	}
	env.fake.mu.Lock()
	openCalls := append([]string(nil), env.fake.openCalls...)
	env.fake.mu.Unlock()
	if len(openCalls) != 1 || openCalls[0] != lease.LeaseID {
		t.Fatalf("OpenPooled calls=%v, want [%s]", openCalls, lease.LeaseID)
	}
	// 关闭回收：池行删除、会话关闭，但项目根目录绝不能被当作 worktree 删除。
	env.rt.pool = env.pool
	env.rt.poolSize = 1
	env.rt.poolTR = env.tr
	env.rt.recyclePoolLeasesOnShutdown()
	if got := env.pool.List(); len(got) != 0 {
		t.Fatalf("pool leases after shutdown recycle=%d, want 0", len(got))
	}
	if st, err := os.Stat(repo); err != nil || !st.IsDir() {
		t.Fatalf("project root removed by pool cleanup: %v (%s)", err, repo)
	}
}

// G2 闸门：同仓有活跃任务时不补池；任务终态后下一轮补池。
func TestSandboxPoolProvisioner_SkipsWhileProjectBusy(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	env.tr.SetUseWorktrees(true)
	repo := initRepo(t, testTempDir(t), "main")
	key := env.tr.SandboxPoolKeyForCreate(poolTestWorktreeInput(repo))
	p := poolTestProvisioner(env)

	active, err := env.ts.Create(&model.Task{
		ID: "busy-task", LogicalTaskID: "busy-task", ProjectID: "proj-busy",
		ProjectPath: repo, WorktreePath: repo, Prompt: "run", Agent: "codebuddy",
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	p.NoteKey(key)
	p.runOnce(context.Background())
	if got := env.pool.List(); len(got) != 0 {
		t.Fatalf("pool provisioned while project busy: %+v", got)
	}
	// 任务终态后同键可补池。
	if _, err := env.ts.Update(active.ID, func(t *model.Task) bool {
		t.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	p.runOnce(context.Background())
	if got := env.pool.List(); len(got) != 1 || got[0].State != PoolLeaseStateReady {
		t.Fatalf("pool leases after idle=%+v, want 1 ready", got)
	}
}

// 预置失败 fail-closed：清理全部产物（worktree/会话/池行），不留半成品。
func TestSandboxPoolProvisioner_FailureCleansUpAndDeletesRow(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	env.tr.SetUseWorktrees(true)
	repo := initRepo(t, testTempDir(t), "main")
	key := env.tr.SandboxPoolKeyForCreate(poolTestWorktreeInput(repo))
	env.fake.openErr = errors.New("open failed")
	p := poolTestProvisioner(env)
	p.NoteKey(key)
	p.runOnce(context.Background())
	if got := env.pool.List(); len(got) != 0 {
		t.Fatalf("failed provision left pool rows: %+v", got)
	}
	env.fake.mu.Lock()
	adapters := len(env.fake.adapters)
	env.fake.mu.Unlock()
	if adapters != 0 {
		t.Fatalf("failed provision left adapters=%d", adapters)
	}
	// worktree 目录不得残留（base/<projectID>/ 下不应有 lease 目录）。
	base := filepath.Join(env.tr.wm.worktreeBase, ProjectIDFromPath(repo))
	if entries, err := os.ReadDir(base); err == nil && len(entries) > 0 {
		t.Fatalf("failed provision left worktree entries in %s: %d", base, len(entries))
	}
}

// TTL 过期：worker 回收 ready Lease（停会话/撤 ACL/删 worktree）。
func TestSandboxPoolProvisioner_TTLExpiryRecyclesLease(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	env.tr.SetUseWorktrees(true)
	repo := initRepo(t, testTempDir(t), "main")
	key := env.tr.SandboxPoolKeyForCreate(poolTestWorktreeInput(repo))
	p := poolTestProvisioner(env)
	p.NoteKey(key)
	p.runOnce(context.Background())
	list := env.pool.List()
	if len(list) != 1 {
		t.Fatalf("want 1 ready lease, got %d", len(list))
	}
	lease := list[0]
	// 删除 demand 键避免过期后再补池；只验证 TTL 回收。
	p.mu.Lock()
	p.keys = map[string]SandboxPoolKey{}
	p.mu.Unlock()
	future := time.Now().Add(11 * time.Minute)
	p.now = func() time.Time { return future }
	// 池自身的 ExpireReady 用 pool.now 判定过期（同一 TTL 时钟源）。
	env.pool.now = func() time.Time { return future }
	p.runOnce(context.Background())
	if _, ok := env.pool.Get(lease.LeaseID); ok {
		t.Fatal("expired lease still present after worker sweep")
	}
	env.fake.mu.Lock()
	_, alive := env.fake.adapters[lease.LeaseID]
	env.fake.mu.Unlock()
	if alive {
		t.Fatal("expired lease adapter not closed")
	}
	if st, err := os.Stat(lease.WorktreePath); err == nil && st.IsDir() {
		t.Fatalf("expired lease worktree not removed: %s", lease.WorktreePath)
	}
}

// 启动对账接线：attachPoolRuntime 回收上一进程遗留的未认领 Lease，保留活跃任务持有的 Lease；
// 关闭回收不触碰 claimed/active（Owner=task）。
func TestSandboxPool_StartupReconcileKeepsActiveAndRecyclesOrphans(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	work := env.work
	in := PoolClaimInput{ProjectPath: work, Worktree: false, Agent: "codebuddy", Model: "m1", Mode: "default"}
	key := env.tr.SandboxPoolKeyForCreate(in)
	keepIn := PoolClaimInput{ProjectPath: work, Worktree: false, Agent: "codebuddy", Model: "m2", Mode: "default"}
	keepKey := env.tr.SandboxPoolKeyForCreate(keepIn)

	// 1) 上一进程遗留的 ready Lease（无任务记录）→ 应被回收删除。
	orphanID := "lease-orphan"
	if _, err := env.pool.Provisioning(orphanID, key, work, work, filepath.Join(work, "priv-orphan"), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.MarkReady(orphanID); err != nil {
		t.Fatal(err)
	}
	// 2) 活跃任务持有的 Lease（claimed/active, Owner=task, TaskID=leaseID）→ 应保留。
	keepID := "lease-keep"
	if _, err := env.ts.Create(&model.Task{
		ID: keepID, LogicalTaskID: keepID, ProjectID: "proj-keep",
		ProjectPath: work, WorktreePath: work, Prompt: "running",
		Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Provisioning(keepID, keepKey, work, work, filepath.Join(work, "priv-keep"), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.MarkReady(keepID); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := env.pool.Claim(keepKey)
	if err != nil || !ok {
		t.Fatalf("claim keep lease ok=%v err=%v", ok, err)
	}
	claimed, err = env.pool.MarkClaimed(claimed.LeaseID, claimed.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Activate(claimed.LeaseID, claimed.Generation); err != nil {
		t.Fatal(err)
	}

	// 接入池（等价 AttachTaskRunner 的池启动段）：设置池指针后调用 attachPoolRuntime。
	env.rt.pool = env.pool
	env.rt.poolSize = 1
	env.rt.attachPoolRuntime(env.tr)
	defer env.rt.stopPoolProvisioner()

	if _, ok := env.pool.Get(orphanID); ok {
		t.Fatal("startup reconcile did not recycle/delete orphan lease")
	}
	kept, ok := env.pool.Get(keepID)
	if !ok || kept.State != PoolLeaseStateActive || kept.OwnerKind != PoolOwnerTask {
		t.Fatalf("active lease not kept: ok=%v lease=%+v", ok, kept)
	}

	// 关闭回收不得触碰 claimed/active（任务资源由任务终态清理）。
	env.rt.poolTR = env.tr
	env.rt.recyclePoolLeasesOnShutdown()
	if got, ok := env.pool.Get(keepID); !ok || got.State != PoolLeaseStateActive {
		t.Fatalf("shutdown recycle touched active lease: ok=%v lease=%+v", ok, got)
	}
}

// 自重启交接：PreparePoolHandoff 在旧进程停止补池并回收未认领 Lease；若 spawn/新实例失败
// 回滚继续服务，ResumePoolAfterFailedHandoff 重新启动补池 worker。
func TestSandboxPool_HandoffPreparesAndResumesOnRollback(t *testing.T) {
	env := newPoolClaimTestEnv(t)
	env.tr.SetUseWorktrees(true)
	repo := initRepo(t, testTempDir(t), "main")
	key := env.tr.SandboxPoolKeyForCreate(poolTestWorktreeInput(repo))
	p := poolTestProvisioner(env)
	p.NoteKey(key)
	p.runOnce(context.Background())
	if got := env.pool.List(); len(got) != 1 || got[0].State != PoolLeaseStateReady {
		t.Fatalf("precondition: want 1 ready lease, got %+v", got)
	}
	lease := env.pool.List()[0]

	env.rt.pool = env.pool
	env.rt.poolSize = 1
	env.rt.poolTR = env.tr
	env.rt.poolMu.Lock()
	env.rt.poolProv = p
	env.rt.poolMu.Unlock()

	env.rt.PreparePoolHandoff()
	if got := env.pool.List(); len(got) != 0 {
		t.Fatalf("PreparePoolHandoff left %d pool leases, want 0", len(got))
	}
	if st, err := os.Stat(lease.WorktreePath); err == nil && st.IsDir() {
		t.Fatalf("PreparePoolHandoff left worktree: %s", lease.WorktreePath)
	}
	// 模拟 spawn 失败回滚：补池 worker 应可重新启动（新实例，不携带已消费的 demand 键）。
	env.rt.ResumePoolAfterFailedHandoff()
	env.rt.poolMu.Lock()
	p2 := env.rt.poolProv
	env.rt.poolMu.Unlock()
	if p2 == nil || p2 == p {
		t.Fatalf("ResumePoolAfterFailedHandoff did not start a fresh provisioner: %v", p2)
	}
	env.rt.stopPoolProvisioner()
}
