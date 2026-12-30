// 后端 DTO（wire format，snake_case 与 Go JSON tag 一一对应）。
// 仅 services 层允许接触这些类型，经 Adapter 转成前端领域模型（方案 §55）。

/** 任务状态机（后端 model.TaskStatus） */
export type TaskStatusDto =
  | 'planned'
  | 'pending'
  | 'running'
  | 'waiting_input'
  | 'completed'
  | 'failed'
  | 'cancelled'

/** 执行事件类型（后端 model.TaskEventType） */
export type TaskEventTypeDto =
  | 'text'
  | 'user'
  | 'thinking'
  | 'tool_use'
  | 'tool_result'
  | 'status'
  | 'rewind'
  | 'model_switch'
  | 'mode_switch'
  | 'plan'

/** ACP 会话模式选项（Task.modes） */
export interface ModeOptionDto {
  id: string
  name: string
  description?: string
}

/** ACP Agent Plan 条目 */
export interface PlanEntryDto {
  content: string
  priority: 'high' | 'medium' | 'low' | string
  status: 'pending' | 'in_progress' | 'completed' | string
}

export interface PlanPayloadDto {
  entries: PlanEntryDto[]
}

/** 决策类型：approval=权限审批（进程存活）；choice=多选（已废弃，兜底保留） */
export type DecisionKindDto = 'approval' | 'choice'

/** 审批风险分级（SPEC §5.4 组① / §6.2）。与后端 `model.RiskLevel` 同名同义。 */
export type RiskLevelDto = 'L0' | 'L1' | 'L2' | 'L3'

export interface TaskEventDto {
  seq: number
  /** 事件归属执行身份 (LogicalTaskID, Attempt)；旧事件可能缺省 */
  logical_task_id?: string
  attempt?: number
  type: TaskEventTypeDto
  text?: string
  tool_name?: string
  tool_use_id?: string
  input?: unknown
  result?: string
  is_error?: boolean
  /**
   * 该事件随附的图片**元数据**。**不含图片本体** —— 见后端 model.TaskImage。
   *
   * 两类来源：user 事件（用户发的图，旧数据 stored 缺省）与
   * tool_result 事件（read_image 结果里的图，stored=true）。
   */
  images?: TaskImageDto[]
  at: string
}

/** 随事件发出的图片元数据（后端 model.TaskImage；不含 base64） */
export interface TaskImageDto {
  mime_type: string
  bytes: number
  hash?: string
  /** 文件名（工具结果里的图才有，如 `A.png`） */
  name?: string
  /**
   * 图片**本体**是否已落盘、可按 hash 取回。
   *
   * ⚠️ 只有 true 才允许渲染缩略图：旧版用户上传的图只记了 hash/bytes 却没存字节，
   * 照着画 <img> 会得到一堆永远加载不出来的破图（看起来像"图丢了"）。
   */
  stored?: boolean
}

export interface DecisionSegmentDto {
  text: string
  kind: string
  /** 风险分级；缺省由前端按 kind/riskOf 兜底 */
  risk?: RiskLevelDto
}

export interface DecisionDto {
  id: string
  kind?: DecisionKindDto
  tool_name?: string
  /** 风险分级 L0–L3；**缺省 = 未知**（旧任务 / choice 类决策），前端按 L2 兜底 */
  risk?: RiskLevelDto
  summary: string
  /** 复合 shell 分段风险；单段/非 shell 不下发 */
  segments?: DecisionSegmentDto[]
  /** 沙箱 OutOfLease：越界目标路径（仅沙箱越界审批卡下发） */
  out_of_lease_paths?: string[]
  /** 沙箱 OutOfLease：批准后将扩权的目录根（空 = 无法扩权） */
  grant_roots?: string[]
  options: string[]
  created_at: string
}

/** 后端 Task（wire format） */
export interface TaskDto {
  id: string
  source: string
  /** 本任务使用的 agent 名（claude / qoder）。旧任务无该字段 → 适配层兜底为默认 agent */
  agent?: string
  /**
   * 本任务使用的模型（**不透明选择值**，见 GET /api/agents/{agent}/models）。
   * 旧任务/未指定模型时不下发 → 由 agent 自己的默认决定。
   */
  model?: string
  /** ACP 当前运行模式 id；空 = 未协商 */
  mode?: string
  /** 本会话可选模式清单（session/new）；空 = 不暴露 ModePicker */
  modes?: ModeOptionDto[]
  /** 当前 ACP Agent Plan 快照 */
  plan?: PlanPayloadDto
  project_id: string
  project_path: string
  worktree_path: string
  /** 单任务强制 worktree 标记（输入标记，不是实际布局；实际布局看 sandbox_layout） */
  worktree?: boolean
  /** 所属需求；空/缺省 = 短路径 */
  requirement_id?: string
  /**
   * 计划职责的稳定身份（ADR-0023）。空 = 读路径视作自身 id。
   * 同一 Node 重跑（Attempt>1）时 node_id 不变、id 变 —— 这是「一票多次执行仍是一行」的依据。
   */
  node_id?: string
  /** 本票声明覆盖的验收条目 id（AC-01…），用于「这条 AC 谁在做」的双向反查 */
  covers_ac?: string[]
  /** 本票验收方式；空 = 未声明（自检第 2 项就是查它） */
  verify?: string
  /** 同一 Node 的执行序号；0/缺省按 1 */
  attempt?: number
  /** 逻辑任务 ID（沙箱 v5 身份模型；短路径 = id） */
  logical_task_id?: string
  /** Attempt+1 基线信息（base ref/commit/来源节点状态）；Attempt=1 缺省 */
  attempt_base_ref?: AttemptBaseRefDto
  /** 旧 Attempt 被新 Attempt 接替的留痕（旧 Attempt 仍 failed） */
  superseded_by_task_id?: string
  /** 沙箱模式快照（默认 off/缺省） */
  sandbox_mode_at_start?: string
  /** 沙箱实际生效布局快照（project_root | worktree；非沙箱/旧任务缺省） */
  sandbox_layout?: string
  failure_class?: string
  claude_session_id: string
  acp_session_id?: string
  status: TaskStatusDto
  prompt: string
  title?: string
  output?: string
  events?: TaskEventDto[]
  current_decision?: DecisionDto
  error?: string
  origin_channel?: string
  origin_chat_id?: string
  origin_identity?: string
  origin_bot_id?: string
  created_at: string
  updated_at: string
  started_at?: string
  finished_at?: string
  /** 终态时的累计代码改动快照（见 core.SnapshotDiffStat：这是随时间丢失的数据，必须当场固存） */
  diff_stat?: DiffStatDto
  /** 上下文用量快照（agent 上报；不上报用量的 agent 不下发 → undefined，UI 应隐藏而非显示 0） */
  usage?: TaskUsageDto
  /** 用户干预记录（R6）。旧任务/新口径前任务没有 → undefined；**消费方一律 `?? []`**（Go nil 切片序列化为 null 的老坑在适配层归一） */
  interventions?: InterventionDto[]
}

