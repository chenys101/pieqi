# 沙箱 v5 M5-6：sandboxd CLI/config 配置面与本机 run / pieqi control_plane_pipe 联调

- 状态：已实现（仅本地分支 `daemon-config` 提交，不 push、不打 tag）。
- 分支/基线：`daemon-config`，从 `6c54623`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-daemon-config`。
- 依据：`docs/notes/sandbox-m5-6-daemon-host.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`、`docs/notes/sandbox-m5-4-real-probes.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`sandboxd/cmd/sandboxd/main.go`、`sandboxd/daemon/*`、`sandboxd/doctor/*`、`sandboxd/controlpipe/*`、`cmd/pieqi/sandbox_wiring.go`、`config.example.yaml`。
- 范围：新增 `sandboxd/config`（严格 JSON schema v1 配置解析、CLI > config > 默认优先级、fail-closed 校验、脱敏摘要、`doctor.RealProbeConfig` 映射、lifecycle/consent 只读期望）；扩展 `sandboxd run --config/--doctor-config` 与 `sandboxd config validate --config`；补本机配置化 run（in-process/临时 state dir/唯一临时 pipe/真实当前用户 Dial+hello+selftest doctor 报告）与 pieqi `control_plane_pipe` 配置一致性/真实进程内 daemon Dial 联调测试。
- 不做：**不实际安装/卸载/启动/停止系统服务或常驻后台进程；不改注册表/启动项/计划任务/账户/防火墙/ACL/审计策略；不提权/UAC；不执行真实 srt-win/fs-helper 子进程或真实网络探针**；不启动真实 pieqi 服务/不访问 3000；不写真实 `~/.pieqi`；`sandbox.enabled` 默认仍 `false`。

## 1. 代码布局

```text
sandboxd/config/
  config.go         File/DoctorFile/RealProbesFile/LifecycleFile schema、LoadFile/LoadDoctorFile 严格 JSON、
                    Resolve（优先级/校验）、DaemonConfig 映射、结构化脱敏 Error
  summary.go        Summary（脱敏校验摘要，不含 state_dir/路径/pipe/SID/凭据）
  config_test.go    严格 JSON/未知字段/类型/尾随、fail-closed 矩阵、优先级、real_probes 映射（不执行）、
                    脱敏摘要、示例配置校验、源码无系统修改 token 审计
sandboxd/config.example.json   合法 schema v1 示例（真实探针默认关）
sandboxd/cmd/sandboxd/
  main.go           保留 -version/-capabilities；新增 run --config/--doctor-config 与 config validate
  main_test.go      CLI validate/优先级/退出码/脱敏/错误路径测试
  config_windows_test.go   Windows 临时 state dir + 显式 consent + 唯一临时 pipe：
                    配置解析→daemon 启动→hello/selftest doctor 报告→controlplane.reachable dial→Stop/ctx 取消清理；
                    consent 拒绝/单实例沿用；CLI `run --config` 前台启停
cmd/pieqi/
  sandbox_control_pipe_compat_test.go          跨 module：sandboxd pipe_name 与 pieqi control_plane_pipe/env 一致性
  sandbox_control_pipe_compat_windows_test.go  Windows：in-process sandboxd daemon 后 pieqi doctor
                                               controlplane.reachable 探针 Dial 成功（不启动真实 pieqi/3000）
```

- `sandboxd` module 仍纯标准库/同 module 包；未新增第三方依赖；未改 `contract`/`controlpipe`/`doctor`/`lifecycle` 行为。
- 未改 `internal/` 生产代码、`cmd/pieqi/sandbox_wiring.go` 生产路径与 `config.example.yaml`；仅新增 root 测试。

## 2. 配置文件 schema（JSON，`schema_version: 1`）

严格解析：`json.Decoder.DisallowUnknownFields()`；顶层必须是 JSON 对象；拒绝未知字段（含嵌套）、类型错误、空文件、尾随数据、超过 1 MiB 文件；**不包含任何凭据/令牌字段**（出现即未知字段 fail-closed）。

