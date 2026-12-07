# TK-09 · 1440 桌面回归测试票报告（N5 / test）

> 需求：`3b8a8820-e57b-4371-b5ca-16a0df3da3e0` ·【pieqi】需求详情UI优化
> 合入目标分支：`feature/20261207/pieqi-ui`
> 本票 worktree 分支：`task/cd5aa06a-e30f-48a3-badc-28edfb16de30`
> covers_ac：AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5（只列本票五条）
> 依赖：TK-01（N1）、TK-02～TK-06（N2）→ 均已合入 req 分支（`e0198c2`）
> 报告生成时间：2026-12-07 23:21 +0800

## 1. 验收环境与前置

- **依赖已合入**：`git log -1 feature/20261207/pieqi-ui` = `e0198c2 merge: N2（TK-02~06）合入需求集成分支`；其父提交含 `cb2ecf6 feat(autopilot): 完成态结论收口 / AC=0 闸门 / 加载态 / git 时机 / 375 布局（N2）` 与 `d32a10b feat(autopilot): 落地 completionVM 单一派生层（N1/TK-01）`。本票六个 `depends_on` 全部满足，符合 delivery 第 1 条。
- **checkout req 分支等价**：本票 worktree `HEAD` = `e0198c2`，与 `feature/20261207/pieqi-ui` 同一提交（改代码前 `git diff HEAD feature/20261207/pieqi-ui` 为空）。本票只在 `web/e2e/` 与本报告落笔，不改 `web/src` 业务代码。
- **隔离环境**：按 delivery 第 2 条起独立实例。:3100 / :3101 已被别的实例占用，本票改用 `E2E_VITE_PORT=3200`、`E2E_MOCK_PORT=3201`，由 Playwright `webServer` 拉起 `vite --mode e2e` + 内存 mock API；夹具数据全在 `web/e2e/fixtures/requirement-payloads.mjs`，**不占现网、不连远端、不读写 `~/.pieqi`、不占用该项目的生产实例**。
- **构建 / 类型检查**（环境证据，不单独充当 AC 判据）：`cd web && npm run typecheck` → exit 0；`cd web && npm run build` → exit 0，`✓ built in 4.54s`（`web/dist/RequirementAutoPage-*.js` 141.09 kB）。按 AGENTS 速查 11 / tasks.md §0，jsdom / vitest 绿灯不算验收，以下结论全部来自真机浏览器 DOM 文本与几何断言。
- **未做假绿动作**：未缩短任何 approval timeout、未自动放行、未改 `canMerge` / `doneBlocked` 判据。

## 2. 结论表（机器解析用）

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-1.1 | PASS | `E2E_VITE_PORT=3200 E2E_MOCK_PORT=3201 npx playwright test --project=layout --project=interaction e2e/layout/requirement-completion.spec.ts e2e/interaction/requirement-tabs.spec.ts` -> EXIT=0，11 passed (26.9s)，其中 AC-1.1 两例 10.1s 与 1.4s（含 `waitForTimeout(2000)`）；5/6 夹具 `.deliv .dv b` 任务格 = `5/6 完成`、`.sum .si` = `验收 2 / 3 已验 · 票 5 / 6 完成`，双解析均得 5 与 6；2 秒后逐字段快照相等；body 无「全部完成」与「5/6 完成」并存。6/6 夹具同为 6 与 6、无 5/6 残留 |
| AC-1.2 | PASS | 同一命令 -> EXIT=0，用例 `AC-1.2 @1440` 1.5s；`.sumbar b` 实测 `已关单，但有 1 个节点未完成：1440 桌面回归测试票`，含 `1 个节点未完成` 与节点 title、不含「全部完成」 |
| AC-1.3 | PASS | 同一命令 -> EXIT=0，用例 `AC-1.3 @1440` 2.3s；3/3 AC 夹具 `.sumbar b` = `全部完成` 且无「验收待确认」；2/3 AC 夹具 = `全部完成 · 验收待确认` |
| AC-1.4 | PASS | 同一命令 -> EXIT=0，用例 `AC-1.4 @1440` 1.3s；`.deliv .dv b` 任务格 = `5/6 完成`，交付 `.sum .si` 票完成度 = 5 / 6；`.stages .st small` 实测含 `6 张票`（节点数），该短语未出现在任一完成度结论中，阶段条无「X / Y 完成」 |
| AC-1.5 | PASS | 同一命令 -> EXIT=0，三例 1.3s / 1.5s / 1.2s；done+stage 空夹具 `.stages[data-unknown]` 命中、`.stg-unknown` = `无规划记录 / 阶段未知`、前 4 段 class 含 `todo` 与 `unknown` 且不含 `cur`、小字均为「阶段未知」、第 5 段为「发布 / 自检」、`data-brief` 匹配「第 n/5 段」；done+split 夹具前三段 `done`、第 4 段 `cur`、第 5 段 `todo`，`data-unknown` 未命中；进行中+stage 空夹具第 1 段 `Intent` 为 `cur`、无「阶段未知」、`data-unknown` 未命中 |

**总评：PASS**

## 3. 逐条明细

**AC-1.1（四处完成度一致，2 秒窗口单帧取完）**

