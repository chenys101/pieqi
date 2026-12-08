// AC 审计器 · 静态档（不启动浏览器，毫秒级，可接拆票闸门）。
//
// 四条规则只看声明表本身：
//   1. 结构完整：kind + reach + probe + assert 齐全
//   2. probe 声明存在：选择器 / 源码路径能被解析，不是自然语言
//   3. 伪元素配几何：probe 含 ::before/::after 时，assert 必须有 scrollWidth 或 getBoundingClientRect
//   4. assert 可求值：能被解析成 JS 表达式（只解析，不执行）
//
// 动态档（probe 真命中 / 多观测点同帧 / 改前必须红）见 audit.spec.ts；
// 静态档不依赖 Playwright，因此可以放在 POST /split 前的同步路径里。

import { stepsOf } from './manifest.mjs'

const KINDS = new Set(['e2e', 'static', 'human'])
const NATURAL = /[\u4e00-\u9fff，。；：！？、]/
const SELECTOR_OK = /^[.#\[\]="'>+~*:a-zA-Z0-9_\-\\\s(),^$|]+$/
const PATH_OK = /^[\w./\\-]+$/
const PSEUDO = /::(before|after)\b/
const GEOMETRY = /scrollWidth|getBoundingClientRect/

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
  }

  return { pass: violations.length === 0, violations }
}

/** 规则 7 的展示文案（改前红不可回溯时只记未证，不算通过）。 */
export function preRedViolation(preRed) {
  if (preRed === 'green') return '规则7 断言在改前即绿（恒真）'
  if (preRed === 'unproven') return '规则7 改前红未证（无原始输出）'
  return ''
}

export function verdictOf({ staticResult, dynamicResult, preRed }) {
  const blocking = [
    ...staticResult.violations,
    ...dynamicResult.violations.filter((v) => !v.startsWith('规则7')),
    ...(preRed === 'green' ? [preRedViolation(preRed)] : []),
  ]
  if (blocking.length) return '拦截'
  if (preRed === 'unproven') return '未证'
  return '通过'
}

export function mergeRows(manifest, staticRows, dynamicById) {
  return manifest.map((entry) => {
    const staticResult = staticRows.find((r) => r.id === entry.id) ?? { pass: true, violations: [] }
    const dynamicResult = dynamicById.get(entry.id) ?? {
      checked: entry.kind !== 'static',
      pass: true,
      violations: [],
      details: [],
    }
    const pre = preRedViolation(entry.preRed)
    const violations = [
      ...staticResult.violations,
      ...dynamicResult.violations,
      ...(pre ? [pre] : []),
    ]
    return {
      id: entry.id,
      text: entry.text,
      kind: entry.kind,
      evidence: entry.evidence,
      preRed: entry.preRed,
      staticResult,
      dynamicResult,
      violations,
      verdict: verdictOf({ staticResult, dynamicResult, preRed: entry.preRed }),
    }
  })
}

function dynCell(row) {
  if (row.kind === 'static') return '—'
  const hard = row.dynamicResult.violations.filter((v) => !v.startsWith('规则7'))
  if (hard.length) return 'fail'
  if (row.preRed === 'green') return 'fail'
  if (row.preRed === 'unproven') return '未证'
  return 'pass'
}

export function formatTable(rows) {
  const lines = [
    '| AC 编号 | 静态 | 动态 | 结论 | 违反规则 |',
    '|---|---|---|---|---|',
  ]
  for (const row of rows) {
    const s = row.staticResult.pass ? 'pass' : 'fail'
    const d = dynCell(row)
    const why = row.violations.length ? row.violations.join('；') : '—'
    lines.push(`| ${row.id} | ${s} | ${d} | ${row.verdict} | ${why} |`)
  }
  return lines.join('\n')
}

export function summarize(rows) {
  const counts = { 通过: 0, 拦截: 0, 未证: 0 }
  for (const row of rows) counts[row.verdict]++
  const blocked = rows.filter((r) => r.verdict === '拦截').map((r) => r.id)
  // 证据分级（只用于报告展示，不参与放行）：
  //   可执行 = 未被拦截且 evidence=command
  //   人验   = 未被拦截且 evidence=human
  //   无证据 = 被拦截（声明/证据不成立）
  // 三类相加 = 总数，避免“29 条只报了 2 条”的漏账。
  const notBlocked = rows.filter((r) => r.verdict !== '拦截')
  const exec = notBlocked.filter((r) => r.evidence === 'command').length
  const human = notBlocked.filter((r) => r.evidence === 'human').length
  const none = blocked.length
  return { ...counts, blocked, total: rows.length, evidence: { exec, human, none } }
}
