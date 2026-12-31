#!/usr/bin/env node
// AC 验法块闸门：读 requirement.md，逐条判「有没有验法块 / 块能不能执行」。
//
// 为什么在产品脚本目录而不是 web/e2e：
//   这个解析器被**运行时**调用（Go 在 PutProposal 里 exec node 跑它），不是只给
//   审计器用。产品依赖测试目录是反向依赖，一次目录清理就会让闸门静默失效。
//
// 用法：
//   node web/scripts/ac-gate.mjs <requirement.md> [--json]   # 文件（四键）
//   node web/scripts/ac-gate.mjs --stdin [--json]            # 从 stdin 读全文（Go 用这个）
//   node web/scripts/ac-gate.mjs --doc <文档.md> [--json]    # 结构校验（章节推进用）
//
// --stdin 一定输出 JSON（Go 要解析 stdout）；文件模式默认输出表格；
// --doc 恒输出 JSON（结构规则，不含四键条目），退出码 0 / 1 / 2 与 --stdin 同义但判据独立。
// 退出码：0 = 全部通过；1 = 有 AC 不合格 / 结构不合格；2 = 用法错误 / 读不到输入。
//
// 判据只有两条：
//   1. AC 下有没有验法块（缺块 = 规则1 缺 assert）；
//   2. 有块时 reach / probe / assert 是否齐、probe 能不能解析、assert 能不能求值。
// 动态档（真命中元素、改前必须红）不在本文件，见 web/e2e/ac-audit。

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

// ── 解析 ────────────────────────────────────────────────────────────────────
//
// 固定格式（每条 AC 下，缩进两格；块前留一个空行 —— 导入器会把紧邻 AC 的
// 非空续行并进正文，空行是零 Go 改动的隔离）：
//
//   - **AC-5.3** 一句话。
//
//     - 验法：`e2e/layout/fixture.spec.ts` @375
//     - reach：`/__e2e/requirement/b42c84c7?v=session`
//     - probe：`.cvtabs`、`.cvtabs > .stages`
//     - assert：`cvtabs.scrollWidth <= cvtabs.clientWidth`
//
// 多帧 / 多视口：`；` 分隔 step；验法里的 `@375` / `@1264` / `@1440` 生成视口。
// 只有这四个键会被认；格式说明见 docs/notes/ssdd-chapters.md「AC 验法块」。

const AC_LINE = /^[-*]\s+\*\*(AC-\d+\.\d+)\*\*\s*(.*)$/
const UC_LINE = /^###\s+(UC-\d+)\s*(.*)$/
const KEY_LINE = /^\s+[-*]\s*(验法|reach|probe|assert)\s*[：:]\s*(.*)$/

const VIEWPORTS = { 375: 667, 1264: 625, 1440: 900 }

