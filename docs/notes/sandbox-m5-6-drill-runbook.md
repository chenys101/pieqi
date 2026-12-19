# 沙箱 v5 M5-6：安装/升级/回滚/repair/崩溃对账演练 Runbook（设计与 dry-run）

- 状态：已实现 fake 演练 harness、dry-run 脚本与本 runbook；**真实提权演练未执行**（需 M5-0A 签名 + M5-3 提权 installer + 用户在场，见未决）。
- 分支/基线：`m5-6-drill`，从 `3ecf067`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-m5-6-drill`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-6）、`docs/notes/sandbox-v5-plan.md`（安装/升级/健康/回滚/repair）、`docs/notes/sandbox-m5-2a-lifecycle.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-5-meta-version.md`、`docs/notes/sandbox-m4-2-cross-attempt.md`、`docs/notes/sandbox-m3-5-g10-g11-g12.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`、`docs/notes/sandbox-m2-landing.md`。
- 范围：
  - `sandboxd/drill`：可重复 fake 演练 harness（lifecycle.Manager + 状态 store/锁 + fake process/autostart/probe + doctor fake 正反探针/缓存/审计 + contract LeasePlan revision 握手 + 可注入 reconcile 钩子 + 签名 preflight）。
  - `internal/sandbox/m5_6_drill_test.go`：根 module 集成测试，把真实 `internal/sandbox.Reaper.Reconcile` 与 M5-5 `model.TaskMetaVersion` 接入 drill harness。
  - `scripts/windows/m5-6-drill.ps1`：纯 ASCII 只读 dry-run 计划/前置检查脚本，无 apply/commit 开关。
  - `internal/sandbox/reaper.go`：最小修复——`Reconcile` 同时回收孤儿 manager 租约并退休孤儿 Attempt 身份（不误伤活跃/非 attempt 主体）。
- 不做：不实际安装/卸载/升级/repair/启动/停止任何真实后台进程或服务；不改注册表/计划任务/启动项/账户/防火墙/审计策略；不执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`；不访问运行中 pieqi/3000；不写真实 `~/.pieqi`。

## 1. 演练矩阵

