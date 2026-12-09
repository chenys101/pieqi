# Handoff · 飞书智能体执行配置与项目内对话

> 需求 id `ed5e2024-a254-4f20-b9a8-998abd8c88c0` · 集成分支 `feature/20261209/ed5e2024`
> 本文件由 **N1 / TK-01** 落地后写回（结论 + 证据）。后续票 Start 请「只读本文 + covers_ac 相关代码」，
> 不要把前票 transcript 整段塞进上下文。各票结论可续写「票级结论」小节。

## Goal / 范围

TK-01（N1 唯一票）：扩 Bot 执行配置 —— **模型 + 存储 + API 一次改完**，避免 API 与 store 短暂不一致。
覆盖 **AC-1.1、AC-1.2**。
**不含**：设置页表单（TK-02）、飞书入口 / 建任务（TK-04/05）、会话 / 锁 / 闸门（TK-06~09）、隔离验收（TK-10/11）。

## Decisions（本票拍定的实现口径）

1. `Bot.ExecConfig` 是**值类型** `model.BotExecConfig`，`json:"exec_config"` 无 `omitempty` → 每台 Bot 永远带五键对象。
   五字段：`agent` / `model` / `project_path` / `conversation_enabled` / `allowed_users`。
2. `BotExecConfig.MarshalJSON`：nil `allowed_users` 序列化为 `[]` 而非 `null`（否则 AC-1.1 的 `Array.isArray` 判据不成立）。
   存量 `index.json` 缺该对象 → 反序列化零值 = 「未配置」，**无迁移脚本**；重新序列化仍补齐五键。
3. `BotPatch.ExecConfig *model.BotExecConfig` = **整体替换**：`nil` = 不改；非 nil = 整个对象赋值（对象里没给的字段归零值 = 显式清空）。
   `index.json` 读写随结构体字段自动生效（无迁移、无兼容代码）。
4. **GET `/api/bots` 无需改 handler**：`List()` 返回 `[]model.Bot` 自带 `exec_config`。
   **PATCH `/api/bots/:id`** body 增 `exec_config`（指针）；校验通过后才 `Update`。
5. `validateExecConfig(cfg, allowedRoot)`（`internal/api/bots.go`）：`project_path` 空 = 未配置（合法、可清空，不回落 cwd）；
   非空必须「绝对路径 / 存在 / 是目录 / 无 `..` 段 / 解析后不越出允许根目录」。
   校验失败 → **400 且不落盘**（在 `Update` 之前返回，整份配置保持原值，AC-1.2 assert）。
   顺带 `AllowedUsers` 去空白 / 去空项 / 去重（requirement UC-1「重复项去除」）。
6. `allowedRoot` 当前传 `""`（无配置化工作区根）：默认以 `project_path` 自身所在目录为允许根，防符号链接把 agent 带到磁盘别处。
   **函数已支持显式根**，日后接入「允许根目录」配置只需在 `updateBot` 传入实际根，校验逻辑不动。
7. **POST `/api/bots` 不接收 `exec_config`**（design §5.2 只列 GET/PATCH）；新 bot 先创建、再 PATCH 配置。

## Constraints（本票守住的硬规则）

- 只改 3 个源文件：`internal/model/bot.go`、`internal/core/bots_store.go`、`internal/api/bots.go`（+3 个 `*_test.go`）。
  `router.go` **未改**（曾计划加注入字段，因会引发 CRLF 全文件 churn 且生产无处接线，改为函数参数 + 定向单测覆盖，已还原）。
- 自测 = 定向单测 / 组件测，**不起服务、不编前端、不产出 exe**（交付约定）。
- 不 `push`、不动 `main`、不改基线；提交后再合并回需求分支。

## Current state（含命令证据）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| model | `internal/model/bot.go` | `BotExecConfig` 五字段、`Bot.ExecConfig` 值字段、`MarshalJSON` |
| core | `internal/core/bots_store.go` | `BotPatch.ExecConfig` + `Update` 整体替换 |
| api | `internal/api/bots.go` | `updateBot` 接收 `exec_config`、`validateExecConfig` / `dedupUsers`；`listBots` 注释点明 AC-1.1 |

**验法（默认环境，default env；均为 EXIT=0）**

- `go test ./internal/api -run TestBotExecConfig` → `ok pieqi/internal/api`
  用例：`ListBotsHasAllFiveKeys`(AC-1.1) / `PatchRoundTrip` / `RejectInvalidProjectPath`(AC-1.2，4 子用例：不存在 / 是文件 / `..` / 相对路径) / `AllowedRootContainment` / `NilPatchLeavesUntouched` / `EmptyProjectPathAllowed` / `AllowedUsersDedup`。
