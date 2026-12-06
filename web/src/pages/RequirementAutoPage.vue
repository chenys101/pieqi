<script setup lang="ts">
// PE 自动推进：**这一页就是需求页**（旧版表单页已删，别再加回去）。
//
// 一条需求从「写下来」到「验收关单」都在这页走完：
//   新建需求 → 让 Agent 拆分（提案）→ 逐张改/确认 → 票开跑 → 看会话 → 人验 → 关单。
//
// 数据全部走真实接口（requirement / plan / suggest-outcome / outcome / tasks）：
//   · 会话里每一条都从 PlanDraft.assertions 渲染 —— 不编文案；
//   · 回答一条待定 = 把 open_question 落成 decision 并 PUT 回 draft，门禁真的会变；
//   · 拆票走 suggest + confirm（能出票的只有这条链；draft 那条还没有生成引擎）；
//   · 后端还没有的（规划会话载体、合并/发布端点）→ 界面如实降级并标出来源，不补默认值。
import '@/features/autopilot/autopilot.css'
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useNotificationStore } from '@/stores/notification'
import { useAgentStore } from '@/stores/agent'
import { useRequirementStore } from '@/stores/requirement'
import * as api from '@/services/api/requirements'
import type { PlanDoc, PlanDocSync } from '@/services/api/requirements'
import { setPlannedConfig } from '@/services/api/tasks'
import { ApiError } from '@/services/api/client'
import Modal from '@/components/ui/Modal.vue'
import type {
  AcceptanceItem,
  PlanAssertion,
  PlanView,
  ProposedTaskNode,
  Requirement,
  RequirementCleanupResult,
  RequirementGitStatus,
  RequirementMetrics,
  RequirementOutcome,
  SuggestOutcome,
} from '@/types/requirement'
import type { Task } from '@/types/task'
import ApSplitCard from '@/features/autopilot/ApSplitCard.vue'
import ApStageBar from '@/features/autopilot/components/ApStageBar.vue'
import ApOverviewAction from '@/features/autopilot/components/ApOverviewAction.vue'
import DeliveryView from '@/features/autopilot/DeliveryView.vue'
import DocView from '@/features/autopilot/DocView.vue'
import SessionView from '@/features/autopilot/SessionView.vue'
import SpecView from '@/features/autopilot/SpecView.vue'
import TicketsView from '@/features/autopilot/TicketsView.vue'
import TicketView from '@/features/autopilot/TicketView.vue'
import SplitProposalEditor from '@/features/requirement/SplitProposalEditor.vue'
import PlannedStartPanel from '@/features/session/components/PlannedStartPanel.vue'
import { newRequirementTarget } from '@/features/requirement/newRequirementTarget'
import {
  getReviewCapacity,
  getWorkflow,
  listWorkflows,
  type WorkflowDetail,
  type WorkflowSummary,
} from '@/services/api/workflows'
import {
  acCounts,
  acRows,
  buildChangePoints,
  buildPlanTrace,
  buildStages,
  buildTickets,
  chapterDef,
  currentStage,
  delivery,
  groupAcceptance,
  nextChapter,
  relTime,
  roleLabel,
  selfCheckBlockers,
  selfChecks,
  ticketCounts,
  toAssertions,
  type AssertionVM,
} from '@/features/autopilot/vm'
import { isAcceptanceDraftTitle, isMetaTaskTitle, isPlanSessionTitle, isSplitSuggestTitle } from '@/utils/metaTask'

const route = useRoute()
const router = useRouter()
const notify = useNotificationStore()
const agentStore = useAgentStore()
const requirementStore = useRequirementStore()

const id = computed(() => String(route.params.id || ''))
const req = ref<Requirement>()
// 侧栏「新建需求」要带当前需求的项目路径，和「新建任务」读 taskStore 同构。
// 本页的 req 是本地 ref（不走 requirement store），在这里同步一份给侧栏读。
watch(req, (r) => { requirementStore.current = r ?? null }, { immediate: true })
const plan = ref<PlanView>()
const outcome = ref<RequirementOutcome>()
/** 拆分会话给的提案 / 阻断（内存态，重启即丢 —— 丢了就是空，不编） */
const suggest = ref<SuggestOutcome>()
const tasks = ref<Task[]>([])
const loading = ref(true)
/** 文档与 AC 抽屉：删掉「需求文档」tab 后，AC 编辑的落点 */
const docDrawer = ref(false)
const docDrawerEl = ref<HTMLElement | null>(null)
const failed = ref('')
const busy = ref(false)

// ---------------------------------------------------------------- 主会话 / 四份文档
//
// 主会话（`[plan]`）是四章的载体：需求对齐 → 产品用例 → 设计 → 拆票。
// 四份文档由会话写到需求分支 worktree 的 docs/changes/<分支短名>/（入库产物），
// 这里只读落盘状态（不再回退 `.pieqi/requirements/`）。
// 没有主会话时界面只有四章模板 —— 那正是「流程不清晰」的来源，所以要给明确入口。

const RUNNING_STATUS = ['pending', 'running', 'waiting_input']

const planBusy = ref(false)
const docs = ref<PlanDoc[]>([])
const docsDir = ref('')

const planTasks = computed(() => tasks.value.filter((t) => isPlanSessionTitle(t.title)))
/** 进行中的优先，否则最近一条 —— 与后端 startPlanSession 的复用口径一致 */
const planTask = computed(() => {
  const live = planTasks.value.find((t) => RUNNING_STATUS.includes(t.status))
  if (live) return live
  const sorted = [...planTasks.value].sort(
    (a, b) => (Date.parse(b.createdAt || '') || 0) - (Date.parse(a.createdAt || '') || 0),
  )
  return sorted[0] ?? null
})

async function refreshDocs() {
  try {
    const res = await api.getPlanDocs(id.value)
    docs.value = res.docs
    docsDir.value = res.dir
  } catch {
    docs.value = []
  }
}

/** 四份文档的全文预览（markdown 原文，不做渲染 —— 免得半截语法显示成乱码） */
const docPreview = ref<{ name: string; text: string } | null>(null)
const docPreviewBusy = ref('')

async function openDocFile(name: string) {
  if (docPreviewBusy.value) return
  docPreviewBusy.value = name
  try {
    docPreview.value = { name, text: await api.getPlanDoc(id.value, name) }
  } catch (e) {
    notify.error(e instanceof Error ? e.message : `读不到 ${name}`)
  } finally {
    docPreviewBusy.value = ''
  }
}

async function startPlan() {
  if (planBusy.value) return
  if (!planAgent.value.trim()) {
    notify.error('请先选规划 Agent')
    return
  }
  planBusy.value = true
  try {
    const { task, resumed } = await api.ensurePlanSession(id.value, {
      agent: planAgent.value || undefined,
      model: planModel.value || undefined,
    })
    await load()
    if (resumed) {
      // 复用已结束的旧会话（上次跑失败/跑完就断了）：后端已按落盘事实续问下一章，
      // 这里说清楚，不然用户会以为点开的是一条死会话。
      notify.success('接着上次的会话推进下一章')
    }
    openSession(task.id)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '规划会话没开起来')
  } finally {
    planBusy.value = false
  }
}

// ---------------------------------------------------------------- 编排（拆票）状态
//
// 这一组是旧页搬过来的：拆票是**唯一**能出票的链（suggest → 提案 → confirm），
// 少一个状态，界面就会在某个时刻没有出口。

/** 缺合入分支（后端 409）—— 由 SplitBlockedPanel 的 gate 态接管 */
const gateOpen = ref(false)
const candidateBranch = ref('')
const suggestTaskId = ref('')
const suggesting = ref(false)
const drafting = ref(false)

/** 拆分用的 agent / model（与新建任务同口径；空 model = agent 默认） */
const splitAgent = ref('')
const splitModel = ref('')
/** 规划会话专用（不跟拆票共用，避免两处控件抢同一个值） */
const planAgent = ref('')
const planModel = ref('')
const catalog = computed(() => agentStore.catalog)
/** 首选 Agent 的显示名：设置页给的是 id（cursor），直接写进文案像裸值 */
const preferredAgentName = computed(() => {
  const id = agentStore.defaultAgent
  if (!id) return ''
  return catalog.value.find((a) => a.id === id)?.name || id
})
const splitModels = computed(() => agentStore.modelsOf(splitAgent.value))
const splitModelsLoaded = computed(() => !!agentStore.modelsLoaded[splitAgent.value])
const planModels = computed(() => agentStore.modelsOf(planAgent.value))
const planModelsLoaded = computed(() => !!agentStore.modelsLoaded[planAgent.value])
const missingExecAgentCount = computed(
  () => tickets.value.filter((t) => t.status === 'planned' && !t.agent).length,
)

watch(
  splitAgent,
  (a) => {
    splitModel.value = ''
    void agentStore.loadModels(a)
  },
  { immediate: true },
)
watch(
  planAgent,
  (a) => {
    planModel.value = ''
    if (a) void agentStore.loadModels(a)
  },
)
watch(
  () => agentStore.defaultAgent,
  (d) => {
    if (!splitAgent.value && d) splitAgent.value = d
    if (!planAgent.value && d) planAgent.value = d
  },
  { immediate: true },
)

/** 泳道编辑器（复用旧页 SplitProposalEditor：改 agent/model、加票、删票、调依赖） */
const editorOpen = ref(false)
const editorNodes = ref<ProposedTaskNode[]>([])
/** 手工补一票 */
const adding = ref(false)
const addTitle = ref('')
const addPrompt = ref('')
/** 缺 agent 的票：启动弹窗 */
const startTarget = ref<Task | null>(null)
/** 需求文档视图的编辑态开关（保存成功后要收起） */
const docRef = ref<{ done: () => void }>()

// ---------------------------------------------------------------- 流程包 / 审批容量
//
// 旧页有这两块，新版不能丢：
//   · 流程包决定 DoD 与 max_nodes（拆票提示词也吃它），换包要重拆；
//   · 审批容量满了以后**新实现票会被拦**，界面必须先说，别让人点了才发现。

const packDetail = ref<WorkflowDetail | null>(null)
const packList = ref<WorkflowSummary[]>([])
const packOpen = ref(false)
const packBusy = ref(false)
const capacity = ref<{ blocked: boolean; high_stakes_pending: number }>({ blocked: false, high_stakes_pending: 0 })

// ---------------------------------------------------------------- 交付段（git / 回收 / 度量）
//
// 这三块只在「交付」视图里用得到，按视图懒拉：git 状态每次要跑几条 git 命令，
// 2.5 秒一次的软刷新里没必要每次都跑。
const gitStatus = ref<RequirementGitStatus | null>(null)
const metrics = ref<RequirementMetrics | null>(null)
const cleanupPlan = ref<RequirementCleanupResult | null>(null)
const cleanupBusy = ref(false)

