import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import AppSidebar from './AppSidebar.vue'
import { useRequirementStore } from '@/stores/requirement'
import type { Requirement } from '@/types/requirement'

vi.mock('@/composables/useWebSocket', () => ({
  useWebSocket: () => ({ connection: { value: 'connected' } }),
}))

function req(id: string, projectPath: string): Requirement {
  return { id, title: id, project_path: projectPath } as Requirement
}

async function mountAt(path: string): Promise<{ host: HTMLElement; router: Router }> {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/dashboard', component: { template: '<div/>' } },
      { path: '/tasks', component: { template: '<div/>' } },
      { path: '/tasks/new', component: { template: '<div/>' } },
      { path: '/settings', component: { template: '<div/>' } },
      { path: '/requirements', component: { template: '<div/>' } },
      { path: '/requirements/new', component: { template: '<div/>' } },
      { path: '/requirements/:id', component: { template: '<div/>' } },
      { path: '/sessions/:id', component: { template: '<div/>' } },
    ],
  })
  await router.push(path)
  await router.isReady()

  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({ render: () => h(AppSidebar) })
  app.use(pinia)
  app.use(router)
  app.mount(host)
  await nextTick()
  return { host, router }
}

afterEach(() => {
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

describe('侧栏「新建需求」的项目上下文', () => {
  it('需求详情页：带上当前需求的项目路径', async () => {
    const { host, router } = await mountAt('/requirements/r-1')
    useRequirementStore().current = req('r-1', 'D:\code\go\pieqi')
    await nextTick()

    ;(host.querySelector('[data-testid="sidebar-new-requirement"]') as HTMLButtonElement).click()
    await nextTick()
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(router.currentRoute.value.path).toBe('/requirements/new')
    expect(router.currentRoute.value.query.project).toBe('D:\code\go\pieqi')
  })

  it('store 里还是上一条需求时不误带旧项目（按路由 id 核对）', async () => {
    const { host, router } = await mountAt('/requirements/r-2')
    useRequirementStore().current = req('r-1', 'D:\code\go\pieqi')
    await nextTick()

    ;(host.querySelector('[data-testid="sidebar-new-requirement"]') as HTMLButtonElement).click()
    await nextTick()
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(router.currentRoute.value.path).toBe('/requirements/new')
    expect(router.currentRoute.value.query.project).toBeUndefined()
  })

  it('需求列表页（无当前需求）：不带项目', async () => {
    const { host, router } = await mountAt('/requirements')
    useRequirementStore().current = req('r-1', 'D:\code\go\pieqi')
    await nextTick()

    ;(host.querySelector('[data-testid="sidebar-new-requirement"]') as HTMLButtonElement).click()
    await nextTick()

    expect(router.currentRoute.value.query.project).toBeUndefined()
  })
})
