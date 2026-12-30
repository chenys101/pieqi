#!/usr/bin/env node
// 员工 P1-D / TK-20 · 上下文检查器与轨迹导出真机 e2e（AC-2.2 / AC-23.1 / AC-23.4 / AC-23.5）
//
// 覆盖：emp-context 抽屉只读聚合（注入 prompt 全块 / 工具 / MCP / 沙箱 / 渠道 / 记忆 / 活动），
// 绑定当前员工 + 会话 + owner；预览 = 注入逐字一致；同员工两会话切换不串台；
// 去记忆 tab 跳转；轨迹导出 UI 显示每段耗时。
// 隔离纪律：独立 PIEQI_HOME + 端口 3218 跑真实 pieqi 二进制；不连 :3000、不读写 ~/.pieqi。
// 用法：node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs

import { mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { launchE2EBrowser } from './lib/isolated-host.mjs'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  startServer,
  overflow,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3218)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-context-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-context-proj'))
const BOT = 'e2e-ctx'

const { check, finish } = makeChecker('[context] ')

const now = Date.now()
const iso = (ms) => new Date(ms).toISOString()
const ago = (sec) => iso(now - sec * 1000)

function seedMemoryFiles(home) {
  const root = join(home, 'bots', BOT, 'memory')
  mkdirSync(join(root, 'memory'), { recursive: true })
  writeFileSync(join(root, 'SOUL.md'), '## 人设\n你是上下文检查器员工。\n')
  writeFileSync(join(root, 'PROFILE.md'), '## TEAM\n团队规则：数字必须带来源\n')
  writeFileSync(join(root, 'MEMORY.md'), '## TEAM\n团队规则：数字必须带来源\n')
  writeFileSync(join(root, 'memory', '2026-12-30.md'), '- 今天检查了上下文\n')
}

function seedContextTasks(home) {
  const dbPath = join(home, 'tasks', 'pieqi.db')
  const db = new DatabaseSync(dbPath)
  db.exec(`
CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY,
  requirement_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT '',
  project_path TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_requirement ON tasks(requirement_id);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);
`)
  const stmt = db.prepare(`
INSERT INTO tasks (id, requirement_id, status, role, project_path, created_at, updated_at, payload)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  requirement_id=excluded.requirement_id,
  status=excluded.status,
  role=excluded.role,
  project_path=excluded.project_path,
  created_at=excluded.created_at,
  updated_at=excluded.updated_at,
  payload=excluded.payload
`)
  const insert = (t) => {
    const createdMs = Date.parse(t.created_at)
    const updatedMs = Date.parse(t.updated_at)
    const payload = {
      id: t.id,
      source: 'im',
      status: t.status,
      project_id: 'proj',
      project_path: PROJ,
      worktree_path: PROJ,
      claude_session_id: '',
      prompt: t.prompt || t.title,
      title: t.title,
      model: '',
      origin_channel: 'web',
      origin_bot_id: BOT,
      origin_chat_id: t.chatId,
      origin_identity: 'admin',
      logical_task_id: t.id,
      attempt: 1,
      created_at: t.created_at,
      updated_at: t.updated_at,
      finished_at: t.finished_at,
      events: t.events || [],
    }
    stmt.run(
      t.id,
      '',
      t.status,
      '',
      PROJ,
      BigInt(createdMs) * 1_000_000n,
      BigInt(updatedMs) * 1_000_000n,
      JSON.stringify(payload),
    )
  }

  insert({
    id: 't-ctx-a',
    title: '会话 A · 自选股',
    chatId: 'conv-a',
    status: 'completed',
    created_at: ago(120),
    updated_at: ago(110),
    finished_at: ago(110),
    events: [
      { seq: 1, type: 'user', text: '会话 A 的问题', at: ago(120) },
      { seq: 2, type: 'thinking', text: '先查持仓', at: ago(119) },
      {
        seq: 3,
        type: 'tool_use',
        tool_name: 'query_holdings',
        tool_use_id: 'tu-a',
        input: { account: 'self' },
        at: ago(118),
      },
      {
        seq: 4,
        type: 'tool_result',
        tool_name: 'query_holdings',
        tool_use_id: 'tu-a',
        result: '{"holdings":["红利ETF"]}',
        at: ago(117.5),
      },
      { seq: 5, type: 'text', text: '会话 A 的回答', at: ago(117) },
    ],
  })
  insert({
    id: 't-ctx-b',
    title: '会话 B · 年报',
    chatId: 'conv-b',
    status: 'completed',
    created_at: ago(80),
    updated_at: ago(70),
    finished_at: ago(70),
    events: [
      { seq: 1, type: 'user', text: '会话 B 的问题', at: ago(80) },
      { seq: 2, type: 'text', text: '会话 B 的回答', at: ago(79) },
    ],
  })
  db.close()
}

