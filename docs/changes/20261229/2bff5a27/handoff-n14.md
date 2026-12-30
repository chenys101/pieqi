# N14（TK-22）交接 · P1-D 前端健康抽屉与 `/tasks` 会话管理改造

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N14（frontend）
> 覆盖 AC：AC-26.1、AC-26.3、AC-27.1、AC-27.2、AC-6.2（工单口径 AC-26.3 / AC-27.2）

## 1. 实现结论

- **健康抽屉**（`web/src/features/employees/EmployeeHealthDrawer.vue`、`web/src/pages/EmployeesPage.vue`）
  - 员工详情头部新增「健康」入口 `emp-health-open`；抽屉根 `data-testid="emp-health"`，打开 / 点「刷新」`health-refresh` 时实时请求 `GET /api/bots/:id/health`（每次打开与刷新都重新请求，显示刷新计数）。
  - 聚合检查项渲染 `health-check`（带 `data-check-id` / `data-status`）：每项展示 status（`healthy` / `warning` / `error`）+ message + 可选 `action{label,route}` 按钮（`health-check-action`，点击跳修复路由并关闭抽屉）。
  - 单项测试：`health-test-model` 调 `POST /api/bots/:id/test-model`，`health-test-channel` 调 `POST /api/bots/:id/test-channel`；结果展示延迟（ms）与可读失败原因。
  - 配置页原「渠道健康」卡 `data-testid` 改为 `emp-channel-health`，避免与健康抽屉 `emp-health` 选择器冲突；`employees-activity.spec.mjs` 同步更新。
- **前端 API / 类型**（`web/src/services/api/bots.ts`、`web/src/services/api/sessions.ts`、`web/src/types/api.ts`）
  - 新增 `getBotHealth` / `testBotModel` / `testBotChannel`；新增 `listSessions`（`bot_id` / `channel` / `source` / `q` / `page` / `page_size`）与 `patchSessionModel`（`PATCH /api/sessions/:id`）；补齐健康诊断、单项测试、会话管理 DTO。
- **`/tasks` 会话管理改造**（`web/src/pages/TasksPage.vue`）
  - 入口保持 `/tasks`（不新建 `/sessions` 列表页）：按员工 `session-filter-bot` / 渠道 `session-filter-channel` / 来源 `session-filter-source` 筛选；标题 / ID 搜索 `session-search`（防抖后走服务端 `q`）；服务端分页 `session-page-prev` / `session-page-next` / `session-page-info`（`page_size=10`，请求真实携带 page/page_size）。
  - 每行 `session-row`（含 `data-session-id` / `data-bot-id` / `data-channel` / `data-source` / `data-source-badge` / `data-model`）：来源徽标 `session-source-badge` 区分「Web 对话 / 飞书」；`session-model` 原地改默认模型，调 `PATCH /api/sessions/:id` 落盘并更新行；`session-open`（RouterLink）跳 `/sessions/:id`。
  - 统计与口径提示：展示 `共 N 条 · Web 对话 X · 飞书 Y`、来源徽标与「Web 对话与飞书同口径计入统计，无 debug 来源、无统计隔离。」；旧 debug 来源在 UI 归一为 Web 对话。
- **测试**
  - 组件单测：`web/src/pages/TasksPage.spec.ts`（服务端分页参数 / 筛选 / 搜索 / 改模型 PATCH）、`web/src/features/employees/EmployeeHealthDrawer.spec.ts`（实时请求与刷新 / status-message-action / 单项测试）。
  - 真机 e2e 脚本（待宿主侧通道执行）：
    - `web/e2e/employees-health.spec.mjs`（隔离端口 3216，真实 `build/pieqi.new.exe`）：真实健康 API 4 项结构；打开 / 刷新实时请求与结果更新；每项 status/message/action（无可选 action 不渲染按钮）；模型 / 渠道单项测试成功延迟与失败可读；action 跳转修复入口；无横向溢出、JS-0。
    - `web/e2e/employees-sessions.spec.mjs`（隔离端口 3217）：`/tasks` 入口、来源徽标与同口径统计、无 debug 来源；服务端分页（22 条 / 3 页）、按员工 / 渠道 / 来源筛选、标题 / ID 搜索；原地改模型 PATCH 落盘与刷新回显；跳会话页 `/sessions/:id`；无横向溢出、JS-0。
  - `web/e2e/lib/employees-harness.mjs`：`seedTasks` 支持写入 `model` 与 `origin_chat_id`（向后兼容）。

## 2. 自检证据

- `cd web && npm run typecheck` → PASS（含 `tsconfig.e2e.json`）。
- `cd web && npm run test` → 77 files / 633 tests PASS（含新增 `TasksPage.spec.ts` 2 tests、`EmployeeHealthDrawer.spec.ts` 2 tests）。
- `cd web && npm run build` → PASS（`guard-dist` OK assets=41）。
- `GOTMPDIR=build/.gotmp GOMODCACHE=build/.modcache GOCACHE=build/.gocache GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS。
- `GOTMPDIR=build/.gotmp GOMODCACHE=build/.modcache GOCACHE=build/.gocache go test ./internal/api -run 'TestSessions|TestBotHealth|TestBotModelTest' -count=1` → PASS（本节点未改后端代码，仅回归相关 API 套件）。

## 3. 待宿主侧补证

- 按沙箱规则（禁止启动系统 Chrome / 浏览器 e2e），本节点未在沙箱内运行浏览器 e2e；请宿主侧通道执行：
  - `node web/e2e/run-host.mjs --spec web/e2e/employees-health.spec.mjs --out docs/changes/20261229/2bff5a27/e2e-health.md`
  - `node web/e2e/run-host.mjs --spec web/e2e/employees-sessions.spec.mjs --out docs/changes/20261229/2bff5a27/e2e-sessions.md`
- 回归建议：`node web/e2e/employees-activity.spec.mjs`（配置页渠道健康卡选择器已改为 `emp-channel-health`）。

## 4. 备注

- 测试期 `web/node_modules`、`build/.npm-cache`、`build/.modcache`、`build/.gocache`、`build/.gotmp` 均在工作区且被忽略，未入库。
- 未改后端代码；`git push` 未执行，按流程合入需求集成分支 `feature/20261229/2bff5a27`。
