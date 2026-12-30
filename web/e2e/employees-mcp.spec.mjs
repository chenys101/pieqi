#!/usr/bin/env node
// 员工 P1-B · MCP 前端真机 e2e（AC-18.1～18.4 / T-B8 / T-C1）
//
// 覆盖：员工配置「工具（MCP）」绑定草稿/取消回滚/保存回显、只读白名单只读展示、
// 写工具不可勾为只读、空态 mcp-empty 与无控制台错误；设置页 4 tab / 7 组保留、
// MCP 注册表 CRUD / 启停 / 测试连接 / 删除二次确认。
// 隔离纪律：独立 PIEQI_HOME + 端口 3216 跑真实 pieqi 二进制。
// 用法：node web/e2e/employees-mcp.spec.mjs

import { join, resolve } from 'node:path'
import { launchE2EBrowser } from './lib/isolated-host.mjs'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  startServer,
  overflow,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3216)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-mcp-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-mcp-proj'))
const BOT = 'e2e-mcp'
const PROMPT_SAVED = '只答可溯源数字'

const { check, finish } = makeChecker('[mcp] ')

async function apiBot(base) {
  const res = await fetch(`${base}/api/bots`)
  return (await res.json()).bots.find((b) => b.id === BOT)
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, 'MCP 验收 · 小派', { sys_prompt: PROMPT_SAVED })],
  })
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

    // ---------- AC-18.2 无 MCP server：空态 + 引导 + 无控制台错误 ----------
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    const emptyEl = page.locator('[data-testid="mcp-empty"]')
    await emptyEl.waitFor()
    const emptyText = (await emptyEl.textContent()).replace(/\s+/g, ' ')
    const bindingsWhenEmpty = await page.locator('[data-testid="mcp-bindings"]').count()
    check(
      'AC-18.2',
      bindingsWhenEmpty === 0 && emptyText.includes('尚未注册 MCP 服务') && emptyText.includes('设置'),
      `空态展示且无绑定列表：${emptyText.slice(0, 80)}`,
    )
    check(
      'AC-18.2',
      pageErrors.length === 0,
      `空态页面无控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 2).join(' | ') : ''}`,
    )

    // ---------- 夹具：注册 2 个 MCP server（含只读 / 写工具） ----------
    const mk = async (body) => {
      const r = await fetch(`${base}/api/mcp-servers`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      return { status: r.status, body: await r.json() }
    }
    const srvA = await mk({
      name: 'sta-stocks',
      transport: 'stdio',
      command: 'sta-mcp',
      args: ['--stdio'],
      env: { API_TOKEN: 'secret-1', PLAIN: 'v' },
      enabled: true,
      readonly_tools: ['query_holdings'],
      tools: [
        { name: 'query_holdings', description: '查询持仓', readonly: true },
        { name: 'get_quote', description: '查询行情', readonly: true },
        { name: 'write_file', description: '写文件', readonly: false },
      ],
    })
    const idA = srvA.body?.server?.id
    const srvB = await mk({
      name: 'files-ops',
      transport: 'stdio',
      command: 'files-mcp',
      enabled: true,
      readonly_tools: [],
      tools: [{ name: 'delete_file', description: '删文件', readonly: false }],
    })
    const idB = srvB.body?.server?.id
    check('AC-18.1', srvA.status === 200 && srvB.status === 200 && !!idA && !!idB, `夹具 MCP 创建 id=${idA}/${idB}`)

    // ---------- AC-18.1 员工配置：只读展示 / 写工具不可勾只读 / 草稿 / 回滚 / 保存回显 ----------
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.locator('[data-testid="mcp-bindings"]').waitFor()

    const rowA = page.locator(`[data-testid="mcp-bindings"] [data-server-id="${idA}"]`)
    const rowB = page.locator(`[data-testid="mcp-bindings"] [data-server-id="${idB}"]`)
    await rowA.waitFor()
    await rowB.waitFor()
    const bindA = rowA.locator('[data-testid="mcp-bind"]')
    const bindB = rowB.locator('[data-testid="mcp-bind"]')

    const roTools = await rowA.locator('[data-testid="mcp-readonly-tool"]').allTextContents()
    const roBoxes = rowA.locator('[data-testid="mcp-readonly-tool"] input[type="checkbox"]')
    const roChecked = await roBoxes.evaluateAll((els) => els.every((e) => e.checked && e.disabled))
    check(
      'AC-18.1',
      roTools.length === 2 &&
        roTools.join(' ').includes('query_holdings') &&
        roTools.join(' ').includes('get_quote') &&
        roChecked &&
        (await roBoxes.count()) === 2,
      `只读白名单只读展示：${roTools.map((s) => s.replace(/\s+/g, ' ').trim()).join(' / ')}`,
    )

    const writeRow = rowA.locator('[data-testid="mcp-write-tool"][data-tool="write_file"]')
    const writeBox = writeRow.locator('input[type="checkbox"]')
    const writeAttr = await writeBox.evaluate((e) => ({
      checked: e.checked,
      disabled: e.disabled,
      readOnly: e.readOnly,
    }))
    // 尝试点击写工具 checkbox：不应变成只读勾选态
    await writeBox.click({ force: true }).catch(() => {})
    const writeAfterClick = await writeBox.evaluate((e) => ({ checked: e.checked, disabled: e.disabled }))
    check(
      'AC-18.1',
      (await writeRow.count()) === 1 &&
        writeAttr.checked === false &&
        writeAttr.disabled === true &&
        writeAfterClick.checked === false &&
        writeAfterClick.disabled === true,
      `写工具不可勾为只读：${JSON.stringify(writeAfterClick)}`,
    )

    // 绑定只改草稿，不落盘
    check('AC-18.1', !(await bindA.isChecked()) && !(await bindB.isChecked()), '初始绑定均未勾选')
    await bindA.check()
    const dirtyAttr = await page.locator('[data-testid="emp-config-draft"]').getAttribute('data-dirty')
    const beforeSave = await apiBot(base)
    check(
      'AC-18.1',
      dirtyAttr === 'true' && (beforeSave.exec_config.mcp_servers ?? []).length === 0,
      `绑定只入草稿 dirty=${dirtyAttr} serverMcp=${(beforeSave.exec_config.mcp_servers ?? []).length}`,
    )

    // 取消回滚
    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('已还原为已保存配置'))
    check(
      'AC-18.1',
      !(await bindA.isChecked()) &&
        (await page.locator('[data-testid="emp-config-draft"]').getAttribute('data-dirty')) === 'false',
      '取消后绑定回滚为未勾选',
    )

    // 重新勾选并保存 → 落盘 + 回显
    await bindA.check()
    await bindB.check()
    await page.locator('[data-testid="emp-save"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('配置已保存'))
    await page.waitForFunction(
      () => document.querySelector('[data-testid="emp-config-draft"]')?.dataset.dirty === 'false',
    )
    const afterSave = await apiBot(base)
    check(
      'AC-18.1',
      (afterSave.exec_config.mcp_servers ?? []).includes(idA) &&
        (afterSave.exec_config.mcp_servers ?? []).includes(idB),
      `保存落盘 mcp=${(afterSave.exec_config.mcp_servers ?? []).join('/')}`,
    )

    // 刷新后回显
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.locator('[data-testid="mcp-bindings"]').waitFor()
    check(
      'AC-18.1',
      (await page.locator(`[data-testid="mcp-bindings"] [data-server-id="${idA}"] [data-testid="mcp-bind"]`).isChecked()) &&
        (await page.locator(`[data-testid="mcp-bindings"] [data-server-id="${idB}"] [data-testid="mcp-bind"]`).isChecked()),
      '刷新后绑定回显已保存状态',
    )

    // 取消绑定并保存生效
    const bindA2 = page.locator(`[data-testid="mcp-bindings"] [data-server-id="${idA}"] [data-testid="mcp-bind"]`)
    await bindA2.uncheck()
    await page.locator('[data-testid="emp-save"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="emp-config-draft"]')?.dataset.dirty === 'false',
    )
    const afterUnbind = await apiBot(base)
    check(
      'AC-18.1',
      !(afterUnbind.exec_config.mcp_servers ?? []).includes(idA) &&
        (afterUnbind.exec_config.mcp_servers ?? []).includes(idB),
      `取消绑定保存生效 mcp=${(afterUnbind.exec_config.mcp_servers ?? []).join('/')}`,
    )

    // 非法拒绝且不落盘：空项目路径（引擎已配置）+ 超长提示词
    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.locator('[data-testid="emp-path"]').fill('')
    await page.locator('[data-testid="emp-save"]').click()
    await page.locator('[data-testid="emp-path-err"]').waitFor()
    const afterBadPath = await apiBot(base)
    check(
      'AC-18.1',
      afterBadPath.exec_config.project_path === PROJ &&
        JSON.stringify(afterBadPath.exec_config.mcp_servers ?? []) === JSON.stringify(afterUnbind.exec_config.mcp_servers ?? []),
      `非法空路径拒绝且不落盘 path=${afterBadPath.exec_config.project_path}`,
    )

    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.locator('[data-testid="emp-prompt"]').fill('字'.repeat(2001))
    await page.locator('[data-testid="emp-save"]').click()
    await page.locator('[data-testid="emp-prompt-err"]').waitFor()
    const afterOver = await apiBot(base)
    const promptAfter = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check(
      'AC-18.4',
      promptAfter.sys_prompt === PROMPT_SAVED &&
        JSON.stringify(afterOver.exec_config.mcp_servers ?? []) === JSON.stringify(afterUnbind.exec_config.mcp_servers ?? []),
      `超长提示词拒绝且不落盘 mcp=${(afterOver.exec_config.mcp_servers ?? []).join('/')}`,
    )
    await page.locator('[data-testid="emp-config-cancel"]').click()

    // ---------- AC-18.3 设置页：4 tab / 原 5 组 + 新 2 组 = 7 组 / MCP 注册表 CRUD·启停·测试·删除确认 ----------
    await page.goto(`${base}/settings`, { waitUntil: 'networkidle' })
    const tabButtons = page.locator('[role="tab"]')
    const tabLabels = (await tabButtons.allTextContents()).map((s) => s.trim())
    check(
      'AC-18.3',
      (await tabButtons.count()) === 4 &&
        JSON.stringify(tabLabels) ===
          JSON.stringify(['审批与自动化', '流程包', '连接与账号', '外观与对话']),
      `设置页 4 tab=${tabLabels.join('/')}`,
    )
    const groupTitles = []
    for (const key of ['auto', 'flow', 'conn', 'pref']) {
      await page.locator(`[data-testid="settings-tab-${key}"]`).click()
      const titles = (await page.locator('main h3, h3').allTextContents()).map((s) => s.trim())
      groupTitles.push(...titles)
    }
    const expectedGroups = ['审批与自动化', '流程包', '连接与账号', 'MCP 服务', '对话偏好', '外观与偏好', '数据与关于']
    check(
      'AC-18.3',
      expectedGroups.every((g) => groupTitles.includes(g)) && new Set(groupTitles).size >= 7,
      `7 组全保留=${expectedGroups.filter((g) => groupTitles.includes(g)).join('/')}`,
    )

    // 回到连接与账号 tab（含 MCP 服务）
    await page.locator('[data-testid="settings-tab-conn"]').click()
    const existingRow = page.locator(`[data-testid="mcp-server-row"][data-id="${idA}"]`)
    await existingRow.waitFor()

    // 新增 MCP（stdio）
    await page.locator('[data-testid="mcp-add"]').click()
    await page.locator('[data-testid="mcp-form"]').waitFor()
    await page.locator('[data-testid="mcp-name"]').fill('ui-mcp')
    await page.locator('[data-testid="mcp-command"]').fill('e2e-mcp-missing-bin')
    await page.locator('[data-testid="mcp-args"]').fill('--stdio\n--flag=1')
    await page.locator('[data-testid="mcp-env"]').fill('API_TOKEN=secret-ui\nPLAIN=val')
    await page.locator('[data-testid="mcp-readonly-tools"]').fill('query_holdings, get_quote')
    await page.locator('[data-testid="mcp-save"]').click()
    await page.locator('[data-testid="mcp-form"]').waitFor({ state: 'hidden' })
    await page.waitForFunction(() =>
      Array.from(document.querySelectorAll('[data-testid="mcp-server-row"]')).some((el) =>
        el.textContent.includes('ui-mcp'),
      ),
    )
    const listAfterCreate = await (await fetch(`${base}/api/mcp-servers`)).json()
    const created = (listAfterCreate.servers ?? []).find((s) => s.name === 'ui-mcp')
    check(
      'AC-18.3',
      !!created &&
        created.transport === 'stdio' &&
        created.command === 'e2e-mcp-missing-bin' &&
        JSON.stringify(created.args) === JSON.stringify(['--stdio', '--flag=1']) &&
        created.enabled === true &&
        created.env?.API_TOKEN === '******' &&
        created.env?.PLAIN === 'val' &&
        (created.readonly_tools ?? []).includes('query_holdings') &&
        (created.readonly_tools ?? []).includes('get_quote'),
      `新增 MCP 落盘且 secret 脱敏 id=${created?.id} env=${JSON.stringify(created?.env)}`,
    )
    const uiId = created?.id
    const uiRow = page.locator(`[data-testid="mcp-server-row"][data-id="${uiId}"]`)

    // 编辑 MCP（改名，保留脱敏占位不破坏 secret）
    await uiRow.locator('[data-testid="mcp-edit"]').click()
    await page.locator('[data-testid="mcp-form"]').waitFor()
    const envShown = await page.locator('[data-testid="mcp-env"]').inputValue()
    await page.locator('[data-testid="mcp-name"]').fill('ui-mcp-edited')
    await page.locator('[data-testid="mcp-save"]').click()
    await page.locator('[data-testid="mcp-form"]').waitFor({ state: 'hidden' })
    await page.waitForFunction(
      (id) =>
        document.querySelector(`[data-testid="mcp-server-row"][data-id="${id}"]`)?.textContent.includes('ui-mcp-edited'),
      uiId,
    )
    const listAfterEdit = await (await fetch(`${base}/api/mcp-servers`)).json()
    const edited = (listAfterEdit.servers ?? []).find((s) => s.id === uiId)
    check(
      'AC-18.3',
      !!edited &&
        edited.name === 'ui-mcp-edited' &&
        edited.env?.API_TOKEN === '******' &&
        envShown.includes('API_TOKEN=******') &&
        edited.readonly_tools?.includes('get_quote'),
      `编辑 MCP 落盘且 secret 保持脱敏=${edited?.name} token=${edited?.env?.API_TOKEN}`,
    )

    // 启停切换
    const uiRowEdited = page.locator(`[data-testid="mcp-server-row"][data-id="${uiId}"]`)
    await uiRowEdited.locator('[data-testid="mcp-toggle"]').click()
    await page.waitForFunction(
      (id) => document.querySelector(`[data-testid="mcp-server-row"][data-id="${id}"]`)?.dataset.enabled === 'false',
      uiId,
    )
    const afterDisable = (await (await fetch(`${base}/api/mcp-servers`)).json()).servers.find((s) => s.id === uiId)
    await uiRowEdited.locator('[data-testid="mcp-toggle"]').click()
    await page.waitForFunction(
      (id) => document.querySelector(`[data-testid="mcp-server-row"][data-id="${id}"]`)?.dataset.enabled === 'true',
      uiId,
    )
    const afterEnable = (await (await fetch(`${base}/api/mcp-servers`)).json()).servers.find((s) => s.id === uiId)
    check(
      'AC-18.3',
      afterDisable?.enabled === false && afterEnable?.enabled === true,
      `启停切换落盘 disabled=${afterDisable?.enabled} enabled=${afterEnable?.enabled}`,
    )

    // 测试连接：失败也有可读错误（缺命令）
    await uiRowEdited.locator('[data-testid="mcp-test"]').click()
    await uiRowEdited.locator('[data-testid="mcp-test-result"]').waitFor()
    const testText = (await uiRowEdited.locator('[data-testid="mcp-test-result"]').textContent()).replace(/\s+/g, ' ').trim()
    check(
      'AC-18.3',
      testText.includes('连接失败') && testText.length > 6,
      `测试连接可读结果=${testText.slice(0, 100)}`,
    )

    // 删除二次确认：取消不删、确认删除
    await uiRowEdited.locator('[data-testid="mcp-delete"]').click()
    const dialog = page.locator('[data-testid="confirm-dialog"]')
    await dialog.waitFor()
    const dialogText = (await dialog.innerText()).replace(/\s+/g, ' ')
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    const afterCancelDel = await (await fetch(`${base}/api/mcp-servers`)).json()
    check(
      'AC-18.3',
      dialogText.includes('删除 MCP 服务') &&
        dialogText.includes('ui-mcp-edited') &&
        dialogText.includes('关联绑定自动解除') &&
        (afterCancelDel.servers ?? []).some((s) => s.id === uiId) &&
        (await uiRowEdited.count()) === 1,
      `删除确认取消不删：${dialogText.slice(0, 120)}`,
    )
    await uiRowEdited.locator('[data-testid="mcp-delete"]').click()
    await dialog.waitFor()
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.waitForFunction(
      (id) => !document.querySelector(`[data-testid="mcp-server-row"][data-id="${id}"]`),
      uiId,
    )
    const afterDel = await (await fetch(`${base}/api/mcp-servers`)).json()
    check('AC-18.3', !(afterDel.servers ?? []).some((s) => s.id === uiId), '删除确认后注册表移除')

    // ---------- 统一选择器 + 横向溢出 + 无控制台错误 ----------
    check(
      'AC-18.4',
      (await page.locator('[data-testid="mcp-servers"]').count()) === 1 &&
        (await page.locator('[data-testid="mcp-bindings"]').count()) === 0,
      'MCP 选择器统一：设置页 mcp-servers / 员工页 mcp-bindings 不混用',
    )
    const ovSettings = await overflow(page)
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    const ovConfig = await overflow(page)
    check(
      'AC-18.3',
      ovSettings.doc <= 0 && ovSettings.body <= 0 && ovConfig.doc <= 0 && ovConfig.body <= 0,
      `1366 无横向溢出 settings=${JSON.stringify(ovSettings)} config=${JSON.stringify(ovConfig)}`,
    )
    check(
      'AC-18.2',
      pageErrors.length === 0,
      `全程无 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`,
    )
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-mcp] 环境/启动失败:', e.message)
  process.exit(2)
})
