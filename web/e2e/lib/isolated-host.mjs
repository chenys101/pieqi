// 真机浏览器 e2e 统一入口（宿主 / 沙箱双通道，2026-12-30）。
//
// 根因背景：Chromium 密码管理器在非域 Windows + 全新 profile 下做空密码探测
// （LogonUser(当前用户, "", 交互式)），有密码账户必失败记 4625；Playwright 每次
// launch 建全新临时 profile ⇒ 每次冷启动 = 一次错密；10 次/10min 锁死账户。
// 沙箱共享账户 srt-sandbox 被锁 ⇒ srt-win CreateProcessWithLogonW 0x80070775 ⇒
// doctor token_probe_failed 批量 fail-closed。宿主账户同样会被锁（同一机制）。
//
// 双通道对策：
//   · 宿主通道 launchHostBrowser：系统 Chrome + **持久 profile**（Local State 缓存
//     探测结果）+ 双 feature 开关（抑制 Autofill 触发的设备认证查询，上游
//     Chromium#541310282 / Playwright#43036 在 Chrome 153/156/159 验证）。
//   · 沙箱通道 launchSandboxBrowser：钉版 chromium-headless-shell（content-shell
//     血统，不含 chrome/browser 密码管理器，实测 26+ 次冷启动零 4625）。路径只认
//     PIEQI_E2E_BROWSER（pieqi 从设置页 e2e_browser_path 注入沙箱任务 env），
//     并按仓库钉版 manifest 校验 SHA-256 —— 路径可配 ≠ 可执行任意代码。
// spec 统一经 launchE2EBrowser() 按 PIEQI_E2E_SANDBOX 选通道。
//
// 隔离纪律（两通道共用）：独立 PIEQI_HOME + 独立端口 + debug_skip_all_auth，
// 不连 :3000 现场、不读写 ~/.pieqi 数据、不起真实 agent；跑完即杀进程。

import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from '@playwright/test'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
export const DEFAULT_BIN = process.env.PIEQI_BIN || join(ROOT, 'build', 'pieqi.new.exe')

// 钉版 manifest 唯一真相：internal/sandbox/e2e_browser_manifest.json（Go embed 同一文件）。
const MANIFEST_PATH = join(ROOT, 'internal', 'sandbox', 'e2e_browser_manifest.json')
export function e2eBrowserManifest() {
  return JSON.parse(readFileSync(MANIFEST_PATH, 'utf8'))
}

// 宿主 Chrome 持久 profile：探测结果缓存进 Local State，跨次复用不再触发空密码探测。
const HOST_PROFILE_DIR = join(ROOT, 'build', '.e2e-chrome-profile')
// 上游验证过的抑制开关（合并进 Playwright 默认禁用列表，不覆盖调用方 args）。
const ANTI_PROBE_FEATURES = 'AutofillAiWalletPrivatePasses,AutofillAmbientAutofill'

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

// sha256File 钉版浏览器哈希（211MB 约 1s，启动前一次性校验）。
export function sha256File(path) {
  const h = createHash('sha256')
  h.update(readFileSync(path))
  return h.digest('hex')
}

// 宿主侧统一 Chrome 启动器：持久 profile + 抑制开关，参数收敛、可审计。
// 返回 Browser（spec 用 browser.newContext / browser.close）；持久 context 的
// browser() 即该 Browser，关闭它会一并关闭持久 context。
export async function launchHostBrowser(options = {}) {
  mkdirSync(HOST_PROFILE_DIR, { recursive: true })
  const { args = [], ...rest } = options
  const ctx = await chromium.launchPersistentContext(HOST_PROFILE_DIR, {
    channel: 'chrome',
    headless: true,
    args: ['--no-sandbox', `--disable-features=${ANTI_PROBE_FEATURES}`, ...args],
    ...rest,
  })
  const browser = ctx.browser()
  if (!browser) {
    await ctx.close()
    throw new Error('launchPersistentContext 未返回 Browser（Playwright 版本异常）')
  }
  return browser
}

// 沙箱侧统一浏览器启动器：只认 PIEQI_E2E_BROWSER + 钉版哈希校验。
// 拒绝 channel / 任意 executablePath 覆盖 —— 系统 Chrome 在沙箱受限身份下
// 会触发空密码探测锁死共享账户，任何绕过都不允许。
export async function launchSandboxBrowser(options = {}) {
  const dir = String(process.env.PIEQI_E2E_BROWSER || '').trim()
  if (!dir) {
    throw new Error('PIEQI_E2E_BROWSER 未配置：先到设置页「沙箱浏览器 e2e」配置目录并预装（build/provision-e2e-browser.ps1）')
  }
  if (options.channel || options.executablePath) {
    throw new Error('沙箱通道禁止 channel/executablePath 覆盖：只允许钉版 headless shell')
  }
  const m = e2eBrowserManifest()
  const exe = join(dir, m.exe)
  if (!existsSync(exe)) {
    throw new Error(`钉版浏览器不存在：${exe}（预装脚本 build/provision-e2e-browser.ps1 -Dest ${dir}）`)
  }
  const actual = sha256File(exe)
  if (actual.toLowerCase() !== String(m.sha256).toLowerCase()) {
    throw new Error(`钉版浏览器哈希不符（期望 rev${m.revision} ${m.sha256}，实际 ${actual}）：拒绝启动`)
  }
  const { args = [], ...rest } = options
  return chromium.launch({
    executablePath: exe,
    headless: true,
    args: ['--no-sandbox', ...args],
    ...rest,
  })
}

// spec 统一入口：PIEQI_E2E_SANDBOX=1（run-sandbox.mjs 设置）走沙箱通道，否则宿主通道。
export function launchE2EBrowser(options = {}) {
  return process.env.PIEQI_E2E_SANDBOX === '1'
    ? launchSandboxBrowser(options)
    : launchHostBrowser(options)
}

// 验收结论表：与 EvidenceRef 优先级①（票自报结论表）格式一致。
export function formatEvidenceTable(results) {
  const lines = ['| AC | 结论 | 证据 |', '|---|---|---|']
  for (const r of results) {
    lines.push(`| ${r.ac} | ${r.ok ? 'PASS' : 'FAIL'} | ${String(r.detail ?? '').replace(/\|/g, '\\|')} |`)
  }
  return lines.join('\n')
}