// PE 自动推进（v5.2）的视图模型：把**真实接口数据**映射成界面需要的结构。
//
// 两条纪律，改这个文件时别破：
//
// 1. **这里不做数据捏造。** 界面上的每个数字都必须能从 Requirement / PlanDraft /
//    Task 里数出来。所以下面凡是「推导」（章节位置、改动点分组）都写了推导依据，
//    而且推导失败时宁可退化成单组/空态，也不补默认值 —— 默认值会让界面上出现
//    一个后端并不存在的数字，用户拿去核对时对不上。
//
// 2. **分组必须与状态筛选自洽。** 文档面里「已定 32」这类标签的数字，必须等于
//    点进去能数出的行数（含折叠行声明的那部分）。上一版这个数对不上过一次，
//    原因是折叠行没有跟着筛选走。

import type {
  ACOutcome,
  AcceptanceItem,
  PlanAssertion,
  PlanDraft,
  PlanNodeRevision,
  PlanTicket,
  Requirement,
  RequirementEvent,
  RequirementGitStatus,
  RequirementOutcome,
} from '@/types/requirement'
import type { Task } from '@/types/task'

// ---------------------------------------------------------------- 章节

export type ChapterKey = 'intent' | 'requirement' | 'design' | 'split'
export type StageKey = ChapterKey | 'publish'

export interface ChapterDef {
  key: ChapterKey
  label: string
  /** 本章落到哪份文档（渲染结果，不是数据源） */
  doc: string
  /** 对应 SDD 的哪一段（SSDD = Intent + SDD + Split） */
  sdd: string
  /** 章抬头右侧的「收敛物」名词 */
  artifact: string
}

export const CHAPTERS: ChapterDef[] = [
  { key: 'intent', label: 'Intent', doc: 'intent.md', sdd: '—（SSDD 新增：对齐诉求）', artifact: '条理解' },
  { key: 'requirement', label: 'Requirement', doc: 'requirement.md', sdd: 'requirement', artifact: '条验收标准' },
  { key: 'design', label: 'Design', doc: 'design.md', sdd: 'design', artifact: '条路径' },
  { key: 'split', label: 'Split', doc: 'tasks.md', sdd: 'task + DAG（SSDD 新增：拆票）', artifact: '张票' },
]

export function chapterDef(key: ChapterKey): ChapterDef {
  return CHAPTERS.find((c) => c.key === key) ?? CHAPTERS[0]
}

/**
 * 后端 `PlanDraft.Stage` 的 6 个常量 → 产品的四章 + 发布。
 *
 * 代码里有 `system` 与 `review`，产品里没有这两章：`system` 并进 Solution
 * （ADR-0023 的 System 段就是方案的系统影响面），`review` 是发布前的机器自检、
 * 不占章。**这是读时映射，不写迁移脚本**（ADR-0023 第 6 条）。
 */
export function normalizeStage(raw: string | undefined): StageKey {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'business':
    case 'requirement':
    case 'usecase':
      return 'requirement'
    case 'system':
    case 'solution':
    case 'design':
      return 'design'
    case 'engineering':
    case 'task':
    case 'split':
      return 'split'
    case 'review':
    case 'publish':
      return 'publish'
    default:
      return 'intent'
  }
}

/** 章在条上的位置（publish = 4） */
export function stageIndex(s: StageKey): number {
  return s === 'publish' ? CHAPTERS.length : CHAPTERS.findIndex((c) => c.key === s)
}

/**
 * 下一章。
 *
 * 到 Split 就停：那一章的推进是「确认票与执行图」（publish + 物化），不是过门。
 * 所以 design → split 给按钮，split / publish 返回 `null`（本页不给）。
 */
export function nextChapter(s: StageKey): ChapterKey | null {
  if (s === 'split' || s === 'publish') return null
  const next = CHAPTERS[stageIndex(s) + 1]
  return next ? next.key : null
}

/**
 * 当前章。`Stage` 目前是自由串、没有推进机制（后端缺口，见 `bes`）。
 *
 * 判据分两种，别混：
 *   · **明确写过 stage**（非空串）→ 就信它。`intent` 也是写过，不能当成「没写」——
 *     否则用户在 Intent 里写第一条断言，章就自己跳到 Business，他刚写的那句立刻
 *     被折进「已过章」里看不见了。
 *   · stage 是空串（agent 只写了内容没写 stage）→ 按已有数据推导：
 *     有 nodes → Split；有 assertions → Requirement；否则 Intent。
 *     为什么敢推：这两样都是真写进去的结构，不是前端猜的。
 */
export function currentStage(draft: PlanDraft | undefined): StageKey {
  if (!draft) return 'intent'
  const raw = (draft.stage ?? '').trim()
  if (raw !== '') return normalizeStage(raw)
  if ((draft.nodes?.length ?? 0) > 0) return 'split'
  if ((draft.assertions?.length ?? 0) > 0) return 'requirement'
  return 'intent'
}

export type StageState = 'done' | 'cur' | 'todo'

export interface StageItem {
  key: StageKey
  label: string
  state: StageState
  /** 小字：轮次 / 待生成 / +自检 */
  note?: string
  /** 窄屏摘要用「第 n/N 章」 */
  index: number
}

export interface StageBarInput {
  stage: StageKey
  /** 每章断言数，用来写「6 条理解」这类收敛物 */
  assertions?: PlanAssertion[]
  nodes?: PlanNodeRevision[]
  /** 执行期票数（有值即进入执行段） */
  tickets?: { total: number; done: number }
  /** 规划期轮次；后端没有 round 字段时为 undefined —— 不编 */
  rounds?: Partial<Record<ChapterKey, number>>
}

