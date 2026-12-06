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
import { acceptanceToLines, parseAcceptanceLines } from '@/utils/acceptance'
import { branchPlaceholder } from '@/utils/branch'

const props = defineProps<{
  /**
   * gate = 入口缺分支；blocked = agent 判定不能拆；
   * acceptance = 分支已登记但没有可核对的 AC（票的 covers_ac 会悬空，后端 fail-closed）。
   */
  mode: 'gate' | 'blocked' | 'acceptance'
  block?: SplitBlock | null
  /** 409 返回的 candidate_branch */
  candidateBranch?: string
  integrationBranch?: string
  body?: string
  acceptance?: AcceptanceItem[]
  busy?: boolean
  /** 起草 AC 的会话正在跑 */
  drafting?: boolean
}>()

const emit = defineEmits<{
  save: [payload: { integration_branch: string; body: string; acceptance: AcceptanceItem[]; resuggest: boolean }]
  discard: []
  /** 让 Agent 根据需求与仓库事实起草 AC 草案（后端写回后会自动重跑拆分） */
  draft: []
}>()

const branch = ref('')
const acText = ref('')
const bodyText = ref('')
/**
 * 「需要你回答」那几条的回答。
 *
 * 为什么必须有个写的地方：agent 拒绝拆分时列出的是**具体问题**（冻结结论是哪个、
 * U7/U8 要不要测），而界面上原来只有「说明」和「验收 AC」两个框 —— 问题注定答不上，
 * 于是用户点一次「保存并重新拆分」还是同一个结论，只能得出「动不了」。
 *
 * 回答拼进 body 末尾而不是新字段：agent 重跑只读 body/acceptance，
 * 而这条回答的寿命就是这一轮拆分建议，没必要为它加持久字段。
 */
const answers = ref('')

/** 输入框示例带真实日期，和新建页同一套格式 */
const branchExample = branchPlaceholder()

/** 已填字段的「改」状态：默认折叠，点了才展开 */
const editing = ref({ branch: false, ac: false, body: false })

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
    acText.value = acceptanceToLines(props.acceptance)
    bodyText.value = props.body || ''
    answers.value = ''
    editing.value = { branch: false, ac: false, body: false }
  },
  { immediate: true },
)

/** 后端已登记的分支才算「已填」—— 预填的候选分支仍需人确认 */
const branchFilled = computed(() => !!(props.integrationBranch || '').trim())
const bodyFilled = computed(() => !!(props.body || '').trim())
const acFilled = computed(() => !!acceptanceToLines(props.acceptance).trim())

const bodyLines = computed(() => (props.body || '').split('\n').filter((l) => l.trim()).length)
const acCount = computed(() => acceptanceToLines(props.acceptance).split('\n').filter(Boolean).length)

/** gate 模式还缺几项：分支 + 「说明与 AC 两侧都空」 */
const missingCount = computed(() => {
  let n = 0
  if (!branchFilled.value) n += 1
  if (!bodyFilled.value && !acFilled.value) n += 1
  return n
})

const title = computed(() => {
  if (props.mode === 'blocked') return '还不能拆'
  // 跟着输入框走：填了 AC 还顶一句「还不能拆」，按钮却是亮的，读起来像坏了
  if (props.mode === 'acceptance') return acText.value.trim() ? '补上 AC 就能拆' : '还不能拆：没有验收标准'
  return missingCount.value > 0 ? `还差 ${missingCount.value} 项就能开拆` : '可以开拆了'
})

const summary = computed(() => {
  if (props.mode === 'blocked') return props.block?.summary || '需求不够明确，不能硬拆'
  if (props.mode === 'acceptance') {
    return acText.value.trim()
      ? '保存后这些 AC 会写进需求，票的 covers_ac 才有落点。想让票里的引用对得上，就保留原来的 AC-ID。'
      : '拆出来的票用 covers_ac 按 AC id 引用验收标准。这条需求一条 AC 都没有，拆了也全是悬空引用 —— 先补 AC，再拆。'
  }
  return '不登记分支就开拆，Agent 会自己猜「当前分支」—— 闸门先把它拦住。'
})

const reasons = computed(() => (props.mode === 'blocked' ? props.block?.reasons || [] : []))
const questions = computed(() => (props.mode === 'blocked' ? props.block?.questions || [] : []))
const missing = computed(() => (props.mode === 'blocked' ? props.block?.missing || [] : []))

