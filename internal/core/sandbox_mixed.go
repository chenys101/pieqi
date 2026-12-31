package core

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"pieqi/internal/model"
)

// M3-6：混合模式互斥（v5 冻结：仓库进入沙箱模式期间禁止非沙箱任务）。
//
// 规则：同一仓库（按 ProjectPath 归一，缺省回退 WorktreePath）内，任一
// pending/running/waiting_input 的沙箱任务与同状态集合的非沙箱任务不得共存。
//   - 启动时对称拒绝：沙箱任务在非沙箱任务活跃时不能进仓，反之亦然；
//   - planned/completed/failed/cancelled 不参与冲突判定（planned 尚未进入仓库执行）；
//   - 不同仓库 / 同模式任务不受影响（非沙箱默认行为不变）；
//   - 拒绝为显式结构化错误（code=sandbox_mixed_mode_conflict），不静默降级/改模式。
//
// 注：W2 的 best_effort 检测/串行调度不依赖本互斥作为证明（v5 冻结口径）。

const SandboxMixedModeCode = "sandbox_mixed_mode_conflict"

// SandboxMixedModeError 混合模式冲突的结构化错误。
type SandboxMixedModeError struct {
	Code           string            `json:"code"`
	RepoPath       string            `json:"repo_path"`
	TaskID         string            `json:"task_id"`
	TaskMode       model.SandboxMode `json:"task_mode"`
	ConflictTaskID string            `json:"conflict_task_id"`
	ConflictMode   model.SandboxMode `json:"conflict_mode"`
	ConflictStatus model.TaskStatus  `json:"conflict_status"`
	Detail         string            `json:"detail,omitempty"`
}

func (e *SandboxMixedModeError) Error() string {
	if e == nil {
		return ""
	}
	msg := fmt.Sprintf("sandbox mixed mode conflict [%s]: repo %s already has active %s task %s (status=%s); %s task %s cannot run in the same repo until it reaches a terminal state",
		e.Code, e.RepoPath, e.ConflictMode, e.ConflictTaskID, e.ConflictStatus, e.TaskMode, e.TaskID)
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

// ReasonCode 返回稳定错误码。
func (e *SandboxMixedModeError) ReasonCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

// mixedModeRepoKey 归一化任务所属仓库路径（abs + clean；Windows 小写，避免大小写绕过）。
func mixedModeRepoKey(task *model.Task) string {
	if task == nil {
		return ""
	}
	p := strings.TrimSpace(task.ProjectPath)
	if p == "" {
		p = strings.TrimSpace(task.WorktreePath)
	}
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	clean := filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return clean
}

// mixedModeStatusActive 报告任务状态是否属于“仓库内活跃”集合。
// planned 尚未启动、终态不再占用仓库；pending/running/waiting_input（含空状态默认 pending）参与互斥。
func mixedModeStatusActive(status model.TaskStatus) bool {
	switch status {
	case model.TaskPlanned, model.TaskCompleted, model.TaskFailed, model.TaskCancelled:
		return false
	default:
		return true
	}
}

// checkSandboxMixedMode 在给定任务列表快照中检查该任务是否与同仓另一模式活跃任务冲突。
// 纯函数，便于单测表驱动覆盖；TaskRunner 侧由 sandboxMixedModeGate 调用。
func checkSandboxMixedMode(tasks []*model.Task, task *model.Task) error {
	if task == nil {
		return nil
	}
	repo := mixedModeRepoKey(task)
	if repo == "" {
		return nil
	}
	taskSandbox := task.IsSandbox()
	for _, other := range tasks {
		if other == nil || other.ID == task.ID {
			continue
		}
		if !mixedModeStatusActive(other.Status) {
			continue
		}
		if mixedModeRepoKey(other) != repo {
			continue
		}
		if other.IsSandbox() == taskSandbox {
			continue
		}
		return &SandboxMixedModeError{
			Code:           SandboxMixedModeCode,
			RepoPath:       repo,
			TaskID:         task.ID,
			TaskMode:       task.EffectiveSandboxMode(),
			ConflictTaskID: other.ID,
			ConflictMode:   other.EffectiveSandboxMode(),
			ConflictStatus: other.Status,
			Detail:         "v5 mixed mode invariant: repo cannot run sandbox and non-sandbox tasks while either is active",
		}
	}
	return nil
}

// sandboxMixedModeGate 以 store 当前任务快照校验混合模式互斥（nil-safe）。
func (tr *TaskRunner) sandboxMixedModeGate(task *model.Task) error {
	if tr == nil || tr.concurrentRepoAllowed() || tr.store == nil || task == nil {
		return nil
	}
	return checkSandboxMixedMode(tr.store.List(), task)
}

// releaseSandboxIdleOnGateReject 混合模式门禁拒绝后恢复沙箱生命周期状态。
//
// 终态任务续问时 beginSandboxTurn 已把 idle 改成 running，但随后 failTask 因
// 「终态→终态」被 transition 拦截，不会走 onSandboxTerminal；若不还原成 idle，
// 空闲回收器会永远跳过该任务的保留资源。这里只还原状态，不销毁资源——冲突是
// 临时的调度拒绝，冲突任务结束后仍可续问。
func (tr *TaskRunner) releaseSandboxIdleOnGateReject(task *model.Task) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	switch task.Status {
	case model.TaskCompleted, model.TaskFailed, model.TaskCancelled:
		tr.onSandboxTerminal(task, task.Status)
	}
}

// SandboxRepoSessionBusyError 同仓已有活跃沙箱会话时的结构化错误（调度门禁用）。
type SandboxRepoSessionBusyError struct {
	RepoPath     string
	TaskID       string
	ActiveTaskID string
	ActiveStatus model.TaskStatus
}

func (e *SandboxRepoSessionBusyError) Error() string {
	if e == nil {
		return "sandbox repo session busy"
	}
	return fmt.Sprintf("sandbox repo session busy: repo %s already has active sandbox task %s (status=%s); task %s must wait",
		e.RepoPath, e.ActiveTaskID, e.ActiveStatus, e.TaskID)
}

// sandboxRepoSessionBusyGate 检查同仓是否已有活跃沙箱会话（调度门禁，nil-safe）。
//
// 沙箱仓库会话锁（sandbox_prod_wiring.acquireRepoSessionLock）按仓库排他：同一仓库同一
// 时刻只允许一个沙箱会话，后到者等锁 30s 后 fail-closed（sandbox_repo_session_busy）。
// 调度器在启动前把这类候选跳过（保持 planned，等活跃沙箱任务到终态释放锁后由补拉
// 唤醒），而不是让它启动后再失败。非沙箱候选直接放行；planned/终态不计入占用
// （与 mixedModeStatusActive 同口径）。
func (tr *TaskRunner) sandboxRepoSessionBusyGate(task *model.Task) error {
	if tr == nil || tr.concurrentRepoAllowed() || tr.store == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	repo := mixedModeRepoKey(task)
	if repo == "" {
		return nil
	}
	for _, other := range tr.store.List() {
		if other == nil || other.ID == task.ID {
			continue
		}
		if !other.IsSandbox() || !mixedModeStatusActive(other.Status) {
			continue
		}
		if mixedModeRepoKey(other) != repo {
			continue
		}
		return &SandboxRepoSessionBusyError{
			RepoPath:     repo,
			TaskID:       task.ID,
			ActiveTaskID: other.ID,
			ActiveStatus: other.Status,
		}
	}
	return nil
}
