# Design · 【pieqi】需求详情UI优化

> 章程 `ssdd-7` · 第 3 章（Design）· 需求 id `3b8a8820-e57b-4371-b5ca-16a0df3da3e0`
> 输入：`intent.md`、`requirement.md`（29 条 AC，定稿 `82f5617`）+ 用户已核的代码事实
> **版本**：本版按 2026-12-07 补全代码标识符后的指令重写，取代标识符缺失版；口径以本版为准。
> **本章不改 AC、不拆票**：只定实现路径与 29 条 AC 的验法。第 3 章禁止改 AC，若判出某条不可实现只能退回第 2 章。
> 本章不含「评审既有文档是否合理」的判断：第 2 章 §2 / §2.1～2.3 已把评审结论全部收口在 `requirement.md` 本身，无遗留的既有仓库文档需要落笔，第 4 章也不派评审类票。

## 1. 现状与约束

**现状（结论散落，UI-006 的根因）**

| 现状 | 代码（本条已核） | 后果 |
|---|---|---|
| 「是否全部完成」只有 `allDone` 一处 computed，但被 `finished \|\| allDone` 混用 | `TicketsView.vue:127` 定义，`:133` / `:165` 引用 | `status=done` 无条件写「全部完成 · 验收待确认」；`finished` 不是完成度判据 |
| 节点级 `ticketCounts` 与票级 `ticketSum` 两套口径 | `vm.ts:676-688`、`TicketsView.vue:101-110`、`DeliveryView.vue:205` | 「5/6」与「7 张票全部完成」并存 |
| `delivery()` 纯函数只吃 `tickets + rows`，`merge` / `publish` 是字面量 `'none'` | `vm.ts:817-827` | 任务页恒「未合并 / 未发布」，与交付页相反 |
| `gitStatus` 按视图懒拉，只在 `view === 'delivery'` 时 `refreshGit()` | `RequirementAutoPage.vue:251-253`、`:477`、`:1838`（`:git` 只给 `DeliveryView`）；通道 `GET /api/requirements/:id/git`（`services/api/requirements.ts:216`） | 任务 tab 上无 git 真值 |
| `metricChips` 模板拼串、分母 0 无特判 | `DeliveryView.vue:186`、`:213`（chip 结构 `<i>{{ c.k }}</i>{{ c.v }}`） | `100%（0/0）` |
| 关单只看后端 `can_mark_done`，合并只看 `canMerge` | `doneBlocked` `DeliveryView.vue:96-103`（`:99` 认 `outcome.can_mark_done`）、`canMerge` `:159`、按钮 `:280` / `:326`、`TicketsView.vue:207` | AC=0 时 `0<0` 恒假，闸门失效 |
| 阶段条第 5 段恒为「发布 / 自检」占位 | `ApStageBar` 全站唯一使用点 `RequirementAutoPage.vue:1663`；`buildStages` 唯一调用点 `:898` **不传 tickets** ⇒ `vm.ts:163` / `:165` 的 `exec && exec.total > 0` 两个分支是**死分支** | 第 5 段 label 恒「发布」、note 恒「自检」；5 条 done 的 stage 为 split×4 / 空×1、无 publish ⇒ `cur < CHAPTERS.length` ⇒ 恒 `todo` |
| 375 **方案 tab 的 `.cvthr` 是规划会话线程容器**（`SessionView.vue:345`，内容开头「规划会话 上一轮已结束，可以接着聊…」），与交付 tab 的 `.wrap` 是两个容器（后者实测 348/667=0.522），别改错对象。**无 PWA 安装条时已达标**：用户实测 `.cvthr` 330 / 270 ⇒ 0.495 / 0.405，(固定区+composer)/667 ⇒ 0.271 / 0.361；报告 0.337 只在**安装条可见**时出现（48 + 固定区 203 + 导航 56 ⇒ 224/667 = 0.336） | `autopilot.css:226-300`、`:2286-2330`；`SessionView.vue:345`；`ApStageBar.vue:29`、`:1663-1664` | 安装条场景首屏看不到一个完整块；AC-5.1 / 5.2 是**不回退守门**，不是「优化到达标」 |

**约束（越界即退回）**

