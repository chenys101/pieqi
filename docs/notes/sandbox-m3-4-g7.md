# 沙箱 v5 M3-4（G7）：宿主代写入口统一经 fs-helper 同句柄服务

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 基线：`e9f75dd`（分支 `sandbox-v5`）；本票新增/修改：
  - `internal/sandbox/fshelper_service.go`（新增 `FsHelperService` / `StartFsHelperTaskFilesystem`）
  - `internal/sandbox/fshelper_protocol.go`、`fshelper_server.go`、`fshelper_process.go`、`task_fs.go`
  - `internal/core/sandbox_task_fs.go`（`SandboxFSProvider`/配置工厂、生命周期、helper-backed 强制校验）
  - `internal/core/checkpoint.go`、`task_runner.go`（provider 注入与终态/取消回收）
  - 测试：`internal/sandbox/fshelper_service_test.go`、`internal/core/sandbox_provider_m3_4_test.go`、`cmd/pieqi/fshelper_real_test.go` 及既有 M2-9 沙箱测试改为 helper-backed/真实 helper 子进程
  - 文档：`docs/notes/sandbox-host-write-inventory.md`（G7 逐项标注）、本文件
- 红线：未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未覆运行二进制、未写真实 `~/.pieqi`（测试仅 `t.TempDir()`）、未改 `D:\code\go\pieqi`、未绑 3000、未跑 e2e、未 `git push`；`sandbox.enabled` 默认仍 `false`，非沙箱路径行为不变；未执行真实 srt-win/MCP/机器级命令。

## 1. G7 口径与 M0-5 区分

- G7（v5 冻结）：所有宿主代写入口（ACP `fs/write_text_file`、`hook_settings`、checkpoint/rewind 目标工作区写入、agent 私有配置写入、需求/项目 worktree 管理面写入及全仓 `os.WriteFile/os.Rename/os.Remove` 盘点收口）统一走 Filesystem Service → 同一 `LeasePlan` → 校验并写入；同一句柄校验并写入（最终路径/卷 ID/文件 ID，不跟随 reparse）；由独立 `fs-helper` 子进程以 per-Attempt 受限令牌执行，不暴露任意路径写 API。
- **M0-5 只是临时防线（`EvalSymlinks`/最终路径形态校验），不计入 G7 关闭**：本票沙箱 ACP 写入口仍保留 `FsPathGuard.ResolvePath` 作为路径形态预检/兜底，但真正授权与同句柄写入只由 fs-helper 完成；M0-5 本身不构成关闭依据。
- 本票目标：可注入 provider/工厂 + 5 类入口完整接线 + helper 子进程边界与失败矩阵测试 + 盘点文档；生产持久化/真实 srt-win 真机门见 §8。

## 2. fs-helper 客户端/服务适配器（A）

### 2.1 窄协议（M2-8 基础上扩展，仍无任意路径写 API）

- `fshelper_protocol.go` 操作集合：`validate_write`、`write_file`、`put_file`、`create_file`、`delete`、`rename`、`ensure_dir`。
  - `put_file` / `ensure_dir` 为 M3-4 补齐的租约绑定窄操作（对应 `FilesystemService.PutFile`/`EnsureDir`）；请求仍必须携带 `LeasePlan + LeaseID + Operation + RequestedPath`（`rename` 必带 `DestinationPath`）；严格 JSON 解码继续拒绝未知字段（`principal`/`acl`/`path` 等）。
  - 实现在 `fshelper_server.go` 的 `Handle`：所有业务分支直接调用子进程内 `FilesystemService`（默认 `NewFilesystemService()`，Windows 同句柄实现），响应只返回元数据/拒绝，不回传可写句柄；句柄打开/校验/写入/关闭都在 helper 进程内完成。
  - `put_file`/`ensure_dir` 仍经 `ValidateWriteRequest{Plan,LeaseID,Operation,RequestedPath,TaskID,Attempt}` 由 M2-7 `FilesystemService` 做租约/路径/句柄校验；`.git` 指针/元数据仍 `ReasonForbiddenGitPointer` 拒绝。