/**
 * 阶段条：五格三态（done / cur / todo）。
 *
 * 原型里还有 `rev`（被打回）这一态，需要 stage 回退才有意义；后端 `PlanChange`
 * 只有 Reason（缺口 D8），所以这里不预置这个态 —— 没有数据能触发它。
 */
export function buildStages(input: StageBarInput): StageItem[] {
  const cur = stageIndex(input.stage)
  const items: StageItem[] = CHAPTERS.map((c, i) => {
    let state: StageState = 'todo'
    if (i < cur) state = 'done'
    else if (i === cur) state = 'cur'
    const note = stageNote(c.key, state, input)
    return { key: c.key, label: c.label, state, note, index: i + 1 }
  })

  const exec = input.tickets
  const execState: StageState = exec && exec.total > 0 ? (exec.done >= exec.total ? 'done' : 'cur') : cur >= CHAPTERS.length ? 'cur' : 'todo'
  items.push({
    key: 'publish',
    label: exec && exec.total > 0 ? '执行' : '发布',
    state: execState,
    note: exec && exec.total > 0 ? `${exec.done} / ${exec.total} 完成` : '自检',
    index: CHAPTERS.length + 1,
  })
  return items
}

function stageNote(key: ChapterKey, state: StageState, input: StageBarInput): string | undefined {
  const round = input.rounds?.[key]
  if (state === 'cur' && round) return `第 ${round} 轮`
  if (state === 'todo' && key === 'design') return '方案与验法'
  if (state === 'todo' && key === 'split') return '票与执行图'
  // Split 章的收敛物有两个数：节点数是**执行单位**，票数才是**工作量**。
  // 只报节点（9 个）会把 16 张票说没了 —— 这正是 SSDD 与旧拆分的差别。
  if (key === 'split') {
    const nodes2 = input.nodes ?? []
    const inner = nodes2.reduce((n, x) => n + (x.tickets?.length ?? 0), 0)
    if (inner) return `${nodes2.length} 个节点 · ${inner} 张票`
  }
  const n = countOf(key, input)
  if (n > 0) return `${n} ${chapterDef(key).artifact}`
  return undefined
}

function countOf(key: ChapterKey, input: StageBarInput): number {
  const assertions = input.assertions ?? []
  const nodes = input.nodes ?? []
  if (key === 'intent') return assertions.filter((a) => a.kind === 'decision' || a.kind === 'assumption').length
  if (key === 'requirement') return assertions.filter((a) => a.kind === 'open_question').length
  if (key === 'split') return nodes.length
  return 0
}

// ---------------------------------------------------------------- 断言（四章的收敛物）

/** 「已定」= decision；「按默认」= 未确认的 assumption；「待你定」= open_question */
export type AssertionState = 'decided' | 'defaulted' | 'open'

export function assertionState(a: PlanAssertion): AssertionState {
  if (a.kind === 'open_question') return 'open'
  if (a.kind === 'assumption') return a.accepted_risk ? 'decided' : 'defaulted'
  if (a.kind === 'decision') return 'decided'
  return 'defaulted'
}

export interface AssertionVM {
  id: string
  kind: string
  text: string
  state: AssertionState
  /** 用户替 agent 承担过的风险 / 该条的证据 */
  evidence?: string
  acceptedBy?: string
  /** 会挡住发布（后端 blocks_publish） */
  blocksPublish: boolean
}

export function toAssertions(list: PlanAssertion[] | undefined): AssertionVM[] {
  return (list ?? []).map((a) => ({
    id: a.id,
    kind: a.kind,
    text: a.text,
    state: assertionState(a),
    evidence: a.evidence_ref || undefined,
    acceptedBy: a.accepted_by || undefined,
    blocksPublish: !!a.blocks_publish,
  }))
}

export function openQuestions(list: AssertionVM[]): AssertionVM[] {
  return list.filter((a) => a.state === 'open')
}

// ---------------------------------------------------------------- 验收标准（文档面）

/**
 * AC 的四态。**规划期**用 verifiable / deferred 判，**验收期**叠加 outcome。
 *
 * - `ok`    已定：有验法、没被推迟
 * - `defaulted` 按默认：用户推迟过（deferred）—— agent 先按默认写法填的
 * - `pending`   待你定：没有验法（verifiable=false），谁也没法验收
 * - `bad`   未过：验收期跑出红（outcome.state === 'red'）
 *
 * 注意 `deferred` 在验收语义里是「本期不做验收」，界面上叫「按默认」比
 * 「已推迟」准确 —— 后者听起来像还没处理。
 */
export type AcState = 'ok' | 'defaulted' | 'pending' | 'bad'

/**
 * 证据分级（只用于展示，不参与放行）。
 *
 * 判据是 evidence_ref 的形态，不是“测试跑没跑绿”：
 *   exec  证据里写了可复跑的命令（npx / go test / grep / EXIT= …）
 *   human 只有人写的结论（人验 pass、手点记录、自由文本）
 *   none  没有证据
 *
 * 为什么不改 acHasEvidence：历史 done 需求按“人验 pass 或非空 evidence_ref”判绿，
 * 收紧会让它们当场掉绿；分级只回答“这条证据有多硬”，不改关单闸门。
 */
export type EvidenceGrade = 'exec' | 'human' | 'none'

export function evidenceGrade(evidence: string | undefined): EvidenceGrade {
  const s = (evidence ?? '').trim()
  if (!s) return 'none'
  // 命令类证据：保留原始命令 + 退出码 / 日志路径的写法。
  if (/(^|\s)(npx|node|go\s+test|grep|playwright|vitest|EXIT=|exit\s*0|->\s*exit)\b/i.test(s)) {
    return 'exec'
  }
  return 'human'
}

