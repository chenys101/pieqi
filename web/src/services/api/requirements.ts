import { request, requestText } from './client'
import type {
  AcceptanceItem,
  ConfirmResult,
  PlanDraft,
  PlanView,
  ProposedTaskNode,
  Requirement,
  RequirementCleanupResult,
  RequirementGitStatus,
  RequirementMergeResult,
  RequirementMetrics,
  RequirementOutcome,
  RepoPreflight,
  SolutionPreference,
  SuggestOutcome,
} from '@/types/requirement'
import type { TaskDto, TaskGroupDto } from '@/types/api'
import { adaptTask } from './client'
import type { Task } from '@/types/task'

export async function listRequirements(): Promise<Requirement[]> {
  const data = await request<{ requirements: Requirement[] }>('/requirements')
  return data.requirements ?? []
}

export async function getRequirement(id: string): Promise<Requirement> {
  return request<Requirement>(`/requirements/${encodeURIComponent(id)}`)
}

export async function createRequirement(body: {
  title: string
  body?: string
  project_path: string
  acceptance?: Array<{ id: string; text: string; verifiable?: boolean }>
  path?: 's0' | 's1' | 's2'
  workflow_id?: string
  /** 不传 = auto；user_idea 必须同时给 solution_idea，否则后端 400 */
  solution_preference?: SolutionPreference
  solution_idea?: string
  /**
   * 需求级沙箱默认值。仅在用户显式触碰开关时传入（true/false）；
   * 未触碰不传 ⇒ 后端默认 false，不误覆盖已有需求。
   */
  sandbox_enabled?: boolean
}): Promise<Requirement> {
  return request<Requirement>('/requirements', { method: 'POST', body })
}

/** 把孤儿 Task 挂到需求下（ADR-0021 Promote；禁止自动调用）。 */
export async function promoteTaskToRequirement(
  requirementId: string,
  taskId: string,
): Promise<Task> {
  const dto = await request<TaskDto>(
    `/requirements/${encodeURIComponent(requirementId)}/promote`,
    { method: 'POST', body: { task_id: taskId } },
  )
  return adaptTask(dto)
}

