package core

import (
	"strings"
	"time"

	"pieqi/internal/model"
)

// DeriveRequirementMetrics 汇总一条需求的执行度量（复盘用，不参与任何门禁）。
//
// 为什么这些数：复盘那次只能靠人肉翻事件流数「等了多久、被打扰几次、重试几次」。
// 数一旦能算，就能在下次改完机制后对比 —— 否则「感觉好多了」是唯一结论。
//
// 口径写在这里，不在界面算：前端两份口径必然漂移（2026-11-28「验收 0/0 配缺证据 8 条」
// 就是分母各算一套）。
func DeriveRequirementMetrics(req *model.Requirement, tasks []*model.Task) *model.RequirementMetrics {
	if req == nil {
		return nil
	}
	m := &model.RequirementMetrics{RequirementID: req.ID, Status: string(req.Status)}

	end := time.Now()
	if req.Status == model.RequirementDone || req.Status == model.RequirementCancelled {
		end = req.UpdatedAt
	}
	if !req.CreatedAt.IsZero() && end.After(req.CreatedAt) {
		m.DurationSec = int64(end.Sub(req.CreatedAt).Seconds())
	}

	tickets := filterOutMetaTasks(tasks)
	m.Tickets = len(tickets)
	for _, t := range tickets {
		if t.Status == model.TaskFailed {
			m.FailedTickets++
		}
		if t.Attempt > 1 {
			m.Retries += t.Attempt - 1
		}
		for _, iv := range t.Interventions {
			// append_prompt 是「插话」，decision 才是「审批」。两者都是人被打扰，
			// 但拆开看才知道打扰来自哪一侧。
			if iv.Kind == "decision" {
				m.Approvals++
			}
		}
	}

	for _, ev := range req.Events {
		if strings.HasPrefix(ev.Text, "human verify ") {
			m.HumanVerifies++
		}
	}
	m.ManualFixes = len(req.Issues)

	for _, ac := range req.Acceptance {
		if ac.Deferred {
			continue
		}
		m.AcceptanceTotal++
		if acHasEvidence(ac) {
			m.WithEvidence++
		}
	}
	if m.AcceptanceTotal > 0 {
		m.EvidenceCoverage = float64(m.WithEvidence) / float64(m.AcceptanceTotal)
	} else {
		// 零 AC 的容器需求：没有分母，覆盖率先按 1 处理（与「零 AC 无 Issue 即可 done」一致）。
		m.EvidenceCoverage = 1
	}
	return m
}