/**
 * 验证状态（主指标，展示用；不参与放行）。
 *
 * 与证据类型分开：类型回答「用什么验」，状态回答「验到什么程度」。
 * 有命令 ≠ 验过了 —— 命令只证明验法可执行，证明不了改前是红的。
 *
 *   verified  人验记录（人写的结论；executor 是 agent，reviewer 是人）
 *   unproven  有可执行断言，但运行期拿不到「改前失败」的原始输出
 *   blocked   缺验法 / 没有证据
 *
 * 页面**不显示「豁免」**：审计里的「豁免通过」判据是声明表的 `preRed=na`
 * （不回退守门），运行期 acceptance 没有这个字段，页面永远算不出来。
 * 产品页面写 `0 豁免` 是假精确；豁免类要看审计报告
 * （`docs/changes/pieqi-ui/ac-audit-report.md`）。
 *
 * `state === 'defaulted'`（deferred：本期不做验收）不是验证状态，
 * 已单独由 AcState「按默认」表达，这里返回 undefined，不进任何计数。
 *
 * 为什么不在这里判「已验证」的命令分支：改前红的原始输出只存在于审计声明，
 * 运行期数据没有这个字段；宁可记未证，也不把「有命令」冒充「验过了」。
 */
export type VerificationStatus = 'verified' | 'unproven' | 'blocked'

export function verificationStatus(
  row: Pick<AcRowVM, 'verifiable' | 'state' | 'evidenceGrade'>,
): VerificationStatus | undefined {
  if (row.state === 'defaulted') return undefined
  if (!row.verifiable || row.evidenceGrade === 'none') return 'blocked'
  if (row.evidenceGrade === 'human') return 'verified'
  return 'unproven'
}

export interface AcRowVM {
  id: string
  text: string
  /** 属于哪个 UserCase（`UC-1 导出对账单`）；旧需求为空 */
  usecase?: string
  state: AcState
  verifiable: boolean
  /** 覆盖它的票（标题） */
  covering: string[]
  /** 覆盖它的改动点名（文档面分组依据） */
  groups: string[]
  evidence?: string
  /** 证据分级（展示用；不参与 state / 放行） */
  evidenceGrade: EvidenceGrade
  /** 验证状态（展示用；不参与 state / 放行）；deferred 行为 undefined */
  verification?: VerificationStatus
  /** 执行期才有：该条 AC 的验收结论 */
  outcome?: ACOutcome
}

export function acRows(
  req: Requirement | undefined,
  outcome: RequirementOutcome | undefined,
  nodes: PlanNodeRevision[] | undefined,
  tasks: Task[],
  changePoints: ChangePointVM[],
): AcRowVM[] {
  const items: AcceptanceItem[] = req?.acceptance ?? []
  const outById = new Map<string, ACOutcome>()
  for (const o of outcome?.acceptance ?? []) outById.set(o.id, o)
  const cpByNode = new Map<string, string>()
  for (const cp of changePoints) for (const t of cp.tickets) cpByNode.set(t.nodeId, cp.title)

  return items.map((it) => {
    const out = outById.get(it.id)
    const coveringTasks = tasks.filter((t) => (t.coversAC ?? []).includes(it.id))
    const coveringNodes = (nodes ?? []).filter((n) => (n.covers_ac ?? []).includes(it.id))
    const groups = uniq(
      [
        ...coveringTasks.map((t) => (t.nodeId ? cpByNode.get(t.nodeId) : undefined)),
        ...coveringNodes.map((n) => cpByNode.get(n.node_id)),
      ].filter((x): x is string => !!x),
    )
    let state: AcState = 'ok'
    if (out?.state === 'red') state = 'bad'
    else if (it.deferred) state = 'defaulted'
    else if (it.verifiable === false) state = 'pending'
    const evidence = it.evidence_ref || it.human_result || undefined
    const grade = evidenceGrade(evidence)
    const verifiable = it.verifiable !== false
    return {
      id: it.id,
      text: it.text,
      usecase: (it.usecase || '').trim(),
      state,
      verifiable,
      covering: uniq(coveringTasks.map((t) => t.title)),
      groups,
      evidence,
      evidenceGrade: grade,
      verification: verificationStatus({ verifiable, state, evidenceGrade: grade }),
      outcome: out,
    }
  })
}

export interface AcGroupVM {
  key: string
  title: string
  /** 这个组里共有几条（含被折叠的） */
  total: number
  rows: AcRowVM[]
  /** 分组说明：与票链同构，所以标题就是改动点名 */
  hint?: string
}

/**
 * 文档面分组。**两套口径，按数据有没有说话**：
 *
 * 1. 有 UseCase（SSDD 第 2 章的正常形态）→ 按用例分组。用例是需求章的骨架，
 *    AC 只是它下面的叶子；按用例看才能回答「这个场景怎么算通过」。
 * 2. 没有 UseCase（老需求，字段是后加的）→ 退回按覆盖它的改动点分组，
 *    没有票覆盖的单独一组。这是设计文档自己要求的「分组与票链同构，才可能
 *    双向反查」，完全由 `covers_ac` 算出来，点一下就落到票上。
 *
 * 不编第三套分类：给旧数据造「会话 / 管理 / 迁移」这种业务分组等于造假。
 */
