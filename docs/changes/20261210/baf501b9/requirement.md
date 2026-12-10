# Requirement · R3 调度自愈与完成语义

> 章程 `ssdd-8` · 第 2 章（Requirement）· 需求 id `baf501b9-579f-4276-b95e-cac74b1f773c`
> 输入：`intent.md`（I-1 / I-2；§5.1 已定方案 2 接口注入；两条已定口径：补拉只看状态、校验器故障 fail-open）
> 落点：`docs/changes/20261210/baf501b9/requirement.md`
> 本章只定义产品行为与验收标准：不写实现方案、不拆票、不改第 1 章结论。

## 1. 目标与非目标

**目标**：让「依赖已齐却长期停在 planned」的票自己起来；让「节点完成」从自报变成「任务终态 + 产物校验通过」，同时保证校验器故障与无产物节点都不会把执行卡死。

**非目标**（与第 1 章 §7 一致）：

- 不改 DAG 依赖语义、不改并行上限默认值与配置界面、不改审批与风险口径。
- 不扫事件日志做兜底、不引入队列/外部调度器、不新建第二套调度服务。
- 不把 R2 分支整体合入；不给代码/测试节点新造构建类产物判据。
- 不自动修复不合格产物（不自动重跑、不改文档内容）。
- 不改前端既有票状态展示契约（`vm.ts` 的 `ticketState`）。

## 2. UserCase

### UC-1 饥饿票的周期补拉

- **角色**：需求图里等票跑起来的人；执行补拉的调度循环（系统角色）。
- **触发 / 前置**：周期 tick 到达；前置是需求处于 active 且有 pinned plan，票为 planned、`DependsOn` 全部 completed、就绪等待已超阈值。
- **主流程**：1) 周期扫描各 active 需求的 planned 票；2) 筛出「依赖齐 + 就绪超阈值」的票；3) 过与主路径相同的统一门禁（缺 agent / 高风险待审 / 实现类并行上限）；4) 门禁放行的票激活为 pending 并启动；5) 留下一条补拉事件，写清票号与就绪时长。
- **分支与异常**：门禁仍挡住 → 票保持 planned，等下一个周期，不报错；依赖未齐 → 不进入候选；就绪未超阈值 → 不进入候选；票已非 planned（被主路径抢走）→ 跳过；无 pinned plan 的需求 → 不参与。
- **对应诉求**：I-1（P2-7）。

- **AC-1.1** 构造「依赖全部 completed、自身 planned、就绪等待已超阈值」的票，在没有任何新完成事件的情况下，一次周期扫描后该票被激活为 pending 并启动。

  - 验法：`go test ./internal/core -run TestReconcile_StartsStarvedPlanned`；用注入的假时钟把就绪时长推过阈值，只调一次补拉（不调 `scheduleReadyDependents`）
  - reach：repo
  - probe：`internal/core/reconcile_test.go`、`internal/core/dag_schedule.go`
  - assert：`started.includes(taskId) && statusOf(taskId) === "pending"`

- **AC-1.2** 依赖已齐但就绪等待未超阈值的票，周期扫描不拉起它，状态仍为 planned。

  - 验法：`go test ./internal/core -run TestReconcile_SkipsBelowThreshold`；假时钟只推进到阈值减 1 秒
  - reach：repo
  - probe：`internal/core/reconcile_test.go`
  - assert：`started.length === 0 && statusOf(taskId) === "planned"`

- **AC-1.3** 依赖未齐（存在 planned/pending/running/failed 的前置）的票，即使自身等待很久也不被补拉。

  - 验法：`go test ./internal/core -run TestReconcile_IgnoresUnsatisfiedDeps`
  - reach：repo
  - probe：`internal/core/reconcile_test.go`
  - assert：`started.length === 0 && statusOf(taskId) === "planned"`

- **AC-1.4** 补拉命中但被实现类并行上限挡住时，票保持 planned，只记一条可查原因，不产生启动，也不把票标成失败。

  - 验法：`go test ./internal/core -run TestReconcile_ParallelCapKeepsPlanned`
  - reach：repo
  - probe：`internal/core/reconcile_test.go`
  - assert：`started.length === 0 && statusOf(taskId) === "planned" && taskError(taskId) === "" && events.some(e => e.text.includes("implement parallel cap"))`

