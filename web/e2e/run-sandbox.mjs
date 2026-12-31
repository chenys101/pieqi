#!/usr/bin/env node
// 沙箱侧真机浏览器 e2e 验收通道（唯一授权入口，2026-12-30）。
//
// 根因与对策见 lib/isolated-host.mjs 顶部：系统 Chrome 在沙箱受限身份下触发
// Chromium 空密码探测（4625）锁死共享账户；本通道只用钉版 chromium-headless-shell
// （无密码管理器组件），路径来自设置页 e2e_browser_path（pieqi 注入 PIEQI_E2E_BROWSER），
// 启动前按仓库钉版 manifest 校验 SHA-256。权限层（SandboxBrowserE2EForbidden）
// 只放行本脚本，其余浏览器 e2e 命令在沙箱内一律 policy_deny。
//
// 隔离实例二进制：优先把**本票构建**（build/pieqi.new.exe）经宿主接口
// POST /api/tasks/:id/e2e-bin 提升到 ambient 可执行目录（srt-win 拒执行会话写根
// 内的镜像，沙箱自己又写不了 ambient 目录——宿主代拷是唯一正路）。
// 无本票构建时退回 pieqi 注入的 PIEQI_E2E_BIN（宿主部署位，只读执行）。
//
// 用法（沙箱任务内，cwd=worktree）：
//   node web/e2e/run-sandbox.mjs --spec web/e2e/employees.spec.mjs [--spec ...] [--out report.md] [--port 3200]
//   node web/e2e/run-sandbox.mjs --suite employees --bin build/pieqi.new.exe   # 显式套件入口（清单 web/e2e/suites/employees.json）
//
// 退出码：0=全部通过，1=有 spec 失败或参数错误，2=环境未就绪（浏览器未配置/哈希不符/缺二进制）。

import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { e2eBrowserManifest, formatEvidenceTable, sha256File } from './lib/isolated-host.mjs'
import { loadSuite, checkSuiteCoverage } from './lib/suites.mjs'

const argv = process.argv.slice(2)
const specs = []
let out = ''
let port = '3200'
let home = ''
let bin = ''
const suites = []

for (let i = 0; i < argv.length; i++) {
  const a = argv[i]
  if (a === '--spec' && argv[i + 1]) specs.push(argv[++i])
  else if (a === '--out' && argv[i + 1]) out = argv[++i]
  else if (a === '--port' && argv[i + 1]) port = argv[++i]
  else if (a === '--home' && argv[i + 1]) home = argv[++i]
  else if (a === '--bin' && argv[i + 1]) bin = argv[++i]
  else if (a === '--suite' && argv[i + 1]) suites.push(argv[++i])
  else {
    console.error(`未知参数: ${a}`)
    process.exit(1)
  }
}
for (const name of suites) {
  try {
    if (name === 'employees') {
      const cov = checkSuiteCoverage(name)
      if (!cov.ok) {
        console.error(`[SUITE ${name}] 覆盖不一致：缺登记=${cov.missing.join(', ') || '无'} 多余=${cov.extra.join(', ') || '无'}`)
        process.exit(1)
      }
    }
    const s = loadSuite(name)
    console.log(`[SUITE ${name}] ${s.relative.length} 个 spec：${s.relative.join(', ')}`)
    specs.push(...s.specs)
  } catch (e) {
    console.error(String(e.message || e))
    process.exit(1)
  }
}
if (specs.length === 0) {
  console.error('至少需要一个 --spec <path> 或 --suite <name>')
  process.exit(1)
}