/** Attempt+1 基线信息（后端 model.AttemptBaseRef） */
export interface AttemptBaseRefDto {
  base_ref?: string
  commit?: string
  source_task_id?: string
  source_attempt?: number
  node_id?: string
  node_status?: string
  node_completed?: boolean
  captured_at?: string
}

/** POST /api/tasks/:id/attempts 响应（M4-1） */
export interface CreateAttemptResponseDto {
  task: TaskDto
  task_id: string
  logical_task_id: string
  attempt: number
  previous_task_id: string
  idempotent?: boolean
  attempt_base_ref?: AttemptBaseRefDto
}

/**
 * 上下文用量快照（后端 model.TaskUsage）。
 *
 * 数字全部由 agent 给：Size=上下文窗口总量，Used=当前占用。前端**不要**自己估，
 * 估算值与 agent 实际截断行为不一致。
 */
export interface TaskUsageDto {
  used: number
  size: number
  /** 会话累计成本。**只有 has_cost=true 时才有意义** —— 否则那是"agent 没报"被误读成免费 */
  cost_usd?: number
  has_cost?: boolean
  at: string
}

/** WS `task_usage` 事件的载荷（轻量，不带完整 Task） */
export interface UsagePayloadDto {
  used: number
  size: number
  cost_usd?: number
  has_cost?: boolean
}

/** 用户对任务的一次干预（R6，后端 model.Intervention） */
export interface InterventionDto {
  id: string
  task_id: string
  /** "decision"（审批） | "append_prompt"（续问） */
  kind: string
  decision_id?: string
  /** "approve" | "approve_turn" | "approve_session" | "approve_same" | "deny"（仅 decision） */
  choice?: string
  text?: string
  /** 来源渠道（im/http/cli） */
  source: string
  created_at: string
}

export interface DiffStatDto {
  files: number
  additions: number
  deletions: number
  captured_at: string
}

/** GET /api/tasks 分组响应 */
export interface TaskGroupDto {
  project_id: string
  project_path: string
  counts: Record<string, number>
  tasks: TaskSummaryDto[]
}

/**
 * 列表/快照的轻量任务视图（后端 model.TaskSummary）。
 *
 * events **不下发** —— 事件流只在 GET /api/tasks/:id 里给。
 * 故这里的 events 恒为 undefined，代码不能依赖它来渲染时间线，
 * 要用 event_count 判断"有没有新事件"再按需拉详情。
 */
export interface TaskSummaryDto extends Omit<TaskDto, 'events'> {
  /** 事件总数（替代事件全文，供列表显示进度/判断是否有新增） */
  event_count: number
}

/** POST /api/tasks/:id/intervene 请求体 */
export interface InterveneRequestDto {
  kind: 'decision' | 'append_prompt'
  decision_id?: string
  /**
   * approve_same 是**补偿动作**（不进 UI 按钮）：审批请求已有结论时，前端改投它，
   * 后端据此把该工具类别记成本会话免审。见 types/approval.ts 与 stores/approval.ts。
   * approve_turn = 本 turn 同类免审（仅 ACP；补偿仍走 approve_same / session）。
   */
  choice?: 'approve' | 'approve_turn' | 'approve_session' | 'approve_same' | 'deny'
  text?: string
  /**
   * 本轮要用的模型（**不透明选择值**，见 GET /api/agents/{agent}/models）。
   * 空 = 沿用会话当前路由。
   *
   * 对 append_prompt 的 ResumeRich 路径生效（终态 / choice / **running 排队**）。
   */
  model?: string
  /**
   * 随这条消息发出的图片（**纯 base64**，不带 data: 前缀）。
   *
   * 与 model 同为**按轮**载荷，不落库。只对 append_prompt 有意义：
   * decision / waiting_input(approval) 不收图；running 可带图（排队下一轮）。
   */
  images?: ImageReqDto[]
}

