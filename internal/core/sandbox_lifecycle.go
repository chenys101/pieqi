package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// Task 2.4: sandbox multi-turn lifecycle (reuse TaskRunner + managedSession + SandboxRuntime).
//
// Phases:
//
//	running -> (terminal completed/failed/cancelled) -> idle   (resources retained)
//	running -> cancelling -> settling -> idle                  (cancel only cancels turn)
//	any -> destroyed                                           (explicit/TTL/orphan/env failure)
//
// Terminal status no longer closes the agent session or revokes lease/ACL/fs-helper:
// the sandbox attempt stays idle and is reused by the next Resume (no re-spawn, no
// regrant). Real destruction follows the 0.1 order exactly once: close agent session
// / confirm process exit -> release same-repo session lock -> runSandboxTaskCleanup
// (revoke ACL/lease/secret/fs-helper/reap/retire), and is idempotent.

type sandboxLifecyclePhase string

const (
	sandboxPhaseRunning    sandboxLifecyclePhase = "running"
	sandboxPhaseCancelling sandboxLifecyclePhase = "cancelling"
	sandboxPhaseSettling   sandboxLifecyclePhase = "settling"
	sandboxPhaseIdle       sandboxLifecyclePhase = "idle"
	sandboxPhaseDestroyed  sandboxLifecyclePhase = "destroyed"
)

const (
	// DefaultSandboxIdleTTL aligns sandbox idle resource destruction with ACP idle reaper (15m).
	DefaultSandboxIdleTTL = 15 * time.Minute
	// DefaultSandboxCancelSettleTimeout bounds cancel settle waiting (configurable; not 2s hardcoded).
	DefaultSandboxCancelSettleTimeout = 5 * time.Second

	// SandboxDestroyReasonDelete is explicit task deletion / CloseAgentSession(delete).
	SandboxDestroyReasonDelete = "delete"
	// SandboxDestroyReasonIdleTTL is idle TTL expiry (aligned with ACP idle reaper).
	SandboxDestroyReasonIdleTTL = "idle_ttl"
	// SandboxDestroyReasonEnvInvalid is sandbox provider/environment invalidation.
	SandboxDestroyReasonEnvInvalid = "env_invalid"
	// SandboxDestroyReasonOrphan is startup orphan reconciliation.
	SandboxDestroyReasonOrphan = "orphan"
)

type sandboxLifecycleState struct {
	// destroyMu serializes destroy invocations for this task (idempotent).
	destroyMu sync.Mutex
	taskID    string
	attempt   int
	phase     sandboxLifecyclePhase
	last      time.Time
	turnDone  chan struct{}
	snapshot  model.Task
	hasSnap   bool
}

func cloneTaskSnapshot(task *model.Task) model.Task {
	if task == nil {
		return model.Task{}
	}
	cp := *task
	cp.Events = nil
	cp.CurrentDecision = nil
	cp.Modes = append([]model.ModeOption(nil), task.Modes...)
	return cp
}

func (tr *TaskRunner) sandboxIdleTTLEffective() time.Duration {
	if tr == nil {
		return DefaultSandboxIdleTTL
	}
	if tr.sandboxIdleTTL > 0 {
		return tr.sandboxIdleTTL
	}
	return DefaultSandboxIdleTTL
}

func (tr *TaskRunner) sandboxSettleTimeoutEffective() time.Duration {
	if tr == nil {
		return DefaultSandboxCancelSettleTimeout
	}
	if tr.sandboxCancelSettleTimeout > 0 {
		return tr.sandboxCancelSettleTimeout
	}
	return DefaultSandboxCancelSettleTimeout
}

// ConfigureSandboxLifecycle configures idle TTL and cancel settle timeout (<=0 uses defaults).
func (tr *TaskRunner) ConfigureSandboxLifecycle(idleTTL, cancelSettleTimeout time.Duration) {
	if tr == nil {
		return
	}
	if idleTTL < 0 {
		idleTTL = 0
	}
	if cancelSettleTimeout < 0 {
		cancelSettleTimeout = 0
	}
	tr.sandboxIdleTTL = idleTTL
	tr.sandboxCancelSettleTimeout = cancelSettleTimeout
}

// SetSandboxHasResources injects a read-only probe used to decide whether a failed
// start/env check should destroy retained sandbox resources.
func (tr *TaskRunner) SetSandboxHasResources(fn func(*model.Task) bool) {
	if tr == nil {
		return
	}
	tr.sandboxHasResources = fn
}

