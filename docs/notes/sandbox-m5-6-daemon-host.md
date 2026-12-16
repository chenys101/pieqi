# 沙箱 v5 M5-6：sandboxd 前台 daemon 宿主与 controlpipe selftest 接线（不安装服务/不改系统）

- 状态：已实现（仅本地分支 `daemon-host` 提交，不 push、不打 tag）。
- 分支/基线：`daemon-host`，从 `05fc57c`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-daemon-host`。
- 依据：`docs/notes/sandbox-m5-2a-lifecycle.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`（§9 selftest）、`docs/notes/sandbox-m5-2b-real-probe.md`、`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-4-real-probes.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`、`sandboxd/cmd/sandboxd/main.go`、`sandboxd/lifecycle`、`sandboxd/controlpipe`（含 `doctoradapter`）、`sandboxd/doctor`、`sandboxd/contract`、`sandboxd/version`。
- 范围：新增 `sandboxd/daemon` 前台 daemon 宿主与 `sandboxd/cmd/sandboxd run` 子命令：显式同意/生命周期状态门、单实例锁/陈旧 PID 与陈旧锁恢复、本地命名管道控制面（DACL/对端令牌/服务端约束沿用 `controlpipe`）、`SelfTestProvider` 接线（`doctor.Doctor` + `doctoradapter`，默认 nil fail-closed，真实探针仅显式配置可注入）、等待 ctx/stop 信号、优雅关闭（取消在途 selftest/连接、关闭 pipe、状态回落 stopped、释放锁）。
- 不做：**不实现安装器/自动启动/服务控制/提权**；不写注册表/启动项/计划任务/服务；不启动真实 srt-win/fs-helper 子进程；不执行真实 doctor 探针；不访问运行中 pieqi/3000、不写真实 `~/.pieqi`；`sandbox.enabled` 默认仍 `false`。

## 1. 代码布局

```text
sandboxd/daemon/
  config.go      Config（state dir/pipe/security/doctor/selftest/limits/注入点）、New 校验、provider 解析、selfProcessController
  daemon.go      Daemon Start/Run/Stop、启动顺序、失败回滚、结构化错误映射
  errors.go      稳定错误码与脱敏结构化 Error（Error() 不暴露 cause 文本/路径）
  daemon_test.go              平台无关测试：配置校验、provider 解析、consent 门、路径脱敏、代码审计
  daemon_windows_test.go      Windows 真实本地命名管道测试（唯一临时 pipe + t.TempDir state）
sandboxd/cmd/sandboxd/main.go  保留 -version/-capabilities，新增 run 前台子命令；main_test.go 覆盖参数/错误/退出码
```

- 独立 module 内部只依赖同 module 包；未改根 module `internal/` 生产代码，未改 `contract`/`controlpipe`/`doctor`/`lifecycle` 行为。
- 非 Windows 可交叉编译（`GOOS=linux GOARCH=amd64 go build ./...` 通过）；Windows 专用真实命名管道测试以 `//go:build windows` 隔离，平台无关测试也可在 Linux 编译/运行（不会触发 `controlpipe.Dial`/pipe 创建）。

## 2. 边界：前景宿主，不是安装/服务/自启

- `sandboxd/daemon` 仅做**前台本地命名管道服务**：进程由调用者在前台启动并等待 ctx 取消或 `Stop`；不安装组件、不注册登录自启、不创建/控制 Windows 服务、不提权、不改 ACL/账户/防火墙/策略。
- 生命周期状态机的真实系统副作用接口全部沿用 `lifecycle` 的抽象；daemon 显式注入 `selfProcessController` 仅用于状态迁移（`Start` 返回当前假/真 PID，`Stop`/`Drain` 不执行任何系统进程操作），**从不调用** `EnableAutostart`/`DisableAutostart`/真实自启 provider；`lifecycle.WindowsAutostartProvider` 仅保持禁用占位，daemon 不引用。
- 默认不构造真实 doctor 探针：`RealProbeConfig == nil` 时不调用 `doctor.RealWindowsProbes`；只有调用方显式传入非 nil `RealProbeConfig` 才会注册真实 srt-win/fs-helper/controlplane/network 探针。`cmd/sandboxd run` 当前不暴露真实探针开关。
- 源码审计测试（`TestDaemonSourceAuditNoSystemMutation`）扫描 `daemon/*.go`（非测试），禁止出现 `os/exec`、`schtasks`、`reg.exe`/`reg add`、`HKEY_*`、`CreateService`、`TaskScheduler`、`advapi32`、`Start-Process`、`sc.exe`、`WindowsAutostartProvider`、`EnableAutostart`、`DisableAutostart`、`golang.org/x/sys`、`MoveFileEx`、`syscall.` 等系统修改/执行入口。

