package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// poolLeaseCleanupTimeout 是**单条**池 Lease 回收的硬上限（交接关键路径超时隔离）。
//
// 为什么需要它：PreparePoolHandoff 在 beforeSpawn 里同步跑 recyclePoolLeasesOnShutdown，
// 而后者用 context.Background()；一旦 TerminateProcess / apply.RevokeTask / srt-win
// acl forget 卡住，旧实例既不让出端口、也走不到 WaitAfterRelease 的 restart-ready
// 超时回滚（2026-12-26「池 + recycling 行」卡死）。给每条 Lease 一个上限后，
// 慢的那条保持 recycling 供下次对账重试，其余 Lease 与整条交接链继续推进。
//
// 必须显著小于 restartHandoffTimeout（旧实例准备阶段总时限）与 restartReadyTimeout。
const poolLeaseCleanupTimeout = 8 * time.Second

// Phase 2 组 B：预热租约（Prepared Lease）的回收原语与跨账本启动对账。
//
// 不变量（docs/notes/sandbox-startup-1s-plan.md §2）：
//   - I3 生命周期绑定：每个池 Lease 的写权限/ACL/私有根/worktree 只属于它自己的
//     owner/principal（lease_id=task_id，principal=attempt:<lease_id>:<attempt>）；回收只
//     撤销它自己的 principal 与产物，绝不触碰其他 Lease 或活跃任务。
//   - I7 共享根引用计数：仓库共享根（SharedRootLedger：.git/objects、refs/logs heads/task）
//     是「每仓一次授予、永不 forget」的持久授权，不属于任何 Lease 的回收范围；本原语
//     永远不触碰共享根账本或对其 forget。共享根之外的写根撤销依赖 ACL 后端的 per-path
//     principal 引用计数（跨重启重建见 sandbox.ReconcileLeasesOnStartup 的 AllowClaimAdopter）。
//   - fail-closed：任何一步失败都保留 Lease 在 recycling，由后续 reconcile 重试；绝不把
//     未回收干净的 Lease 标成 recycled。
//
// 与 CleanupTask 的区别：CleanupTask 以「任务记录」为输入且先执行任务侧动作；池 Lease
// 在认领前没有任务记录，产物描述来自池表（LeaseID/Attempt/Layout/Project/Worktree/PrivateRoot），
// 因此单独提供本原语，不伪造隐藏 task 去复用 CleanupTask。

// PoolLeaseArtifacts 描述一个池 Lease 预置期间创建的宿主侧产物（来自池行，不依赖任务记录）。
type PoolLeaseArtifacts struct {
	LeaseID      string
	TaskID       string // = LeaseID（lease_id=task_id）
	Attempt      int
	Layout       string // sandbox.LayoutWorktree / sandbox.LayoutProjectRoot
	ProjectPath  string
	WorktreePath string
	PrivateRoot  string
}

// PoolReclaimDeps 注入回收时与会话层/任务层交互的外部动作：
//   - TerminateProcess：终止该 Lease 的池化 ACP 进程树并确认退出（组 C 由 AgentManager 提供；
//     预置前/无进程场景可缺省）；
//   - RemoveWorktree：删除该 Lease 自己的 worktree 与任务分支（worktree 布局必需；由 TaskRunner
//     的 WorktreeManager.Cleanup 提供）。缺省时 worktree 布局回收 fail-closed（不静默泄漏目录）。
type PoolReclaimDeps struct {
	TerminateProcess func(ctx context.Context, lease PoolLeaseArtifacts) error
	RemoveWorktree   func(ctx context.Context, lease PoolLeaseArtifacts) error
}

// PoolLeaseArtifactsFromLease 从池 Lease 行构造回收描述（Attempt 归一化，TaskID 缺省回退 LeaseID）。
func PoolLeaseArtifactsFromLease(l SandboxPoolLease) PoolLeaseArtifacts {
	taskID := strings.TrimSpace(l.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(l.LeaseID)
	}
	return PoolLeaseArtifacts{
		LeaseID:      strings.TrimSpace(l.LeaseID),
		TaskID:       taskID,
		Attempt:      model.NormalizeAttempt(l.Attempt),
		Layout:       strings.ToLower(strings.TrimSpace(l.Key.Layout)),
		ProjectPath:  strings.TrimSpace(l.Key.ProjectPath),
		WorktreePath: strings.TrimSpace(l.WorktreePath),
		PrivateRoot:  strings.TrimSpace(l.PrivateRoot),
	}
}

