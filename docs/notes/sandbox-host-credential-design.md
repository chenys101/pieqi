# 宿主凭据设计与调用方迁移方案（M0-2a）

- 状态：**设计冻结，待 M0-2b 实施**（2026-12-15）
- 基线：`6488822`；配套：`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-v5-impl-plan.md`、`docs/notes/sandbox-m0-decisions.md`
- **2026-12-16 同步**：M2-0 已确认 `deny_read_supported: true`；deny-read 定为纵深必需项（非任务级秘密隔离，未授权≠不可读，必须显式 `--deny-read`/`acl stamp`；管理凭据只留宿主内存/IPC；Secret Broker 仅管凭据路径）。若后续能力失效，内存/管道分支保留为备选。详见 `docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m0-decisions.md` §14、ADR-0026 修订 v4。
- 目标：把「loopback 即内网/已鉴权」改为「控制面 API 全部凭据化」，明确每个调用方如何认证、凭据放在哪里、M0-2b 如何迁移；不写业务代码。

## 1. 现状与问题（M0-2a 的输入事实）

| # | 现状 | 位置 | 风险 |
|---|---|---|---|
| 1 | `ExternalAuthMiddleware` 对 `IsInternalRequest` 直接放行 | `internal/auth/middleware.go` | 沙箱与宿主同机共享 loopback，agent 可匿名调业务 API |
| 2 | `IsInternalIP` 含 RFC1918，服务监听 `0.0.0.0` | `internal/auth/auth.go`、`cmd/pieqi/main.go` | LAN 任意设备无凭据访问（M0-8：LAN 保留但须凭据，匿名 401；`listen_addr` 可选收口回环） |
| 3 | `/internal/hook` 完全不鉴权，按 taskID 单槽 | `internal/api/router.go`、`internal/core/hook.go` | 跨任务占坑/注入假卡/重放 |
| 4 | `PATCH /api/settings`、`/api/admin/*` 仅靠网络位置/隧道 token | `internal/api/settings.go`、`internal/api/admin.go` | 沙箱内可换 spawn/重启服务（P3 已先由 M0-1 收口） |
| 5 | `intervene` 可被沙箱内 agent 调用（ExternalAuth 内网放行） | `internal/api/tasks.go` | 自批自己的 L2/L3 卡（P2，M0-3） |
| 6 | cloudflared 以 `http://localhost:<port>` 回源，无进程级凭据 | `cmd/pieqi/main.go`、`internal/auth/tunnel.go` | 沙箱可伪造同回环请求；隧道流量仅靠转发头区分内外 |
| 7 | 自重启健康检查 `GET /ready` 匿名回环 | `cmd/pieqi/reload_restart.go` | 无法区分宿主探活与沙箱探测；与「回环不鉴权」同一根因 |
| 8 | 外链 token 仅内存 TTL；CF Access JWT 源站验签 | `internal/auth/token.go`、`internal/auth/access.go` | 远程通道本身可保留，但必须与回环身份解耦 |

**冻结原则**：
- loopback **不作**认证边界；`127.0.0.1` / `::1` 请求与远程请求一样必须出示凭据。
- 控制面 API 全部鉴权；管理 API 使用宿主凭据，宿主凭据永不进沙箱可读路径/环境变量。
- 秘密读隔离是独立承诺：宿主秘密只存宿主内存或显式 deny-read 位置；doctor 反探针「沙箱读凭据路径必须失败」。
- 不承诺 per-Attempt 凭据对其他沙箱任务进程内存/env 隔离（per-Attempt OS 主体推迟）。

## 2. 主体与凭据模型

### 2.1 凭据类别

