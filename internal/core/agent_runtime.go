package core

import (
	"sort"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"
)

// 员工 P1-D：异常任务检测与运行时状态判定（TK-15 / AC-25.1）。
//
// 判定口径（与 docs/notes/employee-p1-requirement-plan-20261229.md UC-25 一致）：
//   - 卡死（stuck）：任务 running 且出现以下任一情况——
//       1) 长空窗无事件（沿用 stalled >30min 口径，可配置）；
//       2) 工具挂起（工具调用长期无结果，或运行时报告 ToolHung）；
//       3) 审批超时未决（approval 决策超过阈值仍未被处理）；
//   - 孤儿（orphan）：任务 running 但没有活跃 adapter / 活跃轮次；
//   - 正常在跑的 running（有活跃 adapter / 轮次、最近有活动、无挂起/超时）不进入列表。
//
// 数据来源是任务库（TaskStore）+ 运行时状态（AgentRuntimeProvider，生产由
// TaskRunner 实现）。阈值全部可配置（Default* 为默认值）。

const (
	// DefaultStalledThreshold 默认长空窗阈值（沿用 stalled >30min 口径）。
	DefaultStalledThreshold = 30 * time.Minute
	// DefaultToolHungThreshold 默认工具挂起阈值。
	DefaultToolHungThreshold = 30 * time.Minute
	// DefaultApprovalTimeout 默认审批超时未决阈值。
	DefaultApprovalTimeout = 30 * time.Minute
)

// 异常类型与原因（对外 JSON 取值）。
const (
	AbnormalKindStuck  = "stuck"
	AbnormalKindOrphan = "orphan"

	AbnormalReasonStalled         = "stalled"
	AbnormalReasonToolHung        = "tool_hung"
	AbnormalReasonApprovalTimeout = "approval_timeout"
	AbnormalReasonNoActiveAdapter = "no_active_adapter"
	AbnormalReasonNoActiveTurn    = "no_active_turn"

	AbnormalStatusSoftStopRequested = "soft_stop_requested"

	AbnormalActionSoftStop = "soft_stop"
	AbnormalActionHardStop = "hard_stop"
	AbnormalActionRecycle  = "recycle"
	AbnormalActionBatch    = "batch_dispose"
)

// AgentTaskRuntimeState 是某任务此刻的运行时状态快照。
type AgentTaskRuntimeState struct {
	TaskID string
	// ActiveAdapter 是否存在活跃的 agent adapter / 子进程连接。
	ActiveAdapter bool
	// ActiveTurn 是否有正在执行（或排队）的轮次。
	ActiveTurn bool
	// ToolHung 运行时已判定工具挂起（可选；任务事件也可判定）。
	ToolHung bool
	// PendingApproval 是否有未决审批（可选；任务 CurrentDecision 也可判定）。
	PendingApproval      bool
	PendingApprovalSince time.Time
	// LastActivityAt 运行时看到的最近活动时刻（可选；任务事件/更新时间兜底）。
	LastActivityAt time.Time
	// Known 运行时是否认识该任务（仅用于诊断，不改变判定口径）。
	Known bool
}

// AgentRuntimeProvider 提供任务运行时状态（生产实现为 *TaskRunner）。
type AgentRuntimeProvider interface {
	TaskRuntimeState(taskID string) AgentTaskRuntimeState
}

// AgentRuntimeConfig 异常判定阈值。零值使用 Default*。
type AgentRuntimeConfig struct {
	StalledThreshold  time.Duration
	ToolHungThreshold time.Duration
	ApprovalTimeout   time.Duration
	Now               func() time.Time
}

