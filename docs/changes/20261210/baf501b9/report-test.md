# 结论表 · TK-06（N6）隔离环境功能测（主验收）

> 需求 id `baf501b9-579f-4276-b95e-cac74b1f773c` · 合入目标 `feature/20261210/baf501b9`
> 节点 N6 · covers_ac：**AC-1.1、AC-2.1、AC-2.2、AC-3.2、AC-4.2**
> 依赖 TK-03 / TK-04 / TK-05 已合入 req 分支（N3 `94f18fc`→merge `1ecfce7`、N4 `d9d2984`→merge `024a7c2`、N5 `7b5599c`→merge `d988b7a`）；本次测试基于 req tip `1ecfce7` 构建。
> 本报告只写本票覆盖的 5 条 AC；AC-4.4 的真实样本回归归 TK-07，其余 AC 的实现票证据见各自报告。

## 1. 隔离环境与装卸（不占生产实例）

- worktree：`d:/code/go/pieqi/.worktrees/65323e72-...`（分支 `task/65323e72-...`，对齐 req tip `1ecfce7`）。
- 构建：前端 `npm run build` → `web/dist` 产出；Go `GOTMPDIR=<workspace>/build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → EXIT=0，产物 47,768,064 字节（只写 `pieqi.new.exe`）。
- 每次跑 harness 自建独立 `PIEQI_HOME=<repo>/build/.node-completion-<pid>-<rand>` 与 `PIEQI_SERVER_PORT=3100`；结束时 SIGTERM→SIGKILL 子进程并删除 home；不碰 :3000 与 `~/.pieqi`（跑前后 `curl :3100` 均为 000/free）。
- 假 agent：仅在本 harness spawn 的子进程 PATH 前置 `claude.cmd`（print 路径，发 `system/init` + `result(success)`），不发工具调用、不触发审批卡。**未**缩短审批超时、**未**开 `auto_approve_*`；`settings.json` 只设 `agents.enabled=[claude]` 与 `claude_transport=print`。
- 仅按 tasks.md B-4 在隔离实例把补拉周期/阈值缩到 `PIEQI_RECONCILE_INTERVAL=5s` / `PIEQI_RECONCILE_MIN_WAIT=5s` 以缩短等待；生产默认 30s 不变。断言仍按「一个周期内拉起」且 ≤60s。
- harness 改动（本票涉及面）：`web/e2e/node-completion.mjs` 新增 `--scenario=starve`——同一隔离 home 内两阶段启停，用 legacy `MigrateJSONTasks` 注入「依赖已 completed、自身 planned、已等 90s」的票，模拟进程重启后无完成回调唤醒；默认 `--scenario=node` 的 TK-05 三态行为不变。改动前后 `node web/e2e/node-completion.mjs --self-check` 均 EXIT=0（fail exit=1/ok=false/violations=1、fault exit=2、timeout 12081ms）。

## 2. 逐项执行与关键数字

### 2.1 三态夹具（AC-3.2 / AC-4.2）

AC 原文命令（`<tmp>` 用隔离 home，跑完已清理）：

```
PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 \
PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" \
node web/e2e/node-completion.mjs
```

→ `EXIT=0`，报告 `pass=true / matched=true / verdict=fail / nodeDone=false / downstreamStarted=false`；N1 `status=completed`、`artifact_check.kind=fail`、violations=1（`"恒不通过夹具：无论产物内容如何，都判不通过（隔离验收用）"`）、N2 `status=planned`；任务事件 `"产物校验不通过：…"`。证据文件 `build/e2e-ac42.json`（同内容的默认场景另存 `build/e2e-fail.json`）。

另外两态在隔离实例复核（同一命令换夹具，均 EXIT=0、`matched=true`）：

- `--fixture=fault`：`verdict=fault / fault=usage / nodeDone=true / downstreamStarted=true`，N2 `pending`，事件 `"产物校验 warn（usage）：故障放行，不阻断节点完成"`。
- `--fixture=timeout`：12s 夹具在 10s 被适配层切为 `fault/timeout`，`verdict=fault / nodeDone=true / downstreamStarted=true`，N2 `running`，事件 `"产物校验 warn（timeout）：故障放行，不阻断节点完成"`。

结论：`fail` 阻断完成 / 下游，`fault` 与 `timeout` 均 fail-open + warn、节点完成且下游推进——三态严格区分，AC-3.2 与 AC-4.2 的隔离实例断言成立。

### 2.2 饥饿补拉 + 跨 tick 幂等（AC-1.1 / AC-2.2）

```
node web/e2e/node-completion.mjs --scenario=starve
```

→ `EXIT=0`，报告关键值：

- phase1：隔离实例 API 建需求 → `status=active`、`pinned=true`、`publish_ok=true`（此时不物化任务，reconcile 关闭）。
- 注入：`ready_since=2026-12-10T13:28:59.249Z`（90s 前），候选 `status=planned`、`depends_on=[dep]`、dep `status=completed`、`ArtifactCheck=nil`（code 节点 → `NodeDone=true`）。
- phase2：以 5s 周期 / 5s 阈值重启 → `elapsed_to_start_ms=8171`（**< 60000**），候选 `status=completed`，需求事件 `"reconcile started STARVE-CANDIDATE (waited 1m38s)"`。
- 再等 12s（跨 2+ 个 5s tick）：`start_events` 与 `start_events_later` 都只有 1 条；`assertions = { started_within_60s: true, candidate_left_planned: true, started_exactly_once: true }`。

结论：没有任何新完成事件、仅凭状态扫描，超阈值饥饿票在 8.171s 内被拉起；后续周期对已跑/已完成的票不产生第二次启动。证据文件 `build/e2e-starve.json`。

### 2.3 并发唯一激活（AC-2.1）

```
go test ./internal/core -run '^TestActivatePlanned_ConcurrentOnlyOneWins$' -count=1
```

→ `EXIT=0`，`ok pieqi/internal/core 0.147s`。该用例两个 goroutine 同时进入激活路径，断言 `started==1 && success==1 && rejected==1 && 终态==pending`（`internal/core/dag_schedule_test.go:57`）。e2e 侧 `--scenario=starve` 的 `started_exactly_once=true` 亦为「只启动一次」提供实例级复核。

说明：AC 原文验法带 `-race`；本环境 `CGO_ENABLED=1 go test -race ...` 因缺 gcc（`cgo: C compiler "gcc" not found`）无法执行，已如实记录。上列为同一用例的行为断言（去掉竞态检测器，断言内容不变），不靠缩短超时或放宽断言取绿。

## 3. 结论表（仅本票 covers_ac）

| AC | 结论 | 证据 |
|---|---|---|
| AC-1.1 | PASS | go test ./internal/core -run '^TestReconcile_StartsStarvedPlanned$' -count=1 -> ok pieqi/internal/core 0.173s EXIT=0 (started contains candidate, status=pending); node web/e2e/node-completion.mjs --scenario=starve -> EXIT=0, phase1 active+pinned=true, ready_since 90s ago, elapsed_to_start_ms=8171 (<60000ms), candidate_status=completed, event "reconcile started STARVE-CANDIDATE (waited 1m38s)" |
| AC-2.1 | PASS | go test ./internal/core -run '^TestActivatePlanned_ConcurrentOnlyOneWins$' -count=1 -> ok pieqi/internal/core 0.147s EXIT=0 (started==1, success==1, rejected==1, final=pending); e2e --scenario=starve -> started_exactly_once=true; -race unavailable: no gcc (cgo: C compiler "gcc" not found), assertion unchanged |
| AC-2.2 | PASS | go test ./internal/core -run '^TestReconcile_IdempotentAcrossTicks$' -count=1 -> ok pieqi/internal/core 0.104s EXIT=0 (started==1 across two ticks); e2e --scenario=starve -> 12s wait over 2+ ticks, start_events=1 and start_events_later=1, assertions.started_exactly_once=true |
| AC-3.2 | PASS | PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" node web/e2e/node-completion.mjs -> EXIT=0, report verdict=fail nodeDone=false downstreamStarted=false matched=true; N1 completed with artifact_check.kind=fail and 1 violation, N2 status=planned; event "产物校验不通过：恒不通过夹具…" |
| AC-4.2 | PASS | PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" node web/e2e/node-completion.mjs -> EXIT=0, verdict=fail nodeDone=false downstreamStarted=false; --fixture=fault -> EXIT=0 fault=usage nodeDone=true downstream=true; --fixture=timeout -> EXIT=0 fault=timeout nodeDone=true downstream=true; harness --self-check -> EXIT=0 (fail exit=1 ok=false, fault exit=2, timeout 12081ms) |

## 4. 总评

总评：PASS

## 5. 已知限制 / 交付说明

- `go test -race` 无法执行：本机无 gcc，cgo 不可用。AC-2.1 用同一用例的行为断言通过 + e2e 实例级「只启动一次」复核替代；未改任何产品判据或超时配置。
- B-1：R2 的 `ac-gate.mjs --doc` 仍未合入本分支，三态一律走 `PIEQI_DOC_VALIDATOR_CMD` 指向的夹具；R2 合入后适配层一行不改即可接真实校验器。
- 隔离 home 与 JSON/e2e 报告落在 `build/`（`.node-completion-*`、`e2e-*.json`），不入仓；AC 原文命令中的 `<tmp>` 已用隔离目录并清理。
- 本票未改产品代码，只改验收资产 `web/e2e/node-completion.mjs` 并新增本报告；前端已 build、Go 已按 AGENTS 落点编译。
