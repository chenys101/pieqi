/**
 * 开工交互原型 · 回归断言
 *
 * 目的不只是「样式对不对」，而是「每个能点的东西都真的有反应」。
 * 上一轮用户点「看 tasks.md」发现毫无反应——那不是样式 bug，是 affordance 说谎。
 * 所以这里有一条硬断言：页面上任何可见的可交互元素，必须满足其一：
 *   ① 有 id 且已绑定事件（WIRED 白名单）  ② 带 data-static（并必须有 title 说明未覆盖原因）
 *   ③ 带 data-t / data-go / data-doc / data-recheck / data-tab 之一  ④ 是 textarea/input（可打字）
 *
 * 运行：node docs/ui-design/prototype/_verify-start-action.mjs
 */
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const require = createRequire('D:/code/go/pieqi/web/package.json');
const { chromium } = require('playwright');

const here = path.dirname(fileURLToPath(import.meta.url));
const URL = 'file://' + path.join(here, 'start-action-redesign.html').replace(/\\/g, '/');

const STATES = ['writing', 'ready', 'blocked', 'running', 'started', 'failed'];
const PAGES = ['req', 'docs', 'tasks', 'delivery', 'about', 'session'];
const VIEWS = [
  { k: 'desktop', w: 1366, h: 768, cols: '4' },
  { k: 'mobile', w: 390, h: 844, cols: '2' }
];

// 已绑定事件的 id（render() 里 addEventListener 的那批）
const WIRED = new Set([
  'moreBtn', 'startMain', 'startedDismiss', 'splitMore', 'splitCancel', 'splitOk',
  'openSession', 'backReq', 'backOv', 'asBtn', 'openTasks', 'goTasks', 'fixDesign', 'startRetry'
]);
const ROUTED_ATTRS = ['data-t', 'data-go', 'data-doc', 'data-recheck', 'data-tab'];

let pass = 0;
const fails = [];
function ok(cond, msg) {
  if (cond) pass++;
  else fails.push(msg);
}

const browser = await chromium.launch({ channel: 'chrome' });