| # | 场景 | 驱动/前置 | 预期（fail-closed 断言） | 回滚/恢复 | 覆盖 |
|---|---|---|---|---|---|
| 1 | 未安装 → 安装 | `state=not_installed`；签名 preflight 通过（Authenticode publisher + SHA256 匹配） | `InstallGuarded` → `consent_required`；仅写模拟 payload manifest；不注册自启、不启动、不写 consent；缺 verifier/未签名/发布者不符/哈希不符全部拒绝且不改状态/不写 payload | 保持 `not_installed`；重新签名校验 | `TestDrill_FullLifecycleFlow`、`TestDrill_SignaturePreflightFailClosed` |
| 2 | 显式同意门 | `consent_required`；`Start`/`EnableAutostart` | 拒绝（`ErrConsentRequired`/`ErrNotInstalled`）；`GrantConsent` → `installed` 记录版本/用户/时间；`DeclineConsent`/`RevokeConsent` 清 consent+注销自启回 `consent_required` | 重新显式同意；拒绝/撤回即 fail-closed | lifecycle 既有测试 + drill full flow |
| 3 | 登录自启计划 | 显式同意后 `installed`/`stopped` | 推荐每用户 `scheduled_task`（ONLOGON、LIMITED、交互令牌、可延迟、不存密码、无 LocalSystem）；fake provider 幂等注册；Windows 真实 provider 仍为禁用占位（M5-3） | 注销自启；拒绝/撤回/卸载自动注销 | `TestDrill_FullLifecycleFlow`、lifecycle 既有测试 |
| 4 | 健康 doctor 正反探针 | 10 项必需探针（正/反/ACL deny/best_effort） | 全 pass → `healthy`；任一必需 fail/missing/cancel → `unhealthy`；失败清缓存且后续非 force 也活探；启动前 `EnsureFreshForStartup(force=true)` 重验；审计 `doctor_check` 记录 doctor/contract/backend/policy 版本与时间戳；ACL/网络拒绝保持 `tool_best_effort` | 修复探针/依赖后重新活探；不可用缓存绕过失败 | `TestDrill_FullLifecycleFlow` + doctor 既有测试 |
| 5 | 启用/启动门 | 同意有效 + doctor `healthy` | `StartWithDoctorGate` 缺健康拒绝（`ErrUnhealthy`）且不调用 `Process.Start`；健康后才 `running`；`sandbox.enabled` 默认 `false`，仅健康后人工显式启用；无静默降级 | 停止/卸载；缺健康不启动 | `TestDrill_FullLifecycleFlow`、`TestM56Drill_FullFlowWithRealReaperAndMetaVersion` |
| 6 | 升级（同 major/契约/版本） | 显式 `Upgrade`；契约=1；同 major；`target>=current` | 同版本幂等；契约不符/跨 major/降级在 drain 前拒绝且状态/版本不变；drain 超时 abort 回 `running` 保留旧 PID/版本/自启；成功 drain→stop→`installed` 记录 previous、更新 manifest、幂等重注册自启 | drain 超时自动 abort；显式 `Rollback`；失败不改版本 | `TestDrill_FullLifecycleFlow` + lifecycle 既有测试 |
| 7 | 回滚 | 存在 `PreviousVersion`；显式 `Rollback` | 无 previous 拒绝（`ErrNoRollbackTarget`）；drain 超时 abort 保留当前版本/运行；成功恢复 previous、清空 previous、恢复 manifest；重复回滚拒绝；doctor 重验 + ACL/SID reaper | 再次显式升级；保留旧 payload | `TestDrill_FullLifecycleFlow`、lifecycle 既有测试 |
| 8 | repair | `consent_required`/`installed`/`stopped` | `consent_required` 保持无同意并重写 manifest；`installed`/`stopped` 校验 consent/版本、重写 manifest、幂等重注册自启并保持 `installed`；`running`/`draining`/`not_installed` 拒绝 | 失败不推进状态；重复 repair 幂等 | `TestDrill_FullLifecycleFlow`、lifecycle 既有测试 |
| 9 | 卸载/重装 | `running`/`installed`/`stopped`/`consent_required`/`not_installed` | 运行中先 drain；超时 abort 保留运行/自启/payload/consent；成功注销自启、删 payload、删状态文件、`not_installed`；重复卸载幂等；重装 `install→consent→repair→uninstall` 幂等 | 超时 abort 不清理；重装重新走同意门 | `TestDrill_FullLifecycleFlow` |
| 10 | 崩溃：running/draining 进程死 | 持久化 `running`/`draining` + PID 不存活 | 重启对账 → `stopped`、PID=0、`LastError=stale_pid_recovered`、保留有效 consent；`ProcessExit` 错 PID 拒绝；PID 存活保持原状态 | 重新 `Start`；或显式卸载 | `TestDrill_CrashRecoveryAndCorruption` |
| 11 | 崩溃：状态文件损坏/陈旧锁 | 非法 JSON 状态；stale lock owner PID 已死；live lock owner PID 存活 | 状态损坏隔离为 `.corrupt.*` 并回落 `not_installed` 无 consent（不自动启动/注册自启）；stale lock 回收后继续；live lock 返回 `ErrAlreadyRunning` fail-closed | 隔离文件保留；修复后重新安装/同意 | `TestDrill_CrashRecoveryAndCorruption` |
| 12 | 崩溃：遗留 lease/ACL/Attempt 对账 | 活跃 `attempt:t-active:1` + 孤儿 `attempt:t-old:1/2` + 非 attempt `host:admin`；manager 租约含仅租约孤儿 | `Reaper.Reconcile` 只回收非活跃 `attempt:*`（ACL principal、manager 租约含仅租约孤儿、secret holder）并退休孤儿 Attempt；活跃/非 attempt 一律保留；重复对账幂等；LeasePlan revision 冲突/回退/expected 不匹配拒绝 | 不误伤活跃任务；保留活跃租约/ACL | `TestReaper_ReconcileReclaimsOrphanLeasesAndRetiresAttempts`、`TestM56Drill_FullFlowWithRealReaperAndMetaVersion`、`TestDrill_LeasePlanRevisionAndReconcile` |
| 13 | 审计/元数据版本一致 | doctor 审计 + lifecycle state + M5-5 `TaskMetaVersion` | `contract_version=1`、`backend=srt-win`、`policy_version=v5`、`parser_version=1` 在 doctor report/audit、lifecycle state、任务元数据间一致；审计记录可校验且脱敏 | 版本不一致拒绝升级/回滚 | `TestDrill_FullLifecycleFlow`、`TestM56Drill_FullFlowWithRealReaperAndMetaVersion` |
## 2. 前置条件