export async function patchRequirement(
  id: string,
  body: {
    workflow_id?: string
    path?: 's0' | 's1' | 's2'
    title?: string
    body?: string
    integration_branch?: string
    acceptance?: AcceptanceItem[]
    /** 仅在用户显式切换开关时传入；未触碰不传 ⇒ 不覆盖已有默认值 */
    sandbox_enabled?: boolean
  },
): Promise<Requirement> {
  return request<Requirement>(`/requirements/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body,
  })
}

export async function getRequirementOutcome(id: string): Promise<RequirementOutcome> {
  return request<RequirementOutcome>(`/requirements/${encodeURIComponent(id)}/outcome`)
}

export async function confirmRequirement(
  id: string,
  nodes?: ProposedTaskNode[],
  opts?: { replace?: boolean; force?: boolean },
): Promise<ConfirmResult> {
  const body: { nodes?: ProposedTaskNode[]; replace?: boolean; force?: boolean } = {}
  if (nodes?.length) body.nodes = nodes
  if (opts?.replace) body.replace = true
  if (opts?.force) body.force = true
  return request<ConfirmResult>(`/requirements/${encodeURIComponent(id)}/confirm`, {
    method: 'POST',
    body,
  })
}

export async function getProposal(id: string): Promise<{
  id: string
  requirement_id: string
  nodes: ProposedTaskNode[]
  created_at: string
} | null> {
  try {
    return await request(`/requirements/${encodeURIComponent(id)}/proposal`)
  } catch {
    return null
  }
}

/** 详情页轮询：proposal | blocked | none。 */
export async function getSuggestOutcome(id: string): Promise<SuggestOutcome> {
  return request<SuggestOutcome>(`/requirements/${encodeURIComponent(id)}/suggest-outcome`)
}

/** 启动 agent 拆分；完成后看 getSuggestOutcome。无 branch 时抛 ApiError 409 + code。 */
export async function suggestSplit(
  id: string,
  opts?: { agent?: string; model?: string },
): Promise<{ task: { id: string; status: string }; message?: string }> {
  const body: { agent?: string; model?: string } = {}
  if (opts?.agent) body.agent = opts.agent
  if (opts?.model) body.model = opts.model
  return request(`/requirements/${encodeURIComponent(id)}/suggest`, {
    method: 'POST',
    body,
  })
}

/** 清 proposal + block。 */
export async function discardProposal(id: string): Promise<void> {
  await request(`/requirements/${encodeURIComponent(id)}/suggest-outcome`, { method: 'DELETE' })
}

/**
 * 让 Agent 起草验收标准（AC）。
 *
 * 零 AC 时拆分被后端 fail-closed 拦住，自动链路只跑一次；这里是人工再点的入口。
 * 起草完成后 AC 会写回需求（source=agent），并自动重跑拆分。
 */
export async function draftAcceptance(
  id: string,
  opts?: { agent?: string; model?: string },
): Promise<{ task: { id: string; status: string }; message?: string }> {
  const body: { agent?: string; model?: string } = {}
  if (opts?.agent) body.agent = opts.agent
  if (opts?.model) body.model = opts.model
  return request(`/requirements/${encodeURIComponent(id)}/acceptance/draft`, {
    method: 'POST',
    body,
  })
}

export async function expandRequirement(
  id: string,
  nodes: ProposedTaskNode[],
): Promise<ConfirmResult> {
  return request<ConfirmResult>(`/requirements/${encodeURIComponent(id)}/expand`, {
    method: 'POST',
    body: { nodes },
  })
}

export async function markRequirementDone(id: string): Promise<Requirement> {
  return request<Requirement>(`/requirements/${encodeURIComponent(id)}/done`, { method: 'POST' })
}

export async function openIssue(
  requirementId: string,
  body: {
    title: string
    detail?: string
    severity?: string
    covers_ac?: string[]
  },
): Promise<{ requirement: Requirement; issue: { id: string }; fix_task?: { id: string } }> {
  return request(`/requirements/${encodeURIComponent(requirementId)}/issues`, {
    method: 'POST',
    body,
  })
}

export async function confirmIssueFix(issueId: string) {
  return request(`/issues/${encodeURIComponent(issueId)}/confirm-fix`, { method: 'POST' })
}

export async function resolveIssue(issueId: string): Promise<Requirement> {
  return request<Requirement>(`/issues/${encodeURIComponent(issueId)}/resolve`, { method: 'POST' })
}

export async function humanVerifyAC(
  requirementId: string,
  acId: string,
  pass: boolean,
  detail?: string,
) {
  return request(
    `/requirements/${encodeURIComponent(requirementId)}/acceptance/${encodeURIComponent(acId)}/verify`,
    { method: 'POST', body: { pass, detail: detail ?? '' } },
  )
}

/**
 * 批量人验：一次写多条结论，事件只留一行汇总。
 *
 * 逐条调 humanVerifyAC 也能跑通，但 30 条就是 30 次 Update + 30 条事件，
 * 真事件会被挤没，而且人得点 30 次。
 */
export async function batchHumanVerifyAC(
  requirementId: string,
  items: Array<{ ac: string; pass: boolean; detail?: string }>,
): Promise<{ requirement: Requirement; verified: number }> {
  return request(`/requirements/${encodeURIComponent(requirementId)}/acceptance/verify`, {
    method: 'POST',
    body: { items },
  })
}

/** 交付段的 git 状态（只读）：分支是否存在、是否已合入、领先/落后、工作区脏不脏。 */
export async function getRequirementGit(id: string): Promise<RequirementGitStatus> {
  return request<RequirementGitStatus>(`/requirements/${encodeURIComponent(id)}/git`)
}

/**
 * 把需求分支合入基线（--no-ff）。
 *
 * 409 不是接口坏了：工作区脏 / 不在基线 / 合并冲突都会走到这里，
 * 原因在 `body.result.message`（冲突文件在 `body.result.conflicts`）。
 */
export async function mergeRequirementBranch(
  id: string,
  opts?: { cleanup?: boolean },
): Promise<{
  result: RequirementMergeResult
  git: RequirementGitStatus
  requirement?: Requirement
  cleanup?: RequirementCleanupResult
}> {
  return request(`/requirements/${encodeURIComponent(id)}/git/merge`, {
    method: 'POST',
    body: { cleanup: !!opts?.cleanup },
  })
}

/** 回收 worktree / 分支；dryRun 缺省 true（后端也是这个默认）。 */
export async function cleanupRequirementWorktrees(
  id: string,
  opts?: { dryRun?: boolean },
): Promise<{ result: RequirementCleanupResult; requirement: Requirement }> {
  return request(`/requirements/${encodeURIComponent(id)}/cleanup`, {
    method: 'POST',
    body: { dry_run: opts?.dryRun ?? true },
  })
}

export async function getRequirementMetrics(id: string): Promise<RequirementMetrics> {
  return request<RequirementMetrics>(`/requirements/${encodeURIComponent(id)}/metrics`)
}

/** 含 planned；服务端按 requirement_id 过滤（勿拉全库再筛）。 */
export async function listTasksForRequirement(requirementId: string): Promise<Task[]> {
  const q = new URLSearchParams({
    include_planned: '1',
    requirement_id: requirementId,
  })
  const data = await request<{ projects: TaskGroupDto[] }>(`/tasks?${q}`)
  const out: Task[] = []
  for (const g of data.projects ?? []) {
    for (const t of g.tasks ?? []) {
      out.push(adaptTask(t as TaskDto))
    }
  }
  return out
}

/** Plan Engineering（ADR-0023） */
export async function getRequirementPlan(id: string): Promise<PlanView> {
  return request<PlanView>(`/requirements/${encodeURIComponent(id)}/plan`)
}

/** tasks.md → draft 的同步结果（后端 core.PlanSyncResult 的镜像，别另立口径） */
export type PlanDocSync = {
  /** none=文档没变或没有 tasks.md；created=第一次生成；updated=文档变了、结构已更新 */
  applied: 'none' | 'created' | 'updated'
  nodes: number
  tickets: number
  /** 文档说的角色被人工角色顶掉的节点（真正发生分歧的那些） */
  kept_roles?: string[] | null
  /** 文档里已经没有、被一并删掉的旧节点 */
  dropped?: string[] | null
  stage?: string
  /** 四章是否全齐（tasks.md 存在是同步的前提，两者不是一回事） */
  docs_ready: boolean
  /** 解析失败的原因。这是状态不是异常：界面红横幅常驻，等文档改好再同步 */
  parse_error?: string
  blockers?: string[] | null
  draft?: PlanDraft | null
}

/**
 * 把 tasks.md 同步进 PlanDraft（幂等）。
 *
 * 不派活：角色要人过一眼，物化与启动仍走「确认并开始」。
 * 因为幂等（文档没变就什么都不写），前端可以放心在「四章齐 && 还没节点」时反复调。
 */
export async function syncPlanDocs(id: string): Promise<PlanDocSync> {
  return request<PlanDocSync>(`/requirements/${encodeURIComponent(id)}/plan/sync-docs`, {
    method: 'POST',
    body: {},
  })
}

export async function savePlanDraft(
  id: string,
  draft: Partial<PlanDraft> & {
    stage?: string
    nodes?: PlanDraft['nodes']
    assertions?: PlanDraft['assertions']
  },
): Promise<{ draft: PlanDraft; publish_blocked?: string[] }> {
  return request(`/requirements/${encodeURIComponent(id)}/plan/draft`, {
    method: 'PUT',
    body: draft,
  })
}

/** 「确认并开始」的一步结果（publish / materialize / assign_agent / start）。 */
export interface PlanStartStep {
  key: string
  label: string
  ok: boolean
  skipped?: boolean
  detail?: string
}

export interface PlanStartResult {
  revision?: unknown
  materialize?: ConfirmResult
  steps: PlanStartStep[]
  started?: number
  tasks?: unknown[]
  already_started?: boolean
}

/**
 * 「确认并开始」的唯一入口：发布（节点没变则沿用）→ 物化 → 补 agent → 启动。
 *
 * 为什么要一个端点：这四步原来散在四个调用点，任何一步静默失败，界面看上去都是
 * 「点了没反应」。现在逐步回报，卡在哪一步能从 steps 里直接看到。
 * 失败时 ApiError.body.steps 里同样带已完成的步骤。
 */
/**
 * 重跑仓库体检（建需求时自动跑过一次）。
 *
 * 建需求之后仓库状态可能变了：基线提交了，或者反过来多了一堆未跟踪产物。
 * 结果写回需求，界面刷新即可看到。
 */
export async function rerunPreflight(
  id: string,
): Promise<{ preflight: RepoPreflight; requirement: unknown }> {
  return request(`/requirements/${encodeURIComponent(id)}/preflight`, { method: 'GET' })
}

export async function startPlan(
  id: string,
  opts?: { force?: boolean; actor?: string },
): Promise<PlanStartResult> {
  const q = new URLSearchParams()
  if (opts?.force) q.set('force', '1')
  const qs = q.toString()
  return request<PlanStartResult>(
    `/requirements/${encodeURIComponent(id)}/plan/start${qs ? `?${qs}` : ''}`,
    { method: 'POST', body: { actor: opts?.actor ?? '', force: !!opts?.force } },
  )
}

export async function publishPlan(
  id: string,
  opts?: { materialize?: boolean; force?: boolean; actor?: string },
): Promise<{ revision: unknown; materialize?: ConfirmResult }> {
  const q = new URLSearchParams()
  if (opts?.materialize) q.set('materialize', '1')
  if (opts?.force) q.set('force', '1')
  const qs = q.toString()
  return request(`/requirements/${encodeURIComponent(id)}/plan/publish${qs ? `?${qs}` : ''}`, {
    method: 'POST',
    body: {
      actor: opts?.actor ?? '',
      materialize: !!opts?.materialize,
      force: !!opts?.force,
    },
  })
}

// ---------------------------------------------------------------- 规划会话 + 四份文档

/** 一份规划文档的落盘状态（不存在也是合法状态）。 */
export interface PlanDoc {
  name: string
  rel_path: string
  abs_path: string
  exists: boolean
  bytes?: number
  lines?: number
  updated_at?: string
  excerpt?: string
  error?: string
}

export interface PlanDocsResult {
  dir: string
  docs: PlanDoc[]
  generated: number
  total: number
}

/**
 * 打开这条需求的规划会话（主会话）。
 *
 * 后端建或复用 `[plan]` 会话，所以连点不会建出两条。
 * `resumed=true` 表示复用的是**已结束**的旧会话（比如上次配额耗尽跑失败的那条）：
 * 后端已经替我们续问了一句「现在进第 N 章」，界面据此给个不同的提示，
 * 否则用户会以为「上次失败的会话又被点开了、什么都没发生」。
 */
export async function ensurePlanSession(
  id: string,
  opts?: { agent?: string; model?: string },
): Promise<{ task: Task; resumed: boolean }> {
  const body: { agent?: string; model?: string } = {}
  if (opts?.agent) body.agent = opts.agent
  if (opts?.model) body.model = opts.model
  const data = await request<{ task: TaskDto; resumed?: boolean }>(
    `/requirements/${encodeURIComponent(id)}/session`,
    { method: 'POST', body },
  )
  return { task: adaptTask(data.task), resumed: !!data.resumed }
}

/** 四份规划文档的落盘状态。 */
export async function getPlanDocs(id: string): Promise<PlanDocsResult> {
  return request<PlanDocsResult>(`/requirements/${encodeURIComponent(id)}/docs`)
}

/** 从 requirement.md 导入 AC 的结果。 */
export interface AcImportResult {
  added: number
  updated: number
  unchanged: number
  removed: number
  total: number
  /** 库里有、文档里没有的 id（prune=false 时不会删，交给人决定） */
  orphans?: string[]
  /** 文档里没有挂 UseCase 的 AC */
  no_uc?: string[]
}

/**
 * 把 requirement.md 里的 `AC-n.m` 合并进系统 AC 列表。
 *
 * 不走整表 PATCH：那条路会把 Deferred / 人验结论 / 证据一起覆盖掉，
 * 而这些都是验收期产生的事实。这里只更新「文本 + 所属 UC」两列。
 */
export async function importAcceptanceFromDoc(
  id: string,
  opts?: { prune?: boolean },
): Promise<AcImportResult> {
  const data = await request<{ result: AcImportResult }>(
    `/requirements/${encodeURIComponent(id)}/acceptance/import`,
    { method: 'POST', body: { prune: !!opts?.prune } },
  )
  return data.result
}

/** 读一份文档全文（markdown 原文）。 */
export async function getPlanDoc(id: string, name: string): Promise<string> {
  return requestText(
    `/requirements/${encodeURIComponent(id)}/docs/${encodeURIComponent(name)}`,
  )
}
