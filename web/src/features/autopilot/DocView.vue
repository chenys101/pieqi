<script setup lang="ts">
// 文档面：requirement.md 的渲染结果。
//
// 三条设计约束（v5 定案，别在这里省掉）：
//   1. 默认只展开正在聊的那一组，其余折叠成一行 —— 几十条 AC 要能整体看见，不是逐条读。
//   2. 「按默认」是**独立状态**，不能并进「已定」；否则那几条替用户填的默认永远没人复核。
//   3. 筛选的数字必须能数出来：标签数 = 可见行 + 折叠行声明，两边对不上就是坏账。
import { computed, ref, watch } from 'vue'
import type { AcCounts, AcGroupVM, AcRowVM, AcState } from './vm'

const props = defineProps<{
  rows: AcRowVM[]
  counts: AcCounts
  groups: AcGroupVM[]
  /** 起草中 / 已冻结 */
  stateLabel: string
  onBack: () => void
}>()

type Filter = 'all' | AcState
const filter = ref<Filter>('all')
const selected = ref<string>('')
/** 每组默认显示几条，其余折叠 */
const PAGE = 5

const filters: { key: Filter; label: string; n: number }[] = [
  { key: 'all', label: '全部', n: 0 },
  { key: 'pending', label: '待你定', n: 0 },
  { key: 'defaulted', label: '按默认', n: 0 },
  { key: 'ok', label: '已定', n: 0 },
]

const filterBar = computed(() =>
  filters
    .map((f) => ({ ...f, n: f.key === 'all' ? props.counts.all : props.counts[f.key as AcState] ?? 0 }))
    .filter((f) => f.key === 'all' || f.n > 0),
)

const LABEL: Record<AcState, string> = { ok: '已定', pending: '待你定', defaulted: '按默认', bad: '未过' }

interface GroupView extends AcGroupVM {
  /** 命中筛选的行 */
  hit: AcRowVM[]
  shown: AcRowVM[]
  /** 被折叠的条数（口径与筛选一致，标签数字靠它对齐） */
  folded: number
  /** 组内命中数（筛选后） */
  count: number
}

const groupViews = computed<GroupView[]>(() =>
  props.groups
    .map((g) => {
      const hit = filter.value === 'all' ? g.rows : g.rows.filter((r) => r.state === filter.value)
      const shown = hit.slice(0, PAGE)
      return { ...g, hit, shown, folded: hit.length - shown.length, count: hit.length }
    })
    .filter((g) => g.count > 0),
)

/** 默认展开第一组，或第一个含待定的组 */
const openKeys = ref<Set<string>>(new Set())
const inited = ref(false)
function isOpen(g: GroupView): boolean {
  if (!inited.value) return false
  return openKeys.value.has(g.key)
}
function toggle(g: GroupView) {
  const s = new Set(openKeys.value)
  if (s.has(g.key)) s.delete(g.key)
  else s.add(g.key)
  openKeys.value = s
}

// 首帧之后展开：含待定的组优先，否则第一组。数据是异步到的，所以用 watch 兜住。
function initOpen() {
  if (inited.value) return
  if (props.groups.length === 0) return
  inited.value = true
  const firstPend = props.groups.find((g) => g.rows.some((r) => r.state === 'pending'))
  const key = (firstPend ?? props.groups[0])?.key
  if (key) openKeys.value = new Set([key])
}
watch(() => props.groups, initOpen, { immediate: true })

function pick(r: AcRowVM) {
  selected.value = selected.value === r.id ? '' : r.id
}
</script>

<template>
  <div style="display: flex; flex-direction: column; min-height: 0; flex: 1">
    <div class="dochead">
      <span class="fn">requirement.md</span>
      <span class="st2">{{ stateLabel }}</span>
      <button class="link" type="button" @click="onBack">← 回会话</button>
      <span class="sum">
        {{ counts.all }} 条 · {{ counts.ok }} 已定 · {{ counts.defaulted }} 按默认 · {{ counts.pending }} 待你定
      </span>
    </div>

    <div class="docfilter">
      <button
        v-for="f in filterBar"
        :key="f.key"
        type="button"
        :class="{ on: filter === f.key }"
        @click="((filter = f.key), (selected = ''))"
      >
        {{ f.label }} {{ f.n }}
      </button>
    </div>

    <div class="docbody">
      <details v-for="g in groupViews" :key="g.key" class="docgrp" :open="isOpen(g)">
        <summary @click.prevent="toggle(g)">
          <span class="car">▶</span>{{ g.title
          }}<span class="cnt2">{{ g.count }} 条{{ g.folded ? ` · 其中 ${g.folded} 条折叠` : '' }}</span>
        </summary>

        <template v-for="r in g.shown" :key="r.id">
          <button class="acrow" :class="{ cur: r.state === 'pending' }" type="button" @click="pick(r)">
            <span class="no">{{ r.id }}</span>
            <span class="tx">{{ r.text }}</span>
            <span class="stt" :class="r.state === 'pending' ? 'pend' : r.state === 'defaulted' ? 'def' : r.state === 'bad' ? 'bad' : 'ok'">
              {{ LABEL[r.state] }}
            </span>
          </button>
          <div v-if="selected === r.id" class="acdet">
            <div class="lb3">原文</div>
            <div>{{ r.text }}</div>
            <div class="lb3" style="margin-top: 8px">验法</div>
            <div v-if="r.verifiable">
              有验法：由覆盖它的票声明（{{ r.covering.length }} 张）<template v-if="r.evidence">· 证据 <code>{{ r.evidence }}</code></template>
            </div>
            <div v-else class="miss">缺验法 —— 这条没人能验收。Engineering 的自检第 2 项会拦它。</div>
            <div class="lb3" style="margin-top: 8px">覆盖它的票</div>
            <div v-if="r.covering.length">{{ r.covering.join(' · ') }}</div>
            <div v-else class="miss">无票覆盖 —— 计划里没人认领这条。</div>
            <div class="row2">
              <span v-if="r.groups.length" class="tick">{{ r.groups.join(' / ') }}</span>
              <span v-if="r.outcome" class="tick">验收：{{ r.outcome.state }}</span>
            </div>
          </div>
        </template>

        <div v-if="g.folded > 0" class="acmore" style="padding: 6px 14px 6px 26px">
          还有 {{ g.folded }} 条 · 同样是「{{ filter === 'all' ? '全部' : LABEL[filter as AcState] }}」，切换到「全部」可逐条看
        </div>
      </details>

      <p v-if="groupViews.length === 0" class="docfoot">
        {{ counts.all === 0 ? '需求还没有验收标准。Business 章的产物就是这份文档，agent 写进来之前它是空的。' : '当前筛选下没有条目。' }}
      </p>

      <div class="docfoot">
        点任意一条看原文与覆盖它的票 · 编号在票、验不过卡、确认卡里通用
      </div>
    </div>
  </div>
</template>
