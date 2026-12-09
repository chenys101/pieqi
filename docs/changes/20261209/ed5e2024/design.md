# Design · 飞书智能体执行配置与项目内对话

> 章程 `ssdd-8` · 第 3 章（Design）· 需求 id `ed5e2024-a254-4f20-b9a8-998abd8c88c0`
> 上游：`intent.md`（诉求与默认值）、`requirement.md`（7 UC / 25 AC）
> 落点：`docs/changes/20261209/ed5e2024/design.md`
> 本章不改需求、不改 AC；只定方案与每条 AC 的落点 / 验法。不写业务代码、不拆票。

## 1. 现状与约束

**现状（代码事实）**

| 现状 | 位置 | 对方案的含义 |
|---|---|---|
| `Bot` 无执行配置；`BotPatch` 只有 `Name / SysPrompt / Role`，指针语义区分「不改」与「清空」 | `internal/model/bot.go:28-36`、`internal/core/bots_store.go:36-42` | 执行配置必须沿用同一套 PATCH 语义，不能用零值判断「未传」 |
| Bot 存 `~/.pieqi/bots/index.json`（文件），不是 SQLite | `internal/core/bots_store.go:61` | 扩字段无需迁移，缺字段反序列化为零值 = 未配置 |
| IM 入口只有「隧道命令」与「请在 PWA 新建任务」两个分支 | `internal/core/bridge.go:379-386` | 新建任务要插在这之前，且不得抢走隧道命令 |
| `Task` 以 JSON payload 存 SQLite，表列只有 id/status/path 等元数据 | `internal/store/sqlite/db.go:69-78` | 加 `OriginBotID` 只改结构体，**无需 ALTER TABLE** |
| `ensureTaskWorktree` 默认建 git worktree（`use_worktrees=true`）；关掉才 `WorktreePath=ProjectPath` | `internal/core/task_runner.go:232-267`、`config.go:324` | 「在 ProjectPath 内工作」= 对话任务显式令 `WorktreePath = ProjectPath`，走 `sameAsProject` 分支，不新增字段 |
| 会话续接已支持：`Cwd` / `ResumeFrom` / `Agent` 一起传给 agent | `internal/core/task_runner.go:1233` | AppendTurn 可以「新 Task 带旧 session id」复用现有链路，不必改 agent 协议 |
| IM 回执 `NotifyOrigin` 取 sender 时 botID 传空串 | `internal/core/bridge.go:281-287` | 多 bot 下会从错误的机器人发出；改为优先 `OriginBotID` |
| webhook 解析 mentions；长连接 `convertP2Message` 不解析 | `internal/channel/lark/lark.go:303-308`、`longconn.go:90-136` | 群聊准入必须两路同时补，否则按部署方式行为分叉 |
| `ReplyTarget` 只有 `ChatID / ReplyTo` | `internal/model/types.go:28-32` | @ 提问者需扩字段，且旧调用方零改动（omitempty） |
| 全仓无 Conversation/Topic/执行锁/TraceGate | `grep` 零命中 | 全部为新增，互不覆盖既有语义 |

**硬约束**

1. `docs/CONTEXT.md` 未收录 Conversation/Topic 等术语 —— 实现期需同步补 CONTEXT，不在本章写（设计文档不充当术语源）。
2. 失效边界：`git push`、删除、改基线不在本轮动作内；本章只定方案。
3. 运行期数据一律落 `~/.pieqi/`；新表进 `~/.pieqi/tasks/pieqi.db`（ADR-0022）。
4. TraceGate 依赖外部项目 CLI，本仓只定义调用契约与降级，不实现取数。

## 2. 方案候选

### 2.1 Conversation / Topic 的存储

