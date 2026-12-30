// 员工对话分段与分组纯逻辑（TK-18 / AC-22.1 / AC-22.3）。
//
// 输入全部是后端 DTO（TaskDto / TaskEventDto / TaskSummaryDto），输出是界面可直接
// 渲染的稳定结构 —— 放在纯函数里是为了让分段（思考 / 工具卡 / 正文 + 每段耗时）
// 和日期分组（置顶 / 今天 / 昨天 / 近 7 天）可被单测覆盖，不依赖 DOM 尺寸。

import type { TaskDto, TaskEventDto, TaskStatusDto, TaskSummaryDto } from '@/types/api'
import { truncateTitle } from '@/utils/format'

export interface ChatThinkingSegment {
  kind: 'thinking'
  text: string
  durationMs: number
}

export interface ChatToolSegment {
  kind: 'tool'
  id: string
  toolName: string
  inputRaw: string
  result: string
  isError: boolean
  status: 'done' | 'error' | 'pending'
  durationMs: number
}

export interface ChatTextSegment {
  kind: 'text'
  text: string
  durationMs: number
}

export type ChatSegment = ChatThinkingSegment | ChatToolSegment | ChatTextSegment

export interface ChatMessage {
  id: string
  role: 'user' | 'assistant'
  taskId: string
  text: string
  createdAt?: string
  status: TaskStatusDto
  sourceLabel: string
  segments: ChatSegment[]
}

export interface ChatConversation {
  /** 会话分组键：origin_chat_id（没有则退化为任务 id） */
  id: string
  chatId: string
  title: string
  /** 最近一条任务（用于拉详情 / 改模型 / 轨迹） */
  taskId: string
  taskIds: string[]
  updatedAt: string
  createdAt: string
  messageCount: number
  model: string
  sourceChannel: string
  status: TaskStatusDto
}

export type ConversationBucketKey = 'pinned' | 'today' | 'yesterday' | 'last7' | 'earlier'

export interface ConversationBucket<T> {
  key: ConversationBucketKey
  label: string
  items: T[]
}

export function sourceLabel(originChannel?: string): string {
  switch ((originChannel || '').trim().toLowerCase()) {
    case 'lark':
    case 'feishu':
      return '飞书'
    case 'wecom':
      return '企业微信'
    case 'wechat':
      return '微信'
    case 'web':
    case 'web_chat':
    case 'web-chat':
    case 'debug':
      return 'Web 对话'
    default:
      return originChannel ? originChannel : 'Web 对话'
  }
}

export function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0s'
  return `${(ms / 1000).toFixed(1)}s`
}

function eventTypes(task: TaskDto): TaskEventDto[] {
  const events = Array.isArray(task.events) ? [...task.events] : []
  return events.sort((a, b) => {
    if (a.seq > 0 && b.seq > 0 && a.seq !== b.seq) return a.seq - b.seq
    return (Date.parse(a.at) || 0) - (Date.parse(b.at) || 0)
  })
}

function eventDurationMs(task: TaskDto, events: TaskEventDto[], index: number): number {
  const start = Date.parse(events[index]?.at ?? '')
  if (Number.isNaN(start)) return 0
  let end = Number.NaN
  for (let j = index + 1; j < events.length; j++) {
    const t = Date.parse(events[j]?.at ?? '')
    if (!Number.isNaN(t)) {
      end = t
      break
    }
  }
  if (Number.isNaN(end)) {
    const fin = Date.parse(task.finished_at ?? '')
    if (!Number.isNaN(fin)) end = fin
  }
  if (Number.isNaN(end)) {
    const upd = Date.parse(task.updated_at ?? '')
    if (!Number.isNaN(upd)) end = upd
  }
  if (Number.isNaN(end)) return 0
  return Math.max(0, end - start)
}

function rawInput(raw: unknown): string {
  if (raw === undefined || raw === null) return ''
  if (typeof raw === 'string') return raw
  try {
    return JSON.stringify(raw)
  } catch {
    return String(raw)
  }
}

/**
 * 把一条任务的事件流切成用户消息 + AI 消息：
 * - 用户事件 → user 消息；
 * - 思考 / 工具调用 / 正文 → 紧随其后的 assistant 消息分段；
 * - tool_result 按 tool_use_id（或同名最近一次未配对）并回工具卡，不单独成气泡；
 * - 事件之间 / 末段到终态的间隔即该段耗时。
 */
