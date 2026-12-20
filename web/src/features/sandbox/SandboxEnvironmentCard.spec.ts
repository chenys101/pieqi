import { describe, expect, it, vi } from 'vitest'
import { createApp, h, type Component } from 'vue'
import SandboxEnvironmentCard from './SandboxEnvironmentCard.vue'

function mount(comp: Component, props: Record<string, unknown>) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  createApp({ render: () => h(comp, props) }).mount(host)
  return host
}

describe('新建页运行环境卡片', () => {
  it('标题/副文案/边界说明常驻；关闭沙箱时隐藏布局选择', () => {
    const host = mount(SandboxEnvironmentCard, { enabled: false, layout: 'project_root' })
    const card = host.querySelector('[data-testid="sandbox-environment-card"]')!
    expect(card.textContent).toContain('任务执行沙箱')
    expect(card.textContent).toContain('只允许写任务工作区；.git 关键文件与敏感路径只读')
    expect(card.textContent).toContain('沙箱模式在创建时确定，运行期不可切换。')
    expect(host.querySelector('[data-testid="sandbox-layout"]')).toBeNull()
    expect(host.querySelector('[data-testid="sandbox-switch"]')?.getAttribute('aria-checked')).toBe('false')
  })

  it('开启沙箱后露出两种布局；切换开关与布局都发出事件', () => {
    const onEnabled = vi.fn()
    const onLayout = vi.fn()
    const host = mount(SandboxEnvironmentCard, {
      enabled: true,
      layout: 'project_root',
      'onUpdate:enabled': onEnabled,
      'onUpdate:layout': onLayout,
    })
    const layout = host.querySelector('[data-testid="sandbox-layout"]')!
    expect(layout.textContent).toContain('项目目录（就地）')
    expect(layout.textContent).toContain('独立 worktree')
    const buttons = layout.querySelectorAll('button')
    expect(buttons[0]!.getAttribute('aria-pressed')).toBe('true')

    host.querySelector('[data-testid="sandbox-switch"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    buttons[1]!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(onEnabled).toHaveBeenCalledWith(false)
    expect(onLayout).toHaveBeenCalledWith('worktree')
  })
})