async function refreshGit() {
  if (!req.value) return
  const [g, m] = await Promise.all([
    api.getRequirementGit(id.value).catch(() => null),
    api.getRequirementMetrics(id.value).catch(() => null),
  ])
  gitStatus.value = g
  metrics.value = m
}

async function mergeBranch(cleanup: boolean) {
  busy.value = true
  try {
    const r = await api.mergeRequirementBranch(id.value, { cleanup })
    gitStatus.value = r.git
    if (r.requirement) req.value = r.requirement
    if (r.result.already_merged) {
      notify.push(r.result.message || '已经合过了，无需再合', 'info')
    } else {
      const cleaned = r.cleanup?.removed ? `，顺带清理 ${r.cleanup.removed} 个 worktree` : ''
      notify.success(`已合入 ${r.result.base}（${r.result.commit}）${cleaned}`)
    }
    if (r.cleanup) cleanupPlan.value = r.cleanup
    await load({ soft: true })
  } catch (e) {
    // 409 = 仓库现在不能合（脏工作区/不在基线/冲突），原因在 result.message。
    const body = e instanceof ApiError ? (e.body as { result?: { message?: string } } | undefined) : undefined
    const msg = body?.result?.message || (e instanceof Error ? e.message : '合并失败')
    notify.error(msg)
    await refreshGit()
  } finally {
    busy.value = false
  }
}

/** 先出清单：默认不删任何东西。 */
async function previewCleanup() {
  cleanupBusy.value = true
  try {
    const r = await api.cleanupRequirementWorktrees(id.value, { dryRun: true })
    cleanupPlan.value = r.result
    if (!r.result.items.length) notify.push('没有需要清理的 worktree / 分支', 'info')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '检查失败')
  } finally {
    cleanupBusy.value = false
  }
}

/** 第二步才真删（清单已经给人看过）。 */
async function runCleanup() {
  cleanupBusy.value = true
  try {
    const r = await api.cleanupRequirementWorktrees(id.value, { dryRun: false })
    cleanupPlan.value = r.result
    req.value = r.requirement
    notify.success(
      r.result.removed
        ? `已清理 ${r.result.removed} 个（跳过 ${r.result.skipped} 个）`
        : '没有可清理的',
    )
    await refreshGit()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '清理失败')
  } finally {
    cleanupBusy.value = false
  }
}

async function batchVerify(items: Array<{ ac: string; pass: boolean; detail: string }>) {
  busy.value = true
  try {
    await api.batchHumanVerifyAC(id.value, items)
    const fails = items.filter((i) => !i.pass).length
    notify.success(
      fails ? `已记 ${items.length} 条人验（${fails} 条不通过，已开 Issue）` : `已记 ${items.length} 条人验通过`,
    )
    await load({ soft: true })
    await refreshGit()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '批量人验失败')
  } finally {
    busy.value = false
  }
}
/** 已开过的票不许换包（换了会与既有施工冲突） */
const canChangePack = computed(() => !activeWorkTasks.value.some((t) => t.status !== 'planned'))

/**
 * 步骤条按四章展开。
 *
 * 内置包原来有一步笼统的 `Design`，与需求页的四章并列，看起来像两套流程。
 * 现在四章按 SSDD 叫 Intent / Requirement / Design / Split（见 docs/notes/ssdd-chapters.md），
 * 规划段直接用章名，执行段才是票跑起来之后的事。
 * 老的自定义包没有 `group` 字段，按 id 兜底归组；旧 id（business/solution/engineering）
 * 也留着，免得历史包里那几步掉进执行段。
 */
const PLAN_STEP_IDS = new Set([
  'intent',
  'requirement',
  'design',
  'split',
  // 旧 id，只读兼容
  'business',
  'solution',
  'engineering',
  'system',
])
const packStepGroups = computed(() => {
  const steps = (packDetail.value?.ui_steps ?? []).map((s) => ({
    id: s.id,
    label: s.label,
    group: s.group || (PLAN_STEP_IDS.has(s.id) ? 'plan' : 'exec'),
  }))
  const plan = steps.filter((s) => s.group === 'plan')
  const exec = steps.filter((s) => s.group !== 'plan')
  const groups: { key: string; title: string; steps: { id: string; label: string }[] }[] = []
  if (plan.length) {
    // 规划段真是四章才敢这么写标题：老的自定义包还在用笼统的 design 一步
    const chapters = plan.filter((s) =>
      ['intent', 'requirement', 'design', 'split'].includes(s.id),
    )
    groups.push({ key: 'plan', title: chapters.length >= 3 ? '规划 · 需求页四章' : '规划', steps: plan })
  }
  if (exec.length) groups.push({ key: 'exec', title: '执行 · 票', steps: exec })
  // 只有一段时不摆小标题（S0 全是执行，加个「执行」反而像缺了半截）
  return groups.length > 1 ? groups : groups.map((g) => ({ ...g, title: '' }))
})

async function refreshPack() {
  const wid = req.value?.workflow_id
  if (!wid) {
    packDetail.value = null
    return
  }
  try {
    packDetail.value = await getWorkflow(wid)
  } catch {
    packDetail.value = null
  }
}

async function refreshCapacity() {
  try {
    capacity.value = await getReviewCapacity()
  } catch {
    /* 容量查不到不影响主链，别让它把整页打红 */
  }
}

async function openPack() {
  packOpen.value = true
  await refreshPack()
  try {
    packList.value = (await listWorkflows()).workflows
  } catch {
    packList.value = []
  }
}

async function changePack(wid: string) {
  if (!canChangePack.value || wid === req.value?.workflow_id) return
  packBusy.value = true
  try {
    await api.patchRequirement(id.value, { workflow_id: wid })
    packOpen.value = false
    await load()
    notify.success('已更换流程包；请重新拆分（票会按新包重出）')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '换包失败')
  } finally {
    packBusy.value = false
  }
}

// ---------------------------------------------------------------- 视图状态

type ViewKey = 'session' | 'doc' | 'tickets' | 'ticket' | 'delivery' | 'spec'
const view = computed<ViewKey>(() => {
  const v = String(route.query.v || '')
  // v=session 是**用户点了「方案」**，必须认；没有 v 才是「按状态挑默认落点」。
  if (v === 'session' || v === 'doc' || v === 'tickets' || v === 'spec' || v === 'delivery') return v
  if (route.query.t) return 'ticket'
  // 没带落点时，进「最需要你介入」的那一段（方案 / 任务 / 交付）
  return defaultView.value
})

function go(v: ViewKey, extra: Record<string, string> = {}) {
  // 不要为了「session 是默认」而清掉 v：清掉之后 view 又按 defaultView 算，
  // 默认落点是「任务」时，点「方案」会原地弹回去（实测踩到）。
  router.replace({ query: { v, ...extra } })
}

// ---------------------------------------------------------------- 加载

/** soft：轮询用 —— 不动 loading，否则每 2.5 秒整页闪一次 */
async function load(opts?: { soft?: boolean }) {
  const soft = !!opts?.soft
  if (!soft) loading.value = true
  failed.value = ''
  try {
    const [r, p, o, s, ts] = await Promise.all([
      api.getRequirement(id.value),
      api.getRequirementPlan(id.value).catch(() => undefined),
      api.getRequirementOutcome(id.value).catch(() => undefined),
      api.getSuggestOutcome(id.value).catch(() => undefined),
      api.listTasksForRequirement(id.value).catch(() => [] as Task[]),
    ])
    req.value = r
    plan.value = p
    outcome.value = o
    suggest.value = s
    tasks.value = ts
    // 有结论就把入口闸关掉：闸只管「缺分支 / 缺 AC」这两种前置
    if (s?.kind === 'proposal' || s?.kind === 'blocked') gateOpen.value = false
    if (r.integration_branch) gateOpen.value = false
    // 文档每次都刷（会话可能刚写完一章）；流程包与容量只在硬加载时拉
    void refreshDocs()
    // 交付视图要 git 状态与度量（只在这个视图拉，避免每 2.5 秒软刷新都跑 git）
    if (view.value === 'delivery') void refreshGit()
    if (!soft) await Promise.all([refreshPack(), refreshCapacity()])
  } catch (e) {
    failed.value = e instanceof Error ? e.message : '加载失败'
  } finally {
    if (!soft) loading.value = false
  }
}

let pollTimer: ReturnType<typeof setInterval> | null = null
function stopPoll() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}
/**
 * 编排在跑时轮询。
 *
 * 起草 AC 也算：它跑完会写回 AC 并**自动重跑拆分**，中途停轮询就看不到结果。
 */
function startPoll() {
  stopPoll()
  pollTimer = setInterval(async () => {
    await load({ soft: true })
    const hasOutcome = suggest.value?.kind === 'proposal' || suggest.value?.kind === 'blocked'
    if (hasOutcome || (!metaRunning.value && !planRunning.value)) {
      suggesting.value = false
      stopPoll()
    }
  }, 2500)
}

onMounted(async () => {
  await Promise.all([load(), agentStore.loadCatalog()])
  if (suggestRunning.value || draftRunning.value || planRunning.value) startPoll()
})
watch(id, async () => {
  gateOpen.value = false
  suggestTaskId.value = ''
  editorOpen.value = false
  await load()
})
onUnmounted(stopPoll)

// ---------------------------------------------------------------- 派生

const draft = computed(() => plan.value?.draft)
const nodes = computed(() => draft.value?.nodes ?? [])
const assertions = computed(() => toAssertions(draft.value?.assertions))
/**
 * 只把**真的票**交给票相关推导。
 *
 * `[split]` / `[ac]` 是为这条需求起的编排会话（产出提案 / AC 草案），它们也是
 * Task，但绝不是这条需求的票。混进来会让页脚写「执行 5/5 完成 · 改了 20 个文件」
 * —— 而实际上一个字的代码都还没写。判据与旧需求页共用 `utils/metaTask`。
 */
const workTasks = computed(() => tasks.value.filter((t) => !isMetaTaskTitle(t.title)))
/** 当前有效票（覆盖确认后旧票是 cancelled，不进主列表） */
const activeWorkTasks = computed(() => workTasks.value.filter((t) => t.status !== 'cancelled'))

// ---------------------------------------------------------------- 拆票状态机
//
// 与旧页同一套语义（同一个后端），四态互斥：gate / blocked / proposal / idle，
// 外加「正在跑」。少一个状态，界面上就会在某个时刻没有出口。

