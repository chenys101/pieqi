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

/**
 * 验证状态（主指标）—— 回答「验到什么程度」，不是「用什么验」。
 *
 *   已验证   有可执行断言且有改前失败原始输出（preRed=proved）
 *   未证     有可执行断言，但无法证明改前红（代码已改完、只有结论词）
 *   豁免通过 规则 7 不适用（preRed=na，如不回退守门）
 *   拦截     缺验法 / 几何 / 恒真等硬规则不成立
 *
 * 证据类型（command / human / none）只作为次要列，绝不能拿来当状态：
 * 「有命令」≠「验过了」。
 */
export function statusOf({ staticResult, dynamicResult, preRed }) {
  const blocking = [
    ...staticResult.violations,
    ...dynamicResult.violations.filter((v) => !v.startsWith('规则7')),
    ...(preRed === 'green' ? [preRedViolation(preRed)] : []),
  ]
  if (blocking.length) return '拦截'
  if (preRed === 'na') return '豁免通过'
  if (preRed === 'proved') return '已验证'
  return '未证'
}

/** 兼容旧调用名：四态取代原来的「通过 / 拦截 / 未证」。 */
export const verdictOf = statusOf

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

const EVIDENCE_LABEL = { command: '命令', human: '人验', none: '无' }

function evidenceCell(row) {
  return EVIDENCE_LABEL[row.evidence] ?? '无'
}

export function formatTable(rows) {
  const lines = [
    '| AC 编号 | 静态 | 动态 | 状态 | 证据类型 | 违反规则 |',
    '|---|---|---|---|---|---|',
  ]
  for (const row of rows) {
    const s = row.staticResult.pass ? 'pass' : 'fail'
    const d = dynCell(row)
    const why = row.violations.length ? row.violations.join('；') : '—'
    lines.push(`| ${row.id} | ${s} | ${d} | ${row.verdict} | ${evidenceCell(row)} | ${why} |`)
  }
  return lines.join('\n')
}

/**
 * 汇总：主指标是四态，证据类型只作次要分布。
 *
 * 为什么不把「可执行」算进状态：27 条「有命令」和 27 条「未证」是同一批，
 * 混在一起会让人把「有验法」读成「验过了」。类型分布只回答「用什么验」，
 * 不回答「验到什么程度」。
 */
export function summarize(rows) {
  const counts = { 已验证: 0, 未证: 0, 豁免通过: 0, 拦截: 0 }
  for (const row of rows) counts[row.verdict]++
  const blocked = rows.filter((r) => r.verdict === '拦截').map((r) => r.id)
  const evidence = { command: 0, human: 0, none: 0 }
  for (const row of rows) {
    const t = row.evidence === 'command' || row.evidence === 'human' ? row.evidence : 'none'
    evidence[t]++
  }
  return { ...counts, blocked, total: rows.length, evidence }
}