- `go test ./internal/core -run TestBotsStoreExecConfig` → `ok pieqi/internal/core`（`RoundTrip` / `OverallReplacement` / `DefaultEmpty`）
- `go test ./internal/model -run TestBotExecConfig` → `ok pieqi/internal/model`（`JSONShape` / `LegacyCompat`）
- 全量回归 `go test ./internal/...` → **EXIT=0，全绿**（agent/api/auth/channel/config/core/larkreg/logging/model/store/workflow 均 ok）。

**证据补充 / 降级项（如实记录，不写 PASS）**

- `TestBotExecConfigRejectSymlinkEscape` 在本机（Windows）`os.Symlink` 报
  `A required privilege is not held by the client` → **SKIP**（建目录符号链接需特权/开发者模式）。
  越界判定主路径已由 `TestBotExecConfigAllowedRootContainment`（显式根内放行 / 根外拒绝）与
  `RejectInvalidProjectPath/dotdot_traversal` 覆盖，**不依赖符号链接**；符号链接仅是最易触发该分支的一种输入。
- `go test ./cmd/pieqi` 因 `web/embed.go` 的 `//go:embed all:dist`（本 worktree 无 `web/dist`）setup failed —— 前端未构建的**既有前置条件**，与本票无关；本票按交付约定只跑 `internal` 单测，未编前端 / 未起服务。

## Next（下游票怎么接）

- **TK-02（设置页）**：从 `GET /api/bots` 取 `bot.exec_config` 五键回填；保存用 `PATCH /api/bots/:id` 的 `exec_config`（整体替换，**五字段一起发**，漏字段会被清空）。响应恒不含 `app_secret`。
- **TK-04 / TK-05（飞书入口 / 建任务）**：读 `Bot.ExecConfig` 的 `Agent/Model/ProjectPath/AllowedUsers/ConversationEnabled` 做准入与建任务。
  `validateExecConfig` 在 `internal/api` 包（core 不可反向依赖 api），core 侧的「未配置预检」需自建（design §4 AC-2.2），不要试图 import api。
- **配置化「允许根目录」** 目前未接线（`updateBot` 传 `""`）；若 TK-10 验收要收紧，改 `updateBot` 传实际根即可，`validateExecConfig` 不用动。

## Watch outs

- `exec_config` 是**整体替换**：PATCH 时对象里没给的字段归零值，别只发单字段去「改一项」。
- `allowed_users` 恒为数组（不会是 `null`），前端类型按 `string[]`。
- `model.Bot` 因含 `[]string` 字段**不再可比较**（不能 `==`、不能作 map key）；本票已 grep 确认全仓无此类用法，下游别引入。
- `project_path` 空串 = 未配置（合法保存）；AC-2.2 的「未配置拒绝建任务」在 TK-04，不在本票范围。
- **GOTMPDIR**：AGENTS #4 的 `build/.gotmp` 只对 `go build` 必要；跑 `go test` 时把 `GOTMPDIR` 塞进 git 工作区会让若干依赖「临时目录在仓库外」的测试（checkpoint / journal / msys sh）失败。本票验法一律用**默认环境**。

## 票级结论（续写用）

| 票 | 节点 | covers_ac | 结论 | 证据 |
|---|---|---|---|---|
| TK-01 | N1 | AC-1.1、AC-1.2 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见上「Current state」 |
| TK-02 | N2 | AC-1.3 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「TK-02 结论」 |
| TK-03 | N3 | AC-3.2、AC-3.4 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N3 结论」 |
| TK-04 | N3 | AC-2.2、AC-2.3、AC-3.1、AC-3.3 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N3 结论」 |
| TK-05 | N3 | AC-2.1、AC-4.1、AC-7.1 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N3 结论」 |
| TK-06 | N4 | AC-5.1、AC-5.2、AC-5.3、AC-5.4 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N4 结论」 |
| TK-07 | N5 | AC-6.1、AC-6.2、AC-6.3、AC-6.4 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N5 结论」 |
| TK-08 | N6 | AC-4.2、AC-4.3、AC-4.4 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N6 结论」 |
| TK-09 | N6 | AC-7.2、AC-7.3 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「N6 结论」 |

## TK-02 结论（设置页执行配置表单）

**改动落点**

| 文件 | 内容 |
|---|---|
| `web/src/types/api.ts` | 新增 `BotExecConfigDto` 五字段；`BotDto.exec_config` 必填（与 AC-1.1 对齐） |
| `web/src/services/api/bots.ts` | `updateBot` 接 `execConfig` → `exec_config`；注释固定「整体替换、必须五键」 |
| `web/src/features/settings/components/BotExecForm.vue`（新增） | 五字段表单；管理员与成员的就地编辑共用 |
| `web/src/features/settings/components/RobotList.vue` | 编辑态读出 `exec_config` 回填；保存发全量五键；成功后按响应回显并保持表单打开；400 错误就地显示 |
| `web/src/features/settings/components/RobotList.spec.ts`（新增） | 5 个组件用例 |

