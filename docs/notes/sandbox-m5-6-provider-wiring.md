# 沙箱 v5 M5-6：生产真实 fs-helper/ACL provider 接缝接线（不执行真实 srt-win/sandboxd）

- 状态：已实现（仅本地分支 `provider-wiring` 提交，不 push、不打 tag）。
- 分支/基线：`provider-wiring`，从 `09c23a0`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-provider-wiring`。
- 依据：`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-auto-lease.md`、`docs/notes/sandbox-m5-6-secret-deny-policy.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m3-5-g10-fix.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`cmd/pieqi/sandbox_wiring.go`、`internal/core/sandbox_prod_wiring.go`/`sandbox_task_fs.go`、`internal/sandbox/acl.go`/`acl_validation.go`/`fshelper_service.go`/`fshelper_process.go`。
- 范围：把 `sandbox.enabled=true` 的生产装配从「可注入/部分默认 fake/探针」收敛为默认构造真实 `SrtWinACLBackend` 与真实 fs-helper-backed `SandboxFSProvider`；环境变量/配置入口、合法性与可执行校验、结构化 fail-closed 错误与脱敏；保留可注入工厂（`sandboxWiringDeps` / `ACLBackendFactory` / `ProviderFactory`）供测试用 fake CLI/fake helper，不执行真实 srt-win、不修改系统、不启停服务。
- 不做：不实现真实 srt-win/sandboxd daemon/命名管道/安装器端到端、不执行真实 srt-win/MCP/机器级命令、不跑 M5-6 真机演练、不启用 `sandbox.enabled`（默认仍 `false`）、不改非沙箱行为。

## 1. 环境变量与配置入口

仅 `sandbox.enabled=true` 的生产装配（`cmd/pieqi/sandbox_wiring.go`）读取以下环境变量；`enabled=false` 直接返回 `(nil, nil)`，不读 env、不调用任何工厂/策略构建器、不建目录、不启进程。

| 变量 | 必填/缺省 | 校验与语义 |
|---|---|---|
| `PIEQI_SANDBOX_USER_SID` | 必填 | Windows 字符串 SID，格式 `S-1-<authority>(-<subauthority>)*`（至少 1 个 subauthority；数字范围校验；`sandbox.ValidateSandboxSID`）。缺失/非法 → `sandbox_acl_backend_unavailable`；错误不拼接 SID 原文。 |
| `PIEQI_SANDBOX_SRTWIN_PATH` | 可选；缺省 `C:\ProgramData\pqsrt\srt-win.exe` | 必须存在、非目录（非 Windows 还要求可执行位，`sandbox.ValidateExecutable`）；不可用 → `sandbox_acl_backend_unavailable`；错误不拼接路径明文。 |
| `PIEQI_SANDBOX_FSHELPER_PATH` | 可选；缺省当前 pieqi 可执行文件（`cmd/pieqi` 的 `execPath`） | 必须存在、非目录（非 Windows 还要求可执行位）；启动参数仍固定为 `fs-helper`（兼容 `pieqi fs-helper` 子命令入口）。缺路径/不可用 → `sandbox_provider_unavailable`；错误不拼接路径明文。 |
| `PIEQI_SANDBOX_HOLDER_PID` | 可选；缺省当前 pieqi 进程 PID（真实 `os.Getpid()`，不伪造） | 必须为正整数；非法 → `sandbox_acl_backend_unavailable`。 |
| `PIEQI_SANDBOX_DENY_HOLDER_PID` | 可选；缺省复用 `HolderPID` | 必须为正整数；非法 → `sandbox_acl_backend_unavailable`。未显式配置时启动期写 warn：`sandbox deny holder reuses session holder pid; independent long-lived holder service not wired (pending)`（不含 SID/路径）。 |

