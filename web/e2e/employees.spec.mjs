#!/usr/bin/env node
// 39bcf023 TK-07 · 员工管理台真机 e2e（AC-6.1～6.5 + AC-4.3/5.1/5.2 API 面）
//
// 独立 PIEQI_HOME + 端口 3200 跑真实 pieqi 二进制（内嵌 web/dist），
// Playwright 系统 Chrome 双视口 1366×768 / 390×844。
// 隔离纪律：不连 :3000 现场、不读写 ~/.pieqi、不起真实 agent（debug 用不存在引擎名）。
//
// 用法：node web/e2e/employees.spec.mjs   （退出码 0=全 PASS，1=有 FAIL，2=环境失败）

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { launchE2EBrowser } from './lib/isolated-host.mjs'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const PORT = Number(process.env.PIEQI_SERVER_PORT || 3200)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-proj'))
const BASE = `http://127.0.0.1:${PORT}`
const BIN = process.env.PIEQI_BIN || join(ROOT, 'build', 'pieqi.new.exe')

const results = []
function check(ac, ok, detail) {
  results.push({ ac, ok, detail })
  console.log(`[${ac}] ${ok ? 'PASS' : 'FAIL'} ${detail}`)
}

function seed() {
  rmSync(HOME, { recursive: true, force: true })
  mkdirSync(join(HOME, 'bots'), { recursive: true })
  mkdirSync(PROJ, { recursive: true })
  writeFileSync(join(HOME, 'config.yaml'), [
    `server:`,
    `  port: ${PORT}`,
    `api:`,
    `  enabled: true`,
    `  token: ""`,
    `auth:`,
    `  debug_skip_all_auth: true`,
    `sandbox:`,
    `  enabled: false`,
    `channels:`,
    `  lark:`,
    `    enabled: false`,
    `pieqi:`,
    `  enabled: true`,
    `  trace_gate: off`,
    `  use_worktrees: false`,
    ``,
  ].join('\n'))
  const bot = (id, name, over) => ({
    id, channel: 'lark', name, role: 'member', app_id: 'e2e_app',
    sys_prompt: '只答可溯源数字', created_at: '2026-12-23T00:00:00Z',
    exec_config: { agent: 'no-such-agent', model: '', project_path: PROJ, conversation_enabled: true, allowed_users: ['ou_user'], sandbox: false },
    ...over,
  })
  writeFileSync(join(HOME, 'bots', 'index.json'), JSON.stringify([
    bot('e2e-qa', '数据问答 · 小派', { exec_config: { agent: 'no-such-agent', model: '', project_path: PROJ, conversation_enabled: true, allowed_users: ['ou_user'], sandbox: true } }),
    bot('e2e-review', '代码审查 · 审审'),
    bot('e2e-need', '需求助手 · 规划', { app_id: '', sys_prompt: '', exec_config: { agent: '', model: '', project_path: '', conversation_enabled: false, allowed_users: [], sandbox: false } }),
  ]))
}

async function waitHealth(child, getLog) {
  const deadline = Date.now() + 40_000
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`pieqi 提前退出 code=${child.exitCode}：${getLog().slice(-800)}`)
    try {
      const r = await fetch(`${BASE}/api/tasks`)
      if (r.status === 200) return
    } catch { /* 还没起来 */ }
    await new Promise((r) => setTimeout(r, 300))
  }
  throw new Error(`等待 /api/tasks 超时：${getLog().slice(-800)}`)
}

const overflow = (page) => page.evaluate(() => ({
  doc: document.documentElement.scrollWidth - window.innerWidth,
  body: document.body.scrollWidth - window.innerWidth,
}))

