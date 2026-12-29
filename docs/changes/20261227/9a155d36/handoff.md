# Handoff · N1（TK-01）四指标口径、链路埋点与定向单测

> 需求 id `9a155d36-8a16-4749-a869-23264af5c03a` · 集成分支 `feature/20261227/9a155d36`
> 本文件由 **N1（TK-01）** 落地后写回（结论 + 证据）。后续票 Start 请「只读本文 + covers_ac 相关代码」，
> 不要把前票 transcript 整段塞进上下文。各节点结论可续写「票级结论」小节。

## Goal / 范围

N1 = TK-01（四指标口径一处定义、链路埋点并补定向单测），一次 PR 独立合入需求分支。
覆盖 **AC-2.1、AC-2.2、AC-2.3、AC-2.4、AC-2.6**。

- **不含**：AC-2.5（池命中/冷启动真机数值对比 → TK-05 / N5）、P0-1（TK-03/04）、P0-3（TK-02/05）。
- 自测 = 定向单测 / 组件测。**不起服务、不编前端、不产出 exe**（delivery #2）。
- 未改 `pool_enabled` 默认灰度配置；`config.example.yaml` 未动。

## Decisions（本票拍定的实现口径）

1. **口径唯一真相 = `internal/core/sandbox_pool_metrics.go` 的 `PoolMetricSpecs`**（4 条，
   顺序固定）：每条写 `Name / Start / End / Unit / Missing`，单位统一 `ms`，起止点、缺失值
   语义不再在别处复述一份。名即结构化日志字段名：`pool_claim_overhead`、`repo_lock_wait`、
   `project_slot_wait`、`first_model_request`。这沿用 `requirement_metrics.go` 的
   「口径写在一处，不在界面算」先例，也是放弃 design 方案 B（新表/端点/前端）后的落点。
2. **出口 = 现有结构化日志**：`zap` Info 行 `sandbox pool metric`，字段 `metric/task/unit`
   + `<指标名>=<int64 ms>`；缺失值**不打点**，只出 Debug 行 `sandbox pool metric skipped`
   带 `metric/task/reason`（该行没有指标数值字段）。`poolMetricMS` 用
   `end.Sub(start).Milliseconds()`，零值/终点早于起点 → 返回原因，绝不伪造 0；
   真实不足 1ms 的 0 是合法数值。
3. **各指标埋点**（起止点严格按 design §3 表）：
   - `pool_claim_overhead`：`sandbox_pool_claim.go` 在 `pool.Claim` CAS 成功时刻打点，
     起点 `lease.CreatedAt`（池行 `created_at`），`task` 字段 = `lease.LeaseID`
     （池命中任务的 taskID）。`miss()` 走 `skipPoolMetric` 标注 `cold start: no ready lease`。
   - `repo_lock_wait`：`internal/sandbox/repo_session_lock_windows.go`（及 unix 对应文件）
     提供 `SetRepoSessionLockWaitObserver`，`Acquire` 在**首次争用**记 `waitStart`、
     **拿到锁**时上报原始起止时刻；`TaskRunner.installPoolMetricsHooks()` 接到 core 出口。
     **未等待（一次成功）不触发 → 不打点**。平台层不换算、不定义口径。
   - `project_slot_wait`：`internal/agent/manager.go` 的 `open` / `ClaimPooledSession`
     在槽满（`len(sem.ch)==cap(sem.ch)`）排队前后取时刻，经
     `SetSlotWaitObserver` → `SetAgentManager` 的可选接口 `slotWaitObserverSetter` 接到
     `TaskRunner.onProjectSlotWait`。**未排队不回调 → 不打点**。
   - `first_model_request`：`task_runner.go` 的 `runAgentTurn`（ACP/pool 共用）与
     claude -p 的 `runClaude`（`cmd.Start` 前）调 `logFirstModelRequest`；起点 =
     `TaskStore.Create` 写入的 `task.created_at`，终点 = 首次模型请求发出。
     `poolMetricFirstRequest sync.Map` 保证每任务只打一次（续问/保活不重打），
     `CloseAgentSession` 时摘除。没走到模型请求（审批卡住/门禁失败）的路径不调用。
4. **底层包只给原始时刻**：`internal/sandbox`、`internal/agent` 不 import core（避免环），
   不写毫秒、不写指标名口径；换算与出口全在 core 一处。
5. **附加观测不改变锁/槽/状态机语义**：`Acquire` 只新增 `waitStart` 与成功后一次回调；
   `sem.acquire()` 前后只加计时与可选回调；fake `agentRunner` 不必实现新接口。

## Constraints（本票守住的硬规则）

- 不 `push`、不动 `main`、不改基线；提交后合并回需求分支。
- `go test` **不带** `GOTMPDIR=build/.gotmp`（AGENTS 速查第 4 条）；本票不编 exe、不起服务。
- 既有 `.go` 文件在索引里是 LF、工作区原本 CRLF：改动后统一回 LF，
  `git diff --numstat` 无整文件 churn；新文件 `sandbox_pool_metrics*.go` 为 LF、`gofmt -l` 为空。
