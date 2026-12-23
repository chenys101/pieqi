# Design · 员工管理台 MVP

> 章程 `ssdd-8` · 第 3 章 · 需求 id `39bcf023` · 上游 `requirement.md`（AC-1.1～6.5）
> 本章不改 AC；只定形态与落点。代码事实均于 2026-12-23 核对。

## 1. 命令注册表（core/bot_commands.go 新文件）

- `parseBotCommand(content) (cmd, arg string)`：先整条精确匹配裸别名表（lower+trim）；再斜杠首词匹配（`/x args` → cmd=x, arg=args）。别名表：approve/批准、deny/拒绝、new/新话题、status/状态、stop/停止、help/帮助。
- `Bridge.handlePieqiMessage`：隧道命令之后、botFlow 之前插 `b.handleBotCommand(msg, cmd, arg)`；命中即回复并 return，**不建任务**。
- 依赖经 `BotFlowConfig` 增 `NewTopic func(botID, chatID, userID) error`（main 接 ConversationService.NewTopic）；审批/取消/查询经 `b.pieqi.store/runner`（已有）。
- 审批：targeting（同 OriginChatID；带号前缀匹配）→ 校验 `CurrentDecision.Kind==approval` 且 `Risk!=RiskL3` → `runner.Intervene(id, Intervention{Kind:"decision", DecisionID, Choice:"approve"|"deny", Source:SourceIM})`。Intervene 内部 ResolveRepeated 已幂等；回执按返回错误/状态区分「已处理/无待决/不属于本会话」。
- 权限：`botFlow.authorized(bot, msg.UserID)` 复用（管理员豁免内置）。
- /stop：同会话最近 running → runner.Cancel；/status：store 列表过滤同会话计数 + bot 配置摘要；/help：固定文案列六命令。

## 2. 话题命令（model + conversation.go）

- `model.TopicClosed TopicState = "closed"`（新增常量；GetActiveTopic 的 SQL 已按 state='active' 过滤，sqlite 不改）。
- `ConversationService.NewTopic(botID, chatID, userID) error`：GetConversationByTriple → GetActiveTopic → State=closed + UpsertTopic；无会话/无 active 视为成功（幂等）。下一条 AppendTurn 自然新建 Topic。

## 3. 沙箱开关与提示词注入

- `model.BotExecConfig` 增 `Sandbox bool json:"sandbox"`（第六键；ed5e2024 AC-1.1 断言五键**存在**，加键不破坏）。
- `bot_flow.handle` 建任务处：`if bot.ExecConfig.Sandbox { task.SandboxMode = model.SandboxModeSandbox }`。
- **注入同源**：`core/bot_prompt.go` 新文件 `BotPromptBlocks(global, bot, senderCtx) []PromptBlock{Layer,Source,Text}`；`assembleBotPrompt(blocks, content)` = 块围栏拼接 + 原文。bot_flow 与 debug 共用；preview API 共用同一函数 → AC-4.1 逐字一致由构造保证。
  - L1 text = TaskRunner 全局 sysPrompt（经 `tr.GlobalSysPrompt()` 暴露）；L3 = bot.SysPrompt（空则块文本为「未设置」占位说明）；CTX = 渠道/发送者/时间三行（debug 为「控制台调试 / 管理员」）。
- print 去重：`task_runner.go` buildArgs 内 `if tr.sysPrompt != "" && task.OriginBotID == ""` 才 append（task 在该闭包作用域内，已核实）。

## 4. bots API（api/bots.go + router.go）

- `botDTO`：model.Bot 全字段但 SysPrompt 置空 + `has_sys_prompt` + `sys_prompt_len`；listBots/createBot/updateBot 三处响应统一（S3 §4.2）。**不改 model.Bot json tag**（落盘格式陷阱）。
- 长度上限：create/update 校验 `len([]rune(sys_prompt)) <= 2000` → 400 不落盘。
- 新路由（均 BindOpGate 内网）：`GET /api/bots/:id/prompt`（明文回显）、`GET /api/bots/:id/prompt-preview`（blocks+chars+total）、`POST /api/bots/:id/debug`（body {message}；未配置 409；建任务走 botFlow 共享构造 + Start，OriginChannel="debug"、OriginIdentity="debug-admin"、**不**调 Turn/AppendTurn）。
- debug 不进 Conversation：构造路径绕过 f.turn（直接 sessionID=""），故无 turn 记录（AC-5.1）。

## 5. 前端（web/src）

- 路由 `/employees` → `pages/EmployeesPage.vue`；侧栏 AppSidebar 导航加「员工」项（data-testid=sidebar-employees）；设置页 RobotList 头部加「管理员工」跳转按钮。
- `features/employees/`：`EmployeeList.vue`（筛选/搜索/横幅/新建弹层）、`EmployeeConfig.vue`（提示词+计数/执行配置/沙箱/白名单/渠道绑定）、`EmployeeDebug.vue`（预览/测试消息/运行卡）。复用 `components/ui`（Button/Input/Textarea/Select/Switch/Modal/Toast）与 tokens；视觉按原型 employees.html。
- `services/api/bots.ts` 增 `getBotPrompt/getBotPromptPreview/debugBot`；`types/api.ts` BotExecConfigDto 增 `sandbox: boolean`、BotDto 增 has_sys_prompt/sys_prompt_len。
- 运行卡「打开会话页」= router.push(`/sessions/${id}`)；运行历史内存态（U-3）。
- 设置页 RobotList 现有执行配置表单保留（兼容），新页为主入口。

## 6. 测试与验收形态

- 定向单测：core/bot_commands_test.go、bot_prompt_test.go、conversation_newtopic_test.go、bot_flow sandbox 子用例、task_runner print skip 子用例；api/bots_test.go 增 DTO/gate/cap/debug/preview 用例。
- 回归基线：改前（当前脏态）与改后各跑 `go test ./internal/...`，失败项一致才算无新失败（环境性失败清单见 MEMORY）。
- 隔离验收：PIEQI_HOME 独立 + PIEQI_SERVER_PORT=3200 + debug_skip_all_auth；`web/e2e/employees.spec.mjs` 双视口断言 AC-6.1～6.5；命令链路用 fake IM 事件单测覆盖（不依赖真飞书）。
- 部署后 :3000 只读复量：路由/列表/预览 API + 首页 hash 对齐。

## 7. 风险与降级

- 主工作区携带 sandbox v5 WIP：只提交本需求文件；构建含 WIP 与现网一致（intent §4）。合回 main 待 WIP 提交。
- print skip 条件依赖 OriginBotID：非 bot 任务行为不变（AC-4.2 守）。
- 命令回执走 bridge.reply（原渠道原 bot），与审批推送同路由，不串台。