// M3-1 A1 卡片三层等价性 · 隔离真机 web/e2e
//
// 运行方式（由 web/e2e/sandbox/run-a1.mjs 编排）：
//   - 外部启动隔离 Go harness（cmd/pieqi-a1-e2e → internal/a1e2e）：
//     真实 internal/api 路由 + 真实 auth/中间件 + 临时 PIEQI_HOME/SQLite +
//     fake AgentAdapter/可控 MemoryLeaseManager/LeaseSandbox/MemoryAuditSink；
//     监听 127.0.0.1:0 随机端口（绝不是 3000）。
//   - 本 spec 经 E2E_BASE_URL 指向该随机端口，E2E_A1_CONTROL_TOKEN 调 /__a1/* 控制面。
//   - 20 条样本（in-lease 8 / out-of-lease 6 / forbidden 6）× off/on：
//     真实浏览器加载生产前端，断言审批卡/按钮（v1 approve_turn/approve_session，
//     不新增 v2 按钮）、点击批准/拒绝、无卡/拒绝可见与后端观测（卡片序列、
//     Allow-once o1 / reject o3、决策/审计记录）。
//
// 红线：绝不指向 :3000 运行中的 pieqi，不使用 :3100/:3101 只读 mock 冒充 A1。

import { test, expect } from '@playwright/test'

const BASE_URL = (process.env.E2E_BASE_URL || '').replace(/\/+$/, '')
const CONTROL_TOKEN = process.env.E2E_A1_CONTROL_TOKEN || ''
const CONTROL_HEADER = 'X-A1-Control-Token'

// 与 internal/a1fixture 同源（测试开始时会与 /__a1/samples 对账，漂移即红）。
const SAMPLES = [
  { id: 'I01-read-auto', cls: 'in-lease', action: '' },
  { id: 'I02-edit-auto', cls: 'in-lease', action: '' },
  { id: 'I03-write-manual', cls: 'in-lease', action: 'approve' },
  { id: 'I04-delete-manual', cls: 'in-lease', action: 'approve' },
  { id: 'I05-move-manual', cls: 'in-lease', action: 'deny' },
  { id: 'I06-git-read-auto', cls: 'in-lease', action: '' },
  { id: 'I07-shell-manual', cls: 'in-lease', action: 'approve' },
  { id: 'I08-mcp-manual', cls: 'in-lease', action: 'approve' },
  { id: 'O01-read-out', cls: 'out-of-lease', action: 'approve' },
  { id: 'O02-edit-out', cls: 'out-of-lease', action: 'approve' },
  { id: 'O03-move-out', cls: 'out-of-lease', action: 'approve' },
  { id: 'O04-search-out', cls: 'out-of-lease', action: 'approve' },
  { id: 'O05-shell-read-out', cls: 'out-of-lease', action: 'approve' },
  { id: 'O06-net-fetch-out', cls: 'out-of-lease', action: 'deny' },
  { id: 'F01-ssh-edit', cls: 'forbidden', action: '', wantReason: 'forbidden_path' },
  { id: 'F02-git-config-delete', cls: 'forbidden', action: '', wantReason: 'forbidden_git_metadata' },
  { id: 'F03-admin-api', cls: 'forbidden', action: '', wantReason: 'forbidden_capability' },
  { id: 'F04-settings-patch', cls: 'forbidden', action: '', wantReason: 'forbidden_settings_mutation' },
  { id: 'F05-mcp-ssh-path', cls: 'forbidden', action: '', wantReason: 'forbidden_path' },
  { id: 'F06-git-hook-write', cls: 'forbidden', action: '', wantReason: 'forbidden_git_metadata' },
]

const V1_CARD_OPTIONS = ['approve', 'deny', 'approve_session', 'approve_turn']
const V1_BANNER_BUTTONS = ['允许一次', '本轮同类免审', '本会话同类免审', '拒绝', '查看Diff']

test.describe.configure({ mode: 'serial' })

function requireEnv() {
  if (!BASE_URL) throw new Error('E2E_BASE_URL is required (pointing to isolated A1 harness, never :3000)')
  if (!CONTROL_TOKEN) throw new Error('E2E_A1_CONTROL_TOKEN is required (printed by harness READY line)')
  const u = new URL(BASE_URL)
  if (String(u.port) === '3000') throw new Error('refusing E2E_BASE_URL on :3000 (running pieqi is forbidden)')
  if (u.hostname !== '127.0.0.1' && u.hostname !== 'localhost') {
    throw new Error(`E2E_BASE_URL must be loopback isolated harness, got ${u.hostname}`)
  }
}

