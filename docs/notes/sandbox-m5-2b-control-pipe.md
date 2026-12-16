# 沙箱 v5 M5-2b：命名管道控制面原型 + DACL 拒绝沙箱 + 对端令牌校验 + 服务端约束

- 状态：已实现（仅本地分支 `m5-2b` 提交，不 push、不打 tag）。
- 分支/基线：`m5-2b`，从 `2b891e4`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-m5-2b`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-2b 定义）、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m5-0b-contract-spike.md`、`docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-landing.md`。
- 2026-12-16 补充（分支 `m5-fixes`）：真实 `srt-sandbox` 控制面拒绝探针已落地并通过，见 `docs/notes/sandbox-m5-2b-real-probe.md`。
- 范围：`sandboxd/controlpipe` 控制面原型与安全边界——每用户/session 唯一命名管道、带显式沙箱拒绝 ACE 的 DACL、对端进程令牌校验、服务端帧/超时/严格 JSON/去重/并发约束、与 `sandboxd/contract` 的 hello / LeasePlan revision 握手集成、最小 `Dial` 客户端；**不实现** M5-2a 生命周期、M5-3 安装器、真实 ACL/srt-win 物化、真实后台服务、`resolve`/`selftest`/`exec` 业务。`sandbox.enabled` 默认仍 `false`。

## 1. 代码布局

```text
sandboxd/controlpipe/
  codes.go, config.go, peer.go, server.go, session.go, handlers.go   平台无关逻辑/契约集成
  win_pipe.go        Windows 命名管道创建/监听/连接/关闭/Dial（overlapped I/O）
  win_stream.go      Windows overlapped 流（读写 + 截止时间 + CancelIoEx）
  win_dacl.go        SID 规范化/账户解析/SDDL/SecurityDescriptor 构建与 DACL 解析
  win_peer.go        进程令牌检查（PID -> OpenProcessToken -> SID/组/受限 SID/完整性/提权）
  stub.go            !windows 构建 stub（返回 ErrUnsupported，不伪造能力）
  *_test.go          纯函数单测 + Windows 真实命名管道本地回环测试
```

- 独立 module `github.com/chenys101/pieqi/sandboxd`，只依赖标准库与同 module `contract`；未改根 module 生产接线（根 `go.mod` 既有 `replace ... => ./sandboxd` 不变；生产代码尚未 import `controlpipe`）。
- 非 Windows 可交叉编译（`GOOS=linux go build ./...` 通过）；`NewServer` 仍可做纯配置校验，`Start`/`Dial` 返回 `ErrUnsupported`。

## 2. 命名管道命名与创建

