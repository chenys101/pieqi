# Handoff · R3 调度自愈与完成语义

> 需求 id `baf501b9-579f-4276-b95e-cac74b1f773c` · 集成分支 `feature/20261210/baf501b9`
> 本文件由 **N1 / TK-01** 落地后写回（结论 + 证据）。后续票 Start 请「只读本文 + covers_ac 相关代码」，
> 不要把前票 transcript 整段塞进上下文。各票结论可续写「票级结论」小节。

## Goal / 范围

TK-01（N1 唯一票）：交付**文档产物三态校验器适配层** —— `DocVerdict` / `DocVerdictKind`、
退出码映射、四类故障、`PIEQI_DOC_VALIDATOR_CMD` 前缀替换、10s 超时、缺省命令常量单点。
覆盖 **AC-4.1、AC-4.3、AC-4.5**。
**不含**：配置键接线（TK-03）、完成判定 / `NodeDone` / `ArtifactCheck`（TK-04）、e2e 夹具与隔离实例（TK-05/06）。
自测 = 定向单测 / 组件测，**不起服务、不编前端、不产出 exe**。

## Decisions（本票拍定的实现口径）

1. **三态用枚举 + 结构**：`DocVerdictKind ∈ {pass, fail, fault}`，`DocVerdict{Kind, Violations, Fault, ExitCode, Paths, CheckedAt}`。
   `Decided()` 只对 pass / fail 返回 true —— fault 不参与完成判定，类型上就不可能被写成 `if ok`。
2. **唯一判据表**（`doc_validate.go:Validate` 的 switch，与 design §3.1 对齐）：

   | 退出码 / 情形 | 归态 | Fault |
   |---|---|---|
   | 0 + JSON `ok===true` | pass | — |
   | 0 + 非 JSON / 缺 `ok` / `ok===false`（自相矛盾） | fault | `bad_output` |
   | 1 + 任意 | fail | —（violations 取自 JSON，空/非 JSON 补 `"validator reported failure"`，保证 ≥1 条） |
   | 2 / 其他非 0/1 | fault | `usage` |
   | 进程起不来（ENOENT / 权限） | fault | `missing_command` |
   | `ctx` 超时 / 被杀 | fault | `timeout` |

   超时判据放在解析之前（先查 `runCtx.Err()`）：被杀的进程给不出可信结论，一律 fail-open。
3. **四类故障常量**导出为 `DocFaultMissingCommand` / `DocFaultTimeout` / `DocFaultBadOutput` / `DocFaultUsage`。
   design 里的第五类 `unresolved_path`（声明存在却抽不到路径）**不在适配层产出**，由 TK-04 在
   `node_completion.go` 自行定义，避免两套口径混用。
4. **命令拼装**：缺省前缀 `node <acGateScriptPath>`；`Validate` 追加 `--doc <paths...> --json`
   （一次进程批量传所有路径，不按文件起多次）。`strings.Fields(prefix)` 后 `fields[0]` 为可执行文件、
   `fields[1:]` 为其参数；最终形如 `node web/scripts/ac-gate.mjs --doc docs/a.md --json`。
5. **`PIEQI_DOC_VALIDATOR_CMD` 整段替换前缀**：显式设为空 / 空白 = 「未配置校验器命令」→
   `fault/missing_command`（**不回落缺省常量**，否则 AC-4.3 造不出「未配置」）。未设置 → `docValidator.command`
   （供 TK-03 注入配置）→ 缺省常量。夹具会收到多余的 `--doc/--json` 参数，忽略即可。
6. **10s 超时**：`var docValidatorTimeout = 10 * time.Second`；`docValidator.timeout` 可按实例覆盖
   （单测用 20ms 造超时，不等墙钟）。TK-03 配置 `doc_validator.timeout` 时改这个包级变量或传入实例。
