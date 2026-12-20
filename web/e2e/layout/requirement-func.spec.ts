// N6 桌面功能测（TK-10 / TK-11 / TK-12）· 真机 DOM / 文本 / 时序断言，**不产图**。
//
// 为什么单独一份 spec 而不是塞进 fixture.spec.ts：那边的 SCENES 循环量的是
// 尺寸/遮挡/基线，这里量的是 design §4 的「数值 + 结论文本 + git 帧序列」，
// 判据与夹具都不同；同一 project（layout）、同一隔离环境（:3100 / :3101）。
//
// ⚠️ 全部挂生产 RequirementAutoPage（见 e2e/fixtures/page-fixture.ts 的
// `/__e2e/requirement/:id`）——不另造精简组件，否则 git 时机与加载态验的是空转。
// 每条 test 名以 `AC-x.y` 开头，报告按此逐条给结论。

import { test, expect, type Page } from '@playwright/test'

type View = 'tickets' | 'delivery'

interface OpenOpts {
  /** 延迟 git 响应（ms）；用于首帧「未知 / 读取中」断言 */
  delayGitMs?: number
  /** 永久挂住 git 响应；用于 gitState === null 的任意帧采样 */
  blockGit?: boolean
}

/**
 * git 响应监听**必须在 goto 之前挂上**：无延迟时响应常在「等 ready 元素」期间就回来了，
 * 事后 waitForResponse 只会等到一个永远不来的第二次请求（实测 8 条超时全是这个竞态）。
 * 用例串行（layout project workers:1），模块级变量不会互相串。
 */
let pendingGitResponse: Promise<unknown> | null = null

