#!/usr/bin/env node
// 员工 P1-D / TK-21 · 仪表盘异常告警区块与确认流程真机 e2e
// 覆盖：AC-25.2（区块有异常才出现/无异常隐藏、只列卡死/孤儿、保留待审批与本周概览、
// 不新建独立实时页/侧栏不挂告警）、AC-25.5 / AC-25.6（顶部批量处置影响清单 +
// cfm-ok/cfm-cancel；卡死默认软停保留禁用态、孤儿回收；取消不变；
// 强停/回收/批量处置/删除 MCP 四类危险操作确认与取消分支）。
//
// 隔离纪律：独立 PIEQI_HOME + 端口 3213 跑真实 pieqi 二进制；异常任务接口用
// 状态化 route 夹具（真实后端启动会把 running 任务归为 failed，无法从 DB 夹具
// 构造运行态），MCP 删除走真实后端验证删除与解绑。
// 用法：node web/e2e/employees-abnormal.spec.mjs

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

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3213)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-abnormal-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-abnormal-proj'))
const BOT = 'e2e-abs'

const { check, finish } = makeChecker('[abnormal] ')

function stuck(id, quiet = 42) {
  return {
    id,
    task_id: id,
    kind: 'stuck',
    kind_label: '卡死',
    reason: 'stalled',
    reasons: ['stalled'],
    status: 'running',
    task_status: 'running',
    quiet_minutes: quiet,
    soft_stop_requested: false,
    disabled: false,
    default_action: 'soft_stop',
  }
}

function orphan(id) {
  return {
    id,
    task_id: id,
    kind: 'orphan',
    kind_label: '孤儿',
    reason: 'no_active_adapter',
    reasons: ['no_active_adapter', 'no_active_turn'],
    status: 'running',
    task_status: 'running',
    soft_stop_requested: false,
    disabled: false,
    default_action: 'recycle',
  }
}

