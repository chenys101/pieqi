package core

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TK-01 / AC-2.1～2.4、AC-2.6：四指标口径（起止点、单位 ms、缺失值）定向单测。
// 口径唯一真相是 sandbox_pool_metrics.go 的 PoolMetricSpecs，断言只照那张表判。

func newPoolMetricsLogger() (*zap.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return zap.New(core), logs
}

// poolMetricPoints 取结构化日志出口里真正「打了点」的条目（有 <指标名> 数值字段）。
func poolMetricPoints(logs *observer.ObservedLogs, name PoolMetric) []map[string]interface{} {
	var out []map[string]interface{}
	for _, e := range logs.FilterMessage(poolMetricLogMessage).All() {
		m := e.ContextMap()
		if _, ok := m[string(name)]; ok {
			out = append(out, m)
		}
	}
	return out
}

func poolMetricValue(t *testing.T, logs *observer.ObservedLogs, name PoolMetric) (map[string]interface{}, int64) {
	t.Helper()
	pts := poolMetricPoints(logs, name)
	if len(pts) != 1 {
		t.Fatalf("metric %s: got %d points, want exactly 1; logs=%v", name, len(pts), logs.All())
	}
	v, ok := pts[0][string(name)].(int64)
	if !ok {
		t.Fatalf("metric %s: value field is %T, want int64 (ms)", name, pts[0][string(name)])
	}
	if pts[0]["unit"] != PoolMetricUnitMS {
		t.Fatalf("metric %s: unit=%v, want %s", name, pts[0]["unit"], PoolMetricUnitMS)
	}
	if v < 0 {
		t.Fatalf("metric %s: value=%d must be >= 0", name, v)
	}
	return pts[0], v
}

func assertNoPoolMetricPoint(t *testing.T, logs *observer.ObservedLogs, name PoolMetric) {
	t.Helper()
	if pts := poolMetricPoints(logs, name); len(pts) != 0 {
		t.Fatalf("metric %s must not be emitted (缺失值不打点), got %v", name, pts)
	}
}

// AC-2.1：四个指标名在代码中均有实现，起止点/单位/缺失值语义统一写在一处。
func TestPoolMetricsDefinitions(t *testing.T) {
	if len(PoolMetricSpecs) != 4 {
		t.Fatalf("specs=%d, want 4", len(PoolMetricSpecs))
	}
	want := []PoolMetric{MetricPoolClaimOverhead, MetricRepoLockWait, MetricProjectSlotWait, MetricFirstModelRequest}
	seen := map[PoolMetric]bool{}
	for i, spec := range PoolMetricSpecs {
		if spec.Name != want[i] {
			t.Errorf("specs[%d].Name=%q, want %q", i, spec.Name, want[i])
		}
		if seen[spec.Name] {
			t.Errorf("duplicate metric %q", spec.Name)
		}
		seen[spec.Name] = true
		if spec.Unit != PoolMetricUnitMS {
			t.Errorf("metric %s unit=%q, want %s", spec.Name, spec.Unit, PoolMetricUnitMS)
		}
		if spec.Start == "" || spec.End == "" || spec.Missing == "" {
			t.Errorf("metric %s 口径不全: start=%q end=%q missing=%q", spec.Name, spec.Start, spec.End, spec.Missing)
		}
		got, ok := PoolMetricSpecFor(spec.Name)
		if !ok || got != spec {
			t.Errorf("PoolMetricSpecFor(%s)=%+v,%v, want %+v", spec.Name, got, ok, spec)
		}
	}
	if _, ok := PoolMetricSpecFor("not_a_metric"); ok {
		t.Fatal("unknown metric must not have a spec")
	}
}

