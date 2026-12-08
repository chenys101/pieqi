// 审计条目的唯一入口：声明表（存量 29 条）+ requirement.md 的验法块（块优先）。
//
// 存量条目没有验法块时沿用声明表，保证回扫历史不会因为「新格式只写了 3 条」
// 被误判成 26 条缺失；新需求走 scripts/ac-gate.mjs，那里缺块就是规则 1 拦截。

import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { MANIFEST } from './manifest.mjs'
import { parseAcBlocks, mergeBlocks } from '../../scripts/ac-gate.mjs'

export const REQUIREMENT_DOC = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '../../../docs/changes/pieqi-ui/requirement.md',
)

export const ENTRIES = mergeBlocks(
  MANIFEST,
  parseAcBlocks(readFileSync(REQUIREMENT_DOC, 'utf8')),
)
