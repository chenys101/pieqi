# 员工（Bot）产品功能规划

> 状态：产品规划稿 v1.1（Intent 输入，未立项）
> 日期：2026-12-23
> 来源：会话 ddbbde0e 排查结论评审 + MateClaw（claw.mate.vip）对标 + 用户决策
> v1.1 变更：新增 F4 员工管理台（独立页面 + 页面调试）；术语统一推荐「员工」（D6）
> v1.2 变更：D1～D7 全部落定（2026-12-23）；术语分层表已落 `docs/CONTEXT.md`；UI 原型 `docs/ui-design/prototype/employees.html`（54 断言全绿）
> 上游事实：`docs/changes/20261209/ed5e2024/`（飞书智能体执行配置与项目内对话，主链路已落地）
> 术语：`docs/CONTEXT.md`「BotExecConfig / bot_flow」
> 阶段标记：**【MVP】** = 第一阶段交付；【P1】/【P2】= 后续迭代。

---

## 1. 背景与现状（代码事实，2026-12-23 核实）

| # | 事实 | 位置 | 产品后果 |
|---|---|---|---|
| 1 | Bot 执行配置五元组已落地（Agent/Model/ProjectPath/ConversationEnabled/AllowedUsers），飞书一句话建任务、白名单、群聊 @、幂等、项目锁、Conversation→Topic→Turn 均已实现 | `internal/core/bot_flow.go`、`conversation.go`、`project_lock.go` | 对话地基齐全 |
| 2 | **`Bot.SysPrompt` 至今无消费者**：存储/API/前端全链路存在，但注入从未实现；生效的只有 config.yaml 全局 sys_prompt | `internal/model/bot.go`；S0-S1 R2 / S3 §4.2 曾设计注入 | UI 承诺「已设预设提示词」实际不生效——欠账 |
| 3 | **审批文案与实现撕裂**：推送写「回复 /approve 或 /deny」，但 `handlePieqiMessage` 只解析隧道命令，其余全进 botFlow 建新任务 | `bridge.go`、`task_runner.go`、`agent_perm.go notifyApproval` | 飞书回 /approve 会建一条 prompt="/approve" 的新任务；IM 侧审批无闭环 |
| 4 | IM 任务恒非沙箱（bot 建任务不设 SandboxMode）；HTTP 路径读 `cfg.Sandbox.Enabled` | `bot_flow.go`、`api/tasks.go sandboxRequestedForCreate` | 沙箱策略对 IM 不生效 |
| 5 | 沙箱租约内自动放行（2026-12-22 产品口径）；OutOfLease 强制人工卡；审批有超时自动拒 + 冷却 | `agent_perm.go sandbox_in_lease` | 「沙箱 + 文字审批」可构成 IM 免 PWA 闭环 |
| 6 | **MCP 未接生产链路**：`SessionConfig.MCP` 字段存在但零生产赋值；沙箱仅允许 stdio MCP；MCP 工具默认 L2；`mcp_readonly_tools: []` | `task_runner.go`、`agent/mcp_policy.go`、`sandbox/resolver.go` | bot 用不上 MCP 工具 |
| 7 | lark 通道只发纯文本（`msg_type: text`），零卡片基建 | `internal/channel/lark/lark.go` | 卡片审批需新建事件通路，成本高 |
| 8 | sta 无现成 MCP server；自选股命令面为 `datahub group create/promote/import-blk/members`；sta 硬原则：数字必经 Tool API 且带 batch_id+as_of+版本 | sta `cmd/datahub/`、`docs/product-plan.md` | MCP 外壳需新建，契约归 sta |
| 9 | Bot 管理嵌在设置页（`SettingsPage.vue` 的 `<RobotList />`），无独立路由；`/agents` 路由已是**引擎管理页**（AgentEngineList） | `web/src/app/router.ts`、`features/settings/` | 管理台需独立页面；「智能体」一词与引擎层冲突 |

## 2. 产品定位与概念对齐

**定位**：员工（代码名 Bot）= IM 侧唯一的角色化 agent 入口。「一名员工 = 一个带角色、带工具、带记忆的助手」；
面板保留工程操作（worktree / 合并 / 发布 / 需求编排），IM 只做对话与轻审批。

### 2.1 术语统一（D6 已决策：「员工」）

**口径（已决策）：产品与 UI 全局统一称「员工」（数字员工）；代码 / 存储 / API 保留 Bot 不改名。**

