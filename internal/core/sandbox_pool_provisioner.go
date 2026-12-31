package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// Phase 2 组 D：预热租约（Prepared Lease）池的后台预置 worker（补池 / TTL 回收 / 失败重试）。
//
// 不变量（docs/notes/sandbox-startup-1s-plan.md §2/§3）：
//   - I3 生命周期绑定：每个待命 Lease 有独立 leaseID（= 未来 taskID）、独立 worktree/私有根/
//     Attempt principal；所有权在 ready 态属于池（OwnerKind=pool）。
//   - I6 同仓单会话锁：预置只在「仓库元数据写」短临界区内持有同仓锁（建 worktree、
//     lease 物化/共享根、w2 快照），返回 ready 前释放；待命态不持锁、不占项目并发槽。
//   - 补池限同仓空闲（G2 闸门）：同项目存在活跃任务（pending/running/waiting_input）
//     或混合模式活跃任务时不预置，避免未真机验证的「补池与在途任务并发 srt-win ACL」。
//   - 布局闸门（G1/P1）：worktree 与 project_root 两种布局均可预置。
//     project_root 布局共享项目根（LeaseGrant.Shared=true）在单 holder 单进程下由 ACL 后端
//     per-(principal,path) 引用计数保护（P1 真机探针 5/5、P4 4/4 已过）；跨 holder 共享根
//     回收隔离（G2）仍保持关闭——补池仍只在同仓空闲时进行。
//   - fail-closed：任一步失败回收该 Lease 全部产物（CleanupLeaseArtifacts），不留半成品；
//     预置失败对该键退避重试，不阻塞服务/任务创建。

const (
	sandboxPoolWorkerTickInterval     = 30 * time.Second
	sandboxPoolProvisionRetryInterval = 30 * time.Second
)

// sandboxPoolLayoutAllowed 允许池化的布局：worktree 与 project_root（G1 解禁）。
func sandboxPoolLayoutAllowed(layout string) bool {
	l := strings.ToLower(strings.TrimSpace(layout))
	return l == string(sandbox.LayoutWorktree) || l == string(sandbox.LayoutProjectRoot)
}

// pooledSessionOpener 是 AgentManager 的池化会话预置能力（可选接口；生产 *agent.AgentManager 实现）。
type pooledSessionOpener interface {
	OpenPooled(ctx context.Context, taskID, projectID string, cfg agent.SessionConfig) (agent.AgentAdapter, bool, error)
}

func sandboxPoolKeyIdentity(key SandboxPoolKey) string {
	n := key.Normalize()
	return strings.Join([]string{
		strings.ToLower(n.ProjectPath), n.Layout, n.Agent, n.Model, n.Mode,
		n.BaseCommit, n.PolicyFingerprint, n.SettingsRevision,
	}, "\x00")
}

type sandboxPoolProvisioner struct {
	tr     *TaskRunner
	pool   *PreparedLeasePool
	size   int
	logger *zap.Logger
	now    func() time.Time

	tick          time.Duration
	retryInterval time.Duration
	mu            sync.Mutex
	keys          map[string]SandboxPoolKey
	retryAt       map[string]time.Time
	notify        chan struct{}
	stopCh        chan struct{}
	stopOnce      sync.Once
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	started       bool
}

func newSandboxPoolProvisioner(tr *TaskRunner, pool *PreparedLeasePool, size int, logger *zap.Logger) *sandboxPoolProvisioner {
	if tr == nil || pool == nil || size <= 0 {
		return nil
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	tick := sandboxPoolWorkerTickInterval
	if ttl := pool.TTL(); ttl > 0 && ttl/3 < tick {
		tick = ttl / 3
	}
	if tick < 10*time.Millisecond {
		tick = 10 * time.Millisecond
	}
	return &sandboxPoolProvisioner{
		tr:            tr,
		pool:          pool,
		size:          size,
		logger:        logger,
		now:           time.Now,
		tick:          tick,
		retryInterval: sandboxPoolProvisionRetryInterval,
		keys:          make(map[string]SandboxPoolKey),
		retryAt:       make(map[string]time.Time),
		notify:        make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
	}
}

func (p *sandboxPoolProvisioner) start() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return
	}
	p.started = true
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		t := time.NewTicker(p.tick)
		defer t.Stop()
		for {
			select {
			case <-p.stopCh:
				return
			case <-p.notify:
			case <-t.C:
			}
			p.runOnce(ctx)
		}
	}()
}