| 字段 | 类型 | 必填/默认 | 校验与映射 |
|---|---|---|---|
| `schema_version` | int | 必填 `1` | 其它值/缺失 → `invalid_config` |
| `state_dir` | string | 必填（可由 `--state-dir` 覆盖） | 必须为非空绝对路径、无控制字符；不创建目录；不默认 `~/.pieqi` |
| `pipe_name` | string | 可选（可由 `--pipe-name`/`--pipe` 覆盖） | 非空时必须过 `controlpipe.ValidatePipeName`；空且 `user_sid` 非空时留空由 `daemon.New` 走 per-user/session 自动生成（`pipe_name_source=auto`）；空且无 `user_sid` → fail-closed |
| `user_sid`（兼容别名 `user`） | string | 可选 | 两者同时存在且不同 → fail-closed；非空时 `ValidateSIDString`；无凭据含义 |
| `sandbox_sids` | string[] | 与 `sandbox_accounts` 至少一项 | 逐项 trim、非空、合法 SID；拒绝 SYSTEM/Administrators/Everyone/Users/Anonymous/Authenticated Users；提供 `user_sid` 时不得等于 user，且此时至少需要一个 `sandbox_sid`（与 `controlpipe.ValidateSecurityConfig` 一致） |
| `sandbox_accounts` | string[] | 同上 | 逐项 trim、非空、无控制字符；不解析为真实账户（原样用于 DACL deny） |
| `self_test_timeout` | duration string | 默认 `0`（服务端默认） | `time.ParseDuration`，不得为负；非法/类型错误 fail-closed |
| `doctor` | object | 可选；缺省不启用 doctor provider（selftest `selftest_unavailable`） | 见 §3 |
| `lifecycle` | object | 可选，**只读期望** | 见 §4 |

## 3. doctor / 真实探针配置（`doctor` 段）

| 字段 | 说明 |
|---|---|
| `enabled` | 可选 bool，缺省 `true`（出现 `doctor` 段即启用）；`false` 时映射为空 provider 配置（selftest 回到 `selftest_unavailable`） |
| `probe_timeout` | duration string，映射 `doctor.Config.DefaultProbeTimeout`（0 用 doctor 默认 5s；负数/非法拒绝） |
| `cache_enabled` | bool，默认 `false`；`true` 时注入 `doctor.NewMemoryCache()`（仅内存 TTL 缓存，不持久化） |
| `cache_ttl` | duration string，映射 `doctor.Config.CacheTTL`；`0` 用默认 5m；超过 `doctor.MaxCacheTTL`（1h）/负数/非法拒绝 |
| `allow_real_probes` | bool，**默认 `false`**；为 `false` 时永不映射/注册真实探针，绝不运行真实 srt-win/fs-helper/网络/控制面探针 |
| `real_probes` | object，仅当 `allow_real_probes=true` 接受；字段与 `doctor.RealProbeConfig` 对应 |

`allow_real_probes` 与 `real_probes` 显式门：

- `allow_real_probes=false` + 出现 `real_probes` 块 → **fail-closed**（避免静默忽略误配置）。
- `allow_real_probes=true` + 缺少 `real_probes` → **fail-closed**。
- `allow_real_probes=true` + `real_probes` 必需字段：`fs_helper_exe`（绝对路径）、`control_plane_pipe_name`（合法 pipe 名）、`sandbox_sid`（合法非宽泛 SID，且不等于 `user_sid`）、`temp_root`（绝对路径且不能是盘符根）；可选 `fs_helper_args`、`srt_win_path`（绝对路径）、`host_secret_path`（绝对路径）、`holder_pid`（>=0，0 由 doctor 取当前 PID）、`timeout`、`control_plane_timeout`（>=0）、`network_connect_timeout_ms`、`network_curl_max_time_sec`（>=0）。
- 映射仅构造 `doctor.RealProbeConfig` 字段值；**不设置** `Runner`/`FSHelperReachability`/`ControlPlaneDial`/`FSHelperReachability` 注入回调。本任务解析/校验/映射阶段不调用 `RealWindowsProbes`、不创建 temp_root、不执行任何真实探针；测试仅核对字段映射并确认 `RealWindowsProbes(mapped)` 构造无 I/O。实际真实探针运行仍留显式真机授权门。

## 4. lifecycle / consent（只读）

- 配置只允许只读期望，不提供任何自动同意/写状态字段；未知字段（如 `auto_consent`）fail-closed。
- `expect_schema_version`（非 0 时必须等于 `lifecycle.SchemaVersion=1`）、`expect_consent_version`（非 0 时必须等于 `lifecycle.ConsentVersion=1`）、`require_consent`（缺省 true；显式 false 拒绝）。
- 配置解析/validate 不读取也不写 state_dir；显式 consent 仍只能由状态文件（安装/用户同意流程；测试用 `lifecycle.Store` 构造）存在，daemon 启动门照旧校验版本/当前用户/时间；不绕过同意门。

