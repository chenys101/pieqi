import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h } from 'vue'
import type { Task } from '@/types/task'

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  createTask: vi.fn(),
  loadModels: vi.fn(),
  loadCatalog: vi.fn(),
  getSettings: vi.fn(),
  error: vi.fn(),
  success: vi.fn(),
}))

vi.mock('vue-router', () => ({ useRouter: () => ({ push: mocks.push }) }))
vi.mock('@/stores/task', () => ({
  useTaskStore: () => ({ recentProjects: [], loaded: true, createTask: mocks.createTask }),
}))
vi.mock('@/stores/session', () => ({ useSessionStore: () => ({ setThinking: vi.fn() }) }))
vi.mock('@/stores/agent', () => ({
  useAgentStore: () => ({
    catalog: [],
    byId: () => undefined,
    modelsOf: () => [],
    modesOf: () => [],
    modelsLoaded: {},
    defaultAgent: 'claude',
    loadModels: mocks.loadModels,
    loadCatalog: mocks.loadCatalog,
  }),
}))
vi.mock('@/stores/notification', () => ({
  useNotificationStore: () => ({ error: mocks.error, success: mocks.success }),
}))
vi.mock('@/services/api/settings', () => ({ getSettings: mocks.getSettings }))

import { useNewTaskForm } from './useNewTaskForm'

const created: Task = {
  id: 't1', title: 't', prompt: 'do it', project: 'p', projectPath: 'G:/ws/p',
  status: 'planned', agent: 'claude', model: '', mode: '', modes: [], sessionId: 't1',
  createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z', interventions: [],
}

// 在真实组件 setup 里调用：composable 内有两个 onMounted，裸调用会刷 Vue 警告。
function mountForm() {
  let form!: ReturnType<typeof useNewTaskForm>
  const Comp = defineComponent({
    setup() {
      form = useNewTaskForm(() => '')
      return () => h('div')
    },
  })
  createApp(Comp).mount(document.createElement('div'))
  return form
}

function readyForm() {
  const form = mountForm()
  form.prompt.value = 'do it'
  form.selectedPath.value = 'G:/ws/p'
  return form
}

describe('useNewTaskForm：运行环境三态提交', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.createTask.mockResolvedValue(created)
    mocks.getSettings.mockResolvedValue({ default_project_path: '' })
  })

  it('默认关且未触碰：opts 两字段都是 undefined；canSubmit 语义不变', async () => {
    const form = readyForm()
    expect(form.canSubmit.value).toBe(true)
    await form.submit()
    expect(mocks.createTask.mock.calls.at(-1)?.[6]).toEqual({ sandboxEnabled: undefined, worktree: undefined })
    expect(form.sandboxTouched.value).toBe(false)
  })

  it('显式开 → sandboxEnabled:true；未选布局不发 worktree', async () => {
    const form = readyForm()
    form.setSandboxOn(true)
    await form.submit()
    expect(mocks.createTask.mock.calls.at(-1)?.[6]).toEqual({ sandboxEnabled: true, worktree: undefined })
  })

  it('选独立 worktree → worktree:true', async () => {
    const form = readyForm()
    form.setSandboxOn(true)
    form.setWorktree('worktree')
    await form.submit()
    expect(mocks.createTask.mock.calls.at(-1)?.[6]).toEqual({ sandboxEnabled: true, worktree: true })
  })

  it('显式关 → sandboxEnabled:false 且关闭沙箱不发 worktree；提交后清空 touched', async () => {
    const form = readyForm()
    form.setSandboxOn(true)
    form.setWorktree('worktree')
    form.setSandboxOn(false)
    await form.submit()
    expect(mocks.createTask.mock.calls.at(-1)?.[6]).toEqual({ sandboxEnabled: false, worktree: undefined })
    expect(form.sandboxTouched.value).toBe(false)
  })

  it('后端默认开沙箱 → 开关按默认显示为开，未触碰仍不提交 sandbox_enabled', async () => {
    mocks.getSettings.mockResolvedValue({
      default_project_path: '',
      sandbox_enabled_default: true,
    })
    const form = readyForm()
    await new Promise((r) => setTimeout(r, 0))
    expect(form.sandboxOn.value).toBe(true)
    expect(form.sandboxTouched.value).toBe(false)
    await form.submit()
    expect(mocks.createTask.mock.calls.at(-1)?.[6]).toEqual({ sandboxEnabled: undefined, worktree: undefined })
  })

  it('后端默认开沙箱时用户显式关 → sandboxEnabled:false 覆盖默认', async () => {
    mocks.getSettings.mockResolvedValue({
      default_project_path: '',
      sandbox_enabled_default: true,
    })
    const form = readyForm()
    await new Promise((r) => setTimeout(r, 0))
    form.setSandboxOn(false)
    await form.submit()
    expect(mocks.createTask.mock.calls.at(-1)?.[6]).toEqual({ sandboxEnabled: false, worktree: undefined })
  })

  it('缺工作目录仍阻止提交（canSubmit / missingWorkdir 不回归）', () => {
    const form = mountForm()
    form.prompt.value = 'do it'
    expect(form.canSubmit.value).toBe(false)
    expect(form.missingWorkdir.value).toBe(true)
  })
})

describe('useNewTaskForm：提交失败', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.getSettings.mockResolvedValue({ default_project_path: '' })
  })

  it('失败时保留提示词并标记未正常提交，可修改后重试', async () => {
    mocks.createTask.mockRejectedValueOnce(new Error('409 conflict: sandbox mixed mode'))
    const form = readyForm()
    await form.submit()
    expect(form.prompt.value).toBe('do it')
    expect(form.submitError.value).toContain('409 conflict')
    expect(mocks.error).toHaveBeenCalled()
    expect(mocks.push).not.toHaveBeenCalled()

    mocks.createTask.mockResolvedValueOnce(created)
    form.prompt.value = 'do it (edited)'
    await form.submit()
    expect(form.prompt.value).toBe('do it (edited)')
    expect(form.submitError.value).toBe('')
    expect(mocks.push).toHaveBeenCalledWith('/sessions/t1')
  })
})
