/* 员工管理台原型校验：静态检查 + 真机双视口断言（1366×768 / 390×844）
   跑法：cd web && node ../docs/ui-design/prototype/_verify-employees.mjs
   约定与 _verify.mjs 一致：借用 web/node_modules/playwright + 系统 Chrome。 */
const _pw = await import('file:///D:/code/go/pieqi/web/node_modules/playwright/index.js');
const { chromium } = _pw.chromium ? _pw : _pw.default;
import fs from 'node:fs';
import path from 'node:path';

const HTML = 'D:/code/go/pieqi/docs/ui-design/prototype/employees.html';
const SHOTS = 'D:/code/go/pieqi/docs/ui-design/prototype/_shots';
fs.mkdirSync(SHOTS, { recursive: true });
const src = fs.readFileSync(HTML, 'utf8');

const errs = [];
const ok = (cond, label, extra = '') => {
  console.log((cond ? '  ✓ ' : '  ✗ ') + label + (extra ? ' → ' + extra : ''));
  if (!cond) errs.push(label + (extra ? ' → ' + extra : ''));
};

/* ============ 静态检查 ============ */
console.log('=== S. 静态检查 ===');
ok(!/TODO|FIXME|__PLACEHOLDER/.test(src), '无残留占位符');
const scripts = [...src.matchAll(/<script[^>]*>([\s\S]*?)<\/script>/g)].map(m => m[1]);
let synOK = true;
scripts.forEach((s, i) => { try { new Function(s); } catch (e) { synOK = false; errs.push(`script#${i} 语法: ${e.message}`); } });
ok(synOK, '内联 JS 语法通过');

const VOID = new Set(['area','base','br','col','embed','hr','img','input','link','meta','param','source','track','wbr','path','circle','rect','use','line','polyline','polygon','ellipse','stop']);
const stack = []; const tagRe = /<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([^>]*?)(\/?)>/g; let m; let balOK = true;
while ((m = tagRe.exec(src))) {
  const [, close, name, attrs, selfClose] = m; const n = name.toLowerCase();
  if (VOID.has(n) || selfClose === '/' || attrs.endsWith('/')) continue;
  if (close) { const top = stack.pop(); if (!top || top.n !== n) { balOK = false; errs.push(`标签错配 </${n}>`); } }
  else stack.push({ n });
}
if (stack.length) { balOK = false; errs.push('未闭合: ' + stack.map(t => t.n).join(',')); }
ok(balOK, '标签平衡');