func normalizePoolLeaseArtifacts(l PoolLeaseArtifacts) PoolLeaseArtifacts {
	l.LeaseID = strings.TrimSpace(l.LeaseID)
	l.TaskID = strings.TrimSpace(l.TaskID)
	if l.TaskID == "" {
		l.TaskID = l.LeaseID
	}
	l.Attempt = model.NormalizeAttempt(l.Attempt)
	l.Layout = strings.ToLower(strings.TrimSpace(l.Layout))
	l.ProjectPath = strings.TrimSpace(l.ProjectPath)
	l.WorktreePath = strings.TrimSpace(l.WorktreePath)
	l.PrivateRoot = strings.TrimSpace(l.PrivateRoot)
	return l
}

func samePoolHostPath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(sandbox.CanonicalHostPath(a))
	cb := filepath.Clean(sandbox.CanonicalHostPath(b))
	return strings.EqualFold(ca, cb)
}

// leaseNeedsWorktreeRemoval 报告该 Lease 是否拥有独立 worktree 需要删除：
//   - worktree 布局且 worktree 路径与项目根不同 → 需要删除（缺 RemoveWorktree 时 fail-closed）；
//   - project_root 布局 / 路径等于项目根 / 无 worktree 路径 → 不删（绝不能删项目根）；
//   - 路径不同于项目根但布局不是 worktree（描述不完整/未知）→ 返回错误 fail-closed。
func leaseNeedsWorktreeRemoval(l PoolLeaseArtifacts) (bool, error) {
	wt, pp := strings.TrimSpace(l.WorktreePath), strings.TrimSpace(l.ProjectPath)
	if wt == "" || pp == "" || samePoolHostPath(wt, pp) {
		return false, nil
	}
	switch l.Layout {
	case string(sandbox.LayoutWorktree):
		return true, nil
	case string(sandbox.LayoutProjectRoot):
		// project_root 布局不应有独立 worktree；路径不同说明描述错误，fail-closed 不猜。
		return false, fmt.Errorf("project_root lease has distinct worktree path %q (project %q)", wt, pp)
	default:
		return false, fmt.Errorf("lease has distinct worktree path %q but layout %q is not worktree", wt, l.Layout)
	}
}

