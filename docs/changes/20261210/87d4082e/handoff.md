# Handoff · R1 闸门口径一致：关单对称校验、testing 态、证据前置

> 需求 id `87d4082e-b338-413b-9e2a-a4131ecf4414` · 集成分支 `feature/20261210/87d4082e`
> 本文件由 **N1 / TK-01**（关单两闸）落地后写回（结论 + 证据）。后续票 Start 请「只读本文 +
> covers_ac 相关代码」，不要把前票 transcript 整段塞进上下文。各票结论可续写「票级结论」小节。

## Goal / 范围

TK-01（N1 唯一票）：关单入口 `MarkDone` 在 `Update` 之前依次过 **文档对称校验** 与 **证据比例** 两闸；
文档读侧加 `ErrPlanDocNotGenerated` 哨兵、读失败包路径；`api/requirement_docs.go` 改用 `errors.Is`。
覆盖 **AC-1.1～AC-1.6、AC-2.1～AC-2.3**（共 9 条）。
**不含**：testing 状态机（TK-02）、前端标签（TK-03）、隔离环境功能验收（TK-04）、快照回归（TK-05）。

## Decisions（本票拍定的实现口径）

1. `requirement_gate.go`（新）放四个函数/缝，全部在 `package core` 内，TK-02 直接复用：
   - `docACCountForGate(r) (int, error)`：`readPlanDocForGate(s, r.ID, "requirement.md")`；
     `errors.Is(err, ErrPlanDocNotGenerated)` → `(0, nil)`（不存在=合法历史，**放行**）；
     其它 err → `(0, fmt.Errorf("cannot read requirement.md: %w", err))`（**fail-closed**，错误带路径与底层原因）；
     否则 `len(ParseRequirementACs(md))`。AC 解析**复用导入同源**的 `ParseRequirementACs`，不另写正则。
   - `evidenceRatioOf(r) evidenceRatio`：`{Denominator, Numerator, Missing}`；分母 = 非 deferred AC，
     分子 = 其中 `acHasEvidence` 为真（real / 人验 pass，复用 `requirement_outcome.go` 判据），
     `Missing` 按 `r.Acceptance` 顺序收集。全 deferred → 分母 0 → 比例视为通过。
   - `checkMarkDoneGates(r) error`：**顺序固定** 先闸① 后闸②。
     闸①`docAC > 0 && len(r.Acceptance) == 0` → `acceptance_not_imported: ...`（与拆票 `checkACCoverage` 同结论，
     **只拦「一条都没导入」，部分导入不拦**——AC-1.6）。
     闸②`Denominator > 0 && Numerator < Denominator` → `证据比例不足：N/D 条 AC 有证据（缺 …）`（阈值固定 100%）。
     文案前缀固定含 `acceptance_not_imported` / `证据比例不足`，便于断言与定位（intent U-8）。
   - `readPlanDocForGate`：包级可替换读函数（生产恒等于 `s.ReadPlanDoc`）。仅为测试缝（design §2.3），
     让「文档存在但读失败」这一 IO 故障在 Windows / CI 上从「纸面」变成可回归分支（AC-1.5）。
     `formatMissingAC`：缺证据 AC 最多列前 10 条 + 「等 N 条」（intent U-9）。
2. `MarkDone`（`requirement_issue.go:370`）：`Get` → `checkMarkDoneGates`（文档 I/O 在此，**锁外**）→
   `DeriveRequirementOutcome` → `CanMarkDone` → `Update`。
   **文档 I/O 绝不能放进 `Update` 的 mutator**：mutator 持 `s.mu` 写锁，锁内再 `Get`/`ReadPlanDoc` 取读锁会自锁死
   （`requirement_ac_import.go:145` 有同款注释）。派生层 `DeriveRequirementOutcome` 保持纯函数、签名不变。
   两闸在 `CanMarkDone` 之前，故闸① 先于「0 条 AC 容器分支」放行，避免把「文档有 AC、库里 0 条」当成 0/0 通过。
