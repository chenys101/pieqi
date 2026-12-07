# Split · 【pieqi】需求详情UI优化

> 章程 `ssdd-7` · 第 4 章（Split）· 需求 id `3b8a8820-e57b-4371-b5ca-16a0df3da3e0`
> 输入：`intent.md`、`requirement.md`（29 条 AC，定稿 `82f5617`）、`design.md`（定稿 `2bdf419`）
> **本章只写本文档**：不物化、不 `POST /split`、不建 worktree、不跑构建、不起服务、不 push main、不碰 `~/.pieqi`。
> 不改 AC、不改 design 的验法口径；票的验法全部摘自 `design.md` §4，票上写明 AC 编号。

## 0. 本章边界与验法口径

**硬边界**

- 只落 `tasks.md` 一份文档；规划期不碰代码、不建 worktree、不跑构建、不起服务、不推 main。
- **不派「评审 / 评估某份文档是否合理」类票**：第 2 章 §2 / §2.1～2.3 已把评审结论全部收口在 `requirement.md`，第 3 章 §3.3 已写明本章无既存文档需落笔；执行票对文档只能做「落笔 + 合入」，本章 12 张票无一张是文档判断票。
- **票表已核对**：无任何票的涉及面包含 `web/src/styles/tokens.css`、后端 / `markDone` / 接口 / SQLite、`buildStages`、第 5 段数据源 / 终态标记；这些是 `design.md` §1 约束 2/3/4/8 与 §6 的禁止项，出现即删。
- 不改 AC（29 条一条不动）、不重写 design §4 的断言；若某条验法不可执行，只能退回第 3 章。

**验法口径（票表「验法」列怎么读）**

- 每条票的「验法」= **AC 编号 + 一条可跑的命令或断言**，均摘自 `design.md` §4「怎么验」列，未重写；不写「跑 `npm run test:e2e:impact` 绿」这类整体绿灯。
- **实现票（TK-01～TK-06）**：Done 只到**改动落地 + 该票自查项**（定向 vitest / 静态检查 / 数值记录，对应 design §4「在哪验」的 `vm.spec` / `静态` 项）；design §4 中属于 `e2e/layout` / `e2e/interaction` 的断言由 test 票在隔离环境执行，实现票**不把起服务跑通整条链路写成完成条件**。
- **总则：实现票 Done = 改动落地 + 该票自查项 + 对应 e2e 票号；不得用与改动无关的单测绿灯充当完成标准**。`vm.spec.ts` 只测 `vm.ts` 纯函数，不加载组件 / DOM / 样式；TK-04（DeliveryView 卡头 / tone）、TK-05（refreshGit 触发）、TK-06（ApComposer + 375 CSS）改的都是 `vm.spec` 覆盖不到的面，改前改后都绿，不能当完成判据。
- **测试票（TK-07～TK-12）**：不写新功能，只在隔离环境（`:3100` vite + `:3101` mock API、内存夹具，不占现网 / 不连远端实例）执行 design §4 的断言，报告逐条给结论并写「**总评：PASS / FAIL**」。jsdom / vitest 绿灯不算验收（AGENTS 速查 11）。
- 每张票的其余 covers_ac 断言见 `design.md` §4 对应行，不在票表里重复堆砌；AC 覆盖矩阵（§4）逐条闭合。
- **表格书写口径（必守）**：表格单元格里**绝对不能出现竖线**，裸 `|` 与 markdown 转义 `\|` 都不行。`internal/core/plan_from_tasks_doc.go:365` 的 `splitTableRow` 是 `strings.Split(s, "|")`，只按裸竖线切、从不还原转义；`\|` 会被当成两个分隔符，而解析器只校验 `len(cols) < 6` 不报错 ⇒ 列数变多时静默错位、`covers_ac` 整列丢失（N1 / N3 曾因此丢 AC-2.1 / 6.1 / 6.2 覆盖）。表内表达「或」一律写中文「或」，grep 多模式用 `-e A -e B`。**改完必须逐行数裸竖线：票表行 7 个 `|`（6 列）、节点表行 6 个 `|`（5 列）**。

## 1. 票

