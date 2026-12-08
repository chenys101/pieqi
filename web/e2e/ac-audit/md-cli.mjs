#!/usr/bin/env node
// 静态档闸门：只认 requirement.md 里的验法块，缺块按规则 1 缺 assert 拦截。
//
// 用法：
//   npm run audit:ac:md -- docs/changes/<需求>/requirement.md
//   npm run audit:ac:md -- <路径> --json
//
// 与 npm run audit:ac 的区别：
//   - audit:ac   回扫存量：声明表兜底 + 验法块覆盖，29 条全表；
//   - audit:ac:md 拆票闸门：文档是唯一来源，没有验法块的 AC 不许通过。
//
// 退出码：0 = 全部通过；1 = 有静态拦截（缺块 / 规则 2~4）。

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { auditStaticEntry } from './static.mjs'
import { MISSING_BLOCK, entryFromAc, parseAcBlocks } from './md.mjs'

const args = process.argv.slice(2)
const json = args.includes('--json')
const file = args.find((a) => !a.startsWith('--'))
if (!file) {
  console.error('用法：npm run audit:ac:md -- <requirement.md> [--json]')
  process.exit(2)
}

const md = readFileSync(resolve(process.cwd(), file), 'utf8')
const acs = parseAcBlocks(md)
const rows = acs.map((ac) => {
  if (!ac.block) return { id: ac.id, pass: false, violations: [MISSING_BLOCK] }
  return { id: ac.id, ...auditStaticEntry(entryFromAc(ac)) }
})

if (json) {
  console.log(JSON.stringify({ file, static: rows }, null, 2))
} else {
  console.log(`文档：${file}（${acs.length} 条 AC）`)
  console.log('| AC 编号 | 静态 | 违反规则 |')
  console.log('|---|---|---|')
  for (const r of rows) {
    console.log(`| ${r.id} | ${r.pass ? 'pass' : 'fail'} | ${r.violations.join('；') || '—'} |`)
  }
  const failed = rows.filter((r) => !r.pass)
  console.log(
    `\n静态闸门：${rows.length - failed.length} pass / ${failed.length} fail` +
      (failed.length ? `（${failed.map((r) => r.id).join(', ')}）` : ''),
  )
}

process.exit(rows.some((r) => !r.pass) ? 1 : 0)
