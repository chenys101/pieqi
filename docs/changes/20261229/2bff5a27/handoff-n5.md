# N5（TK-06 / TK-07 / TK-08）交接 · 员工 P1-B MCP 注册表、生产注入与只读白名单

> 需求：`2bff5a27` · 目标分支：`feature/20261229/2bff5a27` · 节点：N5（backend）
> 覆盖 AC：AC-14.1～14.4、AC-15.1～15.3、AC-16.1～16.4、AC-17.1～17.3、AC-26.1（测试连接部分）

## 1. 实现结论

- **TK-06 MCP 注册表与绑定（AC-14.1 / AC-15.1 / AC-26.1）**
  - SQLite `mcp_servers` 表（与 tasks 同库 `pieqi.db`，纯增量建表）：字段 `id/name/transport/command/args_json/env_json/url/enabled/readonly_tools_json/tools_json/created_at/updated_at`；`name` 唯一。
  - `internal/store/mcp.go` 定义 `MCPServerRepo`（不并入 `Store` 接口，旧 fake 无需实现）；`internal/store/sqlite/mcp_servers.go` 实现 CRUD。
  - `internal/core/mcp_registry.go`：`MCPRegistry`（构造 `NewMCPRegistry(store.Backend())`）负责校验、id/时间戳、按 id 或 name 查找绑定、删除/更新；secret 类 env（`*TOKEN*`/`*SECRET*`/`*KEY*`/`*PASSWORD*` 等）响应层脱敏为 `******`，存储保留真实值供注入；更新回传占位时保留旧真实值。
  - API（`internal/api/mcp_servers.go` + `router.go`）：
    - `GET /api/mcp-servers`、`GET /api/mcp-servers/:id`（读，与 /api 同鉴权）
    - `POST /api/mcp-servers`、`PUT|PATCH /api/mcp-servers/:id`、`DELETE /api/mcp-servers/:id`、`POST /api/mcp-servers/:id/test`（写，内网 `BindOpGate`）
    - 列表/详情/写响应均脱敏；删除自动解除所有员工 `exec_config.mcp_servers` 绑定并触发 `notifyBotChanged`。
    - 测试连接返回 `{ok, latency_ms, tools:[{name,description,readonly}], error?}`；失败 `ok=false` + 可读中文错误（`internal/core.TestMCPConnection` 支持 stdio JSON-RPC initialize/tools/list 与 http/sse POST；失败错误做 secret 值替换，超时/缺命令/进程退出均有可读提示）。
  - `BotExecConfig.mcp_servers []string`：JSON 键恒显式下发（nil → `[]`）；反序列化空数组归一 nil（存量兼容、零回归）；`PATCH /api/bots/:id` 绑定未知 server 返回 400 且不落盘（`MCPRegistry.ValidateBindings`）。
- **TK-07 生产注入与提示词引导（AC-14.2～14.4 / AC-15.2～15.3 / AC-17.1～17.3）**
  - `internal/core/mcp_wiring.go`：`BuildMCPTaskPlan` 按任务 `OriginBotID` → bot 绑定且启用的 server 组装 `SessionConfig.MCP`（`agent.MCPServer` 扩展 `Command/Args/Env`）；`OriginIdentity` 经 env 透传：`PIEQI_OWNER_IDENTITY` / `PIEQI_ORIGIN_IDENTITY` / `PIEQI_OWNER_KEY` / `PIEQI_ORIGIN_CHANNEL` / `PIEQI_BOT_ID`。
  - `task_runner.go` 在 `ensureACPSession` 写 `cfg.MCP`；无绑定/未启用为空（非 MCP 任务零回归）；复用 `agent.FilterMCPServersForSandbox`（仅 stdio，http/sse 原因码 `sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled`，任务不失败），原因码与任务级只读白名单写入任务事件。
  - `internal/agent/adapter.go` / `acp.go`：`agent.MCPServer` 增 `Command/Args/Env`；`toACPMcpServers` 映射 stdio Command/Args/Env（无 Command 时兼容旧 URL 作命令，保持非沙箱既有出口形状），`ACPAgent.NewSession` 既有沙箱过滤逻辑继续生效。
  - `internal/core/bot_prompt.go`：`BotPromptScope.MCPServers`；绑定非空时追加 `Layer=MCP` 引导块（只含绑定 server 工具：工具全名 / 用途 / 只读或写 L2，含「数字必须来自工具」「无溯源不下结论」「batch_id / as_of / 版本」规则）；无绑定不注入；`prompt-preview`、`bot_flow`、`bot_flow debug` 均用同一 `BoundServers` + `BotPromptBlocks`（预览=注入逐字一致）。
  - `internal/core/mcp_wiring.go`：`MissingMCPProvenance` / `WarnMCPProvenance` 缺 `batch_id`/`as_of`/`version` 只告警不编造；生产工具结果路径（`agent_toolcall.go` 的 MCP 结果）调用告警。
  - 契约文档：`docs/notes/employee-p1-sta-mcp-contract.md`（明确 sta 仓负责 MCP 外壳/查询/契约测试，pieqi 仅注册/绑定/透传/引导，不实现 sta 查询逻辑）。