- 夹具 `b42c84c7`：done 需求、stage=split、6 个执行节点中 5 个已完成（N6「1440 桌面回归测试票」未完成）、3 条 AC 中 2 条 green。
- 任务 tab 单次 `page.evaluate` 同帧取 `.sumbar b`、四个 `.deliv .dv b`、五个 `.stages .st` 与 `body.innerText`；交付 tab 同帧取 `.sum .si`。解析任务格 `5/6 完成` 与交付条 `票 5 / 6 完成`，分子分母同为 5 / 6；`body.innerText` 不含「全部完成」。
- 等待 2000ms 后对两个 tab 各再取一次快照，与首帧逐字段 `toEqual` 相等（AC-1.1 用例耗时 10.1s，含这段等待）。
- 6/6 全绿夹具复核：`.sumbar b` = `全部完成`、任务格 `6/6 完成`、交付条 `票 6 / 6 完成`，body 不含 `5/6 完成`，四处口径无并存矛盾。
- **口径 Adaptation（如实记录）**：design §4 原文要求「单次 `page.evaluate` 取四处」，但实现里 `.sum .si` 只在交付 tab（`DeliveryView.vue:217-219`）、`.sumbar b` 与 `.deliv .dv b` 只在任务 tab（`TicketsView.vue:148-160`、`:210-225`），两 tab 互斥，单帧取四处物理上不可能。本票按可执行等价做法：每 tab 一次单帧 evaluate，两次取样同处 2 秒窗口，再等 2000ms 重复并对齐；断言的实质（分子分母一致、无矛盾结论、2 秒内不漂移）未放宽。建议后续把 design §4 AC-1.1 的验法措辞改为「按 tab 各一次单帧取值」，本票未自改 design / AC。

**AC-1.2（汇总条点名未完成节点）**

- 同一夹具下 `.sumbar b` 实测文本已在上表列出：`completion.unfinishedTitles` 来自 `TicketVM.state !== 'ok'` 的 N6 节点 title，而不是 `plan_draft.nodes` 的状态字段；断言同时含 title、含「1 个节点未完成」、不含「全部完成」。

**AC-1.3（验收待确认只在 acGreen < acTotal 出现）**

- 两组夹具均为 6/6 节点完成，差别只在 AC 结论：3/3 green 时不出现该词，2/3 green 时出现 ` · 验收待确认`，与 `acceptancePending` 的派生口径一致。

**AC-1.4（完成度只认节点级）**

- 任务格与交付条的完成度都等于节点级 5 / 6；阶段条 Split 段的小字为 `6 张票`（节点数被写成票数的既有文案），该数字未进入任务格 / 交付条的完成度分子分母，也未出现「全部完成」类结论。本票只验事实呈现，未改该文案（不在本票涉及面）。

**AC-1.5（done 阶段条不自相矛盾，进行中保留兜底）**

- ① `bb2f5ab5` 形态：done + `draft.stage=''` + 0 条 AC + 有断言，`.stages` 带 `data-unknown`，容器与四个 `.st` 都给出「阶段未知 / 无规划记录」，前 4 段只剩 `todo`，第 5 段保持「发布 / 自检」占位。
- ② `b42c84c7` 形态：done + `stage=split`，前三段 `done`、Split 段 `cur`、发布段 `todo`，无 unknown 标记，不改写为四章全 done。
- ③ 进行中 + `stage=''` + 0 断言 0 节点（有 1 张在跑的票使阶段条可见）：第 1 段 `Intent` 为 `cur`，无「阶段未知」，与 `vm.ts:100-108` 的兜底理由一致，AC=0 也未强制改 done / 免验。

## 4. 1440×900 四 tab 基线数字（design §5 兼容行）

`1440×900 四 tab 不回退` 用例在同一次真机运行打印的原始数字（视口 1440×900）：

| tab | 横向溢出 px | `.ap` 高 px | `.cvtabs` 高 px | `.stages .st` 数 | DOM 节点数 | 高亮 tab |
|---|---|---|---|---|---|---|
| 方案 | -10 | 1423 | 38 | 5 | 321 | 方案 |
| 任务 | -10 | 1013 | 38 | 5 | 229 | 任务 |
| 交付 | -10 | 808 | 38 | 5 | 199 | 交付 |
| 说明 | -10 | 781 | 38 | 5 | 207 | 说明 |

- 横向溢出一律为负（内容宽 ≤ 视口宽），四 tab 均无横向滚动；`.ap` 高度因内容长度不同而不同属正常（页面纵向可滚）。
- 交互层另验真点击：四个 tab 的 `?v=` 与 `.cvtab.on` 同步，整轮点击后 `/__writes` 写请求数为 0；任务 → 交付 → 任务往返后 `.deliv .dv b` 首格文本逐字不变。

## 5. 与本票无关的环境事实（不计入 verdict）

- 复用现有 `e2e/baseline/layout-baseline.json` 跑旧场景 `detail @ desktop` 时出现 `contentColumn 高度与基线不符：623 → 639`。在**未改动的 main 工作树**上以相同端口与命令复跑，得到完全相同的 623 → 639 失败 ⇒ 属于跨机 / 跨环境基线漂移，不是本票夹具改动或本次需求代码引入的回退。该用例不在本票 covers_ac 内，未擅自更新基线。
- Playwright 日志中的 `[vite] ws proxy error: socket hang up` 是夹具后端刻意拒绝 WebSocket 升级（见 `mock-api.mjs` 的 `upgrade` 处理），属设计内降级路径，不是页面失败。

## 6. 改动清单与合入

- 新增：`web/e2e/fixtures/requirement-payloads.mjs`（5 组内存夹具）、`web/e2e/layout/requirement-completion.spec.ts`（9 例）、`web/e2e/interaction/requirement-tabs.spec.ts`（2 例）、本报告。
- 修改：`web/e2e/mock-api.mjs`（新增只读需求接口路由）、`web/e2e/fixtures/page-fixture.ts`（新增 `/__e2e/requirement/:id` 夹具路由，挂真实 `RequirementAutoPage`）。
- 未改：`web/src/**` 业务代码、`tokens.css`、后端、AC / design 文案、任何审批超时或放行规则。
- 本票 commit 后 merge 回 `feature/20261207/pieqi-ui`，不推 main。