1. **29 条 AC 一条不改、不增不减**；本章不认为任何一条不可实现。
2. **R-4 纯前端**：不改 `markDone`、不改接口、不动 SQLite、不改 `docs/CONTEXT.md` 词义、不新增 ADR。
3. **不动 `web/src/styles/tokens.css`**（DESIGN.md §2）；颜色只用既有 token。
4. **产品决定（2026-12-07）**：本轮不做发布环节（交付环境因机器 / 系统 / 公司而异，无法统一）。第 5 段只作占位，保留 `label` / `note` 逻辑不变、**不新增数据源**、不设终态标记、不给操作入口、不表达待办。
5. **不得改写 `plan_draft.stage` 事实**（AC-1.5）：保持 `Split=cur` /「发布 `todo`」；done + stage 空须显式给「无规划记录 / 阶段未知」；**进行中需求必须保留 `currentStage`（`vm.ts:111-118`）对空 stage 的 `intent` 兜底**（`:100-108` 注释：否则用户在 Intent 写第一条断言时章会自己跳到 Business），不得改成「阶段未知」。§3.2 的呈现决策**不改 AC-1.5**，只是把它这两句话在同一屏上摆好。
6. **不碰 `plan_draft.nodes`**：`PlanNodeRevision`（`types/requirement.ts:283-303`）无 `status` / `state` / `done`。AC-1.2 只用 `TicketVM.state !== 'ok'` 分组取 `title`：`vm.ts:420` 六值 `ok \| run \| wait \| queue \| bad \| cancelled`、`:466-473`、`buildTickets`（`RequirementAutoPage.vue:813`）。
7. **`finished`（`req.status === 'done'`）只作时态，不参与布尔结论**；组件不再各自写 `finished \|\| allDone`；完成度唯一判据是节点级 `ticketCounts.done/total`。
8. **不改 `ApStageBar` 的 `items` 数量与 `buildStages` 返回结构**：375 折法（`autopilot.css:2286-2314` 的 `::before { content: attr(data-brief) }` + `.expanded` 展开）依赖 5 段结构，撞它就会撞 AC-5.3 / O-16。
9. **不改 `blank` / `inherited` 判据**（`RequirementAutoPage.vue:937-962`、`v-if="!inherited && !blank"` 于 `:1663`）：bb2f5ab5 是 done + stage 空 + 0 AC 但**有 9 张票** ⇒ `counts.total !== 0` ⇒ `blank=false` ⇒ 阶段条渲染；若改 `blank` 让阶段条消失，反而无法呈现「阶段未知」。
10. 验收在隔离环境（`:3100` vite + `:3101` mock API、内存夹具，不占现网 / 不连远端实例）；jsdom / vitest 绿灯不算验收（AGENTS 速查 11、`docs/testing/ui-e2e.md`）。
11. **§4 每条验法必须可执行**：第 2 章 §4 承诺「其余验法类型在第 3 章同样落到可执行 DOM 断言」，本章所有验法均为 `page.evaluate` 取值断言 / 静态检查 / 请求计数 / 交互层点击断言，不依赖肉眼判读，每条验法都带命令或断言。

## 2. 方案候选

> 真实取舍只有一个：**完成度结论在哪一层算一次**。其余改动（git 拉取时机、AC=0 硬拦、375 折叠、卡头加载态）都是这一层的下游，无架构级取舍，不另列方案。

### 方案 A 在 `vm.ts` 新增需求级派生层（推荐）

- **思路**：按本条建议，在 `vm.ts` 建一个需求级 VM（**代码里目前无 `RequirementVM` 同名类型，已核；本轮新增纯函数 `completionVM()` 承担该层**），一次算出完成态全部结论，全页只引用它：

  ```
  completionVM({ req, tickets, acRows, gitState }) → {
    taskDone, taskTotal,          // 节点级 ticketCounts，唯一完成度判据
    acGreen, acTotal,            // rows.filter(covering.length>0)
    allDone,                     // 唯一「是否全部完成」布尔：taskTotal>0 && taskDone===taskTotal
    finished,                    // req.status==='done'，仅作文案时态
    acceptancePending,           // acGreen < acTotal
    merge, publish,              // 四态显式，来自 gitState；未知 ≠ none
    blockedReason                // acTotal===0 时「无验收标准，不能关单 / 合并」
  }
  ```

  `TicketsView`、`DeliveryView`、`ApStageBar`（unknown 呈现）、`RequirementAutoPage` 全部消费同一结果；**组件内不再写 `finished || allDone`、不再各自推导布尔**。
- **收口决策（P1-1，选 A 不用 B）**：`DeliveryVM` **删掉** `merge` / `publish` 两个字段，改由 `completionVM` 提供；`DeliveryView` / `TicketsView` 一律读 `completion.merge/publish`。`delivery(tickets, rows)` **签名真不变**、也不再碰 git，AC-2.1 的 grep 自然无命中。放弃 B（加第三可选参 `git?`）：「保留签名」那句要改，且语义从「交付四态」扩成「四态 + git」，`delivery()` 又变成什么都装的袋子。
- **改动面**：`vm.ts`（+1 纯函数、`DeliveryVM` 删 `merge`/`publish`、`delivery()` 不再碰 git）、`RequirementAutoPage.vue`（VM 装配 / git 拉取时机 / `stageUnknown`）、`TicketsView.vue`、`DeliveryView.vue`、`ApStageBar.vue`（+1 可选 prop）、`ApComposer.vue` + `autopilot.css`（375）、`vm.spec.ts` + `web/e2e/`（验法）。
- **代价**：改动面中等（约 7 个前端文件 + 1 个新纯函数）；风险低 —— 纯前端、无数据迁移、单 PR 可回滚；维护上完成度口径收敛到一处，后续新增显示位置只需引用，不会再长出第二套判据。
- **风险**：`completionVM` 若被各组件「再算一次」就退化；靠 AC-6.1 / 6.2 的静态检查守住「仅 1 处赋值」。

### 方案 B 扩 `delivery()` 的返回字段

