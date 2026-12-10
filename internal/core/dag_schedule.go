package core

import (
	"context"
	"fmt"
	"strings"

	"pieqi/internal/model"
	"pieqi/internal/workflow"

	"go.uber.org/zap"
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
		if !ok || !NodeDone(dep) {
			return false
		}
	}
	return true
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

// ActivatePlanned 将 planned 标为 pending（可被 Runner 启动）。依赖未满足则报错。
func (s *TaskStore) ActivatePlanned(id string) (*model.Task, error) {
	t, ok := s.Get(id)
	if !ok {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	if t.Status != model.TaskPlanned {
		return nil, fmt.Errorf("task %s is %s, want planned", id, t.Status)
	}
	if !DepsSatisfied(s, t) {
		return nil, fmt.Errorf("dependencies not satisfied")
	}
	return s.Update(id, func(x *model.Task) bool {
		x.Status = model.TaskPending
		return true
	})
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
	tr.startPlannedTasks(requirementID, ReadyPlannedTasks(tr.store, requirementID))
}

// startPlannedTasks 激活并启动候选 planned，统一门禁：缺 agent / 高风险待审 ≥2 /
// 实现类并行上限。confirm 全量启动与完成回调的逐张唤醒都走这里，避免两张门禁表漂移。
func (tr *TaskRunner) startPlannedTasks(requirementID string, candidates []*model.Task) {
	if tr == nil || len(candidates) == 0 {
		return
	}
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
	for _, ready := range candidates {
		if strings.TrimSpace(ready.Agent) == "" {
			tr.logger.Info("start ready planned skipped: agent unset",
				zap.String("task", ready.ID),
				zap.String("requirement", requirementID))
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
				continue
			}
			if activeImpl >= maxImpl {
				tr.logger.Info("start ready planned skipped: implement parallel cap",
					zap.String("task", ready.ID),
					zap.Int("active", activeImpl),
					zap.Int("max", maxImpl))
				continue
			}
		}
		act, err := tr.store.ActivatePlanned(ready.ID)
		if err != nil {
			tr.logger.Warn("start ready planned", zap.String("task", ready.ID), zap.Error(err))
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
