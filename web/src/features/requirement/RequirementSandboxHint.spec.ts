import { describe, expect, it } from 'vitest'
import { createApp, h, type Component } from 'vue'
import RequirementSandboxHint from './RequirementSandboxHint.vue'

function mount(props: Record<string, unknown>) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  createApp({ render: () => h(RequirementSandboxHint as Component, props) }).mount(host)
  return host
}

describe('需求票沙箱提示（或判据）', () => {
  it('两者皆缺省时不渲染', () => {
    expect(mount({}).querySelector('[data-testid="req-ticket-sandbox"]')).toBeNull()
    expect(mount({ taskSandboxMode: 'off', sandboxEnabled: false }).querySelector('[data-testid="req-ticket-sandbox"]')).toBeNull()
  })

  it('需求级默认开启（planned 票无 task 快照）也渲染徽标 + worktree 提示', () => {
    const host = mount({ sandboxEnabled: true })
    expect(host.querySelector('[data-testid="req-ticket-sandbox-badge"]')!.textContent).toContain('任务执行沙箱')
    const hint = host.querySelector('[data-testid="req-ticket-worktree-hint"]')!
    expect(hint.textContent).toContain('强制独立 worktree')
    expect(hint.getAttribute('title')).toContain('sandbox_layout')
  })

  it('任务自身沙箱模式（需求默认关）也渲染', () => {
    const host = mount({ taskSandboxMode: 'sandbox' })
    expect(host.querySelector('[data-testid="req-ticket-sandbox-badge"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="req-ticket-worktree-hint"]')).not.toBeNull()
  })

  it('任务快照 sandbox 别名 on 同样命中', () => {
    expect(mount({ taskSandboxMode: 'on' }).querySelector('[data-testid="req-ticket-sandbox-badge"]')).not.toBeNull()
  })
})
