# Split · R3 调度自愈与完成语义

> 章程 `ssdd-8` · 第 4 章（Split）· 需求 id `baf501b9-579f-4276-b95e-cac74b1f773c`
> 上游：`requirement.md`（4 UC / 15 AC）、`design.md`（§3 形态、§4 逐 AC 验法）
> 落点：`docs/changes/20261210/baf501b9/tasks.md`
> 先拆票、再聚合节点；票表与节点表列序固定，供「按文档生成节点」解析。本章只写文档，不物化、不派活。

## 1. 票表

| 票号 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 三态校验器适配层：`DocVerdict`/`DocVerdictKind`、退出码 0/1/2/其他→pass/fail/fault、`missing_command`/`timeout`/`bad_output`/`usage` 四类故障、`PIEQI_DOC_VALIDATOR_CMD` 前缀替换、10s 超时；缺省命令常量只在本文件 | `internal/core/doc_validate.go`；`internal/core/doc_validate_test.go` | — | AC-4.1、AC-4.3、AC-4.5 | `go test ./internal/core -run 'TestDocValidator'`；另跑 `grep -rn "ac-gate" --include=*.go internal/ cmd/` 断言命中只在 `doc_validate.go` |
| **TK-02** | `ActivatePlanned` 改为锁内 CAS：状态复查进 `Update` mutator，暴露 `ErrTaskNotFound`/`ErrNotPlanned`/`ErrDepsUnsatisfied`；`Start`/`StartRich`/`startPlannedTasks` 对 `ErrNotPlanned` 降为 Debug | `internal/core/dag_schedule.go`；`internal/core/task_runner.go`；`internal/core/dag_schedule_test.go` | — | AC-2.1 | `go test -race ./internal/core -run TestActivatePlanned_ConcurrentOnlyOneWins`（断言 `started==1`、`success==1`、`rejected==1`、终态 `pending`） |
| **TK-03** | 补拉循环：`RunReconcile`/`ReconcileOnce`/`reconcileOnceAt`、active+pinned 过滤、就绪阈值 30s、单轮 200/激活 50、`atomic.Bool` 防重入、跳过原因事件（同票同因仅首次/变化 Info）；`startPlannedTasks` 返回 `StartSkip`；main 启动与关停；配置 `reconcile.enabled/interval/min_wait` | `internal/core/reconcile.go`；`internal/core/reconcile_test.go`；`internal/core/dag_schedule.go`；`cmd/pieqi/main.go`；`config.example.yaml`；`internal/config` | TK-02 | AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-2.2 | `go test ./internal/core -run 'TestReconcile'`；`go test ./internal/config -run TestConfig_Example` |
| **TK-04** | 节点完成判据：`Task.ArtifactCheck`、`NodeDone`、`NodeArtifacts`（`PlanTicket.Scope` + `looksLikeDocScope`，声明无路径→`fault/unresolved_path`）、`evaluateNodeArtifact` 挂 `completeTask` 的 `transition(completed)` 之后、`DepsSatisfied` 追加 `NodeDone`、条件调度；CONTEXT 加「规划产物 vs Artifact」消歧 | `internal/model/task.go`；`internal/core/node_completion.go`；`internal/core/node_completion_test.go`；`internal/core/dag_schedule.go`；`internal/core/task_runner.go`；`docs/CONTEXT.md` | TK-01 | AC-3.1、AC-3.2、AC-3.3、AC-4.1、AC-4.4 | `go test ./internal/core -run 'TestNodeCompletion\|TestNodeDone\|TestNodeArtifacts'` |
| **TK-05** | test 夹具与隔离 harness：恒 `fail`、恒 `fault`、超 `timeout` 三个校验器脚本；`node-completion.mjs` 起独立 `PIEQI_HOME`+端口，经 API 建需求/节点/任务并输出 JSON 报告（不改产品代码） | `web/e2e/fixtures/doc-validator-fail.mjs`；`web/e2e/fixtures/doc-validator-fault.mjs`；`web/e2e/fixtures/doc-validator-timeout.mjs`；`web/e2e/node-completion.mjs` | TK-01, TK-04 | AC-4.2、AC-4.3 | 三个夹具各跑一次：`fail` 退 1 且输出 `ok:false`；`fault` 退 2；`timeout` 不早于 10s 返回（被 R3 超时切为 fault）；harness `--self-check` 退出 0 |
| **TK-06** | 隔离环境功能测（主验收）：用三个夹具分别跑 fail / fault / timeout 三态；构造 N4 式饥饿（依赖齐、超阈值）验证 60s 内补拉；并发补拉与完成回调验证只启动一次；逐条写结论并给总评 | `docs/changes/20261210/baf501b9/report-test.md`；`web/e2e/node-completion.mjs` | TK-03, TK-04, TK-05 | AC-1.1、AC-2.1、AC-2.2、AC-3.2、AC-4.2 | `PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" node web/e2e/node-completion.mjs`；报告逐条 PASS/FAIL，末行「总评：PASS / FAIL」 |
| **TK-07** | AC-4.4 真实样本回归：用 **R1/R2 分支真实的 `tasks.md`**（`git show feature/20261210/336a0df1:docs/changes/20261210/336a0df1/tasks.md`、`.../87d4082e/tasks.md`）的代码类节点做输入，断言 `NodeArtifacts` 判 `declared=false`、完成不受阻、校验器 0 调用；不造文档类假节点 | `web/e2e/no-artifact-regression.mjs`；`docs/changes/20261210/baf501b9/report-ac44.md` | TK-01, TK-04 | AC-4.4 | `node web/e2e/no-artifact-regression.mjs`；断言 R2 的 N1（`internal/core`/`web/scripts` 涉及面）与 R1 同类节点 `declared===false && nodeDone===true && validator.calls===0`，报告末行「总评：PASS / FAIL」 |

