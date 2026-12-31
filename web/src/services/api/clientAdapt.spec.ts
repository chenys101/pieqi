import { describe, expect, it } from 'vitest'
import { adaptTask } from './client'
import type { TaskDto } from '@/types/api'

function dto(over: Partial<TaskDto> = {}): TaskDto {
  return {
    id: 't1',
    prompt: 'p',
    project_id: 'p',
    project_path: 'G:/ws/p',
    claude_session_id: 's1',
    status: 'completed',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:01Z',
    ...over,
  } as TaskDto
}

describe('adaptTask：沙箱布局与旧任务兼容', () => {
  it('旧任务无 sandbox_layout → undefined，不猜 worktree bool', () => {
    expect(adaptTask(dto()).sandboxLayout).toBeUndefined()
    expect(adaptTask(dto({ worktree: true })).sandboxLayout).toBeUndefined()
  })

  it('后端快照 project_root / worktree 原样映射；非法值归 undefined', () => {
    expect(adaptTask(dto({ sandbox_layout: 'project_root' })).sandboxLayout).toBe('project_root')
    expect(adaptTask(dto({ sandbox_layout: 'worktree' })).sandboxLayout).toBe('worktree')
    expect(adaptTask(dto({ sandbox_layout: 'bogus' })).sandboxLayout).toBeUndefined()
  })

  it('failure_class 沿用现有映射，不新增别名', () => {
    const t = adaptTask(dto({ sandbox_mode_at_start: 'sandbox', failure_class: 'sandbox_denied' }))
    expect(t.failureClass).toBe('sandbox_denied')
    expect(t.sandboxMode).toBe('sandbox')
  })

  it('无 title 且 prompt 含 L1 注入块 → 兜底标题只取用户消息，不含 L1', () => {
    const prompt =
      '--- L1 全局 · config.yaml ---\n（未配置全局系统提示词）\n\n--- 用户消息 ---\n帮我修复登录超时'
    const t = adaptTask(dto({ prompt, title: '' }))
    expect(t.title).toBe('帮我修复登录超时')
    expect(t.title).not.toContain('L1')
  })
})
