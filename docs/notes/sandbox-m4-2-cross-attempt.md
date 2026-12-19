# 沙箱 v5 M4-2 跨 Attempt 不继承 + 租约/凭据/事件绑定 + 跨 Attempt 根拒绝探针

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 分支：`m4-2`（独立 worktree `D:\code\go\pieqi-v5-m4-2`，基线 `8deb9ea`）
- 范围：在 M4-1 字段/创建路径之上补齐跨 Attempt 不继承的强制绑定与负探针：
  - 新增 `internal/sandbox/attempt_binding.go`：`AttemptIdentity(LogicalTaskID, TaskID, Attempt)` + `AttemptRegistry`（活跃/退休 Attempt 与根归属）；
  - 租约/ACL 物化/任务文件系统/fs-helper/FilesystemService 接入 Attempt 身份与根校验；旧 Attempt 的 lease/leaseID/ACL/秘密 holder/hook token/scoped session 不可被新 Attempt 复用；
  - 跨 Attempt 根拒绝：旧根/子路径/祖先包含/别名（junction 双路径）/Attempt 前缀混淆均拒绝；
  - 测试：`internal/sandbox/m4_2_cross_attempt_test.go`、`internal/core/m4_2_cross_attempt_test.go`、`internal/api/m4_2_cross_attempt_test.go`。
- 不做：生产 `sandbox_leases` SQLite 持久化物化与重启对账（仍 M5-6）、真实 srt-win/机器级根拒绝探针（M4 出口真机门/M5）、M4-3 降级确认 UI/`FailureClass` 行为；`sandbox.enabled` 默认仍 `false`，非沙箱路径行为不变。

## 1. 契约与绑定点清单

执行身份 = `(LogicalTaskID, TaskID, Attempt)`；`TaskID` 每 Attempt 唯一；同一 `LogicalTaskID` 同时最多一个活跃 Attempt；Attempt+1 激活时旧 Attempt 进入 retired（不可再激活/校验通过）。

| 绑定对象 | 代码落点 | 绑定/校验内容 |
|---|---|---|
| `AttemptIdentity` / `AttemptRegistry` | `internal/sandbox/attempt_binding.go` | `Normalize`（Attempt<=0→1，LogicalTaskID 缺省回退 TaskID）；`Activate` 单调接替旧 Attempt；`CheckActive` 拒绝退休/伪造/同 Attempt 异 TaskID/跨 LogicalTaskID 复用；`Retire`/`RetireByTask`；`ClaimRoot`/`CheckRoot`/`RootOwner` 按 Resolve 后 canonical 路径 + `FileIdentity` 判定包含/别名/硬链接同身份 |
| `LeaseGrant`/`LeaseCheckRequest`/`LeasePlan` | `lease.go`、`lease_sandbox.go` | `LeaseGrant` 已含 `LogicalTaskID/TaskID/Attempt/Principal`；`MemoryLeaseManager` 可选挂 `AttemptRegistry`（`NewMemoryLeaseManagerWithAttempts`/`SetAttemptRegistry`）：`Grant` 校验活跃 Attempt + `ClaimRoot`（跨 Attempt 根拒绝）；`CheckLease` 先校验活跃身份（退休/伪造旧身份返回 `OutOfLease` reason=`attempt_inactive`/`attempt_mismatch`）；`RevokeTask`/`RetireAttempt` 退休身份 |
| ACL 物化 / 秘密 deny / Reaper | `lease_apply.go`、`secret.go`、`reaper.go` | `LeaseApplyService` 取服务字段或 Manager 的 `AttemptRegistry`：`GrantWithSecrets`/`ApplyPlan*` 校验活跃身份 + 根归属；`RevokeTask` 回收 ACL/秘密 holder 并 `RevokePrincipal`（清残余 SID 登记）后 `RetireByTask`；新增 `RetireAttempt(id)`；`Reaper.Attempts` 在 `Reap` 中退休身份；秘密 holder 仍按 `task:<TaskID>:<Attempt>` 精确释放 |
| `TaskFilesystem` | `task_fs.go` | `TaskFilesystemOptions.Attempts` 可选；`requestFor` 先 `CheckActive`，租约匹配严格校验 `TaskID/Attempt` 与 `LogicalTaskID`（显式 LogicalTaskID 不能借缺省绕过），命中 grant 后 `ClaimRoot`+`CheckRoot`；`Rename` 目标同样校验；失败均在调用服务前 fail-closed `out_of_lease` |
| `FilesystemService` | `fs_service.go` | `NewFilesystemServiceWithAttempts(reg)`；带身份字段的请求强制 Attempt 绑定（缺省 Attempt 按 1，不能借省略绕过；显式 LogicalTaskID 缺省不匹配拒绝）；服务级注册表要求请求携带完整 `(LogicalTaskID, TaskID, Attempt)`，`prepareWriteContext` 做 `CheckActive`+`ClaimRoot`，`resolveTargetWithinLease` 做 `CheckRoot`；旧/伪造/跨根均 `out_of_lease` |
| `fs-helper` 协议/服务端 | `fshelper_protocol.go`、`fshelper_service.go`、`fshelper_server.go` | 请求已透传 `LogicalTaskID/TaskID/Attempt`（`fsHelperRequestFor`）；`FsHelperServer.Attempts`/`NewFsHelperServerWithAttempts` 注入注册表后复用同一套身份/根校验；协议严格 JSON 仍拒绝未知字段 |
| hook token / pending | `internal/core/hook.go`、`internal/api/task_attempts.go` | token 绑定 `(TaskID, Attempt)`；新增 `RevokeHookTokensForAttempt`、`AbandonAttempt`、`RetireAttempt`；API 创建 Attempt+1 成功后对旧 Attempt `RetireAttempt`（回收 token/pending，新 Attempt 不复用旧 token） |
| OutOfLease scoped session | `internal/core/agent_perm.go` | `scopedSessionEntry` 绑定 `(LogicalTaskID, TaskID, Attempt)` + 精确 scope + TTL；`scopedSessionCovers` 同时比对三者；新增 `ClearScopedSessions`；非沙箱语义不变 |
| 事件 / 审计 | `internal/model/task.go`、`internal/core/sandbox_events.go`、`internal/sandbox/audit.go` | `TaskEvent` 带 `logical_task_id/attempt`（Store 统一补齐）；权限审计记录含 `LogicalTaskID/TaskID/Attempt/Principal`；M4-2 测试断言新 Attempt 事件/审计归属 Attempt=2、旧事件保留 Attempt=1 |
| 受限令牌 / 临时凭据 | `internal/sandbox/fshelper_token.go`、`secret.go`、`hook.go` | `RestrictedAttemptToken` 绑 `(TaskID, Attempt)`/principal；秘密 holder `task:<TaskID>:<Attempt>`；旧 Attempt 清理后其 token/lease/审批 scope/ACL/秘密 holder 均不可用 |