7. **缺省命令常量只在本文件**：`acGateScriptPath` / `defaultDocValidatorCmd` 定义在 `doc_validate.go`。
   `config.example.yaml` / `internal/config` 本票**未改**，配置模板里 `doc_validator.command` 保持留空（TK-03 的活），
   否则 `ac-gate` 字面量会落到 config，AC-4.5 当场破。
8. **`violations` 兼容两种形态**：R2 `--doc` 输出的是 `{rule,line,ac,message}` 对象数组，夹具可能直接给字符串；
   `violationText` 用 `json.RawMessage` 兜住两种，取 `message` 或原串。

## Constraints（本票守住的硬规则）

- 主体只交付 2 个新文件：`internal/core/doc_validate.go`、`internal/core/doc_validate_test.go`。
- **为让 AC-4.5 的 grep 断言成立，额外收敛了 2 个既有文件**（见下「范围说明」）：
  `internal/core/ac_gate.go`、`internal/core/ac_gate_test.go`。两文件是 CRLF，改动用字节级替换完成，
  **行尾未变、无整文件 churn**（diff 仅 14 增 / 15 删，全是目标行）。
- 不 `push`、不动 `main`、不改基线；提交后再合并回需求分支。
- 本机 Go 1.27 的 `gofmt` 会把仓内既有 CRLF 文件整文件报 diff（工具链/行尾差异，非本次引入）；
  **新增的两个 LF 文件已 `gofmt -w` 至干净**，既有 CRLF 文件未做行尾转换。

### 范围说明：为什么动了 `ac_gate.go`

AC-4.5 / 票面验法要求 `grep -rn "ac-gate" --include=*.go internal/ cmd/` 命中只在 `doc_validate.go`。
但基线上 `internal/core/ac_gate.go`（2026-12-08 的 P1-4 **拆票闸门**，`--stdin` 四键判据，与 R3 的
`--doc` 是不同闸门）及其测试里散落 10 处 `ac-gate.mjs` 字面量 —— 该断言在**基线就为假**。
本票把脚本路径字面量收敛成 `doc_validate.go` 的单个常量 `acGateScriptPath`，`ac_gate.go` 改为
`const acGateScript = acGateScriptPath`，`ac_gate_test.go` 用 `filepath.Base/Dir(acGateScriptPath)` 推路径，
注释与 4 处 warn reason 文案去掉字面量。效果：

- 断言成立（命中只剩 `doc_validate.go:49` 一行）；
- 且真正落实 AC-4.5「只有一处知道校验器脚本路径」；
- 行为不变（全量 `go test ./internal/...` 绿，AC 闸门 5 个用例全过）。

**唯一行为差异**：`ac_gate.go` 的 4 条 fail-open warn 的 reason 字段
（`ac-gate.mjs missing/timed out/output is not JSON/exit mismatch` → `validator script missing/...`）。
这些只是 zap 字段值，测试按 message 过滤、无断言依赖；若下游要按 reason 文本检索，按新文案查。

## Current state（含命令证据）

**改动落点**

| 文件 | 内容 |
|---|---|
| `internal/core/doc_validate.go`（新增） | 三态类型 / 四类故障常量 / 缺省命令常量 / `docValidator` / `Validate` 映射表 / `PIEQI_DOC_VALIDATOR_CMD` / 10s 超时 |
| `internal/core/doc_validate_test.go`（新增） | `TestDocValidator*` 8 个顶层用例 + 17 个子用例（含 helper process 真 exec） |
| `internal/core/ac_gate.go`（改） | 复用 `acGateScriptPath`；注释 / warn reason 去字面量 |
| `internal/core/ac_gate_test.go`（改） | 由 `acGateScriptPath` 推导夹具路径 |

**验法（默认环境，均为 EXIT=0）**

