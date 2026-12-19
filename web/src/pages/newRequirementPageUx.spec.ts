import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { createApp, h, ref, type Component } from 'vue'
import { createPinia } from 'pinia'
import NewRequirementPage from './NewRequirementPage.vue'

const isMobile = ref(false)

vi.mock('@/composables/useResponsive', () => ({
  useResponsive: () => ({ isMobile, isWide: ref(false) }),
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), back: vi.fn() }),
}))

vi.mock('@/services/api/settings', () => ({
  getSettings: vi.fn(async () => ({ default_project_path: '', default_workflow_id: '' })),
}))

vi.mock('@/services/api/tasks', () => ({
  // 默认空清单：既有用例靠「自定义路径」输入框填 cwd；下拉交互另测。
  getTasks: vi.fn(async () => ({ tasks: [], groups: [] })),
}))

vi.mock('@/services/api/workflows', () => ({
  listWorkflows: vi.fn(async () => ({
    workflows: [
      { id: 's1-plan-serial', label: 'S1 · plan then serial', version: '1', is_default: true },
      { id: 's2-dag', label: 'S2 · requirement DAG', version: '1' },
    ],
    default_id: 's1-plan-serial',
  })),
}))

vi.mock('@/services/api/requirements', () => ({
  createRequirement: vi.fn(async () => ({ id: 'new-id' })),
  patchRequirement: vi.fn(async () => ({})),
}))

const RouterLinkStub = {
  name: 'RouterLink',
  props: { to: { type: [String, Object], required: false } },
  setup(_: unknown, { slots }: { slots: { default?: () => unknown } }) {
    return () => h('a', slots.default?.())
  },
}

function mount(comp: Component, props: Record<string, unknown> = {}) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({ render: () => h(comp, props) })
  app.use(createPinia())
  app.component('RouterLink', RouterLinkStub)
  app.mount(host)
  return { host, app }
}

