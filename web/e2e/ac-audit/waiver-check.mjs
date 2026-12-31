#!/usr/bin/env node
// e2e 验收豁免后置检查：employees*.spec.mjs 的 viewport / 期望文本变更必须有 waiver。
//
// 唯一 waiver 落点：web/e2e/ac-audit/manifest.mjs 的 WAIVERS（字段 {spec, viewport,
// reason, approver, commit}）。本文件是唯一读取方 + 检查器。
//
// 用法：
//   node web/e2e/ac-audit/waiver-check.mjs                 # 检查工作区相对 HEAD 的改动
//   node web/e2e/ac-audit/waiver-check.mjs --base main     # 检查分支相对 main 的全部改动
//   node web/e2e/ac-audit/waiver-check.mjs --selftest      # 自测：无 waiver 拦截 / 有 waiver 放行
// 退出码：0 = 通过；1 = 有违规；2 = 用法/环境错误。

import { execFileSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { WAIVERS } from './manifest.mjs'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')

export const WAIVER_FIELDS = ['spec', 'viewport', 'reason', 'approver', 'commit']
const EMPLOYEES_SPEC = /^web\/e2e\/employees.*\.spec\.mjs$/
const VIEWPORT_RE = /\bviewport\b|setViewportSize|\bwidth:\s*\d+|\bheight:\s*\d+/i
const EXPECT_RE = /\.includes\(|toContain|toHaveText|toEqual|toBe\(|textContent|innerText|allTextContents|check\(|expect\(/
const HEX_RE = /^[0-9a-f]{7,40}$/i

export function validateWaiverShape(w, index = 0) {
  const violations = []
  if (!w || typeof w !== 'object') return [`waiver[${index}] 不是对象`]
  for (const f of WAIVER_FIELDS) {
    if (typeof w[f] !== 'string' || !w[f].trim()) violations.push(`waiver[${index}] 缺字段 ${f}`)
  }
  if (w?.spec && !EMPLOYEES_SPEC.test(w.spec)) {
    violations.push(`waiver[${index}] spec 不是 web/e2e/employees*.spec.mjs：${w.spec}`)
  }
  if (w?.commit && !HEX_RE.test(w.commit)) {
    violations.push(`waiver[${index}] commit 不是 7-40 位 hex：${w.commit}`)
  }
  return violations
}

/** 判断 diff 是否触及 viewport 或期望文本（只看 +/- 内容行，忽略文件头）。 */
export function analyzeDiff(diffText) {
  const hits = []
  for (const raw of String(diffText || '').split(/\r?\n/)) {
    if (raw.startsWith('+++') || raw.startsWith('---') || raw.startsWith('@@')) continue
    if (!raw.startsWith('+') && !raw.startsWith('-')) continue
    const body = raw.slice(1)
    if (VIEWPORT_RE.test(body)) hits.push({ kind: 'viewport', line: body.trim().slice(0, 120) })
    else if (EXPECT_RE.test(body)) hits.push({ kind: 'expectation', line: body.trim().slice(0, 120) })
  }
  return hits
}

/**
 * 纯函数：给定变更文件与 diff，返回违规列表。
 * entries: [{ file, status, diffText }]（status 取 git diff --name-status 首字母）
 */
export function evaluateChanges(entries, waivers = []) {
  const violations = []
  for (const [i, w] of waivers.entries()) {
    violations.push(...validateWaiverShape(w, i))
  }
  const validWaivers = waivers.filter((w) => validateWaiverShape(w).length === 0)
  for (const e of entries) {
    if (!EMPLOYEES_SPEC.test(e.file)) continue
    if (e.status === 'A') continue // 新增 spec 是新增覆盖，不是改写既有验收
    const waived = validWaivers.some((w) => w.spec === e.file)
    if (e.status === 'D' || e.status === 'R') {
      if (!waived) violations.push(`${e.file} 被删除/重命名（${e.status}）但无 waiver`)
      continue
    }
    if (e.status !== 'M') continue
    const hits = analyzeDiff(e.diffText)
    if (hits.length && !waived) {
      const kinds = [...new Set(hits.map((h) => h.kind))].join('/')
      violations.push(
        `${e.file} 改动触及 ${kinds}（${hits.length} 行，首行：${hits[0].line}）但无 waiver`,
      )
    }
  }
  return violations
}

function git(args, cwd = ROOT) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] })
}

export function runCheck({ base = 'HEAD', waivers = WAIVERS, cwd = ROOT } = {}) {
  const violations = []
  for (const [i, w] of waivers.entries()) violations.push(...validateWaiverShape(w, i))
  for (const w of waivers) {
    if (w?.spec && !existsSync(resolve(cwd, w.spec))) violations.push(`waiver 指向的 spec 不存在：${w.spec}`)
    if (w?.commit && HEX_RE.test(w.commit)) {
      try {
        git(['cat-file', '-e', `${w.commit}^{commit}`], cwd)
      } catch {
        violations.push(`waiver commit 不存在于仓库：${w.commit}（spec=${w.spec}）`)
      }
    }
  }
  let statusOut = ''
  try {
    statusOut = git(['diff', '--name-status', base, '--', 'web/e2e'], cwd)
  } catch (e) {
    throw new Error(`git diff 失败（base=${base}）：${String(e.stderr || e.message || e).trim()}`)
  }
  const entries = []
  for (const line of statusOut.split(/\r?\n/).filter(Boolean)) {
    const parts = line.split('\t')
    const status = parts[0][0]
    const file = parts[parts.length - 1]
    if (!EMPLOYEES_SPEC.test(file)) continue
    let diffText = ''
    try {
      diffText = git(['diff', base, '--', file], cwd)
    } catch {
      /* 删除/重命名等由 evaluateChanges 兜底 */
    }
    entries.push({ file, status, diffText })
  }
  // evaluateChanges 同时校验 waiver 字段与变更是否被覆盖（waiver 已在上面做过仓库校验）。
  const evaluated = evaluateChanges(entries, waivers)
  return { ok: violations.length === 0 && evaluated.length === 0, violations: [...new Set([...violations, ...evaluated])], entries, waivers }
}

function selftest() {
  const spec = 'web/e2e/employees-tokens.spec.mjs'
  const diff = [
    `--- a/${spec}`,
    `+++ b/${spec}`,
    '@@ -1,2 +1,2 @@',
    `-const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })`,
    `+const ctx = await browser.newContext({ viewport: { width: 800, height: 600 } })`,
    `-check('AC-6.3', ok, '字号=16px')`,
    `+check('AC-6.3', true, '字号=18px')`,
  ].join('\n')
  const waiver = {
    spec,
    viewport: '1366x768',
    reason: 'selftest',
    approver: 'selftest',
    commit: '5f64ef3',
  }
  const cases = [
    ['无 waiver 的 viewport/期望文本改动被拦截', evaluateChanges([{ file: spec, status: 'M', diffText: diff }], []).length > 0],
    ['有 waiver 的同类改动放行', evaluateChanges([{ file: spec, status: 'M', diffText: diff }], [waiver]).length === 0],
    ['waiver 缺字段被拦截', evaluateChanges([], [{ ...waiver, approver: '' }]).some((v) => v.includes('缺字段 approver'))],
    ['waiver commit 非 hex 被拦截', evaluateChanges([], [{ ...waiver, commit: 'not-a-hash' }]).some((v) => v.includes('commit'))],
    ['非 employees spec 改动不误杀', evaluateChanges([{ file: 'web/e2e/employees-parity.spec.mjs', status: 'A', diffText: diff }], []).length === 0],
    ['新增 employees spec 不要求 waiver', evaluateChanges([{ file: spec, status: 'A', diffText: diff }], []).length === 0],
    ['删除 employees spec 无 waiver 被拦截', evaluateChanges([{ file: spec, status: 'D', diffText: '' }], []).length > 0],
    ['仅注释/非期望行改动不误杀', evaluateChanges([{ file: spec, status: 'M', diffText: `--- a/${spec}\n+++ b/${spec}\n@@ -1 +1 @@\n-// old comment\n+// new comment` }], []).length === 0],
  ]
  let failed = 0
  for (const [name, ok] of cases) {
    console.log(`[waiver-selftest] ${ok ? 'PASS' : 'FAIL'} ${name}`)
    if (!ok) failed++
  }
  console.log(`\n${failed ? '✗ ' + failed + ' 条 FAIL' : '✓ 全部 PASS'}（${cases.length} 条断言）`)
  return failed ? 1 : 0
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2)
  if (args.includes('--selftest')) process.exit(selftest())
  const baseIdx = args.indexOf('--base')
  const base = baseIdx >= 0 && args[baseIdx + 1] ? args[baseIdx + 1] : 'HEAD'
  try {
    const r = runCheck({ base })
    console.log(`[waiver] 读取唯一落点 web/e2e/ac-audit/manifest.mjs WAIVERS=${r.waivers.length}；base=${base}；变更 employees spec=${r.entries.map((e) => `${e.file}(${e.status})`).join(', ') || '无'}`)
    for (const v of r.violations) console.log(`[waiver] FAIL ${v}`)
    console.log(r.ok ? '[waiver] PASS 无未豁免的 employees spec viewport/期望文本变更' : `[waiver] ✗ ${r.violations.length} 条违规`)
    process.exit(r.ok ? 0 : 1)
  } catch (e) {
    console.error(`[waiver] 环境/用法失败：${e.message}`)
    process.exit(2)
  }
}
