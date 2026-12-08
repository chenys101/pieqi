// AC 审计器 · 静态档（不启动浏览器，毫秒级，可接拆票闸门）。
//
// 规则 1~4 的唯一实现在 web/scripts/ac-gate.mjs —— 运行时闸门也用它，
// 若在这里再写一份，两边判据迟早分叉。这里只留审计器自己的部分：
// 结论合成（verdictOf / mergeRows）、表格与汇总、改前红的展示口径。
//
// 动态档（probe 真命中 / 多观测点同帧 / 改前必须红）见 audit.spec.mjs。

export { auditStaticEntry } from '../../scripts/ac-gate.mjs'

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