// CleanupLeaseArtifacts 按 owner/principal 语义回收一个池 Lease 自己创建的全部宿主侧产物。
// 幂等、可重试；不触碰其他 Lease / 活跃任务的 ACE 与仓库共享根持久授权。
//
// 顺序（与方案 §3「回收」一致；任一步失败保持 recycling、返回错误供重试）：
//  1. 池行 CAS → recycling（已 recycling 幂等继续；已 recycled 视为物理回收完成，删除行后返回）；
//  2. 终止该 Lease 的池化 ACP 进程并确认退出（TerminateProcess；未注入视为无进程）；
//  3. 撤销该 Lease 自己的 allow 租约/ACL/secret（apply.RevokeTask + reaper.ReapAttempt）——
//     Reaper 按 principal 前缀只撤销该 Lease 自己的 Attempt principal；写根引用计数由 ACL
//     后端按 per-path principal 维护，最后一个 principal 释放才 forget 该路径；
//  4. 退休该 Lease 的 Attempt 身份并标记根已回收（AttemptRegistry）；共享根（.git/objects 等）
//     属仓库级 SharedRootLedger，不在回收范围、永不 forget（I7）；
//  5. 关闭 fs-helper、删除私有根（RemoveTaskPrivateRoot 先删 auth junction 本身再删目录）；
//  6. worktree 布局：经 RemoveWorktree 删除 worktree 与任务分支（project_root 布局绝不删项目根）；
//  7. 池行 → recycled（保留审计；启动对账/显式清理负责 Delete）。
func (rt *SandboxRuntime) CleanupLeaseArtifacts(ctx context.Context, lease PoolLeaseArtifacts, pool *PreparedLeasePool, deps PoolReclaimDeps) error {
	if rt == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is nil"}
	}
	lease = normalizePoolLeaseArtifacts(lease)
	if lease.LeaseID == "" {
		return errors.New("sandbox pool cleanup: lease_id required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// 调用方没给 deadline 时（如关停/交接用 context.Background()）在这里兜一个：
	// 交接关键路径不允许出现无界的宿主侧慢调用。
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, poolLeaseCleanupTimeout)
		defer cancel()
	}
	needWorktree, werr := leaseNeedsWorktreeRemoval(lease)
	if werr != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: " + werr.Error()}
	}
	if needWorktree && deps.RemoveWorktree == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: worktree remover is not configured"}
	}

	// 1) 池行 CAS → recycling。
	var recycleGen uint64
	markRecycled := false
	if pool != nil {
		if cur, ok := pool.Get(lease.LeaseID); ok {
			if cur.State == PoolLeaseStateRecycled {
				// 物理资源已回收：清残留为幂等空操作后删除审计行。
				if err := pool.Delete(lease.LeaseID); err != nil {
					return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: delete recycled lease row failed", Err: err}
				}
				return nil
			}
			rec, err := pool.Recycle(lease.LeaseID, "cleanup_lease_artifacts")
			if err != nil {
				return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: mark lease recycling failed", Err: err}
			}
			recycleGen = rec.Generation
			markRecycled = true
		}
	}

	if err := ctx.Err(); err != nil {
		return cleanupTimeoutError("before terminate lease process", err)
	}
	// 2) 终止池化 ACP 进程并确认退出（必须在撤 ACL / 删目录之前，否则进程仍可写）。
	if deps.TerminateProcess != nil {
		if err := deps.TerminateProcess(ctx, lease); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cleanupTimeoutError("terminate lease process", cerr)
			}
			return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: terminate lease process failed", Err: err}
		}
	}

	// 3) 撤销该 Lease 自己的租约/ACL/secret（按 TaskID=LeaseID + Attempt 精确限定）。
	// 仅当管理器里仍有该 Attempt 的 active 租约时调用 apply.RevokeTask：已 revoked/orphan
	// 的历史行（如重启后对账清理）没有候选，apply 服务在新进程 applied=0 会报 stale
	// revision；其 ACL/secret 由下方 reaper.ReapAttempt 兜底回收。
	var errs []error
	leasePlanActive := false
	if rt.leases != nil {
		for _, g := range rt.leases.Plan().Grants {
			if strings.TrimSpace(g.TaskID) == lease.TaskID && model.NormalizeAttempt(g.Attempt) == lease.Attempt {
				leasePlanActive = true
				break
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return cleanupTimeoutError("before revoke lease artifacts", err)
	}
	if rt.apply != nil && leasePlanActive {
		if _, err := rt.apply.RevokeTaskWithContext(ctx, lease.TaskID, lease.Attempt); err != nil {
			errs = append(errs, fmt.Errorf("revoke lease/acl: %w", err))
		}
	} else if rt.apply == nil && leasePlanActive {
		errs = append(errs, errors.New("lease apply service unavailable"))
	}
	if rt.reaper != nil {
		if _, err := rt.reaper.ReapAttempt(ctx, lease.TaskID, lease.Attempt); err != nil {
			errs = append(errs, fmt.Errorf("reap acl/secret: %w", err))
		}
	}
	// 释放同仓会话锁（若该 Lease 意外仍持有；正常预置已释放）。
	rt.ReleaseTaskRepoSessionLock(lease.TaskID)
	if len(errs) > 0 {
		return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: revoke lease artifacts failed", Err: errors.Join(errs...)}
	}
	if err := ctx.Err(); err != nil {
		return cleanupTimeoutError("after revoke lease artifacts", err)
	}

	// 4) 退休 Attempt 身份并标记根已回收（共享根不在 AttemptRegistry 的该 Attempt claim 范围内，不动）。
	if rt.attempts != nil {
		rt.attempts.RetireByTask(lease.TaskID, lease.Attempt)
		rt.attempts.MarkRootsReclaimed(sandbox.NewAttemptIdentity(lease.TaskID, lease.TaskID, lease.Attempt))
	}
	EndW2Attempt(lease.TaskID)

	// 5) fs-helper + 私有根。
	if err := ctx.Err(); err != nil {
		return cleanupTimeoutError("before remove private root", err)
	}
	if rt.provider != nil {
		rt.provider.CloseTask(lease.TaskID)
	}
	if strings.TrimSpace(rt.dataRoot) != "" {
		if err := sandbox.RemoveTaskPrivateRoot(rt.dataRoot, lease.TaskID, lease.Attempt); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: remove private root failed", Err: err}
		}
	}

	// 6) worktree 布局：只删该 Lease 自己的 worktree 与分支。
	if needWorktree {
		if err := ctx.Err(); err != nil {
			return cleanupTimeoutError("before remove worktree", err)
		}
		if err := deps.RemoveWorktree(ctx, lease); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cleanupTimeoutError("remove worktree", cerr)
			}
			return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: remove worktree failed", Err: err}
		}
	}
	if err := ctx.Err(); err != nil {
		return cleanupTimeoutError("before mark lease recycled", err)
	}

	// 7) 池行 → recycled（物理产物全部回收完成才迁移，fail-closed）。
	if pool != nil && markRecycled {
		if _, err := pool.MarkRecycled(lease.LeaseID, recycleGen); err != nil {
			return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox pool cleanup: mark lease recycled failed", Err: err}
		}
	}
	return nil
}

// PoolReconcileFailure 一条池 Lease 回收失败的记录（保留 recycling 供下次重试）。
type PoolReconcileFailure struct {
	LeaseID string
	State   string
	Err     string
}

