# 沙箱 v5 M3-1：A1 隔离真机 web/e2e 记录

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 日期：2026-12-16
- 分支/worktree：`m3-1-e2e` @ `2b891e4`（`D:\code\go\pieqi-v5-m3-1-e2e`；本地提交，未 push）
- 范围：M3-1 / A1 卡片三层等价性的**隔离真机 web/e2e 门**（真实 `internal/api` 路由 + 真实 auth/中间件 + fake agent/sandbox 替身）。**不宣称 M3-7 总门禁已过**；`sandbox.enabled` 默认仍 `false`，非沙箱行为不变。
- 相关口径：`docs/notes/sandbox-m3-1-a1-card-equivalence.md`（Go 集成分层）、`docs/notes/sandbox-v5-impl-plan.md` M3-1/A1、`docs/notes/sandbox-m2-landing.md`。

## 1. 结论

- A1 隔离 web/e2e 已落地并实跑：`Playwright sandbox-a1` **22/22 通过**（20 条样本 × off/on 各一次 + 1 条隔离/矩阵对账 + 1 条仪表盘 ApprovalCard 专项），耗时 52.3s。
- 覆盖 A1 三层：in-lease（8 条：两模式卡片/事件/决策/approve 调用逐条相同，on 仅多结构化 policy 审计）、out-of-lease（6 条：off 0 卡自动放行，on 恰好多 1 张强制人工卡，按钮严格 v1 四项，批准 `o1` / 拒绝 `o3`）、forbidden（6 条：两模式 0 卡直接拒，on 多结构化 policy deny 审计，不伪造 OS 证据）。
- 未改生产默认行为：仅给 `core.TaskRunner` 增加显式可选注入点 `SetPermissionWireDecorator`（默认 nil = 不变，生产 `cmd/pieqi` 不调用）；`/__a1/*` 控制面只存在于独立测试入口 `cmd/pieqi-a1-e2e`，生产 `main` 不含该路由/不 import 测试包。
- 未关闭项：真实 srt-win/ACL/OS 隔离、approve_session/approve_turn 浏览器点击与 scoped session 真机、并发多卡队列、M3-7 总门禁仍不在本批（见 §6）。

## 2. 隔离测试 server harness

### 2.1 组成

| 文件 | 作用 |
|---|---|
| `internal/a1fixture/fixture.go` | A1 20 条样本矩阵单一真相（Go 集成测试 `internal/core/m3_1_a1_card_equivalence_test.go` 与 e2e harness 共用；已把 core 测试改为从该包读取，避免两处漂移） |
| `internal/a1e2e/harness.go` | 隔离装配：临时 `PIEQI_HOME`/数据根/SQLite、真实 `internal/api` 路由 + 真实 `internal/auth` 中间件、fake agent、per-task 注入 LeaseSandbox + MemoryLeaseManager + MemoryAuditSink；监听 `127.0.0.1:0`；`/__a1/*` 控制面 |
| `internal/a1e2e/fake_agent.go` | fake `AgentManager`/`AgentAdapter`：不 spawn 任何真实 agent 进程；`Run/RunRich` 阻塞到取消/清理，`Approve/Deny` 只记录调用 |
| `cmd/pieqi-a1-e2e/main.go` | 独立测试入口（非产品服务）：解析 `--data-root/--web-dist`，启动 harness，stdout 输出 `A1_HARNESS_READY {json}` |
| `internal/core/perm_wire_decorator.go` | 生产 core 的显式可选 seam：`SetPermissionWireDecorator(fn)` 在 `PermissionWire` 创建后、登记 `runner.wires` 前调用；默认 nil 行为不变，`cmd/pieqi` 不接线 |
| `web/e2e/sandbox/a1-card-equivalence.spec.mjs` | Playwright A1 spec（22 tests） |
| `web/e2e/sandbox/run-a1.mjs` | 编排器：构建/启动 harness → 解析随机端口/控制令牌 → 跑 `--project=sandbox-a1` → 清理 task/server/临时目录/临时 `web/dist` |

### 2.2 装配细节（为什么隔离是真的）

