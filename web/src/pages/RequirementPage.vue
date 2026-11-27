<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import ContentColumn from '@/components/layout/ContentColumn.vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Select from '@/components/ui/Select.vue'
import Textarea from '@/components/ui/Textarea.vue'
import Spinner from '@/components/ui/Spinner.vue'
import { useResponsive } from '@/composables/useResponsive'
import ModelPicker from '@/features/session/components/ModelPicker.vue'
import PlannedStartPanel from '@/features/session/components/PlannedStartPanel.vue'
import PlanEngineeringPanel from '@/features/requirement/PlanEngineeringPanel.vue'
import SplitBlockedPanel from '@/features/requirement/SplitBlockedPanel.vue'
import SplitProposalEditor from '@/features/requirement/SplitProposalEditor.vue'
import SplitSuggestSessionEmbed from '@/features/requirement/SplitSuggestSessionEmbed.vue'
import Modal from '@/components/ui/Modal.vue'
import type { Task } from '@/types/task'
import { newRequirementTarget } from '@/features/requirement/newRequirementTarget'
import * as api from '@/services/api/requirements'
import { getSettings } from '@/services/api/settings'
import {
  getReviewCapacity,
  getWorkflow,
  listWorkflows,
  type WorkflowDetail,
  type WorkflowSummary,
} from '@/services/api/workflows'
import { useAgentStore } from '@/stores/agent'
import { useNotificationStore } from '@/stores/notification'
import { useRequirementStore } from '@/stores/requirement'
import type { AcceptanceItem, ProposedTaskNode, SplitBlock, SuggestOutcomeKind } from '@/types/requirement'
import { ApiError } from '@/services/api/client'

const route = useRoute()
const router = useRouter()
const store = useRequirementStore()
const agentStore = useAgentStore()
const notify = useNotificationStore()
const { isWide } = useResponsive()

const id = computed(() => String(route.params.id || ''))

const proposal = ref<{ nodes: ProposedTaskNode[] } | null>(null)
const block = ref<SplitBlock | null>(null)
const outcomeKind = ref<SuggestOutcomeKind>('none')
/** 入口闸（缺分支 409）；与 agent blocked 共用 SplitBlockedPanel */
const gateOpen = ref(false)
const candidateBranch = ref('')
const suggestTaskId = ref('')
const suggesting = ref(false)
let pollTimer: ReturnType<typeof setInterval> | null = null

const busy = ref(false)
const nodePrompt = ref('')
const nodeTitle = ref('')
const issueTitle = ref('')
const issueSeverity = ref<'blocker' | 'major' | 'minor'>('major')

/** 任务图「缺 agent」→ 同款 PlannedStartPanel 弹窗 */
const startTarget = ref<Task | null>(null)
function openMissingAgent(t: Task, e: Event) {
  e.preventDefault()
  e.stopPropagation()
  startTarget.value = t
}
function closeMissingAgent() {
  startTarget.value = null
}
async function onPlannedStarted() {
  startTarget.value = null
  await reload()
}

/** 拆分会话用的 agent / model（与新建任务同口径；空 model = agent 默认） */
const suggestAgent = ref('')
const suggestModel = ref('')
const catalog = computed(() => agentStore.catalog)
const suggestModels = computed(() => agentStore.modelsOf(suggestAgent.value))
const suggestModelsLoaded = computed(() => !!agentStore.modelsLoaded[suggestAgent.value])

watch(
  suggestAgent,
  (a) => {
    suggestModel.value = ''
    void agentStore.loadModels(a)
  },
  { immediate: true },
)
watch(
  () => agentStore.defaultAgent,
  (d) => {
    if (!suggestAgent.value && d) suggestAgent.value = d
  },
  { immediate: true },
)

const isSplitSuggestTitle = (title: string) =>
  title.startsWith('[split]') || title.startsWith('[pieqi-split]')
/**
 * 「起草 AC」会话（后端 title 前缀 [ac]）。
 *
 * 它和拆分会话一样是**编排用的**会话，不是这条需求要交付的工作票 ——
 * 混进任务列表会让「有 3 个任务」看起来像已经拆过了。
 */
