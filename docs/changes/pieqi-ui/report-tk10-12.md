# TK-10 / TK-11 / TK-12 · N6 桌面功能测报告

> 需求：`3b8a8820-e57b-4371-b5ca-16a0df3da3e0` ·【pieqi】需求详情UI优化
> 合入目标分支：`feature/20261207/pieqi-ui`；本节点 worktree 分支：`task/02bb82a7-3606-4d02-8a3a-0961dca18a57`
> covers_ac：AC-2.2、AC-2.3、AC-2.4、AC-2.5、AC-6.3、AC-3.1～AC-3.7、AC-4.1～AC-4.4（共 16 条，只列本节点）
> 报告生成：2026-12-07 23:45 +0800（clean combined run 后）

## 1. 验收环境与前置

- **依赖已合入 req 分支**：TK-01（N1，`d32a10b`）、TK-03/04/05（N2，`cb2ecf6`）均经 `e0198c2 merge: N2（TK-02~06）合入需求集成分支` 进入 `feature/20261207/pieqi-ui`。证据：`git merge-base --is-ancestor d32a10b feature/20261207/pieqi-ui` → exit 0；同命令验 `cb2ecf6` → exit 0。
- **checkout req 分支等价**：本 worktree base `e0198c2`，与 req 分支同一提交；执行前已将 req 分支最新 tip（`a558987` / TK-09）合入本 worktree 并解决夹具层冲突，随后跑全量回归。
- **隔离环境**：Playwright `baseURL` = `http://127.0.0.1:3100`（vite `--mode e2e --strictPort`），夹具 API = `:3101`（`web/e2e/mock-api.mjs`），需求 / git / metrics / outcome 全部内存夹具，**不连 :3000 现场、不读写 `~/.pieqi`、不起真实 agent**。所有写请求只进 `/__writes` 流水账、不改变夹具数据。
- **构建 / 类型检查**：`cd web && npm run typecheck` → exit 0；`cd web && npm run build` → exit 0（✓ built in 4.05s）。未缩短任何审批超时、未开启自动放行；夹具场景里 `can_mark_done=true` 是故意给错的后端意见，用来验前端硬拦。
- **真机判据**：全部在 Chrome（Playwright `channel: chrome`）真浏览器执行，量 DOM 文本 / 几何 / 请求时序；不靠 jsdom / vitest 绿灯，不产图。
- **执行命令与结果**：

```
npx playwright test --project=layout --project=interaction \
  e2e/layout/requirement-func.spec.ts e2e/interaction/requirement-func.spec.ts \
  e2e/layout/requirement-completion.spec.ts e2e/interaction/requirement-tabs.spec.ts \
  --reporter=list
-> exit 0, 27 passed (N6 的 16 条 + N5 的 11 条)
```

> 合并 N5 / N4 后的 combined run 一度在 N5 自己的「切 tab 无写请求」用例上偶发红：`RequirementAutoPage` 挂载期的 `POST /plan/sync-docs`（docs ready + 无节点时自动同步）会跨过 `beforeEach` 的清空落到 `/__writes`。已在 `web/e2e/interaction/requirement-tabs.spec.ts` 的 `open()` 之后补一次流水账清空（判据仍只覆盖真点击区间），最终 clean run 27/27 全绿。N6 的 16 条 AC 在每一次运行中均通过。

## 2. 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-2.2 | PASS | `npx playwright test --project=layout --project=interaction <4 specs> --reporter=list` -> exit 0, 27 passed；`[AC-2.2] taskMerge=已合并 deliveryHeader=已合入 fine=已在 main 里，没有待合内容`，两处均无「未合并」 |
| AC-2.3 | PASS | 同上 -> exit 0；`[AC-2.3] first=未知 / 读取中 settled=已合并 delay=1200ms`；`page.route` 延迟 800ms 口径以 1200ms 执行，首帧无「未合并」，2s 后不再「读取中」 |
| AC-2.4 | PASS | 同上 -> exit 0；`[AC-2.4] cells=4 labels=任务/验收/合并/发布 mergeButtons=1`；交互层 `[AC-2.4] tab=delivery mergeWrites=0 totalWrites=0` |
| AC-2.5 | PASS | 同上 -> exit 0；`[AC-2.5] tickets afterLoad=1 after6s=1 deliveryAfterWrite=2 batchWrite=/api/requirements/e2e-req-pending/acceptance/verify`；计数 1 → 1 → 2 |
| AC-6.3 | PASS | 同上 -> exit 0；`[AC-6.3] unknown cells = 未知 / 读取中 (no 未合并/未发布/没有)`；git 响应永久挂起，两格文本符合 unknown 映射 |
| AC-3.1 | PASS | 同上 -> exit 0；`[AC-3.1] coverage="无验收标准 · 0 条验收标准" metricsHasPercent=false`；`证据覆盖` chip 与 `.metrics` 全无百分比 |
| AC-3.2 | PASS | 同上 -> exit 0；`[AC-3.2] chips=5 allTagI=true glued=0 duration="291 小时 46 分"`；5 个 chip 首子元素均为 I、标签与数值不粘连 |
| AC-3.3 | PASS | 同上 -> exit 0；`[AC-3.3] disabled=true markDoneWrites=0 why="无验收标准，不能关单 / 合并"`；后端 `can_mark_done=true` 仍被前端硬拦 |
| AC-3.4 | PASS | 同上 -> exit 0；`[AC-3.4/3.5] ac0NoPhantom=true covered=AC-2.1,AC-2.2,AC-2.3`；清单外 AC-9.9 被过滤 |
| AC-3.5 | PASS | 同上 -> exit 0；`[AC-3.4/3.5] covered=AC-2.1,AC-2.2,AC-2.3`；出现的编号逐一在 AC 清单内 |
| AC-3.6 | PASS | 同上 -> exit 0；`[AC-3.6] kv=0 / 0 hasAllDone=false hasPassed=false explicitZero=true`；done + AC=0 历史数据无「全部完成 / 验收通过」 |
| AC-3.7 | PASS | 同上 -> exit 0；`[AC-3.7] mergeDisabled=true why="无验收标准，不能关单 / 合并" navEnabled=true`；任务页 `small.why` 与交付页 `.why` 字符串相等 |
| AC-4.1 | PASS | 同上 -> exit 0；`[AC-4.1] PASS samples=20 distinct=读取中…`；阻断 `/git` 后每 100ms 采样 2 秒共 20 帧，无一帧为「不能合」 |
| AC-4.2 | PASS | 同上 -> exit 0；`[AC-4.2] header=读取中… tone="cvgcard" hint=true`；tone 无 `hot`，同屏「正在读仓库状态…」存在 |
| AC-4.3 | PASS | 同上 -> exit 0；`[AC-4.3] whyBottom=583 btnTop=583`；why 底边 ≤ 按钮顶边 |
| AC-4.4 | PASS | 同上 -> exit 0；`[AC-4.4] first=读取中… settled=已合入`；响应落地后卡头同步，2s 后首帧文本不残留 |

