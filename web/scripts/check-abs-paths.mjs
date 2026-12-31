#!/usr/bin/env node
// P5 · 绝对路径静态扫描（JS/TS 非注释代码 + .ps1/.cmd/.yaml 脚本/模板）。
//
// 目标：代码/脚本/测试/模板不得写死盘符、用户名、home；路径一律运行时解析
// （仓库根 import.meta.url 向上解析；数据根 config.DefaultDataRoot / PIEQI_HOME）。
// 本机与 30 机器仓库路径不同（D:/code/agent/pieqi/pieqi vs D:/code/go/pieqi），
// 所以扫描自身也不写死任何绝对路径，仓库根从本文件位置向上定位。
//
// 扫描范围（受 git 跟踪的文件）：
//   · JS/TS/Vue：web/、services/、docs/ui-design/prototype/
//     排除 node_modules、dist、web/e2e/fixtures、web/e2e/baseline（夹具占位）
//   · 脚本/模板：*.ps1/*.cmd/*.bat/*.yaml/*.yml
//     去注释后扫；允许 ${...} / %VAR% / <placeholder> / $env:VAR / 相对路径
// 存量命中必须在 scripts/abs-path-waivers.json 显式豁免（file + reason），
// 否则退出码 1；新增命中直接拦截。
//
// 用法：
//   node web/scripts/check-abs-paths.mjs            # 门禁（有未豁免命中则退出 1）
//   node web/scripts/check-abs-paths.mjs --baseline # 只打印存量命中清单（含豁免项），退出 0
//   node web/scripts/check-abs-paths.mjs --json

import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const WAIVERS_PATH = join(ROOT, 'scripts', 'abs-path-waivers.json')

const WIN_ABS_RE = /(^|[^A-Za-z0-9_])[A-Za-z]:[\\/]/
const UNIX_HOME_RE = /\/(Users|home)\/[A-Za-z0-9_.-]+/
const PLACEHOLDER_RE = /\$\{[^}]*\}|%[A-Za-z_][A-Za-z0-9_]*%|<[A-Za-z0-9_ -]+>|\$env:[A-Za-z_][A-Za-z0-9_]*/gi

const JS_EXT = /\.(ts|tsx|vue|mjs|js|cjs)$/i
const SHELL_EXT = /\.(ps1|cmd|bat|yaml|yml)$/i
const JS_ROOTS = ['web/', 'services/', 'docs/ui-design/prototype/']
const JS_EXCLUDES = [
  /(^|\/)node_modules\//,
  /(^|\/)dist\//,
  /^web\/e2e\/fixtures\//,
  /^web\/e2e\/baseline\//,
]

function trackedFiles() {
  const out = execFileSync('git', ['ls-files', '-z'], { cwd: ROOT, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 })
  return out.split('\0').filter(Boolean)
}

function loadWaivers() {
  if (!existsSync(WAIVERS_PATH)) return { go: [], js: [], shell: [] }
  const raw = JSON.parse(readFileSync(WAIVERS_PATH, 'utf8'))
  for (const key of ['go', 'js', 'shell']) {
    for (const e of raw[key] || []) {
      if (!e.file || !e.reason) throw new Error(`waiver 条目缺 file/reason（${key}）: ${JSON.stringify(e)}`)
    }
  }
  return raw
}

