<script setup lang="ts">
/**
 * 需求概览页的四段态势轨。
 *
 * 它回答一个问题：「这条需求走到哪一段了，哪一段在等我」。
 * 四段＝需求生命周期的四段，各带自己的计量单位（份 / 张 / 张 / 条）——
 * 所以**不做百分比进度条**：一条百分比会把「4 份文档」和「6 张票」压成一个假比值。
 *
 * 三条硬规矩（改之前先读 docs/ui-design/START-ACTION-DESIGN.md §3.5）：
 * 1. 只报态势，**不带动作词、不带按钮**。动作入口只有一个，在轨下方的行动区。
 * 2. `att`（等你在操作）段不铺底色，只给 3px 左竖条 —— 铺满会和行动区的琥珀撞成两块重色。
 * 3. 段态词按段给：定方案「已定稿」/出票「已出票」/施工「已完工」/验收合并「已合并」。
 *    一律写「已定稿」会让「出票」看起来像稿还在写。
 */
import { computed } from 'vue'

/** 六态与页面 bannerState 同源，`blocked` = 文档齐但有后端门禁 */
export type RailState = 'writing' | 'ready' | 'blocked' | 'running' | 'failed'

const props = defineProps<{
  state: RailState
  /** 已落盘的文档份数（写作中会是 3） */
  docsDone: number
  docsTotal: number
  nodes: number
  tickets: number
  running: number
  queued: number
  failed: number
  acTotal: number
  acDone: number
  /** 后端门禁条数（>0 时出票段报「N 项门禁」） */
  blockedCount?: number
}>()

const emit = defineEmits<{
  go: [page: 'doc' | 'tickets' | 'delivery' | 'session']
}>()

type SegKey = 'docs' | 'tickets' | 'build' | 'delivery'
type SegTone = 'done' | 'att' | 'cur' | 'todo' | 'bad'

interface Seg {
  key: SegKey
  name: string
  tone: SegTone
  sub: string
  /** done 时的专属态词 */
  doneLabel: string
  to: 'doc' | 'tickets' | 'delivery' | 'session'
}

const TONE_LABEL: Record<SegTone, string> = {
  done: '',
  att: '等你在操作',
  cur: '进行中',
  todo: '未开始',
  bad: '有失败',
}

const segs = computed<Seg[]>(() => {
  const s = props.state
  const blocked = props.blockedCount ?? 0
  const docsTone: SegTone = props.docsDone >= props.docsTotal ? 'done' : 'cur'
  const ticketsTone: SegTone =
    props.nodes > 0 ? 'done' : s === 'blocked' ? 'att' : s === 'ready' ? 'att' : 'todo'
  const buildTone: SegTone = s === 'failed' ? 'bad' : s === 'running' ? 'cur' : 'todo'
  const deliveryDone = props.acTotal > 0 && props.acDone >= props.acTotal
  const deliveryTone: SegTone = s === 'running' && props.acDone > 0 ? 'cur' : deliveryDone ? 'done' : 'todo'

  const ticketSub = props.nodes > 0
    ? `${props.nodes} 节点 · ${props.tickets} 票`
    : blocked > 0
      ? `${blocked} 项门禁`
      : props.tickets > 0
        ? `${props.tickets} 票待确认`
        : ''
  const buildSub = s === 'failed'
    ? '0 张已起'
    : s === 'running'
      ? `${props.running} 在跑 · ${props.queued} 排队`
      : ''

  return [
    {
      key: 'docs',
      name: '定方案',
      tone: docsTone,
      sub: `文档 ${props.docsDone}/${props.docsTotal}`,
      doneLabel: '已定稿',
      to: 'doc',
    },
    {
      key: 'tickets',
      name: '出票',
      tone: ticketsTone,
      sub: ticketSub,
      doneLabel: '已出票',
      // 出票段的明细卡就在概览页：把人送去别的 tab 会让主按钮消失
      to: 'session',
    },
    {
      key: 'build',
      name: '施工',
      tone: buildTone,
      sub: buildSub,
      doneLabel: '已完工',
      to: 'tickets',
    },
    {
      key: 'delivery',
      name: '验收合并',
      tone: deliveryTone,
      sub: props.acTotal > 0 ? `${props.acDone}/${props.acTotal} 已验` : '',
      doneLabel: '已合并',
      to: 'delivery',
    },
  ]
})

