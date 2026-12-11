# Design · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 章程 `ssdd-8` · 第 3 章（Design）· 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 输入：`intent.md`（I-1～I-5、§4.2 不做项）、`requirement.md` v2（4 UC / 18 AC、R-U1～R-U7）
> 落点：`docs/changes/20261211/0802cf94/design.md`
> 本章不改需求、不改 AC；只定实现形态、影响面与每条 AC 的落点与验法。

## 1. 现状与约束

| 事实 | 位置 |
|---|---|
| 结构校验唯一汇聚点 `validateProposal(req, p, existing)`：依赖完整性 → 无环 → test 依赖 → AC 覆盖 | `internal/core/split_validate.go:91-146` |
| `checkACCoverage(acs, nodes, existing)`：算 `need`（非 deferred、id 非空），把 existing + nodes 的 `covers_ac` 并成一个集合比对，缺则 `uncovered acceptance: <ids>` | `internal/core/split_validate.go:162-204` |
| `need` 是 map，缺失列表 `for id := range need` 收集 → 当前报错顺序不确定 | `internal/core/split_validate.go:194-199` |
| **两个入口的 `existing` 来源不同**：split 传 `nil`；expand 传 `tasksInRequirement(ts, requirementID)`（同需求全部状态的任务） | `internal/core/split_validate.go:81-89`、`internal/core/requirement_confirm.go:344-352`、`:490` |
| 提案节点有 `Role TaskRole`；已建任务有 `Role TaskRole`，confirm 时由 `Task.Role = n.Role` 原样写入 | `internal/model/requirement.go:313`、`internal/model/task.go:426`、`internal/core/requirement_confirm.go:409` |
| test 角色常量 `model.RoleTest = "test"`；另有 backend/frontend/design/review/fix/other | `internal/model/requirement.go:20-30` |
| 零 AC 的两条既有出路：suggest 阶段 `zeroAcceptanceBlock` 直接产 blocked；结构与确认阶段 `acceptanceRequiredErr` 报错 | `internal/core/requirement_suggest.go:436`、`:490-516`；`internal/core/split_validate.go:170-173` |
| suggest 会 `ensureProposalCoversAC` 把未覆盖 AC **挂到最后一个节点**（fail-open 补全，不看角色）→ 这就是 R3「全被引用、无人负责」的机制 | `internal/core/requirement_suggest.go:518-545` |
| 文档闸门 `enforceACGate` / `skip_ac_gate` 排在结构校验之后，只由 `acGateForProposal` 判定 | `internal/core/requirement_confirm.go:42-47`、`internal/core/ac_gate.go:236-245` |
| 关单闸 `checkMarkDoneGates`：闸①「文档有 AC 而库内 0 条」、闸②证据比例（分母 0 视为通过） | `internal/core/requirement_gate.go:79-97` |
| 预期转红的既有夹具 5 处：`gateNodes()`、`TestValidateSplitProposal_OK`、`TestValidateSplitProposal_OneActiveAmongDeferred`、`requirement_confirm_test.go:23`、`requirement_suggest_test.go:151` | 见 §7.4 |

**约束**：

1. 结构判据 fail-closed；不得 fail-open，不得被 `skip_ac_gate` 绕过（AC-4.4）。
2. 零 AC / 全 deferred 的结论一字不变（AC-4.1、AC-4.2）；关单侧也不受影响（AC-4.5）。
3. 拒绝信息必须能区分三类：没人引用 / 有人引用但无人负责 / 有人引用但 role 不符（AC-1.4、AC-3.4）。
4. 缺失 AC 列表全量、升序、稳定（AC-1.5）。
5. 无新字段、无迁移、无前端契约变更。

## 2. 判据落点

### 2.1 候选

| 方案 | 思路 | 改动面 | 代价 | 风险 | 结论 |
|---|---|---|---|---|---|
| **A（选定）独立判据 + 共用收集器** | 新增 `checkACOwnership(acs, nodes, existing)`，在 `validateProposal` 里紧接 `checkACCoverage` 调用；两者共用 `collectACCoverage` 一次算齐 `need/cited/owned/诊断线索` | `split_validate.go` 一个文件 | 一次小重构；两个入口自动同判 | 低：纯内存；顺序显式（引用先于负责） | **选** |
| B 给 `checkACCoverage` 加 `requireOwnership bool` | 一个函数内先判引用、再判负责 | 同上，但签名变化 | 现有全部调用点与测试都要改；错误语义二合一 | 中：bool 参数把「引用」与「负责」两种契约压进一个返回值，后续再加规则会出现第二个 bool；调用方必须记住传 true，漏传即静默失效 | 不选 |
| C 单独新文件 `ac_ownership.go` | 判据独立成文件 | 新文件 + `split_validate.go` | 收益只是文件切割 | 低，但收集器与 `need` 口径要跨文件共享，反而更容易与 `checkACCoverage` 分叉 | 不选（同族判据留在一起） |
| D 并入 `ac_gate.go` 文档闸门 | 与四键验法块同处判 | 2 个文件 | 要把 proposal 传进只认文档的闸门 | 高：fail-open + 可绕过，与本判据相反 | 不选（intent §4.2 已定） |