3. `ErrPlanDocNotGenerated = errors.New("doc not generated yet")`（`requirement_docs.go`）：
   `ReadPlanDoc` 未找到分支返回 `fmt.Errorf("%w: %s", ErrPlanDocNotGenerated, name)`，
   **文案保留 `doc not generated yet` 子串**以兼容任何遗留字符串匹配；同时给调用方一个 `errors.Is` 可判定的稳定类型。
   `os.ReadFile` 失败分支包一层路径 `fmt.Errorf("read %s: %w", path, err)`（design §3.5 / intent U-6）。
4. `api/requirement_docs.go:233`：`strings.Contains(err.Error(), "not generated yet")` →
   `errors.Is(err, core.ErrPlanDocNotGenerated)`，行为不变（仍 404），去掉文案耦合。
   **`api/issues.go` 的 409 映射与 `api/plan.go` 守卫均未改**（design §5：MarkDone 任何错误 → 409 既有映射保证）。

## Constraints（本票守住的硬规则）

- 只改票面 6 个文件：`requirement_gate.go`（新）、`requirement_issue.go`、`requirement_docs.go`、
  `api/requirement_docs.go`、`requirement_markdone_gate_test.go`（新）、`requirement_evidence_gate_test.go`（新）
  + 本 handoff 文档。未碰 `task_runner.go` / `model/requirement.go` / 前端 / `DeriveRequirementOutcome`。
- 自测 = 定向单测 / 组件测，**不起服务、不编前端、不产出 exe、不自重启**（交付约定）。
- 不 `push`、不动 `main`、不改基线；提交后再合并回需求分支。
- 本票**不引入 `testing` 状态、不改 `CanMarkDone` 判据、不动拆票闸门**：testing 与阶段刷新是 TK-02 的范围。

## Current state（含命令证据）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| core（新） | `internal/core/requirement_gate.go` | `readPlanDocForGate` 缝、`docACCountForGate`、`evidenceRatioOf`/`evidenceRatio`、`formatMissingAC`、`checkMarkDoneGates` |
| core | `internal/core/requirement_issue.go` | `MarkDone` 在 `Get` 后、`DeriveRequirementOutcome` 前调 `checkMarkDoneGates` |
| core | `internal/core/requirement_docs.go` | `ErrPlanDocNotGenerated` 哨兵；未找到 `%w` 包装；读失败 `read %s: %w` 包路径 |
| api | `internal/api/requirement_docs.go` | `getRequirementDoc` 用 `errors.Is(err, core.ErrPlanDocNotGenerated)` |
| test（新） | `internal/core/requirement_markdone_gate_test.go` | 6 条 `TestMarkDone*`（AC-1.1～1.6）+ 夹具 `stubGateDoc`/`gateTestStore`/`docWithACs`/`gateACs` |
| test（新） | `internal/core/requirement_evidence_gate_test.go` | 2 条 `TestMarkDone*`（AC-2.1/2.2）+ 2 条 `TestEvidenceRatio*`（AC-2.3 + 证据分级） |

**验法（默认环境，EXIT=0）**

- `go test ./internal/core -run 'TestMarkDone' -count=1 -v` → **9 PASS**（含本票 8 条 `TestMarkDone*` 闸门用例
  + 既有 `TestMarkDone_RequiresGreenAC`）：
  `TestMarkDoneRejectsZeroImportedAC`(AC-1.1) / `TestMarkDoneAfterImportPasses`(AC-1.2) /
  `TestMarkDoneContainerNoDocAC`(AC-1.3) / `TestMarkDoneMissingDocAllowed`(AC-1.4) /
  `TestMarkDoneDocReadErrorFailClosed`(AC-1.5) / `TestMarkDonePartialImportNotThisGate`(AC-1.6) /
  `TestMarkDoneRejectsMissingEvidence`(AC-2.1) / `TestMarkDoneEvidenceComplete`(AC-2.2)。
- `go test ./internal/core -run 'TestEvidenceRatio' -count=1 -v` → **2 PASS**：
  `TestEvidenceRatioSkipsDeferred`(AC-2.3，1 deferred + 1 人验 pass → 1/1) /
  `TestEvidenceRatioKindsCounted`(real/human 算、adapted/none/空 不算，2/5)。
