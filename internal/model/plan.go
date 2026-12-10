package model

import "time"

// Plan Engineering（ADR-0023）。V1 挂 Requirement payload。

const (
	AssertDecision     = "decision"
	AssertSystemFact   = "system_fact"
	AssertAssumption   = "assumption"
	AssertOpenQuestion = "open_question"
)

const (
	PlanStageIntent = "intent"
	// SSDD 四章（2026-11-28 起）：Intent → Requirement → Design → Split。
	// 口径见 docs/notes/ssdd-chapters.md；前端 vm.normalizeStage 把旧值映射过来。
	PlanStageRequirement = "requirement"
	PlanStageDesign      = "design"
	PlanStageSplit       = "split"

	// 旧四阶段名：历史草稿里存的是这几个值，读入时靠 normalizeStage 兼容，别删。
	PlanStageBusiness    = "business"
	PlanStageSystem      = "system"
	PlanStageSolution    = "solution"
	PlanStageEngineering = "engineering"
	PlanStageReview      = "review"
)

type PlanAssertion struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Text          string `json:"text"`
	EvidenceRef   string `json:"evidence_ref,omitempty"`
	AcceptedRisk  bool   `json:"accepted_risk,omitempty"`
	AcceptedBy    string `json:"accepted_by,omitempty"`
	BlocksPublish bool   `json:"blocks_publish"`
}

type NodeRevision struct {
	NodeID string   `json:"node_id"`
	Title  string   `json:"title"`
	Role   TaskRole `json:"role,omitempty"`
	// RoleSource 角色的来源：`doc`（从 tasks.md 节点表解析或推断）/ `manual`（人在界面上改的）。
	//
	// 存在的理由只有一个：tasks.md 会重写（续问、补遗漏），而文档 → draft 的同步必须
	// 分清「这个角色是文档说的，可以跟着文档走」和「这个角色是人定的，文档变了也不能动」。
	// 只比较值是否相等做不到 —— 文档自己改了角色也会表现为「不一致」，两边会长歪。
	RoleSource string `json:"role_source,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	// Tickets 这个执行节点里包含的票（SSDD Split 章的「多票合成一个节点」）。
	//
	// 为什么票不各自成一个节点：一次 agent 执行 / 一个 PR 往往覆盖几张相互咬合的票
	// （同一次改动面、同一套测试夹具），拆成多个执行单位反而要来回重建上下文。
	// 票仍保留自己的 covers_ac 与验法，是为了验收时能按票核 —— 只整节点打包验收，
	// 出了问题没人说得清是哪张票没做到。
	Tickets        []PlanTicket `json:"tickets,omitempty"`
	CoversAC       []string     `json:"covers_ac,omitempty"`
	DependsOnNodes []string     `json:"depends_on_nodes,omitempty"`
	Agent          string       `json:"agent,omitempty"`
	Model          string       `json:"model,omitempty"`
	Verify         VerifyMode   `json:"verify,omitempty"`
}

// 节点角色的来源（NodeRevision.RoleSource）。
//
// 文档 → draft 同步靠它决定「能不能覆盖角色」：doc 的跟着文档走，manual 的永远留着。
const (
	NodeRoleSourceDoc    = "doc"
	NodeRoleSourceManual = "manual"
)

// PlanTicket 执行节点内的一张票（开发 + 它自己的测试）。
//
// 与 ProposedTaskNode 的区别：那个是**独立成任务**的提案（一票一 Task）；这里挂在
// 节点下面，随节点一起执行。两者不要混用 —— 混了就会出现「节点里的票也被物化成任务」，
// 同一个改动被派两遍。
type PlanTicket struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	// Scope 涉及面（包/文件/配置），给执行节点指路用
	Scope string `json:"scope,omitempty"`
	// CoversAC 这张票覆盖的 AC 编号
	CoversAC []string `json:"covers_ac,omitempty"`
	// Verify 验法原文（命令 / 观察点 / 人验步骤）。这里是**文本**，
	// 与 NodeRevision.Verify 的枚举不同：票的验法写的是具体怎么做，不是一个模式值。
	Verify string `json:"verify,omitempty"`
	// DependsOn 依赖的其他票 ID（同一次 tasks.md 内的 TK-n）
	DependsOn []string `json:"depends_on,omitempty"`
}

type PlanDraft struct {
	RequirementID string `json:"requirement_id"`
	Stage         string `json:"stage"`
	// StageDocSHA 上一次成功校验的当前章文档 SHA-256（十六进制）。
	//
	// 幂等用：同一份文档再次收尾（用户追问、agent 复述）不重复推进。
	// 旧记录没有这个字段 → 空串，首次推进时写入；无 SQLite 迁移（payload JSON）。
	StageDocSHA string          `json:"stage_doc_sha,omitempty"`
	Assertions  []PlanAssertion `json:"assertions,omitempty"`
	Nodes       []NodeRevision  `json:"nodes,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type PlanRevision struct {
	ID            string          `json:"id"`
	RequirementID string          `json:"requirement_id"`
	Revision      int             `json:"revision"`
	Nodes         []NodeRevision  `json:"nodes"`
	Assertions    []PlanAssertion `json:"assertions,omitempty"`
	PublishedAt   time.Time       `json:"published_at"`
	PublishedBy   string          `json:"published_by,omitempty"`
	Immutable     bool            `json:"immutable"`
}

type ExecutionPin struct {
	RequirementID  string    `json:"requirement_id"`
	PlanRevisionID string    `json:"plan_revision_id"`
	PinnedAt       time.Time `json:"pinned_at"`
}

type PlanChange struct {
	ID            string    `json:"id"`
	RequirementID string    `json:"requirement_id"`
	Reason        string    `json:"reason"`
	CreatedAt     time.Time `json:"created_at"`
	CreatedBy     string    `json:"created_by,omitempty"`
}
