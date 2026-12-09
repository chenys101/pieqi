#!/usr/bin/env node
// TK-10 · N7 隔离环境端到端验收（后端链路）
//
// 目的：在**独立 PIEQI_HOME + 独立端口**上跑真实 pieqi 二进制，用 fake 飞书
// webhook 事件驱动「一句话建任务」链路，用 fake verify-trace 提供项目 CLI，
// 从 HTTP 层逐条验 AC-1.1 / 1.2 / 2.1 / 2.2 / 2.3 / 3.1 / 3.3 / 7.1。
//
// 隔离纪律（AGENTS 硬规则）：
//   · PIEQI_HOME 落在本仓 build/ 内的工作副本，不碰 ~/.pieqi、不连 :3000 现场；
//   · 不缩短任何审批超时、不开自动放行；
//   · agent 指向不存在的假名，任务创建成功但执行立即失败（intent U-15 的预期降级），
//     不调用真实 claude / dsh，不消耗真实 token。
//
// 用法：
//   PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 node web/e2e/bot-exec-backend.spec.mjs
// 环境变量 PIEQI_HOME / PIEQI_SERVER_PORT 若给出则尊重，否则用脚本自带隔离目录/端口。
// 退出码 0 = 全部断言 PASS；1 = 至少一条 FAIL。

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const PORT = Number(process.env.PIEQI_SERVER_PORT || 3100)
const HOME = resolve(process.env.PIEQI_HOME || join(ROOT, 'build', '.e2e-backend-home'))
const BASE = `http://127.0.0.1:${PORT}`
const BIN = join(ROOT, 'build', 'pieqi.new.exe')
const BOT = 'e2e-bot'
const BOT_NOCFG = 'e2e-bot-nocfg'
const PROJECT = resolve(join(HOME, 'project'))
const VERIFY_TOKEN = 'e2e-verify-token'

const results = []
function check(ac, ok, detail) {
  results.push({ ac, ok, detail })
  console.log(`[${ac}] ${ok ? 'PASS' : 'FAIL'} ${detail}`)
}

function p(v) {
  return v.replace(/\\/g, '/')
}

function seed() {
  rmSync(HOME, { recursive: true, force: true })
  mkdirSync(PROJECT, { recursive: true })
  mkdirSync(join(HOME, 'bots'), { recursive: true })
  writeFileSync(join(HOME, 'config.yaml'), [
    `server:`,
    `  port: ${PORT}`,
    `api:`,
    `  enabled: true`,
    `  token: ""`,
    `channels:`,
    `  lark:`,
    `    enabled: true`,
    `    event_mode: webhook`,
    `    app_id: e2e_app`,
    `    app_secret: e2e_secret`,
    `    verify_token: ${VERIFY_TOKEN}`,
    `pieqi:`,
    `  enabled: true`,
    `  trace_gate: off`,
    `  use_worktrees: false`,
    `  permission_mode: bypassPermissions`,
    ``,
  ].join('\n'))
  // 真实的 per-bot 凭据文件：webhook 模式 + verify_token，fake 事件才能进来。
  const creds = JSON.stringify({
    app_id: 'e2e_app',
    app_secret: 'e2e_secret',
    verify_token: VERIFY_TOKEN,
    encrypt_key: '',
    event_mode: 'webhook',
  })
  writeFileSync(join(HOME, 'bots', `${BOT}.json`), creds, { mode: 0o600 })
  writeFileSync(join(HOME, 'bots', `${BOT_NOCFG}.json`), creds, { mode: 0o600 })

  const bots = [
    {
      id: BOT,
      channel: 'lark',
      name: 'E2E Bot',
      role: 'admin',
      app_id: 'e2e_app',
      created_at: '2026-01-01T00:00:00Z',
      exec_config: {
        agent: 'e2e-nonexistent-agent',
        model: 'e2e-model',
        project_path: p(PROJECT),
        conversation_enabled: true,
        allowed_users: ['ou_allowed', 'ou_allowed'],
      },
    },
    {
      id: BOT_NOCFG,
      channel: 'lark',
      name: 'E2E Bot NoCfg',
      role: 'admin',
      app_id: 'e2e_app',
      created_at: '2026-01-02T00:00:00Z',
      exec_config: {
        agent: '',
        model: '',
        project_path: '',
        conversation_enabled: false,
        allowed_users: ['ou_allowed'],
      },
    },
  ]
  writeFileSync(join(HOME, 'bots', 'index.json'), JSON.stringify(bots))

  // fake verify-trace：项目自带 datahub CLI，退出码 0 = 通过。
  const binDir = join(PROJECT, 'bin')
  mkdirSync(binDir, { recursive: true })
  const datahub = process.platform === 'win32' ? 'datahub.cmd' : 'datahub'
  writeFileSync(
    join(binDir, datahub),
    process.platform === 'win32' ? '@echo off\r\nset /p x=\r\necho verified\r\nexit /b 0\r\n' : '#!/bin/sh\ncat >/dev/null\necho verified\nexit 0\n',
    { mode: 0o700 },
  )
}