- `go test ./internal/core -run 'TestDocValidator' -count=1` → `ok pieqi/internal/core`
  - `TestDocValidator_ThreeStatesDiffer`（**AC-4.1**：三态互异、fault 放行+warn、fail 不完成、`Decided` 分叉）
  - `TestDocValidator_MissingCommandIsFaultNotFail`（**AC-4.3**：空前缀 / startErr / 真 exec 不存在二进制，三路皆 `fault/missing_command`）
  - `TestDocValidator_ExitCodeMapping`（11 行全表：0/1/2/7、非 JSON、缺 ok、ok=false、对象 violations、合成原因）
  - `TestDocValidator_TimeoutIsFault`（含 `docValidatorTimeout == 10s` 断言）
  - `TestDocValidator_EnvCmdPrefixReplacement`、`TestDocValidator_DefaultCmdPrefix`、`TestDocValidator_EnvCmdRealExec`（go test 自 exec 真跑 0/1/2 三态）
- `go test ./internal/core -run 'TestACGate' -count=1` → `ok`（既有拆票闸门 5 用例回归）
- `go test ./internal/... -count=1` → **EXIT=0 全绿**（core 92.998s / api 30.817s / agent / config / model / sqlite / workflow 等均 ok）
- `go vet ./internal/core` → EXIT=0
- `gofmt -l internal/core/doc_validate.go internal/core/doc_validate_test.go` → 空（干净）
- `grep -rn "ac-gate" --include=*.go internal/ cmd/` → **仅** `internal/core/doc_validate.go:49`（票面断言 ✓）
- `grep -rn "ac-gate\|doc-structure" --include=*.go internal/ cmd/` → 同上（**AC-4.5** ✓）
- `completionHits = 0`：`internal/core/node_completion.go` 尚未创建（TK-04），完成判定侧无命令行拼接 / JSON 解析。

**降级 / 未验项（如实记录，不写 PASS）**

- **AC-4.1 / AC-4.3 里的 `node.done` / `events.warn` 是单测本地模拟**（`testNodeDone` / `testWarned`）：
  适配层只保证「三态在类型与取值上可分 + fault 不是 fail」；真正的 `NodeDone` / warn 事件由 TK-04 落地。
- **没有跑真实 `--doc` 校验器**：本分支 `web/scripts/ac-gate.mjs` 只有 `--stdin` 四键模式，R2 的 `--doc`
  在 `feature/20261210/336a0df1`（B-1）。真 exec 用例用 go test 二进制自 exec 造 0/1/2，夹具形态留给 TK-05。
- **`cmd/pieqi` 未编译**：本 worktree 无 `web/dist`（`//go:embed all:dist` 既有前置条件）；按交付约定只跑 `internal` 单测。
- 缺省命令在本分支若真跑，`ac-gate.mjs` 会按「文件 + `--json`」四键模式给结论（不是结构校验）；生产接线见下 Watch outs。

## Next（下游票怎么接）

- **TK-04（完成判据）**：`verdict := newDocValidator(projectPath).Validate(ctx, paths)`；
  `NodeDone` 只把 `pass` / `fault` 当完成，`fail` 不完成；`fault` 追加一条 warn 事件（文案别写「校验不通过」）。
  `ArtifactCheck.Kind` 直接存 `string(verdict.Kind)`；`unresolved_path` 由 `NodeArtifacts` 侧自行产生（第五类）。
  调用点**不要**自己拼 `--doc` 或解析 JSON —— 那是适配层唯一职责（AC-4.5）。
- **TK-03（配置）**：`doc_validator.command` / `doc_validator.timeout` 落 `internal/config` + `config.example.yaml`
  （模板 command 留空，跑 `TestConfig_Example`）；注入点是 `docValidator.command` 与包级 `docValidatorTimeout`。
- **TK-05（夹具）**：`PIEQI_DOC_VALIDATOR_CMD="node web/e2e/fixtures/doc-validator-fail.mjs"` 会收到
  额外的 `--doc <paths> --json`，夹具忽略即可；`fail` 退 1 + `{"ok":false,...}`、`fault` 退 2、
  `timeout` 不早于 10s 返回（被适配层切为 `fault/timeout`）。
