# CONTEXT.md

Pieqi **领域词汇表**（术语唯一真相）。人类产品说明看 [`README.md`](../README.md)；agent 操作规程看 [`AGENTS.md`](../AGENTS.md)。

改代码涉及领域概念时先对这里的词；与既有 ADR 冲突时新增 `docs/adr/00NN-*.md`，不要静默改词义或复活已废止词。

范围：Feedback（Task 内闭环）+ Collaboration Plane（需求级闭环）+ 明确的 Non-goals。

## Language

### 核心领域

**Feedback**:
Pieqi 的 Observe→Verify→Control→Intervene 层；围绕 Agent Task 的展示、验证、控制与干预能力集合。
_Avoid_: 输出面板, 日志

**TaskEvent**:
Agent Task 执行流中的一条持久化事件（text / user / thinking / tool_use / tool_result / status / rewind / model_switch）。Feedback 的事实源。
**只补不删**：工具名/入参后到时合并进已有的那条 `tool_use`（不追加空壳），因此同一次工具调用的事件永远只有一条。
_Avoid_: 日志条目

**Usage（上下文用量）**:
Agent 上报的「此刻上下文有多满」快照（used / size，可选 cost）。来自 ACP 的 `usage_update`，是**瞬时量而非累计量**——一轮内可到达多次，每次都覆盖前值。**不是** TaskEvent：不进事件流，持久化在 `Task.Usage`，经轻量 `task_usage` WS 推送。数字全部由 agent 给，pieqi 不估算。
_Avoid_: token 统计, 计费, 流量

**Image Prompt（图片 prompt）**:
随一轮 prompt 内联发出的图片（ACP `ContentBlock::Image`）。能否发由对端 agent 决定（须声明 `promptCapabilities.image`）；pieqi 只校验与转发。本体是**纯 base64**（无 `data:` 前缀）、只在内存过手；任务只留元数据（`TaskEvent.Images`：mime / bytes / hash）。见 ADR-0010。
_Avoid_: 附件上传, 文件, 已废止的 Visual/Screenshot

**Turn**:
一次用户消息边界内的执行段：从 EventUser(N) 到 EventUser(N+1) 之间的所有事件。Turn #1 从 Task 初始 prompt 起算。内部工具循环不产生新 Turn。是变更分组、Checkpoint 与 Rewind 的基准单位（ADR-0003）。
_Avoid_: step, iteration, agent turn

**FileChange**:
从 TaskEvent 派生的一条单文件变更（create / modify / delete）。语义是「Agent 声明改了什么」；用户 Task 开始前的未提交修改不属于 FileChange（ADR-0001）。
两个前提：(1) 工具名表**按 agent 分开**——claude 用 `Edit/Write`，dsh 用 `edit/write`，查表前不做大小写归一；(2) 若该声明的**每一次**调用都失败（`is_error`）就不算变更。
_Avoid_: git change

**Baseline**:
Task 开始时工作区代码状态的参照（Git HEAD）。只读，绝不写入用户分支（ADR-0002）。
_Avoid_: snapshot, checkpoint

**Checkpoint**:
Rewind 的恢复资产，只覆盖被 Agent 实际修改过的文件（不是整个工作区快照）。绝不包含用户 Task 开始前的未提交修改（ADR-0002）。
_Avoid_: 工作区快照, commit

**Rewind**:
把代码恢复到指定 Checkpoint。Timeline 永不删除；Rewind 以事件进入 Timeline，保持可审计。
_Avoid_: undo, git checkout

**Change Summary**:
一个 Turn 的变更人读摘要（文件数、增删统计、要点）。P0 由规则生成。
_Avoid_: commit message

**Diff**:
对单文件或一组文件的变更展示。**回顾性** Diff 来自 Checkpoint/Baseline；**前瞻性** Diff（审批前）来自工具入参。
_Avoid_: patch

**Preview**:
把 Agent 改完的代码跑起来经鉴权代理在手机上看。状态：unavailable / available / recommended / running。
两种形态：**dev server**（spawn，任务终态回收）与**静态产物**（候选目录有 `.html` 时进程内 serve，终态可回看，ADR-0017）。
静态目录是一组候选（`docs/preview` 权威，另有 `docs/changes/`、`proposals/` 等）；认不出时 `PreviewStatus` 用 `convention` / `hint` / `suspected` 指路，不要静默成裸 unavailable。覆盖文件：`docs/preview.json`。
_Avoid_: 代码预览, Web IDE, `python -m http.server`