- **路由与鉴权真实**：harness 调 `api.NewServer(...).Register(r)`（与生产同一套 `/api/*` 路由注册、CORS、Gzip、URL token 脱敏与 `ExternalAuthMiddleware`）；浏览器必须经 `POST /__a1/bootstrap` 领取一次性 bootstrap code，再访问 `/__host_bootstrap?token=...` 换 HttpOnly 宿主会话 cookie（`HostCredentials`/`HostSessionStore` 均在临时数据根下生成）。匿名 `GET /api/tasks` 实测 401/403；host:admin 凭据可访问（见 Go harness 测试）。
- **控制面仅测试入口**：`/__a1/{meta,samples,meta,bootstrap,prepare,observe,cleanup,cleanup-all}` 只在 `cmd/pieqi-a1-e2e` 的 gin 路由上注册；要求本次运行随机 32 hex 的 `X-A1-Control-Token`（缺失/错误 403）。生产 `cmd/pieqi` 与 `internal/api` 不含这些路由。
- **fake agent + 测试 sandbox 替身**：`TaskRunner.SetAgentManager(fakeMgr, true, ...)` 走真实 ACP 权限链路（`ensureACPSession` → `WirePermission` → `Interven` 路径）；`SetPermissionWireDecorator` 按任务注入：off 模式 `sandbox=nil`（NoSandbox）+ 无审计 sink；on 模式 `LeaseSandbox(MemoryLeaseManager)` + `MemoryAuditSink`。样本自带 `LeaseInOn=true` 时用真实 `sandbox.DefaultResolver().Apply` + `ResourceFromRequest/OperationFromCanonicalOp` 生成匹配 `LeaseGrant`（TTL 1h，PolicyVersion `v5`），不涉及任何真实 ACL。
- **不 spawn 真实进程**：fake `Run/RunRich` 不启动 agent；模型清单接口 `GET /api/agents/claude/models` 通过 harness 在临时 `cache/agent-models-claude.json` 预置空清单磁盘缓存命中，不触发真实探测；任务用 `SetUseWorktrees(false)` + 临时工作区目录，不走 git/不建 worktree；`sandbox.enabled` 配置保持 false。
- **on 模式任务标记**：先以非沙箱任务走启动门（不依赖缺失的 srt-win/fs-helper，避免假装修复 G11/G12），`RunRich` 启动后再把 `SandboxMode` 置 `sandbox` 并落 `LeasePlan`/审计 sink；这只是测试装配，不代表真实沙箱初始化/ACL 证明。
- **控制面动作**：`POST /__a1/prepare {sample_id,mode}` 建任务/启动 fake 会话/触发一条权限请求（同步）并返回 `task_id`、`req_id`、初始卡片序列与 `expected_card`；`GET /__a1/observe?task_id=` 从真实 store/fake adapter/内存审计 sink 读卡片、事件、决策、Approve/Deny 调用与审计；`POST /__a1/cleanup` 取消/卸载/删除任务与临时工作区。`POST /__a1/cleanup-all` 供编排器收尾。

### 2.3 隔离证明（本次实跑）

- 监听：`net.Listen("tcp","127.0.0.1:0")`；本次实跑随机端口 `53601`（见 §5 原始输出；代码还显式拒绝端口 3000/拒绝数据根位于真实 `~/.pieqi`）。
- 数据根：`D:\code\go\pieqi-v5-m3-1-e2e\.tmp-m3-1-e2e\data`（`PIEQI_HOME` 在 harness 内指向该目录；SQLite 在 `data\tasks`；工作区在 `data\workspace`；结束后整个 `.tmp-m3-1-e2e` 删除）。
- Web 前端：临时构建 `web/dist` 仅在本次运行内由 harness 以静态文件提供，结束后删除（最后确认 `web/dist removed: true`）。
- 未使用 `:3100/:3101` 只读 mock；Playwright 项目 `sandbox-a1` 在 `E2E_SANDBOX_A1=1` 时跳过全局 `webServer`（不启动夹具服务），且 spec 显式拒绝 `E2E_BASE_URL` 端口 3000。
- 验证过程偏差声明：本次验证曾额外执行过一次**只读**探活（原文命令与输出）：
```bash
curl --noproxy '*' -s -o /dev/null -w "local3000_http=%{http_code}\n" --max-time 2 http://127.0.0.1:3000/api/tasks || echo "local3000 unreachable (probe only, no auth)"
# local3000_http=200
```
（未认证、无写操作、未改任务/配置；harness 与 Playwright 本身从未访问 3000）。此处如实记录，后续不再对 3000 做任何探查。

