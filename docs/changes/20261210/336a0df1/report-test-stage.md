# 测试报告 · 章节推进与真相口径验收（N5 / TK-07）

> 需求 id `336a0df1-bf8a-4744-baaa-4b4bcdda999c` · 节点 N5 · 票 TK-07
> 合入目标：`feature/20261210/336a0df1` · 交付物仅本报告，未改产品代码
> 依赖 TK-04 / TK-05 已随 N2 / N3 合入需求分支：`f1ab142`→`3e1ed31`（TK-04）、`d3ba3af`→`32ef9ff`（TK-05）；本票在基于需求分支 tip `3e1ed31` 的 task worktree 上验收

## 1. 环境与口径

- 工作树：`D:/code/go/pieqi/.worktrees/8eb098a6-6ee1-48c9-aec9-57f7e9f48929`，分支 `task/8eb098a6-...`，起点即需求分支 tip `3e1ed31`（`git merge-base --is-ancestor feature/20261210/336a0df1 HEAD` 为 true）。
- 构建：`cd web && npm ci --offline --no-audit --no-fund` + `npm run build` -> exit 0（343 modules，`dist/index.html` 2.19 kB）；`GOTMPDIR=<repo>/build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` -> exit 0，产物 **47,753,216 字节**（非零）。按 AGENTS.md 速查第 3 条，产物只落在 `build/pieqi.new.exe`，**未投递、未重启任何服务**，生产 `:3000` 未触碰。
- 隔离实例（按 `docs/testing/ui-e2e.md`「隔离原则」）：`PIEQI_HOME=<repo>/build/.pieqi-e2e-stage`（独立于 `~/.pieqi`）、`PIEQI_SERVER_PORT=3102`（避开 `:3000` 生产与 `:3100/:3101` UI e2e）、`PIEQI_CONFIG=config.example.yaml`、`PIEQI_CHANNELS_LARK_ENABLED=false`。`GET /api/tasks` 与 `GET /api/requirements` 均 200；验收后已停止实例，`:3102` 回连为 000。
- Go 测试临时目录：`GOTMPDIR` 用**工作区内绝对路径** `<repo>/build/.gotmp`。此前用相对路径 `build/.gotmp` 时，`go test` 的工作目录是包目录（`internal/core`），`t.TempDir()` 解析到不存在的 `internal/core/build/.gotmp`，导致两条用例报 `GetFileAttributesEx ... no such file` 假红；改绝对路径后全绿（见 §4）。
- 未缩短任何审批超时、未开启 auto-approve、未跳过任何判据换绿灯。

## 2. 隔离实例 HTTP 观测（AC-3.1 的观察点）

| 步骤 | 命令 | 结果 |
|---|---|---|
| 起实例 | `PIEQI_HOME=... PIEQI_SERVER_PORT=3102 build/pieqi.new.exe` | `pieqi starting {"addr": ":3102"}`，`api enabled` |
| 探活 | `curl --noproxy '*' -o /dev/null -w "%{http_code}" http://127.0.0.1:3102/api/tasks` | `200` |
| 建需求 | `POST /api/requirements` | `201`，id `1a01fe68-2b36-4d08-a9c1-7a8054299d19` |
| 初始化草稿 | `PUT /api/requirements/<id>/plan/draft -d '{"stage":"intent"}'` | `200`，`draft.stage="intent"` |
| **观察 stage** | `GET /api/requirements/<id>` | `200`，`plan_draft.stage="intent"`，`plan_draft.requirement_id` 与需求 id 一致 |

> 证据分工：隔离实例证明 `GET /api/requirements/:id` 的 `plan_draft.stage` 是**真实可读、可跨进程持久化**的观察通道（初始值为 `intent`）。当前服务没有「直接触发章节推进」的 HTTP 端点——推进由 `completeTask` 收尾钩子 `maybeAdvancePlanStage` 触发，需真实 agent 跑完一轮规划任务，故「校验通过 → stage 推进到 `requirement` + 留事件」这一断言由 Go 测试 `TestPlanStageAdvance` 在同一套 `RequirementStore`（即 `/api/requirements/:id` 的数据源）上完成，见 §3 AC-3.1。两者合并覆盖该 AC 的「推进行为 + HTTP 观察点」，未用 PUT draft 伪造推进结果。

