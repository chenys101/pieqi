import { describe, expect, it } from 'vitest'
import {
  abnormalDetailText,
  abnormalStateLabel,
  batchDisposeConfirm,
  filterAbnormalOnly,
  isActionDisabled,
  singleActionConfirm,
} from './abnormal'
import type { AbnormalTaskDto } from '@/services/api/abnormal'

function item(over: Partial<AbnormalTaskDto> = {}): AbnormalTaskDto {
  return { id: 't-1', kind: 'stuck', status: 'running', ...over }
}

describe('dashboard abnormal block logic', () => {
  it('只列卡死 / 孤儿，正常 running 与其他 kind 被过滤', () => {
    const list = filterAbnormalOnly([
      item({ id: 'a', kind: 'stuck' }),
      item({ id: 'b', kind: 'orphan' }),
      item({ id: 'c', kind: 'normal' }),
    ])
    expect(list.map((x) => x.id)).toEqual(['a', 'b'])
  })

  it('已请求软停保留条目并显示禁用态', () => {
    const stopped = item({ status: 'soft_stop_requested', soft_stop_requested: true, disabled: true })
    expect(abnormalStateLabel(stopped)).toBe('已请求软停')
    expect(isActionDisabled(stopped)).toBe(true)
    expect(isActionDisabled(item())).toBe(false)
  })

  it('批量处置影响清单：卡死默认软停、不直接强停、孤儿回收', () => {
    const c = batchDisposeConfirm([
      item({ id: 't-101', kind: 'stuck', quiet_minutes: 42 }),
      item({ id: 't-102', kind: 'orphan' }),
    ])
    expect(c.body).toContain('影响清单')
    expect(c.body).toContain('默认软停')
    expect(c.body).toContain('不直接强停')
    expect(c.impact).toEqual([
      '卡死 t-101：请求软停（不直接强停）',
      '孤儿 t-102：回收（清理无活跃轮次任务）',
    ])
  })

  it('批量处置不含强停动作', () => {
    const c = batchDisposeConfirm([item({ id: 't-101', kind: 'stuck' })])
    expect(c.impact.join(' ')).not.toContain('强停任务')
    expect(c.impact[0]).toContain('软停')
  })

  it('强停 / 回收 / 软停各自走确认弹层', () => {
    const it1 = item({ id: 't-101' })
    expect(singleActionConfirm('hard-stop', it1).title).toContain('强停')
    expect(singleActionConfirm('recycle', it1).title).toContain('回收')
    expect(singleActionConfirm('soft-stop', it1).title).toContain('软停')
  })

  it('行内详情文案区分空窗与无活跃轮次', () => {
    expect(abnormalDetailText(item({ id: 't-1', kind: 'stuck', quiet_minutes: 42 }))).toContain('空窗 42min')
    expect(abnormalDetailText(item({ id: 't-2', kind: 'orphan' }))).toContain('无活跃轮次')
  })
})
