package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"
)

const (
	reqContextMarker       = "需求上下文"
	reqContextMarkerLegacy = "pieqi 需求上下文" // 旧票幂等
)

func promptHasReqContext(prompt string) bool {
	return strings.Contains(prompt, "## "+reqContextMarker) ||
		strings.Contains(prompt, reqContextMarkerLegacy)
}

// IntegrationBranchName 需求分支名（合入目标）：feature/<年月日>/<id前8位>。
//
// 命名规范：feature/<年月日>/<小写·短横线>，例如 feature/20261127/bot-create-flow。
// 中间那段日期是分支开出来的日子：同名 slug 隔天不会撞在一起（天天建同名需求是常态），
// 也能一眼看出这条分支放了多久。
// 系统兜底只能拿到 id，所以末段用 id8 —— 前缀一致，环境里一眼能看出是需求分支。
func IntegrationBranchName(requirementID string) string {
	id := strings.ReplaceAll(strings.TrimSpace(requirementID), "-", "")
	if len(id) > 8 {
		id = id[:8]
	}
	if id == "" {
		id = "unknown"
	}
	return "feature/" + time.Now().Format("20060102") + "/" + strings.ToLower(id)
}

// EnsureIntegrationBranch 若分支不存在则从仓库默认基线（resolveBaseRef）拉出。
// 已存在则原样返回。不切换当前工作区检出。
func EnsureIntegrationBranch(ctx context.Context, repoPath, branch string) error {
	branch = strings.TrimSpace(branch)
	if repoPath == "" || branch == "" {
		return fmt.Errorf("repo path and branch required")
	}
	if !validLocalBranchName(branch) {
		return fmt.Errorf("invalid integration branch name: %q", branch)
	}
	if localBranchRefExists(ctx, repoPath, branch) {
		return nil
	}
	base, err := resolveBaseRef(ctx, repoPath)
	if err != nil {
		return fmt.Errorf("resolve base for integration branch: %w", err)
	}
	out, err := runGit(ctx, repoPath, "branch", branch, base)
	if err != nil {
		return fmt.Errorf("git branch %s from %s: %w\n%s", branch, base, err, out)
	}
	return nil
}

// FormatRequirementExecContext 实现/test 票开跑时追加的需求上下文（含需求分支）。
func FormatRequirementExecContext(r *model.Requirement, task *model.Task) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## ")
	b.WriteString(reqContextMarker)
	b.WriteString("\n")
	b.WriteString("- 需求 id：")
	b.WriteString(r.ID)
	b.WriteString("\n- 标题：")
	b.WriteString(r.Title)
	b.WriteString("\n")
	if br := strings.TrimSpace(r.IntegrationBranch); br != "" {
		b.WriteString("- **需求分支（合入目标）**：`")
		b.WriteString(br)
		b.WriteString("`\n")
		b.WriteString("  - worktree 已基于该分支创建；本票完成后请 merge 回此分支，不要直接推 main。\n")
	} else {
		b.WriteString("- 需求分支：尚未登记（异常）；合入目标请向用户确认。\n")
	}
	if task != nil && len(task.CoversAC) > 0 {
		b.WriteString("- 本票 covers_ac：")
		b.WriteString(strings.Join(task.CoversAC, ", "))
		b.WriteString("\n")
	}
	if len(r.Acceptance) > 0 {
		b.WriteString("- 验收 AC：\n")
		for _, ac := range r.Acceptance {
			if ac.Deferred {
				continue
			}
			b.WriteString("  - ")
			b.WriteString(ac.ID)
			b.WriteString(": ")
			b.WriteString(ac.Text)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// AppendRequirementContext 若尚未注入则追加需求上下文。
func AppendRequirementContext(prompt, ctxBlock string) string {
	prompt = strings.TrimRight(prompt, " \t\n")
	ctxBlock = strings.TrimSpace(ctxBlock)
	if ctxBlock == "" {
		return prompt
	}
	if promptHasReqContext(prompt) {
		return prompt
	}
	return prompt + "\n" + ctxBlock
}