**验法（EXIT=0）**

- `cd web && npm run typecheck` → 通过（含 `tsconfig.e2e.json`）
- `cd web && npm run test -- RobotList` → 1 file / 5 tests 全绿
- 全量 `cd web && npm run test` → 57 files / 557 tests 全绿
- `cd web && npm run build` → 通过（验证 SFC 模板能在生产编译下工作；未编 Go、未起服务，符合交付约定）

**给 TK-11（真机 e2e）的探针**

- 表单根：`.bot-exec-form`（在编辑面板内，点「配置」后出现）
- 字段：`.exec-agent`（input）、`.exec-model`（input）、`.exec-path`（input）、`.exec-conversation`（button，`aria-checked`）、`.exec-allowed`（textarea，一行一个）
- 保存成功：`[data-testid="bot-exec-saved"]`（同时带 `.bot-exec-saved`），文案「已保存」；**表单保存后不关闭**，回显可当场断言
- 无 secret：表单内无 `input[type=password]`，也没有 name/id/autocomplete 含 `secret` 的控件；`updateBot` 请求体不含 `app_secret`
- 陷阱：`web/e2e/mock-api.mjs` 目前**写操作一律 405**，且 `botsResponse = { bots: [] }`。TK-11 若要验「保存后回显」，必须给夹具补一台带 `exec_config` 的 bot 并让 PATCH 可回写（或改走真实隔离实例，不要打 :3000 现场）。

**口径提醒**

- 允许名单在「空白 / 中英文逗号 / 中英文分号」处切分，保存前去空去重（与服务端 `dedupUsers` 同口径）；回显以服务端返回值覆盖本地草稿。
- `project_path` 留空＝未配置（合法保存）；非法路径由服务端 400，前端只展示服务端文案，不另做一套校验（避免口径分叉）。
- AppSecret：本表单不含该字段；「一键创建 / 手动配置」弹层里的一次性 secret 输入是既有创建流程，不属于执行配置回显（AC-1.3 的 `form.exec_secret` 指执行配置表单）。

## N3（TK-03 / TK-04 / TK-05）结论（飞书一句话建任务）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| model | `internal/model/types.go` | `Message` 增 `ChatType` / `MessageID`；`ReplyTarget` 增 `MentionUserID` |
| model | `internal/model/task.go` | `Task.OriginBotID`（JSON payload，无 ALTER TABLE） |
| channel | `internal/channel/lark/lark.go` | webhook mentions 增 `mentioned_type`；`isBotMention` / `cleanMentionText` 共用；`convertMessage` 带 ChatType/MessageID；`Send` 用 `json.Marshal` + `<at user_id>` 前缀 |
| channel | `internal/channel/lark/longconn.go` | `convertP2Message` 解析 mentions / chat_type / message_id，与 webhook 同结论 |
| core | `internal/core/bot_flow.go`（新增） | 入口编排：准入 → 预检 → 幂等 → 建任务 → 启动；`BotTurnHook` 续接入口 |
| core | `internal/core/bridge.go` | `EnableBotFlow` / `handlePieqiMessage` 分支（隧道优先）/ `replyTo` 支持 @；`sendChunk` 改收 `ReplyTarget` |
| core | `internal/api/tasks.go` | `deriveProjectID` 委托 `core.ProjectIDFromPath`（IM 与 HTTP 同一 project id） |
| wiring | `cmd/pieqi/main.go` | `pieqi.enabled` 时 `bridge.EnableBotFlow({Bots: botStore, StartTask: runner.Start})` |
| docs | `docs/CONTEXT.md` | 补 `BotExecConfig` / `Bot 对话入口` 两个术语 |

**Decisions（本节点拍定的实现口径）**

1. **入口唯一且不抢隧道**：`handlePieqiMessage` 先 `parseTunnelCommand`；命中即走原隧道分支。非命令文本才交 `botFlow`。
   `msg.BotID == ""`（渠道级实例 / 老路径）或 bot 已删除 → 保持原「PWA 引导」回复，不建任务、不收紧。