- 进程环境/令牌沿用 M2-8：`StartFsHelperProcess` 使用 `FsHelperEnv` 最小白名单 env（无 `PIEQI_*`/凭据/代理/PATH/HOME），支持 `FsHelperProcessOptions.Token` 挂 per-Attempt `RestrictedAttemptToken`。

### 2.2 `FsHelperService`（实现 `FilesystemService`）

- 文件：`internal/sandbox/fshelper_service.go`。
- 方法映射：
  - `ValidateWrite` → `validate_write`
  - `WriteFile` → `write_file`
  - `PutFile` → `put_file`（返回 helper 校验后的 canonical path）
  - `CreateFile` → `create_file`
  - `Delete` → `delete`
  - `Rename` → `rename`（带 `DestinationPath`）
  - `EnsureDir` → `ensure_dir`
- 失败处理：helper 业务拒绝原样透传为 `*FsRejection`（补全 RequestedPath/LeaseID/Operation）；协议错误保留 `protocol_error`；进程崩溃/EOF/超时/已关闭统一 `*FsRejection{Code: fs_helper_unavailable}`；**任一次传输/协议错误后服务永久标记 broken 并关闭客户端/回收进程，后续调用持续 fail-closed，不降级同进程/裸写**。
- 超时：`FsHelperClient.Call` 支持上下文/超时；超时/取消时中止当前请求（Kill 子进程/关闭流解除阻塞）并返回错误，由服务 fail-closed。`FsHelperService` 可配置 `CallTimeout`。
- `FsHelperBacked() bool` 标记；`TaskFilesystem.IsFsHelperBacked()` 仅当 service 实现该标记且为 true 时为 true；`TaskFilesystem.Close()` 调用服务 Close 回收进程/令牌；`StartFsHelperTaskFilesystem` 启动子进程并返回 helper-backed `TaskFilesystem`。

### 2.3 可注入 provider/工厂与生命周期

- 文件：`internal/core/sandbox_task_fs.go`。
- `SandboxFSProvider` / `SandboxFSProviderConfig`：
  - 配置：`HelperExe/HelperArgs`、`HostEnv`、`CallTimeout`、`TokenFactory`（nil 默认 `NewRestrictedAttemptToken`；失败 fail-closed）、`PlanFor(task) (sandbox.LeasePlan, error)`、`BaseDir`/`AuthorizedReparsePaths`/`Forbidden`。
  - `ForTask`/`TaskFilesystemFor`：按 `(TaskID, Attempt)` 缓存，同一 Attempt 的后续写共享同一 helper 子进程；缺 helper 可执行文件/缺 `PlanFor`/`PlanFor` 失败/令牌失败/启动失败一律返回 nil/error（fail-closed）。
  - `CloseTask(taskID)`：回收该任务所有 Attempt 的 helper 进程（幂等）；`Close()` 回收全部；再次写入会按需重启新 helper。
  - `Provider()` 适配既有 `SetSandboxFilesystemProvider` 签名；新增 `SetSandboxFSProvider(p)` 同时接线 provider 与 `CloseTask`。
- 强制 helper-backed：`sandboxTaskFilesystem` 对 provider 返回值检查 `IsFsHelperBacked()`，**直接构造的同进程 `TaskFilesystem`（fake/`NewFilesystemService`）在沙箱模式下被拒绝为 nil**；核心层不再接受同进程 service 旁路。
- 统一注入：
  - `TaskRunner.SetSandboxFSProvider` / `SetSandboxFilesystemProvider`（hook_settings、ACP `SessionConfig.SandboxFS`）
  - `FeedbackStore.SetSandboxFSProvider`（checkpoint/rewind）
  - `RequirementStore.SetSandboxFSProvider`（plan_docs_migrate / requirement_git）
