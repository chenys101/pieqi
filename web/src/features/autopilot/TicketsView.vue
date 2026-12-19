<script setup lang="ts">
// 任务列表：执行期的**唯一入口**。
//
// 三态同源，不是三个页面（v3.1 的合并点）：
//   执行中 —— 正常列表；你回来 —— 顶部多一条「变了什么」；完成 —— 顶部换成结果摘要。
//
// 两条不做的事：
//   · 不显示百分比/进度条。6 张票里 2 张完成的「33%」没有信息量，还会掩盖「1 张卡住」。
//   · 这里没有输入框。列表不是会话，要说话就进票。
import { computed } from 'vue'
import type { AcRowVM, ChangePointVM, CompletionVM, DeliveryVM, TicketCounts, TicketVM } from './vm'
import { coveringAC, humanDuration, mergePublishLabel, ticketAction, ticketLabel, ticketStateLabel } from './vm'
import RequirementSandboxHint from '@/features/requirement/RequirementSandboxHint.vue'

const props = defineProps<{
  /** 需求级沙箱默认值：与票自身快照共同决定沙箱提示显隐 */
  sandboxEnabled?: boolean
  changePoints: ChangePointVM[]
  tickets: TicketVM[]
  counts: TicketCounts
  delivery: DeliveryVM
  /** 需求级完成态唯一派生结果：完成度 / 验收 / 合并发布结论都读它 */
  completion: CompletionVM
  /** AC 清单：票行「覆盖 acN」按它同源过滤（AC-3.4 / 3.5） */
  acRows: AcRowVM[]
  /** 执行期是否已收尾（全部票完结且验收通过） */
  finished: boolean
  /** 离开期间的「变了什么」；空数组 = 不显示那一条 */
  changes: { kind: 'wait' | 'bad' | 'ok'; text: string; at: string }[]
  awayMinutes: number
  /** 结果卡：预览地址 / 改动量，来自任务 artifacts 与 diffStat */
  result?: { previewUrl?: string; files?: number; additions?: number; deletions?: number; commits?: number }
  onOpenTicket: (t: TicketVM) => void
  onOpenPlan: () => void
  /** 启用中的 Agent 目录（开工前改执行配置） */
  catalog?: { id: string; name: string }[]
  /** 按 agent id 取模型清单 */
  modelsOf?: (agent: string) => { value: string; name: string }[]
}>()

const emit = defineEmits<{
  verify: []
  /** 合并这一步按 D2 不新建后端能力：点开只给命令 */
  mergeHelp: []
  /** 缺 agent 的票：选 agent 后启动 */
  startTicket: [ticket: TicketVM]
  /** 给节点派角色（文档推不出角色，发布门禁却硬性要求） */
  setRole: [nodeId: string, role: string]
  /** 开工前改执行 Agent/模型 */
  setExec: [payload: { nodeId: string; taskId?: string; agent: string; model: string }]
  /** 组头：本组 planned 票统一 Agent */
  setGroupExec: [payload: { nodeIds: string[]; agent: string }]
}>()

/** 派得出去的角色：其余（fix）属于执行期修正，不该在规划里选 */
const ROLE_CHOICES = [
  { value: 'backend', label: '开发（后端）' },
  { value: 'frontend', label: '开发（前端）' },
  { value: 'test', label: '测试' },
  { value: 'design', label: '设计/文档' },
  { value: 'review', label: '评审' },
]

function onRolePick(e: Event, nodeId: string) {
  const v = (e.target as HTMLSelectElement).value
  if (v) emit('setRole', nodeId, v)
}

function isPlanned(t: TicketVM): boolean {
  return t.status === 'planned'
}

function onAgentPick(e: Event, t: TicketVM) {
  const agent = (e.target as HTMLSelectElement).value
  emit('setExec', { nodeId: t.nodeId, taskId: t.id || undefined, agent, model: '' })
}

function onModelPick(e: Event, t: TicketVM) {
  const model = (e.target as HTMLSelectElement).value
  emit('setExec', {
    nodeId: t.nodeId,
    taskId: t.id || undefined,
    agent: t.agent || '',
    model,
  })
}

function onBatchPick(e: Event, cp: ChangePointVM) {
  const agent = (e.target as HTMLSelectElement).value
  ;(e.target as HTMLSelectElement).value = ''
  if (!agent) return
  const nodeIds = cp.tickets.filter((t) => isPlanned(t)).map((t) => t.nodeId)
  if (nodeIds.length) emit('setGroupExec', { nodeIds, agent })
}

