import { describe, expect, it, vi } from 'vitest'

const { request, adaptTask } = vi.hoisted(() => ({
  request: vi.fn(),
  adaptTask: vi.fn((dto: unknown) => dto),
}))
vi.mock('@/services/api/client', () => ({
  request,
  adaptTask,
  ApiError: class extends Error {},
}))

import { createNextAttempt } from './tasks'

describe('createNextAttempt：沙箱降级确认字段映射', () => {
  it('透传 confirm_sandbox_downgrade 与 sandbox_mode=off', async () => {
    request.mockResolvedValueOnce({
      task: { id: 't2' },
      task_id: 't2',
      logical_task_id: 'lt-1',
      attempt: 2,
      previous_task_id: 't1',
      idempotent: false,
    })
    const res = await createNextAttempt('t1', {
      start: true,
      sandboxMode: 'off',
      confirmSandboxDowngrade: true,
    })
    expect(request).toHaveBeenCalledWith('/tasks/t1/attempts', {
      method: 'POST',
      body: {
        sandbox_mode: 'off',
        sandbox_enabled: undefined,
        sandbox: undefined,
        confirm_sandbox_downgrade: true,
        idempotency_key: undefined,
        start: true,
      },
    })
    expect(res.taskId).toBe('t2')
    expect(res.attempt).toBe(2)
  })

  it('未带确认字段时不伪造 confirm_sandbox_downgrade', async () => {
    request.mockResolvedValueOnce({
      task: { id: 't3' },
      task_id: 't3',
      logical_task_id: 'lt-2',
      attempt: 2,
      previous_task_id: 't2',
      idempotent: false,
    })
    await createNextAttempt('t2', { start: false })
    expect(request).toHaveBeenCalledWith('/tasks/t2/attempts', {
      method: 'POST',
      body: {
        sandbox_mode: undefined,
        sandbox_enabled: undefined,
        sandbox: undefined,
        confirm_sandbox_downgrade: undefined,
        idempotency_key: undefined,
        start: false,
      },
    })
  })
})
