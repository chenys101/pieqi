# Test Report · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 票号 TK-04（节点 N3 · role=test）· 需求分支 `feature/20261211/0802cf94`
> 结论：18 条 AC 全部 PASS；本票不改产品代码，只交付夹具、两例夹具驱动测试与验收证据。

## 1. 交付物

| 文件 | 性质 | 说明 |
|---|---|---|
| `internal/core/testdata/ac15_split.json` | 新建 · 夹具 | 需求 15 条 AC；`partial` = 3 张实现票引用全部 15 条 + 1 张 test 票只覆盖 7 条；`full` = 同组节点 + 1 张 test 票覆盖剩余 8 条 |
| `internal/core/split_validate_test.go` | 追加 · 测试 | 仅新增 `TestSplitValidate_SevenOfFifteenOwnedRejected`、`TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode` 两例；未改既有用例 |
| `docs/changes/20261211/0802cf94/report-test.md` | 新建 · 报告 | 本文件 |

夹具中缺失的 8 条固定为 `AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-3.1, AC-3.3, AC-4.1, AC-4.5`；其余 7 条（`AC-1.1, AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-3.2, AC-3.4`）由 partial 的 test 票负责。两组节点只差最后一张 test 票，拒绝/放行的唯一变量是「有没有 test 票负责」。

## 2. 验收环境

- 单元测试：`go test ./internal/core`，Go 1.25，工作区 `d:/code/go/pieqi/.worktrees/5bcda768-df13-440a-96dd-35f08ad3c0e5`。
- 隔离运行：`PIEQI_HOME=build/e2e-iso/home`、`PIEQI_CONFIG=build/e2e-iso/config.yaml`、`PIEQI_SERVER_PORT=3100`、`PIEQI_CHANNELS_LARK_ENABLED=false`；`project_path` 为 `build/e2e-iso/repo`（独立 git 仓），未占用产品实例 :3000。
- 前端先行构建 `cd web && npm install && npm run build`（`web/dist` 供 `//go:embed`），随后 `go run ./cmd/pieqi` 起隔离服务。
- 服务日志出现 `pieqi/main.go:731 pieqi starting {"addr": ":3100"}`；`GET /api/tasks` 返回 200，`GET /` 返回 200（2785 bytes），证明嵌入前端可用。

## 3. 逐条 AC 结论

| AC | 结论 | 证据 |
|---|---|---|
| AC-1.1 | PASS | `go test ./internal/core -run '^TestValidateSplitProposal_UncoveredAC$' -count=1` → rc=0，`--- PASS`，`ok pieqi/internal/core 0.355s`；用例断言错误以 `uncovered acceptance:` 开头且含 `ac1` |
| AC-1.2 | PASS | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedRejected$' -count=1` → rc=0，`--- PASS`，`ok 0.538s`；夹具 15 条 AC、test 只覆盖 7 条，`ErrAcceptanceOwnership.Missing` 恰为 8 条：`AC-1.2,AC-1.3,AC-1.4,AC-1.5,AC-3.1,AC-3.3,AC-4.1,AC-4.5` |
| AC-1.3 | PASS | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode$' -count=1` → rc=0，`--- PASS`，`ok 0.413s`；先断言 partial 被拒，再断言 full（补 test 票覆盖 8 条）`err == nil` |
| AC-1.4 | PASS | `go test ./internal/core -run '^TestValidateSplitProposal_UncoveredAC$' -count=1` → rc=0，`--- PASS`，`ok 0.415s`；同一用例后半段以 `errors.As(err, *ErrAcceptanceOwnership)` 命中「无 test 负责」，且前缀不是 `uncovered acceptance:`，与「无人引用」可区分 |
| AC-1.5 | PASS | `go test ./internal/core -run '^TestSplitValidate_MissingListCompleteAndStable$' -count=1` → rc=0，`--- PASS`，`ok 0.430s`；15 条全缺不截断、升序、两次校验列表深比较相等，错误含 `AC-15` |
| AC-2.1 | PASS | `go test ./internal/core -run '^TestSplitValidate_NonTestRolesDoNotOwn$' -count=1` → rc=0，`--- PASS`，`ok 0.404s`；design/review/fix 三张票引用后仍被拒并点名 `AC-2.1` |
| AC-2.2 | PASS | `go test ./internal/core -run '^TestSplitValidate_EmptyRoleDoesNotOwn$' -count=1` → rc=0，`--- PASS`，`ok 0.400s`；`Role:""` 引用仍被拒并点名 `AC-2.2` |
| AC-2.3 | PASS | `go test ./internal/core -run '^TestSplitValidate_DeferredACNeedsNoOwner$' -count=1` → rc=0，`--- PASS`，`ok 0.477s`；deferred AC 无人引用时 `err == nil` |
| AC-2.4 | PASS | `go test ./internal/core -run '^TestSplitValidate_MultipleTestOwnersAllowed$' -count=1` → rc=0，`--- PASS`，`ok 0.427s`；两张 test 票共管同一 AC 通过 |
| AC-3.1 | PASS | `go test ./internal/core -run '^TestExpandValidate_ExistingTestTaskCounts$' -count=1` → rc=0，`--- PASS`，`ok 0.344s`；已有 role=test 任务计入负责，提案只含实现节点仍 `err == nil` |
| AC-3.2 | PASS | `go test ./internal/core -run '^TestExpandValidate_ExistingImplementOnlyRejected$' -count=1` → rc=0，`--- PASS`，`ok 0.436s`；已有实现任务不计负责，`Missing` 含 `AC-3.2` |
| AC-3.3 | PASS | `go test ./internal/core -run '^TestSplitAndExpand_AgreeOnOwnership$' -count=1` → rc=0，`--- PASS`，`ok 0.441s`；两子例（都拒 / 都通过）两入口结论一致，`Missing` 深比较相等 |
| AC-3.4 | PASS | `go test ./internal/core -run '^TestExpandValidate_LegacyNonTestCitingTicketsNamedInError$' -count=1` → rc=0，`--- PASS`，`ok 0.435s`；错误文本含 `task-legacy`、`role=""`、`not a test`、`AC-1.1` |
| AC-4.1 | PASS | `go test ./internal/core -run '^TestSplitValidate_ZeroACPathUnchanged$' -count=1` → rc=0，`--- PASS`，`ok 0.399s`；仍 `ErrAcceptanceRequired`，文本含 `no acceptance` 且不含 `test ticket` |
| AC-4.2 | PASS | `go test ./internal/core -run '^TestSplitValidate_AllDeferredPathUnchanged$' -count=1` → rc=0，`--- PASS`，`ok 0.407s`；`AllDeferred == true`，文案含 `every item is deferred`，不含 `test ticket` |
| AC-4.3 | PASS | `go test ./internal/core -run '^TestMarkDoneGate_NoRetroOwnershipCheck$' -count=1` → rc=0，`--- PASS`，`ok 0.520s`；关单仍报 `证据比例不足`，不含 `test ticket`，不回溯 |
| AC-4.4 | PASS | `go test ./internal/core -run '^TestSplitValidate_OwnershipNotBypassedBySkipACGate$' -count=1` → rc=0，`--- PASS`，`ok 0.536s`；`SkipACGate:true` 仍返回 `ErrAcceptanceOwnership` |
| AC-4.5 | PASS | `go test ./internal/core -run '^TestMarkDoneGate_ZeroACContainerUnchanged$' -count=1` → rc=0，`--- PASS`，`ok 0.538s`；零 AC 容器关单 `err == nil`，status=done |