func (p *sandboxPoolProvisioner) stop() {
	if p == nil {
		return
	}
	p.stopOnce.Do(func() { close(p.stopCh) })
	p.mu.Lock()
	cancel := p.cancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	p.wg.Wait()
}

// NoteKey 登记一个期望保持预置的池键（真实请求未命中或认领消耗后调用）。
// 仅接受当前允许的布局（worktree）与合法键；不阻塞，由 worker 异步补池。
func (p *sandboxPoolProvisioner) NoteKey(key SandboxPoolKey) {
	if p == nil {
		return
	}
	key = key.Normalize()
	if err := key.Validate(); err != nil {
		return
	}
	if !sandboxPoolLayoutAllowed(key.Layout) {
		return
	}
	id := sandboxPoolKeyIdentity(key)
	p.mu.Lock()
	p.keys[id] = key
	p.mu.Unlock()
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

func (p *sandboxPoolProvisioner) demandKeys() []SandboxPoolKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]SandboxPoolKey, 0, len(p.keys))
	for _, k := range p.keys {
		out = append(out, k)
	}
	return out
}

func (p *sandboxPoolProvisioner) inRetryBackoff(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.retryAt[id]
	return ok && p.now().Before(until)
}

func (p *sandboxPoolProvisioner) markRetry(id string) {
	p.mu.Lock()
	p.retryAt[id] = p.now().Add(p.retryInterval)
	p.mu.Unlock()
}

func (p *sandboxPoolProvisioner) clearRetry(id string) {
	p.mu.Lock()
	delete(p.retryAt, id)
	p.mu.Unlock()
}

// runOnce 执行一轮：回收过期/待重试 Lease → 按需求补池。
func (p *sandboxPoolProvisioner) runOnce(ctx context.Context) {
	if p == nil || p.pool == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// 启动装配早于 SetAgentManager：agent manager 未注入前不预置（已 NoteKey 的键保留，
	// 后续 tick 会补上），避免把「依赖未就绪」误记为预置失败进入退避。
	if p.tr == nil || p.tr.agentMgr == nil {
		return
	}
	p.reapPoolRecyclingAndExpired(ctx)
	if ctx.Err() != nil {
		return
	}
	for _, key := range p.demandKeys() {
		if ctx.Err() != nil {
			return
		}
		id := sandboxPoolKeyIdentity(key)
		if p.inRetryBackoff(id) {
			continue
		}
		if p.tr.sandboxPoolProjectBusy(key.ProjectPath) {
			// G2：同仓有活跃任务时不补池（避免并发补池 ACL 与在途任务抢占）。
			continue
		}
		ok := false
		for ctx.Err() == nil {
			if p.outstanding(key) >= p.size {
				ok = true
				break
			}
			if err := p.provisionOne(ctx, key); err != nil {
				p.logger.Warn("sandbox pool provision failed",
					zap.String("project", key.ProjectPath),
					zap.String("agent", key.Agent),
					zap.String("model", key.Model),
					zap.String("layout", key.Layout),
					zap.Error(err))
				break
			}
			ok = true
		}
		if ok {
			p.clearRetry(id)
		} else {
			p.markRetry(id)
		}
	}
}

