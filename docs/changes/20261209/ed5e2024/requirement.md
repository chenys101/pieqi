# Requirement · 飞书智能体执行配置与项目内对话

> 章程 `ssdd-8` · 第 2 章（Requirement）· 需求 id `ed5e2024-a254-4f20-b9a8-998abd8c88c0`
> 上游：`docs/changes/20261209/ed5e2024/intent.md`（I-1～I-6，§8 十条默认值）
> 落点：`docs/changes/20261209/ed5e2024/requirement.md`
> 本章只写产品行为与验收标准：不写实现方案、不拆票。
> **不含「评审既有文档」结论表**：诉求对象是代码行为，输入里的设计定稿按已评审契约接收（`intent.md` §4.1），无可逐条评审的上游文档。

## 1. 口径与约束

- **入口口径**：一个 Bot 一份执行配置，飞书消息只提供「文本」，不提供 agent / model / 路径。任务执行参数唯一来源是该 Bot 的配置。
- **身份口径**：白名单匹配 `open_id` 优先、缺失回落 `user_id`（与 `internal/channel/lark/lark.go:311-315` 的既有解析一致）。
- **默认拒绝**：`AllowedUsers` 为空视为「无人可用」，非管理员一律拒绝；不做「空 = 全员放行」（`intent.md` U-1）。
- **不回落**：配置缺失或路径非法时拒绝建任务并回明确提示，**不得**回落到服务进程 cwd。
- **兼容**：存量 Bot 无执行配置字段时按「未配置」处理，行为同上；不因缺字段崩坏、不静默补默认路径。
- **会话口径**：Conversation 由 `(bot, chat, user)` 唯一确定；Topic 是续接单位；Task 只是其中一次 attempt，失败不终结 Topic。
- **闸门口径**：TraceGate 三档 `off / mark / require`，默认 `off`（`intent.md` U-8）；`require` 档校验非 0 重试一次，仍失败则不发送结论。
- **并发口径**：项目级执行锁按 `ProjectPath` 隔离，turn 级持有，进入 `waiting_input` 释放；不同 ProjectPath 不互相阻塞。
- **容量**：单 Topic 的 transcript 轮数与字节上限本章不拍（见 §5 U-13），实现期限流即可。

## 2. UserCase

### UC-1 维护 Bot 执行配置

- 角色：管理员（面板设置页）。
- 触发与前置：已有 Bot；打开设置页 Bot 卡片；后端 bots store 可用。
- 主流程：1) 编辑 Agent、Model、ProjectPath、ConversationEnabled、AllowedUsers 2) 保存 3) 列表回显 4) 下一次飞书消息按新配置生效。
- 分支与异常：ProjectPath 不存在 / 非目录 / 符号链接越界 → 拒绝保存并提示，原配置不变；Model 留空 → 继承 agent 默认模型；AppSecret 不得因保存被回显；AllowedUsers 重复项去除。
- 对应诉求：I-1、I-5。

- **AC-1.1** `GET /api/bots` 返回的每个 Bot 含 `exec_config` 对象，且 `agent`、`model`、`project_path`、`conversation_enabled`、`allowed_users` 五键齐全（空值显式给出，不省略键）。

  - 验法：HTTP `GET /api/bots`
  - reach：`/api/bots`
  - probe：`.exec_config.agent`、`.exec_config.allowed_users`、`.exec_config.conversation_enabled`
  - assert：`bots.every(b => b.exec_config && 'project_path' in b.exec_config && Array.isArray(b.exec_config.allowed_users))`

- **AC-1.2** 保存不存在的 ProjectPath 时接口返回 400 且 Bot 配置保持原值；目录存在但为文件、或解析后越出允许根目录，同样拒绝。

  - 验法：`go test ./internal/api -run TestBotExecConfigRejectInvalidProjectPath`
  - reach：`internal/api/bots.go`
  - probe：`internal/api/bots_test.go`、`internal/core/bots_store.go`
  - assert：`resp.status === 400 && stored.project_path === before.project_path`

