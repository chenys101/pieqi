package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// legacyProjectWorktreeRel 旧约定：仓内 <repo>/.worktrees。仍用于清理/兼容旧目录，
// 新默认落点已改为仓库外同级（见 DefaultWorktreeDir）。
const legacyProjectWorktreeRel = ".worktrees"

// DefaultWorktreeDir 返回项目默认的 worktree 基目录：仓库外同级
// <repo父目录>/<repo名>.worktrees。
//
// 为什么不再放仓内（<repo>/.worktrees）：project_root 布局的沙箱 overlay 把
// <repo>/.worktrees 列为 deny-write，srt-win 对其做 ACL 继承处理会随 worktree
// 数量/文件数线性变慢（可达数十秒甚至超时），且 worktree 内的 junction 会触发
// 硬链接 fail-closed。放到仓库外同级后，仓内不再堆积运行时产物。
func DefaultWorktreeDir(repoPath string) string {
	repo := strings.TrimSpace(repoPath)
	if repo == "" {
		return ""
	}
	clean := filepath.Clean(repo)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return ""
	}
	return filepath.Join(filepath.Dir(clean), base+".worktrees")
}

// ProjectWorktreeRoot 返回给定仓库允许的 worktree 根目录集合（用于清理边界校验）：
// 新默认的仓库外同级目录，以及旧仓内 <repo>/.worktrees（兼容历史 worktree）。
func ProjectWorktreeRoots(repoPath string) []string {
	repo := strings.TrimSpace(repoPath)
	if repo == "" {
		return nil
	}
	clean := filepath.Clean(repo)
	out := make([]string, 0, 2)
	if d := DefaultWorktreeDir(clean); d != "" {
		out = append(out, d)
	}
	out = append(out, filepath.Join(clean, legacyProjectWorktreeRel))
	return out
}

// 任务 worktree 分支：task/<taskID>（中性前缀，不带产品名）。
// legacyTaskWorktreeBranchPrefix 仅 Cleanup 兼容旧分支。
const (
	taskWorktreeBranchPrefix       = "task/"
	legacyTaskWorktreeBranchPrefix = "pieqi/"
)

// TaskWorktreeBranch 任务隔离分支名。
func TaskWorktreeBranch(taskID string) string {
	return taskWorktreeBranchPrefix + strings.TrimSpace(taskID)
}

// WorktreeManager 为每个任务在项目 repo 下创建并管理 git worktree。
//
// 每任务一个 worktree + 新分支 task/<taskID>，让多个编码任务在同一 repo 上并行隔离。
// git worktree 操作碰 .git/worktrees/ 不并发安全，单个 sync.Mutex 串行所有 Create。
type WorktreeManager struct {
	logger *zap.Logger
	// worktreeBase 非空时作覆盖根（高级/测试）；空 = 默认仓库外同级 <repo>.worktrees/<taskID>。
	worktreeBase string

	mu sync.Mutex
}

// NewWorktreeManager 创建管理器。
// worktreeBase 为空：默认落到仓库外同级 <repo父目录>/<repo名>.worktrees/<taskID>。
// 非空：filepath.Join(base, projectID?, taskID)。
func NewWorktreeManager(logger *zap.Logger, worktreeBase string) *WorktreeManager {
	return &WorktreeManager{
		logger:       logger,
		worktreeBase: strings.TrimSpace(worktreeBase),
	}
}

// WorktreePathFor 计算任务 worktree 绝对路径（Create 与测试共用）。
func WorktreePathFor(worktreeBase string, project *model.Project, taskID string) (string, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", fmt.Errorf("task id required")
	}
	if project == nil {
		return "", fmt.Errorf("project required")
	}
	base := strings.TrimSpace(worktreeBase)
	if base != "" {
		if id := strings.TrimSpace(project.ID); id != "" {
			return filepath.Join(base, id, taskID), nil
		}
		return filepath.Join(base, taskID), nil
	}
	repo := strings.TrimSpace(project.RepoPath)
	if repo == "" {
		return "", fmt.Errorf("project repo path required for worktree path")
	}
	baseDir := DefaultWorktreeDir(repo)
	if baseDir == "" {
		return "", fmt.Errorf("cannot derive worktree dir from repo path %q", repo)
	}
	return filepath.Join(baseDir, taskID), nil
}

