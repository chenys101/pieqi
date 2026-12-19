import { beforeEach, describe, expect, it, vi } from 'vitest'

const { request } = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/services/api/client', () => ({
  request,
  adaptTask: vi.fn((dto: unknown) => dto),
  ApiError: class extends Error {},
}))

import { createTask } from './tasks'

function bodyOf(callIndex = 0): Record<string, unknown> {
  const call = vi.mocked(request).mock.calls[callIndex]
  return (call?.[1] as { body: Record<string, unknown> }).body
}

describe('createTask：运行环境三态请求体', () => {
  beforeEach(() => vi.clearAllMocks())

  it('未触碰沙箱时不发 sandbox_enabled / worktree（后端走全局默认）', async () => {
    request.mockResolvedValueOnce({ id: 't1' })
    await createTask('G:/ws/p', 'do it', 'claude', '', [], '')
    const body = bodyOf()
    expect(body).not.toHaveProperty('sandbox_enabled')
    expect(body).not.toHaveProperty('worktree')
    expect(body).not.toHaveProperty('sandbox_mode')
  })

  it('显式开 → sandbox_enabled:true；显式关 → sandbox_enabled:false', async () => {
    request.mockResolvedValue({ id: 't2' })
    await createTask('G:/ws/p', 'on', 'claude', '', [], '', { sandboxEnabled: true })
    expect(bodyOf(0).sandbox_enabled).toBe(true)
    await createTask('G:/ws/p', 'off', 'claude', '', [], '', { sandboxEnabled: false })
    expect(bodyOf(1).sandbox_enabled).toBe(false)
  })

  it('worktree 仅在 true 时发出；false 与缺省等价', async () => {
    request.mockResolvedValue({ id: 't3' })
    await createTask('G:/ws/p', 'wt', 'claude', '', [], '', { sandboxEnabled: true, worktree: true })
    expect(bodyOf(0).worktree).toBe(true)
    expect(bodyOf(0).sandbox_enabled).toBe(true)
    await createTask('G:/ws/p', 'off', 'claude', '', [], '', { sandboxEnabled: false, worktree: false })
    expect(bodyOf(1).worktree).toBeUndefined()
    // 关闭沙箱时不发 worktree 由表单层保证（见 useNewTaskForm.spec.ts）；API 层只认显式 true。
  })
})
