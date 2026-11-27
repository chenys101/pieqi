<script setup lang="ts">
// 新建需求：只服务「已有材料」。说明|AC 至少一侧；一句话走新建任务（入口分立）。
//
// 交互取舍（为什么不把字段一次铺开）：
//   「叫什么 / 在哪做 / 怎样算完成」是**输入**，必须当场答；
//   「执行路径 / 流程包 / 需求分支」是**决策**——三者都有默认值，答不出也照样能建。
//   把它们平铺在主路径上，等于逼用户先做技术选型再填标题，所以收进默认折叠的「高级」，
//   折叠标题上仍给出当前生效值摘要（S1 · 包@版本 · 分支），信息不丢、注意力不抢。
//
// 分支在这里填会顺带 PATCH 一次：填了分支，详情页那块橙色「先登记合入分支」就不会再出现
// —— 同一件事不问第二遍。PATCH 失败不阻塞创建（需求已经建成，去详情页补即可）。
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import ContentColumn from '@/components/layout/ContentColumn.vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Select from '@/components/ui/Select.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useResponsive } from '@/composables/useResponsive'
import { createRequirement, patchRequirement } from '@/services/api/requirements'
import { getSettings } from '@/services/api/settings'
import { listWorkflows, type WorkflowSummary } from '@/services/api/workflows'
import { useNotificationStore } from '@/stores/notification'
import type { ExecutionPath } from '@/types/requirement'
import { branchName, branchPlaceholder } from '@/utils/branch'
import { ApiError } from '@/services/api/client'

const props = withDefaults(defineProps<{ initialProjectPath?: string }>(), { initialProjectPath: '' })
const router = useRouter()
const notify = useNotificationStore()
const { isMobile } = useResponsive()

const title = ref('')
const body = ref('')
const projectPath = ref(props.initialProjectPath.trim())
const acText = ref('')
const submitting = ref(false)

/** 项目路径默认以只读一行呈现；点「更换」才变成输入框 */
const projectEditing = ref(false)

const path = ref<ExecutionPath>('s1')
const suggestedPath = ref<ExecutionPath>('s1')
const heuristicHint = ref('有定案必要但单仓 → 建议 S1')
const workflows = ref<WorkflowSummary[]>([])
const workflowId = ref('')
const integrationBranch = ref('')
/** 人改过分支就停掉自动派生 —— 别跟人抢输入框 */
const branchTouched = ref(false)
const dupExisting = ref<{ id: string; title: string } | null>(null)
const pathTouched = ref(false)

const selectedPack = computed(() => workflows.value.find((w) => w.id === workflowId.value))

const acLines = computed(() =>
  acText.value
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean),
)

const hasMaterial = computed(() => !!(body.value.trim() || acText.value.trim()))

/** 高级折叠标题上的「当前生效值」摘要：不展开也知道自己在用什么 */
const branchUnset = computed(() => !integrationBranch.value.trim())
const pathSummary = computed(() => {
  const p = path.value === 's2' ? 'S2 协作平面' : 'S1 轻量'
  const pack = selectedPack.value
  const packText = pack ? `${pack.id}@${pack.version}` : workflowId.value || '默认包'
  return `${p} · ${packText}`
})

const projectLabel = computed(() => projectPath.value.trim())

/**
 * 需求分支按标题派生，规范 `feature/<年月日>/<小写·短横线>`。
 * 中文标题剥完往往只剩一两个英文词（「Bot 创建流程重构」→ bot），
 * 既没信息量又多半重名 —— 这种宁可留空，让 placeholder 提示手写。
 */
function slugify(s: string): string {
  const slug = s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, 40)
    .replace(/-+$/, '')
  if (!slug) return ''
  if (/[\u4e00-\u9fa5]/.test(s) && slug.split('-').filter(Boolean).length <= 1) return ''
  return slug
}
const branchSuggestion = computed(() => branchName(slugify(title.value)))
const branchExample = branchPlaceholder()

// 只在「还空着 / 仍是上次自动填的值」时跟随标题，手写过就不再动
watch(branchSuggestion, (next, prev) => {
  if (branchTouched.value) return
  const cur = integrationBranch.value.trim()
  if (cur === '' || cur === prev) integrationBranch.value = next
})

const newTaskQuery = computed(() => {
  const q = new URLSearchParams()
  if (title.value.trim()) q.set('title', title.value.trim())
  if (body.value.trim()) q.set('prompt', body.value.trim())
  if (projectPath.value.trim()) q.set('project_path', projectPath.value.trim())
  const s = q.toString()
  return s ? `/tasks/new?${s}` : '/tasks/new'
})