> 票的 Done 只到定向单测 / harness 自检；整链路跑通归 TK-06、TK-07。

## 2. 节点表

| 节点 | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01 | 三态适配层是一个独立可测的进程边界，单文件 + 单测即可合入，不与调度面耦合 | `feat(core): 文档校验三态适配层` | backend |
| **N2** | TK-02 | CAS 语义改的是共享激活函数与三个调用方，必须一次改完，否则 `ErrNotPlanned` 会在一半路径上被当失败 | `fix(core): ActivatePlanned 锁内 CAS` | backend |
| **N3** | TK-03 | 补拉本体 + 启动编排 + 配置键是同一件事；分开合会出现「循环起了但没配置」或「配置有了但没人调」 | `feat(core): 周期补拉 reconcile` | backend |
| **N4** | TK-04 | 完成判据改 `Task` 模型、共享判定 `DepsSatisfied` 与 `completeTask` 三处，必须同一 PR 保证行为一致 | `feat(core): 节点完成叠加产物校验` | backend |
| **N5** | TK-05 | 夹具与 harness 同属验收资产，且必须在主验收前先自检可用；不碰产品代码 | `test(e2e): 校验器三态夹具与隔离 harness` | test |
| **N6** | TK-06 | 主验收：三态、饥饿补拉、并发唯一性在同一隔离实例里一次跑完，共用一套装卸与日志 | `test(e2e): 隔离环境三态与补拉验收` | test |
| **N7** | TK-07 | 回归验收独立成节点：它读的是别的需求的真实文档，环境与主验收不同（不需起服务），失败含义也不同（回归破 vs 新功能错） | `test(e2e): 无产物节点完成回归（R1/R2 真实样本）` | test |

## 3. 依赖图

```
票视角：
TK-02 ──► TK-03 ─────────────┐
                             ├──► TK-06
TK-01 ──► TK-04 ──► TK-05 ───┘
            └──────► TK-07

节点视角：
N2 ──► N3 ──────────┐
                    ├──► N6
N1 ──► N4 ──► N5 ───┘
        └────► N7
```

- 无环：所有边都是「适配层 → 使用方」「CAS → 补拉」「夹具 → 验收」。
- `TK-07` 与 `TK-05/06` 可并行（前者只读文档 + 单进程断言，后者起隔离服务）；同为实现之后的 test 角色，若并发槽不足按 N5 → N7 → N6 顺序执行。

## 4. AC 覆盖矩阵

