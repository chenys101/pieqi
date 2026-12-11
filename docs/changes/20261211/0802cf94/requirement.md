# Requirement · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 章程 `ssdd-8` · 第 2 章（Requirement）· 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 输入：`intent.md`（I-1～I-5、U-2/U-3/U-5/U-6/U-8 取默认值；本章把 U-2 与 U-5 的冲突定死）
> 落点：`docs/changes/20261211/0802cf94/requirement.md`
> 本章只定义产品行为与验收标准：不写实现方案、不拆票、不改第 1 章结论。
> 修订：v2（2026-12-11）新增 AC-3.4（历史票角色缺失的可诊断错误）与 AC-4.5（零 AC 关单侧不回归）；见 §6。

## 1. 目标与非目标

**目标**：拆票（含 expand）时，每条非 deferred AC 除了「被某张票引用」，还必须「被至少一张 `role=test` 的票负责」；否则拒绝写入，并点名缺的是哪几条。实现票继续可以引用 AC，但不计入验收覆盖。**当拒绝的原因是「历史票引用了但角色不是 test」时，错误必须点名这些票及其 role 值，不能只报「无人负责」**——否则闸门上线即在存量数据上制造无法诊断的红。

**非目标**（与 intent §7 一致）：

- 不禁止实现票引用 AC，不改 `covers_ac` 的字段语义与 JSON 契约。
- 不追溯检查已确认/执行中/已完成的需求；不改关单闸、证据比例、验收 ingest。
- 不把本判据并入 `ac_gate.go` 的文档验法块闸门，不共用 `skip_ac_gate` 绕过开关。
- 不改 `checkTestDependsOn`（test 票必须依赖实现票）的判据，不改角色枚举。
- 不自动补票、不自动生成 test 票、不按标题/名称猜测历史票的角色。

> **本章不产出「逐条评审既有文档」结论表**：intent §4.1 已判定诉求对象是代码行为（`split_validate.go` 的判据），不存在需要在规划期评审的既有方案/设计文档；`ac_gate.go` 只是相邻闸门，已在第 1 章定性，不在本章复审。

## 2. UserCase

### UC-1 首次拆票：无人负责的 AC 必须被拒

- **角色**：提交拆票提案的规划 agent / 人；执行结构校验的闸门（系统角色）。
- **触发 / 前置**：`ValidateSplitProposal` 被调用（确认拆票前）；需求有至少一条非 deferred AC；提案节点带 `Role` 与 `covers_ac`。
- **主流程**：1) 收集需求侧需要覆盖的 AC 集合（非 deferred、id 非空）；2) 收集提案与已有任务引用的 AC 集合（任意角色）；3) 若集合为空 → 沿用既有零 AC 结论；4) 有 AC 未被引用 → 报 `uncovered acceptance`；5) 有 AC 被引用但没有 test 角色引用 → 报「无 test 票负责」并点名；6) 两类都过 → 校验通过。
- **分支与异常**：仅被实现票引用 → 第 5 步拒绝；被多张 test 票引用 → 通过；节点 `Role` 为空 → 不算 test。
- **对应诉求**：I-1（保留引用判据）、I-2（test 票负责）、I-3（实现票引用不计入）。

- **AC-1.1** 需求有 AC、但提案中没有任何票引用某条 AC 时，拆票被拒，错误以 `uncovered acceptance:` 开头并列出该 AC 的 id。

  - 验法：`go test ./internal/core -run '^TestValidateSplitProposal_UncoveredAC$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`、`internal/core/split_validate.go`
  - assert：`err !== null && err.message.startsWith("uncovered acceptance:") && err.message.includes("AC-1.1")`

- **AC-1.2** 构造 15 条 AC、test 票只覆盖其中 7 条的提案（其余 8 条仅被实现票引用）时，拆票被拒，错误点名那 8 条 AC 的 id。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedRejected$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err !== null && missingIds(err).sort().join(",") === "AC-1.2,AC-1.3,AC-1.4,AC-1.5,AC-3.1,AC-3.3,AC-4.1,AC-4.5"`

- **AC-1.3** 在 AC-1.2 的同一提案上补一张 `role=test` 票覆盖缺的 8 条 AC 后，拆票校验通过（返回 nil）。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err === null`