// planned ＝ 执行节点已经在 draft 里（SSDD 第 4 章走的是文档 → import-tasks 这条链，
// 不经过内存提案）。少了这一态，9 个节点躺在 draft 里，卡片还说「还没拆」。
type SplitPhase = 'idle' | 'gate' | 'blocked' | 'proposal' | 'running' | 'planned'
const proposalNodes = computed(() => suggest.value?.proposal?.nodes ?? [])
const block = computed(() => suggest.value?.block)
const suggestTasks = computed(() => tasks.value.filter((t) => isSplitSuggestTitle(t.title)))
const draftTasks = computed(() => tasks.value.filter((t) => isAcceptanceDraftTitle(t.title)))
/** 执行节点里的票总数：与章节条、任务 tab、行内小字同一口径（16 张票别写成 9） */
const draftTicketCount = computed(() =>
  // 老数据一个节点就是一票（没有 ticket 列表）——按 0 算会让卡头写「6 个节点 / 0 张票」
  (draft.value?.nodes ?? []).reduce((n, x) => n + (x.tickets?.length || 1), 0),
)
const RUNNING = ['pending', 'running', 'waiting_input']
const suggestRunning = computed(() => suggestTasks.value.some((t) => RUNNING.includes(t.status)))
const draftRunning = computed(() => drafting.value || draftTasks.value.some((t) => RUNNING.includes(t.status)))
// ---------------------------------------------------------------- 就绪横幅
//
// 「四章写完 → 有节点可开工」这一跳原来完全靠人发现：切到任务 tab、找到空态里那行
// 12px 的链接、点一下。于是最常见的反馈是「文档都写完了，怎么一动不动」。
// 现在：文档齐 → 自动同步（幂等、不派活）→ 横幅转「等你确认开工」，人只剩最后一次点击。
//
// 判据只看两件**落盘事实**：docs 四章 exists、draft.nodes 是否为空。
// 会话状态只用来区分「还在写」与「写完了」。

const docSync = ref<PlanDocSync | null>(null)
const syncBusy = ref(false)
/** 已经为哪个文档签名跑过自动同步（避免每次软刷新都发请求） */
const syncSig = ref('')

/** 四章都落盘了 —— 只说明文档写完，不代表已经有节点 */
const docsReady = computed(() => docs.value.length > 0 && docs.value.every((d) => d.exists))
const draftNodeCount = computed(() => nodes.value.length)
/** 只要派过活（哪怕全失败），横幅就不该再说「还没派活」 */
const dispatchedTicketCount = computed(() => activeWorkTasks.value.length)

/** 「确认并开始」的四步回执：失败时留在页面上，不只闪一条 toast */
const startSteps = ref<{ key: string; label: string; ok: boolean; skipped?: boolean; detail?: string }[]>([])
const startFailStep = ref('')

async function syncDocsNow(force = false) {
  if (syncBusy.value) return
  if (!force && draftNodeCount.value > 0) return
  syncBusy.value = true
  try {
    const res = await api.syncPlanDocs(id.value)
    docSync.value = res
    if (res.applied !== 'none') {
      await load()
      // 自动同步不弹 toast：横幅已经说了同一件事，多一条提示反而像「你刚才做了什么」。
      // 手动点「重新解析」才需要回执（那是明确的动作，得有人应答）。
      if (force) notify.success(`已按 tasks.md 生成 ${res.nodes} 个执行节点、${res.tickets} 张票（还没派活）`)
    }
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '按 tasks.md 生成节点失败')
  } finally {
    syncBusy.value = false
  }
}

/**
 * 自动同步的签名：tasks.md 的字节数 + 修改时间。
 *
 * 续问后文档会重写，签名变了才值得再解析一次；用「文档有没有变」而不是定时器，
 * 是因为幂等判定在服务端（文档没变就一个字都不写），前端只需要别重复问。
 */
const tasksDocSig = computed(() => {
  const t = docs.value.find((d) => d.name === 'tasks.md')
  return t && t.exists ? `${t.bytes}:${t.updated_at}` : ''
})
watch(
  [docsReady, draftNodeCount, tasksDocSig],
  () => {
    if (!docsReady.value || draftNodeCount.value > 0 || !tasksDocSig.value) return
    const sig = tasksDocSig.value
    if (syncSig.value === sig) return
    syncSig.value = sig
    void syncDocsNow()
  },
  { immediate: true },
)

/**
 * 横幅此刻该说哪一档。六态互斥，顺序即优先级：
 * 开工失败 > 已有票 > 有节点待确认 > 同步中 > 解析失败 > 会话还在写。
 */
const bannerState = computed<
  'writing' | 'importing' | 'ready' | 'parsefail' | 'started' | 'startfail' | null
>(() => {
  if (startFailStep.value) return 'startfail'
  if (dispatchedTicketCount.value > 0) return 'started'
  if (draftNodeCount.value > 0) return 'ready'
  if (docsReady.value && syncBusy.value) return 'importing'
  if (docsReady.value && docSync.value?.parse_error) return 'parsefail'
  if (docsReady.value) return 'importing' // 还没跑过同步：这一档几乎是过场，但比空白好
  if (planTask.value && RUNNING_STATUS.includes(planTask.value.status)) return 'writing'
  return null
})

/**
 * 开工回执：只在「刚点完那一下」之后短暂出现（3 秒），刷新页面不会复活 ——
 * 判据是「刷新后还在的是状态，消失的是事件」。收起之后概览页就没有行动区了，
 * 因为施工中不需要你再点任何东西。
 */
const receiptOpen = ref(false)
let receiptTimer: number | undefined
function openReceipt() {
  receiptOpen.value = true
  window.clearTimeout(receiptTimer)
  receiptTimer = window.setTimeout(() => {
    receiptOpen.value = false
  }, 3000)
}
onUnmounted(() => window.clearTimeout(receiptTimer))

/** 抽屉的键盘契约：Esc 关、焦点进抽屉、Tab 在抽屉内循环、关闭后焦点回到触发处 */
function onDocDrawerKey(e: KeyboardEvent) {
  if (!docDrawer.value) return
  if (e.key === 'Escape') {
    docDrawer.value = false
    return
  }
  if (e.key !== 'Tab') return
  const root = docDrawerEl.value
  if (!root) return
  // summary / [contenteditable] 也能获得焦点，漏了它们就会出现「按到最后一个还往外跑」
  const list = [...root.querySelectorAll<HTMLElement>(
    'button, [href], input, select, textarea, summary, [contenteditable="true"], [tabindex]:not([tabindex="-1"])',
  )].filter((x) => x.offsetParent !== null && !x.hasAttribute('disabled'))
  if (!list.length) return
  const first = list[0]
  const last = list[list.length - 1]
  const active = document.activeElement as HTMLElement | null
  const idx = active ? list.indexOf(active) : -1
  // 焦点不在名单里（刚打开 / 落在遮罩 / 名单漏了某类元素）⇒ 一律收进第一个
  if (idx === -1) {
    e.preventDefault()
    first.focus()
    return
  }
  if (e.shiftKey && idx === 0) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && idx === list.length - 1) {
    e.preventDefault()
    first.focus()
  }
}

/** 关闭后把焦点还回触发它的按钮：键盘用户不该被丢到页首 */
const docTrigger = ref<HTMLElement | null>(null)
/** Tab 的边界判断只在「焦点还在抽屉内」时成立；一旦跑出去就再也收不回来。
    用 focusin 兜底：任何跑到抽屉外的焦点都拉回关闭按钮。 */
function onDocDrawerFocusIn(e: FocusEvent) {
  if (!docDrawer.value) return
  const root = docDrawerEl.value
  if (!root) return
  if (root.contains(e.target as Node)) return
  root.querySelector<HTMLElement>('.apdrawer-x')?.focus()
}
/** 兜底二：Tab 走到尽头时焦点会落到 body，此时 keydown 不再经过抽屉。
    用 focusout 在下一帧复查，仍在外面就拉回来。 */
function onDocDrawerFocusOut(e: FocusEvent) {
  if (!docDrawer.value) return
  const root = docDrawerEl.value
  if (!root) return
  const next = e.relatedTarget as Node | null
  if (next && root.contains(next)) return
  setTimeout(() => {
    if (!docDrawer.value) return
    const el = docDrawerEl.value
    if (el && !el.contains(document.activeElement)) el.querySelector<HTMLElement>('.apdrawer-x')?.focus()
  }, 0)
}
onMounted(() => {
  window.addEventListener('keydown', onDocDrawerKey)
  document.addEventListener('focusin', onDocDrawerFocusIn)
  document.addEventListener('focusout', onDocDrawerFocusOut)
})
onUnmounted(() => {
  window.removeEventListener('keydown', onDocDrawerKey)
  document.removeEventListener('focusin', onDocDrawerFocusIn)
  document.removeEventListener('focusout', onDocDrawerFocusOut)
})
function openDocDrawer(ev?: Event) {
  // 从子组件 emit 上来时没有 event：退回「打开那一刻的焦点元素」，
  // 否则关闭后焦点无处可还，会掉到 body（实测过）
  const fromEvent = ev?.currentTarget as HTMLElement | undefined
  const active = document.activeElement as HTMLElement | null
  docTrigger.value = fromEvent ?? (active && active !== document.body ? active : null)
  docDrawer.value = true
}
watch(docDrawer, (open) => {
  if (open) {
    nextTick(() => {
      const el = docDrawerEl.value?.querySelector<HTMLElement>('.apdrawer-x')
      el?.focus()
    })
    return
  }
  docTrigger.value?.focus()
  docTrigger.value = null
})

/** 概览页行动区该显示哪一态；null = 这一态不需要你，不渲染。 */
const actionState = computed<'ready' | 'blocked' | 'started' | 'startfail' | null>(() => {
  const b = bannerState.value
  if (b === 'startfail') return 'startfail'
  if (b === 'started') return receiptOpen.value ? 'started' : null
  if (b === 'ready') return publishBlocked.value.length ? 'blocked' : 'ready'
  return null
})

/** 已落盘的文档份数（写作中会少于 4，轨的副行要报得出这个数） */
const docsDone = computed(() => docs.value.filter((d) => d.exists).length)