## 3. 逐 AC 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-3.1 | PASS | `GOTMPDIR=<repo>/build/.gotmp go test ./internal/core -run TestPlanStage -v -count=1` -> exit `0`，`ok pieqi/internal/core 2.205s`；`TestPlanStageAdvance (0.31s)` PASS：`stage=requirement`、事件含 `plan stage advanced` + `requirement`（`plan_stage_hook_test.go:59-68`）、`ResumeRich` 恰好 1 次且 prompt 指向 `Requirement`（`:69-74`）、同 SHA 二次收尾不再推进/续跑（`:76-110`）；隔离实例 `GET /api/requirements/1a01fe68-...` -> `200`，`plan_draft.stage="intent"`（观察通道，见 §2） |
| AC-3.2 | PASS | 同一次 `go test ./internal/core -run TestPlanStage -v -count=1` -> exit `0`；`TestPlanStageFailClosed (1.02s)` PASS，**4/4** 故障子例 stage 保持 `intent`、err 非空、`StageDocSHA` 未写：`node_missing (0.30s)`、`timeout (0.36s)`、`output_not_json (0.22s)`、`doc_not_generated (0.14s)`；另 `TestPlanStageStructureFail (0.29s)` PASS：结构不合格 exit 1 亦停在原章并点名 `min_size` |
| AC-3.3 | PASS | `GOTMPDIR=<repo>/build/.gotmp go test ./internal/workflow -run TestPlanStageSequence -v -count=1` -> exit `0`，`ok pieqi/internal/workflow 0.058s`；同族 core `TestPlanStageSequence (0.03s)` PASS：序列严格 `intent>requirement>design>split`、无 plan 组返回空、registry 未接线回落默认四章；`TestPlanStageNoSkip (0.12s)` PASS：从 `intent` 直跳 `design` 被拒且错误含「越级」，stage 保持 `intent` |
| AC-4.1 | PASS | `grep -n "规划期唯一真相" docs/CONTEXT.md` -> exit `0`，命中 `docs/CONTEXT.md:156`（同一行含「四章文档」+「唯一真相」）；`grep -n "body" docs/CONTEXT.md \| grep "只读"` -> exit `0`，命中 `:156`（含「body」+「只读」）；node 断言 `AC41=true`（exit 0） |
| AC-4.2 | PASS | `grep -n "以四章文档为准" docs/CONTEXT.md` -> exit `0`，命中 `docs/CONTEXT.md:157` 且该行含 `body`；`grep -n "不回写" docs/CONTEXT.md` -> exit `0`，命中 `:157`；node 断言 `AC42=true, conflictLines=[157], noWriteLines=[157]`（exit 0）；`test -f docs/adr/0025-plan-docs-source-of-truth.md` -> true，ADR `:5`/`:18` 与 CONTEXT 词条互链 |

**总评：PASS**

## 4. 口径与降级说明

- **无 FAIL 项**：5 条 AC 全部有命令 + 退出码 + 关键数字支撑，无需开 blocker Issue；本票可按 completed 交付。
- **GOTMPDIR 绝对路径**：AGENTS.md 速查第 4 条要求 `GOTMPDIR` 在工作区内；但 `t.TempDir()` 会读该值，相对路径在 `go test` 的包工作目录下解析失败。本票全程用工作区内**绝对路径** `<repo>/build/.gotmp`，既满足「工作区内」又不改变命令的工程形态，未改任何测试代码。
- **AC-3.1 证据边界**：隔离实例只验证 HTTP 观察通道与 stage 持久化（`intent`）；推进到 `requirement` + 事件由 Go 测试在 `RequirementStore` 上断言，未用 `PUT /plan/draft` 伪造推进。服务无直接推进端点，完整 HTTP 链路需真实 agent 完成规划任务，超出「只加报告」的票面范围。
- **涉及面**：仅新增本报告；`web/dist`、`node_modules`、`build/.gotmp`、`build/pieqi.new.exe`、`build/.pieqi-e2e-stage` 均为 gitignored 的构建/验证产物，不在交付清单。工作树在写报告前 `git status --short` 为空。
- **提交与合入**：仅 `git add -- docs/changes/20261210/336a0df1/report-test-stage.md`，不 `git add -A` / `git add .`；合入 `feature/20261210/336a0df1`，不推 main。
