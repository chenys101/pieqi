# N8（TK-12）交接 · P1-C 前端：配置草稿原子性、角色模板、渠道健康与最近活动

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N8（frontend）
> 覆盖 AC：AC-4.1、AC-4.2、AC-4.4（超长/非法拒绝）、AC-20.1、AC-20.2、AC-21.2、AC-21.3

## 1. 实现结论

- **配置草稿原子性**（`web/src/features/employees/EmployeeConfig.vue`）
  - 本地 `draft` 与已保存快照 `saved` 分离，所有改动只写草稿；未保存态由二者深比较派生并显示提示；未保存前不调用写接口、不落盘。
  - 底部新增「取消」`emp-config-cancel`：把沙箱 / 白名单 / 提示词 / 模板 / MCP 绑定全部回滚为已保存配置，并 toast「已还原为已保存配置」；`emp-config-draft` 带 `data-dirty`。
  - 「保存配置」`emp-save` 仅在客户端校验通过（提示词 `>2000` 字拒绝、引擎已配但路径为空拒绝）后 PATCH；成功用服务端返回重建快照并刷新回显；保存失败只提示不落盘。另保留停用/启用。
  - 草稿覆盖 MCP 绑定（`mcp-bindings` / `mcp-empty`）：绑定/解绑只改草稿，保存随 `exec_config.mcp_servers` 落盘，取消回滚；无 MCP 服务时展示空态。
- **角色模板选择器**（`EmployeeConfig.vue`、`EmployeeList.vue`、`EmployeesPage.vue`、`services/api/bots.ts`）
  - 从 `GET /api/bots/role-templates` 拉取 3 模板（数据问答 / 代码审查 / 需求助手）；配置页选择器 `role-template` 显示 3 模板，按提示词草稿与模板全文匹配回显，手改后自动归为自定义。
  - 覆盖当前非空提示词前统一走 `confirm-dialog`（`cfm-ok` / `cfm-cancel`，非原生 confirm）；取消覆盖提示词与选择器均不变；确认只改草稿，保存后才落 `sys_prompt`。
  - 取消配置回滚模板选择与提示词；刷新后按已保存提示词回显模板 id。
  - 新建员工弹层角色模板改用后端模板 id 创建（`POST /api/bots` 带 `role_template`），落到 `SysPrompt` 后可继续编辑。
- **渠道健康卡与最近活动**（`EmployeeConfig.vue`、`services/api/bots.ts`、`types/api.ts`）
  - `emp-health`：展示渠道状态（在线 / 连接中 / 断线 / 未绑定渠道 / 未接入运行态）、模式（长连接 / webhook）、重连窗口与窗口内重连次数；断线显式文案；无渠道显示未绑定。
  - `emp-activity`：展示成功率、近 N 条窗口、成功/总数、来源徽标（Web 对话 / 飞书及来源计数）与明确「Web 对话与飞书同口径计入统计，无 debug 隔离。」；数据来自 `GET /api/bots/:id/activity` 与 `channel-health`。
  - `BotExecConfigDto` 增 `mcp_servers?`；`bots.ts` 增 `listBotRoleTemplates` / `getBotActivity` / `getBotChannelHealth` / `listMcpServers`，`createBot` 支持 `roleTemplate`。

## 2. 新增/修改文件

- `web/src/features/employees/EmployeeConfig.vue`
- `web/src/features/employees/EmployeeList.vue`
- `web/src/pages/EmployeesPage.vue`
- `web/src/services/api/bots.ts`
- `web/src/types/api.ts`
- `web/e2e/employees-config.spec.mjs`
- `web/e2e/employees-role-template.spec.mjs`
- `web/e2e/employees-activity.spec.mjs`
- `web/e2e/lib/employees-harness.mjs`（三份隔离 e2e 共用启动/种子夹具）

## 3. 自检证据

- 构建：`cd web && npm run build` → PASS（含 `vue-tsc -b`）；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS。
- 隔离 e2e（独立 `PIEQI_HOME` / 端口，真实 `build/pieqi.new.exe`）：
  - `node web/e2e/employees-config.spec.mjs`（:3210）→ ✓ 全部 PASS（24 条断言）：草稿不落盘、取消回滚 + toast、超长/非法拒绝、保存落盘与刷新回显、MCP 绑定草稿。
  - `node web/e2e/employees-role-template.spec.mjs`（:3211）→ ✓ 全部 PASS（23 条断言）：3 模板下发、覆盖确认弹层取消/确认、取消配置回滚、保存回显、新建员工模板落到 SysPrompt、未知模板 400 不落盘。
  - `node web/e2e/employees-activity.spec.mjs`（:3212）→ ✓ 全部 PASS（11 条断言）：成功率 80%、来源徽标 Web 对话/飞书/debug、无 debug 隔离标注、重连窗口、断线显式状态、无渠道未绑定。
- 回归：`node web/e2e/employees.spec.mjs` → ✓ 32 条 PASS；`node web/e2e/employees-tokens.spec.mjs` → ✓ 9 条 PASS。
- 前端单测：`cd web && npm run test` → 72 files / 616 tests PASS。
- Go 单测：`go test ./internal/api -run 'TestBotPromptLengthCap|TestBotRoleTemplatesAPI|TestBotActivityAPI|TestBotChannelHealthAPI|TestBotExecConfigRejectInvalidProjectPath|TestBotPromptEchoGate' -count=1` → PASS（超长提示词与非法路径 400 且不落盘、模板/活动/健康 API）。

## 4. 备注

- 需求规划稿当前可检索到的同名 AC 为 AC-4.1/4.2/4.4、AC-20.1/20.2、AC-21.1/21.2；工单列出的 AC-4.3/20.3/20.4/21.3 在规划稿中无同名条目，本节点按工单标题实现并覆盖配置草稿原子性（含 MCP）、角色模板选择器、渠道健康与最近活动。
- 隔离 e2e 不连 `:3000`、不读写 `~/.pieqi`、不起真实 agent（夹具引擎名不存在）。
- 测试期 Go 模块/构建缓存落在工作区 `build/.modcache`、`build/.gocache`、`build/.gotmp`（已在 `.gitignore` 下，未入库）。
