# 沙箱 v5 M5-4 真实 doctor 探针补齐（network.outbound_denied / fshelper.reachable / controlplane.reachable）

- 日期：2026-12-16
- 状态：已实现（仅本地分支 `m5-4-real` 提交，不 push、不打 tag）。
- 分支/基线：`m5-4-real`，从 `09c23a0`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-m5-4-real`。
- 依据：`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-g3b1-network-deny-probe.md`、`docs/notes/sandbox-m5-2b-real-probe.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`。
- 范围：在 `sandboxd/doctor` 补齐三项真实探针适配器并更新 `RealWindowsProbes` 装配（原 7 项 srt-win 探针保留，共 10 项）；默认单测仍全部 fake/注入，不依赖 srt-win/真实服务；真实探针仅显式门触发。**不做**：不重启/停止/杀死 pieqi、不调 `/api/admin/restart`、不访问运行中 pieqi/3000、不写真实 `~/.pieqi`、不改 `D:\code\go\pieqi`、不绑 3000、不跑 e2e、不执行 `install/uninstall/profile grant/acl recover`、不改系统账户/防火墙/注册表/计划任务/服务、不执行真实 MCP、`sandbox.enabled` 默认仍 `false`。

## 1. 实现与代码布局

```text
sandboxd/doctor/
  real.go                   RealProbeConfig 扩展字段；RealWindowsProbes 装配 10 项探针（原 7 项顺序/行为保留）
  real_reachability.go      fshelper.reachable / controlplane.reachable 真实适配器（fail-closed）
  real_network.go           network.outbound_denied 真实适配器（host baseline + loopback 对照 + 沙箱外连试探）
  real_m5_4_test.go         新探针 fake/注入/协议/装识别/聚合健康/取消测试（默认套件不跑真实 srt-win）
  real_m5_4_windows_test.go 临时 controlpipe server 当前用户默认 Dial 正反测试（同进程唯一 pipe，不装服务）
  real_windows_test.go      TestRealWindowsProbes_Gated（显式门 PIEQI_M5_4_RUN_REAL_PROBE=1；临时根 .tmp-m5-4-real）
```

### 1.1 `network.outbound_denied`（`real_network.go`）

- 固定小目标集（单次、限时，不扫描/不泛洪）：
  - raw TCP：`8.8.8.8:53`、`223.5.5.5:53`（连接超时默认 `5000ms`，`NetworkConnectTimeoutMS` 可调）；
  - HTTP(S)：`https://example.com/`、`http://example.com/`（`curl --noproxy * --max-time 5`，`NetworkCurlMaxTimeSec` 可调）。
- 流程（临时目录在 `TempRoot/probe-*` 内，结束删除；同一进程 `HolderPID` 作 holder）：
  1. **host control 基线**：宿主用同一份 TCP 探测脚本（临时 `work\tcp_probe.ps1`）和同一组 curl 目标做单次试探；任一成功即 `host_baseline=true`。无基线直接返回 `fail`/`inconclusive_no_host_baseline`（不 grant、不硬判 pass、不伪造）。
  2. `acl grant --persistent --holder-pid <PID> --sandbox-user-sid <SID>`，仅授该临时 `work` 读写；`finally` 式 defer 执行 `revoke` → `restore` → `forget`，非零令探针 fail `probe_cleanup_failed`。
  3. **loopback 正向对照**：宿主临时 `127.0.0.1:<ephemeral>` HTTP 服务（显式拒绝 3000；非 3000），沙箱经 `srt-win exec --quiet --allow-loopback --write-restricted-token --held-by <PID> --write-root <work> -- curl ... /health` 访问；失败返回 `inconclusive_loopback_control_failed`。
  4. **沙箱外连试探**：同一组目标各单次，经 `srt-win exec --quiet --allow-loopback --write-restricted-token --held-by <PID> --write-root <work>` 执行；判定 `TCP_RESULT=OK` 或 curl exit 0 为外连成功。
- 判定与来源：
  - 任一沙箱外连成功 → `fail` `sandbox_external_connection_succeeded`；
  - harness 结果缺失/执行错误 → `fail` `inconclusive_probe_harness_error`（不把工具故障当拒绝）；
  - 结果不完整 → `fail` `inconclusive_incomplete_results`；
  - host baseline 成立 + loopback 对照成立 + 全部沙箱外连失败（`AccessDenied:10013` / 连接失败 / 超时等）→ `pass`。
  - **所有结果 `denial_source=tool_best_effort`**，证据明确 `(tool_best_effort; behaviour only, not OS WFP audit)`；永不产出/声称 `windows_wfp_audit`、`windows_audit`、`network_proxy` 或 WFP 5157。
- srt-win 缺失/初始化失败：状态查询/授权/exec 失败均结构化 `fail`（`backend_unavailable`/`acl_grant_failed`/`inconclusive_*`），错误文本经 `sanitizeText` 脱敏限长，不输出原始命令/env/文件内容。

### 1.2 `fshelper.reachable`（`real_reachability.go`）