合成回归：

```text
go test ./internal/core -run '^(TestSplitValidate_|TestExpandValidate_|TestSplitAndExpand_|TestMarkDoneGate_|TestACGate_|TestValidateSplitProposal_)' -count=1
→ 27 个用例（含 2 个子例）全 PASS，ok pieqi/internal/core 0.784s

go test ./internal/core -count=1
→ ok pieqi/internal/core 83.333s
```

## 4. 隔离环境人验（design §6 四步）

隔离服务 `:3100`，请求均走 `127.0.0.1`，产品实例 `:3000` 未启动、未被占用。

| 步骤 | 操作 | 结果 |
|---|---|---|
| 1 | `POST /api/requirements` 建需求并导入夹具 15 条 AC | 201，`id=9973ab98-...`，`ac=15` |
| 2 | `PUT /api/requirements/:id/proposal` 提交 partial（test 只覆盖 7 条） | 400，`acceptance not owned by any test ticket: AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-3.1, AC-3.3, AC-4.1, AC-4.5`，并逐条列出 `impl-backend-1`、`impl-backend-2`、`impl-frontend` 三张 `role="backend"`/`"frontend"` 票「covers 但 is not a test ticket」 |
| 3 | `PUT /api/requirements/:id/proposal` 提交 full（补 test 票覆盖剩余 8 条） | 200，返回暂存提案（`id=cddb8147-...`） |
| 4 | 建零 AC 需求后 `PUT .../proposal` 提交仅实现节点 | 400，`requirement has no acceptance: add at least one verifiable AC before splitting`（零 AC 原结论不变） |

该四步同时验证了错误文案的可操作性：缺失 AC 全量、票级诊断（票 id + role 原值）直接出现在 API 响应里，作者可据此补 test 票或补正历史票角色。

## 5. 改动面核验

```text
git status --porcelain
 M internal/core/split_validate_test.go
?? internal/core/testdata/ac15_split.json

git diff --stat
 internal/core/split_validate_test.go | 80 ++++++++++++++++++++++++++++++++++++
```

加上本报告后，改动仅落在 `internal/core/testdata/`、`internal/core/*_test.go`、`docs/changes/`；不含任何产品代码文件（`split_validate.go`、`requirement_*.go` 等零改动），符合 test 票约束。`web/dist`、`build/e2e-iso` 均为 gitignored 构建/验收产物，不入仓。

## 6. 偏差与观察（不影响结论）

- design §6 给 AC-1.1 的验法写的是 `^TestSplitValidate_NoCitationRejected$`、AC-1.4 写的是 `^TestSplitValidate_OwnershipErrorDistinctFromCitation$`；这两个名字在 TK-01/TK-02 落地后并不存在。两条 AC 的断言实际由既有 `TestValidateSplitProposal_UncoveredAC` 覆盖（前缀断言 + `errors.As` 类型区分），本报告按真实用例取证；未为凑名字新增用例，因为 TK-04 的范围限定为两例夹具测试。建议在后续文档维护中把 design §6 的这两个命令名改成真实用例名，避免后人按名字跑到 `[no tests to run]` 的空绿。**该建议已执行**：design §6 的 AC-1.1 / AC-1.4 行已改用 `^TestValidateSplitProposal_UncoveredAC$`，并在 AC-1.4 的观察点注明由同一用例后半段覆盖，见 89a2dbd。
- 全量 `go test ./internal/...` 在 `GOTMPDIR` 指向工作区内时，`internal/core` 的 3 个用例会因 `t.TempDir()` 落在 git 工作区内而误判（非 git 目录、路径分隔符、`sh` 崩溃），`internal/api` 的 2 个用例并发跑时抖动；去掉 `GOTMPDIR` 后 `internal/core` 整包 PASS，`internal/api` 两例单独重跑均 `ok 1.718s`。均为环境/并发问题，与本票改动无关，也不涉及本需求的判据。

总评：PASS
