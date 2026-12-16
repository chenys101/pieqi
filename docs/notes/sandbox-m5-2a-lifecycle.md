# 沙箱 v5 M5-2a：每用户后台进程生命周期

- 状态：已实现设计 + 可测骨架/状态机（仅本地分支 `m5-2a` 提交，不 push、不打 tag）。
- 分支/基线：`m5-2a`，从 `2b891e4`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-m5-2a`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-2a 定义）、`docs/notes/sandbox-v5-plan.md`（sandboxd 两层/显式同意/无 LocalSystem/升级 drain）、`docs/notes/sandbox-m5-0b-contract-spike.md`、`docs/notes/sandbox-m5-1-module.md`、`sandboxd/go.mod`、`sandboxd/version/version.go`。
- 范围：`sandboxd/lifecycle` 包——每用户后台进程状态机、显式同意门、登录自启抽象、单实例互斥/陈旧 PID、原子状态存储、版本兼容策略、升级/回滚/卸载/repair 语义与 fake 测试。**本票不安装任何真实组件、不写注册表/启动项/计划任务/服务、不启停真实后台进程**；`sandbox.enabled` 默认仍为 `false`。真实自启注册/卸载与安装器留 M5-3，真机演练留 M5-6，控制面管道启动/停止协作留 M5-2b。

## 1. 模型与状态机

状态（`State`）：`not_installed` / `consent_required` / `installed` / `stopped` / `running` / `draining`。

事件（`Event`）：`install` / `grant_consent` / `decline_consent` / `revoke_consent` / `enable_autostart` / `disable_autostart` / `start` / `begin_drain` / `drain_complete` / `drain_timeout` / `stop` / `process_exit` / `upgrade_start` / `upgrade_complete` / `rollback` / `uninstall` / `repair`。

语义：

- `not_installed`：未安装；`install` 只写入模拟 payload manifest 并进入 `consent_required`，不写自启、不启动、不记录同意。
- `consent_required`：payload 已安装但**无有效显式同意**；不注册自启、不启动进程。`grant_consent` → `installed`；`decline_consent` 保持 `consent_required`（自启注销、同意清空）；`repair`/`uninstall` 合法。
- `installed`：有效同意已记录、未运行（自启可已注册）；`start` → `running`；`stop` → `stopped`；`revoke_consent` → `consent_required`；`upgrade_complete`/`rollback`/`repair` → `installed`；`uninstall` → `not_installed`。
- `stopped`：有效同意仍在、进程已干净停止；`start` → `running`；`upgrade_complete`/`rollback`/`repair` → `installed`；`revoke_consent` → `consent_required`；`uninstall` → `not_installed`。
- `running`：后台进程存活；`begin_drain` / `upgrade_start` / `uninstall` → `draining`；`stop` / `process_exit` → `stopped`。
- `draining`：停止/升级/卸载中等待活跃任务排空；`drain_complete` → `stopped`；`drain_timeout` → `running`（abort/回滚）；`stop` → `stopped`。

唯一合法迁移表在 `sandboxd/lifecycle/state.go` 的 `transitions`；`Transition(state, event)` 对非法迁移返回包装 `ErrIllegalTransition`。典型非法迁移：未同意/未安装时 `start`、`grant_consent` 只能从 `consent_required`、`running` 中 `install`/`grant_consent`/`enable_autostart`/`repair`、`draining` 中 `start`/`upgrade_start`/`uninstall`/`repair`。

Manager 额外约束：`Start`/`EnableAutostart` 在 `consent_required` 显式返回 `ErrConsentRequired`；`Start` 在 `running` 幂等不重复启动；`Stop` 在 `stopped`/`consent_required`/`not_installed` 幂等；重复 `Uninstall` 幂等。

## 2. 显式同意门

- `ConsentRecord{Version, User, GrantedAt}`：同意文本/范围版本 `ConsentVersion = 1`、用户、UTC 时间。
- `ConsentRecord.Validate(currentUser, now)`：版本必须等于 `ConsentVersion`（版本升级要求重新同意）；用户必须是当前用户且非保留系统/服务账户；时间非零且不得超前当前时间 5 分钟以上。
- 门禁：未同意（`consent_required` 或 consent 缺失/无效）时 `Start` 与 `EnableAutostart` 拒绝（`ErrConsentRequired`，包装 `ErrConsentInvalid`）；不注册自启、不调用进程启动。
- 拒绝/撤回同意：
  - `DeclineConsent`：仅 `consent_required`；注销自启、清空同意，状态保持 `consent_required`。
  - `RevokeConsent`：注销自启、清空同意；若 `running` 则先 drain，drain 超时/失败时**强制停止**后进入 `stopped`，再迁移回 `consent_required`（后台已停止、自启已注销）；重新启用必须再次显式 `GrantConsent`。
- 状态文件损坏恢复后回落为 `not_installed` 且无 consent（fail-closed），不会自动启动或写自启。

## 3. 登录自启：机制选项、推荐与安全理由

| 机制 | 优点 | 风险/代价 | 结论 |
|---|---|---|---|
| `run_key`（HKCU\Software\Microsoft\Windows\CurrentVersion\Run） | 实现简单、无需管理员、仅当前用户 | 可见性/元数据弱，易被当作隐蔽持久化；无延迟/重试语义；仅有字符串值 | **不默认**；保留 provider/计划描述供兼容 |
| `startup_folder`（`%APPDATA%\...\Startup\*.lnk`） | 用户可见、易清理、无需管理员 | 需要 IShellLink 物化快捷方式；无延迟/重试语义；策略环境可能禁用 | 作为降级/回退机制 |
| `scheduled_task`（每用户 `ONLOGON` 任务，`/RU <当前用户> /RL LIMITED`，交互令牌、不存密码，可延迟启动） | 每用户、无需管理员、可通过 Task Scheduler 审计/枚举、支持延迟启动与干净注销、不保存凭据、不做 LocalSystem | 需要 Task Scheduler COM/XML（M5-3）；任务配置错误需校验 | **推荐默认**（`RecommendedAutostartMechanism = scheduled_task`） |

无论哪种机制都必须满足：`User` 只能是当前登录用户（大小写不敏感匹配），拒绝 `LocalSystem`/`SYSTEM`/`NT AUTHORITY\*`/`LocalService`/`NetworkService`/`S-1-5-18/19/20`、`NT SERVICE\*`、`*\SYSTEM`、机器账户（`$` 结尾）；拒绝 `IsService` 配置；可执行路径必须为绝对路径；provider 机制必须与 spec 一致。

本票实现：

- `AutostartProvider` 接口：`Mechanism` / `Register` / `Unregister` / `Status`，幂等。
- `MemoryAutostartProvider`（内存 fake，带调用计数）与 `FileAutostartProvider`（由调用方给定临时目录写 `autostart.json`，原子写 0600，用于跨实例持久化/清理测试）。
- `WindowsAutostartProvider`：真实系统入口的**禁用占位**，所有方法返回 `ErrSystemMutationDisabled`，绝不执行 `reg add`/`schtasks`/Startup 写入/服务 API。
- `PlanWindowsAutostart`：仅生成 `WindowsAutostartPlan` 字符串描述（HKCU Run 路径 / Startup .lnk 路径 / `schtasks /Create ... /SC ONLOGON /RU <user> /RL LIMITED`），不执行任何命令，不包含 LocalSystem。
- 真实注册/注销实现留 M5-3 提权 installer；M5-6 做真机演练。用户在显式同意后、且处于 `installed`/`stopped` 才允许 `EnableAutostart`；`RevokeConsent`/`DeclineConsent`/`Uninstall` 自动注销。

## 4. 升级 / drain / 回滚 / 卸载 / repair

### 4.1 版本兼容策略（对齐 M5-1）

- `VersionInfo{Version, ContractVersion}` 对应 `sandboxd/version.Version` 与 `version.ContractVersion()`（即 `contract.ContractVersion`，当前 `0.1.0-dev` / contract `1`）。`DefaultVersionPolicy()` 直接取 M5-1 单一来源，不复制常量。
- `CheckInstall`：语义化版本合法（`MAJOR.MINOR.PATCH[-pre][+build]`）且 `ContractVersion == policy.ContractVersion`，否则 `ErrVersionInvalid` / `ErrContractIncompatible`。
- `CheckUpgrade(current, target)`：双方契约必须等于策略版本；必须同 major（跨 major 需安装器迁移，返回 `ErrVersionIncompatible`）；`target >= current`（同版本幂等；降级返回 `ErrDowngradeNotAllowed`，必须走显式 `Rollback`）。
- `CheckRollback(current, previous)`：双方契约兼容、同 major、`previous <= current`，否则 `ErrVersionIncompatible` / `ErrContractIncompatible`。
- Manager：`Install` 记录 `CurrentVersionInfo()`；`Upgrade` 先校验再 drain（校验失败不改状态）；成功后记录 `PreviousVersion`/`PreviousContractVersion`；`Rollback` 要求 `PreviousVersion` 非空（否则 `ErrNoRollbackTarget`），成功后清空 previous（重复回滚报错）。

### 4.2 drain 与超时 abort/回滚

流程（`running`）：`begin_drain` → 持久化 `draining` → `ProcessController.Drain(ctx, pid, timeout)`（Manager 同时施加 `context.WithTimeout`）→ 排空到零活跃任务 → `ProcessController.Stop` 停后台 → `drain_complete` → `stopped` → 应用升级/回滚/卸载。

超时/失败 abort：

- `Upgrade` / `Rollback`：`drain` 超时或失败时发出 `drain_timeout` 回到 `running`，PID 不变、旧版本继续运行、`PreviousVersion` 不变，返回 `ErrDrainTimeout`（或 drain 错误）；不杀任务、不强行升级/回滚。
- `Uninstall`：drain 超时同样 abort 回 `running`，自启、payload manifest、consent 全部保留。
- `RevokeConsent` 例外：撤回同意必须停止后台，drain 超时后强制 `Stop` 并继续清同意/自启（若强制停止失败则返回错误）。
- `ProcessController.Stop` 失败视为 abort：回到 `running` 并保留状态。
- 正常升级成功后处于 `installed`（不再运行），自启登记保持并幂等重注册；回滚同理。
- 显式升级/回滚不提供静默自动升级；`contract_version`/`version` 不兼容一律拒绝。

### 4.3 卸载与 repair

- `Uninstall`：`not_installed` 幂等（注销自启、清理残留 payload、删状态文件）；`consent_required`/`installed`/`stopped` 注销自启 → 删 payload 目录 → `uninstall` → `not_installed` → 删除状态文件；`running` 先 drain（超时 abort 不清理）；`draining` 拒绝（`ErrDrainInProgress`）。任何一步失败返回错误、不推进迁移。
- `Repair`：允许 `consent_required`（保留无同意状态、重写 payload manifest）与 `installed`/`stopped`（校验同意与版本、重写 manifest、按已保存规格幂等重注册自启、迁移到 `installed`）；`not_installed`/`running`/`draining` 返回 `ErrRepairNotAllowed`/非法迁移。

## 5. 无 LocalSystem 边界

- 每用户后台进程身份只能是当前登录用户；Manager 启动时用 `SystemProbe.CurrentUser()` 与 `IdentityConfig` 调 `ValidatePerUserIdentity`：
  - `IdentityConfig.IsService == true` ⇒ `ErrSystemIdentityForbidden`；
  - 配置用户/当前用户为保留系统/服务/机器账户（`LocalSystem`、`SYSTEM`、`NT AUTHORITY\SYSTEM/LocalService/NetworkService`、`NT AUTHORITY\*`、`NT SERVICE\*`、`S-1-5-18/19/20`、`*\SYSTEM`、`*$`）⇒ `ErrSystemIdentityForbidden`；
  - 配置用户不是当前用户 ⇒ `ErrNonCurrentUser`；
  - 空用户 ⇒ `ErrInvalidIdentity`。
- 自启 spec、`AutostartProvider.Register`、`PlanWindowsAutostart` 复用同一身份校验；consent 用户同样拒绝保留账户。
- 真实 OS 服务（Windows Service Control Manager/LocalSystem 守护）**不在设计内**；本包不导入服务 API，不提供服务安装路径。

## 6. 单实例、互斥、陈旧 PID 与状态文件

- 单实例锁 `InstanceLock`：锁路径为 `<RootDir>/lifecycle.lock` 目录；先在临时目录写 `owner.json{PID,Token,CreatedAt}` 再原子 `os.Rename` 到锁路径（避免空文件竞争），已存在则读取 owner：
  - owner PID 存活 ⇒ `ErrAlreadyRunning`；
  - owner PID 已死或 owner 损坏 ⇒ 回收锁后重试（陈旧 PID 恢复）；
  - Release 校验 token，不匹配返回 `ErrLockNotOwned` 且不删他人锁；`Close` 幂等。
- Manager 内所有操作由互斥锁串行化；`Store` 内部另加互斥（Windows 并发 `os.Rename` 同一目标会报 Access denied，已通过串行化+临时文件原子替换规避）。
- 状态文件 `<RootDir>/lifecycle-state.json`（`SchemaVersion=1`）：
  - 原子写：同目录 `.tmp-*`（0600）→ Chmod → Write → Sync → Close → `os.Rename`；失败清理临时文件；
  - 权限检查：`PrivateModeOK` 要求 group/other 位全 0；非 Windows 平台 `Load` 拒绝非私有权限（`ErrInsecurePermissions`）；Windows 上 Go mode 位不反映 ACL，`Load` 暂不按 mode 拒绝，依赖用户 profile ACL 与 M5-3 installer 收紧 ACL（已在文档标注限制）；
  - 损坏恢复：JSON/schema/状态非法时把文件重命名为 `lifecycle-state.json.corrupt.<UnixNano>` 隔离，返回默认 `not_installed` + `ErrStateCorrupt`；Manager 启动时以 `RecoveredFromCorruption=true` 继续，无 consent fail-closed；
  - 陈旧 PID 恢复：Manager 启动加载 `running`/`draining` 时若 `ProcessController.Alive(pid)` 为 false（或 PID<=0），重置 PID=0、`LastError=stale_pid_recovered`，同意有效则 `stopped`，否则 `consent_required` 并清空 consent；
  - `ProcessExit(pid)`：运行中进程崩溃/被外部终止时 `running` → `stopped`、PID=0；PID 不匹配拒绝。

## 7. 代码布局

```text
sandboxd/lifecycle/
  state.go        状态/事件/唯一合法迁移表
  errors.go       哨兵错误
  version.go      VersionInfo/VersionPolicy/信号语义比较
  identity.go     当前用户/无 LocalSystem 校验
  consent.go      ConsentRecord（版本/用户/时间）
  autostart.go    机制枚举/推荐；Provider 接口；Memory/File fake；Windows 禁用占位+计划
  process.go      ProcessController 接口；FakeProcessController；Unavailable 占位
  probe.go / probe_windows.go / probe_other.go  OS 查询探针（只读）
  store.go        持久化状态/schema/原子写/损坏隔离/载荷 manifest
  lock.go         单实例目录锁/token/陈旧 PID 回收
  manager.go      生命周期门禁/升级/回滚/卸载/repair/对账
  *_test.go       状态机/版本/身份/自启/存储/锁/manager 测试