- `go test ./internal/core -count=1` → **ok pieqi/internal/core 86.8s**（全包无新失败，AC-4.3 前置）。
- `go test ./internal/api -count=1` → **ok pieqi/internal/api 37.9s**（验证 404 映射改动不回归）。
- `go build ./internal/...` → **EXIT=0**；`go vet ./internal/core ./internal/api` → **EXIT=0**。
- gofmt：3 个新文件已 `gofmt -w`（LF）；3 个既有文件在 `core.autocrlf=true` 下工作树是 CRLF、
  提交 blob 是 LF，`gofmt -l` 的命中是纯 CRLF 假阳性（取 HEAD blob 复验为空），**未做整文件行尾 churn**。

**逐 AC 结论（本票 covers_ac 9 条）**

| AC | 结论 | 证据 |
|---|---|---|
| AC-1.1 文档 22 AC / 库 0 → 拒、含 acceptance_not_imported | PASS | `TestMarkDoneRejectsZeroImportedAC`；HTTP 409 由 `api/issues.go:165-171` 既有映射保证（design §4 B-3，core 单测断言错误串） |
| AC-1.2 导入 22 + 证据齐 → done、无 acceptance_not_imported | PASS | `TestMarkDoneAfterImportPasses` |
| AC-1.3 文档 0 AC 容器 → done | PASS | `TestMarkDoneContainerNoDocAC` |
| AC-1.4 文档不存在 → 不被对称校验拦、done | PASS | `TestMarkDoneMissingDocAllowed`（缝注入包装过的 `ErrPlanDocNotGenerated`，验 `errors.Is` 分支） |
| AC-1.5 文档读失败 → 拒、错误含 requirement.md 与 read | PASS | `TestMarkDoneDocReadErrorFailClosed`（缝注入带路径 `*fs.PathError`） |
| AC-1.6 文档 22 / 库 3 → 不含 acceptance_not_imported | PASS | `TestMarkDonePartialImportNotThisGate`（由证据比例闸拒绝） |
| AC-2.1 22 条无证据 → 拒、含「证据比例不足」与 0/22 | PASS | `TestMarkDoneRejectsMissingEvidence` |
| AC-2.2 补齐证据 → done | PASS | `TestMarkDoneEvidenceComplete`（real / 人验 pass 交替） |
| AC-2.3 1 deferred + 1 有证据 → 1/1 | PASS | `TestEvidenceRatioSkipsDeferred` |

**降级 / 未验项（如实记录，不写 PASS）**

- **HTTP 409 未在 core 单测断言**：按 design §4 B-3，409 由 `api/issues.go` 既有「MarkDone 错误→Conflict」映射保证，
  留给 TK-04 隔离环境用真实 HTTP 复核（本票按交付约定只跑单测/组件测，不起服务）。
- **AC-1.5 的「读失败」经测试缝注入**，未构造真实 IO 故障（权限/占用/半删在 CI/Windows 无法稳定复现，design §2.3 已定此缝）。
  生产侧 `ReadPlanDoc` 的 `read %s: %w` 路径包装已实现但本票未用真实文件触发。
- **TK-02 的复用未接线**：`docACCountForGate` / `readPlanDocForGate` 已就绪且可被 `RefreshAcceptanceStage` 调用，
  但 testing 状态机、阶段刷新、三个终态漏斗、两处转正条件都属 TK-02，本票一律未碰。

## Next（下游票怎么接）

- **TK-02（testing 状态机）**：直接复用 `s.docACCountForGate(r)` 拿文档 AC 数，**仅库内 0 条时读**，
  且状态机是 best-effort——**读失败/不存在都按 0 + warn 不推进**（与关单闸 fail-closed 不同，别把 `(int,error)`
  的 error 直接当拒绝）。`checkMarkDoneGates` 是关单专用，不要拿去刷新阶段。
- 阶段刷新调用点固定在 `completeTask` / `failTask` / `forceFailTask` 三个终态漏斗之后（design §3.2）；`Cancel` 不触发。
- `ReadPlanDoc` 现在返回可 `errors.Is` 的哨兵；任何新代码要区分「未生成 / 读失败」一律用 `errors.Is`，
  **不要**再写 `strings.Contains(err.Error(), "not generated yet")`。
- 文案前缀 `acceptance_not_imported` / `证据比例不足` 已固定，TK-04 断言按此前缀写，不要改文案。