## 5. CLI 与优先级

- `sandboxd run [--config FILE] [--doctor-config FILE] [--state-dir DIR] [--pipe-name NAME|--pipe NAME] [--user-sid SID] [--sandbox-sid SID ...] [--sandbox-account NAME ...] [--self-test-timeout DURATION]`
  - 优先级：**CLI > config > 默认**（逐字段；`--sandbox-sid`/`--sandbox-account` 列表若 CLI 提供则覆盖对应 config 列表，未提供才回落 config）。CLI 覆盖后按最终有效值做 fail-closed 校验。
  - `--doctor-config FILE`：独立 doctor 配置 JSON（即主配置 `doctor` 段同 schema），覆盖 config 中的 `doctor` 段。
  - `--config` / `--doctor-config` 文件不可读/解析/校验失败、参数错误 → 结构化脱敏错误 + exit 2；运行期/生命周期门/pipe 启动失败 → exit 1；`-version`/`-capabilities` 原行为不变。
- `sandboxd config validate --config FILE [--doctor-config FILE]`
  - 只读解析 + Resolve 校验；成功向 stdout 打印脱敏 JSON 摘要（`ok/schema_version/state_dir_configured/state_dir_source/pipe_name_configured/pipe_name_source/user_sid_configured/sandbox_sid_count/sandbox_account_count/self_test_timeout/doctor/lifecycle`；不含 state_dir/路径/pipe 名/SID/账户/凭据），exit 0；失败结构化错误到 stderr，exit 2。
- 脱敏：错误文本不拼接 state_dir/配置路径/pipe 原值/SID/凭据明文；沿用 `daemon.Error` 的 `daemon: <code>: <message>` 脱敏输出；config 错误为 `config: <code>: <message>`（`config_unavailable`/`config_parse_error`/`invalid_config`）。

## 6. 本机 run 与 pieqi control_plane_pipe 联调

- `cmd/sandboxd/config_windows_test.go`（Windows，临时 state dir + 显式 consent 状态 + 唯一临时 pipe）：
  1. 从配置文件 `LoadFile`→`Resolve`→`DaemonConfig`，注入 fake doctor probe（测试注入，不运行真实探针）启动 `daemon.New/Start`；当前用户 `controlpipe.Dial` + `hello` + `selftest` 返回 doctor 报告（`ReportVersion=doctor.DoctorVersion`，fake probe pass，summary 1/1）；`doctor.RealWindowsProbes(RealProbeConfig{TempRoot, ControlPlanePipeName:同配置 pipe})` 的 `controlplane.reachable` 探针 Dial 成功；`Stop` 后 pipe 不可 Dial、lock 释放、state=stopped/PID 0/consent 保留、Stop 幂等。
  2. `Run(ctx)` + ctx cancel 优雅退出，在途连接/pipe 清理。
  3. 无 consent → `consent_required` 拒绝、不绑定 pipe、lock 释放；单实例第二实例 `already_running`，首实例 Stop 后可复用。
  4. `runCLI("run","--config",...)` 前台启动（doctor disabled）→ 当前用户 Dial+hello、selftest `selftest_unavailable` fail-closed、`controlplane.reachable` Dial 成功；ctx cancel 后 exit 0、pipe/lock 清理、state stopped/consent 保留。
- `cmd/pieqi/sandbox_control_pipe_compat_test.go`：sandboxd 配置 `pipe_name` 与 pieqi `resolveSandboxControlPipeName`（`sandbox.control_plane_pipe` 与 `PIEQI_SANDBOX_CONTROL_PIPE_NAME` 覆盖）解析结果完全一致；非法 pipe 两侧都 fail-closed 且不泄漏原值；不创建目录/pipe。
- `cmd/pieqi/sandbox_control_pipe_compat_windows_test.go`：in-process 用配置启动 sandboxd 前台 daemon（临时 state dir/显式 consent/唯一临时 pipe），pieqi 侧配置解析出同一 pipe，实际运行 **pieqi 侧 doctor `controlplane.reachable` 探针** Dial 成功；ctx 取消后优雅退出、pipe/lock 清理。不启动真实 pieqi 服务、不访问 3000、不跑真实 srt-win/网络。

## 7. fail-closed 矩阵（摘要）

