# 沙箱 v5 M5-6：生产启动装配（doctor / AuditStore / sandbox_leases 对账 / Reaper 接线，fail-closed）

- 状态：已实现（仅本地分支 `prod-wiring` 提交，不 push、不打 tag）。
- 分支/基线：`prod-wiring`，从 `3ecf067`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-prod-wiring`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-6/M5-4/M5-3/M3-4/M3-5/M5-5/M4-2）、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-5-meta-version.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m3-5-g10-g11-g12.md`、`docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-m4-2-cross-attempt.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`、`docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`。
- 范围：把既有沙箱组件接到生产启动路径——配置门改为启动期 fail-closed 装配、doctor `EnsureFreshForStartup`（启动前 + 任务运行前重验）、`AuditStore` 打开/注入/关闭与 doctor 审计适配、SQLite `sandbox_leases` 持久化与启动对账、`Reaper`/`AttemptRegistry`/`LeaseApplyService` 接线、任务终态/取消/失败回收钩子；全部依赖可注入，测试不跑真实 srt-win/daemon/安装器。
- 不做：不实现 sandboxd 命名管道/安装器/真实 srt-win 物化（M5-3）、不实现真实 srt-win/daemon 真机演练（M5-3/M5-6 真机门）、不自动生成真实沙箱任务的 LeasePlan（由后续物化/策略路径提供）、不改非沙箱行为。

## 1. 配置默认与启用语义

- `sandbox.enabled` 默认仍 `false`；`false` 时 `cmd/pieqi` **完全不调用** `AssembleSandboxRuntime`：不建审计目录/库、不调 doctor、不打开/对账 `sandbox_leases`、不建 Reaper/AttemptRegistry、不注入 provider/audit/cleanup 钩子，非沙箱行为与既有测试不变。
- `sandbox.enabled=true` 不再在 `config.Load()` 加载期被强制关闭（M0–M1 临时门由 M5-6 启动装配取代）：配置保留 `true`，由 `main` 在监听前调用装配；任何初始化失败 `logger.Fatal` 拒绝启动，绝不静默降级到非沙箱。`sandbox.on_failure`（含 `fallback`）仍加载期告警并忽略。
- `config.example.yaml` 注释同步更新；`internal/config/sandbox_test.go` 更新为 `enabled=true` 保留、on_failure 仍告警忽略。

## 2. 装配顺序与生命周期（`core.AssembleSandboxRuntime`）

`cmd/pieqi/sandbox_wiring.go` 的 `assembleSandboxRuntimeForServer` 是 main 入口；`core.AssembleSandboxRuntime` 是可注入装配函数（`internal/core/sandbox_prod_wiring.go`）。