const isAcceptanceDraftTitle = (title: string) => title.startsWith('[ac]')
const isMetaTaskTitle = (title: string) => isSplitSuggestTitle(title) || isAcceptanceDraftTitle(title)
/** 全部非编排会话任务（含已废弃 cancelled） */
const workTasks = computed(() => store.tasks.filter((t) => !isMetaTaskTitle(t.title)))
/** 当前有效任务图（覆盖确认后旧票为 cancelled，不进主列表） */
const activeWorkTasks = computed(() => workTasks.value.filter((t) => t.status !== 'cancelled'))
const abandonedWorkTasks = computed(() => workTasks.value.filter((t) => t.status === 'cancelled'))
const willReplaceOnConfirm = computed(() => activeWorkTasks.value.length > 0)
/** 已有票离开 planned：覆盖拆分需 force（与后端 replace_needs_force 对齐） */
const hasProgressedWork = computed(() =>
  activeWorkTasks.value.some((t) => t.status !== 'planned'),
)
const suggestTasks = computed(() => store.tasks.filter((t) => isSplitSuggestTitle(t.title)))
const suggestRunning = computed(() =>
  suggestTasks.value.some((t) => t.status === 'pending' || t.status === 'running' || t.status === 'waiting_input'),
)
/** 起草 AC 的会话是否在跑（它跑完会自动写回 AC 并重跑拆分）。 */
const drafting = ref(false)
const draftTasks = computed(() => store.tasks.filter((t) => isAcceptanceDraftTitle(t.title)))
const draftRunning = computed(
  () =>
    drafting.value ||
    draftTasks.value.some(
      (t) => t.status === 'pending' || t.status === 'running' || t.status === 'waiting_input',
    ),
)
/** 编排会话在跑（拆分 / 起草 AC）—— 轮询与「无进展」判据都以它为准。 */
const metaRunning = computed(() => suggestRunning.value || draftRunning.value)
/**
 * 一条可核对的 AC 都没有。与后端同判据（有 id 且未 deferred）：
 * 零 AC 时拆票是 fail-closed 的，界面上必须先给补写的地方，
 * 否则用户只能点「让 Agent 拆分」，等几分钟换来一句「先补 AC」。
 */
const missingAcceptance = computed(
  () => !(store.current?.acceptance || []).some((a) => !a.deferred && (a.id || '').trim()),
)
const showGate = computed(
  () =>
    gateOpen.value ||
    ((!store.current?.integration_branch || missingAcceptance.value) &&
      outcomeKind.value === 'none' &&
      !metaRunning.value &&
      !suggesting.value),
)
const showBlocked = computed(() => outcomeKind.value === 'blocked' && !!block.value)
const showProposal = computed(() => outcomeKind.value === 'proposal' && !!proposal.value?.nodes?.length)
const embedTaskId = computed(() => suggestTaskId.value || suggestTasks.value[0]?.id || '')
const showEmbed = computed(() => isWide.value && (suggestRunning.value || suggesting.value) && !!embedTaskId.value)
const bodyExpanded = ref(false)
const bodyText = computed(() => (store.current?.body || '').trim())
const bodyPreview = computed(() => {
  const t = bodyText.value
  if (!t) return ''
  if (bodyExpanded.value || t.length <= 280) return t
  return t.slice(0, 280) + '…'
})

/** header「新建需求」：带上当前需求的 project_path（ADR-0021）。 */
const newReqTarget = computed(() => newRequirementTarget(store.current?.project_path))

const packDetail = ref<WorkflowDetail | null>(null)
const packList = ref<WorkflowSummary[]>([])
const showPackSheet = ref(false)
const showDodPreview = ref(false)
const showL0Nudge = ref(false)
const capacityBlocked = ref(false)
const capacityCount = ref(0)

const canChangePack = computed(() => !hasProgressedWork.value)
const packChangeHint = computed(() =>
  hasProgressedWork.value
    ? '已有 running/completed 票：禁止换包；请新建对照需求'
    : store.current && store.current.graph_version > 0
      ? '已 confirm 且票全 planned：换包须 ConfirmReplace + 重拆'
      : '未 confirm：可换包，须重拆',
)

const nodesExceedMax = computed(() => {
  const n = proposal.value?.nodes?.length ?? 0
  const max = packDetail.value?.gates.max_nodes ?? 0
  return max > 0 && n > max
})

const missingEvidenceCount = computed(() => store.outcome?.missing_evidence?.length ?? 0)
const markDoneBlockedReason = computed(() => {
  if (!store.outcome || store.outcome.can_mark_done) return ''
  if (store.outcome.open_issues?.length) return `有 ${store.outcome.open_issues.length} 个开放 Issue`
  if (missingEvidenceCount.value) return `缺 ${missingEvidenceCount.value} 条 AC 证据`
  return '尚不可关单'
})

async function refreshPackMeta() {
  const wid = store.current?.workflow_id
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

async function refreshCapacityAndNudge() {
  try {
    const [cap, settings] = await Promise.all([getReviewCapacity(), getSettings()])
    capacityCount.value = cap.high_stakes_pending
    capacityBlocked.value = cap.blocked
    showL0Nudge.value = !settings.auto_approve_l0
  } catch {
    /* ignore */
  }
}

async function changePack(id: string) {
  if (!canChangePack.value) return
  busy.value = true
  try {
    await api.patchRequirement(store.current!.id, { workflow_id: id })
    showPackSheet.value = false
    await reload()
    await refreshPackMeta()
    notify.success('已更换流程包；请重新拆分')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '换包失败')
  } finally {
    busy.value = false
  }
}

