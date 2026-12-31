package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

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
// reaper tick 重试（带退避与次数上限，避免对必然失败的残留无限刷重试）；不削弱宿主
// git 写门禁。
//
// 2026-12-31：扫描改为后台执行（StartReconcileTerminalSandboxTasksOnStartup），不再在
// AttachTaskRunner 同步阻塞监听就绪——旧实例遗留的 20+ 个非空残留目录曾把启动拖到 ~60s，
// 撞上 self-restart handoff 超时而回滚。同时新增「孤儿残留目录」受控清理：git 侧已注销
// （目录内无 .git 入口）但磁盘仍非空的终态任务 worktree，按严格路径边界递归删除，避免
// 这类目录永久卡在重试集合里。

const (
	// startupReclaimMaxRetryAttempts 同一任务在启动对账失败后最多再重试几次（不含启动那次）。
	startupReclaimMaxRetryAttempts = 3
	// startupReclaimBaseBackoff 第 1 次重试失败后的退避；第 n 次失败后翻倍（5m / 10m）。
	startupReclaimBaseBackoff = 5 * time.Minute
)

// startupReclaimPendingEntry 启动对账失败待重试的任务与重试状态。
type startupReclaimPendingEntry struct {
	task     model.Task
	attempts int       // 已失败的重试次数（不含启动对账那一次）
	nextAt   time.Time // 下次允许重试的时间；零值 = 下一个 tick 立即重试
}

// StartReconcileTerminalSandboxTasksOnStartup 在后台执行启动对账，返回立即返回，不阻塞
// 服务监听就绪。幂等：重复调用只启动一次。调用方可用 sandboxStartupReconcileWG 等待完成。
func (tr *TaskRunner) StartReconcileTerminalSandboxTasksOnStartup() {
	if tr == nil {
		return
	}
	tr.sandboxStartupReconcileMu.Lock()
	if tr.sandboxStartupReconcileStarted {
		tr.sandboxStartupReconcileMu.Unlock()
		return
	}
	tr.sandboxStartupReconcileStarted = true
	tr.sandboxStartupReconcileMu.Unlock()
	tr.sandboxStartupReconcileWG.Add(1)
	go func() {
		defer tr.sandboxStartupReconcileWG.Done()
		tr.ReconcileTerminalSandboxTasksOnStartup()
	}()
}

// ReconcileTerminalSandboxTasksOnStartup 回收旧实例遗留的终态沙箱任务资源。
// 返回本次成功清理 worktree 的任务数。幂等，可重复调用。
func (tr *TaskRunner) ReconcileTerminalSandboxTasksOnStartup() int {
	if tr == nil || tr.store == nil {
		return 0
	}
	tr.sandboxStartupReconcileMu.Lock()
	defer tr.sandboxStartupReconcileMu.Unlock()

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
	err := tr.wm.Cleanup(context.Background(), project, task.ID, task.WorktreePath)
	if err == nil {
		return nil
	}
	// git 侧已注销（目录内无 .git 入口）但磁盘仍非空的孤儿 worktree 目录：按受控边界
	// 递归删除并视为清理成功；仍受 git 跟踪/无 .git 入口之外的保留 fail-closed 语义。
	if handled, rmErr := tr.removeOrphanSandboxWorktreeDir(task); handled {
		if rmErr != nil {
			return errors.Join(err, rmErr)
		}
		if tr.logger != nil {
			tr.logger.Info("sandbox startup reconcile: removed orphan non-empty worktree dir",
				zap.String("task", task.ID), zap.String("path", task.WorktreePath))
		}
		return nil
	}
	return err
}

