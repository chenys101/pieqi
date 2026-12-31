#!/usr/bin/env node
// TK-02 / T-00 · 真实 /employees 页面令牌注入实测（AC-6.3 / AC-6.4 证据）
//
// 证据口径：本脚本只负责「真实页面实测」——在隔离端口 + 独立 PIEQI_HOME 下启动真实
// pieqi 二进制（内嵌 web/dist），用 Playwright 注入测量真实 /employees 页面的
// 字号 / padding / 圆角 / 主色操作数，并对照 tokens.css 登记的新视图允许子集与例外。
// 原型实测由 docs/ui-design/prototype/_verify-employees-p1.mjs 负责，两者不混用。
//
// 隔离纪律：不连 :3000 现场、不读写 ~/.pieqi、不起真实 agent。
// 用法：node web/e2e/employees-tokens.spec.mjs
//   退出码 0 = 实测完成；1 = 静态令牌检查/页面测量失败；2 = 环境失败。

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { launchE2EBrowser } from './lib/isolated-host.mjs'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const PORT = Number(process.env.PIEQI_SERVER_PORT || 3201)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-tokens-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-tokens-proj'))
const BASE = `http://127.0.0.1:${PORT}`
const BIN = join(ROOT, 'build', 'pieqi.new.exe')
const TOKENS_PATH = join(ROOT, 'web', 'src', 'styles', 'tokens.css')

const FONT_ALLOWED = new Set([16, 13, 11])
const FONT_EXCEPTIONS = new Map([[20, '统计数字（仪表盘「本周概览」）']])
const NAV_FONT_EXCEPTION = 10.5
const PAD_ALLOWED = new Set([0, 4, 8, 12, 16, 20])
const RADIUS_ALLOWED = new Set([0, 6, 8, 999])

const results = []
function check(ac, ok, detail) {
  results.push({ ac, ok, detail })
  console.log(`[${ac}] ${ok ? 'PASS' : 'FAIL'} ${detail}`)
}

