# N12（TK-20）交接 · P1-D 前端上下文检查器与轨迹导出

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N12（frontend）
> 覆盖 AC：AC-2.2、AC-23.1、AC-23.4、AC-23.5

## 1. 实现结论

- **上下文检查器抽屉**（新 `web/src/features/employees/EmployeeContextDrawer.vue`）
  - 从 `EmployeeChat.vue` 内联 Modal 抽为独立只读抽屉（右侧滑出、Esc / 遮罩 / 关闭按钮），根 `data-testid="emp-context"` 带 `data-bot-id` / `data-conversation-id` / `data-owner-key`。
  - 区块齐备（均来自真实 API 数据）：作用域文案（员工名称+id / 当前会话 / owner）、只读标注、注入 Prompt 全块 `emp-context-block`（layer/source/chars/text）、完整拼装预览 `emp-context-preview`、生效工具与 MCP `emp-context-tools`、沙箱 `emp-context-sandbox`、渠道 `emp-context-channel`、记忆文件清单 `emp-context-memory` + 去记忆 tab 跳转 `context-jump-memory`、最近活动 `emp-context-activity`。
  - 作用域绑定：打开 / `conversationId` / `ownerKey` 变化时重新请求 `GET /api/bots/:id/context?conversationId=&owner_key=`，同员工切换会话后 CTX 块与预览随会话变化不串台。
  - 预览=注入逐字一致：同时请求 `GET /api/bots/:id/prompt-preview`（相同 `conversationId` / `owner_key` / `channel` / `chat_type`），UI 展示完整拼装文本并标 `emp-context-preview-match`「预览与注入逐字一致」（逐字比较 preview.prompt 与 context.prompt.prompt）。
- **`EmployeeChat.vue` 集成**
  - 上下文入口 `open-context-btn` 打开上述抽屉；`go-memory` 跳转记忆 tab。
  - 轨迹入口 `chat-trajectory` 改为打开只读轨迹弹窗 `emp-trajectory`：拉取 `GET /api/bots/:id/trajectory?...&format=json`，逐段渲染 `trajectory-seg` 与每段耗时 `trajectory-seg-duration`（含 superseded 标记），并提供 `trajectory-download` 纯文本下载。
- **前端 API / 类型**（`web/src/services/api/bots.ts`、`web/src/types/api.ts`）
  - `getBotPromptPreview` 支持作用域参数（conversationId / owner_key / channel / chat_type）。
  - 新增 `getBotTrajectory`（`format=json` 结构化段，含 `duration_ms`）与 `BotTrajectoryExportDto` / `BotTrajectorySegmentDto`；`BotPromptPreviewDto` 补 `prompt` / `scope` / `scope_source`。
- **后端配合两处（保证预览与真实注入同源）**
  - `internal/api/bots_trajectory.go` `resolveBotContextScope` 补 `MCPServers: s.mcpServers.BoundServers(bot)`，上下文检查器的注入块含 MCP 引导块，与 `bot_flow` / `prompt-preview` 一致。
  - `internal/api/bots.go` `getBotPromptPreview` 响应补 `prompt: core.AssembleBotPrompt(blocks, "")`，供前端逐字比对。
- **测试**
  - 组件单测 `web/src/features/employees/EmployeeContextDrawer.spec.ts`（只读聚合各区块+绑定参数；预览=注入逐字一致；切换会话重新请求不串台）。
  - 真机 e2e `web/e2e/employees-context.spec.mjs`（隔离端口 3218 + 独立 `PIEQI_HOME` + `launchE2EBrowser`）：真实配置（MCP 绑定 / 沙箱 / 渠道 / 记忆 / 任务活动）驱动抽屉；两会话切换不串台；UI 预览与 context/prompt-preview 逐字一致；去记忆 tab 跳转；轨迹弹窗逐段耗时与 API 一致；只读不改任务；无横向溢出 + JS-0。

## 2. 自检证据

- `cd web && npm run typecheck` → PASS（含 `tsconfig.e2e.json`）。
- `cd web && npm run test` → 78 files / 635 tests PASS（含 `EmployeeContextDrawer.spec.ts` 2 tests）。
- `cd web && npm run build` → PASS（`guard-dist` OK assets=41）。
- `go test ./internal/api -run 'TestBotContext|TestBotTrajectory|TestBotPromptPreview' -count=1` → PASS（工作区 `build/.modcache` / `.gocache` / `.gotmp`）。
- `go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS（内嵌新 `web/dist`）。

## 3. 待宿主侧补证（沙箱二进制限制）

- 本节点按沙箱纪律经 `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs --port 3218` 尝试运行，但注入的 `PIEQI_E2E_BIN` 为宿主当前部署旧二进制（不含本需求分支后端与前端）：
  - `POST /api/mcp-servers` → 404；`GET /api/bots/:id/context` 无字段；页面无 `emp-tab-chat`（旧前端），e2e 退出码 2。
  - 证据：`build/context-e2e.md`（未入库）。
- 需在需求合入并重新构建/投递宿主二进制后，由宿主通道执行：
  - `node web/e2e/run-host.mjs --spec web/e2e/employees-context.spec.mjs --port 3218`
  - 回归：`employees-chat.spec.mjs`、`employees-memory.spec.mjs`、`employees.spec.mjs`（抽屉保留 `emp-context-block` / `context-jump-memory` 及 5 块口径）。

## 4. 备注

- 测试期 `web/node_modules`、`build/.npm-cache`、`build/.modcache`、`build/.gocache`、`build/.gotmp` 均在工作区且被忽略，未入库。
- 未执行 `git push`；按流程合入需求集成分支 `feature/20261229/2bff5a27`。
