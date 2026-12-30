package core

import (
	"testing"
	"time"

	"pieqi/internal/model"
)

type fakeRuntimeProvider struct {
	states map[string]AgentTaskRuntimeState
}

func (f fakeRuntimeProvider) TaskRuntimeState(taskID string) AgentTaskRuntimeState {
	if f.states == nil {
		return AgentTaskRuntimeState{TaskID: taskID}
	}
	st, ok := f.states[taskID]
	if !ok {
		return AgentTaskRuntimeState{TaskID: taskID}
	}
	st.TaskID = taskID
	return st
}

func mkRuntimeTask(id string, status model.TaskStatus, events ...model.TaskEvent) *model.Task {
	now := time.Now()
	t := &model.Task{
		ID:        id,
		Status:    status,
		Prompt:    "任务 " + id,
		Title:     "标题 " + id,
		CreatedAt: now,
		UpdatedAt: now,
		Events:    events,
	}
	return t
}

// TestAgentRuntime · P1-D / TK-15（AC-25.1 / AC-25.3 / AC-25.4）：
// 判定口径明确（stalled >30min 可配 / 工具挂起 / 审批超时未决 → 卡死；
// running 无活跃 adapter/轮次 → 孤儿；正常 running 排除）；阈值可配置；
// 软停标记保持「已请求软停」禁用态。
func TestAgentRuntime(t *testing.T) {
	now := time.Now()

	t.Run("stalled running >30min 判卡死，正常在跑 running 排除", func(t *testing.T) {
		stalled := mkRuntimeTask("stalled-1", model.TaskRunning,
			model.TaskEvent{Type: model.EventUser, Text: "go", At: now.Add(-45 * time.Minute)})
		normal := mkRuntimeTask("normal-1", model.TaskRunning,
			model.TaskEvent{Type: model.EventText, Text: "working", At: now.Add(-time.Minute)})
		provider := fakeRuntimeProvider{states: map[string]AgentTaskRuntimeState{
			"stalled-1": {ActiveAdapter: true, ActiveTurn: true, Known: true},
			"normal-1":  {ActiveAdapter: true, ActiveTurn: true, Known: true},
		}}
		items := DetectAbnormalTasks([]*model.Task{stalled, normal}, provider, AgentRuntimeConfig{Now: func() time.Time { return now }})
		if len(items) != 1 {
			t.Fatalf("items=%+v, want only stalled task", items)
		}
		it := items[0]
		if it.ID != "stalled-1" || it.Kind != AbnormalKindStuck || it.Reason != AbnormalReasonStalled || !it.Stalled {
			t.Fatalf("stalled item=%+v", it)
		}
		if it.QuietMinutes < 44 {
			t.Errorf("quiet_minutes=%d, want >=44", it.QuietMinutes)
		}
		if it.DefaultAction != AbnormalActionSoftStop {
			t.Errorf("default_action=%q, want soft_stop", it.DefaultAction)
		}
	})

	t.Run("阈值可配置（同任务 5min 卡死 / 1h 正常）", func(t *testing.T) {
		task := mkRuntimeTask("cfg-1", model.TaskRunning,
			model.TaskEvent{Type: model.EventText, Text: "tick", At: now.Add(-10 * time.Minute)})
		provider := fakeRuntimeProvider{states: map[string]AgentTaskRuntimeState{
			"cfg-1": {ActiveAdapter: true, ActiveTurn: true, Known: true},
		}}
		short := DetectAbnormalTasks([]*model.Task{task}, provider, AgentRuntimeConfig{
			StalledThreshold: 5 * time.Minute, Now: func() time.Time { return now },
		})
		if len(short) != 1 || short[0].Reason != AbnormalReasonStalled {
			t.Fatalf("5min threshold should flag stalled, got %+v", short)
		}
		long := DetectAbnormalTasks([]*model.Task{task}, provider, AgentRuntimeConfig{
			StalledThreshold: time.Hour, Now: func() time.Time { return now },
		})
		if len(long) != 0 {
			t.Fatalf("1h threshold should exclude normal running, got %+v", long)
		}
	})

	t.Run("工具挂起判卡死", func(t *testing.T) {
		task := mkRuntimeTask("tool-1", model.TaskRunning,
			model.TaskEvent{Type: model.EventToolUse, ToolName: "Bash", ToolUseID: "tu-1", At: now.Add(-40 * time.Minute)})
		// 无活跃 adapter 也不应归为孤儿：卡死优先。
		provider := fakeRuntimeProvider{states: map[string]AgentTaskRuntimeState{
			"tool-1": {ActiveAdapter: true, ActiveTurn: true, Known: true},
		}}
		items := DetectAbnormalTasks([]*model.Task{task}, provider, AgentRuntimeConfig{Now: func() time.Time { return now }})
		if len(items) != 1 || items[0].Kind != AbnormalKindStuck || !items[0].ToolHung || items[0].Reason != AbnormalReasonToolHung {
			t.Fatalf("tool hung items=%+v", items)
		}
		// 有结果后不再算工具挂起（有活跃轮次，正常排除）。
		task2 := mkRuntimeTask("tool-2", model.TaskRunning,
			model.TaskEvent{Type: model.EventToolUse, ToolName: "Bash", ToolUseID: "tu-1", At: now.Add(-40 * time.Minute)},
			model.TaskEvent{Type: model.EventToolResult, ToolName: "Bash", ToolUseID: "tu-1", At: now.Add(-time.Minute)})
		provider2 := fakeRuntimeProvider{states: map[string]AgentTaskRuntimeState{
			"tool-2": {ActiveAdapter: true, ActiveTurn: true, Known: true},
		}}
		items = DetectAbnormalTasks([]*model.Task{task2}, provider2, AgentRuntimeConfig{Now: func() time.Time { return now }})
		if len(items) != 0 {
			t.Fatalf("tool result closed: got %+v", items)
		}
	})

	t.Run("审批超时未决判卡死；未超时不报", func(t *testing.T) {
		old := mkRuntimeTask("appr-old", model.TaskWaitingInput)
		old.CurrentDecision = &model.Decision{ID: "d1", Kind: model.DecisionKindApproval, ToolName: "Bash", CreatedAt: now.Add(-45 * time.Minute)}
		fresh := mkRuntimeTask("appr-fresh", model.TaskWaitingInput)
		fresh.CurrentDecision = &model.Decision{ID: "d2", Kind: model.DecisionKindApproval, ToolName: "Bash", CreatedAt: now.Add(-time.Minute)}
		items := DetectAbnormalTasks([]*model.Task{old, fresh}, nil, AgentRuntimeConfig{Now: func() time.Time { return now }})
		if len(items) != 1 || items[0].ID != "appr-old" || items[0].Reason != AbnormalReasonApprovalTimeout || !items[0].ApprovalTimedOut {
			t.Fatalf("approval items=%+v", items)
		}
		// 阈值可配：调小后 fresh 也超时。
		items = DetectAbnormalTasks([]*model.Task{old, fresh}, nil, AgentRuntimeConfig{
			ApprovalTimeout: 30 * time.Second, Now: func() time.Time { return now },
		})
		if len(items) != 2 {
			t.Fatalf("short approval timeout should flag both, got %+v", items)
		}
	})

	t.Run("孤儿：running 无活跃 adapter/轮次；正常 running 排除", func(t *testing.T) {
		orphan := mkRuntimeTask("orphan-1", model.TaskRunning,
			model.TaskEvent{Type: model.EventText, Text: "recent", At: now.Add(-time.Minute)})
		normal := mkRuntimeTask("normal-2", model.TaskRunning,
			model.TaskEvent{Type: model.EventText, Text: "recent", At: now.Add(-time.Minute)})
		provider := fakeRuntimeProvider{states: map[string]AgentTaskRuntimeState{
			"orphan-1": {ActiveAdapter: false, ActiveTurn: false, Known: true},
			"normal-2": {ActiveAdapter: true, ActiveTurn: true, Known: true},
		}}
		items := DetectAbnormalTasks([]*model.Task{orphan, normal}, provider, AgentRuntimeConfig{Now: func() time.Time { return now }})
		if len(items) != 1 || items[0].ID != "orphan-1" || items[0].Kind != AbnormalKindOrphan {
			t.Fatalf("orphan items=%+v", items)
		}
		if items[0].DefaultAction != AbnormalActionRecycle || items[0].KindLabel != "孤儿" {
			t.Errorf("orphan action/label = %+v", items[0])
		}
		// 终态、pending、choice 正常等待均不进入异常列表。
		completed := mkRuntimeTask("done", model.TaskCompleted)
		planned := mkRuntimeTask("planned", model.TaskPlanned)
		choice := mkRuntimeTask("choice", model.TaskWaitingInput)
		choice.CurrentDecision = &model.Decision{ID: "c1", Kind: model.DecisionKindChoice, CreatedAt: now.Add(-2 * time.Hour)}
		items = DetectAbnormalTasks([]*model.Task{completed, planned, choice}, provider, AgentRuntimeConfig{Now: func() time.Time { return now }})
		if len(items) != 0 {
			t.Fatalf("terminal/planned/choice should not be abnormal: %+v", items)
		}
	})

	t.Run("软停标记保持已请求软停禁用态", func(t *testing.T) {
		tracker := NewAgentRuntimeTracker()
		tracker.RequestSoftStop("stuck-x")
		if !tracker.SoftStopRequested("stuck-x") {
			t.Fatal("soft stop not recorded")
		}
		item := AbnormalTask{ID: "stuck-x", Kind: AbnormalKindStuck, Status: "running"}
		ApplySoftStopMark(&item, true)
		if item.Status != AbnormalStatusSoftStopRequested || !item.Disabled || !item.SoftStopRequested {
			t.Fatalf("soft stop mark item=%+v", item)
		}
		tracker.ClearSoftStop("stuck-x")
		if tracker.SoftStopRequested("stuck-x") {
			t.Fatal("soft stop not cleared")
		}
	})
}
