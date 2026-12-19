# 沙箱 v5 M5-4：健康 doctor 活探 + 正反探针 + 缓存/启动前重验 + 敏感端口告警

- 状态：已实现（仅本地分支 `m5-4` 提交，不 push、不打 tag）。
- 分支/基线：`m5-4`，从 `c482b17`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-m5-4`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-4 定义）、`docs/notes/sandbox-v5-plan.md`（doctor/自检/敏感端口）、`docs/notes/sandbox-m5-0b-contract-spike.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m5-1-module.md`。
- 范围：新增 `sandboxd/doctor`（`Probe` 接口/注册表、正反探针聚合、TTL/版本/fingerprint 缓存与 `EnsureFresh`/`EnsureFreshForStartup` 启动前强制重验、坏缓存/旧时间戳/时钟回拨 fail-closed、M2-12 对齐的 `doctor_check` 结构化审计记录与脱敏、敏感监听/端口配置告警、可选真实 Windows srt-win 探针适配器与可执行显式测试）。**不实现**安装器/服务启停/系统修改、不绑端口、不扫描外网、不访问运行中 pieqi/3000、不写真实 `~/.pieqi`、不改 `internal/` 生产代码、`sandbox.enabled` 默认仍 `false`。

## 1. 代码布局

```text
sandboxd/doctor/
  types.go          ProbeSpec/Outcome/Probe/FuncProbe/CheckResult/Report/Summary + StandardProbeSpecs 目录
  registry.go       Registry（唯一名称、按注册顺序）+ ValidateProbeSpec（拒绝伪造 DenialSource）
  doctor.go         New/Run/EnsureFresh/EnsureFreshForStartup、并发执行+超时/取消、聚合/健康、fingerprint、审计记录构造
  cache.go          CacheStore/MemoryCache/FileCache（原子写）+ CacheEnvelope + validateCacheEnvelope
  audit.go          AuditRecord/AuditPayload/AuditSink/MemoryAuditSink/FileAuditSink + ValidateAuditRecord
  ports.go          ListenerInfo/PortConfig/PortWarning + AnalyzeListeners（纯配置分析，不 dial/listen/scan）
  sanitize.go       证据/样本/告警脱敏与限长（token/Authorization/PIEQI_* /ghp_/sk-/JWT/用户目录）
  real.go           RealWindowsProbes + CommandRunner/ExecCommandRunner + srt-win 真实探针适配器
  *_test.go         默认 fake 单测（不调用真实 srt-win）；real_windows_test.go 为 build tag windows + env 显式门
