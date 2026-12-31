// 静态档自测：四条规则各拦一次，防止写出“永远通过”的校验器。
//
// 运行：npm run audit:ac:test

import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { auditStaticEntry, verdictOf, mergeRows, summarize, auditAcceptanceReport } from './static.mjs'
import { loadOutcomeSnapshot } from './outcome.mjs'
import { entryFromAc, parseAcBlocks, stepsFromBlock, MISSING_BLOCK } from '../../scripts/ac-gate.mjs'

const base = {
  id: 'T-1',
  kind: 'e2e',
  reach: '/__e2e/requirement/x?v=tickets',
  probe: ['.sumbar b'],
  assert: "sumbar.includes('未完成')",
}

test('规则1：缺 assert 时拦截', () => {
  const r = auditStaticEntry({ ...base, assert: '' })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('规则1')))
})

test('规则1：kind 非法时拦截', () => {
  const r = auditStaticEntry({ ...base, kind: 'observation' })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('规则1')))
})

test('规则2：自然语言 probe 时拦截', () => {
  const r = auditStaticEntry({ ...base, probe: ['the summary text'] })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('规则2')))
})

test('规则2：合法选择器放行', () => {
  const r = auditStaticEntry({ ...base, probe: ['.cvtabs .stages', 'document.documentElement'] })
  assert.equal(r.pass, true)
})

test('规则2：static 条目用源码路径，不用选择器', () => {
  const ok = auditStaticEntry({
    ...base,
    kind: 'static',
    reach: 'repo',
    probe: ['web/src/features/autopilot/vm.ts'],
    assert: 'source.length > 0',
  })
  assert.equal(ok.pass, true)
  const bad = auditStaticEntry({
    ...base,
    kind: 'static',
    reach: 'repo',
    probe: ['.sumbar b'],
    assert: 'source.length > 0',
  })
  assert.equal(bad.pass, false)
  assert.ok(bad.violations.some((v) => v.includes('规则2')))
})

test('规则3：伪元素未配几何时拦截', () => {
  const r = auditStaticEntry({
    ...base,
    probe: ['.cvtabs .stages::before'],
    assert: "brief.includes('第')",
  })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('规则3')))
})

test('规则3：伪元素配 scrollWidth 放行', () => {
  const r = auditStaticEntry({
    ...base,
    probe: ['.cvtabs .stages::before'],
    assert: "brief.includes('第') && stages.scrollWidth <= stages.clientWidth",
  })
  assert.equal(r.pass, true)
})

test('规则4：assert 不是可求值表达式时拦截', () => {
  const r = auditStaticEntry({ ...base, assert: 'sumbar.includes(' })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('规则4')))
})

test('多 step 逐条检查', () => {
  const r = auditStaticEntry({
    ...base,
    steps: [
      { reach: '/a?v=tickets', probe: ['.deliv .dv b'], assert: 'deliv.length === 4' },
      { reach: '/a?v=delivery', probe: ['.sum .si'], assert: '' },
    ],
  })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('step[1]')))
})

test('规则7：四态 —— 未证不算通过；恒真算拦截；守门算豁免；有改前红才算已验证', () => {
  const passStatic = { pass: true, violations: [] }
  const passDynamic = { pass: true, violations: [] }
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'unproven' }), '未证')
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'green' }), '拦截')
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'na' }), '豁免通过')
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'proved' }), '已验证')
})

// ── 运行期对齐（outcome.evidence_kind → 审计态） ─────────────────────

const passStatic = { pass: true, violations: [] }
const passDynamic = { pass: true, violations: [] }
const verdict = (runtime, preRed = 'unproven') =>
  verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed, runtime })

test('运行期对齐：green + real/human + 已关单 → 运行期已验；其余仍未证（fail-closed）', () => {
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'real' }), '运行期已验')
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'human' }), '运行期已验')
  // 未关单：active 需求的新 AC 必须当场红，不能被存量证据放行
  assert.equal(verdict({ is_done: false, state: 'green', evidence_kind: 'real' }), '未证')
  // red（开放 Issue / 人验 fail）带证据也不算验过
  assert.equal(verdict({ is_done: true, state: 'red', evidence_kind: 'real' }), '未证')
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'none' }), '未证')
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'adapted' }), '未证')
  assert.equal(verdict(undefined), '未证')
})

test('运行期对齐：不推翻审计侧自己的判据', () => {
  // 有改前红 → 已验证，不因运行期没有证据而降级
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'none' }, 'proved'), '已验证')
  // 不回退守门仍豁免
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'real' }, 'na'), '豁免通过')
  // 恒真仍拦截，运行期 real 不能救
  assert.equal(verdict({ is_done: true, state: 'green', evidence_kind: 'real' }, 'green'), '拦截')
})

