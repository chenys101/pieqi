package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

const gitProbeTimeout = 10 * time.Second

// InspectRequirementGit 读需求分支相对基线的状态（只读，不写库、不动工作区）。
//
// 交付页原来只有一段固定命令，分支删了、合过了、工作区脏着，界面说的是同一句话。
// 这里把「能不能合」的事实先摆出来，界面再决定给按钮还是给原因。
func InspectRequirementGit(ctx context.Context, repoPath, integrationBranch string) *model.RequirementGitStatus {
	st := &model.RequirementGitStatus{
		RepoPath:          strings.TrimSpace(repoPath),
		IntegrationBranch: strings.TrimSpace(integrationBranch),
	}
	if st.RepoPath == "" {
		st.Error = "需求没有关联仓库路径"
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, gitProbeTimeout)
	defer cancel()
	if out, err := runGit(ctx, st.RepoPath, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		st.Error = "目标目录不是 git 工作区"
		return st
	}
	if out, err := runGit(ctx, st.RepoPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		st.Branch = strings.TrimSpace(out)
	}
	base, err := resolveBaseRef(ctx, st.RepoPath)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Base = base
	st.BaseExists = gitRefExists(ctx, st.RepoPath, base)
	st.OnBase = sameBranch(st.Branch, base)

	if st.IntegrationBranch != "" {
		// M0-9：集成分支必须是真实存在的本地 refs/heads 分支（不接受任意 rev/选项注入）。
		st.BranchExists = localBranchRefExists(ctx, st.RepoPath, st.IntegrationBranch)
	}
	if st.BranchExists && st.BaseExists && st.IntegrationBranch != st.Base {
		// base...branch：左边(第一个字段)=只在 base 的=需求分支落后数，右边=只在 branch 的=领先数。
		if out, err := runGit(ctx, st.RepoPath, "rev-list", "--left-right", "--count",
			st.Base+"..."+st.IntegrationBranch); err == nil {
			if f := strings.Fields(out); len(f) == 2 {
				st.Behind, _ = strconv.Atoi(f[0])
				st.Ahead, _ = strconv.Atoi(f[1])
			}
		}
		if _, err := runGit(ctx, st.RepoPath, "merge-base", "--is-ancestor", st.IntegrationBranch, st.Base); err == nil {
			st.Merged = true
			// 合过之后 `--no-ff` 那个 merge commit 会让「落后」恒等于 1。
			// 已合入就是没有待合内容，把两个数归零，别让人以为还差东西。
			st.Ahead, st.Behind = 0, 0
		}
	}

	if out, err := runGit(ctx, st.RepoPath, "status", "--porcelain"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.TrimSpace(line) == "" {
				continue
			}
			if strings.HasPrefix(line, "??") {
				st.Untracked++
			} else {
				st.DirtyFiles++
			}
		}
	}
	st.Dirty = st.DirtyFiles > 0

	if out, err := runGit(ctx, st.RepoPath, "worktree", "list", "--porcelain"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "worktree ") {
				st.Worktrees++
			}
		}
	}
	st.Note = requirementGitNote(st)
	return st
}

func sameBranch(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return strings.TrimPrefix(b, "origin/") == a
}

// requirementGitNote 一句话结论。只描述事实，不重复给出动作（动作由界面按状态给）。
func requirementGitNote(st *model.RequirementGitStatus) string {
	switch {
	case st.Error != "":
		return st.Error
	case st.IntegrationBranch == "":
		return "还没登记需求分支"
	case !st.BranchExists:
		return "需求分支已不存在（已删除或从未创建）"
	case st.Merged:
		return "已合入 " + st.Base + "，没有待合内容"
	case st.Ahead == 0:
		return "需求分支相对 " + st.Base + " 没有独有提交"
	default:
		return fmt.Sprintf("领先 %s %d 个提交，可合入", st.Base, st.Ahead)
	}
}

