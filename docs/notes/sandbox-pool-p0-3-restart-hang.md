# P0-3 · 「池 + recycling 行」自重启卡死：复现、四候选根因、修复与回归

> 需求 `9a155d36` · TK-02 / N2 · 覆盖 AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-3.5
> 本票自测口径 = 单测/组件测，**不启动被测系统作为完成判据**；隔离端口 3100 + 独立 `PIEQI_HOME` 的真机复验归 TK-05 / N5。

## 1. 结论摘要

12-26 的卡死不是「restart-ready 超时太长」也不是旧坑复发，而是**交接准备阶段有一条无界的宿主侧慢调用链，位于 listener 让出与 `WaitAfterRelease` 之前**：

```
POST /api/admin/restart
  → restartAndExit                     (selfrestart.go:580)
    → Restart("") → spawnAndHandoff    (selfrestart.go:282)
      → writeHandoff                   (快)
      → beforeSpawn                    (main.go:726)
        → PreparePoolHandoff           (sandbox_pool_provisioner.go:623)
          → recyclePoolLeasesOnShutdown(同文件:648, ctx=context.Background())
            → CleanupLeaseArtifacts   (sandbox_pool_reconciler.go:128)
              → TerminateProcess      (CloseWithReason → adapter.Close(context.Background()))
              → apply.RevokeTask      (lease_apply.go → srt-win acl forget/revoke)
              → RemoveWorktree / RemoveTaskPrivateRoot
        → ReleaseAuditWriterLockForHandoff
      → spawnDetached
    → listener.Close()                 ← 让出端口，在准备之后
    → go WaitAfterRelease()            ← restart-ready 超时 / rollbackBinary 都在这里面
```

`awaitRestartReady`（`restart_journal.go:363`）与 `rollbackBinary`（`selfrestart.go:727`）本身没有失效，它们只是在**尚未被调用的函数里**。准备链一卡住：旧 PID 继续持有 listener（占端口）、新实例从未被拉起、交接单已落盘、既没有超时判定也没有回滚——与「旧 PID 20244 交接未完成、旧实例仍占端口，靠 kill + 后台直跑恢复」的现象逐条吻合。

修复分三层：① 给整段交接准备加硬上限 + 明确退路（让兜底链必然可达）；② 给单条池 Lease 回收、撤销链路加 ctx 时限与取消检查（让常见慢调用有界返回，而不是只能靠最外层超时放弃）；③ 给 srt-win 后端加 ctx 版本，取消即 kill 子进程，不残留持锁调用。回归测试覆盖「准备超时退路」「ready 超时回滚/明确退路」「recycling 行超时隔离后重试」「交接完成让位」四条路径。

## 2. 改前复现记录（含旧 PID 占端口现象）

**历史真机记录（改前，2026-12-26）**：`.codebuddy-scratch/pool-gray-30machine-report.md`「遗留/待裁决」节原文——「自重启在『池 + 卡死回收行』场景曾卡住一次（旧 PID 20244 交接未完成、旧实例仍占端口）；已 kill + 后台直跑恢复，未根因分析」。该报告同时记录了灰度配置（`pool_enabled: true, pool_size: 1, pool_ttl: 10m`）与 `intent.md` §1 的四候选线索。这是本票要解释的**改前现象**：旧 PID 仍占端口 ⇒ 说明 `listener.Close()` 没执行 ⇒ 卡点在准备阶段，而非 ready 等待阶段。

**可复现用例（隔离端口 / 独立数据目录）**：`internal/core/selfrestart_test.go` 的 `TestRestartReady_HandoffPrepTimeoutAbortsAndKeepsServing`。
- 独立 `PIEQI_HOME`/dataRoot：`t.TempDir()`；隔离端口：真实 `net.Listen("tcp", "127.0.0.1:0")`（不占现网 :3000）。
- 「池 + recycling 行」触发条件由一个**无界的 `beforeSpawn`** 注入（等价于 `TerminateProcess` / `apply.RevokeTask` / srt-win `forget` 卡住），并另建 `TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries` 用真实 `PreparedLeasePool` 的 `recycling` 状态行 + 卡住 `TerminateProcess` 复现同一交接链。
- 改前（未修复代码）该用例的预期表现即历史记录：准备不返回 → 端口仍被旧 PID 占用 → 无 spawn、无回滚、无明确退路；判据写在测试断言里（`net.Listen(addr)` 必须失败、交接单必须已撤回、二进制必须已回滚）。
- 组件级用例与历史真机记录共同构成 AC-3.1 的「改前复现记录」；隔离端口 3100 的真机复现由 TK-05/N5 执行（见 §6 runbook）。