/** 编排会话在跑（拆分 / 起草 AC）—— 轮询与「无进展」判据都以它为准 */
const metaRunning = computed(() => suggestRunning.value || draftRunning.value)
/** 主会话（`[plan]`）在跑：也要轮询 —— 它写完整章之后，页面得自己把文档与横幅刷出来 */
const planRunning = computed(() => !!planTask.value && RUNNING_STATUS.includes(planTask.value.status))
/** 一条可核对的 AC 都没有：零 AC 时拆票 fail-closed */
const missingAcceptance = computed(
  () => !(req.value?.acceptance ?? []).some((a) => !a.deferred && (a.id || '').trim()),
)
const gateMode = computed<'gate' | 'acceptance'>(() =>
  !req.value?.integration_branch || gateOpen.value ? 'gate' : 'acceptance',
)
const splitPhase = computed<SplitPhase>(() => {
  if (gateOpen.value) return 'gate'
  if (suggest.value?.kind === 'blocked') return 'blocked'
  if (suggest.value?.kind === 'proposal' && proposalNodes.value.length) return 'proposal'
  if (suggesting.value || metaRunning.value) return 'running'
  // 已经有执行节点＝拆过了。这是既成事实，不能被「重拆才需要的前置」（合入分支、AC）
  // 盖成 gate —— 用户看到「缺分支」会以为白拆了一遍。
  if ((draft.value?.nodes?.length ?? 0) > 0) return 'planned'
  if (!req.value?.integration_branch || missingAcceptance.value) return 'gate'
  return 'idle'
})
/**
 * 「看会话 →」该指向哪一条编排会话。
 *
 * ⚠️ 不能取 `suggestTasks[0]`：`getTasks` 返回的是**按项目分组**的列表，组内按
 * updated_at 倒序，但组与组之间是追加拼接的；一条需求下面可能堆着十几条历史上
 * 跑过的 `[split]` 会话（这条需求就有 8 条），`[0]` 命中的是"第一个分组里最新的"，
 * 可能根本不是刚刚这次。症状：卡片说"正在拆分"、「看会话」却跳到上周的会话。
 * 所以按 createdAt 取真正最新的一条。
 */
const newestMetaTask = computed(() => {
  const all = [...suggestTasks.value, ...draftTasks.value]
  if (!all.length) return null
  return all.reduce((best, t) =>
    (Date.parse(t.createdAt) || 0) > (Date.parse(best.createdAt) || 0) ? t : best,
  )
})
const splitSessionId = computed(() => suggestTaskId.value || newestMetaTask.value?.id || '')

/**
 * 编排会话停在待审批上时，把摘要透给拆票卡。
 *
 * `waiting_input` 常见于拆分 agent 要跑一条需要批准的只读命令：这时它**不会自己
 * 推进**，干等着转圈就是白等。文案必须说清"在等你"，并给一个去会话的出口。
 */
const splitAwaiting = computed(() => {
  const id = splitSessionId.value
  if (!id) return ''
  const t = tasks.value.find((x) => x.id === id)
  if (!t || t.status !== 'waiting_input') return ''
  return t.decision?.summary?.trim() || t.decision?.tool || '一个待批准的动作'
})

const tickets = computed(() => buildTickets(nodes.value, workTasks.value))
const changePoints = computed(() => buildChangePoints(tickets.value))
/**
 * 拆票卡上的「按节点指定执行 Agent」行。
 *
 * 数据源与任务 tab 的行**同源**（`changePoints`），不另建一份：同一事实写两遍
 * 必然漂移。这里只挑拆票卡要的四样：节点 id / 票数 / 覆盖的 AC / 当前 Agent。
 */
const splitNodeRows = computed(() =>
  changePoints.value.map((cp) => {
    const first = cp.tickets[0]
    const acs = [...new Set(cp.tickets.flatMap((t) => t.coversAC ?? []))]
    // 与任务 tab 的 groupTicketCount 同一口径：内层票数为 0 时按组内票数算，
    // 否则「一个节点 1 张票」会被报成「0 张票」
    const inner = first?.tickets?.length || cp.tickets.length
    return {
      nodeId: first?.nodeId || cp.key,
      taskId: first?.id || undefined,
      title: cp.title,
      tickets: inner,
      ac: acs.join(' / '),
      agent: first?.agent || '',
    }
  }),
)
const counts = computed(() => ticketCounts(tickets.value))
/** 已经有票离开 planned（在跑/失败/排队/完成）—— 方案页的「去启动」提醒据此收起 */
const workStarted = computed(() => {
  const c = counts.value
  return c.total > 0 && c.planned < c.total
})
const acRowList = computed(() => acRows(req.value, outcome.value, nodes.value, workTasks.value, changePoints.value))
const acStat = computed(() => acCounts(acRowList.value))
const acGroups = computed(() => groupAcceptance(acRowList.value, changePoints.value))
const checks = computed(() => selfChecks(req.value, nodes.value, tickets.value))
const blockers = computed(() => selfCheckBlockers(checks.value))
/** 后端门禁（PublishBlockers）。null 与「缺失」在界面上都等于没有阻断 */
const publishBlocked = computed(() => plan.value?.publish_blocked ?? [])

type SegTone = 'todo' | 'doing' | 'done'
/** 状态词只给读屏与 tooltip；视觉上只有圆点（用户明确要求不要中文描述） */
const TONE_TEXT: Record<SegTone, string> = { todo: '未处理', doing: '处理中', done: '已完成' }
/**
 * 三段状态：方案 / 施工 / 交付。tab 是唯一载体，别再长出第二条轨。
 *
 * 判据只用两样东西：需求状态 + 票与 AC 的完成度。不要在这里叠加「有没有开过会」
 * 这类间接信号 —— 两套判据必然漂移（ADR-0021 的教训）。
 */
const segTones = computed<[SegTone, SegTone, SegTone]>(() => {
  const st = req.value?.status
  const c = counts.value
  const ac = acStat.value
  if (st === 'done') return ['done', 'done', 'done']
  const planDone = docsDone.value >= 4 && c.total > 0
  if (st === 'active') {
    const buildDone = c.total > 0 && c.done + c.cancelled >= c.total
    const build: SegTone = buildDone ? 'done' : 'doing'
    const deliver: SegTone = buildDone ? (ac.all > 0 && ac.ok >= ac.all ? 'done' : 'doing') : 'todo'
    return ['done', build, deliver]
  }
  const planDoing = docsDone.value > 0 || draftNodeCount.value > 0
  return [planDone ? 'done' : planDoing ? 'doing' : 'todo', 'todo', 'todo']
})

/**
 * 仓库体检的未通过项（P0-4）。
 *
 * 只在有问题时出现：未跟踪文件（基线没提交）、无提交、脏工作区、无远端、
 * 运行时目录 `.worktrees/` 没被 git 忽略（worktree 进 status，挡住合并脏检查）。
 * sta 那轮跑到合并才发现「代码全 untracked」，7 张票白做 —— 这条横幅就是为了
 * 让这种事在建需求当天就撞见，而不是交付末期。
 */
const preflightProblems = computed(() => {
  const list = req.value?.preflight?.checks ?? []
  return list
    .filter((c) => !c.ok)
    .map((c) => {
      // 标签是「查什么」，detail 才是结论 —— 有 detail 只报结论，别拼成
      // 「工作区干净：1 处未提交改动」这种自相矛盾的句子。
      const text = c.detail || c.label
      return c.level === 'blocker' ? `[阻塞] ${text}` : text
    })
})
const stage = computed(() => currentStage(draft.value))
const stages = computed(() =>
  buildStages({
    stage: stage.value,
    assertions: draft.value?.assertions,
    nodes: nodes.value,
    // 不传 tickets：这一条只报**文档章**（5 章）。执行进度归「任务」tab 的段状态，
    // 两处都报就又是一个「当前」——轨删掉之后这条尤其要守。

  }),
)
const groupSummary = computed(() => {
  if (!acGroups.value.length) return '还没有分组依据：票链为空时不编分类'
  return '与票链同构：' + acGroups.value.map((g) => `${g.title}（${g.total}）`).join(' · ')
})

/**
 * 空规划：断言与节点都是空的。
 *
 * `PlanDraft` 这一版**没有生成引擎**（后端没有规划会话载体），所以空需求进来
 * 必然停在空 Intent 章。真正能出票的是拆票卡（suggest → 提案 → confirm），
 * 界面必须把这件事说清并给出入口，否则就是死路。
 */
const emptyPlan = computed(() => (draft.value?.assertions?.length ?? 0) === 0 && (draft.value?.nodes?.length ?? 0) === 0)

/** 拆分会话给出的票提案（没确认 → 不进 Task 表） */
const proposalTitles = computed(() =>
  (suggest.value?.proposal?.nodes ?? []).map((n, i) => (n.title || n.temp_id || `#${i + 1}`).trim()),
)
const agentAcCount = computed(() => (req.value?.acceptance ?? []).filter((a) => a.source === 'agent').length)

/**
 * 继承来的规划：draft 是空的，但需求已经有 AC 或票提案。
 *
 * 这是老路径的常态 —— 旧页的 Agent 拆分（`[split]` 会话）与 AC 起草（`[ac]` 会话）
 * 都只写需求（acceptance / suggest-outcome），从不写 PlanDraft。于是自动推进页的
 * 会话永远是空模板，而实际上这条需求已经有 8 条标准和 7 张票提案了。
 *
 * 有值时**不装作在对话**：把需求事件流按发生顺序摊开，每条能点进产生它的会话。
 * 这是读时降级，不落库、不编内容（ADR-0023 第 6 条）。
 */
const inherited = computed(() => {
  if (!emptyPlan.value) return undefined
  const hasContent = (req.value?.acceptance?.length ?? 0) > 0 || proposalTitles.value.length > 0
  if (!hasContent) return undefined
  return {
    trace: buildPlanTrace(req.value?.events),
    proposalTitles: proposalTitles.value,
    agentAcCount: agentAcCount.value,
  }
})

/**
 * 全新需求：连 AC 都是空的、也没票没提案。
 *
 * 判据**不看 `started`**：后端只要有一条 draft 记录就带 `updated_at`，那是「表存在」
 * 不是「有内容」。空 draft 照样是空白需求，四章模板只会有四段空壳。
 */
const blank = computed(
  () =>
    (draft.value?.assertions?.length ?? 0) === 0 &&
    (draft.value?.nodes?.length ?? 0) === 0 &&
    !inherited.value &&
    acStat.value.all === 0 &&
    counts.value.total === 0 &&
    proposalTitles.value.length === 0,
)

const currentTicket = computed(() => {
  const tid = String(route.query.t || '')
  if (!tid) return undefined
  return tickets.value.find((t) => t.id === tid || t.nodeId === tid)
})

const currentTask = computed(() => {
  const t = currentTicket.value
  if (!t) return undefined
  return workTasks.value.find((x) => x.id === t.id)
})

const deliveryVM = computed(() => delivery(tickets.value, acRowList.value))

// ---------------------------------------------------------------- 「你回来时」的变化
//
// 前端本地记 last-seen 时间即可，不需要新接口（原型也这么定的）。
// 首次进入不显示：没有基线时「变了 40 件事」全是噪音。

const SEEN_KEY = () => `pieqi.auto.seen.${id.value}`
const lastSeen = ref(0)
const awayMinutes = ref(0)

function readSeen() {
  const raw = Number(localStorage.getItem(SEEN_KEY()) || 0)
  lastSeen.value = Number.isFinite(raw) ? raw : 0
  awayMinutes.value = lastSeen.value ? Math.max(1, Math.round((Date.now() - lastSeen.value) / 60000)) : 0
}

