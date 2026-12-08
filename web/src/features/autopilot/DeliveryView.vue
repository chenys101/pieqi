<script setup lang="ts">
// 交付面：验收 → 关单 → 合并 → 发布。
//
// 合并/发布这一段现在有真状态了（P1）：后端给「分支在不在、合没合过、能不能合」，
// 界面按状态给按钮或给原因，不再拿一段固定命令劝人合一个可能已经不存在的分支。
//   · 合并受约束：脏工作区 / 不在基线 / 有冲突都不假装成功，原因原样展示；
//   · 回收默认出清单，第二步才真删（删的是分支和目录，误删没有 undo）；
//   · 人验支持批量，依据文本落进每条 AC 的证据。
import { computed, ref } from 'vue'
import ApCard from './components/ApCard.vue'
import type { CompletionVM, DeliveryVM } from './vm'
import type {
  Issue,
  RequirementCleanupResult,
  RequirementGitStatus,
  RequirementMetrics,
  RequirementOutcome,
} from '@/types/requirement'

const props = defineProps<{
  delivery: DeliveryVM
  /** 需求级完成态唯一派生结果（与任务页同源） */
  completion: CompletionVM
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
  /** 交付段 git 状态（只读快照） */
  git?: RequirementGitStatus | null
  /** 执行度量（复盘用） */
  metrics?: RequirementMetrics | null
  /** 回收预演结果（dry run） */
  cleanupPlan?: RequirementCleanupResult | null
  cleanupBusy?: boolean
}>()

const emit = defineEmits<{
  markDone: []
  openIssue: [payload: { title: string; severity: 'blocker' | 'major' | 'minor' }]
  confirmFix: [issueId: string]
  resolve: [issueId: string]
  /** 去需求文档逐条人验 */
  openDoc: []
  /** 合入基线；cleanup=合完顺手回收已合入的 worktree */
  merge: [cleanup: boolean]
  previewCleanup: []
  runCleanup: []
  batchVerify: [items: Array<{ ac: string; pass: boolean; detail: string }>]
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
  // AC-3.3：AC 清单为空时前端硬拦，不能只看后端 can_mark_done（字段缺失时它会误放行），
  // 也不新增「免验」类放行规则。与任务页 small.why / 合并按钮旁 .why 同取一个字段（AC-3.7）。
  if (props.completion.acTotal === 0) return props.completion.blockedReason
  if (!props.outcome) return '验收结论还没加载出来'
  if (props.outcome.can_mark_done) return ''
  if (props.outcome.open_issues?.length) return `还有 ${props.outcome.open_issues.length} 个 Issue 没解决`
  if (missing.value.length) return `还缺 ${missing.value.length} 条验收证据`
  return '尚不可关单'
})

const mergeCmd = computed(() => {
  const b = props.branch || '<需求分支>'
  return `git checkout ${props.git?.base || 'main'}\ngit merge --no-ff ${b}\ngit push`
})

// ---------------------------------------------------------------- 批量人验

const selected = ref<Set<string>>(new Set())
const note = ref('')

const allSelected = computed(
  () => missing.value.length > 0 && selected.value.size === missing.value.length,
)

function toggle(id: string) {
  const s = selected.value
  if (s.has(id)) s.delete(id)
  else s.add(id)
}

function selectAll() {
  selected.value = allSelected.value ? new Set() : new Set(missing.value)
}

/**
 * 批量提交：只提交**被选中的缺证据项**。
 *
 * 不提供「全部通过」的隐式含义 —— 选中的就是人看过并认可的，没选的不动。
 * 依据文本写进每条 AC 的 evidence_ref，交付页以后能直接看到「凭什么判过」。
 */
function submitBatch(pass: boolean) {
  const items = missingRows.value
    .filter((r) => selected.value.has(r.id))
    .map((r) => ({ ac: r.id, pass, detail: note.value.trim() }))
  if (!items.length) return
  emit('batchVerify', items)
  selected.value = new Set()
  note.value = ''
}

// ---------------------------------------------------------------- 合并 / 回收

const mergeCleanup = ref(false)

const gitState = computed(() => props.git ?? null)
const gitBlocked = computed(() => {
  const g = gitState.value
  if (!g || g.error) return g?.error || '仓库状态还没读出来'
  if (!g.branch_exists) return '需求分支已不存在（已删除或从未创建）'
  if (g.merged) return ''
  if (g.dirty) return `工作区有 ${g.dirty_files} 处未提交改动，先提交或 stash`
  if (!g.on_base) return `当前在 ${g.branch}，先切到 ${g.base} 再合入`
  return ''
})
/** 验收清单总数以后端总账为准（design §3.1：counts.total 口径）。 */
const acTotal = computed(() => counts.value.total)
/** AC-3.7：清单为空时前端硬拦，不因 acGreen < acTotal 在 0 < 0 恒假而放行。 */
const canMerge = computed(() => acTotal.value > 0 && !!gitState.value && !gitState.value.error && !gitBlocked.value)
/** 按钮旁不可合并原因：AC=0 时优先给同源 blockedReason，否则给 git 原因（AC-3.7 / 4.3）。 */
const mergeWhy = computed(() => props.completion.blockedReason || gitBlocked.value)

