# 沙箱 v5 M5-6：生产 doctor 真实探针/FSHelper/控制面配置注入与 enabled=true 启动收口

- 状态：已实现（仅本地分支 `doctor-wiring` 提交，不 push、不打 tag）。
- 分支/基线：`doctor-wiring`，从 `9dec16e`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-doctor-wiring`。
- 依据：`docs/notes/sandbox-m5-4-real-probes.md`、`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-2b-control-pipe.md` §9、`cmd/pieqi/sandbox_wiring.go`、`internal/core/sandbox_prod_wiring.go`、`sandboxd/doctor/real*.go`、`sandboxd/controlpipe/doctoradapter/*`、`config.example.yaml`。
- 范围：把 `sandbox.enabled=true` 的生产启动装配接到真实 doctor 探针输入——复用 provider 配置注入 `FSHelperExe/Args`、srt-win 路径、sandbox SID、holder PID，新增控制面 pipe 配置/env；启动前注入全部 10 项真实探针（原 7 项 + `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`）并调用 `EnsureFreshForStartup` 强制活探；缺/非法配置与探针失败全部结构化 fail-closed。仅提供 `DoctorSelfTestProvider` 代码接缝与测试，不启动/安装 sandboxd daemon 或伪造控制面 pipe。
- 不做：不重启/停止/杀死 pieqi、不调 `/api/admin/restart`、不访问运行中 pieqi/3000、不写真实 `~/.pieqi`、不改 `D:\code\go\pieqi`、不绑 3000、不跑 e2e、不执行真实 srt-win/MCP/机器级命令/真实探针 env 门、不构建/覆盖运行二进制、不安装/启动服务；`sandbox.enabled` 默认仍 `false`，非沙箱行为不变。

## 1. 配置与环境来源

仅 `sandbox.enabled=true` 的生产装配读取；`enabled=false` 在 `cmd/pieqi` 入口早退，不读 env、不构造真实探针/工厂、不建目录。

| 配置/环境 | 必填/缺省 | 用途与校验 |
|---|---|---|
| `sandbox.enabled` | 默认 `false` | 关闭时完全不触发装配与 doctor；开启时启动前 fail-closed。 |
| `PIEQI_SANDBOX_FSHELPER_PATH` | 可选；缺省当前 pieqi 可执行文件（`execPath`） | 同时用于 provider 与 doctor `fshelper.reachable`；启动参数固定 `["fs-helper"]`（复用 provider 解析 `resolveSandboxFSHelper`）；必须存在/非目录/可执行（`sandbox.ValidateExecutable`），缺失/非法 → `sandbox_provider_unavailable`。 |
| `sandbox.control_plane_pipe` / `PIEQI_SANDBOX_CONTROL_PIPE_NAME` | 默认空 = fail-closed；`PIEQI_SANDBOX_CONTROL_PIPE_NAME` 优先覆盖配置 | 真实 `controlplane.reachable` 要 dial 的本地命名管道名（`\\.\pipe\...`，`controlpipe.ValidatePipeName`）；缺失/非法 → `sandbox_doctor_config_invalid`。不回显/日志配置原值；不伪造 pipe/daemon。 |
| `PIEQI_SANDBOX_SRTWIN_PATH` | 可选；缺省 `C:\ProgramData\pqsrt\srt-win.exe` | 复用 provider/ACL 配置，注入 `RealProbeConfig.SrtWinPath`；ACL 构造阶段已校验存在/非目录。 |
| `PIEQI_SANDBOX_USER_SID` | 必填（ACL 生产路径） | 复用 provider/ACL 配置，注入 `RealProbeConfig.SandboxSID`；缺失/非法 → `sandbox_acl_backend_unavailable`。 |
| `PIEQI_SANDBOX_HOLDER_PID` | 可选；缺省当前进程 PID | 复用 provider/ACL 配置，注入 `RealProbeConfig.HolderPID`；非法 → `sandbox_acl_backend_unavailable`（doctor 配置映射同样 fail-closed）。 |
| `PIEQI_SANDBOX_DENY_HOLDER_PID` | 可选；缺省复用 holder | 沿用 provider-wiring；未配置仍启动期 warn 标注独立 holder 待接线。 |
| `sandbox.secret_deny` | 必填（secret-policy） | 沿用既有策略构建；不因本票改变。 |
| `server.listen_addr` / `server.port` / `auth.*` | 既有配置 | `sandboxDoctorPortConfig` 注入 doctor `PortConfig` 做敏感监听告警分析（仅配置分析，不 bind/dial/scan）。 |

说明：doctor 真实探针在 `cmd/pieqi` 装配层解析一次并映射到 `core.SandboxWiringOptions`（`DoctorFSHelperExe/Args`、`DoctorControlPlanePipeName`、`DoctorSrtWinPath`、`DoctorSandboxSID`、`DoctorHolderPID`、`DoctorListeners`）；`core` 默认探针构建器在打开任何审计目录/临时目录前再次校验映射。`DoctorRealProbeConfig` 为测试注入完整覆盖（fake runner/reachability/dial），生产不设置。

## 2. 装配顺序（enabled=true）

1. `assembleSandboxRuntimeForServer` → `cmd/pieqi` 入口：`enabled=false` 直接 `(nil, nil)`，无 env 读取/无目录/无工厂调用。
2. 解析/构造真实 ACL backend（`PIEQI_SANDBOX_USER_SID`/srt-win/holder/deny-holder；只构造不执行 srt-win）；失败 `sandbox_acl_backend_unavailable`。
3. 构建并注入 `SecretDenyPolicy`；失败 fail-closed（无 sandbox 目录）。
4. 解析 fs-helper 路径/参数（`PIEQI_SANDBOX_FSHELPER_PATH` 或 `execPath` + `fs-helper`）；失败 `sandbox_provider_unavailable`。
5. 解析真实 doctor 配置映射（env pipe 优先、否则 `sandbox.control_plane_pipe`；校验 pipe 名；映射 ACL 字段）；失败 `sandbox_doctor_config_invalid`，在任何目录创建前返回。
6. `core.AssembleSandboxRuntime`：校验 ACL backend/provider 可执行；若未注入 `DoctorProbes`/`DoctorProbeBuilder`，先校验默认真实探针配置（仍然不建目录）；然后才校验/打开审计目录与 `AuditStore`、打开 `sandbox_leases`、启动租约对账、构造 `AttemptRegistry`/`SecretDenyManager`/`LeaseApplyService`/`Reaper`。
7. `buildSandboxDoctor`：默认调用 `defaultSandboxDoctorProbes` → `resolveSandboxDoctorRealProbeConfig` → 创建 `<dataRoot>/sandbox/doctor-tmp` → `doctor.RealWindowsProbes(cfg)`，注册全部 10 项探针（原 7 项 + 3 项真实可达/网络探针）；注入同 `AuditStore` 适配的 doctor 审计 sink 与监听/隧道配置。
8. `doc.EnsureFreshForStartup(ctx)` 强制活探（忽略缓存）；探针失败/超时/部分失败/无基线 → `sandbox_doctor_unhealthy` 结构化错误（包含首个必需失败探针与 reason code），关闭审计锁、不构造 provider、不起 agent、不写租约。
9. 构造/注入 fs-helper provider（默认 `SandboxFSProvider`，helper 可执行已校验）；失败 `sandbox_provider_unavailable`。
10. `AttachTaskRunner` 注入 provider/审计/任务前 doctor 门/自动租约/终态回收；`enabled=true` 任务启动前再次 `EnsureFreshForStartup` 强制活探。

## 3. fail-closed 矩阵

| 场景 | 错误码/行为 | 副作用/结果 |
|---|---|---|
| `sandbox.enabled=false`（默认） | 直接 `(nil, nil)` | 不读 env、不调用工厂/探针构建、不建目录/DB；非沙箱行为不变。 |
| 缺失/非法 `PIEQI_SANDBOX_USER_SID`、srt-win 路径、holder PID | `sandbox_acl_backend_unavailable` | 装配期拒绝，无 `sandbox/` 目录；错误不含 SID/路径明文。 |
| `sandbox.secret_deny` 未配置/非法 | 沿用 `sandbox_secret_policy_*` | 无 `sandbox/` 目录；不进入 doctor/租约。 |
| 缺 fs-helper 路径（env 与 execPath 均空）/路径不存在/目录/不可执行 | `sandbox_provider_unavailable` | 打开审计目录前拒绝；即使注入 `ProviderFactory` 也要求可执行路径（doctor 复用）；无目录；错误不含路径明文。 |
| 缺 `sandbox.control_plane_pipe` 且无 `PIEQI_SANDBOX_CONTROL_PIPE_NAME` | `sandbox_doctor_config_invalid` | 打开审计目录前拒绝；无 `sandbox/` 目录；不构造探针/不启动 provider。 |
| pipe 名非法（缺 `\\.\pipe\` 前缀/含非法字符/空后缀/超长） | `sandbox_doctor_config_invalid` | 同上；错误文本不回显配置原值/不泄漏 token。 |
| 默认真实探针配置非法（core 直接接线时缺 pipe/helper） | `sandbox_doctor_config_invalid` | 在任何审计目录/临时目录创建前拒绝；无 `sandbox/` 目录。 |
| doctor 探针失败（如 `fshelper_timeout`/`controlplane_unreachable`/`inconclusive_no_host_baseline`） | `sandbox_doctor_unhealthy` | 启动前拒绝；关闭审计锁；不构造 provider、不启动 agent、不落租约/任务；doctor_check 审计记录按既有 prod-wiring 语义写入审计库。 |
| doctor 探针超时/取消/部分失败/必需项缺失 | `sandbox_doctor_unhealthy`（或取消时 `sandbox_doctor_failed`） | 同上；错误包含失败探针名与 reason code。 |
| 注入的 `DoctorProbes`/`DoctorProbeBuilder` 测试接缝 | 跳过默认真实探针配置校验（cmd 层仍解析/校验 pipe 与 fs-helper） | 仅用于 fake 探针测试；生产不设置。 |
| `DoctorRealProbeConfig` 测试覆盖 | 直接使用覆盖字段（TempRoot 仍默认 `<DataRoot>/sandbox/doctor-tmp`） | 仅测试/注入用；不执行真实探针。 |
| controlpipe selftest 未注入 provider / daemon 不存在 | `selftest_unavailable`（controlpipe 既有 fail-closed） | 不伪造 pipe/daemon；`SandboxRuntime.DoctorSelfTestProvider()` 仅返回可注入适配器，不启动服务。 |

## 4. 真实探针注入点与字段映射

- `cmd/pieqi`：`resolveSandboxFSHelper` 产出 `FSHelperExe/FSHelperArgs`；`resolveSandboxControlPipeName` 产出 `ControlPlanePipeName`；`resolveSandboxDoctorWiringConfig` 复用 ACL env 产出 `SrtWinPath/SandboxSID/HolderPID`；随 `DoctorListeners` 注入 `core.SandboxWiringOptions`。
- `core`：`resolveSandboxDoctorRealProbeConfig` 映射为 `doctor.RealProbeConfig`（`SrtWinPath`/`TempRoot`/`HolderPID`/`SandboxSID`/`FSHelperExe`/`FSHelperArgs`/`ControlPlanePipeName`）；`defaultSandboxDoctorProbes` 调 `doctor.RealWindowsProbes` 返回 10 项探针；`buildSandboxDoctor` 注册并交给 `EnsureFreshForStartup` 强制活探。
- 10 项包含：`backend.available`、`acl.work_read_allowed`、`acl.secret_read_denied`、`acl.outside_write_denied`、`fshelper.reachable`、`controlplane.reachable`、`credential.host_secret_read_denied`、`isolation.management_api_denied`、`network.outbound_denied`、`env.no_host_credentials`；其中 `network.outbound_denied` 仍为 `tool_best_effort` 行为证据，不伪造 `windows_wfp_audit`/OS 事件/5157。
- `controlplane.reachable` 仅按配置 pipe 名以当前用户短超时 Dial 并立即关闭；不发送管理 API、不访问运行中 pieqi/3000、不安装/启动 daemon。

## 5. controlpipe selftest 接线边界

- 现有 `sandboxd/controlpipe/doctoradapter.DoctorSelfTestProvider` 仍为可选适配器；本票新增 `SandboxRuntime.DoctorSelfTestProvider()`（`internal/core/sandbox_prod_wiring.go`）把运行时 `doctor` 的实时 `Run(ctx)` 包装成可注入 `controlpipe.Server.Config.SelfTestProvider` 的 provider；runtime 为 nil/已关闭时调用返回结构化 `sandbox_runtime_closed` 错误（controlpipe 映射为通用 `selftest_failed`，不泄漏原文）。
- 生产装配**没有**启动 controlpipe server/daemon（daemon/M5-3 安装器未接线），也不生成命名管道；未注入 provider 时 controlpipe 仍 `selftest_unavailable` fail-closed。后续 daemon 启动点接管时直接注入该 provider 并用真实探针复跑；本票测试仅内存/fake 报告，不启动真实服务。

## 6. 测试与结果（2026-12-16，本 worktree）

新增/修改测试：

- `internal/config/sandbox_test.go`：`sandbox.control_plane_pipe` 默认空 fail-closed、示例配置为空、显式 YAML 加载与无弃用告警。
- `internal/core/sandbox_doctor_wiring_test.go`：真实探针配置字段映射（`FSHelperExe/Args`/`ControlPlanePipeName`/`SrtWinPath`/`SandboxSID`/`HolderPID`/`TempRoot`）与 `defaultSandboxDoctorProbes` 返回 10 项探针；缺/非法 pipe、缺/不存在/目录 fs-helper 在创建 `sandbox/` 前 `sandbox_doctor_config_invalid` fail-closed 且错误脱敏。
- `cmd/pieqi/sandbox_wiring_doctor_test.go`：
  - `enabled=true` fake 探针健康装配通过，断言注入字段映射（含配置 pipe fallback、env pipe 覆盖、默认 `execPath+fs-helper`、监听/端口）且不执行 srt-win/fake runner 零调用；
  - 缺/非法 pipe（配置/env）、缺/非法 fs-helper（含注入 `ProviderFactory` 仍校验）→ 结构化 fail-closed、无 `sandbox/` 目录、错误不含配置原值/路径、不调用 provider 工厂；
  - doctor 探针失败/超时/部分失败/网络无 host baseline → `sandbox_doctor_unhealthy`，错误包含探针名与 reason，provider 未构造、无租约行落盘；
  - `enabled=false` 不读 env/忽略非法 pipe/无目录；
  - `DoctorSelfTestProvider` seam 报告映射（10 项全 pass）、关闭后与 nil runtime fail-closed。
- 既有测试适配：`cmd/pieqi/sandbox_wiring_provider_test.go` 补 `control_plane_pipe`/fs-helper 路径（因医生真实配置现在强制校验）；`internal/config/sandbox_test.go`/`config.example.yaml` 同步字段。

命令与原始输出（本 worktree，临时 `web/dist/index.html` 占位验证后已删除；未访问 3000/真实 `~/.pieqi`/真实 srt-win）：

```text
$ go test ./internal/config -run 'TestConfig_Sandbox|TestConfig_Example' -count=1
ok  	pieqi/internal/config	2.640s

$ go test ./internal/core -run 'TestSandboxWiring' -count=1
ok  	pieqi/internal/core	3.125s

$ go test ./cmd/pieqi -run 'TestSandboxWiring|TestAssembleSandboxRuntimeForServer|TestSandboxDoctorPortConfig' -count=1
ok  	pieqi/cmd/pieqi	2.678s

$ cd sandboxd && go test ./... -count=1
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.856s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	3.005s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.371s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.229s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.606s
ok  	github.com/chenys101/pieqi/sandboxd/installer	7.785s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.357s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

## 7. 未决 / 限制

- **真实 srt-win / sandboxd daemon / 安装器 / 真实探针运行仍需串行真机**：本票只用 fake/注入验证构造与装配；真实 `PIEQI_SANDBOX_*` 配置、真实 `fs-helper` 子进程握手、真实 controlpipe daemon 管道、`network.outbound_denied` host baseline/外连拒绝、真实 `~/.pieqi` 布局需在安装后真机环境复跑（含显式门，不在默认套件执行）。
- **控制面 daemon 未安装**：`controlplane.reachable` 现在要求显式 `sandbox.control_plane_pipe`/`PIEQI_SANDBOX_CONTROL_PIPE_NAME`，但生产尚无 sandboxd daemon 宿主启动点；缺配置保持 `sandbox_doctor_config_invalid`/不可达 fail-closed，不伪造 pipe。待 M5-3 安装器/M5-6 daemon 启动点生成并注入管道名后，`DoctorSelfTestProvider` 随 daemon 启动点接入 `controlpipe.Server.Config.SelfTestProvider`。
- **doctor 失败审计落盘语义**：配置类失败（缺/非法 pipe/fshelper）在创建 `sandbox/` 前拒绝；探针失败沿用 prod-wiring 语义写入 `doctor_check` 审计记录后关闭审计锁，不写任务/租约/provider/agent。若后续要求探针失败也零文件，需要在不破坏审计可观测性的前提下另立票调整。
- **独立 DenyHolderPID / 真实 fs-helper/ACL 组合 / AuditStore 保留清理**：沿用 `sandbox-m5-6-provider-wiring.md` 与 `sandbox-m5-6-prod-wiring.md` 未决，未在本票扩大。
- **`network.outbound_denied` 证据口径**：仍为 `tool_best_effort` 行为证据，不产生/声称 `windows_wfp_audit`/`windows_audit`/`network_proxy` 或 5157；无 host baseline 时 fail-closed `inconclusive_no_host_baseline`。
- **`SandboxRuntime.DoctorSelfTestProvider`**：仅代码 seam + 测试，不启动服务；真实 daemon 启动后需传真实 `SelfTestTimeout`/连接生命周期并复验。

## 8. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-doctor-wiring`（分支 `doctor-wiring`）并本地 commit；未 `git push`、未打 tag，未改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`（测试全部 `t.TempDir()`/临时 store/临时目录）、未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令/真实探针 env 门；未构建/覆盖运行二进制；未安装/启动/停止服务；测试无真实网络/无真实命名管道。
- `sandbox.enabled` 默认仍 `false`，非沙箱行为不变；临时 `web/dist` 占位已删除；无 `.tmp-doctor-wiring` 残留。