- 生命周期回收：`TaskRunner` 在终态（`completeTask`/`failTask`/`forceFailTask`/`Cancel` 经 `transition` 或直接 Update 路径）调用 `releaseSandboxFS(taskID)` → provider `CloseTask` 回收 helper；尝试开始时的首次 provider 调用（print 路径 `injectHookSettings`、ACP 路径 `ensureACPSession` 注入 `SandboxFS`）即创建该 Attempt helper。非沙箱任务不调用 provider、不启动 helper。

## 3. 五类写入口接线清单（B）

| # | 入口 | 接线路径（沙箱） | 测试（经 fs-helper 断言） | 状态 |
|---|---|---|---|---|
| 1 | ACP `fs/write_text_file`（`internal/agent/acp.go`、`acp_fs_sandbox.go`；`SessionConfig.SandboxFS`） | `TaskRunner.ensureACPSession` → `sandboxTaskFilesystem`（强制 helper-backed）→ `sandboxFileSystemAdapter.WriteTextFile` → `TaskFilesystem.WriteFile` → `FsHelperService.EnsureDir/PutFile` → helper | `internal/core/sandbox_private_config_test.go`（helper 协议 fake 断言 puts/ensures/identity、越界不调服务）；`sandbox_provider_m3_4_test.go`（真实 helper 子进程 + adapter 写 private state）；`internal/agent/acp_fs_sandbox_test.go`（ACP 路由/拒绝/CRLF/私有状态子目录/宿主家目录拒绝）；`TestRealPieqiFsHelperSubprocess` | **已接 fs-helper** |
| 2 | `hook_settings`（`internal/core/hook_settings.go` `WriteHookSettingsViaFS`；`TaskRunner.injectHookSettings`） | 沙箱 `injectHookSettings` → provider → helper-backed `TaskFilesystem.WriteFile`（`.claude` EnsureDir + `settings.json` PutFile）→ helper；缺 provider/失败 `failTask` | `hook_settings_sandbox_test.go`（helper 协议 fake：ensure+put 顺序与内容、拒绝/缺服务/租约外 fail-closed）；`sandbox_provider_m3_4_test.go` 真实 helper 写 settings.json 及崩溃 fail-closed | **已接 fs-helper** |
| 3 | checkpoint/rewind（`internal/core/checkpoint.go` `RewindToTurn`/`RewindFileToTurn`；`FeedbackStore`） | `FeedbackStore.SetSandboxFSProvider` → `TaskFilesystem.WriteFile/Delete` → helper；宿主私有 `<root>/checkpoints` 快照仍租约外原 `os.*` | `checkpoint_sandbox_test.go`（helper 协议 fake 断言 put/delete/租约外零调用/缺 provider fail-closed）；`checkpoint_sandbox_windows_test.go`（真实 helper 子进程真实临时目录落盘与删除） | **已接 fs-helper** |
| 4 | agent 私有配置（`internal/agent/acp_fs_sandbox.go` 状态子目录策略；`internal/agent/acp.go` `sandboxPrivateRoots`/`fsExtraRoots`；`internal/sandbox/env.go` 私有 HOME） | 沙箱 ACP 写任务私有 HOME/agent 配置目录仍经 provider → `SandboxFS` → `TaskFilesystem` → helper；`sandboxWriteAllowed` 仅放行 workDir + 状态子目录/精确状态文件，指令文件拒绝 | `internal/agent/acp_fs_sandbox_test.go`（状态子目录允许/指令文件拒绝/宿主 home 拒绝/CRLF）；`sandbox_private_config_test.go`（helper 协议 fake：私有 HOME 状态写入经服务、租约外拒绝）；`sandbox_provider_m3_4_test.go` | **已接 fs-helper** |
| 5 | `plan_docs_migrate` / `requirement_git` worktree 管理面（`internal/core/plan_docs_migrate.go:149/152`、`internal/core/requirement_git.go:465`） | `RequirementStore.SetSandboxFSProvider` / `ReapRequirementWorktreesWithFS` → helper-backed `TaskFilesystem.EnsureDir/Rename/ValidateDelete/DeleteTree` → helper；缺 provider/越界 fail-closed；非沙箱保留原 `os.*`/git 行为 | `sandbox_worktree_fs_test.go`（helper 协议 fake：EnsureDir/Rename/ValidateDelete/DeleteTree 请求断言、租约外零调用、缺 provider skip）；`sandbox_worktree_fs_windows_test.go`（真实 helper 子进程：迁移 rename、worktree DeleteTree 真删） | **已接 fs-helper** |

