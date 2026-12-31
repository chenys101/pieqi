// AC 审计声明表（29 条，对应 docs/changes/pieqi-ui/requirement.md §3）。
//
// 这份表不是“再写一遍需求”，而是把每条 AC 的**可执行验法**写成审计器能读的字段：
//   kind   e2e | static | human
//   reach  打开哪一页（e2e/human）；static 填 repo
//   probe  观测点（CSS 选择器；static 填源码路径）
//   assert 断言表达式（只做语法可求值检查；动态档不执行语义）
//   preRed 改前红的证据状态：
//          proved    报告里有改前失败的原始输出
//          unproven  只有结论词 / 没有原始输出（存量 29 条大多如此）
//          na        不回退守门，规则 7 豁免
//          green     断言在改前即绿（恒真），规则 7 拦截
//   evidence command | human | none（仅用于报告展示分级，不参与放行）
//
// 多帧验法用 steps 表达：同一 step 的 probe 必须在一次 page.evaluate 里同时可见；
// 不同 step 是“切 tab 后再量”，不要求同帧。AC-1.1 故意保持单 step 四 probe，
// 因为 design §4 原文要求“单次 page.evaluate 取四处”，这正是规则 6 要拦的点。

const REQ = (id, v) => `/__e2e/requirement/${id}?v=${v}`

const DESKTOP = { width: 1440, height: 900 }
const NARROW = { width: 375, height: 667 }
const MID = { width: 1264, height: 625 }

