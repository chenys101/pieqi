#!/usr/bin/env node
// 移动端任务浏览器（/tasks/browser）真机 e2e：
// 底栏「任务」恢复到项目手风琴页，按项目展开 / 加载更多 / 新建入口 / 会话管理入口。
// 隔离纪律：独立 PIEQI_HOME + 独立端口，跑真实 pieqi 二进制；不连 :3000、不读写 ~/.pieqi。
// 用法：node web/e2e/mobile-tasks.spec.mjs

import { join, resolve } from 'node:path'
import { launchE2EBrowser } from './lib/isolated-host.mjs'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  seedTasks,
  startServer,
  overflow,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3218)
const HOME = resolve(join(ROOT, 'build', '.e2e-mobile-tasks-home'))
const PROJ_A = resolve(join(ROOT, 'build', '.e2e-mobile-tasks-proj-a'))
const PROJ_B = resolve(join(ROOT, 'build', '.e2e-mobile-tasks-proj-b'))

const { check, finish } = makeChecker('[mobile-tasks] ')

function agoMin(min) {
  return new Date(Date.now() - min * 60_000).toISOString()
}

function seed() {
  const tasks = []
  let i = 1
  for (let n = 1; n <= 6; n++) {
    tasks.push({
      id: `mt-a-${n}`,
      projectPath: PROJ_A,
      status: n === 1 ? 'running' : 'completed',
      title: `项目 A 任务 ${n}`,
      at: agoMin(i++),
    })
  }
  tasks.push({
    id: 'mt-b-1',
    projectPath: PROJ_B,
    status: 'completed',
    title: '项目 B 任务 1',
    at: agoMin(i++),
  })
  return tasks
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ_A,
    bots: [defaultBot('e2e-mt-bot', '任务列表员工')],
  })
  seedTasks(HOME, seed())

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })

    // 底栏「任务」从首页进入任务浏览器页。
    await page.goto(`${base}/dashboard`, { waitUntil: 'networkidle' })
    const navTask = page.locator('nav[aria-label="主导航"] a', { hasText: '任务' })
    check(
      'MT-1',
      (await navTask.getAttribute('href')) === '/tasks/browser',
      `底栏任务 href=${await navTask.getAttribute('href')}`,
    )
    await navTask.click()
    await page.waitForFunction(() => location.pathname === '/tasks/browser')
    await page.waitForFunction(() => document.querySelectorAll('.tb-group').length === 2)
    check('MT-1', new URL(page.url()).pathname === '/tasks/browser', `底栏任务入口 path=${new URL(page.url()).pathname}`)
    check(
      'MT-2',
      (await navTask.getAttribute('aria-current')) === 'page',
      `底栏任务高亮 aria-current=${await navTask.getAttribute('aria-current')}`,
    )

    const summary = (await page.locator('[data-testid="task-browser"] h1 + p').textContent()).replace(/\s+/g, ' ')
    check('MT-2', summary.includes('2 个项目 · 7 个任务'), `摘要=${summary}`)

    // 默认收起，点项目头展开；默认只渲染最近 4 个 + 加载更多。
    check('MT-3', (await page.locator('.tb-group.is-open').count()) === 0, '首屏项目全部收起')
    const groupA = page.locator('.tb-group').filter({ hasText: '项目 A 任务' })
    await groupA.locator('.tb-head').click()
    await page.waitForFunction(
      () => document.querySelectorAll('.tb-group.is-open .tb-item').length === 4,
      null,
      { timeout: 5000 },
    )
    const moreBtn = page.locator('.tb-group.is-open .tb-more')
    check(
      'MT-3',
      (await moreBtn.textContent()).includes('还有 2 个'),
      `展开项目后可见 4 个 · ${(await moreBtn.textContent()).replace(/\s+/g, ' ').trim()}`,
    )
    await moreBtn.click()
    await page.waitForFunction(() => document.querySelectorAll('.tb-group.is-open .tb-item').length === 6)
    check('MT-3', (await page.locator('.tb-group.is-open .tb-item').count()) === 6, '加载更多后可见 6 个')

    // 搜索命中任务。
    await page.locator('input[type="search"]').fill('项目 B 任务')
    await page.waitForFunction(() => document.querySelectorAll('.tb-group:not(.is-dim) .tb-item').length === 1)
    check('MT-4', true, '搜索仅保留命中项目与任务')

    const ov = await overflow(page)
    check('MT-5', ov.doc <= 0 && ov.body <= 0, `390 无横向溢出=${JSON.stringify(ov)}`)
    check(
      'MT-6',
      pageErrors.length === 0,
      `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`,
    )

    // 会话管理入口仍可达 /tasks。
    await page.locator('[data-testid="task-browser-sessions"]').click()
    await page.waitForFunction(() => location.pathname === '/tasks')
    await page.locator('[data-testid="session-row"]').first().waitFor({ timeout: 8000 })
    check('MT-7', new URL(page.url()).pathname === '/tasks', `会话管理入口 path=${new URL(page.url()).pathname}`)
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[mobile-tasks] 环境/启动失败:', e.message)
  process.exit(2)
})