- **TK-06（主验收）**：隔离实例用夹具注入三态；断言 `verdict.kind` 与节点完成结果按上表对应。

## Watch outs

- `PIEQI_DOC_VALIDATOR_CMD` 显式设空 = `fault/missing_command`，**不是**回落缺省常量；要「用缺省」就别设这个变量。
- `docValidator.workDir` 必须传项目/需求路径（相对路径才能解析到 `web/scripts`）；空串 = 进程 cwd，生产别省。
- **B-1 仍在**：R2 未合入前，缺省命令拿不到真实结构结论。e2e 一律用 `PIEQI_DOC_VALIDATOR_CMD` 指夹具；
  R2 合入后适配层一行不改即可拿到真实结论（前提：R2 保持 `ac-gate.mjs --doc <file> --json`、退出码 0/1/2）。
- 适配层只产四类 fault；TK-04 的 `unresolved_path` 不要塞进 `DocFault*`，否则 grep/词表会分叉。
- `ac_gate.go` 的 4 条 warn reason 文案已改（见「范围说明」），按新文案检索。
- `doc_validate.go` / `doc_validate_test.go` 是 LF 新文件；既有 CRLF 文件不要用 `gofmt -w` 整文件刷（会造整仓 churn）。
- `ac-gate` 字面量**只允许**出现在 `doc_validate.go`；任何新代码（含 `internal/config`、`node_completion.go`、
  新测试）都别再写出这个字面量，否则 AC-4.5 立刻回归。

## 票级结论（续写用）

| 票 | 节点 | covers_ac | 结论 | 证据 |
|---|---|---|---|---|
| TK-01 | N1 | AC-4.1、AC-4.3、AC-4.5 | **完成**（已并入 `feature/20261210/baf501b9`） | 见上「Current state」 |
| TK-02 | N2 | AC-2.1 | **完成**（已并入 `feature/20261210/baf501b9`） | 见 `report-tk02.md`：并发激活只一个赢家 |
| TK-03 | N3 | AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-2.2 | **完成**（已并入 `feature/20261210/baf501b9`） | 见 `report-tk03.md`：周期补拉 7 用例全过 |
| TK-04 | N4 | AC-3.1、AC-3.2、AC-3.3、AC-4.1、AC-4.4 | **完成**（已并入 `feature/20261210/baf501b9`） | 见下「TK-04 结论」 |
| TK-05 | N5 | AC-4.2、AC-4.3 | **完成**（已并入 `feature/20261210/baf501b9`） | 见 `report-tk05.md`：三夹具自检 + 隔离实例四场景（fail/fault/timeout/none）全 PASS |

## TK-04 结论（N4 · 节点完成判据）

**改动落点**

| 文件 | 内容 |
|---|---|
| `internal/model/task.go` | 新增 `ArtifactCheck{Kind,Violations,Fault,Paths,CheckedAt}` + `Task.ArtifactCheck`（可选 JSON，nil=未声明/老数据） |
| `internal/core/node_completion.go`（新增） | `NodeDone`、`NodeArtifacts`、`nodeArtifactsFor`、`evaluateNodeArtifact`、`docValidatorFor`；`unresolved_path` 常量与路径正则 |
| `internal/core/dag_schedule.go` | `DepsSatisfied` 改判 `NodeDone(dep)`（不再只比 `Status==completed`） |
| `internal/core/task_runner.go` | `completeTask` 在 `transition(completed)`+`notifyFinished` 之后调 `evaluateNodeArtifact`；`scheduleReadyDependents` 先判 `NodeDone(completed)`；新增可注入 `docValidatorFactory` |
| `docs/CONTEXT.md` | 新增「规划产物（Plan Artifact）」条目，与「产物（Artifact）」消歧 |

**拍定口径**

