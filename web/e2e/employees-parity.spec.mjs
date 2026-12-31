#!/usr/bin/env node
// 员工 P1 parity 门禁：真实页面 vs 修复前原型（oracle 钉在 3e4afc4，见
// docs/ui-design/prototype/employees-p1.parity.json）。
//
// 为什么 oracle 不读当前 HEAD 原型：aa1159e 把实现超集反向写回了原型，HEAD 原型
// 不能当验收基线。本 spec 只读 parity.json 里的数字/结构，不接受从 HEAD 原型导出。
//
// 隔离纪律：独立 PIEQI_HOME + 独立端口跑真实 pieqi 二进制（内嵌 web/dist）；
// 不连 :3000、不读写 ~/.pieqi、不起真实 agent。
// 用法：node web/e2e/employees-parity.spec.mjs
// 退出码：0 = 全部通过；1 = 断言失败；2 = 环境/启动失败。

import { readFileSync } from 'node:fs'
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

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3221)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-parity-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-parity-proj'))
const ORACLE_PATH = join(ROOT, 'docs', 'ui-design', 'prototype', 'employees-p1.parity.json')
const ORACLE = JSON.parse(readFileSync(ORACLE_PATH, 'utf8')).metrics

const { check, finish } = makeChecker('[parity] ')

function agoMin(min) {
  return new Date(Date.now() - min * 60_000).toISOString()
}

function seed() {
  const tasks = []
  let i = 1
  for (let n = 1; n <= 4; n++) {
    tasks.push({
      id: `p-web-${String(n).padStart(2, '0')}`,
      botId: 'e2e-qa',
      channel: 'web',
      status: 'completed',
      title: `Web 会话 ${String(n).padStart(2, '0')}`,
      at: agoMin(i++),
    })
    tasks.push({
      id: `p-lark-${String(n).padStart(2, '0')}`,
      botId: 'e2e-qa',
      channel: 'lark',
      status: 'completed',
      title: `飞书 会话 ${String(n).padStart(2, '0')}`,
      at: agoMin(i++),
    })
  }
  return tasks
}

/** 页面内量测：h1 字号 / 行语义列数 / 行文本 / 溢出。 */
function measureListPage() {
  const list = document.querySelector('[data-testid="emp-list"]')
  const section = list?.closest('section')
  const h1 = section?.querySelector('h1')
  const visible = (el) => {
    const r = el.getBoundingClientRect()
    const cs = getComputedStyle(el)
    return r.width > 0 && r.height > 0 && cs.visibility !== 'hidden' && cs.display !== 'none'
  }
  const STATUS = ['就绪', '待配置', '已停用']
  const rows = [...document.querySelectorAll('[data-testid^="emp-row-"]')].map((row) => {
    const kids = [...row.children].filter(visible)
    const nameEl = row.querySelector('span.truncate') || kids[1] || row
    const name = (nameEl?.textContent || '').trim()
    // 语义列数：可见直接子列；若名称列内嵌状态胶囊（与原型并列的两个列），拆成两列。
    let cols = kids.length
    for (const k of kids) {
      const t = (k.textContent || '').trim()
      if (name && t.includes(name) && STATUS.some((s) => t.includes(s))) cols++
    }
    return {
      id: row.getAttribute('data-testid'),
      cols,
      text: (row.textContent || '').replace(/\s+/g, ' ').trim(),
      statusPillText: [...row.querySelectorAll('span')]
        .map((s) => (s.textContent || '').trim())
        .find((t) => STATUS.includes(t)) || '',
    }
  })
  return {
    h1Font: h1 ? parseFloat(getComputedStyle(h1).fontSize) : null,
    h1Text: h1 ? (h1.textContent || '').trim() : '',
    rows,
    banner: (document.querySelector('[data-testid="emp-need-banner"]')?.textContent || '').replace(/\s+/g, ' ').trim(),
    overflow: {
      doc: document.documentElement.scrollWidth - window.innerWidth,
      body: document.body.scrollWidth - window.innerWidth,
    },
  }
}

function measureDetailHead() {
  const sandbox = document.querySelector('[data-testid="emp-det-sandbox"]')
  const ctx = document.querySelector('[data-testid="emp-head-context"]')
  const vis = (el) => {
    if (!el) return false
    const r = el.getBoundingClientRect()
    return r.width > 0 && r.height > 0
  }
  return {
    sandbox: { exists: !!sandbox, visible: vis(sandbox), text: (sandbox?.textContent || '').trim() },
    context: { exists: !!ctx, visible: vis(ctx), text: (ctx?.textContent || '').trim() },
  }
}

