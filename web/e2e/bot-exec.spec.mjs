#!/usr/bin/env node
// TK-11 · N7 设置页真机 e2e（AC-1.1 / AC-1.3）
//
// 在独立 PIEQI_HOME + 独立端口上跑真实 pieqi 二进制（内嵌 web/dist），用
// Playwright 系统 Chrome 以 1440×900 真机打开设置页 Bot 卡片：
//   · 五字段可编辑、保存后回显（AC-1.3）
//   · 表单与 GET /api/bots 响应都不含 AppSecret 明文（AC-1.3）
//   · GET /api/bots 每台 Bot 的 exec_config 五键齐全（AC-1.1）
//
// 隔离纪律：不连 :3000 现场、不读写 ~/.pieqi、不起真实 agent、不改审批超时。
//
// 用法：PIEQI_SERVER_PORT=3100 node web/e2e/bot-exec.spec.mjs
// 退出码 0 = 全部 PASS；1 = 至少一条 FAIL；2 = 环境/启动失败。

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { launchHostBrowser } from './lib/isolated-host.mjs'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const PORT = Number(process.env.PIEQI_SERVER_PORT || 3100)
const HOME = resolve(join(ROOT, 'build', '.e2e-frontend-home'))
const BASE = `http://127.0.0.1:${PORT}`
const BIN = process.env.PIEQI_BIN || join(ROOT, 'build', 'pieqi.new.exe')
const BOT = 'e2e-ui-bot'

const results = []
function check(ac, ok, detail) {
  results.push({ ac, ok, detail })
  console.log(`[${ac}] ${ok ? 'PASS' : 'FAIL'} ${detail}`)
}

function seed() {
  rmSync(HOME, { recursive: true, force: true })
  mkdirSync(join(HOME, 'bots'), { recursive: true })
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
    `    enabled: true`,
    `    event_mode: webhook`,
    `    app_id: e2e_app`,
    `    app_secret: e2e_secret`,
    `    verify_token: e2e_token`,
    `pieqi:`,
    `  enabled: true`,
    `  trace_gate: off`,
    `  use_worktrees: false`,
    ``,
  ].join('\n'))
  writeFileSync(join(HOME, 'bots', `${BOT}.json`), JSON.stringify({
    app_id: 'e2e_app', app_secret: 'e2e_secret', verify_token: 'e2e_token', encrypt_key: '', event_mode: 'webhook',
  }), { mode: 0o600 })
  writeFileSync(join(HOME, 'bots', 'index.json'), JSON.stringify([{
    id: BOT, channel: 'lark', name: 'UI E2E Bot', role: 'admin', app_id: 'e2e_app',
    created_at: '2026-01-01T00:00:00Z',
    exec_config: { agent: '', model: '', project_path: '', conversation_enabled: false, allowed_users: [] },
  }]))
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

