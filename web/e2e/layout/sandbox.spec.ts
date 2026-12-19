// 沙箱 P0 真机数值断言（不产图）：新建页运行环境卡片 / 失败通知 / 任务卡徽标。
//
// 判据全部是数字：整页横向溢出、要点的按钮是否被拦、关键盒子的 bbox 与互不重叠。
// 视口刻意包含 390×844（窄屏真实机型），而不是只沿用原来的 375×667。
import { test, expect } from '@playwright/test'
import { measure, stabilize, summarize, type Metrics } from '../lib/measure'

const VIEWPORTS = [
  { name: 'mobile390', width: 390, height: 844 },
  { name: 'tablet', width: 834, height: 1112 },
  { name: 'desktop', width: 1440, height: 900 },
] as const

function inViewport(box: { x: number; y: number; width: number; height: number }, vp: { width: number; height: number }) {
  return box.x >= 0 && box.y >= 0 && box.x + box.width <= vp.width && box.y + box.height <= vp.height
}

function logMetrics(m: Metrics, label: string) {
  console.log(`\n[sandbox-layout] ${label}\n${summarize(m)}`)
}

for (const vp of VIEWPORTS) {
  test(`新建页开启沙箱后布局单选可见、提交按钮不遮挡 @ ${vp.name} (${vp.width}×${vp.height})`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: vp.width, height: vp.height })
    await page.goto('/__e2e/detail?mode=newtask', { waitUntil: 'commit' })
    await page.waitForLoadState('load')
    await page.waitForSelector('[data-testid="sandbox-environment-card"]', { timeout: 15_000 })
    await stabilize(page)

    // 默认关：布局单选不该出现（三态语义的一部分）
    await expect(page.locator('[data-testid="sandbox-layout"]')).toHaveCount(0)
    await page.locator('[data-testid="sandbox-switch"]').click()
    await expect(page.locator('[data-testid="sandbox-layout"]')).toBeVisible()
    await page.getByLabel('任务描述').fill('沙箱真机布局测量')
    await stabilize(page)

    const m = await measure(page)
    expect(m.hOverflow, `整页横向溢出 ${m.hOverflow}px`).toBe(0)
    expect(m.interactive.blocked, '有元素被浮层拦住点击').toEqual([])

    const card = m.boxes.sandboxCard
    expect(card, '运行环境卡片没有布局盒').not.toBeNull()
    expect(card!.w, `卡片宽度 ${card!.w} 超出视口 ${vp.width}`).toBeLessThanOrEqual(vp.width)
    expect(card!.selfHOverflow, '卡片内部出现横向溢出').toBe(0)

    const send = await page.locator('[data-testid="composer-submit"]').boundingBox()
    expect(send, '提交按钮没有布局盒').not.toBeNull()
    expect(inViewport(send!, vp), `提交按钮不在视口内：@(${send!.x},${send!.y}) ${send!.width}×${send!.height}`).toBe(true)
    // 卡片底部不得压到提交按钮顶部
    expect(
      card!.y + card!.h <= send!.y,
      `运行环境卡片(${card!.y}+${card!.h})遮住提交按钮(@${send!.y})`,
    ).toBe(true)

    await testInfo.attach('sandbox-newtask-metrics.json', {
      body: JSON.stringify({ vp: vp.name, card, send, hOverflow: m.hOverflow, blocked: m.interactive.blocked }, null, 2),
      contentType: 'application/json',
    })
    logMetrics(m, `newtask-sandbox @${vp.name}`)
  })
}

test('失败通知不遮输入条；审批条单独不遮输入条 @ desktop', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  // 真实状态机下 failed 任务没有审批条（decision 只在 waiting_input 存在），
  // 所以分两屏量：失败屏量「通知 vs 输入条」，等待审批屏量「审批条 vs 输入条」。
  await page.goto('/__e2e/detail/e2e-long-title/sessionpage', { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await page.waitForSelector('[data-testid="sandbox-failure-notice"]', { timeout: 15_000 })
  await stabilize(page)

  const notice = await page.locator('[data-testid="sandbox-failure-notice"]').boundingBox()
  const send = await page.locator('button[aria-label="发送"]').boundingBox()
  expect(notice, '失败通知没有布局盒').not.toBeNull()
  expect(send, '发送按钮没有布局盒').not.toBeNull()
  expect(notice!.y + notice!.height <= send!.y, `失败通知(${notice!.y}+{notice!.height})压到输入条(@${send!.y})`).toBe(true)
  await expect(page.locator('[data-testid="approval-banner"]'), 'failed 任务不应有审批条').toHaveCount(0)

  const m1 = await measure(page)
  expect(m1.hOverflow).toBe(0)
  expect(m1.interactive.blocked).toEqual([])

  await page.goto('/__e2e/detail/e2e-long-12/sessionpage', { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await page.waitForSelector('[data-testid="approval-banner"]', { timeout: 15_000 })
  await stabilize(page)
  const banner = await page.locator('[data-testid="approval-banner"]').boundingBox()
  const send2 = await page.locator('button[aria-label="发送"]').boundingBox()
  expect(banner, '审批条没有布局盒').not.toBeNull()
  expect(send2, '发送按钮没有布局盒').not.toBeNull()
  expect(banner!.y + banner!.height <= send2!.y, `审批条(${banner!.y}+{banner!.height})压到输入条(@${send2!.y})`).toBe(true)
  await expect(page.locator('[data-testid="approval-sandbox-hint"]')).toBeVisible()

  const m2 = await measure(page)
  expect(m2.hOverflow).toBe(0)
  expect(m2.interactive.blocked).toEqual([])
  await testInfo.attach('sandbox-failure-metrics.json', {
    body: JSON.stringify({ notice, send, banner, send2, hOverflow1: m1.hOverflow, hOverflow2: m2.hOverflow }, null, 2),
    contentType: 'application/json',
  })
  console.log(`\n[sandbox-layout] notice=${JSON.stringify(notice)} send=${JSON.stringify(send)} banner=${JSON.stringify(banner)} send2=${JSON.stringify(send2)}`)
  logMetrics(m1, 'failure-detail@1440')
  logMetrics(m2, 'approval-detail@1440')
})


test('TaskCard 徽标不撑破卡片：长标题仍截断 @ desktop', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/__e2e/detail?mode=taskcards', { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await page.waitForSelector('[data-testid="task-card"]', { timeout: 15_000 })
  await stabilize(page)

  const card = page.locator('[data-testid="task-card"][data-task-id="e2e-long-title"]')
  await expect(card).toBeVisible()
  const badge = card.locator('[data-testid="sandbox-badge"]')
  await expect(badge).toBeVisible()
  const cardBox = await card.boundingBox()
  const badgeBox = await badge.boundingBox()
  expect(cardBox).not.toBeNull()
  expect(badgeBox).not.toBeNull()
  expect(badgeBox!.x + badgeBox!.width <= cardBox!.x + cardBox!.width, '徽标溢出卡片右边界').toBe(true)
  expect(badgeBox!.height <= 24, `徽标高度 ${badgeBox!.height}px 撑破标题行`).toBe(true)

  const m = await measure(page)
  expect(m.hOverflow).toBe(0)
  console.log(`\n[sandbox-layout] task-card card=${JSON.stringify(cardBox)} badge=${JSON.stringify(badgeBox)} hOverflow=${m.hOverflow}`)
})
