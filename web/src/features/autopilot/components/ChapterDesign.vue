<script setup lang="ts">
// Design 章（方案）。**不强制多方案**（定案 D6）：真有取舍才给 2–3 条，只有一条合理路
// 就写「没选 X，因为 Y」，纯机械改动直接写「无路线分歧」。
//
// 但「不给方案」有三种完全不同的原因，界面上必须分得开（C2 三态）：
//   态1 auto + 只有一条路  → 给方案，并**说清为什么没得选**（原来缺这句，用户会以为漏了）
//   态2 force_compare      → 用户在入口要求对比，就得真给两条路各自代价；还没到就说还没到
//   态3 user_idea          → 用户自己说了怎么做，这一章不再出方案卡，只复述他的思路
// 三态的触发都来自建需求时那个回答（requirement.solution_preference），不是猜的。
import { computed } from 'vue'
import ApCard from './ApCard.vue'
import type { AssertionVM } from '../vm'

const props = defineProps<{
  assertions: AssertionVM[]
  /** auto | user_idea | force_compare；空按 auto 处理（历史需求） */
  preference?: string
  /** user_idea 下用户原话 */
  idea?: string
}>()

const facts = computed(() => props.assertions.filter((a) => a.kind === 'system_fact'))
const decisions = computed(() => props.assertions.filter((a) => a.state === 'decided' && a.kind !== 'system_fact'))

const mode = computed<'user_idea' | 'force_compare' | 'auto'>(() => {
  const p = (props.preference || '').trim()
  if (p === 'user_idea') return 'user_idea'
  if (p === 'force_compare') return 'force_compare'
  return 'auto'
})

const ideaText = computed(() => (props.idea || '').trim())

const headerRight = computed(() => {
  if (mode.value === 'user_idea') return '按你的方案'
  if (mode.value === 'force_compare') return '要对比'
  return decisions.value.length ? `${decisions.value.length} 条已定取舍` : '无路线分歧'
})

/** user_idea 是「已定」语气（ok），force_compare 是「等你处理」（hot） */
const tone = computed<'hot' | 'ok'>(() => (mode.value === 'user_idea' ? 'ok' : 'hot'))
</script>

<template>
  <ApCard title="方案与取舍" :header-right="headerRight" :tone="tone">
    <div class="gb">
      <!-- 态3：用户已经在入口说了怎么做 —— 这一章的任务不是再提方案，是复述确认。 -->
      <template v-if="mode === 'user_idea'">
        <div class="mini-card" data-role="solution-user-idea">
          <div class="mh">你的实现方式</div>
          <p class="idea-quote">{{ ideaText || '（建需求时选了「有想法」，但没写下来）' }}</p>
          <p class="empty-note" style="margin: 6px 0 0">
            按这段拆票，不再给方案对比。如果你后来改主意了，说一句「给我对比方案」即可。
          </p>
        </div>
        <div v-if="facts.length" class="mini-card" style="margin-top: 8px">
          <div class="mh">系统影响面</div>
          <ul class="bul" style="font-size: 12.5px; margin: 0">
            <li v-for="f in facts" :key="f.id">{{ f.text }}</li>
          </ul>
        </div>
      </template>

      <!-- 态2：用户在入口要求对比 —— 有数据就摆，没有就明说还没到（D7：>5 轮才该有两个方案）。 -->
      <template v-else-if="mode === 'force_compare'">
        <div v-if="decisions.length" class="mini-card">
          <div class="mh">两条路的取舍</div>
          <ul class="bul" style="font-size: 12.5px; margin: 0">
            <li v-for="d in decisions" :key="d.id">{{ d.text }}</li>
          </ul>
        </div>
        <p v-else class="empty-note" data-role="solution-compare-pending" style="margin: 0">
          你要求了对比，这一轮还没给出两条路。调研结论回来后会有 A / B 两条，各自写清代价
          （放弃什么、返工风险在哪），选完再拆票 —— 不给「都一样」的假对比。
        </p>
      </template>

      <!-- 态1：auto —— 数据里有什么画什么；一条都没有时，把「为什么没得选」写清楚。 -->
      <template v-else>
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
        <p
          v-if="!facts.length && !decisions.length"
          class="empty-note"
          data-role="solution-single-path"
          style="margin: 0"
        >
          <strong>为什么没得选</strong>：这一章没有需要你拍板的分叉 —— 调研下来只有一条合理走法，
          或者属于机械改动（改文案、调样式、接现成接口）。没给对比，不是因为省事。
          结论写进 design.md，Engineering 章直接拆票；真有分叉会在这里出现两条带代价的路。
        </p>
      </template>
    </div>
    <template #foot>
      <span v-if="mode === 'user_idea'">方案来自你的描述；路线细节写在 design.md</span>
      <span v-else-if="mode === 'force_compare'">你要求了对比 · 路线与代价写在 design.md</span>
      <span v-else>路线对比写在 design.md；会话里只留真要你选的那一次</span>
    </template>
  </ApCard>
</template>

<style scoped>
.idea-quote {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.65;
  color: var(--text, #111827);
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