| 前置 | 要求 | 当前状态 |
|---|---|---|
| M5-0A 签名与发布流程 | 原生安装器 Authenticode 签名；发布者 Subject/Thumbprint pin + SHA256 pin；未签名/发布者不符/哈希不符一律 fail-closed 拒绝 | **阻塞真实提权演练**；本票仅 fake preflight 注入 + 脚本只读签名检查 |
| M5-3 提权 installer | 一次性 UAC 提权安装/升级/回滚/repair/卸载；禁止静默自动升级；保留旧 payload 供回滚；不设 LocalSystem 守护 | **阻塞真实提权演练**；`sandboxd/lifecycle` 真实自启/进程仍为禁用占位 |
| 用户授权与在场 | 用户显式授权并亲自确认 UAC；不使用无人值守提权/改执行策略持久化 | 本票 dry-run 无需提权；真实演练需用户在场 |
| 运行环境 | 当前登录用户非系统/服务/机器账户；无其他 lifecycle 实例持锁；`sandbox.enabled=false` 默认；备份现有状态与配置 | fake harness 用 `t.TempDir()`；脚本不访问真实 `~/.pieqi`（除非显式 `-StateRoot/-ConfigPath`） |
| 回滚准备 | 记录当前版本/契约/自启状态；保留上一版 payload；准备显式 rollback + doctor 活探 + ACL/SID reaper | 已定义，见 §3/§4 |

## 3. 每步精确命令与预期/回滚

### 3.1 本票可执行的 dry-run / fake 命令（无需提权、不改系统）

```powershell
# 只读 dry-run 计划/前置检查（纯 ASCII；无 apply/commit 开关）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m5-6-drill.ps1

# 仅打印需人工授权/提权的命令形态（不执行）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m5-6-drill.ps1 -PrintCommands

# 可选只读检查：指定候选安装器/可执行文件/隔离状态目录/配置路径
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m5-6-drill.ps1 `
  -InstallerPath <INSTALLER> -SandboxdPath <SANDBOXD> `
  -ExpectedPublisher '<PUBLISHER>' -ExpectedSha256 '<SHA256>' `
  -StateRoot <ISOLATED_STATE_ROOT> -ConfigPath <CONFIG_COPY>

# fake 全流程/崩溃/对账演练（t.TempDir；不安装/不启动真实进程）
cd sandboxd
go test ./drill -count=1 -v