function event({ id, chat = 'oc_e2e_p2p', chatType = 'p2p', text = '帮我查一下数据', user = 'ou_allowed', mention = false }) {
  const mentions = mention
    ? [{ key: '@_user_1', id: { open_id: 'ou_bot' }, name: '', mentioned_type: 'bot' }]
    : []
  return JSON.stringify({
    schema: '2.0',
    header: { event_type: 'im.message.receive_v1', token: VERIFY_TOKEN },
    event: {
      sender: { sender_id: { open_id: user } },
      message: {
        message_id: id,
        chat_id: chat,
        chat_type: chatType,
        content: JSON.stringify({ text: mention ? `@_user_1 ${text}` : text }),
        mentions,
      },
    },
  })
}

async function http(path, opts = {}) {
  const r = await fetch(`${BASE}${path}`, opts)
  const text = await r.text()
  let body
  try {
    body = JSON.parse(text)
  } catch {
    body = text
  }
  return { status: r.status, body, text }
}

function jopts(method, body) {
  return {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  }
}

function tasksOf(resp) {
  const out = []
  for (const proj of resp.body?.projects ?? []) out.push(...(proj.tasks ?? []))
  return out
}

async function waitHealth(child, getLog) {
  const deadline = Date.now() + 40_000
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`pieqi 进程提前退出 code=${child.exitCode}，日志：${getLog().slice(-800)}`)
    try {
      const r = await http('/api/tasks')
      if (r.status === 200) return
    } catch {
      /* 还没起来 */
    }
    await new Promise((r) => setTimeout(r, 300))
  }
  throw new Error(`等待 /api/tasks 超时，日志：${getLog().slice(-800)}`)
}

