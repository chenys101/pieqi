package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// R3 周期补拉（UC-1 / UC-2，AC-1.1~1.5、AC-2.2）。
//
// 背景：唤醒只来自 completeTask / failTask 这类**边沿触发**。进程重启、事件丢失、
// 或某张票恰好在两次回调之间被创建，都会让「依赖已齐」的 planned 票永久停摆
// （页面看着像卡住）。补拉是第二触发点：按**状态**周期扫描 active 需求，把
// 满足「依赖齐 + 就绪超阈值」的 planned 票送进与主路径**完全相同**的门禁。
//
// 设计取舍（见 docs/changes/20261210/baf501b9/design.md §2.4 / §3.2）：
//   - 独立 goroutine（不搭 reaper 的 ticker），随进程退出；
//   - 只读任务/需求状态，**不读事件日志**（AC-1.5）；
//   - 不新造锁：并发唯一性交给 ActivatePlanned 的锁内 CAS（AC-2.1/2.2）。

// ReconcileConfig 周期补拉参数，对应 config.reconcile。
type ReconcileConfig struct {
	Enabled  bool
	Interval time.Duration // 扫描周期；<=0 用 30s
	MinWait  time.Duration // 就绪阈值；<=0 用 30s
}

const (
	defaultReconcileInterval = 30 * time.Second
	defaultReconcileMinWait  = 30 * time.Second

	// 单轮候选上限：按就绪时长升序取前 N，防止一次扫爆（剩余下一轮继续）。
	reconcileMaxCandidates = 200
	// 单轮激活上限：每需求每轮最多启动 N 张（实现类仍受 maxImpl 约束）。
	reconcileMaxActivations = 50
)

func (c ReconcileConfig) interval() time.Duration {
	if c.Interval > 0 {
		return c.Interval
	}
	return defaultReconcileInterval
}

func (c ReconcileConfig) minWait() time.Duration {
	if c.MinWait > 0 {
		return c.MinWait
	}
	return defaultReconcileMinWait
}

// SetReconcileConfig 注入补拉参数（main 在启动 goroutine 前调用一次）。
func (tr *TaskRunner) SetReconcileConfig(c ReconcileConfig) {
	if tr == nil {
		return
	}
	tr.reconcileCfg = c
}

// RunReconcile 周期补拉主循环：每个 interval 跑一次 ReconcileOnce，ctx 取消即退出。
//
// 不在启动时立刻跑一轮：进程刚起来时队列通常是空/正在恢复，先让主路径把持久化
// 状态接回来；最坏等到一个周期（30s）也仍在「60s 内拉起」的承诺里。
func (tr *TaskRunner) RunReconcile(ctx context.Context) {
	if tr == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	interval := tr.reconcileCfg.interval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	tr.logger.Info("reconcile loop started",
		zap.Duration("interval", interval),
		zap.Duration("min_wait", tr.reconcileCfg.minWait()))
	for {
		select {
		case <-ctx.Done():
			tr.logger.Info("reconcile loop stopped")
			return
		case <-ticker.C:
			tr.ReconcileOnce(ctx)
		}
	}
}

// ReconcileOnce 用当前墙钟跑一轮补拉（生产由 RunReconcile 调用）。
func (tr *TaskRunner) ReconcileOnce(ctx context.Context) {
	if tr == nil {
		return
	}
	tr.reconcileOnceAt(ctx, time.Now())
}

// reconcileOnceAt 是补拉的唯一实现，now 可注入以便单测推进假时钟（AC-1.1/1.2）。
//
// 扫描判据（只读状态，不读事件）：
//  1. 需求 Status==active 且有 pinned plan；
//  2. ReadyPlannedTasks：依赖齐 + planned；
//  3. 就绪时长 >= min_wait（就绪时长按 max(依赖.FinishedAt)，缺失回落票 UpdatedAt）；
//  4. 按就绪时长升序，截断到 reconcileMaxCandidates；
//  5. 逐张过 startPlannedTasks 同一门禁，最多启动 reconcileMaxActivations 张。
func (tr *TaskRunner) reconcileOnceAt(ctx context.Context, now time.Time) {
	if tr == nil || tr.requirements == nil || tr.store == nil {
		return
	}
	// 防重入：单轮不并发。即便两轮重叠，票的并发唯一性仍由 ActivatePlanned 保证。
	if !tr.reconcileBusy.CompareAndSwap(false, true) {
		tr.logger.Debug("reconcile skipped: previous round still running")
		return
	}
	defer tr.reconcileBusy.Store(false)

	minWait := tr.reconcileCfg.minWait()
	for _, r := range tr.requirements.List() {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		if r == nil || r.Status != model.RequirementActive {
			continue
		}
		// 无 pinned plan 的需求不参与：没有可执行的图，补拉无从判断候选。
		if r.ExecutionPin == nil || strings.TrimSpace(r.ExecutionPin.PlanRevisionID) == "" {
			continue
		}
		tr.reconcileRequirement(r, now, minWait)
	}
}

