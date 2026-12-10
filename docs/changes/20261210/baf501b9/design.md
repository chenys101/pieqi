# Design · R3 调度自愈与完成语义

> 章程 `ssdd-8` · 第 3 章（Design）· 需求 id `baf501b9-579f-4276-b95e-cac74b1f773c`
> 输入：`requirement.md`（4 UC / 15 AC，已定稿）；`intent.md`（§5.1 选定方案 2：接口注入）
> 落点：`docs/changes/20261210/baf501b9/design.md`
> 本章不改需求、不改 AC；发现需求问题退回第 2 章。规划期不写业务代码、不拆票。

## 1. 现状与约束

**现状（本会话核对）**

| 现状 | 位置 | 约束 |
|---|---|---|
| `startPlannedTasks` 是唯一门禁入口（缺 agent / 高风险 ≥2 / 实现类并行上限），被挡只打 Info 日志 | `internal/core/dag_schedule.go:83-148` | 补拉必须复用同一门禁，不得另写一套并行判定 |
| 唤醒只来自 `completeTask`（`scheduleReadyDependents`）与 `failTask`（全量 ready） | `internal/core/task_runner.go:2298`、`2397` | 主路径不改语义；补拉是新增的第二触发点 |
| `ActivatePlanned` 先 `Get` 判 planned，再 `Update` 写 pending；mutator 不复查状态 | `internal/core/dag_schedule.go:52-67`、`task_store.go:302-323` | 「CAS」必须落进 `Update` 的锁内，否则 AC-2.1 不成立 |
| `TaskStore.Update` 持 `s.mu.Lock` 执行 mutator；`DepsSatisfied` 内部调 `Get` 会取 `RLock` | `task_store.go:302`、`dag_schedule.go:18-32` | **不能在 mutator 里调 `DepsSatisfied`**（RWMutex 不可重入，会死锁） |
| `completeTask` 顺序：`transition(completed)` → `notifyFinished` → 关闭起草会话 → `OnTaskCompleted` → `syncPlanDocsAfterTurn` → `scheduleReadyDependents` | `internal/core/task_runner.go:2262-2299` | 新判据只能插在「已 completed」之后；不得改 `completeTask` 的进入条件 |
| 软完成的硬否决：不得用 plan 完成度当闸门、不得未弹卡自动 approve、不得把 choice 路径改成 failed | `docs/notes/approval-miss-and-soft-complete.md:97-102` | 本设计**不碰**这些判据；产物判据不改变任务终态 |
| 节点 = 1 Task；计划里的节点明细在 `NodeRevision`，票明细在 `PlanTicket.Scope` | `internal/core/plan_materialize.go:69-105`、`internal/model/plan.go:40-90` | 产物声明只能从 `Scope` 读，不从 Task 读（Task 不存节点票明细） |
| 已有唯一的「文档涉及面」判据 `looksLikeDocScope`（出现代码/配置路径就不算） | `internal/core/plan_from_tasks_doc.go:301-313` | 产物声明复用同一判据，不新造第二套 |
| 规划文档结构校验器（P1-4）不在本分支；R2 的 `--doc` 在 `feature/20261210/336a0df1` | `web/scripts/`（无 `doc-structure.mjs`） | 按 intent §5.1 方案 2：R3 定义三态接口，命令可注入 |
| `vm.ts` 的 `ticketState` 只按 `Task.Status` 推导，`completed` 即「完成」 | `web/src/features/autopilot/vm.ts:499-514` | 本轮不改前端契约；「节点不算完成」是后端判据 + 事件，不是新票状态 |

**硬约束**

- 15 条 AC 是本章唯一验收面；本章只给落点与验法，不改一条。
- 不新增 `TaskStatus`、不新增第二个调度服务、不引入新依赖（仍用 `os/exec` + node）。
- Windows 宿主：exec 走既有 `exechide`（不弹黑窗），超时用 `context.WithTimeout`。
- 所有路径用仓库相对形态；e2e 夹具按 AC-4.2 固定为 `web/e2e/fixtures/doc-validator-fail.mjs`。

## 2. 方案候选

### 2.1 决策一：三态怎么表达