/** 一张待发图片的 wire 形态（后端 api.imageReq） */
export interface ImageReqDto {
  /** 纯 base64 —— **不是** data URL（带前缀会被后端明确拒绝） */
  data: string
  /** image/png | image/jpeg | image/webp | image/gif */
  mime_type: string
}

/**
 * 所有 WS 业务消息共有的全局事件序号（后端 EventBus 分配，见 core.Event.Seq）。
 *
 * 存在意义是**让丢事件可被发现**：task_delta 是纯增量、不带状态，断线期间漏收后
 * 客户端无从察觉；有了连续序号，`本次 seq !== lastSeq + 1` 就说明中间有洞。
 * 缺省（旧服务端/未填）视为"未知"，跳过判断而不是误报。
 */
interface SeqCarrier {
  seq?: number
}

/** WebSocket 消息（EventBus 转发 + snapshot） */
export interface WsSnapshotDto extends SeqCarrier {
  type: 'snapshot'
  /**
   * 快照为轻量视图（无 events）。
   *
   * 它同时承担「丢弃事件后的重同步」职责：订阅缓冲溢出时后端会**再发一条
   * snapshot**（见 event_bus.go 的 dropped 标记）。前端对 snapshot 的处理是
   * 全量替换 + 去重，所以补拉与首帧走同一条路径，不会出现两套行为不一致。
   */
  tasks: TaskSummaryDto[]
}

/** task_completed 是后端 completed 终态的专用类型，载荷与 task_updated 相同 */
export interface WsTaskEventDto extends SeqCarrier {
  type: 'task_created' | 'task_updated' | 'task_completed'
  task_id: string
  task: TaskDto
}

export interface WsTaskDeletedDto extends SeqCarrier {
  type: 'task_deleted'
  task_id: string
}

export interface WsTaskDeltaDto extends SeqCarrier {
  type: 'task_delta'
  task_id: string
  delta: {
    text: string
    is_thought?: boolean
  }
}

/**
 * task_usage：上下文用量更新（轻量，**不带完整 Task**）。
 *
 * 与 task_delta 同一套路：agent 一轮内会推多次 usage_update，若走 task_updated
 * 就会在逐字渲染期间反复触发全量重绘。前端只就地更新用量角标。
 */
export interface WsTaskUsageDto extends SeqCarrier {
  type: 'task_usage'
  task_id: string
  usage: UsagePayloadDto
}

export type WsMessageDto =
  | WsSnapshotDto
  | WsTaskEventDto
  | WsTaskDeletedDto
  | WsTaskDeltaDto
  | WsTaskUsageDto

/** GET /api/auth/status 响应 */
export interface AuthStatusDto {
  bound: boolean
  debug: boolean
  openid?: string
  nickname?: string
  bound_at?: string
}

/** GET /api/tunnel/status 响应（外网脱敏） */
export interface TunnelStatusDto {
  active: boolean
  tunnel_url?: string
  expires_at?: string
}

/** POST /api/tunnel/start|renew 响应 */
export interface TunnelOpResultDto {
  tunnel_url: string
  lark_deep_link: string
  token: string
  expires_at: string
}

/** 机器人角色：admin 受理管理员特权命令（隧道 / API），member 一律回「无权操作」 */
export type BotRoleDto = 'admin' | 'member'

/**
 * 一台机器人的执行配置（model.BotExecConfig，AC-1.1 五键）。
 *
 * **五个键永远存在**：空值也显式给出（`allowed_users` 恒为数组，不是 null）。
 * 飞书消息建任务时的 agent / model / project_path 唯一来源是这里，不由消息正文提供。
 * 密钥类字段（app_secret）不在此结构里，也不进 API 响应。
 */
export interface BotExecConfigDto {
  /** agent 名；空＝继承默认 */
  agent: string
  /** 模型；空＝继承该 agent 的默认模型 */
  model: string
  /** agent 工作目录（服务端上的绝对路径）；空＝未配置 */
  project_path: string
  /** 是否按会话续接多轮 */
  conversation_enabled: boolean
  /** 允许触发的飞书用户身份（open_id 优先，缺失回落 user_id）；空＝除管理员外无人可触发 */
  allowed_users: string[]
  /** 沙箱模式开关（39bcf023 D2 默认关；true 时 bot 任务进沙箱） */
  sandbox: boolean
  /** 绑定的 MCP server id 列表（P1-B；常量数组，缺省 []） */
  mcp_servers?: string[]
}

/** 机器人绑定记录（model.Bot）。**不含 app_secret** —— 它在服务端的 per-bot 凭据文件里。 */
export interface BotDto {
  id: string
  channel: 'lark' | 'wecom' | 'wechat'
  name: string
  role: BotRoleDto
  /** @deprecated 39bcf023 起列表/写响应不再下发明文；仅内网回显端点给明文 */
  sys_prompt?: string
  /** 是否设过员工提示词（脱敏布尔，AC-4.3） */
  has_sys_prompt: boolean
  /** 员工提示词 rune 数（脱敏长度，AC-4.3） */
  sys_prompt_len: number
  app_id?: string
  /** 执行配置：每台 Bot 恒带六键对象（AC-1.1 五键 + sandbox） */
  exec_config: BotExecConfigDto
  /** 停用开关（39bcf023 F4.1；false=启用） */
  disabled: boolean
  created_at: string
}

/** 提示词组装块（39bcf023 AC-4.1：注入与预览同源） */
export interface BotPromptBlockDto {
  layer: 'L1' | 'L3' | 'CTX' | 'MCP' | 'MEM' | string
  source: string
  text: string
  chars: number
}