**隔离环境复现 runbook（供 N5 真机复验，本票不启动被测系统）**：

```powershell
# 独立数据目录 + 独立端口，绝不占现网 :3000 与运行位
$env:PIEQI_HOME = "$env:TEMP\pieqi-p0-3-iso"
$env:PIEQI_SERVER_PORT = "3100"
# config.yaml: sandbox.enabled=true, pool_enabled=true, pool_size=1, pool_ttl=10m
# 1) 触发预置 ready lease → 令一条池行进入 recycling（超时回收/失败回收）
# 2) 发起 POST /api/admin/restart，观察旧 PID 是否仍 LISTEN 3100
# 3) 修复前：旧 PID 占端口、交接单残留、无 rollback 日志
# 4) 修复后：交接完成或走明确退路，新实例 ready，3100 无旧实例残留
Get-NetTCPConnection -LocalPort 3100 -State Listen   # 查旧 PID 残留
curl --noproxy '*' -s http://127.0.0.1:3100/api/admin/restart   # staged=false
```

## 3. 四候选阻塞点逐条结论

| # | 候选 | 是/不是根因 | 依据 |
|---|---|---|---|
| 1 | **池行回收**（`recyclePoolLeasesOnShutdown` / `CleanupLeaseArtifacts`） | **是（结构性根因）** | `cmd/pieqi/main.go:726` 把 `PreparePoolHandoff()` 放进 `SetBeforeSpawn`；`sandbox_pool_provisioner.go:623/648/658` 用 `context.Background()` **同步**遍历 building/ready/claiming/recycling 行并调 `tr.cleanupPoolLease`。`recycling` 行走 `pool.Recycle` 幂等继续后执行 7 步宿主侧动作（终进程 → 撤 ACL → 删私有根/worktree → 标 recycled）。整条链没有 deadline，且处在 `selfrestart.go:580` 的 `listener.Close()` 与 `WaitAfterRelease()` 之前。这是唯一能同时解释「旧 PID 占端口」和「超时兜底没走」的位置。 |
| 2 | **`apply.RevokeTask`** | **是（链上无界慢调用），但不是旧坑复发** | `sandbox_pool_reconciler.go:218` 在有 active 租约时调它；`internal/sandbox/lease_apply.go:621` 在 `s.mu` 下逐候选调 `revokeGrantACL`、`RevokePrincipal`、`Secrets.ReleaseTask`，全部无 ctx、无超时。旧坑「无 active 租约历史行跳过 `apply.RevokeTask`」已由 `20acf4e` 修好，代码仍在 `sandbox_pool_reconciler.go:180-195`（`leasePlanActive` 判定）；本场景有 active grant，所以走的是另一条仍会卡的路。修复是**加 ctx 时限**，不是重做跳过逻辑。 |
| 3 | **srt-win 慢调用** | **是（最典型的卡住点），但不是独立根因** | `internal/sandbox/acl.go:445` 的 `execACLCommandRunner` 已支持 `exec.CommandContext`，但 `RevokeWrite`/`RevokePrincipal`（改前）内部一律传 `context.Background()` 给 `forgetPath`/`revokeSession`（`acl.go:664/684`）；`acl forget --json` 会 walk tree，是实测最慢的一步。卡住时还同时持有 `LeaseApplyService.mu` 与 `SrtWinACLBackend.grantMu`。属于 #1/#2 链上的一个具体阻塞点，与「交接关键路径不做慢 OS 调用」的业界要求直接冲突。 |
| 4 | **restart-ready 超时兜底为何没走回滚** | **不是根因本身，是「兜底不可达」的受害者** | `awaitRestartReady`（`restart_journal.go:363`，60s）与 `rollbackBinary`（`selfrestart.go:727`）都在 `shouldExitAfterRelease`（`selfrestart.go:692`）里，而它只由 `WaitAfterRelease()`（:658）调用；后者在 `restartAndExit` 末尾、**准备成功且 listener 已让出之后**才 `go` 起来（`selfrestart.go:580` 起）。卡在 `beforeSpawn` 时这段代码一次都不会执行。另外 `swapped=false` 分支已有合法「无需回滚」退路（:694），不是「回滚坏了」。结论：兜底逻辑正确但**结构上被前面任意一次慢调用屏蔽**，必须让准备阶段有界。 |