| 凭据 | 持有者 | 作用域/角色 | 存储 |
|---|---|---|---|
| `HOST_MASTER` | pieqi 宿主进程 | 派生各角色凭据的主秘密 | 宿主私有存储（见 §3）；不进沙箱 |
| `host:admin` | 宿主进程 / 本机 CLI / 本机 UI 会话 | 业务 API + 管理 API（宿主管理员） | 主秘密派生，仅宿主内存；CLI 从宿主私有存储读取派生值或主秘密后派生 |
| `host:tunnel` | cloudflared 启动链路 | 证明请求来自本机 tunnel 回源；**不授予业务/远程身份** | 主秘密派生，经 env 传给 cloudflared 或注入适配器；仅内存/env |
| `host:health` | 自重启健康检查（宿主自身） | 仅 `/ready` 探活 | 主秘密派生，仅宿主内存 |
| `hook:<attempt>` | print 路径 hook 子进程 | **create-only**：仅 `POST /internal/hook` 创建待决策 | 宿主内存生成；仅经 env 传给该 hook 子进程；Attempt 结束失效 |
| `remote:cf-access` | 外网用户浏览器 | 远程业务 API | Cloudflare Access 签发 JWT；源站验签；配置/密钥宿主私有 |
| `remote:token` | 外网/飞书深链 | 远程业务 API 兜底 | `TokenStore` 仅内存，TTL；可被 `token_fallback=false` 关闭 |
| `im:admin` | 飞书管理员 | IM 命令（隧道/重启等） | 飞书渠道签名/校验 token/加密 key + 管理员绑定文件，宿主私有 |
| `sandbox:<attempt>`（M2 起） | 沙箱进程 | sandboxd/执行器内部受限能力 | opaque per-Attempt，由 sandboxd 注入；与宿主凭据隔离 |

### 2.2 认证通道与优先级（目标）

1. `debug_skip_all_auth=true`：仅开发显式启用，直接放行并审计 `auth_method=debug`；生产禁用，doctor 告警；不得成为回环匿名旁路。
2. 本机宿主凭据：`Authorization: Bearer host:<role>:<token>`（或等价 `X-Pieqi-Host-Credential` 头）；常量时间比较；校验角色与路径权限。**loopback 对端本身不产生任何放行。**
3. 远程用户凭据：
   - Cloudflare Access JWT（源站自行验签，`access.go` 现有逻辑保留）；
   - 外链 `?token=`（仅当 `token_fallback` 未关闭）；
   - 二者任一通过才放行远程业务请求。
4. tunnel 角色凭据：仅作为「请求确实来自本机 cloudflared 回源」的附加证明；**不能替代远程用户凭据**，也不能触发内网放行。没有远程凭据的 tunnel 请求一律 401/403。
5. hook 角色：只允许 `POST /internal/hook` 的 create_request 动作；不得访问其它 API，不得 resolve/decide。
6. 其余（含无凭据 loopback、LAN 直连）：拒绝。

## 3. 凭据存储位置与生命周期

- **主凭据文件**：`<dataRoot>/secrets/host_credential.json`（`dataRoot` 默认 `~/.pieqi`，受 `PIEQI_HOME` 控制）。
  - 首次启动生成 256-bit 随机 `HOST_MASTER`（版本号 + 创建时间 + 可选轮换代数）；文件权限 0600。
  - Windows ACL：仅宿主当前用户可读写；显式拒绝沙箱账户/受限 SID（与 `profile grant` 独立，不依赖它）。
  - 可选叠加 DPAPI（当前用户范围）保护，防止同用户外泄；密钥本身仍不落日志。
  - 不在仓库、不在 `settings.json`、不在 `config.yaml` 的 git 跟踪模板、不在任务 worktree、不在任何沙箱租约路径。
- **角色派生**：`roleToken = HMAC-SHA256(HOST_MASTER, "pieqi-host-role:" + role + ":" + version)`（或 HKDF），常量时间比较；派生值默认仅宿主内存持有，按需传给受控子进程（cloudflared 的 tunnel 角色经 env，hook token 是独立随机值而非主凭据派生）。
- **轮换**：启动时可保持主凭据；用户显式重置或疑似泄漏时生成新版本（旧版本立即失效，cloudflared/CLI 需重启/重读）；轮换记审计，不打印凭据值。
- **不落沙箱可读路径**：`<dataRoot>/secrets` 与配置/绑定/渠道凭据文件统一纳入宿主秘密集合：显式 deny-read + deny-write（不依赖 profile grant）。M2-0 已确认 srt-win 支持 denyRead（`deny_read_supported: true`）；按显式 deny-read + 否定探针落地，内存/管道仅作能力失效备选。
- **日志/事件**：任何凭据值不进日志、事件流、错误信息、URL、审计 payload；只记角色名、认证方式、结果。**所有 URL 中的 `?token=`（本机 bootstrap / 外链 token）必须做访问日志脱敏**：访问日志、审计事件、错误响应、日志堆栈与诊断包都不得包含 token 值（URL 记录前剥离/掩码 query 中的 token）。
- **doctor 反探针**（M2/M5）：沙箱内读 `host_credential.json`、渠道凭据、隧道 token、管理员绑定文件必须失败；失败即上线阻断。

