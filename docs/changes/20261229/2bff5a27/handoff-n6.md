# N6（TK-09）交接 · P1-B MCP 前端：设置页 4 tab + MCP 注册表区块 + 员工 MCP 绑定分组

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N6（frontend）
> 覆盖 AC：AC-18.1、AC-18.2、AC-18.3、AC-18.4

## 1. 实现结论

- **设置页按功能分 4 tab（T-B8）**（`web/src/pages/SettingsPage.vue`）
  - 审批与自动化 / 流程包 / 连接与账号 / 外观与对话 四个 tab（`role="tab"`、`aria-selected`、`data-testid="settings-tab-<key>"`）。
  - 原 5 组全保留 + 「MCP 服务」「对话偏好」= 7 组：审批与自动化（auto）/ 流程包（flow）/ 连接与账号 + MCP 服务（conn）/ 对话偏好 + 外观与偏好 + 数据与关于（pref）。
- **MCP 服务注册表区块（CRUD / 启停 / 测试连接 / 删除二次确认）**（`web/src/features/employees/McpRegistrySection.vue`）
  - 新增 `McpRegistrySection`：列表 `mcp-server-row`、新增 `mcp-add`、编辑 `mcp-edit`、启停开关 `mcp-toggle`（`PATCH enabled`）、测试连接 `mcp-test` + 可读错误 `mcp-test-result`、删除走统一 `confirm-dialog`（`cfm-cancel` 不删 / `cfm-ok` 删除并解除员工绑定）。
  - 新增/编辑表单 `mcp-form`：name / transport（stdio·http·sse）/ command·args 或 url / env（每行 `KEY=VALUE`，secret 占位 `******` 保留旧真实值）/ enabled / readonly_tools；保存成功 reload 回显。
  - `web/src/features/settings/components/McpServerList.vue` 改为兼容包装并复用 `McpRegistrySection`。
- **员工配置「工具（MCP）」分组（T-C1）**（`web/src/features/employees/EmployeeConfig.vue`）
  - `mcp-bindings` 勾选绑定/解绑只改草稿，保存随 `exec_config.mcp_servers` 落盘，取消回滚（`emp-config-cancel`），刷新回显。
  - 只读白名单只读展示（`mcp-readonly-tools` / `mcp-readonly-tool`，checkbox checked + disabled）；写工具 `mcp-write-tools` / `mcp-write-tool`，checkbox 未勾选且 disabled（不可勾为只读，默认 L2）。
  - 无 MCP server 展示空态 `mcp-empty`（含设置 → MCP 服务引导），无报错。
  - 超长提示词 / 非法路径（空路径）拒绝且不落盘。
- **前端 API / 类型**（`web/src/services/api/bots.ts`、`web/src/types/api.ts`）
  - 新增 `createMcpServer` / `updateMcpServer`；`McpServerDto` 补 `env/tools/created_at/updated_at`，新增 `McpToolDto` / `McpServerInput`。
- **e2e**（`web/e2e/employees-mcp.spec.mjs`）
  - 隔离端口 3216 + 独立 `PIEQI_HOME` 跑真实 `build/pieqi.new.exe`，覆盖 AC-18.1～18.4。
  - 既有 e2e 适配 4 tab（`employees.spec.mjs` / `employees-chat.spec.mjs` / `employees-abnormal.spec.mjs` 点击对应 tab）、统一 `mcp-bind` 选择器（`employees-config.spec.mjs`）、统一 `launchE2EBrowser()`（abnormal / chat）。

## 2. 自检证据

- `cd web && npm run typecheck` → PASS
- `cd web && npm run test` → 77 files / 633 tests PASS
- `cd web && npm run build` → PASS（`guard-dist` OK）
- `GOTMPDIR=build/.gotmp GOMODCACHE=build/.modcache GOCACHE=build/.gocache go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS
- 沙箱通道 e2e（`node web/e2e/run-sandbox.mjs --spec <spec> --bin build/pieqi.new.exe`）：
  - `web/e2e/employees-mcp.spec.mjs`（:3216）→ ✓ 全部 PASS（24 条断言）
  - 回归 `web/e2e/employees-config.spec.mjs` → ✓ 全部 PASS（24 条断言）
  - 回归 `web/e2e/employees-abnormal.spec.mjs` → ✓ 全部 PASS（29 条断言）
  - 回归 `web/e2e/employees.spec.mjs` → ✓ 全部 PASS（32 条断言）
  - 回归 `web/e2e/employees-chat.spec.mjs` → ✓ 全部 PASS（28 条断言）

## 3. 备注

- 未改后端；MCP CRUD 复用 N5 已交付 `/api/mcp-servers` 路由。
- 测试产物/缓存位于 `build/.e2e-*`、`build/.npm-cache`、`build/.modcache`、`build/.gocache`、`build/.gotmp`（均被 `.gitignore` 忽略，未入库）。
- 未 `git push`；按流程合入需求集成分支 `feature/20261229/2bff5a27`。
