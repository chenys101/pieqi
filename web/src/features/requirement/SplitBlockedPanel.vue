<script setup lang="ts">
// 入口闸 / agent 判定不可拆 —— 同一块面板两种语义：
//   gate    = 还没登记需求分支，闸门拦住（不创建拆分 task，避免 Agent 猜分支）
//   blocked = 信息不够，Agent 自己拒绝硬拆，列出了理由与要问的问题
//
// 交互取舍：这里是**补缺**，不是二次填表。
// 新建页刚填过的说明/AC 再原样铺三个输入框，用户会以为白填了。
// 所以已填的字段折成一行只读摘要（右侧「改」可展开），只把缺的那一项亮出来。
// 折叠用 v-show 而不是 v-if：DOM 始终在，既让「改」后的输入框保持挂载状态，
// 也不破坏既有单测对 split-polish-* 的直接取值。
import { computed, ref, watch } from 'vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Textarea from '@/components/ui/Textarea.vue'
import type { AcceptanceItem, SplitBlock } from '@/types/requirement'
import { branchPlaceholder } from '@/utils/branch'

const props = defineProps<{
  /** gate = 入口缺分支；blocked = agent 判定不能拆 */
  mode: 'gate' | 'blocked'
  block?: SplitBlock | null
  /** 409 返回的 candidate_branch */
  candidateBranch?: string
  integrationBranch?: string
  body?: string
  acceptance?: AcceptanceItem[]
  busy?: boolean
}>()

const emit = defineEmits<{
  save: [payload: { integration_branch: string; body: string; acceptance: AcceptanceItem[]; resuggest: boolean }]
  discard: []
}>()

const branch = ref('')
const acText = ref('')
const bodyText = ref('')

/** 输入框示例带真实日期，和新建页同一套格式 */
const branchExample = branchPlaceholder()

/** 已填字段的「改」状态：默认折叠，点了才展开 */
const editing = ref({ branch: false, ac: false, body: false })

function acToText(items?: AcceptanceItem[]) {
  return (items || [])
    .filter((a) => !a.deferred && (a.text || '').trim())
    .map((a) => a.text.trim())
    .join('\n')
}

function textToAcceptance(raw: string): AcceptanceItem[] {
  return raw
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean)
    .map((text, i) => ({ id: `ac${i + 1}`, text, verifiable: true }))
}

watch(
  () =>
    [
      props.mode,
      props.candidateBranch,
      props.integrationBranch,
      props.body,
      props.acceptance,
      props.block?.id,
    ] as const,
  () => {
    branch.value = (props.integrationBranch || props.candidateBranch || '').trim()
    acText.value = acToText(props.acceptance)
    bodyText.value = props.body || ''
    editing.value = { branch: false, ac: false, body: false }
  },
  { immediate: true },
)

/** 后端已登记的分支才算「已填」—— 预填的候选分支仍需人确认 */
const branchFilled = computed(() => !!(props.integrationBranch || '').trim())
const bodyFilled = computed(() => !!(props.body || '').trim())
const acFilled = computed(() => !!acToText(props.acceptance).trim())

const bodyLines = computed(() => (props.body || '').split('\n').filter((l) => l.trim()).length)
const acCount = computed(() => acToText(props.acceptance).split('\n').filter(Boolean).length)

/** gate 模式还缺几项：分支 + 「说明与 AC 两侧都空」 */
const missingCount = computed(() => {
  let n = 0
  if (!branchFilled.value) n += 1
  if (!bodyFilled.value && !acFilled.value) n += 1
  return n
})

const title = computed(() => {
  if (props.mode === 'blocked') return '还不能拆'
  return missingCount.value > 0 ? `还差 ${missingCount.value} 项就能开拆` : '可以开拆了'
})

const summary = computed(() => {
  if (props.mode === 'blocked') return props.block?.summary || '需求不够明确，不能硬拆'
  return '不登记分支就开拆，Agent 会自己猜「当前分支」—— 闸门先把它拦住。'
})

const reasons = computed(() => (props.mode === 'blocked' ? props.block?.reasons || [] : []))
const questions = computed(() => (props.mode === 'blocked' ? props.block?.questions || [] : []))
const missing = computed(() => (props.mode === 'blocked' ? props.block?.missing || [] : []))

function onSave(resuggest: boolean) {
  emit('save', {
    integration_branch: branch.value.trim(),
    body: bodyText.value,
    acceptance: textToAcceptance(acText.value),
    resuggest,
  })
}
</script>

