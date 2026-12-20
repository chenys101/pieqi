package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// MigratePlanDocsOnBranchChange 分支短名变化时，把规划文档目录与需求 worktree
// 目录迁到新短名。短名相同或旧分支未登记 → noop。
//
// 事故形态：人把 integration_branch 从 …/ofc-ofcnew-1336 改成 …/ofc-1336，
// 四份文档仍在 docs/changes/ofc-ofcnew-1336/，ReadPlanDocs / 零产出判定只认
// 当前短名 → 假阴性「规划会话零产出」。ssdd-7 不读旧路径，所以必须在写侧迁走。
//
// 规则：
//   - 在旧/新 worktree 与项目根里，若 docs/changes/<旧> 在且 <新> 不在 → Rename；
//   - <新> 已存在 → 拒绝覆盖（避免两条需求的文档搅在一起）；
//   - 旧 worktree 目录在、新路径不在 → git worktree move。
func MigratePlanDocsOnBranchChange(ctx context.Context, projectPath, oldBranch, newBranch string) error {
	return migratePlanDocsOnBranchChange(ctx, projectPath, oldBranch, newBranch, nil)
}

// MigratePlanDocsOnBranchChangeWithFS 在沙箱任务上下文中经 TaskFilesystem/Filesystem Service
// 完成 docs/changes 目录创建与迁移（M2-9f）。fs 为 nil 或目标越出租约时 fail-closed。
func MigratePlanDocsOnBranchChangeWithFS(ctx context.Context, projectPath, oldBranch, newBranch string, fs *sandbox.TaskFilesystem) error {
	if fs == nil {
		return fmt.Errorf("sandbox filesystem service is required for plan docs migration")
	}
	return migratePlanDocsOnBranchChange(ctx, projectPath, oldBranch, newBranch,
		func(string) (*sandbox.TaskFilesystem, error) { return fs, nil })
}

func migratePlanDocsOnBranchChange(ctx context.Context, projectPath, oldBranch, newBranch string, resolveFS func(root string) (*sandbox.TaskFilesystem, error)) error {
	projectPath = strings.TrimSpace(projectPath)
	oldBranch = strings.TrimSpace(oldBranch)
	newBranch = strings.TrimSpace(newBranch)
	if projectPath == "" || newBranch == "" {
		return fmt.Errorf("project path and new branch required")
	}
	oldSlug := planDocsSlug(oldBranch)
	newSlug := planDocsSlug(newBranch)
	if oldSlug == newSlug {
		return nil
	}
	// 从未登记过分支：没有旧目录可迁（slug 退化成 unknown）。
	if oldBranch == "" || oldSlug == "unknown" {
		return nil
	}
	if newSlug == "unknown" {
		return fmt.Errorf("new integration_branch has empty slug")
	}

	oldWT := RequirementWorktreePath(projectPath, oldBranch)
	newWT := RequirementWorktreePath(projectPath, newBranch)

	roots := uniqueExistingDirs(oldWT, newWT, projectPath)
	for _, root := range roots {
		oldDir := filepath.Join(root, filepath.FromSlash("docs/changes"), oldSlug)
		newDir := filepath.Join(root, filepath.FromSlash("docs/changes"), newSlug)
		var fs *sandbox.TaskFilesystem
		if resolveFS != nil {
			var rerr error
			fs, rerr = resolveFS(root)
			if rerr != nil {
				return rerr
			}
		}
		if err := renamePlanDocsDir(ctx, oldDir, newDir, fs); err != nil {
			return err
		}
	}

	if oldWT == "" || newWT == "" || filepath.Clean(oldWT) == filepath.Clean(newWT) {
		return nil
	}
	oldStat, oldErr := os.Stat(oldWT)
	if oldErr != nil || !oldStat.IsDir() {
		return nil
	}
	if _, err := os.Stat(newWT); err == nil {
		return fmt.Errorf("需求 worktree 目标已存在，拒绝覆盖: %s", newWT)
	} else if !os.IsNotExist(err) {
		return err
	}
	out, err := runGit(ctx, projectPath, "worktree", "move", oldWT, newWT)
	if err != nil {
		return fmt.Errorf("git worktree move %s → %s: %w\n%s", oldWT, newWT, err, out)
	}
	return nil
}

