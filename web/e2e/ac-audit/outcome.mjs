// 运行期 outcome 快照：把「需求侧证据分级」接进审计器，而不是在声明表里手写结论。
//
// 为什么是快照而不是实时 API：
//   · 审计器跑在隔离 :3100/:3101，自带假 id（/__e2e/requirement/b42c84c7）；
//     真实需求的 outcome 在服务端 SQLite 里，审计器既无认证也不该连 :3000 现场。
//   · 快照是离线可跑、可 review、可回滚的普通 JSON；刷新由人显式执行
//     `npm run audit:ac:snapshot`，不会让一次审计去读写 ~/.pieqi。
//
// 快照只承载「运行期怎么说」，不改变审计器自己的「改前红」判据：
//   evidence_kind=real/human + 需求已 done → 运行期已验（改前红不可回溯）
//   evidence_kind=none / 无快照 / 需求未关单   → 仍记未证（fail-closed）
// 两者是两个轴，绝不把「有证据」折成「审计已验证」。

import { existsSync, readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

export const SNAPSHOT_PATH = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '../../../docs/changes/pieqi-ui/outcome-snapshot.json',
)

const EVIDENCE_KINDS = new Set(['real', 'human', 'adapted', 'none'])

/**
 * 读快照并建立 AC id → 运行期证据的索引。
 * 文件不存在 = present:false（审计回到纯声明表口径，不会因此变成「已验证」）。
 */
export function loadOutcomeSnapshot(path = SNAPSHOT_PATH) {
  if (!existsSync(path)) {
    return { present: false, path, byId: new Map(), requirementId: '', status: '', generatedAt: '' }
  }

  let raw
  try {
    raw = JSON.parse(readFileSync(path, 'utf8'))
  } catch (err) {
    throw new Error(`运行期快照不是合法 JSON（${path}）：${err.message}`)
  }
  if (!raw || typeof raw !== 'object' || !raw.acceptance || typeof raw.acceptance !== 'object') {
    throw new Error(`运行期快照缺 acceptance 映射（${path}）`)
  }

  const byId = new Map()
  for (const [id, item] of Object.entries(raw.acceptance)) {
    const kind = String(item?.evidence_kind ?? 'none').trim() || 'none'
    if (!EVIDENCE_KINDS.has(kind)) {
      throw new Error(`运行期快照 ${id} 的 evidence_kind 非法：${kind}`)
    }
    byId.set(id, {
      // 只有已关单需求的证据才算「历史存量」；active 需求的 AC 必须走当场红，
      // 不允许拿运行期 kind 绕过（否则存量豁免逻辑会误放行新 AC）。
      is_done: String(raw.status ?? '') === 'done',
      evidence_kind: kind,
      state: String(item?.state ?? ''),
      has_evidence: item?.has_evidence === true,
    })
  }

  return {
    present: true,
    path,
    requirementId: String(raw.requirement_id ?? ''),
    status: String(raw.status ?? ''),
    generatedAt: String(raw.generated_at ?? ''),
    byId,
  }
}

/** 快照里没有、声明表里有的 AC（说明快照过期，报告要显式提示）。 */
export function snapshotGaps(snapshot, ids) {
  if (!snapshot.present) return []
  return ids.filter((id) => !snapshot.byId.has(id))
}

/** 快照里有、声明表里没有的 AC（多半是需求新增了 AC，声明表还没跟上）。 */
export function snapshotExtras(snapshot, ids) {
  if (!snapshot.present) return []
  const known = new Set(ids)
  return [...snapshot.byId.keys()].filter((id) => !known.has(id))
}
