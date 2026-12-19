# 沙箱 v5 M5-2a：Windows 每用户登录自启适配器骨架（计划/假 OS 测试，不实际注册系统项）

- 状态：已实现可测试骨架（仅本地分支 `autostart-adapter` 提交，不 push、不打 tag）。
- 分支/基线：`autostart-adapter`，从 `fecd4e4`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-autostart-adapter`。
- 依据：`docs/notes/sandbox-m5-2a-lifecycle.md`（推荐 `scheduled_task` ONLOGON `/RL LIMITED` 交互令牌不存凭据、Startup 文件夹回退、不默认 HKCU Run、`WindowsAutostartProvider` 禁用占位）、`docs/notes/sandbox-m5-6-daemon-config.md`（`sandboxd run --config`）、`sandboxd/lifecycle/*`、`sandboxd/config/*`。
- 范围：在 `sandboxd/lifecycle` 增加 OS 命令抽象 `CommandRunner`/`FakeCommandRunner`/真实 runner 定义、`WindowsScheduledTaskAutostart` 适配器（任务定义/命令规格/XML 描述、Enable/Register/Disable/Remove/Unregister/Status、结构化脱敏错误、默认拒绝真实系统修改 gate）、`StartupFolderFallback` 显式非默认计划、`AutostartSpec`/`AutostartEntry`/持久化状态新增 `ConfigPath` 透传，以及与 `Manager` 显式同意/撤回/升级/卸载/repair 协作的 fake 测试。
- 不做：**不实际调用 `schtasks /Create|/Delete|/Change`、不写注册表 Run、不写 Startup 目录、不创建/启停 Windows 服务、不写任务 XML 文件、不改账户/防火墙/ACL/审计策略、不提权/UAC**；不启动/重启 pieqi、不访问 3000、不写真实 `~/.pieqi`、不绑 3000、不跑 e2e、不执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍为 `false`。真实任务注册/注销与 XML/快捷方式物化留 M5-3 提权 installer；真机登录自启演练留 M5-6（用户在场）。

## 1. 代码布局

```text
sandboxd/lifecycle/
  autostart_adapter.go       CommandRunner/CommandOutput/FakeCommandRunner、AutostartError（脱敏错误码）、
                              WindowsScheduledTaskAutostart（Enable/Register/Disable/Remove/Unregister/Status）、
                              WindowsScheduledTaskDefinition/Commands/XML、任务名与 Windows 路径/主体校验、
                              StartupFolderFallback 计划（不写文件）
  autostart_runner_exec.go    ExecCommandRunner 定义（os/exec；AllowRealCommands 默认 false，零值不执行）
  autostart.go               AutostartSpec/AutostartEntry 新增可选 ConfigPath（Memory/File 透传，兼容既有测试）
  errors.go                  新增 ErrApplyRequiresInstaller 哨兵
  store.go / manager.go      PersistedState 新增 autostart_config_path；Enable/Reconcile 持久化/重放 ConfigPath，
                              Decline/Revoke/Disable 清空
  autostart_adapter_test.go  fake runner 命令序列/参数安全/幂等/错误/超时/取消/脱敏/XML/Startup 计划/
                              Manager consent 协作/源码审计
```

- 独立 module 内部仍只依赖标准库与同 module 包；未改 `contract`/`controlpipe`/`doctor`/`daemon`/`installer` 行为。
- `AutostartProvider` 接口保持 `Mechanism/Register/Unregister/Status` 兼容；`WindowsScheduledTaskAutostart` 实现该接口并提供显式 `Enable`/`Disable`/`Remove`。旧 `WindowsAutostartProvider` 禁用占位保持不变（所有方法返回 `ErrSystemMutationDisabled`）。
- `MemoryAutostartProvider`/`FileAutostartProvider` 仅新增透传可选 `ConfigPath`；现有 `Args` 语义与测试不变。

## 2. 任务定义与命令规格

- 任务名：`\Pieqi\Sandboxd-<sanitized user>-<sanitized session>-<hash12>`。hash 为 `sha256(lower(user) + "\x00" + session + "\x00pieqi-sandboxd")[:12]`，含用户/session/hash 防碰撞；`ValidateWindowsTaskName` 拒绝空/超长（>238）、无固定前缀、控制字符/换行、通配符 `*?`、`<>|:"`、内嵌路径分隔符与 `..`。`SessionID` 为空默认 `interactive`，仅允许 `[A-Za-z0-9._-]`（≤64）。
- 动作规格：固定 `"<sandboxd.exe>" run --config "<config path>"`；`ConfigPath` 必填且为 Windows 绝对路径；不接受额外 `Args`（防参数覆盖/注入）。
- `schtasks` 参数（无双引号拼接 shell，参数数组直接交 runner）：
  - Query（只读）：`schtasks /Query /TN <task> /XML`
  - Create：`schtasks /Create /SC ONLOGON /RL LIMITED /RU <current user> /TN <task> /TR <action> /F`
  - Change：`schtasks /Change /TN <task> /TR <action> /RU <current user> /RL LIMITED`
  - Disable：`schtasks /Change /TN <task> /DISABLE`
  - Delete：`schtasks /Delete /TN <task> /F`
  - XML 方式（仅构造参数）：`schtasks /Create /TN <task> /XML <xml path> /F`（`CreateXMLArgs` 仅校验路径，不写 XML 文件）
- Enable/Register 流程：先 Query；任务存在走 Change，不存在走 Create；重复调用保持幂等。Disable/Remove 先 Query，任务不存在直接成功（幂等，无 Delete 调用）；Status 仅 Query。
- XML 定义（`BuildWindowsScheduledTaskXML`）：`LogonTrigger` + `UserId`（`DelayedStart` 时加 `Delay=PT30S`）、`Principal/LogonType=InteractiveToken`、`RunLevel=LeastPrivilege`、`DisallowStartIfOnBatteries=false`（`AllowStartIfOnBatteries=true`）、`StopIfGoingOnBatteries=false`（`DontStopIfGoingOnBatteries=true`）、`StartWhenAvailable=true`、`Exec/Command` + `Exec/Arguments`（XML 转义）。
- 不存密码/凭据：命令与 XML 均不含 `/RP`、`<Password>`、`LogonType=Password`；不指定 `SYSTEM`/`LocalSystem`/服务账户/机器账户，不使用 `/RL HIGHEST`。

## 3. 安全边界与 fail-closed

- 主体校验（`validateTaskPrincipal`）：仅当前登录用户（大小写不敏感）；拒绝保留系统/服务账户（复用 `IsReservedSystemAccount`：`SYSTEM`/`LocalSystem`/`NT AUTHORITY\*`/`NT SERVICE\*`/`S-1-5-18/19/20`/`*\SYSTEM`/`$` 结尾机器账户）与宽泛主体（`Everyone`/`Users`/`Authenticated Users`/`Administrators`/`Guests`/`Anonymous`/`INTERACTIVE`/`Service`/`Batch`/`*` 及对应 SID）；拒绝控制字符、通配符、引号与 `/\[]:|<>+=;,`。
- 路径校验（`validateWindowsPath`）：必须为 Windows 绝对路径（盘符 `X:/` 或 `X:\` 或 UNC `\`）；拒绝相对路径、控制字符/换行、通配符 `*?`、引号、shell/元字符 `|&<>;%^!` 与反引号、`..` 路径段、空/首尾空白。错误信息不包含原始路径/用户名。
- 任务名校验：固定前缀/长度/字符集/路径段，拒绝换行注入与 `..`。
- 错误结构化脱敏：`AutostartError{Code, Message, cause}`，`Error()` 仅输出 `lifecycle: autostart: <code>: <message>`；错误码含 `autostart_invalid_spec`/`autostart_requires_installer`/`autostart_runner_unavailable`/`autostart_runner_forbidden`/`autostart_command_failed`/`autostart_query_failed`/`autostart_status_parse_failed`/`autostart_timeout`/`autostart_canceled`。不拼接用户名、路径、配置内容、命令 stdout/stderr 或凭据；非零退出仅报告退出码。`Unwrap()` 保留 `ErrInvalidAutostartSpec`/`ErrApplyRequiresInstaller`/`ErrSystemIdentityForbidden`/`ErrNonCurrentUser`/`ErrInvalidIdentity` 供 `errors.Is` 分类。
- 超时/取消：单条命令默认 15s 超时（`CommandTimeout` 可调）；父 context 取消耗 `autostart_canceled`，超时耗 `autostart_timeout`，预取消 context 不调用 runner。
- Error sanitization tests 断言错误字符串不含测试用户、路径、配置名、`password`/`hunter2`、原始 stderr/XML 内容。

## 4. 默认拒绝真实系统修改的 gate

- `WindowsScheduledTaskAutostart.AllowSystemChanges` 默认 `false`（`NewWindowsScheduledTaskAutostart` 不开启）：`Enable/Register/Disable/Remove/Unregister` 在调用任何 runner 前返回结构化 `autostart_requires_installer`（`errors.Is(err, ErrApplyRequiresInstaller)`），fake runner 调用数为 0；`Status` 只读 Query 允许在 gate=false 下使用注入 runner。
- 真实 runner `ExecCommandRunner{AllowRealCommands}` 双保险：零值/默认 `AllowRealCommands=false` 时 `Run` 直接返回 `autostart_runner_forbidden`（`errors.Is(err, ErrApplyRequiresInstaller)`），不调用 `os/exec`、不创建进程。只有 M5-3 提权 installer/UAC 显式批准后才允许同时开启 provider gate 与 runner gate。
- 默认/测试路径不构造也不执行真实 `schtasks.exe`/注册表/启动目录写入：测试仅用 `FakeCommandRunner` 记录命令；源码审计测试锁定 `autostart_adapter.go` 无 `os/exec`/文件写入/注册表/服务/`init()`/`AllowSystemChanges: true`/`ExecCommandRunner` 引用，`os/exec` 仅存在于 `autostart_runner_exec.go` 且 gate 位于 `exec.CommandContext` 之前，测试文件不含真实命令执行或 `AllowRealCommands: true`。

## 5. Startup 文件夹回退（显式非默认）

- `PlanStartupFolderFallback(spec, currentUser, appDataDir, session)`：仅生成 `StartupFolderFallback` 计划与路径校验，**不创建文件/目录、不执行命令、不写 .lnk**。
- 要求显式 `startup_folder` 机制（空 mechanism 视为显式 startup_folder）；**明确拒绝 `run_key`** 与其他机制，不生成 HKCU Run 默认路径；`RecommendedAutostartMechanism` 保持 `scheduled_task`，`FallbackAutostartMechanism = startup_folder`，计划 `IsDefault=false`、`FallbackFor=scheduled_task`、`RequiresMaterialization=true`。
- 路径：`<appDataDir>\Microsoft\Windows\Start Menu\Programs\Startup\PieqiSandboxd-<user>-<session>-<hash>.lnk`；校验 appDataDir 为 Windows 绝对路径、无通配符/换行/控制字符；动作同样固定 `"<exe>" run --config "<config>"`；仅当前用户、无系统/服务账户、无 LocalSystem。
- 测试使用临时目录验证计划前后目录为空（无文件/目录写入）；RunKey 机制/相对/通配/换行/缺 config/额外参数/系统账户/非当前用户/非法 session 全部 fail-closed。
- 真实快捷方式物化需 M5-3（IShellLink + 用户可见 .lnk，仍不默认启用）；策略禁用 Startup 时的降级选择与用户提示留后续。

## 6. 与 lifecycle Manager / consent 的协作

- 适配器只负责自启注册/变更/删除/查询；显式同意与生命周期状态仍由 `lifecycle.Manager` 管：
  - `consent_required`/无有效 consent：`Manager.EnableAutostart` 返回 `ErrConsentRequired`，不调用适配器 `Register/Enable`、fake runner 调用数 0。
  - `GrantConsent` 后可注册；`PersistedState` 记录 `autostart_config_path`，`Repair`/`Upgrade`/`Rollback` 的 `reconcileAutostartLocked` 重放 `ConfigPath` 并调用适配器（存在任务走 Change）。
  - `RevokeConsent`/`DeclineConsent`/`DisableAutostart`/`Uninstall` 调用 `Unregister`（Remove：Query + Delete，任务不存在幂等）并清空 consent/自启状态/config path。
  - Manager 注入默认 gate=false 的适配器时，即使已同意，`EnableAutostart` 返回 `ErrApplyRequiresInstaller`，不调用 runner、不改状态（测试锁定）。
- `ConfigPath` 透传通过 `AutostartSpec`/`AutostartEntry`/`PersistedState` 可选字段完成，不改变既有 Memory/File provider 的 `Args` 行为与旧状态 JSON 兼容性（缺省空）。

## 7. 测试结果（2026-12-16，本 worktree）

```text
$ cd sandboxd && go test ./... -count=1
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	3.971s
ok  	github.com/chenys101/pieqi/sandboxd/config	3.548s
ok  	github.com/chenys101/pieqi/sandboxd/contract	0.946s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	2.046s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	0.774s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	3.933s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	3.829s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.710s
ok  	github.com/chenys101/pieqi/sandboxd/installer	8.359s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.675s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ cd sandboxd && go vet ./...        # exit 0（无输出）
$ cd sandboxd && GOOS=linux GOARCH=amd64 go build ./...   # exit 0（无输出）
$ cd sandboxd && GOOS=linux GOARCH=amd64 go vet ./...     # exit 0（无输出）
```

新增/扩展覆盖点：

- `TestWindowsScheduledTaskAutostartCommandSpecAndTaskName`：任务名含用户/session/hash、防碰撞/非法名拒绝；Create/Change/Query/Disable/Delete 参数安全（`/SC ONLOGON`、`/RL LIMITED`、`/RU` 当前用户、无 `/RP`/`HIGHEST`/system/password/credential/控制字符/换行）、动作 `run --config`、fake 命令序列 Query→Create。
- `TestWindowsScheduledTaskAutostartIdempotentLifecycle`：Create→Change 幂等、Status XML 查询、Disable `/DISABLE` 幂等、Remove 幂等（不存在仅 Query 不 Delete）、只读查询无变更。
- `TestWindowsScheduledTaskAutostartDefaultGateRejectsSystemChanges`：默认 `AllowSystemChanges=false` 拒绝所有变更且 fake 调用 0、Status 只读可用、nil runner 拒绝、`ExecCommandRunner` 零值 gate 拒绝不执行。
- `TestWindowsScheduledTaskAutostartValidationFailClosed`：相对/缺 config/通配/换行/引号/元字符/`..`/额外 Args/错误机制/非当前用户/系统账户/宽泛主体/非法 session 全部结构化脱敏 `autostart_invalid_spec` 且 runner 0 调用。
- `TestWindowsScheduledTaskAutostartErrorsTimeoutCancelSanitized`：查询/Create 失败、调用错误、超时、父取消、预取消、Status XML 解析失败/查询失败均为结构化错误且不泄露用户/路径/配置/stderr/密码；错误含退出码但无原始输出。
- `TestWindowsScheduledTaskXMLDefinitionAndBatterySettings`：XML 交互令牌/LeastPrivilege/电池与延迟设置/`PT30S`/无密码/Highest/LocalSystem/credential；DelayedStart=false 无 Delay；XML 注册参数路径校验。
- `TestStartupFolderFallbackPlanOnlyNotDefaultNoRunKey`：显式非默认回退计划、动作与路径、拒绝 RunKey/错误机制/非法路径/系统账户/非法 session、临时目录无写入、notes/路径无 HKCU/CurrentVersion Run。
- `TestWindowsScheduledTaskAdapterWithLifecycleManager`：未同意不调用 runner；同意后注册；Repair/Upgrade 幂等 Change 重注册且保留 ConfigPath；撤回同意/卸载 Delete 并清空 consent/autostart/config path；撤回后重试被拒。
- `TestWindowsScheduledTaskAdapterManagerGateDefaultDenied`：Manager 注入默认 gate=false 适配器时注册被拒且状态不变、runner 0 调用。
- `TestWindowsScheduledTaskAdapterSourceAuditNoDefaultSystemMutation`：非测试源码 `os/exec` 仅在受 gate 保护的 `autostart_runner_exec.go`；`autostart_adapter.go` 无系统修改/文件写/注册表/服务/`init()`/默认 gate 开启/真实 runner 引用；测试文件无真实命令执行或 `AllowRealCommands: true`。

## 8. 未决项

- **真实 UAC/提权安装器执行（M5-3）**：真实 `schtasks /Create`/XML 任务注册、任务 XML 临时文件写入受保护位置与清理、Startup `.lnk` 物化（IShellLink）、调用前 Authenticode 签名校验/UAC 确认、失败回滚，仍由 M5-3 installer 执行；当前适配器只要显式 gate 才能调用 runner，真实 runner 也需 `AllowRealCommands=true`。
- **登录自启真机演练（M5-6）**：用户在场执行真实登录/注销、ONLOGON 触发、延迟启动、电池策略、`sandboxd run --config` 启动与健康/控制面 piping，验证任务枚举/审计/注销清理；本票未做真机注册。
- **服务托管**：不做 LocalSystem/Windows Service；sandboxd 仍为每用户前台/自启流程；服务化/守护托管不在设计内。
- **XML/CLI 一致性**：当前 Enable/Register 走 CLI 参数（`/Create ... /TR`）；XML 模板（电池/延迟/交互令牌/LeastPrivilege）只为 M5-3 物化准备，尚未由 CLI 注册路径应用 battery 设置；M5-3 需决定 XML 写入流程与清理。
- **Startup 回退触发条件与用户提示**：任务调度不可用/被策略禁用的检测、回退 UAC/用户确认与 UI 提示未接线；多用户/多 session 命名空间与实际 `%APPDATA%` 解析（本票由调用方传入 appDataDir/session）留后续。
- **真实任务查询输出本地化**：`isTaskNotFoundOutput` 仅识别有限英文/中文 not-found 文本；M5-3 可改用 XML/COM 或结构化退出码，避免本地化误判（当前任何未识别非零查询均 fail-closed 返回 `autostart_query_failed`）。
- **安装器集成**：`installer` 的 `OSAdapter` 尚未调用本适配器；M5-3 需要接线并补充安装/升级 drain/卸载回滚测试（本票不改 installer 行为）。
- **sandbox.enabled**：默认仍为 `false`；未接线到 pieqi 生产启动/配置面。

## 9. 红线声明

- 仅修改本 worktree `D:/code/go/pieqi-v5-autostart-adapter`（分支 `autostart-adapter`）并本地 commit；未 push、未打 tag、未改主 worktree `D:/code/go/pieqi-v5`、未切主分支、未改 `D:/code/go/pieqi`。
- 未重启/停止/杀死 pieqi；未调用 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000；未跑 e2e。
- 未执行真实 `schtasks`（`/Create`/`/Delete`/`/Change`/`/Query`）、注册表 Run 写入、Startup 目录写入、服务创建/启停；未改账户/防火墙/ACL/审计策略；未提权/UAC；未执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`。
- 所有 OS 命令经可注入 `CommandRunner`；测试/默认路径只用 `FakeCommandRunner` 记录命令；真实 runner 仅定义且默认 gate 拒绝；临时目录由 `t.TempDir()` 管理，无 `.tmp-autostart` 残留。