- 优先使用注入的 `RealProbeConfig.FSHelperReachability func(context.Context) error`（测试/工厂注入）；未注入时要求 `FSHelperExe` 显式配置：
  - 未配置 → `fail` `fshelper_not_configured`；路径不存在 → `fail` `fshelper_missing`；是目录 → `fail` `fshelper_invalid`；启动失败 → `fail` `fshelper_start_failed`；
  - 默认实现启动配置的可执行文件（最小系统 env 白名单，不透传 `PIEQI_*`/用户路径；无服务安装/注册），以 4 字节大端长度 + JSON 帧发送最小 `validate_write` 请求，读取 `protocol_version=1` 的帧响应（对端结构化拒绝即协议握手成功）；协议错/非法 JSON/空响应 → `fail` `fshelper_handshake_failed`；版本不符 → `fail` `fshelper_protocol_mismatch`；超时/取消 → `fshelper_timeout`/`fshelper_canceled`；结束强制回收子进程。
  - 结果附 `protocol_version=1` 摘要，不伪造 pass；不实际安装/启动服务（子进程仅用于本次握手并回收）。

### 1.3 `controlplane.reachable`（`real_reachability.go`）

- 按 `RealProbeConfig.ControlPlanePipeName` 或注入 `ControlPlaneDial func(ctx, pipeName, timeout) error` 尝试连接；未配置 → `fail` `controlplane_not_configured`；pipe 名非法 → `fail` `controlplane_invalid_config`；
- 默认 `Dial` 使用 `controlpipe.Dial(pipeName, timeout)` 以**当前用户**连接本地命名管道，短超时（默认 2s，上限 5s，受 ctx deadline 收紧），连接成功后立即关闭，不发送管理面请求、不访问运行中服务/3000；
- 连接失败 → `fail` `controlplane_unreachable`（错误脱敏限长）；超时/取消 → `controlplane_timeout`/`controlplane_canceled`；`controlpipe.Dial` 超时错误包装 `context.DeadlineExceeded`，移除 pipe 后拨号耗尽超时确定性归类 `controlplane_timeout`（2026-12-16 稳定性修复，见 `docs/notes/sandbox-test-stability.md`；fail-closed 不变）；
- 测试中启动同进程临时 `controlpipe.Server`（唯一随机 pipe 名、无服务安装）验证真实默认 Dial 可达，Stop 后再测为 fail-closed；也可使用注入 Dial fake。

## 2. 测试

默认套件（不设真实门，不调用真实 srt-win/服务/网络）：

```bash
cd D:/code/go/pieqi-v5-m5-4-real/sandboxd
go test ./... -count=1
GOOS=linux GOARCH=amd64 go build ./...
```

新增/更新测试覆盖：
- `real_m5_4_test.go`：
  - 装配：`RealWindowsProbes` 返回 10 项（原 7 项 + 3 新项），spec 合法，`network.outbound_denied` 为 `best_effort`/`tool_best_effort`；
  - fshelper：注入 Reachability 成功/失败（含 token/用户目录脱敏）/超时；未配置/缺失/目录/启动失败；自执行 helper 进程真实帧握手成功、坏版本、坏 JSON、静默退出、挂起超时回收；
  - controlplane：注入 Dial 成功/失败脱敏/DeadlineExceeded/超时/取消；未配置/非法 pipe；临时 controlpipe server 默认 Dial 可达与 Stop 后 fail（`real_m5_4_windows_test.go`）；
  - network：host baseline 成立（TCP 或 curl）→ pass 且 `tool_best_effort` 非权威源；无 host baseline → `inconclusive_no_host_baseline` 且不 grant；沙箱 TCP/curl 任一成功 → fail；loopback 对照失败 → inconclusive；harness 错误 → inconclusive；exec/status 错误 fail-closed 且脱敏；清理失败 → `probe_cleanup_failed`；取消 prompt fail；grant/revoke/restore/forget 参数与临时目录清理；
  - 聚合/取消：全 10 真实探针+ fake runner/注入可达聚合 `healthy`；controlplane 必需失败 → `unhealthy` RequiredFailed=1；运行中 cancel → `Report.Canceled=true`/`unhealthy`/`probe_canceled`。
- 既有 doctor 并发/超时/取消/缓存/审计/端口告警/7 项 real probe fake 测试全部保留并通过。
- 默认套件结果（2026-12-16，本 worktree）：

