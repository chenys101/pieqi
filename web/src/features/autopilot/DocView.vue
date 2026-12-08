<script setup lang="ts">
// 文档面：requirement.md 的渲染结果 + **就地编辑**。
//
// 三条设计约束（v5 定案，别在这里省掉）：
//   1. 默认只展开正在聊的那一组，其余折叠成一行 —— 几十条 AC 要能整体看见，不是逐条读。
//   2. 「按默认」是**独立状态**，不能并进「已定」；否则那几条替用户填的默认永远没人复核。
//   3. 筛选的数字必须能数出来：标签数 = 可见行 + 折叠行声明，两边对不上就是坏账。
//
// 这一版把编辑搬进来了（旧页是唯一能改 AC 的地方，新版不能只读）：
//   · 编辑走**原始条目**（AcceptanceItem），不是渲染行 —— 行是推导出来的，
//     deferred / source / verifiable 这些字段只在原始数据里有；
//   · 人验过/拒按行给，调后端 humanVerifyAC，不走整表保存（那会覆盖掉别人刚写的证据）。
import { computed, ref, watch } from 'vue'
import type { AcceptanceItem } from '@/types/requirement'
import type { AcCounts, AcGroupVM, AcRowVM, AcState, EvidenceGrade, VerificationStatus } from './vm'

const props = defineProps<{
  rows: AcRowVM[]
  counts: AcCounts
  groups: AcGroupVM[]
  /** 起草中 / 已冻结 */
  stateLabel: string
  onBack: () => void
  /** 返回按钮文案：在 tab 里是「回会话」，在抽屉里就是「关闭」 */
  backLabel?: string
  /** 原始验收条目（编辑用；缺省 = 不给编辑入口） */
  acceptance?: AcceptanceItem[]
  busy?: boolean
}>()

const emit = defineEmits<{
  save: [items: AcceptanceItem[]]
  verify: [acId: string, pass: boolean]
  /** 从 requirement.md 重新导入 AC（第 2 章的产物是文档，系统列表要靠它落地） */
  importDoc: []
}>()

type Filter = 'all' | AcState
const filter = ref<Filter>('all')
const selected = ref<string>('')
/** 每组默认显示几条，其余折叠 */
const PAGE = 5

/** 用例数：分组标题的个数要能跟它对上，否则「3 个用例」下面只有 2 组就是坏账 */
const ucCount = computed(
  () => new Set((props.acceptance ?? []).map((a) => (a.usecase ?? '').trim()).filter(Boolean)).size,
)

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

/**
 * 验证状态只改展示：不改 AcState，也不影响后端 acHasEvidence 的放行。
 * 不含「豁免」：审计的 `preRed=na` 运行期拿不到，页面不自己推断；deferred 行为 undefined。
 */
const STATUS_LABEL: Record<VerificationStatus, string> = {
  verified: '已验证',
  unproven: '未证',
  blocked: '拦截',
}

/** 证据类型是次要信息：只回答「用什么验」，不当状态词。 */
const TYPE_LABEL: Record<EvidenceGrade, string> = { exec: '命令', human: '人验', none: '无' }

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

// ---------------------------------------------------------------- 编辑

const canEdit = computed(() => !!props.acceptance)
const editing = ref(false)
const items = ref<AcceptanceItem[]>([])

function startEdit() {
  items.value = (props.acceptance ?? []).map((a) => ({ ...a }))
  editing.value = true
  selected.value = ''
}

function cancelEdit() {
  editing.value = false
  items.value = []
}

function addItem() {
  items.value.push({ id: '', text: '', verifiable: true, source: 'human' })
}

function removeItem(i: number) {
  items.value.splice(i, 1)
}

/**
 * 保存整表。
 *
 * id 空的按位置补 `AC-n`：后端认「有 id 且未 deferred」才算一条可核对的标准，
 * 留空等于白写。编号只在**这次提交内**唯一，不和已有条目撞（撞了后端会按同 id 合并，
 * 那是覆盖而不是新增 —— 所以这里从现有最大编号往后排）。
 */
function save() {
  const used = new Set<string>()
  for (const a of props.acceptance ?? []) {
    const id = (a.id || '').trim()
    if (id) used.add(id)
  }
  let seq = 1
  const out: AcceptanceItem[] = []
  for (const a of items.value) {
    const text = (a.text || '').trim()
    if (!text) continue
    let id = (a.id || '').trim()
    if (!id) {
      while (used.has(`AC-${seq}`)) seq += 1
      id = `AC-${seq}`
    }
    used.add(id)
    out.push({ ...a, id, text, source: a.source || 'human' })
  }
  emit('save', out)
}

/** 父组件保存成功后调这里收编辑态（数据回来了，不用自己猜） */
function done() {
  editing.value = false
  items.value = []
}
defineExpose({ done })
</script>