const symbols = new Set([...src.matchAll(/<symbol id="([^"]+)"/g)].map(x => x[1]));
const uses = [...src.matchAll(/<use href="#([^"]+)"/g)].map(x => x[1]);
const missing = [...new Set(uses)].filter(u => !symbols.has(u));
ok(missing.length === 0, '图标引用全部有定义', missing.join(',') || `${uses.length} 处引用`);

const defined = new Set([...src.matchAll(/(^|[;{\s])(--[a-z0-9-]+)\s*:/gim)].map(x => x[2]));
const usedVars = [...new Set([...src.matchAll(/var\((--[a-z0-9-]+)/g)].map(x => x[1]))];
const undef = usedVars.filter(v => !defined.has(v));
ok(undef.length === 0, 'CSS 变量全部有定义', undef.join(',') || `${usedVars.length} 个变量`);

/* ============ 真机 ============ */
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const browser = await chromium.launch({ executablePath: CHROME, headless: true });
const page = await browser.newPage({ viewport: { width: 1366, height: 768 } });
const jsErrs = [];
page.on('pageerror', e => jsErrs.push(e.message));
page.on('console', c => { if (c.type() === 'error') jsErrs.push(c.text()); });
await page.goto('file:///' + HTML);
await page.waitForTimeout(350);

const overflow = () => page.evaluate(() => {
  const de = document.documentElement;
  const main = document.querySelector('.main');
  return { doc: de.scrollWidth - window.innerWidth, main: main.scrollWidth - main.clientWidth };
});
const visiblePrimaries = sel => page.evaluate(s => [...document.querySelectorAll(s + ' .btn.primary')]
  .filter(b => b.offsetParent !== null).length, sel);
const deadControls = () => page.evaluate(() => [...document.querySelectorAll('button, a, select')]
  .filter(el => el.offsetParent !== null)
  .filter(el => !el.dataset.act && !el.closest('[data-act]') && !(el.hasAttribute('data-static') && el.title))
  .map(el => (el.id || el.className || el.tagName) + ':' + (el.textContent || '').trim().slice(0, 16)));

console.log('=== 1. 桌面 1366×768 · 列表页 ===');
let ov = await overflow();
ok(ov.doc <= 0 && ov.main <= 0, '无横向溢出', JSON.stringify(ov));
ok(await page.locator('#view-list .btn.primary').count() === 1, '列表页一屏一个主操作（新建员工）');
ok((await page.textContent('#listCount')).trim() === '3 名', '标题数量 = 3 名');
ok(await page.locator('.emp-row').count() === 3, '列表行数 = 3（文案数量数得出来）');
const pillNums = await page.locator('#filters .pill .n').allTextContents();
ok(JSON.stringify(pillNums) === JSON.stringify(['3','2','1','0']), '筛选计数 全部3/就绪2/待配置1/停用0', pillNums.join('/'));
ok(await page.locator('canvas').count() === 0, '列表页无图表（主张：雷达图/统计图让路）');
ok((await page.textContent('#cfgBannerText')).includes('1 名员工待配置'), '待配置横幅数量与数据一致');
await page.screenshot({ path: path.join(SHOTS, 'emp-list-desktop.png') });

console.log('=== 2. 筛选与搜索 ===');
await page.click('[data-filter="need"]');
ok(await page.locator('.emp-row').count() === 1, '待配置筛选 → 1 行');
await page.click('[data-filter="all"]');
await page.fill('#searchInp', '小派');
ok(await page.locator('.emp-row').count() === 1, '搜索「小派」→ 1 行');
await page.fill('#searchInp', '');
ok(await page.locator('.emp-row').count() === 3, '清空搜索 → 3 行');

console.log('=== 3. 详情 · 配置页 ===');
await page.click('.emp-row[data-id="e1"]');
ok((await page.textContent('#detName')).includes('小派'), '进入详情：数据问答 · 小派');
ok((await page.textContent('#detStatus')).trim() === '就绪', '状态徽章 = 就绪');
ok(await visiblePrimaries('#tab-config') === 1, '配置页一屏一个主操作（保存配置）');
const cnt = await page.textContent('#promptCounter');
const len = await page.evaluate(() => document.querySelector('#promptInp').value.length);
ok(cnt.startsWith(len + ' /'), '提示词计数器与文本长度一致', cnt);
ok(await page.getAttribute('#swSandbox', 'aria-checked') === 'true', '小派沙箱开关 = 开（数据一致）');
await page.screenshot({ path: path.join(SHOTS, 'emp-config-desktop.png') });

console.log('=== 4. 保存校验（路径非法不得静默保存） ===');
await page.fill('#pathInp', '');
await page.click('[data-act="cfg-save"]');
ok(await page.locator('#pathErr').isVisible(), '引擎已配 + 路径为空 → 拒绝保存并报错');
await page.fill('#pathInp', 'D:\\code\\go\\sta');
await page.click('[data-act="cfg-save"]');
await page.waitForTimeout(150);
ok((await page.textContent('#toast')).includes('配置已保存'), '路径补齐 → 保存成功 toast');

console.log('=== 5. 详情 · 调试页 ===');
await page.click('[data-act="tab-debug"]');
ok(await page.locator('.pv-block').count() === 3, '提示词预览 = 3 段（L1 + L3 + 发送者上下文）');
const pvOK = await page.evaluate(() => {
  const blocks = [...document.querySelectorAll('.pv-block')];
  const sum = blocks.reduce((s, b) => s + b.querySelector('.pv-body').textContent.length, 0);
  const total = document.querySelector('#pvTotal').textContent;
  return total.includes('共 ' + sum + ' 字');
});
ok(pvOK, '预览总字数 = 各段之和（所见即所注入）');
ok(await visiblePrimaries('#tab-debug') === 1, '调试页一屏一个主操作（发送测试消息）');
await page.click('[data-act="dbg-send"]');
await page.waitForTimeout(120);
ok((await page.textContent('#toast')).includes('先写一条测试消息'), '空消息 → 提示不建任务');
ok(await page.locator('.run').count() === 0, '空消息不产生运行记录');
await page.fill('#dbgInp', '我的自选股有哪些？');
await page.click('[data-act="dbg-send"]');
await page.waitForTimeout(200);
ok(await page.locator('.run').count() === 1, '发送后出现 1 条调试运行');
ok(await page.locator('.run .badge.debug').count() === 1, '运行记录带 debug 标记');
ok(await page.locator('.run-step').count() <= 4, '页内步骤有界（≤4，不重造会话时间线）');
await page.screenshot({ path: path.join(SHOTS, 'emp-debug-running-desktop.png') });
await page.waitForTimeout(2000);
ok((await page.textContent('.run-top')).includes('已完成'), '1.8s 后运行完成');
await page.click('[data-act="open-session"]');
await page.waitForTimeout(120);
ok((await page.textContent('#toast')).includes('/sessions/dbg-001'), '打开会话页链接有真实 handler');
await page.screenshot({ path: path.join(SHOTS, 'emp-debug-desktop.png') });

console.log('=== 6. 死控件扫描（桌面，全部视图） ===');
await page.click('[data-act="tab-config"]');
let dead = await deadControls();
ok(dead.length === 0, '配置页无死控件', dead.join(' | ') || '0 个');
await page.click('[data-act="view-list"]');
dead = await deadControls();
ok(dead.length === 0, '列表页无死控件', dead.join(' | ') || '0 个');

console.log('=== 7. 新建员工流程 ===');
await page.click('[data-act="new-emp"]');
ok(await page.locator('#dlgNew').isVisible(), '新建弹层打开');
await page.fill('#newName', '值班 · 小钉');
await page.selectOption('#newTpl', 'qa');
await page.click('[data-act="dlg-create"]');
await page.waitForTimeout(150);
ok((await page.textContent('#detName')).includes('小钉'), '创建后进入新员工详情');
ok(await page.locator('#promptInp').inputValue().then(v => v.includes('小钉')), '模板预填提示词含名称');
await page.click('[data-act="view-list"]');
ok((await page.textContent('#listCount')).trim() === '4 名', '列表数量更新为 4 名');
ok(await page.locator('.emp-row').count() === 4, '列表行数 = 4');

console.log('=== 8. 主题切换（浅 → 深 → 浅） ===');
const bgLight = await page.evaluate(() => getComputedStyle(document.body).backgroundColor);
await page.click('[data-act="theme"]');
ok(await page.evaluate(() => document.documentElement.getAttribute('data-theme')) === 'dark', 'data-theme=dark');
const bgDark = await page.evaluate(() => getComputedStyle(document.body).backgroundColor);
ok(bgLight !== bgDark, '深色背景确实变化', `${bgLight} → ${bgDark}`);
await page.screenshot({ path: path.join(SHOTS, 'emp-list-dark.png') });
await page.click('[data-act="theme"]');
ok(await page.evaluate(() => document.documentElement.getAttribute('data-theme')) === 'light', '切回浅色');

console.log('=== 9. 移动 390×844 ===');
await page.setViewportSize({ width: 390, height: 844 });
await page.click('[data-act="vp-mobile"]');
await page.waitForTimeout(250);
ov = await overflow();
ok(ov.doc <= 0 && ov.main <= 0, '移动端无横向溢出', JSON.stringify(ov));
ok(await page.evaluate(() => getComputedStyle(document.querySelector('.sidebar')).display) === 'none', '侧栏收起（一套响应式）');
const primBox = await page.locator('#view-list .btn.primary').boundingBox();
ok(primBox && primBox.x >= 0 && primBox.x + primBox.width <= 390, '主操作在 390 视口内完整可见');
ok(await page.evaluate(() => getComputedStyle(document.querySelector('.emp-cell')).display) === 'none', '行内次级列收起');
await page.screenshot({ path: path.join(SHOTS, 'emp-list-mobile.png') });
await page.click('.emp-row[data-id="e1"]');
await page.waitForTimeout(150);
const cols = await page.evaluate(() => getComputedStyle(document.querySelector('.cfg-grid')).gridTemplateColumns.split(' ').length);
ok(cols === 1, '配置页移动端单列', cols + ' 列');
ov = await overflow();
ok(ov.doc <= 0 && ov.main <= 0, '配置页移动端无横向溢出', JSON.stringify(ov));
await page.screenshot({ path: path.join(SHOTS, 'emp-config-mobile.png') });
await page.click('[data-act="tab-debug"]');
await page.waitForTimeout(150);
const dcols = await page.evaluate(() => getComputedStyle(document.querySelector('.dbg-grid')).gridTemplateColumns.split(' ').length);
ok(dcols === 1, '调试页移动端单列', dcols + ' 列');
const sendBox = await page.locator('#dbgSend').boundingBox();
ok(sendBox && sendBox.x + sendBox.width <= 390, '发送按钮在 390 视口内');
ov = await overflow();
ok(ov.doc <= 0 && ov.main <= 0, '调试页移动端无横向溢出', JSON.stringify(ov));
await page.screenshot({ path: path.join(SHOTS, 'emp-debug-mobile.png') });
dead = await deadControls();
ok(dead.length === 0, '移动端无死控件', dead.join(' | ') || '0 个');

ok(jsErrs.length === 0, '全程无 JS 异常 / 控制台错误', jsErrs.join(' | ') || '0 条');

await browser.close();
console.log('\n' + (errs.length ? `✗ ${errs.length} 条未通过:\n- ` + errs.join('\n- ') : '✓ 全部通过'));
process.exit(errs.length ? 1 : 0);