```

测试文件（`*_test.go`）：`state_test.go`、`version_test.go`、`identity_test.go`、`autostart_test.go`、`store_test.go`、`lock_test.go`、`manager_helper_test.go`、`manager_consent_test.go`、`manager_upgrade_test.go`、`manager_uninstall_test.go`、`manager_recovery_test.go`、`manager_identity_test.go`。

## 8. 测试结果（2026-12-16，本 worktree）

```text
$ cd sandboxd && go test ./... -count=1
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.617s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	2.692s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ cd sandboxd && go vet ./...
（无输出，exit 0）

$ go test github.com/chenys101/pieqi/sandboxd/... -count=1   # 根目录，经 require+replace
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.648s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.243s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

覆盖点：

- 状态机合法/非法迁移表穷举（`TestStateMachineLegalAndIllegalTransitions`）。
- 显式同意门：未同意拒绝 Start/EnableAutostart、拒绝/撤回同意清空并停止、撤回超时强制停止（`TestConsentGateInstallStartAutostartRevoke`、`TestDeclineConsentAndRevokeDrainTimeoutForcesStop`）。
- drain 超时 abort：升级/回滚/卸载 drain 超时回到 running、版本/进程/payload/自启不变；正常升级→回滚→重复回滚拒绝（`TestUpgradeDrainTimeoutAbortAndRollback`、`TestRollbackDrainTimeoutAbort`、`TestUninstallDrainTimeoutAbortAndIdempotentCleanup`）。
- 卸载清理/重复幂等/重开幂等、consent_required 卸载、repair 状态门（`TestUninstallFromConsentRequiredAndRepair`）。
- 无 LocalSystem/服务账户/非当前用户拒绝（`TestIdentityAndConsentValidation`、`TestManagerRejectsSystemAndNonCurrentIdentity`）。
- 单实例锁/锁 token/陈旧 PID/损坏锁/并发抢占（`TestSingleInstanceLockAndStalePIDRecovery`、`TestSingleInstanceLockConcurrentAcquire`、`TestManagerSingleInstanceAndConcurrentStart`）。
- 状态文件原子写/损坏隔离恢复/权限位检查/并发 Save 无损坏（`TestStoreRoundTripAtomicAndPermissions`、`TestStoreCorruptionRecovery`、`TestStoreConcurrentSaveAtomic`、`TestManagerCorruptStateRecoveryFailClosed`）。
- 陈旧 PID 恢复（running/draining/无同意/存活保持）、ProcessExit（`TestManagerStalePIDRecoveryAndProcessExit`）。
- 版本兼容检查（解析/比较/契约/major/降级/回滚）（`TestVersionCompatibilityPolicy`）。
- fake 自启 provider 内存/文件持久化、Windows 禁用占位与计划描述（`TestAutostartFakeProvidersAndWindowsDisabledPlan`）。

