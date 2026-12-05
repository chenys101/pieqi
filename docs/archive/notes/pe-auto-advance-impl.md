# PE 自动推进 v5.2 · 实现说明

> ⚠️ **已归档（2026-12-05）**：现状与缺口已并入 [`docs/ui-design/pe-interaction-contract.md`](../../ui-design/pe-interaction-contract.md) §10。本文只作实现过程记录。

| 字段 | 值 |
|---|---|
| 状态 | 已落地（新路由并存，旧页未动） |
| 日期 | 2026-11-27 |
| 原型 | `build/_pe_analysis/pe-ui-v3.html`（v5.2，18 屏） |
| 交互定案 | [pe-auto-advance-ui.md](pe-auto-advance-ui.md)、[pe-ui-interaction.md](pe-ui-interaction.md) |
| 入口 | `/requirements/:id/auto`（`RequirementPage` 头部有「自动推进」按钮） |

## 1. 落地方式

**新路由并存**：老 `RequirementPage.vue` 一行没改（只在头部加了入口按钮），
`/requirements/:id` 仍是表单式那一套。判定这一版可用之后再切默认入口 ——
旧页有拆票 / 提案 / 阻断那一整套，替换要单独一轮。

```
web/src/pages/RequirementAutoPage.vue        页面壳：数据加载、视图路由、动作
web/src/features/autopilot/
  vm.ts                                      真实接口 → 界面结构（唯一数据来源）
  autopilot.css                              全部规则挂在 .ap 下，映射产品令牌
  types.ts                                   ApOption / ApArtifactItem / ApChip
  SessionView.vue                            四章合成一条流
  DocView.vue / TicketsView.vue / TicketView.vue / IdleView.vue / SpecView.vue
  components/ApStageBar|ApOptions|ApAskDock|ApComposer|ApArtifactRail|ApCard|ApMsg|ApGate|ApDecidedFolds
  components/ChapterIntent|ChapterBusiness|ChapterSolution|ChapterEngineering
```

视图由 query 决定：`?v=doc|tickets|spec`，`?t=<taskId>` → 票详情，其余为会话面。

## 2. 数据全部走真接口，缺什么就地降级

| 界面需要 | 后端实际 | 处理 |
|---|---|---|
| 四章 stage | `PlanDraft.stage` 有 6 个常量（含 `system`/`review`） | **读时映射**：`system→solution`、`review→publish`，不写迁移 |
| 当前章 | 有时 `stage` 为空 | 有 nodes/assertions 时按内容推导，否则算 Intent |
| 改动点分组 | `NodeRevision` 是平的，没有 group 字段 | 用依赖边推导：test 票 `depends_on` 开发票 ⇒ 同属一个改动点；同一 `node_id` 的多次执行（`attempt`）仍算一行 |
| 规划会话载体 | **没有**（没有 per-turn 消息流） | 会话里每一条都由 `PlanDraft.assertions` 渲染；自由输入落成 `assumption`（最小可用替代，页面里有注释） |
| 回答待定 | `open_question` 是真断言 | 落成 `decision` + `accepted_by`，门禁真的跟着变（实测阻断项会从 open_question 换成 assumption） |
| 自检第 4 项「预览可构建」 | 需要服务端跑构建 | 返回 `null`，界面写「需要在服务端跑构建，本页判不了」 |
| 「你回来时变了什么」 | 没有接口 | `localStorage` 的 `pieqi.auto.seen.<id>` 当基线，`updatedAt > lastSeen` 推出 |

## 3. 门禁是双重的

前端能算的三项（AC 覆盖 / 依赖无环 / 每票有验法）与后端 `PublishBlockers`
**不是一回事**。实测踩过的坑：四项自检全绿、主按钮却点不动，
原因是后端还卡着 `assumption needs accepted_risk: …`。

所以 `ChapterEngineering` 除了自检行，还把 `publish_blocked` **原样列出来**
（`.blkitem`，标题是人话，正文是后端原文），并给一个「接受这些默认」按钮：