| 候选 | 做法 | 代价 / 风险 | 结论 |
|---|---|---|---|
| A. `kind` 枚举 + verdict 结构（**选定**） | `DocVerdict{Kind, Violations, FaultReason, ExitCode, Paths}`，`Kind ∈ {pass, fail, fault}` | 多一个字段类型；调用方必须 `switch Kind`，不能写 `if ok` | **选** |
| B. `(ok bool, err error)` | 故障走 `err`，不通过走 `ok=false` | `err != nil` 时调用方极易 `return err` 或退化成「不通过」；AC-4.1 要求「不同返回值」在类型上就成立，B 靠约定不可靠 | 否（intent §5.1 已点名这条） |
| C. 三值字符串 | `"pass"/"fail"/"fault"` | 无编译期约束，拼写错误静默变成第四态 | 否 |

### 2.2 决策二：完成判据挂在哪

| 候选 | 做法 | 代价 / 风险 | 结论 |
|---|---|---|---|
| A. `transition` 之前拦（不合格则不 completed） | 校验先跑，失败就 `failTask` | 直接违反 AC-3.2「任务 completed 但校验不通过」；也把「产物不合格」混进 agent 失败语义，污染 error 归因 | 否 |
| B. `completeTask` 内、`transition(completed)` 之后落判定，再决定是否调度（**选定**） | 任务终态不变；判定写回 Task；`NodeDone` 决定下游 | 校验耗时（≤10s）落在轮末，延后调度与通知几十毫秒~数秒 | **选** |
| C. 独立 watcher 监听 `task_updated` 异步判定 | 解耦轮末 | 与 `scheduleReadyDependents` 竞态：判定未落盘时下游已被拉起，AC-3.2 必红；且故障重试/幂等都要另做 | 否 |

**与软完成教训的关系**：`completeTask` 的**进入条件**一个字不改（审批未决 / 悬挂 tool_use 仍走 `failTask`）；产物判据只在「已经合法 completed」之后追加一个维度，且**永远不会**把 completed 改成 failed。因此不存在「没弹卡被软完成」的新入口，也不存在「产物不合格被记成 agent 失败」的归因污染。

### 2.3 决策三：下游怎么被挡住

| 候选 | 做法 | 代价 / 风险 | 结论 |
|---|---|---|---|
| A. 只在 `completeTask` 里跳过 `scheduleReadyDependents` | 一行 if | 不足：`failTask` 全量 ready、`confirm/expand`、补拉都会经 `DepsSatisfied` 把下游拉起 | 否 |
| B. `DepsSatisfied` 追加「前置节点已完成」判定（**选定**） | 依赖 satisfied = `dep.completed && NodeDone(dep)` | 改了共享判据，必须保证无产物任务行为不变（AC-4.4 钉死） | **选** |
| C. 新造节点完成表 / 新状态机 | 独立持久实体 | 与「1 节点 = 1 Task」「不新增状态」冲突；迁移与 UI 面都扩大 | 否 |

### 2.4 决策四：补拉的触发形态

| 候选 | 做法 | 代价 / 风险 | 结论 |
|---|---|---|---|
| A. `TaskRunner` 内独立周期循环（**选定**） | `RunReconcile(ctx)` + `ReconcileOnce(ctx)`；main 启动，随进程退出 | 一个常驻 goroutine；单轮受上限约束 | **选** |
| B. 搭 agent reaper 的 ticker | 少一个 goroutine | 耦合两件无关的事，reaper 调参会影响调度；测试要拖 reaper | 否 |
| C. 完成时延迟重试定时器 | 每次被挡排一个 timer | 仍是边沿触发：进程重启/定时器丢失即回到饥饿；且没有「按状态扫」的证据（AC-1.5） | 否 |

## 3. 选定方案与理由

### 3.1 三态：类型与退出码映射（写死）

```go
type DocVerdictKind string

const (
	DocVerdictPass  DocVerdictKind = "pass"
	DocVerdictFail  DocVerdictKind = "fail"
	DocVerdictFault DocVerdictKind = "fault"
)

type DocVerdict struct {
	Kind       DocVerdictKind `json:"kind"`
	Violations []string       `json:"violations,omitempty"`   // 仅 fail：逐条原因，至少 1 条
	Fault      string         `json:"fault,omitempty"`        // 仅 fault：missing_command / timeout / bad_output / usage / unresolved_path
	ExitCode   int            `json:"exit_code,omitempty"`
	Paths      []string       `json:"paths,omitempty"`
	CheckedAt  time.Time      `json:"checked_at"`
}

func (v DocVerdict) Decided() bool { return v.Kind == DocVerdictPass || v.Kind == DocVerdictFail }
```

