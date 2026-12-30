import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import EmployeeContextDrawer from './EmployeeContextDrawer.vue'
import type { BotContextDto, BotDto } from '@/types/api'

const { getBotContext, getBotPromptPreview } = vi.hoisted(() => ({
  getBotContext: vi.fn(),
  getBotPromptPreview: vi.fn(),
}))
vi.mock('@/services/api/bots', () => ({ getBotContext, getBotPromptPreview }))

const bot: BotDto = {
  id: 'bot-ctx',
  channel: 'lark',
  name: '上下文 · 小派',
  role: 'member',
  has_sys_prompt: true,
  sys_prompt_len: 10,
  app_id: 'app',
  exec_config: {
    agent: 'agent-x',
    model: 'model-a',
    project_path: '/p',
    conversation_enabled: true,
    allowed_users: [],
    sandbox: true,
    mcp_servers: ['mcp-1'],
  },
  disabled: false,
  created_at: '2026-12-30T00:00:00Z',
}

function ctxResp(conv: string): BotContextDto {
  const prompt = `--- L1 全局 ---\n全局\n\n--- CTX 发送者上下文 · 自动注入 ---\n会话：${conv}\nowner：web:admin\n\n--- 用户消息 ---\n`
  return {
    bot_id: bot.id,
    read_only: true,
    scope: { owner_key: 'web:admin', identity: 'admin', conversationId: conv, channel: 'web', chat_type: 'p2p', source: 'query' },
    prompt: {
      blocks: [
        { layer: 'L1', source: '全局 · config.yaml', text: '全局', chars: 2 },
        { layer: 'CTX', source: '发送者上下文 · 自动注入', text: `会话：${conv}\nowner：web:admin`, chars: 20 },
      ],
      total_chars: 22,
      prompt,
    },
    tools: {
      agent: 'agent-x',
      model: 'model-a',
      mcp_bindings: [{ id: 'mcp-1', name: 'ctx-mcp', transport: 'stdio', enabled: true } as never],
      readonly_mcp_tools: ['mcp__ctx-mcp__read_quote'],
    },
    sandbox: { enabled: true, mode: 'sandbox' },
    channel: { channel: 'lark', name: bot.name, bound: true, app_id: 'app', disabled: false, channel_enabled: false, ready: true },
    memory: {
      owner_key: 'web:admin',
      files: [{ name: 'MEMORY.md', tier: 'TEAM', daily: false, chars: 10 }],
      count: 1,
    },
    activity: {
      recent: [
        {
          id: 't-1',
          status: 'completed',
          title: '任务 1',
          origin_channel: 'web',
          created_at: '2026-12-30T00:00:00Z',
          updated_at: '2026-12-30T00:00:01Z',
        },
      ],
      count: 1,
      total: 1,
      limit: 10,
    },
  }
}

async function settle() {
  for (let i = 0; i < 10; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

function mountDeps(conversationId: string) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({
    render: () => h(EmployeeContextDrawer, { open: true, bot, conversationId, ownerKey: 'web:admin' }),
  })
  app.mount(host)
  return { host, app }
}

beforeEach(() => {
  document.body.innerHTML = ''
  getBotContext.mockReset()
  getBotPromptPreview.mockReset()
  getBotContext.mockImplementation(async (_id: string, scope: { conversationId?: string }) =>
    ctxResp(scope?.conversationId || 'conv-a'),
  )
  getBotPromptPreview.mockImplementation(async (_id: string, scope: { conversationId?: string }) => {
    const r = ctxResp(scope?.conversationId || 'conv-a')
    return { blocks: r.prompt.blocks, total_chars: r.prompt.total_chars, prompt: r.prompt.prompt }
  })
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('EmployeeContextDrawer 上下文检查器', () => {
  it('只读聚合各区块并绑定员工/会话/owner；预览与注入逐字一致', async () => {
    getBotContext.mockResolvedValueOnce(ctxResp('conv-a'))
    getBotPromptPreview.mockResolvedValueOnce({
      blocks: ctxResp('conv-a').prompt.blocks,
      total_chars: 22,
      prompt: ctxResp('conv-a').prompt.prompt,
    })
    const { host, app } = mountDeps('conv-a')
    await settle()

    expect(getBotContext).toHaveBeenCalledWith('bot-ctx', { conversationId: 'conv-a', ownerKey: 'web:admin' })
    const root = document.querySelector('[data-testid="emp-context"]')!
    expect(root.getAttribute('data-bot-id')).toBe('bot-ctx')
    expect(root.getAttribute('data-conversation-id')).toBe('conv-a')
    expect(root.getAttribute('data-owner-key')).toBe('web:admin')
    expect(document.querySelectorAll('[data-testid="emp-context-block"]')).toHaveLength(2)
    expect(document.querySelector('[data-testid="emp-context-preview-match"]')?.textContent).toContain('逐字一致')
    expect(document.querySelector('[data-testid="emp-context-preview"]')?.textContent).toBe(ctxResp('conv-a').prompt.prompt)
    expect(document.querySelector('[data-testid="emp-context-tools"]')?.textContent).toContain('ctx-mcp')
    expect(document.querySelector('[data-testid="emp-context-sandbox"]')?.getAttribute('data-enabled')).toBe('true')
    expect(document.querySelector('[data-testid="emp-context-activity-item"]')?.textContent).toContain('t-1')

    ;(document.querySelector('[data-testid="context-jump-memory"]') as HTMLButtonElement).click()
    expect(app).toBeTruthy()
    app.unmount()
  })

  it('切换会话重新请求并刷新 CTX/预览，不串台', async () => {
    getBotContext.mockImplementation(async (_id: string, scope: { conversationId?: string }) => ctxResp(scope?.conversationId || 'conv-a'))
    getBotPromptPreview.mockImplementation(async (_id: string, scope: { conversationId?: string }) => {
      const c = ctxResp(scope?.conversationId || 'conv-a')
      return { blocks: c.prompt.blocks, total_chars: c.prompt.total_chars, prompt: c.prompt.prompt }
    })
    const host = document.createElement('div')
    document.body.appendChild(host)
    const app = createApp({
      render: () => h(EmployeeContextDrawer, { open: true, bot, conversationId: 'conv-a', ownerKey: 'web:admin' }),
    })
    app.mount(host)
    await settle()
    expect(document.querySelector('[data-testid="emp-context-block"][data-layer="CTX"] pre')?.textContent).toContain('会话：conv-a')

    // 改传 conv-b（模拟同员工切换会话）
    app.unmount()
    const host2 = document.createElement('div')
    document.body.appendChild(host2)
    const app2 = createApp({
      render: () => h(EmployeeContextDrawer, { open: true, bot, conversationId: 'conv-b', ownerKey: 'web:admin' }),
    })
    app2.mount(host2)
    await settle()
    expect(getBotContext).toHaveBeenLastCalledWith('bot-ctx', { conversationId: 'conv-b', ownerKey: 'web:admin' })
    expect(document.querySelector('[data-testid="emp-context"]')?.getAttribute('data-conversation-id')).toBe('conv-b')
    expect(document.querySelector('[data-testid="emp-context-block"][data-layer="CTX"] pre')?.textContent).toContain('会话：conv-b')
    expect(document.querySelector('[data-testid="emp-context-preview"]')?.textContent).toBe(ctxResp('conv-b').prompt.prompt)
    app2.unmount()
  })
})
