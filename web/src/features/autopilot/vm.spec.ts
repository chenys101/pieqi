import { describe, expect, it } from 'vitest'
import { buildPlanTrace } from './vm'
import type { RequirementEvent } from '@/types/requirement'

function ev(seq: number, text: string, type = 'status'): RequirementEvent {
  return { seq, type, text, at: `2026-11-27T2${seq}:00:00+08:00` }
}

describe('buildPlanTrace', () => {
  it('把拆分/起草的机器文案翻成人话，并从文案里取出会话 id', () => {
    const list = buildPlanTrace([
      ev(1, 'created'),
      ev(2, 'split suggest started 718536ce-8dd8-4599-bee8-659937108711'),
      ev(3, 'split suggest ready (7 nodes)'),
      ev(4, 'acceptance draft started 11bce149-4084-4972-adcd-501494372322'),
      ev(5, 'acceptance drafted (8 added, 2 kept)'),
    ])
    expect(list.map((x) => x.text)).toEqual([
      '提交需求',
      '拆分会话开始',
      '拆出 7 张票（提案，待确认）',
      'AC 起草会话开始',
      '起草 8 条验收标准，保留原有 2 条',
    ])
    expect(list[1].sessionId).toBe('718536ce-8dd8-4599-bee8-659937108711')
    expect(list[3].sessionId).toBe('11bce149-4084-4972-adcd-501494372322')
    expect(list[2].sessionId).toBeUndefined()
    expect(list[2].tone).toBe('ok')
  })

  it('拦下/失败类是 bad，且原因原样带出', () => {
    const list = buildPlanTrace([ev(1, 'split suggest blocked: 还没有可核对 AC')])
    expect(list[0].tone).toBe('bad')
    expect(list[0].text).toContain('还没有可核对 AC')
  })

  it('认不出的文案原样显示（宁露英文，不编一句后端没说过的话）', () => {
    const list = buildPlanTrace([ev(1, 'some brand new event')])
    expect(list[0].text).toBe('some brand new event')
  })

  it('issue 事件不进规划记录（那是长路径过程，不是规划）', () => {
    const list = buildPlanTrace([ev(1, 'created'), ev(2, 'opened issue x', 'issue')])
    expect(list).toHaveLength(1)
  })

  it('按 seq 排序：事件流顺序即事实顺序', () => {
    const list = buildPlanTrace([ev(3, 'split suggest ready (2 nodes)'), ev(1, 'created')])
    expect(list.map((x) => x.seq)).toEqual([1, 3])
  })
})
