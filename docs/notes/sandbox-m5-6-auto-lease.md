# 沙箱 v5 M5-6：生产自动 LeasePlan 生成与物化接线（auto-lease）

- 状态：已实现（仅本地分支 `auto-lease` 提交，不 push、不打 tag）。
- 分支/基线：`auto-lease`，从 `5e17737`（`sandbox-v5`）创建；工作位置仅 worktree `D:/code/go/pieqi-v5-auto-lease`。
- 依据：`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m4-1-attempt.md`、`docs/notes/sandbox-m4-2-cross-attempt.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`。
- 范围：补齐 `prod-wiring` 明确留白的「新建沙箱任务 / 新 Attempt 启动前自动生成并物化 LeasePlan」——生成策略、严格物化顺序（secret deny → allow ACL/lease → provider/fs-helper/agent）、fail-closed 失败矩阵、`sandbox_leases` 持久化与 revision/digest 对齐、终态回收与 Attempt+1 新租约；全部可用 fake/测试 provider + 临时目录真实 `FilesystemService`（同句柄）验证，不跑真实 srt-win/daemon/安装器。
- 不做：不实现真实 sandboxd 命名管道/安装器/真实 srt-win 物化（M5-3）、不跑 M5-6 真机演练、不改非沙箱行为、不启用 `sandbox.enabled`（默认仍 `false`）。

## 1. 自动生成规则（`sandbox.PlanLeaseForTask`）

新增 `internal/sandbox/lease_plan.go`：

- **输入**：`task`（必须 `IsSandbox()`、非空 `ID`、`EffectiveAttempt`/`EffectiveLogicalTaskID`）+ `LeasePlanPolicy`：
  - `WriteRoots` 可选；缺省取 `task.WorktreePath`（单根）。写入根必须是目录（不存在允许规划、存在但非目录拒绝）；重复根去重。
  - `SecretDenies` **必填**（显式 `DenySpec` 列表回调；nil = `sandbox_secret_policy_missing` fail-closed，回调错误 = `sandbox_secret_policy_failed`）。
  - `ResolveOptions`、`TTL`（整秒；M5-1 wire `ttl_seconds`）、`MaxUses`、`PolicyVersion`（默认 `v5`）。
- **规划预检**：先用 `SecretPolicy.ResolveTargets()` 做规格合法性 + 给定路径/真实目标双登记 + 硬链接 fail-closed 预检（多硬链接/目录子树内含硬链接/枚举失败返回结构化 `HardLinkError`，不触碰任何 ACL/manager 状态、不推进 revision）。
- **生成租约**：每个写入根生成 `write` / `delete` / `move` 三条 `LeaseGrant`：
  - `LogicalTaskID` / `TaskID` / `Attempt` / `Principal=attempt:<TaskID>:<Attempt>` 绑定执行身份；
  - `Resource{Kind:"path", Value:<绝对写入根>}`；
  - `LeaseID=lease:<TaskID>:<Attempt>:<op>:<root>`（确定性；Attempt+1 新 `TaskID` 产生全新 leaseID，不复用旧租约）；
  - `AttemptBaseRef` 仍由既有 `projectForTask` 决定 worktree 起点（Attempt+1 的 base commit），租约只绑定新 Attempt 的新 worktree 根与身份，不继承旧 Attempt 的 lease/根。
- **revision**：生成结果的 `Revision=1` 仅作占位；真实 revision 由 `LeaseManager` 在原子物化（`GrantPlan`）时分配，随后通过 `ContractPlan`/`contract.PlanDigest` 与 M5-1/M5-2b 握手口径对齐。

## 2. 物化顺序与原子性

新增 `sandbox.LeaseApplyService.MaterializePlanWithSecrets`（`internal/sandbox/lease_apply.go`）与 `PlanGranter.GrantPlan`（`MemoryLeaseManager` / `PersistentLeaseManager`）：

