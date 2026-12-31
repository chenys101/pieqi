// 显式 e2e 套件清单加载器（唯一落点：web/e2e/suites/<name>.json）。
//
// 为什么需要：run-sandbox.mjs / run-host.mjs 原先只认 --spec，employees 系列
// 没有统一入口，也没人保证新 spec 会被纳入。套件清单把「有哪些 employees spec」
// 固化成可读 JSON，并由 checkSuiteCoverage() 防止新增 employees*.spec.mjs 漏登记。
//
// 用法（CLI 自检）：
//   node web/e2e/lib/suites.mjs --check        # 校验清单与磁盘 employees*.spec.mjs 一致
//   node web/e2e/lib/suites.mjs --list employees

import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
export const ROOT = resolve(HERE, '../../..')
export const SUITES_DIR = resolve(HERE, '../suites')

export function listSuiteNames() {
  if (!existsSync(SUITES_DIR)) return []
  return readdirSync(SUITES_DIR)
    .filter((f) => f.endsWith('.json'))
    .map((f) => f.replace(/\.json$/, ''))
    .sort()
}

export function loadSuite(name) {
  const file = join(SUITES_DIR, `${name}.json`)
  if (!existsSync(file)) {
    throw new Error(`未知套件「${name}」（可用：${listSuiteNames().join(', ') || '无'}）`)
  }
  const raw = JSON.parse(readFileSync(file, 'utf8'))
  if (!Array.isArray(raw.specs) || raw.specs.length === 0) {
    throw new Error(`套件「${name}」缺少 specs 数组`)
  }
  const specs = raw.specs.map((p) => resolve(ROOT, p))
  const missing = raw.specs.filter((_, i) => !existsSync(specs[i]))
  if (missing.length) {
    throw new Error(`套件「${name}」列出的 spec 不存在：${missing.join(', ')}`)
  }
  return { name, description: raw.description || '', specs, relative: raw.specs }
}

/** 校验套件是否覆盖磁盘上全部 employees*.spec.mjs（防止新 spec 漏登记）。 */
export function checkSuiteCoverage(name = 'employees') {
  const suite = loadSuite(name)
  const listed = new Set(suite.relative.map((p) => p.replace(/^web\/e2e\//, '')))
  const onDisk = readdirSync(resolve(HERE, '..'))
    .filter((f) => /^employees.*\.spec\.mjs$/.test(f))
    .sort()
  const missing = onDisk.filter((f) => !listed.has(f))
  const extra = [...listed].filter((f) => !onDisk.includes(f))
  return { ok: missing.length === 0 && extra.length === 0, listed: [...listed], onDisk, missing, extra }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2)
  if (args.includes('--check')) {
    const name = args[args.indexOf('--check') + 1] && !args[args.indexOf('--check') + 1].startsWith('--')
      ? args[args.indexOf('--check') + 1]
      : 'employees'
    const r = checkSuiteCoverage(name)
    if (!r.ok) {
      console.error(`[suites] ✗ 套件「${name}」覆盖不一致：缺登记=${r.missing.join(', ') || '无'} 多余=${r.extra.join(', ') || '无'}`)
      process.exit(1)
    }
    console.log(`[suites] ✓ 套件「${name}」覆盖磁盘 ${r.onDisk.length} 个 employees*.spec.mjs（${r.listed.length} 条）`)
    process.exit(0)
  }
  if (args.includes('--list')) {
    const name = args[args.indexOf('--list') + 1] || 'employees'
    const s = loadSuite(name)
    for (const p of s.relative) console.log(p)
    process.exit(0)
  }
  console.log(`可用套件：${listSuiteNames().join(', ')}`)
}