const statusLabel: Record<string, string> = {
  draft: '草案',
  active: '进行中',
  done: '已完成',
  cancelled: '已取消',
}
const acColor: Record<string, string> = {
  green: 'text-success',
  red: 'text-error',
  pending: 'text-muted',
  deferred: 'text-muted',
}

/**
 * AC id → 来源（human / agent）。
 *
 * 用 store.current 而不是 outcome：ACOutcome 只带状态，不带来源；
 * 而「这条是不是 Agent 起草的」直接影响人怎么读它，必须显示。
 */
const acSourceByID = computed(() => {
  const m = new Map<string, string>()
  for (const a of store.current?.acceptance ?? []) {
    m.set(a.id, a.source || '')
  }
  return m
})

async function applySuggestOutcome() {
  if (!id.value) return
  const outcome = await api.getSuggestOutcome(id.value)
  outcomeKind.value = outcome.kind
  proposal.value = outcome.proposal?.nodes?.length ? outcome.proposal : null
  block.value = outcome.block ?? null
  if (outcome.kind === 'blocked') gateOpen.value = false
  if (store.current?.integration_branch) gateOpen.value = false
}

/** soft：轮询用——跳过 pack/capacity/settings，且 store 不挡 UI。 */
async function reload(opts?: { soft?: boolean }) {
  if (!id.value) return
  const soft = !!opts?.soft
  await Promise.all([store.loadDetail(id.value), applySuggestOutcome()])
  if (!soft) {
    await Promise.all([refreshPackMeta(), refreshCapacityAndNudge()])
  }
}

function stopPoll() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function startPoll() {
  stopPoll()
  pollTimer = setInterval(async () => {
    await reload({ soft: true })
    const hasOutcome = outcomeKind.value === 'proposal' || outcomeKind.value === 'blocked'
    // 起草 AC 也是编排的一环：它跑完会自动写回 AC 并重拆，中途停轮询就看不到结果。
    if (hasOutcome || !metaRunning.value) {
      suggesting.value = false
      if (hasOutcome || !metaRunning.value) stopPoll()
    }
  }, 2500)
}

function openSessionForSuggest() {
  const tid = embedTaskId.value
  if (!tid) return
  if (isWide.value) return
  void router.push({
    path: `/sessions/${encodeURIComponent(tid)}`,
    query: { from: 'requirement', requirement_id: id.value },
  })
}

