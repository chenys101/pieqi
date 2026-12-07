// TK-09 · 1440 四 tab 真点击回归（design §5 兼容行）
//
// layout 层量「渲染结果」，这里量「点了有没有真的换 tab、有没有误触发写请求」。
// 夹具后端 `/__writes` 只记不放行（见 mock-api.mjs），因此"点 tab 不写 git"是因果证据。

import { test, expect, type Page } from '@playwright/test'
import { stabilize } from '../lib/measure'

const REQ = '/__e2e/requirement/b42c84c7'

// 每条用例前清空写流水账，且确认收敛为空（否则上一条的请求会让负向断言假绿）
test.beforeEach(async ({ page }) => {
  await expect
    .poll(async () => {
      const res = await page.request.delete('/__writes')
      expect(res.ok()).toBe(true)
      const list = (await (await page.request.get('/__writes')).json()) as { writes: unknown[] }
      return list.writes.length
    })
    .toBe(0)
})

async function open(page: Page, v = 'tickets') {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${REQ}?v=${v}`, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-e2e="autopilot"] .ap')).toBeVisible()
  await stabilize(page)
}

test('四 tab 真点击：URL 的 v 与高亮 tab 同步，且没有任何写请求', async ({ page }) => {
  await open(page, 'tickets')
  // RequirementAutoPage 挂载时会因 docs ready + 无节点自动同步一次 tasks.md（POST
  // /plan/sync-docs），那是**加载期**写请求，不是「切 tab」写请求。多文件合跑时
  // 它可能跨过 beforeEach 的清空才落地 ⇒ 这里在页面稳定后再清一次，判据仍只覆盖
  // 后面的真点击区间（design §5「四 tab 无写请求」）。
  await page.request.delete('/__writes')
  const cases: [string, string][] = [
    ['方案', 'session'],
    ['任务', 'tickets'],
    ['交付', 'delivery'],
    ['说明', 'spec'],
  ]
  for (const [label, v] of cases) {
    await page.locator('.cvtab').filter({ hasText: label }).click()
    await expect(page.locator('.cvtab.on')).toContainText(label)
    await expect(page).toHaveURL(new RegExp(`[?&]v=${v}(&|$)`))
    await stabilize(page)
  }

  const writes = (await (await page.request.get('/__writes')).json()) as { writes: unknown[] }
  expect(writes.writes, '切 tab 不应触发任何写请求（合并 / 人验 / 关单）').toHaveLength(0)
})

test('任务 → 交付 → 任务：完成度结论跨 tab 往返后仍一致', async ({ page }) => {
  await open(page, 'tickets')
  const first = await page.locator('.deliv .dv b').first().innerText()
  expect(first.replace(/\s+/g, '')).toBe('5/6完成')

  await page.locator('.cvtab').filter({ hasText: '交付' }).click()
  await expect(page.locator('.cvtab.on')).toContainText('交付')
  await stabilize(page)
  const sumSi = await page.locator('.sum .si').innerText()
  expect(sumSi).toMatch(/票\s*5\s*\/\s*6\s*完成/)

  await page.locator('.cvtab').filter({ hasText: '任务' }).click()
  await expect(page.locator('.cvtab.on')).toContainText('任务')
  await stabilize(page)
  expect(await page.locator('.deliv .dv b').first().innerText()).toBe(first)
})
