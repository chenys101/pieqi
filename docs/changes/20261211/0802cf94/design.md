# Design · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 章程 `ssdd-8` · 第 3 章（Design）· 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 输入：`intent.md`（I-1～I-5、§4.2 不做项）、`requirement.md`（UC-1～UC-4、AC-1.1～AC-4.4、R-U1～R-U6）
> 落点：`docs/changes/20261211/0802cf94/design.md`
> 本章不改需求、不改 AC；只定实现形态、影响面与每条 AC 的验法。

## 1. 现状与约束

**改动对象的真实形状（本会话核对）**：

| 事实 | 位置 |
|---|---|
| 唯一判据函数 `checkACCoverage(acs, nodes, existing)`：先算 `need`（非 deferred 且 id 非空），再把 `existing` 与 `nodes` 的 `covers_ac` 合并成 `covered`，缺则报 `uncovered acceptance: <ids>` | `internal/core/split_validate.go:162-204` |
| `need` 是 `map`，缺失列表由 `for id := range need` 收集 → **当前报错顺序不确定** | `internal/core/split_validate.go:194-199` |
| 两个入口共用同一个 `validateProposal`：`ValidateSplitProposal`（`existing=nil`）与 `ValidateExpandProposal`（带同需求 Task） | `internal/core/split_validate.go:81-146` |
| 入口调用点：`PutProposal` 写入前、`Confirm` 前（首次）、`putExpandProposal` 写入前、`Confirm` 的 expand 分支 | `internal/core/requirement_confirm.go:42`、`:346`、`:350`、`:490` |
| 提案节点与 Task 都带 `Role`（`model.TaskRole`，test 常量为 `model.RoleTest`） | `internal/model/requirement.go:313`、`internal/model/task.go:426`、`internal/model/requirement.go:22-24` |
| 文档闸门 `enforceACGate` / `skip_ac_gate` 在 `PutProposal` 里排在结构校验**之后**，且只由 `acGateForProposal` 判定 | `internal/core/requirement_confirm.go:42-47`、`internal/core/ac_gate.go:236-245` |
| `uncovered acceptance` 字符串在 Go 之外无消费者（仓库内无前端/脚本匹配） | `grep` 仅命中 `split_validate.go:201` |
| 现有夹具会因新判据转红 5 处：`gateNodes()`（只有 frontend）、`TestValidateSplitProposal_OK`、`TestValidateSplitProposal_OneActiveAmongDeferred`、`requirement_confirm_test.go:23`、`requirement_suggest_test.go:151` | 各测试文件（见 §5.4） |

**约束**（来自前两章）：

1. 结构判据 fail-closed；不得借用文档闸门的 fail-open 口径，也不得被 `skip_ac_gate` 绕过（intent §4.2、requirement AC-4.4）。
2. 零 AC / 全 deferred 分支结论一字不变（AC-4.1、AC-4.2）。
3. 两类缺失必须可区分（AC-1.4），缺失列表全量、升序、稳定（AC-1.5）。
4. 不新增字段、不改 JSON/SQLite、不改前端契约。
5. 只改判据与其夹具；`checkTestDependsOn`、`ac_gate.go`、`requirement_gate.go` 不动。

## 2. 方案候选

### 2.1 判据放在哪

| 方案 | 思路 | 改动面 | 代价 | 风险 | 结论 |
|---|---|---|---|---|---|
| **A（选定）抽集合 + 两条判据** | 在 `split_validate.go` 内抽出 `collectACCoverage` 一次算出 `need/cited/owned`；`checkACCoverage` 顺序判「引用缺失 → 负责缺失」，新增 `ErrAcceptanceOwnership` | 1 个文件（+`split_validate_test.go`） | 一次重构、两处判据共用一个收集器，后续加角色规则只改一处 | 极低：纯内存、无 IO | **选** |
| B 在 `checkACCoverage` 里追加第二遍扫描 | 保留现有 `covered` 逻辑，再遍历一遍 nodes/existing 收 `owned` | 1 个文件 | 两遍扫描、两段几乎重复的遍历；`need` 与 `covered` 的收集逻辑会和新集合各写一份 | 中：重复代码导致两条判据的「什么是 test」各写一遍，未来易分叉 | 不选 |
| C 并入 `ac_gate.go` 文档闸门 | 与四键验法块一起在 `enforceACGate` 里判 | 2 个文件 | 需要把 proposal/nodes 传进只认 `requirement.md` 的闸门；要重排闸门顺序 | **高**：该闸门故障 fail-open、可 `skip_ac_gate` 绕过，合并后本判据既可被绕过、又依赖 node 进程 | 不选（intent §4.2 已定） |