**总评：PASS**

## 3. 逐条明细与口径说明

- **AC-2.2 / 6.3**：任务页 `.deliv .dv` 索引 2/3 分别为合并 / 发布格；交付页 `.cvgcard` 索引 1 为「合并与发布」卡。unknown 由 `completionVM` 统一映射为「未知 / 读取中」，未命中「没有 / 未合并 / 未发布」。
- **AC-2.3 / 4.4**：`page.route` 对 `/api/requirements/:id/git` 做 1200ms 延迟（design §4 写 800ms，取更长延迟以保证首帧可观测；等价口径）。`page.waitForResponse` 在 `goto` **之前**挂监听，避免无延迟场景的响应竞态。
- **AC-2.4**：「一键合入」按钮计数 1；任务页「合并到 main」为导航，真点击后 URL `v=delivery` 且 `/__writes` 中 merge 写请求为 0。
- **AC-2.5**：任务 tab 首次进入 1 次 `GET /git`，停留 6s（跨 2 次以上 2.5s 软刷新）仍 1 次；批量人验写请求成功后显式 `refreshGit()` 使计数变 2。用单页重新导航分隔两轮，避免把 tab 切换自身的首次拉取误记为写后刷新。
- **AC-3.1 / 3.2**：`.metrics .mc` 结构 `<i>{{k}}</i>{{ ' ' + v }}`；AC=0 时 `证据覆盖` 走独立空态分支，无 `100%（0/0）` 类分数；5 个 chip 首子元素均为 `I`，标签与数值间有空白文本节点。
- **AC-3.3 / 3.6 / 3.7**：AC=0 夹具刻意给 `can_mark_done=true`，验证前端硬拦；done 历史数据形状（`bb2f5ab5`：`status=done`、无 `acceptance` 字段、outcome 空清单）显式呈现「0 条验收标准」；进行中 + AC=0 用例单独验「标记完成」disabled。两处 `.why` 同取 `completion.blockedReason`，字符串必然相等。
- **AC-4.1 / 4.2**：`page.route` 永久挂住 `/git`（不 continue 不 abort），`refreshGit()` 是 `void`，首帧照常渲染，可采样 `gitState === null` 的任意帧。
- **AC-4.3**：`gitBlocked` 夹具给 `dirty=true / dirty_files=3`，why 与「一键合入」按钮实测 `whyBottom=583 / btnTop=583`。

## 4. 夹具与代码落点

- `web/e2e/fixtures/api-payloads.mjs`：新增四个 N6 场景（merged / pending / ac0 / ac0-active / gitblocked）的 Requirement / Plan / Outcome / Git / Metrics / Tasks DTO。
- `web/e2e/mock-api.mjs`：按场景 id 分流；N5 的 `REQUIREMENT_FIXTURES` 与 N6 的 `cachedRequirementScenario` 并存，id 不重叠，合并冲突已解决。
- `web/e2e/fixtures/page-fixture.ts`：N5 与 N6 共用一个 `/__e2e/requirement/:id` 路由（挂 `Shell` 的 autopilot 分支 → 生产 `RequirementAutoPage`），避免同路径双路由互相覆盖。
- `web/e2e/layout/requirement-func.spec.ts`（13 条）、`web/e2e/interaction/requirement-func.spec.ts`（3 条）：本报告的 16 条 AC 断言。
