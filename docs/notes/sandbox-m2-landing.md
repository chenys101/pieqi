# 沙箱 v5 M2 落地记录与风险（M2-4 / M2-6a / M2-6b）

- 基线：`384148a`（M2-7 之后）
- 范围：本批只做 M2-4 ACL 生命周期/reaper、M2-6a Git 卫生检查、M2-6b W2 best_effort 检测冻结；`sandbox.enabled` 默认仍 `false`，非沙箱路径行为不变。

## M2-4 ACL 生命周期 / 路径租约 / reaper

- 新增 `internal/sandbox/acl.go`、`lease_apply.go`、`reaper.go`、`acl_lifecycle_test.go`：
  - `ACLBackend` 接口：`Grant/RevokeRead|Write`、`Grant/RevokeDenyRead`、`ListPrincipals(prefix)`、`RevokePrincipal`。
  - `FakeACLBackend` 内存后端（调用记录/失败注入/ACL 条目查询）用于全部单测；`SrtWinACLBackend` 只写 adapter 代码（命令形状按 spike S3，revoke/list/reap 预留），**单测不调用真实 srt-win 可执行文件**，也未执行任何机器级 `srt-win install/profile grant/acl grant/exec`。
  - `LeaseApplyService`：从 M1-5 `LeasePlan` 物化授权；`Grant/Revoke/RevokeTask` 同步返回 applied revision 并与 `LeaseManager.CurrentRevision()` 对齐；plan revision 必须等于 manager 当前 revision，且 plan 内 grant 必须是 manager 活跃租约（拒绝伪造 plan 扩权）；apply 失败进入 fail-closed（不推进 applied revision、回滚已授 ACL/manager 新租约），只有后续完整成功物化才恢复。
  - 空目录根顺序约束（spike S3）：`ApplyPlanForCheckout` 先检查/创建空目录（非空/链接/非目录拒绝）→ 先授根目录写 ACE → 执行 checkout 填充 → 再授其余 grants（gitdir/refs/logs）；缺根写 grant 或 checkout 失败均 fail-closed 并回滚。
  - `Reaper`：按 `TaskID`/`Attempt` 精确解析 `attempt:<TaskID>:<Attempt>` 前缀回收 ACL/SID（同时撤销 manager 租约），重复回收幂等；前缀边界保证 `task t1 attempt 1` 不误删 `t1 attempt 10`/`t10`/非 attempt 主体；`Reconcile(ctx, active)` 接口预留供 pieqi 启动对账（只回收不在 active 集合的 `attempt:*` 孤儿）。
- 未决/后续：
  - `sandbox_leases` SQLite 持久化与重启对账接线未在本批实现（M2-4 契约层先落抽象/fake；按 M0-0 §9.1 留 M2-4 后续/M5-6，需另票建表/迁移与启动 Reconcile 调用）。
  - 真实 srt-win adapter 的 `acl revoke`/枚举/reaper 子命令形态需在 M5 sandboxd/真实 CLI 复核后启用；本批不得在测试/默认路径执行真实 exe。

## M2-6a Git 卫生检查 + 宿主 git 隔离配置

- 新增 `internal/sandbox/git_hygiene.go`、`git_hygiene_test.go`；core 调用点 `internal/core/sandbox_hygiene.go`（`task_runner.go` 的 print/ACP 沙箱任务进入前调用，非沙箱 no-op）。
- 检查层：`git config --list --show-origin --show-scope --includes -z` 读取 system/global/local/worktree 的：
  - `core.hooksPath` 非空 ⇒ `git_hygiene_hooks_path`；
  - `core.fsmonitor` 非 false/空/0/no/off ⇒ `git_hygiene_fsmonitor`；
  - `filter.*`：local/worktree 配置直接拒绝 `git_hygiene_filter_config`；system/global 定义（如 Git for Windows 自带 `filter.lfs.*`）仅在 worktree `.gitattributes` 引用时拒绝并注明定义来源，避免误拒干净仓库；
  - worktree（递归，跳过 `.git`）`.gitattributes` 与 `.git/info/attributes` 中 `filter=<name>` 引用一律拒绝 `git_hygiene_gitattributes_filter`。
