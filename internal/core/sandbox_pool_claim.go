package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// Phase 2 组 C：预热租约（Prepared Lease）的认领（claim）与 claim commit point + 入口集成。
//
// 第一性原理（docs/notes/sandbox-startup-1s-plan.md §2/§3）：
//   - I3 生命周期绑定 / leaseID=taskID：认领后任务记录直接以 LeaseID 作为 ID 与 LogicalTaskID，
//     worktree / 私有根 / ACL principal（attempt:<leaseID>:<attempt>）/ ACP env 全部自洽，
//     不另建隐藏 task；所有权 Pool→Task 单向且只能发生一次（池行 CAS）。
//   - I6 同仓单会话锁：认领时才取同仓会话锁与项目并发槽；预置/待命不占锁、不占槽。
//     claim 成功后同仓锁由任务终态 CleanupTask 释放；claim 失败路径显式释放。
//   - I8 claim commit point：只有「取锁 → 取槽 → 解除 Bootstrap 隔离 → 绑定 wires/审批策略 →
//     持久化 ACPSessionID + SyncModes/notifySessionBound → 池行 CAS claiming→claimed →
//     claimed→active」全部完成后，才允许发 session/prompt。任一步失败 fail-closed：
//     回收该 Lease（CleanupLeaseArtifacts）+ 任务 fail，绝不在半绑定状态发 prompt。
//   - 未命中 / 进程已死 / CAS 冲突：退回冷启动链（调用方正常走 Start 冷启动），不阻塞创建。

// PoolClaimInput 创建入口用于匹配池 Lease 的输入（与预置端共用 SandboxPoolKeyForCreate 口径）。
type PoolClaimInput struct {
	ProjectPath string
	Worktree    bool
	Agent       string
	Model       string
	Mode        string
}

// pooledSessionManager 是 AgentManager 的池化会话认领能力（可选接口；不改 agentRunner 接口，
// 避免所有测试 fake 被迫加方法）。生产 *agent.AgentManager 实现。
type pooledSessionManager interface {
	ClaimPooledSession(ctx context.Context, taskID, projectID string) error
}

// SetSandboxPool 接入预热租约池（Phase 2；nil = 池化关闭，所有入口走冷启动链）。
func (tr *TaskRunner) SetSandboxPool(pool *PreparedLeasePool) {
	if tr == nil {
		return
	}
	tr.sandboxPoolMu.Lock()
	tr.sandboxPool = pool
	if tr.poolClaims == nil {
		tr.poolClaims = make(map[string]SandboxPoolLease)
	}
	tr.sandboxPoolMu.Unlock()
}

func (tr *TaskRunner) sandboxRuntime() *SandboxRuntime {
	if tr == nil {
		return nil
	}
	tr.sandboxPoolMu.Lock()
	defer tr.sandboxPoolMu.Unlock()
	return tr.sandboxRT
}

func (tr *TaskRunner) pool() *PreparedLeasePool {
	if tr == nil {
		return nil
	}
	tr.sandboxPoolMu.Lock()
	defer tr.sandboxPoolMu.Unlock()
	return tr.sandboxPool
}

// SandboxPoolKeyForCreate 用创建请求参数构造与预置端一致的完整池匹配键：
// canonical 项目路径、布局、agent、model、mode、仓库当前 HEAD（base commit）、
// 策略指纹（审批/免审/模式等运行期设置）。任一维度不同都不命中（退回冷启动），
// 绝不复用配置漂移后的陈旧会话。
func (tr *TaskRunner) SandboxPoolKeyForCreate(in PoolClaimInput) SandboxPoolKey {
	projectPath := strings.TrimSpace(in.ProjectPath)
	if projectPath != "" {
		projectPath = filepath.Clean(sandbox.CanonicalHostPath(projectPath))
	}
	layout := string(sandbox.LayoutProjectRoot)
	if in.Worktree {
		layout = string(sandbox.LayoutWorktree)
	}
	base := ""
	if projectPath != "" {
		if out, err := gitOutput(projectPath, "rev-parse", "HEAD"); err == nil {
			base = strings.TrimSpace(out)
		}
	}
	return SandboxPoolKey{
		ProjectPath:       projectPath,
		Layout:            layout,
		Agent:             strings.ToLower(strings.TrimSpace(in.Agent)),
		Model:             strings.TrimSpace(in.Model),
		Mode:              strings.TrimSpace(in.Mode),
		BaseCommit:        base,
		PolicyFingerprint: tr.sandboxPoolPolicyFingerprint(),
	}.Normalize()
}