func (p *sandboxPoolProvisioner) reapPoolRecyclingAndExpired(ctx context.Context) {
	if _, err := p.pool.ExpireReady(); err != nil {
		p.logger.Warn("sandbox pool expire ready failed", zap.Error(err))
	}
	var recycling []SandboxPoolLease
	var recycled []SandboxPoolLease
	for _, l := range p.pool.List() {
		switch l.State {
		case PoolLeaseStateRecycling:
			recycling = append(recycling, l)
		case PoolLeaseStateRecycled:
			recycled = append(recycled, l)
		}
	}
	for _, l := range recycling {
		if ctx.Err() != nil {
			return
		}
		if err := p.tr.cleanupPoolLease(ctx, l, "pool_reconcile_retry"); err != nil {
			p.logger.Warn("sandbox pool recycle failed; keep recycling for retry",
				zap.String("lease", l.LeaseID), zap.Error(err))
			continue
		}
		if err := p.pool.Delete(l.LeaseID); err != nil {
			p.logger.Warn("sandbox pool delete recycled row failed",
				zap.String("lease", l.LeaseID), zap.Error(err))
		}
	}
	for _, l := range recycled {
		if ctx.Err() != nil {
			return
		}
		if err := p.pool.Delete(l.LeaseID); err != nil {
			p.logger.Warn("sandbox pool delete audit row failed",
				zap.String("lease", l.LeaseID), zap.Error(err))
		}
	}
}

// outstanding 统计该键当前占用目标名额的 Lease 数：building（预置中）+ 未过期的 ready。
func (p *sandboxPoolProvisioner) outstanding(key SandboxPoolKey) int {
	now := p.now().UTC()
	n := 0
	for _, l := range p.pool.List() {
		if !l.Key.equal(key) {
			continue
		}
		switch l.State {
		case PoolLeaseStateBuilding:
			n++
		case PoolLeaseStateReady:
			if !l.ExpiresAt.IsZero() && l.ExpiresAt.After(now) {
				n++
			}
		}
	}
	return n
}