// 单位与缺失值：ms 换算、缺失不打点并标注、0 只在真实起止点相等时合法。
func TestPoolMetrics_UnitAndMissingValues(t *testing.T) {
	start := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name   string
		start  time.Time
		end    time.Time
		wantMS int64
		reason string
	}{
		{"1250ms", start, start.Add(1250 * time.Millisecond), 1250, ""},
		{"sub-ms is a legal zero", start, start.Add(900 * time.Microsecond), 0, ""},
		{"missing start", time.Time{}, start, 0, PoolMetricMissingTimestamp},
		{"missing end", start, time.Time{}, 0, PoolMetricMissingTimestamp},
		{"end before start", start, start.Add(-time.Millisecond), 0, PoolMetricMissingEndBeforeStart},
	}
	for _, tc := range cases {
		ms, reason := poolMetricMS(tc.start, tc.end)
		if ms != tc.wantMS || reason != tc.reason {
			t.Errorf("%s: poolMetricMS=(%d,%q), want (%d,%q)", tc.name, ms, reason, tc.wantMS, tc.reason)
		}
		logger, logs := newPoolMetricsLogger()
		logPoolMetricTo(logger, MetricFirstModelRequest, "task-1", tc.start, tc.end)
		if tc.reason != "" {
			assertNoPoolMetricPoint(t, logs, MetricFirstModelRequest)
			skipped := logs.FilterMessage(poolMetricSkippedMessage).All()
			if len(skipped) != 1 || skipped[0].ContextMap()["reason"] != tc.reason {
				t.Errorf("%s: 缺失值必须标注 reason=%q, got %v", tc.name, tc.reason, skipped)
			}
		} else {
			_, got := poolMetricValue(t, logs, MetricFirstModelRequest)
			if got != tc.wantMS {
				t.Errorf("%s: 出口数值=%d, want %d", tc.name, got, tc.wantMS)
			}
		}
	}
	// 未知指标不打点。
	logger, logs := newPoolMetricsLogger()
	logPoolMetricTo(logger, "unknown_metric", "task-1", start, start.Add(time.Second))
	if len(logs.All()) != 0 {
		t.Fatalf("unknown metric must not log: %v", logs.All())
	}
}

// AC-2.2：pool_claim_overhead 起点 = ready lease 池行 created_at，终点 = claim 完成。
// 池命中任务（taskID=leaseID）可读出数值；冷启动无 ready lease → 不打点并标注。
func TestPoolMetrics_PoolClaimOverhead(t *testing.T) {
	tr, _, rt, pool, fake, work := newClaimTestEnv(t)
	logger, logs := newPoolMetricsLogger()
	tr.logger = logger
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy", Model: "m1", Mode: "default"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "pool-lease-metrics", work, in)
	if lease.CreatedAt.IsZero() {
		t.Fatal("ready lease 池行 created_at 缺失，起止点无从验证")
	}

	before := time.Now()
	claimed, ok := tr.TryClaimPooledSandboxTask(context.Background(), in)
	after := time.Now()
	if !ok || claimed.LeaseID != lease.LeaseID {
		t.Fatalf("TryClaimPooledSandboxTask ok=%v lease=%+v, want %s", ok, claimed, lease.LeaseID)
	}
	point, ms := poolMetricValue(t, logs, MetricPoolClaimOverhead)
	if point["task"] != lease.LeaseID {
		t.Errorf("task=%v, want leaseID=%s（池命中任务可读出数值）", point["task"], lease.LeaseID)
	}
	// 数值必须落在「created_at → claim 完成时刻」的毫秒区间内（含截断）。
	lo, _ := poolMetricMS(lease.CreatedAt, before)
	hi, _ := poolMetricMS(lease.CreatedAt, after)
	if ms < lo || ms > hi {
		t.Errorf("pool_claim_overhead=%dms 不在 [%d,%d]（起止点口径不符）", ms, lo, hi)
	}

	// 冷启动（无该键 ready lease）：不打点并标注。
	logs.TakeAll()
	cold := PoolClaimInput{ProjectPath: work, Agent: "codebuddy", Model: "cold", Mode: "default"}
	if _, ok := tr.TryClaimPooledSandboxTask(context.Background(), cold); ok {
		t.Fatal("无 ready lease 时必须退回冷启动")
	}
	assertNoPoolMetricPoint(t, logs, MetricPoolClaimOverhead)
	skipped := logs.FilterMessage(poolMetricSkippedMessage).All()
	if len(skipped) != 1 || skipped[0].ContextMap()["reason"] != PoolMetricMissingNoReadyLease {
		t.Fatalf("冷启动缺失值须标注 %q, got %v", PoolMetricMissingNoReadyLease, skipped)
	}
}

