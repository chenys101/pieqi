package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pieqi/internal/model"
	"pieqi/internal/workflow"

	"go.uber.org/zap"
)

// ActivatePlanned 的错误分类（调用方据此决定日志级别与是否重试）。
//
// 用哨兵错误而不是字符串：并发激活同一张票时，输掉 CAS 的一方拿到的
// ErrNotPlanned 是**正常结果**（另一方已经把票推进了），不该按故障告警。
var (
	// ErrTaskNotFound 任务不存在。
	ErrTaskNotFound = errors.New("task not found")
	// ErrNotPlanned 任务已不在 planned（多半已被别人激活/取消）。
	ErrNotPlanned = errors.New("task is not planned")
	// ErrDepsUnsatisfied 依赖尚未完成（含产物校验未通过的节点）。
	ErrDepsUnsatisfied = errors.New("dependencies not satisfied")
)

// StartSkip 描述一张候选 planned 为何没被启动。
//
// 返回值而非只打日志，是 R3 周期补拉的需要：AC-1.4 要求「被并行上限挡住」留下
// 可查原因，而现有调用点（confirm 全量启动 / 完成回调逐张唤醒）可以忽略它。
type StartSkip struct {
	TaskID string
	Reason string
}

// 跳过原因。文本是稳定 code（reconcile 的事件与测试按它检索，勿随意改）。
const (
	startSkipAgentUnset       = "agent unset"
	startSkipReviewCapacity   = "review capacity"
	startSkipImplementCap     = "implement parallel cap"
	startSkipDepsUnsatisfied  = "dependencies not satisfied"
	startSkipAlreadyActivated = "already activated"
	startSkipActivateFailed   = "activate failed"
	// startSkipSandboxUnsupportedTransport planned 票沙箱模式 + sdk-bridge 等不支持传输时 fail-closed。
	startSkipSandboxUnsupportedTransport = "sandbox_unsupported_transport"
	// startSkipSandboxMixedMode planned 票与同仓另一模式活跃任务互斥（M3-6）。
	startSkipSandboxMixedMode = "sandbox_mixed_mode_conflict"
	// startSkipSandboxRepoSessionBusy planned 沙箱票同仓已有活跃沙箱会话（仓库会话锁
	// 排他，启动后只会等锁再 fail-closed）→ 跳过，等活跃沙箱任务终态后补拉唤醒。
	startSkipSandboxRepoSessionBusy = "sandbox_repo_session_busy"
	startSkipSandboxAccountLocked   = "sandbox_account_locked"
	// startSkipSandboxDoctorUnhealthy doctor 不健康熔断窗口内跳过沙箱候选（保持 planned）。
	startSkipSandboxDoctorUnhealthy = "sandbox_doctor_unhealthy"
)

// DepsSatisfied 报告同需求内 DependsOn 是否均已满足。
//
// 短路径（无 DependsOn）恒为 true。
// 前置为 failed/cancelled/planned/pending/running → 未满足（不得开跑）。
//
// R3：前置不仅要 completed，还要节点完成（NodeDone）—— 产物校验不通过的前置不算完成，
// 下游必须继续等。无产物 / 老数据 ArtifactCheck=nil → NodeDone=true，行为不变（AC-4.4）。
func DepsSatisfied(store *TaskStore, t *model.Task) bool {
	if t == nil || len(t.DependsOn) == 0 {
		return true
	}
	for _, depID := range t.DependsOn {
		if depID == "" {
			continue
		}
		dep, ok := store.Get(depID)
		if !ok {
			return false
		}
		// M4-1：下游按 Node completed 判定。前置票可能是旧 Attempt（failed），
		// 需解析到同一逻辑节点的最新 Attempt，新 Attempt 成功后才算节点完成。
		latest := store.latestAttemptForNode(dep)
		if !NodeDone(latest) {
			return false
		}
	}
	return true
}

