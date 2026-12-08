import { afterEach, describe, expect, it } from 'vitest'
import { createApp, type App } from 'vue'
import DeliveryView from './DeliveryView.vue'
import type { CompletionVM, DeliveryVM } from './vm'

// 交付页 .evsum 的验收：只显示页面算得出的状态，不出现假的「0 豁免」计数。
// 组件没有引 router / pinia，直接用 createApp 挂到 jsdom 即可，不引 test-utils。
describe('DeliveryView .evsum', () => {
  let app: App | null = null

  afterEach(() => {
    app?.unmount()
    app = null
    document.body.innerHTML = ''
  })

  function mount(completion: CompletionVM) {
    const delivery: DeliveryVM = { taskDone: 0, taskTotal: 0, acGreen: 0, acTotal: 29 }
    const el = document.createElement('div')
    document.body.appendChild(el)
    app = createApp(DeliveryView, {
      delivery,
      completion,
      issues: [],
      finished: false,
      busy: false,
    })
    app.mount(el)
    return el
  }

  const base: CompletionVM = {
    taskDone: 0,
    taskTotal: 0,
    acGreen: 0,
    acTotal: 29,
    allDone: false,
    finished: false,
    acceptancePending: true,
    merge: 'unknown',
    publish: 'unknown',
    blockedReason: '',
    unfinishedTitles: [],
    evidence: { exec: 29, human: 0, none: 0 },
    verification: { verified: 0, unproven: 29, blocked: 0 },
  }

  it('只显示两态计数，不写「0 豁免」', () => {
    const el = mount(base)
    const evsum = el.querySelector('.evsum')
    expect(evsum).not.toBeNull()
    // 只看状态徽标那一行：note 里的「豁免类…需看审计报告」是说明，不是计数
    const badgeLine = evsum!.querySelector('.evline')!.textContent ?? ''
    expect(badgeLine).toContain('0 已验证')
    expect(badgeLine).toContain('29 未证')
    expect(badgeLine).not.toContain('豁免')
    expect(evsum!.querySelector('.evst-exempt')).toBeNull()
  })

  it('豁免说明必须可见，不能丢信息', () => {
    const el = mount(base)
    const note = el.querySelector('.evsum .evnote')
    expect(note).not.toBeNull()
    expect(note!.textContent).toContain('豁免类（不回退守门）需看审计报告')
    // 说明是渲染出来的文本，不是 display:none / aria-hidden
    expect((note as HTMLElement).style.display).not.toBe('none')
    expect(note!.getAttribute('aria-hidden')).toBeNull()
  })

  it('拦截仍按算得出的状态显示（>0 才出现）', () => {
    const el = mount({ ...base, verification: { verified: 0, unproven: 28, blocked: 1 } })
    const text = el.querySelector('.evsum')!.textContent ?? ''
    expect(text).toContain('1 拦截')
  })
})
