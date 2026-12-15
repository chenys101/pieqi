# Pieqi 文档索引

> **读的人不一样，入口也不一样**：
>
> - 想知道「这东西是什么、怎么跑起来」→ 仓库根 [`README.md`](../README.md)
> - 想改代码（发版、沙箱纪律、审批分级、血泪坑）→ [`AGENTS.md`](../AGENTS.md)
> - 想知道某个词到底指什么、哪些事明确不做 → [`CONTEXT.md`](CONTEXT.md)（术语唯一真相）
>
> 本文件是 `docs/` 的**路由表**：先按「我这次要改什么」找行，再读对应文档。
> **不要从头读** —— `docs/` 里约一半是归档。

## 一、常驻（每次改代码前该知道的）

| 文档 | 内容 | 什么时候读 |
|---|---|---|
| [`CONTEXT.md`](CONTEXT.md) | 领域词汇表（Feedback + Collaboration Plane + Non-goals） | 任何改代码前 |
| [`../DESIGN.md`](../DESIGN.md) | **项目设计入口**：产品定位 / 唯一真相（`tokens.css`）/ 主张规则 / 项目级约束 | 任何改 UI 前 |
| [`notes/ssdd-chapters.md`](notes/ssdd-chapters.md) | **需求流程唯一口径**：Intent → Requirement → Design → Split 各出什么、落在哪 | 碰需求 / 拆分 / AC |
| [`notes/branch-naming.md`](notes/branch-naming.md) | 需求分支 `feature/<年月日>/<短横线>` 与 `integration_branch` 语义 | 建需求分支 |
| [`notes/windows-low-integrity-and-release-layout.md`](notes/windows-low-integrity-and-release-layout.md) | 发版落点判据（AGENTS 只留摘要）、Low 完整性坑 | 发版 |
| [`testing/ui-e2e.md`](testing/ui-e2e.md) | 真机验收三层（layout 数值 / visual 基线 / interaction） | 任何 UI 改动 |
| [`security-hardening.md`](security-hardening.md) | 外网安全整改（named / quick 两种形态） | 碰 `internal/auth`、隧道、鉴权 |
| [`multi-agent.md`](multi-agent.md) | 传输层契约（sdk-bridge / print / ACP），代码注释按 §号引用 | 碰 `internal/agent` |
| [`adr/`](adr) | 架构决策记录 0001–0025，**按域取，不要全读** | 改对应域 |

## 二、按需查（只在碰该域时读）

**需求 / 交付流程**

| 文档 | 内容 |
|---|---|
| [`notes/requirement-delivery.md`](notes/requirement-delivery.md) | 定案：实现票仅单测、test 票合入后隔离功能测、test failed → Issue |
| [`notes/split-acceptance-gate.md`](notes/split-acceptance-gate.md) | 拆分门禁：没有 AC 不许拆 |
| [`notes/new-requirement-flow.md`](notes/new-requirement-flow.md) | 新建需求页交互收敛（概念前置 / 二次填表 / 承诺过大） |
| [`notes/workflow-execution-efficiency.md`](notes/workflow-execution-efficiency.md) | 需求执行 workflow（效率 / 质量 / 可配置），pack 口径 |
| [`notes/failure-rework-model.md`](notes/failure-rework-model.md) | 失败重做模型（Node / Attempt 拆分，**未施工**） |
| [`notes/fix-reverify-dag-no-close.md`](notes/fix-reverify-dag-no-close.md) | Fix→重验后 DAG 无法闭环（临时兜底已落地） |
| [`notes/planned-missing-agent-no-ui.md`](notes/planned-missing-agent-no-ui.md) | planned 缺 agent 无 UI 入口 |

**PE / Auto 推进（需求页）**

| 文档 | 内容 |
|---|---|
| [`ui-design/pe-interaction-contract.md`](ui-design/pe-interaction-contract.md) | **现行交互契约**：章≠票、五种消息、十四条硬规则、过门条件、现状缺口 |
| [`notes/pe-autopilot-ui.md`](notes/pe-autopilot-ui.md) | 入口分立 / 升格 / 单规划会话（仍有效） |
| [`notes/plan-engineering.md`](notes/plan-engineering.md) | Plan Engineering 总纲（三 Runtime、门禁、Revision） |
| [`notes/structured-choice.md`](notes/structured-choice.md) | 「选项」能力现状：**没有**，`Decision{Kind:choice}` 是死代码；要做只能走 MCP 工具 |

**UI / 设计**

