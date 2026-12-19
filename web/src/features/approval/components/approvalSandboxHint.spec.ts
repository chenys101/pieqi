// 审批卡：沙箱边界提示只在沙箱任务出现；L3 二次确认交互保持原状。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ApprovalCard from './ApprovalCard.vue'
import type { ApprovalRequest } from '@/types/approval'
import type { Task } from '@/types/task'

const byId = vi.fn<(id: string) => Task | undefined>()
vi.mock('@/stores/task', () => ({ useTaskStore: () => ({ byId }) }))
vi.mock('@/stores/approval', () => ({
  useApprovalStore: () => ({ approve: vi.fn(), approveTurn: vi.fn(), approveSession: vi.fn(), deny: vi.fn() }),
}))
vi.mock('@/stores/notification', () => ({ useNotificationStore: () => ({ error: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/features/feedback', () => ({ ApprovalDiffCard: { render: () => null } }))

function task(sandboxMode?: string): Task {
  return {
    id: 'task-1',
    title: 't',
    prompt: 'p',
    project: 'pieqi',
    projectPath: '/p',
    status: 'waiting_input',
    agent: 'claude',
    model: '',
    mode: '',
    modes: [],
    sessionId: 's',
    sandboxMode,
    createdAt: '',
    updatedAt: '',
    interventions: [],
  }
}

const approval: ApprovalRequest = {
  id: 'req-1',
  taskId: 'task-1',
  kind: 'approval',
  tool: 'Bash',
  risk: 'L3',
  summary: 'rm -rf build/release/*',
  options: ['approve', 'deny'],
  createdAt: '2026-11-04T00:00:00Z',
}

let app: ReturnType<typeof createApp> | null = null
let host: HTMLElement | null = null
function mount() {
  setActivePinia(createPinia())
  host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(ApprovalCard, { approval }) })
  app.use(createPinia())
  app.mount(host)
  return host
}
afterEach(() => {
  app?.unmount()
  host?.remove()
  app = null
  host = null
  byId.mockReset()
})

describe('审批卡沙箱边界提示', () => {
  it('沙箱任务显示一行边界提示，文案与协议一致', () => {
    byId.mockReturnValue(task('sandbox'))
    const el = mount()
    const hint = el.querySelector('[data-testid="approval-sandbox-hint"]')!
    expect(hint.textContent).toBe(
      '审批授权不突破沙箱边界：写入仅限任务工作区；.git 关键文件与敏感路径保持只读。',
    )
  })

  it('非沙箱 / 旧任务缺省不显示提示；L3 二次确认仍生效', async () => {
    byId.mockReturnValue(task('off'))
    const el = mount()
    expect(el.querySelector('[data-testid="approval-sandbox-hint"]')).toBeNull()
    el.querySelector<HTMLButtonElement>('[data-testid="approval-approve"]')!.click()
    await Promise.resolve()
    expect(el.querySelector('[data-testid="approval-l3-confirm"]')).not.toBeNull()
  })
})
