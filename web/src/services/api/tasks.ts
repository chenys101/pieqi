// Task API（协议见 docs/frontend-v2/baseline.md §2，不修改后端）

import { request, adaptTask } from './client'
import type { AttemptBaseRefDto, CreateAttemptResponseDto, TaskGroupDto, TaskDto, InterveneRequestDto } from '@/types/api'
import type { Task, TaskGroup, TaskStatus } from '@/types/task'
import { groupKey } from '@/utils/format'
import { timestamp } from '@/utils/date'

/**
 * GET /api/tasks → 项目分组（保持后端顺序，组内按活跃时间倒序）
 *
 * 后端返回的是轻量视图（TaskSummaryDto，**不含 events**）——
 * 列表只需元数据，事件流按需由 getTaskDto 拉取。
 */
export async function getTasks(): Promise<{ tasks: Task[]; groups: TaskGroup[] }> {
  const data = await request<{ projects: TaskGroupDto[] }>('/tasks')
  const tasks: Task[] = []
  const groupMap = new Map<string, TaskGroup>()

  for (const g of data.projects ?? []) {
    // 轻量 DTO 缺 events 字段，adaptTask 只读元数据，可直接适配
    const adapted = (g.tasks ?? []).map(adaptTask)
    // 组内按 updated_at 倒序：最近活跃的排最前（与 V1 行为一致）
    adapted.sort((a, b) => timestamp(b.updatedAt) - timestamp(a.updatedAt))
    tasks.push(...adapted)

    const key = groupKey(g.project_path)
    const counts = {
      planned: 0,
      pending: 0,
      running: 0,
      waiting_input: 0,
      completed: 0,
      failed: 0,
      cancelled: 0,
    } as Record<TaskStatus, number>
    for (const t of adapted) counts[t.status]++
    groupMap.set(key, {
      key,
      projectId: g.project_id || g.project_path,
      projectPath: g.project_path,
      tasks: adapted,
      counts,
    })
  }
  return { tasks, groups: [...groupMap.values()] }
}

/** GET /api/tasks/:id */
export async function getTask(id: string): Promise<Task> {
  const dto = await request<TaskDto>(`/tasks/${encodeURIComponent(id)}`)
  return adaptTask(dto)
}

/** GET /api/tasks/:id 原始 DTO（Session 页需要 events，DTO 层保留） */
export async function getTaskDto(id: string): Promise<TaskDto> {
  return request<TaskDto>(`/tasks/${encodeURIComponent(id)}`)
}

/**
 * POST /api/tasks：创建成功返回完整 DTO（含预置 user 事件）。
 *
 * projectPath **可为空串**（项目不再是必选项）：空 = 用服务端设置里的默认工作目录
 * （设置页「默认工作目录」，出厂缺省 `<数据根>/workspace`）。两边都没有时后端返回 400
 * 并指路设置页 —— 这里不做任何本地兜底，理由同 AppSettings.default_project_path。
 *
 * agent 为 agent 业务名（claude / qoder，见 GET /api/agents）；空串 = 后端默认（Claude Code）。
 * 后端会校验：未在可选目录里的 agent 直接 400，不会静默换成别的 agent。
 *
 * model 为模型选择值（见 GET /api/agents/{agent}/models）；空串 = 用 agent 自己的默认。
 * ⚠️ 它是**不透明串**，必须原样取自清单、原样回传，前端不得解析或拼接 ——
 * 自己拼的取值会让 agent 在建会话时报未知模型（任务直接失败）。
 *
 * opts 承载「运行环境」卡片的显式选择：
 * - sandboxEnabled 只有用户**显式操作过**才传（true/false 都发）；未触碰时字段完全不进 body，
 *   后端据此走全局默认（三态语义由 *bool 的 nil 表达，不新增 override 字段）。
 * - worktree 仅在 true 时发（false 与缺省等价，都是项目根布局）。
 * 布局实际生效值由后端固化到 sandbox_layout，前端选择值只是输入。
 */
export interface CreateTaskOptions {
  sandboxEnabled?: boolean
  worktree?: boolean
}

