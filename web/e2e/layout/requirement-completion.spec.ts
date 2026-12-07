// TK-09 · 1440 桌面回归：完成态四处一致性（AC-1.1～1.5）+ 四 tab 不回退（design §5 兼容行）
//
// 全部断言在隔离环境（:3100 vite + :3101 内存 mock）真机执行，量的是真实 DOM 文本 / 几何，
// 不产图、不靠 jsdom 绿灯（AGENTS 速查 11、tasks.md §0）。
//
// ⚠️ design §4 AC-1.1 原文写「单次 page.evaluate 取四处」；实际实现里
//   `.sum .si` 只在交付 tab（DeliveryView），`.sumbar b`/`.deliv .dv b` 只在任务 tab
//   （TicketsView），两 tab 互斥 ⇒ 单帧取四处物理上不可能。这里按可执行等价做法：
//   每个 tab 一次 page.evaluate 取该 tab 内的全部目标文本，两次取样同处一个 2 秒窗口，
//   再等 2000ms 重复一次并逐帧比对。报告里如实记这一处口径 Adaptation。

import { test, expect, type Page } from '@playwright/test'
import { stabilize } from '../lib/measure'

const BASE = '/__e2e/requirement'

type Snap = {
  sumbar: string | null
  deliv: string[]
  sumSi: string | null
  stages: string[]
  brief: string | null
  unknown: boolean
  stgUnknown: string | null
  body: string
}

