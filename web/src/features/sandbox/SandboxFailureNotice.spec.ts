import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h } from 'vue'
import SandboxFailureNotice from './SandboxFailureNotice.vue'
import type { Task } from '@/types/task'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))

function baseTask(over: Partial<Task> = {}): Task {
  return {
    id: 't-1',
    title: '沙箱失败任务',
    prompt: 'p',
    project: 'pieqi',
    projectPath: 'D:/code/go/pieqi',
    status: 'failed',
    agent: 'claude',
    model: '',
    mode: '',
    modes: [],
    sessionId: 's',
    sandboxMode: 'sandbox',
    createdAt: '',
    updatedAt: '',
    interventions: [],
    ...over,
  }
}

let app: ReturnType<typeof createApp> | null = null
let host: HTMLElement | null = null
function mount(task: Task) {
  host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(SandboxFailureNotice, { task }) })
  app.mount(host)
  return host
}
afterEach(() => {
  app?.unmount()
  host?.remove()
  host = null
  app = null
  push.mockClear()
})

describe('SandboxFailureNotice', () => {
  it('failure_class 决定标题；显示中文原因 / 错误码 / 脱敏后的原始 error', () => {
    const el = mount(
      baseTask({
        failureClass: 'sandbox_denied',
        error:
          'sandbox wiring failed [sandbox_repo_session_busy]: cannot lock D:\\Users\\Alice\\workspace\\project\\.git\\index.lock (active task e2e-holder-1)',
      }),
    )
    expect(el.querySelector('[data-testid="sandbox-failure-title"]')!.textContent).toContain(
      '沙箱拒绝（未降级执行）',
    )
    expect(el.querySelector('[data-testid="sandbox-failure-code"]')!.textContent).toContain(
      'sandbox_repo_session_busy',
    )
    expect(el.textContent).toContain('仓库会话被占用')
    const raw = el.querySelector('[data-testid="sandbox-failure-raw"]')!.textContent!
    expect(raw).toContain('项目工作区/.git/index.lock')
    expect(raw).not.toContain('D:')
  })

  it('sandbox_init_failed 标题不同，且使用警示（warning）语义', () => {
    const el = mount(
      baseTask({ failureClass: 'sandbox_init_failed', error: '[sandbox_doctor_unhealthy] doctor failed' }),
    )
    expect(el.querySelector('[data-testid="sandbox-failure-title"]')!.textContent).toContain(
      '沙箱初始化失败（未执行）',
    )
    expect(el.querySelector('[data-testid="sandbox-failure-notice"]')!.className).toContain('border-warning')
  })

  it('holder / 冲突任务只做合法站内跳转，非法 id 不动', () => {
    const busy = mount(baseTask({ error: '[sandbox_repo_session_busy] (active task e2e-holder-1)' }))
    busy.querySelector<HTMLButtonElement>('[data-testid="sandbox-failure-holder"]')!.click()
    expect(push).toHaveBeenCalledWith('/tasks/e2e-holder-1')

    push.mockClear()
    const evil = mount(baseTask({ error: '[sandbox_repo_session_busy] (active task javascript:alert(1))' }))
    expect(evil.querySelector('[data-testid="sandbox-failure-holder"]')).toBeNull()

    push.mockClear()
    const conflict = mount(
      baseTask({
        error:
          'sandbox mixed mode conflict [sandbox_mixed_mode_conflict]: repo D:/repo already has active sandbox task e2e-conflict-1 (status=running)',
      }),
    )
    conflict.querySelector<HTMLButtonElement>('[data-testid="sandbox-failure-conflict"]')!.click()
    expect(push).toHaveBeenCalledWith('/tasks/e2e-conflict-1')
  })

  it('只提供新建 Attempt 重试；没有关闭沙箱重试入口', () => {
    const el = mount(baseTask({ failureClass: 'sandbox_denied', error: '[sandbox_denied] no write' }))
    expect(el.querySelector('[data-testid="sandbox-failure-retry"]')!.textContent).toContain('新建 Attempt 重试')
    expect(el.textContent).not.toContain('关闭沙箱重试')
    expect(el.textContent).not.toContain('无沙箱重试')
  })
})