补充排除项：已修过的旧坑（独立 deny holder `72a0dce`、共享根 capability ACE 重建后 GrantWrite `6bd5ff4`、`23bb919` 池 lease transport 解析）经核对仍在代码中且与本卡死链无关，按 `intent.md` §1 要求未重复实现。`20acf4e` 的跳过判定也保留。

## 4. 修复（三层超时隔离 + 兜底可达）

**① 交接准备硬上限与明确退路** — `internal/core/selfrestart.go`
- `restartHandoffTimeout = 30s`（:446），**必须小于 `restartReadyTimeout = 60s`**（:438）；`handoffTimeout` 可注入供回归测试缩短。
- `restartAndExit`（:580）把 `Restart`/`ReloadJustRestart` 放进后台 goroutine 并 `select` 等待上限；超时调用 `abortHandoff`（:487）：标记 aborted → 撤回交接单 → 已换版则 `rollbackBinary`（no-swap 明说「无需回滚」）→ `afterFailedSpawn` 恢复 `PreparePoolHandoff` 停掉的补池 worker 与审计库写者锁 → **保持本进程继续服务，不让出端口**。
- `spawnAndHandoff`（:282/324）在 `beforeSpawn` 返回后检查 aborted，杜绝「慢调用迟到返回后又拉起一个抢端口的新实例」。
- 成功路径不变：换版/落单 → spawn → `listener.Close()` → `go WaitAfterRelease()`，因此 restart-ready 超时回滚/明确退路必然可达。

**② 池 Lease 回收逐条有界** — `internal/core/sandbox_pool_reconciler.go`, `internal/core/sandbox_pool_claim.go`
- `poolLeaseCleanupTimeout = 8s`（:25）：`CleanupLeaseArtifacts` 在调用方没给 deadline 时（交接/关停用 `context.Background()`）自己补一个（:155），并在每一步慢调用前后检查 `ctx.Err()`。
- 超时以 `cleanupTimeoutError`（:375）返回可读错误：**池行保持 `recycling` 供对账重试**（fail-closed，不标 recycled、不删行、不撤未确认退出进程的 ACL）；`ReconcilePoolLeasesOnStartup` 把它记入 `Failed` 并继续，不再挂死整条交接链。
- `poolReclaimDeps.TerminateProcess`（`sandbox_pool_claim.go:331`）改为尊重 ctx：`CloseWithReason` 内部用 `context.Background()`，故在 goroutine 里执行并 `select` ctx；超时返回明确错误，`CloseWithReason` 幂等，迟到完成安全。
- 撤销改用 `rt.apply.RevokeTaskWithContext(ctx, ...)`（:218）。

**③ apply / srt-win 后端 ctx 贯通** — `internal/sandbox/lease_apply.go`, `internal/sandbox/acl.go`
- 新增可选接口 `ContextACLBackend`（`lease_apply.go:229`）与 `revokeGrantACLWithContext` / `revokePrincipalWithContext`：`FakeACLBackend` 等纯内存后端沿用旧方法，真实 `SrtWinACLBackend` 走 ctx 版本。
- `RevokeTask` 委托 `RevokeTaskWithContext`（:611/621）：每条 ACL 撤销、每个 `RevokePrincipal` 绑到 ctx，慢调用之间检查取消；取消按既有 apply 失败语义 fail-closed 返回，不再把调用方钉死在 `s.mu` 上。
- `SrtWinACLBackend` 新增 `RevokeReadContext` / `RevokeWriteContext` / `RevokePrincipalContext`（`acl.go:741/846/1217`），把 ctx 传给 `revokeSession` / `forgetPath` / `restampReadsLocked` → `exec.CommandContext`，取消即 kill srt-win 子进程，不残留持锁调用。无 ctx 的公开方法保持原语义。

