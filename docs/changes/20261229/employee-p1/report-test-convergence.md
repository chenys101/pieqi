# N17（TK-25）测试报告 · 员工 P1 收敛与文档/原型/脚本验收（UC-1～UC-8）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27`（本工作区 HEAD `efd86de`）
> 覆盖 AC：AC-1.1、AC-1.2、AC-1.3、AC-2.3、AC-3.1～AC-3.6、AC-4.1～AC-4.3、AC-5.1～AC-5.3、AC-6.1～AC-6.3、AC-7.1、AC-7.2、AC-8.1～AC-8.3（共 24 条）
> 依赖：TK-01、TK-02、TK-12、TK-24 均已合入需求分支（`95e70d7` 收敛四文件、`5ca228b` T-00、`ea67fde` P1-C、`5fc032d` M6）

## 1. 隔离环境与构建

依赖全部合入后才开始功能测； checkout 需求分支后按「前端 build → Go build → 隔离运行」顺序执行：

| 项 | 值 |
|---|---|
| 前端构建 | `cd web && npm run build` → PASS，`[guard-dist] OK assets=41 bytes=955660 sha256=c0587160ff689bec7a7f1faa5864eb9812d85bff35c8556652e8dee762762046` |
| Go 构建 | `GOTMPDIR=$PWD/build/.gotmp GOMODCACHE=$PWD/build/.modcache GOCACHE=$PWD/build/.gocache GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS，52875264 bytes，含 `emp-health` / `debug_deprecated` 员工 P1 标记 |
| 类型检查 | `cd web && npm run typecheck` → PASS（含 `tsconfig.e2e.json`） |
| 隔离端口 | `3200`（`run-sandbox.mjs` 统一注入 `PIEQI_SERVER_PORT`，覆盖各 spec 默认端口）；不连 `:3000` |
| 独立数据目录 | `build/.e2e-employees-home`、`build/.e2e-employees-config-home`、`build/.e2e-employees-tokens-home`、`build/.e2e-employees-sessions-home` + 各自 `config.yaml`；不读写 `~/.pieqi` |
| 浏览器通道 | 唯一授权入口 `node web/e2e/run-sandbox.mjs --spec ... --bin "$PWD/build/pieqi.new.exe"`，钉版 `chrome-headless-shell.exe`（`PIEQI_E2E_BROWSER` 注入、SHA-256 校验）；无系统 Chrome / `channel:'chrome'` |
| Agent | 夹具引擎名 `no-such-agent`，不启动真实 agent；不缩短审批超时、不 auto-approve |

## 2. 改前红证据（负向对照）

当前收敛基线 `95e70d7` 为新增四文件，仓库中没有更早的旧版四文件；因此在 `build/.pre-red/`（工作区忽略目录）复制当前四文件与依赖，注入收敛前典型缺陷后跑**当前**验收脚本：

- 注入缺陷：`data-nav="设置"` → `data-nav="员工"`（4 项底栏）、`cfm-ok` → `cfm-ok-old`、`批量处置异常任务` → `旧一键回收`、恢复 `statsExcludeDebug`、AC-6.2 `reach` 回退 `/sessions`。
- `node build/.pre-red/docs/ui-design/prototype/_verify-employees-p1.mjs` → **exit 1，`✗ 7 条未通过`**：
  - `底栏 3 项「首页 / 任务 / 设置」… → btns=3 labels=首页/任务/员工 active=1`（对应 AC-1.1/1.2/1.3）
  - `批量处置确认弹层列出影响清单`（AC-4.3/5.1）
  - `统一确认弹层 confirm-dialog + cfm-ok / cfm-cancel`（AC-5.2/5.3）
  - `原型 / 需求规划 / UI 改造点选择器三处一致 → 22/23`（AC-7.1/7.2）
  - `无旧统计隔离字段` / `AC-6.2 reach = /tasks → /sessions`（AC-3.2/3.3/6.2）
- 切回收敛后：`node docs/ui-design/prototype/_verify-employees-p1.mjs` → **exit 0，`✓ 全部通过`（78 ✓ / 0 ✗）**；证明断言对上述缺陷敏感、非恒绿。

### 测试脚本自身修正（真机发现，非产品缺陷）

首次按授权通道跑 `employees-sessions.spec.mjs` 暴露三处陈旧断言（exit 2 / 1 FAIL），核对 `internal/api/sessions.go:168,324` 与 `web/src/app/router.ts:35` 后确认是 spec 与夹具口径不一致，已修正并复测全绿：

1. `/tasks` 是移动端专用路由（`>768px` 重定向 `/dashboard`），spec 视口 1366×768 → 390×844。
2. 夹具种子为 22 条（web 13 含 1 条 debug 归一 + lark 9），`feishu_count` / 统计文案 / 来源筛选 lark 的旧期望 `6` → `9`。
3. 4 个 employees spec 的浏览器启动由裸 `chromium.launch({ channel:'chrome' })` 迁到 `launchE2EBrowser()`（与 main `d366344` 授权通道一致），并补齐 `web/e2e/run-sandbox.mjs`、`web/e2e/lib/isolated-host.mjs`、`internal/sandbox/e2e_browser_manifest.json`。

## 3. 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-1.1 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `btns=3 labels=首页/任务/设置 active=1`, `10.5px`, `height57=true cols3=true`, 78 ✓ / 0 ✗ |
| AC-1.2 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `两处错误底栏断言已删除` + `脚本保留 3 项与 57h 断言` |
| AC-1.3 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `UI §1.2 底栏 3 项 / 57h / 3 列` + `登记第 4 项不采纳` |
| AC-2.3 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `同员工两会话 c1=4 c2=4` + `preview == injected` + `owner 不匹配不注入 PERSONAL` |
| AC-3.1 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `仪表盘口径统一：新增异常告警区块 + 不新建独立实时页` + `旧仪表盘矛盾表述已删除` |
| AC-3.2 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `无旧统计隔离字段` + `OriginChannel=web 与飞书同口径 + 无 debug 隔离` |
| AC-3.3 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `AC-6.2 reach = /tasks` + `真实路由无 /sessions 列表页` |
| AC-3.4 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `AC-4.3 批量处置 + 影响清单 + 卡死默认软停 + 二次确认` + `旧回收按钮口径已删除` |
| AC-3.5 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `§9 #4 已关闭并写明任务级 resolver 白名单` + `§9 #11 已关闭并写明废弃 debug 正式入口` |
| AC-3.6 | PASS | `node web/scripts/ac-gate.mjs --stdin < docs/notes/employee-p1-requirement-plan-20261229.md` -> exit 0; `acs=76 ok=true failed=0`（76 pass / 0 fail） |
| AC-4.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-config.spec.mjs --bin "$PWD/build/pieqi.new.exe"` -> exit 0; 24/24 PASS; `dirty=true`, `未保存前服务端不变 sandbox=true users=ou_user mcp=0`, JS-0 |
| AC-4.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-config.spec.mjs --bin "$PWD/build/pieqi.new.exe"` -> exit 0; `取消反馈=已还原为已保存配置`; 沙箱/提示词/MCP/白名单全部回滚、服务端仍为已保存配置 |
| AC-4.3 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `批量处置确认弹层列出影响清单` + `soft_stop_requested/disabled=true` + `确认后孤儿被回收 → t-102`；`employees.spec.mjs` `[AC-4.3] GET /api/bots 脱敏=true` |
| AC-5.1 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `种子 ["t-101:stuck","t-102:orphan"]`, `取消后列表仍为 2 条 → len=2`, `批量处置确认弹层列出影响清单` |
| AC-5.2 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `cfm-ok 点击触发 onOk` + `soft_stop_requested/disabled=true` + `孤儿被回收 → t-102`；`employees.spec.mjs` `[AC-5.2] 预览 5 块且字数自洽 total=108` |
| AC-5.3 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `§7 断言规格含 cfm-ok 与四类危险操作确认/取消` + `危险操作 强停/回收/批量处置/删除 MCP 走统一确认流` |
| AC-6.1 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `tokenAudit 全视图 + 抽屉 + 弹窗 + 深色 → views=10/10 drawers=true modals=true dark=true`；字号/圆角档位收敛 |
| AC-6.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-sessions.spec.mjs --bin "$PWD/build/pieqi.new.exe"` -> exit 0; 29/29 PASS; `reach=/tasks`, `total=22 page=1/3`, `web=13 feishu=9`, `PATCH {"model":"model-b"}` 落盘, JS-0, 390 无横向溢出 |
| AC-6.3 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-tokens.spec.mjs --bin "$PWD/build/pieqi.new.exe"` -> exit 0; 9/9 PASS; `tokens.css:60-64 五个 radius token 保留` + `允许子集 16/13/11, 4/8/12/16/20, 6/8/999` + `例外已登记` |
| AC-7.1 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `原型 / 需求规划 / UI 改造点选择器三处一致 → 23/23` + `5 个具名选择器对齐` |
| AC-7.2 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `无第二套私有 id 命名并存 → 0 个` + `脚本按 AC probe 断言` |
| AC-8.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees.spec.mjs --bin "$PWD/build/pieqi.new.exe"` -> exit 0; 32/32 PASS; `[AC-8.1] PASS 真实入口任务 origin=web/e2e-qa`, `旧 debug 入口已废弃 status=410 code=debug_deprecated` |
| AC-8.2 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `术语统一（无旧称）` + `无旧称残留（对话术语统一）` |
| AC-8.3 | PASS | `node docs/ui-design/prototype/_verify-employees-p1.mjs` -> exit 0; `计数更正：原 5 组 + 新增 2 组 = 7 组` + `设置页计数：原 5 组 + 新增 2 组 = 7 组（含代码行号）` + `明确「原型实测」表述` |

## 4. 真机 e2e 汇总（同一隔离上下文一次跑完）

`node web/e2e/run-sandbox.mjs --spec web/e2e/employees.spec.mjs --spec web/e2e/employees-config.spec.mjs --spec web/e2e/employees-tokens.spec.mjs --spec web/e2e/employees-sessions.spec.mjs --bin "$PWD/build/pieqi.new.exe"` → **exit 0，`沙箱侧 e2e 通道完成：4/4 通过`**（`32 + 24 + 9 + 29 = 94` 条断言全 PASS，各 spec 页面 JS 异常/控制台错误均为 0）。

- `employees-tokens.spec.mjs` 的真实页面实测同时记录：真实 `/employees` 页面字号/padding 仍有未收敛项（已按 AC-6.4 区分「原型实测」与「真实页面实测」并标「待 P1 改造 / 未证」），本票验收的是 AC-6.3 的 token 基线保留与允许子集/例外定义，不把未证项冒充已收敛。

## 5. 总评

总评：PASS