## Watch outs

- **闸门顺序不可调换**：`checkMarkDoneGates` 必须先闸① 再闸②；反了会把「文档有 AC、库内 0 条」算成 0/0 通过。
- **文档 I/O 必须在 `Update` 写锁外**：`MarkDone` 的读盘全在 `checkMarkDoneGates`（锁外）完成。
- `ErrPlanDocNotGenerated` 文案含 `doc not generated yet` 子串是刻意保留的兼容，不要「顺手」改成别的英文。
- `evidenceRatio` 分母取 `r.Acceptance`（库内），**不是**文档 AC 数；对称校验只防止「库内 0 条」这一极端，
  部分导入时证据分母随库内条数走（requirement §1 Q-1 已定不拦）。
- `core.autocrlf=true`：既有 3 文件工作树 CRLF、提交 blob LF；改这几个文件不要 `gofmt -w`（会整文件行尾 churn），
  新文件保持 LF 即可。

## 票级结论（续写用）

| 票 | 节点 | covers_ac | 结论 | 证据 |
|---|---|---|---|---|
| TK-01 | N1 | AC-1.1～1.6、AC-2.1～2.3 | **完成**（已并入 `feature/20261210/87d4082e`） | 见上「Current state」 |
| TK-02 | N2 | AC-3.1～3.6 | **完成**（已并入 `feature/20261210/87d4082e`） | 见下「TK-02 结论」 |
| TK-03 | N3 | AC-3.7 | **完成**（已并入 `feature/20261210/87d4082e`） | 见下「TK-03 结论」 |

## TK-02 结论（N2 · testing 状态机）

> 本票落地后写回（结论 + 证据）。TK-01「Next」的三条接线口径已逐条落实。

### Decisions（本票拍定的实现口径）

1. `model.RequirementTesting = "testing"`（`internal/model/requirement.go`）：唯一事实源。
   按 design §3.4 逐处审过 `done || cancelled` 硬编码：**只改** `OpenIssue:79` 与 `Promote:52`
   两处「draft → active」转正条件为 `draft || testing`；`api/plan.go:195`、`requirement_metrics.go:24`、
   `requirement_acceptance_draft.go` / `requirement_plan_session.go` / `requirement_suggest.go` 的
   done/cancelled 守卫、`FindDuplicateActive` 均**未改**（终态判断不含 testing）。
   `OpenIssue:37` 的守卫**不加** testing，否则 AC-3.6「开 Issue 回退 active」永远走不到。
   `DeriveRequirementOutcome` 的 `CanMarkDone` 公式未动 —— testing 不在公式里，AC-3.5 天然成立
   （已用断言锁住：testing 与 active 同数据都 `can_mark_done=false`）。
2. `requirement_stage.go`（新）`RefreshAcceptanceStage(requirementID)`，严格按 design §3.2 六步：
   - `status ∉ {active, testing}` → no-op；`len(filterOutMetaTasks(tasksInRequirement(...))) == 0` 不推进；
   - `allTerminal`：每张执行票 ∈ `{completed, failed, cancelled}`；
   - `hasPlannedAC = len(r.Acceptance) > 0`，**仅库内 0 条时**调 `s.docACCountForGate(r)`
     （复用 TK-01 的文档 AC 数与 `readPlanDocForGate` 缝）；**读失败 / 不存在都按 0 + warn 不推进**
     （best-effort，与关单闸 `checkMarkDoneGates` 的 fail-closed 相反，handoff「Next」已明示别混）；
   - 目标态 = `(allTerminal && hasPlannedAC) ? testing : active`；仅目标态与当前不同才 `Update`
     改状态 + 一条 `ReqEventStatus`（进 testing 的 Text 含 `testing`），mutator 内重判 status
     保证幂等与并发安全（MarkDone / OpenIssue 抢先改状态时不覆盖）。
   - 锁纪律：`Get` / 票快照 / 文档 I/O 全在 `Update` 写锁之外；mutator 内只比字符串、赋值。
