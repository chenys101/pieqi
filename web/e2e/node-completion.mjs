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
// 安全边界：
//   · PIEQI_HOME 默认建在 <repo>/build/.node-completion-<pid>-<rand>，跑完删除；
//     调用方也可显式给 PIEQI_HOME（如 AC 里的 <tmp>），此时由调用方负责清理。
//   · 假 claude 只在本 harness spawn 的子进程 PATH 里生效，不改全局安装。
//   · 不缩短审批超时、不开 auto-approve：假 agent 不发工具调用，没有审批卡。

import { spawn, spawnSync } from 'node:child_process'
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
const fixture = opt('--fixture', process.env.PIEQI_NODE_COMPLETION_FIXTURE || 'fail')
const port = Number(opt('--port', process.env.PIEQI_SERVER_PORT || '3100'))
const keepHome = flag('--keep-home')
const outputPath = opt('--output', '')

const FIXTURES = new Set(['fail', 'fault', 'timeout', 'none'])
if (!FIXTURES.has(fixture)) {
  process.stderr.write(`[node-completion] --fixture 必须是 ${[...FIXTURES].join('|')}，收到 ${fixture}\n`)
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

// ---- 完整场景 -------------------------------------------------------------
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
    fixture, port, repo_root: REPO_ROOT,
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
  const child = spawn(EXE, [], { cwd: REPO_ROOT, env: childEnv, stdio: ['ignore', 'pipe', 'pipe'] })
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

    const scenario = await runFullScenario(project)
    Object.assign(report, scenario)
    if (!scenario.matched) {
      report.errors.push(`场景断言不符：期望 ${JSON.stringify(scenario.expected)}，实得 verdict=${scenario.verdict} nodeDone=${scenario.nodeDone} downstream=${scenario.downstreamStarted}`)
    }
    finish(report, report.errors.length === 0 ? 0 : 1)
  } catch (e) {
    report.errors.push(String(e?.stack || e))
    report.server_tail = { stdout: serverOut.slice(-3000), stderr: serverErr.slice(-3000) }
    finish(report, 1)
  } finally {
    try { child.kill('SIGTERM') } catch { /* 已退出 */ }
    await sleep(300)
    if (child.exitCode === null) { try { child.kill('SIGKILL') } catch { /* ignore */ } }
    if (!keepHome) {
      try { rmSync(home, { recursive: true, force: true }) } catch { /* 占用则留待人工 */ }
    }
  }
}

main().catch((e) => {
  process.stdout.write(JSON.stringify({ pass: false, errors: [String(e?.stack || e)] }, null, 2) + '\n')
  process.exitCode = 1
})
