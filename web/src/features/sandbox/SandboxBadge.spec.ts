import { describe, expect, it } from 'vitest'
import { createApp, h, type Component } from 'vue'
import SandboxBadge from './SandboxBadge.vue'

function mount(props: Record<string, unknown>) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  createApp({ render: () => h(SandboxBadge as Component, props) }).mount(host)
  return host
}

describe('TaskCard 沙箱徽标', () => {
  it('sandbox 任务渲染中性「任务执行沙箱」徽标', () => {
    const host = mount({ mode: 'sandbox', status: 'running' })
    const badge = host.querySelector('[data-testid="sandbox-badge"]')!
    expect(badge.textContent).toContain('任务执行沙箱')
    expect(badge.getAttribute('title')).toContain('仅可写任务工作区')
  })

  it('off / 旧任务缺省不渲染任何徽标', () => {
    expect(mount({ mode: 'off' }).querySelector('[data-testid="sandbox-badge"]')).toBeNull()
    expect(mount({}).querySelector('[data-testid="sandbox-badge"]')).toBeNull()
  })

  it('失败终态切警示语义并在 title 带错误码', () => {
    const denied = mount({ mode: 'sandbox', status: 'failed', failureClass: 'sandbox_denied', code: 'sandbox_repo_session_busy' })
    const badge = denied.querySelector('[data-testid="sandbox-badge"]')!
    expect(badge.textContent).toContain('沙箱执行失败')
    expect(badge.getAttribute('title')).toContain('sandbox_repo_session_busy')
    expect(badge.className).toContain('text-error')

    const init = mount({ mode: 'sandbox', status: 'failed', failureClass: 'sandbox_init_failed', code: 'sandbox_doctor_unhealthy' })
    expect(init.querySelector('[data-testid="sandbox-badge"]')!.className).toContain('text-warning')
  })
})
