#!/usr/bin/env node
// 刷新需求运行期 outcome 快照（审计器的唯一实时数据入口，显式手动执行）。
//
// 用法：
//   npm run audit:ac:snapshot
//   PIEQI_BASE_URL=http://127.0.0.1:3000 PIEQI_TOKEN=... \
//     node e2e/ac-audit/outcome-snapshot.mjs --requirement <需求 id> [--out 路径]
//
// 为什么不让审计器自己拉：审计必须离线可跑、不连 :3000、不读写 ~/.pieqi（见 outcome.mjs）。
// 本脚本只在「需求关单后 / 证据更新后」由人跑一次，产物是可 review 的 JSON。
//
// 退出码：0 = 已写入；1 = 请求失败 / 响应不合法。

import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname } from 'node:path'
import { MANIFEST } from './manifest.mjs'
import { SNAPSHOT_PATH } from './outcome.mjs'

const BASE_URL = process.env.PIEQI_BASE_URL || 'http://127.0.0.1:3000'
const TOKEN = process.env.PIEQI_TOKEN || ''

function argValue(name) {
  const i = process.argv.indexOf(name)
  return i >= 0 ? process.argv[i + 1] : ''
}

const requirementId = argValue('--requirement')
const outPath = argValue('--out') || SNAPSHOT_PATH

if (!requirementId) {
  console.error('用法：node e2e/ac-audit/outcome-snapshot.mjs --requirement <需求 id> [--out 路径]')
  process.exit(1)
}

// token 走 query 是产品既有的外链通道；本机回环通常不需要。
const url = new URL(`/api/requirements/${requirementId}/outcome`, BASE_URL)
if (TOKEN) url.searchParams.set('token', TOKEN)

async function main() {
  let res
  try {
    res = await fetch(url)
  } catch (err) {
    console.error(`请求失败（${url.origin}）：${err.message}\n先确认 pieqi 服务在听。`)
    return 1
  }
  if (!res.ok) {
    console.error(`HTTP ${res.status}：${await res.text().catch(() => '')}`)
    return 1
  }

  const outcome = await res.json()
  const rows = Array.isArray(outcome?.acceptance) ? outcome.acceptance : []
  if (!rows.length) {
    console.error('outcome 里没有 acceptance：需求可能还没导入 AC，拒绝写空快照。')
    return 1
  }

  const acceptance = {}
  const counts = {}
  for (const row of rows) {
    const kind = String(row?.evidence_kind ?? 'none').trim() || 'none'
    acceptance[row.id] = {
      state: row?.state ?? '',
      evidence_kind: kind,
      has_evidence: row?.has_evidence === true,
    }
    counts[kind] = (counts[kind] ?? 0) + 1
  }

  const manifestIds = new Set(MANIFEST.map((e) => e.id))
  const missing = MANIFEST.map((e) => e.id).filter((id) => !(id in acceptance))
  const extras = Object.keys(acceptance).filter((id) => !manifestIds.has(id))

  const snapshot = {
    requirement_id: outcome.requirement_id ?? requirementId,
    status: outcome.status ?? '',
    generated_at: new Date().toISOString(),
    source: `${BASE_URL}/api/requirements/${requirementId}/outcome`,
    counts,
    acceptance,
  }

  mkdirSync(dirname(outPath), { recursive: true })
  writeFileSync(outPath, JSON.stringify(snapshot, null, 2) + '\n')

  console.log(`已写入 ${outPath}`)
  console.log(`需求 ${snapshot.requirement_id} · status=${snapshot.status} · ${rows.length} 条 AC`)
  console.log(`运行期证据分布：${Object.entries(counts).map(([k, v]) => `${k} ${v}`).join(' · ')}`)

  if (missing.length) console.log(`⚠ 声明表有、快照无：${missing.join(', ')}`)
  if (extras.length) console.log(`⚠ 快照有、声明表无：${extras.join(', ')}`)
  if (snapshot.status !== 'done') {
    console.log('⚠ 需求未关单：审计器不会把这份快照当存量证据（active AC 仍走当场红）。')
  }
  return 0
}

process.exit(await main())