function recomputeHeuristic() {
  const lines = acLines.value
  const bodyLen = body.value.trim().length
  const multi =
    /多模块|多仓|前后端|frontend|backend|微服务/i.test(body.value) ||
    /多模块|多仓/.test(title.value)
  let next: ExecutionPath = 's1'
  let hint = '单仓、有定案必要 · 建议 S1'
  if (lines.length >= 5 || multi) {
    next = 's2'
    hint = 'AC≥5 或多仓/多角色 · 建议 S2'
  } else if (!hasMaterial.value || (lines.length <= 3 && bodyLen < 200 && !multi)) {
    next = 's1'
    hint = '材料偏短 · 仍可建；只有一句话时建议先建任务'
  }
  suggestedPath.value = next
  heuristicHint.value = hint
  if (!pathTouched.value) {
    path.value = next
  }
}

watch([acText, body, title], () => recomputeHeuristic())

onMounted(async () => {
  recomputeHeuristic()
  try {
    const [s, wf] = await Promise.all([getSettings(), listWorkflows()])
    if (!projectPath.value && s.default_project_path) {
      projectPath.value = s.default_project_path
    }
    workflows.value = wf.workflows
    workflowId.value =
      s.default_workflow_id || wf.default_id || wf.workflows.find((w) => w.is_default)?.id || 's1-plan-serial'
  } catch {
    /* 缺省空路径：提交时校验挡住 */
  }
})

const canSubmit = computed(
  () =>
    !!title.value.trim() &&
    !!projectPath.value.trim() &&
    hasMaterial.value &&
    !submitting.value,
)

const submitBlockReason = computed(() => {
  if (submitting.value) return ''
  if (!title.value.trim()) return '请先填写标题'
  if (!projectPath.value.trim()) return '请先填写项目路径'
  if (!hasMaterial.value) return '请填写说明或至少一条验收标准'
  return ''
})

/** 展开「高级」时把折叠块滚进视口：它常贴在屏幕底部，不滚等于点了没反应 */
const advEl = ref<HTMLDetailsElement | null>(null)
function onAdvToggle() {
  if (!advEl.value?.open) return
  requestAnimationFrame(() => advEl.value?.scrollIntoView({ block: 'end', behavior: 'smooth' }))
}

function pickPath(p: 's1' | 's2') {
  pathTouched.value = true
  path.value = p
}