async function main() {
  if (!existsSync(BIN)) {
    console.error(`[e2e-backend] 缺少 ${BIN}，请先 go build -o build/pieqi.new.exe ./cmd/pieqi`)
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

  try {
    await waitHealth(child, () => log)

    // AC-1.1：GET /api/bots 每台都带 exec_config 五键、allowed_users 是数组。
    {
      const r = await http('/api/bots')
      const bots = Array.isArray(r.body) ? r.body : (r.body?.bots ?? [])
      const keys = ['agent', 'model', 'project_path', 'conversation_enabled', 'allowed_users']
      const ok =
        r.status === 200 &&
        bots.length >= 2 &&
        bots.every((b) => b.exec_config && keys.every((k) => k in b.exec_config) && Array.isArray(b.exec_config.allowed_users))
      check('AC-1.1', ok, `GET /api/bots -> ${r.status}, bots=${bots.length}, 每台五键齐全=${ok}`)
    }

    // AC-1.2：PATCH 非法 project_path -> 400，且配置不变。
    {
      const before = await http('/api/bots')
      const bots = Array.isArray(before.body) ? before.body : (before.body?.bots ?? [])
      const target = bots.find((b) => b.id === BOT)
      const r = await http(`/api/bots/${encodeURIComponent(BOT)}`, jopts('PATCH', {
        exec_config: { ...target.exec_config, project_path: join(HOME, 'no-such-dir') },
      }))
      const after = await http('/api/bots')
      const afterBots = Array.isArray(after.body) ? after.body : (after.body?.bots ?? [])
      const afterBot = afterBots.find((b) => b.id === BOT)
      const ok = r.status === 400 && afterBot.exec_config.project_path === target.exec_config.project_path
      check('AC-1.2', ok, `PATCH 非法路径 -> ${r.status}; stored.project_path 不变=${afterBot.exec_config.project_path === target.exec_config.project_path}`)
    }

    const snapshot = async () => tasksOf(await http('/api/tasks'))

    // AC-2.1：单聊一条非空文本 -> 新增 1 条 Task，三字段逐项等于 Bot 配置。
    {
      const before = await snapshot()
      const body = event({ id: 'om_ac21' })
      const posted = await fetch(`${BASE}/webhook/lark/${BOT}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
      })
      const after = await snapshot()
      const fresh = after.filter((t) => !before.some((b) => b.id === t.id))
      const bresp = (await http('/api/bots')).body
      const seedConfig = (Array.isArray(bresp) ? bresp : (bresp.bots ?? [])).find((b) => b.id === BOT).exec_config
      const ok =
        posted.status === 200 &&
        fresh.length === 1 &&
        p(fresh[0].project_path) === p(seedConfig.project_path) &&
        fresh[0].agent === seedConfig.agent &&
        fresh[0].model === seedConfig.model
      check('AC-2.1', ok, `webhook -> ${posted.status}, 新增 task=${fresh.length}, project_path=${fresh[0]?.project_path}, agent=${fresh[0]?.agent}, model=${fresh[0]?.model}`)
    }

    // AC-2.3：同一 message_id 重复投递 -> 只建 1 条。
    {
      const before = await snapshot()
      const payload = event({ id: 'om_ac23_dup' })
      for (let i = 0; i < 2; i++) {
        await fetch(`${BASE}/webhook/lark/${BOT}`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: payload,
        })
      }
      const after = await snapshot()
      const fresh = after.filter((t) => !before.some((b) => b.id === t.id))
      check('AC-2.3', fresh.length === 1, `同 message_id 投递 2 次 -> 新增 task=${fresh.length}`)
    }

    // AC-2.2：未配置 ProjectPath 的 Bot -> 不建任务，回执含「未配置」。
    {
      const before = await snapshot()
      await fetch(`${BASE}/webhook/lark/${BOT_NOCFG}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: event({ id: 'om_ac22' }),
      })
      const after = await snapshot()
      const fresh = after.filter((t) => !before.some((b) => b.id === t.id))
      // 回执文本由 fake sender 吞掉（飞书凭据是假的），E2E 只验「不建任务」；
      // 回执含「未配置」由单测 TestBridgeBotRejectsMissingExecConfig 验。
      const ok = fresh.length === 0
      check('AC-2.2', ok, `未配置 Bot -> 新增 task=${fresh.length}（回执文案见单测）`)
    }

    // AC-3.1：非白名单用户 -> 不建任务，回执含「未授权」。
    {
      const before = await snapshot()
      await fetch(`${BASE}/webhook/lark/${BOT}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: event({ id: 'om_ac31', user: 'ou_stranger' }),
      })
      const after = await snapshot()
      const fresh = after.filter((t) => !before.some((b) => b.id === t.id))
      // 回执「未授权」文本由单测 TestBridgeRejectsNonAllowedUser 验；E2E 验不建任务 + 拒绝日志。
      const rejected = log.includes('bot message rejected: user not allowed')
      const ok = fresh.length === 0 && rejected
      check('AC-3.1', ok, `非白名单 -> 新增 task=${fresh.length}; 拒绝日志=${rejected}`)
    }

    // AC-3.3：群聊未 @Bot -> 0 条；@Bot -> 1 条。
    {
      const before = await snapshot()
      await fetch(`${BASE}/webhook/lark/${BOT}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: event({ id: 'om_ac33_plain', chat: 'oc_e2e_group', chatType: 'group' }),
      })
      const mid = await snapshot()
      await fetch(`${BASE}/webhook/lark/${BOT}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: event({ id: 'om_ac33_at', chat: 'oc_e2e_group', chatType: 'group', mention: true }),
      })
      const after = await snapshot()
      const plain = mid.filter((t) => !before.some((b) => b.id === t.id))
      const at = after.filter((t) => !mid.some((b) => b.id === t.id))
      check('AC-3.3', plain.length === 0 && at.length === 1, `群聊未@ -> ${plain.length} 条；@ -> ${at.length} 条`)
    }

    // AC-7.1：经飞书创建的 Task 带 OriginBotID 并持久化。
    {
      const all = await snapshot()
      const botTasks = all.filter((t) => t.origin_bot_id === BOT)
      check('AC-7.1', botTasks.length >= 1, `origin_bot_id=${BOT} 的任务数=${botTasks.length}（GET /api/tasks 回显）`)
    }
  } finally {
    child.kill('SIGTERM')
    await new Promise((r) => setTimeout(r, 200))
    if (child.exitCode === null) child.kill('SIGKILL')
    const logPath = join(HOME, 'server.log')
    writeFileSync(logPath, log)
    console.log(`[e2e-backend] 服务日志：${logPath}`)
  }

  const failed = results.filter((r) => !r.ok)
  console.log(`\n[e2e-backend] 汇总：${results.length - failed.length}/${results.length} PASS`)
  console.log(`总评：${failed.length === 0 ? 'PASS' : 'FAIL'}`)
  process.exit(failed.length === 0 ? 0 : 1)
}

main().catch((e) => {
  console.error('[e2e-backend] 异常：', e)
  process.exit(2)
})