| 场景 | 结果 |
|---|---|
| 未知字段（顶层/doctor/real_probes/lifecycle，含 `token`/`credentials`） | `config_parse_error`，exit 2，不回显值 |
| 类型错误 / 尾随数据 / 非 JSON 对象 / 空文件 / 超大文件 | `config_parse_error`，exit 2 |
| `schema_version` 缺失/非 1 | `invalid_config`，exit 2 |
| `state_dir` 缺失/相对路径/控制字符 | `invalid_config`，exit 2；不创建目录 |
| 无 sandbox 主体/非法或宽泛 SID/与 user 相同/`user_sid`+仅 accounts | `invalid_config`，exit 2 |
| 非法 `pipe_name`；空 pipe 且无 `user_sid` | `invalid_config`，exit 2 |
| 负/非法 duration；`cache_ttl` 超上限 | `invalid_config`，exit 2 |
| `real_probes` 出现但 `allow_real_probes=false`；开启但无配置/缺 exe/pipe/sid/temp_root/相对路径/盘符根/非法 SID 等 | `invalid_config`，exit 2；不启动 daemon/不建目录/不跑真实探针 |
| `lifecycle.require_consent=false` / 错误期望版本 | `invalid_config`，exit 2 |
| 无 consent / not_installed / 第二实例 / 状态损坏等 | 运行期 daemon.Error 结构化脱敏，exit 1（沿用既有 daemon 测试） |
| `allow_real_probes=false`（默认）、无 doctor 段 | 不构造 `RealProbeConfig`/真实探针；selftest 为 `selftest_unavailable`（无 provider）或仅 fake/已注册探针 |

## 8. 测试与结果（2026-12-16，本 worktree）

```bash
cd sandboxd && go test ./... -count=1
```

```text
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	4.627s
ok  	github.com/chenys101/pieqi/sandboxd/config	4.361s
ok  	github.com/chenys101/pieqi/sandboxd/contract	2.250s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	3.758s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.636s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	4.710s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.896s
ok  	github.com/chenys101/pieqi/sandboxd/drill	3.619s
ok  	github.com/chenys101/pieqi/sandboxd/installer	9.065s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	4.460s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

```bash
cd sandboxd && GOOS=linux GOARCH=amd64 go build ./... && go vet ./...
```

```text
LINUX_BUILD_AND_VET_OK（exit 0，无输出）
```

```bash
# root 测试需临时建 web/dist/index.html 占位（测后立即删除，未保留）
go test ./cmd/pieqi -run 'TestSandboxControlPipeCompat' -count=1 -v
```

```text
=== RUN   TestSandboxControlPipeCompatSandboxdConfig
--- PASS: TestSandboxControlPipeCompatSandboxdConfig (0.05s)
=== RUN   TestSandboxControlPipeCompatDaemonDial
--- PASS: TestSandboxControlPipeCompatDaemonDial (0.28s)
PASS
ok  	pieqi/cmd/pieqi	0.803s