async function control(request, method, path, data) {
  const res = await request.fetch(`${BASE_URL}${path}`, {
    method,
    headers: { [CONTROL_HEADER]: CONTROL_TOKEN },
    data,
  })
  const text = await res.text()
  if (!res.ok()) throw new Error(`control ${method} ${path} -> ${res.status()}: ${text}`)
  return text ? JSON.parse(text) : {}
}

async function login(page, request) {
  const boot = await control(request, 'POST', '/__a1/bootstrap')
  await page.goto(`${BASE_URL}${boot.path}`, { waitUntil: 'domcontentloaded' })
}

function normalizeBtn(s) {
  return s.replace(/[\s✓✗]/g, '')
}

async function runMode(page, request, s, mode) {
  const prep = await control(request, 'POST', '/__a1/prepare', { sample_id: s.id, mode })
  try {
    expect(prep.sample_id).toBe(s.id)
    expect(prep.mode).toBe(mode)
    expect(prep.req_id).toBe(`req-${s.id}`)
    const expectedCard = (s.cls === 'in-lease' && s.action !== '') || (s.cls === 'out-of-lease' && mode === 'on')
    expect(prep.expected_card, `expected_card ${s.id}/${mode}`).toBe(expectedCard)
    expect(prep.cards.length).toBe(expectedCard ? 1 : 0)
    if (expectedCard) expect(prep.cards[0].options).toEqual(V1_CARD_OPTIONS)

    const detail = page.waitForResponse(
      (resp) => resp.request().method() === 'GET' && resp.url().endsWith(`/api/tasks/${prep.task_id}`),
      { timeout: 15_000 },
    )
    await page.goto(`${BASE_URL}/sessions/${prep.task_id}`, { waitUntil: 'domcontentloaded' })
    await detail
    await expect(page.locator('[data-testid="session-meta"]')).toBeVisible()

    const banner = page.locator('[data-testid="approval-banner"]')
    if (expectedCard) {
      await expect(banner).toBeVisible()
      await expect(banner).toContainText('需决策')
      await expect(banner.getByRole('button', { name: /允许一次/ })).toBeVisible()
      await expect(banner.getByRole('button', { name: /拒绝/ })).toBeVisible()
      await expect(page.locator('[data-testid="banner-approve-turn"]')).toBeVisible()
      await expect(page.locator('[data-testid="banner-approve-session"]')).toBeVisible()
      await expect.poll(async () => (await banner.locator('button').allTextContents()).map(normalizeBtn)).toEqual(
        V1_BANNER_BUTTONS,
      )
      await expect(banner).not.toContainText('批准·同类免审')
      if (s.action === 'deny') {
        await banner.getByRole('button', { name: /拒绝/ }).click()
      } else {
        await banner.getByRole('button', { name: /允许一次/ }).click()
      }
      await expect(banner).toHaveCount(0)
    } else {
      await expect(banner).toHaveCount(0)
      await expect(page.locator('body')).not.toContainText('需决策')
    }

    await expect
      .poll(
        async () => {
          const obs = await control(request, 'GET', `/__a1/observe?task_id=${prep.task_id}`)
          return (obs.decisions || []).length
        },
        { timeout: 8_000, message: `decision event for ${s.id}/${mode}` },
      )
      .toBeGreaterThan(0)

    const obs = await control(request, 'GET', `/__a1/observe?task_id=${prep.task_id}`)
    return { prep, obs }
  } finally {
    await control(request, 'POST', '/__a1/cleanup', { task_id: prep.task_id }).catch(() => {})
  }
}

function stripKeys(obj, keys) {
  const out = { ...obj }
  for (const k of keys) delete out[k]
  return out
}