- 配置侧仍沿用 `sandbox.secret_deny`（显式秘密 deny 路径清单 + `config.DefaultSandboxSecretDenySpecs(dataRoot)` 宿主私有基线）与 `sandbox.enabled`；`config.example.yaml` 补注释说明上述变量与 fail-closed 口径。`sandbox.on_failure` 仍仅告警忽略，无 fallback。
- 未引入新配置字段；SID/srt-win/fs-helper 路径入口沿用既有环境变量约定（`PIEQI_SANDBOX_SRTWIN_PATH` 原已用于 `productionSandboxACLBackend`，默认路径与 doctor 的真实探针/安装文档一致）。
- `DenyHolderPID`/holder 现状：`SrtWinACLBackend` 已有 `HolderPID` / `DenyHolderPID` 字段；生产装配显式传入真实 `HolderPID` 与 `DenyHolderPID`（env 可覆盖）。**独立长存活 holder 服务仍未接线**（属于 M5-3 安装/服务范畴），当前未配置 `PIEQI_SANDBOX_DENY_HOLDER_PID` 时复用会话 holder PID 并在启动日志明确标注 pending，不伪造独立 holder 进程；adapter 清理顺序仍先撤 allow（`RevokeWrite`/最后 claim `forget`）再 `RestoreDenies`，若同 holder 导致 `acl restore` 失败则保持 deny 并 fail-closed。

## 2. 真实构造与装配接线

### 2.1 ACL backend（`cmd/pieqi/sandbox_wiring.go` → `core.AssembleSandboxRuntime`）

- `productionSandboxACLBackendWith(getenv, runner, defaultHolderPID)` 构造真实 `*sandbox.SrtWinACLBackend`（只构造，不执行任何命令）：
  - 校验 SID 存在且格式合法、srt-win 路径可执行（默认或 env 覆盖）；解析 holder/deny-holder pid；
  - 复用现有 adapter 全部命令语义（不绕过 `ACLBackend` 接口、不在装配层拼 CLI）：写 grant 用 `acl grant --persistent ...` + 最后 claim 释放时 `acl forget --json <path>`；read 走 session claim holder 级 `acl revoke` + 重授剩余 read；`acl revoke` 永不传 `--path`；deny 用 `acl stamp --holder-pid <DenyHolderPID|HolderPID> --sandbox-user-sid <SID>` stdin `{"denyRead":[...]}`/`{"denyWrite":[...]}`，`RestoreDenies` 走 `acl restore --json`；G10 修复语义由既有 `acl.go` 保留。
  - 错误/日志/事件不拼接 SID 或路径明文；`SandboxWiringError.Error()` 仍走 `sandbox.RedactAuditString`（token/Authorization/URL 等）。
- `core.SandboxWiringOptions` 新增 `ACLBackendFactory func() (sandbox.ACLBackend, error)`：`ACLBackend` 为空时调用，返回 nil/错误 → `sandbox_acl_backend_unavailable`；生产 `cmd/pieqi` 直接注入真实 adapter，测试可注入 `FakeACLBackend` 或配 fake `ACLCommandRunner` 的真实 `SrtWinACLBackend`。
- 装配顺序：`enabled=true` → 校验 `sandbox_leases`/store → 解析 ACL 后端（真实构造/工厂，失败在打开审计与建目录前 fail-closed）→ 构造 `sandbox.secret_deny` 策略（缺失 `sandbox_secret_policy_unconfigured`）→ 解析默认 fs-helper 路径（失败 provider unavailable）→ `core.AssembleSandboxRuntime`（打开 `AuditStore`、`PersistentLeaseManager`、`AttemptRegistry`、`SecretDenyManager`、`LeaseApplyService`、`Reaper`、启动对账、doctor `EnsureFreshForStartup`、构造/注入真实 provider）→ 关闭生命周期。
- `core.AssembleSandboxRuntime` 内部也会在打开审计库/建目录前校验 ACL 后端与默认 `HelperExe` 可执行性；并保留 `ACLBackendFactory` 供核心测试。

### 2.2 fs-helper provider（`cmd/pieqi` → `core`）