$ go test ./internal/core -run 'TestSandboxWiring_DefaultRealProbeConfig' -count=1
ok  	pieqi/internal/core	0.829s
```

覆盖摘要：

| 测试文件/用例 | 覆盖 |
|---|---|
| `config/config_test.go` `TestLoadFileStrictJSON` | 未知字段（顶层/嵌套/凭据名）、类型错误、尾随数据、空/非对象、超大/缺失文件脱敏、standalone doctor config 严格解析 |
| `config/config_test.go` `TestResolveValidationFailClosed` | 42 项 fail-closed 子例：schema/state_dir 缺失相对/unavailable 主体/非法宽泛 SID/user 冲突与隔离/pipe 非法与空/负 duration/cache 上限/lifecycle 只读/real_probes 门/缺失 exe-pipe-sid-temp_root/相对路径/盘符根/负值；不创建 state_dir；错误不含路径/pipe/SID/“LEAK” |
| `config/config_test.go` `TestResolvePrecedenceAndDefaults` | CLI > config > 默认逐字段优先级、列表覆盖/回落、CLI 覆盖相对 state_dir 与非法 pipe、无 config 默认值 |
| `config/config_test.go` `TestDoctorMappingAndNoExecution` | 显式 `allow_real_probes=true` 全字段映射到 `doctor.Config`/`doctor.RealProbeConfig`、`RealWindowsProbes(mapped)` 构造无 I/O、不创建 temp_root；gate-off/no-doctor 不映射真实探针；缓存内存注入 |
| `config/config_test.go` `TestSummaryRedacted` | 摘要不含 state_dir/pipe/SID/账户/helper/temp_root 原文；字段与布尔 presence 正确 |
| `config/config_test.go` `TestConfigExampleValid` | `sandboxd/config.example.json` schema/解析/默认 gate off 校验（Windows 绝对路径） |
| `config/config_test.go` `TestConfigSourceAuditNoSystemMutation` | config 源码无 `os/exec`/服务/注册表/计划任务/提权 token |
| `cmd/sandboxd/main_test.go` `TestConfigValidateCLI` / `TestRunCommandConfigOverridesAndErrors` | validate 成功摘要脱敏与 exit 0/2、缺 `--config`/错子命令/位置参数、未知凭据字段/相对路径拒绝；run `--config`、`--state-dir`/`--pipe` 覆盖、非法 CLI pipe 覆盖、doctor gate 覆盖、`--doctor-config` validate；不创建目录/不泄漏路径或 pipe |
| `cmd/sandboxd/config_windows_test.go` | 配置→in-process daemon→当前用户 Dial/hello/selftest doctor 报告、controlplane.reachable dial、Stop/ctx 清理/幂等/state stopped/consent 保留；consent 拒绝、单实例复用；CLI `run --config` 前台启停与 `selftest_unavailable` fail-closed |
| `cmd/pieqi/sandbox_control_pipe_compat*_test.go` | sandboxd `pipe_name` 与 pieqi `control_plane_pipe`/env 同名一致、非法 pipe 双端拒绝；Windows in-process sandboxd daemon 被 pieqi doctor `controlplane.reachable` 真实 Dial 成功并清理 |

## 9. 未决 / 后续

- **真实探针执行**：`allow_real_probes=true` 仅映射 `doctor.RealProbeConfig` 并完成配置校验；真实 srt-win/fs-helper/网络/controlplane 探针实际运行仍需要后续显式真机授权门（本任务不执行）。
- **真实 pieqi 服务/3000 联调**：当前 root 测试只验证配置一致性 + in-process sandboxd daemon 被 pieqi 侧 doctor `controlplane.reachable` 探针 Dial；完整真机需安装/服务托管/真实 pieqi 启动后串行验证（未在本任务范围）。
- **自动 pipe 名与 pieqi 配置**：`pipe_name` 显式配置时两侧直接匹配；留空且 `user_sid` 非空时由 `controlpipe.GenerateDefaultPipeName` 随机 nonce 生成，pieqi 配置无法预知该随机值。生产需由安装器/启动点将生成的 pipe 名写入 pieqi `sandbox.control_plane_pipe`/环境变量（待 M5-3 安装器接续）。
- **doctor enabled 但无探针**：合法配置解析/validate 通过（供 Go 注入 fake/自定义探针的调用方与测试），但 CLI `run` 若未注入探针，selftest 会 fail-closed 为 `selftest_failed`（无 probe 结果），不会伪造 healthy。
- **服务/安装/提权/后台常驻**：不在本任务范围；`daemon_implemented` 语义与 `-capabilities` 不变；未接 Windows 服务/计划任务/自启/注册表。
- **配置扩展**：未加入 `forbidden_paths`/controlpipe 超时/连接限制等额外 CLI 字段（如需后续可加并测试）；`--doctor-config` 为独立 doctor 对象文件而非完整主配置。
- **跨平台**：Linux 仅验证 `GOOS=linux go build ./...`；真实命名管道/当前用户 consent 联调测试为 `//go:build windows`。

## 10. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-daemon-config`（分支 `daemon-config`）并本地 commit；未 push、未打 tag；未改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死运行中 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000；未跑 e2e。
- 未安装/卸载/启动/停止系统服务或常驻后台进程；未改注册表/启动项/计划任务/账户/防火墙/ACL/审计策略；未提权/UAC；未执行真实 srt-win/MCP/机器级命令或真实探针/真实网络；`sandbox.enabled` 默认仍 `false`。
- 测试只用临时 state dir（`t.TempDir()`/临时目录）、显式 consent 状态构造、唯一临时 pipe 名（Windows），`Stop`/ctx cancel/`t.Cleanup` 关闭并清理；未创建 `.tmp-daemon-config`（测试临时目录已随测试清理，无残留 pipe/进程）；root 测试临时 `web/dist/index.html` 占位已删除。
