import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import EmployeeHealthDrawer from './EmployeeHealthDrawer.vue'
import type { BotDto } from '@/types/api'

const { getBotHealth, testBotModel, testBotChannel } = vi.hoisted(() => ({
  getBotHealth: vi.fn(),
  testBotModel: vi.fn(),
  testBotChannel: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
}))
vi.mock('@/services/api/bots', () => ({ getBotHealth, testBotModel, testBotChannel }))

const bot: BotDto = {
  id: 'bot-h',
  channel: 'lark',
  name: '健康诊断 · 小派',
  role: 'member',
  has_sys_prompt: true,
  sys_prompt_len: 10,
  app_id: 'app',
  exec_config: {
    agent: 'no-such-agent',
    model: 'model-a',
    project_path: '/p',
    conversation_enabled: true,
    allowed_users: [],
    sandbox: false,
    mcp_servers: [],
  },
  disabled: false,
  created_at: '2026-12-30T00:00:00Z',
}

function healthResp(round: number) {
  return {
    bot_id: 'bot-h',
    status: round === 1 ? 'healthy' : 'error',
    message: round === 1 ? '全部检查项正常' : '发现 渠道 异常',
    live: true,
    checked_at: '2026-12-30T00:00:00Z',
    checks: [
      {
        id: 'bot_config',
        name: '员工配置完整性',
        category: 'config',
        status: 'healthy',
        message: '员工配置完整',
        action: { label: '去配置', route: '/employees' },
      },
      {
        id: 'channel',
        name: '渠道',
        category: 'channel',
        status: round === 1 ? 'healthy' : 'error',
        message: round === 1 ? '渠道正常' : '渠道断线',
        action: { label: '去修复', route: '/settings' },
      },
    ],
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
  const app = createApp({ render: () => h(EmployeeHealthDrawer, { open: true, bot }) })
  app.mount(host)
  return { host, app }
}

beforeEach(() => {
  document.body.innerHTML = ''
  getBotHealth.mockReset()
  testBotModel.mockReset()
  testBotChannel.mockReset()
  getBotHealth.mockResolvedValueOnce(healthResp(1)).mockResolvedValueOnce(healthResp(2))
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('EmployeeHealthDrawer 健康抽屉', () => {
  it('打开实时请求并渲染 status / message / action；刷新后实时更新', async () => {
    const { app } = mount()
    await settle()

    expect(getBotHealth).toHaveBeenCalledTimes(1)
    expect(document.querySelectorAll('[data-testid="health-check"]')).toHaveLength(2)
    const channel = document.querySelector('[data-check-id="channel"]')
    expect(channel?.getAttribute('data-status')).toBe('healthy')
    expect(channel?.querySelector('[data-testid="health-check-message"]')?.textContent).toContain('渠道正常')
    expect(channel?.querySelector('[data-testid="health-check-action"]')?.textContent).toContain('去修复')

    ;(document.querySelector('[data-testid="health-refresh"]') as HTMLButtonElement).click()
    await settle()
    expect(getBotHealth).toHaveBeenCalledTimes(2)
    const channel2 = document.querySelector('[data-check-id="channel"]')
    expect(channel2?.getAttribute('data-status')).toBe('error')
    expect(channel2?.querySelector('[data-testid="health-check-message"]')?.textContent).toContain('渠道断线')
    expect(document.querySelector('[data-testid="health-overall"]')?.textContent?.trim()).toBe('error')
    app.unmount()
  })

  it('模型 / 渠道单项测试显示延迟与可读失败原因', async () => {
    testBotModel.mockResolvedValueOnce({
      ok: true,
      status: 'healthy',
      latency_ms: 37,
      agent: 'no-such-agent',
      message: '模型可用（延迟 37ms）',
      checked_at: '2026-12-30T00:00:00Z',
    })
    testBotChannel.mockResolvedValueOnce({
      ok: false,
      status: 'error',
      latency_ms: 2,
      channel: 'lark',
      channel_status: 'unbound',
      bound: false,
      message: '渠道测试失败：未绑定渠道',
      error: '未绑定渠道',
      checked_at: '2026-12-30T00:00:00Z',
    })
    const { app } = mount()
    await settle()

    ;(document.querySelector('[data-testid="health-test-model"]') as HTMLButtonElement).click()
    await settle()
    expect(document.querySelector('[data-testid="health-model-result"]')?.textContent).toContain('37ms')

    ;(document.querySelector('[data-testid="health-test-channel"]') as HTMLButtonElement).click()
    await settle()
    expect(document.querySelector('[data-testid="health-channel-result"]')?.textContent).toContain('未绑定渠道')
    app.unmount()
  })
})
