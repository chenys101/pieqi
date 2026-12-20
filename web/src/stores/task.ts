// Task Store（方案 §10.1）：任务元数据的唯一可信源。
// 只管 State / Derived / Actions；API 一律走 services 层。

import { defineStore } from 'pinia'
import type { Task, TaskGroup, TaskStatus, TaskUsage } from '@/types/task'
import { isTerminalStatus } from '@/types/task'
import * as api from '@/services/api/tasks'
import type { ImagePayload } from '@/services/api/tasks'
import { adaptTask } from '@/services/api/client'
import { groupKey } from '@/utils/format'
import { timestamp } from '@/utils/date'

export const useTaskStore = defineStore('task', {
  state: () => ({
    tasks: [] as Task[],
    loading: false,
    /**
     * 首屏列表是否**已到**（HTTP 拉完，或收到 WS 快照）。
     * 与 loading 互补：loading 只说"正在拉"，loaded 说"空数组是真的空"——
     * 新建任务页要靠它区分「还没有历史项目」和「项目还没到」，
     * 否则冷启动（移动端首屏尤其明显）会把后者误判成前者。
     */
    loaded: false,
    error: null as string | null,
    /**
     * 进行中的单任务刷新（taskId → Promise），供 refreshTask 合并并发请求。
     * 非响应式包装：Pinia 对 state 里的 Map 也会做响应式代理，这里**不需要**它参与渲染，
     * 但也不需要特殊处理 —— 代价只是多一层 proxy，收益是并发天然收敛。
     */
    refreshing: new Map<string, Promise<Task>>(),
  }),

  getters: {
    byId(state) {
      return (id: string): Task | undefined => state.tasks.find((t) => t.id === id)
    },
    runningTasks: (s) => s.tasks.filter((t) => t.status === 'running' || t.status === 'pending'),
    waitingTasks: (s) => s.tasks.filter((t) => t.status === 'waiting_input'),
    failedTasks: (s) => s.tasks.filter((t) => t.status === 'failed'),
    /** 需要关注：需决策 + 失败 */
    needsAttention(): Task[] {
      return [...this.waitingTasks, ...this.failedTasks]
    },
    counts(): Record<TaskStatus, number> {
      const c = { pending: 0, running: 0, waiting_input: 0, completed: 0, failed: 0, cancelled: 0 } as Record<TaskStatus, number>
      for (const t of this.tasks) c[t.status]++
      return c
    },
    /**
     * 项目分组（路径归一；组内按活跃时间倒序；含活跃任务的组排前）。
     *
     * ⚠️ 组与组之间**保持"首见顺序"**（即 `tasks` 里的位置）—— 这里刻意**不**
     * 重排成"最近活跃的项目在前"。分组页上用户正看着某个项目，底下它因为
     * 别处的一个任务被续问而整体跳走，是比"顺序不够新"更糟的体验；
     * `upsertTask` 现在会把刚被续问的任务提到最前，那个项目自然也随之前移。
     */
    groupsByProject(state): TaskGroup[] {
      const m = new Map<string, TaskGroup>()
      for (const t of state.tasks) {
        const key = groupKey(t.projectPath)
        let g = m.get(key)
        if (!g) {
          g = {
            key,
            projectId: t.project,
            projectPath: t.projectPath,
            tasks: [],
            counts: { pending: 0, running: 0, waiting_input: 0, completed: 0, failed: 0, cancelled: 0 } as Record<TaskStatus, number>,
          }
          m.set(key, g)
        }
        g.tasks.push(t)
        g.counts[t.status]++
      }
      const groups = [...m.values()]
      for (const g of groups) g.tasks.sort((a, b) => timestamp(b.updatedAt) - timestamp(a.updatedAt))
      // 活跃组（running/waiting_input）排前，其余保持首见顺序
      return groups.sort((a, b) => {
        const aActive = a.counts.running + a.counts.waiting_input + a.counts.pending
        const bActive = b.counts.running + b.counts.waiting_input + b.counts.pending
        return bActive - aActive
      })
    },
    /** 新建任务的项目候选：最近使用倒序 */
    recentProjects(state): { projectId: string; projectPath: string }[] {
      const m = new Map<string, { projectId: string; projectPath: string; lastUsed: number }>()
      for (const t of state.tasks) {
        if (!t.projectPath) continue
        const key = groupKey(t.projectPath)
        const ts = timestamp(t.updatedAt) || timestamp(t.createdAt)
        const e = m.get(key)
        if (!e) m.set(key, { projectId: t.project, projectPath: t.projectPath, lastUsed: ts })
        else if (ts > e.lastUsed) e.lastUsed = ts
      }
      return [...m.values()].sort((a, b) => b.lastUsed - a.lastUsed)
    },
  },

  actions: {
    /** 首屏 / 手动刷新：HTTP 拉全量 */
    async loadTasks() {
      this.loading = true
      this.error = null
      try {
        const { tasks } = await api.getTasks()
        this.tasks = tasks
      } catch (err) {
        this.error = err instanceof Error ? err.message : String(err)
      } finally {
        this.loading = false
        // 失败也算"到了"：拿不到项目时新建任务页要落到自定义路径，而不是空下拉框干等
        this.loaded = true
      }
    },

    /**
     * WS snapshot：把服务端的轻量视图并进本地列表。
     *
     * **不再是整表替换**（2026-10-23 改）。两条理由，都对应真实故障：
     *
     *  1. 轻量视图是**残缺的**副本：后端 `model.NewTaskSummary` 显式裁掉了
     *     `Baseline` / `Output`（判据见该类型的说明），而详情页拉到的完整 DTO
     *     里这两样都在（`output` 是"旧任务无事件"时的兜底正文，反馈面板要读 `baseline`）。
     *     整表替换 = 用一份被裁剪的数据覆盖掉更完整的那份 —— 症状是"读着读着详情页
     *     只剩一行标题"。同一个任务在本地只能有一份，且必须是更完整的那份。
     *  2. 快照是**周期性**的：断线重连、订阅缓冲溢出都会补发（见 api/ws.go 的 dropped
     *     标记）。每次都用残缺副本盖一遍，等于把所有本地细节都变成"等下次重连才恢复"。
     *
     * 合并口径：
     *   - 后端**权威**的元数据（状态/时间/error/用量/决策…）一律以新载荷为准，
     *     `undefined` 也是答案（例如 output 被续问清空）—— 不能保留旧值；
     *   - 事件流**不属于**这个视图（它由 sessionStore 持有），这里本来就没有它，
     *     所以合并不会碰到时间线。
     *
     * 快照里消失的任务（服务端已删）仍然从列表里移除：列表的成员资格以服务端为准。
     */
    applySnapshot(tasks: Task[]) {
      const prev = new Map(this.tasks.map((t) => [t.id, t]))
      this.tasks = tasks.map((t) => {
        const old = prev.get(t.id)
        // 注意 output 的语义：完整 DTO 里空串也被 omitempty 省掉，
        // 所以"有值就用新值、没值就清掉"这条对两者都成立。
        return old ? { ...old, ...t } : t
      })
      this.loaded = true
    },

    /**
     * WS task_created / task_updated：不存在则插入，存在则替换。
     *
     * **活跃任务（pending / running / waiting_input）一律提到最前**。
     * 判据是「它还需要人参与」：续问之后用户就在这个会话里等输出，
     * 侧栏树 / 任务页 / 选择器里它却排在更新时间更晚的已完结任务后面 ——
     * 补一句「继续」然后要在列表里找自己，是不必要的负担。
     *
     * 状态进终态（completed 等）**不**前移：终态是"这件事结束了"，
     * 不该把它顶到用户眼前抢位置；它仍留在原处，顺序由组内的 updatedAt 排序负责。
     *
     * ⚠️ 只是把数组这一项挪到头部，数组本身的顺序**不是**"最近更新"的真相源：
     * 列表按 field 派生（groupsByProject / recentProjects 都按 updatedAt 排），
     * 这里的前移只影响"没有其它排序口径、直接按首见顺序渲染"的地方
     * （项目分组的组间顺序、`GET /api/tasks` 返回的项目顺序）。
     */
    upsertTask(task: Task) {
      const i = this.tasks.findIndex((t) => t.id === task.id)
      if (i >= 0) this.tasks[i] = task
      else this.tasks.push(task)
      this.promoteActive(task)
    },

    /**
     * 把仍有用户参与的任务挪到 `tasks` 头部（已是头部则不动，避免无谓响应式触发）。
     *
     * 公开成 action 是因为 createTask 走的是同一份列表：新建的任务不在
     * `upsertTask` 之外还有第二条入口，但确认时 `tasks[0]` 应是它 —— 见 task.spec。
     */
    promoteActive(task: Task) {
      if (!['pending', 'running', 'waiting_input'].includes(task.status)) return
      const i = this.tasks.findIndex((t) => t.id === task.id)
      if (i <= 0) return
      const [t] = this.tasks.splice(i, 1)
      this.tasks.unshift(t)
    },

    removeTask(id: string) {
      this.tasks = this.tasks.filter((t) => t.id !== id)
    },

    /** 创建任务：本地立即 upsert + 返回完整 DTO（含预置 user 事件）。
     *  agent 为 agent 业务名（claude / qoder）；省略 = 后端默认（Claude Code）。
     *  model 为模型选择值（不透明串，见 GET /api/agents/{agent}/models）；省略 = agent 默认。
     *  images 为随首轮 prompt 一起发出的图片（纯 base64，见 imageAttach.ts）；
     *  省略/空数组 = 纯文本（与不带图完全一致，不是降级）。
     *  opts 为显式运行环境选择；省略 = 用户未触碰，后端走默认。 */
    async createTask(
      projectPath: string,
      prompt: string,
      agent?: string,
      model?: string,
      images?: ImagePayload[],
      mode?: string,
      opts?: import('@/services/api/tasks').CreateTaskOptions,
    ): Promise<Task> {
      const dto = await api.createTask(projectPath, prompt, agent, model, images, mode, opts)
      const task = adaptTask(dto)
      this.upsertTask(task)
      return task
    },

    /** failed → 创建 Attempt+1（新任务），成功后 upsert 返回的新任务 */
    async createNextAttempt(
      id: string,
      opts?: import('@/services/api/tasks').CreateAttemptPayload,
    ): Promise<Task> {
      const res = await api.createNextAttempt(id, opts)
      const task = adaptTask(res.task)
      this.upsertTask(task)
      return task
    },

    /** planned → 启动：可选补写 agent/model；成功后 upsert 返回的任务 */
    async startPlannedTask(id: string, opts?: { agent?: string; model?: string }): Promise<Task> {
      const task = await api.startPlannedTask(id, opts)
      this.upsertTask(task)
      return task
    },

    /** planned 开工前改 Agent/模型（不启动） */
    async setPlannedConfig(id: string, opts: { agent?: string; model?: string }): Promise<Task> {
      const task = await api.setPlannedConfig(id, opts)
      this.upsertTask(task)
      return task
    },

    async cancelTask(id: string) {
      await api.cancelTask(id)
    },

    async deleteTask(id: string) {
      await api.deleteTask(id)
      this.removeTask(id)
    },

    /**
     * 按 id 重新拉取任务元数据。
     *
     * ⚠️ 这里**只**更新任务元数据，不碰会话事件流（events 属 sessionStore）。
     * 详情页要的是"状态 + 时间线"一起刷新，必须走 SessionPage 的 loadDetail
     * （它同时同步两个 store），否则会出现"状态已更新、时间线还是旧的"。
     */
    async refreshTask(id: string) {
      // 同一 id 的并发刷新合并成一次：审批提交与 WS 重连补拉可能同时来这里，
      // 各发一份 GET 只会让后到那份覆盖先到那份，多付一次往返却拿到同一结果。
      const inflight = this.refreshing.get(id)
      if (inflight) return inflight
      const p = api
        .getTask(id)
        .then((task) => {
          this.upsertTask(task)
          return task
        })
        .finally(() => {
          this.refreshing.delete(id)
        })
      this.refreshing.set(id, p)
      return p
    },

    /** 本地状态微调（审批提交后的乐观更新） */
    patchStatus(id: string, status: TaskStatus) {
      const t = this.byId(id)
      if (t) {
        t.status = status
        if (isTerminalStatus(status)) t.decision = undefined
      }
    },
    clearDecision(id: string) {
      const t = this.byId(id)
      if (t) t.decision = undefined
    },

    /**
     * WS task_usage：就地更新任务上的用量快照（覆盖式）。
     *
     * 为什么**替换整个 usage** 而不是合并字段：Used/Size 是一次完整度量。
     * 只更其中一个会让两个数来自不同时刻（Size 涨了而 Used 还是旧的），
     * 显示出自相矛盾的进度条。
     */
    applyUsage(id: string, usage: TaskUsage) {
      const t = this.byId(id)
      if (t) t.usage = usage
    },
  },
})

/** Store 实例类型（dispatcher 等消费方引用） */
export type TaskStore = ReturnType<typeof useTaskStore>
