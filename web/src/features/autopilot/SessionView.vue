<script setup lang="ts">
// 会话视图：四章是**同一条会话**的四段，不换页。
//
// 原型 cv0/cv1/cv2/eng 是一屏一张截图，实现时合成一条流：
// 已过的章在上（压暗），当前章在焦点位置，后面的章还没出现。
// 过门条只在「上一章已过」时出现 —— 那是「改要回到这一章」的唯一提示。
import { computed, nextTick, ref, watch } from 'vue'
import ApArtifactRail from './components/ApArtifactRail.vue'
import ApAskDock from './components/ApAskDock.vue'
import ApComposer from './components/ApComposer.vue'
import ApDecidedFolds from './components/ApDecidedFolds.vue'
import ApGate from './components/ApGate.vue'
import ApInheritedPlan from './ApInheritedPlan.vue'
import ApMsg from './components/ApMsg.vue'
import ChapterDesign from './components/ChapterDesign.vue'
import ChapterIntent from './components/ChapterIntent.vue'
import ChapterRequirement from './components/ChapterRequirement.vue'
import ChapterSplit from './components/ChapterSplit.vue'
import type { ApArtifactItem, ApChip, ApOption } from './types'
import type {
  AcCounts,
  AcRowVM,
  AssertionVM,
  ChangePointVM,
  ChapterKey,
  PlanTraceItem,
  SelfCheck,
  StageKey,
  TicketVM,
} from './vm'
import { CHAPTERS, chapterDef, nextChapter } from './vm'

const props = defineProps<{
  stage: StageKey
  /** 需求正文：会话的第一条永远是「你刚提交需求」，它不该被重述一遍 */
  reqBody?: string
  assertions: AssertionVM[]
  acRows: AcRowVM[]
  acCounts: AcCounts
  groupSummary: string
  changePoints: ChangePointVM[]
  tickets: TicketVM[]
  checks: SelfCheck[]
  blockers: SelfCheck[]
  /** 后端门禁给的阻断项（PublishBlockers），原样展示 */
  publishBlocked?: string[]
  /** 建需求时「实现方式你有想法吗」的答案，决定 Solution 章走哪一态 */
  solutionPreference?: string
  solutionIdea?: string
  /**
   * 规划不是这条会话产出的（老路径：拆分会话 + AC 起草）。
   * 有值时本章四段话不出现 —— 它们只会是空模板，真正发生过的事在 trace 里。
   */
  inherited?: {
    trace: PlanTraceItem[]
    proposalTitles: string[]
    agentAcCount: number
  }
  starting: boolean
  /**
   * 全新需求：什么都没有（没断言、没 AC、没票、没提案）。
   *
   * 四章模板这时候只会是四段空壳（「先说我的理解… 0 项」），读起来像系统初始化失败。
   * 有值时只留需求正文 + 拆票卡 —— 下一步该做什么，一张卡说清楚。
   */
  blank?: boolean
  /**
   * 规划会话（`[plan]`）。四章都该在这一条会话里推进。
   *
   * 没有它的时候界面只有四章模板，用户不知道该从哪开口 —— 这就是「流程不清晰」
   * 的直接来源。所以这里给一个明确的入口，而不是让他猜。
   */
  planSession?: { id: string; status: string; title: string; agent?: string } | null
  planBusy?: boolean
  /** 规划会话要用的 Agent（默认首选；开会话前可改） */
  planAgent?: string
  planModel?: string
  planCatalog?: { id: string; name: string }[]
  planModels?: { value: string; name: string }[]
  planModelsLoaded?: boolean
  /**
   * 四份文档的真实落盘状态（GET /docs）。有值时「本章产物」以它为准 ——
   * 这是「这一章到底有没有文档」的唯一事实；没有时才退回按结构推算。
   */
  docs?: { name: string; exists: boolean; lines?: number; error?: string }[]
}>()