- **思路**：不新增函数，把 `allDone` / `finished` / `blockedReason` / `merge` / `publish` 直接塞进 `DeliveryVM`，让 `TicketsView` 消费 `delivery.allDone`。
- **改动面**：比 A 少一个文件（`vm.ts` 内改 `DeliveryVM` 接口 + `delivery()`）。
- **代价**：`delivery(tickets, rows)` 是纯函数、只吃两个入参，语义是「交付四态」；要算 `finished` / `blockedReason` / `merge` 必须引入 `req` / `gitState`，改签名并把「需求级完成度」塞进「交付四态」，容易再次把节点级 / 票级混进去 —— 正是 UI-006 的根因。
- **风险**：接口语义漂移，`DeliveryVM` 变成什么都装的袋子；后续加字段无约束。
- **放弃原因**：与「结论只在一处、且这一处语义单一」的目标相反；A 用新函数明确划出「需求级派生层」，B 是把边界继续糊在交付四态里。

### 方案 C 各组件各自 `computed`（现状）

- 不是候选，是 UI-006 / G-09 未命中的根因；列出只为说明 A、B 的共同前提：**必须上提到派生层**，否则 29 条 AC 中 AC-1.1 / 1.3 / 1.4 / 6.1 / 6.2 无法同时成立。

## 3. 选定方案与理由

**选方案 A。** 理由：① 唯一 `allDone` 赋值落在 `completionVM`，直接满足 AC-6.2 的静态断言；② `finished` 被降级为时态字段、不再参与 `finished || allDone`，满足 AC-1.3 / 6.1；③ 票数口径只在 `completionVM` 取节点级，满足 AC-1.4；④ `merge` / `publish` 由 `completionVM` 从 `gitState` 算出、未知显式，`delivery()` 不再碰，满足 AC-2.1～2.3 / 6.3；⑤ 纯前端、不改后端、不动 `tokens.css`，满足全部硬约束。方案 B 的语义漂移会让 AC-6.1 / 6.2 失去可静态验证的落点。

### 3.1 实现路径（模块级，不是票）

1. **`vm.ts`**：新增 `completionVM()`；**`DeliveryVM` 删掉 `merge` / `publish` 两个字段**，`delivery(tickets, rows)` 签名真不变、不再返回这两个字段、不再碰 git（AC-2.1，P1-1 选 A）。`RequirementAutoPage` 把 `completion` 结果传给 `TicketsView` / `DeliveryView`，两视图统一读 `completion.merge/publish`。**`buildStages()` 一行不动**（第 5 段占位、`vm.ts:163` / `:165` 的 label / note 逻辑、items 结构保持）。
2. **`RequirementAutoPage.vue`**：
   - 装配 `completionVM`，把 `deliveryVM` / `counts` / `finished` 统一改为消费同一结果；
   - **AC-2.5**：保持现有 `gitStatus` ref（不为一次调用引入全局 store），把 `refreshGit()` 触发从「仅 `view==='delivery'`」改为「任务 tab 或交付 tab **首次进入各拉一次**、用已加载标记防重复、**不随 2.5s 软刷新**重拉，仅在合并 / 批量人验 / 回收等写动作后刷新」。通道仍是 `GET /api/requirements/:id/git`（`services/api/requirements.ts:216`，普通 HTTP、按请求数可观测）；实现可换 fetcher，行为按 AC-2.5 约束；
   - 新增 `stageUnknown = req?.status === 'done' && !(draft?.stage ?? '').trim()`，传给 `ApStageBar` 的 `unknownNote`（见 3.2）；`stageUnknown` 为真时 `stages` computed 在**呈现层**把前 4 段 `state` 归一为 `todo`（`buildStages` 本身不动、items 数量不变），第 5 段原样；
   - 不改 `blank` / `inherited` 判据。
