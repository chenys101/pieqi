// 桌面侧栏开合态（AppSidebar 收起/展开）。独立 store，避免和 taskTree 折叠混在一起。
//
// ★ 收起态是**设备级偏好**，存 localStorage（与 useTheme / useContentWidth 同判据）：
// 用户在 PC 上收起侧栏是为了给正文让位，刷新浏览器 / 下次打开还该是收起的。
// 不存后端：换台机器不该把这台电脑的窗口偏好带过去。
// 移动端不渲染 AppSidebar（底栏替代），所以这份偏好天然只作用于桌面档。
import { defineStore } from 'pinia'

const STORAGE_KEY = 'pieqi.sidebar.collapsed'

function readStored(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'true'
  } catch {
    // 隐私模式 / 存储被禁：当作没设过（默认展开）
    return false
  }
}

function persist(collapsed: boolean) {
  try {
    localStorage.setItem(STORAGE_KEY, String(collapsed))
  } catch {
    // 存不下就只在本次会话生效
  }
}

export const useSidebarStore = defineStore('sidebar', {
  state: () => ({
    collapsed: readStored(),
  }),
  actions: {
    collapse() {
      this.collapsed = true
      persist(true)
    },
    expand() {
      this.collapsed = false
      persist(false)
    },
    toggle() {
      this.collapsed = !this.collapsed
      persist(this.collapsed)
    },
  },
})