function staticTokenCheck() {
  const css = readFileSync(TOKENS_PATH, 'utf8')
  const radius = ['--radius-xs: 4px', '--radius-sm: 6px', '--radius-md: 8px', '--radius-lg: 12px', '--radius-xl: 16px']
  const retained = radius.every((t) => css.includes(t))
  const subsetDefined = css.includes('新视图令牌允许子集') && css.includes('字号：16 / 13 / 11') && css.includes('padding：4 / 8 / 12 / 16 / 20') && css.includes('圆角：6 / 8 / 999')
  const exceptionsRegistered = css.includes('例外登记') && css.includes('10.5px') && css.includes('20px') && css.includes('tokens.css:60-64')
  check('AC-6.3', retained, 'tokens.css:60-64 五个 radius token 保留')
  check('AC-6.3', subsetDefined, 'tokens.css 已定义新视图允许子集（字号 16/13/11、padding 4/8/12/16/20、圆角 6/8/999）')
  check('AC-6.3', exceptionsRegistered, 'tokens.css 已登记例外（10.5 底栏 / 20 统计 / 现有 radius token）')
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

// 在页面内注入测量：只统计可见元素；字号只取有直接文本的元素；圆角归一化胶囊。
function measureInPage(scopeSelector) {
  const scope = document.querySelector(scopeSelector)
  if (!scope) return null
  const visible = (el) => {
    const r = el.getBoundingClientRect()
    if (r.width <= 0 || r.height <= 0) return false
    const cs = getComputedStyle(el)
    return cs.visibility !== 'hidden' && cs.display !== 'none' && Number(cs.opacity) > 0
  }
  const round = (v) => Math.round(v * 100) / 100
  const fonts = new Map()
  const navFonts = new Map()
  const pads = new Map()
  const radii = new Map()
  const bump = (m, k) => m.set(k, (m.get(k) || 0) + 1)
  const els = [scope, ...scope.querySelectorAll('*')]
  for (const el of els) {
    if (!visible(el)) continue
    const cs = getComputedStyle(el)
    if ([...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim())) {
      const inBottomNav = !!el.closest('nav[aria-label="主导航"]')
      bump(inBottomNav ? navFonts : fonts, round(parseFloat(cs.fontSize)))
    }
    for (const side of ['Top', 'Right', 'Bottom', 'Left']) {
      bump(pads, round(parseFloat(cs[`padding${side}`])))
    }
    const raw = cs.borderTopLeftRadius
    let r
    if (raw.endsWith('%')) r = parseFloat(raw) >= 50 ? 999 : round(parseFloat(raw))
    else {
      const px = parseFloat(raw)
      r = px >= 999 ? 999 : round(px)
    }
    bump(radii, r)
  }
  const accentParts = getComputedStyle(document.documentElement).getPropertyValue('--color-accent').trim().split(/\s+/)
  const accentRgb = `rgb(${accentParts.join(', ')})`
  const accentActions = []
  for (const el of scope.querySelectorAll('button, a, [role="button"], input[type="submit"]')) {
    if (!visible(el)) continue
    // 开关（role=switch）是状态而非主操作；主色操作数只数 primary 操作按钮。
    if (el.getAttribute('role') === 'switch') continue
    const cs = getComputedStyle(el)
    if (cs.backgroundColor === accentRgb) {
      const label = (el.getAttribute('data-testid') || el.getAttribute('aria-label') || el.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 24)
      accentActions.push(label || '(无标签)')
    }
  }
  const toSorted = (m) => [...m.entries()].sort((a, b) => a[0] - b[0]).map(([value, count]) => ({ value, count }))
  return {
    scope: scopeSelector,
    fonts: toSorted(fonts),
    navFonts: toSorted(navFonts),
    paddings: toSorted(pads),
    radii: toSorted(radii),
    accentActions,
    accentRgb,
  }
}

function classify(m) {
  const fontOut = []
  for (const f of m.fonts) {
    if (FONT_ALLOWED.has(f.value)) continue
    const ex = FONT_EXCEPTIONS.get(f.value)
    fontOut.push({ value: f.value, count: f.count, status: ex ? `例外：${ex}` : '未收敛（待 P1 改造）' })
  }
  const padBad = m.paddings.filter((p) => !PAD_ALLOWED.has(p.value))
  const radiusBad = m.radii.filter((r) => !RADIUS_ALLOWED.has(r.value))
  return { fontOut, padBad, radiusBad }
}

function report(label, viewport, theme, m) {
  if (!m) {
    console.log(`[measure] ${label} @${viewport} ${theme}: 未找到测量范围`)
    return
  }
  const { fontOut, padBad, radiusBad } = classify(m)
  console.log(`\n[real-page] ${label} @${viewport} ${theme}（scope=${m.scope}）`)
  console.log(`  字号: ${m.fonts.map((x) => `${x.value}px×${x.count}`).join(', ')}`)
  console.log(`    ${fontOut.length ? fontOut.map((x) => `${x.value}px×${x.count} ${x.status}`).join('; ') : '全部落在允许子集/例外'}`)
  if (m.navFonts.length) {
    console.log(`  底栏字号（例外）: ${m.navFonts.map((x) => `${x.value}px×${x.count}`).join(', ')}${m.navFonts.every((x) => x.value === NAV_FONT_EXCEPTION) ? ' → 10.5 例外成立' : ' → 与登记例外不符'}`)
  }
  console.log(`  padding: ${m.paddings.map((x) => `${x.value}px×${x.count}`).join(', ')}`)
  console.log(`    ${padBad.length ? '未收敛: ' + padBad.map((x) => `${x.value}px×${x.count}`).join(', ') : '全部落在允许子集'}`)
  console.log(`  圆角: ${m.radii.map((x) => `${x.value}px×${x.count}`).join(', ')}`)
  console.log(`    ${radiusBad.length ? '未收敛: ' + radiusBad.map((x) => `${x.value}px×${x.count}`).join(', ') : '全部落在允许子集'}`)
  console.log(`  主色操作数: ${m.accentActions.length}（${m.accentActions.join(' / ') || '无'}）`)
}

async function main() {
  staticTokenCheck()

  if (!existsSync(BIN)) {
    console.error(`[employees-tokens] 缺少 ${BIN}`)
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

  const measurements = {}
  let browser
  try {
    await waitHealth(child, () => log)
    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => { if (m.type() === 'error') pageErrors.push(m.text()) })
    // 夹具引擎名不存在：模型清单探测按空清单 200 响应，避免无害 400 污染 JS-0。
    await page.route('**/api/agents/no-such-agent/models', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ agent: 'no-such-agent', models: [], modes: [] }) }))

    await page.goto(`${BASE}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-list"]').waitFor()
    const listLight = await page.evaluate(measureInPage, 'main')
    report('列表', '1366×768', '浅色', listLight)
    measurements.listLight1366 = listLight

    await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'))
    await page.waitForTimeout(450)
    const listDark = await page.evaluate(measureInPage, 'main')
    report('列表', '1366×768', '深色', listDark)
    measurements.listDark1366 = listDark
    await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'light'))

    await page.locator('[data-testid="emp-row-e2e-qa"]').click()
    await page.locator('[data-testid="emp-prompt"]').waitFor()
    await page.waitForFunction(() => document.querySelector('[data-testid="emp-prompt"]')?.value.length > 0)
    const config = await page.evaluate(measureInPage, 'main')
    report('配置', '1366×768', '浅色', config)
    measurements.configLight1366 = config

    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    const debug = await page.evaluate(measureInPage, 'main')
    report('对话', '1366×768', '浅色', debug)
    measurements.debugLight1366 = debug

    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(`${BASE}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-list"]').waitFor()
    const listMobile = await page.evaluate(measureInPage, '#app')
    report('列表', '390×844', '浅色', listMobile)
    measurements.listLight390 = listMobile

    check('JS-0', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
    for (const [name, m] of Object.entries(measurements)) {
      check('AC-6.4', !!m && m.fonts.length > 0 && m.paddings.length > 0 && m.radii.length > 0, `真实页面实测有数据：${name}`)
      // token 收敛必须是 FAIL 断言（此前 classify 只打印不拦截 → 偏差不会被门禁拦住）。
      const { fontOut, padBad, radiusBad } = classify(m)
      const fontUnconverged = fontOut.filter((x) => !String(x.status).startsWith('例外'))
      const navBad = m.navFonts.filter((x) => x.value !== NAV_FONT_EXCEPTION)
      check(
        'AC-6.3',
        fontUnconverged.length === 0 && padBad.length === 0 && radiusBad.length === 0 && navBad.length === 0,
        `真实页面 token 收敛：${name} 字号越界=${fontUnconverged.map((x) => x.value + 'px×' + x.count).join(',') || '无'} padding越界=${padBad.map((x) => x.value + 'px×' + x.count).join(',') || '无'} 圆角越界=${radiusBad.map((x) => x.value + 'px×' + x.count).join(',') || '无'}`,
      )
    }
    console.log('\nREPORT_JSON ' + JSON.stringify(measurements))
  } finally {
    if (browser) await browser.close()
    child.kill()
  }

  const failed = results.filter((r) => !r.ok)
  console.log(`\n${failed.length ? '✗ ' + failed.length + ' 条 FAIL' : '✓ 全部 PASS'}（${results.length} 条断言）`)
  process.exit(failed.length ? 1 : 0)
}

main().catch((e) => {
  console.error('[employees-tokens] 环境/启动失败:', e.message)
  process.exit(2)
})