**选定 A 的代码形态**（示意，不是最终逐字实现）：

```go
// ErrAcceptanceOwnership 每条非 deferred AC 必须被至少一张 role=test 的票负责。
type ErrAcceptanceOwnership struct {
    Missing []string // 升序、去重
}
func (e *ErrAcceptanceOwnership) Error() string {
    return fmt.Sprintf("acceptance not owned by any test ticket: %s\n"+
        "add at least one role=test ticket whose covers_ac includes these ACs; "+
        "implementation tickets citing an AC express scope and do not count as acceptance",
        strings.Join(e.Missing, ", "))
}

type acCoverageSets struct {
    need  []string          // 非 deferred、id 非空，升序
    cited map[string]struct{} // existing + nodes 的 covers_ac，任意角色
    owned map[string]struct{} // 仅 Role == model.RoleTest
}

func collectACCoverage(acs []model.AcceptanceItem, nodes []model.ProposedTaskNode, existing []*model.Task) acCoverageSets

func checkACCoverage(...) error {
    sets := collectACCoverage(acs, nodes, existing)
    if len(sets.need) == 0 {                       // 分支原样保留
        return acceptanceRequiredErr(acs, nodes)
    }
    if miss := missingAC(sets.need, sets.cited); len(miss) > 0 {   // 既有判据，顺序改为稳定
        return fmt.Errorf("uncovered acceptance: %s", strings.Join(miss, ", "))
    }
    if miss := missingAC(sets.need, sets.owned); len(miss) > 0 {   // 新判据
        return &ErrAcceptanceOwnership{Missing: miss}
    }
    return nil
}
```

要点：

- **单调用点**：`validateProposal` 仍然只调 `checkACCoverage` 一次 → 首次拆票与 expand 自动同判（AC-3.3）；`existing` 已在 expand 传入，无需改任何调用方签名。
- **错误顺序**：先引用缺失、后负责缺失（R-U5 默认）。两类同时缺时用户先看到「完全没人提」，补齐引用后才看到「只有实现票提」——与修复顺序一致。
- **确定性**：`need` 排序后再 `missingAC`，两类错误的 id 列表都升序（顺带修掉现状的 map 随机序）；AC-1.5 直接可测。
- **负责集合只认 `Role == test`**：空角色与 design/review/fix 一律不计（U-5 默认），用 `n.Role == model.RoleTest` / `t.Role == model.RoleTest` 单点判，不引入第二个角色分类函数。

### 2.2 兼容口径：旧规划没有角色怎么办

这是本设计唯一真正的取舍。

| 选项 | 行为 | 后果 | 结论 |
|---|---|---|---|
| **严格（选定）** | 空角色 = 非 test。新提交的拆票/expand 只要没有 test 票负责，一律拒 | 旧需求若在 expand 时没有 test 任务，会被拦住，直到补一张 test 票 | **选**：这不是「追溯拒绝」（已确认的规划不动），而是「下一次拆票必须补上缺口」；缺口本来就是真的 |
| 宽容降级 | 检测「提案所有节点角色为空」时跳过新判据 | 老格式可直接过，但等于给了一条「删光角色即可免检」的旁路 | 不选：闸门可被数据形状绕过 |
| 只判新增 AC | expand 时只校验本次提案提到的 AC | 历史 8 条空洞永远补不上，正是 R3 的事故形态 | 不选（R-U3 的备选，仅在误拒被证实后回退） |

**误拒的兜底**：错误文本第二行直接写明「补一张 role=test 票并让它 covers_ac 覆盖这些 AC」，用户在确认页即可照做；若仍被误拒（历史任务角色错标），回退路径是 R-U3 的「只判新增 AC」变体——那需要退回第 2 章改 AC-3.1/3.2，不在执行期私改。

## 3. 选定方案与理由

**选 A：抽出 `collectACCoverage`，`checkACCoverage` 顺序执行「引用 → 负责」两条判据，新增 `ErrAcceptanceOwnership`。**

理由：