const wouldRemove = computed(
  () => (props.cleanupPlan?.items ?? []).filter((i) => i.action === 'would_remove'),
)
const cleanupSkipped = computed(
  () => (props.cleanupPlan?.items ?? []).filter((i) => i.action === 'skipped'),
)

function humanDuration(sec: number): string {
  if (!sec || sec < 0) return '—'
  const h = Math.floor(sec / 3600)
  const m = Math.round((sec % 3600) / 60)
  if (h > 0) return `${h} 小时 ${m} 分`
  if (m > 0) return `${m} 分钟`
  return `${sec} 秒`
}

const metricChips = computed(() => {
  const m = props.metrics
  if (!m) return []
  // 分母 0 走独立空态分支：不拼任何百分比（含 100%（0/0）/ 0%）、也不写「0 / 0」
  // 这种分数，明确写「0 条验收标准」（AC-3.1 / 3.6）。其余 chip 结构不变。
  const coverage =
    m.acceptance_total === 0
      ? '无验收标准 · 0 条验收标准'
      : `${Math.round((m.evidence_coverage ?? 0) * 100)}%（${m.with_evidence}/${m.acceptance_total}）`
  return [
    { k: '耗时', v: humanDuration(m.duration_sec) },
    { k: '人工介入', v: `${m.approvals} 次审批 · ${m.human_verifies} 次人验` },
    { k: '重试', v: `${m.retries} 次` },
    { k: '证据覆盖', v: coverage },
    { k: '人工修复', v: `${m.manual_fixes} 条 Issue` },
  ]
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
    <!-- 结论条：一眼看到「离关单还差什么」。时态与完成度都读 completion（AC-1.1），
         不再各算一份「是否已关单 / 是否全部完成」。 -->
    <div class="sum" :class="completion.finished ? 'ok' : ''">
      <b>{{ completion.finished ? '已关单' : doneBlocked }}</b>
      <span class="si">验收 {{ counts.green }} / {{ counts.total }} 已验 · 票 {{ completion.taskDone }} / {{ completion.taskTotal }} 完成</span>
      <span class="sp">
        <button class="link" type="button" @click="emit('openDoc')">逐条人验 →</button>
      </span>
    </div>
    <!-- 验证状态：主指标是页面**算得出**的状态（验到什么程度），证据类型降为第二行。
         不显示「豁免」：运行期 acceptance 没有 preRed，永远算不出 0 豁免（假精确）；
         豁免类改由末尾一行指向审计报告，信息不丢。
         只改展示，不改 counts / doneBlocked / acHasEvidence。
         单独一行而不是塞进 .sum，避免 375 下把结论条撑成两行以上。 -->
    <div class="evsum" aria-label="验证状态">
      <div class="evline">
        <span class="evst evst-verified">{{ completion.verification.verified }} 已验证</span>
        <span class="evst evst-unproven">{{ completion.verification.unproven }} 未证</span>
        <span v-if="completion.verification.blocked" class="evst evst-blocked">
          {{ completion.verification.blocked }} 拦截
        </span>
      </div>
      <div class="evline evtypes">
        验法：命令 {{ completion.evidence.exec }} · 人验 {{ completion.evidence.human }} · 无
        {{ completion.evidence.none }}
      </div>
      <p class="evnote">豁免类（不回退守门）需看审计报告</p>
    </div>

    <!-- 度量：这轮跑多久、人被打扰几次、证据覆盖多少。复盘看数，不靠回忆。
         标签在 <i>、数值是独立文本节点且前置空格 ⇒ 不粘连（AC-3.2）。 -->
    <div v-if="metricChips.length" class="metrics" aria-label="执行度量">
      <span v-for="c in metricChips" :key="c.k" class="mc"><i>{{ c.k }}</i>{{ ' ' + c.v }}</span>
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
          <!-- done + AC=0 历史数据（bb2f5ab5）：显式写「0 条验收标准」这一事实（AC-3.6），
               不写「全部完成 / 验收通过」类结论。 -->
          <p v-if="counts.total === 0" class="hint">0 条验收标准 · 无验收标准，不能关单 / 合并</p>
          <div v-if="missing.length" class="miss">
            <div class="mh">缺证据的 {{ missing.length }} 条</div>
            <div class="hv">
              <div class="hvtop">
                <button class="link" type="button" @click="selectAll">
                  {{ allSelected ? '取消全选' : `全选 ${missing.length} 条` }}
                </button>
                <span class="hvsel">已选 {{ selected.size }}</span>
              </div>
              <input
                v-model="note"
                class="in"
                placeholder="验收依据（可选，会写进每条 AC 的证据）"
                aria-label="验收依据"
              />
              <div class="row">
                <button class="btn ghost" type="button" :disabled="busy || !selected.size" @click="submitBatch(true)">
                  批量通过
                </button>
                <button class="btn ghost" type="button" :disabled="busy || !selected.size" @click="submitBatch(false)">
                  批量不通过
                </button>
              </div>
            </div>
            <ul>
              <li v-for="m in visibleMissing" :key="m.id">
                <!-- 整行是 label：13×13 的勾选框在手机上点不中，命中区要盖住整行 -->
                <label class="cbrow">
                  <input
                    type="checkbox"
                    class="cb"
                    :checked="selected.has(m.id)"
                    :aria-label="`选择 ${m.id}`"
                    @change="toggle(m.id)"
                  />
                  <span class="mid">{{ m.id }}</span>
                  <span class="mtx" :title="m.text">{{ m.text || '（需求文档里没有这一条的正文）' }}</span>
                </label>
              </li>
            </ul>
            <button v-if="missingRows.length > PREVIEW" class="link more" type="button" @click="expanded = !expanded">
              {{ expanded ? '收起' : `展开其余 ${missingRows.length - PREVIEW} 条` }}
            </button>
            <p class="hint">
              非实现票（test / review / design）在自己报告的「逐条验收」表里写
              <code>| AC-2.1 | PASS | 命令 -&gt; 结果 |</code>，系统解析后写入验收证据（SQLite）。
              没交表 ⇒ 停在这里：在上面选中给人验结论（依据会写进证据），或补跑那一票。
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

      <!-- gitState === null 的任意一帧：卡头「读取中…」+ 中性 tone，不写「不能合」、
           也不取 hot（AC-4.1 / 4.2）。状态落地后由同一表达式同步为真实结论（AC-4.4）。 -->
      <ApCard
        title="合并与发布"
        :header-right="!gitState ? '读取中…' : gitState.merged ? '已合入' : canMerge ? '可合入' : '不能合'"
        :tone="!gitState ? '' : gitState.merged ? 'ok' : canMerge ? 'ok' : 'hot'"
        subline="合并是真动作（受约束）；推送远端仍要你自己来 —— 本机没有凭据上下文。"
      >
        <div class="pb">
          <p v-if="!gitState" class="hint">正在读仓库状态…</p>
          <template v-else>
            <div class="kv">
              <span class="k">当前分支</span>
              <span class="v mono">{{ gitState.branch || '（未知）' }}</span>
            </div>
            <div class="kv">
              <span class="k">基线</span>
              <span class="v mono">{{ gitState.base || '（未解析）' }}</span>
            </div>
            <div class="kv">
              <span class="k">需求分支</span>
              <span class="v mono">{{ branch || '还没登记' }}</span>
            </div>
            <div class="kv">
              <span class="k">状态</span>
              <span class="v">{{ gitState.note }}</span>
            </div>
            <p v-if="gitState.untracked" class="warnline">
              仓库有 {{ gitState.untracked }} 个未跟踪文件：若与合入目标同名会被挡住（合并会回滚并报出来）。
            </p>

            <div v-if="gitState.merged" class="fine">
              已在 {{ gitState.base }} 里，没有待合内容 —— 不需要再执行合并命令。
            </div>
            <template v-else>
              <!-- 不可合并原因始终在「一键合入」上方（AC-4.3），且与任务页 small.why 同源（AC-3.7）。 -->
              <p v-if="mergeWhy" class="why">{{ mergeWhy }}</p>
              <div class="row">
                <button
                  class="btn primary"
                  type="button"
                  :disabled="busy || !canMerge"
                  @click="emit('merge', mergeCleanup)"
                >
                  一键合入 {{ gitState.base }}
                </button>
                <label class="chk">
                  <input v-model="mergeCleanup" type="checkbox" :disabled="busy" />
                  合完后回收已合入的 worktree
                </label>
              </div>
              <p class="hint">
                有冲突会自动 <code>merge --abort</code> 并列出冲突文件，不留半合入状态。
                不在基线/工作区脏时不替你切分支、不替你 stash。
              </p>
              <details class="cmddet">
                <summary>想手动合</summary>
                <pre class="cmd">{{ mergeCmd }}</pre>
              </details>
            </template>

            <div class="cln">
              <div class="row">
                <button class="btn ghost" type="button" :disabled="busy || cleanupBusy" @click="emit('previewCleanup')">
                  {{ cleanupBusy ? '检查中…' : '预览可清理的 worktree / 分支' }}
                </button>
                <span class="why">只清理「已收尾 + 无未提交改动 + 分支已全合入」的那些</span>
              </div>
              <div v-if="cleanupPlan" class="clnlist">
                <div v-if="wouldRemove.length" class="clnrow ready">
                  <span>可清理 {{ wouldRemove.length }} 个：{{ wouldRemove.map((i) => i.title || i.task_id).join('、') }}</span>
                  <button class="btn primary" type="button" :disabled="busy || cleanupBusy" @click="emit('runCleanup')">
                    确认清理
                  </button>
                </div>
                <div v-else class="clnrow">没有可清理的（都还有未合入提交或未提交改动）。</div>
                <div v-for="i in cleanupSkipped" :key="i.task_id" class="clnrow skip">
                  <span class="mono">{{ i.title || i.task_id }}</span>
                  <span>{{ i.reason }}</span>
                </div>
              </div>
            </div>
          </template>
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
/* 验证状态（只改展示）：主指标四态在前，证据类型在后。
   「未证」用 warn 色，不能缩成灰色小字 —— 它正是要让人看见的那一格。 */
.evsum {
  padding: 6px 14px 8px;
  font-size: 12px;
  line-height: 1.5;
  background: var(--surface);
  border-bottom: 1px solid var(--border-subtle);
}
.evline {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.evtypes {
  margin-top: 3px;
  gap: 4px;
  font-size: 11px;
  color: var(--text3);
}
.evst {
  display: inline-flex;
  align-items: center;
  padding: 1px 8px;
  border: 1px solid transparent;
  border-radius: 999px;
  font-weight: 600;
}
.evst-verified {
  color: var(--success);
  background: var(--ok-bg);
  border-color: var(--ok-border);
}
.evst-unproven {
  color: var(--warning);
  background: var(--warn-bg);
  border-color: var(--warn-border);
}
.evst-blocked {
  color: var(--error);
  background: var(--error-bg);
  border-color: var(--error-border);
}
/* 豁免不在页面里计数（运行期算不出），但不能丢信息：小字指到审计报告。 */
.evnote {
  margin: 2px 0 0;
  font-size: 11px;
  line-height: 1.5;
  color: var(--text3);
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
/* 卡片按内容撑开，别被 flex 压扁。
   2026-11-29 实测：加了批量人验区之后「验收与关单」卡超出视口，flex 默认
   shrink 把三张卡一起压缩，卡内 overflow 裁掉了列表和大半个「一键合入」按钮 ——
   页面看着像布局坏了，滚动条却在卡片外面（`.wrap` 内部滚动）。 */
.wrap > * {
  flex: 0 0 auto;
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
/* 勾选框那一行：整行可点（label 包住 input），窄屏补到 44 高 */
.cbrow {
  display: flex;
  flex: 1;
  min-width: 0;
  gap: 8px;
  align-items: baseline;
  cursor: pointer;
}
@media (max-width: 720px) {
  .cbrow {
    min-height: 44px;
    align-items: center;
  }
  /* 「合完后回收已合入的 worktree」这类整行勾选也一样，label 高 18 点不中 */
  .chk {
    min-height: 44px;
  }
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
/* 度量条：五个数一行，窄屏自动折行 */
.metrics {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 14px;
  padding: 7px 14px;
  border-bottom: 1px solid var(--border-subtle);
  background: var(--surface);
  font-size: 11.5px;
  color: var(--text2);
}
.metrics .mc i {
  font-style: normal;
  color: var(--text3);
  margin-right: 5px;
}
/* 批量人验区 */
.hv {
  margin: 0 0 8px;
  padding: 8px 9px;
  border: 1px dashed var(--border);
  border-radius: 8px;
  background: var(--surface);
}
.hvtop {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 6px;
}
.hvsel {
  font-size: 11px;
  color: var(--text3);
}
.hv .in {
  width: 100%;
  margin-bottom: 7px;
  box-sizing: border-box;
}
.cb {
  flex: none;
  margin: 0;
}
.warnline {
  margin: 0 0 8px;
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--warning);
}
.chk {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  color: var(--text3);
}
.cmddet {
  margin-top: 6px;
  font-size: 11.5px;
  color: var(--text3);
}
.cmddet summary {
  cursor: pointer;
}
.cln {
  margin-top: 12px;
  padding-top: 10px;
  border-top: 1px solid var(--border-subtle);
}
.clnlist {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12px;
}
.clnrow {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 6px 8px;
  border-radius: 7px;
  background: var(--inset);
  color: var(--text2);
}
.clnrow.ready {
  background: var(--warn-bg);
  border: 1px solid var(--warn-border);
  color: var(--text);
}
.clnrow.ready > span {
  flex: 1;
  min-width: 12rem;
}
.clnrow.skip {
  color: var(--text3);
  font-size: 11.5px;
}
</style>