<template>
  <div
    class="space-y-3 rounded-lg border border-warning/40 bg-black/10 p-3"
    data-testid="split-blocked-panel"
    :data-mode="mode"
  >
    <div>
      <p class="text-[13px] font-semibold text-warning">{{ title }}</p>
      <p class="mt-1 text-sm font-medium leading-snug text-text">{{ summary }}</p>
    </div>

    <ul v-if="reasons.length" class="list-disc space-y-0.5 pl-4 text-[12px] text-text-secondary">
      <li v-for="(r, i) in reasons" :key="'r' + i">{{ r }}</li>
    </ul>

    <div v-if="questions.length">
      <p class="mb-1 text-[11px] font-semibold text-text-secondary">需要你回答</p>
      <ul class="list-disc space-y-0.5 pl-4 text-[12px] text-text-secondary">
        <li v-for="(q, i) in questions" :key="'q' + i">{{ q }}</li>
      </ul>
    </div>

    <div v-if="missing.length" class="flex flex-wrap gap-1.5">
      <span
        v-for="m in missing"
        :key="m"
        class="rounded-md border border-border bg-elevated px-1.5 py-0.5 font-mono text-[10.5px] text-muted"
      >{{ m }}</span>
    </div>

    <!-- 需求分支：已登记 → 一行摘要；未登记 → 直接展开（这是 gate 的主任务） -->
    <div class="space-y-1.5">
      <div
        v-if="branchFilled && !editing.branch"
        class="flex items-center gap-2 rounded-md border border-border bg-surface px-2.5 py-1.5"
        data-testid="split-polish-branch-summary"
      >
        <span class="shrink-0 text-[11px] text-muted">需求分支</span>
        <code class="min-w-0 flex-1 truncate font-mono text-[11.5px] text-text-secondary">{{ branch || '—' }}</code>
        <button
          type="button"
          class="shrink-0 text-[11px] text-accent hover:underline"
          @click="editing.branch = true"
        >改</button>
      </div>
      <label v-show="!branchFilled || editing.branch" class="block space-y-1">
        <span class="text-[11px] text-muted">需求分支</span>
        <Input
          v-model="branch"
          size="sm"
          class="font-mono text-[12px]"
          :placeholder="branchExample"
          data-testid="split-polish-branch"
          :disabled="busy"
        />
        <span class="block text-[11px] text-muted">
          规范 <code class="font-mono text-[10.5px]">feature/&lt;年月日&gt;/&lt;小写·短横线&gt;</code>；
          不存在时系统会从主干创建。名字拼错会留下脏分支，提交前看清。
        </span>
      </label>
    </div>

    <!-- 材料：两侧都填过就折成两行摘要，让「补缺」只剩一个输入框 -->
    <div class="space-y-1.5">
      <div
        v-if="bodyFilled && !editing.body"
        class="flex items-center gap-2 rounded-md border border-border bg-surface px-2.5 py-1.5"
        data-testid="split-polish-body-summary"
      >
        <span class="shrink-0 text-[11px] text-muted">说明</span>
        <span class="min-w-0 flex-1 truncate text-[11.5px] text-text-secondary">{{ bodyLines }} 行 · 已填</span>
        <button
          type="button"
          class="shrink-0 text-[11px] text-accent hover:underline"
          @click="editing.body = true"
        >改</button>
      </div>
      <label v-show="!bodyFilled || editing.body" class="block space-y-1">
        <span class="text-[11px] text-muted">说明</span>
        <Textarea v-model="bodyText" :rows="3" data-testid="split-polish-body" :disabled="busy" />
      </label>

      <div
        v-if="acFilled && !editing.ac"
        class="flex items-center gap-2 rounded-md border border-border bg-surface px-2.5 py-1.5"
        data-testid="split-polish-ac-summary"
      >
        <span class="shrink-0 text-[11px] text-muted">验收 AC</span>
        <span class="min-w-0 flex-1 truncate text-[11.5px] text-text-secondary">{{ acCount }} 条 · 已填</span>
        <button
          type="button"
          class="shrink-0 text-[11px] text-accent hover:underline"
          @click="editing.ac = true"
        >改</button>
      </div>
      <label v-show="!acFilled || editing.ac" class="block space-y-1">
        <span class="text-[11px] text-muted">验收 AC（一行一条）</span>
        <Textarea
          v-model="acText"
          :rows="3"
          placeholder="刷新失败统一跳登录"
          data-testid="split-polish-ac"
          :disabled="busy"
        />
        <span v-if="!acFilled" class="block text-[11px] text-muted">
          不写也能拆，但 Agent 多半会反过来问你「怎样算完成」。
        </span>
      </label>
    </div>

    <div class="flex flex-wrap gap-2 pt-0.5">
      <Button
        variant="primary"
        size="sm"
        data-testid="split-polish-save-resuggest"
        :disabled="busy || !branch.trim()"
        @click="onSave(true)"
      >
        保存并重新拆分
      </Button>
      <Button variant="ghost" size="sm" :disabled="busy || !branch.trim()" @click="onSave(false)">
        仅保存
      </Button>
      <Button v-if="mode === 'blocked'" variant="ghost" size="sm" :disabled="busy" @click="emit('discard')">
        丢弃
      </Button>
    </div>
  </div>
</template>
