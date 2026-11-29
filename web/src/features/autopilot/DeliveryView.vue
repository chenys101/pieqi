<script setup lang="ts">
// 交付面：验收 → 关单 → 合并 → 发布。
//
// 这一段以前只在旧页零散存在（标记完成 + Issue），合并/发布是没有实现的占位按钮。
// 现在集中成一页，并且按 D2 的定案**不假装能点**：
//   · 合并 / 发布是 git 动作，后端没有端点，这里只给可复制的命令；
//   · 验收与关单是真能力（humanVerifyAC / markRequirementDone），门禁原因原样写出来。
import { computed, ref } from 'vue'
import ApCard from './components/ApCard.vue'
import type { DeliveryVM } from './vm'
import type { Issue, RequirementOutcome } from '@/types/requirement'

const props = defineProps<{
  delivery: DeliveryVM
  outcome?: RequirementOutcome
  issues: Issue[]
  branch?: string
  projectPath?: string
  /** 需求已收尾 */
  finished: boolean
  busy: boolean
  /** 全局高风险审批待处理满了：新实现票会被拦（设计/只读仍可开） */
  capacityBlocked?: boolean
  capacityCount?: number
}>()

const emit = defineEmits<{
  markDone: []
  openIssue: [payload: { title: string; severity: 'blocker' | 'major' | 'minor' }]
  confirmFix: [issueId: string]
  resolve: [issueId: string]
  /** 去需求文档逐条人验 */
  openDoc: []
}>()

const title = ref('')
const severity = ref<'blocker' | 'major' | 'minor'>('major')

const missing = computed(() => props.outcome?.missing_evidence ?? [])
const openIssues = computed(() => props.issues.filter((i) => i.status !== 'resolved'))

/**
 * 缺证据的 AC 要带正文，不能只有编号。
 *
 * 2026-11-29 实测：一条需求 30 条 AC 全 pending，这里渲染成 30 个裸编号竖排，
 * 卡片被撑成一堵墙 —— 看得见"缺 30 条"，却看不出缺的是哪 30 件事，人验无从下手。
 * 正文来自 outcome.acceptance（同一份总账），不额外请求。
 */
const acText = computed(() => {
  const m = new Map<string, string>()
  for (const a of props.outcome?.acceptance ?? []) m.set(a.id, a.text ?? '')
  return m
})
const PREVIEW = 6
const expanded = ref(false)
const missingRows = computed(() => missing.value.map((id) => ({ id, text: acText.value.get(id) ?? '' })))
const visibleMissing = computed(() =>
  expanded.value ? missingRows.value : missingRows.value.slice(0, PREVIEW),
)

/**
 * 验收计数：**以后端总账为准**，不用 `delivery.acTotal`。
 *
 * `delivery()` 的分母是"被票覆盖的 AC"，没有票时是 0；而下面「缺证据的 N 条」
 * 来自后端 `missing_evidence`，算的是全部非 deferred 的 AC。两个口径混用会出现
 * 「验收 0 / 0 已验」配「缺证据的 8 条」这种自相矛盾的画面（2026-11-28 在正式
 * 环境实测到）。deferred 是显式豁免，不进分母 —— 否则永远到不了 100%。
 */
const counts = computed(() => {
  const acc = props.outcome?.acceptance
  if (!acc?.length) return { green: props.delivery.acGreen, total: props.delivery.acTotal }
  const live = acc.filter((a) => a.state !== 'deferred')
  return { green: live.filter((a) => a.state === 'green').length, total: live.length }
})

/** 关单被什么挡住。空串 = 可以关。原因写在按钮左边，不放 tooltip */
const doneBlocked = computed(() => {
  if (props.finished) return ''
  if (!props.outcome) return '验收结论还没加载出来'
  if (props.outcome.can_mark_done) return ''
  if (props.outcome.open_issues?.length) return `还有 ${props.outcome.open_issues.length} 个 Issue 没解决`
  if (missing.value.length) return `还缺 ${missing.value.length} 条验收证据`
  return '尚不可关单'
})

const mergeCmd = computed(() => {
  const b = props.branch || '<需求分支>'
  return `git checkout main\ngit merge --no-ff ${b}\ngit push`
})

function submitIssue() {
  const t = title.value.trim()
  if (!t) return
  emit('openIssue', { title: t, severity: severity.value })
  title.value = ''
}
</script>