| 票 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 落地 `completionVM()` 单一派生层；按 P1-1 选 A：`DeliveryVM` 删 `merge` / `publish`、`delivery(tickets, rows)` 签名真不变且不再碰 git；`DeliveryView` / `TicketsView` 所有 `delivery.merge` / `.publish` 引用改读 `completion`；汇总条 `v-if="finished 或 allDone"` → `completion.allDone`、「验收待确认」→ `acceptancePending`、完成度只取节点级。**DAG 首位，引用改造与派生层同票，不并行** | `web/src/features/autopilot/vm.ts`、`web/src/pages/RequirementAutoPage.vue`、`TicketsView.vue`、`DeliveryView.vue` | — | AC-1.3, AC-1.4, AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-6.1, AC-6.2, AC-6.3 | 静态（design §4 AC-2.1）：`grep -nE -e "merge: 'none'" -e "publish: 'none'" web/src/features/autopilot/vm.ts` 无输出 + `DeliveryVM` 接口无 `merge`/`publish` 字段；`vm.spec` 断言 `delivery(tickets, rows)` 返回值不含这两个键。定向 vitest：`vm.spec` 断言 `acceptancePending === (acGreen < acTotal)` 且与 `finished` 无关（AC-1.3）、`completionVM.allDone` 只用 `taskDone/taskTotal`（AC-1.4）；**实现票 Done 补 `cd web && npm run typecheck`**（删 `DeliveryVM.merge/publish` 后任何漏改引用由 `vue-tsc` 抓出，比 grep 覆盖所有引用形态） |
| **TK-02** | 完成态结论收口：四处完成度对账、含未完成票的节点标题（`TicketVM.state !== 'ok'` 分组取 `title`）、阶段条 done + stage 空特判（前 4 段 `state` 归一 `todo`、`:class` 数组形式保留 `s.state` 并叠 `unknown`、`small` 写「阶段未知」、`.stg-unknown` 写「无规划记录 / 阶段未知」、`data-unknown` 仅 `unknownNote` 非空时输出；第 5 段照旧「发布 / 自检」）。**进行中需求保留 `currentStage` 空 stage → `intent` 兜底** | `TicketsView.vue`、`DeliveryView.vue`、`components/ApStageBar.vue`、`RequirementAutoPage.vue`（`stages` computed 呈现层归一） | TK-01 | AC-1.1, AC-1.2, AC-1.5 | 定向 vitest（design §4 AC-1.5）：`vm.spec` 断言 `currentStage({stage:'',nodes:[],assertions:[]}) === 'intent'`；AC-1.2 `vm.spec` 断言「未完成节点标题」来自 `tickets.filter(state!=='ok')` 而非 `plan_draft.nodes`。AC-1.1 的 `page.evaluate` 四处对账断言由 TK-09 执行（design §4 原文） |
| **TK-03** | AC=0 闸门与空态：`metricChips` 分母 0 走独立分支（不出任何百分比）、`doneBlocked` 与 `canMerge` 前端硬拦 `acTotal === 0` / `acTotal > 0`、`.why` 三处同取 `completion.blockedReason`、票行 `覆盖 acN` 与 AC 清单同源过滤、任务页合并格新增 `<small class="why">` 承载位。**导航「合并到 main」不设禁** | `DeliveryView.vue`、`TicketsView.vue` | TK-01 | AC-3.1, AC-3.2, AC-3.3, AC-3.4, AC-3.5, AC-3.6, AC-3.7 | 静态（design §4）：`doneBlocked`（`DeliveryView.vue:96-103`）含 `acTotal === 0` 前端硬拦且 `can_mark_done` 仍在（AC-3.3）、`canMerge`（`:159`）含 `acTotal > 0` 前置（AC-3.7）；`vm.spec` 断言清单为空时 `覆盖 acN` 过滤结果为空（AC-3.4）。e2e 断言由 TK-11 执行 |
| **TK-04** | 合并卡加载态：`gitState === null` 时卡头 `读取中…` + 中性 tone（非 `hot`）、`gitBlocked` 上移到「一键合入」按钮上方、状态落地后卡头同步且首帧不残留 | `DeliveryView.vue` | TK-01 | AC-4.1, AC-4.2, AC-4.3, AC-4.4 | ① 改动落地：`gitState === null` 分支卡头 `读取中…` + 中性 tone + `gitBlocked` 上移；② 自查 `grep -n "hot" DeliveryView.vue` 确认该分支不再取 `hot`；③ AC-4.1～4.4 由 **TK-12** 在隔离环境执行并出「总评：PASS / FAIL」，票上写明归属（design §4 原文：每 100ms 采样 `.cvgcard .gh .hl` 2 秒、每次 `!== '不能合'` 等） |
| **TK-05** | AC-2.5 git 拉取时机：任务 tab / 交付 tab 首次进入各拉一次 `GET /api/requirements/:id/git`（`services/api/requirements.ts:216`）、已加载标记防重复、不随 2.5s 软刷新重拉、仅在写动作后刷新。行为按 AC，不绑定实现名 | `RequirementAutoPage.vue`（`refreshGit()` 触发） | TK-01 | AC-2.5 | ① 改动落地：任务 / 交付 tab 首次进入各拉一次、不随 2.5s 软刷新、仅在写动作后刷新；② 自查 `grep -n "view.value === 'delivery'" RequirementAutoPage.vue` 确认不再作为 git 拉取的**唯一**条件；③ AC-2.5 的 `page.on('request')` 计数（`count===1` → 停留 6s 仍 `===1` → 写动作后 `===2`，design §4 原文）由 **TK-10** 在隔离环境执行并出「总评：PASS / FAIL」 |
| **TK-06** | 375 布局改进：`.stages` 并进 `.cvtabs` 行（省 37px，保留 `data-brief`「第 n/5 段」与 `.expanded` 折法）、非编辑态 composer 收单行（`clientHeight ≤ 64`，点开恢复原高） | `components/ApComposer.vue`、`autopilot.css`（375 段）、`RequirementAutoPage.vue`（模板并排位置） | TK-01 | AC-5.3, AC-5.4 | ① 改动落地：`ApComposer.vue` + `autopilot.css` 375 段 + 模板并排；② 自查：375×667 下记录 `.cvcomposer.clientHeight` 与 `.cvtabs` 内 `.stages` 的**实际数值写进报告**；③ AC-5.3 / 5.4 由 **TK-08** 执行（design §4 原文：`getComputedStyle(stages,'::before').content` 含「第 n/5 段」+ `.expanded` 展开、`.cvcomposer.clientHeight ≤ 64`）并出「总评：PASS / FAIL」 |
| **TK-07** | **静态检查专门验票**：验派生层「唯一赋值 / 无字面量 / 不再 `finished 或 allDone`」三项结构属性，不写新功能 | `vm.ts` 源码、静态检查脚本、`vm.spec.ts` | TK-01 | AC-2.1, AC-6.1, AC-6.2 | 直接抄 design §4：`grep -nE -e "merge: 'none'" -e "publish: 'none'" web/src/features/autopilot/vm.ts` 无输出（AC-2.1）；`grep -rnE -e 'finished.*allDone' -e 'allDone.*finished' web/src` 与 `grep -rn 'finished.*全部完成' web/src` 均无业务结论命中（AC-6.1）；脚本统计 `allDone` 赋值仅 1 处、`TicketsView.vue` / `DeliveryView.vue` 内无第二个 `allDone =`（AC-6.2）。报告逐条结论 + 总评：PASS / FAIL；**N2 合入后必须重跑一次**（AC-6.1 / 6.2 的 grep 针对最终代码，N2 的 TK-02 也改 `TicketsView.vue` / `DeliveryView.vue`，并行窗口内可能新引入一处），报告注明重跑时间 |
| **TK-08** | **375 视口回归测试票（AC-5.1 / 5.2 不出实现票）**：夹具注入 PWA 安装条可见场景 + 无安装条基线两组，断言不越界；顺带验 5.3 / 5.4 / 5.5。**不回退守门，非「优化到达标」** | `web/e2e/layout/fixture.spec.ts`（隔离 `:3100` / `:3101`、`@375`）、`web/e2e/lib/measure.ts` | TK-02, TK-06 | AC-5.1, AC-5.2, AC-5.3, AC-5.4, AC-5.5 | design §4 原文：安装条场景 `.cvthr.clientHeight / 667 ≥ 0.40`、无安装条基线不低于 0.405 / 0.495（AC-5.1）；`(固定区+composer)/667 ≤ 0.55`、基线不高于 0.271 / 0.361（AC-5.2）；`.cvtabs` 内 `.stages` 同一行 + `::before` 含「第 n/5 段」+ 点击 `.expanded`（AC-5.3）；`.cvcomposer.clientHeight ≤ 64`（AC-5.4）；`.wrap/667 ≥ 0.40` + `@1264` 横向溢出 0（AC-5.5）。真机数值断言不产图；报告逐条结论 + 总评：PASS / FAIL |
| **TK-09** | **1440 桌面回归测试票**：四 tab 不回退（design §5 兼容行）+ 完成态一致性 e2e（2 秒窗口、单帧取完四处文本） | `web/e2e/layout/fixture.spec.ts`（`@1440×900`）、`web/e2e/interaction/` | TK-01, TK-02, TK-03, TK-04, TK-05, TK-06 | AC-1.1, AC-1.2, AC-1.3, AC-1.4, AC-1.5 | design §4 原文：单次 `page.evaluate` 取 `.sum .si` / `.sumbar b` / `.deliv .dv b` / `.stages .st` 断言四处完成度数字一致、不并存「全部完成」与「5/6 完成」（AC-1.1）；`.sumbar` 含未完成节点 `title`（AC-1.2）；「验收待确认」仅在 `acGreen<acTotal`（AC-1.3）；三组夹具：done + stage 空 / done + split / 进行中 —— 分别断言 `.stages[data-unknown]` / `.st` class / `data-brief`（AC-1.5）。附 1440 四 tab 基线数字比对（design §5 兼容行）。报告逐条结论 + 总评：PASS / FAIL |
| **TK-10** | 桌面 e2e：合并 / 发布 / git 真值与拉取时机 | `web/e2e/layout/fixture.spec.ts`、`web/e2e/interaction/`（隔离环境） | TK-01, TK-05 | AC-2.2, AC-2.3, AC-2.4, AC-2.5, AC-6.3 | design §4 原文：`gitState.merged=true` 时 `.deliv .dv` 合并格「已合并」与 `.cvgcard .gh .hl`「已合入」一致（AC-2.2）；`page.route` 延迟 800ms 首帧「未知 / 读取中」、`waitForResponse` 后收敛、2s 后不再「读取中」（AC-2.3）；`.deliv .dv` 恰 4 格、导航点击只切 tab 无 merge 写请求（AC-2.4）；`page.on('request')` 计数 1 → 1 → 2（AC-2.5）；`merge/publish='unknown'` 时两格文本不含「未合并 / 未发布 / 没有」（AC-6.3）。报告逐条结论 + 总评：PASS / FAIL |
| **TK-11** | 桌面 e2e：AC=0 闸门与空态（含 bb2f5ab5 历史数据） | `web/e2e/layout/fixture.spec.ts`、`web/e2e/interaction/`（隔离环境） | TK-03 | AC-3.1, AC-3.2, AC-3.3, AC-3.4, AC-3.5, AC-3.6, AC-3.7 | design §4 原文：`.metrics .mc` 按 `i`「证据覆盖」取 `v` 断言 `!/^\d+\s*%/.test(v)`、含「无验收标准」（AC-3.1）；`firstElementChild.tagName === 'I'` 且标签数字不粘连（AC-3.2）；「标记完成」disabled + `/__writes` 无 `markDone` 写请求（AC-3.3）；`.trow .tn small` 无清单外 `acN`（AC-3.4 / 3.5）；`body.innerText` 不含「全部完成 / 验收通过」且 `.kv .v` 为 `0 / 0`（AC-3.6）；交付页「一键合入」disabled + `.deliv .dv small.why` 与 `.why` 字符串相等、导航 `disabled===false`（AC-3.7）。报告逐条结论 + 总评：PASS / FAIL |
| **TK-12** | 桌面 e2e：合并卡加载态四帧序列 | `web/e2e/layout/fixture.spec.ts`（隔离环境） | TK-04 | AC-4.1, AC-4.2, AC-4.3, AC-4.4 | design §4 原文：阻断 `/git` 后每 100ms 采样 `.cvgcard .gh .hl` 2 秒，每次 `!== '不能合'`（AC-4.1）；`.hl === '读取中…'`、`.cvgcard` 不含 `hot`、`.gb` 含「正在读仓库状态…」（AC-4.2）；`gitBlocked` 时 `.why.bottom <= btn.top`（AC-4.3）；`waitForResponse` 后 `.hl` 收敛且 2s 后不含「读取中…」（AC-4.4）。报告逐条结论 + 总评：PASS / FAIL |