// SetSandboxAttemptRetired injects a synchronous probe for retired/non-reusable
// sandbox attempt identities (used by ResumeRich fail-closed precheck across restart).
func (tr *TaskRunner) SetSandboxAttemptRetired(fn func(*model.Task) bool) {
	if tr == nil {
		return
	}
	tr.sandboxAttemptRetired = fn
}

// SetSandboxDataRoot configures the sandbox runtime data root used to remove task
// private config roots on destroy (isolated from host default data root in tests/custom wiring).
func (tr *TaskRunner) SetSandboxDataRoot(dir string) {
	if tr == nil {
		return
	}
	tr.sandboxDataRoot = strings.TrimSpace(dir)
}

func (tr *TaskRunner) sandboxTaskHasResources(task *model.Task) bool {
	if tr == nil || task == nil || !task.IsSandbox() || tr.sandboxHasResources == nil {
		return false
	}
	return tr.sandboxHasResources(task)
}

func (tr *TaskRunner) sandboxLifecycleFor(task *model.Task) *sandboxLifecycleState {
	tr.sandboxLifecycleMu.Lock()
	defer tr.sandboxLifecycleMu.Unlock()
	if tr.sandboxLifecycle == nil {
		tr.sandboxLifecycle = make(map[string]*sandboxLifecycleState)
	}
	st := tr.sandboxLifecycle[task.ID]
	if st == nil {
		st = &sandboxLifecycleState{
			taskID:  task.ID,
			attempt: task.EffectiveAttempt(),
			phase:   sandboxPhaseIdle,
			last:    time.Now(),
		}
		tr.sandboxLifecycle[task.ID] = st
	}
	return st
}

// SandboxLifecyclePhase returns the sandbox lifecycle phase for taskID ("" if never tracked).
func (tr *TaskRunner) SandboxLifecyclePhase(taskID string) string {
	if tr == nil || strings.TrimSpace(taskID) == "" {
		return ""
	}
	tr.sandboxLifecycleMu.Lock()
	defer tr.sandboxLifecycleMu.Unlock()
	if st := tr.sandboxLifecycle[taskID]; st != nil {
		return string(st.phase)
	}
	return ""
}

// beginSandboxTurn marks the start of a sandbox turn (idempotent when called twice in
// the same turn, e.g. run -> runACP). Returns false when the attempt was destroyed
// (idle TTL/delete/env failure) or is being destroyed concurrently; callers must not run.
func (tr *TaskRunner) beginSandboxTurn(task *model.Task) bool {
	if tr == nil || task == nil || !task.IsSandbox() {
		return true
	}
	st := tr.sandboxLifecycleFor(task)
	st.destroyMu.Lock()
	defer st.destroyMu.Unlock()
	tr.sandboxLifecycleMu.Lock()
	defer tr.sandboxLifecycleMu.Unlock()
	if st.phase == sandboxPhaseDestroyed {
		return false
	}
	now := time.Now()
	if st.phase == sandboxPhaseRunning && st.turnDone != nil {
		st.snapshot = cloneTaskSnapshot(task)
		st.attempt = task.EffectiveAttempt()
		st.last = now
		return true
	}
	st.phase = sandboxPhaseRunning
	st.last = now
	st.attempt = task.EffectiveAttempt()
	st.turnDone = make(chan struct{})
	st.snapshot = cloneTaskSnapshot(task)
	st.hasSnap = true
	return true
}

// endSandboxTurn closes the current turn settle signal (idempotent).
func (tr *TaskRunner) endSandboxTurn(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	tr.sandboxLifecycleMu.Lock()
	defer tr.sandboxLifecycleMu.Unlock()
	st := tr.sandboxLifecycle[task.ID]
	if st == nil {
		return
	}
	if st.turnDone != nil {
		select {
		case <-st.turnDone:
		default:
			close(st.turnDone)
		}
		st.turnDone = nil
	}
	st.last = time.Now()
}

