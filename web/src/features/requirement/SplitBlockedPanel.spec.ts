/**
 * SplitBlockedPanel：保存 emit 字段（分支 / AC 行 / body / resuggest）。
 */
import { describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import SplitBlockedPanel from './SplitBlockedPanel.vue'

function mount(props: Record<string, unknown>, on: Record<string, (...a: unknown[]) => void> = {}) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const app = createApp({
    render: () =>
      h(SplitBlockedPanel, {
        ...props,
        onSave: on.save,
        onDiscard: on.discard,
      }),
  })
  app.mount(host)
  return {
    host,
    unmount: () => {
      app.unmount()
      host.remove()
    },
  }
}

describe('SplitBlockedPanel', () => {
  it('保存并重新拆分：emit 分支、AC 行、body、resuggest=true', async () => {
    const save = vi.fn()
    const { host, unmount } = mount(
      {
        mode: 'gate',
        candidateBranch: 'feat/auth',
        body: '旧说明',
        acceptance: [],
      },
      { save },
    )
    await nextTick()
    const branch = host.querySelector('[data-testid="split-polish-branch"]') as HTMLInputElement
    const ac = host.querySelector('[data-testid="split-polish-ac"]') as HTMLTextAreaElement
    const body = host.querySelector('[data-testid="split-polish-body"]') as HTMLTextAreaElement
    expect(branch.value).toBe('feat/auth')

    branch.value = 'feat/login'
    branch.dispatchEvent(new Event('input'))
    ac.value = '登录成功\n刷新失败跳登录'
    ac.dispatchEvent(new Event('input'))
    body.value = '新说明'
    body.dispatchEvent(new Event('input'))
    await nextTick()

    ;(host.querySelector('[data-testid="split-polish-save-resuggest"]') as HTMLButtonElement).click()
    await nextTick()

    expect(save).toHaveBeenCalledTimes(1)
    const payload = save.mock.calls[0][0] as {
      integration_branch: string
      body: string
      acceptance: Array<{ id: string; text: string }>
      resuggest: boolean
    }
    expect(payload.integration_branch).toBe('feat/login')
    expect(payload.body).toBe('新说明')
    expect(payload.resuggest).toBe(true)
    expect(payload.acceptance.map((a) => a.text)).toEqual(['登录成功', '刷新失败跳登录'])
    expect(payload.acceptance[0].id).toBe('ac1')
    unmount()
  })
})

// agent 拒绝拆分时列出的是具体问题（冻结结论是哪个、U7/U8 要不要测）。
// 界面上原来只有「说明」和「验收 AC」两个框 —— 问题注定答不上，
// 用户点一次「保存并重新拆分」还是同一个结论，只能得出「动不了」。
describe('SplitBlockedPanel · blocked 模式的回答入口', () => {
  const block = {
    id: 'b1',
    summary: '合入分支已钉死，但可验证 AC 与冻结结论未钉死，禁止硬拆',
    reasons: ['仓库里没有 acceptance 表'],
    questions: ['给出未 deferred 的 AC 列表', 'data-hub v0.3 冻结结论是什么？'],
    missing: ['acceptance', 'scope'],
  }

  it('有问题就必须有输入框，且「什么都没补」要提前说清', async () => {
    const { host, unmount } = mount({ mode: 'blocked', block, integrationBranch: 'feature/20261127/x', body: '旧说明' })
    await nextTick()

    expect(host.querySelector('[data-testid="split-polish-answers"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="split-polish-nudge"]')).not.toBeNull()

    // 填一条 AC 后提示就该消失（不是死文案）
    const ac = host.querySelector('[data-testid="split-polish-ac"]') as HTMLTextAreaElement
    ac.value = '冻结结论落地：v0.3 已冻结'
    ac.dispatchEvent(new Event('input'))
    await nextTick()
    expect(host.querySelector('[data-testid="split-polish-nudge"]')).toBeNull()
    unmount()
  })

  it('回答追加进 body 末尾，原说明不被覆盖', async () => {
    const save = vi.fn()
    const { host, unmount } = mount(
      { mode: 'blocked', block, integrationBranch: 'feature/20261127/x', body: '旧说明' },
      { save },
    )
    await nextTick()

    const answers = host.querySelector('[data-testid="split-polish-answers"]') as HTMLTextAreaElement
    answers.value = '1. AC 见下\n2. 直接冻结'
    answers.dispatchEvent(new Event('input'))
    await nextTick()

    ;(host.querySelector('[data-testid="split-polish-save-resuggest"]') as HTMLButtonElement).click()
    await nextTick()

    const payload = save.mock.calls[0][0] as { body: string }
    expect(payload.body.startsWith('旧说明'), '原说明必须在前面').toBe(true)
    expect(payload.body).toContain('## 对拆分问题的回答')
    expect(payload.body).toContain('2. 直接冻结')
    unmount()
  })

  it('gate 模式不渲染回答框（那是 blocked 专属）', async () => {
    const { host, unmount } = mount({ mode: 'gate', candidateBranch: 'feat/x', body: '旧说明' })
    await nextTick()
    expect(host.querySelector('[data-testid="split-polish-answers"]')).toBeNull()
    unmount()
  })
})