1. `Enabled=false`：立即返回 `(nil, nil)`，无任何副作用。
2. 校验私有审计目录 `<dataRoot>/sandbox/audit`（默认；可注入 `AuditDir`）：经 `sandbox.ResolvePath` 拒绝未授权 reparse/junction/symlink，已存在但不是目录也拒绝；失败 `sandbox_audit_path_invalid`。
3. 打开 `sandbox.AuditStore`（`OpenAuditStore`：WAL、`synchronous=FULL`、单写者文件锁、0600/0700）；失败 `sandbox_audit_open_failed`。失败路径立即 `Close()` 释放锁。
4. 打开 `PersistentLeaseManager`（从 `TaskStore.Backend()` 的 `store.SandboxLeaseRepo` 读取 `sandbox_leases` 表与 `meta.sandbox_lease_revision`）；缺 repo/读失败/损坏行 fail-closed（`sandbox_lease_store_failed`）。
5. 构造 `AttemptRegistry`、`SecretDenyManager`、`LeaseApplyService`、`Reaper` 并互相接线（Manager/Apply/Reaper 共用同一个 AttemptRegistry；Reaper 持有 Manager/Secrets/Attempts）。
6. `sandbox.ReconcileLeasesOnStartup`：激活活跃 Attempt（来自 `ActiveSandboxAttempts(store)`：`running`/`waiting_input` 的沙箱任务；或注入列表）并重建路径根归属；不在活跃集合的活跃租约标 `orphan` 并持久化推进 revision；孤儿 Attempt 在注册表退休；`Reaper.Reconcile` 回收后端孤儿 `attempt:*` ACL/SID 与秘密 holder，非 attempt principal 与活跃 Attempt 不动。失败 `sandbox_reconcile_failed`。
7. 构造 `doctor.Doctor`（可注入 `DoctorProbes`/`DoctorProbeBuilder`/`DoctorListeners`/`DoctorRequiredChecks`/`DoctorAuditSink`；生产默认真实 Windows 探针 + 标准 Required 检查 + 监听/隧道配置）；doctor 审计经 `doctorAuditAdapter` 写入同一 `AuditStore`（`doctor_check`，脱敏/白名单入库）。`doctor.New` 失败 `sandbox_doctor_init_failed`。
8. 执行 `EnsureFreshForStartup(ctx)`（强制活探，忽略缓存）；返回错误 `sandbox_doctor_failed`；`Canceled`/`health != healthy`/`RequiredFailed > 0`/无检查均 `sandbox_doctor_unhealthy`（结构化错误含首个失败探针与 reason code），并关闭 AuditStore 释放锁。
9. 构造/注入 fs-helper provider（`Provider` 直注、`ProviderBuilder` 或 `HelperExe` 默认 `SandboxFSProvider`，`PlanFor` 从持久化租约按 `(LogicalTaskID, TaskID, Attempt)` 过滤）；缺 provider/helper 可执行文件不可用 `sandbox_provider_unavailable`。
10. 返回 `*SandboxRuntime`；`AttachTaskRunner` 注入 `AuditSink`、fs-helper provider、任务前门（`SetSandboxPreStartGate`）与终态回收钩子（`SetSandboxTaskCleanup`）；`AttachFeedbackStore`/`AttachRequirementStore` 注入同一 provider。
11. 生命周期：`main` 在 `defer` 与信号关停路径调用 `SandboxRuntime.Close()`（幂等）：关闭 provider（回收 helper 子进程）→ `AuditStore.Close()`（排空异步队列 + checkpoint + 释放锁）。
12. 任务运行前（print `run` 与 ACP `runACP` 在 `sandboxInitGate` 之前）：`EnsureTaskReady` 再调 `doctor.EnsureFreshForStartup`（强制活探）并激活 Attempt 身份；失败按 `FailureClassSandboxInitFailed` fail-closed（不启动 agent、不弹审批卡、不写 hook settings）。
13. 任务终态（completed/failed/cancelled，含 `Cancel`/`forceFailTask` 直接 Update 路径）：`CleanupTask` 关闭该任务 fs-helper、撤销租约并回收 ACL/秘密 holder（`LeaseApplyService.RevokeTask`）、`Reaper.ReapAttempt` 幂等补漏、退休 Attempt 身份；回收错误包装 `sandbox_cleanup_failed` 返回，`TaskRunner` 记录错误日志并追加「沙箱回收失败」任务事件（错误文本经 `SanitizeAuditTextForLog` 脱敏），不静默吞。

## 3. fail-closed 矩阵

| 场景 | 错误码/行为 | 结果 |
|---|---|---|
| `sandbox.enabled=false` | 不调用装配；无目录/DB/探针/Reaper | 非沙箱行为不变 |
| 审计目录 symlink/junction/reparse 或已存在非目录 | `sandbox_audit_path_invalid` | 拒绝启动，不建库 |
| `OpenAuditStore` 失败（权限/锁/坏库） | `sandbox_audit_open_failed` | 拒绝启动 |
| `sandbox_leases` repo 缺失/读失败/损坏行 | `sandbox_lease_store_failed` | 拒绝启动，关闭已开 AuditStore |
| ACL 后端未配置/生产缺 `PIEQI_SANDBOX_USER_SID` | `sandbox_acl_backend_unavailable` | 拒绝启动（不伪造 SID/不跑真实 srt-win） |
| 启动对账失败（Reaper/持久化/跨 Attempt 根冲突） | `sandbox_reconcile_failed` | 拒绝启动 |
| doctor 初始化失败（探针注册/构造） | `sandbox_doctor_init_failed` | 拒绝启动 |
| doctor `EnsureFreshForStartup` 返回错误 | `sandbox_doctor_failed` | 拒绝启动；写/保留失败审计后关闭 |
| doctor 必需探针失败/缺失（缺 srt-win/fs-helper/控制面等） | `sandbox_doctor_unhealthy` | 拒绝启动；不静默降级/不回退非沙箱 |
| 缺 fs-helper provider/helper 可执行文件 | `sandbox_provider_unavailable` | 拒绝启动 |
| 任务运行前 doctor 重验失败 | `sandbox_doctor_unhealthy`/`sandbox_doctor_failed` | 任务 failed（`FailureClassSandboxInitFailed`），不启动 agent、不 Approve、不写 hook settings |
| 任务 Attempt 激活失败 | `sandbox_attempt_activate_failed` | 任务 failed fail-closed |
| G3-A 审计写失败 | `audit_write_failed`（PermissionWire fail-closed） | 不 Approve、单次 Deny、无审批卡、任务事件 `policy_deny` |
| 任务终态回收失败 | `sandbox_cleanup_failed` | 错误日志 + 任务事件「沙箱回收失败」（脱敏），不静默吞 |

