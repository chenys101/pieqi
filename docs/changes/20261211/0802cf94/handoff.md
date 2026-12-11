# Handoff · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe` · 集成分支 `feature/20261211/0802cf94`
> 本文件由 **N1（TK-01 + TK-02）** 落地后写回（结论 + 证据）。后续票 Start 请「只读本文 + covers_ac 相关代码」，
> 不要把前票 transcript 整段塞进上下文。各票结论可续写「票级结论」小节。

## Goal / 范围

N1 = TK-01（判据实现）+ TK-02（14 个单测），节点内串行、同 PR。
覆盖 **AC-1.1～1.4（TK-01）** 与 **AC-1.5、2.1～2.4、3.1～3.4、4.1～4.5（TK-02）**。

- **不含**：TK-03（CONTEXT 术语，N2，已合入 `8611ddc`）、TK-04（ac15 夹具 + 两例 + 隔离验收报告，N3）。
- 自测 = 定向单测 / 组件测。**不起服务、不编前端、不产出 exe**（delivery #2）。

## Decisions（本票拍定的实现口径）

1. **`collectACCoverage` 一次算齐四组口径**：`need`（非 deferred、id 非空、`sort.Strings` 升序）、
   `cited`（existing + nodes 的 `covers_ac`，trim/去重，任意角色）、`owned`（仅 `Role == model.RoleTest`）、
   `citing`（引用了 `need` 且 role != test 的票）。`checkACCoverage` 与 `checkACOwnership` 都从它取数，
   避免两条判据各算一份 `need` 而在扩 deferred / trim / 角色规则时漂移。
2. **`validateProposal` 顺序固定**：`checkACCoverage`（引用缺失 → `uncovered acceptance:`，前缀一字未改）
   → `checkACOwnership`（负责缺失 → `*ErrAcceptanceOwnership`）。两者都在结构校验阶段，
   **早于** `acGateForProposal` / `enforceACGate`，故 `skip_ac_gate=true` 绕过不了（AC-4.4）。
3. **`ErrAcceptanceOwnership` 是新导出类型**：`Missing []string`（升序、全量、不截断）+
   `Citing []acCitingTicket`（只收与 `Missing` 有交集的票，逐条给 `Source/ID/Role/Covers`）。
   `Error()` 三段：`acceptance not owned by any test ticket: <ids>` → 票级诊断行 → 修复动作。
   与 `ErrAcceptanceRequired`（零 AC）、`uncovered acceptance:`（无人引用）三分，且**不以** `uncovered acceptance:` 开头。
4. **负责白名单**：只认 `model.RoleTest`；design/review/fix/backend/frontend/other/空串一律不算；
   不按标题/名称猜角色；`role=""` 在诊断里原样打印（`role=""`，用 `%q`）。
   已有 `role=test` 任务**不论状态**都计入（审的是「计划里有没有验收责任人」）。
5. **`Citing` 排序**：历史票（Source=task）在前、提案票（proposal）在后，各按 ID 升序
   （`sourceRank` + `sort.SliceStable`）；与 design §4.2 示例一致。`Citing` 的 `Covers` 收窄到 `Missing` 交集。
6. **`checkACOwnership` 保留 `need==0 → nil` 守卫**：即使被单独调用也不误伤零 AC / 全 deferred。
   `checkMarkDoneGates` 完全不引用本判据（AC-4.3、AC-4.5）。
7. **`checkACCoverage` 缺失列表改走 `missingAC(snap.need, snap.cited)`**：因 `need` 已升序，
   报错列表随之升序、稳定（AC-1.5），且 `uncovered acceptance:` 前缀保持原样（AC-1.1）。

## Constraints（本票守住的硬规则）

- 产品代码只改 `internal/core/split_validate.go` 一个文件；签名 `ValidateSplitProposal` /
  `ValidateExpandProposal` / `checkACCoverage` 对调用方无感。
- 不 `push`、不动 `main`、不改基线；提交后再合并回需求分支。
- `go test` **不要带 `GOTMPDIR=build/.gotmp` 覆盖**（见下「环境坑」）；AGENTS 速查第 4 条
  的 GOTMPDIR 约束针对 `go build` 产出 exe，不是单测。