2. **准入顺序固定**：空文本（含纯 @，mention key 已在渠道层清洗）忽略 → `ChatType=="group"` 需 `MentionBot`（否则静默）→ 白名单（`adminBinding.Match` 豁免；空名单 = 除管理员外全拒）→ 执行配置预检 → `message_id` 幂等。
3. **执行配置预检**：`Agent` 与 `ProjectPath` 都非空才算配置完成（requirement UC-2 分支；`Model` 空仍继承 agent 默认）。路径 `Abs+Clean` 后必须存在且是目录；不通过分别回「未配置」/「项目路径不可用」，**绝不**回落进程 cwd。
4. **建任务**：`Source=im`、`ProjectPath/Agent/Model` 取自 bot 配置、`WorktreePath=ProjectPath`（cwd 即项目根，AC-4.1）、`OriginChannel/ChatID/Identity`、`OriginBotID`、首条 user 事件；`bus.Publish(task_created)`；启动走注入的 `StartTask`（生产 = `TaskRunner.Start`）。
5. **幂等占位**：`botMessageSeen` 内存表（10m TTL / 4096 上限），建任务失败会 `forget` 允许重试。**重启丢失去重窗口是已知降级**，TK-06 用 `turns UNIQUE(conversation_id, message_id)` 替换。
6. **会话续接入口**：`BotFlowConfig.Turn func(botID, chatID, userID) string` → 返回值写入 `Task.ClaudeSessionID`（空 = 新会话）。TK-06 在此挂 Conversation/Topic，**不要**改 `TaskStore.Create` 的 uuid 兜底。
7. **通道语义**：`isBotMention` 优先 `mentioned_type`，缺失回落 `name==""`；`cleanMentionText` 删除全部 `@_user_N` 占位符。`Send` 的 at 片段只在群聊回执首段拼一次（分片不重复 @）。
8. **群聊回执 @ 提问者**：`botFlow.reply` 在 `ChatType=="group"` 时填 `ReplyTarget.MentionUserID=msg.UserID`；`NotifyOrigin` 暂未带 mention（属 TK-09 的回复路由范围）。

**证据（默认环境，EXIT=0）**

- `go test ./internal/channel/lark -run TestConvertP2MessageMentions` → ok（@bot true / 未 @ false / @同事 false + ChatType/MessageID）
- `go test ./internal/channel/lark -run TestSendMentionsUser` → ok（捕获 HTTP body：`<at user_id="ou_asker"></at> ` 前缀、content 为合法 JSON；无 mention 不带 at）
- `go test ./internal/channel/lark -run TestConvertP2MessageMentionsParityWithWebhook` → ok（两入口同结论）
- `go test ./internal/core -run TestBridgeBotCreatesTaskFromExecConfig` → ok（AC-2.1、AC-4.1）
- `go test ./internal/core -run TestTaskOriginBotIDFromChannel` → ok（AC-7.1；关库重开后仍读回 `OriginBotID=bot-b`）
- `go test ./internal/core -run TestBridgeBot` → ok（含 `RejectsMissingExecConfig`、`MessageIDIdempotent`、`DoesNotStealTunnelCommand`、`UnknownBotFallsBackToGuide`、`RejectsInvalidProjectPath`）
- `go test ./internal/core -run TestBridgeRejectsNonAllowedUser` → ok（AC-3.1；含空名单拒绝 + 管理员绑定豁免）
- `go test ./internal/core -run TestBridgeGroupRequiresMention` → ok（AC-3.3；plain 静默、mention 1 条、纯 @ 不建）
- 全量回归 `go test ./internal/...` → EXIT=0 全绿（core 94s / api 36s / lark / model 等）
- `go vet ./cmd/pieqi` → EXIT=0（临时放 `web/dist/index.html` 仅供 `//go:embed` 编译，已删除；未产出 exe、未起服务）

**降级 / 未验项（如实记录）**

- **AC-3.4 仍需真机**（需求本就标人验）：单测只证明 `Send` 会拼 `<at user_id>` 且群聊回执把 `MentionUserID` 交给 sender；真实飞书群渲染与「指向本条消息发送者」留给 TK-10。
- **没有真起 agent**：`StartTask` 在单测里是记录器；本票只证明任务字段/落库/启动调用，不证明 `TaskRunner.Start` 端到端跑通（TK-10）。
- **AC-2.3 跨重启不成立**（内存占位），TK-06 替换后由 turns 唯一约束给出跨进程幂等。
- 本机 Go 1.27 的 `gofmt` 与仓内 1.25 格式有差异：`internal/model/task.go` 两处无关对齐改动已手工还原，避免 review 噪音；CRLF 文件（types.go / api/tasks.go / lark.go）已恢复 CRLF。

**给下游票的接线点**