/** GET /api/bots/:id/prompt-preview 响应 */
export interface BotPromptPreviewDto {
  blocks: BotPromptBlockDto[]
  total_chars: number
  /** 完整拼装预览（与注入同源，逐字一致） */
  prompt?: string
  scope_source?: string
  scope?: {
    owner_key?: string
    identity?: string
    conversationId?: string
    channel?: string
    chat_type?: string
    source?: string
  }
}

/** GET /api/bots/role-templates 单个预置角色模板（P1-C / AC-20.1） */
export interface BotRoleTemplateDto {
  id: string
  name: string
  description?: string
  persona: string
  duties: string
  tool_guide: string
  /** 可直接落到 SysPrompt 的三段全文（## 人设 / ## 职责 / ## 工具引导） */
  prompt: string
}

/** GET /api/bots/:id/activity 单条最近活动任务终态 */
export interface BotActivityItemDto {
  id: string
  status: TaskStatusDto
  channel: string
  source: string
  source_name: string
  title?: string
  success: boolean
  updated_at: string
  finished_at?: string
}

/** GET /api/bots/:id/activity 最近活动与成功率（P1-C / AC-21.1） */
export interface BotActivityStatsDto {
  bot_id: string
  window: number
  total: number
  success: number
  completed: number
  failed: number
  cancelled: number
  /** 百分比 0..100 */
  success_rate: number
  success_rate_ratio: number
  sources: Record<string, number>
  web_count: number
  feishu_count: number
  im_count: number
  source_badges: string[]
  tasks: BotActivityItemDto[]
  /** Web 对话与飞书同口径计入，无 debug 隔离 */
  no_debug_isolation: boolean
  debug_isolated: boolean
  debug_count: number
}

/** GET /api/bots/:id/channel-health 渠道健康快照（P1-C / AC-21.1） */
export interface BotChannelHealthDto {
  bot_id: string
  channel: string
  bound: boolean
  mode?: string
  status: 'connected' | 'connecting' | 'disconnected' | 'unbound' | 'unknown' | string
  connected: boolean
  reconnect_count: number
  recent_reconnects: number
  reconnect_window_seconds: number
  reconnect_window_label: string
  last_reconnect_at?: string
  last_error?: string
  last_error_at?: string
  message: string
  checked_at: string
}

/** GET /api/bots/:id/health 单项健康检查的可执行动作（P1-D / AC-26.1） */
export interface BotHealthActionDto {
  label: string
  route: string
}

/** GET /api/bots/:id/health 单项健康检查（status = healthy / warning / error） */
export interface BotHealthCheckDto {
  id: string
  name: string
  category?: string
  status: 'healthy' | 'warning' | 'error' | string
  message: string
  action?: BotHealthActionDto
  details?: string[]
}

/** GET /api/bots/:id/health 聚合健康诊断（打开 / 刷新实时计算） */
export interface BotHealthResponseDto {
  bot_id: string
  status: string
  overall_status?: string
  message: string
  checks: BotHealthCheckDto[]
  health_checks?: BotHealthCheckDto[]
  live: boolean
  checked_at: string
}

/** POST /api/bots/:id/test-model 模型单项测试结果（延迟 / 可用性） */
export interface BotModelTestResultDto {
  ok: boolean
  status: string
  latency_ms: number
  agent: string
  model?: string
  message: string
  error?: string
  available_models?: string[]
  checked_at: string
}

/** POST /api/bots/:id/test-channel 渠道单项测试结果（延迟 / 可用性） */
export interface BotChannelTestResultDto {
  ok: boolean
  status: string
  latency_ms: number
  channel: string
  channel_status: string
  bound: boolean
  message: string
  error?: string
  checked_at: string
}

/** GET /api/sessions 单条会话（P1-D / AC-27.1 / AC-6.2） */
export interface SessionItemDto {
  id: string
  title: string
  bot_id: string
  bot_name?: string
  channel: string
  origin_channel: string
  source: string
  source_name: string
  source_badge: string
  model: string
  status: string
  task_status: TaskStatusDto
  project_id?: string
  project_path?: string
  prompt_preview?: string
  created_at: string
  updated_at: string
  finished_at?: string
  no_debug_isolation?: boolean
}

/** GET /api/sessions 来源统计（Web 对话与飞书同口径，无 debug 隔离） */
export interface SessionStatsDto {
  total: number
  window: number
  web_count: number
  feishu_count: number
  lark_count: number
  im_count: number
  debug_count: number
  sources: Record<string, number>
  source_badges: string[]
  no_debug_isolation: boolean
  debug_isolated: boolean
  stats_isolated: boolean
  stats_not_isolated: boolean
  no_debug_source: boolean
}

/** GET /api/sessions 响应（服务端筛选 / 搜索 / 分页） */
export interface SessionsResponseDto {
  sessions: SessionItemDto[]
  items?: SessionItemDto[]
  total: number
  page: number
  page_size: number
  offset?: number
  limit?: number
  total_pages: number
  has_more: boolean
  server_side_pagination?: boolean
  stats: SessionStatsDto
  source_badges: string[]
  no_debug_isolation: boolean
  debug_isolated: boolean
  no_debug_source: boolean
  stats_not_isolated: boolean
  filters?: { bot_id: string; channel: string; source: string; q: string }
  next_page?: number
}

/** MCP 工具声明（工具清单 / 测试连接返回；P1-B） */
export interface McpToolDto {
  name: string
  description?: string
  readonly?: boolean
}