**退出码 / 输出 → 三态映射（唯一判据表）**

| 退出码 | 输出 | 归态 | Fault 原因 |
|---|---|---|---|
| 0 | JSON 且 `ok === true` | `pass` | — |
| 0 | 非 JSON / 解析失败 | `fault` | `bad_output`（退出码说通过、输出不给证据，不能当通过） |
| 1 | JSON 且 `ok === false` | `fail` | —（violations 取自 JSON；为空时补一条 `validator reported failure`） |
| 1 | 非 JSON | `fail` | —（退出码语义明确为「不合格」，补一条合成原因，保证 ≥1 条） |
| 2 | 任意 | `fault` | `usage`（用法错误 / 读不到输入，是环境问题不是文档结论） |
| 其他非 0 | 任意 | `fault` | `usage` |
| 进程起不来（ENOENT / 权限） | — | `fault` | `missing_command` |
| `ctx` 超时 / 被杀 | — | `fault` | `timeout` |
| 退出码 0 但 JSON 字段缺失（无 `ok`） | — | `fault` | `bad_output` |

**调用形态**：命令模板默认 `node web/scripts/ac-gate.mjs`，R3 追加 `--doc <path> --json`；工作目录取 `Requirement.ProjectPath`（相对路径才能解析到 `web/scripts`）。`PIEQI_DOC_VALIDATOR_CMD` **整段替换命令前缀**（`strings.Fields` 后拼接追加参数），供 AC-4.2 把前缀换成夹具脚本；未设置时用配置 `doc_validator.command`。单次超时默认 10s。

`doc_validator.command` 在配置模板里**留空**，缺省值只写在 `doc_validate.go` 一处常量 —— 否则 `ac-gate` 字面量会落到 `internal/config`，AC-4.5 的「命中只在适配层」当场破。配置为空即用常量。

**故障与不通过的分叉点只有一个**：`NodeDone()` 只把 `pass` 与 `fault` 当完成，`fail` 不当完成。任何新代码不得把 `fault` 归并进 `fail`。

### 3.2 补拉：周期、单轮上限、并发安全

**触发与参数**

| 项 | 取值 | 说明 |
|---|---|---|
| 周期 | 30s（`reconcile.interval`） | 满足 AC-1.1 的 60s 内 |
| 就绪阈值 | 30s（`reconcile.min_wait`） | 就绪时长 = `max(依赖.FinishedAt)`，缺失回落票 `UpdatedAt`（U-3） |
| 单轮候选上限 | 每需求 200 张（按就绪时长升序取前 200） | 防一次扫爆；扫不完下一轮继续 |
| 单轮激活上限 | 每需求 50 张，且实现类仍受 `maxImpl` 约束 | 老需求积压时不会一轮拉起几百张 |
| 防重入 | `atomic.Bool` CAS，单轮不并发 | **不保护票状态**，不是新锁；票状态只由 `ActivatePlanned` 的锁内 CAS 保护 |

**扫描判据（只读状态，不读事件）**

1. `RequirementStore.List()` 过滤 `Status == active` 且有 `PinnedRevision` 的需求；
2. `ReadyPlannedTasks(store, reqID)` 得到「依赖齐 + planned」；
3. 过滤 `now - readySince >= min_wait`，按 `readySince` 升序；
4. 排序后截断到 200；
5. 逐张过 `startPlannedTasks` 同一门禁；成功与否都记入本轮报告。

`ReconcileOnce(ctx)` 用 `time.Now()`；包内 `reconcileOnceAt(ctx, now)` 供测试注入假时钟（AC-1.1/1.2）。

**并发安全（不新造锁）**