- **AC-1.3** 设置页五个字段可编辑、保存后回显；页面与响应中不出现 AppSecret 明文输入项。

  - 验法：`web/e2e/bot-exec.spec.mjs` @1440
  - reach：`/settings/bots`
  - probe：`.bot-exec-form .exec-agent`、`.bot-exec-form .exec-allowed`、`.bot-exec-form .exec-path`
  - assert：`form.exec_secret === undefined && savedBanner.visible === true`

### UC-2 飞书一句话建任务

- 角色：白名单内的飞书用户（单聊）。
- 触发与前置：Bot 已配置完整执行配置；用户向 Bot 发一条非空文本。
- 主流程：1) 收到消息 2) 白名单通过 3) 按 Bot 配置建 1 条 Task（`project_path` / `agent` / `model` 全部来自配置）4) 回一条受理回执。
- 分支与异常：ProjectPath / Agent 未配置 → 不建任务，回「未配置」提示；空文本或纯 @ → 忽略；同一条 `message_id` 重复投递 → 只建一条 Task。
- 对应诉求：I-2。

- **AC-2.1** 单聊发一条非空文本后新增 1 条 Task，其 `project_path`、`agent`、`model` 与 Bot 执行配置逐项相等，且请求中无用户提供的路径。

  - 验法：`go test ./internal/core -run TestBridgeBotCreatesTaskFromExecConfig`
  - reach：`internal/core/bridge.go`
  - probe：`internal/core/bridge_bot_task_test.go`
  - assert：`tasks.length === 1 && task.project_path === bot.exec_config.project_path && task.agent === bot.exec_config.agent`

- **AC-2.2** Bot 未配置 ProjectPath 时不建 Task，并回一条含「未配置」字样的提示；不得以进程 cwd 或空路径建任务。

  - 验法：`go test ./internal/core -run TestBridgeBotRejectsMissingExecConfig`
  - reach：`internal/core/bridge.go`
  - probe：`internal/core/bridge_bot_task_test.go`
  - assert：`tasks.length === 0 && reply.includes('未配置') && tasks.every(t => t.project_path !== process.cwd())`

- **AC-2.3** 同一 `message_id` 重复投递（飞书重推）只产生 1 条 Task。

  - 验法：`go test ./internal/core -run TestBridgeBotMessageIDIdempotent`
  - reach：`internal/core/bridge.go`
  - probe：`internal/core/bridge_bot_task_test.go`
  - assert：`created === 1`

### UC-3 白名单与群聊准入

- 角色：白名单内用户、非白名单用户、群聊成员。
- 触发与前置：单聊直接发言；群聊需 @Bot。
- 主流程：1) 解析发送者身份 2) 群聊校验 @Bot 3) 白名单校验 4) 通过则建任务，回复 @ 提问者。
- 分支与异常：非白名单 → 不建任务、回拒绝提示；群聊未 @Bot → 不响应；长连接模式下 @ 解析同样生效；群聊回复带 @ 提问者。
- 对应诉求：I-3。

- **AC-3.1** 非白名单用户（不在 `allowed_users`）的消息不建 Task，并回一条含「未授权」字样的提示。

  - 验法：`go test ./internal/core -run TestBridgeRejectsNonAllowedUser`
  - reach：`internal/core/bridge.go`
  - probe：`internal/core/bridge_allowlist_test.go`
  - assert：`tasks.length === 0 && reply.includes('未授权')`

- **AC-3.2** 长连接路径解析 mentions：@Bot 的消息 `MentionBot=true`，未 @ 的为 `false`；两种模式下同一事件结论一致。

  - 验法：`go test ./internal/channel/lark -run TestConvertP2MessageMentions`
  - reach：`internal/channel/lark/longconn.go`
  - probe：`internal/channel/lark/longconn_test.go`
  - assert：`msg.MentionBot === true && plain.MentionBot === false`

