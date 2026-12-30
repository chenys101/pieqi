# N13（TK-21）交接 · P1-D 前端仪表盘异常告警区块与确认流程

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N13（frontend）
> 覆盖 AC：AC-25.2、AC-25.5、AC-25.6（需求规划稿中对应 M2 / AC-4.3 / AC-5.1～5.3 口径；AC-25.5/25.6 按工单标题落地）

## 1. 实现结论

- **仪表盘异常告警区块**（`web/src/features/dashboard/components/AbnormalBlock.vue`、`abnormal.ts`、`DashboardPage.vue`）
  - 区块 `emp-abnormal-block` / 行 `emp-abnormal-item`：**有异常才出现、无异常隐藏**（不留 0 项空盒子）；只渲染卡死 / 孤儿（正常 running 或其他 kind 被过滤）。
  - 保留原有「待审批」「本周概览」区块；不新建独立实时页、不加运行中区块、侧栏不挂告警。
  - 行内处置：卡死行提供软停 / 强停，孤儿行提供回收；已请求软停条目保留并显示「已请求软停」禁用态（按钮 disabled）。
  - 顶部「批量处置…」`batch-dispose`：先弹 `confirm-dialog` 列出影响清单（默认软停 / 不直接强停 / 孤儿回收，逐项含 `卡死 <id>：请求软停（不直接强停）`、`孤儿 <id>：回收（清理无活跃轮次任务）`），`cfm-ok` / `cfm-cancel`：取消不发写请求且列表/状态不变；确认后调用 `POST /api/abnormal-tasks/batch-dispose` 并以真实列表刷新（卡死保留「已请求软停」禁用态、孤儿移除）。
  - 四类危险操作统一确认 + 取消分支：强停（`hard-stop`）、回收（`recycle`）、批量处置（`batch-dispose`）、删除 MCP（`mcp-delete`）；行内软停同样走确认弹层。
  - 纯逻辑（过滤 / 状态文案 / 禁用态 / 影响清单）收敛在 `abnormal.ts`，单测 `abnormal.spec.ts`。
- **异常任务 API service**（`web/src/services/api/abnormal.ts`、`web/src/types/api.ts`）
  - `listAbnormalTasks` / `softStopAbnormalTask` / `hardStopAbnormalTask` / `recycleAbnormalTask` / `batchDisposeAbnormalTasks`，消费 N10 已交付 `/api/abnormal-tasks` 路由。
- **设置页 MCP 服务删除确认**（`web/src/features/settings/components/McpServerList.vue`、`SettingsPage.vue`、`services/api/bots.ts`）
  - 设置页新增「MCP 服务」分组：展示注册表、单项测试连接、删除走统一 `confirm-dialog`（`cfm-ok` / `cfm-cancel`）；取消不删除，确认后 `DELETE /api/mcp-servers/:id` 删除并解除员工绑定（真实后端验证）。
- **真机 e2e**（`web/e2e/employees-abnormal.spec.mjs`，隔离端口 3213 + 独立 `PIEQI_HOME` + 真实 `build/pieqi.new.exe`）
  - 无异常隐藏 / 有异常出现、只列卡死/孤儿、保留待审批与本周概览、侧栏无告警入口；批量处置影响清单 + 取消不变 + 确认后卡死软停禁用态/孤儿回收；行内软停取消/确认；强停取消/确认；回收取消/确认；删除 MCP 取消不删/确认删除并解绑；无横向溢出、无 JS/控制台错误。
  - 说明：真实后端启动时 `TaskStore.load()` 会把 DB 中的 `running` 任务归一为 `failed`，无法用 DB 种子构造运行态异常列表；因此 e2e 对 `/api/abnormal-tasks` 使用**状态化 route 夹具**驱动 UI 流程，后端判定与状态一致性由 N10 Go 测试覆盖；MCP 删除与解绑走真实后端。

## 2. 自检证据

- `cd web && npm run typecheck` → PASS（含 `tsconfig.e2e.json`）。
- `cd web && npm run test` → 73 files / 622 tests PASS（含新增 `abnormal.spec.ts` 6 tests）。
- `cd web && npm run build` → PASS（`guard-dist` OK）；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS。
- `node web/e2e/employees-abnormal.spec.mjs`（隔离 :3213）→ ✓ 全部 PASS（29 条断言）。
- 回归：`node web/e2e/employees-config.spec.mjs` → ✓ 全部 PASS（24 条断言）。
- `node docs/ui-design/prototype/_verify-employees-p1.mjs` → ✓ 全部通过。

## 3. 备注

- 测试期 `web/node_modules` 与 `build/.modcache` / `build/.gocache` / `build/.gotmp` 均在工作区且已被 `.gitignore` 忽略，未入库。
- 本节点未改后端代码；`git push` 未执行，按流程合入需求集成分支。
