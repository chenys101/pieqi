#!/usr/bin/env node
// 动态档入口：先跑静态自测，再跑 Playwright 审计，最后按“拦截”数决定退出码。
//
// 为什么不在 spec 里直接断言拦截数：审计是“出全表”的诊断动作，不是每条都该红的
// 回归套件。表先完整打出来，退出码只告诉 CI/人“有没有需要处理的拦截”。

import { spawnSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { OUT_PATH } from './out.mjs'

const WEB_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const win = process.platform === 'win32'

console.log('[audit] ① 静态档自测（四条规则各拦一次）…')
const selftest = spawnSync(process.execPath, ['--test', 'e2e/ac-audit/static.selftest.mjs'], {
  cwd: WEB_ROOT,
  stdio: 'inherit',
})
if (selftest.status !== 0) {
  console.error('\n[audit] ✋ 静态档自测没过：审计器本身不可信，先修它，不要看 29 条结论。')
  process.exit(selftest.status ?? 1)
}

console.log('\n[audit] ② 动态档（Playwright，隔离 :3100 / :3101）…')
const pw = spawnSync('npx', ['playwright', 'test', '--project=audit', '--reporter=list'], {
  cwd: WEB_ROOT,
  stdio: 'inherit',
  shell: win,
})
if (pw.status !== 0) {
  console.error('\n[audit] ✋ Playwright 没跑完（环境或动态自测失败），没有产出全表。')
  process.exit(pw.status ?? 1)
}

if (!existsSync(OUT_PATH)) {
  console.error(`\n[audit] ✋ 没找到结果文件 ${OUT_PATH}`)
  process.exit(1)
}

const { summary } = JSON.parse(readFileSync(OUT_PATH, 'utf8'))
const runtime = summary.runtime ?? { real: 0, human: 0, adapted: 0, none: 0, missing: 0 }
console.log(
  `\n[audit] 结论：已验证 ${summary.已验证 ?? 0} / 运行期已验 ${summary.运行期已验 ?? 0} / 未证 ${summary.未证 ?? 0} / 豁免通过 ${summary.豁免通过 ?? 0} / 拦截 ${summary.拦截 ?? 0}`,
)
console.log(
  `[audit] 证据类型（仅展示，不是状态）：命令 ${summary.evidence.command} · 人验 ${summary.evidence.human} · 无 ${summary.evidence.none}`,
)
console.log(
  `[audit] 运行期证据分级（对齐 evidence_kind）：real ${runtime.real} · human ${runtime.human} · adapted ${runtime.adapted} · none ${runtime.none} · 无快照 ${runtime.missing}`,
)
process.exit((summary.拦截 ?? 0) > 0 ? 1 : 0)
