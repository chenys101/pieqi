# Design · R1 闸门口径一致：关单对称校验、testing 态、证据前置

> 章程 `ssdd-8` · 第 3 章（Design）· 需求 id `87d4082e-b338-413b-9e2a-a4131ecf4414`
> 上游：`docs/changes/20261210/87d4082e/requirement.md`（UC-1～UC-4，19 条 AC）
> 落点：`docs/changes/20261210/87d4082e/design.md`
> 本章只定方案与验法：不改需求、不改 AC、不拆票、不写业务代码。

## 1. 现状与约束

**现状（本会话核对）**：

| 事实 | 位置 | 对方案的含义 |
|---|---|---|
| `MarkDone` 先取需求快照、调派生、再 `Update` | `requirement_issue.go:370-388` | 文档 I/O 必须放在 `Update` 之前：`Update` 持写锁，锁内再 `Get` / `ReadPlanDoc` 会自锁死 |
| `Update` 的 mutator 在 `s.mu` 写锁内执行，`Get` / `ReadPlanDoc` 取读锁 | `requirement_store.go:126-138`、`:158-180` | 任何「先在锁内读文档」的写法都不可行；这是本仓已知陷阱（`requirement_ac_import.go:145` 有同样注释） |
| `ReadPlanDoc` 找不到文件时返回字符串错误 `doc not generated yet`；找到但 `os.ReadFile` 失败时返回原始 `*PathError` | `requirement_docs.go:152-168`；查找 `findPlanDoc` `:90-97` | 「不存在」与「读失败」目前只能靠文案区分；需要哨兵错误把两者分开，且不能改掉 `not generated yet` 子串（`api/requirement_docs.go:233` 在用它） |
| AC 解析已有唯一入口 `ParseRequirementACs`，`### UC-n` + `- **AC-n.m**` | `requirement_ac_import.go:65-108` | `docACCount` 必须复用它，不允许再写正则 |
| 证据判定集中在 `acHasEvidence`（real / human），派生层已用它 | `requirement_outcome.go:95-115` | 证据比例闸复用同一判据，不新造分级 |
| 需求状态只有四值，终态判断散落为 `done || cancelled` | `model/requirement.go:8-13`；`requirement_metrics.go:24`、`api/plan.go:195`、`requirement_issue.go:37`、`requirement_acceptance_draft.go:87/:391`、`requirement_plan_session.go:157`、`requirement_suggest.go:91` | 新增枚举值必须逐处审；其中 `OpenIssue` 的守卫**必须允许** testing（否则无法「新开 Issue → 回退 active」） |
| 多个入口已有「draft → active」的转正写法；`confirm` 与 plan 物化则无条件置 active | `requirement_issue.go:79`、`requirement_promote.go:52`、`requirement_confirm.go:445`、`plan_materialize.go:117` | 「新票入图 → 回退 active」只需把条件从 `draft` 扩到 `draft || testing`，不需要新钩子 |
| 任务终态有三个漏斗：`completeTask` / `failTask` / `forceFailTask`；`Cancel` 有三条 return 分支 | `task_runner.go:2262`、`:2377`、`:2426`、`:2036-2095` | 阶段刷新要么在三处终态漏斗收口，要么在更多分支重复；见 §3.2 |
| meta 票分类已存在（`[split]` / `[ac]` / `[plan]`） | `requirement_suggest.go:387-404` | 「全部票终态」直接用 `filterOutMetaTasks`，不新写判定 |
| 前端需求状态联合类型只有四值，标签表只有四条 | `web/src/types/requirement.ts:3`、`web/src/pages/RequirementsPage.vue:33-38` | 必须加 `testing`，否则页面显示原始英文串 |

**约束**：

- 不引入新表、新字段、新索引；`testing` 复用 `Requirement.Status`。
- `DeriveRequirementOutcome` 保持纯函数（无 I/O、无 store 依赖），其签名不变。
- 错误仍以 `{"error": "..."}` 返回；不新增 `error_code` 字段（`intent.md` U-8）。
- 闸门顺序固定：先文档对称校验，再证据比例，最后 `CanMarkDone`；顺序反了会把「0 条 AC」当成 0/0 通过。

## 2. 方案候选