**产物（Artifact）**:
Agent 产出的可直接打开的文件（html / markdown / image / pdf）。变更 =「改了什么」；产物 =「有什么能看」。默认可访问；打开 URL 由服务端算；html/svg 经 `/file` 时必须 `CSP: sandbox`（不给 `allow-same-origin`）（ADR-0018）。
入口在「变更」文件清单行内，不在预览面板另列；时间线不重复列产物（ADR-0019）。文件清单按目录分组、**默认全展开**（不是默认收起）。
_Avoid_: 附件, 下载区, 文件管理

**规划产物（Plan Artifact）**:
节点在规划里声明要写的文档（票 `Scope` 中 `docs/… .md` 那类路径）；完成判据对它跑结构校验，结论落 `Task.ArtifactCheck`（pass / fail / fault）。与上面的**产物（Artifact）不是一回事**：产物 = Agent 产出、可直接打开的文件（走 Preview / 文件清单）；规划产物 = 节点承诺的交付文档，只参与「节点是否完成」。未声明 / 老数据（`ArtifactCheck` 为空）按任务终态正常完成。
_Avoid_: 把 `ArtifactCheck` 接进 Preview / 文件清单；把规划文档产物当成用户可见产物

**DecisionKind**:
`waiting_input` 的两种决策：`approval`（工具权限，agent 进程仍活，resolve 续跑）与 `choice`（文本选项，进程已死，resume 新进程）。启动恢复必须维持这个区分。
`choice` 目前**没有生产者**（`maybePauseForChoice` 直接返回 false），读代码/写 UI 时不要假设它可用；恢复条件与替代方案见 [notes/structured-choice.md](notes/structured-choice.md)。
_Avoid_: 把两种 waiting_input 当成同一种；把「已停用」当成「可用」

**选项（Choice / 结构化提问）**:
Agent 向用户提问并给出候选答案，用户点选后结构化回传（选项 id 而不只是文本）。**当前未落地**：能点的只有权限卡的批准/拒绝，所有提问都是正文文字 + 用户打字。ACP 的 `elicitation/create` 未实现且生态未跟上，唯一可移植的落点是 MCP 工具。见 [notes/structured-choice.md](notes/structured-choice.md)。
_Avoid_: 多选一弹窗（已废止的路径 B）、把审批按钮当选项、把正文里的 A/B/C 列表当已支持

**ToolKind / 风险档**:
审批与免审共用的工具类别：L0 `read/search/fetch/think`、L1 `edit/move`、L2 `execute/switch_mode/other`、L3 `delete`。未知/空 kind → L2。免审认 ToolKind，不认工具名。见 ADR-0008 / ADR-0015。
_Avoid_: 按工具名字符串做免审唯一真相

### 控制闭环（P1）

**Approval**:
waiting_input 时的权限/决策中断（approval / choice）。审批卡可进入前瞻性 Diff。
_Avoid_: 权限弹窗（范围过窄）

**Check**:
验证命令的统一结果。优先复用 Agent 已跑过的 test/lint/build（ADR-0005）。
_Avoid_: CI（外部概念）

**Task Outcome**:
Task 最终的结构化结果（状态、Changes、Preview、Checks、Issues、Actions）。比完整 Timeline 更适合手机端验收。
_Avoid_: summary（与 Change Summary 冲突）

**Evidence**:
多个反馈 Provider 结果的聚合，可挂到 Task / Turn / Outcome，并作为继续工作的上下文。
_Avoid_: report

**Continue**:
用户带着当前 Evidence 让 Agent 继续（由**后端**把证据整理成 Agent Context，ADR-0004）。
_Avoid_: 续问（不含证据语义）

### 推送与细粒度回退（仍有效；原 P2 存活项）

**Evidence Push**:
把 Task Outcome / Evidence 推送到 IM / Webhook。通过 Notification Provider 抽象，不绑定具体 IM。
_Avoid_: 消息轰炸

**File Rewind**:
把单个文件恢复到指定 Turn 的状态（Rewind 的文件粒度）。
_Avoid_: git restore

### Collaboration Plane（需求级闭环）—— ADR-0021（存储 ADR-0022）

> Feedback 解的是**单个 Task 内**闭环。Collaboration Plane 是超集：需求拆成若干 Task（含 planned），按依赖执行，验证失败经 Issue 回流。施工以 ADR-0021 为准；ADR-0014 为历史提案（含已取消的 GraphNode）。

**Short Path（短路径）**:
人/IM → 单个 `Task`（`RequirementID == ""`）→ Runner / Feedback / 审批。一等公民；长路径对短路径 nil-safe。
_Avoid_: 强制先建需求