- 前缀 `\\.\pipe\`（仅本机管道），控制面名 `pieqi-sandboxd-<sessionID>-<userSID-SHA256前8字节hex>-<nonce>`。
- `PipeNameFor(userSID, sessionID, nonce)`：用户 SID 必须为合法 SID；`nonce` 仅允许 `[A-Za-z0-9_-]`、长度 16..64；同用户/同 session 不同 nonce 不同名，跨用户/跨 session 摘要不同避免碰撞与全局可猜测。
- `GeneratePipeName(userSID, sessionID)`：128-bit `crypto/rand` nonce。`GenerateDefaultPipeName(userSID)`：取当前 Windows session（`ProcessIdToSessionId`）再生成。
- `ValidatePipeName`：必须 `\\.\pipe\` 开头、长度 ≤256、后缀非空且不含额外 `/`、`\`（管道内名）、控制字符。
- 创建参数（`CreateNamedPipeW`）：`PIPE_ACCESS_DUPLEX | FILE_FLAG_OVERLAPPED`；pipe mode `PIPE_TYPE_BYTE | PIPE_READMODE_BYTE | PIPE_WAIT | PIPE_REJECT_REMOTE_CLIENTS`（**拒绝远程客户端**）；`nMaxInstances = MaxConnections+1`（上限 255），服务端另做并发计数；缓冲区 64 KiB。
- 监听/接受：首个监听实例在 `Start` 返回前同步创建；每连接一个实例、overlapped `ConnectNamedPipe`，通过 stop 事件唤醒实现优雅关闭；`Close` 关闭 pending 实例/停止监听并 `Cleanup` 释放安全描述符/事件。
- 客户端 `Dial(pipeName, timeout)`：`CreateFileW`（overlapped、读写）连接，遇 `ERROR_PIPE_BUSY`/`FILE_NOT_FOUND`/`PATH_NOT_FOUND` 用 `WaitNamedPipeW` 等待至超时；测试与最小调用方使用。

## 3. DACL（显式拒绝沙箱 SID，禁止宽泛主体）

- `SecurityConfig{UserSID, SandboxSIDs, SandboxAccounts}`：
  - `UserSID` 为空时在 Windows 上取当前进程令牌用户 SID；显式配置必须为合法 SID。
  - `SandboxSIDs` 支持配置注入（不硬编码机器 SID）；`SandboxAccounts` 在 Windows 上经 `LookupAccountNameW` 解析为 SID 后与注入项合并、按大写去重。
  - `ValidateSecurityConfig`：至少一个沙箱 SID；全部 SID 词法校验；禁止沙箱 SID 等于当前用户/SYSTEM/Administrators/Everyone/Users/Anonymous/Authenticated Users（防止配置误伤/DACL 失效）。
- `BuildSDDL` / `BuildSecurityDescriptor`：
  - owner = 当前用户 SID；
  - **保护 DACL（`D:P`）**，不继承父容器上的 `Authenticated Users:(I)(M)` / `Users:(I)(RX)` 等宽泛 ACE；
  - 显式 deny `(D;;GA;;;<sandboxSID>)`（每个沙箱 SID 一条，位于 allow 之前）；
  - 仅允许当前用户、`SYSTEM`（`S-1-5-18`）、`BUILTIN\Administrators`（`S-1-5-32-544`）；
  - 生成后再次校验 SDDL 的每条 allow ACE，若出现 `Everyone/Users/Anonymous/Authenticated Users`（全 SID 或别名）直接报错。
  - 通过 `ConvertStringSecurityDescriptorToSecurityDescriptorW` 构造，`CreateNamedPipeW` 的 `SECURITY_ATTRIBUTES` 传入；描述符在内核对象上生效后可释放。
- `Inspect()`：`GetSecurityDescriptorDacl`/`GetSecurityDescriptorControl`/`GetSecurityDescriptorOwner`/`GetAce` 遍历真实二进制 ACL，返回 owner、allow/deny SID 列表、`Protected` 标志与 SDDL 字符串；测试据此断言 owner/allow/deny/无宽泛主体，而不是只看构造输入。
- 已测：当前用户真实 `Dial` 连接并握手成功；DACL 解析含沙箱 deny、allow 恰为 3 项、无 Everyone/Users/Anonymous/Authenticated Users、保护标志为真。
- 已补真机探针（2026-12-16，分支 `m5-fixes`）：`sandboxd/controlpipe/m5_2b_real_windows_test.go`（显式门 `PIEQI_M5_2B_RUN_REAL_PROBE=1`）启动真实控制面 server，当前用户 Dial+hello 成功，真实 `srt-sandbox` 经 `srt-win exec` 连接被 DACL 拒绝（`UnauthorizedAccessException` / `0x80070005`），清理后 `persistent_grants.state=none`/`profile_grant.state=none`。命令、原始输出与残余风险见 `docs/notes/sandbox-m5-2b-real-probe.md`。默认单测仍不调用真实 srt-win，DACL 二进制解析 + 注入对端身份单测保持。

## 4. 对端令牌校验

- 流程（不调用 `ImpersonateNamedPipeClient`，避免遗留线程模拟状态）：
  1. 接受连接后 `GetNamedPipeClientProcessId` 取 client PID；
  2. `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid)`；
  3. `OpenProcessToken(TOKEN_QUERY)`；
  4. `GetTokenInformation` 取 `TokenUser`、`TokenGroups`、`TokenRestrictedSids`、`TokenIntegrityLevel`、`TokenElevation`；
  5. 构造 `PeerIdentity`，由纯函数 `ValidatePeer(id, policy)` 判定。
- 策略（`PeerPolicy`）：
  - 必须与 `ExpectedUserSID` 同用户（默认当前用户 SID，空则拒绝）；
  - 用户 SID/组 SID/受限 SID 均不得等于任何 `SandboxSIDs`（覆盖 `srt-sandbox`/`sandbox-runtime-users` 等配置注入 SID）；
  - 完整性 RID 不得低于 Medium（`0x2000`，可配置 `MinIntegrityRID`；0/未知/低完整性拒绝）；
  - 默认拒绝比服务端更高权限的对端：client `Elevated` 且 server 非 elevated，或 client 完整性高于服务端；`AllowHigherPrivilege=true` 可放开；
  - `RejectElevated`/`RejectAdmin` 可显式收紧；`TokenGroups` 中启用且非 deny-only 的 Administrators 记为 `Admin`。
- 失败处理：任何检查错误（进程已退出 `OpenProcess` 失败、令牌读取失败、注入检查器错误）或策略拒绝 → **静默关闭连接**（不向未授权对端返回策略细节），不计入会话。
- PID 复用/进程退出/模拟：
  - 进程退出：`OpenProcess`/`OpenProcessToken` 失败并关闭连接（fail-closed）；
  - PID 复用：`GetNamedPipeClientProcessId` 与 `OpenProcess` 之间存在窄时间窗，复用为同用户进程时仍受后续同用户/非沙箱/完整性/提权校验约束；无更强的 pipe 客户端身份 API 前作为残余风险记录；
  - 不使用 `ImpersonateNamedPipeClient`，无 impersonation token 泄漏面；服务端仅查询令牌摘要，不读取对端内存/env。

## 5. 服务端约束与契约集成

- 传输帧：4 字节大端长度 + JSON（与 `contract.WriteFrame/ReadFrame` 同格式）；服务端用自带 `readFrameLimited` 先检查长度再分配，单帧上限 `MaxFrameBytes`（默认 256 KiB，硬上限 `contract.MaxFrameBytes` 1 MiB）；空帧/截断/超限拒绝。
- 超时（overlapped I/O + 事件等待，超时 `CancelIoEx`）：`HandshakeTimeout`（默认 5s，首条消息前）、`ReadTimeout`（默认 10s，覆盖帧头+载荷整帧，含慢客户端分片发送）、`WriteTimeout`（默认 5s）。超时返回 `timeout` 后断开。
- 严格 JSON：`contract.UnmarshalMessage` + `DecodePayloadStrict`（拒绝未知字段、尾随 JSON、非法信封）。
- 握手：首条消息必须是 `hello`（否则 `handshake_required` 并断开）；`contract.NegotiateHello` 做 `{min,max}` 区间求交与 feature flags 协商，校验 payload `request_id` 与信封一致；失败返回 `hello_result`（`OK=false` + 错误）并断开。协商成功后可处理：
  - `lease_plan_apply`：严格解码 `ApplyLeasePlanRequest`，经 `contract.ApplyLeasePlanState` 维护服务端 `AppliedLeasePlanState`（`revision` 单一真相 + 同 revision 内容摘要冲突拒绝 `stale_revision`；新连接保留已应用 revision/摘要）。返回 `lease_plan_apply_result`（`applied_revision` + `plan_digest`）。
  - `validate_write`：严格解码 `ValidateWriteRequest`，用服务端 `AppliedRevision` + `ForbiddenPaths` 构造 `ServerView` 调 `contract.EvaluateValidateWrite`（纯校验，不执行任何文件写入/不打开/不创建路径）；返回 `validate_write_result`。租约外/`.git`/服务端 Forbidden 路径/过期 revision 全部结构化拒绝。
  - `info`：返回版本/契约版本/Backend/Profile 的最小只读响应。
  - `resolve`/`selftest`：返回 `unsupported_operation`（不伪造实现）；`exec`/`exec_frame`：返回 `exec_not_allowed`（无执行通道）；`kill`/`destroy`/`events`/`events_ack` 等未实现操作返回 `OperationResult` + `unsupported_operation`；**没有任何任意路径写 API**。
- 请求 id 去重：每会话 FIFO 窗口（`MaxRequestIDs`，默认 1024，逐出最旧）；重复 `request_id` 返回 `duplicate_request`，会话仍可用；新连接为新会话（去重状态随连接清理）。
- 并发限制：`MaxConnections`（默认 8，范围 1..64）；达到上限的新连接在握手前收到 `too_many_connections` 并断开；活跃连接数由 `Server` 互斥计数维护，连接断开/会话结束清理。`Server.Stop` 信号 stop 事件、关闭监听与全部活跃连接、等待会话 goroutine 退出并释放 SD/事件；重复 Stop 幂等；`Start` 只能成功一次。
- 连接断开清理：每连接会话状态（握手状态、协商结果、request_id 去重窗口）在 goroutine 退出时丢弃，连接句柄关闭，活跃计数回落；服务端已应用 LeasePlan 状态属于服务端单一真相，跨连接保留（文档与测试均固定此语义）。
- 错误码（稳定）：
  - 传输/控制面新增：`timeout`、`too_many_connections`、`duplicate_request`、`handshake_required`（定义在 `controlpipe/codes.go`，不修改 M5-1 冻结的 `contract` 错误码集合）。
  - 复用 `contract` 冻结码：`invalid_request`、`protocol_error`、`frame_too_large`、`version_incompatible`、`unsupported_feature`、`unsupported_operation`、`snapshot_not_supported`、`stale_revision`、`identity_mismatch`、`out_of_lease`、`forbidden_path`、`forbidden_git_pointer`、`exec_not_allowed` 等。
  - 信封/协议级错误（版本不匹配、快照、未知 kind、坏 JSON、空/超大帧、超时、重复 id）通过 `contract.Message.error` 返回；业务响应错误在对应结果 payload 的 `error`/`rejection` 中返回（如 `HelloResponse.error`、`ApplyLeasePlanResponse.error`、`ValidateWriteResult.rejection`）。信封级错误后断开连接（重复 id 与严格 payload 错误除外，会话可继续）。

## 6. 测试与结果

运行命令：

```bash
cd sandboxd && go test ./... -count=1
# 非 Windows stub 编译检查（不运行）
GOOS=linux GOARCH=amd64 go build ./...
```

Windows 本机真实命名管道本地回环（不安装服务、不改系统服务/账户/ACL；每个测试生成唯一 pipe 名，结束由 `Stop`/`t.Cleanup` 关闭清理，无残留进程/服务）：

| 测试 | 覆盖 |
|---|---|
| `TestValidateSecurityConfigAndSID` / `TestValidatePeer` | SID 词法/宽泛主体拒绝；对端策略正反例（同用户、异用户、沙箱用户/组/受限 SID、低完整性、elevated 跨权、admin 策略、AllowHigherPrivilege） |
| `TestPipeNameGeneration` / `TestWindowsDefaultPipeNameAndStartTwice` | 同 session/用户下随机唯一、跨用户/session 不碰撞、非法 nonce/pipe 名拒绝、默认 session 管道名 |
| `TestNewServerValidation` / `TestReadFrameLimited` | 配置边界校验（帧上限/并发/请求窗口/缺沙箱 SID）；空帧/超限/截断帧 |
| `TestWindowsDACLContainsSandboxDenyAndNoBroadAllow` | 真实 SD 构造与二进制 DACL 解析：owner=当前用户、protected、allow 仅 user/SYSTEM/Administrators、显式 deny 沙箱 SID、无 Everyone/Users/Anonymous |
| `TestWindowsPipeConnectHandshakeInfoAndStop` | 当前用户真实 `Dial` 连接、hello 协商（版本/feature/backend）、info、连接断开清理、Stop 后管道移除与幂等 Stop |
| `TestWindowsLeasePlanRevisionHandshakeAndValidateWrite` | rev1 应用/幂等重试/同 revision 内容冲突/expected 不匹配/低 revision 拒绝/rev2/rev3；`validate_write` 租内通过、租外、`.git`、服务端 Forbidden 路径、stale revision |
| `TestWindowsDuplicateRequestAndStrictPayloadAfterHandshake` | 重复 `request_id` 拒绝且会话沿用；严格 JSON 未知字段拒绝且会话可用 |
| `TestWindowsUnsupportedOperationsRejected` | `resolve`/`selftest`/`exec`/`kill` 结构化拒绝，无任意写/执行通道 |
| `TestWindowsSessionStateCleanupAndServerLeaseStatePersists` | 断开后活跃连接清零、新连接需重新握手、去重状态按会话隔离；服务端已应用 revision 跨连接保留 |
| `TestWindowsHandshakeRequiredAndStrictHello` | 首条非 hello 拒绝、hello 严格 payload、payload/信封 request_id 不一致拒绝 |
| `TestWindowsEnvelopeErrorsAndOversize` | 版本不匹配、snapshot、未知 kind、坏 JSON、空帧、超大帧错误码与断开 |
| `TestWindowsPeerTokenRejectionInjected` | 注入对端身份：异用户/沙箱用户/沙箱组/受限 SID/低完整性/空用户/检查失败均静默断开并清理；合法注入通过 |
| `TestWindowsTimeoutsProtectAgainstSlowClients` | 握手超时、空闲读超时、分片帧超时（慢客户端保护） |
| `TestWindowsConcurrencyLimitAndDisconnectCleanup` | 并发上限前拒绝 `too_many_connections`、断开释放槽位、Stop 关闭空闲握手连接并清理 |
| `TestRealWindowsControlPipeSandboxDenied_Gated`（显式门） | 真实 srt-sandbox 进程经 srt-win exec 连接控制管道被 DACL 拒绝；当前用户连接/hello 正例；grant→exec→revoke/restore/forget 清理与状态核验（默认 skip，不依赖真机） |

结果：`cd sandboxd && go test ./... -count=1` 通过（`contract`/`controlpipe` ok，`cmd/sandboxd`/`version` 无测试文件）；`GOOS=linux GOARCH=amd64 go build ./...` 通过。

## 7. 未决 / 后续

- **真实 `srt-sandbox` 客户端否定探针**：已在分支 `m5-fixes`（2026-12-16）用真实 `srt-win exec` 沙箱进程完成，结果见 `docs/notes/sandbox-m5-2b-real-probe.md`（DACL 拒绝：`UnauthorizedAccessException` / `0x80070005`；服务端未观察到连接；清理状态 none）。真实沙箱令牌的 `PeerInspector` 路径仍由注入单测覆盖（真机连接在 CreateFile 即被 DACL 拒绝，未触达服务端令牌校验）。
- **M5-2a 生命周期协作**：本批不实现每用户后台进程/登录自启/显式同意/卸载升级停止；M5-2a 启动 `controlpipe.Server` 时需提供本机实际沙箱 SID（或账户名）、生成每用户/session 管道名、在退出时 `Stop` 并确保顶层服务无 LocalSystem 守护。
- **M5-3 安装器 ACL 落盘**：本批 DACL 是进程创建命名管道时按配置物化；安装器/配置如何持久化沙箱账户/SID 与实际 SID 解析（以及升级/repair/reaper）留 M5-3；不得把测试 SID 硬编码进安装器。
- **与 fs-helper 关系**：M2-8 的 `fs-helper` 是独立子进程 stdin/stdout 窄 IPC（同句柄校验/写）；本控制面管道不是文件写通道，只处理 hello/LeasePlan revision/validate_write 校验/ info；`ValidateWrite` 只返回校验结果，不执行实际写入，同句柄写归属仍未决（不伪造 `FileIdentity`）。
- **PID 复用残余风险**：见 §4；当前无更强的 pipe-client 身份绑定 API，需要后续在真机/新 API 下评估。
- **其他**：`resolve`/`selftest`/实际 `Exec`、Events/审计持久化、多用户命名空间隔离、真实 `sandbox.enabled=true` 接线均未在本批实现；`sandbox.enabled` 默认仍 `false`。

## 8. 红线声明

- 仅修改本 worktree `D:/code/go/pieqi-v5-m5-2b`（分支 `m5-2b`）并本地 commit；未 push、未打 tag。
- 未改主 worktree `D:/code/go/pieqi-v5`、未改 `D:/code/go/pieqi`、未切主分支、未与其他并行 worktree 冲突。
- 未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未写真实 `~/.pieqi`（`PIEQI_HOME`）；未绑 3000/未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令；未安装/启动/停止后台服务；未改系统账户/注册表/防火墙/计划任务；`sandbox.enabled` 默认仍 `false`。
- 未实现 M5-2a 生命周期/M5-3 安装器；临时目录均已清理（测试仅用系统临时目录/唯一命名管道并关闭）。