function writeSeen() {
  try {
    localStorage.setItem(SEEN_KEY(), String(Date.now()))
  } catch {
    /* 隐私模式写不进去：退化成「不显示变化」，不影响主流程 */
  }
}

const changes = computed(() => {
  if (!lastSeen.value) return []
  const list = workTasks.value
    .filter((t) => Date.parse(t.updatedAt) > lastSeen.value)
    .map((t) => {
      const kind: 'wait' | 'bad' | 'ok' =
        t.status === 'waiting_input' ? 'wait' : t.status === 'failed' ? 'bad' : t.status === 'completed' ? 'ok' : 'ok'
      const what =
        t.status === 'waiting_input'
          ? '停下来等你决定'
          : t.status === 'failed'
            ? `失败${t.error ? '：' + t.error.slice(0, 40) : ''}`
            : t.status === 'completed'
              ? `完成${t.diffStat ? `，改了 ${t.diffStat.files} 个文件` : ''}`
              : `状态变为 ${t.status}`
      return { kind, text: `${t.title} ${what}`, at: relTime(t.updatedAt) }
    })
    .slice(0, 6)
  return list
})

// ---------------------------------------------------------------- 动作

function currentDraftBody(next: Partial<{ assertions: PlanAssertion[]; nodes: PlanView['draft']['nodes'] }>) {
  return {
    stage: (draft.value?.stage || '').trim() || stage.value,
    assertions: next.assertions ?? draft.value?.assertions ?? [],
    nodes: next.nodes ?? draft.value?.nodes ?? [],
  }
}

async function patchDraft(next: Partial<{ assertions: PlanAssertion[]; nodes: PlanView['draft']['nodes'] }>) {
  const res = await api.savePlanDraft(id.value, currentDraftBody(next))
  // savePlanDraft 会顺带回门禁结论：答完一条待定 / 接受一条默认，阻断项就变了，
  // 界面必须立刻跟着变，否则会停在「旧原因 + 新状态」的自相矛盾上。
  // 注意不能用 `?? base`：后端「没有阻断」返回的是 `null`（Go 的 nil slice），
  // `null ?? base` 会保留**旧的**阻断数组 —— 表现就是点了「接受默认」门开了、按钮还是灰的。
  const base = plan.value ?? { draft: res.draft }
  plan.value = {
    ...base,
    draft: res.draft,
    publish_blocked: 'publish_blocked' in res ? res.publish_blocked : base.publish_blocked,
  }
  return res
}

// ---------------------------------------------------------------- 拆票动作

const willReplaceOnConfirm = computed(() => activeWorkTasks.value.length > 0)
const hasProgressedWork = computed(() => activeWorkTasks.value.some((t) => t.status !== 'planned'))

/** 让 Agent 拆分。缺分支 → 后端 409，转成 gate 面板（不弹 toast 了事）。 */
async function runSuggest() {
  if (willReplaceOnConfirm.value) {
    const ok = window.confirm(
      `重新拆分将覆盖当前 ${activeWorkTasks.value.length} 张票；确认提案后旧票会废弃。是否继续？`,
    )
    if (!ok) return
  }
  busy.value = true
  suggesting.value = true
  try {
    const res = await api.suggestSplit(id.value, {
      agent: splitAgent.value || undefined,
      model: splitModel.value || undefined,
    })
    suggestTaskId.value = res.task?.id || ''
    gateOpen.value = false
    notify.success(willReplaceOnConfirm.value ? 'Agent 正在重新拆分；确认后覆盖并废弃旧票' : 'Agent 正在拆分需求…')
    await load({ soft: true })
    startPoll()
  } catch (e) {
    suggesting.value = false
    if (e instanceof ApiError && e.status === 409 && e.body?.code === 'integration_branch_required') {
      gateOpen.value = true
      candidateBranch.value = String(e.body.candidate_branch || '')
      notify.success('先登记合入分支再拆')
      return
    }
    notify.error(e instanceof Error ? e.message : '启动拆分失败')
  } finally {
    busy.value = false
  }
}

/**
 * 让 Agent 起草 AC（人看着结果再点一次的路）。
 *
 * 自动链路只跑一次（后端上限），跑完停在 blocked 交回人工；这个按钮不受限。
 * 起草完 AC 会写回需求并自动重跑拆分，所以点完只轮询，不用再点「重新拆分」。
 */
async function runDraftAcceptance() {
  if (draftRunning.value) return
  drafting.value = true
  try {
    const res = await api.draftAcceptance(id.value, {
      agent: splitAgent.value || undefined,
      model: splitModel.value || undefined,
    })
    notify.success('Agent 正在起草验收标准；写完会自动重跑拆分')
    suggestTaskId.value = res.task?.id || suggestTaskId.value
    await load({ soft: true })
    startPoll()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '启动 AC 起草失败')
  } finally {
    drafting.value = false
  }
}

async function onPolishSave(payload: {
  integration_branch: string
  body: string
  acceptance: AcceptanceItem[]
  resuggest: boolean
}) {
  busy.value = true
  try {
    await api.patchRequirement(id.value, {
      integration_branch: payload.integration_branch,
      body: payload.body,
      acceptance: payload.acceptance,
    })
    gateOpen.value = false
    await load({ soft: true })
    notify.success(payload.resuggest ? '已保存，开始重新拆分' : '已保存')
    if (payload.resuggest) {
      busy.value = false
      await runSuggest()
      return
    }
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    busy.value = false
  }
}

function openEditor(nodes: ProposedTaskNode[]) {
  if (!nodes.length) return
  editorNodes.value = nodes.map((n) => ({ ...n, depends_on: [...(n.depends_on || [])] }))
  editorOpen.value = true
}

/**
 * 确认提案：票真的落地成 planned Task。
 *
 * 有旧票时整表替换（replace）；旧票已经开跑则必须 force —— 那是破坏性动作，
 * 二次确认留给用户，不在这里替他决定。
 */
async function confirmProposal(nodes?: ProposedTaskNode[]) {
  const payload = nodes?.length ? nodes : proposalNodes.value
  if (!payload.length) return
  const replace = willReplaceOnConfirm.value
  if (replace) {
    const ok = window.confirm(`确认后将废弃现有 ${activeWorkTasks.value.length} 张票，并以本提案整表替换。是否继续？`)
    if (!ok) return
  }
  let force = false
  if (replace && hasProgressedWork.value) {
    force = window.confirm('已有票开跑或完成。覆盖会废弃这些票（含未合入需求分支的施工）。确定强制覆盖？')
    if (!force) return
  }
  busy.value = true
  try {
    let result
    try {
      result = await api.confirmRequirement(id.value, payload, { replace, force })
    } catch (e) {
      if (e instanceof ApiError && e.status === 400 && String(e.message).includes('max_nodes')) {
        if (!window.confirm(`${e.message}\n\n强制确认？`)) return
        result = await api.confirmRequirement(id.value, payload, { replace, force: true })
      } else {
        throw e
      }
    }
    editorOpen.value = false
    editorNodes.value = []
    suggest.value = undefined
    await load()
    go('tickets')
    notify.success(
      result.abandoned ? `已落地 ${result.tasks?.length ?? 0} 张票，废弃旧票 ${result.abandoned} 张` : '已生成 planned 票',
    )
  } catch (e) {
    const msg = e instanceof Error ? e.message : '确认失败'
    notify.error(msg)
    await load({ soft: true })
  } finally {
    busy.value = false
  }
}

async function discardProposal() {
  busy.value = true
  try {
    await api.discardProposal(id.value)
    suggest.value = undefined
    gateOpen.value = false
    notify.success('已丢弃提案')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '丢弃失败')
  } finally {
    busy.value = false
  }
}

/** 手工补一票：没有票时走 confirm，已有票时走 expand（追加，不覆盖）。 */
async function addTicket() {
  const prompt = addPrompt.value.trim()
  if (!prompt) return
  busy.value = true
  try {
    const payload: ProposedTaskNode[] = [
      {
        temp_id: 'n1',
        title: addTitle.value.trim() || undefined,
        prompt,
        covers_ac: (req.value?.acceptance ?? []).filter((a) => !a.deferred).map((a) => a.id),
      },
    ]
    if (activeWorkTasks.value.length > 0) await api.expandRequirement(id.value, payload)
    else await api.confirmRequirement(id.value, payload)
    addTitle.value = ''
    addPrompt.value = ''
    adding.value = false
    await load()
    notify.success('已补一张票')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '补票失败')
  } finally {
    busy.value = false
  }
}

/** 缺 agent 的票 → 选 agent 后启动（与新建任务同一个面板） */
function startTicket(ticket: { id: string }) {
  const t = workTasks.value.find((x) => x.id === ticket.id)
  if (!t) {
    notify.error('这张票还没生成任务，等它启动后再试')
    return
  }
  startTarget.value = t
}
async function onPlannedStarted() {
  startTarget.value = null
  await load({ soft: true })
}

// ---------------------------------------------------------------- 验收 / Issue

async function saveAcceptance(items: AcceptanceItem[]) {
  busy.value = true
  try {
    await api.patchRequirement(id.value, { acceptance: items })
    await load({ soft: true })
    docRef.value?.done()
    notify.success(`验收标准已保存（${items.length} 条）`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    busy.value = false
  }
}

// 第 2 章的产物是 requirement.md，但拆票 covers_ac、验收分母、交付 tab 都读系统里的
// Acceptance 列表 —— 文档 31 条而库里 0 条时，界面显示「零 AC」、拆票 fail-closed。
// 这个入口就是那条落地通道；只合并「文本 + 所属 UC」，人验结论与证据原样保留。
async function importAcceptance() {
  busy.value = true
  try {
    const r = await api.importAcceptanceFromDoc(id.value)
    await load({ soft: true })
    const parts = [`新增 ${r.added} 条`, `更新 ${r.updated} 条`]
    if (r.unchanged) parts.push(`未变 ${r.unchanged} 条`)
    notify.success(`已按 requirement.md 对齐验收标准：${parts.join('、')}`)
    if (r.orphans?.length) {
      notify.push(
        `有 ${r.orphans.length} 条在文档里已不存在（${r.orphans.slice(0, 3).join('、')}${r.orphans.length > 3 ? '…' : ''}），先用「编辑标准」核对再决定删不删`,
        'info',
      )
    }
    if (r.no_uc?.length) {
      notify.push(
        `${r.no_uc.length} 条 AC 没挂 UseCase：${r.no_uc.slice(0, 3).join('、')}，第 3 章逐条覆盖时会缺分组`,
        'info',
      )
    }
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '从文档导入失败')
  } finally {
    busy.value = false
  }
}

