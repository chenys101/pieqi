# Split · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 章程 `ssdd-8` · 第 4 章（Split）· 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 输入：`design.md` v2（§2 判据形态、§6 逐条落点与验法、§7.4 受影响夹具）
> 落点：`docs/changes/20261211/0802cf94/tasks.md`
> 先拆票、再聚合节点；票的 `验法` 全部摘自 design §6，不另编一套。本章只写文档，不物化、不派活。

## 0. 拆票口径

- 4 张票、3 个节点。**没有「评审既有文档」类票**：判断都在第 1–3 章完成，执行期只落笔。
- TK-03 是文档票，只做「写入已定结论 + 提交合入」，不含判断。
- 实现票的 Done 只到定向单测；端到端验收单独成 TK-04，放在角色为 `test` 的 N3。
- **核心夹具由 test 票交付**：15 条 AC 的「7 条有 test 负责 / 8 条只有实现票引用」提案与补齐版，均由 TK-04 落成 `internal/core/testdata/ac15_split.json` 并在 `split_validate_test.go` 追加两个夹具驱动用例；TK-01/02 不写这两例。
- 本需求自己的规划里，18 条 AC 的验收责任全部由 `role=test` 的 TK-04 承担——与它要实现的规则同构。

## 1. 票表

| 票号 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 判据实现：抽 `collectACCoverage`（`need/cited/owned/citing` 一次算齐），`checkACCoverage` 改用收集器并把缺失列表排序，新增 `checkACOwnership` 与 `ErrAcceptanceOwnership`（`Missing` + `Citing` 两组信息），`validateProposal` 按「引用 → 负责」顺序调用；同步修 5 处会转红的既有夹具 | `internal/core/split_validate.go`、`internal/core/split_validate_test.go`（仅既有夹具）、`internal/core/ac_gate_test.go`、`internal/core/requirement_confirm_test.go`、`internal/core/requirement_suggest_test.go` | — | AC-1.1, AC-1.2, AC-1.3, AC-1.4 | `go test ./internal/core -count=1` 全绿（含修好的 5 处夹具）；断言既有用例中 `uncovered acceptance:` 前缀不变、`errors.As(err, *ErrAcceptanceOwnership)` 可命中新类型；`go test ./internal/... -count=1` 无新增失败 |
| **TK-02** | 14 个单测：缺失列表全量与稳定；design/review/fix 与空角色不计负责；deferred 免负责；多 test 票共管；expand 已有 test 任务计入 / 仅实现任务拒绝；历史票 role 缺失的诊断文案；两入口结论一致；零 AC 与全 deferred 文案不变；关单不回溯；零 AC 关单放行；`skip_ac_gate` 不绕过 | `internal/core/split_validate_test.go`（除 AC-1.2/1.3 两例外）、`internal/core/requirement_gate_test.go`（新建） | TK-01 | AC-1.5, AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-3.1, AC-3.2, AC-3.3, AC-3.4, AC-4.1, AC-4.2, AC-4.3, AC-4.4, AC-4.5 | `go test ./internal/core -run '^TestSplitValidate_' -count=1 && go test ./internal/core -run '^TestExpandValidate_' -count=1 && go test ./internal/core -run '^TestSplitAndExpand_' -count=1 && go test ./internal/core -run '^TestMarkDoneGate_' -count=1`，14 个用例逐个 PASS |
| **TK-03** | 在 CONTEXT 的 Acceptance Item / AC 词条后补「引用 vs 负责」两句：任意角色引用 `covers_ac` 只表达范围，验收责任只认 `role=test`；并指向 `split_validate.go` 的 `checkACOwnership` | `docs/CONTEXT.md` | — | — | `grep -n "引用 vs 负责\|role=test" docs/CONTEXT.md` 命中新增两行；`git diff --stat` 仅该文件 |
| **TK-04** | 交付核心夹具与验收：① `ac15_split.json` 内含 `partial`（15 条 AC，1 张 test 票覆盖 7 条，3 张实现票引用全部 15 条）与 `full`（同前 + test 票覆盖剩余 8 条）两版；② 在 `split_validate_test.go` 追加 `TestSplitValidate_SevenOfFifteenOwnedRejected`（AC-1.2）与 `TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode`（AC-1.3）；③ 隔离环境跑 18 条 AC 的功能与端到端验收，写 `report-test.md` 并给「总评：PASS / FAIL」。**不改产品代码** | `internal/core/testdata/ac15_split.json`（新建）、`internal/core/split_validate_test.go`（仅上述两例）、`docs/changes/20261211/0802cf94/report-test.md`（新建） | TK-01, TK-02, TK-03 | AC-1.1, AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-3.1, AC-3.2, AC-3.3, AC-3.4, AC-4.1, AC-4.2, AC-4.3, AC-4.4, AC-4.5 | `go test ./internal/core -run '^TestSplitValidate_SevenOfFifteen' -count=1`（两个夹具用例 PASS，拒绝用例的 `Missing` 恰为 8 条指定 id）；`PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 go run ./cmd/pieqi` 走 design §6 人验 4 步；`git diff --name-only` 不含任何产品代码文件（仅 `testdata/`、`_test.go`、`docs/changes/`） |