## 2. 执行节点

| 节点 | 含哪些票 | 为什么合成一个节点 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01 | 派生层 + 全部 `delivery.merge/.publish` 引用改造必须同一张票先合，是所有后续票的数据源；单独成节点保证 DAG 首位、不与引用改造并行 | feat(autopilot): completionVM 单一派生层 + delivery 去 git 字段 | frontend |
| **N2** | TK-02, TK-03, TK-04, TK-05, TK-06 | 同一批 Vue 视图 / CSS 改动、同一个前端 PR，共用 N1 的 `completion`；`RequirementAutoPage.vue` 被多票触碰，合在一个节点避免同文件并行冲突 | feat(autopilot): 完成态结论 / AC=0 闸门 / 加载态 / git 时机 / 375 布局 | frontend |
| **N3** | TK-07 | 静态检查验票，单独成 test 节点，不塞进实现节点（角色挂节点上） | test(autopilot): 派生层静态检查（AC-2.1 / 6.1 / 6.2） | test |
| **N4** | TK-08 | 375 真机回归，独立隔离环境，单独成 test 节点 | test(e2e): 375 视口不回退守门（含 PWA 安装条夹具） | test |
| **N5** | TK-09 | 1440 桌面回归，独立隔离环境，单独成 test 节点 | test(e2e): 1440 四 tab 不回退 + 完成态一致性 | test |
| **N6** | TK-10, TK-11, TK-12 | 桌面 e2e 功能测三票同一次隔离验收、同一份报告，合成一个 test 节点 | test(e2e): 完成态功能测（合并 / 发布、AC=0、加载态） | test |