3. **`TicketsView.vue`**：汇总条 `v-if="finished || allDone"` 改为 `v-if="completion.allDone"` 写「全部完成」；`finished && !completion.allDone` 另写「已关单，但有 N 个节点未完成」并指出**含未完成票的节点标题**（按 `TicketVM.state !== 'ok'` 分组取 `title`，`vm.ts:420` / `:466-473` / `:813`，AC-1.2）；「验收待确认」改按 `completion.acceptancePending`（AC-1.3）；`.deliv .dv` 两格消费 `completion.merge/publish`（AC-2.2 / 2.3 / 6.3），**合并格内新增 `<small class="why">{{ completion.blockedReason }}</small>`**（AC-3.7 的承载位，与交付页 `.why` 同取一个字段 ⇒ 字符串必然相等；现状 `TicketsView.vue:191-200` 的 `.dv` 只有 `.dl` + `<b>`、`grep why` 零命中）；票行 `覆盖 acN` 用 AC 清单过滤后渲染（AC-3.4 / 3.5）；「合并到 main」（`:207`，`emit('mergeHelp')`）对应 `RequirementAutoPage.vue:1817` 的 `@merge-help="go('delivery')"` 导航，**不设禁**（AC-3.7）。
4. **`DeliveryView.vue`**：`.sum` 结论条消费 `completion`（AC-1.1）；`metricChips` 在分母 0 时走**独立空态分支**，不拼任何百分比、chip 结构仍为 `<i>{{ c.k }}</i>{{ c.v }}`（`:186` / `:213`，AC-3.1 / 3.2）；`doneBlocked`（`:96-103`）在后端 `outcome.can_mark_done` 之外补**前端硬拦** `acTotal === 0`，`.why` 直接返回 `completion.blockedReason`（AC-3.3，与任务页 `small.why` / 按钮旁 `.why` 同源）；**`canMerge`（`:159`）补 `acTotal > 0`**（以 `counts.total`（`:88-93`，后端总账为准）为 `acTotal` 口径），「一键合入」（`:326`）的 `:disabled="busy || !canMerge"` 不改表达式即可硬拦，并给同源的不可合并原因（AC-3.7，同样取 `completion.blockedReason`）；`gitState === null` 时卡头 `:header-right` 写「读取中…」、`:tone` 用中性（非 `hot`），`gitBlocked` 提示上移到按钮上方（AC-4.1～4.3）。注：`acTotal=0` 且 git 已落地时卡头显示「不能合」是同源结论，不与 AC-4.1（`gitState === null` 帧）冲突。
5. **`ApStageBar.vue`**：新增可选 prop `unknownNote?: string`（默认空，不传时行为与现状完全一致）；见 3.2。
6. **`ApComposer.vue` + `autopilot.css`（375 段）**：非编辑态 composer 收成单行（`clientHeight ≤ 64`）、点开恢复原高（AC-5.4）；把 `.stages` 并进 `.cvtabs` 行（省 37px），**保留** `data-brief` 摘要与 `.expanded` 折法（AC-5.3 / O-16）；不改 `tokens.css`。
7. **`ApStageRail.vue`**：只做同类核对，不改四段语义（R-7）。

### 3.2 done + stage 空：前 4 段「阶段未知」与第 5 段占位的叠加呈现（二选一）

> 用户本条明确：**这不改 AC-1.5**，只是把它的两句话（「不得全部未开始」+「保持 split / 第 5 段事实」）在同一屏上摆好。

| 候选 | 做法 | 结论 |
|---|---|---|
| ① 整体一条「无规划记录」横跨 | `ApStageBar` 在 `unknownNote` 时不渲染 `v-for` 的 5 段，只渲染一条横跨文案 | **放弃** |
| ② 前 4 段灰化 + 显式「阶段未知」，第 5 段照旧占位 | 保留 5 段 `v-for` 与 `data-brief`；前 4 段 `.st` 用 `unknown` class（既有 `var(--text4)` / `--border-subtle`，不新增 token）、各带小字「阶段未知」，容器叠一条「无规划记录」说明；第 5 段保持 `todo` + `label=发布` + `note=自检` | **选定** |

**选 ② 的理由**：
1. 保留 `buildStages` 返回的 5 段 items 与 `ApStageBar` 的 `v-for`，**不动 label / note 逻辑、不新增数据源**，符合产品决定与硬约束 4、8。
2. 第 5 段照旧「发布 / 自检」占位，与产品决定「第 5 段只作占位、不表达待办」一致。
3. **候选 ① 会撞 AC-5.3 / O-16**：375 折法靠 `autopilot.css:2290-2313` 的 `::before { content: attr(data-brief) }`（「第 n/5 段 · 展开」）与 `.expanded` 展开 5 段；整体横跨后 `data-brief` 的「n/5」与展开后的 5 段都失去对象。
4. AC-1.5 要「显式给出无规划记录 / 阶段未知、且不得以 `Intent=cur` 或四段全 `todo` 代替」：② 把前 4 段 `state` 归一为 `todo`（DOM 上不再有 `cur` class、不出现 `Intent=cur`），且带「阶段未知」小字 + 容器「无规划记录」说明，不是光秃秃「四段全 todo」；① 也能满足文案，但牺牲结构。
5. **进行中需求**（stage 空、0 断言 0 节点）不传 `unknownNote`，`currentStage`（`vm.ts:111-118`）的 `intent` 兜底原样保留（AC-1.5 括号限定、§1 约束 5）。

具体呈现：`stageUnknown` 为真时 `ApStageBar` 渲染 `<span class="stg-unknown">无规划记录 / 阶段未知</span>` 置于 5 段之前；`index < 4` 的 `.st` **保留 `s.state` class** —— 按 `ApStageBar.vue:36` 的 `<span class="st" :class="s.state">`，写成 `:class="[s.state, unknownNote ? 'unknown' : '']"`（**不写** `unknownNote ? 'unknown' : s.state`，否则 `.st.todo` 样式会丢，`.st.done` / `.st.cur` / `.st.todo` 都有样式依赖），并把 `<small>` 写「阶段未知」；`index === 4` 完全按 `items[4]` 原样（`todo` / 发布 / 自检）。

`state` 来源：`stageUnknown` 为真时 `stages` computed 已把前 4 段归一为 `todo`，这正是 `stageIndex('') = -1` 时 `buildStages` 天然给出的形态（`vm.ts:84-86`，`CHAPTERS.findIndex` 未命中 ⇒ `i < cur` / `i === cur` 均不成立 ⇒ 四章全 `todo`、无 `cur`）—— 正是 AC-1.5 要的，同时 `buildStages` 本身一行不动；`ApStageBar` 的 `:class` 里 `s.state` 原样保留（P2-2）。