- 点它 → 把 `kind==='assumption' && !accepted_risk` 的断言置为已接受并 PUT 回 draft；
- `patchDraft` 用 `'publish_blocked' in res` 判断，**不能用 `?? base`**：
  Go 的 nil slice 序列化成 `null`，`null ?? base` 会保留旧的阻断数组 ——
  表现就是「门开了、按钮还是灰的」（本轮修的正是这个）。

主按钮 disabled 时，原因写在按钮**左边**（原型边界页的定论），不放 tooltip。

## 4. 验收记录（Playwright，真接口真数据）

演示需求 `4e45be1c-09b9-43f5-bd8b-aa2526217ebb`（12 条 AC / 6 个 node / 3 组改动点）。

| 项 | 结果 |
|---|---|
| 18 屏内容 | 均已落到页面（会话 / 文档 / 票列表 / 票详情 / 说明四 tab / 空闲 / 边界态） |
| 横向溢出 | 1366×768、1440×900、390×844 下 `documentElement` 与 `.ap` 均为 0 |
| 已答决策折叠 | `.cvfold` 3 行，点「回看」展开原文 + 确认人 + 来源 |
| 门禁展示 | 阻断态：1 条 `blkitem` + 主按钮 disabled + 「还有 2 项没过」；点接受后 `blkitem` 归零、按钮可点 |
| 文档面筛选 | 标签数字与可见行完全一致：全部 12 / 待你定 2 / 按默认 2 / 已定 8 |
| 窄屏阶段条 | `data-brief` = 「Engineering · 第 4/5 段」，点一下展开 56px，仍无横滚 |
| 右栏 | ≥820px 显示，390 隐藏（入口是「产物」tab） |
| console | 无错误 |

## 5. 还没做的

- **切默认入口**：`/requirements/:id` 仍指向旧页。
- **撤销窗口**（原型附录「确认后 30 秒内可撤销」）：后端没有对应能力，未做。
- **规划会话的轮次**：`assertions` 上没有轮次字段，界面固定写「第 1 轮」。
- 前端自检红了之后，用户只能「回去改 Solution」—— 没有就地改 `covers_ac` 的入口（后端也没开这个口）。

## 6. 空需求为什么「卡住」，以及过门（2026-11-27 补）

线上真实需求（`f289d688`，16:17 建的 `staV1.0.1`）打开 `/auto` 时停成空 Intent 章，看着像卡死。
查下来是三件事叠在一起：

1. **这条需求是空壳**：`assertions` / `nodes` / `acceptance` / 任务全为空，事件只有一条 `created`。
2. **这一版没有生成引擎**：`PlanDraft` 唯一写入方是 `PUT /plan/draft`（人手或 agent 直接调），
   没有规划会话、没有 runner。所以「agent 读需求写断言」这一步在实现里根本不存在 ——
   我在 §2 写成「后端没有」，但**界面没给出路**，空需求就成了死路。
3. **没有过门动作**：`currentStage` 只能靠内容推一次，`draft.stage` 没人推进，
   所以即使有内容也永远停在当前章。

补的三处：

- **空态横幅**（`data-role="empty-plan"`）：明说「这一版不会自己生成」，并给「去旧版规划」出口；
  同时告诉用户可以在输入框写一句（会落成 `assumption`）。
- **人工过门**（`.nextgate`）：「这一章没问题？[进入 X]」→ `PUT draft.stage = 下一章`。
  写的是真字段，不是前端状态。过不了时给原因：Intent 空→「先在下面写一句」；
  Business 没 AC→「AC 只能去旧版补」（带「去旧版」链接）。
  Engineering 之后不给按钮 —— 那一章的推进是「确认改动点」。
  **runner 落地后删掉这块，改回自动切章。**
- ★ **`currentStage` 的判据修了**：原来 `normalizeStage` 把空串和 `'intent'` 都归成 intent，
  于是「明确写过 stage=intent」被当成「没写过」而走内容推导 —— 用户在 Intent 里写第一条断言，
  章立刻跳到 Business，**他刚写的那句被折进「已过章」里看不见了**。
  现在只有 `stage` 为空串才推导。

验证（生产 `:3000`，PID 20180）：空需求显示横幅 + 去旧版按钮 + 门条提示、无横向溢出；
演示需求仍是 Engineering 6 张票、主按钮可点、无过门按钮（不回归）。
