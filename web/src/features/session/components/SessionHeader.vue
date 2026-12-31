<script setup lang="ts">
// Session Header：返回 / 标题 / 状态 / 元信息 / 操作
//
// **compact（移动端）是四个独立入口**（用户 2026-10-29 定案，方案 C）：
//   · 状态：裸圆点按钮，点开是状态详情浮层。**不再**和"其他任务数"挤在同一个按钮里 ——
//     一个入口同时代表两件事，用户既分不清哪个是状态、也点不开想要的那个。
//   · 其他任务：描边圆 + 堆叠图标 + 数量，点开**顶部下拉**（待决策优先，最多 3 个，
//     其余走「查看全部」）。它和状态点靠形状/填充/图标/数字区分。
//   · 新建任务：accent 实心圆 + 加号，从底栏上移到顶栏（方案 C 的需求 4）。
//   · 反馈：方形面板图标（无文字、无 +/-），与新建的实心圆在形状/填充/图标上区分。
//
// **Agent 与上下文用量都已下移到输入条**（见 InterveneInput 的 #lead）：
//   头部只负责"当前是谁、在什么状态、还能去哪"，执行上下文（agent / model / usage）
//   跟着输入条走，运行中禁用输入时也始终可见。移动端不再有"执行中"那一行。
//
// 桌面（非 compact）保持原样：状态徽章 + 元信息行（#id / agent / 项目 / 时间 / 用量）
// + 反馈/删除按钮。移动端不常驻删除（不可恢复的动作不该在拇指区）。
//
// **「中止」不在这里**（详情页 UI 优化 · 需求 2）：它与输入框内右下角那枚 ■ 是同一个
// 动作（都 emit cancel → taskStore.cancelTask），顶部再挂一个就是同一件事给两个入口，
// 且顶部那个在手机上还紧挨着「返回」，误触成本高。中止的唯一入口 = 输入框内那枚按钮
// （InterveneInput 的 canCancel 双态按钮），它就在拇指区、且与发送同位。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAgentStore } from '@/stores/agent'
import { useTaskStore } from '@/stores/task'
import StatusBadge from '@/components/task/StatusBadge.vue'
import Button from '@/components/ui/Button.vue'
import ContentColumn from '@/components/layout/ContentColumn.vue'
import UsageBadge from './UsageBadge.vue'
import SessionStatusPopover from './SessionStatusPopover.vue'
import SessionOtherTasksPopover from './SessionOtherTasksPopover.vue'
import { otherRunningTasks, otherWaitingCount } from '../otherTasks'
import { isSandboxMode } from '@/types/task'
import { failureClassTitle, failureCodeOf } from '@/features/sandbox/messages'
import type { Task } from '@/types/task'
import { STATUS_DOT, STATUS_LABELS, shortId } from '@/utils/format'
import { timeAgo } from '@/utils/date'

const props = withDefaults(
  defineProps<{
    task: Task
    /**
     * 任务是否运行中（可中止）。**本组件不再消费它** —— 中止入口已收归输入框
     * （见文件头注释）；保留 props 是为了不动调用方的接线与既有测试契约，
     * 也让「这个任务此刻可不可中止」这件事在头部仍是可读的。
     */
    canCancel: boolean
    /**
     * 是否显示「反馈」按钮。**宽屏不需要** —— 它有常驻贴边条，
     * 再挂一个按钮就是同一件事给两个入口，而且位置还不是它真正生效的地方。
     */
    showFeedback?: boolean
    /** 移动端四个独立入口（见文件头注释）；桌面仍走原头部 */
    compact?: boolean
    /** 移动端：当前是否正看着变更反馈（图标按下态） */
    feedbackActive?: boolean
    /**
     * 短路径未挂需求时可升格。入口是头部次要动作（桌面 ghost / 移动标题旁文字），
     * 不占 composer 上方 sticky——多数任务会一直短路径收工。
     */
    canPromote?: boolean
    /** failed 任务可显式创建 Attempt+1（M4-1；入口为次要动作，确认在页面内联条） */
    canRetry?: boolean
    /** failed 沙箱任务可显式确认降级为无沙箱 Attempt+1（M4-3；确认在页面内联条） */
    canDowngradeRetry?: boolean
  }>(),
  { showFeedback: true, compact: false, feedbackActive: false, canPromote: false, canRetry: false, canDowngradeRetry: false },
)
const emit = defineEmits<{ cancel: []; remove: []; feedback: []; promote: []; retry: []; downgrade: [] }>()
const router = useRouter()
const route = useRoute()
const agentStore = useAgentStore()
const taskStore = useTaskStore()

