# N21（TK-29）测试报告 · P1-D 员工对话/检查器/轨迹/异常处置/健康诊断/会话管理/对话偏好验收（UC-22～UC-28）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27`（本工作区 HEAD `14709d7`）
> 覆盖 AC（本票 covers_ac 全 29 条）：AC-22.1～AC-22.7、AC-23.1～AC-23.5、AC-24.1～AC-24.3、AC-25.1～AC-25.6、AC-26.1～AC-26.3、AC-27.1～AC-27.3、AC-28.1、AC-28.2
> 依赖：TK-13/14（`e988e95`，N9）、TK-15/16/17（`6193a27`，N10）、TK-18（`25ab5f7`，N11）、TK-20（`ead987b`，N12）、TK-21（`a5f6b52`，N13）、TK-22/23（`efd86de`，N14）、TK-23 授权通道与收敛（`3e4afc4` / `6c97e1e` / `14709d7`）均已合入需求分支；`git merge-base --is-ancestor` 逐项确认后开始功能测。

## 1. 隔离环境与构建

| 项 | 值 |
|---|---|
| 前端构建 | `cd web && npm run build` → exit 0，`[guard-dist] OK assets=41 bytes=965174 sha256=d3a82938be73e63a0915ff281a195193b9504d77662311028672e8e2b99a9c81` |
| Go 构建 | `GOTMPDIR="$PWD/build/.gotmp" GOMODCACHE="$PWD/build/.modcache" GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0，52890112 bytes |
| 隔离实例二进制 | 租约内 `build/pieqi.new.exe` 经 `PIEQI_E2E_BIN` 注入（宿主部署位复制超出本 Attempt 写租约，故不写 `E:/appData/AICache/.pieqi/bin/`）；未覆盖 `:3000` 生产 `pieqi.exe`，实测可执行 |
| 隔离端口与数据目录 | `PIEQI_SERVER_PORT=3200`（`run-sandbox.mjs` 注入）；各 spec 经 `employees-harness.mjs` 用独立 `PIEQI_HOME` / `config.yaml`（`build/.e2e-*`）；不连 `:3000`、不读写 `~/.pieqi` |
| 浏览器通道 | 唯一授权入口 `node web/e2e/run-sandbox.mjs --spec ... --port 3200`，钉版 `chrome-headless-shell.exe`（`PIEQI_E2E_BROWSER` 注入 + SHA-256 校验）；无系统 Chrome / `channel:'chrome'` / `playwright test` |
| Agent / 审批 | 夹具引擎名 `no-such-agent`，不启动真实 agent；不缩短审批超时、不 auto-approve |

### 测试脚本自身修正（授权通道适配与竞态加固，非产品缺陷）

- `web/e2e/employees-chat.spec.mjs`、`employees-abnormal.spec.mjs`、`employees-health.spec.mjs`：裸 `chromium.launch({ channel:'chrome' })` 迁至 `launchE2EBrowser()`（与 N17/N18/N20 一致），断言内容不变。
- `web/e2e/employees-chat.spec.mjs`：AC-22.3 首条 AI 气泡等待「你的自选股共 3 只」落盘内容出现后再读 `textContent`，消除「生成中…」占位气泡与消息加载的偶发竞态；修正后 5/5 spec 全绿。

## 2. 改前红证据（负向对照）

### 2.1 真机 e2e「改前」二进制对照

宿主既有旧二进制 `PIEQI_E2E_BIN=E:/appData/AICache/.pieqi/bin/pieqi.exe`（51893760 bytes，无 P1-D 入口/检查器/健康/异常/会话管理）跑同一授权通道与同批 5 个 spec：

- `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --spec web/e2e/employees-context.spec.mjs --spec web/e2e/employees-abnormal.spec.mjs --spec web/e2e/employees-health.spec.mjs --spec web/e2e/employees-sessions.spec.mjs --port 3200` → exit 1，`沙箱侧 e2e 通道完成：0/5 通过`：
  - `[context] [AC-23.1] FAIL context API 聚合 layers= mcp= sandbox=undefined channelBound=undefined files=undefined activity=undefined`；`[AC-2.2] FAIL 预览与注入逐字一致 conv-a len=undefined/undefined`
  - `[abnormal] [AC-25.6] FAIL MCP 夹具创建 status=404`；`[health] [AC-26.1] FAIL 健康 API checks= live=undefined`；`[employees-sessions] 环境/启动失败: Cannot read properties of undefined (reading 'length')`
- 切到本票新构建二进制后同样命令 → exit 0，`5/5 通过`（126/126 断言 PASS），证明 FAIL 由 P1-D 实现缺失造成。

### 2.2 Go 单测单点注入（`build/.pre-red/n29-negative-control.py`）

每轮备份源文件字节，注入一处缺陷跑对应定向用例，按字节还原并核对 SHA-256；6/6 注入后 FAIL、还原后 PASS，证明断言非恒绿。

| 对应 AC | 注入缺陷 | 注入后 | 还原后 |
|---|---|---|---|
| AC-22.2 / AC-22.5 | `bot_flow.go` `if cd.Risk == model.RiskL3 {` → `if false && ...` | `go test ./internal/core -run '^TestBotWebChat$|^TestBotFlowApproval$' -count=1` → exit 1，`--- FAIL: TestBotFlowApproval` | exit 0 |
| AC-23.1 | `bots_trajectory.go` `"mcp_bindings": mcpBindings` → `nil` | `go test ./internal/api -run '^TestBotContext$' -count=1` → exit 1，`--- FAIL: TestBotContext` | exit 0 |
| AC-24.1 | `bot_trajectory.go` `"耗时=%s"` → `"X=%s"` | `go test ./internal/core -run '^TestBotTrajectory$' -count=1` → exit 1，`--- FAIL: TestBotTrajectory` | exit 0 |
| AC-25.1 | `agent_runtime.go` `DefaultStalledThreshold = 30 * time.Minute` → `300 * time.Minute` | `go test ./internal/core -run '^TestAgentRuntime$' -count=1` → exit 1，`--- FAIL: TestAgentRuntime` | exit 0 |
| AC-26.1 | `bots_health.go` `healthActionOf("去配置", "/employees")` → `"/none"` | `go test ./internal/api -run '^TestBotHealth$' -count=1` → exit 1，`--- FAIL: TestBotHealth` | exit 0 |
| AC-27.1 | `sessions.go` `"no_debug_isolation": true` → `false` | `go test ./internal/api -run '^TestSessions$' -count=1` → exit 1，`--- FAIL: TestSessions` | exit 0 |

## 3. 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-22.1 | PASS | `PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --port 3200` -> exit 0; `28/28 PASS`; 会话日期分组=`今天/昨天/近 7 天`、置顶分组含`置顶`、列表含标题/消息数/时间/新建会话；对话头=`对话 · 小派 / 就绪 / 沙箱 / 会话 conv-today · owner web:admin`，模型切换/上下文/轨迹入口齐备；390 无横向溢出 `{"doc":0,"body":0}`，JS-0 |
| AC-22.2 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api -run '^(TestBotWebChat|TestBotDebugTask)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.536s`, `ok pieqi/internal/api 0.913s`; `OriginChannel=web`、`OriginIdentity=admin`、Conversation/Topic/Turn 续接且 `Turn.TaskID` 回填、无 debug 标记；e2e chat `[AC-22.4] PASS 新任务来源 origin=web/e2e-chat`，旧 `/api/bots/:id/debug` 410 `debug_deprecated`；改前红 L3 拦截注入 -> exit 1 |
| AC-22.3 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --port 3200` -> exit 0; `[AC-22.3] PASS` 9 条：思考默认折叠「已深度思考（用时 0.3s）」可展开、工具卡 `query_holdings` 参数/结果摘要与耗时 0.7s、详情弹窗完整载荷 `{"account":"self"}` / 红利ETF等、复制反馈`已复制`、状态徽标`完成`、阶段提示`生成中 · 已用时 6s`、刷新后已落盘消息仍在 |
| AC-22.4 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --port 3200` -> exit 0; `[AC-22.4] PASS` 6 条：空消息拦截且任务数不变、字符计数`2 / 2000`、Shift+Enter 换行不发送、Enter 发送+模型切换 `status=201 model=model-b`、建议芯片写入 PERSONAL（files 0->1，反馈`已写入员工记忆（PERSONAL）`） |
| AC-22.5 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/core -run '^TestBotFlowApproval$' -count=1` -> exit 0; L2 允许/拒绝幂等（拒绝后重复 approve 不报 no pending、不二次驱动 adapter）、L3 `pwa_required` + action 指向 `/tasks/<id>`、choice 同样须 PWA；改前红 `if false && cd.Risk == model.RiskL3` -> exit 1；e2e chat `[AC-22.7]` 同步覆盖内嵌卡与错误卡 |
| AC-22.6 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/api -run '^(TestBotWebChat|TestBotDebugTask)$' -count=1` -> exit 0; 可操作错误卡 `409 not_configured` + `action.route` 含 botID 且不建任务、空消息 `400 empty_message`、旧 debug 入口 `410 debug_deprecated`、内嵌决策错误卡 `404 not_found` / 非法动作 `400` |
| AC-22.7 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --port 3200` -> exit 0; `[AC-22.7] PASS` 3 条：内嵌 L2 审批卡（任务 #t-chat-a、允许一次/拒绝）、允许一次提交 `{"task_id":"t-chat-approval","decision_id":"dec-l2","choice":"approve"}`、`已允许一次：已批准任务`；L3 提示与错误卡 `L3 破坏性操作必须在 PWA 人工审批，Web 对话不可豁免` + `打开 PWA 人工审批` |
| AC-23.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs --port 3200` -> exit 0; `24/24 PASS`; context API `layers=L1/L3/CTX/MCP/MEM/MEM`、`mcp=ctx-mcp`、`sandbox=true`、`channelBound=true`、`files=4`、`activity=2`；抽屉绑定 `e2e-ctx/conv-a/web:admin`，注入 prompt 全块 6 个、生效工具/MCP 只读工具、沙箱/渠道/记忆清单/最近活动齐备，只读不改任务数=2；改前红 `mcp_bindings=nil` -> exit 1 |
| AC-23.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs --port 3200` -> exit 0; `[AC-2.2] PASS` 8 条：`预览与注入逐字一致 conv-a len=794/794`，同员工两会话 CTX 不串台 `A!=B -> B=会话：conv-b`，切换会话后预览仍逐字一致 `794/794` 且请求携带 `conv-b + owner`；`go test ./internal/api -run '^TestBotContext$' -count=1` -> exit 0 作用域隔离断言全绿 |
| AC-23.3 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/api -run '^(TestBotMemoryAPI|TestBotMemoryImportZipRoundTrip)$' -count=1` -> exit 0; `ok pieqi/internal/api 0.913s`; `TestBotMemoryImportZipRoundTrip` 导出→preview 全 skip、apply 一致，章节编辑无匹配/多匹配拒绝写入（N18 `report-test-memory.md` 已留 21/21 真机断言证据）；上下文检查器只读并给去记忆 tab 入口（见 AC-23.4） |
| AC-23.4 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs --port 3200` -> exit 0; `[AC-23.4] PASS 检查器「去记忆 tab」跳到记忆页且抽屉关闭`；`[AC-23.1] PASS 记忆文件清单= 记忆文件（4） 去记忆 tab SOUL.md（TEAM · 18 字）...` |
| AC-23.5 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs --port 3200` -> exit 0; `[AC-23.5] PASS 轨迹 5 段每段耗时 UI=耗时 1.0s / 耗时 1.0s / 耗时 0.5s / 耗时 0.5s / 耗时 7.0s API=耗时 1.0s / 耗时 1.0s / 耗时 0.5s / 耗时 0.5s / 耗时 7.0s`；`[AC-23.5] PASS 轨迹 UI 提供纯文本下载入口`；1366 无横向溢出、JS-0 |
| AC-24.1 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api -run '^TestBotTrajectory$' -count=1` -> exit 0; `ok pieqi/internal/core 0.536s`, `ok pieqi/internal/api 0.913s`; 顺序段含用户消息/思考/工具调用/观察/最终回答、`superseded` 旧 Attempt 叙述保留并标记（3 段）、每段 `耗时=`；导出只读不改任务状态；越权 403；改前红 `"耗时=%s"`→`"X=%s"` -> exit 1 |
| AC-24.2 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api -run '^TestBotTrajectory$' -count=1` -> exit 0; 长会话分页 `format=json` 返回 `Total/Segments/HasMore/NextOffset` 与 `X-Trajectory-*` 响应头、`stream=1` 逐段 Flush；e2e `[AC-23.5]` 轨迹 5 段耗时 UI 与 API 逐项一致 |
| AC-24.3 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/api -run '^TestBotTrajectory$' -count=1` -> exit 0; 跨员工任务/会话与外网访问 403、单任务导出不泄漏 superseded 任务内容、导出只读不触发新执行 |
| AC-25.1 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/core -run '^TestAgentRuntime$' -count=1` -> exit 0（6/6 子用例 PASS：stalled >30min 判卡死、阈值可配置、工具挂起、审批超时未决、孤儿无活跃 adapter/轮次、正常 running 排除与软停禁用态）；`go test ./internal/api -run '^TestAbnormalTasks$' -count=1` -> exit 0，非管理员 403；改前红 `DefaultStalledThreshold=300min` -> exit 1 |
| AC-25.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-abnormal.spec.mjs --port 3200` -> exit 0; `[AC-25.2] PASS` 8 条：无异常时区块不出现（无 0 项空盒子）、有异常时`异常任务（卡死 / 孤儿） 2 项待处置`、只列卡死/孤儿（行数=2）、行内软停/强停/回收入口、保留「待审批」「本周概览」、侧栏不挂告警/不新建独立实时页、1366 无横向溢出/JS-0 |
| AC-25.3 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/api -run '^TestAbnormalTasks$' -count=1` -> exit 0; 软停（`soft_stop_requested`/`disabled=true`，任务仍 running）、强停（`cancelled` 并移除）、回收（孤儿 `failed` + `FinishedAt` 并清理会话）、批量处置默认卡死→软停/孤儿→回收且返回剩余列表与任务库一致 |
| AC-25.4 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/core -run '^TestAgentRuntime$' -count=1` + `go test ./internal/api -run '^TestAbnormalTasks$' -count=1` -> exit 0; 默认阈值 30min，`stalled_minutes` / `tool_hung_minutes` / `approval_timeout_minutes` 可配置（5min 卡死 / 1h 正常），非法值 400；`X-Pieqi-Role: member` 与外网非管理员 403 |
| AC-25.5 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-abnormal.spec.mjs --port 3200` -> exit 0; `[AC-25.5] PASS` 7 条：批量处置影响清单 `将处置 2 项异常，影响清单如下：卡死默认软停（不直接强停），孤儿回收`、`卡死 t-101：请求软停（不直接强停）`、`孤儿 t-102：回收`；统一 `confirm-dialog`（`cfm-ok`/`cfm-cancel`），取消不发写请求（POST=0）且状态不变 running/running，确认携带 `ids=t-101/t-102` |
| AC-25.6 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-abnormal.spec.mjs --port 3200` -> exit 0; `[AC-25.6] PASS` 13 条：批量确认后卡死保留「已请求软停」禁用态 `disabled=true/true`、孤儿移除；强停/回收/删除 MCP 四类危险操作均走确认弹层，取消不改状态且 POST=0，确认后状态与条目/绑定一致（`mcp=none`） |
| AC-26.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-health.spec.mjs --port 3200` -> exit 0; `16/16 PASS`; 健康 API `checks=bot_config/mcp/channel/sandbox_doctor live=true`，4 项均含 status/message/action；打开抽屉触发实时请求 `calls=1`、刷新 `calls=2` 并实时更新 `channel=error/渠道：长连接断线 · token expired/去修复`；action 跳修复入口并关闭抽屉；改前红 `healthActionOf("/none")` -> exit 1 |
| AC-26.2 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/api -run '^(TestBotHealth|TestBotModelTest)$' -count=1` -> exit 0; 4 类检查项 `bot_config` / `mcp` / `channel` / `sandbox_doctor` 均含 `{status,message,action}`，`live=true`；MCP 失败/渠道断线/沙箱 doctor 不健康→`error` + 可读 message，配置不完整→`error` 且 action.route=`/employees` |
| AC-26.3 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-health.spec.mjs --port 3200` -> exit 0; `[AC-26.3] PASS` 4 条：模型测试成功`模型可用（延迟 37ms）`、失败`模型测试失败：模型不可用：model-missing（延迟 5ms）`；渠道测试成功`渠道可用（长连接正常，延迟 12ms）`、失败`渠道测试失败：未绑定渠道（延迟 1ms）` |
| AC-27.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-sessions.spec.mjs --port 3200` -> exit 0; `29/29 PASS`; `[AC-27.1]` 服务端分页 `total=22 page=1/3 size=10 hasMore=true`、统计 `web=13 feishu=9 noDebugIsolation=true statsNotIsolated=true`、来源徽标`Web 对话/飞书`、旧 debug 归一 Web 对话、按员工/渠道/来源筛选与标题/ID 搜索；改前红 `no_debug_isolation=false` -> exit 1 |
| AC-27.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-sessions.spec.mjs --port 3200` -> exit 0; `[AC-27.2] PASS` 15 条：`/tasks` 入口、真实服务端分页 query `?page=1&page_size=10` 与上下页、筛选 query 携带 `bot_id`/`channel`、标题与 ID 搜索 `q=s-b-lark-01`、行内改模型 `PATCH {"model":"model-b"}` 落盘并刷新回显、390 无横向溢出/JS-0 |
| AC-27.3 | PASS | `GOMODCACHE="$PWD/build/.modcache" go test ./internal/api -run '^TestSessions$' -count=1` -> exit 0; `PATCH /api/sessions/:id` 原地改 `Task.Model` 落盘，不存在 404、缺字段 400；旧 `debug` 来源归一 `web`，`no_debug_source=true` / `stats_not_isolated=true`，Web 与飞书同口径计入 `stats.web_count` / `stats.feishu_count` |
| AC-28.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --port 3200` -> exit 0; `[AC-28.1] PASS` 3 条：`chat-prefs` 显示思考/显示全部轮次默认开、关闭显示思考持久化 `storedPref=false`、仅影响渲染 `thinking=0 body=true` 而落库仍有思考 `true` |
| AC-28.2 | PASS | `docs/notes/employee-debug-faq.md` 静态核验 -> exit 0; 71 行，§2「日志开启方式」（`server.mode=debug`、`PIEQI_SERVER_MODE`、`<数据根>/logs/pieqi-YYYY-MM-DD.log`、设置页与 `GET /api/diagnostics/export` 导出最近 7 天日志 zip）+ §3 症状/可能原因/排查入口表 16 行，含 Web 对话入口 `/employees` → 「对话」tab 及检查器/健康抽屉/仪表盘告警/`/tasks` 会话管理入口 |

## 4. 真机 e2e 与回归汇总

- 授权通道一次跑完：`PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-chat.spec.mjs --spec web/e2e/employees-context.spec.mjs --spec web/e2e/employees-abnormal.spec.mjs --spec web/e2e/employees-health.spec.mjs --spec web/e2e/employees-sessions.spec.mjs --port 3200 --out build/.e2e-n29-evidence.md` → **exit 0，`沙箱侧 e2e 通道完成：5/5 通过`**（`28 + 24 + 29 + 16 + 29 = 126` 条断言全 PASS，各 spec JS 异常/控制台错误 0、无横向溢出）。
- 定向 Go 套件：`GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api -run '^(TestBotWebChat|TestBotFlowApproval|TestBotContext|TestBotTrajectory|TestAgentRuntime|TestAbnormalTasks|TestBotHealth|TestBotModelTest|TestSessions|TestBotMemoryAPI|TestBotMemoryImportZipRoundTrip|TestBotMemorySectionEdit|TestBotPromptScope|TestBotPromptPreview|TestBotDebugTask)$' -count=1` → **exit 0**，`ok pieqi/internal/core 0.536s`、`ok pieqi/internal/api 0.913s`（15 个用例全 PASS）。
- 全量回归：`GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api -count=1` → exit 1，`internal/core` 14 条、`internal/api` 1 条沙箱宿主环境敏感失败（`acl_apply_failed: Access is denied`、`CreateRestrictedToken: The parameter is incorrect`、`gitconfig should exist as empty file`、`TempDir RemoveAll cleanup: ... being used by another process` 等），与 UC-22～UC-28 无关；本票未改动任何 Go 产品代码（单点注入已按字节还原，`git diff --exit-code` 为 0），非新失败；结论以工单指定定向用例与隔离真机 e2e 为准。

## 5. 总评

总评：PASS