### 2.1 testing 的表达方式

| 方案 | 思路 | 改动面 | 代价 / 风险 | 结论 |
|---|---|---|---|---|
| **A. 加入 `status` 枚举（选定）** | `RequirementStatus` 增 `testing`，由服务端在任务终态时写入 | `model/requirement.go` + 1 个刷新函数 + 3 处终态漏斗调用 + 前端联合类型与标签 | 需要逐处审 `done || cancelled` 的硬编码；旧前端对未知值回落显示原串（已有 fallback） | **采纳**：与 ADR-0021「testing 闭环」语义一致，状态是持久事实，刷新页面/换客户端都不丢 |
| B. 派生字段（按票状态现算） | 不加枚举，前端/接口按「票是否全终态」现算一个 `stage` 字段 | `DeriveRequirementOutcome` 或 API 层加计算 | 两个真相：`status` 说 active、`stage` 说 testing，指标、守卫、前端各取一个；且无法在事件流留下「何时进入验收」 | 放弃：本仓刚在 `requirement_metrics.go:15-16` 因「前端两份口径」吃过亏 |
| C. 不加状态，仅 UI 提示「票已全完成」 | 只改前端文案 | 前端一处 | 关单前没有任何服务端可观察的分层；API 消费者与 IM 通知都看不到 | 放弃：需求明确要求 `active → testing → done` |

**为什么不用派生字段（写死结论）**：本需求的整个动机就是「同一件事在三处各算一套」。派生字段会把「状态」变成第四套算法；而枚举值只写一次、所有读方都读同一个字段。派生字段还有一个硬伤：无法表达「曾进入 testing、后来因新 Issue 回退 active」的历史，事件流里没有任何锚点。

### 2.2 「不存在」与「读失败」的区分

| 方案 | 思路 | 代价 | 结论 |
|---|---|---|---|
| **A. 哨兵错误 + `errors.Is`（选定）** | `ReadPlanDoc` 在「未找到」分支返回 `%w: ErrPlanDocNotGenerated`（文案保留 `doc not generated yet` 子串），其它错误原样返回 | 改 1 个函数返回 + 1 处现有字符串匹配收敛为 `errors.Is` | **采纳**：唯一能稳定区分两档、又不破坏 `api/requirement_docs.go:233` 的办法 |
| B. 调用方先 `os.Stat` 再读 | 先判存在性，存在但读失败即报错 | 两次系统调用，且 Stat 与 Read 之间有 TOCTOU；`findPlanDoc` 已经 Stat 过一次，等于判三次 | 放弃：多一次 I/O 换不来正确性 |
| C. 字符串匹配现有文案 | `strings.Contains(err.Error(), "not generated yet")` | 文案一改就静默变成 fail-closed 或 fail-open | 放弃：`api/requirement_docs.go:233` 现在就是这种写法，本轮顺手收敛，不复制第二处 |

### 2.3 读失败分支的可测性

AC-1.5 要求「存在但读失败」必须拒绝，但真实 IO 失败（权限、文件占用、半删）在 CI / Windows 上无法稳定复现；用「同名目录」也不行——`findPlanDoc` 用 `!st.IsDir()` 把目录当成「不存在」，会走进 AC-1.4 的放行分支。

**选定**：在 `requirement_gate.go` 放一个包级可替换读函数（仅测试替换、生产恒等于 `ReadPlanDoc`）：

```go
var readPlanDocForGate = func(s *RequirementStore, id, name string) (string, error) {
    return s.ReadPlanDoc(id, name)
}
```

测试在同一包内替换并 `t.Cleanup` 还原，传入带路径的 `*fs.PathError`，断言 MarkDone 拒绝且错误含路径与原因。代价是一个测试缝（3 行）；收益是 AC-1.5 从「纸面」变成可回归的分支。

## 3. 选定方案与理由

### 3.1 关单闸：`MarkDone` 前置两问

新增 `internal/core/requirement_gate.go`：