> 角色：N1 / N2 = `frontend`（实现类），N3 / N4 / N5 / N6 = `test`（单独成节点，挂功能测与自愈链）。票 → 节点全覆盖：TK-01～TK-12 各属一个节点，无游离票；节点未引用不存在的票。

## 3. 依赖图

节点间依赖由票的 `depends_on` 推出（不手写），只画节点边：

```mermaid
graph TD
  N1 --> N2
  N1 --> N3
  N1 --> N5
  N1 --> N6
  N2 --> N4
  N2 --> N5
  N2 --> N6
```

- N2 依赖 N1：TK-02 / 03 / 04 / 05 / 06 全部 `depends_on: TK-01`。
- N3 依赖 N1：TK-07 `depends_on: TK-01`。
- N4 依赖 N2：TK-08 `depends_on: TK-02, TK-06`（同在 N2）。
- N5 依赖 N1 + N2：TK-09 `depends_on: TK-01`（N1）与 TK-02～06（N2）。
- N6 依赖 N1 + N2：TK-10 `depends_on: TK-01`（N1）+ TK-05（N2）；TK-11 → TK-03（N2）；TK-12 → TK-04（N2）。
- **无环**：所有 `depends_on` 均指向编号更小的票（TK-01 为唯一根）。

## 4. AC 覆盖矩阵

