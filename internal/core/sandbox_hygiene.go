package core

import (
	"context"
	"strings"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M2-6a：沙箱任务进入前补 Git 卫生检查调用点（非沙箱任务 no-op，不改变现有行为）。
// 宿主 git 隔离配置沿用 M0-9 host_git.go（-c core.fsmonitor=false / 空 hooksPath /
// merge·checkout 临时空 GIT_CONFIG_GLOBAL+SYSTEM+身份项），不另造第二套封装。
func checkSandboxGitHygiene(ctx context.Context, task *model.Task) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	dir := strings.TrimSpace(task.WorktreePath)
	if dir == "" {
		dir = strings.TrimSpace(task.ProjectPath)
	}
	if dir == "" {
		return &sandbox.GitHygieneError{
			RepoPath: "",
			Issues: []sandbox.GitHygieneIssue{{
				Code: "git_hygiene_invalid_repo", Scope: "local",
				Reason:  "sandbox task has no worktree/project path for git hygiene check",
				FixHint: "ensure the sandbox task has a worktree path before starting",
			}},
		}
	}
	return sandbox.RequireGitHygiene(ctx, dir)
}

// checkSandboxGitHygienePreWorktree 在宿主创建 worktree 之前对项目仓库做卫生检查：
// 新建 worktree 时 WorktreePath 尚不存在/为空，需先拒掉 repo 本地 filter.* 等，避免
// host git worktree add 在卫生检查拒绝前触发 filter。已有 worktree 时跳过（由进入前
// 检查覆盖工作树属性）。
func checkSandboxGitHygienePreWorktree(ctx context.Context, task *model.Task) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if wt := strings.TrimSpace(task.WorktreePath); wt != "" && worktreeDirPresent(wt) {
		return nil
	}
	dir := strings.TrimSpace(task.ProjectPath)
	if dir == "" {
		return nil
	}
	return sandbox.RequireGitHygiene(ctx, dir)
}