for (const v of VIEWS) {
  const ctx = await browser.newContext({ viewport: { width: v.w, height: v.h } });
  const page = await ctx.newPage();
  const errs = [];
  page.on('pageerror', e => errs.push(String(e)));
  page.on('console', m => { if (m.type() === 'error') errs.push(m.text()); });
  await page.goto(URL);
  await page.waitForSelector('#stage .frame');

  for (const st of STATES) {
    await page.click(`.pill[data-state="${st}"]`);

    for (const pg of PAGES) {
      await page.click(`.pill[data-page="${pg}"]`);
      const tag = `[${v.k}/${st}/${pg}]`;
      const isOv = pg === 'req';

      // ── 1. 横幅只在非概览页出现，概览页恒 0
      const rbn = await page.$$eval('#stage .rbn', els => els.filter(e => e.offsetParent !== null).length);
      ok(isOv ? rbn === 0 : rbn <= 1, `${tag} 横幅数量 ${rbn}（概览应为 0）`);

      // ── 2. 主按钮：概览页需要你时恰好 1 个；其他页恒 0
      const prim = await page.$$eval('#stage .btn.primary', els => els.filter(e => e.offsetParent !== null).length);
      const needYou = st === 'ready' || st === 'blocked' || st === 'failed';
      if (isOv) ok(prim === (needYou ? 1 : 0), `${tag} 主按钮 ${prim} 个（应 ${needYou ? 1 : 0}）`);
      else ok(prim === 0, `${tag} 非概览页出现主按钮 ${prim} 个`);

      // ── 3. 无横向滚动（tabs 与表格都别撑破 390）
      const hscroll = await page.evaluate(() => {
        const f = document.querySelector('#stage .frame');
        return f.scrollWidth - f.clientWidth;
      });
      ok(hscroll <= 1, `${tag} 横向溢出 ${hscroll}px`);
      const bodyScroll = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      ok(bodyScroll <= 1, `${tag} 页面横向溢出 ${bodyScroll}px`);

      // ── 4. 死控件体检
      const dead = await page.evaluate(([wired, routed]) => {
        const out = [];
        const nodes = [...document.querySelectorAll('#stage button, #stage a, #stage select')];
        for (const n of nodes) {
          if (n.offsetParent === null) continue;                 // 不可见不管
          if (n.disabled) continue;                              // 禁用按钮不算死（且我们本就不摆）
          const isStatic = n.hasAttribute('data-static');
          if (isStatic) {
            if (!n.getAttribute('title')) out.push('data-static 缺 title: ' + n.textContent.trim());
            continue;
          }
          if (n.id && wired.includes(n.id)) continue;
          if (routed.some(a => n.hasAttribute(a))) continue;
          out.push('无出口: <' + n.tagName.toLowerCase() + '> ' + (n.textContent.trim() || n.getAttribute('aria-label') || '?'));
        }
        return out;
      }, [ [...WIRED], ROUTED_ATTRS ]);
      ok(dead.length === 0, `${tag} 死控件: ${dead.join(' | ')}`);

      // ── 5. tab 高亮与页面一致（会话流是概览里的一个视图，不对应 tab）
      const onTab = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t).catch(() => null);
      if (pg === 'session') ok(onTab === null, `${tag} 会话流不该点亮任何 tab，实际 ${onTab}`);
      else ok(onTab === pg, `${tag} tab 高亮 ${onTab}，实际 ${pg}`);
      const framePage = await page.$eval('#stage .frame', e => e.dataset.page);
      ok(framePage === pg, `${tag} frame 页键 ${framePage}，实际 ${pg}`);

      // ── 6. 概览页阶段轨列数
      if (isOv) {
        const cols = await page.$eval('#stage .rail', e => getComputedStyle(e).gridTemplateColumns.split(' ').length);
        ok(cols === Number(v.cols), `${tag} 轨列数 ${cols}（应 ${v.cols}）`);
        const tiles = await page.$$eval('#stage .rtile', e => e.length);
        ok(tiles === 4, `${tag} 轨段数 ${tiles}`);
      }

      // ── 6b. 术语与计量口径（§2.5）：段名 / 状态位 / 票表三处同一套词、同一组数
      if (isOv) {
        const names = await page.$$eval('#stage .rtile .rn', els => els.map(e => e.textContent.trim()));
        ok(JSON.stringify(names) === JSON.stringify(['定方案', '出票', '施工', '验收合并']),
          `${tag} 轨段名 ${names.join('/')}（应为 定方案/出票/施工/验收合并）`);
        const txt = await page.$eval('#stage', e => e.innerText);
        ok(!txt.includes('执行'), `${tag} 概览页仍出现「执行」，应与阶段名「施工」统一`);
        ok(!txt.includes('已开工'), `${tag} 概览页仍出现「已开工」，状态词应为「施工中」`);
      }
      if (isOv && st === 'ready') {
        const tags = await page.$$eval('#stage .rtile .rl', els => els.map(e => e.textContent.trim()));
        ok(tags[0] === '已定稿', `就绪态第一段标「${tags[0]}」（应「已定稿」）`);
        ok(tags[1] === '等你在操作', `就绪态第二段标「${tags[1]}」（应「等你在操作」）`);
      }
      if (isOv && (st === 'running' || st === 'started')) {
        const tags = await page.$$eval('#stage .rtile .rl', els => els.map(e => e.textContent.trim()));
        ok(tags[1] === '已出票', `施工态第二段标「${tags[1]}」（应「已出票」——票已出，不是稿还在写）`);
      }
      if (!isOv && (st === 'running' || st === 'started')) {
        const slot = await page.$eval('#stage .cvslot', e => e.innerText.replace(/\s+/g, ' ').trim()).catch(() => '(none)');
        ok(slot.includes('施工中 · 3 在跑 · 3 排队'), `${tag} 状态位「${slot}」（应「施工中 · 3 在跑 · 3 排队」）`);
      }
      if (pg === 'tasks') {
        const txt = await page.$eval('#stage', e => e.innerText);
        ok(!txt.includes('执行'), `${tag} 任务页仍出现「执行」`);
        if (st === 'running' || st === 'started') {
          const cells = await page.$$eval('#stage .tbl tbody tr td:last-child', els => els.map(e => e.textContent.trim()));
          const runningN = cells.filter(c => c === '运行中').length;
          const queuedN = cells.filter(c => c === '排队中').length;
          ok(runningN === 3, `${tag} 票表「运行中」${runningN} 张（应 3，与轨「3 在跑」一致）`);
          ok(queuedN === 3, `${tag} 票表「排队中」${queuedN} 张（应 3，与轨「3 排队」一致）`);
        }
      }

      // ── 6c. 数据可信：每个数字都要在本页数得出来，空态不摆假表
      {
        const tabTxt = await page.$$eval('#stage .cvtabs button', els => els.map(e => e.innerText.replace(/\s+/g, ' ').trim()));
        const docTab = tabTxt.find(t => t.startsWith('需求文档')) || '';
        const taskTab = tabTxt.find(t => t.startsWith('任务')) || '';
        if (st === 'writing') {
          ok(docTab === '需求文档 3', `${tag} 写作态 tab「${docTab}」应为「需求文档 3」（只落盘 3 份）`);
          ok(!/\d/.test(taskTab), `${tag} 写作态 tab「${taskTab}」不该带票数（票还没拆）`);
        } else {
          ok(docTab === '需求文档 4', `${tag} tab「${docTab}」应为「需求文档 4」`);
          ok(/^任务 6$/.test(taskTab), `${tag} tab「${taskTab}」应为「任务 6」`);
        }
      }
      if (pg === 'docs') {
        const chips = await page.$$eval('#stage .fchip', els => els.length);
        ok(chips === (st === 'writing' ? 3 : 4), `${tag} 文档页文件 ${chips} 份（写作态应 3，其余 4）`);
      }
      if (pg === 'tasks' && st === 'writing') {
        const tbls = await page.$$eval('#stage .tbl', els => els.length);
        const empty = await page.$$eval('#stage .empty', els => els.length);
        ok(tbls === 0 && empty === 1, `${tag} 写作态任务页摆了 ${tbls} 张表、${empty} 个空态（应 0 张表 + 1 空态）`);
      }
      if (isOv && st === 'failed') {
        const subs = await page.$$eval('#stage .rtile .rs', els => els.map(e => e.textContent.trim()));
        ok(subs[2] === '0 张已起', `失败态施工段副行「${subs[2]}」应为「0 张已起」（开工失败，票没起来）`);
      }
      if (pg === 'tasks' && st === 'failed') {
        const note = await page.$eval('#stage .note', e => e.innerText);
        ok(note.includes('票还没起来'), `失败态任务页说明「${note.slice(0, 20)}…」仍承诺不存在的证据`);
        const run = await page.$$eval('#stage .tbl tbody tr td:last-child', els => els.filter(e => e.textContent.trim() === '运行中').length);
        ok(run === 0, `失败态票表还有 ${run} 张「运行中」（票没起来，应全为待开工）`);
      }
      if (pg === 'session') {
        const tagTxt = await page.$eval('#stage .plancard .s', e => e.innerText.trim());
        const frozen = st === 'running' || st === 'started' || st === 'failed';
        if (frozen) ok(tagTxt === '已定稿 · 只读', `${tag} 施工后会话卡标签「${tagTxt}」应为「已定稿 · 只读」`);
        else ok(tagTxt === (st === 'writing' ? '写作中' : '已定稿'), `${tag} 会话卡标签「${tagTxt}」与态不符`);
      }
      if (pg === 'delivery' && (st === 'running' || st === 'started')) {
        const p = await page.$eval('#stage .cc p', e => e.innerText);
        ok(p.includes('还没有证据可复核'), `交付页说明「${p.slice(0, 24)}…」与施工态不符`);
      }

      // ── 7. 开工之后需求页整页不接收输入（§3.8）
      if (isOv) {
        // 开工前：折叠的假设框（#asBtn，展开才长出 textarea）；开工后：两者都不许有
        const tas = await page.$$eval('#stage textarea', els => els.filter(e => e.offsetParent !== null).length);
        const asBtn = await page.$$eval('#stage #asBtn', els => els.filter(e => e.offsetParent !== null).length);
        const allowed = st === 'writing' || st === 'ready' || st === 'blocked';
        ok(tas === 0, `${tag} 需求页出现了展开的输入框 ${tas} 个（默认应为折叠态）`);
        ok(asBtn === (allowed ? 1 : 0), `${tag} 假设框 ${asBtn} 个（开工前应 1，开工后应 0）`);
      }
      // 会话页同理：开工之后只剩只读说明（§3.8 最后一条）
      if (pg === 'session') {
        const tas = await page.$$eval('#stage textarea', els => els.filter(e => e.offsetParent !== null).length);
        const ro = await page.$$eval('#stage .readonly-note', els => els.filter(e => e.offsetParent !== null).length);
        const frozen = st === 'running' || st === 'started' || st === 'failed';
        ok(tas === (frozen ? 0 : 1), `${tag} 会话页输入框 ${tas} 个（施工后应 0）`);
        ok(ro === (frozen ? 1 : 0), `${tag} 会话页只读说明 ${ro} 条（施工后应 1）`);
      }

      // ── 8. 每页至少有一块实际内容（不许空白页）
      const bodyLen = await page.$eval('#stage .body', e => e.innerText.trim().length).catch(() => 0);
      ok(bodyLen > 1, `${tag} 页面空白`);
    }
  }

  ok(errs.length === 0, `[${v.k}] 运行时错误 ${errs.length} 条: ${errs.slice(0, 3).join(' / ')}`);
  await ctx.close();
}