export function buildChatMessages(tasks: TaskDto[]): ChatMessage[] {
  const ordered = [...tasks].sort((a, b) => {
    const ca = Date.parse(a.created_at) || 0
    const cb = Date.parse(b.created_at) || 0
    if (ca !== cb) return ca - cb
    return a.id.localeCompare(b.id)
  })
  const out: ChatMessage[] = []
  for (const task of ordered) {
    const events = eventTypes(task)
    const label = sourceLabel(task.origin_channel)
    const status = task.status
    let turn = 0
    let current: ChatMessage | null = null
    const toolsById = new Map<string, ChatToolSegment>()
    const lastToolByName = new Map<string, ChatToolSegment>()

    const ensureAssistant = (): ChatMessage => {
      if (current) return current
      current = {
        id: `${task.id}:a${turn}`,
        role: 'assistant',
        taskId: task.id,
        text: '',
        createdAt: task.created_at,
        status,
        sourceLabel: label,
        segments: [],
      }
      out.push(current)
      return current
    }

    if (events.length === 0) {
      if (task.output) {
        const assistant = ensureAssistant()
        assistant.segments.push({ kind: 'text', text: task.output, durationMs: 0 })
      } else if (status === 'pending' || status === 'running') {
        ensureAssistant()
      }
      continue
    }

    events.forEach((ev, i) => {
      const dur = eventDurationMs(task, events, i)
      if (ev.type === 'user') {
        turn++
        current = null
        out.push({
          id: `${task.id}:u${turn}`,
          role: 'user',
          taskId: task.id,
          text: ev.text || '',
          createdAt: ev.at,
          status,
          sourceLabel: label,
          segments: [],
        })
        return
      }
      if (ev.type === 'thinking') {
        const assistant = ensureAssistant()
        assistant.segments.push({ kind: 'thinking', text: ev.text || '', durationMs: dur })
        return
      }
      if (ev.type === 'tool_use') {
        const assistant = ensureAssistant()
        const tool: ChatToolSegment = {
          kind: 'tool',
          id: ev.tool_use_id || `${task.id}:tool:${i}`,
          toolName: ev.tool_name || 'tool',
          inputRaw: rawInput(ev.input),
          result: '',
          isError: false,
          status: 'pending',
          durationMs: dur,
        }
        assistant.segments.push(tool)
        if (ev.tool_use_id) toolsById.set(ev.tool_use_id, tool)
        if (ev.tool_name) lastToolByName.set(ev.tool_name, tool)
        return
      }
      if (ev.type === 'tool_result') {
        const assistant = ensureAssistant()
        let tool: ChatToolSegment | undefined
        if (ev.tool_use_id) tool = toolsById.get(ev.tool_use_id)
        if (!tool && ev.tool_use_id) {
          // result 先于 use 到达（少见）：按 tool_use_id 补一张卡
          tool = {
            kind: 'tool',
            id: ev.tool_use_id,
            toolName: ev.tool_name || 'tool',
            inputRaw: '',
            result: '',
            isError: false,
            status: 'pending',
            durationMs: 0,
          }
          assistant.segments.push(tool)
          toolsById.set(ev.tool_use_id, tool)
        }
        if (!tool && ev.tool_name) tool = lastToolByName.get(ev.tool_name)
        if (!tool) {
          tool = {
            kind: 'tool',
            id: `${task.id}:toolresult:${i}`,
            toolName: ev.tool_name || 'tool',
            inputRaw: '',
            result: '',
            isError: false,
            status: 'pending',
            durationMs: 0,
          }
          assistant.segments.push(tool)
        }
        tool.result = ev.result ?? ev.text ?? ''
        tool.isError = !!ev.is_error
        tool.status = ev.is_error ? 'error' : 'done'
        tool.durationMs = Math.max(tool.durationMs, dur)
        return
      }
      if (ev.type === 'text') {
        const assistant = ensureAssistant()
        assistant.segments.push({ kind: 'text', text: ev.text || '', durationMs: dur })
      }
    })

    // 没有正文分段但任务失败：把错误挂到该轮 AI 消息上，避免只有一个空气泡。
    if (current && status === 'failed' && task.error) {
      const hasText = (current as ChatMessage).segments.some((s) => s.kind === 'text')
      if (!hasText) {
        ;(current as ChatMessage).segments.push({ kind: 'text', text: task.error, durationMs: 0 })
      }
    }
    // 只有用户消息且任务处于活跃态：占位 assistant 气泡用于显示阶段提示。
    if (!current && (status === 'pending' || status === 'running')) {
      ensureAssistant()
    }
  }
  return out
}

