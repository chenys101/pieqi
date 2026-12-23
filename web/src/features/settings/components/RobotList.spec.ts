import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import RobotList from './RobotList.vue'
import { listBots, updateBot, getBotPrompt } from '@/services/api/bots'
import { getLarkStatus } from '@/services/api/larkreg'
import type { BotDto, BotExecConfigDto } from '@/types/api'

// 创建弹层另有自己的测试与 e2e；这里只验证列表 / 就地编辑，避免把它的一串依赖拖进来。
vi.mock('./RobotCreateModal.vue', () => ({
  default: { name: 'RobotCreateModal', render: () => null },
}))
vi.mock('@/services/api/bots', () => ({
  listBots: vi.fn(),
  updateBot: vi.fn(),
  deleteBot: vi.fn(),
  getBotPrompt: vi.fn(),
}))
vi.mock('@/services/api/larkreg', () => ({
  getLarkStatus: vi.fn(),
}))

function exec(over: Partial<BotExecConfigDto> = {}): BotExecConfigDto {
  return {
    agent: 'claude',
    model: 'sonnet',
    project_path: '/work/project-a',
    conversation_enabled: true,
    allowed_users: ['ou_alice'],
    sandbox: false,
    ...over,
  }
}

function bot(over: Partial<BotDto> = {}): BotDto {
  return {
    id: 'bot-1',
    channel: 'lark',
    name: '飞书 · 管理员',
    role: 'admin',
    sys_prompt: '',
    has_sys_prompt: false,
    sys_prompt_len: 0,
    app_id: 'cli_test',
    exec_config: exec(),
    disabled: false,
    created_at: '2026-12-09T00:00:00Z',
    ...over,
  }
}

/** 等 onMounted 的两段请求（列表 + larkreg 状态）与 Vue 渲染都落定 */
async function flush() {
  await new Promise((r) => setTimeout(r, 0))
  await nextTick()
}

async function mount(bots: BotDto[]): Promise<HTMLElement> {
  vi.mocked(listBots).mockResolvedValue({ bots })
  const host = document.createElement('div')
  document.body.appendChild(host)
  createApp({ render: () => h(RobotList) }).mount(host)
  await flush()
  return host
}

function buttonByText(host: HTMLElement, text: string): HTMLButtonElement {
  const hit = [...host.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)
  if (!hit) throw new Error(`找不到按钮：${text}`)
  return hit as HTMLButtonElement
}

function field<T extends HTMLInputElement | HTMLTextAreaElement = HTMLInputElement>(
  host: HTMLElement,
  cls: string,
): T {
  const el = host.querySelector<T>(`.bot-exec-form .${cls}`)
  if (!el) throw new Error(`找不到字段：${cls}`)
  return el
}

function setValue(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
}

async function openForm(host: HTMLElement) {
  buttonByText(host, '配置').click()
  await nextTick()
  return host.querySelector<HTMLElement>('.bot-exec-form')!
}

beforeEach(() => {
  vi.mocked(getLarkStatus).mockResolvedValue({ registered: true })
  vi.mocked(getBotPrompt).mockResolvedValue('')
  vi.mocked(updateBot).mockReset()
})

