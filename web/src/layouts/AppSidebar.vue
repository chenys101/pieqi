<script setup lang="ts">
// 共享侧边栏：PC 常驻（移动端已被底栏替代，见 MobileLayout）。
// 结构：
//   顶部：品牌 / 仪表盘 / 审批 / 新建任务
//   中部：「任务列表」分组（默认展开）→ 项目（默认收起）→ 任务
//   底部：设置（行尾带连接状态）
//
// 折叠状态**不在这里**，在 stores/taskTree —— 移动端任务浏览器页与侧栏
// 共用同一份，否则用户在两个容器里要各展开一次同样的项目（SPEC §6.1.1）。
// 「加载更多」的展开态同理，共用一份：在一处摊开、切到另一处仍是摊开的。
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useWebSocket } from '@/composables/useWebSocket'
import { useSessionStore } from '@/stores/session'
import { useSidebarStore } from '@/stores/sidebar'
import { useTaskStore } from '@/stores/task'
import { useTaskTreeStore } from '@/stores/taskTree'
import { useApprovalStore } from '@/stores/approval'
import { useRequirementStore } from '@/stores/requirement'
import { useNotificationStore } from '@/stores/notification'
import type { Task, TaskGroup } from '@/types/task'
import { TASKS_PER_PROJECT } from '@/features/task'
import { STATUS_DOT } from '@/utils/format'

const route = useRoute()
const router = useRouter()
const { connection } = useWebSocket()
const sessionStore = useSessionStore()
const sidebar = useSidebarStore()
const taskStore = useTaskStore()
const tree = useTaskTreeStore()
const approvalStore = useApprovalStore()
const requirementStore = useRequirementStore()
const notify = useNotificationStore()

/** 全局待决策条数（侧栏「仪表盘」角标；与 BottomNav 首页圆点同源 approvalStore.pending） */
const pendingCount = computed(() => approvalStore.pending.length)
const pendingCountLabel = computed(() => (pendingCount.value > 99 ? '99+' : String(pendingCount.value)))

/** 当前会话 id（/sessions/:id），用于自动展开所在项目 */
const currentSessionId = computed(() => route.path.match(/^\/sessions\/([^/]+)/)?.[1] ?? null)

/**
 * 当前正在看的任务（**仅详情页**有值）。
 *
 * 取 `route.params.id` 而不是复用上面的路径正则：生产里带 `:id` 的真实路由
 * 只有详情页（`/tasks/:id`、`/session/:id` 都是重定向别名），而 e2e 夹具的整页
 * 详情是 `/__e2e/detail/:id/sessionpage` —— 两条路径共用"id 在路由参数里"这个事实。
 * 判据写成"有没有 id 参数"，用例才测得到真实接线，而不是在夹具里另铺一条生产
 * 不存在的判断。
 */
const currentTask = computed(() => {
  const id = route.params.id
  return typeof id === 'string' && id ? taskStore.byId(id) : undefined
})

/**
 * 「＋ 新建任务」的落点：**在详情页上时带上当前任务的项目**。
 *
 * 用户 2026-10-29 反馈：从某个任务的详情页点「新建任务」，默认项目却落回设置里的
 * 默认工作目录（`C:\Users\…\.pieqi\workspace`），而不是这个任务所在的项目。
 *
 * 成因不在新建页：移动端的详情页头部那枚「新建任务」会带 `?project=`（见
 * SessionHeader 的 newTaskHref），但**桌面/平板的详情页没有那枚按钮** ——
 * 2026-10-23 定的是"侧栏已有「＋ 新建任务」，同一件事不给两个入口"。
 * 而侧栏这枚是无上下文的 `/tasks/new`，于是桌面上这条链路必然丢掉项目。
 *
 * 修法就放在这枚既有入口上（而不是再加一个头部按钮）：**操作发生在哪个任务的
 * 上下文里，就带上那个任务的项目**。判据只看"当前路由是不是某个任务详情"，
 * 与默认目录、最近项目都无关 —— 那两者是"没有上下文时"的兜底。
 * 取不到任务（冷启动深链、列表还没到）时不带参，退回默认目录，与从前一致：
 * 宁可让默认值生效，也不要给出一个错的预选。
 */
const newTaskTarget = computed(() => {
  const p = (currentTask.value?.projectPath || '').trim()
  return p ? { path: '/tasks/new', query: { project: p } } : '/tasks/new'
})

