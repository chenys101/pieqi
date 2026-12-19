# 沙箱 v5 M5-3：一次性提权安装器前置实现（签名校验/回滚/repair/ACL-SID reaper）

- 状态：已实现安装器核心模型、fake OS/签名/提权适配器、dry-run 脚本与文档（仅本地分支 `m5-3-prep` 提交，不 push、不打 tag）。
- 分支/基线：`m5-3-prep`，从 `5e17737`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-m5-3-prep`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-3 定义）、`docs/notes/sandbox-v5-plan.md`（安装/升级/回滚/repair/签名/发布者校验/离线 bundle/ACL-SID reaper）、`docs/notes/sandbox-m5-2a-lifecycle.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-5-meta-version.md`、`sandboxd/lifecycle`、`sandboxd/version`。
- 范围：新增 `sandboxd/installer`——离线 bundle manifest 与 SHA-256 校验、`AuthenticodeVerifier` 接口/fake/真实占位、发布者 pin/证书链/过期/撤销/未知发布者/篡改/缺签名/版本降级 fail-closed；安装器计划/状态机（一次性提权 UAC 仅外部确认，本票不调用）、per-user 布局/ACL 计划、安装/升级 drain/超时 abort/禁止静默自动升级/回滚/repair/卸载/重装幂等、ACL-SID reaper、审计脱敏；新增 `scripts/windows/m5-3-installer.ps1` 只读 dry-run 脚本。
- **不做**：不实际提权/UAC/安装/卸载/升级/repair/启动/停止任何服务或后台进程；不写注册表/计划任务/启动项/账户/防火墙/ACL/SID/审计策略；不执行真实 srt-win/MCP/机器级命令；不调用 WinVerifyTrust 验证真实签名；`sandbox.enabled` 默认仍 `false`。
- **2026-12-17 个人自用策略更新（优先于下文严格签名口径）**：用户决策「个人自用，不做强制 Authenticode 签名」。安装器默认 `SigningPolicy.RequireSignature=false`：未签名 bundle 允许但必须通过 manifest SHA-256 校验与显式未签名确认门（`UnsignedConfirmation`；默认 `DisabledUnsignedConfirmation` fail-closed，`Install`/`Upgrade`/`Repair` 带 bundle 未确认 → `ErrUnsignedConfirmationRequired`/`unsigned_confirmation_required`）；带签名但无效/verifier 错误/pin 冲突仍 fail-closed；默认 `NewEngine` 不注入/不调用真实 `WinVerifyTrust`；`RequireSignature=true` 保留原严格 Authenticode/publisher pin 语义（未来对外分发）。详见 `docs/notes/sandbox-m5-0a-personal-scope.md`。

## 1. 边界与架构

`internal/` 生产代码未改动；全部新代码位于独立 module `sandboxd/installer`，仅依赖 `sandboxd/lifecycle` 与 `sandboxd/version`（不 import `pieqi/internal`）。

- `errors.go`：结构化错误 `CodedError{Kind, Code, Path, Reason, Cause}`（`errors.Is` 兼容）；签名/哈希/发布者错误有稳定 code：`no_signature`、`invalid_signature`、`publisher_mismatch`、`hash_mismatch`；版本/生命周期错误直接别名 `lifecycle` 哨兵（降级、跨 major、契约不兼容、drain 超时、同意门等）。
- `signature.go` / `authenticode_windows.go` / `authenticode_other.go`：`AuthenticodeVerifier` 接口；`FakeAuthenticodeVerifier`（测试/演练，记录调用路径）；`RealAuthenticodeVerifier` 已升级为 Windows 原生只读 `WinVerifyTrust`（`wintrust.dll` 的 `WINTRUST_ACTION_GENERIC_VERIFY_V2`，非 Windows 保持 fail-closed stub），实现/离线撤销策略/映射/测试见 `docs/notes/sandbox-m5-3-authenticode.md`；接口、fake 与 `VerifySignature`/`VerifyBundle` 策略调用链不变。
- `bundle.go`：离线 bundle manifest（`schema_version=1`、`version`、`contract_version`、`publisher`、`entry_point`、`files[{path,size,sha256}]`）；`VerifyBundle` 读 bundle 目录（测试仅 temp 目录）、校验相对路径/无遍历/无重复/文件大小与 SHA-256、对 entry point 调 verifier、校验 manifest publisher 与 signer publisher 同时命中 pin。
- `os_adapter.go` / `fake_os.go`：所有 OS 特权操作抽象为 `OSAdapter`（文件系统、ACL、SID、进程、服务、注册表、计划任务、secret holders）；`DisabledOSAdapter` 全部返回 `ErrSystemMutationDisabled`，绝不调用 `sc/reg/schtasks/icacls`；`FakeOSAdapter` 纯内存并记录 `Call{Op,Target}` 序列，支持失败注入与 seed，用于全部单测。
- `layout.go`：per-user 布局 `installRoot/versions/<version>/...` + `installer-state.json`；ACL 计划为当前用户 allow 全控、sandbox 账户 SID deny 全部权限（目录继承、文件不继承），通过 `OSAdapter.ApplyACL` 物化。
- `state.go`：持久化 `InstallerStateRecord`（`absent`/`installed`、current/previous `VersionRecord`、`sandbox_sid`、`last_operation`）；原子写（临时文件 + rename）；非法状态/损坏 JSON fail-closed `ErrStateCorrupt`；安装器状态迁移表 `absent+install→installed`、`installed+upgrade/rollback/repair→installed`、`absent|installed+uninstall→absent`，非法迁移 `ErrIllegalTransition`。
- `elevation.go`：`ElevationChecker` 抽象一次性 UAC/用户确认；`FakeElevationChecker` 测试；`DisabledElevationChecker` 生产 fail-closed，不触发 UAC/提权。
- `engine.go`：计划与操作（`PlanInstall`/`PlanUpgrade`/`Install`/`Upgrade`/`Rollback`/`Repair`/`Uninstall`），所有版本/同意/进程控制/自启委托 `sandboxd/lifecycle`；每次操作前校验提权+用户确认；失败不推进/不破坏旧版本；审计事件经脱敏。
- `reaper.go`：ACL-SID reaper。
- `sanitize.go` / `audit.go`：审计 sink（`MemoryAuditSink`）与脱敏（`token/secret/password/bearer/PIEQI_*`、用户目录前缀、长度上限）。

## 2. 签名前置（M5-0A 证书阻塞）与 fail-closed 矩阵

**2026-12-17 个人自用策略更新**：M5-0A 对个人自用标记 N/A / deferred，不再阻断默认安装路径。`SigningPolicy.RequireSignature=false` 为默认：`VerifyBundle` 仍先执行完整 manifest/SHA-256 fail-closed 校验；未签名（或默认 nil verifier 不调用真实 WinVerifyTrust）返回 `SignatureStatus=unsigned_allowed`、`SignatureRequired=false`，并要求显式未签名确认门；显式注入 verifier 若报告 signed，则签名状态/有效期/撤销/已配置 pin 冲突仍按 fail-closed 校验。`RequireSignature=true` 为原严格模式（`VerifySignature` + `ValidatePublisherPin` 不变，需 `RealAuthenticodeVerifier` 与真实证书/发布流水线），保留给未来对外分发。详见 `docs/notes/sandbox-m5-0a-personal-scope.md`。

`VerifySignature` / `VerifyBundle` 严格模式 fail-closed 矩阵（个人自用默认仅放宽“未签名允许 + 不强制 pin”，不放松 manifest 哈希与坏签名/pin 冲突拒绝）：

| 场景 | 错误（errors.Is） | code |
|---|---|---|
| verifier 未配置 / 文件未签名 | `ErrNoSignature` | `no_signature` |
| 签名状态非 Valid / 证书链不受信 / 证书未生效或已过期 / 已撤销 / 未检查撤销 / 有效期窗口缺失 / verifier 报错 | `ErrInvalidSignature` | `invalid_signature` |
| 发布者为空（未知发布者）/ 不在 pin 列表 / pin 未配置 / 缩略图不匹配 / manifest publisher 与 signer 不一致或不在 pin | `ErrPublisherMismatch` | `publisher_mismatch` |
| manifest 文件缺失/大小不符/SHA-256 不符/重复/路径遍历/绝对路径/反斜杠/冒号/entry point 未列出/JSON 损坏/schema 不符/版本非法/contract 非法/publisher 缺失 | `ErrHashMismatch` 或 `ErrBundleInvalid` | `hash_mismatch` / `bundle_invalid` |
| 安装版本与 `sandboxd/version.Version` 不一致 / 契约不符 | `lifecycle.ErrVersionIncompatible` / `ErrContractIncompatible` | — |
| 升级降级 | `lifecycle.ErrDowngradeNotAllowed` | — |
| 升级跨 major | `lifecycle.ErrVersionIncompatible` | — |
| 未显式授权升级 | `ErrExplicitAuthorizationRequired` | `explicit_authorization_required` |
| 非提权 / 无用户 UAC 确认 | `ErrElevationRequired` / `ErrUserConfirmationRequired` | `elevation_required` / `user_confirmation_required` |

`SigningPolicy` 冻结 `PinnedPublishers`、`PinnedThumbprints`、`RequireChainTrust`、`RequireRevocationCheck`、`Now`；任一 pin 为空/缺失均拒绝（未知发布者 fail-closed）。

## 3. 安装/升级/回滚/repair/卸载语义

### 3.1 一次性提权与安装

- UAC 由外部脚本/用户显式确认；`Engine` 只通过 `ElevationChecker` 检查 `Elevated && UserConfirmed`，自身不调用 UAC/提权 API。
- `PlanInstall` 仅校验 bundle 并返回计划（不触碰 `OSAdapter`；测试断言 `len(os.Calls())==0`）。
- `Install`：校验提权→校验 bundle/签名/版本/契约→确认安装器与 lifecycle 均为未安装（同版本已安装且 payload 完整则幂等返回）→`EnsureSID("pieqi-sandbox")`→按布局创建 `installRoot`/`versions`/`versions/<version>`、应用目录与文件 ACL、写入校验过的 payload→`lifecycle.Manager.Install()`（进入 `consent_required`，不写自启、不启动、不记录同意）→原子保存 `installer-state.json`。
- 失败补偿：payload 写入/ACL 失败清理新版本目录并删除 SID；lifecycle 安装失败清理新版本目录/SID；状态保存失败补偿 `lifecycle.Uninstall` 并清理新版本目录/SID；状态文件保持 `absent`、旧版本不受影响。
- 不创建服务/注册表/计划任务（无 LocalSystem 守护）；测试断言 `install_service/remove_service/set_registry/create_scheduled_task` 调用数为 0，写/ACL/建目录目标均在 installRoot 下，调用序列为 `ensure_sid` → `apply_acl` → `write_file`。
- 重装幂等：卸载后重新 `Install` 成功；同版本重复 `Install` 幂等且不重写 payload；不同版本已安装必须显式 `Upgrade`。

### 3.2 升级（drain/超时 abort/禁止静默自动升级）

- `Upgrade(UpgradeRequest{BundleDir, Explicit, DrainTimeout})`：`Explicit` 必须为 true，否则 `ErrExplicitAuthorizationRequired`（不验证/不 drain/不写盘）；**不提供任何自动/静默升级入口**。
- 版本门在任何写盘/drain 前执行：`lifecycle.VersionPolicy.CheckUpgrade` 校验契约、同 major、`target>=current`；降级/跨 major/契约不符直接拒绝且无写盘、无 drain、状态不变。
- 先写新 `versions/<target>`（旧版本目录保留），再调用 `lifecycle.Manager.Upgrade(ctx,target,timeout)`：运行中先 drain 到零活跃任务再停止后台；超时/失败 abort 返回 `ErrDrainTimeout`/错误，旧进程/旧版本/自启/状态不变，清理新版本目录。
- 成功后记录 `Previous = old current`、`Current = target`；失败时补偿 `lifecycle.Rollback`（状态保存失败）并清理新目录。
- 同版本升级幂等，不重写 payload。

### 3.3 回滚

- 仅显式 `Rollback(ctx,timeout)`；要求 `PreviousVersion` 记录非空（否则 `lifecycle.ErrNoRollbackTarget`），先按记录校验 previous payload 文件大小/SHA-256（缺失/篡改返回 `ErrRollbackPayloadInvalid`，不进入 drain），再调用 `lifecycle.Manager.Rollback`（drain 超时 abort 保持当前版本/运行）。
- 成功后 `Current = previous`、清空 `Previous`、删除被回滚版本的目录（best-effort），并执行 `Reaper.Reap(ctx,nil)` 清理孤儿 attempt ACL/SID/secret holder；重复回滚拒绝。状态保存失败尝试 `lifecycle.Upgrade` 补偿。

### 3.4 repair 幂等

- 要求安装器状态 `installed` 且 lifecycle 非 `running/draining/not_installed`（否则 `lifecycle.ErrRepairNotAllowed`/`ErrStateInconsistent`）。
- 校验当前 payload 完整性：完整时只重新应用 ACL 计划（幂等，不产生重复 ACL 条目）并调用 `lifecycle.Manager.Repair`；缺失/损坏时必须提供经签名/哈希校验且版本/契约/文件列表与安装记录一致的 same-version bundle（否则 `ErrRepairSourceRequired` 或 `ErrVersionIncompatible`/`ErrHashMismatch`），以临时文件+rename 恢复后重新应用 ACL。
- 重复 repair 幂等；失败不推进状态、不损坏旧状态。

### 3.5 卸载/清理/幂等/重装

- 显式 `Uninstall(ctx,timeout)`：先 `lifecycle.Manager.Uninstall`（运行中 drain；超时 abort 返回 `ErrDrainTimeout`，运行进程、自启、payload、状态、SID 全部保留）。
- 成功后：移除 root ACL 中的 installer sandbox SID、删除 SID、`Reaper.Reap(ctx,nil)` 回收孤儿 attempt ACL/SID/secret holder、删除 `installRoot`（versions/state）；重复卸载幂等（`absent` 也重新执行 lifecycle 幂等清理与 reaper，用于自愈）；卸载后重装走完整安装流程。
## 4. ACL-SID reaper

- `Reaper.Reap(ctx, active []AttemptRef)` 扫描 `ListACLs`/`ListSIDs`/`ListSecretHolders`，只回收解析为 attempt 身份（`attempt:<TaskID>:<Attempt>` 或 `task:<TaskID>:<Attempt>`）且不在 active 集合的条目：
  - ACL：`RemoveACLPrincipal(path, principal)`（按 path+principal 去重）；
  - SID：`DeleteSID(sid)`（按 SID 去重）；
  - secret holder：`RemoveSecretHolder`（按 path+holder 去重）。
- 活跃 attempt（按 `(TaskID, Attempt)` 精确匹配，前缀边界保证 `t1:1` 不会误伤 `t1:10`/`t10:1`）与非 attempt 主体（`host:admin`、`installer:pieqi-sandbox` 等）一律保留。
- 重复回收幂等（第二次 `Count=0`）；ctx 取消在读取/变更前 fail-closed；nil OS 返回 `ErrReaperNotConfigured`；每次回收写脱敏审计事件 `reaper`。
- 卸载与回滚后自动调用（active 为空）；运行期/启动对账由 M5-6 注入真实活跃 attempts 集合。

## 5. 审计/日志脱敏

- `AuditEvent{time,action,outcome,code,version,detail}` 经 `MemoryAuditSink` 记录；`SanitizeText` 对 `token/secret/password/api_key/authorization/cookie/bearer/basic/PIEQI_*`、常见密钥前缀、Windows 用户目录（`%USERPROFILE%`）与 Unix home 路径脱敏并截断到 240 runes。
- `Engine` 所有失败/成功路径均写审计（code 为结构化错误 code 或 `error`）；测试注入含 `token=leakme C:\Users\alice\secret` 的 verifier 错误，断言审计 detail 无明文泄漏。

## 6. dry-run 脚本 `scripts/windows/m5-3-installer.ps1`

- 纯 ASCII（无 BOM）、兼容 PS 5.1 语法；默认仅只读 preflight/plan：提权状态（只读查询）、当前用户/系统账户判断、签名文件/证书/哈希（`Get-AuthenticodeSignature`/`Get-FileHash`，只读）、bundle manifest/SHA-256/发布者匹配、现有 installer/lifecycle 状态、当前/目标版本与跨 major/降级提示、rollback 可用性、健康检查计划、配置 `sandbox.enabled` 只读摘要、计划步骤与人工授权步骤。
- 不提供任何 apply/install/commit 开关；脚本不触发 UAC、不改任何系统状态、不访问真实 `~/.pieqi`（除非显式传 `-InstallRoot/-StateRoot/-ConfigPath` 且仍只读）。
- `-PrintCommands` 仅展示 `CMD_*` 形态（`M53_INSTALLER_COMMANDS_ONLY=1`）并 exit 0，不执行任何命令。
- **2026-12-17 个人自用默认更新**：默认 dry-run 输出中的签名策略字段已改为 `SIGNING_POLICY=personal_use_unsigned_allowed_sha256_manifest_explicit_confirmation`、`SIGNATURE_REQUIRED_DEFAULT=False`、`UNSIGNED_ALLOWED_DEFAULT=True`、`UNSIGNED_EXPLICIT_CONFIRMATION_REQUIRED=True`、`AUTHENTICODE_OPTIONAL=True`、`STRICT_REQUIRE_SIGNATURE_MODE=available_when_explicitly_enabled_future_public_distribution`、`PRECONDITION_M5_0A=na_personal_use_unsigned_scope_decision_20261217_certificate_deferred_not_blocking`；`-PrintCommands` 的 `CMD_INSTALL`/`CMD_UPGRADE`/`CMD_REPAIR` 含 `--confirm-unsigned`。下列 2026-12-16 样例中的 `SIGNING_REQUIREMENT`/`PRECONDITION_M5_0A` 为历史严格口径，按新策略字段为准。
- 实际运行（非提权，2026-12-16 历史样例；2026-12-17 个人自用字段见上，exit 0）：

```text
M53_INSTALLER_DRY_RUN=1
MODE=read-only-preflight-and-plan
CHANGES_APPLIED=none
NOTE=dry-run only; no install/upgrade/rollback/repair/uninstall, no elevation/UAC, no service/process/registry/scheduled-task/ACL/SID/config mutation, no srt-win/MCP execution
ELEVATED=False
CURRENT_USER=CYS\13631
CURRENT_USER_SYSTEM_ACCOUNT=False
UAC_REQUIRED_FOR_REAL_APPLY=True (one-time UAC confirmed by human in external launcher; this script never elevates)
ELEVATION_NOTE=non-elevated session: dry-run needs no elevation; real installer requires one-time UAC confirmed by user
SANDBOX_ENABLED_DEFAULT=false
CONTRACT_VERSION_EXPECTED=1
SANDBOXD_VERSION_PLACEHOLDER=0.1.0-dev
NO_LOCALSYSTEM_SERVICE=True (per-user background process only; no LocalSystem service/daemon)
NO_SILENT_AUTO_UPGRADE=True (explicit authorization required for upgrade/rollback)
SIGNING_REQUIREMENT=M5-0A Authenticode signed installer + publisher pin + SHA256 pin; unsigned/mismatched/expired/revoked/unknown publisher rejected fail-closed
EXPECTED_PUBLISHER=NOT_PROVIDED
EXPECTED_SHA256=NOT_PROVIDED
INSTALLER_CHECK=NOT_CHECKED (no path provided; script does not guess paths)
SANDBOXD_CHECK=NOT_CHECKED (no path provided; script does not guess paths)
BUNDLE_CHECK=NOT_CHECKED (no -BundleDir/-ManifestPath provided; script does not guess paths)
INSTALLER_STATE_CHECK=NOT_CHECKED (no -InstallRoot provided; script does not guess install paths)
LIFECYCLE_STATE_CHECK=NOT_CHECKED (no -StateRoot provided; real ~/.pieqi is not accessed)
CONFIG_CHECK=NOT_CHECKED (no -ConfigPath provided; real ~/.pieqi is not accessed)
HEALTH_CHECK=PLANNED_LIVE_DOCTOR (not executed by dry-run)
HEALTH_REQUIRED_PROBES=backend.available,acl.work_read_allowed,acl.secret_read_denied,acl.outside_write_denied,fshelper.reachable,controlplane.reachable,credential.host_secret_read_denied,isolation.management_api_denied,network.outbound_denied,env.no_host_credentials
HEALTH_FAIL_CLOSED=any required probe non-pass/missing/cancel => unhealthy => start/task refused; no silent fallback
VERSION_POLICY=install contract=1 and bundle version matches sandboxd; upgrade same major and target>=current; downgrade rejected (explicit rollback only); cross-major rejected; rollback requires recorded previous version and verified payload; explicit only
REAPER_POLICY=reclaim only non-active attempt:* ACL/SID/secret holders; active attempts and non-attempt principals (installer SID/host) untouched; idempotent
PLAN_STEP[0]=preflight: elevation status, bundle manifest/signature/publisher/hash, existing install/version/health/rollback availability, explicit user authorization
PLAN_STEP[1]=install: signed elevated installer verifies bundle fail-closed -> per-user versions/<version> layout + ACL plan (user full, sandbox SID deny) -> lifecycle install -> consent_required; no autostart/start/consent; no LocalSystem service
PLAN_STEP[2]=upgrade: explicit authorization only (no silent auto upgrade); contract/same-major/no-downgrade gate; stage new payload; drain active tasks; timeout abort keeps old version/process; retain previous payload
PLAN_STEP[3]=rollback: explicit; verify previous payload hashes; drain timeout abort keeps current version; restore previous payload/state; reaper orphan attempt ACL/SID/secret holders
PLAN_STEP[4]=repair: idempotent; intact payload reapplies ACL plan; missing/corrupt payload requires verified same-version bundle; refused while running/draining/not_installed
PLAN_STEP[5]=uninstall: drain timeout abort keeps running process/payload/state/consent; success removes payload/state/SID, unregisters autostart, reaps orphans; repeated idempotent; reinstall idempotent
PLAN_STEP[6]=reaper: old/orphan attempt:* ACL/SID/secret holders reclaimed; active/non-attempt untouched; repeated idempotent
PLAN_STEP[7]=audit/log: installer audit records sanitized (token/secret/home redacted); no plaintext credentials
MANUAL_AUTHORIZATION_STEP[1]=verify Authenticode signature, publisher pin and SHA256 of installer/bundle out of band
MANUAL_AUTHORIZATION_STEP[2]=user must be present and confirm one-time UAC; no unattended elevation
MANUAL_AUTHORIZATION_STEP[3]=explicit user authorization for upgrade/rollback/repair/uninstall (never silent/automatic)
MANUAL_AUTHORIZATION_STEP[4]=after install, run live doctor positive/negative probes before enabling sandbox.enabled (default stays false)
MANUAL_AUTHORIZATION_STEP[5]=after rollback/repair, re-run live doctor and ACL-SID reaper before resuming tasks
ROLLBACK_PLAN=abort on drain timeout/health fail/version mismatch/signature mismatch; keep previous payload and running old process; explicit rollback + doctor revalidate + ACL-SID reaper; never silent fallback
PRECONDITION_M5_0A=signed native installer with Authenticode publisher + SHA256 pin required (blocking; cert procurement external)
PRECONDITION_M5_3=elevated installer with UAC user confirmation required (blocking real drill)
PRECONDITION_USER=explicit user authorization and user present for UAC; no unattended elevation
PRECONDITION_FAKE_TESTS=cd sandboxd && go test ./installer -count=1 covers fake OS/verifier/elevation/reaper/dry-run script
REAL_ELEVATED_INSTALL_STATUS=NOT_EXECUTED (dry-run/fake only in this ticket)
```

- `-PrintCommands` 实际输出 `M53_INSTALLER_COMMANDS_ONLY=1` 与 `CMD_*` 占位（`CMD_INSTALL`/`CMD_UPGRADE`/`CMD_ROLLBACK`/`CMD_REPAIR`/`CMD_UNINSTALL`/`CMD_REAPER`/`CMD_DOCTOR_LIVE`/`CMD_ENABLE_CONFIG`），exit 0，不执行。
- 脚本测试：ASCII/无 BOM、param 块无 `[switch]$Apply/$Install/$Commit`；`[System.Management.Automation.Language.Parser]::ParseFile` 0 error；默认 dry-run 输出含 `CHANGES_APPLIED=none`；`-PrintCommands` 走 commands-only 分支；针对临时 bundle/state 目录只读 preflight 输出 `BUNDLE_HASH_OK=True`、`ROLLBACK_AVAILABLE=True` 等。

## 7. 测试与结果（2026-12-16，本 worktree）

新增测试文件：`signature_test.go`、`bundle_test.go`、`engine_install_test.go`、`engine_upgrade_test.go`、`engine_upgrade_failure_test.go`、`engine_repair_uninstall_test.go`、`reaper_test.go`、`audit_test.go`、`state_test.go`、`script_test.go`、`helpers_test.go`。

覆盖点：

- 签名 fail-closed：缺签名/状态非 Valid/链不受信/过期/未生效/有效期缺失/撤销/未检查撤销/未知或 pin 缺失发布者/缩略图不匹配/verifier 报错/真实占位不可用。
- bundle：合法校验与 verifier 调用 entry point；篡改哈希/缺文件/大小不符 → `ErrHashMismatch`；manifest 缺失/坏 JSON/schema/版本/契约/发布者/entry point 未列出/空 files/路径遍历/绝对路径/反斜杠/重复/坏 SHA；manifest 与 signer 发布者不一致或未 pin。
- 安装：`PlanInstall` 不触碰 OS；成功安装到 `consent_required`、无自启/无进程/无 consent、payload/ACL/SID 落地、无服务/注册表/计划任务调用、调用序列 `ensure_sid`→`apply_acl`→`write_file`；非提权/无用户确认/签名失败不改状态；错误版本/契约拒绝；payload 写入失败与状态保存失败清理 compensations（目录/SID/lifecycle 状态恢复）；同版本重装幂等不重写。
- 升级/回滚：禁止未显式授权；同版本幂等；正常升级保留旧 payload、记录 previous；回滚恢复旧版本、清理被回滚目录、重复回滚拒绝；降级/跨 major/契约不符在写盘与 drain 前拒绝；drain 超时 abort 保留旧进程/旧版本/payload；升级 payload 写入失败与状态保存失败保留旧状态并补偿 lifecycle；previous payload 篡改时回滚 `ErrRollbackPayloadInvalid` fail-closed。
- repair/卸载/重装：repair 幂等不重复 ACL；缺文件无 bundle 拒绝、错版本 bundle 拒绝、same-version bundle 恢复；running 时 repair 拒绝；卸载 drain 超时 abort 保留状态/文件/进程；成功后清理 payload/state/SID、回收孤儿 attempt ACL/SID/secret holder、保留非 attempt；重复卸载幂等；卸载后重装成功。
- reaper：活跃/非活跃 attempt、前缀边界 `t1:1` vs `t1:10`/`t10:1`、非 attempt（`host:admin`/installer SID）不误伤、重复幂等、ctx 取消不改 OS、nil OS 拒绝、审计事件。
- 审计/脱敏：`SanitizeText` 脱敏 token/secret/bearer/PIEQI_*/home 并截断；verifier 错误审计不泄漏；损坏状态 fail-closed；Disabled OS/Elevation 占位；状态迁移表合法/非法。
- 脚本：纯 ASCII/无 BOM；param 块无 apply/install/commit 开关；PS Parser 0 error；默认 dry-run/`-PrintCommands`/临时目录只读 preflight（bundle 哈希、state、rollback、lifecycle 状态）。

命令与原始输出：

```text
$ cd sandboxd && go test ./... -count=1
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.860s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	2.822s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	2.140s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.352s
ok  	github.com/chenys101/pieqi/sandboxd/installer	6.819s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.277s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ cd sandboxd && go vet ./...
（无输出，exit 0）
```

全部测试仅使用 `t.TempDir()`/内存 fake；未执行任何真实提权、UAC、服务、注册表、计划任务、ACL/SID 修改、真实 srt-win/MCP 或机器级命令；未访问运行中 pieqi/3000、未写真实 `~/.pieqi`、未跑 e2e。

## 8. 未决 / 后续票

- **M5-0A（2026-12-17 个人自用 N/A / deferred）**：用户决策个人自用不做强制 Authenticode 签名；默认安装器允许未签名（manifest SHA-256 + 显式确认），不采购证书/不强制 pin/时间戳/吊销检查；`RealAuthenticodeVerifier` 只读 WinVerifyTrust 保留为可选/严格模式（`RequireSignature=true`）使用，未来对外分发/公共下载/多机部署再重新启用 M5-0A 证书与签名发布流水线（详见 `docs/notes/sandbox-m5-0a-personal-scope.md`、`docs/notes/sandbox-m5-3-authenticode.md`）。
- **真实提权安装演练**：需 M5-0A + M5-3 真实提权 installer + M5-2a/2b 控制面/真实自启/进程控制 + M5-6 用户 UAC 在场；本票不执行 `install/upgrade/rollback/repair/uninstall` 真实操作，真实自启 provider/进程控制仍为禁用占位。
- **真实 OSAdapter**：真实 ACL/SID 物化（icacls/Windows API/账户清理）、服务/注册表/计划任务适配未实现（v1 设计本身不设 LocalSystem 守护）；当前只有 fake 与禁用占位，需在真实安装器票中实现并复核 M5-0A 签名与 UAC 流程。
- **真实 doctor 活探/安装后接线**：安装/回滚/repair 后的 live doctor 正反探针与 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 真实适配仍未接线（沿用 M5-4/M5-6 未决）；本票 dry-run 仅打印计划，不伪造健康。
- **WFP/沙箱账户/srt-win 安装**：一次性提权 installer 的 WFP、沙箱账户创建、srt-win 安装/升级、profile grant 等真实物化不在本票范围，当前仅以 SID/ACL 计划与 fake 表达。
- **真实活跃任务对账**：`Reaper.Reap` 的 active attempts 由运行期调用方注入；安装器回滚/卸载调用时假定 drain 后零活跃（v1 单用户）；与生产 `sandbox_leases`/AttemptRegistry 的自动接线留 M5-6。
- **脚本与 Go 引擎 CLI 接线**：`sandboxd` 尚无 installer/lifecycle CLI 子命令，脚本 `CMD_*` 为计划形态，需后续票接线后按实际 CLI 更新。
- `sandbox.enabled` 默认仍为 `false`。

## 9. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-3-prep`（分支 `m5-3-prep`）并本地 commit；未 push、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死 pieqi、未调用 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`、未绑 3000、未跑 e2e。
- 未执行真实提权/UAC/安装/卸载/升级/repair/启动/停止任何服务或后台进程；未改注册表/计划任务/启动项/账户/防火墙/ACL/SID/审计策略；未执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`。
- 测试全部使用 `t.TempDir()`/内存 fake；脚本默认只读 dry-run，无 apply/install/commit 开关；未创建 `.tmp-m5-3` 残留。