// removeOrphanSandboxWorktreeDir 尝试删除「git 已注销、目录仍非空」的终态沙箱任务
// worktree 残留目录。返回 handled=false 表示不归本路径处理（调用方保持原错误）。
//
// 安全边界（全部满足才删）：
//   - 路径严格位于项目受管 worktree 根（<repo>.worktrees 或仓内 .worktrees）之下；
//   - 相对路径恰为 <taskID>（防 WorktreePath 字段被污染后误删任意目录）；
//   - 目录内没有 .git 入口（仍是注册 worktree 时由 git 清理，绝不递归删除）；
//   - 递归删除不跟随符号链接 / Windows junction（只删链接本身）。
func (tr *TaskRunner) removeOrphanSandboxWorktreeDir(task *model.Task) (bool, error) {
	if tr == nil || task == nil {
		return false, nil
	}
	wt := strings.TrimSpace(task.WorktreePath)
	pp := strings.TrimSpace(task.ProjectPath)
	if wt == "" || pp == "" {
		return false, nil
	}
	cleanWT := filepath.Clean(wt)
	cleanPP := filepath.Clean(pp)
	if strings.EqualFold(cleanWT, cleanPP) {
		return false, nil
	}
	if !isManagedOrphanWorktreePath(cleanPP, cleanWT, task.ID) {
		return false, nil
	}
	fi, err := os.Lstat(cleanWT)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || isReparsePointPath(cleanWT) {
		return false, nil
	}
	// 仍是 git 注册 worktree（存在 .git 文件/目录）⇒ 不归孤儿路径处理，保持 fail-closed
	// （例如同仓活跃会话的 git 写门禁拒绝清理）。
	if _, gerr := os.Lstat(filepath.Join(cleanWT, ".git")); gerr == nil {
		return false, nil
	} else if !os.IsNotExist(gerr) {
		return false, nil
	}
	if err := removeDirTreeNoFollow(cleanWT); err != nil {
		return true, err
	}
	return true, nil
}

// isManagedOrphanWorktreePath 校验 path 恰为 repo 的受管 worktree 根下的 taskID 目录。
func isManagedOrphanWorktreePath(repo, wt, taskID string) bool {
	id := strings.TrimSpace(taskID)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return false
	}
	if !strings.EqualFold(filepath.Base(wt), id) {
		return false
	}
	for _, root := range ProjectWorktreeRoots(repo) {
		rel, err := filepath.Rel(filepath.Clean(root), wt)
		if err != nil {
			continue
		}
		if rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if strings.EqualFold(rel, id) {
			return true
		}
	}
	return false
}

// removeDirTreeNoFollow 递归删除目录；不跟随符号链接 / junction（只删除链接本身），
// 对只读文件先清只读位再重试。仅用于已通过边界校验的受管 worktree 残留目录。
func removeDirTreeNoFollow(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(path, e.Name())
		if e.Type()&os.ModeSymlink != 0 || isReparsePointPath(p) {
			if err := os.Remove(p); err != nil {
				return err
			}
			continue
		}
		if e.IsDir() {
			if err := removeDirTreeNoFollow(p); err != nil {
				return err
			}
			continue
		}
		if err := os.Remove(p); err != nil {
			_ = os.Chmod(p, 0o644)
			if err2 := os.Remove(p); err2 != nil {
				return err
			}
		}
	}
	if err := os.Remove(path); err != nil {
		_ = os.Chmod(path, 0o755)
		if err2 := os.Remove(path); err2 != nil {
			return err
		}
	}
	return nil
}

func (tr *TaskRunner) noteStartupReclaimPending(task model.Task) {
	tr.sandboxStartupReclaimMu.Lock()
	if tr.sandboxStartupReclaimPending == nil {
		tr.sandboxStartupReclaimPending = make(map[string]startupReclaimPendingEntry)
	}
	tr.sandboxStartupReclaimPending[task.ID] = startupReclaimPendingEntry{task: task}
	tr.sandboxStartupReclaimMu.Unlock()
}

func (tr *TaskRunner) clearStartupReclaimPending(taskID string) {
	tr.sandboxStartupReclaimMu.Lock()
	delete(tr.sandboxStartupReclaimPending, taskID)
	tr.sandboxStartupReclaimMu.Unlock()
}