3. 调用点固定三个终态漏斗：`completeTask`（`scheduleReadyDependents` 后）、`failTask`、
   `forceFailTask` 末尾各一次；统一走 `TaskRunner.refreshAcceptanceStage` 小助手做 nil 守卫。
   **`Cancel` 不调用**（design §6：取消 = 放弃执行，不能把「全票取消」伪装成待验收），
   有 `TestTestingStageFunnels/cancel does not advance` 用例锁住。
4. 前端（`web/src/types/requirement.ts`、标签表）**本票未碰**，属 TK-03。

### Current state（含命令证据）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| model | `internal/model/requirement.go` | 加 `RequirementTesting = "testing"`（唯一事实源） |
| core（新） | `internal/core/requirement_stage.go` | `RefreshAcceptanceStage`：状态漏斗 + 文档 AC 数复用 + 事件 |
| core | `internal/core/task_runner.go` | 三处终态漏斗末尾调用 + `refreshAcceptanceStage` 守卫助手 |
| core | `internal/core/requirement_issue.go` | `OpenIssue` 转正条件 `draft \|\| testing → active` |
| core | `internal/core/requirement_promote.go` | `Promote` 转正条件 `draft \|\| testing → active` |
| test（新） | `internal/core/requirement_testing_state_test.go` | 6 条 AC 用例 + 漏斗接线 / Cancel / metrics 补强 |
| docs | `handoff.md` | 本节结论 + 证据 |

**验法（默认环境，EXIT=0）**

- 票面三条：`go test ./internal/core -run 'TestRequirement' -count=1` → **ok**；
  `-run 'TestTesting'` → **ok**；`-run 'TestContainerSkipsTesting'` → **ok**。
- `go test ./internal/core -run 'TestRequirement|TestTesting|TestContainerSkipsTesting' -count=1 -v`
  → 6 条 AC 用例全 PASS：`TestRequirementEntersTesting` / `TestRequirementStaysActiveWithOpenTasks`
  （4 档开放态）/ `TestTestingIgnoresMetaTasks` / `TestContainerSkipsTesting`（未生成 + 读失败 2 档）/
  `TestTestingDoesNotBypassCanMarkDone` / `TestTestingRevertsOnNewWork`（open issue + promote）；
  补强 `TestTestingStageFunnels`（failTask / forceFailTask / cancel）/ `TestTestingNotTerminalForMetrics`。
  事件断言：`Type=status` 且 `Text` 含 `testing`（`hasTestingStatusEvent`）。
- `go test ./internal/core -count=1` → **ok pieqi/internal/core 93.2s**（全包无新失败，AC-4.3 前置）。
- `go test ./internal/api -count=1` → **ok pieqi/internal/api 27.4s**。
- `go build ./internal/...` → **EXIT=0**；`go vet ./internal/core ./internal/model ./internal/api` → **EXIT=0**；
  两个新文件 `gofmt -l` 为空。既有 4 文件在 `core.autocrlf=true` 下工作树 CRLF、提交 blob LF，
  `git diff` 均为最小行改动，未做整文件行尾 churn。

**逐 AC 结论（本票 covers_ac 6 条）**

| AC | 结论 | 证据 |
|---|---|---|
| AC-3.1 全票终态 → testing + 含 testing 的状态事件 | PASS | `TestRequirementEntersTesting`（走 `completeTask` 漏斗，验 `Type=status`/`Text` 含 `testing`）；附带幂等断言（再刷不重复写事件） |
| AC-3.2 仍有 running/planned/waiting_input/pending → active | PASS | `TestRequirementStaysActiveWithOpenTasks`（4 档表驱动，断言不写 testing 事件） |
| AC-3.3 活跃 meta 票不影响进入 | PASS | `TestTestingIgnoresMetaTasks`（`[split]` running + `[ac]` planned，复用 `filterOutMetaTasks`） |
| AC-3.4 文档 0 条 AC 容器 → active | PASS | `TestContainerSkipsTesting`：库内 0 条才读文档，未生成 / 读失败两档都按 0 不推进 |
| AC-3.5 testing 且证据不足 → can_mark_done=false、关单被拒 | PASS | `TestTestingDoesNotBypassCanMarkDone`（派生 false、active 同数据也 false；MarkDone 返回 `证据比例不足` 且状态不变） |
| AC-3.6 testing 下开 Issue / 新票入图 → active | PASS | `TestTestingRevertsOnNewWork`（`OpenIssue` 未把 testing 加进守卫；`Promote` 转正条件已扩） |

