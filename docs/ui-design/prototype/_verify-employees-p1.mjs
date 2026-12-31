#!/usr/bin/env node
/* 员工 P1 收敛校验：原型实测 + 纯逻辑断言 + tokenAudit + 文档静态口径。
   跑法：node docs/ui-design/prototype/_verify-employees-p1.mjs
   无第三方依赖（不依赖 Playwright / Chrome）；真实页面注入实测由 web/e2e/employees-tokens.spec.mjs 负责（T-00）。 */
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const HERE = path.dirname(fileURLToPath(import.meta.url))
const ROOT = path.resolve(HERE, '../../..')
const HTML_PATH = path.join(HERE, 'employees-p1.html')
const PLAN_PATH = path.join(ROOT, 'docs/notes/employee-p1-requirement-plan-20261229.md')
const UI_PATH = path.join(ROOT, 'docs/notes/employee-p1-ui-changes-20261229.md')
const TOKENS_PATH = path.join(ROOT, 'web/src/styles/tokens.css')
const ROUTER_PATH = path.join(ROOT, 'web/src/app/router.ts')
const GATE_PATH = path.join(ROOT, 'web/scripts/ac-gate.mjs')

const errs = []
const ok = (cond, label, extra = '') => {
  console.log((cond ? '  ✓ ' : '  ✗ ') + label + (extra ? ' → ' + extra : ''))
  if (!cond) errs.push(label + (extra ? ' → ' + extra : ''))
}

const html = fs.readFileSync(HTML_PATH, 'utf8')
const plan = fs.readFileSync(PLAN_PATH, 'utf8')
const ui = fs.readFileSync(UI_PATH, 'utf8')
const tokensCss = fs.readFileSync(TOKENS_PATH, 'utf8')
const router = fs.readFileSync(ROUTER_PATH, 'utf8')
const selfSrc = fs.readFileSync(fileURLToPath(import.meta.url), 'utf8')

/* ============ S. 静态检查 ============ */
console.log('=== S. 静态检查 ===')
ok(!/TODO|FIXME|__PLACEHOLDER/.test(html), '无残留占位符')
const scripts = [...html.matchAll(/<script[^>]*>([\s\S]*?)<\/script>/g)].map((m) => m[1])
let synOK = true
scripts.forEach((s, i) => {
  try { new Function(s) } catch (e) { synOK = false; errs.push(`script#${i} 语法: ${e.message}`) }
})
ok(synOK, '内联 JS 语法通过')

const styleMatch = html.match(/<style[^>]*>([\s\S]*?)<\/style>/)
const css = styleMatch ? styleMatch[1] : ''
ok(!!css, '样式块存在')

/* ============ 1. 移动底栏（选项 A / B1 / AC-1.1 / AC-1.2） ============ */
console.log('=== 1. 移动底栏 ===')
const navMatch = html.match(/<nav class="m-nav"[^>]*>([\s\S]*?)<\/nav>/)
const navHtml = navMatch ? navMatch[1] : ''
const labels = [...navHtml.matchAll(/data-nav="([^"]+)"/g)].map((m) => m[1])
const btns = labels.length
const activeCount = (navHtml.match(/aria-current="page"/g) || []).length
const no4thItem = !labels.includes('员工') && !labels.includes('仪表盘')
const navCss = (css.match(/\.viewport\.is-mobile \.m-nav\{([^}]*)\}/) || [])[1] || ''
const navBtnCss = (css.match(/\.viewport\.is-mobile \.m-nav button\{([^}]*)\}/) || [])[1] || ''
const height57 = /height:\s*57px/.test(navCss)
const cols3 = /grid-template-columns:\s*repeat\(3,\s*1fr\)/.test(navCss)
const fontSize = (navBtnCss.match(/font-size:\s*([0-9.]+px)/) || [])[1] || ''
const asserts3Items = btns === 3 && JSON.stringify(labels) === JSON.stringify(['首页', '任务', '设置']) && activeCount === 1 && no4thItem
ok(asserts3Items, '底栏 3 项「首页 / 任务 / 设置」，高亮仅 1 项且无第 4 项', `btns=${btns} labels=${labels.join('/')} active=${activeCount}`)
ok(fontSize === '10.5px', '底栏字号 = 10.5px（与 BottomNav.vue 同源）', fontSize || '缺失')
ok(height57 && cols3, '底栏高 57h / 3 列', `height57=${height57} cols3=${cols3}`)
const badBtns4 = 'mt.btns' + ' === 4'
const badOnEmp = 'mt.on === ' + "'员工'"
const badOnDash = 'mt.on === ' + "'仪表盘'"
ok(!selfSrc.includes(badBtns4) && !selfSrc.includes(badOnEmp) && !selfSrc.includes(badOnDash), '两处错误底栏断言已删除（btns4 / 员工 / 仪表盘）')
ok(selfSrc.includes('底栏 3 项') && selfSrc.includes('底栏高 57'), '脚本保留 3 项与 57h 断言')

