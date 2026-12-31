package model

import "time"

// RequirementStatus 需求生命周期（ADR-0021 长路径）。
type RequirementStatus string

const (
	RequirementDraft     RequirementStatus = "draft"
	RequirementActive    RequirementStatus = "active"  // 已有确认过的图，执行中
	RequirementTesting   RequirementStatus = "testing" // 执行票全终态、等人验收（非终态）
	RequirementDone      RequirementStatus = "done"
	RequirementCancelled RequirementStatus = "cancelled"
)

// TaskRole 需求图上的任务角色提示（选 agent / skills；非独立聚合）。
type TaskRole string

const (
	RoleDesign   TaskRole = "design"
	RoleFrontend TaskRole = "frontend"
	RoleBackend  TaskRole = "backend"
	RoleTest     TaskRole = "test"
	RoleReview   TaskRole = "review"
	RoleFix      TaskRole = "fix"
	RoleOther    TaskRole = "other"
)

// VerifyMode 该 Task 对应 AC 如何验收。
type VerifyMode string

const (
	VerifyAuto   VerifyMode = "auto"
	VerifyHuman  VerifyMode = "human"
	VerifyEither VerifyMode = "either"
)

// ExecutionPath 需求执行路径分级（workflow-execution-efficiency §4）。
type ExecutionPath string

const (
	PathS0 ExecutionPath = "s0" // 短路径 Task（一般不进需求图；若误入则无 pack）
	PathS1 ExecutionPath = "s1" // 轻量 Requirement
	PathS2 ExecutionPath = "s2" // 完整 Collaboration Plane
)

// SolutionPreference 建需求时用户对「实现方式」的态度（C1 三选一）。
//
// 它记的是**用户脑子里有没有东西**，不是「系统里有几条路」：
// 方案数、执行路径这些是 Solution 章的**产物**（写进 design.md），不落库为需求字段。
// 所以这里只有三种态度，没有「路径 A / 路径 B」。
type SolutionPreference string

const (
	// SolutionAuto 没想过，按你的判断来（默认）：agent 按 D6 自己决定要不要给对比。
	SolutionAuto SolutionPreference = "auto"
	// SolutionUserIdea 用户已有想法：Solution 章不出方案卡，直接按 SolutionIdea 拆票。
	SolutionUserIdea SolutionPreference = "user_idea"
	// SolutionForceCompare 用户没想法但要对比：强制给两条路，各自写代价。
	SolutionForceCompare SolutionPreference = "force_compare"
)

// Normalize 空值归 auto —— 历史需求与「用户没碰过这一栏」都是同一件事。
func (p SolutionPreference) Normalize() SolutionPreference {
	switch p {
	case SolutionUserIdea, SolutionForceCompare, SolutionAuto:
		return p
	case "":
		return SolutionAuto
	default:
		return p // 交给 Valid 拒绝，别在这里静默改成合法值
	}
}

// Valid 是否是受支持的取值。
func (p SolutionPreference) Valid() bool {
	switch p {
	case "", SolutionAuto, SolutionUserIdea, SolutionForceCompare:
		return true
	}
	return false
}