**员工（产品术语，代码名 Bot）**:
IM 侧的角色化 agent 入口：一名员工 = Bot 记录 + 角色提示词（`SysPrompt`）+ 执行配置 + 工具（MCP，P1）+ 记忆（P1）。产品与 UI 统一称「员工」；代码 / 存储 / API 保留 `Bot` / `/api/bots`，不改名。分层术语：**员工**（产品）→ **Bot**（代码）→ **机器人**（渠道侧应用，如飞书机器人应用，是员工的「门」）→ **Agent / 引擎**（执行引擎 claude / dsh / codebuddy，`/agents` 页）→ **任务**（一次执行）。决策 D6（2026-12-23，见 `docs/notes/bot-product-plan.md`）。
_Avoid_: 把 Bot 叫「智能体」（与 Agent 引擎层一词两层）, 把代码标识符改名为 employee

**Bot 执行配置（BotExecConfig）**:
一台机器人上的 `Agent / Model / ProjectPath / ConversationEnabled / AllowedUsers` 五元组，决定飞书消息建出的 Task「在哪、用什么跑、谁能触发」。`Agent` 或 `ProjectPath` 为空 = 未配置，入口拒绝建任务，**绝不**回落服务进程 cwd。
_Avoid_: bot 设置, 默认目录

**Bot 对话入口（bot_flow）**:
飞书非隧道命令文本 → 按 Bot 执行配置建一条 `Task` 的唯一入口。准入顺序固定：空文本忽略 → 群聊需 @Bot → 白名单（绑定管理员豁免）→ 执行配置预检 → `message_id` 幂等。隧道命令**优先**于本入口（见 `core.Bridge.handlePieqiMessage`）。
_Avoid_: 把 IM 消息当成命令通道, 静默丢弃未授权消息

**Conversation / Topic / 会话轮（ConversationTurn）**:
飞书对话的持久归属层级，与 Task 解耦：`Conversation` 是 `(bot, chat, user)` 三元组容器；`Topic` 是会话内的主题，承载复用的 agent `session_id`（表 `topics`）；`ConversationTurn` 是一条用户消息对应的一轮执行（表 `turns`，`UNIQUE(conversation_id, message_id)` 做幂等）。**Task 是一次 attempt，失败不结束 Topic**；`ConversationEnabled=false` 时每条消息新建 Topic。正常追加不触发 Resume，只有 agent 报「会话不存在」才恢复一次。
_Avoid_: 与上文 Task 内 **Turn**（EventUser 到下一个 EventUser 的执行段）混为一谈；把 Topic 当 Task 的父子状态机

**TraceGate（结论闸门）**:
任务**完成回执**发出前的一层可反查校验：解析回答末尾的 `trace` 围栏（语言标记为 trace），在 `ProjectPath` 下执行项目自带的 `datahub verify-trace --stdin`。三档 `off`（默认，不校验）/ `mark`（校验一次，失败或未附 trace 时照常发送并标注「未校验」）/ `require`（非 0 重试一次，两次都不过则不发结论、只回失败说明）。项目没有该 CLI 时按 `off` 降级；只拦结论，不拦审批 / 受理回执。
_Avoid_: 拿闸门拦过程事件, 无 CLI 时阻断全部回答

**Long Path（长路径）**:
人/IM → `Requirement` → `SplitProposal` → 人 confirm → planned Task + `depends_on` → 依赖满足后开跑 → AC 全绿且无开放 Issue → done。
_Avoid_: 静默改图, 未确认提案直接落 Task

**Requirement（需求）**:
文件夹 + 验收总账：多个 Task、AC / Issues / 需求级事件与 `graph_version`。绑定显式 project/cwd。零 AC 时仅作挂靠容器，**不能**宣称 testing 闭环完成。
_Avoid_: 工单, ticket, 项目（Project 另有所指）, GraphNode

**planned Task（计划态任务）**:
已纳入需求图、尚未调度的 Task；**不跑 agent**。计划格 = planned Task，不再另建 GraphNode。仪表盘默认过滤 planned。
_Avoid_: GraphNode, 子任务列表挂在单 Task 下

**Plan Engineering（计划工程 Runtime）—— ADR-0023**:
长路径计划质量层。`PlanDraft` → 门禁（Decision / SystemFact / Assumption / OpenQuestion）→ 不可变 `PlanRevision` + Execution Pin → 物化 planned Task。改图须新 Revision；禁止执行静默改 `depends_on`。Node/Attempt 见 `docs/notes/failure-rework-model.md`（另票）。
_Avoid_: 单 Planner Agent 冒充整层；未过门禁即调度