<template>
  <div style="display: flex; flex-direction: column; min-height: 0; flex: 1">
    <div class="dochead">
      <span class="fn">requirement.md</span>
      <span class="st2">{{ stateLabel }}</span>
      <button class="link" type="button" @click="onBack">{{ backLabel }}</button>
      <span class="sum">
        {{ counts.all }} 条<template v-if="ucCount"> · {{ ucCount }} 个用例</template> · {{ counts.ok }} 已定 ·
        {{ counts.defaulted }} 按默认 · {{ counts.pending }} 待你定
      </span>
      <span v-if="canEdit && !editing">
        <button
          class="link"
          type="button"
          data-testid="ac-import"
          :disabled="busy"
          title="把 requirement.md 里的 AC-n.m 合并进这个列表（只改文本与所属用例，不动人验结论与证据）"
          @click="emit('importDoc')"
        >从文档导入</button>
        <button class="link" type="button" data-testid="ac-edit" @click="startEdit">编辑标准</button>
      </span>
    </div>

    <!-- 编辑态：整表逐条改。不加第二条输入路径（旧页的「补 AC」框只服务 gate 场景） -->
    <div v-if="editing" class="docbody" data-testid="ac-editor">
      <p class="ednote">
        一条一行。编号留空会按 <code>AC-n</code> 自动补；手写的编号（如 <code>AC-1.1</code>）原样保留。
        第二格填所属 UserCase（编号或「UC-1 名称」都行），留空会归到「未归入 UserCase」。
        清空文本 = 删除那一条。
      </p>
      <div v-for="(a, i) in items" :key="i" class="edrow">
        <input v-model="a.id" class="edin id" placeholder="AC-n" aria-label="标准编号" />
        <input v-model="a.usecase" class="edin uc" placeholder="UC-1" aria-label="所属 UseCase" />
        <textarea v-model="a.text" class="edin tx" rows="2" placeholder="这条标准要能核对：做什么 + 怎么算通过" />
        <button class="link edx" type="button" title="删除这条" @click="removeItem(i)">删除</button>
      </div>
      <div class="edact">
        <button class="btn ghost sm" type="button" @click="addItem">+ 加一条</button>
        <span style="flex: 1" />
        <button class="btn text sm" type="button" :disabled="busy" @click="cancelEdit">取消</button>
        <button class="btn primary sm" type="button" :disabled="busy" data-testid="ac-save" @click="save">
          {{ busy ? '保存中…' : '保存标准' }}
        </button>
      </div>
    </div>

    <template v-else>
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
                <span v-if="r.verification" class="eg" :class="'eg-' + r.verification">{{ STATUS_LABEL[r.verification] }}</span>
                <span class="egtype">验法：{{ TYPE_LABEL[r.evidenceGrade] }}</span>
              </div>
              <div v-else class="miss">缺验法 —— 这条没人能验收。Engineering 的自检第 2 项会拦它。</div>
              <div class="lb3" style="margin-top: 8px">覆盖它的票</div>
              <div v-if="r.covering.length">{{ r.covering.join(' · ') }}</div>
              <div v-else class="miss">无票覆盖 —— 计划里没人认领这条。</div>
              <div class="row2">
                <span v-if="r.groups.length" class="tick">{{ r.groups.join(' / ') }}</span>
                <span v-if="r.outcome" class="tick">验收：{{ r.outcome.state }}</span>
              </div>
              <!-- 人验：旧页有、新版不能缺（票跑完了，最后一句「这条我认」只能人给） -->
              <div v-if="r.state !== 'ok' && r.state !== 'defaulted'" class="row2" style="gap: 10px; margin-top: 4px">
                <button class="link" type="button" :disabled="busy" @click="emit('verify', r.id, true)">人验：过</button>
                <button class="link warn" type="button" :disabled="busy" @click="emit('verify', r.id, false)">人验：不过</button>
              </div>
            </div>
          </template>

          <div v-if="g.folded > 0" class="acmore" style="padding: 6px 14px 6px 26px">
            还有 {{ g.folded }} 条 · 同样是「{{ filter === 'all' ? '全部' : LABEL[filter as AcState] }}」，切换到「全部」可逐条看
          </div>
        </details>

        <p v-if="groupViews.length === 0" class="docfoot">
          {{ counts.all === 0 ? '需求还没有验收标准。拆票必须有 AC：写一条，或回会话让 Agent 起草。' : '当前筛选下没有条目。' }}
        </p>

        <div class="docfoot">
          点任意一条看原文、覆盖它的票与人验按钮 · 编号在票、验不过卡、确认卡里通用
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.ednote {
  margin: 0 0 10px;
  padding: 8px 11px;
  font-size: 12px;
  line-height: 1.7;
  color: var(--text2, #4b5563);
  background: var(--surface-subtle, #f8f9fb);
  border: 1px solid var(--border-subtle, #edeff3);
  border-radius: 8px;
}
.ednote code {
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 11.5px;
  padding: 0 3px;
  border-radius: 3px;
  background: var(--inset, #eef0f4);
}
.edrow {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 7px 0;
  border-bottom: 1px solid var(--border-subtle, #edeff3);
}
.edin {
  border: 1px solid var(--border, #dfe3ea);
  border-radius: 7px;
  background: var(--surface, #fff);
  color: var(--text, #111827);
  font-size: 12.5px;
  padding: 5px 8px;
  line-height: 1.5;
}
.edin.id {
  width: 6.5rem;
  flex: none;
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 11.5px;
}
.edin.uc {
  width: 7rem;
  flex: none;
  font-size: 11.5px;
}
.edin.tx {
  flex: 1;
  min-width: 0;
  resize: vertical;
}
/* 窄屏：编号 + 用例挤成一行，正文换到下一行 —— 三格并排会把正文压到 60px 宽 */
@media (max-width: 640px) {
  .edrow {
    flex-wrap: wrap;
  }
  .edin.tx {
    flex-basis: 100%;
    order: 3;
  }
  .edx {
    order: 4;
    margin-left: auto;
  }
}
.edx {
  flex: none;
  padding-top: 6px;
  color: var(--error, #dc2626);
  font-size: 11.5px;
}
.edact {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 0 4px;
}
</style>