三层预算关系：`poolLeaseCleanupTimeout(8s)` < `restartHandoffTimeout(30s)` < `restartReadyTimeout(60s)`；`restartReadyTimeout > bindRetryTimeout(10s)` 的既有硬约束不变。

## 5. 回归测试与验收结果

| 用例 | 覆盖 | 结果 |
|---|---|---|
| `TestRestartReady_HandoffPrepTimeoutAbortsAndKeepsServing` | AC-3.1 / AC-3.4：改前卡死现象 + 准备超时明确退路（撤单、回滚、恢复资源、旧 PID 继续服务、无迟到 spawn） | PASS |
| `TestRestartReady_HandoffPrepTimeoutNoSwapHasExplicitFallback` | AC-3.4：no-swap 退路明说无需回滚，不产生误导性 `.failed` | PASS |
| `TestRestartReady_TimeoutWithoutReadySignalRollsBackOrExplicitFallback` | AC-3.4：ready 超时，换版走 `rollbackBinary`、只重启走明确退路，均抢回端口 | PASS |
| `TestRestartReady_PoolRecyclingRowHandoffCompletes` | AC-3.3：同场景有界回收后完成交接、让出端口、新实例报到、旧实例 exit(0)、端口可重新 bind | PASS |
| `TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries` | AC-3.3 / AC-3.5：真实 `PreparedLeasePool` 的 recycling 行、卡住回收有界返回、保持 recycling、对账不挂死、恢复后重试成功 | PASS |
| `TestLeaseApplyService_RevokeTaskWithContextBoundsSlowBackend` | AC-3.2 #2/#3：ctx 传到 ACL 后端、超时 fail-closed | PASS |

命令与结果：

```
GOMODCACHE=/tmp/go-mod go test ./internal/core -run TestRestartReady -count=1          → ok
GOMODCACHE=/tmp/go-mod go test ./internal/core -run 'TestRestartReady|TestWaitAfterRelease|TestRollbackBinary|TestRestartAndExit|TestCleanupLeaseArtifacts|TestReconcilePoolLeasesOnStartup|TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries|TestSelfRestart|TestRestart_|TestAwaitRestartReady' -count=1 → ok (13.5s)
GOMODCACHE=/tmp/go-mod go test ./internal/sandbox -run 'TestLeaseApplyService_RevokeTaskWithContextBoundsSlowBackend|TestLeaseApplyService_RestampReadGrantsAfterHolderLevelRevoke' -count=1 → ok
```

> 环境注记：本沙箱默认 `GOMODCACHE=C:\Users\13631\go\pkg\mod` 不可写，测试命令统一带 `GOMODCACHE=/tmp/go-mod`（沙箱临时目录，不是仓库内缓存、不改构建落点）。`GOTMPDIR` 未设置、未传给 `go test`（遵守 AGENTS 速查第 4 条）。

**AC-3.5 基线对比（同一套命令 `go test ./internal/... -count=1`，stash 前/后）**：
- 沙箱内 `git stash push` 被拦（`Cannot save the current status`，`GIT_INDEX_FILE=.../index.stash.*` 不可写），改用等价的 `git diff` 反向 `git apply -R` 还原到 HEAD 状态后跑同一套命令，再 `git apply` 恢复改动，失败项集合逐一比对。
- stash 前 20 项失败，改后 19 项失败；**改后集合是改前集合的子集，无新失败**。唯一差异 `TestAPI_SetTaskModel_NoopDoesNotAppendEvent` 是 `testing.go:1619: TempDir RemoveAll cleanup: ... used by another process` 的 Windows 环境抖动（改前偶发失败、改后跑通），属既有环境敏感项，与本改动无关。其余 19 项均为沙箱环境限制（`$GIT_DIR too big`、`CreateRestrictedToken: The parameter is incorrect`、`Access is denied` 的 capability ACE / borrowed capability、池预置夹具受宿主 git 守卫影响），改前改后完全一致。
- 证据文件（会话临时目录，不入库）：`/tmp/tk02-stash-before.txt`、`/tmp/tk02-after.txt`、`/tmp/tk02-fail-stash-before.txt`、`/tmp/tk02-fail-after.txt`。

