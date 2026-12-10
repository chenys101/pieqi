// 结构校验器自测：合成输入覆盖五类规则 / 风格 warn / 三态退出码，
// 外加「正则单源」「不 import 四键规则」「--stdin 回归」三道源码级断言。
//
// 运行：npm run audit:doc:test  （= node --test scripts/doc-validate.selftest.mjs）
//
// 本文件刻意不写 AC/UC 正则字面量：自检要证明「只有 ac-gate.mjs 定义正则」，
// 若自测自己写了同样的字面量，外部 grep 就会命中它，AC-1.4 反而失败。
// 因此下面的扫描针用字符拼接构造。

import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { tmpdir } from 'node:os'
import { join, basename, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { validateStructure } from './doc-structure.mjs'
import { auditMarkdown, parseAcBlocks, MISSING_BLOCK } from './ac-gate.mjs'

const SCRIPTS_DIR = fileURLToPath(new URL('./', import.meta.url))
const GATE = join(SCRIPTS_DIR, 'ac-gate.mjs')
const DS = join(SCRIPTS_DIR, 'doc-structure.mjs')
const FILLER = '本章说明文字用于凑足最小行数与字节数，避免结构校验因体积误判，同时保持每节内容简短。'

function baseDoc(n = 22) {
  const out = ['# 合成文档', '']
  while (out.length < n) out.push(FILLER)
  return out.join('\n')
}

function withPadding(lines, minLines = 22) {
  const out = [...lines]
  // 行数与字节数都过阈值，避免 min_size 混进其它规则的断言里。
  while (out.length < minLines || Buffer.byteLength(out.join('\n'), 'utf8') < 1100) {
    out.push(FILLER)
  }
  return out.join('\n')
}

const ALL_SECTIONS = [
  '## 1 背景与现状', '## 2 诉求对照表', '## 3 业界对照',
  '## 4 适配性结论', '## 5 仓库就绪度', '## 6 术语表',
  '## 7 范围', '## 8 未定问题',
]

function intentDoc(headings) {
  const parts = ['# Intent 合成稿', '']
  for (const h of headings) parts.push(h, '', FILLER, FILLER, '')
  return parts.join('\n')
}

const UC_AND_AC = [
  '## 1 目标', '', FILLER, '',
  '## 2 角色', '', FILLER, '',
  '## 3 用例', '', '### UC-1 导出', '',
]
const BLOCK_WITH_BLANK = [
  '- **AC-1.1** 导出按钮可点。', '',
  '  - 验法：`a.spec.ts`',
  '  - reach：`/x`',
  '  - probe：`.btn`',
  '  - assert：`x.disabled === false`', '',
]
const BLOCK_WITHOUT_BLANK = [
  '- **AC-1.1** 导出按钮可点。',
  '  - 验法：`a.spec.ts`',
  '  - reach：`/x`',
  '  - probe：`.btn`',
  '  - assert：`x.disabled === false`', '',
]

// ── 解析入口的加法字段 ───────────────────────────────────────────────────────

test('parseAcBlocks 返回 1 基 line 与所属 uc', () => {
  const acs = parseAcBlocks('### UC-1 导出\n\n- **AC-1.1** a。\n\n### UC-2 导入\n\n- **AC-2.1** b。\n')
  assert.equal(acs.length, 2)
  assert.deepEqual(acs.map((a) => a.line), [3, 7])
  assert.deepEqual(acs.map((a) => a.uc), ['UC-1', 'UC-2'])
})

test('parseAcBlocks 的 line/uc 不影响四键链路', () => {
  const md = '- **AC-1.1** a。\n\n  - 验法：`a.spec.ts`\n  - reach：`/x`\n  - probe：`.btn`\n  - assert：`x === 1`\n'
  const [ac] = parseAcBlocks(md)
  assert.equal(ac.id, 'AC-1.1')
  assert.equal(ac.uc, '')
  assert.ok(ac.block)
  assert.equal(auditMarkdown(md).ok, true)
})

// ── 五类硬规则：每个都要能被拦一次（防止写出永远通过的校验器） ────────────

test('min_size：5 行截断稿硬拦，且报告点名最小行数规则', () => {
  const tiny = '# Intent\n\n## 1 背景\n\n太短。\n'
  const r = validateStructure(tiny, 'intent.md')
  assert.equal(r.ok, false)
  assert.equal(r.stats.lines, 5)
  assert.ok(r.violations.some((v) => v.rule === 'min_size'))
  assert.ok(r.violations.some((v) => v.ac === '' || v.line > 0))
})

test('min_size：正常体量不误伤（负向）', () => {
  const r = validateStructure(baseDoc(22), 'sample.md')
  assert.equal(r.violations.filter((v) => v.rule === 'min_size').length, 0)
})

test('missing_section：intent 缺一个语义节硬拦，合格稿零命中', () => {
  const missing = validateStructure(intentDoc(ALL_SECTIONS.slice(0, 7)), 'intent.md')
  assert.equal(missing.ok, false)
  assert.ok(missing.violations.some((v) => v.rule === 'missing_section'))
  const ok = validateStructure(intentDoc(ALL_SECTIONS), 'intent.md')
  assert.equal(ok.violations.filter((v) => v.rule === 'missing_section').length, 0)
  assert.equal(ok.ok, true)
})

test('table_unclosed：行末未闭合 / 列数不一致都硬拦', () => {
  const md = withPadding([
    '## 1 表', '',
    '| 列A | 列B |',
    '|----|----|',
    '| a | b', '',
    '| 列A | 列B | 列C |',
    '|----|----|----|',
    '| a | b |', '',
  ])
  const r = validateStructure(md, 'sample.md')
  assert.ok(r.violations.some((v) => v.rule === 'table_unclosed'))
})

test('ac_without_uc：UC 之前的游离 AC 被点名，空 UC 不反向报错', () => {
  const free = withPadding([
    '## 1 目标', '', FILLER, '',
    '- **AC-9.9** 游离的验收标准。', '',
    '  - 验法：`a.spec.ts`',
    '  - reach：`/x`',
    '  - probe：`.btn`',
    '  - assert：`x.disabled === false`', '',
    '### UC-1 导出', '',
    '- **AC-2.1** 正常。', '',
    '  - 验法：`a.spec.ts`',
    '  - reach：`/x`',
    '  - probe：`.btn`',
    '  - assert：`x.disabled === false`', '',
    '### UC-2 空用例（其下没有任何 AC）', '',
  ])
  const r = validateStructure(free, 'sample.md')
  const bad = r.violations.filter((v) => v.rule === 'ac_without_uc')
  // 只有游离的 AC-9.9 被点名；UC-2 无 AC 不产生反向违规（不写反向检查）。
  assert.equal(bad.length, 1)
  assert.equal(bad[0].ac, 'AC-9.9')
  assert.equal(r.stats.ucs, 1)
})

test('blank_line：AC 紧邻验法块硬拦，补空行后零命中', () => {
  const broken = validateStructure(withPadding([...UC_AND_AC, ...BLOCK_WITHOUT_BLANK]), 'sample.md')
  const fixed = validateStructure(withPadding([...UC_AND_AC, ...BLOCK_WITH_BLANK]), 'sample.md')
  assert.equal(broken.violations.filter((v) => v.rule === 'blank_line').length, 1)
  assert.equal(fixed.violations.filter((v) => v.rule === 'blank_line').length, 0)
  assert.equal(fixed.ok, true)
})

test('结构校验不重跑四键：缺 assert 的 AC 在 --doc 下不产生四键违规', () => {
  const md = withPadding([...UC_AND_AC, '- **AC-1.1** 没有验法块。', ''])
  const r = validateStructure(md, 'sample.md')
  assert.equal(r.violations.some((v) => v.message.includes(MISSING_BLOCK)), false)
  assert.equal(r.static, undefined)
})

// ── 风格只 warn，不改 ok / 退出码 ───────────────────────────────────────────

test('style warn：多余空行 / 标题跳级 / 行宽只进 warnings', () => {
  const md = baseDoc(24).replace('# 合成文档',
    '# 合成文档\n\n\n#### 跳级标题\n\n' + '长'.repeat(150))
  const r = validateStructure(md, 'sample.md')
  assert.equal(r.ok, true)
  assert.ok(r.warnings.length > 0)
  const rules = new Set(r.warnings.map((w) => w.rule))
  assert.ok(rules.has('style_extra_blank'))
  assert.ok(rules.has('style_heading_jump'))
  assert.ok(rules.has('style_line_width'))
  assert.equal(r.violations.length, 0)
})

test('每条违规都可定位：rule 为字符串且 line>0 或 ac 非空', () => {
  const md = withPadding([...UC_AND_AC, ...BLOCK_WITHOUT_BLANK])
  const r = validateStructure(md, 'sample.md')
  assert.ok(r.violations.length > 0)
  for (const v of r.violations) {
    assert.equal(typeof v.rule, 'string')
    assert.ok(v.line > 0 || v.ac.length > 0)
  }
})

test('stats.lines / stats.bytes 与整份文档精确对应', () => {
  const exact = 'line1\nline2\nline3\n'
  const r = validateStructure(exact, 'sample.md')
  assert.equal(r.stats.lines, 3)
  assert.equal(r.stats.bytes, 18)
})

// ── CLI 三态（0 / 1 / 2）与输出形态 ────────────────────────────────────────

function runDoc(file) {
  return spawnSync(process.execPath, [GATE, '--doc', file, '--json'], { encoding: 'utf8' })
}

test('--doc 三态：通过 0 / 不合格 1 / 读不到输入 2', () => {
  const dir = mkdtempSync(join(tmpdir(), 'doc-validate-'))
  const okPath = join(dir, 'sample-ok.md')
  const badPath = join(dir, 'sample-bad.md')
  writeFileSync(okPath, baseDoc(22))
  writeFileSync(badPath, '# Intent\n\n## 1 背景\n\n太短。\n')

  const pass = runDoc(okPath)
  const fail = runDoc(badPath)
  const broken = runDoc(join(dir, 'no-such-file.md'))

  assert.equal(pass.status, 0)
  assert.equal(fail.status, 1)
  assert.equal(broken.status, 2)

  const passRep = JSON.parse(pass.stdout)
  const failRep = JSON.parse(fail.stdout)
  const brokenRep = JSON.parse(broken.stdout)

  assert.equal(passRep.mode, 'structure')
  assert.equal(passRep.ok, true)
  assert.equal(passRep.static, undefined) // 没有四键条目
  assert.equal(failRep.ok, false)
  assert.ok(failRep.violations.every((v) => typeof v.rule === 'string' && (v.line > 0 || v.ac.length > 0)))
  assert.equal(typeof brokenRep.error, 'string')
})

test('--doc 用法错（缺文件 / 与 --stdin 混用）也是 2', () => {
  const a = spawnSync(process.execPath, [GATE, '--doc', '--json'], { encoding: 'utf8' })
  const b = spawnSync(process.execPath, [GATE, '--doc', '--stdin'], { encoding: 'utf8', input: 'x' })
  assert.equal(a.status, 2)
  assert.equal(b.status, 2)
})

// ── 正则单源 / 四键隔离 / --stdin 回归 ─────────────────────────────────────

function listMjs(dir) {
  const out = []
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name)
    if (e.isDirectory()) out.push(...listMjs(p))
    else if (e.name.endsWith('.mjs')) out.push(p)
  }
  return out
}