# 根 module：真实 Reaper + M5-5 元数据版本一致性
cd ..
go test ./internal/sandbox -run 'TestReaper_ReconcileReclaimsOrphanLeasesAndRetiresAttempts|TestM56Drill_FullFlowWithRealReaperAndMetaVersion' -count=1 -v
```

### 3.2 真实提权演练命令形态（仅计划，需 M5-0A + M5-3 + 用户授权后人工执行）

> 以下为命令形态占位（由 `-PrintCommands` 打印）；当前仓库尚未把 `sandboxd-lifecycle`/`sandboxd doctor/reconcile` CLI 接线到生产入口，**不得**把占位命令当已可用 CLI 执行。真实执行前必须完成 M5-3 接线并以实际 CLI/安装器为准。

| 步骤 | 命令形态（人工授权后） | 预期 | 失败/回滚 |
|---|---|---|---|
| 0 预检 | `Get-AuthenticodeSignature -LiteralPath <INSTALLER>; Get-FileHash -LiteralPath <INSTALLER> -Algorithm SHA256`；`scripts/windows/m5-6-drill.ps1 -InstallerPath ... -ExpectedPublisher ... -ExpectedSha256 ...` | 签名 Valid、发布者/哈希匹配；当前无运行实例；`sandbox.enabled=false` | 不匹配即停止，不进入安装 |
| 1 安装 | `<SANDBOXD-SETUP-SIGNED>.exe --install --publisher <PUBLISHER> --sha256 <HASH>`（用户确认 UAC） | payload 落地、状态 `consent_required`；无自启/无进程/无 consent | 失败保持未安装；清理临时目录；不写自启 |
| 2 显式同意 | `sandboxd-lifecycle consent grant --version 1 --user <CURRENT_USER>`（交互确认） | 状态 `installed`，记录 consent（版本/用户/时间） | 拒绝/撤回保持 `consent_required` |
| 3 自启 | `sandboxd-lifecycle autostart enable --mechanism scheduled_task --user <CURRENT_USER> --exe <INSTALL_DIR>\sandboxd.exe --delayed` | 每用户 ONLOGON/LIMITED 计划任务；无 LocalSystem/无密码 | 失败不启动；可 disable/uninstall 注销 |
| 4 健康 | `sandboxd doctor --live --json`（或控制面 SelfTest 接线后等价入口） | 10 项必需探针全 pass；`doctor_check` 审计记录写入；缓存仅 healthy 时有效 | 任一必需失败 → 不启用/不启动；清缓存；修复后重跑 |
| 5 启用/启动 | 人工将 host config `sandbox.enabled=true`（仅健康后；默认保持 false）；`sandboxd-lifecycle start`（受 consent+doctor 门） | 后台进程 `running`；任务启动前 `EnsureFreshForStartup` 强制活探 | 缺同意/缺健康拒绝；停止并回退 `sandbox.enabled=false` |
| 6 升级 | `sandboxd-lifecycle upgrade --target <NEW_VERSION> --contract 1 --drain-timeout 30s --apply`（显式，禁止静默自动升级） | 版本/契约门通过→drain 到零活跃→stop→安装新 payload→`installed`，记录 previous；同版本幂等 | drain 超时/失败 abort 回 `running`，旧进程/版本/自启不变；契约/跨 major/降级直接拒绝 |
| 7 回滚 | `sandboxd-lifecycle rollback --drain-timeout 30s` | 恢复 previous payload/版本，清空 previous，doctor 重验，reaper 对账 | drain 超时 abort 保持当前版本；无 previous 拒绝；重复回滚拒绝 |
| 8 repair | `sandboxd-lifecycle repair` | 幂等重写 manifest/重注册自启；保持 consent/版本/`installed` | `running`/`draining`/`not_installed` 拒绝；失败不推进 |
| 9 卸载 | `sandboxd-lifecycle uninstall --drain-timeout 30s` | drain 成功→注销自启→删 payload/状态→`not_installed`；reaper 回收孤儿 attempt ACL/SID/lease | drain 超时 abort 保留运行/自启/payload/consent；重复卸载幂等 |
| 10 崩溃对账 | `sandboxd reconcile --active <ACTIVE_TASK:ATTEMPT,...>`；重启 lifecycle 服务 | stale PID → `stopped` 保留 consent；损坏状态隔离→`not_installed` 无 consent；stale lock 回收；只回收非活跃 `attempt:*`，活跃/非 attempt 保留 | 不自动启动/不静默降级；损坏文件保留隔离；live lock 拒绝 |
| 11 升级/重装后复跑 | `scripts/windows/g13-negative-probe.ps1 -TempRoot <TEMP>`（见 M2 landing） | G13 负探针仍关闭（`g13_sandbox_can_manage_srt: false`） | 若失败按 M2 landing 修订口径处理，不宣称通过 |

### 3.3 本票 dry-run 实跑输出（2026-12-16，非提权，本 worktree）

命令：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m5-6-drill.ps1
```