`.stages` 的 `data-unknown` **仅在 `unknownNote` 非空时输出**（`:data-unknown="unknownNote || null"`）；§4 的 ②③ 两组夹具依赖「该选择器不命中」，不依赖其他条件。

### 3.3 与第 2 章评审结论的关系

第 2 章 §2 的逐条结论表、§2.1～2.3 的复核结论、§6 的默认值收口、§7 的前提 / 未定 / 交付前置，均已落在 `requirement.md` 内并定稿。产品决定（本轮不做发布环节）也已落在 `requirement.md` §7.2 与 `intent.md` §7。**本章无需要「改哪几处、怎么改」的既有仓库文档**，AC 不受影响；第 4 章只安排实现票与测试票，不派「评审既有文档」类票。

## 4. 每条 AC 的验法

> 全部 29 条逐条覆盖。所有验法都是可执行断言：`page.evaluate` 取指定选择器的文本 / 数值并断言、静态检查（`grep` / vitest 断言源码）、`page.on('request')` 计数、交互层点击断言。**每条验法都带选择器与断言，不依赖肉眼判读**；第 2 章 §4 的验法类型在本章统一升级为可执行断言。
> 「在哪验」缩写：`e2e/layout` = `web/e2e/layout/fixture.spec.ts`（隔离 `:3100` vite + `:3101` mock API、内存夹具，注入 b42c84c7 / bb2f5ab5 与 git 状态）；`e2e/interaction` = `web/e2e/interaction/`（真点击 + 写请求观测，`/__writes` 只记不改）；`vm.spec` = `web/src/features/autopilot/vm.spec.ts`（定向 vitest）；`静态` = 源码检查脚本 / vitest 断言源码；`@375` = 375×667 视口，`@1264` = 1264×625。
> **第 4 章拆票指引（P1-3）**：AC-5.1 / 5.2 是**不回退守门**，不是「优化到达标」—— 用户实测无安装条场景已达标（0.405 / 0.495、0.271 / 0.361），夹具不注入安装条时 `≥0.40` / `≤0.55` 恒真、零区分度。因此 5.1 / 5.2 的验法**必须包含 PWA 安装条可见场景**，并保留「无安装条」作不回退基线；真正的改进项是 AC-5.3（stages 并 cvtabs 省 37px）与 AC-5.4（composer 136 → ≤64）。