/** 去 JS/TS/Vue 注释，保留字符串内容与行号（换行保留）。 */
export function stripJsComments(src, isVue = false) {
  let text = String(src)
  if (isVue) text = text.replace(/<!--[\s\S]*?-->/g, (m) => m.replace(/[^\n]/g, ' '))
  const out = []
  let i = 0
  let state = 'normal' // normal | sq | dq | tpl | line | block
  while (i < text.length) {
    const c = text[i]
    const n = text[i + 1]
    if (state === 'normal') {
      if (c === '/' && n === '/') {
        state = 'line'
        out.push('  ')
        i += 2
        continue
      }
      if (c === '/' && n === '*') {
        state = 'block'
        out.push('  ')
        i += 2
        continue
      }
      if (c === "'") state = 'sq'
      else if (c === '"') state = 'dq'
      else if (c === '`') state = 'tpl'
      out.push(c)
      i++
      continue
    }
    if (state === 'line') {
      if (c === '\n') {
        state = 'normal'
        out.push('\n')
      } else out.push(' ')
      i++
      continue
    }
    if (state === 'block') {
      if (c === '*' && n === '/') {
        state = 'normal'
        out.push('  ')
        i += 2
        continue
      }
      out.push(c === '\n' ? '\n' : ' ')
      i++
      continue
    }
    // 字符串内部：原样保留（转义字符不结束字符串）
    if (c === '\\' && i + 1 < text.length) {
      out.push(c, text[i + 1])
      i += 2
      continue
    }
    if ((state === 'sq' && c === "'") || (state === 'dq' && c === '"') || (state === 'tpl' && c === '`')) {
      state = 'normal'
    }
    out.push(c)
    i++
  }
  return out.join('')
}

