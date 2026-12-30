# N11（TK-18）交接 · P1-D 前端员工对话与对话偏好

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N11（frontend）
> 覆盖 AC：AC-22.1、AC-22.3、AC-22.4、AC-22.7（工单口径；规划稿对应 AC-22.1～22.5）、AC-28.1

## 1. 实现结论

- **员工详情「对话」tab**（`web/src/features/employees/EmployeeChat.vue`，`web/src/pages/EmployeesPage.vue`）
  - 原「调试」tab 统一改为「对话」（`emp-tab-chat`，删除 `EmployeeDebug.vue` 与独立调试消息入口）；员工页支持 `?bot=<id>&tab=config|memory|chat` 深链（错误卡修复入口可落地）。
  - 左侧会话列表 `chat-conv-list`：按当前员工过滤 / 按 `origin_chat_id` 聚合任务、日期分组（置顶 / 今天 / 昨天 / 近 7 天 / 更早，置顶本地持久化）、行内展示标题 / 消息数 / 时间 / 来源徽标、`新建会话`（`chat-new`）。
  - 右侧对话面板 `chat-panel` 头部：员工名 / 就绪态 / 沙箱徽标 / 会话 ID / owner / 模型切换（`chat-model`，切换调用 `PATCH /api/sessions/:id` 并随下一条消息传 `model`）/ 上下文（`open-context-btn`，`emp-context` 只读聚合抽屉，作用域绑定当前会话 + `web:admin`）/ 轨迹（`chat-trajectory`，`GET /api/bots/:id/trajectory` 下载纯文本）。
  - 会话选择持久化到 localStorage；刷新后自动回到上次会话并从 `/api/tasks/:id` 真实事件流恢复已落盘消息。
- **分段渲染**（纯逻辑 `web/src/features/employees/chatSegments.ts` + 单测 `chatSegments.spec.ts`）
  - `chat-msg-ai`：来源徽标 / 状态徽标 / 复制 / 思考默认折叠「已深度思考（用时 Ns）」可展开 / 工具调用卡 `chat-tool-card`（名称、参数摘要、结果摘要、状态、耗时、复制、查看详情）/ 正文 `MarkdownBody` 与每段耗时。
  - 工具详情弹窗 `emp-tool-detail`：完整请求参数、响应输出、状态、耗时、复制（`tool-detail-copy`）。
  - 阶段提示 `chat-phase`：生成中（已用时 Ns）/ 等待审批 / 已完成 / 失败 / 已取消；活跃任务轮询刷新。
  - 内嵌审批卡 `approval-card`：复用 `ApprovalSummary` / `ApprovalSegments`；L2 允许一次 / 拒绝调用 `POST /api/bots/:id/chat/decision`（提交前现取最新 decision id 幂等）；L3 仍 403 `pwa_required`，UI 提示“Web 对话不可豁免”并给可操作入口；错误显示可操作错误卡 `chat-error-card`（原因 + code + action 按钮跳转）。
- **输入区**（`#chatInp` / `#chatSend`）
  - Enter 发送、Shift+Enter 换行（IME composing 不误发）；空消息拦截且不发请求；字符计数 `N / 2000` 超长禁发；模型切换随发送生效；建议芯片 `chat-suggest`「设为员工记忆」写入 `POST /api/bots/:id/memory/entries`（PERSONAL，owner `web:admin`）并反馈。
  - 发送走真实 `POST /api/bots/:id/chat`（`OriginChannel=web`，与飞书同一 `bot_flow`），错误按 `{error, code, action}` 渲染错误卡。
- **前端 API / 类型**（`web/src/services/api/bots.ts`、`web/src/types/api.ts`）
  - 新增 `chatWithBot` / `decideBotChat` / `addBotMemoryEntry` / `getBotContext` / `exportBotTrajectory` / `listBotChatSessions` / `updateSessionModel` 与对应 DTO；`TaskDto.origin_bot_id` 补齐；提示词块 layer 兼容 `MCP` / `MEM`。
- **设置页「对话偏好」**（`web/src/pages/SettingsPage.vue`、`web/src/composables/useChatPrefs.ts`）
  - 新增第 7 组「对话偏好」`chat-prefs`：`显示思考`（`chat-pref-thinking`）、`显示全部轮次`（`chat-pref-turns`），默认开，localStorage 持久化；只影响渲染（关闭思考仅隐藏 thinking 分段，落库事件不动；关闭全部轮次只渲染最近一轮）。
- **测试**
  - 新增 `web/e2e/employees-chat.spec.mjs`：隔离端口 3215 + 独立 `PIEQI_HOME` 跑真实 `build/pieqi.new.exe`，覆盖会话分组/置顶、头部字段、分段与工具详情弹窗、复制/状态徽标、阶段提示、刷新保留、输入交互与模型切换、建议芯片写入 PERSONAL、L2/L3 审批、对话偏好默认开与仅渲染、390 无横向溢出、JS-0。
  - 同步更新旧 e2e：`web/e2e/employees.spec.mjs` / `employees-tokens.spec.mjs` 的 tab 与入口改为「对话」/上下文检查器，继续守回归。

## 2. 自检证据

- `cd web && npm run typecheck` → PASS
- `cd web && npm run test` → 75 files / 629 tests PASS（含 `chatSegments.spec.ts` 5、`useChatPrefs.spec.ts` 2）
- `cd web && npm run build` → PASS（`guard-dist` OK assets=40）
- `GOTMPDIR=build/.gotmp GOCACHE=build/.gocache GOMODCACHE=build/.modcache GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS
- `node web/e2e/employees-chat.spec.mjs` → `✓ 全部 PASS（28 条断言）`
- 回归：`node web/e2e/employees.spec.mjs` → `✓ 全部 PASS（32 条断言）`
- 回归：`node web/e2e/employees-tokens.spec.mjs` → `✓ 全部 PASS（9 条断言）`

## 3. 备注

- 审批测试的 `waiting_input(approval)` 夹具用 Playwright route 提供（`TaskStore.load()` 会把进程已死的 approval 孤儿归一为 failed）；L2/L3 端点语义由 N9 Go 测试 + 本节点前端行为共同覆盖。
- 会话列表优先读 `/api/tasks`（含 `event_count` / `origin_chat_id`）；无匹配时回落到 `/api/sessions?bot_id=` 兼容夹具/部署。
- 未执行 `git push`，按流程合入需求集成分支 `feature/20261229/2bff5a27`。