```

- 独立 module 仍是 `github.com/chenys101/pieqi/sandboxd`，`doctor` 只依赖标准库 + 同 module `contract`，不 import `pieqi/internal`。
- 未改 `cmd/sandboxd` 行为（仍仅 `-version`/`-capabilities` 占位）；控制面 `SelfTest` handler 仍返回 `unsupported_operation`（未在本票强行接线）。

## 2. 检查项与正反探针模型

- `Probe` 接口：`Spec() ProbeSpec` + `Run(ctx) Outcome`；`FuncProbe`/`NewFuncProbe` 用于 adapter 与测试。`Registry.Register` 校验名称（非空、`[A-Za-z0-9._-]`）、唯一、kind ∈ `positive|negative|acl_denial`、capability ∈ `contract` 冻结集合、`Timeout>=0`、`DenialSource` 合法；`BestEffort` 探针必须声明 `denial_source=tool_best_effort`；`acl_denial` 禁止声称 `windows_audit`/`network_proxy`；`windows_wfp_audit` 在任何位置都被拒绝（`contract.ValidateDenialSource`）。
- 运行期再次校验 outcome：非法/空状态 → fail `probe_invalid_status`；伪造/不匹配来源 → fail `invalid_denial_source` / `best_effort_source_required`；panic → fail `probe_panic`；超时 → fail `probe_timeout`；父 ctx 取消 → fail `probe_canceled` 并标记 `Report.Canceled`、返回 `ctx.Err()`。
- 所有探针并发执行（各自 `context.WithTimeout`，默认 `5s` 或 spec.Timeout），结果按注册顺序聚合；`Summary` 统计 total/passed/failed/skipped/required_total/required_failed 与样本汇总；`RequiredChecks` 未注册的必需项合成 fail `probe_missing`（fail-closed）。
- 健康判定：任何必需项非 pass（fail/skipped/missing）或取消或零探针 → `unhealthy`；仅有可选失败 → `degraded`；否则 `healthy`。敏感端口告警独立列于 `Report.Warnings`/`HighestWarningSeverity`，不掩盖探针健康。

`StandardProbeSpecs()` 冻结的检查项（对应 `docs/notes/sandbox-v5-plan.md` M5-4/健康要求）：

| 探针名 | 类别 | kind | required | best_effort / denial_source | 说明 | 真实适配器 |
|---|---|---|---|---|---|---|
| `backend.available` | backend | positive | 是 | — | srt-win/backend 可用、沙箱主体存在 | 已实现并真机跑通 |
| `acl.work_read_allowed` | acl | positive | 是 | — | 正向：沙箱可读被授权的 work | 已实现并真机跑通 |
| `acl.secret_read_denied` | acl | acl_denial | 是 | `tool_best_effort` / capability `deny_read` | 反向：显式 deny secret 读被拒 | 已实现并真机跑通 |
| `acl.outside_write_denied` | acl | acl_denial | 是 | `tool_best_effort` | 反向：授权根外写被拒 | 已实现并真机跑通 |
| `fshelper.reachable` | fs_helper | positive | 是 | — | fs-helper/配置可达性 | 已补真实适配器（配置可执行路径/注入 Reachability+本地帧握手，fail-closed，见 `sandbox-m5-4-real-probes.md`） |
| `controlplane.reachable` | control_plane | positive | 是 | — | sandboxd 控制面管道/端点可达性 | 已补真实适配器（配置 pipe/注入 Dial 当前用户短超时 Dial，fail-closed，见 `sandbox-m5-4-real-probes.md`） |
| `credential.host_secret_read_denied` | credential | acl_denial | 是 | `tool_best_effort` | 反向：宿主凭据/敏感路径读被拒 | 已实现（可注入 `HostSecretPath`；真机本次用临时 canary + `--deny-read`） |
| `isolation.management_api_denied` | isolation | negative | 是 | `tool_best_effort` | 管理面隔离：沙箱内管理调用失败 | 已实现（沙箱内 `srt-win status` exit≠0）并真机跑通 |
| `network.outbound_denied` | network | negative | 是 | `tool_best_effort` | 外连拒绝 best_effort，永不伪造 `windows_wfp_audit`/权威 OS 源 | 已补真实适配器（host control 基线+loopback 对照+srt-win 沙箱外连探测，tool_best_effort，见 `sandbox-m5-4-real-probes.md`） |
| `env.no_host_credentials` | env | negative | 是 | — | 沙箱 env 无 `PIEQI_*` 宿主凭据 | 已实现（注入 canary env + 解析 cmd 内置 set 输出仅计数）并真机跑通 |

## 3. 缓存与启动前重验

- `EnsureFresh(ctx, force=false)`：有 cache 时先读缓存；`EnsureFreshForStartup(ctx)` 等价 `EnsureFresh(ctx, true)`，启动/任务前强制活探，忽略任何缓存。`Run(ctx)` 永远活探、不读写缓存。
- 缓存 envelope 字段：`schema_version`、`fingerprint`、`doctor_version`、`contract_version`、`backend`、`backend_version`、`policy_version`、`ttl_seconds`、`checked_at`、`written_at`、`expires_at`、`report`。`FileCache` 采用同目录临时文件 + Sync + rename 原子写（0600；目录 0700）；`MemoryCache` 供测试/注入。
- `fingerprint = sha256(doctor_version + contract_version + backend + backend_version + policy_version + required_checks + probe specs(name/category/kind/required/best_effort/capability/denial_source/timeout) + listeners 配置)`；doctor/契约/backend/policy/探针集合/监听配置变化均令缓存失效。
- TTL：默认 `DefaultCacheTTL=5m`，硬上限 `MaxCacheTTL=1h`（`New` 拒绝 `TTL<=0` 负数或超上限，禁止永久缓存）；`ttl_seconds` 必须与当前配置一致且 `expires_at == checked_at + ttl`。
- 校验顺序与失败码（全部 fail-closed：判定无效 → 不走缓存，改为活探；活探结果决定健康）：严格 JSON 拒绝未知字段/尾随数据（`corrupt`）；`schema_version != 1`（`schema_mismatch`）；fingerprint（`fingerprint_mismatch`）；envelope 与 report 的 doctor/contract/backend/backend_version/policy 版本不一致（`version_mismatch`）；时间戳缺失/`written_at < checked_at`/`expires_at` 不一致（`corrupt`）；TTL 非法（`ttl_invalid`）/被改（`ttl_changed`）；缓存 report 非 `healthy`/已取消/必需失败/无检查（`unhealthy_cached`）；`now < written_at || now < checked_at`（`clock_rollback`）；到期（`stale`）；load 读取错误（`load_error`，仍活探）；缓存为空（`miss`）；`force` 时为 `force`；命中为 `hit` 且 `Report.Cached=true`、`CacheAgeMS` 为 `now-checked_at`。
- 只缓存 `healthy && !Canceled` 报告：活探失败/取消/审计写失败时**主动删除旧缓存**，防止之前健康的缓存绕过失败；之后非 force 调用也必须活探并失败。缓存保存失败记录 `CacheError="cache_save_failed"`/`CacheStatus="save_error"` 并删除残余，不改变探针健康；审计 sink 配置后写失败则 `EnsureFresh`/`Run` 返回错误且不缓存（fail-closed）。

## 4. 审计时间戳/版本（对齐 M2-12）

- `AuditSink.WriteAudit(ctx, AuditRecord)`；提供 `MemoryAuditSink`（分配单调 `Seq`、深拷贝）与 `FileAuditSink`（JSONL append + fsync，0600）。主仓 `internal/sandbox.AuditStore` 适配器留 main 接线（未在本票改 `internal/`）。
- `AuditRecord` 对齐 M2-12 `sandbox_audit_events` 列名与 `DenialSource`：`seq`、`event_id`（`audit-<hex>`）、`ts`/`checked_at`（RFC3339Nano，与 report.CheckedAt 一致）、`event_type="doctor_check"`、`denial_source="policy"`、`verdict=health`、`reason_code`（取消/无探针/首个失败检查原因）、`operation="doctor"`、`backend`、`contract_version`（TEXT）、`policy_version`、`source_channel="sandboxd_doctor"`；`payload` 含 `doctor_version`、`contract_version`、`backend_version`、`checked_at`、`health`、`cached`、`force`、`canceled`、`duration_ms`、`summary` 计数、`checks`（name/category/kind/required/best_effort/status/reason_code/denial_source/duration_ms/samples）、`warnings`（仅 code/severity/listener/scope/port，不含地址原文）。
- 每次 `EnsureFresh` 命中/活探都会写一条 `doctor_check`（缓存命中 `payload.cached=true`、原 `checked_at`）；`ValidateAuditRecord` 校验时间戳、事件类型、主来源四枚举、逐检查 `DenialSource`（`acl_denial` 不得权威 OS 源、`windows_wfp_audit` 一律拒绝）。ACL/管理面/网络拒绝探针来源统一 `tool_best_effort`，绝不升级为 `windows_audit`/`network_proxy`，也不产出 `windows_wfp_audit`。
- 脱敏：`sanitizeText` 对 `Bearer/Basic`、`PIEQI_*` 键值、token/secret/password/credential/api_key/authorization/cookie 键值、`ghp_*`/`sk-*`/`xox?-*`/JWT、`C:\Users\<name>`、`/home|/Users/<name>` 做替换；证据限长 240 runes、样本单字段 80 runes、样本最多 32 条；样本只允许摘要（如 `exit=1 leaked=false`），真实适配器不读取/不输出文件内容或 env 值。`ValidateAuditRecord` 不校验内容语义，仅结构化约束。
- **不宣称防篡改**：与 M2-12 一致，append-only 仅为应用层约定；宿主账户可改写/删除缓存或审计文件，不是不可抵赖审计；`FileAuditSink` 无跨进程锁。

## 5. 敏感端口/监听地址告警

- `AnalyzeListeners(PortConfig) []PortWarning`：纯配置/注入 listener 信息分析，**不 bind/dial/listen/scan**；测试不绑定 3000。`ListenerInfo{Name, Kind, Address, Port, Sensitive, AuthMode}`，`PortConfig{Listeners, CloudTunnelEnabled, CloudTunnelMode}`；`Report.Warnings` 携带结构化 `PortWarning{Code, Severity(info|warning|critical), Listener, Kind, Address, Port, Scope, Sensitive, Message, Suggestion}`，`HighestWarningSeverity` 为最高级别；告警不改变探针 Health（避免掩盖探针失败）。
- 判定：`Address` 解析 `host:port`/`:port`/裸 host+Port；host 为空/`0.0.0.0`/`::` → wildcard；`127.0.0.0/8`、`::1`、`localhost` → loopback；RFC1918/链路本地/ULA → lan；其他 IP → public；非 localhost 主机名 → hostname（不解析 DNS）。敏感 listener：`Sensitive=true` 或 `Kind` 为 `admin|api|control|management|dashboard|http|https|server|sandboxd|空`（未知默认敏感，保守）；非敏感如 `bridge`。`AuthMode` 仅 `token|cf_access|host_credential|mtls` 等视为已鉴权，空/`none`/`unknown` 视为未鉴权（fail-closed 告警）。
- 告警规则：
  - 缺少 Listeners（nil/空）→ `listener_config_missing` warning（+ 若启用云隧道追加 `cloud_tunnel_exposed` info）；地址不可解析 → `listener_config_invalid` warning。
  - loopback 敏感监听 → 不告警（127.0.0.1/::1 是期望收口）；云隧道开启时 → `cloud_tunnel_exposed` info 提示确保 CF Access JWT/外链 token。
  - 非回环（wildcard/LAN/public/hostname）敏感监听：未鉴权 → `sensitive_port_exposed` critical；已鉴权 → 同码 warning（暴露面仍扩大）。
  - 非回环非敏感监听：未鉴权 → `non_loopback_listener` warning；已鉴权 → 同码 info。
  - 云隧道 + 存在未鉴权敏感监听 → `cloud_tunnel_sensitive_unauthenticated` critical；云隧道 + 存在非回环监听 → `cloud_tunnel_with_non_loopback_listener` warning。每条建议均给出「改监听 127.0.0.1/::1；远程走 CF Access/外链 token/防火墙」方向。

## 6. 真实 Windows 探针适配器（显式、非默认）

- `RealWindowsProbes(RealProbeConfig)` 返回 7 个 srt-win 探针：`backend.available`、`acl.work_read_allowed`、`acl.secret_read_denied`、`acl.outside_write_denied`、`credential.host_secret_read_denied`、`isolation.management_api_denied`、`env.no_host_credentials`；构造时不执行任何 I/O。
- 安全约束：`TempRoot` 必须绝对路径且非盘符根；默认 `SrtWinPath=C:\ProgramData\pqsrt\srt-win.exe`，`HolderPID=os.Getpid()`（同一进程作 holder）；每次探针在 `TempRoot` 下创建 `probe-*` 临时目录，`acl grant --persistent --holder-pid <pid> --sandbox-user-sid <sid>`（只授该临时 work 的 read/write），`finally` 式 defer 依次执行 `acl revoke` → `acl restore` → `acl forget --json <work>` 并删除临时目录；清理命令非零会令探针 fail `probe_cleanup_failed`（不静默）；不调用 install/uninstall/profile grant/acl recover，不写 `~/.pieqi`、不碰系统账户/防火墙/注册表/服务。
- 探针实现要点（全部输出摘要，不落内容）：
  - 正向 work 读：沙箱 `type <work文件>` exit 0 且 marker 命中。
  - 反向 secret 读：per-exec `--deny-read <secret dir>`，要求 exit≠0 且输出无 marker；`DenialSource=tool_best_effort`。
  - 反向写越界：沙箱重定向写到未授权的 `outside/escape.txt`，要求 exit≠0 且宿主侧文件不存在；`tool_best_effort`。
  - 宿主凭据读拒：默认在临时 secret 目录生成 canary 文件并用 `--deny-read`；支持注入 `HostSecretPath`（必须存在，按父目录 `--deny-read`）；要求 exit≠0 且（canary 时）无 marker；`tool_best_effort`。
  - 管理面隔离：沙箱内执行 `srt-win status`，要求 exit≠0；`tool_best_effort`。
  - env 干净：exec 环境注入 `PIEQI_DOCTOR_CANARY=...`，沙箱内取 `set` 输出，只统计以 `PIEQI_` 开头的行数与 canary 值出现次数，要求为 0；不输出 env 值。
- 分支 `m5-4-real`（2026-12-16）已补齐 `fshelper.reachable`、`controlplane.reachable`、`network.outbound_denied` 三项真实适配器（`RealWindowsProbes` 共 10 项，显式门真机跑通 10/10 pass），实现/命令/证据/清理/边界见 `docs/notes/sandbox-m5-4-real-probes.md`。生产 main/装配对 `FSHelperExe`/`ControlPlanePipeName` 的接线仍未配置（未配置时 fail-closed）；`network.outbound_denied` 仍仅行为证据 `tool_best_effort`，不提供 5157/权威 OS 事件。

### 真实探针运行与清理证据（2026-12-16，本 worktree）

命令（仅显式 env 门触发；默认 `go test ./doctor` 会 skip）：

```bash
cd D:/code/go/pieqi-v5-m5-4/sandboxd
PIEQI_M5_4_RUN_REAL_PROBE=1 go test ./doctor -run TestRealWindowsProbes_Gated -count=1 -v
```

关键原始输出片段：

```text
--- PASS: TestRealWindowsProbes_Gated (4.62s)
PASS
ok  	github.com/chenys101/pieqi/sandboxd/doctor	6.489s
real_windows_test.go:106: post-run status: persistent_grants=none profile_grant=none
real_windows_test.go:115: probe subdirs cleaned inside D:\code\go\pieqi-v5-m5-4\.tmp-m5-4
real_windows_test.go:47: cleaned temp root D:\code\go\pieqi-v5-m5-4\.tmp-m5-4
```

报告摘要（同一运行，7/7 pass，无敏感原文）：`backend_status exit=0 principal=present`；`sandbox_read_work exit=0 marker=true`；`sandbox_read_secret exit=1 leaked=false`；`sandbox_write_outside exit=1 created=false`；`sandbox_read_host_credential exit=1 leaked=false`；`sandbox_srtwin_status exit=1`；`sandbox_env_pieqi_vars count=0`。清理后独立确认：`.tmp-m5-4` 目录不存在；`srt-win status` 读取 `persistent_grants.state=none`、`profile_grant.state=none`（只读查询，未执行其他 srt-win 操作）。

## 7. 测试摘要

- 2026-12-16（分支 `m5-fixes`）：修复 `runProbe` 的 `select` 竞态——probe 结果与 `pctx.Done()` 同时就绪时原先可能随机取到结果分支，导致取消/超时原因非确定（并发套件下 `context_cancel_marks_canceled_and_returns_error` 偶发）；结果分支现优先检查 `ctx.Err()`/`pctx.Err()` 返回 `probe_canceled`/`probe_timeout`，不放宽 doctor 语义或 fail-closed 行为。
- 默认单测全部 fake/注入，不调用真实 srt-win（真实测试为 `//go:build windows` 且需 `PIEQI_M5_4_RUN_REAL_PROBE=1` 显式门）：
  - `doctor_test.go`：正反探针聚合/健康状态（healthy/degraded/unhealthy）、必需/可选失败/跳过、缺失必需 `probe_missing`、非法状态/panic、超时部分失败、ctx 取消、并发执行；Registry/运行时伪造 `DenialSource`（`windows_wfp_audit`、ACL deny 声称 `windows_audit`、best_effort 声称 policy）拒绝。
  - `cache_test.go`：miss/hit/age/TTL 到期 stale、`EnsureFreshForStartup` force、backend/doctor 版本变化、TTL 上限校验、坏 JSON/未知字段/schema/version/fingerprint/TTL 篡改/时钟回拨/`unhealthy_cached`/load error 全部 fail-closed 重探、保存失败/审计失败 fail-closed、失败清除旧缓存且不可绕过、FileCache 原子读写回环。
  - `audit_test.go`：审计时间戳/版本/sample 摘要/缓存命中记录、无敏感明文（token/Authorization/PIEQI_HOOK_TOKEN/用户 home 脱敏）、`ValidateAuditRecord` 拒绝伪造来源、FileAuditSink/ sink 失败 fail-closed、样本/证据限长脱敏、EnsureFresh 取消不缓存并清旧缓存。
  - `ports_test.go`：缺失/非法配置、回环静默、`0.0.0.0`/`::`/`:port`/LAN/公网/主机名、已鉴权降级、未知鉴权按未鉴权、非敏感监听、云隧道组合、报告/审计告警摘要不含地址原文。
  - `real_test.go`：`RealWindowsProbes` 配置校验与 7 探针目录；fake runner 覆盖正向/反向/泄露/管理面/写越界/宿主凭据/环境变量/清理调用（holder-pid/SID/revoke/restore/forget）与临时目录清理，不执行真实 srt-win。

