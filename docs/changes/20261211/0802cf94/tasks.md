# Split · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 章程 `ssdd-8` · 第 4 章（Split）· 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 输入：`design.md`（§3 选定方案 A、§4 逐条验法、§5.4 受影响夹具）
> 落点：`docs/changes/20261211/0802cf94/tasks.md`
> 先拆票、再聚合节点；票的 `验法` 全部摘自 design §4，不另编一套。

## 0. 拆票口径

- 4 张票、3 个节点。**没有「评审既有文档」类票**：本需求的判断全部在第 1–3 章完成，执行期只落笔。
- TK-03 是文档票，只做「写入已定结论 + 提交合入」，不含判断。
- 实现票的 Done 只到定向单测；端到端验收单独成 TK-04，放进角色为 `test` 的 N3。
- 本需求自己的规划里，验收责任由 TK-04 承担——与它要实现的规则同构（实现票引用、test 票负责）。

## 1. 票表

| 票号 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 在 `checkACCoverage` 内抽出 `collectACCoverage`（`need/cited/owned` 一次算齐），按「引用缺失 → 负责缺失」顺序两判；新增 `ErrAcceptanceOwnership`（`acceptance not owned by any test ticket: <ids>` + 补票指引），`need` 排序保证报错稳定；同步修 5 处会转红的既有夹具 | `internal/core/split_validate.go`、`internal/core/split_validate_test.go`、`internal/core/ac_gate_test.go`、`internal/core/requirement_confirm_test.go`、`internal/core/requirement_suggest_test.go` | — | AC-1.1, AC-1.4 | `go test ./internal/core -count=1` 全绿（含修好的夹具）；`go test ./internal/... -count=1` 无新增失败 |
| **TK-02** | 为两条判据补 14 个正反用例：15 条 AC 只有 7 条有 test 负责、补齐后通过、缺失列表全量与稳定、非 test 角色/空角色不计、deferred 免负责、多 test 票共管、expand 计数已有 test 任务与仅实现任务的拒绝、两入口结论一致、零 AC 与全 deferred 文案不变、关单不回溯、`skip_ac_gate` 不绕过 | `internal/core/split_validate_test.go`、`internal/core/requirement_gate_test.go`（新建） | TK-01 | AC-1.2, AC-1.3, AC-1.5, AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-3.1, AC-3.2, AC-3.3, AC-4.1, AC-4.2, AC-4.3, AC-4.4 | `go test ./internal/core -run '^(TestSplitValidate_\|TestExpandValidate_\|TestSplitAndExpand_\|TestMarkDoneGate_)' -count=1` 退出码 0，14 个用例逐个 PASS |
| **TK-03** | 在 CONTEXT 的 Acceptance Item / AC 词条后补两句「引用 vs 负责」：任意角色引用 `covers_ac` 只表达范围，验收责任只认 `role=test`；并把本需求的闸门行为指向 `split_validate.go` | `docs/CONTEXT.md` | — | — | `grep -n "引用 vs 负责\|role=test" docs/CONTEXT.md` 命中新增两行；`git diff --stat` 仅该文件 |
| **TK-04** | 在隔离环境（独立 `PIEQI_HOME` + `PIEQI_SERVER_PORT=3100`）起服务，按 design §4 的人验 4 步走完：8 条缺口被点名 → 补 test 票后通过 → 零 AC 文案不变；逐条 AC 出报告并给「总评：PASS / FAIL」 | `docs/changes/20261211/0802cf94/report-test.md`（新建）、隔离运行目录 | TK-01, TK-02, TK-03 | AC-1.1, AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-3.1, AC-3.2, AC-3.3, AC-4.1, AC-4.2, AC-4.3, AC-4.4 | `PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 go run ./cmd/pieqi` + 确认页实测；报告含 16 条 AC 逐条结论与「总评：PASS」，附请求/错误原文 |

## 2. 节点表

| 节点 | 票 | 为什么合 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01, TK-02 | 同一判据函数与其单测，改判据与补用例必须同 PR，否则主分支单测先红；TK-02 依赖 TK-01，节点内串行 | `feat(core): 拆票闸门要求每条 AC 有 test 票负责验收` | backend |
| **N2** | TK-03 | 只动 `docs/CONTEXT.md`，与代码无耦合，可并行；单独成一个文档 PR 便于 review | `docs(context): 补「引用 vs 负责」术语` | design |
| **N3** | TK-04 | 隔离环境端到端验收与报告，角色必须是 test 才挂功能测纪律与自愈链；不塞进 N1 | `test(20261211/0802cf94): 隔离环境验收报告` | test |

## 3. 依赖图

```text
票级：
  TK-01 ──> TK-02 ──┐
                    ├──> TK-04
  TK-03 ────────────┘

节点级：
  N1 (TK-01, TK-02) ──┐
                      ├──> N3 (TK-04)
  N2 (TK-03) ─────────┘
```

- 无环：N1 → N3、N2 → N3；TK-01 → TK-02 → TK-04、TK-03 → TK-04。
- 节点依赖由票的 `depends_on` 推出，未手写额外边。

## 4. AC 覆盖矩阵

| AC | 实现/落笔票 | 验收负责票（test） |
|---|---|---|
| AC-1.1 | TK-01 | TK-04 |
| AC-1.2 | TK-02 | TK-04 |
| AC-1.3 | TK-02 | TK-04 |
| AC-1.4 | TK-01 | TK-04 |
| AC-1.5 | TK-02 | TK-04 |
| AC-2.1 | TK-02 | TK-04 |
| AC-2.2 | TK-02 | TK-04 |
| AC-2.3 | TK-02 | TK-04 |
| AC-2.4 | TK-02 | TK-04 |
| AC-3.1 | TK-02 | TK-04 |
| AC-3.2 | TK-02 | TK-04 |
| AC-3.3 | TK-02 | TK-04 |
| AC-4.1 | TK-02 | TK-04 |
| AC-4.2 | TK-02 | TK-04 |
| AC-4.3 | TK-02 | TK-04 |
| AC-4.4 | TK-02 | TK-04 |

- 16 条 AC 全部至少被一票覆盖；其中验收责任全部落在 `role=test` 的 TK-04（N3），符合本需求要建立的规则。
- TK-03 不覆盖 AC（纯术语落笔），不影响覆盖完备性。

## 5. 执行顺序与并行度

1. **N1 与 N2 可并行**：N2 是 design 角色，不占实现类并发槽（`max_parallel_implement` 默认 1 也不会互斥）；N1 内部先 TK-01 后 TK-02（同文件、同 PR）。
2. **N3 最后**：依赖 N1、N2 都完成；test 角色失败会走自愈链（blocker Issue → fix 票 → 重验票）。
3. 预计 PR 顺序：N1、N2 任一先合，N3 最后；三者都合回 `feature/20261211/0802cf94`，不直接推 main。

## 6. 拆不动的阻断项

无阻断项。登记三条执行期风险（均不改变票的边界）：

| 风险 | 处置 |
|---|---|
| 夹具更新遗漏导致 N1 内单测红 | TK-01 的 Done 就是「`go test ./internal/core -count=1` 全绿」，漏一处即未完成 |
| 旧需求 expand 被误拒（历史任务角色错标） | 按 design §2.2：先照错误文案补 test 票；若确认是误拒，退回第 2 章评估 R-U3「只判新增 AC」，**不在执行票里私改判据** |
| 错误文本与前端展示不兼容 | 仓库内无字符串消费者（design §1 已核）；若隔离验收发现展示截断，属前端问题，另立需求，不改本判据 |