function labelOf(seg: Seg) {
  return seg.tone === 'done' ? seg.doneLabel : TONE_LABEL[seg.tone]
}

function onSeg(seg: Seg) {
  // 目标就是当前页时不做假跳转：点它只当一次「我在这儿」的确认
  emit('go', seg.to)
}
</script>

<template>
  <div class="rail" role="list" data-role="stage-rail">
    <button
      v-for="seg in segs"
      :key="seg.key"
      class="rtile"
      :class="[seg.tone, { ping: seg.to === 'session' }]"
      type="button"
      role="listitem"
      :data-seg="seg.key"
      :aria-label="`${labelOf(seg)}：${seg.name}${seg.sub ? '，' + seg.sub : ''}`"
      @click="onSeg(seg)"
    >
      <span class="rl"><span class="rdot" aria-hidden="true" />{{ labelOf(seg) }}</span>
      <span class="rn">{{ seg.name }}</span>
      <span v-if="seg.sub" class="rs">{{ seg.sub }}</span>
    </button>
  </div>
</template>

<style scoped>
.rail {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border-subtle);
  flex: none;
}
.rtile {
  display: flex;
  flex-direction: column;
  gap: 1px;
  align-items: flex-start;
  min-height: 62px;
  padding: 9px 11px;
  border: 1px solid var(--border-subtle);
  border-radius: 9px;
  background: var(--surface);
  text-align: left;
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    background 0.15s ease;
}
.rtile:hover {
  border-color: var(--border);
}
.rtile:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.rl {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  color: var(--text3);
  white-space: nowrap;
}
.rdot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--border-strong);
  flex: none;
}
.rn {
  font-size: 13px;
  font-weight: 600;
  color: var(--text2);
  line-height: 1.4;
}
.rs {
  font-size: 11.5px;
  color: var(--text3);
  line-height: 1.4;
}

/* done：这是个已完成的事实，安静即可 */
.rtile.done {
  background: var(--surface-subtle);
}
.rtile.done .rdot {
  background: var(--success);
}
.rtile.done .rl {
  color: var(--success);
}
.rtile.done .rn {
  color: var(--text);
}

/* att：等你在操作 —— 只给左竖条，不铺底色（铺满会与行动区的琥珀撞重） */
.rtile.att {
  border-color: var(--warn-border);
  border-left: 3px solid var(--warning);
  padding-left: 9px;
}
.rtile.att .rdot {
  background: var(--warning);
}
.rtile.att .rl {
  color: var(--warning);
}
.rtile.att .rn {
  color: var(--text);
}

/* cur：系统正在跑 */
.rtile.cur {
  border-color: var(--accent);
}
.rtile.cur .rdot {
  background: var(--accent);
}
.rtile.cur .rl {
  color: var(--accent);
}
.rtile.cur .rn {
  color: var(--text);
}

/* todo：还没到，虚线边框让它彻底退到背景里 */
.rtile.todo {
  border-style: dashed;
  background: transparent;
}
.rtile.todo .rn {
  color: var(--text3);
}

/* bad */
.rtile.bad {
  border-color: var(--error-border);
  background: var(--error-bg);
}
.rtile.bad .rdot {
  background: var(--error);
}
.rtile.bad .rl {
  color: var(--error);
}
.rtile.bad .rn {
  color: var(--text);
}

/* 目标就是当前页时点一下的描边回声：承认「你已经在这儿」，不做假跳转 */
.rtile.ping {
  animation: rail-ping 0.7s ease;
}
@keyframes rail-ping {
  0%,
  100% {
    box-shadow: 0 0 0 0 transparent;
  }
  40% {
    box-shadow: 0 0 0 3px var(--accent-weak);
  }
}
@media (prefers-reduced-motion: reduce) {
  .rtile.ping {
    animation: none;
  }
}

@media (max-width: 720px) {
  /* 四段等宽并排会把「验收合并」压成逐字换行，折成 2×2 */
  .rail {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 6px;
    padding: 9px 12px;
  }
  .rtile {
    min-height: 66px;
  }
}
</style>