export function groupAcceptance(rows: AcRowVM[], changePoints: ChangePointVM[]): AcGroupVM[] {
  if (rows.some((r) => !!r.usecase)) return groupByUsecase(rows)
  const byGroup = new Map<string, AcRowVM[]>()
  const orphan: AcRowVM[] = []
  for (const r of rows) {
    if (r.groups.length === 0) {
      orphan.push(r)
      continue
    }
    for (const g of r.groups) {
      const arr = byGroup.get(g) ?? []
      arr.push(r)
      byGroup.set(g, arr)
    }
  }
  const groups: AcGroupVM[] = []
  for (const cp of changePoints) {
    const list = byGroup.get(cp.title)
    if (!list || list.length === 0) continue
    groups.push({ key: cp.key, title: cp.title, total: list.length, rows: list })
  }
  // 有分组但不在当前改动点清单里（历史票 / 计划已改），仍要能看见
  for (const [title, list] of byGroup) {
    if (groups.some((g) => g.title === title)) continue
    groups.push({ key: 'g-' + title, title, total: list.length, rows: list })
  }
  if (orphan.length > 0) {
    groups.push({
      key: 'orphan',
      title: '尚无票覆盖',
      total: orphan.length,
      rows: orphan,
      hint: '放到这里不是「还没轮到你」，是「计划里没人认领」——Engineering 的自检会拦',
    })
  }
  if (groups.length === 0 && rows.length > 0) {
    groups.push({ key: 'all', title: '验收标准', total: rows.length, rows })
  }
  return groups
}

/** 按 UserCase 分组：顺序＝AC 在文档里第一次出现的顺序，不重排。 */
function groupByUsecase(rows: AcRowVM[]): AcGroupVM[] {
  const order: string[] = []
  const byUC = new Map<string, AcRowVM[]>()
  const orphan: AcRowVM[] = []
  for (const r of rows) {
    const uc = (r.usecase || '').trim()
    if (!uc) {
      orphan.push(r)
      continue
    }
    if (!byUC.has(uc)) {
      byUC.set(uc, [])
      order.push(uc)
    }
    byUC.get(uc)!.push(r)
  }
  const groups: AcGroupVM[] = order.map((uc) => {
    const list = byUC.get(uc) ?? []
    return { key: 'uc-' + uc, title: uc, total: list.length, rows: list }
  })
  if (orphan.length > 0) {
    groups.push({
      key: 'uc-none',
      title: '未归入 UserCase',
      total: orphan.length,
      rows: orphan,
      hint: '每条 AC 都该挂在某个用例下 —— 游离的 AC 在验收期说不清该在哪个场景验',
    })
  }
  return groups
}

export interface AcCounts {
  all: number
  ok: number
  pending: number
  defaulted: number
  bad: number
}

export function acCounts(rows: AcRowVM[]): AcCounts {
  const c: AcCounts = { all: rows.length, ok: 0, pending: 0, defaulted: 0, bad: 0 }
  for (const r of rows) c[r.state] += 1
  return c
}

/**
 * 票行「覆盖 acN」只保留 **AC 清单里真实存在**的编号（AC-3.4 / 3.5）。
 *
 * 票上的 covers_ac 是规划期写进去的，可能指向早已删掉的 AC，也可能整条清单
 * 本来就为空（bb2f5ab5 这类历史数据）。直接照着渲染会冒出清单里根本没有的
 * acN，让「验收标准」看起来比实际多 —— 所以过滤口径就是 AC 清单本身，同源。
 */
export function coveringAC(covers: string[] | undefined, rows: AcRowVM[]): string[] {
  const ids = new Set(rows.map((r) => r.id))
  return (covers ?? []).filter((c) => ids.has(c))
}

// ---------------------------------------------------------------- 票 / 改动点

export type TicketState = 'ok' | 'run' | 'wait' | 'queue' | 'bad' | 'cancelled'

export function ticketState(t: Task): TicketState {
  switch (t.status) {
    case 'waiting_input':
      return 'wait'
    case 'running':
      return 'run'
    case 'completed':
      return 'ok'
    case 'failed':
      return 'bad'
    case 'cancelled':
      return 'cancelled'
    default:
      return 'queue'
  }
}

export const TICKET_STATE_LABEL: Record<TicketState, string> = {
  ok: '完成',
  run: '在跑',
  wait: '等你',
  queue: '排队',
  bad: '失败',
  cancelled: '已取消',
}

/**
 * 行的状态文案。计划里有票、但还没物化成执行会话时不能叫「排队」——
 * 「排队」意味着前面有票在跑，而这里一张都还没启动。
 */
export function ticketStateLabel(t: { state: TicketState; id: string }): string {
  if (!t.id && t.state === 'queue') return '计划'
  return TICKET_STATE_LABEL[t.state]
}

/** 票的动作词；列表右侧只给**一个**动作 */
export function ticketAction(state: TicketState): string {
  if (state === 'ok') return '看改动 →'
  if (state === 'wait') return '进会话 →'
  if (state === 'run') return '进会话 →'
  if (state === 'bad') return '处理 →'
  return '—'
}

export interface TicketVM {
  /** 当前执行的 task id（点进去看的就是它） */
  id: string
  /** 计划节点 id（同一票多次执行时不变，用它做行的身份） */
  nodeId: string
  title: string
  role: string
  state: TicketState
  status: Task['status']
  coversAC: string[]
  dependsOn: string[]
  verify?: string
  /** 执行次数（同一 node 的 task 条数），>1 才显角标 */
  runs: Array<{ attempt: number; state: TicketState; note: string }>
  /** 文件数 / 耗时（来自 diffStat 与时间戳） */
  files?: number
  /** 秒 */
  durationSec?: number
  /** 票的原始 prompt（票会话「这票的输入」用） */
  prompt: string
  agent?: string
  /** 执行模型；空 = agent 默认 */
  model?: string
  /** 当前执行 Attempt 的沙箱模式（来自 task.sandboxMode，"sandbox" = 沙箱任务） */
  sandboxMode?: string
  /**
   * 这个执行节点里包含的票（SSDD Split 章：多票合成一个节点）。
   *
   * 为什么行本身仍叫「票」：一个节点 = 一次执行 = 一个 Task，界面上一直是「一行一票」。
   * tickets 非空时行是**节点**，说话要改成「N 个节点 · M 张票」，否则 16 张票写成
   * 「9 张票」就是坏账（数不出来）。
   */
  tickets?: PlanTicket[]
}

