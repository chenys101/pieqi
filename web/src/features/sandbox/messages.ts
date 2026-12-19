// 沙箱错误码表与失败文案（单一来源，禁止散落在组件里）。
//
// 码以 error 文本里的 `[sandbox_xxx]` 为准（后端 SandboxWiringError.Error() /
// LayoutError.Error() / SandboxMixedModeError.Error() 都把码放在方括号里）；
// `failure_class` 沿用后端字段，不新增别名。后端不存在 sandbox_attempt_retired，码表刻意不含。
import { isSandboxMode, type Task } from '@/types/task'

export interface SandboxMessage {
  /** 一句话标题 */
  title: string
  /** 中文原因（不含路径；原始 error 由组件折叠展示并脱敏） */
  reason: string
  /** 用户下一步能做什么 */
  next: string
}

const TASK_ID = /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/

/** 审批条/卡共用的沙箱边界提示（文案只在此处定义一次）。 */
export const APPROVAL_SANDBOX_HINT =
  '审批授权不突破沙箱边界：写入仅限任务工作区；.git 关键文件与敏感路径保持只读。'

const CODES: Record<string, SandboxMessage> = {
  sandbox_worktree_required: {
    title: '需要独立 worktree',
    reason: '该任务必须在独立 worktree 中运行，就地执行被拒绝。',
    next: '请新建任务并选择「独立 worktree」。',
  },
  sandbox_repo_session_busy: {
    title: '仓库会话被占用',
    reason: '同一仓库已有活跃沙箱会话，写入被拒绝（未降级执行）。',
    next: '请查看占用任务，待其结束后再重试。',
  },
  sandbox_mixed_mode_conflict: {
    title: '沙箱模式冲突',
    reason: '同一仓库已有活跃任务使用了不同沙箱模式，本次执行被拒绝（未降级执行）。',
    next: '请查看冲突任务，待其进入终态后再重试。',
  },
  sandbox_doctor_unhealthy: {
    title: '沙箱环境不健康',
    reason: '沙箱启动前检查未通过，任务未执行。',
    next: '请联系管理员检查沙箱环境。',
  },
  sandbox_attempt_activate_failed: {
    title: 'Attempt 激活失败',
    reason: '新的 Attempt 未能激活，任务未执行。',
    next: '请新建 Attempt 重试。',
  },
  sandbox_transport_unavailable: {
    title: '当前 Agent 传输不支持沙箱',
    reason: '传输通道无法承载沙箱执行，任务未执行。',
    next: '请更换 Agent 或调整传输配置。',
  },
  sandbox_unsupported_transport: {
    title: '当前 Agent 传输不支持沙箱',
    reason: '传输通道无法承载沙箱执行，任务未执行。',
    next: '请更换 Agent 或调整传输配置。',
  },
  sandbox_provider_unavailable: {
    title: '沙箱服务不可用',
    reason: '沙箱文件系统服务不可用，任务未执行。',
    next: '请联系管理员。',
  },
  sandbox_repo_session_active: {
    title: '仓库会话仍活跃',
    reason: '仓库上仍有活跃会话，主机侧写入被拒绝。',
    next: '请等待会话结束后重试。',
  },
  sandbox_repo_session_canceled: {
    title: '仓库会话等待已取消',
    reason: '等待同一仓库会话时被打断，任务未执行。',
    next: '请新建 Attempt 重试。',
  },
  sandbox_repo_session_timeout: {
    title: '仓库会话等待超时',
    reason: '等待同一仓库会话超过时限，任务未执行。',
    next: '请查看占用任务后重试。',
  },
  sandbox_downgrade_confirmation_required: {
    title: '降级需显式确认',
    reason: '关闭沙箱需要显式确认，未确认前不会创建降级 Attempt。',
    next: '请在确认条中显式确认，或保持沙箱重试。',
  },
  sandbox_denied: {
    title: '沙箱拒绝',
    reason: '写入被沙箱边界拒绝，未降级执行。',
    next: '请查看诊断信息或联系管理员。',
  },
  sandbox_init_failed: {
    title: '沙箱初始化失败',
    reason: '沙箱初始化未完成，任务未执行。',
    next: '请新建 Attempt 重试；反复失败请联系管理员。',
  },
}

/** 通用兜底：沙箱码认识类（lease / secret / audit / doctor_* 等）但不在细表内 */
const GENERIC_SANDBOX: SandboxMessage = {
  title: '沙箱执行失败',
  reason: '沙箱执行过程中发生失败，未降级执行。',
  next: '请查看诊断信息或联系管理员。',
}

/** 解析 error 文本里的 `[sandbox_xxx]`；解析不到返回 undefined。 */
export function parseSandboxCode(error?: string): string | undefined {
  const m = /\[(sandbox_[a-z0-9_]+)\]/i.exec(error || '')
  return m ? m[1] : undefined
}

/** 一律给到可展示的三段文案：未知 sandbox_ 码与解析失败都走兜底。 */
export function sandboxMessage(code?: string): SandboxMessage {
  const c = (code || '').trim().toLowerCase()
  if (CODES[c]) return CODES[c]
  if (c.startsWith('sandbox_')) return { ...GENERIC_SANDBOX, reason: `${GENERIC_SANDBOX.reason} 错误码：${code}` }
  return {
    title: '沙箱执行失败',
    reason: code ? `错误码：${code}` : '请查看诊断信息或联系管理员。',
    next: '请查看诊断信息或联系管理员。',
  }
}

/** failureClass 决定标题；缺省时退回码表标题（不自行发明失败类别）。 */
export function failureClassTitle(failureClass?: string, code?: string): string {
  if (failureClass === 'sandbox_denied') return '沙箱拒绝（未降级执行）'
  if (failureClass === 'sandbox_init_failed') return '沙箱初始化失败（未执行）'
  return sandboxMessage(code).title
}

/** sandbox_repo_session_busy 的 holder 来自 `... (active task <id>)`；非法 id 不跳转。 */
export function extractHolderTaskId(error?: string): string | undefined {
  const m = /\(active task ([A-Za-z0-9][A-Za-z0-9_.:-]{0,127})\)/.exec(error || '')
  return m && TASK_ID.test(m[1]) ? m[1] : undefined
}

/** sandbox_mixed_mode_conflict 的冲突任务 / 模式 / 状态来自后端 Error() 的固定句式。 */
export function extractConflict(error?: string):
  | { taskId: string; mode: string; status: string }
  | undefined {
  const m = /already has active ([a-z0-9_]+) task ([A-Za-z0-9][A-Za-z0-9_.:-]{0,127}) \(status=([a-z_]+)\)/i.exec(
    error || '',
  )
  if (!m || !TASK_ID.test(m[2])) return undefined
  return { taskId: m[2], mode: m[1], status: m[3] }
}

/** 当前任务是否需要沙箱失败通知：沙箱模式 + failed 终态 + 有失败类别或可解析错误码。 */
export function isSandboxFailureTask(task: Task | undefined): boolean {
  if (!task || task.status !== 'failed' || !isSandboxMode(task.sandboxMode)) return false
  return !!task.failureClass || !!parseSandboxCode(task.error)
}

/** 供徽标/通知共用的码读取口（避免各自重复正则）。 */
export function failureCodeOf(task: Task | undefined): string | undefined {
  return parseSandboxCode(task?.error)
}