// Create 在 project 的 repo 下建一个 worktree + 新分支 task/<taskID>。
// 返回 worktree 绝对路径。
func (wm *WorktreeManager) Create(ctx context.Context, project *model.Project, taskID string) (string, error) {
	branch, _, err := taskWorktreeRef(taskID)
	if err != nil {
		return "", err
	}
	worktreePath, err := WorktreePathFor(wm.worktreeBase, project, taskID)
	if err != nil {
		return "", err
	}

	wm.mu.Lock()
	defer wm.mu.Unlock()

	base := strings.TrimSpace(project.BaseRef)
	if base == "" {
		var err error
		base, err = resolveBaseRef(ctx, project.RepoPath)
		if err != nil {
			return "", fmt.Errorf("resolve base branch: %w", err)
		}
	} else if !gitRefExists(ctx, project.RepoPath, base) {
		return "", fmt.Errorf("base ref %q not found in repo", base)
	}

	// git worktree add -b <branch> <path> <base>：一条命令原子建分支+worktree
	out, err := runGit(ctx, project.RepoPath, "worktree", "add", "-b", branch, worktreePath, base)
	if err != nil {
		return "", fmt.Errorf("git worktree add: %w\n%s", err, out)
	}
	wm.logger.Info("worktree created",
		zap.String("project", project.ID),
		zap.String("branch", branch),
		zap.String("base", base),
		zap.String("path", worktreePath),
	)
	return worktreePath, nil
}

// RequirementWorktreePath 需求分支 worktree 的约定路径：<repo同级>.worktrees/<分支短名>。
//
// 与任务 worktree 共用仓库外同级基目录（DefaultWorktreeDir），
// 但目录名取分支短名而非 taskID —— 这条 worktree 的生命周期跟着**需求**走，
// 规划与后续票都要能按需求找到它。
func RequirementWorktreePath(projectPath, branch string) string {
	repo := strings.TrimSpace(projectPath)
	if repo == "" {
		return ""
	}
	baseDir := DefaultWorktreeDir(repo)
	if baseDir == "" {
		return ""
	}
	return filepath.Join(baseDir, planDocsSlug(branch))
}

// EnsureRequirementWorktree 在需求分支上开/复用一个 worktree，返回绝对路径。
//
// 与 WorktreeManager.Create 的区别：那边是 `-b task/<id>` 新建一条隔离分支；
// 这里是**直接检出需求分支本身** —— 规划文档要提交进那条分支，落到别的分支上
// 等于没交付（合并时它不在分支历史里）。
//
// 已存在且就在该分支上 → 幂等复用；在别的分支上 → 报错，不替人收拾
// （同一个目录被另一条需求/任务占用时，静默复用会把两边的改动搅在一起）。
func EnsureRequirementWorktree(ctx context.Context, projectPath, branch string) (string, error) {
	repo := strings.TrimSpace(projectPath)
	branch = strings.TrimSpace(branch)
	if repo == "" || branch == "" {
		return "", fmt.Errorf("project path and branch required")
	}
	if !validLocalBranchName(branch) || !localBranchRefExists(ctx, repo, branch) {
		return "", fmt.Errorf("integration branch %q not found", branch)
	}
	path := RequirementWorktreePath(repo, branch)
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		cur, cerr := runGit(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
		if cerr != nil {
			return "", fmt.Errorf("worktree %s 不可用: %w", path, cerr)
		}
		if got := strings.TrimSpace(cur); got != branch {
			return "", fmt.Errorf("worktree %s 当前在 %s，不是需求分支 %s；先处理这个目录再继续", path, got, branch)
		}
		return path, nil
	}
	out, err := runGit(ctx, repo, "worktree", "add", path, branch)
	if err != nil {
		return "", fmt.Errorf("git worktree add %s %s: %w\n%s", path, branch, err, out)
	}
	return path, nil
}

// resolveBaseRef 按**该仓库自身**选出 worktree 起点。
// 顺序：origin/HEAD（远端默认分支）→ main → master → 当前 HEAD。
// 判据：GitHub 默认 main、业务仓常为 master，全局配置无法覆盖「每项目不同」；
// 远端默认分支才是事实源。无 remote 时再试常见名与当前检出。
func resolveBaseRef(ctx context.Context, repoPath string) (string, error) {
	if out, err := runGit(ctx, repoPath, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(out) // e.g. origin/main
		if ref != "" {
			if short, ok := strings.CutPrefix(ref, "origin/"); ok && short != "" {
				if gitRefExists(ctx, repoPath, short) {
					return short, nil
				}
			}
			if gitRefExists(ctx, repoPath, ref) {
				return ref, nil
			}
		}
	}
	for _, cand := range []string{"main", "master"} {
		if gitRefExists(ctx, repoPath, cand) {
			return cand, nil
		}
	}
	if out, err := runGit(ctx, repoPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		ref := strings.TrimSpace(out)
		if ref != "" && ref != "HEAD" && gitRefExists(ctx, repoPath, ref) {
			return ref, nil
		}
	}
	return "", fmt.Errorf("no usable base branch (tried origin/HEAD, main, master, HEAD)")
}

func gitRefExists(ctx context.Context, repoPath, ref string) bool {
	r := strings.TrimSpace(ref)
	if r == "" || strings.HasPrefix(r, "-") || strings.ContainsAny(r, " \t\r\n") {
		return false
	}
	_, err := runGit(ctx, repoPath, "rev-parse", "--verify", "--quiet", r)
	return err == nil
}