export const MANIFEST = [
  {
    id: 'AC-1.1',
    text: '四处完成度数值与结论一致',
    kind: 'e2e',
    viewport: DESKTOP,
    // 验证法以 requirement.md 的块为准（块优先）；这里保留同一形态作兜底。
    // 两次取样：交付 tab 的 .sum .si、任务 tab 的 .sumbar b + .deliv .dv。
    steps: [
      {
        reach: REQ('b42c84c7', 'delivery'),
        probe: ['.sum .si'],
        assert: "sumSi.includes('票 5 / 6 完成')",
      },
      {
        reach: REQ('b42c84c7', 'tickets'),
        probe: ['.sumbar b', '.deliv .dv'],
        assert: "sumbar.includes('5 个完成') && deliv[0].includes('5/6')",
      },
    ],
    preRed: 'unproven',
    evidence: 'command',
    note: '原写法要求单帧取四处；.sum 在交付 tab、.sumbar/.deliv 在任务 tab，单帧不可能，已改两次取样 + 2s 窗口',
  },
  {
    id: 'AC-1.2',
    text: '有未完成票时指出含未完成票的节点标题',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('b42c84c7', 'tickets'),
    probe: ['.sumbar b'],
    assert: "sumbar.includes('未完成') && !sumbar.includes('全部完成')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-1.3',
    text: '「验收待确认」按 acGreen < acTotal 判',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('e2e-done-pending', 'tickets'),
    probe: ['.sumbar b'],
    assert: "sumbar.includes('验收待确认')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-1.4',
    text: '完成度统一节点级，票级 / 阶段条 nodes 只作名词短语',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      {
        reach: REQ('b42c84c7', 'tickets'),
        probe: ['.deliv .dv b', '.stages .st small'],
        assert: "deliv[0].includes('5/6') && stages.length === 5",
      },
      {
        reach: REQ('b42c84c7', 'delivery'),
        probe: ['.sum .si'],
        assert: "sumSi.includes('5 / 6')",
      },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-1.5',
    text: 'done 需求 stage 缺失显式标注；进行中保留 currentStage 兜底',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('bb2f5ab5', 'tickets'),
    probe: ['.stages[data-unknown]', '.stg-unknown', '.stages .st'],
    assert: "unknown && stgUnknown.includes('阶段未知') && stages.length === 5",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-2.1',
    text: 'delivery() 无 merge / publish 字面量 none',
    kind: 'static',
    reach: 'repo',
    probe: ['web/src/features/autopilot/vm.ts'],
    assert: "!source.includes(\"merge: 'none'\") && !source.includes(\"publish: 'none'\")",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-2.2',
    text: '具备真值后任务页与交付页一致',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      { reach: REQ('b42c84c7', 'tickets'), probe: ['.deliv .dv b'], assert: "deliv[2].includes('已合并')" },
      {
        reach: REQ('b42c84c7', 'delivery'),
        probe: ['.cvgcard .gh .hl', '.fine'],
        assert: "header.includes('已合入') && fine.includes('已合入')",
      },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-2.3',
    text: 'git 取不到显示「未知 / 读取中」且能收敛',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      { reach: REQ('b42c84c7', 'tickets'), probe: ['.deliv .dv b'], assert: "deliv[2].includes('读取中') || deliv[2].includes('未知')" },
      { reach: REQ('b42c84c7', 'delivery'), probe: ['.cvgcard .gh .hl'], assert: "header !== '不能合'" },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-2.4',
    text: '保留两格、交付页唯一出口',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      { reach: REQ('b42c84c7', 'tickets'), probe: ['.deliv .dv', '.dl'], assert: 'cells.length === 4 && labels.includes(合并) && labels.includes(发布)' },
      { reach: REQ('b42c84c7', 'delivery'), probe: ['.btn.primary'], assert: 'mergeButtons.length === 1' },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-2.5',
    text: '首次进入即具真值、同源一致；停留期间无额外 git 调用',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      { reach: REQ('b42c84c7', 'tickets'), probe: ['.deliv .dv b'], assert: 'gitRequests === 1 && deliv[2].includes(已合并)' },
      { reach: REQ('b42c84c7', 'delivery'), probe: ['.cvgcard .gh .hl'], assert: "header.includes('已合入')" },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.1',
    text: '分母 0 时度量行无任何百分比、走「无验收标准」空态',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('e2e-req-ac0', 'delivery'),
    probe: ['.metrics .mc', '.metrics'],
    assert: "chips.length > 0 && !metrics.includes('%') && metrics.includes('无验收标准')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.2',
    text: '度量行标签与数字分离',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('b42c84c7', 'delivery'),
    probe: ['.metrics .mc'],
    assert: 'chips.every((c) => c.firstElementChild.tagName === "I" && c.childNodes.length > 1)',
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.3',
    text: 'acceptance 缺省按空清单、AC=0 关单不可达',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('e2e-req-ac0', 'delivery'),
    probe: ['.btn.primary[disabled]', '.why', '.sum b'],
    assert: "markDone.disabled && why.includes('无验收标准') && !sum.includes('已关单')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.4',
    text: '票行无清单外 acN，空清单不渲染',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('e2e-req-ac0', 'tickets'),
    probe: ['.trow .tn small'],
    assert: 'rows.every((r) => !/ac\\d+/.test(r))',
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.5',
    text: '票行「覆盖 acN」与 AC 清单同源',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('e2e-req-pending', 'tickets'),
    probe: ['.trow .tn small'],
    assert: "rows.every((r) => ['AC-1.1', 'AC-1.2', 'AC-1.3'].some((id) => r.includes(id)))",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.6',
    text: '历史 done + AC=0 不宣称验收通过、显式 0 条',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('e2e-req-ac0', 'delivery'),
    probe: ['body', '.kv .v'],
    assert: "!body.includes('全部完成') && !body.includes('验收通过') && kv.includes('0 / 0')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-3.7',
    text: 'AC=0 时交付页「一键合入」不可达、任务页给同源原因',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      { reach: REQ('e2e-req-ac0', 'delivery'), probe: ['.btn.primary[disabled]', '.why'], assert: "merge.disabled && why.includes('无验收标准')" },
      { reach: REQ('e2e-req-ac0', 'tickets'), probe: ['.deliv .dv small.why'], assert: 'taskWhy === deliveryWhy' },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-4.1',
    text: 'gitState === null 的任意一帧卡头 ≠「不能合」',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('b42c84c7', 'delivery'),
    probe: ['.cvgcard .gh .hl'],
    assert: "header !== '不能合'",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-4.2',
    text: '读取中卡头 + 中性色，与正文不矛盾',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('b42c84c7', 'delivery'),
    probe: ['.cvgcard .gh .hl', '.cvgcard', '.gb'],
    assert: "header.includes('读取中') && !card.classList.contains('hot') && hint.includes('正在读仓库状态')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-4.3',
    text: 'gitBlocked 提示出现在合并按钮上方',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('b42c84c7', 'delivery'),
    probe: ['.why', '.btn.primary'],
    assert: 'why.getBoundingClientRect().bottom <= btn.getBoundingClientRect().top',
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-4.4',
    text: 'git 落地后卡头同步，首帧不残留',
    kind: 'e2e',
    viewport: DESKTOP,
    reach: REQ('b42c84c7', 'delivery'),
    probe: ['.cvgcard .gh .hl'],
    assert: "header.includes('已合入')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-5.1',
    text: '375 方案 tab cvthr/667 ≥ 0.40',
    kind: 'human',
    viewport: NARROW,
    reach: REQ('b42c84c7', 'session'),
    probe: ['.cvthr'],
    assert: 'cvthr / 667 >= 0.40',
    preRed: 'na',
    evidence: 'human',
    note: '不回退守门，非「优化到达标」；规则 7 豁免',
  },
  {
    id: 'AC-5.2',
    text: '375 固定区 + composer / 667 ≤ 0.55',
    kind: 'human',
    viewport: NARROW,
    reach: REQ('b42c84c7', 'session'),
    probe: ['.ap-top', '.cvtabs', '.cvcomposer'],
    assert: '(apTop + sbNote + cvtabs + composer) / 667 <= 0.55',
    preRed: 'na',
    evidence: 'human',
    note: '不回退守门；规则 7 豁免',
  },
  {
    id: 'AC-5.3',
    text: '375 stages 并进 cvtabs，摘要折法可点开',
    kind: 'e2e',
    viewport: NARROW,
    reach: REQ('b42c84c7', 'session'),
    // 验证法以 requirement.md 的块为准（块优先）：伪元素文本 + 容器几何。
    probe: ['.cvtabs', '.cvtabs > .stages', '.cvtabs .stages::before'],
    assert:
      'cvtabs.scrollWidth <= cvtabs.clientWidth && stages.scrollWidth <= stages.clientWidth && stages.getBoundingClientRect().right <= 363',
    preRed: 'unproven',
    evidence: 'command',
    note: '伪元素配几何（scrollWidth + getBoundingClientRect）；40a20f1 测试已有同判据',
  },
  {
    id: 'AC-5.4',
    text: '非编辑态 composer clientHeight ≤ 64',
    kind: 'e2e',
    viewport: NARROW,
    reach: REQ('b42c84c7', 'session'),
    probe: ['.cvcomposer'],
    assert: 'composer.clientHeight <= 64',
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-5.5',
    text: '交付页 375 .wrap ≥ 0.40；375 / 1264 .cvtabs 不横向溢出',
    kind: 'human',
    viewport: MID,
    // 验证法以 requirement.md 的块为准（块优先）：容器级判据。
    // 文档级 scrollWidth-innerWidth 改前即 -10（恒真），已删；新断言无改前原始输出。
    steps: [
      {
        viewport: NARROW,
        reach: REQ('b42c84c7', 'delivery'),
        probe: ['.wrap', '.cvtabs'],
        assert: 'wrap.clientHeight / 667 >= 0.40 && cvtabs.scrollWidth <= cvtabs.clientWidth',
      },
      {
        viewport: MID,
        reach: REQ('b42c84c7', 'delivery'),
        probe: ['.cvtabs'],
        assert: 'cvtabs.scrollWidth <= cvtabs.clientWidth',
      },
    ],
    preRed: 'unproven',
    evidence: 'command',
    note: '容器级 .cvtabs 取代文档级恒真断言；改前红不可回溯，记未证',
  },
  {
    id: 'AC-6.1',
    text: '同一份派生状态，组件不各自用 finished 推导',
    kind: 'static',
    reach: 'repo',
    probe: ['web/src'],
    assert: "!source.includes('finished || allDone')",
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-6.2',
    text: '「是否全部完成」布尔仅 1 处计算、其余为引用',
    kind: 'static',
    reach: 'repo',
    probe: ['web/src'],
    assert: '(source.match(/allDone\\s*=/g) || []).length === 1',
    preRed: 'unproven',
    evidence: 'command',
  },
  {
    id: 'AC-6.3',
    text: 'none / unknown 渲染为「未知 / 读取中」',
    kind: 'e2e',
    viewport: DESKTOP,
    steps: [
      { reach: REQ('b42c84c7', 'tickets'), probe: ['.deliv .dv b'], assert: "deliv[2].includes('读取中') || deliv[2].includes('未知')" },
      { reach: REQ('b42c84c7', 'delivery'), probe: ['.cvgcard .gh .hl'], assert: "header.includes('读取中') || header.includes('未知')" },
    ],
    preRed: 'unproven',
    evidence: 'command',
  },
]