/** GET /api/mcp-servers 单个 MCP server（secret 已脱敏；P1-B） */
export interface McpServerDto {
  id: string
  name: string
  transport: string
  command?: string
  args?: string[]
  /** secret 类 env 值响应脱敏为 ******；提交原样占位时后端保留旧真实值 */
  env?: Record<string, string>
  url?: string
  enabled: boolean
  readonly_tools?: string[]
  tools?: McpToolDto[]
  created_at?: string
  updated_at?: string
}

/** POST/PUT/PATCH /api/mcp-servers 输入（缺省字段保持原值；create 时 enabled 缺省 true） */
export interface McpServerInput {
  name?: string
  transport?: string
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  enabled?: boolean
  readonly_tools?: string[]
  tools?: McpToolDto[]
}

/** 员工记忆文件（GET /api/bots/:id/memory；P1-A / AC-12.1） */
export interface BotMemoryFileDto {
  name: string
  tier: string
  daily: boolean
  chars: number
  content: string
  updated_at?: string
}

export interface BotMemoryListDto {
  bot_id: string
  files: BotMemoryFileDto[]
  empty: boolean
}

/** `##` 二级章节（ParseMemorySections） */
export interface BotMemorySectionDto {
  heading: string
  level: number
  start: number
  end: number
  text: string
}

export interface BotMemoryFileDetailDto {
  bot_id: string
  name: string
  content: string
  chars: number
  sections: BotMemorySectionDto[]
  section?: BotMemorySectionDto | null
}

export interface BotMemorySectionEditDto {
  ok: boolean
  bot_id: string
  file: string
  content: string
  chars: number
  sections: BotMemorySectionDto[]
}

export interface BotMemorySearchHitDto {
  file: string
  line: number
  snippet: string
  score: number
}

export interface BotMemorySearchDto {
  bot_id: string
  query: string
  hits: BotMemorySearchHitDto[]
  count: number
}

export interface BotMemoryImportFileInput {
  name: string
  content: string
}

export interface BotMemoryImportItemDto {
  name: string
  /** create / update / skip */
  action: string
  chars: number
  reason?: string
}

export interface BotMemoryImportPreviewDto {
  bot_id: string
  files: BotMemoryImportItemDto[]
  counts: Record<string, number>
  would_write: number
}

export interface BotMemoryImportApplyDto extends BotMemoryImportPreviewDto {
  ok: boolean
  applied: string[]
}

/** GET /api/bots 响应 */
export interface BotsResponseDto {
  bots: BotDto[]
  admin_bot_id?: string
}

/** GET /api/larkreg/status 响应 */
export interface LarkRegStatusDto {
  registered: boolean
  app_id?: string
}

/** GET /api/larkreg/poll：202 等待中 / 200 完成 */
export interface LarkRegPollDto {
  app_id?: string
  hint?: string
  error?: string
}

/** GET/POST /api/larkreg/config */
export interface LarkRegConfigDto {
  app_id?: string
  app_secret?: string
  verify_token?: string
  encrypt_key?: string
  event_mode?: 'longconn' | 'webhook'
  secret_set?: boolean
}

/** Skill / Command 补全源 */
export interface CompletionItemDto {
  name: string
  description: string
  dir: string
}

// ---------- Feedback P0（p0-design.md §5，wire 与 Go JSON tag 一致） ----------

/** FileChange 操作类型（后端 core.FileChange.Operation） */
export type FileOperationDto = 'create' | 'modify' | 'delete' | 'rename'

/** 派生的单文件变更（Agent 声明改了什么） */
export interface FileChangeDto {
  path: string
  operation: FileOperationDto
  turn: number
  tool_use_ids?: string[]
  status: 'pending' | 'success' | 'failed'
  additions?: number
  deletions?: number
}

/** 一个 Turn 的变更统计（规则生成） */
export interface ChangeSummaryDto {
  files: number
  additions: number
  deletions: number
  creates?: number
  deletes?: number
  modifies?: number
}

/** 单文件的累计增删（口径：baseline → 当前） */
export interface FileStatDto {
  path: string
  additions: number
  deletions: number
}

/**
 * 累计统计：合计 + 每路径明细。
 *
 * 明细与合计**出自同一次计算**，两者必须能对上 —— 「累计变化」列表里的行数
 * 如果另取一份（比如某单个 Turn 的回填值），就会出现「列表说 +1 -4、
 * 点开后那份 diff 是 +1 -3」这种同一面板给出两个结论的情况。
 */
export interface CumulativeSummaryDto extends ChangeSummaryDto {
  entries?: FileStatDto[]
}

/** Feedback 总览里的一个 Turn */
export interface TurnInfoDto {
  turn: number
  start_event_seq: number
  user_prompt?: string
  summary: ChangeSummaryDto
  changes?: FileChangeDto[]
}

/** Task 起始 baseline（git HEAD + dirty 快照记录） */
export interface TaskBaselineDto {
  head_sha?: string
  captured_at?: string
  dirty_paths?: string[]
}

/** Preview 生命周期状态 */
export type PreviewStateDto =
  | 'unavailable'
  | 'available'
  | 'starting'
  | 'running'
  | 'stopped'
  | 'error'

export interface FeedbackPreviewDto {
  state: PreviewStateDto
  framework?: string
  port?: number
  url?: string
}

/** GET /api/tasks/:id/feedback 响应 */
export interface FeedbackBundleDto {
  task_id: string
  baseline?: TaskBaselineDto
  turns: TurnInfoDto[]
  cumulative: CumulativeSummaryDto
  checkpoints: number[]
  preview?: FeedbackPreviewDto
}

