<script setup lang="ts">
// 拆票卡：**唯一**能出票的入口。
//
// 为什么必须有这张卡（而不是把按钮塞进某一章）：能出票的是后端 `suggest` +
// `confirm` 这条链（agent 写提案 → 人确认 → planned Task），它跨 Business /
// Engineering 两章，而且老需求的 draft 是空的，四章根本指不到它。
//
// 四态互斥，与旧页保持一致（同一套后端语义，别在这里另发明一套）：
//   gate      缺合入分支 / 零 AC —— 先把前置补上（SplitBlockedPanel 的 gate/acceptance）
//   blocked   agent 自己说拆不了 —— 回答它的问题再重拆
//   proposal  有提案 —— 打开泳道编辑器确认
//   idle      什么都没有 —— 选 agent 直接拆
import { computed } from 'vue'
import ApCard from './components/ApCard.vue'
import SplitBlockedPanel from '@/features/requirement/SplitBlockedPanel.vue'
import type { AcceptanceItem, ProposedTaskNode, SplitBlock } from '@/types/requirement'
import type { AgentModelDto } from '@/types/api'

/** 已生成节点的一行：拆票后就在这里指定「谁来做」 */
export interface SplitNodeRow {
  nodeId: string
  /** 该节点已物化的 planned 票 id（有就一起改，别只改 draft） */
  taskId?: string
  title: string
  /** 节点内的票数 */
  tickets: number
  /** 覆盖的 AC，形如「AC-1.1 / AC-1.2」；空串 = 没覆盖 */
  ac: string
  agent: string
}

type SplitPhase = 'idle' | 'gate' | 'blocked' | 'proposal' | 'running' | 'planned'

const props = defineProps<{
  phase: SplitPhase
  /** gate 面板走哪一态：缺分支 = gate，零 AC = acceptance */
  gateMode: 'gate' | 'acceptance'
  agent: string
  model: string
  catalog: { id: string; name: string }[]
  /** 可选模型：value 是不透明串必须原样回传，name 才是给人看的 */
  models: AgentModelDto[]
  modelsLoaded: boolean
  busy: boolean
  /** 提案节点（用于列出前几条与张数） */
  nodes: ProposedTaskNode[]
  block?: SplitBlock | null
  branch: string
  candidateBranch: string
  body: string
  acceptance?: AcceptanceItem[]
  drafting: boolean
  /** 已有票：确认会整表覆盖 */
  hasTasks: boolean
  /** 编排会话（拆分 / 起草）的 task id，running 时给「看会话」 */
  sessionId?: string
  /**
   * 编排会话此刻的待审批动作（摘要）。有值 = agent 停在一个要人批准的调用上，
   * 不是"正在拆"。这两种情况在界面上必须分开说：前者在等人，干等下去不会自行推进。
   */
  awaiting?: string
  /**
   * 已经生成好的执行节点数 / 其中的票总数（SSDD 第 4 章：tasks.md → nodes）。
   *
   * 为什么要单独传：这些节点进的是 PlanDraft，不进 `suggest` 那份内存提案
   * （重启即丢）。只认提案的话，9 个节点躺在 draft 里，卡片仍然说「还没拆」。
   */
  plannedNodes?: number
  plannedTickets?: number
  /**
   * 已生成节点明细（含当前 Agent）。
   *
   * 为什么放在这张卡上：拆票和「谁来做」是同一个决策点。放任务 tab 的话，
   * 方案页只留一句「去任务补」，人得先切走再回来确认自己拆得对不对。
   * 但**启动仍然在任务 tab**：开工属于施工段，这张卡只回答「谁做」。
   */
  nodeRows?: SplitNodeRow[]
  /** 需求里的 AC 总数，用来在卡头报「AC 覆盖 x/y」（窄屏把逐行 AC 收起来了） */
  acTotal?: number
  /** 设置页的首选 Agent：没逐票指定的按它跑（方案页只读，只负责说清这件事） */
  preferredAgent?: string
  /** 任务已经开跑/跑完 —— 方案页那句「去任务页启动」就不该再出现 */
  started?: boolean
  /**
   * tasks.md 已落盘且还没生成节点 —— 给「按文档生成」入口。
   *
   * 生成任务列表属于**方案**（拆票 / 导入 / 补票同一件事），所以入口长在这张卡上，
   * 任务 tab 只负责执行。条件窄：前 3 章点它会报「tasks.md 不存在」。
   */
  canImportTasks?: boolean
}>()