/**
 * 新建需求：与新建任务同一项目上下文（双入口，ADR-0021）。
 *
 * 详情页有两种：任务详情（/sessions/:id）取 taskStore 里那条任务的项目，
 * 需求详情（/requirements/:id）取 requirementStore 里当前需求的项目路径。
 * 后者必须按路由 id 核对 store 的 current —— 从需求 A 切到 B 的加载间隙里
 * store 可能还是 A，不核对就会把 A 的项目带给 B。
 */
const currentRequirementProject = computed(() => {
  const id = route.params.id
  if (typeof id !== 'string' || !id || !route.path.startsWith('/requirements/')) return ''
  const r = requirementStore.current
  return (r?.id === id ? r.project_path : '').trim()
})

const newRequirementTarget = computed(() => {
  const p = route.path.startsWith('/requirements/')
    ? currentRequirementProject.value
    : (currentTask.value?.projectPath || '').trim()
  return p ? { path: '/requirements/new', query: { project: p } } : '/requirements/new'
})

/** 悬停说明：带上项目名，让"这一下会落在哪"在点之前就可读 */
const newTaskTitle = computed(() => {
  const name = currentTask.value?.project || currentTask.value?.projectPath
  return name ? `在「${name}」新建任务` : '新建任务'
})

/** 项目是否展开：手动操作优先；默认收起，仅当前会话所在项目自动展开 */
function isProjectOpen(g: TaskGroup): boolean {
  if (tree.openProjects[g.key] !== undefined) return tree.openProjects[g.key]
  return !!currentSessionId.value && g.tasks.some((t) => t.id === currentSessionId.value)
}

/**
 * 该项目展开后实际渲染的任务：默认最近 TASKS_PER_PROJECT 个，
 * 点过「加载更多」才全摊开。
 *
 * **当前正在看的那个会话必须在窗口里**，否则会出现一个荒诞场景：
 * 侧栏自动展开了这个项目（因为路由就在它下面），但那条任务被截断到
 * 「加载更多」后面 —— 用户看不见自己在哪一项。把当前项换进来
 * （挤掉窗口里最后一个），保证"当前项永远可见"。
 */
function visibleTasks(g: TaskGroup): Task[] {
  if (tree.isProjectExpanded(g.key)) return g.tasks
  const head = g.tasks.slice(0, TASKS_PER_PROJECT)
  const cur = currentSessionId.value
  if (!cur || head.some((t) => t.id === cur)) return head
  const active = g.tasks.find((t) => t.id === cur)
  return active ? [...head.slice(0, TASKS_PER_PROJECT - 1), active] : head
}

/** 被「加载更多」收起来的条数（当前项被换进来时它已不在隐藏区，故按 id 实测） */
function hiddenCount(g: TaskGroup): number {
  if (tree.isProjectExpanded(g.key)) return 0
  const shown = new Set(visibleTasks(g).map((t) => t.id))
  return g.tasks.reduce((n, t) => (shown.has(t.id) ? n : n + 1), 0)
}

const totalTasks = computed(() => taskStore.groupsByProject.reduce((n, g) => n + g.tasks.length, 0))

// ---------- 删除任务：内联确认（不用原生 confirm()，SPEC 已禁） ----------
// 240px 的侧栏放不下一排按钮，所以做成"点 × 后在行下方长出一条确认条"。
// 原生 confirm 的问题不只是丑：它是**模态**的，会盖住上下文，
// 而这个操作恰恰需要用户看着那一行来确认删的是不是它。
const pendingDelete = ref('')

async function doDelete(id: string) {
  pendingDelete.value = ''
  try {
    await taskStore.deleteTask(id)
  } catch (err) {
    notify.error(err instanceof Error ? err.message : '删除失败')
  }
}
</script>

