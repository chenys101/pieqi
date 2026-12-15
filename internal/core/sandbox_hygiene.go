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
