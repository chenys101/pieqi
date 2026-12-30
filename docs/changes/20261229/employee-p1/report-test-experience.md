# N20（TK-28）测试报告 · P1-C 员工体验补齐验收（UC-19～UC-21）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27`（本工作区 HEAD `3e4afc4`）
> 覆盖 AC（本票 covers_ac 全 10 条）：AC-19.1、AC-19.2、AC-19.3、AC-20.1、AC-20.2、AC-20.3、AC-20.4、AC-21.1、AC-21.2、AC-21.3
> 依赖：TK-10（`f81cdc8`）、TK-11（`f81cdc8`）、TK-12（`ea67fde`）均已合入需求分支；N17/TK-25（`3e4afc4`）提供沙箱授权 e2e 通道。

## 1. 隔离环境与构建

依赖全部合入后才开始功能测；先 fast-forward 到需求分支 `3e4afc4`，再按「前端 build → Go build → 隔离运行」顺序执行。

| 项 | 值 |
|---|---|
| 前端构建 | `cd web && npm run build` → PASS，`[guard-dist] OK assets=41 bytes=955660 sha256=8e91eff2b8485f57c8c805b4c1b0b3efd6faf6734d3498c0d79f48eac2dcacae` |
| Go 构建 | `GOTMPDIR=$PWD/build/.gotmp GOMODCACHE=$PWD/build/.modcache GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS，52875264 bytes，含 `role-templates` 等 P1-C 标记 |
| 隔离实例二进制 | 从 `build/pieqi.new.exe` copy 至宿主部署位 `E:/appData/AICache/.pieqi/bin/pieqi-n20.exe`，经 `PIEQI_E2E_BIN` 注入；未覆盖 `:3000` 生产 `pieqi.exe`；不在写根内执行可执行镜像 |
| 隔离端口 | `3200`（`run-sandbox.mjs` 统一注入 `PIEQI_SERVER_PORT`），不连 `:3000` |
| 独立数据目录 | `build/.e2e-employees-role-home`、`build/.e2e-employees-activity-home` 及各自 `config.yaml`；不读写 `~/.pieqi` |
| 浏览器通道 | 唯一授权入口 `node web/e2e/run-sandbox.mjs --spec ...`，钉版 `chrome-headless-shell.exe`（`PIEQI_E2E_BROWSER` 注入 + SHA-256 校验），无系统 Chrome / `channel:'chrome'` |
| Agent / 审批 | 夹具引擎名 `no-such-agent`，不启动真实 agent；不缩短审批超时、不 auto-approve |

### 测试脚本自身修正（沙箱授权通道适配，非产品缺陷）

- `web/e2e/employees-role-template.spec.mjs`、`web/e2e/employees-activity.spec.mjs`：裸 `chromium.launch({ channel:'chrome' })` 迁到 `launchE2EBrowser()`（与 N17 `3e4afc4` 一致）。
- `web/e2e/lib/employees-harness.mjs`：`BIN` 优先取 `PIEQI_BIN` / `PIEQI_E2E_BIN`，宿主通道仍默认 `build/pieqi.new.exe`；消除沙箱写根镜像拒执行问题。

## 2. 改前红证据（负向对照）

### 2.1 Go 单测单点注入（`build/.pre-red/negative-control.sh`）

每轮先备份源文件到 `build/.pre-red/bak/`，注入单点缺陷跑对应定向用例，再逐字节还原并复测；5/5 注入后 FAIL、还原后 PASS，证明断言非恒绿。

| AC | 注入缺陷 | 注入后 | 还原后 |
|---|---|---|---|
| AC-19.1 | `bot_commands.go` `本会话话题：` → `本会话列表：` | `go test ./internal/core -run '^TestBotTopics$' -count=1` → exit 1，`bot_commands_test.go:343: alias 话题 reply = "本会话列表：..."` | exit 0 |
| AC-19.2 | `task_runner.go` `⏳ 排队中：` → `⏳ 等待中：` | `go test ./internal/core -run '^TestBotFlowQueue$' -count=1` → exit 1，`queued receipts = 0, want 1` | exit 0 |
| AC-20.1 | `bot_role_templates.go` `## 人设` → `## 角色` | `go test ./internal/core ./internal/api -run 'TestBotRoleTemplates' -count=1` → exit 1，`--- FAIL: TestBotRoleTemplates` | exit 0 |
| AC-21.1 | `bot_activity.go` `NoDebugIsolation: true` → `false` | `go test ./internal/core ./internal/api -run 'TestBotActivity' -count=1` → exit 1，`debug isolation flags = false / false`（core + api 双 FAIL） | exit 0 |
| AC-21.3 | `bot_activity.go` `Status: ChannelStatusUnbound` → `ChannelStatusUnknown` | `go test ./internal/core ./internal/api -run 'TestBotChannelHealth' -count=1` → exit 1，`unbound health = {... Status:unknown ...}` | exit 0 |