// ── 跳转链：点完必须落到真实去处
{
  const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } });
  const page = await ctx.newPage();
  await page.goto(URL);
  await page.waitForSelector('#stage .frame');

  // ① 已就绪 → 看 tasks.md → 需求文档 tab + tasks.md 选中 + 正文是 tasks.md
  await page.click('.pill[data-state="ready"]');
  await page.click('#openTasks');
  let on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'docs', `看 tasks.md 落到 ${on}（应 docs）`);
  let chip = await page.$eval('#stage .fchip.on', b => b.textContent.trim());
  ok(chip === 'tasks.md', `选中文件 ${chip}（应 tasks.md）`);
  let md = await page.$eval('#stage .md', e => e.innerText);
  ok(md.includes('节点表') && md.includes('数据模型与迁移'), 'tasks.md 正文缺节点表');
  ok(await page.$$eval('#stage .md table', e => e.length) === 2, 'tasks.md 应渲染出节点表与票表两张真表');

  // ② 门禁态同样可点
  await page.click('.pill[data-page="req"]');
  await page.click('.pill[data-state="blocked"]');
  await page.click('#openTasks');
  on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'docs', `门禁态看 tasks.md 落到 ${on}`);

  // ③ 文件条切章
  await page.click('#stage .fchip[data-doc="design"]');
  md = await page.$eval('#stage .md', e => e.innerText);
  ok(md.includes('3.4 动作入口就位'), '切到 design.md 失败');

  // ④ 卡片 →「去任务 tab 看节点」
  await page.click('.pill[data-page="req"]');
  await page.click('#goTasks');
  on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'tasks', `去任务 tab 落到 ${on}`);
  const rows = await page.$$eval('#stage .tbl tbody tr', e => e.length);
  ok(rows === 6, `任务表 ${rows} 行（应 6）`);

  // ⑤ 卡片 →「回去改 Design」→ 会话流 + 输入框带上意图
  await page.click('.pill[data-page="req"]');
  await page.click('#fixDesign');
  on = await page.$eval('#stage .frame', e => e.dataset.page);
  ok(on === 'session', `回去改 Design 落到 ${on}`);
  const ph = await page.$eval('#stage .composer .ta', e => e.placeholder);
  ok(ph.includes('Design'), `会话输入框未带意图: ${ph}`);

  // ⑥ 阶段轨点段：定方案 → 需求文档；出票（等你在操作）留在概览
  await page.click('.pill[data-page="req"]');
  await page.click('#stage .rtile[data-tab="docs"]');
  on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'docs', `轨「定方案」落到 ${on}`);
  await page.click('.pill[data-page="req"]');
  await page.click('#stage .rtile[data-tab="req"]');
  on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'req', `轨「出票」应留在概览，实际 ${on}`);

  // ⑦ ⋯ 菜单：流程包 → 说明；重新体检 → 说明且时间刷新
  await page.click('#moreBtn');
  await page.click('#moreMenu [data-go="about"]');
  on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'about', `流程包落到 ${on}`);
  await page.click('#moreBtn');
  await page.click('#moreMenu [data-recheck]');
  const lc = await page.$eval('#lastCheck', e => e.textContent.trim());
  ok(lc === '刚刚体检', `重新体检未刷新时间: ${lc}`);

  // ⑧ 回到概览，主按钮仍然只有一颗且可点
  await page.click('.pill[data-page="req"]');
  await page.click('.pill[data-state="ready"]');
  await page.click('#startMain');
  on = await page.$eval('#stage .cvtabs button.on', b => b.dataset.t);
  ok(on === 'req', '开工后不该跳页');
  await ctx.close();
}

