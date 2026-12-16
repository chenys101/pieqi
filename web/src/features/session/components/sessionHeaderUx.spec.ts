import { describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type Component } from 'vue'
import { createPinia } from 'pinia'
import SessionHeader from './SessionHeader.vue'
import InterveneInput from './InterveneInput.vue'
import type { Task } from '@/types/task'

// 详情页 UI 优化 · 需求 2 的出口条件（**属于 session 域**）：
//   中止按钮只有一个（输入框内那枚），顶部头部不得再有第二个。
//
// 原先这几条与 timeline 的 Markdown / 时间戳用例混在
// `features/timeline/components/sessionUx.spec.ts` 里 —— 测试与实现分居两个域，
// 改 session 头部时要先去 timeline 目录找测试。按实现归属拆开。

// InterveneInput 内含 PromptInput → useAppStore（斜杠补全数据源）。这些用例
// 与补全无关，直接 mock 掉，免得为一个展示性断言去搭完整 store。
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ completions: { commands: [], skills: [] } }),
}))

// SessionHeader 的「返回」用 useRouter()。这些用例不点它，但组件挂载时就要注入，
// 缺了会刷一屏 injection "Symbol(router)" not found 警告（测试仍会过，只是噪音）。
vi.mock('vue-router', () => ({
  useRouter: () => ({ back: vi.fn(), push: vi.fn() }),
  useRoute: () => ({ query: {} }),
}))

function mount(comp: Component, props: Record<string, unknown> = {}) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({ render: () => h(comp, props) })
  // InterveneInput 在 setup 里就要 pinia（截图粘贴的运行中提示走通知 store），
  // 缺了它整个组件都挂不起来 —— 这类"顺带的依赖"必须在这里统一满足。
  app.use(createPinia())
  app.mount(host)
  return { host, app }
}

function mountIntervene(props: Record<string, unknown>) {
  return mount(InterveneInput, props)
}

const baseTask = {
  id: 't1',
  title: '任务',
  project: 'p',
  prompt: 'x',
  status: 'running',
  createdAt: new Date(0).toISOString(),
  updatedAt: new Date(0).toISOString(),
} as unknown as Task