- 仓内 `.go` 文件是 CRLF + `core.autocrlf=true`；本机 gofmt 会把所有 CRLF 文件整文件报 diff
  （工具链/行尾差异，非本次引入）。既有文件的改动保持 CRLF、`git diff --numstat` 无整文件 churn；
  新建的 `requirement_gate_test.go` 为 LF、`gofmt -d` 为空。

## 重要发现：design §7.4 的「5 处夹具」是低估

实测把判据接入 `validateProposal` 后，**共 18 处既有夹具转红**（不是 5 处）：

| 包 | 夹具 | 改法 |
|---|---|---|
| core | `split_validate_test.go`: `TestValidateSplitProposal_OK`、`OneActiveAmongDeferred` | 补 `Role: test` 节点 / 改唯一节点为 test |
| core | `ac_gate_test.go`: `gateNodes()`（波及 6 个 `TestACGate_*` / `TestACGateUC*`） | 加 test 节点 + 把 `len(p.Nodes)!=1` 改 `!=2` |
| core | `requirement_confirm_test.go`: 4 例 | 补 test 节点、改角色、任务数 2→3 |
| core | `requirement_suggest_test.go`: 2 例（含 `OnTaskCompleted` 回流） | 补 `Role: test`；ingest 输出的 `role` 改 `test` |
| core | `requirement_branch_test.go`、`requirement_delivery_test.go`、`requirement_expand_test.go` | 单节点改 `Role: test` |
| api | `internal/api/requirement_delivery_test.go`: 2 例 | 补 test 节点 / 改角色，任务数 1→2 |

> 原因：`PutProposal` / `Confirm` / `Expand` / `ConfirmReplace` 全部汇入 `validateProposal`，
> 只要需求有非 deferred AC 且提案/历史票里没有 `role=test` 负责，就会被新判据拒。
> design §7.4 只列了 core 侧 5 个文件，漏了同包其余 Confirm/Expand 夹具与 `internal/api` 的 HTTP 夹具。
> **TK-04 / 后续票不要再按「5 处」去找夹具**；以 `go test ./internal/... -count=1` 实测为准。

## Current state（含命令证据）

**基线（改动前）**：`go test ./internal/... -count=1` 全绿。

**TK-01 Done**：

```
go test ./internal/core -count=1            → ok  pieqi/internal/core  96.065s
go test ./internal/... -count=1             → 全部 ok（无新增失败）
```

- `TestValidateSplitProposal_UncoveredAC` 现断言 `strings.HasPrefix(err.Error(), "uncovered acceptance:")`
  并含 `ac1`（前缀不变，AC-1.1）；同一函数内新增「实现票引用但无 test 负责」子场景，
  `errors.As(err, &ownErr)` 命中 `*ErrAcceptanceOwnership` 且前缀与 `uncovered acceptance:` 不同（AC-1.4）。

**TK-02 的 4 条验法（14 用例逐个 PASS）**：

```
go test ./internal/core -run '^TestSplitValidate_'   -count=1  → ok（8 例）
go test ./internal/core -run '^TestExpandValidate_'  -count=1  → ok（3 例）
go test ./internal/core -run '^TestSplitAndExpand_'  -count=1  → ok（1 例，2 子例）
go test ./internal/core -run '^TestMarkDoneGate_'    -count=1  → ok（2 例）
```

14 例清单：`TestSplitValidate_MissingListCompleteAndStable` / `NonTestRolesDoNotOwn` /
`EmptyRoleDoesNotOwn` / `DeferredACNeedsNoOwner` / `MultipleTestOwnersAllowed` /
`ZeroACPathUnchanged` / `AllDeferredPathUnchanged` / `OwnershipNotBypassedBySkipACGate`、
`TestExpandValidate_ExistingTestTaskCounts` / `ExistingImplementOnlyRejected` /
`LegacyNonTestCitingTicketsNamedInError`、`TestSplitAndExpand_AgreeOnOwnership`、
`TestMarkDoneGate_NoRetroOwnershipCheck` / `ZeroACContainerUnchanged`。

