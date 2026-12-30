// 会话管理 API（员工 P1-D / TK-17 / TK-22 / AC-27.1 / AC-6.2）。
//
// GET /api/sessions：按员工 / 渠道 / 来源筛选 + 标题 / ID 搜索 + 服务端分页；
// PATCH /api/sessions/:id：原地改默认模型并落盘。

import { request } from './client'
import type { SessionItemDto, SessionsResponseDto } from '@/types/api'

export interface ListSessionsParams {
  botId?: string
  channel?: string
  source?: string
  q?: string
  page?: number
  pageSize?: number
}

/** GET /api/sessions：服务端筛选 / 搜索 / 分页 */
export async function listSessions(params: ListSessionsParams = {}): Promise<SessionsResponseDto> {
  const query = new URLSearchParams()
  if (params.botId) query.set('bot_id', params.botId)
  if (params.channel) query.set('channel', params.channel)
  if (params.source) query.set('source', params.source)
  if (params.q && params.q.trim()) query.set('q', params.q.trim())
  if (params.page && params.page > 0) query.set('page', String(params.page))
  if (params.pageSize && params.pageSize > 0) query.set('page_size', String(params.pageSize))
  const qs = query.toString()
  return request<SessionsResponseDto>(`/sessions${qs ? `?${qs}` : ''}`, { quiet401: true })
}

/** PATCH /api/sessions/:id：原地改会话默认模型并落盘 */
export async function patchSessionModel(
  id: string,
  model: string,
): Promise<{ ok?: boolean; changed?: boolean; model?: string; session?: SessionItemDto }> {
  return request(`/sessions/${encodeURIComponent(id)}`, { method: 'PATCH', body: { model } })
}
