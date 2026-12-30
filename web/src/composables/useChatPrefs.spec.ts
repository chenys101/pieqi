import { beforeEach, describe, expect, it } from 'vitest'
import { CHAT_PREF_KEYS, reloadChatPrefs, setShowAllTurns, setShowThinking, useChatPrefs } from './useChatPrefs'

// Node 26 + vitest/jsdom 下 Node 的实验性 localStorage 会遮蔽 jsdom 的实现；按
// useContentWidth.spec.ts 同口径装一个内存版，让"持久化"判据可测。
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
  return storage
}

describe('useChatPrefs', () => {
  beforeEach(() => {
    installMemoryStorage()
    localStorage.clear()
    reloadChatPrefs()
  })

  it('默认开（未写入 localStorage 时两个开关都为 true）', () => {
    const { showThinking, showAllTurns } = useChatPrefs()
    expect(showThinking.value).toBe(true)
    expect(showAllTurns.value).toBe(true)
  })

  it('显式关闭后写入 localStorage，重新加载仍为关', () => {
    setShowThinking(false)
    setShowAllTurns(false)
    expect(localStorage.getItem(CHAT_PREF_KEYS.showThinking)).toBe('false')
    expect(localStorage.getItem(CHAT_PREF_KEYS.showAllTurns)).toBe('false')
    reloadChatPrefs()
    const { showThinking, showAllTurns } = useChatPrefs()
    expect(showThinking.value).toBe(false)
    expect(showAllTurns.value).toBe(false)
  })
})
