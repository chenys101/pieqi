#!/usr/bin/env node
// 静态档 CLI：只跑规则 1~4，不启动浏览器。
//
// 用法：
//   npm run audit:ac:static
//   npm run audit:ac:static -- --json
//
// 退出码：0 = 全部通过；1 = 有静态拦截（可接拆票闸门）。
// 规则 5~7 属于动态档，见 npm run audit:ac。

import { MANIFEST } from './manifest.mjs'
import { auditStaticEntry } from './static.mjs'

const json = process.argv.includes('--json')
const rows = MANIFEST.map((entry) => {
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
