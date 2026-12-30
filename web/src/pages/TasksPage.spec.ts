import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia } from 'pinia'
import TasksPage from './TasksPage.vue'

const { listSessions, patchSessionModel, listBots, getAgentModels } = vi.hoisted(() => ({
  listSessions: vi.fn(),
  patchSessionModel: vi.fn(),
  listBots: vi.fn(),
  getAgentModels: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
}))

vi.mock('@/services/api/sessions', () => ({ listSessions, patchSessionModel }))
vi.mock('@/services/api/bots', () => ({
  listBots,
  channelLabel: (ch: string) => (ch === 'lark' ? '飞书' : ch),
}))
vi.mock('@/services/api/agents', () => ({ getAgentModels }))

const RouterLinkStub = {
  name: 'RouterLink',
  props: { to: { type: [String, Object], required: false } },
  setup(props: { to?: string }) {
    return () => h('a', { href: String(props.to || '') }, 'link')
  },
}

function session(over: Record<string, unknown> = {}) {
  return {
    id: 's-1',
    title: '自选股复盘',
    bot_id: 'bot-a',
    bot_name: '数据问答 · 小派',
    channel: 'lark',
    origin_channel: 'web',
    source: 'web',
    source_name: 'Web 对话',
    source_badge: 'Web 对话',
    model: 'model-a',
    status: 'completed',
    task_status: 'completed',
    created_at: '2026-12-30T10:00:00Z',
    updated_at: '2026-12-30T10:00:00Z',
    ...over,
  }
}

function pageResponse(over: Record<string, unknown> = {}) {
  return {
    sessions: [session()],
    total: 1,
    page: 1,
    page_size: 10,
    total_pages: 1,
    has_more: false,
    server_side_pagination: true,
    source_badges: ['Web 对话', '飞书'],
    no_debug_isolation: true,
    debug_isolated: false,
    no_debug_source: true,
    stats_not_isolated: true,
    stats: {
      total: 1,
      window: 1,
      web_count: 1,
      feishu_count: 0,
      lark_count: 0,
      im_count: 0,
      debug_count: 0,
      sources: { web: 1 },
      source_badges: ['Web 对话'],
      no_debug_isolation: true,
      debug_isolated: false,
      stats_isolated: false,
      stats_not_isolated: true,
      no_debug_source: true,
    },
    ...over,
  }
}

async function settle() {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

function mount() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({ render: () => h(TasksPage) })
  app.use(createPinia())
  app.component('RouterLink', RouterLinkStub)
  app.mount(host)
  return { host, app }
}

beforeEach(() => {
  document.body.innerHTML = ''
  listSessions.mockReset()
  patchSessionModel.mockReset()
  listBots.mockReset()
  getAgentModels.mockReset()
  listBots.mockResolvedValue({
    bots: [{ id: 'bot-a', name: '数据问答 · 小派', exec_config: { agent: 'no-such-agent', model: '' } }],
  })
  getAgentModels.mockResolvedValue({
    agent: 'no-such-agent',
    models: [
      { value: 'model-a', name: '模型 A' },
      { value: 'model-b', name: '模型 B' },
    ],
  })
  listSessions.mockResolvedValue(pageResponse())
  patchSessionModel.mockResolvedValue({ ok: true, changed: true, model: 'model-b' })
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('TasksPage 会话管理（/tasks）', () => {
  it('首屏服务端分页加载、来源徽标与无 debug 隔离标注', async () => {
    const { host, app } = mount()
    await settle()

    expect(listSessions).toHaveBeenCalledWith(
      expect.objectContaining({ page: 1, pageSize: 10, botId: '', channel: '', source: '', q: '' }),
    )
    expect(host.querySelectorAll('[data-testid="session-row"]')).toHaveLength(1)
    expect(host.querySelector('[data-testid="session-source-badge"]')?.textContent?.trim()).toBe('Web 对话')
    expect(host.textContent).toContain('无 debug 来源、无统计隔离')
    app.unmount()
  })

  it('筛选 / 搜索 / 翻页走服务端参数，原地改模型调用 PATCH 并更新行', async () => {
    listSessions.mockResolvedValueOnce(pageResponse({ total: 22, total_pages: 3, has_more: true }))
    listSessions.mockResolvedValue(pageResponse())
    const { host, app } = mount()
    await settle()

    // 翻页：page=2
    const next = host.querySelector('[data-testid="session-page-next"]') as HTMLButtonElement
    next.click()
    await settle()
    expect(listSessions).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2 }))

    // 来源筛选：重置 page=1 且带 source
    const sourceSel = host.querySelector('[data-testid="session-filter-source"]') as HTMLSelectElement
    sourceSel.value = 'lark'
    sourceSel.dispatchEvent(new Event('change'))
    await settle()
    expect(listSessions).toHaveBeenLastCalledWith(expect.objectContaining({ source: 'lark', page: 1 }))

    // 搜索：防抖后带 q
    const search = host.querySelector('[data-testid="session-search"]') as HTMLInputElement
    search.value = '自选股'
    search.dispatchEvent(new Event('input'))
    await new Promise((r) => setTimeout(r, 320))
    await settle()
    expect(listSessions).toHaveBeenLastCalledWith(expect.objectContaining({ q: '自选股', page: 1 }))

    // 原地改模型：PATCH 落盘 + 行 data-model 更新
    const modelSel = host.querySelector('[data-testid="session-row"] [data-testid="session-model"]') as HTMLSelectElement
    modelSel.value = 'model-b'
    modelSel.dispatchEvent(new Event('change'))
    await settle()
    expect(patchSessionModel).toHaveBeenCalledWith('s-1', 'model-b')
    expect(host.querySelector('[data-testid="session-row"]')?.getAttribute('data-model')).toBe('model-b')
    app.unmount()
  })
})