## 4. fs-helper 进程边界 / 同句柄证据

- **独立进程**：`StartFsHelperTaskFilesystem`/`SandboxFSProvider` 通过 `StartFsHelperProcess` 启动 `pieqi fs-helper`（测试中为真实 `pieqi.exe fs-helper` 或测试二进制 `-- child-server`），每次 Attempt 一个 helper（同一 Attempt 缓存复用）；`HelperPID()>0` 断言子进程存在；`CloseTask/Close` 回收并释放令牌。
- **最小 env**：`FsHelperEnv` 只透传系统白名单；`TestFsHelperProcess_EnvIsolationRoundTripAndCleanup` 子进程 env dump 断言不含 `PIEQI_*`/API key/代理等。
- **同句柄在 helper 内完成**：`FsHelperServer.Handle`（子进程）调用 `sandbox.NewFilesystemService()`，由 M2-7 同句柄校验库打开 handle（不跟随 reparse）→ 取最终路径/卷 ID/文件 ID → 校验租约/目标/禁止路径 → 经同一句柄写/删/改名/建目录 → 关闭；父进程只拿到 `FsHelperResult` 元数据（`validatedWriteFromResult` 标记 `closed=true`，无可用写句柄），没有任意路径写 API。
- **窄请求字段**：每次 `ValidateWrite/PutFile/EnsureDir/WriteFile/CreateFile/Delete/Rename` 都发 `FsHelperRequest{Plan, LeaseID, Operation, RequestedPath, DestinationPath(rename), Content, TaskID, Attempt}`；协议严格拒绝未知字段/未知 op；`ValidateDelete` 经 `validate_write`，`DeleteTree` 逐项 `delete` 并最后删根。
- **真实 `pieqi fs-helper` 子进程证据**：`cmd/pieqi/fshelper_real_test.go` 构建临时 `pieqi` 可执行文件，启动 `pieqi fs-helper` 写入临时租约内文件成功、租约外拒绝且不落盘；测试仅使用 `t.TempDir()`（临时 `web/dist/index.html` 占位若缺失则创建并在测试后清理）。

## 5. 失败矩阵

| 场景 | 触发/测试 | 行为（必须 fail-closed） |
|---|---|---|
| 缺 provider | `sandboxTaskFilesystem` / hook/checkpoint/plan 测试 | 返回 nil/拒绝；不写盘；不回退 `os.WriteFile/Remove` |
| provider 返回非 helper-backed 实例（同进程 fake/NewFilesystemService） | `TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected` | `sandboxTaskFilesystem` 拒绝返回 nil；hook settings 失败不落盘 |
| 缺 helper 可执行文件 / 缺 PlanFor / PlanFor 错误 | `TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected`；`FsHelperService_CrashAndMissingFailClosed` | provider 返回 nil/error；不起同进程服务 |
| 令牌工厂失败/受限令牌创建失败 | `TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected`、sandbox token 单测 | 不启动 helper，provider 返回 nil |
| helper 崩溃（进程被杀） | `TestFsHelperService_CrashAndMissingFailClosed`、`TestSandboxFSProvider_HelperCrashFailsClosed` | 后续请求 `fs_helper_unavailable`；服务永久 broken；不自动重启/降级；文件不被改动 |
| 协议错误（非法帧/响应不匹配/缺 result） | `TestFsHelperService_ProtocolErrorAndTimeoutFailClosed`、`TestFsHelperProtocol_FrameRoundTripAndRejections` | `protocol_error` 拒绝并 bubbles；服务 broken，后续调用持续拒绝 |
| 超时 | `TestFsHelperService_ProtocolErrorAndTimeoutFailClosed` | ctx/callTimeout 到期中止请求、Kill helper/关闭流，`fs_helper_unavailable`；后续 fail-closed；不挂死 |
| 越界/租约外（含 EnsureDir/PutFile） | `TestFsHelperService_RealProcessAllOpsAndFailClosed`、各入口 out-of-lease 测试 | helper 返回 `out_of_lease`；不落盘；TaskFilesystem 在选择租约阶段即拒（不发请求） |
| 禁止路径（租约内 `.git/config`） | `TestFsHelperService_RealProcessAllOpsAndFailClosed`、provider 真实 helper 测试 | `forbidden_git_pointer` 拒绝；不创建/不改文件 |
| lease/attempt/task 不匹配 | `FsHelperServer`/`TaskFilesystem` 单测、`task_fs_test.go` | 结构化拒绝（`out_of_lease`/`lease_not_found`），不执行 |
| 任意路径写 API / 未知 op / 未知字段 | `FsHelperServer` 协议/Windows 测试 | `operation_not_allowed`/`protocol_error`；不执行 |
| M0-5 路径形态检查 | ACP 沙箱写入口保留 `ResolvePath` 预检 | 仅兜底预检；不替代 fs-helper，**不计入 G7 关闭** |