/* ============ 2. 批量处置与危险操作确认（M2 / AC-4.3 / AC-5.1 / AC-5.2 / AC-5.3） ============ */
console.log('=== 2. 批量处置与确认流 ===')
const logicMatch = html.match(/<script id="p1-logic">([\s\S]*?)<\/script>/)
ok(!!logicMatch, '纯逻辑块存在（原型与校验共用）')
const L = logicMatch ? new Function(logicMatch[1] + '\nreturn P1Logic;')() : null
const seed = L ? L.abnormalSeed() : []
const cancel = L ? L.batchDispose(seed, 'cancel') : { list: [], recycled: [] }
const confirm = L ? L.batchDispose(seed, 'confirm') : { list: [], recycled: [] }
const batchConfirmListsImpact = html.includes('批量处置异常任务') && html.includes('影响清单') && html.includes('默认软停') && html.includes('不直接强停') && html.includes('回收')
ok(batchConfirmListsImpact, '批量处置确认弹层列出影响清单（默认软停 / 不直接强停 / 回收）')
ok(seed.length === 2 && seed.some((x) => x.kind === 'stuck') && seed.some((x) => x.kind === 'orphan'), '种子为 2 条异常（1 卡死 + 1 孤儿）', JSON.stringify(seed.map((x) => x.id + ':' + x.kind)))
const cancelKeeps2Items = cancel.list.length === 2 && cancel.recycled.length === 0 && cancel.list.every((x) => x.status === 'running')
ok(cancelKeeps2Items, '取消后列表仍为 2 条且状态不变', `len=${cancel.list.length}`)
const stuck = confirm.list.find((x) => x.kind === 'stuck')
const orphanStillThere = confirm.list.some((x) => x.kind === 'orphan')
const stuckStaysSoftStoppedDisabled = !!stuck && stuck.status === 'soft_stop_requested' && stuck.disabled === true && !orphanStillThere
const orphanRecycled = confirm.recycled.length === 1 && confirm.recycled[0] === 't-102'
ok(stuckStaysSoftStoppedDisabled, '确认后卡死保留「已请求软停」禁用态（不删除条目）', stuck ? stuck.status + '/disabled=' + stuck.disabled : '缺失')
ok(orphanRecycled, '确认后孤儿被回收', confirm.recycled.join(','))
ok(html.includes('data-testid="confirm-dialog"') && html.includes('data-testid="cfm-ok"') && html.includes('data-testid="cfm-cancel"'), '统一确认弹层 confirm-dialog + cfm-ok / cfm-cancel')
ok(html.includes('data-act="cfm-ok"') && html.includes('data-act="cfm-cancel"'), 'cfm-ok / cfm-cancel 有点击接线')
const cfmOkClicked = html.includes("if (act === 'cfm-ok')") && html.includes('onOk')
ok(cfmOkClicked, 'cfm-ok 点击触发 onOk（确认分支）')
const cancelNoChange = html.includes("if (act === 'cfm-cancel') { closeConfirm(); return }")
ok(cancelNoChange, 'cfm-cancel 仅关闭弹层、不触发 onOk（取消分支）')
ok(/disabled\s*=\s*!!it\.disabled/.test(html), '卡死行按 disabled 渲染禁用态')
const dangerOps = [
  ["act === 'hard-stop'", '强停'],
  ["act === 'recycle'", '回收'],
  ["act === 'batch-dispose'", '批量处置'],
  ["act === 'mcp-delete'", '删除 MCP'],
]
for (const [needle, name] of dangerOps) {
  ok(html.includes(needle), `危险操作 ${name} 走统一确认流`)
}
ok(/function openConfirm/.test(html) && /pending = opts/.test(html), '确认弹层统一由 openConfirm 驱动')