// MergeIntegrationBranch 把需求集成分支合入当前基线（--no-ff）。
//
// M0-9：integrationBranch 必须来自已持久化的 Requirement.IntegrationBranch，
// 仅允许 feature/ 或 req/ 本地短分支名（validateIntegrationBranchRef）；
// 不接受 API 原始用户输入绕过、任意分支名、完整 refs/... 或选项注入。
// merge 走 runGit → hostGitCommand 的隔离 git config + -c 硬化。
//
// 三条硬边界：
//   - 工作区脏：合并在脏工作区里失败会把错误摊在别人的改动上 —— 直接拒绝；
//   - 不在基线：替用户 checkout 会静默改变他正在干的事 —— 说清楚让他自己切；
//   - 冲突：先取冲突文件再 `merge --abort`，不留半合入的 MERGE_HEAD。
func MergeIntegrationBranch(ctx context.Context, repoPath, integrationBranch string) (*model.RequirementMergeResult, error) {
	branch := strings.TrimSpace(integrationBranch)
	res := &model.RequirementMergeResult{Branch: branch}
	if branch == "" {
		res.Message = "需求没有登记分支"
		return res, nil
	}
	fullRef, vErr := validateIntegrationBranchRef(branch)
	if vErr != nil {
		res.Message = vErr.Error()
		return res, nil
	}
	st := InspectRequirementGit(ctx, repoPath, branch)
	if st.Error != "" {
		res.Message = st.Error
		return res, nil
	}
	res.Base = st.Base
	switch {
	case !st.BranchExists:
		res.Message = "需求分支 " + branch + " 不存在"
		return res, nil
	case branch == st.Base:
		res.AlreadyMerged = true
		res.Merged = true
		res.Message = "需求分支就是基线，无需合并"
		return res, nil
	case st.Merged:
		res.AlreadyMerged = true
		res.Merged = true
		res.Message = "已在 " + st.Base + " 里，无需再合"
		return res, nil
	case st.Dirty:
		res.Message = fmt.Sprintf("工作区有 %d 处未提交改动，先提交或 stash 再合并", st.DirtyFiles)
		return res, nil
	case !st.OnBase:
		res.Message = "当前在 " + st.Branch + "，请先切到 " + st.Base + " 再合并（系统不替你切分支）"
		return res, nil
	}
	if !localBranchRefExists(ctx, repoPath, branch) {
		res.Message = "需求分支 " + branch + " 不存在"
		return res, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	msg := "merge requirement " + branch
	out, err := runGit(ctx, repoPath, "merge", "--no-ff", "--no-edit", "-m", msg, fullRef)
	if err != nil {
		conflicts := mergeConflictFiles(ctx, repoPath)
		_, _ = runGit(context.Background(), repoPath, "merge", "--abort")
		res.Conflicts = conflicts
		if len(conflicts) > 0 {
			res.Message = "合并冲突，已回滚；冲突文件：" + strings.Join(conflicts, ", ")
		} else {
			res.Message = "合并失败，已回滚：" + firstNonEmptyLine(out)
		}
		return res, nil
	}
	res.Merged = true
	if head, herr := runGit(ctx, repoPath, "rev-parse", "--short", "HEAD"); herr == nil {
		res.Commit = strings.TrimSpace(head)
	}
	return res, nil
}

// MergeRequirementBranch 保留兼容入口，等价 MergeIntegrationBranch
// （需求集成分支合入基线；source 仅允许已持久化 feature/req 集成分支）。
func MergeRequirementBranch(ctx context.Context, repoPath, integrationBranch string) (*model.RequirementMergeResult, error) {
	return MergeIntegrationBranch(ctx, repoPath, integrationBranch)
}

// MergeTaskBranch 把任务分支合入需求集成分支（--no-ff）。
//
// source 严格只允许本地 refs/heads/task/<taskID>（validateMergeBranchRef）；
// target 省略时合并到当前分支，提供时必须是 feature/ 或 req/ 集成分支且当前已检出。
func MergeTaskBranch(ctx context.Context, repoPath, taskBranch string, target ...string) (*model.RequirementMergeResult, error) {
	branch := strings.TrimSpace(taskBranch)
	res := &model.RequirementMergeResult{Branch: branch}
	fullRef, vErr := validateMergeBranchRef(branch)
	if vErr != nil {
		res.Message = vErr.Error()
		return res, nil
	}
	// M2-6b：沙箱任务 merge 前 W2 检查（未登记守卫=非沙箱路径 no-op；违规/已冻结则拒绝）。
	if taskID := strings.TrimPrefix(fullRef, "refs/heads/task/"); taskID != "" {
		if err := CheckW2BeforeMerge(ctx, taskID); err != nil {
			res.Message = err.Error()
			return res, err
		}
	}
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" {
		res.Message = "需求没有关联仓库路径"
		return res, nil
	}
	if out, err := runGit(ctx, repoPath, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		res.Message = "目标目录不是 git 工作区"
		return res, nil
	}
	if !localBranchRefExists(ctx, repoPath, branch) {
		res.Message = "任务分支 " + branch + " 不存在"
		return res, nil
	}
	curOut, err := runGit(ctx, repoPath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		res.Message = "无法确定当前分支"
		return res, nil
	}
	current := strings.TrimSpace(curOut)
	targetBranch := current
	if len(target) > 0 && strings.TrimSpace(target[0]) != "" {
		targetBranch = strings.TrimSpace(target[0])
		if _, terr := validateIntegrationBranchRef(targetBranch); terr != nil {
			res.Message = terr.Error()
			return res, nil
		}
		if current != targetBranch {
			res.Message = fmt.Sprintf("当前在 %s，请先切到 %s 再合并（系统不替你切分支）", current, targetBranch)
			return res, nil
		}
	}
	res.Base = targetBranch
	if _, err := runGit(ctx, repoPath, "merge-base", "--is-ancestor", fullRef, "HEAD"); err == nil {
		res.AlreadyMerged = true
		res.Merged = true
		res.Message = "任务分支已合入 " + targetBranch + "，无需再合"
		return res, nil
	}
	if out, err := runGit(ctx, repoPath, "status", "--porcelain"); err == nil && strings.TrimSpace(out) != "" {
		res.Message = "工作区有未提交改动，先提交或 stash 再合并"
		return res, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	msg := "merge task " + branch + " into " + targetBranch
	out, err := runGit(ctx, repoPath, "merge", "--no-ff", "--no-edit", "-m", msg, fullRef)
	if err != nil {
		conflicts := mergeConflictFiles(ctx, repoPath)
		_, _ = runGit(context.Background(), repoPath, "merge", "--abort")
		res.Conflicts = conflicts
		if len(conflicts) > 0 {
			res.Message = "合并冲突，已回滚；冲突文件：" + strings.Join(conflicts, ", ")
		} else {
			res.Message = "合并失败，已回滚：" + firstNonEmptyLine(out)
		}
		return res, nil
	}
	res.Merged = true
	if head, herr := runGit(ctx, repoPath, "rev-parse", "--short", "HEAD"); herr == nil {
		res.Commit = strings.TrimSpace(head)
	}
	return res, nil
}

func mergeConflictFiles(ctx context.Context, repoPath string) []string {
	out, err := runGit(ctx, repoPath, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			files = append(files, s)
		}
	}
	return files
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return "未知原因"
}