| AC | 怎么验（命令 / 断言） | 在哪验 |
|---|---|---|
| AC-1.1 | `page.evaluate` 在**单次调用**内取 `.sum .si`、`.sumbar b`、`.deliv .dv b`（任务格）、`.stages .st` 文本；解析「任务完成度」分子分母，断言四处数字相同，且 `body.innerText` 不同时含「全部完成」与「5/6 完成」；`await page.waitForTimeout(2000)` 后重复一次，断言仍一致（2 秒窗口、单帧取完） | e2e/layout |
| AC-1.2 | 夹具注入 `TicketVM.state !== 'ok'` 的票挂到某 `nodeId`（带 `title`）；`page.evaluate` 取 `.sumbar` 文本，断言含该节点 `title`、不含「全部完成」；`vm.spec` 断言 `completionVM` 的「未完成节点标题」来自 `tickets.filter(state!=='ok')`（`vm.ts:420` 六值 / `:466-473` / `:813`）而非 `plan_draft.nodes`；`静态` 断言源码无 `plan_draft.nodes[].status` 读取（`types/requirement.ts:283-303`） | e2e/layout + vm.spec + 静态 |
| AC-1.3 | 夹具两组：`acGreen===acTotal` 与 `acGreen<acTotal`；`page.evaluate` 取 `.sumbar b`，断言前者不含「验收待确认」、后者含；`vm.spec` 断言 `acceptancePending === (acGreen < acTotal)` 且与 `finished` 无关 | e2e/layout + vm.spec |
| AC-1.4 | 夹具固定 `ticketCounts.done/total`；`page.evaluate` 取 `.deliv .dv b`（任务格）与 `.sum .si`，断言两者数字都等于该固定值；断言 `.stages .st small` 里的节点数不出现在完成度结论中；`vm.spec` 断言 `completionVM.allDone` 只用 `taskDone/taskTotal` | e2e/layout + vm.spec |
| AC-1.5 | 三组夹具：① done + stage 空（bb2f5ab5）→ 断言 `.stages[data-unknown]` 存在、`.stg-unknown` 文本为「无规划记录 / 阶段未知」、前 4 个 `.st` 无 `cur` class 且仍带 `todo` class（`:class` 数组形式保留 `s.state`）、`small` 含「阶段未知」、第 5 个 `.st` 文本仍「发布」+「自检」、`data-brief` 仍匹配 `/第 \d\/5 段/`；② done + `stage=split`（b42c84c7）→ 断言前 3 段 `done`（`i` 为 ✓）、第 4 段 `cur`、第 5 段 `todo`、无 `.stg-unknown` 且 `.stages[data-unknown]` 不命中；③ 进行中 + stage 空 + 0 断言 0 节点 → 断言第 1 个 `.st` 为 `cur` 且文本「Intent」、无「阶段未知」、`.stages[data-unknown]` 不命中（`data-unknown` 仅 unknownNote 存在时输出）。`vm.spec` 断言 `currentStage({stage:'',nodes:[],assertions:[]}) === 'intent'`（`vm.ts:111-118`） | e2e/layout ×3 + vm.spec |
| AC-2.1 | `静态`：`grep -n "merge: 'none'\|publish: 'none'" web/src/features/autopilot/vm.ts` 无输出，且 `DeliveryVM` 接口无 `merge` / `publish` 字段；`vm.spec` 断言 `delivery(tickets, rows)` 返回值不含这两个键（签名不变、不再碰 git），`completionVM` 提供 `merge` / `publish`（来自 `gitState`） | 静态 + vm.spec |
| AC-2.2 | 夹具 `gitState.merged=true`；`page.evaluate` 取任务页 `.deliv .dv`（合并格）`b`，断言「已合并」；切交付 tab 取 `.cvgcard .gh .hl`（合并与发布卡头）与 `.fine`，断言「已合入」+「已合入 main，没有待合内容」；两处均断言不含「未合并」 | e2e/layout + e2e/interaction |
| AC-2.3 | `page.route` 延迟 `/requirements/:id/git` 800ms；首帧 `page.evaluate` 取 `.deliv .dv`（合并 / 发布格）`b`，断言 ∈ {「未知」「读取中」}、不含「未合并 / 未发布」；`page.waitForResponse(...)` 后断言收敛为「已合并」真值；2 秒后再取一次断言不再含「读取中」（防永久停住） | e2e/layout + e2e/interaction |
| AC-2.4 | `page.evaluate` 断言 `.deliv .dv` 恰 4 格且含「合并」「发布」两个 `.dl`；断言页面内触发 merge 动作的 button（交付页「一键合入」）仅 1 个，任务页「合并到 main」（`TicketsView.vue:207`）为导航、点击只切 tab（`e2e/interaction` 断言 tab 变化、无 merge 写请求） | e2e/layout + e2e/interaction |
| AC-2.5 | `page.on('request')` 计数 `GET /api/requirements/:id/git`（`services/api/requirements.ts:216`）：打开任务 tab 首次进入断言 `count===1`；停留 6s（跨 2 次以上 2.5s 软刷新）断言 `count` 仍 `===1`；触发一次写动作（批量人验）后断言 `count===2`；同时 `page.evaluate` 取 `.deliv .dv` 合并格与交付页 `.cvgcard .hl`，断言同一时刻一致 | e2e/layout + e2e/interaction |
| AC-3.1 | 夹具 `acceptance_total=0`；`page.evaluate` 取 `.metrics .mc`，按 `i` 文本「证据覆盖」定位该 chip 的 value 文本 `v`（结构 `DeliveryView.vue:213` `<i>{{ c.k }}</i>{{ c.v }}`），断言 `!/^\d+\s*%/.test(v)` 且 `!/\d+\s*%/.test(v)`、v 含「无验收标准」；再断言 `.metrics.innerText` 不含 `100%` / `0%` 任一百分比形式（含 `100% (0/0)`、`100%（0 / 0）` 变体）；`静态` 断言 `DeliveryView.vue:186` 的拼串在分母 0 时走独立分支 | e2e/layout + 静态 |
| AC-3.2 | `page.evaluate` 遍历 `.metrics .mc`，断言 `firstElementChild.tagName === 'I'` 且 `childNodes.length > 1`（key 与 value 是独立节点），且 `mc.innerText` 不匹配 `/^(耗时|人工介入|重试|证据覆盖|人工修复)\d/` 这类标签与数字粘连 | e2e/layout |
| AC-3.3 | 夹具 API 返回体无 `acceptance`；`page.evaluate` 断言验收与关单卡内「标记完成」`.btn.primary[disabled]` 为 disabled、`.why` 含「无验收标准」、`.sum b` 不含「已关单」；`e2e/interaction` 真点该按钮，断言 `/__writes` 无 `markDone` 写请求；`静态` 断言 `doneBlocked`（`DeliveryView.vue:96-103`）含 `acTotal === 0` 前端硬拦且 `can_mark_done` 仍在 | e2e/layout + e2e/interaction + 静态 |
| AC-3.4 | 夹具 AC 清单为空、票 `coversAC=['ac1'…'ac9']`（模拟 bb2f5ab5 脏数据）；`page.evaluate` 取所有 `.trow .tn small` 文本，断言不含 `/ac\d+/`；`vm.spec` 断言清单为空时过滤结果为空 | e2e/layout + vm.spec |
| AC-3.5 | 夹具 AC 清单 3 条 + 票 `coversAC` 含清单内 id 与一个清单外 id；`page.evaluate` 取 `.trow .tn small` 中所有 `acN`，断言每个都在清单里、清单外的不出现；`vm.spec` 断言同源过滤函数 | e2e/layout + vm.spec |
| AC-3.6 | 夹具 bb2f5ab5（done + AC=0 + 9 票）；`page.evaluate` 断言 `body.innerText` 不含「全部完成」「验收通过」，验收与关单卡 `.kv .v` 为 `0 / 0`，且页面含「0 条验收标准」 | e2e/layout |
| AC-3.7 | 夹具 `acTotal=0`；`page.evaluate` 断言交付页「一键合入」`.btn.primary[disabled]` 为 disabled、其附近 `.why` 与**任务页合并格 `.deliv .dv small.why`** 文本字符串相等（两处同取 `completion.blockedReason`，承载位见 §3.1）；任务页「合并到 main」`disabled===false`（导航不设禁）；`静态` 断言 `canMerge`（`DeliveryView.vue:159`）含 `acTotal > 0` 前置、`acGreen < acTotal` 不再是唯一闸门 | e2e/layout + e2e/interaction + 静态 |
| AC-4.1 | 夹具阻断 `/git` 响应；`domcontentloaded` 后每 100ms `page.evaluate` 取合并与发布卡 `.cvgcard .gh .hl` 文本、采样 2 秒，断言每次 `!== '不能合'` | e2e/layout |
| AC-4.2 | 同一夹具断言 `.hl` 文本 `=== '读取中…'`、`.cvgcard` 的 class 不含 `hot`（`getComputedStyle` 取 tone 中性）、卡内 `.gb` 文本含「正在读仓库状态…」，两者同屏 | e2e/layout |
| AC-4.3 | 夹具 `gitBlocked=true`（有未跟踪文件）；`page.evaluate` 取 `.why` 与「一键合入」按钮的 `getBoundingClientRect()`，断言 `why.bottom <= btn.top` | e2e/layout |
| AC-4.4 | 延迟返回后 `page.waitForResponse`，断言 `.hl` 由「读取中…」变为「已合入」/「可合入」；2 秒后再次 `page.evaluate` 断言 `.hl` 不含「读取中…」（首帧不残留） | e2e/layout |
| AC-5.1 | `@375` **夹具注入 PWA 安装条可见场景**（48 + 固定区 203 + 导航 56 ⇒ 224/667 = 0.336，与报告 0.337 吻合），`page.evaluate` 取方案 tab `.cvthr`（`SessionView.vue:345`，非交付 tab `.wrap`）的 `clientHeight / 667` 断言 `≥ 0.40`；**另跑无安装条场景作不回退基线**，断言不低于用户实测 0.405 / 0.495；用 `e2e/lib/measure.ts` 数值断言，不产图。性质：不回退守门，非「优化到达标」 | e2e/layout @375 |
| AC-5.2 | `@375` 同一「安装条可见」夹具下 `page.evaluate` 取 `.ap-top` + `.sb.note` + `.cvtabs`（含并入的 `.stages`）+ `.cvcomposer` 的 `clientHeight` 之和 `/ 667`，断言 `≤ 0.55`（报告实测 0.508）；无安装条场景作不回退基线，断言不高于用户实测 0.271 / 0.361。性质：不回退守门 | e2e/layout @375 |
| AC-5.3 | `@375` `page.evaluate` 断言 `.cvtabs` 内存在 `.stages`（二者同一行：`stages.top === cvtabs.top`）、`getComputedStyle(stages,'::before').content` 含「第 n/5 段」；真点击 `.stages` 后断言 `.stages.expanded` 为 true 且 `.st` 的 `display !== 'none'`（O-16 折法可点开） | e2e/layout @375 + e2e/interaction |
| AC-5.4 | `@375` `page.evaluate` 断言 `.cvcomposer.clientHeight ≤ 64`；真点击 / focus 展开后断言恢复到 `≥ 130`（现状 136） | e2e/layout @375 + e2e/interaction |
| AC-5.5 | `@375` 断言 `.wrap.clientHeight / 667 ≥ 0.40`；`@1264` 逐个切四个 tab，每次 `page.evaluate` 断言 `document.documentElement.scrollWidth <= innerWidth`（横向溢出 0） | e2e/layout @375 + @1264 |
| AC-6.1 | `静态`：`grep -rnF 'finished \|\| allDone' web/src` 与 `grep -rn 'finished.*全部完成' web/src` 均无业务结论命中；`vm.spec` 断言 `completionVM` 输出 `allDone` 且 `finished` 单独字段；`e2e/layout` 夹具 `finished=true, allDone=false`，断言 `.sumbar b` 不出现「全部完成」 | 静态 + vm.spec + e2e/layout |
| AC-6.2 | `静态`：脚本统计 `web/src` 中 `allDone` 的**赋值**只有 1 处（新增的 `completionVM`），其余出现均为引用（模板 / 表达式）；`vm.spec` 断言 `completionVM` 是唯一产生该布尔的入口；断言 `TicketsView.vue` / `DeliveryView.vue` 内无第二个 `allDone =` | 静态 + vm.spec |
| AC-6.3 | 夹具注入 `gitState` 未落地 ⇒ `completion.merge/publish='unknown'`；`page.evaluate` 取 `.deliv .dv` 两格 `b`，断言文本 ∈ {「未知」「读取中」}，不含「未合并」「未发布」「没有」；`vm.spec` 断言 `none/unknown` 默认值映射到「未知」 | e2e/layout + vm.spec |

