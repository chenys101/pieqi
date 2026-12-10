# Requirement · R1 闸门口径一致：关单对称校验、testing 态、证据前置

> 章程 `ssdd-8` · 第 2 章（Requirement）· 需求 id `87d4082e-b338-413b-9e2a-a4131ecf4414`
> 上游：`docs/changes/20261210/87d4082e/intent.md`（I-1～I-4，§8 U-1～U-10 已按用户口径定稿）
> 落点：`docs/changes/20261210/87d4082e/requirement.md`
> 本章只写产品行为与验收标准：不写实现方案、不拆票。
> **不含「评审既有文档」结论表**：诉求对象是代码行为；ADR-0021 / CONTEXT 是上游约束而非待评审对象，其与需求的交界已在 `intent.md` §4.1、§8 收敛（testing 仅对 `docACCount>0` 生效）。

## 1. 口径与约束

- **文档 AC 数口径**：`docACCount` 由 `ParseRequirementACs`（`internal/core/requirement_ac_import.go:65`）解析 `requirement.md` 得出，**与「导入验收项」同源**；含 deferred AC、含未挂 UC 的游离 AC。
- **对称校验范围**：只拦「文档有 AC、库内一条都没有」（`docACCount>0 && len(Acceptance)==0`）。**部分导入不拦**——拆票闸门已按 coverage 逐条强制覆盖，关单侧再做条数全等会与「合并导入保留 orphans」的策略打架。
- **文档缺失与读取失败分档**：`requirement.md` **不存在** = 合法历史状态，按 `docACCount=0` 放行；**存在但读取失败**（IO / 权限 / 解析异常）= 拒绝关单并报错，错误信息带文档路径与底层原因，不许静默归零（`intent.md` U-5/U-6）。
- **证据口径**：分母 = 非 deferred AC 条数；分子 = 其中 `acHasEvidence` 为真（`EvidenceKind=real` 或人验 pass）的条数；阈值 **100%**（`intent.md` U-1）。全为 deferred 时分母为 0，比例视为通过。
- **闸门层级**：文档对称校验与证据比例闸都在 `MarkDone`（需求关单）入口；不在单张 test 票完成时判（`intent.md` U-3）。
- **testing 进入条件**：`docACCount>0` 且该需求下**全部执行票进入终态**（`completed / failed / cancelled`）；`planned / pending / running / waiting_input` 任一存在则不进。meta 票（拆分建议、AC 起草）不计入；fix / reverify 属执行票，计入（`intent.md` U-4）。
- **testing 语义**：仅表示「活干完了、等人验收」，**不参与**关单放行判断；放行仍只看 `CanMarkDone`。
- **testing 回退**：处于 testing 时若有新票入图或新开 Issue，状态回退 `active`（`intent.md` U-7）。
- **容器需求**：`docACCount=0` 的需求全部票终态后**不进 testing**（ADR-0021 §2.4 / 已决问题 2），关单路径保持现状。
- **错误暴露**：沿用 `{"error": "..."}` 字符串，不新增结构化 `error_code` 字段（`intent.md` U-8）；`acceptance_not_imported` 与「证据比例不足」以固定子串出现在文案前缀，便于断言与用户定位。
- **兼容**：存量 `draft / active / done / cancelled` 语义不变；`testing` 只增不改；已 `done / cancelled` 的需求不被本轮回写。
- **权限**：沿用现有 admin 路由（`POST /api/requirements/:id/done`），不新增权限点。
- **容量**：无新增存储与索引；状态复用 `Requirement.Status`，事件复用 `ReqEventStatus`。

## 2. UserCase

### UC-1 文档有 AC 而库内未导入时拒绝关单