## 6. 测试与结果

- 定向命令（本机 Windows，临时 `web/dist/index.html` 占位，结束前删除）：
  - `go test ./internal/sandbox -run 'FsHelper|TaskFilesystem' -count=1` → PASS
  - `go test ./internal/core -run 'Sandbox|HookSettings|Rewind|PlanDocs|ReapRequirement|EnsureACPSession' -count=1` → PASS
  - `go test ./internal/core -run 'TestSandboxFSProvider|TestTaskRunner_ReleasesSandboxHelper' -count=1 -v` → 4/4 PASS
  - `go test ./internal/agent -count=1` → PASS
  - `go test ./cmd/pieqi -run 'TestRunFsHelperWith|TestRealPieqiFsHelperSubprocess' -count=1 -v` → PASS（真实 `pieqi fs-helper` 子进程）
  - `go test ./internal/sandbox ./internal/agent ./cmd/pieqi -run '^$'` → 编译通过（测试全量命令见提交记录；`cmd/pieqi` 既有 staging 测试失败与本票无关，未改动其代码/夹具）
- 新增/更新测试要点：
  - `internal/sandbox/fshelper_service_test.go`：真实 helper 子进程覆盖 `EnsureDir/PutFile/WriteFile/Rename/ValidateDelete/Delete/Rename/DeleteTree`、`.git` 禁止、out_of_lease、协议错误、超时、崩溃、缺失 helper、同进程 service 非 helper-backed。
  - `internal/core/sandbox_provider_m3_4_test.go`：真实 helper 子进程经 provider 写 hook settings/private state、共享 helper、CloseTask 回收重开、配置失败 fail-closed、非 helper provider 拒绝、崩溃 fail-closed、TaskRunner fail/cancel 回收。
  - `internal/core/*_sandbox*_test.go`：原有 M2-9 假服务测试全部改为经真实 `FsHelperServer` 协议边界（内存管道）的 helper-backed `TaskFilesystem`，不再以同进程 `TaskFilesystem` 冒充关闭 G7；Windows 真实服务测试改为真实 helper 子进程。
  - `cmd/pieqi/fshelper_real_test.go`：构建并运行真实 `pieqi fs-helper` 子进程写临时租约内文件、拒绝租约外路径。
  - `internal/agent/acp_fs_sandbox_test.go` 原非沙箱/沙箱路由与私有配置测试保持通过。

## 7. 与 M0-5 的区分（不得混算）

