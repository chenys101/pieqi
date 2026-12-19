import { beforeEach, describe, expect, it, vi } from 'vitest'
import { computed } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { Task } from '@/types/task'

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  createNextAttempt: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({ push: mocks.push, replace: vi.fn(), back: vi.fn() }),
}))

vi.mock('@/composables/useSession', async () => {
  const { ref } = await import('vue')
  const task = ref(null)
  return {
    __task: task,
    useSession: () => ({
      task,
      canCancel: ref(false),
      canSendPrompt: ref(false),
      submitPrompt: vi.fn(),
      cancel: vi.fn(),
      approve: vi.fn(),
      approveTurn: vi.fn(),
      approveSession: vi.fn(),
      deny: vi.fn(),
      consumeForceScroll: ref(false),
    }),
  }
})

vi.mock('@/stores/session', () => ({
  useSessionStore: () => ({
    eventsKnown: () => true,
    syncFromTask: vi.fn(),
  }),
}))

vi.mock('@/stores/agent', () => ({
  useAgentStore: () => ({
    loadModels: vi.fn(),
    modelsOf: () => [],
    modelsLoading: {},
    modelsLoaded: {},
    byId: () => undefined,
  }),
}))

vi.mock('@/stores/feedbackPanel', () => ({
  useFeedbackPanelStore: () => ({
    activeTurnTaskId: '',
    expand: vi.fn(),
    focusTurn: vi.fn(),
    clearActiveTurn: vi.fn(),
  }),
}))

vi.mock('@/stores/artifacts', () => ({
  useArtifactsStore: () => ({ viewing: null, closeViewer: vi.fn() }),
}))

vi.mock('@/stores/notification', () => ({
  useNotificationStore: () => ({ success: mocks.success, error: mocks.error }),
}))

vi.mock('@/composables/useResponsive', () => ({
  useResponsive: () => ({ isMobile: { value: false }, isWide: { value: false } }),
}))

vi.mock('@/composables/useWebSocket', () => ({
  onRealtimeResync: () => () => {},
}))

vi.mock('@/services/api/client', () => ({
  adaptTask: (dto: unknown) => dto,
  ApiError: class extends Error {},
}))

vi.mock('@/services/api/tasks', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/services/api/tasks')>()),
  getTaskCapabilities: vi.fn().mockResolvedValue({ imagePrompt: false }),
  getTaskDto: vi.fn(),
  setTaskModel: vi.fn(),
  setTaskMode: vi.fn(),
  createNextAttempt: mocks.createNextAttempt,
}))

import { useSessionPage } from './useSessionPage'
import { useTaskStore } from '@/stores/task'
import { __task } from '@/composables/useSession'

function failedSandboxTask(): Task {
  return {
    id: 't1',
    title: 'sandbox task',
    prompt: 'x',
    project: 'p',
    projectPath: 'G:/ws/p',
    status: 'failed',
    agent: 'claude',
    model: '',
    mode: '',
    modes: [],
    sessionId: 't1',
    sandboxMode: 'sandbox',
    createdAt: '2026-01-01T00:00:00Z',
    updatedAt: '2026-01-01T00:00:00Z',
    interventions: [],
  }
}

describe('M4-3：沙箱降级确认 UI 流程', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    setActivePinia(createPinia())
  })

  it('仅打开确认条不发请求；确认后才带 confirm_sandbox_downgrade 创建 off Attempt+1', async () => {
    const task = failedSandboxTask()
    ;(__task as unknown as { value: Task | null }).value = task
    useTaskStore().upsertTask(task)
    const page = useSessionPage(computed(() => 't1'))

    expect(page.canDowngradeRetry.value).toBe(true)
    page.askDowngrade()
    expect(page.downgradeConfirming.value).toBe(true)
    // 未确认：不发任何创建 Attempt 请求。
    expect(mocks.createNextAttempt).not.toHaveBeenCalled()

    mocks.createNextAttempt.mockResolvedValueOnce({
      task: { ...task, id: 't2', status: 'planned', sandboxMode: 'off', attempt: 2 },
      taskId: 't2',
      logicalTaskId: 't1',
      attempt: 2,
      previousTaskId: 't1',
      idempotent: false,
    })
    await page.doDowngrade()
    expect(mocks.createNextAttempt).toHaveBeenCalledWith('t1', {
      start: true,
      sandboxMode: 'off',
      confirmSandboxDowngrade: true,
    })
    expect(page.downgradeConfirming.value).toBe(false)
    expect(mocks.success).toHaveBeenCalled()
    expect(mocks.push).toHaveBeenCalledWith('/sessions/t2')
  })

  it('非沙箱 failed 任务不提供降级入口', () => {
    const task = { ...failedSandboxTask(), sandboxMode: 'off' }
    ;(__task as unknown as { value: Task | null }).value = task
    useTaskStore().upsertTask(task)
    const page = useSessionPage(computed(() => 't1'))
    expect(page.canDowngradeRetry.value).toBe(false)
    page.askDowngrade()
    expect(page.downgradeConfirming.value).toBe(false)
  })
})