// sandboxPoolPolicyFingerprint 固化影响会话行为的运行期设置快照（审批免审/可信配方/
// 本机回退还免审/权限模式/传输路径）：设置页变更后旧 Lease 的键不再匹配 → 不被认领。
func (tr *TaskRunner) sandboxPoolPolicyFingerprint() string {
	h := sha256.New()
	fmt.Fprintf(h, "acp=%v|perm=%s|local=%v|auto=%s|recipes=%s",
		tr.useACP, tr.permissionMode, tr.localExecuteAutoApprove(),
		strings.Join(tr.autoApproveList(), ","), strings.Join(tr.trustedRecipesList(), ","))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// TryClaimPooledSandboxTask 尝试为即将创建的任务认领一个匹配的 ready 池 Lease。
//   - 未命中（池关闭/键不符/过期/CAS 冲突）→ ok=false，调用方退回冷启动，不阻塞创建；
//   - 命中且待命进程存活 → 原子 CAS ready→claiming（generation+1 fencing），记录待 run
//     消费的 claim 并返回租约；调用方必须以 lease.LeaseID 作为新任务 ID/LogicalTaskID，
//     并在 store.Create 失败时调用 AbortPooledClaim；
//   - 命中但待命进程已死 → 回收该 Lease 后按未命中处理（不复用状态不明会话）。
func (tr *TaskRunner) TryClaimPooledSandboxTask(ctx context.Context, in PoolClaimInput) (SandboxPoolLease, bool) {
	if tr == nil || tr.agentMgr == nil {
		return SandboxPoolLease{}, false
	}
	pool := tr.pool()
	if pool == nil {
		return SandboxPoolLease{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := tr.SandboxPoolKeyForCreate(in)
	if err := key.Validate(); err != nil {
		return SandboxPoolLease{}, false
	}
	// miss：未命中/门禁不过 → 登记该键让后台补池（下次同组合命中），返回未命中走冷启动。
	miss := func() (SandboxPoolLease, bool) {
		// pool_claim_overhead 的缺失值语义：冷启动无 ready lease → 不打点并标注。
		tr.skipPoolMetric(MetricPoolClaimOverhead, "", PoolMetricMissingNoReadyLease,
			zap.String("project", key.ProjectPath))
		tr.noteSandboxPoolDemand(key)
		return SandboxPoolLease{}, false
	}
	// 池中没有该键的可用 ready Lease：直接登记需求（冷启动后补池）并返回未命中，
	// 不做门禁/doctor/git 检查，避免池空时给每次冷启动任务增加额外开销。
	if pool.ReadyCount(key) == 0 {
		return miss()
	}
	// 组 D：认领门禁（租约无关部分）。任一项不过按未命中走冷启动链（冷启动会以同一门禁
	// fail-closed），绝不消耗待命 Lease、绝不跳过安全门。
	preflight := &model.Task{
		ID: "pool-claim-preflight", ProjectPath: key.ProjectPath,
		Agent: key.Agent, Model: key.Model, Mode: key.Mode,
		Worktree:    strings.EqualFold(key.Layout, string(sandbox.LayoutWorktree)),
		SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	if err := tr.sandboxGate(preflight); err != nil {
		return miss()
	}
	if err := tr.sandboxMixedModeGate(preflight); err != nil {
		return miss()
	}
	if err := checkSandboxGitHygienePreWorktree(ctx, preflight); err != nil {
		return miss()
	}
	rt := tr.sandboxRuntime()
	if rt == nil {
		return miss()
	}
	if err := rt.ensureDoctorFresh(ctx); err != nil {
		tr.logger.Warn("sandbox pool claim: doctor gate rejected", zap.Error(err))
		return miss()
	}
	lease, ok, err := pool.Claim(key)
	if err != nil || !ok {
		return miss()
	}
	// pool_claim_overhead：起点 = ready lease 池行 created_at，终点 = claim 完成
	// （ready→claiming CAS 成功）；leaseID 即池命中任务的 taskID，数值可从日志读出。
	tr.logPoolMetric(MetricPoolClaimOverhead, lease.LeaseID, lease.CreatedAt, time.Now(),
		zap.String("lease", lease.LeaseID), zap.String("project", key.ProjectPath))
	claimTask := poolLeaseTaskForClaim(lease)
	// 认领后门禁（Lease 侧）：目录/布局仍成立、git 卫生仍通过；失败回收 Lease 按未命中处理。
	if err := tr.verifyPooledClaimGates(ctx, lease, claimTask); err != nil {
		tr.logger.Warn("sandbox pool claim: lease gate rejected; recycling lease",
			zap.String("lease", lease.LeaseID), zap.Error(err))
		_ = tr.cleanupPoolLease(ctx, lease, "claim_gate_failed")
		return SandboxPoolLease{}, false
	}
	adapter := tr.agentMgr.Adapter(lease.LeaseID)
	if adapter == nil || adapterDead(adapter) {
		tr.logger.Warn("sandbox pool claim: pooled session is not alive; recycling lease",
			zap.String("lease", lease.LeaseID))
		_ = tr.cleanupPoolLease(ctx, lease, "pooled_session_dead")
		return SandboxPoolLease{}, false
	}
	tr.sandboxPoolMu.Lock()
	if tr.poolClaims == nil {
		tr.poolClaims = make(map[string]SandboxPoolLease)
	}
	tr.poolClaims[lease.LeaseID] = lease
	tr.sandboxPoolMu.Unlock()
	// 认领消耗了一份待命 Lease：登记该键让 worker 在同仓空闲时补池。
	tr.noteSandboxPoolDemand(key)
	return lease, true
}

// PoolLeaseTaskForTransport 返回池 Lease 对应的候选 task（无任务记录时供沙箱传输工厂解析）。
// 池预置阶段只有池行（leaseID=未来 taskID）尚无 Task 记录；OpenPooled 的沙箱传输需要
// 按 taskID 解析写根/拒绝列表，因此允许从池行构造同口径 task。非池 lease 返回 false。
func (rt *SandboxRuntime) PoolLeaseTaskForTransport(leaseID string) (*model.Task, bool) {
	if rt == nil {
		return nil, false
	}
	leaseID = strings.TrimSpace(leaseID)
	if leaseID == "" {
		return nil, false
	}
	rt.poolMu.Lock()
	p := rt.pool
	rt.poolMu.Unlock()
	if p == nil {
		return nil, false
	}
	l, ok := p.Get(leaseID)
	if !ok {
		return nil, false
	}
	return poolLeaseTaskForClaim(l), true
}

// poolLeaseTaskForClaim 用池 Lease 构造与真实任务同路径/同身份（ID=LeaseID）的候选 task，
// 供认领门禁/布局校验使用（不入库）。
func poolLeaseTaskForClaim(l SandboxPoolLease) *model.Task {
	attempt := model.NormalizeAttempt(l.Attempt)
	return &model.Task{
		ID:            l.LeaseID,
		LogicalTaskID: l.LeaseID,
		ProjectID:     ProjectIDFromPath(l.Key.ProjectPath),
		ProjectPath:   l.Key.ProjectPath,
		WorktreePath:  l.WorktreePath,
		Worktree:      strings.EqualFold(l.Key.Layout, string(sandbox.LayoutWorktree)),
		Agent:         l.Key.Agent,
		Model:         l.Key.Model,
		Mode:          l.Key.Mode,
		SandboxMode:   model.SandboxModeSandbox,
		Attempt:       attempt,
	}
}

// verifyPooledClaimGates 校验池 Lease 在认领时刻仍满足进入沙箱的前置条件（fail-closed）：
// Lease 自己的 worktree 目录存在、静态准入（agent/transport）、混合模式互斥、provider
// 已配置、git 卫生。任何一项不满足都不得把待命会话移交给任务。
func (tr *TaskRunner) verifyPooledClaimGates(ctx context.Context, lease SandboxPoolLease, task *model.Task) error {
	if tr == nil || task == nil {
		return errors.New("sandbox pool claim gate: nil task")
	}
	if lease.LeaseID == "" || lease.LeaseID != task.ID {
		return errors.New("sandbox pool claim gate: lease/task id mismatch")
	}
	wt := strings.TrimSpace(task.WorktreePath)
	if wt == "" {
		return errors.New("sandbox pool claim gate: pooled lease has no worktree path")
	}
	if st, err := os.Stat(wt); err != nil || !st.IsDir() {
		return fmt.Errorf("sandbox pool claim gate: pooled worktree unavailable: %s", wt)
	}
	if err := tr.sandboxGate(task); err != nil {
		return err
	}
	if err := tr.sandboxMixedModeGate(task); err != nil {
		return err
	}
	if err := tr.sandboxProviderConfiguredGate(task); err != nil {
		return err
	}
	if err := checkSandboxGitHygiene(ctx, task); err != nil {
		return fmt.Errorf("sandbox git hygiene: %w", err)
	}
	return nil
}

// AbortPooledClaim 创建入口在认领成功后建任务记录失败等场景调用：撤销待消费的 claim
// 并回收该 Lease 的产物（池行→recycled→删除、停进程、撤 ACL/secret、删私有根/worktree）。
// 幂等：leaseID 不在待消费表时仍按池行描述回收（不存在则 no-op）。
func (tr *TaskRunner) AbortPooledClaim(ctx context.Context, leaseID, reason string) {
	if tr == nil {
		return
	}
	leaseID = strings.TrimSpace(leaseID)
	if leaseID == "" {
		return
	}
	tr.sandboxPoolMu.Lock()
	lease, ok := tr.poolClaims[leaseID]
	delete(tr.poolClaims, leaseID)
	tr.sandboxPoolMu.Unlock()
	if !ok {
		if pool := tr.pool(); pool != nil {
			cur, exists := pool.Get(leaseID)
			if !exists {
				return
			}
			lease = cur
		} else {
			return
		}
	}
	if strings.TrimSpace(reason) == "" {
		reason = "abort_claim"
	}
	if err := tr.cleanupPoolLease(ctx, lease, reason); err != nil {
		tr.logger.Warn("sandbox pool abort claim cleanup failed",
			zap.String("lease", leaseID), zap.String("reason", reason), zap.Error(err))
	}
}

func (tr *TaskRunner) takePoolClaim(taskID string) (SandboxPoolLease, bool) {
	if tr == nil {
		return SandboxPoolLease{}, false
	}
	taskID = strings.TrimSpace(taskID)
	tr.sandboxPoolMu.Lock()
	defer tr.sandboxPoolMu.Unlock()
	lease, ok := tr.poolClaims[taskID]
	if ok {
		delete(tr.poolClaims, taskID)
	}
	return lease, ok
}

// poolReclaimDeps 构造池 Lease 回收所需的外部动作（停池化 ACP 进程、删该 Lease 的 worktree）。
func (tr *TaskRunner) poolReclaimDeps() PoolReclaimDeps {
	return PoolReclaimDeps{
		TerminateProcess: func(ctx context.Context, l PoolLeaseArtifacts) error {
			if tr.agentMgr == nil {
				return nil
			}
			// adapter.Close 内部用 context.Background()，可能等一个不退出进程。
			// 交接回收不能无限期挂在这上面：ctx 到期即返回明确错误，池行保持
			// recycling 由后续对账重试；CloseWithReason 幂等，迟到完成也安全。
			done := make(chan error, 1)
			go func() {
				done <- tr.agentMgr.CloseWithReason(l.TaskID, agent.SessionClosePooled)
			}()
			select {
			case err := <-done:
				return err
			case <-ctx.Done():
				return fmt.Errorf("sandbox pool cleanup: terminate lease process timed out: %w", ctx.Err())
			}
		},
		RemoveWorktree: func(ctx context.Context, l PoolLeaseArtifacts) error {
			if tr.wm == nil {
				return errors.New("sandbox pool cleanup: worktree manager unavailable")
			}
			return tr.wm.Cleanup(ctx, &model.Project{ID: "sandbox-pool", RepoPath: l.ProjectPath}, l.TaskID, l.WorktreePath)
		},
	}
}

// cleanupPoolLease 回收一个池 Lease 的全部宿主侧产物（CleanupLeaseArtifacts；幂等、可重试）。
func (tr *TaskRunner) cleanupPoolLease(ctx context.Context, lease SandboxPoolLease, reason string) error {
	rt := tr.sandboxRuntime()
	pool := tr.pool()
	if rt == nil || pool == nil {
		return errors.New("sandbox pool cleanup: runtime or pool unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	artifacts := PoolLeaseArtifactsFromLease(lease)
	return rt.CleanupLeaseArtifacts(ctx, artifacts, pool, tr.poolReclaimDeps())
}

// runClaimedSandboxACP 已认领池 Lease 的执行路径：跳过冷启动预置链（doctor/物化/Open/
// fs-helper/w2 均已在预置期完成），按 claim commit point 顺序完成移交后才发 prompt。
func (tr *TaskRunner) runClaimedSandboxACP(parentCtx context.Context, task *model.Task, lease SandboxPoolLease, resumePrompt, turnModel string, images []agent.ImageInput) {
	tr.logger.Debug("runACP: claimed pooled lease",
		zap.String("task", task.ID), zap.String("lease", lease.LeaseID),
		zap.Uint64("generation", lease.Generation))
	failClaim := func(stage string, err error) {
		tr.logger.Warn("sandbox pool claim failed (fail-closed)",
			zap.String("task", task.ID), zap.String("lease", lease.LeaseID),
			zap.String("stage", stage), zap.Error(err))
		// 回收该 Lease：停进程 → 撤自己的 ACL/secret → 删私有根/worktree → 池行 recycled/删除。
		if cerr := tr.cleanupPoolLease(context.Background(), lease, "claim_failed:"+stage); cerr != nil {
			tr.logger.Warn("sandbox pool claim cleanup failed",
				zap.String("task", task.ID), zap.String("lease", lease.LeaseID), zap.Error(cerr))
		}
		tr.failTaskWithFailureClass(task.ID,
			"sandbox pool claim: "+stage+": "+tr.sandboxSafeErrText(task, err.Error()),
			model.FailureClassSandboxInitFailed)
	}
	rt := tr.sandboxRuntime()
	pool := tr.pool()
	if rt == nil || pool == nil || tr.agentMgr == nil {
		failClaim("precondition", errors.New("sandbox pool runtime or agent manager unavailable"))
		return
	}
	psm, ok := tr.agentMgr.(pooledSessionManager)
	if !ok {
		failClaim("precondition", errors.New("agent manager does not support pooled sessions"))
		return
	}
	// 0) 组 D claim 门禁：认领提交前重验 doctor 新鲜度、静态准入、混合模式互斥、provider、
	//    池 worktree 可用性与 git 卫生。任一项失败 fail-closed：回收 Lease + 任务 failed，
	//    绝不发 prompt（I8：门禁不得因池命中而跳过）。
	if err := rt.ensureDoctorFresh(parentCtx); err != nil {
		failClaim("doctor", err)
		return
	}
	if err := tr.sandboxInitGate(task); err != nil {
		failClaim("provider", err)
		return
	}
	if err := tr.verifyPooledClaimGates(parentCtx, lease, task); err != nil {
		failClaim("gates", err)
		return
	}

	// 1) 同仓单会话锁：认领时才取（预置/待命不持有）。成功后不在此处释放：
	//    与冷启动路径一致，由任务终态 CleanupTask 的 defer releaseRepoSessionLock 释放。
	if _, err := rt.acquireRepoSessionLock(parentCtx, task); err != nil {
		failClaim("repo_session_lock", err)
		return
	}
	// 2) 项目并发槽：认领时才取（预置不占槽）。
	if err := psm.ClaimPooledSession(parentCtx, task.ID, task.ProjectID); err != nil {
		failClaim("project_slot", err)
		return
	}
	// 3) 适配器存活 + 解除 Bootstrap 隔离（I8：认领提交前不得发 prompt）。
	adapter := tr.agentMgr.Adapter(task.ID)
	if adapter == nil || adapterDead(adapter) {
		failClaim("adapter", errors.New("pooled adapter is missing or exited"))
		return
	}
	setter, ok := adapter.(agent.BootstrapModeSetter)
	if !ok || !setter.SetBootstrapMode(false) {
		failClaim("bootstrap_release", agent.ErrBootstrapMode)
		return
	}
	// 4) 绑定 wires / 审批策略：运行期设置（autoApprove/trustedRecipes/localExecute）此刻固化。
	tr.bindPoolClaimedWires(task, adapter)
	if err := claimProbeCheck("handler_switch_after"); err != nil {
		failClaim("probe_handler_switch_after", err)
		return
	}
	// 5) 持久化真实 session ID、同步 modes、通知绑定（与 ensureACPSession 同口径）。
	if realSid := adapter.RealSessionID(tr.agentMgr.SessionID(task.ID)); realSid != "" {
		_, _ = tr.store.Update(task.ID, func(t *model.Task) bool {
			if t.ACPSessionID != realSid {
				t.ACPSessionID = realSid
				return true
			}
			return false
		})
		if err := claimProbeCheck("acp_session_id_persisted_after"); err != nil {
			failClaim("probe_acp_session_id_persisted_after", err)
			return
		}
		tr.notifySessionBound(task.ID, realSid)
	}
	SyncModesFromAdapter(tr.store, tr.bus, task.ID, adapter)
	if err := claimProbeCheck("notify_session_bound_after"); err != nil {
		failClaim("probe_notify_session_bound_after", err)
		return
	}
	// 6) claim commit point：CAS claiming→claimed（所有权 Pool→Task，lease_id=task_id），
	//    再 claimed→active（任务开始执行）。CAS 失败 = generation/状态被对账改写 → fail-closed。
	if err := claimProbeCheck("claim_commit_before"); err != nil {
		failClaim("probe_claim_commit_before", err)
		return
	}
	claimed, err := pool.MarkClaimed(lease.LeaseID, lease.Generation)
	if err != nil {
		failClaim("mark_claimed", err)
		return
	}
	if _, err := pool.Activate(lease.LeaseID, claimed.Generation); err != nil {
		failClaim("activate", err)
		return
	}
	// 6.5) Feedback P0 baseline：认领提交后、prompt 前捕获（project_root 活工作区必须
	//     在此刻捕获；worktree 布局与冷启动同口径，失败不影响主流程）。
	tr.captureBaseline(task.ID)
	// 7) 全部提交完成后才发 prompt（session/prompt → 调用模型 API）。
	prompt := strings.TrimSpace(task.Prompt)
	if rp := strings.TrimSpace(resumePrompt); rp != "" {
		prompt = rp
	}
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	tr.runACPTurn(ctx, task, prompt, true, turnModel, images)
	if err := claimProbeCheck("prompt_after"); err != nil {
		tr.logger.Warn("sandbox pool claim probe injected failure after prompt",
			zap.String("task", task.ID), zap.Error(err))
	}
}

// ClaimProbeStage 是 P3 认领原子性真机探针的故障注入接缝（默认 nil，生产零行为变化）。
// 仅由构建标签 p3probe 的探针设置；返回非 nil 错误表示在该阶段模拟崩溃/失败，
// 用于验证「不重复建任务/事件、不重复绑定、不双认领、已认领不回池、未完成认领可可靠回收」。
var ClaimProbeStage func(stage string) error

func claimProbeCheck(stage string) error {
	if ClaimProbeStage == nil {
		return nil
	}
	return ClaimProbeStage(stage)
}

// bindPoolClaimedWires 认领提交时绑定与 ensureACPSession 相同的 wires/审批策略。
// （预置期不绑定：审批策略/免审名单在 WirePermission 构造时固化，必须到认领时才取当前值。）
func (tr *TaskRunner) bindPoolClaimedWires(task *model.Task, adapter agent.AgentAdapter) {
	dh := WireContentDelta(adapter, tr.bus, tr.store, task.ID)
	ph := WirePermission(adapter, tr.bus, tr.store, task.ID, tr.notify, tr.permTimeout, tr.autoApproveList(), tr.logger)
	tr.configurePermissionWire(ph)
	ph.SetAuditSink(tr.auditSinkRef())
	ph.SetTrustedRecipes(tr.trustedRecipesList())
	ph.SetLocalExecuteAutoApprove(tr.localExecuteAutoApprove())
	tr.applyPermissionWireDecorator(task, ph)
	th := WireToolCall(adapter, tr.bus, tr.store, task.ID)
	uh := WireUsage(adapter, tr.bus, tr.store, task.ID)
	gh := WireGoal(adapter, tr.bus, tr.store, task.ID, tr.logger)
	plh := WirePlan(adapter, tr.bus, tr.store, task.ID, tr.logger)
	mh := WireMode(adapter, tr.bus, tr.store, task.ID, tr.logger)
	tr.setWires(task.ID, dh, ph, th, uh, gh, plh, mh)
}