## 4. 调用方清单与认证/迁移方案

### 4.1 本机 UI / PWA

- **调用链**：浏览器 → `http://127.0.0.1:<port>/api/*`（或经隧道域名）。
- **目标认证**：浏览器不持有长期主凭据。宿主提供**本机启动器**（桌面快捷方式 / `start.bat` / `pieqi ui` 等宿主进程）：
  1. 启动器向宿主申请一次性、短 TTL（如 30s）、单次使用的 `bootstrap code`（宿主内存生成，绑定来源角色 `host:admin`）。
  2. 启动器打开 `http://127.0.0.1:<port>/?token=<bootstrap>`（或专用 `/__host_bootstrap` 路由）；服务端校验后立刻消费并换发 `HttpOnly; SameSite=Strict; Secure` 的会话 cookie（绑定 `host:admin` 会话，可设滑动 TTL），随后重定向去掉 URL 中的 code。访问日志/审计/错误信息对 `?token=` 做脱敏，不记录 bootstrap code。
  3. 前端 API 请求凭同源 cookie 鉴权；现有 `?token=`/sessionStorage 逻辑只用于远程外链 token，不承载长期宿主主凭据。
  4. PWA 已装会话 cookie 未过期可继续；过期后需经宿主启动器重新 bootstrap。直接打开书签 `127.0.0.1:<port>` 而未带有效会话/凭据时 API 401（静态页可提示从宿主启动）。
- **迁移（M0-2b）**：新增 bootstrap 路由与 cookie 会话；前端/设置页不改业务协议，仅确认同源 cookie 生效；`GET /api/*` 也要求凭据（不因 loopback 放行）。本机 UI 不再依赖 `IsInternalRequest`。
- **凭据位置**：`HOST_MASTER` 仅宿主可读；bootstrap code 仅宿主内存；会话 cookie 在浏览器（HttpOnly），服务端会话表在宿主内存。

### 4.2 飞书 / IM

- **调用链**：飞书开放平台 → 长连接/回调 → `internal/lark*` / `cmd/pieqi` 渠道控制器；IM 命令（隧道/重启/审批）在宿主进程内处理，不经过 loopback HTTP。
- **目标认证**：
  - 入站事件：沿用飞书渠道校验（`verify_token` / `encrypt_key` / 长连接凭据，`app_secret` 等），来源校验在宿主进程完成；
  - 管理员身份：`BindingStore`（`~/.pieqi/feishu_binding.json`）`adminBinding.Match`，未绑定管理员拒绝特权命令；
  - 若 IM 路径需要调用本地 API，使用宿主内存中的 `host:admin` 凭据（不产生匿名 loopback 调用）。
- **凭据位置**：飞书 app 凭据（`lark_credentials.json` / 配置）、`feishu_binding.json` 属宿主私有，进 deny-read/write 集合；不进沙箱 env/路径。
- **迁移**：M0-2b 审计所有 IM 到 HTTP 的调用点，确保没有依赖「内网免鉴权」的 loopback 请求；审批投递（`Intervene`）走宿主内部调用或带 `host:admin` 头。

### 4.3 CF Access / 外链 token

- **调用链**：公网浏览器 → Cloudflare 边缘 → cloudflared → 源站。
- **目标认证**：
  - 远程业务请求仍必须通过源站验签的 **Cloudflare Access JWT**（`internal/auth/access.go`：RS256、aud、iss、exp/nbf，JWKS 缓存）或（若 `token_fallback` 开启）**外链 `?token=`**（32 位 base32，内存 TTL）。
  - cloudflared 携带的 `host:tunnel` 凭据**只证明回源来自本机隧道进程**，不得绕过远程 CF Access/外链 token 校验；两者是 AND 关系（隧道路径需要 tunnel 凭据 + 远程用户凭据）。
  - 外链 `?token=` 同样做访问日志/事件/错误信息脱敏，不得记录 token 值。
  - `token_fallback=false` 且 Access 未启用/验签失败 ⇒ 外网请求一律 401（deny-by-default 保留）。
  - 内网/LAN 不再因 `IsInternalRequest` 放行；M0-8 保留 LAN 直连（默认全接口）但必须外链 token / CF Access，匿名 401；`pieqi.server.listen_addr` 可显式设为 `127.0.0.1` 收口回环；内部 `LocalURL`/hook/health 统一 `127.0.0.1`。