- 默认路径（`sandboxWiringDeps.ProviderFactory == nil`）：`resolveSandboxFSHelper(execPath, getenv)` 解析 `PIEQI_SANDBOX_FSHELPER_PATH` 或当前 pieqi 可执行文件，校验存在/非目录/非 Windows 可执行位，固定 args `["fs-helper"]`；注入 `SandboxWiringOptions.HelperExe/HelperArgs/HostEnv`，由 `core.SandboxRuntime.buildDefaultProvider()` 构造真实 `core.SandboxFSProvider`（`NewSandboxFSProvider`，`PlanFor=rt.PlanForTask`、`Attempts=rt.attempts`、`BaseDir`/`Forbidden` 沿用 worktree 策略，默认 `TokenFactory=nil` 即真实 `sandbox.NewRestrictedAttemptToken` per-Attempt 受限令牌，失败 fail-closed）。
- `core.SandboxWiringOptions` 新增 `ProviderFactory func(ctx, rt) (*SandboxFSProvider, error)`：优先于既有 `ProviderBuilder`；`Provider` 直注优先；任一工厂失败/返回 nil → `sandbox_provider_unavailable`。测试可用 `ProviderFactory`/`ProviderBuilder` 构造真实 `SandboxFSProvider` 配测试 helper 子进程或注入 mem/fake 工厂；生产绝不默认退回同进程 fake/测试 provider。
- `AttachTaskRunner` 注入 `SetSandboxFSProvider`、`SetSandboxAuditSink`、`SetSandboxPreStartGate(EnsureTaskReady)`、`SetSandboxLeaseMaterialize(MaterializeTaskLease)`、`SetSandboxTaskCleanup(CleanupTask)`；`FeedbackStore`/`RequirementStore` 注入同一 provider。`TaskRunner`/auto-lease/任务启动路径因此在 `enabled=true` 时使用真实 provider；`sandboxTaskFilesystem` 仍强制 `IsFsHelperBacked()`，同进程 `FilesystemService`/未标记 helper-backed 实例一律拒绝为 nil。
- `SandboxFSProvider.ValidateConfigured`/`TaskFilesystemFor`/`buildDefaultProvider` 的 helper 可执行校验统一走 `sandbox.ValidateExecutable`，错误不含路径；启动 helper 失败返回脱敏的结构化错误（经 `sandboxInitGate` 转为 `SandboxInitError[sandbox_provider_unavailable]`，任务 failed `sandbox_init_failed`，不启动 agent/不写 hook settings/不弹卡，终态清理回收已物化租约/ACL/secret）。

### 2.3 可注入依赖（测试不执行真实 srt-win/系统修改）

`cmd/pieqi/sandbox_wiring.go` 的 `sandboxWiringDeps`（生产默认 `defaultSandboxWiringDeps()`）：

| 字段 | 生产默认 | 测试用途 |
|---|---|---|
| `Getenv` | `os.Getenv` | 注入隔离环境表（不触动进程环境） |
| `ACLRunner` | nil（`NewSrtWinACLBackend` 默认 `execACLCommandRunner`） | 配真实 `SrtWinACLBackend` 的 fake CLI runner，断言命令序列且不执行真实 srt-win |
| `ACLBackendFactory` | nil（调用 `productionSandboxACLBackendWith`） | 替换整个 ACL 后端或注入失败 |
| `ProviderFactory` | nil（解析 fs-helper 路径，由 core 构造真实 provider） | 注入真实 `SandboxFSProvider`（测试 helper 进程/无令牌工厂）或失败 |
| `SecretPolicyBuilder` | nil → 包级 `sandboxSecretPolicyBuilder`（默认 `core.BuildSandboxSecretDenyPolicy`） | 替换策略构建器 |
| `DoctorProbes` / `DoctorProbeBuilder` | nil（core 默认真实 Windows 探针，保持 fail-closed） | 注入 fake 探针通过装配测试 |
| `Now` | `time.Now` | 固定时钟 |

- 生产缺配置不会退回 fake：`enabled=true` 时缺 SID/srt-win/fs-helper/secret_deny 均结构化拒绝启动。
- `sandbox.enabled=false` 时 `assembleSandboxRuntimeForServerWithDeps` 在任何依赖读取/校验之前返回 `(nil, nil)`。