**覆盖自查**：AC-1.1～1.5（5）、2.1～2.5（5）、3.1～3.7（7）、4.1～4.4（4）、5.1～5.5（5）、6.1～6.3（3）= **29 / 29**，无缺条、无游离 AC、无带不来断言的验法。每条的「验法」从第 4 章票里继承，不另编一套。

## 5. 架构影响

| 面 | 说明 |
|---|---|
| **模块** | `web/src/features/autopilot/vm.ts`（+`completionVM`、改 `delivery`）、`web/src/pages/RequirementAutoPage.vue`（VM 装配 / git 触发 / `stageUnknown`）、`TicketsView.vue`、`DeliveryView.vue`、`components/ApStageBar.vue`（+可选 prop）、`components/ApComposer.vue`、`autopilot.css`（375 段）、`vm.spec.ts`、`web/e2e/layout/` 与 `web/e2e/interaction/`。`ApStageRail.vue` 只核对不改语义；`tokens.css` **不动** |
| **接口** | **后端接口零改动**（R-4）：不改 `markDone`、不改 `GET /api/requirements/:id/git`（`services/api/requirements.ts:216`）、不动 SQLite。前端新增 `completionVM()` 纯函数；**`DeliveryVM` 删掉 `merge` / `publish`，由 `completionVM` 提供**；`delivery()` 签名真保持 `(tickets, rows)`、不再碰 git（P1-1 选 A，不加第三参）；`canMerge`（`DeliveryView.vue:159`）与 `doneBlocked`（`:96-103`）补前端硬拦；`ApStageBar` 新增 `unknownNote?: string` 可选 prop（默认空，不传时渲染与现状逐帧一致） |
| **数据与迁移** | 无落库、无迁移、无字段新增：`plan_draft.nodes` 不新增 `status`（`types/requirement.ts:283-303`）；`plan_draft.stage` 不改写；历史 done + `AC=0` 数据不回写。运行时只多一次「任务 tab 首次进入」的 `GET /api/requirements/:id/git`（AC-2.5 按调用次数约束） |
| **兼容** | 老数据 `tickets` 为 0 时 `unit` 回退（`TicketsView.vue:101-110`）保留；`buildStages` 的 5 段 items / `vm.ts:163` / `:165` 的 label / note / 第 5 段占位保留；375 `data-brief` 摘要与 `.expanded` 折法保留、`ApStageBar` 的 `:class` 保留 `s.state`（unknown 模式用数组形式叠加）；`blank` / `inherited` 判据不改；桌面 1440×900 四 tab 不回退；`ApStageBar` 新 prop 可选 ⇒ 非 done+stage 空场景零行为变化；`currentStage`（`vm.ts:111-118`）空 stage 兜底不变 |
| **回滚** | 全部改动在**一个前端 PR**、无 DB 写入 / 无 API 变更 / 无 token 改动 / 无数据迁移；`git revert` 该 PR 即完整恢复，无残留状态。不涉及 `internal/core/selfrestart*.go`，不需要用户双击 `restart.bat` |
| **验证通道** | 定向 `vitest`（`vm.spec.ts`）+ `npm run test:e2e:impact`（隔离 `:3100` / `:3101`）+ 静态检查脚本；jsdom 绿灯不算验收（AGENTS 速查 11、`docs/testing/ui-e2e.md`） |