/** 去掉行内代码反引号（导入器同样剥反引号，这里保持同一个可读形态）。 */
function stripCode(s) {
  return s.replace(/`([^`]*)`/g, '$1').trim()
}

function viewportOf(width) {
  return { width, height: VIEWPORTS[width] ?? 900 }
}

/** 从验法文本推导 kind：spec 文件 = e2e；人验词 = human；其余按源码路径。 */
export function kindOf(verifier = '') {
  if (/\.spec\.[cm]?[jt]sx?/.test(verifier)) return 'e2e'
  if (/人验|真机|人工/.test(verifier)) return 'human'
  if (verifier) return 'static'
  return ''
}

/**
 * 解析 requirement.md 里的 AC 与验法块。
 * 返回 [{ id, text, line, uc, block: null | { verifier, viewports, reach[], probe[][], assert[] } }]
 *
 * line（1 基行号）与 uc（所属 UC-n）是结构校验器用的加法字段：让 doc-structure.mjs
 * 只消费解析结果，不必再定义一份 AC/UC 正则。四键链路只看 id/text/block，行为不变。
 */
export function parseAcBlocks(md) {
  const out = []
  let cur = null
  let curUC = ''
  const flush = () => {
    if (cur) out.push(cur)
    cur = null
  }

  const ensureBlock = () => {
    if (!cur.block) cur.block = { verifier: '', viewports: [], reach: [], probe: [], assert: [] }
    return cur.block
  }

  for (const [idx, raw] of md.split('\n').entries()) {
    const line = raw.replace(/\r$/, '')
    const lineNo = idx + 1
    const trimmed = line.trim()

    const uc = UC_LINE.exec(trimmed)
    if (uc) {
      flush()
      curUC = uc[1]
      continue
    }
    const ac = AC_LINE.exec(trimmed)
    if (ac) {
      flush()
      cur = { id: ac[1], text: stripCode(ac[2]), line: lineNo, uc: curUC, block: null }
      continue
    }
    const key = KEY_LINE.exec(line)
    if (!key || !cur) continue

    const block = ensureBlock()
    const value = stripCode(key[2])
    switch (key[1]) {
      case '验法':
        block.verifier = value
        block.viewports = [...value.matchAll(/@(\d{3,4})\b/g)].map((m) => Number(m[1]))
        break
      case 'reach':
        block.reach = value.split('；').map((s) => s.trim()).filter(Boolean)
        break
      case 'probe':
        block.probe = value
          .split('；')
          .map((group) => group.split('、').map((s) => s.trim()).filter(Boolean))
          .filter((group) => group.length > 0)
        break
      case 'assert':
        block.assert = value.split('；').map((s) => s.trim()).filter(Boolean)
        break
    }
  }
  flush()
  return out
}

/** 验法块 → 审计器的 steps（不是每条 AC 都有块；无块返回空数组）。 */
export function stepsFromBlock(block) {
  if (!block) return []
  const reaches = block.reach ?? []
  const probes = block.probe ?? []
  const asserts = block.assert ?? []
  const count = Math.max(reaches.length, probes.length, asserts.length, 1)
  const viewports = (block.viewports ?? []).map(viewportOf)

  const build = (i, viewport) => {
    const step = {
      reach: reaches[i] ?? reaches[0] ?? '',
      probe: probes[i] ?? probes[0] ?? [],
      assert: asserts[i] ?? asserts[0] ?? '',
    }
    if (viewport) step.viewport = viewport
    return step
  }

  // 单 step + 多视口：同一套观测在多个宽度各量一次。
  if (count === 1 && viewports.length > 1) return viewports.map((vp) => build(0, vp))
  // 多 step + 单视口：视口对所有 step 生效；多视口按序对齐。
  const vpAt = (i) => viewports[i] ?? (viewports.length === 1 ? viewports[0] : undefined)
  return Array.from({ length: count }, (_, i) => build(i, vpAt(i)))
}

/** 一条 AC → 静态档条目。块缺失时不在这里判，交给调用方报「规则1 缺 assert」。 */
export function entryFromAc(ac, fallback = {}) {
  const block = ac.block
  return {
    id: ac.id,
    text: ac.text || fallback.text || '',
    kind: kindOf(block?.verifier) || fallback.kind || 'e2e',
    viewport: fallback.viewport,
    steps: stepsFromBlock(block),
    verifier: block?.verifier ?? '',
    preRed: fallback.preRed ?? 'unproven',
    evidence: fallback.evidence ?? 'none',
    source: 'md',
  }
}

/** 把文档里的验法块合进既有声明表：块优先，未被块覆盖的条目保持原样。 */
export function mergeBlocks(manifest, acs) {
  const byId = new Map(acs.map((ac) => [ac.id, ac]))
  return manifest.map((entry) => {
    const ac = byId.get(entry.id)
    if (!ac?.block) return { ...entry, source: 'manifest' }
    const fromMd = entryFromAc(ac, entry)
    return { ...entry, steps: fromMd.steps, verifier: fromMd.verifier, source: 'md' }
  })
}

export const MISSING_BLOCK = '规则1 缺 assert：AC 下没有验法块（验法 / reach / probe / assert）'

// ── 规则 1~4（只解析，不执行） ───────────────────────────────────────────────

const KINDS = new Set(['e2e', 'static', 'human'])
const NATURAL = /[\u4e00-\u9fff，。；：！？、]/
const SELECTOR_OK = /^[.#\[\]="'>+~*:a-zA-Z0-9_\-\\\s(),^$|]+$/
const PATH_OK = /^[\w./\\-]+$/
const PSEUDO = /::(before|after)\b/
const GEOMETRY = /scrollWidth|getBoundingClientRect/
// UI 类 AC：文本里带可量测的几何数字（\d+px / 列数N / 宽度N / 高度N）。
// 这类 AC 的 assert 必须也出现数值几何，否则「看起来验了、实际没量数字」。
// 只认显式单位/列数，避免把「高 57」「3 项」这类描述误判成 UI 几何 AC。
const UI_GEOMETRY_TEXT = /\d+(?:\.\d+)?\s*px|列数\s*[:：=]?\s*\d+|(?:宽|高)度\s*[:：=]?\s*\d+/
const ASSERT_GEOMETRY =
  /\d+(?:\.\d+)?\s*px|\b(?:width|height|scrollWidth|clientWidth|offsetWidth|cols?|columns?|列数|行数)\b|(?:宽|高)度?\s*[:：=]?\s*\d+/i

const HTML_TAGS = new Set([
  'html', 'body', 'button', 'input', 'textarea', 'select', 'option', 'label',
  'div', 'span', 'a', 'img', 'svg', 'table', 'tr', 'td', 'th', 'ul', 'ol', 'li',
  'section', 'article', 'header', 'footer', 'main', 'nav', 'form', 'p', 'h1',
  'h2', 'h3', 'h4', 'h5', 'h6', 'code', 'pre', 'details', 'summary',
])

function isSelectorLike(sel) {
  if (typeof sel !== 'string') return false
  const s = sel.trim()
  if (!s || NATURAL.test(s)) return false
  if (s === 'document.documentElement' || s === 'document.body') return true
  if (HTML_TAGS.has(s)) return true
  // 自然语言（"the summary text"）没有 . # [ : > 等选择器记号；有记号才认。
  return /[.#\[:>+~*]/.test(s) && SELECTOR_OK.test(s)
}

function isPathLike(probe) {
  if (typeof probe !== 'string') return false
  const s = probe.trim()
  return !!s && !NATURAL.test(s) && PATH_OK.test(s) && /[./\\]/.test(s)
}

function parseableAssert(expr) {
  try {
    // 只构造函数体，不调用；SyntaxError 即不可求值。
    // eslint-disable-next-line no-new-func
    new Function(`return (${expr})`)
    return true
  } catch {
    return false
  }
}

function stepsOf(entry) {
  if (Array.isArray(entry.steps) && entry.steps.length) return entry.steps
  return [{ reach: entry.reach, probe: entry.probe, assert: entry.assert }]
}

export function auditStaticEntry(entry) {
  const violations = []

  if (!KINDS.has(entry.kind)) {
    violations.push('规则1 结构不完整：kind 缺失或不是 e2e/static/human')
  }

  for (const [i, step] of stepsOf(entry).entries()) {
    const where = stepsOf(entry).length > 1 ? `step[${i}] ` : ''

    if (!step.reach || (Array.isArray(step.reach) && step.reach.length === 0)) {
      violations.push(`规则1 结构不完整：${where}reach 为空`)
    }
    if (!Array.isArray(step.probe) || step.probe.length === 0) {
      violations.push(`规则1 结构不完整：${where}probe 为空`)
    }
    if (typeof step.assert !== 'string' || !step.assert.trim()) {
      violations.push(`规则1 结构不完整：${where}assert 为空`)
    }

    for (const probe of step.probe ?? []) {
      const ok = entry.kind === 'static' ? isPathLike(probe) : isSelectorLike(probe)
      if (!ok) {
        violations.push(`规则2 probe 声明不可解析（${entry.kind}）：${probe}`)
      }
    }

    const hasPseudo = (step.probe ?? []).some((p) => PSEUDO.test(p))
    if (hasPseudo && !GEOMETRY.test(step.assert ?? '')) {
      violations.push(
        `规则3 伪元素未配几何：probe 含 ::before/::after，assert 无 scrollWidth/getBoundingClientRect`,
      )
    }

    if (typeof step.assert === 'string' && step.assert.trim() && !parseableAssert(step.assert)) {
      violations.push(`规则4 assert 不可求值：${step.assert}`)
    }

    // 规则8：UI 类 AC 的 assert 必须含数值几何（\d+px / 列数 / width / height）。
    if (UI_GEOMETRY_TEXT.test(entry.text ?? '') && typeof step.assert === 'string' && step.assert.trim()) {
      if (!ASSERT_GEOMETRY.test(step.assert)) {
        violations.push(
          `规则8 UI 类 AC 的 assert 缺少数值几何（需含 \\d+px / 列数 / width / height）：${step.assert}`,
        )
      }
    }
  }

  return { pass: violations.length === 0, violations }
}

// ── 文档全文 → 逐条结论（闸门与 CLI 共用） ──────────────────────────────────

/**
 * @returns {{ acs: number, static: Array<{id: string, pass: boolean, violations: string[]}>, ok: boolean }}
 */
export function auditMarkdown(md) {
  const acs = parseAcBlocks(md)
  const rows = acs.map((ac) => {
    if (!ac.block) return { id: ac.id, pass: false, violations: [MISSING_BLOCK] }
    return { id: ac.id, ...auditStaticEntry(entryFromAc(ac)) }
  })
  return { acs: acs.length, static: rows, ok: rows.every((r) => r.pass) }
}

// ── 拆票门禁：未收敛项清单（Q3-2） ────────────────────────────────────────────
//
// 读结构化 plan payload（GET /api/requirements/:id/plan 的响应或 PlanDraft JSON），
// 对「空间账/设计基线标出的未收敛项」逐项检查：
//   · 条目带 `resolved:<commit>`（7-40 位 hex）→ 视为已收敛；
//   · 或带 ticket/tickets 且能在 plan 的节点/票里找到对应编号 → 视为已排票；
//   · 两者都没有 → 阻断发布计划并输出缺失清单。

export function parsePlanPayload(raw) {
  const obj = typeof raw === 'string' ? JSON.parse(raw) : raw
  const draft = obj?.draft && typeof obj.draft === 'object' ? obj.draft : obj
  const nodes = Array.isArray(draft?.nodes) ? draft.nodes : []
  const refs = new Set()
  for (const n of nodes) {
    if (n?.node_id) refs.add(String(n.node_id))
    if (n?.title) refs.add(String(n.title))
    if (n?.prompt) refs.add(String(n.prompt))
    for (const t of Array.isArray(n?.tickets) ? n.tickets : []) {
      if (t?.id) refs.add(String(t.id))
      if (t?.title) refs.add(String(t.title))
    }
  }
  return { nodes, refs }
}

export function checkUnresolvedItems(plan, manifest) {
  const { refs } = parsePlanPayload(plan)
  const items = Array.isArray(manifest) ? manifest : Array.isArray(manifest?.items) ? manifest.items : []
  const missing = []
  const rows = []
  for (const item of items) {
    const id = String(item?.id ?? item?.view ?? '(unnamed)')
    const resolution = String(item?.resolution ?? item?.status ?? '').trim()
    const resolved = /^resolved:[0-9a-f]{7,40}$/i.test(resolution)
    const tickets = []
    if (item?.ticket) tickets.push(String(item.ticket))
    if (Array.isArray(item?.tickets)) tickets.push(...item.tickets.map(String))
    const mappedTicket = tickets.find((t) => refs.has(t))
    const ok = resolved || !!mappedTicket
    rows.push({ id, ok, resolution, ticket: mappedTicket || tickets.join(',') || '' })
    if (!ok) {
      missing.push({
        id,
        label: item?.label || item?.view || id,
        reason: '缺票号（plan 节点/票里找不到）且未标 resolved:<commit>',
      })
    }
  }
  return { ok: missing.length === 0, total: items.length, missing, rows }
}

// ── CLI ─────────────────────────────────────────────────────────────────────

function usage() {
  return [
    '用法：node web/scripts/ac-gate.mjs <requirement.md> [--json]',
    '      node web/scripts/ac-gate.mjs --stdin [--json]',
    '      node web/scripts/ac-gate.mjs --doc <文档.md> [--json]',
    '      node web/scripts/ac-gate.mjs --plan <plan.json> [--unresolved <items.json>] [--json]',
    '      node web/scripts/ac-gate.mjs --selftest',
  ].join('\n')
}

// ── --doc：结构校验分支 ───────────────────────────────────────────────────────
//
// 为什么单独一个函数 + 动态 import：
//   doc-structure.mjs 静态 import 本文件的 parseAcBlocks；本文件若再静态 import
//   doc-structure.mjs 就成了静态循环依赖。动态 import 让两条链路不互相牵扯。
//   --doc 只跑结构规则，绝不调用 auditMarkdown（四键判据属于拆票闸门）。
//
// 退出码三态（与 --stdin 同义但判据独立、输出不合并）：
//   0 结构全过（warn 不影响）；1 结构不合格；2 用法错 / 文件不存在 / 校验器自身故障。
async function mainDoc(argv) {
  const file = argv.find((a) => !a.startsWith('--'))
  if (!file || argv.includes('--stdin')) {
    console.log(JSON.stringify({ error: usage() }))
    return 2
  }
  let md
  try {
    md = readFileSync(resolve(process.cwd(), file), 'utf8')
  } catch (err) {
    console.log(JSON.stringify({ error: `读不到 ${file}：${err.message}` }))
    return 2
  }
  try {
    const { validateStructure } = await import('./doc-structure.mjs')
    const report = validateStructure(md, file)
    console.log(JSON.stringify({ source: file, mode: 'structure', ...report }, null, 2))
    return report.ok ? 0 : 1
  } catch (err) {
    console.log(JSON.stringify({ error: `结构校验器故障：${err && err.message ? err.message : String(err)}` }))
    return 2
  }
}

function printTable(source, report) {
  console.log(`文档：${source}（${report.acs} 条 AC）`)
  console.log('| AC 编号 | 静态 | 违反规则 |')
  console.log('|---|---|---|')
  for (const r of report.static) {
    console.log(`| ${r.id} | ${r.pass ? 'pass' : 'fail'} | ${r.violations.join('；') || '—'} |`)
  }
  const failed = report.static.filter((r) => !r.pass)
  console.log(
    `\n静态闸门：${report.static.length - failed.length} pass / ${failed.length} fail` +
      (failed.length ? `（${failed.map((r) => r.id).join(', ')}）` : ''),
  )
}

function main(argv) {
  const json = argv.includes('--json')
  const stdin = argv.includes('--stdin')
  const file = argv.find((a) => !a.startsWith('--'))

  if (stdin && file) {
    console.error(usage())
    return 2
  }

  let source = 'stdin'
  let md = ''
  if (stdin) {
    try {
      md = readFileSync(0, 'utf8')
    } catch (err) {
      console.error(`读 stdin 失败：${err.message}`)
      return 2
    }
  } else {
    if (!file) {
      console.error(usage())
      return 2
    }
    source = file
    try {
      md = readFileSync(resolve(process.cwd(), file), 'utf8')
    } catch (err) {
      console.error(`读不到 ${file}：${err.message}`)
      return 2
    }
  }

  const report = auditMarkdown(md)
  // --stdin 恒输出 JSON：Go 只解析 stdout，不靠退出码区分「不合格」与「校验器坏了」。
  if (json || stdin) {
    console.log(JSON.stringify({ source, ...report }, null, 2))
  } else {
    printTable(source, report)
  }
  return report.ok ? 0 : 1
}

// ── --plan / --selftest 分支 ─────────────────────────────────────────────────

function argValue(argv, name) {
  const i = argv.indexOf(name)
  return i >= 0 ? argv[i + 1] : ''
}

function mainPlan(argv) {
  const planPath = argValue(argv, '--plan')
  const manifestPath =
    argValue(argv, '--unresolved') || 'docs/changes/20261229/2bff5a27/unresolved-items.json'
  if (!planPath) {
    console.log(
      JSON.stringify({ error: '用法：node web/scripts/ac-gate.mjs --plan <plan.json> [--unresolved <items.json>] [--json]' }),
    )
    return 2
  }
  let plan
  let manifest
  try {
    plan = JSON.parse(readFileSync(resolve(process.cwd(), planPath), 'utf8'))
  } catch (err) {
    console.log(JSON.stringify({ error: `读不到 plan payload：${err.message}` }))
    return 2
  }
  try {
    manifest = JSON.parse(readFileSync(resolve(process.cwd(), manifestPath), 'utf8'))
  } catch (err) {
    console.log(JSON.stringify({ error: `读不到未收敛清单：${err.message}` }))
    return 2
  }
  const report = checkUnresolvedItems(plan, manifest)
  if (argv.includes('--json')) {
    console.log(JSON.stringify({ source: planPath, manifest: manifestPath, ...report }, null, 2))
  } else {
    console.log(`未收敛项闸门：${report.total - report.missing.length}/${report.total} 已排票或已解决`)
    for (const r of report.rows) {
      console.log(`  ${r.ok ? 'PASS' : 'FAIL'} ${r.id} ${r.resolution || r.ticket || '（缺票号/resolved）'}`)
    }
    if (report.missing.length) {
      console.log('\n阻断发布计划：以下未收敛项缺票号且未标 resolved:<commit>：')
      for (const m of report.missing) console.log(`  - ${m.id}：${m.label}（${m.reason}）`)
    }
  }
  return report.ok ? 0 : 1
}

function selftestGeometry() {
  return [
    [
      'UI AC 无几何被拒',
      auditMarkdown(
        '### UC-1 列表\n\n- **AC-1.1** 列表页 h1 字号 16px。\n\n  - 验法：`a.spec.ts`\n  - reach：`/x`\n  - probe：`.h1`\n  - assert：`h1Visible`\n',
      ).ok === false,
    ],
    [
      'UI AC 带 px 几何放行',
      auditMarkdown(
        '### UC-1 列表\n\n- **AC-1.1** 列表页 h1 字号 16px。\n\n  - 验法：`a.spec.ts`\n  - reach：`/x`\n  - probe：`.h1`\n  - assert：`parseFloat(style.fontSize) === 16 && style.fontSize === "16px"`\n',
      ).ok === true,
    ],
    [
      'UI AC 带列数/width 几何放行',
      auditMarkdown(
        '### UC-1 列表\n\n- **AC-1.1** 列表 列数 4 布局。\n\n  - 验法：`a.spec.ts`\n  - reach：`/x`\n  - probe：`.row`\n  - assert：`cols.length === 4`\n',
      ).ok === true,
    ],
  ]
}

function selftestPlan() {
  const plan = {
    draft: {
      nodes: [{ node_id: 'N1', title: '列表页改造', tickets: [{ id: 'TK-01', title: '列表' }] }],
    },
  }
  const before = { items: [{ id: 'list-1366', label: '列表 @1366 未收敛', status: 'unresolved' }] }
  const after = { items: [{ id: 'list-1366', label: '列表 @1366 未收敛', resolution: 'resolved:aa1159e' }] }
  const withTicket = { items: [{ id: 'list-1366', label: '列表 @1366 未收敛', ticket: 'TK-01' }] }
  return [
    ['未收敛项缺票且无 resolved 时阻断', checkUnresolvedItems(plan, before).ok === false],
    ['未收敛项登记 resolved:aa1159e 后通过', checkUnresolvedItems(plan, after).ok === true],
    ['未收敛项能映射到 plan 票号时通过', checkUnresolvedItems(plan, withTicket).ok === true],
  ]
}

function runSelftest() {
  const cases = [...selftestGeometry(), ...selftestPlan()]
  let failed = 0
  for (const [name, ok] of cases) {
    console.log(`[ac-gate selftest] ${ok ? 'PASS' : 'FAIL'} ${name}`)
    if (!ok) failed++
  }
  console.log(`\n${failed ? '✗ ' + failed + ' 条 FAIL' : '✓ 全部 PASS'}（${cases.length} 条断言）`)
  return failed ? 1 : 0
}

// 被 import 时不跑 CLI（selftest 直接引用上面的函数）。
// --stdin / 文件模式的入口保持原样（process.exit(main(...))）；--doc 是新增分支，
// 用 exitCode 让 stdout 自然刷完再退出，不影响既有闸门。
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const argv = process.argv.slice(2)
  if (argv.includes('--selftest')) {
    process.exitCode = runSelftest()
  } else if (argv.includes('--plan')) {
    process.exitCode = mainPlan(argv)
  } else if (argv.includes('--doc')) {
    mainDoc(argv).then(
      (code) => { process.exitCode = code },
      (err) => {
        console.log(JSON.stringify({ error: `结构校验器故障：${err && err.message ? err.message : String(err)}` }))
        process.exitCode = 2
      },
    )
  } else {
    process.exit(main(argv))
  }
}
