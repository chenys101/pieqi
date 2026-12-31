// AC 审计器 · 静态档（不启动浏览器，毫秒级，可接拆票闸门）。
//
// 规则 1~4 的唯一实现在 web/scripts/ac-gate.mjs —— 运行时闸门也用它，
// 若在这里再写一份，两边判据迟早分叉。这里只留审计器自己的部分：
// 结论合成（verdictOf / mergeRows）、表格与汇总、改前红的展示口径。
//
// 动态档（probe 真命中 / 多观测点同帧 / 改前必须红）见 audit.spec.mjs。

export { auditStaticEntry } from '../../scripts/ac-gate.mjs'

/** 规则 7 的拦截文案（恒真是唯一会拦截的 preRed 取值）。 */
export function preRedViolation(preRed) {
  if (preRed === 'green') return '规则7 断言在改前即绿（恒真）'
  return ''
}

/** 运行期已验：需求侧证据为 real / human，但审计侧改前红不可回溯。 */
export const RUNTIME_STATE = '运行期已验'

/**
 * 运行期证据是否足以支撑「需求侧已验」。
 *
 * 三个条件同时成立：
 *   · 需求已关单（is_done）：active 需求的新 AC 仍必须当场红，不能被存量放行；
 *   · 运行期状态 green：red（开放 Issue / 人验 fail）即使带着 evidence_ref 也不算验过；
 *   · evidence_kind=real/human：none（未证）与 adapted（环境适配）不算。
 */
export function runtimeEvidence(runtime) {
  if (!runtime || runtime.is_done !== true) return null
  if (runtime.state !== 'green') return null
  return runtime.evidence_kind === 'real' || runtime.evidence_kind === 'human'
    ? runtime.evidence_kind
    : null
}

/**
 * 验证状态（主指标）—— 回答「验到什么程度」，不是「用什么验」。
 *
 *   已验证     有可执行断言且有改前失败原始输出（preRed=proved）
 *   运行期已验 需求侧 evidence_kind=real/human 且已关单，但改前红不可回溯
 *   未证       有可执行断言，但既无改前红、也无运行期真实证据
 *   豁免通过   规则 7 不适用（preRed=na，如不回退守门）
 *   拦截       缺验法 / 几何 / 恒真等硬规则不成立
 *
 * 「运行期已验」不是「已验证」：前者证明需求侧有真实证据，后者还要求审计器
 * 亲眼见过改前失败输出。两个轴分开显示，才不会再出现「27 条未证」被读成
 * 「欠了 27 条证据」的口径差。
 *
 * 证据类型（command / human / none）只作为次要列，绝不能拿来当状态：
 * 「有命令」≠「验过了」。
 */
export function statusOf({ staticResult, dynamicResult, preRed, runtime }) {
  const blocking = [
    ...staticResult.violations,
    ...dynamicResult.violations.filter((v) => !v.startsWith('规则7')),
    ...(preRed === 'green' ? [preRedViolation(preRed)] : []),
  ]
  if (blocking.length) return '拦截'
  if (preRed === 'na') return '豁免通过'
  if (preRed === 'proved') return '已验证'
  if (runtimeEvidence(runtime)) return RUNTIME_STATE
  return '未证'
}

/** 兼容旧调用名：五态取代原来的「通过 / 拦截 / 未证」。 */
export const verdictOf = statusOf

/**
 * 合并声明表、静态结果、动态结果与运行期快照。
 *
 * runtimeById 是 outcome.mjs 建的 AC id → { is_done, evidence_kind } 索引；
 * 缺省为空 Map（离线 / 无快照时审计仍可跑，只是不产出「运行期已验」）。
 */
export function mergeRows(manifest, staticRows, dynamicById, runtimeById = new Map()) {
  return manifest.map((entry) => {
    const staticResult = staticRows.find((r) => r.id === entry.id) ?? { pass: true, violations: [] }
    const dynamicResult = dynamicById.get(entry.id) ?? {
      checked: entry.kind !== 'static',
      pass: true,
      violations: [],
      details: [],
    }
    const runtime = runtimeById.get(entry.id)
    const pre = entry.preRed === 'green' ? preRedViolation(entry.preRed) : ''
    // 规则7 的 unproven 不再是「违反」，而是「审计侧这一轴证不了」的备注；
    // 它由状态列（未证 / 运行期已验）表达，避免把「改前红不可回溯」读成拦截。
    const notes = []
    if (entry.preRed === 'unproven') notes.push('改前红不可回溯')
    if (runtimeEvidence(runtime)) notes.push(`需求侧 evidence_kind=${runtime.evidence_kind}`)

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
      runtime,
      staticResult,
      dynamicResult,
      violations,
      notes,
      verdict: verdictOf({ staticResult, dynamicResult, preRed: entry.preRed, runtime }),
    }
  })
}