- **AC-1.5** 补拉的候选判定只来自任务当前状态，不读取事件日志：对一张「零事件、零新回调」的 planned 票，补拉同样能把它拉起。

  - 验法：`go test ./internal/core -run TestReconcile_NoEventHistoryStillStarts`
  - reach：repo
  - probe：`internal/core/reconcile_test.go`
  - assert：`task.events.length === 0 && started.includes(taskId)`

### UC-2 补拉与主路径抢同一张票

- **角色**：执行补拉的调度循环、完成任务回调（两个并发发起方）。
- **触发 / 前置**：同一张 planned 票同时满足「完成回调唤醒」与「补拉」条件，两者在同一时刻尝试激活。
- **主流程**：1) 两方各自读取票状态；2) 只有一方能把 planned 改为 pending；3) 成功方启动一次；4) 失败方得到「已不是 planned」的可识别结果并放弃。
- **分支与异常**：失败方不得覆盖成功方的状态、不得再启动；重复周期扫描对 pending/running/completed 的票一律不处理。
- **对应诉求**：I-1（P2-7 的并发唯一性，对应 AC-R3.2）。

- **AC-2.1** 补拉与完成回调并发抢同一张 planned 票时，恰好一方激活成功、只启动一次；另一方得到「非 planned」的失败结果，票最终状态为 pending。

  - 验法：`go test -race ./internal/core -run TestActivatePlanned_ConcurrentOnlyOneWins`；两个 goroutine 同时进入激活路径
  - reach：repo
  - probe：`internal/core/dag_schedule_test.go`、`internal/core/dag_schedule.go`
  - assert：`started.length === 1 && result.success === 1 && result.rejected === 1 && statusOf(taskId) === "pending"`

- **AC-2.2** 连续两个周期扫描不会对已经在跑的票重复启动：第一个周期拉起后，第二个周期对同一票不产生第二次启动。

  - 验法：`go test ./internal/core -run TestReconcile_IdempotentAcrossTicks`
  - reach：repo
  - probe：`internal/core/reconcile_test.go`
  - assert：`started.length === 1 && ["pending", "running"].includes(statusOf(taskId))`

### UC-3 节点完成 = 任务终态 + 产物校验通过

- **角色**：需求图上等节点收工的人；执行完成判定的系统。
- **触发 / 前置**：某节点的 Task 进入终态（本仓 1 节点 = 1 Task）；节点声明了规划文档产物。
- **主流程**：1) 任务进入 completed；2) 取该节点声明的产物路径；3) 调校验器判定；4) 通过 → 节点完成、下游可推进、事件记录校验结论；5) 不通过 → 节点不算完成、下游不推进、事件记录逐条原因。
- **分支与异常**：任务 failed/cancelled → 节点不算完成（不进入产物校验）；任务 running/planned → 节点不算完成；节点未声明产物 → 按任务终态完成（见 UC-4）；校验器故障 → 放行完成并 warn（见 UC-4）。
- **对应诉求**：I-2（P2-8）。

- **AC-3.1** 任务 completed 且产物校验通过时，节点被判定为完成，其下游票可在同一流程内被推进。

  - 验法：`go test ./internal/core -run TestNodeCompletion_CompletedAndValidPasses`
  - reach：repo
  - probe：`internal/core/node_completion_test.go`
  - assert：`node.done === true && statusOf(downstreamId) === "pending"`

- **AC-3.2** 任务 completed 但产物校验不通过时，节点不算完成：不推进下游、完成结论为否，并留下含逐条违规的可查原因。

  - 验法：`go test ./internal/core -run TestNodeCompletion_InvalidArtifactBlocksNode`
  - reach：repo
  - probe：`internal/core/node_completion_test.go`
  - assert：`node.done === false && statusOf(downstreamId) === "planned" && node.violations.length >= 1`