async function submit() {
  if (!canSubmit.value) return
  submitting.value = true
  dupExisting.value = null
  try {
    const acceptance = acLines.value.map((text, i) => ({
      id: `ac${i + 1}`,
      text,
      verifiable: true,
    }))
    const r = await createRequirement({
      title: title.value.trim(),
      body: body.value.trim(),
      project_path: projectPath.value.trim(),
      acceptance: acceptance.length ? acceptance : undefined,
      path: path.value === 's2' ? 's2' : 's1',
      workflow_id: workflowId.value || undefined,
    })
    // 分支：创建接口不收这个字段，单独 PATCH 一次。
    // 失败只提示、不回滚 —— 需求已经建成，分支可以到详情页补，别让用户重填整张表。
    const br = integrationBranch.value.trim()
    if (br) {
      try {
        await patchRequirement(r.id, { integration_branch: br })
      } catch (e) {
        notify.error(
          `需求已创建，但分支「${br}」没登记上：${e instanceof Error ? e.message : '未知错误'}。可到详情页重填。`,
        )
      }
    }
    await router.replace({ path: `/requirements/${r.id}` })
  } catch (e) {
    if (
      e instanceof ApiError &&
      e.status === 409 &&
      e.body?.code === 'duplicate_requirement' &&
      e.body.existing_id
    ) {
      dupExisting.value = {
        id: String(e.body.existing_id),
        title: String(e.body.existing_title || '同文案需求'),
      }
      return
    }
    notify.error(e instanceof Error ? e.message : '创建失败')
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="flex h-full flex-col">
    <header class="border-b border-border bg-surface/60 px-3 py-2.5 md:px-4">
      <ContentColumn :resizable="false">
        <div class="flex items-center gap-2">
          <button
            v-if="isMobile"
            class="rounded-md px-1.5 py-1 text-muted hover:bg-elevated hover:text-text"
            title="返回"
            aria-label="返回"
            data-testid="new-requirement-back"
            @click="router.push('/requirements')"
          >
            <svg viewBox="0 0 24 24" class="h-4 w-4" aria-hidden="true">
              <path d="M15 18l-6-6 6-6" stroke="currentColor" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </button>
          <h1 class="text-sm font-semibold">新建需求</h1>
        </div>
      </ContentColumn>
    </header>

    <div class="min-h-0 flex-1 overflow-y-auto px-3 py-4 md:px-4">
      <ContentColumn :resizable="false">
        <form class="mx-auto max-w-xl space-y-5" @submit.prevent="submit">
          <!-- 入口分立：一句话意图不该建需求。说一行就够，不占版面。 -->
          <p class="text-[11.5px] leading-relaxed text-muted">
            只写一句话？
            <RouterLink class="text-accent underline-offset-2 hover:underline" :to="newTaskQuery">新建任务</RouterLink>
            里聊清楚，再从会话升格成需求。
          </p>

          <!-- ① 叫什么 -->
          <label class="block space-y-1.5">
            <span class="text-[11px] font-medium tracking-wide text-muted">标题</span>
            <Input
              v-model="title"
              size="md"
              class="text-[15px]"
              placeholder="一句话说清这条需求"
              data-testid="new-requirement-title"
            />
          </label>

          <!-- ② 在哪做：默认只读一行，点「更换」才编辑 —— 不逼用户背绝对路径 -->
          <div class="space-y-1.5">
            <span class="text-[11px] font-medium tracking-wide text-muted">项目</span>
            <div v-if="projectEditing || !projectLabel" class="flex items-center gap-2">
              <Input
                v-model="projectPath"
                size="md"
                class="font-mono text-[12.5px]"
                placeholder="D:\code\…"
                data-testid="new-requirement-project"
                @keydown.enter.prevent="projectEditing = false"
              />
              <button
                v-if="projectLabel"
                type="button"
                class="shrink-0 text-[11px] text-muted hover:text-text"
                @click="projectEditing = false"
              >完成</button>
            </div>
            <div v-else class="flex min-w-0 items-center gap-2">
              <code class="min-w-0 flex-1 truncate font-mono text-[12.5px] text-text-secondary">{{ projectLabel }}</code>
              <button
                type="button"
                class="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-elevated hover:text-text"
                data-testid="new-requirement-project-edit"
                @click="projectEditing = true"
              >更换</button>
            </div>
            <p class="text-[11px] text-muted">显式 cwd，Agent 不会猜仓库。</p>
          </div>

          <!-- ③ 怎样算完成：说明与 AC 是一个东西的两面，放在同一组里 -->
          <section class="space-y-3 rounded-lg border border-border bg-surface/50 p-3">
            <div class="flex items-baseline justify-between gap-2">
              <span class="text-[11.5px] font-medium text-text-secondary">需求内容</span>
              <span class="shrink-0 text-[11px] text-muted">至少填一个</span>
            </div>
            <label class="block space-y-1.5">
              <span class="text-[11.5px] text-text-secondary">说明<span class="text-muted">（背景 / 范围 / 不做）</span></span>
              <Textarea v-model="body" :rows="3" placeholder="为什么做、做到哪、明确不做什么" />
            </label>
            <label class="block space-y-1.5">
              <span class="flex items-baseline gap-2">
                <span class="text-[11.5px] text-text-secondary">验收标准</span>
                <span
                  v-if="acLines.length"
                  class="text-[11px] tabular-nums text-muted"
                  data-testid="new-requirement-ac-count"
                >{{ acLines.length }} 条</span>
              </span>
              <Textarea
                v-model="acText"
                :rows="4"
                placeholder="用户能登录&#10;列表分页正确"
                data-testid="new-requirement-ac"
              />
              <span class="block text-[11px] leading-relaxed text-muted">
                一行一条，自动编号 ac1…；每条写清「怎样算过」
              </span>
            </label>
          </section>

          <!-- ④ 决策项：有默认值，不挡路；折叠标题上带当前值 -->
          <details
            ref="advEl"
            class="group border-t border-border pt-3"
            data-testid="new-requirement-advanced"
            @toggle="onAdvToggle"
          >
            <summary
              class="flex cursor-pointer select-none list-none items-center gap-2 text-[12px]"
            >
              <svg
                viewBox="0 0 24 24"
                class="h-3 w-3 shrink-0 text-muted transition-transform group-open:rotate-90"
                aria-hidden="true"
              >
                <path d="M9 6l6 6-6 6" stroke="currentColor" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round" />
              </svg>
              <span class="font-medium text-text-secondary">高级</span>
              <span class="min-w-0 flex-1 truncate text-[11px] text-muted" data-testid="new-requirement-advanced-summary">
                {{ pathSummary }} ·
                <span class="text-muted" data-testid="new-requirement-branch-summary">{{ branchUnset ? '分支留空自动生成' : integrationBranch.trim() }}</span>
              </span>
            </summary>

            <div class="mt-3 space-y-3.5 pl-5">
              <label class="block space-y-1.5">
                <span class="text-[11.5px] text-text-secondary">需求分支<span class="text-muted">（合入目标）</span></span>
                <Input
                  v-model="integrationBranch"
                  size="sm"
                  class="font-mono text-[12px]"
                  :placeholder="branchExample"
                  data-testid="new-requirement-branch"
                  @input="branchTouched = true"
                />
                <span class="block text-[11px] text-muted">
                  规范 <code class="font-mono text-[10.5px]">feature/&lt;年月日&gt;/&lt;小写·短横线&gt;</code>。
                  <template v-if="integrationBranch.trim()">已按标题填好，可改；分支不存在时系统会从主干自动创建。</template>
                  <template v-else>中文标题没法自动转分支名，请手写；留空则落地时按
                    <code class="font-mono text-[10.5px]">feature/&lt;年月日&gt;/&lt;需求id8&gt;</code> 生成。</template>
                </span>
              </label>

              <div class="space-y-1.5">
                <span class="text-[11.5px] text-text-secondary">执行路径</span>
                <div class="inline-flex gap-0.5 rounded-md bg-surface-inset p-[3px]" role="group" aria-label="执行路径">
                  <button
                    v-for="p in [
                      { value: 's1' as const, label: 'S1 轻量', note: '先定案再串行' },
                      { value: 's2' as const, label: 'S2 协作平面', note: '多角色 / 多仓' },
                    ]"
                    :key="p.value"
                    type="button"
                    class="rounded px-2.5 py-1 text-[12px] transition-colors"
                    :class="path === p.value ? 'bg-surface font-medium text-text shadow-xs' : 'text-muted hover:text-text'"
                    :aria-pressed="path === p.value"
                    :data-testid="`path-${p.value}`"
                    @click="pickPath(p.value)"
                  >
                    {{ p.label }}
                    <span v-if="suggestedPath === p.value" class="ml-0.5 text-[10px] text-accent">建议</span>
                  </button>
                </div>
                <p class="text-[11px] text-muted">{{ heuristicHint }}</p>
              </div>

              <div class="flex flex-wrap items-center gap-2">
                <span class="text-[11.5px] text-text-secondary">流程包</span>
                <Select v-model="workflowId" size="sm" class="max-w-[220px]" aria-label="流程包">
                  <option v-for="w in workflows" :key="w.id" :value="w.id">
                    {{ w.label }} @{{ w.version }}
                  </option>
                </Select>
                <RouterLink class="text-[11px] text-accent underline-offset-2 hover:underline" to="/settings">
                  管理…
                </RouterLink>
              </div>
            </div>
          </details>

          <div
            v-if="dupExisting"
            class="rounded-lg border border-error/40 bg-error/10 px-3 py-2 text-[12px] text-error"
            role="alert"
          >
            已有进行中的同文案需求「{{ dupExisting.title }}」
            <button
              type="button"
              class="ml-2 rounded border border-border px-2 py-0.5 text-[11px] text-text"
              @click="router.push(`/requirements/${dupExisting.id}`)"
            >
              打开续跑
            </button>
            <div class="mt-1 text-[11px] text-muted">禁止再建一条空转图。</div>
          </div>

          <div class="h-14" aria-hidden="true" />
        </form>
      </ContentColumn>
    </div>

    <footer class="sticky bottom-0 z-10 border-t border-border bg-surface/95 px-3 py-2.5 backdrop-blur md:px-4">
      <ContentColumn :resizable="false">
        <div class="mx-auto flex max-w-xl flex-wrap items-center gap-3">
          <Button
            type="button"
            variant="primary"
            data-testid="new-requirement-submit"
            :disabled="!canSubmit"
            :title="submitBlockReason || undefined"
            @click="submit"
          >
            {{ submitting ? '创建中…' : '创建需求' }}
          </Button>
          <span v-if="submitBlockReason" class="text-[11px] text-muted" data-testid="new-requirement-block-reason">{{ submitBlockReason }}</span>
          <RouterLink
            v-else
            class="text-xs text-muted hover:text-text"
            data-testid="new-requirement-to-task"
            :to="newTaskQuery"
          >
            创建后进详情页，再点「让 Agent 拆分」
          </RouterLink>
        </div>
      </ContentColumn>
    </footer>
  </div>
</template>