// latestAttemptForNode 返回与 dep 同一逻辑节点的最新 Attempt 快照（无更新则返回 dep）。
func (s *TaskStore) latestAttemptForNode(dep *model.Task) *model.Task {
	if s == nil || dep == nil {
		return dep
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	latest := dep
	for _, t := range s.tasks {
		if t == nil || t.ID == dep.ID || !sameLogicalNode(dep, t) {
			continue
		}
		if t.EffectiveAttempt() > latest.EffectiveAttempt() ||
			(t.EffectiveAttempt() == latest.EffectiveAttempt() && t.CreatedAt.After(latest.CreatedAt)) {
			cp := *t
			cp.Events = nil
			latest = &cp
		}
	}
	return latest
}

// latestAttemptForNodeLocked 同 latestAttemptForNode，但供已持 TaskStore 写锁的 mutator 使用。
func latestAttemptForNodeLocked(tasks map[string]*model.Task, dep *model.Task) *model.Task {
	if dep == nil {
		return nil
	}
	latest := dep
	for _, t := range tasks {
		if t == nil || t.ID == dep.ID || !sameLogicalNode(dep, t) {
			continue
		}
		if t.EffectiveAttempt() > latest.EffectiveAttempt() ||
			(t.EffectiveAttempt() == latest.EffectiveAttempt() && t.CreatedAt.After(latest.CreatedAt)) {
			latest = t
		}
	}
	return latest
}

// ReadyPlannedTasks 列出某需求下依赖已满足、仍为 planned 的任务。
func ReadyPlannedTasks(store *TaskStore, requirementID string) []*model.Task {
	if store == nil || requirementID == "" {
		return nil
	}
	var out []*model.Task
	for _, t := range store.List() {
		if t.RequirementID != requirementID || t.Status != model.TaskPlanned {
			continue
		}
		if DepsSatisfied(store, t) {
			out = append(out, t)
		}
	}
	return out
}

// ActivatePlanned 将 planned 标为 pending（可被 Runner 启动）。
//
// CAS 语义：状态复查与依赖检查都在 **Update 的 mutator 内**完成，持写锁一次穿越。
// 旧实现是 Get（读锁）→ 判断 → Update（写锁），两个并发调用方可以同时看到
// planned 并各自返回成功 —— 同一张票被启动两次。现在输的一方会拿到 ErrNotPlanned，
// 调用方可据此安静地跳过。
//
// 依赖检查不能走 DepsSatisfied：它会调用 s.Get 取读锁，而 mutator 已在写锁内，
// RWMutex 不可重入 → 死锁。depsSatisfiedLocked 直接读 s.tasks（写锁保护下安全）。
func (s *TaskStore) ActivatePlanned(id string) (*model.Task, error) {
	var rejected error
	t, err := s.Update(id, func(x *model.Task) bool {
		if x.Status != model.TaskPlanned {
			rejected = fmt.Errorf("%w: task %s is %s", ErrNotPlanned, id, x.Status)
			return false
		}
		if !s.depsSatisfiedLocked(x) {
			rejected = ErrDepsUnsatisfied
			return false
		}
		x.Status = model.TaskPending
		return true
	})
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			return nil, err
		}
		// 内存已生效但落盘失败：把快照交还调用方，让它仍能推进（见 Update 契约）。
		return t, err
	}
	if rejected != nil {
		return nil, rejected
	}
	return t, nil
}

// depsSatisfiedLocked 判断依赖是否满足。
//
// **必须在 TaskStore.mu 写锁内调用**（由 ActivatePlanned 的 mutator 保证）；
// 它直接遍历 s.tasks，不取任何锁 —— mutator 里回调 store 的取锁方法会自锁。
func (s *TaskStore) depsSatisfiedLocked(t *model.Task) bool {
	if t == nil || len(t.DependsOn) == 0 {
		return true
	}
	for _, depID := range t.DependsOn {
		if depID == "" {
			continue
		}
		dep, ok := s.tasks[depID]
		if !ok {
			return false
		}
		if !NodeDone(latestAttemptForNodeLocked(s.tasks, dep)) {
			return false
		}
	}
	return true
}