// provisionOne 预置一个完整待命 Lease：worktree（短临界区持同仓锁）→ Attempt 激活 →
// LeasePlan 物化（secret deny 先于 allow）→ w2 快照 → 释放同仓锁 → fs-helper →
// OpenPooled（Bootstrap 隔离 + initialize/auth/session/new）→ CAS ready。
// 任一步失败 fail-closed 回收全部产物，不留下半成品/状态不明会话。
func (p *sandboxPoolProvisioner) provisionOne(ctx context.Context, key SandboxPoolKey) (err error) {
	if p == nil || p.tr == nil || p.pool == nil {
		return errors.New("sandbox pool provisioner is not configured")
	}
	tr := p.tr
	rt := tr.sandboxRuntime()
	if rt == nil || tr.agentMgr == nil {
		return errors.New("sandbox pool provision: runtime or agent manager unavailable")
	}
	key = key.Normalize()
	if err := key.Validate(); err != nil {
		return err
	}
	layout := strings.ToLower(strings.TrimSpace(key.Layout))
	if !sandboxPoolLayoutAllowed(layout) {
		return fmt.Errorf("sandbox pool provision: layout %q is not enabled for pooling", layout)
	}
	isWorktree := layout == string(sandbox.LayoutWorktree)
	if isWorktree && (!tr.useWorktrees || tr.wm == nil) {
		return errors.New("sandbox pool provision: worktree layout requires use_worktrees and worktree manager")
	}
	leaseID := uuid.NewString()
	projectID := ProjectIDFromPath(key.ProjectPath)
	project := &model.Project{ID: projectID, RepoPath: key.ProjectPath}
	worktreePath := key.ProjectPath
	if isWorktree {
		var werr error
		worktreePath, werr = WorktreePathFor(tr.wm.worktreeBase, project, leaseID)
		if werr != nil {
			return fmt.Errorf("sandbox pool provision: resolve worktree path: %w", werr)
		}
	}
	task := &model.Task{
		ID:            leaseID,
		LogicalTaskID: leaseID,
		ProjectID:     projectID,
		ProjectPath:   key.ProjectPath,
		WorktreePath:  worktreePath,
		Worktree:      isWorktree,
		Agent:         key.Agent,
		Model:         key.Model,
		Mode:          key.Mode,
		SandboxMode:   model.SandboxModeSandbox,
		Attempt:       1,
	}

	// 1) 准入门禁（与冷启动同口径）：不通过就不产生任何副作用。
	if err := tr.sandboxGate(task); err != nil {
		return err
	}
	if err := tr.sandboxMixedModeGate(task); err != nil {
		return err
	}
	if err := tr.sandboxProviderConfiguredGate(task); err != nil {
		return err
	}
	if err := checkSandboxGitHygienePreWorktree(ctx, task); err != nil {
		return fmt.Errorf("sandbox git hygiene: %w", err)
	}
	if err := rt.ensureDoctorFresh(ctx); err != nil {
		return err
	}

	// 2) 池行 building（先登记，后续任一步失败都可按行回收；崩溃后由启动对账回收）。
	dataRoot := strings.TrimSpace(rt.dataRoot)
	if dataRoot == "" {
		dataRoot = tr.sandboxDataRoot
	}
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, leaseID, 1)
	lease, err := p.pool.Provisioning(leaseID, key, key.ProjectPath, worktreePath, privateRoot, 1)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if done {
			return
		}
		reason := "pool_provision_failed"
		if err != nil {
			reason += ":" + err.Error()
		}
		p.cleanupFailedProvision(lease, reason)
	}()

	// 3) 仓库元数据写短临界区：同仓会话锁仅覆盖建 worktree / 租约物化+共享根 / w2 快照，
	//    之后立即释放（I6：ready 待命态不得持锁）。
	newlyLocked, lerr := rt.acquireRepoSessionLock(ctx, task)
	if lerr != nil {
		return lerr
	}
	locked := newlyLocked
	defer func() {
		if locked {
			rt.releaseRepoSessionLock(task)
		}
	}()
	gitCtx := withHostGitAllowedTask(ctx, leaseID)
	if isWorktree {
		if _, cerr := tr.wm.Create(gitCtx, project, leaseID); cerr != nil {
			return fmt.Errorf("create worktree: %w", cerr)
		}
	}
	id := sandbox.NewAttemptIdentity(leaseID, leaseID, 1)
	if aerr := rt.attempts.Activate(id); aerr != nil {
		return fmt.Errorf("activate attempt: %w", aerr)
	}
	if merr := rt.MaterializePoolLease(ctx, task); merr != nil {
		return fmt.Errorf("materialize pool lease: %w", merr)
	}
	if !tr.concurrentRepoAllowed() {
		if _, werr := StartW2Attempt(gitCtx, worktreePath, task, tr.auditSinkRef()); werr != nil {
			return fmt.Errorf("sandbox w2: %w", werr)
		}
	}
	if locked {
		rt.releaseRepoSessionLock(task)
		locked = false
	}

	// 4) fs-helper 启动（沙箱文件系统 provider）与池化 ACP 会话（Bootstrap 隔离）。
	if gerr := tr.sandboxInitGate(task); gerr != nil {
		return gerr
	}
	env, eerr := tr.buildSandboxTaskEnv(task)
	if eerr != nil {
		return fmt.Errorf("build sandbox env: %w", eerr)
	}
	cfg := agent.SessionConfig{
		Cwd: worktreePath, Agent: task.Agent, TaskID: leaseID,
		Model: task.Model, Mode: task.Mode,
		Sandbox: true, SandboxEnv: env, Attempt: 1,
	}
	if fs := tr.sandboxFilesystem(task); fs != nil {
		cfg.SandboxFS = sandboxFileSystemAdapter{fs: fs}
	}
	opener, ok := tr.agentMgr.(pooledSessionOpener)
	if !ok {
		return errors.New("sandbox pool provision: agent manager does not support pooled sessions")
	}
	if _, _, oerr := opener.OpenPooled(ctx, leaseID, project.ID, cfg); oerr != nil {
		return fmt.Errorf("open pooled session: %w", oerr)
	}
	// 5) CAS ready（进入待命；TTL 从此计时）。失败时由 defer 回收（含关闭池化会话）。
	ready, rerr := p.pool.MarkReady(leaseID)
	if rerr != nil {
		return rerr
	}
	done = true
	p.logger.Info("sandbox pool lease ready",
		zap.String("lease", ready.LeaseID),
		zap.String("project", key.ProjectPath),
		zap.String("layout", key.Layout),
		zap.String("agent", key.Agent),
		zap.String("model", key.Model),
		zap.Duration("ttl", p.pool.TTL()),
		zap.Time("expires_at", ready.ExpiresAt))
	return nil
}

