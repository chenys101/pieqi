#!/usr/bin/env node
// TK-07 / N3 静态检查验票（AC-2.1 / AC-6.1 / AC-6.2）
// 只读 web/src 源码，不改任何文件；退出码 0 = 全部 PASS，1 = 有 FAIL。
// 用法（任意 cwd）：node web/scripts/check-derived-layer.mjs
// 本脚本刻意放在 web/src 之外，避免自身源码污染它要统计的 grep 结果。
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { join, relative, sep } from 'node:path'

const ROOT = fileURLToPath(new URL('../../', import.meta.url))
const SRC = join(ROOT, 'web', 'src')
const rel = (f) => relative(ROOT, f).split(sep).join('/')

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    const st = statSync(p)
    if (st.isDirectory()) out.push(...walk(p))
    else if (st.isFile()) out.push(p)
  }
  return out
}

const files = walk(SRC)
const lines = new Map()
for (const f of files) {
  let text
  try { text = readFileSync(f, 'utf8') } catch { continue }
  lines.set(f, text.split(/\r?\n/).map((t, i) => ({ n: i + 1, t })))
}

const failures = []
const fmt = (f, l) => `${rel(f)}:${l.n}: ${l.t.trim()}`

// ---------- AC-2.1：vm.ts 的 delivery() 不再有 merge / publish 的 'none' 字面量赋值 ----------
const vmFile = join(SRC, 'features', 'autopilot', 'vm.ts')
const vmLines = lines.get(vmFile) ?? []
const a21Literal = vmLines.filter((l) => /merge:\s*'none'|publish:\s*'none'/.test(l.t))
// DeliveryVM 接口里不得再有 merge / publish 字段
const iStart = vmLines.findIndex((l) => /export interface DeliveryVM\s*\{/.test(l.t))
const iEnd = iStart >= 0 ? vmLines.findIndex((l, i) => i > iStart && /^\s*\}/.test(l.t)) : -1
const ifaceLines = iStart >= 0 && iEnd > iStart ? vmLines.slice(iStart, iEnd + 1) : []
const a21Iface = ifaceLines.filter((l) => /^\s*(merge|publish)\s*[?:]/.test(l.t))

// ---------- AC-6.1：组件不再用 finished 直接推导「全部完成」类布尔结论 ----------
const a61Mixed = []
const a61Cn = []
const a61Literal = []
for (const [f, ls] of lines) for (const l of ls) {
  if (/finished.*allDone|allDone.*finished/.test(l.t)) a61Mixed.push(fmt(f, l))
  if (/finished.*全部完成/.test(l.t)) a61Cn.push(fmt(f, l))
  if (l.t.includes('finished || allDone') || l.t.includes('finished ||allDone')) a61Literal.push(fmt(f, l))
}

// ---------- AC-6.2：allDone 的「赋值」全 web/src 仅 1 处，其余为引用 ----------
const ASSIGN = /\ballDone\s*=(?!=)/
const allOcc = []
const assignments = []
for (const [f, ls] of lines) for (const l of ls) {
  if (!/\ballDone\b/.test(l.t)) continue
  const isAssign = ASSIGN.test(l.t)
  allOcc.push({ file: rel(f), n: l.n, assign: isAssign })
  if (isAssign) assignments.push(fmt(f, l))
}
const viewAssign = assignments.filter((s) => /TicketsView\.vue|DeliveryView\.vue/.test(s))

// ---------- 输出：逐条数字，供报告引用 ----------
console.log(`扫描根：web/src（${files.length} 个文件）`)
console.log(`AC-2.1  vm.ts 内 merge/publish 'none' 字面量赋值 : ${a21Literal.length} 处`)
console.log(`        DeliveryVM 接口内 merge/publish 字段     : ${a21Iface.length} 处`)
console.log(`AC-6.1  finished.*allDone 或 allDone.*finished   : ${a61Mixed.length} 处`)
console.log(`        finished.*全部完成                       : ${a61Cn.length} 处`)
console.log(`        'finished || allDone' 字面量（design §4） : ${a61Literal.length} 处`)
console.log(`AC-6.2  allDone 出现总数                         : ${allOcc.length} 处 / ${new Set(allOcc.map((o) => o.file)).size} 个文件`)
console.log(`        allDone 赋值                             : ${assignments.length} 处`)
for (const s of assignments) console.log(`          -> ${s}`)
console.log(`        TicketsView.vue / DeliveryView.vue 内赋值 : ${viewAssign.length} 处`)

if (a21Literal.length || a21Iface.length) failures.push('AC-2.1：vm.ts 仍有 merge/publish 的 none 字面量或 DeliveryVM 字段')
if (a61Mixed.length || a61Cn.length || a61Literal.length) failures.push('AC-6.1：仍有 finished 直接推导「全部完成」类结论')
if (assignments.length !== 1) failures.push(`AC-6.2：allDone 赋值应为 1 处，实测 ${assignments.length} 处`)
if (!assignments.length || !/vm\.ts:/.test(assignments[0])) failures.push('AC-6.2：唯一赋值不在 vm.ts 派生层')
if (viewAssign.length) failures.push('AC-6.2：TicketsView.vue / DeliveryView.vue 内出现第二个 allDone =')

console.log('')
console.log(`总评：${failures.length ? 'FAIL' : 'PASS'}`)
if (failures.length) for (const f of failures) console.log(`  FAIL  ${f}`)
process.exit(failures.length ? 1 : 0)
