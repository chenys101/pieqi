// 静态档自测：四条规则各拦一次，防止写出“永远通过”的校验器。
//
// 运行：npm run audit:ac:test

import test from 'node:test'
import assert from 'node:assert/strict'
import { auditStaticEntry, verdictOf } from './static.mjs'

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

test('规则7：未证不算通过；恒真算拦截', () => {
  const passStatic = { pass: true, violations: [] }
  const passDynamic = { pass: true, violations: [] }
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'unproven' }), '未证')
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'green' }), '拦截')
  assert.equal(verdictOf({ staticResult: passStatic, dynamicResult: passDynamic, preRed: 'na' }), '通过')
})