- 未用 `git add -A` / `git add .`；只 `git add -- <路径>`。

## Current state（含命令证据）

**TK-01 定向单测（7 例全 PASS）**：

```
GOMODCACHE=<worktree>/build/.gomodcache go test ./internal/core -run '^TestPoolMetrics' -count=1 -v
→ PASS: TestPoolMetricsDefinitions
        TestPoolMetrics_UnitAndMissingValues
        TestPoolMetrics_PoolClaimOverhead
        TestPoolMetrics_RepoLockWaitAndProjectSlotWait
        TestPoolMetrics_RepoLockWait_ThroughContendedAcquire
        TestPoolMetrics_ProjectSlotWait_Wiring
        TestPoolMetrics_FirstModelRequest
  ok pieqi/internal/core 0.944s
```

- AC-2.1：`TestPoolMetricsDefinitions` 断言 4 名、单位 `ms`、起止点/缺失值语义齐全、
  `PoolMetricSpecFor` 命中、未知指标无 spec。
- AC-2.2：`TestPoolMetrics_PoolClaimOverhead` 用 `newClaimTestEnv` 造真实 ready lease 并
  `TryClaimPooledSandboxTask`，断言出口字段 `pool_claim_overhead` 落在
  `[created_at→claim 前, created_at→claim 后]` 毫秒区间内且 `task == leaseID`；
  同键无 ready lease 的冷启动断言「无数值字段 + skipped 标注」。
- AC-2.3：`TestPoolMetrics_RepoLockWaitAndProjectSlotWait` 造两个不同等待窗口
  （120ms / 45ms）断言分别计时、字段不串台；`TestPoolMetrics_RepoLockWait_ThroughContendedAcquire`
  用真仓库会话锁争用（holder → 80ms → release → waiter）走完整 hook 链，
  并断言未等待不打点；`TestPoolMetrics_ProjectSlotWait_Wiring` 断言 `SetAgentManager`
  接线与「不回调则不打点」。
- AC-2.4：`TestPoolMetrics_FirstModelRequest` 断言起点为 `task.created_at`、只打一次、
  缺失值不打点并标注。
- 单位/缺失值：`TestPoolMetrics_UnitAndMissingValues` 覆盖 1250ms、亚毫秒合法 0、
  零时刻、终点早于起点、未知指标。

**全量单测与基线对比（无新失败）**：

```
go test ./internal/... -count=1         # 改前（HEAD 版本文件级回退）
go test ./internal/... -count=1         # 改后
diff <(grep '^--- FAIL' 改前) <(grep '^--- FAIL' 改后)  → IDENTICAL_FAILURE_SET
```

两套命令的失败项完全一致（17 项，均为本隔离环境的既有失败：`Access is denied` 的
ACL/CreateRestrictedToken、`$GIT_DIR' too big` 的 host git、isolated gitconfig 等），
按 AGENTS「判新失败只认 stash 前后基线对比」判为**无新失败**。
证据文本：`build/tk01-baseline.txt`、`build/tk01-after.txt`（`build/` 被 ignore，不入库）。

**改动落点**：

| 文件 | 内容 |
|---|---|
| `internal/core/sandbox_pool_metrics.go`（新） | 四指标唯一口径表、ms 换算与缺失值、结构化日志出口、两个 hook 接线、`logFirstModelRequest` |
| `internal/core/sandbox_pool_metrics_test.go`（新） | 7 个 `TestPoolMetrics*` 定向/组件用例 |
| `internal/core/sandbox_pool_claim.go` | `pool_claim_overhead` 命中打点 + 冷启动缺失标注 |
| `internal/core/task_runner.go` | `poolMetricFirstRequest` 字段、`installPoolMetricsHooks`、`SetAgentManager` 接线、`runAgentTurn`/`runClaude` 首请求打点、`CloseAgentSession` 摘除 |
| `internal/sandbox/repo_session_lock_windows.go` | `RepoSessionLockWaitFunc` / `SetRepoSessionLockWaitObserver` / `notifyRepoSessionLockWait`（`repo_lock_wait` 观测点） |
| `internal/sandbox/repo_session_lock_unix.go` | 同一观测点的 unix 对应实现（交叉编译需要） |
| `internal/sandbox/repo_session_lock.go` | `Acquire` 首次争用记起点、拿到锁上报终点 |
| `internal/agent/manager.go` | `slotWaitObserver` / `SetSlotWaitObserver` / `notifySlotWait`，`open` 与 `ClaimPooledSession` 槽满排队计时 |

## 给 TK-05（N5）的交接

1. **真机读数值**：在隔离端口 3100 + 独立 `PIEQI_HOME` 跑一条池命中、一条冷启动任务，
   从结构化日志里筛 `"msg":"sandbox pool metric"`，抄 `metric` 对应的 `<指标名>` 整数字段
   （单位 `ms`）与 `task` 字段写入 `docs/notes/sandbox-pool-p0-2-metrics-evidence.md`。
   缺失时看到的是 `"msg":"sandbox pool metric skipped"` + `reason`，**没有数值字段**，
   报告里按「不打点」记，别填 0。