- **TK-06**：注入 `BotFlowConfig.Turn` 返回 topic `session_id`；把 `botMessageSeen` 换成 turns 唯一约束（保留 `forget` 语义：建任务失败不算已处理）；`ConversationEnabled=false` 分支在 Turn 实现里决定。
- **TK-07 已落地**（见下「N5 结论」）：锁在 `TaskRunner.run` 入口按 `ProjectPath` 获取，`transition` 的 `waiting_input` / 终态释放；
  **不再需要在 `botFlow.handle` 里加 Acquire**（原 Next 建议已按票面涉及面调整，理由见下）。
- **TK-08**：闸门接在 bot 结论出口（`NotifyOrigin` / 后续 bot 回复），`botReplyAccepted` 只是受理回执，不经过闸门。
- **TK-09**：`NotifyOrigin` 仍是 `senderFor(task.OriginChannel, "")`；改为优先 `task.OriginBotID`，并可在群聊回执补 `MentionUserID`（任务需新增原消息发送者字段时要另拍，现无此字段）。

**下一步合并**：本 worktree 提交后 merge 回 `feature/20261209/ed5e2024`（不推 main）。

## N4（TK-06）结论（会话主题层）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| model | `internal/model/conversation.go`（新增） | `Conversation` / `Topic` / `ConversationTurn`（表名 `turns`，与 Task 内 Turn 区分） |
| store | `internal/store/store.go` | 新增 `ConversationRepo` 并并入 `Store` 接口 |
| sqlite | `internal/store/sqlite/db.go` | `migrate()` 增三表；`turns` 上 `message_id` 部分唯一索引 |
| sqlite | `internal/store/sqlite/conversations.go`（新增） | repo 实现（payload + 元数据列，与 tasks 同构） |
| core | `internal/core/conversation.go`（新增） | `ConversationService`：`AppendTurn` / `BindSession` / `FailTurn` / `ResumeAfterSessionLost` |
| core | `internal/core/conversation_test.go`（新增） | AC-5.1～5.4 + message_id 幂等，共 5 个用例 |
| docs | `docs/CONTEXT.md` | 补 Conversation / Topic / 会话轮术语，显式与既有 `Turn` 区分 |

**Decisions（本节点拍定）**

1. **追加与恢复分离**：`AppendTurn` 只做归属与登记，返回当前 Topic 的 `session_id`（首轮为空）；`ResumeAfterSessionLost` 只在 `agent.IsSessionNotFound(cause)` 且 Topic 确有 session 时清空 id 并返回 `true`。清空后再调返回 `false` → 同一段会话只恢复一次；普通错误直接 `false`，正常追加永不触发恢复（AC-5.3）。
2. **失败不终结主题**：`FailTurn` 只写 `ConversationTurn.state=failed/error`，从不改 `Topic.state`；Topic 仍 active，下一条消息 `GetActiveTopic` 命中同一个（AC-5.2）。
3. **开关语义**：`ConversationEnabled=true` 复用当前 active Topic；`false` 每条消息新建 Topic（`topics=N`、新 Topic 无 session）（AC-5.4）。Conversation 始终按 `(bot, chat, user)` 唯一，不随开关复制。
4. **`message_id` 幂等下沉到 DB**：`UNIQUE(conversation_id, message_id) WHERE message_id <> ''`（空 id 不参与，避免老路径互撞）。`AppendTurn` 冲突返回 `Replayed=true` 与原轮次/Topic，调用方据此不重复建任务（AC-2.3 的数据层基础）。
5. **`GetOrCreateConversation` 单条 SQL**（`ON CONFLICT DO NOTHING` + 回查），不用「先查后插」，避免并发窗口。
6. **类型放 `model`**：core 依赖 store/model，sqlite 不能反向依赖 core；因此领域类型不下沉到 core。

**验证（默认环境，EXIT=0）**

- `go test ./internal/core -run 'TestConversation|TestTopicSurvives|TestResumeOnlyOnSessionLost' -v` → 5 PASS
  - `TestConversationAppendTurnSameTopic`（AC-5.1：1/1/2 + 复用 `sess-1`）
  - `TestTopicSurvivesFailedAttempt`（AC-5.2：failed 后 topic 仍 active、仍 1 个）
  - `TestResumeOnlyOnSessionLost`（AC-5.3：normalResumeCalls=0 / recoveryResumeCalls=1，二次恢复=false）
  - `TestConversationDisabledNewTopicPerMessage`（AC-5.4：topics=2、第二条不复用旧 session）
  - `TestConversationAppendTurnIdempotent`（同 message_id 不新增 turn）
- 全量 `go test ./internal/... -count=1` → EXIT=0 全绿（core 92.9s / api 30.1s / sqlite 3.8s）
- `go vet ./internal/core ./internal/store/... ./internal/model` → EXIT=0
- 格式：新增文件 gofmt 干净；`store.go` / `db.go` 是仓内 CRLF 文件，gofmt 会报全文件行尾 diff，**未改行尾**以免制造整文件 churn。

