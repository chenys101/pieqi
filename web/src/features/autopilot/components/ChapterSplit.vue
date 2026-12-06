<script setup lang="ts">
// Split 章 ＝ 规划期与执行期的**分界**（SSDD 的最后一步：先拆票、再聚合成执行节点）。
// 在这之前改东西只动文档；一点头就会开 worktree、改代码，所以是流里的一次性确认。
//
// 票链按改动点分组，4 项自检写进卡里。
//
// ⚠️ 这张卡**不带主按钮**：开工的唯一入口是概览页阶段轨下方的行动区。
// 从前这里还有一颗 primary「确认改动点，开始执行」，与顶部横幅的「确认并开始」调同一个
// `POST /plan/start` —— 同屏两个紫按钮，用户得读文字才知道区别。删掉的是按钮，不是能力：
// 门禁态下「接受默认」仍在（它不是开工本身），「回去改 Design」是唯一的反悔出口。
import { computed } from 'vue'
import ApCard from './ApCard.vue'
import type { ChangePointVM, SelfCheck } from '../vm'
import { isDocDrop, roleLabel } from '../vm'

const props = defineProps<{
  changePoints: ChangePointVM[]
  checks: SelfCheck[]
  /** 自检红项（前端能算的三项） */
  blockers: SelfCheck[]
  /** 后端门的阻断项（PublishBlockers）—— 前端算不出，但同样拦住确认 */
  publishBlocked?: string[]
  starting: boolean
}>()

const emit = defineEmits<{ start: []; back: []; acceptDefaults: [] }>()

/**
 * 阻断项 = 前端自检 + 后端门禁。
 *
 * 只显示自检会漏掉一类最常见的拦路：`assumption needs accepted_risk` ——
 * agent 替用户填的默认还没人确认，门是不开的。用户看到「4 项自检全绿却点不动」
 * 就会以为是 bug，所以这里把后端给的原因原样列出来。
 */
const allBlockers = computed(() => [
  ...props.blockers,
  ...(props.publishBlocked ?? []).map((text, i) => ({ key: 'pub-' + i, label: text, ok: false as const, detail: undefined })),
])

/** 有一类阻断用户能自己解：把 agent 填的默认记作「已接受」 */
const hasUnacceptedAssumption = computed(() => (props.publishBlocked ?? []).some((t) => t.includes('assumption')))

// 一组 = 一个执行节点（见 buildChangePoints）。计数要把「节点」和「票」分开说：
// 11 个节点里塞了 18 张票，只报节点数会把票数说没；反过来把节点数写成「张」也是坏账。
const ticketTotal = computed(() =>
  props.changePoints.reduce((n, cp) => n + (cp.tickets[0]?.tickets?.length ?? 0), 0),
)
const headerRight = computed(() => {
  const n = props.changePoints.length
  return ticketTotal.value
    ? `${n} 个节点 · ${ticketTotal.value} 张票 · 确认后不可逆`
    : `${n} 个改动点 · ${props.changePoints.reduce((k, cp) => k + cp.tickets.length, 0)} 张票 · 确认后不可逆`
})

/** 节点内的票号，写出来票数才数得出来（「含 2 票（TK-07 / TK-08）」） */
function innerIds(cp: { tickets: { tickets?: { id: string }[] }[] }): string[] {
  return (cp.tickets[0]?.tickets ?? []).map((x) => x.id)
}

/** 后端那句原文偏机器（`assumption needs accepted_risk: …`），给一行人话再原样附上 */
function blkTitle(text: string): string {
  if (text.includes('assumption')) return '后端门禁：agent 替你填的默认还没人接受'
  if (text.includes('open_question') || text.includes('open question')) return '后端门禁：还有问题没答'
  return '后端门禁拦住'
}
</script>

<template>
  <ApCard
    tone="hot"
    title="改动点与票"
    :header-right="headerRight"
  >
    <ul v-if="changePoints.length" class="chain" style="padding: 9px 11px 2px">
      <li v-for="(cp, i) in changePoints" :key="cp.key">
        <span class="n">{{ i + 1 }}</span>
        <span class="b">
          <span class="tt">{{ cp.title }}</span>
          <span class="mm">
            {{ cp.tickets.map((t) => roleLabel(t.role, isDocDrop(t)) + ' ' + t.title).join(' · ') }}
            <template v-if="innerIds(cp).length"> · 含 {{ innerIds(cp).length }} 票（{{ innerIds(cp).join(' / ') }}）</template>
            <template v-if="cp.tickets.some((t) => t.coversAC.length)">
              · <b>{{ cp.tickets.flatMap((t) => t.coversAC).filter((v, j, a) => a.indexOf(v) === j).slice(0, 4).join(' / ') }}</b>
            </template>
            · {{ cp.dependsOn.length ? '前置：' + cp.dependsOn.length + ' 张' : '无前置' }}
          </span>
        </span>
      </li>
    </ul>
    <p v-else class="empty-note" style="margin: 0; padding: 11px">
      计划里还没有票。agent 拆完改动点后，这里会按「一个改动点 = 开发 + 测试」列出来。
    </p>

    <div style="border-top: 1px solid var(--border-subtle); padding: 8px 11px 11px">
      <div class="checkline" style="padding: 0 0 6px">
        <template v-for="(c, i) in checks" :key="c.key">
          <span v-if="i > 0" class="sep">·</span>
          <span :class="c.ok === false ? 'no' : 'ck'">{{ c.ok === false ? '✕' : c.ok === null ? '·' : '✓' }}</span>
          <span :title="c.detail">{{ c.label }}</span>
        </template>
      </div>
      <p style="margin: 0 0 10px; font-size: 12px; color: var(--text2); line-height: 1.6">
        确认后票按依赖开跑，每票一条独立会话，<b>这条规划会话转只读</b>；标准冻结，改标准要回 Requirement
        重过门，且只影响没启动的票。
      </p>
      <!-- 后端门禁：前端那三项自检算不出来，必须原样列出来，
           否则「自检全绿却点不动」会被当成 bug -->
      <ul
        v-if="publishBlocked?.length"
        style="list-style: none; margin: 0 0 10px; padding: 0; border: 1px solid var(--warn-border); border-radius: 8px; background: var(--warn-bg); overflow: hidden"
      >
        <li v-for="(t, i) in publishBlocked" :key="i" class="blkitem">
          <span class="ic">!</span>
          <div>
            <div class="bt">{{ blkTitle(t) }}</div>
            <div class="bd">{{ t }}</div>
          </div>
        </li>
      </ul>
      <div class="row">
        <!-- 开工按钮不在这里：它在任务页行动区，且同屏只能有一个。
             反悔出口指向 tasks.md —— 拆得不对要改的是这份文档（回规划会话改），不是 Design。 -->
        <button class="btn text" type="button" data-testid="split-edit-tasks" @click="emit('back')">
          改 tasks.md
        </button>
        <span v-if="allBlockers.length" style="font-size: 11.5px; color: var(--text3)">
          还有 {{ allBlockers.length }} 项没过：{{ allBlockers[0].label }}
        </span>
        <span v-else-if="hasUnacceptedAssumption" style="font-size: 11.5px; color: var(--text3)">
          有 agent 替你填的默认要确认 → 去任务页点「接受默认并继续」
        </span>
      </div>
    </div>
  </ApCard>
</template>