const emit = defineEmits<{
  'update:agent': [value: string]
  'update:model': [value: string]
  suggest: []
  draft: []
  save: [payload: { integration_branch: string; body: string; acceptance: AcceptanceItem[]; resuggest: boolean }]
  discard: []
  /** 打开泳道编辑器 */
  confirm: []
  /** 去需求文档补 AC */
  editAcceptance: []
  openSession: [taskId: string]
  /** 去任务 tab 看已生成的执行节点 */
  openTickets: []
  /** 按 tasks.md 生成执行节点（票 + 节点 + 节点依赖） */
  importTasks: []
  /** 手工补一票（不进提案，已有票时按 expand 追加） */
  addTicket: []
}>()

const missingAgents = computed(() => (props.nodeRows ?? []).filter((n) => !n.agent).length)
/** 节点并集覆盖了几条 AC：窄屏不逐行报，收到卡头一行说清 */
const coveredAcs = computed(() => {
  const set = new Set<string>()
  for (const n of props.nodeRows ?? []) {
    if (!n.ac) continue
    for (const part of n.ac.split(' / ')) if (part) set.add(part)
  }
  return set.size
})
/** 首选 Agent 的显示名：`agentStore.defaultAgent` 给的是 id（cursor），直接显示像裸值 */
const preferredName = computed(() => {
  const id = props.preferredAgent
  if (!id) return ''
  return props.catalog.find((a) => a.id === id)?.name || id
})

/** 这一行实际会用什么 Agent：指定过的用它，没指定的用首选，再没有就是「未指定」 */
function agentLabel(n: SplitNodeRow): string {
  if (n.agent) return props.catalog.find((a) => a.id === n.agent)?.name || n.agent
  if (preferredName.value) return `${preferredName.value}（默认）`
  return '未指定'
}

const headRight = () => {
  if (props.phase === 'planned') {
    // 有节点明细就以它为准：`plannedTickets` 数的是**已物化的 task**，
    // 票还在 draft 里时它是 0，卡头就会写「0 张票」而每行写着「1 张票」。
    if (props.nodeRows?.length) {
      const n = props.nodeRows.length
      const t = props.nodeRows.reduce((s, r) => s + r.tickets, 0)
      return `${n} 个节点 · ${t} 张票`
    }
    return `${props.plannedNodes ?? 0} 个节点 · ${props.plannedTickets ?? 0} 张票`
  }
  if (props.phase === 'proposal') return `${props.nodes.length} 张待确认`
  if (props.phase === 'running') return props.awaiting ? '等你批准' : '进行中'
  if (props.phase === 'blocked') return '被拦住'
  return '还没拆'
}

/**
 * idle 分支的一句话提醒。
 *
 * 这里**不能**写死「零 AC 时拆不了」：能走到 idle 就说明合入分支和 AC 都齐了
 * （零 AC 走的是 gate / acceptance 那一支）。文案与实际条件相反时，用户会以为
 * 自己还有东西没填 —— 2026-11-28 在正式环境上就是这个错误：8 条 AC 的需求下面
 * 挂着「零 AC 时拆不了」。
 */
const idleHint = (): string => {
  if (!props.modelsLoaded && props.agent) return '模型列表拉取中，先不选也能拆（用 agent 默认）。'
  const n = props.acceptance?.length ?? 0
  if (!n) return '零 AC 时拆不了：票的 covers_ac 会全是悬空引用。先写标准，或让 Agent 起草。'
  return `票的 covers_ac 会指向这 ${n} 条标准；拆完你点头才会真的开跑。`
}
</script>

