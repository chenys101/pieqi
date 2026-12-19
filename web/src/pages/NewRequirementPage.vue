<script setup lang="ts">
// 新建需求：只服务「已有材料」。说明|AC 至少一侧；一句话走新建任务（入口分立）。
//
// 交互取舍：**把不同时间点才能答的问题拆开**。
//   「叫什么 / 在哪做 / 怎样算完成 / 实现方式你有没有想法」是**此刻**就能答的 —— 摆在主路径上；
//   「用哪个流程包」要的是「这条需求多大、几个人干」，此刻基本不存在，所以主路径不问，
//   退到「高级」里给一个自动选好的值 + 可覆盖的下拉。
//   真正需要对比方案的时刻在 Solution 章（那时调研结果在手，用户才有资格拍）。
//
// ★ 一个容易搞反的地方：**流程包才是行为开关**（开几个角色、要不要并行、门禁多严），
//   `Requirement.Path`（s1/s2）只是个给列表页看的角标，后端除了 `== ""` 兜底和
//   `!= s0` 分支之外没人读它。所以自动判必须判在**包**上，path 由包反推 ——
//   否则会出现「界面写 S2 协作平面、实际跑 s1-plan-serial」的自相矛盾数据。
//
// 分支与流程包都在「高级」（有默认值、可覆盖），折叠标题上给当前生效值摘要，信息不丢、注意力不抢。
// 分支在这里填会顺带 PATCH 一次：填了分支，详情页那块橙色「先登记合入分支」就不会再出现
// —— 同一件事不问第二遍。PATCH 失败不阻塞创建（需求已经建成，去详情页补即可）。
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import ContentColumn from '@/components/layout/ContentColumn.vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useResponsive } from '@/composables/useResponsive'
import { createRequirement, patchRequirement } from '@/services/api/requirements'
import { getSettings } from '@/services/api/settings'
import { listWorkflows, type WorkflowSummary } from '@/services/api/workflows'
import { useNotificationStore } from '@/stores/notification'
import { useTaskStore } from '@/stores/task'
import type { ExecutionPath, SolutionPreference } from '@/types/requirement'
import { parseAcceptanceLines } from '@/utils/acceptance'
import { branchName, branchPlaceholder } from '@/utils/branch'
import { groupKey } from '@/utils/format'
import { ApiError } from '@/services/api/client'

const props = withDefaults(defineProps<{ initialProjectPath?: string }>(), { initialProjectPath: '' })
const router = useRouter()
const notify = useNotificationStore()
const taskStore = useTaskStore()
const { isMobile } = useResponsive()

const title = ref('')
const body = ref('')
const acText = ref('')
const submitting = ref(false)

/**
 * 项目选择：与新建任务同口径——历史项目下拉 + 自定义路径，折叠摘要。
 * 需求侧路径是必填（建需求必须显式 cwd），默认目录有值时直接填上，不是「可选」。
 */
const presetPath = computed(() => {
  const p = (props.initialProjectPath || '').trim()
  if (!p) return ''
  if (!/^([a-zA-Z]:[\\/]|\\\\|\/)/.test(p)) return ''
  if (/^[a-zA-Z]:[\\/]?$/.test(p) || p === '/') return ''
  return p
})
const mode = ref<'select' | 'path'>('select')
const selectedPath = ref('')
const customPath = ref('')
const defaultProjectPath = ref('')
const settingsLoaded = ref(false)
const pathTouched = ref(false)
const presetUsesCustom = ref(false)
const presetActive = ref(!!presetPath.value)
const showProjectPicker = ref(!!presetPath.value)
const projects = computed(() => taskStore.recentProjects)

const projectPath = computed(() => {
  if (mode.value === 'path') return customPath.value.trim()
  return selectedPath.value.trim() || defaultProjectPath.value.trim()
})
const usingDefaultPath = computed(
  () => mode.value === 'select' && !selectedPath.value.trim() && !!defaultProjectPath.value.trim(),
)
const projectSummary = computed(() => projectPath.value || '未选择项目')

function markPathTouched() {
  pathTouched.value = true
  presetActive.value = false
}

const workflowId = ref('')
/** 可用流程包（去掉 S0：S0 是短路径 Task，入口在 /tasks/new，不该从需求里开出） */
const packs = ref<WorkflowSummary[]>([])
/** 设置页给的默认包 —— 材料轻时沿用它，重时才会被启发式升上去 */
const defaultPackId = ref('')
/** 人改过包就停掉自动跟随：别跟人抢控件 */
const packTouched = ref(false)
const integrationBranch = ref('')
/** 人改过分支就停掉自动派生 —— 别跟人抢输入框 */
const branchTouched = ref(false)
const dupExisting = ref<{ id: string; title: string } | null>(null)