## 6. 明确不做

- **不改 AC**：29 条一条不改、不增不减、不换编号；本章不认为任何一条不可实现。
- **不动后端**：不改 `markDone` / 接口 / SQLite / `docs/CONTEXT.md` 词义、不新增 ADR；`doneBlocked` 与 `canMerge` 的 `acTotal > 0` 是**前端硬拦**，不依赖后端改判据。
- **不给 `delivery()` 加 `git?` 第三参**、不把「交付四态」扩成「四态 + git」；`DeliveryVM` 删掉 `merge` / `publish`，两视图统一读 `completion.merge/publish`（P1-1 选 A）。
- **不动 `web/src/styles/tokens.css`**；颜色只用既有 token（灰化用 `--text4` / `--border-subtle`，中性卡头用既有非 `hot` tone）。
- **不改写 `plan_draft.stage` 事实**（AC-1.5）；不碰 `plan_draft.nodes`；不改 `buildStages` 的 items 结构与 `vm.ts:163` / `:165` 的 label / note 逻辑；**不新增第 5 段数据源**（产品决定：本轮不做发布环节，第 5 段只作占位、不表达待办、不设终态标记、不给操作入口）。
- **不破坏进行中需求的 `currentStage` 空 stage → `intent` 兜底**（`vm.ts:111-118`、注释 `:100-108`）；不改 `blank` / `inherited` 判据；不再写 `finished \|\| allDone`。
- **不给无命令的验法**：§4 全部 29 条为可执行断言（选择器 + 断言 / 静态检查 / 请求计数 / 交互层点击），不依赖肉眼判读。
- **不写「评审既有文档是否合理」类判断**，第 4 章也不派评审类票；第 2 章结论已收口。
- **不拆票、不定节点与角色**（第 4 章）；本章给的是实现路径与验法，不是 TK-xx 粒度。
- 规划期不碰代码、不建 worktree、不跑构建、不起服务；不推 main；不覆盖 `writing` / `parsefail` / `startfail`、深色模式、触控 / 动效、O-12 / O-13 产品判断。
