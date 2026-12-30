#!/usr/bin/env node
// 员工 P1-D / TK-22 · 健康抽屉真机 e2e（AC-26.1 / AC-26.3）
//
// 覆盖：健康抽屉聚合检查项（每项 status / message / 可选 action{label,route}）；
// 打开 / 刷新实时请求并刷新结果；模型 / 渠道单项测试（延迟 / 可用性），失败可读。
// 隔离纪律：独立 PIEQI_HOME + 端口 3216 跑真实 pieqi 二进制；不连 :3000、不读写 ~/.pieqi。
// 用法：node web/e2e/employees-health.spec.mjs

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

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3216)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-health-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-health-proj'))
const BOT = 'e2e-health'

const { check, finish } = makeChecker('[health] ')

function healthFixture(round) {
  const now = new Date().toISOString()
  if (round === 1) {
    return {
      bot_id: BOT,
      status: 'healthy',
      overall_status: 'healthy',
      message: '全部检查项正常',
      live: true,
      checked_at: now,
      checks: [
        {
          id: 'bot_config',
          name: '员工配置完整性',
          category: 'config',
          status: 'healthy',
          message: '员工配置完整',
          action: { label: '去配置', route: '/employees' },
        },
        {
          id: 'mcp',
          name: 'MCP 连接',
          category: 'mcp',
          status: 'warning',
          message: '未绑定 MCP 服务',
          action: { label: '去测试', route: '/settings' },
        },
        {
          id: 'channel',
          name: '渠道',
          category: 'channel',
          status: 'healthy',
          message: '渠道：长连接正常',
          action: { label: '查看渠道', route: '/settings' },
        },
        {
          id: 'sandbox_doctor',
          name: '沙箱 doctor',
          category: 'sandbox',
          status: 'healthy',
          message: '沙箱未启用（当前员工非沙箱模式）',
          action: { label: '查看沙箱', route: '/settings' },
        },
      ],
    }
  }
  return {
    bot_id: BOT,
    status: 'error',
    overall_status: 'error',
    message: '发现 渠道 异常',
    live: true,
    checked_at: now,
    checks: [
      {
        id: 'bot_config',
        name: '员工配置完整性',
        category: 'config',
        status: 'healthy',
        message: '员工配置完整',
        action: { label: '去配置', route: '/employees' },
      },
      {
        id: 'mcp',
        name: 'MCP 连接',
        category: 'mcp',
        status: 'healthy',
        message: 'MCP 连接：sta-stocks 正常（12ms）',
        action: { label: '去测试', route: '/settings' },
      },
      {
        id: 'channel',
        name: '渠道',
        category: 'channel',
        status: 'error',
        message: '渠道：长连接断线 · token expired',
        action: { label: '去修复', route: '/settings' },
      },
      {
        id: 'sandbox_doctor',
        name: '沙箱 doctor',
        category: 'sandbox',
        status: 'warning',
        message: '沙箱 doctor 降级（通过 7/9 项）',
      },
    ],
  }
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, '健康诊断 · 小派')],
  })

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // 真实 API 面：聚合 4 项检查，每项含 status / message / action，live=true。
    const apiHealth = await (await fetch(`${base}/api/bots/${BOT}/health`)).json()
    const apiChecks = apiHealth.checks ?? []
    const apiIds = apiChecks.map((c) => c.id)
    check(
      'AC-26.1',
      apiHealth.live === true &&
        apiChecks.length === 4 &&
        ['bot_config', 'mcp', 'channel', 'sandbox_doctor'].every((id) => apiIds.includes(id)),
      `健康 API checks=${apiIds.join('/')} live=${apiHealth.live}`,
    )
    check(
      'AC-26.1',
      apiChecks.every(
        (c) =>
          ['healthy', 'warning', 'error'].includes(c.status) &&
          typeof c.message === 'string' &&
          c.message.trim().length > 0 &&
          c.action &&
          c.action.label &&
          c.action.route,
      ),
      `真实健康项均含 status/message/action -> ${apiChecks.map((c) => `${c.id}:${c.status}`).join(' ')}`,
    )

    browser = await chromium.launch({ channel: 'chrome', headless: true })
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })

    let healthCalls = 0
    await page.route(`**/api/bots/${BOT}/health`, async (route) => {
      healthCalls++
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(healthFixture(healthCalls === 1 ? 1 : 2)),
      })
    })

    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()

    // 打开健康抽屉 -> 实时请求 1 次。
    await page.locator('[data-testid="emp-health-open"]').click()
    const drawer = page.locator('[data-testid="emp-health"]')
    await drawer.waitFor()
    await page.waitForFunction(() => document.querySelectorAll('[data-testid="health-check"]').length === 4)

    check('AC-26.1', healthCalls === 1, `打开健康抽屉触发实时请求 calls=${healthCalls}`)
    const liveText = (await page.locator('[data-testid="health-live"]').textContent()).replace(/\s+/g, ' ')
    check('AC-26.1', liveText.includes('实时请求') && liveText.includes('已刷新 1 次'), `实时标记=${liveText}`)
    const checks1 = await page.locator('[data-testid="health-check"]').evaluateAll((els) =>
      els.map((el) => ({
        id: el.getAttribute('data-check-id'),
        status: el.getAttribute('data-status'),
        statusText: el.querySelector('[data-testid="health-check-status"]')?.textContent?.trim(),
        message: el.querySelector('[data-testid="health-check-message"]')?.textContent?.trim(),
        action: el.querySelector('[data-testid="health-check-action"]')?.textContent?.trim() || '',
      })),
    )
    check(
      'AC-26.1',
      checks1.length === 4 &&
        checks1.every((c) => c.id && c.status && c.statusText === c.status && c.message) &&
        checks1.every((c) => c.action),
      `4 项检查均含 status/message/action -> ${checks1.map((c) => `${c.id}:${c.status}:${c.action}`).join(' | ')}`,
    )
    const overall1 = (await page.locator('[data-testid="health-overall"]').textContent()).trim()
    check('AC-26.1', overall1 === 'healthy', `首次总状态=${overall1}`)

    // 刷新 -> 再次请求，结果实时更新（status/message/action 变化；无可选 action 的项不渲染按钮）。
    await page.locator('[data-testid="health-refresh"]').click()
    await page.waitForFunction(() => document.querySelector('[data-testid="health-overall"]')?.textContent?.trim() === 'error')
    check('AC-26.1', healthCalls === 2, `点击刷新再次实时请求 calls=${healthCalls}`)
    const liveText2 = (await page.locator('[data-testid="health-live"]').textContent()).replace(/\s+/g, ' ')
    check('AC-26.1', liveText2.includes('已刷新 2 次'), `刷新计数更新=${liveText2}`)
    const checks2 = await page.locator('[data-testid="health-check"]').evaluateAll((els) =>
      els.map((el) => ({
        id: el.getAttribute('data-check-id'),
        status: el.getAttribute('data-status'),
        message: el.querySelector('[data-testid="health-check-message"]')?.textContent?.trim(),
        action: el.querySelector('[data-testid="health-check-action"]')?.textContent?.trim() || '',
      })),
    )
    const channel2 = checks2.find((c) => c.id === 'channel')
    const mcp2 = checks2.find((c) => c.id === 'mcp')
    const sandbox2 = checks2.find((c) => c.id === 'sandbox_doctor')
    check(
      'AC-26.1',
      channel2?.status === 'error' &&
        channel2.message.includes('断线') &&
        channel2.action === '去修复' &&
        mcp2?.status === 'healthy' &&
        mcp2.message.includes('12ms') &&
        sandbox2?.status === 'warning' &&
        sandbox2.action === '',
      `刷新后实时更新 channel=${channel2?.status}/${channel2?.message}/${channel2?.action} mcp=${mcp2?.status} sandboxAction='${sandbox2?.action}'`,
    )

    // 模型单项测试：成功显示延迟；再次测试失败显示可读原因。
    let modelCalls = 0
    await page.route(`**/api/bots/${BOT}/test-model`, async (route) => {
      modelCalls++
      if (modelCalls === 1) {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: true,
            status: 'healthy',
            latency_ms: 37,
            agent: 'no-such-agent',
            model: 'model-a',
            message: '模型可用（延迟 37ms）',
            available_models: ['model-a', 'model-b'],
            checked_at: new Date().toISOString(),
          }),
        })
      } else {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: false,
            status: 'error',
            latency_ms: 5,
            agent: 'no-such-agent',
            model: 'model-missing',
            message: '模型测试失败：模型不可用：model-missing',
            error: '模型不可用：model-missing',
            checked_at: new Date().toISOString(),
          }),
        })
      }
    })
    await page.locator('[data-testid="health-test-model"]').click()
    await page.locator('[data-testid="health-model-result"]').waitFor()
    const modelOkText = (await page.locator('[data-testid="health-model-result"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-26.3',
      modelCalls === 1 && modelOkText.includes('模型可用') && modelOkText.includes('37ms'),
      `模型测试成功可读=${modelOkText}`,
    )
    await page.locator('[data-testid="health-test-model"]').click()
    await page.waitForFunction(() =>
      document.querySelector('[data-testid="health-model-result"]')?.textContent?.includes('模型测试失败'),
    )
    const modelFailText = (await page.locator('[data-testid="health-model-result"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-26.3',
      modelCalls === 2 && modelFailText.includes('失败') && modelFailText.includes('model-missing'),
      `模型测试失败可读=${modelFailText}`,
    )

    // 渠道单项测试：成功显示延迟；再次测试失败显示可读原因。
    let channelCalls = 0
    await page.route(`**/api/bots/${BOT}/test-channel`, async (route) => {
      channelCalls++
      if (channelCalls === 1) {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: true,
            status: 'healthy',
            latency_ms: 12,
            channel: 'lark',
            channel_status: 'connected',
            bound: true,
            message: '渠道可用（长连接正常，延迟 12ms）',
            checked_at: new Date().toISOString(),
          }),
        })
      } else {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: false,
            status: 'error',
            latency_ms: 1,
            channel: 'lark',
            channel_status: 'unbound',
            bound: false,
            message: '渠道测试失败：未绑定渠道',
            error: '未绑定渠道',
            checked_at: new Date().toISOString(),
          }),
        })
      }
    })
    await page.locator('[data-testid="health-test-channel"]').click()
    await page.locator('[data-testid="health-channel-result"]').waitFor()
    const channelOkText = (await page.locator('[data-testid="health-channel-result"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-26.3',
      channelCalls === 1 && channelOkText.includes('渠道可用') && channelOkText.includes('12ms'),
      `渠道测试成功可读=${channelOkText}`,
    )
    await page.locator('[data-testid="health-test-channel"]').click()
    await page.waitForFunction(() =>
      document.querySelector('[data-testid="health-channel-result"]')?.textContent?.includes('渠道测试失败'),
    )
    const channelFailText = (await page.locator('[data-testid="health-channel-result"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-26.3',
      channelCalls === 2 && channelFailText.includes('失败') && channelFailText.includes('未绑定渠道'),
      `渠道测试失败可读=${channelFailText}`,
    )

    // action 跳转修复入口：点击渠道项「去修复」-> 路由到 /settings，抽屉关闭。
    const ov = await overflow(page)
    check('AC-26.1', ov.doc <= 0 && ov.body <= 0, `1366 无横向溢出=${JSON.stringify(ov)}`)
    check('AC-26.1', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
    await page.locator('[data-testid="health-check"][data-check-id="channel"] [data-testid="health-check-action"]').click()
    await page.waitForURL('**/settings')
    check('AC-26.1', !(await page.locator('[data-testid="emp-health"]').count()), 'action 跳转修复入口并关闭抽屉')
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-health] 环境/启动失败:', e.message)
  process.exit(2)
})
