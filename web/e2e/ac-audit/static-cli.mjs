#!/usr/bin/env node
// 静态档 CLI：只跑规则 1~4，不启动浏览器。
//
// 用法：
//   npm run audit:ac:static
//   npm run audit:ac:static -- --json
//
// 退出码：0 = 全部通过；1 = 有静态拦截（可接拆票闸门）。
// 规则 5~7 属于动态档，见 npm run audit:ac。

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { ENTRIES } from './entries.mjs'
import { auditStaticEntry, auditAcceptanceReport } from './static.mjs'

const argv = process.argv.slice(2)
const json = argv.includes('--json')

// --report <file>：验收报告结构检查（真实页 vs 原型指标表 + 改前红 + 原始输出）
if (argv.includes('--report')) {
  const file = argv[argv.indexOf('--report') + 1]
  if (!file) {
    console.error('用法：node e2e/ac-audit/static-cli.mjs --report <report.md> [--json]')
    process.exit(2)
  }
  let md = ''
  try {
    md = readFileSync(resolve(process.cwd(), file), 'utf8')
  } catch (e) {
    console.error(`读不到 ${file}：${e.message}`)
    process.exit(2)
  }
  const r = auditAcceptanceReport(md)
  if (json) console.log(JSON.stringify({ file, ...r }, null, 2))
  else {
    console.log(`验收报告结构：${file} → ${r.pass ? 'PASS' : 'FAIL'}（原始输出代码块 ${r.codeBlocks} 个）`)
    for (const v of r.violations) console.log(`  - ${v}`)
  }
  process.exit(r.pass ? 0 : 1)
}
const rows = ENTRIES.map((entry) => {
  const result = auditStaticEntry(entry)
  return { id: entry.id, kind: entry.kind, ...result }
})

if (json) {
  console.log(JSON.stringify({ static: rows }, null, 2))
} else {
  console.log('| AC 编号 | 静态 | 违反规则 |')
  console.log('|---|---|---|')
  for (const r of rows) {
    console.log(`| ${r.id} | ${r.pass ? 'pass' : 'fail'} | ${r.violations.join('；') || '—'} |`)
  }
  const failed = rows.filter((r) => !r.pass)
  console.log(
    `\n静态档：${rows.length - failed.length} pass / ${failed.length} fail` +
      (failed.length ? `（${failed.map((r) => r.id).join(', ')}）` : ''),
  )
}

process.exit(rows.some((r) => !r.pass) ? 1 : 0)