// ---- 环境预检（fail fast，不起实例）----
const browserDir = String(process.env.PIEQI_E2E_BROWSER || '').trim()
if (!browserDir) {
  console.error('[SANDBOX E2E] PIEQI_E2E_BROWSER 未注入：设置页「沙箱浏览器 e2e」未配置或任务未带该 env')
  process.exit(2)
}
const manifest = e2eBrowserManifest()
const exe = join(browserDir, manifest.exe)
if (!existsSync(exe)) {
  console.error(`[SANDBOX E2E] 钉版浏览器不存在：${exe}（宿主侧运行 build/provision-e2e-browser.ps1 -Dest ${browserDir}）`)
  process.exit(2)
}
const actual = sha256File(exe)
if (actual.toLowerCase() !== String(manifest.sha256).toLowerCase()) {
  console.error(`[SANDBOX E2E] 钉版浏览器哈希不符（期望 rev${manifest.revision}，实际 ${actual}）：拒绝启动`)
  process.exit(2)
}
bin = bin || process.env.PIEQI_BIN || ''
if (!bin) {
  // 本票有自己的构建 → 经宿主接口提升到 ambient 可执行目录（失败则退回部署位）。
  const ownBuild = resolve(join(process.cwd(), 'build', 'pieqi.new.exe'))
  const taskID = String(process.env.PIEQI_TASK_ID || '').trim()
  if (existsSync(ownBuild) && taskID) {
    const apiBase = String(process.env.PIEQI_API_BASE || 'http://127.0.0.1:3000').replace(/\/+$/, '')
    try {
      const resp = await fetch(`${apiBase}/api/tasks/${taskID}/e2e-bin`, { method: 'POST' })
      const body = await resp.json().catch(() => ({}))
      if (resp.ok && body.path && existsSync(body.path)) {
        bin = body.path
        console.log(`[SANDBOX E2E] 本票构建已提升到可执行目录：${bin}`)
      } else {
        console.error(`[SANDBOX E2E] 构建提升失败（${resp.status}: ${body.error || '未知'}），退回部署位二进制`)
      }
    } catch (e) {
      console.error(`[SANDBOX E2E] 构建提升请求失败：${e.message}，退回部署位二进制`)
    }
  }
}
bin = bin || process.env.PIEQI_E2E_BIN || ''
if (!bin || !existsSync(bin)) {
  console.error(`[SANDBOX E2E] 隔离实例二进制不可用：${bin || '(未注入 PIEQI_E2E_BIN)'}`)
  process.exit(2)
}
home = home || resolve(join(process.cwd(), 'build', '.e2e-sandbox-home'))
mkdirSync(join(home, 'tmp'), { recursive: true })

const results = []
const acRe = /^\s*\|\s*(AC-[\w.]+)\s*\|\s*(PASS|FAIL)\s*\|\s*(.+?)\s*\|\s*$/
const logRe = /^\[(AC-[\w.]+)\]\s+(PASS|FAIL)\s+(.+)$/
let failed = 0

for (const spec of specs) {
  const target = resolve(spec)
  // 硬规则预检：禁止裸 chromium.launch / channel 覆盖，必须经 launchE2EBrowser。
  const src = readFileSync(target, 'utf8')
  if (/chromium\.launch\s*\(/.test(src)) {
    console.error(`[SANDBOX E2E GUARD] ${spec} 含裸 chromium.launch，请改用 launchE2EBrowser()`)
    process.exit(1)
  }
  if (/channel\s*:\s*['"]chrome['"]/.test(src)) {
    console.error(`[SANDBOX E2E GUARD] ${spec} 含 channel:'chrome'：沙箱通道只允许钉版 headless shell`)
    process.exit(1)
  }
  console.log(`\n=== SANDBOX E2E ${spec} ===`)
  const env = {
    ...process.env,
    PIEQI_SERVER_PORT: port,
    PIEQI_BIN: resolve(bin),
    PIEQI_E2E_SANDBOX: '1',
    PIEQI_E2E_BROWSER: browserDir,
    // Playwright 临时 profile 落任务写根（沙箱可写）；截图/产物同理由 spec 写 cwd 下。
    TEMP: join(home, 'tmp'),
    TMP: join(home, 'tmp'),
  }
  const r = spawnSync(process.execPath, [target], { encoding: 'utf8', env })
  if (r.stdout) process.stdout.write(r.stdout)
  if (r.stderr) process.stderr.write(r.stderr)
  for (const line of String(r.stdout || '').split(/\r?\n/)) {
    const m = line.match(acRe) || line.match(logRe)
    if (m) results.push({ ac: m[1], ok: m[2] === 'PASS', detail: m[3] })
  }
  if (r.status !== 0) {
    failed++
    console.error(`[SANDBOX E2E] ${spec} 退出码 ${r.status}`)
  }
}

const table = formatEvidenceTable(results)
if (out) {
  mkdirSync(dirname(resolve(out)), { recursive: true })
  writeFileSync(resolve(out), table + '\n', 'utf8')
  console.log(`\n证据表已写入 ${out}`)
}
console.log(`\n沙箱侧 e2e 通道完成：${specs.length - failed}/${specs.length} 通过`)
process.exit(failed === 0 ? 0 : 1)