```text
docACCountForGate(r) (int, error)
  md, err := readPlanDocForGate(s, r.ID, "requirement.md")
  errors.Is(err, ErrPlanDocNotGenerated) → return 0, nil     // 不存在 = 合法历史
  err != nil                              → return 0, fmt.Errorf("cannot read requirement.md: %w", err)
  否则                                     → len(ParseRequirementACs(md)), nil

evidenceRatioOf(req) evidenceRatio
  分母 Denominator = 非 deferred AC；分子 Numerator = 其中 acHasEvidence 为真；Missing 按文档顺序收集

checkMarkDoneGates(r) error
  ① docAC > 0 && len(r.Acceptance) == 0 → "acceptance_not_imported: requirement.md 有 N 条 AC，库内 0 条…"
  ② Denominator > 0 && Numerator < Denominator → "证据比例不足：Numerator/Denominator 条 AC 有证据（缺 …）"
  否则 nil
```

`MarkDone` 改为：`Get` → `checkMarkDoneGates`（文档 I/O 在此，锁外）→ `DeriveRequirementOutcome` → `CanMarkDone` 判定 → `Update` 改状态。理由：

1. **对称**：与 `checkACCoverage`（`split_validate.go:162-173`）对「计划有 AC、系统没 AC」给出同一结论；关单侧只看「一条都没导入」，部分导入交给拆票 coverage 闸（AC-1.6）。
2. **纯函数不被污染**：`DeriveRequirementOutcome` 仍被 API/前端/指标多处调用，塞文档 I/O 会让所有单测都要落盘。
3. **顺序保证**：先拦「0 条」再算比例，避免 0/0 被当成 100%；最后 `CanMarkDone` 仍负责 Issue 与红 AC。
4. **错误可断言**：`acceptance_not_imported` 与 `证据比例不足` 固定在文案前缀，满足 AC-1.1 / AC-2.1；HTTP 409 由现有 `api/issues.go:165-171` 的「MarkDone 任何错误 → Conflict」映射提供，不改 API。

### 3.2 阶段刷新：`RefreshAcceptanceStage`

新增 `internal/core/requirement_stage.go`：

```text
RefreshAcceptanceStage(requirementID)
  1. Get 需求；status ∉ {active, testing} → no-op（draft 还没开工；done/cancelled 冻结）
  2. tasks := filterOutMetaTasks(tasksInRequirement(...))
  3. allTerminal := len(tasks) > 0 且每张票 ∈ {completed, failed, cancelled}
  4. hasPlannedAC := len(r.Acceptance) > 0；为 false 时才读文档数（不存在/读失败均按 0，
     记 warn 后不推进）——状态机是 best-effort，硬拦只有 MarkDone 一道
  5. 目标态 = (allTerminal && hasPlannedAC) ? testing : active
  6. Update：仅当 status 仍 ∈ {active, testing} 且目标态不同 → 改状态 + 一条 ReqEventStatus
```

- **`len(tasks) == 0` 不推进**：没有执行票的需求（仅规划/挂靠）不该宣称验收。
- **第 4 步只在库内 0 条时读文档**：有 AC 时无需 I/O；容器需求（文档也没有）读一次得 0，保持 active（AC-3.4）。
- **读失败按 0 处理**：这里不是关单闸，不能因为一次读失败把状态机卡死；MarkDone 会 fail-closed 兜底（U-6 只约束关单）。
- **幂等**：目标态与当前相同则 mutator 返回 false，不写事件、不刷 `UpdatedAt`。
- **锁纪律**：文档读取与票快照都在 `Update` 之前完成；mutator 内只做字符串比较与赋值。

**调用点（三个终态漏斗，一个不多）**：

| 入口 | 位置 | 时机 |
|---|---|---|
| `completeTask` | `task_runner.go:2298` 之后（`scheduleReadyDependents` 后） | 完成票落库、回流与派活都跑完 |
| `failTask` | `task_runner.go:2395` 之后（`startPlannedTasks` 后） | 失败票与 fix 票建好之后 |
| `forceFailTask` | `task_runner.go:2444` 之后 | 同上 |

`Cancel` 不触发阶段推进：取消 = 放弃执行，需求停在 active 等人处置；若全部票被取消就自动进 testing，会把「放弃」伪装成「待验收」。此取舍记入 §6。

### 3.3 状态写侧：新票入图与开 Issue