const emit = defineEmits<{
  /** 回答一条待定：把 open_question 落成 decision */
  answer: [question: AssertionVM, choice: string, choiceLabel: string]
  /** 自由输入：作为一条新的 assumption 落库（规划会话载体的最小可用替代） */
  send: [text: string]
  start: []
  /** 过门：把 draft.stage 推到下一章（后端没有 runner，只能人点头） */
  advance: []
  /** 把 agent 填的默认（assumption）记作已接受 —— 否则后端门不开 */
  acceptDefaults: []
  openDoc: []
  openTickets: []
  /** 打开某条编排会话（拆分 / AC 起草）的原文 */
  openSession: [taskId: string]
  /** 建/打开规划会话 */
  startPlan: []
  openPlan: [taskId: string]
  /** 看某份文档全文 */
  openDocFile: [name: string]
  openDocPane: []
  'update:planAgent': [value: string]
  'update:planModel': [value: string]
}>()

const canStartPlan = computed(() => !!props.planAgent?.trim() && !props.planBusy)

const order: ChapterKey[] = ['intent', 'requirement', 'design', 'split']

/** 规划会话状态一句话：在跑 / 等你批 / 上一轮结束可以接着聊 */
const planStatus = computed(() => {
  const s = props.planSession?.status
  if (!s) return ''
  if (s === 'running' || s === 'pending') return '正在跑'
  if (s === 'waiting_input') return '等你批一下'
  if (s === 'completed') return '上一轮已结束，可以接着聊'
  if (s === 'failed') return '上一轮失败了，可以重开'
  if (s === 'cancelled') return '已取消'
  return s
})
const curIndex = computed(() => {
  if (props.stage === 'publish') return order.length
  return Math.max(0, order.indexOf(props.stage as ChapterKey))
})

interface Block {
  key: ChapterKey
  passed: boolean
  gateLabel?: string
  text: string
}

const blocks = computed<Block[]>(() => {
  const out: Block[] = []
  const last = Math.min(curIndex.value, order.length - 1)
  for (let i = 0; i <= last; i++) {
    const key = order[i]
    const passed = i < curIndex.value
    out.push({
      key,
      passed,
      gateLabel: i > 0 && out[i - 1]?.passed !== false ? gateLabel(order[i - 1]) : undefined,
      text: chapterText(key),
    })
  }
  return out
})

function gateLabel(prev: ChapterKey): string {
  const d = chapterDef(prev)
  if (prev === 'intent') return `Intent 通过 · ${props.assertions.length} 条理解`
  if (prev === 'requirement') {
    const pend = props.acCounts.pending
    return `Requirement 通过 · ${props.acCounts.all} 条标准${pend ? ` · 还有 ${pend} 条待定` : ''}`
  }
  if (prev === 'design') return `Design 通过`
  return `${d.label} 通过`
}

/**
 * 拆票章的计数口径：一行是节点还是票，只看数据里节点带不带 tickets。
 * 章节说明与文档卡片共用这一处 —— 两处各算一遍必然分叉（曾出现
 * 「9 个改动点、11 张票」配「11 个节点 · 18 张票」）。
 */
const splitTally = computed(() => {
  const inner = props.tickets.reduce((n, t) => n + (t.tickets?.length ?? 0), 0)
  if (inner) return { unit: '个执行节点', count: props.tickets.length, tickets: inner }
  return { unit: '个改动点', count: props.changePoints.length, tickets: props.tickets.length }
})

function chapterText(key: ChapterKey): string {
  if (key === 'intent') {
    const guest = props.assertions.filter((a) => a.state === 'defaulted').length
    return guest
      ? `先说我的理解，你看哪句不对。其中 ${guest} 条是我替你定的，单独标着。`
      : '先说我的理解，你看哪句不对。读完需求再问你，不用从零描述一遍。'
  }
  if (key === 'requirement') {
    return `用例与验收标准：用例是骨架，一共 ${props.acCounts.all} 条标准挂在下面。整份落在 requirement.md，不在会话里展开；这里只问会影响产品行为的那几条。`
  }
  if (key === 'design') {
    return '设计这一章：现状约束、方案与取舍、每条 AC 的验法。方案数由复杂度定，只有一条路就直说没得选。'
  }
  const t = splitTally.value
  return t.tickets
    ? `拆成 ${t.count} ${t.unit}、${t.tickets} 张票${t.unit === '个执行节点' ? '（节点内的票可以同一次跑）' : '，再聚合成执行节点'}。确认后会话就分叉，所以要你点头。`
    : '还没有拆出票。计划里没有节点时，这一章不会让你确认。'
}