| 候选 | 思路 | 改动面 | 代价 / 风险 | 结论 |
|---|---|---|---|---|
| **A. 同库 SQLite 新表（选定）** | `conversations` / `topics` / `turns` 三表，元数据列 + `payload BLOB`，与 `tasks` 同构 | `internal/store/sqlite/db.go` 的 `migrate()`、`internal/core/conversation.go`、store 接口 | 中：多一层 store；风险低（既有模式已验证） | 选 |
| B. 独立 JSON 文件（仿 bots 目录） | 每 Conversation 一个文件 | 新目录、文件锁、并发写 | 低代码量，高并发风险；与 ADR-0022「同库」背离 | 弃：多进程/多任务并发写 JSON 易丢更新 |
| C. 复用 `tasks` 表加自引用 | Topic = 父 Task，turn = 子 Task | 改动最小 | 语义混淆：Task 是 attempt，Topic 是容器；查询要递归 | 弃：会把「Task 失败 ≠ Topic 结束」搞成自引用状态机 |

**放弃 B 的理由**：本需求天然并发（同一用户连发、多 bot），文件存储需要自己造锁与合并，正是 ADR-0022 已经否掉的形态。
**放弃 C 的理由**：`requirement.md` AC-5.2 要求「Task 失败 Topic 仍 active」，父子 Task 表达不了「容器存活」。

### 2.2 项目级执行锁

| 候选 | 思路 | 改动面 | 代价 / 风险 | 结论 |
|---|---|---|---|---|
| **A. OS 文件锁（选定）** | `~/.pieqi/locks/<sha1(clean path)>.lock`；Unix `syscall.Flock`、Windows `LockFileEx`（`golang.org/x/sys/windows`） | `internal/core/project_lock.go` + `_unix.go` / `_windows.go`，把 `x/sys` 提升为直接依赖 | 中：平台分叉；风险低（句柄关闭即释放，崩溃自愈） | 选 |
| B. 进程内 mutex + 队列 | 按 path 建 `sync.Mutex` | 最小 | 单进程内有效；`pieqi` 有重启/多进程场景（发版、worktree）时失效 | 弃：AC-6.4 明确要求跨进程 |
| C. DB 租约（行锁 + 过期时间） | 锁表记 owner/expire | 需心跳续约 | 复杂；崩溃后要等过期，期间死锁 | 弃：为了一个 turn 级锁引入租约机制不划算 |

**放弃 B 的理由**：实现票与测试票都可能在不同进程里验，进程内锁无法证明跨进程互斥。
**放弃 C 的理由**：过期时间拍不准（长任务），且与「进入 waiting_input 立即释放」的语义冲突。

### 2.3 TraceGate 落点

| 候选 | 思路 | 代价 / 风险 | 结论 |
|---|---|---|---|
| **A. core 结论发送前统一闸门（选定）** | 在 bot 回复出口（`bot_flow` 组装答复处）解析 trace 块 → 调 CLI → 按档处理 → 再交给 sender | 单点可测；风险：只覆盖 bot 对话路径（正是本轮范围） | 选 |
| B. agent 侧（session 内） | 让 agent 自己校验 | 越过 agent 抽象；ACP/print 两条路径要各写一遍 | 弃：双传输分叉 |
| C. sender 装饰器 | 发送前拦截 | 拿不到 Task 上下文（ProjectPath / 档位），要额外透传 | 弃：信息不够 |

**关键取舍**：闸门只拦「结论文本」，不拦过程事件；`mark` 档不改文案结构，只追加标注尾行，避免前端/群聊解析规则变化。

### 2.4 Bot 执行配置的承载

| 候选 | 思路 | 代价 | 结论 |
|---|---|---|---|
| **A. `Bot` 内嵌 `exec_config`（选定）** | `model.BotExecConfig` 值类型字段；`BotPatch.ExecConfig *BotExecConfig` 整体替换 | 低；与 bot 生命周期绑定 | 选 |
| B. 独立 profile 表，多 bot 共享 | `profiles` + `bot.profile_id` | 中；本轮无「多 bot 共享一套配置」诉求 | 弃：为不存在的复用付出外键成本 |
| C. Bot 扁平五字段 | 直接加在 `Bot` 上 | 最低 | 弃：API 上五字段散落，AC-1.1 要求一个 `exec_config` 对象 |

