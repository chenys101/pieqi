# P1 第三批（流程与度量）：Q3 + M1 + M2

> 分支：`fix/review-convergence-p1-process`（基于 `fix/review-convergence-p1-sched` 顶端 `d3e5fd3`）。
> 本文件是口径与命令的唯一说明；不声称存在 CI，所有判据均可用下面的本地命令复现。

## Q3 需求/拆票门禁（复用 `web/scripts/ac-gate.mjs`）

### Q3-1 UI 类 AC 数值几何强制

- 判据：AC 文本含可量测几何（`\d+px` / `\d+列` / `宽度N` / `高度N`）即视为 UI 类 AC；
  其 `assert` 必须同时含数值几何（`\d+px`、`width`/`height`/`scrollWidth`/`clientWidth`/
  `cols`/`columns`/`列数`/`行数` 或 `宽度N`/`高度N`），否则记 `规则8 UI 几何：...` 并失败。
- 为什么只按文本触发：存量 76 条规划稿与 pieqi-ui 29 条历史 AC 文本未写数值几何，
  不回溯误杀；新写的带数值目标（如「h1 字号 16px」）的 UI AC 必被拦。
- 自测（正反例）：`node web/scripts/ac-gate.mjs --selftest`
- 相关单测：`node --test web/e2e/ac-audit/static.selftest.mjs`（规则8 两例）

### Q3-2 拆票/发布门禁：未收敛项必须带票号或 `resolved:<commit>`

- 清单：`docs/changes/20261229/2bff5a27/unresolved-items.json`（登记空间账 §2.1 与
  parity 报告 §1 的未收敛项；列表页项登记 `resolved:aa1159e`，不改历史文档）。
- 判据：每项满足其一即通过：
  1. `resolution`/`status` 匹配 `resolved:<7-40 位 hex>`；
  2. `ticket`/`tickets` 能在结构化 plan payload 的节点/票编号或标题里找到。
  否则阻断发布并输出缺项清单。
- 落点：
  - 后端 `RequirementStore.PublishPlan` 调用 `checkPlanUnresolvedGate`（读需求文档目录
    `docs/changes/<slug>/unresolved-items.json`；无清单的历史需求不拦）。
  - CLI 复核：`node web/scripts/ac-gate.mjs --plan <plan.json> [--unresolved <items.json>] [--json]`
- 夹具与实测：
  - 补映射前（应阻断，exit 1）：`node web/scripts/ac-gate.mjs --plan web/scripts/testdata/employee-p1-plan.json --unresolved web/scripts/testdata/employee-p1-unresolved-items.before.json`
  - 当前清单（应通过，exit 0）：`node web/scripts/ac-gate.mjs --plan web/scripts/testdata/employee-p1-plan.json`
  - 自测：`node web/scripts/ac-gate.mjs --selftest`

## M1 需求复盘卡（自动）

- 入口：
  - CLI：`pieqi review-metrics --data-dir <tasks 目录或 pieqi.db> --requirement <id> [--repo <路径>] [--base main] [--parity-report <md>]`
  - API：`GET /api/requirements/:id/review`
  - 两者共用 `core.DeriveRequirementReview`（`internal/core/requirement_review.go`）。
- 固定字段与口径（详见函数头注释）：
  - `lead`：`completed` 且 `finished_at` 非空的任务 `created→finished`，输出 `p50_min`/`p90_min`/`over_60min`/`completed`/`samples`；无 `finished_at` 不进样本。
  - `queue`：有 `started_at` 的任务 `created→started` 总量与 P50/P90。
  - `active_sec`：有 `started_at+finished_at` 的任务 `(finished-started)` 之和，扣除该任务内 `manual_allow`/`manual_deny`/`timeout_deny` 等待。
  - `human_wait`：`permission_evaluation → permission_decision` 配对，decision ∈ {`manual_allow`,`manual_deny`} 的次数与总秒数。
  - `timeout_idle`：同配对里 `timeout_deny` 的次数与总秒数。
  - `post_cancel_idle`：`cancelled`/`failed` 从结束（`finished_at` 缺省 `updated_at`）到下一次接替（同 `logical_task_id` 下一 attempt 的 `created_at`）或人工续跑（任务结束后的 `append_prompt` intervention）；都没有则计到需求 `updated_at`。
  - `attempts`：按 `logical_task_id` 分组的票数（`tickets`）、总 attempts（`total_attempts`）与逐票 attempts。
  - `infra_issue_ratio`：`failed` 任务中 `isInfraFailure(Error)`/`isInfraFailure(EffectiveFailureClass())` 的占比（与 `OnTaskFailed` 同口径）。
  - `rework_commits`：base 上 `merge requirement <integrationBranch>` 合并提交之后的提交中，作者不是 `pieqi` 或正文无 `Task:` trailer 的提交（排除合入本身清理的 `fix(merge)` 提交）。
  - `ui_escapes`：parity 报告「逐屏差异清单」中判定含 偏差/超集/不一致 的行数；无报告时标 `na`。
  - 数据源缺失（如非 git 仓库找不到合并提交）写 `na` 字段并在 `note` 说明。
