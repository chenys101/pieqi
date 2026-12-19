// 会话内联审批条：沙箱 prop 为 true 才显示边界提示，且不影响允许/拒绝按钮。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, type Component } from 'vue'
import ApprovalBanner from './ApprovalBanner.vue'
import type { ApprovalRequest } from '@/types/approval'

vi.mock('@/features/feedback', () => ({ ApprovalDiffCard: { render: () => null } }))
vi.mock('./ApprovalSummary.vue', () => ({ default: { render: () => null } }))
vi.mock('./ApprovalSegments.vue', () => ({ default: { render: () => null } }))

const decision: ApprovalRequest = {
  id: 'req-1',
  taskId: 'task-1',
  kind: 'approval',
  tool: 'Bash',
  risk: 'L2',
  summary: 'go test ./...',
  options: ['approve', 'deny'],
  createdAt: '2026-11-04T00:00:00Z',
}

let app: ReturnType<typeof createApp> | null = null
let host: HTMLElement | null = null
function mount(sandbox: boolean) {
  host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(ApprovalBanner as Component, { decision, sandbox }) })
  app.mount(host)
  return host
}
afterEach(() => {
  app?.unmount()
  host?.remove()
  app = null
  host = null
})

describe('ApprovalBanner 沙箱边界提示', () => {
  it('沙箱显示；非沙箱不显示；两种情况下按钮都在', () => {
    const on = mount(true)
    expect(on.querySelector('[data-testid="approval-sandbox-hint"]')!.textContent).toContain(
      '审批授权不突破沙箱边界',
    )
    expect(on.textContent).toContain('允许一次')
    app?.unmount()
    host?.remove()

    const off = mount(false)
    expect(off.querySelector('[data-testid="approval-sandbox-hint"]')).toBeNull()
    expect(off.textContent).toContain('允许一次')
  })
})
