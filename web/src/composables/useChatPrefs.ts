// 对话偏好（员工 P1-D / AC-28.1 / T-D6）：
// 「显示思考」「显示全部轮次」两个开关，默认开；只影响渲染，不影响落库。
//
// 与 useReduceMotion 同构：module-level 单例 + localStorage，Promise 不存服务端。
// 默认值是「开」——只有显式存了 'false' 才关；读不到 localStorage 时也按开处理。

import { ref } from 'vue'

export const CHAT_PREF_KEYS = {
  showThinking: 'pieqi.chat.show-thinking',
  showAllTurns: 'pieqi.chat.show-all-turns',
} as const

function readBool(key: string, fallback: boolean): boolean {
  try {
    const raw = localStorage.getItem(key)
    if (raw === 'true') return true
    if (raw === 'false') return false
  } catch {
    // 存储被禁：按默认值
  }
  return fallback
}

function writeBool(key: string, value: boolean): void {
  try {
    localStorage.setItem(key, String(value))
  } catch {
    // 存不下时只在本会话生效
  }
}

const showThinking = ref(readBool(CHAT_PREF_KEYS.showThinking, true))
const showAllTurns = ref(readBool(CHAT_PREF_KEYS.showAllTurns, true))

export function setShowThinking(next: boolean): void {
  showThinking.value = next
  writeBool(CHAT_PREF_KEYS.showThinking, next)
}

export function setShowAllTurns(next: boolean): void {
  showAllTurns.value = next
  writeBool(CHAT_PREF_KEYS.showAllTurns, next)
}

/** 测试用：按当前 localStorage 重新初始化（默认值仍为 true）。 */
export function reloadChatPrefs(): void {
  showThinking.value = readBool(CHAT_PREF_KEYS.showThinking, true)
  showAllTurns.value = readBool(CHAT_PREF_KEYS.showAllTurns, true)
}

export function useChatPrefs() {
  return {
    showThinking,
    showAllTurns,
    setShowThinking,
    setShowAllTurns,
  }
}