**未接线（如实记录，属本票范围外）**

- 按 N4「数据层与入口分开审」，本票**未改** `bot_flow.go` / `task_runner.go`：会话层已有可调用 API，但飞书链路尚未消费。要端到端生效还需三步接线：
  1. `bot_flow` 的 Turn 入口改为可带 `messageID/text` 的调用，走 `AppendTurn`；`Replayed=true` 时不建任务（替换现有 `botMessageSeen`）。
  2. 任务建立 agent 会话后调 `BindSession(topicID, sessionID)` 回填；执行错误交 `ResumeAfterSessionLost`，返回 `true` 时以新会话重跑本轮。
  3. 任务失败调 `FailTurn(turnID, cause)`，不碰 Topic。
- AC-5.x 的验收票（TK-10）若要跑端到端，需要先补上述接线；本票只保证三条语义在数据层成立。

## N6（TK-08 / TK-09）结论（trace 闸门 + 回执路由）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| core | `internal/core/trace_gate.go`（新增） | `TraceGateMode`（off/mark/require）、`TraceGate.Apply`、`extractTraceBlock`、`ExecVerifyTrace`（`datahub verify-trace --stdin`） |
| core | `internal/core/bot_flow.go` | `BotFlowConfig.TraceGate` / `botFlow.gateConclusion`：完成回执先过闸门；非完成态（审批 / 失败）不拦 |
| core | `internal/core/bridge.go` | `bots` resolver、`BotSender` / `BotExists` / `originSender`；`NotifyOrigin` 改为「闸门 → 按来源 Bot 选 sender」 |
| core | `internal/core/push.go` | `BotRouteResolver` + `SetBotRoutes`；`PushOrigin` 按 `OriginBotID` 发；`WatchBus` 改走 `PushOrigin` |
| wiring | `cmd/pieqi/main.go` | `TraceGate: core.NewTraceGate(cfg.Pieqi.TraceGate)`；`pushRegistry.SetBotRoutes(bridge)` |
| config | `internal/config/config.go`、`config.example.yaml` | 新增 `pieqi.trace_gate`（默认 `off`） |
| docs | `docs/CONTEXT.md` | 补 `TraceGate` 术语 |

**Decisions（本节点拍定的实现口径）**

1. **闸门挂在任务完成回执**：`NotifyOrigin` 先过 `botFlow.gateConclusion`，再选 sender；受理回执（`botReplyAccepted`）与审批 / 失败通知不经过闸门（它们不是结论）。
2. **用完整 `task.Output` 判定**：`notifyFinished` 会把正文截到 500 字，trace 块通常在末尾 —— 用截断文本会被误判成「未附 trace」。闸门读 `task.Output`，前缀（`✅ 任务完成 #id`）沿用原通知。
3. **require 的「重试一次」= 重新执行校验**（不是重跑 agent）：AC-4.2 的判据只数 verify 调用次数；重生成回答属于会话层，不在本票。两次都非 0 → 只发失败说明，原结论不外发。
4. **无 trace 块**：mark 追加「未校验」标注（不调 CLI，无输入可校）；require 直接阻断（不可反查的结论不该发出）。
5. **没有 verify-trace CLI → off 降级**：`ExecVerifyTrace` 用 `exec.LookPath` 判断，返回 `ErrTraceVerifyUnavailable`；闸门放行原文，不标注、不阻断（UC-4 分支 / design §5.4）。
6. **档位来源**：设计未拍「谁配置档位」，本票落在 `pieqi.trace_gate`（默认 `off`）。没有塞进 `BotExecConfig` —— 那会破坏 AC-1.1 的五键契约。N7 可用 `PIEQI_PIEQI_TRACE_GATE=require`（viper `PIEQI` 前缀 + `.`→`_`）打开隔离实例的闸门。
7. **回执路由**：`OriginBotID` 非空时用 `BotSender` 精确取该机器人实例（sender 持有该 bot 的凭据），**不回退**；取不到才走 `senderFor(channel, "")` 的既有默认路径。空 `OriginBotID` 静默回落（面板 / 老数据）；机器人已从 `BotStore` 删除时回落并 Warn（AC-7.3）。未注入 `BotResolver` 时 `BotExists=true`，不误报。
8. **PushOrigin 与 IM 回执同口径**：`PushRegistry` 通过 `SetBotRoutes` 拿 Bridge 的 `BotSender/BotExists`；`WatchBus` 的终态自动推送也改走 `PushOrigin`，多 bot 下不串台。