/** 第 4 章产物在、系统里还没有执行节点 —— 这时「按文档生成节点」才有意义 */
const canImportTasks = computed(
  () =>
    docs.value.some((d) => d.name === 'tasks.md' && d.exists) &&
    !(plan.value?.draft?.nodes?.length ?? 0),
)

async function importTasks() {
  // 与自动同步同一个实现（幂等）：文档没变就不写，解析失败要说清是哪一列的问题。
  await syncDocsNow(true)
  if (docSync.value?.parse_error) {
    notify.error(`tasks.md 解析失败：${docSync.value.parse_error}`)
    return
  }
  const blockers = docSync.value?.blockers ?? []
  if (blockers.length) {
    notify.push(`发布成计划前还差：${blockers.slice(0, 2).join('；')}`, 'info')
  }
}

/**
 * 给节点派角色。
 *
 * 发布门禁硬性要求每个节点有 role（`node N1: role required`），而 tasks.md 里
 * 推不出角色 —— 一封文档说不清「这次改动归后端还是测试」。所以导入后必须留一个
 * 人选的口子，否则 draft 永远发不出去。
 */
async function setNodeRole(nodeId: string, role: string) {
  const nodes = (plan.value?.draft?.nodes ?? []).map((n) =>
    n.node_id === nodeId ? { ...n, role, role_source: 'manual' as const } : n,
  )
  if (!nodes.some((n) => n.node_id === nodeId)) return
  busy.value = true
  try {
    await patchDraft({ nodes })
    notify.success(`${nodeId} 设为${roleLabel(role)}`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '设角色失败')
  } finally {
    busy.value = false
  }
}

/** 开工前改执行 Agent/模型：写 draft 节点；已物化的 planned 票再打 planned-config */
async function setTicketExec(payload: {
  nodeId: string
  taskId?: string
  agent: string
  model: string
}) {
  const nodes = (plan.value?.draft?.nodes ?? []).map((n) =>
    n.node_id === payload.nodeId
      ? { ...n, agent: payload.agent || undefined, model: payload.model || undefined }
      : n,
  )
  if (!nodes.some((n) => n.node_id === payload.nodeId)) return
  busy.value = true
  try {
    if (payload.agent) await agentStore.loadModels(payload.agent)
    await patchDraft({ nodes })
    if (payload.taskId) {
      const task = await setPlannedConfig(payload.taskId, {
        agent: payload.agent,
        model: payload.model,
      })
      tasks.value = tasks.value.map((t) => (t.id === task.id ? task : t))
    }
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '改执行 Agent 失败')
  } finally {
    busy.value = false
  }
}

watch(
  () =>
    tickets.value
      .map((t) => t.agent)
      .filter(Boolean)
      .join(','),
  (csv) => {
    for (const a of new Set(csv.split(',').filter(Boolean))) void agentStore.loadModels(a)
  },
)

async function setGroupExec(payload: { nodeIds: string[]; agent: string }) {
  const want = new Set(payload.nodeIds)
  const nodes = (plan.value?.draft?.nodes ?? []).map((n) =>
    want.has(n.node_id) ? { ...n, agent: payload.agent, model: undefined } : n,
  )
  busy.value = true
  try {
    await patchDraft({ nodes })
    const planned = tasks.value.filter(
      (t) => t.status === 'planned' && t.nodeId && want.has(t.nodeId),
    )
    for (const t of planned) {
      const updated = await setPlannedConfig(t.id, { agent: payload.agent, model: '' })
      tasks.value = tasks.value.map((x) => (x.id === updated.id ? updated : x))
    }
    notify.success(`本组 ${payload.nodeIds.length} 票 → ${payload.agent}`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '批量改 Agent 失败')
  } finally {
    busy.value = false
  }
}

async function verifyAC(acId: string, pass: boolean) {
  busy.value = true
  try {
    await api.humanVerifyAC(id.value, acId, pass)
    await load({ soft: true })
    notify.success(pass ? `${acId} 记为人工通过` : `${acId} 记为人工不通过`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '人验失败')
  } finally {
    busy.value = false
  }
}

async function openIssue(payload: { title: string; severity: 'blocker' | 'major' | 'minor' }) {
  busy.value = true
  try {
    await api.openIssue(id.value, { title: payload.title, severity: payload.severity })
    await load({ soft: true })
    notify.success('已开立 Issue')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '开立失败')
  } finally {
    busy.value = false
  }
}

async function confirmFix(issueId: string) {
  busy.value = true
  try {
    await api.confirmIssueFix(issueId)
    await load({ soft: true })
    notify.success('已派修')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '派修失败')
  } finally {
    busy.value = false
  }
}

async function resolveIssue(issueId: string) {
  busy.value = true
  try {
    await api.resolveIssue(issueId)
    await load({ soft: true })
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '解决失败')
  } finally {
    busy.value = false
  }
}

/**
 * 过门：把 `draft.stage` 写到下一章。
 *
 * 后端没有 runner，过门只能人点头 —— 不点就永远停在这一章（`currentStage` 只在
 * assertions/nodes 刚出现时能推一次）。这是**临时的桥**：runner 落地后删掉，
 * 改回自动切章。写的是真实字段，不是前端状态。
 */
async function advanceStage() {
  const next = nextChapter(stage.value)
  if (!next) return
  busy.value = true
  try {
    await api.savePlanDraft(id.value, { ...currentDraftBody({}), stage: next })
    await load()
    notify.success(`已过门：${chapterDef(next).label}`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '过门失败')
  } finally {
    busy.value = false
  }
}

/** 回答一条待定：open_question → decision。这是真实的状态推进，门禁会跟着变。 */
async function answer(q: AssertionVM, choice: string, label: string) {
  busy.value = true
  try {
    const list = (draft.value?.assertions ?? []).map((a) =>
      a.id === q.id
        ? {
            ...a,
            kind: 'decision',
            blocks_publish: false,
            accepted_by: 'you',
            text: `${a.text}（${choice} · ${label}）`,
          }
        : a,
    )
    await patchDraft({ assertions: list })
    notify.success(`已定：${label}`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    busy.value = false
  }
}

/**
 * 接受 agent 替你填的默认（assumption → accepted_risk）。
 *
 * 不接这一步会变成死结：后端门禁卡的是 `assumption needs accepted_risk`，
 * 而前端那四项自检（AC 覆盖 / 无环 / 有验法 / 预览）全是绿的 —— 界面就成了
 * 「全绿但点不动」。所以按钮必须真的能把这个标记写回去。
 */
async function acceptDefaults() {
  busy.value = true
  try {
    const list = (draft.value?.assertions ?? []).map((a) =>
      a.kind === 'assumption' && !a.accepted_risk
        ? { ...a, accepted_risk: true, accepted_by: 'you', blocks_publish: false }
        : a,
    )
    await patchDraft({ assertions: list })
    notify.success('已接受这些默认，门禁重新判定')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    busy.value = false
  }
}

/** 自由输入：落成一条 assumption。这是「规划会话载体」缺位时的最小可用替代。 */
async function sendText(text: string) {
  busy.value = true
  try {
    const item: PlanAssertion = {
      id: `A-${Date.now().toString(36)}`,
      kind: 'assumption',
      text,
      blocks_publish: false,
    }
    await patchDraft({ assertions: [...(draft.value?.assertions ?? []), item] })
    notify.success('已加入这一章（按假设记录，未过门）')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    busy.value = false
  }
}

/** 确认改动点：publish → 物化 → 补 agent → 启动。一步一个结果，卡在哪直接说。 */
async function confirmAndStart() {
  busy.value = true
  // 重试要先清掉上一次的失败标记，否则横幅会一直停在「卡在某步」。
  startFailStep.value = ''
  try {
    const res = await api.startPlan(id.value, { actor: 'you' })
    startSteps.value = res.steps ?? []
    await load()
    if (res.already_started) {
      go('tickets')
      notify.success('票已经在执行，没有重复生成')
      return
    }
    const bad = res.steps?.find((s) => !s.ok)
    if (bad) {
      // 失败留在页面上（横幅摊开四步回执），toast 只负责看一眼就知道出事。
      startFailStep.value = bad.label
      notify.error(`${bad.label}失败：${bad.detail ?? '原因未知'}`)
      return
    }
    // 不把人甩去任务 tab：回执就地说清「刚才那一下生效了」，3 秒后自己收起转施工。
    // 想去票表点轨上的施工段 —— 那里本来就有入口。
    openReceipt()
    const n = res.started ?? 0
    notify.success(n > 0 ? `已确认，${n} 张票开始执行，其余按依赖排队` : '已确认，票已生成（等依赖满足后自动接上）')
  } catch (e) {
    const msg = e instanceof Error ? e.message : '确认失败'
    // 服务端在错误体里带回已完成的步骤，用它说清卡在哪一步
    const steps = (e as { body?: { steps?: { key: string; label: string; ok: boolean; skipped?: boolean; detail?: string }[] } }).body?.steps
    if (steps?.length) startSteps.value = steps
    const bad = steps?.find((s) => !s.ok)
    startFailStep.value = bad?.label || '开始执行'
    notify.error(bad ? `${bad.label}失败：${bad.detail ?? msg}` : msg)
    await load()
  } finally {
    busy.value = false
  }
}

async function verifyDone() {
  busy.value = true
  try {
    await api.markRequirementDone(id.value)
    await load()
    notify.success('需求已验收通过')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '验收失败')
  } finally {
    busy.value = false
  }
}

function openTicket(nodeOrId: string) {
  const t = tickets.value.find((x) => x.nodeId === nodeOrId || x.id === nodeOrId)
  if (!t) return
  if (!t.id) {
    notify.error('这张票还没生成会话（排队中）—— 等它启动后再点')
    return
  }
  go('ticket', { t: t.id })
}

function openFullSession() {
  if (currentTask.value) router.push(`/sessions/${currentTask.value.id}`)
}

/** 重跑仓库体检：仓库状态会变（基线补提交了 / 又多了一堆生成物）。 */
async function rerunPreflight() {
  busy.value = true
  try {
    await api.rerunPreflight(id.value)
    await load({ soft: true })
    notify.success(preflightProblems.value.length ? '体检完成，问题见上方提示' : '仓库体检通过')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '体检失败')
  } finally {
    busy.value = false
  }
}

/** 回需求列表（这一页就是需求页，没有「旧版」可回） */
function backToRequirement() {
  router.push('/requirements')
}

/** 新建需求：带上当前需求的项目路径（ADR-0021：同一个仓库里继续加） */
function newRequirement() {
  router.push(newRequirementTarget(req.value?.project_path))
}

/** 顶部「更多」：点完一项就收起（details 自己不会关） */
const moreRef = ref<HTMLDetailsElement | null>(null)
function closeMore() {
  if (moreRef.value) moreRef.value.open = false
}

/** 规划记录里点「看会话」：那条会话（拆分 / AC 起草）自己的原文页 */
function openSession(taskId: string) {
  router.push(`/sessions/${taskId}`)
}