/**
 * 过门。
 *
 * 原型里过门是 runner 自己做的（内容写完就切章）。后端没有 runner，所以这一版
 * 只能由人点：把 `draft.stage` 写到下一章。**这不是装饰按钮** —— 不点就永远停在
 * 当前章（`currentStage` 只在 assertions/nodes 刚出现时能推一次）。
 * runner 落地后删掉这块，改回自动切章。
 */
const nextLabel = computed(() => {
  const n = props.stage === 'publish' ? null : nextChapter(props.stage)
  return n ? `进入 ${chapterDef(n).label}` : ''
})
/**
 * 过不了门的原因。**只看本章自己的条件**：
 * 自检四项是 Engineering 章的事（那一章走「确认改动点」，不过门），
 * 放到这里会让 Intent / Business 章莫名其妙显示「还有没过项」。
 */
const advanceBlocked = computed(() => {
  if (!nextLabel.value) return ''
  if (props.stage === 'intent' && props.assertions.length === 0) return '这一章还没有一条理解：先在下面写一句'
  if (props.stage === 'requirement' && props.acCounts.all === 0)
    return '还没有验收标准：先去需求文档把用例和它的 AC 写出来（拆票必须有 AC）'
  return ''
})
const canAdvance = computed(() => !!nextLabel.value && !advanceBlocked.value && !props.starting)

/** 当前要答的那一条：第一张 open_question */
const ask = computed<AssertionVM | undefined>(() => props.assertions.find((a) => a.state === 'open'))

/** 已定的决策（折成一行用）。system_fact 不进：那是事实不是决策 */
const decided = computed(() => props.assertions.filter((a) => a.state === 'decided' && a.kind !== 'system_fact'))

const askOptions: ApOption[] = [  { key: 'A', label: '就按这个来', why: '定下来，继续往下走' },
  { key: 'B', label: '有偏差，我改', why: '在下面说哪句不对，我只改那一条' },
  { key: 'C', label: '还有别的约束', why: '补完重列一次，多约 5 分钟', ghost: true },
]

function onPick(key: string) {
  if (!ask.value) return
  const opt = askOptions.find((o) => o.key === key)
  emit('answer', ask.value, key, opt?.label ?? key)
}

/* 吸底区会盖住上文：切章后要滚到底，焦点卡才落在吸底区上方。
   停在顶部等于把刚收到的那张卡藏在吸底区下面（v5 验收卡整张不可见就是这么来的）。 */
const thr = ref<HTMLElement>()
let firstScroll = true
function toBottom() {
  nextTick(() => {
    const el = thr.value
    if (!el) return
    /* 继承来的规划是**一条记录**，要按时间从头读：滚到底等于把「提交需求」和
       「这些记录哪来的」一起藏掉，那一屏只剩过程行，还是像「什么都没有」。 */
    /* ≤360 行动卡不再吸顶（autopilot.css）：首屏滚到底会把「确认并开始」整块藏掉，
       所以这一档首屏回顶 —— 只做一次，中途发消息仍然跟到最新。 */
    const noSticky = typeof window !== 'undefined' && window.matchMedia('(max-width: 360px)').matches
    el.scrollTop = props.inherited || (firstScroll && noSticky) ? 0 : el.scrollHeight
    firstScroll = false
  })
}
watch(() => [props.stage, ask.value?.id, props.changePoints.length], toBottom, { immediate: true })

