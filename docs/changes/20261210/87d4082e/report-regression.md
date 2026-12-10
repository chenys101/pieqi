# TK-05 · N5 UC-4 快照回归报告（AC-4.1 / 4.2 / 4.3）

> 需求：`87d4082e-b338-413b-9e2a-a4131ecf4414` · R1 闸门口径一致：关单对称校验、testing 态、证据前置
> 合入目标分支：`feature/20261210/87d4082e`；本票 worktree 分支：`task/b6724505-742b-4865-8730-591f9f1aba2d`
> covers_ac：AC-4.1、AC-4.2、AC-4.3（共 3 条，只列本票）
> 报告生成：2026-12-10

## 1. 前置与环境（delivery 第 1 / 2 / 4 条）

- **依赖已合入 req 分支**：`git rev-parse HEAD = e99902998a38b4be4251f0c9c617c82cac663907`，`git rev-parse feature/20261210/87d4082e = e99902998a38b4be4251f0c9c617c82cac663907`，`git merge-base HEAD feature/20261210/87d4082e = e999029`，`git rev-list --left-right --count HEAD...feature/20261210/87d4082e = 0 0` —— 本 worktree HEAD 与需求分支同一提交。分支日志头部依次含 `5c675ed`（N1/TK-01）、`c9f1bee`（N2/TK-02）、`1930639`（N3/TK-03）、`e999029`（N4/TK-04），四票均已合入；TK-04 报告 `report-acceptance.md` 结论「总评：PASS」。满足「全包回归在功能验收通过、代码冻结后跑」。
- **隔离运行环境（delivery 第 2 条）**：本票是 `test` 票，**只交测试资产，不改产品代码、不改前端、不改 `//go:embed`**，因此不需要编译 `pieqi.new.exe`、也不需要起服务实例。`go test ./internal/core` 全部使用进程内 `RequirementStore` / `TaskStore`（临时目录落在 gitignore 的 `build/` 下）与 `t.TempDir()`（系统 `%TEMP%`），**不连生产 `:3000`、不写运行时 `~/.pieqi`、不起真实 agent**。夹具导出阶段对运行时库做的是**只读**操作（见 §2）。
- **未伪造绿灯（delivery 第 4 条）**：未缩短任何审批超时、未开启免审/自动放行、未改基线、未改产品代码、未绕过沙箱（不改落点 / 不加白名单 / 不去沙箱外跑）。所有绿灯来自 `go test` 真实执行。
- **命令行清单**（结论见 §4）：

```text
go test ./internal/core -run 'TestRegression' -count=1 -v   -> exit 0, 2 PASS, ok 0.485s
go test ./internal/core -run '^TestRegressionEd5e2024Blocked$' -count=1 -v -> exit 0, ok 0.479s
go test ./internal/core -run '^TestRegressionB2c60d9eBlocked$' -count=1 -v -> exit 0, ok 0.494s
go test ./internal/core -count=1                          -> exit 0, ok 87.209s（697 tests, 0 failed）
go test ./internal/core -list '^Test' | grep -c '^Test'    -> 697
gofmt -l internal/core/requirement_gate_regression_test.go -> 空（格式合规）
```

## 2. 快照夹具：只读导出 + 脱敏（design.md §4 / tasks.md B-2）

**取数方式**：先把运行时库 `~/.pieqi/tasks/pieqi.db`（含 `-wal` / `-shm`）**复制到 gitignore 的 `build/.snapshot-export/`**，再用 Python `sqlite3` 以 `file:...?mode=ro` 只读查询副本的 `requirements` / `acceptance` / `issues` / `tasks` 四表；导出后已删除副本。生产库只被读取、未被写入或占用。`requirements.payload` 是完整 JSON（含 acceptance / issues 全字段），`GetRequirement` 也从该 payload 解码，故 store 往返不丢字段。

**脱敏口径**（design §4）：不含真实 cwd（`D:\code\go\pieqi` / `D:\code\go\sta…` → `<desensitized-project-path>`）、不含人名片断、不含证据原文（AC 正文 → `<AC 正文已脱敏>`，Issue 标题不导出，UUID 截为 id8）。两条需求全部 AC 的 `human_result` / `evidence_ref` / `evidence_kind` 在真实库中均为空 → `effectiveEvidenceKind` 归 `none`，即「无证据」。

| 夹具 | 需求 id8 | status | AC 数 | 证据 | 开放 Issue | 票 | doc_ac_count |
|---|---|---|---|---|---|---|---|
| `req_ed5e2024_snapshot.json` | `ed5e2024` | active | 25 | 全部无 | 1 个 open（覆盖 AC-3.4）+ 1 个 resolved | 8 张 completed | 25 |
| `req_b2c60d9e_snapshot.json` | `b2c60d9e` | active | 22 | 全部无 | 0 | 8 张 completed | 22 |