/**
 * 本任务的 agent：**展示名**（Claude Code / Qoder CLI）而非业务名（claude / qoder）。
 *
 * 目录未加载 / 该 agent 已被关掉时（旧任务、或用户收窄了 agents.enabled），
 * byId 返回 undefined —— 此时原样显示业务名，"不知道它是什么"也好过显示空白。
 * 旧任务没有 agent 字段，适配层已兜底成默认 agent（见 api/client.ts 的 adaptTask）。
 */
const agentLabel = computed(() => {
  const id = props.task.agent
  if (!id) return ''
  return agentStore.byId(id)?.name || id
})
/** agent 徽标里的首字母：与输入条上的 agent 胶囊同一套识别方式 */
const agentInitial = computed(() => (agentLabel.value || '').slice(0, 1).toUpperCase())
/** 悬停说明：业务名 + 传输层，用来区分"显示名相同但通道不同"的情形 */
const agentTitle = computed(() => {
  const id = props.task.agent
  if (!id) return ''
  const info = agentStore.byId(id)
  return info ? `${info.name}（${id} · ${info.transport}）` : id
})

/** 当前状态：移动端只显示圆点，文字在这里，点开浮层才出现 */
const statusLabel = computed(() => STATUS_LABELS[props.task.status])
const statusDotClass = computed(() => STATUS_DOT[props.task.status])
/** 需决策：在圆点外补一圈光晕（9px 的点只靠颜色不够，且不能破坏"只有一个点"） */
const statusDotRing = computed(() => (props.task.status === 'waiting_input' ? 'ring-4 ring-warning/15' : ''))
/** 无沙箱/未隔离徽标（M4-3）：sandbox_mode_at_start 非 sandbox（含降级为 off/旧任务缺省）时显示 */
const noSandbox = computed(() => !isSandboxMode(props.task.sandboxMode))
/** 沙箱任务补充元数据：旧任务/非沙箱/缺省字段一律不渲染新元素。 */
const sandbox = computed(() => isSandboxMode(props.task.sandboxMode))
const sandboxLayoutLabel = computed(() =>
  props.task.sandboxLayout === 'worktree'
    ? '独立 worktree'
    : props.task.sandboxLayout === 'project_root'
      ? '项目目录（就地）'
      : '',
)
const sandboxFailureLabel = computed(() =>
  props.task.status === 'failed' && props.task.failureClass
    ? failureClassTitle(props.task.failureClass, failureCodeOf(props.task))
    : '',
)

/**
 * 其他运行中任务：规则在 otherTasks.ts（待决策 → 运行中 → 待运行，同档 updatedAt 倒序）。
 * 取前 3 个常显，其余走「查看全部」；一个都没有时连按钮都不渲染。
 */
const otherTasks = computed(() => otherRunningTasks(taskStore.tasks, props.task.id))
const visibleOtherTasks = computed(() => otherTasks.value.slice(0, 3))
const otherCount = computed(() => otherTasks.value.length)
/** 非当前会话的待决策条数 —— 顶栏待办角标（ac2，复用 other-tasks 通道） */
const waitingElsewhere = computed(() => otherWaitingCount(taskStore.tasks, props.task.id))
/** 按钮里放两位数没问题；100 个以上才收成 99+（不要一过 9 就把 18 伪装成 9+） */
const otherCountLabel = computed(() => (otherCount.value > 99 ? '99+' : String(otherCount.value)))

/** 新建任务：带着当前任务的项目进新建页（原底栏入口上移，口径不变） */
const newTaskHref = computed(() => {
  const p = (props.task.projectPath || '').trim()
  return { path: '/tasks/new', query: p ? { project: p } : {} }
})
const newTaskTitle = computed(() => {
  const name = props.task.project || props.task.projectPath
  return name ? `在「${name}」新建任务` : '新建任务'
})