关键输出（exit 0）：

```text
M56_DRILL_DRY_RUN=1
MODE=read-only-preflight-and-plan
CHANGES_APPLIED=none
ELEVATED=False
CURRENT_USER=CYS\13631
CURRENT_USER_SYSTEM_ACCOUNT=False
SANDBOX_ENABLED_DEFAULT=false
CONTRACT_VERSION_EXPECTED=1
SANDBOXD_VERSION_PLACEHOLDER=0.1.0-dev
EXPECTED_PUBLISHER=NOT_PROVIDED
EXPECTED_SHA256=NOT_PROVIDED
INSTALLER_CHECK=NOT_CHECKED (no path provided; script does not guess install paths)
SANDBOXD_CHECK=NOT_CHECKED (no path provided; script does not guess install paths)
SRT_WIN_PRESENT=True
SRT_WIN_EXECUTED=false (this script never runs srt-win)
INSTALL_STATE_CHECK=NOT_CHECKED (no -StateRoot provided; real ~/.pieqi is not accessed)
CONFIG_CHECK=NOT_CHECKED (no -ConfigPath provided; real ~/.pieqi is not accessed)
HEALTH_CHECK=PLANNED_LIVE_DOCTOR (not executed by dry-run)
HEALTH_REQUIRED_PROBES=backend.available,acl.work_read_allowed,acl.secret_read_denied,acl.outside_write_denied,fshelper.reachable,controlplane.reachable,credential.host_secret_read_denied,isolation.management_api_denied,network.outbound_denied,env.no_host_credentials
PLAN_STEP[0]=preflight: elevation, M5-0A Authenticode publisher+SHA256 match, existing state/health/version, explicit user authorization
PLAN_STEP[1]=install: run signed elevated installer -> payload installed + consent_required (no autostart/start/consent yet)
PLAN_STEP[2]=consent: user grants explicit consent -> installed; decline/revoke keeps fail-closed consent_required and clears autostart/consent
PLAN_STEP[3]=autostart: register per-user ONLOGON scheduled task (no LocalSystem, no stored password); only after consent
PLAN_STEP[4]=health: live doctor positive+negative probes; all required pass; audit record; fail => no enable/start
PLAN_STEP[5]=enable/start: sandbox.enabled=true only after healthy (default stays false); background start gated by consent+health
PLAN_STEP[6]=upgrade: explicit --apply only (no silent auto upgrade); version/contract gate; drain active sandbox tasks; timeout abort keeps old version/process
PLAN_STEP[7]=rollback: explicit rollback to recorded previous version; drain timeout abort; doctor revalidate; ACL/SID reaper reconcile
PLAN_STEP[8]=repair: idempotent payload manifest + autostart repair; preserves consent/version; refused while running/draining/not_installed
PLAN_STEP[9]=uninstall: drain timeout abort keeps running/payload/autostart; success unregisters autostart, removes payload/state, reaper reclaims orphan attempt ACL/SID/leases
PLAN_STEP[10]=crash reconcile: stale PID running/draining -> stopped (consent kept); corrupt state -> quarantine + not_installed no consent; stale lock reclaimed; Reconcile keeps active attempts and reclaims orphan attempt:*
ROLLBACK_PLAN=abort on drain timeout/health fail/version mismatch/signature mismatch; keep previous payload and running old process; explicit rollback + doctor revalidate + ACL/SID reaper; never silent fallback
PRECONDITION_M5_0A=signed native installer with Authenticode publisher + SHA256 pin required (blocking)
PRECONDITION_M5_3=elevated installer with UAC user confirmation required (blocking real drill)
PRECONDITION_USER=explicit user authorization and user present for UAC; no unattended elevation
REAL_ELEVATED_DRILL_STATUS=NOT_EXECUTED (dry-run/fake only in this ticket)
```

`-PrintCommands` 仅输出 `CMD_*` 形态（`M56_DRILL_COMMANDS_ONLY=1`），exit 0，不执行任何命令。
## 4. 验收标准

