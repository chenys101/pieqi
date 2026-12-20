// 沙箱错误文本的路径脱敏（四级口径，前端唯一实现）：
//   ① 错误码 `[sandbox_xxx]`：完整保留（不是路径，不能动）；
//   ② 工作区相对路径（`.git/index.lock`、`web/dist/x.js`）：完整保留；
//   ③ 用户目录绝对路径（`D:\Users\Alice\workspace\project\.git\index.lock`）：
//      → `项目工作区/.git/index.lock`（工作区内部部分保留，用户身份与盘符去掉）；
//   ④ 内部系统路径（`C:\Windows\...` / `/etc/...` 等）：默认隐藏。
//
// 未识别的绝对路径保守处理为 `<路径已脱敏>`：宁可少显示，也不把盘符/内部路径漏出去。
// 后端 RedactAuditString 只处理 token/URL，不做 Windows 路径脱敏，所以这一层必须在前端做。
//
// 实现先统一把反斜杠换成正斜杠（String.fromCharCode(92)，避免源码里的转义歧义），
// 之后所有路径判据只处理 `/` 一种分隔符。

/** 内部系统路径（归一化后判断）：整段隐藏，不保留尾部。 */
const INTERNAL_ROOT = /^(?:[a-z]:)?\/(?:windows|program files(?: \(x86\))?|programdata|system32|etc|usr|var|opt|sys|private|proc|dev)(?:\/|$)/i

/** 用户目录下的工程目录：workspace / projects / repos / code 之后第一段视为项目名。 */
const WORKSPACE_TAIL = /\/(?:workspace|workspaces|projects|repos?|code)\/[^/]+\/(.+)$/i

/** 用户家目录（归一化后）：保留用户名之后的相对部分。 */
const USER_TAIL = /(?:^|\/)(?:users|home)\/[^/]+\/(.+)$/i

/**
 * 绝对路径 token：Windows 盘符（Program Files 允许空格）与 POSIX 路径前缀。
 * 只匹配已知前缀，避免把 `https://example.com` 当成绝对路径脱敏掉。
 */
const ABSOLUTE_PATH =
  /(?<![A-Za-z0-9])(?:[A-Za-z]:\/Program Files(?: \(x86\))?\/[^\n\r"'|<>，。；;、]+|[A-Za-z]:\/[^\s"'<>|，。；;、]+|\/(?:Users|home|workspace|workspaces|projects|repos|srv|mnt|media|tmp|data|etc|usr|var|opt|sys|private|proc|dev)\/[^\s"'<>|，。；;、]+)/gi

function redactOne(raw: string): string {
  if (INTERNAL_ROOT.test(raw)) return '<内部路径已隐藏>'

  const ws = WORKSPACE_TAIL.exec(raw)
  if (ws && ws[1]) return `项目工作区/${ws[1]}`

  const user = USER_TAIL.exec(raw)
  if (user && user[1]) return `项目工作区/${user[1]}`

  return '<路径已脱敏>'
}

/** 对整段 error 文本脱敏；空串原样返回，相对路径与错误码不受影响。 */
export function redactSandboxError(text?: string): string {
  if (!text) return ''
  const normalized = text.split(String.fromCharCode(92)).join('/')
  return normalized.replace(ABSOLUTE_PATH, redactOne)
}
