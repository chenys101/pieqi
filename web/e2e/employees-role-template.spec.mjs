#!/usr/bin/env node
// 员工 P1-C / TK-12 · 角色模板选择器真机 e2e（AC-20.1 / AC-20.2）
//
// 覆盖：3 模板下发、手改提示词覆盖前统一 confirm-dialog、取消覆盖不变、
// 取消配置回滚模板、保存回显、未知模板 400 不落盘。
// 隔离纪律：独立 PIEQI_HOME + 端口 3211 跑真实 pieqi 二进制。
// 用法：node web/e2e/employees-role-template.spec.mjs

import { join, resolve } from 'node:path'
import { chromium } from '@playwright/test'
import {
  ROOT,
  makeChecker,
  defaultBot,
  seedHome,
  startServer,
} from './lib/employees-harness.mjs'

const PORT = Number(process.env.PIEQI_SERVER_PORT || 3211)
const HOME = resolve(join(ROOT, 'build', '.e2e-employees-role-home'))
const PROJ = resolve(join(ROOT, 'build', '.e2e-employees-role-proj'))
const BOT = 'e2e-tpl'
const CUSTOM_PROMPT = '只答可溯源数字'

const { check, finish } = makeChecker('[role-template] ')

async function main() {
  seedHome({
    home: HOME,
    port: PORT,
    proj: PROJ,
    bots: [defaultBot(BOT, '角色模板 · 小派', { sys_prompt: CUSTOM_PROMPT })],
  })
  let srv
  let browser
  try {
    srv = await startServer({ home: HOME, port: PORT })
    const base = srv.base

    const tplRes = await (await fetch(`${base}/api/bots/role-templates`)).json()
    const templates = tplRes.templates ?? []
    const byId = Object.fromEntries(templates.map((t) => [t.id, t]))
    check(
      'AC-20.1',
      templates.length === 3 &&
        ['qa', 'review', 'req'].every((id) => !!byId[id]) &&
        templates.every((t) => ['## 人设', '## 职责', '## 工具引导'].every((h) => t.prompt.includes(h))),
      `模板=${templates.map((t) => t.id + ':' + t.name).join('/')}`,
    )

    // 未知模板 400 且不落盘。
    let r = await fetch(`${base}/api/bots/${BOT}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role_template: 'no-such-template' }),
    })
    const afterUnknown = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check('AC-20.2', r.status === 400 && afterUnknown.sys_prompt === CUSTOM_PROMPT, `未知模板 status=${r.status} 不落盘`)

    browser = await chromium.launch({ channel: 'chrome', headless: true })
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } })
    const page = await ctx.newPage()
    const pageErrors = []
    page.on('pageerror', (e) => pageErrors.push(String(e)))
    page.on('console', (m) => {
      if (m.type() === 'error') pageErrors.push(m.text())
    })

    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.waitForFunction(() => document.querySelector('[data-testid="emp-prompt"]')?.value.length > 0)
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="role-template"] option').length >= 4,
    )

    const select = page.locator('[data-testid="role-template"]')
    const promptEl = page.locator('[data-testid="emp-prompt"]')
    const dialog = page.locator('[data-testid="confirm-dialog"]')

    const optTexts = await select.locator('option').allTextContents()
    check(
      'AC-20.1',
      optTexts.some((t) => t.includes('数据问答')) &&
        optTexts.some((t) => t.includes('代码审查')) &&
        optTexts.some((t) => t.includes('需求助手')),
      `选择器选项=${optTexts.join(' | ')}`,
    )
    check('AC-20.2', (await promptEl.inputValue()) === CUSTOM_PROMPT && (await select.inputValue()) === '', '初始自定义提示词回显为未选模板')

    // 覆盖前必须 confirm-dialog；取消后提示词不变、模板选择回到自定义。
    await select.selectOption('qa')
    await dialog.waitFor({ state: 'visible' })
    check(
      'AC-20.2',
      (await dialog.locator('[data-testid="cfm-ok"]').count()) === 1 &&
        (await dialog.locator('[data-testid="cfm-cancel"]').count()) === 1,
      '覆盖提示词前出现统一 confirm-dialog（cfm-ok / cfm-cancel）',
    )
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check('AC-20.2', (await promptEl.inputValue()) === CUSTOM_PROMPT, '取消覆盖后提示词不变')
    check('AC-20.2', (await select.inputValue()) === '', '取消覆盖后模板选择回退为自定义')
    const stillCustom = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check('AC-20.2', stillCustom.sys_prompt === CUSTOM_PROMPT, '取消覆盖未落盘')

    // 确认覆盖 → 草稿变为模板全文，但未保存前不落盘。
    await select.selectOption('qa')
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check('AC-20.1', (await promptEl.inputValue()) === byId.qa.prompt, '选用模板落到草稿提示词（含三段全文）')
    check('AC-20.2', (await select.inputValue()) === 'qa', '草稿模板选择回显 qa')
    check('AC-20.2', (await page.locator('[data-testid="emp-config-draft"]').getAttribute('data-dirty')) === 'true', '模板覆盖进入草稿未保存态')
    const beforeSave = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check('AC-20.2', beforeSave.sys_prompt === CUSTOM_PROMPT, '保存前模板覆盖不落盘')

    // 取消配置 → 模板覆盖随草稿回滚。
    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('已还原为已保存配置'))
    check('AC-20.2', (await promptEl.inputValue()) === CUSTOM_PROMPT, '取消配置回滚模板覆盖提示词')
    check('AC-20.2', (await select.inputValue()) === '', '取消配置回滚模板选择')

    // 保存模板 → 落盘 + 刷新后回显。
    await select.selectOption('qa')
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    await page.locator('[data-testid="emp-save"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('配置已保存'))
    const afterSave = await (await fetch(`${base}/api/bots/${BOT}/prompt`)).json()
    check('AC-20.2', afterSave.sys_prompt === byId.qa.prompt, '保存模板全文落到 SysPrompt')

    await page.reload({ waitUntil: 'networkidle' })
    await page.locator(`[data-testid="emp-row-${BOT}"]`).click()
    await page.locator('[data-testid="emp-config-draft"]').waitFor()
    await page.waitForFunction(
      (expected) => document.querySelector('[data-testid="emp-prompt"]')?.value === expected,
      byId.qa.prompt,
    )
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="role-template"] option').length >= 4,
    )
    check('AC-20.2', (await select.inputValue()) === 'qa', '刷新后模板选择回显 qa（保存回显）')

    // 手改提示词后再选另一个模板 → 仍需确认；取消覆盖不变；确认后替换；取消配置回滚已保存 qa。
    await promptEl.fill((await promptEl.inputValue()) + '\n手改补充')
    check('AC-20.2', (await select.inputValue()) === '', '手改提示词后回显为自定义')
    await select.selectOption('review')
    await dialog.waitFor({ state: 'visible' })
    const manualPrompt = await promptEl.inputValue()
    await dialog.locator('[data-testid="cfm-cancel"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check('AC-20.2', (await promptEl.inputValue()) === manualPrompt, '手改提示词取消覆盖后保持不变')

    await select.selectOption('review')
    await dialog.waitFor({ state: 'visible' })
    await dialog.locator('[data-testid="cfm-ok"]').click()
    await dialog.waitFor({ state: 'hidden' })
    check('AC-20.1', (await promptEl.inputValue()) === byId.review.prompt, '手改后确认覆盖为代码审查模板')

    await page.locator('[data-testid="emp-config-cancel"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('已还原为已保存配置'))
    check('AC-20.2', (await promptEl.inputValue()) === byId.qa.prompt && (await select.inputValue()) === 'qa', '取消配置回滚为已保存 qa 模板')

    // 新建员工也可一键选用模板（落到 SysPrompt）。
    await page.goto(`${base}/employees`, { waitUntil: 'networkidle' })
    await page.locator('[data-testid="emp-new"]').click()
    await page.locator('input[aria-label="员工名称"]').fill('新建模板员工')
    await page.waitForFunction(
      () => document.querySelectorAll('[data-testid="role-template"] option').length >= 4,
    )
    await page.locator('[data-testid="role-template"]').selectOption('req')
    await page.locator('[data-testid="emp-create-submit"]').click()
    await page.waitForFunction(() => document.body.innerText.includes('已创建'))
    const createdBots = (await (await fetch(`${base}/api/bots`)).json()).bots
    const created = createdBots.find((b) => b.name === '新建模板员工')
    const createdPrompt = created
      ? await (await fetch(`${base}/api/bots/${created.id}/prompt`)).json()
      : { sys_prompt: '' }
    check(
      'AC-20.1',
      !!created && createdPrompt.sys_prompt === byId.req.prompt,
      `新建员工选用模板落到 SysPrompt name=${created?.name ?? 'missing'} promptLen=${createdPrompt.sys_prompt.length}`,
    )

    const ov = await page.evaluate(() => ({
      doc: document.documentElement.scrollWidth - window.innerWidth,
      body: document.body.scrollWidth - window.innerWidth,
    }))
    check('AC-20.2', ov.doc <= 0 && ov.body <= 0, `1366 配置页无横向溢出=${JSON.stringify(ov)}`)
    check('AC-20.2', pageErrors.length === 0, `页面 JS 异常/控制台错误=${pageErrors.length}${pageErrors.length ? ': ' + pageErrors.slice(0, 3).join(' | ') : ''}`)
  } finally {
    if (browser) await browser.close()
    if (srv) srv.child.kill()
  }
  process.exit(finish())
}

main().catch((e) => {
  console.error('[employees-role-template] 环境/启动失败:', e.message)
  process.exit(2)
})