- **AC-3.3** 群聊中未 @Bot 的消息不产生 Task；@Bot 的消息只产生 1 条。

  - 验法：`go test ./internal/core -run TestBridgeGroupRequiresMention`
  - reach：`internal/core/bridge.go`
  - probe：`internal/core/bridge_group_test.go`
  - assert：`tasksAfterPlain.length === 0 && tasksAfterMention.length === 1`

- **AC-3.4** 群聊回复以 `<at user_id="…">` 形式 @ 提问者，且指向本条消息的发送者（人验：真机飞书群）。

  - 验法：人验：真机飞书群 @Bot 提问，看回复首段
  - reach：飞书群会话
  - probe：`#chat-message-list`
  - assert：`replyText.startsWith('@') && replyText.includes(askerName)`

### UC-4 项目内取数与数字可反查

- 角色：白名单用户（提问者）、执行 agent。
- 触发与前置：Task 在 `ProjectPath` 内执行；回答含数字；项目可选自带 `datahub verify-trace`。
- 主流程：1) agent 在 `ProjectPath` 内执行、调项目 CLI 取数 2) 回答附 trace 块 3) TraceGate 按档校验 4) 通过则发送，未通过按档处理。
- 分支与异常：`off` 不校验；`mark` 发送但标注；`require` 首次非 0 重试一次，仍非 0 不发送结论、回失败说明；项目没有 `verify-trace` 时按 `off` 处理。
- 对应诉求：I-4。

- **AC-4.1** 执行 agent 的工作目录等于 `Task.ProjectPath`（解析后的绝对路径），不是服务进程目录。

  - 验法：`go test ./internal/agent -run TestSessionWorkingDirFromTask`
  - reach：`internal/agent/session.go`
  - probe：`internal/agent/session_test.go`
  - assert：`session.cwd === filepath.resolve(task.project_path)`

- **AC-4.2** `TraceGate=require` 且首次校验返回非 0 时重试一次；两次均非 0 时不发送结论，只发一条失败说明。

  - 验法：`go test ./internal/core -run TestTraceGateRequireRetryThenBlock`
  - reach：`internal/core/trace_gate.go`
  - probe：`internal/core/trace_gate_test.go`
  - assert：`verifyCalls === 2 && sent === 0`

- **AC-4.3** `TraceGate=mark` 时结论照常发送，但带「未校验 / 校验未通过」标注；不重试。

  - 验法：`go test ./internal/core -run TestTraceGateMarkAnnotates`
  - reach：`internal/core/trace_gate.go`
  - probe：`internal/core/trace_gate_test.go`
  - assert：`verifyCalls === 1 && sent === 1 && answer.trace_marked === true`

- **AC-4.4** `TraceGate=off` 时不调用 `verify-trace`，回答行为与现状一致（不新增字段、不改变文案）。

  - 验法：`go test ./internal/core -run TestTraceGateOffSkipsVerify`
  - reach：`internal/core/trace_gate.go`
  - probe：`internal/core/trace_gate_test.go`
  - assert：`verifyCalls === 0 && sent === 1`

### UC-5 多轮主题与恢复

- 角色：飞书用户（同一 Conversation 内继续提问）。
- 触发与前置：同一 `(bot, chat, user)` 的第二条及以后消息；`ConversationEnabled=true`。
- 主流程：1) 找到该 Conversation 2) 归入当前 Topic 3) AppendTurn 追加一轮 4) 复用 `session_id` 续接。
- 分支与异常：Task 失败 → Topic 仍 active、下一条消息可继续；agent 会话丢失 → 仅此时 Resume 续跑；`ConversationEnabled=false` → 每条消息新建 Topic。
- 对应诉求：I-5。

- **AC-5.1** 同一 `(bot, chat, user)` 连发两条消息后，Conversation 只有 1 个、Topic 只有 1 个，turn 数为 2，第二条复用同一 `session_id`。

  - 验法：`go test ./internal/core -run TestConversationAppendTurnSameTopic`
  - reach：`internal/core/conversation.go`
  - probe：`internal/core/conversation_test.go`
  - assert：`conversations === 1 && topics === 1 && turns === 2 && topic.session_id === firstSessionID`