// 离开时记下时间点：下一次回来据此算「变了什么」
watch(
  () => tasks.value.map((t) => t.updatedAt).join(','),
  () => writeSeen(),
)
onMounted(readSeen)

const tabs = computed(() => {
  const [plan, build, deliver] = segTones.value
  const list: { key: ViewKey; label: string; tone?: SegTone }[] = [
    { key: 'session', label: '方案', tone: plan },
    { key: 'tickets', label: '任务', tone: build },
    { key: 'delivery', label: '交付', tone: deliver },
    { key: 'spec', label: '说明' },
  ]
  return list
})

/**
 * 进需求时默认落在「最需要你介入」的那一段。
 * 判据与 segTones 同源：方案没收口 → 方案；施工没收口 → 任务；其余 → 交付。
 * 带 ?v= 进来（分享链接、返回上一页）时不抢用户的落点。
 */
const defaultView = computed<ViewKey>(() => {
  const [plan, build] = segTones.value
  if (plan !== 'done') return 'session'
  if (build !== 'done') return 'tickets'
  return 'delivery'
})
</script>

<template>
  <div class="ap">
    <div class="ap-shell">
      <div class="ap-top">
        <button class="link" type="button" @click="backToRequirement">← 需求列表</button>
        <span class="ttl">{{ req?.title || '需求' }}</span>
        <span v-if="req?.project_path" class="sub">{{ req.project_path }}</span>
        <span v-if="req?.integration_branch" class="sub" style="font-family: var(--font-mono, ui-monospace, monospace)">{{ req.integration_branch }}</span>
        <!-- 顶部只留「更多」一个出口：流程包 / 新建需求 / 刷新都是低频动作，
             平铺成四个链接会和页面里真正的下一步抢注意力。 -->
        <span class="sp">
          <details ref="moreRef" class="apmore">
            <summary class="link" aria-label="更多操作">⋯</summary>
            <div class="apmore-menu">
              <button v-if="req?.workflow_id" class="mitem" type="button" data-testid="auto-pack" @click="closeMore(); openPack()">
                流程包
              </button>
              <button class="mitem" type="button" data-testid="auto-new-requirement" @click="closeMore(); newRequirement()">
                ＋ 新建需求
              </button>
              <button class="mitem" type="button" @click="closeMore(); load()">刷新</button>
            </div>
          </details>
        </span>
      </div>

      <div v-if="preflightProblems.length" class="sb warn" data-role="preflight">
        <span class="dot" />仓库体检：{{ preflightProblems.join('；') }}
        <span class="sp">
          <button class="link" type="button" :disabled="busy" @click="rerunPreflight">重新体检</button>
        </span>
      </div>

      <!-- 三态要占住内容区：失败时只留顶部一条、下面整片空白，人会以为需求没了 -->
      <template v-if="failed">
        <div class="cvfail" data-state="error" role="alert">
          <div class="cvfail-t">读不出这条需求</div>
          <div class="cvfail-d">{{ failed }}</div>
          <button class="btn primary" type="button" @click="load()">重试</button>
        </div>
      </template>

      <template v-else-if="loading">
        <div class="cvload" data-state="loading" aria-busy="true">
          <div class="skrow" />
          <div class="skrow w70" />
          <div class="skrow" />
        </div>
      </template>

      <template v-else-if="req">
        <!-- 空规划：不再让人「去旧版」。能出票的就是下面这张拆票卡，
             这里只负责说清「为什么现在是空的」，别让人以为卡住了。
             全新需求（blank）不显示：拆票卡已经把下一步说清了，再说一遍是噪音。 -->
        <div v-if="emptyPlan && !inherited && !blank" class="sb note" data-role="empty-plan">
          <span class="dot" />
          <span>
            这条需求还没有规划内容（没有断言、没有节点）。{{ acStat.all ? `已有 ${acStat.all} 条验收标准，` : '' }}
            直接在会话末尾让 Agent 拆分，或去需求文档把标准写全。
          </span>
        </div>

        <!-- 态势不再单开一条轨：三段状态由 tab 上的圆点承担（方案 / 任务 / 交付），
             章条只报文档章。一句话不在两个高度各说一遍。 -->
        <!-- 继承来的规划没有章可指：bar 会写「Intent 当前 · 0 条」，
             而实际上 8 条标准已定、7 张票待确认。宁可不出这条 bar。 -->
        <ApStageBar v-if="!inherited && !blank" :items="stages" />
        <div class="cvtabs">
          <button
            v-for="t in tabs"
            :key="t.key"
            class="cvtab"
            :class="{ on: view === t.key || (view === 'ticket' && t.key === 'tickets') }"
            :data-tone="t.tone"
            :aria-label="t.tone ? `${t.label} ${TONE_TEXT[t.tone]}` : t.label"
            type="button"
            @click="go(t.key)"
          >
            {{ t.label }}<span v-if="t.tone" class="segdot" :data-tone="t.tone" aria-hidden="true" />
          </button>
          <!-- 右栏在窄屏隐藏（它会挤成竖排），入口跟着消失 ⇒ 文档与 AC 够不到。
               这里补一个窄屏专用入口，桌面仍只由右栏提供，不用两处。 -->
          <button
            class="cvside-open"
            :class="{ 'doc-anywhere': blank }"
            type="button"
            aria-label="文档与验收标准"
            @click="openDocDrawer($event)"
          >
            <span aria-hidden="true" style="margin-right: 4px">▤</span>文档
          </button>
          <span v-if="view === 'session' && draft" class="cvconv">
            {{ acStat.all }} 条标准 · {{ acStat.pending }} 条未确认
          </span>
        </div>

        <SessionView
          v-if="view === 'session'"
          :stage="stage"
          :req-body="req?.body"
          :assertions="assertions"
          :ac-rows="acRowList"
          :ac-counts="acStat"
          :group-summary="groupSummary"
          :change-points="changePoints"
          :tickets="tickets"
          :checks="checks"
          :blockers="blockers"
          :publish-blocked="publishBlocked"
          :solution-preference="req?.solution_preference"
          :solution-idea="req?.solution_idea"
          :inherited="inherited"
          :blank="blank"
          :starting="busy"
          :plan-session="
            planTask
              ? { id: planTask.id, status: planTask.status, title: planTask.title, agent: planTask.agent }
              : null
          "
          :plan-busy="planBusy"
          :plan-agent="planAgent"
          :plan-model="planModel"
          :plan-catalog="catalog"
          :plan-models="planModels"
          :plan-models-loaded="planModelsLoaded"
          :docs="docs"
          @answer="answer"
          @send="sendText"
          @start="confirmAndStart"
          @advance="advanceStage"
          @accept-defaults="acceptDefaults"
          @open-doc="openDocDrawer()"
          @open-tickets="go('tickets')"
          @open-session="openSession"
          @start-plan="startPlan"
          @open-plan="openSession"
          @open-doc-file="openDocFile"
          @open-doc-pane="openDocDrawer()"
          @update:plan-agent="planAgent = $event"
          @update:plan-model="planModel = $event"
        >
          <!-- 方案页不放「启动」：开工属于施工段，按钮在「任务」tab。
               拆票与「谁来做」都在下面那张拆票卡里（会话流末尾），
               同屏不出现第二个实心主按钮。 -->
          <template #split>
            <ApSplitCard
              v-model:agent="splitAgent"
              v-model:model="splitModel"
              :phase="splitPhase"
              :gate-mode="gateMode"
              :catalog="catalog"
              :models="splitModels"
              :models-loaded="splitModelsLoaded"
              :busy="busy"
              :nodes="proposalNodes"
              :block="block"
              :branch="req?.integration_branch || ''"
              :candidate-branch="candidateBranch"
              :body="req?.body || ''"
              :acceptance="req?.acceptance"
              :drafting="draftRunning"
              :has-tasks="willReplaceOnConfirm"
              :session-id="splitSessionId"
              :awaiting="splitAwaiting"
              :planned-nodes="draft?.nodes?.length || 0"
              :planned-tickets="draftTicketCount"
              :node-rows="splitNodeRows"
              :ac-total="req?.acceptance?.length || 0"
              :preferred-agent="preferredAgentName"
              :started="workStarted"
              @suggest="runSuggest"
              @draft="runDraftAcceptance"
              @save="onPolishSave"
              @discard="discardProposal"
              @confirm="openEditor(proposalNodes)"
              @edit-acceptance="openDocDrawer()"
              @open-session="openSession"
              @open-tickets="go('tickets')"
            />
          </template>
        </SessionView>

        <template v-else-if="view === 'tickets'">
          <!-- 「开工」只在这一个地方：方案页已经把拆票和「谁来做」做完了，
               这里只剩按下去。不再用 planSegDone 兜门 —— 方案页没卡之后，
               那会把「方案未收口但后端说可开工」的状态变成没有入口。 -->
          <div v-if="actionState" class="cvact cvact-page">
            <ApOverviewAction
              :state="actionState"
              :nodes="draftNodeCount"
              :tickets="draftTicketCount"
              :blockers="publishBlocked"
              :fail-step="startFailStep"
              :steps="startSteps"
              :busy="busy || syncBusy"
              :preferred-agent="preferredAgentName"
              :missing-agent-count="missingExecAgentCount"
              :on-tickets-page="true"
              @start="confirmAndStart"
              @retry="confirmAndStart"
              @open-doc="openDocFile('tasks.md')"
              @open-settings="router.push('/settings')"
              @open-tickets="go('tickets')"
              @dismiss="receiptOpen = false"
            />
          </div>
          <TicketsView
          :change-points="changePoints"
          :tickets="tickets"
          :counts="counts"
          :proposal-count="proposalTitles.length"
          :delivery="deliveryVM"
          :finished="req?.status === 'done'"
          :changes="changes"
          :away-minutes="awayMinutes"
          :result="{
            previewUrl: undefined,
            files: tasks.reduce((n, t) => n + (t.diffStat?.files ?? 0), 0) || undefined,
            additions: tasks.reduce((n, t) => n + (t.diffStat?.additions ?? 0), 0),
            deletions: tasks.reduce((n, t) => n + (t.diffStat?.deletions ?? 0), 0),
          }"
          :on-open-ticket="(t) => openTicket(t.nodeId)"
          :on-open-plan="() => go('session')"
          @verify="go('delivery')"
          @merge-help="go('delivery')"
          @confirm-proposal="openEditor(proposalNodes)"
          @start-ticket="startTicket"
          @add-ticket="adding = true"
          :can-import-tasks="canImportTasks"
          :catalog="catalog"
          :models-of="(a: string) => agentStore.modelsOf(a)"
          @import-tasks="importTasks"
          @set-role="setNodeRole"
          @set-exec="setTicketExec"
          @set-group-exec="setGroupExec"
          />
        </template>

        <DeliveryView
          v-else-if="view === 'delivery'"
          :delivery="deliveryVM"
          :outcome="outcome"
          :issues="req?.issues ?? []"
          :branch="req?.integration_branch"
          :project-path="req?.project_path"
          :finished="req?.status === 'done'"
          :busy="busy"
          :capacity-blocked="capacity.blocked"
          :capacity-count="capacity.high_stakes_pending"
          :git="gitStatus"
          :metrics="metrics"
          :cleanup-plan="cleanupPlan"
          :cleanup-busy="cleanupBusy"
          @mark-done="verifyDone"
          @open-issue="openIssue"
          @confirm-fix="confirmFix"
          @resolve="resolveIssue"
          @open-doc="openDocDrawer()"
          @merge="mergeBranch"
          @preview-cleanup="previewCleanup"
          @run-cleanup="runCleanup"
          @batch-verify="batchVerify"
        />

        <TicketView
          v-else-if="view === 'ticket' && currentTask && currentTicket"
          :task="currentTask"
          :ticket="currentTicket"
          :ac-rows="acRowList.filter((r) => currentTicket!.coversAC.includes(r.id))"
          :prereq="tickets.filter((x) => currentTicket!.dependsOn.includes(x.nodeId))"
          :on-back="() => go('tickets')"
          :on-open-full="openFullSession"
          @decide="notify.push('审批在完整会话里提交（这里只读）', 'info')"
          @resolve-fail="notify.push('验不过的处置需要后端先支持补票，已记录这条选择', 'info')"
          @send="notify.push('请在完整会话里继续对话', 'info')"
        />

        <SpecView v-else-if="view === 'spec'" />

        <div v-else class="pad">
          <p class="empty-note">没有这张票（可能已被删除或还未生成会话）。</p>
          <button class="btn ghost" type="button" @click="go('tickets')">回任务列表</button>
        </div>
      </template>

      <!-- 四份规划文档的全文：原文照贴，不做 markdown 渲染（半截语法会显示成乱码） -->
      <Modal
        :open="!!docPreview"
        :title="docPreview?.name || '规划文档'"
        max-width="max-w-3xl"
        @close="docPreview = null"
      >
        <pre class="docpre">{{ docPreview?.text }}</pre>
      </Modal>

      <!-- 流程包：显示 / 预览 DoD / 更换（票全 planned 时才允许换） -->
      <Modal :open="packOpen" title="流程包" max-width="max-w-2xl" @close="packOpen = false">
        <div style="display: flex; flex-direction: column; gap: 10px; font-size: 13px">
          <div v-if="packDetail">
            <div style="font-weight: 600">{{ packDetail.label }} @{{ packDetail.version }}</div>
            <div style="font-size: 11.5px; color: var(--text3); margin-top: 2px">
              {{ packDetail.short_label || packDetail.id }}
              <template v-if="req?.path"> · {{ req.path.toUpperCase() }}</template>
            </div>
            <!-- 步骤条按四章展开：规划段就是页面上那四章，执行段才是票 -->
            <div v-if="packStepGroups.length" class="stepgrp">
              <div v-for="g in packStepGroups" :key="g.key">
                <div v-if="g.title" class="stepgrp-h">{{ g.title }}</div>
                <ol class="steps">
                  <li v-for="s in g.steps" :key="s.id">{{ s.label }}</li>
                </ol>
              </div>
            </div>
          </div>
          <p v-else style="margin: 0; color: var(--text3); font-size: 12px">这条需求没有绑定流程包（走内置默认）。</p>

          <p v-if="!canChangePack" class="dlg-warn">
            已有开跑或完成的票：<b>禁止换包</b>，换了会与既有施工冲突。要换请新建一条对照需求。
          </p>
          <p v-else class="dlg-hint">换包后要重新拆分，票会按新包的 DoD 与节点上限重出。</p>

          <div style="border-top: 1px solid rgb(var(--color-border-subtle)); padding-top: 8px">
            <div style="font-size: 11px; color: var(--text3); margin-bottom: 6px">可选流程包</div>
            <button
              v-for="w in packList"
              :key="w.id"
              type="button"
              class="dlg-pick"
              :class="{ cur: w.id === req?.workflow_id }"
              :disabled="!canChangePack || packBusy"
              @click="changePack(w.id)"
            >
              <span>{{ w.label }} @{{ w.version }}</span>
              <span v-if="w.id === req?.workflow_id" class="dlg-cur">当前</span>
            </button>
          </div>

          <details v-if="packDetail?.dod_implement || packDetail?.dod_test">
            <summary style="cursor: pointer; font-size: 11.5px; color: var(--text3)">预览 DoD</summary>
            <pre class="dlg-pre">{{ (packDetail?.dod_implement || '') + '\n---\n' + (packDetail?.dod_test || '') }}</pre>
          </details>
        </div>
      </Modal>

      <!-- 泳道编辑器：复用旧页那一套（改 agent/model、加票删票、调依赖），两处用同一份 -->
      <Modal :open="editorOpen" title="逐张看并确认" max-width="max-w-5xl" @close="editorOpen = false">
        <SplitProposalEditor
          :nodes="editorNodes"
          :busy="busy"
          :confirm-label="willReplaceOnConfirm ? '覆盖并落地（废弃旧票）' : '落地为 planned'"
          @confirm="confirmProposal"
          @discard="discardProposal"
        />
      </Modal>

      <Modal :open="adding" title="手工补一票" max-width="max-w-lg" @close="adding = false">
        <div style="display: flex; flex-direction: column; gap: 8px">
          <input v-model="addTitle" class="dlg-in" placeholder="票标题（可选）" aria-label="票标题" />
          <textarea v-model="addPrompt" class="dlg-in" rows="4" placeholder="这一票要 agent 做什么" aria-label="票内容" />
          <p style="margin: 0; font-size: 11.5px; color: var(--text3); line-height: 1.6">
            {{ activeWorkTasks.length ? `已有 ${activeWorkTasks.length} 张票：这次按追加（expand）落地，不会覆盖。` : '现在还没有票：这次会成为第一张 planned 票。' }}
          </p>
          <div style="display: flex; gap: 8px; justify-content: flex-end">
            <button class="btn text" type="button" @click="adding = false">取消</button>
            <button class="btn primary" type="button" :disabled="busy || !addPrompt.trim()" @click="addTicket">
              {{ busy ? '落地中…' : '补一张票' }}
            </button>
          </div>
        </div>
      </Modal>

      <Modal
        :open="!!startTarget"
        :title="startTarget ? `启动：${startTarget.title}` : '启动'"
        max-width="max-w-md"
        @close="startTarget = null"
      >
        <PlannedStartPanel
          v-if="startTarget"
          :task-id="startTarget.id"
          :agent="startTarget.agent"
          :model="startTarget.model"
          :docked="false"
          @started="onPlannedStarted"
        />
      </Modal>
    </div>

    <!-- 文档与 AC：从 tab 降为抽屉。删 tab 的前提是这里有落点，
         否则「按默认 / 待你定」这些编辑动作会无处可去。 -->
    <div
      v-if="docDrawer"
      ref="docDrawerEl"
      class="apdrawer"
      role="dialog"
      aria-modal="true"
      aria-label="需求文档与验收标准"
      @keydown="onDocDrawerKey"
    >
      <div class="apdrawer-mask" @click="docDrawer = false" />
      <div class="apdrawer-b">
        <button class="apdrawer-x" type="button" aria-label="关闭" @click="docDrawer = false">×</button>
