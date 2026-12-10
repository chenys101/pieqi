#!/usr/bin/env node
// R3 / TK-05 隔离 harness：节点完成判据（三态校验器）的端到端验收资产。
//
// 它做什么（不改产品代码，只做测试编排）：
//   1. 起一个独立 PIEQI_HOME + 端口的 pieqi 实例，绝不碰 :3000 / ~/.pieqi；
//   2. 用 PATH 注入的假 claude（legacy print 路径硬编码 `claude`）让 planned 票在几秒内
//      走到 completed，从而让 TK-04 的 completeTask → evaluateNodeArtifact 真的跑起来；
//   3. 经 API 建需求 / 规划节点 / 物化任务，观察 N1（声明 docs/ 产物）完成后
//      N2（code 节点，depends_on_nodes=[N1]）是否被挡住；
//   4. 输出 JSON 报告，字段对齐 AC-4.2 的断言：
//        report.nodeDone === false && report.downstreamStarted === false && report.verdict === 'fail'
//
// 两种用法：
//   node web/e2e/node-completion.mjs --self-check
//       → 三个夹具自检（fail 退 1 / fault 退 2 / timeout ≥10s）+ 隔离实例 API 建票自检；退出 0 表示资产可用。
//   PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" \
//     node web/e2e/node-completion.mjs --fixture=fail
//       → 跑一遍完整场景，报告里给出 verdict / nodeDone / downstreamStarted。
//
// TK-06 追加：--scenario=starve 在同一隔离 home 内两阶段启停，构造「依赖齐 + 超阈值」
//   的饥饿 planned 票（经 legacy JSON 迁移注入，模拟进程重启后无人唤醒），
//   以 5s 周期补拉验证 60s 内拉起、且跨多轮 tick 只启动一次（AC-1.1、AC-2.2）。
//   默认 --scenario=node 保持 TK-05 的三态场景不变。
//
// 安全边界：
//   · PIEQI_HOME 默认建在 <repo>/build/.node-completion-<pid>-<rand>，跑完删除；
//     调用方也可显式给 PIEQI_HOME（如 AC 里的 <tmp>），此时由调用方负责清理。
//   · 假 claude 只在本 harness spawn 的子进程 PATH 里生效，不改全局安装。
//   · 不缩短审批超时、不开 auto-approve：假 agent 不发工具调用，没有审批卡。
//   · 补拉周期/阈值只在隔离实例内用 PIEQI_RECONCILE_* 缩到 5s（B-4），生产默认 30s 不变。