| 场景 | 机制 |
|---|---|
| 补拉 vs 完成回调抢同一票 | 两者都经 `ActivatePlanned`：状态复查搬进 `Update` 的 mutator（`if t.Status != planned { return false }`），只有一方 `changed=true`；失败方拿 `ErrNotPlanned` |
| 依赖判定与状态写入 | 依赖检查在锁外（`Get` 快照），**不放进 mutator**（会重入 RWMutex 死锁）；依赖只向前流转，锁外判定最坏是「早一轮拉」而不是「错拉不满足的票」 |
| 补拉 vs 补拉 | `atomic.Bool` 防重入；即便两轮重叠，也由 `ActivatePlanned` 保证至多一次成功 |
| 补拉 vs `Start` 自带激活 | 补拉只调 `startPlannedTasks` → `startPlannedFn`/`Start`；`Start` 对已 pending 的票不再走 `ActivatePlanned`（其分支只在 `planned` 时执行），不产生第二次激活 |

`ActivatePlanned` 的错误分类：`ErrTaskNotFound` / `ErrNotPlanned` / `ErrDepsUnsatisfied`。调用方对 `ErrNotPlanned` 只记 Debug（幂等失败），其余 Warn。

**日志与事件**：`startPlannedTasks` 改为返回 `[]StartSkip{TaskID, Reason}`（现有三个调用点忽略返回值即可）。补拉对同一票同一 reason **只在首次或 reason 变化时**记一条 Info/事件；reason 文本保留 `implement parallel cap` 等既有 code，满足 AC-1.4 的可查性。

### 3.3 完成判据：挂点、数据结构、下游

**挂点**（`completeTask` 内，`transition(completed)` 之后）：

```
flushDelta → transition(completed) → notifyFinished
  → [新] evaluateNodeArtifact(updated)   // 只读产物、写 verdict，不改 Status
  → 关闭起草会话（原样）→ OnTaskCompleted（原样）→ syncPlanDocs（原样）
  → if NodeDone(updated) { scheduleReadyDependents(updated) }   // 不合格则不推进
```

- **不改** `completeTask` 的进入条件（`docs/notes/approval-miss-and-soft-complete.md` 三条硬否决原样有效）。
- **不把** completed 改 failed；产物不合格只影响 `NodeDone`。
- 校验只在「节点声明了规划产物」时执行（见 3.4）；否则 `ArtifactCheck=nil`，`NodeDone=true`。

**数据结构（加在 Task 上，随既有 payload 持久化，无需迁移）**

```go
// model.Task
ArtifactCheck *ArtifactCheck `json:"artifact_check,omitempty"`

type ArtifactCheck struct {
	Kind       string   `json:"kind"`        // pass / fail / fault（与 DocVerdict 同词表）
	Violations []string `json:"violations,omitempty"`
	Fault      string   `json:"fault,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}
