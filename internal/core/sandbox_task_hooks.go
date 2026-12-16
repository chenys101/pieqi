package core

import (
	"context"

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

// runSandboxTaskCleanup 执行回收钩子；失败必须可见（日志 + 任务事件，不静默吞）。
func (tr *TaskRunner) runSandboxTaskCleanup(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	if tr.sandboxCleanup == nil {
		return
	}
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