function normal(id) {
  return {
    id,
    task_id: id,
    kind: 'normal',
    kind_label: '正常',
    status: 'running',
    task_status: 'running',
  }
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, '异常告警 · 小派')],
  })

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // MCP 夹具：真实后端创建并绑定到员工，供「删除 MCP」确认/取消分支验证解绑。
    const mcpRes = await fetch(`${base}/api/mcp-servers`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: 'e2e-abnormal-mcp',
        transport: 'stdio',
        command: 'no-such-mcp',
        enabled: true,
      }),
    })
    const mcpBody = await mcpRes.json()
    const mcpId = mcpBody?.server?.id
    check('AC-25.6', mcpRes.status === 200 && !!mcpId, `MCP 夹具创建 status=${mcpRes.status} id=${mcpId}`)

    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })

    // 状态化异常任务夹具（GET 列表 / 行内动作 / 批量处置）。
    let abnormalList = []
    const abnormalRequests = []
    await page.route(/\/api\/abnormal-tasks/, async (route) => {
      const req = route.request()
      const url = new URL(req.url())
      const path = url.pathname
      const method = req.method()
      let body = null
      try {
        body = req.postDataJSON()
      } catch {
        body = null
      }
      abnormalRequests.push({ method, path, body })
      const reply = (payload, status = 200) =>
        route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(payload) })

      if (method === 'GET' && /\/api\/abnormal-tasks\/?$/.test(path)) {
        return reply({ abnormal_tasks: abnormalList, items: abnormalList, total: abnormalList.length })
      }
      const single = /\/api\/abnormal-tasks\/([^/]+)\/(soft-stop|hard-stop|recycle)$/.exec(path)
      if (method === 'POST' && single) {
        const id = decodeURIComponent(single[1])
        const act = single[2]
        if (act === 'soft-stop') {
          abnormalList = abnormalList.map((x) =>
            x.id === id
              ? { ...x, status: 'soft_stop_requested', soft_stop_requested: true, disabled: true }
              : x,
          )
          return reply({
            ok: true,
            action: 'soft_stop',
            task_id: id,
            status: 'soft_stop_requested',
            disabled: true,
            soft_stop_requested: true,
            removed: false,
          })
        }
        abnormalList = abnormalList.filter((x) => x.id !== id)
        return reply({
          ok: true,
          action: act === 'hard-stop' ? 'hard_stop' : 'recycle',
          task_id: id,
          removed: true,
        })
      }
      if (method === 'POST' && /\/api\/abnormal-tasks\/batch-dispose$/.test(path)) {
        const ids = Array.isArray(body?.ids) ? body.ids : []
        const want = new Set(ids)
        const results = []
        const soft = []
        const recycled = []
        const remaining = []
        for (const it of abnormalList) {
          if (!want.has(it.id)) {
            remaining.push(it)
            continue
          }
          if (it.kind === 'orphan') {
            recycled.push(it.id)
            results.push({ id: it.id, kind: it.kind, action: 'recycle', status: 'failed', removed: true })
          } else {
            soft.push(it.id)
            results.push({
              id: it.id,
              kind: it.kind,
              action: 'soft_stop',
              status: 'soft_stop_requested',
              disabled: true,
              removed: false,
              soft_stop_requested: true,
            })
            remaining.push({
              ...it,
              status: 'soft_stop_requested',
              soft_stop_requested: true,
              disabled: true,
            })
          }
        }
        abnormalList = remaining
        return reply({
          ok: true,
          action: 'batch',
          results,
          soft_stopped: soft,
          recycled,
          abnormal_tasks: remaining,
          items: remaining,
          total: remaining.length,
        })
      }
      return reply({ error: 'unexpected mock route' }, 404)
    })

    // ---------- 1) 无异常：区块隐藏，保留待审批与本周概览，无独立实时页/侧栏告警 ----------
    abnormalList = []
    await page.goto(`${base}/dashboard`, { waitUntil: 'networkidle' })
    await page.waitForFunction(() => document.body.innerText.includes('本周概览'))
    check(
      'AC-25.2',
      (await page.locator('[data-testid="emp-abnormal-block"]').count()) === 0,
      '无异常时异常告警区块不出现（无 0 项空盒子）',
    )
    const dashText = (await page.locator('body').innerText()).replace(/\s+/g, ' ')
    check(
      'AC-25.2',
      (dashText.includes('待审批') || dashText.includes('没有需要你处理的事项')) &&
        dashText.includes('本周概览'),
      '原有「待审批」「本周概览」区块保留',
    )
    check(
      'AC-25.2',
      (await page.locator('a').filter({ hasText: /实时|告警|异常任务/ }).count()) === 0,
      '侧栏不重复挂告警 / 不新建独立实时页入口',
    )

    // ---------- 2) 仅列卡死/孤儿（混入 normal 应被过滤） ----------
    abnormalList = [stuck('t-101', 42), orphan('t-102'), normal('t-normal')]
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-abnormal-block"]').waitFor()
    const rows = page.locator('[data-testid="emp-abnormal-item"]')
    check('AC-25.2', (await rows.count()) === 2, `只列卡死/孤儿：行数=${await rows.count()}`)
    const blockText = (await page.locator('[data-testid="emp-abnormal-block"]').innerText()).replace(/\s+/g, ' ')
    check(
      'AC-25.2',
      blockText.includes('卡死') && blockText.includes('孤儿') && !blockText.includes('t-normal'),
      `列表只含卡死/孤儿 -> ${blockText.slice(0, 160)}`,
    )
    check(
      'AC-25.2',
      (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-101"] [data-testid="ab-hard-stop"]').count()) === 1 &&
        (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-102"] [data-testid="ab-recycle"]').count()) === 1 &&
        (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-101"] [data-testid="ab-soft-stop"]').count()) === 1,
      '卡死行内软停/强停、孤儿行内回收入口存在',
    )
    const dashWithAb = (await page.locator('body').innerText()).replace(/\s+/g, ' ')
    check('AC-25.2', dashWithAb.includes('本周概览'), '有异常时仍保留本周概览区块')

    // ---------- 3) 批量处置：影响清单 + 取消不变 + 确认后卡死软停/孤儿回收 ----------
    const beforeBatchCount = abnormalRequests.filter((r) => r.method === 'POST').length
    await page.locator('[data-testid="batch-dispose"]').click()
    const dialog = page.locator('[data-testid="confirm-dialog"]')
    await dialog.waitFor({ state: 'visible' })
    const dialogText = (await dialog.innerText()).replace(/\s+/g, ' ')
    check(
      'AC-25.5',
      dialogText.includes('批量处置异常任务') &&
        dialogText.includes('默认软停') &&
        dialogText.includes('不直接强停') &&
        dialogText.includes('回收') &&
        dialogText.includes('影响清单') &&
        dialogText.includes('卡死 t-101') &&
        dialogText.includes('孤儿 t-102'),
      `批量处置影响清单=${dialogText.slice(0, 180)}`,
    )
    check(
      'AC-25.5',
      (await dialog.locator('[data-testid="cfm-ok"]').count()) === 1 &&
        (await dialog.locator('[data-testid="cfm-cancel"]').count()) === 1,
      '批量处置走统一 confirm-dialog（cfm-ok / cfm-cancel）',
    )
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    const afterCancelPosts = abnormalRequests.filter((r) => r.method === 'POST').length
    check(
      'AC-25.5',
      (await rows.count()) === 2 && afterCancelPosts === beforeBatchCount,
      `取消批量处置列表仍为 2 条且不发写请求（POST=${afterCancelPosts - beforeBatchCount}）`,
    )
    const statesAfterCancel = await page.locator('[data-testid="ab-state"]').allInnerTexts()
    check(
      'AC-25.5',
      statesAfterCancel.every((s) => s.trim() !== '已请求软停'),
      `取消后状态不变=${statesAfterCancel.join('/')}`,
    )

    await page.locator('[data-testid="batch-dispose"]').click()
    await dialog.waitFor({ state: 'visible' })
    await page.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="emp-abnormal-item"]').length === 1,
      null,
      { timeout: 5000 },
    )
    const batchReq = abnormalRequests.filter((r) => r.path.endsWith('/batch-dispose'))
    const batchIds = batchReq.at(-1)?.body?.ids ?? []
    check(
      'AC-25.5',
      batchIds.length === 2 && batchIds.includes('t-101') && batchIds.includes('t-102'),
      `批量处置请求携带影响清单 ids=${batchIds.join('/')}`,
    )
    const stuckRow = page.locator('[data-testid="emp-abnormal-item"][data-ab="t-101"]')
    const stuckState = (await stuckRow.locator('[data-testid="ab-state"]').innerText()).trim()
    const stuckSoftDisabled = await stuckRow.locator('[data-testid="ab-soft-stop"]').isDisabled()
    const stuckHardDisabled = await stuckRow.locator('[data-testid="ab-hard-stop"]').isDisabled()
    check(
      'AC-25.6',
      (await rows.count()) === 1 &&
        stuckState === '已请求软停' &&
        stuckSoftDisabled &&
        stuckHardDisabled,
      `确认后卡死保留「已请求软停」禁用态 state=${stuckState} disabled=${stuckSoftDisabled}/${stuckHardDisabled}`,
    )
    check(
      'AC-25.6',
      (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-102"]').count()) === 0,
      '确认后孤儿已回收（条目移除）',
    )

    // ---------- 4) 行内软停：取消不变 + 确认后已请求软停禁用态 ----------
    abnormalList = [stuck('t-301')]
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-abnormal-block"]').waitFor()
    const beforeSoft = abnormalRequests.filter((r) => r.method === 'POST').length
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-301"] [data-testid="ab-soft-stop"]').click()
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check(
      'AC-25.5',
      (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-301"] [data-testid="ab-state"]').innerText()).trim() ===
        'running' && abnormalRequests.filter((r) => r.method === 'POST').length === beforeSoft,
      '软停取消不改状态',
    )
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-301"] [data-testid="ab-soft-stop"]').click()
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.waitForFunction(
      () =>
        document.querySelector('[data-testid="emp-abnormal-item"][data-ab="t-301"] [data-testid="ab-state"]')
          ?.textContent?.trim() === '已请求软停',
    )
    check(
      'AC-25.6',
      (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-301"] [data-testid="ab-soft-stop"]').isDisabled()) &&
        (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-301"] [data-testid="ab-hard-stop"]').isDisabled()),
      '行内软停确认后呈现已请求软停禁用态',
    )

    // ---------- 5) 强停（hard-stop）：取消分支 + 确认分支 ----------
    abnormalList = [stuck('t-401')]
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-401"]').waitFor()
    const beforeHard = abnormalRequests.filter((r) => r.method === 'POST').length
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-401"] [data-testid="ab-hard-stop"]').click()
    await dialog.waitFor({ state: 'visible' })
    const hardDialog = (await dialog.innerText()).replace(/\s+/g, ' ')
    check('AC-25.6', hardDialog.includes('强停') && hardDialog.includes('t-401'), `强停确认弹层=${hardDialog.slice(0, 100)}`)
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check(
      'AC-25.6',
      (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-401"]').count()) === 1 &&
        abnormalRequests.filter((r) => r.method === 'POST').length === beforeHard,
      '强停取消后条目仍在、未发写请求',
    )
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-401"] [data-testid="ab-hard-stop"]').click()
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="emp-abnormal-item"]').length === 0,
    )
    const hardReq = abnormalRequests.filter((r) => r.path.endsWith('/t-401/hard-stop'))
    check(
      'AC-25.6',
      hardReq.length === 1 &&
        (await page.locator('[data-testid="emp-abnormal-block"]').count()) === 0,
      '强停确认后条目移除且无异常区块隐藏',
    )

    // ---------- 6) 回收（recycle）：取消分支 + 确认分支 ----------
    abnormalList = [orphan('t-501')]
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-501"]').waitFor()
    const beforeRec = abnormalRequests.filter((r) => r.method === 'POST').length
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-501"] [data-testid="ab-recycle"]').click()
    await dialog.waitFor({ state: 'visible' })
    const recDialog = (await dialog.innerText()).replace(/\s+/g, ' ')
    check('AC-25.6', recDialog.includes('回收') && recDialog.includes('t-501'), `回收确认弹层=${recDialog.slice(0, 100)}`)
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check(
      'AC-25.6',
      (await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-501"]').count()) === 1 &&
        abnormalRequests.filter((r) => r.method === 'POST').length === beforeRec,
      '回收取消后条目仍在、未发写请求',
    )
    await page.locator('[data-testid="emp-abnormal-item"][data-ab="t-501"] [data-testid="ab-recycle"]').click()
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="emp-abnormal-item"]').length === 0,
    )
    const recReq = abnormalRequests.filter((r) => r.path.endsWith('/t-501/recycle'))
    check(
      'AC-25.6',
      recReq.length === 1 && (await page.locator('[data-testid="emp-abnormal-block"]').count()) === 0,
      '回收确认后条目移除且无异常区块隐藏',
    )

    // ---------- 7) 删除 MCP（真实后端）：取消不删除 + 确认删除并解除员工绑定 ----------
    const curBot = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    const bindRes = await fetch(`${base}/api/bots/${BOT}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ exec_config: { ...curBot.exec_config, mcp_servers: [mcpId] } }),
    })
    check('AC-25.6', bindRes.status === 200, `员工绑定 MCP 夹具 status=${bindRes.status}`)

    await page.goto(`${base}/settings`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="settings-tab-conn"]').click()
    const mcpRow = page.locator(`[data-testid="mcp-server-row"][data-id="${mcpId}"]`)
    await mcpRow.waitFor()
    await mcpRow.locator('[data-testid="mcp-delete"]').click()
    await dialog.waitFor({ state: 'visible' })
    const mcpDialog = (await dialog.innerText()).replace(/\s+/g, ' ')
    check(
      'AC-25.6',
      mcpDialog.includes('删除 MCP 服务') && mcpDialog.includes('e2e-abnormal-mcp') && mcpDialog.includes('关联绑定自动解除'),
      `删除 MCP 确认弹层=${mcpDialog.slice(0, 140)}`,
    )
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    const mcpAfterCancel = await (await fetch(`${base}/api/mcp-servers`)).json()
    check(
      'AC-25.6',
      (await mcpRow.count()) === 1 &&
        (mcpAfterCancel.servers ?? []).some((s) => s.id === mcpId),
      '删除 MCP 取消后不删除（列表与注册表均仍在）',
    )
    await mcpRow.locator('[data-testid="mcp-delete"]').click()
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.waitForFunction(
      (id) => !document.querySelector(`[data-testid="mcp-server-row"][data-id="${id}"]`),
      mcpId,
    )
    const mcpAfterOk = await (await fetch(`${base}/api/mcp-servers`)).json()
    const botAfterDelete = (await (await fetch(`${base}/api/bots`)).json()).bots.find((b) => b.id === BOT)
    check(
      'AC-25.6',
      !(mcpAfterOk.servers ?? []).some((s) => s.id === mcpId) &&
        !(botAfterDelete.exec_config.mcp_servers ?? []).includes(mcpId),
      `删除 MCP 确认后删除并解除员工绑定 mcp=${(botAfterDelete.exec_config.mcp_servers ?? []).join('/') || 'none'}`,
    )

    const ov = await overflow(page)
    check('AC-25.2', ov.doc <= 0 && ov.body <= 0, `设置页 1366 无横向溢出=${JSON.stringify(ov)}`)
    check(
      'AC-25.2',
      pageErrors.length === 0,
      `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`,
    )
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-abnormal] 环境/启动失败:', e.message)
  process.exit(2)
})