## 3. 启动顺序、consent 门与状态

`New(cfg)` 只做纯配置校验/resolve，无文件系统/pipe I/O：

- `StateDir` 必填；不默认 `~/.pieqi`，测试使用 `t.TempDir()` 隔离。
- `PipeName` 必须通过 `controlpipe.ValidatePipeName`；为空且 `Security.UserSID` 非空时用 `controlpipe.GenerateDefaultPipeName` 生成 per-user/session 唯一名（Windows）；否则拒绝。
- `Security` 至少一个 `SandboxSIDs` 或 `SandboxAccounts`；预先校验 SID 词法并拒绝 SYSTEM/Administrators/Everyone/Users/Anonymous/Authenticated Users 等宽泛主体；提供 `UserSID` 时调用 `controlpipe.ValidateSecurityConfig`。
- 超时/时间限制不得为负；`SelfTestTimeout` 传给 `controlpipe.Config`。

`Start()`（所有失败均在返回前 `Close()` 释放锁；若已进入 running 则 `Stop()` 回落 stopped）：

1. `lifecycle.NewManager`：校验当前非系统用户身份、获取目录锁 `<StateDir>/lifecycle.lock`、打开/校验 `lifecycle-state.json`（schema 1；损坏隔离后回落默认 `not_installed`，fail-closed）、对账陈旧 PID（`running`/`draining` 且进程死 → 有有效 consent 则 `stopped` + `stale_pid_recovered`，无有效 consent 则 `consent_required` 且清 consent）。
2. 状态门：`not_installed` → 结构化 `not_installed`（wrap `lifecycle.ErrNotInstalled`）；`consent_required` → `consent_required`；`draining` → `state_draining`；`running` 且持久化 PID 非当前 PID → `already_running`；`installed`/`stopped`（或同 PID `running`）继续。
3. 显式同意门：必须存在 `lifecycle.ConsentRecord`，用当前用户 + 当前时钟调用 `ConsentRecord.Validate`（版本/用户/时间；未来时间拒绝）；缺失或无效（含 consent 版本不匹配/用户不符）→ 结构化 `consent_required`（wrap `lifecycle.ErrConsentRequired`）。**不自动写 consent、不改状态**。
4. 构建 `SelfTestProvider`（见 §5）；失败返回 `doctor_config_invalid` 并释放锁，状态不变。
5. `lifecycle.Manager.Start`：复用状态机 `installed|stopped → running`，写入当前 PID（`selfProcessController` 不启动任何真实子进程）。
6. 构建 `controlpipe.Server`（`pipeName`、`Security`、默认 `ServerProfile`：`backend=sandboxd-foreground`、契约版本 1..1、feature `loopback_mode:named_pipe`、`ForbiddenPaths`、超时/并发/请求窗口、`PeerPolicy`、可选注入 `PeerInspector`、`SelfTestProvider`、`SelfTestTimeout`），随后 `Start` 创建本地命名管道（DACL 与对端令牌校验完全由 `controlpipe` 既有实现生效）。失败回滚生命周期到 stopped 并释放锁。

说明：状态文件 schema 目前只有 `lifecycle.SchemaVersion=1`；不存在旧版本迁移分支，非法/不兼容状态按损坏隔离并 fail-closed。

## 4. 单实例、陈旧恢复与清理