// onSandboxTerminal transitions a sandbox attempt to idle without closing session or
// cleaning resources. Cancel keeps ownership of cancelling -> settling -> idle.
func (tr *TaskRunner) onSandboxTerminal(task *model.Task, target model.TaskStatus) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	st := tr.sandboxLifecycleFor(task)
	tr.sandboxLifecycleMu.Lock()
	st.snapshot = cloneTaskSnapshot(task)
	st.hasSnap = true
	st.attempt = task.EffectiveAttempt()
	st.last = time.Now()
	if st.phase == sandboxPhaseDestroyed {
		// 销毁后（如环境失效触发销毁再 failTask）不得回退成 idle 可复用状态。
		tr.sandboxLifecycleMu.Unlock()
		return
	}
	if target == model.TaskCancelled && st.phase == sandboxPhaseCancelling {
		// 取消路径由 cancelSandboxTask 在 settle/确认退出后自行置 idle 并释放锁。
		tr.sandboxLifecycleMu.Unlock()
		return
	}
	tr.sandboxLifecycleMu.Unlock()
	// 终态即释放同仓单会话锁：idle 保留的会话/租约/私有根供续问复用，但不再阻塞同仓
	// 新任务在 idle_ttl（默认 120h）内启动；续问时 EnsureTaskReady 会重新取锁。
	// 先释放锁再置 idle，保证观察到 idle 的调用方不会看到尚未释放的锁。
	tr.releaseSandboxRepoSessionLock(task.ID)
	tr.sandboxLifecycleMu.Lock()
	st.phase = sandboxPhaseIdle
	st.last = time.Now()
	tr.sandboxLifecycleMu.Unlock()
}