export async function createTask(
  projectPath: string,
  prompt: string,
  agent?: string,
  model?: string,
  images?: ImagePayload[],
  mode?: string,
  opts?: CreateTaskOptions,
): Promise<TaskDto> {
  const body: Record<string, unknown> = {
    // 空串时**不发**该字段（而不是发 ""）：后端据此走"用默认目录"的分支，
    // 发送空串虽然后端也按缺省处理，但 omit 更准确地表达了"用户没有指定项目"。
    project_path: projectPath || undefined,
    prompt,
    agent: agent || undefined,
    model: model || undefined,
    mode: mode || undefined,
    images: images?.length ? images : undefined,
  }
  // 三态语义：未触碰时连键都不放（不只是值为 undefined）—— 后端据此走全局默认。
  if (opts?.sandboxEnabled !== undefined) body.sandbox_enabled = opts.sandboxEnabled
  if (opts?.worktree === true) body.worktree = true
  return request<TaskDto>('/tasks', { method: 'POST', body })
}

export interface IntervenePayload {
  kind: 'decision' | 'append_prompt'
  decisionId?: string
  /**
   * approve=只批这一次；approve_turn=批这一次并记入本 turn 免审；
   * approve_session=批这一次并记入本会话免审（shell 按命令配方，细粒度 kind 按 ToolKind）；
   * approve_same=补偿动作（审批已有结论、再批无载体时改记**会话**同类免审，见 types/approval.ts）；
   * deny=拒绝。可用动作由后端 Decision.options 声明（不是所有路径都支持 turn/session）。
   */
  choice?: 'approve' | 'approve_turn' | 'approve_session' | 'approve_same' | 'deny'
  text?: string
  /**
   * 本轮要用的模型（不透明串，见 GET /api/agents/{agent}/models）；不传 = 沿用会话当前。
   * 对 ResumeRich 路径生效（终态续问 / choice / running 排队）。
   */
  model?: string
  /**
   * 随这条消息发出的图片（纯 base64，**不带 data: 前缀**；见 imageAttach.ts）。
   *
   * 与 model 同为**按轮**载荷：只对 append_prompt 有意义，后端不落库
   * （落库的只有"这条消息带了几张图"的元数据）。running 亦可带图（排队下一轮）。
   */
  images?: ImagePayload[]
}

/** 一张待发图片的 wire 形态（与后端 api.imageReq 对应） */
export interface ImagePayload {
  /** 纯 base64 */
  data: string
  /** image/png | image/jpeg | image/webp | image/gif */
  mime_type: string
}

/** POST /api/tasks/:id/intervene：决策 / 追加 prompt / 终态续问 */
export async function intervene(taskId: string, p: IntervenePayload): Promise<void> {
  const body: InterveneRequestDto = {
    kind: p.kind,
    decision_id: p.decisionId,
    choice: p.choice,
    text: p.text,
    model: p.model || undefined,
    images: p.images?.length ? p.images : undefined,
  }
  await request(`/tasks/${encodeURIComponent(taskId)}/intervene`, { method: 'POST', body })
}

/**
 * GET /api/tasks/:id/capabilities：该任务会话**此刻**的能力位。
 *
 * 为什么单独问而不是从 Task DTO 读：能力来自 ACP 握手，是**会话级运行时事实**；
 * Task 是持久化模型，把运行时能力写进去会立刻产生"磁盘那份与实际不符"
 * （重启后会话没了，记录里还写着支持收图）。
 *
 * 会话还没建立时后端回答 false（保守侧）—— 前端据此隐藏入口，用户先发一条文本
 * 把会话建起来，入口就会出现。这比"乐观显示、点了报错"好：后者像功能坏了。
 */
export async function getTaskCapabilities(taskId: string): Promise<{ imagePrompt: boolean }> {
  const data = await request<{ image_prompt?: boolean }>(
    `/tasks/${encodeURIComponent(taskId)}/capabilities`,
  )
  return { imagePrompt: data.image_prompt === true }
}

/**
 * POST /api/tasks/:id/model：会话内切换模型（落库 + 时间线留痕）。
 *
 * model 是 agent 下发的**不透明串**，原样回传（空串 = 交还 agent 默认路由）。
 * 与 intervene 的 per-turn model 分工：那个只影响下一轮且不落库，这个改会话默认路由
 * 并在时间线上留一条 model_switch 记录。
 *
 * 运行中会返回 409（这一轮的模型已定死）—— 调用方要把这个错误显示出来，
 * 而不是静默失败让人以为已经切换。
 */
export async function setTaskModel(taskId: string, model: string): Promise<void> {
  await request(`/tasks/${encodeURIComponent(taskId)}/model`, { method: 'POST', body: { model } })
}