function onSave(resuggest: boolean) {
  const extra = answers.value.trim()
  const base = bodyText.value.trim()
  emit('save', {
    integration_branch: branch.value.trim(),
    // 没有原说明时别留一个空段开头（agent 读到空白段落会当成「用户没说」）
    body: extra ? (base ? `${base}\n\n## 对拆分问题的回答\n${extra}` : `## 对拆分问题的回答\n${extra}`) : bodyText.value,
    acceptance: parseAcceptanceLines(acText.value),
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
      <!-- 有问题就必须给写的地方：否则用户只能点同一个按钮、得到同一个结论 -->
      <label class="mt-1.5 block">
        <Textarea
          v-model="answers"
          :rows="3"
          placeholder="按上面问题的顺序逐条答，一行一条。会追加到需求说明里，Agent 重跑时读得到。"
          data-testid="split-polish-answers"
          :disabled="busy"
        />
      </label>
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
          class="shrink-0 inline-flex items-center justify-center min-h-[44px] min-w-[44px] px-2 text-[11px] text-accent hover:underline"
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
          class="shrink-0 inline-flex items-center justify-center min-h-[44px] min-w-[44px] px-2 text-[11px] text-accent hover:underline"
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
          class="shrink-0 inline-flex items-center justify-center min-h-[44px] min-w-[44px] px-2 text-[11px] text-accent hover:underline"
          @click="editing.ac = true"
        >改</button>
      </div>
      <label v-show="!acFilled || editing.ac" class="block space-y-1">
        <span class="text-[11px] text-muted">验收 AC（一行一条）</span>
        <Textarea
          v-model="acText"
          :rows="3"
          :placeholder="mode === 'blocked' ? 'AC-0A-01: 刷新失败统一跳登录（Done=未登录时断言落到 /login）' : '刷新失败统一跳登录'"
          data-testid="split-polish-ac"
          :disabled="busy"
        />
        <span v-if="!acText.trim()" class="block text-[11px] text-muted">
          <template v-if="mode === 'blocked'">
            没有 AC 就不许拆：票的 covers_ac 引用的是 AC id，需求一条 AC 都没有时，
            这些引用全是悬空的（会指向别处文档里的编号）。写「AC-ID: 文本（Done=…）」，
            想让 id 对得上就保留原来的编号。
          </template>
          <template v-else>
            拆票前必须至少一条 AC：票的 covers_ac 按 AC id 引用，没有 AC 就没有验收依据。
          </template>
        </span>
      </label>
    </div>

    <!-- 零 AC 现在是真的拆不了（后端 fail-closed）。按钮灰掉之后必须把原因写在旁边，
         否则又是一次「点了没反应」。判据用本地 acText，不是 acFilled ——
         后者表示「需求上已存着 AC」，用来控制折叠，不跟输入框联动。 -->
    <p
      v-if="!acText.trim()"
      class="text-[11px] leading-relaxed text-warning"
      data-testid="split-polish-nudge"
    >
      还没有 AC，现在拆不了：至少写一条（可保留原来的 AC-ID），否则票的 covers_ac 全是悬空引用。
      <template v-if="mode === 'blocked' && !answers.trim()">
        回答上面的问题也算补充，但 AC 是硬前置。
      </template>
      <span class="text-text-secondary">
        不想自己写就点「让 Agent 起草 AC」—— 它按需求说明与仓库已有行为起草，写完会标成
        「Agent 起草」，你过一遍再拆。
      </span>
    </p>

    <div class="flex flex-wrap gap-2 pt-0.5">
      <Button
        variant="primary"
        size="sm"
        data-testid="split-polish-save-resuggest"
        :disabled="busy || !branch.trim() || !acText.trim()"
        @click="onSave(true)"
      >
        保存并重新拆分
      </Button>
      <!-- 没有 AC 时给一条不用手写的路：让 Agent 读需求 + 仓库已有事实起草，
           写回后自动重跑拆分。自动链路只跑一次，这里是人工再点。
           放在「保存并重新拆分」右边而不是主按钮位：主按钮表达的是「我填好了」，
           而这里是「我不想自己填」—— 两种意图互斥，不能让后者顶掉前者。 -->
      <Button
        v-if="!acText.trim()"
        variant="secondary"
        size="sm"
        data-testid="split-polish-draft-ac"
        :disabled="busy || drafting || !branch.trim()"
        @click="emit('draft')"
      >
        {{ drafting ? '起草中…' : '让 Agent 起草 AC' }}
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
