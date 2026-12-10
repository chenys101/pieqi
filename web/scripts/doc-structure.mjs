#!/usr/bin/env node
// 结构校验器：判「四章文档写得对不对」，只输出结构 / 风格结论，不跑四键验法块判据。
//
// 为什么独立成模块：AC/UC 正则只在 ac-gate.mjs 一处；本文件只消费 parseAcBlocks
// 的解析结果（含 line / uc）与原始行，不定义 AC/UC 正则，也不 import 四键规则函数。
// 结构校验（--doc）与四键校验（--stdin）共用一个解析入口，但规则、输出、退出码、
// 故障策略各自独立——见 docs/changes/20261210/336a0df1/design.md §6。
//
// 五类硬规则（缺一即 ok=false）：
//   min_size        最小行数 / 字节（截断稿）
//   missing_section 章节齐全（按文档类型判）
//   table_unclosed  表格闭合（列数一致 / 行末闭合）
//   ac_without_uc   AC 是否挂 UC（含标记不合规）
//   blank_line      AC 与验法块之间空行
// 风格项只进 warnings，不改变 ok 与退出码：
//   style_extra_blank / style_heading_jump / style_line_width / style_table_align

import { parseAcBlocks } from './ac-gate.mjs'

const MIN_LINES = 20
const MIN_BYTES = 1000
const MAX_LINE_WIDTH = 120
const KEY_WORDS = ['验法', 'reach', 'probe', 'assert']
const BS = String.fromCharCode(92)

// intent.md 的 8 个语义节；标题含任意同义词即算存在（需求方确认的默认口径）。
const INTENT_SECTIONS = [
  { name: '背景', words: ['背景', '现状'] },
  { name: '诉求', words: ['诉求', '需求'] },
  { name: '业界', words: ['业界', '调研', '规范对照'] },
  { name: '适配性', words: ['适配', '可行'] },
  { name: '就绪', words: ['就绪', '仓库'] },
  { name: '术语', words: ['术语', '名词', '词汇'] },
  { name: '范围', words: ['范围', '边界'] },
  { name: '未定', words: ['未定', '未决', '开放问题'] },
]

function basenameOf(name) {
  return (name || '').replace(/\\/g, '/').split('/').pop() || ''
}

function docTypeOf(name) {
  const base = basenameOf(name).toLowerCase()
  if (base.startsWith('intent')) return 'intent'
  if (base.startsWith('requirement')) return 'requirement'
  if (base.startsWith('design')) return 'design'
  if (base.startsWith('tasks')) return 'tasks'
  return 'generic'
}

/** 按行切分；末尾换行产生的空元素去掉，让 lines 就是「文档行数」。 */
function splitLines(md) {
  const lines = md.split(/\r?\n/)
  if (lines.length && lines[lines.length - 1] === '') lines.pop()
  return lines
}

function headingsOf(lines) {
  const out = []
  for (let i = 0; i < lines.length; i++) {
    const t = lines[i].trim()
    if (!t.startsWith('#')) continue
    let level = 0
    while (level < t.length && t[level] === '#') level++
    out.push({ line: i + 1, level, text: t.slice(level).trim() })
  }
  return out
}

/** 表格行按「未被反斜杠转义的 |」拆列；首尾空列去掉。 */
function tableCells(t) {
  const cells = []
  let buf = ''
  for (let i = 0; i < t.length; i++) {
    if (t[i] === '|' && (i === 0 || t[i - 1] !== BS)) {
      cells.push(buf)
      buf = ''
    } else {
      buf += t[i]
    }
  }
  if (cells.length && cells[0].trim() === '') cells.shift()
  if (cells.length && cells[cells.length - 1].trim() === '') cells.pop()
  return cells
}

function tableBlocks(lines) {
  const blocks = []
  let cur = null
  for (let i = 0; i < lines.length; i++) {
    const t = lines[i].trim()
    const isRow = t.startsWith('|') && t.length > 1
    if (!isRow) {
      cur = null
      continue
    }
    if (!cur) {
      cur = { line: i + 1, rows: [] }
      blocks.push(cur)
    }
    cur.rows.push({ line: i + 1, text: t, cells: tableCells(t) })
  }
  return blocks
}

