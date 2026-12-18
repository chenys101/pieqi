package core

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"pieqi/internal/exechide"
)

// 宿主侧 git 最小硬化（M0-9）。
//
// 所有宿主 git 调用统一经 hostGitCommand：
//   - 全程 -c core.fsmonitor=false -c core.hooksPath=<真实存在空目录>（空目录在宿主数据目录下，
//     仓库外、不落在任何沙箱租约内）；
//   - -c maintenance.auto=false -c gc.auto=0（关闭仓库自动维护/自动 gc；若将来由宿主执行
//     git init，同样必须把这两项写入仓库配置，本包装已在每条命令生效）；
//   - merge/checkout 额外使用临时空 global/system git config（GIT_CONFIG_GLOBAL/
//     GIT_CONFIG_SYSTEM=空文件，GIT_CONFIG_NOSYSTEM=1）+ 必要身份项（user.name/email），
//     隔离宿主全局/系统 git 配置，防止 core.hooksPath/core.fsmonitor/filter 等从外部注入。
//
// 根目录解析：main 注入 dataRoot（SetHostGitDataRoot）；未注入时优先 PIEQI_HOME，
// 否则退回 OS 临时目录下的 pieqi-host-git —— 测试/单测不会写真实 ~/.pieqi。

var (
	hostGitRootMu       sync.RWMutex
	hostGitRootOverride string
)

// SetHostGitDataRoot 注入宿主数据根（main.go 在解析 dataRoot 后调用）。
func SetHostGitDataRoot(root string) {
	hostGitRootMu.Lock()
	hostGitRootOverride = strings.TrimSpace(root)
	hostGitRootMu.Unlock()
}

func hostGitDataRoot() string {
	hostGitRootMu.RLock()
	root := hostGitRootOverride
	hostGitRootMu.RUnlock()
	if root != "" {
		return root
	}
	if h := strings.TrimSpace(os.Getenv("PIEQI_HOME")); h != "" {
		return h
	}
	return filepath.Join(os.TempDir(), "pieqi-host-git")
}

// HostGitHooksDir 返回宿主 git 强制使用的空 hooks 目录（创建并确保存在）。
func HostGitHooksDir() (string, error) {
	dir := filepath.Join(hostGitDataRoot(), "git-hooks-empty")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("host git hooks guard dir: %w", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("host git hooks guard stat: %w", err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("host git hooks guard path is not a directory: %s", dir)
	}
	return dir, nil
}

func hostGitGuardArgs(hooksDir string) []string {
	return []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + hooksDir,
		"-c", "maintenance.auto=false",
		"-c", "gc.auto=0",
	}
}

// hostGitCommand 构造带硬化参数（及 merge/checkout 隔离配置）的 git 命令。
// 调用方必须执行返回的 cleanup（隔离配置临时目录清理）。
func hostGitCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, func(), error) {
	if gitArgsMutateRepo(args) {
		if err := ensureNoActiveSandboxSessionForHostGit(ctx, dir); err != nil {
			return nil, nil, err
		}
	}
	hooksDir, err := HostGitHooksDir()
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {}
	gitArgs := append([]string{}, hostGitGuardArgs(hooksDir)...)
	isolated := len(args) > 0 && (args[0] == "merge" || args[0] == "checkout")
	var env []string
	if isolated {
		base := hostGitDataRoot()
		if err := os.MkdirAll(base, 0o700); err != nil {
			return nil, nil, fmt.Errorf("host git isolated config base: %w", err)
		}
		isoDir, err := os.MkdirTemp(base, "git-iso-*")
		if err != nil {
			return nil, nil, fmt.Errorf("host git isolated config dir: %w", err)
		}
		cleanup = func() { _ = os.RemoveAll(isoDir) }
		global := filepath.Join(isoDir, "global.gitconfig")
		system := filepath.Join(isoDir, "system.gitconfig")
		if err := os.WriteFile(global, nil, 0o600); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("host git empty global config: %w", err)
		}
		if err := os.WriteFile(system, nil, 0o600); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("host git empty system config: %w", err)
		}
		// 必要身份项（临时空 global/system 下 merge 无身份时会失败；命令行 -c 兜底且不落盘）。
		gitArgs = append(gitArgs,
			"-c", "user.name=pieqi",
			"-c", "user.email=pieqi@localhost",
		)
		env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+global,
			"GIT_CONFIG_SYSTEM="+system,
			"GIT_CONFIG_NOSYSTEM=1",
		)
	}
	gitArgs = append(gitArgs, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Dir = dir
	if isolated {
		cmd.Env = env
	}
	exechide.Command(cmd)
	return cmd, cleanup, nil
}

