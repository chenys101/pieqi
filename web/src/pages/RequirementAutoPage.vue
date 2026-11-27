<script setup lang="ts">
// PE 自动推进（v5.2 原型）的实现入口。
//
// 这一版落在**新路由**上，不改旧的 RequirementPage：老的表单式路径照常可用，
// 验收通过后再决定默认入口（旧页有拆票/提案/阻断那一整套，替换要单独一轮）。
//
// 数据全部走真实接口（requirement / plan / outcome / tasks）：
//   · 会话里每一条都从 PlanDraft.assertions 渲染 —— 不编文案；
//   · 回答一条待定 = 把 open_question 落成 decision 并 PUT 回 draft，门禁真的会变；
//   · 确认改动点 = publish + materialize，票是真的 Task；
//   · 后端还没有的（规划会话载体、轮次、改动点分组）→ 界面如实降级并标出来源，
//     不补默认值。
import '@/features/autopilot/autopilot.css'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useNotificationStore } from '@/stores/notification'
import * as api from '@/services/api/requirements'
import type {
  PlanAssertion,
  PlanView,
  Requirement,
  RequirementOutcome,
  SuggestOutcome,
} from '@/types/requirement'
import type { Task } from '@/types/task'
import ApStageBar from '@/features/autopilot/components/ApStageBar.vue'
import DocView from '@/features/autopilot/DocView.vue'
import IdleView from '@/features/autopilot/IdleView.vue'
import SessionView from '@/features/autopilot/SessionView.vue'
import SpecView from '@/features/autopilot/SpecView.vue'
import TicketsView from '@/features/autopilot/TicketsView.vue'
import TicketView from '@/features/autopilot/TicketView.vue'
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
  selfCheckBlockers,
  selfChecks,
  ticketCounts,
  toAssertions,
  type AssertionVM,
} from '@/features/autopilot/vm'
import { isMetaTaskTitle } from '@/utils/metaTask'

const route = useRoute()
const router = useRouter()
const notify = useNotificationStore()

const id = computed(() => String(route.params.id || ''))
const req = ref<Requirement>()
const plan = ref<PlanView>()
const outcome = ref<RequirementOutcome>()
/** 拆分会话给的提案 / 阻断（内存态，重启即丢 —— 丢了就是空，不编） */
const suggest = ref<SuggestOutcome>()
const tasks = ref<Task[]>([])
const loading = ref(true)
const failed = ref('')
const busy = ref(false)

// ---------------------------------------------------------------- 视图状态

type ViewKey = 'session' | 'doc' | 'tickets' | 'ticket' | 'spec'
const view = computed<ViewKey>(() => {
  const v = String(route.query.v || '')
  if (v === 'doc' || v === 'tickets' || v === 'spec') return v
  if (route.query.t) return 'ticket'
  return 'session'
})

function go(v: ViewKey, extra: Record<string, string> = {}) {
  router.replace({ query: { ...(v === 'session' ? {} : { v }), ...extra } })
}

// ---------------------------------------------------------------- 加载