- **AC-1.4** 某条 AC 仅被实现票（`role=backend`/`frontend`）引用时，拒绝原因属于「无 test 票负责」一类，与「完全无人引用」的 `uncovered acceptance` 可区分（错误文本或错误类型不同）。

  - 验法：`go test ./internal/core -run '^TestValidateSplitProposal_UncoveredAC$'`（同一用例后半段覆盖：`errors.As` 命中 `*ErrAcceptanceOwnership`）
  - reach：repo
  - probe：`internal/core/split_validate.go`、`internal/core/split_validate_test.go`
  - assert：`errNoTest.message.includes("test") && !errNoTest.message.startsWith("uncovered acceptance:") && errNoCite.message.startsWith("uncovered acceptance:")`

- **AC-1.5** 拒绝信息里的缺失 AC 列表全量输出（15 条全缺时不截断为前 5 条），且按 id 升序，同一输入连续两次校验输出的列表完全一致。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_MissingListCompleteAndStable$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`missingIds(err1).length === 15 && missingIds(err1).join() === missingIds(err2).join() && isSorted(missingIds(err1))`

### UC-2 验收覆盖的口径边界

- **角色**：拆票提案的作者；判据实现与验收方。
- **触发 / 前置**：提案里出现非 test 角色、空角色、deferred AC、一条 AC 被多张 test 票负责等边界组合。
- **主流程**：1) 取 `Role` 原值判定是否 test；2) 只有 `role=test` 计入负责集合；3) deferred AC 不进需求集合；4) 一条 AC 可被多张 test 票负责，不做唯一性限制。
- **分支与异常**：`design`/`review`/`fix`/空角色引用 AC → 不计入；deferred 且无人引用 → 不报错。
- **对应诉求**：I-2、I-3、I-5（deferred 沿用既有 `need` 口径）。

- **AC-2.1** `role=design`、`review`、`fix` 的票引用 AC 不计入验收覆盖：某条 AC 只被这些角色引用时，拆票仍被拒且点名该 AC。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_NonTestRolesDoNotOwn$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err !== null && missingIds(err).includes("AC-2.1")`

- **AC-2.2** `role` 为空串的票引用 AC 不计入验收覆盖：某条 AC 只被空角色票引用时，拆票被拒并点名该 AC。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_EmptyRoleDoesNotOwn$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err !== null && missingIds(err).includes("AC-2.2")`

- **AC-2.3** 标为 deferred 的 AC 不要求 test 票负责：其余 AC 都有 test 覆盖时，deferred AC 无人引用也不导致拆票被拒。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_DeferredACNeedsNoOwner$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err === null && missingIdsOfProposal === []`

- **AC-2.4** 同一条 AC 被两张 `role=test` 票同时负责时，拆票校验通过（不做「一条 AC 恰好一张 test 票」的唯一性约束）。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_MultipleTestOwnersAllowed$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err === null`

### UC-3 渐进 expand 同判，且历史票角色缺失可诊断

- **角色**：对已确认需求追加票的规划 agent / 人；执行 expand 校验的闸门；接手存量需求的人。
- **触发 / 前置**：`ValidateExpandProposal` 被调用；同需求已有任务（含 roles）与提案同时参与判定；存量任务可能存在 `role` 为空或错标的情况。
- **主流程**：1) 取需求 AC 集合；2) 合并「已有任务的引用」与「提案节点的引用」为引用集合；3) 合并「已有 **明确 `role=test`** 的任务」与「提案 test 节点」为负责集合；4) 两集合分别判，缺任一 → 拒；5) 拒绝时若存在「引用了该 AC 但 role 不是 test」的历史票，逐条点名票 id、role 原值与 AC；6) 都满足 → 通过。
- **分支与异常**：已有 test 任务已覆盖缺的 AC → 提案不必重复覆盖；已有实现任务引用、无 test 负责任 → 拒绝；已有任务的 `Role` 为空 → **不计入负责集合，但必须出现在诊断里**；不按票标题/名称猜测角色。
- **对应诉求**：I-2（两条入口都要判）、I-3、I-4（只在拆票/expand 生效）；以及本章 v2 追加的「存量数据可诊断」要求。