**规划文档（Plan Docs）—— ADR-0025**:
需求规划期落盘的四份文档 `intent.md` / `requirement.md` / `design.md` / `tasks.md`（落点 `docs/changes/<分支末两段>/`，出章章程见 [notes/ssdd-chapters.md](notes/ssdd-chapters.md)）。**四章文档是规划期唯一真相**：AC / UC / 票与验法、结构校验对象、章节推进依据全部以文档为准（见 [ADR-0025](adr/0025-plan-docs-source-of-truth.md)）。`Requirement.Body` 只是建需求时的入口诉求快照，**body 只读**、不随文档定稿同步，不代表定稿结论。
冲突口径：body 与四章文档冲突时**以四章文档为准**；body 差异**不回写**文档、**不重跑**规划，文档定稿也不回写 body —— 两者不自动同步。口径要变走新 ADR，不静默改词义；本词条与 ADR-0025 互链。
_Avoid_: 把 body 当可编辑正文 / 需求真相；改 body 触发重新规划；以 body 覆盖文档结论；把四章文档当 body 的派生副本

**SplitProposal（拆分/展开提案）**:
split / expand 的短暂草案（内存）；confirm 前不进 Task 表。API：`PUT/GET/DELETE .../proposal`，`POST .../confirm`。校验 fail closed。
_Avoid_: 计划（与 Plan Mode 冲突）, 未确认即落库的 Task

**Task 依赖边（depends_on）**:
同需求内前置 Task id 的 DAG。无独立 graph_nodes 表。
_Avoid_: Task Graph 作为与 Task 并列的实体名（旧 0014 用语）

**Acceptance Item / AC（验收标准）**:
Requirement 上的可验收条目。Task 用 `covers_ac` 声明覆盖；Issue 钉同一 AC。
**引用 vs 负责**：任意角色的票在 `covers_ac` 里写一条 AC，只表达「本票与该 AC 有关」的改动/关联范围，不产生验收责任。
验收责任只认 `role=test` 的票；拆票闸门据此拆成「引用 / 负责」两道判据，落地见 `internal/core/split_validate.go` 的 `checkACOwnership`（与 `checkACCoverage` 并列，引用先于负责、缺负责即 fail-closed 拒绝），实现票照常可引用 AC。
_Avoid_: 需求点, 功能点

**Issue（问题单）**:
结构化可派活缺陷：severity / covers_ac / 证据链 / fix_task_id。验证失败 → 再开发**只经 Issue**；不改写已终态 Task 冒充再跑。
_Avoid_: bug（口语）, 报错, 改写旧 Task Timeline

**Store / SQLite**:
Task 与 Requirement 的持久化落在 `~/.pieqi/tasks/pieqi.db`（ADR-0022）。`TaskStore` 仍是内存索引；遗留 `tasks/*.json` 启动时迁入。禁止 Task/Requirement 双库双真相。
_Avoid_: 一任务一 JSON 为现行事实源, sessions/ 目录

### 视觉反馈（P2）—— 已废止

> Screenshot / Browser Console / Network Error / Visual Evidence 于 2026-10-15 整体移除（ADR-0012、ADR-0013）。不再是领域概念，禁止复活字段或 API。
>
> 四个 preview 子路径（`capture` / `console` / `network` / `screenshots`）显式 **410 Gone**（勿改 404：会掉进预览反代，症状与「功能没了」分不清）。
>
> **Preview 本身（P1）不受影响。** 采集服务留档在 `pieqi-ui-test/services/visual-capture`。

### 探索（P3）—— 冻结

> 下列项依赖已废止的截图/视觉层，**当前不施工**；保留词条以免与 Non-goals 混淆。

**DOM Inspection** / **Region Annotation**:
从截图反查 DOM / 框选映射为视觉输入。—— 冻结。
_Avoid_: 当作现行能力

**Task Replay**:
按 Task → Turn → Change → Check → Evidence 重放。—— 未立项。
_Avoid_: 录屏回放

### 不做（Non-goals）

**Web IDE 化**:
可写文件浏览器 / 直接编辑文件属于 IDE。查看文件属于 Feedback。
_Avoid_: 编辑模式

**Computer Use / 云桌面 / 真终端工作台**:
会把 Pieqi 从 Agent Control Plane 带向 Computer Agent。
_Avoid_: 虚拟桌面, PTY 工作台

**完整 Browser Automation**:
Preview 的目标是 Observe，不是 Control Browser。
_Avoid_: 浏览器控制

**Task 录屏**:
成本高、存储重；与「不做 Computer Use / 完整浏览器自动化」同一产品边界（ADR-0007）。
_Avoid_: 屏幕录制