- 角色：管理员（需求页点「标记完成」）。
- 触发与前置：需求 `requirement.md` 已存在且能解析出 N 条 AC；用户对需求执行关单。
- 主流程：1) 读取 `requirement.md` 数出 `docACCount` 2) 与 `len(req.Acceptance)` 比对 3) 库内为 0 则拒绝并提示先「导入验收项」 4) 导入后再关单，本闸放行，继续走既有 `CanMarkDone` 判据。
- 分支与异常：文档不存在 → 按 0 条放行；文档存在但读失败 → 拒绝并报路径与原因；文档 0 条 AC → 不触发本闸，按容器需求走；部分导入（如 22 条导入 3 条）→ 本闸不拦。
- 对应诉求：I-1、I-4。

- **AC-1.1** 文档有 22 条 AC、库内 0 条时关单返回 409，错误文案含 acceptance_not_imported。

  - 验法：`go test ./internal/core -run TestMarkDoneRejectsZeroImportedAC`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_markdone_gate_test.go`
  - assert：`resp.status === 409 && resp.error.includes('acceptance_not_imported')`

- **AC-1.2** 同一需求导入 22 条 AC 且证据齐备、无开放 Issue 后关单成功，错误文案不再出现 acceptance_not_imported。

  - 验法：`go test ./internal/core -run TestMarkDoneAfterImportPasses`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_markdone_gate_test.go`
  - assert：`result.status === 'done' && !lastError.includes('acceptance_not_imported')`

- **AC-1.3** 文档确实 0 条 AC 的容器需求在无开放 Issue 时可关单，返回 done。

  - 验法：`go test ./internal/core -run TestMarkDoneContainerNoDocAC`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_markdone_gate_test.go`
  - assert：`result.status === 'done'`

- **AC-1.4** requirement.md 不存在时关单不被对称校验拦截，容器需求语义下返回 done。

  - 验法：`go test ./internal/core -run TestMarkDoneMissingDocAllowed`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_markdone_gate_test.go`
  - assert：`result.status === 'done' && !lastError.includes('acceptance_not_imported')`

- **AC-1.5** requirement.md 存在但读取失败时关单被拒，错误文案同时含该文档路径与底层失败原因。

  - 验法：`go test ./internal/core -run TestMarkDoneDocReadErrorFailClosed`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_markdone_gate_test.go`
  - assert：`result === null && lastError.includes('requirement.md') && lastError.includes('read')`

- **AC-1.6** 文档 22 条、库内已导入 3 条（非零）时，本闸不返回 acceptance_not_imported，拒绝与否只由既有证据与 Issue 判据决定。

  - 验法：`go test ./internal/core -run TestMarkDonePartialImportNotThisGate`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_markdone_gate_test.go`
  - assert：`!lastError.includes('acceptance_not_imported')`

### UC-2 证据不足时拒绝关单

- 角色：管理员（需求页点「标记完成」）。
- 触发与前置：AC 已导入（库内有 N 条非 deferred AC）；用户执行关单。
- 主流程：1) 统计非 deferred AC 条数作分母 2) 统计其中有证据（real 或人验 pass）的条数作分子 3) 比例不足 100% 则拒绝，文案给出分子/分母与前若干缺失 AC id 4) 补齐后再次关单成功。
- 分支与异常：全为 deferred → 分母 0，本闸放行；有开放 Issue 导致 AC 判红 → 仍由 `CanMarkDone` 拒绝，本闸不替代它；证据分级为 adapted / none → 不算有证据。
- 对应诉求：I-2。

