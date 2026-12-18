# pieqi 沙箱 MVP 监督审计记录

- 机制：每任务提交后由独立 supervisor subagent（新上下文、只读审计，不写业务代码/测试、不运行 git 写操作）复核；协调者将裁决原文落盘于此文件，并在 `docs/notes/sandbox-mvp-progress.md` 汇总。
- 计划版本：`pieqi 沙箱 MVP 执行计划（冻结版 · 2026-12-18）`

## 2026-12-18 任务 0.2（commit `a3fddc3`）

裁决：PASS

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）

一、提交范围与仓库状态
1. `git -C /d/code/go/pieqi-v5 show --stat a3fddc3`
   - `commit a3fddc3350726fa3b881568066f171cc9798d86d`
   - `refactor(agent): 抽出 Transport 接口与本地 stdio 传输`
   - 仅 5 个文件：`internal/agent/acp.go`、`internal/agent/acp_test.go`、`internal/agent/transport/local.go`、`internal/agent/transport/local_test.go`、`internal/agent/transport/transport.go`
   - `5 files changed, 465 insertions(+), 60 deletions(-)`
   - `git diff --name-only 9934fcb a3fddc3` 输出与上列 5 个文件完全一致。
2. 父提交关系：`git rev-list --parents -n 1 a3fddc3` → `a3fddc3... 9934fcb...`，单父提交，基于基线 9934fcb。
3. 无 push：`git branch -vv` 中 `sandbox-mvp/mvp` 无上游跟踪；`git branch -r --contains a3fddc3` 无输出；`git for-each-ref refs/remotes` 无 `sandbox-mvp` 引用。
4. 无无关文件入库：`git show a3fddc3:.tmp-g3c-optin-run` 报不存在；`git ls-tree -r --name-only a3fddc3 | grep -E 'tmp-g3c|sandbox-mvp-progress'` 无匹配；`git status --porcelain=v1` 仅 `?? .tmp-g3c-optin-run/` 与 `?? docs/notes/sandbox-mvp-progress.md`。
5. 无配置/服务改动：仅 internal/agent 下 5 个 Go 文件。

二、接口与代码语义复核
1. 接口定义（`internal/agent/transport/transport.go`）：Spec 第 16 行；Transport 第 38 行（io.ReadWriteCloser + Kill/Wait，注释明确 Close 仅关 I/O、幂等、打断阻塞读写、不杀进程）；HalfCloser 第 46 行；Factory 第 51 行；LocalFactory 第 55 行。
2. `LocalStdioTransport`（`internal/agent/transport/local.go`）：StartLocal 第 47 行使用调用方 lifeCtx、第 52 行 exechide.Command、Dir/Env/Stderr 映射；管道/启动失败清理第 63-84 行，ErrNotFound 原样返回第 75-77 行；Read/Write 第 89/93 行；CloseWrite 第 105 行仅关 stdin 并归一 os.ErrClosed；Close 第 113 行 closeOnce 关 I/O 不杀进程；Wait 第 136 行 waitOnce 缓存；Kill 第 146 行 killOnce + Wait 同步确认。
3. `acp.go` 迁移等价性：字段替换 acp.go:101-103；构造器默认 LocalFactory acp.go:268；startInternal acp.go:570-595 的 Spec 映射；ErrNotFound 提示保留 acp.go:585-591；Cursor 桥与 lockedWriter 保留 acp.go:600-605；watchExit acp.go:677-689；Close acp.go:1749-1782 顺序一致并补关闭 stdout。
4. 单测断言有效性：`TestClose_GracefulStdinEOF` 改由 LocalFactory 创建真实 node 子进程并断言 Wait==nil；`TestClose_IdempotentAndDoneSignal`、`TestClose_CancelsPendingPermission` 保留；`TestACPAgent_ProcessSurvivesCallerCtxCancel` 覆盖调用方 ctx 解耦；Cursor/workdir/ErrNotFound/exechide 用例通过；local_test.go 校验 Dir/Env/Stderr/半关闭/Kill/Wait 缓存。

三、测试独立复跑
1. `cd /d/code/go/pieqi-v5 && go test ./internal/agent/... -count=1`（未设置 GOTMPDIR）：
```
ok  	pieqi/internal/agent	11.024s
ok  	pieqi/internal/agent/claude	3.351s
ok  	pieqi/internal/agent/claude/bridge	2.827s
ok  	pieqi/internal/agent/transport	1.662s
exit=0
```
2. 关键用例 verbose 摘录：TestCursorExtBridge_InterceptsAskQuestion / TestStart_NonexistentCommandFails / TestStart_EmptyCommandFails / TestClose_IdempotentAndDoneSignal / TestClose_CancelsPendingPermission / TestClose_GracefulStdinEOF / TestACPAgent_ProcessSurvivesCallerCtxCancel / TestACPWorkDir_* / TestNewSession_SetsWorkDirBeforeSpawn 全部 PASS。
3. transport 包 4 项用例 PASS；`go test ./internal/exechide/...` 两项 PASS；`go vet ./internal/agent/...` exit=0。

发现的问题/风险（非阻塞）：
1. LocalStdioTransport.Kill 内部同步 Wait（local.go:146-156）；0.3/1.3 需明确 Kill 超时语义或在 Close 侧加整体 deadline。
2. `TestLocalTransport_CloseUnblocksReadAndIsIdempotent` 名称含 idempotent 但只 Close 一次；幂等由另一用例两次 Close 覆盖。
3. Close 先于 CloseWrite 且 stdin.Close 返回非 ErrClosed 时错误只留在 Close 返回值，属极端边界，ACP 路径不触发。
