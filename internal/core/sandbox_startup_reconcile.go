package core

import (
	"context"
	"path/filepath"
	"strings"

	"go.uber.org/zap"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// 启动对账（缺陷 2）：上一进程遗留的终态（failed/completed/cancelled）沙箱任务，
// 其资源回收原先只依赖内存态 sandboxLifecycle map/reaper；restart-only 后新进程没有
// 旧任务的内存态，池行对账也只处理池 Lease，导致终态任务的 worktree/分支永久残留。
//
// 新实例启动装配（AttachTaskRunner）时扫描任务库：只回收终态沙箱任务的 worktree/分支
// 与私有根；运行中（running）与等待审批/选择（waiting_input）任务绝不触碰。启动时
// 沙箱 lease 对账已把非活跃 Attempt 标 orphan/retired，故这些终态任务本就不再可 Resume。
// 若清理被拒（如自重启交接期间旧进程仍占同仓会话锁），记入内存待回收集合，由 idle
// reaper tick 重试；不削弱宿主 git 写门禁。

// ReconcileTerminalSandboxTasksOnStartup 回收旧实例遗留的终态沙箱任务资源。
// 返回本次成功清理 worktree 的任务数。幂等，可重复调用。
func (tr *TaskRunner) ReconcileTerminalSandboxTasksOnStartup() int {
	if tr == nil || tr.store == nil {
		return 0
	}
	var tasks []model.Task
	for _, t := range tr.store.List() {
		if t == nil || !t.IsSandbox() || !isTerminalTaskStatus(t.Status) {
			continue
		}
		tasks = append(tasks, *t)
	}
	cleaned := 0
	for i := range tasks {
		t := tasks[i]
		tr.removeTerminalSandboxPrivateRoot(&t)
		if !tr.hasTerminalSandboxWorktree(&t) {
			continue
		}
		if err := tr.cleanupTerminalSandboxWorktree(&t); err != nil {
			if tr.logger != nil {
				tr.logger.Warn("sandbox startup reconcile: terminal task worktree cleanup failed; will retry",
					zap.String("task", t.ID), zap.String("path", t.WorktreePath), zap.Error(err))
			}
			tr.noteStartupReclaimPending(t)
			continue
		}
		cleaned++
	}
	if cleaned > 0 && tr.logger != nil {
		tr.logger.Info("sandbox startup reconcile: terminal task worktrees reclaimed",
			zap.Int("worktrees", cleaned))
	}
	return cleaned
}

func (tr *TaskRunner) hasTerminalSandboxWorktree(task *model.Task) bool {
	if tr == nil || task == nil || !task.IsSandbox() || !isTerminalTaskStatus(task.Status) {
		return false
	}
	if !tr.cleanupWorktrees || tr.wm == nil {
		return false
	}
	wt := strings.TrimSpace(task.WorktreePath)
	pp := strings.TrimSpace(task.ProjectPath)
	if wt == "" || pp == "" || strings.EqualFold(filepath.Clean(wt), filepath.Clean(pp)) {
		return false
	}
	if keepsRequirementWorktree(task) {
		return false
	}
	return true
}

func (tr *TaskRunner) removeTerminalSandboxPrivateRoot(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	root := strings.TrimSpace(tr.sandboxDataRoot)
	if root == "" {
		return
	}
	if err := sandbox.RemoveTaskPrivateRoot(root, task.ID, task.EffectiveAttempt()); err != nil && tr.logger != nil {
		tr.logger.Warn("sandbox startup reconcile: remove terminal task private root failed",
			zap.String("task", task.ID), zap.Error(err))
	}
}

func (tr *TaskRunner) cleanupTerminalSandboxWorktree(task *model.Task) error {
	if tr == nil || task == nil || tr.wm == nil {
		return nil
	}
	project := &model.Project{ID: task.ProjectID, RepoPath: task.ProjectPath}
	return tr.wm.Cleanup(context.Background(), project, task.ID, task.WorktreePath)
}

func (tr *TaskRunner) noteStartupReclaimPending(task model.Task) {
	tr.sandboxStartupReclaimMu.Lock()
	if tr.sandboxStartupReclaimPending == nil {
		tr.sandboxStartupReclaimPending = make(map[string]model.Task)
	}
	tr.sandboxStartupReclaimPending[task.ID] = task
	tr.sandboxStartupReclaimMu.Unlock()
}

func (tr *TaskRunner) clearStartupReclaimPending(taskID string) {
	tr.sandboxStartupReclaimMu.Lock()
	delete(tr.sandboxStartupReclaimPending, taskID)
	tr.sandboxStartupReclaimMu.Unlock()
}

// retryStartupSandboxReclaim 重试启动对账时未能清理的终态任务 worktree（幂等）。
func (tr *TaskRunner) retryStartupSandboxReclaim() {
	if tr == nil {
		return
	}
	tr.sandboxStartupReclaimMu.Lock()
	if len(tr.sandboxStartupReclaimPending) == 0 {
		tr.sandboxStartupReclaimMu.Unlock()
		return
	}
	pending := make([]model.Task, 0, len(tr.sandboxStartupReclaimPending))
	for _, t := range tr.sandboxStartupReclaimPending {
		pending = append(pending, t)
	}
	tr.sandboxStartupReclaimMu.Unlock()
	for i := range pending {
		t := pending[i]
		if !tr.hasTerminalSandboxWorktree(&t) {
			tr.clearStartupReclaimPending(t.ID)
			continue
		}
		if err := tr.cleanupTerminalSandboxWorktree(&t); err != nil {
			if tr.logger != nil {
				tr.logger.Warn("sandbox startup reconcile retry: terminal task worktree cleanup failed",
					zap.String("task", t.ID), zap.String("path", t.WorktreePath), zap.Error(err))
			}
			continue
		}
		tr.clearStartupReclaimPending(t.ID)
	}
}