## 2. 节点表

| 节点 | 票 | 为什么合 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01, TK-02 | 同一判据与其单测：改判据不补用例无法证明行为，且夹具不同步会先红；TK-02 依赖 TK-01，节点内串行 | `feat(core): 拆票闸门要求每条 AC 有 test 票负责验收` | backend |
| **N2** | TK-03 | 只动 `docs/CONTEXT.md`，与代码无耦合，可并行；独立文档 PR 便于 review | `docs(context): 补「引用 vs 负责」术语` | design |
| **N3** | TK-04 | 夹具 + 两例夹具驱动测试 + 隔离验收 + 报告同属验收资产，必须同角色 test 才挂功能测纪律与自愈链；不塞进实现节点 | `test(20261211/0802cf94): AC 覆盖夹具与隔离验收报告` | test |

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

- 无环：票边 `TK-01→TK-02→TK-04`、`TK-03→TK-04`；节点边 `N1→N3`、`N2→N3`。
- 节点依赖由票的 `depends_on` 推出，未手写额外边；每张票恰属一个节点。

## 4. AC 覆盖矩阵

| AC | 实现/落笔票 | test 负责票 |
|---|---|---|
| AC-1.1 | TK-01 | TK-04 |
| AC-1.2 | TK-01 | TK-04 |
| AC-1.3 | TK-01 | TK-04 |
| AC-1.4 | TK-01 | TK-04 |
| AC-1.5 | TK-02 | TK-04 |
| AC-2.1 | TK-02 | TK-04 |
| AC-2.2 | TK-02 | TK-04 |
| AC-2.3 | TK-02 | TK-04 |
| AC-2.4 | TK-02 | TK-04 |
| AC-3.1 | TK-02 | TK-04 |
| AC-3.2 | TK-02 | TK-04 |
| AC-3.3 | TK-02 | TK-04 |
| AC-3.4 | TK-02 | TK-04 |
| AC-4.1 | TK-02 | TK-04 |
| AC-4.2 | TK-02 | TK-04 |
| AC-4.3 | TK-02 | TK-04 |
| AC-4.4 | TK-02 | TK-04 |
| AC-4.5 | TK-02 | TK-04 |

- 说明：AC-1.2/1.3 的行为由 TK-01 的判据实现承载（所以由 TK-01 引用），其**验收夹具与用例由 TK-04 交付并执行**——这正是本需求区分「引用」与「负责」的用法：实现票引用范围，test 票承担验收。
- TK-03 不覆盖 AC（纯术语落笔），不影响覆盖完备性。

## 5. 执行顺序与并行度

1. **N1 与 N2 可并行**：N2 是 design 角色，不占实现类并发槽（`max_parallel_implement` 默认 1 也不互斥）；N1 内先 TK-01 后 TK-02（同文件、同 PR）。
2. **N3 最后**：依赖 N1、N2 完成；test 角色失败会走自愈链（blocker Issue → fix 票 → 重验票）。
3. PR 顺序：N1、N2 任一先合，N3 最后；三者都合回 `feature/20261211/0802cf94`，不直接推 main。

## 6. 拆不动的阻断项

无阻断项。三条执行期风险：

| 风险 | 处置 |
|---|---|
| 夹具更新遗漏导致 N1 单测红 | TK-01 的 Done 即「`go test ./internal/core -count=1` 全绿」，漏一处即未完成 |
| TK-02 与 TK-04 先后改同一测试文件冲突 | 两票在 N1→N3 串行；TK-04 只追加两个夹具用例，不改 TK-02 已有用例 |
| 旧需求 expand 被误拒（历史角色错标） | 按 design §7.3：先照 AC-3.4 的诊断补/改 test 票；确认误拒才退回第 2 章评估 R-U3，不在执行票里私改判据 |

## 7. 自查报告

按本文件的票表 `covers_ac` 列与节点表解析：

| 指标 | 结果 |
|---|---|
| 票数 | 4（TK-01～TK-04） |
| 节点数 | 3（N1～N3，角色 backend / design / test） |
| 有票的节点 | 3 / 3（每节点至少一票） |
| 每票归属 | 4 / 4（每票恰属一个节点） |
| 依赖成环 | 0（`TK-01→TK-02→TK-04`、`TK-03→TK-04`） |
| AC 覆盖（任意票引用） | 18 / 18 |
| **test 票覆盖（role=test 的票负责）** | **18 / 18**（全部由 TK-04 承担） |
| test 票是否依赖实现票 | 是（TK-04 depends_on TK-01, TK-02） |
| test 票是否改产品代码 | 否（仅 `testdata/`、`_test.go`、报告） |