func (c AgentRuntimeConfig) normalized() AgentRuntimeConfig {
	if c.StalledThreshold <= 0 {
		c.StalledThreshold = DefaultStalledThreshold
	}
	if c.ToolHungThreshold <= 0 {
		c.ToolHungThreshold = DefaultToolHungThreshold
	}
	if c.ApprovalTimeout <= 0 {
		c.ApprovalTimeout = DefaultApprovalTimeout
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// AbnormalTask 是异常任务列表里的一项（同时用于处置 API 的返回）。
type AbnormalTask struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"task_id"`
	Kind      string   `json:"kind"`       // stuck / orphan
	KindLabel string   `json:"kind_label"` // 卡死 / 孤儿
	Reason    string   `json:"reason"`
	Reasons   []string `json:"reasons"`
	// Status 用于列表展示：正常为任务状态（running/waiting_input）；
	// 已请求软停时为 soft_stop_requested（保留条目、禁用处置按钮，AC-4.3）。
	Status     string           `json:"status"`
	TaskStatus model.TaskStatus `json:"task_status"`

	Title       string `json:"title,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	ProjectPath string `json:"project_path,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Model       string `json:"model,omitempty"`

	OriginBotID    string `json:"origin_bot_id,omitempty"`
	OriginChannel  string `json:"origin_channel,omitempty"`
	OriginIdentity string `json:"origin_identity,omitempty"`

	Stalled          bool `json:"stalled"`
	ToolHung         bool `json:"tool_hung"`
	ApprovalPending  bool `json:"approval_pending"`
	ApprovalTimedOut bool `json:"approval_timed_out"`
	ActiveAdapter    bool `json:"active_adapter"`
	ActiveTurn       bool `json:"active_turn"`

	QuietSeconds int64 `json:"quiet_seconds"`
	QuietMinutes int   `json:"quiet_minutes"`

	SoftStopRequested bool   `json:"soft_stop_requested"`
	Disabled          bool   `json:"disabled"`
	DefaultAction     string `json:"default_action"`

	DetectedAt time.Time `json:"detected_at"`
}

// TaskRuntimeState 实现 AgentRuntimeProvider：从 TaskRunner 的活跃进程/ACP 会话/
// 轮次队列读取运行时事实。nil-safe。
func (tr *TaskRunner) TaskRuntimeState(taskID string) AgentTaskRuntimeState {
	st := AgentTaskRuntimeState{TaskID: taskID}
	if tr == nil || taskID == "" {
		return st
	}
	tr.mu.Lock()
	lp := tr.running[taskID]
	tr.mu.Unlock()
	if lp != nil {
		st.ActiveAdapter = true
		st.ActiveTurn = true
		st.Known = true
	}
	tr.wireMu.Lock()
	w := tr.wires[taskID]
	tr.wireMu.Unlock()
	if w != nil {
		st.Known = true
	}
	if tr.agentMgr != nil && tr.agentMgr.Adapter(taskID) != nil {
		st.ActiveAdapter = true
		st.Known = true
	}
	tr.turnMu.Lock()
	q := tr.turns[taskID]
	tr.turnMu.Unlock()
	if q != nil {
		q.mu.Lock()
		if q.busy || len(q.jobs) > 0 {
			st.ActiveTurn = true
			st.Known = true
		}
		q.mu.Unlock()
	}
	// 有活跃 adapter 但当前没有在跑轮次（保活空闲）不算活跃轮次；
	// 反之有排队轮次也算活跃轮次。
	return st
}

// AgentRuntimeTracker 记录软停请求（软停保留条目「已请求软停」禁用态，AC-4.3）。
type AgentRuntimeTracker struct {
	mu       sync.Mutex
	softStop map[string]time.Time
}

func NewAgentRuntimeTracker() *AgentRuntimeTracker {
	return &AgentRuntimeTracker{softStop: make(map[string]time.Time)}
}

func (t *AgentRuntimeTracker) RequestSoftStop(taskID string) time.Time {
	if t == nil || strings.TrimSpace(taskID) == "" {
		return time.Time{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.softStop == nil {
		t.softStop = make(map[string]time.Time)
	}
	if at, ok := t.softStop[taskID]; ok {
		return at
	}
	at := time.Now()
	t.softStop[taskID] = at
	return at
}

func (t *AgentRuntimeTracker) ClearSoftStop(taskID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	delete(t.softStop, taskID)
	t.mu.Unlock()
}

func (t *AgentRuntimeTracker) SoftStopRequested(taskID string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	_, ok := t.softStop[taskID]
	t.mu.Unlock()
	return ok
}

// ApplySoftStopMark 把软停请求标记应用到异常项（状态改为 soft_stop_requested，
// disabled=true，保留条目与 kind）。
func ApplySoftStopMark(item *AbnormalTask, requested bool) {
	if item == nil {
		return
	}
	item.SoftStopRequested = requested
	if requested {
		item.Status = AbnormalStatusSoftStopRequested
		item.Disabled = true
	}
}

func abnormalKindLabel(kind string) string {
	switch kind {
	case AbnormalKindStuck:
		return "卡死"
	case AbnormalKindOrphan:
		return "孤儿"
	default:
		return kind
	}
}

// DetectAbnormalTasks 聚合任务库与运行时状态，判定异常任务列表（纯函数）。
//
// provider 为 nil 时按「无运行时信息」处理：running 任务若近期有事件且无挂起/超时，
// 可能被判定为孤儿（running 且无活跃 adapter/轮次）—— 生产总是注入 TaskRunner。
func DetectAbnormalTasks(tasks []*model.Task, provider AgentRuntimeProvider, cfg AgentRuntimeConfig) []AbnormalTask {
	cfg = cfg.normalized()
	now := cfg.Now()
	out := make([]AbnormalTask, 0)
	for _, t := range tasks {
		if t == nil {
			continue
		}
		var st AgentTaskRuntimeState
		if provider != nil {
			st = provider.TaskRuntimeState(t.ID)
		}
		item, ok := classifyAbnormalTask(t, st, cfg, now)
		if ok {
			out = append(out, item)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == AbnormalKindStuck
		}
		if out[i].QuietSeconds != out[j].QuietSeconds {
			return out[i].QuietSeconds > out[j].QuietSeconds
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// DetectAbnormalTasksFromStore 从任务库读取任务并判定。
func DetectAbnormalTasksFromStore(store *TaskStore, provider AgentRuntimeProvider, cfg AgentRuntimeConfig) []AbnormalTask {
	var tasks []*model.Task
	if store != nil {
		tasks = store.List()
	}
	return DetectAbnormalTasks(tasks, provider, cfg)
}

// classifyAbnormalTask 判定单个任务（返回 false 表示正常/终态，不进入异常列表）。
func classifyAbnormalTask(t *model.Task, st AgentTaskRuntimeState, cfg AgentRuntimeConfig, now time.Time) (AbnormalTask, bool) {
	if t == nil {
		return AbnormalTask{}, false
	}
	// 只在运行态里找异常：终态（completed/failed/cancelled）、pending、planned 都不算。
	if t.Status != model.TaskRunning && t.Status != model.TaskWaitingInput {
		return AbnormalTask{}, false
	}
	// waiting_input(choice) 是进程已退出的合法持久态，不是异常。
	if t.Status == model.TaskWaitingInput && t.CurrentDecision != nil &&
		t.CurrentDecision.Kind == model.DecisionKindChoice {
		return AbnormalTask{}, false
	}

	lastActivity := taskLastActivity(t)
	if !st.LastActivityAt.IsZero() && st.LastActivityAt.After(lastActivity) {
		lastActivity = st.LastActivityAt
	}
	quiet := now.Sub(lastActivity)
	if quiet < 0 {
		quiet = 0
	}

	item := AbnormalTask{
		ID:             t.ID,
		TaskID:         t.ID,
		TaskStatus:     t.Status,
		Status:         string(t.Status),
		Title:          t.Title,
		Prompt:         t.Prompt,
		ProjectID:      t.ProjectID,
		ProjectPath:    t.ProjectPath,
		Agent:          t.Agent,
		Model:          t.Model,
		OriginBotID:    t.OriginBotID,
		OriginChannel:  t.OriginChannel,
		OriginIdentity: t.OriginIdentity,
		ActiveAdapter:  st.ActiveAdapter,
		ActiveTurn:     st.ActiveTurn,
		QuietSeconds:   int64(quiet / time.Second),
		QuietMinutes:   int(quiet / time.Minute),
		DetectedAt:     now,
	}

	var stuckReasons []string
	// 2) 工具挂起：运行时报告或任务事件里最后一条工具调用长时间无结果。
	if toolHung(t, st, cfg, now) {
		item.ToolHung = true
		stuckReasons = append(stuckReasons, AbnormalReasonToolHung)
	}
	// 3) 审批超时未决。
	if approvalPending := approvalPending(t, st); approvalPending {
		item.ApprovalPending = true
		since := approvalSince(t, st)
		if !since.IsZero() && now.Sub(since) >= cfg.ApprovalTimeout {
			item.ApprovalTimedOut = true
			stuckReasons = append(stuckReasons, AbnormalReasonApprovalTimeout)
		}
	}
	// 1) 长空窗无事件（stalled）：只对 running 判定（waiting_input 审批超时另算）。
	// 放在工具挂起/审批超时之后：更具体的异常原因优先作为主 Reason，stalled 仍记入 Reasons。
	if t.Status == model.TaskRunning && quiet >= cfg.StalledThreshold {
		item.Stalled = true
		stuckReasons = append(stuckReasons, AbnormalReasonStalled)
	}

	if len(stuckReasons) > 0 {
		item.Kind = AbnormalKindStuck
		item.KindLabel = abnormalKindLabel(AbnormalKindStuck)
		item.Reason = stuckReasons[0]
		item.Reasons = stuckReasons
		item.DefaultAction = AbnormalActionSoftStop
		return item, true
	}

	// 孤儿：running 但无活跃 adapter / 轮次（正常在跑的 running 两者至少其一）。
	if t.Status == model.TaskRunning && !st.ActiveAdapter && !st.ActiveTurn {
		item.Kind = AbnormalKindOrphan
		item.KindLabel = abnormalKindLabel(AbnormalKindOrphan)
		item.DefaultAction = AbnormalActionRecycle
		if !st.ActiveAdapter && !st.ActiveTurn {
			item.Reason = AbnormalReasonNoActiveAdapter
			item.Reasons = []string{AbnormalReasonNoActiveAdapter, AbnormalReasonNoActiveTurn}
		} else if !st.ActiveAdapter {
			item.Reason = AbnormalReasonNoActiveAdapter
			item.Reasons = []string{AbnormalReasonNoActiveAdapter}
		} else {
			item.Reason = AbnormalReasonNoActiveTurn
			item.Reasons = []string{AbnormalReasonNoActiveTurn}
		}
		return item, true
	}
	return AbnormalTask{}, false
}

func taskLastActivity(t *model.Task) time.Time {
	last := time.Time{}
	if len(t.Events) > 0 {
		// 事件时间才是真实活动；UpdatedAt 可能被非活动写操作（如建库/模型切换）刷新。
		for _, ev := range t.Events {
			if ev.At.After(last) {
				last = ev.At
			}
		}
	}
	if last.IsZero() {
		last = t.UpdatedAt
		if t.StartedAt != nil && t.StartedAt.After(last) {
			last = *t.StartedAt
		}
	}
	if last.IsZero() {
		last = t.CreatedAt
	}
	return last
}

func toolHung(t *model.Task, st AgentTaskRuntimeState, cfg AgentRuntimeConfig, now time.Time) bool {
	if st.ToolHung {
		return true
	}
	// 任务事件兜底：存在 EventToolUse 没有对应 EventToolResult，且持续超过阈值。
	pending := map[string]time.Time{}
	var order []string
	for _, ev := range t.Events {
		switch ev.Type {
		case model.EventToolUse, model.EventToolInvocation:
			key := ev.ToolUseID
			if key == "" {
				key = ev.ToolName
			}
			if _, exists := pending[key]; !exists {
				order = append(order, key)
			}
			pending[key] = ev.At
		case model.EventToolResult, model.EventPermissionDecision:
			key := ev.ToolUseID
			if key == "" {
				key = ev.ToolName
			}
			delete(pending, key)
		}
	}
	for _, key := range order {
		at, ok := pending[key]
		if !ok || at.IsZero() {
			continue
		}
		if now.Sub(at) >= cfg.ToolHungThreshold {
			return true
		}
	}
	return false
}

func approvalPending(t *model.Task, st AgentTaskRuntimeState) bool {
	if st.PendingApproval {
		return true
	}
	if t.CurrentDecision == nil {
		return false
	}
	// choice 决策不是审批；空 kind 兼容旧数据按 approval 处理。
	return t.CurrentDecision.Kind != model.DecisionKindChoice
}

func approvalSince(t *model.Task, st AgentTaskRuntimeState) time.Time {
	if !st.PendingApprovalSince.IsZero() {
		return st.PendingApprovalSince
	}
	if t.CurrentDecision != nil && !t.CurrentDecision.CreatedAt.IsZero() {
		return t.CurrentDecision.CreatedAt
	}
	if s := t.UpdatedAt; !s.IsZero() {
		return s
	}
	return t.CreatedAt
}

// RuntimeThresholdsJSON 返回阈值摘要（分钟/秒，供 API 响应展示/测试）。
func (c AgentRuntimeConfig) RuntimeThresholdsJSON() map[string]any {
	n := c.normalized()
	return map[string]any{
		"stalled_minutes":          int(n.StalledThreshold / time.Minute),
		"stalled_seconds":          int(n.StalledThreshold / time.Second),
		"tool_hung_minutes":        int(n.ToolHungThreshold / time.Minute),
		"tool_hung_seconds":        int(n.ToolHungThreshold / time.Second),
		"approval_timeout_minutes": int(n.ApprovalTimeout / time.Minute),
		"approval_timeout_seconds": int(n.ApprovalTimeout / time.Second),
	}
}