```

```go
// internal/core/node_completion.go
func NodeDone(t *model.Task) bool {
	if t == nil || t.Status != model.TaskCompleted { return false }
	if t.ArtifactCheck == nil { return true }       // 未声明产物 / 老数据
	return t.ArtifactCheck.Kind == "pass" || t.ArtifactCheck.Kind == "fault"
}
```

**下游阻断**：`DepsSatisfied` 改为 `dep.Status == completed && NodeDone(dep)`。老任务 `ArtifactCheck=nil` → `NodeDone=true`，行为与今天一致（AC-4.4）。补拉另加一条：节点 `DependsOn` 为空但 pinned plan 有前驱节点时，前驱 `NodeDone` 才允许激活 —— 只作用于补拉新路径，不改主路径的顺序兜底。

**重复完成**：每次进入 completed 都重新判定并覆盖旧 verdict（续问可能改产物）；判定本身幂等、无副作用。

### 3.4 「节点是否声明了规划文档产物」的判据（可执行）

```go
// internal/core/node_completion.go
// declared: 节点任一票的 Scope 满足 looksLikeDocScope
// paths:    从这些 Scope 里抽出具体文档路径（含 "docs/" 且以 .md 结尾的 token）
func NodeArtifacts(rev *model.PlanRevision, nodeID string, store *TaskStore) (declared bool, paths []string, fault string)
```

判定顺序（全部可执行，无「看情况」）：

1. 取 `PinnedRevision(requirementID)`；无 pinned plan / 找不到该 `NodeID` → `declared=false`（不校验）。
2. `NodeRevision.Tickets` 为空 → `declared=false`（无 ticket 即无涉及面声明）。
3. 对每张票的 `Scope` 跑 `looksLikeDocScope`；**全部为 false** → `declared=false`。
4. 任一为 true → `declared=true`；再从所有 `Scope` 中用正则 `(?i)[\w./\\-]*docs/[\w./\\-]+\.md` 抽路径，去重、统一 `/`。
5. `declared=true` 但抽不到任何路径 → 判 `fault`（`unresolved_path`），fail-open + warn；**不静默跳过**（声明存在却无法定位，是配置缺陷，要看得见）。
6. 路径可以不存在：文件缺失由校验器退 2 → `fault/usage`，同样 fail-open。是否存在**不**由 R3 预判（避免与校验器两套存在性口径）。

### 3.5 模块与接线

| 新增/改动 | 内容 |
|---|---|
| 新增 `internal/core/doc_validate.go` | 三态类型、命令拼装、exec、退出码映射、`PIEQI_DOC_VALIDATOR_CMD` 覆盖（AC-4.5 要求唯一适配层） |
| 新增 `internal/core/reconcile.go` | `RunReconcile(ctx)`、`ReconcileOnce(ctx)`、`reconcileOnceAt`、候选筛选、单轮上限、跳过原因事件 |
| 新增 `internal/core/node_completion.go` | `NodeDone`、`NodeArtifacts`、`evaluateNodeArtifact` |
| 改 `internal/core/dag_schedule.go` | `ActivatePlanned` 锁内 CAS + 三个 sentinel error；`DepsSatisfied` 追加 `NodeDone`；`startPlannedTasks` 返回跳过原因 |
| 改 `internal/core/task_runner.go` | `completeTask` 插入判定与条件调度；`Start/StartRich` 对 `ErrNotPlanned` 降为 Debug |
| 改 `internal/model/task.go` | `ArtifactCheck` 字段（可选，向后兼容） |
| 改 `cmd/pieqi/main.go` | 启动 `go runner.RunReconcile(ctx)`，随关停 cancel |
| 改 `config.example.yaml` + `internal/config` | `reconcile.enabled/interval/min_wait`、`doc_validator.command/timeout`；跑 `TestConfig_Example` |
| 新增 `web/e2e/node-completion.mjs`、`web/e2e/fixtures/doc-validator-fail.mjs` | AC-4.2 的隔离验收（文件名按 AC 固定） |

**数据与迁移**：`ArtifactCheck` 是可选 JSON 字段，SQLite 存 Task payload，无需迁移；旧任务读出来为 nil，等价「无产物」。
**兼容**：reconcile 可关（`enabled=false`）；无产物节点路径完全不变；API 只多一个可选字段，前端不必改。
**回滚**：关配置 → 补拉停、产物判据仍只在文档节点生效；彻底回滚 = 回退本轮提交（无数据迁移残留）。

## 4. 每条 AC 的验法（15/15）

| AC | 落点 | 验法 / 观察点 | 缺口 |
|---|---|---|---|
| AC-1.1 | `reconcile.go:reconcileOnceAt` + `internal/core/reconcile_test.go` | `go test ./internal/core -run TestReconcile_StartsStarvedPlanned`；假时钟推过阈值，一次 `ReconcileOnce` 后票 pending、`started` 含该票 | 无 |
| AC-1.2 | `reconcile.go` 阈值过滤 | `-run TestReconcile_SkipsBelowThreshold`；阈值-1s 时 `started` 为空、状态 planned | 无 |
| AC-1.3 | `ReadyPlannedTasks` + 阈值前筛 | `-run TestReconcile_IgnoresUnsatisfiedDeps`；前置 running/planned 时不动 | 无 |
| AC-1.4 | `startPlannedTasks` 返回 `StartSkip` + 补拉事件 | `-run TestReconcile_ParallelCapKeepsPlanned`；`started` 空、状态 planned、Error 空、事件含 `implement parallel cap` | 无 |
| AC-1.5 | 扫描只读 `store.List`/`Get`，不读 Events | `-run TestReconcile_NoEventHistoryStillStarts`；`len(Events)==0` 仍被拉起 | 无 |
| AC-2.1 | `ActivatePlanned` 锁内 CAS + sentinel | `go test -race ./internal/core -run TestActivatePlanned_ConcurrentOnlyOneWins`；`started==1`、`success==1/rejected==1` | 无 |
| AC-2.2 | `atomic.Bool` 防重入 + CAS | `-run TestReconcile_IdempotentAcrossTicks`；两轮 tick 后 `started==1` | 无 |
| AC-3.1 | `evaluateNodeArtifact` + 条件调度 | `-run TestNodeCompletion_CompletedAndValidPasses`；`node.done` 真、下游 pending | 无 |
| AC-3.2 | verdict=fail → `NodeDone` false + 不调度 | `-run TestNodeCompletion_InvalidArtifactBlocksNode`；`done` 假、下游 planned、violations ≥1 | 无 |
| AC-3.3 | `NodeDone` 先判 Status | `-run TestNodeCompletion_NonTerminalNeverDone`；running/planned 均 false | 无 |
| AC-4.1 | `DocVerdict.Kind` + `NodeDone` | `-run TestDocValidator_ThreeStatesDiffer`；`fail.kind != fault.kind`、fault 完成且 warn、fail 不完成 | 无 |
| AC-4.2 | `PIEQI_DOC_VALIDATOR_CMD` + e2e 脚本/夹具 | `PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs" node web/e2e/node-completion.mjs`；报告 `nodeDone===false` | 无 |
| AC-4.3 | 命令缺失/不可执行 → `fault/missing_command` | `-run TestDocValidator_MissingCommandIsFaultNotFail`；kind fault、节点完成、事件 warn 且无「校验不通过」 | 无 |
| AC-4.4 | `NodeArtifacts` declared=false → 不调校验 | `-run TestNodeCompletion_NoArtifactStaysComplete`；完成、下游推进、`validator.calls===0` | 无 |
| AC-4.5 | 只有 `doc_validate.go` 碰命令行与 JSON 字段 | `grep -rn "ac-gate\|doc-structure" --include=*.go internal/ cmd/` + 完成判定文件无命令行拼接 | 无 |