// AC-2.3：repo_lock_wait 与 project_slot_wait 分别记录等仓库锁、等并发槽的时长。
// 这里直接验两个观测终点的口径（不同的等待窗口互不混淆）。
func TestPoolMetrics_RepoLockWaitAndProjectSlotWait(t *testing.T) {
	tr := &TaskRunner{}
	logger, logs := newPoolMetricsLogger()
	tr.logger = logger
	start := time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)

	tr.logPoolMetric(MetricRepoLockWait, "task-lock", start, start.Add(120*time.Millisecond))
	tr.onProjectSlotWait("task-slot", "proj-1", start.Add(time.Second), start.Add(time.Second).Add(45*time.Millisecond))

	lockPoint, lockMS := poolMetricValue(t, logs, MetricRepoLockWait)
	slotPoint, slotMS := poolMetricValue(t, logs, MetricProjectSlotWait)
	if lockMS != 120 || slotMS != 45 {
		t.Fatalf("repo_lock_wait=%dms project_slot_wait=%dms, want 120/45（分别计时）", lockMS, slotMS)
	}
	if lockPoint["task"] != "task-lock" || slotPoint["task"] != "task-slot" {
		t.Fatalf("等待任务串台: lock=%v slot=%v", lockPoint["task"], slotPoint["task"])
	}
	if _, ok := lockPoint[string(MetricProjectSlotWait)]; ok {
		t.Fatal("repo_lock_wait 日志不得带 project_slot_wait 字段")
	}
	if _, ok := slotPoint[string(MetricRepoLockWait)]; ok {
		t.Fatal("project_slot_wait 日志不得带 repo_lock_wait 字段")
	}
	if slotPoint["project"] != "proj-1" {
		t.Fatalf("project=%v, want proj-1", slotPoint["project"])
	}
}

// AC-2.3 链路：仓库会话锁真发生争用时，OS 层只给起止时刻，core 出口换算成 ms。
// 未等待（一次拿到锁）不打点。
func TestPoolMetrics_RepoLockWait_ThroughContendedAcquire(t *testing.T) {
	tr := &TaskRunner{}
	logger, logs := newPoolMetricsLogger()
	tr.logger = logger
	tr.installPoolMetricsHooks()
	t.Cleanup(func() { sandbox.SetRepoSessionLockWaitObserver(nil) })

	set := sandbox.NewRepoSessionLockSet(t.TempDir())
	path := t.TempDir()
	l1, err := set.Acquire(context.Background(), path, "holder", time.Second)
	if err != nil {
		t.Fatalf("Acquire holder: %v", err)
	}
	assertNoPoolMetricPoint(t, logs, MetricRepoLockWait) // 未等待 → 不打点

	acquired := make(chan error, 1)
	go func() {
		l2, err := set.Acquire(context.Background(), path, "waiter", 2*time.Second)
		if err == nil {
			_ = l2.Release()
		}
		acquired <- err
	}()
	time.Sleep(80 * time.Millisecond) // 制造一段可测的等锁窗口
	if err := l1.Release(); err != nil {
		t.Fatalf("Release holder: %v", err)
	}
	if err := <-acquired; err != nil {
		t.Fatalf("Acquire waiter: %v", err)
	}
	point, ms := poolMetricValue(t, logs, MetricRepoLockWait)
	if point["task"] != "waiter" {
		t.Fatalf("task=%v, want waiter", point["task"])
	}
	if ms < 40 {
		t.Fatalf("repo_lock_wait=%dms，未体现真实等锁窗口（起止点不对）", ms)
	}
}