- M0-5 = `FsPathGuard` 的 `EvalSymlinks`/最终路径形态检查，用于非沙箱写路径兜底与沙箱 ACP 预检；**不关闭 G7**。
- G7 关闭证据必须来自本票后：5 类入口在沙箱模式下实际进入 `SandboxFSProvider → FsHelperService → fs-helper 子进程`，并由 helper 内同句柄 `FilesystemService` 校验/写入；测试中 fake 也是经协议边界记录请求，且另有真实 helper 子进程（含真实 `pieqi fs-helper`）验证。
- 本票仍保留 `FsPathGuard.ResolvePath` 在沙箱 ACP 写入口作为路径形态预检（拦截畸形路径/宿主 home 等），但它不执行写入，也不作为 G7 授权证据。

## 8. 剩余生产接线与未关闭项（必须保留）

1. **生产 `SandboxFSProvider` 注入**：`cmd/pieqi/main.go` 尚未构造/注入 provider；`sandbox_leases` SQLite 持久化、每任务/Attempt `LeasePlan` 物化（含 `ForbiddenSet`/SecretDenies/BaseDir/AuthorizedReparsePaths）与 `TokenFactory` 仍是后续票接线；当前生产默认无 provider → 沙箱任务写入口 fail-closed（`sandbox.enabled` 默认 `false`，非沙箱行为不变）。
2. **`DenyHolderPID` / 显式 deny-read/deny-write 组合**：M2-11 的 `SecretDenyManager`/`LeaseApplyService` 与 fs-helper 同句柄服务的真实 srt-win 组合（含独立 `DenyHolderPID`）未在本票实机验证。
3. **真实 srt-win 真机 G7 门**：本票红线禁止执行真实 srt-win/MCP/机器级命令，未跑沙箱内跨任务/越界/句柄校验正反探针；需在 M3-7/上线门真机执行后才可作为 G7 整体关闭依据。
4. **受限令牌子进程启动环境（M3-5 已复核修复）**：根因不是缺少提权，而是 `OpenProcessToken` 只请求了 `TOKEN_DUPLICATE|TOKEN_QUERY`，导致 `CreateRestrictedToken` 令牌交给 Go `SysProcAttr.Token`（`CreateProcessAsUserW`）返回 `ERROR_ACCESS_DENIED (5)`。M3-5 已在 `internal/sandbox/fshelper_token_windows.go` 增加 `TOKEN_ASSIGN_PRIMARY`，非提权账户下可启动 helper 且子进程仍为受限令牌（仅 `SeChangeNotifyPrivilege`）；新增 `TestFsHelperProcess_RestrictedTokenLaunchAndPrivileges`、`TestSandboxFSProvider_DefaultRestrictedTokenLaunch`。此前用显式 `TokenFactory` 关闭令牌挂载仅用于协议/生命周期用例；完整 per-Attempt capability SID/restricted SID 仍在 M5 范围，真实部署需复验且继续 fail-closed（详见 `docs/notes/sandbox-m3-5-g10-g11-g12.md`）。
5. **全仓盘点收口复核**：`docs/notes/sandbox-host-write-inventory.md` 已逐项加 G7 列；`internal/sandbox/env.go` 启动期私有目录/gitconfig bootstrap 明确租约外/不适用；`internal/core/worktree.go`/git 子进程路径仍属 git 隔离/W2/M3-6 范围，不由 fs-helper 代写。

## 9. 结论

- **M3-4 代码面完成**：5 类宿主代写入口已统一经 `SandboxFSProvider` 产出的 helper-backed `TaskFilesystem` → `FsHelperService` → 独立 `fs-helper` 子进程（窄协议、helper 内同句柄校验、失败 fail-closed、不回落同进程/裸写），并有协议边界/失败矩阵/真实子进程测试与盘点更新。
- **G7 本票不宣告整体关闭**：剩余生产持久化与 LeasePlan 物化/主进程 provider 注入、`DenyHolderPID` 实机组合、受限令牌真实子进程验证及真实 srt-win 真机 G7 门未完成（见 §8）；M0-5 不计入关闭。待上述项完成后在 M3-7/上线门复核关闭。