/** GET /api/tasks/:id/feedback/diff 响应 */
export interface FeedbackDiffDto {
  path: string
  turn?: number
  operation: FileOperationDto
  diff: string
  additions: number
  deletions: number
  truncated: boolean
  binary: boolean
}

/** POST /api/tasks/:id/rewind 请求 */
export interface RewindRequestDto {
  to_turn: number
  scope?: 'code'
  /** P1：回退后自动重跑 checks + 重启 preview（Rewind → Verify） */
  verify?: boolean
}

/** POST /api/tasks/:id/rewind 响应 */
export interface RewindResponseDto {
  ok: boolean
  rewind_event_seq: number
  to_turn: number
  restored: string[]
  preview_stopped: boolean
  /** P1：verify=true 时的验证摘要 */
  verification?: RewindVerificationDto
}

/** GET /api/tasks/:id/preview/status 响应 */
export interface PreviewStatusDto {
  state: PreviewStateDto
  framework?: string
  port?: number
  error?: string
  /** 静态预览实际 serve 的目录（相对 worktree 根）；非 static 为空。ADR-0017 补记。 */
  dir?: string
  /** 权威约定目录（未启动时也返回），UI 空态直接展示，避免用户记路径。 */
  convention?: string
  /** unavailable 时可行动的提示（含"产物该放哪"）。 */
  hint?: string
  /** 疑似方案页（相对路径）；discovery 失败时用于指路。 */
  suspected?: string[]
}

/** GET /api/tasks/:id/artifacts 的单项：agent 产出、可直接打开的文件（ADR-0017 补记）。 */
export interface ArtifactDto {
  /** repo 相对路径（与 Change 列表同口径） */
  path: string
  /** 文件名，列表展示用 */
  name: string
  kind: 'html' | 'markdown' | 'image' | 'pdf' | 'code' | 'text'
  size?: number
  /** 最后产生它的 turn */
  turn?: number
  /** 打开 URL（服务端算好：目录内 html 走 preview，其余走 /file） */
  open: string
}

/** GET /api/tasks/:id/preview/attach 响应（P1：外链 + 二维码） */
export interface PreviewAttachDto {
  /** 隧道可达的外部预览 URL（含 token，勿外传） */
  url: string
  /** 二维码 PNG 端点（公开只读，可直接作 <img src>） */
  qr: string
}

// ---------- Feedback P1（p1-design.md §11，wire 与 Go JSON tag 一致） ----------

/** Check 状态机（后端 core.Check.Status） */
export type CheckStatusDto = 'pending' | 'running' | 'success' | 'failed' | 'skipped'

/** 一次可验证性检查（test/lint/build；agent 事件流复用或用户重跑） */
export interface CheckDto {
  id: string
  task_id: string
  /** Agent 自跑时归属的 Turn；重跑记录为 0 */
  turn?: number
  /** 人读命令名（如 "npm test"） */
  name: string
  /** 完整 shell 命令（sh -c 执行） */
  command: string
  /** agent = 事件流复用；rerun = 用户重跑 */
  origin: 'agent' | 'rerun'
  status: CheckStatusDto
  duration_ms?: number
  exit_code?: number
  /** 截断输出（保留尾部错误段） */
  output?: string
  started_at: string
  finished_at?: string
}

/** GET /api/tasks/:id/checks 响应 */
export interface ChecksResponseDto {
  checks: CheckDto[]
}

/** Outcome / Evidence 内嵌的 check 摘要 */
export interface CheckSummaryDto {
  id: string
  name: string
  status: CheckStatusDto
  exit_code?: number
}

/** Task 完成度（规则派生：completed | partial | failed） */
export type OutcomeStatusDto = 'completed' | 'partial' | 'failed'

/** 本 Task 发生过的回退（审计） */
export interface RewindInfoDto {
  to_turn: number
  restored: string[]
  at: string
}

/** GET /api/tasks/:id/outcome 响应（手机端主验收面） */
export interface TaskOutcomeDto {
  task_id: string
  status: OutcomeStatusDto
  changes: ChangeSummaryDto
  preview?: FeedbackPreviewDto
  checks: CheckSummaryDto[]
  /** failed checks + task.error + 末轮 is_error */
  issues: string[]
  rewinds: RewindInfoDto[]
  generated_at: string
}

/** Evidence 挂载层级 */
export type EvidenceScopeDto = 'task' | 'turn' | 'outcome'

/** GET /api/tasks/:id/evidence 响应（验证证据快照，随取随派生） */
export interface EvidenceDto {
  task_id: string
  scope: EvidenceScopeDto
  turn?: number
  preview?: FeedbackPreviewDto
  checks: CheckSummaryDto[]
  /** 末轮 is_error tool_result 数 */
  errors: number
  changes: ChangeSummaryDto
  /** 每文件一行摘要（如 "modify src/a.vue (+10 -2)"） */
  diff_brief: string[]
  /**
   * 与 `diff_brief` 同序的结构化版本 —— 概览页的「文件清单」靠它挂钩「打开」入口。
   * `kind` / `open` 只在文件属于产物类型（html / image / md / pdf）且仍在磁盘上时才有值。
   */
  files?: EvidenceFileDto[]
  created_at: string
}

