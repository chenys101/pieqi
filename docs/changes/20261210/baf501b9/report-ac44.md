# AC-4.4 真实样本回归报告（TK-07 / N7）

- 需求：`baf501b9-579f-4276-b95e-cac74b1f773c` · R3 调度自愈与完成语义
- 票：TK-07（N7）· covers_ac：AC-4.4 · 依赖 TK-01 / TK-04 已合入 `feature/20261210/baf501b9`
- 生成时间：2026-12-10T12:42:52.159Z
- 输入：R2(336a0df1) / R1(87d4082e) 分支真实 `tasks.md`（`git show`），只取票表「涉及面」原文，不造文档类假节点
- 环境：**不启服务**；独立 `build/` 临时目录 + 进程内计数 fake 校验器（不占 :3000、不写 `~/.pieqi`）
- 构建：go build ./internal/... -> exit 0

## 真实样本与节点分类

| 需求 | 节点 | 票 | 涉及面（原文节选） | 类别 | declared | nodeDone | validator.calls | 结论 |
|------|------|----|--------------------|------|----------|----------|-----------------|------|
| R2 | N1 | TK-01,TK-02 | TK-01:`web/scripts/ac-gate.mjs`、`web/scripts/doc-structure.mjs`（新）、`web/scripts/doc-valida… | 代码类 | false | true | 0 | PASS |
| R2 | N2 | TK-03,TK-04 | TK-03:`internal/core/doc_gate.go`（新）、`internal/core/plan_stage.go`（新）、`internal/core/plan_… | 代码类 | false | true | 0 | PASS |
| R2 | N3 | TK-05 | TK-05:`docs/CONTEXT.md`、`docs/adr/0025-plan-docs-source-of-truth.md`（新） | 文档类对照 | true | true | 1 | PASS |
| R2 | N4 | TK-06 | TK-06:`web/scripts/testdata/`（6 个夹具）、`docs/changes/20261210/336a0df1/report-test-structure… | 代码类 | false | true | 0 | PASS |
| R2 | N5 | TK-07 | TK-07:`docs/changes/20261210/336a0df1/report-test-stage.md`（新） | 文档类对照 | true | true | 1 | PASS |
| R1 | N1 | TK-01 | TK-01:`internal/core/requirement_gate.go`（新）、`internal/core/requirement_issue.go`、`interna… | 代码类 | false | true | 0 | PASS |
| R1 | N2 | TK-02 | TK-02:`internal/model/requirement.go`、`internal/core/requirement_stage.go`（新）、`internal/co… | 代码类 | false | true | 0 | PASS |
| R1 | N3 | TK-03 | TK-03:`web/src/types/requirement.ts`、`web/src/pages/RequirementsPage.vue`、`web/src/pages/R… | 代码类 | false | true | 0 | PASS |
| R1 | N4 | TK-04 | TK-04:运行环境（独立端口/数据目录）、`docs/changes/20261210/87d4082e/report-acceptance.md`（报告产物） | 文档类对照 | true | true | 1 | PASS |
| R1 | N5 | TK-05 | TK-05:`internal/core/requirement_gate_regression_test.go`（新）、`internal/core/testdata/req_e… | 代码类 | false | true | 0 | PASS |
| R1 | N6 | TK-06 | TK-06:`internal/core/requirement_acceptance_result.go`、`internal/core/requirement_issue.go… | 代码类 | false | true | 0 | PASS |

## 逐 AC 结论

| AC | 结论 | 证据 |
|----|------|------|
| AC-4.4 | PASS | node web/e2e/no-artifact-regression.mjs -> exit 0；go build ./internal/... -> exit 0；Go harness 调真实 NodeArtifacts/NodeDone/evaluateNodeArtifact + 计数 fake；代码类 8 个 / 文档对照 3 个；R2/N1: declared=false nodeDone=true validator.calls=0；R1/N1: declared=false nodeDone=true validator.calls=0 |

总评：PASS