**证据（默认环境，EXIT=0）**

- `go test ./internal/core -run 'TestTraceGate|TestExtractTraceBlock' -count=1` → ok
  - `TestTraceGateRequireRetryThenBlock`（AC-4.2：`VerifyCalls==2`、`Blocked`、原结论不在输出）
  - `TestTraceGateMarkAnnotates`（AC-4.3：`VerifyCalls==1`、`Marked`、含「未校验 / 未通过」）
  - `TestTraceGateOffSkipsVerify`（AC-4.4：0 次调用、文本逐字节不变）
  - 另含：nil/off 等价、通过不标注、无 CLI 降级、缺 trace 块、围栏语法、校验器错误、IM 出口阻断/标注
- `go test ./internal/core -run 'TestReplyRoutesViaOriginBot|TestReplyFallsBackWithoutOriginBot|TestNotifyOriginUsesOriginBotSender' -count=1` → ok
  - AC-7.2：`PushOrigin` 走 `bot-b` 的 sender，目标 chat 仍是任务原 `OriginChatID`
  - AC-7.3：空 id 走默认且不告警；已删除 bot 走默认且 Warn（推送与 IM 回执两条路径各一条子用例）
- `go test ./internal/config -run TestConfig_Example -count=1` → ok（模板新增 `trace_gate`）
- `go vet ./cmd/pieqi` → EXIT=0（临时放 `web/dist/index.html` 仅供 `//go:embed`，已删除；未产出 exe、未起服务）
- 全量 `go test ./internal/... -count=1` → **EXIT=0**（core 101s / api 27s / config / model 等全绿）

**降级 / 未验项（如实记录，不写 PASS）**

- **没有执行真实 `datahub verify-trace`**：生产适配层按 U-16 契约实现，单测用注入的 verifier 证明三档行为；真实 CLI 的 stdin / 退出码留给 TK-10 的 fake / 真项目。
- **没有重跑 agent 重生成回答**：require 的「重试」只重跑校验，符合 AC 的次数判据，但不改善「回答本身写错」；若产品要求改稿重答，需另拍会话层联动。
- **闸门是全局档**（`pieqi.trace_gate`），不是逐项目 / 逐 bot；按项目开启需要新配置落点（未在五键 `exec_config` 内）。
- **群聊回执仍未 @ 提问者**（`NotifyOrigin` 路径）：`Task` 没有「原消息发送者」字段，AC-7.2 只要求 sender / chat；要补 @ 需另拍字段（同 N3 的提醒）。
- 本机 Go 1.27 的 gofmt 会把 `push.go` 一处既有对齐改掉，已手工还原以避免 review 噪音；`gofmt -l` 在该文件上可能仍报（工具链差异，非本次引入）。

**给下游 / N7 的接线点**