import { spawn, spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { chmodSync, cpSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const E2E_ROOT = resolve(dirname(fileURLToPath(import.meta.url)))
const WEB_ROOT = resolve(E2E_ROOT, '..')
const REPO_ROOT = resolve(WEB_ROOT, '..')
const FIXTURE_DIR = join(E2E_ROOT, 'fixtures')
const EXE = join(REPO_ROOT, 'build', 'pieqi.new.exe')
const WIN = process.platform === 'win32'
const PATH_SEP = WIN ? ';' : ':'

const args = process.argv.slice(2)
const flag = (name) => args.includes(name)
const opt = (name, fallback) => {
  const a = args.find((x) => x.startsWith(name + '='))
  return a ? a.slice(name.length + 1) : fallback
}

const selfCheck = flag('--self-check')
const scenario = opt('--scenario', 'node')
const fixture = opt('--fixture', process.env.PIEQI_NODE_COMPLETION_FIXTURE || 'fail')
const port = Number(opt('--port', process.env.PIEQI_SERVER_PORT || '3100'))
const keepHome = flag('--keep-home')
const outputPath = opt('--output', '')

const FIXTURES = new Set(['fail', 'fault', 'timeout', 'none'])
if (!FIXTURES.has(fixture)) {
  process.stderr.write(`[node-completion] --fixture 必须是 ${[...FIXTURES].join('|')}，收到 ${fixture}\n`)
  process.exit(2)
}
const SCENARIOS = new Set(['node', 'starve'])
if (!SCENARIOS.has(scenario)) {
  process.stderr.write(`[node-completion] --scenario 必须是 ${[...SCENARIOS].join('|')}，收到 ${scenario}\n`)
  process.exit(2)
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const base = () => `http://127.0.0.1:${port}`
const fixtureScript = (name) => join(FIXTURE_DIR, `doc-validator-${name}.mjs`)
const fixtureCmd = (name) => (name === 'none' ? '' : `node web/e2e/fixtures/doc-validator-${name}.mjs`)

async function api(method, path, body) {
  const res = await fetch(base() + path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(15000),
  })
  const text = await res.text()
  if (!res.ok) throw new Error(`${method} ${path} -> HTTP ${res.status}: ${text.slice(0, 300)}`)
  try { return JSON.parse(text) } catch { return text }
}

async function waitAPI(ms) {
  const deadline = Date.now() + ms
  while (Date.now() < deadline) {
    try {
      const res = await fetch(base() + '/api/tasks', { signal: AbortSignal.timeout(1000) })
      if (res.ok) return true
    } catch { /* 还没起来 */ }
    await sleep(200)
  }
  return false
}

// ---- 夹具自检 -------------------------------------------------------------
function smokeFixtures() {
  const run = (name) => {
    const t0 = Date.now()
    const r = spawnSync(process.execPath, [fixtureScript(name), '--doc', 'docs/fixture.md', '--json'], {
      cwd: REPO_ROOT, encoding: 'utf8', timeout: 30000,
    })
    return { status: r.status, stdout: r.stdout || '', ms: Date.now() - t0 }
  }

  const fail = run('fail')
  let failJSON = null
  try { failJSON = JSON.parse(fail.stdout.trim()) } catch { /* bad output */ }
  const failCheck = {
    exit: fail.status,
    ok: failJSON?.ok ?? null,
    violations: Array.isArray(failJSON?.violations) ? failJSON.violations.length : 0,
    pass: fail.status === 1 && failJSON?.ok === false && (failJSON?.violations?.length ?? 0) >= 1,
  }

  const fault = run('fault')
  const faultCheck = { exit: fault.status, pass: fault.status === 2 }

  const timeout = run('timeout')
  const timeoutCheck = { exit: timeout.status, elapsed_ms: timeout.ms, pass: timeout.ms >= 10000 }

  return {
    fail: failCheck, fault: faultCheck, timeout: timeoutCheck,
    allPass: failCheck.pass && faultCheck.pass && timeoutCheck.pass,
  }
}

// ---- 隔离实例 -------------------------------------------------------------
function setupHome() {
  const home = process.env.PIEQI_HOME
    ? resolve(process.env.PIEQI_HOME)
    : mkdtempSync(join(REPO_ROOT, 'build', `.node-completion-${process.pid}-`))
  mkdirSync(home, { recursive: true })

  writeFileSync(join(home, 'config.yaml'), [
    'server:', `  port: ${port}`, 'api:', '  enabled: true', '  token: ""',
    'pieqi:', '  enabled: true', '  use_worktrees: false', '  cleanup_worktrees: false',
    'agents:', '  claude:', '    transport: print', '    bridge:', '      auto_start: false', '',
  ].join('\n'))

  // 运行期 settings 压过 config：main.go 据此决定 sdk-bridge / print。
  // 刻意不开 auto_approve_*：假 agent 不发工具调用，没有审批卡需要绕。
  writeFileSync(join(home, 'settings.json'), JSON.stringify({
    agents: { enabled: ['claude'], claude_transport: 'print' },
  }, null, 2) + '\n')

  const fakeBin = join(home, 'fake-bin')
  mkdirSync(fakeBin, { recursive: true })
  const claudePath = WIN ? join(fakeBin, 'claude.cmd') : join(fakeBin, 'claude')
  if (WIN) {
    writeFileSync(claudePath, [
      '@echo off',
      'echo {"type":"system","subtype":"init","session_id":"fake-session"}',
      'echo {"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"fake-session"}',
      '',
    ].join('\r\n'))
  } else {
    writeFileSync(claudePath, [
      '#!/bin/sh',
      `echo '{"type":"system","subtype":"init","session_id":"fake-session"}'`,
      `echo '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"fake-session"}'`,
      '',
    ].join('\n'))
    chmodSync(claudePath, 0o755)
  }

  // publish/materialize 会建 integration branch，项目目录必须可写。
  const project = join(home, 'project')
  mkdirSync(join(project, 'web', 'e2e', 'fixtures'), { recursive: true })
  writeFileSync(join(project, 'README.md'), '# node-completion isolated project\n')
  for (const name of ['fail', 'fault', 'timeout']) {
    cpSync(fixtureScript(name), join(project, 'web', 'e2e', 'fixtures', `doc-validator-${name}.mjs`))
  }
  const git = (...g) => spawnSync('git', g, { cwd: project, encoding: 'utf8' })
  git('init', '-q')
  git('config', 'user.email', 'node-completion@example.test')
  git('config', 'user.name', 'node-completion')
  git('add', 'README.md', 'web/e2e/fixtures')
  git('commit', '-qm', 'fixture project')

  return { home, fakeBin, project }
}

// ---- 完整场景（三态；TK-05 原有行为）--------------------------------------
async function runFullScenario(project) {
  const req = await api('POST', '/api/requirements', {
    title: `node-completion-${fixture}-${Date.now()}`,
    project_path: project.replace(/\\/g, '/'),
    acceptance: [{ id: 'ac1', text: 'node completion three-state', verifiable: true }],
  })
  const reqID = req.id
  if (!reqID) throw new Error(`create requirement failed: ${JSON.stringify(req).slice(0, 300)}`)

  await api('PUT', `/api/requirements/${reqID}/plan/draft`, {
    stage: 'split',
    nodes: [
      {
        node_id: 'N1', title: 'doc node', role: 'backend', covers_ac: ['ac1'],
        tickets: [{ id: 'TK-DOC', title: 'doc', scope: 'docs/changes/20261210/baf501b9/design.md' }],
      },
      {
        node_id: 'N2', title: 'downstream', role: 'backend', covers_ac: ['ac1'],
        depends_on_nodes: ['N1'],
        tickets: [{ id: 'TK-CODE', title: 'code', scope: 'internal/core/x.go' }],
      },
    ],
  })
  const published = await api('POST', `/api/requirements/${reqID}/plan/publish?materialize=1`, {})
  if (published.error) throw new Error(`publish failed: ${published.error}`)

  const deadline = Date.now() + (fixture === 'timeout' ? 35000 : 25000)
  let tasks = []
  while (Date.now() < deadline) {
    const listed = await api('GET', `/api/tasks?include_planned=1&requirement_id=${encodeURIComponent(reqID)}`)
    tasks = (listed.projects || []).flatMap((p) => p.tasks || [])
    const n1 = tasks.find((t) => t.node_id === 'N1')
    if (n1 && n1.artifact_check && n1.status !== 'running' && n1.status !== 'pending') break
    await sleep(250)
  }

  const n1 = tasks.find((t) => t.node_id === 'N1') || {}
  const n2 = tasks.find((t) => t.node_id === 'N2') || {}
  const ac = n1.artifact_check || null
  const verdict = ac?.kind || 'none'
  // NodeDone 的产品口径：completed 且（无产物 / pass / fault）；fail 不算完成。
  const nodeDone = n1.status === 'completed' && (ac === null || verdict === 'pass' || verdict === 'fault')
  const downstreamStarted = Boolean(n2.status && n2.status !== 'planned')

  let relevantEvents = []
  if (n1.id) {
    const detail = await api('GET', `/api/tasks/${encodeURIComponent(n1.id)}`).catch(() => ({}))
    relevantEvents = (detail.events || []).map((e) => String(e.text || ''))
      .filter((t) => t.includes('校验')).slice(-5)
  }

  const expected = {
    fail: { verdict: 'fail', nodeDone: false, downstreamStarted: false },
    fault: { verdict: 'fault', nodeDone: true, downstreamStarted: true },
    timeout: { verdict: 'fault', nodeDone: true, downstreamStarted: true },
    none: { verdict: 'fault', nodeDone: true, downstreamStarted: true, fault: 'missing_command' },
  }[fixture]
  const matched =
    verdict === expected.verdict &&
    nodeDone === expected.nodeDone &&
    downstreamStarted === expected.downstreamStarted &&
    (expected.fault === undefined || ac?.fault === expected.fault)

  return {
    requirement_id: reqID, nodeDone, downstreamStarted, verdict, expected, matched,
    tasks: [
      { node_id: 'N1', task_id: n1.id || null, status: n1.status || null, artifact_check: ac },
      { node_id: 'N2', task_id: n2.id || null, status: n2.status || null },
    ],
    relevant_events: relevantEvents,
  }
}

// ---- 自检：隔离实例 + API 建需求/节点/任务 ---------------------------------
async function runSelfCheck(project) {
  const req = await api('POST', '/api/requirements', {
    title: 'node-completion-self-check',
    project_path: project.replace(/\\/g, '/'),
    acceptance: [{ id: 'ac1', text: 'ok', verifiable: true }],
  })
  const reqID = req.id
  if (!reqID) throw new Error(`self-check create requirement failed: ${JSON.stringify(req).slice(0, 300)}`)
  await api('PUT', `/api/requirements/${reqID}/plan/draft`, {
    stage: 'split',
    nodes: [{
      node_id: 'N1', title: 'doc node', role: 'backend', covers_ac: ['ac1'],
      tickets: [{ id: 'TK-DOC', scope: 'docs/fixture.md' }],
    }],
  })
  const pub = await api('POST', `/api/requirements/${reqID}/plan/publish?materialize=1`, {})
  const listed = await api('GET', `/api/tasks?include_planned=1&requirement_id=${encodeURIComponent(reqID)}`)
  const tasks = (listed.projects || []).flatMap((p) => p.tasks || [])
  return {
    requirement_id: reqID,
    publish_ok: !pub.error,
    materialized_tasks: tasks.length,
    node_ids: tasks.map((t) => t.node_id),
    pass: !pub.error && tasks.some((t) => t.node_id === 'N1'),
  }
}

// ---- TK-06：饥饿补拉 + 跨 tick 幂等（同一隔离 home 内两阶段启停）------------
// 关键：用 legacy JSON 迁移（MigrateJSONTasks）注入「依赖已 completed、自身 planned、
// 等待远超阈值」的票，模拟进程重启后没有任何完成回调来唤醒它；再用 5s 周期的
// reconcile 拉起它。这是 AC-1.1「无新完成事件、按状态补拉」的真实端到端证据。
async function runStarveScenario({ home, fakeBin, project }) {
  const envCmd = Object.prototype.hasOwnProperty.call(process.env, 'PIEQI_DOC_VALIDATOR_CMD')
    ? process.env.PIEQI_DOC_VALIDATOR_CMD : ''
  const baseEnv = {
    ...process.env,
    PIEQI_HOME: home,
    PIEQI_CONFIG: join(home, 'config.yaml'),
    PIEQI_SERVER_PORT: String(port),
    PIEQI_DOC_VALIDATOR_CMD: envCmd,
    PATH: fakeBin + PATH_SEP + (process.env.PATH || ''),
  }
  const spawnSrv = (extra) => {
    const logs = { out: '', err: '' }
    const child = spawn(EXE, [], { cwd: REPO_ROOT, env: { ...baseEnv, ...extra }, stdio: ['ignore', 'pipe', 'pipe'] })
    child.stdout.on('data', (d) => { logs.out = (logs.out + d.toString()).slice(-40000) })
    child.stderr.on('data', (d) => { logs.err = (logs.err + d.toString()).slice(-40000) })
    return { child, logs }
  }
  const stopSrv = async (child) => {
    if (!child || child.exitCode !== null) return
    try { child.kill('SIGTERM') } catch { /* 已退出 */ }
    await sleep(400)
    if (child.exitCode === null) { try { child.kill('SIGKILL') } catch { /* ignore */ } }
    await sleep(300)
  }

  const report = { scenario: 'starve', home, validator_cmd: envCmd, errors: [] }

  // 阶段 1：建 active + pinned 需求（不物化任务，reconcile 关掉）。
  let s1 = null
  try {
    s1 = spawnSrv({ PIEQI_RECONCILE_ENABLED: 'false' })
    if (!(await waitAPI(20000))) throw new Error(`phase1 server not ready: ${s1.logs.err.slice(-800)}`)
    const req = await api('POST', '/api/requirements', {
      title: `reconcile-starve-${Date.now()}`,
      project_path: project.replace(/\\/g, '/'),
      acceptance: [{ id: 'ac1', text: 'starved planned task gets reconciled', verifiable: true }],
    })
    const reqID = req.id
    if (!reqID) throw new Error(`create requirement failed: ${JSON.stringify(req).slice(0, 300)}`)
    await api('PATCH', `/api/requirements/${reqID}`, { status: 'active' })
    await api('PUT', `/api/requirements/${reqID}/plan/draft`, {
      stage: 'split',
      nodes: [{
        node_id: 'N-DEP', title: 'completed dep', role: 'backend', covers_ac: ['ac1'],
        tickets: [{ id: 'TK-DEP', title: 'dep', scope: 'internal/core/dep.go' }],
      }],
    })
    const pub = await api('POST', `/api/requirements/${reqID}/plan/publish?materialize=0`, {})
    const pinned = await api('GET', `/api/requirements/${reqID}`)
    report.phase1 = {
      requirement_id: reqID, publish_ok: !pub.error,
      status: pinned.status ?? null, pinned: Boolean(pinned.execution_pin),
    }
    if (pub.error || !pinned.execution_pin) throw new Error('phase1 pin failed')
    if (pinned.status !== 'active') throw new Error(`phase1 requirement status=${pinned.status} want active`)
  } catch (e) {
    report.errors.push('phase1: ' + String(e?.stack || e))
  } finally {
    await stopSrv(s1?.child)
  }
  if (report.errors.length) return report

  // 阶段 2：经 legacy JSON 迁移注入 completed 依赖 + starved planned 候选，
  // 以 5s 周期 / 5s 阈值重启，观察候选在一个周期内被拉起且跨多 tick 只启动一次。
  const reqID = report.phase1.requirement_id
  const tasksDir = join(home, 'tasks')
  mkdirSync(tasksDir, { recursive: true })
  const old = new Date(Date.now() - 90000).toISOString() // 就绪起点：90s 前
  const projectPath = project.replace(/\\/g, '/')
  const common = {
    project_id: 'starve-project', project_path: projectPath, worktree_path: projectPath,
    agent: 'claude', role: 'backend', requirement_id: reqID, source: 'http',
    claude_session_id: randomUUID(),
  }
  const depID = 'dep-' + randomUUID()
  const candID = 'starve-' + randomUUID()
  writeFileSync(join(tasksDir, depID + '.json'), JSON.stringify({
    ...common, id: depID, status: 'completed', title: 'RECONCILE-COMPLETED-DEP',
    prompt: 'completed dependency', node_id: 'N-DEP',
    created_at: old, updated_at: old, finished_at: old,
  }, null, 2))
  writeFileSync(join(tasksDir, candID + '.json'), JSON.stringify({
    ...common, id: candID, status: 'planned', title: 'STARVE-CANDIDATE',
    prompt: 'starved candidate', node_id: 'N-STARVE', depends_on: [depID],
    created_at: old, updated_at: old,
  }, null, 2))
  report.seeded = { dep_id: depID, candidate_id: candID, ready_since: old }

  const t0 = Date.now()
  let s2 = null
  try {
    s2 = spawnSrv({
      PIEQI_RECONCILE_ENABLED: 'true',
      PIEQI_RECONCILE_INTERVAL: '5s',
      PIEQI_RECONCILE_MIN_WAIT: '5s',
    })
    if (!(await waitAPI(20000))) throw new Error(`phase2 server not ready: ${s2.logs.err.slice(-800)}`)

    let cand = null
    let startedAtMs = null
    const deadline = Date.now() + 60000
    while (Date.now() < deadline) {
      const listed = await api('GET', `/api/tasks?include_planned=1&requirement_id=${encodeURIComponent(reqID)}`)
      const tasks = (listed.projects || []).flatMap((p) => p.tasks || [])
      cand = tasks.find((t) => t.id === candID)
      if (cand && cand.status !== 'planned') { startedAtMs = Date.now(); break }
      await sleep(250)
    }
    report.elapsed_to_start_ms = startedAtMs === null ? null : startedAtMs - t0
    report.candidate_status = cand?.status ?? null

    const startEvents = async () => {
      const r = await api('GET', `/api/requirements/${reqID}`)
      return ((r.events) || []).map((e) => String(e.text || ''))
        .filter((t) => t.includes('reconcile started'))
    }
    report.start_events = await startEvents()
    await sleep(12000) // 跨 2+ 个 5s tick：已在跑/已完成的票不应再被补拉
    report.start_events_later = await startEvents()

    report.assertions = {
      started_within_60s: startedAtMs !== null && (startedAtMs - t0) <= 60000,
      candidate_left_planned: Boolean(cand && cand.status && cand.status !== 'planned'),
      started_exactly_once: report.start_events.length === 1 && report.start_events_later.length === 1,
    }
    report.pass = Object.values(report.assertions).every(Boolean)
    if (!report.pass) report.errors.push('assertions failed: ' + JSON.stringify(report.assertions))
  } catch (e) {
    report.errors.push('phase2: ' + String(e?.stack || e))
    report.server_tail = { stdout: s2?.logs.out.slice(-2000), stderr: s2?.logs.err.slice(-2000) }
    report.pass = false
  } finally {
    await stopSrv(s2?.child)
  }
  return report
}

function finish(report, code) {
  report.pass = code === 0
  const text = JSON.stringify(report, null, 2) + '\n'
  process.stdout.write(text)
  if (outputPath) {
    try { writeFileSync(outputPath, text) } catch (e) {
      process.stderr.write(`[node-completion] 写报告失败: ${e.message}\n`)
    }
  }
  process.exitCode = code
}

async function main() {
  const report = {
    generated_at: new Date().toISOString(),
    mode: selfCheck ? 'self-check' : 'full',
    scenario, fixture, port, repo_root: REPO_ROOT,
    pass: false, errors: [],
  }

  if (!existsSync(EXE)) {
    report.errors.push(`缺少 ${EXE}；先按 AGENTS 编译：GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi`)
    finish(report, 1)
    return
  }

  if (selfCheck) {
    report.fixture_smoke = smokeFixtures()
    if (!report.fixture_smoke.allPass) {
      report.errors.push('夹具自检未全过；见 fixture_smoke')
      finish(report, 1)
      return
    }
  }

  const { home, fakeBin, project } = setupHome()
  report.home = home
  const envCmd = Object.prototype.hasOwnProperty.call(process.env, 'PIEQI_DOC_VALIDATOR_CMD')
    ? process.env.PIEQI_DOC_VALIDATOR_CMD : fixtureCmd(fixture)
  report.validator_cmd = envCmd

  // TK-06 饥饿补拉场景：两阶段启停，自己管子进程生命周期。
  if (scenario === 'starve') {
    const starve = await runStarveScenario({ home, fakeBin, project })
    Object.assign(report, starve)
    finish(report, starve.pass && starve.errors.length === 0 ? 0 : 1)
    return
  }

  const childEnv = {
    ...process.env,
    PIEQI_HOME: home,
    PIEQI_CONFIG: join(home, 'config.yaml'),
    PIEQI_SERVER_PORT: String(port),
    PIEQI_DOC_VALIDATOR_CMD: envCmd,
    PATH: fakeBin + PATH_SEP + (process.env.PATH || ''),
  }
  let serverOut = ''
  let serverErr = ''
  let child = null
  child = spawn(EXE, [], { cwd: REPO_ROOT, env: childEnv, stdio: ['ignore', 'pipe', 'pipe'] })
  child.stdout.on('data', (d) => { serverOut = (serverOut + d.toString()).slice(-40000) })
  child.stderr.on('data', (d) => { serverErr = (serverErr + d.toString()).slice(-40000) })

  try {
    const ready = await waitAPI(20000)
    if (!ready) {
      report.errors.push(`隔离实例 20s 内未就绪（exit=${child.exitCode}）`)
      report.server_tail = { stdout: serverOut.slice(-3000), stderr: serverErr.slice(-3000) }
      finish(report, 1)
      return
    }

    if (selfCheck) {
      report.self_check = await runSelfCheck(project)
      if (!report.self_check.pass) report.errors.push('隔离实例 API 建需求/节点/任务自检失败')
      finish(report, report.errors.length === 0 ? 0 : 1)
      return
    }

    const scenarioReport = await runFullScenario(project)
    Object.assign(report, scenarioReport)
    if (!scenarioReport.matched) {
      report.errors.push(`场景断言不符：期望 ${JSON.stringify(scenarioReport.expected)}，实得 verdict=${scenarioReport.verdict} nodeDone=${scenarioReport.nodeDone} downstream=${scenarioReport.downstreamStarted}`)
    }
    finish(report, report.errors.length === 0 ? 0 : 1)
  } catch (e) {
    report.errors.push(String(e?.stack || e))
    report.server_tail = { stdout: serverOut.slice(-3000), stderr: serverErr.slice(-3000) }
    finish(report, 1)
  } finally {
    try { child.kill('SIGTERM') } catch { /* 已退出 */ }
    await sleep(300)
    if (child && child.exitCode === null) { try { child.kill('SIGKILL') } catch { /* ignore */ } }
    if (!keepHome) {
      try { rmSync(home, { recursive: true, force: true }) } catch { /* 占用则留待人工 */ }
    }
  }
}

main().catch((e) => {
  process.stdout.write(JSON.stringify({ pass: false, errors: [String(e?.stack || e)] }, null, 2) + '\n')
  process.exitCode = 1
})