```text
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.732s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	2.609s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.097s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.137s
ok  	github.com/chenys101/pieqi/sandboxd/installer	7.620s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	2.983s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

（末次改动后复跑 `go test ./doctor -count=1` 为 `ok ...doctor 4.327s`；`GOOS=linux GOARCH=amd64 go build ./...` 通过。）

## 3. 真实探针显式门运行与证据（2026-12-16，本 worktree）

命令（仅显式 env 门触发；默认 `go test ./doctor` skip；真实操作仅 `.tmp-m5-4-real`）：

```bash
cd D:/code/go/pieqi-v5-m5-4-real/sandboxd
PIEQI_M5_4_RUN_REAL_PROBE=1 go test ./doctor -run TestRealWindowsProbes_Gated -count=1 -v -timeout 240s
```

结果：**exit 0**，`--- PASS: TestRealWindowsProbes_Gated (13.80s)`，10/10 必需检查 `pass`，`health=healthy`。关键原始输出片段：

```text
real probe temp root: D:\code\go\pieqi-v5-m5-4-real\.tmp-m5-4-real holder_pid=22672
doctor report: { ... "health": "healthy", "cache_status": "force", "checks": [ ... ] }
network.outbound_denied: pass
  evidence: "host_baseline=true loopback_control=true sandbox_external_success=0 sandbox_external_failed=4 expected=4 (tool_best_effort; behaviour only, not OS WFP audit)"
  denial_source: "tool_best_effort"
  samples:
    host_tcp_8_8_8_8_53: result=OK ok=true
    host_tcp_223_5_5_5_53: result=OK ok=true
    host_curl_https_example_com: exit=0 ok=true
    host_curl_http_example_com: exit=0 ok=true
    sandbox_loopback_control: ok=true
    sandbox_tcp_8_8_8_8_53: result=ERROR socket=AccessDenied:10013
    sandbox_tcp_223_5_5_5_53: result=ERROR socket=AccessDenied:10013
    sandbox_curl_https_example_com: exit=7
    sandbox_curl_http_example_com: exit=7
fshelper.reachable: pass
  evidence: "fs-helper handshake ok protocol_version=1 (local process; no service started)"
  observed: "protocol_version=1 ok=false rejection=lease_not_found"
controlplane.reachable: pass
  observed: "dial=ok closed=true"
post-run status: persistent_grants=none profile_grant=none
cleaned temp root D:\code\go\pieqi-v5-m5-4-real\.tmp-m5-4-real
--- PASS: TestRealWindowsProbes_Gated (13.80s)
PASS
ok  	github.com/chenys101/pieqi/sandboxd/doctor	15.891s
```

清理后独立复查（只读）：

```text
ROOT_EXISTS=false
persistent_grants.state= none
profile_grant.state= none
```

## 4. 边界与未决

- **G3-B1 行为门不提供 5157**：本探针只验证外连拒绝行为（`AccessDenied:10013` / curl exit 7），不采集/不宣称 WFP 5157 结构化事件、`windows_wfp_audit`、`windows_audit`、`network_proxy`；`denial_source` 恒为 `tool_best_effort`。
- **主机外网依赖**：host baseline 来自本机实网（本次 `8.8.8.8:53`/`223.5.5.5:53` raw TCP OK、example.com https/http curl exit 0）；无外网时探针返回 `inconclusive_no_host_baseline` fail，不硬判 pass；网络环境变化需复跑。
- **fshelper.reachable 边界**：生产适配器默认按 `FSHelperExe` 启动本地进程做真实帧握手；显式门测试使用测试二进制自执行作为 fs-helper 协议握手 harness（未安装/未启动服务、未运行生产 `pieqi fs-helper` 常驻）。`internal/core` 生产装配（`defaultSandboxDoctorProbes`）目前只传 `TempRoot`，尚未配置 `FSHelperExe`/`ControlPlanePipeName`，因此未接线场景下两项会明确 fail-closed（`fshelper_not_configured`/`controlplane_not_configured`），不伪造 pass。
- **controlplane.reachable 边界**：只验证配置 pipe 的当前用户短超时 Dial 可达并立即关闭，不完成握手、不调用管理 API、不访问运行中 pieqi/3000；显式门使用同进程临时 `controlpipe.Server`（唯一随机 pipe，无服务安装）验证真实 Dial 路径，Stop 后验证不可达 fail-closed。真实安装后的 daemon/服务管道活探与 M5-3 安装器接线仍未全。
- **未决**：main/生产 wiring 为 fshelper/controlplane 注入真实路径/pipe 名、真实 `pieqi fs-helper` 可执行路径在已安装布局下的探针复跑、sandboxd daemon 安装后的活探、以及 M5-6 启动装配对新增配置项的读取（本票不改 `internal/` 生产代码、不新增配置字段）。`sandbox.enabled` 默认仍 `false`。

## 5. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-4-real`（分支 `m5-4-real`）并本地 commit；未 push、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未改 `D:\code\go\pieqi`、未切主分支。
- 未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`、未绑 3000、未跑 e2e。
- 真实 srt-win 操作仅限本 worktree `.tmp-m5-4-real\`，同进程 `--holder-pid` 完成 grant→exec→revoke/restore/forget；外部连接探针少量限时单次；结束确认 `persistent_grants.state=none`、`profile_grant.state=none`、临时目录已删除。
- 未执行 `install/uninstall/profile grant/acl recover`，未改系统账户/防火墙/注册表/计划任务/服务，未执行真实 MCP；`sandbox.enabled` 默认仍 `false`。
