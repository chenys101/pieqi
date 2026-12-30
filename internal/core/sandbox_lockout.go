package core

import (
	"fmt"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 沙箱账户锁定韧性（2026-12-30）。
//
// 根因链：Chromium 空密码探测（全新 profile 冷启动）→ 4625 失败登录 →
// 10 次/10min 锁死共享账户 srt-sandbox → srt-win CreateProcessWithLogonW
// 0x80070775 → doctor token_probe_failed → 整批沙箱任务 fail-closed，
// 每张票都要手工重建 Attempt。锁定本身是**瞬态**（锁定持续时间后自动解锁），
// 正确的响应是退避重试，而不是把票判死。
//
// 三层：
//  1. doctor 源头把锁定错误分类为 token_probe_account_locked（sandboxd/doctor）；
//  2. wiring 映射为 SandboxWiringCodeAccountLocked；启动路径命中时记录退避窗口，
//     需求票退回 planned（等调度器窗口后自动重试），非需求票 fail 但带明确原因；
//  3. 调度器门禁在窗口内跳过沙箱候选（保持 planned），与 sandbox_repo_session_busy
//     同一套 skip 语义。触发源（系统 Chrome 探测）已由双通道 e2e 消除，本层是
//     未知未来触发源的兜底。

// sandboxAccountLockoutBackoff 锁定退避窗口：本机策略实测 10min 锁定 + 1min 裕量。
// 不读 net accounts（免得起子进程）；策略若改长，窗口过后最多多试一轮再退避。
const sandboxAccountLockoutBackoff = 11 * time.Minute

// noteAccountLocked 记录退避窗口（启动/doctor 命中账户锁定时调用）。
func (tr *TaskRunner) noteAccountLocked() {
	tr.accountLockedMu.Lock()
	tr.accountLockedUntil = time.Now().Add(sandboxAccountLockoutBackoff)
	until := tr.accountLockedUntil
	tr.accountLockedMu.Unlock()
	if tr.logger != nil {
		tr.logger.Warn("sandbox account locked; backing off",
			zap.Time("retry_after", until),
			zap.Duration("backoff", sandboxAccountLockoutBackoff))
	}
}

// sandboxAccountLockedGate 调度门禁：退避窗口内跳过沙箱候选（保持 planned）。
// nil-safe；非沙箱候选直接放行。窗口过后自动放行（无需显式清除）。
func (tr *TaskRunner) sandboxAccountLockedGate(task *model.Task) error {
	if tr == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	tr.accountLockedMu.Lock()
	until := tr.accountLockedUntil
	tr.accountLockedMu.Unlock()
	if time.Now().Before(until) {
		return fmt.Errorf("sandbox account locked until %s (0x80070775 backoff)", until.Format(time.RFC3339))
	}
	return nil
}

// handleSandboxAccountLocked 启动失败统一处置：错误码为 sandbox_account_locked 时
// 记录退避窗口并清理半成品；需求票退回 planned 由调度器窗口后自动重试，
// 非需求票 fail-closed 但带明确原因。返回 true = 已处置（调用方直接 return）。
func (tr *TaskRunner) handleSandboxAccountLocked(task *model.Task, err error) bool {
	if SandboxWiringErrorCode(err) != SandboxWiringCodeAccountLocked {
		return false
	}
	tr.noteAccountLocked()
	tr.destroyOnStartError(task)
	if task.RequirementID != "" && tr.store != nil {
		if _, uerr := tr.store.Update(task.ID, func(t *model.Task) bool {
			if t.Status == model.TaskRunning || t.Status == model.TaskPending {
				t.Status = model.TaskPlanned
				return true
			}
			return false
		}); uerr == nil {
			tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
				Text: "沙箱账户锁定（0x80070775）：已退回 planned，锁定窗口后自动重试"})
			return true
		}
	}
	tr.failTaskWithFailureClass(task.ID,
		"sandbox account locked (0x80070775), retry after lockout window: "+err.Error(),
		model.FailureClassSandboxInitFailed)
	return true
}