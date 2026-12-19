// 需求级沙箱 P1 真机数值断言（不产图）：新建需求页运行环境卡片 / 需求详情沙箱条 /
// 票卡沙箱提示，三视口（含 390×844）无横向溢出、无拦截、关键盒子在视口内。
import { test, expect } from '@playwright/test'
import { measure, stabilize, summarize, type Metrics } from '../lib/measure'

const VIEWPORTS = [
  { name: 'mobile390', width: 390, height: 844 },
  { name: 'tablet', width: 834, height: 1112 },
  { name: 'desktop', width: 1440, height: 900 },
] as const

function inViewportX(box: { x: number; w: number }, vp: { width: number }) {
  return box.x >= 0 && box.x + box.w <= vp.width
}

function log(m: Metrics, label: string) {
  console.log(`\n[req-sandbox-layout] ${label}\n${summarize(m)}`)
}

for (const vp of VIEWPORTS) {
  test(`新建需求页运行环境卡片不溢出不遮挡 @ ${vp.name} (${vp.width}×${vp.height})`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: vp.width, height: vp.height })
    await page.goto('/requirements/new', { waitUntil: 'commit' })
    await page.waitForLoadState('load')
    await page.waitForSelector('[data-testid="new-requirement-sandbox-card"]', { timeout: 15_000 })
    await stabilize(page)

    const m = await measure(page)
    expect(m.hOverflow, `整页横向溢出 ${m.hOverflow}px`).toBe(0)
    expect(m.interactive.blocked, '有元素被浮层拦住点击').toEqual([])

    const card = m.boxes.reqSandboxCard
    expect(card, '运行环境卡片没有布局盒').not.toBeNull()
    expect(inViewportX(card!, vp), `卡片横向越界 @(${card!.x}) ${card!.w}px`).toBe(true)
    expect(card!.selfHOverflow, '卡片内部横向溢出').toBe(0)

    const sw = page.locator('[data-testid="new-requirement-sandbox-switch"]')
    await expect(sw).toBeVisible()
    await sw.click()
    await expect(sw).toHaveAttribute('aria-checked', 'true')
    await stabilize(page)
    const m2 = await measure(page)
    expect(m2.hOverflow, `开启沙箱后整页横向溢出 ${m2.hOverflow}px`).toBe(0)
    expect(m2.interactive.blocked).toEqual([])

    await testInfo.attach('req-sandbox-new-metrics.json', {
      body: JSON.stringify({ vp: vp.name, card, opened: { hOverflow: m2.hOverflow, blocked: m2.interactive.blocked } }, null, 2),
      contentType: 'application/json',
    })
    log(m2, `new-requirement @${vp.name}`)
  })

  test(`需求详情沙箱条与票卡提示不溢出 @ ${vp.name} (${vp.width}×${vp.height})`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: vp.width, height: vp.height })
    await page.goto('/__e2e/requirement/e2e-req-sandbox-on?v=tickets', { waitUntil: 'commit' })
    await page.waitForLoadState('load')
    await page.waitForSelector('[data-testid="req-ticket-sandbox"]', { timeout: 15_000 })
    await stabilize(page)

    const m = await measure(page)
    expect(m.hOverflow, `整页横向溢出 ${m.hOverflow}px`).toBe(0)
    expect(m.interactive.blocked, '有元素被浮层拦住点击').toEqual([])

    // 开启态徽标是内联在顶部 header 的一枚小 badge（不占状态条高度，默认关时零占用）。
    const badge = page.locator('[data-testid="requirement-sandbox-badge"]')
    await expect(badge).toBeVisible()
    const badgeBox = await badge.boundingBox()
    expect(badgeBox, '沙箱徽标没有布局盒').not.toBeNull()
    expect(inViewportX({ x: badgeBox!.x, w: badgeBox!.width }, vp), `沙箱徽标横向越界 @(${badgeBox!.x}) ${badgeBox!.width}px`).toBe(true)

    const ticket = m.boxes.reqTicketSandbox
    expect(ticket, '票卡沙箱提示没有布局盒').not.toBeNull()
    expect(ticket!.selfHOverflow, '票卡提示内部横向溢出').toBe(0)

    await testInfo.attach('req-sandbox-detail-metrics.json', {
      body: JSON.stringify({ vp: vp.name, badgeBox, ticket, hOverflow: m.hOverflow, blocked: m.interactive.blocked }, null, 2),
      contentType: 'application/json',
    })
    log(m, `requirement-detail @${vp.name}`)
  })
}