<template>
  <div class="dlv">
    <!-- 结论条：一眼看到「离关单还差什么」 -->
    <div class="sum" :class="finished ? 'ok' : ''">
      <b>{{ finished ? '已关单' : doneBlocked }}</b>
      <span class="si">验收 {{ counts.green }} / {{ counts.total }} 已验 · 票 {{ delivery.taskDone }} / {{ delivery.taskTotal }} 完成</span>
      <span class="sp">
        <button class="link" type="button" @click="emit('openDoc')">逐条人验 →</button>
      </span>
    </div>

    <!-- 审批容量：满了以后新实现票开不了，先说，别让人点了才发现 -->
    <div v-if="capacityBlocked" class="capwarn" role="alert">
      <b>审不过来：</b>全局高风险审批待处理 ≥ 2（当前 {{ capacityCount ?? 2 }}）。
      新实现票会被拦，design / 只读仍可开。先去处理待审批。
    </div>

    <div class="wrap">
      <ApCard title="验收与关单" :header-right="finished ? '已完成' : doneBlocked ? '还差一步' : '可以关单'" :tone="finished ? 'ok' : doneBlocked ? 'hot' : 'ok'">
        <div class="pb">
          <div class="kv">
            <span class="k">有检查的标准</span>
            <span class="v">{{ counts.green }} / {{ counts.total }}</span>
          </div>
          <div v-if="missing.length" class="miss">
            <div class="mh">缺证据的 {{ missing.length }} 条</div>
            <ul>
              <li v-for="m in visibleMissing" :key="m.id">
                <span class="mid">{{ m.id }}</span>
                <span class="mtx" :title="m.text">{{ m.text || '（需求文档里没有这一条的正文）' }}</span>
              </li>
            </ul>
            <button v-if="missingRows.length > PREVIEW" class="link more" type="button" @click="expanded = !expanded">
              {{ expanded ? '收起' : `展开其余 ${missingRows.length - PREVIEW} 条` }}
            </button>
            <p class="hint">
              非实现票（test / review / design）在自己报告的「逐条验收」表里写
              <code>| AC-2.1 | PASS | 命令 -&gt; 结果 |</code>，系统直接解析这张表落证据；
              也可以交 <code>.pieqi/acceptance.json</code>。都没交 ⇒ 停在这里，补跑那一票或人验给结论。
            </p>
          </div>
          <div v-else-if="counts.total" class="fine">每条有检查的标准都有证据。</div>
          <div class="row">
            <button class="btn primary" type="button" :disabled="busy || finished || !!doneBlocked" @click="emit('markDone')">
              {{ finished ? '已关单' : busy ? '处理中…' : '标记完成' }}
            </button>
            <span v-if="doneBlocked" class="why">{{ doneBlocked }}</span>
          </div>
        </div>
      </ApCard>

      <ApCard title="合并与发布" header-right="命令行" subline="后端没有 git 端点：合并与部署在这里只给命令，不在界面上动仓库。">
        <div class="pb">
          <div class="kv">
            <span class="k">需求分支</span>
            <span class="v mono">{{ branch || '还没登记' }}</span>
          </div>
          <p class="hint">
            票面 completed ≠ 已进 main。验收通过后，把需求分支合回 main（或用你自己的 PR 流程）：
          </p>
          <pre class="cmd">{{ mergeCmd }}</pre>
          <p class="hint">
            发布就是部署这一步：本机按你自己的发布流程重编 + 重启，界面不代劳。
          </p>
        </div>
      </ApCard>

      <ApCard title="Issue" :header-right="openIssues.length ? `${openIssues.length} 个未解决` : '没有未解决'">
        <div class="pb">
          <ul v-if="issues.length" class="iss">
            <li v-for="i in issues" :key="i.id">
              <span class="sev" :class="i.severity">{{ i.severity }}</span>
              <span class="it">{{ i.title }}</span>
              <span class="is">{{ i.status }}</span>
              <button v-if="i.status === 'open'" class="link" type="button" :disabled="busy" @click="emit('confirmFix', i.id)">
                确认派修
              </button>
              <button v-if="i.status !== 'resolved'" class="link" type="button" :disabled="busy" @click="emit('resolve', i.id)">
                标为已解决
              </button>
            </li>
          </ul>
          <p v-else class="hint">还没有 Issue。验收不过、测试失败会自动开，也可以手工记一条。</p>

          <div class="newiss">
            <input v-model="title" class="in" placeholder="新 Issue 标题" aria-label="新 Issue 标题" @keydown.enter="submitIssue" />
            <select v-model="severity" class="in sel" aria-label="严重程度">
              <option value="blocker">blocker</option>
              <option value="major">major</option>
              <option value="minor">minor</option>
            </select>
            <button class="btn ghost" type="button" :disabled="busy || !title.trim()" @click="submitIssue">开立</button>
          </div>
        </div>
      </ApCard>
    </div>
  </div>