- **凭据位置**：Access 的 team_domain/audience/JWKS URL 在宿主配置（视为宿主私有配置，进 deny-read/write）；外链 token 仅进程内存；CF Access JWT 由浏览器持有、源站验签。

### 4.4 cloudflared

- **调用链**：宿主 `TunnelManager` 启动 cloudflared 子进程，向本机端口回源。
- **目标认证**：
  - 宿主为隧道生成/派生 `host:tunnel` 角色凭据，经**环境变量**传给 cloudflared 启动链（不走命令行参数，避免进程列表泄漏；不写入任务/沙箱 env）。
  - cloudflared 回源必须携带该凭据。**M0-2b 实施前先确认可行形态**（cloudflared origin header 能力 / 本机反向代理 / 回环认证适配器）并记录选型；无论哪种，源站校验 tunnel 角色且远程用户凭据仍必须有效。
  - M0-2b 验收必须包含「无远程凭据的 tunnel 请求返回 401/403」用例（tunnel 凭据单独存在不得放行）。
  - 源站不得把「带 tunnel 凭据」当作内网身份；若 tunnel 请求没有有效 CF Access/外链 token，直接 401/403。
- **凭据位置**：`host:tunnel` 仅内存/env；cloudflared 的 `TUNNEL_TOKEN` 现有仓外文件/环境变量规则保留（宿主私有）；均不进沙箱。

### 4.5 自重启健康检查

- **调用链**：宿主自重启编排 `waitServing` 轮询 `GET http://127.0.0.1:<port>/ready`。
- **目标认证**：`/ready` 不再匿名；宿主进程用内存派生的 `host:health` 凭据（或一次性启动探活 token）在请求头携带；服务端校验后返回 200。`/ready` 不授予业务能力，只做就绪探活。
- **迁移**：`cmd/pieqi/reload_restart.go` 的 `waitServing` 注入凭据读取函数；测试覆盖无凭据 401、带 health 凭据 200；不绑定固定端口/e2e 在隔离端口。

### 4.6 hook 回连

- **调用链**：`pieqi pre-tool-use` 子进程（print 路径）→ `POST /internal/hook`，同步阻塞等待人类决策。
- **目标认证**：
  - 宿主为每个 print 路径 Attempt 生成独立 `hook:<attempt>` token（独立随机值，不是 `HOST_MASTER` 派生，避免主凭据暴露）；经环境变量传给 hook 子进程（仅该子进程 env）；不落盘、不进配置文件、不进沙箱。
  - 服务端只从 token 绑定 `TaskID+Attempt`；请求体 task_id 若与 token 不一致拒绝；无/错/跨任务/重放 token 拒绝。
  - token **create-only**：只允许创建待决策请求，不得 resolve/decide；resolve 只认宿主凭据。保留同步阻塞等待与超时 deny。
  - 仅 print 路径使用 hook；ACP 权限走 `session/request_permission`，不接入 hook；sdk-bridge 走自身 canUseTool 审批路径（沙箱模式下按 M1-7 拒绝 unsupported transport）。
- **迁移**：M0-2b 提供宿主凭据与鉴权基础设施；M0-4 实现 hook token create-only、pending 隔离与重放拒绝。

### 4.7 本地 CLI

- **调用链**：`pieqi` CLI / 脚本（本机管理员操作）→ `http://127.0.0.1:<port>/api/*`。
- **目标认证**：CLI 从宿主私有凭据存储读取 `host:admin`（Windows 下经 DPAPI/仅当前用户 ACL；同一 OS 用户可读，沙箱受限令牌/SID 不可读），在请求头携带 Bearer 凭据；不提供匿名 loopback。`pieqi pre-tool-use` 子命令使用 §4.6 的 hook token 而非 admin 凭据。
- **凭据位置**：同 §3；CLI 不缓存到仓库/任务目录/环境变量。

## 5. 鉴权落点（M0-2b 实施清单）

