#!/usr/bin/env node
// 员工 P1-A / TK-19 · 记忆 tab 真机 e2e（AC-12.1）
//
// 覆盖：文件列表与空态、## 章节编辑保存回读一致、多匹配歧义与无匹配拒绝写入、
// 关键词检索（命中 / 无命中）、导出 ZIP、导入干跑 preview 分类（create/update/skip，
// 未确认不写）与确认应用；六项断言探针 [data-testid="memory-files"]。
// 隔离纪律：独立 PIEQI_HOME + 端口 3214 跑真实 pieqi 二进制，不连 :3000、不读写 ~/.pieqi。
// 用法：node web/e2e/employees-memory.spec.mjs

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { launchE2EBrowser } from './lib/isolated-host.mjs'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  startServer,
  overflow,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3214)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-memory-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-memory-proj'))
const BOT = 'e2e-mem'
const EMPTY_BOT = 'e2e-mem-empty'

const { check, finish } = makeChecker('[memory] ')

const SOUL_INITIAL = '## 人设\n你是数据问答员工。\n\n## 职责\n只答可溯源数字。\n'
const PROFILE_DUP = '## 人设\nA 版本\n\n## 人设\nB 版本\n'
const MEMORY_INITIAL = '## TEAM\n团队规则：数字必须带来源\n'
const DAILY_INITIAL = '- 今天聊了自选股\n'

function seedMemoryFiles(home) {
  const root = join(home, 'bots', BOT, 'memory')
  mkdirSync(join(root, 'memory'), { recursive: true })
  writeFileSync(join(root, 'SOUL.md'), SOUL_INITIAL)
  writeFileSync(join(root, 'PROFILE.md'), PROFILE_DUP)
  writeFileSync(join(root, 'MEMORY.md'), MEMORY_INITIAL)
  writeFileSync(join(root, 'memory', '2026-12-29.md'), DAILY_INITIAL)
}