| 候选 | 判断 |
|---|---|
| 智能体 | ❌ 与 Agent 引擎层冲突（`internal/agent`、`/agents` 页、`agents.enabled` 均指执行引擎）；「给智能体换模型」两层歧义 |
| 机器人 | ⚠️ 现用零迁移，但内涵=通道工具，承载不了角色+记忆+工具方向；与飞书官方「机器人」对象混层 |
| **员工** | ✅ 独立于渠道与引擎，与 MateClaw 数字员工对标一致；只改产品文案，不动代码标识符 |

**分层术语表**（立项后落 `docs/CONTEXT.md`）：

| 层 | 术语 | 指代 |
|---|---|---|
| 产品 / UI | **员工**（数字员工） | Bot 记录 + 角色提示词 + 执行配置 + 工具 + 记忆 |
| 代码 / 存储 / API | Bot / bots | `model.Bot`、`/api/bots`（不改名） |
| 渠道侧 | 机器人（飞书机器人应用） | 渠道应用凭据——员工的「门」 |
| 执行引擎 | Agent / 引擎 | claude / dsh / codebuddy / qoder，`/agents` 页 |
| 一次执行 | 任务（Task） | 员工的一次干活 |

迁移面：UI 文案（RobotList → 员工管理）、新文档与需求标题用「员工」；存量代码标识符、API 路径、`docs/changes/` 历史文档不回改。

**概念对齐（MateClaw「数字员工」≡ pieqi「Bot」）**：

| MateClaw 员工 | pieqi Bot 现状 | 本规划补齐 |
|---|---|---|
| name / role / goal / backstory | Name + SysPrompt（自由文本、未注入） | F3 结构化 + 注入 |
| agentType 可切换（Native/DSH/ACP） | ExecConfig.Agent | 已有，不动 |
| 模型钉选 | ExecConfig.Model | 已有，不动 |
| 独立工作空间 | ExecConfig.ProjectPath | 已有 + bot 私有记忆区（F1.4） |
| per-agent MCP 绑定 | 无 | F2 |
| 四文件记忆骨架 + owner 隔离 | 无（仅 agent 侧会话历史） | F1.4 |
| 5 职业模板 | 无 | F3 角色模板 |
| 渠道魔法命令 + 审批卡片 | 仅隧道命令 | F1.1（卡片延后） |

## 3. 功能全景与阶段标记

| 模块 | 功能点 | 阶段 | 一句话 |
|---|---|---|---|
| F1 基本对话 | F1.1 命令注册表 + 文字审批 | **【MVP】** | 修 /approve bug，IM 审批闭环 |
| F1 基本对话 | F1.2 Bot 级沙箱开关 | **【MVP】** | 只读问答型 bot 可开沙箱免审 |
| F1 基本对话 | F1.3 发送者上下文注入 | **【MVP】** | prompt 带上「谁在哪个群问的」 |
| F1 基本对话 | F1.4 话题命令 /new | **【MVP】** | 开新话题（续接已有） |
| F1 基本对话 | F1.5 记忆骨架（owner 三档 + 尺寸闸） | 【P1】 | 跨会话记忆，不串台不膨胀 |
| F1 基本对话 | F1.6 /topics、排队回执、✅ 反应 | 【P1】 | 对话体验补全 |
| F1 基本对话 | F1.7 飞书审批卡片 | 【P1+】 | 命令层之上的 UX 糖衣（用户已决策延后） |
| F1 基本对话 | F1.8 夜间巩固 / 记忆浏览编辑 UI / 流式卡片 | 【P2】 | 治理与富交互 |
| F2 MCP | F2.1 MCP 注册表 + 生产注入 | 【P1】 | 补 SessionConfig.MCP 缺口 |
| F2 MCP | F2.2 sta 只读查询 MCP 外壳 + 身份透传 | 【P1】 | 每人查自己的自选股 |
| F2 MCP | F2.3 bot 绑定 + 提示词引导 + 白名单同步 | 【P1】 | 工具按 bot 披露 |
| F2 MCP | F2.4 写操作审批边界 | 【P1】 | 加/删自选股走审批，不进只读白名单 |
| F3 提示词 | F3.1 Bot SysPrompt 注入（还欠账） | **【MVP】** | 三级提示词管道打通 |
| F3 提示词 | F3.2 角色模板（人设/职责/工具引导） | 【P1】 | 创建 bot 一键选角色 |
| F3 提示词 | F3.3 面板记忆/提示词编辑器 | 【P2】 | 可视化编辑 SOUL/PROFILE |
| F4 管理台 | F4.1 员工管理独立页（列表/创建/编辑/启停） | **【MVP】** | 从设置页升级为专门页面 |
| F4 管理台 | F4.2 页面调试台（提示词预览 + 测试消息） | **【MVP】** | 不进飞书也能调 bot |
| F4 管理台 | F4.3 页内执行时间线 / 渠道健康 / 最近活动 | 【P1】 | 调试台富交互 |
| F4 管理台 | F4.4 记忆浏览编辑 / MCP 绑定管理 UI | 【P1/P2】 | 依赖 F1.5 / F2 / F3.2 |