function modelsFor(agent: string | undefined) {
  if (!agent || !props.modelsOf) return [] as { value: string; name: string }[]
  return props.modelsOf(agent)
}

/** 组内票数：一组 = 一个执行节点，票数看节点内 tickets（老数据一个节点一票） */
function groupTicketCount(cp: ChangePointVM): number {
  const inner = cp.tickets[0]?.tickets?.length ?? 0
  return inner || cp.tickets.length
}

/** 票行「覆盖 acN」只显示 AC 清单里真实存在的编号（AC-3.4 / 3.5 同源过滤）。 */
function coveredAC(t: TicketVM): string[] {
  return coveringAC(t.coversAC, props.acRows)
}

/** 节点内票的总数（SSDD Split 章：多票合成一个节点；老数据为 0） */
const ticketSum = computed(() => props.tickets.reduce((n, t) => n + (t.tickets?.length ?? 0), 0))
/**
 * 一行一票还是一行一节点，要看数据：节点带 tickets 时行是**执行节点**，
 * 说「9 张票」就把 16 张票说没了（16 张票塞进 9 个节点）。
 */
const unit = computed(() =>
  ticketSum.value
    ? `${props.counts.total} 个节点 · ${ticketSum.value} 张票`
    : `${props.counts.total} 张票`,
)
/** 量词跟着行的身份走：行是节点就说「9 个」，是票才说「9 张」 */
const q = computed(() => (ticketSum.value ? '个' : '张'))

const sumbarText = computed(() => {
  const c = props.counts
  const n = q.value
  const parts = [unit.value]
  if (c.wait) parts.push(`${c.wait} ${n}等你`)
  if (c.run) parts.push(`${c.run} ${n}在跑`)
  if (c.done) parts.push(`${c.done} ${n}完成`)
  if (c.queue - c.planned > 0) parts.push(`${c.queue - c.planned} ${n}排队`)
  if (c.planned) parts.push(`${c.planned} ${n}还没开始`)
  if (c.bad) parts.push(`${c.bad} ${n}失败`)
  return parts.join(' · ')
})

/** 结果卡：已关单（时态）或节点全完成都要给；「全部完成」文案只认 completion.allDone。 */
const showResult = computed(() => {
  if (props.completion.finished) return true
  return props.completion.allDone
})
</script>

