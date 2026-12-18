package core

import (
	"context"
	"fmt"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// SetSandboxPreStartGate 注入沙箱任务运行前门（M5-6：doctor EnsureFreshForStartup 重验等）。
func (tr *TaskRunner) SetSandboxPreStartGate(fn func(context.Context, *model.Task) error) {
	if tr == nil {
		return
	}
	tr.sandboxPreStartGate = fn
}

// SetSandboxLeaseMaterialize 注入沙箱任务/新 Attempt 启动前 LeasePlan 自动生成与物化钩子（M5-6 auto-lease）。
func (tr *TaskRunner) SetSandboxLeaseMaterialize(fn func(context.Context, *model.Task) error) {
	if tr == nil {
		return
	}
	tr.sandboxLeaseMaterialize = fn
}

// runSandboxLeaseMaterialize 在 worktree 就绪后、provider/fs-helper/agent 启动前物化 LeasePlan。
func (tr *TaskRunner) runSandboxLeaseMaterialize(ctx context.Context, task *model.Task) error {
	if tr == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	if tr.sandboxLeaseMaterialize == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return tr.sandboxLeaseMaterialize(ctx, task)
}

// SetSandboxRepoSessionRelease 注入同仓单会话锁释放钩子（2.3）：会话进程确认退出后调用。
func (tr *TaskRunner) SetSandboxRepoSessionRelease(fn func(string)) {
	if tr == nil {
		return
	}
	tr.sandboxRepoSessionRelease = fn
}

func (tr *TaskRunner) releaseSandboxRepoSessionLock(taskID string) {
	if tr == nil || tr.sandboxRepoSessionRelease == nil {
		return
	}
	tr.sandboxRepoSessionRelease(taskID)
}

// SetSandboxTaskCleanup 注入沙箱任务终态/取消/失败回收钩子（M5-6）。
func (tr *TaskRunner) SetSandboxTaskCleanup(fn func(*model.Task) error) {
	if tr == nil {
		return
	}
	tr.sandboxCleanup = fn
}

func (tr *TaskRunner) runSandboxPreStartGate(ctx context.Context, task *model.Task) error {
	if tr == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	if tr.sandboxPreStartGate == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return tr.sandboxPreStartGate(ctx, task)
}

// sandboxCleanupKey 标识一次沙箱任务 Attempt 的清理周期。
func sandboxCleanupKey(task *model.Task) string {
	return fmt.Sprintf("%s#%d", task.ID, task.EffectiveAttempt())
}

func isTerminalTaskStatus(st model.TaskStatus) bool {
	switch st {
	case model.TaskCompleted, model.TaskFailed, model.TaskCancelled:
		return true
	default:
		return false
	}
}

func sandboxCloseReasonForStatus(st model.TaskStatus) string {
	if st == model.TaskCancelled {
		return agent.SessionCloseCancel
	}
	return agent.SessionCloseOther
}

// closeSandboxAgentSessionBeforeCleanup 在沙箱任务终态清理前同步关闭 agent 会话
// （AgentManager.CloseWithReason 在 adapter.Close 返回后才触发 onSessionClosed，
// 对 ACP 即已确认子进程退出）。仅沙箱任务执行；Close 失败记录日志后继续清理。
func (tr *TaskRunner) closeSandboxAgentSessionBeforeCleanup(task *model.Task, reason string) {
	if tr == nil || task == nil || !task.IsSandbox() || tr.agentMgr == nil {
		return
	}
	tr.beginSandboxPreCleanupClose(task.ID)
	defer tr.endSandboxPreCleanupClose(task.ID)
	if reason == agent.SessionCloseCancel {
		if err := tr.agentMgr.Cancel(context.Background(), task.ID); err != nil && tr.logger != nil {
			tr.logger.Warn("sandbox task: cancel agent turn before cleanup failed",
				zap.String("task", task.ID), zap.Error(err))
		}
	}
	if err := tr.agentMgr.CloseWithReason(task.ID, reason); err != nil && tr.logger != nil {
		tr.logger.Warn("sandbox task: close agent session before cleanup failed",
			zap.String("task", task.ID), zap.String("reason", reason), zap.Error(err))
	}
}

func (tr *TaskRunner) beginSandboxPreCleanupClose(taskID string) {
	tr.sandboxCloseMu.Lock()
	if tr.sandboxPreCleanupClose == nil {
		tr.sandboxPreCleanupClose = make(map[string]int)
	}
	tr.sandboxPreCleanupClose[taskID]++
	tr.sandboxCloseMu.Unlock()
}

func (tr *TaskRunner) endSandboxPreCleanupClose(taskID string) {
	tr.sandboxCloseMu.Lock()
	if n := tr.sandboxPreCleanupClose[taskID]; n > 1 {
		tr.sandboxPreCleanupClose[taskID] = n - 1
	} else {
		delete(tr.sandboxPreCleanupClose, taskID)
	}
	tr.sandboxCloseMu.Unlock()
}

func (tr *TaskRunner) inSandboxPreCleanupClose(taskID string) bool {
	tr.sandboxCloseMu.Lock()
	defer tr.sandboxCloseMu.Unlock()
	return tr.sandboxPreCleanupClose[taskID] > 0
}

// sandboxLiveProcExitWait 沙箱 print 路径取消后等待进程退出的上限；超时记录日志后继续清理。
const sandboxLiveProcExitWait = 5 * time.Second

// waitSandboxLiveProcExit 等待被取消的 print 子进程退出，保证回收发生在进程退出之后。
func (tr *TaskRunner) waitSandboxLiveProcExit(taskID string, lp *liveProc) {
	if tr == nil || lp == nil || lp.done == nil {
		return
	}
	select {
	case <-lp.done:
	case <-time.After(sandboxLiveProcExitWait):
		if tr.logger != nil {
			tr.logger.Warn("sandbox task: wait agent process exit timed out before cleanup",
				zap.String("task", taskID))
		}
	}
}

// finalizeSandboxTaskResources 沙箱任务终态资源回收的唯一顺序入口：
// 先同步关闭 agent 会话/确认进程退出，再释放 fs-helper 与执行租约/ACL/reap/retire 清理。
// 非沙箱任务保持既有 releaseSandboxFS 行为，不强制关闭会话。
func (tr *TaskRunner) finalizeSandboxTaskResources(task *model.Task, reason string) {
	if tr == nil || task == nil {
		return
	}
	if task.IsSandbox() {
		tr.closeSandboxAgentSessionBeforeCleanup(task, reason)
	}
	tr.releaseSandboxFS(task.ID)
	tr.runSandboxTaskCleanup(task)
}

// runSandboxTaskCleanup 执行回收钩子；同一 (taskID, attempt) 只执行一次有效清理（并发安全），
// 失败必须可见（日志 + 任务事件，不静默吞）。
func (tr *TaskRunner) runSandboxTaskCleanup(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	if tr.sandboxCleanup == nil {
		return
	}
	key := sandboxCleanupKey(task)
	tr.sandboxCleanupMu.Lock()
	defer tr.sandboxCleanupMu.Unlock()
	if tr.sandboxCleaned == nil {
		tr.sandboxCleaned = make(map[string]struct{})
	}
	if _, done := tr.sandboxCleaned[key]; done {
		return
	}
	tr.sandboxCleaned[key] = struct{}{}
	if err := tr.sandboxCleanup(task); err != nil {
		msg := sandbox.SanitizeAuditTextForLog(err.Error(), 400)
		if tr.logger != nil {
			tr.logger.Error("sandbox task cleanup failed",
				zap.String("task", task.ID), zap.String("error", msg))
		}
		tr.appendEvent(task.ID, model.TaskEvent{
			Type: model.EventStatus,
			Text: "沙箱回收失败：" + msg,
		})
	}
}