---

## 4. F1 基本对话功能

### F1.1 命令注册表 + 文字审批 【MVP】

**产品行为**：
- IM 消息以 `/` 开头（或整条精确匹配中文别名）时，在进 botFlow / LLM **之前**被统一命令分发器拦截，不烧 token、即时响应。
- MVP 命令集：`/approve [任务号]`、`/deny [任务号] [理由]`、`/new`、`/status`、`/stop`、`/help`；中文别名（批准 / 拒绝 / 新话题 / 状态 / 停止 / 帮助）。
- 匹配规则（借鉴 MateClaw 两层匹配）：**裸别名只做整条消息精确匹配**（「帮助我写周报」不触发 /help）；**斜杠形式按首词匹配、参数透传**。
- 审批 targeting：不带任务号默认**本会话最近一条待决**；回执必须复述任务号 + 操作摘要 + 风险等级，批错可追溯。
- 权限：仅白名单用户可批（管理员绑定豁免沿用）；**L3 硬边界（删除 / git push / 工作区外写）文字不可豁免**，回复引导去 PWA（D1 已决策）。
- 幂等：已 settled 的决策重复批准回「已处理」，不报「no pending」（沿用审批幂等口径）。
- 文案同步修正：审批推送文案与可用命令一致；未实现卡片前不承诺按钮。

**现状基础**：隧道命令优先层已在（`handlePieqiMessage`），升级为命令注册表即可；审批卡 / 超时 / 幂等 / decision 审计齐全，只缺 IM 解析层。
**验收方向**：飞书回 /approve → 待决任务续跑 + 回执；回 /deny → 拒绝 + 回执；「帮助我写周报」正常建任务；L3 请求文字批准被拒并引导 PWA。

### F1.2 Bot 级沙箱开关 【MVP】

**产品行为**：每台 bot 执行配置增沙箱开关，**默认关**（D2 已决策）；只读问答型 bot 显式开启。
开启后：租约内操作免审直跑（既有 sandbox_in_lease 口径）；越界 OutOfLease 走 F1.1 文字审批；沙箱不可用 fail-closed 并回执明确原因。
**风险告知**：bot 任务 WorktreePath=ProjectPath（project_root 布局），全根 ACL stamp 大目录慢 + git 卫生门禁可能拒绝——开关文案需提示，不默认全开。
**现状基础**：沙箱引擎、租约、卫生检查齐全；bot_flow 建任务处按配置写入 SandboxMode 即可。

### F1.3 发送者上下文注入 【MVP】

bot 任务的 prompt 自动带上 Channel / Sender / Chat 上下文行（群聊含群名），agent 知道「谁在问」。
现状：OriginIdentity/OriginChatID 已存储但**未注入 prompt**。借鉴 MateClaw 零配置发送者上下文。

### F1.4 话题命令 /new 【MVP】

`/new`（新话题）开新 Topic，旧话题归档可续接；Conversation→Topic→Turn 与失败不终结话题已实现，命令只是入口。

### F1.5 记忆骨架 【P1】

借鉴 MateClaw 身份化记忆，**抄机制不抄全家桶**：

- **owner_key 归一**：`lark:<OriginIdentity>`；三档可见性 **PERSONAL=(bot,user) / TEAM=bot 级 / GLOBAL=全局**；抽取默认进 PERSONAL，个人偏好不串台。
- **落盘**（D3 已决策）：`~/.pieqi/bots/<id>/memory/`（bot 私有区，不污染项目仓库）：
  - `SOUL.md`：角色人设（SysPrompt 的结构化归宿）
  - `PROFILE.md` / `MEMORY.md`：用户画像 / 决策与上下文（提取器写入）
  - `memory/YYYY-MM-DD.md`：每日笔记，追加、**不注入**，供整合
