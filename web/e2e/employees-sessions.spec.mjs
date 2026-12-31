#!/usr/bin/env node
// 员工 P1-D / TK-22 · /tasks 会话管理真机 e2e（AC-27.1 / AC-27.2 / AC-6.2）
//
// 覆盖：/tasks 入口按员工 / 渠道 / 来源筛选、标题 / ID 搜索、服务端分页；
// 行内原地改默认模型并落盘、跳会话页；来源徽标 Web 对话 / 飞书（同口径统计，
// 无 debug 来源与统计隔离）。
// 隔离纪律：独立 PIEQI_HOME + 端口 3217 跑真实 pieqi 二进制；不连 :3000、不读写 ~/.pieqi。
// 用法：node web/e2e/employees-sessions.spec.mjs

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

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3217)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-sessions-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-sessions-proj'))
const BOT_A = 'e2e-sess-a'
const BOT_B = 'e2e-sess-b'
const SPECIAL_ID = 's-special-id'

const { check, finish } = makeChecker('[sessions] ')

function agoMin(min) {
  return new Date(Date.now() - min * 60_000).toISOString()
}

function seed() {
  const tasks = []
  let i = 1
  for (let n = 1; n <= 8; n++) {
    tasks.push({
      id: `s-a-web-${String(n).padStart(2, '0')}`,
      botId: BOT_A,
      channel: 'web',
      status: 'completed',
      title: `Web 会话 A${String(n).padStart(2, '0')}`,
      at: agoMin(i++),
    })
  }
  for (let n = 1; n <= 6; n++) {
    tasks.push({
      id: `s-a-lark-${String(n).padStart(2, '0')}`,
      botId: BOT_A,
      channel: 'lark',
      status: 'completed',
      title: `飞书 会话 A${String(n).padStart(2, '0')}`,
      at: agoMin(i++),
    })
  }
  tasks.push({
    id: 's-a-debug-01',
    botId: BOT_A,
    channel: 'debug',
    status: 'completed',
    title: '旧调试遗留',
    at: agoMin(i++),
  })
  tasks.push({
    id: SPECIAL_ID,
    botId: BOT_A,
    channel: 'web',
    status: 'completed',
    title: '自选股复盘',
    model: 'model-a',
    at: agoMin(i++),
  })
  for (let n = 1; n <= 3; n++) {
    tasks.push({
      id: `s-b-web-${String(n).padStart(2, '0')}`,
      botId: BOT_B,
      channel: 'web',
      status: 'completed',
      title: `Web 会话 B${String(n).padStart(2, '0')}`,
      at: agoMin(i++),
    })
  }
  for (let n = 1; n <= 3; n++) {
    tasks.push({
      id: `s-b-lark-${String(n).padStart(2, '0')}`,
      botId: BOT_B,
      channel: 'lark',
      status: 'completed',
      title: `飞书 会话 B${String(n).padStart(2, '0')}`,
      at: agoMin(i++),
    })
  }
  return tasks
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [
      defaultBot(BOT_A, '数据问答 · 小派'),
      defaultBot(BOT_B, '代码审查 · 小钉', { channel: 'wecom', app_id: '' }),
    ],
  })
  seedTasks(HOME, seed())

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // ---- API 面：服务端筛选 / 搜索 / 分页 / 来源徽标与统计口径 ----
    const p1 = await (await fetch(`${base}/api/sessions?page=1&page_size=10`)).json()
    check(
      'AC-27.1',
      p1.total === 22 &&
        p1.sessions.length === 10 &&
        p1.page === 1 &&
        p1.page_size === 10 &&
        p1.total_pages === 3 &&
        p1.has_more === true &&
        p1.server_side_pagination === true,
      `服务端分页 total=${p1.total} page=${p1.page}/${p1.total_pages} size=${p1.sessions.length} hasMore=${p1.has_more}`,
    )
    check(
      'AC-27.1',
      p1.stats?.web_count === 13 &&
        p1.stats?.feishu_count === 9 &&
        p1.stats?.no_debug_isolation === true &&
        p1.stats?.debug_isolated === false &&
        p1.stats?.stats_not_isolated === true &&
        p1.no_debug_isolation === true &&
        p1.no_debug_source === true,
      `统计口径 web=${p1.stats?.web_count} feishu=${p1.stats?.feishu_count} noDebugIsolation=${p1.no_debug_isolation} statsNotIsolated=${p1.stats_not_isolated}`,
    )
    const badges = p1.source_badges ?? []
    check(
      'AC-27.1',
      badges.includes('Web 对话') && badges.includes('飞书') && !badges.includes('debug'),
      `来源徽标=${badges.join('/')}`,
    )
    const debugApi = await (await fetch(`${base}/api/sessions?q=${encodeURIComponent('旧调试遗留')}`)).json()
    check(
      'AC-27.1',
      debugApi.total === 1 &&
        debugApi.sessions[0].source === 'web' &&
        debugApi.sessions[0].source_badge === 'Web 对话' &&
        debugApi.sessions[0].source_badge !== 'debug',
      `旧 debug 归一 Web 对话 badge=${debugApi.sessions?.[0]?.source_badge}`,
    )
    const p3 = await (await fetch(`${base}/api/sessions?page=3&page_size=10`)).json()
    check('AC-27.1', p3.sessions.length === 2 && p3.has_more === false, `末页 sessions=${p3.sessions.length} hasMore=${p3.has_more}`)

    browser = await launchE2EBrowser()
    // /tasks 桌面与移动共用路由（router.ts：已取消桌面重定向守卫）；390 移动视口先验。
    const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })

    const listUrls = []
    let patchBody = null
    page.on('request', (req) => {
      const u = new URL(req.url())
      if (u.pathname === '/api/sessions' && req.method() === 'GET') listUrls.push(u)
      if (u.pathname === `/api/sessions/${SPECIAL_ID}` && req.method() === 'PATCH') {
        try {
          patchBody = req.postDataJSON()
        } catch {
          patchBody = null
        }
      }
    })

    // 模型清单夹具（夹具引擎名不存在；提供可选模型供原地改模型）。
    await page.route('**/api/agents/no-such-agent/models', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          agent: 'no-such-agent',
          current: 'model-a',
          models: [
            { value: 'model-a', name: '模型 A' },
            { value: 'model-b', name: '模型 B' },
          ],
          modes: [],
        }),
      }),
    )

    await page.goto(`${base}/tasks`, { waitUntil: 'networkidle' })
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="session-row"]').length === 10)

    check('AC-6.2', new URL(page.url()).pathname === '/tasks', `会话管理入口 reach=${new URL(page.url()).pathname}`)
    const pageInfo1 = (await page.locator('[data-testid="session-page-info"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-27.2',
      pageInfo1.includes('服务端分页') && pageInfo1.includes('第 1 / 3 页') && pageInfo1.includes('共 22 条'),
      `首屏分页信息=${pageInfo1}`,
    )
    const firstListReq = listUrls.at(-1)
    check(
      'AC-27.2',
      !!firstListReq &&
        firstListReq.searchParams.get('page') === '1' &&
        firstListReq.searchParams.get('page_size') === '10',
      `首屏请求走服务端分页 query=${firstListReq?.search ?? ''}`,
    )
    const statsText = (await page.locator('[data-testid="session-stats"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-27.1',
      statsText.includes('共 22 条') && statsText.includes('Web 对话 13') && statsText.includes('飞书 9'),
      `统计同口径展示=${statsText}`,
    )
    const noDebugText = (await page.locator('[data-testid="sessions-no-debug"]').textContent()).trim()
    check(
      'AC-27.1',
      noDebugText.includes('同口径') && noDebugText.includes('无 debug 来源') && noDebugText.includes('无统计隔离'),
      `无 debug 隔离标注=${noDebugText}`,
    )
    const badgeTexts = await page.locator('[data-testid="session-source-badge"]').allTextContents()
    check(
      'AC-27.1',
      badgeTexts.every((b) => b.trim() === 'Web 对话' || b.trim() === '飞书') &&
        badgeTexts.some((b) => b.trim() === 'Web 对话'),
      `首屏来源徽标=${[...new Set(badgeTexts.map((b) => b.trim()))].join('/')}`,
    )

    // ---- 服务端分页：下一页 / 上一页 ----
    await page.locator('[data-testid="session-page-next"]').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="session-page-info"]')?.textContent?.includes('第 2 / 3 页'))
    const page2Ids = await page.locator('[data-testid="session-row"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-session-id')))
    const page2Req = listUrls.at(-1)
    check(
      'AC-27.2',
      page2Ids.length === 10 && page2Req?.searchParams.get('page') === '2',
      `下一页 rows=${page2Ids.length} query=${page2Req?.search ?? ''}`,
    )
    await page.locator('[data-testid="session-page-prev"]').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="session-page-info"]')?.textContent?.includes('第 1 / 3 页'))
    check('AC-27.2', listUrls.at(-1)?.searchParams.get('page') === '1', '上一页回到第 1 页')

    // ---- 按员工筛选 ----
    await page.locator('[data-testid="session-filter-bot"]').selectOption(BOT_A)
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 16 条'))
    const botARows = await page.locator('[data-testid="session-row"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-bot-id')))
    check(
      'AC-27.2',
      botARows.length === 10 && botARows.every((id) => id === BOT_A) && listUrls.at(-1)?.searchParams.get('bot_id') === BOT_A,
      `按员工筛选 rows=${botARows.length} 全为 ${BOT_A} query=${listUrls.at(-1)?.search ?? ''}`,
    )
    await page.locator('[data-testid="session-filter-bot"]').selectOption(BOT_B)
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 6 条'))
    const botBRows = await page.locator('[data-testid="session-row"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-bot-id')))
    check(
      'AC-27.2',
      botBRows.length === 6 && botBRows.every((id) => id === BOT_B),
      `按员工筛选 B rows=${botBRows.length} 全为 ${BOT_B}`,
    )
    await page.locator('[data-testid="session-filter-bot"]').selectOption('')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 22 条'))

    // ---- 按渠道筛选 ----
    await page.locator('[data-testid="session-filter-channel"]').selectOption('lark')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 16 条'))
    const chLarkRows = await page.locator('[data-testid="session-row"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-channel')))
    check(
      'AC-27.2',
      chLarkRows.length === 10 && chLarkRows.every((c) => c === 'lark') && listUrls.at(-1)?.searchParams.get('channel') === 'lark',
      `按渠道筛选 lark rows=${chLarkRows.length} query=${listUrls.at(-1)?.search ?? ''}`,
    )
    await page.locator('[data-testid="session-filter-channel"]').selectOption('wecom')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 6 条'))
    const chWecomRows = await page.locator('[data-testid="session-row"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-channel')))
    check('AC-27.2', chWecomRows.length === 6 && chWecomRows.every((c) => c === 'wecom'), `按渠道筛选 wecom rows=${chWecomRows.length}`)
    await page.locator('[data-testid="session-filter-channel"]').selectOption('')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 22 条'))

    // ---- 按来源筛选 + 徽标区分 ----
    await page.locator('[data-testid="session-filter-source"]').selectOption('web')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 13 条'))
    const srcWebRows = await page.locator('[data-testid="session-row"]').evaluateAll((els) =>
      els.map((el) => ({ src: el.getAttribute('data-source'), badge: el.getAttribute('data-source-badge') })),
    )
    check(
      'AC-27.1',
      srcWebRows.length === 10 &&
        srcWebRows.every((r) => r.src === 'web' && r.badge === 'Web 对话') &&
        listUrls.at(-1)?.searchParams.get('source') === 'web',
      `按来源筛选 web 徽标=Web 对话 rows=${srcWebRows.length}`,
    )
    await page.locator('[data-testid="session-filter-source"]').selectOption('lark')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 9 条'))
    const srcLarkRows = await page.locator('[data-testid="session-row"]').evaluateAll((els) =>
      els.map((el) => ({ src: el.getAttribute('data-source'), badge: el.getAttribute('data-source-badge') })),
    )
    check(
      'AC-27.1',
      srcLarkRows.length === 9 && srcLarkRows.every((r) => r.src === 'lark' && r.badge === '飞书'),
      `按来源筛选 lark 徽标=飞书 rows=${srcLarkRows.length}`,
    )
    await page.locator('[data-testid="session-filter-source"]').selectOption('')
    await page.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 22 条'))

    // ---- 搜索标题 / ID（服务端 q） ----
    await page.locator('[data-testid="session-search"]').fill('自选股')
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="session-row"]').length === 1)
    const searchTitle = (await page.locator('[data-testid="session-row"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-27.2',
      searchTitle.includes('自选股复盘') && searchTitle.includes(SPECIAL_ID) && listUrls.at(-1)?.searchParams.get('q') === '自选股',
      `标题搜索命中=${searchTitle.slice(0, 100)}`,
    )

    // 旧 debug 来源在 UI 上归一为 Web 对话（无 debug 徽标）。
    await page.locator('[data-testid="session-search"]').fill('旧调试遗留')
    await page.waitForFunction(() => {
      const row = document.querySelector('[data-testid="session-row"]')
      return document.querySelectorAll('[data-testid="session-row"]').length === 1 && row?.textContent?.includes('旧调试遗留')
    })
    const debugRow = await page.locator('[data-testid="session-row"]').evaluate((el) => ({
      source: el.getAttribute('data-source'),
      badge: el.getAttribute('data-source-badge'),
      badgeText: el.querySelector('[data-testid="session-source-badge"]')?.textContent?.trim(),
    }))
    check(
      'AC-27.1',
      debugRow.source === 'web' && debugRow.badge === 'Web 对话' && debugRow.badgeText === 'Web 对话' && debugRow.badge !== 'debug',
      `旧 debug UI 归一 Web 对话 source=${debugRow.source} badge=${debugRow.badge} badgeText=${debugRow.badgeText}`,
    )

    await page.locator('[data-testid="session-search"]').fill('s-b-lark-01')
    await page.waitForFunction(() => {
      const rows = document.querySelectorAll('[data-testid="session-row"]')
      return rows.length === 1 && rows[0].getAttribute('data-session-id') === 's-b-lark-01'
    })
    check('AC-27.2', listUrls.at(-1)?.searchParams.get('q') === 's-b-lark-01', 'ID 搜索命中 s-b-lark-01')

    // ---- 原地改默认模型并落盘 ----
    await page.locator('[data-testid="session-search"]').fill(SPECIAL_ID)
    await page.waitForFunction(() => {
      const rows = document.querySelectorAll('[data-testid="session-row"]')
      return rows.length === 1 && rows[0].getAttribute('data-session-id') === 's-special-id'
    })
    const modelSelect = page.locator('[data-testid="session-row"] [data-testid="session-model"]')
    const beforeModel = await modelSelect.inputValue()
    check('AC-27.2', beforeModel === 'model-a', `行内模型初始值=${beforeModel}`)
    await modelSelect.selectOption('model-b')
    await page.waitForFunction(() =>
      document.querySelector('[data-testid="session-row"]')?.getAttribute('data-model') === 'model-b',
    )
    check('AC-27.2', patchBody?.model === 'model-b', `原地改模型 PATCH body=${JSON.stringify(patchBody)}`)
    const persisted = await (await fetch(`${base}/api/sessions?q=${SPECIAL_ID}`)).json()
    check(
      'AC-27.2',
      persisted.sessions?.[0]?.model === 'model-b',
      `改模型已落盘 model=${persisted.sessions?.[0]?.model}`,
    )
    // 刷新后仍回显新模型（落盘持久）。
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator('[data-testid="session-search"]').fill(SPECIAL_ID)
    await page.waitForFunction(() => {
      const rows = document.querySelectorAll('[data-testid="session-row"]')
      return rows.length === 1 && rows[0].getAttribute('data-session-id') === 's-special-id'
    })
    const afterReload = await page.locator('[data-testid="session-row"] [data-testid="session-model"]').inputValue()
    check('AC-27.2', afterReload === 'model-b', `刷新后回显已落盘模型=${afterReload}`)

    // ---- 跳会话页 ----
    const ov = await overflow(page)
    check('AC-27.2', ov.doc <= 0 && ov.body <= 0, `390 无横向溢出=${JSON.stringify(ov)}`)
    check('AC-27.2', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
    await page.locator('[data-testid="session-row"] [data-testid="session-open"]').click()
    await page.waitForURL(`**/sessions/${SPECIAL_ID}`)
    await page.locator('[data-testid="session-timeline"]').waitFor({ timeout: 15_000 })
    check('AC-27.2', new URL(page.url()).pathname === `/sessions/${SPECIAL_ID}`, `跳转会话页 path=${new URL(page.url()).pathname}`)

    // ---- 1366×768 桌面 /tasks：可达 + 筛选/搜索/分页/行内改模型可操作（Q4 验收纪律） ----
    const dctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const dpage = await dctx.newPage()
    const dErrors = []
    dpage.on('pageerror', (e) => dErrors.push(String(e)))
    dpage.on('console', (m) => {
      if (m.type() === 'error') dErrors.push(m.text())
    })
    let dPatchBody = null
    dpage.on('request', (req) => {
      const u = new URL(req.url())
      if (u.pathname === `/api/sessions/${SPECIAL_ID}` && req.method() === 'PATCH') {
        try {
          dPatchBody = req.postDataJSON()
        } catch {
          dPatchBody = null
        }
      }
    })
    await dpage.route('**/api/agents/no-such-agent/models', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          agent: 'no-such-agent',
          current: 'model-b',
          models: [
            { value: 'model-a', name: '模型 A' },
            { value: 'model-b', name: '模型 B' },
          ],
          modes: [],
        }),
      }),
    )
    await dpage.goto(`${base}/tasks`, { waitUntil: 'networkidle' })
    const desktopLoaded = await dpage
      .waitForFunction(() => document.querySelectorAll('[data-testid="session-row"]').length === 10, { timeout: 8000 })
      .then(() => true)
      .catch(() => false)
    const desktopReach = new URL(dpage.url()).pathname
    check(
      'AC-6.2',
      desktopLoaded && desktopReach === '/tasks',
      `桌面 /tasks @1366×768 reach=${desktopReach}（期望桌面可达 /tasks）`,
    )
    if (desktopLoaded && desktopReach === '/tasks') {
      await dpage.locator('[data-testid="session-filter-bot"]').selectOption(BOT_B)
      await dpage.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 6 条'))
      const dFilterRows = await dpage
        .locator('[data-testid="session-row"]')
        .evaluateAll((els) => els.map((el) => el.getAttribute('data-bot-id')))
      check(
        'AC-27.2',
        dFilterRows.length === 6 && dFilterRows.every((id) => id === BOT_B),
        `桌面 筛选员工 rows=${dFilterRows.length} 全为 ${BOT_B}`,
      )
      await dpage.locator('[data-testid="session-filter-bot"]').selectOption('')
      await dpage.waitForFunction(() => document.querySelector('[data-testid="session-stats"]')?.textContent?.includes('共 22 条'))
      await dpage.locator('[data-testid="session-search"]').fill(SPECIAL_ID)
      await dpage.waitForFunction(() => {
        const rows = document.querySelectorAll('[data-testid="session-row"]')
        return rows.length === 1 && rows[0].getAttribute('data-session-id') === 's-special-id'
      })
      check('AC-27.2', true, '桌面 搜索 ID 命中 s-special-id')
      const dModel = dpage.locator('[data-testid="session-row"] [data-testid="session-model"]')
      const dBefore = await dModel.inputValue()
      await dModel.selectOption('model-a')
      await dpage.waitForFunction(() =>
        document.querySelector('[data-testid="session-row"]')?.getAttribute('data-model') === 'model-a',
      )
      check(
        'AC-27.2',
        dBefore === 'model-b' && dPatchBody?.model === 'model-a',
        `桌面 行内改模型 ${dBefore}→model-a PATCH body=${JSON.stringify(dPatchBody)}`,
      )
      await dpage.locator('[data-testid="session-search"]').fill('')
      await dpage.waitForFunction(() => document.querySelectorAll('[data-testid="session-row"]').length === 10)
      await dpage.locator('[data-testid="session-page-next"]').click()
      await dpage.waitForFunction(() => document.querySelector('[data-testid="session-page-info"]')?.textContent?.includes('第 2 / 3 页'))
      const dPageInfo = (await dpage.locator('[data-testid="session-page-info"]').textContent()).replace(/\s+/g, ' ')
      check('AC-27.2', dPageInfo.includes('第 2 / 3 页'), `桌面 分页下一页=${dPageInfo}`)
      const dOv = await overflow(dpage)
      check('AC-27.2', dOv.doc <= 0 && dOv.body <= 0, `桌面 @1366 无横向溢出=${JSON.stringify(dOv)}`)
      check(
        'AC-27.2',
        dErrors.length === 0,
        `桌面页面 JS 异常/控制台错误=${dErrors.length}${dErrors.length ? ': ' + dErrors.slice(0, 3).join(' | ') : ''}`,
      )
    } else {
      check('AC-27.2', false, '桌面 /tasks 不可达，筛选/搜索/分页/行内改模型未执行')
    }
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-sessions] 环境/启动失败:', e.message)
  process.exit(2)
})
