# ADR-0028: 沙箱共享项目根（project_root 布局多任务共用同一项目根）

- 状态：**Accepted（2026-12-25）**
- 承接：[ADR-0026](0026-task-sandbox-and-workspace-isolation.md)（任务沙箱与工作区隔离）、[ADR-0027](0027-sandbox-mvp-transport-and-boundary.md)（MVP 边界与遗留）
- 相关：`internal/sandbox/attempt_binding.go`、`internal/sandbox/lease_plan.go`、`internal/sandbox/forbidden.go`、`internal/sandbox/lease*.go`、`internal/store/sqlite`（`sandbox_leases.shared`）

## 背景

`project_root` 布局的沙箱任务（Bot 单任务/多条 IM 消息、单任务直接在工作区根执行）没有独立
worktree，`WorktreePath == ProjectPath`，每次执行都在同一个项目根上物化写租约。`AttemptRegistry`
原先对所有跨 Attempt 根相交一律 `cross_attempt_root` 拒绝（含已退休/已完成 idle 的 Attempt），
导致同一项目根上**第二条单任务必然失败**（`sandbox_lease_materialize_failed ... cross_attempt_root`）。
`Attempt` 是需求 node 多次请求的重试概念，但两个彼此独立的单任务（不同 `LogicalTaskID`）同样
需要能先后/共用同一项目根。

## 决策

1. **`LeaseGrant.Shared`**：`PlanLeaseForTask` 对 `project_root` 布局中等于项目根（`ProjectPath`，
   空则 `WorktreePath`）的写根（write/delete/move）标 `Shared=true`；`worktree` 布局根与私有状态根
   不标。`sandbox_leases` 表新增 `shared` 列（旧库 `ALTER TABLE ... ADD COLUMN` 幂等补列），
   持久化/重载/启动对账保留该标记。
2. **根归属（`AttemptRegistry`）**：新增 `ClaimSharedRoot`。两个 `shared` claim 指向**同一 canonical
   路径**时允许不同 Attempt 共同持有；`ClaimRoot`（独占）与 shared 同路径、以及任何包含/父子/别名/
   硬链接身份相交仍 `cross_attempt_root` 拒绝。`CheckRoot` 对本身份持有 shared 根的目标放行。
   全部租约调用点经 `claimGrantRoot` 按 `LeaseGrant.Shared` 分派。
3. **包含策略（`ContainmentPolicy`）**：双方 `Shared` 且 canonical 同路径时允许共存（不再
   `lease_intersection`），其余相交仍拒绝。
4. **ACL/清理**：沿用既有 `(principal, path)` 引用计数（`internal/sandbox/acl.go`）——共享根的
   多个 per-Attempt principal 各自 `GrantWrite`/`RevokeWrite`，只有最后一个 principal 释放才
   `acl forget`，先结束的任务不会清掉后一个任务的 ACE。
5. **并发**：同仓单会话锁（`RepoSessionLockSet`，终态即释放）继续保证同一仓库同一时刻只有一个
   沙箱会话在跑，共享根只解决「先后/不同任务共用同一项目根」，不放开同仓并发执行。

## 后果与限制

- **隔离口径变化**：同项目根（`project_root` 布局）的任务之间不再互相隔离（G4「A 不能改 B 工作区」
  对同根不成立）；跨项目、以及 worktree 布局的独占根隔离不变。靠同仓单会话锁串行化执行。
- `Attempt+1`（同 `LogicalTaskID`）在共享项目根上同样可物化（新身份/新租约/新 principal，不继承旧
  Attempt 的租约与 ACL）；worktree 布局的 Attempt+1 旧根复用仍 `cross_attempt_root` 拒绝。
- 共享根与其他非同一路径的根相交（如项目根内的 `.worktrees/<id>`）仍拒绝，保持 fail-closed。