async function runSuggest() {
  if (willReplaceOnConfirm.value) {
    const ok = window.confirm(
      `重新拆分将覆盖当前 ${activeWorkTasks.value.length} 个任务；确认提案后旧任务会废弃。是否继续？`,
    )
    if (!ok) return
  }
  busy.value = true
  suggesting.value = true
  try {
    const res = await api.suggestSplit(id.value, {
      agent: suggestAgent.value || undefined,
      model: suggestModel.value || undefined,
    })
    suggestTaskId.value = res.task?.id || ''
    gateOpen.value = false
    notify.success(
      willReplaceOnConfirm.value
        ? 'Agent 正在重新拆分；确认后将覆盖并废弃现有任务'
        : 'Agent 正在拆分需求…',
    )
    await reload()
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
 * 让 Agent 起草 AC。
 *
 * 拆分被「零 AC」拦住时，后端已经自动起草过一次（有上限）。这里是人看着结果
 * 再点一次的路：起草完 AC 会写回需求（source=agent），并自动重跑拆分。
 * 所以点完只需轮询，不需要再手动点「重新拆分」。
 */
async function runDraftAcceptance() {
  if (draftRunning.value) return
  drafting.value = true
  try {
    const res = await api.draftAcceptance(id.value, {
      agent: suggestAgent.value || undefined,
      model: suggestModel.value || undefined,
    })
    notify.success('Agent 正在起草验收标准；写完会自动重跑拆分')
    suggestTaskId.value = res.task?.id || suggestTaskId.value
    await reload()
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
    await reload()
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

async function confirmProposal(nodes?: ProposedTaskNode[]) {
  const payload = nodes?.length ? nodes : proposal.value?.nodes
  if (!payload?.length) return
  if (willReplaceOnConfirm.value) {
    const ok = window.confirm(
      `确认后将废弃现有 ${activeWorkTasks.value.length} 个任务，并以本提案整表替换。是否继续？`,
    )
    if (!ok) return
  }
  busy.value = true
  try {
    // Agent 拆分确认：有旧票则 replace 覆盖；手工追加仍走下方「手工补一票」expand。
    const replace = willReplaceOnConfirm.value
    let force = false
    if (replace && hasProgressedWork.value) {
      force = window.confirm(
        '已有任务开跑或完成。覆盖拆分将废弃这些票（含未合入需求分支的施工）。确定强制覆盖？',
      )
      if (!force) {
        busy.value = false
        return
      }
    }
    if (nodesExceedMax.value && !force) {
      const ok = window.confirm(
        `节点 ${payload.length} > suggest_max_nodes ${packDetail.value?.gates.max_nodes}。确认强制落地？`,
      )
      if (!ok) {
        busy.value = false
        return
      }
      force = true
    }
    if (capacityBlocked.value) {
      notify.error(`审不过来：全局高风险审批待处理 ≥ 2（当前 ${capacityCount.value}）。请先处理后再落地/Start 实现票。`)
      busy.value = false
      return
    }
    let result
    try {
      result = await api.confirmRequirement(id.value, payload, { replace, force })
    } catch (e) {
      if (e instanceof ApiError && e.status === 400 && String(e.message).includes('max_nodes')) {
        const ok = window.confirm(`${e.message}\n\n强制确认？`)
        if (ok) {
          result = await api.confirmRequirement(id.value, payload, { replace, force: true })
        } else {
          busy.value = false
          return
        }
      } else {
        throw e
      }
    }
    proposal.value = null
    block.value = null
    outcomeKind.value = 'none'
    await reload()
    if (result.abandoned && result.abandoned > 0) {
      notify.success(`已覆盖落地 ${result.tasks?.length ?? 0} 票，废弃旧任务 ${result.abandoned} 个`)
    } else {
      notify.success('已生成 planned Task')
    }
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '确认失败')
  } finally {
    busy.value = false
  }
}

async function discardProposal() {
  busy.value = true
  try {
    await api.discardProposal(id.value)
    proposal.value = null
    block.value = null
    outcomeKind.value = 'none'
    gateOpen.value = false
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '丢弃失败')
  } finally {
    busy.value = false
  }
}

async function confirmPlanManual() {
  const prompt = nodePrompt.value.trim()
  if (!prompt) return
  busy.value = true
  try {
    const nodes = [
      {
        temp_id: 'n1',
        title: nodeTitle.value.trim() || undefined,
        prompt,
        covers_ac: (store.current?.acceptance ?? []).filter((a) => !a.deferred).map((a) => a.id),
      },
    ]
    if (activeWorkTasks.value.length > 0) await api.expandRequirement(id.value, nodes)
    else await api.confirmRequirement(id.value, nodes)
    nodePrompt.value = ''
    nodeTitle.value = ''
    await reload()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '确认失败')
  } finally {
    busy.value = false
  }
}

async function markDone() {
  busy.value = true
  try {
    await api.markRequirementDone(id.value)
    await reload()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '无法收口')
  } finally {
    busy.value = false
  }
}

async function openIssue() {
  if (!issueTitle.value.trim()) return
  busy.value = true
  try {
    await api.openIssue(id.value, {
      title: issueTitle.value.trim(),
      severity: issueSeverity.value,
      covers_ac: store.current?.acceptance?.[0] ? [store.current.acceptance[0].id] : undefined,
    })
    issueTitle.value = ''
    await reload()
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
    await reload()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '派修失败')
  } finally {
    busy.value = false
  }
}

async function resolve(issueId: string) {
  busy.value = true
  try {
    await api.resolveIssue(issueId)
    await reload()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '解决失败')
  } finally {
    busy.value = false
  }
}

async function verifyAC(acId: string, pass: boolean) {
  busy.value = true
  try {
    await api.humanVerifyAC(id.value, acId, pass)
    await reload()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '人验失败')
  } finally {
    busy.value = false
  }
}

onMounted(async () => {
  await Promise.all([reload(), agentStore.loadCatalog()])
  if (!suggestAgent.value && agentStore.defaultAgent) {
    suggestAgent.value = agentStore.defaultAgent
  }
  if (route.query.suggest === '1' && !proposal.value && !suggestRunning.value) {
    await runSuggest()
    router.replace({ path: route.path, query: {} })
  } else if (suggestRunning.value) {
    suggesting.value = true
    startPoll()
  }
})
watch(id, () => void reload())
onUnmounted(stopPoll)
</script>