## 3. 选定方案与数据流

```
飞书事件（webhook / longconn）
  └─ convertMessage / convertP2Message   ← 补 MentionBot、ChatType、ReplyTarget.MentionUserID
       └─ Bridge.handleMessage
            └─ handlePieqiMessage
                 ├─ parseTunnelCommand 命中 → 原隧道路径（优先级不变）
                 └─ bot_flow.HandleText
                      ├─ 准入：chat_type=group 需 MentionBot；AllowedUsers（admin 绑定豁免）
                      ├─ ConversationStore.GetOrCreate(bot, chat, user)
                      ├─ Topic：ConversationEnabled ? active Topic : 新 Topic
                      ├─ ProjectLock.Acquire(ProjectPath)     ← turn 级
                      ├─ TaskStore.Create{ ProjectPath, Agent, Model,
                                           WorktreePath=ProjectPath,
                                           OriginChannel/ChatID/Identity, OriginBotID,
                                           ClaudeSessionID = topic.session_id }
                      ├─ TaskRunner.Start / 追加（ResumeFrom 已带）
                      └─ 结论返回 → TraceGate.Apply → Reply(带 MentionUserID)
```

**放置原则**

- `bot_flow` 是**唯一**新增入口，`Bridge` 只做一次分支判断，不在 `handleMessage` 里堆业务。
- 闸门、锁、会话三件事各自独立成文件，`bot_flow` 只负责编排；这样 AC 可逐条落在具体文件上（见 §4）。
- 所有降级都朝「现状行为」靠：无配置 → 拒绝；无 `verify-trace` → `off`；无 `OriginBotID` → 原 sender。

## 4. 每条 AC 的落点与验法

> 下表是第 4 章每张票「验法」列的唯一来源；票的验法从这里摘，不另编。