<template>
  <!-- 收起用宽度动画而不是 v-if：树的展开/滚动位置得以保留；
       pointer-events-none 避免宽度归零后仍挡住主区点击。 -->
  <aside
    class="h-full shrink-0 overflow-hidden border-r border-border bg-surface transition-[width,opacity,border-color] duration-200 ease-out"
    :class="sidebar.collapsed ? 'w-0 border-transparent opacity-0 pointer-events-none' : 'w-64 opacity-100'"
    :aria-hidden="sidebar.collapsed"
    data-testid="app-sidebar"
  >
    <!-- 内层固定 256px：外层收起时只裁切，不重排树内容 -->
    <div class="flex h-full w-64 flex-col">
    <!-- 顶部：品牌 + 收起 + 主导航 + 新建任务 -->
    <div class="shrink-0 px-3 pb-2 pt-4">
      <div class="flex items-center gap-1 px-2 pb-3">
        <div class="min-w-0 flex-1 truncate text-base font-bold tracking-tight">🥧 Pieqi</div>
        <button
          type="button"
          class="grid h-7 w-7 shrink-0 place-items-center rounded-md text-muted transition-colors hover:bg-elevated hover:text-text"
          title="收起侧栏"
          aria-label="收起侧栏"
          data-testid="sidebar-collapse"
          @click="sidebar.collapse()"
        >
          <svg viewBox="0 0 24 24" class="h-4 w-4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M15 6l-6 6 6 6" />
            <path d="M4 4v16" />
          </svg>
        </button>
      </div>
      <nav class="space-y-0.5">
        <RouterLink
          to="/dashboard"
          class="flex items-center justify-between gap-2 rounded-lg px-3 py-2 text-sm transition-colors"
          :class="route.path.startsWith('/dashboard') ? 'bg-elevated font-medium text-text' : 'text-muted hover:bg-elevated/60 hover:text-text'"
          data-testid="sidebar-dashboard"
          :aria-label="pendingCount ? `仪表盘（${pendingCount} 项待决策）` : '仪表盘'"
        >
          <span>仪表盘</span>
          <!-- 待办计数（ac2）：非当前会话时也能看见有审批在等；点进仪表盘就是待审批组。
               不另开「审批」导航项 —— SPEC §2.1 仍是仪表盘承接行动面。 -->
          <span
            v-if="pendingCount"
            class="inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-full bg-warning px-1.5 text-[11px] font-semibold tabular-nums text-white"
            data-testid="sidebar-pending-count"
          >{{ pendingCountLabel }}</span>
        </RouterLink>
        <RouterLink
          to="/requirements"
          class="block rounded-lg px-3 py-2 text-sm transition-colors"
          :class="route.path.startsWith('/requirements') ? 'bg-elevated font-medium text-text' : 'text-muted hover:bg-elevated/60 hover:text-text'"
          data-testid="sidebar-requirements"
        >
          需求
        </RouterLink>
        <RouterLink
          to="/employees"
          class="block rounded-lg px-3 py-2 text-sm transition-colors"
          :class="route.path.startsWith('/employees') ? 'bg-elevated font-medium text-text' : 'text-muted hover:bg-elevated/60 hover:text-text'"
          data-testid="sidebar-employees"
        >
          员工
        </RouterLink>
      </nav>
      <!-- 落点见 newTaskTarget：在详情页上时带上该任务的项目（桌面/平板没有头部的
           那枚「新建任务」，这枚就是它们唯一的入口，所以上下文必须由它承接）。 -->
      <button
        class="mt-2 w-full rounded-lg bg-accent px-3 py-2 text-sm font-medium text-white transition-opacity hover:opacity-90"
        :title="newTaskTitle"
        data-testid="sidebar-new-task"
        @click="router.push(newTaskTarget)"
      >
        ＋ 新建任务
      </button>
      <button
        class="mt-1 w-full rounded-lg border border-border px-3 py-1.5 text-xs text-muted transition-colors hover:bg-elevated/60 hover:text-text"
        title="长路径：多票拆分与验收"
        data-testid="sidebar-new-requirement"
        @click="router.push(newRequirementTarget)"
      >
        新建需求
      </button>
    </div>

    <!-- 中部：任务列表分组（默认展开）→ 项目（默认收起）→ 任务 -->
    <nav class="min-h-0 flex-1 overflow-y-auto px-3 py-2">
      <!-- 分组头：点它整体折叠 / 展开。**不带 data-nav** ——
           它不是导航目标，只是树的开关（否则高亮会落到一个不可达的页面上）。 -->
      <button
        class="flex w-full items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-xs font-semibold text-text-secondary transition-colors hover:bg-elevated/60 hover:text-text"
        :aria-expanded="tree.groupOpen"
        @click="tree.toggleGroup()"
      >
        <svg
          viewBox="0 0 24 24"
          class="h-3 w-3 shrink-0 transition-transform"
          :class="tree.groupOpen ? 'rotate-90' : ''"
          fill="none"
          stroke="currentColor"
          stroke-width="2.5"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M9 6l6 6-6 6" />
        </svg>
        任务列表
        <span class="ml-auto shrink-0 tabular-nums font-normal opacity-60">{{ totalTasks }}</span>
      </button>

      <div v-if="tree.groupOpen" class="mt-0.5">
        <section v-for="g in taskStore.groupsByProject" :key="g.key" class="mb-0.5">
          <button
            class="flex w-full items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-xs font-medium text-muted transition-colors hover:bg-elevated/60 hover:text-text"
            :title="g.projectPath"
            :aria-expanded="isProjectOpen(g)"
            @click="tree.toggleProject(g.key)"
          >
            <svg
              viewBox="0 0 24 24"
              class="h-3 w-3 shrink-0 transition-transform"
              :class="isProjectOpen(g) ? 'rotate-90' : ''"
              fill="none"
              stroke="currentColor"
              stroke-width="2.5"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M9 6l6 6-6 6" />
            </svg>
            <span class="truncate">{{ g.projectId || g.projectPath }}</span>
            <span class="ml-auto shrink-0 tabular-nums opacity-70">{{ g.tasks.length }}</span>
          </button>

          <div v-if="isProjectOpen(g)">
            <div v-for="t in visibleTasks(g)" :key="t.id" class="group/task relative">
              <RouterLink
                :to="`/sessions/${t.id}`"
                class="flex items-center gap-2 rounded-lg py-1.5 pl-5 pr-6 text-sm transition-colors"
                :class="route.path === `/sessions/${t.id}` ? 'bg-elevated font-medium text-text' : 'text-text/80 hover:bg-elevated/60 hover:text-text'"
                :title="t.prompt"
              >
                <span class="h-1.5 w-1.5 shrink-0 rounded-full" :class="STATUS_DOT[t.status]" />
                <!-- 只放名称，不放时间 / 改动量：240px 侧栏减去缩进只剩约 168px，
                     再插一个时间列会把 80% 的任务名截断（实测见 SPEC §6.1.2）。
                     一般化规则：容器宽度不足时先砍元数据，别砍主标签。 -->
                <span class="truncate">{{ t.title }}</span>
              </RouterLink>
              <button
                v-if="pendingDelete !== t.id"
                class="absolute right-1 top-1/2 hidden -translate-y-1/2 rounded px-1 text-xs leading-none text-muted transition-colors hover:bg-error/15 hover:text-error group-hover/task:block"
                title="删除任务"
                aria-label="删除任务"
                @click="pendingDelete = t.id"
              >
                ×
              </button>
              <!-- 内联确认条：长在这一行下面，用户看着那一行确认删的是不是它 -->
              <div
                v-if="pendingDelete === t.id"
                class="my-0.5 flex items-center gap-1.5 rounded-md border border-error/40 bg-error/5 px-2 py-1"
              >
                <span class="min-w-0 flex-1 truncate text-[11px] text-error">删除「{{ t.title }}」？</span>
                <button
                  class="shrink-0 rounded px-1 text-[11px] font-medium text-error hover:bg-error/15"
                  @click="doDelete(t.id)"
                >
                  删除
                </button>
                <button
                  class="shrink-0 rounded px-1 text-[11px] text-muted hover:bg-elevated"
                  @click="pendingDelete = ''"
                >
                  取消
                </button>
              </div>
            </div>
            <!-- 「加载更多」：240px 里只放得下一行小字，所以不放图标也不写
                 "还有 N 个"以外的字 —— 数量本身就是他决定点不点的判据。 -->
            <button
              v-if="hiddenCount(g)"
              class="w-full rounded-lg py-1.5 pl-5 text-left text-[11px] font-medium text-accent transition-colors hover:bg-elevated/60"
              :data-testid="`sidebar-more-${g.key}`"
              @click="tree.expandProject(g.key)"
            >
              加载更多（还有 {{ hiddenCount(g) }} 个）
            </button>
          </div>
        </section>
        <div v-if="!taskStore.groupsByProject.length" class="px-2 py-4 text-xs text-muted">
          暂无任务 — 点击「新建任务」开始
        </div>
      </div>
    </nav>

    <!-- 底部：设置（状态是这一项的**行尾元数据**）。
         曾经是"设置"与"连接状态"两行，其中连接状态只是条死信息 ——
         合成一项后，它顺着点进去就是连接的详情与重连：一条死信息变成了入口。 -->
    <div class="shrink-0 border-t border-border px-3 py-3">
      <RouterLink
        to="/settings"
        class="flex items-center gap-2 rounded-lg px-3 py-2 text-sm transition-colors"
        :class="route.path.startsWith('/settings') ? 'bg-elevated font-medium text-text' : 'text-muted hover:bg-elevated/60 hover:text-text'"
      >
        ⚙ 设置
        <span
          class="ml-auto flex shrink-0 items-center gap-1.5 text-[11px]"
          :class="connection === 'connected' ? 'text-success' : connection === 'initial' ? 'text-muted' : 'text-warning'"
        >
          <span class="status-breathe h-1.5 w-1.5 rounded-full bg-current" />
          {{ connection === 'connected' ? '连接正常' : sessionStore.connectionLabel }}
        </span>
      </RouterLink>
    </div>
    </div>
  </aside>
</template>