## 3. fail-closed 矩阵

| 场景 | 错误码/行为 | 结果 |
|---|---|---|
| `sandbox.enabled=false`（默认） | 直接返回 `(nil,nil)` | 不读 env、不调用工厂/策略构建器、不建目录/DB/探针、不启进程；非沙箱不变 |
| 缺 `PIEQI_SANDBOX_USER_SID` / 空/格式非法（非 `S-1-...` 数字段/修订≠1/过长） | `sandbox_acl_backend_unavailable`（装配期，打开审计前） | 拒绝启动；无 `sandbox/` 目录/DB/lease/revision；错误不含 SID 明文 |
| 缺/不存在/目录/不可执行 srt-win 路径（env 或默认路径） | `sandbox_acl_backend_unavailable` | 拒绝启动；无副作用；错误不含路径明文 |
| 非法 `PIEQI_SANDBOX_HOLDER_PID` / `PIEQI_SANDBOX_DENY_HOLDER_PID` | `sandbox_acl_backend_unavailable` | 拒绝启动 |
| `sandbox.secret_deny` 未配置/为空/非法 | `sandbox_secret_policy_unconfigured` / `sandbox_secret_policy_invalid`（沿用 secret-policy） | 拒绝启动；无 `sandbox/` 目录 |
| 缺 fs-helper 路径（env 与 `execPath` 均空）/ 路径不存在 / 目录 / 非可执行 | `sandbox_provider_unavailable` | 拒绝启动；无 `sandbox/` 目录；错误不含路径明文 |
| 注入的 `ACLBackendFactory` / `ProviderFactory` 失败或返回 nil | 分别 `sandbox_acl_backend_unavailable` / `sandbox_provider_unavailable` | 拒绝启动；无 `sandbox/` 目录/DB/revision；错误脱敏（token 等 `RedactAuditString`） |
| 装配期 doctor 必需探针失败/缺失（真实环境 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 未合成等） | `sandbox_doctor_unhealthy`（沿用 prod-wiring） | 拒绝启动；不伪造探针、不降级 |
| 任务启动 `ValidateConfigured` 失败（helper 不可用/缺 PlanFor/已关闭） | `sandbox_provider_unavailable`（`sandbox_init_failed`） | 不生成 LeasePlan/不推进 revision；无 agent/卡/hook settings |
| 任务启动受限令牌创建失败 / fs-helper 启动失败 | `sandbox_provider_unavailable`（`sandbox_init_failed`） | 任务 failed，无 agent/卡/hook settings/落盘；终态清理回收 ACL/lease/secret。注：auto-lease 物化顺序在 helper 启动之前（`MaterializeTaskLease` → `sandboxInitGate`），该路径会先分配 revision 再在终态回收为 `revoked`；配置/装配期失败无任何目录或 revision |
| 任务秘密 deny/ACL/持久化失败 | 沿用 `sandbox_lease_materialize_failed` / `sandbox_lease_plan_failed` 等（路径/硬链接/ACL 错误脱敏） | 不推进 revision、回滚部分状态、无 agent/卡/settings |
| 任务终态回收失败 | `sandbox_cleanup_failed` | 错误日志 + 任务事件「沙箱回收失败」（脱敏），不静默吞 |

## 4. 测试与结果（2026-12-16，本 worktree，临时 `PIEQI_HOME`/临时目录）

新增/修改测试：

