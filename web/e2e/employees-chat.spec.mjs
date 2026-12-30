#!/usr/bin/env node
// 员工 P1-D / TK-18 · 员工对话 + 对话偏好真机 e2e（AC-22.1 / AC-22.3 / AC-22.4 / AC-22.7 / AC-28.1）
//
// 覆盖：会话列表分组 / 置顶 / 新建入口、头部字段（员工/就绪/沙箱/会话 ID/模型/上下文/轨迹）、
// 分段渲染（思考折叠 + 耗时、工具卡 + 详情弹窗完整载荷、正文、状态徽标、复制、刷新保留）、
// 输入区（Enter/Shift+Enter、空消息拦截、字符计数、模型切换、建议芯片作用于记忆 PERSONAL）、
// 内嵌审批卡（L2 允许 / L3 需 PWA）、阶段提示、设置页对话偏好（默认开、仅渲染）。
// 隔离纪律：独立 PIEQI_HOME + 端口 3215 跑真实 pieqi 二进制；不连 :3000、不读写 ~/.pieqi。
// 用法：node web/e2e/employees-chat.spec.mjs

import { mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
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

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3215)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-chat-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-chat-proj'))
const BOT = 'e2e-chat'

const { check, finish } = makeChecker('[chat] ')

const now = Date.now()
const iso = (ms) => new Date(ms).toISOString()
const ago = (sec) => iso(now - sec * 1000)
const localDay = (offsetDays, hour = 10) => {
  const d = new Date(now)
  d.setDate(d.getDate() - offsetDays)
  d.setHours(hour, 0, 0, 0)
  return d.getTime()
}

function seedChatTasks(home) {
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
      prompt: t.prompt || t.title || t.id,
      title: t.title || t.id,
      model: t.model || '',
      origin_channel: t.channel || 'web',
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

  // 1) 今天：分段齐全（思考 + 工具调用/结果 + 正文）
  insert({
    id: 't-chat-today',
    title: '自选股复盘',
    chatId: 'conv-today',
    status: 'completed',
    prompt: '我的自选股有哪些？',
    model: 'model-a',
    created_at: ago(6),
    updated_at: ago(4),
    finished_at: ago(4),
    events: [
      { seq: 1, type: 'user', text: '我的自选股有哪些？', at: ago(6) },
      { seq: 2, type: 'thinking', text: '先查询持仓工具，确认账户类型。', at: ago(5.8) },
      {
        seq: 3,
        type: 'tool_use',
        tool_name: 'query_holdings',
        tool_use_id: 'tu-1',
        input: { account: 'self' },
        at: ago(5.5),
      },
      {
        seq: 4,
        type: 'tool_result',
        tool_name: 'query_holdings',
        tool_use_id: 'tu-1',
        result: '{"holdings":["红利ETF","沪深300","纳指ETF"]}',
        at: ago(4.8),
      },
      { seq: 5, type: 'text', text: '你的自选股共 3 只：红利ETF、沪深300、纳指ETF。', at: ago(4.3) },
    ],
  })

  // 2) 昨天
  const y = localDay(1, 10)
  insert({
    id: 't-chat-yesterday',
    title: '年报摘要',
    chatId: 'conv-yesterday',
    status: 'completed',
    prompt: '帮我读一下年报',
    created_at: iso(y),
    updated_at: iso(y + 5000),
    finished_at: iso(y + 5000),
    events: [
      { seq: 1, type: 'user', text: '帮我读一下年报', at: iso(y) },
      { seq: 2, type: 'text', text: '年报摘要已整理。', at: iso(y + 4000) },
    ],
  })

  // 3) 近 7 天（4 天前）
  const w = localDay(4, 9)
  insert({
    id: 't-chat-week',
    title: '周报整理',
    chatId: 'conv-week',
    status: 'completed',
    prompt: '整理一下本周周报',
    created_at: iso(w),
    updated_at: iso(w + 5000),
    finished_at: iso(w + 5000),
    events: [
      { seq: 1, type: 'user', text: '整理一下本周周报', at: iso(w) },
      { seq: 2, type: 'text', text: '本周完成 3 项。', at: iso(w + 4000) },
    ],
  })

  // 4) 进行中（阶段提示 chat-phase）
  insert({
    id: 't-chat-live',
    title: '生成中的会话',
    chatId: 'conv-live',
    status: 'pending',
    prompt: '帮我盯盘',
    created_at: ago(1),
    updated_at: ago(1),
    finished_at: null,
    events: [{ seq: 1, type: 'user', text: '帮我盯盘', at: ago(1) }],
  })

  // 5) 审批会话占位（详情由 Playwright route 返回 waiting_input 夹具）
  insert({
    id: 't-chat-approval',
    title: '审批会话',
    chatId: 'conv-approval',
    status: 'failed',
    prompt: '跑一下脚本',
    created_at: ago(120),
    updated_at: ago(110),
    finished_at: ago(110),
    events: [{ seq: 1, type: 'user', text: '跑一下脚本', at: ago(120) }],
  })

  // 6) L3 审批会话占位
  insert({
    id: 't-chat-l3',
    title: 'L3 审批会话',
    chatId: 'conv-l3',
    status: 'failed',
    prompt: '删除临时目录',
    created_at: ago(130),
    updated_at: ago(125),
    finished_at: ago(125),
    events: [{ seq: 1, type: 'user', text: '删除临时目录', at: ago(130) }],
  })

  db.close()
}