export interface ChangePointVM {
  key: string
  title: string
  /** 组内票（开发在前、测试在后） */
  tickets: TicketVM[]
  /** 前置改动点（组级依赖） */
  dependsOn: string[]
}

const ROLE_LABEL: Record<string, string> = {
  frontend: '开发',
  backend: '开发',
  design: '设计',
  test: '测试',
  review: '评审',
  fix: '修复',
  other: '任务',
}

export function roleLabel(role: string | undefined, docOnly = false): string {
  if (!role) return '任务'
  // review 同时覆盖「收尾审计」与「文档落笔」。判断已经在规划章做完，执行侧只剩落笔，
  // 这时标「评审」会让人以为又派了一次评审 —— 判成「文档」的节点改标「文档」。
  if (role === 'review' && docOnly) return '文档'
  return ROLE_LABEL[role] ?? role
}

/** 涉及面是不是只碰文档（与后端 looksLikeDocScope 同判据）。 */
export function looksLikeDocScope(scope: string | undefined): boolean {
  const s = (scope ?? '').toLowerCase().trim()
  if (!s) return false
  if (/internal\/|cmd\/|pkg\/|web\/|configs\/|go\.mod|go\.sum/.test(s)) return false
  return s.includes('docs/') || s.includes('.md') || s.includes('文档')
}

/**
 * 文档落笔节点：review + 标题 `docs:` + **节点内每张票都只碰文档**。
 *
 * 只看 docs: 前缀不够 —— 「p0-report + 回归终检」这类收尾审计节点也常写 docs:，
 * 但它有一张票要动 go.mod，那是真的在审别人做的东西，该保留「评审」。
 */
