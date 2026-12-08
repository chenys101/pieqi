// AC 审计器 · 动态档（Playwright，分钟级，只在审计 / 验收阶段跑）。
//
// 规则 5：probe 真命中 —— 打开 reach 页面，probe 至少命中 1 个元素
// 规则 6：多观测点同帧 —— 一个 step 的全部 probe 在一次 page.evaluate 里同时可见
// 规则 7：改前必须红 —— 存量 AC 不可回溯：preRed=proved 才算已证；
//         unproven 记未证（不算通过）；green 记恒真拦截。绝不伪造改前状态。
//
// 运行：npm run audit:ac
// 结果：AC_AUDIT_OUT（默认系统临时目录）的 JSON；终端同时打印全表。

import { test, expect } from '@playwright/test'
import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname } from 'node:path'
import { ENTRIES } from './entries.mjs'
import { stepsOf, reachesOf } from './manifest.mjs'
import { auditStaticEntry, mergeRows, formatTable, summarize } from './static.mjs'
import { loadOutcomeSnapshot, snapshotGaps, snapshotExtras } from './outcome.mjs'
import { OUT_PATH } from './out.mjs'

const PSEUDO = /::(before|after)\b/
const REQ = (id, v) => `/__e2e/requirement/${id}?v=${v}`
const DESKTOP = { width: 1440, height: 900 }

async function open(page, reach, viewport) {
  await page.setViewportSize(viewport ?? DESKTOP)
  await page.goto(reach, { waitUntil: 'domcontentloaded' })
  // 夹具页的 ready 元素；等不到不抛，交给 probe 判定（规则 5 会红）
  await page.waitForSelector('.cvtabs', { timeout: 15_000 }).catch(() => {})
  await page.waitForTimeout(250)
}

/** 一次 page.evaluate 取全部 probe：存在性、可见性、文本、伪元素 content。 */
function observe(page, selectors) {
  return page.evaluate((sels) => {
    const out = {}
    for (const sel of sels) {
      const m = sel.match(/::(before|after)/)
      const base = m ? sel.slice(0, m.index) : sel
      const el =
        sel === 'document.documentElement'
          ? document.documentElement
          : sel === 'document.body'
            ? document.body
            : document.querySelector(base)
      if (!el) {
        out[sel] = { exists: false, visible: false, text: '', content: null }
        continue
      }
      const rect = el.getBoundingClientRect()
      const style = getComputedStyle(el)
      const visible =
        style.display !== 'none' &&
        style.visibility !== 'hidden' &&
        (rect.width > 0 || rect.height > 0 || el === document.documentElement)
      let content = null
      if (m) content = getComputedStyle(el, m[0]).content
      out[sel] = {
        exists: true,
        visible,
        text: (el.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 200),
        content,
      }
    }
    return out
  }, selectors)
}

async function auditDynamic(page, entry) {
  const violations = []
  const details = []

  for (const [i, step] of stepsOf(entry).entries()) {
    const pages = []
    for (const reach of reachesOf(step)) {
      await open(page, reach, step.viewport ?? entry.viewport)
      const obs = await observe(page, step.probe)
      pages.push({ reach, obs })
    }

    // 规则 5：每个 probe 至少在某一页命中
    for (const probe of step.probe) {
      if (!pages.some((p) => p.obs[probe]?.exists)) {
        violations.push(`规则5 probe 未命中：${probe}（${reachesOf(step).join(' / ')}）`)
      }
    }

    // 规则 6：第一个 reach 页上，一个 step 的全部 probe 必须同帧可见
    const first = pages[0]
    const missing = step.probe.filter((probe) => {
      const o = first?.obs?.[probe]
      if (!o?.exists) return true
      if (PSEUDO.test(probe)) {
        return !o.visible || !o.content || o.content === 'none' || o.content === 'normal' || o.content === '""'
      }
      return !o.visible
    })
    if (missing.length) {
      violations.push(`规则6 观测点不可见/不同帧：${missing.join(', ')}（${first?.reach}）`)
    }

    details.push({ step: i, pages: pages.map((p) => ({ reach: p.reach, probes: p.obs })) })
  }

  return { checked: true, pass: violations.length === 0, violations, details }
}

