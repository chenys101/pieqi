package core

import (
	"context"
	"strings"
	"sync"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M2-6b：core 侧 W2 守卫注册表与 merge 前检查调用 helper。
//
// 声明：enforcement=best_effort / detection=enabled / guarantee=not_provided。
// 注册表仅在同一进程内保存当前任务守卫；独立审计持久化留 M2-12，M2-12b 接入
// sandbox_audit_events。未注册守卫（非沙箱任务/无 W2 上下文）时 merge 路径 no-op，
// 不改变非沙箱行为。

var (
	w2GuardsMu sync.RWMutex
	w2Guards   = map[string]*sandbox.W2Guard{}
)

// StartW2Attempt 在沙箱任务 Attempt 开始时记录 refs/heads/task/** 快照并登记守卫。
// 同一任务同一 Attempt 重复调用返回既有守卫（不重拍快照，避免掩盖期间的变化）。
func StartW2Attempt(ctx context.Context, repoPath string, task *model.Task, sink sandbox.AuditSink) (*sandbox.W2Guard, error) {
	if task == nil || !task.IsSandbox() {
		return nil, nil
	}
	taskID := strings.TrimSpace(task.ID)
	if taskID == "" {
		return nil, &sandbox.W2Error{
			Code: sandbox.W2CodeInvalidTask, Policy: sandbox.DefaultW2Policy(),
			Detail: "task id required for w2 guard",
		}
	}
	attempt := task.EffectiveAttempt()
	w2GuardsMu.RLock()
	existing := w2Guards[taskID]
	w2GuardsMu.RUnlock()
	if existing != nil && existing.Attempt() == attempt {
		return existing, nil
	}
	guard, err := sandbox.NewW2Guard(ctx, sandbox.W2GuardOptions{
		RepoPath:      repoPath,
		TaskID:        taskID,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		Attempt:       attempt,
		Sink:          sink,
	})
	if err != nil {
		return nil, err
	}
	w2GuardsMu.Lock()
	w2Guards[taskID] = guard
	w2GuardsMu.Unlock()
	return guard, nil
}

// EndW2Attempt 注销任务守卫（任务删除/进程收尾用；普通 merge 前仍需保留守卫）。
func EndW2Attempt(taskID string) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return
	}
	w2GuardsMu.Lock()
	delete(w2Guards, taskID)
	w2GuardsMu.Unlock()
}

// W2GuardForTask 返回已登记守卫（无则 nil）。
func W2GuardForTask(taskID string) *sandbox.W2Guard {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil
	}
	w2GuardsMu.RLock()
	defer w2GuardsMu.RUnlock()
	return w2Guards[taskID]
}

// CheckW2Attempt 执行期定期检查入口；未登记守卫 no-op。
func CheckW2Attempt(ctx context.Context, taskID string) error {
	g := W2GuardForTask(taskID)
	if g == nil {
		return nil
	}
	return g.Check(ctx)
}

// CheckW2BeforeMerge merge 前检查入口；未登记守卫 no-op；冻结/违规返回结构化 *W2Error。
func CheckW2BeforeMerge(ctx context.Context, taskID string) error {
	g := W2GuardForTask(taskID)
	if g == nil {
		return nil
	}
	return g.CheckBeforeMerge(ctx)
}

// ResetW2Guards 测试用清空注册表（生产勿调用）。
func ResetW2Guards() {
	w2GuardsMu.Lock()
	w2Guards = map[string]*sandbox.W2Guard{}
	w2GuardsMu.Unlock()
}
