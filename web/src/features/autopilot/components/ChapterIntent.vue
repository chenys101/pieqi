<script setup lang="ts">
// Intent 章：agent 先给**推断**，用户的工作从「从零描述」变成「挑错」。
// 那三条（目标 / 这次不做 / 术语）不是前端写死的文案 —— 全部来自
// PlanDraft.assertions：decision = 从需求读出来的，assumption = agent 替用户定的，
// open_question = 还没定。所以这一屏同时也是「谁定的」的账本。
import { computed } from 'vue'
import ApCard from './ApCard.vue'
import type { AssertionVM } from '../vm'

const props = defineProps<{ assertions: AssertionVM[] }>()

const rows = computed(() => props.assertions)
const openCount = computed(() => rows.value.filter((a) => a.state === 'open').length)

function source(a: AssertionVM): string {
  if (a.state === 'open') return '待你定'
  if (a.state === 'defaulted') return '我替你定的'
  return a.evidence ? '有依据' : '来自需求正文'
}
</script>

<template>
  <ApCard tone="hot" title="我的理解" :header-right="`${rows.length} 项 · ${openCount ? openCount + ' 个待定' : '未过门'}`">
    <div v-if="rows.length === 0" class="gb">
      <p class="empty-note" style="margin: 0">
        这一章还没有结构化理解。agent 读需求后会把「目标 / 这次不做 / 术语」写成断言，
        在此之前不编内容。
      </p>
    </div>
    <table v-else class="ac tight" style="font-size: 12.5px">
      <tbody>
        <tr v-for="(a, i) in rows" :key="a.id">
          <td class="n">{{ i + 1 }}</td>
          <td class="s">
            <b v-if="a.state === 'defaulted'" style="color: var(--warning)">这次不做</b>
            <b v-else-if="a.state === 'open'">待定</b>
            <b v-else>目标</b>
            {{ '　' }}{{ a.text }}
          </td>
          <td style="width: 32%">
            <span :class="a.state === 'defaulted' || a.state === 'open' ? 'miss' : 'pill'">{{ source(a) }}</span>
          </td>
        </tr>
      </tbody>
    </table>
    <template #foot>
      <span v-if="openCount">还有 {{ openCount }} 条等你定，逐条在下面问</span>
      <span v-else>理解已经对齐；要调边界就说一句，只改这一条</span>
    </template>
  </ApCard>
</template>
