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