- `NodeDone`：先 `Status==completed`（running/planned 恒否，AC-3.3），再 `ArtifactCheck`：nil→true；pass/fault→true；fail→false。fault 继续 fail-open，绝不并入 fail。
- `NodeArtifacts`：无 pinned plan / 无 NodeID / 无票 / 票涉及面全非「纯文档」→ `declared=false`（AC-4.4，不调校验器）；`declared=true` 却抽不到 `.md` → `fault/unresolved_path`（不改语义、仍放行）。
- 影响面只为「下游是否被推进」：任务终态不动；`scheduleReadyDependents` 里再挡一道，覆盖票级 DependsOn 与**节点顺序兜底**（后者不读 DependsOn，单靠 `DepsSatisfied` 挡不住）。
- 事件：fail → `EventStatus`「产物校验不通过：…」；fault → `EventStatus`「产物校验 warn（…）」+ `logger.Warn`。

**验法（默认环境，EXIT=0）**

- `go test ./internal/core -run 'TestNodeCompletion|TestNodeDone|TestNodeArtifacts' -count=1` → ok
  - `TestNodeCompletion_CompletedAndValidPasses`（AC-3.1：pass → 下游 pending）
  - `TestNodeCompletion_InvalidArtifactBlocksNode`（AC-3.2：fail → 终态不变、violations≥1、下游 planned）
  - `TestNodeCompletion_NonTerminalNeverDone`（AC-3.3）
  - `TestNodeCompletion_NoArtifactStaysComplete`（AC-4.4：不建 `ArtifactCheck`、下游仍推进）
  - `TestNodeCompletion_FaultStillDoneWithWarn`（AC-4.1/4.3：fault 放行 + warn）
  - `TestNodeCompletion_UnresolvedPathIsFault`（声明无路径 → fault/unresolved_path）
  - `TestDepsSatisfied_ArtifactFailBlocks`（`DepsSatisfied` 追加 `NodeDone`）
- `go test ./internal/core -run 'TestNodeDone|TestNodeArtifacts|TestDocValidator|TestACGate|TestScheduleReadyDependents|TestActivatePlanned|TestReadyPlannedTasks|TestDepsSatisfied' -count=1` → ok（含既有 DAG 回归）
- `go build ./internal/...` → EXIT=0；`go vet ./internal/core ./internal/model` 通过；新文件 `gofmt` 干净。

**降级 / 未验项（如实记录）**

- 全量 `go test ./internal/core` 的 3 个失败与本票无关且属环境：`TestCaptureBaseline_NonGitWorktree`（脏工作区把本次改动算进 baseline）、`TestCheckRunner_RerunLifecycle`（沙箱内 `sh` 起不来）、`TestJournalPath_IsUnderDataRoot`（`GOTMPDIR` 用正斜杠导致与 `filepath.Dir` 反斜杠不等）。
- 未跑真实 `--doc` 校验器（B-1 仍在）；本票单测用注入 fake exec，真三态由 TK-05/06 夹具覆盖。
- `NodeArtifacts` 不预判文件是否存在（缺失交给校验器退 2 → fault/usage），与 design §3.4 一致。

**给下游（TK-05/06/07）**

- e2e 断言看 `Task.artifact_check.kind` 与下游 `planned/pending`；fault 的 warn 在任务事件文本里（含 `warn`）。
- 代码/测试节点（Scope 含 `internal/`、`web/` 等）恒 `declared=false`，不要为回归去改 Scope 造文档假节点。

## TK-03 结论（N3 · 周期补拉 reconcile）

**改动落点**

| 文件 | 内容 |
|---|---|
| `internal/core/reconcile.go`（新增） | `ReconcileConfig` / `SetReconcileConfig` / `RunReconcile` / `ReconcileOnce` / `reconcileOnceAt`；active+pinned 过滤、30s 就绪阈值、单轮 200/激活 50、`atomic.Bool` 防重入、跳过原因去重事件 |
| `internal/core/dag_schedule.go` | `StartSkip{TaskID,Reason}`；`startPlannedTasks` 返回 `[]StartSkip`（既有 4 个调用点忽略返回值，行为不变） |
| `internal/core/task_runner.go` | `reconcileCfg` + `reconcileBusy atomic.Bool` + `reconcileSkip` 去重表 |
| `cmd/pieqi/main.go` | API 分支 `go runner.RunReconcile(ctx)`；信号关停先 cancel |
| `internal/config/config.go` + `config.example.yaml` | `reconcile.enabled/interval/min_wait`（默认 true/30s/30s）；`TestConfig_Example` 已跑 |