test('AC 审计（静态 + 动态）', async ({ page }) => {
  test.setTimeout(300_000)

  // ── 自测：规则 5 / 6 / 7 各拦一次，防止“永远通过” ──────────────────
  const selfEntries = [
    {
      id: 'SELF-5',
      kind: 'e2e',
      viewport: DESKTOP,
      reach: REQ('b42c84c7', 'tickets'),
      probe: ['.definitely-not-here'],
      assert: 'true',
      preRed: 'na',
      evidence: 'none',
    },
    {
      id: 'SELF-6',
      kind: 'e2e',
      viewport: DESKTOP,
      reach: [REQ('b42c84c7', 'tickets'), REQ('b42c84c7', 'delivery')],
      probe: ['.sumbar b', '.sum .si'],
      assert: 'true',
      preRed: 'na',
      evidence: 'none',
    },
    {
      id: 'SELF-7',
      kind: 'e2e',
      viewport: DESKTOP,
      reach: REQ('b42c84c7', 'tickets'),
      probe: ['.sumbar b'],
      assert: 'true',
      preRed: 'green',
      evidence: 'none',
    },
  ]
  const selfResults = []
  for (const entry of selfEntries) {
    const dynamic = await auditDynamic(page, entry)
    selfResults.push({
      id: entry.id,
      dynamic,
      verdict: mergeRows([entry], [auditStaticEntry(entry)], new Map([[entry.id, dynamic]]))[0].verdict,
    })
  }
  const self5 = selfResults.find((r) => r.id === 'SELF-5')
  const self6 = selfResults.find((r) => r.id === 'SELF-6')
  const self7 = selfResults.find((r) => r.id === 'SELF-7')
  expect(self5?.dynamic.violations.some((v) => v.startsWith('规则5')), '规则5 自测未拦住不存在的 probe').toBe(true)
  expect(self6?.dynamic.violations.some((v) => v.startsWith('规则6')), '规则6 自测未拦住跨 tab 的 probe').toBe(true)
  expect(self7?.verdict, '规则7 自测未拦住改前即绿的断言').toBe('拦截')

  // ── 29 条：静态 + 动态（声明表 + requirement.md 验法块，块优先） ──────
  const snapshot = loadOutcomeSnapshot()
  const staticRows = ENTRIES.map((entry) => ({ id: entry.id, ...auditStaticEntry(entry) }))
  const dynamicById = new Map()
  for (const entry of ENTRIES) {
    if (entry.kind === 'static') continue
    dynamicById.set(entry.id, await auditDynamic(page, entry))
  }

  const rows = mergeRows(ENTRIES, staticRows, dynamicById, snapshot.byId)
  const summary = summarize(rows)

  const fromMd = ENTRIES.filter((e) => e.source === 'md').map((e) => e.id)
  console.log(`\n审计条目：${ENTRIES.length}；验法块覆盖：${fromMd.join(', ') || '无'}`)

  // 快照缺条 = 声明表比运行期新；快照多条 = 需求新增了 AC 而声明表没跟上。
  // 两种情况都只提示、不改判定：缺的仍按声明表判未证（fail-closed）。
  if (!snapshot.present) {
    console.log('[audit] 无运行期快照：全部按声明表口径判（未证不回退）；刷新用 npm run audit:ac:snapshot')
  } else {
    console.log(
      `[audit] 运行期快照：需求 ${snapshot.requirementId} status=${snapshot.status} generated_at=${snapshot.generatedAt}`,
    )
    const gaps = snapshotGaps(snapshot, ENTRIES.map((e) => e.id))
    const extras = snapshotExtras(snapshot, ENTRIES.map((e) => e.id))
    if (gaps.length) console.log(`[audit] ⚠ 快照缺 ${gaps.length} 条：${gaps.join(', ')}（这些按未证判）`)
    if (extras.length) console.log(`[audit] ⚠ 快照多 ${extras.length} 条：${extras.join(', ')}（声明表未收录）`)
    if (snapshot.status !== 'done') {
      console.log('[audit] ⚠ 需求未关单：快照不作为存量证据，active AC 仍按当场红标准判')
    }
  }

  mkdirSync(dirname(OUT_PATH), { recursive: true })
  writeFileSync(OUT_PATH, JSON.stringify({ generatedAt: new Date().toISOString(), summary, rows }, null, 2))

  console.log('\n' + formatTable(rows))
  console.log(
    `\n审计：${summary.total} 条 = 已验证 ${summary.已验证} + 运行期已验 ${summary.运行期已验} + 未证 ${summary.未证} + 豁免通过 ${summary.豁免通过} + 拦截 ${summary.拦截}`,
  )
  console.log(`拦截：${summary.blocked.join(', ') || '无'}`)
  console.log(
    `证据类型（仅展示，不是状态）：命令 ${summary.evidence.command} · 人验 ${summary.evidence.human} · 无 ${summary.evidence.none}`,
  )
  console.log(
    `运行期证据分级（对齐 outcome.evidence_kind）：real ${summary.runtime.real} · human ${summary.runtime.human} · adapted ${summary.runtime.adapted} · none ${summary.runtime.none} · 无快照 ${summary.runtime.missing}`,
  )
  console.log(`结果 JSON：${OUT_PATH}`)
})