### 2.2 选定形态

```go
// 一次扫描，两个判据共用同一份口径。
type acCoverageSnapshot struct {
    need   []string            // 非 deferred、id 非空，升序
    cited  map[string]struct{} // existing + nodes 的 covers_ac，任意角色
    owned  map[string]struct{} // 仅 Role == model.RoleTest
    citing []acCitingTicket    // 诊断线索：引用了 need 中 AC 且 role != test 的票
}

type acCitingTicket struct {
    ID     string   // existing: Task.ID；提案: Node.TempID
    Source string   // "task" | "proposal"
    Role   string   // 原值，空串保留
    Covers []string // 与 need 的交集，升序
}

func collectACCoverage(acs []model.AcceptanceItem, nodes []model.ProposedTaskNode, existing []*model.Task) acCoverageSnapshot

// validateProposal 内（顺序固定）：
//   checkACCoverage(...)   // 既有：引用缺失 → uncovered acceptance
//   checkACOwnership(...)  // 新增：负责缺失 → ErrAcceptanceOwnership
```

- **为什么是独立函数**：`checkACCoverage` 的契约是「每条 AC 是否被任何票提到」，`checkACOwnership` 的契约是「是否被 test 票认领」。两者失败含义、错误类型、修复动作都不同（补任意票 vs 补 test 票）。分成两个函数，`validateProposal` 的校验顺序就是可读的业务顺序，也让 AC-1.4 的「两类错误可区分」天然成立。
- **为什么还要共用收集器**：`need` 的定义（非 deferred、id 非空）、「引用」的取法（trim、去重）只能有一份；否则扩 deferred 规则时只改一半，两条判据会各自漂移。收集器是内部函数，对调用方不可见。
- **两个入口的 `existing` 差异**：split 传 `nil`（首次拆票没有历史任务），expand 传 `tasksInRequirement(...)`。差异只在数据来源，判据函数完全相同——AC-3.3 因此是结构性成立，而不是两处各写一遍再对齐。

### 2.3 执行顺序与错误优先级

1. `checkACCoverage`：`need` 空 → `acceptanceRequiredErr`（零 AC / 全 deferred，直接返回，不再往下）。
2. `checkACCoverage`：`need − cited` 非空 → `uncovered acceptance: …`（R-U5：先报「没人提」）。
3. `checkACOwnership`：`need` 空 → `nil`（防御性：即使被单独调用也不误伤零 AC）。
4. `checkACOwnership`：`need − owned` 非空 → `ErrAcceptanceOwnership`（含缺失 AC + 引用但 role 不符的票两组信息）。
5. 都过 → `nil`。

## 3. 「负责」集合的口径

### 3.1 角色白名单

只认 `Role == model.RoleTest`（字符串 `"test"`）。**白名单而非黑名单**：新增角色默认不算负责，宁可多拒一次让作者显式标 test，也不让未知角色悄悄获得验收权。

| `Role` 原值 | 计入负责 | 说明 |
|---|---|---|
| `test` | 是 | 唯一认领验收的角色 |
| `design` | 否 | 设计/文档，不承担验收 |
| `review` | 否 | review 不进自愈链，不能当验收责任人（与 `OnTaskFailed` 只认 test 一致） |
| `fix` | 否 | 修复票；修完仍需 test 票验 |
| `backend` / `frontend` | 否 | 实现票，引用只表达范围（AC-1.4、AC-2.1） |
| `other` / 未知值 | 否 | 白名单外一律不算 |
| `""`（空串） | 否 | 见 §3.3 |

### 3.2 字段来源

| 来源 | 字段 | 写入时机 |
|---|---|---|
| 提案节点 | `model.ProposedTaskNode.Role` | agent/人提交提案时 |
| 已建任务 | `model.Task.Role`（`json:"role,omitempty"`） | confirm 物化时由 `n.Role` 原样复制（`requirement_confirm.go:409`）；之后不随提案变化 |

### 3.3 空串的呈现