- 单实例锁/状态存储复用 `lifecycle.AcquireLock`/`Store`：第二个同 `StateDir` 的 `Daemon.Start` 在 `lifecycle.NewManager` 返回 `ErrAlreadyRunning` → daemon 结构化 `already_running`，不会绑定 pipe/改状态；第一个 `Stop` 后第二个可重试启动。
- 陈旧锁：锁目录内 `owner.json` 的 PID 不存活或内容损坏时由 `AcquireLock` 回收一次并继续；测试覆盖 dead PID 与坏 JSON。
- 陈旧 PID：`running`+死 PID+有效 consent 恢复为 `stopped` 后正常启动（持久化 PID 更新为当前 PID）；`running`+死 PID+无有效 consent 恢复为 `consent_required` 并拒绝启动。
- `Stop()`：关闭 stop 信号 → `controlpipe.Server.Stop`（先 cancel `stopCtx`，关闭监听/pipe 与全部连接，等待 session 清理；在途 selftest 被取消且不挂起）→ `lifecycle.Manager.Stop` 转 `stopped`/`PID=0`（保留 consent 与状态文件）→ `Manager.Close` 释放锁。幂等；并发 Stop 等待同一完成结果；pipe 关闭后 `Dial` 失败；state dir 的锁目录被移除。状态文件本身不删除（保留显式同意/停止状态供下次启动）。

## 5. selftest / doctor 接线与 fail-closed

`buildSelfTestProvider(cfg)` 唯一入口，优先级：

1. `cfg.SelfTestProvider != nil`：直接使用注入 provider（测试 fake/后续调用方自定义）。
2. `cfg.DoctorRunner != nil`：`doctoradapter.NewDoctorSelfTestProvider(runner)`。
3. `cfg.DoctorConfig`/`DoctorRegistry`/`DoctorProbes`/`RealProbeConfig` 任一非空：选择/合并 registry（`DoctorRegistry` > `DoctorConfig.Registry` > 新建），逐个注册 `DoctorProbes`（nil/重复/非法 spec → `doctor_config_invalid`）；**仅当** `RealProbeConfig` 显式非 nil 时调用 `doctor.RealWindowsProbes` 注册真实探针（配置非法 → `doctor_config_invalid`，默认不调用）；构造 `doctor.New`，再用 `doctoradapter.NewDoctorSelfTestProvider(doc)` 包装（selftest 调用 `doctor.Doctor.Run` 执行活探，遵守传入 ctx；无缓存绕过真实失败）。
4. 全为空：provider 保持 nil，`controlpipe` 对 selftest 返回 `selftest_unavailable`（不伪造 healthy）。

- 服务端 selftest 的严格 payload、能力背书校验、脱敏（token/Bearer/PIEQI_*/用户目录等）、字段/items/帧大小上限、超时/取消/错误不泄漏原文全部沿用 `controlpipe/selftest.go`，daemon 未复制第二套逻辑。
- 注入的 provider 返回错误/panic/cancel/timeout 由 controlpipe 映射为 `selftest_failed`/`selftest_canceled`/`selftest_timeout`；`Server.Stop` 取消在途 selftest 后 `Stop` 不挂起且不等待忽略 ctx 的 provider goroutine 完成（handler 按 ctx.Done 返回）。
- `cmd/sandboxd run` 不注入 doctor/provider，因此 CLI 前台运行时 selftest 为 `selftest_unavailable`；doctor 接线的 fake/探针生产方式目前通过 Go API 的 `Config` 显式注入（后续配置/门接线见未决）。

## 6. 结构化错误与脱敏

- `daemon.Error{Code, Message}`：`Error()` 只输出 `daemon: <code>: <message>`，**不包含**状态目录路径、安全配置细节、凭据明文或底层错误文本；`Unwrap()` 保留 cause 供 `errors.Is/As` 分类（`lifecycle.ErrConsentRequired`/`ErrNotInstalled`/`ErrAlreadyRunning` 等）。
- 稳定 code：`invalid_config`、`not_installed`、`consent_required`、`state_draining`、`already_running`、`invalid_identity`、`state_unavailable`、`state_insecure_permissions`、`doctor_config_invalid`、`pipe_config_invalid`、`pipe_start_failed`、`lifecycle_start_failed`、`shutdown_failed`、`already_started`。
- 测试断言错误字符串不含临时 state dir 路径；provider 错误原文/密钥被 `controlpipe` 脱敏且不写入 wire。