**与 design §4 示例 / B-2 描述的差异（按「以实际导出为准并在报告写明差异，不改 AC 措辞」如实记录）**：

1. design §4 的 JSON 示例为**示意**：ed5e2024 画成 1 条 AC（`AC-3.4`、`human_result: "fail"`）+ 1 个 open Issue + 1 张票。真实导出是 **25 条 AC**，且 **AC-3.4 判红来自「1 个 open Issue 覆盖它」**（`DeriveRequirementOutcome` 的 `openByAC` 分支），真实数据**没有** `human_result=fail`；Issue 共 2 个（1 open + 1 resolved）、票 8 张。两种写法下 `can_mark_done=false` 结论一致，AC 措辞未改。
2. b2c60d9e 的 22 条 AC、0 个开放 Issue 与 B-2 的「22 条 pending、无证据」一致；design §4 AC-4.2 行的「22 条文档 + 22 条 pending」由 `doc_ac_count=22` 表达。
3. 夹具根新增 `doc_ac_count` 字段：表达 UC-1 口径的 `requirement.md` 文档 AC 数，供 AC-4.2 的 `MarkDone` 用例经 `readPlanDocForGate` 缝注入（design §4 示例未列该字段；属判据用到的字段，非静默新增语义）。

**缺失即失败**：`loadRegressionSnapshot` 对文件缺失 / 不可读 / JSON 解析失败一律 `t.Fatalf` 并点名 `testdata/<文件名>`，不静默跳过（design §4 硬要求）。

## 3. 回归用例（`internal/core/requirement_gate_regression_test.go`）

- `regressionSnapshot` + `loadRegressionSnapshot` + `toModel`：夹具 → `model.Requirement` / `[]*model.Task`；票的 `RequirementID` 恒等于快照需求 id。
- `TestRegressionEd5e2024Blocked`（AC-4.1）：先自检夹具保真（25 条 AC、1 个覆盖 AC-3.4 的 open Issue），再跑纯派生 `DeriveRequirementOutcome(req, tasks)` 断言 `CanMarkDone=false`，并断言 AC-3.4 为 `ACRed`。
- `TestRegressionB2c60d9eBlocked`（AC-4.2）：自检（22 条 AC、0 开放 Issue）→ ① 派生 `CanMarkDone=false` 且 `MissingEvidence=22` → ② 复用同包 TK-01 夹具的 `gateTestStore` / `stubGateDoc` / `docWithACs(22)` 建隔离需求并跑 `MarkDone`，断言返回 nil 需求 + 错误含 `证据比例不足` 与 `0/22`（即 design §4「22 条文档 + 22 条 pending → 关单被拒」）。`checkMarkDoneGates` 只依赖 `req.Acceptance`，与票无关，故快照票由纯派生直接消费，无需再灌入 store。

## 4. 结论表（逐 AC，只列本票 covers_ac）

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-4.1 | PASS | `go test ./internal/core -run '^TestRegressionEd5e2024Blocked$' -count=1 -v` -> exit 0, `ok 0.479s`；`TestRegressionEd5e2024Blocked PASS`，`DeriveRequirementOutcome` 得 `can_mark_done=false`，25 条 AC、1 个 open Issue、AC-3.4=`red` |
| AC-4.2 | PASS | `go test ./internal/core -run '^TestRegressionB2c60d9eBlocked$' -count=1 -v` -> exit 0, `ok 0.494s`；`TestRegressionB2c60d9eBlocked PASS`，`can_mark_done=false`、22 条证据缺口、`MarkDone` 关单被拒（错误含 `证据比例不足` 与 `0/22`） |
| AC-4.3 | PASS | `go test ./internal/core -count=1` -> exit 0, `ok 87.209s`，697 个 `Test*` 用例 0 failed；连续 3 次复跑均 exit 0（86.835s / 90.352s / 87.209s）；`go test ./internal/core -run 'TestRegression' -count=1 -v` -> exit 0, 2 PASS, `ok 0.485s` |

**总评：PASS**

> 3 条 covers_ac 全部 PASS，逐条均有命令 + 退出码 + 关键数字。按 delivery 第 3 条，无 FAIL 项，无需开 blocker Issue，本票可标 completed。

## 5. 环境产物与 flaky 如实记录（不隐藏、不伪绿）

TK-04 报告 §6/§7 把「全包 `go test ./internal/core` 退出码 0」的核对留给 N5，并标记了两条环境产物。本票逐项核对，**不绕过沙箱、不改基线**：