1. **校验/规范化**全部 grant（重复 leaseID、活跃 Attempt 身份、根归属、策略/既有 secret deny 冲突）——失败不触碰后端/manager。
2. **先显式 secret deny**：`SecretDenyManager.AddHolder` 按 holder（`task:<TaskID>:<Attempt>`）物化 `deny-read`/`deny-write`（目录 `(OI)(CI)`；引用计数 0→1；失败回滚 backend deny 调用、不增 secret revision）。硬链接 fail-closed 在规划/登记阶段拦截。
3. **再 allow ACL**：对每个 grant 调用 `ACLBackend.GrantRead/GrantWrite`；失败按逆序回滚本次已物化 ACL 并移除本次新增 secret holder。
4. **原子租约持久化**：`GrantPlan` 一次性校验全部 grant（冲突/重复/Attempt/根），在**单个 revision** 内生效；`PersistentLeaseManager` 通过 `SaveSandboxLeases` 单事务落 `sandbox_leases`，写失败恢复内存快照（revision/repo 不变）。`GrantPlan` 失败时回滚第 3 步 ACL 与第 2 步 secret holder。
5. **校验 applied revision**（`Manager.ValidateApplied(rev)`），成功后才更新 service `applied`/materialized 表。

因此失败时：不启动 agent、不弹审批卡、不写 hook settings、不裸写、不推进 revision、不留部分 ACL/secret/lease 状态（manager 在持久化前失败 revision 不变；持久化失败回滚内存与 repo）。

启动路径接线（`internal/core/task_runner.go`）：

- `run` / `runACP` 早期仍先做 doctor 重验 + Attempt 激活 + provider 配置检查（`EnsureTaskReady`，缺 provider/policy 立即 fail-closed，不创建 worktree/不写文件）。
- `ensureTaskWorktree` + Git 卫生检查通过后，先调用 `runSandboxLeaseMaterialize`（`SandboxRuntime.MaterializeTaskLease`），**再**调用 `sandboxInitGate` 解析/启动 fs-helper provider（`SandboxFSProvider` 在物化后才 `TaskFilesystemFor` 启动 helper），**再** W2 快照/hook settings/agent 启动。
- 已有 `(TaskID, Attempt)` 活跃租约时不重新生成，仅幂等重放 secret deny + allow ACL 并校验 revision（重复启动/同 Attempt 续跑安全）。
- `SandboxRuntime.EnsureTaskReady` 在任务已有 worktree 时也会立即物化（覆盖直接调用装配层/既有测试入口）；worktree 为空的新任务由 post-worktree 钩子物化。
- `sandboxProviderConfiguredGate` 只检查 provider 已注入（不启动 helper）；`SandboxFSProvider.ValidateConfigured` 在物化前校验 helper 可执行文件/PlanFor/未关闭（缺 helper 不生成 lease、不推进 revision）。
- `sandbox.enabled=false`：`AssembleSandboxRuntime` 仍立即返回 `(nil,nil)`，不建目录/DB/探针/Reaper，不注入任何钩子；非沙箱任务所有新钩子 no-op（`MaterializeTaskLease` 直接返回 nil）。

## 3. 失败矩阵

| 场景 | 错误码/行为 | 结果 |
|---|---|---|
| `sandbox.enabled=false` | 不装配、不注入钩子 | 非沙箱行为不变 |
| 缺 ACL backend | `sandbox_acl_backend_unavailable`（装配或物化前） | 拒绝，无 lease/ACL/secret |
| 缺 provider / helper 可执行文件/PlanFor | `sandbox_provider_unavailable`（装配或物化前 `ValidateConfigured`） | 不生成 lease、不推进 revision、无 agent/卡/写 |
| 缺显式 secret deny 策略（`SecretDenyPolicy=nil`） | `sandbox_secret_policy_missing` | 任务 failed（`sandbox_init_failed`），不生成 lease/ACL/secret |
| secret policy 回调错误 | `sandbox_secret_policy_failed` | 同上，不推进 revision |
| 秘密 deny 规格非法/路径非法 | `sandbox_lease_plan_failed`（保留 `invalid_path` 等内层原因码） | 不物化 ACL/secret/lease |
| 秘密路径多硬链接/枚举失败 | 规划阶段 `HardLinkError`（`secret_hardlink_detected` 等） | 不触碰 backend/manager、不推进 revision |
| secret deny backend apply 失败 | `sandbox_lease_materialize_failed`（内层 `acl_apply_failed`） | 回滚 deny、不物化 allow、不推进 revision |
| allow ACL apply 失败 | `sandbox_lease_materialize_failed` | 回滚 allow ACL + 新增 secret holder，不推进 revision |
| `sandbox_leases` 持久化失败 | `lease_store_persist_failed`（外层 `sandbox_lease_materialize_failed`） | 回滚 ACL/secret，内存快照恢复，repo/revision 不变 |
| 任务写入根为空/非目录 | `lease_plan_scope_missing` / `lease_plan_scope_invalid` | 任务 failed fail-closed |
| 权限/路径/秘密 deny 错误文本 | `SandboxWiringError.Error()` 经 `RedactAuditString` 脱敏；runner 任务 Error/事件经 `SanitizeAuditTextForLog` | 任务 Error/事件/日志无 token 明文 |
| 任务终态回收失败 | `sandbox_cleanup_failed` | 错误日志 + 任务事件「沙箱回收失败」（脱敏），不静默吞 |
| Attempt+1 | 新 TaskID/Attempt/新 worktree/新 lease/新 secret holder；旧 Attempt 租约 revoked/ACL 回收/身份 retired/旧根跨 Attempt 拒绝 | 不继承旧 lease/根（复用 M4-2） |