/** Evidence 文件行：结构性事实 + （可选）产物打开通道 */
export interface EvidenceFileDto {
  path: string
  operation: string
  additions?: number
  deletions?: number
  /** html | markdown | image | pdf */
  kind?: string
  /** 可直接打开的 URL（html 在静态产物目录内时走 /preview，其余走 /file） */
  open?: string
}

// ---------- Feedback P2（p2-design.md §9，wire 与 Go JSON tag 一致） ----------
//
// 视觉采集（截图 / console / network）已于 2026-10-15 整体移除（ADR-0012/0013），
// 故此处不再有 ConsoleSummaryDto / NetworkSummaryDto / CaptureResponseDto。
// 采集服务源码留档在独立工程 pieqi-ui-test/services/visual-capture。

/** POST /api/tasks/:id/push 响应（Evidence Push） */
export interface PushResponseDto {
  ok: boolean
  kind: 'outcome' | 'evidence' | 'error'
  channel: string
}

/** GET /api/tasks/:id/approvals/:decisionId/diff 响应（前瞻性 Diff） */
export interface ApprovalDiffDto {
  path: string
  operation: FileOperationDto
  diff: string
  additions: number
  deletions: number
  truncated: boolean
  binary: boolean
  prospective: true
}

/** POST /api/tasks/:id/continue 响应（Evidence → Continue） */
export interface ContinueResponseDto {
  ok: boolean
  /** 后端组装出的续问 prompt（审计/回显） */
  appended_prompt: string
  event_seq: number
}

/** Rewind → Verify 验证摘要 */
export interface RewindVerificationDto {
  restored_files: number
  checks: CheckDto[]
  preview: { state: PreviewStateDto; url?: string }
}

/** 一个可选 agent（GET /api/agents 的元素，后端 agent.AgentInfo） */
export interface AgentDto {
  /** 业务名：claude / qoder —— 也是 POST /api/tasks 的 `agent` 取值 */
  name: string
  display_name: string
  description?: string
  /** 传输层描述（展示用） */
  transport?: string
  capabilities?: string[]
  /**
   * 该 agent 的传输是否具备图片入站通路（新建任务页据此显示加图入口）。
   *
   * 与 transport / capabilities 的区别：那两个是**展示用**文案，而这个字段是**判据**。
   * 由服务端按配置算出（后端 agent.AgentInfo.ImagePrompt）—— 前端不要自己按 agent 名
   * 硬编码，能力取决于配置（claude 走桥时有图片通路，配成 print 就没有）。
   *
   * true 只表示"能把图送出去"，不保证对端模型看得见图；真发不进去时后端会明确报错。
   */
  image_prompt?: boolean

  // ---- 结构化能力（后端 AgentInfo 的 JSON tag，2026-10-18）----
  //
  // 这些是**判据**：服务端按配置与实测结论算出，前端据此渲染（见 stores/agent 的
  // loadCatalog 原样搬运）。不要在前端按 agent 名自己推断 —— 那正是上面 ImagePrompt
  // 注释里记的教训（配置一改就与前端漂移）。

  /** goal 形态：`tool`（模型可见工具，dsh）/ `command`（斜杠命令 + Stop hook，claude）/ 缺省（不开放，qoder） */
  goal_mode?: 'tool' | 'command'
  /** goal 状态在 pieqi 里能否看见 */
  goal_state_visible?: boolean
  /** 是否支持「本会话内同类操作免审」 */
  session_always?: boolean
  /** 是否会下发可选模型清单（清单本身按需拉） */
  model_selectable?: boolean
  /** 建任务前可展示的 ACP 模式（空 = 新建页不显示 ModePicker） */
  modes?: ModeOptionDto[]
  /** 冷启动是否明显慢（dsh 实测 >90s） */
  cold_start_cold?: boolean
}

/** 对接支持列表项（设置页勾选源；含未启用） */
export interface SupportedAgentDto {
  name: string
  display_name: string
  description?: string
  transport?: string
}

/** GET /api/agents 响应 */
export interface AgentsResponseDto {
  /** 当前已启用（选择器用）；顺序 = settings.agents.enabled */
  agents: AgentDto[]
  /** 全量对接列表（设置页勾选源） */
  supported?: SupportedAgentDto[]
  /** 服务端默认 agent（目录首位；新任务页选择器初始选中项） */
  default: string
}

/**
 * GET /api/agents/:name/models 响应。
 *
 * 200 + models 非空：该 agent 提供了可选模型清单，前端展示下拉框。
 * 200 + models 为空：这个 agent 不支持外部指定模型（如 claude 的桥、未改造的 ACP agent），
 *   或它支持但本次没下发清单 —— 前端**隐藏**下拉框，不拦创建任务（不选 = 用 agent 自己的默认）。
 * 502 + error：**探测失败**（进程起不来 / 未登录 / profile 的模型配置失效）。
 *   这是服务端配置故障，前端只提示、不拦创建 —— 不选模型照样能跑，只是用不了"换模型"这个能力。
 */
export interface AgentModelsResponseDto {
  agent: string
  /** 该 agent 当前生效的选择值（未开过会话时缺省） */
  current?: string
  models: AgentModelDto[]
  /** 同一次探测捎带的 ACP 模式清单（空 = 该 agent 不暴露 mode） */
  modes?: ModeOptionDto[]
  /** 探测失败原因（仅在 502 时有值） */
  error?: string
}

/** 一个可选的模型。value 是**不透明串**，必须原样回传，前端不得解析或拼接。 */
export interface AgentModelDto {
  value: string
  name: string
  /** 分组名（如 dsh 的 magpie / deepseek-official） */
  group?: string
  description?: string
}