/** 会话标题：优先任务标题；没有时从 prompt 取用户原文（剥掉 L1/L3/CTX 注入块）。 */
function conversationTitle(task: TaskSummaryDto): string {
  const title = (task.title || '').trim()
  if (title) return title
  const raw = task.prompt || ''
  const marker = '--- 用户消息 ---\n'
  const idx = raw.lastIndexOf(marker)
  const content = idx >= 0 ? raw.slice(idx + marker.length) : raw
  return truncateTitle(content, 24) || task.id
}

/** 把任务轻量视图按会话（origin_chat_id）聚合并按最近更新倒序。 */
export function buildConversations(tasks: TaskSummaryDto[]): ChatConversation[] {
  const map = new Map<string, ChatConversation>()
  for (const t of tasks) {
    if (!t || !t.id) continue
    const chatKey = (t.origin_chat_id || '').trim() || t.id
    const title = conversationTitle(t)
    const updated = t.updated_at || t.created_at
    const existing = map.get(chatKey)
    if (!existing) {
      map.set(chatKey, {
        id: chatKey,
        chatId: (t.origin_chat_id || '').trim() || chatKey,
        title,
        taskId: t.id,
        taskIds: [t.id],
        updatedAt: updated,
        createdAt: t.created_at,
        messageCount: Math.max(1, t.event_count || 0),
        model: t.model || '',
        sourceChannel: t.origin_channel || 'web',
        status: t.status,
      })
      continue
    }
    existing.taskIds.push(t.id)
    existing.messageCount += Math.max(1, t.event_count || 0)
    const curTime = Date.parse(existing.updatedAt) || 0
    const nextTime = Date.parse(updated) || 0
    if (nextTime >= curTime) {
      existing.updatedAt = updated
      existing.title = title
      existing.taskId = t.id
      existing.model = t.model || existing.model
      existing.status = t.status
      existing.sourceChannel = t.origin_channel || existing.sourceChannel
    }
    const created = Date.parse(t.created_at) || 0
    const existingCreated = Date.parse(existing.createdAt) || 0
    if (created && created < existingCreated) existing.createdAt = t.created_at
  }
  return [...map.values()].sort((a, b) => (Date.parse(b.updatedAt) || 0) - (Date.parse(a.updatedAt) || 0))
}

const BUCKET_ORDER: ConversationBucketKey[] = ['pinned', 'today', 'yesterday', 'last7', 'earlier']
const BUCKET_LABEL: Record<ConversationBucketKey, string> = {
  pinned: '置顶',
  today: '今天',
  yesterday: '昨天',
  last7: '近 7 天',
  earlier: '更早',
}

function startOfLocalDay(d: Date): number {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
}

/** 日期分组：置顶 / 今天 / 昨天 / 近 7 天 / 更早（只返回非空组）。 */
export function groupConversations<T extends { id: string; updatedAt: string }>(
  items: T[],
  pinnedIds: Set<string>,
  now: Date = new Date(),
): ConversationBucket<T>[] {
  const buckets = new Map<ConversationBucketKey, T[]>()
  const todayStart = startOfLocalDay(now)
  for (const item of items) {
    let key: ConversationBucketKey
    if (pinnedIds.has(item.id)) {
      key = 'pinned'
    } else {
      const t = Date.parse(item.updatedAt)
      if (Number.isNaN(t)) {
        key = 'earlier'
      } else {
        const diff = Math.round((todayStart - startOfLocalDay(new Date(t))) / 86_400_000)
        if (diff <= 0) key = 'today'
        else if (diff === 1) key = 'yesterday'
        else if (diff < 7) key = 'last7'
        else key = 'earlier'
      }
    }
    const arr = buckets.get(key) ?? []
    arr.push(item)
    buckets.set(key, arr)
  }
  const out: ConversationBucket<T>[] = []
  for (const key of BUCKET_ORDER) {
    const arr = buckets.get(key)
    if (!arr?.length) continue
    arr.sort((a, b) => (Date.parse(b.updatedAt) || 0) - (Date.parse(a.updatedAt) || 0))
    out.push({ key, label: BUCKET_LABEL[key], items: arr })
  }
  return out
}

/** 会话行的时间展示：今天/昨天显示时刻，近 7 天显示星期，更早显示日期。 */
export function conversationTimeLabel(iso: string, now: Date = new Date()): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return ''
  const d = new Date(t)
  const diff = Math.round((startOfLocalDay(now) - startOfLocalDay(d)) / 86_400_000)
  const hh = String(d.getHours()).padStart(2, '0')
  const mm = String(d.getMinutes()).padStart(2, '0')
  if (diff <= 0) return `${hh}:${mm}`
  if (diff === 1) return `昨天 ${hh}:${mm}`
  if (diff < 7) return `${d.getMonth() + 1}/${d.getDate()}`
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`
}
