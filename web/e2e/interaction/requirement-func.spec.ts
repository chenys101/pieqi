// N6 桌面功能测 · 交互层（真点击 + 请求计数 + /__writes 流水账）。
//
// 这一层与前一层判据不同：DOM 上有「合并到 main」按钮证明不了它是导航还是写动作。
// 只有真点下去、看 tab 变没变、看写请求发没发，才能验 AC-2.4 / 2.5 / 3.3。
// 夹具后端只读（写请求只记账不放行数据），端口 :3101，不碰现场。

import { test, expect, type Page } from '@playwright/test'

async function openRequirement(page: Page, id: string, view: 'tickets' | 'delivery') {
  await page.goto(`/__e2e/requirement/${id}?v=${view}`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('.ap-shell', { timeout: 15_000 })
  await page.waitForSelector(view === 'delivery' ? '.dlv .sum' : '.deliv .dv', { timeout: 15_000 })
}

/** 写流水账：只认路径，不认响应体（mock 对写一律 200 + recorded）。 */
async function writes(page: Page): Promise<Array<{ method: string; path: string; body: unknown }>> {
  const r = await page.request.get('/__writes')
  const body = (await r.json()) as { writes: Array<{ method: string; path: string; body: unknown }> }
  return body.writes
}

test('AC-2.4 导航「合并到 main」只切 tab、不写 git', async ({ page }) => {
  await openRequirement(page, 'e2e-req-merged', 'tickets')
  await page.request.delete('/__writes')
  await page.waitForSelector('.deliv .dv')

  const nav = page.getByRole('button', { name: '合并到 main' })
  await expect(nav, '导航按钮不应禁用').toBeEnabled()
  await nav.click()

  await expect(page).toHaveURL(/v=delivery/)
  await page.waitForSelector('.cvgcard')
  const log = await writes(page)
  const mergeWrites = log.filter((w) => /\/git\/merge|\/merge/.test(w.path))
  expect(mergeWrites, `导航点击触发了 merge 写请求：${JSON.stringify(mergeWrites)}`).toEqual([])
  console.log(`[AC-2.4] PASS tab=delivery mergeWrites=0 totalWrites=${log.length}`)
})

test('AC-2.5 首次进入拉 1 次、停留 6s 仍 1 次、写动作后 2 次', async ({ context }) => {
  // 两张全新的 page：① 任务 tab 验「1 → 1」；② 交付 tab 验「写后 2」。
  // 不能在同一 page 上切 tab：切到交付 tab 本身就会触发它的首次拉取（design 约定），
  // 那次请求会被误记成「写动作后」的那一次，判据就空转了。
  const tickets = await context.newPage()
  const ticketsCalls: string[] = []
  tickets.on('request', (r) => {
    if (r.method() === 'GET' && /\/api\/requirements\/[^/]+\/git$/.test(r.url())) ticketsCalls.push(r.url())
  })
  await openRequirement(tickets, 'e2e-req-pending', 'tickets')
  await expect(tickets.locator('.deliv .dv').nth(0).locator('b')).toBeVisible()
  for (let i = 0; i < 50 && ticketsCalls.length < 1; i++) await tickets.waitForTimeout(100)
  expect(ticketsCalls.length, `首次进入应恰好 1 次 git 调用，实际 ${ticketsCalls.length}`).toBe(1)
  await tickets.waitForTimeout(6_000)
  expect(ticketsCalls.length, `停留 6s 后不应因 2.5s 软刷新重拉，实际 ${ticketsCalls.length}`).toBe(1)
  const afterLoad = ticketsCalls.length
  const afterIdle = ticketsCalls.length

  const delivery = await context.newPage()
  const deliveryCalls: string[] = []
  delivery.on('request', (r) => {
    if (r.method() === 'GET' && /\/api\/requirements\/[^/]+\/git$/.test(r.url())) deliveryCalls.push(r.url())
  })
  await openRequirement(delivery, 'e2e-req-pending', 'delivery')
  for (let i = 0; i < 50 && deliveryCalls.length < 1; i++) await delivery.waitForTimeout(100)
  expect(deliveryCalls.length, `交付 tab 首次进入也应恰好 1 次，实际 ${deliveryCalls.length}`).toBe(1)

  // 写动作：批量人验成功后 batchVerify 显式 refreshGit() ⇒ 第 2 次调用。
  await delivery.getByLabel('选择 AC-2.3').check()
  await delivery.getByRole('button', { name: '批量通过' }).click()
  await expect.poll(() => deliveryCalls.length, { timeout: 10_000 }).toBe(2)
  const writesLog = await writes(delivery)
  const batchWrite = writesLog.find((w) => /acceptance\/verify/.test(w.path))
  expect(batchWrite, '批量人验写请求未发出').toBeTruthy()

  console.log(
    `[AC-2.5] PASS tickets afterLoad=${afterLoad} after6s=${afterIdle} deliveryAfterWrite=${deliveryCalls.length} batchWrite=${batchWrite!.path}`,
  )
})

test('AC-3.3 AC=0 时「标记完成」不可达且不产生 markDone 写请求', async ({ page }) => {
  // 进行中 + AC=0：done 需求只显示「已关单」，量不到「标记完成」按钮本身。
  await openRequirement(page, 'e2e-req-ac0-active', 'delivery')
  await page.request.delete('/__writes')

  // 后端 can_mark_done=true（夹具故意给错），前端仍必须硬拦。
  const markDone = page.getByRole('button', { name: '标记完成' })
  await expect(markDone, 'AC=0 时标记完成必须禁用').toBeDisabled()
  await page.waitForTimeout(500)

  const log = await writes(page)
  const markWrites = log.filter((w) => /mark-done|\/done/.test(w.path))
  expect(markWrites, `产生了关单写请求：${JSON.stringify(markWrites)}`).toEqual([])
  const why = (await page.locator('.pb .why').first().innerText()).trim()
  expect(why).toContain('无验收标准')
  console.log(`[AC-3.3] PASS disabled=true markDoneWrites=0 why="${why}"`)
})