| 项 | TK-04 现象 | 本票核对结果 |
|---|---|---|
| `TestJournalPath_IsUnderDataRoot` | `GOTMPDIR` 用正/反斜杠混写时 `t.TempDir()` 分隔符混杂导致 `filepath.Dir(p)!=dir` | 用 **Windows 原生反斜杠** `GOTMPDIR='d:\...\build\.gotmp'` 复跑 -> **PASS**；不设 GOTMPDIR -> **PASS**。诊断成立：混写是根因 |
| `TestCheckRunner_RerunLifecycle` | msys `sh.exe` 在受限令牌下 `NtCreateDirectoryObject(\BaseNamedObjects\msys-…): 0xC0000022` | **仅在设置了 `GOTMPDIR` 时复现**（`ExitCode=3221225794`）；不设 GOTMPDIR 时隔离单跑 **5/5 PASS**，各次全包绿。属沙箱对 msys 子进程的限制 |
| `TestCaptureBaseline_NonGitWorktree` | （TK-04 未列，本票新增发现） | 仅当 `GOTMPDIR` 指向 **git worktree 内部**（`build/.gotmp`）时失败：`t.TempDir()` 不再是「非 git 目录」，`git rev-parse` 向上找到仓库 HEAD 且看到未跟踪文件；不设 GOTMPDIR -> **PASS** |

**为何 AC-4.3 以「不设 GOTMPDIR」的规范命令为准**：AGENTS 速查 #4 的「`GOTMPDIR` 必须在工作区内」约束的是**发布用 exe 的 `go build`**（Low 完整性下工作区外编不过）；本票是 `go test`-only，无前端改动、无 `//go:embed` 变更、不产出 `pieqi.new.exe`，因此无需 GOTMPDIR 覆盖。把 GOTMPDIR 指进 worktree 反而触发上表两条路径/子进程敏感用例。`go test ./internal/core`（AC-4.3 验法原文命令）不设 GOTMPDIR 即 exit 0，**未采用排除用例、缩短超时、自动放行、改落点或去沙箱外跑**等手法。

**一处既有 flaky（如实记录）**：`TestResolveRestartHandoff_WaitsForLateJournal`（`selfrestart_test.go`）在 7 次规范全包运行中 **1 次** 因 Windows 文件锁竞态失败（`restart-handoff.json: The process cannot access the file because it is being used by another process`，测试自身是 300ms 迟到写 + 读取方的竞态回归）。隔离单跑 **10/10 PASS**；`git diff --name-only 4ab117a HEAD` 显示 R1 功能 diff 仅含 `internal/core/requirement_*.go`、`task_runner.go`、`internal/model/requirement.go`、`internal/api/requirement_docs.go`、前端三件与文档，**`selfrestart*` / `checks_test.go` / `checkpoint_test.go` / `restart_initiator_test.go` 零改动**，故该 flake 与 R1 闸门 / testing 状态无关，属既有环境产物。其后连续 3 次全包均 exit 0（见 §4 AC-4.3）。AC-4.3 的语义「无既有用例因新增闸门或 testing 状态而失败」成立。

## 6. 交付物与 compliance

| 交付物 | 类型 |
|---|---|
| `internal/core/requirement_gate_regression_test.go` | 新增（回归用例，2 个 `TestRegression*`） |
| `internal/core/testdata/req_ed5e2024_snapshot.json` | 新增（脱敏快照） |
| `internal/core/testdata/req_b2c60d9e_snapshot.json` | 新增（脱敏快照） |
| `docs/changes/20261210/87d4082e/report-regression.md` | 本报告 |

- delivery 第 1 条：依赖已合入 req 分支后开始全量验证 ✓
- delivery 第 2 条：无服务实例占用生产；只读导出运行时库、用后即删副本 ✓
- delivery 第 3 条：无 FAIL，报告写「总评：PASS」 ✓
- delivery 第 4 条：未缩短审批超时、未自动放行 ✓
- delivery 第 5 条：结论表逐条给本票 3 条 AC，PASS 均带命令 + 退出码 + 关键数字 ✓
- tasks.md 约定：TK-04 / TK-05 只做验收与测试资产（`*_test.go` 与 `testdata/`），不改产品代码 ✓

## 7. 结论

以 ed5e2024 与 b2c60d9e 两条真实需求的脱敏快照跑关单派生与关单命令，二者 `can_mark_done` 均仍为 `false`、b2c60d9e 关单被证据比例闸（`0/22`）拒绝；`internal/core` 全包 697 个用例在规范命令下退出码 0，未因新增闸门或 testing 状态产生回归。3/3 AC PASS，**总评：PASS**。环境产物（GOTMPDIR 分隔符、msys `sh` 沙箱、非 git 临时目录、一处既有文件锁 flake）已逐项核对并如实记录，未伪绿、未绕过沙箱。
