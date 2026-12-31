// Settings API：全局偏好（跨任务 / 跨项目 / 跨 agent）。
//
// ① 审批自动放行：L0 / L1 按档可配；整档 L2/L3 不可配。
//    L2 仅两处窄口：trusted_recipes（shell 命令或 MCP 工具名枚举）与
//    auto_approve_local_execute（回环探活，ADR-0020）。
// ④ 事件保留上限。免打扰同属 ①。

import { request, requestBlob } from './client'

/** agent 运行期选择（设置页勾选 + 排序；顺序 = 选择器展示序） */
export interface AgentSelection {
  /** 启用的业务名；空 = 服务端投影为对接列表全选 */
  enabled: string[]
  spawn_overrides?: Record<string, string[]>
  /** sdk-bridge | print；空 = sdk-bridge */
  claude_transport?: string
}

export interface AppSettings {
  /** L0 只读探测自动放行 */
  auto_approve_l0: boolean
  /** L1 写入自动放行 */
  auto_approve_l1: boolean
  /**
   * 本机回环 HTTP 探活免审（curl/wget → 127.0.0.1/localhost）。
   * 默认关；不是整档 L2。见 ADR-0020。
   */
  auto_approve_local_execute: boolean
  dnd_enabled: boolean
  /** "HH:MM" */
  dnd_start: string
  /** "HH:MM" */
  dnd_end: string
  /** 事件保留上限；0 = 全部保留 */
  event_retention: number
  /**
   * 跨会话可信配方：shell（如 `go test`、`curl`）或 MCP 工具名
   *（如 `memory_recall`；`mcp__server__tool` 会规范成末段工具名）。
   * 不开放整档 L2；硬边界（删除/push/install）服务端拒绝写入。
   */
  trusted_recipes: string[]
  /**
   * 新建任务的缺省工作目录（绝对路径）。
   *
   * 空串 = 未配置：此时新建任务必须显式选/填一个路径。
   * 出厂缺省是服务端的 `<数据根>/workspace`（main.go 注入），所以它通常不会为空 ——
   * 只有用户显式清空过后才是空串。前端**不自己造默认值**：路径必须是服务端上真实
   * 存在的目录，前端猜一个（例如 '~'）只会在提交时换来一句 400。
   */
  default_project_path: string
  /** 新建需求默认流程包 id；空 = 服务端 Registry 默认 */
  default_workflow_id: string
  /**
   * Agent 启停与顺序。由设置页勾选管理，不要手改 settings.json。
   * GET 时空 enabled 已投影为全选。
   */
  agents: AgentSelection
  /**
   * 沙箱真机 e2e 的钉版 headless shell 目录（绝对路径）。
   * 空 = 未配置：沙箱 e2e 通道停用（宿主通道不受影响）。
   * 二进制按仓库钉版 SHA-256 校验；宿主侧 build/provision-e2e-browser.ps1 -Dest 预装。
   */
  e2e_browser_path: string
  /**
   * 服务端全局沙箱默认值（config.yaml `sandbox.enabled`，只读）。
   * 新建任务未触碰沙箱开关时后端按此值决定；前端用它初始化开关显示，
   * 避免"界面显示关、实际按开跑"；提交时未触碰仍不带 sandbox_enabled。
   */
  sandbox_enabled_default: boolean
}

export async function getSettings(): Promise<AppSettings> {
  return request<AppSettings>('/settings', { quiet401: true })
}

/** 补丁语义：只传要改的字段（服务端同样按"未传 = 不改"处理） */
export async function patchSettings(patch: Partial<AppSettings>): Promise<AppSettings> {
  return request<AppSettings>('/settings', { method: 'PATCH', body: patch })
}

/** 沙箱 e2e 钉版浏览器状态（存在性 + 钉版哈希；只读，211MB 哈希约 1s，按需拉取）。 */
export interface E2EBrowserStatus {
  configured: boolean
  path: string
  exe_path: string
  exists: boolean
  hash_ok: boolean
  expected_sha256: string
  actual_sha256?: string
  version: string
  revision: string
  error?: string
}

export async function getE2EBrowserStatus(): Promise<E2EBrowserStatus> {
  return request<E2EBrowserStatus>('/e2e-browser/status', { quiet401: true })
}

/**
 * 导出诊断日志（最近 7 天，zip）。
 *
 * 走 Blob 而不是 `<a href>`：导出接口要带鉴权头，而浏览器原生下载
 * 不会携带它 —— 直接用链接只会拿到 401 却看起来像"下载成功"。
 * 返回实际文件名（由服务端 Content-Disposition 给出）。
 */
export async function downloadDiagnostics(): Promise<string> {
  const { blob, filename } = await requestBlob('/diagnostics/export')
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
  return filename
}