**降级 / 未验项（如实记录，不写 PASS）**

- 未起服务、未跑真机 e2e、未编前端、未产出 exe、未自重启（交付约定：自测 = 单测/组件测）。
- 阶段刷新的文档读取用 TK-01 的 `readPlanDocForGate` 缝覆盖「未生成 / 读失败」，未构造真实 IO 故障
  （与 TK-01 AC-1.5 同款取舍）；生产 `ReadPlanDoc` 的哨兵与路径包装在 TK-01 已落地。
- `go build ./...` 因 `web/dist` 未生成（`//go:embed all:dist`）报 `no matching files found`：
  这是**基线条件**，非本票回归 —— 本票无前端改动，按约定不编前端；`go build ./internal/...` 已覆盖全部改动包。
  TK-03 `npm run build` 后该命令自然恢复。
- `testing` 的真机页面展示、隔离环境逐 AC 复核留给 TK-03 / TK-04；本票只交付服务端状态机。

### Next（下游票怎么接）

- **TK-03（前端）**：联合类型加 `'testing'`、标签表加 `testing: '验收中'`；`npm run build` 后 Go 才能 embed。
- **TK-04（隔离环境验收）**：断言 `GET` 需求 `status=testing`（事件 `Type=status` 且含 `testing`）、
  开 Issue 回退 `active`、页面显示「验收中」；全票终态可由隔离环境造票触发三个漏斗之一。
- `RefreshAcceptanceStage` 是 **best-effort**（读失败按 0 + warn），关单的硬拦仍是
  `checkMarkDoneGates` 两道 fail-closed 闸；两处口径不同，别把阶段刷新的 error 当拒绝、也别把关单闸挪去刷新阶段。
- 存量 `active` 需求在下一次票终态时自然进入 testing；`done/cancelled` 冻结不回写。

## TK-03 结论（N3 · 前端容纳 testing）

> 本票落地后写回（结论 + 证据）。依赖 TK-02：本工作树基线 `c9f1bee` 已含 N2 的
> `model.RequirementTesting` 状态机，故夹具可直接用真实 `status: 'testing'` 取值，
> 不必造占位态——这正是 N3 排在 N2 之后的原因。

### Decisions（本票拍定的实现口径）

1. `web/src/types/requirement.ts:3`：`RequirementStatus` 联合类型加 `'testing'`，与后端
   `model.RequirementTesting`（TK-02 §3.4 第 1 项）对齐。审过 `web/src` 全量：
   **无** `Record<RequirementStatus, …>` / 穷举 switch 等会因新增成员而报错的映射；
   `statusLabel` 是 `Record<string, string>`（非 `Record<RequirementStatus, string>`），
   加成员不会触发「unknown status」类报错（typecheck 实证 EXIT=0）。
2. `web/src/pages/RequirementsPage.vue:33-38`：`statusLabel` 加 `testing: '验收中'`。
   模板 `{{ statusLabel[r.status] || r.status }}` 命中标签即显示中文，未命中才回退英文原串——
   加这一行同时满足 AC-3.7「显示『验收中』」与「不显示原始英文串」两个判据。
3. `web/src/pages/RequirementsPage.spec.ts`：补一条标签断言用例。`statusLabel` 是 `<script setup>`
   内的局部常量（本仓 `.vue` 无具名导出惯例，不额外加 `<script>` 块导出），故**经渲染结果**断言映射：
   造一条 `status: 'testing'` 的需求、挂载真组件，断言状态标签 `textContent === '验收中'`，
   且整行 `textContent` 不含原始英文串 `testing`。两条判据一起把映射锁死——
   若标签表漏了 `testing`，模板回退成 `testing`，会同时被 `.toBe('验收中')` 与 `not.toContain('testing')` 拦下。
   夹具沿用既有 `oneRow`（`status as const` 覆盖为 testing），与真实状态取值一致。

### Constraints（本票守住的硬规则）

