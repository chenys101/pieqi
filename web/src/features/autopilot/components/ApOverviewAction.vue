<script setup lang="ts">
/**
 * 概览页的「行动区」：整页唯一回答「现在点哪个」的地方。
 *
 * 它长在阶段轨正下方，而不是页面顶部飘一条横幅 —— 因为「下一步」只有落在
 * 「哪一段」下面才有意义；跨 tab 常驻的横幅会让同一个动作在两个高度各说一遍。
 *
 * 渲染规则（改之前先读 docs/ui-design/START-ACTION-DESIGN.md §3.4 / §3.8）：
 *
 *   ready      等你确认 → 主按钮「确认并开始」
 *   blocked    有默认要你点头 → 主按钮「接受默认并继续」+ 原因原样列在下方
 *   started    刚点完那一下的回执 → 绿块 + 四步，3 秒后自己收起
 *   startfail  开工卡在某一步 → 红块 + 失败原因 + 四步
 *   其余（写作中 / 施工中）**不渲染**：进度已由阶段轨报过，这里再说一遍就退回横幅了。
 */
import { computed } from 'vue'

export type ActionState = 'ready' | 'blocked' | 'started' | 'startfail'

interface Step {
  key: string
  label: string
  ok: boolean
  skipped?: boolean
  detail?: string
}

const props = defineProps<{
  state: ActionState
  nodes?: number
  tickets?: number
  /** 后端门禁原文（`PublishBlockers`）。列在按钮正下方，不改写 */
  blockers?: string[]
  failStep?: string
  steps?: Step[]
  busy?: boolean
  /** 设置页首选 Agent；ready 时提醒去任务 tab 改单票 */
  preferredAgent?: string
  /** 已经在任务页：此时「去任务改单票」是自指，换成位置说明 */
  onTicketsPage?: boolean
  /** planned 票里还缺执行 Agent 的数量；>0 时主按钮禁用 */
  missingAgentCount?: number
}>()

const emit = defineEmits<{
  start: []
  retry: []
  openDoc: []
  openSettings: []
  dismiss: []
  openTickets: []
  assign: []
}>()

const tone = computed(() => {
  if (props.state === 'startfail') return 'bad'
  if (props.state === 'started') return 'ok'
  return 'you'
})

const missingAgents = computed(() => Math.max(0, props.missingAgentCount ?? 0))

const line1 = computed(() => {
  switch (props.state) {
    case 'ready':
      // 没逐个指定不算拦路：`POST /plan/start` 里 materialize 之后会
      // `fillPlannedAgent` 按启用列表首位补齐。只有**一个默认都没有**时才真的开不了。
      if (startBlocked.value) return '没有可用的执行 Agent'
      return `可开工 · ${props.nodes ?? 0} 个节点 / ${props.tickets ?? 0} 张票`
    case 'blocked':
      return `有 ${(props.blockers || []).length || 1} 项默认要你确认`
    case 'started':
      return `开工完成 · ${props.tickets ?? 0} 张票已启动`
    default:
      return `开工失败 · 卡在「${props.failStep || '开始施工'}」`
  }
})

/**
 * 只有「一个默认 Agent 都没有」才算拦路。
 *
 * 上一版按 missingAgents > 0 直接禁用，等于让用户逐票点 6 次下拉去做后端
 * 本来就会做的事（fillPlannedAgent）；而且禁用理由「还差 N 张票」和「按默认跑」
 * 互相矛盾。
 */
const startBlocked = computed(
  () => props.state === 'ready' && missingAgents.value > 0 && !props.preferredAgent,
)

const line2 = computed(() => {
  if (props.state === 'startfail') return '重试只重跑这一步，前几步不重复执行'
  if (props.state === 'ready' && startBlocked.value) return '先去设置页启用一个 Agent'
  if (props.state === 'ready' && missingAgents.value > 0 && props.preferredAgent) {
    return props.onTicketsPage
      ? `${missingAgents.value} 张票没指定 · 按默认 ${props.preferredAgent} 跑，可在下面每行改`
      : `${missingAgents.value} 张票没指定 · 按默认 ${props.preferredAgent} 跑`
  }
  if (props.state === 'ready' && props.preferredAgent) {
    return props.onTicketsPage
      ? `执行 Agent 默认首选 ${props.preferredAgent} · 可在下面每行右侧改`
      : `执行 Agent 默认首选 ${props.preferredAgent} · 去任务改单票`
  }
  return ''
})

const line2IsTicketsLink = computed(
  () => props.state === 'ready' && !props.onTicketsPage && !!props.preferredAgent,
)

/** 后端码（`assumption needs accepted_risk` 这类）在文案里出现时弱化处理 */
function splitBlocker(text: string): { human: string; code: string } {
  const m = text.match(/^([^:：]*[:：])\s*(.*)$/)
  // 形如 `assumption needs accepted_risk: 说明` —— 把码留在末尾小字里，人先读到要确认什么
  if (m && /^[a-z_. ]+[:：]$/i.test(m[1])) return { human: m[2], code: m[1].replace(/[:：]$/, '') }
  return { human: text, code: '' }
}
</script>