| 入口 | 现状 | 改法 | 对应 |
|---|---|---|---|
| `OpenIssue` | 守卫拒绝 done/cancelled；仅 draft → active | 守卫**不加** testing（testing 必须允许开 Issue）；转正条件扩为 `draft || testing → active` | AC-3.6 |
| `Promote` | 仅 draft → active | 扩为 `draft || testing → active`（挂靠新票也是新活） | AC-3.6 |
| `confirm` / plan 物化 | 无条件写 active | 不改（已覆盖 testing → active） | AC-3.6 |
| `StartAcceptanceDraft` / split 建议 / plan 会话 | 拒绝 done/cancelled | 不改：testing 下允许起草 AC 与规划会话（meta 票，不改变阶段） | — |

### 3.4 状态枚举改动清单（逐处）

| # | 位置 | 现状 | 处理 | 理由 |
|---|---|---|---|---|
| 1 | `model/requirement.go:8-13` | 四值 | **加** `RequirementTesting = "testing"` | 唯一事实源 |
| 2 | `api/plan.go:195` | `done \|\| cancelled` 拒绝开规划 | **不改** | testing 不是终态；开规划会生成 meta 票，不推进阶段，也不违反「等人验收」 |
| 3 | `core/requirement_metrics.go:24` | `done \|\| cancelled` 停表 | **不改**，加断言锁住 | testing 仍在周期内（含验收等待），停表会低估交付时长；这是有意口径，不是遗漏 |
| 4 | `core/requirement_issue.go:37` | 拒绝 done/cancelled 开 Issue | **不改守卫**，只改 `:79` 转正条件 | 若把 testing 加进守卫，AC-3.6「新开 Issue 回退 active」永远走不到 |
| 5 | `core/requirement_issue.go:79` | 仅 draft → active | **改**：`draft \|\| testing` | 新 Issue = 新活 |
| 6 | `core/requirement_promote.go:52` | 仅 draft → active | **改**：`draft \|\| testing` | 新票入图 |
| 7 | `core/requirement_confirm.go:445`、`plan_materialize.go:117` | 无条件 active | **不改** | 已正确回退 |
| 8 | `core/requirement_acceptance_draft.go:87/:391`、`requirement_plan_session.go:157`、`requirement_suggest.go:91` | 拒绝 done/cancelled | **不改** | testing 下允许编排类会话，它们不产生执行票 |
| 9 | `core/requirement_workflow.go:81`（`FindDuplicateActive`） | 只认 active/draft | **不改**（本轮） | 只影响「新建需求时的重复提示」；把 testing 算进去会让「同文案再提一次」永远无法建档，收益存疑。记入 §6 |
| 10 | `web/src/types/requirement.ts:3` | 四值联合 | **加** `'testing'` | 前端类型同步 |
| 11 | `web/src/pages/RequirementsPage.vue:33-38` | 四条标签 | **加** `testing: '验收中'` | AC-3.7 |

> 判据：新增状态后，凡是「终态」判断**都不包含** testing；凡是「活着」判断**都包含** testing。上表按这条规则逐处核对，无遗漏。

### 3.5 文档读取侧的小改

| 位置 | 改动 |
|---|---|
| `core/requirement_docs.go:162` | 返回 `fmt.Errorf("%w: %s", ErrPlanDocNotGenerated, name)`，新增哨兵 `ErrPlanDocNotGenerated = errors.New("doc not generated yet")`；保留原文案子串 |
| `core/requirement_docs.go:164-166` | 读文件失败包一层路径：`fmt.Errorf("read %s: %w", path, err)` |
| `api/requirement_docs.go:233` | `strings.Contains(..., "not generated yet")` → `errors.Is(err, core.ErrPlanDocNotGenerated)`（行为不变，去掉文案耦合） |

## 4. 每条 AC 的实现落点与验法

> 验法列是第 4 章每张票「验法」的来源；命令与第 2 章验法块一致，不另编。
> 断言名映射：AC 里的 `events[].kind/detail` 对应 `RequirementEvent.Type/Text`；`resp.status` 指 HTTP 状态码。

