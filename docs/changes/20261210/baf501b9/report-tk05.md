# 结论表 · TK-05（N5）校验器三态夹具与隔离 harness

> 需求 id `baf501b9-579f-4276-b95e-cac74b1f773c` · 集成分支 `feature/20261210/baf501b9`
> 票：TK-05 / 节点 N5 · covers_ac：**AC-4.2、AC-4.3**
> 依赖：TK-01（三态适配层）、TK-04（节点完成判据），均已合入本分支（commit `9812e29`、`024a7c2`）。
> 本报告只写本票覆盖的 AC；整链路主验收归 TK-06，AC-4.4 回归归 TK-07。

## 1. 交付面（未碰产品代码）

| 文件 | 内容 |
|---|---|
| `web/e2e/fixtures/doc-validator-fail.mjs`（新增） | 恒 `fail`：忽略 `--doc/--json` 附加参数，stdout 输出 `ok:false` JSON + 1 条 violations，exit 1 |
| `web/e2e/fixtures/doc-validator-fault.mjs`（新增） | 恒 `fault`：exit 2（任意输出），适配层归 `fault/usage` |
| `web/e2e/fixtures/doc-validator-timeout.mjs`（新增） | 睡 12s 后返回；单独跑墙钟 ≥10s，经适配层跑在 10s 被切 `fault/timeout` |
| `web/e2e/node-completion.mjs`（新增） | 隔离 harness：独立 `PIEQI_HOME` + 端口、PATH 注入假 claude（print 路径）、经 API 建需求/节点/任务、驱动真实完成判定、输出 JSON 报告；`--self-check` 自检夹具与隔离编排 |

产品代码零改动：本票只新增 `web/e2e/` 下 4 个测试资产与本报告。

## 2. 隔离环境（不占生产实例）

- `PIEQI_HOME`：harness 自建 `<repo>/build/.node-completion-<pid>-<rand>`（调用方显式给则用调用方的），跑完删除。
- 端口：`3100`（`PIEQI_SERVER_PORT`）；每次跑完 harness 主动 `SIGTERM`→`SIGKILL` 子进程并验端口关闭（`port3100=closed`）。
- 项目目录：隔离 home 内临时 git 仓库（`git init` + 一次 commit），避免在主仓 `.git` 建分支（本机低完整性会拒绝）。
- 假 agent：仅在本 harness spawn 的子进程 `PATH` 前置 `claude.cmd`，发 `system/init` + `result(success)` 两行 stream-json，让 planned 票几秒内走 `completed`；**不发工具调用、不触发审批**，没有缩短任何审批超时，也没有开 `auto_approve_*`（`settings.json` 只设 `agents.enabled=[claude]` 与 `claude_transport=print`）。
- 前端 `npm run build` 已跑（`web/dist` 产出）；Go 按 AGENTS 落点编到 `build/pieqi.new.exe`（非空，47,737,856 字节），`GOTMPDIR` 在工作区内。

## 3. 验法与关键数字

### 3.1 夹具自检（`node web/e2e/node-completion.mjs --self-check` → exit 0）

| 夹具 | 实测 | 期望 | 结论 |
|---|---|---|---|
| fail | exit 1，`ok:false`，violations=1 | 退 1 且输出 `ok:false` | PASS |
| fault | exit 2 | 退 2 | PASS |
| timeout | exit 0，墙钟 12075 ms | 不早于 10s 返回 | PASS |

自检同时验证隔离实例 API 建需求/节点/任务：`publish_ok=true`、`materialized_tasks=1`、`node_ids=[N1]`，退出码 0。

### 3.2 AC-4.2 主证据（隔离实例 + 恒 fail 夹具）

按 AC 原文命令执行（`<tmp>` 用隔离 home）：

```
PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 \
PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" \
node web/e2e/node-completion.mjs --fixture=fail
```

报告关键值：`nodeDone=false`、`downstreamStarted=false`、`verdict=fail`；
N1 `status=completed`、`artifact_check.kind=fail`、violations=1（`"恒不通过夹具：无论产物内容如何，都判不通过（隔离验收用）"`）；
N2 `status=planned`（下游未推进）；
任务事件含 `"产物校验不通过：恒不通过夹具…"`。
退出码 0（harness 断言 `matched=true`）。

### 3.3 AC-4.3 主证据（未配置校验器命令 = 故障，不是不通过）

```
node web/e2e/node-completion.mjs --fixture=none
```

`PIEQI_DOC_VALIDATOR_CMD=""`（显式空串）→ `artifact_check.kind=fault`、`fault=missing_command`；
N1 `status=completed`、`nodeDone=true`、N2 `status=pending`（`downstreamStarted=true`）；
事件为 `"产物校验 warn（missing_command）：故障放行，不阻断节点完成"`，**无**「校验不通过」字样。
退出码 0。

旁证（同属三态故障放行，隔离实例内跑通）：

- `--fixture=fault`：exit 2 → `verdict=fault`、`fault=usage`、节点完成、下游启动、warn 事件。
- `--fixture=timeout`：12s 夹具在 10s 被适配层切为 `fault/timeout`（报告 `checked_at` 较启动晚约 10s），节点完成、下游启动、warn 事件。

### 3.4 回归（不写进本票 verdict，仅证明基线未破）

`GOTMPDIR=<abs> go test ./internal/core -run 'TestDocValidator|TestNodeCompletion|TestNodeDone|TestNodeArtifacts' -count=1` → `ok pieqi/internal/core 0.533s`。
（注：相对 `GOTMPDIR` 会让 `t.TempDir()` 报 `GetFileAttributesEx`，用绝对路径即过；与产品代码无关。）

## 4. 结论表（逐 AC）

| AC | 结论 | 证据 |
|---|---|---|
| AC-4.2 | PASS | `PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" node web/e2e/node-completion.mjs --fixture=fail` -> exit 0; report verdict=fail nodeDone=false downstreamStarted=false; N1 completed with artifact_check.kind=fail and 1 violation; N2 stays planned; harness --self-check -> exit 0 (fail exit=1 ok=false, fault exit=2, timeout 12075ms) |
| AC-4.3 | PASS | `node web/e2e/node-completion.mjs --fixture=none` -> exit 0; validator_cmd empty -> artifact_check.kind=fault fault=missing_command; N1 completed nodeDone=true N2 pending; event "产物校验 warn（missing_command）" and no "校验不通过"; `node web/e2e/node-completion.mjs --fixture=fault` -> exit 0 fault=usage; `--fixture=timeout` -> exit 0 fault=timeout |

## 5. 总评

总评：PASS

## 6. 给下游（TK-06 / TK-07）

- `node web/e2e/node-completion.mjs` 默认 `--fixture=fail`；传 `--fixture=fault|timeout|none` 可切三态；`--output=<path>` 另存 JSON 报告。
- 报告里的 `verdict` / `nodeDone` / `downstreamStarted` 直接取自隔离实例里的真实 `Task.ArtifactCheck` 与下游 Task 状态，不是 harness 自算的假值。
- TK-06 可直接复用同一命令做主验收；要加饥饿补拉 / 并发唯一性时，注意本 harness 的 `settings.json` 只开 claude 且走 print，补拉配置需在隔离 config 里另设（本票未碰 TK-03 配置键）。
- 已知边界：R2 的 `ac-gate.mjs --doc` 仍未合入（B-1），本轮三态一律走 `PIEQI_DOC_VALIDATOR_CMD` 指向的夹具；R2 合入后适配层一行不改即可接真实校验器。