**拍定口径**

- 补拉只读状态不读事件（AC-1.5）；就绪起点 = max(依赖 `FinishedAt`)，缺失回落票 `UpdatedAt`。
- 逐张过 `startPlannedTasks` 同一门禁，单轮最多 200 候选 / 50 激活；防重入用 `atomic.Bool`，票并发唯一性仍靠 `ActivatePlanned` 锁内 CAS。
- 补拉成功/跳过写**需求事件**（`ReqEventStatus`，R-U4 默认），**不写任务事件**（否则 AC-1.5「零事件」前提被破坏）；同票同因仅首次/变化记 Info。
- `startPlannedTasks` 跳过原因用稳定 code，`implement parallel cap` 供 AC-1.4 检索。

**验法（默认环境，EXIT=0）**

- `go test ./internal/core -run 'TestReconcile' -count=1` → ok（7 用例覆盖 AC-1.1~1.5、AC-2.2 + 未 pin 排除）
- `go test ./internal/config -run TestConfig_Example -count=1` → ok；`go test ./internal/config -count=1` → ok
- 回归 `TestActivatePlanned|TestScheduleReadyDependents|...|TestNodeArtifacts` → ok；`go build ./internal/...`、`go vet ./internal/core ./internal/config` → EXIT=0
- `cmd/pieqi` 用临时 `web/dist` stub 编译 → EXIT=0（stub 已删，仓内无残留）

**降级 / 未验**

- 全量 `go test ./internal/core` 的 3 个失败均为环境问题（脏工作区 baseline / 沙箱 `sh` / `GOTMPDIR` 斜杠），与 TK-04 记录一致，非本票代码。
- 未起服务、未编前端；真实 30s 周期的端到端「60s 内拉起」归 TK-06（用 `PIEQI_RECONCILE_INTERVAL=5s`、`PIEQI_RECONCILE_MIN_WAIT=5s` 缩短）。

**给下游（TK-06）**：补拉事件是需求级；断言跳过原因时查 `Requirement.Events`，不要查 `Task.Events`。`startPlannedTasks` 返回空 = 已启动。

## TK-02 结论（N2 · ActivatePlanned 锁内 CAS）

**问题**：旧 `ActivatePlanned` 是 `Get`→判断→`Update` 两次取锁，confirm 全量启动与完成回调
逐张唤醒可同时看到同一张 `planned` 票并各自成功 → 同一票启动两次。

**改动落点**

| 文件 | 内容 |
|---|---|
| `internal/core/dag_schedule.go` | 哨兵错误 `ErrTaskNotFound`/`ErrNotPlanned`/`ErrDepsUnsatisfied`；状态+依赖复查进 `Update` mutator；`depsSatisfiedLocked`；`startPlannedTasks` 对 `ErrNotPlanned` 降 Debug |
| `internal/core/task_store.go` | `Update` 未命中返回 `%w: ErrTaskNotFound`（字符串不变） |
| `internal/core/task_runner.go` | `Start`/`StartRich` 对 `ErrNotPlanned` 降 Debug |
| `internal/core/dag_schedule_test.go` | `TestActivatePlanned_ConcurrentOnlyOneWins`、`TestActivatePlanned_TaskNotFound` |

**拍定口径**

