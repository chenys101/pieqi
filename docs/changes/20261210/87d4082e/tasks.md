# Split · R1 闸门口径一致：关单对称校验、testing 态、证据前置

> 章程 `ssdd-8` · 第 4 章（Split）· 需求 id `87d4082e-b338-413b-9e2a-a4131ecf4414`
> 上游：`docs/changes/20261210/87d4082e/design.md`（19 条 AC 的实现落点与验法）
> 落点：`docs/changes/20261210/87d4082e/tasks.md`
> 先拆票、再聚合节点；节点依赖由票的 `depends_on` 推出。

## 1. 票表

| 票号 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 关单两闸：新增 `requirement_gate.go`（`docACCountForGate` 复用 `ParseRequirementACs`、`evidenceRatioOf`、`checkMarkDoneGates`、测试缝 `readPlanDocForGate`）；`MarkDone` 在 `Update` 之前依次过文档对称校验与证据比例闸；`requirement_docs.go` 加 `ErrPlanDocNotGenerated` 哨兵并给读失败包路径；`api/requirement_docs.go:233` 改用 `errors.Is` | `internal/core/requirement_gate.go`（新）、`internal/core/requirement_issue.go`、`internal/core/requirement_docs.go`、`internal/api/requirement_docs.go`、`internal/core/requirement_markdone_gate_test.go`（新）、`internal/core/requirement_evidence_gate_test.go`（新） | — | AC-1.1, AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-1.6, AC-2.1, AC-2.2, AC-2.3 | `go test ./internal/core -run 'TestMarkDone'` 全绿（含 8 条闸门用例）；`go test ./internal/core -run 'TestEvidenceRatio'` 全绿；`go test ./internal/core` 无新失败 |
| **TK-02** | testing 状态机：`RequirementStatus` 加 `testing`；新增 `requirement_stage.go`（`RefreshAcceptanceStage`，目标态 = 全执行票终态且计划有 AC）；`completeTask` / `failTask` / `forceFailTask` 三处终态漏斗后调用；`OpenIssue:79` 与 `Promote:52` 的转正条件扩为 `draft 或 testing`；复用 TK-01 的文档 AC 数（仅库内 0 条时读） | `internal/model/requirement.go`、`internal/core/requirement_stage.go`（新）、`internal/core/task_runner.go`、`internal/core/requirement_issue.go`、`internal/core/requirement_promote.go`、`internal/core/requirement_testing_state_test.go`（新） | TK-01 | AC-3.1, AC-3.2, AC-3.3, AC-3.4, AC-3.5, AC-3.6 | `go test ./internal/core -run 'TestRequirement'` 全绿；`go test ./internal/core -run 'TestTesting'` 全绿；`go test ./internal/core -run 'TestContainerSkipsTesting'` 全绿；事件断言 `Type=status` 且 `Text` 含 `testing` |
| **TK-03** | 前端容纳 testing：联合类型加 `'testing'`，`statusLabel` 加 `testing: '验收中'`；补一条标签断言用例 | `web/src/types/requirement.ts`、`web/src/pages/RequirementsPage.vue`、`web/src/pages/RequirementsPage.spec.ts` | TK-02 | AC-3.7 | `cd web && npm run test -- RequirementsPage && npm run typecheck && npm run build`；断言 `statusLabel.testing === '验收中'`，typecheck 无 unknown status 报错 |
| **TK-04** | 隔离环境功能与端到端验收（UC-1/2/3）：独立 `PIEQI_HOME` + 独立端口起服务，覆盖零 AC 关单 409、导入后无证据 409、补证据 200、全票终态进 testing、开 Issue 回退 active、需求页显示「验收中」；逐 AC 出结论与证据，报告写「总评：PASS / FAIL」 | 运行环境（独立端口/数据目录）、`docs/changes/20261210/87d4082e/report-acceptance.md`（报告产物） | TK-01, TK-02, TK-03 | AC-1.1, AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-1.6, AC-2.1, AC-2.2, AC-2.3, AC-3.1, AC-3.2, AC-3.3, AC-3.4, AC-3.5, AC-3.6, AC-3.7 | 报告逐条给命令/响应/结论；关键断言：`POST /api/requirements/:id/done` → 409 且 body 含 `acceptance_not_imported`；导入后 → 409 且含 `证据比例不足`；补证据 → 200 且 `status=done`；全票终态 → `GET` 需求 `status=testing`；真机 1440 需求页显示「验收中」 |
| **TK-05** | UC-4 快照回归：按 `design.md` §4 夹具形态建 `req_ed5e2024_snapshot.json` 与 `req_b2c60d9e_snapshot.json`（脱敏），写回归用例断言两条需求 `can_mark_done=false` 且 b2c60d9e 关单被拒；跑全包回归 | `internal/core/requirement_gate_regression_test.go`（新）、`internal/core/testdata/req_ed5e2024_snapshot.json`（新）、`internal/core/testdata/req_b2c60d9e_snapshot.json`（新）、`docs/changes/20261210/87d4082e/report-regression.md`（报告产物） | TK-01, TK-02, TK-04 | AC-4.1, AC-4.2, AC-4.3 | `go test ./internal/core -run 'TestRegression'` 全绿（两条快照用例）；`go test ./internal/core` 退出码 0；报告逐条给结论与「总评：PASS / FAIL」 |
| **TK-06** | **验收链路缺陷修复（不是新功能）**：① `ParseAcceptanceReport` 只采信归属匹配的报告——头部「需求 id」或「对象：docs/changes/<slug>」与当前需求一致才参与，**无归属声明的一律不参与**，删掉「兼容历史报告」的 `best` 回退分支及编码该漏洞的旧断言；② `IngestAcceptanceResults` 以最新报告为准刷新证据，不再以「ref 相同」当唯一幂等键：报告修正为 FAIL 时清掉旧的 real 证据（否则手动 resolve 后旧证据把 AC 复活成绿），修正为 PASS 时覆盖为新证据；③ fixing 状态下修复票已被取消时，人工 resolve 必须真正落成 resolved（现网观测返回 200 但 Issue 仍 open），resolve 后 `Outcome.OpenIssues` 归零 | `internal/core/requirement_acceptance_result.go`、`internal/core/requirement_issue.go`、`internal/api/issues.go`、`internal/core/requirement_acceptance_result_test.go`、`internal/core/requirement_issue_test.go` | — | AC-2.1, AC-2.2, AC-2.3 | `go test ./internal/core -run 'TestParseAcceptanceReport'` 全绿（含别的需求报告 → 0 条被采纳）；`go test ./internal/core -run 'TestIngestAcceptanceResults'` 全绿（改报告重跑 → `EvidenceRef` 刷新、FAIL 清旧证据）；`go test ./internal/core -run 'TestResolveIssue'` 全绿（fix 票取消后 resolve 成功且 open_issues=0）；`go test ./internal/core` 无新失败 |