// Requirement 协作平面的需求容器（文件夹 + 验收总账）。ADR-0021。
type Requirement struct {
	ID           string             `json:"id"`
	Title        string             `json:"title"`
	Body         string             `json:"body,omitempty"`
	ProjectID    string             `json:"project_id,omitempty"`
	ProjectPath  string             `json:"project_path"` // 显式 cwd；禁止猜仓库
	Status       RequirementStatus  `json:"status"`
	Acceptance   []AcceptanceItem   `json:"acceptance,omitempty"`
	Issues       []Issue            `json:"issues,omitempty"`
	Events       []RequirementEvent `json:"events,omitempty"`
	GraphVersion int                `json:"graph_version"`
	// IntegrationBranch 需求分支（合入目标）：规范 feature/<年月日>/<小写·短横线>；
	// 未手填时系统生成 feature/<年月日>/<id8> 并从默认基线拉出。
	// 各实现/test 票 worktree 以此为 base；合入目标也是它，不是 main。
	IntegrationBranch string `json:"integration_branch,omitempty"`
	// SolutionPreference / SolutionIdea：建需求时那个「实现方式你现在有想法吗」的答案。
	// user_idea 时 SolutionIdea 存用户原话，Solution 章据此不出方案卡、直接拆票；
	// 其余两态 SolutionIdea 为空（用户没描述，不该编一段出来）。
	SolutionPreference SolutionPreference `json:"solution_preference,omitempty"`
	SolutionIdea       string             `json:"solution_idea,omitempty"`
	// Path 执行路径 S0/S1/S2；空 = 历史需求，按 S2 行为兼容。
	Path ExecutionPath `json:"path,omitempty"`
	// AcceptanceDraftTries 自动起草 AC 的已用次数。
	//
	// 防环：拆分被「零 AC」拦下 → 自动起 [ac] 会话起草 → 起草成功再自动重拆。
	// 若这次起草仍写不出可用 AC，重拆还会被同一道门拦住，于是又想起草 —— 没有上限
	// 就是一个自己喂自己的循环，每圈烧一次 Agent 会话。所以只自动跑有限次，之后
	// 停在 blocked 上等人（人随时可以手动点「让 Agent 起草」）。
	AcceptanceDraftTries int `json:"acceptance_draft_tries,omitempty"`
	// WorkflowID / WorkflowVersion 创建时钉死的流程包；跑中不可偷换。
	WorkflowID      string `json:"workflow_id,omitempty"`
	WorkflowVersion string `json:"workflow_version,omitempty"`

	// Plan Engineering（ADR-0023；空 = 未启用 PE）
	PlanDraft     *PlanDraft     `json:"plan_draft,omitempty"`
	PlanRevisions []PlanRevision `json:"plan_revisions,omitempty"`
	ExecutionPin  *ExecutionPin  `json:"execution_pin,omitempty"`
	PlanChanges   []PlanChange   `json:"plan_changes,omitempty"`

	// SandboxEnabled 需求级沙箱默认值（M1-6 字段冻结，默认 false）。
	// 物化时快照到 SandboxMode；已物化但仍在 planned 的票在开关变更与启动前按此值
	// 重算快照（core.SyncPlannedSandboxSnapshots）；已离开 planned 的票不受影响。
	SandboxEnabled bool `json:"sandbox_enabled,omitempty"`

	// Preflight 建需求时对目标仓库的体检结果（untracked 基线、无提交、脏工作区）。
	// 挂在这里而不是只写一条事件：界面要在每次打开时都能看到「带病开工」，
	// 事件流刷过去就找不着了。nil = 旧需求未体检。
	Preflight *RepoPreflight `json:"preflight,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AcceptanceItem 需求上的一条验收标准。
type AcceptanceItem struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	Verifiable bool   `json:"verifiable"`
	Deferred   bool   `json:"deferred,omitempty"`
	// HumanResult 人验结论："" | "pass" | "fail"（verify=human 时写入）。
	HumanResult string `json:"human_result,omitempty"`
	// EvidenceRef 命令 + 退出码 + 摘要/日志路径（agent 写，人可改）。P0 人验 pass 也算证据。
	EvidenceRef string `json:"evidence_ref,omitempty"`
	// EvidenceKind 证据分级（real | adapted | none，空 = 未分级旧数据）。
	//
	// 为什么加：EvidenceRef 非空不等于有证据 —— 演练里 4 条 AC 的字段写的是
	// 「未证 | 规则7 改前红未证（无原始输出）」，判绿只看「字段非空」就全绿了。
	// 分级让「有证据」必须过内容判据，而不是写了个占位符就算数。
	EvidenceKind string `json:"evidence_kind,omitempty"`
	// UseCase 这条 AC 属于哪个用例（`UC-1 导出对账单` 这种「编号 + 名称」）。
	//
	// 为什么要挂来源：AC 是「谁会用到、什么时候触发」的产物。游离的 AC 在验收期
	// 无法判断做得对不对 —— 单看一句话，谁也说不出该在哪个场景验。SSDD 里
	// UserCase 是第 2 章的骨架，AC 只是它下面的叶子。
	//
	// 旧需求没有这个字段（空串）：界面按「票覆盖」降级分组，不假装有归属。
	UseCase string `json:"usecase,omitempty"`

	// Source 谁写的："" / "human" / "agent"。
	//
	// 为什么要记：AC 是「怎样算完成」的判据。Agent 起草的 AC 与人工写下的 AC 混在一个
	// 列表里、没有任何区分，等于把「验收标准是谁定的」这件事悄悄抹掉 —— 门禁照样放行，
	// 但人再也分不清哪几条是自己认过的。
	Source string `json:"source,omitempty"`
}

// AC 来源取值（AcceptanceItem.Source）。
const (
	ACSourceHuman = "human"
	ACSourceAgent = "agent"
)

// 证据分级取值（AcceptanceItem.EvidenceKind）。
//
// real：改前红原始输出 + 改后绿；adapted：人验或环境适配说明；none：未证。
// human 仅在 Outcome 展示时派生（HumanResult=pass），不落盘到条目的 EvidenceKind。
const (
	EvidenceKindReal    = "real"
	EvidenceKindAdapted = "adapted"
	EvidenceKindNone    = "none"
	EvidenceKindHuman   = "human"
)

// IssueSeverity 缺陷严重度；回流分流依据（ADR-0021）。
type IssueSeverity string

const (
	SeverityBlocker IssueSeverity = "blocker"
	SeverityMajor   IssueSeverity = "major"
	SeverityMinor   IssueSeverity = "minor"
)

// IssueStatus 问题单状态。
type IssueStatus string

const (
	IssueOpen     IssueStatus = "open"
	IssueFixing   IssueStatus = "fixing"
	IssueResolved IssueStatus = "resolved"
)

// Issue 结构化缺陷；验证失败 → 再开发只经 Issue。
type Issue struct {
	ID             string        `json:"id"`
	Title          string        `json:"title"`
	Detail         string        `json:"detail,omitempty"`
	Severity       IssueSeverity `json:"severity"`
	CoversAC       []string      `json:"covers_ac,omitempty"`
	SourceTaskID   string        `json:"source_task_id,omitempty"`
	SourceTurn     int           `json:"source_turn,omitempty"`
	CheckID        string        `json:"check_id,omitempty"`
	Status         IssueStatus   `json:"status"`
	FixTaskID      string        `json:"fix_task_id,omitempty"`
	ReverifyTaskID string        `json:"reverify_task_id,omitempty"` // Fix 完成后自动建的重验 Task
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

// ACState 需求 Outcome 上单条 AC 的汇总态。
type ACState string

const (
	ACPending  ACState = "pending"
	ACGreen    ACState = "green"
	ACRed      ACState = "red"
	ACDeferred ACState = "deferred"
)

// ACOutcome 单条 AC 在需求总账上的视图。
type ACOutcome struct {
	ID            string   `json:"id"`
	Text          string   `json:"text"`
	State         ACState  `json:"state"`
	OpenIssueIDs  []string `json:"open_issue_ids,omitempty"`
	CoveringTasks []string `json:"covering_tasks,omitempty"`
	// HasEvidence 人验 pass，或证据分级为 real（「未证」不算）。
	HasEvidence bool `json:"has_evidence,omitempty"`
	// EvidenceKind 证据分级（real | adapted | none | human），供页面展示「凭什么算有证据」。
	EvidenceKind string `json:"evidence_kind,omitempty"`
}

// RequirementOutcome 需求级总账（派生，不单独落盘；ADR-0021 §3.5）。
type RequirementOutcome struct {
	RequirementID string      `json:"requirement_id"`
	Status        string      `json:"status"` // 需求 Status 字面值
	Acceptance    []ACOutcome `json:"acceptance"`
	OpenIssues    []Issue     `json:"open_issues,omitempty"` // open + fixing
	CanMarkDone   bool        `json:"can_mark_done"`
	// MissingEvidence 非 deferred 且无证据的 AC id（票绿 alone 不算）。
	MissingEvidence []string `json:"missing_evidence,omitempty"`
}

// RequirementEventType 需求级审计事件。
type RequirementEventType string

const (
	ReqEventCreated RequirementEventType = "created"
	ReqEventUpdated RequirementEventType = "updated"
	ReqEventConfirm RequirementEventType = "confirm"
	ReqEventExpand  RequirementEventType = "expand"
	ReqEventPromote RequirementEventType = "promote"
	ReqEventIssue   RequirementEventType = "issue"
	ReqEventStatus  RequirementEventType = "status"
	ReqEventPlan    RequirementEventType = "plan"
	// ReqEventRework 人工返工事件（M2）：集成合入后人工修复/返工，payload 记原因与提交。
	ReqEventRework  RequirementEventType = "rework"
)

// RequirementEvent append-only 需求事件（审计 / graph 快照）。
type RequirementEvent struct {
	Seq     int                  `json:"seq"`
	Type    RequirementEventType `json:"type"`
	Text    string               `json:"text,omitempty"`
	Payload string               `json:"payload,omitempty"` // 结构化快照 JSON
	At      time.Time            `json:"at"`
}

// SplitProposal 拆分/展开的短暂结构化草案（ADR-0021）。
// confirm 前不进 Task 表；拒则丢弃；通过则创建 planned Task + 依赖边。
type SplitProposal struct {
	ID            string             `json:"id"`
	RequirementID string             `json:"requirement_id"`
	Nodes         []ProposedTaskNode `json:"nodes"`
	CreatedAt     time.Time          `json:"created_at"`
	// ACGateSkipped 这次提案是否显式绕过了 AC 验法块闸门（skip_ac_gate=true）。
	// 只在内存里；confirm 时提案整份快照进 requirement 事件，于是「绕过几次、绕的
	// 是哪次拆分」可以事后从事件里数出来。默认 false（闸门生效）。
	ACGateSkipped bool `json:"ac_gate_skipped,omitempty"`
}

// SplitBlock 拆分助手判定「需求不够明确、禁止硬拆」时的内存结果（与 SplitProposal 互斥）。
type SplitBlock struct {
	ID            string    `json:"id"`
	RequirementID string    `json:"requirement_id"`
	Summary       string    `json:"summary"`
	Reasons       []string  `json:"reasons,omitempty"`
	Questions     []string  `json:"questions,omitempty"`
	Missing       []string  `json:"missing,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// SuggestOutcomeKind GET suggest-outcome 的 kind。
type SuggestOutcomeKind string

const (
	SuggestOutcomeNone     SuggestOutcomeKind = "none"
	SuggestOutcomeProposal SuggestOutcomeKind = "proposal"
	SuggestOutcomeBlocked  SuggestOutcomeKind = "blocked"
)

// ProposedTaskNode 提案里的一格；DependsOn 引用同提案内其它节点的 TempID。
type ProposedTaskNode struct {
	TempID string   `json:"temp_id"` // 提案内稳定 id，confirm 时映射成真实 Task.ID
	Title  string   `json:"title,omitempty"`
	Prompt string   `json:"prompt"`
	Role   TaskRole `json:"role,omitempty"`
	Skills []string `json:"skills,omitempty"`
	Agent  string   `json:"agent,omitempty"`
	// Model 本票模型（空 = agent 默认）；与 Task.Model 同口径，confirm 时写入 planned Task。
	// planned 阶段允许 Agent/Model 皆空；启动前必须有 Agent。
	Model     string     `json:"model,omitempty"`
	CoversAC  []string   `json:"covers_ac,omitempty"`
	Verify    VerifyMode `json:"verify,omitempty"`
	DependsOn []string   `json:"depends_on,omitempty"` // 同提案 TempID
}
