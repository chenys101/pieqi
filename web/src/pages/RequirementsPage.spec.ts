import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia } from 'pinia'
import RequirementsPage from './RequirementsPage.vue'

const { listRequirements } = vi.hoisted(() => ({ listRequirements: vi.fn() }))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), back: vi.fn() }),
}))

// 首次加载失败、重试成功；store 不感知重试，页面本地状态负责「在途」。
vi.mock('@/services/api/requirements', () => ({
  listRequirements,
  getRequirement: vi.fn(),
  getRequirementOutcome: vi.fn(),
  listTasksForRequirement: vi.fn(),
}))

const RouterLinkStub = {
  name: 'RouterLink',
  props: { to: { type: [String, Object], required: false } },
  setup(_: unknown, { slots }: { slots: { default?: () => unknown } }) {
    return () => h('a', slots.default?.())
  },
}

const oneRow = {
  id: 'req-list-1',
  title: '演练·列表重试',
  status: 'active',
  project_path: 'D:/code/go/pieqi',
  path: 's0',
  graph_version: 0,
  created_at: '2026-12-08T00:00:00Z',
  updated_at: '2026-12-08T00:00:00Z',
}

const ERROR_TEXT = '加载失败：网络抖动'

/** 第二次请求由用例手动 settle，才能观测到「进行中」那一帧 */
let settleSecond: ((rows: typeof oneRow[]) => void) | null = null

function mount() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({ render: () => h(RequirementsPage) })
  app.use(createPinia())
  app.component('RouterLink', RouterLinkStub)
  app.mount(host)
  return { host, app }
}

/** 冲掉 store.loadList 的 await 链 + Vue 的渲染队列 */
async function settle() {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

function testid(host: HTMLElement, id: string) {
  return host.querySelector(`[data-testid="${id}"]`)
}

beforeEach(() => {
  document.body.innerHTML = ''
  settleSecond = null
  listRequirements.mockReset()
  listRequirements
    .mockRejectedValueOnce(new Error(ERROR_TEXT))
    .mockImplementationOnce(
      () =>
        new Promise<typeof oneRow[]>((resolve) => {
          settleSecond = resolve
        }),
    )
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('RequirementsPage 失败态重试入口', () => {
  it('AC-1.1：首次加载失败且无数据时，错误文案旁出现「重试」按钮', async () => {
    const { host, app } = mount()
    await settle()

    expect(testid(host, 'req-error')?.textContent?.trim()).toBe(ERROR_TEXT)
    const retry = testid(host, 'req-retry') as HTMLButtonElement | null
    expect(retry, '错误态应有重试按钮').not.toBeNull()
    expect(retry!.textContent?.trim()).toBe('重试')
    expect(retry!.disabled).toBe(false)
    expect(testid(host, 'req-row')).toBeNull()
    expect(listRequirements).toHaveBeenCalledTimes(1)

    app.unmount()
  })

  it('AC-1.2 / AC-1.4：点「重试」再发一次请求，在途禁用且连点不重复发', async () => {
    const { host, app } = mount()
    await settle()

    const retry = testid(host, 'req-retry') as HTMLButtonElement
    retry.click()
    await settle()

    expect(listRequirements, '重试应再发一次 GET /api/requirements').toHaveBeenCalledTimes(2)
    expect(retry.disabled, '在途按钮必须禁用').toBe(true)
    expect(retry.textContent?.trim(), '文案恒为「重试」，不随状态跳动').toBe('重试')
    expect(testid(host, 'req-error')?.textContent?.trim(), '在途保留原错误文案').toBe(ERROR_TEXT)

    // 禁用之外还有 retry() 内的双保险：连点两下不增加请求
    retry.click()
    retry.click()
    await settle()
    expect(listRequirements).toHaveBeenCalledTimes(2)

    settleSecond?.([oneRow]) // 收尾，避免留一个悬挂 Promise
    await settle()
    app.unmount()
  })

  it('AC-1.3：重试成功后列表出现、错误提示消失', async () => {
    const { host, app } = mount()
    await settle()

    ;(testid(host, 'req-retry') as HTMLButtonElement).click()
    await settle()
    settleSecond?.([oneRow])
    await settle()

    expect(host.querySelectorAll('[data-testid="req-row"]')).toHaveLength(1)
    expect(host.textContent).toContain('演练·列表重试')
    expect(testid(host, 'req-error'), '成功后错误提示必须消失').toBeNull()
    expect(testid(host, 'req-retry'), '成功后重试按钮随错误分支一起消失').toBeNull()
    expect(listRequirements).toHaveBeenCalledTimes(2)

    app.unmount()
  })
})

describe('RequirementsPage 状态标签', () => {
  // AC-3.7：需求页把 testing 显示为「验收中」，不显示原始英文串。
  // statusLabel 是 <script setup> 内的局部常量（本仓 .vue 无具名导出惯例），
  // 故经渲染结果断言该映射：模板 `statusLabel[r.status] || r.status` 命中标签时
  // 输出「验收中」，未命中则回退成原始英文 status —— 两条判据一起把映射锁死。
  it('AC-3.7：statusLabel.testing === 验收中，testing 行走标签不回退英文串', async () => {
    listRequirements.mockReset()
    listRequirements.mockResolvedValueOnce([
      { ...oneRow, id: 'req-testing', status: 'testing' as const },
    ])

    const { host, app } = mount()
    await settle()

    const row = testid(host, 'req-row')
    expect(row, 'testing 需求应渲染一行').not.toBeNull()

    // 状态标签是带 shrink-0 + text-muted 的那个 span（徽标是 text-accent，项目路径是 div）。
    const statusEl = row!.querySelector('span.shrink-0.text-muted')
    expect(statusEl, '应有状态标签').not.toBeNull()
    expect(statusEl!.textContent?.trim(), 'statusLabel.testing 应为「验收中」').toBe('验收中')
    expect(row!.textContent, '不得显示原始英文串 testing').not.toContain('testing')

    app.unmount()
  })
})