- **AC-5.2** 一次 Task 失败后 Topic 状态保持 active，下一条消息仍追加到同一 Topic（不新建、不报错）。

  - 验法：`go test ./internal/core -run TestTopicSurvivesFailedAttempt`
  - reach：`internal/core/conversation.go`
  - probe：`internal/core/conversation_test.go`
  - assert：`topic.state === 'active' && topics === 1`

- **AC-5.3** 正常追加不触发 Resume；仅在 `session_id` 丢失（agent 报会话不存在）时 Resume 一次并续接成功。

  - 验法：`go test ./internal/core -run TestResumeOnlyOnSessionLost`
  - reach：`internal/core/conversation.go`
  - probe：`internal/core/conversation_test.go`
  - assert：`normalResumeCalls === 0 && recoveryResumeCalls === 1`

- **AC-5.4** `ConversationEnabled=false` 时每条消息新建 Topic，第二条的 `session_id` 不同于第一条。

  - 验法：`go test ./internal/core -run TestConversationDisabledNewTopicPerMessage`
  - reach：`internal/core/conversation.go`
  - probe：`internal/core/conversation_test.go`
  - assert：`topics === 2 && secondSessionID !== firstSessionID`

### UC-6 项目级执行锁

- 角色：同一 ProjectPath 上的两个并发提问者。
- 触发与前置：两个 turn 同时尝试在同一个 `ProjectPath` 执行。
- 主流程：1) 进入 turn 前获取按 `ProjectPath` 的 OS 文件锁 2) 执行 3) 完成或进入 `waiting_input` 时释放。
- 分支与异常：等待超时 → 回「排队中」提示，不静默失败；不同 ProjectPath → 并行不阻塞；进程崩溃 → 锁随句柄释放。
- 对应诉求：I-5。

- **AC-6.1** 同一 ProjectPath 的两个 turn 串行执行：第二个在第一个释放后才开始，完成顺序与获取顺序一致。

  - 验法：`go test ./internal/core -run TestProjectLockSerializesSameProject`
  - reach：`internal/core/project_lock.go`
  - probe：`internal/core/project_lock_test.go`
  - assert：`order.join(',') === 'turn-a,turn-b'`

- **AC-6.2** turn 进入 `waiting_input` 即释放锁，第二个 turn 随即开始执行（不必等第一个完成）。

  - 验法：`go test ./internal/core -run TestProjectLockReleasedOnWaitingInput`
  - reach：`internal/core/project_lock.go`
  - probe：`internal/core/project_lock_test.go`
  - assert：`secondStarted === true && firstStatus === 'waiting_input'`

- **AC-6.3** 不同 ProjectPath 的两个 turn 并行，总耗时显著小于串行（不超过单次耗时的 1.5 倍）。

  - 验法：`go test ./internal/core -run TestProjectLockParallelDifferentProjects`
  - reach：`internal/core/project_lock.go`
  - probe：`internal/core/project_lock_test.go`
  - assert：`elapsed < single * 1.5`

- **AC-6.4** 锁实现为 OS 级文件锁（跨进程有效），不是进程内 mutex。

  - 验法：源码 `internal/core/project_lock.go`
  - reach：`internal/core/project_lock.go`
  - probe：`internal/core/project_lock.go`
  - assert：`/flock|LockFileEx|syscall\.Flock/.test(source)`

### UC-7 回复路由到来源 Bot

- 角色：多 Bot 部署的管理员 / 用户。
- 触发与前置：由某个 Bot 发起的 Task 产生回复。
- 主流程：1) 建任务时记录 `OriginBotID` 2) 回复时按 `OriginBotID` 选 sender 与凭据 3) 发到原会话。
- 分支与异常：`OriginBotID` 为空（面板建任务 / 老数据）→ 走现有默认 sender，不报错；来源 Bot 已删除 → 回落到默认 sender 并记日志。
- 对应诉求：I-5、I-3。

