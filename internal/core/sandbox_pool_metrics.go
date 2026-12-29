package core

import (
	"time"

	"go.uber.org/zap"

	"pieqi/internal/sandbox"
)

// 沙箱预热池四个指标的**唯一口径定义**（需求 9a155d36 design.md §3 定稿、
// requirement.md AC-2.1～2.4）。起止点、单位、缺失值语义只写在这一张表里；
// 埋点处只负责取时刻，不许在别的包/界面另算一份（见 requirement_metrics.go
// 「口径写在一处，不在界面算」的先例）。输出接现有结构化日志出口，字段名即指标名。

// PoolMetric 是指标名（同时是结构化日志字段名）。
type PoolMetric string

const (
	MetricPoolClaimOverhead PoolMetric = "pool_claim_overhead"
	MetricRepoLockWait      PoolMetric = "repo_lock_wait"
	MetricProjectSlotWait   PoolMetric = "project_slot_wait"
	MetricFirstModelRequest PoolMetric = "first_model_request"
)

// PoolMetricUnitMS 四个指标统一单位：毫秒（整数，Sub().Milliseconds() 截断到 ms）。
const PoolMetricUnitMS = "ms"

// 缺失值原因（不打点，只标注）。
const (
	PoolMetricMissingTimestamp      = "missing start or end timestamp"
	PoolMetricMissingEndBeforeStart = "end before start"
	PoolMetricMissingNoReadyLease   = "cold start: no ready lease"
	PoolMetricMissingNoTask         = "task not found"
)

// PoolMetricSpec 一条指标口径：起点、终点、单位、缺失值语义。
type PoolMetricSpec struct {
	Name    PoolMetric
	Start   string
	End     string
	Unit    string
	Missing string
}

// PoolMetricSpecs 四个指标的全部口径，顺序固定（单测据此锁口径）。
var PoolMetricSpecs = []PoolMetricSpec{
	{
		Name:    MetricPoolClaimOverhead,
		Start:   "ready lease 池行 created_at",
		End:     "claim 完成（ready→claiming CAS 成功时刻）",
		Unit:    PoolMetricUnitMS,
		Missing: "冷启动无 ready lease → 不打点并标注",
	},
	{
		Name:    MetricRepoLockWait,
		Start:   "开始等仓库会话锁（首次争用）",
		End:     "拿到锁",
		Unit:    PoolMetricUnitMS,
		Missing: "未等待 → 不打点",
	},
	{
		Name:    MetricProjectSlotWait,
		Start:   "开始等项目并发槽（槽满排队）",
		End:     "拿到槽",
		Unit:    PoolMetricUnitMS,
		Missing: "未等待 → 不打点",
	},
	{
		Name:    MetricFirstModelRequest,
		Start:   "任务创建/认领（task.created_at）",
		End:     "首次模型请求发出（RunRich → session/prompt）",
		Unit:    PoolMetricUnitMS,
		Missing: "未到模型（如审批卡住/门禁失败）→ 不打点并标注",
	},
}

// PoolMetricSpecFor 取一个指标的口径；未知指标返回 false（不打点）。
func PoolMetricSpecFor(name PoolMetric) (PoolMetricSpec, bool) {
	for _, spec := range PoolMetricSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	return PoolMetricSpec{}, false
}

// poolMetricMS 按口径把起止点换算成毫秒。缺失时返回原因，由调用方不打点并标注，
// 绝不伪造 0（0 只有真实起止点相等/不足 1ms 时才是合法值）。
func poolMetricMS(start, end time.Time) (int64, string) {
	if start.IsZero() || end.IsZero() {
		return 0, PoolMetricMissingTimestamp
	}
	if end.Before(start) {
		return 0, PoolMetricMissingEndBeforeStart
	}
	return end.Sub(start).Milliseconds(), ""
}

const (
	poolMetricLogMessage     = "sandbox pool metric"
	poolMetricSkippedMessage = "sandbox pool metric skipped"
)

