package core

import (
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// RefreshAcceptanceStage 在任务终态漏斗收口后刷新需求的验收阶段（design §3.2）。
//
// 目标态 = (排除 meta 票后全部执行票 ∈ {completed, failed, cancelled} && 计划有 AC) ? testing : active。
// draft 还没开工、done/cancelled 已冻结，都不参与；status 只允许在 {active, testing} 之间来回。
//
// 与关单闸（checkMarkDoneGates）的差别：这里是 best-effort —— 仅当库内 0 条 AC 时才读
// 文档 AC 数（复用 TK-01 的 docACCountForGate），不存在 / 读失败都按 0 并记 warn 后不推进，
// 绝不因一次 I/O 失败把状态机卡死；真正 fail-closed 的硬拦只有 MarkDone 一道。
//
// 锁纪律：Get、票快照、文档 I/O 都在 Update 之前完成；mutator 内只做状态比较与赋值。
func (s *RequirementStore) RefreshAcceptanceStage(requirementID string) {
	if s == nil || s.backend == nil {
		return
	}
	r, ok := s.Get(requirementID)
	if !ok || r.Status != model.RequirementActive && r.Status != model.RequirementTesting {
		return
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return
	}

	tasks := filterOutMetaTasks(tasksInRequirement(ts, requirementID))
	// len(tasks) == 0 不推进：仅规划 / 挂靠、没有执行票的需求不该宣称验收。
	allTerminal := len(tasks) > 0
	for _, t := range tasks {
		switch t.Status {
		case model.TaskCompleted, model.TaskFailed, model.TaskCancelled:
		default:
			allTerminal = false
		}
	}

	hasPlannedAC := len(r.Acceptance) > 0
	if !hasPlannedAC {
		// 库内 0 条才读文档；容器需求（文档也没有）读一次得 0，保持 active（AC-3.4）。
		docAC, err := s.docACCountForGate(r)
		if err != nil {
			s.loggerOrNop().Warn("refresh acceptance stage: cannot read requirement.md, keep active",
				zap.String("requirement", requirementID), zap.Error(err))
			docAC = 0
		}
		hasPlannedAC = docAC > 0
	}

	target := model.RequirementActive
	if allTerminal && hasPlannedAC {
		target = model.RequirementTesting
	}

	now := time.Now()
	_, _ = s.Update(requirementID, func(req *model.Requirement) bool {
		// 幂等 + 并发保护：写锁内重判，MarkDone / OpenIssue 若已改状态就不再覆盖。
		if req.Status != model.RequirementActive && req.Status != model.RequirementTesting {
			return false
		}
		if req.Status == target {
			return false
		}
		req.Status = target
		text := "back to active (acceptance stage refresh)"
		if target == model.RequirementTesting {
			text = "entered testing (acceptance stage refresh)"
		}
		appendReqEvent(req, model.ReqEventStatus, text, "", now)
		return true
	})
}