// noteStartupReclaimRetryFailure 记录一次重试失败：未达上限则按指数退避安排下次，达上限
// 则放弃（移出待重试集合）并返回 true。
func (tr *TaskRunner) noteStartupReclaimRetryFailure(task model.Task, now time.Time) (gaveUp bool) {
	tr.sandboxStartupReclaimMu.Lock()
	defer tr.sandboxStartupReclaimMu.Unlock()
	if tr.sandboxStartupReclaimPending == nil {
		return false
	}
	entry, ok := tr.sandboxStartupReclaimPending[task.ID]
	if !ok {
		return false
	}
	entry.task = task
	entry.attempts++
	if entry.attempts >= startupReclaimMaxRetryAttempts {
		delete(tr.sandboxStartupReclaimPending, task.ID)
		return true
	}
	backoff := startupReclaimBaseBackoff << (entry.attempts - 1)
	entry.nextAt = now.Add(backoff)
	tr.sandboxStartupReclaimPending[task.ID] = entry
	return false
}

// retryStartupSandboxReclaim 重试启动对账时未能清理的终态任务 worktree（幂等）。
func (tr *TaskRunner) retryStartupSandboxReclaim() {
	tr.retryStartupSandboxReclaimAt(time.Now())
}

func (tr *TaskRunner) retryStartupSandboxReclaimAt(now time.Time) {
	if tr == nil {
		return
	}
	// 用 TryLock：后台启动对账可能仍在跑（同一把锁），reaper tick 直接跳过本轮即可，
	// 绝不阻塞 reaper 循环（也避免 Close 等 reaper 退出时被慢对账拖住）。
	if !tr.sandboxStartupReconcileMu.TryLock() {
		return
	}
	defer tr.sandboxStartupReconcileMu.Unlock()

	tr.sandboxStartupReclaimMu.Lock()
	if len(tr.sandboxStartupReclaimPending) == 0 {
		tr.sandboxStartupReclaimMu.Unlock()
		return
	}
	pending := make([]model.Task, 0, len(tr.sandboxStartupReclaimPending))
	for _, entry := range tr.sandboxStartupReclaimPending {
		if !entry.nextAt.IsZero() && now.Before(entry.nextAt) {
			continue
		}
		pending = append(pending, entry.task)
	}
	tr.sandboxStartupReclaimMu.Unlock()
	if len(pending) == 0 {
		return
	}

	failed, gaveUp := 0, 0
	var lastErr error
	var lastTaskID, lastPath string
	for i := range pending {
		t := pending[i]
		if !tr.hasTerminalSandboxWorktree(&t) {
			tr.clearStartupReclaimPending(t.ID)
			continue
		}
		if err := tr.cleanupTerminalSandboxWorktree(&t); err != nil {
			failed++
			lastErr = err
			lastTaskID, lastPath = t.ID, t.WorktreePath
			if tr.noteStartupReclaimRetryFailure(t, now) {
				gaveUp++
				if tr.logger != nil {
					tr.logger.Warn("sandbox startup reconcile: giving up terminal worktree cleanup after retries",
						zap.String("task", t.ID), zap.String("path", t.WorktreePath),
						zap.Int("max_retries", startupReclaimMaxRetryAttempts), zap.Error(err))
				}
			}
			continue
		}
		tr.clearStartupReclaimPending(t.ID)
	}
	if failed > 0 && tr.logger != nil {
		// 每轮重试只打一条汇总，避免逐个残留目录刷 WARN（历史上单日 3900+ 条）。
		tr.logger.Warn("sandbox startup reconcile retry: terminal task worktree cleanup still failing",
			zap.Int("failed", failed), zap.Int("gave_up", gaveUp),
			zap.String("sample_task", lastTaskID), zap.String("sample_path", lastPath),
			zap.Error(lastErr))
	}
}