1. **凭据存储**：`internal/auth/host_credential.go`（或 core 层）实现生成/加载/角色派生/常量时间校验；文件 ACL 仅宿主用户；不打印值；测试用 `t.TempDir()`，不写真实 `~/.pieqi`。
2. **中间件**：
   - `ExternalAuthMiddleware` 移除「内网直接放行」：先校验 `host:<role>`（按路径映射角色），再校验远程 CF Access/外链 token；tunnel 角色只作附加证明，远程请求仍需用户凭据。
   - 路径权限表（M0-2b/M0-3 已按此实现）：`/api/admin/*`、`/api/auth/bind|unbind`、`/api/larkreg/*`、`/api/bots` 写接口等管理/绑定类只接受 `host:admin`（或本机 admin 会话 cookie）；`PATCH /api/settings`（`spawn_overrides` 已禁）、`POST /api/tasks/:id/intervene` 与其他业务 `/api/*` 允许 `host:admin`/本机 admin 会话或已认证人类远程（CF Access JWT / 外链 `?token=`），loopback 匿名、`host:health`、`host:tunnel`、hook token 一律拒；`/ready` 仅 `host:health`；`/internal/hook` 仅 `hook:<attempt>` create-only。
   - `BindOpGateMiddleware` 保留「仅本机」语义但叠加凭据校验（loopback 不再自动通过）。
   - `debug_skip_all_auth` 仅开发显式配置，审计标记；生产 doctor 告警。
3. **本机 UI/PWA**：一次性 bootstrap 路由 + HttpOnly 会话 cookie；前端同源 cookie 鉴权；PWA 过期重新 bootstrap；不影响远程 `?token=` 流程。
4. **自重启**：`waitServing` 带 `host:health` 头；测试无凭据 401、有凭据 200。
5. **cloudflared**：启动链注入 `host:tunnel`（env，不落 argv）；回源携带；远程 CF Access/外链 token 校验保持强制；tunnel 凭据不得绕过远程校验。
6. **CLI**：读取宿主凭据存储并携带 Bearer；`pre-tool-use` 使用 hook token。
7. **IM**：确认无匿名 loopback HTTP；管理员绑定/渠道凭据仅宿主可读；必要时经宿主内部调用或带 admin 凭据。
8. **测试**（定向）：
   - `go test ./internal/auth ./internal/api`：loopback 匿名 mutation 全部 401/403；本机 UI bootstrap/cookie、CLI、cloudflared tunnel 凭据、health、hook 各自通过；CF Access JWT 与外链 token 回归；**无远程凭据的 tunnel 请求 401/403**；跨角色拒绝（health 不能调 admin，hook 不能 resolve）；URL `?token=`（bootstrap/外链）不出现在访问日志/事件/错误信息。
   - 沙箱读凭据路径否定探针在 M2/M5 doctor 阶段补齐（真机）。
   - 所有测试临时目录，不写真实用户目录；不绑定 3000 端口、不跑 e2e。

## 6. 兼容性、迁移顺序与风险

- **迁移顺序**：M0-2b 先落凭据基础设施与中间件（含本地 UI bootstrap / CLI / health / cloudflared 适配），再接 M0-3（intervene 自批）与 M0-4（hook token create-only）。M0-2b 未完成前，M0-3/M0-4 不依赖「匿名 loopback」假设。
- **不锁死自己**：宿主启动器/CLI 是恢复通道；`debug_skip_all_auth` 仅开发；外链 token 兜底在 Access 未配置时保留；Access-only 模式按现有开关。
- **配置/文档**：`config.example.yaml`、`README.md`、`docs/security-hardening.md` 同步更新「loopback 匿名拒绝」「宿主凭据角色」「cloudflared 不绕过远程校验」；旧「内网放行」描述标注已被 M0-2b 取代。
- **风险与未决（M0-2b 前需确认实现细节）**：
  1. cloudflared 回源携带 tunnel 凭据的传输形态（origin header 能力/本机反代/适配器）需在 **M0-2b 实施前**确认可行并选型，验证不泄漏到日志；硬约束不变：不得绕过远程 CF Access/外链 token，且无远程凭据的 tunnel 请求必须 401/403。
  2. 本机 UI/PWA 的 bootstrap 入口与用户习惯（直接打开 localhost 书签）需要产品确认提示方式；PWA 会话 cookie 生命周期需与隧道 token 轮换解耦。
  3. Windows 凭据存储采用 DPAPI 还是纯 ACL 文件，M0-2b 实现时定；两者都必须满足「沙箱读必须失败」的 doctor 否定探针；M2-0 已确认 denyRead 可用（`deny_read_supported: true`，2026-12-16 口径见 `docs/notes/sandbox-m0-decisions.md` §14.3），按显式 deny-read 落地，内存/管道仅作能力失效备选。
  4. `host:admin` 同时覆盖本机 UI/CLI/管理 API；是否进一步拆分只读/管理角色留待后续（v1 最小角色：admin/tunnel/health/hook）。
  5. 沙箱进程与其他同用户进程共享内存/env 的隔离不在本票承诺内（per-Attempt OS 主体推迟）；但宿主凭据不得进入沙箱 env/可读路径。
