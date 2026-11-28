<script setup lang="ts">
// 「这条需求的规划不是这条会话产出的」——把真实记录摊开，而不是编一段对话。
//
// 背景（ADR-0023 的缺口）：后端还没有**规划会话载体**，所以新链路的 draft 只能由
// agent 别处写。老需求走的是另一条路：旧页的 Agent 拆分（`[split]` 会话）+ Agent
// 起草 AC（`[ac]` 会话）。这些会话是真的、产出是真的，只是不在这条会话里。
//
// 于是这里做两件事，且只做这两件：
//   1. 把需求事件流按发生顺序列出来（每条能点进它对应的会话看原文）；
//   2. 把已经拿到的 AC 与票提案数出来。
// 不写「Agent 说……」这种没有出处的句子 —— 认不出的记录就露着原文。
import ApCard from './components/ApCard.vue'
import type { AcCounts, AcRowVM, PlanTraceItem } from './vm'

defineProps<{
  trace: PlanTraceItem[]
  acRows: AcRowVM[]
  acCounts: AcCounts
  /** 拆分会话给出的票提案标题（未确认，不进 Task） */
  proposalTitles: string[]
  /** 其中有多少条 AC 是 Agent 起草的（source=agent） */
  agentAcCount: number
}>()

const emit = defineEmits<{
  openSession: [taskId: string]
  /** 看标准原文（需求文档 tab；本页不跳走） */
  openDoc: []
  /** 打开泳道编辑器确认这批提案 */
  confirm: []
}>()

const SHOW_TICKETS = 4
</script>

<template>
  <ApCard
    title="规划记录"
    :header-right="`${trace.length} 步`"
    subline="按发生顺序排列；橙色是当时被拦下/失败的那几步，右侧可进原文。"
  >
    <div v-if="!trace.length" class="empty-note" style="padding: 8px 11px; margin: 0">
      还没有任何规划记录。
    </div>
    <ol v-else class="tr">
      <li v-for="t in trace" :key="t.seq" class="tr-row" :class="t.tone">
        <span class="tr-at">{{ new Date(t.at).toLocaleString('zh-CN', { hour12: false }).slice(5, 16) }}</span>
        <span class="tr-tx">{{ t.text }}</span>
        <button
          v-if="t.sessionId"
          class="link tr-go"
          type="button"
          :data-session="t.sessionId"
          @click="emit('openSession', t.sessionId)"
        >
          看会话 →
        </button>
      </li>
    </ol>
  </ApCard>

  <ApCard
    title="这次拿到了什么"
    :header-right="`${acCounts.all} 条标准 · ${proposalTitles.length} 张票`"
    :subline="proposalTitles.length ? '票是拆分会话给的提案，还没确认 —— 确认后才会变成能跑的票。' : undefined"
  >
    <div class="got">
      <div class="got-k">验收标准</div>
      <div class="got-v">
        {{ acCounts.all }} 条 · {{ acCounts.ok }} 已定
        <span v-if="agentAcCount" class="got-tag">其中 {{ agentAcCount }} 条 Agent 起草</span>
        <span v-else-if="!acCounts.all" class="got-warn">还是 0 条，拆票会被拦住</span>
      </div>
    </div>
    <div class="got">
      <div class="got-k">票</div>
      <div class="got-v">
        <template v-if="proposalTitles.length">
          {{ proposalTitles.length }} 张提案：{{ proposalTitles.slice(0, SHOW_TICKETS).join(' / ')
          }}<template v-if="proposalTitles.length > SHOW_TICKETS"> 等 {{ proposalTitles.length }} 张</template>
        </template>
        <span v-else class="got-warn">还没有提案</span>
      </div>
    </div>
    <template #foot>
      <!-- 提案在最上面这一段就要给出口：记录有 15 行，动作藏在最下面等于没有 -->
      <button v-if="proposalTitles.length" class="link" type="button" data-testid="inherited-confirm" @click="emit('confirm')">
        逐张看并确认这批票 →
      </button>
      <button class="link" type="button" style="margin-left: 12px" @click="emit('openDoc')">看每条标准 →</button>
    </template>
  </ApCard>
</template>

<style scoped>
.tr {
  margin: 0;
  padding: 2px 0;
  list-style: none;
}
.tr-row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 5px 11px;
  font-size: 12px;
  line-height: 1.5;
  border-bottom: 1px solid var(--border-subtle, #edeff3);
}
.tr-row:last-child {
  border-bottom: 0;
}
.tr-at {
  flex: none;
  width: 78px;
  font-size: 11px;
  color: var(--text3, #6b7280);
  font-variant-numeric: tabular-nums;
}
.tr-tx {
  flex: 1;
  min-width: 0;
  color: var(--text2, #4b5563);
}
.tr-row.bad .tr-tx {
  color: var(--warning, #b45309);
}
.tr-go {
  flex: none;
  font-size: 11px;
}
.got {
  display: flex;
  gap: 8px;
  padding: 6px 11px;
  font-size: 12px;
  line-height: 1.5;
  border-bottom: 1px solid var(--border-subtle, #edeff3);
}
.got:last-of-type {
  border-bottom: 0;
}
.got-k {
  flex: none;
  width: 58px;
  color: var(--text3, #6b7280);
  font-size: 11px;
  padding-top: 1px;
}
.got-v {
  flex: 1;
  min-width: 0;
  color: var(--text2, #4b5563);
}
.got-tag {
  margin-left: 6px;
  padding: 0 4px;
  font-size: 10px;
  border-radius: 3px;
  background: var(--accent-soft, rgba(59, 130, 246, 0.12));
  color: var(--accent, #2563eb);
}
.got-warn {
  color: var(--warning, #b45309);
}
</style>
