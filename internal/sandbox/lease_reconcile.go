package sandbox

import (
	"context"
)

// LeaseReconcileReport 启动对账结果。
type LeaseReconcileReport struct {
	Loaded         int               `json:"loaded"`
	Active         []ActiveAttempt   `json:"active,omitempty"`
	OrphanLeases   []string          `json:"orphan_leases,omitempty"`
	OrphanAttempts []AttemptIdentity `json:"orphan_attempts,omitempty"`
	Reclaimed      ReconcileResult   `json:"reclaimed"`
	Revision       uint64            `json:"revision"`
}

// ReconcileLeasesOnStartup 启动时加载核对 lease/Attempt，回收孤儿且不误伤活跃 Attempt。
func ReconcileLeasesOnStartup(ctx context.Context, manager *PersistentLeaseManager, attempts *AttemptRegistry, reaper *Reaper, active []ActiveAttempt) (LeaseReconcileReport, error) {
	var report LeaseReconcileReport
	if manager == nil {
		return report, &LeaseStoreError{Code: LeaseStoreCodeUnavailable, Detail: "lease manager is required"}
	}
	if reaper == nil {
		return report, &LeaseStoreError{Code: LeaseStoreCodeUnavailable, Detail: "reaper is required"}
	}
	if err := ctxErr(ctx); err != nil {
		return report, err
	}
	keep := activeAttemptSet(active)
	activeNorm := make([]ActiveAttempt, 0, len(keep))
	for _, a := range active {
		tid := validReapTaskID(a.TaskID)
		if tid == "" {
			continue
		}
		activeNorm = append(activeNorm, ActiveAttempt{TaskID: tid, Attempt: normalizedAttempt(a.Attempt)})
	}
	report.Active = activeNorm
	report.Loaded = len(manager.PersistedAttempts())

	// 0) 跨重启对账（I7）：ACL 后端的内存 claim 追踪（per-path principal 引用计数 /
	// ListPrincipals）在重启后清空。先把持久化租约表里仍存在（含即将标 orphan 的）
	// allow claim 重新登记，再做 MarkOrphans 与 Reaper 回收——否则孤儿 principal 不可见
	// （revoke 假成功），且后续 last-principal 判定失准可能误 forget 仍被活跃 Attempt
	// 使用的写根。未实现 AllowClaimAdopter 的后端（fake）保持原行为。
	if adopter, ok := reaper.Backend.(AllowClaimAdopter); ok {
		adopter.AdoptAllowClaims(startupAdoptableGrants(manager.PersistedActiveGrants(), keep))
	}

	// 1) 活跃 Attempt 注册 + 根归属重建（跨 Attempt 根冲突 fail-closed）。
	if attempts != nil {
		for _, a := range activeNorm {
			id := AttemptIdentity{LogicalTaskID: a.TaskID, TaskID: a.TaskID, Attempt: a.Attempt}.Normalize()
			if err := attempts.Activate(id); err != nil {
				return report, err
			}
		}
		for _, g := range manager.Plan().Grants {
			if _, ok := keep[activeAttemptKey(g.TaskID, g.Attempt)]; !ok {
				continue
			}
			if !isPathResource(g.Resource) {
				continue
			}
			id := AttemptIdentity{LogicalTaskID: logicalTaskIDOrTaskID(g), TaskID: g.TaskID, Attempt: g.Attempt}.Normalize()
			if _, err := claimGrantRoot(attempts, id, g, claimRootResolveOptions(g.Resource.Value)); err != nil {
				return report, err
			}
		}
	}

	// 2) 孤儿租约标 orphan（持久化 + revision 推进）。
	orphans, rev, err := manager.MarkOrphans(activeNorm)
	if err != nil {
		return report, err
	}
	report.OrphanLeases = orphans
	report.Revision = rev

	// 3) 孤儿 Attempt 在注册表退休；活跃 Attempt 保留。
	if attempts != nil {
		for _, id := range manager.PersistedAttempts() {
			if _, ok := keep[activeAttemptKey(id.TaskID, id.Attempt)]; ok {
				continue
			}
			attempts.Retire(id)
			report.OrphanAttempts = append(report.OrphanAttempts, id)
		}
	}

	// 4) Reaper 回收后端孤儿 ACL/SID 与秘密 holder（活跃集合原样保留）。
	reclaimed, err := reaper.Reconcile(ctx, activeNorm)
	if err != nil {
		return report, err
	}
	report.Reclaimed = reclaimed
	report.Revision = manager.CurrentRevision()
	return report, nil
}

// startupAdoptableGrants 筛选跨重启要重建进 ACL 后端内存追踪的 allow claim：
//   - 写/删/移 claim 全量重建：RevokePrincipal 需按 last-principal 判定 forget 孤儿持久写根；
//   - 读/执行 claim 是 holder 级会话态，只重建活跃 Attempt 的。孤儿会话的读租约随旧进程
//     结束而失效，若纳入 restampReadsLocked 的批量重授，其路径可能已删除或被替换
//     （file_id 变化），srt-win 会以 "path was substituted (refusing)" 拒绝整批，
//     使启动对账 fail-closed 无法完成。孤儿读租约由 Reaper.Reconcile 的
//     Manager.RevokeTask 兜底清理，不依赖 ACL 回放。
func startupAdoptableGrants(grants []LeaseGrant, active map[string]struct{}) []LeaseGrant {
	out := make([]LeaseGrant, 0, len(grants))
	for _, g := range grants {
		if g.Operation == OperationRead || g.Operation == OperationExec {
			if _, ok := active[activeAttemptKey(logicalTaskIDOrTaskID(g), g.Attempt)]; !ok {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}
