import { describe, expect, it, afterEach } from 'vitest'
import { createApp, h } from 'vue'
import ChapterSolution from './ChapterSolution.vue'
import type { AssertionVM } from '../vm'

function mount(props: Record<string, unknown>) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({ render: () => h(ChapterSolution, props) })
  app.mount(host)
  return { host, app }
}

const decided: AssertionVM[] = [
  {
    id: 'a1',
    kind: 'decision',
    state: 'decided',
    text: '走 webhook 回调，不引新依赖',
    blocksPublish: false,
  },
]

afterEach(() => {
  document.body.innerHTML = ''
})

describe('C2：Solution 章三态', () => {
  it('态3 user_idea：只复述用户思路，不出方案卡，也不说「没得选」', () => {
    const { host, app } = mount({
      assertions: decided,
      preference: 'user_idea',
      idea: '复用现成的 webhook 客户端，不引新依赖',
    })
    expect(host.querySelector('[data-role="solution-user-idea"]')).not.toBeNull()
    expect(host.textContent).toContain('复用现成的 webhook 客户端')
    expect(host.textContent).toContain('按你的方案')
    // 用户已经定了，再说「为什么没得选」等于自问自答
    expect(host.querySelector('[data-role="solution-single-path"]')).toBeNull()
    expect(host.querySelector('[data-role="solution-compare-pending"]')).toBeNull()
    app.unmount()
  })

  it('态2 force_compare 且还没结论：如实说还没到，不伪造两个方案', () => {
    const { host, app } = mount({ assertions: [], preference: 'force_compare' })
    expect(host.querySelector('[data-role="solution-compare-pending"]')).not.toBeNull()
    expect(host.textContent).toContain('要对比')
    expect(host.querySelector('[data-role="solution-single-path"]')).toBeNull()
    app.unmount()
  })

  it('态1 auto 且只有一条路：必须写出「为什么没得选」', () => {
    const { host, app } = mount({ assertions: [], preference: 'auto' })
    const empty = host.querySelector('[data-role="solution-single-path"]')
    expect(empty).not.toBeNull()
    expect(empty?.textContent).toContain('为什么没得选')
    app.unmount()
  })

  it('历史需求没有该字段：按 auto 处理，不崩', () => {
    const { host, app } = mount({ assertions: [] })
    expect(host.querySelector('[data-role="solution-single-path"]')).not.toBeNull()
    app.unmount()
  })
})