- 判定上：**空串 = 未声明 = 非 test**。不按标题、Prompt、Skills 猜角色（intent §7「不按名字猜」）。
- 展示上：诊断行原样打印 `role=""`，不写「未知」、不省略该字段、不补默认值。理由：用户要能分辨「字段从来没填」与「填成了 frontend」——前者要去补提案/历史数据，后者要改角色。
- 空串不会阻断诊断：即使票的 role 为空，只要它 `covers_ac` 命中缺失 AC，就必须出现在 `Citing` 里（AC-3.4）。

### 3.4 不按任务状态过滤

`existing` 里 role=test 的任务**不论状态**（planned/running/completed/cancelled）都计入负责集合。理由：拆票闸门审的是「计划里有没有验收责任人」；「责任人是否真的交付」由关单证据闸管。若按状态过滤，一张 test 票刚被取消就会让 expand 突然被拒，属于语义漂移，且引入对状态机的耦合。

## 4. 错误形态

### 4.1 类型与字段

```go
type ErrAcceptanceOwnership struct {
    Missing []string          // 无人负责的 AC，升序、去重
    Citing  []acCitingTicket  // 引用了 Missing 中任一 AC 且 role != test 的票，按 Source+ID 排序
}
func (e *ErrAcceptanceOwnership) Error() string { ... }
```

- 与既有 `ErrAcceptanceRequired` 并列，**新类型**（R-U2 默认）：调用方可 `errors.As` 区分；`uncovered acceptance:` 仍是字符串前缀（AC-1.1 依赖），新错误**不以该前缀开头**（AC-1.4 依赖）。
- `Citing` 只收「与 `Missing` 有交集」的票，不收仅覆盖了已有人负责 AC 的实现票——避免把无关票写进错误。

### 4.2 文案模板

```text
acceptance not owned by any test ticket: AC-1.2, AC-1.3
- task 3f2a9c1e (role="") covers AC-1.2, AC-1.3 but is not a test ticket
- proposal TK-03 (role="frontend") covers AC-1.2 but is not a test ticket
add at least one role=test ticket whose covers_ac includes the ACs above; implementation tickets citing an AC express scope and do not count as acceptance
```

- 第一行：**无人负责的 AC**（全量、升序）——满足「点名缺失 AC」。
- 中间行：**引用了该 AC 但 role 不符的票**（逐条：来源 + id + role 原值 + 命中的 AC）——满足 AC-3.4 的可诊断要求；`role=""` 原样呈现。
- 最后一行：修复动作（补 `role=test` 票），让用户不必翻文档。
- `task` 用 `Task.ID`，`proposal` 用 `Node.TempID`；不做缩写，避免与其它票混淆。
- 没有任何票引用（即 `Citing` 为空）时不会走到本错误——那属于 `uncovered acceptance`。

### 4.3 与既有错误的三分

| 情形 | 错误 | 文本特征 |
|---|---|---|
| 需求零 AC / 全 deferred | `*ErrAcceptanceRequired` | `requirement has no acceptance…` / `every item is deferred` |
| 有 AC，但没有任何票引用 | `fmt.Errorf` | 以 `uncovered acceptance:` 开头 |
| 有引用，但没有 test 票负责 | `*ErrAcceptanceOwnership` | 以 `acceptance not owned by any test ticket:` 开头，附票级诊断 |

## 5. 与 R1 的关系（零 AC 不被误伤）

| 路径 | 顺序 | 本判据是否参与 | 依据 |
|---|---|---|---|
| suggest 生成提案（`req_suggest`） | `hasActiveAcceptance` 为假 → `zeroAcceptanceBlock` 直接产 blocked，**不写提案** | 不参与 | `requirement_suggest.go:436`、`:490-516` |
| `PutProposal` / `Confirm`（首次） | `checkACCoverage` 先跑；`need` 空 → `acceptanceRequiredErr`，函数返回 | 不参与（`checkACOwnership` 在其后，且有 `need` 空守卫） | `split_validate.go:162-173` |
| `ValidateExpandProposal` | 同上，`existing` 有值但 `need` 仍为空 → 仍走 `acceptanceRequiredErr` | 不参与 | `split_validate.go:87-89` |
| 关单 `checkMarkDoneGates` | 闸①（文档有 AC、库内 0 条）+ 闸②（证据比例，分母 0 视为通过） | **完全不参与**（不在该文件加任何调用） | `requirement_gate.go:79-97` |

