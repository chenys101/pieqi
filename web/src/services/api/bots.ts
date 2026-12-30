// Bots API：IM 机器人绑定记录（复数，D1 定案）。
//
// 鉴权分层（见 internal/api/router.go）：
//   - GET  ：与 /api 同套鉴权 —— 手机 / PWA 在外网也要能看列表；
//   - 写   ：BindOpGate（仅内网）—— 绑定是高风险操作。
// 因此读写失败的原因不同：外网下**读**能成功、**写**会 403。

import { request, requestBinaryBody, requestBlob } from './client'
import type {
  BotDto,
  BotsResponseDto,
  BotRoleDto,
  BotExecConfigDto,
  BotPromptPreviewDto,
  BotRoleTemplateDto,
  BotActivityStatsDto,
  BotChannelHealthDto,
  BotHealthResponseDto,
  BotModelTestResultDto,
  BotChannelTestResultDto,
  BotMemoryListDto,
  BotMemoryFileDetailDto,
  BotMemorySectionEditDto,
  BotMemorySearchDto,
  BotMemoryImportFileInput,
  BotMemoryImportPreviewDto,
  BotMemoryImportApplyDto,
  BotChatResponseDto,
  BotChatDecisionRequestDto,
  BotChatDecisionResponseDto,
  BotMemoryEntryResponseDto,
  BotContextDto,
  BotTrajectoryExportDto,
  McpServerDto,
  McpServerInput,
  McpTestResultDto,
  TaskGroupDto,
  TaskSummaryDto,
} from '@/types/api'

// 组件按需引用 DTO 类型时统一从本模块取
export type {
  BotDto,
  BotRoleDto,
  BotExecConfigDto,
  BotPromptPreviewDto,
  BotRoleTemplateDto,
  BotActivityStatsDto,
  BotChannelHealthDto,
  BotHealthResponseDto,
  BotModelTestResultDto,
  BotChannelTestResultDto,
  BotMemoryListDto,
  BotMemoryFileDetailDto,
  BotMemorySectionEditDto,
  BotMemorySearchDto,
  BotMemoryImportFileInput,
  BotMemoryImportPreviewDto,
  BotMemoryImportApplyDto,
  BotChatResponseDto,
  BotChatDecisionResponseDto,
  BotContextDto,
  BotTrajectoryExportDto,
  McpServerDto,
  McpServerInput,
  McpTestResultDto,
}

/** GET /api/bots：列表（按创建时间升序）+ 管理员 id */
export async function listBots(): Promise<BotsResponseDto> {
  return request<BotsResponseDto>('/bots', { quiet401: true })
}

/** POST /api/bots：非设备流创建（手动配置 / 其他渠道） */
export async function createBot(input: {
  channel: string
  name?: string
  sysPrompt?: string
  appId?: string
  /** 预置角色模板 id（qa / review / req）；未知模板服务端 400 且不落盘 */
  roleTemplate?: string
}): Promise<BotDto> {
  const r = await request<{ bot: BotDto }>('/bots', {
    method: 'POST',
    body: {
      channel: input.channel,
      name: input.name,
      sys_prompt: input.sysPrompt,
      app_id: input.appId,
      role_template: input.roleTemplate,
    },
  })
  return r.bot
}

/**
 * PATCH /api/bots/:id：补丁语义 —— 只传要改的字段。
 *
 * `execConfig` 是**整体替换**（服务端 nil = 不改，非 nil = 整个对象覆盖）：
 * 传进来就必须带齐五键，漏字段会被当成显式清空。保存表单因此总是发全量快照。
 * 非法 project_path 由服务端返回 400，配置不落盘（AC-1.2）。
 */