// ---------- 员工 P1-D：异常任务（TK-15 / AC-25.2） ----------

export type AbnormalTaskKind = 'stuck' | 'orphan' | string

export interface AbnormalTaskDto {
  id: string
  task_id?: string
  kind: AbnormalTaskKind
  kind_label?: string
  reason?: string
  reasons?: string[]
  status: string
  task_status?: string
  title?: string
  prompt?: string
  quiet_seconds?: number
  quiet_minutes?: number
  soft_stop_requested?: boolean
  disabled?: boolean
  default_action?: string
  detected_at?: string
}

export interface AbnormalTasksResponseDto {
  abnormal_tasks?: AbnormalTaskDto[]
  items?: AbnormalTaskDto[]
  total?: number
}

export interface AbnormalActionResultDto {
  ok: boolean
  action: string
  task_id: string
  status?: string
  removed?: boolean
  disabled?: boolean
  soft_stop_requested?: boolean
  task_status?: string
  item?: AbnormalTaskDto
}

export interface AbnormalBatchItemResultDto {
  id: string
  kind: string
  action: string
  status: string
  task_status?: string
  disabled?: boolean
  removed?: boolean
  soft_stop_requested?: boolean
  error?: string
}

export interface AbnormalBatchDisposeResultDto {
  ok: boolean
  action: string
  results?: AbnormalBatchItemResultDto[]
  soft_stopped?: string[]
  recycled?: string[]
  hard_stopped?: string[]
  abnormal_tasks?: AbnormalTaskDto[]
  items?: AbnormalTaskDto[]
  total?: number
}

export interface McpTestResultDto {
  ok: boolean
  latency_ms?: number
  tools?: { name: string; description?: string; readonly?: boolean }[]
  error?: string
}

// ---------- 员工 P1-D：Web 对话 / 上下文 / 轨迹（TK-13 / TK-14 / TK-18） ----------

/** POST /api/bots/:id/chat 可操作错误卡里的修复入口 */
export interface BotChatActionDto {
  label: string
  route: string
}

/** POST /api/bots/:id/chat 响应（accepted / replayed；错误由 ApiError.body 携带） */
export interface BotChatResponseDto {
  status: string
  code?: string
  reply?: string
  error?: string
  action?: BotChatActionDto
  task?: TaskDto
  chat_id?: string
  conversation_id?: string
  topic_id?: string
  turn_id?: string
  replayed?: boolean
}

/** POST /api/bots/:id/chat/decision 请求体（L2 允许一次 / 拒绝；重复幂等） */
export interface BotChatDecisionRequestDto {
  task_id?: string
  decision_id?: string
  choice: 'approve' | 'deny'
  conversation_id?: string
  chat_id?: string
}

/** POST /api/bots/:id/chat/decision 响应 */
export interface BotChatDecisionResponseDto {
  ok: boolean
  code?: string
  reply?: string
  error?: string
  task_id?: string
  decision_id?: string
  already_settled?: boolean
  action?: BotChatActionDto
}

/** POST /api/bots/:id/memory/entries 响应（建议芯片「设为员工记忆」） */
export interface BotMemoryEntryResponseDto {
  ok: boolean
  bot_id: string
  tier: string
  owner_key?: string
}

/** GET /api/bots/:id/context 记忆文件清单项（只读，不含正文） */
export interface BotContextMemoryFileDto {
  name: string
  tier: string
  daily: boolean
  chars: number
  updated_at?: string
}

/** GET /api/bots/:id/context 最近活动项 */
export interface BotContextActivityItemDto {
  id: string
  status: string
  title?: string
  summary?: string
  origin_channel?: string
  origin_chat_id?: string
  origin_identity?: string
  created_at: string
  updated_at: string
  finished_at?: string
}

/** GET /api/bots/:id/trajectory?format=json 单段轨迹（按执行顺序） */
export interface BotTrajectorySegmentDto {
  index: number
  task_id?: string
  kind: string
  title: string
  text: string
  /** 该段到下一段的耗时（毫秒） */
  duration_ms: number
  seq?: number
  at?: string
  superseded?: boolean
  superseded_by_task_id?: string
  attempt?: number
}

/** GET /api/bots/:id/trajectory?format=json 轨迹导出（只读） */
export interface BotTrajectoryExportDto {
  bot_id?: string
  task_id?: string
  conversation_id?: string
  generated_at?: string
  segments: BotTrajectorySegmentDto[]
  total: number
  offset: number
  limit: number
  has_more: boolean
  next_offset?: number
  read_only: boolean
}

export interface BotContextDto {
  bot_id: string
  read_only: boolean
  scope: {
    owner_key?: string
    identity?: string
    conversationId?: string
    channel?: string
    chat_type?: string
    source?: string
  }
  prompt: {
    blocks: BotPromptBlockDto[]
    total_chars: number
    prompt: string
  }
  blocks?: BotPromptBlockDto[]
  total_chars?: number
  tools: {
    agent?: string
    model?: string
    mcp_bindings: McpServerDto[]
    readonly_mcp_tools: string[]
  }
  sandbox: { enabled: boolean; mode: string }
  channel: {
    channel: string
    name: string
    bound: boolean
    app_id?: string
    disabled: boolean
    role?: string
    channel_enabled: boolean
    ready: boolean
  }
  memory: {
    owner_key?: string
    files: BotContextMemoryFileDto[]
    count: number
  }
  activity: {
    recent: BotContextActivityItemDto[]
    count: number
    total: number
    limit: number
  }
}
