<script setup lang="ts">
// 阶段条：五格三态（done / cur / todo）。
// 窄屏折成一行摘要（「Intent · 第 1/5 章 · 第 1 轮」），点一下展开 ——
// 原型里是纯 CSS 伪元素，展开不了；产品里要能点，所以多一个 expanded 态。
//
// unknownNote（AC-1.5，done + plan_draft.stage 空）：
//   · 前 4 段 state 由父组件在呈现层归一为 todo，这里叠 unknown class（数组形式保留 s.state）；
//   · 各带小字「阶段未知」，容器前置一条「无规划记录 / 阶段未知」；
//   · 第 5 段（index===4）完全照旧（todo / 发布 / 自检），不参与灰化；
//   · data-unknown 仅 unknownNote 非空时输出，非 done+stage 空场景逐帧行为与现状一致。
import { computed, ref } from 'vue'
import type { StageItem } from '../vm'

const props = withDefaults(
  defineProps<{
    items: StageItem[]
    rounds?: number
    curNote?: string
    /** done + 规划记录缺失时的「阶段未知」说明；不传 = 现状（可选 prop） */
    unknownNote?: string
  }>(),
  { unknownNote: '' },
)

const expanded = ref(false)

const brief = computed(() => {
  const cur = props.items.find((s) => s.state === 'cur') ?? props.items[0]
  if (!cur) return ''
  const pos = props.items.findIndex((s) => s.key === cur.key) + 1
  // 阶段未知时别把「Intent」当当前章报出去（AC-1.5 不允许 Intent=cur 的暗示）
  const parts = [props.unknownNote ? '阶段未知' : cur.label, `第 ${pos}/${props.items.length} 段`]
  if (props.rounds) parts.push(`第 ${props.rounds} 轮`)
  else if (props.curNote) parts.push(props.curNote)
  return parts.join(' · ')
})

function toggle() {
  // 只在窄屏有意义；宽屏点它不该有任何反应（否则会误以为坏了）
  if (window.matchMedia('(max-width: 820px)').matches) expanded.value = !expanded.value
}
</script>

<template>
  <div class="stages" :class="{ expanded }" :data-brief="brief" :data-unknown="unknownNote || null" @click="toggle">
    <span v-if="unknownNote" class="stg-unknown">无规划记录 / 阶段未知</span>
    <template v-for="(s, i) in items" :key="s.key">
      <span v-if="i > 0" class="arw">→</span>
      <span class="st" :class="[s.state, unknownNote ? 'unknown' : '']">
        <i>{{ s.state === 'done' ? '✓' : '' }}</i>{{ s.label }}<small v-if="unknownNote && i < 4">阶段未知</small><small v-else-if="s.note">{{ s.note }}</small>
      </span>
    </template>
  </div>
</template>