function personalMemoryFiles(home) {
  const root = join(home, 'bots', BOT, 'memory', 'owners')
  const out = []
  const walk = (dir) => {
    let entries = []
    try {
      entries = readdirSync(dir)
    } catch {
      return
    }
    for (const name of entries) {
      const p = join(dir, name)
      let st
      try {
        st = statSync(p)
      } catch {
        continue
      }
      if (st.isDirectory()) walk(p)
      else out.push(p)
    }
  }
  walk(root)
  return out
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, '对话 · 小派', { exec_config: { sandbox: true, agent: 'no-such-agent' } })],
  })
  seedChatTasks(HOME)

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    browser = await launchE2EBrowser()
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    await ctx.grantPermissions(['clipboard-read', 'clipboard-write'])
    const page = await ctx.newPage()
    const pageErrors = []
    let expectApprovalReject = false
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() !== 'error') return
      const t = m.text()
      if (expectApprovalReject && /status of (403|409)/.test(t)) return
      pageErrors.push(t)
    })

    // 模型清单夹具（避免真实探测 agent 进程）
    await page.route('**/api/agents/no-such-agent/models', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          agent: 'no-such-agent',
          models: [
            { value: 'model-a', name: '模型 A' },
            { value: 'model-b', name: '模型 B' },
          ],
          modes: [],
        }),
      }),
    )

    // 审批会话详情夹具（真实 TaskStore.load 会把 waiting_input(approval) 归一为 failed）
    const approvalState = {
      't-chat-approval': {
        status: 'waiting_input',
        risk: 'L2',
        decisionId: 'dec-l2',
        summary: '执行 npm run test',
        tool: 'Bash',
      },
      't-chat-l3': {
        status: 'waiting_input',
        risk: 'L3',
        decisionId: 'dec-l3',
        summary: '删除临时目录 /tmp/x',
        tool: 'Bash',
      },
    }
    const decisionRequests = []

    const approvalTaskFixture = (id) => {
      const st = approvalState[id]
      const isL2 = id === 't-chat-approval'
      const decided = st.status !== 'waiting_input'
      const t0 = isL2 ? now - 120_000 : now - 130_000
      return {
        id,
        source: 'im',
        status: decided ? 'completed' : st.status,
        project_id: 'proj',
        project_path: PROJ,
        worktree_path: PROJ,
        claude_session_id: '',
        prompt: isL2 ? '跑一下脚本' : '删除临时目录',
        title: isL2 ? '审批会话' : 'L3 审批会话',
        origin_channel: 'web',
        origin_bot_id: BOT,
        origin_chat_id: isL2 ? 'conv-approval' : 'conv-l3',
        origin_identity: 'admin',
        created_at: iso(t0),
        updated_at: iso(t0 + 5000),
        finished_at: iso(t0 + 5000),
        events: [
          { seq: 1, type: 'user', text: isL2 ? '跑一下脚本' : '删除临时目录', at: iso(t0) },
          ...(decided
            ? [{ seq: 2, type: 'text', text: isL2 ? '已处理' : '已拒绝', at: iso(t0 + 4000) }]
            : []),
        ],
        current_decision: decided
          ? undefined
          : {
              id: st.decisionId,
              kind: 'approval',
              tool_name: st.tool,
              risk: st.risk,
              summary: st.summary,
              options: ['approve', 'deny'],
              created_at: iso(t0 + 1000),
            },
      }
    }

    await page.route('**/api/tasks/*', async (route) => {
      const req = route.request()
      const url = new URL(req.url())
      const m = /^\/api\/tasks\/([^/]+)$/.exec(url.pathname)
      if (req.method() === 'GET' && m && approvalState[m[1]]) {
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify(approvalTaskFixture(m[1])),
        })
      }
      return route.continue()
    })

    await page.route('**/api/bots/e2e-chat/chat/decision', async (route) => {
      const req = route.request()
      const body = JSON.parse(req.postData() || '{}')
      decisionRequests.push(body)
      if (body.task_id === 't-chat-l3') {
        return route.fulfill({
          status: 403,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: false,
            status: 'rejected',
            error: 'L3 破坏性操作，文字审批不可豁免：请打开 PWA 人工处理。',
            code: 'pwa_required',
            task_id: 't-chat-l3',
            decision_id: 'dec-l3',
            action: { label: '打开 PWA 人工审批', route: '/sessions/t-chat-l3' },
          }),
        })
      }
      approvalState['t-chat-approval'].status = body.choice === 'deny' ? 'rejected' : 'approved'
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          ok: true,
          code: body.choice === 'deny' ? 'denied' : 'approved',
          reply: body.choice === 'deny' ? '已拒绝任务' : '已批准任务',
          task_id: body.task_id,
          decision_id: body.decision_id,
          already_settled: false,
        }),
      })
    })

    // ---- 进入员工详情 -> 对话 tab ----
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-config"]').waitFor()
    const tabText = (await page.locator('[data-testid="emp-tab-chat"]').textContent()).trim()
    check('AC-22.1', tabText === '对话', `员工详情第三个 tab 文案=${tabText}`)
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    await page.locator('[data-testid="chat-conv-list"]').waitFor()
    await page.locator('[data-testid="chat-conv-row"]').first().waitFor()

    // ---- AC-22.1 会话列表分组 + 头部字段 ----
    const groupLabels = await page.locator('[data-testid="chat-conv-group"]').allTextContents()
    const groupsText = groupLabels.map((s) => s.trim()).join('/')
    check(
      'AC-22.1',
      ['今天', '昨天', '近 7 天'].every((g) => groupsText.includes(g)),
      `会话日期分组=${groupsText}`,
    )
    const convListText = (await page.locator('[data-testid="chat-conv-list"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-22.1',
      convListText.includes('对话 · 小派') &&
        convListText.includes('自选股复盘') &&
        convListText.includes('年报摘要') &&
        convListText.includes('周报整理') &&
        convListText.includes('条') &&
        (await page.locator('[data-testid="chat-new"]').count()) === 1,
      `会话列表字段（员工/标题/消息数/时间/新建）=${convListText.slice(0, 160)}`,
    )

    // 置顶分组
    await page
      .locator('[data-testid="chat-conv-row"][data-conv="conv-today"] [data-testid="chat-pin"]')
      .click()
    await page.waitForFunction(() => document.body.innerText.includes('置顶'))
    const groupWithPin = (await page.locator('[data-testid="chat-conv-group"]').allTextContents())
      .map((s) => s.trim())
      .join('/')
    check('AC-22.1', groupWithPin.includes('置顶'), `置顶分组=${groupWithPin}`)

    // 头部字段（选中今天的会话）
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-today"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    const headerText = (await page.locator('[data-testid="chat-panel"] header').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-22.1',
      headerText.includes('对话 · 小派') &&
        headerText.includes('就绪') &&
        headerText.includes('沙箱') &&
        headerText.includes('会话 conv-today') &&
        headerText.includes('owner web:admin'),
      `对话头字段=${headerText}`,
    )
    check(
      'AC-22.1',
      (await page.locator('[data-testid="chat-model"]').count()) === 1 &&
        (await page.locator('[data-testid="open-context-btn"]').count()) === 1 &&
        (await page.locator('[data-testid="chat-trajectory"]').count()) === 1,
      '头部模型切换 / 上下文 / 轨迹入口齐备',
    )

    // ---- AC-22.3 分段渲染 ----
    // 等待已落盘消息替换「生成中…」占位，避免首条占位气泡竞态
    await page.locator('[data-testid="chat-msg-ai"]').filter({ hasText: '你的自选股共 3 只' }).first().waitFor()
    const aiText = (await page.locator('[data-testid="chat-msg-ai"]').first().textContent()).replace(/\s+/g, ' ')
    check(
      'AC-22.3',
      aiText.includes('Web 对话') &&
        aiText.includes('已深度思考（用时') &&
        aiText.includes('query_holdings') &&
        aiText.includes('完成') &&
        aiText.includes('你的自选股共 3 只'),
      `AI 分段渲染=${aiText.slice(0, 180)}`,
    )
    const thinkingToggle = page.locator('[data-testid="chat-thinking-toggle"]').first()
    const thinkingBodyBefore = await page.locator('[data-testid="chat-thinking-body"]').count()
    await thinkingToggle.click()
    await page.locator('[data-testid="chat-thinking-body"]').first().waitFor()
    const thinkingText = (await page.locator('[data-testid="chat-thinking-body"]').first().textContent()).trim()
    check(
      'AC-22.3',
      thinkingBodyBefore === 0 && thinkingText.includes('先查询持仓工具'),
      `思考默认折叠、点击展开（折叠前 body=${thinkingBodyBefore}）=${thinkingText.slice(0, 40)}`,
    )

    // 工具卡 + 详情弹窗完整载荷 + 复制 + 状态徽标
    const toolCardText = (await page.locator('[data-testid="chat-tool-card"]').first().textContent()).replace(/\s+/g, ' ')
    check(
      'AC-22.3',
      toolCardText.includes('query_holdings') &&
        toolCardText.includes('参数：') &&
        toolCardText.includes('结果：') &&
        toolCardText.includes('耗时'),
      `工具卡=${toolCardText.slice(0, 160)}`,
    )
    await page.locator('[data-testid="chat-tool-open"]').first().click()
    await page.locator('[data-testid="emp-tool-detail"]').waitFor()
    const detailText = (await page.locator('[data-testid="emp-tool-detail"]').textContent()).replace(/\s+/g, ' ')
    const detailInput = (await page.locator('[data-testid="tool-detail-input"]').textContent()).trim()
    const detailResult = (await page.locator('[data-testid="tool-detail-result"]').textContent()).trim()
    check(
      'AC-22.3',
      detailInput.includes('"account":"self"') &&
        detailResult.includes('红利ETF') &&
        detailResult.includes('沪深300') &&
        detailResult.includes('纳指ETF') &&
        detailText.includes('完成'),
      `工具详情完整载荷 input=${detailInput} result=${detailResult}`,
    )
    await page.locator('[data-testid="tool-detail-copy"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="tool-detail-copy"]')?.textContent?.includes('已复制'),
    )
    const copiedTool = (await page.locator('[data-testid="tool-detail-copy"]').textContent()).trim()
    check('AC-22.3', copiedTool.includes('已复制'), `工具详情复制反馈=${copiedTool}`)
    await page.locator('[data-testid="tool-detail-close"]').click()
    await page.waitForFunction(() => !document.querySelector('[data-testid="emp-tool-detail"]'))

    // 正文气泡复制 + 状态徽标 + 每段耗时
    const statusBadge = (await page.locator('[data-testid="chat-status-badge"]').first().textContent()).trim()
    await page.locator('[data-testid="chat-copy"]').first().click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="chat-copy"]')?.textContent?.includes('已复制'),
    )
    const copyLabel = (await page.locator('[data-testid="chat-copy"]').first().textContent()).trim()
    const segDurationCount = await page.locator('[data-testid="chat-seg-duration"]').count()
    check(
      'AC-22.3',
      statusBadge === '完成' && copyLabel.includes('已复制') && segDurationCount >= 1,
      `状态徽标=${statusBadge} 复制=${copyLabel} 每段耗时段=${segDurationCount}`,
    )

    // 阶段提示（选中进行中会话）
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-live"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="chat-phase"]')?.textContent?.includes('生成中'),
    )
    const phaseText = (await page.locator('[data-testid="chat-phase"]').textContent()).trim()
    check('AC-22.3', phaseText.includes('生成中') && phaseText.includes('已用时'), `阶段提示=${phaseText}`)

    // 刷新保留：先回到今天的会话（持久化选中），刷新后重新点开员工→对话，已落盘消息仍在
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-today"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    await page.reload({ waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    const afterReload = (await page.locator('[data-testid="chat-panel"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-22.3',
      afterReload.includes('自选股复盘') &&
        afterReload.includes('query_holdings') &&
        afterReload.includes('你的自选股共 3 只'),
      `刷新后已落盘消息仍在=${afterReload.slice(0, 120)}`,
    )

    // ---- AC-22.4 输入区交互 ----
    const inp = page.locator('#chatInp')
    const send = page.locator('#chatSend')
    const taskCount = async () => {
      const body = await (await fetch(`${base}/api/tasks`)).json()
      return (body.projects ?? []).flatMap((p) => p.tasks ?? []).length
    }
    const beforeEmpty = await taskCount()
    await inp.fill('')
    await send.click()
    await page.locator('[data-testid="chat-input-err"]').waitFor()
    const emptyErr = (await page.locator('[data-testid="chat-input-err"]').textContent()).trim()
    check(
      'AC-22.4',
      emptyErr.includes('不能为空') && (await taskCount()) === beforeEmpty,
      `空消息拦截=${emptyErr} 任务数不变`,
    )

    await inp.fill('你好')
    const counter = (await page.locator('[data-testid="chat-char-count"]').textContent()).trim()
    check('AC-22.4', counter === '2 / 2000', `字符计数=${counter}`)

    const beforeShift = await taskCount()
    await inp.fill('第一行')
    await inp.press('Shift+Enter')
    await inp.type('第二行')
    const shiftValue = await inp.inputValue()
    await page.waitForTimeout(200)
    check(
      'AC-22.4',
      shiftValue === '第一行\n第二行' && (await taskCount()) === beforeShift,
      `Shift+Enter 换行且不发送 value=${JSON.stringify(shiftValue)}`,
    )

    // 模型切换 + Enter 发送
    await page.locator('[data-testid="chat-model"]').selectOption('model-b')
    await inp.fill('请帮我看看')
    const chatReqPromise = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().endsWith(`/api/bots/${BOT}/chat`),
    )
    const chatRespPromise = page.waitForResponse(
      (r) => r.request().method() === 'POST' && r.url().endsWith(`/api/bots/${BOT}/chat`),
    )
    await inp.press('Enter')
    const chatReq = await chatReqPromise
    const reqBody = chatReq.postDataJSON()
    const chatResp = await chatRespPromise
    const respBody = await chatResp.json()
    check(
      'AC-22.4',
      chatResp.status() === 201 &&
        reqBody.message === '请帮我看看' &&
        reqBody.model === 'model-b' &&
        !!respBody.task?.id,
      `Enter 发送 + 模型切换生效 status=${chatResp.status()} model=${reqBody.model} task=${respBody.task?.id}`,
    )
    await page.waitForFunction(() => document.querySelector('#chatInp')?.value === '')

    // 新任务落库 origin_channel=web（真实入口，无 debug）
    if (respBody.task?.id) {
      const full = await (await fetch(`${base}/api/tasks/${respBody.task.id}`)).json()
      check(
        'AC-22.4',
        full.origin_channel === 'web' && full.origin_bot_id === BOT && full.origin_channel !== 'debug',
        `新任务来源 origin=${full.origin_channel}/${full.origin_bot_id}`,
      )
    }

    // 建议芯片：设为员工记忆 → PERSONAL +1
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-today"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    const beforePersonal = personalMemoryFiles(HOME)
    await page.locator('[data-testid="chat-suggest"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="chat-suggest-feedback"]')?.textContent?.includes('PERSONAL'),
    )
    const suggestFeedback = (await page.locator('[data-testid="chat-suggest-feedback"]').textContent()).trim()
    const afterPersonal = personalMemoryFiles(HOME)
    const personalText = afterPersonal.map((p) => readFileSync(p, 'utf-8')).join('\n')
    check(
      'AC-22.4',
      afterPersonal.length > beforePersonal.length &&
        personalText.includes('你的自选股共 3 只') &&
        suggestFeedback.includes('已写入员工记忆'),
      `建议芯片作用于记忆 PERSONAL（files ${beforePersonal.length}->${afterPersonal.length}）feedback=${suggestFeedback}`,
    )

    // ---- 内嵌审批卡（L2 允许 / L3 需 PWA） ----
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-approval"]').click()
    await page.locator('[data-testid="approval-card"]').waitFor()
    const approvalText = (await page.locator('[data-testid="approval-card"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-22.7',
      approvalText.includes('需要授权') &&
        approvalText.includes('L2') &&
        approvalText.includes('执行 npm run test') &&
        (await page.locator('[data-testid="approval-approve"]').count()) === 1 &&
        (await page.locator('[data-testid="approval-deny"]').count()) === 1,
      `内嵌 L2 审批卡=${approvalText.slice(0, 120)}`,
    )
    await page.locator('[data-testid="approval-approve"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="chat-approval-msg"]')?.textContent?.includes('已允许一次'),
    )
    const approvalMsg = (await page.locator('[data-testid="chat-approval-msg"]').textContent()).trim()
    const l2Req = decisionRequests.find((r) => r.task_id === 't-chat-approval')
    check(
      'AC-22.7',
      l2Req?.choice === 'approve' && l2Req?.decision_id === 'dec-l2' && approvalMsg.includes('已允许一次'),
      `L2 允许一次提交=${JSON.stringify(l2Req)} msg=${approvalMsg}`,
    )

    // L3：不允许 Web 豁免 → 403 pwa_required + 可执行入口
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-l3"]').click()
    await page.locator('[data-testid="approval-card"][data-risk="L3"]').waitFor()
    const l3Hint = (await page.locator('[data-testid="approval-l3-hint"]').textContent()).trim()
    expectApprovalReject = true
    await page.locator('[data-testid="approval-deny"]').click()
    await page.locator('[data-testid="chat-approval-err"]').waitFor()
    expectApprovalReject = false
    const l3Err = (await page.locator('[data-testid="chat-approval-err"]').textContent()).trim()
    const l3Action = (await page.locator('[data-testid="chat-approval-action"]').textContent()).trim()
    check(
      'AC-22.7',
      l3Hint.includes('PWA') &&
        l3Err.includes('PWA') &&
        l3Err.includes('Web 对话不可豁免') &&
        l3Action.includes('PWA'),
      `L3 需 PWA 人工：hint=${l3Hint} err=${l3Err} action=${l3Action}`,
    )

    // ---- AC-28.1 设置页对话偏好（默认开、仅渲染不影响落库） ----
    await page.goto(`${base}/settings`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="settings-tab-pref"]').click()
    await page.locator('[data-testid="chat-prefs"]').waitFor()
    const prefThink = page.locator('[data-testid="chat-pref-thinking"]')
    const prefTurns = page.locator('[data-testid="chat-pref-turns"]')
    const prefTitle = (await page.locator('[data-testid="chat-prefs"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-28.1',
      prefTitle.includes('对话偏好') &&
        (await prefThink.getAttribute('aria-checked')) === 'true' &&
        (await prefTurns.getAttribute('aria-checked')) === 'true',
      `对话偏好默认开=${prefTitle.slice(0, 60)}`,
    )

    // 关闭「显示思考」：只影响渲染，不影响落库
    await prefThink.click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="chat-pref-thinking"]')?.getAttribute('aria-checked') === 'false',
    )
    const storedPref = await page.evaluate(() => localStorage.getItem('pieqi.chat.show-thinking'))
    check('AC-28.1', storedPref === 'false', `关闭显示思考已持久化=${storedPref}`)

    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-conv-row"][data-conv="conv-today"]').click()
    await page.locator('[data-testid="chat-msg-ai"]').first().waitFor()
    const thinkingCountOff = await page.locator('[data-testid="chat-thinking"]').count()
    const bodyStillThere = (await page.locator('[data-testid="chat-panel"]').textContent()).includes('你的自选股共 3 只')
    const persistedDetail = await (await fetch(`${base}/api/tasks/t-chat-today`)).json()
    const persistedHasThinking = (persistedDetail.events ?? []).some((e) => e.type === 'thinking')
    check(
      'AC-28.1',
      thinkingCountOff === 0 && bodyStillThere && persistedHasThinking,
      `关闭显示思考仅影响渲染：thinking=${thinkingCountOff} body=${bodyStillThere} 落库仍有思考=${persistedHasThinking}`,
    )

    // 打开回默认，便于后续/手工查看
    await page.goto(`${base}/settings`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="settings-tab-pref"]').click()
    await page.locator('[data-testid="chat-pref-thinking"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="chat-pref-thinking"]')?.getAttribute('aria-checked') === 'true',
    )

    // 移动端无横向溢出
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-chat"]').click()
    await page.locator('[data-testid="chat-panel"]').waitFor()
    const ov = await overflow(page)
    check('AC-22.1', ov.doc <= 0 && ov.body <= 0, `390 对话页无横向溢出=${JSON.stringify(ov)}`)

    check(
      'JS-0',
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
  console.error('[employees-chat] 环境/启动失败:', e.message)
  process.exit(2)
})