- 隔离实例验 AC-4.2/4.3/4.4：把 fake `datahub` 放进 PATH，并设 `PIEQI_PIEQI_TRACE_GATE=require|mark`；任务 `Output` 末尾附 ` ```trace ` 围栏。
- 验 AC-7.2：隔离实例需真的注册两台 bot 的 sender（`SyncBotSenders`），任务 `OriginBotID` 指向第二台；`PushOrigin` / `NotifyOrigin` 都会从第二台发出。
- 若后续把闸门改成逐项目配置，只需替换 `NewTraceGate` 的入参来源，`TraceGate.Apply` 与出口不变。

**下一步合并**：本 worktree 提交后 merge 回 `feature/20261209/ed5e2024`（不推 main）。
## N5（TK-07）结论（项目级执行锁）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| core | `internal/core/project_lock.go`（新增） | `ProjectLock` / `ProjectLockHandle`；按 `sha1(clean abs path)` 建 `~/.pieqi/locks/<hash>.lock`；轮询抢锁，超时 `ErrProjectLockTimeout`；Release 幂等 |
| core | `internal/core/project_lock_unix.go`（新增） | `syscall.Flock(LOCK_EX\|LOCK_NB)` / `LOCK_UN`；`EWOULDBLOCK`/`EAGAIN` 判忙 |
| core | `internal/core/project_lock_windows.go`（新增） | `windows.LockFileEx(LOCKFILE_EXCLUSIVE_LOCK\|LOCKFILE_FAIL_IMMEDIATELY)` / `UnlockFileEx`；`ERROR_LOCK_VIOLATION` 判忙 |
| core | `internal/core/task_runner.go` | 新增 `SetProjectLock` / `acquireTurnLock` / `releaseTurnLock`；`run()` 入口整轮持有；`transition()` 的 `waiting_input`/终态释放；`Cancel` 直连 Update 分支补释放 |
| wiring | `cmd/pieqi/main.go` | `runner.SetProjectLock(core.NewProjectLock(dataRoot, logger), 30s)` |
| deps | `go.mod` | `golang.org/x/sys` 由 indirect 提升为直接依赖（Windows `LockFileEx` 所需；design §2.2 已预期） |
| test | `internal/core/project_lock_test.go`（新增） | AC-6.1 / 6.2 / 6.3 / 6.4 四条回归 |

**Decisions（本节点拍定的实现口径）**

1. **获取点在 `TaskRunner.run` 入口，而不是 `botFlow.handle`**（与 N3 handoff 原建议不同）：
   本票涉及面只列 `project_lock*.go` + `task_runner.go`；获取点与释放点（`transition`）同属 runner，
   「turn 级持有」才有一个可证明的边界。若在 `botFlow.handle` 里 Acquire 再交给 runner 释放，需要把
   handle 跨包传递，且 `StartTask=nil`（单测）/ 建任务失败都会留下没有释放者的锁。
   三种失败路径（等锁超时 / 任务已取消 / 进程崩溃）都由 runner 的 defer + OS 自动释放兜底。
2. **只给 bot 对话任务加锁**（`OriginBotID != ""`，TK-05 建，`WorktreePath=ProjectPath`）。
   面板任务各有独立 worktree，互不改同一工作目录；全量加锁会无谓串行化整机任务，
   也违反 design §5.5「锁不外溢到面板链路」的回滚边界。该门禁有单测锁定（`TestProjectLockSkipsNonBotTask`）。
3. **锁键 = clean + abs，Windows 再转小写**后取 sha1。文件名不落明文路径（路径可能含用户名）。
   同一目录的 `C:\Foo` / `c:\foo` 必须落到同一把锁，否则 AC-6.1 可被拼写绕过。
4. **释放点**：`transition(target=waiting_input|completed|failed|cancelled)` 在状态落盘后立刻释放
   （design U-21）。`Cancel` 的 claude 路径直接 `store.Update` 绕开 `transition`，已就地补释放。
   `run()` 另加 `defer` 兜底（重复释放幂等）。
5. **等锁超时 = 30s**（U-14），超时把任务判 failed 并在 Error 中写「前面还有任务在同一个项目里执行…」；
   面向用户的「排队中」文案可在 TK-10 从任务 Error / 回执观察，本票不新增 IM 回执。
6. 拿锁后复查任务状态：等锁期间被 Cancel / 删除的任务不复活（释放新锁后直接退出）。
7. `run` 里先拿锁、后取 pending 图片 / 建 worktree / 等并发槽：bot 任务 cwd 就是 `ProjectPath`，
   必须从动工前独占；不触碰原有 cwd 逻辑。

**证据（默认环境，EXIT=0）**

- `go test ./internal/core -run 'TestProjectLock' -v` → 5 用例全 PASS：
  `SerializesSameProject`(AC-6.1，`order=turn-a,turn-b` 且 B 在 A 持锁期间拿不到)、
  `ReleasedOnWaitingInput`(AC-6.2，`secondStarted=true` 且 `firstStatus=waiting_input`)、
  `ParallelDifferentProjects`(AC-6.3，elapsed < single×1.5)、
  `UsesOSFileLock`(AC-6.4，源码含 `Flock`/`LockFileEx`)、
  `SkipsNonBotTask`(回滚边界)。
- `go test ./internal/...` → 全绿（core 80.1s / api 26.8s / agent / lark / model / sqlite 等）。
- `go vet ./internal/core` → EXIT=0；`GOOS=linux` / `GOOS=darwin` 交叉编译 `./internal/core` → EXIT=0（验证 unix 分支可编）。
- `go vet ./cmd/pieqi` → EXIT=0（临时放 `web/dist/index.html` 仅供 `//go:embed` 编译，已删除；未产出 exe、未起服务）。

**降级 / 未验项（如实记录）**

- **跨进程互斥只做了源码级证明**：单测在同一进程用两个句柄验冲突；真正「两个 pieqi 进程抢同一把锁」
  留给 TK-10 的隔离实例（若只起一个实例，则该项按源码观测 + OS 锁语义结项，不写 PASS）。
- **AC-6.2 只到组件级**：证明「waiting_input 落盘后锁可被下一轮拿到」，不证明真实 bot 双消息的端到端时序（TK-10）。
- **approval 续跑后不再重新拿锁**：按 U-21 默认值，waiting_input 已释放；用户批准后第一轮继续执行时
  可能与第二轮并行。这是「进入 waiting_input 即释放」的直接推论，若产品不接受，改在 approval 续跑前重新 Acquire
  （会阻塞审批投递，需另拍）。