- **AC-7.1** 经飞书创建的任务 `OriginBotID` 等于来源 Bot 的 ID，并随任务持久化。

  - 验法：`go test ./internal/core -run TestTaskOriginBotIDFromChannel`
  - reach：`internal/core/bridge.go`
  - probe：`internal/core/bridge_bot_task_test.go`
  - assert：`task.origin_bot_id === 'bot-b'`

- **AC-7.2** 回复使用 `OriginBotID` 对应的 sender 与凭据，发送目标为该任务原 `ChatID`。

  - 验法：`go test ./internal/core -run TestReplyRoutesViaOriginBot`
  - reach：`internal/core/push.go`
  - probe：`internal/core/push_test.go`
  - assert：`sentVia === 'bot-b' && sentChatID === task.chat_id`

- **AC-7.3** `OriginBotID` 为空的任务回复不报错，走默认 sender；来源 Bot 已不存在时回落默认 sender 并留下告警日志。

  - 验法：`go test ./internal/core -run TestReplyFallsBackWithoutOriginBot`
  - reach：`internal/core/push.go`
  - probe：`internal/core/push_test.go`
  - assert：`err === null && sentVia === 'default' && warned === true`

## 3. 追溯矩阵

| 诉求 | UC | AC |
|---|---|---|
| I-1 Bot 执行配置 | UC-1 | AC-1.1、AC-1.2、AC-1.3 |
| I-2 一句话建任务 | UC-2 | AC-2.1、AC-2.2、AC-2.3 |
| I-3 白名单 + 群聊 @ | UC-3 | AC-3.1、AC-3.2、AC-3.3、AC-3.4 |
| I-4 项目内取数 + 数字可反查 | UC-4 | AC-4.1、AC-4.2、AC-4.3、AC-4.4 |
| I-5 实体分离（Conversation/Topic） | UC-5 | AC-5.1、AC-5.2、AC-5.3、AC-5.4 |
| I-5 项目级执行锁 | UC-6 | AC-6.1、AC-6.2、AC-6.3、AC-6.4 |
| I-5 OriginBotID + I-3 回复 @ | UC-7 | AC-7.1、AC-7.2、AC-7.3 |
| I-6 不做项 | —（由 §4 约束承接） | — |

## 4. 约束补充

- **权限**：白名单只作用于 Bot 消息入口，不改 `internal/auth` 的 CF Access / `?token=` 模型；管理员特权命令（隧道 / API）仍按 `BotRoleAdmin` 判定。
- **兼容**：新增 Task 列 `OriginBotID` 须对存量数据可空；存量 Bot 无 `exec_config` 时按未配置处理；`TraceGate` 默认 `off` 不影响现有项目。
- **不新增入口**：不改 Webhook 验签（`verify_token` 校验保持原样）；不新增 IM 渠道。
- **可观测**：`require` 档拦截、白名单拒绝、锁等待超时三类事件须有日志，便于事后反查「为什么没回答」。

## 5. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| U-11 | 群聊里非白名单用户 @Bot 是否回复拒绝 | 回复（与单聊一致） | 群内噪音不可接受时改成静默 |
| U-12 | 一个 Conversation 是否允许同时挂多个 active Topic | 只保留 1 个 active Topic，新话题归档旧话题 | 若产品要「并行话题」，UC-5 需扩 |
| U-13 | Topic transcript 的轮数 / 字节上限 | 实现期限流，默认保留最近 50 轮 | 长对话实测溢出后再定 |
| U-14 | 锁等待超时时长与提示文案 | 30s 后回「前面还有任务，稍候再问」 | 实测长任务平均时长后再调 |
| U-15 | Agent 未安装 / 启动失败时是否算「配置错误」 | 建任务成功、任务失败并回失败原因 | 若要求建任务前预检，UC-2 增加异常分支 |