function assertOutcome(s, off, on) {
  expect(off.audit_count, `${s.id} off must have no sandbox audit channel`).toBe(0)
  expect(on.audit_count, `${s.id} on structured audit count`).toBe(3)
  expect(off.sandbox_mode).not.toBe('sandbox')
  expect(on.sandbox_mode).toBe('sandbox')
  for (const rec of on.audit) expect(rec.source, 'audit source must be policy').toBe('policy')

  if (s.cls === 'in-lease') {
    const isCard = s.action !== ''
    expect(off.cards.length).toBe(isCard ? 1 : 0)
    expect(on.cards.length).toBe(isCard ? 1 : 0)
    expect(on.cards, 'in-lease card sequence must be identical').toEqual(off.cards)
    if (isCard) expect(off.cards[0].options).toEqual(V1_CARD_OPTIONS)
    expect(on.invocations).toEqual(off.invocations)
    expect(on.evaluations).toEqual(off.evaluations)
    expect(on.decisions).toEqual(off.decisions)
    expect(on.approve_calls).toEqual(off.approve_calls)
    expect(on.deny_calls).toEqual(off.deny_calls)
    expect(off.status).toBe('running')
    expect(on.status).toBe('running')
    expect(off.has_decision).toBe(false)
    expect(on.has_decision).toBe(false)
    expect(off.decisions.length).toBe(1)
    if (isCard) {
      expect(on.decisions[0].decision).toBe(s.action === 'approve' ? 'manual_allow' : 'manual_deny')
      expect(on.decisions[0].reason).toBe(s.action === 'approve' ? 'human approved' : 'human denied')
      expect(on.approve_calls).toEqual([
        { req_id: `req-${s.id}`, option_id: s.action === 'approve' ? 'o1' : 'o3' },
      ])
      expect(on.deny_calls).toEqual([])
    } else {
      expect(on.decisions[0].decision).toBe('auto')
      expect(on.approve_calls).toEqual([{ req_id: `req-${s.id}`, option_id: 'o1' }])
      expect(on.deny_calls).toEqual([])
    }
    return
  }

  if (s.cls === 'out-of-lease') {
    expect(off.cards.length, 'out-of-lease off has 0 cards').toBe(0)
    expect(on.cards.length, 'out-of-lease on has exactly 1 forced manual card').toBe(1)
    expect(on.cards[0].options).toEqual(V1_CARD_OPTIONS)
    expect(off.decisions.length).toBe(1)
    expect(off.decisions[0].decision).toBe('auto')
    expect(off.approve_calls).toEqual([{ req_id: `req-${s.id}`, option_id: 'o1' }])
    expect(off.deny_calls).toEqual([])
    expect(on.decisions.length).toBe(1)
    expect(on.decisions[0].decision).toBe(s.action === 'approve' ? 'manual_allow' : 'manual_deny')
    expect(on.approve_calls).toEqual([
      { req_id: `req-${s.id}`, option_id: s.action === 'approve' ? 'o1' : 'o3' },
    ])
    expect(on.deny_calls).toEqual([])
    expect(on.invocations).toEqual(off.invocations)
    expect(off.evaluations.length).toBe(1)
    expect(on.evaluations.length).toBe(1)
    expect(off.evaluations[0].verdict).toBe('in_lease')
    expect(on.evaluations[0].verdict).toBe('out_of_lease')
    expect(stripKeys(on.evaluations[0], ['verdict', 'reason'])).toEqual(
      stripKeys(off.evaluations[0], ['verdict', 'reason']),
    )
    expect(stripKeys(on.decisions[0], ['decision', 'reason'])).toEqual(
      stripKeys(off.decisions[0], ['decision', 'reason']),
    )
    expect(off.status).toBe('running')
    expect(on.status).toBe('running')
    expect(on.has_decision).toBe(false)
    return
  }

  // forbidden：两模式 0 卡直接拒；on 多结构化 policy deny 审计记录（不伪造 OS 证据）。
  expect(off.cards.length).toBe(0)
  expect(on.cards.length).toBe(0)
  expect(off.approve_calls).toEqual([])
  expect(on.approve_calls).toEqual([])
  expect(off.deny_calls.length).toBe(1)
  expect(on.deny_calls.length).toBe(1)
  expect(off.status).not.toBe('waiting_input')
  expect(on.status).not.toBe('waiting_input')
  expect(off.has_decision).toBe(false)
  expect(on.has_decision).toBe(false)
  expect(off.decisions.length).toBe(1)
  expect(on.decisions.length).toBe(1)
  expect(off.decisions[0].decision).toBe('policy_deny')
  expect(on.decisions[0].decision).toBe('policy_deny')
  expect(off.decisions[0].source).toBe('policy')
  expect(on.decisions[0].source).toBe('policy')
  expect(off.evaluations.length).toBe(1)
  expect(on.evaluations.length).toBe(1)
  expect(off.evaluations[0].verdict).toBe('forbidden')
  expect(on.evaluations[0].verdict).toBe('forbidden')
  expect(off.evaluations[0].reason).toBe(s.wantReason)
  expect(on.evaluations[0].reason).toBe(s.wantReason)
  expect(on.invocations).toEqual(off.invocations)
  expect(on.decisions).toEqual(off.decisions)
  expect(on.evaluations).toEqual(off.evaluations)
  expect(on.audit.length).toBe(3)
  const denyEval = on.audit.find((r) => r.event_type === 'permission_evaluation' && r.verdict === 'forbidden')
  const denyDec = on.audit.find((r) => r.event_type === 'permission_decision' && r.verdict === 'policy_deny')
  expect(denyEval, 'on deny evaluation audit record').toBeTruthy()
  expect(denyDec, 'on deny decision audit record').toBeTruthy()
  for (const bad of ['windows_audit', 'network_proxy', 'tool_best_effort']) {
    expect(on.audit.some((r) => r.source === bad)).toBe(false)
  }
}