| AC | 实现落点 | 验法（命令） | 观察点 |
|---|---|---|---|
| AC-1.1 | `requirement_gate.go` 闸①；`MarkDone` 调用 | `go test ./internal/core -run TestMarkDoneRejectsZeroImportedAC` | 错误串含 `acceptance_not_imported`；API 层 409 由既有映射保证 |
| AC-1.2 | 闸①放行后走原派生路径 | `go test ./internal/core -run TestMarkDoneAfterImportPasses` | 状态 `done`，无该错误串 |
| AC-1.3 | 闸①条件 `docAC > 0`；容器走 `requirement_outcome.go:82-84` | `go test ./internal/core -run TestMarkDoneContainerNoDocAC` | 状态 `done` |
| AC-1.4 | 闸① + `ErrPlanDocNotGenerated` → 0 | `go test ./internal/core -run TestMarkDoneMissingDocAllowed` | 状态 `done`，不报对称错误 |
| AC-1.5 | `readPlanDocForGate` 缝 + 读失败包装 | `go test ./internal/core -run TestMarkDoneDocReadErrorFailClosed` | 返回 nil 需求 + 错误含 `requirement.md` 与 `read` |
| AC-1.6 | 闸①条件只判 `len==0` | `go test ./internal/core -run TestMarkDonePartialImportNotThisGate` | 不出现该错误串（仍可能因证据被拒） |
| AC-2.1 | `evidenceRatioOf` + 闸② | `go test ./internal/core -run TestMarkDoneRejectsMissingEvidence` | 文案含 `证据比例不足` 与 `0/22` |
| AC-2.2 | 闸②放行；real / human 均经 `acHasEvidence` | `go test ./internal/core -run TestMarkDoneEvidenceComplete` | 状态 `done` |
| AC-2.3 | `evidenceRatioOf` 跳过 `Deferred` | `go test ./internal/core -run TestEvidenceRatioSkipsDeferred` | `Denominator=1, Numerator=1`（即 AC 里的 denominator/numerator） |
| AC-3.1 | `RefreshAcceptanceStage` + `completeTask` 调用 | `go test ./internal/core -run TestRequirementEntersTesting` | `status=testing`，事件 `Type=status` 且 `Text` 含 `testing` |
| AC-3.2 | 第 3 步「存在非终态票」判定 | `go test ./internal/core -run TestRequirementStaysActiveWithOpenTasks` | `status=active` |
| AC-3.3 | `filterOutMetaTasks` | `go test ./internal/core -run TestTestingIgnoresMetaTasks` | `status=testing` |
| AC-3.4 | 第 4 步 `hasPlannedAC=false` | `go test ./internal/core -run TestContainerSkipsTesting` | `status=active` |
| AC-3.5 | testing 不进入 `CanMarkDone` 公式；闸②照常 | `go test ./internal/core -run TestTestingDoesNotBypassCanMarkDone` | `can_mark_done=false` 且关单返回错误 |
| AC-3.6 | `OpenIssue:79`、`Promote:52` 扩条件 | `go test ./internal/core -run TestTestingRevertsOnNewWork` | `status=active` |
| AC-3.7 | `types/requirement.ts:3` + `RequirementsPage.vue:33` | `cd web && npm run test -- RequirementsPage` | 标签表 `testing` → `验收中` |
| AC-4.1 | `DeriveRequirementOutcome` 纯函数 + 快照夹具 | `go test ./internal/core -run TestRegressionEd5e2024Blocked` | `can_mark_done=false` |
| AC-4.2 | 快照夹具 + `MarkDone`（22 条文档 + 22 条 pending） | `go test ./internal/core -run TestRegressionB2c60d9eBlocked` | `can_mark_done=false` 且关单返回错误 |
| AC-4.3 | 全包回归 | `go test ./internal/core` | 退出码 0 |

**覆盖核对：19 条 AC 全部有落点与验法，缺口 0 条。** 其中 AC-1.1 的 409 不在 core 单测里断言 HTTP，而是由 `api/issues.go` 既有映射保证 + 测试票在隔离环境用 curl 复核（见 §5 测试面）。

**夹具形态**（AC-4.1 / 4.2）：`internal/core/testdata/req_<id8>_snapshot.json`，只保留判据用到的字段：