- **两段式注入**：TEAM/GLOBAL 烤进 system prompt（可缓存）；PERSONAL 每轮按 owner 预取。
- **异步提取**：任务完成回调（OnTaskCompleted）后在响应路径外提取；门槛（≥4 条消息、末条 ≥10 字符）+ 同桶 5 分钟冷却 + 同桶加锁跳过；「记住这个」显式请求绕过门槛。
- **尺寸闸（MVP 后的 P1 必带两道）**：① 注入预算（常驻块字符/条数上限，LRU 丢最老，**块尾披露省略条数**）② 文件上限（在 `##` 标题边界截断留头部）。夜间巩固（条目只减不增不变量）放 P2。
- **防注入**：压缩摘要以用户消息形式注入，不提升为系统指令。
- **分工口径**：宿主记忆管跨会话/跨 agent 长期事实；agent 侧会话历史管话题内短期。两层不互相替代。
- **不抄**：Dreaming 打分 emergence、信任度衰减、晨报卡片、矛盾收件箱（P2 再议）；事实层 per-owner 投影（MateClaw 自认未补齐）。

### F1.6 对话体验补全 【P1】

`/topics` 列话题；项目锁等待时「排队中」回执；处理完给入站消息贴 ✅（DONE reaction，低成本高感知）。

### F1.7 飞书审批卡片 【P1+，用户已决策 MVP 不做】

MateClaw v1.4.0 有（同意/拒绝按钮注入合成 /approve /deny）。pieqi 零卡片基建，需新建 card.action.trigger 事件通路 + 卡片状态管理 + 竞态处理，中高复杂度。
**决策（2026-12-23）**：MVP 只做文字审批；命令注册表做对后，卡片是薄层追加，不返工。

### F1.8 治理与富交互 【P2】

夜间巩固、记忆浏览/精确编辑 UI（章节级匹配 + 歧义冲突 + 切换隔离）、流式卡片、技能自进化（reflection/mining，治理成本高，仅观察）。

---

## 5. F2 MCP 管理与 sta 工具接入 【P1】

### F2.1 MCP 注册表 + 生产注入

pieqi 集中管理 MCP server（stdio 命令/参数/env），补上 `SessionConfig.MCP` 生产赋值（今日零赋值）；沙箱下仅 stdio（既有策略）。

### F2.2 sta 只读查询 MCP 外壳 + 身份透传

- 把 sta datahub 固定查询 Tool 包成 stdio MCP：自选股成员（group members）、行情、筛选结果、报告、verify-trace。
- **输出必带 batch_id + as_of + 版本**（sta 硬原则）；agent 不得自由读 SQLite / .blk。
- **身份透传**（借鉴 MateClaw endUserId）：把 OriginIdentity（open_id）经 env/参数传给 sta MCP → **每人查自己的自选股**；sta 侧定 group 归属契约（如 `manual:<owner>` 映射）。
- **外壳归属 sta 仓**（D4 已决策）：契约所有者提供外壳，pieqi 只做注册与绑定。

### F2.3 bot 绑定 + 提示词引导 + 白名单同步

- ExecConfig 增 `mcp_servers` 绑定列表；**渐进式披露**：提示词只注入该 bot 绑定工具的引导段（「查自选股用 X、数字必须来自工具、无溯源不下结论」），不全量倾倒。
- 只读工具自动同步进 `mcp_readonly_tools` 白名单 → 沙箱内 InLease 免审直跑。

### F2.4 写操作审批边界

加/删自选股（group create/promote/import-blk）**不进只读白名单**：默认 L2 → 走 F1.1 文字审批；后续可改确定性服务端接口。

---

## 6. F3 提示词多级配置

### F3.1 三级管道 + Bot 级注入 【MVP，还 R2 欠账】

| 层 | 来源 | 状态 |
|---|---|---|
| L1 全局 | config.yaml sys_prompt | 已生效 |
| L2 项目 | 项目内 AGENTS.md / CLAUDE.md | agent 原生读取，pieqi 不重复造 |
| L3 Bot | Bot.SysPrompt（按 OriginBotID 注入） | **未落地，MVP 补齐** |

- 覆盖规则：**具体层覆盖通用层**，与模型优先级链（会话钉选 > bot 配置 > agent 默认）同一口径。
- 安全口径沿用 S3 已定案：外网列表只下发 `has_sys_prompt` + `sys_prompt_len`；明文走内网回显端点；长度上限；**禁用 `json:"-"`**（model.Bot 同时是落盘格式）。
- 注入时附带 F1.3 发送者上下文。

### F3.2 角色模板 【P1】