> 约定：TK-04 / TK-05 只做验收与测试资产（`*_test.go` 与 `testdata/`），不改产品代码；发现产品缺陷按 Issue 走自愈链，不在测试票里顺手改实现。

## 2. 节点表

| 节点 | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01 | 同一次改动、同一组文件（关单入口 + 闸门 + 文档读侧），拆开会出现「闸在、入口没接」的半成品 | `feat(requirement): 关单对称校验与证据比例闸` | backend |
| **N2** | TK-02 | testing 状态机是独立一层（模型 + 阶段刷新 + 三个终态漏斗 + 两处转正条件），与 N1 无文件重叠 | `feat(requirement): testing 验收态与自动回退` | backend |
| **N3** | TK-03 | 前端两行改动 + 一条标签用例，独立合入；放在 N2 后是为了让夹具与真实状态取值一致 | `feat(web): 需求状态展示 testing` | frontend |
| **N4** | TK-04 | 功能与端到端验收必须独立成节点：角色为 test，才有隔离验收与失败自愈链 | `test(requirement): R1 隔离环境验收（UC-1/2/3）` | test |
| **N5** | TK-05 | 回归快照与全包回归是全量验证，单独节点避免与功能验收混在一起判 | `test(requirement): R1 存量需求关单判据回归` | test |
| **N6** | TK-06 | 三条缺陷同属验收链路（报告采信 → 证据刷新 → Issue 关单），改的是同一组文件、同一批测试夹具；拆开会让「报告被采信」与「证据能刷新」互相等待 | `fix(requirement): 验收报告归属过滤、证据刷新与 Issue 手动 resolve` | backend |

## 3. 依赖图

```text
N1 (TK-01 关单闸)
  └─> N2 (TK-02 testing 态)
        └─> N3 (TK-03 前端展示)
              └─> N4 (TK-04 功能/端到端验收)
                    └─> N5 (TK-05 快照回归 + 全包回归)

N6 (TK-06 验收链路缺陷)  ← 无前置，可立即执行，与上面任一节点并行
```

- 票级依赖：TK-02 → TK-01（复用 `docACCountForGate`）；TK-03 → TK-02（标签取值以真实状态为准）；TK-04 → TK-01、TK-02、TK-03；TK-05 → TK-01、TK-02、TK-04（全包回归须在功能验收通过、代码冻结后跑）；TK-06 无依赖（`depends_on` 为空，今天验收暴露的缺陷可马上修）。
- 无环：主链单向递进，深度 5；N6 是独立入口，不指向任何节点，也不被任何节点指向。
- 并行度：主链串行 1；N6 可随时插入，与主链并行执行（但按仓库纪律，落同一需求分支时仍是先后合入，不并发改同一文件）。

## 4. AC 覆盖矩阵