// ReapRequirementWorktrees 回收需求下已收尾任务的 worktree 与分支。
//
// 只删三类事实同时成立的：任务已收尾、worktree 内无未提交改动、任务分支已全合入需求分支。
// 任一不成立就跳过并写原因 —— 回收是清理，不是清理「看不顺眼的东西」。
// dryRun=true 只出清单，不动物理文件（界面默认走这一档）。
func ReapRequirementWorktrees(ctx context.Context, repoPath string, tasks []*model.Task, integrationBranch string, dryRun bool) *model.RequirementCleanupResult {
	return reapRequirementWorktrees(ctx, repoPath, tasks, integrationBranch, dryRun, nil)
}

// ReapRequirementWorktreesWithFS 带沙箱任务 Filesystem Service provider 的回收入口（M2-9f）。
// 非沙箱任务仍走原 git worktree remove / os.RemoveAll 行为；沙箱任务删除 worktree 必须
// 经 TaskFilesystem.DeleteTree（Filesystem Service 同句柄校验），缺 provider/越界 fail-closed。
func ReapRequirementWorktreesWithFS(ctx context.Context, repoPath string, tasks []*model.Task, integrationBranch string, dryRun bool, provider func(task *model.Task) *sandbox.TaskFilesystem) *model.RequirementCleanupResult {
	var p sandboxFSProvider
	if provider != nil {
		p = sandboxFSProvider(provider)
	}
	return reapRequirementWorktrees(ctx, repoPath, tasks, integrationBranch, dryRun, p)
}

