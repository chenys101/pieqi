package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func sameLayoutPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

func sandboxRequiresWorktree(task *model.Task) bool {
	if task == nil || !task.IsSandbox() {
		return false
	}
	if task.RequirementID != "" && !IsMetaRequirementTask(task) {
		return true
	}
	return task.Worktree
}

// sandboxTaskLayout resolves and validates the sandbox layout for a task.
// At pre-worktree phase (allowMissingWorktree=true) a requirement/worktree
// task with empty WorktreePath is allowed through; once worktree creation
// finished (allowMissingWorktree=false) it must be a distinct worktree with a
// valid gitdir pointer.
func sandboxTaskLayout(task *model.Task, allowMissingWorktree bool) (sandbox.LayoutKind, error) {
	if task == nil || !task.IsSandbox() {
		return sandbox.LayoutProjectRoot, nil
	}
	wt := strings.TrimSpace(task.WorktreePath)
	pp := strings.TrimSpace(task.ProjectPath)
	// A sandbox task whose WorktreePath is a distinct git-backed directory is in
	// worktree layout even if the Worktree flag was not set (e.g. legacy or derived
	// tasks). Non-git temp dirs (tests/plain dirs) keep project root layout and have
	// no git overlay; project root overlay always anchors at ProjectPath.
	distinctWT := wt != "" && pp != "" && !sameLayoutPath(wt, pp)
	gitBacked := false
	if distinctWT {
		if _, err := os.Stat(filepath.Join(pp, ".git")); err == nil {
			gitBacked = true
		}
		if _, err := os.Stat(filepath.Join(wt, ".git")); err == nil {
			gitBacked = true
		}
	}
	requiresWorktree := sandboxRequiresWorktree(task) || (distinctWT && gitBacked)
	if requiresWorktree {
		if wt == "" {
			if allowMissingWorktree {
				return sandbox.LayoutWorktree, nil
			}
			return "", &sandbox.LayoutError{Code: sandbox.LayoutCodeWorktreeRequired,
				Detail: fmt.Sprintf("task %s requires a worktree but WorktreePath is empty", task.ID)}
		}
		if pp != "" && sameLayoutPath(wt, pp) {
			return "", &sandbox.LayoutError{Code: sandbox.LayoutCodeWorktreeRequired,
				Detail: fmt.Sprintf("task %s requires a worktree but WorktreePath equals project root", task.ID)}
		}
		if !allowMissingWorktree {
			if err := sandbox.ValidateWorktreeGitDirPointer(wt, task.ProjectPath); err != nil {
				return "", err
			}
		}
		return sandbox.LayoutWorktree, nil
	}
	return sandbox.LayoutProjectRoot, nil
}

// SandboxLayoutSnapshot 返回创建 / Attempt+1 时应固化的沙箱布局快照。
// 非沙箱任务返回空串（omitempty 不下发）；沙箱任务复用 sandboxTaskLayout(task, true)
// 的同一份判定（需求任务强制 worktree、.git 探测、预建 worktree 允许空路径），
// 不复制第二份口径。注意 sandboxTaskLayout 对非沙箱任务会返回 project_root，
// 这里按契约刻意留空 —— 布局只对沙箱任务有意义。
func SandboxLayoutSnapshot(task *model.Task) string {
	if task == nil || !task.IsSandbox() {
		return ""
	}
	layout, err := sandboxTaskLayout(task, true)
	if err != nil || layout == "" {
		return ""
	}
	return string(layout)
}
