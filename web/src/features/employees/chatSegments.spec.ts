import { describe, expect, it } from 'vitest'
import type { TaskDto, TaskSummaryDto } from '@/types/api'
import {
  buildChatMessages,
  buildConversations,
  formatDurationMs,
  groupConversations,
} from './chatSegments'

function task(over: Partial<TaskDto> = {}): TaskDto {
  return {
    id: 't1',
    source: 'im',
    project_id: 'p',
    project_path: '/p',
    worktree_path: '/p',
    claude_session_id: '',
    status: 'completed',
    prompt: '我的自选股有哪些？',
    origin_channel: 'web',
    created_at: '2026-12-30T10:00:00.000Z',
    updated_at: '2026-12-30T10:00:05.000Z',
    finished_at: '2026-12-30T10:00:05.000Z',
    ...over,
  }
}

describe('chatSegments', () => {
  it('分段渲染：思考 / 工具卡（配对结果）/ 正文 + 每段耗时', () => {
    const t = task({
      events: [
        { seq: 1, type: 'user', text: '我的自选股有哪些？', at: '2026-12-30T10:00:00.000Z' },
        { seq: 2, type: 'thinking', text: '先查持仓工具', at: '2026-12-30T10:00:01.000Z' },
        {
          seq: 3,
          type: 'tool_use',
          tool_name: 'query_holdings',
          tool_use_id: 'tu-1',
          input: { account: 'self' },
          at: '2026-12-30T10:00:02.200Z',
        },
        {
          seq: 4,
          type: 'tool_result',
          tool_name: 'query_holdings',
          tool_use_id: 'tu-1',
          result: '{"holdings":["红利ETF","沪深300","纳指ETF"]}',
          at: '2026-12-30T10:00:03.400Z',
        },
        { seq: 5, type: 'text', text: '你的自选股共 3 只。', at: '2026-12-30T10:00:04.000Z' },
      ],
    })
    const msgs = buildChatMessages([t])
    expect(msgs.map((m) => m.role)).toEqual(['user', 'assistant'])
    const ai = msgs[1]
    expect(ai.sourceLabel).toBe('Web 对话')
    expect(ai.status).toBe('completed')
    expect(ai.segments.map((s) => s.kind)).toEqual(['thinking', 'tool', 'text'])
    const thinking = ai.segments[0]
    expect(thinking.kind === 'thinking' && thinking.durationMs).toBe(1200)
    const tool = ai.segments[1]
    expect(tool.kind).toBe('tool')
    if (tool.kind === 'tool') {
      expect(tool.toolName).toBe('query_holdings')
      expect(tool.inputRaw).toContain('"account":"self"')
      expect(tool.result).toContain('红利ETF')
      expect(tool.status).toBe('done')
      expect(tool.isError).toBe(false)
    }
    const body = ai.segments[2]
    expect(body.kind === 'text' && body.text).toContain('共 3 只')
    expect(body.durationMs).toBe(1000)
  })

  it('工具失败结果标记 error，未配对工具保持 pending', () => {
    const t = task({
      events: [
        { seq: 1, type: 'user', text: 'hi', at: '2026-12-30T10:00:00.000Z' },
        { seq: 2, type: 'tool_use', tool_name: 'write_file', tool_use_id: 'w1', input: '{"path":"a"}', at: '2026-12-30T10:00:01.000Z' },
        { seq: 3, type: 'tool_result', tool_name: 'write_file', tool_use_id: 'w1', result: 'denied', is_error: true, at: '2026-12-30T10:00:02.000Z' },
        { seq: 4, type: 'tool_use', tool_name: 'read_file', tool_use_id: 'r1', input: '{}', at: '2026-12-30T10:00:03.000Z' },
      ],
    })
    const ai = buildChatMessages([t])[1]
    const tools = ai.segments.filter((s) => s.kind === 'tool')
    expect(tools).toHaveLength(2)
    if (tools[0].kind === 'tool') {
      expect(tools[0].status).toBe('error')
      expect(tools[0].isError).toBe(true)
    }
    if (tools[1].kind === 'tool') expect(tools[1].status).toBe('pending')
  })

  it('会话按 origin_chat_id 聚合、消息数累加、标题取最新', () => {
    const mk = (over: Partial<TaskSummaryDto>): TaskSummaryDto =>
      ({
        id: 'x',
        source: 'im',
        project_id: 'p',
        project_path: '/p',
        worktree_path: '/p',
        claude_session_id: '',
        status: 'completed',
        prompt: 'p',
        created_at: '2026-12-30T10:00:00.000Z',
        updated_at: '2026-12-30T10:00:00.000Z',
        event_count: 2,
        ...over,
      }) as TaskSummaryDto
    const list = [
      mk({ id: 't1', title: '旧标题', origin_chat_id: 'c1', updated_at: '2026-12-30T10:00:00.000Z', event_count: 2 }),
      mk({ id: 't2', title: '新标题', origin_chat_id: 'c1', updated_at: '2026-12-30T11:00:00.000Z', event_count: 3 }),
      mk({ id: 't3', title: '另一会话', origin_chat_id: 'c2', updated_at: '2026-12-30T09:00:00.000Z' }),
    ]
    const convs = buildConversations(list)
    expect(convs).toHaveLength(2)
    expect(convs[0].id).toBe('c1')
    expect(convs[0].title).toBe('新标题')
    expect(convs[0].taskId).toBe('t2')
    expect(convs[0].taskIds).toEqual(['t1', 't2'])
    expect(convs[0].messageCount).toBe(5)
  })

  it('日期分组：置顶 / 今天 / 昨天 / 近 7 天', () => {
    const now = new Date(2026, 11, 30, 12, 0, 0)
    const iso = (d: Date) => d.toISOString()
    const day = (n: number) => new Date(2026, 11, 30 - n, 10, 0, 0)
    const items = [
      { id: 'p', updatedAt: iso(day(20)) },
      { id: 't', updatedAt: iso(day(0)) },
      { id: 'y', updatedAt: iso(day(1)) },
      { id: 'w', updatedAt: iso(day(4)) },
    ]
    const buckets = groupConversations(items, new Set(['p']), now)
    expect(buckets.map((b) => b.key)).toEqual(['pinned', 'today', 'yesterday', 'last7'])
    expect(buckets[0].items[0].id).toBe('p')
    expect(buckets[1].items[0].id).toBe('t')
    expect(buckets[2].items[0].id).toBe('y')
    expect(buckets[3].items[0].id).toBe('w')
  })

  it('耗时格式化：毫秒 / 秒', () => {
    expect(formatDurationMs(0)).toBe('0s')
    expect(formatDurationMs(200)).toBe('0.2s')
    expect(formatDurationMs(1200)).toBe('1.2s')
  })
})