- **AC-3.1** expand 时，提案未引用的某条 AC 已被同需求已有 `role=test` 任务的 `covers_ac` 覆盖，则 expand 校验通过。

  - 验法：`go test ./internal/core -run '^TestExpandValidate_ExistingTestTaskCounts$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err === null`

- **AC-3.2** expand 时，某条 AC 只被已有实现任务引用、且没有任何 test 任务或提案 test 节点负责，则 expand 被拒并点名该 AC。

  - 验法：`go test ./internal/core -run '^TestExpandValidate_ExistingImplementOnlyRejected$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err !== null && missingIds(err).includes("AC-3.2")`

- **AC-3.3** 在相同的 AC 集合与角色分布下（无已有任务），首次拆票与 expand 两条入口给出同一结论：都通过或都拒绝，且拒绝时缺失 AC 列表相同。

  - 验法：`go test ./internal/core -run '^TestSplitAndExpand_AgreeOnOwnership$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`(errSplit === null) === (errExpand === null) && missingIds(errSplit).join() === missingIds(errExpand).join()`

- **AC-3.4** expand 因历史票角色缺失或错标而被拒时，错误信息逐条点名这些票的票 id 与当前 role 原值，并标明「该票的 covers_ac 含此 AC 但 role 不是 test」，不得只给出「无人负责」的笼统结论。

  - 验法：`go test ./internal/core -run '^TestExpandValidate_LegacyNonTestCitingTicketsNamedInError$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`、`internal/core/split_validate.go`
  - assert：`err !== null && err.message.includes("task-legacy") && err.message.includes('role=""') && err.message.includes("not a test") && err.message.includes("AC-1.1")`

### UC-4 不回溯、零 AC 与绕过口径

- **角色**：维护历史需求的人；使用 `skip_ac_gate` 的确认流程；关单流程。
- **触发 / 前置**：零 AC 需求拆票；零 AC 需求关单；全 deferred 需求拆票；已确认需求关单/判证据；`skip_ac_gate=true` 的确认。
- **主流程**：1) 零 AC / 全 deferred 走既有结论，不进入新判据；2) 零 AC 需求关单同样沿用既有结论（对称校验不拦、证据比例分母 0 视为通过）；3) `skip_ac_gate` 只跳过文档验法块闸门；4) 已确认需求的既有任务不被追溯标记。
- **分支与异常**：历史需求无 test 票 → 关单结论仍按原证据比例，不因新判据多出错误。
- **对应诉求**：I-4（不回溯）、I-5（零 AC 路径不变，拆票与关单两侧）。

- **AC-4.1** 零 AC 需求的拆票结论与改动前一致：仍返回「需求没有可核对 AC」一类错误，且错误文本不出现「no test ticket」/「未被 test 票负责」措辞。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_ZeroACPathUnchanged$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`、`internal/core/split_validate.go`
  - assert：`err !== null && err.message.includes("no acceptance") && !/test ticket/.test(err.message)`

- **AC-4.2** 全部 AC 都标 deferred 的需求拆票结论与改动前一致：仍被拒，错误为「全部 deferred」版本，不出现新判据措辞。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_AllDeferredPathUnchanged$'`
  - reach：repo
  - probe：`internal/core/split_validate_test.go`
  - assert：`err !== null && err.message.includes("every item is deferred") && !/test ticket/.test(err.message)`

- **AC-4.3** 已确认需求（有已完成实现票、无 test 票、证据不全）走关单校验时，返回结论与改动前一致（仍是证据比例不足一类错误），不出现本判据的新错误。

  - 验法：`go test ./internal/core -run '^TestMarkDoneGate_NoRetroOwnershipCheck$'`
  - reach：repo
  - probe：`internal/core/requirement_gate.go`、`internal/core/requirement_gate_test.go`
  - assert：`err !== null && err.message.includes("证据比例不足") && !/test ticket/.test(err.message)`

