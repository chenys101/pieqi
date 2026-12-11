# 报告 · R3 八条未覆盖 AC 补验收（gap8）

需求 id `baf501b9-579f-4276-b95e-cac74b1f773c`

> 仓库：`d:/code/go/pieqi` · 分支 `main`
> 范围：只验证、只记录；未改 `internal/` 下任何既有实现，未 push / 未 reset / 未重启服务。
> 覆盖：AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-3.1、AC-3.3、AC-4.1、AC-4.5。

## 1. 现有测试覆盖摸底

命令：

```
go test ./internal/core -run 'TestReconcile|TestNodeCompletion|TestDocVerdict|TestStage|TestAdvance' -v
```

退出码：`0`。实际命中的测试函数（13 个）：

| 测试函数 | 覆盖的 AC |
|---|---|
| `TestNodeCompletion_CompletedAndValidPasses` | AC-3.1 |
| `TestNodeCompletion_InvalidArtifactBlocksNode` | AC-3.2 |
| `TestNodeCompletion_NonTerminalNeverDone` | AC-3.3 |
| `TestNodeCompletion_NoArtifactStaysComplete` | AC-4.4 |
| `TestNodeCompletion_FaultStillDoneWithWarn` | AC-4.1 / AC-4.3 |
| `TestNodeCompletion_UnresolvedPathIsFault` | 补充（unresolved_path） |
| `TestReconcile_StartsStarvedPlanned` | AC-1.1 |
| `TestReconcile_SkipsBelowThreshold` | AC-1.2 |
| `TestReconcile_IgnoresUnsatisfiedDeps` | AC-1.3 |
| `TestReconcile_ParallelCapKeepsPlanned` | AC-1.4 |
| `TestReconcile_NoEventHistoryStillStarts` | AC-1.5 |
| `TestReconcile_IdempotentAcrossTicks` | AC-2.2 |
| `TestReconcile_SkipsUnpinnedRequirement` | 补充（unpinned 排除） |

说明：题面给的 `-run` 模式中 `TestDocVerdict` **不会**命中 AC-4.1 的用例 `TestDocValidator_ThreeStatesDiffer`（`TestDocVerdict` 与 `TestDocValidator` 前缀不同）；`TestStage` / `TestAdvance` 也未命中任何函数。AC-4.1 已单独补跑，见第 2 节。

## 2. 逐 AC 证据

| AC | 结论 | 命令 | 退出码 | 关键断言 |
|---|---|---|---|---|
| AC-1.2 | PASS | `go test ./internal/core -run '^TestReconcile_SkipsBelowThreshold$' -count=1` | 0 | 假时钟推进到阈值减 1 秒（29s < 30s）：`started.length == 0` 且 `status == planned` |
| AC-1.3 | PASS | `go test ./internal/core -run '^TestReconcile_IgnoresUnsatisfiedDeps$' -count=1` | 0 | 前置为 `running`、候选已等 10 分钟：`started.length == 0` 且 `status == planned` |
| AC-1.4 | PASS | `go test ./internal/core -run '^TestReconcile_ParallelCapKeepsPlanned$' -count=1` | 0 | 一张 `running` 实现类票占满 `maxImpl=1`：`started.length == 0`、`status == planned`、`task.Error == ""`；需求事件含 `implement parallel cap` |
| AC-1.5 | PASS | `go test ./internal/core -run '^TestReconcile_NoEventHistoryStillStarts$' -count=1` | 0 | 夹具 `task.Events.length == 0`；补拉后 `started` 含候选，且任务事件仍为 0（补拉事件写需求级） |
| AC-3.1 | PASS | `go test ./internal/core -run '^TestNodeCompletion_CompletedAndValidPasses$' -count=1` | 0 | `ArtifactCheck.Kind == pass`、`NodeDone == true`；`scheduleReadyDependents` 后下游 `status == pending`，`started == [N2]` |
| AC-3.3 | PASS | `go test ./internal/core -run '^TestNodeCompletion_NonTerminalNeverDone$' -count=1` | 0 | 对 `running/planned/pending/waiting` + `ArtifactCheck=pass`：`NodeDone == false`（未到终态即使产物当前可通过也不算完成） |
| AC-4.1 | PASS | `go test ./internal/core -run '^TestDocValidator_ThreeStatesDiffer$' -count=1`（另跑真实完成路径：`-run '^(TestNodeDone\|TestNodeCompletion_FaultStillDoneWithWarn\|TestNodeCompletion_InvalidArtifactBlocksNode)$' -count=1`） | 0（三条命令均 0） | pass/fail/fault 三态取值互异；fault → `testNodeDone == true` 且 `testWarned == true`；fail → `testNodeDone == false`。真实 `NodeDone` 路径另由 `TestNodeDone`（`completed_fault→true`、`completed_fail→false`）与 `TestNodeCompletion_FaultStillDoneWithWarn`（fault 留 warn）复核 |
| AC-4.5 | FAIL | `grep -rn "ac-gate\|doc-structure" --include=*.go internal/ cmd/`（并检查完成判定文件：`grep -n "ac-gate\|doc-structure\|exec.Command\|json.Unmarshal" internal/core/node_completion.go`） | 0（grep 命中 8 行 / 4 文件）；完成判定文件 grep 退出 1（0 命中） | `hits.every(h => h.file === "internal/core/doc_validate.go")` **不成立**：命中跨 4 个文件（`doc_validate.go`、`doc_gate.go`、`ac_gate_test.go`、`plan_stage_test.go`）。`completionHits.length == 0` 成立：`node_completion.go` 无命令行拼接、无 JSON 解析，仅经 `docValidatorFor(...).Validate(...)` 委托适配层 |