**缺口清单：0 条。** 15 条 AC 全部有落点与可跑验法；AC-4.2 是唯一需要隔离实例的一条，夹具与命令已在 AC 内固定。

## 5. 架构影响

**调用链变化（只增不改语义）**

```
completeTask(completed)
  ├─ evaluateNodeArtifact ──► doc_validate (exec node, 10s)
  │     └─ verdict 写 Task.ArtifactCheck + 事件
  └─ NodeDone ? scheduleReadyDependents : 记原因
                    │
                    └─ DepsSatisfied 现在多问一句 NodeDone(dep)

每 30s: RunReconcile → ReconcileOnce → ReadyPlannedTasks + 阈值
        → startPlannedTasks（同一门禁）→ ActivatePlanned（锁内 CAS）
```

**接口面**：新增 Go 内部接口一个（校验器适配层，`func (v docValidator) Validate(ctx, paths []string) DocVerdict`，测试可替换）；命令边界仍是 `--doc` 子进程。Task JSON 增 `artifact_check`；无 HTTP 路由新增。

**风险与缓解**

| 风险 | 缓解 |
|---|---|
| 校验器调用阻塞轮末（最长 10s） | 只对文档节点调用；超时硬切为 fault；路径数一次批量传（一次进程），不按文件起多次 |
| `DepsSatisfied` 改动波及既有调度 | `ArtifactCheck=nil` 恒 done；AC-4.4 回归；全量 `go test ./internal/core` |
| 补拉把老需求积压一次拉起 | 每需求单轮 50 张 + 按就绪时间升序；门禁原样 |
| 周期刷日志 | 同票同因只在首次/变化记 Info；其余 Debug |
| R2 合入后接口不一致 | 只改 `doc_validate.go` 一处；三态契约不变 |

## 6. 明确不做

- 不新增 `TaskStatus`、不改 `vm.ts` 的 `ticketState`、不加「产物不合格」票状态。
- 不改 `completeTask` 的进入条件、不动 `clearStaleDecision`、不用产物校验替代审批/中断判定。
- 不给代码/测试节点造构建类产物判据；不自动重跑、不自动修文档。
- 不把 R2 分支合入；不实现 `--doc` 本身（那是 R2 的交付）。
- 不扫事件日志、不引入队列/外部调度器、不新增状态锁。
- 不做多实例选主（当前单实例；`atomic.Bool` 只防同进程重入）。
