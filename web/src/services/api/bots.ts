// Bots API：IM 机器人绑定记录（复数，D1 定案）。
//
// 鉴权分层（见 internal/api/router.go）：
//   - GET  ：与 /api 同套鉴权 —— 手机 / PWA 在外网也要能看列表；
//   - 写   ：BindOpGate（仅内网）—— 绑定是高风险操作。
// 因此读写失败的原因不同：外网下**读**能成功、**写**会 403。

import { request } from './client'
import type {
  BotDto,
  BotsResponseDto,
  BotRoleDto,
  BotExecConfigDto,
  BotPromptPreviewDto,
  BotRoleTemplateDto,
  BotActivityStatsDto,
  BotChannelHealthDto,
  McpServerDto,
  McpTestResultDto,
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
  McpServerDto,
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
export async function getBotPromptPreview(id: string): Promise<BotPromptPreviewDto> {
  return request<BotPromptPreviewDto>(`/bots/${encodeURIComponent(id)}/prompt-preview`)
}

/** POST /api/bots/:id/debug：页面调试真跑（D7；OriginChannel=debug，不进会话统计） */
export async function debugBot(id: string, message: string): Promise<{ id: string; status: string }> {
  const r = await request<{ task: { id: string; status: string } }>(`/bots/${encodeURIComponent(id)}/debug`, {
    method: 'POST',
    body: { message },
  })
  return r.task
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

/** GET /api/mcp-servers：MCP 注册表（secret env 已脱敏） */
export async function listMcpServers(): Promise<McpServerDto[]> {
  const r = await request<{ servers?: McpServerDto[] }>('/mcp-servers', { quiet401: true })
  return r.servers ?? []
}

/** POST /api/mcp-servers/:id/test：测试连接（延迟 + 工具清单 + 可读错误） */
export async function testMcpServer(id: string): Promise<McpTestResultDto> {
  return request<McpTestResultDto>(`/mcp-servers/${encodeURIComponent(id)}/test`, { method: 'POST' })
}

/** DELETE /api/mcp-servers/:id：删除并解除所有员工绑定 */
export async function deleteMcpServer(id: string): Promise<void> {
  await request(`/mcp-servers/${encodeURIComponent(id)}`, { method: 'DELETE' })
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