// PoolReconcileReport 池 Lease 启动对账结果。
type PoolReconcileReport struct {
	Kept     []string               // 活跃任务持有（claimed/active 且任务库中仍活跃）→ 保留
	Recycled []string               // 本次完成回收并删除池行的 Lease
	Deleted  []string               // 之前已是 recycled → 仅删除审计行
	Failed   []PoolReconcileFailure // 回收失败：保持 recycling，不阻塞其它 Lease
}

// ReconcilePoolLeasesOnStartup 启动时（或显式触发时）做池表与任务/产物账本的跨账本对账：
//   - building / ready / claiming：上一进程未完成认领的预置 Lease（无任务记录能认领）→ 回收；
//   - claimed / active：任务库中仍活跃（activeAttempts 含同 TaskID+Attempt）→ 保留（活跃任务
//     的正常资源，不回收、不持锁）；否则（崩溃 / 任务已终态 / Attempt 不匹配）→ 回收；
//   - recycling：上次回收未完成 → 重试回收；
//   - recycled：物理产物已回收 → 删除审计行。
//
// activeAttempts 由调用方从任务库推导（同 ActiveSandboxAttempts：running/waiting_input）。
// 单个 Lease 回收失败只记入 Failed 并保持 recycling，不阻塞其他 Lease；有失败时返回
// errors.Join 汇总（调用方可据此告警或 fail-closed）。
func (rt *SandboxRuntime) ReconcilePoolLeasesOnStartup(ctx context.Context, pool *PreparedLeasePool, activeAttempts []sandbox.ActiveAttempt, deps PoolReclaimDeps) (PoolReconcileReport, error) {
	var report PoolReconcileReport
	if pool == nil {
		return report, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	active := make(map[string]struct{}, len(activeAttempts))
	for _, a := range activeAttempts {
		tid := strings.TrimSpace(a.TaskID)
		if tid == "" {
			continue
		}
		active[poolActiveKey(tid, model.NormalizeAttempt(a.Attempt))] = struct{}{}
	}
	var errs []error
	for _, lease := range pool.List() {
		id := strings.TrimSpace(lease.LeaseID)
		if id == "" {
			continue
		}
		switch lease.State {
		case PoolLeaseStateRecycled:
			if err := pool.Delete(id); err != nil {
				failure := PoolReconcileFailure{LeaseID: id, State: lease.State, Err: err.Error()}
				report.Failed = append(report.Failed, failure)
				errs = append(errs, fmt.Errorf("pool lease %s: %w", id, err))
				continue
			}
			report.Deleted = append(report.Deleted, id)
			continue
		case PoolLeaseStateClaimed, PoolLeaseStateActive:
			taskID := strings.TrimSpace(lease.TaskID)
			if taskID == "" {
				taskID = id
			}
			if _, ok := active[poolActiveKey(taskID, model.NormalizeAttempt(lease.Attempt))]; ok {
				report.Kept = append(report.Kept, id)
				continue
			}
		}
		// 其余（building/ready/claiming/recycling 或已脱离任务库的 claimed/active）全部回收。
		artifacts := PoolLeaseArtifactsFromLease(lease)
		if err := rt.CleanupLeaseArtifacts(ctx, artifacts, pool, deps); err != nil {
			failure := PoolReconcileFailure{LeaseID: id, State: lease.State, Err: err.Error()}
			report.Failed = append(report.Failed, failure)
			errs = append(errs, fmt.Errorf("pool lease %s: %w", id, err))
			continue
		}
		// 回收完成（池行 recycled）：删除审计行，避免池表随运行累积。
		if err := pool.Delete(id); err != nil {
			failure := PoolReconcileFailure{LeaseID: id, State: PoolLeaseStateRecycled, Err: err.Error()}
			report.Failed = append(report.Failed, failure)
			errs = append(errs, fmt.Errorf("pool lease %s: delete recycled row: %w", id, err))
			continue
		}
		report.Recycled = append(report.Recycled, id)
	}
	if len(errs) > 0 {
		return report, errors.Join(errs...)
	}
	return report, nil
}

// cleanupTimeoutError 把"回收预算耗尽"变成一条可读、可重试的明确退路：
// 池行保持 recycling（不标 recycled、不删行），由后续对账重试。
func cleanupTimeoutError(stage string, err error) error {
	return &SandboxWiringError{
		Code:   SandboxWiringCodeCleanupFailed,
		Detail: "sandbox pool cleanup timed out (" + stage + "); lease kept in recycling for retry",
		Err:    err,
	}
}

func poolActiveKey(taskID string, attempt int) string {
	return strings.TrimSpace(taskID) + "\x00" + fmt.Sprintf("%d", model.NormalizeAttempt(attempt))
}