总评：FAIL

> 说明：上表 AC-4.5 的 FAIL 是「字面 grep 断言不成立」，不是「未验」。其余 7 条均有可复核的测试证据并通过。

## 3. AC-4.5 详细取证（为何判 FAIL）

### 3.1 字面 grep（原始输出）

```
$ grep -rn "ac-gate\|doc-structure" --include=*.go internal/ cmd/
internal/core/ac_gate_test.go:299:	script, err := filepath.Abs(filepath.Join("..", "..", "web", "scripts", "ac-gate.mjs"))
internal/core/doc_gate.go:17:// 章节推进的结构校验（ac-gate.mjs --doc）。
internal/core/doc_gate.go:34:// docGateReport 是 ac-gate.mjs --doc --json 的完整输出（只含结构条目，没有四键）。
internal/core/doc_gate.go:75:// runDocValidator 执行 `node web/scripts/ac-gate.mjs --doc <docPath> --json`。
internal/core/doc_validate.go:49:	acGateScriptPath = "web/scripts/ac-gate.mjs"
internal/core/plan_stage_test.go:226:// 「runDocValidator 的参数与 JSON 形状确实对得上 ac-gate.mjs --doc」。
internal/core/plan_stage_test.go:237:	if st, err := os.Stat(filepath.Join(root, "web", "scripts", "ac-gate.mjs")); err != nil || st.IsDir() {
internal/core/plan_stage_test.go:238:		t.Skip("web/scripts/ac-gate.mjs not found")
```

退出码：`0`（命中 8 行，分布在 4 个文件）。只保留生产代码（`grep -v '_test.go'`）后仍有 2 个文件：

```
internal/core/doc_gate.go:17 / :34 / :75   （注释行）
internal/core/doc_validate.go:49            （唯一字符串常量定义）
```

所以 `hits.every(h => h.file === "internal/core/doc_validate.go")` 在 main 上为 **false**。

### 3.2 关键事实：`doc_gate.go` 是同一脚本 `--doc` 的第二处生产适配器

`internal/core/doc_gate.go`（plan-stage 特性，commit `f1ab142`，早于 TK-01 的 `9812e29`）不仅注释里出现 `ac-gate.mjs`，其代码本身就是一处「调用 + 解析」：

- `internal/core/doc_gate.go:109`：`exec.CommandContext(cctx, node, script, "--doc", docPath, "--json")`
- `internal/core/doc_gate.go:120`：`json.Unmarshal(out, &rep)`
- 生产调用点：`internal/core/plan_stage.go:175` → `planStageRunValidator(...)`，而 `planStageRunValidator` 默认就是 `runDocValidator`（`doc_gate.go:73`）。

也就是说，main 上对 `ac-gate.mjs --doc` 做命令行拼装与 JSON 解析的生产适配层至少有 **两处**：`doc_validate.go`（R3 三态、fail-open）与 `doc_gate.go`（plan-stage 结构校验、fail-closed）。AC-4.5 的「只有一处适配层」在 main 上不成立。

### 3.3 完成判定侧是干净的

```
$ grep -n "ac-gate\|doc-structure\|exec.Command\|json.Unmarshal" internal/core/node_completion.go
（无输出）
退出码：1（0 命中）
```

`node_completion.go` 只调用 `docValidatorFor(...).Validate(...)`（`node_completion.go:160`），不自己拼命令行、不解析 JSON；生产完成流程 `task_runner.go:2310 → 2328 → 2350` 也是「先 `evaluateNodeArtifact`，再 `scheduleReadyDependents`，并以 `NodeDone` 兜底」。因此 AC-4.5 的后半句成立，FAIL 仅由前半句「唯一适配层」的字面断言导致。

### 3.4 口径提示（供需求方决定是否改 AC）

- 若把「该校验器」严格理解为 R3 的三态接口（`DocVerdict`），则三态适配层确实只有 `doc_validate.go` 一处；`doc_gate.go` 是另一套 `docGateReport`/fail-closed 策略，只是共用同一个脚本与 `acGateScriptPath` 常量。
- 若按 AC 原文与验法命令（repo 全域 grep + `hits.every`）理解，则 main 上不成立，故本报告判 **FAIL**。
- 该冲突来自两个特性在 main 合流（plan-stage 的 `doc_gate.go` 早于 R3 落地），不是 R3 完成判定路径自身拼了命令行。

## 4. 已知限制

- AC-4.1 的题面验法 `TestDocValidator_ThreeStatesDiffer` 内部用的是单测本地模拟函数 `testNodeDone` / `testWarned`（`doc_validate_test.go:21-27`），不是生产 `NodeDone`；因此本报告额外跑了 `TestNodeDone`、`TestNodeCompletion_FaultStillDoneWithWarn`、`TestNodeCompletion_InvalidArtifactBlocksNode` 三条真实路径用例，均为 EXIT=0。
- 本次未跑 `go test -race`（本机无 cgo 编译器）；所验 8 条 AC 均不依赖 race 检测。
- 未改产品代码；本报告是唯一新增文件。