async function open(page: Page, id: string, v = 'tickets') {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${BASE}/${id}?v=${v}`, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-e2e="autopilot"] .ap')).toBeVisible()
  await expect(page.locator('.cvtabs')).toBeVisible()
  await stabilize(page)
}

/** 单次调用取完当前帧所有目标文本（不跨帧拼接）。 */
function snapshot(page: Page): Promise<Snap> {
  return page.evaluate(() => {
    const txt = (el: Element | null) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
    const all = (sel: string) => Array.from(document.querySelectorAll(sel)).map(txt)
    const q = (sel: string) => document.querySelector(sel)
    return {
      sumbar: q('.sumbar b') ? txt(q('.sumbar b')) : null,
      deliv: all('.deliv .dv b'),
      sumSi: q('.sum .si') ? txt(q('.sum .si')) : null,
      stages: all('.stages .st'),
      brief: q('.stages')?.getAttribute('data-brief') ?? null,
      unknown: q('.stages')?.hasAttribute('data-unknown') ?? false,
      stgUnknown: q('.stg-unknown') ? txt(q('.stg-unknown')) : null,
      body: document.body.innerText,
    }
  })
}

function ticketFraction(s: string | null): [number, number] | null {
  if (!s) return null
  const m = /(\d+)\s*\/\s*(\d+)\s*完成/.exec(s)
  return m ? [Number(m[1]), Number(m[2])] : null
}

function deliveryTicketFraction(s: string | null): [number, number] | null {
  if (!s) return null
  const m = /票\s*(\d+)\s*\/\s*(\d+)\s*完成/.exec(s)
  return m ? [Number(m[1]), Number(m[2])] : null
}

async function clickTab(page: Page, label: string) {
  await page.locator('.cvtab').filter({ hasText: label }).click()
  await expect(page.locator('.cvtab.on')).toContainText(label)
  await stabilize(page)
}

// ─────────────────────────────────────────────────────────────────────────
// AC-1.1 · 四处完成度一致（2 秒窗口、单帧取完该 tab 内目标）
// ─────────────────────────────────────────────────────────────────────────
test('AC-1.1 @1440 5/6：任务格与交付条分子分母一致，2 秒后仍一致且不并存「全部完成」', async ({ page }) => {
  await open(page, 'b42c84c7', 'tickets')

  const t0Tickets = await snapshot(page)
  expect(t0Tickets.sumbar, '任务 tab 未渲染 .sumbar b').not.toBeNull()
  expect(t0Tickets.deliv.length, '.deliv .dv b 应为 4 格').toBe(4)
  expect(ticketFraction(t0Tickets.deliv[0]!), '任务格完成度应为 5/6').toEqual([5, 6])
  expect(t0Tickets.sumbar!, '未完成票时不应写「全部完成」').not.toContain('全部完成')
  expect(
    t0Tickets.body.includes('全部完成') && t0Tickets.body.includes('5/6 完成'),
    '不得并存「全部完成」与「5/6 完成」',
  ).toBe(false)
  // 阶段条不得另报一套完成度结论
  for (const st of t0Tickets.stages) {
    expect(ticketFraction(st), `阶段条 .st 不应给出完成度分子分母（${st}）`).toBeNull()
  }

  await clickTab(page, '交付')
  const t0Delivery = await snapshot(page)
  expect(deliveryTicketFraction(t0Delivery.sumSi), '交付条票完成度应为 5/6').toEqual([5, 6])
  expect(ticketFraction(t0Delivery.sumSi), '交付条票完成度（宽松解析）应为 5/6').toEqual([5, 6])

  // 同一 2 秒窗口内跨 tab 对齐：任务格 5/6 = 交付条 5/6
  expect(ticketFraction(t0Tickets.deliv[0]!)).toEqual(deliveryTicketFraction(t0Delivery.sumSi))

  await page.waitForTimeout(2000)
  const t1Delivery = await snapshot(page)
  expect(t1Delivery, '交付 tab 2 秒后文本变化（软刷新引入不一致）').toEqual(t0Delivery)
  await clickTab(page, '任务')
  const t1Tickets = await snapshot(page)
  expect(t1Tickets, '任务 tab 2 秒后文本变化').toEqual(t0Tickets)
})

test('AC-1.1 @1440 6/6：四处只报「全部完成 / 6/6」，无「5/6 完成」残留', async ({ page }) => {
  await open(page, 'e2e-done-allgreen', 'tickets')
  const s = await snapshot(page)
  expect(s.sumbar).toContain('全部完成')
  expect(ticketFraction(s.deliv[0]!)).toEqual([6, 6])
  expect(s.body).not.toContain('5/6 完成')
  await clickTab(page, '交付')
  const d = await snapshot(page)
  expect(deliveryTicketFraction(d.sumSi)).toEqual([6, 6])
  expect(d.body).not.toContain('5/6 完成')
})

// ─────────────────────────────────────────────────────────────────────────
// AC-1.2 · 汇总条点名未完成节点，不写「全部完成」
// ─────────────────────────────────────────────────────────────────────────
test('AC-1.2 @1440：.sumbar 含未完成节点 title，不写「全部完成」', async ({ page }) => {
  await open(page, 'b42c84c7', 'tickets')
  const s = await snapshot(page)
  expect(s.sumbar).toContain('1 个节点未完成')
  expect(s.sumbar).toContain('1440 桌面回归测试票')
  expect(s.sumbar).not.toContain('全部完成')
})

// ─────────────────────────────────────────────────────────────────────────
// AC-1.3 · 「验收待确认」只在 acGreen < acTotal 出现
// ─────────────────────────────────────────────────────────────────────────
test('AC-1.3 @1440：3/3 AC 不出现「验收待确认」；2/3 AC 出现', async ({ page }) => {
  await open(page, 'e2e-done-allgreen', 'tickets')
  const green = await snapshot(page)
  expect(green.sumbar).toContain('全部完成')
  expect(green.sumbar).not.toContain('验收待确认')

  await open(page, 'e2e-done-pending', 'tickets')
  const pending = await snapshot(page)
  expect(pending.sumbar).toContain('全部完成')
  expect(pending.sumbar).toContain('验收待确认')
})

// ─────────────────────────────────────────────────────────────────────────
// AC-1.4 · 完成度只认节点级；票级数字只在名词短语、阶段条节点数不参与
// ─────────────────────────────────────────────────────────────────────────
test('AC-1.4 @1440：任务格/交付条同为 5/6；阶段条的「6 张票」不入完成度结论', async ({ page }) => {
  await open(page, 'b42c84c7', 'tickets')
  const s = await snapshot(page)
  expect(ticketFraction(s.deliv[0]!)).toEqual([5, 6])
  expect(s.stages.some((t) => t.includes('6 张票'))).toBe(true)
  expect(s.deliv[0]).not.toContain('6 张票')
  await clickTab(page, '交付')
  const d = await snapshot(page)
  expect(deliveryTicketFraction(d.sumSi)).toEqual([5, 6])
  expect(d.sumSi).not.toContain('6 张票')
  for (const st of d.stages) expect(ticketFraction(st)).toBeNull()
})

// ─────────────────────────────────────────────────────────────────────────
// AC-1.5 · 三组夹具的阶段条事实
// ─────────────────────────────────────────────────────────────────────────
test('AC-1.5① @1440 done + stage 空：阶段未知，前 4 段 todo+unknown，第 5 段发布/自检', async ({ page }) => {
  await open(page, 'bb2f5ab5', 'tickets')
  const s = await snapshot(page)
  expect(s.unknown, '.stages[data-unknown] 应存在').toBe(true)
  expect(s.stgUnknown).toBe('无规划记录 / 阶段未知')

  const states = await page.locator('.stages .st').evaluateAll((els) =>
    els.map((el) => ({
      cls: el.className,
      small: el.querySelector('small')?.textContent?.trim() ?? '',
      text: (el.textContent ?? '').replace(/\s+/g, ' ').trim(),
    })),
  )
  expect(states.length).toBe(5)
  for (let i = 0; i < 4; i++) {
    expect(states[i].cls, `第 ${i + 1} 段应保留 todo class`).toContain('todo')
    expect(states[i].cls, `第 ${i + 1} 段不应有 cur`).not.toContain('cur')
    expect(states[i].cls, `第 ${i + 1} 段应叠 unknown class`).toContain('unknown')
    expect(states[i].small).toBe('阶段未知')
  }
  expect(states[4].text).toContain('发布')
  expect(states[4].text).toContain('自检')
  expect(s.brief).toMatch(/第 \d\/5 段/)
})

test('AC-1.5② @1440 done + split：前 3 段 done、第 4 段 cur、第 5 段 todo，无阶段未知', async ({ page }) => {
  await open(page, 'b42c84c7', 'tickets')
  const s = await snapshot(page)
  expect(s.unknown).toBe(false)
  expect(s.stgUnknown).toBeNull()

  const states = await page.locator('.stages .st').evaluateAll((els) =>
    els.map((el) => el.className),
  )
  expect(states[0]).toContain('done')
  expect(states[1]).toContain('done')
  expect(states[2]).toContain('done')
  expect(states[3]).toContain('cur')
  expect(states[4]).toContain('todo')
})

test('AC-1.5③ @1440 进行中 + stage 空：第 1 段 Intent=cur，不得改为阶段未知', async ({ page }) => {
  await open(page, 'e2e-active-empty', 'tickets')
  const s = await snapshot(page)
  expect(s.unknown).toBe(false)
  expect(s.stgUnknown).toBeNull()
  const first = s.stages[0] ?? ''
  expect(first).toContain('Intent')
  const cls = await page.locator('.stages .st').first().getAttribute('class')
  expect(cls).toContain('cur')
  expect(s.stages.join(' ')).not.toContain('阶段未知')
})

// ─────────────────────────────────────────────────────────────────────────
// design §5 兼容行 · 1440×900 四个 tab 不回退（基线数字进 stdout / 报告）
// ─────────────────────────────────────────────────────────────────────────
test('1440×900 四 tab 不回退：无横向溢出、各 tab 主区可见、基线数字入 stdout', async ({ page }) => {
  await open(page, 'b42c84c7', 'session')
  const rows: Record<string, unknown> = {}
  for (const label of ['方案', '任务', '交付', '说明']) {
    await clickTab(page, label)
    const m = await page.evaluate(() => {
      const ap = document.querySelector('.ap') as HTMLElement | null
      const tabs = document.querySelector('.cvtabs') as HTMLElement | null
      return {
        hOverflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
        vw: window.innerWidth,
        vh: window.innerHeight,
        apH: ap?.clientHeight ?? 0,
        tabsH: tabs?.clientHeight ?? 0,
        stages: document.querySelectorAll('.stages .st').length,
        dom: document.querySelectorAll('*').length,
        activeTab: document.querySelector('.cvtab.on')?.textContent?.trim() ?? '',
      }
    })
    // scrollWidth <= clientWidth 即无横向溢出；夹具壳宽度可小于视口 ⇒ 差值为负也正常。
    expect(m.hOverflow, `${label} tab 出现横向溢出 ${m.hOverflow}px`).toBeLessThanOrEqual(0)
    expect(m.apH, `${label} tab 主区高度为 0`).toBeGreaterThan(0)
    expect(m.activeTab).toContain(label)
    rows[label] = m
  }
  console.log('[tk09/1440-baseline] ' + JSON.stringify(rows))
})