// logPoolMetricTo 把一个数值接到现有结构化日志出口：metric/task/unit + <指标名>=<ms>。
// 起止点缺失时改走 skipped 标注，日志里不出现指标数字段。
func logPoolMetricTo(logger *zap.Logger, name PoolMetric, taskID string, start, end time.Time, extra ...zap.Field) {
	if logger == nil {
		logger = zap.NewNop()
	}
	spec, ok := PoolMetricSpecFor(name)
	if !ok {
		return
	}
	ms, reason := poolMetricMS(start, end)
	if reason != "" {
		logPoolMetricSkippedTo(logger, name, taskID, reason, extra...)
		return
	}
	fields := []zap.Field{
		zap.String("metric", string(name)),
		zap.String("task", taskID),
		zap.String("unit", spec.Unit),
		zap.Int64(string(name), ms),
	}
	fields = append(fields, extra...)
	logger.Info(poolMetricLogMessage, fields...)
}

// logPoolMetricSkippedTo 标注一次「不打点」：只有 metric/task/reason，没有指标数值字段。
func logPoolMetricSkippedTo(logger *zap.Logger, name PoolMetric, taskID, reason string, extra ...zap.Field) {
	if logger == nil {
		logger = zap.NewNop()
	}
	fields := []zap.Field{
		zap.String("metric", string(name)),
		zap.String("task", taskID),
		zap.String("reason", reason),
	}
	fields = append(fields, extra...)
	logger.Debug(poolMetricSkippedMessage, fields...)
}

func (tr *TaskRunner) logPoolMetric(name PoolMetric, taskID string, start, end time.Time, extra ...zap.Field) {
	if tr == nil {
		return
	}
	logPoolMetricTo(tr.logger, name, taskID, start, end, extra...)
}

func (tr *TaskRunner) skipPoolMetric(name PoolMetric, taskID, reason string, extra ...zap.Field) {
	if tr == nil {
		return
	}
	logPoolMetricSkippedTo(tr.logger, name, taskID, reason, extra...)
}

// installPoolMetricsHooks 把 OS 层的「等待起止点」接到 core 的指标出口。
// repo_lock_wait 只在仓库会话锁真的发生争用时触发（未等待 → 不打点）；
// project_slot_wait 由 SetAgentManager 通过 slotWaitObserverSetter 接线。
// 两个底层包只给原始时刻，不换算、不定义口径。
func (tr *TaskRunner) installPoolMetricsHooks() {
	if tr == nil {
		return
	}
	sandbox.SetRepoSessionLockWaitObserver(func(taskID string, start, end time.Time) {
		tr.logPoolMetric(MetricRepoLockWait, taskID, start, end)
	})
}

// onProjectSlotWait 是 agent 会话层「槽满排队 → 拿到槽」的观测终点。
func (tr *TaskRunner) onProjectSlotWait(taskID, projectID string, start, end time.Time) {
	tr.logPoolMetric(MetricProjectSlotWait, taskID, start, end, zap.String("project", projectID))
}

// slotWaitObserverSetter 是 agent 会话管理器可选的项目并发槽等待观测接口
// （只有 *agent.AgentManager 实现；单测 fake agentRunner 不必加方法）。
type slotWaitObserverSetter interface {
	SetSlotWaitObserver(fn func(taskID, projectID string, start, end time.Time))
}

// logFirstModelRequest 在首次模型请求发出时打点：起点 = 任务创建/认领
// （TaskStore.Create 写入的 CreatedAt），终点 = 此刻。只在第一次 RunRich 打一次，
// 续问/保活轮次不重打；没走到模型请求（审批卡住、门禁失败）的路径根本不调用它。
func (tr *TaskRunner) logFirstModelRequest(taskID string) {
	if tr == nil || tr.store == nil {
		return
	}
	if _, loaded := tr.poolMetricFirstRequest.LoadOrStore(taskID, struct{}{}); loaded {
		return
	}
	t, ok := tr.store.Get(taskID)
	if !ok || t == nil {
		tr.skipPoolMetric(MetricFirstModelRequest, taskID, PoolMetricMissingNoTask)
		return
	}
	tr.logPoolMetric(MetricFirstModelRequest, taskID, t.CreatedAt, time.Now())
}
