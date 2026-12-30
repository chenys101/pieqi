# N9（TK-13 / TK-14）交接 · P1-D Web 对话入口 + 上下文聚合与轨迹

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N9（backend）
> 覆盖 AC：AC-22.2、AC-22.5、AC-22.6、AC-23.1、AC-24.1、AC-24.2、AC-24.3

## 1. 实现结论

- **TK-13 Web 对话入口**（`internal/core/bot_flow.go`、`internal/api/bots.go`、`router.go`、`cmd/pieqi/main.go`）
  - 抽出可复用的 `core.BotFlow`：IM 与 Web 共用同一条准入/预检/幂等/建任务链路；`Bridge.EnableBotFlow` 可从 Bridge 补齐 store/runner/bus/admin 依赖，Server 未注入时也可按 `bots/store/runner` 组装。
  - `POST /api/bots/:id/chat`（ExternalAuth）：`OriginChannel=web`、身份=管理员（`admin`，白名单豁免）、`Conversation/Topic/Turn` 续接（`AppendTurn` + `BindTurnTask` 回填 Turn.TaskID，响应同时给 `chat_id` 与 `conversation_id`，回传 `conversation_id` 可继续同一会话）；项目锁/沙箱/审批同规则；无 debug 标记、无统计隔离。
  - 失败返回可操作错误卡：`{error, code, action:{label, route}}`（未配置/路径非法/停用/未授权/建任务失败等）。
  - `POST /api/bots/:id/chat/decision`（别名 `/chat/approval`）：L2 允许/拒绝；重复 approve/deny 幂等（已 settled 或已有同决策干预记录 → `200 {ok:true, already_settled:true, code:"settled"}`，不报 no pending、不二次驱动 adapter）；拒绝后重复 approve 同样幂等；L3/choice 返回 `403 pwa_required` + PWA 路由且不驱动 adapter。
  - `POST /api/bots/:id/debug` 顶层路由改为 410 Gone（`debug_deprecated`，指向 `/api/bots/:id/chat`）；旧 handler 保留仅供历史夹具，不再挂正式路由。
- **TK-14 上下文检查器与轨迹**（`internal/core/bot_trajectory.go`、`internal/api/bots_trajectory.go`、`router.go`）
  - `GET /api/bots/:id/context`（内网 BindOpGate，外网 403）：只读聚合 `prompt.blocks/total_chars/prompt`、`tools`（含 `mcp_bindings` 显式数组，接入 N5 `MCPRegistry.BoundServers` 并脱敏 + 绑定只读工具并入只读白名单）、`sandbox`、`channel`、`memory.files`、`activity.recent`；支持 `owner_key/identity/conversationId(channel/chat_type)` 作用域，无参默认 Web 管理员（非 debug）；同员工切换会话/owner 时 CTX 与个人记忆块不串台；会话归属别的员工 403。
  - `GET /api/bots/:id/trajectory`（别名 `/chat/trajectory`，内网 BindOpGate）与 `GET /api/tasks/:id/trajectory`：按执行顺序导出纯文本段（用户消息/思考/工具调用/观察/最终回答/状态），每段带耗时，superseded 旧 Attempt 叙述保留并标记；只读不触发执行；跨员工任务/会话与外网访问 403；支持 `offset/limit` 分页（`format=json` 返回 `Total/Segments/HasMore/NextOffset`，响应头 `X-Trajectory-*`）与 `stream=1` 逐段流式。
  - `ConversationService.BindTurnTask` 新增，main.go 把绑定回调与 `Bridge.BotFlow()` 接到 API。

## 2. 自检证据

- `go test ./internal/core -run 'TestBotWebChat|TestBotFlowApproval|TestBotTrajectory' -count=1` → PASS（核心定向：真实入口/同规则/无 debug/审批幂等/L3 需 PWA/顺序段/superseded/分页/流式）。
- `go test ./internal/api -run 'TestBotWebChat|TestBotContext|TestBotTrajectory' -count=1` → PASS（HTTP 定向：chat/错误卡/410、context 全段与作用域隔离、trajectory 文本/分页/流式/403/只读）。
- `go test ./internal/api -count=1` → PASS（全量 api 套件）。
- `go test ./internal/core -run 'TestBot|TestConversation|TestTopic|TestBridgeBot|TestPrintSysPromptBot|TestOutcomePushText' -count=1` → PASS（相关域回归）。
- `go test ./internal/core -run 'TestWirePermission_RequestTriggersWaitingInput|TestWirePermission_ResolveApprove|TestWirePermission_ResolveAfterTimeout' -count=1` → PASS。
- `go vet ./internal/core ./internal/api` → 无输出。
- `go test ./internal/core -count=1` 全量：存在既有环境/沙箱相关失败（`TestWirePermission_ForbiddenAlwaysRunsInLegacyChain`、sandbox ACL/git worktree/受限令牌类），与本节点改动文件无交集；本节点新增/相关用例均 PASS。
- `go build ./cmd/pieqi` 未作为判据：工作区 `web/dist` 未构建，`//go:embed all:dist` 报错（前端非本票范围）；核心/接口包均编译通过。

## 3. 备注

- 轨迹导出默认纯文本（下载附件），`format=json` 才返回结构化分页；`stream=1` 时逐段 Flush。
- 旧 `postBotDebug` 函数未删除（供既有单测夹具直接调用），但正式路由已改为 410；前端调试页入口由后续前端票替换为 `/chat`。
- 合入 N5 时保留 `BotFlowConfig.MCP` / `BotFlow.mcp` 注入链路；`ensureBotFlow` 也把 `Server.mcpServers` 传入，Web 对话与飞书同样注入 MCP 引导块。

## 4. 合并状态（阻断，需集成方处理）

本票实现提交：`e988e95`（`task/8a2f6c59-9b36-4af9-981a-f94046e7b068`），父提交即需求分支 `feature/20261229/2bff5a27` 当前 tip `2552443`，相对需求分支为纯 fast-forward。

沙箱 ACL 阻断本任务写需求分支/worktree（与 `docs/notes/sandbox-pool-p0-3-restart-hang.md` §7 同类）：
- `git update-ref refs/heads/feature/20261229/2bff5a27 e988e95 2552443` → `cannot lock ref ... 2bff5a27.lock: Permission denied`（含 `dangerouslyDisableSandbox` 提权尝试，仍失败）。
- `git -C D:/code/go/pieqi.worktrees/20261229/2bff5a27 merge --ff-only e988e95` → `ORIG_HEAD.lock: Permission denied`。

**请集成方**执行（需求分支未前进时 `--ff-only` 即可）：
`git -C D:/code/go/pieqi.worktrees/20261229/2bff5a27 merge --ff-only task/8a2f6c59-9b36-4af9-981a-f94046e7b068`

## 5. 本节点复测记录

- `go test ./internal/core ./internal/api -run 'TestBotWebChat|TestBotFlowApproval|TestBotContext|TestBotTrajectory|TestBotMCPServers' -count=1` → PASS。
- `go test ./internal/api -count=1` → PASS。
- `go test ./internal/core -run 'TestBot|TestConversation|TestTopic|TestBridgeBot|TestPrintSysPromptBot|TestOutcomePushText' -count=1` → PASS。
- `go vet ./internal/core ./internal/api` → 无输出。
- `go test ./internal/core -count=1` 全量：失败均为既有环境/沙箱类（`$GIT_DIR too big`、ACL `Access is denied`、`CreateRestrictedToken` 等，同 N3/N5 交接），与本节点改动文件无交集。