function dynCell(row) {
  if (row.kind === 'static') return '—'
  const hard = row.dynamicResult.violations.filter((v) => !v.startsWith('规则7'))
  return hard.length ? 'fail' : 'pass'
}

const EVIDENCE_LABEL = { command: '命令', human: '人验', none: '无' }

function evidenceCell(row) {
  return EVIDENCE_LABEL[row.evidence] ?? '无'
}

/** 运行期证据列：这一列才是「需求侧怎么说」，与审计侧状态分列。 */
function runtimeCell(row) {
  if (!row.runtime) return '—'
  const kind = row.runtime.evidence_kind || 'none'
  return row.runtime.is_done ? kind : `${kind}（未关单）`
}

export function formatTable(rows) {
  const lines = [
    '| AC 编号 | 静态 | 动态 | 状态 | 运行期 | 证据类型 | 说明 |',
    '|---|---|---|---|---|---|---|',
  ]
  for (const row of rows) {
    const s = row.staticResult.pass ? 'pass' : 'fail'
    const d = dynCell(row)
    const why = [...row.violations, ...row.notes].join('；') || '—'
    lines.push(
      `| ${row.id} | ${s} | ${d} | ${row.verdict} | ${runtimeCell(row)} | ${evidenceCell(row)} | ${why} |`,
    )
  }
  return lines.join('\n')
}

/**
 * 汇总：主指标是五态，证据类型只作次要分布。
 *
 * 为什么不把「可执行」算进状态：27 条「有命令」和 27 条「未证」是同一批，
 * 混在一起会让人把「有验法」读成「验过了」。类型分布只回答「用什么验」，
 * 不回答「验到什么程度」。
 */
export function summarize(rows) {
  const counts = { 已验证: 0, 运行期已验: 0, 未证: 0, 豁免通过: 0, 拦截: 0 }
  for (const row of rows) counts[row.verdict]++
  const blocked = rows.filter((r) => r.verdict === '拦截').map((r) => r.id)
  const evidence = { command: 0, human: 0, none: 0 }
  for (const row of rows) {
    const t = row.evidence === 'command' || row.evidence === 'human' ? row.evidence : 'none'
    evidence[t]++
  }
  const runtime = { real: 0, human: 0, adapted: 0, none: 0, missing: 0 }
  for (const row of rows) {
    const k = row.runtime?.evidence_kind
    if (!k || !(k in runtime)) runtime.missing++
    else runtime[k]++
  }
  return { ...counts, blocked, total: rows.length, evidence, runtime }
}

/**
 * 验收报告结构检查（规则 7 的延伸，不另造体系）：
 * 任何验收报告必须同时具备「真实页 vs 原型指标表 + 改前红 + 原始输出」。
 * 缺任一必填结构即拦截；只做结构/可识别证据检查，不评价内容真伪。
 */
export function auditAcceptanceReport(md) {
  const text = String(md ?? '')
  const violations = []
  const lines = text.split(/\r?\n/)
  const hasMetricTable = lines.some(
    (l) => /^\s*\|/.test(l) && l.includes('原型') && /真实页|真实/.test(l),
  )
  if (!hasMetricTable) {
    violations.push('缺「真实页 vs 原型」指标表：表头行需同时含「原型」与「真实页」')
  }
  if (!/改前红/.test(text)) {
    violations.push('缺「改前红」必填章节')
  }
  if (!/原始输出/.test(text)) {
    violations.push('缺「原始输出」标注')
  }
  const blocks = [...text.matchAll(/```[^\n]*\n([\s\S]*?)```/g)]
    .map((m) => m[1].trim())
    .filter(Boolean)
  if (!blocks.length) {
    violations.push('缺原始输出代码块（改前红必须贴原始输出）')
  } else if (!/(FAIL|PASS|exit=|条断言|h1|列数|字号|reach=)/.test(blocks.join('\n'))) {
    violations.push('原始输出代码块缺少可识别证据（FAIL/PASS/exit=/量测值）')
  }
  return { pass: violations.length === 0, violations, codeBlocks: blocks.length }
}