- **AC-4.4** 显式 `skip_ac_gate=true` 时无人负责的 AC 仍被拒：该开关只跳过文档验法块闸门，不跳过本判据。

  - 验法：`go test ./internal/core -run '^TestSplitValidate_OwnershipNotBypassedBySkipACGate$'`
  - reach：repo
  - probe：`internal/core/requirement_confirm.go`、`internal/core/split_validate_test.go`
  - assert：`err !== null && missingIds(err).length >= 1`

- **AC-4.5** 零 AC 需求的关单结论与改动前一致：文档也没有 AC 时对称校验不拦、证据比例分母为 0 视为通过，关单闸门返回 nil 且不出现本判据措辞。

  - 验法：`go test ./internal/core -run '^TestMarkDoneGate_ZeroACContainerUnchanged$'`
  - reach：repo
  - probe：`internal/core/requirement_gate.go`、`internal/core/requirement_gate_test.go`
  - assert：`err === null`

> 追溯：UC-1 接 I-1/I-2/I-3；UC-2 接 I-2/I-3/I-5；UC-3 接 I-2/I-3/I-4；UC-4 接 I-4/I-5。

## 3. 追溯矩阵

| 诉求 | UserCase | AC |
|---|---|---|
| I-1 保留「被引用」判据 | UC-1 | AC-1.1 |
| I-2 每条 AC 必须有 test 票负责 | UC-1、UC-2、UC-3 | AC-1.2、AC-1.3、AC-1.4、AC-2.1、AC-2.2、AC-3.1、AC-3.2、AC-3.3 |
| I-2 的存量数据要求（角色缺失可诊断） | UC-3 | AC-3.4 |
| I-3 实现票引用允许但不计入 | UC-1、UC-2 | AC-1.4、AC-2.1、AC-2.2 |
| I-4 只在拆票时校验、不回溯 | UC-3、UC-4 | AC-3.1、AC-3.2、AC-4.3 |
| I-5 零 AC 容器路径不变 | UC-2、UC-4 | AC-2.3、AC-2.4、AC-4.1、AC-4.2、AC-4.5 |
| 错误点名缺失 AC（I-2 的表述要求） | UC-1 | AC-1.2、AC-1.5 |

**与需求方草案 AC 的对应**：

| 草案项 | 本章落点 |
|---|---|
| 15 条 AC、test 只覆盖 7 条 → 拒、点名 8 条 | AC-1.2 |
| 补齐 test 覆盖后通过 | AC-1.3 |
| 实现票引用不计入「负责」 | AC-1.4、AC-2.1、AC-2.2 |
| expand 因历史票 Role 缺失而拒绝时可诊断 | AC-3.4 |
| 零 AC 容器不回归（拆票侧 + 关单侧） | AC-4.1、AC-4.2、AC-4.5 |
| `skip_ac_gate=true` 不绕过 | AC-4.4 |
| 已发布需求不被追溯拒绝（只在拆票/expand 校验） | AC-4.3 |

## 4. 口径与约束