- **AC-3.3** 任务未到终态（running / planned）时，即使产物文件当前能通过校验，节点也不算完成。

  - 验法：`go test ./internal/core -run TestNodeCompletion_NonTerminalNeverDone`
  - reach：repo
  - probe：`internal/core/node_completion_test.go`
  - assert：`running.done === false && planned.done === false`

### UC-4 校验器三态、可注入与无产物回归

- **角色**：接入 R2 校验器的调用方；在隔离环境验收的人；跑老需求/临时票的人。
- **触发 / 前置**：完成判定需要调用校验器；或节点根本没有声明产物；或校验器起不来。
- **主流程**：1) 调用方按「通过 / 不通过 / 故障」三态取结论；2) 只有「通过」让节点完成；3) 「不通过」阻止完成；4) 「故障」放行并 warn，与「不通过」严格区分；5) 无产物声明的节点直接按任务终态完成。
- **分支与异常**：校验器路径不存在 / 进程起不来 / 超时 / 输出非 JSON → 故障；命令可被隔离环境指向夹具脚本以造出「不通过」；默认命令指向 P1-4 的 `ac-gate.mjs --doc`。
- **对应诉求**：I-2（P2-8 的接口边界与故障口径）。

- **AC-4.1** 「不通过」与「故障」返回不同的值，并导致不同结果：故障时节点仍完成且留下 warn，不通过时节点不完成。

  - 验法：`go test ./internal/core -run TestDocValidator_ThreeStatesDiffer`
  - reach：repo
  - probe：`internal/core/doc_validate_test.go`
  - assert：`fail.kind !== fault.kind && fault.nodeDone === true && fault.warned === true && fail.nodeDone === false`

- **AC-4.2** 校验器命令可由运行期配置指向夹具脚本；隔离实例用「恒返回不通过」的夹具时，同一节点被判不通过并阻止完成。

  - 验法：`PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" node web/e2e/node-completion.mjs`
  - reach：repo
  - probe：`web/e2e/node-completion.mjs`、`web/e2e/fixtures/doc-validator-fail.mjs`
  - assert：`report.nodeDone === false && report.downstreamStarted === false && report.verdict === "fail"`

- **AC-4.3** 未配置校验器命令或命令不可执行时，返回「故障」而不是「不通过」：节点完成，并记录一条 warn。

  - 验法：`go test ./internal/core -run TestDocValidator_MissingCommandIsFaultNotFail`
  - reach：repo
  - probe：`internal/core/doc_validate_test.go`
  - assert：`res.kind === "fault" && node.done === true && events.some(e => e.level === "warn") && !events.some(e => e.text.includes("校验不通过"))`

- **AC-4.4** 节点没有声明任何规划文档产物（老需求 / 临时票 / 代码类节点）时，完成判据不调用校验器，节点按任务终态正常完成。

  - 验法：`go test ./internal/core -run TestNodeCompletion_NoArtifactStaysComplete`
  - reach：repo
  - probe：`internal/core/node_completion_test.go`
  - assert：`node.done === true && statusOf(downstreamId) === "pending" && validator.calls === 0`

- **AC-4.5** 生产代码里调用/解析该校验器的位置只有一处适配层，完成判定不直接拼命令行、不直接解析其 JSON。

  - 验法：`grep -rn "ac-gate\|doc-structure" --include=*.go internal/ cmd/` 与调用点源码检查
  - reach：repo
  - probe：`internal/core/doc_validate.go`
  - assert：`hits.every(h => h.file === "internal/core/doc_validate.go") && completionHits.length === 0`

> 追溯：UC-1/UC-2 接 I-1；UC-3/UC-4 接 I-2。AC-4.4 是第 1 章 §7「代码/测试节点沿用任务终态」与「不改老数据」的回归锚点。

## 3. 追溯矩阵

| 诉求 | UserCase | AC |
|---|---|---|
| I-1 周期补拉（P2-7） | UC-1 | AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5 |
| I-1 并发唯一激活（AC-R3.2） | UC-2 | AC-2.1、AC-2.2 |
| I-2 节点完成叠加产物校验（P2-8） | UC-3 | AC-3.1、AC-3.2、AC-3.3 |
| I-2 接口三态 / 故障放行 / 无产物回归 | UC-4 | AC-4.1、AC-4.2、AC-4.3、AC-4.4、AC-4.5 |