SysPrompt 结构化为「人设 / 职责 / 工具引导」三段（借鉴 MateClaw role/goal/backstory + 5 职业模板）；
预置模板：数据问答 / 代码审查 / 需求助手；创建 bot 一键选用；F2.3 工具引导段自动追加。

### F3.3 面板编辑器 【P2】

面板编辑 bot 的 SOUL/PROFILE（借鉴 MateClaw AGENTS.md 编辑器）；项目级 AGENTS.md 留在仓库不动。

---

## 7. F4 员工管理台（独立页面 + 页面调试）

### F4.1 员工管理独立页 【MVP】

**产品行为**：
- 新增顶级路由 `/employees`「员工管理」，从设置页嵌入式 `<RobotList />` 升级为专门页面；设置页保留入口卡片跳转。
- **列表**：名称 / 角色模板 / 渠道绑定状态（飞书应用已绑 / 未绑）/ 引擎与模型 / 项目路径 / 沙箱开关 / 启停状态 / 最近活动。
- **创建**：复用一键扫码创建（larkreg device flow，既有）；创建时选角色模板（P1 前为自由提示词）。
- **编辑**：执行配置五元组 + 沙箱开关（F1.2）+ 提示词（F3.1 三段结构）+ 白名单；保存校验沿用既有口径（路径非法 400 不落盘、secret 不回显）。
- **启停 / 删除**：停用即 bot_flow 拒绝建任务并回提示；删除走既有守门。
- API 不变（`/api/bots`），纯前端页面升级 + 少量聚合接口。

### F4.2 页面调试台 【MVP 简版】

**产品行为**：在员工详情页内直接调试，不必往返飞书。
- **提示词组装预览**：只读展示即将注入的完整 prompt——L1 全局 + L3 员工提示词 + 发送者上下文（P1 再加记忆注入段），「所见即所注入」，调提示词立刻看效果。
- **测试消息**：管理员在页面输入一条消息 → 走**真实 bot_flow 路径**建 Task 执行（D7 已决策：真跑，不做 dry-run 假执行）；身份=管理员（白名单豁免沿用）；任务标记 `OriginChannel=debug`。
- **看执行**：MVP 跳转到既有会话页（`/sessions/:id`）观察事件流 / 审批卡 / 回复；页内嵌时间线放 P1（F4.3）。
- **统计隔离**：debug 任务不计入真实对话指标；**项目锁 / 沙箱 / L3 审批规则与真实任务完全一致**——调试不产生安全豁免。

**现状基础**：bot_flow 建任务链路、会话页、审批卡齐全；调试台=合成一条 IM 消息注入同一入口 + prompt 预览（依赖 F3.1 注入管道，两者同批交付正好互验）。

### F4.3 页内执行时间线 / 渠道健康 / 最近活动 【P1】

调试台内嵌事件流（工具调用 / 审批 / 回复预览）；渠道连接健康（长连接 / webhook 状态、重连窗口）；员工最近任务与成功率。

### F4.4 记忆浏览编辑 / MCP 绑定管理 UI 【P1/P2】

记忆文件浏览与章节级编辑（依赖 F1.5）；MCP server 绑定勾选与只读白名单可视化（依赖 F2）；角色模板选择器（依赖 F3.2）。

---

## 8. MVP 范围汇总

**MVP 一句话：能对话、能审批、有角色、可管理可调试。**

| # | 功能点 | 性质 |
|---|---|---|
| 1 | F1.1 命令注册表 + 文字审批（/approve /deny /new /status /stop /help + 中文别名 + 两层匹配） | 修 bug + 闭环 |
| 2 | F1.2 Bot 级沙箱开关（默认关） | 新配置 |
| 3 | F1.3 发送者上下文注入 | 补注入 |
| 4 | F1.4 /new 话题命令 | 命令入口 |
| 5 | F3.1 Bot SysPrompt 三级注入 + 脱敏/回显/长度上限 | 还欠账 |
| 6 | F4.1 员工管理独立页（/employees，列表/创建/编辑/启停） | 设置页升级 |
| 7 | F4.2 页面调试台简版（提示词预览 + 测试消息真跑 + 跳会话页） | 调试闭环 |