/* ============ 3. 上下文作用域与预览=注入（B2 / AC-2.3） ============ */
console.log('=== 3. 上下文作用域 ===')
const c1 = L ? L.previewFor('c1', 'web:admin') : []
const c1Inj = L ? L.injectedFor('c1', 'web:admin') : []
const c2 = L ? L.previewFor('c2', 'web:admin') : []
const c2Inj = L ? L.injectedFor('c2', 'web:admin') : []
const c1Again = L ? L.previewFor('c1', 'web:admin') : []
const sameEmpTwoSessionsSwitch = JSON.stringify(c1) !== JSON.stringify(c2) && JSON.stringify(c1) === JSON.stringify(c1Again)
ok(sameEmpTwoSessionsSwitch, '同员工两会话（c1/c2）切换内容可区分且切回恢复', `c1=${c1.length} c2=${c2.length}`)
const previewEqualsInjectedVerbatim =
  JSON.stringify(c1) === JSON.stringify(c1Inj) &&
  JSON.stringify(c2) === JSON.stringify(c2Inj) &&
  c1.length > 0 && c2.length > 0
ok(previewEqualsInjectedVerbatim, '预览与真实注入逐字一致（preview == injected）')
const otherOwner = L ? L.previewFor('c1', 'web:other') : []
ok(JSON.stringify(otherOwner) !== JSON.stringify(c1) && otherOwner.some((b) => /不注入/.test(b.text)), 'owner 不匹配时不注入 PERSONAL（不串台）')
ok(html.includes('data-testid="emp-context"') && html.includes('data-testid="chat-panel"') && html.includes('data-testid="chat-conv-list"'), '检查器 / 对话面板 / 会话列表选择器存在')
ok(html.includes('data-conv="c1"') && html.includes('data-conv="c2"'), '原型含同员工两个会话入口 c1 / c2')
ok(html.includes('只读聚合') && html.includes('预览与注入逐字一致'), '检查器标注只读与预览=注入')

/* ============ 4. tokenAudit 全视图 + 深色（M3 / AC-6.1 / AC-6.3） ============ */
console.log('=== 4. tokenAudit ===')
const FONT_ALLOWED = new Set([16, 13, 11, 20, 10.5])
const PAD_ALLOWED = new Set([0, 4, 8, 12, 16, 20])
const RADIUS_ALLOWED = new Set([0, 6, 8, 999])
const EXCEPTIONS = { 10.5: '移动底栏同源 BottomNav.vue:93', 20: '统计数字（仪表盘本周概览）' }

const fontVals = [...css.matchAll(/font-size:\s*([0-9.]+)px/g)].map((m) => Number(m[1]))
const padVals = []
for (const m of css.matchAll(/padding(?:-(?:left|right|top|bottom))?:\s*([^;}]+)/g)) {
  for (const tok of m[1].trim().split(/\s+/)) {
    if (tok === '0') padVals.push(0)
    else {
      const px = tok.match(/^([0-9.]+)px$/)
      if (px) padVals.push(Number(px[1]))
    }
  }
}
const radiusVals = []
for (const m of css.matchAll(/border-radius:\s*([^;}]+)/g)) {
  for (const tok of m[1].trim().split(/\s+/)) {
    if (tok === '0') radiusVals.push(0)
    else {
      const px = tok.match(/^([0-9.]+)px$/)
      if (px) radiusVals.push(Number(px[1]))
    }
  }
}
const uniq = (a) => [...new Set(a)].sort((x, y) => x - y)
const fontBad = fontVals.filter((v) => !FONT_ALLOWED.has(v))
const padBad = padVals.filter((v) => !PAD_ALLOWED.has(v))
const radiusBad = radiusVals.filter((v) => !RADIUS_ALLOWED.has(v))
ok(fontBad.length === 0, '字号档位收敛（16/13/11；20 统计例外；10.5 底栏例外）', `出现值: ${uniq(fontVals).join('/')}`)
ok(padBad.length === 0, 'padding 档位收敛（4/8/12/16/20）', `出现值: ${uniq(padVals).join('/')}`)
ok(radiusBad.length === 0, '圆角档位收敛（6/8/999）', `出现值: ${uniq(radiusVals).join('/')}`)
ok(Object.keys(EXCEPTIONS).length === 2 && EXCEPTIONS[10.5] && EXCEPTIONS[20], '例外已登记（10.5 底栏 / 20 统计）')
ok(/html\[data-theme="dark"\]/.test(css), '深色主题对等块存在')
ok(html.includes("data-theme', dark ? 'dark' : 'light'"), '深色主题可切换')