<DocView
          v-if="docDrawer"
          ref="docRef"
          :rows="acRowList"
          :counts="acStat"
          :groups="acGroups"
          :state-label="stage === 'requirement' ? '起草中' : '已冻结'"
          :acceptance="req?.acceptance"
          :busy="busy"
          :on-back="() => (docDrawer = false)"
          back-label="← 关闭"
          @save="saveAcceptance"
          @verify="verifyAC"
          @import-doc="importAcceptance"
        />

              </div>
    </div>
  </div>
</template>

<style scoped>
/* 弹窗里的输入框：与 ap 的控件同尺寸，不引 tailwind 的 form-input（两套粗细会打架） */
.dlg-in {
  width: 100%;
  padding: 6px 9px;
  border: 1px solid rgb(var(--color-border));
  border-radius: 8px;
  background: rgb(var(--color-surface));
  color: rgb(var(--color-text));
  font-size: 13px;
  line-height: 1.6;
  resize: vertical;
}
.dlg-in:focus {
  outline: none;
  border-color: rgb(var(--color-accent));
  box-shadow: 0 0 0 3px rgb(var(--color-accent) / 0.12);
}
.dlg-warn {
  margin: 0;
  padding: 7px 10px;
  border: 1px solid rgb(var(--color-warning) / 0.3);
  border-radius: 8px;
  background: rgb(var(--color-warning) / 0.08);
  color: rgb(var(--color-warning));
  font-size: 12px;
  line-height: 1.6;
}
/* 文档全文预览：原样显示，保留换行 */
.docpre {
  margin: 0;
  max-height: 62vh;
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.7;
  white-space: pre-wrap;
  word-break: break-word;
  color: rgb(var(--color-text-secondary));
}

/* 流程包步骤：规划段用章名，执行段才是票，两段分开看 */
.stepgrp {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 8px 0 0;
}
.stepgrp-h {
  margin-bottom: 2px;
  font-size: 11px;
  color: rgb(var(--color-text-tertiary));
}
.steps {
  margin: 0;
  padding-left: 18px;
  font-size: 12px;
  color: rgb(var(--color-text-secondary));
  line-height: 1.8;
}
.dlg-hint {
  margin: 0;
  font-size: 11.5px;
  color: rgb(var(--color-text-tertiary));
  line-height: 1.6;
}
.dlg-pick {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 7px 10px;
  margin-bottom: 4px;
  border: 1px solid rgb(var(--color-border));
  border-radius: 8px;
  background: rgb(var(--color-surface));
  color: rgb(var(--color-text));
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}
.dlg-pick:hover:not(:disabled) {
  border-color: rgb(var(--color-accent));
  background: rgb(var(--color-accent) / 0.06);
}
.dlg-pick:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.dlg-pick.cur {
  border-color: rgb(var(--color-accent));
}
.dlg-cur {
  margin-left: auto;
  font-size: 10.5px;
  color: rgb(var(--color-accent));
}
.dlg-pre {
  max-height: 220px;
  overflow: auto;
  margin: 6px 0 0;
  padding: 8px 10px;
  border: 1px solid rgb(var(--color-border-subtle));
  border-radius: 8px;
  background: rgb(var(--color-surface-inset));
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 11px;
  line-height: 1.7;
  white-space: pre-wrap;
}
</style>