// ── 开工回执不另算态：状态位 / 阶段轨 / 任务表必须与施工中逐字一致
{
  const ctx = await browser.newContext({ viewport: { width: 1366, height: 768 } });
  const page = await ctx.newPage();
  await page.goto(URL);
  await page.waitForSelector('#stage .frame');

  const snap = async () => {
    await page.click('.pill[data-page="req"]');
    const rail = await page.$$eval('#stage .rtile', els => els.map(e => e.className + '|' + e.innerText));
    await page.click('.pill[data-page="tasks"]');
    const tbl = await page.$$eval('#stage .tbl tbody tr', els => els.map(e => e.innerText));
    await page.click('.pill[data-page="docs"]');
    const slot = await page.$eval('#stage .cvslot', e => e.innerText.trim()).catch(() => '(none)');
    return { rail, tbl, slot };
  };

  await page.click('.pill[data-state="running"]');
  const run = await snap();
  await page.click('.pill[data-state="started"]');
  const rec = await snap();

  ok(JSON.stringify(run.rail) === JSON.stringify(rec.rail), '回执期阶段轨与施工中不一致');
  ok(JSON.stringify(run.tbl) === JSON.stringify(rec.tbl), '回执期任务表与施工中不一致');
  ok(run.slot === rec.slot && run.slot !== '(none)', `回执期状态位 ${rec.slot} ≠ 施工中 ${run.slot}`);

  // 回执只该多一块行动区（四步 + 收起），且没有主按钮
  await page.click('.pill[data-page="req"]');
  const oact = await page.$eval('#stage .oact', e => e.innerText.trim()).catch(() => '');
  ok(oact.includes('开工完成') && oact.includes('发布方案'), '回执行动区缺四步回执');
  ok(!oact.includes('施工中 ·'), '回执又复述了一遍状态位的话');
  await ctx.close();
}

await browser.close();

console.log(`\n断言 ${pass + fails.length} 条 · PASS ${pass} · FAIL ${fails.length}`);
if (fails.length) {
  console.log('\n失败明细:');
  fails.forEach(f => console.log('  ✗ ' + f));
  process.exit(1);
} else {
  console.log('全部通过');
}