/** 把 flat 条目（reach/probe/assert）与 steps 条目统一成 steps 数组。 */
export function stepsOf(entry) {
  if (Array.isArray(entry.steps) && entry.steps.length) return entry.steps
  return [{ reach: entry.reach, probe: entry.probe, assert: entry.assert }]
}

/** 单条 AC 的 reach 页面（去重，供规则 5 逐页探测）。 */
export function reachesOf(step) {
  const r = step.reach
  return Array.isArray(r) ? r : [r]
}

/**
 * e2e 验收豁免唯一落点（唯一读取方：web/e2e/ac-audit/waiver-check.mjs）。
 *
 * 用途：employees*.spec.mjs 的 viewport / 期望文本变更若没有对应 waiver，
 * 后置检查直接拦截——防止为了过测试悄悄改视口或放宽断言。
 * 字段必填：{ spec, viewport, reason, approver, commit }
 *   spec      受影响的 spec 相对路径（web/e2e/employees*.spec.mjs）
 *   viewport  涉及视口，如 "1366x768" / "390x844" / "all"
 *   reason    为什么必须改期望/视口
 *   approver  批准人/批准来源
 *   commit    引入该变更的提交（7-40 位 hex，须存在于仓库）
 */
export const WAIVERS = [
  {
    spec: 'web/e2e/employees-sessions.spec.mjs',
    viewport: '1366x768',
    reason:
      'P0 Q4 按任务要求补 1366×768 桌面 /tasks 可达与筛选/搜索/分页/行内改模型断言（只增不减，未放宽既有 390 断言）',
    approver: '用户（P0 质量门禁任务指令）',
    commit: '5f64ef3',
  },
]