func reapRequirementWorktrees(ctx context.Context, repoPath string, tasks []*model.Task, integrationBranch string, dryRun bool, provider sandboxFSProvider) *model.RequirementCleanupResult {
	repoPath = strings.TrimSpace(repoPath)
	branch := strings.TrimSpace(integrationBranch)
	res := &model.RequirementCleanupResult{DryRun: dryRun, Integration: branch}
	if repoPath == "" {
		return res
	}
	root := filepath.Clean(repoPath)
	wtRoot := filepath.Join(root, ".worktrees")
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	for _, t := range tasks {
		if t == nil {
			continue
		}
		switch t.Status {
		case model.TaskCompleted, model.TaskCancelled, model.TaskFailed:
		default:
			continue
		}
		wt := strings.TrimSpace(t.WorktreePath)
		// M0-9：cleanup 只按 refs/heads/task/<taskID> 本地分支名判定与删除。
		taskBranch, fullTaskRef, berr := taskWorktreeRef(t.ID)
		if berr != nil || !strings.HasPrefix(fullTaskRef, "refs/heads/task/") {
			continue
		}
		existing := []string{}
		if localBranchRefExists(ctx, root, taskBranch) {
			existing = append(existing, taskBranch)
		}
		if wt == "" && len(existing) == 0 {
			continue
		}
		// 目录和分支都没了 ⇒ 上次已经清过，不再出一条空记录（否则每点一次都像删了一个）。
		if !dirExists(wt) && len(existing) == 0 {
			continue
		}
		item := model.RequirementCleanupItem{
			TaskID:   t.ID,
			Title:    t.Title,
			Status:   string(t.Status),
			Worktree: wt,
			Branch:   strings.Join(existing, ","),
		}
		// 边界 1：只碰 .worktrees/ 下由系统建的目录。
		if wt != "" {
			if !underDir(wtRoot, wt) {
				item.Action, item.Reason = "skipped", "worktree 不在仓库 .worktrees/ 下"
				res.Items = append(res.Items, item)
				res.Skipped++
				continue
			}
		}
		// 边界 2：worktree 内还有未提交改动 ⇒ 删了就是丢工作。
		if wt != "" && dirExists(wt) {
			if out, err := runGit(ctx, wt, "status", "--porcelain"); err == nil {
				if strings.TrimSpace(out) != "" {
					item.Action, item.Reason = "skipped", "worktree 有未提交改动"
					res.Items = append(res.Items, item)
					res.Skipped++
					continue
				}
			}
		}
		// 边界 3：分支上还有没合入的提交 ⇒ 删了就是丢提交。
		// 找不到可比较的 ref 时同样跳过：证明不了「已合入」，就不能删。
		target := cleanupCompareRef(ctx, root, branch)
		if target == "" {
			item.Action, item.Reason = "skipped", "无法确认分支已合入（缺少可比较的基线）"
			res.Items = append(res.Items, item)
			res.Skipped++
			continue
		}
		for _, b := range existing {
			if !strings.HasPrefix("refs/heads/"+b, "refs/heads/task/") {
				item.Action, item.Reason = "skipped", "分支不在 refs/heads/task/ 命名空间："+b
				break
			}
			n, _ := commitsAhead(ctx, root, target, "refs/heads/"+b)
			if n > 0 {
				item.Action = "skipped"
				item.Reason = fmt.Sprintf("分支 %s 有 %d 个提交未合入 %s", b, n, target)
				break
			}
		}
		if item.Action == "skipped" {
			res.Items = append(res.Items, item)
			res.Skipped++
			continue
		}

		if dryRun {
			item.Action = "would_remove"
			if wt != "" && dirExists(wt) {
				item.Reason = fmt.Sprintf("可释放 %s", humanBytes(dirSize(wt)))
			}
			res.Items = append(res.Items, item)
			continue
		}

		freed := int64(0)
		if wt != "" && dirExists(wt) {
			freed = dirSize(wt)
			var sandboxFS *sandbox.TaskFilesystem
			if t.IsSandbox() {
				sandboxFS = sandboxTaskFilesystem(provider, t)
				if sandboxFS == nil {
					item.Action, item.Reason = "skipped", "沙箱任务缺少 Filesystem Service（fail-closed）"
					res.Items = append(res.Items, item)
					res.Skipped++
					continue
				}
				if verr := sandboxFS.ValidateDelete(ctx, wt); verr != nil {
					item.Action, item.Reason = "skipped", "经 Filesystem Service 删除校验失败："+verr.Error()
					res.Items = append(res.Items, item)
					res.Skipped++
					continue
				}
			}
			out, err := runGit(ctx, root, "worktree", "remove", "--force", wt)
			if err != nil {
				// 内含 .gocache/.gotmp 时 git 会拒绝；登记可以先 prune，
				// 目录由我们删（已确认干净且限定在 .worktrees/）。
				_ = out
				_, _ = runGit(ctx, root, "worktree", "prune")
				var rerr error
				if sandboxFS != nil {
					// M2-9f：沙箱任务上下文经 TaskFilesystem.DeleteTree / Filesystem Service 删除，
					// 不回退裸 os.RemoveAll；缺服务/越界/被拒即 fail-closed。
					rerr = sandboxFS.DeleteTree(ctx, wt)
				} else {
					rerr = os.RemoveAll(wt)
				}
				if rerr != nil {
					item.Action, item.Reason = "skipped", "删除目录失败："+rerr.Error()
					res.Items = append(res.Items, item)
					res.Skipped++
					continue
				}
			}
		}
		for _, b := range existing {
			if !localBranchRefExists(ctx, root, b) {
				continue
			}
			_, _ = runGit(ctx, root, "branch", "-D", b)
		}
		item.Action = "removed"
		res.Removed++
		res.FreedBytes += freed
		res.Items = append(res.Items, item)
	}
	return res
}