- 测试辅助（在 `split_validate_test.go`，同包可用）：`missingIds(err)`（`errors.As` 取 `own.Missing`）、
  `acItems(ids...)`、`idsAreSorted`、`hasMissingID`。关单两例复用 `requirement_markdone_gate_test.go`
  的 `gateTestStore` / `stubGateDoc` / `gateACs` / `ErrPlanDocNotGenerated` 缝。

**改动落点**：

| 文件 | 内容 |
|---|---|
| `internal/core/split_validate.go` | 新增 `ErrAcceptanceOwnership`、`acCitingTicket`、`acCoverageSnapshot`、`collectACCoverage`、`checkACOwnership`、`missingAC`、`sourceRank`；`checkACCoverage` 改用收集器；`validateProposal` 增一次调用 |
| `internal/core/split_validate_test.go` | 修 2 处夹具、强化 `UncoveredAC` 断言、追加 TK-02 的 12 例 + 辅助函数 |
| `internal/core/requirement_gate_test.go`（新建） | `TestMarkDoneGate_NoRetroOwnershipCheck`（AC-4.3）、`TestMarkDoneGate_ZeroACContainerUnchanged`（AC-4.5） |
| `internal/core/ac_gate_test.go`、`requirement_confirm_test.go`、`requirement_suggest_test.go`、`requirement_branch_test.go`、`requirement_delivery_test.go`、`requirement_expand_test.go` | 夹具补 `role=test` / 节点数与任务数断言 |
| `internal/api/requirement_delivery_test.go` | HTTP confirm / replace 夹具补 `role=test` 节点，任务数断言同步 |

## 给 TK-04（N3）的交接

1. **可直接在 `split_validate_test.go` 末尾追加** `TestSplitValidate_SevenOfFifteenOwnedRejected`（AC-1.2）
   与 `TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode`（AC-1.3），不要改 TK-02 已有用例。
   同文件已有 `missingIds` / `acItems` 可复用；`ac15_split.json` 夹具的 `partial`（1 张 test 票覆盖 7 条 +
   3 张实现票引用全部 15 条）应命中 `ErrAcceptanceOwnership` 且 `Missing` 恰为 8 条指定 id，
   `full` 版应 `err == nil`。注意实现票引用全部 15 条时 `cited` 齐全，故**不会**先被 `uncovered acceptance:` 拦下。
2. 本节点合入后，需求分支上已有 N2 的 `docs/CONTEXT.md`（`8611ddc`）；N3 只追加夹具/测试/报告，
   不碰产品代码。
3. 隔离环境人验按 design §6 走（`PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 go run ./cmd/pieqi`），
   确认页应出现 `acceptance not owned by any test ticket:` + 8 条 AC + 票级诊断；
   补一张 `role=test` 覆盖 8 条后通过；零 AC 需求仍显示原来的 blocked。

## 环境坑（后续票别再踩）

- 用 `GOTMPDIR=build/.gotmp go test ./internal/... -count=1` 会让 3 个既有用例转红：
  `TestCaptureBaseline_NonGitWorktree`、`TestCheckRunner_RerunLifecycle`、`TestJournalPath_IsUnderDataRoot`
  （外加 api 侧偶发 `TestAPI_P1_PreviewAttach`）。原因是临时目录被塞进工作区内、与 git/路径断言耦合。
  **跑单测用裸 `go test`，不带 GOTMPDIR 覆盖**；`build/.gotmp` 只用于 `go build` 出 exe。
- `go test ./internal/core -count=1` 约 95s、`./internal/...` 约 95s，耐心等完整输出再判绿，别看半截。

## 票级结论

- **TK-01：完成**。判据实现 + 18 处夹具同步修复；`uncovered acceptance:` 前缀不变、
  `errors.As(err, *ErrAcceptanceOwnership)` 可命中；全量单测无新增失败。
- **TK-02：完成**。14 个单测逐个 PASS；两入口结论一致、零 AC/全 deferred 文案不变、
  关单不回溯、`skip_ac_gate` 不绕过均已断言。
- **N1：已合入需求分支**（不推 main）。砂箱/测试无失败，无遗留阻断项。
