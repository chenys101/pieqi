<script setup lang="ts">
// 阶段条：五格三态（done / cur / todo）。
// 窄屏折成一行摘要（「Intent · 第 1/5 章 · 第 1 轮」），点一下展开 ——
// 原型里是纯 CSS 伪元素，展开不了；产品里要能点，所以多一个 expanded 态。
import { computed, ref } from 'vue'
import type { StageItem } from '../vm'

const props = defineProps<{ items: StageItem[]; rounds?: number; curNote?: string }>()

const expanded = ref(false)

const brief = computed(() => {
  const cur = props.items.find((s) => s.state === 'cur') ?? props.items[0]
  if (!cur) return ''
  const pos = props.items.findIndex((s) => s.key === cur.key) + 1
  const parts = [cur.label, `第 ${pos}/${props.items.length} 段`]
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
  <div class="stages" :class="{ expanded }" :data-brief="brief" @click="toggle">
    <template v-for="(s, i) in items" :key="s.key">
      <span v-if="i > 0" class="arw">→</span>
      <span class="st" :class="s.state">
        <i>{{ s.state === 'done' ? '✓' : '' }}</i>{{ s.label }}<small v-if="s.note">{{ s.note }}</small>
      </span>
    </template>
  </div>
</template>
