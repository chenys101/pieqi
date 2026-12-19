/** Collaboration Plane 前端类型（ADR-0021）。 */

export type RequirementStatus = 'draft' | 'active' | 'testing' | 'done' | 'cancelled'

export type IssueSeverity = 'blocker' | 'major' | 'minor'
export type IssueStatus = 'open' | 'fixing' | 'resolved'
export type ACState = 'pending' | 'green' | 'red' | 'deferred'

export type ExecutionPath = 's0' | 's1' | 's2'

/**
 * 「实现方式你现在有想法吗」的三种答案。
 * 这是**用户态度**，不是方案数量 —— 方案数由 Solution 章的调研结果决定，不进需求字段。
 */
export type SolutionPreference = 'auto' | 'user_idea' | 'force_compare'

export interface AcceptanceItem {
  id: string
  text: string
  /** 属于哪个 UserCase（`UC-1 导出对账单`）；旧需求没有这个字段 */
  usecase?: string
  verifiable?: boolean
  deferred?: boolean
  human_result?: string
  evidence_ref?: string
  /** 谁写的：human | agent（Agent 起草的草案，等人过一眼）。 */
  source?: string
}

export interface Issue {
  id: string
  title: string
  detail?: string
  severity: IssueSeverity
  covers_ac?: string[]
  source_task_id?: string
  status: IssueStatus
  fix_task_id?: string
  reverify_task_id?: string
  created_at: string
  updated_at: string
}

export interface Requirement {
  id: string
  title: string
  body?: string
  project_id?: string
  project_path: string
  /** 需求分支（合入目标）：规范 feature/<年月日>/<小写·短横线>，未填时后端生成 feature/<年月日>/<id8> */
  integration_branch?: string
  /**
   * 建需求时「实现方式你有想法吗」的答案。记的是用户脑子里的状态，不是系统里有几条路：
   * auto 没想过（默认）/ user_idea 已有想法 / force_compare 没想法但要对比。
   */
  solution_preference?: SolutionPreference
  /** user_idea 下的用户原话；其余两态为空 */
  solution_idea?: string
  /** s0 | s1 | s2 */
  path?: ExecutionPath
  workflow_id?: string
  workflow_version?: string
  /**
   * 需求级沙箱默认值（默认 false；旧数据缺省即 false）。
   * 只影响之后启动/物化的需求任务，不改变已创建任务；开启后需求任务强制独立 worktree。
   * 任务在创建/物化时快照到 SandboxMode / SandboxLayout。
   */
  sandbox_enabled?: boolean
  status: RequirementStatus
  acceptance?: AcceptanceItem[]
  /**
   * 自动起草 AC 已用次数。后端上限 1（防「起草→仍零 AC→再起草」自喂循环），
   * 用完之后界面只留人工触发的按钮。
   */
  acceptance_draft_tries?: number
  /** 事件流：接口只在详情里下发，列表接口不带 */
  events?: RequirementEvent[]
  issues?: Issue[]
  graph_version: number
  /** 建需求时对目标仓库的体检结果（未跟踪 / 无提交 / 脏工作区）。null = 旧需求没查过。 */
  preflight?: RepoPreflight
  created_at: string
  updated_at: string
}

/**
 * 仓库体检（P0-4）。
 *
 * 为什么挂在需求上：sta 那轮跑到合并才发现「代码全 untracked、仓库只有一个 README 提交」，
 * 7 张票 15000 行白做。这类问题在建需求时一句话就能查出来，界面必须让人看到。
 */
export interface RepoPreflight {
  project_path: string
  branch?: string
  checked_at: string
  /** 无 blocker（warn 仍可能就绪：带病能推进） */
  ready: boolean
  checks?: RepoCheck[]
}

export interface RepoCheck {
  key: 'is_repo' | 'has_commit' | 'untracked' | 'dirty' | 'remote' | string
  label: string
  ok: boolean
  level: 'blocker' | 'warn' | string
  detail?: string
}

/** 需求事件类型（append-only 事实源） */
export type RequirementEventType = 'created' | 'status' | 'plan' | 'confirm' | 'issue' | string

/**
 * 需求事件。
 *
 * 这是「这条需求发生过什么」的唯一事实源：拆分会话起/停、AC 起草、规划发布、
 * 人工验收都记在这里，且**不随会话任务删除而消失**。自动推进页的「规划记录」
 * 就是把它按发生顺序渲染出来，而不是另编一段综述。
 */
export interface RequirementEvent {
  seq: number
  type: RequirementEventType
  text?: string
  /** 结构化快照（提案 / block / issue 的 JSON），展示层不解析 */
  payload?: string
  at: string
}

export interface ACOutcome {
  id: string
  text: string
  state: ACState
  open_issue_ids?: string[]
  covering_tasks?: string[]
  has_evidence?: boolean
}

export interface RequirementOutcome {
  requirement_id: string
  status: string
  acceptance: ACOutcome[]
  open_issues?: Issue[]
  can_mark_done: boolean
  missing_evidence?: string[]
}