| AC | 实现落点（规划锚点） | 验法 |
|---|---|---|
| AC-1.1 | `internal/model/bot.go`（新增 `BotExecConfig`）、`internal/api/bots.go:listBots` | HTTP `GET /api/bots`，断言五键齐全 |
| AC-1.2 | `internal/api/bots.go:updateBot`（调 `validateExecConfig`）、`internal/core/bots_store.go:Update` | `go test ./internal/api -run TestBotExecConfigRejectInvalidProjectPath` |
| AC-1.3 | `web/src/features/settings/components/RobotList.vue`、`web/src/services/api/bots.ts` | `web/e2e/bot-exec.spec.mjs` @1440 |
| AC-2.1 | `internal/core/bot_flow.go`（新建）、`internal/core/bridge.go:379` | `go test ./internal/core -run TestBridgeBotCreatesTaskFromExecConfig` |
| AC-2.2 | `internal/core/bot_flow.go`（配置预检） | `go test ./internal/core -run TestBridgeBotRejectsMissingExecConfig` |
| AC-2.3 | `internal/core/conversation.go`（turns 唯一约束 `message_id`） | `go test ./internal/core -run TestBridgeBotMessageIDIdempotent` |
| AC-3.1 | `internal/core/bot_flow.go`（allowlist 判定） | `go test ./internal/core -run TestBridgeRejectsNonAllowedUser` |
| AC-3.2 | `internal/channel/lark/longconn.go:convertP2Message` | `go test ./internal/channel/lark -run TestConvertP2MessageMentions` |
| AC-3.3 | `internal/core/bot_flow.go`（group 需 `MentionBot`） | `go test ./internal/core -run TestBridgeGroupRequiresMention` |
| AC-3.4 | `internal/model/types.go:ReplyTarget`、`internal/channel/lark/lark.go:Send` | 人验：真机飞书群 @Bot |
| AC-4.1 | `internal/core/bot_flow.go`（`WorktreePath=ProjectPath`）、`internal/core/task_runner.go:232` | `go test ./internal/agent -run TestSessionWorkingDirFromTask` |
| AC-4.2 | `internal/core/trace_gate.go`（`require`：校验→重试→阻断） | `go test ./internal/core -run TestTraceGateRequireRetryThenBlock` |
| AC-4.3 | `internal/core/trace_gate.go`（`mark`：追加标注） | `go test ./internal/core -run TestTraceGateMarkAnnotates` |
| AC-4.4 | `internal/core/trace_gate.go`（`off`：直接放行，不调 CLI） | `go test ./internal/core -run TestTraceGateOffSkipsVerify` |
| AC-5.1 | `internal/core/conversation.go`、`internal/store/sqlite/db.go`（新表） | `go test ./internal/core -run TestConversationAppendTurnSameTopic` |
| AC-5.2 | `internal/core/conversation.go`（Topic 状态与 Task 状态解耦） | `go test ./internal/core -run TestTopicSurvivesFailedAttempt` |
| AC-5.3 | `internal/core/conversation.go`（仅 `IsSessionNotFound` 走 recovery） | `go test ./internal/core -run TestResumeOnlyOnSessionLost` |
| AC-5.4 | `internal/core/conversation.go`（`ConversationEnabled=false` 分支） | `go test ./internal/core -run TestConversationDisabledNewTopicPerMessage` |
| AC-6.1 | `internal/core/project_lock.go`（按 path 串行） | `go test ./internal/core -run TestProjectLockSerializesSameProject` |
| AC-6.2 | `internal/core/project_lock.go`（`waiting_input` 释放钩子） | `go test ./internal/core -run TestProjectLockReleasedOnWaitingInput` |
| AC-6.3 | `internal/core/project_lock.go`（锁键按 clean path，不同 path 不互斥） | `go test ./internal/core -run TestProjectLockParallelDifferentProjects` |
| AC-6.4 | `internal/core/project_lock_unix.go` / `_windows.go`（`Flock` / `LockFileEx`） | 源码观测：`project_lock*.go` 含系统锁调用 |
| AC-7.1 | `internal/model/task.go`（`OriginBotID`）、`internal/core/bot_flow.go` | `go test ./internal/core -run TestTaskOriginBotIDFromChannel` |
| AC-7.2 | `internal/core/bridge.go:NotifyOrigin`、`internal/core/push.go:PushOrigin` | `go test ./internal/core -run TestReplyRoutesViaOriginBot` |
| AC-7.3 | `internal/core/bridge.go:senderFor`（空 botID 回落） | `go test ./internal/core -run TestReplyFallsBackWithoutOriginBot` |

**验法覆盖说明**：25/25 有落点；24 条有命令或源码观测点，1 条（AC-3.4）只能人验并已标注。AC-6.4 的源码观测与 `requirement.md` 的 `assert` 对齐（`Flock` / `LockFileEx`）。

## 5. 架构影响

### 5.1 模块

| 模块 | 变化 |
|---|---|
| `internal/model` | `Bot.ExecConfig`、`ReplyTarget.MentionUserID`、`Task.OriginBotID`、`Message.ChatType` |
| `internal/core` | 新增 `bot_flow.go`、`conversation.go`、`project_lock*.go`、`trace_gate.go`；改 `bridge.go`（入口分支、`NotifyOrigin`）、`task_runner.go`（锁释放钩子） |
| `internal/channel/lark` | `convertP2Message` 解析 mentions / chat_type；`Send` 拼 `<at user_id>` |
| `internal/api` | `GET /api/bots` 返回 `exec_config`；`PATCH /api/bots/:id` 接收并校验 |
| `internal/store/sqlite` | `migrate()` 增 `conversations` / `topics` / `turns` 三表 |
| `web` | 设置页 Bot 卡片五字段；`services/api/bots.ts` 类型 |

