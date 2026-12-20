#!/usr/bin/env node
// 真实构建产物守卫（UI 验收硬 Gate 的前置）。
//
// 为什么需要它：3001 曾经用 12 字节的 `placeholder` 文本冒充 index.html，
// 而 `http.3001_root=200` 看起来是绿的。jsdom/单测同样绿，但那不是产物。
// 这里在 `npm run build` 的末尾检查 dist 真身，并生成 build-fingerprint.txt：
// 后者经 cmd/pieqi/web.go 的 NoRoute 静态服务直接可见（`GET /build-fingerprint.txt`），
// 让"二进制里嵌的是哪一份前端"可被外部核对，无需新增后端路由。
//
// 只在 `npm run build` 之后执行，绝不挂到 dev / vite --mode e2e 上。

import { createHash } from 'node:crypto'
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const webRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const distDir = join(webRoot, 'dist')
const indexPath = join(distDir, 'index.html')
const assetsDir = join(distDir, 'assets')
const fingerprintPath = join(distDir, 'build-fingerprint.txt')
const MIN_ASSET_BYTES = 10_000

function fail(msg) {
  console.error(`[guard-dist] FAIL: ${msg}`)
  process.exit(1)
}

if (!existsSync(indexPath)) fail('dist/index.html 不存在：先执行 npm run build')

const html = readFileSync(indexPath, 'utf8')
if (!/<div\s+id=["']app["']\s*>/.test(html)) fail('dist/index.html 缺少 <div id="app"> 挂载点')
if (!/\/assets\/index-[\w.-]*\.js/.test(html)) fail('dist/index.html 未引用 /assets/index-*.js')
if (/placeholder/i.test(html)) fail('dist/index.html 含 placeholder 标记（占位页不是真实产物）')

if (!existsSync(assetsDir) || !statSync(assetsDir).isDirectory()) fail('dist/assets 目录不存在')

// html 里引用的每个 /assets/... 都必须真实存在（防"引用了但没产出"的半截构建）。
const refs = [...new Set([...html.matchAll(/\/assets\/[A-Za-z0-9._-]+/g)].map((m) => m[0]))]
if (!refs.some((r) => r.endsWith('.js'))) fail('dist/index.html 没有 js 资源引用')
for (const ref of refs) {
  const file = join(distDir, ref.replace(/^\//, ''))
  if (!existsSync(file)) fail(`html 引用的资源不存在：${ref}`)
}

const assets = readdirSync(assetsDir).filter((f) => /\.(js|css)$/.test(f))
if (!assets.some((f) => /^index-.*\.js$/.test(f))) fail('dist/assets 缺少 index-*.js')
if (!assets.some((f) => /^index-.*\.css$/.test(f))) fail('dist/assets 缺少 index-*.css')

let total = 0
for (const f of assets) total += statSync(join(assetsDir, f)).size
if (total < MIN_ASSET_BYTES) {
  fail(`dist/assets 总体积 ${total} bytes 小于阈值 ${MIN_ASSET_BYTES} bytes（疑似空产物）`)
}

// 内容哈希：按路径排序后把相对路径 + 字节喂给 sha256；指纹文件自身排除。
const files = []
function walk(dir) {
  for (const name of readdirSync(dir).sort()) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) walk(p)
    else if (p !== fingerprintPath) files.push(p)
  }
}
walk(distDir)
files.sort((a, b) => relative(distDir, a).localeCompare(relative(distDir, b)))
const hash = createHash('sha256')
for (const p of files) {
  const rel = relative(distDir, p).replace(/\\/g, '/')
  hash.update(rel)
  hash.update('\0')
  hash.update(readFileSync(p))
}
const digest = hash.digest('hex')
let version = 'unknown'
try {
  version = JSON.parse(readFileSync(join(webRoot, 'package.json'), 'utf8')).version || 'unknown'
} catch {
  // 版本号缺失不应让守卫失败；指纹里如实写 unknown。
}

writeFileSync(
  fingerprintPath,
  [
    'pieqi-web-build-fingerprint v1',
    `built_at: ${new Date().toISOString()}`,
    `package_version: ${version}`,
    `files: ${files.length}`,
    `asset_bytes: ${total}`,
    `sha256: ${digest}`,
    '',
  ].join('\n'),
  'utf8',
)
console.log(`[guard-dist] OK assets=${assets.length} bytes=${total} sha256=${digest}`)
