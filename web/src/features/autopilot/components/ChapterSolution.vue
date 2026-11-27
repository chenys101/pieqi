<script setup lang="ts">
// Solution 章。**不强制多方案**（定案 D6）：真有取舍才给 2–3 条，只有一条合理路
// 就写「没选 X，因为 Y」，纯机械改动直接写「无路线分歧」。
//
// 所以这里不自造「路径 A / 路径 B」—— 数据里有什么就画什么：
//   system_fact → 系统影响面（这一章原本叫 System，已并入）
//   decision    → 已定的取舍
// 一条都没有时，如实说「这一章没有需要你选的分叉」。
import { computed } from 'vue'
import ApCard from './ApCard.vue'
import type { AssertionVM } from '../vm'

const props = defineProps<{ assertions: AssertionVM[] }>()

const facts = computed(() => props.assertions.filter((a) => a.kind === 'system_fact'))
const decisions = computed(() => props.assertions.filter((a) => a.state === 'decided' && a.kind !== 'system_fact'))
</script>

<template>
  <ApCard
    tone="hot"
    title="方案与取舍"
    :header-right="decisions.length ? `${decisions.length} 条已定取舍` : '无路线分歧'"
  >
    <div class="gb">
      <div v-if="facts.length" class="mini-card" style="margin-bottom: 8px">
        <div class="mh">系统影响面</div>
        <ul class="bul" style="font-size: 12.5px; margin: 0">
          <li v-for="f in facts" :key="f.id">{{ f.text }}</li>
        </ul>
      </div>
      <div v-if="decisions.length" class="mini-card">
        <div class="mh">已定取舍</div>
        <ul class="bul" style="font-size: 12.5px; margin: 0">
          <li v-for="d in decisions" :key="d.id">{{ d.text }}</li>
        </ul>
      </div>
      <p v-if="!facts.length && !decisions.length" class="empty-note" style="margin: 0">
        这一章没有需要你拍板的路线：agent 判断只有一条合理走法，或属于机械改动。
        结论会写进 design.md，Engineering 章直接拆票。
      </p>
    </div>
    <template #foot>
      <span>路线对比写在 design.md；会话里只留真要你选的那一次</span>
    </template>
  </ApCard>
</template>