## 7. CLI：`sandboxd run`

- 保留原 `sandboxd -version` / `-capabilities` 行为与输出字段（`daemon_implemented` 仍为 `false`，因本票不实现安装/服务托管；`profile.backend` 仍为 `unimplemented`、不虚报能力）。
- 新增 `sandboxd run` 前台子命令（不常驻真实环境、测试只用错误路径）：
  - `--state-dir DIR`（必填；隔离目录）
  - `--pipe-name NAME`（可空，但需 `--user-sid` 才可自动生成）
  - `--user-sid SID`（可选；空则 Windows 由 `controlpipe.NewServer` 从当前进程令牌解析）
  - `--sandbox-sid SID` / `--sandbox-account NAME`（可重复，至少一项）
  - `--self-test-timeout DURATION`（默认 0 用服务端默认）
- 退出码：`0` 正常退出/信号取消后优雅停止；`2` 参数或配置错误（缺必填、非法 SID/pipe、未知参数）；`1` 运行期/启动门拒绝（`not_installed`/`consent_required`/`already_running`/pipe 启动失败等）。信号使用 `signal.NotifyContext(os.Interrupt, syscall.SIGTERM)` 驱动 `Daemon.Run(ctx)`。
- 错误仅输出脱敏后的 `daemon: code: message`；不打印 state dir 路径。

## 8. 测试与结果（2026-12-16，本 worktree）

```bash
cd sandboxd && go test ./... -count=1
```

