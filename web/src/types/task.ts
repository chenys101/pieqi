// 前端领域模型（方案 §8/§9）：与后端 wire format 解耦的唯一稳定模型。

/** 任务状态（与后端枚举值一致，但归属前端命名空间） */
export type TaskStatus =
  | 'planned'
  | 'pending'
  | 'running'
  | 'waiting_input'
  | 'completed'
  | 'failed'
  | 'cancelled'

/** 是否终态 */
export function isTerminalStatus(s: TaskStatus): boolean {
  return s === 'completed' || s === 'failed' || s === 'cancelled'
}

/** 是否可干预（running 可追加 prompt / waiting_input 可决策） */
export function isInterventionable(s: TaskStatus): boolean {
  return s === 'running' || s === 'waiting_input' || s === 'pending' || isTerminalStatus(s)
}

/** 沙箱模式判定：与后端 model.NormalizeSandboxMode 对齐（sandbox/on/true/1/enabled）。 */
export function isSandboxMode(mode?: string): boolean {
  switch ((mode || '').trim().toLowerCase()) {
    case 'sandbox':
    case 'on':
    case 'true':
    case '1':
    case 'enabled':
      return true
    default:
      return false
  }
}

/**
 * 前端 Task 模型（camelCase）。
 * 与 TaskDto 的差异由 services/api 适配器抹平（方案 §55）。
 */
export interface Task {
  id: string
  /** 展示标题：LLM 生成的一句话标题，未生成时由 prompt 智能截断兜底 */
  title: string
  /** 原始 prompt 全文 */
  prompt: string
  /** 项目名（project_id，取路径最后一段） */
  project: string
  /** 项目绝对路径 */
  projectPath: string
  /** 所属需求；空 = 短路径 */
  requirementId?: string
  /** 计划职责稳定身份（ADR-0023）；空 = 视作 id 自身 */
  nodeId?: string
  /** 本票覆盖的验收条目 id；undefined = 旧任务/非计划票 */
  coversAC?: string[]
  /** 本票验收方式；空 = 未声明 */
  verify?: string
  /** 同一 Node 的执行序号（1 起）；缺省按 1 */
  attempt?: number
  /** 逻辑任务 ID（Attempt+1 复用；短路径 = id） */
  logicalTaskId?: string
  /** Attempt+1 基线信息（base ref/commit/来源节点状态） */
  attemptBaseRef?: AttemptBaseRef
  /** 被新 Attempt 接替的旧 Attempt 记录（新 Attempt 上不设；旧 Attempt 上为接替者 id） */
  supersededByTaskId?: string
  /** 沙箱模式快照（off/sandbox） */
  sandboxMode?: string
  /** 沙箱实际生效布局（后端快照；旧任务/非沙箱缺省 undefined，前端不猜） */
  sandboxLayout?: 'project_root' | 'worktree'
  failureClass?: string
  status: TaskStatus
  /** 执行 Agent 业务名（claude / qoder，取值见 GET /api/agents） */
  agent: string
  /**
   * 本任务**首轮**选用的模型（**不透明选择值**，见 GET /api/agents/{agent}/models）。
   * 空串 = 未指定，由 agent 自己的默认决定。
   *
   * 是否命中「续问这一轮换模型」是**按轮**的，不落库（见 InterveneRequestDto.model），
   * 所以这里只反映建任务时选的那个。
   */
  model: string
  /** ACP 当前运行模式 id；空 = 未协商 */
  mode: string
  /** 本会话可选模式；空数组 = 不暴露 ModePicker */
  modes: import('./api').ModeOptionDto[]
  /** 当前 ACP Agent Plan；undefined = 尚未收到 */
  plan?: import('./api').PlanPayloadDto
  /** 会话 id（claude_session_id） */
  sessionId: string
  /** 当前待决策（waiting_input 时存在） */
  decision?: import('./approval').ApprovalRequest
  /** 流式累积的最新文本（旧任务兜底展示） */
  output?: string
  error?: string
  createdAt: string
  updatedAt: string
  startedAt?: string
  finishedAt?: string
  /**
   * 用户干预记录（R6）。**适配层已归一为数组**（永远不是 undefined/null）——
   * "一次通过"的判定就是 `interventions.length === 0`，不允许各消费方自行判空。
   */
  interventions: TaskIntervention[]
  /**
   * 终态时的累计代码改动快照。
   *
   * **只有 completed 任务才有**（后端刻意不给 failed/cancelled 做快照 ——
   * 它们的改动不是有效产出，计入会把概览变成一根被失败任务撑起来的柱子）。
   * 老任务没有这个字段（在本 feature 上线前就已完成），渲染时要能容忍缺失。
   */
  diffStat?: DiffStat
  /**
   * 上下文用量快照（agent 上报）。
   *
   * undefined = 该 agent 不上报用量（如 claude 桥/print），或还没跑过一轮 ——
   * UI 必须**隐藏**用量显示，而不是渲染 0%（那是"未知"被读成"空"）。
   */
  usage?: TaskUsage
}

/** Attempt+1 基线信息（后端 model.AttemptBaseRef） */
export interface AttemptBaseRef {
  baseRef?: string
  commit?: string
  sourceTaskId?: string
  sourceAttempt?: number
  nodeId?: string
  nodeStatus?: string
  nodeCompleted?: boolean
  capturedAt?: string
}

/**
 * 上下文用量快照（来源：后端 model.TaskUsage / WS task_usage 事件）。
 *
 * 语义是「**此刻**上下文有多满」的瞬时量，不是流量计 —— 每次上报**覆盖**前值。
 */
export interface TaskUsage {
  /** 当前已占用 tokens */
  used: number
  /** 上下文窗口总量（tokens）。> 0 才是有意义的快照 */
  size: number
  /**
   * 会话累计成本（USD）。**只有 hasCost=true 时才能显示** ——
   * 否则那是"agent 没报成本"，显示 "$0.00" 会让人误读成免费。
   */
  costUsd?: number
  hasCost: boolean
  /** 采集时刻（ISO） */
  at?: string
}

/** 已用比例（0~1）；Size 无效时返回 undefined（调用方据此隐藏进度显示） */
export function usageRatio(u: TaskUsage | undefined): number | undefined {
  if (!u || u.size <= 0) return undefined
  return Math.min(1, Math.max(0, u.used / u.size))
}

/** 终态时的累计代码改动 */
export interface DiffStat {
  files: number
  additions: number
  deletions: number
  capturedAt: string
}

/** 用户对任务的一次干预（R6，来自后端 model.Intervention） */
export interface TaskIntervention {
  id: string
  taskId: string
  /** "decision"（审批） | "append_prompt"（续问） */
  kind: string
  /** "approve" | "approve_turn" | "approve_session" | "approve_same" | "deny"（仅 decision） */
  choice?: string
  text?: string
  /** 来源渠道（im/http/cli） */
  source: string
  createdAt: string
}

/** 项目分组（侧栏 / Projects 页） */
export interface TaskGroup {
  key: string
  projectId: string
  projectPath: string
  tasks: Task[]
  counts: Record<TaskStatus, number>
}