| AC | 票 | 节点 |
|---|---|---|
| AC-1.1 | TK-02, TK-09 | N2, N5 |
| AC-1.2 | TK-02, TK-09 | N2, N5 |
| AC-1.3 | TK-01, TK-09 | N1, N5 |
| AC-1.4 | TK-01, TK-09 | N1, N5 |
| AC-1.5 | TK-02, TK-09 | N2, N5 |
| AC-2.1 | TK-01, TK-07 | N1, N3 |
| AC-2.2 | TK-01, TK-10 | N1, N6 |
| AC-2.3 | TK-01, TK-10 | N1, N6 |
| AC-2.4 | TK-01, TK-10 | N1, N6 |
| AC-2.5 | TK-05, TK-10 | N2, N6 |
| AC-3.1 | TK-03, TK-11 | N2, N6 |
| AC-3.2 | TK-03, TK-11 | N2, N6 |
| AC-3.3 | TK-03, TK-11 | N2, N6 |
| AC-3.4 | TK-03, TK-11 | N2, N6 |
| AC-3.5 | TK-03, TK-11 | N2, N6 |
| AC-3.6 | TK-03, TK-11 | N2, N6 |
| AC-3.7 | TK-03, TK-11 | N2, N6 |
| AC-4.1 | TK-04, TK-12 | N2, N6 |
| AC-4.2 | TK-04, TK-12 | N2, N6 |
| AC-4.3 | TK-04, TK-12 | N2, N6 |
| AC-4.4 | TK-04, TK-12 | N2, N6 |
| AC-5.1 | TK-08 | N4 |
| AC-5.2 | TK-08 | N4 |
| AC-5.3 | TK-06, TK-08 | N2, N4 |
| AC-5.4 | TK-06, TK-08 | N2, N4 |
| AC-5.5 | TK-08 | N4 |
| AC-6.1 | TK-01, TK-07 | N1, N3 |
| AC-6.2 | TK-01, TK-07 | N1, N3 |
| AC-6.3 | TK-01, TK-10 | N1, N6 |

