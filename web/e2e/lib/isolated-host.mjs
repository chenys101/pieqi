// 宿主侧隔离实例通道（真机浏览器 e2e 统一入口）。
//
// 纪律：沙箱身份（srt-sandbox）受限令牌下启动系统 Chrome 会反复触发 4625 失败登录，
// 10 次/10min 锁死账户并连坐 doctor 探针。因此浏览器真机 e2e 一律在宿主侧跑
// 独立 PIEQI_HOME + 独立端口 + debug_skip_all_auth 的隔离实例，不连 :3000、
// 不读写 ~/.pieqi、不起真实 agent；跑完即杀进程。
//
// 本模块提供：隔离配置模板、隔离实例启动器、统一 Chrome 启动器、验收结论表生成。

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from '@playwright/test'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
export const DEFAULT_BIN = process.env.PIEQI_BIN || join(ROOT, 'build', 'pieqi.new.exe')

// 隔离实例配置：仅对该实例进程生效，主服务 :3000 的鉴权/沙箱策略完全不动。
export function isolatedConfigYAML(port) {
  return [
    'server:',
    `  port: ${port}`,
    'api:',
    '  enabled: true',
    '  token: ""',
    'auth:',
    '  debug_skip_all_auth: true',
    'sandbox:',
    '  enabled: false',
    'channels:',
    '  lark:',
    '    enabled: false',
    'pieqi:',
    '  enabled: true',
    '  trace_gate: off',
    '  use_worktrees: false',
    '',
  ].join('\n')
}

export function writeIsolatedConfig(home, port) {
  mkdirSync(home, { recursive: true })
  const path = join(home, 'config.yaml')
  writeFileSync(path, isolatedConfigYAML(port), 'utf8')
  return path
}

export async function startIsolatedServer({ home, port, bin = DEFAULT_BIN }) {
  if (!existsSync(bin)) throw new Error(`缺少 ${bin}`)
  writeIsolatedConfig(home, port)
  let log = ''
  const child = spawn(bin, [], {
    cwd: ROOT,
    env: {
      ...process.env,
      PIEQI_HOME: home,
      PIEQI_CONFIG: join(home, 'config.yaml'),
      PIEQI_SERVER_PORT: String(port),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.on('data', (c) => { log += c.toString() })
  child.stderr.on('data', (c) => { log += c.toString() })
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

// 宿主侧统一 Chrome 启动器：所有 e2e spec 必须经此函数，参数收敛、可审计。
export function launchHostBrowser(options = {}) {
  return chromium.launch({
    channel: 'chrome',
    headless: true,
    args: ['--no-sandbox'],
    ...options,
  })
}

// 验收结论表：与 EvidenceRef 优先级①（票自报结论表）格式一致。
export function formatEvidenceTable(results) {
  const lines = ['| AC | 结论 | 证据 |', '|---|---|---|']
  for (const r of results) {
    lines.push(`| ${r.ac} | ${r.ok ? 'PASS' : 'FAIL'} | ${String(r.detail ?? '').replace(/\|/g, '\\|')} |`)
  }
  return lines.join('\n')
}
