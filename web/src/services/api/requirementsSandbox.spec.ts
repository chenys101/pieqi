import { beforeEach, describe, expect, it, vi } from 'vitest'

const { request } = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/services/api/client', () => ({
  request,
  requestText: vi.fn(),
  adaptTask: vi.fn((dto: unknown) => dto),
  ApiError: class extends Error {},
}))

import { createRequirement, patchRequirement } from './requirements'

function bodyOf(callIndex = 0): Record<string, unknown> {
  const call = vi.mocked(request).mock.calls[callIndex]
  return (call?.[1] as { body: Record<string, unknown> }).body
}

describe('需求级 sandbox_enabled：create / patch 三态请求体', () => {
  beforeEach(() => vi.clearAllMocks())

  it('create：未触碰沙箱开关时不发 sandbox_enabled', async () => {
    request.mockResolvedValueOnce({ id: 'r1' })
    await createRequirement({ title: 't', project_path: 'D:/ws/p' })
    expect(bodyOf()).not.toHaveProperty('sandbox_enabled')
  })

  it('create：显式开 → true；显式关 → false', async () => {
    request.mockResolvedValue({ id: 'r2' })
    await createRequirement({ title: 't', project_path: 'D:/ws/p', sandbox_enabled: true })
    expect(bodyOf(0).sandbox_enabled).toBe(true)
    await createRequirement({ title: 't', project_path: 'D:/ws/p', sandbox_enabled: false })
    expect(bodyOf(1).sandbox_enabled).toBe(false)
  })

  it('patch：未触碰不发 sandbox_enabled（不覆盖已有值）', async () => {
    request.mockResolvedValueOnce({ id: 'r3' })
    await patchRequirement('r3', { title: 'new title' })
    expect(bodyOf()).not.toHaveProperty('sandbox_enabled')
    expect(bodyOf().title).toBe('new title')
  })

  it('patch：只发 sandbox_enabled 一个字段，不带上其它字段', async () => {
    request.mockResolvedValueOnce({ id: 'r4' })
    await patchRequirement('r4', { sandbox_enabled: true })
    expect(Object.keys(bodyOf())).toEqual(['sandbox_enabled'])
    expect(bodyOf().sandbox_enabled).toBe(true)
  })
})