| 文档 | 内容 |
|---|---|
| [`ui-design/START-ACTION-DESIGN.md`](ui-design/START-ACTION-DESIGN.md) | 开工交互：一屏一个主操作（现行设计） |
| [`ui-design/BUTTON-AUDIT.md`](ui-design/BUTTON-AUDIT.md) | 按钮必要性审计（逐状态 × 逐页面，含删除 / 折叠 / 降级清单） |
| [`ui-design/IMPLEMENTATION-PLAN.md`](ui-design/IMPLEMENTATION-PLAN.md) | 从原型到实现的落地路径；**§4.2 仍被代码注释引用**（bot 转达 / 隧道收口），其余为历史 |
| [`ui-design/prototype/`](ui-design/prototype) | 可交互原型 + 校验脚本（`_validate.mjs` / `_verify.mjs` / `_verify-start-action.mjs`）+ 截图。**是产物不是文档** |
| [`notes/ai-ui-cleanup-lessons.md`](notes/ai-ui-cleanup-lessons.md) | AI 第一版 UI 的清洗清单（会反复对照） |
| [`testing/ui-e2e-next.md`](testing/ui-e2e-next.md) | 真机验收待办（还没做的） |
| [`testing/ui-e2e-online.md`](testing/ui-e2e-online.md) | 部署后线上复量的设计方案（未实现） |

**反馈体系（数据结构契约）**

| 文档 | 内容 |
|---|---|
| [`feedback/README.md`](feedback/README.md) | 文档地图 |
| [`feedback/p0-design.md`](feedback/p0-design.md) | 主链路：Changes / Diff / Baseline / Checkpoint / Rewind / Preview |
| [`feedback/p1-design.md`](feedback/p1-design.md) | 控制闭环：Approval→Diff、Checks、Evidence→Continue |

**Agent 能力与证据**

| 文档 | 内容 |
|---|---|
| [`agents-goal-and-capabilities.md`](agents-goal-and-capabilities.md) | claude / qoder / dsh 的 goal 能力证据链（代码注释按此判定） |
| [`notes/cursor-acp-p0.md`](notes/cursor-acp-p0.md) | Cursor ACP 探针六项结论（改 cursor 接入必读） |
| [`notes/cursor-acp-p1-smoke.md`](notes/cursor-acp-p1-smoke.md) | Cursor ACP 冒烟清单 |
| [`notes/worktree-in-project-sandbox.md`](notes/worktree-in-project-sandbox.md) | agent cwd 必须在项目沙箱内（代码注释引用） |
| [`notes/sandbox-boundary-and-permission-contract.md`](notes/sandbox-boundary-and-permission-contract.md) | **草稿**：沙箱是 backend 不是分支；`InLease/OutOfLease/Forbidden` 三值契约 + 三类资源 + 双模式验收。改审批面 / 引沙箱 backend 前先读 |

**防止重做已否掉的方案**

| 文档 | 内容 |
|---|---|
| [`notes/approval-miss-and-soft-complete.md`](notes/approval-miss-and-soft-complete.md) | 审批卡未弹出 + 软完成：**未立项前勿改 `completeTask` 判据** |
| [`notes/structured-choice.md`](notes/structured-choice.md) | 选项能力调研结论：本次不做，将来只能走 MCP |

**前端 V2 契约**

| 文档 | 内容 |
|---|---|
| [`frontend-v2/baseline.md`](frontend-v2/baseline.md) | 重构前固定的行为与协议基准（`web/src/services/api/tasks.ts` 按此注释） |

## 三、归档

全部在 [`archive/`](archive/README.md)，含：2.2 版本流水（S0–S5）、v2.1 规划、实施计划、spike、性能队列（**已停止**）、多 Agent / 通信架构评估、dsh 取证报告、旧 UI 规范（**已废弃**）、PE 交互四篇（**已合并进契约**）、frontend-v2 设计原文与迁移报告。

**规则**：归档只读、不施工；已被取代的正文顶部有横幅；结论以现行文档为准。

## ADR 速查（`adr/`）