describe('需求 2：中止入口唯一', () => {
  it('头部不再有「中止」按钮（桌面档）', () => {
    const { host } = mount(SessionHeader, { task: baseTask, canCancel: true, showFeedback: true })
    expect(host.textContent).not.toContain('中止')
    // 反馈与删除仍在（只摘掉中止这一个）
    expect(host.textContent).toContain('反馈')
    expect(host.textContent).toContain('删除')
  })

  it('桌面：短路径可升格时头部有次要「升格」，无 sticky 文案', () => {
    const { host } = mount(SessionHeader, {
      task: baseTask,
      canCancel: true,
      showFeedback: true,
      canPromote: true,
    })
    const btn = host.querySelector('[data-testid="session-promote"]')
    expect(btn).not.toBeNull()
    expect(btn!.textContent?.trim()).toBe('升格')
    expect(host.textContent).not.toContain('打磨够了再点')
  })

  it('桌面：已挂需求（canPromote=false）不渲染升格入口', () => {
    const { host } = mount(SessionHeader, {
      task: { ...baseTask, requirementId: 'req-1' } as unknown as Task,
      canCancel: true,
      canPromote: false,
    })
    expect(host.querySelector('[data-testid="session-promote"]')).toBeNull()
    expect(host.textContent).not.toContain('升格')
  })

  it('移动端：标题旁次要「升格」，不进四图标簇、不进状态浮层', async () => {
    const { host } = mount(SessionHeader, {
      task: baseTask,
      canCancel: true,
      compact: true,
      canPromote: true,
    })
    const promote = host.querySelector('[data-testid="session-promote"]')
    expect(promote).not.toBeNull()
    expect(promote!.textContent?.trim()).toBe('升格')
    host.querySelector<HTMLButtonElement>('[data-testid="session-status"]')!.click()
    await nextTick()
    const pop = host.querySelector('[data-testid="session-status-pop"]')
    expect(pop).not.toBeNull()
    expect(pop!.querySelector('[data-testid="session-promote"]')).toBeNull()
  })

  it('移动端：已挂需求不渲染升格', () => {
    const { host } = mount(SessionHeader, {
      task: { ...baseTask, requirementId: 'req-1' } as unknown as Task,
      canCancel: true,
      compact: true,
      canPromote: false,
    })
    expect(host.querySelector('[data-testid="session-promote"]')).toBeNull()
  })

  it('移动端 compact 头部同样没有「中止」图标按钮', () => {
    const { host } = mount(SessionHeader, { task: baseTask, canCancel: true, compact: true })
    expect(host.textContent).not.toContain('中止')
    // 移动端「删除」本来就不常驻
    expect(host.textContent).not.toContain('删除')
  })

  it('详情页头部展示本任务的 agent（需求：详情页要能看出跑在哪个 agent 上）', () => {
    // agent 业务名 → 展示名（目录未加载时由 store 的兜底目录给出 Claude Code）
    const header = mount(SessionHeader, {
      task: { ...baseTask, agent: 'claude' } as unknown as Task,
      canCancel: true,
    })
    const badge = header.host.querySelector('[data-testid="session-agent"]')
    expect(badge).not.toBeNull()
    expect(badge!.textContent).toContain('Claude Code')
    // 悬停说明带业务名：同名/改名的情形下这是唯一能对上的标识
    expect(badge!.getAttribute('title')).toContain('claude')
  })

  it('桌面元信息：身份线索靠左成组，用量贴右（不再挤在标题下方一小段）', () => {
    const header = mount(SessionHeader, {
      task: {
        ...baseTask,
        agent: 'claude',
        usage: { used: 42_000, size: 200_000, costUsd: 0.42, hasCost: true },
      } as unknown as Task,
      canCancel: true,
    })
    const meta = header.host.querySelector('[data-testid="session-meta"]')!
    expect(meta, '缺少桌面元信息左组').not.toBeNull()
    expect(meta.className).toContain('flex-1')
    expect(meta.textContent).toContain('#t1')
    expect(meta.textContent).toContain('Claude Code')
    // 用量是左组的**兄弟**，并且自己贴右；顺序反了会变成"用量跟在项目名后面"
    const usage = meta.nextElementSibling as HTMLElement | null
    expect(usage, '用量没有渲染在元信息行').not.toBeNull()
    expect(usage!.className).toContain('ml-auto')
    expect(usage!.textContent).toContain('42.0k/200k')
  })

  it('移动端：agent 不再占头部行，改为状态浮层里可见（输入条上另见 composer-agent）', async () => {
    const header = mount(SessionHeader, {
      task: { ...baseTask, agent: 'claude', status: 'running' } as unknown as Task,
      canCancel: true,
      compact: true,
    })
    // 旧的"执行中"agent 行已移除（方案 C：agent 下移到输入条）
    expect(header.host.querySelector('[data-testid="session-agent-compact"]')).toBeNull()

    // 状态点单独成键；点开是状态详情，agent 仍可在这里看到
    const status = header.host.querySelector<HTMLButtonElement>('[data-testid="session-status"]')!
    expect(status).not.toBeNull()
    expect(status.getAttribute('aria-label')).toContain('运行中')
    status.click()
    await nextTick()
    const pop = header.host.querySelector('[data-testid="session-status-pop"]')
    expect(pop).not.toBeNull()
    expect(pop!.textContent).toContain('运行中')
    expect(header.host.querySelector('[data-testid="session-status-agent"]')!.textContent).toContain('Claude Code')
  })

  it('移动端：状态点与任务列表是两个独立入口（不共用 ● 5）', () => {
    const header = mount(SessionHeader, {
      task: { ...baseTask, agent: 'claude', status: 'running' } as unknown as Task,
      canCancel: true,
      compact: true,
    })
    expect(header.host.querySelector('[data-testid="session-status"]')).not.toBeNull()
    // store 里没有其他任务 → 任务按钮不渲染；有任务时见 otherTasks.spec
    expect(header.host.querySelector('[data-testid="session-tasks"]')).toBeNull()
    // 旧的合并入口（hub）没有 testid，但名字也不该再出现在头部
    expect(header.host.textContent).not.toContain('状态与任务')
  })

  it('移动端顶栏：非当前会话有 waiting_input 时显示待办角标', async () => {
    const { createPinia, setActivePinia } = await import('pinia')
    const { useTaskStore } = await import('@/stores/task')
    // 单独 pinia：把"其他会话待决策"塞进 task store，再挂 compact 头。
    document.body.innerHTML = ''
    const pinia = createPinia()
    setActivePinia(pinia)
    useTaskStore().applySnapshot([
      {
        ...baseTask,
        id: 'other',
        status: 'waiting_input',
        decision: {
          id: 'd1',
          taskId: 'other',
          kind: 'approval',
          tool: 'Bash',
          summary: 'ls',
          options: ['approve', 'deny'],
          createdAt: '2026-01-01T00:00:00Z',
        },
      } as unknown as Task,
      { ...baseTask, id: 't1', status: 'running' } as unknown as Task,
    ])

    const host = document.createElement('div')
    document.body.appendChild(host)
    const { createApp, h } = await import('vue')
    const app = createApp({
      render: () =>
        h(SessionHeader, {
          task: { ...baseTask, id: 't1', status: 'running' } as unknown as Task,
          canCancel: true,
          compact: true,
        }),
    })
    app.use(pinia)
    app.mount(host)
    await nextTick()

    expect(host.querySelector('[data-testid="session-tasks"]')).not.toBeNull()
    const badge = host.querySelector('[data-testid="session-pending-count"]')
    expect(badge).not.toBeNull()
    expect(badge!.textContent).toBe('1')
  })

  it('运行中的中止入口只剩输入框那一枚（emit cancel 一次）', () => {
    // 头部：**不点击**返回/删除（它们各自要 router / emit，与本用例无关），
    // 只收集"能触发中止"的按钮 —— 判据是 title 文案里有没有「中止」。
    const header = mount(SessionHeader, { task: baseTask, canCancel: true })
    const headerCancelish = [...header.host.querySelectorAll('button')].filter(
      (b) => (b.getAttribute('title') ?? '').includes('中止') || b.textContent?.includes('中止'),
    )
    expect(headerCancelish).toHaveLength(0)

    document.body.innerHTML = ''
    let fromComposer = 0
    const composer = mountIntervene({ canCancel: true, canSend: false, onCancel: () => (fromComposer += 1) })
    const cancelBtn = composer.host.querySelector<HTMLButtonElement>('button[aria-label="中止"]')!
    expect(cancelBtn).not.toBeNull()
    cancelBtn.click()
    expect(fromComposer).toBe(1)
    // 仅中止、不可发送时不给发送钮（pending / 等审批）；running 可发送时中止+发送并存
    expect(composer.host.querySelector('button[aria-label="发送"]')).toBeNull()
  })
})


