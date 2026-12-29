package core

import (
	"errors"
	"fmt"
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 需求级沙箱默认值的启动前同步。
//
// 背景：沙箱模式是任务创建/物化时固化的快照（plan_materialize.go 只在物化那一刻读
// Requirement.SandboxEnabled）。需求开关后来改成 true，已物化但还没启动的 planned 票
// 仍带着旧的 off 快照 —— 界面顶部显示「沙箱」徽标，票却是「无沙箱」。
//
// 这里按需求当前值重算**所有 planned 票**的 SandboxMode + SandboxLayout：
//   - 已离开 planned 的票（running/waiting_input/completed/failed/cancelled）不动：
//     运行中的 Attempt 快照不可漂移，要换模式只能 Attempt+1；
//   - 能力校验：agent 不支持沙箱传输（如 claude + sdk-bridge）或尚未指派 agent 时
//     **不改**该票快照并记入 Skipped —— 改了也过不了启动门禁（Start 的 sandboxGate
//     会把它永远挡在 planned），调用方负责把跳过原因写进需求事件/日志，避免静默降级。
//
// 触发点：PATCH /api/requirements/:id 改 sandbox_enabled 时（立即同步，界面可见）+
// 每次启动 planned 前（StartReadyInRequirement / startPlannedTasks，兜住旧流程
// confirm 出来的票、直接改库等路径）。

const (
	// plannedSandboxSkipAgentUnset 票还没指派 agent（tasks.md 无 agent 列，等
	// fillPlannedAgent / 人工指派后再同步，避免把「还没定谁跑」误判成不支持）。
	plannedSandboxSkipAgentUnset = "agent_unset"
)

// PlannedSandboxSyncSkip 一张因能力/信息不足未切换沙箱快照的 planned 票。
type PlannedSandboxSyncSkip struct {
	TaskID string `json:"task_id"`
	NodeID string `json:"node_id,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Reason string `json:"reason"`
}

// PlannedSandboxSyncResult 一次同步的结果：Updated 是被改写的票（新快照），
// Skipped 是保留旧快照的票及原因。
type PlannedSandboxSyncResult struct {
	Updated []*model.Task
	Skipped []PlannedSandboxSyncSkip
}

// SyncPlannedSandboxSnapshots 按需求当前 sandbox_enabled 重算该需求所有 planned 票的
// 沙箱快照（SandboxMode + SandboxLayout）。claudeTransport 用于 claude 的沙箱传输准入
// 判定（sdk-bridge 不支持沙箱，print 支持）；ACP agent 不受它影响。
func (s *RequirementStore) SyncPlannedSandboxSnapshots(requirementID, claudeTransport string) (*PlannedSandboxSyncResult, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	requirementID = strings.TrimSpace(requirementID)
	if requirementID == "" {
		return nil, fmt.Errorf("requirement id required")
	}
	r, ok := s.Get(requirementID)
	if !ok || r == nil {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	s.mu.RLock()
	ts := s.tasks
	s.mu.RUnlock()
	if ts == nil {
		return nil, fmt.Errorf("task store not wired")
	}
	res := &PlannedSandboxSyncResult{}
	want := r.SandboxEnabled
	for _, t := range filterOutMetaTasks(tasksInRequirement(ts, requirementID)) {
		if t == nil || t.Status != model.TaskPlanned {
			continue
		}
		target := *t
		if want {
			target.SandboxMode = model.SandboxModeSandbox
		} else {
			// 与物化口径一致：非沙箱用零值（omitempty 不下发）。
			target.SandboxMode = ""
		}
		target.SandboxLayout = SandboxLayoutSnapshot(&target)
		// 快照已与目标一致就不动，也不做能力判定 —— 否则物化时就已是沙箱的票
		// （如不支持沙箱的 agent）会被重复记成「未切换」，误导事件流。
		if t.SandboxMode == target.SandboxMode && t.SandboxLayout == target.SandboxLayout {
			continue
		}
		if want {
			agentName := strings.TrimSpace(target.Agent)
			if agentName == "" {
				res.Skipped = append(res.Skipped, PlannedSandboxSyncSkip{
					TaskID: t.ID, NodeID: t.NodeID, Reason: plannedSandboxSkipAgentUnset,
				})
				continue
			}
			if err := sandboxGateError(&target, claudeTransport); err != nil {
				code := agent.SandboxUnsupportedTransportCode
				var te *agent.SandboxTransportError
				if errors.As(err, &te) && te.Code != "" {
					code = te.Code
				}
				res.Skipped = append(res.Skipped, PlannedSandboxSyncSkip{
					TaskID: t.ID, NodeID: t.NodeID, Agent: agentName, Reason: code,
				})
				continue
			}
		}
		changed := false
		got, err := ts.Update(t.ID, func(x *model.Task) bool {
			if x.Status != model.TaskPlanned {
				return false
			}
			if x.SandboxMode == target.SandboxMode && x.SandboxLayout == target.SandboxLayout {
				return false
			}
			x.SandboxMode = target.SandboxMode
			x.SandboxLayout = target.SandboxLayout
			changed = true
			return true
		})
		if err != nil {
			return res, fmt.Errorf("update planned task %s sandbox snapshot: %w", t.ID, err)
		}
		if changed && got != nil {
			res.Updated = append(res.Updated, got)
		}
	}
	return res, nil
}

// syncPlannedSandbox 以 runner 当前 claude 传输重算需求下 planned 票的沙箱快照，
// 并把变更通过事件总线广播。失败只记日志、不阻断启动（启动门禁仍按票的实际快照判）。
func (tr *TaskRunner) syncPlannedSandbox(requirementID string) {
	if tr == nil || tr.requirements == nil || strings.TrimSpace(requirementID) == "" {
		return
	}
	res, err := tr.requirements.SyncPlannedSandboxSnapshots(requirementID, tr.effectiveClaudeTransport())
	if err != nil {
		tr.logger.Warn("sync planned sandbox snapshots failed",
			zap.String("requirement", requirementID), zap.Error(err))
		return
	}
	if res == nil {
		return
	}
	for _, sk := range res.Skipped {
		tr.logger.Warn("planned sandbox snapshot skipped",
			zap.String("requirement", requirementID),
			zap.String("task", sk.TaskID),
			zap.String("node", sk.NodeID),
			zap.String("agent", sk.Agent),
			zap.String("reason", sk.Reason))
	}
	if tr.bus != nil {
		for _, t := range res.Updated {
			tr.bus.Publish(Event{Type: "task_updated", TaskID: t.ID, Task: t})
		}
	}
}