- `cd sandboxd && go test ./... -count=1` 全绿（含新增 `sandboxd/drill` 测试）。
- `go test ./internal/sandbox -run 'TestReaper_ReconcileReclaimsOrphanLeasesAndRetiresAttempts|TestM56Drill_FullFlowWithRealReaperAndMetaVersion' -count=1` 全绿；`internal/sandbox` 既有测试无回归。
- 脚本校验：纯 ASCII（无 >127 字节）；PowerShell 5.1 Parser 0 error；默认 dry-run exit 0 且 `CHANGES_APPLIED=none`；`-PrintCommands` 仅打印不执行；脚本无 apply/commit 开关、不执行 srt-win/MCP、不写系统。
- 矩阵 §1 每行断言均由 fake harness/既有 lifecycle/doctor/reaper 测试覆盖：缺同意、缺健康、签名/版本不符、升级失败、drain 超时 abort、repair 幂等、卸载清理、重装幂等、对账回收不误伤活跃任务、状态损坏/陈旧 PID/陈旧锁/版本一致。
- 真实提权演练（未来）：M5-0A 签名校验通过；安装后 `consent_required`；显式同意后 `installed`；自启为每用户 scheduled task 且无 LocalSystem；doctor 10 项必需探针全 pass 且审计记录版本一致；升级显式执行且 drain 超时可 abort；回滚/repair/卸载/重装幂等且清理干净；崩溃重启后 stale PID/损坏状态/stale lock/孤儿 ACL-SID-lease 对账正确且不误伤活跃任务；升级/重装后复跑 G13 负探针；全程 `sandbox.enabled` 默认仍 false。

## 5. 未决项

- **真实提权演练未执行**：依赖 M5-0A（Authenticode 签名证书/发布流程）+ M5-3（一次性提权 installer、真实自启/进程/ACL 物化）；需用户授权且在场确认 UAC。本票仅 fake harness + dry-run。
- **CLI/入口接线未做**：`sandboxd-lifecycle` / `sandboxd doctor` / `sandboxd reconcile` 为计划命令形态；`sandboxd/cmd/sandboxd` 仍为 `-version`/`-capabilities` 占位，控制面 `SelfTest` 仍未接 doctor。
- **`sandbox_leases` 持久化与启动对账未接生产**：drill 使用内存 LeaseManager/FakeACLBackend；`Reaper.Reconcile` 已补孤儿 manager 租约回收与 Attempt 退休，但 SQLite 表持久化/重启加载与 main 启动调用仍待后续接线（M2-4 遗留）。
- **真实 doctor 探针缺口**：真实适配器尚未合成 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`（需 M5-3 安装后端点与 G3-B1 证据），不伪造；`credential.host_secret_read_denied` 真实路径需显式注入。
- **真实自启/进程控制**：`WindowsAutostartProvider` 仍为禁用占位（`ErrSystemMutationDisabled`）；真实 `ProcessController`（启动/健康/进程树/drain 零活跃判据）未实现。
- **签名校验实现**：drill harness 的签名 preflight 为注入 fake；脚本只读 `Get-AuthenticodeSignature`/`Get-FileHash` 预检；真实安装器发布者/哈希 pin 校验与拒绝逻辑由 M5-3 安装器实现。
- **多用户/多实例**：当前单实例锁按每用户 RootDir；多用户/多会话命名空间未覆盖。
- **不宣称防篡改**：审计/状态文件按应用层约定与用户 profile ACL 保护，非不可抵赖审计；Windows 状态文件真实 ACL 收紧待 M5-3。

## 6. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-6-drill`（分支 `m5-6-drill`）并本地 commit；未 push、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`；未与其他并行 worktree 冲突。
- 未重启/停止/杀死 pieqi；未调用 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令；未安装/卸载/升级/repair/启动/停止任何真实后台进程或服务；未改注册表/计划任务/启动项/账户/防火墙/审计策略；`sandbox.enabled` 默认仍 `false`。
- 测试全部使用 `t.TempDir()`；脚本默认只读 dry-run，无 apply/commit 开关；未创建 `.tmp-m5-6`。