// AC-2.3 接线：SetAgentManager 把会话层的槽等待观测接到 core 出口。
type slotWaitObserverFake struct {
	*fakeAgentRunner
	fn func(taskID, projectID string, start, end time.Time)
}

func (f *slotWaitObserverFake) SetSlotWaitObserver(fn func(taskID, projectID string, start, end time.Time)) {
	f.fn = fn
}

func TestPoolMetrics_ProjectSlotWait_Wiring(t *testing.T) {
	tr := &TaskRunner{}
	logger, logs := newPoolMetricsLogger()
	tr.logger = logger
	fake := &slotWaitObserverFake{fakeAgentRunner: newFakeAgentRunner(fakeScript{}, false)}
	tr.SetAgentManager(fake, true, 0)
	if fake.fn == nil {
		t.Fatal("SetAgentManager 未接线项目并发槽等待观测")
	}
	start := time.Now().Add(-100 * time.Millisecond)
	fake.fn("task-1", "proj-1", start, start.Add(37*time.Millisecond))
	_, ms := poolMetricValue(t, logs, MetricProjectSlotWait)
	if ms != 37 {
		t.Fatalf("project_slot_wait=%dms, want 37", ms)
	}
	// 未等待时会话层不回调 → 不打点（口径缺失值语义）。
	logs.TakeAll()
	assertNoPoolMetricPoint(t, logs, MetricProjectSlotWait)
}

// AC-2.4：first_model_request 起点 = 任务创建/认领（task.created_at），
// 终点 = 首次模型请求发出；续问/重复轮次不重打。
func TestPoolMetrics_FirstModelRequest(t *testing.T) {
	store := newTestTaskStore(t)
	logger, logs := newPoolMetricsLogger()
	tr := NewTaskRunner(logger, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)

	before := time.Now()
	task, err := store.Create(&model.Task{
		ID: "task-first-model", LogicalTaskID: "task-first-model", Source: model.SourceHTTP,
		ProjectID: "proj-1", Prompt: "hi", Status: model.TaskPending,
	})
	if err != nil {
		t.Fatalf("store.Create: %v", err)
	}
	if task.CreatedAt.IsZero() {
		t.Fatal("task.created_at 缺失，起点无从验证")
	}
	callBefore := time.Now()
	tr.logFirstModelRequest(task.ID)
	callAfter := time.Now()

	point, ms := poolMetricValue(t, logs, MetricFirstModelRequest)
	if point["task"] != task.ID {
		t.Fatalf("task=%v, want %s", point["task"], task.ID)
	}
	lo, _ := poolMetricMS(task.CreatedAt, callBefore)
	hi, _ := poolMetricMS(task.CreatedAt, callAfter)
	if ms < lo || ms > hi {
		t.Fatalf("first_model_request=%dms 不在 [%d,%d]（起止点口径不符）", ms, lo, hi)
	}
	if task.CreatedAt.Before(before) || task.CreatedAt.After(callAfter) {
		t.Fatalf("task.created_at=%v 不在创建窗口内", task.CreatedAt)
	}

	// 重复轮次（续问/保活）不再打点。
	tr.logFirstModelRequest(task.ID)
	if pts := poolMetricPoints(logs, MetricFirstModelRequest); len(pts) != 1 {
		t.Fatalf("first_model_request 只应在首次模型请求打点一次，got %d", len(pts))
	}
	// 未到模型请求的任务（审批卡住/门禁失败）不会调用埋点 → 不打点并标注由缺失去向保证。
	logs.TakeAll()
	tr.skipPoolMetric(MetricFirstModelRequest, "task-approval-stuck", PoolMetricMissingNoTask)
	assertNoPoolMetricPoint(t, logs, MetricFirstModelRequest)
}
