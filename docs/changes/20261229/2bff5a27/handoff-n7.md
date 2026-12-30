# N7（TK-10 / TK-11）交接 · P1-C 对话体验、角色模板与渠道健康/最近活动

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N7（backend）
> 覆盖 AC：AC-19.1、AC-19.2、AC-19.3、AC-20.1、AC-20.2、AC-21.1、AC-21.2

## 1. 实现结论

- **TK-10 对话体验**（`internal/core/bot_commands.go`、`bot_flow.go`、`conversation.go`、`project_lock.go`、`task_runner.go`、`bridge.go`、`internal/channel/lark/`）
  - `/topics` 与中文别名「话题」加入命令注册表；`ConversationService.ListTopics` + `BotFlowConfig.ListTopics` 只读列出当前 `(bot, chat, user)` 会话话题（id 摘要 / 状态 / 最近时间，空态明确），不建任务；`/help` 同步。
  - 项目锁等待：`ProjectLock.AcquireWithWait` 首次发现锁被占用时回调一次（不轮询刷屏），`TaskRunner` 据此回「⏳ 排队中」回执，含前序任务号（优先本进程 `turnLocks`，回落同项目 running 最新任务）；拿到锁开始执行不再重复通知。
  - 任务完成反应：`Task.OriginMessageID` 记录入站消息 id；`NotifyOrigin` 在完成回执发出后给原消息贴 `DONE`（✅）反应（飞书 `POST /im/v1/messages/:id/reactions`）。渠道未实现 `channel.MessageReactor` 或反应失败只记告警，不影响回执与任务状态；非完成态不贴。
- **TK-11 角色模板与活动/健康 API**（`internal/core/bot_role_templates.go`、`bot_activity.go`、`internal/api/bots.go`、`router.go`）
  - 预置 3 个模板：`qa` 数据问答 / `review` 代码审查 / `req` 需求助手，各含人设 / 职责 / 工具引导三段，`Prompt` 即落 `Bot.SysPrompt` 的全文；`GET /api/bots/role-templates` 下发；`POST /api/bots` 与 `PATCH /api/bots/:id` 支持 `role_template` 一键落到 `SysPrompt`（显式 `sys_prompt` 优先、可继续编辑）；未知模板 400 且不落盘。
  - `GET /api/bots/:id/activity`（别名 `/recent-activity`，`?limit=N` 默认 20 / 上限 100）：按员工统计最近 N 条任务终态与成功率，Web 对话（`OriginChannel=web`）与飞书（`lark`）同口径计入，debug 任务同样计入、`no_debug_isolation=true` / `debug_isolated=false`，给来源徽标与来源计数。
  - `GET /api/bots/:id/channel-health`（别名 `/health`）：长连接 / webhook 状态与最近 15 分钟重连次数；断线为明确 `disconnected` + 「断线」文案；无渠道 `unbound` + 「未绑定渠道」；运行态缺失 `unknown`。飞书控制器实现 `core.ChannelHealthProvider` 并接线。
  - 合入 N9 时保留其 `BotFlow` / Web 对话入口 / `BindTurnTask` 改造：`ListTopics` 挂在统一 `BotFlow` 上，IM 与 Web 共享；`OriginMessageID` 在统一 `handleMessage` 建任务处赋值。

## 2. 自检证据

- `go test ./internal/core -run 'TestBotTopics|TestBotFlowQueue|TestBotFlowReaction|TestBotRoleTemplates|TestBotActivity|TestBotChannelHealth|TestBotWebChat' -count=1` → PASS
- `go test ./internal/api -run 'TestBotRoleTemplatesAPI|TestBotActivityAPI|TestBotChannelHealthAPI|TestBotWebChat|TestBotExecConfig|TestBotsDTOMasking|TestBotPrompt' -count=1` → PASS
- `go test ./internal/api -count=1` → PASS（全量 api 套件，合入 N9 后复测）
- `go test ./internal/core -run 'TestBot|TestProjectLock|TestConversation|TestNotifyOrigin|TestTraceGate|TestBridge' -count=1` → PASS（相关域回归）
- `go test ./internal/channel/lark -count=1` → PASS
- `go build -o build/pieqi.new.exe ./cmd/pieqi`（临时补 `web/dist` 占位以过 embed；编译后已删）→ PASS（合入 N9 后复测）

## 3. 备注

- 本节点新增单测：`TestBotTopics`、`TestBotFlowQueue`、`TestBotFlowReaction`、`TestBotRoleTemplates`、`TestBotActivity`、`TestBotChannelHealth`，API 侧 `TestBotRoleTemplatesAPI`、`TestBotActivityAPI`、`TestBotChannelHealthAPI`。
- 环境说明：沙箱下 `GOMODCACHE` 默认路径不可读，测试期临时使用工作区内 `build/.tmpmodcache` 并在结束前删除（未入库）。
- 集成：任务分支 `task/edb85292-35b2-479a-b698-d99c527625a9` 提交 `f81cdc8`，合入 N9 后合并提交 `8175de0`，已 fast-forward `feature/20261229/2bff5a27` 到该提交；本交接文档随后追加提交并再次 fast-forward。