/** 验法块的起始行（允许无项目符号、允许缩进；两种仓库形态都认）。 */
function isKeyLine(t) {
  let s = t.trimStart()
  if (s.startsWith('- ') || s.startsWith('* ')) s = s.slice(2).trimStart()
  return KEY_WORDS.some((k) => s.startsWith(k) && (s[k.length] === '：' || s[k.length] === ':'))
}

/** 表格行里是否引用了 AC-n.m（用字符判断，不引入 AC 正则）。 */
function hasAcRef(text) {
  const i = text.indexOf('AC-')
  if (i < 0) return false
  const ch = text[i + 3]
  return ch !== undefined && ch >= '0' && ch <= '9'
}

function violation(rule, line, ac, message) {
  return { rule, line, ac, message }
}

function warning(rule, line, message) {
  return { rule, line, message }
}

function minSizeViolations(lines, bytes) {
  if (lines.length >= MIN_LINES && bytes >= MIN_BYTES) return []
  return [violation('min_size', 1, '',
    `文档过小：${lines.length} 行 / ${bytes} 字节（阈值 ${MIN_LINES} 行或 ${MIN_BYTES} 字节）`)]
}

function missingSectionViolations(type, lines, acs, headings) {
  const out = []
  const add = (message) => out.push(violation('missing_section', 1, '', message))
  const h2 = headings.filter((h) => h.level === 2)

  if (type === 'intent') {
    // 只认主节（##）；子标题（###）里出现关键词不算该节存在，避免漏判缺节。
    for (const g of INTENT_SECTIONS) {
      if (!h2.some((h) => g.words.some((w) => h.text.includes(w)))) {
        add(`缺少语义节「${g.name}」`)
      }
    }
    return out
  }
  if (type === 'requirement') {
    if (h2.length < 4) add(`## 章节不足：${h2.length} 个（期望 ≥4）`)
    if (!headings.some((h) => h.level === 3 && h.text.startsWith('UC-'))) {
      add('缺少 ### UC-n 用例标题')
    }
    if (acs.length === 0) add('缺少 AC 条目')
    return out
  }
  if (type === 'design') {
    if (h2.length < 4) add(`## 章节不足：${h2.length} 个（期望 ≥4）`)
    if (!lines.some((l) => l.trim().startsWith('|') && hasAcRef(l))) {
      add('缺少含 AC-n.m 的表格行')
    }
    return out
  }
  if (type === 'tasks') {
    if (h2.length < 4) add(`## 章节不足：${h2.length} 个（期望 ≥4）`)
    if (!lines.some((l) => l.includes('**TK-'))) add('缺少票标记（**TK-）')
    if (!lines.some((l) => l.includes('**N'))) add('缺少节点标记（**N）')
    return out
  }
  // generic：未知文档只受其它四类通用规则约束，不猜章节。
  return out
}

function tableViolations(lines, blocks) {
  const out = []
  for (let i = 0; i < lines.length; i++) {
    const t = lines[i].trim()
    if (t.startsWith('|') && !t.endsWith('|')) {
      out.push(violation('table_unclosed', i + 1, '', `表格行未以 | 闭合：${t.slice(0, 40)}`))
    }
  }
  for (const b of blocks) {
    if (b.rows.length < 2) continue
    const expected = b.rows[0].cells.length
    for (const row of b.rows) {
      if (row.cells.length !== expected) {
        out.push(violation('table_unclosed', row.line, '',
          `表格列数不一致：第 ${row.line} 行 ${row.cells.length} 列，表头 ${expected} 列`))
      }
    }
  }
  return out
}