## 2. 不继承清单（Attempt+1 创建时）

仅按 M4-1 复制：`RequirementID/NodeID/Role/Skills/CoversAC/Verify/DependsOn`、`Prompt/Title/Agent/Model/Mode/Modes/Source` 与 IM origin、`SandboxMode`（可覆盖）、`AttemptBaseRef`、Node 依赖/AC/规划上下文。

不继承（强制不复制 + 负探针覆盖）：
- 新 `TaskID`、新 `ClaudeSessionID`/`ACPSessionID`；非直接路径项目 `WorktreePath` 留空（由 Start 新建）；
- 不复制 `Events`、`Output`、`Error`、`CurrentDecision`、`Interventions`、`Baseline`、`DiffStat`、`ArtifactCheck`、`Usage`、`FailureClass`；
- 租约/leaseID/ACL principal/秘密 deny holder/临时受限令牌/hook token/审批 scoped session 全部不继承；旧 Attempt 保持 `failed`，只写 `SupersededByTaskID/SupersededAt` 与一条旧身份事件。

## 3. 负探针矩阵

| # | 探针 | 预期 | 测试 |
|---|---|---|---|
| 1 | Attempt2 激活后旧身份 `CheckActive`/重激活/伪造旧 Attempt 号 | 拒绝 `attempt_inactive`/`attempt_mismatch`；同 Logical+Attempt 异 TaskID 拒绝 | `TestM42_AttemptRegistryCrossAttemptIdentityAndRoots` |
| 2 | Attempt2 使用旧 Attempt 根 / 旧根子路径 / 包含旧根的父目录 | `cross_attempt_root` 拒绝 | 同上 |
| 3 | 前缀相似兄弟目录（`work1` vs `work10`） | 不误判（允许） | 同上 |
| 4 | junction 别名指向旧根（未授权/显式授权） | 未授权 `unauthorized_reparse_point`；授权后解析真实目标命中旧根 `cross_attempt_root` | 同上 |
| 5 | 旧 Attempt lease 查询（伪造旧 TaskID/Attempt） | `OutOfLease` reason=`attempt_inactive`（即使旧 lease 尚在 manager） | `TestM42_LeaseApplyCrossAttemptNoInheritAndCleanup` |
| 6 | 新 Attempt 查询旧 lease 资源 | `OutOfLease`（不命中） | 同上 |
| 7 | 新 Attempt 复用旧 leaseID Grant / 新身份 grant 指向旧根 | 分别 `ErrLeaseConflict`/`cross_attempt_root` 拒绝，ACL 不物化 | 同上 |
| 8 | 旧 Attempt 回收（`RevokeTask`/`ReapAttempt`） | lease/ACL/SID 登记/秘密 holder 全清理；旧身份不可复活；旧 lease 不可用 | 同上 |
| 9 | Attempt2 自身根授权/查询/真实同句柄写入 | 成功（正例，principal `attempt:<newTask>:2`） | 同上 + `TestM42_FilesystemServiceAndHelperCrossAttemptRejections` |
| 10 | TaskFilesystem 伪造旧身份+旧 plan / 新身份+旧 plan / 新身份跨根 plan | 均 `out_of_lease`，服务不被调用；新身份自身 plan 成功且请求带完整身份 | `TestM42_TaskFilesystemCrossAttemptRejectsOldPlanAndRoot` |
| 11 | FilesystemService 旧身份旧 plan / 新身份旧 plan / 省略 Attempt / 跨根 plan | 均 `out_of_lease`，不落盘 | `TestM42_FilesystemServiceAndHelperCrossAttemptRejections` |
| 12 | FsHelperServer 旧身份旧 plan / 新身份旧 plan / 跨根 plan | 结构化 `out_of_lease`，不落盘；正例成功 | 同上 |
| 13 | fs-helper 协议/客户端身份透传 | `LogicalTaskID/TaskID/Attempt` 往返一致 | 同上 + `TestM42_FsHelperStreamRoundTripIdentity` |
| 14 | Attempt+1 不继承运行态 / 旧 hook token 失效 / 新 token 独立 / 事件审计绑定 | 全部符合；旧 token `ErrHookTokenInvalid`；事件/审计 `(lt,2)` | `TestM42_CreateNextAttempt_NoRuntimeInheritanceAndOldCredentialRetired` |
| 15 | scoped session 跨 LogicalTaskID/跨 Attempt/显式清空 | 不再自动放行（弹卡） | `TestM42_ScopedSessionBoundToLogicalTaskIDAndAttempt` |
| 16 | API 创建 Attempt+1 后旧 hook token | 旧 token 失效且不能创建 pending；新 token 绑新 `(TaskID,2)` | `TestM42_API_CreateAttemptRetiresOldHookToken` |
| 17 | 非沙箱回归 | `sandbox.enabled=false` 默认不变；既有 sandbox/core/api 测试通过 | 下方命令结果 |