</template>

<style scoped>
.dlv {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
}
.sum {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 9px 14px;
  font-size: 12px;
  color: var(--text2);
  background: var(--warn-bg);
  border-bottom: 1px solid var(--warn-border);
}
.sum.ok {
  background: var(--ok-bg);
  border-bottom-color: var(--ok-border);
}
.sum b {
  font-size: 12.5px;
  color: var(--text);
}
.sum .si {
  color: var(--text3);
}
.sum .sp {
  margin-left: auto;
}
/* 容量告警：明确写「会被拦」，不藏在 tooltip 里 */
.capwarn {
  margin: 10px 14px 0;
  padding: 8px 11px;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text);
  background: var(--warn-bg);
  border: 1px solid var(--warn-border);
  border-radius: 7px;
}
.capwarn b {
  color: var(--text);
}
.wrap {
  padding: 14px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.pb {
  padding: 10px 11px 11px;
}
.kv {
  display: flex;
  gap: 10px;
  font-size: 12.5px;
  padding: 2px 0 8px;
}
.kv .k {
  width: 84px;
  flex: none;
  color: var(--text3);
}
.kv .v {
  color: var(--text);
}
.mono {
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 12px;
}
.miss {
  margin: 2px 0 10px;
  padding: 8px 10px;
  border: 1px solid var(--warn-border);
  border-radius: 8px;
  background: var(--warn-bg);
}
.miss .mh {
  font-size: 11.5px;
  color: var(--warning);
  margin-bottom: 4px;
}
.miss ul {
  margin: 0;
  padding-left: 0;
  list-style: none;
  font-size: 12px;
  color: var(--text2);
  line-height: 1.7;
}
.miss li {
  display: flex;
  gap: 8px;
  align-items: baseline;
  min-width: 0;
}
.miss .mid {
  flex: none;
  width: 68px;
  font-family: var(--mono, ui-monospace, monospace);
  font-size: 11.5px;
  color: var(--text3, var(--text2));
}
.miss .mtx {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.miss .more {
  margin: 2px 0 0;
  font-size: 11.5px;
}
.fine {
  margin: 0 0 10px;
  font-size: 12px;
  color: var(--success);
}
.hint {
  margin: 0 0 8px;
  font-size: 11.5px;
  line-height: 1.7;
  color: var(--text3);
}
.cmd {
  margin: 0 0 10px;
  padding: 9px 11px;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  background: var(--inset);
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 11.5px;
  line-height: 1.8;
  white-space: pre-wrap;
  color: var(--text2);
  overflow-x: auto;
}
.row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.why {
  font-size: 11.5px;
  color: var(--text3);
}
.iss {
  list-style: none;
  margin: 0 0 10px;
  padding: 0;
}
.iss li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 0;
  font-size: 12.5px;
  border-bottom: 1px solid var(--border-subtle);
}
.iss li:last-child {
  border-bottom: 0;
}
.sev {
  flex: none;
  padding: 0 5px;
  border-radius: 4px;
  font-size: 10.5px;
  border: 1px solid var(--border);
  color: var(--text3);
}
.sev.blocker {
  color: var(--error);
  border-color: var(--error-border);
  background: var(--error-bg);
}
.sev.major {
  color: var(--warning);
  border-color: var(--warn-border);
}
.it {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.is {
  flex: none;
  font-size: 11px;
  color: var(--text3);
}
.newiss {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  align-items: center;
}
.in {
  height: 30px;
  padding: 0 8px;
  border: 1px solid var(--border);
  border-radius: 7px;
  background: var(--surface);
  color: var(--text);
  font-size: 12.5px;
  flex: 1 1 12rem;
  min-width: 0;
}
.in.sel {
  flex: 0 0 6.5rem;
}
</style>