> **29 / 29 闭合**：每条 AC 至少挂一张票；AC-5.1 / 5.2 只挂测试票 TK-08（不出实现票，符合 design §1 / §4 的「不回退守门」）；静态检查 AC-2.1 / 6.1 / 6.2 有专门验票 TK-07（N3，角色 `test`）；375 回归 TK-08（N4）与 1440 回归 TK-09（N5）各一张票。

## 5. 执行顺序与并行度

| 波次 | 节点 | 并行度 | 卡点 |
|---|---|---|---|
| 1 | **N1**（TK-01） | 单独、必须最先 | `completionVM` 派生层 + 引用改造同票先合；N2 / N3 / N5 / N6 都直接依赖它，不能与它并行 |
| 2 | **N2**（TK-02～06）、**N3**（TK-07） | 两路可并行启动 | 两路都只依赖 N1；但 N2 的 TK-02 也改 `TicketsView.vue` / `DeliveryView.vue`，**N3 的静态检查须在 N2 合入后重跑一次**（TK-07 验法已写明、报告注明重跑时间）；票级 `depends_on` 仍只指向 TK-01，不改 DAG |
| 3 | **N4**（TK-08）、**N5**（TK-09）、**N6**（TK-10～12） | 三路可并行 | 都是独立隔离环境（`:3100` / `:3101`）、不同视口 / 夹具；N4 / N5 / N6 需等 N2 完成（依赖 TK-02～06 的产出） |

- 实现类并发只发生在 N2 与 N3 之间；N1 独占第一波。
- **test 节点单独成节点**：N3 / N4 / N5 / N6 角色 `test`，失败 → 自动开 blocker Issue → 自动建 fix 票 → fix 完成派生重验票 → 通过才关 Issue（`OnTaskFailed` 只认 `RoleTest`）。实现票不自己宣称端到端完成。
- 每张 test 票报告逐条给结论并写「总评：PASS / FAIL」；`jsdom` / `vitest` 绿灯不算验收，尺寸 / 遮挡 / 滚动按 `design.md` §4 的真机数值断言量。

## 6. 拆不动的阻断项

| 项 | 内容 |
|---|---|
| 拆票本身 | **无阻断**：DAG 无环（TK-01 唯一根）、12 票全属节点、每节点至少一票、29/29 AC 闭合、每票有可判定完成标准（AC 编号 + 改动落地 + 该票自查项 + 对应 e2e 票号，不用与改动无关的单测绿灯）、无「评审既有文档」类票、票涉及面无 `tokens.css` / 后端 / `buildStages` / 第 5 段数据源或终态标记 |
| **物化前置（执行前，非本章阻断）** | 远端需求 `3b8a8820` 为 `acceptance=0`（用户直连 API 复核，2026-12-07），`split_validate` 零 AC fail-closed 返回 `ErrAcceptanceRequired`（`requirement.md` §7.3、`docs/notes/split-acceptance-gate.md`）。**票导入 / 物化前须先把本章 29 条 AC import 到需求实例**，否则「按文档生成节点」会以零 AC 被拒。这是工作区外写 + 改运行期数据，**本轮不执行，须用户批准**；用户已明确「先不要物化」 |
| 环境事项（非阻断） | 实现期动 UI 前须显式打开 `frontend-design` / `ui-review` 两个 skill 核对原文判据（`intent.md` §3、§7.2 未定问题）；打不开就问，不自行猜 |
| 退回条件 | 若执行期发现 `design.md` §4 某条断言不可执行，**退回第 3 章改验法**，本章不自编一套；AC 与编号一律不动 |
