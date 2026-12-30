# N10（TK-15 / TK-16 / TK-17）交接 · P1-D 异常任务、健康诊断与会话管理 API

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N10（backend）
> 覆盖 AC：AC-25.1、AC-25.3、AC-25.4、AC-26.2、AC-26.3、AC-27.1、AC-27.3

## 1. 实现结论

- **TK-15 异常任务检测与处置**（`internal/core/agent_runtime.go`、`internal/api/agent_runtime.go`、`router.go`）
  - 判定口径（`core.DetectAbnormalTasks`，数据来自 `TaskStore` + 运行时状态 `AgentRuntimeProvider`；`TaskRunner.TaskRuntimeState` 实现活跃进程 / ACP adapter / turn 队列探测）：
    - **卡死（stuck）**：任务 `running` 且工具挂起（未闭合 `tool_use` 超阈或运行时 `ToolHung`）/ 审批超时未决（approval 决策超阈）/ 长空窗无事件（`stalled` 默认 >30min）；`waiting_input(approval)` 超时也算卡死；`waiting_input(choice)` 属合法持久态不报。
    - **孤儿（orphan）**：任务 `running` 但无活跃 adapter / 活跃轮次。
    - 正常在跑的 `running`（有活跃 adapter/turn、近期有活动、无挂起/超时）与终态 / pending / planned 不进入异常列表。
    - 阈值可配置：默认 30min（`DefaultStalledThreshold` / `DefaultToolHungThreshold` / `DefaultApprovalTimeout`），支持 `Server.SetAgentRuntimeConfig`、`POST/GET` query 覆盖 `stalled_minutes` / `tool_hung_minutes` / `approval_timeout_minutes`（及 `*_seconds`），非法值 400。
  - 路由（管理员门 = 非管理员 403；`X-Pieqi-Role: member` 或外网非管理员均 403；handler 内同样校验）：
    - `GET /api/abnormal-tasks`（别名 `/api/runtime/abnormal-tasks`）
    - `POST /api/abnormal-tasks/:id/soft-stop` / `hard-stop` / `recycle` / `action`（body `{action}`）
    - `POST /api/abnormal-tasks/batch-dispose`（别名 `/batch`）
  - 动作与状态一致：
    - 软停：记录请求（`core.AgentRuntimeTracker`），卡死条目保留并转为 `status=soft_stop_requested` / `disabled=true` / `soft_stop_requested=true`，任务仍 `running`；
    - 强停：`runner.Cancel`（或落盘兜底）→ 任务 `cancelled`，清理会话与软停标记，从异常列表移除；
    - 回收：孤儿落 `failed` + `FinishedAt` + 清理会话，从异常列表移除；
    - 批量处置：默认卡死→软停、孤儿→回收，返回 `results/soft_stopped/recycled/abnormal_tasks`（剩余列表与任务库一致）。
- **TK-16 健康诊断与单项测试**（`internal/api/bots_health.go`、`internal/core/sandbox_prod_wiring.go`、`cmd/pieqi/main.go`、`router.go`）
  - `GET /api/bots/:id/health`（别名 `/health-checks`、`/health-diagnosis`）：实时聚合 4 项 `{id,name,category,status,message,action}`：
    - `bot_config` 员工配置完整性（引擎 / 项目路径 / 停用态，修复 action `/employees`）；
    - `mcp` MCP 连接（复用 `mcpServers.BoundServers` + `mcpTester`/`core.TestMCPConnection`，延迟 + 工具数，失败可读）；
    - `channel` 渠道（复用 `core.BotChannelHealthFor`，断线/未绑定/未接入运行态可读）；
    - `sandbox_doctor` 沙箱 doctor（非沙箱员工 healthy 未启用；沙箱员工复用现有 `sandboxd/doctor` 实时报告，`SandboxRuntime.RunDoctorReport` 经 `SetSandboxDoctorRunner` 接线）。
  - 单项测试：`POST /api/bots/:id/test-model`（别名 `/model-test`、`/test/model`）返回 `{ok,status,latency_ms,message,error?,available_models}`，默认走 `agent.ListAgentModels`（`SetModelTester` 可注入）；`POST /api/bots/:id/test-channel`（别名 `/channel-test`、`/test/channel`）返回延迟/可用性与可读失败。
  - `/api/bots/:id/health` 保留 N7 渠道兼容字段（`health`/`channel_health`/`bound`/`connected`/`channel_status`）；`/channel-health` 旧 handler 不变。
- **TK-17 会话管理 API**（`internal/api/sessions.go`、`router.go`）
  - `GET /api/sessions`：按员工（`bot_id`/`bot`/`origin_bot_id`）、渠道（`channel`）、来源（`source`/`origin_channel`）筛选；标题 / ID 搜索（`q`/`query`/`search`/`keyword`，大小写不敏感）；服务端分页（`page`/`page_size` 或 `offset`/`limit`，默认 20，上限 100），响应含 `sessions`/`items`/`total`/`page`/`page_size`/`total_pages`/`has_more`/`stats`/`source_badges` 与 `no_debug_isolation=true`、`debug_isolated=false`、`no_debug_source=true`、`stats_not_isolated=true`。
  - 来源口径：`web` → 来源徽标「Web 对话」，`lark` → 「飞书」；旧 `debug` 归一到 `web`（无 debug 来源），Web 与飞书同口径计入 `stats.web_count` / `stats.feishu_count`，无统计隔离。
  - `PATCH /api/sessions/:id`：`{"model":"..."}`（兼容 `default_model`）原地改默认模型并落盘 `Task.Model`，返回更新后的 session / task；不存在 404、缺字段 400。

## 2. 自检证据

- `go test ./internal/core -run 'TestAgentRuntime' -count=1` → PASS（stalled/工具挂起/审批超时/孤儿/正常 running 排除/阈值可配/软停标记）。
- `go test ./internal/api -run 'TestAbnormalTasks|TestSessions|TestBotHealth|TestBotModelTest' -count=1` → PASS（判定口径、阈值、软停/强停/回收/批量状态一致、非管理员 403；筛选/搜索/分页/改模型/来源徽标与统计；健康项 status/message/action 与模型/渠道测试）。
- `go test ./internal/api -count=1` → PASS（全量 api 套件）。
- `go vet ./internal/core ./internal/api` → 无输出。

## 3. 备注

- 测试环境：`GOMODCACHE` 默认指向宿主不可读路径，测试期使用工作区内 `build/.modcache` 与 `build/.gocache`（已在 `.gitignore` 下，未入库）；未设置 `GOTMPDIR` 给 `go test`。
- 未做前端（N10 仅后端；健康抽屉 / 仪表盘异常区块 / 会话管理 UI 由后续前端票消费上述 API）。
- 运行时阈值默认 30min；`stalled` 依据事件时间（无事件时回落 `UpdatedAt`），避免被 `Create`/非活动写操作刷新时间掩盖长空窗。