- **`zeroAcceptanceBlock` 先于一切**：它在 suggest 阶段就把「零 AC」转成 blocked 结果，提案根本不会落到 `PutProposal`；因此本判据不可能在「容器需求」上触发。
- **`acceptanceRequiredErr` 先于本判据**：即便有人绕过 suggest 直接 `PutProposal`，`checkACCoverage` 的 `need==0` 分支先返回；`checkACOwnership` 自身也保留 `need==0 → nil` 守卫，双保险。
- **关单侧不受影响（AC-4.5）**：`checkMarkDoneGates` 不引用本判据；零 AC 容器 `docAC==0 && len(Acceptance)==0` → 闸①不触发；证据比例分母 0 → 通过。
- **`ensureProposalCoversAC` 不改**：它把未覆盖 AC 挂到最后一个节点（通常是实现票），正是 R3 事故的成因。本判据会在 `PutProposal` 处把这个「引用齐全但无人负责」的提案拦下，并要求补 test 票——这是闸门应有的行为，不需要改补全逻辑（改了反而会掩盖问题）。

## 6. 每条 AC 的落点与验法

| AC | 落点（代码/分支） | 验法（命令） | 观察点 |
|---|---|---|---|
| AC-1.1 | `checkACCoverage` 的引用缺失分支保持原样 | `go test ./internal/core -run '^TestValidateSplitProposal_UncoveredAC$' -count=1` | 退出码 0；错误以 `uncovered acceptance:` 开头且含该 AC |
| AC-1.2 | `checkACOwnership` 缺失集合 | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedRejected$' -count=1` | 退出码 0；`Missing` 为 8 条指定 id |
| AC-1.3 | 同上（正向） | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode$' -count=1` | 补 test 节点后 `err == nil` |
| AC-1.4 | `ErrAcceptanceOwnership` 类型 + 前缀差异 | `go test ./internal/core -run '^TestValidateSplitProposal_UncoveredAC$' -count=1` | 同上用例后半段：`errors.As` 命中 `*ErrAcceptanceOwnership`，且前缀不是 `uncovered acceptance:`（两类错误可区分） |
| AC-1.5 | `need` 排序 + `Missing` 全量 | `go test ./internal/core -run '^TestSplitValidate_MissingListCompleteAndStable$' -count=1` | 15 条全量、升序、两次结果深比较相等 |
| AC-2.1 | `collectACCoverage` 白名单（design/review/fix） | `go test ./internal/core -run '^TestSplitValidate_NonTestRolesDoNotOwn$' -count=1` | 三张非 test 票引用仍被拒 |
| AC-2.2 | 白名单对空串的判定 | `go test ./internal/core -run '^TestSplitValidate_EmptyRoleDoesNotOwn$' -count=1` | `Role:""` 引用仍被拒 |
| AC-2.3 | `need` 只收非 deferred | `go test ./internal/core -run '^TestSplitValidate_DeferredACNeedsNoOwner$' -count=1` | deferred AC 无人引用仍 `err == nil` |
| AC-2.4 | `owned` 是集合，不做计数唯一性 | `go test ./internal/core -run '^TestSplitValidate_MultipleTestOwnersAllowed$' -count=1` | 两张 test 票共管同一 AC，`err == nil` |
| AC-3.1 | `existing` 中 role=test 计入 `owned` | `go test ./internal/core -run '^TestExpandValidate_ExistingTestTaskCounts$' -count=1` | 提案只含实现节点，`err == nil` |
| AC-3.2 | `existing` 中 role!=test 不计入 `owned` | `go test ./internal/core -run '^TestExpandValidate_ExistingImplementOnlyRejected$' -count=1` | `Missing` 含该 AC |
| AC-3.3 | 两入口共用 `validateProposal` | `go test ./internal/core -run '^TestSplitAndExpand_AgreeOnOwnership$' -count=1` | 通过/拒绝一致、`Missing` 深比较相等 |
| AC-3.4 | `acCitingTicket` 收集 + `Error()` 诊断段 | `go test ./internal/core -run '^TestExpandValidate_LegacyNonTestCitingTicketsNamedInError$' -count=1` | 文本含票 id、`role=""`、`not a test`、命中 AC |
| AC-4.1 | `checkACOwnership` 的 `need==0 → nil` 守卫 | `go test ./internal/core -run '^TestSplitValidate_ZeroACPathUnchanged$' -count=1` | 仍 `ErrAcceptanceRequired`，文本不含 `test ticket` |
| AC-4.2 | 同上（全 deferred） | `go test ./internal/core -run '^TestSplitValidate_AllDeferredPathUnchanged$' -count=1` | `AllDeferred == true`，文案不变 |
| AC-4.3 | 不动 `checkMarkDoneGates` | `go test ./internal/core -run '^TestMarkDoneGate_NoRetroOwnershipCheck$' -count=1` | 仍报 `证据比例不足`，不含 `test ticket` |
| AC-4.4 | 判据在结构校验阶段，早于 `acGateForProposal` | `go test ./internal/core -run '^TestSplitValidate_OwnershipNotBypassedBySkipACGate$' -count=1` | `SkipACGate:true` 仍返回 `ErrAcceptanceOwnership` |
| AC-4.5 | 关单闸不引入本判据 | `go test ./internal/core -run '^TestMarkDoneGate_ZeroACContainerUnchanged$' -count=1` | 零 AC 容器 `err == nil` |