async function apiGet(base, path) {
  const res = await fetch(`${base}${path}`)
  const text = await res.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    /* 非 JSON */
  }
  return { status: res.status, json, text }
}

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, '记忆编辑 · 小派'), defaultBot(EMPTY_BOT, '空记忆 · 小空')],
  })
  seedMemoryFiles(HOME)

  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    // API 面先确认夹具形状（列表四类文件、空 bot 空列表）。
    const listApi = await apiGet(base, `/api/bots/${BOT}/memory`)
    const listNames = (listApi.json?.files ?? []).map((f) => f.name)
    const listEmpty = await apiGet(base, `/api/bots/${EMPTY_BOT}/memory`)
    check(
      'AC-12.1',
      listApi.status === 200 &&
        ['SOUL.md', 'PROFILE.md', 'MEMORY.md', 'memory/2026-12-29.md'].every((n) => listNames.includes(n)) &&
        listEmpty.json?.empty === true &&
        (listEmpty.json?.files ?? []).length === 0,
      `API 列表=${listNames.join(',')} 空态=${listEmpty.json?.empty}`,
    )

    browser = await launchE2EBrowser({ headless: true })
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    // 章节歧义 / 无匹配会真实返回 409 / 404（预期拒绝）；只豁免这两步的浏览器资源报错。
    let expectSectionReject = false
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() !== 'error') return
      const t = m.text()
      if (expectSectionReject && /Failed to load resource: the server responded with a status of (409|404)/.test(t)) return
      pageErrors.push(t)
    })

    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-memory"]').click()
    await page.locator('[data-testid="memory-files"]').waitFor()
    await page.locator('[data-testid="mem-file-row"]').first().waitFor()

    // 1) 文件列表：四类文件可见、文件标签与选中态。
    const fileRowsText = (await page.locator('[data-testid="memory-files"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-12.1',
      ['SOUL.md', 'PROFILE.md', 'MEMORY.md', 'memory/2026-12-29.md'].every((n) => fileRowsText.includes(n)),
      `文件列表显示=${fileRowsText.slice(0, 160)}`,
    )
    await page.waitForFunction(
      () => document.querySelector('[data-testid="mem-file-label"]')?.textContent?.includes('SOUL.md'),
    )
    check(
      'AC-12.1',
      (await page.locator('[data-testid="mem-heading"]').inputValue()) === '人设' &&
        (await page.locator('[data-testid="mem-editor"]').inputValue()).includes('你是数据问答员工'),
      '默认选中 SOUL.md 并载入首个 ## 章节',
    )

    // 2) 空态：无记忆文件的员工显示明确空态。
    await page.locator('[data-testid="emp-back"]').click()
    await page.locator(`[data-testid="emp-row-${EMPTY_BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-memory"]').click()
    await page.locator('[data-testid="memory-empty"]').waitFor()
    const emptyText = (await page.locator('[data-testid="memory-empty"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-12.1',
      emptyText.includes('还没有记忆文件') && (await page.locator('[data-testid="memory-files"]').count()) === 0,
      `空态文案=${emptyText}`,
    )

    // 回到有记忆的员工。
    await page.locator('[data-testid="emp-back"]').click()
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-tab-memory"]').click()
    await page.locator('[data-testid="memory-files"]').waitFor()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="mem-file-label"]')?.textContent?.includes('SOUL.md'),
    )

    // 3) 章节编辑：切到「职责」章节，修改保存，回读一致且其他章节不动。
    await page.locator('[data-testid="mem-section-chip"][data-heading="职责"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="mem-editor"]')?.value.includes('只答可溯源数字'),
    )
    const newSection = '## 职责\n只答可溯源数字，并附上数据来源。\n'
    await page.locator('[data-testid="mem-editor"]').fill(newSection)
    await page.locator('[data-testid="mem-save"]').click()
    await page.locator('[data-testid="mem-save-msg"]').waitFor()
    const saveMsg = (await page.locator('[data-testid="mem-save-msg"]').textContent()).replace(/\s+/g, ' ')
    const soulAfterSave = await apiGet(base, `/api/bots/${BOT}/memory/file?name=SOUL.md`)
    const soulSections = soulAfterSave.json?.sections ?? []
    const duty = soulSections.find((s) => s.heading === '职责')
    const persona = soulSections.find((s) => s.heading === '人设')
    const editorAfterSave = await page.locator('[data-testid="mem-editor"]').inputValue()
    check(
      'AC-12.1',
      saveMsg.includes('已保存并回读一致') &&
        soulAfterSave.json?.content?.includes('并附上数据来源') &&
        duty?.text?.trim() === newSection.trim() &&
        editorAfterSave.trim() === newSection.trim() &&
        persona?.text?.includes('你是数据问答员工'),
      `保存回读一致：msg=${saveMsg} GET 含新内容=${soulAfterSave.json?.content?.includes('并附上数据来源')} 其余章节不动=${persona?.text?.includes('你是数据问答员工')}`,
    )

    // 4) 多匹配歧义冲突：PROFILE.md 有两个 ## 人设，保存必须拒绝且文件不变。
    await page.locator('[data-testid="mem-file-row"][data-file="PROFILE.md"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="mem-file-label"]')?.textContent?.includes('PROFILE.md'),
    )
    await page.waitForFunction(
      () => document.querySelector('[data-testid="mem-heading-hint"]')?.textContent?.includes('匹配 2 处'),
    )
    const hintText = (await page.locator('[data-testid="mem-heading-hint"]').textContent()).replace(/\s+/g, ' ')
    await page.locator('[data-testid="mem-editor"]').fill('## 人设\n被覆盖的 C\n')
    expectSectionReject = true
    await page.locator('[data-testid="mem-save"]').click()
    await page.locator('[data-testid="mem-error"]').waitFor()
    expectSectionReject = false
    const ambigErr = (await page.locator('[data-testid="mem-error"]').textContent()).replace(/\s+/g, ' ')
    const profileAfterAmbig = await apiGet(base, `/api/bots/${BOT}/memory/file?name=PROFILE.md`)
    check(
      'AC-12.1',
      hintText.includes('歧义冲突') &&
        ambigErr.includes('歧义冲突') &&
        ambigErr.includes('拒绝写入') &&
        profileAfterAmbig.json?.content === PROFILE_DUP,
      `多匹配拒绝：hint=${hintText} err=${ambigErr} 文件未改=${profileAfterAmbig.json?.content === PROFILE_DUP}`,
    )

    // 5) 无匹配章节：自由输入不存在的标题，保存同样拒绝且文件不变。
    await page.locator('[data-testid="mem-heading"]').fill('不存在的章节')
    expectSectionReject = true
    await page.locator('[data-testid="mem-save"]').click()
    await page.locator('[data-testid="mem-error"]').waitFor()
    expectSectionReject = false
    const missingErr = (await page.locator('[data-testid="mem-error"]').textContent()).replace(/\s+/g, ' ')
    const profileAfterMissing = await apiGet(base, `/api/bots/${BOT}/memory/file?name=PROFILE.md`)
    check(
      'AC-12.1',
      missingErr.includes('无匹配章节') &&
        missingErr.includes('拒绝写入') &&
        profileAfterMissing.json?.content === PROFILE_DUP,
      `无匹配拒绝：err=${missingErr} 文件未改=${profileAfterMissing.json?.content === PROFILE_DUP}`,
    )

    // 6) 关键词检索：命中带文件名+行号+片段+相关度；无命中明确空态。
    await page.locator('[data-testid="mem-search-input"]').fill('数据来源')
    await page.locator('[data-testid="mem-search-btn"]').click()
    await page.locator('[data-testid="mem-search-hit"]').first().waitFor()
    const hitText = (await page.locator('[data-testid="mem-search-hit"]').first().textContent()).replace(/\s+/g, ' ')
    check(
      'AC-12.1',
      hitText.includes('SOUL.md:') && hitText.includes('数据来源') && hitText.includes('相关度'),
      `检索命中=${hitText.slice(0, 120)}`,
    )
    await page.locator('[data-testid="mem-search-input"]').fill('不存在关键词xyz')
    await page.locator('[data-testid="mem-search-btn"]').click()
    await page.locator('[data-testid="mem-search-empty"]').waitFor()
    const searchEmptyText = (await page.locator('[data-testid="mem-search-empty"]').textContent()).replace(/\s+/g, ' ')
    check('AC-12.1', searchEmptyText.includes('无命中'), `检索无命中空态=${searchEmptyText}`)

    // 7) 导出 ZIP：真实触发下载，文件头为 PK。
    const [download] = await Promise.all([
      page.waitForEvent('download'),
      page.locator('[data-testid="mem-export"]').click(),
    ])
    const zipPath = resolve(join(HOME, 'downloads', 'memory.zip'))
    mkdirSync(join(HOME, 'downloads'), { recursive: true })
    await download.saveAs(zipPath)
    const zipHead = readFileSync(zipPath).subarray(0, 2).toString('latin1')
    const zipSize = readFileSync(zipPath).length
    check(
      'AC-12.1',
      /\.zip$/i.test(download.suggestedFilename()) && zipHead === 'PK' && zipSize > 0,
      `导出文件名=${download.suggestedFilename()} size=${zipSize} 头=${zipHead}`,
    )

    // 8) 导入干跑：分类 create/update/skip，未确认前不写；确认后原子应用。
    const memoryBefore = (await apiGet(base, `/api/bots/${BOT}/memory/file?name=MEMORY.md`)).json?.content ?? ''
    const importPayload = {
      files: [
        { name: 'SOUL.md', content: '## 人设\n更新后的人设\n\n## 职责\n只答可溯源数字，并附上数据来源。\n' },
        { name: 'memory/2026-12-30.md', content: '- 新一天笔记\n' },
        { name: 'MEMORY.md', content: memoryBefore },
        { name: '../escape.md', content: 'bad' },
      ],
    }
    await page.locator('[data-testid="mem-import-open"]').click()
    await page.locator('[data-testid="mem-import-modal"]').waitFor()
    await page.locator('[data-testid="mem-import-payload"]').fill(JSON.stringify(importPayload))
    await page.locator('[data-testid="mem-import-preview-btn"]').click()
    await page.locator('[data-testid="mem-import-preview"]').waitFor()
    const countsText = (await page.locator('[data-testid="mem-import-counts"]').textContent()).replace(/\s+/g, ' ')
    const itemActions = await page
      .locator('[data-testid="mem-import-item"]')
      .evaluateAll((els) => els.map((el) => `${el.getAttribute('data-action')}:${el.textContent.replace(/\s+/g, ' ').trim()}`))
    const soulBeforeApply = await apiGet(base, `/api/bots/${BOT}/memory/file?name=SOUL.md`)
    const createdBeforeApply = await apiGet(base, `/api/bots/${BOT}/memory/file?name=memory/2026-12-30.md`)
    check(
      'AC-12.1',
      countsText.includes('新建 1') &&
        countsText.includes('覆盖 1') &&
        countsText.includes('跳过 2') &&
        itemActions.some((t) => t.startsWith('create:') && t.includes('memory/2026-12-30.md')) &&
        itemActions.some((t) => t.startsWith('update:') && t.includes('SOUL.md')) &&
        itemActions.some((t) => t.startsWith('skip:') && t.includes('../escape.md')) &&
        !soulBeforeApply.json?.content?.includes('更新后的人设') &&
        createdBeforeApply.status === 404,
      `干跑分类=${countsText} 未确认不写：SOUL 未改=${!soulBeforeApply.json?.content?.includes('更新后的人设')} 新文件不存在=${createdBeforeApply.status === 404}`,
    )

    await page.locator('[data-testid="mem-import-apply"]').click()
    await page.locator('[data-testid="mem-import-applied"]').waitFor()
    const appliedText = (await page.locator('[data-testid="mem-import-applied"]').textContent()).replace(/\s+/g, ' ')
    const soulAfterApply = await apiGet(base, `/api/bots/${BOT}/memory/file?name=SOUL.md`)
    const dailyAfterApply = await apiGet(base, `/api/bots/${BOT}/memory/file?name=memory/2026-12-30.md`)
    const listAfterApply = await apiGet(base, `/api/bots/${BOT}/memory`)
    check(
      'AC-12.1',
      appliedText.includes('已应用：写入 2 个文件') &&
        soulAfterApply.json?.content?.includes('更新后的人设') &&
        dailyAfterApply.json?.content?.includes('新一天笔记') &&
        (listAfterApply.json?.files ?? []).some((f) => f.name === 'memory/2026-12-30.md'),
      `确认应用=${appliedText} SOUL 已更新=${soulAfterApply.json?.content?.includes('更新后的人设')} 每日笔记已建=${dailyAfterApply.json?.content?.includes('新一天笔记')}`,
    )
    await page.locator('[data-testid="mem-import-close"]').click()
    await page.locator('[data-testid="mem-import-modal"]').waitFor({ state: 'hidden' })
    const rowsAfterApply = (await page.locator('[data-testid="memory-files"]').textContent()).replace(/\s+/g, ' ')
    check(
      'AC-12.1',
      rowsAfterApply.includes('memory/2026-12-30.md'),
      `应用后列表出现新每日笔记=${rowsAfterApply.slice(0, 160)}`,
    )

    // 切回 SOUL.md 确认编辑器展示导入后的新内容。
    await page.locator('[data-testid="mem-file-row"][data-file="SOUL.md"]').click()
    await page.waitForFunction(
      () => document.querySelector('[data-testid="mem-editor"]')?.value.includes('更新后的人设'),
    )
    check('AC-12.1', true, '切换文件后编辑器展示导入后的 SOUL.md 章节内容')

    // 布局：1366 与 390 均无横向溢出；无 JS/控制台错误。
    const ov1366 = await overflow(page)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.waitForTimeout(200)
    const ov390 = await overflow(page)
    check(
      'AC-12.1',
      ov1366.doc === 0 && ov1366.body === 0 && ov390.doc === 0 && ov390.body === 0,
      `无横向溢出 1366=${JSON.stringify(ov1366)} 390=${JSON.stringify(ov390)}`,
    )
    check('JS-0', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)

    await ctx.close()
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  return finish()
}

main()
  .then((code) => process.exit(code))
  .catch((e) => {
    console.error('[memory] 环境/启动失败:', e)
    process.exit(2)
  })