<template>
  <ApCard title="节点与票" :header-right="headRight()" tone="hot">
    <div class="spb">
    <!-- 1. 什么都没有：选 agent 直接拆 -->
    <template v-if="phase === 'idle'">
      <p style="margin: 0 0 10px; font-size: 12.5px; color: var(--text2); line-height: 1.7">
        Agent 会读需求说明和仓库现状，拆成按依赖排好的票（design → fe → be → test），
        每张票写清做什么、覆盖哪几条标准。<b>票要你点头才会真的开跑</b>。
      </p>
      <div class="splrow">
        <label class="fld">
          <span>Agent</span>
          <select
            class="sel"
            :value="agent"
            :disabled="busy"
            aria-label="拆分 Agent"
            @change="emit('update:agent', ($event.target as HTMLSelectElement).value)"
          >
            <option v-for="a in catalog" :key="a.id" :value="a.id">{{ a.name }}</option>
          </select>
        </label>
        <label class="fld">
          <span>模型</span>
          <select
            class="sel"
            :value="model"
            :disabled="busy"
            aria-label="拆分模型"
            @change="emit('update:model', ($event.target as HTMLSelectElement).value)"
          >
            <option value="">默认</option>
            <option v-for="m in models" :key="m.value" :value="m.value">{{ m.name }}</option>
          </select>
        </label>
        <button class="btn primary" type="button" :disabled="busy || !agent" @click="emit('suggest')">
          让 Agent 拆分
        </button>
      </div>
      <p style="margin: 8px 0 0; font-size: 11.5px; color: var(--text3); line-height: 1.6">
        {{ idleHint() }}
        <button class="link" type="button" style="margin-left: 6px" @click="emit('editAcceptance')">
          看验收标准
        </button>
      </p>
      <!-- 文档先写完了（第 4 章落盘）：不必再让 Agent 拆一遍，按文档生成即可 -->
      <p v-if="canImportTasks" style="margin: 6px 0 0; font-size: 11.5px; color: var(--text3); line-height: 1.6">
        或者直接按已经写好的 tasks.md 生成：
        <button class="link" type="button" data-testid="import-tasks" :disabled="busy" @click="emit('importTasks')">
          从 tasks.md 生成节点 →
        </button>
      </p>
    </template>

    <!-- 2. 进行中 -->
    <template v-else-if="phase === 'running'">
      <!-- 在等人 ≠ 在干活：agent 停在一个要批准的调用上时，转圈文案会让人白等 -->
      <p v-if="awaiting" style="margin: 0; font-size: 12.5px; color: var(--text2); line-height: 1.6">
        <b style="color: var(--text)">等你批准。</b>
        拆分会话停在「{{ awaiting }}」上，批了才继续往下拆。
        <button v-if="sessionId" class="link" type="button" @click="emit('openSession', sessionId)">
          去会话批一下 →
        </button>
      </p>
      <p v-else style="margin: 0; font-size: 12.5px; color: var(--text2); display: flex; align-items: center; gap: 8px">
        <span class="spin" />
        {{ drafting ? 'Agent 正在起草验收标准，写完会自动重跑拆分…' : 'Agent 正在拆分，完成后提案出现在这里' }}
        <button v-if="sessionId" class="link" type="button" style="margin-left: auto" @click="emit('openSession', sessionId)">
          看会话 →
        </button>
      </p>
    </template>

    <!-- 3. 前置没满足 / agent 说拆不了 -->
    <template v-else-if="phase === 'gate' || phase === 'blocked'">
      <SplitBlockedPanel
        :mode="phase === 'blocked' ? 'blocked' : gateMode"
        :block="phase === 'blocked' ? block : null"
        :candidate-branch="candidateBranch"
        :integration-branch="branch"
        :body="body"
        :acceptance="acceptance"
        :busy="busy"
        :drafting="drafting"
        @save="(p) => emit('save', p)"
        @discard="emit('discard')"
        @draft="emit('draft')"
      />
    </template>

    <!-- 5. 已有执行节点（tasks.md 生成，或发布前的 draft）：这条链不经过内存提案 -->
    <template v-else-if="phase === 'planned'">
      <p style="margin: 0 0 10px; font-size: 12.5px; color: var(--text2); line-height: 1.6">
        来自 <code>tasks.md</code>：节点是一次执行，票是其中的工作量，验收按票核。
      </p>

      <!-- 拆票后就在这儿指定执行 Agent：拆票和「谁来做」是同一个决策点。
           启动不在这里 —— 开工属于施工段，按钮在「任务」tab。 -->
      <!-- 只读：方案页负责「拆成什么样」，指定 Agent 与启动都在任务页。
           同一份票在两处可改就会漂——这里只显示这一行实际会用谁。 -->
      <div v-if="nodeRows?.length" class="npick">
        <div class="np-h">
          <span class="np-ht">节点与执行 Agent</span>
          <span class="np-sum">
            <template v-if="acTotal">AC 覆盖 {{ coveredAcs }}/{{ acTotal }}</template>
          </span>
        </div>
        <ul class="np-list">
          <li v-for="n in nodeRows" :key="n.nodeId" :class="{ miss: !n.agent }">
            <span class="np-id">{{ n.nodeId }}</span>
            <span class="np-t" :title="n.title">{{ n.title }}</span>
            <span class="np-m">{{ n.tickets }} 张票<template v-if="n.ac"> · {{ n.ac }}</template></span>
            <span class="np-a" :class="{ def: !n.agent }">{{ agentLabel(n) }}</span>
          </li>
        </ul>
        <p v-if="!started" class="np-note" :class="{ warn: missingAgents > 0 && !preferredName }">
          <template v-if="missingAgents && preferredName">
            {{ missingAgents }} 个节点没单独指定，按默认 {{ preferredName }} 跑。
          </template>
          <template v-else-if="missingAgents">还没定执行 Agent，先去任务页指定。</template>
          <template v-else>执行 Agent 都定了。</template>
          去任务页启动开发。
        </p>
      </div>

      <div class="splrow">
        <!-- 「去任务」只在这里出现一次：note 不再复述、页脚也不再提，
             同一句在同一张卡里说三遍是上一版的问题。 -->
        <button class="btn ghost sm" type="button" :disabled="busy" @click="emit('openTickets')">
          {{ started ? '去任务页看进度' : '去任务页启动开发' }}
        </button>
        <button class="btn ghost sm" type="button" :disabled="busy" @click="emit('addTicket')">
          + 手工补一票
        </button>
        <button class="btn text" type="button" :disabled="busy" @click="emit('suggest')">
          重新拆（整表替换）
        </button>
      </div>
    </template>

    <!-- 4. 有提案 -->
    <template v-else>
      <ul class="spllist">
        <li v-for="(n, i) in nodes.slice(0, 6)" :key="n.temp_id">
          <span class="n">{{ i + 1 }}</span>
          <span class="t">{{ n.title || n.temp_id }}</span>
          <span class="r">{{ n.role || 'other' }}</span>
          <span v-if="n.covers_ac?.length" class="ac">{{ n.covers_ac.length }} AC</span>
        </li>
        <li v-if="nodes.length > 6" class="more">还有 {{ nodes.length - 6 }} 张</li>
      </ul>
      <p v-if="hasTasks" class="warnline">
        已经有票了。确认这批会<b>整表替换</b>：旧票标为废弃（cancelled），不会追加。
      </p>
      <div class="splrow">
        <button class="btn primary" type="button" :disabled="busy" @click="emit('confirm')">
          逐张看并确认
        </button>
        <button class="btn ghost" type="button" :disabled="busy" @click="emit('suggest')">重新生成</button>
        <button class="btn text" type="button" :disabled="busy" @click="emit('discard')">丢弃提案</button>
      </div>
    </template>
    </div>
  </ApCard>