## 4. 持久化 / revision / digest / 回收

- `PersistentLeaseManager.GrantPlan`：全部 grant 校验后单 revision 写入 `sandbox_leases`（`SaveSandboxLeases` 单事务替换整份计划 + `meta.sandbox_lease_revision`）；行含 task/logical/attempt/principal/resource/operation/policy/ttl_seconds/max_uses/state/backend/contract_version。
- `ContractPlan()` 在物化后可直接校验（`contract.ValidateLeasePlan`）并计算 `contract.PlanDigest`；重开 `PersistentLeaseManager` 后 revision/plan/digest 保持一致；同一计划重复物化幂等不推进 revision。
- 终态（completed/failed/cancelled，含 `Cancel`/`forceFailTask` 路径）：既有 `CleanupTask` 关闭该任务 helper、`LeaseApplyService.RevokeTask` 撤销租约并回收 ACL/secret holder/Attempt 身份，`Reaper.ReapAttempt` 幂等补漏，`AttemptRegistry.RetireByTask` 退休身份；`sandbox_leases` 行持久化为 `revoked`。
- 重启对账保持既有 `ReconcileLeasesOnStartup`/`Reaper.Reconcile`：活跃 Attempt（`running`/`waiting_input`）租约/ACL/根保留，孤儿租约标 `orphan` 并持久化推进 revision，孤儿 ACL/SID/secret holder 回收且不误伤非 `attempt:*` 主体。
- 与 `prod-wiring` 装配关系：`AssembleSandboxRuntime` 增加可选 `SecretDenyPolicy` / `LeaseWriteRoots` / `LeaseTTL` / `LeaseMaxUses`；`AttachTaskRunner` 除 doctor 门/清理钩子外注入 `SetSandboxLeaseMaterialize(rt.MaterializeTaskLease)`；`buildDefaultProvider` 透传 `Attempts`、`BaseDir` 与 worktree `.git` `ForbiddenSet`；`PlanForTask` 不变（无租约仍 `sandbox_lease_missing`）。

## 5. 测试与结果

新增测试：

- `internal/sandbox/lease_plan_test.go`：生成规则/校验（非沙箱、缺 task/scope/secret policy/负 TTL、多根去重）、秘密 deny 预检与硬链接 fail-closed、`MaterializePlanWithSecrets` deny→allow 顺序/幂等/失败回滚（deny 失败、allow 失败、持久化失败均不推进 revision、无残留 ACL/secret）、`PersistentLeaseManager.GrantPlan` 持久化/重开/digest/幂等/写失败回滚。
- `internal/core/sandbox_auto_lease_test.go`：启动自动生成并持久化 revision/digest/ContractPlan 握手 + 调用序列 deny 先于 allow + 真实 helper/同句柄写入（租约内成功/租约外拒绝）；缺 provider/helper/backend/secret policy fail-closed（无 agent/卡/hook settings/lease/ACL/secret）；backend 错误 token 脱敏与非法 deny 路径传播；cancel/fail/complete 回收 lease/ACL/secret/attempt；Attempt+1 新 lease/新根/旧租约拒绝/跨 Attempt 根拒绝；runACP 启动路径物化先于 agent Open（fake agent 收到 helper-backed SandboxFS）与取消回收；非沙箱不变；重启对账保留活跃、回收孤儿。
- `internal/core/sandbox_prod_wiring_test.go`：`baseWiringOpts` 注入空 `SecretDenyPolicy`（既有测试兼容）。

命令与原始输出（2026-12-16，本 worktree，临时目录/临时 `PIEQI_HOME`）：