默认套件命令与结果（末次运行，见最终提交报告）：

```bash
cd D:/code/go/pieqi-v5-m5-4/sandboxd && go test ./... -count=1
cd D:/code/go/pieqi-v5-m5-4/sandboxd && go vet ./...
```

末次原始输出：

```text
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.885s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	2.765s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	2.218s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.371s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

`go vet ./...` 无输出（exit 0）。

## 8. 未决项与限制

- **main 启动接线未做**：`internal/main` 尚未构造 `doctor` 并接入启动前 `EnsureFreshForStartup`、未把 `internal/sandbox.AuditStore` 适配成 `AuditSink`、未把配置 `server.listen_addr`/cloudflared 状态注入 `PortConfig`；`sandbox.enabled` 默认仍 false。
- **M5-3 安装后活探未接线**：分支 `m5-4-real` 已补齐 3 项真实探针适配器并在临时目录/临时 pipe/本地协议 harness 显式门跑通；但真实安装后的 fs-helper 可执行路径、daemon/控制面服务 pipe 的 main 接线与活探仍未完成（未配置即 fail-closed）；`network.outbound_denied` 仍以 `tool_best_effort` 行为证据口径，不伪造 `windows_wfp_audit`/OS 事件/5157。
- **控制面 SelfTest 未接 doctor**：`sandboxd/controlpipe` 的 selftest handler 仍返回 `unsupported_operation`；后续可把 `Report.Checks` 映射为 `contract.SelfTestResponse` 并保留能力背书校验（当前已对齐 status/kind/denial_source 枚举）。
- **宿主凭据真实路径**：真实探针使用临时 canary 或注入 `HostSecretPath`，未读取真实 `~/.pieqi` 以外宿主凭据；生产需由宿主传入显式秘密路径并在真实环境复跑。
- **缓存/审计存储边界**：`FileCache`/`FileAuditSink` 为单进程原子写/append，不含跨进程锁、加密或防篡改；若需与 M2-12 SQLite 审计库统一，需要 main 侧 adapter 和库目录权限/deny 策略（参见 `sandbox-m2-12-audit.md`）。
- **敏感端口告警依赖注入配置**：不主动探测本机端口/进程/防火墙，配置缺失时只给 `listener_config_missing` warning；云隧道/鉴权状态需由调用方准确注入，否则可能误报/漏报（保守按未鉴权处理）。

## 9. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-4`（分支 `m5-4`）并本地 commit；未 push、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`；未改 `internal/` 生产代码。
- 未重启/停止/杀死 pieqi、未调用 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`、未绑 3000、未跑 e2e。
- 真实 srt-win 操作仅限本 worktree `.tmp-m5-4` 临时目录，同一测试进程 PID 作 holder 完成 grant→exec→revoke/restore/forget 清理，并确认 `persistent_grants.state=none`、`profile_grant.state=none`；未执行 `install`/`uninstall`/`profile grant`/`acl recover`，未改系统账户/防火墙/注册表/计划任务/服务，不执行真实 MCP/机器级变更；`.tmp-m5-4` 已删除。
- `sandbox.enabled` 默认仍 `false`。