export async function updateBot(
  id: string,
  patch: { name?: string; sysPrompt?: string; role?: BotRoleDto; execConfig?: BotExecConfigDto },
): Promise<BotDto> {
  const body: Record<string, unknown> = {}
  if (patch.name !== undefined) body.name = patch.name
  if (patch.sysPrompt !== undefined) body.sys_prompt = patch.sysPrompt
  if (patch.role !== undefined) body.role = patch.role
  if (patch.execConfig !== undefined) body.exec_config = patch.execConfig
  const r = await request<{ bot: BotDto }>(`/bots/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body,
  })
  return r.bot
}

/** DELETE /api/bots/:id：解绑（同时重建运行中的实例） */
export async function deleteBot(id: string): Promise<void> {
  await request(`/bots/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

/** GET /api/bots/:id/prompt：内网明文回显（39bcf023 AC-4.4；外网 403） */
export async function getBotPrompt(id: string): Promise<string> {
  const r = await request<{ sys_prompt: string }>(`/bots/${encodeURIComponent(id)}/prompt`)
  return r.sys_prompt
}

/** GET /api/bots/:id/prompt-preview：提示词组装预览（内网；与建任务注入同源） */
export async function getBotPromptPreview(
  id: string,
  scope?: { conversationId?: string; ownerKey?: string; channel?: string; chatType?: string },
): Promise<BotPromptPreviewDto> {
  const params = new URLSearchParams()
  if (scope?.conversationId) params.set('conversationId', scope.conversationId)
  if (scope?.ownerKey) params.set('owner_key', scope.ownerKey)
  if (scope?.channel) params.set('channel', scope.channel)
  if (scope?.chatType) params.set('chat_type', scope.chatType)
  const q = params.toString()
  return request<BotPromptPreviewDto>(`/bots/${encodeURIComponent(id)}/prompt-preview${q ? `?${q}` : ''}`)
}

/** POST /api/bots/:id/debug：页面调试真跑（D7；OriginChannel=debug，不进会话统计） */
export async function debugBot(id: string, message: string): Promise<{ id: string; status: string }> {
  const r = await request<{ task: { id: string; status: string } }>(`/bots/${encodeURIComponent(id)}/debug`, {
    method: 'POST',
    body: { message },
  })
  return r.task
}

// ---------- 员工对话（P1-D / AC-22.1～22.5 / AC-28.1） ----------

/**
 * POST /api/bots/:id/chat：Web 对话唯一入口（与飞书同走 bot_flow）。
 * 失败响应（409/403/404 等）由 ApiError.body 携带 {error, code, action:{label,route}}，
 * 调用方据此渲染可操作错误卡。
 */
export async function chatWithBot(
  id: string,
  input: { message: string; conversationId?: string; chatId?: string; model?: string; messageId?: string },
): Promise<BotChatResponseDto> {
  return request<BotChatResponseDto>(`/bots/${encodeURIComponent(id)}/chat`, {
    method: 'POST',
    body: {
      message: input.message,
      conversation_id: input.conversationId || undefined,
      chat_id: input.chatId || undefined,
      model: input.model || undefined,
      message_id: input.messageId || undefined,
    },
  })
}

/**
 * POST /api/bots/:id/chat/decision：对话内嵌审批（L2 允许一次 / 拒绝）。
 * 重复 approve/deny 幂等（200 already_settled）；L3 返回 403 pwa_required。
 */
export async function decideBotChat(
  id: string,
  input: BotChatDecisionRequestDto,
): Promise<BotChatDecisionResponseDto> {
  return request<BotChatDecisionResponseDto>(`/bots/${encodeURIComponent(id)}/chat/decision`, {
    method: 'POST',
    body: {
      task_id: input.task_id || undefined,
      decision_id: input.decision_id || undefined,
      choice: input.choice,
      conversation_id: input.conversation_id || undefined,
      chat_id: input.chat_id || undefined,
    },
  })
}

/** POST /api/bots/:id/memory/entries：写入一条 PERSONAL 记忆（建议芯片「设为员工记忆」） */
export async function addBotMemoryEntry(
  id: string,
  text: string,
  ownerKey?: string,
): Promise<BotMemoryEntryResponseDto> {
  return request<BotMemoryEntryResponseDto>(`/bots/${encodeURIComponent(id)}/memory/entries`, {
    method: 'POST',
    body: { text, owner_key: ownerKey || undefined },
  })
}

/** GET /api/bots/:id/context：上下文检查器（只读聚合；按会话 / owner 作用域） */
export async function getBotContext(
  id: string,
  scope?: { conversationId?: string; ownerKey?: string },
): Promise<BotContextDto> {
  const params = new URLSearchParams()
  if (scope?.conversationId) params.set('conversationId', scope.conversationId)
  if (scope?.ownerKey) params.set('owner_key', scope.ownerKey)
  const q = params.toString()
  return request<BotContextDto>(`/bots/${encodeURIComponent(id)}/context${q ? `?${q}` : ''}`)
}

/** GET /api/bots/:id/trajectory?format=json：结构化轨迹（含每段耗时；只读） */
export async function getBotTrajectory(
  id: string,
  selector: { taskId?: string; conversationId?: string },
): Promise<BotTrajectoryExportDto> {
  const params = new URLSearchParams()
  if (selector.taskId) params.set('task_id', selector.taskId)
  if (selector.conversationId) params.set('conversation_id', selector.conversationId)
  params.set('format', 'json')
  return request<BotTrajectoryExportDto>(`/bots/${encodeURIComponent(id)}/trajectory?${params.toString()}`)
}

/** GET /api/bots/:id/trajectory：轨迹导出（纯文本附件；只读） */
export async function exportBotTrajectory(
  id: string,
  selector: { taskId?: string; conversationId?: string },
): Promise<{ blob: Blob; filename: string }> {
  const params = new URLSearchParams()
  if (selector.taskId) params.set('task_id', selector.taskId)
  if (selector.conversationId) params.set('conversation_id', selector.conversationId)
  return requestBlob(`/bots/${encodeURIComponent(id)}/trajectory?${params.toString()}`)
}

/**
 * 员工对话左侧会话列表：取任务轻量视图按员工过滤。
 *
 * 返回原始 TaskSummaryDto（含 event_count / origin_chat_id / model），
 * 供对话页按会话分组、显示消息数与按需拉取 detail 事件流。
 */
export async function listBotChatSessions(botId: string): Promise<TaskSummaryDto[]> {
  const r = await request<{ projects?: TaskGroupDto[] }>('/tasks', { quiet401: true })
  const out: TaskSummaryDto[] = []
  for (const g of r.projects ?? []) {
    for (const t of g.tasks ?? []) {
      if (t.origin_bot_id === botId) out.push(t)
    }
  }
  if (out.length) return out
  // 兼容按 /api/sessions 服务的部署/夹具：activity 页同款会话视图（按员工过滤、服务端分页）。
  try {
    const s = await request<{
      sessions?: {
        id: string
        title?: string
        status?: string
        model?: string
        channel?: string
        origin_channel?: string
        created_at?: string
        updated_at?: string
      }[]
    }>(`/sessions?bot_id=${encodeURIComponent(botId)}&page_size=100`, { quiet401: true })
    for (const it of s.sessions ?? []) {
      if (!it?.id) continue
      out.push({
        id: it.id,
        source: 'im',
        project_id: '',
        project_path: '',
        worktree_path: '',
        claude_session_id: '',
        status: (it.status || 'completed') as TaskSummaryDto['status'],
        prompt: '',
        title: it.title || it.id,
        model: it.model || '',
        origin_channel: it.origin_channel || 'web',
        origin_bot_id: botId,
        origin_chat_id: it.id,
        created_at: it.created_at || '',
        updated_at: it.updated_at || it.created_at || '',
        event_count: 1,
      } as TaskSummaryDto)
    }
  } catch {
    /* /api/sessions 不可用时保持空列表 */
  }
  return out
}

/** PATCH /api/sessions/:id：原地改会话默认模型并落盘 */
export async function updateSessionModel(id: string, model: string): Promise<{ task?: { id: string; model?: string } }> {
  return request(`/sessions/${encodeURIComponent(id)}`, { method: 'PATCH', body: { model } })
}

/** GET /api/bots/role-templates：预置角色模板（数据问答 / 代码审查 / 需求助手；P1-C） */
export async function listBotRoleTemplates(): Promise<BotRoleTemplateDto[]> {
  const r = await request<{ templates?: BotRoleTemplateDto[]; role_templates?: BotRoleTemplateDto[] }>(
    '/bots/role-templates',
    { quiet401: true },
  )
  return r.templates ?? r.role_templates ?? []
}

/** GET /api/bots/:id/activity：最近 N 条终态与成功率（Web 对话与飞书同口径，无 debug 隔离） */
export async function getBotActivity(id: string, limit?: number): Promise<BotActivityStatsDto> {
  const q = limit ? `?limit=${encodeURIComponent(String(limit))}` : ''
  const r = await request<{ activity: BotActivityStatsDto }>(
    `/bots/${encodeURIComponent(id)}/activity${q}`,
    { quiet401: true },
  )
  return r.activity
}

/** GET /api/bots/:id/channel-health：渠道运行态与最近重连窗口 */
export async function getBotChannelHealth(id: string): Promise<BotChannelHealthDto> {
  const r = await request<{ health: BotChannelHealthDto }>(
    `/bots/${encodeURIComponent(id)}/channel-health`,
    { quiet401: true },
  )
  return r.health
}

/** GET /api/bots/:id/health：聚合健康诊断（4 项检查，实时计算） */
export async function getBotHealth(id: string): Promise<BotHealthResponseDto> {
  return request<BotHealthResponseDto>(`/bots/${encodeURIComponent(id)}/health`, { quiet401: true })
}

/** POST /api/bots/:id/test-model：模型单项测试（延迟 / 可用性；失败可读） */
export async function testBotModel(
  id: string,
  input?: { model?: string; agent?: string },
): Promise<BotModelTestResultDto> {
  return request<BotModelTestResultDto>(`/bots/${encodeURIComponent(id)}/test-model`, {
    method: 'POST',
    body: { model: input?.model || undefined, agent: input?.agent || undefined },
  })
}

/** POST /api/bots/:id/test-channel：渠道单项测试（延迟 / 可用性；失败可读） */
export async function testBotChannel(id: string): Promise<BotChannelTestResultDto> {
  return request<BotChannelTestResultDto>(`/bots/${encodeURIComponent(id)}/test-channel`, {
    method: 'POST',
    body: {},
  })
}

/** GET /api/mcp-servers：MCP 注册表（secret env 已脱敏） */
export async function listMcpServers(): Promise<McpServerDto[]> {
  const r = await request<{ servers?: McpServerDto[] }>('/mcp-servers', { quiet401: true })
  return r.servers ?? []
}

/** POST /api/mcp-servers/:id/test：测试连接（延迟 + 工具清单 + 可读错误） */
export async function testMcpServer(id: string): Promise<McpTestResultDto> {
  return request<McpTestResultDto>(`/mcp-servers/${encodeURIComponent(id)}/test`, { method: 'POST' })
}

/** POST /api/mcp-servers：新增 MCP server（secret env 由后端脱敏回显） */
export async function createMcpServer(input: McpServerInput): Promise<McpServerDto> {
  const r = await request<{ server: McpServerDto }>('/mcp-servers', {
    method: 'POST',
    body: input,
  })
  return r.server
}

/** PUT/PATCH /api/mcp-servers/:id：更新或启停（缺省字段保持原值） */
export async function updateMcpServer(id: string, input: McpServerInput): Promise<McpServerDto> {
  const r = await request<{ server: McpServerDto }>(`/mcp-servers/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: input,
  })
  return r.server
}

/** DELETE /api/mcp-servers/:id：删除并解除所有员工绑定 */
export async function deleteMcpServer(id: string): Promise<void> {
  await request(`/mcp-servers/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

// ---------- 员工记忆（P1-A / AC-12.1 / AC-23.3） ----------

/** GET /api/bots/:id/memory：记忆文件列表（无文件时 empty=true） */
export async function listBotMemory(id: string): Promise<BotMemoryListDto> {
  return request<BotMemoryListDto>(`/bots/${encodeURIComponent(id)}/memory`)
}

/** GET /api/bots/:id/memory/file?name=&heading=：原文 + 章节（可选单章节） */
export async function getBotMemoryFile(
  id: string,
  name: string,
  heading?: string,
): Promise<BotMemoryFileDetailDto> {
  const params = new URLSearchParams({ name })
  if (heading) params.set('heading', heading)
  return request<BotMemoryFileDetailDto>(
    `/bots/${encodeURIComponent(id)}/memory/file?${params.toString()}`,
  )
}

/** PUT /api/bots/:id/memory/section：按 ## 章节编辑（多匹配 409 / 无匹配 404，均不写） */
export async function editBotMemorySection(
  id: string,
  file: string,
  heading: string,
  content: string,
): Promise<BotMemorySectionEditDto> {
  return request<BotMemorySectionEditDto>(`/bots/${encodeURIComponent(id)}/memory/section`, {
    method: 'PUT',
    body: { file, heading, content },
  })
}

/** GET /api/bots/:id/memory/search?q=：关键词检索（无命中空数组） */
export async function searchBotMemory(
  id: string,
  q: string,
  ownerKey?: string,
): Promise<BotMemorySearchDto> {
  const params = new URLSearchParams({ q })
  if (ownerKey) params.set('owner_key', ownerKey)
  return request<BotMemorySearchDto>(
    `/bots/${encodeURIComponent(id)}/memory/search?${params.toString()}`,
  )
}

/** GET /api/bots/:id/memory/export：导出记忆 ZIP */
export async function exportBotMemory(id: string): Promise<{ blob: Blob; filename: string }> {
  return requestBlob(`/bots/${encodeURIComponent(id)}/memory/export`)
}

/** 导入载荷：JSON 对象（files 数组/映射）或原始 ZIP Blob */
export type BotMemoryImportPayload = { files: BotMemoryImportFileInput[] } | Record<string, unknown> | Blob

async function postBotMemoryImport<T>(path: string, payload: BotMemoryImportPayload): Promise<T> {
  if (typeof Blob !== 'undefined' && payload instanceof Blob) {
    // ZIP 原始体：与导出 ZIP 对打，直接回传字节（Content-Type: application/zip）。
    return requestBinaryBody<T>(path, payload, 'application/zip')
  }
  return request<T>(path, { method: 'POST', body: payload })
}

/** POST /api/bots/:id/memory/import/preview：干跑分类 create/update/skip，不写任何文件 */
export async function previewBotMemoryImport(
  id: string,
  payload: BotMemoryImportPayload,
): Promise<BotMemoryImportPreviewDto> {
  return postBotMemoryImport<BotMemoryImportPreviewDto>(
    `/bots/${encodeURIComponent(id)}/memory/import/preview`,
    payload,
  )
}

/** POST /api/bots/:id/memory/import/apply：确认后原子应用 */
export async function applyBotMemoryImport(
  id: string,
  payload: BotMemoryImportPayload,
): Promise<BotMemoryImportApplyDto> {
  return postBotMemoryImport<BotMemoryImportApplyDto>(
    `/bots/${encodeURIComponent(id)}/memory/import/apply`,
    payload,
  )
}

/** 渠道标签（渠道是机器人的**属性**，写在名字前半截 —— 不是分组） */
export function channelLabel(ch: BotDto['channel']): string {
  switch (ch) {
    case 'lark':
      return '飞书'
    case 'wecom':
      return '企业微信'
    case 'wechat':
      return '微信'
    default:
      return ch
  }
}