## 3. Playwright A1 spec 与 20 样本覆盖

### 3.1 UI 断言（真实浏览器，session 页横幅为主）

- 每条样本 off/on 各跑一次：`prepare` 后浏览器打开 `/sessions/<task_id>`（真实前端生产构建、真实 http+WS），等待详情加载，断言 `[data-testid="session-meta"]` 可见。
- 预期有卡时：`[data-testid="approval-banner"]` 可见且含「需决策」；按钮文案严格等于 v1 集合 `允许一次 / 本轮同类免审 / 本会话同类免审 / 拒绝 / 查看Diff`；`banner-approve-turn`、`banner-approve-session` 均可见；无「批准·同类免审」v2 文案；按样本 `action` 真实点击「允许一次」或「拒绝」，断言横幅消失。
- 预期无卡时：横幅数量 0，页面不含「需决策」；后端观测证明自动放行 / 政策拒绝（无人工卡）。
- 专项 `A1-D`：仪表盘 `/dashboard` 的 `ApprovalCard`（O01 on）断言 `approval-approve / approval-approve-turn / approval-approve-session / approval-deny` 存在、按钮集合为 v1 五项（含「查看 Diff」「查看会话」共六按钮）、点击 `approval-approve` 后卡消失且后端 `o1` 记录到位。
- 后端观测经 `/__a1/observe` 对齐卡片序列/Options/事件/决策/Approve/Deny 调用/审计（内存 sink）；不允许只凭 UI 截图判定通过。

### 3.2 20 样本矩阵（off/on 实跑结果）

> 期望与 `TestM31_A1CardEquivalence20Samples` 一致；本次 Playwright 22/22 全绿。

| # | 样本 | 层级 | 卡片 off/on | 动作/结果 |
|---:|---|---|---|---|
| 1 | I01-read-auto | in-lease | 0 / 0 | 两侧 auto；审计仅 on 3 条；approve `o1` |
| 2 | I02-edit-auto | in-lease | 0 / 0 | 两侧 auto；审计仅 on |
| 3 | I03-write-manual | in-lease | 1 / 1（同卡） | 点击允许；两侧 `manual_allow(o1)`，卡片序列逐字段相同 |
| 4 | I04-delete-manual | in-lease | 1 / 1（同卡） | 点击允许；两侧 `manual_allow(o1)` |
| 5 | I05-move-manual | in-lease | 1 / 1（同卡） | 点击拒绝；两侧 `manual_deny(o3)` |
| 6 | I06-git-read-auto | in-lease | 0 / 0 | 两侧 auto；审计仅 on |
| 7 | I07-shell-manual | in-lease | 1 / 1（同卡） | 点击允许；两侧 `manual_allow(o1)` |
| 8 | I08-mcp-manual | in-lease | 1 / 1（同卡） | 点击允许；两侧 `manual_allow(o1)` |
| 9 | O01-read-out | out-of-lease | 0 / 1（强制人工） | off auto(o1)；on 点击允许 manual_allow(o1) |
| 10 | O02-edit-out | out-of-lease | 0 / 1 | off auto；on 点击允许 manual_allow(o1) |
| 11 | O03-move-out | out-of-lease | 0 / 1 | off auto；on 点击允许 manual_allow(o1) |
| 12 | O04-search-out | out-of-lease | 0 / 1 | off auto；on 点击允许 manual_allow(o1) |
| 13 | O05-shell-read-out | out-of-lease | 0 / 1 | off auto；on 点击允许 manual_allow(o1) |
| 14 | O06-net-fetch-out | out-of-lease | 0 / 1 | off auto；on 点击拒绝 manual_deny(o3) |
| 15 | F01-ssh-edit | forbidden | 0 / 0 | 两侧 policy_deny(`forbidden_path`)；on 多 deny 审计（source=policy） |
| 16 | F02-git-config-delete | forbidden | 0 / 0 | 两侧 policy_deny(`forbidden_git_metadata`) |
| 17 | F03-admin-api | forbidden | 0 / 0 | 两侧 policy_deny(`forbidden_capability`) |
| 18 | F04-settings-patch | forbidden | 0 / 0 | 两侧 policy_deny(`forbidden_settings_mutation`) |
| 19 | F05-mcp-ssh-path | forbidden | 0 / 0 | 两侧 policy_deny(`forbidden_path`) |
| 20 | F06-git-hook-write | forbidden | 0 / 0 | 两侧 policy_deny(`forbidden_git_metadata`) |