// validLocalBranchName 校验短分支名（拒绝选项注入/refspec 元字符/路径穿越）。
func validLocalBranchName(branch string) bool {
	b := strings.TrimSpace(branch)
	if b == "" || strings.HasPrefix(b, "-") || strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") {
		return false
	}
	if strings.Contains(b, "..") || strings.Contains(b, "//") || strings.Contains(b, "@{") ||
		strings.HasSuffix(b, ".lock") || strings.Contains(b, ".lock/") {
		return false
	}
	if strings.ContainsAny(b, " \t\r\n~^:?*[\\") {
		return false
	}
	return true
}

// validateMergeBranchRef 校验任务合入源 refspec：仅允许本地 refs/heads/task/<taskID>。
// 需求集成分支（feature/*、req/*）不能作为任务合入源；拒绝完整 refs/... 输入。
func validateMergeBranchRef(branch string) (string, error) {
	b := strings.TrimSpace(branch)
	if !validLocalBranchName(b) {
		return "", fmt.Errorf("invalid merge branch refspec %q", branch)
	}
	if !strings.HasPrefix(b, "task/") {
		return "", fmt.Errorf("merge refspec prefix not allowed: %q (only refs/heads/task/<taskID>; integration branch cannot be task source)", branch)
	}
	id := strings.TrimPrefix(b, "task/")
	if id == "" || id == "." || id == ".." || strings.HasPrefix(id, "-") || strings.Contains(id, "/") {
		return "", fmt.Errorf("task merge refspec must be refs/heads/task/<taskID>, got %q", branch)
	}
	return "refs/heads/" + b, nil
}

// validateIntegrationBranchRef 校验需求集成分支（合入基线的 source）：
// 只接受已持久化 Requirement.IntegrationBranch 的 feature/ 或 req/ 短本地分支名；
// 拒绝选项注入、refs/... 完整形式、..、@{、~^:?*[\ 等（validLocalBranchName 统一拦截）。
func validateIntegrationBranchRef(branch string) (string, error) {
	b := strings.TrimSpace(branch)
	if !validLocalBranchName(b) {
		return "", fmt.Errorf("invalid integration branch refspec %q", branch)
	}
	if strings.HasPrefix(b, "refs/") {
		return "", fmt.Errorf("integration branch must be short local branch name, got %q", branch)
	}
	if !strings.HasPrefix(b, "feature/") && !strings.HasPrefix(b, "req/") {
		return "", fmt.Errorf("integration branch refspec prefix not allowed: %q (only persisted feature/ or req/ integration branch)", branch)
	}
	suffix := strings.TrimPrefix(strings.TrimPrefix(b, "feature/"), "req/")
	if suffix == "" {
		return "", fmt.Errorf("integration branch refspec missing name: %q", branch)
	}
	return "refs/heads/" + b, nil
}

// localBranchRefExists 只认真实存在的本地 refs/heads/<branch>（不接受任意 rev 表达式）。
func localBranchRefExists(ctx context.Context, repo, branch string) bool {
	if !validLocalBranchName(branch) {
		return false
	}
	_, err := runGit(ctx, repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// taskWorktreeRef 校验 taskID 并返回任务分支短名与完整 refspec（refs/heads/task/<id>）。
func taskWorktreeRef(taskID string) (branch, fullRef string, err error) {
	id := strings.TrimSpace(taskID)
	if id == "" || id == "." || id == ".." || strings.HasPrefix(id, "-") || strings.ContainsAny(id, "/\\:") || strings.Contains(id, "..") {
		return "", "", fmt.Errorf("invalid task id for task worktree branch: %q", taskID)
	}
	branch = TaskWorktreeBranch(id)
	if !validLocalBranchName(branch) {
		return "", "", fmt.Errorf("invalid task worktree branch: %q", branch)
	}
	return branch, "refs/heads/" + branch, nil
}
