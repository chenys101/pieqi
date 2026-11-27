// autopilot 的**界面层**类型（不是数据模型 —— 那是 vm.ts）。
// 放在独立文件是因为 `<script setup>` 里不能 export 类型。

export interface ApOption {
  key: string
  label: string
  /** 一句话代价。没有代价的选项说明它不是真分叉 */
  why?: string
  /** agent 的倾向：只是标签，不是预选 */
  recommended?: boolean
  /** 虚线框：「都可以 / 我说一下」这类兜底 */
  ghost?: boolean
  disabled?: boolean
}

/** 右侧「本章产物」的一条 */
export interface ApArtifactItem {
  name: string
  meta: string
  /**起草中 / 已冻结 / 未生成 —— 未生成用虚线框 */
  state: 'draft' | 'frozen' | 'next'
  /** 点开看文档（有则渲染成链接） */
  open?: () => void
  openLabel?: string
}

/** 待答区/PromptInput 上方的 chips：当前上下文能说的三句话 */
export interface ApChip {
  label: string
  /** 点了之后塞进输入框的内容；空 = 只做提示不填 */
  fill?: string
}

/** 会话里的一条系统事件（一行灰字） */
export interface ApSystemEvent {
  text: string
  /** 可选的入口文案 */
  action?: string
  onAction?: () => void
}