| AC | 实现票 | 验收票 |
|---|---|---|
| AC-1.1 | TK-01 | TK-04 |
| AC-1.2 | TK-01 | TK-04 |
| AC-1.3 | TK-01 | TK-04 |
| AC-1.4 | TK-01 | TK-04 |
| AC-1.5 | TK-01 | TK-04 |
| AC-1.6 | TK-01 | TK-04 |
| AC-2.1 | TK-01、TK-06（证据链修复） | TK-04 |
| AC-2.2 | TK-01、TK-06（证据链修复） | TK-04 |
| AC-2.3 | TK-01、TK-06（证据链修复） | TK-04 |
| AC-3.1 | TK-02 | TK-04 |
| AC-3.2 | TK-02 | TK-04 |
| AC-3.3 | TK-02 | TK-04 |
| AC-3.4 | TK-02 | TK-04 |
| AC-3.5 | TK-02 | TK-04 |
| AC-3.6 | TK-02 | TK-04 |
| AC-3.7 | TK-03 | TK-04 |
| AC-4.1 | —（纯派生，无产品改动） | TK-05 |
| AC-4.2 | —（依赖 TK-01 的关单闸） | TK-05 |
| AC-4.3 | —（全包回归） | TK-05 |

**覆盖统计：19 / 19 条 AC 至少被一张票的 `covers_ac` 引用，缺口 0。** 其中 AC-4.1 / AC-4.3 没有实现票：它们验证的是「不改坏」，产物是测试资产与报告，由 TK-05 承接。TK-06 是验收链路缺陷修复，`covers_ac` 定向 AC-2.1 / AC-2.2 / AC-2.3（证据可信与可刷新），不新开 AC、不改第 2 章。

## 5. 执行顺序与并行度

| 顺序 | 节点 | 前置条件 | 完成判据 |
|---|---|---|---|
| 0 | N6 | 无（可立即执行） | TK-06 三组单测全绿：无归属报告 0 条被采纳、改报告后 `EvidenceRef` 刷新、fix 票取消后 resolve 成功且 open_issues=0 |
| 1 | N1 | 无 | TK-01 定向单测全绿，`go test ./internal/core` 无新失败 |
| 2 | N2 | N1 合入（复用文档 AC 数） | TK-02 六条状态用例全绿 |
| 3 | N3 | N2 合入 | 前端 `test` + `typecheck` + `build` 全绿 |
| 4 | N4 | N1/N2/N3 合入，分支可检出 | 隔离环境逐 AC 有结论，报告「总评：PASS」 |
| 5 | N5 | N4 PASS，代码冻结 | 两条回归断言为 false、全包退出码 0，报告「总评：PASS」 |

- 并行度：主链（N1→N5）串行 1；N6 独立，可与主链任一节点并行开工。
- 合入顺序：N6 与主链有文件交集（`requirement_issue.go`、`requirement_acceptance_result.go`），先合入的一方先跑 `go test ./internal/core`，后合入的一方负责解冲突并复跑，不并发强推同一分支。
- 失败处理：N4 / N5 FAIL → 自动开 blocker Issue（钉失败 AC）→ 建 fix 票 → 重验；实现票不自行改 AC 或关闭 Issue。N6 自身失败按普通实现票处理（单测红即未完成）。

## 6. 拆不动的阻断项

| # | 事项 | 现状 | 处理 |
|---|---|---|---|
| B-1 | AC-1.5 的「存在但读失败」无法用真实 IO 稳定构造 | `design.md` §2.3 已定测试缝 `readPlanDocForGate` | 无阻断；TK-01 按设计实现并说明该缝只用于测试 |
| B-2 | TK-05 的夹具保真度：必须反映 ed5e2024（AC-3.4 red + 1 open issue）与 b2c60d9e（22 条 pending 无证据）的真实形态 | 两需求数据在运行库 `~/.pieqi/tasks/pieqi.db`，本工作区不可读 | TK-05 以只读方式导出这两条需求的 AC/Issue/票字段并脱敏落成夹具；若字段与描述不符，以实际导出为准并在报告里写明差异，不改 AC 措辞 |
| B-3 | AC-1.1 的 HTTP 409 不在 core 单测中断言 | `api/issues.go:165-171` 既有映射：MarkDone 任何错误 → 409，not found → 404 | TK-01 单测断言错误串；TK-04 在隔离环境用真实 HTTP 复核 409 |
| B-4 | TK-03 的 `npm run build` 会改动 `web/dist` | 前端改动必须先 build 才能被 Go embed（AGENTS 硬规则 2） | 按序执行；N4 起服务前确认 dist 已更新，不把旧 dist 带进验收 |
| B-5 | testing 状态在旧二进制上的回滚影响 | `design.md` §5 已记录：未知串按非终态处理，重复检测会漏 | 不在本轮写回滚脚本；发布说明注明「testing 需求回滚前手工改回 active」 |

> 无「评审既有文档」类执行票：UC-4 的结论来自已定口径（两条需求的 `can_mark_done` 必须为 false），TK-05 只负责落夹具、写用例、出报告，不做判断。