test('AC/UC 正则字面量单源：只有 ac-gate.mjs 定义', () => {
  const BS = String.fromCharCode(92)
  const needles = ['AC-' + BS + 'd', 'UC-' + BS + 'd', '###' + BS + 's+']
  const files = listMjs(SCRIPTS_DIR).filter((f) => !basename(f).endsWith('.selftest.mjs'))
  const gate = files.find((f) => basename(f) === 'ac-gate.mjs')
  assert.ok(gate)
  const gateText = readFileSync(gate, 'utf8')
  for (const n of needles) assert.ok(gateText.includes(n), `ac-gate.mjs 应含 ${n}`)

  const offenders = files
    .filter((f) => basename(f) !== 'ac-gate.mjs')
    .filter((f) => needles.some((n) => readFileSync(f, 'utf8').includes(n)))
    .map((f) => relative(SCRIPTS_DIR, f).split(sep).join('/'))
  assert.deepEqual(offenders, [])
})

test('doc-structure.mjs 只 import parseAcBlocks，不 import 四键规则', () => {
  const text = readFileSync(DS, 'utf8')
  assert.match(text, /import\s*\{\s*parseAcBlocks\s*\}\s*from\s*['"]\.\/ac-gate\.mjs['"]/)
  assert.equal(/auditStaticEntry|auditMarkdown/.test(text), false)
})

test('--stdin 输出不变：仍是 {source, acs, static, ok}', () => {
  const md = '### UC-1 导出\n\n- **AC-1.1** 导出按钮可点。\n\n' +
    '  - 验法：`src/export.spec.ts`\n' +
    '  - reach：`/x`\n' +
    '  - probe：`.btn`\n' +
    '  - assert：`btn.disabled === false`\n'
  const r = spawnSync(process.execPath, [GATE, '--stdin'], { input: md, encoding: 'utf8' })
  assert.equal(r.status, 0)
  const out = JSON.parse(r.stdout)
  assert.deepEqual(out, { source: 'stdin', ...auditMarkdown(md) })
  assert.equal(out.mode, undefined)
  assert.equal(out.violations, undefined)
  assert.equal(out.warnings, undefined)
})

test('--stdin 四键判据未被 --doc 改动（缺验法块仍拦）', () => {
  const md = '### UC-1 导出\n\n- **AC-1.1** 没有验法块。\n'
  const r = spawnSync(process.execPath, [GATE, '--stdin'], { input: md, encoding: 'utf8' })
  assert.equal(r.status, 1)
  const out = JSON.parse(r.stdout)
  assert.equal(out.ok, false)
  assert.ok(out.static[0].violations.some((v) => v.includes('规则1 缺 assert')))
})