- 不安全返回结构化 `GitHygieneIssue`（code/scope/origin/key/value/file/line/reason/fix_hint）与 `*GitHygieneError`（`RequireGitHygiene`）；读取配置失败等基础设施错误同样 fail-closed，不静默放行。非 git 目录只扫描 `.gitattributes`（避免破坏已有沙箱 env 单测，且无 git 配置层可查）。
- 宿主 git 隔离配置复用 M0-9 `internal/core/host_git.go`（`-c core.fsmonitor=false`、`-c core.hooksPath=<空目录>`、`maintenance.auto=false`/`gc.auto=0`，merge/checkout 临时空 `GIT_CONFIG_GLOBAL`/`GIT_CONFIG_SYSTEM` + `GIT_CONFIG_NOSYSTEM=1` + 身份项），未复制第二套封装；新增 `TestHostGitIsolatedCheckoutConfig` 回归 checkout 也走隔离配置。
- 单测（临时仓库 + 临时 global/system 配置 env，不改真实全局配置）：干净仓库通过、local hooksPath/fsmonitor/filter 被拒、global/system 层 hooksPath/fsmonitor 被拒、`.gitattributes`（含嵌套）filter 引用检出、未引用 system lfs filter 不误拒。

## M2-6b W2 best_effort 检测与冻结

- 新增 `internal/sandbox/w2.go`、`audit.go`、`w2_test.go`；core helper `internal/core/w2_guard.go` + `MergeTaskBranch` merge 前调用点 + `run/runACP` 沙箱任务开始登记守卫；`w2_guard_test.go`。
- 明确声明（代码常量/错误/审计/文档）：`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`、`git_layout=C`。
- 行为：
  - 每 Attempt 创建时快照所有 `refs/heads/task/**`（`NewW2Guard`/`StartW2Attempt`）；同任务同 Attempt 重入复用既有守卫，不重拍快照以免掩盖期间变化。
  - 执行期定期检查（`Check`/`CheckW2Attempt`）与 merge 前检查（`CheckBeforeMerge`/`MergeTaskBranch` 调用）；任何非本任务 ref 的新增/更新/删除触发冻结，返回结构化 `*W2Error`（violations/phase/Frozen/Policy），本任务 ref 变化忽略。
  - 冻结后重试仍拒绝（同一冻结错误返回，不重复写 freeze 审计）；检查本身失败（ref 枚举失败）也 fail-closed 冻结。
  - 独立审计 `AuditSink`/`MemoryAuditSink`：记录 `w2_snapshot`/`w2_freeze` 事件，来源固定 `tool_best_effort`（永不升级为权威 OS 事件），不依赖 Git reflog；冻结事件含 violations 与残余风险声明。
- **布局 C 共享 objects 的残余风险（已写入代码/策略与本文）**：
  - W2 本批只检测 `refs/heads/task/**` 变化，检测点是周期检查/merge 前检查（非持续监控），存在检查通过到 merge 执行的 TOCTOU 窗口；
  - 布局 C 下所有任务共享 `.git/objects`：恶意/篡改对象库（替换 loose object/pack）不改变 ref 即可影响其他任务，W2 快照检测不到；对象库写入/完整性不在本票保证内；
  - 串行调度（同仓仅一个沙箱任务 Git 写阶段）与混合模式互斥是协调约束，**不得当作 W2 证明**；`enforcement=best_effort` 不提供强保证，v2 目标布局 D（M6）。
- 未决/后续：
  - 独立审计持久化到 `sandbox_audit_events` 留 M2-12b；本批为接口 + 内存表。
  - 守卫注册表生命周期（任务删除/进程重启后的清理与对账）留后续接线；`ResetW2Guards` 仅测试用。
  - 真实 srt-win ACL deny-read/网络拒绝事件（G3-B）与 M2-0 spike 仍未在本批范围。