async function load() {
  loading.value = true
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
  } catch (e) {
    failed.value = e instanceof Error ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

onMounted(load)
watch(id, load)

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
const tickets = computed(() => buildTickets(nodes.value, workTasks.value))
const changePoints = computed(() => buildChangePoints(tickets.value))
const counts = computed(() => ticketCounts(tickets.value))
const acRowList = computed(() => acRows(req.value, outcome.value, nodes.value, workTasks.value, changePoints.value))
const acStat = computed(() => acCounts(acRowList.value))
const acGroups = computed(() => groupAcceptance(acRowList.value, changePoints.value))
const checks = computed(() => selfChecks(req.value, nodes.value, tickets.value))
const blockers = computed(() => selfCheckBlockers(checks.value))
/** 后端门禁（PublishBlockers）。null 与「缺失」在界面上都等于没有阻断 */
const publishBlocked = computed(() => plan.value?.publish_blocked ?? [])
const stage = computed(() => currentStage(draft.value))
const stages = computed(() =>
  buildStages({
    stage: stage.value,
    assertions: draft.value?.assertions,
    nodes: nodes.value,
    // 只有**物化出真实执行会话**之后才进执行段：计划里有 6 张票不等于已经在跑，
    // 否则阶段条会在没人开始执行时写「执行 0/6」，读起来像卡住了。
    tickets: tickets.value.some((t) => t.id) ? { total: counts.value.total, done: counts.value.done } : undefined,
  }),
)
const groupSummary = computed(() => {
  if (!acGroups.value.length) return '还没有分组依据：票链为空时不编分类'
  return '与票链同构：' + acGroups.value.map((g) => `${g.title}（${g.total}）`).join(' · ')
})

/** 规划是否已经开始：后端总有 draft，靠 stage / 内容 / updated_at 判 */
const started = computed(() => {
  const d = draft.value
  if (!d) return false
  if ((d.stage ?? '').trim() !== '') return true
  if ((d.assertions?.length ?? 0) > 0 || (d.nodes?.length ?? 0) > 0) return true
  const t = d.updated_at ? Date.parse(d.updated_at) : 0
  return Number.isFinite(t) && t > 0
})

/**
 * 空规划：断言与节点都是空的。
 *
 * 这一版**没有生成引擎**（后端没有规划会话载体，agent 写完 draft 才轮到这里展示），
 * 所以空需求进来必然停在空 Intent 章。界面必须自己说清楚，并给一条真能走的路
 * （去旧版手工加节点/断言，或在下面手写一句），否则就是死路。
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

async function startPlan() {
  busy.value = true
  try {
    await api.savePlanDraft(id.value, { stage: 'intent', assertions: [], nodes: [] })
    await load()
    notify.success('已开始规划：agent 写入第一条理解后会出现在会话里')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '开始失败')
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

/** 确认改动点：publish + materialize。票是真的 Task。 */
async function confirmAndStart() {
  busy.value = true
  try {
    await api.publishPlan(id.value, { materialize: true, actor: 'you' })
    await load()
    go('tickets')
    notify.success('已确认，票按依赖开始排队')
  } catch (e) {
    const msg = e instanceof Error ? e.message : '确认失败'
    notify.error(msg)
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

function backToRequirement() {
  router.push(`/requirements/${id.value}`)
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
  const list: { key: ViewKey; label: string; badge?: string }[] = [
    { key: 'session', label: '会话' },
    { key: 'doc', label: '需求文档', badge: acStat.value.all ? String(acStat.value.all) : undefined },
    { key: 'tickets', label: '任务', badge: counts.value.total ? String(counts.value.total) : undefined },
    { key: 'spec', label: '说明' },
  ]
  return list
})
</script>

<template>
  <div class="ap">
    <div class="ap-shell">
      <div class="ap-top">
        <button class="link" type="button" @click="backToRequirement">← 需求</button>
        <span class="ttl">{{ req?.title || '需求' }}</span>
        <span v-if="req?.project_path" class="sub">{{ req.project_path }}</span>
        <span class="sp">
          <button class="link" type="button" @click="load">刷新</button>
          <button class="link" type="button" @click="go('spec')">说明</button>
        </span>
      </div>

      <div v-if="failed" class="sb bad">
        <span class="dot" />加载失败：{{ failed }}
        <span class="sp"><button class="link" type="button" @click="load">重试</button></span>
      </div>

      <template v-else-if="loading">
        <div class="pad">
          <div class="sk" style="width: 40%" />
          <div class="sk" style="width: 70%" />
        </div>
      </template>

      <template v-else-if="!started && req">
        <IdleView :req="req" :starting="busy" @start="startPlan" @edit="backToRequirement" />
      </template>

      <template v-else>
        <!-- 空规划：这一版没有生成引擎，空需求进来只会停在空 Intent 章。
             必须自己说清楚并给出路，否则就是死路（用户会以为「卡住了」）。 -->
        <div v-if="emptyPlan && !inherited" class="sb note" data-role="empty-plan">
          <span class="dot" />
          <span>
            这条需求还没有任何规划内容。<b>这一版不会自己生成</b>（后端还没有规划会话载体）：由旧版让
            Agent 拆分或手工加节点/断言，写进 draft 后这里才有东西可看；也可以直接在下面输入框写一句，
            会作为一条假设记进来。
          </span>
          <span class="sp"><button class="link" type="button" @click="backToRequirement">去旧版规划</button></span>
        </div>

        <!-- 继承来的规划没有章可指：bar 会写「Intent 当前 · 0 条」，
             而实际上 8 条标准已定、7 张票待确认。宁可不出这条 bar。 -->
        <ApStageBar v-if="!inherited" :items="stages" />
        <div class="cvtabs">
          <button
            v-for="t in tabs"
            :key="t.key"
            class="cvtab"
            :class="{ on: view === t.key || (view === 'ticket' && t.key === 'tickets') }"
            type="button"
            @click="go(t.key)"
          >
            {{ t.label }}<span v-if="t.badge" class="cn">{{ t.badge }}</span>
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
          :starting="busy"
          @answer="answer"
          @send="sendText"
          @start="confirmAndStart"
          @advance="advanceStage"
          @accept-defaults="acceptDefaults"
          @open-doc="go('doc')"
          @open-tickets="go('tickets')"
          @open-legacy="backToRequirement"
          @open-session="openSession"
        />

        <DocView
          v-else-if="view === 'doc'"
          :rows="acRowList"
          :counts="acStat"
          :groups="acGroups"
          :state-label="stage === 'business' ? '起草中' : '已冻结'"
          :on-back="() => go('session')"
        />

        <TicketsView
          v-else-if="view === 'tickets'"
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
          @verify="verifyDone"
          @merge="notify.push('合并入口在需求页的交付区，这里先不重复实现', 'info')"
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
    </div>
  </div>
</template>