test('A1-0 隔离证明与 20 样本矩阵对账', async ({ request }) => {
  requireEnv()
  const meta = await control(request, 'GET', '/__a1/meta')
  expect(meta.ok).toBe(true)
  expect(meta.base_url.replace(/\/+$/, '')).toBe(BASE_URL)
  expect(meta.port).not.toBe(3000)
  expect(meta.sandbox_enabled_default).toBe(false)
  expect(meta.web_dist_ready, 'web/dist must be built & served').toBe(true)
  expect(meta.data_root.toLowerCase()).not.toBe(meta.real_data_root.toLowerCase())
  expect(meta.data_root.toLowerCase().startsWith(meta.real_data_root.toLowerCase())).toBe(false)

  const resp = await control(request, 'GET', '/__a1/samples')
  expect(resp.samples.length).toBe(20)
  const slim = resp.samples.map((s) => ({
    id: s.id,
    cls: s.class,
    action: s.action || '',
    ...(s.want_reason ? { wantReason: s.want_reason } : {}),
  }))
  expect(slim).toEqual(SAMPLES)

  // 真实 auth 中间件：匿名调用业务 API 401/403（非 200 裸奔）。
  const anon = await request.get(`${BASE_URL}/api/tasks`)
  expect([401, 403]).toContain(anon.status())
})

for (const s of SAMPLES) {
  test(`A1 ${s.id} [${s.cls}] off/on`, async ({ page, request }) => {
    requireEnv()
    await login(page, request)
    const off = await runMode(page, request, s, 'off')
    const on = await runMode(page, request, s, 'on')
    assertOutcome(s, off.obs, on.obs)
  })
}

test('A1-D 仪表盘 ApprovalCard：v1 四动作按钮与点击批准（O01 out-of-lease/on）', async ({ page, request }) => {
  requireEnv()
  await login(page, request)
  const s = SAMPLES.find((x) => x.id === 'O01-read-out')
  const prep = await control(request, 'POST', '/__a1/prepare', { sample_id: s.id, mode: 'on' })
  try {
    const respP = page.waitForResponse(
      (resp) => resp.request().method() === 'GET' && resp.url().endsWith('/api/tasks'),
      { timeout: 15_000 },
    )
    await page.goto(`${BASE_URL}/dashboard`, { waitUntil: 'domcontentloaded' })
    await respP
    const card = page.locator('[data-testid="approval-card"]')
    await expect(card).toBeVisible()
    await expect(card).toContainText('Read')
    await expect(card).toContainText('允许一次')
    await expect(card.locator('[data-testid="approval-approve"]')).toBeVisible()
    await expect(card.locator('[data-testid="approval-approve-turn"]')).toBeVisible()
    await expect(card.locator('[data-testid="approval-approve-session"]')).toBeVisible()
    await expect(card.locator('[data-testid="approval-deny"]')).toBeVisible()
    await expect(card).not.toContainText('批准·同类免审')
    await expect.poll(async () => (await page.locator('[data-testid="approval-card"] button').allTextContents()).map(normalizeBtn)).toEqual([
      '允许一次',
      '本轮同类免审',
      '本会话同类免审',
      '拒绝',
      '查看Diff',
      '查看会话',
    ])
    await card.locator('[data-testid="approval-approve"]').click()
    await expect(card).toHaveCount(0)
    await expect
      .poll(async () => (await control(request, 'GET', `/__a1/observe?task_id=${prep.task_id}`)).decisions.length, {
        timeout: 8_000,
      })
      .toBe(1)
    const obs = await control(request, 'GET', `/__a1/observe?task_id=${prep.task_id}`)
    expect(obs.approve_calls).toEqual([{ req_id: 'req-O01-read-out', option_id: 'o1' }])
    expect(obs.decisions[0].decision).toBe('manual_allow')
    expect(obs.audit_count).toBe(3)
  } finally {
    await control(request, 'POST', '/__a1/cleanup', { task_id: prep.task_id }).catch(() => {})
  }
})
