package core

import (
	"fmt"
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
	if sandboxRequiresWorktree(task) {
		wt := strings.TrimSpace(task.WorktreePath)
		if wt == "" {
			if allowMissingWorktree {
				return sandbox.LayoutWorktree, nil
			}
			return "", &sandbox.LayoutError{Code: sandbox.LayoutCodeWorktreeRequired,
				Detail: fmt.Sprintf("task %s requires a worktree but WorktreePath is empty", task.ID)}
		}
		if sameLayoutPath(wt, task.ProjectPath) {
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