全部使用 `t.TempDir()`；未执行任何真实注册表/启动项/计划任务/服务/安装/真实进程操作；未启动 `cmd/sandboxd` 常驻、未绑 3000、未跑 e2e、未写真实 `~/.pieqi`、未改 `sandbox.enabled`。

## 9. 未决 / 后续票

- **真实自启安装/卸载**：Windows Scheduled Task / Startup .lnk / HKCU Run 的真实物化需 M5-3 一次性提权 installer（签名 exe、UAC 确认、禁止静默自动升级、回滚/repair/ACL-SID reaper）；本票只提供接口、fake 与计划描述。
- **真实 OS 集成**：`ProcessController` 真实实现（启动/健康/进程树/drain 零活跃判据）待 M5-2b 控制面与 M5-6 真机演练；`OSProbe.ProcessAlive` 仅只读查询，单测未使用真实 pid 杀死/启动场景。
- **与 M5-2b 协作**：命名管道控制面（DACL 拒绝沙箱、对端令牌校验、服务端约束）启动/停止后台进程时必须先检查本包同意/版本/单实例状态；`running`/`draining` 的活跃任务计数由 M5-2b 控制面提供，drain 超时 abort 不杀任务。
- **Windows 状态文件 ACL**：mode 位检查在 Windows 上不适用，真实 ACL 收紧（仅当前用户可读写、拒绝沙箱账户）需 M5-3 installer/启动期检查补齐；本票保留 `PrivateModeOK` 与非 Windows 强制检查。
- **版本/发布**：`version.Version` 仍为占位 `0.1.0-dev`；正式 `sandboxd/vX.Y.Z` tag/制品 hash 元数据与 M5-3/M5-5 对齐；跨 major 升级需安装器迁移流程。
- **多用户/多实例命名空间**：当前单实例锁按 RootDir（每用户数据目录）隔离；多用户/多会话共存命名空间与冲突策略留后续；`ProcessExit`/崩溃后自动恢复策略（是否重启）不在本票（不静默重启）。

## 10. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-2a`（分支 `m5-2a`）并本地 commit；未 push、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死 pieqi、未调用 `/api/admin/restart`、未写真实 `~/.pieqi`、未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令；未安装/启动/停止真实后台进程；未修改注册表 Run/启动项/计划任务/服务；`sandbox.enabled` 默认仍为 `false`。
- 临时目录（如 `.tmp-m5-2a`）未创建；测试仅使用 `t.TempDir()`。