async function main() {
  if (!existsSync(BIN)) {
    console.error(`[employees-e2e] 缺少 ${BIN}`)
    process.exit(2)
  }
  seed()
  let log = ''
  const child = spawn(BIN, [], {
    cwd: ROOT,
    env: { ...process.env, PIEQI_HOME: HOME, PIEQI_CONFIG: join(HOME, 'config.yaml'), PIEQI_SERVER_PORT: String(PORT) },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.on('data', (c) => (log += c.toString()))
  child.stderr.on('data', (c) => (log += c.toString()))

  let browser
  try {
    await waitHealth(child, () => log)

    // ---- API 面：AC-4.3 脱敏 / AC-5.2 预览 / AC-4.4 内网回显 ----
    {
      const r = await fetch(`${BASE}/api/bots`)
      const body = await r.json()
      const bots = body.bots ?? []
      const masked = bots.every((b) => !('sys_prompt' in b) && typeof b.has_sys_prompt === 'boolean' && typeof b.sys_prompt_len === 'number')
      const sixKeys = bots.every((b) => ['agent', 'model', 'project_path', 'conversation_enabled', 'allowed_users', 'sandbox'].every((k) => k in b.exec_config))
      check('AC-4.3', r.status === 200 && masked && sixKeys, `GET /api/bots 脱敏=${masked} 六键=${sixKeys}`)
    }
    {
      const r = await fetch(`${BASE}/api/bots/e2e-qa/prompt`)
      const b = await r.json()
      check('AC-4.4', r.status === 200 && b.sys_prompt === '只答可溯源数字', `内网回显 -> ${r.status}`)
    }
    let previewTotal = 0
    {
      const r = await fetch(`${BASE}/api/bots/e2e-qa/prompt-preview`)
      const b = await r.json()
      const sum = (b.blocks ?? []).reduce((s, x) => s + x.chars, 0)
      previewTotal = b.total_chars
      check('AC-5.2', r.status === 200 && b.blocks.length === 5 && sum === b.total_chars, `预览 5 块（含常驻/个人记忆）且字数自洽 total=${b.total_chars}`)
    }

    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => { if (m.type() === 'error') pageErrors.push(m.text()) })
    // 夹具引擎名不存在：模型清单探测按空清单 200 响应，避免无害 400 污染 JS-0。
    await page.route('**/api/agents/no-such-agent/models', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ agent: 'no-such-agent', models: [], modes: [] }) }))

    // ---- AC-6.5 入口 ----
    await page.goto(`${BASE}/settings`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="settings-tab-conn"]').click()
    const entry = page.locator('[data-testid="settings-employees-entry"]')
    check('AC-6.5', await entry.count() === 1, '设置页员工管理台入口存在')
    await entry.click()
    await page.waitForURL('**/employees')
    check('AC-6.5', page.url().endsWith('/employees'), '入口跳转 /employees')
    const sidebarLink = page.locator('[data-testid="sidebar-employees"]')
    check('AC-6.5', await sidebarLink.count() === 1, '侧栏员工入口存在')

    // ---- AC-6.1 列表 ----
    await page.locator('[data-testid="emp-list"]').waitFor()
    const countText = (await page.locator('[data-testid="emp-count"]').textContent()).trim()
    const rowCount = await page.locator('[data-testid="emp-list"] > button').count()
    check('AC-6.1', countText === '3 名' && rowCount === 3, `标题=${countText} 行数=${rowCount}`)
    const pillNums = await page.locator('[data-testid^="emp-filter-"] span').allTextContents()
    check('AC-6.1', JSON.stringify(pillNums.map((s) => s.trim())) === JSON.stringify(['3', '2', '1', '0']), `筛选计数=${pillNums.join('/')}`)
    const banner = await page.locator('[data-testid="emp-need-banner"]').textContent()
    check('AC-6.1', banner.includes('1 名员工待配置'), '待配置横幅数量一致')
    await page.locator('[data-testid="emp-filter-need"]').click()
    check('AC-6.1', await page.locator('[data-testid="emp-list"] > button').count() === 1, '待配置筛选 → 1 行')
    await page.locator('[data-testid="emp-filter-all"]').click()
    await page.locator('input[aria-label="搜索员工名称"]').fill('小派')
    check('AC-6.1', await page.locator('[data-testid="emp-list"] > button').count() === 1, '搜索小派 → 1 行')
    await page.locator('input[aria-label="搜索员工名称"]').fill('')
    let ov = await overflow(page)
    check('AC-6.4', ov.doc <= 0 && ov.body <= 0, `1366 列表横向溢出=${JSON.stringify(ov)}`)

    // ---- AC-6.2 配置 ----
    await page.locator('[data-testid="emp-row-e2e-qa"]').click()
    await page.locator('[data-testid="emp-prompt"]').waitFor()
    await page.waitForFunction(() => document.querySelector('[data-testid="emp-prompt"]')?.value.length > 0)
    const promptLen = await page.locator('[data-testid="emp-prompt"]').inputValue()
    const counter = (await page.locator('[data-testid="emp-prompt-counter"]').textContent()).trim()
    check('AC-6.2', counter.startsWith(`${promptLen.length} /`), `计数器=${counter} 文本长=${promptLen.length}`)
    check('AC-6.2', await page.locator('[data-testid="emp-sandbox"]').getAttribute('aria-checked') === 'true', '沙箱开关回显=true')
    await page.locator('[data-testid="emp-path"]').fill('')
    await page.locator('[data-testid="emp-save"]').click()
    check('AC-6.2', await page.locator('[data-testid="emp-path-err"]').isVisible(), '引擎已配+路径空 → 报错')
    const afterBad = await (await fetch(`${BASE}/api/bots`)).json()
    check('AC-6.2', afterBad.bots.find((b) => b.id === 'e2e-qa').exec_config.project_path === PROJ, '非法保存不落盘')
    await page.locator('[data-testid="emp-path"]').fill(PROJ)
    await page.locator('[data-testid="emp-save"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('配置已保存'))
    check('AC-6.2', true, '合法保存 → 成功提示')
    ov = await overflow(page)
    check('AC-6.4', ov.doc <= 0 && ov.body <= 0, `1366 配置横向溢出=${JSON.stringify(ov)}`)

    // ---- AC-6.3 对话（原调试 tab 统一为「对话」；上下文检查器仍展示注入 prompt 块） ----
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    await page.locator('[data-testid="open-context-btn"]').click()
    await page.locator('[data-testid="emp-context-block"]').first().waitFor()
    const blockCount = await page.locator('[data-testid="emp-context-block"]').count()
    const ctxText = (await page.locator('[data-testid="emp-context"]').textContent()).replace(/\s+/g, ' ')
    const ctxApi = await (await fetch(`${BASE}/api/bots/e2e-qa/context`)).json()
    const ctxTotal = ctxApi?.prompt?.total_chars ?? ctxApi?.total_chars ?? 0
    check('AC-6.3', blockCount === 5 && ctxTotal > 0 && ctxText.includes(`${ctxTotal} 字`), `上下文 prompt 块=${blockCount} 总字与API一致=${ctxText.slice(0, 80)} (api=${ctxTotal})`)
    await page.keyboard.press('Escape')
    const flatTasks = (b) => (b.projects ?? []).flatMap((p) => p.tasks ?? [])
    const flatTaskCount = (b) => flatTasks(b).length
    const beforeEmptyChat = flatTaskCount(await (await fetch(`${BASE}/api/tasks`)).json())
    await page.locator('#chatSend').click()
    await page.locator('[data-testid="chat-input-err"]').waitFor()
    const emptyChatMsg = (await page.locator('[data-testid="chat-input-err"]').textContent()).trim()
    check('AC-6.3', emptyChatMsg.includes('不能为空') && flatTaskCount(await (await fetch(`${BASE}/api/tasks`)).json()) === beforeEmptyChat, `空消息不建任务=${emptyChatMsg}`)
    const idsBefore = new Set(flatTasks(await (await fetch(`${BASE}/api/tasks`)).json()).map((t) => t.id))
    // 真实入口：Web 对话与飞书同走 bot_flow（OriginChannel=web），不再有 debug 入口/来源标记。
    const chatRes = await fetch(`${BASE}/api/bots/e2e-qa/chat`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ message: '我的自选股有哪些？' }),
    })
    const chatBody = await chatRes.json()
    const chatTaskId = chatBody?.task?.id
    check('AC-22.1', chatRes.status === 201 && !!chatTaskId, `Web 对话入口建任务 status=${chatRes.status} task=${chatTaskId} code=${chatBody?.code}`)
    const tasksBodyAfter = await (await fetch(`${BASE}/api/tasks`)).json()
    const tasksAfter = flatTasks(tasksBodyAfter)
    const newTask = tasksAfter.find((t) => t.id === chatTaskId)
    const full = newTask ? await (await fetch(`${BASE}/api/tasks/${newTask.id}`)).json() : null
    const webTask = full?.task ?? full
    check('AC-8.1', !!webTask && webTask.origin_channel === 'web' && webTask.origin_bot_id === 'e2e-qa' && webTask.origin_channel !== 'debug', `真实入口任务 origin=${webTask?.origin_channel}/${webTask?.origin_bot_id} keys=${Object.keys(tasksBodyAfter).join(',')} before=${idsBefore.size} after=${tasksAfter.length} new=${newTask?.id}`)
    const legacyDebug = await fetch(`${BASE}/api/bots/e2e-qa/debug`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ message: '我的自选股有哪些？' }),
    })
    const legacyBody = await legacyDebug.json()
    check('AC-8.1', legacyDebug.status === 410 && legacyBody.code === 'debug_deprecated', `旧 debug 入口已废弃 status=${legacyDebug.status} code=${legacyBody.code}`)
    if (chatTaskId) {
      // no-such-agent 是隔离夹具（不起真实 agent）；模型下拉查询按空清单 200 响应，避免无害 400 污染 JS-0。
      await page.route('**/api/agents/no-such-agent/models', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ agent: 'no-such-agent', models: [], modes: [] }) }))
      await page.goto(`${BASE}/sessions/${chatTaskId}`, { waitUntil: 'networkidle' })
    }
    check('AC-6.3', page.url().includes('/sessions/'), '打开会话页跳转 /sessions/:id')
    await page.goto(`${BASE}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-row-e2e-qa"]').click()
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()

    // ---- AC-6.4 移动 390×844 ----
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(`${BASE}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-list"]').waitFor()
    ov = await overflow(page)
    check('AC-6.4', ov.doc <= 0 && ov.body <= 0, `390 列表横向溢出=${JSON.stringify(ov)}`)
    const sidebarVisible = await page.locator('[data-testid="sidebar-employees"]').isVisible()
    check('AC-6.4', !sidebarVisible, '390 侧栏收起')
    const newBox = await page.locator('[data-testid="emp-new"]').boundingBox()
    check('AC-6.4', !!newBox && newBox.x >= 0 && newBox.x + newBox.width <= 390, '390 主操作完整可见')
    await page.locator('[data-testid="emp-row-e2e-qa"]').click()
    await page.locator('[data-testid="emp-prompt"]').waitFor()
    const cols = await page.evaluate(() => {
      const el = document.querySelector('[data-testid="emp-prompt"]').closest('.grid')
      return getComputedStyle(el).gridTemplateColumns.split(' ').length
    })
    check('AC-6.4', cols === 1, `390 配置单列=${cols}`)
    ov = await overflow(page)
    check('AC-6.4', ov.doc <= 0 && ov.body <= 0, `390 配置横向溢出=${JSON.stringify(ov)}`)
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    const sendBox = await page.locator('#chatSend').boundingBox()
    check('AC-6.4', !!sendBox && sendBox.x + sendBox.width <= 390, '390 发送按钮在视口内')
    ov = await overflow(page)
    check('AC-6.4', ov.doc <= 0 && ov.body <= 0, `390 调试横向溢出=${JSON.stringify(ov)}`)

    check('JS-0', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
  } finally {
    if (browser) await browser.close()
    child.kill()
  }

  const failed = results.filter((r) => !r.ok)
  console.log(`\n${failed.length ? '✗ ' + failed.length + ' 条 FAIL' : '✓ 全部 PASS'}（${results.length} 条断言）`)
  process.exit(failed.length ? 1 : 0)
}

main().catch((e) => {
  console.error('[employees-e2e] 环境/启动失败:', e.message)
  process.exit(2)
})