/** 需求分支相对基线的只读快照（交付段）。 */
export interface RequirementGitStatus {
  repo_path: string
  branch: string
  base: string
  integration_branch: string
  branch_exists: boolean
  base_exists: boolean
  merged: boolean
  ahead: number
  behind: number
  on_base: boolean
  dirty: boolean
  dirty_files: number
  untracked: number
  worktrees: number
  note?: string
  error?: string
}

export interface RequirementMergeResult {
  merged: boolean
  already_merged: boolean
  base: string
  branch: string
  commit?: string
  conflicts?: string[]
  message?: string
}

export interface RequirementCleanupItem {
  task_id: string
  title?: string
  status?: string
  worktree?: string
  branch?: string
  /** removed | would_remove | skipped */
  action: string
  reason?: string
}

export interface RequirementCleanupResult {
  dry_run: boolean
  items: RequirementCleanupItem[]
  removed: number
  skipped: number
  freed_bytes: number
  integration_branch?: string
}

export interface RequirementMetrics {
  requirement_id: string
  status: string
  duration_sec: number
  tickets: number
  approvals: number
  human_verifies: number
  retries: number
  acceptance_total: number
  with_evidence: number
  evidence_coverage: number
  manual_fixes: number
  failed_tickets: number
}

export interface ProposedTaskNode {
  temp_id: string
  title?: string
  prompt: string
  /** design | frontend | backend | test | review | fix | other */
  role?: string
  skills?: string[]
  /** planned 可空；启动前必填 */
  agent?: string
  /** 空 = agent 默认模型 */
  model?: string
  covers_ac?: string[]
  depends_on?: string[]
}

export type SuggestOutcomeKind = 'none' | 'proposal' | 'blocked'

export interface SplitBlock {
  id: string
  requirement_id: string
  summary: string
  reasons?: string[]
  questions?: string[]
  missing?: string[]
  created_at: string
}

export interface SplitProposal {
  id: string
  requirement_id: string
  nodes: ProposedTaskNode[]
  created_at: string
}

export interface SuggestOutcome {
  kind: SuggestOutcomeKind
  proposal?: SplitProposal
  block?: SplitBlock
}

export interface ConfirmResult {
  requirement: Requirement
  tasks: Array<{ id: string; title?: string; status: string; prompt: string }>
  /** 覆盖确认时被废弃的旧工作任务数 */
  abandoned?: number
}

/** Plan Engineering（ADR-0023） */
export type PlanAssertionKind = 'decision' | 'system_fact' | 'assumption' | 'open_question'

export interface PlanAssertion {
  id: string
  kind: PlanAssertionKind | string
  text: string
  evidence_ref?: string
  accepted_risk?: boolean
  accepted_by?: string
  blocks_publish: boolean
}

/**
 * 执行节点内的一张票（SSDD Split 章的「多票合成一个节点」）。
 *
 * 票不各自成节点：一次执行 / 一个 PR 往往覆盖几张相互咬合的票，拆开反而要
 * 反复重建上下文。票保留自己的 covers_ac 与验法，验收时才能按票核。
 */
export interface PlanTicket {
  id: string
  title?: string
  /** 涉及面（包 / 文件 / 配置） */
  scope?: string
  covers_ac?: string[]
  /** 验法原文（命令 / 观察点 / 人验步骤），不是枚举 */
  verify?: string
  /** 依赖的其他票 id */
  depends_on?: string[]
}

export interface PlanNodeRevision {
  node_id: string
  title: string
  role?: string
  /**
   * 角色来源：`doc` 从 tasks.md 解析/推断，`manual` 是人在界面上改的。
   *
   * 文档 → draft 的同步靠它决定能不能覆盖角色：manual 的永远留着。
   * 只比值相等判不出来 —— 文档自己改了角色也会「不一致」，两边会长歪。
   */
  role_source?: 'doc' | 'manual'
  prompt?: string
  /** 这个节点里包含的票；空 = 老数据（一节点一票） */
  tickets?: PlanTicket[]
  covers_ac?: string[]
  depends_on_nodes?: string[]
  agent?: string
  model?: string
  /** 本票的验收方式；空 = 未声明（自检第 3 项查它） */
  verify?: string
}

export interface PlanDraft {
  requirement_id?: string
  stage: string
  assertions?: PlanAssertion[]
  nodes?: PlanNodeRevision[]
  updated_at?: string
}

export interface PlanRevision {
  id: string
  requirement_id: string
  revision: number
  nodes: PlanNodeRevision[]
  assertions?: PlanAssertion[]
  published_at: string
  published_by?: string
  immutable: boolean
}

export interface ExecutionPin {
  requirement_id: string
  plan_revision_id: string
  pinned_at: string
}

export interface PlanView {
  draft: PlanDraft
  execution_pin?: ExecutionPin | null
  revisions?: PlanRevision[]
  /** Go 的 nil slice 会序列化成 null：没有阻断时字段存在但值为 null，不是缺失 */
  publish_blocked?: string[] | null
}