```text
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	2.484s
ok  	github.com/chenys101/pieqi/sandboxd/contract	2.007s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	3.295s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.286s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	3.937s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.177s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.524s
ok  	github.com/chenys101/pieqi/sandboxd/installer	8.260s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.539s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

```bash
cd sandboxd && GOOS=linux GOARCH=amd64 go build ./... && go vet ./...
```

```text
LINUX_BUILD_AND_VET_OK
```

覆盖摘要：

| 测试文件/用例 | 覆盖 |
|---|---|
| `daemon_test.go` `TestDaemonConfigValidation` | state dir 必填、sandbox SID/account 必需、SID 词法/宽泛主体/与 user 相等拒绝、pipe 名校验、负超时拒绝、错误不含路径 |
| `daemon_test.go` `TestSelfTestProviderResolution` | 全空→nil、显式 provider 优先、doctor runner、doctor config+probe、nil probe/非法 real config → `doctor_config_invalid` 且不运行真实探针 |
| `daemon_test.go` `TestDaemonConsentGateCrossPlatform` | 未安装/`consent_required`/无 consent/错误版本/错误用户/未来时间全拒绝、锁释放、错误脱敏 |
| `daemon_test.go` `TestDaemonStateDirFailureSanitized` / `TestDaemonInvalidIdentitySanitized` / `TestDaemonDoctorConfigFailureReleasesLockAndState` | 状态目录是文件、身份不符、doctor 配置失败均脱敏/释放锁/不改状态 |
| `daemon_test.go` `TestDaemonSourceAuditNoSystemMutation` | 源码审计无服务/注册表/计划任务/exec/提权调用 token |
| `daemon_windows_test.go` `TestWindowsDaemonStartStopAndDoctorSelftest` | 临时 state dir + 唯一临时 pipe：当前用户 Dial+hello+selftest 返回注入 doctor 报告（adapter 映射）、info 可用、Stop 后 pipe 关闭/Dial 失败、状态 stopped/PID 0/consent 保留、锁释放、Stop 幂等 |
| `daemon_windows_test.go` `TestWindowsDaemonSelfTestUnavailableWithoutProvider` | provider nil → `selftest_unavailable` |
| `daemon_windows_test.go` `TestWindowsDaemonSelfTestProviderFailureTimeoutAndCancel` | provider 错误（脱敏/不泄密/会话可继续）、provider 忽略 ctx 超时（`selftest_timeout`）、provider 返回 canceled（`selftest_canceled`） |
| `daemon_windows_test.go` `TestWindowsDaemonStopCancelsInFlightSelfTest` / `TestWindowsDaemonRunContextCancelGraceful` | Stop/Run ctx 取消在途 selftest（provider 观察 `context.Canceled`）、不挂起、pipe/锁清理 |
| `daemon_windows_test.go` `TestWindowsDaemonSingleInstance` | 第二次启动 `already_running`（不绑定 pipe/不改状态）；首实例 Stop 后可重试启动 |
| `daemon_windows_test.go` `TestWindowsDaemonStalePIDAndLockRecovery` | 陈旧锁 dead PID/坏 JSON 回收；running+死 PID+有效 consent → stopped 并启动；无 consent → consent_required 拒绝且 `stale_pid_recovered` |
| `daemon_windows_test.go` `TestWindowsDaemonPeerTokenRejection` | daemon 管道对端令牌校验注入异用户身份被静默断开、活跃连接清零 |
| `cmd/sandboxd/main_test.go` | `-version`/`-capabilities` 保留、无参/未知参数退出 2、`run` 参数/缺项/非法配置退出 2、未安装拒绝退出 1 且锁释放/不泄漏 state dir |

## 9. 未决 / 后续

- **M5-3 安装器/提权/自启/服务托管**：真实安装/卸载/升级/回滚/repair、UAC 提权、计划任务或服务托管、登录自启注册仍未实现；`cmd/sandboxd` 仍不是系统服务入口（`daemon_implemented=false` 语义保持）。M5-2a 的 `WindowsAutostartProvider` 仍是禁用占位。
- **真实探针与真实 doctor 生产组装**：`daemon.Config.DoctorProbes`/`RealProbeConfig` 不跑真实 srt-win/fs-helper/network/controlplane 探针的默认路径仍未接任何生产配置来源；真实探针需后续显式配置/门与真机验证；尚缺 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 在真实 daemon 上下文中的端到端运行记录。
- **CLI 配置面**：`sandboxd run` 当前只有 state/pipe/SID/account/timeout 参数，不提供 doctor 探针/provider/审计 sink 配置文件；后续需要显式门与安全配置解析（缺省 fail-closed）。
- **多用户/多 session 命名空间**：每用户/session pipe 名生成与 DACL 采用既有 `controlpipe` 规则；多用户并发实例、真实沙箱账户/SID 解析（`SandboxAccounts`）与跨会话隔离仍待 M5-3/真机验证。
- **PID 复用残余风险**：沿用 `controlpipe` §4 的 pipe-client PID→令牌窄时间窗风险；未引入更强 API。
- **状态 schema 迁移**：仅支持 schema 1；未来 schema 升级迁移策略留后续；损坏状态隔离后 fail-closed。
- **真实后台进程/崩溃恢复**：当前前台宿主退出由调用方控制；服务崩溃后自动重启、日志/事件持久化、drain/升级协作不在本票范围。
- **非 Windows 运行**：`controlpipe` 为 stub；daemon 在非 Windows 上仅配置/consent/单元测试路径可运行，`Start` 最终返回 `pipe_start_failed`（`ErrUnsupported`），不伪造能力。

## 10. 红线声明

- 仅修改本 worktree `D:/code/go/pieqi-v5-daemon-host`（分支 `daemon-host`）并本地 commit；未 push、未打 tag。
- 未改主 worktree `D:/code/go/pieqi-v5`、未改 `D:/code/go/pieqi`、未切主分支。
- 未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000；未跑 e2e。
- 未安装/卸载/启动/停止系统服务或后台常驻进程；未改注册表/启动项/计划任务/账户/防火墙/ACL/审计策略；未提权/UAC；未执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`。
- 测试只用临时 state dir（`t.TempDir()`）和唯一临时 pipe 名，`Stop`/`t.Cleanup` 关闭清理；临时目录 `.tmp-m5-daemon` 未创建/已确认不存在，无残留进程/pipe。
