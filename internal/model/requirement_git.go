package model

// RequirementGitStatus 需求分支相对基线的只读快照。
//
// 为什么要这个：交付页原来只给一段固定命令（`git checkout main && git merge ...`），
// 不知道分支是否已被删除、是否已经合过、工作区能不能合 —— 需求都关单了还在劝人再合一次。
// 状态是事实，命令是建议；先给事实，再按事实给动作。
type RequirementGitStatus struct {
	RepoPath string `json:"repo_path"`
	// Branch 当前检出的分支（detached 时为 "HEAD"）。
	Branch string `json:"branch"`
	// Base 解析出的基线分支：origin/HEAD → main → master → 当前分支。
	// 合并目标就是这个，不是硬编码的 main（业务仓大量是 master）。
	Base string `json:"base"`
	// IntegrationBranch 需求分支（合入来源）。
	IntegrationBranch string `json:"integration_branch"`
	BranchExists      bool   `json:"branch_exists"`
	BaseExists        bool   `json:"base_exists"`
	// Merged 需求分支的全部提交都已在基线里（`merge-base --is-ancestor`）。
	Merged bool `json:"merged"`
	// Ahead/Behind 需求分支相对基线的领先 / 落后提交数。
	Ahead  int `json:"ahead"`
	Behind int `json:"behind"`
	// OnBase 当前是否就站在基线上（不在的话合并不该替人切分支）。
	OnBase bool `json:"on_base"`
	// Dirty 工作区有未提交改动（含未跟踪文件以外的已跟踪改动；未跟踪单列）。
	Dirty      bool `json:"dirty"`
	DirtyFiles int  `json:"dirty_files"`
	Untracked  int  `json:"untracked"`
	// Worktrees 该仓库登记在案的 worktree 数（含主工作区）。
	Worktrees int `json:"worktrees"`
	// Note 给人看的一句话结论（不参与任何判定）。
	Note string `json:"note,omitempty"`
	// Error 仓库不可用（不是 git 仓库 / 命令超时）时的原因。
	Error string `json:"error,omitempty"`
}

// RequirementMergeResult 一次「合入基线」的结果。
//
// 冲突不是错误：是仓库的真实状态。返回 Conflicts 让界面原样列出来，
// 而不是把 git 的原始输出糊在一行 error 里。
type RequirementMergeResult struct {
	Merged        bool     `json:"merged"`
	AlreadyMerged bool     `json:"already_merged"`
	Base          string   `json:"base"`
	Branch        string   `json:"branch"`
	Commit        string   `json:"commit,omitempty"`
	Conflicts     []string `json:"conflicts,omitempty"`
	// Message 为什么没合（不在基线 / 工作区脏 / 分支不存在）；Merged 时空。
	Message string `json:"message,omitempty"`
}

// RequirementCleanupItem 一个任务的 worktree / 分支回收结论。
type RequirementCleanupItem struct {
	TaskID   string `json:"task_id"`
	Title    string `json:"title,omitempty"`
	Status   string `json:"status,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Branch   string `json:"branch,omitempty"`
	// Action removed | would_remove | skipped | absent
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
}

// RequirementCleanupResult 回收结果（dry_run 时只有 would_remove，不动物理文件）。
type RequirementCleanupResult struct {
	DryRun      bool                    `json:"dry_run"`
	Items       []RequirementCleanupItem `json:"items"`
	Removed     int                     `json:"removed"`
	Skipped     int                     `json:"skipped"`
	FreedBytes  int64                   `json:"freed_bytes"`
	Integration string                  `json:"integration_branch,omitempty"`
}

// RequirementMetrics 一条需求的执行度量（复盘用，不参与门禁）。
//
// 五个数对应复盘里「怎么知道更好了」：跑多久、人被打扰几次、重试几次、
// 首次交付就有多少 AC 有证据、合并前人补了几次。
type RequirementMetrics struct {
	RequirementID string `json:"requirement_id"`
	Status        string `json:"status"`
	// DurationSec 创建到收尾（done/cancelled 用 updated_at，其余用 now）。
	DurationSec int64 `json:"duration_sec"`
	// Tickets 物化出的工作票数（不含 [plan]/[split]/[ac] 元任务）。
	Tickets int `json:"tickets"`
	// Approvals 审批介入次数（任务 Interventions 里 kind=approve/deny）。
	Approvals int `json:"approvals"`
	// HumanVerifies 人验次数（按需求事件 human verify 计数）。
	HumanVerifies int `json:"human_verifies"`
	// Retries 重投次数：task.Attempt > 1 的增量之和 + 重开票数。
	Retries int `json:"retries"`
	// AcceptanceTotal / WithEvidence 首次（当前）证据覆盖。
	AcceptanceTotal int `json:"acceptance_total"`
	WithEvidence    int `json:"with_evidence"`
	// EvidenceCoverage 0~1。
	EvidenceCoverage float64 `json:"evidence_coverage"`
	// ManualFixes 人工开的 Issue 数（验收不过自动开的也算，按来源标注）。
	ManualFixes int `json:"manual_fixes"`
	// FailedTickets 失败过的票数。
	FailedTickets int `json:"failed_tickets"`
}