| AC | 覆盖票 | 节点 | 主证据 |
|---|---|---|---|
| AC-1.1 | TK-03、TK-06 | N3、N6 | 单测假时钟 + 隔离实例 60s 内拉起 |
| AC-1.2 | TK-03 | N3 | 阈值减 1s 不拉 |
| AC-1.3 | TK-03 | N3 | 依赖未齐不拉 |
| AC-1.4 | TK-03 | N3 | 并行上限挡住 + 原因事件 |
| AC-1.5 | TK-03 | N3 | 零事件票仍被拉起 |
| AC-2.1 | TK-02、TK-06 | N2、N6 | `-race` 并发一胜一拒 + e2e 复核 |
| AC-2.2 | TK-03、TK-06 | N3、N6 | 两轮 tick 只启动一次 |
| AC-3.1 | TK-04 | N4 | 通过 → 完成 + 下游 pending |
| AC-3.2 | TK-04、TK-06 | N4、N6 | `fail` 夹具 → 不算完成、下游 planned |
| AC-3.3 | TK-04 | N4 | running/planned 均不算完成 |
| AC-4.1 | TK-01、TK-04 | N1、N4 | `fail.kind != fault.kind`，fault 完成、fail 不完成 |
| AC-4.2 | TK-05、TK-06 | N5、N6 | 可注入夹具 → 隔离实例造出「不通过」 |
| AC-4.3 | TK-01、TK-05 | N1、N5 | 命令缺失 = fault，节点完成 + warn |
| AC-4.4 | TK-04、TK-07 | N4、N7 | 单测 + R1/R2 真实节点回归 |
| AC-4.5 | TK-01 | N1 | `ac-gate` 字面量只在 `doc_validate.go` |

**覆盖统计：15 / 15，每条至少一票；无 AC 只挂在 test 票上（每条都有实现票落点）。**

## 5. 执行顺序与并行度

| 阶段 | 可并行 | 说明 |
|---|---|---|
| 第一波 | N1、N2 | 互不依赖；`s2-dag` 并行上限 2，正好两张；`s1-plan-serial` 下按序（N1 → N2） |
| 第二波 | N3、N4 | N4 依赖 N1；N3 依赖 N2。两者都动 `dag_schedule.go`，实际按并行上限串行，先合者后合并者需 rebase |
| 第三波 | N5、N7 | N5 需 N4；N7 需 N1+N4，可与 N5 并行 |
| 收尾 | N6 | 需 N3+N4+N5；最后跑，报告即验收面 |

- 冲突面：N3 与 N4 都改 `internal/core/dag_schedule.go`（前者加 `StartSkip` 返回值，后者改 `DepsSatisfied`），必须串行合入，后合者 rebase；N4 与 N2 都改 `task_runner.go`（前者插判定，后者改 `ErrNotPlanned` 处理），同样串行。
- 建议合入顺序：N1 → N2 → N4 → N3 → N5 → N7 → N6。理由：N4 是完成判据的地基，N3 的补拉要在 `NodeDone` 语义稳定后再验收。

## 6. 拆不动的阻断项

| # | 阻断 / 限制 | 影响 | 处置 |
|---|---|---|---|
| B-1 | R2 的 `ac-gate.mjs --doc` 未合入本分支 | AC-3.1 的「真实校验通过」无法在本轮 e2e 里跑；只能单测 fake + 夹具 fail/fault | 不阻断验收：AC-3.1 是单测级；AC-4.2 用夹具。R2 合入后补一条真实 `--doc` pass 的验证（一次性命令，不另立票） |
| B-2 | TK-07 依赖本仓存在 R1/R2 分支引用 | 若分支被清理，`git show` 取不到真实样本 | 先 `git fetch origin feature/20261210/336a0df1 feature/20261210/87d4082e`；仍取不到时暂停该票，不降级成虚构夹具（否则 AC-4.4 失去真实样本意义） |
| B-3 | TK-06 需要空闲端口与独立 `PIEQI_HOME` | 与现网 3000 / 用户数据冲突 | 固定 3100 + 临时目录；结束清理，不写 `~/.pieqi` |
| B-4 | 补拉的 30s 周期在 e2e 里会拖时间 | AC-1.1 的「60s 内」要真等 | 隔离实例用 `PIEQI_RECONCILE_INTERVAL=5s`、`PIEQI_RECONCILE_MIN_WAIT=5s` 缩短（仅测试环境），断言仍用「一次周期内拉起」；生产默认值不变 |

> 备注：CONTEXT 的「规划产物 vs Artifact」消歧并入 TK-04 的涉及面，不单开文档票 —— 它随完成判据一起生效，单独合入会出现「术语已改、代码未改」的悬空状态。