- 实测（30 机现有需求 `2bff5a27`，DB 抽取副本，不读写真库）：
  - 抽取命令见 `build/.review-db` 构建步骤（本地 `sqlite3` 只读导出 requirement+tasks 到 `build/.review-db/tasks/pieqi.db`）。
  - 运行：`GOMODCACHE="$PWD/build/.modcache" go run ./cmd/pieqi review-metrics --data-dir build/.review-db/tasks --requirement 2bff5a27 --repo .`
  - 结果：lead P50 47.52m / P90 983.53m，完成票 lead>60m = 10/24；human_wait 321 次 17856.07s（297.60m ≈ 4.96h）；timeout_idle 3 次 21600.16s（6h）；post_cancel_idle 逐项含 e1dfba27 16.56h（另有 1258bbc3 16.04h、cancelled 18.40h×5）；attempts 32 票 / 77 任务 / 168 attempts；infra 41/43 = 95.35%；rework 11 提交（均 12-31，main 合入后）；ui_escapes 14。
- 单测/夹具：`internal/core/requirement_review_test.go`（固定 fixture：无 `finished_at`、cancelled、人工续跑 `append_prompt`、infra 1/2、rework 过滤、parity 解析、非 git 返回 n/a）。

## M2 流程门禁

### M2-1 需求 done 前置（落点：后端 MarkDone）

- 落点：`RequirementStore.MarkDone` → `checkAcceptanceGate`（`internal/core/requirement_acceptance_gate.go`）。
  仅对带 `integration_branch` 的交付需求生效（容器/短路径需求保持原行为）。
- 输入与判据（结构化 JSON，复用现有 `web/e2e/ac-audit` 产物格式）：
  - `build/ac-audit-results.json`：`summary.未证 == 0` 且 `summary.拦截 == 0`（`blocked` 为空）；
  - `build/employees-parity-result.json`：`pass == true` 且 `failed == 0`；
  - 文件缺失同样拒绝（fail-closed），错误返回缺项清单（点名未证/拦截 AC 与 parity failures）。
- 同判据离线脚本：`node web/scripts/done-gate.mjs --audit <audit.json> --parity <parity.json>`；
  自测：`node web/scripts/done-gate.mjs --selftest`。
- 单测：`go test ./internal/core -run TestMarkDone_AcceptanceGate -count=1`。

### M2-2 平台修复打标 + 人工返工事件

- 打标约定（二选一，选 trailer）：提交正文带 `Platform-Fix: true`（大小写不敏感）。
- 检查脚本：`node web/scripts/platform-fix-check.mjs --range <git range>`；触及平台路径
  （`internal/core|api|sandbox|agent|auth|store|config|workflow`、`cmd/pieqi`、`web/scripts`）
  且无 trailer 即违规；自测：`node web/scripts/platform-fix-check.mjs --selftest`。
- 人工返工事件：新增 requirement event 类型 `rework`（append-only，向后兼容旧数据）；
  写入入口 `POST /api/requirements/:id/rework`（body `{reason, commits, actor}`）/
  `RequirementStore.RecordRework`；单测 `TestRecordRework_AppendsEvent`。

### M2-3 集成分支冲突标记扫描

- 判据：`<<<<<<<` / 整行 `=======` / `>>>>>>>` 命中即 FAIL（带文件与行号）。
- 落点：`MergeRequirementBranch` 与 `MergeTaskBranch` 合入前调用
  `CheckConflictMarkersInRef`（`internal/core/conflict_markers.go`）；纯函数
  `ScanConflictMarkers` / 目录扫描 `CheckConflictMarkersInDir` 供检查入口复用。
- 单测：`go test ./internal/core -run "TestScanConflictMarkers|TestCheckConflictMarkersInRef" -count=1`。

## 验证命令汇总

```bash
# Go 单测（需求/关单/复盘/流程门禁）
GOMODCACHE="$PWD/build/.modcache" go test ./internal/core -run "Requirement|Outcome|Done|Review|Rework|Conflict|PlatformFix" -count=1

# JS 自测
node web/scripts/ac-gate.mjs --selftest
node --test web/e2e/ac-audit/static.selftest.mjs
node web/scripts/done-gate.mjs --selftest
node web/scripts/platform-fix-check.mjs --selftest

# 未收敛项清单门禁
node web/scripts/ac-gate.mjs --plan web/scripts/testdata/employee-p1-plan.json --unresolved web/scripts/testdata/employee-p1-unresolved-items.before.json
node web/scripts/ac-gate.mjs --plan web/scripts/testdata/employee-p1-plan.json

# 构建
GOTMPDIR="$PWD/build/.gotmp" GOMODCACHE="$PWD/build/.modcache" go build -o build/pieqi.new.exe ./cmd/pieqi
```