```text
$ go test ./internal/sandbox -run 'TestPlanLeaseForTask|TestLeaseApply_MaterializePlan|TestPersistentLeaseManager_GrantPlan' -count=1 -v
ok  	pieqi/internal/sandbox	0.551s

$ go test ./internal/sandbox -count=1
ok  	pieqi/internal/sandbox	14.853s

$ go test ./internal/core -run 'TestSandboxAutoLease_' -count=1 -v
ok  	pieqi/internal/core	3.542s

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	159.623s

$ go test ./internal/core -run 'TestSandboxAutoLease_|TestSandboxWiring_|TestPersistentLeaseManager|TestSandboxInitGate|TestM42_|TestM43_|TestSandboxRunACP_|TestSandboxFSProvider_|TestWriteHookSettingsViaFS|TestTaskRunner_InjectHookSettings_Sandbox|TestAttemptIdentity|TestCreateNextAttempt' -count=1
ok  	pieqi/internal/core	12.666s

$ go test ./internal/api -run 'TestAPI_.*(Sandbox|Attempt|Task)|TestAPI_CreateAttempt' -count=1
ok  	pieqi/internal/api	7.056s

$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer_|TestSandboxDoctorPortConfig|TestSandbox|TestFSHelper' -count=1
ok  	pieqi/cmd/pieqi	0.585s
```

说明：`cmd/pieqi` 测试因 `web/embed.go` 的 `//go:embed all:dist` 需要占位，验证期间临时生成 `web/dist/index.html`，结束前已删除（`web/dist` 不存在）；`cmd/pieqi` 既有 `TestResolveStagingDir_*` 在本次基线即失败（`staging_test.go` 仍按旧 `resolveStagingDir(configPath)` 签名断言，与本次改动无关，未修改）。未构建/覆盖运行二进制。

## 6. 未决 / 限制

- **真实 srt-win / sandboxd daemon / 安装器未接线**：仍按 M5-3/M5-6 真机门；本票只做可注入 fake/测试 provider + 临时目录真实 `FilesystemService`（同句柄）与 fake ACL backend 验证，不宣称 M5-6 真机演练通过。
- **生产提供方接线点**：真实 ACL backend 仍由 `cmd/pieqi` 按 `PIEQI_SANDBOX_USER_SID`/`PIEQI_SANDBOX_SRTWIN_PATH` 注入（缺 SID fail-closed）；真实 fs-helper provider 由启动装配 `HelperExe/HelperArgs/HostEnv` 构造；**显式 secret deny 策略来源**（宿主秘密/配置/凭据文件路径清单，见 `docs/notes/sandbox-host-credential-design.md`）尚未在 `cmd/pieqi` 生产配置接线——当前生产装配不传 `SecretDenyPolicy`，沙箱任务启动会 fail-closed `sandbox_secret_policy_missing`，待配置/策略票补齐后再启用。
- **LeasePlan 策略来源细化**：当前写入范围默认仅 `WorktreePath`（write/delete/move），未按任务角色/需求/工具类型细分额外资源（命令/网络/工具租约）；`LeaseWriteRoots`/`LeaseTTL`/`LeaseMaxUses` 已留注入点。
- **真实 backend 组合**：`SecretDenyManager`/`LeaseApplyService` 与真实 `SrtWinACLBackend` + `DenyHolderPID` 的组合仍只在 fake 后端验证；真实硬链接枚举/拒绝探针沿用 M2-11 真机证据。
- **重启对账 ACL 重放**：启动对账保留活跃租约/ACL（假定后端 ACL 持久），不在启动时为活跃任务重新执行 allow ACL 物化；同 Attempt 续跑会在 `MaterializeTaskLease` 幂等重放 secret deny/allow ACL。
- **`AuditStore` 异步丢弃/保留清理**、**doctor 真实探针缺口**沿用 `sandbox-m5-6-prod-wiring.md` 未决，未在本票扩大。

## 7. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-auto-lease`（分支 `auto-lease`）并本地 commit；未 `git push`、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死运行中 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`（测试全部 `t.TempDir()`/临时 `PIEQI_HOME`）；未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令；未构建/覆盖运行二进制；未安装/启动/停止后台服务。
- `sandbox.enabled` 默认仍 `false`，非沙箱行为不变；`web/dist` 占位已删除；无 `.tmp-auto-lease` 残留。