describe('M4-1：failed 任务 Attempt+1 入口', () => {
  it('桌面/移动端 failed 任务显示重试并 emit retry；非 failed 不显示', () => {
    const failed = { ...baseTask, status: 'failed' } as unknown as Task
    let desktopClicks = 0
    const desktop = mount(SessionHeader, {
      task: failed,
      canCancel: false,
      canRetry: true,
      onRetry: () => {
        desktopClicks++
      },
    })
    const btn = desktop.host.querySelector('[data-testid="session-retry-attempt"]') as HTMLButtonElement | null
    expect(btn, '桌面 failed 任务应有重试入口').not.toBeNull()
    expect(btn!.textContent).toContain('重试')
    btn!.click()
    expect(desktopClicks).toBe(1)

    let compactClicks = 0
    const compact = mount(SessionHeader, {
      task: failed,
      canCancel: false,
      compact: true,
      canRetry: true,
      onRetry: () => {
        compactClicks++
      },
    })
    const compactBtn = compact.host.querySelector(
      '[data-testid="session-retry-attempt"]',
    ) as HTMLButtonElement | null
    expect(compactBtn, '移动端 failed 任务应有重试入口').not.toBeNull()
    compactBtn!.click()
    expect(compactClicks).toBe(1)

    const running = mount(SessionHeader, { task: baseTask, canCancel: true, canRetry: false })
    expect(running.host.querySelector('[data-testid="session-retry-attempt"]')).toBeNull()
  })

  it('Attempt>1 时展示 Attempt 徽标', () => {
    const header = mount(SessionHeader, {
      task: { ...baseTask, attempt: 2, logicalTaskId: 'lt-1' } as unknown as Task,
      canCancel: false,
    })
    const badge = header.host.querySelector('[data-testid="session-attempt"]')
    expect(badge).not.toBeNull()
    expect(badge!.textContent).toContain('Attempt 2')
  })
})

