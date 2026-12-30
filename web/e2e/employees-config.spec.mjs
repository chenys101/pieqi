#!/usr/bin/env node
// 员工 P1-C / TK-12 · 配置草稿原子性真机 e2e（AC-4.1 / AC-4.2 / AC-4.4）
//
// 隔离纪律：独立 PIEQI_HOME + 端口 3210 跑真实 pieqi 二进制（内嵌 web/dist），
// 不连 :3000 现场、不读写 ~/.pieqi、不起真实 agent（夹具引擎名不存在）。
// 用法：node web/e2e/employees-config.spec.mjs  （0=PASS，1=FAIL，2=环境失败）

import { join, resolve } from 'node:path'
import { chromium } from '@playwright/test'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  startServer,
  overflow,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3210)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-config-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-config-proj'))
const BOT = 'e2e-cfg'
const PROMPT_SAVED = '只答可溯源数字'

const { check, finish } = makeChecker('[config] ')

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, '配置草稿 · 小派', { sys_prompt: PROMPT_SAVED, exec_config: { sandbox: true } })],
  })
  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // ---- API 面：服务端同样拒绝超长 / 非法输入且不落盘 ----
    const longPrompt = '字'.repeat(2001)
    let r = await fetch(`${base}/api/bots/${BOT}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sys_prompt: longPrompt }),
    })
    check('AC-4.4', r.status === 400, `API 超长提示词拒绝 status=${r.status}`)
    let promptEcho = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check('AC-4.4', promptEcho.sys_prompt === PROMPT_SAVED, '超长提示词未落盘')

    const cur = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    r = await fetch(`${base}/api/bots/${BOT}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        exec_config: { ...cur.exec_config, project_path: 'relative/project' },
      }),
    })
    check('AC-4.4', r.status === 400, `API 非法项目路径拒绝 status=${r.status}`)
    const afterBadPath = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    check('AC-4.4', afterBadPath.exec_config.project_path === PROJ, '非法路径未落盘')

    // 建一个 MCP 服务，供「MCP 绑定走草稿」验证（初始未绑定）。
    const mcpRes = await fetch(`${base}/api/mcp-servers`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: 'sta-stocks',
        transport: 'stdio',
        command: 'sta-mcp',
        enabled: true,
        readonly_tools: ['query_holdings'],
        tools: [
          { name: 'query_holdings', description: '查询持仓', readonly: true },
          { name: 'write_file', description: '写文件', readonly: false },
        ],
      }),
    })
    const mcpBody = await mcpRes.json()
    const mcpId = mcpBody?.server?.id
    check('AC-4.1', mcpRes.status === 200 && !!mcpId, `创建 MCP 夹具 status=${mcpRes.status} id=${mcpId}`)

    browser = await chromium.launch({ channel: 'chrome', headless: true })
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })

    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.waitForFunction(() => document.querySelector('[data-testid="emp-prompt"]')?.value.length > 0)
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="role-template"] option').length >= 4,
    )
    await page.locator('[data-testid="mcp-bindings"] input[type="checkbox"]').waitFor()

    const promptEl = page.locator('[data-testid="emp-prompt"]')
    const sandboxEl = page.locator('[data-testid="emp-sandbox"]')
    const mcpBox = page.locator('[data-testid="mcp-bindings"] input[type="checkbox"]').first()

    // ---- AC-4.1 草稿：只改草稿、显示未保存态、未保存前不落盘 ----
    check('AC-4.1', (await promptEl.inputValue()) === PROMPT_SAVED, '初始提示词来自已保存配置')
    check('AC-4.1', (await sandboxEl.getAttribute('aria-checked')) === 'true', '初始沙箱=开')
    check('AC-4.1', !(await mcpBox.isChecked()), '初始 MCP 绑定=未勾选')

    await sandboxEl.click()
    await promptEl.fill('草稿里的新提示词')
    await page.locator('input[aria-label="添加白名单 open_id"]').fill('ou_draft')
    await page.locator('input[aria-label="添加白名单 open_id"]').press('Enter')
    await mcpBox.check()

    const hint = (await page.locator('[data-testid="emp-save-hint"]').textContent()).trim()
    const draftState = await page.locator('[data-testid="emp-config-draft"]').getAttribute('data-dirty')
    check('AC-4.1', hint.includes('有未保存的修改') && draftState === 'true', `未保存态 hint=${hint} dirty=${draftState}`)
    check('AC-4.1', (await sandboxEl.getAttribute('aria-checked')) === 'false', '草稿沙箱=关')

    const beforeSave = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    const beforePrompt = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check(
      'AC-4.1',
      beforeSave.exec_config.sandbox === true &&
        JSON.stringify(beforeSave.exec_config.allowed_users) === JSON.stringify(['ou_user']) &&
        (beforeSave.exec_config.mcp_servers ?? []).length === 0 &&
        beforePrompt.sys_prompt === PROMPT_SAVED,
      `未保存前服务端不变 sandbox=${beforeSave.exec_config.sandbox} users=${beforeSave.exec_config.allowed_users.join('/')} mcp=${(beforeSave.exec_config.mcp_servers ?? []).length}`,
    )

    // ---- AC-4.2 取消回滚：沙箱 / 白名单 / MCP / 提示词全部还原 + 反馈 ----
    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('已还原为已保存配置'))
    const cancelHint = (await page.locator('[data-testid="emp-save-hint"]').textContent()).trim()
    check('AC-4.2', cancelHint.includes('已还原为已保存配置'), `取消反馈=${cancelHint}`)
    check('AC-4.2', (await sandboxEl.getAttribute('aria-checked')) === 'true', '取消后沙箱回滚=开')
    check('AC-4.2', (await promptEl.inputValue()) === PROMPT_SAVED, '取消后提示词回滚为已保存')
    check('AC-4.2', !(await mcpBox.isChecked()), '取消后 MCP 绑定回滚为未勾选')
    const wlText = (await page.locator('[data-testid="emp-wl"]').textContent()).replace(/\s+/g, ' ')
    check('AC-4.2', wlText.includes('ou_user') && !wlText.includes('ou_draft'), `取消后白名单回滚=${wlText}`)
    const afterCancel = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    check(
      'AC-4.2',
      afterCancel.exec_config.sandbox === true &&
        JSON.stringify(afterCancel.exec_config.allowed_users) === JSON.stringify(['ou_user']),
      '取消后服务端仍为已保存配置',
    )

    // ---- 超长 / 非法拒绝（前端拦截，不发请求、不落盘） ----
    await promptEl.fill('字'.repeat(2001))
    await page.locator('[data-testid="emp-save"]').click()
    await page.locator('[data-testid="emp-prompt-err"]').waitFor()
    const overErr = (await page.locator('[data-testid="emp-save-err"]').textContent()).trim()
    const afterOver = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check('AC-4.4', overErr.includes('超长') && afterOver.sys_prompt === PROMPT_SAVED, `超长拒绝反馈=${overErr}`)

    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.locator('[data-testid="emp-path"]').fill('')
    await page.locator('[data-testid="emp-save"]').click()
    await page.locator('[data-testid="emp-path-err"]').waitFor()
    const afterEmptyPath = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    check('AC-4.4', afterEmptyPath.exec_config.project_path === PROJ, '空路径拒绝且不落盘')

    // ---- 保存生效并回显 ----
    await page.locator('[data-testid="emp-path"]').fill(PROJ)
    await sandboxEl.click()
    await promptEl.fill('保存后的提示词')
    await page.locator('input[aria-label="添加白名单 open_id"]').fill('ou_saved')
    await page.locator('input[aria-label="添加白名单 open_id"]').press('Enter')
    await mcpBox.check()
    await page.locator('[data-testid="emp-save"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('配置已保存'))
    await page.waitForFunction(
      () => document.querySelector('[data-testid="emp-config-draft"]')?.dataset.dirty === 'false',
    )

    const afterSave = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    const savedPrompt = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check(
      'AC-4.4',
      afterSave.exec_config.sandbox === false &&
        afterSave.exec_config.allowed_users.includes('ou_saved') &&
        (afterSave.exec_config.mcp_servers ?? []).includes(mcpId) &&
        savedPrompt.sys_prompt === '保存后的提示词',
      `保存落盘 sandbox=${afterSave.exec_config.sandbox} users=${afterSave.exec_config.allowed_users.join('/')} mcp=${(afterSave.exec_config.mcp_servers ?? []).join('/')}`,
    )
    const savedHint = (await page.locator('[data-testid="emp-save-hint"]').textContent()).trim()
    const savedDirty = await page.locator('[data-testid="emp-config-draft"]').getAttribute('data-dirty')
    check('AC-4.4', savedDirty === 'false' && savedHint.includes('配置已保存'), `保存后无未保存态=${savedHint} dirty=${savedDirty}`)

    // 刷新后回显（保存生效）
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="emp-prompt"]')?.value === '保存后的提示词',
    )
    check(
      'AC-4.4',
      (await sandboxEl.getAttribute('aria-checked')) === 'false' &&
        (await page.locator('[data-testid="emp-wl"]').textContent()).includes('ou_saved') &&
        (await page.locator('[data-testid="mcp-bindings"] input[type="checkbox"]').first().isChecked()),
      '刷新后回显保存配置（提示词 / 沙箱 / 白名单 / MCP）',
    )

    const ov = await overflow(page)
    check('AC-4.1', ov.doc <= 0 && ov.body <= 0, `1366 配置页无横向溢出=${JSON.stringify(ov)}`)
    check('AC-4.1', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-config] 环境/启动失败:', e.message)
  process.exit(2)
})
