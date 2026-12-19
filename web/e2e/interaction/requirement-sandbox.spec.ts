// 需求级沙箱 P1 真点击：新建需求页开关 → /__writes 的 POST 三态请求体；
// 需求详情页票卡「任务执行沙箱 / 强制独立 worktree」提示的显示条件。
// 观测手段仍是 mock 的 /__writes（只记录不改数据，见 mock-api.mjs）。
import { test, expect, type Page } from '@playwright/test'

const NEW_REQ = '/requirements/new'
const REQ_ON = '/__e2e/requirement/e2e-req-sandbox-on?v=tickets'
const REQ_OFF = '/__e2e/requirement/e2e-req-sandbox-off?v=tickets'

async function writes(page: Page) {
  const res = await page.request.get('/__writes')
  expect(res.ok()).toBe(true)
  return ((await res.json()) as { writes: { method: string; path: string; body: any }[] }).writes
}

async function fillAndSubmit(page: Page) {
  await page.locator('[data-testid="new-requirement-title"]').fill('带沙箱的需求')
  // 夹具已带默认项目路径，无需碰项目选择器；填 AC 即可让主按钮可用。
  await page.locator('[data-testid="new-requirement-ac"]').fill('能登录\n列表分页正确')
  await expect(page.locator('[data-testid="new-requirement-submit"]')).toBeEnabled()
  await page.locator('[data-testid="new-requirement-submit"]').click()
  await expect.poll(async () => (await writes(page)).length, { message: '点击提交后没有写请求' }).toBeGreaterThan(0)
  const posts = (await writes(page)).filter((w) => w.method === 'POST' && w.path === '/api/requirements')
  expect(posts.length, '没有捕获 POST /api/requirements').toBeGreaterThan(0)
  return posts[posts.length - 1].body
}

test.beforeEach(async ({ page }) => {
  await expect
    .poll(async () => {
      const res = await page.request.delete('/__writes')
      expect(res.ok()).toBe(true)
      return (await writes(page)).length
    })
    .toBe(0)
})

test('默认关：未触碰开关提交体不含 sandbox_enabled', async ({ page }) => {
  await page.goto(NEW_REQ, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  const sw = page.locator('[data-testid="new-requirement-sandbox-switch"]')
  await expect(sw).toBeVisible()
  await expect(sw).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByText('强制使用独立 worktree')).toBeVisible()
  const body = await fillAndSubmit(page)
  expect(body).not.toHaveProperty('sandbox_enabled')
})

test('显式开：sandbox_enabled=true', async ({ page }) => {
  await page.goto(NEW_REQ, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  const sw = page.locator('[data-testid="new-requirement-sandbox-switch"]')
  await sw.click()
  await expect(sw).toHaveAttribute('aria-checked', 'true')
  const body = await fillAndSubmit(page)
  expect(body.sandbox_enabled).toBe(true)
})

test('显式开再关：sandbox_enabled=false', async ({ page }) => {
  await page.goto(NEW_REQ, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  const sw = page.locator('[data-testid="new-requirement-sandbox-switch"]')
  await sw.click()
  await sw.click()
  await expect(sw).toHaveAttribute('aria-checked', 'false')
  const body = await fillAndSubmit(page)
  expect(body.sandbox_enabled).toBe(false)
})

test('需求级默认开启：票卡显示沙箱徽标 + 强制独立 worktree', async ({ page }) => {
  await page.goto(REQ_ON, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-testid="requirement-sandbox-badge"]')).toContainText('强制独立 worktree')
  const row = page.locator('.trow').first()
  await expect(row.locator('[data-testid="req-ticket-sandbox-badge"]')).toContainText('任务执行沙箱')
  await expect(row.locator('[data-testid="req-ticket-worktree-hint"]')).toHaveText('强制独立 worktree')
})

test('旧数据默认关：票卡不显示沙箱提示（零回归）', async ({ page }) => {
  await page.goto(REQ_OFF, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('.trow').first()).toBeVisible()
  expect(await page.locator('[data-testid="req-ticket-sandbox"]').count()).toBe(0)
})