| 项 | 口径 |
|---|---|
| 数据口径：需求集合 | 非 deferred 且 `id` 非空的 AC；零条时沿用既有 `acceptanceRequiredErr`（U-8 默认：deferred 不要求负责） |
| 数据口径：引用集合 | existing Task 与提案节点 `covers_ac` 的并集，任意角色，去空白 |
| 数据口径：负责集合 | 仅 `Role == test` 的 existing Task 与提案节点的 `covers_ac` 并集；空角色与 design/review/fix 不计入（U-5 默认） |
| **数据口径：历史票角色（本章定死）** | **U-5 决定「是否计入负责」**：`role` 空或非 test 的历史任务一律不计入，且不按标题/名称猜角色。**U-2 只决定「明确标了 test 的历史票计入」**。两者冲突的补丁即 AC-3.4：拒绝时逐条输出「票 id + role 原值 + 该票 covers_ac 含此 AC 但 role 不是 test」，让存量数据问题一眼可辨 |
| 数据口径：缺失判定 | `需求集合 − 引用集合` → 引用缺失；`需求集合 − 负责集合` → 负责缺失；两类分别报错，互不吞并 |
| 诊断口径 | 三类信息必须可区分：① 没人引用（`uncovered acceptance`）；② 有人引用但无人负责（无 test 票）；③ 有人引用且角色可疑（历史票 role 非 test，逐条点名）。②③ 都点名 AC，③ 额外点名票与 role |
| 错误口径 | 缺失 id 全量、升序、稳定（AC-1.5）；诊断列表全量（R-U7） |
| 权限 | 不涉及鉴权；不新增用户入口；不绕过审批 |
| 兼容 | 不改 JSON/SQLite 契约；不迁移数据；对已确认需求执行期不做追溯判定 |
| 容量 | 纯内存集合判定，无 IO、无外部进程；复杂度与 AC 数 × 票数同阶，无性能顾虑 |
| 绕过 | `skip_ac_gate` 只作用于文档验法块闸门，不作用于本判据（U-6 默认） |
| 可观测 | 拒绝错误必须让用户看出「该补哪种票」；存量数据问题必须能定位到具体票，不额外新增日志要求 |

## 5. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| R-U1 | 「无 test 票负责」的错误文本最终措辞 | `acceptance not owned by any test ticket: <ids>`（与 `uncovered acceptance:` 并列） | 若前端/文档已有按字符串匹配的断言，改为 `uncovered acceptance:` 前缀 + 后缀说明（会牺牲两类错误的部分区分度） |
| R-U2 | 两类错误是「一个新错误类型」还是「同类型不同文本」 | 新错误类型（可被调用方类型断言区分），诊断明细挂在同类型上 | 若调用方只按文本处理，退化为同类型不同前缀 |
| R-U3 | expand 是否对历史 AC 全量校验 | **本章已定：全量**，并用 AC-3.4 的诊断消化存量数据误拒；不再默认回退到「只判新增 AC」 | 仅当 AC-3.4 的诊断仍无法让人定位（例如票已被删除、只剩 id）时，才退回第 1 章重评估 |
| R-U4 | test 票是否必须非空 `covers_ac` | 不额外要求；没有 `covers_ac` 的 test 票不产生负责效果，也不单独报错 | 若要求「每张 test 票至少负责一条 AC」，属新判据，退回本章加 UC/AC |
| R-U5 | 错误里是否区分「引用缺失」「负责缺失」同时出现的顺序 | 先报引用缺失（既有判据先跑），全过后再报负责缺失 | 若用户希望一次看全两类缺口，改为合并为一条聚合错误（需重写 AC-1.1/1.4 的断言） |
| R-U6 | 契约文档落点（CONTEXT / notes） | 在 `docs/CONTEXT.md` 补「引用 vs 负责」两句 | 若词条结构不适合，落 `docs/notes/` 并在 CONTEXT 加指引 |
| R-U7 | 诊断列表（票 id + role）的长度上限 | 全量列出，不截断（同一次 expand 的存量票规模有限） | 若实测单次拒绝超过 20 行、影响确认页阅读，改为前 10 条 + 「等 N 张」，需同步改 AC-3.4 |

> 以上为「默认值 + 标注待确认」。第 3 章不得改本章 AC；若发现某条 AC 不可验证，退回本章重写。

## 6. 本章修订记录

| 版本 | 变更 | 原因 |
|---|---|---|
| v1 | 4 UC / 16 AC 初稿 | 承接 intent I-1～I-5 |
| v2 | 新增 AC-3.4、AC-4.5；UC-3/UC-4 主流程与分支补充；§4 增加「历史票角色」与「诊断口径」两行；R-U3 定为全量 + 诊断，新增 R-U7 | U-2（历史 test 票计入）与 U-5（空角色不算 test）冲突：存量 test 票 `role` 缺失时既不计入负责又被当成 test，合法提案被拒且错误不可诊断。用 AC-3.4 把「拒绝」变成「可定位的拒绝」；AC-4.5 补齐零 AC 需求「关单侧不受影响」 |