// cleanupCompareRef 分支上的提交要合进哪个 ref 才算「已合入」。
// 需求分支优先；没有（老需求）退到基线；都没有返回空 = 无法判定。
func cleanupCompareRef(ctx context.Context, repoPath, integrationBranch string) string {
	if integrationBranch != "" && localBranchRefExists(ctx, repoPath, integrationBranch) {
		return "refs/heads/" + strings.TrimSpace(integrationBranch)
	}
	if base, err := resolveBaseRef(ctx, repoPath); err == nil {
		return base
	}
	return ""
}

func commitsAhead(ctx context.Context, dir, base, branch string) (int, error) {
	out, err := runGit(ctx, dir, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return 0, err
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n, nil
}

// underDir child 是否落在 parent 目录内部（不是 parent 本身）。
func underDir(parent, child string) bool {
	p := filepath.Clean(parent)
	c := filepath.Clean(child)
	if p == c {
		return false
	}
	rel, err := filepath.Rel(p, c)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// dirSize 目录大小（跳过 .git，最多 20 万文件，避免在大 worktree 上卡住）。
func dirSize(root string) int64 {
	var total int64
	var n int
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if n > 200000 {
			return filepath.SkipAll
		}
		n++
		if info.IsDir() && info.Name() == ".git" {
			return filepath.SkipDir
		}
		if !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
