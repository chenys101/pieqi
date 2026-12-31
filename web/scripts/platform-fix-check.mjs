#!/usr/bin/env node
// M2-2 平台修复打标检查：约定 = 提交正文带 trailer `Platform-Fix: true`。
//
// 为什么用 trailer 而不是 scope：scope（fix(core)/fix(sandbox)…）既描述模块又混着
// 普通功能/文档改动，无法区分「平台修复」与「业务实现」；trailer 是 Git 原生可机检
// 字段，和 commit 正文一起走 review，不改变既有提交格式。
//
// 判据：范围内提交若触及平台路径（internal/core|api|sandbox|agent|auth|store、
// cmd/pieqi、web/scripts），且正文没有 `Platform-Fix: true`，记违规。
//
// 用法：
//   node web/scripts/platform-fix-check.mjs --range <git range>   # 例：origin/main..HEAD
//   node web/scripts/platform-fix-check.mjs --selftest
// 退出码：0 = 通过；1 = 有未打标平台提交；2 = 用法/环境错误。

import { execFileSync } from 'node:child_process'

export const PLATFORM_PATHS = [
  'internal/core/',
  'internal/api/',
  'internal/sandbox/',
  'internal/agent/',
  'internal/auth/',
  'internal/store/',
  'internal/config/',
  'internal/workflow/',
  'cmd/pieqi/',
  'web/scripts/',
]

export function hasPlatformFixTrailer(message) {
  return String(message || '')
    .split(/\r?\n/)
    .some((line) => line.trim().toLowerCase() === 'platform-fix: true')
}

export function isPlatformPath(file) {
  const f = String(file || '').replace(/\\/g, '/')
  return PLATFORM_PATHS.some((p) => f.startsWith(p))
}

/** commits: [{ sha, message, files: string[] }] → violations */
export function evaluateCommits(commits) {
  const violations = []
  for (const c of commits) {
    const files = (c.files || []).filter(isPlatformPath)
    if (!files.length) continue
    if (!hasPlatformFixTrailer(c.message)) {
      violations.push({
        sha: c.sha,
        subject: String(c.message || '').split(/\r?\n/)[0],
        files,
        reason: '触及平台路径但缺 Platform-Fix: true trailer',
      })
    }
  }
  return violations
}

function git(args, cwd = process.cwd()) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] })
}

export function collectRange(range, cwd = process.cwd()) {
  const out = git(['log', '--format=<<<COMMIT>>>%H%x00%B%x00<<<FILES>>>', '--name-only', range], cwd)
  const commits = []
  for (const chunk of out.split('<<<COMMIT>>>').slice(1)) {
    const [meta, rest] = chunk.split('<<<FILES>>>')
    const sep = meta.indexOf('\x00')
    const sha = meta.slice(0, sep).trim()
    const message = meta.slice(sep + 1).replace(/\x00/g, '').trim()
    const files = (rest || '').split(/\r?\n/).map((s) => s.trim()).filter(Boolean)
    commits.push({ sha, message, files })
  }
  return commits
}

function selftest() {
  const commit = (sha, message, files) => ({ sha, message, files })
  const cases = [
    ['平台修复带 trailer 放行', evaluateCommits([commit('a', 'fix(core): x\n\nPlatform-Fix: true', ['internal/core/a.go'])]).length === 0],
    ['平台修复缺 trailer 拦截', evaluateCommits([commit('b', 'fix(core): x', ['internal/core/a.go'])]).some((v) => v.sha === 'b')],
    ['非平台路径不误杀', evaluateCommits([commit('c', 'docs: x', ['docs/notes/a.md'])]).length === 0],
    ['trailer 大小写不敏感', hasPlatformFixTrailer('fix\n\nplatform-fix: TRUE') === true],
    ['Platform-Fix: false 不算', hasPlatformFixTrailer('fix\n\nPlatform-Fix: false') === false],
    ['web/scripts 路径算平台', isPlatformPath('web/scripts/ac-gate.mjs') === true],
  ]
  let failed = 0
  for (const [name, ok] of cases) {
    console.log(`[platform-fix selftest] ${ok ? 'PASS' : 'FAIL'} ${name}`)
    if (!ok) failed++
  }
  console.log(`\n${failed ? '✗ ' + failed + ' 条 FAIL' : '✓ 全部 PASS'}（${cases.length} 条断言）`)
  return failed ? 1 : 0
}

function main(argv) {
  if (argv.includes('--selftest')) return selftest()
  const i = argv.indexOf('--range')
  if (i < 0 || !argv[i + 1]) {
    console.error('用法：node web/scripts/platform-fix-check.mjs --range <git range> [--json]')
    return 2
  }
  let commits
  try {
    commits = collectRange(argv[i + 1])
  } catch (err) {
    console.error(`git log 失败：${String(err.stderr || err.message || err).trim()}`)
    return 2
  }
  const violations = evaluateCommits(commits)
  if (argv.includes('--json')) console.log(JSON.stringify({ range: argv[i + 1], commits: commits.length, violations }, null, 2))
  else {
    console.log(`平台修复打标检查（${argv[i + 1]}）：${commits.length} 提交，违规 ${violations.length}`)
    for (const v of violations) console.log(`  - ${v.sha.slice(0, 7)} ${v.subject}（${v.reason}：${v.files.join(', ')}）`)
  }
  return violations.length ? 1 : 0
}

if (process.argv[1] && import.meta.url.endsWith(process.argv[1].replace(/\\/g, '/').split('/').pop())) {
  process.exitCode = main(process.argv.slice(2))
}