func (p *sandboxPoolProvisioner) cleanupFailedProvision(lease SandboxPoolLease, reason string) {
	if p == nil || p.tr == nil || p.pool == nil {
		return
	}
	ctx := context.Background()
	if err := p.tr.cleanupPoolLease(ctx, lease, reason); err != nil {
		p.logger.Warn("sandbox pool provision cleanup failed (left for reconciler)",
			zap.String("lease", lease.LeaseID), zap.Error(err))
		return
	}
	if cur, ok := p.pool.Get(lease.LeaseID); ok && cur.State == PoolLeaseStateRecycled {
		if derr := p.pool.Delete(lease.LeaseID); derr != nil {
			p.logger.Warn("sandbox pool delete failed provision row failed",
				zap.String("lease", lease.LeaseID), zap.Error(derr))
		}
	}
}

// sandboxPoolProjectBusy 报告该仓库当前是否有活跃任务（含非沙箱；mixedModeStatusActive
// 口径：planned/终态不算，pending/running/waiting_input/空状态算）。补池限同仓空闲。
func (tr *TaskRunner) sandboxPoolProjectBusy(projectPath string) bool {
	if tr == nil || tr.store == nil || strings.TrimSpace(projectPath) == "" {
		return true
	}
	for _, t := range tr.store.List() {
		if t == nil || !mixedModeStatusActive(t.Status) {
			continue
		}
		if samePoolHostPath(t.ProjectPath, projectPath) {
			return true
		}
	}
	return false
}

// noteSandboxPoolDemand 把真实请求的池键登记给后台补池 worker（未启用/无 worker 时 no-op）。
func (tr *TaskRunner) noteSandboxPoolDemand(key SandboxPoolKey) {
	if tr == nil {
		return
	}
	rt := tr.sandboxRuntime()
	if rt == nil {
		return
	}
	rt.notePoolDemand(key)
}

func (rt *SandboxRuntime) notePoolDemand(key SandboxPoolKey) {
	if rt == nil {
		return
	}
	rt.poolMu.Lock()
	p := rt.poolProv
	rt.poolMu.Unlock()
	if p != nil {
		p.NoteKey(key)
	}
}

// attachPoolRuntime 启动时接入池：设置 runner 池、回收上次遗留的池 Lease（对账）、
// 启动后台补池 worker，并对仍由活跃任务持有的键补池。
func (rt *SandboxRuntime) attachPoolRuntime(tr *TaskRunner) {
	if rt == nil || tr == nil || rt.pool == nil || rt.poolSize <= 0 {
		return
	}
	rt.poolMu.Lock()
	rt.poolTR = tr
	if rt.poolProv != nil {
		rt.poolMu.Unlock()
		return
	}
	rt.poolMu.Unlock()
	tr.SetSandboxPool(rt.pool)
	ctx := context.Background()
	report, rerr := rt.ReconcilePoolLeasesOnStartup(ctx, rt.pool, ActiveSandboxAttempts(tr.store), tr.poolReclaimDeps())
	if rerr != nil {
		rt.logger.Warn("sandbox pool startup reconcile finished with failures",
			zap.Int("kept", len(report.Kept)), zap.Int("recycled", len(report.Recycled)),
			zap.Int("deleted", len(report.Deleted)), zap.Int("failed", len(report.Failed)), zap.Error(rerr))
	} else {
		rt.logger.Info("sandbox pool startup reconcile",
			zap.Int("kept", len(report.Kept)), zap.Int("recycled", len(report.Recycled)),
			zap.Int("deleted", len(report.Deleted)))
	}
	rt.startPoolProvisioner(tr)
	// 活跃任务持有的 Lease 键代表最近需求：重启后按同一键补池（同仓空闲时）。
	rt.poolMu.Lock()
	p := rt.poolProv
	rt.poolMu.Unlock()
	if p == nil {
		return
	}
	for _, id := range report.Kept {
		if l, ok := rt.pool.Get(id); ok {
			p.NoteKey(l.Key)
		}
	}
}