**合成回归门**：

```bash
go test ./internal/core -run '^(TestSplitValidate_|TestExpandValidate_|TestSplitAndExpand_|TestMarkDoneGate_|TestACGate_)' -count=1
go test ./internal/... -count=1
```

**人验（隔离环境，不占 3000）**：`PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 go run ./cmd/pieqi` → 建需求、导入 15 条 AC → 提交只有实现票的提案，确认页应出现 `acceptance not owned by any test ticket:` + 8 条 AC + 票级诊断 → 补一张 `role=test` 覆盖 8 条后通过 → 零 AC 需求仍显示原来的「没有验收标准」block。

## 7. 架构影响

### 7.1 模块与接口

- 只改 `internal/core/split_validate.go`：新增 `ErrAcceptanceOwnership`、`acCoverageSnapshot`、`acCitingTicket`、`collectACCoverage`、`checkACOwnership`、`missingAC`；`checkACCoverage` 改用收集器（行为不变，报错顺序变稳定）；`validateProposal` 增加一次调用。
- 签名不变：`ValidateSplitProposal` / `ValidateExpandProposal` / `checkACCoverage` 对调用方无感。
- `internal/api`、前端、`ac_gate.go`、`requirement_gate.go`、`checkTestDependsOn` 均不动。

### 7.2 数据与迁移

无新字段、无 SQLite 迁移、无 JSON 契约变化。历史 Task 的 `role` 空值不迁移、不回填（空串按非 test 展示）。

### 7.3 兼容与回滚

| 场景 | 行为 |
|---|---|
| 已确认需求在跑/已完成 | 不重新校验（AC-4.3） |
| 旧需求 expand，已有明确 role=test 的任务 | 计入负责，正常通过（AC-3.1） |
| 旧需求 expand，历史 test 票 role 空/错标 | 被拒，但错误逐条点名票与 role（AC-3.4），可定位后补正 |
| 提案节点角色缺失 | 视为非 test（AC-2.2），诊断里显示 `role=""` |
| 回滚 | revert 单个实现提交；无数据回填、无残留状态 |

### 7.4 受影响的既有测试（预期转红）

| 文件 | 夹具 | 改法 |
|---|---|---|
| `internal/core/split_validate_test.go` | `TestValidateSplitProposal_OK` | 补一张 `Role: test`、覆盖 `ac1` 的节点 |
| `internal/core/split_validate_test.go` | `TestValidateSplitProposal_OneActiveAmongDeferred` | 唯一节点改 `Role: test` 或补 test 节点 |
| `internal/core/ac_gate_test.go` | `gateNodes()` | 增加 `Role: test`、`DependsOn: ["d"]`、`CoversAC: ["AC-1.1"]` 的节点；核对节点数/任务数断言 |
| `internal/core/requirement_confirm_test.go` | `PutProposal` 夹具（:23） | 补 test 节点或把 frontend 改 test |
| `internal/core/requirement_suggest_test.go` | `PutProposal` 夹具（:151） | 给节点补 `Role: test` |

> 夹具更新必须与判据同一实现票提交，否则主分支单测先红。

### 7.5 可观测

不加日志、不加事件；拒绝原因走既有错误出口。人验证据 = 确认页错误文本 + 测试输出。

## 8. 明确不做

- 不加配置开关（不做 `require_test_owner=false` 逃生门）。
- 不加「一条 AC 恰好一张 test 票」的唯一性约束（AC-2.4）。
- 不要求 test 票必须非空 `covers_ac`（R-U4）。
- 不改 `ensureProposalCoversAC` 的 fail-open 补全逻辑（会让问题重新隐形）。
- 不改 `checkTestDependsOn`、角色枚举、`ac_gate.go`、`requirement_gate.go`。
- 不做计划与物化对账，不追溯已确认需求，不自动补建 test 票。
- 不改前端提示文案与确认页交互；术语「引用 vs 负责」只补 CONTEXT 两行（R-U6）。