- **AC-2.1** 22 条非 deferred AC 全部无证据时关单被拒，错误文案含「证据比例不足」与 0/22。

  - 验法：`go test ./internal/core -run TestMarkDoneRejectsMissingEvidence`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_evidence_gate_test.go`
  - assert：`lastError.includes('证据比例不足') && lastError.includes('0/22')`

- **AC-2.2** 补齐全部证据（real 证据或人验 pass 任一）且无开放 Issue 后关单成功。

  - 验法：`go test ./internal/core -run TestMarkDoneEvidenceComplete`
  - reach：`internal/core/requirement_issue.go MarkDone`
  - probe：`internal/core/requirement_evidence_gate_test.go`
  - assert：`result.status === 'done'`

- **AC-2.3** 1 条 deferred 加 1 条有证据的 AC 时证据比例为 1/1，本闸放行。

  - 验法：`go test ./internal/core -run TestEvidenceRatioSkipsDeferred`
  - reach：`internal/core/requirement_outcome.go effectiveEvidenceKind`
  - probe：`internal/core/requirement_evidence_gate_test.go`
  - assert：`ratio.denominator === 1 && ratio.numerator === 1`

### UC-3 全部票终态后需求进入 testing

- 角色：系统（任务完成回流）；管理员观察状态。
- 触发与前置：需求已有确认过的图与执行票；某张票进入终态后触发聚合。
- 主流程：1) 排除 meta 票后取该需求全部执行票 2) 全部为终态且文档 AC 数大于 0 3) 需求状态写为 testing 并记一条状态事件 4) 人关单后转 done。
- 分支与异常：仍有未终态票 → 保持 active；meta 票活跃 → 不影响进入；容器需求 → 不进 testing；testing 中新票入图或新开 Issue → 回退 active；进入 testing 不改变 `can_mark_done` 的任何判据。
- 对应诉求：I-3。

- **AC-3.1** 全部执行票进入终态后需求状态变为 testing，并写一条含 testing 的状态事件。

  - 验法：`go test ./internal/core -run TestRequirementEntersTesting`
  - reach：`internal/core/requirement_issue.go OnTaskCompleted`
  - probe：`internal/core/requirement_testing_state_test.go`
  - assert：`req.status === 'testing' && events.some(e => e.kind === 'status' && e.detail.includes('testing'))`

- **AC-3.2** 需求下仍有 running 或 planned 或 waiting_input 或 pending 票时，状态保持 active 不进入 testing。

  - 验法：`go test ./internal/core -run TestRequirementStaysActiveWithOpenTasks`
  - reach：`internal/core/requirement_issue.go OnTaskCompleted`
  - probe：`internal/core/requirement_testing_state_test.go`
  - assert：`req.status === 'active'`

- **AC-3.3** 需求下存在活跃的拆分建议票或 AC 起草票时，只要执行票全部终态，仍进入 testing。

  - 验法：`go test ./internal/core -run TestTestingIgnoresMetaTasks`
  - reach：`internal/core/requirement_issue.go OnTaskCompleted`
  - probe：`internal/core/requirement_testing_state_test.go`
  - assert：`req.status === 'testing'`

- **AC-3.4** 文档 0 条 AC 的容器需求全部票终态后状态保持 active，不进入 testing。

  - 验法：`go test ./internal/core -run TestContainerSkipsTesting`
  - reach：`internal/core/requirement_issue.go OnTaskCompleted`
  - probe：`internal/core/requirement_testing_state_test.go`
  - assert：`req.status === 'active'`

- **AC-3.5** 需求处于 testing 且证据不足时 can_mark_done 仍为 false，关单仍被拒。

  - 验法：`go test ./internal/core -run TestTestingDoesNotBypassCanMarkDone`
  - reach：`internal/core/requirement_outcome.go DeriveRequirementOutcome`
  - probe：`internal/core/requirement_testing_state_test.go`
  - assert：`outcome.can_mark_done === false && lastError !== ''`

- **AC-3.6** 需求处于 testing 时新票入图或新开 Issue，状态回退 active。

  - 验法：`go test ./internal/core -run TestTestingRevertsOnNewWork`
  - reach：`internal/core/requirement_issue.go OpenIssue`
  - probe：`internal/core/requirement_testing_state_test.go`
  - assert：`req.status === 'active'`

- **AC-3.7** 需求页把 testing 显示为「验收中」文案，不显示原始英文串。

  - 验法：`cd web && npm run test -- RequirementsPage`
  - reach：`web/src/pages/RequirementsPage.vue`
  - probe：`web/src/pages/RequirementsPage.vue`、`web/src/pages/RequirementsPage.spec.ts`
  - assert：`labels.testing === '验收中'`

### UC-4 现有需求的关单判据不回归

- 角色：管理员 / 发布验证人。
- 触发与前置：R1 改动就绪；以 ed5e2024 与 b2c60d9e 两条真实需求的数据快照为夹具。
- 主流程：1) 加载两条需求快照（AC / Issue / 票）2) 跑关单派生与关单命令 3) 断言两条需求的 can_mark_done 仍为 false 4) 跑 `internal/core` 既有测试全绿。
- 分支与异常：快照缺失 → 测试失败并指出缺哪个夹具，不得静默跳过；快照里的文档读取按 UC-1 口径处理。
- 对应诉求：I-4。

- **AC-4.1** 以 ed5e2024 快照（AC-3.4 为 red、1 个开放 Issue）运行派生时 can_mark_done 为 false。

  - 验法：`go test ./internal/core -run TestRegressionEd5e2024Blocked`
  - reach：`internal/core/requirement_outcome.go DeriveRequirementOutcome`
  - probe：`internal/core/requirement_gate_regression_test.go`、`internal/core/testdata/req_ed5e2024_snapshot.json`
  - assert：`outcome.can_mark_done === false`

- **AC-4.2** 以 b2c60d9e 快照（22 条 pending、无证据）运行派生时 can_mark_done 为 false，关单被拒。

  - 验法：`go test ./internal/core -run TestRegressionB2c60d9eBlocked`
  - reach：`internal/core/requirement_outcome.go DeriveRequirementOutcome`
  - probe：`internal/core/requirement_gate_regression_test.go`、`internal/core/testdata/req_b2c60d9e_snapshot.json`
  - assert：`outcome.can_mark_done === false && lastError !== ''`

- **AC-4.3** internal/core 包既有测试全部通过，无既有用例因新增闸门或 testing 状态而失败。

  - 验法：`go test ./internal/core`
  - reach：`internal/core`
  - probe：`internal/core/requirement_issue_test.go`、`internal/core/requirement_outcome_test.go`
  - assert：`exitCode === 0`

## 3. 追溯矩阵

| 诉求 | UC | AC |
|---|---|---|
| I-1 关单对称校验 | UC-1 | AC-1.1、AC-1.2、AC-1.4、AC-1.5、AC-1.6 |
| I-2 证据比例前置 | UC-2 | AC-2.1、AC-2.2、AC-2.3 |
| I-3 testing 态 | UC-3 | AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-3.5、AC-3.6、AC-3.7 |
| I-4 容器路径与存量不回归 | UC-1、UC-4 | AC-1.3、AC-4.1、AC-4.2、AC-4.3 |

## 4. 未定问题

| # | 问题 | 本章口径 | 什么情况下要改 |
|---|---|---|---|
| Q-1 | 部分导入（22 条导入 3 条）是否也要拦 | **不拦**（AC-1.6）；理由：拆票 coverage 闸已逐条强制，关单只防「一条都没导入」 | 若发现「导入 1 条即可绕过证据分母」的滥用，升级为「条数全等」 |
| Q-2 | 证据全部为 adapted 时算不算过 | **不算**（沿用 `acHasEvidence`：real / human 才算），错误文案会显示 0/N | 若人验/环境适配场景成为主流，需在证据分级层改，不在本闸 |
| Q-3 | testing 停留过久是否要超时提醒 | **本期不做**；仅记录状态事件供复盘 | 若出现长期挂 testing 无人关单，另立提醒需求 |
| Q-4 | UC-4 快照从哪里取 | **提交为测试夹具**（脱敏后的 AC / Issue / 票字段），不连真实库 | 若快照与真实数据漂移导致误判，改为导出脚本 + 版本号校验 |
| Q-5 | testing 是否出现在仪表盘统计分母 | **不特殊处理**：沿用 `DeriveRequirementMetrics` 的活跃口径，testing 不是终态 | 若指标要区分「执行时长 / 验收等待时长」，另立需求扩指标 |