### 2.2 真机 e2e 真实「改前」二进制对照

用宿主既有 P1-C 前二进制 `PIEQI_E2E_BIN=E:/appData/AICache/.pieqi/bin/pieqi.exe`（无 `role-templates` / `channel-health` 标记）跑同一授权通道：

- `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-role-template.spec.mjs --spec web/e2e/employees-activity.spec.mjs --port 3200` → exit 1，`0/2 通过`：
  - `[AC-20.1] FAIL 模板=`；`[AC-20.2] FAIL 未知模板 status=200 不落盘`；`emp-config-draft` timeout 30s。
  - `[AC-21.2] FAIL activity API total=undefined success=undefined rate=undefined badges= noDebugIsolation=undefined`；`[AC-21.3] FAIL unbound health API status=undefined message=undefined`。
- 切到本票新构建二进制后同样命令 → `2/2 通过`（34/34 断言 PASS），证明上述 FAIL 确实由 P1-C 实现缺失造成。

## 3. 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-19.1 | PASS | `go test ./internal/core -run '^TestBotTopics$' -count=1` -> exit 0; `ok pieqi/internal/core 0.968s`, 空态「没有话题」+ `taskCount=0`, 2 话题含 `#id/active/closed`, 中文别名「话题」回复「本会话话题：」且建任务数不变；改前红注入 `本会话话题：`→`本会话列表：` -> exit 1 |
| AC-19.2 | PASS | `go test ./internal/core -run '^TestBotFlowQueue$' -count=1` -> exit 0; `queued receipts = 1, want 1` 且含前序任务号 `#db788c20`, 获锁后不重复刷屏；改前红注入 `⏳ 排队中：`→`⏳ 等待中：` -> exit 1 (`queued receipts = 0, want 1`) |
| AC-19.3 | PASS | `go test ./internal/core -run '^TestBotFlowReaction$' -count=1` -> exit 0; `OriginMessageID=om_react`, 完成回执后 `reacted=[om_react|DONE]`, 反应失败时回执仍发出且任务状态保持 `completed`, 失败态 0 反应（规划稿无同名条目，按 N7/TK-10 口径映射到完成反应容错） |
| AC-20.1 | PASS | `go test ./internal/core ./internal/api -run 'TestBotRoleTemplates' -count=1` -> exit 0; `ok pieqi/internal/core 0.968s`, `ok pieqi/internal/api 0.635s`, 3 模板且各含 `## 人设/## 职责/## 工具引导`; `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-role-template.spec.mjs` -> exit 0; `模板=qa:数据问答/review:代码审查/req:需求助手`, `新建员工选用模板落到 SysPrompt promptLen=151`; 改前红注入 `## 人设`→`## 角色` -> exit 1 |
| AC-20.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-role-template.spec.mjs --port 3200` -> exit 0; `23/23 PASS`, `未知模板 status=400 不落盘`, `覆盖提示词前出现统一 confirm-dialog（cfm-ok / cfm-cancel）`, `取消覆盖后提示词不变`, `取消配置回滚模板覆盖提示词`, `刷新后模板选择回显 qa`, `页面 JS 异常/控制台错误=0`, `1366 无横向溢出 {"doc":0,"body":0}`; 改前二进制 `[AC-20.2] FAIL 未知模板 status=200` |
| AC-20.3 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-role-template.spec.mjs --port 3200` -> exit 0; `手改提示词后回显为自定义`, `手改提示词取消覆盖后保持不变`, `取消配置回滚为已保存 qa 模板`, `保存模板全文落到 SysPrompt`（规划稿无同名条目，按 N8/TK-12 口径映射到模板选用后可继续编辑与回滚） |
| AC-20.4 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-role-template.spec.mjs --port 3200` -> exit 0; `选择器选项=自定义（未选用模板） / 数据问答 / 代码审查 / 需求助手`, `[AC-20.1] PASS 新建员工选用模板落到 SysPrompt name=新建模板员工 promptLen=151`（规划稿无同名条目，按 N8/TK-12 口径映射到新建员工一键选用模板） |
| AC-21.1 | PASS | `go test ./internal/core ./internal/api -run 'TestBotActivity\|TestBotChannelHealth' -count=1` -> exit 0; `ok pieqi/internal/core 0.968s`, `ok pieqi/internal/api 0.635s`, `total=3 success=2 web=1 feishu=1 debug=1`, `NoDebugIsolation=true DebugIsolated=false`, `unbound=unbound`, `disconnected`, `ReconnectWindowSeconds=900`; 改前红注入 `NoDebugIsolation:false` -> exit 1 |
| AC-21.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-activity.spec.mjs --port 3200` -> exit 0; `11/11 PASS`, `activity API total=5 success=4 rate=80 badges=Web 对话/飞书/debug noDebugIsolation=true`, UI `成功率显示 80%`, `成功率 · 近 20 条（成功 4 / 共 5）`, `来源徽标=Web 对话 2飞书 2debug 1`, `无 debug 隔离标注=Web 对话与飞书同口径计入统计，无 debug 隔离。`, `页面 JS 异常/控制台错误=0`; 改前二进制 `[AC-21.2] FAIL activity API total=undefined` |
| AC-21.3 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-activity.spec.mjs --port 3200` -> exit 0; `unbound health API status=unbound message=未绑定渠道`, `断线明确状态=断线 / 长连接断线 · 最近 15 分钟重连 1 次 · ws closed`, `重连窗口：最近 15 分钟`, `无渠道健康卡=未绑定渠道`; 改前红注入 `ChannelStatusUnbound`→`ChannelStatusUnknown` -> exit 1 |

> AC 编号口径说明：规划稿 UC-19～UC-21 中可检索到的同名条目为 AC-19.1/19.2、AC-20.1/20.2、AC-21.1/21.2；本票 covers_ac 中的 AC-19.3、AC-20.3、AC-20.4、AC-21.3 按 N7（`handoff-n7.md`）与 N8（`handoff-n8.md` §4）说明映射到对应实现与断言，均逐条给出命令、退出码与关键数字。

## 4. 真机 e2e 与回归汇总

- 授权通道一次跑完：`PIEQI_E2E_BIN=E:/appData/AICache/.pieqi/bin/pieqi-n20.exe node web/e2e/run-sandbox.mjs --spec web/e2e/employees-role-template.spec.mjs --spec web/e2e/employees-activity.spec.mjs --port 3200 --out build/.e2e-n20-evidence.md` → **exit 0，`沙箱侧 e2e 通道完成：2/2 通过`**（`23 + 11 = 34` 条断言全 PASS，各 spec JS 异常/控制台错误 0、1366 无横向溢出）。
- 定向 Go 套件：`go test ./internal/core ./internal/api -run 'TestBotTopics|TestBotFlow|TestBotRoleTemplates|TestBotActivity|TestBotChannelHealth' -count=1 -v` → **exit 0**，11 个用例全 PASS（`core 0.968s` / `api 0.635s`）。
- 全量回归说明：`go test ./internal/core ./internal/api -count=1` 中 `internal/api` 全绿（`ok 41.966s`）；`internal/core` 有 12 条沙箱环境敏感用例 FAIL（`acl_apply_failed: Access is denied`、`fatal: '$GIT_DIR' too big`、`CreateRestrictedToken: The parameter is incorrect`），均属 `TestSandbox*` 宿主 ACL/长路径限制，与 UC-19～21 无关；本票结论以工单指定定向用例与隔离真机 e2e 为准。

## 5. 总评

总评：PASS