- `internal/sandbox/acl_validation_test.go`：`ValidateSandboxSID` 合法/非法（空/短/非数字/修订错误/范围/超长）与错误不泄露 SID；`ValidateExecutable` 存在/缺失/目录/空/非 Windows 无执行位，错误不含路径明文。
- `cmd/pieqi/sandbox_wiring_provider_test.go`：
  - `TestSandboxWiring_ProductionACLBackendConstructionAndValidation`：真实 `*sandbox.SrtWinACLBackend` 构造、Binary/HolderPID/SandboxSID/DenyHolderPID 字段、holder/deny env 覆盖、缺失/非法 SID/srt-win 路径/holder pid 全部 fail-closed 且错误不含 SID/路径。
  - `TestSandboxWiring_ResolveFSHelperEnvAndFailClosed`：默认 `execPath`、`PIEQI_SANDBOX_FSHELPER_PATH` 覆盖、缺路径/不存在/目录/非可执行（非 Windows）fail-closed 且脱敏。
  - `TestSandboxWiring_DisabledDoesNotReadEnvOrFactories`：`enabled=false` 不读 env、不调 ACL/provider/policy 工厂、不建 `sandbox/`。
  - `TestSandboxWiring_FailClosedConfigMatrix`：非法 SID / 缺 srt-win / 缺 secret policy / 缺 fs-helper 路径 / fs-helper 不存在 / fs-helper 目录 → 结构化错误码、无 `sandbox/` 目录、错误不含 SID/路径/secret。
  - `TestSandboxWiring_RealACLAdapterSequenceAndCleanup`：真实 ACL adapter 配 fake CLI + core 默认真实 provider 装配；`EnsureTaskReady` 验证 `acl stamp`（DenyHolderPID 777）先于 `acl grant --persistent`（HolderPID 4242，stdin write=work），无 `--path`，`sandbox_leases` 3 行 active；`CleanupTask` 验证 `acl forget --json <work>` 先于 `acl restore`，无 `--path`，行变 revoked。
  - `TestSandboxWiring_InjectedFactoriesUsedAndErrorsFailClosed`：`ACLBackendFactory`/`ProviderFactory` 注入生效（各 1 次）；factory 错误 → `sandbox_acl_backend_unavailable`、无目录、token 脱敏。
- `internal/core/sandbox_provider_wiring_test.go`：
  - `TestSandboxWiring_FactoriesConstructRealProviderAndACL`：`ACLBackendFactory` 构造真实 `SrtWinACLBackend`（注入 apply/secrets/reaper 同一后端）；默认 `buildDefaultProvider` 构造真实 `SandboxFSProvider`（HelperExe/HelperArgs=`fs-helper`、PlanFor、Attempts 接线）；`PersistentLeaseManager`/`Reaper`/`AttemptRegistry` 非空；`AttachTaskRunner` 注入 provider/hooks；`ProviderFactory` 优先于 `ProviderBuilder`。
  - `TestSandboxWiring_FactoryAndProviderFailClosedNoSideEffects`：ACL 工厂失败/缺 helper 均在创建 `sandbox/` 目录前 fail-closed。
  - `TestSandboxWiring_RealACLAdapterAndHelperSequence`：真实 `SrtWinACLBackend`（fake CLI） + 真实 helper 子进程 + fast probe；secret deny → allow → persist revision/rows；租约内 helper 写入成功、租约外拒绝不落盘；终态 cleanup `forget` 先于 `restore`、attempt principal 回收、租约/secret 清空、行 revoked；同进程 `FilesystemService` 仍被 `sandboxTaskFilesystem` 拒绝。
  - `TestSandboxWiring_HelperStartFailureFailClosed`：helper 存在但无法启动 → 任务 failed `FailureClassSandboxInitFailed`/`sandbox_provider_unavailable`，无审批卡、无 hook settings、无残留 lease/ACL/secret。
- `cmd/pieqi/sandbox_wiring_test.go`：既有缺 SID/secret_deny 未配置回归；因生产 ACL 路径增加存在性校验，两个测试改为先创建占位 srt-win 文件（不执行）。
- `config.example.yaml`：沙箱段注释补充环境变量与 fail-closed 口径；`docs/notes/sandbox-m2-landing.md` 增加本节链接摘要。

命令与原始输出（本 worktree，临时 `web/dist/index.html` 占位验证后已删除；未构建/覆盖运行二进制、未访问 3000/真实 `~/.pieqi`）：

