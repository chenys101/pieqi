import { describe, expect, it } from 'vitest'
import { redactSandboxError } from './redact'

describe('沙箱错误路径脱敏（四级）', () => {
  it('错误码完整保留', () => {
    expect(redactSandboxError('sandbox wiring failed [sandbox_repo_session_busy]: acquire')).toContain(
      '[sandbox_repo_session_busy]',
    )
  })

  it('工作区相对路径完整保留', () => {
    expect(redactSandboxError('open .git/index.lock failed')).toBe('open .git/index.lock failed')
    expect(redactSandboxError('see web/dist/index.html')).toBe('see web/dist/index.html')
  })

  it('用户目录绝对路径 → 项目工作区/相对路径（评审示例）', () => {
    expect(
      redactSandboxError('cannot lock D:\\Users\\Alice\\workspace\\project\\.git\\index.lock'),
    ).toBe('cannot lock 项目工作区/.git/index.lock')
  })

  it('用户家目录（无 workspace 段）也去掉盘符与用户名', () => {
    expect(redactSandboxError('read C:/Users/bob/notes/secret.txt failed')).toBe(
      'read 项目工作区/notes/secret.txt failed',
    )
  })

  it('内部系统路径默认隐藏，未识别绝对路径保守隐藏', () => {
    expect(redactSandboxError('open C:\\Windows\\System32\\config\\SAM failed')).toBe(
      'open <内部路径已隐藏> failed',
    )
    expect(redactSandboxError('read /etc/shadow failed')).toBe('read <内部路径已隐藏> failed')
    expect(redactSandboxError('mount /srv/unknown-store failed')).toBe('mount <路径已脱敏> failed')
  })

  it('空串不炸；原文里的 URL 与非路径文本不受影响', () => {
    expect(redactSandboxError('')).toBe('')
    expect(redactSandboxError(undefined)).toBe('')
    expect(redactSandboxError('contact https://example.com/help，please')).toBe(
      'contact https://example.com/help，please',
    )
  })
})