/** 右侧产物：只列这一章与已冻结的那些 */
const artifacts = computed<ApArtifactItem[]>(() => {
  // 有真实落盘状态就以它为准：四章到底有没有文档，只有文件系统说了算。
  // 之前这里是按「章有没有过门」推算的，于是 intent.md / design.md 永远写「未生成」。
  if (props.docs?.length) {
    return props.docs.map((d) => ({
      name: d.name,
      meta: d.exists ? `${d.lines ?? 0} 行 · 已落地` : d.error ? `读不出来：${d.error}` : '未生成',
      state: d.exists ? ('frozen' as const) : ('next' as const),
      open: d.exists ? () => emit('openDocFile', d.name) : undefined,
      openLabel: '看全文',
    }))
  }
  // 继承来的规划：四章里只有 requirement.md 真的有内容（AC），
  // 写「未生成」等于骗人；tasks.md 只有提案，写「已冻结」也是骗人。
  const inh = props.inherited
  if (inh) {
    const all = props.acCounts.all
    return [
      { name: 'intent.md', meta: '未生成 · 拆分链路没有这一章', state: 'next' as const },
      all
        ? { name: 'requirement.md', meta: `${all} 条标准 · ${props.acCounts.ok} 已定`, state: 'frozen' as const }
        : { name: 'requirement.md', meta: '还没有标准', state: 'next' as const },
      { name: 'design.md', meta: '未生成', state: 'next' as const },
      inh.proposalTitles.length
        ? {
            name: 'tasks.md',
            meta: `${inh.proposalTitles.length} 张票提案 · 待确认`,
            state: 'draft' as const,
          }
        : { name: 'tasks.md', meta: '还没有票', state: 'next' as const },
    ]
  }
  const out: ApArtifactItem[] = []
  const cur = curIndex.value
  for (let i = 0; i < CHAPTERS.length; i++) {
    const c = CHAPTERS[i]
    if (i < cur) out.push({ name: c.doc, meta: '已冻结 · 改要回到这一章', state: 'frozen' as const })
    else if (i === cur) out.push({ name: c.doc, meta: curMeta(c.key), state: 'draft' as const })
    else out.push({ name: c.doc, meta: '未生成 · 过门后开始', state: 'next' as const })
  }
  return out
})

function curMeta(key: ChapterKey): string {
  if (key === 'intent') return `${props.assertions.length} 条理解${ask.value ? ' · 1 个待定' : ' · 未过门'}`
  if (key === 'requirement') {
    // 用例数只从真数据算（老需求没有 usecase，就不显示这一段，不编）
    const uc = new Set(props.acRows.map((r) => (r.usecase ?? '').trim()).filter(Boolean)).size
    const head = uc ? `${uc} 个用例 · ` : ''
    return `${head}${props.acCounts.all} 条 · ${props.acCounts.ok} 已定 · ${props.acCounts.defaulted} 按默认`
  }
  if (key === 'design') return '方案、取舍与每条 AC 的验法'
  // 一行一节点还是一行一票看数据：只报节点数会把票数说没了。
  const t = splitTally.value
  return `${t.count} ${t.unit} · ${t.tickets} 张票`
}

// 输入框的占位文案与 chips 随章变化 —— chips 是「当前上下文能说的三句话」，不是快捷菜单。
const composerPlaceholder = computed(() => {
  if (ask.value) return `回 ${ask.value.id}，或直接说你的要求…`
  // 规划会话在的时候，这里的输入不喂给 agent（只落成 assumption）——
  // 不说明这一点，人会以为自己在跟规划会话对话。
  if (props.planSession) return '这里只记你的假设；要让 agent 动手，点上方「打开规划会话 →」'
  if (props.stage === 'split') return '改哪一组，或直接说「第 3 组拆成 3 张」…'
  if (props.stage === 'design') return '选一条路，或者说「先给我看影响面」…'
  if (props.stage === 'requirement') return '回某一条标准，或直接说某个用例漏了什么…'
  return '先说你已经确定的约束，我会一起考虑…'
})

const composerChips = computed<ApChip[]>(() => {
  // ★ 每颗 chip 必须有 fill：ApComposer 只负责 emit('chip')，而这里没有 @chip 监听者
  //   （只监听 @send）—— 没有 fill 的 chip 点了就是一个字都不变的死控件。
  if (props.stage === 'split') {
    return [{ label: '@ 改动点 1', fill: '@ 改动点 1 ' }, { label: '拆细一点', fill: '拆细一点：' }]
  }
  if (props.stage === 'design') return [{ label: '先说代价', fill: '先说代价：' }, { label: '都可以', fill: '都可以，按你的建议' }]
  if (props.stage === 'requirement') {
    const p = props.acRows.find((r) => r.state === 'pending')
    return p ? [{ label: `@ ${p.id}`, fill: `@ ${p.id} ` }, { label: '按默认就行', fill: '按默认就行' }] : [{ label: '按默认就行', fill: '按默认就行' }]
  }
  return [{ label: '@ 第 1 条', fill: '@ 第 1 条 ' }, { label: '这次不做什么', fill: '这次不做：' }]
})
</script>