1. **改一处，两条入口同时生效**。`validateProposal` 是唯一汇聚点，`existing` 参数已在 expand 路径上；不需要碰 `requirement_confirm.go`、不需要在 API 层加判断。
2. **两条判据共用同一份「什么是需要覆盖」「哪些票算引用」的口径**，避免将来改 `need` 定义（例如 deferred 规则）时只改一半。
3. **fail-closed 且不可绕过**：判据在 `PutProposal` 的结构校验阶段，早于 `acGateForProposal`；`skip_ac_gate=true` 只影响后续文档闸门（AC-4.4 因此天然成立，但仍要写测试钉住）。
4. **错误可区分**：`uncovered acceptance:` 前缀保持原样（AC-1.1 断言依赖它），新类型独立成句（AC-1.4 断言依赖前缀差异）。
5. **回滚成本为零**：无数据变更、无契约变更；revert 一个提交即恢复旧判据，已确认需求的规划不受影响。

## 4. 每条 AC 的验法

> 这张表是第 4 章「验法」列的唯一来源。命令均在仓库根执行；观察点即断言的可读描述。

| AC | 验法（命令） | 观察点 / 人验步骤 |
|---|---|---|
| AC-1.1 | `go test ./internal/core -run '^TestSplitValidate_NoCitationRejected$' -count=1` | 退出码 0；用例断言 `err.Error()` 以 `uncovered acceptance:` 开头且含该 AC id |
| AC-1.2 | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedRejected$' -count=1` | 退出码 0；错误为 `acceptance not owned by any test ticket:` 且 8 条 id 与 `AC-1.2/1.3/1.4/1.5/3.1/3.3/4.1/4.5` 完全一致；人验：日志里能逐条读到 8 个 id |
| AC-1.3 | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode$' -count=1` | 退出码 0；同一夹具补一张 `Role: model.RoleTest` 且覆盖 8 条 AC 的节点后返回 `nil` |
| AC-1.4 | `go test ./internal/core -run '^TestSplitValidate_OwnershipErrorDistinctFromCitation$' -count=1` | 退出码 0；`errors.As(err, *ErrAcceptanceOwnership)` 成立且文本含 `test`；对照用例仍是 `uncovered acceptance:` 前缀 |
| AC-1.5 | `go test ./internal/core -run '^TestSplitValidate_MissingListCompleteAndStable$' -count=1` | 退出码 0；15 条全缺时 `Missing` 长度 15、`sort.StringsAreSorted` 为真、两次调用 `reflect.DeepEqual` 相等 |
| AC-2.1 | `go test ./internal/core -run '^TestSplitValidate_NonTestRolesDoNotOwn$' -count=1` | 退出码 0；design/review/fix 三张票引用同一条 AC，仍返回所有权错误且点名该 AC |
| AC-2.2 | `go test ./internal/core -run '^TestSplitValidate_EmptyRoleDoesNotOwn$' -count=1` | 退出码 0；`Role: ""` 的票引用 AC 仍被拒 |
| AC-2.3 | `go test ./internal/core -run '^TestSplitValidate_DeferredACNeedsNoOwner$' -count=1` | 退出码 0；唯一 deferred 的 AC 无人引用，`err == nil` |
| AC-2.4 | `go test ./internal/core -run '^TestSplitValidate_MultipleTestOwnersAllowed$' -count=1` | 退出码 0；两张 test 票覆盖同一 AC，`err == nil` |
| AC-3.1 | `go test ./internal/core -run '^TestExpandValidate_ExistingTestTaskCounts$' -count=1` | 退出码 0；`existing` 含 `Role: test, CoversAC: [AC-x]`，提案只含实现节点，`err == nil` |
| AC-3.2 | `go test ./internal/core -run '^TestExpandValidate_ExistingImplementOnlyRejected$' -count=1` | 退出码 0；`existing` 只有 backend 任务引用该 AC，`ErrAcceptanceOwnership.Missing` 含该 id |
| AC-3.3 | `go test ./internal/core -run '^TestSplitAndExpand_AgreeOnOwnership$' -count=1` | 退出码 0；同一 `nodes` 分别走两个入口，通过/拒绝一致，拒绝时 `Missing` 深比较相等 |
| AC-4.1 | `go test ./internal/core -run '^TestSplitValidate_ZeroACPathUnchanged$' -count=1` | 退出码 0；仍 `errors.As(err, *ErrAcceptanceRequired)`，文本含 `no acceptance` 且不含 `test ticket` |
| AC-4.2 | `go test ./internal/core -run '^TestSplitValidate_AllDeferredPathUnchanged$' -count=1` | 退出码 0；`ErrAcceptanceRequired.AllDeferred == true`，文本含 `every item is deferred` |
| AC-4.3 | `go test ./internal/core -run '^TestMarkDoneGate_NoRetroOwnershipCheck$' -count=1` | 退出码 0；构造「有 AC、有 completed 实现任务、无 test 任务、证据缺失」的需求，`checkMarkDoneGates` 返回 `证据比例不足`，不含 `test ticket` |
| AC-4.4 | `go test ./internal/core -run '^TestSplitValidate_OwnershipNotBypassedBySkipACGate$' -count=1` | 退出码 0；`PutProposal(..., SplitOptions{SkipACGate: true})` 仍返回 `ErrAcceptanceOwnership`（文档闸门被跳过、结构判据未被跳过） |