## 4. 测试结果（2026-12-16，本机 Windows，仅临时目录/临时 PIEQI_HOME）

```text
go test ./internal/sandbox ./internal/model -count=1
ok   pieqi/internal/sandbox  15.827s
ok   pieqi/internal/model    1.707s

go test ./internal/core -run 'TestM42_|TestCreateNextAttempt|TestAttemptIdentity|TestProjectForTaskUsesAttemptBaseRefCommit|TestM31_OutOfLeaseScopedSessionSemantics|TestHookService|TestG6_' -count=1
ok   pieqi/internal/core  6.034s

go test ./internal/api -run 'TestM42_|TestAPI_CreateAttempt' -count=1
ok   pieqi/internal/api  3.303s

go test ./internal/api -count=1
ok   pieqi/internal/api  29.202s
```

未运行：全量 `web/e2e`、`:3000`、真实 srt-win/MCP/机器级命令、`cmd/pieqi` 构建；未写真实 `~/.pieqi`。

## 5. 未决 / 不宣称关闭

- **生产 `sandbox_leases` 持久化物化/重启对账仍 M5-6**：本票的 `AttemptRegistry` 为进程内注册表，`MemoryLeaseManager`/`LeaseApplyService` 的绑定与根归属校验已就绪，但 SQLite `sandbox_leases` 落库、重启后 `Reconcile` 与真实 sandboxd 租约下发/物化接线未在本票实现；不得把本票记为「M4-2 生产持久化关闭」。
- **真实 srt-win 跨 Attempt 根拒绝真机探针未执行**：本票负探针为真实临时文件系统 + 同句柄 FilesystemService + FakeACLBackend/真实 `FilesystemService`；OS ACL/受限令牌层的跨 Attempt 根拒绝真机探针仍需在 M4 出口/M5 串行真机门执行（受红线约束，本票不执行真实 srt-win）。
- **fs-helper 子进程部署接线**：`FsHelperServer`/协议已支持 AttemptRegistry 与身份校验，但生产 provider 启动 helper 时把注册表/期望身份注入子进程的部署接线仍随 M3-4/M5 落地；子进程内注册表为进程内状态，重启/跨进程对账依赖后续持久化/对账设计。
- **M4-3**：降级确认 UI、无沙箱徽标、`sandbox_mode_at_start`/`FailureClass` 行为未在本票实现。
- **既有口径**：deny-read 仍是 SID 级共享 + 显式 deny 的纵深项，不是任务级秘密隔离；`tool_best_effort` 不伪装权威 OS 事件；不宣称 G3-B 结构化网络拒绝事件。

## 6. 红线声明

仅修改独立 worktree `D:\code\go\pieqi-v5-m4-2`（分支 `m4-2`），未改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`、未 `git push`；未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未写真实 `~/.pieqi`；未绑定 3000、未跑 e2e、未执行真实 srt-win/MCP/机器级命令、未构建 `cmd/pieqi`；未创建临时目录 `.tmp-m4-2`（如创建会在结束前删除）。