```text
$ go test ./internal/config -run 'TestConfig_Example' -count=1
ok  	pieqi/internal/config	2.368s

$ go test ./internal/core ./internal/sandbox ./internal/api ./cmd/pieqi -run 'TestSandboxWiring_|TestAssembleSandboxRuntimeForServer|TestSandboxDoctorPortConfig|TestValidateSandboxSID|TestValidateExecutable|TestSrtWinACLBackend|TestSandboxAutoLease_|TestSandboxSecretPolicy_|TestSandboxFSProvider_|TestPersistentLeaseManager|TestSandboxInitGate|TestM42_|TestM43_|TestAPI_.*(Sandbox|Attempt|Task)|TestAPI_CreateAttempt' -count=1
ok  	pieqi/internal/core	10.216s
ok  	pieqi/internal/sandbox	0.690s
ok  	pieqi/internal/api	7.803s
ok  	pieqi/cmd/pieqi	1.316s

$ go test ./internal/sandbox -count=1
ok  	pieqi/internal/sandbox	16.057s
```

## 5. 未决 / 限制

- **真实 srt-win / sandboxd daemon / 安装器端到端未接线**：本票仅完成生产真实 adapter/provider 构造与装配缝接线；未执行真实 `srt-win.exe`、未安装/启停服务、未跑 M5-6 真机演练；真实安装/身份解析/升级回滚/repair 仍留 M5-3。
- **doctor 真实探针缺口（跨任务）**：`doctor.RealWindowsProbes` 未合成 `fshelper.reachable` / `controlplane.reachable` / `network.outbound_denied`；`sandbox.enabled=true` 的真实环境启动仍会被 doctor 标准 Required 项 fail-closed 拒绝（有意不伪造）；真实探针/controlplane `SelfTest` 接到 doctor 仍待后续串行任务。
- **独立长存活 DenyHolderPID holder 服务**：adapter 已有 `DenyHolderPID` 字段与 env 入口（`PIEQI_SANDBOX_DENY_HOLDER_PID`），但尚无 sandboxd/独立长存活 holder 进程；缺省复用当前 pieqi 会话 PID 并在启动期 warn 标注 pending；生产启用前需接线独立长存活 holder 并复验 `acl restore` 在 grant 存在时的行为（`docs/notes/sandbox-m2-11-deny-read-probe.md`）。
- **真实 provider 启动期门与受限令牌**：本票测试用 fake CLI/测试 helper 子进程/关闭令牌工厂的协议用例；真实 `pieqi fs-helper` 子进程 + 真实 srt-win ACL 组合、默认受限令牌在部署环境（含提权/低完整性/受限账户）的端到端与跨进程对账未实机验证。
- **生产 `~/.pieqi` 路径验证**：所有测试在临时目录/临时 `PIEQI_HOME`；真实 `dataRoot` 下审计目录/lease/secret 基线路径与权限、以及 `PIEQI_SANDBOX_FSHELPER_PATH` 在真实部署布局（`~/.pieqi/bin/pieqi.exe`）的可用性仍需隔离真机环境验证。
- **helper 启动失败时的 revision 语义**：auto-lease 在 worktree 就绪后先物化 LeasePlan 再启动 fs-helper（M5-6 auto-lease 冻结顺序），因此 helper 启动失败发生在 revision 分配之后；终态清理会把租约/ACL/secret 回收为 `revoked`，但不会把已分配的 revision 回退。配置/装配期失败（缺 SID/路径/不可执行/工厂失败）在任何目录/DB/revision 创建前 fail-closed。
- **AuditStore 异步丢弃/保留清理、LeasePlan 资源粒度、重启对账 ACL 重放**：沿用 `sandbox-m5-6-prod-wiring.md` / `sandbox-m5-6-auto-lease.md` 未决，未在本票扩大。

## 6. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-provider-wiring`（分支 `provider-wiring`）并本地 commit；未 `git push`、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死运行中 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`（测试全部 `t.TempDir()`/临时 `PIEQI_HOME`）；未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令；未构建/覆盖运行二进制；未安装/启动/停止服务/后台进程。
- `sandbox.enabled` 默认仍 `false`，非沙箱行为不变；`web/dist` 占位已删除；无 `.tmp-provider-wiring` 残留。