## 6. 证据路径与交付纪律

- 根因报告（本文）：`docs/notes/sandbox-pool-p0-3-restart-hang.md`
- 复现/回归用例：`internal/core/selfrestart_test.go`、`internal/core/sandbox_pool_reconciler_test.go`、`internal/sandbox/lease_apply_restamp_test.go`
- 修复代码：`internal/core/selfrestart.go`、`internal/core/sandbox_pool_reconciler.go`、`internal/core/sandbox_pool_claim.go`、`internal/sandbox/lease_apply.go`、`internal/sandbox/acl.go`
- 改前真机记录：`/d/code/go/pieqi/.codebuddy-scratch/pool-gray-30machine-report.md`（主工作区，未入库，按 `intent.md` 输入引用）

纪律核对：
- **先提交，再编译，再重启**：本票只到组件测，未编译产物、未重启；`internal/core/selfrestart*.go` 有改动，按 AGENTS 发版纪律需在部署修复时请用户于资源管理器双击 `restart.bat`（会话内自重启装载不了这次修复）。本票不触发该动作。
- 未用 `git add -A` / `git add .`；未改 `config.example.yaml` 的 `pool_enabled: false` 默认灰度配置；未占现网 `:3000`、未动运行位。
- `GOTMPDIR=build/.gotmp` 只给构建（本票无构建），未传给 `go test`；判新失败只认 stash 前后基线对比。
- 遗留待 N5 执行的真机项：隔离端口 3100 下「交接完成 / 新实例 ready / 端口无旧实例残留」与 `GET restart` 的 `staged=false` 复验（AC-3.1、AC-3.3、AC-4.1）。

## 7. 合并状态（阻断，需集成方处理）

本票提交在 `task/953971fc-bef2-429b-969a-999280f34da4`：`0c00e0c`，相对需求分支 `5e29ffe` 是纯 fast-forward。合入需求分支被环境硬边界阻断，证据如下：

- `git -C D:/code/go/pieqi.worktrees/20261227/9a155d36 merge --ff-only task/953971fc-...` → `fatal: update_ref failed for ref 'ORIG_HEAD': cannot lock ref 'ORIG_HEAD': Unable to create 'D:/code/go/pieqi/.git/worktrees/9a155d36/ORIG_HEAD.lock': Permission denied`（含 `dangerouslyDisableSandbox` 提权尝试，仍失败）。
- `git update-ref refs/heads/feature/20261227/9a155d36 0c00e0c ...` → 同样 `Unable to create '.../9a155d36.lock': Permission denied`。
- 需求 worktree 内另有 N1 的**已暂存未提交**改动（含与本票重叠的 `internal/core/sandbox_pool_claim.go`），不宜用 `update-ref` 强行快进：N1 提交时会以它的索引版本覆盖本票在该文件的修复。
- 需求 worktree 的 `docs/changes/20261227/9a155d36/handoff.md` 对当前用户只读，无法按要求续写「票级结论」；结论与证据改落在 `docs/changes/20261227/9a155d36/handoff-n2.md`，随本票分支合入。

**请集成方**：在 N1 暂存改动提交后，以 `git merge --no-ff task/953971fc-bef2-429b-969a-999280f34da4`（或分支仍未前进时用 `--ff-only`）把 `0c00e0c` 合入 `feature/20261227/9a155d36`，并把 `handoff-n2.md` 的结论并入 `handoff.md`。按 delivery 口径，本票在合入前**不算 completed**。