describe('ac3：新建需求页返回箭头按视口', () => {
  beforeEach(() => {
    isMobile.value = false
    document.body.innerHTML = ''
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('桌面（非 compact）：标题最左不渲染返回箭头', () => {
    isMobile.value = false
    const { host, app } = mount(NewRequirementPage)
    expect(host.querySelector('[data-testid="new-requirement-back"]')).toBeNull()
    expect(host.textContent).toContain('新建需求')
    app.unmount()
  })

  it('移动端 compact：保留返回箭头', () => {
    isMobile.value = true
    const { host, app } = mount(NewRequirementPage)
    const back = host.querySelector('[data-testid="new-requirement-back"]')
    expect(back).not.toBeNull()
    app.unmount()
  })
})

describe('新建需求材料门禁与入口分立', () => {
  beforeEach(() => {
    isMobile.value = false
    document.body.innerHTML = ''
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('空表单主按钮是「创建需求」且因缺材料禁用', async () => {
    const { host, app } = mount(NewRequirementPage)
    await Promise.resolve()
    await Promise.resolve()
    const btn = host.querySelector('[data-testid="new-requirement-submit"]') as HTMLButtonElement
    expect(btn, '缺少 sticky 创建按钮').not.toBeNull()
    // 文案刻意不再承诺「启动 PE」：点下去只建需求 + 跳详情页，启动是下一步的事
    expect(btn.textContent?.trim()).toBe('创建需求')
    expect(btn.disabled).toBe(true)
    // 空表优先拦标题；材料门禁在有标题+cwd 后才会冒出
    expect(host.querySelector('[data-testid="new-requirement-block-reason"]')?.textContent).toContain('标题')
    expect(host.textContent).not.toContain('S0 短路径')
    expect(host.textContent).toContain('新建任务')
    app.unmount()
  })
})

describe('C1：实现方式三选一（建需求只问当场知道的事）', () => {
  beforeEach(() => {
    isMobile.value = false
    document.body.innerHTML = ''
  })
  afterEach(() => {
    document.body.innerHTML = ''
  })

  async function settle() {
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
  }

  function type(host: HTMLElement, testid: string, value: string) {
    const el = host.querySelector(`[data-testid="${testid}"]`) as HTMLInputElement | HTMLTextAreaElement
    el.value = value
    el.dispatchEvent(new Event('input'))
  }

  it('三档齐、默认最后一档；选「有想法」没说清思路时拦住', async () => {
    const { host, app } = mount(NewRequirementPage)
    await settle()

    const radios = host.querySelectorAll('input[name="solution-pref"]') as NodeListOf<HTMLInputElement>
    expect(radios.length, '应该是 auto / user_idea / force_compare 三档').toBe(3)
    // 默认「没想过，按你的判断来」：不问出来的默认值才是真默认值
    expect(radios[2].checked).toBe(true)
    expect(host.textContent).toContain('实现方式你现在有想法吗？')

    // 路径/流程包不再摆在这一步让人选
    expect(host.querySelector('[data-testid="path-s1"]')).toBeNull()
    expect(host.querySelector('[data-testid="path-s2"]')).toBeNull()

    // 填到只差「思路」这一步
    type(host, 'new-requirement-title', 'Bot 创建流程')
    type(host, 'new-requirement-project', 'D://repo')
    type(host, 'new-requirement-ac', '用户能一键建 Bot')
    await settle()

    const submit = host.querySelector('[data-testid="new-requirement-submit"]') as HTMLButtonElement
    expect(submit.disabled, '默认档不需要额外输入').toBe(false)

    // 选 A：不给描述就等于既不让 agent 沿用思路、又告诉它别给方案
    radios[0].checked = true
    radios[0].dispatchEvent(new Event('change'))
    await settle()

    const idea = host.querySelector('[data-testid="new-requirement-solution-idea"]')
    expect(idea, '选 A 必须出现描述框').not.toBeNull()
    expect(submit.disabled).toBe(true)
    expect(host.querySelector('[data-testid="new-requirement-block-reason"]')?.textContent).toContain('思路')

    type(host, 'new-requirement-solution-idea', '复用现成 webhook 客户端')
    await settle()
    expect(submit.disabled).toBe(false)

    app.unmount()
  })
})

describe('流程包：自动判在包上，path 由包反推', () => {
  beforeEach(() => {
    isMobile.value = false
    document.body.innerHTML = ''
  })
  afterEach(() => {
    document.body.innerHTML = ''
    vi.clearAllMocks()
  })

  async function settle() {
    for (let i = 0; i < 6; i++) await Promise.resolve()
  }

  function type(host: HTMLElement, testid: string, value: string) {
    const el = host.querySelector(`[data-testid="${testid}"]`) as HTMLInputElement | HTMLTextAreaElement
    el.value = value
    el.dispatchEvent(new Event('input'))
  }

  /** Select 的 data-testid 落在组件根 div 上，真正的 <select> 在里面 */
  function selectOf(host: HTMLElement): HTMLSelectElement {
    return host.querySelector('[data-testid="new-requirement-workflow"] select') as HTMLSelectElement
  }

  it('默认用设置里的包；AC≥5 升到 S2 包；手动指定后不再跟随', async () => {
    const { host, app } = mount(NewRequirementPage)
    await settle()

    expect(selectOf(host), '流程包必须能改，不能只能去设置页改全局默认').not.toBeNull()
    expect(selectOf(host).value).toBe('s1-plan-serial')

    // S0 是短路径 Task 的包，不该出现在需求里
    const ids = [...selectOf(host).options].map((o) => o.value)
    expect(ids).not.toContain('s0-single')

    type(host, 'new-requirement-ac', ['a', 'b', 'c', 'd', 'e'].join('\n'))
    await settle()
    expect(selectOf(host).value, 'AC≥5 应该换包，而不是只写个 path 标签').toBe('s2-dag')
    expect(host.querySelector('[data-testid="new-requirement-advanced-summary"]')?.textContent).toContain('s2-dag')
    expect(host.querySelector('[data-testid="new-requirement-auto-note"]')?.textContent).toContain('AC ≥5')

    // 手动改回 S1 后，材料再怎么变都不该被启发式覆盖
    selectOf(host).value = 's1-plan-serial'
    selectOf(host).dispatchEvent(new Event('change'))
    await settle()
    type(host, 'new-requirement-title', '多仓前后端联动改造')
    await settle()
    expect(selectOf(host).value, '手改过就别再跟人抢').toBe('s1-plan-serial')
    expect(host.querySelector('[data-testid="new-requirement-auto-note"]')?.textContent).toContain('已手动指定')

    app.unmount()
  })

  it('提交时 path 与包一致（不允许出现 path=s2 但包是 s1）', async () => {
    const { createRequirement } = await import('@/services/api/requirements')
    const { host, app } = mount(NewRequirementPage)
    await settle()

    type(host, 'new-requirement-title', 'Bot 创建流程')
    type(host, 'new-requirement-project', 'D://repo')
    type(host, 'new-requirement-ac', ['a', 'b', 'c', 'd', 'e'].join('\n'))
    await settle()

    const submit = host.querySelector('[data-testid="new-requirement-submit"]') as HTMLButtonElement
    expect(submit.disabled).toBe(false)
    submit.click()
    await settle()

    const arg = (createRequirement as unknown as { mock: { calls: unknown[][] } }).mock.calls[0][0] as {
      path: string
      workflow_id: string
    }
    expect(arg.workflow_id).toBe('s2-dag')
    expect(arg.path, 'path 必须由包反推，两者不能各判一份').toBe('s2')

    app.unmount()
  })
})

describe('项目：与新建任务同口径的历史项目下拉', () => {
  beforeEach(() => {
    isMobile.value = false
    document.body.innerHTML = ''
  })
  afterEach(() => {
    document.body.innerHTML = ''
  })

  async function settle() {
    for (let i = 0; i < 8; i++) await Promise.resolve()
  }

  it('有历史项目时「更改」展开下拉，选中后摘要更新', async () => {
    const { useTaskStore } = await import('@/stores/task')
    const piniaHost = document.createElement('div')
    document.body.appendChild(piniaHost)
    const { createPinia } = await import('pinia')
    const { createApp, h } = await import('vue')
    // 先灌历史项目再挂载：与真实「列表已在 store」同序，避免先空清单把模式钉在 path
    const pinia = createPinia()
    const boot = createApp({ render: () => null })
    boot.use(pinia)
    boot.mount(piniaHost)
    const store = useTaskStore()
    store.tasks = [
      {
        id: 't1',
        title: 'x',
        status: 'completed',
        prompt: '',
        project: 'pieqi',
        projectPath: 'D:\\code\\go\\pieqi',
        agent: 'claude',
        model: '',
        mode: '',
        modes: [],
        sessionId: '',
        createdAt: '2026-12-01T00:00:00Z',
        updatedAt: '2026-12-01T00:00:00Z',
      } as never,
    ]
    store.loaded = true

    const host = document.createElement('div')
    document.body.appendChild(host)
    const app = createApp({ render: () => h(NewRequirementPage) })
    app.use(pinia)
    app.component('RouterLink', RouterLinkStub)
    app.mount(host)
    await settle()

    // 有默认/最近项目时选择器默认收起；点「更改」才摊开
    let select = host.querySelector(
      '[data-testid="new-requirement-project-select"] select',
    ) as HTMLSelectElement | null
    if (!select) {
      const edit = host.querySelector(
        '[data-testid="new-requirement-project-edit"]',
      ) as HTMLButtonElement
      expect(edit, '应有更改按钮').not.toBeNull()
      edit.click()
      await settle()
      select = host.querySelector(
        '[data-testid="new-requirement-project-select"] select',
      ) as HTMLSelectElement
    }
    expect(select, '应出现历史项目下拉').not.toBeNull()
    const values = [...select!.options].map((o) => o.value)
    expect(values).toContain('D:\\code\\go\\pieqi')

    expect(host.querySelector('[data-testid="new-requirement-project-summary"]')?.textContent).toContain(
      'pieqi',
    )

    app.unmount()
    boot.unmount()
  })
})

describe('P1：运行环境沙箱默认值开关（三态）', () => {
  beforeEach(() => {
    isMobile.value = false
    document.body.innerHTML = ''
  })
  afterEach(() => {
    document.body.innerHTML = ''
  })

  async function settle() {
    for (let i = 0; i < 8; i++) await Promise.resolve()
  }
  function type(host: HTMLElement, testid: string, value: string) {
    const el = host.querySelector(`[data-testid="${testid}"]`) as HTMLInputElement | HTMLTextAreaElement
    el.value = value
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }
  /**
   * 在同一实例上完成「可选 toggles → 填表 → 提交」，读回 createRequirement 的 payload。
   * toggles 次数：0=不触碰；1=显式开；2=开了又关。
   */
  async function submitWithToggles(toggles: number) {
    const { createRequirement } = await import('@/services/api/requirements')
    vi.mocked(createRequirement).mockClear()
    const { host, app } = mount(NewRequirementPage)
    await settle()
    const sw = host.querySelector('[data-testid="new-requirement-sandbox-switch"]') as HTMLButtonElement
    expect(sw, '缺少运行环境沙箱开关').not.toBeNull()
    expect(sw.getAttribute('aria-checked')).toBe('false')
    expect(host.textContent).toContain('只影响之后启动的任务')
    expect(host.textContent).toContain('强制使用独立 worktree')
    for (let i = 0; i < toggles; i++) {
      sw.click()
      await settle()
    }
    type(host, 'new-requirement-title', '带沙箱的需求')
    type(host, 'new-requirement-project', 'D://repo')
    type(host, 'new-requirement-ac', 'a\nb')
    await settle()
    const btn = host.querySelector('[data-testid="new-requirement-submit"]') as HTMLButtonElement
    expect(btn.disabled).toBe(false)
    btn.click()
    await settle()
    const arg = (createRequirement as unknown as { mock: { calls: unknown[][] } }).mock.calls[0][0] as {
      sandbox_enabled?: boolean
    }
    app.unmount()
    return { arg, swChecked: sw.getAttribute('aria-checked') }
  }

  it('不触碰时不发 sandbox_enabled（默认关）', async () => {
    const { arg } = await submitWithToggles(0)
    expect(arg).not.toHaveProperty('sandbox_enabled')
  })

  it('显式开启 → sandbox_enabled=true', async () => {
    const { arg, swChecked } = await submitWithToggles(1)
    expect(swChecked).toBe('true')
    expect(arg.sandbox_enabled).toBe(true)
  })

  it('显式开启后再关闭 → sandbox_enabled=false（仍是显式值）', async () => {
    const { arg, swChecked } = await submitWithToggles(2)
    expect(swChecked).toBe('false')
    expect(arg.sandbox_enabled).toBe(false)
  })
})