### 5.2 接口

- `GET /api/bots`：响应加 `exec_config`（只读元数据，不含 secret）——向后兼容，老客户端忽略新字段。
- `PATCH /api/bots/:id`：接受 `exec_config`；未传 = 不改（指针语义）；传了非法 `project_path` → 400 且不落盘。
- 不新增对外的 conversation API：transcript 只服务 agent 续接与审计（`intent.md` §7 已列不做回放 UI）。

### 5.3 数据与迁移

- **tasks**：`OriginBotID` 在 JSON payload 内，表结构不变；存量记录缺字段 = 空串。
- **conversations / topics / turns**：`CREATE TABLE IF NOT EXISTS`，元数据列（id、bot_id、chat_id、user_id、state、updated_at）+ `payload BLOB`，与既有 `tasks/requirements` 同构。
- **turns 幂等**：`UNIQUE(conversation_id, message_id)`；重推直接跳过（AC-2.3）。
- **bots/index.json**：新增 `exec_config` 对象；缺字段 = 未配置（兼容，无迁移脚本）。
- **锁目录**：`~/.pieqi/locks/`（0700），文件名 = 路径 sha1，不存明文路径。

### 5.4 兼容

| 场景 | 行为 |
|---|---|
| 存量 Bot 无 `exec_config` | 拒绝建任务 + 提示（AC-2.2），不解释为「放行」 |
| 面板建的任务（无 `OriginBotID`） | 回复回落现有 `senderFor(channel, "")`（AC-7.3） |
| 项目无 `verify-trace` | `off` 档，行为与现状一致（AC-4.4） |
| 单机器人 / 老路径（`msg.BotID == ""`） | 准入与路由均不收紧，保持现状 |
| `use_worktrees=true` 的其它任务 | 不受影响：只有 bot 对话任务显式 `WorktreePath=ProjectPath` |

### 5.5 回滚

- 关 `pieqi.enabled`（或移除 Bot 的 `exec_config`）即停用新入口；新表留着无害。
- 锁与闸门只在 `bot_flow` 路径调用，回滚不影响面板建任务链路。
- `ReplyTarget` / `Task` 新字段均为可选，旧二进制读新数据不报错（JSON 忽略未知字段）。

## 6. 明确不做

- 不做意图分类 / 命令前缀：除既有隧道命令外，所有非空文本按「对话建任务」处理。
- 不做会话回放页、不做 transcript 全文搜索。
- 不做主动推送、定时调度、notify 契约、STA 专属命令（`intent.md` §7）。
- 不改 `internal/auth` 鉴权模型、不新增 IM 渠道。
- 不在本轮把 `docs/CONTEXT.md` 的术语改动写进设计（实现票同步补）。
- 不做多 bot 共享 profile、不做按项目配置默认 agent。

## 7. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| U-16 | `verify-trace` 的调用契约（命令名 / 参数 / 输出） | 在 `ProjectPath` 下执行 `datahub verify-trace --stdin`，退出码 0 = 通过 | 项目侧 CLI 形态不同时，改 `trace_gate.go` 的适配层 |
| U-17 | trace 块的文本语法 | ` ```trace ` 围栏，每行 `数字=校验表达式` | agent 输出约定不同时，改解析器 |
| U-18 | 群聊判定依据 | `chat_type == "group"` 需 @；`p2p` 直接处理 | 飞书事件字段缺失时回落「有 mentions 即群聊」 |
| U-19 | `turns` 幂等键范围 | 全局 `message_id` 唯一 | 若跨 bot 会撞 id，改为 `(conversation_id, message_id)` |
| U-20 | 锁等待超时与提示 | 30s（`requirement.md` U-14） | 长任务实测后调 |
| U-21 | 置 `waiting_input` 的释放点 | 状态落盘后立即释放（`task_runner` 钩子） | 若存在「恢复后立即续跑」的竞态，改在 `Resume` 入口重新获取 |
