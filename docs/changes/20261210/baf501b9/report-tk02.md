# TK-02 结题报告 · ActivatePlanned 锁内 CAS

> 需求 `baf501b9` · 节点 N2 · covers **AC-2.1**
> 分支 `task/ba5147ca-2cdc-4e1d-a06d-defc9f667938` → 已并入 `feature/20261210/baf501b9`（merge `45956bf`）

## 问题

`ActivatePlanned` 旧实现是 `Get`（读锁）→ 判断 `planned`/依赖 → `Update`（写锁）三步。
confirm 全量启动（`StartReadyInRequirement`）、完成回调逐张唤醒（`startPlannedTasks`）、
`Start`/`StartRich` 都可能同时挑中同一张 planned 票 —— 两个调用方都通过 `Get` 检查，
各自 `Update` 成功，同一张票被**启动两次**（重复 spawn / 重复事件）。

## 改动落点

| 文件 | 内容 |
|---|---|
| `internal/core/dag_schedule.go` | 哨兵错误 `ErrTaskNotFound` / `ErrNotPlanned` / `ErrDepsUnsatisfied`；`ActivatePlanned` 状态+依赖复查移入 `Update` mutator；新增 `depsSatisfiedLocked`；`startPlannedTasks` 对 `ErrNotPlanned` 降 Debug |
| `internal/core/task_store.go` | `Update` 找不到任务时返回 `fmt.Errorf("%w: %s", ErrTaskNotFound, id)`（仅此一行语义变化） |
| `internal/core/task_runner.go` | `Start` / `StartRich` 对 `ErrNotPlanned` 降 Debug，其余错误仍 Warn |
| `internal/core/dag_schedule_test.go` | 新增 `TestActivatePlanned_ConcurrentOnlyOneWins`、`TestActivatePlanned_TaskNotFound`；依赖未满足断言改为 `errors.Is(..., ErrDepsUnsatisfied)` |

## 拍定口径

1. **CAS 在写锁内完成**：`Update` 的 mutator 内先查 `Status==planned`，再查依赖，最后写 `pending`。
   锁外不再做任何"检查后使用"，并发输家必然看到 `pending` 并拿到 `ErrNotPlanned`。
2. **依赖检查不能复用 `DepsSatisfied`**：它调用 `store.Get` 取读锁，而 mutator 已持写锁，
   `RWMutex` 不可重入会死锁（AGENTS「mutator 不得回调取锁方法」）。`depsSatisfiedLocked`
   直接遍历 `s.tasks`，仅在写锁内调用。
3. **哨兵错误分类**：调用方按 `errors.Is` 分流。`ErrNotPlanned` 是并发让位（正常结果），
   日志降 Debug；`ErrDepsUnsatisfied` / `ErrTaskNotFound` / 落盘失败仍是 Warn。
4. **落盘失败保留快照**：`Update` 契约是"内存已生效、磁盘没跟上"，此时返回 `(快照, err)`，
   不把票当不存在。`ActivatePlanned` 对 `ErrTaskNotFound` 返回 `nil`，其余错误带快照返回。

## 验法

- `go test -race ./internal/core -run TestActivatePlanned_ConcurrentOnlyOneWins`
  - **无法执行**：本机无 C 编译器（`go env CGO_ENABLED=0`，`gcc`/`clang`/`zig` 均不在 PATH），
    `-race` 需要 cgo。未安装工具链，按约定不自行改环境。
  - **替代证据**：同一用例不带 `-race` 跑 20 轮全绿；并发窗口对齐用 channel 屏障，
    断言 `started==1 && success==1 && rejected==1`、终态 `pending`。
    `-race` 项留待有 cgo 的 CI/主验收环境补跑。
- `go test ./internal/core -run 'TestActivatePlanned|TestReadyPlannedTasks|TestDepsSatisfied' -count=20`
  → `ok pieqi/internal/core 5.685s`（EXIT=0）
- 合并后在需求分支复跑
  `go test ./internal/core -run 'TestActivatePlanned|TestScheduleReadyDependents|TestNodeCompletion|TestDocValidator|TestACGate' -count=1`
  → `ok`（EXIT=0）
- `go test ./internal/core -count=1` → 第一次 `ok 91.857s`（EXIT=0）；
  另一次跑到 `TestWireContentDelta_ConcurrentFlushNoLoss` 偶发 199/200 字符（既有并发用例在高负载下抖动，
  单跑 10 轮全绿，与本票改动无交集）。
- `go vet ./internal/core` → EXIT=0；`go test ./internal/api ./internal/workflow` → ok。
- 行尾：`task_store.go` 为 CRLF 存量文件，改动后已还原 CRLF，`git diff --numstat` 仅 **2 增 / 1 删**，无整文件 churn。

## 降级 / 未验项

- `-race` 未跑（原因见上，缺 cgo 工具链）。
- `go build ./...` 在本 worktree 报 `web/embed.go: pattern all:dist: no matching files found` ——
  前端未构建的既有前置条件，非本票代码问题；`internal` 测试二进制均正常编译。

## Watch outs（下游）

- 新增代码**不要**在 `Update` mutator 内调用任何 `TaskStore` 取锁方法（含 `Get`/`List`/`DepsSatisfied`）；
  需要读别的任务时用 `*Locked` 形式的直读 helper。
- `ErrNotPlanned` 只代表"没抢到"，不代表异常；日志级别别再改回 Warn。
- `Update` 的错误现在 `errors.Is(err, ErrTaskNotFound)` 成立，字符串仍是 `task not found: <id>`，旧日志检索不受影响。
