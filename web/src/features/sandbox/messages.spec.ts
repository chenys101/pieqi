import { describe, expect, it } from 'vitest'
import {
  extractConflict,
  extractHolderTaskId,
  failureClassTitle,
  isSandboxFailureTask,
  parseSandboxCode,
  sandboxMessage,
} from './messages'
import type { Task } from '@/types/task'

describe('沙箱码表', () => {
  it('从 error 文本解析 [sandbox_xxx]，解析不到返回 undefined', () => {
    expect(parseSandboxCode('sandbox wiring failed [sandbox_repo_session_busy]: acquire lock')).toBe(
      'sandbox_repo_session_busy',
    )
    expect(parseSandboxCode('agent 进程退出码 1')).toBeUndefined()
    expect(parseSandboxCode('')).toBeUndefined()
  })

  it('覆盖后端实际存在的码；sandbox_attempt_retired 不在码表', () => {
    expect(sandboxMessage('sandbox_worktree_required').title).toBe('需要独立 worktree')
    expect(sandboxMessage('sandbox_repo_session_busy').title).toBe('仓库会话被占用')
    expect(sandboxMessage('sandbox_mixed_mode_conflict').title).toBe('沙箱模式冲突')
    expect(sandboxMessage('sandbox_doctor_unhealthy').title).toBe('沙箱环境不健康')
    expect(sandboxMessage('sandbox_attempt_activate_failed').title).toBe('Attempt 激活失败')
    expect(sandboxMessage('sandbox_transport_unavailable').title).toBe('当前 Agent 传输不支持沙箱')
    expect(sandboxMessage('sandbox_provider_unavailable').title).toBe('沙箱服务不可用')
    expect(sandboxMessage('sandbox_repo_session_active').title).toBe('仓库会话仍活跃')
    expect(sandboxMessage('sandbox_cleanup_failed').title).toBe('沙箱执行失败')
    expect(sandboxMessage('sandbox_lease_plan_failed').title).toBe('沙箱执行失败')
    expect(sandboxMessage('sandbox_secret_policy_missing').title).toBe('沙箱执行失败')
    expect(sandboxMessage('sandbox_audit_write_failed').title).toBe('沙箱执行失败')
    expect(sandboxMessage('sandbox_attempt_retired').title).toBe('沙箱执行失败')
    expect(sandboxMessage('sandbox_attempt_retired').reason).toContain('错误码：sandbox_attempt_retired')
  })

  it('未知码兜底三段：标题 / 错误码 / 联系管理员', () => {
    const m = sandboxMessage('sandbox_new_thing')
    expect(m.title).toBe('沙箱执行失败')
    expect(m.reason).toContain('错误码：sandbox_new_thing')
    expect(m.next).toBe('请查看诊断信息或联系管理员。')
    const u = sandboxMessage('EIO')
    expect(u.title).toBe('沙箱执行失败')
    expect(u.reason).toBe('错误码：EIO')
    expect(u.next).toBe('请查看诊断信息或联系管理员。')
  })

  it('failureClass 决定标题，缺省退回码表标题', () => {
    expect(failureClassTitle('sandbox_denied')).toBe('沙箱拒绝（未降级执行）')
    expect(failureClassTitle('sandbox_init_failed')).toBe('沙箱初始化失败（未执行）')
    expect(failureClassTitle(undefined, 'sandbox_doctor_unhealthy')).toBe('沙箱环境不健康')
  })

  it('提取 holder 与冲突任务 id（仅接受合法形态）', () => {
    expect(
      extractHolderTaskId('sandbox_repo_session_busy: acquire failed (active task e2e-holder-1)'),
    ).toBe('e2e-holder-1')
    expect(extractHolderTaskId('(active task javascript:alert(1))')).toBeUndefined()
    expect(
      extractConflict(
        'sandbox mixed mode conflict [sandbox_mixed_mode_conflict]: repo D:/repo already has active sandbox task e2e-conflict-1 (status=running); off task cur cannot run',
      ),
    ).toEqual({ taskId: 'e2e-conflict-1', mode: 'sandbox', status: 'running' })
    expect(extractConflict('no conflict here')).toBeUndefined()
  })

  it('失败通知仅对沙箱 + failed + 有失败证据的任务出现', () => {
    const base = {
      id: 't1',
      title: 't',
      prompt: 'p',
      project: 'p',
      projectPath: '/p',
      status: 'failed' as const,
      agent: 'claude',
      model: '',
      mode: '',
      modes: [],
      sessionId: 's',
      createdAt: '',
      updatedAt: '',
      interventions: [],
    }
    expect(isSandboxFailureTask({ ...base, sandboxMode: 'sandbox', failureClass: 'sandbox_denied' })).toBe(true)
    expect(isSandboxFailureTask({ ...base, sandboxMode: 'sandbox', error: '[sandbox_repo_session_busy] x' })).toBe(true)
    expect(isSandboxFailureTask({ ...base, sandboxMode: 'off', failureClass: 'sandbox_denied' })).toBe(false)
    expect(isSandboxFailureTask({ ...base, sandboxMode: 'sandbox', error: 'agent exit 1' } as Task)).toBe(false)
    expect(isSandboxFailureTask({ ...base, status: 'completed', sandboxMode: 'sandbox', failureClass: 'sandbox_denied' } as Task)).toBe(false)
  })
})