- **验收出口**：M0-2b 完成时 `go test ./internal/auth ./internal/api` 绿；loopback 匿名 mutation 被拒；本机 UI/CLI/cloudflared/自重启/hook 回连凭据路径可用；CF Access/外链 token 回归通过；G5/G6 预检具备基础。

## 7. 一页清单（评审签收用）

| 调用方 | 认证凭据 | 凭据位置 | loopback 匿名 |
|---|---|---|---|
| 本机 UI/PWA | 一次性 bootstrap → HttpOnly 会话 cookie（`host:admin`） | 宿主内存 + 浏览器 cookie | 拒 |
| 飞书/IM | 飞书渠道签名/加密 + 管理员绑定 | 宿主私有配置/绑定文件 | 不适用（非 HTTP） |
| CF Access/外链 token | 源站验签 JWT / 外链 `?token=` | Access 配置宿主私有；token 内存 | 拒 |
| cloudflared | `host:tunnel`（env）+ 远程用户凭据 | 仅内存/env | 拒（无远程凭据也拒） |
| 自重启健康检查 | `host:health` | 仅宿主内存 | 拒 |
| hook 回连 | `hook:<attempt>` create-only（env） | 宿主内存 + hook 子进程 env | 拒 |
| 本地 CLI | `host:admin`（从宿主私有存储读取） | OS ACL/DPAPI 宿主私有 | 拒 |

## 8. M0-2b 完成状态 / 未接线条目

本批（M0-2b）已落地宿主凭据存储/角色派生、loopback 匿名拒绝、路径角色化、bootstrap+HttpOnly 会话 cookie、URL `?token=` 日志脱敏、`/ready` health 凭据与 `waitServing` 携带 health 凭据、hook token create-only 接入（M0-4）。以下为**尚未接线 / 部署前置**，不得宣称已关闭：

1. **cloudflared 回源携带 `host:tunnel` 的 header/适配器尚未接线**：当前仅通过 env `PIEQI_TUNNEL_CREDENTIAL` 注入占位，源站校验逻辑已实现并有单测（`host:tunnel` 单独不替代远程凭据；无远程凭据的 tunnel 请求 401/403）。上线前必须补齐实际回源 header/本机反代/适配器形态，并完成「无远程凭据的 tunnel 请求 401/403」真机验收。
2. **本机 UI/PWA 启动器尚未接线**：一次性 bootstrap code 路由/换 cookie/会话鉴权与 Secure 条件已实现，但当前需要宿主侧调用 `HostSessionStore.IssueBootstrap` 生成 code 并打开 `?token=`；由 `start.bat`/托盘/CLI 自动发放 bootstrap code 的启动器仍是后续项。
3. **Windows 凭据文件保护不足**：当前 `os.Chmod 0600` 在 Windows 上不等于显式 ACL/DPAPI；主凭据文件仅依赖父目录继承 ACL（仅当前用户目录），未显式拒绝沙箱 SID。在 **M2-11 沙箱内读凭据路径必须失败的否定探针**通过前，不得宣称「秘密读隔离」已成立；后续需显式 ACL 或 DPAPI 加固（M2-0 若证明 denyRead 不可用则回退为仅内存/管道不落盘）。
4. **`authStatus` 身份回显仍按 `IsInternalRequest` 判断**：该路由已要求凭据，但回显绑定身份的条件尚未改为 host:admin/会话角色判断，后续收紧（避免把 loopback 当内网回显）。