<template>
  <div style="display: flex; flex-direction: column; min-height: 0; flex: 1">
    <!-- 汇总条：只在 completion.allDone 时写「全部完成」。已关单只是时态，
         不参与布尔结论 —— 关了单但还有未完成票，必须指出节点标题（AC-1.2），
         不能把时态混进完成度判据。 -->
    <div v-if="completion.allDone" class="sumbar" style="background: var(--ok-bg); border-bottom-color: var(--ok-border)">
      <span style="width: 7px; height: 7px; border-radius: 50%; background: var(--success); flex: none" />
      <b style="color: var(--success)">{{ unit }}全部完成{{ completion.acceptancePending ? ' · 验收待确认' : '' }}</b>
      <span v-if="delivery.acTotal" class="si">{{ delivery.acGreen }} / {{ delivery.acTotal }} 条标准有检查</span>
      <span class="sp"><button class="link" style="font-size: 11.5px" type="button" @click="onOpenPlan">规划记录</button></span>
    </div>
    <div v-else-if="completion.finished" class="sumbar" style="background: var(--warn-bg); border-bottom-color: var(--warn-border)">
      <span style="width: 7px; height: 7px; border-radius: 50%; background: var(--warning); flex: none" />
      <b>已关单，但有 {{ completion.unfinishedTitles.length }} 个节点未完成<template v-if="completion.unfinishedTitles.length">：{{ completion.unfinishedTitles.join(' / ') }}</template></b>
      <span class="sp"><button class="link" style="font-size: 11.5px" type="button" @click="onOpenPlan">规划记录</button></span>
    </div>
    <div v-else class="sumbar">
      <b>{{ sumbarText }}</b>
      <span v-if="counts.wait" class="si wait">· 等你</span>
      <span class="sp"><button class="link" style="font-size: 11.5px" type="button" @click="onOpenPlan">规划记录</button></span>
    </div>

    <!-- 回来时：只列变化，不重放全量状态 -->
    <div v-if="changes.length && !finished" class="backbar">
      <div class="bbh">
        <span style="width: 7px; height: 7px; border-radius: 50%; background: var(--warning)" />
        你离开了 {{ awayMinutes }} 分钟 · {{ changes.filter((c) => c.kind !== 'ok').length }} 件事需要你
        <span class="sp">
          <span style="font-weight: 400">只列变化，不重放状态</span>
        </span>
      </div>
      <ul class="dlist">
        <li v-for="(c, i) in changes" :key="i" :class="{ imp: c.kind !== 'ok' }">
          <span class="dm" :style="c.kind === 'ok' ? 'color: var(--success)' : ''">{{ c.kind === 'ok' ? '✓' : '!' }}</span>
          <span>{{ c.text }}</span>
          <span class="when">{{ c.at }}</span>
        </li>
      </ul>
    </div>

    <div class="twrap">
      <!-- 完成态的结果摘要：可访问的结果 + 改动量 + 逐条验收 -->
      <div v-if="showResult" class="card" style="border-color: var(--ok-border); margin-bottom: 14px">
        <div class="grid2">
          <div>
            <div class="card-h" style="margin-bottom: 4px">结果</div>
            <a v-if="result?.previewUrl" class="link" :href="result.previewUrl" target="_blank" rel="noreferrer" style="font-size: 13px">
              打开预览
            </a>
            <span v-else class="empty-note">还没有可访问的预览</span>
            <div style="font-size: 12px; color: var(--text3); margin-top: 2px">
              {{ result?.previewUrl ? '由最后一个完成的任务提供' : '预览由服务端在任务完成时生成' }}
            </div>
          </div>
          <div>
            <div class="card-h" style="margin-bottom: 4px">改动</div>
            <div style="font-size: 13px; line-height: 1.6">
              {{ result?.files ?? 0 }} 个文件
              <template v-if="result?.additions !== undefined">
                · +{{ result.additions }} / −{{ result.deletions }}
              </template>
            </div>
            <div style="font-size: 12px; color: var(--text3); margin-top: 2px">
              {{ result?.commits ? `${result.commits} 个 commit，在需求分支` : '按任务统计，来自 diff 快照' }}
            </div>
          </div>
        </div>
        <div class="deliv">
          <div class="dv" :class="{ done: delivery.taskDone === delivery.taskTotal && delivery.taskTotal > 0 }">
            <span class="dl">任务</span><b>{{ delivery.taskDone }}/{{ delivery.taskTotal }} 完成</b>
          </div>
          <div class="dv" :class="{ cur: delivery.acGreen < delivery.acTotal }">
            <span class="dl">验收</span>
            <b>{{ delivery.acGreen }} / {{ delivery.acTotal }} 已验</b>
          </div>
          <div class="dv" :class="{ done: completion.merge === 'merged' }">
            <span class="dl">合并</span><b>{{ mergePublishLabel(completion.merge) }}</b>
            <!-- 与交付页 .why / 按钮旁 .why 同取 completion.blockedReason（AC-3.7 承载位） -->
            <small class="why">{{ completion.blockedReason }}</small>
          </div>
          <div class="dv" :class="{ done: completion.publish === 'published' }">
            <span class="dl">发布</span><b>{{ mergePublishLabel(completion.publish) }}</b>
          </div>
        </div>
        <div class="row mt12">
          <button class="btn primary sm" type="button" @click="emit('verify')">验收通过</button>
          <!-- 导航到交付 tab，不是合并动作：不设禁（AC-3.7）。真正的闸门在交付页「一键合入」。 -->
          <button class="btn ghost sm" type="button" @click="emit('mergeHelp')">
            合并到 main
          </button>
          <span style="font-size: 11.5px; color: var(--text3)">验收要你点头 · 合并给命令，不在界面上动 git</span>
        </div>
      </div>

      <div v-for="cp in changePoints" :key="cp.key" class="tgroup">
        <div class="tgh">
          <span>{{ cp.title }}</span>
          <span class="cnt">{{ groupTicketCount(cp) }} 票</span>
          <label
            v-if="catalog?.length && cp.tickets.some((t) => isPlanned(t))"
            class="tbatch"
            @click.stop
          >
            <select class="agentsel" aria-label="本组统一执行 Agent" @change="onBatchPick($event, cp)">
              <option value="">本组统一…</option>
              <option v-for="a in catalog" :key="a.id" :value="a.id">{{ a.name }}</option>
            </select>
          </label>
        </div>
        <div
          v-for="t in cp.tickets"
          :key="t.nodeId"
          class="trow"
          :class="{ wait: t.state === 'wait' }"
          role="button"
          tabindex="0"
          @click="onOpenTicket(t)"
          @keydown.enter="onOpenTicket(t)"
        >
          <span class="ts" :class="'ts-' + t.state">{{ ticketStateLabel(t) }}</span>
          <span class="tn">
            {{ ticketLabel(t) }}
            <RequirementSandboxHint :sandbox-enabled="sandboxEnabled" :task-sandbox-mode="t.sandboxMode" />
            <small>
              <template v-if="t.tickets && t.tickets.length">含 {{ t.tickets.length }} 票（{{ t.tickets.map((x) => x.id).join(' / ') }}）· </template>
              <template v-if="coveredAC(t).length">覆盖 {{ coveredAC(t).slice(0, 3).join(' / ') }} · </template>
              <template v-if="t.files !== undefined">改 {{ t.files }} 个文件 · </template>
              <template v-if="t.durationSec">{{ humanDuration(t.durationSec) }} · </template>
              {{ t.state === 'wait' ? '有决定要你选' : t.state === 'bad' ? '需要处理' : t.state === 'queue' ? '等前置完成' : '' }}
            </small>
            <!-- 一票多次执行仍是一行，用角标表达 -->
            <span v-if="t.runs.length > 1" class="atth">
              <span v-for="(r, i) in t.runs" :key="i" :class="r.state === 'ok' ? 'a2' : r.state === 'bad' ? 'a1' : ''">
                {{ ['①', '②', '③', '④', '⑤'][i] ?? i + 1 }} {{ r.note }}
              </span>
              <span class="an">同一张票 · {{ t.runs.length }} 次执行</span>
            </span>
          </span>
          <span class="tm" @click.stop>
            <!-- 角色：缺则下拉；有则只读动作文案（planned 仍可改执行 Agent） -->
            <select
              v-if="!t.role"
              class="rolesel"
              @change="onRolePick($event, t.nodeId)"
            >
              <option value="">缺角色 · 选一个</option>
              <option v-for="r in ROLE_CHOICES" :key="r.value" :value="r.value">{{ r.label }}</option>
            </select>
            <span v-else class="tm-act">{{ ticketAction(t.state) }}</span>
            <template v-if="isPlanned(t) && catalog?.length">
              <select
                class="agentsel"
                :class="{ bad: !t.agent }"
                :value="t.agent || ''"
                aria-label="执行 Agent"
                data-testid="ticket-agent-select"
                @change="onAgentPick($event, t)"
              >
                <option value="">Agent…</option>
                <option v-for="a in catalog" :key="a.id" :value="a.id">{{ a.name }}</option>
              </select>
              <select
                class="agentsel"
                :value="t.model || ''"
                :disabled="!t.agent"
                aria-label="执行模型"
                data-testid="ticket-model-select"
                @change="onModelPick($event, t)"
              >
                <option value="">默认</option>
                <option v-for="m in modelsFor(t.agent)" :key="m.value" :value="m.value">{{ m.name }}</option>
              </select>
              <span v-if="!t.agent" class="reqmark">必选</span>
            </template>
            <button
              v-else-if="isPlanned(t) && !t.agent && t.id"
              class="link"
              type="button"
              data-testid="ticket-missing-agent"
              title="这张票还没选 agent，跑不起来"
              @click="emit('startTicket', t)"
            >缺 agent</button>
          </span>
        </div>
      </div>

      <!-- 生成任务列表是**方案**的一部分（拆票 / 导入 tasks.md / 补票都在那边）。
           这里只负责「已经生成的票跑到哪了」，所以空态只给一个回方案的出口，
           不放第二个生成按钮 —— 同一件事两个入口，早晚会长出两套判据。 -->
      <p v-if="!changePoints.length" class="empty-note">
        还没有票。票在「方案」页生成：让 Agent 拆分、按 tasks.md 导入，或手工补一票。
        <button class="link" type="button" style="margin-left: 4px" @click="onOpenPlan()">
          去方案页 →
        </button>
      </p>

      <div class="tfoot">列表只回答「到哪了 / 谁等你」。点一票进它自己的会话，那里才有为什么。</div>
    </div>
  </div>
</template>
