/**
 * 把文本写进系统剪贴板。
 *
 * 优先 Clipboard API；失败时退到隐藏 textarea + execCommand（旧环境 / 非安全上下文）。
 * 调用方只关心成败，不关心走哪条路。
 */
export async function copyText(value: string): Promise<boolean> {
  if (!value) return false
  try {
    await navigator.clipboard.writeText(value)
    return true
  } catch {
    const ta = document.createElement('textarea')
    ta.value = value
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try {
      ok = document.execCommand('copy')
    } catch {
      ok = false
    }
    ta.remove()
    return ok
  }
}
