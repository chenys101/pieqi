// 沙箱 P0 真点击：新建页三态请求体 / 审批边界提示 / 失败通知文案与站内跳转。
// 观测手段仍是 mock 的 `/__writes`（只记录不改数据，见 mock-api.mjs）。
import { test, expect, type Page } from '@playwright/test'
import { stabilize } from '../lib/measure'

const NEWTASK = '/tasks/new?project=D%3A%2Fcode%2Fgo%2Fpieqi'
const SESSION_LONG = '/__e2e/detail/e2e-long-12/sessionpage'
const SESSION_FAILED = '/__e2e/detail/e2e-long-title/sessionpage'
const APPROVAL = '/__e2e/detail?mode=approval'

async function writes(page: Page) {
  const res = await page.request.get('/__writes')
  expect(res.ok()).toBe(true)
  return ((await res.json()) as { writes: { method: string; path: string; body: any }[] }).writes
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

async function submitNewTask(page: Page) {
  await page.getByLabel('任务描述').fill('沙箱交互真点击')
  await page.locator('[data-testid="composer-submit"]').click()
  await expect.poll(async () => (await writes(page)).length, { message: '点击提交后没有写请求' }).toBeGreaterThan(0)
  const post = (await writes(page)).find((w) => w.method === 'POST' && w.path === '/api/tasks')
  expect(post, '没有捕获 POST /api/tasks').toBeTruthy()
  return post!.body
}

test('默认关：提交体不含 sandbox_enabled / worktree', async ({ page }) => {
  await page.goto(NEWTASK, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-e2e="newtask"] [data-testid="sandbox-environment-card"]')).toBeVisible()
  await expect(page.locator('[data-testid="sandbox-layout"]')).toHaveCount(0)
  const body = await submitNewTask(page)
  expect(body).not.toHaveProperty('sandbox_enabled')
  expect(body).not.toHaveProperty('worktree')
})

test('开启沙箱 + 选独立 worktree：sandbox_enabled=true 且 worktree=true', async ({ page }) => {
  await page.goto('/__e2e/detail?mode=newtask', { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await page.locator('[data-testid="sandbox-switch"]').click()
  await expect(page.locator('[data-testid="sandbox-layout"]')).toBeVisible()
  await page.getByRole('button', { name: '独立 worktree' }).click()
  const body = await submitNewTask(page)
  expect(body.sandbox_enabled).toBe(true)
  expect(body.worktree).toBe(true)
})

test('显式关：sandbox_enabled=false 且不发 worktree', async ({ page }) => {
  await page.goto('/__e2e/detail?mode=newtask', { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  const sw = page.locator('[data-testid="sandbox-switch"]')
  await sw.click()
  await expect(page.locator('[data-testid="sandbox-layout"]')).toBeVisible()
  await sw.click()
  await expect(page.locator('[data-testid="sandbox-layout"]')).toHaveCount(0)
  const body = await submitNewTask(page)
  expect(body.sandbox_enabled).toBe(false)
  expect(body).not.toHaveProperty('worktree')
})

test('审批条沙箱提示：沙箱会话显示；非沙箱审批卡不显示', async ({ page }) => {
  await page.goto(SESSION_LONG, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-testid="approval-banner"] [data-testid="approval-sandbox-hint"]')).toHaveText(
    '审批授权不突破沙箱边界：写入仅限任务工作区；.git 关键文件与敏感路径保持只读。',
  )

  await page.goto(APPROVAL, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-e2e="approval-list"]')).toBeVisible()
  await stabilize(page)
  const l3 = page.locator('[data-e2e="approval-list"] > div').filter({
    has: page.getByText('L3 · 破坏性操作', { exact: true }),
  })
  await expect(l3).toHaveCount(1)
  await expect(l3.locator('[data-testid="approval-sandbox-hint"]')).toHaveCount(0)
  // L3 二次确认仍生效：点了不允许请求，先出确认条
  await l3.getByRole('button', { name: '允许一次' }).click()
  await expect(l3.locator('[data-testid="approval-l3-confirm"]')).toBeVisible()
  expect(await writes(page)).toHaveLength(0)
})

test('TaskCard 徽标只出现在沙箱任务', async ({ page }) => {
  await page.goto('/__e2e/detail?mode=taskcards', { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  await expect(page.locator('[data-e2e="taskcards"] [data-testid="task-card"]')).toHaveCount(2)
  const sandboxCard = page.locator('[data-testid="task-card"][data-task-id="e2e-long-title"]')
  const offCard = page.locator('[data-testid="task-card"][data-task-id="e2e-l3"]')
  await expect(sandboxCard.locator('[data-testid="sandbox-badge"]')).toHaveCount(1)
  await expect(offCard.locator('[data-testid="sandbox-badge"]')).toHaveCount(0)
})

test('失败通知显示码表文案与错误码，holder 只做站内跳转', async ({ page }) => {
  await page.goto(SESSION_FAILED, { waitUntil: 'commit' })
  await page.waitForLoadState('load')
  const notice = page.locator('[data-testid="sandbox-failure-notice"]')
  await expect(notice).toBeVisible()
  await expect(notice.locator('[data-testid="sandbox-failure-title"]')).toContainText('沙箱拒绝（未降级执行）')
  await expect(notice.locator('[data-testid="sandbox-failure-code"]')).toContainText('sandbox_repo_session_busy')
  await expect(notice.locator('[data-testid="sandbox-failure-raw"]')).toContainText('项目工作区/.git/index.lock')
  await expect(notice.locator('[data-testid="sandbox-failure-retry"]')).toContainText('新建 Attempt 重试')
  // 不提供关闭沙箱重试入口
  await expect(notice.getByText('关闭沙箱重试')).toHaveCount(0)

  await notice.locator('[data-testid="sandbox-failure-holder"]').click()
  await expect
    .poll(() => new URL(page.url()).pathname)
    .toMatch(/^\/(?:tasks|sessions)\/e2e-holder-1$/)
})
