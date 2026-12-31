#!/usr/bin/env node
// 宿主侧真机浏览器 e2e 验收通道。
//
// 沙箱身份 srt-sandbox 受限令牌下启动系统 Chrome 会反复触发 4625 失败登录，
// 10 次/10min 锁死账户并连坐 doctor 探针。因此所有浏览器 e2e 一律经本通道
// 在宿主侧跑独立 PIEQI_HOME + 独立端口 + auth.debug_skip_all_auth 的隔离实例；
// 不连 :3000、不读写 ~/.pieqi、不起真实 agent。
//
// 用法：
//   node web/e2e/run-host.mjs --spec web/e2e/employees.spec.mjs [--spec ...] [--out report.md] [--port 3200]
//   node web/e2e/run-host.mjs --suite employees --bin build/pieqi.new.exe
//
// 退出码：0=全部通过，1=有 spec 失败或参数错误。

import { spawnSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { formatEvidenceTable } from './lib/isolated-host.mjs'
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

// 防呆：若被误在沙箱身份下调用，直接拒绝（避免再次触发 4625）。
const user = String(process.env.USERNAME || process.env.USER || '').toLowerCase()
if (user === 'srt-sandbox' || process.env.PIEQI_SANDBOX_SESSION) {
  console.error('宿主侧 e2e 通道禁止在沙箱身份下运行；请由宿主侧编排/人工执行')
  process.exit(1)
}

const results = []
const acRe = /^\s*\|\s*(AC-[\w.]+)\s*\|\s*(PASS|FAIL)\s*\|\s*(.+?)\s*\|\s*$/
const logRe = /^\[(AC-[\w.]+)\]\s+(PASS|FAIL)\s+(.+)$/
let failed = 0

for (const spec of specs) {
  const target = resolve(spec)
  // 硬规则预检：禁止裸启 chromium.launch，必须经 launchHostBrowser；
  // 隔离配置必须含 auth.debug_skip_all_auth: true 与 sandbox.enabled: false。
  const src = readFileSync(target, 'utf8')
  if (/chromium\.launch\s*\(/.test(src)) {
    console.error(`[HOST E2E GUARD] ${spec} 含裸 chromium.launch，请改用 launchHostBrowser()`)
    process.exit(1)
  }
  if (src.includes('config.yaml') && (!src.includes('debug_skip_all_auth: true') || !src.includes('enabled: false'))) {
    console.error(`[HOST E2E GUARD] ${spec} 隔离配置缺 auth.debug_skip_all_auth: true 或 sandbox.enabled: false`)
    process.exit(1)
  }
  console.log(`\n=== HOST E2E ${spec} ===`)
  const env = {
    ...process.env,
    PIEQI_SERVER_PORT: port,
    PIEQI_E2E_HOST_RUN: '1',
  }
  if (home) env.PIEQI_HOME = resolve(home)
  if (bin) env.PIEQI_BIN = resolve(bin)
  const r = spawnSync(process.execPath, [target], { encoding: 'utf8', env })
  if (r.stdout) process.stdout.write(r.stdout)
  if (r.stderr) process.stderr.write(r.stderr)
  for (const line of String(r.stdout || '').split(/\r?\n/)) {
    const m = line.match(acRe) || line.match(logRe)
    if (m) results.push({ ac: m[1], ok: m[2] === 'PASS', detail: m[3] })
  }
  if (r.status !== 0) {
    failed++
    console.error(`[HOST E2E] ${spec} 退出码 ${r.status}`)
  }
}

const table = formatEvidenceTable(results)
if (out) {
  mkdirSync(dirname(resolve(out)), { recursive: true })
  writeFileSync(resolve(out), table + '\n', 'utf8')
  console.log(`\n证据表已写入 ${out}`)
}
console.log(`\n宿主侧 e2e 通道完成：${specs.length - failed}/${specs.length} 通过`)
process.exit(failed === 0 ? 0 : 1)