test('运行期对齐：运行期已验不计入已验证，快照行带 runtime 与说明', () => {
  const entries = [
    { ...base, id: 'T-aud', preRed: 'unproven', evidence: 'command' },
    { ...base, id: 'T-rt', preRed: 'unproven', evidence: 'command' },
    { ...base, id: 'T-old', preRed: 'proved', evidence: 'command' },
  ]
  const runtimeById = new Map([
    ['T-aud', { is_done: true, state: 'green', evidence_kind: 'none' }],
    ['T-rt', { is_done: true, state: 'green', evidence_kind: 'real' }],
    ['T-old', { is_done: true, state: 'green', evidence_kind: 'real' }],
  ])
  const staticRows = entries.map((e) => ({ id: e.id, ...auditStaticEntry(e) }))
  const rows = mergeRows(entries, staticRows, new Map(), runtimeById)
  const s = summarize(rows)
  assert.equal(s.已验证, 1)
  assert.equal(s.运行期已验, 1)
  assert.equal(s.未证, 1)
  assert.deepEqual(s.runtime, { real: 2, human: 0, adapted: 0, none: 1, missing: 0 })
  const rt = rows.find((r) => r.id === 'T-rt')
  assert.ok(rt.notes.includes('需求侧 evidence_kind=real'))
  assert.ok(rt.notes.includes('改前红不可回溯'))
})

test('快照：缺文件 → present:false；active 需求 is_done=false；非法 kind 直接报错', () => {
  const empty = loadOutcomeSnapshot(join(mkdtempSync(join(tmpdir(), 'ac-snap-')), 'none.json'))
  assert.equal(empty.present, false)
  assert.equal(empty.byId.size, 0)

  const dir = mkdtempSync(join(tmpdir(), 'ac-snap-'))
  const activePath = join(dir, 'active.json')
  writeFileSync(
    activePath,
    JSON.stringify({
      requirement_id: 'req-x',
      status: 'active',
      acceptance: { 'AC-1.1': { state: 'green', evidence_kind: 'real', has_evidence: true } },
    }),
  )
  const active = loadOutcomeSnapshot(activePath)
  assert.equal(active.present, true)
  assert.equal(active.byId.get('AC-1.1').is_done, false)
  assert.equal(verdict(active.byId.get('AC-1.1')), '未证')

  const badPath = join(dir, 'bad.json')
  writeFileSync(
    badPath,
    JSON.stringify({ requirement_id: 'req-x', status: 'done', acceptance: { 'AC-1.1': { evidence_kind: 'maybe' } } }),
  )
  assert.throws(() => loadOutcomeSnapshot(badPath), /evidence_kind 非法/)
})

test('四态汇总：未证不计入已验证，证据类型只作次要分布', () => {
  const entries = [
    { ...base, id: 'T-proved', preRed: 'proved', evidence: 'command' },
    { ...base, id: 'T-unproven', preRed: 'unproven', evidence: 'command' },
    { ...base, id: 'T-exempt', preRed: 'na', evidence: 'human' },
    { ...base, id: 'T-blocked', preRed: 'unproven', evidence: 'command', assert: '' },
  ]
  const staticRows = entries.map((e) => ({ id: e.id, ...auditStaticEntry(e) }))
  const rows = mergeRows(entries, staticRows, new Map())
  const s = summarize(rows)
  assert.equal(s.total, 4)
  assert.equal(s.已验证, 1)
  assert.equal(s.未证, 1)
  assert.equal(s.豁免通过, 1)
  assert.equal(s.拦截, 1)
  // 审计读声明表、有 preRed，四态里必须保留「豁免通过」这一列；
  // 产品页面读运行期 acceptance、没有 preRed，只显示算得出的状态（见 DeliveryView.spec.ts）。
  assert.ok(Object.hasOwn(s, '豁免通过'))
  // 证据类型按条目声明统计，不因拦截 / 状态而改写；四类相加仍等于总数
  assert.deepEqual(s.evidence, { command: 3, human: 1, none: 0 })
})

// ── 验法块（requirement.md 的四个键） ────────────────────────────────

const md = `### UC-5 窄屏

- **AC-5.3** stages 并进 cvtabs。

  - 验法：\`e2e/layout/fixture.spec.ts\` @375
  - reach：\`/__e2e/requirement/x?v=session\`
  - probe：\`.cvtabs\`、\`.cvtabs > .stages\`、\`.cvtabs .stages::before\`
  - assert：\`tabs.scrollWidth <= tabs.clientWidth && stages.getBoundingClientRect().right <= 363\`

- **AC-5.5** 没写验法块。
`