</template>

<style scoped>
.spb {
  padding: 10px 11px 11px;
}
.splrow {
  display: flex;
  align-items: flex-end;
  gap: 8px;
  flex-wrap: wrap;
}
.fld {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 7.5rem;
  flex: 1 1 7.5rem;
}
.fld > span {
  font-size: 11px;
  color: var(--text3);
}
.sel {
  height: 30px;
  padding: 0 6px;
  border: 1px solid var(--border);
  border-radius: 7px;
  background: var(--surface);
  color: var(--text);
  font-size: 12.5px;
}
.spllist {
  list-style: none;
  margin: 0 0 10px;
  padding: 0;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  overflow: hidden;
}
.spllist li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  font-size: 12.5px;
  border-bottom: 1px solid var(--border-subtle);
}
.spllist li:last-child {
  border-bottom: 0;
}
.spllist .n {
  width: 16px;
  color: var(--text3);
  font-variant-numeric: tabular-nums;
}
.spllist .t {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.spllist .r,
.spllist .ac {
  font-size: 11px;
  color: var(--text3);
}
.spllist .more {
  color: var(--text3);
  font-size: 11.5px;
}
.warnline {
  margin: 0 0 8px;
  padding: 6px 9px;
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--warning);
  background: var(--warn-bg);
  border: 1px solid var(--warn-border);
  border-radius: 7px;
}
.spin {
  width: 11px;
  height: 11px;
  border: 1.6px solid var(--border-strong);
  border-top-color: var(--accent);
  border-radius: 50%;
  animation: spl-spin 0.8s linear infinite;
  flex: none;
}
@keyframes spl-spin {
  to {
    transform: rotate(360deg);
  }
}
/* 拆票后的「谁来做」：一行一节点，Agent 下拉靠右。
   这张卡在会话流末尾，宽度跟消息一致（不是整页宽），所以不设固定列宽。 */