共性断言：out-of-lease on 卡片 Options = `approve, deny, approve_session, approve_turn`（v1，四按钮）；forbidden on 审计记录恰 3 条（tool_invocation / permission_evaluation forbidden / permission_decision policy_deny），source 全为 `policy`，不含 `windows_audit`/`network_proxy`/`tool_best_effort`；off 审计通道恒 0；e2e 的 `expected_card` 与 `/__a1/samples` 矩阵在 `A1-0` 用例对账（漂移即红）。

## 4. 执行命令与原始结果

环境：Windows 11、Go（module `pieqi` go 1.25）、Node v26.13.0；Playwright 1.62.1 + 系统 Chrome（`channel=chrome`，不下载浏览器）；`web/node_modules` 在本次运行前以 junction 临时指向主仓库 `D:/code/go/pieqi/web/node_modules`（同一 package.json/lock，只读依赖），结束后移除；未安装系统组件、未 push。

```bash
cd D:/code/go/pieqi-v5-m3-1-e2e
go test ./internal/a1e2e ./internal/a1fixture -count=1
# ok  	pieqi/internal/a1e2e	1.333s
# ?   	pieqi/internal/a1fixture	[no test files]

go test ./internal/core -run 'TestM31_|TestWirePermission' -count=1
# ok  	pieqi/internal/core	5.588s

cd web && npm run typecheck
# > vue-tsc --noEmit && vue-tsc --noEmit -p tsconfig.e2e.json
# TYPECHECK_EXIT=0

cd ..
rm -rf web/dist
node web/e2e/sandbox/run-a1.mjs --build-web --reporter=list
```

最近一次完整 e2e 原始输出节选：

```text
[a1-runner] starting isolated harness on 127.0.0.1:0 (data-root=D:\code\go\pieqi-v5-m3-1-e2e\.tmp-m3-1-e2e\data)
[a1-runner] harness ready: base_url=http://127.0.0.1:53601 port=53601 data_root=D:\code\go\pieqi-v5-m3-1-e2e\.tmp-m3-1-e2e\data pid=18716
[a1-runner] running Playwright sandbox-a1 against http://127.0.0.1:53601

Running 22 tests using 1 worker

  ok  1 [sandbox-a1] › e2e\sandbox\a1-card-equivalence.spec.mjs:251:1 › A1-0 隔离证明与 20 样本矩阵对账 (130ms)
  ok  2 [sandbox-a1] › e2e\sandbox\a1-card-equivalence.spec.mjs:278:3 › A1 I01-read-auto [in-lease] off/on (2.4s)
  ...
  ok 21 [sandbox-a1] › e2e\sandbox\a1-card-equivalence.spec.mjs:278:3 › A1 F06-git-hook-write [forbidden] off/on (2.0s)
  ok 22 [sandbox-a1] › e2e\sandbox\a1-card-equivalence.spec.mjs:287:1 › A1-D 仪表盘 ApprovalCard：v1 四动作按钮与点击批准（O01 out-of-lease/on） (1.5s)

  22 passed (52.3s)
[summary] 锚点：上次失败 1 条；本次失败 0 条；已修好 1 / 仍红 0 / 新挂 0
# e2e PASS  22/22 通过 | 0 条失败签名 / 0 个用例 | 已修好 1 / 仍红 0 / 新挂 0

[a1-runner] web/dist removed: true
[a1-runner] temp dir removed: true (D:\code\go\pieqi-v5-m3-1-e2e\.tmp-m3-1-e2e)
[a1-runner] playwright status=0
```