/** 同一时刻只允许一个浮层：打开任务下拉会顺手收起状态详情（反之亦然）。 */
const openPopover = ref<'status' | 'tasks' | null>(null)
function togglePopover(which: 'status' | 'tasks') {
  openPopover.value = openPopover.value === which ? null : which
}
function closePopovers() {
  openPopover.value = null
}

/** 点空白 / Esc 收起。触发器与浮层各自 @click.stop，因此这里收到的只可能是"外面"。 */
function onDocClick() {
  closePopovers()
}
function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closePopovers()
}
onMounted(() => {
  document.addEventListener('click', onDocClick)
  document.addEventListener('keydown', onKeydown)
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onKeydown)
})

function goNewTask() {
  closePopovers()
  void router.push(newTaskHref.value)
}
function goTask(id: string) {
  closePopovers()
  void router.push(`/sessions/${id}`)
}
function goAllTasks() {
  closePopovers()
  void router.push('/tasks/browser')
}

/**
 * ← 是"回上一页"，不是"回首页"：手机上多数是从 /tasks 列表或仪表盘待审批组点进来的，
 * 一律 push('/dashboard') 会跳到另一个页面，还丢掉列表的滚动位置（只有 popstate 会还原
 * Vue Router 的 savedPosition）。
 *
 * 从需求拆分「查看会话」进来（?from=requirement&requirement_id=…）时固定回需求详情打磨，
 * 不靠 history（窄屏 push 后 back 虽通常可用，但深链/刷新仍要落到需求页）。
 *
 * 兜底给 dashboard：飞书深链/冷启动直达时站内没有上一页，router.back() 会没反应。
 * 读 history.state.back（vue-router 自己写的上一页 full path），比 history.length 可靠 ——
 * 后者在 PWA 里几乎总是 >1，判不出"上一页是不是站内页"。
 */
function goBack() {
  if (route.query.from === 'requirement') {
    const rid = String(route.query.requirement_id || props.task.requirementId || '').trim()
    if (rid) {
      void router.push(`/requirements/${encodeURIComponent(rid)}`)
      return
    }
  }
  if (window.history.state?.back) router.back()
  else router.push('/dashboard')
}
</script>