// StartReadyInRequirement 激活并启动某需求下所有依赖已满足的 planned（confirm/expand 后调用）。
func (tr *TaskRunner) StartReadyInRequirement(requirementID string) {
	if tr == nil || requirementID == "" {
		return
	}
	// 旧图兜底：Fix→重验后仍挂 failed 源测的边，按 Issue 改挂到重验票。
	if tr.requirements != nil {
		tr.requirements.RepairReverifyDeps(requirementID)
	}
	// 需求级沙箱默认值在启动前重算未启动票的快照（PATCH 改开关只同步当时的 planned
	// 票；开关早于物化变更、旧流程 confirm 出来的票等路径靠这里兜住）。
	tr.syncPlannedSandbox(requirementID)
	tr.startPlannedTasks(requirementID, ReadyPlannedTasks(tr.store, requirementID))
}

// startPlannedTasks 激活并启动候选 planned，统一门禁：缺 agent / 高风险待审 ≥2 /
// 实现类并行上限。confirm 全量启动与完成回调的逐张唤醒都走这里，避免两张门禁表漂移。
//
// 返回每张**没被启动**的候选及其原因；全部启动则返回空。调用点可忽略返回值，
// 周期补拉（reconcile.go）据此把「被挡住」变成可查事件（AC-1.4）。
func (tr *TaskRunner) startPlannedTasks(requirementID string, candidates []*model.Task) []StartSkip {
	if tr == nil || len(candidates) == 0 {
		return nil
	}
	// reconcile / 完成回调直接调这里（不经 StartReadyInRequirement），同样要在过门禁前
	// 重算 planned 票的沙箱快照（幂等，无变化不写库不发事件）。
	tr.syncPlannedSandbox(requirementID)
	// 同步可能改了候选的 SandboxMode/SandboxLayout：候选是 List() 的旧快照，必须按 ID
	// 重取，否则下面的 sandboxGate / 混合模式门禁按旧模式判。
	refreshed := make([]*model.Task, 0, len(candidates))
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if cur, ok := tr.store.Get(c.ID); ok && cur != nil {
			refreshed = append(refreshed, cur)
			continue
		}
		refreshed = append(refreshed, c)
	}
	candidates = refreshed
	highStakes := CountHighStakesApprovals(tr.store)
	maxImpl := 1
	if tr.requirements != nil {
		if r, ok := tr.requirements.Get(requirementID); ok {
			if p, err := tr.requirements.PackFor(r); err == nil && p != nil && p.Gates.MaxParallelImplement > 0 {
				maxImpl = p.Gates.MaxParallelImplement
			}
		}
	}
	activeImpl := 0
	if tr.requirements != nil {
		activeImpl = tr.requirements.CountActiveImplement(requirementID)
	}
	var skips []StartSkip
	for _, ready := range candidates {
		if strings.TrimSpace(ready.Agent) == "" {
			tr.logger.Info("start ready planned skipped: agent unset",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID))
			skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipAgentUnset})
			continue
		}
		if err := tr.sandboxGate(ready); err != nil {
			tr.logger.Info("start ready planned skipped: sandbox unsupported transport",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID),
				zap.Error(err))
			skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipSandboxUnsupportedTransport})
			continue
		}
		if err := tr.sandboxMixedModeGate(ready); err != nil {
			tr.logger.Info("start ready planned skipped: sandbox mixed mode conflict",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID),
				zap.Error(err))
			skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipSandboxMixedMode})
			continue
		}
		if err := tr.sandboxRepoSessionBusyGate(ready); err != nil {
			tr.logger.Info("start ready planned skipped: sandbox repo session busy",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID),
				zap.Error(err))
			skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipSandboxRepoSessionBusy})
			continue
		}
		if err := tr.sandboxDoctorUnhealthyGate(ready); err != nil {
			tr.logger.Info("start ready planned skipped: sandbox doctor unhealthy",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID),
				zap.Error(err))
			skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipSandboxDoctorUnhealthy})
			continue
		}
		if err := tr.sandboxAccountLockedGate(ready); err != nil {
			tr.logger.Info("start ready planned skipped: sandbox account locked",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID),
				zap.Error(err))
			skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipSandboxAccountLocked})
			continue
		}
		impl := false
		if tr.requirements != nil {
			impl = workflow.IsImplementRole(ready.Role)
		} else {
			switch ready.Role {
			case model.RoleDesign, model.RoleReview, model.RoleTest:
				impl = false
			default:
				impl = true
			}
		}
		if impl {
			if highStakes >= 2 {
				tr.logger.Info("start ready planned skipped: review capacity",
					zap.String("task", ready.ID),
					zap.Int("high_stakes", highStakes))
				skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipReviewCapacity})
				continue
			}
			if activeImpl >= maxImpl {
				tr.logger.Info("start ready planned skipped: implement parallel cap",
					zap.String("task", ready.ID),
					zap.Int("active", activeImpl),
					zap.Int("max", maxImpl))
				skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipImplementCap})
				continue
			}
		}
		act, err := tr.store.ActivatePlanned(ready.ID)
		if err != nil {
			// 并发路径（confirm 全量启动 vs 完成回调逐张唤醒）会同时挑中同一张票；
			// 输掉 CAS 的一方拿到 ErrNotPlanned，是正常的让位，不该刷 Warn。
			switch {
			case errors.Is(err, ErrNotPlanned):
				tr.logger.Debug("start ready planned skipped: already activated",
					zap.String("task", ready.ID), zap.Error(err))
				skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipAlreadyActivated})
			case errors.Is(err, ErrDepsUnsatisfied):
				tr.logger.Warn("start ready planned", zap.String("task", ready.ID), zap.Error(err))
				skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipDepsUnsatisfied})
			default:
				tr.logger.Warn("start ready planned", zap.String("task", ready.ID), zap.Error(err))
				skips = append(skips, StartSkip{TaskID: ready.ID, Reason: startSkipActivateFailed})
			}
			continue
		}
		tr.bus.Publish(Event{Type: "task_updated", TaskID: act.ID, Task: act})
		if tr.startPlannedFn != nil {
			tr.startPlannedFn(context.Background(), act)
		} else {
			tr.Start(context.Background(), act)
		}
		if impl {
			activeImpl++
		}
	}
	return skips
}