/** 去脚本/模板注释（整行 # / ; / REM / :: 注释；YAML 行内 # 前缀注释）。 */
export function stripShellComments(src, kind) {
  return String(src)
    .split(/\r?\n/)
    .map((line) => {
      const t = line.trim()
      if (kind === 'ps1' || kind === 'yaml') {
        if (t.startsWith('#')) return ''
        // YAML 行尾注释（简单处理引号外）
        if (kind === 'yaml') {
          const idx = line.search(/(^|\s)#/)
          if (idx >= 0 && !/["'][^"']*$/.test(line.slice(0, idx))) return line.slice(0, idx)
        }
      } else if (kind === 'cmd') {
        if (/^(rem\b|::)/i.test(t)) return ''
      }
      return line
    })
    .join('\n')
}

function lineOf(text, index) {
  let line = 1
  for (let i = 0; i < index && i < text.length; i++) if (text[i] === '\n') line++
  return line
}

export function findAbsHits(text, { allowPlaceholders = false } = {}) {
  const hits = []
  const lines = text.split(/\r?\n/)
  for (let li = 0; li < lines.length; li++) {
    let line = lines[li]
    if (allowPlaceholders) line = line.replace(PLACEHOLDER_RE, '')
    const m = line.match(WIN_ABS_RE) || line.match(UNIX_HOME_RE)
    if (m) {
      const idx = m.index + (m[0].length - m[0].replace(/^[^A-Za-z0-9_/]/, '').length)
      hits.push({ line: li + 1, match: m[0].trim(), snippet: lines[li].trim().slice(0, 160), index: idx })
    }
  }
  return hits
}

export function scan() {
  const waivers = loadWaivers()
  const waivedJs = new Map((waivers.js || []).map((w) => [w.file, w.reason]))
  const waivedShell = new Map((waivers.shell || []).map((w) => [w.file, w.reason]))
  const files = trackedFiles()
  const results = []
  for (const file of files) {
    if (JS_EXT.test(file) && JS_ROOTS.some((r) => file.startsWith(r)) && !JS_EXCLUDES.some((re) => re.test(file))) {
      const raw = readFileSync(join(ROOT, file), 'utf8')
      const code = stripJsComments(raw, file.endsWith('.vue'))
      const hits = findAbsHits(code)
      if (hits.length) results.push({ lang: 'js', file, hits, waived: waivedJs.has(file), reason: waivedJs.get(file) || '' })
      continue
    }
    if (SHELL_EXT.test(file)) {
      const kind = file.endsWith('.ps1') ? 'ps1' : /\.(cmd|bat)$/i.test(file) ? 'cmd' : 'yaml'
      const raw = readFileSync(join(ROOT, file), 'utf8')
      const code = stripShellComments(raw, kind)
      const hits = findAbsHits(code, { allowPlaceholders: true })
      if (hits.length) {
        results.push({ lang: 'shell', file, hits, waived: waivedShell.has(file), reason: waivedShell.get(file) || '' })
      }
    }
  }
  return results
}

function selftest() {
  // 自测夹具运行时拼接，避免扫描器扫到自身源码里的示例绝对路径。
  const abs = (drive, rest) => drive + ':' + rest
  const D = abs('D', '/code/proj')
  const DNested = abs('D', '/x/y')
  const CUsers = abs('C', '\\\\Users\\\\me')
  const unixHome = '/' + 'home/' + 'me/project'
  const cases = [
    ['JS 字符串里的绝对路径被扫到', findAbsHits(`const p = '${D}'`).length === 1],
    ['JS 注释里的绝对路径不误杀', findAbsHits(stripJsComments(`// ${D}\nconst ok = 'x'`)).length === 0],
    ['JS 块注释里的绝对路径不误杀', findAbsHits(stripJsComments(`/* ${CUsers} */\nconst ok = 'x'`)).length === 0],
    ['JS 字符串里的 URL 不误杀', findAbsHits(stripJsComments("const u = 'http://127.0.0.1:3000'")).length === 0],
    ['JS 模板字符串里的绝对路径被扫到', findAbsHits(stripJsComments('const p = `' + DNested + '`')).length === 1],
    ['Unix home 路径被扫到', findAbsHits(`const p = '${unixHome}'`).length === 1],
    ['占位符 ${...} 放行', findAbsHits('const p = `${ROOT}/web`', { allowPlaceholders: true }).length === 0],
    ['ps1 注释里的路径不误杀', findAbsHits(stripShellComments(`# $p = '${CUsers}'`, 'ps1'), { allowPlaceholders: true }).length === 0],
    ['ps1 代码里的硬编码盘符被扫到', findAbsHits(stripShellComments(`$p = '${CUsers}'`, 'ps1'), { allowPlaceholders: true }).length === 1],
    ['yaml 行尾注释里的路径不误杀', findAbsHits(stripShellComments(`key: ok # ${CUsers}`, 'yaml'), { allowPlaceholders: true }).length === 0],
  ]
  let failed = 0
  for (const [name, ok] of cases) {
    console.log(`[abs-path-selftest] ${ok ? 'PASS' : 'FAIL'} ${name}`)
    if (!ok) failed++
  }
  console.log(`\n${failed ? '✗ ' + failed + ' 条 FAIL' : '✓ 全部 PASS'}（${cases.length} 条断言）`)
  return failed ? 1 : 0
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2)
  if (args.includes('--selftest')) process.exit(selftest())
  const baseline = args.includes('--baseline')
  const json = args.includes('--json')
  let results
  try {
    results = scan()
  } catch (e) {
    console.error(`[abs-path] 扫描失败：${e.message}`)
    process.exit(2)
  }
  if (json) {
    console.log(JSON.stringify(results, null, 2))
  } else {
    const byFile = results
    console.log(`[abs-path] 扫描命中文件 ${byFile.length} 个（js=${byFile.filter((r) => r.lang === 'js').length} shell=${byFile.filter((r) => r.lang === 'shell').length}）`)
    for (const r of byFile) {
      console.log(`${r.waived ? '  [豁免]' : '  [命中]'} ${r.file}（${r.hits.length} 处）${r.waived ? ` reason=${r.reason}` : ''}`)
      for (const h of r.hits.slice(0, 8)) console.log(`      L${h.line}: ${h.snippet}`)
      if (r.hits.length > 8) console.log(`      … 其余 ${r.hits.length - 8} 处`)
    }
  }
  const unwaived = results.filter((r) => !r.waived)
  if (baseline) process.exit(0)
  if (unwaived.length) {
    console.error(`[abs-path] ✗ ${unwaived.length} 个文件存在未豁免的硬编码绝对路径；请运行时解析或写入 scripts/abs-path-waivers.json`)
    process.exit(1)
  }
  console.log(`[abs-path] ✓ 无未豁免的硬编码绝对路径（命中文件 ${results.length} 个均已显式豁免）`)
  process.exit(0)
}