.npick {
  margin: 0 0 10px;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  overflow: hidden;
}
.np-h {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 9px;
  background: var(--surface-subtle, transparent);
  border-bottom: 1px solid var(--border-subtle);
  font-size: 11.5px;
  color: var(--text2);
}
.np-ht {
  font-weight: 600;
  color: var(--text);
}
.np-sum {
  font-size: 11px;
  color: var(--text3);
  white-space: nowrap;
}
/* 行尾那一格：谁来做。指定过的实色，走默认的弱一档（它是「没选」的结果，不是选择） */
.np-a {
  flex: none;
  max-width: 40%;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  font-size: 11.5px;
  color: var(--text2);
}
.np-a.def {
  color: var(--text3);
}
.np-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.np-list li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 9px;
  min-width: 0;
  font-size: 12px;
  border-bottom: 1px solid var(--border-subtle);
}
.np-list li:last-child {
  border-bottom: 0;
}
.np-list li.miss {
  background: var(--warn-bg, transparent);
}
.np-id {
  flex: none;
  font-family: var(--mono, ui-monospace, monospace);
  font-size: 11px;
  color: var(--text3);
}
.np-t {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  color: var(--text);
}
.np-m {
  flex: none;
  font-size: 11px;
  color: var(--text3);
  white-space: nowrap;
}
.np-note {
  margin: 0;
  padding: 7px 9px;
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--text3);
  background: var(--surface-subtle, transparent);
}
/* 还差 Agent 是「现在不能开工」的原因，不是普通说明 —— 给橙色，与行内 miss 一致 */
.np-note.warn {
  color: var(--warning);
  background: var(--warn-bg, transparent);
}
@media (max-width: 720px) {
  /* 窄屏一行一节点：编号 + 标题（省略）+ 下拉。
     逐行的「票数 · AC」收进卡头那一行 —— 否则一行变三行，6 个节点占掉一整屏。 */
  .np-h {
    flex-wrap: wrap;
    row-gap: 4px;
  }
  .np-sum {
    flex: 1 1 100%;
    order: 3;
    white-space: normal;
  }
  .np-list li {
    flex-wrap: nowrap;
    gap: 6px;
    padding: 4px 9px;
  }
  .np-t {
    flex: 1 1 auto;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  .np-m {
    display: none;
  }
  .np-a {
    max-width: 46%;
  }
}
</style>