/**
 * ③「实现方式你现在有想法吗」—— 建需求这一步唯一新增的问题。
 *
 * 为什么只问这一个：标题/项目/需求内容是**用户此刻就知道的事**；执行路径、流程包、要不要
 * 多方案都是**调研之后才有答案的事**。把它们摆在这一步，等于逼用户先做完设计再填表单，
 * 于是所有人都点默认值 —— 那不是选择，是噪音。所以这里只留一个能当场答的问题，
 * 剩下的交给 Solution 章：那里的答案会带上证据，用户也更有资格拍。
 */
const solutionPref = ref<SolutionPreference>('auto')
const solutionIdea = ref('')

/**
 * 需求级沙箱默认值（P1）。默认关、未触碰不发字段：
 * 只影响之后启动/物化的需求任务，不改变已创建任务；开启后需求任务强制独立 worktree。
 * 与新建任务页同口径——沙箱在创建时快照，运行期不可切换；这里是"创建时输入"。
 */
const sandboxEnabled = ref(false)
const sandboxTouched = ref(false)
function onSandboxToggle(v: boolean) {
  sandboxEnabled.value = v
  sandboxTouched.value = true
}

const SOLUTION_OPTIONS: {
  value: SolutionPreference
  label: string
  hint: string
}[] = [
  { value: 'user_idea', label: '有，我说一下', hint: '直接按你的思路拆票，不再给方案对比' },
  { value: 'force_compare', label: '没有，你调研后给我对比', hint: '强制给两条路，各自写清代价' },
  { value: 'auto', label: '没想过，按你的判断来', hint: '默认；Agent 自己判断要不要对比' },
]

const acLines = computed(() =>
  acText.value
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean),
)

const hasMaterial = computed(() => !!(body.value.trim() || acText.value.trim()))

/** 高级折叠标题上的「当前生效值」摘要：不展开也知道自己在用什么 */
const branchUnset = computed(() => !integrationBranch.value.trim())

/** 下拉里只留 S1/S2 系包；S0 走「新建任务」，不是需求 */
const packOptions = computed(() => packs.value.filter((p) => !/^s0/i.test(p.id.trim())))

/** 当前生效的包对象（拿 label 用）。为空时说明还在加载，摘要别写死 */
const currentPack = computed(() => packs.value.find((p) => p.id === workflowId.value))

/**
 * path 由包反推，不独立取值 —— 唯一真相是 workflowId。
 * 两处都写一份的话，迟早出现「包是 s1、角标是 S2」的组合（我上一版就踩了）。
 */
const path = computed<ExecutionPath>(() =>
  /^s2/i.test(workflowId.value.trim()) ? 's2' : 's1',
)

/** 摘要给的是包名，不是「S2 协作平面」这种好听但看不出实际用哪套流程的说法 */
const packLabel = computed(() => {
  const p = currentPack.value
  if (p) return `${p.label} @${p.version}`
  return workflowId.value || '加载中…'
})
const autoSummary = computed(() =>
  packTouched.value ? `流程包：${workflowId.value || '未选'}` : `自动：${workflowId.value || '未选'}`,
)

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
  if (projectPath.value) q.set('project_path', projectPath.value)
  const s = q.toString()
  return s ? `/tasks/new?${s}` : '/tasks/new'
})

/** 按 id 前缀找包：注册表允许自定义包，不能写死 s2-dag 这个字面量 */
function packByPrefix(prefix: 's1' | 's2'): string {
  return packs.value.find((p) => p.id.trim().toLowerCase().startsWith(prefix))?.id ?? ''
}

/**
 * 自动选包。判据只用**能数出来**的东西：AC 条数、是否出现多仓/前后端字样。
 *
 * 这条规则不精确，但它可核对 —— 比「按规模自动判」那种需要尚不存在的数据的说法诚实。
 * 材料重时升到 S2 系包；材料轻时回到设置里的默认包。注意这不是「只升不降」：
 * 用户把 AC 从 5 条删到 3 条，包回落也是对的反馈。真正要守的是**设置默认不被降级**
 * —— 如果默认包本身就是 S2 系，材料轻时它还是 S2（下面第一个 else-if 就是它）。
 */