test('验法块：四个键解析成静态档条目', () => {
  const acs = parseAcBlocks(md)
  assert.equal(acs.length, 2)
  const block = acs[0].block
  assert.equal(block.verifier, 'e2e/layout/fixture.spec.ts @375')
  assert.deepEqual(block.reach, ['/__e2e/requirement/x?v=session'])
  assert.deepEqual(block.probe, [['.cvtabs', '.cvtabs > .stages', '.cvtabs .stages::before']])
  const entry = entryFromAc(acs[0])
  assert.equal(entry.kind, 'e2e')
  assert.equal(entry.steps.length, 1)
  assert.equal(entry.steps[0].viewport.width, 375)
  assert.equal(auditStaticEntry(entry).pass, true)
})

test('验法块：缺块时按规则1 缺 assert 拦（闸门不放过自然语言）', () => {
  const acs = parseAcBlocks(md)
  assert.equal(acs[1].block, null)
  const violations = acs[1].block ? [] : [MISSING_BLOCK]
  assert.ok(violations[0].startsWith('规则1 缺 assert'))
})

test('验法块：；分隔两个取样 step（跨 tab 不再挤进同一帧）', () => {
  const [ac] = parseAcBlocks(`- **AC-1.1** 两次取样。

  - 验法：\`e2e/ac-audit/audit.spec.mjs\` @1440
  - reach：\`/x?v=delivery\`；\`/x?v=tickets\`
  - probe：\`.sum .si\`；\`.sumbar b\`、\`.deliv .dv\`
  - assert：\`sumSi.includes('票 5 / 6 完成')\`；\`deliv[0].includes('5/6')\`
`)
  const steps = stepsFromBlock(ac.block)
  assert.equal(steps.length, 2)
  assert.deepEqual(steps[0].probe, ['.sum .si'])
  assert.deepEqual(steps[1].probe, ['.sumbar b', '.deliv .dv'])
  assert.equal(steps[1].viewport.width, 1440)
})

test('验法块：@375 @1264 生成两个视口 step', () => {
  const [ac] = parseAcBlocks(`- **AC-5.5** 两个宽度。

  - 验法：\`e2e/layout/fixture.spec.ts\` @375 @1264
  - reach：\`/x?v=delivery\`
  - probe：\`.wrap\`、\`.cvtabs\`
  - assert：\`wrap.clientHeight / 667 >= 0.40 && cvtabs.scrollWidth <= cvtabs.clientWidth\`
`)
  const steps = stepsFromBlock(ac.block)
  assert.deepEqual(steps.map((s) => s.viewport.width), [375, 1264])
  assert.deepEqual(steps.map((s) => s.viewport.height), [667, 625])
})



test('验收报告：缺改前红/指标表/原始输出分别拦截', () => {
  const good = `# 验收报告

| 指标 | 原型 | 真实页 |
|---|---|---|
| h1 | 16px | 16px |

## 改前红
原始输出：
\`\`\`text
[FAIL] h1=18px
\`\`\`
`
  assert.equal(auditAcceptanceReport(good).pass, true)
  assert.ok(auditAcceptanceReport(good.replace('改前红', '背景')).violations.some((v) => v.includes('改前红')))
  assert.ok(
    auditAcceptanceReport(good.replace('| 指标 | 原型 | 真实页 |', '| 指标 | 值 |')).violations.some((v) =>
      v.includes('指标表'),
    ),
  )
  assert.ok(
    auditAcceptanceReport(good.replace(/```[\s\S]*?```/, '')).violations.some((v) => v.includes('原始输出代码块')),
  )
  assert.ok(auditAcceptanceReport(good.replace('原始输出：', '结果：')).violations.some((v) => v.includes('原始输出')))
})

test('规则8：UI 类 AC 的 assert 缺少数值几何时拦截', () => {
  const r = auditStaticEntry({
    ...base,
    text: '列表页 h1 字号 16px',
    assert: 'h1Visible',
  })
  assert.equal(r.pass, false)
  assert.ok(r.violations.some((v) => v.includes('规则8')))
})

test('规则8：UI 类 AC 的 assert 含 px/width/列数时放行', () => {
  const okPx = auditStaticEntry({
    ...base,
    text: '列表页 h1 字号 16px',
    assert: "parseFloat(style.fontSize) === 16 && style.fontSize === '16px'",
  })
  assert.equal(okPx.pass, true)
  const okCols = auditStaticEntry({
    ...base,
    text: '列表 4 列布局',
    assert: 'cols.length === 4',
  })
  assert.equal(okCols.pass, true)
})