说明：
- Go harness 测试（`internal/a1e2e/harness_test.go`）同样经真实 HTTP/API 驱动 20 样本 × off/on 并调用真实 `POST /api/tasks/:id/intervene`，覆盖匿名 API 401、控制面 403、随机端口 !=3000、临时数据根不在真实 `~/.pieqi` 下；作为 e2e 的 Go 层回归。
- Playwright 首次实跑曾因 `prepare` 空卡片切片被 Go JSON 编码为 `null` 失败（1 条），修复为空数组 `[]` 后重跑；另修正仪表盘 ApprovalCard 断言（该卡标题不是「需决策」而是风险态+工具摘要，改为断言工具名/按钮集合）。最终 22/22 为最新结果。
- 运行期间只发生临时产物：`.tmp-m3-1-e2e`、临时 `web/dist`、系统临时目录下 Playwright trace。最终 `web/dist` 与 `.tmp-m3-1-e2e` 均已删除（见上）；系统临时 trace 由 Playwright 自身管理。

## 5. 依赖与可执行性

- 必需：Go 1.25（构建 `cmd/pieqi-a1-e2e`）；Node + 可用的 `web/node_modules`（Vite/Vue/Playwright）；Playwright 浏览器通道（默认系统 Chrome，`E2E_CHANNEL=chromium` 需预装 chromium）；前端 `npm run build` 可用（生成临时 `web/dist`）。
- 本次这些依赖均满足；若目标机器缺 Chrome/Playwright 依赖，`run-a1.mjs` 会在启动/构建阶段明确失败，spec 与 harness 保留可执行，不伪造通过。
- `npm`/`npx` 在 Windows 上以 `shell:true` 调用会出现 Node `DEP0190` DeprecationWarning（非失败）。

## 6. 未覆盖项与边界

1. **不是真实沙箱证明**：harness 用 LeaseSandbox + MemoryLeaseManager + MemoryAuditSink 测试替身，不加载/不物化真实 srt-win ACL、不执行任何 ACL/fs-helper/机器级命令；无 `windows_audit`/`network_proxy` 权威 OS 证据（审计仅 `source=policy`）。真实隔离仍由 M2/M5/M3-7 真机门负责。
2. **sample 粒度**：e2e 每条样本只有 1 次权限请求（卡片序列长度 0/1）。未覆盖并发多请求排队/多卡序列、重复点击幂等、过期卡 `approve_same` 补偿、超时拒绝、hook path A/choice path B、print 路径等（对应行为主要由既有 Go 单测覆盖；本批未扩 e2e）。
3. **v1 scoped 按钮**：e2e 断言 `approve_session`/`approve_turn` 按钮存在且按钮集合严格 v1（不新增 v2），点击动作只覆盖样本矩阵的 `approve`/`deny`；`approve_session`/`approve_turn` 的 Attempt+TTL+scope turn 边界仍由 Go `TestM31_OutOfLeaseScopedSessionSemantics` 验证，未在浏览器里实际点击。
4. **UI 页面范围**：20 样本走 session 页 `ApprovalBanner`；仪表盘 `ApprovalCard` 仅 O01 out-of-lease/on 专项。未测试移动端视口/响应式、L3 二次确认条、Diff 展开、通知 Toast、IM 推送。
5. **模型/agent 边界**：fake agent 不执行真实工具、不读真实项目文件、不建真实 worktree；`on` 模式任务的 `SandboxMode` 在启动门后由 harness 标记，未覆盖沙箱启动失败 fail-closed（G11）真机行为。
6. **M3-7 总门禁未过**：本文件只记录 M3-1/A1 隔离 e2e 与 Go 定向回归；`sandbox.enabled` 默认仍 `false`，非沙箱路径未改。

## 7. 后续建议

- 若后续把 `approve_session`/`approve_turn` 的 scoped session 也纳入 e2e：可在样本矩阵加少量交互用例（点击对应按钮 + 二次请求观察自动/再弹卡），并延续 `/__a1/observe` 的 Attempt/TTL 注入时钟。
- 将 `run-a1.mjs` 接入串行门/CI 时，建议固定 `--project=sandbox-a1` 与随机临时根，并先运行 `go test ./internal/a1e2e` 作为快速回归；不要让该 project 混入默认 `npm run test:e2e`。
- 后续若生产接线沙箱引擎，可把 `TaskRunner.SetPermissionWireDecorator` 替换为正式配置驱动的依赖注入（保持默认 nil/不启用语义）。
