# Split · R2 产物校验与章节推进

> 章程 `ssdd-8` · 第 4 章（Split）· 需求 id `336a0df1-bf8a-4744-baaa-4b4bcdda999c`
> 输入：`requirement.md`（4 UC / 13 AC）· `design.md`（A1 + B1、13 条 AC 落点、两条判据独立）
> 落点：`docs/changes/20261210/336a0df1/tasks.md`
> 本章只拆票与聚合节点：不写代码、不物化、不建 worktree。

**拆票口径**

- 实现票 Done 只到定向单元 / 组件测试；起服务跑整条链路是 test 票的事。
- 三份真实夹具（5 行 / 175 字、155 行 / 14413 字节、22 处缺空行）由 **TK-06** 交付；实现票只用内联合成输入，不碰真实夹具。
- 结构校验与四键校验是两条独立判据：TK-01 只做结构；四键仍归拆票闸门（TK-02 只补 UC 归属，不改四键）。
- test 票只做验收资产（夹具 + 报告），不改 `web/scripts/*.mjs`、`internal/**`。
- 本需求 workflow 是 `s1-plan-serial`：`max_nodes=5`、`max_parallel_implement=1`。本轮 5 节点、首波 1 个实现，正好用满；不再加票。

## 1. 票

| 票 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 结构校验器：`ac-gate.mjs` 增 `--doc` 分支与 `parseAcBlocks.line/uc`；新增 `doc-structure.mjs` 五类结构规则 + style warn；新增 `doc-validate.selftest.mjs`（合成输入 + 正则单源扫描 + 断言不 import 四键规则）；`--stdin` 一行不改 | `web/scripts/ac-gate.mjs`、`web/scripts/doc-structure.mjs`（新）、`web/scripts/doc-validate.selftest.mjs`（新）、`web/package.json` | — | AC-1.4, AC-1.5, AC-1.6 | `npm run audit:doc:test`；`node web/scripts/ac-gate.mjs --doc <合成夹具> --json` 三态 0 / 1 / 2；`grep -rn "AC-\\\\d" web/scripts --include=*.mjs` 只命中 `ac-gate.mjs`；`--stdin` 回归输出不变 |
| **TK-02** | 拆票闸门补 UC 归属：`enforceUCGate(md)` 纯 Go，接在 `enforceACGate` 之后；游离 AC 拒绝并点名；不写反向检查 | `internal/core/ac_gate.go`、`internal/core/ac_gate_test.go` | — | AC-2.1, AC-2.2 | `go test ./internal/core -run TestACGate -v`；错误含 `AC-9.9` 与「未归属 UserCase」；空 UC 不报错 |
| **TK-03** | 章节推进核心：新增 `doc_gate.go` `runDocValidator`（node / `--doc` / 5s / JSON / 退出码）；新增 `plan_stage.go` 序列读取（workflow plan 组，缺省回落四章）、`advancePlanStage`（0 才推进，1 / 2 停）、`StageDocSHA` 幂等；`PlanDraft` 增字段 | `internal/core/doc_gate.go`（新）、`internal/core/plan_stage.go`（新）、`internal/core/plan_stage_test.go`（新）、`internal/model/plan.go` | TK-01 | AC-3.2, AC-3.3 | `go test ./internal/core -run TestPlanStage -v`；`go test ./internal/workflow -run TestPlanStageSequence`；四个故障子例 stage 不变且 err 非空；序列等于 `intent>requirement>design>split` |
| **TK-04** | 收尾钩子与自动续跑：`soft_complete.go` 在 `completeTask` 后调 `maybeAdvancePlanStage`；推进成功且有下一章时 `PlanContinuePrompt` + `ResumeRich` 一轮；失败只记事件，不改任务终态；SHA 未变不重复推进 | `internal/core/soft_complete.go`、`internal/core/plan_stage.go`、`internal/core/plan_stage_hook_test.go`（新） | TK-03 | AC-3.1 | `go test ./internal/core -run TestPlanStageAdvance -v`；fake runner 断言 stage 前进、事件存在、ResumeRich 调用一次；同 SHA 二次收尾不推进 |
| **TK-05** | 真相口径落笔：CONTEXT 增「规划文档（Plan Docs）」词条（四章文档为规划期唯一真相、body 只读快照、冲突以文档为准、不回写不重跑）；新增 ADR-0025 并互链。只落笔已定结论，不评审 | `docs/CONTEXT.md`、`docs/adr/0025-plan-docs-source-of-truth.md`（新） | — | AC-4.1, AC-4.2 | `grep -n "规划期唯一真相" docs/CONTEXT.md`；`grep -n "以四章文档为准" docs/CONTEXT.md`；`grep -n "不回写" docs/CONTEXT.md`；`test -f docs/adr/0025-plan-docs-source-of-truth.md` |
| **TK-06** | 结构校验与拆票闸门验收：交付三份真实夹具（5 行截断稿、155 行 / 14413 字节 intent、22 处缺空行 requirement 两版）与两份结构 / 风格合成夹具，核对 SHA-256；跑 AC-1.1～1.6、AC-2.1～2.2，写逐条报告。只加 testdata 与报告，不改产品代码 | `web/scripts/testdata/`（6 个夹具）、`docs/changes/20261210/336a0df1/report-test-structure.md`（新） | TK-01, TK-02 | AC-1.1, AC-1.2, AC-1.3, AC-1.4, AC-1.5, AC-1.6, AC-2.1, AC-2.2 | `sha256sum` 核对四份真实夹具；`node web/scripts/ac-gate.mjs --doc <夹具> --json` 逐条断言；`go test ./internal/core -run TestACGate -v`；报告 8 行 AC + 总评 PASS / FAIL |
| **TK-07** | 章节推进与真相口径验收：按 `docs/testing/ui-e2e.md` 起隔离实例（独立 `PIEQI_HOME` + 端口），跑 AC-3.1～3.3、AC-4.1～4.2，写逐条报告。只加报告，不改产品代码 | `docs/changes/20261210/336a0df1/report-test-stage.md`（新） | TK-04, TK-05 | AC-3.1, AC-3.2, AC-3.3, AC-4.1, AC-4.2 | `go test ./internal/core -run TestPlanStage -v`；`go test ./internal/workflow -run TestPlanStageSequence`；隔离实例 `GET /api/requirements/:id` 观察 stage；`grep` CONTEXT / ADR；报告 5 行 AC + 总评 |