describe('M4-3：无沙箱徽标与降级确认入口', () => {
  it('非沙箱/降级任务显示「无沙箱」徽标，沙箱任务不显示', () => {
    const legacy = mount(SessionHeader, { task: baseTask, canCancel: true })
    expect(legacy.host.querySelector('[data-testid="session-no-sandbox"]')?.textContent).toContain('无沙箱')
    const off = mount(SessionHeader, {
      task: { ...baseTask, sandboxMode: 'off' } as unknown as Task,
      canCancel: true,
    })
    expect(off.host.querySelector('[data-testid="session-no-sandbox"]')).not.toBeNull()
    const sandbox = mount(SessionHeader, {
      task: { ...baseTask, sandboxMode: 'sandbox' } as unknown as Task,
      canCancel: true,
    })
    expect(sandbox.host.querySelector('[data-testid="session-no-sandbox"]')).toBeNull()
    // 移动端同样展示无沙箱徽标
    const compact = mount(SessionHeader, {
      task: { ...baseTask, sandboxMode: 'off' } as unknown as Task,
      canCancel: true,
      compact: true,
    })
    expect(compact.host.querySelector('[data-testid="session-no-sandbox"]')?.textContent).toContain('无沙箱')
  })

  it('仅 failed 沙箱任务显示「无沙箱重试」入口并 emit downgrade', () => {
    let clicks = 0
    const desktop = mount(SessionHeader, {
      task: { ...baseTask, status: 'failed', sandboxMode: 'sandbox' } as unknown as Task,
      canCancel: false,
      canRetry: true,
      canDowngradeRetry: true,
      onDowngrade: () => {
        clicks++
      },
    })
    const btn = desktop.host.querySelector('[data-testid="session-downgrade-retry"]') as HTMLButtonElement | null
    expect(btn).not.toBeNull()
    expect(btn!.textContent).toContain('无沙箱重试')
    btn!.click()
    expect(clicks).toBe(1)

    const compact = mount(SessionHeader, {
      task: { ...baseTask, status: 'failed', sandboxMode: 'sandbox' } as unknown as Task,
      canCancel: false,
      compact: true,
      canRetry: true,
      canDowngradeRetry: true,
    })
    expect(compact.host.querySelector('[data-testid="session-downgrade-retry"]')).not.toBeNull()

    const noDowngrade = mount(SessionHeader, {
      task: { ...baseTask, status: 'failed', sandboxMode: 'off' } as unknown as Task,
      canCancel: false,
      canRetry: true,
      canDowngradeRetry: false,
    })
    expect(noDowngrade.host.querySelector('[data-testid="session-downgrade-retry"]')).toBeNull()
  })
})
