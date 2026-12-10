# TK-03 结题报告 · 周期补拉 reconcile

> 需求 `baf501b9` · 节点 N3 · covers **AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-2.2**
> 分支 `task/6e08496c-0731-4c0d-979e-aa789818cef8` → 合入 `feature/20261210/baf501b9`

## 问题

需求图的唤醒只来自**边沿触发**：`completeTask → scheduleReadyDependents`、`failTask` 全量 ready。
进程重启、事件丢失、或票恰好在两次回调之间被建成 planned，都会让「依赖已齐」的票永久停摆
（页面看着像卡住，实际没人再去激活）。本票补上第二条按**状态**触发的路径。

## 改动落点

| 文件 | 内容 |
|---|---|
| `internal/core/reconcile.go`（新增） | `ReconcileConfig` / `SetReconcileConfig` / `RunReconcile` / `ReconcileOnce` / `reconcileOnceAt`；active+pinned 过滤、就绪阈值、单轮 200/激活 50、`atomic.Bool` 防重入、跳过原因去重事件 |
| `internal/core/dag_schedule.go` | 新增 `StartSkip{TaskID,Reason}`；`startPlannedTasks` 改为返回 `[]StartSkip`（三个既有调用点忽略返回值，行为不变） |
| `internal/core/task_runner.go` | `TaskRunner` 增 `reconcileCfg` / `reconcileBusy atomic.Bool` / `reconcileSkip` 去重表 |
| `cmd/pieqi/main.go` | API 分支启动 `go runner.RunReconcile(ctx)`（`cfg.Reconcile.Enabled` 且 reqStore 已接）；信号关停先 `cancel` |
| `internal/config/config.go` | `Config.Reconcile` + 默认 `enabled=true / interval=30s / min_wait=30s` |
| `config.example.yaml` | 新增 `reconcile:` 段（文档化默认值与单轮上限） |
| `internal/core/reconcile_test.go`（新增） | `TestReconcile_*` 7 个用例 |

## 拍定口径

1. **候选只读状态**：`RequirementStore.List()` 过滤 `Status==active` 且有 `ExecutionPin.PlanRevisionID`；
   再取 `ReadyPlannedTasks`（依赖齐 + planned），不读 `Events`（AC-1.5）。
2. **就绪起点**：所有依赖 `FinishedAt` 的最大值；无依赖或任一缺失 → 回落票 `UpdatedAt`（requirement §4 U-3）。
   阈值判定 `now - readySince >= min_wait`；`reconcileOnceAt(ctx, now)` 的 `now` 可注入假时钟（AC-1.1/1.2）。
3. **单轮上限**：按就绪时长升序截断到 200 张候选；逐张过同一门禁，最多 **50 张成功激活**
   （每张单次调用 `startPlannedTasks`，`maxImpl` 每张现取现判）。
4. **防重入**：`atomic.Bool` CAS，上一轮未跑完本轮直接让位。它**不保护票状态** ——
   并发唯一性仍由 `ActivatePlanned` 的锁内 CAS 保证（AC-2.2 的第二轮因票已 `pending` 而非候选）。
5. **可观测**：补拉成功/跳过**写需求事件**（`ReqEventStatus`，R-U4 默认进需求时间线），
   **不写任务事件**，故「零事件票」仍保持零事件（AC-1.5）。同票同因只在首次/原因变化时记一条 Info，
   `already activated`（并发让位）不记事件。跳过原因保留稳定 code，`implement parallel cap` 满足 AC-1.4。
6. **配置**：`reconcile.enabled/interval/min_wait`；viper 环境变量 `PIEQI_RECONCILE_INTERVAL` /
   `PIEQI_RECONCILE_MIN_WAIT` 可覆盖（供 TK-06 缩短周期，B-4）。`enabled=false` 整块关闭。

## 验法（默认环境，EXIT=0）

- `go test ./internal/core -run 'TestReconcile' -count=1` → `ok pieqi/internal/core 0.295s`
  - `TestReconcile_StartsStarvedPlanned`（**AC-1.1**：假时钟 +1s 过阈值 → `started` 含票、状态 pending）
  - `TestReconcile_SkipsBelowThreshold`（**AC-1.2**：阈值 -1s → 不启动、仍 planned）
  - `TestReconcile_IgnoresUnsatisfiedDeps`（**AC-1.3**：前置 running → 不启动）
  - `TestReconcile_ParallelCapKeepsPlanned`（**AC-1.4**：`started` 空、planned、Error 空、需求事件含 `implement parallel cap`）
  - `TestReconcile_NoEventHistoryStillStarts`（**AC-1.5**：票 `Events==0` 仍被拉起，且补拉后任务事件仍为 0）
  - `TestReconcile_IdempotentAcrossTicks`（**AC-2.2**：两轮 tick `started==1`、终态 pending/running）
  - `TestReconcile_SkipsUnpinnedRequirement`（无 pinned plan 的需求不参与）
- `go test ./internal/config -run TestConfig_Example -count=1` → `ok`（模板可加载、未触发弃用）
- 回归：`go test ./internal/core -run 'TestActivatePlanned|TestScheduleReadyDependents|TestStartReadyInRequirement|TestReadyPlannedTasks|TestDepsSatisfied|TestFailTask_AutoStartsFixTicket|TestNodeCompletion|TestNodeDone|TestNodeArtifacts' -count=1` → `ok`
- `go test ./internal/config -count=1` → `ok`
- `go build ./internal/...` → EXIT=0
- `go vet ./internal/core ./internal/config` → EXIT=0
- `cmd/pieqi` 编译：本 worktree 无 `web/dist`（`//go:embed all:dist` 既有前置），临时放一个 stub
  后 `go build ./cmd/pieqi` → EXIT=0，随后已删除 stub 与产物（不改仓库内容）。

## 降级 / 未验项（如实记录）

- 全量 `go test ./internal/core -count=1`（80s）有 **3 个失败，均为环境问题、与本票无关**，
  与 TK-04/TK-02 handoff 记录一致：
  - `TestCaptureBaseline_NonGitWorktree`：脏工作区把本票改动算进 baseline（提交后即恢复）；
  - `TestCheckRunner_RerunLifecycle`：沙箱内 `sh` 起不来（`NtCreateDirectoryObject` 权限）；
  - `TestJournalPath_IsUnderDataRoot`：`GOTMPDIR` 正斜杠与 `filepath.Dir` 反斜杠不等。
- **未起服务、未编前端**（交付约定：自测 = 单测/组件测）。真实周期 30s 的端到端「60s 内拉起」由 TK-06 隔离实例覆盖。

## Watch outs（下游）

- TK-06 缩短周期用 `PIEQI_RECONCILE_INTERVAL=5s` / `PIEQI_RECONCILE_MIN_WAIT=5s`；生产默认不变。
- 补拉事件是**需求级**（`ReqEventStatus`），不是任务事件；e2e 断言补拉原因时查需求事件流。
- `startPlannedTasks` 现在返回 `[]StartSkip`；新增调用点若需统计「真启动了几张」，按「返回空 = 已启动」判。
- `RecordEvent` 会更新需求 `UpdatedAt`；这是正常的审计写，不影响候选判定（就绪起点只看依赖 `FinishedAt` / 票 `UpdatedAt`）。