**与需求方给定 AC 的对应**：

| 给定项 | 本章落点 |
|---|---|
| AC-R3.1 60 秒内自动拉起 | AC-1.1（周期 30s + 阈值 30s，一次周期内生效） |
| AC-R3.2 并发只有一个成功、无重复 start | AC-2.1、AC-2.2 |
| AC-R3.3 票终态但校验不通过 → 节点不算完成 | AC-3.2（另由 AC-3.3 补「未终态也不算」） |
| AC-R3.4 校验通过正常完成、DAG 行为不变 | AC-3.1、AC-1.x 与 AC-4.4 的回归面 |
| 必须项 1 三态区分 | AC-4.1（配合 AC-3.2、AC-3.3 的节点结果） |
| 必须项 2 命令可注入 | AC-4.2（单测面对应 AC-4.1） |
| 必须项 3 按状态扫 + 不重复 start | AC-1.5、AC-2.1、AC-2.2 |
| 必须项 4 终态且校验通过 | AC-3.1、AC-3.2、AC-3.3 |
| 必须项 5 无文档节点不被卡死 | AC-4.4 |

## 4. 口径与约束

| 项 | 口径 |
|---|---|
| 数据口径：就绪 | `DependsOn` 全部 completed（`DepsSatisfied`）；空依赖视作恒就绪 |
| 数据口径：等待时长 | 从「所有依赖 `FinishedAt` 的最大值」起算；缺失时回落票的 `UpdatedAt`（U-3 默认） |
| 数据口径：节点完成 | `Task.Status == completed` **且**（无产物声明 **或** 校验通过）；failed/cancelled 一律不算 |
| 数据口径：节点与票 | 本仓 1 节点 = 1 Task（`plan_materialize`）；「节点所有票终态」按该 Task 终态判定 |
| 数据口径：产物声明 | 取节点验法/节点票涉及面里声明的文档路径；未声明 = 无产物（AC-4.4） |
| 权限 | 不涉及鉴权改动；补拉是系统行为，不新增用户入口，不绕过审批 |
| 兼容 | 老需求、临时票、无 `NodeID` 的票、无 pinned plan 的需求都必须保持现状行为；不迁移数据 |
| 容量 | 周期 30s、只扫 active 且有 pinned plan 的需求；空转不得刷屏（同因同票只在首次/变化时 Info） |
| 可观测 | 补拉、校验不通过、校验器故障三类结论都要能在任务/需求事件里查到，且可区分 |
| 故障口径 | 校验器故障 = fail-open + warn；**不得**等价于「不通过」，也不得阻塞节点 |

## 5. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| R-U1 | 周期任务在进程内由谁持有（server 启动编排） | 与现有后台循环同层，单实例持有；第 3 章定 | 若多实例部署，需选主或幂等锁（当前单实例不涉及） |
| R-U2 | 「就绪超阈值」是否要持久化 `ready_at` | 不新增字段，按依赖 `FinishedAt` 推算 | 若老数据缺失导致误判，第 3 章改持久化并补迁移 |
| R-U3 | 节点「不算完成」在接口里的字段形态 | 后端结论 + 需求事件，前端沿用现有票状态（不新增状态枚举） | 若产品要求在票卡片单独显示「产物不合格」，需扩前端契约（退回本章加 UC/AC） |
| R-U4 | 补拉事件是否进入需求时间线 | 进需求事件（与「按 tasks.md 生成节点」同级） | 若担心噪音，改为仅任务事件 |
| R-U5 | 无产物声明时是否记一条「未校验」提示 | 不记（避免每个代码节点刷一条）；只在有产物但校验故障时记 warn | 若要求「无产物也必须声明」，改为拆票闸门拦截（属 R2 口径） |

> 以上为「默认值 + 标注待确认」。第 3 章不得改本章 AC；若发现本章 AC 不可验证，退回本章重写。