func uniqueExistingDirs(paths ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// renamePlanDocsDir 旧目录存在且新目录不存在时 Renames；旧不存在 → noop。
// fs 非 nil（沙箱任务上下文）时 MkdirAll/Rename 经 Filesystem Service 同句柄校验；
// fs 为 nil 保留非沙箱原 os.* 行为。
func renamePlanDocsDir(ctx context.Context, oldDir, newDir string, fs *sandbox.TaskFilesystem) error {
	st, err := os.Stat(oldDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !st.IsDir() {
		return nil
	}
	if _, err := os.Stat(newDir); err == nil {
		return fmt.Errorf("规划文档目录已存在，拒绝覆盖: %s", newDir)
	} else if !os.IsNotExist(err) {
		return err
	}
	if fs != nil {
		if err := fs.EnsureDir(ctx, filepath.Dir(newDir)); err != nil {
			return fmt.Errorf("mkdir %s: %w", filepath.Dir(newDir), err)
		}
		if err := fs.Rename(ctx, oldDir, newDir); err != nil {
			return fmt.Errorf("rename %s → %s: %w", oldDir, newDir, err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(newDir), 0o755); err != nil {
		return err
	}
	if err := os.Rename(oldDir, newDir); err != nil {
		return fmt.Errorf("rename %s → %s: %w", oldDir, newDir, err)
	}
	return nil
}

// ChangeIntegrationBranch 登记或修改需求分支：短名变化时先迁文档/worktree，
// 再改字段并改写规划会话 WorktreePath。任一步失败则字段保持原样。
func (s *RequirementStore) ChangeIntegrationBranch(requirementID, newBranch string) (*model.Requirement, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	newBranch = strings.TrimSpace(newBranch)
	if newBranch == "" {
		return nil, fmt.Errorf("integration_branch required")
	}
	r, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	if strings.TrimSpace(r.ProjectPath) == "" {
		return nil, fmt.Errorf("requirement has no project path")
	}
	oldBranch := strings.TrimSpace(r.IntegrationBranch)
	if oldBranch == newBranch {
		cp := *r
		return &cp, nil
	}

	ctx := context.Background()
	resolveFS, rerr := s.planDocsSandboxResolver(requirementID)
	if rerr != nil {
		return nil, fmt.Errorf("migrate plan docs: %w", rerr)
	}
	if err := EnsureIntegrationBranch(ctx, r.ProjectPath, newBranch); err != nil {
		return nil, fmt.Errorf("prepare integration branch: %w", err)
	}
	if err := migratePlanDocsOnBranchChange(ctx, r.ProjectPath, oldBranch, newBranch, resolveFS); err != nil {
		return nil, fmt.Errorf("migrate plan docs: %w", err)
	}

	oldWT := RequirementWorktreePath(r.ProjectPath, oldBranch)
	newWT := RequirementWorktreePath(r.ProjectPath, newBranch)
	s.rewritePlanSessionWorktrees(requirementID, oldWT, newWT)

	oldSlug, newSlug := planDocsSlug(oldBranch), planDocsSlug(newBranch)
	now := time.Now()
	return s.Update(requirementID, func(x *model.Requirement) bool {
		if strings.TrimSpace(x.IntegrationBranch) == newBranch {
			return false
		}
		x.IntegrationBranch = newBranch
		if oldSlug != newSlug && oldSlug != "unknown" {
			appendReqEvent(x, model.ReqEventStatus,
				fmt.Sprintf("integration_branch %s → %s；规划文档目录 %s → %s",
					oldBranch, newBranch, oldSlug, newSlug),
				"", now)
		} else {
			appendReqEvent(x, model.ReqEventStatus,
				fmt.Sprintf("integration_branch → %s", newBranch), "", now)
		}
		return true
	})
}

// planDocsSandboxResolver 判定该需求是否处于沙箱任务上下文：若存在沙箱任务，
// 则必须由宿主注入 Filesystem Service provider；缺 provider/取不到 TaskFilesystem 一律 fail-closed。
func (s *RequirementStore) planDocsSandboxResolver(requirementID string) (func(root string) (*sandbox.TaskFilesystem, error), error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	ts := s.tasks
	provider := s.sandboxFS
	s.mu.RUnlock()
	if ts == nil {
		return nil, nil
	}
	var selected *model.Task
	for _, t := range tasksInRequirement(ts, requirementID) {
		if t == nil || !t.IsSandbox() {
			continue
		}
		if selected == nil {
			selected = t
		}
		if IsPlanSessionTask(t) {
			selected = t
			break
		}
	}
	if selected == nil {
		return nil, nil
	}
	if provider == nil {
		return nil, fmt.Errorf("sandbox filesystem service is required for requirement worktree writes")
	}
	fs := provider(selected)
	if fs == nil {
		return nil, fmt.Errorf("sandbox filesystem service unavailable for task %s", selected.ID)
	}
	return func(string) (*sandbox.TaskFilesystem, error) { return fs, nil }, nil
}

func (s *RequirementStore) rewritePlanSessionWorktrees(requirementID, oldWT, newWT string) {
	if s == nil || strings.TrimSpace(requirementID) == "" {
		return
	}
	oldWT = strings.TrimSpace(oldWT)
	newWT = strings.TrimSpace(newWT)
	if oldWT == "" || newWT == "" || filepath.Clean(oldWT) == filepath.Clean(newWT) {
		return
	}
	s.mu.RLock()
	ts := s.tasks
	s.mu.RUnlock()
	if ts == nil {
		return
	}
	oldClean := filepath.Clean(oldWT)
	for _, t := range tasksInRequirement(ts, requirementID) {
		if t == nil || !IsPlanSessionTask(t) {
			continue
		}
		if filepath.Clean(t.WorktreePath) != oldClean {
			continue
		}
		_, _ = ts.Update(t.ID, func(x *model.Task) bool {
			if filepath.Clean(x.WorktreePath) != oldClean {
				return false
			}
			x.WorktreePath = newWT
			return true
		})
	}
}