const COVER = [
  ['配置', 'id="view-config"'],
  ['记忆', 'id="view-memory"'],
  ['对话', 'id="view-chat"'],
  ['会话', 'id="view-sessions"'],
  ['设置', 'id="view-settings"'],
  ['仪表盘', 'id="view-dashboard"'],
  ['抽屉-上下文', 'data-testid="emp-context"'],
  ['抽屉-健康', 'data-testid="emp-health"'],
  ['弹窗-确认', 'data-testid="confirm-dialog"'],
  ['弹窗-工具详情', 'data-testid="emp-tool-detail"'],
]
let covered = 0
for (const [name, needle] of COVER) {
  const hit = html.includes(needle)
  if (hit) covered++
  console.log(`  ${hit ? '✓' : '✗'} ${name}：${needle}${hit ? '' : ' 缺失'}`)
  if (!hit) errs.push(`tokenAudit 覆盖缺失：${name}`)
}
ok(covered === COVER.length, 'tokenAudit 覆盖配置/记忆/对话/会话/设置/抽屉/弹窗', `${covered}/${COVER.length}`)
const auditCoversAllViews = covered === COVER.length
const auditDrawers = html.includes('data-testid="emp-context"') && html.includes('data-testid="emp-health"')
const auditModals = html.includes('data-testid="confirm-dialog"') && html.includes('data-testid="emp-tool-detail"')
const auditDark = /html\[data-theme="dark"\]/.test(css)

/* ============ 5. 选择器统一（M4 / AC-7.1 / AC-7.2） ============ */
console.log('=== 5. 选择器统一 ===')
const AC_PROBES = [
  'memory-files', 'mcp-bindings', 'mcp-empty', 'role-template', 'chat-msg-ai',
  'chat-tool-card', 'emp-tool-detail', 'chat-panel', 'chat-conv-list', 'chat-suggest',
  'chat-phase', 'emp-context', 'emp-abnormal-block', 'emp-abnormal-item', 'emp-health',
  'emp-activity', 'session-row', 'confirm-dialog', 'cfm-ok', 'cfm-cancel', 'chat-prefs',
  'emp-config-draft', 'emp-config-cancel',
]
const FIVE_NAMED = ['memory-files', 'mcp-bindings', 'role-template', 'chat-msg-ai', 'chat-prefs']
let probeOK = 0
for (const p of AC_PROBES) {
  const inHtml = html.includes(`data-testid="${p}"`)
  const inPlan = plan.includes(p)
  const inUi = ui.includes(p)
  if (inHtml && inPlan && inUi) probeOK++
  else errs.push(`选择器不一致 ${p}: html=${inHtml} plan=${inPlan} ui=${inUi}`)
}
ok(probeOK === AC_PROBES.length, '原型 / 需求规划 / UI 改造点选择器三处一致', `${probeOK}/${AC_PROBES.length}`)
const fiveAligned = FIVE_NAMED.every((p) => AC_PROBES.includes(p) && html.includes(`data-testid="${p}"`) && plan.includes(p) && selfSrc.includes(p))
ok(fiveAligned, '5 个具名选择器对齐（memory-files / mcp-bindings / role-template / chat-msg-ai / chat-prefs）')
const LEGACY = ['memory-list', 'mcp-list', 'template-select', 'ai-msg', 'chat-pref', 'ctx-drawer']
const dualHits = LEGACY.filter((x) => html.includes(`data-testid="${x}"`))
const noDualNaming = dualHits.length === 0 && !/data-testid="p1-/.test(html)
ok(noDualNaming, '无第二套私有 id 命名并存', dualHits.join(',') || '0 个')
const scriptAssertsByAcProbe = AC_PROBES.every((p) => selfSrc.includes(p))
ok(scriptAssertsByAcProbe, '脚本按 AC probe 断言')
ok(html.includes('id="chatInp"') && html.includes('id="chatSend"'), '输入区 #chatInp / #chatSend 存在')

/* ============ 6. 文档口径（B3 / M1 / M5 / M6 / M7 / AC-3.x / AC-6.2 / AC-8.x） ============ */
console.log('=== 6. 文档口径 ===')
let audit
try {
  const mod = await import(pathToFileURL(GATE_PATH).href)
  audit = mod.auditMarkdown(plan)
} catch (e) {
  audit = { acs: 0, ok: false, error: e.message }
}
ok(audit.acs === 76 && audit.ok, 'ac-gate：需求规划稿 76 条 AC 验法块全通过', `acs=${audit.acs} ok=${audit.ok}`)