afterEach(() => {
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

describe('RobotList · Bot 执行配置（AC-1.3）', () => {
  it('点「配置」后五个字段按 GET /api/bots 的 exec_config 回显', async () => {
    const host = await mount([bot()])
    await openForm(host)

    expect(field<HTMLInputElement>(host, 'exec-agent').value).toBe('claude')
    expect(field<HTMLInputElement>(host, 'exec-model').value).toBe('sonnet')
    expect(field<HTMLInputElement>(host, 'exec-path').value).toBe('/work/project-a')
    expect(field<HTMLTextAreaElement>(host, 'exec-allowed').value).toBe('ou_alice')
    expect(
      host.querySelector('.bot-exec-form .exec-conversation')!.getAttribute('aria-checked'),
    ).toBe('true')
  })

  it('保存整体替换五字段，并按响应规范化回显 + 显示已保存', async () => {
    const host = await mount([bot()])
    await openForm(host)

    setValue(field(host, 'exec-agent'), 'codex')
    setValue(field(host, 'exec-model'), '  ')
    setValue(field(host, 'exec-path'), '/work/project-b')
    setValue(field(host, 'exec-allowed'), 'ou_bob\nou_alice, ou_bob')
    host.querySelector<HTMLButtonElement>('.bot-exec-form .exec-conversation')!.click()
    await nextTick()

    vi.mocked(updateBot).mockResolvedValue(
      bot({
        exec_config: exec({
          agent: 'codex',
          model: '',
          project_path: '/work/project-b',
          conversation_enabled: false,
          allowed_users: ['ou_bob', 'ou_alice'],
        }),
      }),
    )

    buttonByText(host, '保存').click()
    await flush()

    expect(updateBot).toHaveBeenCalledTimes(1)
    const [id, patch] = vi.mocked(updateBot).mock.calls[0]
    expect(id).toBe('bot-1')
    // exec_config 是整体替换：六键必须一起发，漏一个等于把那项清空。
    expect(Object.keys(patch.execConfig!).sort()).toEqual([
      'agent',
      'allowed_users',
      'conversation_enabled',
      'model',
      'project_path',
      'sandbox',
    ])
    expect(patch.execConfig).toEqual({
      agent: 'codex',
      model: '',
      project_path: '/work/project-b',
      conversation_enabled: false,
      allowed_users: ['ou_bob', 'ou_alice'],
      sandbox: false,
    })

    // 回显以服务端返回为准（去重、去空白都在服务端再做一遍）
    expect(field<HTMLInputElement>(host, 'exec-agent').value).toBe('codex')
    expect(field<HTMLInputElement>(host, 'exec-path').value).toBe('/work/project-b')
    expect(field<HTMLTextAreaElement>(host, 'exec-allowed').value).toBe('ou_bob\nou_alice')
    const saved = host.querySelector<HTMLElement>('[data-testid="bot-exec-saved"]')
    expect(saved).not.toBeNull()
    expect(saved!.textContent).toContain('已保存')
  })

  it('服务端拒绝（400）时把错误显示在表单里，且不显示已保存、草稿不丢', async () => {
    const host = await mount([bot()])
    await openForm(host)

    setValue(field(host, 'exec-path'), '/nope/missing')
    vi.mocked(updateBot).mockRejectedValue(
      new Error('exec_config.project_path 不存在或不可访问：stat /nope/missing'),
    )

    buttonByText(host, '保存').click()
    await flush()

    expect(host.textContent).toContain('exec_config.project_path 不存在或不可访问')
    expect(host.querySelector('[data-testid="bot-exec-saved"]')).toBeNull()
    expect(field<HTMLInputElement>(host, 'exec-path').value).toBe('/nope/missing')
  })

  it('表单里没有 AppSecret 输入项，保存请求也不带 app_secret', async () => {
    const host = await mount([bot()])
    const form = await openForm(host)

    expect(form.querySelector('input[type="password"]')).toBeNull()
    for (const el of form.querySelectorAll('input, textarea')) {
      const ident = `${el.getAttribute('name') ?? ''} ${el.id} ${el.getAttribute('autocomplete') ?? ''}`
      expect(ident.toLowerCase()).not.toContain('secret')
    }

    vi.mocked(updateBot).mockResolvedValue(bot())
    buttonByText(host, '保存').click()
    await flush()
    expect(JSON.stringify(vi.mocked(updateBot).mock.calls[0][1])).not.toContain('app_secret')
  })

  it('允许名单与路径清空后可保存（留空＝未配置，不是必填）', async () => {
    const host = await mount([bot()])
    await openForm(host)

    setValue(field(host, 'exec-path'), '')
    setValue(field(host, 'exec-allowed'), ' \n ')
    vi.mocked(updateBot).mockResolvedValue(
      bot({ exec_config: exec({ project_path: '', allowed_users: [] }) }),
    )

    buttonByText(host, '保存').click()
    await flush()

    expect(vi.mocked(updateBot).mock.calls[0][1].execConfig).toMatchObject({
      project_path: '',
      allowed_users: [],
    })
    expect(host.querySelector('[data-testid="bot-exec-saved"]')).not.toBeNull()
  })
})