<template>
  <div class="conv">
    <div ref="thr" class="cvthr">
      <!-- 行动区是内容的一部分，不再单独占一条通栏：与消息同宽、滚动时吸顶。
           一句话只在一个高度出现 —— 顶部不再有第二处报状态。 -->
      <div v-if="$slots.action" class="cvact">
        <slot name="action" />
      </div>
      <!-- 规划会话：四章都该在这一条会话里推进。没有它的时候，下面那四段模板
           就是全部内容 —— 用户只能对着模板猜从哪开口。 -->
      <div class="plancard" :class="{ live: !!planSession }">
        <div class="pc-l">
          <div class="pc-head">
            <div class="pc-t">
              规划会话
              <span v-if="planSession" class="pc-s">{{ planStatus }}</span>
              <span v-if="planSession?.agent" class="pc-agent">{{ planSession.agent }}</span>
            </div>
            <button
              v-if="planSession"
              class="btn ghost sm"
              type="button"
              @click="emit('openPlan', planSession.id)"
            >
              打开规划会话 →
            </button>
          </div>
          <div class="pc-d">
            <template v-if="planSession">
              需求对齐 → 产品用例 → 设计 → 拆票，四份文档都在这条会话里落地。
            </template>
            <template v-else>
              需求文档还没有内容。开一条规划会话，从需求对齐开始，把四份文档逐份写出来。
            </template>
          </div>
          <!-- 开会话前：Agent / 模型铺在文案下（默认首选）；开过后收起 -->
          <div v-if="!planSession" class="pc-actions">
            <label class="fld">
              <span>Agent</span>
              <select
                class="sel"
                :value="planAgent || ''"
                :disabled="planBusy"
                aria-label="规划 Agent"
                data-testid="plan-agent-select"
                @change="emit('update:planAgent', ($event.target as HTMLSelectElement).value)"
              >
                <option v-for="a in planCatalog || []" :key="a.id" :value="a.id">{{ a.name }}</option>
              </select>
            </label>
            <label class="fld">
              <span>模型</span>
              <select
                class="sel"
                :value="planModel || ''"
                :disabled="planBusy || !planAgent"
                aria-label="规划模型"
                data-testid="plan-model-select"
                @change="emit('update:planModel', ($event.target as HTMLSelectElement).value)"
              >
                <option value="">默认</option>
                <option v-for="m in planModels || []" :key="m.value" :value="m.value">{{ m.name }}</option>
              </select>
            </label>
            <button
              class="btn primary"
              type="button"
              data-testid="plan-start-btn"
              :disabled="!canStartPlan"
              @click="emit('startPlan')"
            >
              {{ planBusy ? '正在开…' : '开始规划' }}
            </button>
          </div>
        </div>
      </div>
      <ApMsg v-if="reqBody" me dim who="你" name="你" :meta="['刚提交需求']">
        <div class="cvbub">{{ reqBody }}</div>
      </ApMsg>

      <!-- 口径：规划会话在的时候，四章的唯一书写入口就是它。下面这套「断言 + 过门」是
           规划会话之前的历史路径 —— 两套都当主路径讲，人不知道该信哪一套。
           这里保留它的展示（历史需求还要看断言与 AC），但明确标成只读、且不再提供过门。 -->
      <div v-if="planSession" class="legacyhint">
        需求文档由上面的规划会话书写，系统只读它落盘的文档。
        下面这段是旧的自绘视图（断言 / 过门），保留作历史记录，<b>在这里点「过门」不会推进规划会话</b>。
      </div>

      <!-- 继承来的规划：四章模板在这里只会是空壳（断言、节点都是空的），
           真正发生过的是拆分/起草会话。所以这一段换成事实记录，不装作在对话。 -->
      <ApMsg
        v-if="inherited"
        who="P"
        name="pieqi"
        :meta="['规划记录 · 拆分/起草会话产出', '可在本页确认与编辑']"
        chip="刚刚"
        focus
      >
        这条需求的拆分和 AC 起草是在各自的会话里做的，本页没有对应的规划会话
        （后端还没有这个载体）。下面是它们留下的记录，原文点进去看。
        <ApInheritedPlan
          :trace="inherited.trace"
          :ac-rows="acRows"
          :ac-counts="acCounts"
          :proposal-titles="inherited.proposalTitles"
          :agent-ac-count="inherited.agentAcCount"
          @open-session="(id: string) => emit('openSession', id)"
          @open-doc="emit('openDoc')"
        />
      </ApMsg>

      <template v-else>
      <template v-if="!blank">
      <template v-for="(b, i) in blocks" :key="b.key">
        <ApGate v-if="b.gateLabel" :label="b.gateLabel" />
        <ApMsg
          :who="b.key === 'split' && blockers.length ? '!' : 'P'"
          :name="b.key === 'split' && blockers.length ? '不能开始' : 'pieqi'"
          :meta="[`${chapterDef(b.key).label} · 第 1 轮`]"
          :chip="b.passed ? undefined : '刚刚'"
          :dim="b.passed"
          :focus="!b.passed && i === curIndex"
        >
          <template v-if="b.passed">
            {{ b.text }}
            <!-- 已答的决策只留一行：40 个决策之后还能翻回「当时为什么这么定」 -->
            <ApDecidedFolds v-if="i === curIndex - 1" :assertions="decided" />
          </template>
          <template v-else>
            {{ b.text }}
            <ChapterIntent v-if="b.key === 'intent'" :assertions="assertions" />
            <ChapterRequirement
              v-else-if="b.key === 'requirement'"
              :rows="acRows"
              :counts="acCounts"
              :group-summary="groupSummary"
              :open-doc="() => emit('openDoc')"
            />
            <ChapterDesign
              v-else-if="b.key === 'design'"
              :assertions="assertions"
              :preference="solutionPreference"
              :idea="solutionIdea"
            />
            <ChapterSplit
              v-else
              :change-points="changePoints"
              :checks="checks"
              :blockers="blockers"
              :publish-blocked="publishBlocked"
              :starting="starting"
              @start="emit('start')"
              @back="emit('openDoc')"
              @accept-defaults="emit('acceptDefaults')"
            />
            <!-- 过门：人点头才切章（后端没有 runner，见脚本里的注释）。
                 规划会话存在时不出现：它只改 draft.stage，推进不了规划会话。 -->
            <div v-if="canAdvance && !planSession" class="nextgate">
              <span class="q">{{ '这一章没问题？' }}</span>
              <button class="btn primary" type="button" :disabled="starting" @click="emit('advance')">
                {{ nextLabel }}
              </button>
              <span class="why">过门后这一章冻结，要改得回到这一章</span>
            </div>
            <div v-else-if="advanceBlocked && !planSession" class="nextgate quiet">
              <span class="why">{{ advanceBlocked }}</span>
              <!-- 缺 AC 的出口是需求文档（本页就能编辑，不再跳旧版） -->
              <button v-if="stage === 'requirement'" class="link" type="button" @click="emit('openDoc')">
                去写标准
              </button>
            </div>
          </template>
        </ApMsg>
      </template>
      </template>
      </template>

      <!-- 拆票卡：唯一能出票的入口，跨章，所以放在流的末尾而不是某一章里 -->
      <div v-if="$slots.split" style="padding: 2px 0 6px"><slot name="split" /></div>

      <ApAskDock
        v-if="ask"
        :tag="`待你回答 · ${ask.id}`"
        :question="ask.text"
        :options="askOptions"
        :hints="['点一下即发出，不用再按「确定」', '发错在输入框上方撤销']"
        @pick="onPick"
      />
    </div>

    <!-- 空白需求没有四章，产物条跟着藏起来：不然页面上会多出「intent.md 0 条理解 · 未过门」这种空壳 -->
    <ApArtifactRail
      v-if="!blank"
      title="本章产物"
      :items="artifacts"
      :assertions="assertions.map((a) => ({ text: a.text, state: a.state }))"
      @open-doc="emit('openDocPane')"
      note="会话可以很长，过门只认这几份文档里的内容。"
    />
  </div>

  <!-- 输入框是**唯一入口**：不设补充模式，没有第二个框、没有抽屉。
       chips 随章变化 —— 它是「当前上下文能说的三句话」，不是快捷菜单。 -->
  <ApComposer
    :placeholder="composerPlaceholder"
    :chips="composerChips"
    @send="(t) => emit('send', t)"
  />
</template>
