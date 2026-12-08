// requirement.md 的 AC 验法块解析（静态档认这四个键：验法 / reach / probe / assert）。
//
// 为什么把验法写进文档而不是继续加声明表：
//   新需求的 AC 由 agent 从 requirement.md 生成，改文档立刻生效；改 Go 的
//   model.AcceptanceItem 要动 SQLite / API / 前端，成本远大于这一轮的收益。
//
// 固定格式（每条 AC 下，缩进两格；块前留一个空行 —— 导入器会把紧邻 AC 的
// 非空续行并进正文，空行是零 Go 改动的隔离）：
//
//   - **AC-5.3** 一句话。
//
//     - 验法：`e2e/layout/fixture.spec.ts` @375
//     - reach：`/__e2e/requirement/b42c84c7?v=session`
//     - probe：`.cvtabs`、`.cvtabs > .stages`
//     - assert：`cvtabs.scrollWidth <= cvtabs.clientWidth`
//
// 多帧 / 多视口：
//   - `；` 分隔 step（reach / probe / assert 三行按同序对齐），用于「切 tab 后
//     再量」这类单帧取不到的验法；
//   - 验法里的 `@375` / `@1264` / `@1440` 生成视口；只有一个 step 时按视口拆 step。
//
// 只有四个键会被认；缺块 / 缺 assert 由静态档规则 1 拦，见 md-cli.mjs。

const AC_LINE = /^[-*]\s+\*\*(AC-\d+\.\d+)\*\*\s*(.*)$/
const UC_LINE = /^###\s+(UC-\d+)\s*(.*)$/
const KEY_LINE = /^\s+[-*]\s*(验法|reach|probe|assert)\s*[：:]\s*(.*)$/

const VIEWPORTS = { 375: 667, 1264: 625, 1440: 900 }

/** 去掉行内代码反引号（导入器同样剥反引号，这里保持同一个可读形态）。 */
function stripCode(s) {
  return s.replace(/`([^`]*)`/g, '$1').trim()
}

function viewportOf(width) {
  return { width, height: VIEWPORTS[width] ?? 900 }
}

/** 从验法文本推导 kind：spec 文件 = e2e；人验词 = human；其余按源码路径。 */
export function kindOf(verifier = '') {
  if (/\.spec\.[cm]?[jt]sx?/.test(verifier)) return 'e2e'
  if (/人验|真机|人工/.test(verifier)) return 'human'
  if (verifier) return 'static'
  return ''
}

/**
 * 解析 requirement.md 里的 AC 与验法块。
 * 返回 [{ id, text, block: null | { verifier, viewports, reach[], probe[][], assert[] } }]
 */
export function parseAcBlocks(md) {
  const out = []
  let cur = null
  const flush = () => {
    if (cur) out.push(cur)
    cur = null
  }

  const ensureBlock = () => {
    if (!cur.block) cur.block = { verifier: '', viewports: [], reach: [], probe: [], assert: [] }
    return cur.block
  }

  for (const raw of md.split('\n')) {
    const line = raw.replace(/\r$/, '')
    const trimmed = line.trim()

    if (UC_LINE.test(trimmed)) {
      flush()
      continue
    }
    const ac = AC_LINE.exec(trimmed)
    if (ac) {
      flush()
      cur = { id: ac[1], text: stripCode(ac[2]), block: null }
      continue
    }
    const key = KEY_LINE.exec(line)
    if (!key || !cur) continue

    const block = ensureBlock()
    const value = stripCode(key[2])
    switch (key[1]) {
      case '验法':
        block.verifier = value
        block.viewports = [...value.matchAll(/@(\d{3,4})\b/g)].map((m) => Number(m[1]))
        break
      case 'reach':
        block.reach = value.split('；').map((s) => s.trim()).filter(Boolean)
        break
      case 'probe':
        block.probe = value
          .split('；')
          .map((group) => group.split('、').map((s) => s.trim()).filter(Boolean))
          .filter((group) => group.length > 0)
        break
      case 'assert':
        block.assert = value.split('；').map((s) => s.trim()).filter(Boolean)
        break
    }
  }
  flush()
  return out
}

/** 验法块 → 审计器的 steps（不是每条 AC 都有块；无块返回空数组）。 */
export function stepsFromBlock(block) {
  if (!block) return []
  const reaches = block.reach ?? []
  const probes = block.probe ?? []
  const asserts = block.assert ?? []
  const count = Math.max(reaches.length, probes.length, asserts.length, 1)
  const viewports = (block.viewports ?? []).map(viewportOf)

  const build = (i, viewport) => {
    const step = {
      reach: reaches[i] ?? reaches[0] ?? '',
      probe: probes[i] ?? probes[0] ?? [],
      assert: asserts[i] ?? asserts[0] ?? '',
    }
    if (viewport) step.viewport = viewport
    return step
  }

  // 单 step + 多视口：同一套观测在多个宽度各量一次。
  if (count === 1 && viewports.length > 1) return viewports.map((vp) => build(0, vp))
  // 多 step + 单视口：视口对所有 step 生效；多视口按序对齐。
  const vpAt = (i) => viewports[i] ?? (viewports.length === 1 ? viewports[0] : undefined)
  return Array.from({ length: count }, (_, i) => build(i, vpAt(i)))
}

/** 一条 AC → 静态档条目。块缺失时不在这里判，交给调用方报「规则1 缺 assert」。 */
export function entryFromAc(ac, fallback = {}) {
  const block = ac.block
  return {
    id: ac.id,
    text: ac.text || fallback.text || '',
    kind: kindOf(block?.verifier) || fallback.kind || 'e2e',
    viewport: fallback.viewport,
    steps: stepsFromBlock(block),
    verifier: block?.verifier ?? '',
    preRed: fallback.preRed ?? 'unproven',
    evidence: fallback.evidence ?? 'none',
    source: 'md',
  }
}

/**
 * 把文档里的验法块合进既有声明表：块优先，未被块覆盖的条目保持原样。
 * 只覆盖验法（steps / verifier），kind / preRed / evidence / 显示文本仍由声明表负责。
 */
export function mergeBlocks(manifest, acs) {
  const byId = new Map(acs.map((ac) => [ac.id, ac]))
  return manifest.map((entry) => {
    const ac = byId.get(entry.id)
    if (!ac?.block) return { ...entry, source: 'manifest' }
    const fromMd = entryFromAc(ac, entry)
    return { ...entry, steps: fromMd.steps, verifier: fromMd.verifier, source: 'md' }
  })
}

export const MISSING_BLOCK = '规则1 缺 assert：AC 下没有验法块（验法 / reach / probe / assert）'