## 4. 代码接点

- `internal/config/config.go`、`config.example.yaml`：`sandbox.enabled=true` 保留；`on_failure` 仍告警忽略；默认 `false`。
- `internal/store/store.go`：`SandboxLeaseRow` / `SandboxLeaseRepo`。
- `internal/store/sqlite/db.go`、`leases.go`：`sandbox_leases` 表（冻结 schema + 3 索引）与 `meta.sandbox_lease_revision`；`SaveSandboxLeases` 单事务替换整份计划+revision，失败整体回滚。
- `internal/sandbox/lease_persist.go`：`PersistentLeaseManager`（实现 `LeaseManager`；Grant/Revoke/RevokeTask/RetireAttempt/CheckLease Consume 均同步持久化，写失败回滚内存状态；TTL 整秒校验与 M5-1 `ttl_seconds` 对齐；`ContractPlan()` 转 wire `contract.LeasePlan`，revision/digest/同 revision 冲突与 M5-1/M5-2b 握手口径一致；`MarkOrphans`）。
- `internal/sandbox/lease_reconcile.go`：`ReconcileLeasesOnStartup`（活跃 Attempt 激活/根归属重建 → 孤儿租约标 orphan 并持久化推进 revision → 孤儿 Attempt 退休 → Reaper 回收 ACL/SID/秘密 holder）。
- `internal/sandbox/audit_redact.go`：doctor_check 载荷键白名单与嵌套脱敏（`checks`/`warnings`/`summary`），仍拒绝未知/敏感键、命令/stderr/env 仅摘要。
- `internal/core/sandbox_prod_wiring.go`：`SandboxWiringOptions`/`SandboxRuntime`/`AssembleSandboxRuntime`/`SandboxWiringError`、`doctorAuditAdapter`、私有目录校验、`EnsureTaskReady`、`CleanupTask`、`PlanForTask`、`ActiveSandboxAttempts`、`TaskStore.SandboxLeaseRepo`。
- `internal/core/sandbox_task_hooks.go`、`task_runner.go`：`SetSandboxPreStartGate`（run/runACP 前置）/`SetSandboxTaskCleanup`（transition 终态、Cancel live 路径、forceFailTask）；失败日志+任务事件可见。
- `cmd/pieqi/sandbox_wiring.go`、`main.go`：监听/隧道配置注入 doctor；`enabled=true` 启动前装配/attach/关停 Close；`enabled=false` 不调用。

## 5. 测试与结果（2026-12-16，本 worktree，临时目录/临时 `PIEQI_HOME`）

新增/修改测试：

- `internal/sandbox/lease_persist_test.go`：SQLite 风格 fake repo 持久化/重载、revision 单调、TTL 整秒、契约计划与 M5-1 digest/revision 握手、写失败回滚、撤销持久化；启动对账保留活跃/回收孤儿 ACL 与租约、AttemptRegistry 活跃/退休、重启幂等、ctx 取消 fail-closed。
- `internal/core/sandbox_prod_wiring_test.go`：`enabled=false` 无副作用；doctor 探针失败（含缺 srt-win 后端）拒绝启动且不残留锁；缺 provider/ACL 后端 fail-closed；审计路径非法/打开失败；成功装配创建/注入/关闭 AuditStore、单写者锁、doctor_check 入库；装配级 G3-A 写失败 fail-closed；原始审计文件无敏感明文；临时 SQLite `sandbox_leases` 启动对账与重开持久化；取消/失败/完成回收租约/ACL/Attempt；回收失败事件可见且脱敏；任务前 doctor 重验失败 fail-closed。
- `cmd/pieqi/sandbox_wiring_test.go`：监听/鉴权注入 doctor PortConfig；`enabled=false` 无副作用；生产缺 SID 时 `sandbox_acl_backend_unavailable` 拒绝启动。
- `internal/config/sandbox_test.go`：`enabled=true` 保留、on_failure 仍忽略。