func (rt *SandboxRuntime) startPoolProvisioner(tr *TaskRunner) {
	if rt == nil || tr == nil || rt.pool == nil || rt.poolSize <= 0 {
		return
	}
	rt.poolMu.Lock()
	if rt.poolProv != nil {
		rt.poolMu.Unlock()
		return
	}
	rt.poolMu.Unlock()
	p := newSandboxPoolProvisioner(tr, rt.pool, rt.poolSize, rt.logger)
	if p == nil {
		return
	}
	rt.poolMu.Lock()
	if rt.poolProv != nil {
		rt.poolMu.Unlock()
		return
	}
	rt.poolProv = p
	rt.poolMu.Unlock()
	p.start()
}

// ResumePoolAfterFailedHandoff 自重启 spawn 失败/新实例未就绪、旧进程回滚继续服务时调用：
// 重新启动被 PreparePoolHandoff 停掉的补池 worker（新实例已取消，可以继续预置；需求键
// 会在后续请求未命中时重新登记）。幂等。
func (rt *SandboxRuntime) ResumePoolAfterFailedHandoff() {
	if rt == nil || rt.pool == nil {
		return
	}
	rt.poolMu.Lock()
	tr := rt.poolTR
	rt.poolProv = nil
	rt.poolMu.Unlock()
	if tr != nil {
		rt.startPoolProvisioner(tr)
	}
}

// PreparePoolHandoff 自重启交接前由旧进程调用：停掉补池 worker 并回收本进程预置但未认领
// 的池 Lease（终止池化 ACP 进程/撤 ACL/删 worktree/删行）。必须在释放审计库写者锁与
// 启动新实例之前调用——新实例的 AgentManager 不认识旧进程的池化进程，若不先清，新实例
// 的启动对账会在旧进程仍存活时撤 ACL/删目录（违背「先终止进程再撤权限」顺序）。
// 幂等；已认领/活跃 Lease（Owner=task）不触碰。
func (rt *SandboxRuntime) PreparePoolHandoff() {
	if rt == nil {
		return
	}
	rt.stopPoolProvisioner()
	rt.recyclePoolLeasesOnShutdown()
}

func (rt *SandboxRuntime) stopPoolProvisioner() {
	if rt == nil {
		return
	}
	rt.poolMu.Lock()
	p := rt.poolProv
	rt.poolMu.Unlock()
	if p != nil {
		p.stop()
	}
}

// recyclePoolLeasesOnShutdown 关停时回收本进程预置但尚未被认领的池 Lease（building/ready/
// claiming/recycling）：在旧进程还持有 AgentManager 会话与 worktree manager 时同步终止
// 池化进程、撤 ACL、删私有根/worktree 并删除池行，保证自重启交接后新实例不背负旧进程
// 的待命会话（自重启交接：旧进程 Close → 池清空 → 新进程启动对账无残留）。
// 已认领/活跃（claimed/active，Owner=task）的 Lease 归任务生命周期，不在此处触碰。
func (rt *SandboxRuntime) recyclePoolLeasesOnShutdown() {
	if rt == nil || rt.pool == nil {
		return
	}
	rt.poolMu.Lock()
	tr := rt.poolTR
	rt.poolMu.Unlock()
	if tr == nil {
		return
	}
	ctx := context.Background()
	var leases []SandboxPoolLease
	for _, l := range rt.pool.List() {
		switch l.State {
		case PoolLeaseStateBuilding, PoolLeaseStateReady, PoolLeaseStateClaiming, PoolLeaseStateRecycling:
			leases = append(leases, l)
		}
	}
	for _, l := range leases {
		if err := tr.cleanupPoolLease(ctx, l, "runtime_shutdown"); err != nil {
			rt.logger.Warn("sandbox pool shutdown cleanup failed",
				zap.String("lease", l.LeaseID), zap.String("state", l.State), zap.Error(err))
			continue
		}
		if _, ok := rt.pool.Get(l.LeaseID); ok {
			if err := rt.pool.Delete(l.LeaseID); err != nil {
				rt.logger.Warn("sandbox pool shutdown delete row failed",
					zap.String("lease", l.LeaseID), zap.Error(err))
			}
		}
	}
}
