#!/usr/bin/env node
// M2-1 需求关单前置闸：复用 web/e2e/ac-audit 结果 + parity 结果。
//
// 落点：后端 MarkDone 已按同一口径校验（internal/core/requirement_acceptance_gate.go）；
// 本脚本是同一判据的前置检查/离线复核入口，读的是同一份结构化 JSON：
//   - ac-audit 结果：{ summary: { 未证, 拦截, blocked }, rows: [{id, verdict}] }
//   - parity 结果：{ pass, failed, failures }
//
// 用法：
//   node web/scripts/done-gate.mjs --audit <ac-audit-results.json> --parity <parity-result.json> [--json]
//   node web/scripts/done-gate.mjs --selftest
// 退出码：0 = 通过；1 = 缺项/未通过；2 = 用法/读文件错误。

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

export function evaluateDoneGate(audit, parity) {
  const missing = []
  if (!audit || typeof audit !== 'object') {
    missing.push('缺 ac-audit 结果')
  } else {
    const s = audit.summary ?? {}
    const unverified = Number(s['未证'] ?? 0)
    const blocked = Number(s['拦截'] ?? 0)
    if (unverified > 0) {
      const ids = (audit.rows ?? []).filter((r) => r?.verdict === '未证').map((r) => r.id)
      missing.push(`ac-audit 未证 ${unverified} 条：${ids.join(', ')}`)
    }
    if (blocked > 0) {
      const ids = Array.isArray(s.blocked) && s.blocked.length
        ? s.blocked
        : (audit.rows ?? []).filter((r) => r?.verdict === '拦截').map((r) => r.id)
      missing.push(`ac-audit 拦截 ${blocked} 条（未处置 blocker）：${ids.join(', ')}`)
    }
  }
  if (!parity || typeof parity !== 'object') {
    missing.push('缺 parity 结果')
  } else if (parity.pass !== true || Number(parity.failed ?? 0) > 0) {
    missing.push(`parity 未 PASS（failed=${parity.failed ?? '?'}：${(parity.failures ?? []).join(', ')}）`)
  }
  return { pass: missing.length === 0, missing }
}

function argValue(argv, name) {
  const i = argv.indexOf(name)
  return i >= 0 ? argv[i + 1] : ''
}

function readJSON(path, label) {
  try {
    return { ok: true, value: JSON.parse(readFileSync(resolve(process.cwd(), path), 'utf8')) }
  } catch (err) {
    return { ok: false, error: `${label} 读不到/不是合法 JSON（${path}）：${err.message}` }
  }
}

function selftest() {
  const passAudit = { summary: { 未证: 0, 拦截: 0, blocked: [] }, rows: [] }
  const passParity = { pass: true, failed: 0 }
  const cases = [
    ['全通过放行', evaluateDoneGate(passAudit, passParity).pass === true],
    ['缺 ac-audit 拒绝', evaluateDoneGate(null, passParity).missing.some((m) => m.includes('ac-audit'))],
    ['未证拦截并点名', evaluateDoneGate({ summary: { 未证: 1, 拦截: 0 }, rows: [{ id: 'AC-1.1', verdict: '未证' }] }, passParity).missing.some((m) => m.includes('AC-1.1'))],
    ['未处置 blocker 拦截并点名', evaluateDoneGate({ summary: { 未证: 0, 拦截: 1, blocked: ['AC-9.9'] }, rows: [] }, passParity).missing.some((m) => m.includes('AC-9.9'))],
    ['parity FAIL 拒绝', evaluateDoneGate(passAudit, { pass: false, failed: 2, failures: ['AC-P1.1', 'AC-P1.2'] }).missing.some((m) => m.includes('AC-P1.1'))],
    ['缺 parity 拒绝', evaluateDoneGate(passAudit, null).missing.some((m) => m.includes('parity'))],
  ]
  let failed = 0
  for (const [name, ok] of cases) {
    console.log(`[done-gate selftest] ${ok ? 'PASS' : 'FAIL'} ${name}`)
    if (!ok) failed++
  }
  console.log(`\n${failed ? '✗ ' + failed + ' 条 FAIL' : '✓ 全部 PASS'}（${cases.length} 条断言）`)
  return failed ? 1 : 0
}

function main(argv) {
  if (argv.includes('--selftest')) return selftest()
  const auditPath = argValue(argv, '--audit')
  const parityPath = argValue(argv, '--parity')
  if (!auditPath || !parityPath) {
    console.error('用法：node web/scripts/done-gate.mjs --audit <ac-audit-results.json> --parity <parity-result.json> [--json]')
    return 2
  }
  const a = readJSON(auditPath, 'ac-audit')
  if (!a.ok) {
    console.error(a.error)
    return 2
  }
  const p = readJSON(parityPath, 'parity')
  if (!p.ok) {
    console.error(p.error)
    return 2
  }
  const r = evaluateDoneGate(a.value, p.value)
  if (argv.includes('--json')) console.log(JSON.stringify(r, null, 2))
  else {
    console.log(`done 前置闸：${r.pass ? 'PASS' : 'FAIL'}`)
    for (const m of r.missing) console.log(`  - ${m}`)
  }
  return r.pass ? 0 : 1
}

if (process.argv[1] && import.meta.url.endsWith(process.argv[1].replace(/\\/g, '/').split('/').pop())) {
  process.exitCode = main(process.argv.slice(2))
}