async function apiJson(base, path, init) {
  const res = await fetch(`${base}${path}`, init)
  const text = await res.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    /* 非 JSON */
  }
  return { status: res.status, json, text }
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [
      defaultBot(BOT, '上下文 · 小派', {
        sys_prompt: '只答可溯源数字',
        exec_config: { agent: 'no-such-agent', model: 'model-a', sandbox: true },
      }),
    ],
  })
  seedMemoryFiles(HOME)
  seedContextTasks(HOME)

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // ---- 真实配置准备：MCP 注册 + 绑定；个人记忆按 owner 隔离写入 ----
    const mcpCreate = await apiJson(base, '/api/mcp-servers', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: 'ctx-mcp',
        transport: 'stdio',
        command: 'node',
        args: [],
        readonly_tools: ['read_quote'],
        tools: [{ name: 'read_quote', description: '读行情', readonly: true }],
      }),
    })
    const mcpId = mcpCreate.json?.server?.id || 'ctx-mcp'
    check('AC-23.1', mcpCreate.status === 200 && !!mcpCreate.json?.server?.id, `MCP 注册 status=${mcpCreate.status} id=${mcpId}`)

    const patch = await apiJson(base, `/api/bots/${BOT}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        exec_config: {
          agent: 'no-such-agent',
          model: 'model-a',
          project_path: PROJ,
          conversation_enabled: true,
          allowed_users: ['ou_user'],
          sandbox: true,
          mcp_servers: [mcpId],
        },
      }),
    })
    check('AC-23.1', patch.status === 200, `绑定 MCP 到员工 status=${patch.status}`)

    const memEntry = (ownerKey, text) =>
      apiJson(base, `/api/bots/${BOT}/memory/entries`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text, owner_key: ownerKey }),
      })
    await memEntry('web:admin', '管理员私有记忆：只看红利')
    await memEntry('lark:ou_other', '别人的私有记忆：不应出现')

    // ---- API 面：上下文聚合全字段 / 作用域隔离 / 预览与注入逐字一致 ----
    const ctxPath = (conv) =>
      `/api/bots/${BOT}/context?conversationId=${conv}&owner_key=web:admin`
    const prevPath = (conv) =>
      `/api/bots/${BOT}/prompt-preview?conversationId=${conv}&owner_key=web:admin&channel=web&chat_type=p2p`
    const ctxA = await apiJson(base, ctxPath('conv-a'))
    const prevA = await apiJson(base, prevPath('conv-a'))
    const a = ctxA.json ?? {}
    const blocksA = a.prompt?.blocks ?? []
    const layersA = blocksA.map((b) => b.layer)
    check(
      'AC-23.1',
      ctxA.status === 200 &&
        a.read_only === true &&
        a.bot_id === BOT &&
        a.scope?.conversationId === 'conv-a' &&
        a.scope?.owner_key === 'web:admin' &&
        ['L1', 'L3', 'CTX', 'MCP', 'MEM'].every((l) => layersA.includes(l)) &&
        a.tools?.agent === 'no-such-agent' &&
        a.tools?.model === 'model-a' &&
        (a.tools?.mcp_bindings ?? []).some((m) => m.name === 'ctx-mcp') &&
        (a.tools?.readonly_mcp_tools ?? []).includes('mcp__ctx-mcp__read_quote') &&
        a.sandbox?.enabled === true &&
        a.channel?.bound === true &&
        (a.memory?.files ?? []).some((f) => f.name === 'MEMORY.md') &&
        a.activity?.total === 2 &&
        (a.activity?.recent ?? []).some((it) => it.id === 't-ctx-a') &&
        (a.activity?.recent ?? []).some((it) => it.id === 't-ctx-b'),
      `context API 聚合 layers=${layersA.join('/')} mcp=${(a.tools?.mcp_bindings ?? []).map((m) => m.name).join(',')} sandbox=${a.sandbox?.enabled} channelBound=${a.channel?.bound} files=${a.memory?.count} activity=${a.activity?.total}`,
    )
    const ctxAText = blocksA.find((b) => b.layer === 'CTX')?.text ?? ''
    const personalA = blocksA.find((b) => b.layer === 'MEM' && b.source.includes('个人记忆'))?.text ?? ''
    check(
      'AC-2.2',
      ctxAText.includes('会话：conv-a') &&
        !ctxAText.includes('conv-b') &&
        personalA.includes('管理员私有记忆') &&
        !personalA.includes('别人的私有记忆'),
      `会话 A 作用域 CTX/owner 个人记忆隔离 personal=${personalA.slice(0, 30)}`,
    )
    check(
      'AC-2.2',
      prevA.status === 200 &&
        typeof prevA.json?.prompt === 'string' &&
        prevA.json.prompt === a.prompt?.prompt &&
        prevA.json.prompt.length > 0,
      `预览与注入逐字一致 conv-a len=${a.prompt?.prompt?.length}/${prevA.json?.prompt?.length}`,
    )

    const ctxB = await apiJson(base, ctxPath('conv-b'))
    const prevB = await apiJson(base, prevPath('conv-b'))
    const b = ctxB.json ?? {}
    const ctxBText = (b.prompt?.blocks ?? []).find((x) => x.layer === 'CTX')?.text ?? ''
    check(
      'AC-2.2',
      ctxB.status === 200 &&
        ctxBText.includes('会话：conv-b') &&
        !ctxBText.includes('conv-a') &&
        ctxBText !== ctxAText &&
        b.prompt?.prompt !== a.prompt?.prompt,
      `同员工两会话 CTX 不串台 A!=B -> B=${ctxBText.split('\n').filter((l) => l.startsWith('会话')).join('')}`,
    )
    check(
      'AC-2.2',
      prevB.status === 200 && prevB.json?.prompt === b.prompt?.prompt,
      `切换会话后预览仍与注入一致 conv-b len=${b.prompt?.prompt?.length}/${prevB.json?.prompt?.length}`,
    )

    // ---- 浏览器：抽屉展示 / 绑定 / 切换会话 / 跳转记忆 / 轨迹耗时 ----
    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })
    await page.route('**/api/agents/no-such-agent/models', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ agent: 'no-such-agent', models: [], modes: [] }),
      }),
    )
    const ctxRequests = []
    const prevRequests = []
    const ctxBodies = []
    const prevBodies = []
    const capture = async (route, urls, bodies) => {
      const url = route.request().url()
      urls.push(url)
      const res = await route.fetch()
      const body = await res.text()
      let json = null
      try {
        json = JSON.parse(body)
      } catch {
        /* 非 JSON */
      }
      bodies.push({ url, json })
      await route.fulfill({ response: res, body })
    }
    await page.route(`**/api/bots/${BOT}/context*`, (route) => capture(route, ctxRequests, ctxBodies))
    await page.route(`**/api/bots/${BOT}/prompt-preview*`, (route) => capture(route, prevRequests, prevBodies))

    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-a"]').waitFor()

    // 选会话 A -> 打开上下文抽屉
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-a"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    await page.locator('[data-testid="open-context-btn"]').click()
    const drawer = page.locator('[data-testid="emp-context"]')
    await drawer.waitFor()
    await page.locator('[data-testid="emp-context-block"]').first().waitFor()
    await page.locator('[data-testid="emp-context-preview"]').waitFor()

    check(
      'AC-23.1',
      (await drawer.getAttribute('data-bot-id')) === BOT &&
        (await drawer.getAttribute('data-conversation-id')) === 'conv-a' &&
        (await drawer.getAttribute('data-owner-key')) === 'web:admin',
      `抽屉绑定员工/会话/owner = ${await drawer.getAttribute('data-bot-id')}/${await drawer.getAttribute('data-conversation-id')}/${await drawer.getAttribute('data-owner-key')}`,
    )
    const scopeText = (await page.locator('[data-testid="emp-context-scope"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-23.1',
      scopeText.includes('上下文 · 小派') && scopeText.includes('conv-a') && scopeText.includes('web:admin'),
      `作用域文案=${scopeText}`,
    )

    const blockCount = await page.locator('[data-testid="emp-context-block"]').count()
    const blockLayers = await page.locator('[data-testid="emp-context-block"]').evaluateAll((els) =>
      els.map((el) => ({
        layer: el.getAttribute('data-layer'),
        text: el.querySelector('pre')?.textContent || '',
      })),
    )
    const ctxBlockText = blockLayers.find((x) => x.layer === 'CTX')?.text || ''
    check(
      'AC-23.1',
      blockCount === blocksA.length &&
        ['L1', 'L3', 'CTX', 'MCP', 'MEM'].every((l) => blockLayers.some((x) => x.layer === l)) &&
        ctxBlockText.includes('会话：conv-a') &&
        !ctxBlockText.includes('conv-b'),
      `注入 prompt 全块 ${blockCount} 个 layers=${blockLayers.map((x) => x.layer).join('/')} CTX含conv-a`,
    )

    const toolsText = (await page.locator('[data-testid="emp-context-tools"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-23.1',
      toolsText.includes('no-such-agent') &&
        toolsText.includes('model-a') &&
        toolsText.includes('ctx-mcp') &&
        toolsText.includes('mcp__ctx-mcp__read_quote'),
      `工具/MCP 区块=${toolsText.slice(0, 120)}`,
    )
    check(
      'AC-23.1',
      (await page.locator('[data-testid="emp-context-sandbox"]').getAttribute('data-enabled')) === 'true' &&
        (await page.locator('[data-testid="emp-context-channel"]').getAttribute('data-bound')) === 'true',
      `沙箱=${await page.locator('[data-testid="emp-context-sandbox"]').getAttribute('data-enabled')} 渠道绑定=${await page.locator('[data-testid="emp-context-channel"]').getAttribute('data-bound')}`,
    )
    const memText = (await page.locator('[data-testid="emp-context-memory"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-23.1',
      memText.includes('SOUL.md') && memText.includes('PROFILE.md') && memText.includes('MEMORY.md'),
      `记忆文件清单=${memText.slice(0, 120)}`,
    )
    const activityCount = await page.locator('[data-testid="emp-context-activity-item"]').count()
    const activityText = (await page.locator('[data-testid="emp-context-activity"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-23.1',
      activityCount === 2 && activityText.includes('t-ctx-a') && activityText.includes('t-ctx-b'),
      `最近活动 ${activityCount} 条=${activityText.slice(0, 100)}`,
    )

    const previewTextA = await page.locator('[data-testid="emp-context-preview"]').textContent()
    const matchTextA = (await page.locator('[data-testid="emp-context-preview-match"]').textContent()).trim()
    const uiCtxA = [...ctxBodies].reverse().find((x) => x.url.includes('conversationId=conv-a'))?.json
    const uiPrevA = [...prevBodies].reverse().find((x) => x.url.includes('conversationId=conv-a'))?.json
    check(
      'AC-23.1',
      previewTextA === uiPrevA?.prompt &&
        previewTextA === uiCtxA?.prompt?.prompt &&
        matchTextA.includes('逐字一致'),
      `UI 预览=注入（逐字） match=${matchTextA} len=${previewTextA.length}`,
    )
    check(
      'AC-2.2',
      ctxRequests.some((u) => u.includes('conversationId=conv-a') && u.includes('owner_key=web%3Aadmin')) &&
        prevRequests.some((u) => u.includes('conversationId=conv-a') && u.includes('owner_key=web%3Aadmin')),
      `请求携带作用域 context=${ctxRequests.length} preview=${prevRequests.length}`,
    )

    // 只读：打开检查器不改任务 / 记忆文件
    const tasksBefore = (await apiJson(base, '/api/tasks')).json
    const flatCount = (r) => (r?.projects ?? []).flatMap((p) => p.tasks ?? []).length
    await page.locator('[data-testid="emp-context-close"]').click()
    await drawer.waitFor({ state: 'detached' })
    const tasksAfter = (await apiJson(base, '/api/tasks')).json
    check(
      'AC-23.1',
      flatCount(tasksBefore) === flatCount(tasksAfter) && flatCount(tasksAfter) === 2,
      `只读不改任务数=${flatCount(tasksAfter)}`,
    )

    // 同员工切换会话 B -> 重开抽屉不串台
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-b"]').click()
    await page.waitForFunction(() =>
      document.querySelector('[data-testid="chat-title"]')?.textContent?.includes('会话 B'),
    )
    await page.locator('[data-testid="open-context-btn"]').click()
    await drawer.waitFor()
    await page.locator('[data-testid="emp-context-preview"]').waitFor()
    await page.waitForFunction(() =>
      document.querySelector('[data-testid="emp-context"]')?.getAttribute('data-conversation-id') === 'conv-b',
    )
    const scopeTextB = (await page.locator('[data-testid="emp-context-scope"]').textContent()).replace(/\s+/g, ' ')
    const blockLayersB = await page.locator('[data-testid="emp-context-block"]').evaluateAll((els) =>
      els.map((el) => ({ layer: el.getAttribute('data-layer'), text: el.querySelector('pre')?.textContent || '' })),
    )
    const ctxBlockTextB = blockLayersB.find((x) => x.layer === 'CTX')?.text || ''
    const previewTextB = await page.locator('[data-testid="emp-context-preview"]').textContent()
    const matchTextB = (await page.locator('[data-testid="emp-context-preview-match"]').textContent()).trim()
    const uiCtxB = [...ctxBodies].reverse().find((x) => x.url.includes('conversationId=conv-b'))?.json
    const uiPrevB = [...prevBodies].reverse().find((x) => x.url.includes('conversationId=conv-b'))?.json
    check(
      'AC-2.2',
      scopeTextB.includes('conv-b') &&
        !scopeTextB.includes('conv-a') &&
        ctxBlockTextB.includes('会话：conv-b') &&
        !ctxBlockTextB.includes('conv-a') &&
        previewTextB === uiPrevB?.prompt &&
        previewTextB === uiCtxB?.prompt?.prompt &&
        matchTextB.includes('逐字一致') &&
        previewTextB !== previewTextA,
      `会话 B 抽屉随作用域切换不串台 CTX=${ctxBlockTextB.split('\n').filter((l) => l.startsWith('会话')).join('')}`,
    )
    check(
      'AC-2.2',
      ctxRequests.some((u) => u.includes('conversationId=conv-b') && u.includes('owner_key=web%3Aadmin')) &&
        prevRequests.some((u) => u.includes('conversationId=conv-b') && u.includes('owner_key=web%3Aadmin')),
      '切换会话后重新请求携带 conv-b + owner',
    )

    // 去记忆 tab 跳转
    await page.locator('[data-testid="context-jump-memory"]').click()
    await page.locator('[data-testid="memory-files"]').waitFor()
    check(
      'AC-23.4',
      (await page.locator('[data-testid="emp-context"]').count()) === 0 &&
        (await page.locator('[data-testid="memory-files"]').count()) === 1,
      '检查器「去记忆 tab」跳到记忆页且抽屉关闭',
    )

    // 回到对话 A，打开轨迹：UI 显示每段耗时
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-a"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    const trajApi = await apiJson(base, `/api/bots/${BOT}/trajectory?task_id=t-ctx-a&format=json`)
    const segs = trajApi.json?.segments ?? []
    await page.locator('[data-testid="chat-trajectory"]').click()
    await page.locator('[data-testid="emp-trajectory"]').waitFor()
    await page.locator('[data-testid="trajectory-seg"]').first().waitFor()
    const segCount = await page.locator('[data-testid="trajectory-seg"]').count()
    const durations = await page.locator('[data-testid="trajectory-seg-duration"]').allTextContents()
    const expected = segs.map((s) => `耗时 ${(s.duration_ms / 1000).toFixed(1)}s`)
    check(
      'AC-23.5',
      trajApi.status === 200 &&
        segCount === segs.length &&
        segCount >= 5 &&
        JSON.stringify(durations.map((s) => s.trim())) === JSON.stringify(expected) &&
        durations.every((t) => t.includes('耗时')),
      `轨迹 ${segCount} 段每段耗时 UI=${durations.map((s) => s.trim()).join(' / ')} API=${expected.join(' / ')}`,
    )
    check(
      'AC-23.5',
      (await page.locator('[data-testid="trajectory-download"]').count()) === 1,
      '轨迹 UI 提供纯文本下载入口',
    )

    // 无横向溢出 + JS-0
    const ov = await overflow(page)
    check('AC-23.1', ov.doc <= 0 && ov.body <= 0, `1366 轨迹弹窗横向溢出=${JSON.stringify(ov)}`)
    check('JS-0', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
  } finally {
    if (browser) await browser.close()
    if (srv?.child) srv.child.kill()
  }

  process.exit(finish())
}

main().catch((e) => {
  console.error('[context] 环境/启动失败:', e.message)
  process.exit(2)
})
