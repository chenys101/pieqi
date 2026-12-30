// 员工 P1-C 前端 e2e 共用隔离夹具（TK-12）。
//
// 纪律与既存 employees*.spec.mjs 一致：独立 PIEQI_HOME + 独立端口，跑真实
// build/pieqi.new.exe（内嵌 web/dist），绝不连 :3000、不读写 ~/.pieqi。
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { DatabaseSync } from 'node:sqlite'

export const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
// 沙箱通道由 run-sandbox.mjs 注入 PIEQI_E2E_BIN（宿主部署位只读执行，写根内镜像 srt-win 拒执行）；
// 宿主通道仍默认 build/pieqi.new.exe。
export const BIN = process.env.PIEQI_BIN || process.env.PIEQI_E2E_BIN || join(ROOT, 'build', 'pieqi.new.exe')

export function makeChecker(prefix = '') {
  const results = []
  return {
    results,
    check(ac, ok, detail) {
      results.push({ ac, ok, detail })
      console.log(`${prefix}[${ac}] ${ok ? 'PASS' : 'FAIL'} ${detail}`)
    },
    finish() {
      const failed = results.filter((r) => !r.ok)
      console.log(`\n${failed.length ? '✗ ' + failed.length + ' 条 FAIL' : '✓ 全部 PASS'}（${results.length} 条断言）`)
      return failed.length ? 1 : 0
    },
  }
}

export function defaultBot(id, name, over = {}) {
  const {
    sys_prompt = '只答可溯源数字',
    exec_config: ecOver = {},
    ...rest
  } = over
  return {
    id,
    channel: 'lark',
    name,
    role: 'member',
    app_id: 'e2e_app',
    sys_prompt,
    created_at: '2026-12-23T00:00:00Z',
    exec_config: {
      agent: 'no-such-agent',
      model: '',
      project_path: '',
      conversation_enabled: true,
      allowed_users: ['ou_user'],
      sandbox: false,
      mcp_servers: [],
      ...ecOver,
    },
    ...rest,
  }
}

export function seedHome({ home, port, proj, bots }) {
  rmSync(home, { recursive: true, force: true })
  rmSync(proj, { recursive: true, force: true })
  mkdirSync(join(home, 'bots'), { recursive: true })
  mkdirSync(join(home, 'tasks'), { recursive: true })
  mkdirSync(proj, { recursive: true })
  writeFileSync(
    join(home, 'config.yaml'),
    [
      `server:`,
      `  port: ${port}`,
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
    ].join('\n'),
  )
  writeFileSync(join(home, 'bots', 'index.json'), JSON.stringify(bots.map((b) => ({
    ...b,
    exec_config: { ...b.exec_config, project_path: b.exec_config.project_path || proj },
  })), null, 2))
}

export function seedTasks(home, tasks) {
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
  for (const t of tasks) {
    const at = t.at || new Date().toISOString()
    const ns = BigInt(Date.parse(at)) * 1_000_000n
    const payload = {
      id: t.id,
      source: 'http',
      status: t.status,
      project_path: t.projectPath || '',
      prompt: t.title || 'e2e task',
      title: t.title || 'e2e task',
      model: t.model || '',
      created_at: at,
      updated_at: at,
      finished_at: at,
      origin_channel: t.channel,
      origin_bot_id: t.botId,
      origin_chat_id: t.chatId || '',
      logical_task_id: t.id,
      attempt: 1,
    }
    stmt.run(
      t.id,
      '',
      t.status,
      '',
      t.projectPath || '',
      ns,
      ns,
      JSON.stringify(payload),
    )
  }
  db.close()
}

export async function startServer({ home, port }) {
  if (!existsSync(BIN)) throw new Error(`缺少 ${BIN}`)
  let log = ''
  const child = spawn(BIN, [], {
    cwd: ROOT,
    env: {
      ...process.env,
      PIEQI_HOME: home,
      PIEQI_CONFIG: join(home, 'config.yaml'),
      PIEQI_SERVER_PORT: String(port),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.on('data', (c) => (log += c.toString()))
  child.stderr.on('data', (c) => (log += c.toString()))
  const base = `http://127.0.0.1:${port}`
  const deadline = Date.now() + 40_000
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(`pieqi 提前退出 code=${child.exitCode}：${log.slice(-1200)}`)
    }
    try {
      const r = await fetch(`${base}/api/tasks`)
      if (r.status === 200) return { child, base, log: () => log }
    } catch {
      /* 还没起来 */
    }
    await new Promise((r) => setTimeout(r, 300))
  }
  child.kill()
  throw new Error(`等待 /api/tasks 超时：${log.slice(-1200)}`)
}

export function overflow(page) {
  return page.evaluate(() => ({
    doc: document.documentElement.scrollWidth - window.innerWidth,
    body: document.body.scrollWidth - window.innerWidth,
  }))
}