// dependsOnCompleted 判断 t 是否显式依赖 completed（直接 TaskID 或同一逻辑节点的旧 Attempt）。
func dependsOnCompleted(store *TaskStore, t, completed *model.Task) bool {
	if t == nil || completed == nil {
		return false
	}
	for _, d := range t.DependsOn {
		if d == "" {
			continue
		}
		if d == completed.ID {
			return true
		}
		if store == nil {
			continue
		}
		if dep, ok := store.Get(d); ok && sameLogicalNode(dep, completed) {
			return true
		}
	}
	return false
}

// plannedByNodeOrder 按 pinned plan 的节点顺序给出下一批待唤醒的 planned：
// 先看同节点剩余票（一个节点拆成多 task 时先把本节点跑完），再看紧邻的下一个节点。
//
// 只推进紧邻一层：N1 完成只能拉 N2，N3 要等 N2 完成才轮到。没有 pinned plan、
// 或 completed 没有 NodeID（老需求 / 临时票）时返回 nil，回落到旧的「只看票级
// DependsOn」行为 —— 顺序无从得知时宁可不猜。
func plannedByNodeOrder(tr *TaskRunner, completed *model.Task, ready []*model.Task) []*model.Task {
	if tr == nil || tr.requirements == nil || completed == nil {
		return nil
	}
	nodeID := strings.TrimSpace(completed.NodeID)
	if nodeID == "" {
		return nil
	}
	rev, err := tr.requirements.PinnedRevision(completed.RequirementID)
	if err != nil || rev == nil {
		return nil
	}
	idx := -1
	nextNode := ""
	for i, n := range rev.Nodes {
		if strings.TrimSpace(n.NodeID) != nodeID {
			continue
		}
		idx = i
		if i+1 < len(rev.Nodes) {
			nextNode = strings.TrimSpace(rev.Nodes[i+1].NodeID)
		}
		break
	}
	if idx < 0 {
		return nil
	}
	var same, next []*model.Task
	for _, t := range ready {
		switch strings.TrimSpace(t.NodeID) {
		case nodeID:
			if t.ID != completed.ID {
				same = append(same, t)
			}
		case nextNode:
			if nextNode != "" {
				next = append(next, t)
			}
		}
	}
	return append(same, next...)
}
