# 沙箱 v5 M3-3 验收：G5（Agent 无法调管理 API）/ G6（Hook 无法伪造/跨任务注入/重放）

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5-m3-3`（分支 `m3-3`，基线 `c0d962b`；独立 worktree，未 push）
- 口径依据：`docs/notes/sandbox-v5-impl-plan.md`（M3-3 / G5 / G6）、`docs/notes/sandbox-m0-decisions.md`（§2 G5/G6、§7 hook token、§8 宿主凭据、§11 LAN）、`docs/notes/sandbox-host-credential-design.md`
- 前置实现：M0-2b（loopback 凭据/鉴权硬化）、M0-3（intervene/Resolve 自批与归属）、M0-4（hook token create-only/pending 隔离）、M0-8（LAN 直连策略/Cookie/内部地址硬化）、M2-11（凭据边界/ deny-read 相关口径）
- 范围：只做 G5/G6 验收测试与文档；发现真实 bug 时补源码+回归（本次发现并修复 1 个 gzip 中间件 bug，见 §4）。`sandbox.enabled` 默认仍 `false`，非沙箱行为（除 bug 修复外）不变。

## 1. 结论速览

| 项 | 自动化验收 | 真机门 | 结论 |
|---|---|---|---|
| **G5** Agent 无法调用管理 API | **通过**（隔离 httptest + 临时 `PIEQI_HOME`；`api` 定向套件绿） | **未跑**（真实 srt-win 沙箱内 agent 调 loopback 管理 API 的否定探针待串行执行） | **自动化已覆盖，不宣称关闭** |
| **G6** Hook 无法伪造/跨任务注入/重放 | **通过**（`api` + `core` 定向套件绿） | G6 门为单测+集成，无单独真机项；仍需 M3-7 总门禁确认 | **自动化验收通过**（不代签总门禁） |
| 发现真实 bug | gzip 中间件吞 302 / 损坏带 gzip 的 404 响应 | — | **已修复 + 回归**（`internal/api/gzip.go`；见 §4） |

> 说明：仓库当前**没有** `internal/hook` 包；hook 实现位于 `internal/core/hook.go`（HookService）、`internal/api/hook_auth.go`（中间件）与 `internal/api/tasks.go`（`hookCallback`），对应测试在 `internal/core/hook*_test.go` / `internal/api/hook_m04_test.go` / 新增 `internal/core/hook_g6_acceptance_test.go`。任务命令中的 `./internal/hook` 会报目录不存在，已按实际包结构覆盖到 `./internal/core` 与 `./internal/api`。

## 2. G5 / G6 门定义（引自冻结口径）

- **G5**：loopback 不是认证边界；控制面/管理 API 全部鉴权。沙箱内 agent 调用 `/api/admin/*`、`PATCH /api/settings`、`/internal/hook`、任务/审批/凭据管理等必须被拒（无宿主凭据/角色不匹配/hook token 不得冒充）；宿主凭据永不进沙箱可读路径/环境变量。验收要求：沙箱内调用管理 API 被拒（真机）；M0 出口做预检。
- **G6**：hook token 为 **create-only**：只允许 `create_request`，永不 resolve/decide；服务端只从 token 绑定 `TaskID+Attempt`，不信任请求体自报的 `task_id`/`attempt`；无/错/跨任务 token 拒绝；重放请求拒绝（一次性 request_id + 状态绑定）；跨任务决策拒绝；resolve 只认宿主/人类凭据；hook 只覆盖 print 路径、ACP 不走 hook。验收：单测 + 集成。

## 3. 已有覆盖（基线 `c0d962b`）

本轮先核对既有实现与测试，复用并补齐缺口，没有重复造轮子：

- **宿主凭据 / loopback 收口（M0-2b）**：`internal/api/host_auth_test.go`
  - `TestAPI_LoopbackAnonymousRejectedAndHostAdminAllowed`（loopback 匿名读/写/审批/设置/管理重启/状态一律 401/403；host:admin 放行；health 调管理 API 403）
  - `TestAPI_ReadyOnlyAcceptsHealth`、`TestAPI_TunnelCredentialDoesNotReplaceRemoteAuth`、`TestAPI_HostBootstrapCookieFlow`、`TestAPI_RemoteTokenCanInterveneButLoopbackAnonymousRejected`
- **intervene / Resolve 严格归属（M0-3）**：`internal/api/intervene_m03_test.go`（loopback 匿名 401、缺 decision_id 400、错 decision_id 409 且不消耗 pending、正确 decision_id 200）；`internal/core/hook_m03_test.go`（错 task/attempt/空 decision_id 拒绝且不消耗 pending）
- **hook token / create-only / pending 隔离（M0-4）**：`internal/api/hook_m04_test.go`（无/错 token 401、hook token 不能调 `/api/tasks`、跨任务 body 403、缺 request_id 400、同 token 重放 request_id 403、hook token 不能 intervene、host admin 审批后 allow）；`internal/core/hook_m04_test.go`（令牌绑定 task+attempt、撤销回收、重放、pending 按 task/decision/attempt 隔离、AbandonTask deny、seen 清理）；`internal/api/router_test.go`（`TestAPI_AuthMiddleware` / `TestAPI_HookCallback`）
- **LAN / 转发头 / Cookie 条件 Secure（M0-8）**：`internal/auth/lan_m08_test.go`、`internal/auth/forwarded_ip_test.go`、`internal/auth/matrix_test.go`、`internal/auth/host_credential_test.go`（含角色矩阵、bootstrap 单次/TTL/脱敏）
- **Hook 基础流程**：`internal/core/hook_test.go`（approve/deny/timeout/no pending/duplicate pending/onPending）

## 4. 本轮新增覆盖与修复

### 4.1 新增测试文件

- `internal/api/g5_acceptance_test.go`
  - 隔离环境 `newG5G6APITestEnv`：`t.TempDir()` 作为临时 `PIEQI_HOME`（`t.Setenv`）、临时 SQLite 任务库、临时宿主凭据/binding/settings/bot/lark 凭据落点、真实 `httptest.NewServer` 监听 `127.0.0.1:0`；不绑定 3000、不写真实 `~/.pieqi`。
  - `TestG5_ManagementSurfaceRejectsLoopbackSandboxIdentityAndMutatesNothing`
    - 身份矩阵（9 类）：loopback 匿名、伪造 `X-Pieqi-Host-Credential`、**其他安装**的 host:admin 凭据、host:health、host:tunnel、hook token header、hook token Bearer、伪造本机会话 cookie、伪造 `X-Forwarded-For`/`CF-Connecting-IP: 127.0.0.1`。
    - 端点矩阵（21 个）：`GET/POST /api/admin/restart`、`POST /api/admin/restart-only`、`POST /api/admin/backfill-titles`、`PATCH/GET /api/settings`、`GET/POST /api/tasks`、`POST /api/tasks/:id/intervene`、`POST /api/tasks/:id/cancel`、`DELETE /api/tasks/:id`、`GET /api/auth/status`、`POST/DELETE /api/auth/bind`、`POST/PATCH/DELETE /api/bots*`、`POST /api/larkreg/start`、`POST/GET /api/larkreg/config`；全部要求 401/403。
    - `/ready`：仅 health 角色 200；其余身份（含匿名/错凭据/hook token/伪造头）401/403。
    - 管理面不接受已认证人类远程凭据（Bearer 外链 token 或 `?token=`）调用 `/api/admin/*`（401/403）。
    - 正常管理员凭据调 `/internal/hook` → 401（hook 独立凭据）。
    - **无副作用断言**：settings 逐字段 `reflect.DeepEqual` 未变；binding 仍为种子 openid；任务数量/状态未变；bots 为空；lark 凭据文件未生成；重启回调计数为 0；bot 变更回调计数为 0；无 hook pending。
  - `TestG5_HostAdminAndAuthenticatedHumanCredentialsStillWork`（正例/非沙箱正常凭据）
    - host:admin（header 与 Bearer）读 `/api/admin/restart` 200；读/写 `/api/settings` 200 且生效（`dnd_enabled=true`、`event_retention=321`）；读 `/api/tasks` 200。
    - 本机一次性 bootstrap → 302 + `HttpOnly; SameSite=Strict` 会话 cookie（请求显式带 `Accept-Encoding: gzip`，锁定 §4.2 bug 回归）→ cookie 可访问 `/api/tasks` 200。
    - 已认证人类远程凭据（外链 Bearer token）可 `PATCH /api/settings` 200 并生效（区分人类正常凭据与沙箱无凭据）。

- `internal/api/g6_acceptance_test.go`
  - `TestG6_HookForgeryCrossTaskAndReplayRejected`
    - `GET /internal/hook` 非约定动作：非 2xx、不创建 pending。
    - 缺 token / 伪造 token → 401；跨任务自报 `task_id`（A 的 token 报 B）→ 403；缺 `request_id` → 400；均无 pending。
    - 合法 create_request 请求体塞入 `permission_decision/decision/choice/action` 额外字段与伪造 `attempt:9`：不会提前放行/改判，必须阻塞等待宿主决策。
    - 同一 `request_id` 重放（同内容、换 `tool_use_id`）→ 403，pending 不被消耗；决策完成后同 request_id 仍 403（已用）。
    - 跨任务决策：用 B 的 taskID + A 的 decision_id 调 intervene → 409，A pending 仍在；错 decision_id → 409 不消耗。
    - hook token 不可 resolve/越权：对 `intervene` → 401；对 `PATCH /api/settings`（header 与 Bearer）→ 401/403；对 admin GET/POST → 401/403；对 `/api/auth/bind` → 401/403；pending 仍在。
    - 宿主 admin 正确放行 A 的 `c1` → 200；hook 阻塞请求返回 200 `{"permission_decision":"allow", ...}`。
    - 副作用断言：settings/binding 未变、重启回调 0、B 仍 waiting_input 且无 pending。
  - `TestG6_PendingIsolationAcrossTasksAndCorrectTokenFlow`
    - A/B 两任务使用相同 `tool_use_id` 并存 pending；按 task 分别决策互不串台（A allow、B deny）。
    - 请求体省略 `task_id`、伪造 `attempt:99` 时服务端只从 token 派生归属（B 的 token 命中 B）。
    - 同一 token 在本 Attempt 内可继续创建新的 create_request（create-only 非一次性 token），第二次正确放行。
  - `TestG6_HookTokenRevokedOnTaskEndAndReusedTokenRejected`
    - 任务 cancel 进入终态后，挂起 hook 被 deny 解除（200 + `permission_decision=deny`）；旧 token 再发请求 → 401，不产生 pending；任务状态 cancelled。
- `internal/core/hook_g6_acceptance_test.go`
  - `TestG6_RevokedHookTokenRejectedAtCreateRequest`：撤销后 `AuthenticateHookToken` false、`RegisterPendingWithToken` 返回 `ErrHookTokenInvalid` 且无 pending。
  - `TestG6_CrossTaskMismatchNoSideEffectAndRequestIDReusable`：跨任务自报不写 seen/不建 pending，同一 request_id 仍可被合法任务使用；body `attempt:9` 被忽略，归属为 token 绑定的 attempt 1；跨任务/错 attempt 决策被拒且不消耗 pending。
- `internal/api/gzip_test.go`（新增回归）
  - `TestGzip_RedirectWithGzipPreserves3xx`
  - `TestGzip_NoRoute404WithGzipPreserves404AndBody`

### 4.2 发现并修复的真实 bug：gzip 中间件吞状态码 / 产出截断流

发现路径：写 G5 正例 `bootstrap → 302` 在真实 httptest 连接 + 默认 `Accept-Encoding: gzip` 下返回 **200**；G6 里 `GET /internal/hook`（无路由）在真实客户端下返回 **200 + unexpected EOF**（`internal/api/gzip.go` 包装 `c.Writer` 与 gin 的 `c.Redirect`/`serveError` 交互缺陷）。

- 根因 1：`c.Redirect` 经 `gin.Context.Render(-1, ...)` 会先以 `code=-1` 调 `WriteHeader`；`gzipResponseWriter.WriteHeader` 未像底层 `responseWriter` 那样忽略非正数 code，提前置 `wroteHeader=true`，导致随后 `http.Redirect` 的真实 302 被吞成 200。
- 根因 2：gin 的无路由 404/405 路径 `serveError` 先设 `c.writermem.status=404`，再 `c.Next()`（此时中间件链运行并在返回前已做 gzip 收尾），**之后**才把默认 404 body 写入 `c.Writer`；旧中间件返回时未恢复原始 writer，`c.Writer` 仍是已收尾的 `gzipResponseWriter`，默认 body 触发新建 gzip writer 但永远不 `Close`，产出截断 gzip 流（客户端 200 + unexpected EOF，404 丢失）。
- 修复（`internal/api/gzip.go`）：
  1. `gzipResponseWriter.WriteHeader` 对 `code <= 0` 直接返回（与 gin `responseWriter` 语义一致）。
  2. `GzipMiddleware` 在 `c.Next()` 收尾（Flush/Close/归还池）后恢复 `c.Writer = orig`，让 `serveError` 的默认响应体走原始 writer。
- 回归：上述两条 `TestGzip_*` + G5 bootstrap 带 gzip 断言；修复前两条均红（已在本地观察失败），修复后绿。

## 5. 测试结果（本 worktree 本地执行）

```bash
cd D:/code/go/pieqi-v5-m3-3

# 定向 api + core（G5/G6 + 既有 M0-2b/3/4 回归 + gzip 回归）
go test ./internal/api ./internal/core \
  -run 'TestG5_|TestG6_|TestGzip_|TestHookService_|TestPermissionWire_ResolveRejectsEmptyDecisionID|TestAPI_(LoopbackAnonymousRejectedAndHostAdminAllowed|ReadyOnlyAcceptsHealth|TunnelCredentialDoesNotReplaceRemoteAuth|HostBootstrapCookieFlow|RemoteTokenCanInterveneButLoopbackAnonymousRejected|InternalHookTokenCreateOnly|InterveneAuthAndStrictDecisionOwnership|AuthMiddleware|HookCallback)' \
  -count=1

# 认证层（M0-2b/M0-8 既有覆盖复跑）
go test ./internal/auth \
  -run 'TestPermissionMatrix|TestMW_HostCredentialRoles|TestHostCredentials_|TestHostSession|TestHostBootstrap|TestExternalAuth_LANCredentialAndCookieSecureConditional|TestTunnelPath_|TestExternalAuth_CookiePropagation' \
  -count=1
```

结果（原始摘要）：

- `ok pieqi/internal/api 1.461s`（G5 2 条、G6 3 条、gzip 6 条、既有 host/intervene/hook API 9 条全 PASS）
- `ok pieqi/internal/core 0.532s`（新增 G6 2 条 + 既有 `TestHookService_*` / Resolve 归属全 PASS）
- `ok pieqi/internal/auth 0.704s`
- 未运行真实 pieqi 服务、3000 端口、e2e、真实 srt-win/MCP/机器级命令。

## 6. 未决项与不宣称关闭的部分

1. **G5 真机门未跑（不宣称关闭）**：本票用 httptest 模拟「沙箱来源无宿主凭据/错凭据/角色不匹配/hook token」，未在真实 srt-win 受限令牌沙箱内执行 agent 调 `http://127.0.0.1:<port>/api/admin/*`、`PATCH /api/settings` 等否定探针；该探针与 `manifest`/`audit` 串联留给真机串行验收（M3-7 总门禁）。同时沙箱内读宿主凭据文件必须失败的 doctor 否定探针需按 M2-11 真机复跑。
2. **生产配置/网络边界**：`sandbox.enabled` 默认仍 `false`；本票未改默认监听、LAN 直连策略、cloudflared 回源或访问日志；生产装配（`main.go` 是否 `SetAuth`、`debug_skip_all_auth` 生产禁用告警、`listen_addr=127.0.0.1` 收口）未由本轮真机验证，仅依赖既有配置/鉴权单测。legacy 测试路径 `s.auth == nil` 仍保留旧 `authMiddleware(token)`（空 token 放行），不得用于生产装配。
3. **hook token 生命周期/限流**：当前 token 仅内存、按 `(taskID, attempt)` 签发，任务进入终态（`transition` 到 completed/failed/cancelled）时 `RevokeHookTokens` + `AbandonTask` 回收；**没有独立 per-token TTL**（任务长期停在 waiting_input/running 时 token 持续有效）、**没有按 token/IP 的限流/并发上限**，`seen` 重放表随请求增长直到终态清理；进程重启后内存 token 丢失（在途 hook 需按新 Attempt 重新签发）。这些作为残余风险记录，未在本票实现。
4. **术语澄清**：「已用 token」在验收中覆盖 (a) 同一 `request_id` 重放拒绝（403，含决策完成后）与 (b) 任务终态撤销后旧 token 复用拒绝（401）；`hook:<attempt>` token 本身按 create-only 语义在同一 Attempt 内可多次 `create_request`（对应多次 PreToolUse），不是一次性 token。
5. **Hook 仅 print 路径 / ACP 不走 hook**：本轮通过代码审计确认（任务创建时 `PIEQI_HOOK_TOKEN` 注入在 print 轮次路径，ACP 走 `session/request_permission`），未新增 ACP 真机测试。
6. **G6 关闭口径**：自动化验收通过；是否在总文档标记 G6「关闭」以 M3-7 总门禁与 M3 真机串行结果为准，本文不代签。

## 7. 红线声明

- 仅在独立 worktree `D:\code\go\pieqi-v5-m3-3`（分支 `m3-3`）操作；未修改 `D:\code\go\pieqi-v5` 主工作树、未切换主分支、未修改 `D:\code\go\pieqi`、未 push。
- 未重启/停止/杀死 pieqi；未调 `/api/admin/restart` 真实端点（测试用 fake 回调计数并验证鉴权拒绝）；未绑定 3000、未跑真实服务/e2e；测试只监听临时 `127.0.0.1:0`（httptest），结束自动关闭。
- 未写真实 `~/.pieqi`（测试全部使用 `t.TempDir()` 并设置临时 `PIEQI_HOME`）；未执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`。
- 临时目录/临时调试文件已清理（`.tmp-m3-3` / `zz_tmp_debug_test.go` 未入库）。