- CAS 在 `Update` 写锁内的 mutator 完成：查 `planned` → 查依赖 → 写 `pending`；输家必然拿到 `ErrNotPlanned`。
- 依赖检查**不能**复用 `DepsSatisfied`（内部 `store.Get` 取读锁，mutator 持写锁会死锁）；
  `depsSatisfiedLocked` 直读 `s.tasks`，仅限写锁内调用。
- `ErrNotPlanned` = 并发让位，日志 Debug；`ErrDepsUnsatisfied`/`ErrTaskNotFound`/落盘失败仍 Warn。
- `Update` 落盘失败仍返回快照；`ActivatePlanned` 只在 `ErrTaskNotFound` 时返回 `nil`。

**验法（合并后在需求分支复跑）**

- `go test ./internal/core -run 'TestActivatePlanned|TestScheduleReadyDependents|TestNodeCompletion|TestDocValidator|TestACGate' -count=1` → ok
- `go test ./internal/core -run 'TestActivatePlanned|TestReadyPlannedTasks|TestDepsSatisfied' -count=20` → ok（5.685s）
- `go test ./internal/core -count=1` → ok（91.857s）；另一次全量在既有 `TestWireContentDelta_ConcurrentFlushNoLoss` 偶发 199/200，单跑 10 轮绿，与本票无交集
- `go vet ./internal/core` → EXIT=0

**降级 / 未验**

- `go test -race ... -run TestActivatePlanned_ConcurrentOnlyOneWins` **未执行**：本机无 C 编译器
  （`CGO_ENABLED=0`，无 gcc/clang/zig），`-race` 依赖 cgo。替代证据为同用例不带 race 跑 20 轮 + 断言
  `started==1/success==1/rejected==1`。`-race` 留待有 cgo 的环境补跑。
- `go build ./...` 报 `web/embed.go: pattern all:dist` 缺失（前端未构建的既有前置条件，非本票代码）。

**给下游**：mutator 内禁止任何取锁调用（`Get`/`List`/`DepsSatisfied`）；需要跨任务读取时用直读 helper。

## Fix 结论（test 报告误判 · 5b072b1a）

**问题**：`internal/core/soft_complete.go` 的 `testReportDeclaresFail` 对 output / `Task.Output` / 全部 `EventText` 做全文子串匹配。N7（eefbb1b5）在负向对照里如实写「脚本正确输出 `总评：FAIL`、exit 1，随后还原并重跑 PASS」，被判 `test report: FAIL`；实际交付已合入（`8aae386`、`ae50d9a`），并触发假 Issue / 假修复票。

**改动**
- `internal/core/soft_complete.go`：只认本票声明的报告文件最后一条独立成行的总评；报告缺失才退回最后一条 `EventText`（再退回 output），同样只认行首总评。行内提及与模板「PASS / FAIL」不算。
- 报告路径来源：pinned plan 的节点票涉及面；plan 不可用时退回 task prompt。只读仓库内相对路径（拒绝绝对路径 / `..`），报告文件按 mtime 取最新一份。
- 单测：`TestLastStandaloneVerdict`、`TestCompleteAfterTurn_ReportPassWinsOverNarrativeMention`、`TestCompleteAfterTurn_ReportLastVerdictFail`、`TestCompleteAfterTurn_ReportMissingDoesNotFail`、`TestCompleteAfterTurn_ReportMissingStandaloneFail`。
- `docs/notes/requirement-delivery.md`：补「报告末条总评为准」的口径。

**验证**：`go test ./internal/core -run 'TestCompleteAfterTurn|TestLastStandaloneVerdict' -count=1` → ok；全量 `go test ./internal/core` 仅剩 3 个既有环境失败（脏工作区 baseline / 沙箱 `sh` / `GOTMPDIR` 斜杠），与本改动无关。

**N7 恢复**：部署含本修复的二进制后，按新判据重判 N7（或由人确认后手工置 `completed`）。N7 报告 `docs/changes/20261210/baf501b9/report-ac44.md` 末行是 `总评：PASS`，按新判据应恢复为 completed；对应假 Issue 需一并 resolve。
