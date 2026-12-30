# sta 只读 MCP 契约（员工 P1-B / AC-17）

> 归属：`sta` 仓负责 MCP stdio 外壳实现与契约测试；`pieqi` 仓只负责**注册 / 绑定 /
> 身份透传 / 提示词引导**，**不实现任何 sta 行情或自选股查询逻辑**（AC-17.3）。
> pieqi 侧实现：`internal/core/mcp_registry.go`、`internal/core/mcp_wiring.go`、
> `internal/core/bot_prompt.go`、`internal/core/task_runner.go`；
> 测试：`internal/core/mcp_wiring_test.go`、`internal/core/bot_prompt_test.go`。

## 1. 仓库归属（边界）

| 能力 | 归属仓 | 说明 |
|---|---|---|
| MCP stdio server 外壳（initialize / tools/list / tools/call） | **sta 仓** | 由 sta 仓实现并维护 |
| `query_holdings` / `get_quote` 等查询实现与数据源 | **sta 仓** | pieqi 不内嵌任何 sta 查询代码/凭据 |
| 契约测试（工具 schema、溯源字段、错误语义） | **sta 仓** | 联调证据单列，pieqi 不伪造 sta 返回 |
| MCP 注册表（SQLite `mcp_servers`）与 CRUD API | pieqi 仓 | `GET/POST/PUT/DELETE /api/mcp-servers`、`POST /api/mcp-servers/:id/test` |
| 员工绑定 `BotExecConfig.mcp_servers` | pieqi 仓 | 未知 server 保存 400 不落盘 |
| `OriginIdentity` 透传（env） | pieqi 仓 | 任务级注入 MCP 进程环境 |
| 任务级只读白名单 / 提示词引导 / 侧缺溯源告警 | pieqi 仓 | 只读工具来自 server 声明，写/未知工具 L2 |
| sta 联调证据 | 单列 | 本文件只记录契约；未联调前不填伪造结果 |

## 2. 注册与绑定（pieqi 侧）

注册一条 stdio MCP server（示例）：

```json
POST /api/mcp-servers
{
  "name": "sta-stocks",
  "transport": "stdio",
  "command": "sta-mcp",
  "args": ["serve", "--stdio"],
  "env": {"STA_ENDPOINT": "http://127.0.0.1:9000", "STA_TOKEN": "***"},
  "enabled": true,
  "readonly_tools": ["query_holdings", "get_quote"],
  "tools": [
    {"name": "query_holdings", "description": "查询当前用户自选股持仓", "readonly": true},
    {"name": "get_quote", "description": "查询指定标的实时行情", "readonly": true},
    {"name": "group_create", "description": "新建自选股分组（写，L2 人工）", "readonly": false}
  ]
}
```

- 列表 / 详情 / 创建 / 更新响应中的 secret 类 env（`*TOKEN*`、`*SECRET*`、`*KEY*`、
  `*PASSWORD*` 等）脱敏为 `******`，不回显明文；更新时回传 `******` 保留原值。
- 绑定到员工：`PATCH /api/bots/:id` 的 `exec_config.mcp_servers` 引用 server 的 id 或 name
  （缺省 `[]`）；引用不存在的 server 保存 400 且不落盘。
- 删除 MCP server 自动从所有员工的 `exec_config.mcp_servers` 解除绑定。

## 3. 身份透传（pieqi 侧 → MCP 子进程）

任务打开会话时，pieqi 按绑定且启用的 server 组装 `SessionConfig.MCP`，并把任务来源身份
注入 MCP stdio 进程 env（只对当前任务生效，每轮/每用户独立）：

| env | 值 |
|---|---|
| `PIEQI_OWNER_IDENTITY` | 任务 `OriginIdentity`（如飞书 open_id / Web 管理员身份） |
| `PIEQI_ORIGIN_IDENTITY` | 同上（兼容别名） |
| `PIEQI_OWNER_KEY` | 归一 owner（`lark:<identity>` / `web:<identity>`） |
| `PIEQI_ORIGIN_CHANNEL` | `OriginChannel`（`lark` / `web` 等） |
| `PIEQI_BOT_ID` | 来源员工 `OriginBotID` |

sta 外壳须按 `PIEQI_OWNER_IDENTITY` 查询**该用户自己的**自选股/持仓，不得跨用户读取。

## 4. 工具与溯源契约

- 只读工具（`readonly_tools` 或 `tools[].readonly=true`）才进入任务级 resolver 只读白名单，
  沙箱 InLease 免审直跑；写操作工具（如 `group_create` / `group_promote` / `import_blk`）
  与未知工具默认 L2 人工审批；L3 硬边界始终人工。
- 不修改全局 `sandbox.mcp_readonly_tools` 与其他员工；白名单来源写入任务事件与审计记录
  （`mcp_readonly_policy`，含工具清单与 `server:<name>` 来源）。
- sta 工具返回的**数字结果**必须带溯源字段：`batch_id`、`as_of`、`version`。
  - pieqi 侧检查逻辑：`core.MissingMCPProvenance` / `core.WarnMCPProvenance`；
    缺失时**只告警**（日志 warn，返回缺失字段名），**不伪造字段、不补默认值、不编造数字**。
  - 提示词引导块固定包含「数字必须来自工具」「无溯源不下结论：若工具返回缺少
    `batch_id` / `as_of` / 版本信息，只能明确告警说明缺失，不得伪造字段或下结论」。
- 提示词渐进披露：只注入该员工绑定 server 的工具（工具名 / 用途 / 只读或写 L2），
  不注入未绑定工具；无绑定不注入 MCP 引导块；`prompt-preview` 与真实任务注入同源逐字一致。

## 5. 沙箱模式

- 仅放行 stdio MCP；http/sse 被既有 `FilterMCPServersForSandbox` 过滤，记录原因码
  `sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled`（任务不失败，写入任务事件）。
- 非沙箱模式全量放行（保持现状）。

## 6. 联调与证据

- pieqi 侧自测（不启动真实 sta 进程）：
  `go test ./internal/core -run TestMCP` 覆盖注入、身份透传、沙箱过滤原因码、
  缺溯源只告警、任务级白名单与审计；
  `go test ./internal/api -run 'TestMCPServers|TestBotMCPServers'` 覆盖注册表 CRUD、
  脱敏、测试连接、绑定校验与预览同源。
- sta 外壳实现与契约测试在 sta 仓执行；联调证据由 sta 仓/验收票单列。
  **pieqi 仓不包含 sta 查询实现，也不在联调前伪造 sta 返回数据。**