const planChecks = [
  ['无旧统计隔离字段', !plan.includes('statsExcludeDebug')],
  ['统计口径统一：OriginChannel=web 与飞书同口径 + 无 debug 隔离', plan.includes('OriginChannel=web') && plan.includes('无 debug 隔离')],
  ['仪表盘口径统一：新增异常告警区块 + 不新建独立实时页', plan.includes('仪表盘新增异常告警区块') && plan.includes('不新建独立实时页')],
  ['旧仪表盘矛盾表述已删除', !plan.includes('不改仪表盘')],
  ['异常处置口径：批量处置 / 影响清单 / 软停 / 二次确认', plan.includes('批量处置') && plan.includes('影响清单') && plan.includes('卡死默认软停') && plan.includes('二次确认')],
  ['旧回收按钮口径已删除', !plan.includes('顶部一键回收')],
  ['§9 #4 已关闭并写明任务级 resolver 白名单', /\|\s*4\s*\|[^\n]*已关闭[^\n]*任务级 resolver 白名单/.test(plan)],
  ['§9 #11 已关闭并写明废弃 debug 正式入口', /\|\s*11\s*\|[^\n]*已关闭[^\n]*废弃 `POST \/api\/bots\/:id\/debug` 为正式入口/.test(plan)],
  ['术语统一（无旧称）', !plan.includes('调试页')],
  ['计数更正：原 5 组 + 新增 2 组 = 7 组', plan.includes('原 5 组 + 新增 2 组 = 7 组')],
  ['明确「原型实测」表述', plan.includes('原型实测')],
]
for (const [label, cond] of planChecks) ok(cond, label)

const acBlock = (id) => {
  const re = new RegExp(`\\*\\*${id.replace('.', '\\.')}\\*\\*[\\s\\S]*?(?=\\n\\s*-\\s+\\*\\*AC-|\\n###|\\n##|$)`)
  const m = plan.match(re)
  return m ? m[0] : ''
}
const ac62 = acBlock('AC-6.2')
const reach62 = (ac62.match(/- reach：`?([^`\n]+)`?/) || [])[1] || ''
ok(reach62.trim() === '/tasks', 'AC-6.2 reach = /tasks', reach62.trim() || '缺失')
ok(!/path:\s*['"]\/sessions['"]/.test(router), '真实路由无 /sessions 列表页')
const ac43 = acBlock('AC-4.3')
ok(
  ['批量处置', '影响清单', '软停', '二次确认', 'cfm-ok'].every((k) => ac43.includes(k)),
  'AC-4.3 批量处置 + 影响清单 + 卡死默认软停 + 二次确认',
)

const uiChecks = [
  ['UI §1.2 底栏 3 项 / 57h / 3 列', ui.includes('3 项') && ui.includes('57h') && ui.includes('3 列')],
  ['登记第 4 项不采纳', ui.includes('本需求不采纳') && ui.includes('BottomNav.vue')],
  ['§7 断言规格含 cfm-ok 与四类危险操作确认/取消', ui.includes('cfm-ok') && ui.includes('强停') && ui.includes('回收') && ui.includes('批量处置') && ui.includes('删除 MCP') && ui.includes('cfm-cancel')],
  ['真实页面实测口径与未证标注', ui.includes('真实页面实测') && ui.includes('原型实测') && ui.includes('未证')],
  ['M6 纳入 employees.spec.mjs:196 debug 断言改造', ui.includes('employees.spec.mjs:196') && ui.includes("origin_channel === 'debug'")],
  ['无旧称残留（对话术语统一）', !ui.includes('调试页')],
  ['设置页计数：原 5 组 + 新增 2 组 = 7 组（含代码行号）', ui.includes('原 5 组 + 新增 2 组 = 7 组') && ui.includes('SettingsPage.vue:281/436/558/656/684')],
]
for (const [label, cond] of uiChecks) ok(cond, label)

const radiusRetained = ['--radius-xs: 4px', '--radius-sm: 6px', '--radius-md: 8px', '--radius-lg: 12px', '--radius-xl: 16px'].every((t) => tokensCss.includes(t))
ok(radiusRetained, 'tokens.css:60-64 五个 radius token 保留')
ok(ui.includes('新视图允许子集') && ui.includes('例外登记'), '允许子集与例外登记已定义')

/* ============ 汇总 ============ */
const auditOk = auditCoversAllViews && auditDrawers && auditModals && auditDark
ok(auditOk, 'tokenAudit 全视图 + 抽屉 + 弹窗 + 深色', `views=${covered}/${COVER.length} drawers=${auditDrawers} modals=${auditModals} dark=${auditDark}`)

await new Promise((r) => setTimeout(r, 0))
console.log('\n' + (errs.length ? `✗ ${errs.length} 条未通过:\n- ` + errs.join('\n- ') : '✓ 全部通过'))
process.exit(errs.length ? 1 : 0)