| ADR | 一句话 | 状态 |
|---|---|---|
| [0001](adr/0001-taskevent-source-of-truth-filechange-derived.md) | `TaskEvent` 是事实源，`FileChange` 一律从事件派生 | 现行 |
| [0002](adr/0002-readonly-git-baseline-file-snapshot-checkpoint.md) | Baseline 用只读 git HEAD，Checkpoint/Rewind 用文件快照 | 现行 |
| [0003](adr/0003-turn-bounded-by-user-message.md) | Turn 以**用户消息**为边界 | 现行 |
| [0004](adr/0004-evidence-continue-backend-assembled.md) | Evidence → Continue 由**后端**组装上下文 | 现行 |
| [0005](adr/0005-checks-reuse-agent-tool-results.md) | Checks 优先复用 agent 已跑过的 tool result | 现行 |
| [0006](adr/0006-visual-capture-playwright-service.md) | 视觉反馈用独立 Playwright 服务采集 | **已被 0012/0013 取代** |
| [0007](adr/0007-feedback-non-goals.md) | 明确不做 Web IDE / Computer Use / 云桌面 / 录屏 | 现行 |
| [0008](adr/0008-readonly-execute-downgrade.md) | 只读 shell 从 L2(execute) 降级为 L0(read) | 现行 |
| [0009](adr/0009-self-restart-resumes-initiator.md) | 自重启后接回会话，含发起重启的那个 | 现行 |
| [0010](adr/0010-image-prompt-metadata-only.md) | 图片只留元数据，base64 不进任务文件 | 现行 |
| [0011](adr/0011-deprecate-dsh-acp-fork.md) | 弃用 dsh-acp 本地 fork，改官方版 + profile pin | 现行 |
| [0012](adr/0012-remove-screenshot-keep-console-network.md) | 移除截图，保留 console/network | **已被 0013 取代** |
| [0013](adr/0013-remove-visual-capture-entirely.md) | 视觉反馈层整体下线 | 现行 |
| [0014](adr/0014-requirement-closed-loop.md) | 需求闭环历史提案 | **已被 0021 取代，勿按本文施工** |
| [0015](adr/0015-approval-noise-reduction-keep-deletes.md) | 审批降噪：测试/构建/只读免审，**删除一律人工** | 现行 |
| [0016](adr/0016-go-build-work-dir-must-be-inside-workspace.md) | `GOTMPDIR` 必须在工作区内 | 现行 |
| [0017](adr/0017-static-preview-served-in-process.md) | 静态产物由进程内 serve（不 spawn、无端口） | 现行 |
| [0018](adr/0018-artifacts-default-accessible-with-sandbox.md) | 产物默认可访问；agent HTML 强制 CSP sandbox | 现行 |
| [0019](adr/0019-file-viewer-overlay-and-turn-summary.md) | 文件查看层默认展开、不参与布局 | 现行 |
| [0020](adr/0020-local-execute-optional-auto-approve.md) | L2 拆档：本机回环可选用免审，外溢仍人工 | 现行 |
| [0021](adr/0021-collaboration-plane-dual-path.md) | Collaboration Plane：短路径 Task + 长路径 Requirement / DAG | 现行 |
| [0022](adr/0022-store-sqlite-task-migration.md) | Store 接口 + SQLite 默认，禁止双真相 | 现行 |
| [0023](adr/0023-plan-engineering-runtime.md) | Plan Engineering：不可变 `PlanRevision` + 门禁 + Pin | 现行（状态行待更新） |
| [0024](adr/0024-readonly-command-skeleton.md) | 只读放行从「命令名白名单」扩到「命令骨架」 | 提案（部分实现） |
| [0026](adr/0026-task-sandbox-and-workspace-isolation.md) | Task 沙箱授权模型：Principal + W1–W3 不变式 + Git 写入分账 + 权限契约 | **提案（Proposed）** |

> 约定：新决策与既有 ADR 冲突时**新增** `adr/00NN-*.md`，不改写旧 ADR。

## 新增文档放哪

| 写的是什么 | 放哪 |
|---|---|
| 领域术语 / 明确不做 | `CONTEXT.md`（唯一真相，别另开一份） |
| 项目设计约束 / 主张规则 | **仓库根 `DESIGN.md`**（唯一项目入口；全局规范在 `frontend-design` / `ui-review` skill，不复制进仓） |
| 架构决策 | `adr/00NN-*.md`（冲突就新增，不改旧的） |
| 需求流程口径 | `notes/ssdd-chapters.md`（改流程先改这里） |
| 一次性的定案 / 复盘 / 提案 | `notes/<短横线名>.md`，顶部写「状态 / 日期 / 相关 / 代码」 |
| UI 交互设计 | `ui-design/` |
| 测试方案 | `testing/` |
| 已完成、已废弃、已停止 | `archive/`（并在 `archive/README.md` 补一行对照） |

**同一事实只写一处**：ADR 写决策与后果，notes 写论证与实现细节，两者用链接单向指（ADR → notes）。不要在两处各写一遍。