**MVP 不含**：记忆骨架、MCP、角色模板、卡片审批、流式卡片、夜间巩固、页内执行时间线（F4.3）。
**MVP 验收方向**（立项后细化为 AC）：
- 飞书 /approve → 待决任务续跑 + 复述回执；/deny → 拒绝 + 回执；重复批准幂等。
- 「帮助我写周报」不触发命令、正常建任务；/approve 不再建出新任务。
- L3 请求文字批准被拒并引导 PWA。
- 员工管理页编辑 SysPrompt → 飞书对话可观测到角色行为变化；外网 GET /api/bots 无明文。
- 沙箱开关开启的 bot：租约内免审直跑；越界走文字审批；沙箱不可用 fail-closed 有回执。
- 调试台：提示词预览与真实注入一致；测试消息建出 debug 标记任务并可在会话页观察；debug 任务不进真实对话统计。

## 9. 边界与不做

- 不做（沿用 ed5e2024 排除项）：主动推送、定时调度、notify 契约、STA 专属命令、多 bot 共享 profile、多 Bot 并发调度改造。
- 不做：IM 侧重工程操作（worktree / 合并 / 发布 / 需求编排留面板）。
- 不做：完整 Wiki 知识图谱、A2A、内容工作室类垂直链路。
- 群聊保持**必须 @bot**（与 MateClaw 默认不要求 @ 相反，降噪口径已定）。
- L3 硬边界永远人工审（PWA），文字/卡片均不可豁免（D1 已决策）。
- 调试任务与真实任务**同规则**（项目锁 / 沙箱 / L3 审批），仅来源标记（debug）与统计隔离，不产生安全豁免。

## 10. 决策点

| # | 问题 | 结论 | 状态 |
|---|---|---|---|
| D1 | L3 硬边界能否文字审批豁免 | **否，必须 PWA** | **已决策（2026-12-23）** |
| D2 | 沙箱默认值 | **Bot 级开关默认关**，只读问答 bot 显式开 | **已决策（2026-12-23）** |
| D3 | 记忆落盘位置 | **`~/.pieqi/bots/<id>/memory/` + owner 三档** | **已决策（2026-12-23）** |
| D4 | sta MCP 外壳归属 | **sta 仓**（契约所有者提供外壳） | **已决策（2026-12-23）** |
| D5 | 飞书卡片审批 | MVP 不做，P1+ 薄层追加 | **已决策（2026-12-23）** |
| D6 | 全局术语：员工 / 机器人 / 智能体 | **员工**（产品/UI），代码保留 Bot；智能体与引擎层冲突弃用 | **已决策（2026-12-23）** |
| D7 | 调试台测试消息是真跑还是 dry-run | **真跑**（走真实 bot_flow，debug 标记 + 统计隔离） | **已决策（2026-12-23）** |

## 11. 对标参考（MateClaw，claw.mate.vip）

| 借鉴项 | 它的机制 | 落点 |
|---|---|---|
| 身份化记忆 | owner_key + PERSONAL/TEAM/GLOBAL；两段式注入；异步提取门槛/冷却/锁；注入预算/夜间巩固/文件上限三道闸；条目只减不增；摘要以用户消息注入防提权 | F1.5 |
| 渠道魔法命令 | 进 LLM 前统一分发；裸别名整条精确匹配 / 斜杠首词匹配；中英别名 | F1.1 |
| 审批闭环 | 飞书卡片按钮注入合成 /approve /deny（卡片是命令层糖衣） | F1.1 / F1.7 |
| per-agent MCP + 身份透传 | endUserId 透传 MCP，终端用户数据隔离；渐进式工具披露 | F2 |
| 数字员工模板 | role/goal/backstory + 职业模板；AGENTS.md 编辑器 | F3.2 / F3.3 |
| 轻量回执 | DONE reaction ✅；发送者上下文零配置注入 | F1.3 / F1.6 |
| 已有等价物（不重复造） | Runtime Contract ≈ 我们的 Task/agent 解耦；Durable Goals ≈ SSDD 节点票 + EvidenceRef；Tool Guard ≈ 沙箱租约 + RiskOfKind | — |

## 12. 落地路径

本文档是**产品规划（Intent 输入）**，不是实现方案。按 SSDD 四章立项：
Intent（本文档 §1～§10 收敛诉求）→ Requirement（UC/AC，MVP 七个功能点逐条出 AC）→ Design（命令注册表形态、注入管道、沙箱开关字段、/employees 页面与调试台）→ Split（拆票，test 票认领每条 AC）。
建议 MVP 单独立一个需求分支；F2/F1.5 各自独立需求，不塞进 ed5e2024 收尾。
D6 已决策（2026-12-23）：术语分层表已落 `docs/CONTEXT.md`（「员工（产品术语，代码名 Bot）」条目，Bot/机器人/Agent 各归其层）；UI 文案随 F4.1 实现迁移（原型 `employees.html` 已全用「员工」）。