// GitRefExists 导出给 API：登记 integration_branch 前校验 ref 存在。
func GitRefExists(ctx context.Context, repoPath, ref string) bool {
	return gitRefExists(ctx, repoPath, ref)
}

// Cleanup 删除 worktree 及其分支。对已删除的 worktree 幂等（吞 not found）。
// 硬边界：path 不得等于或落在「会删掉整个 RepoPath」——拒绝清理项目根。
// 分支：删 task/<id>，并兼容旧 pieqi/<id>。
//
// 失败不静默：git worktree remove / branch -D 被拒（如宿主 git 写门禁
// sandbox_repo_session_active：同仓仍有活跃沙箱会话）或目录仍存在时返回错误，
// 由调用方决定保持 recycling 并重试；绝不把未删干净的 worktree 当成功。
func (wm *WorktreeManager) Cleanup(ctx context.Context, project *model.Project, taskID, worktreePath string) error {
	baseBranch, _, err := taskWorktreeRef(taskID)
	if err != nil {
		return err
	}
	branches := []string{
		baseBranch,
		legacyTaskWorktreeBranchPrefix + strings.TrimSpace(taskID),
	}

	wm.mu.Lock()
	defer wm.mu.Unlock()

	if worktreePath != "" && project != nil && project.RepoPath != "" {
		wt := filepath.Clean(worktreePath)
		repo := filepath.Clean(project.RepoPath)
		if wt == repo {
			wm.logger.Error("refuse worktree cleanup: path equals project repo",
				zap.String("path", worktreePath))
			return fmt.Errorf("refuse cleanup: worktree path is project root")
		}
	}

	var errs []error
	// 先删 worktree（即使路径已不存在也继续）
	if worktreePath != "" {
		out, err := runGit(ctx, project.RepoPath, "worktree", "remove", "--force", worktreePath)
		if err != nil && !isNotFound(out, err) {
			wm.logger.Warn("git worktree remove", zap.Error(err), zap.String("out", out))
			errs = append(errs, fmt.Errorf("git worktree remove %s: %w", worktreePath, err))
		} else if st, statErr := os.Stat(worktreePath); statErr == nil {
			// git 已注销 worktree（或返回成功），但 Windows 上顶层目录偶发残留
			// （git 删完内容后 rmdir 被短暂占用/拒绝，只剩空目录）。此时 git
			// 后续重试只会报 not found，若把「路径存在」一律当失败会永久卡死
			// recycling；这里只清理确实是空目录的残留并视为成功。
			// 非空目录（仍有文件/被锁）不静默删除，继续返回错误保持 fail-closed。
			if st.IsDir() {
				if rmErr := os.Remove(worktreePath); rmErr != nil {
					wm.logger.Warn("worktree residual directory still present after git worktree remove",
						zap.String("path", worktreePath), zap.Error(rmErr))
					errs = append(errs, fmt.Errorf("worktree residual directory could not be removed: %s: %w", worktreePath, rmErr))
				}
			} else {
				wm.logger.Warn("worktree path still present after git worktree remove",
					zap.String("path", worktreePath))
				errs = append(errs, fmt.Errorf("worktree still present after cleanup: %s", worktreePath))
			}
		} else if statErr != nil && !os.IsNotExist(statErr) {
			wm.logger.Warn("worktree residual path stat failed after cleanup",
				zap.String("path", worktreePath), zap.Error(statErr))
			errs = append(errs, fmt.Errorf("stat worktree path after cleanup %s: %w", worktreePath, statErr))
		}
	}
	for _, branch := range branches {
		if !validLocalBranchName(branch) {
			continue
		}
		// M0-9：只删 refs/heads 下确实存在的本地分支（先 show-ref 精确校验，再按短名删除）。
		if !localBranchRefExists(ctx, project.RepoPath, branch) {
			continue
		}
		out, err := runGit(ctx, project.RepoPath, "branch", "-D", branch)
		if err != nil && !isNotFound(out, err) {
			wm.logger.Warn("git branch delete", zap.Error(err), zap.String("out", out))
			errs = append(errs, fmt.Errorf("git branch delete %s: %w", branch, err))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

// runGit 在 dir 下执行 git 命令，返回 combined output。
// M0-9：统一经 hostGitCommand（禁用 fsmonitor、空 hooksPath、关闭 maintenance/gc；
// merge/checkout 使用隔离 git config）。
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd, cleanup, err := hostGitCommand(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	defer cleanup()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// isNotFound 判断 git 输出是否为「不存在」类错误，用于 Cleanup 幂等。
func isNotFound(out string, err error) bool {
	if err == nil {
		return false
	}
	l := strings.ToLower(out)
	return strings.Contains(l, "not a working tree") ||
		strings.Contains(l, "not a git worktree") ||
		strings.Contains(l, "no such file or directory") ||
		strings.Contains(l, "does not exist") ||
		strings.Contains(l, "not found") ||
		strings.Contains(l, "already used") // worktree prune edge cases
}