// reconcileRequirement 处理单个需求的一轮补拉。
func (tr *TaskRunner) reconcileRequirement(r *model.Requirement, now time.Time, minWait time.Duration) {
	ready := ReadyPlannedTasks(tr.store, r.ID)
	if len(ready) == 0 {
		return
	}

	type candidate struct {
		task  *model.Task
		since time.Time
	}
	cands := make([]candidate, 0, len(ready))
	for _, t := range ready {
		since := reconcileReadySince(tr.store, t)
		if now.Sub(since) < minWait {
			continue // 就绪未超阈值：AC-1.2
		}
		cands = append(cands, candidate{task: t, since: since})
	}
	if len(cands) == 0 {
		return
	}
	// 就绪越久越优先：积压时先救最老的，且截断不影响下一次继续。
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].since.Before(cands[j].since) })
	if len(cands) > reconcileMaxCandidates {
		cands = cands[:reconcileMaxCandidates]
	}

	activated := 0
	for _, c := range cands {
		if activated >= reconcileMaxActivations {
			break
		}
		// 逐张走同一门禁，才能精确统计本轮真正启动了几张（并让 maxImpl 每张现取现判）。
		skips := tr.startPlannedTasks(r.ID, []*model.Task{c.task})
		if len(skips) == 0 {
			activated++
			tr.recordReconcileStarted(r.ID, c.task, now.Sub(c.since))
			continue
		}
		for _, sk := range skips {
			tr.recordReconcileSkip(r.ID, sk, c.task)
		}
	}
}

// reconcileReadySince 计算票的「就绪起点」：所有依赖 FinishedAt 的最大值；
// 无依赖、或任一依赖缺 FinishedAt 时回落票 UpdatedAt（requirement §4 U-3）。
func reconcileReadySince(store *TaskStore, t *model.Task) time.Time {
	if t == nil {
		return time.Time{}
	}
	if len(t.DependsOn) == 0 || store == nil {
		return t.UpdatedAt
	}
	var since time.Time
	for _, depID := range t.DependsOn {
		if strings.TrimSpace(depID) == "" {
			continue
		}
		dep, ok := store.Get(depID)
		if !ok || dep.FinishedAt == nil {
			return t.UpdatedAt
		}
		if dep.FinishedAt.After(since) {
			since = *dep.FinishedAt
		}
	}
	if since.IsZero() {
		return t.UpdatedAt
	}
	return since
}

// recordReconcileStarted 记一条补拉成功事件（写需求事件，避免污染任务事件流 ——
// AC-1.5 要求「零事件票」仍能被拉起，任务自身的事件必须保持为空）。
func (tr *TaskRunner) recordReconcileStarted(reqID string, t *model.Task, waited time.Duration) {
	if t != nil {
		tr.clearReconcileSkip(reqID + "|" + t.ID)
	}
	label := reconcileTaskLabel(t)
	tr.recordRequirementStatus(reqID,
		fmt.Sprintf("reconcile started %s (waited %s)", label, waited.Round(time.Second)))
	tr.logger.Info("reconcile started starved planned task",
		zap.String("requirement", reqID),
		zap.String("task", taskIDOf(t)),
		zap.Duration("waited", waited))
}

// recordReconcileSkip 记录「候选被门禁挡住」的原因。
//
// 同票同因只在首次/原因变化时记 Info + 需求事件，其余降 Debug（空转不刷屏）。
// 「already activated」是正常并发让位，不记事件。
func (tr *TaskRunner) recordReconcileSkip(reqID string, sk StartSkip, t *model.Task) {
	if sk.Reason == startSkipAlreadyActivated {
		return
	}
	key := reqID + "|" + sk.TaskID
	tr.reconcileSkipMu.Lock()
	if tr.reconcileSkip == nil {
		tr.reconcileSkip = make(map[string]string)
	}
	prev, seen := tr.reconcileSkip[key]
	if seen && prev == sk.Reason {
		tr.reconcileSkipMu.Unlock()
		tr.logger.Debug("reconcile skip repeated",
			zap.String("task", sk.TaskID), zap.String("reason", sk.Reason))
		return
	}
	tr.reconcileSkip[key] = sk.Reason
	tr.reconcileSkipMu.Unlock()

	tr.recordRequirementStatus(reqID,
		fmt.Sprintf("reconcile skipped %s: %s", reconcileTaskLabel(t), sk.Reason))
	tr.logger.Info("reconcile skipped planned task",
		zap.String("requirement", reqID),
		zap.String("task", sk.TaskID),
		zap.String("reason", sk.Reason))
}

func (tr *TaskRunner) clearReconcileSkip(key string) {
	tr.reconcileSkipMu.Lock()
	if tr.reconcileSkip != nil {
		delete(tr.reconcileSkip, key)
	}
	tr.reconcileSkipMu.Unlock()
}

// recordRequirementStatus 追加一条需求级 status 事件（可观测面：R-U4 默认进需求时间线）。
func (tr *TaskRunner) recordRequirementStatus(reqID, text string) {
	if tr.requirements == nil || strings.TrimSpace(reqID) == "" {
		return
	}
	if _, err := tr.requirements.RecordEvent(reqID, model.ReqEventStatus, text, ""); err != nil {
		tr.logger.Warn("record reconcile event",
			zap.String("requirement", reqID), zap.Error(err))
	}
}

func reconcileTaskLabel(t *model.Task) string {
	if t == nil {
		return ""
	}
	if s := strings.TrimSpace(t.Title); s != "" {
		return s
	}
	return t.ID
}

func taskIDOf(t *model.Task) string {
	if t == nil {
		return ""
	}
	return t.ID
}