/** POST /api/tasks/:id/mode：会话内切换 ACP 运行模式（落库 + 时间线；活会话立刻 set_mode） */
export async function setTaskMode(taskId: string, mode: string): Promise<void> {
  await request(`/tasks/${encodeURIComponent(taskId)}/mode`, { method: 'POST', body: { mode } })
}

/**
 * POST /api/tasks/:id/planned-config：开工前改执行 Agent/模型（不启动）。
 * 只接受 planned；agent 可空（界面可先清再改）。
 */
export async function setPlannedConfig(
  taskId: string,
  opts: { agent?: string; model?: string },
): Promise<Task> {
  const dto = await request<TaskDto>(`/tasks/${encodeURIComponent(taskId)}/planned-config`, {
    method: 'POST',
    body: {
      agent: opts.agent ?? '',
      model: opts.model ?? '',
    },
  })
  return adaptTask(dto)
}

/**
 * POST /api/tasks/:id/start：planned → pending 并开跑。
 *
 * Body 可选 agent/model —— 启动前补写（planned 阶段允许先前为空）。
 * 最终仍无 agent 时后端 400 `agent required before start`。
 */
export async function startPlannedTask(
  taskId: string,
  opts?: { agent?: string; model?: string },
): Promise<Task> {
  const dto = await request<TaskDto>(`/tasks/${encodeURIComponent(taskId)}/start`, {
    method: 'POST',
    body: {
      agent: opts?.agent || undefined,
      model: opts?.model || undefined,
    },
  })
  return adaptTask(dto)
}

/** POST /api/tasks/:id/attempts 请求体（M4-1 Attempt+1） */
export interface CreateAttemptPayload {
  /** 覆盖新 Attempt 的沙箱模式（缺省继承旧 Attempt） */
  sandboxMode?: string
  sandboxEnabled?: boolean
  sandbox?: boolean
  /** M4-3：显式确认把沙箱 Attempt 降级为无沙箱（sandbox_mode=off）；未确认后端 400 拒绝 */
  confirmSandboxDowngrade?: boolean
  /** 幂等键：同一来源重试返回既有 Attempt */
  idempotencyKey?: string
  /** 创建后立即启动（缺省 true）；false 时保持 planned，可经 /start 启动 */
  start?: boolean
}

export interface CreateAttemptResult {
  task: TaskDto
  taskId: string
  logicalTaskId: string
  attempt: number
  previousTaskId: string
  idempotent: boolean
  attemptBaseRef?: AttemptBaseRefDto
}

/**
 * POST /api/tasks/:id/attempts — 为 failed 任务显式创建 Attempt+1（M4-1）。
 *
 * 返回新任务（新 TaskID、同 LogicalTaskID、Attempt+1）；旧 Attempt 保持 failed。
 * 后端会拒绝非 failed 来源/已有活跃 Attempt/重复并发（409），默认创建后立即启动。
 */
export async function createNextAttempt(
  taskId: string,
  payload: CreateAttemptPayload = {},
): Promise<CreateAttemptResult> {
  const dto = await request<CreateAttemptResponseDto>(
    `/tasks/${encodeURIComponent(taskId)}/attempts`,
    {
      method: 'POST',
      body: {
        sandbox_mode: payload.sandboxMode || undefined,
        sandbox_enabled: payload.sandboxEnabled,
        sandbox: payload.sandbox,
        confirm_sandbox_downgrade: payload.confirmSandboxDowngrade,
        idempotency_key: payload.idempotencyKey || undefined,
        start: payload.start,
      },
    },
  )
  return {
    task: dto.task,
    taskId: dto.task_id,
    logicalTaskId: dto.logical_task_id,
    attempt: dto.attempt,
    previousTaskId: dto.previous_task_id,
    idempotent: dto.idempotent === true,
    attemptBaseRef: dto.attempt_base_ref,
  }
}

/** POST /api/tasks/:id/cancel */
export async function cancelTask(taskId: string): Promise<void> {
  await request(`/tasks/${encodeURIComponent(taskId)}/cancel`, { method: 'POST', body: {} })
}

/** DELETE /api/tasks/:id（运行中先取消） */
export async function deleteTask(taskId: string): Promise<void> {
  await request(`/tasks/${encodeURIComponent(taskId)}`, { method: 'DELETE' })
}