export function isDocDrop(t: {
  role?: string
  title?: string
  tickets?: { scope?: string }[]
}): boolean {
  if (t.role !== 'review') return false
  if (!/^docs[:(]/.test((t.title ?? '').trim())) return false
  const inner = t.tickets ?? []
  return inner.length > 0 && inner.every((x) => looksLikeDocScope(x.scope))
}

/** 票标题的展示形：`开发 · 会话表单加选择器`（role 前缀 + 标题） */
export function ticketLabel(t: TicketVM): string {
  return `${roleLabel(t.role, isDocDrop(t))} · ${t.title}`
}

export function buildTickets(nodes: PlanNodeRevision[], tasks: Task[]): TicketVM[] {
  const byNode = new Map<string, Task[]>()
  for (const t of tasks) {
    const key = t.nodeId || t.id
    const arr = byNode.get(key) ?? []
    arr.push(t)
    byNode.set(key, arr)
  }
  const out: TicketVM[] = []
  for (const n of nodes) {
    const runsRaw = (byNode.get(n.node_id) ?? []).slice().sort((a, b) => (a.attempt ?? 1) - (b.attempt ?? 1))
    // 同一 node 的多次执行：状态取**最后一次**（行首只写当前该看的那一个）
    const last = runsRaw[runsRaw.length - 1]
    const state: TicketState = last ? ticketState(last) : 'queue'
    out.push({
      id: last?.id ?? '',
      nodeId: n.node_id,
      title: n.title,
      role: n.role ?? '',
      state,
      status: last?.status ?? 'planned',
      coversAC: n.covers_ac ?? [],
      dependsOn: n.depends_on_nodes ?? [],
      verify: n.verify || undefined,
      runs: runsRaw.length
        ? runsRaw.map((t) => ({
            attempt: t.attempt ?? 1,
            state: ticketState(t),
            note: runNote(t),
          }))
        : [],
      files: last?.diffStat?.files,
      durationSec: durationOf(last),
      prompt: n.prompt || n.title,
      // 已物化的票以 task 为准（任务表可改）；未物化才看节点上的预填
      agent: last?.agent || n.agent || undefined,
      model: last?.model || n.model || undefined,
      sandboxMode: last?.sandboxMode || undefined,
      tickets: n.tickets ?? [],
    })
  }
  // 有 task 但计划里没有对应 node（计划改过 / 老数据）：仍然要能看见，不能吞掉
  for (const [nodeId, list] of byNode) {
    if (nodes.some((n) => n.node_id === nodeId)) continue
    const last = list[list.length - 1]
    out.push({
      id: last.id,
      nodeId,
      title: last.title,
      role: '',
      state: ticketState(last),
      status: last.status,
      coversAC: last.coversAC ?? [],
      dependsOn: [],
      verify: last.verify,
      runs: list.map((t) => ({ attempt: t.attempt ?? 1, state: ticketState(t), note: runNote(t) })),
      files: last.diffStat?.files,
      durationSec: durationOf(last),
      prompt: last.prompt,
      agent: last.agent,
      model: last.model || undefined,
      sandboxMode: last.sandboxMode || undefined,
    })
  }
  return out
}

function runNote(t: Task): string {
  const d = durationOf(t)
  const min = d ? `${Math.max(1, Math.round(d / 60))} 分` : ''
  if (t.status === 'failed') return `失败${min ? ' · ' + min : ''}`
  if (t.status === 'completed') return `完成${min ? ' · ' + min : ''}`
  return TICKET_STATE_LABEL[ticketState(t)]
}

function durationOf(t: Task | undefined): number | undefined {
  if (!t?.startedAt) return undefined
  const end = t.finishedAt ? Date.parse(t.finishedAt) : Date.now()
  const start = Date.parse(t.startedAt)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return undefined
  return Math.round((end - start) / 1000)
}

/**
 * 改动点分组。
 *
 * 后端 `NodeRevision` **是平的**（没有 group / parent，见 `bes` 的第 4 条缺口），
 * 所以这里用一条**有数据依据**的推导：一张 test 票依赖某张开发票 ⇒ 两者属于
 * 同一个改动点（「一个改动点 = 开发票 + 测试票」是这个设计的定案 D2）。
 * 配不上对的票各自成组。等后端补了 group 字段，这个函数换成直读即可。
 */
/**
 * 改动点 = 执行节点，**一个节点一组，不再配对**。
 *
 * 旧 DAG 的语义是「一个改动点 = 开发票 + 它后面那张测试票」，测试票和实现票同一次改动，
 * 折进一行没问题。SSDD 之后测试是**独立执行节点**（自己一条会话、自己一次隔离验收），
 * 再按 `test.dependsOn 含 dev` 去配对的后果是：
 *   · 测试节点被吞进开发行，任务 tab 里没有自己的一行 —— 用户看到的就是「怎么还是没有测试节点」；
 *   · 11 个节点只列出 9 组，组头上还把节点数写成「11 张」（那是节点数，不是票数）。
 * 这两条都不是显示小瑕疵：藏掉一行就等于藏掉「这张票失败会走 issue → fix → 重验」的入口。
 */
export function buildChangePoints(tickets: TicketVM[]): ChangePointVM[] {
  return tickets.map((t) => ({
    key: t.nodeId,
    title: t.title,
    tickets: [t],
    dependsOn: t.dependsOn,
  }))
}

export interface TicketCounts {
  total: number
  done: number
  wait: number
  run: number
  queue: number
  bad: number
  cancelled: number
  /** 还在计划里、没有对应执行会话的票（未物化）。和「排队」不是一回事 */
  planned: number
}

export function ticketCounts(tickets: TicketVM[]): TicketCounts {
  const c: TicketCounts = { total: tickets.length, done: 0, wait: 0, run: 0, queue: 0, bad: 0, cancelled: 0, planned: 0 }
  for (const t of tickets) {
    if (t.state === 'ok') c.done += 1
    else if (t.state === 'wait') c.wait += 1
    else if (t.state === 'run') c.run += 1
    else if (t.state === 'bad') c.bad += 1
    else if (t.state === 'cancelled') c.cancelled += 1
    else c.queue += 1
    if (!t.id) c.planned += 1
  }
  return c
}

// ---------------------------------------------------------------- 自检（四项）

export interface SelfCheck {
  key: string
  label: string
  /** true 通过 / false 未过 / null 本端判不了（要在服务端跑） */
  ok: boolean | null
  /** 未过时的具体原因（要能核查：文件名、编号） */
  detail?: string
}

/**
 * 发布前 5 项自检。前四项纯计算，第五项（预览可构建）判不了 ——
 * 它要真跑 `npm run build`，只能在服务端做。这里返回 null，
 * 界面上写「需在服务端跑」，**不写成通过**（那正是 v5.2 说的「只查了一项却显示全绿」）。
 */
export function selfChecks(req: Requirement | undefined, nodes: PlanNodeRevision[], tickets: TicketVM[]): SelfCheck[] {
  const acIds = (req?.acceptance ?? []).map((a) => a.id)
  const covered = new Set<string>()
  for (const n of nodes) for (const id of n.covers_ac ?? []) covered.add(id)
  const orphans = acIds.filter((id) => !covered.has(id))
  // 「每张票有验法」看的是**票**，判据有三处，任一有就算声明：
  //   1. 节点自身的 verify（老数据：一节点一票）
  //   2. 已物化 Task 的 verify
  //   3. 节点内的票（SSDD：一节点多票，验法挂在票上）
  // 漏第 3 条会把「16 张票都写了验法」判成「9 张没写验法」—— 因为节点 verify 是空的。
  const noVerify = nodes.filter((n, i) => {
    if (n.verify || tickets[i]?.verify) return false
    const inner = n.tickets ?? []
    if (inner.length) return inner.some((t) => !(t.verify ?? '').trim())
    return true
  })
  const cycle = findCycle(nodes)
  // 有实现节点却零 test 节点 = 自愈链路是死的：OnTaskFailed 首行 `Role != test` 就返回，
  // 于是「测试失败 → blocker Issue → 自动 fix → 重验」全都不产生，实现票跑完单测就自认完成。
  // 还没拆出节点时本端无话可说，给 null（不写成通过）。
  const roleOf = (n: PlanNodeRevision) => (n.role ?? '').trim()
  const hasImplNode = nodes.some((n) => {
    const r = roleOf(n)
    return r === '' || r === 'backend' || r === 'frontend' || r === 'fix'
  })
  const testNodeCount = nodes.filter((n) => roleOf(n) === 'test').length
  return [
    {
      key: 'ac',
      label: `${acIds.length} 条标准都有票覆盖`,
      ok: acIds.length > 0 && orphans.length === 0,
      detail: acIds.length === 0 ? '需求还没有验收标准' : orphans.length ? `${orphans.length} 条无人认领：${orphans.slice(0, 4).join(' / ')}` : undefined,
    },
    { key: 'dag', label: '依赖无环', ok: cycle === null, detail: cycle ? `环：${cycle.join(' → ')}` : undefined },
    {
      key: 'verify',
      label: '每张票有验法',
      ok: nodes.length > 0 && noVerify.length === 0,
      detail: noVerify.length ? `${noVerify.length} 张没写验法：${noVerify.slice(0, 3).map((n) => n.title).join(' / ')}` : undefined,
    },
    {
      key: 'test',
      label: '有测试节点（失败能自愈）',
      ok: nodes.length === 0 ? null : !hasImplNode || testNodeCount > 0,
      detail:
        nodes.length === 0
          ? '还没拆出节点'
          : hasImplNode && testNodeCount === 0
            ? '全是实现节点：失败不会自动开 Issue、不建 fix、不重验'
            : undefined,
    },
    { key: 'preview', label: '预览可构建', ok: null, detail: '需要在服务端跑构建，本页判不了' },
  ]
}

export function selfCheckBlockers(list: SelfCheck[]): SelfCheck[] {
  return list.filter((c) => c.ok === false)
}

/** 返回环路径，无环返回 null（DFS 三色标记） */
export function findCycle(nodes: PlanNodeRevision[]): string[] | null {
  const ids = new Set(nodes.map((n) => n.node_id))
  const edges = new Map<string, string[]>()
  for (const n of nodes) edges.set(n.node_id, (n.depends_on_nodes ?? []).filter((d) => ids.has(d)))
  const WHITE = 0
  const GRAY = 1
  const BLACK = 2
  const color = new Map<string, number>()
  for (const id of ids) color.set(id, WHITE)
  const stack: string[] = []

  const visit = (id: string): string[] | null => {
    color.set(id, GRAY)
    stack.push(id)
    for (const next of edges.get(id) ?? []) {
      const c = color.get(next) ?? WHITE
      if (c === GRAY) {
        const at = stack.indexOf(next)
        return [...stack.slice(at), next]
      }
      if (c === WHITE) {
        const found = visit(next)
        if (found) return found
      }
    }
    stack.pop()
    color.set(id, BLACK)
    return null
  }

  for (const id of ids) {
    if ((color.get(id) ?? WHITE) === WHITE) {
      const found = visit(id)
      if (found) return found
    }
  }
  return null
}

// ---------------------------------------------------------------- 交付四态

export interface DeliveryVM {
  taskDone: number
  taskTotal: number
  /** 验收：有几条 AC（有票覆盖的那些）拿到 green */
  acGreen: number
  acTotal: number
  /** merge / publish 需要 git 真值，归 completionVM 提供，不在本接口里（P1-1 选 A） */
}

/**
 * 交付四态的纯计算部分：签名真不变，只吃 tickets + rows。
 * merge / publish 需要 git 真值，归到下面的 completionVM；两个写死的默认值已删，
 * 免得任务页恒「未合并 / 未发布」、与交付页的真值相反。
 */
export function delivery(tickets: TicketVM[], rows: AcRowVM[]): DeliveryVM {
  const c = ticketCounts(tickets)
  const relevant = rows.filter((r) => r.covering.length > 0)
  return {
    taskDone: c.done,
    taskTotal: c.total,
    acGreen: relevant.filter((r) => r.outcome?.state === 'green').length,
    acTotal: relevant.length,
  }
}

// ---------------------------------------------------------------- 完成态（需求级派生层）

/**
 * 合并 / 发布状态，四态显式（requirement.md「数据口径」）：
 *   · merged / published = git 真值说做过了；
 *   · unknown = 真值没读到（git 状态还没落地 / 读失败）；
 *   · none = 旧默认值字面量，completionVM 不再产出，保留只为渲染层明确它归「未知」。
 * **未知 ≠ 没有**：gitState 为空时绝不能写成「未合并 / 未发布」。
 */
export type MergePublishState = 'merged' | 'published' | 'none' | 'unknown'

/** 状态 → 文案。none / unknown 都归「未知 / 读取中」，不写「没有 / 未开始」（AC-6.3）。 */
export function mergePublishLabel(state: MergePublishState): string {
  if (state === 'merged') return '已合并'
  if (state === 'published') return '已发布'
  return '未知 / 读取中'
}

export interface CompletionInput {
  req: Requirement | undefined
  tickets: TicketVM[]
  acRows: AcRowVM[]
  gitState: RequirementGitStatus | null | undefined
}

/**
 * 需求级完成态的**唯一**派生结果：完成度 / 验收 / 合并发布结论一次算出，全页消费同一份。
 * 组件里不再混用「已关单」时态与完成度布尔，也不再各自算第二个「是否全部完成」。
 *
 * 完成度只认节点级 ticketCounts.done/total（票级 ticketSum 只作名词短语、不参与结论）；
 * finished 只是「已关单」的时态，不参与任何布尔结论。
 */
export interface CompletionVM {
  taskDone: number
  taskTotal: number
  acGreen: number
  acTotal: number
  /** 全页唯一「是否全部完成」布尔：taskTotal > 0 && taskDone === taskTotal */
  allDone: boolean
  /** req.status === 'done'，仅作「已关单」文案时态 */
  finished: boolean
  /** 验收待确认：只看 acGreen < acTotal，与 finished 无关 */
  acceptancePending: boolean
  merge: MergePublishState
  publish: MergePublishState
  /** acTotal === 0 时同源的不可关单 / 不可合并原因 */
  blockedReason: string
  /** 含未完成票的节点标题（TicketVM.state !== 'ok'）；AC-1.2 的数据源 */
  unfinishedTitles: string[]
  /** 证据分级（展示用；不改 acGreen / allDone / 放行） */
  evidence: { exec: number; human: number; none: number }
  /** 验证状态计数（展示用；不改 acGreen / allDone / 放行）。没有「豁免」：运行期算不出。 */
  verification: { verified: number; unproven: number; blocked: number }
}

export function completionVM(input: CompletionInput): CompletionVM {
  const d = delivery(input.tickets, input.acRows)
  const allDone = d.taskTotal > 0 && d.taskDone === d.taskTotal
  const finished = input.req?.status === 'done'
  const acceptancePending = d.acGreen < d.acTotal
  // 真值落地才给结论；没落地一律 unknown（渲染「未知 / 读取中」），不把 null 说成「未合并」。
  const merged = !!input.gitState && !input.gitState.error && input.gitState.merged
  const merge: MergePublishState = merged ? 'merged' : 'unknown'
  const publish: MergePublishState = merged ? 'published' : 'unknown'
  const evidence = { exec: 0, human: 0, none: 0 }
  const verification = { verified: 0, unproven: 0, blocked: 0 }
  for (const r of input.acRows) {
    const v = verificationStatus(r)
    // deferred 不是验证状态（AcState 已说「按默认」），不进验证计数，也不进验法分布
    if (!v) continue
    evidence[r.evidenceGrade ?? 'none']++
    verification[v]++
  }
  return {
    taskDone: d.taskDone,
    taskTotal: d.taskTotal,
    acGreen: d.acGreen,
    acTotal: d.acTotal,
    allDone,
    finished,
    acceptancePending,
    merge,
    publish,
    blockedReason: d.acTotal === 0 ? '无验收标准，不能关单 / 合并' : '',
    unfinishedTitles: uniq(input.tickets.filter((t) => t.state !== 'ok').map((t) => t.title)),
    evidence,
    verification,
  }
}

// ---------------------------------------------------------------- 杂项

export function uniq<T>(list: T[]): T[] {
  return Array.from(new Set(list))
}

/** 把秒数写成「11 分钟」「1 小时 4 分」 */
export function humanDuration(sec: number | undefined): string {
  if (!sec || sec <= 0) return ''
  if (sec < 60) return `${Math.round(sec)} 秒`
  const m = Math.round(sec / 60)
  if (m < 60) return `${m} 分钟`
  const h = Math.floor(m / 60)
  return `${h} 小时 ${m % 60} 分`
}

/** 相对时间：刚刚 / 3 分钟前 / 2 小时前 */
export function relTime(iso: string | undefined, now = Date.now()): string {
  if (!iso) return ''
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return ''
  const diff = Math.max(0, now - t)
  const m = Math.round(diff / 60000)
  if (m < 1) return '刚刚'
  if (m < 60) return `${m} 分钟前`
  const h = Math.round(m / 60)
  if (h < 24) return `${h} 小时前`
  return `${Math.round(h / 24)} 天前`
}

// ---------------------------------------------------------------- 规划记录（需求事件流）

/**
 * 「规划记录」的一行。**不是综述**：一条需求事件 = 一行，文案只做已知前缀的
 * 中文化，认不出的前缀原样显示 —— 宁可露着英文，也不编一句后端没说过的话。
 */
export interface PlanTraceItem {
  seq: number
  at: string
  text: string
  /** 这条记录对应的 agent 会话（拆分 / 起草），可点进去看原文 */
  sessionId?: string
  tone: 'info' | 'ok' | 'bad'
}

/** `split suggest started <uuid>` 这类事件把任务 id 写在文案尾部 */
const UUID_RE = /([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/i

function traceOf(text: string): { text: string; sessionId?: string; tone: PlanTraceItem['tone'] } {
  const raw = text.trim()
  const sessionId = UUID_RE.exec(raw)?.[1]

  if (raw === 'created') return { text: '提交需求', tone: 'info' }

  if (raw.startsWith('split suggest started'))
    return { text: '拆分会话开始', sessionId, tone: 'info' }
  if (raw.startsWith('acceptance draft started'))
    return { text: 'AC 起草会话开始', sessionId, tone: 'info' }

  let m = /^split suggest ready \((\d+) nodes?\)$/.exec(raw)
  if (m) return { text: `拆出 ${m[1]} 张票（提案，待确认）`, tone: 'ok' }
  m = /^acceptance drafted \((\d+) added, (\d+) kept\)$/.exec(raw)
  if (m) return { text: `起草 ${m[1]} 条验收标准${Number(m[2]) ? `，保留原有 ${m[2]} 条` : ''}`, tone: 'ok' }

  if (raw.startsWith('split suggest blocked:'))
    return { text: '拆分被拦下：' + raw.slice('split suggest blocked:'.length).trim(), tone: 'bad' }
  if (raw.startsWith('split suggest rejected:'))
    return { text: '拆分结果被拒：' + raw.slice('split suggest rejected:'.length).trim(), tone: 'bad' }
  if (raw.startsWith('split suggest parse failed:'))
    return { text: '拆分结果没解析出来：' + raw.slice('split suggest parse failed:'.length).trim(), tone: 'bad' }
  if (raw.startsWith('acceptance draft parse failed:'))
    return { text: 'AC 草案没解析出来：' + raw.slice('acceptance draft parse failed:'.length).trim(), tone: 'bad' }
  if (raw.startsWith('acceptance auto draft skipped:'))
    return { text: '没有自动起草：' + raw.slice('acceptance auto draft skipped:'.length).trim(), tone: 'bad' }

  m = /^plan published rev=(\d+)$/.exec(raw)
  if (m) return { text: `规划发布 rev=${m[1]}`, tone: 'ok' }
  if (raw === 'marked done') return { text: '标记完成', tone: 'ok' }
  if (raw.startsWith('human verify ')) return { text: '人工验收：' + raw.slice('human verify '.length), tone: 'info' }

  return { text: raw, tone: 'info' }
}

/**
 * 需求事件 → 规划记录。
 *
 * `issue` 类事件不进：它们是长路径（验不过→修→重验）的过程，不是规划过程，
 * 混在一起会让「这条需求的规划走了几步」变得数不清。
 */
export function buildPlanTrace(events: RequirementEvent[] | undefined): PlanTraceItem[] {
  return (events ?? [])
    .filter((e) => e && e.type !== 'issue')
    .slice()
    .sort((a, b) => a.seq - b.seq)
    .map((e) => ({ seq: e.seq, at: e.at, ...traceOf(e.text ?? '') }))
    .filter((e) => e.text !== '')
}