<template>
  <div class="oact" :class="tone" role="status" data-role="overview-action" :data-state="state">
    <span class="ic" aria-hidden="true">{{ state === 'started' ? '✓' : state === 'ready' ? '·' : '!' }}</span>

    <div class="tx">
      <div class="l1">{{ line1 }}</div>
      <div v-if="line2" class="l2">
        <template v-if="line2IsTicketsLink">
          <template v-if="missingAgents > 0">{{ missingAgents }} 张票没指定 · 按默认 <b class="pref">{{ preferredAgent }}</b> 跑 · </template>
          <template v-else>执行 Agent 默认首选 <b class="pref">{{ preferredAgent }}</b> · </template>
          <button
            class="tlink"
            type="button"
            data-testid="overview-to-tickets"
            @click="emit('openTickets')"
          >
            去任务改单票
          </button>
        </template>
        <template v-else>{{ line2 }}</template>
      </div>
    </div>

    <div class="ac">
      <template v-if="state === 'ready'">
        <button
          class="btn primary"
          type="button"
          data-testid="overview-start"
          :disabled="busy || startBlocked"
          @click="emit('start')"
        >
          <!-- 禁用的按钮不能还叫「确认并开始」：不做事的东西不叫「可以开始」
               （START-ACTION-DESIGN §原则 3）。只有「一个默认 Agent 都没有」才会走到这里。 -->
          {{ busy ? '正在开工…' : startBlocked ? '先去启用 Agent' : '确认并开始' }}
        </button>
        <button class="btn text" type="button" @click="emit('openDoc')">看 tasks.md</button>
      </template>

      <template v-else-if="state === 'blocked'">
        <button class="btn primary" type="button" data-testid="overview-accept" :disabled="busy" @click="emit('start')">
          {{ busy ? '正在开工…' : '接受默认并继续' }}
        </button>
        <button class="btn text" type="button" @click="emit('openDoc')">看 tasks.md</button>
      </template>

      <template v-else-if="state === 'started'">
        <button class="btn text" type="button" @click="emit('dismiss')">收起</button>
      </template>

      <template v-else>
        <button class="btn ghost" type="button" @click="emit('openSettings')">设置 → Agent</button>
        <button class="btn primary" type="button" :disabled="busy" @click="emit('retry')">重试这一步</button>
      </template>
    </div>

    <div v-if="state === 'blocked' && (blockers || []).length" class="blockers">
      <ul>
        <li v-for="b in blockers" :key="b">
          {{ splitBlocker(b).human }}<span v-if="splitBlocker(b).code" class="bcode">{{ splitBlocker(b).code }}</span>
        </li>
      </ul>
    </div>

    <div v-if="(state === 'started' || state === 'startfail') && (steps || []).length" class="steps">
      <div v-for="s in steps" :key="s.key" class="st" :class="s.ok ? 'ok' : s.skipped ? 'skip' : 'bad'">
        <span class="i">{{ s.ok ? '✓' : s.skipped ? '–' : '!' }}</span>
        <span>{{ s.label }}<template v-if="s.detail"> · {{ s.detail }}</template></span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.oact {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px 12px;
  padding: 11px 16px 11px 13px;
  border-bottom: 1px solid var(--border-subtle);
  border-left: 3px solid var(--warning);
  background: var(--warn-bg);
  flex: none;
}
.oact.ok {
  border-left-color: var(--success);
  background: var(--ok-bg);
}
.oact.bad {
  border-left-color: var(--error);
  background: var(--error-bg);
}
.ic {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: var(--warning);
  color: #fff;
  font-size: 12px;
  font-weight: 600;
  line-height: 1;
  margin-top: 1px;
}
.oact.ok .ic {
  background: var(--success);
}
.oact.bad .ic {
  background: var(--error);
}
.tx {
  min-width: 0;
  flex: 1 1 14rem;
}
.l1 {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
  line-height: 1.5;
}
.oact.you .l1 {
  color: var(--warning);
}
.oact.ok .l1 {
  color: var(--success);
}
.oact.bad .l1 {
  color: var(--error);
}
.l2 {
  margin-top: 1px;
  font-size: 11.5px;
  color: var(--text2);
  line-height: 1.6;
}
.l2 .pref {
  color: var(--accent);
  font-weight: 600;
}
.tlink {
  color: var(--accent);
  text-decoration: underline;
  text-underline-offset: 2px;
  padding: 0;
  font: inherit;
}
.tlink:hover {
  color: var(--accent-solid-hover, var(--accent));
}
.ac {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  flex: 0 0 auto;
}
/* 行动区本身是染色的：ghost 按钮在里面铺白底会与主按钮同重，退回「两个主按钮」 */
.oact .btn.ghost {
  background: transparent;
}

.blockers,
.steps {
  flex: 1 1 100%;
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.blockers ul {
  margin: 2px 0 0;
  padding: 8px 10px 8px 26px;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  background: var(--surface);
  list-style: disc;
}
.blockers li {
  font-size: 12px;
  color: var(--text2);
  line-height: 1.7;
}
.bcode {
  margin-left: 6px;
  font-family: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);
  font-size: 10.5px;
  color: var(--text3);
  opacity: 0.8;
}
.st {
  display: flex;
  gap: 8px;
  align-items: flex-start;
  font-size: 12px;
  color: var(--text2);
}
.st .i {
  width: 16px;
  height: 16px;
  flex: none;
  border-radius: 50%;
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  font-size: 10px;
  margin-top: 2px;
}
.st.ok .i {
  background: var(--success);
  border-color: var(--success);
  color: #fff;
}
.st.bad .i {
  background: var(--error);
  border-color: var(--error);
  color: #fff;
}
.st.skip {
  color: var(--text3);
}

@media (max-width: 720px) {
  .oact .ac {
    width: 100%;
  }
  .ac {
    grid-column: 2 / -1;
    justify-content: flex-start;
  }
  .ac .btn {
    flex: 1 1 auto;
    min-height: 38px;
  }
  /* 次级是「看文档 / 收起」这类文字链，不该跟主按钮平分宽度 */
  .ac .btn.text,
  .ac .btn.ghost {
    flex: 1 1 100%;
    min-height: 0;
    padding: 8px 2px;
    text-align: right;
  }
}
</style>