命令与原始输出：

```text
$ go test ./internal/config -count=1
ok  	pieqi/internal/config	2.965s

$ go test ./internal/store/sqlite -count=1
ok  	pieqi/internal/store/sqlite	2.872s

$ go test ./internal/sandbox -count=1
ok  	pieqi/internal/sandbox	15.086s

$ go test ./internal/core ./internal/sandbox ./internal/api ./cmd/pieqi -run 'TestSandboxWiring_|TestPersistentLeaseManager|TestSandboxInitGate|TestM42_|TestM212a_|TestM31_|TestSandboxDoctorPortConfig|TestAssembleSandboxRuntimeForServer' -count=1
ok  	pieqi/internal/core	4.986s
ok  	pieqi/internal/sandbox	0.467s
ok  	pieqi/internal/api	0.991s
ok  	pieqi/cmd/pieqi	0.450s
```

说明：`cmd/pieqi` 测试因 `web/embed.go` 的 `//go:embed all:dist` 需要占位，验证期间临时生成 `web/dist/index.html`，结束前已删除（`web/dist` 不存在）；未构建/覆盖运行二进制。`cmd/pieqi` 既有 `TestResolveStagingDir_*` 在本次基线即失败（`staging_test.go` 仍按旧 `resolveStagingDir(configPath)` 签名断言，与本次改动无关，未修改）。

## 6. 未决 / 限制

- **真实 srt-win / sandboxd daemon / 安装器未接线**：生产装配默认探针为 `doctor.RealWindowsProbes`（7 项），但标准 Required 还含 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`，当前真实适配器未合成这些项，故真实环境启动会被 doctor fail-closed 拒绝——这是有意 fail-closed，不伪造探针；需 M5-3 安装/服务/控制面接线与 G3-B1 证据策略后复跑。
- **生产 ACL 身份来源**：`productionSandboxACLBackend` 目前要求 `PIEQI_SANDBOX_USER_SID`（路径可用 `PIEQI_SANDBOX_SRTWIN_PATH` 覆盖），缺失即 `sandbox_acl_backend_unavailable`；真实安装/身份解析/升级回滚/repair 留 M5-3。
- **真实任务 LeasePlan 物化**：`PersistentLeaseManager` 已持久化与对账，但当前没有生产策略路径为新建沙箱任务自动生成/物化 LeasePlan；`PlanForTask` 在无租约时 fail-closed（`sandbox_lease_missing`）。测试通过注入 provider/直接 Grant 覆盖装配接线，不宣称 M5-6 真机演练通过。
- **部分生产路径仍用可注入/fake**：测试注入 fake doctor 探针、`FakeACLBackend`、临时 SQLite/fake lease repo 与测试 helper 进程；真实 srt-win、MCP、机器级命令、安装器、后台服务均未执行。
- **AuditStore 异步丢弃/健康**：G3-A 同步写失败 fail-closed 已接线；G3-B2/异步队列丢弃计数通过 `AuditHealth()` 暴露，尚未接管理面健康 API/定时保留清理任务（沿用 M2-12 未决）。
- **M5-4 缓存/真实探针接线**：启动与任务前均强制活探（`EnsureFreshForStartup`），未启用 TTL 文件缓存；`doctor` 控制面 `SelfTest` 仍未接 `doctor`。
- **非不可篡改审计**：沿用 M2-12 口径，应用层 append-only，不宣称防篡改/合规不可抵赖。

## 7. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-prod-wiring`（分支 `prod-wiring`）并本地 commit；未 `git push`、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死运行中 pieqi、未调 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`（测试全部 `t.TempDir()`/临时 `PIEQI_HOME`）、未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令/真实审计策略变更；未构建/覆盖运行二进制；未安装/启动/停止后台服务。
- `sandbox.enabled` 默认仍 `false`，非沙箱行为不变；`web/dist` 占位已删除；无 `.tmp-prod-wiring` 残留。