<template>
  <header class="relative z-30 border-b border-border bg-surface/60 px-3 py-2 md:px-4">
    <!-- 正文列口径由 ContentColumn 统一给（宽屏左对齐 + 可调宽度，窄屏居中 max-w-3xl）。
         头部两行必须与时间线/输入框共用同一条左边界 —— 这正是"错位"的修复点。 -->
    <ContentColumn :resizable="false">
      <div class="flex items-center" :class="compact ? 'gap-1' : 'gap-2'">
        <button
          class="shrink-0 rounded-md px-1.5 py-1 text-muted transition-colors hover:bg-elevated hover:text-text"
          title="返回"
          aria-label="返回"
          @click="goBack"
        >
          <svg viewBox="0 0 24 24" class="h-4 w-4" aria-hidden="true">
            <path d="M15 18l-6-6 6-6" stroke="currentColor" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
        </button>

        <h1 class="min-w-0 flex-1 truncate text-sm font-semibold leading-6 md:text-[15px]" :title="task.prompt">
          {{ task.title }}
        </h1>

        <!-- ── 移动端：状态 / 任务列表 / 新建 / 反馈，四个独立入口 ─────────── -->
        <template v-if="compact">
          <!-- M4-3：无沙箱/未隔离徽标 + 显式降级入口（仅 failed 沙箱任务） -->
          <span
            v-if="noSandbox"
            class="shrink-0 rounded-[var(--radius-xs)] border border-warning/40 bg-warning/10 px-1 py-0.5 text-[10px] font-medium text-warning"
            title="未隔离：该任务在无沙箱模式下运行"
            data-testid="session-no-sandbox"
          >无沙箱</span>
          <span
            v-if="sandbox && sandboxLayoutLabel"
            class="shrink-0 rounded-[var(--radius-xs)] border border-border/70 bg-surface px-1 py-0.5 text-[10px] font-medium text-text-secondary"
            :title="`任务执行沙箱布局：${sandboxLayoutLabel}`"
            data-testid="session-sandbox-layout"
          >{{ sandboxLayoutLabel }}</span>
          <span
            v-if="sandboxFailureLabel"
            class="shrink-0 text-[10px] font-medium text-error"
            :title="`错误码：${failureCodeOf(task) || '未知'}`"
            data-testid="session-sandbox-failure"
          >{{ sandboxFailureLabel }}</span>
          <button
            v-if="canDowngradeRetry"
            type="button"
            class="shrink-0 rounded-md px-1.5 py-1 text-[11px] text-warning transition-colors hover:bg-warning/10"
            title="降级为无沙箱并创建新 Attempt（需确认）"
            data-testid="session-downgrade-retry"
            @click="emit('downgrade')"
          >
            无沙箱重试
          </button>

          <!-- 升格：标题旁次要文字，不进四图标簇、不 sticky；仅短路径未挂需求 -->
          <button
            v-if="canPromote"
            type="button"
            class="shrink-0 rounded-md px-1.5 py-1 text-[11px] text-muted transition-colors hover:bg-elevated hover:text-text"
            title="升格为需求"
            data-testid="session-promote"
            @click="emit('promote')"
          >
            升格
          </button>

          <!-- 失败任务：显式创建 Attempt+1（新任务；旧 Attempt 保持 failed） -->
          <button
            v-if="canRetry"
            type="button"
            class="shrink-0 rounded-md px-1.5 py-1 text-[11px] text-accent transition-colors hover:bg-accent/10"
            title="创建新 Attempt 重试"
            data-testid="session-retry-attempt"
            @click="emit('retry')"
          >
            重试
          </button>

          <!-- 当前状态：裸圆点；点开是这个任务的状态详情（浮层本体挂在 header 上，见后） -->
          <div class="shrink-0">
            <button
              class="grid h-7 w-7 place-items-center rounded-md text-muted transition-colors hover:bg-elevated hover:text-text"
              :class="task.status === 'waiting_input' ? 'bg-warning/5' : ''"
              :aria-label="`任务状态：${statusLabel}`"
              :aria-expanded="openPopover === 'status'"
              aria-haspopup="dialog"
              data-testid="session-status"
              title="任务状态"
              @click.stop="togglePopover('status')"
            >
              <span class="block h-2 w-2 rounded-full" :class="[statusDotClass, statusDotRing]" />
            </button>
          </div>

          <!-- 其他任务：描边圆 + 堆叠图标 + 数量；有待决策时转警告色（顶栏待办计数） -->
          <button
            v-if="otherCount"
            class="relative flex h-7 w-7 shrink-0 items-center justify-center gap-0.5 rounded-full border transition-colors"
            :class="
              waitingElsewhere
                ? 'border-warning/50 bg-warning/10 text-warning hover:border-warning hover:bg-warning/15'
                : 'border-border bg-surface-subtle text-muted hover:border-border-strong hover:bg-elevated hover:text-text'
            "
            :aria-label="
              waitingElsewhere
                ? `其他运行中任务（${otherCount} 个，其中 ${waitingElsewhere} 项待决策）`
                : `其他运行中任务（${otherCount} 个）`
            "
            :aria-expanded="openPopover === 'tasks'"
            aria-haspopup="dialog"
            data-testid="session-tasks"
            :title="waitingElsewhere ? `其他任务 · ${waitingElsewhere} 项待决策` : '其他运行中任务'"
            @click.stop="togglePopover('tasks')"
          >
            <svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <rect x="4" y="5" width="16" height="4" rx="1.5" />
              <rect x="6" y="11" width="12" height="4" rx="1.5" />
              <rect x="8" y="17" width="8" height="4" rx="1.5" />
            </svg>
            <span class="text-[8px] font-bold tabular-nums" data-testid="session-tasks-count">{{ otherCountLabel }}</span>
            <span
              v-if="waitingElsewhere"
              class="absolute -right-0.5 -top-0.5 flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-warning px-0.5 text-[8px] font-bold leading-none text-white"
              data-testid="session-pending-count"
            >{{ waitingElsewhere > 99 ? '99+' : waitingElsewhere }}</span>
          </button>

          <!-- 新建任务：accent 实心圆 + 加号（从底栏上移） -->
          <button
            type="button"
            class="grid h-7 w-7 shrink-0 place-items-center rounded-full bg-accent text-white shadow-sm transition-opacity hover:opacity-90 active:scale-95"
            :title="newTaskTitle"
            :aria-label="newTaskTitle"
            data-testid="session-new-task"
            @click="goNewTask"
          >
            <svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" aria-hidden="true">
              <path d="M12 5v14M5 12h14" />
            </svg>
          </button>

          <!-- 变更反馈：方形面板图标（无文字、无 +/-），与实心圆新建区分 -->
          <button
            type="button"
            class="grid h-7 w-7 shrink-0 place-items-center rounded-md border transition-colors"
            :class="
              feedbackActive
                ? 'border-accent/40 bg-accent/10 text-accent'
                : 'border-border bg-surface-subtle text-muted hover:border-border-strong hover:bg-elevated hover:text-text'
            "
            :aria-pressed="feedbackActive"
            aria-label="变更反馈"
            title="变更反馈"
            data-testid="session-feedback"
            @click="emit('feedback')"
          >
            <svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <rect x="3.5" y="4.5" width="17" height="15" rx="2.5" />
              <path d="M14.5 4.5v15" />
              <path d="M16.2 8.5h2.4M16.2 12h2.4" />
            </svg>
          </button>
        </template>

        <!-- ── 桌面 / 平板：原头部（状态徽章 + 反馈/删除） ───────────────────
             状态与操作分成两组：状态是你正在看的「事实」，按钮是「动作」。
             中间一像素竖线只是分组，不加粗、不抢标题的层级。 -->
        <template v-else>
          <div class="flex shrink-0 items-center gap-2">
            <StatusBadge :status="task.status" />
            <span class="h-4 w-px shrink-0 bg-border" aria-hidden="true" />
            <Button
              v-if="canRetry"
              variant="ghost"
              size="sm"
              title="创建新 Attempt 重试"
              data-testid="session-retry-attempt"
              @click="emit('retry')"
            >
              重试
            </Button>
            <Button
              v-if="canDowngradeRetry"
              variant="ghost"
              size="sm"
              title="降级为无沙箱并创建新 Attempt（需确认）"
              data-testid="session-downgrade-retry"
              @click="emit('downgrade')"
            >
              无沙箱重试
            </Button>
            <Button v-if="showFeedback" variant="ghost" size="sm" title="变更反馈" @click="emit('feedback')">反馈</Button>
            <Button
              v-if="canPromote"
              variant="ghost"
              size="sm"
              title="升格为需求"
              data-testid="session-promote"
              @click="emit('promote')"
            >
              升格
            </Button>
            <Button variant="ghost" size="sm" title="删除任务" @click="emit('remove')">删除</Button>
          </div>
        </template>
      </div>

      <!-- 移动端不再有 agent 行：agent 已下移到输入条（见 InterveneInput #lead） -->

      <!-- 元信息行：移动端只在有 error 时出现；桌面展示 #id / agent / 项目 / 时间 / 用量。
           桌面这一行**两端有落点**：身份线索靠左，用量贴右 —— 否则在 1440/1920 宽的
           详情页上，整行信息挤在标题下方一小段、右侧留出大片空白（实测的观感就是
           "元信息和标题各说各话"）。用量与左侧信息之间用一条极弱竖线分组。 -->
      <div v-if="!compact || task.error" class="mt-1 flex min-w-0 items-center gap-2 pl-8 text-xs text-muted">
        <template v-if="!compact">
          <div class="flex min-w-0 flex-1 items-center gap-1.5" data-testid="session-meta">
            <span
              class="shrink-0 font-mono text-[11px] text-text-tertiary"
              :title="`任务 ID：${task.id}`"
            >#{{ shortId(task.id) }}</span>
            <span
              v-if="task.attempt && task.attempt > 1"
              class="shrink-0 rounded-[var(--radius-xs)] border border-border/70 bg-surface px-1 py-0.5 text-[10px] font-medium text-text-secondary"
              :title="`逻辑任务：${task.logicalTaskId || task.id}`"
              data-testid="session-attempt"
            >Attempt {{ task.attempt }}</span>
            <span
              v-if="noSandbox"
              class="shrink-0 rounded-[var(--radius-xs)] border border-warning/40 bg-warning/10 px-1 py-0.5 text-[10px] font-medium text-warning"
              title="未隔离：该任务在无沙箱模式下运行"
              data-testid="session-no-sandbox"
            >无沙箱</span>
            <span
              v-if="sandbox && sandboxLayoutLabel"
              class="shrink-0 rounded-[var(--radius-xs)] border border-border/70 bg-surface px-1 py-0.5 text-[10px] font-medium text-text-secondary"
              :title="`任务执行沙箱布局：${sandboxLayoutLabel}`"
              data-testid="session-sandbox-layout"
            >{{ sandboxLayoutLabel }}</span>
            <span
              v-if="sandboxFailureLabel"
              class="shrink-0 text-[10px] font-medium text-error"
              :title="`错误码：${failureCodeOf(task) || '未知'}`"
              data-testid="session-sandbox-failure"
            >{{ sandboxFailureLabel }}</span>
            <span class="shrink-0 text-[10px] text-text-tertiary/50" aria-hidden="true">·</span>
            <!-- agent：本任务跑在哪个 agent 上（与项目名同级、同一行）。
                 放在项目名**之前**：换了 agent 往往比换了项目更能解释"行为为什么不一样"。 -->
            <span
              v-if="agentLabel"
              class="inline-flex shrink-0 items-center gap-1 rounded-[var(--radius-xs)] border border-border/70 bg-surface px-1.5 py-0.5 text-[10.5px] font-medium text-text-secondary"
              :title="agentTitle"
              data-testid="session-agent"
            >
              <span
                class="grid h-3 w-3 place-items-center rounded-[2px] bg-accent/10 text-[7px] font-bold text-accent"
                aria-hidden="true"
              >{{ agentInitial }}</span>
              {{ agentLabel }}
            </span>
            <span v-if="agentLabel" class="shrink-0 text-[10px] text-text-tertiary/50" aria-hidden="true">·</span>
            <span class="min-w-0 truncate" :title="task.projectPath">{{ task.project }}</span>
            <span class="shrink-0 text-[10px] text-text-tertiary/50" aria-hidden="true">·</span>
            <span class="shrink-0 tabular-nums">{{ timeAgo(task.updatedAt || task.createdAt) }}前</span>
          </div>
          <!-- 桌面：用量贴右，与左侧身份信息形成一条完整的信息带 -->
          <UsageBadge
            v-if="task.usage"
            :usage="task.usage"
            class="ml-auto shrink-0 border-l border-border/70 pl-3"
          />
        </template>
        <span
          v-if="task.error"
          class="min-w-0 flex-1 truncate text-error md:max-w-[42%] md:flex-none"
          :title="task.error"
        >{{ task.error }}</span>
      </div>
    </ContentColumn>

    <!-- 状态详情：同样**挂在 header 上、右对齐**（与下面的「其他任务」下拉同一条判据）。
         ⚠️ 不要改回挂在 28px 触发按钮上做 `left-1/2 -translate-x-1/2` 居中：
         「其他任务」按钮在 otherCount === 0 时**不渲染**（见上面那个 v-if），
         状态点于是成了右簇最左的那个，面板中心 = 按钮中心 ⇒ 面板右缘越出视口。
         375 宽实测：面板 [173, 397] vs 视口 375 —— 右缘 22px 被外层 overflow-hidden 裁掉，
         右对齐的「Agent / 项目」值只剩开头几个字（用户反馈的「点状态展示不全」就是它，
         截图里 dsh→d、pieqi→pie）。
         现在面板右缘固定对齐 header 的 12px 内边距，任何宽度都不会越界；
         max-w 兜住极窄屏（< 248px），宽度不足时先缩面板而不是让它被裁。 -->
    <SessionStatusPopover
      v-if="compact && openPopover === 'status'"
      :task="task"
      :agent-label="agentLabel"
      :agent-title="agentTitle"
    />

    <!-- 其他任务下拉：挂在 header 上、右对齐（不是挂在 28px 的按钮上，
         否则 320 宽时 300px 的面板会从左边溢出）。只有 compact 才有。 -->
    <SessionOtherTasksPopover
      v-if="compact && openPopover === 'tasks'"
      :tasks="visibleOtherTasks"
      :count="otherCount"
      @close="closePopovers"
      @select="goTask"
      @all="goAllTasks"
    />
  </header>
</template>
