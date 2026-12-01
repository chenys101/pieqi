import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useSidebarStore } from './sidebar'

const KEY = 'pieqi.sidebar.collapsed'

/**
 * 本环境（Node 26 + vitest/jsdom）下 `localStorage` 被 Node 实验性全局遮蔽，
 * 与 useContentWidth.spec.ts 同因。装内存版让"持久化"可测；另外单列一条
 * 存储完全不可用（隐私模式）的用例，那条才是生产里真正的降级路径。
 */
function installMemoryStorage() {
  const map = new Map<string, string>()
  const storage = {
    getItem: (k: string) => (map.has(k) ? map.get(k)! : null),
    setItem: (k: string, v: string) => void map.set(k, String(v)),
    removeItem: (k: string) => void map.delete(k),
    clear: () => void map.clear(),
    key: (i: number) => [...map.keys()][i] ?? null,
    get length() {
      return map.size
    },
  }
  Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true, writable: true })
}

beforeEach(() => {
  installMemoryStorage()
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('桌面侧栏收起态 · 持久化', () => {
  it('没存过时默认展开', () => {
    expect(useSidebarStore().collapsed).toBe(false)
  })

  it('收起 / 展开 / 切换都写回 localStorage', () => {
    const s = useSidebarStore()
    s.collapse()
    expect(localStorage.getItem(KEY)).toBe('true')
    s.expand()
    expect(localStorage.getItem(KEY)).toBe('false')
    s.toggle()
    expect(s.collapsed).toBe(true)
    expect(localStorage.getItem(KEY)).toBe('true')
  })

  it('新 store 实例（模拟刷新浏览器）恢复上次的值', () => {
    useSidebarStore().collapse()
    setActivePinia(createPinia())
    expect(useSidebarStore().collapsed).toBe(true)
    useSidebarStore().expand()
    setActivePinia(createPinia())
    expect(useSidebarStore().collapsed).toBe(false)
  })

  it('脏数据当作没设过', () => {
    localStorage.setItem(KEY, 'yes')
    setActivePinia(createPinia())
    expect(useSidebarStore().collapsed).toBe(false)
  })

  it('存储完全不可用时静默降级，不炸也不影响本次会话', () => {
    Object.defineProperty(globalThis, 'localStorage', {
      value: {
        getItem: () => { throw new Error('denied') },
        setItem: () => { throw new Error('denied') },
      },
      configurable: true,
      writable: true,
    })
    setActivePinia(createPinia())
    const s = useSidebarStore()
    expect(s.collapsed).toBe(false)
    expect(() => { s.collapse(); s.expand(); s.toggle() }).not.toThrow()
    expect(s.collapsed).toBe(true)
  })
})