- 只改票面 3 个文件 + 本 handoff 文档：`types/requirement.ts`、`RequirementsPage.vue`、
  `RequirementsPage.spec.ts`、`handoff.md`。未碰后端 / 状态机 / 其它页面 / `DESIGN.md` / `tokens.css`。
- 「前端改完先 `npm run build` 再编 Go」（速查 #2）：本票执行了 `npm run build`（产物落 `web/dist`，
  已 gitignored），**未**编 Go / 未产出 exe / 未自重启（交付约定：自测 = 单测 / 组件测，不起服务）。
- 改 `.vue` 前已读 `DESIGN.md` + `web/src/styles/tokens.css`（速查 #14）；本票为文案 + 类型改动，
  **无新增视觉元素 / 颜色 / 布局**，不涉及令牌，故不触发真机量数字（速查 #11 留待 TK-04）。
- 不 `push`、不动 `main`、不改基线；提交后再合并回需求分支。

### Current state（含命令证据）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| types | `web/src/types/requirement.ts` | `RequirementStatus` 加 `'testing'` |
| 页面 | `web/src/pages/RequirementsPage.vue` | `statusLabel` 加 `testing: '验收中'` |
| test | `web/src/pages/RequirementsPage.spec.ts` | 新增 `describe('RequirementsPage 状态标签')` 一条 AC-3.7 用例 |
| docs | `docs/changes/20261210/87d4082e/handoff.md` | 票级结论表加 TK-03 行 + 本节结论与证据 |

**验法（默认环境，EXIT=0）**

- 前置：`web/` 原本无 `node_modules`，`npm ci --no-audit --no-fund` → **added 232 packages，EXIT=0**；
  esbuild 原生二进制 `require('esbuild').version` = `0.21.5` 可用（allowScripts 仅告警不阻断）。
- `cd web && npm run test -- RequirementsPage` → **vitest 2.1.9，4 passed（4）**，
  `src/pages/RequirementsPage.spec.ts` 全绿（既有 3 条失败态重试 + 新增 1 条 AC-3.7 标签断言），EXIT=0。
- `npm run typecheck`（`vue-tsc --noEmit && vue-tsc --noEmit -p tsconfig.e2e.json`）→ **EXIT=0**，
  无 unknown status 报错（验证联合类型加成员不破坏任何映射）。
- `npm run build`（`vue-tsc -b && vite build`）→ **EXIT=0**，343 modules transformed，
  `dist/assets/RequirementsPage-CWzTQi2S.js` 产出；`web/dist` 已 gitignored，不入库。

**逐 AC 结论（本票 covers_ac 1 条）**

| AC | 结论 | 证据 |
|---|---|---|
| AC-3.7 需求页把 testing 显示为「验收中」，不显示原始英文串 | PASS | 新增 `RequirementsPage.spec.ts` AC-3.7 用例：状态标签 `textContent === '验收中'` 且整行 `not.toContain('testing')`；`npm run test -- RequirementsPage` 4/4 PASS |

**降级 / 未验项（如实记录，不写 PASS）**

- 未起服务、未跑真机 e2e、未编 Go / 产出 exe / 自重启（交付约定：自测 = 单测 / 组件测，不起系统）。
- 「真机 1440 需求页显示『验收中』」属 **TK-04** 隔离环境功能验收（任务书 TK-04 明确点名）；
  本票只交付前端类型 + 标签 + 组件级断言，**未**做真机尺寸 / 遮挡 / 滚动量数字（速查 #11）。

### Next（下游票怎么接）

- **TK-04（隔离环境验收）**：AC-3.7 的「页面显示『验收中』」由本票的标签表保证，隔离环境用真机
  复核整页展示即可；本票已 `npm run build` 产出 `web/dist`，`//go:embed all:dist` 的 Go 构建
  不再因缺 dist 报 `no matching files found`（TK-02 记的基线条件已解除）。
- 前端 `statusLabel` 仍是 `Record<string, string>` 且以 `|| r.status` 兜底；若日后后端再增状态，
  仍按「联合类型 + 标签表同步加一行 + 一条标签断言」三件套扩展，不要把表改成穷举映射而漏改。
- 本票完成后 `feature/20261210/87d4082e` 前端已容纳 testing；TK-05 快照回归按既有判据跑即可。