function acWithoutUcViolations(lines, acs) {
  const out = []
  for (const ac of acs) {
    if (!ac.uc) {
      out.push(violation('ac_without_uc', ac.line, ac.id,
        `AC ${ac.id} 未归属 UserCase（须位于某个 ### UC-n 之下）`))
    }
  }
  // 标记不合规：像 AC 条目却没被解析入口认出来的行（如 AC-1 无 .m），单独点名。
  const parsedLines = new Set(acs.map((a) => a.line))
  for (let i = 0; i < lines.length; i++) {
    const t = lines[i].trim()
    if ((t.startsWith('- **AC-') || t.startsWith('* **AC-')) && !parsedLines.has(i + 1)) {
      out.push(violation('ac_without_uc', i + 1, '', `AC 标记不合规：${t.slice(0, 40)}`))
    }
  }
  return out
}

function blankLineViolations(lines, acs) {
  const out = []
  for (const ac of acs) {
    const next = lines[ac.line] // ac.line 是 1 基行号；下一行在 0 基数组里正好是 ac.line
    if (next === undefined || next.trim() === '') continue
    if (isKeyLine(next.trim())) {
      out.push(violation('blank_line', ac.line + 1, ac.id,
        `AC ${ac.id} 与验法块之间缺空行（第 ${ac.line + 1} 行紧邻 AC）`))
    }
  }
  return out
}

function styleWarnings(lines, blocks) {
  const out = []
  let blankRun = 0
  let prevLevel = 0
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i]
    const t = raw.trim()

    if (t === '') {
      blankRun++
      if (blankRun >= 2) out.push(warning('style_extra_blank', i + 1, `连续第 ${blankRun} 个空行`))
    } else {
      blankRun = 0
    }

    if (t.startsWith('#')) {
      let level = 0
      while (level < t.length && t[level] === '#') level++
      if (prevLevel > 0 && level > prevLevel + 1) {
        out.push(warning('style_heading_jump', i + 1, `标题层级从 ${prevLevel} 跳到 ${level}`))
      }
      prevLevel = level
    }

    const width = [...raw].length
    if (width > MAX_LINE_WIDTH) {
      out.push(warning('style_line_width', i + 1, `行宽 ${width} 超过 ${MAX_LINE_WIDTH}`))
    }
  }

  for (const b of blocks) {
    if (b.rows.length < 2) continue
    const sep = b.rows[1].cells.map((c) => c.trim())
    const isSep = sep.length > 0 && sep.every((c) => c.length > 0 && [...c].every((ch) => ch === '-' || ch === ':'))
    if (!isSep) continue
    const dashCounts = sep.map((c) => [...c].filter((ch) => ch === '-').length)
    if (new Set(dashCounts).size > 1) {
      out.push(warning('style_table_align', b.rows[1].line,
        `表格分隔线短横线数量不一致：${dashCounts.join(' / ')}`))
    }
  }
  return out
}

/**
 * 校验一份四章文档的结构。
 * @param {string} md 文档全文
 * @param {string} name 文件名（用来判文档类型，取 basename）
 * @returns {{doc: string, ok: boolean, stats: {lines:number,bytes:number,acs:number,ucs:number},
 *            violations: Array, warnings: Array}}
 */
export function validateStructure(md, name = '') {
  const lines = splitLines(md)
  const bytes = Buffer.byteLength(md, 'utf8')
  const acs = parseAcBlocks(md)
  const type = docTypeOf(name)
  const headings = headingsOf(lines)
  const blocks = tableBlocks(lines)

  const violations = [
    ...minSizeViolations(lines, bytes),
    ...missingSectionViolations(type, lines, acs, headings),
    ...tableViolations(lines, blocks),
    ...acWithoutUcViolations(lines, acs),
    ...blankLineViolations(lines, acs),
  ]
  const warnings = styleWarnings(lines, blocks)

  return {
    doc: basenameOf(name),
    ok: violations.length === 0,
    stats: {
      lines: lines.length,
      bytes,
      acs: acs.length,
      ucs: new Set(acs.map((a) => a.uc).filter(Boolean)).size,
    },
    violations,
    warnings,
  }
}