<template>
  <div class="flex h-full flex-col">
    <header class="border-b border-border bg-surface/60 px-3 py-2.5 md:px-4">
      <ContentColumn :resizable="false">
        <div class="flex items-center gap-2">
          <button
            class="rounded-md px-1.5 py-1 text-muted hover:bg-elevated hover:text-text"
            aria-label="返回"
            @click="router.push('/requirements')"
          >
            <svg viewBox="0 0 24 24" class="h-4 w-4" aria-hidden="true">
              <path d="M15 18l-6-6 6-6" stroke="currentColor" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </button>
          <h1 class="min-w-0 flex-1 truncate text-sm font-semibold">
            {{ store.current?.title || '需求' }}
          </h1>
          <span v-if="store.current" class="shrink-0 text-[11px] text-muted">
            {{ statusLabel[store.current.status] || store.current.status }}
          </span>
          <!-- PE 自动推进（v5.2）：新视图与这一页并存，先从这里进 -->
          <RouterLink
            v-if="store.current"
            class="shrink-0 rounded-lg border border-border px-2.5 py-1 text-xs text-muted hover:bg-elevated/60 hover:text-text"
            data-testid="requirement-open-auto"
            :to="`/requirements/${store.current.id}/auto`"
          >
            自动推进
          </RouterLink>
          <RouterLink
            v-if="store.current"
            class="shrink-0 rounded-lg border border-border px-2.5 py-1 text-xs text-muted hover:bg-elevated/60 hover:text-text"
            data-testid="requirement-new-requirement"
            :to="newReqTarget"
          >
            ＋ 新建需求
          </RouterLink>
          <Button
            v-if="store.current?.status !== 'done'"
            size="sm"
            :disabled="busy || !store.outcome?.can_mark_done"
            :title="markDoneBlockedReason || undefined"
            @click="markDone"
          >
            标记完成
          </Button>
        </div>
        <p
          v-if="store.current?.status !== 'done' && markDoneBlockedReason"
          class="mt-1 text-right text-[11px] text-muted"
        >
          {{ markDoneBlockedReason }}
        </p>
      </ContentColumn>
    </header>

    <div
      class="min-h-0 flex-1"
      :class="store.current && isWide && showEmbed ? 'grid grid-cols-1 md:grid-cols-2' : 'overflow-y-auto px-3 py-4 md:px-4'"
    >
      <div
        class="min-h-0"
        :class="store.current && isWide && showEmbed ? 'overflow-y-auto border-r border-border px-3 py-4 md:px-4' : ''"
      >
      <ContentColumn :resizable="false">
        <div v-if="store.loading && !store.current" class="flex justify-center py-12"><Spinner /></div>
        <p v-else-if="store.error" class="text-sm text-error">{{ store.error }}</p>
        <div v-else-if="store.current" class="mx-auto max-w-2xl space-y-6">
          <p class="truncate text-xs text-muted" :title="store.current.project_path">
            {{ store.current.project_path }}
          </p>
          <p
            v-if="store.current.integration_branch"
            class="font-mono text-xs text-muted"
            title="实现票 worktree 基线与合入目标"
          >
            需求分支 · {{ store.current.integration_branch }}
          </p>

          <div v-if="store.current.workflow_id" class="flex flex-wrap items-center gap-2 text-xs">
            <span class="text-muted">流程包 ·</span>
            <strong>
              {{ packDetail?.label || store.current.workflow_id }}
              <span class="font-normal text-muted">@{{ store.current.workflow_version || packDetail?.version || '?' }}</span>
            </strong>
            <button
              type="button"
              class="rounded border border-border px-2 py-0.5 text-[11px] text-muted hover:bg-elevated disabled:opacity-40"
              :disabled="!canChangePack || busy"
              :title="packChangeHint"
              @click="async () => { packList = (await listWorkflows()).workflows; showPackSheet = !showPackSheet }"
            >
              更换
            </button>
            <button
              type="button"
              class="rounded border border-border px-2 py-0.5 text-[11px] text-muted hover:bg-elevated"
              @click="showDodPreview = !showDodPreview"
            >
              预览 DoD
            </button>
            <span v-if="store.current.path" class="rounded bg-elevated px-1.5 py-0.5 text-[10px] text-muted">
              {{ store.current.path.toUpperCase() }}
            </span>
          </div>
          <p v-if="packDetail?.ui_steps?.length" class="text-[11px] text-muted">
            <template v-for="(s, i) in packDetail.ui_steps" :key="s.id">
              <span v-if="i"> → </span>{{ s.label }}
            </template>
          </p>
          <div v-if="showPackSheet" class="rounded-lg border border-border bg-surface p-2">
            <button
              v-for="w in packList"
              :key="w.id"
              type="button"
              class="mb-1 block w-full rounded-md px-2 py-2 text-left text-sm hover:bg-accent/10"
              @click="changePack(w.id)"
            >
              {{ w.label }} @{{ w.version }}
            </button>
            <p class="px-1 text-[11px] text-muted">{{ packChangeHint }}</p>
          </div>
          <pre
            v-if="showDodPreview && packDetail"
            class="max-h-48 overflow-auto whitespace-pre-wrap rounded-lg border border-border bg-elevated/40 p-3 font-mono text-[11px]"
          >{{ (packDetail.dod_implement || '') + '\n---\n' + (packDetail.dod_test || '') }}</pre>

          <div
            v-if="showL0Nudge"
            class="rounded-lg border border-accent/30 bg-accent/5 px-3 py-2 text-[12px]"
            role="status"
          >
            需求执行建议打开「L0 只读探测」免审，少打断。
            <RouterLink class="ml-2 text-accent underline-offset-2 hover:underline" to="/settings">去设置打开</RouterLink>
            <button type="button" class="ml-2 text-[11px] text-muted" @click="showL0Nudge = false">稍后</button>
          </div>

          <div
            v-if="capacityBlocked"
            class="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-[12px] text-warning"
            role="alert"
          >
            审不过来：全局高风险审批待处理 ≥ 2（当前 {{ capacityCount }}）。请先处理后再 Start 新实现票。design / 只读仍可开。
          </div>

          <!-- 原始需求正文 -->
          <section class="space-y-1.5">
            <h2 class="text-xs font-semibold text-text-secondary">原始需求</h2>
            <div
              v-if="bodyText"
              class="whitespace-pre-wrap rounded-lg border border-border bg-elevated/40 px-3 py-2.5 text-sm leading-relaxed text-text"
            >
              {{ bodyPreview }}
              <button
                v-if="bodyText.length > 280"
                type="button"
                class="mt-1 block text-[11px] text-accent"
                @click="bodyExpanded = !bodyExpanded"
              >
                {{ bodyExpanded ? '收起' : '展开全文' }}
              </button>
            </div>
            <p v-else class="text-xs text-muted">未填写正文（仅有标题）</p>
          </section>

          <!-- Agent 拆分（刚需主路径）：三态互斥 — gate/blocked | proposal | empty -->
          <section
            class="space-y-3 rounded-lg border p-3"
            :class="showGate || showBlocked ? 'border-warning/40 bg-warning/5' : 'border-accent/30 bg-accent/5'"
          >
            <div class="flex flex-wrap items-center gap-2">
              <h2 class="text-xs font-semibold text-text-secondary">Agent 拆分建议</h2>
              <span class="text-[11px] text-muted">
                钉死合入面 → 出方案或说明缺口 → 打磨后落地 ·
                {{ packDetail?.short_label || store.current.workflow_id || '默认' }}@{{ store.current.workflow_version || packDetail?.version || '?' }}
              </span>
            </div>
            <p
              v-if="nodesExceedMax"
              class="rounded-md border border-warning/40 bg-warning/10 px-2.5 py-2 text-[11px] text-warning"
              role="status"
            >
              节点 {{ proposal?.nodes?.length }} &gt; suggest_max_nodes {{ packDetail?.gates.max_nodes }} — 确认需 force，不静默。
            </p>
            <p
              v-if="willReplaceOnConfirm"
              class="rounded-md border border-warning/40 bg-warning/10 px-2.5 py-2 text-[11px] leading-relaxed text-warning"
              role="status"
            >
              已有 {{ activeWorkTasks.length }} 个任务。重新拆分并确认后将整表覆盖，旧任务标记为废弃（cancelled），不会追加。
            </p>
            <div class="flex flex-wrap items-end gap-2">
              <label class="min-w-[8rem] flex-1 space-y-1">
                <span class="block text-[11px] text-muted">Agent</span>
                <Select
                  v-model="suggestAgent"
                  size="sm"
                  aria-label="拆分 Agent"
                  :disabled="busy || suggesting || suggestRunning"
                >
                  <option v-for="a in catalog" :key="a.id" :value="a.id">{{ a.name }}</option>
                </Select>
              </label>
              <div class="flex min-w-[7rem] flex-col gap-1">
                <span class="text-[11px] text-muted">模型</span>
                <ModelPicker
                  v-if="suggestAgent"
                  :model="suggestModel"
                  :models="suggestModels"
                  :models-loaded="suggestModelsLoaded"
                  :disabled="busy || suggesting || suggestRunning"
                  data-testid="suggest-model-picker"
                  @update:model="suggestModel = $event"
                />
              </div>
              <Button
                class="ml-auto shrink-0"
                size="sm"
                variant="primary"
                :disabled="busy || suggesting || suggestRunning || !suggestAgent || missingAcceptance"
                :title="missingAcceptance ? '先补一条验收标准：零 AC 时拆出来的票 covers_ac 全是悬空引用' : ''"
                @click="runSuggest"
              >
                {{ suggestRunning || suggesting ? '拆分中…' : showProposal || showBlocked ? '重新生成建议' : '让 Agent 拆分' }}
              </Button>
            </div>
            <p v-if="suggestRunning || suggesting" class="flex items-center gap-2 text-xs text-muted">
              <Spinner class="h-3.5 w-3.5" />
              Agent 正在生成 Task List
              <template v-if="embedTaskId">
                <span v-if="isWide" class="text-muted">会话在右侧</span>
                <button
                  v-else
                  type="button"
                  class="text-accent hover:underline"
                  data-testid="suggest-view-session"
                  @click="openSessionForSuggest"
                >
                  查看会话
                </button>
              </template>
            </p>
            <SplitBlockedPanel
              v-if="showGate && !showBlocked"
              :mode="!store.current.integration_branch || gateOpen ? 'gate' : 'acceptance'"
              :candidate-branch="candidateBranch || store.current.integration_branch"
              :integration-branch="store.current.integration_branch"
              :body="store.current.body"
              :acceptance="store.current.acceptance"
              :busy="busy"
              :drafting="draftRunning"
              @save="onPolishSave"
              @draft="runDraftAcceptance"
            />
            <SplitBlockedPanel
              v-else-if="showBlocked"
              mode="blocked"
              :block="block"
              :candidate-branch="candidateBranch"
              :integration-branch="store.current.integration_branch"
              :body="store.current.body"
              :acceptance="store.current.acceptance"
              :busy="busy"
              :drafting="draftRunning"
              @save="onPolishSave"
              @discard="discardProposal"
              @draft="runDraftAcceptance"
            />
            <template v-else-if="showProposal">
              <p
                v-if="willReplaceOnConfirm && !hasProgressedWork"
                class="rounded-md border border-warning/40 bg-warning/10 px-2.5 py-2 text-[11px] leading-relaxed text-warning"
                role="status"
              >
                确认落地将废弃现有任务列表，以本提案替换。请核对后再点确认。
              </p>
              <p
                v-else-if="hasProgressedWork"
                class="rounded-md border border-error/40 bg-error/10 px-2.5 py-2 text-[11px] leading-relaxed text-error"
                role="status"
              >
                已有任务开跑或完成。覆盖需二次确认（force）；未合入需求分支的施工会被废弃。
              </p>
              <SplitProposalEditor
                :nodes="proposal!.nodes"
                :busy="busy"
                :confirm-label="willReplaceOnConfirm ? '覆盖并落地（废弃旧任务）' : '落地为 planned'"
                @confirm="confirmProposal"
                @discard="discardProposal"
              />
            </template>
          </section>

          <!-- 手工兜底：直接编辑草案 / 过门 / 发布物化。放在拆分建议之后 ——
               空需求时它是噪音，有草案的人才知道要来这里。 -->
          <PlanEngineeringPanel
            v-if="id"
            :requirement-id="id"
            class="mb-1"
            @refreshed="reload"
          />

          <section
            class="rounded-md border border-border bg-elevated/40 px-3 py-2.5 text-[11px] leading-relaxed text-muted"
            aria-label="交付约定"
          >
            <p class="font-medium text-text-secondary">交付约定</p>
            <ul class="mt-1 list-disc space-y-0.5 pl-4">
              <li>交付面是<strong class="font-medium text-text">需求分支</strong>：实现票 worktree 改完后合入该分支才算交付。</li>
              <li>实现票自测<strong class="font-medium text-text">仅单元/组件测试</strong>；功能测由 test 票在依赖合入后、隔离起服务执行。</li>
              <li>功能测须另起该项目自己的隔离运行环境，勿占用现网实例。</li>
              <li>票面 completed ≠ 已进 main；test 失败会自动开 Issue（blocker）派修。</li>
            </ul>
          </section>

          <!-- AC -->
          <section>
            <h2 class="mb-2 text-xs font-semibold text-text-secondary">验收（AC）</h2>
            <ul v-if="store.outcome?.acceptance?.length" class="space-y-1.5">
              <li
                v-for="ac in store.outcome.acceptance"
                :key="ac.id"
                class="flex flex-wrap items-center gap-2 rounded-md border border-border px-2.5 py-2 text-sm"
              >
                <span class="font-mono text-[11px] text-muted">{{ ac.id }}</span>
                <span
                  v-if="acSourceByID.get(ac.id) === 'agent'"
                  class="rounded border border-warning/40 px-1 py-px text-[10px] text-warning"
                  title="这条验收标准是 Agent 根据需求与仓库现状起草的，确认前请过一遍"
                >Agent 起草</span>
                <span class="min-w-0 flex-1">{{ ac.text }}</span>
                <span class="text-[11px] font-medium" :class="acColor[ac.state]">{{ ac.state }}</span>
                <span
                  v-if="ac.state !== 'deferred'"
                  class="text-[10px]"
                  :class="ac.has_evidence ? 'text-accent' : 'text-error'"
                >
                  {{ ac.has_evidence ? '有证据' : '缺证据' }}
                </span>
                <template v-if="ac.state !== 'deferred' && ac.state !== 'green'">
                  <button class="text-[11px] text-accent" :disabled="busy" @click="verifyAC(ac.id, true)">人验过</button>
                  <button class="text-[11px] text-error" :disabled="busy" @click="verifyAC(ac.id, false)">人验拒</button>
                </template>
              </li>
            </ul>
            <p v-else class="text-xs text-muted">
              还没有验收标准。零 AC 时拆分是关着的（票的 covers_ac 会全部悬空）——
              上面让 Agent 起草一份，或手工写一条再拆。
            </p>
          </section>

          <!-- Tasks -->
          <section>
            <h2 class="mb-2 text-xs font-semibold text-text-secondary">任务图</h2>
            <ul v-if="activeWorkTasks.length" class="space-y-1">
              <li v-for="t in activeWorkTasks" :key="t.id">
                <RouterLink
                  class="flex items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-elevated/60"
                  :to="{ path: `/sessions/${t.id}`, query: { from: 'requirement', requirement_id: id } }"
                >
                  <span class="min-w-0 flex-1 truncate">{{ t.title }}</span>
                  <button
                    v-if="t.status === 'planned' && !t.agent"
                    type="button"
                    class="shrink-0 rounded-full border border-dashed border-warning/40 px-1.5 py-0.5 text-[10.5px] text-warning hover:border-warning hover:bg-warning/10"
                    data-testid="missing-agent-badge"
                    title="选择 Agent 并启动"
                    @click="openMissingAgent(t, $event)"
                  >缺 agent</button>
                  <span
                    v-else-if="t.agent"
                    class="shrink-0 truncate text-[11px] text-muted"
                  >{{ t.agent }}{{ t.model ? ' / ' + t.model : '' }}</span>
                  <span class="shrink-0 text-[11px] text-muted">{{ t.status }}</span>
                </RouterLink>
              </li>
            </ul>
            <p v-else class="text-xs text-muted">尚无执行任务 — 确认上方拆分建议即可生成</p>
            <details v-if="abandonedWorkTasks.length" class="mt-2">
              <summary class="cursor-pointer text-[11px] text-muted">
                已废弃 {{ abandonedWorkTasks.length }} 个（覆盖拆分）
              </summary>
              <ul class="mt-1 space-y-0.5 opacity-70">
                <li v-for="t in abandonedWorkTasks" :key="t.id">
                  <RouterLink
                    class="flex items-center gap-2 rounded-md px-2 py-1 text-xs text-muted line-through hover:bg-elevated/40"
                    :to="`/sessions/${t.id}`"
                  >
                    <span class="min-w-0 flex-1 truncate">{{ t.title }}</span>
                    <span class="shrink-0">cancelled</span>
                  </RouterLink>
                </li>
              </ul>
            </details>
          </section>

          <!-- Manual fallback -->
          <details class="rounded-lg border border-border p-3">
            <summary class="cursor-pointer text-xs font-semibold text-muted">手工补一票（备用）</summary>
            <div class="mt-2 space-y-2">
              <Input v-model="nodeTitle" placeholder="节点标题（可选）" />
              <Textarea v-model="nodePrompt" :rows="3" placeholder="这一票要 agent 做什么" />
              <Button size="sm" :disabled="busy || !nodePrompt.trim()" @click="confirmPlanManual">
                {{ activeWorkTasks.length ? '确认 expand' : '确认并落地 planned' }}
              </Button>
            </div>
          </details>

          <!-- Issues -->
          <section>
            <h2 class="mb-2 text-xs font-semibold text-text-secondary">Issue</h2>
            <ul v-if="store.current.issues?.length" class="mb-3 space-y-2">
              <li
                v-for="iss in store.current.issues"
                :key="iss.id"
                class="rounded-md border border-border px-2.5 py-2 text-sm"
              >
                <div class="flex flex-wrap items-center gap-2">
                  <span class="font-medium">{{ iss.title }}</span>
                  <span class="text-[11px] text-muted">{{ iss.severity }} · {{ iss.status }}</span>
                  <button
                    v-if="iss.status === 'open'"
                    class="text-[11px] text-accent"
                    :disabled="busy"
                    @click="confirmFix(iss.id)"
                  >
                    确认派修
                  </button>
                  <button
                    v-if="iss.status !== 'resolved'"
                    class="text-[11px] text-muted"
                    :disabled="busy"
                    @click="resolve(iss.id)"
                  >
                    标为已解决
                  </button>
                </div>
              </li>
            </ul>
            <div class="flex flex-wrap gap-2">
              <Input v-model="issueTitle" class="min-w-[12rem] flex-1" placeholder="新 Issue 标题" />
              <select v-model="issueSeverity" class="rounded-md border border-border bg-surface px-2 text-xs">
                <option value="blocker">blocker</option>
                <option value="major">major</option>
                <option value="minor">minor</option>
              </select>
              <Button size="sm" :disabled="busy || !issueTitle.trim()" @click="openIssue">开立</Button>
            </div>
          </section>
        </div>
      </ContentColumn>
      </div>
      <SplitSuggestSessionEmbed
        v-if="store.current && showEmbed && embedTaskId"
        :task-id="embedTaskId"
        :requirement-id="id"
      />
    </div>

    <Modal
      :open="!!startTarget"
      :title="startTarget ? `启动：${startTarget.title}` : '启动'"
      max-width="max-w-md"
      @close="closeMissingAgent"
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
</template>