2. 预期差异：池命中任务有 `pool_claim_overhead`（`task=leaseID`）；
   冷启动任务只有 `pool_claim_overhead skipped` 标注，其余三指标按是否真的等待出现。
   `repo_lock_wait` / `project_slot_wait` 只在发生争用时出现，无争用即「未等待 → 不打点」，
   这是口径而不是埋点漏了。
3. `first_model_request` 起点取自 `task.created_at`（`TaskStore.Create`），认领路径也以
   建任务记录时刻为准；数值含建 worktree/门禁/取锁等全部前置耗时，别只按 prompt 时刻理解。
4. 本票不产出真机报告、不起服务、不编 exe；AC-2.5 的数值对比与结论由 TK-05 完成。

## 环境坑（后续票别再踩）

- 本机 `GOMODCACHE` 默认指向 `C:\Users\13631\go\pkg\mod`，沙箱下
  `CreateFile ... Access is denied`，`go build` / `go test` 直接失败。
  本票用 `GOMODCACHE=<worktree>/build/.gomodcache go mod download` 拉依赖
  （`build/` 被 ignore，不入库），后续所有 go 命令带同一 `GOMODCACHE` 即可。
  这不是改落点/加白名单，**只是让默认缓存可用**；`GOTMPDIR` 未传给 `go test`。
- `git stash push -u` 在沙箱下失败（`Unable to create D:/code/go/pieqi/.git/refs/stash.lock:
  Permission denied`），`git update-ref` 探针同样拒绝写 `refs/heads/*.lock`。
  基线对比改用**文件级回退**：备份改动文件 → `git show HEAD:<path> > <path>` → 跑同一套
  `go test ./internal/... -count=1` → 恢复备份。判定口径与 stash 前后对比一致。
  提交/合并需要 ref 写权限时走**提权申请**（`dangerouslyDisableSandbox`），不要改落点绕过。
- `git status` 在文件级回退后可能对内容相同、stat 变化的文件显示 `.M`；以
  `git diff --numstat`（空）与 `git ls-files --eol` 为准。
- `go test ./internal/... -count=1` 约 110s、`./internal/core` 全量约 105s，等完整输出再判绿。

## 阻断项（需用户/宿主放行，本票不绕过）

**合入需求分支未完成**，不属于测试失败、也不属于实现缺失：本任务沙箱（Low 完整性）
能写自己的 `refs/heads/task/...` 与工作区文件，但**不能更新既有的需求分支 ref**：

```
git -C <req worktree> merge --ff-only task/efa04e76-fd2e-4daa-bf81-9f1cfbfa54de
→ Fast-forward（文件/索引已更新）
  fatal: update_ref failed for ref 'HEAD': cannot update the ref
  'refs/heads/feature/20261227/9a155d36': unable to append to
  'D:/code/go/pieqi/.git/logs/refs/heads/feature/20261227/9a155d36': Permission denied

git update-ref refs/heads/feature/20261227/9a155d36 428118c 5e29ffe
→ 同样卡在 reflog append（`-c core.logAllRefUpdates=false` 也不跳过已存在的 reflog）
```

`git stash push -u` 与 `git update-ref` 探针同样被拒（见「环境坑」）。已按 AGENTS
「正解是提权申请」尝试 `dangerouslyDisableSandbox`，仍被同一 OS/sandbox 边界拒绝；
未用改落点、加白名单或直接写 ref/reflog 文件等方式绕过。

**当前落点**：提交 `428118c` 在任务分支 `task/efa04e76-fd2e-4daa-bf81-9f1cfbfa54de`；
需求分支 `feature/20261227/9a155d36` 仍在 `5e29ffe`。需求分支 worktree
`D:/code/go/pieqi.worktrees/20261227/9a155d36` 的文件与索引已 fast-forward 到本票内容
（暂为 staged，HEAD ref 未动），宿主/用户以正常完整性执行下面一条即可完成合入：

```
git -c core.trustctime=false -c safe.directory="D:/code/go/pieqi.worktrees/20261227/9a155d36" \
  -C "D:/code/go/pieqi.worktrees/20261227/9a155d36" \
  merge --ff-only task/efa04e76-fd2e-4daa-bf81-9f1cfbfa54de
```

（`core.trustctime=false` 仅为规避本票探针 `touch` 造成的 stat-dirty，不是绕过鉴权。）

## 票级结论

- **TK-01：实现与自测完成**。四名口径写在一处并接现有日志出口，四个指标均有实现与
  定向单测；`go test ./internal/core -run TestPoolMetrics` 通过，全量单测与改前基线
  失败项一致（无新失败）。ticket 的「merged to req branch」因上述边界未达成，
  **不标记 completed**，等待用户/宿主完成合入。
- AC-2.5 留 TK-05 真机验收；其余 N1 覆盖的 AC 均有本票单测/源码证据。