function recomputeHeuristic() {
  if (packTouched.value) return
  const multi =
    /多模块|多仓|前后端|frontend|backend|微服务/i.test(body.value) ||
    /多模块|多仓/.test(title.value)
  const heavy = acLines.value.length >= 5 || multi
  if (heavy) {
    workflowId.value = packByPrefix('s2') || defaultPackId.value || workflowId.value
  } else if (defaultPackId.value) {
    workflowId.value = defaultPackId.value
  } else if (!workflowId.value) {
    workflowId.value = packByPrefix('s1') || packs.value[0]?.id || ''
  }
}

function onPickPack(v: string) {
  packTouched.value = true
  workflowId.value = v
}

watch([acText, body, title], () => recomputeHeuristic())

/** 预选项目：清单到了再判 select / path，避免下拉空白看起来像没选 */
const presetApplied = ref(false)
watch(
  [projects, () => taskStore.loaded],
  ([list]) => {
    if (presetApplied.value) return
    const p = presetPath.value
    if (!p) {
      presetApplied.value = true
      return
    }
    pathTouched.value = true
    showProjectPicker.value = true
    const hit = list.find((x) => groupKey(x.projectPath) === groupKey(p))
    if (hit) {
      selectedPath.value = hit.projectPath
      mode.value = 'select'
    } else {
      presetUsesCustom.value = true
      mode.value = 'path'
      customPath.value = p
    }
    presetApplied.value = true
  },
  { immediate: true },
)

/** 无预选时的默认：默认目录 / 最近项目 / 自定义路径（与新建任务同一套优先序） */
watch(
  [projects, () => taskStore.loaded, defaultProjectPath, settingsLoaded],
  ([list]) => {
    if (!settingsLoaded.value) return
    if (pathTouched.value || selectedPath.value || customPath.value.trim()) return
    if (defaultProjectPath.value) return // 交给默认目录，摘要即可，不必摊开
    if (list.length) {
      selectedPath.value = list[0].projectPath
      mode.value = 'select'
      return
    }
    // 没有历史项目（或清单还没到）：cwd 必填，直接摊开自定义路径
    mode.value = 'path'
    showProjectPicker.value = true
  },
  { immediate: true },
)

function useCustomPath() {
  mode.value = 'path'
  markPathTouched()
}
function useSelectPath() {
  mode.value = 'select'
  markPathTouched()
}

onMounted(async () => {
  recomputeHeuristic()
  if (!taskStore.loaded && !taskStore.loading) void taskStore.loadTasks()
  try {
    const [s, wf] = await Promise.all([getSettings(), listWorkflows()])
    packs.value = wf.workflows
    // 设置 > 注册表默认 > is_default 标记。前两个都可能空，所以三级兜底。
    defaultPackId.value =
      s.default_workflow_id || wf.default_id || wf.workflows.find((w) => w.is_default)?.id || ''
    defaultProjectPath.value = s.default_project_path || ''
    // 包列表到位后再跑一次：第一次调用时 packs 还是空的，只能拿到空值
    if (!workflowId.value) workflowId.value = defaultPackId.value
    recomputeHeuristic()
  } catch {
    /* 拉不到设置/注册表也不阻塞：workflow_id 留空，后端按注册表默认包兜底 */
  } finally {
    settingsLoaded.value = true
  }
})

const canSubmit = computed(
  () =>
    !!title.value.trim() &&
    !!projectPath.value &&
    hasMaterial.value &&
    !solutionBlockReason.value &&
    !submitting.value,
)

/**
 * 选了「有，我说一下」却什么都没说 —— 这不是一个更省事的状态，是一个 agent 无法执行的状态：
 * 它既不能沿用用户思路，又被告知不要给方案。所以拦在这里，而不是建完再补。
 */
const solutionBlockReason = computed(() =>
  solutionPref.value === 'user_idea' && !solutionIdea.value.trim()
    ? '选「有，我说一下」时请写下你的思路，或改成最后一档让 Agent 自己判断'
    : '',
)

const submitBlockReason = computed(() => {
  if (submitting.value) return ''
  if (!title.value.trim()) return '请先填写标题'
  if (!projectPath.value) return '请先选择或填写项目路径'
  if (!hasMaterial.value) return '请填写说明或至少一条验收标准'
  if (solutionBlockReason.value) return solutionBlockReason.value
  return ''
})

/** 展开「高级」时把折叠块滚进视口：它常贴在屏幕底部，不滚等于点了没反应 */
const advEl = ref<HTMLDetailsElement | null>(null)
function onAdvToggle() {
  if (!advEl.value?.open) return
  requestAnimationFrame(() => advEl.value?.scrollIntoView({ block: 'end', behavior: 'smooth' }))
}