## 2. 执行节点

| 节点 | 含哪些票 | 为什么合成一个节点 | 建议 PR 主题 | 角色 |
|------|---------|------------------|-------------|------|
| **N1** | TK-01, TK-02 | 结构校验与拆票 UC 归属同属规划产物校验面，一次 PR 交付；首波只放一个实现节点，符合 s1 的 `max_parallel_implement=1` | feat(validate): 结构校验与拆票 UC 归属 | backend |
| **N2** | TK-03, TK-04 | 章节推进核心与收尾钩子同属一次改动，一个 PR；TK-04 依赖 TK-03，节点内按序执行 | feat(plan-stage): 章节推进核心、收尾钩子与自动续跑 | backend |
| **N3** | TK-05 | 真相口径落笔是文档类改动，与实现并行 | docs(context): 规划文档真相口径与 ADR-0025 | design |
| **N4** | TK-06 | 结构校验与拆票闸门的隔离验收，含三份真实夹具 | test(20261210/336a0df1): 结构校验与拆票闸门验收 | test |
| **N5** | TK-07 | 章节推进与真相口径的隔离验收 | test(20261210/336a0df1): 章节推进与真相口径验收 | test |

## 3. 依赖图

```mermaid
graph LR
  N1 --> N2
  N2 --> N5
  N1 --> N4
  N3 --> N5
```

节点依赖由票依赖推出：N2 等 N1（TK-03 依赖 TK-01）；N4 等 N1（TK-06 依赖 TK-01、TK-02）；N5 等 N2、N3（TK-07 依赖 TK-04、TK-05）。TK-04 依赖 TK-03 是节点内依赖，不产生节点边。无环。

## 4. AC 覆盖矩阵

| AC | 票 | 节点 |
|----|----|------|
| AC-1.1 | TK-06 | N4 |
| AC-1.2 | TK-06 | N4 |
| AC-1.3 | TK-06 | N4 |
| AC-1.4 | TK-01, TK-06 | N1, N4 |
| AC-1.5 | TK-01, TK-06 | N1, N4 |
| AC-1.6 | TK-01, TK-06 | N1, N4 |
| AC-2.1 | TK-02, TK-06 | N1, N4 |
| AC-2.2 | TK-02, TK-06 | N1, N4 |
| AC-3.1 | TK-04, TK-07 | N2, N5 |
| AC-3.2 | TK-03, TK-07 | N2, N5 |
| AC-3.3 | TK-03, TK-07 | N2, N5 |
| AC-4.1 | TK-05, TK-07 | N3, N5 |
| AC-4.2 | TK-05, TK-07 | N3, N5 |

**覆盖检查：13 / 13，无漏项。** 每条 AC 至少被一张票引用；AC-1.1～1.3 的实现由 TK-01 承担、验收由 TK-06 承担，`covers_ac` 只写在 test 票上（判据是真实夹具本身，实现票不碰夹具）。

## 5. 执行顺序与并行度

| 波次 | 节点 | 说明 |
|------|------|------|
| 1 | N1、N3 | 1 个实现（N1）+ 1 个 design（N3）；s1 `max_parallel_implement=1`，不超 |
| 2 | N2、N4 | N2 等 N1；N4 等 N1。实现与测试并行 |
| 3 | N5 | 等 N2、N3 |

- 关键路径：**N1 → N2 → N5**（3 跳）。
- N4 在 N1 完成后即可跑，与 N2 并行，不阻塞章节推进链。
- 节点数 5，正好用满 s1 的 `max_nodes=5`；再加票会被 confirm 拒绝（`ValidateProposalGates`），需合并或换 `s2-dag`。

## 6. 拆不动的阻断项

| 阻断项 | 卡在哪 | 处理 |
|---|---|---|
| 三份真实夹具在另一仓库（`D:/code/go/sta` 的 `9ddfc68` / `39d5ab2` / `fa62b01`） | 第 2 章 / 环境 | TK-06 必须能读这些 blob；读不到就退回第 2 章改 AC-1.2 的数字，不得用虚构字符串替代 |
| `node` 不在 PATH | 环境（既有依赖） | 拆票闸门本来就依赖 node；缺失时 TK-01 / TK-06 跑不了，先修环境，不改判据 |
| `ResumeRich` 对 completed 任务的行为变化 | 第 3 章契约 | TK-04 的自动续跑依赖现有续问路径；若行为变化，先改第 3 章再改票 |
| 自定义 workflow 包没有 plan 组 `UISteps` | 第 3 章 | TK-03 默认回落四章序列；若要求严格按包、不回落，先改第 3 章 |
| 22 处夹具在 `--stdin` 下四键仍红 | 判据边界（第 2 / 3 章已定） | 属预期；TK-06 只按结构类判 AC-1.3，不得把四键结果记成 FAIL |
| s1 的 `max_nodes=5` 已被本轮用满 | 第 4 章 / 流程包 | 再加票会被 confirm 拒绝；要么合并票，要么把需求切到 `s2-dag`（`max_nodes=12`） |