func waitSandboxSettle(ch <-chan struct{}, timeout time.Duration) bool {
	if ch == nil {
		return true
	}
	if timeout <= 0 {
		timeout = DefaultSandboxCancelSettleTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

// cancelSandboxTask implements RUNNING -> CANCELLING -> SETTLING -> IDLE for sandbox
// tasks: it cancels only the current turn/process and retains all sandbox resources
// for the next Resume. It never closes/revokes on the happy path.
func (tr *TaskRunner) cancelSandboxTask(task *model.Task) error {
	if tr == nil || task == nil || !task.IsSandbox() {
		return fmt.Errorf("not a sandbox task")
	}
	st := tr.sandboxLifecycleFor(task)
	tr.sandboxLifecycleMu.Lock()
	prevPhase := st.phase
	st.phase = sandboxPhaseCancelling
	st.snapshot = cloneTaskSnapshot(task)
	st.hasSnap = true
	turnDone := st.turnDone
	tr.sandboxLifecycleMu.Unlock()

	updated := tr.transition(task.ID, model.TaskCancelled, func(t *model.Task) {
		if t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
			now := time.Now()
			t.FinishedAt = &now
		}
	})
	if updated == nil {
		tr.sandboxLifecycleMu.Lock()
		if st.phase != sandboxPhaseDestroyed {
			st.phase = prevPhase
		}
		tr.sandboxLifecycleMu.Unlock()
		return fmt.Errorf("task not cancellable: %s", task.ID)
	}
	tr.abandonPendingApprovals(task.ID)

	timeout := tr.sandboxSettleTimeoutEffective()
	useACP := tr.useACP && tr.agentMgr != nil
	if useACP {
		if err := tr.agentMgr.Cancel(context.Background(), task.ID); err != nil && tr.logger != nil {
			tr.logger.Warn("sandbox task: cancel agent turn failed",
				zap.String("task", task.ID), zap.Error(err))
		}
		tr.sandboxLifecycleMu.Lock()
		st.phase = sandboxPhaseSettling
		tr.sandboxLifecycleMu.Unlock()
		if turnDone != nil && !waitSandboxSettle(turnDone, timeout) {
			if tr.logger != nil {
				tr.logger.Warn("sandbox task: cancel settle timed out; force-closing agent session",
					zap.String("task", task.ID), zap.Duration("timeout", timeout))
			}
			_ = tr.agentMgr.CloseWithReason(task.ID, agent.SessionCloseCancel)
		}
	} else {
		tr.sandboxLifecycleMu.Lock()
		st.phase = sandboxPhaseSettling
		tr.sandboxLifecycleMu.Unlock()
		tr.mu.Lock()
		lp := tr.running[task.ID]
		tr.mu.Unlock()
		if lp != nil {
			lp.cancel()
			if !waitSandboxSettle(lp.done, timeout) && tr.logger != nil {
				tr.logger.Warn("sandbox task: cancel settle timed out waiting for process exit",
					zap.String("task", task.ID), zap.Duration("timeout", timeout))
			}
		}
	}

	tr.sandboxLifecycleMu.Lock()
	destroyed := st.phase == sandboxPhaseDestroyed
	tr.sandboxLifecycleMu.Unlock()
	if !destroyed {
		// settle/确认退出后终态即释放同仓锁（资源仍保留供续问复用；续问会重新取锁）。
		// 先释放锁再置 idle，保证观察到 idle 的调用方不会看到尚未释放的锁。
		tr.releaseSandboxRepoSessionLock(task.ID)
		tr.sandboxLifecycleMu.Lock()
		if st.phase != sandboxPhaseDestroyed {
			st.phase = sandboxPhaseIdle
			st.last = time.Now()
		}
		tr.sandboxLifecycleMu.Unlock()
	}
	return nil
}

// ReapIdleSandboxTasks destroys sandbox resources of idle attempts whose last activity
// exceeded the configured idle TTL (default 15m, aligned with ACP idle reaper).
func (tr *TaskRunner) ReapIdleSandboxTasks(now time.Time) int {
	if tr == nil {
		return 0
	}
	tr.retryStartupSandboxReclaim()
	ttl := tr.sandboxIdleTTLEffective()
	if ttl <= 0 {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	type victim struct {
		taskID string
		task   model.Task
	}
	var victims []victim
	tr.sandboxLifecycleMu.Lock()
	for id, st := range tr.sandboxLifecycle {
		if st == nil || st.phase != sandboxPhaseIdle {
			continue
		}
		if now.Sub(st.last) < ttl {
			continue
		}
		if st.hasSnap {
			victims = append(victims, victim{taskID: id, task: st.snapshot})
		}
	}
	tr.sandboxLifecycleMu.Unlock()
	n := 0
	for _, v := range victims {
		task := v.task
		if cur, ok := tr.store.Get(v.taskID); ok && cur != nil && cur.IsSandbox() {
			task = *cur
		}
		if err := tr.destroySandboxTask(&task, SandboxDestroyReasonIdleTTL); err == nil {
			n++
		}
	}
	return n
}

// DestroySandboxTask destroys a sandbox task's agent session and retained sandbox
// resources in the 0.1 cleanup order (close/confirm exit -> release lock -> cleanup),
// idempotently. Non-sandbox/unknown tasks are no-ops.
func (tr *TaskRunner) DestroySandboxTask(taskID, reason string) error {
	if tr == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	taskID = strings.TrimSpace(taskID)
	var task *model.Task
	if cur, ok := tr.store.Get(taskID); ok && cur != nil && cur.IsSandbox() {
		task = cur
	}
	if task == nil {
		tr.sandboxLifecycleMu.Lock()
		if st := tr.sandboxLifecycle[taskID]; st != nil && st.hasSnap {
			cp := st.snapshot
			task = &cp
		}
		tr.sandboxLifecycleMu.Unlock()
	}
	if task == nil || !task.IsSandbox() {
		return nil
	}
	return tr.destroySandboxTask(task, reason)
}

func sandboxDestroyCloseReason(reason string) string {
	switch reason {
	case SandboxDestroyReasonDelete:
		return agent.SessionCloseDelete
	case SandboxDestroyReasonIdleTTL:
		return agent.SessionCloseReaper
	default:
		return agent.SessionCloseOther
	}
}

func (tr *TaskRunner) destroySandboxTask(task *model.Task, reason string) error {
	if tr == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	st := tr.sandboxLifecycleFor(task)
	st.destroyMu.Lock()
	defer st.destroyMu.Unlock()

	tr.sandboxLifecycleMu.Lock()
	if st.phase == sandboxPhaseDestroyed ||
		(reason == SandboxDestroyReasonIdleTTL && st.phase != sandboxPhaseIdle) {
		tr.sandboxLifecycleMu.Unlock()
		return nil
	}
	st.snapshot = cloneTaskSnapshot(task)
	st.hasSnap = true
	st.attempt = task.EffectiveAttempt()
	tr.sandboxLifecycleMu.Unlock()

	closeReason := sandboxDestroyCloseReason(reason)
	// 0) 关闭在途标题会话（沙箱内第二个 ACP 进程）：先取消并等它退出（含 Close），
	// 再走 Close ACP 会话 → 释放锁 → Cleanup，保持 0.1 清理顺序。
	tr.closeTitleSessionBeforeDestroy(task.ID)
	// 1) Close ACP session / confirm process exit. Guard prevents onAgentSessionClosed
	// from running cleanup before Close returns (preserves 0.1 strict order).
	tr.beginSandboxPreCleanupClose(task.ID)
	if tr.agentMgr != nil {
		// Unconditional CloseWithReason: when another close is in flight (or the
		// session was already removed from the map), the manager contract must block
		// until adapter.Close/process exit is confirmed so cleanup never races it.
		_ = tr.agentMgr.Cancel(context.Background(), task.ID)
		if err := tr.agentMgr.CloseWithReason(task.ID, closeReason); err != nil && tr.logger != nil {
			tr.logger.Warn("sandbox task: close agent session for destroy failed",
				zap.String("task", task.ID), zap.String("reason", reason), zap.Error(err))
		}
	}
	tr.mu.Lock()
	lp := tr.running[task.ID]
	tr.mu.Unlock()
	if lp != nil {
		lp.cancel()
		tr.waitSandboxLiveProcExit(task.ID, lp)
	}
	tr.endSandboxPreCleanupClose(task.ID)

	// 2) Release same-repo single-session lock (after process exit confirmation).
	tr.releaseSandboxRepoSessionLock(task.ID)

	// 3) Revoke fs-helper/lease/ACL/secret + reap + retire (idempotent per task/attempt).
	tr.releaseSandboxFS(task.ID)
	tr.runSandboxTaskCleanup(task)

	// 4) Remove private config root (auth copy) and worktree after resources are gone.
	tr.destroySandboxPrivateRoot(task)
	tr.cleanupSandboxWorktreeOnDestroy(task)

	tr.sandboxLifecycleMu.Lock()
	st.phase = sandboxPhaseDestroyed
	st.last = time.Now()
	tr.sandboxLifecycleMu.Unlock()
	return nil
}

func (tr *TaskRunner) destroySandboxPrivateRoot(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	if root := strings.TrimSpace(tr.sandboxDataRoot); root != "" {
		// Use the assembled runtime data root (not host default) so destroy works even
		// if the task row is already gone and stays isolated from ~/.pieqi in tests.
		if err := sandbox.RemoveTaskPrivateRoot(root, task.ID, task.EffectiveAttempt()); err != nil && tr.logger != nil {
			tr.logger.Warn("sandbox task: remove private config root failed",
				zap.String("task", task.ID), zap.Error(err))
		}
		return
	}
	if _, ok := tr.store.Get(task.ID); ok {
		tr.DestroySandboxTaskPrivateConfig(task.ID)
	}
}

func (tr *TaskRunner) cleanupSandboxWorktreeOnDestroy(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	if !tr.cleanupWorktrees || tr.wm == nil {
		return
	}
	wt := strings.TrimSpace(task.WorktreePath)
	pp := strings.TrimSpace(task.ProjectPath)
	if wt == "" || pp == "" || strings.EqualFold(filepath.Clean(wt), filepath.Clean(pp)) {
		return
	}
	if keepsRequirementWorktree(task) {
		return
	}
	project := &model.Project{ID: task.ProjectID, RepoPath: task.ProjectPath}
	if err := tr.wm.Cleanup(context.Background(), project, task.ID, task.WorktreePath); err != nil && tr.logger != nil {
		tr.logger.Warn("sandbox task: worktree cleanup on destroy failed",
			zap.String("task", task.ID), zap.String("path", task.WorktreePath), zap.Error(err))
	}
}

// handleSandboxStartFailure destroys retained resources when a sandbox start/env gate
// fails (environment/provider invalidation), fail-closed.
func (tr *TaskRunner) handleSandboxStartFailure(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	if tr.SandboxLifecyclePhase(task.ID) == string(sandboxPhaseDestroyed) {
		return
	}
	if !tr.sandboxTaskHasResources(task) {
		return
	}
	_ = tr.DestroySandboxTask(task.ID, SandboxDestroyReasonEnvInvalid)
}

func (tr *TaskRunner) destroyOnStartError(task *model.Task) {
	tr.handleSandboxStartFailure(task)
}

func (tr *TaskRunner) isSandboxLifecycleTask(taskID string) bool {
	if tr == nil {
		return false
	}
	tr.sandboxLifecycleMu.Lock()
	defer tr.sandboxLifecycleMu.Unlock()
	return tr.sandboxLifecycle[taskID] != nil
}

var errSandboxDestroyed = errors.New("sandbox resources destroyed")