```json
{
  "requirement": {
    "id": "…", "title": "…", "status": "active", "project_path": "…",
    "acceptance": [{"id": "AC-3.4", "text": "…", "human_result": "fail"}],
    "issues": [{"id": "…", "status": "open", "covers_ac": ["AC-3.4"]}]
  },
  "tasks": [{"id": "…", "status": "completed", "covers_ac": ["AC-3.4"]}]
}
```

脱敏：不含真实 cwd、不含人名片断、不含证据原文（只留分级）。快照缺失时测试失败并点名缺哪个文件，不静默跳过。

## 5. 架构影响

**模块**

- `internal/model/requirement.go`：加一个状态常量（无结构变更、无 JSON 形状变更）。
- `internal/core/requirement_gate.go`（新）：文档 AC 数、证据比例、关单闸组合、测试缝。
- `internal/core/requirement_stage.go`（新）：阶段刷新与回退。
- `internal/core/requirement_issue.go`、`requirement_promote.go`、`requirement_docs.go`、`task_runner.go`：小改（见 §3.3 / §3.5）。
- `internal/api/issues.go`、`internal/api/plan.go`：**不改**（409 映射与规划守卫均保持）。
- `web/src/types/requirement.ts`、`web/src/pages/RequirementsPage.vue`：各一行。

**接口**

- HTTP 契约不变：`POST /api/requirements/:id/done` 仍返回 200 / 409 / 404；错误体仍是 `{"error": "..."}`，只多两种稳定文案前缀。
- 内部接口新增 `RefreshAcceptanceStage(requirementID)`，只被 `TaskRunner` 的三个终态漏斗调用。
- `ReadPlanDoc` 错误类型细化（哨兵），签名不变；`api/requirement_docs.go` 的 404 映射改用 `errors.Is`，对外状态码不变。

**数据与迁移**

- 无迁移：`status` 是既有字段，新增取值不需要 DDL / 回填。
- 存量 `done / cancelled` 需求不回写；存量 `active` 需求在下一次票终态时自然进入 testing。

**兼容**

- 旧前端遇到 `testing` 显示原始串（`statusLabel[r.status] || r.status` 已兜底），不会白屏。
- 外部脚本若枚举 `draft|active|done|cancelled`，遇到 testing 需按「非终态」处理；本仓对**需求状态**的枚举只有 `types/requirement.ts` 一处（`internal/` 与 `web/src` 已 grep 核对，其余 `cancelled` 命中都是 Task 状态）。

**回滚**

- 代码回滚即可：旧二进制不认识 `testing`，读出来是未知串——`api/plan.go` 放行、`metrics` 计时、前端原样显示，不崩。
- 但 `FindDuplicateActive` 会把 testing 需求排除在重复检测外；回滚前建议把仍在 testing 的需求手工改回 active（或接受「同文案可重复建档」这一短期影响）。§6 明确记录。

**测试面（第 4 章据此拆 test 票）**

| 层 | 内容 |
|---|---|
| 单元（core） | 19 条 AC 对应的 17 个 Go 测试函数（AC-3.7 走前端、AC-4.3 为全包） |
| 前端 | `RequirementsPage` 标签断言；`npm run build` 后 Go 才能 embed |
| 隔离环境端到端 | 独立 `PIEQI_HOME` + 独立端口：文档 22 条/库 0 条 → 409 含 `acceptance_not_imported`；导入后无证据 → 409 含 `证据比例不足`；补证据 → 200 done；全票终态 → 页面显示「验收中」 |

## 6. 明确不做

- 不改 `DeriveRequirementOutcome` 的签名与纯度；不在派生层读文件。
- 不给证据比例做配置化阈值 / 按角色豁免（固定 100%，U-1）。
- 不做 `Cancel` 触发的阶段推进；取消不等于待验收（§3.2）。
- 不做 testing 的超时提醒、阶段时间线、验收进度卡（Q-3）。
- 不改 `FindDuplicateActive` 的活跃集合（§3.4 #9）；若出现同文案重复建档，另立需求。
- 不改拆票闸门与 AC 验法块闸门；本轮只让关单侧向拆票侧看齐。
- 不新增 `error_code` 结构化字段；不新增状态查询接口。
- 不为回滚写数据修复脚本；回滚影响写进本文档，由操作者知情处理。