- **TK-08 任务级只读白名单与审计（AC-16.1～16.4）**
  - `internal/sandbox/mcp_policy.go`：`MCPReadonlyToolNames`（只取声明只读，排除声明写工具）、`MCPTaskAllowlist`（生成 `mcp__server__tool` + 来源 `server:<name>`）、`Resolver.WithMCPReadonlyTools` / `MCPTaskResolver`（基于全局副本叠加任务白名单，不改全局 Resolver / `sandbox.mcp_readonly_tools`，不影响其他 bot）。
  - `PermissionWire.SetMCPReadonlyAllowlist` + `resolverForRequest`：按任务注入 resolver 副本；只读工具 ToolKind=read（沙箱 InLease 免审直跑），写/未知/其他 bot 工具保持 `other`（默认 L2 人工，L3 仍不可自动放行）。
  - `TaskRunner.recordTaskMCPPolicy`：任务事件含「MCP 只读白名单（任务级，来源 bot=…）」与工具来源；同时写 `sandbox.AuditEventTypeMCPPolicy="mcp_readonly_policy"` 审计记录（payload `mcp_readonly_tools` / `mcp_readonly_source` / `mcp_rejected_servers` / `read_only`），审计字段已加入白名单脱敏表。

## 2. 自检证据

- `go test ./internal/api -run 'TestMCPServers|TestBotMCPServers' -count=1` → PASS（CRUD 往返、secret 脱敏、更新保留 secret、测试连接延迟+工具+可读错误、删除解绑、绑定键缺省 `[]`、未知 server 400 不落盘、预览含 MCP 块且与注入同源）
- `go test ./internal/api -count=1` → PASS（全量 api 套件，含既有 BotExecConfig 用例）
- `go test ./internal/core -run 'TestMCP|TestBotPrompt|TestBotsStoreExecConfigRoundTrip|TestWireToolCall|TestTool' -count=1` → PASS（`TestMCPInjectionAndIdentityPassthrough` / `TestMCPPlanSandboxFilterAndReasons` / `TestMCPReadonlyRiskBoundaries` / `TestMCPMissingProvenanceWarnOnly` / `TestBotPromptMCPGuide`）
- `go test ./internal/agent -count=1` → PASS（新增 `TestMCPServersACPMappingAndFilter`；既有 `TestMCPTransportResolution`、`TestFilterMCPServersForSandbox`、`TestACPAgentNewSession_MCPFilterByMode` 均通过）
- `go test ./internal/sandbox -run 'TestMCPReadonly|TestResolver_MCP' -count=1` → PASS（`TestMCPReadonlyTaskScopedAllowlist`：任务级 allowlist、全局不变、写/未知/跨 bot 工具 other）
- `go test ./internal/store/sqlite -count=1` → PASS（migrate 新表 + 既有用例）

## 3. 备注

- 全量 `go test ./internal/core -count=1` 中环境相关失败与基线同类（ACL `Access is denied`、受限令牌 `CreateRestrictedToken`、git `$GIT_DIR` 过大、`TestWirePermission_ForbiddenAlwaysRunsInLegacyChain` 等，见 N3 交接）；本节点改动相关定向用例全绿。
- 未做前端（N6 / TK-09 负责设置页 MCP 区块与员工绑定 UI；本节点只落后端 API/类型，`BotExecConfig` 响应已带 `mcp_servers`）。
- 未 `git push`；按流程合入 `feature/20261229/2bff5a27`。
- 测试缓存使用既有只读缓存 `build/.gomod`（未写工作区外，未改仓库依赖）。
- 后续测试票可验：`TestMCP`、`TestBotMCPServers`、`TestMCPServers`、`TestMCPReadonly`。