/** 打开夹具场景；ready 元素出现 = 需求数据已落地（git 可能仍在途，正是首帧要测的状态）。 */
async function openRequirement(page: Page, id: string, view: View, opts: OpenOpts = {}) {
  // blockGit 场景故意让响应永不回来：挂了 waitForResponse 会在用例结束时留下
  // 一个 rejected promise（Playwright 记成用例失败），所以这里干脆不挂。
  pendingGitResponse = opts.blockGit
    ? null
    : page.waitForResponse(
        (r) => r.url().includes('/api/requirements/') && r.url().includes('/git') && r.status() === 200,
        { timeout: 12_000 },
      )
  if (opts.blockGit || opts.delayGitMs) {
    await page.route('**/api/requirements/*/git', async (route) => {
      if (opts.blockGit) {
        // 不 continue / 不 abort：请求停在半空，前端 refreshGit() 是 void，不阻塞首帧。
        await new Promise<void>(() => {})
        return
      }
      await new Promise<void>((r) => setTimeout(r, opts.delayGitMs ?? 800))
      await route.continue()
    })
  }
  await page.goto(`/__e2e/requirement/${id}?v=${view}`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('.ap-shell', { timeout: 15_000 })
  await page.waitForSelector(view === 'delivery' ? '.dlv .sum' : '.deliv .dv', { timeout: 15_000 })
}

/** 等 git 响应落地；返回时组件已把 gitStatus 写进 ref（Vue 下一帧生效，故再等一次断言）。 */
async function waitGit(_page: Page) {
  if (!pendingGitResponse) throw new Error('waitGit called before openRequirement')
  await pendingGitResponse
  pendingGitResponse = null
}

/** .metrics .mc 里按 <i> 标签取 value（结构：<i>{{k}}</i>{{ ' ' + v }}）。 */
async function chipValue(page: Page, label: string): Promise<string> {
  return page.evaluate((lb) => {
    const chips = [...document.querySelectorAll<HTMLElement>('.metrics .mc')]
    const chip = chips.find((c) => c.querySelector('i')?.textContent?.trim() === lb)
    if (!chip) return ''
    const i = chip.querySelector('i')!
    return (chip.textContent ?? '').slice((chip.textContent ?? '').indexOf(i.textContent ?? '') + (i.textContent ?? '').length)
  }, label)
}

// ---------------------------------------------------------------------------
// TK-10 · 合并 / 发布 / git 真值与拉取时机
// ---------------------------------------------------------------------------

test('AC-2.2 已合入真值：任务页「已合并」与交付页「已合入」一致', async ({ page }) => {
  await openRequirement(page, 'e2e-req-merged', 'tickets')
  await waitGit(page)
  const taskMerge = (await page.locator('.deliv .dv').nth(2).locator('b').innerText()).trim()
  expect(taskMerge).toBe('已合并')
  expect(taskMerge).not.toContain('未合并')

  await page.locator('.cvtab', { hasText: '交付' }).click()
  await expect(page).toHaveURL(/v=delivery/)
  await page.waitForSelector('.cvgcard .gh .hl')
  const header = (await page.locator('.cvgcard').nth(1).locator('.gh .hl').innerText()).trim()
  expect(header).toBe('已合入')
  const fine = (await page.locator('.cvgcard').nth(1).locator('.fine').first().innerText()).trim()
  expect(fine).toContain('没有待合内容')
  expect(fine).toContain('main')
  console.log(`[AC-2.2] PASS taskMerge=${taskMerge} deliveryHeader=${header} fine=${fine}`)
})

test('AC-2.3 git 读取中：首帧未知 → 收敛真值 → 2s 后不再读取中', async ({ page }) => {
  await openRequirement(page, 'e2e-req-merged', 'tickets', { delayGitMs: 1200 })
  const first = (await page.locator('.deliv .dv').nth(2).locator('b').innerText()).trim()
  expect(first, `首帧不应给「未合并」类结论，实际 ${first}`).not.toContain('未合并')
  expect(first).toMatch(/未知|读取中/)

  await waitGit(page)
  await expect(page.locator('.deliv .dv').nth(2).locator('b')).toHaveText('已合并', { timeout: 5_000 })
  await page.waitForTimeout(2_000)
  const settled = (await page.locator('.deliv .dv').nth(2).locator('b').innerText()).trim()
  expect(settled, '2s 后仍停在「读取中」').not.toContain('读取中')
  expect(settled).toBe('已合并')
  console.log(`[AC-2.3] PASS first=${first} settled=${settled} delay=1200ms`)
})

test('AC-2.4 任务页恰 4 格、唯一合并出口在交付页', async ({ page }) => {
  // 用「待合入」场景：已合入场景的交付页只显示「已在 main」，合并按钮本就不存在，
  // 量不到「唯一出口」这条判据。
  await openRequirement(page, 'e2e-req-pending', 'tickets')
  await waitGit(page)
  const cells = await page.locator('.deliv .dv').count()
  expect(cells, `合并发布格数应为 4，实际 ${cells}`).toBe(4)
  const labels = await page.locator('.deliv .dv .dl').allInnerTexts()
  expect(labels.map((x) => x.trim())).toEqual(['任务', '验收', '合并', '发布'])

  await page.locator('.cvtab', { hasText: '交付' }).click()
  await page.waitForSelector('.cvgcard')
  // 交付页是唯一合并出口：全页只有一枚「一键合入」按钮。
  const mergeButtons = page.locator('button', { hasText: '一键合入' })
  expect(await mergeButtons.count(), '合并出口必须唯一').toBe(1)
  console.log(`[AC-2.4] PASS cells=${cells} labels=${labels.join('/')} mergeButtons=1`)
})

test('AC-6.3 unknown 默认值只显示「未知 / 读取中」', async ({ page }) => {
  await openRequirement(page, 'e2e-req-pending', 'tickets', { blockGit: true })
  // git 永远不落地 ⇒ completion.merge/publish 恒为 unknown。
  await page.waitForTimeout(300)
  for (const idx of [2, 3]) {
    const text = (await page.locator('.deliv .dv').nth(idx).locator('b').innerText()).trim()
    expect(text, `第 ${idx} 格不应写「没有 / 未合并 / 未发布」，实际 ${text}`).not.toMatch(/没有|未合并|未发布/)
    expect(text).toMatch(/未知|读取中/)
  }
  console.log('[AC-6.3] PASS unknown cells = 未知 / 读取中 (no 未合并/未发布/没有)')
})

// ---------------------------------------------------------------------------
// TK-11 · AC=0 闸门与空态（bb2f5ab5 历史数据）
// ---------------------------------------------------------------------------

test('AC-3.1 AC=0 度量行无百分比且给出「无验收标准」', async ({ page }) => {
  await openRequirement(page, 'e2e-req-ac0', 'delivery')
  await waitGit(page)
  const v = await chipValue(page, '证据覆盖')
  expect(v, `证据覆盖值 ${v} 不应是百分比`).not.toMatch(/\d+\s*%/)
  expect(v).toContain('无验收标准')
  const metricsText = await page.locator('.metrics').innerText()
  expect(metricsText, '度量区不得出现任何百分比形式').not.toMatch(/\d+\s*%/)
  console.log(`[AC-3.1] PASS coverage="${v.trim()}" metricsHasPercent=false`)
})

test('AC-3.2 度量行标签与数字分离（<i> 标签 + 独立文本节点）', async ({ page }) => {
  await openRequirement(page, 'e2e-req-ac0', 'delivery')
  await waitGit(page)
  // waitGit 等的是 /git 响应到浏览器；metrics 与之并发、且 .metrics 是 v-if（数据落地才渲染）。
  // 数据尚未写入 ref 时 chips 为空是真实竞态（全量跑偶发红），改为等真实条件出现，不放宽阈值。
  await expect(page.locator('.metrics .mc').first()).toBeVisible()
  const chips = await page.locator('.metrics .mc').evaluateAll((els) =>
    els.map((el) => {
      const first = el.firstElementChild
      const text = el.textContent ?? ''
      const label = first?.textContent ?? ''
      return {
        tag: first?.tagName ?? '',
        label,
        glued: !/^\s/.test(text.slice(label.length)),
      }
    }),
  )
  expect(chips.length).toBeGreaterThan(0)
  for (const c of chips) {
    expect(c.tag, `标签元素应为 I，实际 ${c.tag}`).toBe('I')
    expect(c.glued, `「${c.label}」与数值粘连`).toBe(false)
  }
  const duration = await chipValue(page, '耗时')
  expect(duration).toContain('291 小时 46 分')
  console.log(`[AC-3.2] PASS chips=${chips.length} allTagI=true glued=0 duration="${duration.trim()}"`)
})

test('AC-3.4/3.5 票行「覆盖 acN」与 AC 清单同源', async ({ page }) => {
  // 清单外编号 AC-9.9 必须被过滤掉。
  await openRequirement(page, 'e2e-req-ac0', 'tickets')
  await waitGit(page)
  const smallTexts = await page.locator('.trow .tn small').allInnerTexts()
  const joined = smallTexts.join(' ')
  expect(joined, '清单为空时不得渲染任何「覆盖 acN」').not.toMatch(/覆盖\s*AC-\d/)

  // 有清单时：出现的编号逐一可在清单里找到。
  await page.goto('/__e2e/requirement/e2e-req-pending?v=tickets', { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('.trow .tn small')
  // .trow/.tn/<small> 由 tasks 落地就渲染，但「覆盖 AC-x.y」的文字依赖 outcome/acRows
  // 稍后一拍才写入（AC=0 票的 <small> 同样存在但无覆盖文字）。waitForSelector 只等节点存在，
  // 读早了 covered.length=0 —— 全量跑偶发红的根因。改为轮询真实断言目标，不放宽阈值、
  // 不加长固定 timeout。
  await expect
    .poll(async () => {
      const withList = await page.locator('.trow .tn small').allInnerTexts()
      return [...withList.join(' ').matchAll(/AC-\d+\.\d+/g)].length
    }, { message: '有清单时应渲染覆盖编号' })
    .toBeGreaterThan(0)
  const withList = await page.locator('.trow .tn small').allInnerTexts()
  const covered = [...withList.join(' ').matchAll(/AC-\d+\.\d+/g)].map((m) => m[0])
  for (const ac of covered) {
    expect(['AC-2.1', 'AC-2.2', 'AC-2.3']).toContain(ac)
  }
  console.log(`[AC-3.4/3.5] PASS ac0NoPhantom=true covered=${covered.join(',')}`)
})

test('AC-3.6 done + AC=0 历史数据不出现「全部完成 / 验收通过」', async ({ page }) => {
  await openRequirement(page, 'e2e-req-ac0', 'delivery')
  await waitGit(page)
  const body = await page.locator('body').innerText()
  expect(body, '不得出现「全部完成」').not.toContain('全部完成')
  expect(body, '不得出现「验收通过」').not.toContain('验收通过')
  const kv = (await page.locator('.kv .v').first().innerText()).trim()
  expect(kv).toBe('0 / 0')
  expect(body).toContain('0 条验收标准')
  console.log(`[AC-3.6] PASS kv=${kv} hasAllDone=false hasPassed=false explicitZero=true`)
})

test('AC-3.7 AC=0 时「一键合入」禁用、原因同源、导航不禁用', async ({ page }) => {
  await openRequirement(page, 'e2e-req-ac0', 'delivery')
  await waitGit(page)
  const mergeBtn = page.locator('button', { hasText: '一键合入' }).first()
  await expect(mergeBtn, 'AC=0 时一键合入必须禁用').toBeDisabled()
  const deliveryWhy = (await page.locator('.pb .why').first().innerText()).trim()

  await page.locator('.cvtab', { hasText: '任务' }).click()
  await page.waitForSelector('.deliv .dv small.why')
  const taskWhy = (await page.locator('.deliv .dv small.why').innerText()).trim()
  expect(taskWhy, '任务页与交付页原因必须同源').toBe(deliveryWhy)
  const nav = page.getByRole('button', { name: '合并到 main' })
  expect(await nav.isDisabled(), '导航按钮不设禁').toBe(false)
  console.log(`[AC-3.7] PASS mergeDisabled=true why="${taskWhy}" navEnabled=true`)
})

// ---------------------------------------------------------------------------
// TK-12 · 合并卡加载态四帧序列
// ---------------------------------------------------------------------------

test('AC-4.1 git 未落地时卡头任意帧都不写「不能合」', async ({ page }) => {
  await openRequirement(page, 'e2e-req-gitblocked', 'delivery', { blockGit: true })
  const samples: string[] = []
  for (let i = 0; i < 20; i++) {
    samples.push((await page.locator('.cvgcard').nth(1).locator('.gh .hl').innerText()).trim())
    await page.waitForTimeout(100)
  }
  expect(samples.length).toBe(20)
  expect(samples, `git 未落地帧出现「不能合」：${samples.join('|')}`).not.toContain('不能合')
  console.log(`[AC-4.1] PASS samples=20 distinct=${[...new Set(samples)].join('/')}`)
})

test('AC-4.2 加载帧卡头「读取中…」+ 中性 tone + 同屏提示', async ({ page }) => {
  await openRequirement(page, 'e2e-req-gitblocked', 'delivery', { blockGit: true })
  const header = (await page.locator('.cvgcard').nth(1).locator('.gh .hl').innerText()).trim()
  expect(header).toBe('读取中…')
  const tone = await page.locator('.cvgcard').nth(1).getAttribute('class')
  expect(tone, `加载帧不得取 hot tone，实际 ${tone}`).not.toContain('hot')
  const hint = (await page.locator('.cvgcard').nth(1).innerText()).trim()
  expect(hint).toContain('正在读仓库状态…')
  console.log(`[AC-4.2] PASS header=${header} tone="${tone}" hint=true`)
})

test('AC-4.3 gitBlocked 提示位于合并按钮上方', async ({ page }) => {
  await openRequirement(page, 'e2e-req-gitblocked', 'delivery')
  await waitGit(page)
  const card = page.locator('.cvgcard').nth(1)
  const why = card.locator('.why').first()
  await expect(why).toBeVisible()
  const geo = await page.evaluate(() => {
    const w = document.querySelectorAll('.cvgcard')[1]?.querySelector('.why')?.getBoundingClientRect()
    const b = [...(document.querySelectorAll('.cvgcard')[1]?.querySelectorAll('button') ?? [])]
      .find((x) => (x.textContent ?? '').includes('一键合入'))?.getBoundingClientRect()
    return w && b ? { whyBottom: Math.round(w.bottom), btnTop: Math.round(b.top) } : null
  })
  expect(geo).not.toBeNull()
  expect(geo!.whyBottom, `why.bottom=${geo!.whyBottom} 应 <= btn.top=${geo!.btnTop}`).toBeLessThanOrEqual(geo!.btnTop)
  console.log(`[AC-4.3] PASS whyBottom=${geo!.whyBottom} btnTop=${geo!.btnTop}`)
})

test('AC-4.4 git 落地后卡头收敛且首帧结论不残留', async ({ page }) => {
  await openRequirement(page, 'e2e-req-merged', 'delivery', { delayGitMs: 1200 })
  const first = (await page.locator('.cvgcard').nth(1).locator('.gh .hl').innerText()).trim()
  expect(first).toBe('读取中…')
  await waitGit(page)
  await expect(page.locator('.cvgcard').nth(1).locator('.gh .hl')).toHaveText('已合入', { timeout: 5_000 })
  await page.waitForTimeout(2_000)
  const settled = (await page.locator('.cvgcard').nth(1).locator('.gh .hl').innerText()).trim()
  expect(settled, '首帧「读取中…」残留').not.toContain('读取中')
  expect(settled).toBe('已合入')
  console.log(`[AC-4.4] PASS first=${first} settled=${settled}`)
})
