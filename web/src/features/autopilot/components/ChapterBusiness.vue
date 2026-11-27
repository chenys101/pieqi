<script setup lang="ts">
// Business 章：会话里**只放待定的决策**，几十条 AC 落在 requirement.md。
// 这是 v5 最重要的一条分界：卡里塞全部 AC，用户就从「做决策」变成「读文档」。
import { computed } from 'vue'
import ApCard from './ApCard.vue'
import type { AcCounts, AcRowVM, AcState } from '../vm'

const props = defineProps<{
  rows: AcRowVM[]
  counts: AcCounts
  /** 分组标题行，例如「会话与 Bot 选择 12 · 管理 9」 */
  groupSummary: string
  openDoc: () => void
}>()

const pend = computed(() => props.rows.filter((r) => r.state === 'pending'))
const def = computed(() => props.rows.filter((r) => r.state === 'defaulted'))
const shown = computed(() => [...pend.value, ...def.value].slice(0, 3))
const rest = computed(() => Math.max(0, pend.value.length + def.value.length - shown.value.length))

// 卡里只放**待定的**：pending（缺验法、要人定标准）与 defaulted（agent 按默认填的）。
// 文案「待你定」而不是「正在问」—— 一轮只问一条，其余几条是同批未确认，
// 全都写「正在问」会让人以为 agent 同时在问四五件事。
const LABEL: Record<AcState, string> = { ok: '已定', pending: '待你定', defaulted: '按默认', bad: '未过' }
</script>

<template>
  <ApCard
    tone="hot"
    title="验收标准"
    :header-right="`${counts.all} 条 · ${counts.ok} 已定 · ${counts.defaulted} 按默认 · ${counts.pending} 待你定`"
    :subline="groupSummary"
  >
    <div v-if="rows.length === 0" class="gb">
      <p class="empty-note" style="margin: 0">需求还没有验收标准。这一章的产物是 requirement.md，不是这张卡。</p>
    </div>
    <template v-else>
      <div v-for="r in shown" :key="r.id" class="acmin">
        <span class="no">{{ r.id }}</span>
        <span class="tx">{{ r.text }}</span>
        <span class="stt" :class="r.state === 'pending' ? 'pend' : r.state === 'defaulted' ? 'def' : r.state === 'bad' ? 'bad' : 'ok'">
          {{ LABEL[r.state] }}
        </span>
      </div>
      <div v-if="rest > 0" class="acmore">还有 {{ rest }} 条未确认 · 都不影响拆票，展开能逐条改</div>
      <div v-else-if="counts.ok > 0" class="acmore">{{ counts.ok }} 条已定不在卡里，去文档看原文</div>
    </template>
    <template #foot>
      <button class="link" type="button" @click="openDoc">打开 requirement.md →</button>
      <span style="margin-left: auto">{{ counts.all }} 条原文、验法、来源决策都在那</span>
    </template>
  </ApCard>
</template>

<style scoped>
.acmin {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 6px 11px;
  font-size: 12px;
  line-height: 1.5;
  border-bottom: 1px solid var(--border-subtle);
}
.acmin:last-child {
  border-bottom: 0;
}
.acmin .no {
  flex: none;
  width: 46px;
  font-size: 11px;
  color: var(--text3);
  font-variant-numeric: tabular-nums;
  padding-top: 1px;
}
.acmin .tx {
  flex: 1;
  min-width: 0;
  color: var(--text2);
}
.acmore {
  padding: 6px 11px;
  font-size: 11px;
  color: var(--text3);
  line-height: 1.5;
}
</style>
