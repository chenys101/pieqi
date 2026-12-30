#!/usr/bin/env node
// 员工 P1-C / TK-12 · 渠道健康卡与最近活动真机 e2e（AC-21.2 / AC-21.3）
//
// 覆盖：成功率 + 来源徽标（Web 对话 / 飞书）+ 无 debug 隔离标注；渠道健康卡
// 展示状态 / 重连窗口，无渠道显示未绑定，断线展示明确「断线」状态。
// 隔离纪律：独立 PIEQI_HOME + 端口 3212 跑真实 pieqi 二进制。
// 用法：node web/e2e/employees-activity.spec.mjs

import { join, resolve } from 'node:path'
import { chromium } from '@playwright/test'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  seedTasks,
  startServer,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3212)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-activity-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-activity-proj'))
const BOT = 'e2e-act'
const UNBOUND = 'e2e-unbound'

const { check, finish } = makeChecker('[activity] ')

function agoMin(min) {
  return new Date(Date.now() - min * 60_000).toISOString()
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [
      defaultBot(BOT, '活动统计 · 小派'),
      defaultBot(UNBOUND, '无渠道 · 小助', { channel: '', app_id: '' }),
    ],
  })
  seedTasks(HOME, [
    { id: 't-web-1', botId: BOT, channel: 'web', status: 'completed', title: 'Web 对话 1', at: agoMin(5) },
    { id: 't-web-2', botId: BOT, channel: 'web', status: 'completed', title: 'Web 对话 2', at: agoMin(4) },
    { id: 't-lark-1', botId: BOT, channel: 'lark', status: 'completed', title: '飞书 1', at: agoMin(3) },
    { id: 't-lark-2', botId: BOT, channel: 'lark', status: 'failed', title: '飞书 2', at: agoMin(2) },
    { id: 't-debug-1', botId: BOT, channel: 'debug', status: 'completed', title: 'debug 1', at: agoMin(1) },
  ])

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // API 面：同一员工按终态统计，Web 与飞书同口径，debug 不隔离。
    const actApi = await (await fetch(`${base}/api/bots/${BOT}/activity`)).json()
    check(
      'AC-21.2',
      actApi.total === 5 &&
        actApi.success === 4 &&
        actApi.success_rate === 80 &&
        actApi.no_debug_isolation === true &&
        actApi.debug_isolated === false &&
        actApi.activity.web_count === 2 &&
        actApi.activity.feishu_count === 2 &&
        (actApi.source_badges ?? []).includes('Web 对话') &&
        (actApi.source_badges ?? []).includes('飞书'),
      `activity API total=${actApi.total} success=${actApi.success} rate=${actApi.success_rate} badges=${(actApi.source_badges ?? []).join('/')} noDebugIsolation=${actApi.no_debug_isolation}`,
    )
    const hUnboundApi = await (await fetch(`${base}/api/bots/${UNBOUND}/channel-health`)).json()
    check(
      'AC-21.3',
      hUnboundApi.status === 'unbound' && hUnboundApi.bound === false && hUnboundApi.message.includes('未绑定渠道'),
      `unbound health API status=${hUnboundApi.status} message=${hUnboundApi.message}`,
    )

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
    await page.waitForFunction(() => document.querySelector('[data-testid="emp-activity-rate"]')?.textContent?.includes('%'))
    await page.waitForFunction(
      () => !document.querySelector('[data-testid="emp-health-status"]')?.textContent?.includes('读取中'),
    )

    const activityText = (await page.locator('[data-testid="emp-activity"]').textContent()).replace(/\s+/g, ' ')
    check('AC-21.2', activityText.includes('80%'), `成功率显示 80% -> ${activityText.slice(0, 120)}`)
    check(
      'AC-21.2',
      activityText.includes('近 20 条') && activityText.includes('成功 4 / 共 5'),
      '活动窗口与成功/总数文案一致',
    )
    const badgesText = (await page.locator('[data-testid="emp-activity-badges"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-21.2',
      badgesText.includes('Web 对话 2') && badgesText.includes('飞书 2') && badgesText.includes('debug 1'),
      `来源徽标=${badgesText}`,
    )
    const noDebug = (await page.locator('[data-testid="emp-activity-no-debug"]').textContent()).trim()
    check('AC-21.2', noDebug.includes('无 debug 隔离'), `无 debug 隔离标注=${noDebug}`)

    const healthText = (await page.locator('[data-testid="emp-channel-health"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-21.3',
      healthText.includes('重连窗口') && healthText.includes('窗口内重连') && healthText.includes('模式：'),
      `健康卡包含状态 / 重连窗口 -> ${healthText.slice(0, 140)}`,
    )

    // 断线状态：注入真实 API 形状的 disconnected 响应，UI 必须明确显示「断线」。
    await page.route('**/api/bots/e2e-act/channel-health', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          health: {
            bot_id: BOT,
            channel: 'lark',
            bound: true,
            mode: 'longconn',
            status: 'disconnected',
            connected: false,
            reconnect_count: 2,
            recent_reconnects: 1,
            reconnect_window_seconds: 900,
            reconnect_window_label: '最近 15 分钟',
            last_error: 'ws closed',
            message: '长连接断线 · 最近 15 分钟重连 1 次 · ws closed',
            checked_at: new Date().toISOString(),
          },
        }),
      }),
    )
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="emp-health-status"]')?.textContent?.includes('断线'),
    )
    const downStatus = (await page.locator('[data-testid="emp-health-status"]').textContent()).trim()
    const downText = (await page.locator('[data-testid="emp-channel-health"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-21.3',
      downStatus === '断线' && downText.includes('长连接断线') && downText.includes('重连 1 次'),
      `断线明确状态=${downStatus} / ${downText.slice(0, 120)}`,
    )

    // 无渠道员工：未绑定。
    await page.unroute('**/api/bots/e2e-act/channel-health')
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${UNBOUND}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="emp-health-status"]')?.textContent?.includes('未绑定渠道'),
    )
    const unboundText = (await page.locator('[data-testid="emp-channel-health"]').textContent()).replace(/\s+/g, ' ')
    check('AC-21.3', unboundText.includes('未绑定渠道'), `无渠道健康卡=${unboundText.slice(0, 120)}`)

    const ov = await page.evaluate(() => ({
      doc: document.documentElement.scrollWidth - window.innerWidth,
      body: document.body.scrollWidth - window.innerWidth,
    }))
    check('AC-21.2', ov.doc <= 0 && ov.body <= 0, `1366 配置页无横向溢出=${JSON.stringify(ov)}`)
    check('AC-21.2', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-activity] 环境/启动失败:', e.message)
  process.exit(2)
})