**回归命令（全部 AC 的合成门）**：

```bash
go test ./internal/core -run '^(TestSplitValidate_|TestExpandValidate_|TestSplitAndExpand_|TestMarkDoneGate_|TestACGate_)' -count=1
go test ./internal/... -count=1
```

**人验步骤（闸门真实形态，隔离环境）**：

1. 起隔离实例：`PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 go run ./cmd/pieqi`（不占 3000，不动 `~/.pieqi`）。
2. 建需求并导入 15 条 AC，提交一份只有实现票引用全部 AC 的提案 → 确认页出现 `acceptance not owned by any test ticket:` + 8 条 id。
3. 补一张 `role=test` 覆盖缺的 8 条 → 同一操作通过。
4. 对照：零 AC 需求提交提案 → 仍是原来的「没有验收标准」文案。

## 5. 架构影响

### 5.1 模块与接口

- 只改 `internal/core/split_validate.go`：新增 `ErrAcceptanceOwnership`、`acCoverageSets`、`collectACCoverage`、`missingAC`；`checkACCoverage` 改为顺序两判。函数签名与两处入口不变。
- `internal/api` 无改动：错误经既有 `PutProposal`/`Confirm` 返回路径透出（HTTP 400 + `err.Error()`）。
- 前端无改动：确认弹层展示后端错误文本，无字符串匹配。

### 5.2 数据与迁移

- 无新字段、无 SQLite 迁移、无 JSON 契约变化。历史 Task / 提案原样可读；判据只读 `Role` 与 `CoversAC`。

### 5.3 兼容与回滚

| 场景 | 行为 |
|---|---|
| 已确认需求在跑/已完成 | 不重新校验，行为不变（AC-4.3） |
| 旧需求 expand，已有 test 任务 | 计入负责集合，正常通过（AC-3.1、R-U3 默认） |
| 旧需求 expand，无 test 任务 | 被拒并点名；补一张 test 票即可继续（§2.2 选定口径） |
| 提案节点角色缺失 | 视为非 test（AC-2.2）；错误文本提示补 `role=test` |
| 回滚 | revert 单个实现提交；无数据回填、无残留状态 |

### 5.4 受影响的既有测试（预期转红，不是回归）

| 文件 | 夹具 | 改法 |
|---|---|---|
| `internal/core/split_validate_test.go` | `TestValidateSplitProposal_OK` | 补一张 `Role: test` 覆盖 `ac1` 的节点（依赖 design 节点） |
| `internal/core/split_validate_test.go` | `TestValidateSplitProposal_OneActiveAmongDeferred` | 把唯一节点改为 `Role: test`（或补 test 节点） |
| `internal/core/ac_gate_test.go` | `gateNodes()` | 增加一张 `Role: test`、`DependsOn: ["d"]`、`CoversAC: ["AC-1.1"]` 的节点；检查该文件里对节点数/任务数的断言 |
| `internal/core/requirement_confirm_test.go` | `PutProposal` 夹具（:23） | 补 test 节点或把 frontend 改为 test + 保留 design |
| `internal/core/requirement_suggest_test.go` | `PutProposal` 夹具（:151） | 给节点补 `Role: test` |

> 这些夹具更新必须与判据同一个实现票提交，否则主分支单测先红。

### 5.5 可观测

- 不加日志、不加事件；拒绝原因走既有错误出口。人验证据是「确认页错误文本 + 测试输出」。

## 6. 明确不做

- 不加配置开关（不做 `require_test_owner=false` 之类的逃生门）。
- 不加「一条 AC 恰好一张 test 票」的唯一性约束（AC-2.4）。
- 不要求 test 票必须非空 `covers_ac`（R-U4）。
- 不改 `checkTestDependsOn`、不改角色枚举、不改 `ac_gate.go` 与 `requirement_gate.go`。
- 不做计划与物化的对账（plan vs actual），不校验已生成 Task 与 tasks.md 的一致性。
- 不改前端提示文案与确认页交互；不自动生成/补建 test 票。
- 不补 `docs/CONTEXT.md` 之外的新规范文档；术语只补「引用 vs 负责」两行（落点见 R-U6，由实现票落笔）。
