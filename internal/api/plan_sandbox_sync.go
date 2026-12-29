package api

import (
	"fmt"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

// syncPlannedSandboxSnapshots 按需求当前 sandbox_enabled 重算 planned 票的沙箱快照，
// 并把变更通过事件总线广播给前端（列表/详情不用刷新就能看到徽标变化）。
// 返回同步结果；未接线或出错时返回 nil（调用方按 nil-safe 处理）。
func (s *Server) syncPlannedSandboxSnapshots(requirementID string) *core.PlannedSandboxSyncResult {
	if s == nil || s.requirements == nil || strings.TrimSpace(requirementID) == "" {
		return nil
	}
	res, err := s.requirements.SyncPlannedSandboxSnapshots(requirementID, s.effectiveClaudeTransport())
	if err != nil || res == nil {
		return nil
	}
	if s.bus != nil {
		for _, t := range res.Updated {
			s.bus.Publish(core.Event{Type: "task_updated", TaskID: t.ID, Task: t})
		}
	}
	return res
}

// plannedSandboxSkipEventText 把「未切换沙箱快照」的票写成人读事件文本。
//
// 只记被跳过的原因，不记成功张数 —— 成功时界面上的票徽标已经变了，再刷一条事件
// 只是噪音；跳过才是人需要知道「为什么这张没跟着需求开关走」的地方。
func plannedSandboxSkipEventText(res *core.PlannedSandboxSyncResult) string {
	parts := make([]string, 0, len(res.Skipped))
	for _, sk := range res.Skipped {
		node := strings.TrimSpace(sk.NodeID)
		if node == "" {
			node = sk.TaskID
		}
		if sk.Reason == "agent_unset" {
			parts = append(parts, fmt.Sprintf("%s（未指派 agent）", node))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s（%s · %s）", node, sk.Agent, sk.Reason))
	}
	return fmt.Sprintf("需求沙箱默认值：%d 张未启动票已按新默认值同步，%d 张未切换（%s）",
		len(res.Updated), len(res.Skipped), strings.Join(parts, "、"))
}

// recordPlannedSandboxSkipEvent 把跳过原因写进需求事件（只在有跳过时写）。
// 返回更新后的需求（无跳过/写入失败时返回 nil，调用方沿用旧快照）。
// 与上一条事件文本相同就不再写：重复点「确认并开始」不该刷一串一模一样的事件。
func (s *Server) recordPlannedSandboxSkipEvent(requirementID string, res *core.PlannedSandboxSyncResult) *model.Requirement {
	if s == nil || s.requirements == nil || res == nil || len(res.Skipped) == 0 {
		return nil
	}
	text := plannedSandboxSkipEventText(res)
	if r, ok := s.requirements.Get(requirementID); ok && r != nil && len(r.Events) > 0 {
		if r.Events[len(r.Events)-1].Text == text {
			return nil
		}
	}
	updated, err := s.requirements.RecordEvent(requirementID, model.ReqEventStatus, text, "")
	if err != nil {
		return nil
	}
	return updated
}