function measureTasksPage() {
  const rows = [...document.querySelectorAll('[data-testid="session-row"]')].map((row) => {
    const title = row.querySelector('[data-testid="session-title"]')
    const badge = row.querySelector('[data-testid="session-source-badge"]')
    const badgeText = (badge?.textContent || '').trim()
    const titleRow = title?.parentElement
    const sameTextSpans = titleRow
      ? [...titleRow.querySelectorAll('span')].filter((s) => (s.textContent || '').trim() === badgeText && badgeText)
          .length
      : 0
    return {
      id: row.getAttribute('data-session-id'),
      badgeCount: row.querySelectorAll('[data-testid="session-source-badge"]').length,
      badgeText,
      sameTextSpans,
    }
  })
  return { path: location.pathname, rows }
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [
      // 飞书绑定 + 沙箱开
      defaultBot('e2e-qa', '数据问答 · 小派', { exec_config: { sandbox: true } }),
      // 仅 Web 对话、无飞书绑定 + 沙箱开（原型示例：应显示就绪）
      defaultBot('e2e-review', '代码审查 · 小钉', { app_id: '', exec_config: { sandbox: true } }),
      // 待配置
      defaultBot('e2e-need', '需求助手 · 小助', { app_id: '', sys_prompt: '', exec_config: { agent: '', project_path: '' } }),
    ],
  })
  seedTasks(HOME, seed())

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base
    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })
    await page.route('**/api/agents/no-such-agent/models', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ agent: 'no-such-agent', current: '', models: [], modes: [] }),
      }),
    )

    // ---- 1366×768：列表 ----
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-list"]').waitFor()
    const list1366 = await page.evaluate(measureListPage)
    check(
      'AC-P1.1',
      list1366.h1Font === ORACLE.list.h1FontSizePx,
      `列表 @1366 h1 字号=${list1366.h1Font}px 期望=${ORACLE.list.h1FontSizePx}px`,
    )
    const cols1366 = list1366.rows.map((r) => r.cols)
    check(
      'AC-P1.2',
      list1366.rows.length === 3 && cols1366.every((c) => c === ORACLE.list.rowColumns),
      `列表 @1366 行数=${list1366.rows.length} 列数=${cols1366.join('/')} 期望=${ORACLE.list.rowColumns}`,
    )
    const webOnly = list1366.rows.find((r) => r.id === 'emp-row-e2e-review')
    check(
      'AC-P1.3',
      !!webOnly &&
        webOnly.statusPillText === '就绪' &&
        webOnly.text.includes(ORACLE.list.webOnlyChannelSummary) &&
        webOnly.text.includes('Web 对话'),
      `Web-only 员工 @1366 状态=${webOnly?.statusPillText || '缺失'} 行文本=${webOnly?.text || '缺失'}`,
    )
    check(
      'AC-P1.4',
      list1366.overflow.doc <= 0 && list1366.overflow.body <= 0,
      `列表 @1366 无横向溢出=${JSON.stringify(list1366.overflow)}`,
    )

    // ---- 1366×768：配置页头 + 上下文抽屉 ----
    await page.locator('[data-testid="emp-row-e2e-qa"]').click()
    await page.locator('[data-testid="emp-prompt"]').waitFor()
    await page.waitForFunction(() => document.querySelector('[data-testid="emp-prompt"]')?.value.length > 0)
    const head = await page.evaluate(measureDetailHead)
    check(
      'AC-P1.5',
      head.sandbox.exists && head.sandbox.visible && head.sandbox.text === '沙箱',
      `配置页头 @1366 沙箱胶囊 exists=${head.sandbox.exists} visible=${head.sandbox.visible} text=${head.sandbox.text || '空'}`,
    )
    check(
      'AC-P1.6',
      head.context.exists && head.context.visible && head.context.text === '上下文',
      `配置页头 @1366 上下文入口 exists=${head.context.exists} visible=${head.context.visible} text=${head.context.text || '空'}`,
    )
    if (head.context.exists) {
      await page.locator('[data-testid="emp-head-context"]').click()
      await page.locator('[data-testid="emp-context"]').waitFor()
      const drawerW = await page.evaluate(
        () => document.querySelector('[data-testid="emp-context"]')?.getBoundingClientRect().width ?? -1,
      )
      check(
        'AC-P1.7',
        Math.abs(drawerW - ORACLE.contextDrawer.widthPx) <= 0.5,
        `上下文抽屉 @1366 宽=${drawerW}px 期望=${ORACLE.contextDrawer.widthPx}px`,
      )
    } else {
      // 页头缺上下文入口时，尝试从对话 tab 面板头打开，仍能量出抽屉宽度（改前红证据）。
      let drawerW = -1
      try {
        await page.locator('[data-testid="emp-tab-chat"]').click()
        await page.locator('[data-testid="chat-panel"]').waitFor({ timeout: 8000 })
        const btn = page.locator('[data-testid="open-context-btn"]').first()
        if (await btn.count()) {
          await btn.click()
          await page.locator('[data-testid="emp-context"]').waitFor({ timeout: 8000 })
          drawerW = await page.evaluate(
            () => document.querySelector('[data-testid="emp-context"]')?.getBoundingClientRect().width ?? -1,
          )
        }
      } catch {
        /* 量不到就保持 -1 */
      }
      check(
        'AC-P1.7',
        false,
        `上下文抽屉 @1366 页头无上下文入口；回退从对话 tab 实测宽=${drawerW}px 期望=${ORACLE.contextDrawer.widthPx}px`,
      )
    }

    // ---- 1366×768：/tasks 桌面可达 + 每行来源徽标 1 个 ----
    await page.goto(`${base}/tasks`, { waitUntil: 'networkidle' })
    await page
      .waitForFunction(() => document.querySelectorAll('[data-testid="session-row"]').length > 0, { timeout: 8000 })
      .catch(() => {})
    const tasks1366 = await page.evaluate(measureTasksPage)
    check(
      'AC-P1.8',
      ORACLE.tasks.desktopReachable ? tasks1366.path === '/tasks' : tasks1366.path !== '/tasks',
      `/tasks @1366 reach=${tasks1366.path}（期望桌面可达 /tasks）`,
    )
    const badges = tasks1366.rows.map((r) => r.sameTextSpans)
    check(
      'AC-P1.9',
      tasks1366.rows.length > 0 &&
        tasks1366.rows.every(
          (r) => r.badgeCount === ORACLE.sessions.sourceBadgesPerRow && r.sameTextSpans === ORACLE.sessions.sourceBadgesPerRow,
        ),
      `会话行 @1366 来源徽标每行个数=${badges.join('/')}（badge 元素=${tasks1366.rows.map((r) => r.badgeCount).join('/')}）期望=${ORACLE.sessions.sourceBadgesPerRow}`,
    )

    // ---- 390×844：列表 ----
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-list"]').waitFor()
    const list390 = await page.evaluate(measureListPage)
    check(
      'AC-P1.10',
      list390.h1Font === ORACLE.list.h1FontSizePx,
      `列表 @390 h1 字号=${list390.h1Font}px 期望=${ORACLE.list.h1FontSizePx}px`,
    )
    const cols390 = list390.rows.map((r) => r.cols)
    check(
      'AC-P1.11',
      list390.rows.length === 3 && cols390.every((c) => c === ORACLE.list.rowColumns),
      `列表 @390 行数=${list390.rows.length} 列数=${cols390.join('/')} 期望=${ORACLE.list.rowColumns}`,
    )
    const webOnly390 = list390.rows.find((r) => r.id === 'emp-row-e2e-review')
    check(
      'AC-P1.12',
      !!webOnly390 && webOnly390.statusPillText === '就绪',
      `Web-only 员工 @390 状态=${webOnly390?.statusPillText || '缺失'}`,
    )
    check(
      'AC-P1.13',
      list390.overflow.doc <= 0 && list390.overflow.body <= 0,
      `列表 @390 无横向溢出=${JSON.stringify(list390.overflow)}`,
    )

    // ---- 390×844：/tasks 可达 ----
    await page.goto(`${base}/tasks`, { waitUntil: 'networkidle' })
    await page
      .waitForFunction(() => document.querySelectorAll('[data-testid="session-row"]').length > 0, { timeout: 8000 })
      .catch(() => {})
    const tasks390 = await page.evaluate(measureTasksPage)
    check('AC-P1.14', tasks390.path === '/tasks', `/tasks @390 reach=${tasks390.path}`)

    const ov = await overflow(page)
    check('AC-P1.15', ov.doc <= 0 && ov.body <= 0, `@390 无横向溢出=${JSON.stringify(ov)}`)
    check(
      'AC-P1.16',
      pageErrors.length === 0,
      `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`,
    )
    console.log(
      '\nREPORT_JSON ' +
        JSON.stringify({
          oracle: { commit: JSON.parse(readFileSync(ORACLE_PATH, 'utf8')).oracle.commit, metrics: ORACLE },
          list1366,
          head,
          tasks1366,
          list390,
          tasks390,
        }),
    )
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-parity] 环境/启动失败:', e.message)
  process.exit(2)
})