/** 选 A 时把描述框滚进视口（它可能正好在折叠区下方，点完看不到输入框等于没点） */
const ideaEl = ref<HTMLElement | null>(null)
watch(solutionPref, (v) => {
  if (v !== 'user_idea') return
  requestAnimationFrame(() => ideaEl.value?.scrollIntoView({ block: 'nearest', behavior: 'smooth' }))
})

async function submit() {
  if (!canSubmit.value) return
  submitting.value = true
  dupExisting.value = null
  try {
    const acceptance = parseAcceptanceLines(acText.value)
    const r = await createRequirement({
      title: title.value.trim(),
      body: body.value.trim(),
      project_path: projectPath.value,
      acceptance: acceptance.length ? acceptance : undefined,
      // path 由 workflowId 反推（见上面的 computed）：两者必须同源，
      // 否则库里会出现「path=s2 但包是 s1-plan-serial」这种自相矛盾的行。
      path: path.value,
      workflow_id: workflowId.value || undefined,
      solution_preference: solutionPref.value,
      solution_idea: solutionPref.value === 'user_idea' ? solutionIdea.value.trim() : undefined,
      // 仅在用户显式触碰开关时发送；未触碰连键都不带 ⇒ 后端按 false 默认，不覆盖已有需求。
      ...(sandboxTouched.value ? { sandbox_enabled: sandboxEnabled.value } : {}),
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

          <!-- ② 在哪做：与新建任务同口径——摘要 + 更改；展开后历史项目下拉 / 自定义路径 -->
          <div class="space-y-1.5" data-testid="new-requirement-project-card">
            <span class="text-[11px] font-medium tracking-wide text-muted">项目</span>
            <div class="rounded-lg border border-border bg-surface/50 p-3">
              <div class="flex items-center gap-2">
                <div
                  class="min-w-0 flex-1 truncate font-mono text-[12.5px]"
                  :class="usingDefaultPath ? 'text-muted' : 'text-text-secondary'"
                  :title="projectSummary"
                  data-testid="new-requirement-project-summary"
                >
                  {{ projectSummary }}
                </div>
                <span
                  v-if="presetActive"
                  class="shrink-0 rounded bg-elevated px-1.5 py-0.5 text-[11px] text-muted"
                >来自入口</span>
                <span
                  v-else-if="usingDefaultPath"
                  class="shrink-0 rounded bg-elevated px-1.5 py-0.5 text-[11px] text-muted"
                >默认目录</span>
                <Button
                  size="sm"
                  variant="ghost"
                  type="button"
                  data-testid="new-requirement-project-edit"
                  @click="showProjectPicker = !showProjectPicker"
                >
                  {{ showProjectPicker ? '收起' : '更改' }}
                </Button>
              </div>

              <div
                v-if="showProjectPicker"
                class="mt-2 flex flex-col gap-2 border-t border-border-subtle pt-2"
              >
                <div class="flex gap-2">
                  <template v-if="mode === 'select'">
                    <Select
                      v-model="selectedPath"
                      class="min-w-0 flex-1"
                      aria-label="历史项目"
                      data-testid="new-requirement-project-select"
                      @update:model-value="markPathTouched"
                    >
                      <option v-if="defaultProjectPath" value="">
                        使用默认目录（{{ defaultProjectPath }}）
                      </option>
                      <option
                        v-for="p in projects"
                        :key="groupKey(p.projectPath)"
                        :value="p.projectPath"
                      >
                        {{ p.projectId || p.projectPath }}
                      </option>
                      <option v-if="!projects.length" value="" disabled>
                        暂无历史项目 — 请自定义路径
                      </option>
                      <option v-if="presetUsesCustom && presetPath" :value="presetPath">
                        {{ presetPath }}
                      </option>
                    </Select>
                    <Button size="sm" type="button" @click="useCustomPath">自定义路径</Button>
                  </template>
                  <template v-else>
                    <Input
                      v-model="customPath"
                      size="md"
                      class="min-w-0 flex-1 font-mono text-[12.5px]"
                      placeholder="输入绝对路径，如 D:\code\…"
                      data-testid="new-requirement-project"
                      @input="markPathTouched"
                    />
                    <Button
                      v-if="projects.length || defaultProjectPath || (presetUsesCustom && presetPath)"
                      size="sm"
                      type="button"
                      @click="useSelectPath"
                    >
                      选项目
                    </Button>
                  </template>
                </div>
                <p class="text-[11px] text-muted">显式 cwd，Agent 不会猜仓库。</p>
              </div>
            </div>
          </div>

          <!-- 运行环境：需求级沙箱默认值。默认关、未触碰不发；开启后需求任务强制独立 worktree。
               与新建任务页同口径，先定"之后的任务在什么边界里跑"，再填内容。 -->
          <section class="rounded-lg border border-border bg-surface p-3" data-testid="new-requirement-sandbox-card">
            <div class="flex items-center gap-2">
              <div class="min-w-0 flex-1">
                <div class="text-[11.5px] font-medium text-text-secondary">运行环境</div>
                <p class="mt-1 text-[11px] leading-relaxed text-muted">
                  任务执行沙箱默认值：只影响之后启动的任务，不改变已创建任务；开启后需求任务强制使用独立 worktree。
                </p>
              </div>
              <Switch
                :model-value="sandboxEnabled"
                label="任务执行沙箱默认值"
                data-testid="new-requirement-sandbox-switch"
                @update:model-value="onSandboxToggle"
              />
            </div>
            <p class="mt-2 text-[11px] text-text-tertiary">
              沙箱模式在创建任务时快照，运行期不可切换；沙箱布局由后端固化。
            </p>
          </section>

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

          <!-- ④ 实现方式：建需求这一步唯一新增的问题。
               只问「你脑子里有没有东西」——有答案、且答错代价低；方案对比留在调研之后。 -->
          <fieldset class="space-y-2" data-testid="new-requirement-solution-pref">
            <legend class="text-[11.5px] font-medium text-text-secondary">实现方式你现在有想法吗？</legend>
            <div class="space-y-1.5">
              <label
                v-for="o in SOLUTION_OPTIONS"
                :key="o.value"
                class="flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2 transition-colors"
                :class="
                  solutionPref === o.value
                    ? 'border-accent bg-accent/5'
                    : 'border-border bg-surface/50 hover:border-border-strong'
                "
              >
                <input
                  type="radio"
                  name="solution-pref"
                  class="mt-[3px] h-3.5 w-3.5 shrink-0 accent-accent"
                  :value="o.value"
                  :checked="solutionPref === o.value"
                  :data-testid="`solution-pref-${o.value}`"
                  @change="solutionPref = o.value"
                />
                <span class="min-w-0">
                  <span
                    class="block text-[12.5px]"
                    :class="solutionPref === o.value ? 'font-medium text-text' : 'text-text-secondary'"
                  >
                    {{ o.label }}<span v-if="o.value === 'auto'" class="text-muted">（默认）</span>
                  </span>
                  <span class="mt-0.5 block text-[11px] leading-relaxed text-muted">{{ o.hint }}</span>
                </span>
              </label>
            </div>
            <div v-if="solutionPref === 'user_idea'" ref="ideaEl" class="space-y-1.5 pl-6">
              <Textarea
                v-model="solutionIdea"
                :rows="3"
                placeholder="比如：复用现成的 webhook 客户端，不引新依赖"
                data-testid="new-requirement-solution-idea"
              />
              <span class="block text-[11px] text-muted">
                写清打算怎么改。Solution 章不再给方案对比，直接按这段拆票。
              </span>
            </div>
          </fieldset>

          <!-- ⑤ 决策项：有默认值，不挡路；折叠标题上带当前值 -->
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
                {{ autoSummary }} ·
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

              <!-- 流程包：主路径不问（此刻答不出「这条需求多大」），但**必须能改**。
                   它是真正的行为开关（角色数 / 并行 / 门禁），判错了不能只能去设置页改全局默认。 -->
              <label class="block space-y-1.5">
                <span class="text-[11.5px] text-text-secondary">
                  流程包<span class="text-muted">（决定开几个角色、要不要并行、门禁多严）</span>
                </span>
                <Select
                  :model-value="workflowId"
                  size="sm"
                  aria-label="流程包"
                  data-testid="new-requirement-workflow"
                  @update:model-value="onPickPack"
                >
                  <option v-for="p in packOptions" :key="p.id" :value="p.id">
                    {{ p.label }} @{{ p.version }}
                  </option>
                </Select>
                <span
                  class="block text-[11px] leading-relaxed text-muted"
                  data-testid="new-requirement-auto-note"
                >
                  <template v-if="packTouched">
                    已手动指定 <code class="font-mono text-[10.5px]">{{ workflowId }}</code>，
                    不再随材料变化。
                  </template>
                  <template v-else>
                    按材料自动选：AC ≥5 条或出现「多仓 / 前后端」升到 S2 包，否则用
                    <RouterLink class="text-accent underline-offset-2 hover:underline" to="/settings">设置</RouterLink>
                    里的默认包（当前 {{ packLabel }}）。判错就在上面直接改。
                  </template>
                </span>
              </label>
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