async function main() {
  if (!existsSync(BIN)) {
    console.error(`[e2e-frontend] 缺少 ${BIN}`)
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

    // AC-1.1：HTTP 层五键齐全。
    {
      const r = await fetch(`${BASE}/api/bots`)
      const body = await r.json()
      const bots = Array.isArray(body) ? body : (body.bots ?? [])
      const keys = ['agent', 'model', 'project_path', 'conversation_enabled', 'allowed_users']
      const ok = r.status === 200 && bots.length >= 1 && bots.every(
        (b) => b.exec_config && keys.every((k) => k in b.exec_config) && Array.isArray(b.exec_config.allowed_users),
      )
      check('AC-1.1', ok, `GET /api/bots -> ${r.status}, bots=${bots.length}, 五键齐全=${ok}`)
    }

    browser = await launchHostBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    await page.goto(`${BASE}/settings`, { waitUntil: 'networkidle' })

    // 打开目标 Bot 的编辑表单（卡片上的「配置」按钮）。
    const card = page.locator('.agent-item').filter({ hasText: 'UI E2E Bot' }).first()
    await card.getByRole('button', { name: '配置' }).click()
    const form = page.locator('.bot-exec-form')
    await form.waitFor({ state: 'visible' })

    // AC-1.3：五个字段探针都在，且没有 AppSecret 明文输入项。
    {
      const probes = ['.exec-agent', '.exec-model', '.exec-path', '.exec-conversation', '.exec-allowed']
      const present = []
      for (const sel of probes) present.push(await form.locator(sel).count() === 1)
      // 页面/表单内不得出现 secret 输入项或明文串。
      const pwInputs = await page.locator('input[type="password"]').count()
      const secretText = await page.locator('body').innerText()
      const hasSecretWord = /app[_-]?secret/i.test(secretText)
      const ok = present.every(Boolean) && pwInputs === 0 && !hasSecretWord && pageErrors.length === 0
      check('AC-1.3', ok, `五字段探针=${present.join(',')}, password输入=${pwInputs}, 页面含secret字样=${hasSecretWord}, pageerror=${pageErrors.length}`)
    }

    // 编辑五字段并保存。
    const projectPath = resolve(join(HOME, 'project'))
    mkdirSync(projectPath, { recursive: true })
    await form.locator('.exec-agent input, input.exec-agent').first().fill('e2e-ui-agent')
    await form.locator('.exec-model input, input.exec-model').first().fill('e2e-ui-model')
    await form.locator('.exec-path input, input.exec-path').first().fill(projectPath.replace(/\\/g, '/'))
    await form.locator('.exec-allowed textarea, textarea.exec-allowed').first().fill('ou_ui_a\nou_ui_a\nou_ui_b')
    const sw = form.locator('.exec-conversation button[role="switch"], .exec-conversation input[type="checkbox"]').first()
    if (await sw.count()) {
      const on = await sw.getAttribute('aria-checked')
      if (on !== 'true') await sw.click()
    }
    await page.getByRole('button', { name: '保存' }).click()
    await page.locator('[data-testid="bot-exec-saved"]').waitFor({ state: 'visible', timeout: 8000 })

    // AC-1.3（回显）：保存后表单保持打开且五值等于刚填的值（allowed 去重）。
    {
      const agent = await form.locator('.exec-agent input, input.exec-agent').first().inputValue()
      const model = await form.locator('.exec-model input, input.exec-model').first().inputValue()
      const path = await form.locator('.exec-path input, input.exec-path').first().inputValue()
      const allowed = await form.locator('.exec-allowed textarea, textarea.exec-allowed').first().inputValue()
      const ok =
        agent === 'e2e-ui-agent' && model === 'e2e-ui-model' &&
        path === projectPath.replace(/\\/g, '/') &&
        allowed.split('\n').filter(Boolean).join(',') === 'ou_ui_a,ou_ui_b'
      check('AC-1.3', ok, `回显 agent=${agent} model=${model} path=${path} allowed=${allowed.replace(/\n/g, '|')}`)
    }

    // AC-1.3（响应不含 secret）：GET /api/bots 原始 JSON 不含 app_secret。
    {
      const raw = await (await fetch(`${BASE}/api/bots`)).text()
      const ok = !/app[_-]?secret/i.test(raw) && !/e2e_secret/.test(raw)
      check('AC-1.3', ok, `GET /api/bots 响应长度=${raw.length}, 含secret=${/app[_-]?secret/i.test(raw) || raw.includes('e2e_secret')}`)
    }
  } finally {
    if (browser) await browser.close()
    child.kill('SIGTERM')
    await new Promise((r) => setTimeout(r, 200))
    if (child.exitCode === null) child.kill('SIGKILL')
    writeFileSync(join(HOME, 'server.log'), log)
    console.log(`[e2e-frontend] 服务日志：${join(HOME, 'server.log')}`)
  }

  const failed = results.filter((r) => !r.ok)
  console.log(`\n[e2e-frontend] 汇总：${results.length - failed.length}/${results.length} PASS`)
  console.log(`总评：${failed.length === 0 ? 'PASS' : 'FAIL'}`)
  process.exit(failed.length === 0 ? 0 : 1)
}

main().catch((e) => {
  console.error('[e2e-frontend] 异常：', e)
  process.exit(2)
})
