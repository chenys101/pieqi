# pieqi 沙箱 MVP 监督审计记录

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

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

## 2026-12-18 任务 0.3（commit `1fd23b3`）

裁决：PASS（附带环境限制说明：-race 因本机无 C 编译器无法运行；已独立核实该环境事实，不视为阻塞）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）
1. 提交范围：`git show --stat 1fd23b3` 仅 `M internal/agent/acp.go`、`A internal/agent/acp_close_bounded_test.go`（2 files, +274/-6）；父提交实际为 `66c1b29`（a3fddc3 与 1fd23b3 之间仅 846e84d/66c1b29 两个纯 docs 提交）；无 push、无服务/配置改动；未跟踪 `.tmp-g3c-optin-run/` 未入库；`grep -rn "a\.cmd\b\|a\.stdin\b" internal/agent/` 无残留。
2. Close 实现：`acp.go:1734-1739` 定义 closeSessionWait=3s / closeGracefulWait=5s；`acp.go:1749` Close 幂等；CloseSession goroutine+有界 select 在 `acp.go:1754-1775`（timer 排空正确）；HalfCloser→CloseWrite/Close 在 `acp.go:1778-1784`；等 done/Kill/有界等待在 `acp.go:1786-1803`；最终 tr.Close 在 `acp.go:1805`；init/auth 失败均调用 `a.Close(ctx)`（acp.go:632-636、660-663），因 started=false 跳过 CloseSession 直接释放 transport。
3. 测试真实性：`TestClose_BoundedWhenWriteBlocked`（acp_close_bounded_test.go:98）真实阻塞 Write 并断言 writeStarted、elapsed≤3s+500ms、CloseWrite 调用、Done 关闭、二次 Close 幂等，实测 3.02s；`TestClose_ConcurrentIdempotent` 8 goroutine 并发 Close；`TestStart_InitFailureReleasesTransport` 验证 init 失败释放 transport。
4. 独立复跑（未加 GOTMPDIR）：`go test ./internal/agent/... -count=1` → agent 14.144s / claude 3.615s / claude/bridge 3.055s / transport 1.775s，exit 0；定向 verbose 全 PASS；`go vet ./internal/agent/...` 无输出。
5. -race 环境核实：`which gcc; which clang; which cc` 均无；`go env CGO_ENABLED CC` 为 0/gcc；`CGO_ENABLED=1 go test -race ...` 报 `cgo: C compiler "gcc" not found`，exit 1。判定属实，不阻塞；保留为遗留验证项。

发现的问题/风险（非阻塞）：
1) 本机无法执行 -race，需在具备 gcc/clang 的环境补跑；
2) auth 失败释放 transport 复用 Close 路径，缺独立单测；
3) 若传输不遵守“Close 解除挂起 Write”契约，CloseSession goroutine 可能滞留至该调用返回（每次 Close 至多 1 个，Close 本身仍 ≤3s 返回）；
4) 任务描述父提交 a3fddc3 与 git 实际父提交 66c1b29 的差异仅纯 docs 提交，不影响范围审计。

## 2026-12-18 任务 0.4 + Phase 0 全门禁 G0（commit `ccc0f76`，含 `a4cf147`）

裁决：PASS（可进入 Phase 1；-race 仍受本机无 C 编译器限制，沿用前序结论为非阻塞遗留验证项）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）
1. 范围：`git log --oneline 9934fcb..HEAD` 包含 0.2–0.4 代码与 docs；`git show --stat a4cf147` 仅 `internal/agent/transport/local_test.go`（+6/-2）；`git show --stat ccc0f76` 10 个文件全部为 0.4 seam/Attempt/Factory/测试；`git diff 9934fcb..HEAD -- internal/config config.yaml config.example.yaml cmd/ services/ web/` 为空；无 push（分支无 upstream、`branch -r --contains HEAD` 空）；未跟踪 `.tmp-g3c-optin-run/` 未入库。
2. 实现复核：
   - `acp.go:250-260` NewACPAgent 变参 Factory 默认 LocalFactory，显式 nil 回退；`acp.go:585-588` startInternal 再次回退；`acp.go:274` 写入。
   - Attempt 链路：`adapter.go:150-153` SessionConfig.Attempt；`core/task_runner.go:1603-1608` EffectiveAttempt；`sessionadapter.go:91` OpenParams；`session.go:160-163`；`provider.go:401-403`；`acp.go:729-733` 归一 0→1；`acp.go:576-584` Spec.TaskID/Attempt；`transport/transport.go:27-31` 字段定义。
   - ManagerConfig.TransportFactory：`manager.go:54-56`、`129-131`、`341-349`；`sessionadapter.go:460-465`、`480-489`；`sessionadapter.go:91`；`provider.go:402`。
   - 沙箱 fail-closed：`manager.go:279-297` 在 `cfg.Sandbox` 时直接返回 perr，不回退 PrintAgent；非沙箱保持原 fallback。
3. 测试真实性：`transport_seam_test.go:20-33` 默认 local；`:35-92` factory 被调用并断言 Spec.Command/Args/Dir/Env/TaskID/Attempt/Stderr 与 Attempt 缺省归一；`:122-150` 沙箱失败返回 sentinel、adapter nil、fellBack false、无 session；`:152-178` OpenParams 透传 Attempt/Factory；`:180-215` 两种 session manager 透传 Factory。
4. 独立复跑（未加 GOTMPDIR）：`go test ./internal/agent/... -count=1` → agent 14.228s / claude 3.561s / bridge 2.903s / transport 1.718s，EXIT=0；`go test ./internal/core/... -count=1` → `ok pieqi/internal/core 183.843s`，EXIT=0；`go test ./internal/sandbox/... -count=1` → `ok pieqi/internal/sandbox 15.492s`，EXIT=0；`go vet ./internal/agent/... ./internal/core/...` 无输出；关键用例 verbose 全 PASS；`TestSandboxCleanupOrder_*` 10 项全 PASS；exechide 两项 PASS。
5. -race 环境复核：`go env CGO_ENABLED CC` → 0/gcc；gcc/clang/cc 均无；`CGO_ENABLED=1 go test -race ...` 报 `cgo: C compiler "gcc" not found`，exit 1；沿用非阻塞遗留项。
6. 残留：`git status --porcelain=v1` 仅 `?? .tmp-g3c-optin-run/`；无新增临时文件/测试进程残留；未运行真机探针。

发现的问题/风险（非阻塞）：
1. -race 无法本机执行，列为遗留验证项；
2. 绕过 NewSession 直接 Start 时 Spec.Attempt 可能为 0，建议 Phase 1 防御性归一；
3. 缺 TaskRunner→SessionConfig.Attempt 的直接单测（由 core 全量测试与代码审查覆盖）；
4. PrintAgent 暂不消费 Attempt；
5. `TestManagerConfig_TransportFactoryUsed` else 分支偏宽，后续可收紧；
6. NewACPAgent 变参多 factory 只取第一个，轻微 API 歧义。

## 2026-12-18 任务 1.1（commit `71a7886` + `a4fb3cc`）

裁决：PASS（附明确验收缺口与后续强制复验项；不判 REJECT/BLOCKED）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）
1. 范围：`git show --stat 71a7886` 仅 6 个 `internal/sandbox/pipe/` 新文件；`git show --stat a4fb3cc` 仅 `server_windows_test.go` +38；中间 dd8526b/2caf453 仅 docs；无 push/配置/服务改动；未跟踪 `.tmp-g3c-optin-run/` 未入库。
2. 实现：`win32_windows.go:28-43` 常量正确（PIPE_ACCESS_OUTBOUND=0x2、FIRST_PIPE_INSTANCE=0x80000、REJECT_REMOTE_CLIENTS=0x8）；`server_windows.go:69-92` 创建参数与失败释放 SD；`server.go:178-196` SDDL；`server.go:169-176` 128-bit 随机名；`server_windows.go:98-155` overlapped Connect + 535 + ERROR_IO_PENDING + CancelIoEx 超时 + Disconnect 复用；`server_windows.go:167-177` Disconnect 容忍 233；`server_windows.go:179-247` WriteContext 完整写循环/取消/事件释放；`server_windows.go:249-265` Close 释放 handle+SD。
3. 实际 DACL：`server_windows_test.go:227` GetSecurityInfo 实测 SDDL `D:P(A;;FA;;;BA)(A;;FA;;;S-1-5-21-...-1001)(A;;FR;;;S-1-5-21-...-4242)`；断言 BA/user FA、沙箱只读 FR/GR、沙箱无 FA/GA。
4. 独立复跑（未加 GOTMPDIR）：`go test ./internal/sandbox/pipe -count=3 -v` 每轮 10 项全 PASS，`ok pieqi/internal/sandbox/pipe 2.053s`，exit 0；`go vet ./internal/sandbox/pipe/...` 无输出；`gofmt -l` 无输出。
5. 验收缺口：真机连通用当前用户（FA）客户端；实际 DACL 已实测含沙箱只读 ACE，但尚未用真实沙箱令牌客户端读取。判定可由 DACL 实测 + 后续 1.3/3.2 真机探针强制补齐，不阻塞 1.1。

发现的问题/风险（非阻塞）：
1. 真实沙箱令牌 GR/FR 客户端端到端读取须在 Phase 1.3/3.2 真机探针补齐（并断言 GENERIC_WRITE 被拒），G2/G4 关闭前记录；
2. Server.Close 与在途 Connect/writeOnce 对 b.handle 存在并发关闭竞态风险（1.3 需同步/CancelIoEx 后再关闭）；
3. 非 Windows stub canonicalSID 未校验 SID 语法，跨平台跑 server_test 会失败；
4. 抢占拒绝测试对错误类别仅 log；ActualPipeDACL 断言偏宽；WriteContext 真机取消未覆盖阻塞写；
5. PIPE_REJECT_REMOTE_CLIENTS/未授权 SID 仅间接覆盖；
6. BuildSDDL 未拒绝沙箱 SID 等于当前用户/BA/宽泛主体，建议配置层防御。

## 2026-12-18 任务 1.3（commit `16c2697`）

裁决：PASS（附非阻塞风险；满足 1.3 交付与 transport 相关真机门 G1/G2/部分 G3，真实 CodeBuddy ACP initialize 归 3.2）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）
1. 范围：`git show --stat 16c2697` 11 个文件全部在 pipe/agent 测试范围；3565dec 仅台账；无 push/配置/服务改动；`.tmp-g3c-optin-run/` 未入库。
2. 清理：`ls /d/pieqi/data/.mvp-probe` 不存在；无 pipe-helper/srt-win 残留进程；`srt-win status` persistent/profile=none。
3. 独立复跑（未加 GOTMPDIR）：`go test ./internal/agent ./internal/sandbox/pipe -count=3 -timeout 60s` → agent 33.957s / pipe 4.218s 全绿；`go vet` 无输出；`gofmt -l` 无输出；定向 11 项 transport/identity 单测与 `TestClose_NonHalfCloserSkipsGracefulWait` PASS。
4. 语义：`transport.go:56-114` buildExecArgs 满足冻结命令并采用分 token 传参规避 shell /c 的 MSVC 转义问题；写前校验链（Start 等 WaitForClient→verified、Write 检查 verified、Server.WriteContext connected+ioMu）；Close/CloseWrite/Kill/Wait 与 Start 失败清理在 `transport.go:278-368`；killtree `killtree_windows.go:18-125` 创建时间比对防 PID 复用；`identity_windows.go:84-162` NtQuerySystemInformation 布局偏移核对正确（x64），优先 NtQuery 解决沙箱进程 OpenProcess 拒绝问题；`identity.go:115-119` fail-open 修复与单测 PASS。
5. 真实探针：实现者记录 `PIEQI_MVP_REAL_PIPE=1` 下 echo 往返与 Kill 树探针 PASS（0.77s、无 helper 残留），结合门控测试代码与 fake 单测，满足 G1/G2/部分 G3；CodeBuddy ACP initialize 归 3.2。

发现的问题/风险（非阻塞）：
1. killProcessTree 只接收 PID 未传 root 期望创建时间，极端 PID 复用窗口/root 先退出时可能误杀或无法回收孤儿；
2. Kill 在 KillTree 失败后仍无条件 Wait，可能阻塞而非有界返回；
3. Server.WriteContext 在 ioMu 内无锁读 s.closed 与 Close 写构成数据竞争（无 use-after-close）；
4. TestClose_NonHalfCloserSkipsGracefulWait 预置 markDone，未真正测时长路径；
5. 路径含 shell 元字符（&/^/%）且无空格时边缘风险；
6. systemProcessInformation 为 64 位布局假设（目标 x64 可接受）；
7. Start select 同时就绪时可能先选 client 未再检查退出（概率极低）。

## 2026-12-18 任务 1.2（commit `70ddd11`）

裁决：PASS

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）
1. 范围：`git show --stat 70ddd11` 仅新增 `internal/sandbox/pipe/identity*` 5 文件（+565）；无配置/服务改动；无 push；`.tmp-g3c-optin-run/` 未入库；`gofmt -l` 无输出。
2. 语义：`server_windows.go:157-165` GetNamedPipeClientProcessId；`identity_windows.go:27-58` Toolhelp32 快照；`:60-74` GetProcessTimes 创建时间；`identity.go:91-128` PPID 链上溯命中 root；`:105-113` 创建时间不早于 BrokerStart-2s；`:115-124` RootCreationTimes 偏差 >2s 拒 PID 复用；`:75-86` 过滤无效 root；失败仅 `server.go:110-114` Disconnect + continue，无杀进程调用；`identity.go:45-55` 每次 Verify 取新鲜快照。
3. 测试：`identity_test.go` 覆盖后代/非后代/PID 复用/早于 broker/缺时间/环/深度/无效输入/新鲜快照；`identity_windows_test.go:64-112` 真实 attacker 拒绝且 holder OpenProcess 存活，`:114-162` 合法子进程经真实 Toolhelp32+创建时间链接受并读写 hello。
4. 独立复跑：`go test ./internal/sandbox/pipe -count=3 -timeout 60s` → `ok 4.579s`；`go vet` 无输出；定向 9 项 identity 单测 + 2 项真机测试全 PASS。
5. 验收判断：合法子进程连接接受已满足；真实 shell/node ACP initialize 归 1.3/3.2 强制门，不阻塞 1.2。

发现的问题/风险（非阻塞）：
1. attacker 真机测试拒绝原因落在创建时间/非后代分支之一，未观测具体分支（fake 覆盖非后代）；
2. RootCreationTimes 缺时间 fail-open 边界（已在 1.3 `16c2697` 修复并补测）；
3. RootCreationTimes 可选/2s 容差，1.3 需同时设 BrokerStart+RootCreationTimes（已做）；
4. GetProcessTimes 与 CIM 创建时间瞬时等价（已在 1.3 用 NtQuerySystemInformation 解决沙箱进程 OpenProcess 拒绝）；
5. Write 前强制依赖调用顺序（1.3 已在 Server.WriteContext 加 connected 守卫与 verified 检查）；
6. 真实沙箱令牌 OpenProcess 可达性（1.3 已用 NtQuerySystemInformation 实测通过）；
7. 快照枚举成本/原子性（非阻塞）。

## 2026-12-18 任务 1.4 终态（commit `f42c7d6`，基于 `82f5c93`）+ Phase 1 全门禁

裁决：PASS（1.4 终态通过；允许进入 Phase 2；G3 必须标 PARTIAL/blocked-to-3.2，G4 未关闭项继续挂账）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）
1. 范围：`git show --stat f42c7d6` 仅 `internal/core/task_runner.go`（CopyHostCodeBuddyConfig 门控为 task.Agent==AgentCodebuddy）与 `internal/core/sandbox_private_config_mvp_test.go`（+32）；1.4 合并范围仅 6 文件；无 push/配置/服务改动；`.tmp-g3c-optin-run/` 未入库；宿主 auth 原件 mtime 未变（只读拷贝）。
2. 1.4 语义：门控 `task_runner.go:1560`；`env.go:294-319` 三项拷贝同块；`env.go:42/279` COMSPEC/PIEQI_TASK_ID；`env.go:271-278` TEMP/TMP/APPDATA/LOCALAPPDATA 在 privateRoot 下；`api/tasks.go:688` 删除时调用 `DestroySandboxTaskPrivateConfig`；`task_runner.go:2058-2068` 仅沙箱任务删除私有根；`env.go:383-392` RemoveAll 幂等；`acp_cursor.go:171-226` 通用 authenticate 仅 env_var 跳过 iOA；无凭据日志。
3. 独立复跑：`go test ./internal/sandbox ./internal/agent/... -count=1` → sandbox 15.375s / agent 13.475s / claude 3.022s / bridge 2.354s / transport 1.497s 全绿；core 定向（含 10 项清理顺序）2.029s 全绿；`go vet` 无输出；`TestAPI_DeleteTask` PASS。
4. Phase 1 门禁表：
   - G1 Transport 契约：PASS（local/acp bounded/并发幂等/非 HalfCloser 单测 + 1.3 真实 Kill 树探针）
   - G2 沙箱管道：PASS（OUTBOUND/实际 DACL FR/单实例/超时取消复用/身份链+创建时间/写前校验/拒绝重连单测与 1.3 真实探针）
   - G3 ACP 全流程：PARTIAL / blocked-to-3.2（真实 CodeBuddy initialize/session/new/prompt 未执行；仅真实 srt-win echo/Kill）
   - G4 安全边界：PARTIAL / PENDING（已关闭管道 DACL/身份校验；越界写/deny/SecretDeny/外连/同仓锁等在 Phase 2/3）
5. 是否进入 Phase 2：允许；依赖 1.3/1.4 已具备；G3/G4 不得在收口前标 PASS。

发现的问题/风险（非阻塞）：
1. core 新单测未覆盖 USERPROFILE/CODEBUDDY_CONFIG_DIR，codebuddy 分支仍读真实宿主 models/settings 到 t.TempDir（只读、随 TempDir 清理）；建议补齐三项断言；
2. `env.go:63` 注释仍写核心生产传 true，与按 agent 门控不一致；
3. iOA 跳过测试名偏强（通用 env_var 规则）；
4. auth 副本仅在显式 DELETE 任务时删除，终态保留至任务删除；
5. 真实探针本轮因 gate 环境变量未设 SKIP，依据 1.3 监督记录。

## 2026-12-18 任务 2.1+2.2（commit `673c491`，含台账提交 `d1f3e29`）

裁决：**REJECT**（2.1/2.2 主路径大体落地，但存在可复现的布局字段/overlay 根不一致边界缺陷与关键安全分支零单测；修复并补齐断言后需复验 2.1+2.2，暂不允许进入 2.3）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）

一、提交范围与红线
1. `git show --stat 673c491`：12 files changed, 990 insertions(+), 3 deletions(-)；`git diff --name-only 43d8cc4 673c491` 输出与 12 个文件一致：`internal/api/tasks.go`、`internal/core/{sandbox_layout.go,sandbox_layout_test.go,sandbox_prod_wiring.go,task_runner.go}`、`internal/model/task.go`、`internal/sandbox/{lease_plan.go,runtime_os.go,secret.go,shared_roots.go,write_overlay.go,write_overlay_test.go}`。
2. `git show --name-only d1f3e29` 仅 `docs/notes/sandbox-mvp-progress.md`；`git rev-list --parents -n 1 673c491` → `673c491... 43d8cc4...`（单父提交）；`d1f3e29` 父提交 `673c491`。
3. 无 push：`git branch -vv | grep "^\*"` → `* sandbox-mvp/mvp d1f3e29 docs(sandbox): 记录 2.1+2.2 提交待审`（无 upstream）；`git branch -r --contains 673c491` 空、`rc=0`；`git ls-remote --heads origin sandbox-mvp/mvp` 空、`rc=0`。
4. 无配置/服务改动：`git diff 43d8cc4 673c491 -- internal/config config.yaml config.example.yaml cmd/ services/ web/ | wc -c` → `0`。
5. 无无关文件入库：`git status --porcelain=v1` → 仅 `?? .tmp-g3c-optin-run/`；`git cat-file -e 673c491:.tmp-g3c-optin-run` → `fatal: path '.tmp-g3c-optin-run' exists on disk, but not in '673c491'`（`rc=128`）；本次审计未动业务代码/测试、未运行 git 写操作、未启停/访问 3000/3001、未改 `D:\pieqi` 配置；`test -e /d/pieqi/data/.mvp-probe` → `absent`；审计结束后 `git status --porcelain=v1` 仅新增本监督文档修改（不提交）。
6. `git show --check 673c491` → `check_rc=0`；`gofmt -l`（12 个改动 Go 文件）无输出、`gofmt_rc=0`。

二、2.1 语义复核
通过项：
1. 项目根 overlay 8 项与计划一致：`internal/sandbox/write_overlay.go:65-86`（`.git/config`、`hooks`、`info`、`objects/info`、`modules`、`worktrees`、`config.worktree`、`<repo>/.worktrees`）；`DenySpecs` 仅 `DenyWrite=true`（`:225-231`）。
2. worktree overlay 5 项与计划一致：`write_overlay.go:91-123`（`wt/.git`、`commonDir/objects/info`、`gitdir/commondir`、`gitdir/gitdir`、`gitdir/config.worktree`），`commondir` 解析 `:100-110`；有效指针解析/结构校验 `:127-184`。
3. 占位预建不覆盖已有文件：`EnsurePlaceholders` 对已存在路径只校验类型不写入（`write_overlay.go:189-222`）；单测 `TestProjectRootOverlay_*`/`TestWorktreeOverlay_*` 断言已有 `.git/config` 与 `wt/.git` 指针内容不变，`PASS`。
4. `PlanLeaseForTask` 自动附加 overlay 且只对 git 仓库项目根/worktree 布局应用（`lease_plan.go:182-211`），策略 `Layout` 回调 `sandbox_prod_wiring.go:697-699`；`MaterializeTaskLease` 同步叠加（`sandbox_prod_wiring.go:756-783`）。
5. `CheckGrant` 对 overlay deny-write 增加例外：祖先授权放行、等于/位于 deny 路径仍拒绝（`secret.go:788-807`，`pathWithin(child, root)` 见 `resolve.go:377-389`）；非 overlay secret deny 仍走 `resolvedIntersectsDenyTarget`（`:809-816`）。
6. 共享根：`SharedRootsForRepo` 返回 `.git/objects`、`.git/refs/heads/task`（任务分支 `refs/heads/task/<id>` 父目录，见 `internal/core/host_git.go:147-160,194-204`）、`.git/logs/refs/heads/task`（`shared_roots.go:19-30`）；ledger 读写与原子 rename（`:44-86`）；repo 首次每根 `GrantWrite` 后记 ledger、失败可重试（`:91-143`）；真实后端 `GrantWrite` 走 `srt-win acl grant --persistent`（`acl.go:511-518`）。`ensureSharedRoots` 在物化/重放后调用（`sandbox_prod_wiring.go:793-795,807-809`），不进入 `LeasePlan.Grants`（由 `WriteRoots` 决定 grants；单测断言 3 个 grant 不含共享根）；任务清理 `RevokeTask` 只按租约 principal/path 回收（`lease_apply.go:383-455`），共享根 principal `shared-root:<repo>` 不在其中（单测 `TestSharedRootLedger_GrantsOnceAndNotForgottenByTaskCleanup` 验证）。
7. `runtime_os.go:1-5` 仅 Windows 小写 key 辅助；无平台破坏。

三、2.2 语义复核
通过项：
1. model/API：`model/task.go:464` 新增 `Worktree bool`；`api/tasks.go:42-43` 请求字段，`:138-141` 默认 `WorktreePath=ProjectPath`、`worktree=true` 留空交 runner 创建，`:160` 落库；持久化整任务 JSON（`internal/store/sqlite/tasks.go:16,113`），字段可落库。
2. 布局判定：`sandboxRequiresWorktree`（`sandbox_layout.go:26-34`）= 沙箱 &&（非元需求交付任务 || `task.Worktree`）；`sandboxTaskLayout` 预检允许 pre-worktree 空路径、worktree 存在时要求非项目根且有效 gitdir 指针（`:41-65`）。
3. 双门调用存在：`EnsureTaskReady` 先跑 `sandboxTaskLayout(task, true)`（`sandbox_prod_wiring.go:886-892`）；`ensureTaskWorktree` 开头强制 worktree/`use_worktrees=false` fail-closed、等于项目根拒绝（`task_runner.go:380-390`），创建/更新后再 `sameLayoutPath` + `ValidateWorktreeGitDirPointer`（`:445-453`）；`sandbox_worktree_required` 错误码贯穿 `LayoutError`。
4. 元任务判定 `IsMetaRequirementTask`（`requirement_suggest.go:387-389`，覆盖 `[split]`/`[ac]`/`[plan]`）不误拦；非沙箱任务 `IsSandbox()` 为 false 直接跳过布局/物化（`sandbox_prod_wiring.go:717-718,844-845`）。
5. 单测 `TestSandboxTaskLayout_*`、`TestSandboxAutoLease_*` 通过。

发现的问题/必须修复：

1) **（阻塞）`worktree=true` 单任务在 Attempt+1 丢失 Worktree 字段，并与 overlay 根选择冲突**
   - `internal/core/attempt.go:267-272`：当源任务 `WorktreePath != ProjectPath` 时新 Attempt 将 `WorktreePath` 置空；`:277-304` 构造 `model.Task` 时未复制 `Worktree: src.Worktree`。
   - 结果 A：`use_worktrees=true` 时 runner 仍为单任务新建 worktree（新 `WorktreePath` 与 `ProjectPath` 不同），但 `sandboxTaskLayout` 因 `task.Worktree==false` 返回 `LayoutProjectRoot`（`sandbox_layout.go:45-65`）；`MaterializeTaskLease` 以 `ProjectPath/.git` 判断启用 overlay（`sandbox_prod_wiring.go:768-777`、`lease_plan.go:195-205`），而 `OverlayForTask` 在 `LayoutProjectRoot` 下优先取 `task.WorktreePath` 作为 overlay 根（`write_overlay.go:241-245`）→ 对 `wt/.git`（文件）生成 `wt/.git/config` 等占位，`EnsurePlaceholders` 对 `wt/.git` 下路径 stat/MkdirAll 失败（`write_overlay.go:191-212`），任务 fail-closed 但合法重试路径被破坏；更严重的是若该路径下恰好存在同名占位，deny overlay 会落到错误目录而非仓库 `.git`。
   - 结果 B：`use_worktrees=false` 时新 Attempt 回落 `WorktreePath=ProjectPath`（`task_runner.go:408-415`），`worktree=true` 要求被静默降级为项目根布局（相对请求 fail-open）。
   - 必须：在 `buildNextAttemptTask` 传播 `Worktree`（并检查其它 Task 复制/派生点）；同时统一 `OverlayForTask` 与 `applyOverlay` 的根来源：`LayoutProjectRoot` 必须使用 `ProjectPath`（或在 `sandboxTaskLayout` 将 `WorktreePath` 与 `ProjectPath` 不同的沙箱任务判为 worktree/拒绝），避免 overlay 与实际写根/检测目录不一致；补 Attempt+1 与 `WorktreePath != ProjectPath` 单测。

2) **（阻塞）关键安全分支与生产接入路径零单测**
   - `secret.go:788-807` 新增的 overlay `CheckGrant` 放行分支无任何测试：`grep -rn "overlayDenyReason\|sandbox_overlay_deny" internal/sandbox/*_test.go internal/core/*_test.go internal/api/*_test.go` 仅命中 `write_overlay_test.go:218`（检查 DenySpecs 的 Reason 字段），未覆盖 CheckGrant 的「祖先授权允许 / 等值或子路径授权拒绝 / 非 overlay deny 祖先仍拒绝」。
   - 现有 `internal/core/sandbox_auto_lease_test.go`（如 `:50-53`、`:542-546`、`:600-604`）及 wiring 系列测试使用无 `.git` 的 `t.TempDir()`，`grep -rn "\.git" internal/core/sandbox_auto_lease_test.go internal/core/sandbox_prod_wiring_test.go ...` 无命中；因此 `MaterializeTaskLease` 的 overlay 物化、占位、共享根 ledger/核销在 `SandboxRuntime` 集成层完全未被单测执行。
   - 2.2 的 API `worktree=true` 落库（`api/tasks.go:138-160`）无测试；`EnsureTaskReady` 布局预检、`ensureTaskWorktree` 有效/非法 gitdir 指针与「WorktreePath 已存在目录」分支无测试（新测试仅覆盖 `sandboxTaskLayout` 直调与 `use_worktrees=false` 拒绝，`sandbox_layout_test.go:83-85`）。
   - 必须补：CheckGrant overlay 三分支（含真实 SecretDenyManager 引用计数/撤销路径）；带 `.git` 仓库的 `MaterializeTaskLease` 单测（8/5 deny specs 落地、占位创建且既有文件不覆盖、共享根不在 `PlanForTask`/`AttemptRegistry` claims、`CleanupTask` 后共享根 principal/claim 不被 forget）；API create `worktree=true` 断言 `WorktreePath==""` 且 `Worktree=true`；`EnsureTaskReady`/`ensureTaskWorktree` 的拒绝与通过路径断言；Attempt+1 传播 `Worktree` 断言。

3) 非阻塞风险/缺口（修复项一并处理或明确挂账）
   - `ensureTaskWorktree` 对已存在 WorktreePath 目录提前 `return task,nil`（`task_runner.go:391-394`），跳过 `ValidateWorktreeGitDirPointer`（`:445-453`）；当前依赖后续 `MaterializeTaskLease` 的 `sandboxTaskLayout(task,false)` 兜底，建议在提前返回前也校验，避免依赖调用顺序/单测遗漏。
   - `WorktreeOverlay(worktreePath, repoRoot)` 的 `repoRoot` 参数未使用（`write_overlay.go:91`），包含性校验只在独立 `ValidateWorktreeGitDirPointer` 中；`PlanLeaseForTask` 未传 `policy.Layout` 的 fallback 路径（`lease_plan.go:188-190`）可能绕过 gitdir 归属校验；`ValidateWorktreeGitDirPointer` 在 `repoRoot==""` 时直接放行（`write_overlay.go:170-172`），依赖调用方非空 ProjectPath。
   - `PlanLeaseForTask` 在规划阶段调用 `EnsurePlaceholders` 产生宿主机目录/文件副作用（`lease_plan.go:206-210`），且发生在 `ResolveTargets` 校验之前；校验失败会遗留占位。
   - `SharedRootLedger` 每次 Materialize 重新 `OpenSharedRootLedger` 读写同路径 `.tmp`（`shared_roots.go:69-85`），并发任务同仓物化时无跨实例锁/文件锁，存在 `.tmp` 竞争与重复 grant（fail-closed 但可能间歇失败）；ledger key 仅 repo 不含 sandbox SID，SID 变更后旧 ledger 会跳过重新授权；grant 中途失败时未持久化前面已成功项（内存记录不回写）。
   - 真实 OS ACL 顺序未验证：`MaterializeTaskLease` 先 `ApplyPlanWithSecrets`（deny 盖章）再 `ensureSharedRoots` 对 `.git/objects` 等执行 persistent `acl grant`（`sandbox_prod_wiring.go:789-809`），必须由 3.2 真机门确认父目录 persistent grant 不会覆盖/削弱 `.git/objects/info` 的 deny ACE，并确认越界写/`.git` 保护/共享根 git 工作流与 `acl forget` 行为。
   - 真机验收缺口（按冻结计划允许留 3.2）：项目根/worktree 两布局真实 ACL 写越界拒、git 工作流、共享根首次持久 grant 与清理不 forget、需求交付任务无 worktree 端到端拒、API worktree=true 两布局端到端；本任务现仅为单测与代码复核，G4/G6 真机项仍未关闭。

四、测试独立复跑（未设置 GOTMPDIR；在 `/d/code/go/pieqi-v5` 内）
1. `go test ./internal/sandbox/... -count=1`：
```
ok  	pieqi/internal/sandbox	14.424s
ok  	pieqi/internal/sandbox/pipe	2.631s
```
exit=0。
2. 新单测 verbose：`go test ./internal/sandbox -run "TestProjectRootOverlay|TestWorktreeOverlay|TestSharedRootLedger|TestPlanLeaseForTask_AppliesProjectOverlay" -count=1 -v` → 4 项全部 PASS（`ok pieqi/internal/sandbox 0.562s`，exit=0）。
3. `go test ./internal/core -run "TestSandboxTaskLayout|TestSandboxAutoLease" -count=1 -v` → 8 项（含子测试）全部 PASS（`ok pieqi/internal/core 3.839s`，exit=0）。
4. `go test ./internal/api -run "TestAPI_CreateTask|TestCreateTask" -count=1 -v` → 全部 PASS（`ok pieqi/internal/api 0.874s`，exit=0）。
5. `go vet ./internal/sandbox/... ./internal/core/... ./internal/api/... ./internal/model/...` 无输出；`gofmt -l` 改动文件无输出。

五、结论
- 2.1/2.2 的代码骨架、8/5 deny 项、占位不覆盖、共享根 ledger + 不纳入 LeasePlan、布局预检与指纹校验主逻辑方向符合计划，且现有/新增单测均绿；但上述问题 1（布局字段/overlay 根不一致，真实可由 worktree=true 单任务 Attempt+1 触发）与问题 2（安全分支与生产集成路径零单测）不满足本任务验收门与「默认不信」复核要求。
- 裁决维持 **REJECT**；必须修复问题 1、补齐问题 2 的断言并重跑 `go test ./internal/sandbox/... ./internal/core/...` 相关集合与 `go vet`，提交新 commit 后重新审计；通过前不进入 2.3。真机门（G4/G6 及共享根/ACL 顺序/清理）继续挂账 3.2，不得在台账标 PASS。

## 2026-12-18 任务 2.1+2.2 复审（commit a2df109）

裁决：**PASS**（首审两项必须修复问题均已真实修复并有有效断言；允许进入 2.3。真机门 G4/G6、共享根/ACL 顺序/清理继续挂账 3.2，不得据此在台账把真机项标 PASS）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号）

一、提交范围与红线
1. 历史：`git log --oneline --decorate --graph -8` → `* 02145d3 (HEAD -> sandbox-mvp/mvp) docs(sandbox): 记录 2.1/2.2 修复提交待复审` / `* a2df109 fix(sandbox): 修复 Attempt+1 Worktree 传播与 overlay 根一致性并补集成测试` / `* 1a7cd6c docs(sandbox): 记录 2.1/2.2 首审 REJECT 与必须修复项` / `* d1f3e29` / `* 673c491`。`git rev-list --parents -n 1 a2df109` → `a2df1098c6a9ec2b6abcbe18882054ec2c63bfec 1a7cd6c88183ffdae6cb044615c75ca055d4e327`（实际父提交为 1a7cd6c；02145d3 是其后的仅台账文档提交，`git show --stat --oneline 02145d3` 仅 `docs/notes/sandbox-mvp-progress.md | 5 +++--`，无代码改动）。`git diff --name-only 673c491 a2df109` 相对首审 commit 仅新增/改动：监督/台账 2 文档 + 本修复的 10 个 Go 文件。
2. `git show --stat a2df109`：`10 files changed, 641 insertions(+), 8 deletions(-)`；`git show --numstat a2df109` 逐项：`internal/api/tasks_worktree_test.go 72/0`、`internal/core/attempt.go 1/0`、`internal/core/attempt_test.go 48/0`、`internal/core/sandbox_layout.go 20/3`、`internal/core/sandbox_layout_test.go 39/0`、`internal/core/sandbox_overlay_integration_test.go 351/0`、`internal/core/task_runner.go 5/0`、`internal/sandbox/lease_plan.go 5/2`、`internal/sandbox/write_overlay.go 5/3`、`internal/sandbox/write_overlay_test.go 95/0`。
3. 无配置/服务改动：`git diff --name-only a2df109^ a2df109 -- internal/config config.yaml config.example.yaml cmd services web | wc -c` → `0`。
4. 无无关文件入库：`git status --porcelain=v1` → 仅 `?? .tmp-g3c-optin-run/`；`git cat-file -e a2df109:.tmp-g3c-optin-run` → `fatal: path '.tmp-g3c-optin-run' exists on disk, but not in 'a2df109'`（rc=128）。`test -e /d/pieqi/data/.mvp-probe` → `absent`。
5. 无 push：`git branch -vv | grep '^\*'` → `* sandbox-mvp/mvp 02145d3 ...`（无 upstream）；`git rev-parse --abbrev-ref --symbolic-full-name '@{u}'` → `fatal: no upstream configured for branch 'sandbox-mvp/mvp'`（rc=128）；`git branch -r --contains a2df109` 空、rc=0；`git ls-remote --heads origin sandbox-mvp/mvp` 空、rc=0（`origin https://github.com/chenys101/pieqi.git`）。
6. `git show --check a2df109` → 无输出、CHECK_RC=0。本次复审只读业务代码/测试，未运行 git 写操作，未启停/访问服务，未改 `D:\pieqi` 配置，未杀进程；唯一写入为本监督记录追加。

二、上轮必须修复项逐条核对
1) 问题 1（Attempt+1 Worktree 字段/use_worktrees=false fail-closed/overlay 根一致性）——**已修复**
   - `internal/core/attempt.go:286-287`：`WorktreePath: worktreePath` 后新增 `Worktree: src.Worktree`；`worktreePath` 仅在源路径等于 ProjectPath 时保留（`:266-270`），worktree 源路径重置为 `""` 交新 Attempt 重建。检查全部非测试 `model.Task{` 构造点（`bot_flow.go:220`、`plan_materialize.go:96`、`requirement_acceptance_draft.go:102`、`requirement_confirm.go:400`、`requirement_issue.go:512/641`、`requirement_plan_session.go:193`、`requirement_suggest.go:109`、`api/tasks.go:149`）：唯一从既有任务复制/派生的是 `buildNextAttemptTask`；其余均为新建（需求票带 `RequirementID`，由 `sandboxRequiresWorktree` 强制 worktree；bot 路径非沙箱/项目内 cwd），不会丢失既有 `Worktree` 语义。API 新建 `internal/api/tasks.go:138-160` 按 `req.Worktree` 留空路径并落 `Worktree: req.Worktree`。
   - `Worktree=true` 在 `use_worktrees=false` 不再静默降级：`ensureTaskWorktree` 以 `sandboxRequiresWorktree`（`internal/core/sandbox_layout.go:26-34`，单任务取 `task.Worktree`）计算 `forceWorktree`，`internal/core/task_runner.go:380-390` 在 `!tr.useWorktrees` 时返回 `sandbox_worktree_required`、等于项目根也拒绝；传播后 `task.Worktree=true` 让该门在 Attempt+1 同样生效。
   - 布局与 overlay 根统一：`sandboxTaskLayout`（`internal/core/sandbox_layout.go:42-83`）将 `WorktreePath!=ProjectPath` 且项目根或 worktree 含 `.git` 的沙箱任务判为 `LayoutWorktree`（`:52-62`），非 git 临时目录保持 `LayoutProjectRoot`（既有非 git 测试不回归）；`OverlayForTask` 的 project_root 分支固定锚定 `ProjectPath`（空时回退 `WorktreePath`，`internal/sandbox/write_overlay.go:241-247`）；两处 `applyOverlay` 启用判据都以 `ProjectPath` 为根（空回退 `WorktreePath`）检查 `.git` 目录（`internal/sandbox/lease_plan.go:198-207`、`internal/core/sandbox_prod_wiring.go:768-777`）；`PlanLeaseForTask` 无 `policy.Layout` 的回退也在 `WorktreePath!=ProjectPath` 时选 worktree 布局（`internal/sandbox/lease_plan.go:188-193`），生产调用始终注入 `sandboxTaskLayout(task,false)`（`sandbox_prod_wiring.go:697-699`）。
   - 已存在 worktree 目录校验：`internal/core/task_runner.go:391-398` 在 `worktreeDirPresent` 提前返回前，对沙箱任务非项目根路径执行 `sandbox.ValidateWorktreeGitDirPointer`，不再依赖后续物化兜底。
   - 断言：`internal/core/attempt_test.go:548-594` 验证 `Worktree=true` 复制、`WorktreePath==""`、Attempt==2、ProjectPath 保留，以及根布局任务保持 `Worktree=false`/`WorktreePath==ProjectPath`；`internal/core/sandbox_layout_test.go:88-128` 验证已存在目录无 `.git`/非法指针拒绝、合法指针通过；`internal/core/sandbox_overlay_integration_test.go:207-303` 用真实 `git worktree add` 验证 worktree 布局：`.git` 指针与 `gitdir/commondir` 内容前后不变、`config.worktree` 占位生成、5 条 deny ACE 精确落地、PlanForTask 3 条 grant 均落在 worktree、Attempt claim 只有 worktree 根、共享根不在 plan/claim、Cleanup 后租约清空/attempt 退休/5 条 deny ACE 清零/共享根 principal 保留。

2) 问题 2（关键安全分支与生产集成路径补断言）——**已补齐且为真实断言**
   - `CheckGrant` overlay 三分支+引用计数+释放：`internal/sandbox/write_overlay_test.go:256-337` 使用真实 `SecretDenyManager` + `FakeACLBackend`：`AddHolder("task:ov:1", overlaySpec)` 后断言 `SecretDenyPrincipal` 在 `.git/hooks` 有 `deny_write` ACE（`:265-270`）；`repo/.git` 与 `repo` 祖先写授权均允许（`:273-277`）；等于 deny 路径与子路径授权均返回 `ReasonSecretDenied`（`:279-286`）；第二 holder `AddHolder("task:ov:2")` 不再新增后端调用（`:288-294`）；释放第一 holder 后第二仍在、ACE 保留且等值授权仍拒（`:295-304`）；释放最后 holder 后 snapshot 为空、ACE 撤销、授权重新通过（`:305-318`）；非 overlay 显式 deny 对祖先/等值仍拒、无关路径允许（`:320-336`）。对应实现 `internal/sandbox/secret.go:767-813` 与 `365`/`526` 的 holder 引用计数逻辑。
   - 带真实 `.git` 仓库的项目根 Materialize/Cleanup：`internal/core/sandbox_overlay_integration_test.go:83-204`（`initRepo` + `requireGit`，实际运行 PASS）：`.git/config` 内容前后完全一致（`:92-95,103-106`）；`.git/config.worktree` 0 字节文件、`.git/modules` 目录、`.worktrees` 目录生成且类型/大小断言（`:107-127`）；项目根 overlay 8 项逐一有 deny ACE 且总数恰为 8（`:130-139`）；PlanForTask 为 3 条 grant（`:141-145`）；SharedRoots 3 项且断言不在 plan grants 也不在 AttemptRegistry claims（`assertNoSharedRootClaimedOrGranted` `:64-81,147-151`）；共享根 principal 存在、3 个共享根各有 write ACE、`GrantWrite` 调用恰 3 次、ledger `shared_roots.json` 存在（`:152-167`）；CleanupTask 后租约 grants=0、attempt principal 回收、secret holder 释放、attempt 不活跃、overlay deny ACE 总数 0、共享根 principal 与 3 条 write ACE 保留、`GrantWrite` 调用仍为 3、ledger 仍在、roots 仍只有项目根（`:169-204`）。
   - API `worktree=true` 落库：`internal/api/tasks_worktree_test.go:16-72`：默认任务 `Worktree=false` 且 `WorktreePath==abs(repo)`；`worktree=true` 返回 `Worktree=true`、`WorktreePath==""`、`ProjectPath==abs(repo)`，并经 `store.Get` 验证持久化字段一致（`:63-71`）。
   - `EnsureTaskReady` 布局预检：`internal/core/sandbox_overlay_integration_test.go:305-350` 两个子用例（`single-worktree-equals-project-root` 与 `requirement-task-without-worktree`）断言返回 `sandbox_worktree_required`，且 lease revision=0、plan grants=0、ACL backend 无任何条目（`:341-349`）。对应预检调用 `internal/core/sandbox_prod_wiring.go:886-892`；`MaterializeTaskLease` 再次以 `sandboxTaskLayout(task,false)` 校验（`sandbox_prod_wiring.go:758-763`）。
   - Attempt+1 断言见上（`attempt_test.go:548`）；`go test ./internal/api -run TestAPI_CreateTask` 含新 API 用例 PASS。

3) 上轮非阻塞风险/缺口处理情况
   - 已通过本次修复消解的：`ensureTaskWorktree` 已存在目录跳过 gitdir 校验（`task_runner.go:391-398`）；overlay 根与 `PlanLeaseForTask`/`applyOverlay` 不一致风险。
   - 仍挂账、不阻塞本任务（继承上轮记录，留 3.2/后续）：`WorktreeOverlay` 的 `repoRoot` 参数未使用且 `ValidateWorktreeGitDirPointer` 在 `repoRoot==""` 时放行；`PlanLeaseForTask` 规划阶段 `EnsurePlaceholders` 有宿主机目录副作用且发生在 `ResolveTargets` 之前（`lease_plan.go:209-219`）；`SharedRootLedger` 跨实例无锁/key 不含 SID/中途失败不持久化前序成功项；真实 OS ACL 顺序（先 deny overlay 再对共享根 persistent grant 是否削弱 `.git/objects/info` deny ACE）与 G4/G6 真机端到端（两布局越界写/共享根首次 grant/清理不 forget/需求交付无 worktree 拒绝/API worktree=true 两布局）仍需 3.2 真机确认。
   - 新增非阻塞观察：`EnsureTaskReady` 在布局预检（`sandbox_prod_wiring.go:886-892`）之前已执行 `attempts.Activate`（`:877-879`），故布局拒绝时内存 AttemptRegistry 可能留下已激活身份（无 lease/ACL/backend 状态推进，新测试已断言后者为零）；不影响 fail-closed，建议后续把 Activate 移到预检之后或拒绝路径回收。另 `PlanLeaseForTask` 无 `policy.Layout` 回退把所有 `WorktreePath!=ProjectPath`（含非 git 目录）判 worktree（`lease_plan.go:188-193`），与 `sandboxTaskLayout` 对非 git 目录保留 project_root 略有漂移；生产唯一调用方始终传 `policy.Layout`，非阻塞。测试细节：worktree 集成用例 Cleanup 后只断言共享根 principal 保留，未像项目根用例那样再断言 3 条共享根 ACE/`GrantWrite` 次数/ledger 保留；`config.worktree` 仅查存在未查类型/大小。

三、独立复跑（未设置 GOTMPDIR；工作目录 `/d/code/go/pieqi-v5`）
1. `go test ./internal/sandbox/... -count=1`：
```
ok  	pieqi/internal/sandbox	14.940s
ok  	pieqi/internal/sandbox/pipe	2.924s
```
EXIT=0。
2. `go test ./internal/core -run "TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt" -count=1 -v`：全部 PASS（含子测试），关键新增项原始输出：
```
--- PASS: TestCreateNextAttempt_CopiesWorktreeFlagAndResetsWorktreePath (0.56s)
--- PASS: TestEnsureTaskWorktree_ExistingDirValidatesPointerAndRejectsMalformed (0.09s)
--- PASS: TestSandboxAutoLease_RealGitRepoOverlaySharedRootsAndCleanup (1.12s)
--- PASS: TestSandboxAutoLease_WorktreeLayoutOverlaySharedRootsAndCleanup (0.92s)
--- PASS: TestEnsureTaskReady_WorktreeLayoutPrecheckFailClosed (0.23s)
PASS
ok  	pieqi/internal/core	22.019s
```
EXIT=0。
3. `go test ./internal/api -run "TestAPI_CreateTask" -count=1 -v`：
```
--- PASS: TestAPI_CreateTaskWorktreeOption (0.04s)
PASS
ok  	pieqi/internal/api	0.822s
```
EXIT=0。
4. `go vet ./internal/sandbox/... ./internal/core/... ./internal/api/...` → 无输出，VET_EXIT=0。
5. 格式：工作区直接 `gofmt -l <10 个改动 Go 文件>` 输出 4 个（`internal/core/attempt.go`、`internal/core/task_runner.go`、`internal/sandbox/lease_plan.go`、`internal/sandbox/write_overlay.go`），经 `file`/`git show` 核对为工作区 CRLF（`core.autocrlf=true`）所致而非代码格式问题；对提交 blob 逐文件执行 `git show a2df109:<file> | tr -d '\r' | gofmt -d` 全部无输出（10/10 FORMATTED_BLOB；并用已知不规范 stdin 片段验证 `gofmt -d` 会输出 diff 且 rc=1，非空检）；`git show --check a2df109` CHECK_RC=0。

四、结论
- 首审 REJECT 的问题 1（Attempt+1 Worktree 传播/use_worktrees=false fail-closed/布局与 overlay 根一致性/已存在 worktree 指针校验）与问题 2（CheckGrant overlay 三分支+引用计数、真实 git 仓库 8/5 deny overlay 物化与占位不覆盖、共享根 ledger/不纳入 plan/claim/清理不 forget、API worktree=true 落库、EnsureTaskReady 布局预检、Attempt+1 单测）均已由 `a2df109` 修复并补齐有效断言；独立复跑 sandbox 全量、core 定向、api 定向、vet 与 blob gofmt 全部通过（exit=0），无新红线问题。
- 裁决 **PASS**，允许进入 2.3。非阻塞观察与真机门按上文继续挂账 3.2，不得在台账将 2.1/2.2 真机项标 PASS。

## 2026-12-18 任务 2.3（commit 9b4bd91）

裁决：**REJECT**（内核锁实现与大部分生命周期接线方向正确且复跑全绿，但「同仓第二沙箱会话排队/提示」在 worktree/需求类任务上有确定性缺口，宿主 git 写分类表存在写操作漏拦，且关键顺序/失败/跨进程断言缺失；修复并补测后重新审计，通过前不得进入 2.4）

已复核证据（命令 + 原始输出摘录 + 文件:行号）

一、提交范围与红线
1. `git log --oneline -5`：
```
2382648 docs(sandbox): 记录 2.3 提交待审
9b4bd91 feat(sandbox): 实现同仓单会话锁与宿主 git 写保护
33790be docs(sandbox): 补齐 2.1/2.2 复审审计记录
294b0d6 docs(sandbox): 记录 2.1/2.2 复审 PASS（a2df109）
02145d3 docs(sandbox): 记录 2.1/2.2 修复提交待复审
```
`git show --stat 9b4bd91`：`10 files changed, 1232 insertions(+), 5 deletions(-)`；`git show --numstat --format= 9b4bd91` 为 `host_git.go 5/0`、`host_git_write_guard.go 122/0`、`sandbox_prod_wiring.go 139/1`、`sandbox_repo_session_lock_test.go(core) 189/0`、`sandbox_task_hooks.go 15/0`、`task_runner.go 10/4`、`repo_session_lock.go 480/0`、`repo_session_lock_test.go(sandbox) 215/0`、`repo_session_lock_unix.go 24/0`、`repo_session_lock_windows.go 33/0`，无无关文件。
2. 工作区：`git status --porcelain=v1` → `?? .tmp-g3c-optin-run/`（与审前一致，复跑测试后仍同）；`git cat-file -e 9b4bd91:.tmp-g3c-optin-run` → `fatal: path '.tmp-g3c-optin-run' exists on disk, but not in '9b4bd91'`（rc=128）；scratch `/d/pieqi/data/.mvp-probe`：`ls: cannot access '/d/pieqi/data/.mvp-probe': No such file or directory`。
3. 无上游/无 push：`git branch -vv | grep '^\*'` → `* sandbox-mvp/mvp 2382648 docs(sandbox): 记录 2.3 提交待审`；`git rev-parse --abbrev-ref --symbolic-full-name '@{u}'` → `fatal: no upstream configured for branch 'sandbox-mvp/mvp'`（rc=128）；`git branch -r --contains 9b4bd91` 空；`timeout 20 git ls-remote --heads origin sandbox-mvp/mvp` 空、rc=0。
4. 无配置/服务/无关目录改动：`git diff --name-only 9b4bd91^ 9b4bd91 -- internal/config config.example.yaml config.yaml cmd services web | wc -c` → `0`。本次审计只读代码/测试，未运行 git 写操作，未启停/访问服务，未改 `D:\pieqi` 配置，未杀进程；唯一写入为本监督记录追加。
5. 空白/格式：`git show --check --format= 9b4bd91` → 无输出、bytes=0、rc=0；对 10 个改动文件逐一 `git show 9b4bd91:<file> | tr -d '\r' | gofmt -d` 全部无输出（`FMT_DONE`；`file` 显示为 ASCII text/LF）。

二、语义复核（只读代码事实）

1. 锁内核 `internal/sandbox/repo_session_lock*` —— 主语义基本符合，附非阻塞观察
   - canonical key：`CanonicalGitCommonDir`（`repo_session_lock.go:143-194`）从起始目录向上找 `.git`：目录取 `.git` 规范化（Windows 小写+解析 symlink，`:94-114`）；`.git` 文件解析 `gitdir:` 指针（`:116-138`）再读 `commondir`（相对基于 gitDir 解析、绝对直接用），校验 common dir 存在且为目录；嵌套目录经向上查找归一到 repo 根；非 git 路径返回 `ErrNotGitRepository`；畸形/目标缺失指针返回非哨兵错误（fail-closed，不回退）。`repoSessionLockKey`（`:196-209`）仅对 `ErrNotGitRepository`/`os.ErrNotExist` 回退 `path:<canonical>`，其余错误向上抛。锁文件 `<dataRoot>/sandbox/repo-sessions/<sha1(key)>.lock`（`:211-215`）。
   - 跨进程锁+进程内注册：Windows `LockFileEx` 对 byte 0 独占 + `LOCKFILE_FAIL_IMMEDIATELY`（`repo_session_lock_windows.go:14-21`），Unix `flock(LOCK_EX|LOCK_NB)`（`repo_session_lock_unix.go:11-13`）；holder JSON 写于 offset 16（`:276-322`），不在加锁字节范围内，异进程可读。进程内 `repoSessionRegistry` 按 lockPath 串行化并发并记录 token（`:217-229,360-384`）。
   - Acquire 排队/超时/取消：默认 30s（`:33-35`），取 ctx deadline 与 timeout 较早者；20ms 轮询；每次循环先 ctx.Err；截止时读取 holder（读当前打开句柄失败再开文件读），返回 `*RepoSessionError{Code: sandbox_repo_session_busy, HolderTaskID, ...}`（`:328-413`）；ctx 取消返回 `ctx.Err()`；非 busy 锁错误直接失败。Release 用 `sync.Once` 截断 holder、解锁、关闭并释放 token，幂等且重放同结果（`:416-432`）。
   - `RepoSessionActive`（`:437-480`）：锁文件不存在返回 nil（仅 `os.Stat`，无 mkdir 副作用）；进程内 registry 命中直接读 holder 返回非 nil；否则打开锁文件试锁，成功则解锁返回 nil，busy 则读 holder 返回非 nil；其他错误 fail-closed 返回 err。
   - 非阻塞观察：a) `Release` 先 `Truncate(0)` 再解锁、最后才删 registry（`:420-430`），短暂窗口内同进程 `RepoSessionActive` 会返回非 nil 但 TaskID 为空的 holder（偏保守误报，不致漏报）；b) holder 跨进程读取仅覆盖 offset16 起 4096 字节，超长 taskID 会被截断但任务 ID 为短 UUID，实际不触发；c) 当传入路径不存在时 `CanonicalGitCommonDir` 直接返回 os.ErrNotExist → key 落入 `path:<abs>` 而不会向上找父 repo（见下文问题 1 关联）。

2. 运行时接线 `internal/core/sandbox_prod_wiring.go` / `task_runner.go`
   - 物化前获取：`MaterializeTaskLease` 在参数/closed/provider 校验后调用 `acquireRepoSessionLock`（`sandbox_prod_wiring.go:842-888`），成功且本次新拿锁时 `defer` 在 `retErr != nil` 时释放（`:882-888`）；随后才执行 policy/layout/overlay/ApplyPlan/Materialize（`:889-947`）。`acquireRepoSessionLock`（`:738-781`）按 `task.ID#attempt` 做同任务/同 Attempt 重入（已持有返回 `false`），不同任务用 `WorktreePath`（空则 `ProjectPath`）调 `locks.Acquire`，错误保留 `*RepoSessionError` 为 `SandboxWiringError.Err`（code 取 `sandbox_repo_session_busy`，错误串含 holder task），失败不进入后续物化。锁失败时 `EnsureTaskReady` 已在更早处 `attempts.Activate`（`:1009-1015` 先于 `:1030-1034` 物化），无 lease/ACL 但内存 Attempt 会留到任务终态清理或 runtime 关闭。
   - 释放路径：`CleanupTask` 开头 `defer rt.releaseRepoSessionLock(task)`（按 task#attempt，幂等，`:1039-1077`）；`ReleaseTaskRepoSessionLock(taskID)` 按 taskID 批量释放（`:801-819`，注意会释该 task 所有 Attempt 的锁）；`Close` 释放全部（`:570-591`，`:583` 调 `releaseAllRepoSessionLocks` `:821-834`）；`AttachTaskRunner` 注入释放钩子（`:627-639`，`:638`）。
   - 终态/会话关闭顺序：`transition` 终态时调用 `finalizeSandboxTaskResources`（`task_runner.go:2962-2967`）→ `closeSandboxAgentSessionBeforeCleanup`（`sandbox_task_hooks.go:105-121`）同步 `CloseWithReason`；`AgentManager.CloseWithReason` 在 `adapter.Close` 返回后才同步触发 `onSessionClosed`（`internal/agent/manager.go:488-523`）。`onAgentSessionClosed` 在任务终态时**先** `releaseSandboxRepoSessionLock(taskID)` 再进入原 `inSandboxPreCleanupClose` 判定/清理（`task_runner.go:2038-2046`），随后才执行 `wm.Cleanup`（`:2048-2076`，host git `worktree remove` 在释放之后）；因此终态路径确实是「会话进程 Close 返回 → 释放锁 → worktree 宿主 git 清理」，不会在活跃会话期间提前放锁，也不会在清理 worktree 前被自家 host 写守卫卡住（代码顺序成立）。
   - 非阻塞观察：a) `onAgentSessionClosed` 仅在 `isTerminalTaskStatus` 时释放（`:2038`）；非终态但进程已退出的情形（如 `waiting_input(choice)` 进程已死、或非终态 reaper/直接 Close）不会释放，锁与租约/ACL 一样保留到终态（2.4 生命周期需统一）；b) 回调只带 taskID，`ReleaseTaskRepoSessionLock` 按 taskID 释放全部 Attempt，若旧 Attempt 会话关闭回调迟到可能误放新 Attempt 的锁（当前 Close 同步、正常流程不触发，建议按 attempt 精确释放）。
   - **必须修复问题 1（阻塞）：同仓第二会话在「需新建 worktree」的沙箱任务（`Worktree=true` 及所有需求交付任务）上不会进入排队/`sandbox_repo_session_busy`，而在建 worktree 阶段被宿主 git 写守卫直接拒绝**
     证据链：API 创建 `worktree=true` 时 `WorktreePath=""`（`internal/api/tasks.go:138-140`）→ `runACP` 先 `runSandboxPreStartGate`（`internal/core/task_runner.go:1478` → `EnsureTaskReady`）；`EnsureTaskReady` 仅在 `WorktreePath != ""` 时物化（`sandbox_prod_wiring.go:1030-1034`），因此空路径任务此时**尚未拿锁**也很少/不进入锁排队 → 随后 `ensureTaskWorktree`（`task_runner.go:1495`）→ `wm.Create` → `runGit(ctx, repo, "worktree","add",...)`（`internal/core/worktree.go:103-104,263-270`）→ `hostGitCommand` 守卫（`internal/core/host_git.go:81-86`）→ `RepoSessionActive` 发现 task1 持有同仓锁 → 返回 `sandbox_repo_session_active`（`host_git_write_guard.go:109-121`）→ `runACP:1497` 走 `failTask("create worktree: ...")`（非终态等待、无排队耗时、错误码不是 `sandbox_repo_session_busy`、`FailureClass` 为空）。`run` print 路径同样顺序（`task_runner.go:1219,1265,1283`）。需求票因 `sandboxRequiresWorktree` 恒 true（`sandbox_layout.go:27-34`）必然命中该路径。
     现有单测未暴露：`sandbox_repo_session_lock_test.go(core):75-79` 用夹具 `mustGit` 在 task1 活跃前就预建好 `wt1`/`wt2` 且 task2 预填 `WorktreePath=wt2`，绕过了 `wm.Create`/host 守卫，只覆盖了「已有 worktree 的第二会话排队 busy」。
     关联缺陷：`acquireRepoSessionLock` 以 `WorktreePath` 优先取路径（`sandbox_prod_wiring.go:754-756`）；若 `WorktreePath` 指向不存在的目录，锁键会走 `path:` 回退而非该仓 canonical `git-common-dir`（`repo_session_lock.go:196-209`），无法与同仓其它会话互斥。修复时需避免「先拿锁后自己建 worktree 又被自己的 host 写守卫拦住」的自锁（例如以 `ProjectPath` 解析 canonical 键并让锁持有者自身的建 worktree/清理操作凭 task 身份放行，或显式协调内部 provisioning 与守卫），并保证第二会话在建 worktree 之前排队并在超时后返回结构化 busy（不得产生孤儿 worktree/lease/ACL）。
   - **必须修复问题 2（阻塞，安全守卫分类漏写）：`gitArgsMutateRepo` 对若干明显写操作的选项形式判成只读，活跃沙箱会话期间宿主写入不会被拦**
     例：`{"branch","--set-upstream-to=origin/main"}`、`{"branch","--unset-upstream"}`、`{"branch","--edit-description"}`：`branch` 分支先扫只读选项表后转到 `firstGitPositional(rest) != ""`（`host_git_write_guard.go:55-64`），而 `firstGitPositional` 跳过所有 `-` 开头参数（`:37-45`），这些无位置参数的写操作返回 `""` → 判只读 `false`；`{"symbolic-ref","-d","refs/heads/x"}`（或 `--delete`）：只数非选项位置参数 `n==1` → `n>=2` 为 false（`:65-72`），但 `-d` 正是写操作；`{"config","--edit"}` 无位置参数同样返回 false（`:83-91`）。这些与「未知/写操作保守拦截、写前检查」的安全边界相悖。另注有只读误拦（如 `git config user.name` 读取被当写，`host_git_write_guard.go:83-91`），不阻塞但可一并收敛。分类表应改为「默认拒绝，仅对明确验证的只读形式放行」或补齐写选项识别并补表单测。
   - 边界与零副作用：`MaterializeTaskLease` 获取锁失败直接返回、不生成 lease/ACL（代码 `:878-888` 在物化前；测试断言 lease rows=0、无 AttemptPrincipal）；非 git/不存在路径：`RepoSessionActive` 无锁文件即返回 nil（`repo_session_lock.go:446-451`），`hostGitCommand` 写守卫在任何 `HostGitHooksDir`/临时目录创建之前检查（`host_git.go:81-87`），无锁时只做 `os.Stat` 零副作用；畸形 `.git` 下宿主写返回 `host git write check failed` fail-closed，只读不经过守卫；host 写检查为 check-before-spawn，与锁获取之间存在理论 TOCTOU 窗口（非阻塞风险，当前计划措辞为「写操作前检查」）。

3. 测试真实性与覆盖
   - `internal/sandbox/repo_session_lock_test.go`：真实断言 canonical repo/worktree/嵌套共键、非 git 哨兵、畸形指针 fail-closed（`:41-71`）；Acquire 后 `RepoSessionActive` repo/worktree holder、第二会话耗时 ≥40ms 且 `RepoSessionErrorCode==sandbox_repo_session_busy` 带 holder task、另一 `RepoSessionLockSet` 经 worktree 同 busy、Release 幂等与释放后 Active=nil、经 worktree 重新获取（`:73-132`）；排队者持锁期间 holder 不变、释放后 waiter 立即成功（`:134-176`）；ctx deadline 取消 ≤1s 且非 git `path:` 锁、畸形 `.git` Acquire/Active fail-closed（`:178-215`）。断言为真，不是形式通过。
   - `internal/core/sandbox_repo_session_lock_test.go`：分类表 17 读/19 写断言（`:15-66`）；真实 git repo + 两预建 worktree：同任务重入、repo/worktree Active holder、活跃期宿主只读写 fail-closed `sandbox_repo_session_active` 带 holder 且未建分支、`worktree add` 被拦、第二会话排队 ≥80ms 返回 `sandbox_repo_session_busy` 带 holder 且无 lease 行/无 AttemptPrincipal、`failTask` 终态清理后锁释放且宿主写恢复、第二会话随后物化成功持有锁、`CleanupTask` 释放（`:68-189`）。
   - 遗漏必须补测：1) 第二**新建 worktree**/需求类沙箱任务（`Worktree=true, WorktreePath=""`）在 task1 活跃时走 `ensureTaskWorktree` 路径应排队并返回结构化 `sandbox_repo_session_busy`（当前实现会命中问题 1；不得再靠预建 wt2 夹具绕过）；2) 会话关闭顺序：用真实/假 `AgentManager` 注入会话，断言活跃期间锁仍持有、`CloseWithReason` 的 `adapter.Close` 返回后（进程确认退出）才释放、且释放发生在 `onAgentSessionClosed` 的 `wm.Cleanup` 之前，`cleanupWorktrees=true` 下 worktree remove/branch -D 不被 host 守卫拦（现有 `newWiringRunner` 为 `cleanupWorktrees=false` 且 `agentMgr=nil`，`failTask` 用例只验证到 `CleanupTask` 释放）；3) 已拿锁后 `MaterializeTaskLease` 失败（如 policy/layout/apply 错误）必须释放锁且 `RepoSessionActive==nil`、无泄漏；4) `SandboxRuntime.Close()` 释放仍持有的锁；5) 跨进程文件锁/Active 验证（现有测试均同进程共享包级 registry，`set2` 未真正打到 OS 文件锁竞争，建议子进程 helper 验证 LockFileEx/flock 与方法元数据读取）；6) `ReleaseTaskRepoSessionLock(taskID)` 多 Attempt/不影响他任务的定向断言；7) 分类表写选项漏拦（`branch --set-upstream-to`/`--unset-upstream`/`symbolic-ref -d`/`config --edit` 等）与只读放行（`symbolic-ref --quiet --short` 等核心实际用到的读命令）断言。

三、独立复跑（未设置 `GOTMPDIR`；工作目录 `/d/code/go/pieqi-v5`）
1. `env | grep -E '^GOTMPDIR='` → 无输出。
2. `go test ./internal/sandbox/... -count=1`：
```
ok  	pieqi/internal/sandbox	15.594s
ok  	pieqi/internal/sandbox/pipe	2.681s
```
`SANDBOX_EXIT=0`。
3. `go test ./internal/core -run "TestGitArgsMutateRepo_Classifier|TestSandboxRepoSessionLock_|TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt|TestWorktree|TestHostGit" -count=1 -v`：
```
--- PASS: TestGitArgsMutateRepo_Classifier (0.00s)
--- PASS: TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease (2.00s)
PASS
ok  	pieqi/internal/core	41.209s
```
统计 `grep -c "^--- PASS"` = `93`，`grep -c "^--- FAIL"` = `0`；`CORE_EXIT=0`（整条命令末尾 shell 返回 1 仅因最后一条 `grep -c` 匹配 0 行，不代表测试失败）。
4. `go vet ./internal/sandbox/... ./internal/core/...` → 无输出，`VET_EXIT=0`。

四、结论
- 锁内核（canonical git-common-dir/worktree commondir/非 git 回退/畸形 fail-closed、跨进程文件锁、排队超时带 holder、ctx 取消、幂等释放、Active）与终态「先 Close/确认进程退出→释放锁→worktree 清理」顺序主路径成立，独立复跑 sandbox 全量、core 定向 93 项、vet 全部通过（exit=0）。
- 但 **问题 1**（第二沙箱会话在新建 worktree/需求任务路径被宿主 git 守卫早拦，未排队也不返回 busy，且该缺口被预建 worktree 夹具测试掩盖）直接违反计划 2.3「同仓第二沙箱会话排队/提示」；**问题 2**（host git 写分类表漏拦 `branch --set-upstream-to`/`symbolic-ref -d` 等写形式）削弱安全边界；并缺少上述 2/3/4/5/6/7 必需断言。故裁决 **REJECT**，不得进入 2.4；需修复问题 1/2 并补齐关键断言（至少 1–7 或说明与验收的对应关系）后提交新 commit 重新审计。
- 真机门（第二会话真实被锁、宿主 git 工作流/清理端到端）仍按计划挂账 3.2，列为非阻塞缺口；台账 2.3 的状态应保持未通过（不得改 PASS）。

## 2026-12-18 任务 2.3 复审（commit f122b33）

裁决：**REJECT**（修复提交已解决首审「新建 worktree 第二会话不排队」与 `branch --set-upstream-to`/`symbolic-ref -d`/`config --edit` 等指定漏拦，锁提前获取/自有 provisioning 放行/终态顺序/跨进程锁/释放路径的单测与定向复跑均通过；但存在 3 个阻塞遗留：`Acquire` 在 ctx deadline 竞争下仍返回 busy 且单测 6/10 失败、宿主 git 写分类仍有 `git config edit` / 选项前缀缩写 / `symbolic-ref --del`、`-dq` 等实际绕过、core 层仍把 ctx 取消/超时错误码包成 `sandbox_repo_session_busy`。修复并补测前不得进入 2.4。）

已复核证据（命令 + 原始输出摘录 + 文件:行号）

一、提交范围、工作区与红线（只读检查，未做任何 git 写操作/未启停服务/未改 D:\pieqi 配置/未杀进程）
1. `git log --oneline -6`：
```
9c52c89 docs(sandbox): 记录 2.3 首审 REJECT 与修复提交待复审
f122b33 fix(sandbox): 修复同仓锁新建 worktree 排队与宿主 git 写分类漏拦
2382648 docs(sandbox): 记录 2.3 提交待审
9b4bd91 feat(sandbox): 实现同仓单会话锁与宿主 git 写保护
33790be docs(sandbox): 补齐 2.1/2.2 复审审计记录
294b0d6 docs(sandbox): 记录 2.1/2.2 复审 PASS（a2df109）
```
`git show --stat f122b33`：`7 files changed, 457 insertions(+), 21 deletions(-)`，仅 `internal/core/host_git.go`、`host_git_write_guard.go`、`sandbox_prod_wiring.go`、`sandbox_repo_session_lock_test.go`、`task_runner.go`、`internal/sandbox/repo_session_lock.go`、`repo_session_lock_test.go`；`git show --numstat --format= f122b33` 产出 `1/1, 102/16, 16/3, 274/0, 1/1, 4/0, 59/0`。后续 docs 提交 `9c52c89` 仅改 `docs/notes/sandbox-mvp-progress.md` 与 `docs/notes/sandbox-mvp-supervision.md`（`git show --stat --oneline 9c52c89` 头部：`2 files changed, 74 insertions(+), 1 deletion(-)`）。
2. 红线与工作区：
```
HEAD=sandbox-mvp/mvp
UPSTREAM=fatal: no upstream configured for branch 'sandbox-mvp/mvp'
REMOTE_CONTAINS=0
LSREMOTE=0
STATUS=?? .tmp-g3c-optin-run/
PROBE_REPO=0
ls: cannot access '/d/pieqi/data/.mvp-probe': No such file or directory
CHECK=0
FORBIDDEN_DIFF=0
```
即无 upstream/远端未推送、`git show --check --format= f122b33 | wc -c` = 0、对 `internal/config config.example.yaml config.yaml cmd services web` 的 diff 字节数为 0；`.mvp-probe` 不在仓库/scratch 不存在；工作区仅 `?? .tmp-g3c-optin-run/`。本复审唯一写入为本记录追加到 `docs/notes/sandbox-mvp-supervision.md`（未 commit，按授权）。
3. blob 格式：对 7 个改动文件逐一 `git show f122b33:<file> | tr -d '\r' | gofmt -d`，输出均为 `gofmt_bytes=0`。

二、首审必须修复项逐条核对（代码事实 + 断言）

1. EnsureTaskReady 提前获取同仓锁（首审问题 1）——主路径修复成立
   - `internal/core/sandbox_prod_wiring.go:754-760`：`acquireRepoSessionLock` 先取 `task.ProjectPath`（空才回退 `WorktreePath`），锁键以 ProjectPath 的 canonical git-common-dir 解析；`:977-1049` `EnsureTaskReady` 在 `attempts.Activate`（`:1027`）之前于 `:1011` 调 `acquireRepoSessionLock`，`newlyLocked && retErr != nil` 时 `defer` 调 `releaseRepoSessionLock`（`:1015-1021`），因此第二会话在建 worktree/物化前即排队并返回 `SandboxWiringError{Code: sandbox_repo_session_busy}`（`Acquire` 的 `*RepoSessionError` 穿透到 `SandboxWiringError.Err`），失败时不进入 Activate/建 worktree/lease/ACL；`MaterializeTaskLease` 仍在 `:878-888` 有同任务/同 attempt 重入与失败释放 defer。
   - 自有 provisioning 放行：`internal/core/task_runner.go:428` 仅在 `wm.Create(withHostGitAllowedTask(ctx, task.ID), ...)` 注入任务 ctx；`host_git_write_guard.go:169-207` 的 `hostGitAllowedTaskKey`/`withHostGitAllowedTask` 为包内未导出，宿主内部 ctx 链，`RepoSessionActive` 查到 holder 后仅当 `holder.TaskID == allowed` 才放行，其他 task ctx 仍返回 `sandbox_repo_session_host_git_blocked`；无自锁；`EnsureTaskReady` 未拿到锁（busy）时不会调用该放行。
   - 单测：`TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning`（`sandbox_repo_session_lock_test.go:212-291`）用 `Worktree=true, WorktreePath=""` 新建任务：taskA 先 `EnsureTaskReady` 后持锁（`:233-238`），`ensureTaskWorktree` 经 holder ctx 成功建 worktree（`:243-250`），taskB `EnsureTaskReady` 耗时 ≥80ms、错误 code 为 `sandbox_repo_session_busy` 且含 holder taskA.ID，`.worktrees/<taskB.ID>` 不存在、lease rows=0、无 `AttemptPrincipal`（`:271-290`）。断言为真实行为，不是形式通过。该 test 已独立跑绿（见下）。
   - 首审提到的「WorktreePath 不存在时锁键落 path: 回退」：现以 ProjectPath 优先解析 canonical key（`sandbox_prod_wiring.go:754-757`），修复成立；无独立「ProjectPath 不存在但 WorktreePath 有效」用例（非阻塞）。

2. 宿主 git 写分类（首审问题 2）——指定样例已修，但仍有阻塞漏拦（见四.2）
   - `branch` 改为 `branchArgsReadOnly` 白名单（`host_git_write_guard.go:48-84`），`branch --set-upstream-to=...`/`--unset-upstream`/`--edit-description`/`-u` 均判写（测试 `sandbox_repo_session_lock_test.go:54-57`）；只读 `branch --show-current`/`-l`/`-a`/`-r`/`--contains` 等判读（`:21-30`）。`branch -l` 经 `git branch -h` 确认为 `--list`。
   - `symbolic-ref -d/--delete` 与 `config --edit/-e/--unset/--unset-all/--replace-all/--add/--remove-section/--rename-section/--set`、`config` 单键读 `git config user.name` 已补（`:127-151, 86-114`），对应测试通过。
   - 但 `symbolic-ref` 仍只精确匹配 `-d`/`--delete` 再按位置参数计数（`:127-139`），`configArgsReadOnly` 仍对未知 `-` 选项忽略并按 `positional <= 1` 放行（`:86-114`），并非其注释宣称的「默认拒绝写、仅显式验证只读放行」；实际漏拦见四.2。

3. 跨进程锁/终态顺序/其它释放路径（首审必须补测）
   - 跨进程：`internal/sandbox/repo_session_lock_test.go:219-273` 用 `exec.Command(os.Args[0], "-test.run=^TestRepoSessionLockHelperProcess$")` 启真实子进程，父进程持锁时子进程收到 `busy:parent-task`，释放后子进程 `acquired:child-task`（测试跑绿，真实 OS 文件锁与 holder metadata 读取成立）。
   - 终态顺序：`onAgentSessionClosed` 在 `task_runner.go:2038-2045` 先 `releaseSandboxRepoSessionLock(taskID)` 再决定 cleanup；`internal/agent/manager.go:502-520` `adapter.Close` 返回后才调用 `onSessionClosed`；`TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup`（`sandbox_repo_session_lock_test.go:366-430`）用 fake AgentManager 断言 adapter close 被观测（`rec.count("adapter_close_done")==1`）、Cancel 后锁释放、`wt` 被 `git worktree remove` 删除、分支 `task/<id>` 被删、lease grants 0/无 ACL principal，跑绿。
   - 释放路径：`CleanupTask` 开头 `defer rt.releaseRepoSessionLock(task)`（`sandbox_prod_wiring.go:1060`）；`Close()` 调 `releaseAllRepoSessionLocks`（`:583`）；`ReleaseTaskRepoSessionLock` 按 taskID 遍历删除（`:801-819`）；`TestSandboxRepoSessionLock_ReleaseTaskDirectional`（两条任务不同 repo）与 `TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease`（bad policy 使 EnsureTaskReady 失败后锁释放；随后 Close 释放另一 runtime 锁）跑绿。
   - `TestHostGitGuard_AllowsOnlyHolderTaskContext`（`:432-463`）验证无 ctx/他 task ctx 写被 `sandbox_repo_session_active` 拦、holder task ctx 写通过、释放后写恢复；跑绿。
   - 测试覆盖缺口（非阻塞但建议补）：`TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease` 只断言 `err != nil` 与锁释放，未断言错误来自 Materialize 阶段/无残留 lease/ACL；且因 EnsureTaskReady 已先持锁，未单独覆盖 `MaterializeTaskLease` 自己 `newlyLocked=true` 失败释放分支（`:878-888`）；`ReleaseTaskDirectional` 用两个不同 repo，未覆盖同 task 多 attempt 键语义。

三、独立复跑（未设 GOTMPDIR；在 `/d/code/go/pieqi-v5`）
1. `env | grep -E '^GOTMPDIR='` → 无输出（`ENVGREP_EXIT=1`）。
2. `go test ./internal/sandbox/... -count=1`：
```
ok  	pieqi/internal/sandbox	17.780s
ok  	pieqi/internal/sandbox/pipe	2.725s
SANDBOX_EXIT=0
VET_EXIT=0   # go vet ./internal/sandbox/... ./internal/core/... 无输出
```
注意：上述全量 package 通过具有随机性；针对同一 ctx 用例复跑如下，稳定暴露失败（见四.1）。
3. `go test ./internal/core -run "TestGitArgsMutateRepo_Classifier|TestSandboxRepoSessionLock_|TestHostGitGuard_|TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt|TestWorktree|TestHostGit" -count=1 -v`：
```
CORE_EXIT=0
--- PASS: TestGitArgsMutateRepo_Classifier (0.00s)
--- PASS: TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease (1.66s)
--- PASS: TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning (1.21s)
--- PASS: TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease (0.35s)
--- PASS: TestSandboxRepoSessionLock_ReleaseTaskDirectional (0.22s)
--- PASS: TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup (1.44s)
--- PASS: TestHostGitGuard_AllowsOnlyHolderTaskContext (0.70s)
PASSCNT=98 FAILCNT=0
ok  	pieqi/internal/core	43.188s
```
4. `go test ./internal/sandbox -run '^TestRepoSessionLockSet_(CrossProcessFileLockAndHolderMetadata|ContextCancelAndNonGitFallback)$' -count=1 -v`：
```
--- FAIL: TestRepoSessionLockSet_ContextCancelAndNonGitFallback (1.57s)
    repo_session_lock_test.go:196: canceled waiter err=sandbox_repo_session_busy: another sandbox session is active on this repository (active task task-dir) want DeadlineExceeded
    testing.go:1619: TempDir RemoveAll cleanup: ... lock: The process cannot access the file because it is being used by another process.
--- PASS: TestRepoSessionLockSet_CrossProcessFileLockAndHolderMetadata (0.34s)
FAIL	pieqi/internal/sandbox	2.303s
LOCK_TESTS_EXIT=1
```
`-count=10 -v` 统计：`FAILS=6 PASSES=4`（命令 `go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=10 -v`，`EXIT=1`；6 次均为同一断言 `want DeadlineExceeded` 却得到 `sandbox_repo_session_busy`，并伴随 `TempDir` 未释放锁文件；另一次 `-count=20` 同样 `EXIT=1` 且输出相同失败被截取）。失败是 flaky，非环境偶发：同一测试二进制、同一包内已通过一次。

四、仍存在阻塞问题（修复提交不能放行）

1. **阻塞：`Acquire` 在 ctx deadline 与锁等待 timeout 竞争时仍返回 busy（ctx.Err 被 busy 覆盖），并以 6/10 频率失败单测**
   - 代码：`internal/sandbox/repo_session_lock.go:351-354` 将有效 deadline 取 `min(now+timeout, ctx.Deadline())`；`:385-399` 到达 deadline 时只做 `ctx.Err()` 判断，若 nil 即读 holder 返回 `*RepoSessionError{Code: sandbox_repo_session_busy}`；`:401-415` 同时等待本地 20ms timer 与 `ctx.Done()`，在 deadline 同一时刻本地 timer 可能先被 select 选中，而 `context.timerCtx` 的 timer 尚未来得及置 `err`，于是 `ctx.Err()==nil` 落入 busy 分支。`TestRepoSessionLockSet_ContextCancelAndNonGitFallback`（`internal/sandbox/repo_session_lock_test.go:191-197`）在正常调度下可能通过（先走 ctx.Done），竞争时稳定失败（6/10，见三.4 原始输出）。
   - 影响：任务/运维用 ctx 取消（用户取消）或 ctx 超时会被报告为仓库会话 busy，违反复审清单「Context 取消/超时错误语义（ctx.Err 不被 busy 覆盖）」；与「先检查 ctx.Err」的意图不一致。
   - 附带测试缺陷：该用例在 `t.Fatalf` 前未释放已持有的 `l`，失败路径导致 `testing.go:1619 TempDir RemoveAll cleanup ... process cannot access the file` 二次报错；修复实现时建议同时给该测试加 `defer l.Release()`，避免掩盖首因。
   - 修复要求：区分「ctx deadline 是有效截止」与「锁 timeout 是有效截止」；到达 deadline 且 `now >= ctxDeadline` 时直接返回 `context.DeadlineExceeded`（不依赖 `ctx.Err()` 已置位），只有锁 timeout 先到且 ctx 未取消才返回 busy；保留 select `<-ctx.Done()` 立即返回；补确定性/循环测试（含 ctx 先超时与 lock timeout 先到两种，禁止 flaky）并复跑 `-count=20` 稳定全绿。

2. **阻塞：宿主 git 写分类仍存在实际写操作被分类为只读（安全守卫可被绕过）**
   本地 git 版本 `git version 2.56.0.windows.4`。以下为源码判定 + 只读探针证据（按审计红线未执行任何写命令）：
   - `git config edit`（新子命令语法；`git config -h` 原始输出含 `or: git config edit [<file-option>]`，且 `or: git config set ...` / `unset` / `rename-section` / `remove-section`）。源码 `internal/core/host_git_write_guard.go:86-114`：`configArgsReadOnly(["edit"])` → 默认分支把 `edit` 计为 `positional=1`，无 `readFlag`，返回 `1 <= 1` = true；`:150-151` 因此 `gitArgsMutateRepo` 判 false（只读）。`git config --file f edit` 同样因 `--file` 跳过 f 后仅 1 个 positional 被放行。这是不需要缩写技巧的合法写命令（编辑器修改仓库/全局 config）。
   - `git config --edi` / `--unset-a` / `--remove-s` 等无歧义长选项缩写：本地 `git config --lis` 实测成功输出列表（`lis_exit=0`，证明该命令接受长选项前缀缩写）；源码 `:96-98` 只精确匹配 `--edit/--unset-all/--remove-section`，缩写落入 `default` 且以 `-` 开头不计 positional，`positional<=1` 时仍返回 true（如 `--remove-s section`、`--unset-a user.name`；`--edi` 为 `--edit` 唯一前缀）。
   - `git symbolic-ref --del refs/heads/x` 与 `-dq refs/heads/x`：源码 `:127-139` 只精确匹配 `-d`/`--delete`，其余以 `-` 开头的不计数，`refs/heads/x` 使 `n=1` → 判只读。本地 git 接受二者：`git symbolic-ref --del`（无参数，未执行写）输出仅 usage、无 `error: unknown option`；对照 `git symbolic-ref --zzz` 输出 `error: unknown option \`zzz'`；`git symbolic-ref -dq` 仅 usage、无 `error: unknown switch`；对照 `-Z` 输出 `error: unknown switch \`Z'`；`git symbolic-ref --sho HEAD` 成功输出 `sandbox-mvp/mvp`（`sho_exit=0`，证明前缀缩写被接受）。因此 `--del refs/heads/x`/`-dq refs/heads/x` 为实际删除写操作但会被判只读放行。
   - `branch` 分支的分类是枚举只读选项、未知选项拒绝，已无此类问题；`config`/`symbolic-ref` 未达到「默认拒绝写、显式只读白名单」。修复要求：三者统一 fail-closed：任何未在精确只读白名单中的选项（含 `--xxx=` 前缀、短选项 bundle、长选项缩写规则）判写；`config` 先拒绝新子命令写形态（尤其 `edit`；`set`/`unset`/`rename-section`/`remove-section` 可保持判写）并仅在明确只读选项/单键读形态放行；`symbolic-ref` 对短选项组合中出现 `d`、任意 `--del*`/`--delete*` 前缀判写，或更简单地对所有未知选项判写；同时补分类表用例（`config edit`、`config --edi`、`config --file f edit`、`symbolic-ref --del refs/heads/x`、`symbolic-ref -dq refs/heads/x` 等）并验证 core 实际只读命令（`status/rev-parse/diff/worktree list/branch --show-current/-l/-a/-r/--contains`、`symbolic-ref --quiet --short`、`config --get`/单键读、`remote -v`、`tag -l`、`show-ref`、`for-each-ref`、`check-ignore`、`ls-files`）仍放行。

3. **必须修复：core 层把 ctx 取消/超时错误重新包装为 `sandbox_repo_session_busy` 结构化码**
   - 代码：`internal/core/sandbox_prod_wiring.go:761-768`：`locks.Acquire` 返回 `ctx.Err()`（如 `context.DeadlineExceeded`/`context.Canceled`，无 `RepoSessionErrorCode`）时走 `code == "" → code = SandboxWiringCodeRepoSessionBusy`，构造 `SandboxWiringError{Code: "sandbox_repo_session_busy", Err: err}`。`SandboxWiringError.Unwrap`（`:71-76`）保留 `errors.Is(err, context.DeadlineExceeded)`，但 `SandboxWiringErrorCode(err)` 仍把取消/超时标成 busy；`EnsureTaskReady` 返回该错误时调用方按 busy 处理/展示，违反「ctx.Err 不被 busy 覆盖」的语义要求。且当前 core 测试无 ctx 取消/超时穿过 `EnsureTaskReady` 的断言。修复要求：对 `errors.Is(err, context.Canceled)` / `context.DeadlineExceeded` 不使用 `sandbox_repo_session_busy` code（保留 ctx 语义，例如透传或使用明确的等待/取消错误码），补 core 层测试（busy 等待中 ctx 到期/取消：`errors.Is(err, context.DeadlineExceeded/Canceled)` 且 `SandboxWiringErrorCode(err) != sandbox_repo_session_busy`）。

五、裁决与放行条件
- 结论：**REJECT**；不得进入 2.4。首审问题 1 的主路径修复与首审要求的多数补测（跨进程、新建 worktree busy/owner provisioning、物化失败/Close 释放、ReleaseTask 定向、终态顺序+worktree 清理、holder 上下文放行）成立且定向单测在非竞争路径全绿，但四.1 的 ctx deadline 竞争导致 6/10 失败、四.2 的写分类仍有实际写命令漏拦（`git config edit` 为无技巧合法写命令，另有 `--del`/`-dq` 与 config 缩写）、四.3 的 core 错误语义仍以 busy 覆盖 ctx，均为阻断项。
- 修复后复审要求：新 commit（不混入 docs 其它改动）提交 stat/diff/提交信息 WHY；复跑 `go test ./internal/sandbox/... -count=1` 并额外 `go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v` 必须 20/20 通过；补分类表与 core ctx 语义断言；复跑 core 定向与 `go vet ./internal/sandbox/... ./internal/core/...`；确认无 push/无 `config`/`cmd`/`services`/`web` 改动、`.mvp-probe` 状态与 `.tmp-g3c-optin-run/` 未进 commit、`gofmt` 干净。
- 非阻塞风险/后续：真机第二会话锁与真实宿主 git 工作流/清理端到端仍挂账 3.2；`onAgentSessionClosed` 仅终态释放锁（非终态如 `waiting_input(choice)` 仍持锁至终态清理）留 2.4 生命周期设计；`ReleaseTaskRepoSessionLock` 按 taskID 释放全部 attempt（迟到回调可能误放新 attempt）建议后续按 attempt 精确；`withHostGitAllowedTask` 对 holder task 的放行范围应尽量限定 provisioning 内部窗口；`TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease` 建议断言 Materialize 错误来源/无 lease 残留并直接覆盖 `MaterializeTaskLease` 自持锁失败释放分支。

## 2026-12-18 任务 2.3 三审（commit 681b9be）

裁决：**REJECT**（上一轮 3 个阻塞项——ctx deadline 竞争、宿主 git config/symbolic-ref 缩写与子命令漏拦、core ctx 取消/超时被包成 busy——均已修复并通过独立复跑：context 用例 `-count=20` 为 20/20 PASS、sandbox 全量与 core 定向 99 项全绿、vet 无输出；但对抗复核在宿主 git 写分类中发现新的实际写绕过：`branchArgsReadOnly` 对 `-v/--verbose/-vv/--color/--no-color/--abbrev/--no-abbrev/-i/--ignore-case/--omit-empty/--no-column/--sort=.../--format=...` 等非 list-only 选项一律置 `read=true` 并放行其后的位置参数，`git branch -v <newbranch>` 被判只读、跳过硬闸而可在活沙箱会话期间宿主创建分支。修复并补分类表断言前不得进入 2.4。）

已复核证据（命令 + 原始输出摘录 + 文件:行号；本轮只读审计，未运行 git 写操作/未启停服务/未改 D:\pieqi 配置/未杀进程；唯一写入为本记录追加）

一、提交范围、红线与台账核对
1. `git log --oneline -6`：
```
56a1c91 docs(sandbox): 记录 2.3 复审 REJECT 与二次修复提交待审
681b9be fix(sandbox): 修复同仓锁 ctx 语义与宿主 git 分类缩写漏拦
9c52c89 docs(sandbox): 记录 2.3 首审 REJECT 与修复提交待复审
f122b33 fix(sandbox): 修复同仓锁新建 worktree 排队与宿主 git 写分类漏拦
2382648 docs(sandbox): 记录 2.3 提交待审
9b4bd91 feat(sandbox): 实现同仓单会话锁与宿主 git 写保护
```
`git show --stat 681b9be`：`5 files changed, 128 insertions(+), 30 deletions(-)`；`git show --numstat --format= 681b9be`：
```
36	26	internal/core/host_git_write_guard.go
9	1	internal/core/sandbox_prod_wiring.go
76	3	internal/core/sandbox_repo_session_lock_test.go
6	0	internal/sandbox/repo_session_lock.go
1	0	internal/sandbox/repo_session_lock_test.go
```
仅相关代码/测试，无配置/服务/前端/无关文件。文档提交 `56a1c91` 仅 `docs/notes/sandbox-mvp-progress.md`（2/1）与本 `docs/notes/sandbox-mvp-supervision.md`（109/0）。
2. **台账笔误核对**：`docs/notes/sandbox-mvp-progress.md:24` 把最新修复 commit 写成 `0ca01dc`；实测 `git cat-file -t 0ca01dc` → `fatal: Not a valid object name 0ca01dc`（rc=128），`git cat-file -t 681b9be` → `commit`。实际代码修复提交为 `681b9be`（`56a1c91` 的 diff 亦只改台账/监督文档），请协调者更正台账。
3. 红线：
```
STATUS: ?? .tmp-g3c-optin-run/
HEAD=56a1c91 BRANCH=sandbox-mvp/mvp
UPSTREAM: fatal: no upstream configured for branch 'sandbox-mvp/mvp'
REMOTE_CONTAINS_681=0
LSREMOTE bytes=0
CHECK_BYTES=0
FORBIDDEN_DIFF=0
PROBE_REPO=128
PROBE_SCRATCH: ls: cannot access '/d/pieqi/data/.mvp-probe': No such file or directory
OPTIN_IN_GIT: fatal: path '.tmp-g3c-optin-run' exists on disk, but not in '681b9be' rc=128
```
即仅 `?? .tmp-g3c-optin-run/`（未进 commit）、无 upstream/远端未含 681b9be/`ls-remote` 空、`git show --check --format= 681b9be | wc -c` = 0、对 `internal/config config.example.yaml config.yaml cmd services web` 的 diff 字节数 0、scratch `.mvp-probe` 不存在。
4. blob 格式：对 5 个改动文件逐一 `git show 681b9be:<file> | tr -d '\r' | gofmt -d | wc -c` 全为 0（`host_git_write_guard.go`/`sandbox_prod_wiring.go`/`sandbox_repo_session_lock_test.go`/`repo_session_lock.go`/`repo_session_lock_test.go`）。

二、上一轮 3 个阻塞项逐条验证（已修复）

1. ctx deadline 竞争（上轮四.1）——修复成立，20/20 稳定通过
   - `internal/sandbox/repo_session_lock.go:351-354` 仍取 `min(now+timeout, ctx.Deadline())`；`:385-395` 到 deadline 分支先取 `ctx.Err()`（`:386-389`，覆盖已取消/已置位超时），再新增 `if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) { ... return nil, context.DeadlineExceeded }`（`:390-395`），与锁 timeout 先到的 busy 分支（`:396-405`）分离；`select <-ctx.Done()` 立即返回 `ctx.Err()`（`:415-420`）保留。
   - `internal/sandbox/repo_session_lock_test.go:188` 增加 `defer l.Release()`；`:192-201` 断言取消等待错误 `errors.Is(err, context.DeadlineExceeded)` 且耗时 ≤1s。
   - 独立复跑（未设 `GOTMPDIR`，`GOTMPDIR_ENV:` 空）：`go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v` → `T20_EXIT=0`，`grep -c '^--- PASS'`=20、`grep -c '^--- FAIL'`=0，末行 `ok pieqi/internal/sandbox 2.100s`。上轮 6/10 失败不再出现。
2. 宿主 git 分类漏拦（上轮四.2 指定的 config/symbolic-ref）——指定形态已修，但仍有新阻塞漏拦（见四）
   - `internal/core/host_git_write_guard.go:90-123` `configArgsReadOnly`：`--edit/-e/--unset/--unset-all/--add/--replace-all/--remove-section/--rename-section/--set` 精确拒绝（`:96-100`）；`--file/-f/--type/--default` 消费值且缺值判写（`:104-108`）；任何其他 `-` 开头选项一律 `return false`（`:110-112`，覆盖 `--edi`/`--unset-a`/`--remove-s` 等缩写）；无读标志时仅 `positional == 1 && isConfigKeyArg(lastPos)`（带 `.` 的单键读）放行（`:118-123`），故 `config edit`/`--file f edit` 判写。
   - `internal/core/host_git_write_guard.go:136-149` `symbolic-ref`：仅精确 `--short/--quiet/-q/--` 跳过，其余任何 `-` 开头（`-d`/`-dq`/`--del`/`--delete` 及其它未知/缩写）直接判写；其余位置参数 `>=2` 判写。
   - 断言：`internal/core/sandbox_repo_session_lock_test.go:78-84` 含 `config edit`、`config --file f edit`、`config --edi`、`config --unset-a`、`config --remove-s`、`symbolic-ref --del`、`symbolic-ref -dq`；`:19-48` 只读表含 `symbolic-ref -q --short`/`config --get`/`config user.name`/`config --file f user.name` 等。定向测试 `TestGitArgsMutateRepo_Classifier` PASS（见三.3）。
3. core ctx 错误语义（上轮四.3）——修复成立
   - `internal/core/sandbox_prod_wiring.go:47-48` 新增 `SandboxWiringCodeRepoSessionCanceled="sandbox_repo_session_canceled"`、`SandboxWiringCodeRepoSessionTimeout="sandbox_repo_session_timeout"`；`:763-775` 对 Acquire 错误按 `code != ""`、`errors.Is(err, context.Canceled)`、`errors.Is(err, context.DeadlineExceeded)`、default 分支处理，ctx 两类不再落 `sandbox_repo_session_busy`，且 `Err: err` 保留 `errors.Is` 链（`Unwrap` 既有实现）。
   - 测试 `internal/core/sandbox_repo_session_lock_test.go:495-536` `TestSandboxRepoSessionLock_CoreContextErrorsNotBusy`：真实 fake `.git` 目录持锁后，`context.WithTimeout(80ms)` 穿 `EnsureTaskReady` 断言 `errors.Is(err, context.DeadlineExceeded)` 且 `SandboxWiringErrorCode(err)==SandboxWiringCodeRepoSessionTimeout`（非 busy）；已取消 ctx 走 `acquireRepoSessionLock` 断言 `errors.Is(err, context.Canceled)` 且 code 为 `SandboxWiringCodeRepoSessionCanceled`。定向复跑 PASS（见三.3）。

三、独立复跑（未设 GOTMPDIR；工作目录 `/d/code/go/pieqi-v5`）
1. `env | grep -E '^GOTMPDIR='` → 无输出。
2. `go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v` → `T20_EXIT=0`，`--- PASS`=20 / `--- FAIL`=0（见二.1）。
3. `go test ./internal/core -run "TestGitArgsMutateRepo_Classifier|TestSandboxRepoSessionLock_|TestHostGitGuard_AllowsOnlyHolderTaskContext|TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt|TestWorktree|TestHostGit" -count=1 -v` → `CORE_EXIT=0`，`PASS_CNT=99` / `FAIL_CNT=0`，`ok pieqi/internal/core 47.137s`；关键项：
```
--- PASS: TestGitArgsMutateRepo_Classifier (0.00s)
--- PASS: TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease (1.70s)
--- PASS: TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning (1.22s)
--- PASS: TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease (0.41s)
--- PASS: TestSandboxRepoSessionLock_ReleaseTaskDirectional (0.21s)
--- PASS: TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup (1.43s)
--- PASS: TestHostGitGuard_AllowsOnlyHolderTaskContext (0.78s)
--- PASS: TestSandboxRepoSessionLock_CoreContextErrorsNotBusy (0.29s)
```
4. `go test ./internal/sandbox/... -count=1` → `SANDBOX_EXIT=0`：`ok pieqi/internal/sandbox 16.056s`、`ok pieqi/internal/sandbox/pipe 2.676s`。
5. `go vet ./internal/sandbox/... ./internal/core/...` → `VET_EXIT=0`，无输出。

四、新发现的阻塞问题（必须修复后再审）

**阻塞：`branchArgsReadOnly` 把 `git branch -v <newbranch>` 等实际创建分支的写命令判为只读，宿主 git 写闸被绕过**
- 代码：`internal/core/host_git_write_guard.go:48-84`。`-v/-vv/--verbose/--no-color/--color/--no-abbrev/--abbrev/-i/--ignore-case/--omit-empty/--no-column`（`:56-57,70-74`）及 `--sort=.../--format=...` 等（`:67-73`）均置 `read=true`；`:75-79` default 在 `read` 为真时对后续非 `-` 位置参数直接 `i++; continue`，循环结束 `:83` 返回 `read`（true）→ `gitArgsMutateRepo` 在 `:134-135` 返回 `false` → `internal/core/host_git.go:81-86` 跳过 `ensureNoActiveSandboxSessionForHostGit`。
- 本地 git 2.56.0.windows.4 只读探针（未执行任何写命令；用非法 refname 回避真分支创建）：
```
branch [-v] rc=128 :: fatal: 'bad..name' is not a valid branch name|hint: See 'git help check-ref-format'|
branch [--verbose] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [-vv] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--no-color] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--color] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--no-abbrev] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--abbrev] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [-i] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--ignore-case] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--omit-empty] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--no-column] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--sort=-committerdate] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
branch [--format=%(refname)] rc=128 :: fatal: 'bad..name' is not a valid branch name|...
```
对照：`git branch --list 'bad..name'` rc=0 输出空；`--contains HEAD`/`--merged HEAD`/`--no-merged HEAD`/`--points-at HEAD` 加位置参数均 rc=0（list-only 过滤，不尝试建分支）；`-a`/`-r` 加 branch name 报 `fatal: the -a, and -r, options to 'git branch' do not take a branch name.`（rc=128）。上述 `fatal: ... is not a valid branch name` 来自 create_branch 路径，且 `git branch -h` 的创建语法 `git branch [<options>] [-f] [--recurse-submodules] <branch-name> [<start-point>]` 的 `<options>` 含 `-v`/颜色等。即 `git branch -v newbranch`（合法新名）会实际创建分支，却被分类表判只读放行；活沙箱会话期间宿主分支创建不受同仓锁守卫拦截，违反任务 2.3「宿主 git 写操作前检查无活沙箱会话」与分类函数注释的 fail-closed 原则。
- 修复要求：`branch` 分类中位置参数只能在明确的只读列表语义下放行（例如要求 `-l/--list` 或经 `git branch -h`/实测确认 list-only 的过滤选项；`-v`/颜色/`--abbrev`/`-i`/`--sort`/`--format` 等与非空位置参数共存时判写）；补分类表用例（至少 `{"branch","-v","newbranch"}`、`{"branch","-vv","newbranch"}`、`{"branch","--no-color","newbranch"}`、`{"branch","-i","newbranch"}`、`{"branch","--omit-empty","newbranch"}`、`{"branch","--sort=-committerdate","newbranch"}`、`{"branch","--format=%(refname)","newbranch"}`），并保留现有只读列表形式（`branch -l feat*`、`--show-current`、`-a`/`-r` 无位置参数等）断言。

五、结论与放行条件
- 结论：**REJECT**；不得进入 2.4。上轮 3 个阻塞项均已实修并独立复跑通过，但新发现 `branch` 分类的 fail-open 实际写绕过（`git branch -v <name>` 等会创建分支却跳过宿主 git 写闸），属任务 2.3 安全边界阻塞项。
- 修复后复审要求：新 commit（仅代码/测试，说明 WHY）；修正后分类表须覆盖上述 branch 写形态并保留只读列表断言；复跑 `go test ./internal/sandbox/... -count=1`、`go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v`（须 20/20 PASS）、core 定向（含 `TestGitArgsMutateRepo_Classifier`）、`go vet ./internal/sandbox/... ./internal/core/...`；确认无 push/无 `config`/`cmd`/`services`/`web` 改动、`.tmp-g3c-optin-run/` 未进 commit、`.mvp-probe` 状态与 `gofmt` 干净；同时更正进度台账 `progress.md:24` 的 `0ca01dc` 笔误为 `681b9be`。
- 非阻塞风险/后续（沿用上轮）：真机第二会话锁与宿主 git 工作流/清理端到端仍挂账 3.2；`onAgentSessionClosed` 仅终态释放锁留 2.4 生命周期设计；`ReleaseTaskRepoSessionLock` 按 taskID 全 attempt 释放建议按 attempt 精确；`withHostGitAllowedTask` 放行窗口宜收敛到 provisioning 内部；`Acquire` 仅在等待 deadline 分支显式校验 ctx deadline，未竞争时仍依赖 `ctx.Err()`（标准语义，可留意）；已放行只读子命令如 `diff/log` 的 `--output=<file>` 等输出型选项会写宿主文件但非仓库元数据写入，是否纳入写闸范围可后续澄清。

## 2026-12-18 任务 2.3 四审（commit 46f1948）

裁决：**REJECT**（三审唯一阻塞项 `git branch -v <newbranch>` 等非 list 模式位置参数已按修复提交收紧并复跑通过；但对抗复核发现宿主 git 写分类仍有新的实际写绕过：`branch` 值选项把 `-l/--list` 吞作自身选项值后分类仍进入 listMode 放行位置参数、`stash` 隐式 push 被 `firstGitPositional` 误判为 list/show 只读、以及无条件白名单中的 `merge-tree --write-tree` 会写对象库。修复并补分类表断言前不得进入 2.4。）

已复核证据（命令 + 原始输出摘录 + 文件:行号；本轮只读审计，未运行仓库写操作/未执行 git push/未启停服务/未改 D:\pieqi 配置/未杀进程；唯一写入为本记录追加。探针使用非法 refname/不存在 tag 与当前无 tracked 改动的干净工作树，执行前后 `git status --short` 均仅 `?? .tmp-g3c-optin-run/`、`git stash list | wc -l` 前后均为 0）

一、提交范围、红线与台账核对
1. `git show --stat 46f1948`：
```
46f1948 fix(sandbox): 收紧 branch 位置参数判写（仅 --list 模式允许模式串）
 internal/core/host_git_write_guard.go           | 22 +++++++++++++++-------
 internal/core/sandbox_repo_session_lock_test.go | 15 +++++++++++++++
 2 files changed, 30 insertions(+), 7 deletions(-)
```
`git show --numstat --format= 46f1948`：`15 7 internal/core/host_git_write_guard.go`、`15 0 internal/core/sandbox_repo_session_lock_test.go`。文档提交 `4f45916`：`3 1 docs/notes/sandbox-mvp-progress.md`、`101 0 docs/notes/sandbox-mvp-supervision.md`。仅相关代码/测试/台账/监督文档，无 `internal/config`/`config.example.yaml`/`config.yaml`/`cmd`/`services`/`web` 改动：`git diff 681b9be 46f1948 -- internal/config config.example.yaml config.yaml cmd services web | wc -c`=0，`git diff 56a1c91 4f45916 -- ... | wc -c`=0。
2. 红线（`HEAD=4f45916`，`BRANCH=sandbox-mvp/mvp`）：
```
STATUS: ?? .tmp-g3c-optin-run/
UPSTREAM: fatal: no upstream configured for branch 'sandbox-mvp/mvp'  (rc=128)
git cat-file -t .mvp-probe: fatal: Not a valid object name .mvp-probe  (rc=128)
ls /d/pieqi/data/.mvp-probe: No such file or directory
git cat-file -t .tmp-g3c-optin-run: fatal: Not a valid object name .tmp-g3c-optin-run  (rc=128)
git ls-remote 2>/dev/null | wc -c = 656
git ls-remote 2>/dev/null | grep -c 46f1948 = 0
git ls-remote 2>/dev/null | grep -c sandbox-mvp = 0
git show --check --format= 46f1948 | wc -c = 0 ; 4f45916 = 0
```
本轮 `ls-remote` 返回 656 字节（远端可达，列出 `refs/heads/main` 等 10 行，无 `46f1948`、无 `sandbox-mvp/mvp` 分支），与三审时 `LSREMOTE bytes=0` 的瞬时网络差异不影响结论：未 push、无 upstream、`.mvp-probe` 不存在、`.tmp-g3c-optin-run/` 未入库。
3. blob 格式：`git show 46f1948:<file> | tr -d '\r' | gofmt -d | wc -c`，`host_git_write_guard.go`=0、`sandbox_repo_session_lock_test.go`=0。
4. 台账笔误：`docs/notes/sandbox-mvp-progress.md:24` 已改为 `9b4bd91` + `f122b33` + `681b9be` + `46f1948`；全文 `grep -n "0ca01dc"` 仅命中 `:62` 的「原误写 `0ca01dc` 不存在」说明行；`:61-62` 已记三审 REJECT 与修复提交见上表。`681b9be`/`46f1948` 笔误已修正。非阻塞：`:24` 状态列仍写 `submitted（二修后待复审）`，措辞陈旧（应为四审待审/当前结论）。

二、三审唯一阻塞项验证（branchArgsReadOnly 修复主体成立）
1. `internal/core/host_git_write_guard.go:48-92` 现引入 `listMode`：仅 `-l`/`--list` 置 `listMode=true`（`:57-60`），`-v/-vv/--verbose/--no-color/--color/--column/--no-column/--abbrev/--no-abbrev/--omit-empty/-i/--ignore-case` 等只置 `read=true`（`:61-66`），default 仅在 `listMode && !strings.HasPrefix(a,"-")` 放行位置参数（`:80-88`）；因此三审列出的 `{"branch","-v","newbranch"}` 等形态判写。
2. `internal/core/sandbox_repo_session_lock_test.go:62-76` 已加入三审要求的写用例：`-v/-vv/--verbose/--no-color/--color/--no-abbrev/--abbrev/-i/--ignore-case/--omit-empty/--no-column/--sort=-committerdate/--format=%(refname)/-a/--show-current` + `newbranch`；只读表 `:24-30` 保留 `--show-current`、`-l`、`-l feat*`、`-a`、`-r`、`-v`、`--contains main`。
3. 但该消费逻辑仍有边界缺陷（见四.1）。

三、独立复跑（未设 GOTMPDIR，`GOTMPDIR_ENV:` 为空；工作目录 `/d/code/go/pieqi-v5`）
1. `go test ./internal/sandbox/... -count=1` → `SANDBOX_EXIT=0`：
```
ok  	pieqi/internal/sandbox	16.274s
ok  	pieqi/internal/sandbox/pipe	2.705s
```
2. `go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v` → `T20_EXIT=0`，`--- PASS`=20、`--- FAIL`=0，末行 `ok pieqi/internal/sandbox 2.142s`。
3. `go test ./internal/core -run "TestGitArgsMutateRepo_Classifier|TestSandboxRepoSessionLock_|TestHostGitGuard_AllowsOnlyHolderTaskContext|TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt|TestWorktree|TestHostGit" -count=1 -v` → `CORE_EXIT=0`，`PASS_CNT=99`、`FAIL_CNT=0`，`ok pieqi/internal/core 46.740s`；关键项：
```
--- PASS: TestGitArgsMutateRepo_Classifier (0.00s)
--- PASS: TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease (1.91s)
--- PASS: TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning (1.30s)
--- PASS: TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease (0.34s)
--- PASS: TestSandboxRepoSessionLock_ReleaseTaskDirectional (0.21s)
--- PASS: TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup (1.51s)
--- PASS: TestHostGitGuard_AllowsOnlyHolderTaskContext (0.77s)
--- PASS: TestSandboxRepoSessionLock_CoreContextErrorsNotBusy (0.30s)
```
4. `go vet ./internal/sandbox/... ./internal/core/...` → `VET_EXIT=0`，无输出。

四、新发现的阻塞问题（必须修复后再审）

**阻塞 1：`branchArgsReadOnly` 对含值选项的值参数判断与 git 实际解析不一致，`git branch --sort --list <newbranch>` / `--format --list <newbranch>` / `--sort -l` / `--format -l` 被判只读，实际走建分支写路径**
- 代码：`internal/core/host_git_write_guard.go:67-73` 仅在「下一参数不以 `-` 开头」时才消费值：`if i < len(rest) && !strings.HasPrefix(rest[i], "-") { i++ }`。git parse-options 对这些选项会无条件把下一个 token 当选项值，即使它以 `-` 开头。于是 `git branch --sort --list newbranch`：分类器把 `--list` 留在原位，下一轮 `:57-60` 置 `listMode=true`，`:84-87` 放行 `newbranch` 并返回只读；而 git 把 `--list` 吞作 `--sort` 的值，`newbranch` 成为位置分支名走创建路径。
- 本地 git 2.56.0.windows.4 只读探针（用非法 refname 回避真创建；命令均未写仓库）：
```
$ git branch --sort --list 'bad..name'
fatal: 'bad..name' is not a valid branch name
hint: See 'git help check-ref-format'
rc=128
$ git branch --format --list 'bad..name'
fatal: 'bad..name' is not a valid branch name
rc=128
$ git branch --sort -l 'bad..name'
fatal: 'bad..name' is not a valid branch name
rc=128
$ git branch --format -l 'bad..name'
fatal: 'bad..name' is not a valid branch name
rc=128
$ git branch --contains --list 'bad..name'
error: malformed object name --list  (rc=129)
$ git branch --merged --list 'bad..name'
fatal: malformed object name --list  (rc=128)
$ git branch --points-at --list 'bad..name'
error: malformed object name '--list'  (rc=129)
```
输出 `fatal: 'bad..name' is not a valid branch name` 说明 `--list`/`-l` 被 `--sort`/`--format` 消费，`bad..name` 已进入 `create_branch` 路径（对照有效分支名即实际创建）；而分类器对这 4 组形态返回 `false`（只读，跳过 `internal/core/host_git.go:82-86` 的 `ensureNoActiveSandboxSessionForHostGit`）。`--contains/--merged/--points-at` 组虽因畸形对象名报错未写，但同样与分类器对 `--list` 的认知不一致，应按同一规则修正。
- 修复要求：`--contains/--no-contains/--merged/--no-merged/--points-at/--sort/--format` 这些含值选项下一参数一律消费（无论是否以 `-` 开头；缺值直接判写），不得让被吞作值的 `-l/--list` 置 `listMode`；补分类表写用例至少 `{"branch","--sort","--list","newbranch"}`、`{"branch","--format","--list","newbranch"}`、`{"branch","--sort","-l","newbranch"}`、`{"branch","--format","-l","newbranch"}`，并保留 `{"branch","-l","feat*"}`、`{"branch","--list","--contains","main","feat*"}` 等只读断言（注意 `--list` 之后的合法 pattern 仍应只读）。

**阻塞 2：`stash` 隐式 push 被误判只读：`git stash -m list`（及 `-m show`、`-- list`、`-p list`）实为 `stash push` 写入，分类器返回只读**
- 代码：`internal/core/host_git_write_guard.go:170-172` 用 `sc := firstGitPositional(rest); return sc != "list" && sc != "show"`。`firstGitPositional`（`:38-46`）跳过所有 `-` 前缀参数后取第一个非选项词，因此 `git stash -m list` 得到 `sc="list"` → 判只读。
- git 源码事实（`https://raw.githubusercontent.com/git/git/v2.56.0/builtin/stash.c` 实取）：`cmd_stash` 的顶层 `OPT_SUBCOMMAND` 解析使用 `PARSE_OPT_SUBCOMMAND_OPTIONAL | PARSE_OPT_KEEP_UNKNOWN_OPT`；无显式子命令时（首 token 为未知选项如 `-m`、`-q`、`--`）`fn` 为 NULL，随后执行 `strvec_push(&args, "push"); strvec_pushv(&args, argv);` 以 `push_assumed=1` 调 `push_stash`；`-m list` 中 `-m` 消费 `list` 为消息后无残余非选项，按 prompt 假设完整执行 push（若 `-p` 置 `force_assume` 亦允许残余 pathspec）。
- 本地探针（当前无 tracked 改动，执行前后 stash 数 0、status 不变；证明 git 将 `-m list` 解析为 push 而非 list 子命令）：
```
$ git stash -m list
No local changes to save
rc=0
stash_before=0 -> stash_after=0
status_before=[?? .tmp-g3c-optin-run/ ] -> status_after=[?? .tmp-g3c-optin-run/ ]
```
- 修复要求：仅当 `rest[0]` 严格等于 `"list"` 或 `"show"`（显式子命令在首位）时才允许只读路径；`stash` 空参数与任何选项前置/隐式 push 均判写。补分类表写用例至少 `{"stash","-m","list"}`、`{"stash","--message","list"}`、`{"stash","-m","show"}`、`{"stash","--","list"}`、`{"stash","-p","list"}`（保留 `{"stash","list"}`、`{"stash","show","-p"}` 只读）。

**阻塞 3（同属宿主 git 写分类 fail-open）：`merge-tree` 被无条件列为只读，但 `--write-tree` 会真实写入对象库**
- 代码：`internal/core/host_git_write_guard.go:176-181` 把 `"merge-tree"` 放在无条件 `return false`（只读）白名单；`git merge-tree -h` 输出：
```
usage: git merge-tree [--write-tree] [<options>] <branch1> <branch2>
    --write-tree          do a real merge instead of a trivial merge
```
`--write-tree` 会向同一 `git-common-dir` 对象库写入 tree/冲突对象，属于仓库写操作，却跳过宿主 git 写闸（`internal/core/host_git.go:82-86`）。未执行该写命令（仅查 help 与静态分类）。修复要求：将 `merge-tree` 移出无条件只读白名单（或至少对 `--write-tree`、`--stdin` 等写形态 fail-closed 判写），补分类表用例 `{"merge-tree","--write-tree","HEAD","HEAD"}` 与 `{"merge-tree","--stdin"}` 判写。

五、其余指定子命令复核（未发现实际写绕过，列出证据与残留非阻塞项）
- `tag`：`git tag -h` 明确区分创建/删除/列表语法。探针（不存在 tag/非法 refname）：
```
tag -l -d no-such-tag-4th-zzz -> error: options '-d' and '-l' cannot be used together (rc=129)
tag -l --delete no-such-tag-4th-zzz -> error: options '--delete' and '--list'... (rc=129)
tag --list -d no-such-tag-4th-zzz -> error: options '-d' and '--list' cannot be used together (rc=129)
tag -l -f bad..name / tag -l -a -m msg bad..name / tag -l --trailer a=b bad..name / tag -l -F /nonexistent... -> usage (rc=129)
tag -l --create-reflog bad..name -> rc=0 无输出；tag -l --cleanup strip bad..name -> rc=0 无输出
```
即 `-l/--list` 与写选项组合时 git 拒绝或仍为纯列表；无实际写绕过（但分类器对 `tag -l -d/-f/-a` 仍返回只读、跳过写闸后由 git 报错，属 fail-open 余量，建议收紧为非阻塞加固）。
- `remote`：`git remote -h` 仅 `-v/--verbose` 可置子命令前且为布尔；写子命令 `add/rename/remove/set-head/prune/update/set-branches/set-url` 由 `firstGitPositional` 判写，`get-url`/`show` 只读，无值选项前置绕过。
- `reflog`：实取 `builtin/reflog.c`，`cmd_reflog` 用 `OPT_SUBCOMMAND` + `PARSE_OPT_SUBCOMMAND_OPTIONAL | PARSE_OPT_KEEP_UNKNOWN_OPT`；只有首个 token 为 `expire/delete/drop/write/import` 等才进写子命令，未知选项在首位时 `fn` 为 NULL 走默认 `cmd_log_reflog`（只读）。分类器对首位选项后的值可能保守判写（如 `reflog -n 5` 得 `sc="5"` 判写），无写绕过。
- `worktree`：只读仅 `list` 子命令；`add/remove/move/prune/lock/unlock/repair` 均非 `list` 判写。
- `symbolic-ref`：`--short/--quiet/-q/--` 之外任何 `-` 开头（含 `-m`、`--recurse/--no-recurse`、`-d`、`--delete`、缩写）均 `return true` 判写，位置参数 `>=2` 判写；仅存在把 `--recurse/--no-recurse` 等只读选项误判写的保守问题。`-m` 带值写操作也被判写。
- `config`：`configArgsReadOnly`（`:98-131`）含值选项 `--file/-f/--type/--default` 无条件消费下一参数（与 git 一致，不管是否 `-` 开头），写选项精确拒绝，未知/缩写 `-` 开头 fail-closed，无 `--edit`/缩写/位置参数绕过。
- 非阻塞沿袭：已放行只读子命令的 `diff/log/show --output=<file>` 可写宿主文件（非仓库元数据）、`cat-file --filters` 可能触发外部 filter；真机第二会话锁 / 宿主 git 工作流与清理端到端仍挂账 3.2；`onAgentSessionClosed` 仅终态释放锁留 2.4；`ReleaseTaskRepoSessionLock` 按 taskID 全 attempt 释放建议按 attempt 精确；`withHostGitAllowedTask` 放行窗口宜收敛到 provisioning 内部；`progress.md:24` 状态文案 `submitted（二修后待复审）` 陈旧。

六、结论与放行条件
- 结论：**REJECT**；不得进入 2.4。三审 branch `-v/-vv/--color/... + newbranch` 阻塞项确已修复，独立复跑（sandbox 全量、context -count=20 20/20、core 定向 99/99、vet 无输出）全部通过；但复审新发现 3 个实际写分类 fail-open：`branch` 含值选项吞掉 `-l/--list` 后的创建分支绕过、`stash` 隐式 push 被 `firstGitPositional` 误判只读、`merge-tree --write-tree` 对象库写绕过。三者均违反任务 2.3「宿主 git 写操作前检查无活沙箱会话」安全边界，必须修复并补分类表断言。
- 修复后复审要求：新 commit（仅代码/测试并写 WHY，不混入无关改动）；修复上述三处并补对应分类表写/只读用例；复跑 `go test ./internal/sandbox/... -count=1`、`go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v`（须 20/20 PASS）、core 定向（含 `TestGitArgsMutateRepo_Classifier`）、`go vet ./internal/sandbox/... ./internal/core/...`；确认无 push/无 `config`/`cmd`/`services`/`web` 改动、`.tmp-g3c-optin-run/` 未进 commit、`.mvp-probe` 状态与 `gofmt` 干净；同步更正 `progress.md` 中 2.3 状态文案与四审记录。

## 2026-12-18 任务 2.3 五审（commit ec12840）

裁决：**REJECT**（四审 3 项中 `branch` 值选项与 `stash` 两项已实修并有分类表断言；但 `merge-tree` 阻塞项未真正修复：本地 git 2.56.0.windows.4 实测**普通 `git merge-tree b1 b2` 默认就是 `--write-tree` 现代写对象库模式**，且接受长选项缩写 `--write-tre/--write/--std/--stdi`，分类器均判只读；另对抗复核发现 `tag` 忽略 `--` 分隔符，`git tag -- -l <commit>` 等实际写命令被判只读。修复并更正测试断言前不得进入 2.4。）

已复核证据（命令 + 原始输出摘录 + 文件:行号；本轮只读审计：未执行 git 写命令/未 push/未启停服务/未改 D:\pieqi 配置/未杀进程；探针只用非法 refname 或不存在的 commit/ref 触发错误路径，未创建对象/分支/tag；执行前后 `git status --short` 均仅 `?? .tmp-g3c-optin-run/`）

一、提交范围、红线、格式与台账
1. `git show --stat ec12840`：
```
ec12840 fix(sandbox): 修复宿主 git 分类剩余写绕过（branch 值选项/stash/merge-tree）
 internal/core/host_git_write_guard.go           | 32 +++++++++++++++++++++----
 internal/core/sandbox_repo_session_lock_test.go | 24 +++++++++++++++++++
 2 files changed, 51 insertions(+), 5 deletions(-)
```
`git show --numstat --format= ec12840`：`27 5 internal/core/host_git_write_guard.go`、`24 0 internal/core/sandbox_repo_session_lock_test.go`。文档提交 `bfc52b7`：`docs/notes/sandbox-mvp-progress.md`、`docs/notes/sandbox-mvp-supervision.md`。范围红线：
```
$ git diff 46f1948 ec12840 -- internal/config config.example.yaml config.yaml cmd services web | wc -c
0
$ git diff 4f45916 bfc52b7 -- internal/config config.example.yaml config.yaml cmd services web | wc -c
0
$ git show ec12840 --check --format= | wc -c
0
$ git show bfc52b7 --check --format= | wc -c
0
$ git show ec12840:internal/core/host_git_write_guard.go | tr -d '\r' | gofmt -d | wc -c
0
$ git show ec12840:internal/core/sandbox_repo_session_lock_test.go | tr -d '\r' | gofmt -d | wc -c
0
```
2. 红线：`HEAD=bfc52b7`、分支 `sandbox-mvp/mvp`；`git status --short` 前后均仅 `?? .tmp-g3c-optin-run/`；`git rev-parse --abbrev-ref --symbolic-full-name @{u}` → `fatal: no upstream configured for branch 'sandbox-mvp/mvp'` rc=128；`ls /d/pieqi/data/.mvp-probe` → `No such file or directory`，`git cat-file -t .mvp-probe` rc=128（`fatal: Not a valid object name .mvp-probe`）；`git cat-file -t .tmp-g3c-optin-run` rc=128（未入库）；`git ls-remote 2>/dev/null | wc -c`=656（远端可达，列出 main 等 10 行），`git ls-remote 2>/dev/null | grep -cE 'ec12840|bfc52b7|sandbox-mvp'`=0（无 push）。
3. 台账：`docs/notes/sandbox-mvp-progress.md:24` 2.3 提交列含 `9b4bd91 + f122b33 + 681b9be + 46f1948 + ec12840`，状态 `submitted（四修后待复审）`、裁决列 `首审/复审/三审/四审 REJECT（四审 3 项已修，待五审）`；`:63` 记录 `ec12840` 修复四审 3 项并补用例；与 `bfc52b7` 在 `ec12840` 之后且记录本次提交待审一致。非阻塞：`docs/notes/sandbox-mvp-progress.md:7` 当前进度仍写「准备进入 2.3」，文案陈旧。

二、四审 3 个阻塞项复核

1. `branch` 含值选项 —— **已修复**。`internal/core/host_git_write_guard.go:67-76` 对 `--contains/--no-contains/--merged/--no-merged/--points-at/--sort/--format` 值选项一律消费下一 token，且缺值或下一 token 以 `-` 开头直接 `return false`（判写 fail-closed），被吞作值的 `-l/--list` 不能再置 `listMode`；仅显式 `-l/--list`（`:57-60`）置 `listMode=true`，位置参数只在该模式放行（`:83-90`）。分类表断言 `internal/core/sandbox_repo_session_lock_test.go:112-117`（`--contains -l`、`--merged -l`、`--sort --list`、`--format --list`、`--sort -l`、`--format -l`）判写，`:24-33` 保留 `branch`、`-l`、`-l feat*`、`-a`、`-r`、`-v`、`--contains main`、`--merged main`、`--sort=-committerdate` 判只读；`TestGitArgsMutateRepo_Classifier` PASS。非阻塞兼容副作用（实测）：
```
$ git branch --sort -committerdate ; echo rc=$?
* sandbox-mvp/mvp
  ...（分支列表省略）
rc=0
```
即合法只读列表形式因值以 `-` 开头现按四审要求 fail-closed 判写；core 生产代码无 `branch --sort` 调用（`grep -rn '"branch"' internal/core --include='*.go'` 仅 `branch <name> <base>` 与 `branch -D`）。

2. `stash` —— **已修复**。`internal/core/host_git_write_guard.go:173-179`：空参数（裸 `git stash` 隐式 push）判写；仅 `rest[0]` 严格等于 `list`/`show` 放行；`-u`、`-m list`、`--message show` 等首 token 非 `list/show` 判写。分类表 `internal/core/sandbox_repo_session_lock_test.go:46-51`（`stash list`、`stash show`、`stash list -n 5` 只读）与 `:119-122`（裸 `stash`、`-u`、`-m list`、`--message show` 判写）覆盖，`TestGitArgsMutateRepo_Classifier` PASS。

3. `merge-tree` —— **未修复（阻塞 1）**。`internal/core/host_git_write_guard.go:180-186` 仅在 token 精确为 `--write-tree` / 前缀 `--write-tree=` / 精确 `--stdin` 时返回 true（写），其余返回 false（只读）。
- 本地 git 2.56.0.windows.4 只读探针（非法 refname 避免真实写对象）：
```
$ git merge-tree no-such-ref-a no-such-ref-b
merge-tree: no-such-ref-a - not something we can merge
rc=1
$ git merge-tree --write-tree no-such-ref-a no-such-ref-b
merge-tree: no-such-ref-a - not something we can merge
rc=1
$ git merge-tree --trivial-merge no-such-ref-a no-such-ref-b
usage: git merge-tree [--write-tree] [<options>] <branch1> <branch2>
   or: git merge-tree [--trivial-merge] <base-tree> <branch1> <branch2>
rc=129
```
普通 2-arg 形式与显式 `--write-tree` 走完全相同的现代模式错误路径，而 `--trivial-merge` 要求 3 个 tree-ish（2-arg 报 usage）。本地安装文档 `D:/program_dev/others/Git/ucrt64/share/doc/git-doc/git-merge-tree.html` 原文：`git merge-tree [--write-tree] [<options>] <branch1> <branch2>`；`This command has a modern --write-tree mode and a deprecated --trivial-merge mode. With the exception of the DEPRECATED DESCRIPTION section at the end, the rest of this documentation describes the modern --write-tree mode.` 即**不带 `--trivial-merge` 的普通 `git merge-tree b1 b2` 就是会写 tree/冲突对象的现代 `--write-tree` 模式**。分类器对 `{"merge-tree","main","feature"}` 返回 false（只读），`internal/core/sandbox_repo_session_lock_test.go:52` 还把该实际写形态列为只读用例，测试期望本身错误。
- 长选项缩写绕过（git parse-options 接受无歧义前缀；对照 `--bogus-opt` 报 unknown option）：
```
OPT=--bogus-opt -> error: unknown option `bogus-opt' rc=129
OPT=--write-tre -> merge-tree: no-such-ref-a - not something we can merge rc=1
OPT=--write-t   -> merge-tree: no-such-ref-a - not something we can merge rc=1
OPT=--write     -> merge-tree: no-such-ref-a - not something we can merge rc=1
OPT=--std       -> rc=0
OPT=--stdi      -> rc=0
```
`--write-tre`/`--write-t`/`--write` 等价 `--write-tree`，`--std`/`--stdi` 等价 `--stdin`；分类器精确匹配均漏判为只读，直接绕过宿主 git 写闸（`internal/core/host_git.go:82-86`）。
- 修复要求：`merge-tree` 默认 fail-closed 判写（普通/缩写/`--write-tree`/`--stdin` 全部写）；如要保留只读，仅可显式放行 `--trivial-merge` 且 3 个非选项 tree-ish 的精确只读形态（或整体判写，最保守）。更正 `sandbox_repo_session_lock_test.go:52` 的只读断言，补 `{"merge-tree","main","feature"}`、`{"merge-tree","--write-tre","main","feature"}`、`{"merge-tree","--write","main","feature"}`、`{"merge-tree","--std","HEAD"}` 判写用例及（若保留）`--trivial-merge` 只读用例。

三、额外对抗复核

1. **阻塞 2：`tag` 忽略 `--` 分隔符，实际写命令被判只读**。`internal/core/host_git_write_guard.go:164-170` 无状态扫描整个 `rest`，任意位置出现 `-l`/`--list` 即 `return false`（只读），不考虑 `--` 之后皆为位置参数。探针：
```
$ git check-ref-format refs/tags/-l ; echo rc=$?
rc=0
$ git check-ref-format refs/tags/--list ; echo rc=$?
rc=0
$ git tag -- -l no-such-commit-zzz
fatal: Failed to resolve 'no-such-commit-zzz' as a valid ref.
rc=128
$ git tag -- --list no-such-commit-zzz
fatal: Failed to resolve 'no-such-commit-zzz' as a valid ref.
rc=128
$ git tag -l no-such-commit-zzz ; echo rc=$?
rc=0
```
对照：列表模式 `tag -l <pattern>` rc=0 空输出；`tag -- -l <commit>` 把 `-l` 当合法 tag 名（`check-ref-format refs/tags/-l` rc=0）进入创建分支并解析第二位置参数为 commitish（失败仅因不存在的 commit），若给有效 commit 即创建 tag `-l`；`git tag -d -- -l`/`tag -- --list <commit>` 同理为写。分类器见到 `-l`/`--list` 即判只读并跳过写闸。修复要求：仅解析 `--` 之前的选项；`--` 之后 token 一律视为位置参数，非显式 list 模式（且无写选项）存在位置参数即判写；补 `{"tag","--","-l","HEAD"}`、`{"tag","--","--list","HEAD"}`、`{"tag","-d","--","-l"}` 判写用例并保留 `{"tag","-l","v*"}` 只读断言。

2. `--output[=]` / `cat-file --filters` 收紧复核：`internal/core/host_git_write_guard.go:195-201` 对白名单只读子命令的 `--output`/`--output=` 与 `cat-file` 的 `--filters`/`--filters=` 返回 true（判写）；分类表 `internal/core/sandbox_repo_session_lock_test.go:126-129` 覆盖 `show --output=`、`diff --output`、`log --output=`、`cat-file --filters`，PASS。core 生产 git 调用全量核对（`grep -rn 'runGit(' internal/core`、`grep -rn 'gitOut(' internal/core`）：仅 `rev-parse/status/diff --name-only/worktree list/merge-base/rev-list/show-ref/symbolic-ref --quiet --short/cat-file -e|-p/check-ignore/ls-files/remote/merge/worktree add|remove|prune|move/branch <name> <base>|branch -D`，无 `--output`、无 `cat-file --filters`，不误伤 core 只读调用。另实测 `git diff --out=...` 直接报 `error: invalid option: --out=...` rc=129。
3. 其余指定子命令：`worktree list` 只读、其余 worktree 子命令写；`remote` 仅 `get-url/show` 读；`symbolic-ref` 只读形态严格；`config` 精确只读/缩写 fail-closed；分类表用例 PASS。core 不调用 `stash`/`merge-tree`/`tag`（`grep -rnE '"stash"|"merge-tree"|"tag"' internal --include='*.go' | grep -v _test.go` 仅 `host_git_write_guard.go` 分类代码与 `internal/agent/git_kind.go`）。

四、独立复跑（未设 GOTMPDIR，cwd `/d/code/go/pieqi-v5`）
```
GOTMPDIR_ENV=[]
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.678s
ok  	pieqi/internal/sandbox/pipe	2.662s
SANDBOX_EXIT=0
$ go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v
--- PASS: TestRepoSessionLockSet_ContextCancelAndNonGitFallback (0.08s)  # PASS=20 FAIL=0
PASS
ok  	pieqi/internal/sandbox	2.068s
CTX20_EXIT=0
$ go test ./internal/core -run "TestGitArgsMutateRepo_Classifier|TestSandboxRepoSessionLock_|TestHostGitGuard_AllowsOnlyHolderTaskContext|TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt|TestWorktree|TestHostGit" -count=1 -v
--- PASS: TestGitArgsMutateRepo_Classifier (0.00s)
--- PASS: TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease (1.87s)
--- PASS: TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning (1.26s)
--- PASS: TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease (0.36s)
--- PASS: TestSandboxRepoSessionLock_ReleaseTaskDirectional (0.17s)
--- PASS: TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup (1.43s)
--- PASS: TestHostGitGuard_AllowsOnlyHolderTaskContext (0.77s)
--- PASS: TestSandboxRepoSessionLock_CoreContextErrorsNotBusy (0.30s)
PASS_CNT=99 FAIL_CNT=0
ok  	pieqi/internal/core	44.593s
CORE_EXIT=0
$ go vet ./internal/sandbox/... ./internal/core/...
VET_EXIT=0  # 输出 0 字节
```
复跑全绿，但 `TestGitArgsMutateRepo_Classifier` 通过只说明实现与当前（含错误的 merge-tree 只读期望）一致，不抵消上述实际写 fail-open。

五、非阻塞风险/挂账（沿袭）
- 真机第二会话锁、宿主 git 工作流与清理端到端仍挂账 3.2（按协调者要求注明非阻塞）。
- `onAgentSessionClosed` 仅终态释放锁留 2.4；`ReleaseTaskRepoSessionLock` 按 taskID 全 attempt 释放建议按 attempt 精确；`withHostGitAllowedTask` 放行窗口宜收敛到 provisioning 内部；`Acquire` 仅在等待分支校验 ctx deadline 依赖标准 `ctx.Err()`。
- `branch --sort -committerdate` 等以 `-` 开头值的合法只读列表形式会按 fail-closed 判写（保守，无 core 调用，已实测 rc=0）。
- `diff/log/show --output=<file>` 写宿主文件与 `cat-file --filters` 触发外部 filter 已按写判；`stash list/show` 未做紧化但无 push 能力。
- `progress.md:7` 进度摘要仍写「准备进入 2.3」（文案陈旧，非阻塞）。

六、结论与放行条件
- 结论：**REJECT**；不得进入 2.4。四审 `branch`/`stash` 两项确已修复、独立复跑（sandbox 全量、context 20/20、core 定向 99/99、vet 无输出）全部通过；但 `merge-tree` 阻塞项未真实修复（普通 2-arg 默认写对象库 + 长选项缩写漏判，且测试把普通形态断言为只读），并新确认 `tag -- -l/--list` 实际写 fail-open。
- 修复后复审要求：新 commit（仅代码/测试并写 WHY，不混入无关改动）；修复 `merge-tree` 默认/缩写判写与 `tag --` 判写并更正/补分类表用例；复跑 `go test ./internal/sandbox/... -count=1`、`go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v`（须 20/20 PASS）、core 定向（含 `TestGitArgsMutateRepo_Classifier`）、`go vet ./internal/sandbox/... ./internal/core/...`；确认无 push/无 `config`/`cmd`/`services`/`web` 改动、`.tmp-g3c-optin-run/` 未进 commit、`.mvp-probe` 状态与 blob gofmt/`git show --check` 干净；同步更新进度台账（含当前进度摘要文案）。
## 2026-12-18 任务 2.3 六审（commit 52222c2）

裁决：**PASS**（五审两项阻塞已真实修复并有分类表断言；额外收紧的 config scope 只读选项正确；独立复跑全绿；可以进入 2.4。真机第二会话/宿主 git 工作流端到端归 3.2 注明非阻塞；其余边角非阻塞项单列。）

已复核证据（命令 + 关键原始输出摘录 + 文件:行号；本轮只读审计：未写业务代码/测试、未运行 git 写操作、未启停服务、未改 `D:\pieqi` 配置、未杀进程；唯一写入为本监督记录追加，未 commit；审计前 `git status --short` 仅 `?? .tmp-g3c-optin-run/`）

一、提交范围、红线、格式与台账
1. 提交与父链：`git show --stat 52222c2`：
```
52222c2 fix(sandbox): merge-tree 默认判写、tag 解析 -- 分隔符并补齐分类用例
 internal/core/host_git_write_guard.go           | 45 +++++++++++++++++++------
 internal/core/sandbox_repo_session_lock_test.go | 14 +++++++-
 2 files changed, 48 insertions(+), 11 deletions(-)
```
`git show --numstat --format= 52222c2` → `35 10 internal/core/host_git_write_guard.go`、`13 1 internal/core/sandbox_repo_session_lock_test.go`。父链：
```
52222c2823... bfc52b7d36...
c2f0271610... 52222c2823...
5d809e6260... c2f0271610...
```
`HEAD=5d809e626084f888cb1aecace24a790d866cccdd`、分支 `sandbox-mvp/mvp`；`git log --oneline ec12840..HEAD` 为 `5d809e6`（docs 台账修正）/ `c2f0271`（docs 五审记录）/ `52222c2`（修复）/ `bfc52b7`（docs 四审记录）。`git diff --name-only ec12840 HEAD` 仅 `docs/notes/sandbox-mvp-progress.md`、`docs/notes/sandbox-mvp-supervision.md`、`internal/core/host_git_write_guard.go`、`internal/core/sandbox_repo_session_lock_test.go`。
2. 红线：`git diff --name-only ec12840 HEAD -- internal/config config.yaml config.example.yaml cmd services web | wc -l` → `0`。`git rev-parse --abbrev-ref --symbolic-full-name '@{u}'` → `fatal: no upstream configured for branch 'sandbox-mvp/mvp'`（rc=128）；`git branch -r --contains 52222c2` 空（rc=0）。远端核验：直连 `git ls-remote --heads origin sandbox-mvp/mvp` 因网络 `Recv failure: Connection was reset` rc=128；按本机约定一次性走 SOCKS 代理重试（`socks5h://127.0.0.1:1080`）→ 无输出、rc=0（origin 无 `sandbox-mvp/mvp` 分支）。无 push。
3. 工作区与探针：`git status --short`（审计前/测试后）仅 `?? .tmp-g3c-optin-run/`；`git ls-files | grep -E 'tmp-g3c|mvp-probe'` → `none`；`git cat-file -e 52222c2:.tmp-g3c-optin-run` → `fatal: ... exists on disk, but not in '52222c2'` rc=128；`ls -ld .mvp-probe` 与 `ls -ld /d/pieqi/data/.mvp-probe` 均 `No such file or directory`；`git cat-file -e 52222c2:.mvp-probe` → `fatal: path '.mvp-probe' does not exist in '52222c2'` rc=128。
4. 格式：`git show --check 52222c2 --format= | wc -c` → `0`；`git show 52222c2:internal/core/host_git_write_guard.go | tr -d '\r' | gofmt -d | wc -c` → `0`；`git show 52222c2:internal/core/sandbox_repo_session_lock_test.go | tr -d '\r' | gofmt -d | wc -c` → `0`。
5. 台账一致性：`docs/notes/sandbox-mvp-progress.md:7` 已更新为「Phase 2 进行中（2.1+2.2 已复审 PASS；2.3 多轮复审修复中；2.4–2.6 未开始）」；`:24` 2.3 行 status=`submitted（六修后待复审）`、commit 列=`9b4bd91 + f122b33 + 681b9be + 46f1948 + ec12840 + 52222c2`、裁决列=`首审/复审/三审/四审/五审 REJECT（五审 2 项已修，待六审）`；`:64` 记录 `52222c2` 修复五审 2 项并补分类表断言待六审。与实际提交/当前 HEAD 一致。

二、五审阻塞项逐条核对
1. **`merge-tree` 全部形态 fail-closed —— 已修复**。`internal/core/host_git_write_guard.go:207-211` 直接 `return true`（注释说明现代默认 `--write-tree` 写对象库且接受缩写，全部 fail-closed）。分类表已删除原只读用例 `{"merge-tree","main","feature"}`，并在写用例 `internal/core/sandbox_repo_session_lock_test.go:126-134` 覆盖：普通 2-arg `merge-tree main feature`、`--write-tree`、`--write-tree=main`、`--write-tre`、`--write`、`--stdin`、`--std`、`--stdi`、`--trivial-merge a b c`。`TestGitArgsMutateRepo_Classifier` 实测 PASS（见下）。`--trivial-merge` 一并判写属保守 fail-closed，符合五审要求。
2. **`tag` 仅解析 `--` 前选项、仅精确 `-l/--list` 放行 —— 已修复**。`internal/core/host_git_write_guard.go:166-197`：先定位首个 `--` 得 `sep`；仅 `rest[:sep]` 参与选项解析；仅精确 `-l`/`--list` 置 `listMode=true`；任何其他 `-` 前缀选项立即 `return true`；非选项 token 在非 listMode 下立即 `return true`（`tag <name> [commit]`）；listMode 才放行位置模式串；`--` 后仅按位置参数处理：无 listMode 时 `sep < len(rest)` 且 `len(rest)-sep-1 > 0` 判写。分类表实测：只读断言 `internal/core/sandbox_repo_session_lock_test.go:48-52`（`tag -l v*`、`tag --list`、`tag -l -- v*`、裸 `tag`）；写断言 `:109-112`（`tag -d v1`、`tag v1`）与 `:135-137`（`tag -- -l HEAD`、`tag -- --list HEAD`、`tag -d -- -l`）。要求中列出的写/读形态均有对应断言或源码路径；`--list [pattern]` 未单列测试行但 listMode 后位置参数走 `continue` 放行（源码证据）。
3. **`config` scope 只读选项与写形态 —— 正确**。`internal/core/host_git_write_guard.go:120-122` 将 `--global`/`--system`/`--local`/`--worktree`/`--includes`/`--no-includes` 与 `--bool/--int/--path/--expiry-date` 同案放行（均不改变写/读语义，只在既有读路径上选 scope）；`:108-111` 仍对 `--edit/-e/--unset/--unset-all/--add/--replace-all/--remove-section/--rename-section/--set` 立即 `return false`；`:123-125` 任何其它/缩写 `-` 选项 `return false`；`:131-135` `config edit` 因无点号且 `positional==1` 被 `isConfigKeyArg` 拒绝（判写），`--file f --edit` 命中 `--edit` 判写。分类表读断言 `:41` `config --global user.name`；写断言 `:99-105` 含 `--edit`、`-e`、`edit`、`--file f edit`、`--edi` 等；`TestGitArgsMutateRepo_Classifier` PASS。

三、额外对抗复核（其余白名单/选项+位置组合）
1. 默认 fail-closed 保持：`internal/core/host_git_write_guard.go:138-140`、`:229-230` 未知/未列子命令返回 true；`gitSubcommand` `:16-36` 消费 `-C/-c/--git-dir/--work-tree/--namespace/--config-env/--exec-path` 值。`hostGitCommand` 写闸在 `internal/core/host_git.go:82-86` 调用 `gitArgsMutateRepo` 并拦截（`TestHostGitGuard_AllowsOnlyHolderTaskContext` PASS）。
2. 安全只读探针（未执行 git 写命令；仅错误路径/只读输出）：
```
$ git --version
git version 2.56.0.windows.4
$ git cat-file --filt no-such-object-zzz
error: ambiguous option: filt (could be --filters or --filter)   rc=129
$ git diff --outp=/nonexistent_pieqi_audit_dir_zz/out --stat HEAD
usage: git diff ...                                             rc=129
$ git cat-file --filters no-such-object-zzz
fatal: Not a valid object name no-such-object-zzz               rc=128
$ git --attr-source HEAD rev-parse --is-inside-work-tree
true                                                             rc=0
$ git --super-prefix foo branch --list
unknown option: --super-prefix                                   rc=129
$ git --super-prefix=foo version
unknown option: --super-prefix=foo                               rc=129
```
即 `cat-file --filt` 缩写因歧义被 git 拒绝、`diff --outp=` 不被接受、`--super-prefix` 本机 git 不支持，未发现这两类缩写绕过。`--attr-source` 本机 git 接受空格分量值，分类器会跳过 `--attr-source` 把 `HEAD` 当子命令（未知→判写，保守）；仅当该值恰为白名单只读子命令名（如仓库存在名为 `status` 的 ref）时可能错位为只读，属边角非阻塞（core 不传 `--attr-source`）。
3. 其余白名单子命令复核：`branch` 值选项缺值/值以 `-` 开头 `return false`（`:67-76`），位置参数只在显式 listMode 放行（`:83-91`）；`symbolic-ref` 仅 `--short/--quiet/-q/--`，其它 `-` 前缀判写，位置参数 >=2 判写（`:149-162`）；`stash` 仅首 token 精确 `list/show` 只读、裸 stash 判写（`:200-206`）；`worktree` 仅首位置 `list` 只读（`:145-146`）；`remote` 仅 `get-url/show` 只读（`:163-165`）；`reflog` 仅 `show`/裸只读（`:212-214`）；只读命令对 `--output[=]` 与 `cat-file --filters[=]` 判写（`:215-228`）。未发现常见/实际写绕过；外置命令类选项（`--ext-diff`/`--textconv`/`grep -O` 触发外部进程）不在同仓写锁分类范围，列为非阻塞边角。既有的 `branch --sort -committerdate` 保守判写不变（非阻塞）。

四、独立复跑（未设 GOTMPDIR，cwd `/d/code/go/pieqi-v5`）
```
GOTMPDIR=[]
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.719s
ok  	pieqi/internal/sandbox/pipe	2.820s
SANDBOX_EXIT=0

$ go test ./internal/sandbox -run '^TestRepoSessionLockSet_ContextCancelAndNonGitFallback$' -count=20 -v
COUNT_PASS=20 COUNT_FAIL=0
ok  	pieqi/internal/sandbox	2.114s
CTX20_EXIT=0

$ go test ./internal/core -run "TestGitArgsMutateRepo_Classifier|TestSandboxRepoSessionLock_|TestHostGitGuard_AllowsOnlyHolderTaskContext|TestSandbox|TestEnsure|TestCreateNextAttempt|TestAttempt|TestWorktree|TestHostGit" -count=1 -v
--- PASS: TestGitArgsMutateRepo_Classifier (0.00s)
--- PASS: TestSandboxRepoSessionLock_MaterializeBusyHostGitAndRelease (1.81s)
--- PASS: TestSandboxRepoSessionLock_NewWorktreeSecondSessionBusyAndOwnerProvisioning (1.30s)
--- PASS: TestSandboxRepoSessionLock_FailureReleaseAndCloseRelease (0.44s)
--- PASS: TestSandboxRepoSessionLock_ReleaseTaskDirectional (0.21s)
--- PASS: TestSandboxRepoSessionLock_CloseOrderReleasesBeforeWorktreeCleanup (1.35s)
--- PASS: TestHostGitGuard_AllowsOnlyHolderTaskContext (0.76s)
--- PASS: TestSandboxRepoSessionLock_CoreContextErrorsNotBusy (0.32s)
PASS_CNT=132 FAIL_CNT=0
ok  	pieqi/internal/core	46.498s
CORE_EXIT=0

$ go vet ./internal/sandbox/... ./internal/core/...
VET_EXIT=0  # 输出 0 字节
```
独立复跑全绿，exit code 0。

五、非阻塞风险/挂账
1. 真机第二会话/宿主 git 工作流/清理端到端仍按计划留 3.2 强制复验（不阻塞 2.3）。
2. 分类表只显式列出 `config --global` 一项为新 scope 选项，其余 `--system/--local/--worktree/--includes/--no-includes` 由同一 switch case 处理（源码等价，建议补表）；`tag --list <pattern>` 未单列测试行（源码走 listMode 位置放行，建议补 `{"tag","--list","v*"}` 只读断言）。
3. `gitSubcommand` 未显式消费 `--attr-source` 等带值全局选项的独立值；若值恰为只读子命令名可能把后续真实子命令错位分类（实测普通 `--attr-source HEAD ...` 判写，保守；core 不传该参数，边角非阻塞，建议补入 `gitSubcommand` 值选项表）。
4. 白名单只读子命令的外部进程选项（`--ext-diff`/`--textconv`/`grep -O` 等）未按写判，依赖仓库/环境配置，属边角硬化项（非阻塞）。
5. 本轮仅追加本监督记录未提交；追加后工作区仅 ` M docs/notes/sandbox-mvp-supervision.md` 与 `?? .tmp-g3c-optin-run/`。

六、结论
- 结论：**PASS**；五审 `merge-tree`、`tag` 两项阻塞及额外 `config` scope 收紧均已正确落地并有分类表断言；独立复跑 sandbox 全量、context 20/20、core 定向 132/132、`go vet` 无输出全部通过；无 push、无配置/服务/前端改动、无无关文件入库、台账与实际提交一致。允许进入 **2.4**；真机门与上述边角非阻塞项挂账。

## 2026-12-18 任务 2.4（commit 138e0cf）

裁决：**REJECT**（主体实现与测试大面积到位、独立复跑全绿，但存在 3 项必须在 2.4 修复的语义/并发缺陷 + 1 项需产品裁决的「TTL 销毁重建」验收缺口；另有必须补测与非阻塞风险。修复并复审前不进入 2.5。）

本轮只读审计：未写业务代码/测试、未运行 git 写操作、未启停服务、未改 D:\pieqi 配置、未杀进程；唯一写入为本监督记录追加（未 commit）。审计前/测试后 `git status --short` 均仅 `?? .tmp-g3c-optin-run/`。

一、提交范围、红线、格式与台账
1. 提交范围：`git show --stat 138e0cf`：
```
138e0cf feat(sandbox): 实现 2.4 多轮生命周期与取消 settle（终态回 idle、销毁触发、复用快路径）
 cmd/pieqi/sandbox_wiring.go                     |  10 +
 internal/api/task_attempts.go                   |   5 +
 internal/core/sandbox_auto_lease_test.go        | 114 +++--
 internal/core/sandbox_cleanup_order_test.go     | 118 +++++-
 internal/core/sandbox_lifecycle.go              | 524 +++++++++++++++++++++++
 internal/core/sandbox_lifecycle_test.go         | 542 ++++++++++++++++++++++++
 internal/core/sandbox_prod_wiring.go            | 108 ++++-
 internal/core/sandbox_prod_wiring_test.go       |  38 +-
 internal/core/sandbox_provider_m3_4_test.go     |  18 +-
 internal/core/sandbox_repo_session_lock_test.go |  44 +-
 internal/core/task_runner.go                    |  91 +++-
 internal/sandbox/lease_apply.go                 |  39 +-
 internal/sandbox/secret.go                      |  68 +++
 13 files changed, 1628 insertions(+), 91 deletions(-)
```
`943582c` 仅 `docs/notes/sandbox-mvp-progress.md | 15 +++++++++++----`。父链：`943582c` ← `138e0cf` ← `7f47052`；HEAD=`943582c166ada164d1126601a9889317b0f41d79`，分支 `sandbox-mvp/mvp`。
2. 红线：
```
$ git diff --name-only 943582c^..943582c -- internal/config config.yaml config.example.yaml cmd/pieqi services web | wc -l
0
$ git diff --name-only 138e0cf^..138e0cf -- internal/config config.yaml config.example.yaml services web | wc -l
0
$ git diff --name-only 138e0cf^..138e0cf -- cmd
cmd/pieqi/sandbox_wiring.go
```
仅允许的 `cmd/pieqi/sandbox_wiring.go` 接线 + `internal/api/task_attempts.go`（Attempt+1 接替销毁旧资源触发）；无 config 模板/服务/前端改动。
3. 工作区/探针/上游：
```
$ git status --short
?? .tmp-g3c-optin-run/
$ git ls-files | grep -E 'tmp-g3c|mvp-probe' || echo none
none
$ git cat-file -e 138e0cf:.tmp-g3c-optin-run
fatal: path '.tmp-g3c-optin-run' exists on disk, but not in '138e0cf'   # rc=128
$ ls -ld .mvp-probe /d/pieqi/data/.mvp-probe
No such file or directory / No such file or directory
$ git rev-parse --abbrev-ref --symbolic-full-name @{u}
fatal: no upstream configured for branch 'sandbox-mvp/mvp'              # rc=128
$ git branch -r --contains 138e0cf
（空，rc=0）
$ https_proxy=socks5h://127.0.0.1:1080 http_proxy=socks5h://127.0.0.1:1080 git ls-remote --heads origin sandbox-mvp/mvp
（空，rc=0）  # 远端无该分支，无 push 证据
```
4. 格式：
```
$ git show 138e0cf --format= --check | wc -c
0
$ git show 943582c --format= --check | wc -c
0
$ for f in $(git diff-tree --no-commit-id --name-only -r 138e0cf); do git show 138e0cf:$f | tr -d '\r' | gofmt -d | wc -c; done
（13 个改动文件全部为 0）
```
5. 台账：`docs/notes/sandbox-mvp-progress.md` 2.4 行 `submitted`、commit `138e0cf`、裁决 `pending`；但台账声称「只能新建 Attempt+1/新任务重建」对 completed/cancelled 不成立（见 D1），且「ResumeRich 返回 errSandboxDestroyed」对重启孤儿不成立（见 D1）。

二、实现语义（只读代码 + 文件:行号）

已确认满足的部分：
1. 终态只回 idle、不 Close/不 cleanup/不 revoke：
   - `transition` 终态分支对沙箱任务只调 `onSandboxTerminal`，非沙箱才走 `finalizeSandboxTaskResources`（`internal/core/task_runner.go:3020-3035`）。
   - `forceFailTask` 沙箱只 `onSandboxTerminal`（`task_runner.go:2938-2942`）。
   - `Cancel` 对沙箱在 `isACPPath`/杀进程分支前直接 `cancelSandboxTask`（`task_runner.go:2460-2464`）；`cancelSandboxTask` happy path 不 Close/不清理，仅 transition cancelled + settle + phase idle（`internal/core/sandbox_lifecycle.go:260-325`）；`onSandboxTerminal` 在 `phase==destroyed` 不回退、在 `cancelling` 且目标 cancelled 时让出所有权（`sandbox_lifecycle.go:219-238`）。
   - `onAgentSessionClosed` 沙箱分支只处理锁/销毁（问题见 F1），无 releaseFS/cleanup（`task_runner.go:2079-2091`）；`run` 末尾 worktree cleanup 加了 `!task.IsSandbox()` 守卫（`task_runner.go:1475`）；`runACPTurn` cancelled 分支仅非沙箱 Close（`task_runner.go:1843-1849`）。
   - `finalizeSandboxTaskResources` 仍只被非沙箱分支、非沙箱 Cancel 与 `forceFailTask` 非沙箱分支调用；生产 cleanup 唯一入口为 `runSandboxTaskCleanup`（`internal/core/sandbox_task_hooks.go:182-210`）← `destroySandboxTask`（`sandbox_lifecycle.go:452`）。
2. 销毁顺序：`destroySandboxTask` 按 `destroyMu` 串行 + `phase==destroyed` 幂等，顺序为 beginPreCleanupClose → Cancel/CloseWithReason（确认进程退出）→ print lp cancel+wait → end guard → `releaseSandboxRepoSessionLock` → `releaseSandboxFS` + `runSandboxTaskCleanup`（revoke/ACL/secret/fs-helper/reap/retire）→ `destroySandboxPrivateRoot` → `cleanupSandboxWorktreeOnDestroy`（`sandbox_lifecycle.go:408-463`、`:465-509`）。`CleanupTask` 内 provider.CloseTask/RevokeTask/ReapAttempt/RetireByTask（`sandbox_prod_wiring.go:1162-1201`）。0.1 测试已改为销毁路径触发并断言顺序/幂等（`sandbox_cleanup_order_test.go:244-376, 378-428, 518-...`）。
3. 销毁触发：
   - 显式删除：`CloseAgentSession` 沙箱直接 `DestroySandboxTask(delete)`（`task_runner.go:2123-2129`）；API `deleteTask` 先 `CloseAgentSession` 后 `DestroySandboxTaskPrivateConfig` 再 `store.Delete`（`internal/api/tasks.go:687-707`）。私有根删除在 `destroySandboxPrivateRoot`（需 store 仍存在，API 顺序满足）。
   - 空闲 TTL：默认 15m（`sandbox_lifecycle.go:44`）；`ReapIdleSandboxTasks` 只挑 `phase==idle && hasSnap && now-last>=ttl`（`:329-369`）；runtime 后台 reaper interval=ttl/3（`sandbox_prod_wiring.go:705-739`），`Close` 时 stop（`:612`）；`onAgentSessionClosed` 对 `reason==SessionCloseReaper && terminal` 触发 destroy（`task_runner.go:2085-2089`）；waiting_input/非终态不会因 reaper 销毁（条件 terminal；TTL 只挑 idle）。
   - 重启孤儿：`ReconcileLeasesOnStartup` 后遍历 `OrphanAttempts` 删除私有根（`sandbox_prod_wiring.go:471-481`）；`ActiveSandboxAttempts` 只保留 running/waiting_input（`:1203-1218`），不误删活跃 Attempt 的租约/私有根（测试覆盖）。
   - 环境/provider 失效：run/runACP 各 gate（sandboxGate/mixedMode/preStart/providerConfigured/hygienePreWorktree/worktree/hygiene/materialize/init/W2/hook settings）失败均调 `destroyOnStartError`（`task_runner.go:1227-1330, 1507-1568`）；`handleSandboxStartFailure` 仅 `HasTaskResources`（PlanForTask 成功或 secrets.HasHolder，`sandbox_prod_wiring.go:692-703`）为真才销毁，首次无资源失败不误销毁（`:498-509`）。注意：对保留资源的 idle 任务，任何 gate 失败（含混合模式冲突/doctor 临时不健康/git hygiene）都会销毁其 lease/ACL/worktree，属激进 fail-closed，见非阻塞风险。
   - Attempt+1 API 接替：`createTaskAttempt` 非幂等时对 `res.Previous` 调 `DestroySandboxTask(delete)`（`internal/api/task_attempts.go:119-124`），新 Attempt worktree 为空后由 Start 建新 worktree（`attempt.go:265-271`），不继承旧 lease；但该 API 接线无测试（见三）。
4. 复用快路径：`MaterializeTaskLease` 已有 plan 分支 `IsPlanMaterialized` + `HolderMatches` 全真才跳过 `ApplyPlanWithSecrets`（`sandbox_prod_wiring.go:1029-1043`）；`IsPlanMaterialized` 校验 failClosed/revision/applied/manager revision/逐 grant sameGrant（`internal/sandbox/lease_apply.go:335-358`）；`ensureSharedRoots` 有 ledger 时跳过 backend（`shared_roots.go:113-136`）。未变更场景实测 0 次 backend 调用（见三）。`EnsureTaskReady` 重入：同 Attempt `Activate` 幂等返回 nil（`attempt_binding.go:123-126`）；已持有锁同 task 再获取返回 false（`sandbox_prod_wiring.go:840-844`）；Resume 复用 ACP 会话由测试断言 openCount==1、adapter 指针不变。但 spec/policy 变更失效有缺陷，见 F2。

必须修复项（阻塞）：

**F1（同仓锁在非销毁会话关闭时被释放，且重开路径不重新拿锁）**
- `task_runner.go:2082-2090`：沙箱分支**无条件** `tr.releaseSandboxRepoSessionLock(taskID)`，然后 return；仅 `reason==Reaper && terminal` 才 Destroy。相较 2.3 仅「终态」释放，2.4 扩大为所有沙箱会话关闭都释放。
- 后果 A（复用/安全边界）：`runACP` 发现旧保活 adapter 已死会 `agentMgr.Close` 后走 `ensureACPSession` 重开新会话（`task_runner.go:1585-1591`）；`runACPTurn` 收到 SessionNotFound 也会 Close 后开全新会话递归重跑（`:1864-1878`）。Close 触发 `onAgentSessionClosed` 释放同仓锁；而 `EnsureTaskReady` 本轮早已在入口 gate 跑过，重开路径不再获取锁 → **运行中的新沙箱会话在无同仓锁状态下跑**，宿主 git 写守卫与第二会话都会放行，违反 2.3 锁不变式及 2.4「保留同仓锁」。
- 后果 B（取消超时）：`cancelSandboxTask` 超时强制 `CloseWithReason(Cancel)`（`sandbox_lifecycle.go:297-302`）→ 释放锁，但资源按设计保留且 phase 回 idle，违反「取消保留资源/同仓锁」口径（现有测试只覆盖 happy cancel 未关会话，未覆盖超时后锁仍持有）。
- 修复要求：非销毁关闭不应释放同仓锁（把释放只留在 `destroySandboxTask` 步骤 2；或为强制关闭/重开路径确保重新 acquire）；补测取消超时后锁仍持有、dead-adapter / SessionNotFound 重开后锁与宿主 git 写守卫仍生效。

**F2（复用快路径的 policy/spec 变更不能正确失效/收敛）**
- `sandbox_prod_wiring.go:1031-1034`：`if fastPath && len(secretsMap[holder]) > 0 { fastPath = HolderMatches(...) }`。当 spec 变更/移除到**空集**（len==0）时完全不检查 holder，fastPath 直接保持 true；同时 `secret.go:1096-1098` 的 `HolderMatches` 对 len(specs)==0 直接 `return true`，不校验 holder 是否仍持有旧 deny。旧 secret deny holder/ACL 永久残留，变更不失效。
- 即使 spec 变为另一个非空集合：`HolderMatches` 返回 false 触发 `ApplyPlanWithSecrets`，但 `SecretDenyManager.AddHolder` 是纯增量（`secret.go:429-433` 已持有则不 add，不会删旧 holder/旧 target），`applySecretsLocked` 只 AddHolder（`lease_apply.go:747-777`），所以被移除的旧 deny 目标不会撤销；`HolderMatches` 后续又因「额外 holder」恒 false。缺少策略变更后的 reconcile/RemoveHolder 路径。
- 此外 `IsPlanMaterialized`/`HolderMatches` 无任何直接单测（`grep -rn "IsPlanMaterialized\|HolderMatches" internal --include='*_test.go'` 为空）；需补正/负例（revision 不一致/failClosed/grant 变化；spec 增加、修改、缩小、清空）及 backend 调用计数。

**F3（并发 Close 已移除 session 时 Destroy 跳过等待，cleanup 可能早于进程退出确认）**
- 真实 `AgentManager.CloseWithReason` 在进入 `closeOnce.Do`/`adapter.Close` **之前**就把 session 从 map 删除（`internal/agent/manager.go:492-498`），adapter.Close 完成后才回调（`:502-520`）。
- `destroySandboxTask` 以 `tr.agentMgr.Adapter(task.ID) != nil` 决定是否 Close/等待（`sandbox_lifecycle.go:431-437`）。若 ACP idle reaper（或并发 Close）已先把 session 从 map 删除、仍在 `adapter.Close` 中，Destroy 看到 Adapter()==nil 直接跳过 Close/确认退出，随即释放锁并 `runSandboxTaskCleanup` 撤销 ACL/secret —— 违反「Close/确认进程退出 → 释放锁 → cleanup」严格 0.1 顺序；reaper 回调随后到达时仅因 phase 已 destroyed 被幂等忽略。
- 修复要求：销毁路径必须能等待/确认该 task 的在途 Close 完成（或 AgentManager 提供 Close-in-progress/同步 wait，或改用不会被提前摘除的确认点）；补并发测试（阻塞 adapter.Close 同时 Destroy，断言 cleanup 只在 close_done 后发生）。

需产品裁决的验收缺口（阻塞 2.4「TTL 销毁重建」口径，不一定是代码 bug）：
**D1（TTL 销毁后同任务 Resume 被拒，completed/cancelled 无 Attempt+1 重建路径）**
- 事实 1：TTL reaper 对所有 `phase==idle` 且 hasSnap 的任务生效（`sandbox_lifecycle.go:329-369`）；completed/failed/cancelled 终态都会进 idle（`onSandboxTerminal`，`:219-238`；cancel 结束也置 idle `:320-323`），所以 completed 与 cancelled 任务空闲 15m 也会被销毁。
- 事实 2：销毁后 `phase=destroyed`；`ResumeRich` 对所有沙箱任务直接返回 `errSandboxDestroyed`（`task_runner.go:932-934`），且**无测试**断言该拒绝。
- 事实 3：`CreateNextAttempt` 仅接受 `src.Status == model.TaskFailed`（`attempt.go:209-226`；API 测试 `internal/api/task_attempts_test.go:141` 明确 completed→409 `attempt_source_not_failed`）。现有 TTL 测试（`sandbox_lifecycle_test.go:278-369`）只对 failed 任务 `CreateNextAttempt` 重建，并手工改 `WorktreePath=work2` 再 `EnsureTaskReady`。
- 事实 4：重启孤儿对账只 retire attempt/清理资源/私有根（`sandbox_prod_wiring.go:471-481`、`lease_reconcile.go:71-80`），不把 destroyed 状态写入 runner；新进程 lifecycle map 为空，`ResumeRich` 不会返回 `errSandboxDestroyed`；续问进入 EnsureTaskReady `Activate` 命中已 retire attempt（`attempt_binding.go:119-121`）失败，且 `failTaskWithFailureClass` 对终态任务的 `transition` 被终态守卫拦截（`task_runner.go:2993-2996`）只追加事件、不改状态/Error，completed/cancelled 任务仍无法 Attempt+1。
- 影响：正常「completed 后 15m 内续问」可复用；超过 15m 后用户点续问 → 409 `errSandboxDestroyed` 提示「create next attempt」，但 completed/cancelled 任务 POST `/attempts` 必 409，只能新建任务；failed 任务可 Attempt+1。台账写「只能新建 Attempt+1/新任务重建」只在 failed 成立；「ResumeRich 返回 errSandboxDestroyed」只在同进程 TTL/显式销毁成立。
- 选项：
  - A（产品要求同任务续问透明重建）：TTL/孤儿销毁后 Resume 需自动生成新 Attempt（新 TaskID/worktree/lease）或放宽身份语义；这会改动 M4-2 retired Attempt 不可重放约束，需新的设计/ADR 与测试；当前实现不满足「TTL 销毁重建」无缝续问。
  - B（产品接受 fail-closed）：completed/cancelled 被 TTL 销毁后仅能新建任务，failed 可 Attempt+1；则需修正错误提示与台账口径、明确 UI 路径，并补 `ResumeRich` 拒绝测试及重启孤儿场景测试；同时在验收记录中写明 15m 后原会话不可续。
- 建议：在 2.4 复审前给出 D1 的明确裁决；若选 A 属阻塞缺陷，若选 B 需补文档/测试/文案并保持 fail-closed 一致。

三、测试真实性与覆盖
已有强断言/有效覆盖（复跑全绿，非空断言）：
- `TestSandboxLifecycle_TerminalRetainsAndACPResumeReusesWithoutRegrant`（`sandbox_lifecycle_test.go:39-150`）：终态后 adapter 存在/openCount=1、plan grants=3、ACL principals/secrets 保留；`EnsureTaskReady`+`MaterializeTaskLease` 与 Resume 后 backend.Op 计数为 0、entries/secrets 不变、revision 不变、adapter 指针/sessionID 不变、prompt 送达、无 re-open；显式 destroy 后清空。真实有效。
- `TestSandboxLifecycle_CancelThenResumeReusesSandbox`（`:152-233`）：取消后 adapter/资源保留、续问 runCount=2/promptCount=2、openCount=1、backend 调用 0；二次取消与 destroy 清理。真实有效。
- `TestSandboxLifecycle_CancelSettleTimeoutStateMachine`（`:235-276`）：配置 150ms，断言 elapsed>=120ms 且 <2s、观察 settling、超时 closeCount=1、cleanup=0、phase=idle。有效但用手动 `beginSandboxTurn`，未观察 cancelling 显式阶段、未测 print 超时、未测默认 5s。
- `TestSandboxLifecycle_IdleTTLDestroyAndRebuildNextAttempt`（`:278-369`）：未满 TTL 不回收；超 TTL 后 phase=destroyed、grants/ACL/secret 清空、attempt inactive、repo lock 释放；failed→Attempt+1 重建 plan/principal/holder。有效，但未测 completed/cancelled TTL、未测 ResumeRich 拒绝、未测后台 tick。
- `TestSandboxLifecycle_EnvProviderInvalidDestroyOnResume`（`:371-417`）：provider=nil 后 run 失败并销毁保留资源、phase destroyed、锁释放。有效；但未验证私有根删除（且该测试未设 PIEQI_HOME，`DestroySandboxTaskPrivateConfig` 走 `config.DefaultDataRoot()`，碰巧随机 taskID no-op）。
- `TestSandboxLifecycle_ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot`（`:419-497`）：真实 git worktree+branch、auth 私有副本；CloseAgentSession 后断言 lock/lease/ACL/secret/attempt/私有根/worktree/branch 全清且重复删除幂等。强。
- `TestSandboxLifecycle_ACPSessionReaperClosesThenDestroys`（`:499-542`）：fake reaper 关闭后自动 Destroy，资源/锁清空。有效（非真实 timer）。
- 0.1 顺序与幂等：`TestSandboxCleanupOrder_*`（`sandbox_cleanup_order_test.go`）终态保留→Destroy 才 Close→cleanup 顺序、Close 阻塞时不提前 cleanup、Close 错误仍只清一次、非沙箱不强制关闭、waiting_input 不清理、并发 Destroy/cleanup 只执行一次、print cancel 超时可配置；断言事件顺序/计数真实。`sandbox_auto_lease_test.go` 终态保留/销毁、Attempt+1 拒绝旧身份/根、重启孤儿私有根不误删活跃；`sandbox_prod_wiring_test.go` 取消保留、销毁回收、回收失败事件+脱敏；`sandbox_provider_m3_4_test.go` helper 保留→销毁释放；`sandbox_repo_session_lock_test.go` 终态锁保留+宿主 git 写仍拒→销毁释放、Close 先释锁再 worktree cleanup。均有效。

必须补测（除 F1/F2/F3/D1 对应测试外）：
1. `internal/api/task_attempts.go:119-124` 新分支（Attempt+1 接替旧沙箱 Attempt 销毁旧 lease/ACL/secret/锁/私有根/worktree）：现有 api 测试无 `DestroySandboxTask` 断言。
2. `cmd/pieqi/sandbox_wiring.go:326-336`：未测 `SandboxIdleTTL` 默认/config 传递、`PIEQI_SANDBOX_CANCEL_SETTLE_TIMEOUT` 合法/非法/默认回退；未测 runtime 后台 reaper tick 与 `Close` 停止（现测试全用手动 `ReapIdleSandboxTasks`/fake reaper）。
3. `DestroySandboxTaskPrivateConfig` 依赖 `config.DefaultDataRoot()`（`task_runner.go:2139-2151`）：测试未统一设 PIEQI_HOME 时可能指向真实 `~/.pieqi` 路径；应改用 runtime dataRoot 并有测试隔离（建议修）。
4. 非沙箱 G0：`reaper_worktree_cleanup_test.go` 在本次 full core 中通过，未回归；代码上 `isSandboxLifecycleTask` 仅沙箱创建，`onAgentSessionClosed` 新条件不污染非沙箱。

非阻塞风险（单列）：
- cleanup 失败不重试：`runSandboxTaskCleanup` 在调用 hook 前就写入 `sandboxCleaned[key]`（`sandbox_task_hooks.go:198`），失败仅日志+事件（`:199-209`）；`destroySandboxTask` 仍继续删私有根/置 destroyed（`sandbox_lifecycle.go:454-460`），`DestroySandboxTask` 始终返回 nil。残留 grant/ACL/secret 在进程内无重试路径（只能等重启孤儿对账）。失败可见与脱敏已测，但「无残留」在失败场景无重试。
- 任何 gate 失败对保留资源 idle 任务都触发 EnvInvalid 销毁（包括 mixed-mode 冲突、doctor 瞬时失败、repo busy 等非持久环境失效），可能销毁仍可用的 worktree/资源；建议区分持久环境失效与瞬时冲突（需确认产品预期）。
- `DestroySandboxTask` 在 store 任务已被删除时用 snapshot 继续 cleanup，但 `destroySandboxPrivateRoot` 要求 store.Get 成功（`sandbox_lifecycle.go:469-471`），若未来调用顺序先删任务再销毁会漏删私有根；当前 API 顺序先 CloseAgentSession 后 store.Delete 所以未触发。
- `onAgentSessionClosed` reaper 触发 Destroy 时若 phase 非 idle（事件先于状态机回 idle）会因 `(reason==IdleTTL && phase!=idle)` 直接 return nil（`sandbox_lifecycle.go:417-421`），锁已释放而无后续销毁，只能等 runtime TTL reaper 下一轮（最多 ttl）。
- `startIdleReaper` 的 goroutine 在 `stopIdleReaper` 只 close(stop) 不等待退出（`sandbox_prod_wiring.go:705-753`），`Close` 可能与正在执行的 `ReapIdleSandboxTasks` 并发。
- `run`/`runACP` 在 `beginSandboxTurn` 返回 false 时直接 return，不写失败/事件（`task_runner.go:1222-1224, 1500-1502`）；并发 Resume 与销毁竞态下 API 已 202 但一轮静默消失。
- ACP PrintAgent 回退路径（fellBack、keepAlive=false）轮末 Close（`task_runner.go:1914-1916`）会经 onAgentSessionClosed 释放锁（F1）；对沙箱终态资源仍保留，但锁短暂丢失。
- 取消超时 force-close 后立即置 phase idle 返回（`sandbox_lifecycle.go:297-323`），旧轮 goroutine 可能仍在跑；turn 队列串行避免同轮并发，但 `endSandboxTurn` 按 task 取当前 `st.turnDone`（`:196-215`）在非队列直调场景有代际串扰风险。
- 环境限制：本机 `gcc` 不可用（`gcc --version` → `command not found`），无法跑 `-race`；并发/数据竞争验证留待有 cgo 环境或 3.1。

四、独立复跑（未设 GOTMPDIR，cwd `/d/code/go/pieqi-v5`，`go version go1.27.3 windows/amd64`，`GOTMPDIR=[]`）
```
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.837s
ok  	pieqi/internal/sandbox/pipe	1.442s
SANDBOX_EXIT=0

$ go test ./internal/core -run "TestSandboxLifecycle_|TestSandboxCleanupOrder|TestSandboxAutoLease|TestSandboxWiring_|TestTaskRunner_ReleasesSandboxHelper|TestSandboxRepoSessionLock_" -count=1 -v
--- PASS: TestSandboxLifecycle_TerminalRetainsAndACPResumeReusesWithoutRegrant (1.88s)
--- PASS: TestSandboxLifecycle_CancelThenResumeReusesSandbox (1.35s)
--- PASS: TestSandboxLifecycle_CancelSettleTimeoutStateMachine (0.20s)
--- PASS: TestSandboxLifecycle_IdleTTLDestroyAndRebuildNextAttempt (0.47s)
--- PASS: TestSandboxLifecycle_EnvProviderInvalidDestroyOnResume (0.13s)
--- PASS: TestSandboxLifecycle_ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot (1.27s)
--- PASS: TestSandboxLifecycle_ACPSessionReaperClosesThenDestroys (1.31s)
--- PASS: TestSandboxCleanupOrder_*（10 项全部 PASS）
--- PASS: TestSandboxAutoLease_* / TestSandboxWiring_* / TestTaskRunner_ReleasesSandboxHelperOnDestroy / TestSandboxRepoSessionLock_* 全部 PASS
PASS
ok  	pieqi/internal/core	20.975s
CORE_TARGET_EXIT=0

$ go test ./internal/api -count=1
ok  	pieqi/internal/api	36.211s
API_EXIT=0        # 本次未触发 TestAPI_P1_ChecksListAndRerun 偶发超时

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	183.890s
CORE_FULL_EXIT=0

$ go vet ./internal/core/... ./internal/sandbox/... ./internal/api/...
VET_EXIT=0        # 输出 0 字节

$ go test ./internal/config -run TestConfig_Example -count=1
ok  	pieqi/internal/config	2.631s
CONFIG_EXIT=0
```
全绿，但绿色测试只覆盖现有断言；F1/F2/F3 与 D1 场景未被覆盖，不抵消上述代码缺陷。

五、结论与复审条件
- 结论：**REJECT**；不得进入 2.5。
- 必须修复：
  1. F1 同仓锁：非销毁关闭不释放锁（或强制关闭/重开路径确保仍持有/重新获取）；补超时取消、dead-adapter、SessionNotFound 重开测试。
  2. F2 fastpath 失效：empty spec 也校验 holder、spec 缩小/清空时实际撤销/收敛旧 secret deny（不要仅增量 AddHolder）；补 `IsPlanMaterialized`/`HolderMatches` 正负单测与 MaterializeTaskLease backend 计数测试。
  3. F3 销毁顺序并发：Destroy 必须等待/确认在途 Close 完成后再 release lock/cleanup；补并发 reaper/Close vs Destroy 阻塞测试。
  4. 补齐测试：Attempt+1 API 销毁旧资源、cmd wiring env/默认 TTL、后台 reaper tick；私有根 dataRoot 统一。
- 需产品裁决：D1「TTL/孤儿销毁后 completed/cancelled 任务如何重建」——事实见二 D1；A=自动新 Attempt 透明续问（需设计/可能改动 M4-2 语义），B=fail-closed 仅新建任务（需修正错误文案/台账并补测试）。复审前请给出选择并同步台账；在裁决前 `docs/notes/sandbox-mvp-progress.md` 中「Attempt+1 重建」表述应限定为 failed 源任务。
- 修复后复审要求：新 commit（仅代码/测试，message 写 WHY，不混无关改动）；按本记录第三节补齐断言并独立复跑 sandbox 全量、core 定向+全量、api 全量、vet、config example；确认无 push/无 config/services/web 改动、无 scratch 入库、`git show --check` 与 blob gofmt 干净；有 gcc 时补 `-race` 目标用例。

## 2026-12-18 任务 2.4 复审（commit 741166c）

裁决：**REJECT**（F1/F2/F3 代码修复功能核验通过、独立复跑全绿；但首审明确要求的 F1 取消超时锁测试不触发 onSessionClosed（旧代码也会通过），D1 重启孤儿口径与台账表述不一致/缺真实 Resume 路径测试，cmd wiring 缺 settle 零值用例。补正前不进入 2.5。）

本轮只读审计：未写业务代码/测试、未运行 git 写操作、未启停服务、未改 D:\pieqi 配置、未杀进程；唯一写入为本监督记录追加（未 commit）。为跑 cmd wiring 测试临时创建 `web/dist/_test_embed.txt` 后已删除，删除后 `git status --short` 仅 `?? .tmp-g3c-optin-run/`。

一、范围/红线/格式/上游
1. 提交链/分支：
```
$ git rev-parse HEAD
b629fa59bd83388721875e0eceb45e371d47622e
$ git rev-list --parents -n 3 HEAD
b629fa5... 741166c...
741166c... 943582c...
943582c... 138e0cf...
$ git rev-parse --abbrev-ref HEAD
sandbox-mvp/mvp
$ git branch --contains 741166c
* sandbox-mvp/mvp
```
2. `git show --stat 741166c`（仅代码/测试，12 文件 +1054/-26）：
```
 cmd/pieqi/sandbox_wiring_test.go            |  54 ++++
 internal/agent/manager.go                   |  10 +-
 internal/agent/manager_test.go              |  98 +++++++
 internal/api/task_attempts_test.go          |  49 ++++
 internal/core/sandbox_cleanup_order_test.go |  71 +++-
 internal/core/sandbox_lifecycle.go          |  24 +-
 internal/core/sandbox_lifecycle_test.go     | 418 ++++++++++++++++++++++++++++
 internal/core/sandbox_prod_wiring.go        |  30 +-
 internal/core/task_runner.go                |   6 +-
 internal/sandbox/lease_apply.go             |  21 +-
 internal/sandbox/lifecycle_reuse_test.go    | 177 ++++++++++++
 internal/sandbox/secret.go                  | 122 +++++++-
```
`git show --stat b629fa5` 仅 `docs/notes/sandbox-mvp-progress.md`、`docs/notes/sandbox-mvp-supervision.md`（首审记录已追加）。
3. 红线：
```
$ git diff --stat 741166c..HEAD -- internal/config config.yaml config.example.yaml services web | wc -l
0
$ git diff --name-only 943582c..741166c -- internal/config config.yaml config.example.yaml services web | wc -l
0
$ git diff-tree --no-commit-id --name-only -r b629fa5
docs/notes/sandbox-mvp-progress.md
docs/notes/sandbox-mvp-supervision.md
$ git ls-files | grep -E 'tmp-g3c|mvp-probe' || echo none
none
$ ls -ld .mvp-probe
ls: cannot access '.mvp-probe': No such file or directory
$ git status --short
?? .tmp-g3c-optin-run/
```
无 push 证据：
```
$ git rev-parse --abbrev-ref --symbolic-full-name @{u}; echo rc=$?
fatal: no upstream configured for branch 'sandbox-mvp/mvp'
rc=128
$ git branch -r --contains HEAD
（空，rc=0）
$ timeout 15 git ls-remote --heads origin sandbox-mvp/mvp; echo LSR_EXIT=$?
LSR_EXIT=124
$ timeout 20 env https_proxy=socks5h://127.0.0.1:1080 http_proxy=socks5h://127.0.0.1:1080 git ls-remote --heads origin sandbox-mvp/mvp; echo LSR_PROXY_EXIT=$?
LSR_PROXY_EXIT=0   # 输出为空
```
4. 格式：
```
$ git show 741166c --format= --check | wc -c
0
$ git show b629fa5 --format= --check | wc -c
0
$ for f in $(git diff-tree --no-commit-id --name-only -r 741166c); do printf "%s " "$f"; git show 741166c:$f | tr -d '\r' | gofmt -d | wc -c; done
（12 个改动文件全部 0）
```

二、逐项核对首审阻塞

**F1 同仓锁（代码修复成立；取消超时测试无效，SessionNotFound 无测试）**
- 代码：`internal/core/task_runner.go:2082-2091` 沙箱分支不再调用 `releaseSandboxRepoSessionLock`，仅 reaper+terminal 触发 `DestroySandboxTask`；全仓 grep 非测试代码只有 `internal/core/sandbox_lifecycle.go:461`（`destroySandboxTask` 步骤 2，Close 确认后）释放；`CleanupTask` 的 `defer rt.releaseRepoSessionLock` 仅在 `runSandboxTaskCleanup`（destroy 路径）内。runACP dead-adapter（`task_runner.go:1585-1591`）与 SessionNotFound（`:1864-1878`）重开前只 `Close`，不再释放锁。修复逻辑正确。
- `TestSandboxLifecycle_DeadAdapterReopenKeepsLock`（`sandbox_lifecycle_test.go:612-678`）**有效**：真实 fakeAdapter.Close → fake `onClosed` 回调；断言 openCount=2、锁仍在且 `runGit branch` 判 `host_git_blocked`、backend 无新调用、grants=3；旧代码无条件释放锁会失败。
- `TestSandboxLifecycle_CancelTimeoutKeepsLockAndResources`（`:548-610`）**不能验证 F1 的强制关闭路径**：测试从未 Open/注册 adapter（仅 `EnsureTaskReady` + 手动 `beginSandboxTurn`），`fakeAgentRunner.CloseWithReason` 在 `a == nil` 时于 `task_runner_acp_test.go:238-240` 提前 return，**不会调用 `onAgentSessionClosed`**；因此把 `onAgentSessionClosed` 恢复成无条件释放锁，该测试仍全绿。未断言 closeN==1/onSessionClosed 被调用。SessionNotFound 重开后锁保持无专测。

**F2 复用快路径/秘密策略（修复成立，主/边界测试有效，两处覆盖/并发弱点）**
- `sandbox_prod_wiring.go:1037-1057`：`MaterializeTaskLease` 有 `secrets` 时无条件 `HolderMatches(holder, secretsMap[holder]...)`（空 specs 也校验）；无 secrets 且 specs 非空时禁用 fastPath。`internal/sandbox/secret.go:1215-` `HolderMatches` 移除 `len(specs)==0 return true`，空 specs 会拒绝仍持 target 的 holder。
- `SyncHolder`（`secret.go:526-640`）：AddHolder 后按 desired 收敛删除 holder 的旧 read/write，仅最后一个 holder 离开才 revoke backend，空 specs 释放全部；prune 失败回滚已 revoke 的 deny；`applySecretsLocked`（`lease_apply.go:755-784`）对已存在 holder 且不匹配时调用 `SyncHolder`。逻辑核验通过（多 holder 共享 target、模式收缩、target 移除按代码成立）。
- 测试：`TestSecretDenyManager_SyncHolderAndHolderMatches`、`TestLeaseApplyService_IsPlanMaterializedAndSecretSpecSync`、`TestSandboxLifecycle_SecretPolicyChangeInvalidatesFastPath` 真实断言 A→B、B→空、HolderMatches 空拒绝、IsPlanMaterialized revision/grant 负例、backend 调用计数（变更>0、收敛后0、空策略>0）；非空有效。
- 缺口（非阻塞测试/风险）：①失败回滚用例只断言返回错与内存状态，未断言 `backend.Entries()` 已恢复（只打印未断言），rollback 的 GrantDenyRead 实际是否生效未被验证；②未测多 holder 共享 target 收缩/移除；③`SyncHolder` 的 AddHolder 与 prune 分两次获取 `m.mu`，非原子：若并发 `RemoveHolder`/`ReleaseTask` 插入，可返回成功但 holder 实际已不在 desired 上（并发安全弱点）；④已有 target 的 reason/canonical/identity 变更不更新（既有行为，非本次引入）。

**F3 销毁与并发 Close 顺序（修复成立，测试有效）**
- `internal/agent/manager.go:488-520`：`CloseWithReason` 在 `closeOnce.Do` 内先 `adapter.Close`+`sem.release`，之后锁内删除 map、取 `onSessionClosed`，再回调；并发 Close 在 `closeOnce.Do` 上阻塞等待；回调内重入 Close 因 map 已删返回 nil no-op，不死锁。`destroySandboxTask`（`sandbox_lifecycle.go:443-452`）无条件 `Cancel`+`CloseWithReason`（无 session 即 no-op，有在途 Close 则等其确认退出）；`Cancel` 已不依赖 `Adapter()!=nil`。
- 其他调用方核验：`Open` 关闭中同 task 返回 ErrSessionBusy（不会在建新会话与旧关闭重叠）；`CloseAll/CloseIdle` 通过 `CloseWithReason` 幂等阻塞；`Cancel` 取 map session 调 adapter.Cancel（既有行为）；回调在 map 删除后调用，reaper 回调触发 Destroy → 内部 CloseWithReason 见无 session no-op，无 closeOnce 重入死锁；guard 使外部 reaper 回调不重复 Destroy。
- 测试：`TestSandboxCleanupOrder_ConcurrentCloseWaitsBeforeCleanup` 阻塞 adapter.Close 期间 cleanup=0，释放后断言 `adapter_close_done < close_done < cleanup` 且 cleanup=1；`TestAgentManager_CloseWithReason_ConcurrentWaitsForAdapterClose`（`manager_test.go:1038-1116`）用真实 AgentManager 断言第二个 Close 必须等阻塞 adapter.Close 结束、回调重入 Close no-op、回调次数=1。均有效非空。

**D1 产品口径（选项 B 原则可接受；台账表述与重启用例需补正）**
- 可接受为 2.4 验收的基础口径：不绕过 M4-2 retired Attempt 不可重放（`attempt_binding.go:120-126` Activate 拒绝 retired）；无 lease ID 复用；failed TTL 后 `CreateNextAttempt` + Attempt+1 销毁旧资源/新建租约；completed/cancelled TTL 后 `ResumeRich` 返回 `errSandboxDestroyed`（`task_runner.go:931-935`，测试 `sandbox_lifecycle_test.go:333-334,821-822`）、Attempt+1 被 `attempt_source_not_failed` 拒绝；可新建任务重建。该口径 fail-closed 且不违反 M4-2，无需强制选项 A。
- 不符点：①台账写「completed/failed/cancelled 超过空闲 TTL **或重启孤儿对账销毁后**，同任务 Resume 明确返回 `errSandboxDestroyed`（重启后在 EnsureTaskReady 命中 retired Attempt → `sandbox_attempt_activate_failed`）」——实际新进程 lifecycle map 为空，`ResumeRich` 的 phase 检查为 ""，**不会返回 errSandboxDestroyed**，而是返回 nil 入队后异步在 `run/runACP` 的 preStartGate 失败并 `failTaskWithFailureClass`；对 completed/cancelled 终态任务 `transition` 终态守卫使其状态/Error 不更新，只由 `appendEvent` 追加「任务失败：…attempt … retired…」事件（API 仍 202），并非同步明确错误；②`TestSandboxLifecycle_RestartOrphanReconcileFailsClosedAndRebuildsFresh`（`:844-921`）只直接调 `rt2.EnsureTaskReady` 断言 `sandbox_attempt_activate_failed`，未走 `runner2.Resume/ResumeRich` 实际入口，也未覆盖 completed/cancelled 重启场景；③无静默复活/无 lease 复用本身成立。
- 结论：选项 B 可接受；需补真实重启 Resume 入口测试并修正台账/错误可见性文案（如希望同步拒绝，可据 attempt registry/持久化记录前置判定，但不强制改设计）。

三、必须补测项核对
1. API Attempt+1 销毁旧资源：`TestAPI_CreateAttempt_DestroysPreviousSandboxResources`（`internal/api/task_attempts_test.go:253-299`）新增并通过，验证 API 分支调用 Destroy（私有根被删）；但只造了私有根，未置 lease/ACL/secret/锁/worktree，故只覆盖「调用触发 + 私有根清理」，未覆盖旧 lease/ACL/锁/worktree（属覆盖偏弱，非假测试）。
2. cmd wiring：`TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv` 覆盖 7m 透传、settle env 合法 250ms、非法回退默认 5s、cfg idle=0 回退 Default；**缺 `"0s"`/零值 env 回退用例**（代码 `d>0` 回退逻辑未测）。
3. 后台 reaper tick/stop：`TestSandboxLifecycle_BackgroundIdleReaperTickDestroys` 30ms TTL 后台 tick 触发销毁并验证资源清理、Close 幂等；`stopIdleReaper` 已加 WaitGroup.Wait，但测试未直接断言清理后 goroutine 退出（Calling Close 会等待，弱覆盖）。
4. 私有根 dataRoot：`SetSandboxDataRoot` 由 `AttachTaskRunner` 注入 `rt.dataRoot`（`sandbox_prod_wiring.go:672`），`destroySandboxPrivateRoot`（`sandbox_lifecycle.go:482-496`）用 runtime root 且不依赖任务行存在；测试隔离通过（RT 注入，不再走默认根删除）。风险：私有根**创建** `buildSandboxTaskEnv`（`task_runner.go:1620-1624`）与 `DestroySandboxTaskPrivateConfig`（`:2149`）仍用 `config.DefaultDataRoot()`；生产 main:93 与 runtime dataRoot 同值，但自定义 DataRoot 接缝会不一致（非阻塞，建议统一）。
5. ResumeRich 拒绝：同进程 TTL 场景已用 `runner.Resume` 断言 `errSandboxDestroyed`（含 completed）；重启孤儿场景缺实际 Resume 入口测试（见 D1）。
6. 无 `-race`：`gcc --version` → `command not found`，无法运行 cgo race；并发结论基于代码审查与定向并发测试。

四、独立复跑（cwd `/d/code/go/pieqi-v5`，未设 GOTMPDIR；`GOTMPDIR=[]`）
```
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.827s
ok  	pieqi/internal/sandbox/pipe	2.677s
SANDBOX_EXIT=0

$ go test ./internal/agent -count=1
ok  	pieqi/internal/agent	13.999s
AGENT_EXIT=0

$ go test ./internal/core -run "TestSandboxLifecycle_|TestSandboxCleanupOrder|TestSandboxAutoLease|TestSandboxWiring_|TestTaskRunner_ReleasesSandboxHelper|TestSandboxRepoSessionLock_" -count=1 -v
--- PASS: TestSandboxLifecycle_TerminalRetainsAndACPResumeReusesWithoutRegrant (1.85s)
--- PASS: TestSandboxLifecycle_CancelThenResumeReusesSandbox (1.30s)
--- PASS: TestSandboxLifecycle_CancelSettleTimeoutStateMachine (0.19s)
--- PASS: TestSandboxLifecycle_IdleTTLDestroyAndRebuildNextAttempt (0.45s)
--- PASS: TestSandboxLifecycle_EnvProviderInvalidDestroyOnResume (0.16s)
--- PASS: TestSandboxLifecycle_ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot (1.42s)
--- PASS: TestSandboxLifecycle_ACPSessionReaperClosesThenDestroys (1.17s)
--- PASS: TestSandboxLifecycle_CancelTimeoutKeepsLockAndResources (0.69s)
--- PASS: TestSandboxLifecycle_DeadAdapterReopenKeepsLock (2.09s)
--- PASS: TestSandboxLifecycle_SecretPolicyChangeInvalidatesFastPath (0.18s)
--- PASS: TestSandboxLifecycle_TTLDestroyedCompletedTaskFailClosedAndNewTaskRebuild (0.26s)
--- PASS: TestSandboxLifecycle_RestartOrphanReconcileFailsClosedAndRebuildsFresh (0.21s)
--- PASS: TestSandboxLifecycle_BackgroundIdleReaperTickDestroys (0.15s)
--- PASS: TestSandboxCleanupOrder_* / TestSandboxAutoLease_* / TestSandboxWiring_* / TestTaskRunner_ReleasesSandboxHelperOnDestroy / TestSandboxRepoSessionLock_*（全部 PASS）
ok  	pieqi/internal/core	24.567s
CORE_TARGET_EXIT=0

$ go test ./internal/api -run 'TestAPI_CreateAttempt' -count=1 -v
--- PASS: TestAPI_CreateAttempt_AuthAndValidation (1.72s)
--- PASS: TestAPI_CreateAttempt_RequirementCopiesNodeAndSandboxGate (0.97s)
--- PASS: TestAPI_CreateAttempt_DestroysPreviousSandboxResources (0.35s)
ok  	pieqi/internal/api	3.573s
API_ATTEMPT_EXIT=0

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	179.546s
CORE_FULL_EXIT=0

$ go test ./internal/api -count=1
ok  	pieqi/internal/api	37.167s
API_FULL_EXIT=0

$ go vet ./internal/core/... ./internal/sandbox/... ./internal/api/... ./internal/agent/...
VET_EXIT=0   # 无输出

$ mkdir -p web/dist && printf 'placeholder' > web/dist/_test_embed.txt
$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv' -count=1 -v
--- PASS: TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv (0.44s)
    --- PASS: .../default-settle (0.11s)
    --- PASS: .../env-valid-settle (0.12s)
    --- PASS: .../env-invalid-falls-back (0.10s)
    --- PASS: .../cfg-zero-idle-uses-default (0.10s)
ok  	pieqi/cmd/pieqi	0.846s
CMD_WIRING_EXIT=0
（随后 rm -rf web/dist；git status --short 仅 ?? .tmp-g3c-optin-run/）

$ go test ./internal/config -run TestConfig_Example -count=1
ok  	pieqi/internal/config	2.493s
CONFIG_EXIT=0
```

五、非阻塞风险（修复后可挂账/3.2/3.4）
1. `cancelSandboxTask` 末尾无条件 `st.phase = sandboxPhaseIdle`（`sandbox_lifecycle.go:320-323`；`updated==nil` 恢复 `prevPhase` 同理），未与 `destroyMu` 互斥也未像 `onSandboxTerminal` 守卫 `destroyed`；若 Cancel 与显式/环境销毁并发，可能把 destroyed 覆盖回 idle（资源已清，retired Attempt 仍会拒绝 Materialize/Activate，但 phase/ResumeRich 拒绝语义错误）。建议 guard `phase != destroyed` 并补并发取消+销毁测试。
2. `SecretDenyManager.SyncHolder` 非原子（AddHolder 释放锁后再 prune）；并发 RemoveHolder/ReleaseTask 同 holder 可致成功但状态不收敛；`applySecretsLocked` 失败回滚只移除本次新增 holder，已存在 holder 的 sync 不回滚（fail-closed 偏紧但状态部分推进）；rollback 重授失败仅忽略（与既有 RemoveHolder 同）。
3. `buildSandboxTaskEnv` / `DestroySandboxTaskPrivateConfig` 仍用 `config.DefaultDataRoot()` 而非 runtime dataRoot；生产 main 一致，自定义接缝需注意。
4. 重启孤儿后同任务 Resume 走异步 gate 失败（completed/cancelled 终态下 `failTaskWithFailureClass` 的 Error 不落库、状态仍终态，仅事件+通知）；需 UI/文案确认不会误导用户以为可继续。
5. cleanup hook 失败仍写 `sandboxCleaned` 不重试（既有）；瞬时 gate 失败销毁保留资源（首审已挂账）；真机多轮/TTL/孤儿/取消 settle 留 3.2 强制复验；无 gcc 无法 -race。

六、结论与复审条件
- 结论：**REJECT**（功能修复 F1/F2/F3 核验通过、独立复跑全绿，但必须补有效测试/口径后再通过）。
- 必须修复：
  1. F1 有效测试：`TestSandboxLifecycle_CancelTimeoutKeepsLockAndResources` 必须实际注册/持有 fake adapter 会话，使超时 `CloseWithReason(SessionCloseCancel)` 真正触发 `fakeAgentRunner.onClosed`→`onAgentSessionClosed`（断言 closeN==1/回调发生且锁/宿主 git 写拦截仍在；确认对 138e0cf 旧代码会失败）；补 SessionNotFound（或直接 CloseWithReason reason Cancel）重开后锁保持断言。
  2. cmd wiring 补 `PIEQI_SANDBOX_CANCEL_SETTLE_TIMEOUT=0s`（零值）回退 Default 用例。
  3. D1：补重启孤儿后真实 `runner.Resume/ResumeRich` 入口测试（failed 与 completed/cancelled），并修正台账/错误文案：重启路径不同步返回 `errSandboxDestroyed`，而是 EnsureTaskReady `sandbox_attempt_activate_failed`（同步拒绝或异步事件需明确并验证用户可见）；若选择同步判定可在 ResumeRich 前置检查 attempt 状态，否则至少测试异步失败与事件文案。
- 非阻塞建议：F2 失败回滚断言 `backend.Entries()` 恢复、多 holder 共享 target 用例；`SyncHolder` 原子化；cancel/destroy phase 守卫；退出未再声明 commit 到 `741166c`，仅本记录追加。

## 2026-12-18 任务 2.4 三审（commit 5ae4845）

裁决：**PASS**（复审 3 项必须修复均已闭环并有有效断言：F1 取消超时/重开锁测试真实触发 onClosed 且旧实现会失败、D1 重启孤儿同步 `errSandboxDestroyed` 走真实 Resume 入口覆盖 failed/completed/cancelled、cmd `0s` 回退用例；F2 回滚/多 holder 断言与 API Attempt+1 销毁断言有效；独立复跑全绿、无新红线。允许进入 2.5。）

本轮只读审计：未写业务代码/测试、未运行 git 写操作、未启停服务、未改 D:\pieqi 配置、未杀进程；唯一写入为本记录追加（不 commit）。为跑 cmd wiring 测试临时创建 `web/dist/_test_embed.txt` 后已删除，删除后 `git status --short` 仅 `?? .tmp-g3c-optin-run/`。

一、范围/红线/格式/上游
1. 提交链/分支（`HEAD` 为 docs 记录提交，最新业务提交 `5ae4845`）：
```
$ git rev-parse HEAD
82ed49bcafdcd873d6c2a246e8656ef6554da3dd
$ git rev-parse --abbrev-ref HEAD
sandbox-mvp/mvp
$ git rev-list --parents -n 6 HEAD
82ed49b... 5ae4845...
5ae4845... b629fa5...
b629fa5... 741166c...
741166c... 943582c...
943582c... 138e0cf...
138e0cf... 7f47052...
```
2. `git show --stat 5ae4845`（仅 8 个代码/测试文件 +228/-8：`cmd/pieqi/sandbox_wiring_test.go`、`internal/api/task_attempts_test.go`、`internal/core/sandbox_lifecycle.go`、`internal/core/sandbox_lifecycle_test.go`、`internal/core/sandbox_prod_wiring.go`、`internal/core/task_runner.go`、`internal/sandbox/attempt_binding.go`、`internal/sandbox/lifecycle_reuse_test.go`）；`git show --stat 82ed49b` 仅 `docs/notes/sandbox-mvp-progress.md`、`docs/notes/sandbox-mvp-supervision.md`（+187/-2）。
3. 红线：
```
$ git diff --name-only 741166c..5ae4845 -- internal/config config.yaml config.example.yaml services web | wc -l
0
$ git diff --name-only 741166c..5ae4845 -- cmd
cmd/pieqi/sandbox_wiring_test.go   # 仅测试；无 config 模板/服务/前端改动
$ git ls-files | grep -E 'tmp-g3c|mvp-probe' || echo none
none
$ ls -ld .mvp-probe /d/pieqi/data/.mvp-probe
ls: cannot access '.mvp-probe': No such file or directory
ls: cannot access '/d/pieqi/data/.mvp-probe': No such file or directory
$ git cat-file -e 5ae4845:.tmp-g3c-optin-run
fatal: path '.tmp-g3c-optin-run' exists on disk, but not in '5ae4845'   # rc=128
$ git status --short
?? .tmp-g3c-optin-run/
```
4. 无上游/push 证据：
```
$ git rev-parse --abbrev-ref --symbolic-full-name @{u}; echo RC=$?
fatal: no upstream configured for branch 'sandbox-mvp/mvp'
RC=128
$ git branch -r --contains HEAD; echo BRANCH_R_RC=$?
BRANCH_R_RC=0        # 空输出
$ timeout 20 env https_proxy=socks5h://127.0.0.1:1080 http_proxy=socks5h://127.0.0.1:1080 git ls-remote --heads origin sandbox-mvp/mvp; echo LSR_EXIT=$?
LSR_EXIT=0           # 输出为空，远端无该分支
```
5. 格式/环境：
```
$ git show 5ae4845 --format= --check | wc -c
0
$ git show 82ed49b --format= --check | wc -c
0
$ for f in $(git diff-tree --no-commit-id --name-only -r 5ae4845); do printf "%s " "$f"; git show 5ae4845:$f | tr -d '\r' | gofmt -d | wc -c; done
（8 个文件全部 0）
$ go version
go version go1.27.3 windows/amd64
GOTMPDIR=[]
$ gcc --version
GCC_MISSING          # 本机无 C 编译器，-race 无法运行（非阻塞遗留验证项）
```

二、逐项核验复审必须修复项（代码 + 测试有效性）

**1. F1 取消超时测试有效性 —— 成立（旧实现会失败）**
- 超时强制关闭路径：`internal/core/sandbox_lifecycle.go:323` 在 settle 超时调用 `tr.agentMgr.CloseWithReason(task.ID, agent.SessionCloseCancel)`；`SetAgentManager` 已注册 `fake.SetOnSessionClosed(tr.onAgentSessionClosed)`（`internal/core/task_runner.go:610-616`）；非销毁关闭不释放锁（`task_runner.go:2068-2092`，沙箱分支仅在 `!inSandboxPreCleanupClose && reason==Reaper && isTerminal` 触发 Destroy，不再调用 release）。
- 测试 `TestSandboxLifecycle_CancelTimeoutKeepsLockAndResources`（`internal/core/sandbox_lifecycle_test.go:548-642`）新增真实注册：`fake.Open(...)` + 断言 `fake.Adapter(task.ID) != nil`（`:580-586`；fake.Open 将 adapter 写入 map），`cancelSandboxTask` 超时 `CloseWithReason(Cancel)` 删除 adapter、`closeN++` 并调用 `onClosed→onAgentSessionClosed`（`internal/core/task_runner_acp_test.go:220-245`）。
- 新增断言：`fake.closeCount()!=1 || fake.Adapter!=nil` 失败（`:601`）、phase idle、plan 3 grants + principal 保留、`RepoSessionActive==task.ID`、宿主 `git branch` 判 `host_git_blocked`（`:603-617`）；随后 `runner.Resume` 重开新会话，等待 `openCount>=2`/adapter 重建/任务 completed idle，断言锁仍为 task.ID、宿主 git 写仍 blocked、backend 本次新增 Op 为 0（`:619-640`）；最后显式 Destroy 释放锁。
- 有效性判定：在初版 `138e0cf`（`onAgentSessionClosed` 无条件 release）下，超时 Close 触发回调后会释放同仓锁，`:603-617` 直接失败；修后 `741166c`/`5ae4845` 通过。此前复审指出的“测试未注册 adapter、closeN 不增长、回调未触发”已消除。SessionNotFound 分支未单列（复审要求为“SessionNotFound 或直接 CloseWithReason(Cancel)”二选一），现覆盖强制 Close(Cancel)+Resume 重开路径；列为非阻塞覆盖注记。

**2. D1 重启同步判定与口径 —— 成立，且未误伤正常场景**
- 接线：`internal/sandbox/attempt_binding.go:204-216` 新增 `AttemptRegistry.IsRetired(id)`（规范化 key 查 `retired` map）；`internal/core/sandbox_prod_wiring.go:702-710` `IsTaskAttemptRetired` 仅对 sandbox+非 nil runtime 构造 `NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, task.EffectiveAttempt())`；`AttachTaskRunner` 注入 `tr.SetSandboxAttemptRetired(rt.IsTaskAttemptRetired)`（`sandbox_prod_wiring.go:672`，setter `sandbox_lifecycle.go:128-133`）；`ResumeRich` 入队前判定 `phase==destroyed || retired` 返回 `errSandboxDestroyed`（`task_runner.go:932-938`）。
- 重启孤儿对账确会写入 retired：`internal/sandbox/lease_reconcile.go:70-81` 对非 Active 的 `PersistedAttempts` 调 `attempts.Retire(id)`；生产启动从 store 计算 running/waiting_input 活跃集（`cmd/pieqi/sandbox_wiring.go:311`、`internal/core/sandbox_prod_wiring.go:1234-1252`），completed/failed/cancelled 进入 orphan 回收。
- 测试 `TestSandboxLifecycle_RestartOrphanReconcileFailsClosedAndRebuildsFresh`（`internal/core/sandbox_lifecycle_test.go:882-978`）真实构造 rt1（3 个任务：原 running 后改 failed、completed、cancelled）→ `rt1.Close()` → `opts2.ActiveAttempts=nil` 重装 rt2 + 新 runner2 → `AttachTaskRunner` 注入 retired 探针；对三类任务调用真实 `runner2.Resume` 均断言 `errors.Is(err, errSandboxDestroyed)`（`:957-961`），继续断言底层 `rt2.EnsureTaskReady(task)` 返回 `SandboxWiringCodeAttemptActivate` 兜底，以及新任务可重建 principal。
- 有效性：在 `741166c`（只有 phase 检查、无 retired 探针）下新进程 lifecycle map 为空，`Resume` 返回 nil（入队），该测试失败；`5ae4845` 通过。LogicalTaskID/Attempt key 与租约一致（`internal/sandbox/lease_plan.go:135,233` 用 `EffectiveLogicalTaskID()` 写 grant，persist/reconcile 同源）。
- 正常场景无误伤核验：首次未启动任务尚未 retired；同进程终态 idle 复用由 `TestSandboxLifecycle_TerminalRetainsAndACPResumeReusesWithoutRegrant`、`CancelThenResumeReusesSandbox` 覆盖（Resume 成功、openCount=1/2、零后端调用）；Attempt+1 新任务为新 TaskID 且注册表以同 LogicalTaskID 新 Attempt 激活，`TestSandboxLifecycle_IdleTTLDestroyAndRebuildNextAttempt` 断言 Attempt=2 + 3 grants + 新 principal/holder 且 EnsureTaskReady 成功（`:279-371`）；`IsTaskAttemptRetired` 对非 sandbox/nil runtime/nil attempts 返回 false（`sandbox_prod_wiring.go:704-709`），`ResumeRich` 外层仅 `t.IsSandbox()`；无 runtime 单测路径 `sandboxAttemptRetired==nil` 跳过。
- 口径/台账：选项 B（fail-closed，不绕过 M4-2 retired 不可重放/不复用 lease ID）与 `docs/notes/sandbox-mvp-progress.md` 及代码/测试一致：同进程销毁与重启孤儿/接替退休均同步 `errSandboxDestroyed`；EnsureTaskReady 仍保留 `sandbox_attempt_activate_failed` 兜底；failed 可 Attempt+1（API 销毁旧资源），completed/cancelled 只能新建任务。无需再请用户裁决；若后续要同任务 TTL 后透明重建另立 ADR 的口径已写明。

**3. cmd 零值用例 —— 有断言并通过**
- `cmd/pieqi/sandbox_wiring_test.go:161` 新增 `{"env-zero-falls-back", "0s", 7m, 7m, DefaultSandboxCancelSettleTimeout}`；实现 `cmd/pieqi/sandbox_wiring.go:329-334` 用 `perr == nil && d > 0` 才采用，否则告警回退默认。临时 `web/dist/_test_embed.txt` 下运行 `go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv' -count=1 -v`：5 个子测试（含 `env-zero-falls-back`、`env-invalid-falls-back`、`cfg-zero-idle-uses-default`）全部 PASS，`ok pieqi/cmd/pieqi 0.872s`，EXIT=0；随后删除临时 `web/dist`，status 恢复。

**4. API Attempt+1 销毁断言 —— 有效（接入真实运行时，非仅私有根）**
- 测试 `TestAPI_CreateAttempt_DestroysPreviousSandboxResources`（`internal/api/task_attempts_test.go:273-365`）装配真实 `core.AssembleSandboxRuntime`（`FakeACLBackend` + `env.store.SandboxLeaseRepo()` + healthy doctor probes + ProviderFactory，`:289-307`）并 `rt.AttachTaskRunner(env.srv.runner)`（`:308`）。前置断言 plan 3 grants、`AttemptPrincipal(src,1)` 存在、`RepoSessionActive(dataRoot, work).TaskID==src.ID`（`:326-334`），造私有根文件后 POST attempts（`:349`）；响应 Task.Attempt=2 新 ID 且 sandbox；随后断言旧 plan 为 `LeaseMissing`、旧 ACL principal 已回收、旧同仓锁 holder==nil、旧私有根不存在（`:352-364`）。生产路径 `internal/api/task_attempts.go:119-124` 对非幂等 `res.Previous` 调 `s.runner.DestroySandboxTask(..., Delete)`，测试通过真实 runner 覆盖该接线。
- 装配合理无副作用：`dataRoot` 独立于默认根；`env` 隔离 PIEQI_HOME；`defer rt.Close()` 停 reaper；测试定向 PASS（0.46s）。未单独断言旧 worktree/secret/fs-helper（夹具为普通目录、secret policy 返回 nil，这些资源销毁在 core `ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot` 等已覆盖），属非阻塞覆盖注记而非假测试。

**5. F2/F3 回归与旧断言 —— 仍成立，新增断言有效**
- `741166c..5ae4845` 中 F2/F3 生产代码未变（只有 `internal/sandbox/lifecycle_reuse_test.go` 改动），此前核验的 Materialize 无条件 HolderMatches、HolderMatches 空 specs 拒绝、applySecrets→SyncHolder、AgentManager.CloseWithReason 先 adapter.Close 再摘表/并发阻塞/回调重入 no-op、destroy 无条件 Close 与并发 Close 顺序测试均在本次全量/定向复跑中 PASS。
- `TestSecretDenyManager_SyncHolderAndHolderMatches` 新增断言（`internal/sandbox/lifecycle_reuse_test.go:83-99`）：失败注入 `RevokeDenyWrite` 后除内存 Snapshot 外，用 `sameACLEntries` 断言 backend 生效 ACE 集合恢复（`:98-100`）；`sameACLEntries` 按 `ACLEntry.Key()` 去重（`:127-146`），因为 `FakeACLBackend.remove` 删除 entries map 但不清理 `order`，撤销后重授同一 ACE 会在 `order` 重复，集合比较是有效语义（若 rollback 缺失，RevokeRead 已删掉的 deny-read key 不会恢复，比较失败）。
- 多 holder 共享 target（`:102-126`）：holder2 AddHolder(A) 后 holder 清空，断言 holder 不匹配 A、holder2 仍匹配 A、backend ACE 集未丢（`revokeRead/Write` 仅在最后 holder 离开时触发），最后 holder2 清空断言 snapshot 与 backend entries 均空；代码 `internal/sandbox/secret.go:529-640` 引用计数/最后持有者撤销逻辑与断言一致。失败用例真实非空。
- `cancelSandboxTask` destroyed 守卫（`internal/core/sandbox_lifecycle.go:299-301,341-345`）：在 `st.phase==destroyed` 时 `updated==nil` 恢复分支与末尾回 idle 分支均不改写 destroyed；见非阻塞风险 1 的极窄竞态残留。

三、独立复跑（未设 GOTMPDIR，cwd `/d/code/go/pieqi-v5`，GOTMPDIR=[]；首次误加 `env -u` 导致输出缺失已弃用，以下为直接 `go test` 原始输出）
```
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	17.232s
ok  	pieqi/internal/sandbox/pipe	3.019s
SANDBOX_EXIT=0

$ go test ./internal/agent -count=1
ok  	pieqi/internal/agent	14.072s
AGENT_EXIT=0

$ go test ./internal/core -run "TestSandboxLifecycle_|TestSandboxCleanupOrder|TestSandboxAutoLease|TestSandboxWiring_|TestTaskRunner_ReleasesSandboxHelper|TestSandboxRepoSessionLock_" -count=1 -v
--- PASS: TestSandboxLifecycle_TerminalRetainsAndACPResumeReusesWithoutRegrant (2.04s)
--- PASS: TestSandboxLifecycle_CancelThenResumeReusesSandbox (1.43s)
--- PASS: TestSandboxLifecycle_CancelSettleTimeoutStateMachine (0.20s)
--- PASS: TestSandboxLifecycle_IdleTTLDestroyAndRebuildNextAttempt (0.44s)
--- PASS: TestSandboxLifecycle_EnvProviderInvalidDestroyOnResume (0.13s)
--- PASS: TestSandboxLifecycle_ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot (1.32s)
--- PASS: TestSandboxLifecycle_ACPSessionReaperClosesThenDestroys (1.32s)
--- PASS: TestSandboxLifecycle_CancelTimeoutKeepsLockAndResources (1.48s)
--- PASS: TestSandboxLifecycle_DeadAdapterReopenKeepsLock (2.10s)
--- PASS: TestSandboxLifecycle_SecretPolicyChangeInvalidatesFastPath (0.17s)
--- PASS: TestSandboxLifecycle_TTLDestroyedCompletedTaskFailClosedAndNewTaskRebuild (0.35s)
--- PASS: TestSandboxLifecycle_RestartOrphanReconcileFailsClosedAndRebuildsFresh (0.41s)
--- PASS: TestSandboxLifecycle_BackgroundIdleReaperTickDestroys (0.16s)
--- PASS: TestSandboxCleanupOrder_*（12 项全部 PASS）
--- PASS: TestSandboxAutoLease_* / TestSandboxWiring_* / TestTaskRunner_ReleasesSandboxHelperOnDestroy / TestSandboxRepoSessionLock_* 全部 PASS
PASS
ok  	pieqi/internal/core	26.452s
CORE_TARGET_EXIT=0  PASS_CNT=56 FAIL_CNT=0

$ go test ./internal/api -run 'TestAPI_CreateAttempt' -count=1 -v
--- PASS: TestAPI_CreateAttempt_AuthAndValidation (1.74s)
--- PASS: TestAPI_CreateAttempt_RequirementCopiesNodeAndSandboxGate (0.93s)
--- PASS: TestAPI_CreateAttempt_DestroysPreviousSandboxResources (0.46s)
PASS
ok  	pieqi/internal/api	3.740s
API_ATTEMPT_EXIT=0

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	185.311s
CORE_FULL_EXIT=0

$ go test ./internal/api -count=1
ok  	pieqi/internal/api	37.187s
API_FULL_EXIT=0

$ go vet ./internal/core/... ./internal/sandbox/... ./internal/api/... ./internal/agent/...
VET_EXIT=0          # 无输出

$ go test ./internal/config -run TestConfig_Example -count=1
ok  	pieqi/internal/config	2.283s
CONFIG_EXIT=0

$ go test ./internal/sandbox -run 'TestSecretDenyManager_SyncHolderAndHolderMatches|TestLeaseApplyService_IsPlanMaterializedAndSecretSpecSync' -count=1 -v
--- PASS: TestSecretDenyManager_SyncHolderAndHolderMatches (0.05s)
--- PASS: TestLeaseApplyService_IsPlanMaterializedAndSecretSpecSync (0.08s)
PASS
SECRET_TEST_EXIT=0

$ mkdir -p web/dist && printf 'placeholder' > web/dist/_test_embed.txt
$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv' -count=1 -v
--- PASS: TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv (0.51s)
    --- PASS: .../default-settle (0.09s)
    --- PASS: .../env-valid-settle (0.10s)
    --- PASS: .../env-zero-falls-back (0.10s)
    --- PASS: .../env-invalid-falls-back (0.11s)
    --- PASS: .../cfg-zero-idle-uses-default (0.10s)
ok  	pieqi/cmd/pieqi	0.872s
CMD_WIRING_EXIT=0
（随后删除临时 web/dist，git status --short 仅 ?? .tmp-g3c-optin-run/）
```
全绿，无新失败；本机无 gcc，未运行 `-race`。

四、非阻塞风险（修复后可挂账/3.2/3.4）
1. `cancelSandboxTask` 极窄并发残留：函数入口先 `prevPhase := st.phase; st.phase = cancelling`（`sandbox_lifecycle.go:285-286`）未在 `prevPhase==destroyed` 时直接拒绝；若 destroy 已完成置 destroyed 而任务状态仍可取消（例如运行中被显式/环境销毁后再并发 Cancel），transition 成功分支末尾守卫看到的是 `cancelling`（非 destroyed）而写回 idle。安全层仍 fail-closed（Attempt 已 retired，`ResumeRich` 仍同步拒绝、`EnsureTaskReady.Activate` 仍拒），仅 lifecycle phase 失真；建议入口检测 `prevPhase==destroyed` 早退并补并发 Cancel+Destroy 测试。
2. `SecretDenyManager.SyncHolder` 仍非原子（AddHolder 后释放锁再 prune；并发 RemoveHolder/ReleaseTask 可致状态不收敛），rollback 重授失败仅忽略（既有 RemoveHolder 同）。
3. API Attempt+1 测试未覆盖旧 worktree/secret/fs-helper（普通目录 + nil secret policy；这些路径在 core 测试覆盖）；无 SessionNotFound 专用重开锁测试（同意图 forced Close(Cancel) 已覆盖）。
4. `buildSandboxTaskEnv`/`DestroySandboxTaskPrivateConfig` 仍用 `config.DefaultDataRoot()` 而非 runtime dataRoot（生产 main 一致；自定义接缝风险，首审已挂账）；cleanup hook 失败不重试仍写 `sandboxCleaned`（既有）。
5. G5 真机多轮/TTL/重启孤儿/取消 settle 留 3.2 强制复验；`-race` 因无 gcc 仍为遗留验证项。

五、结论
- 裁决：**PASS**。复审 3 项必须修复（F1 测试有效性、D1 重启真实 Resume 入口与口径、cmd `0s` 用例）及 API Attempt+1 销毁断言、F2 回滚/多 holder 断言均已真实闭环且有有效断言；独立复跑 sandbox/agent/core 全量+定向/api 全量+定向/vet/config/cmd wiring 全部 exit=0，格式/范围/上游合规。
- 允许进入 **2.5**；真机门与上述非阻塞风险按台账挂账 3.2/3.4，不得据此把真机项标 PASS。

## 2026-12-18 任务 2.5（commit 8b01274）

独立 Supervisor 只读审计（新上下文；未改业务代码/测试、未执行 git 写操作、未启停服务、未改配置、未杀进程；审计轨迹仅追加本节到本文件）。
审计对象：`8b01274`（`feat(sandbox): 实现 2.5 ACP 回调沙箱化…`）、`2cfd654`（`docs(sandbox): 记录 2.5…待审计`）；计划 `C:/Users/13631/.codebuddy/mvp_plan_prompt.md:106`；台账 `docs/notes/sandbox-mvp-progress.md:26`。

一、裁决
- **REJECT**（必须先修复阻塞项 F1 并补有效测试后再复审）。**不可进入 2.6**。
- 安全侧结论：本次新增 `ReadTextFile`/`CheckRead`/`ReadFile` 主逻辑总体 fail-closed、边界基本正确且单测/全量全绿；但 **SandboxFS 在默认生产 ACP 会话链路上被丢弃**，2.5 的 Read/Write 回调在默认多 Agent 会话管理器路径下全部 fail-closed，2.5 声称的「SandboxFS 全链透传」不成立，2.5 新增读功能在默认生产链路上不可用。

二、阻塞项 F1（必须修复）：默认生产 ACP 会话链路丢失 `SessionConfig.SandboxFS`
- 注入侧：`internal/core/task_runner.go:1687-1688` 在 `ensureACPSession` 中把 `cfg.SandboxFS = sandboxFileSystemAdapter{fs: fs}`。
- 默认路由：`cmd/pieqi/main.go:332-343` —— 「是否进入 session 驱动路径」判据为 `claudeTransportRT == "sdk-bridge" || len(acpProviders.Agents) > 0`（`main.go:336`）；`ClaudeTransportOrDefault()` 空值默认返回 `"sdk-bridge"`（`internal/agent/provider.go:134-139`），且出厂默认启用全部 manifest agent（`enabledSet` 空 Enabled = 全部，`internal/agent/provider.go:179-197`；ACP 系 manifest 含 qoder/dsh/codebuddy/cursor：`internal/agent/manifest.go:113,133,155,174`）。⇒ 默认进入 `agent.NewMultiAgentSessionManager`（`main.go:337`）并 `runner.SetAgentManager(mgr, true, …)`（`main.go:343`）。
- 丢字段点 1：`internal/agent/manager.go:337-351` `SetAvailableAgents` 为每个 agent 装 `newSessionBackedAdapter(n, nil)`；`internal/agent/sessionadapter.go:83-91` `NewSession` 组装的 `OpenParams{…}` **没有 SandboxFS 字段**（`internal/agent/session.go:147-164` `OpenParams` 仅含 Sandbox/SandboxEnv/TransportFactory/Attempt，无 SandboxFS）。
- 丢字段点 2：`internal/agent/provider.go:401-405` `openACPSession` 用 `OpenParams` 构造 `SessionConfig{Cwd…, Sandbox: p.Sandbox, SandboxEnv: p.SandboxEnv, Attempt: p.Attempt}`，**未传 SandboxFS**。
- 结果：`ACPAgent.NewSession`（`internal/agent/acp.go:734-741`）执行 `a.sandboxFS = cfg.SandboxFS` → nil。之后沙箱任务：
  - `WriteTextFile`（`internal/agent/acp.go:2457-2460`）返回 `"sandbox mode requires filesystem service for write_text_file"`；
  - 2.5 新增 `ReadTextFile`（`internal/agent/acp.go:2408-2411`）返回 `"sandbox mode requires filesystem service for read_text_file"`。
  - 属 fail-closed（无越界读/写绕过），但功能完全不可用；默认 `sdk-bridge` 下沙箱 gate 会另拒 claude（`internal/core/sandbox_gate.go:15-24` + `internal/agent/capability.go:81-90`），可运行沙箱的 ACP agent（codebuddy/qoder/dsh/cursor）与 claude print 只要走多 Agent session manager 均命中此丢字段；仅旧 `use_acp=true` 的 `NewAgentManager` 路径（`internal/agent/manager.go:119-141,269`）能直达 `ACPAgent.NewSession` 保留 SandboxFS。
- 未测到原因：2.5 测试只验证 `ACPAgent.NewSession` 直属传（`internal/agent/acp_fs_sandbox_test.go:253` `TestACPAgentNewSession_SandboxFSPropagated`）与 core 用 fake agentRunner 的 `call.sandboxFS`（`internal/core/sandbox_private_config_test.go:37-41`），没有经过 `NewMultiAgentSessionManager → sessionBackedAdapter → agent.Open → openACPSession` 真实链路；`git grep` 可见 `SandboxFS` 在 `internal/agent/session.go`、`sessionadapter.go`、`provider.go` 中完全缺席（`grep -rn "SandboxFS" internal/ cmd/ --include="*.go"` 输出仅 acp/adapter/core/tests 命中）。
- 必须修复：给 `OpenParams` 增 `SandboxFS SandboxFileSystem`；`sessionBackedAdapter.NewSession` 透传 `cfg.SandboxFS`；`openACPSession` 透传进 `SessionConfig`；补一条覆盖默认多 Agent/session provider 链路的集成测试（证明真实 `ACPAgent` 收到非 nil `sandboxFS` 并能完成一次经 `TaskFilesystem` 的读/写，以及缺 provider 仍 fail-closed）。修复后重新全量复跑并复审。

三、语义复核（除 F1 外逐项）
1. 接口与服务实现：
   - `agent.SandboxFileSystem` 已含 `WriteTextFile` + `ReadTextFile`（`internal/agent/acp_fs_sandbox.go:17-21`）；`SetSandboxFileSystem` 保留（`:24-29`）；`SessionConfig.SandboxFS`（`internal/agent/adapter.go:150`）；直接 `ACPAgent.NewSession` 沙箱复制、非沙箱清空（`internal/agent/acp.go:734-741`），`TestACPAgentNewSession_SandboxFSPropagated` PASS。
   - `core.sandboxFileSystemAdapter` 实现两方法（`internal/core/sandbox_task_fs.go:78-90`）；nil `fs` 返回错误（:86-88），agent 侧 nil 服务再 fail-closed（`acp.go:2408-2411,2457-2460`）。
   - 仓库内非测试代码仅 `sandboxFileSystemAdapter` 一个实现；测试 `fakeSandboxFS` 已补齐 `ReadTextFile`（`internal/agent/acp_fs_sandbox_test.go:43-55`）。`GOOS=linux go build ./internal/sandbox ./internal/agent` exit=0。
2. `ReadTextFile` 沙箱分支（`acp.go:2402-2440`）：
   - 先判 `a.sandboxFS == nil` fail-closed；再 `a.fsPathGuard().ResolvePath(a.workDir, a.fsExtraRoots(), params.Path)`（`fsExtraRoots` 沙箱只来自 `sandboxPrivateRoots()`，见 `acp.go:2550-2554`、`acp_fs_sandbox.go:63-103`，不回落宿主家目录）；再调 `sandboxFS.ReadTextFile(ctx, resolved)`；随后统一 `normalizeLineEndings` + `line/limit`（`acp.go:2436-2440`）。非沙箱 else 分支保持 `resolveSessionPath`+`os.ReadFile`（`:2425-2434`），零回归。
   - 外部访问先在 guard 被拒、不调服务（测试 `TestACPReadTextFile_SandboxPathGuardRejectsOutsideBeforeService` PASS）。
3. `CheckRead`/`ReadFile`（`internal/sandbox/fs_read.go:19-134`）：
   - `CheckRead`：nil/缺 service/缺 taskID → 结构化拒绝（:21-29）；`checkAttemptActive`（:30-32）；`tf.resolve` 走 `ResolvePath`（拒绝 `..`/UNC/ADS/8.3/未授权 reparse，见 `resolve.go`）；不存在 → `FsCodeNotFound`（:37-40）；`SecretDenies.CheckResolved(res, OperationRead)`（:41-45）；`readAllowed` 命中 `ReadRoots`（`TaskPrivateRoot`）或 `LeasePlan` 内同 taskID/attempt/logicalTaskID 的 path grant（:46-49,58-98）；`checkAttemptRoot` 跨 Attempt 根冲突拒绝（:50-54）。结构化 *FsRejection 覆盖。
   - `ReadFile`（:102-134）：ctx 取消前置拒绝（:106-108）→ `CheckRead` → `platformOpenExisting(res.AbsolutePath, fsAccessRead, false)`（:120；Windows 用 `FILE_FLAG_OPEN_REPARSE_POINT|FILE_FLAG_BACKUP_SEMANTICS`，`fs_handle_windows.go:47-59`）→ `validateOpenedHandle` 校验 reparse/卷 ID/文件 ID/最终路径（`fs_service.go:410-470`；失败内部关句柄）→ `defer v.Close()`（:128）→ 同句柄 `platformReadAll`（:129；`fs_handle_windows.go:200-223` ReadFile 循环至 EOF/ERROR_HANDLE_EOF）→ 错误结构化 `FsCodeIOError`。目录句柄读会由 ReadFile 返回错误并结构化拒绝（非绕过）。
   - 非 Windows：`platformOpenExisting` 与 `platformReadAll` 均 `errFsUnsupported`（`fs_handle_other.go:10-12,32`），`GOOS=linux go build` 通过。
   - 写链回归：`.git`/reparse/租约校验在 `resolveTargetWithinLease`（`fs_service.go:383` `.git` 组件拒绝）与 `TaskFilesystem.requestFor`（`task_fs.go:188+`）未改；sandbox 全量测试含 `.git` 写拒绝 PASS；`.git` 读未被 CheckRead 单独拒绝（见非阻塞 1）。
4. `ReadRoots` 生产接线：`SandboxFSProviderConfig.ReadRoots`（`internal/core/sandbox_task_fs.go:202-203`）映射到 `sandbox.TaskFilesystemOptions.ReadRoots`（:348-350，`internal/sandbox/task_fs.go:37-39,74`）；默认生产 provider 注入 `TaskPrivateRoot(rt.dataRoot, task.ID, EffectiveAttempt())`（`internal/core/sandbox_prod_wiring.go:595-600`）。与 `BuildTaskEnv` 私有根派生一致（`internal/sandbox/env.go:87,270,292`）。
5. `request_permission`：`git diff 52e0c92..8b01274 -- internal/agent/acp.go` 仅 1 个 hunk（`@@ -2400,14 +2400,38 @@`，仅 `ReadTextFile` 函数体）；`RequestPermission`（`acp.go:2243`）未改。已有沙箱权限测试通过：`internal/core/agent_perm_sandbox_m1_test.go:29` `TestWirePermission_ForbiddenRejectedBothModes`、`:89` `TestWirePermission_LeaseCheckBeforeAutoApprove`，`internal/sandbox/permission_test.go`（ForbiddenPolicy 两模式）见 sandbox 全量 PASS。

四、测试真实性与覆盖
- 新增/修改测试有效（非空断言、能钉住对应行为）：`acp_fs_sandbox_test.go:270,300,324,351`（走服务/CRLF 归一化、nil 服务 fail-closed 且 message 含 read_text_file、拒绝传播且 write 调用为 0、真实 guard 越界先拒）；`fs_read_test.go:52`（范围、私有读根、SecretDeny、越界、缺失、退休 Attempt）；`fs_read_windows_test.go:12`（同句柄读、私有根、SecretDeny/越界结构化码、取消 ctx）；`sandbox_fs_read_test.go:13`（adapter 读 + nil fail-closed）。
- 真实进程/全链缺口（阻塞项 F1 即由此漏出）：未覆盖默认 `NewMultiAgentSessionManager`/`sessionBackedAdapter`/`agent.Open` 的 SandboxFS 透传；未覆盖 `buildDefaultProvider` 的 `ReadRoots` 注入（新增闭包无单测）；无真实 `ACPAgent` + 真实 `TaskFilesystem` 全链读/写。
- 其他非阻塞补测项：symlink/junction 读逃逸、目录读拒绝、命中 `TaskPrivateRoot` 的同级/兄弟任务根越权负例、读路径 reparse/身份 TOCTOU 负例、非 Windows unsupported 行为、跨 Attempt CheckRoot 读拒绝、`.git` 读/写对照、`ReadFile` Windows 取消用例目前只断言 err!=nil（未断言结构化码）、core adapter 测试用非 helper-backed `NewFilesystemService()` 且无 ReadRoots。

五、范围/红线/格式（命令与原始输出）
```
$ git show --stat 8b01274
 internal/agent/acp.go                    |  40 +++++++--
 internal/agent/acp_fs_sandbox.go         |   2 +
 internal/agent/acp_fs_sandbox_test.go    | 120 +++++++++++++++++++++++++++
 internal/core/sandbox_fs_read_test.go    |  42 ++++++++++
 internal/core/sandbox_prod_wiring.go     |   6 ++
 internal/core/sandbox_task_fs.go         |  12 +++
 internal/sandbox/fs_handle_other.go      |   2 +
 internal/sandbox/fs_handle_windows.go    |  26 ++++++
 internal/sandbox/fs_read.go              | 134 +++++++++++++++++++++++++++
 internal/sandbox/fs_read_helpers_test.go |  11 +++
 internal/sandbox/fs_read_test.go         |  97 ++++++++++++++++++++++
 internal/sandbox/fs_read_windows_test.go |  55 +++++++++++++
 internal/sandbox/task_fs.go              |   5 ++
 13 files changed, 544 insertions(+), 8 deletions(-)
$ git show --stat 2cfd654
 docs/notes/sandbox-mvp-progress.md | 6 +++---
 1 file changed, 3 insertions(+), 3 deletions(-)
$ git status --short
?? .tmp-g3c-optin-run/
$ git show --check 8b01274; echo check_exit=$?   # check_exit=0
$ git show --check 2cfd654; echo check_docs_exit=$? # check_docs_exit=0
$ git rev-parse @{u}
fatal: no upstream configured for branch 'sandbox-mvp/mvp'
$ git branch -r --contains 8b01274 ; git branch -r --contains 2cfd654
(empty)
$ ls -ld .mvp-probe ; ls -la web/dist
ls: cannot access '.mvp-probe': No such file or directory
ls: cannot access 'web/dist': No such file or directory
```
- 13 个改动 Go 文件逐个 `git show 8b01274:<f> | tr -d '\r' | gofmt -d`：全部无输出（GOFMT_OK ×13）。
- `GOOS=linux go build ./internal/sandbox ./internal/agent` → `LINUX_BUILD_EXIT=0`。
- 无配置模板/服务/前端改动；`.tmp-g3c-optin-run/` 为既有未跟踪目录，`.mvp-probe` 不存在；无 push/上游/远端包含。

六、独立复跑（未设 GOTMPDIR，cwd `/d/code/go/pieqi-v5`，`GOTMPDIR=[]`、`go1.27.3 windows/amd64`、`GOFLAGS=[]`）
```
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.568s
ok  	pieqi/internal/sandbox/pipe	2.589s
SANDBOX_EXIT=0

$ go test ./internal/agent -count=1
ok  	pieqi/internal/agent	15.378s
AGENT_EXIT=0

$ go test ./internal/core -run "TestACP|TestSandbox|TestTaskRunner_ACP|TestAgentPerm|TestSandboxFileSystemAdapter_" -count=1 -v
(95 个 --- PASS，0 个 --- FAIL；末尾:)
--- PASS: TestSandboxFileSystemAdapter_ReadTextFileAndNilFailClosed (0.01s)
ok  	pieqi/internal/core	32.771s
CORE_TARGETED_EXIT=0

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	187.459s
CORE_FULL_EXIT=0

$ go test ./internal/api -run 'TestAPI_CreateAttempt' -count=1 -v
--- PASS: TestAPI_CreateAttempt_AuthAndValidation (1.75s)
--- PASS: TestAPI_CreateAttempt_RequirementCopiesNodeAndSandboxGate (1.05s)
--- PASS: TestAPI_CreateAttempt_DestroysPreviousSandboxResources (0.46s)
ok  	pieqi/internal/api	3.727s
API_ATTEMPT_EXIT=0

$ go vet ./internal/agent/... ./internal/sandbox/... ./internal/core/... ./internal/api/...
VET_EXIT=0            # 无输出

$ go test ./internal/agent -run 'TestACP(ReadTextFile|WriteTextFile)|TestACP.*Sandbox|TestACPAgentNewSession_Sandbox' -count=1 -v
--- PASS: TestACPReadTextFile_SandboxRoutesThroughSandboxFS (0.02s)
--- PASS: TestACPReadTextFile_SandboxNilServiceFailsClosed (0.02s)
--- PASS: TestACPReadTextFile_SandboxServiceRejectionPropagates (0.02s)
--- PASS: TestACPReadTextFile_SandboxPathGuardRejectsOutsideBeforeService (0.02s)
ok  	pieqi/internal/agent	3.003s

$ go test ./internal/sandbox -run 'TestTaskFilesystem_(CheckRead|ReadFile)|TestSecretDeny|TestFsHelper|TestForbidden' -count=1 -v
(44 个 --- PASS；含 TestTaskFilesystem_CheckReadScopeSecretDenyAttemptAndReadRoots、TestTaskFilesystem_ReadFileSameHandleWindows)
ok  	pieqi/internal/sandbox	1.698s
```
- 全绿、无新失败；本机无 gcc，未运行 `-race`（沿用遗留验证项）。
- 注意：上述全绿**不能**证明 F1 已覆盖——所有测试均绕过了默认 `NewMultiAgentSessionManager → agent.Open → openACPSession` 链路（该断言以静态调用链与 `grep SandboxFS` 证据为准）。

七、非阻塞风险/覆盖注记（修 F1 后可挂账）
1. `.git` 读未拒：`CheckRead` 不检查 `ForbiddenSet` 也不检查 `.git` 组件，写侧 `resolveTargetWithinLease` 仍拒（`fs_service.go:383`）。租约根内 worktree `.git` 指针文件/project-root 布局下 `.git/config` 可经 ACP 读；是否需 deny-read 请产品/安全确认，并补读写对照测试。
2. `readAllowed` 的 LeasePlan grant 循环不筛 `Operation`（`fs_read.go:75-96`）：当前生产 plan 仅对同任务写根授予 write/delete/move（`lease_plan.go:227-238`），无实际放宽；未来若出现 OperationRead/Exec 或更宽 path grant 会被当读根，建议显式限定任务根/操作并补负例。
3. 读侧测试缺口见第四节；`ReadRoots` 默认 provider 闭包无单测；`buildSandboxTaskEnv` 用 `config.DefaultDataRoot()`（`task_runner.go:1628`）而 provider `ReadRoots` 用 `rt.dataRoot`（`sandbox_prod_wiring.go:599`），生产 main 同源（`main.go:93`），自定义注入 DataRoot 接缝不同会出现私有根读 fail-closed（沿用既有 seam 挂账）。
4. `ReadTextFile` 错误信息拼入 resolved 路径（`acp.go:2418`）且 SecretDeny detail 含 deny 目标 canonical 路径（`secret.go:850-856`）→ 仅路径披露、不含 secret 值（写链既有同风格）；`platformReadAll` 全量进内存、循环中不查 ctx、无大小上限（与既有非沙箱 `os.ReadFile` 同类）。
5. 私有读根=整个 `TaskPrivateRoot`，其中 CodeBuddy 任务含宿主 auth 副本（`env.go:292-294`）；台账已按 §0.8 接受为任务自身私有边界，沙箱进程本就可访问自身私有 HOME，不视为新增越权。
6. `CheckRead` 仅要求 `tf.service != nil` 不要求 helper-backed（`fs_read.go:24-26,98-110`）；生产 core `sandboxTaskFilesystem` 已在注入前强制 helper-backed（`internal/core/sandbox_task_fs.go:94-101`），直接构造 TaskFilesystem 可绕过该标记但无生产入口。
7. 真机 Write/Edit/Read/权限请求闭环、越界/SecretDeny 实测留 3.2；`-race` 无 gcc 未跑。

八、结论
- 裁决：**REJECT**。阻塞项 F1：默认生产多 Agent/session 路径丢弃 `SessionConfig.SandboxFS`，导致 2.5 的 `ReadTextFile`（及既有 `WriteTextFile`）在默认生产 ACP 沙箱会话中全部 fail-closed，2.5「SandboxFS 全链透传」不成立；其余 2.5 读写边界/SecretDeny/同句柄读实现与单测成立，独立复跑 sandbox/agent/core 定向+全量/api/vet/交叉编译全绿。
- 不可进入 2.6；修复 F1、补默认链路集成测试并复审 PASS 后再推进（非阻塞项挂账 3.2/后续）。

## 2026-12-18 任务 2.5 复审（commit dc222db）

独立 Supervisor 只读复审（新上下文；未改业务代码/测试、未执行 git 写操作、未启停服务、未改配置、未杀进程；仅追加本节到本文件，未 commit）。
审计对象：`8b01274`（2.5 实现）+ `dc222db`（F1 修复）+ `7581cd0`（docs 记录）；计划 `C:/Users/13631/.codebuddy/mvp_plan_prompt.md:106`；台账 `docs/notes/sandbox-mvp-progress.md`。

一、裁决
- **PASS**。首审阻塞项 F1（默认多 agent 链路丢 SandboxFS）已真实修复且有有效默认链路集成测试；2.5 其余语义未被破坏；独立复跑全绿；范围/红线/格式合规。
- 可进入 **2.6**。真机 Write/Edit/Read/权限请求闭环、越界/SecretDeny 实测仍归 3.2；非阻塞项见第六节（其中 TransportFactory 生产接线为 3.2 前置待办）。

二、F1 修复核验（代码链路）
1. 字段与透传：
   - `internal/agent/session.go:160-161`：`OpenParams` 新增 `SandboxFS SandboxFileSystem`。
   - `internal/agent/sessionadapter.go:91`：`sessionBackedAdapter.NewSession` 组装 `OpenParams{... SandboxFS: cfg.SandboxFS ...}`。
   - `internal/agent/provider.go:403`：`openACPSession` 构造 `SessionConfig{... SandboxFS: p.SandboxFS ...}`。
   - `internal/agent/claude/factory.go:128`：`openPrintFallback` 传给 `PrintAgent.NewSession`（PrintAgent 不消费该字段，对沙箱无行为影响）。
2. 默认生产链路逐跳：
   - `cmd/pieqi/main.go:336-343`：默认 `NewMultiAgentSessionManager(...)` → `runner.SetAgentManager`。
   - `internal/agent/sessionadapter.go:480-489` → `NewAgentSessionManager` + `SetAvailableAgents`；`manager.go:337-351` 每个 agent 工厂 `newSessionBackedAdapter(n, nil)`（open=nil → `agent.Open`）。
   - `manager.go:173-238` Open → `createAdapterWithFallback`（:256-298）→ `primaryFor`（:308-331）→ `primaryAdapter.NewSession(ctx, cfg)` → `sessionadapter.go:83-101` → `agent.Open`（`session.go:187-195`）→ registry（`provider.go:237-247` init）→ `openACPSession` → `NewACPAgent` + `adapter.NewSession`（`provider.go:402-403`）→ `ACPAgent.NewSession`（`acp.go:734-741`）在 `cfg.Sandbox` 时 `a.sandboxFS = cfg.SandboxFS`。
   - `internal/core/task_runner.go:1679-1689` 仍先注入 `cfg.SandboxFS = sandboxFileSystemAdapter{fs: fs}`（仅 helper-backed 时非 nil，`sandbox_task_fs.go:92-103`）。
3. 其它生产/回退路径：
   - 旧 `NewAgentManager`（UseACP）：`manager.go:119-142` primary=NewACPAgent，`primaryAdapter.NewSession(ctx, cfg)` 直接接收含 SandboxFS 的 SessionConfig，保持可用。
   - claude provider：sdk-bridge 路径不消费 SessionConfig，且沙箱 gate（`core/sandbox_gate.go:14-24` + `agent/capability.go:81-90`）拒绝 sdk-bridge；print fallback 只透传字段无 ACP 回调；无回归。
   - 模型探测 `model_catalog.go:476-481` 仅非沙箱 `SessionConfig{Cwd}`；无影响。
   - 标题生成 `core/title.go:382-411` 的 `OpenParams{Agent,Cwd,Model}` 不带 Sandbox/SandboxFS/SandboxEnv（既有行为；计划 2.6 明确「沙箱任务跳过标题生成」，非本轮回归，见非阻塞 4）。
   - `SessionConfig` 既有字段 `Mode`/`MCP` 不在 `OpenParams`/`openACPSession`（`task_runner.go:1681` 设 Mode；`adapter.go:106,139-141`），属既有缺口非本次引入（见非阻塞 2）。

三、新测试有效性与旧代码必败论证
- 测试 `internal/agent/sessionadapter_sandbox_test.go:21-115`：
  - 真实走 `NewMultiAgentSessionManager([]string{agentName}, agentName, ManagerConfig{}, nil)`（:34），provider 注册 `sandbox-chain-test-agent` 直接包 `openACPSession`（:27-33），`SpawnCommand` 重入本测试二进制 `-test.run=^TestFakeACPHelperProcess$`（:30，真实子进程；helper 实现在 `acp_test.go:809-845`）。
  - 断言类型逐层 `*sessionBackedAdapter` → `*sessionAdapter` → `*ACPAgent`（:56-70），`acpAgent.sandboxFS == fs` 同一指针（:71-73）。
  - `ReadTextFile` 经注入 fake 返回 `via-sandbox-fs`、`readCalls==1`，磁盘诱饵 "from-disk" 未被读（:75-82）；`WriteTextFile` 调 fake 收到 "new\n"、`calls==1`、磁盘内容仍 "from-disk"（:83-92）。
  - 缺 SandboxFS 第二会话：`acpAgent2.sandboxFS==nil`（:106-108），读/写均返回含 `read_text_file`/`write_text_file` 的错误（fail-closed，:109-114）。
  - 旧代码必败：8b01274 的 `OpenParams` 无 SandboxFS/不透传，测试仅用既有 `SessionConfig.SandboxFS` 故可编译，但 `acpAgent.sandboxFS` 必为 nil → :72 `t.Fatalf`；不可能假通过。
  - 环境依赖/稳定性：真实子进程握手，无端口/固定名；`-v -count=3` 3/3 PASS（1.16s/0.11s/0.12s），`-count=10` 全 PASS（4.479s）；`internal/agent` 全量 `-count=1` PASS（14.241s）。包内无 `t.Parallel()`，全局 provider 表使用唯一名；未清理注册项（非阻塞 3）。
- 语义回归：`git diff 52e0c92 dc222db -- internal/agent/acp.go` 仅 `ReadTextFile` 一个 hunk（`acp.go:2402-2440`）；`WriteTextFile`（:2452-2493）、`CheckRead`/`ReadFile`（`internal/sandbox/fs_read.go:19-56,102-134`）、`RequestPermission` 未改；非沙箱分支未改；`ReadRoots` 生产配置（`sandbox_prod_wiring.go:577-603` 的 :595-600、`sandbox_task_fs.go:348-350`）未改。

四、范围/红线/格式
- 命令与原始摘录：
```
$ git show --numstat --format="" dc222db
1	1	internal/agent/claude/factory.go
1	1	internal/agent/provider.go
2	0	internal/agent/session.go
1	1	internal/agent/sessionadapter.go
115	0	internal/agent/sessionadapter_sandbox_test.go
$ git show --numstat --format="" 7581cd0
3	2	docs/notes/sandbox-mvp-progress.md
136	0	docs/notes/sandbox-mvp-supervision.md
$ git status --short
?? .tmp-g3c-optin-run/
$ git rev-parse @{u}
fatal: no upstream configured for branch 'sandbox-mvp/mvp'
$ git branch -r --contains dc222db; git branch -r --contains 7581cd0
(empty)
$ git ls-files | grep -c 'tmp-g3c'
0
$ ls -ld .mvp-probe; ls -la web/dist
ls: cannot access '.mvp-probe': No such file or directory
ls: cannot access 'web/dist': No such file or directory
$ git show --check dc222db; echo dc_check_exit=$?
...
dc_check_exit=0
$ git show --check 7581cd0; echo docs_check_exit=$?
...
docs_check_exit=0
```
- 5 个改动 Go 文件逐个 `git show dc222db:<f> | tr -d '\r' | gofmt -d`：`GOFMT_OK` ×5。
- `git show --name-only dc222db | grep -E '^(config|config\.example|cmd/|web/|services/|internal/config/)'` 无匹配（exit 1）；`git diff --name-only 8b01274 dc222db -- internal/config config.example.yaml config.yaml cmd services web internal/api` 为空。无配置模板/服务/前端/命令入口改动。
- 测试后无残留 `agent.test/fs-helper` 进程（`tasklist | grep -iE ...` → `none`）。

五、独立复跑（cwd `/d/code/go/pieqi-v5`，未设 GOTMPDIR；`go env GOTMPDIR GOFLAGS` 为空；`go version go1.27.3 windows/amd64`）
```
$ go test ./internal/agent -count=1
ok  	pieqi/internal/agent	14.241s
AGENT_EXIT=0

$ go test ./internal/agent -run '^TestDefaultMultiAgentChain_SandboxFSEndToEnd$' -count=3 -v -timeout 120s
--- PASS: TestDefaultMultiAgentChain_SandboxFSEndToEnd (1.16s)
--- PASS: TestDefaultMultiAgentChain_SandboxFSEndToEnd (0.11s)
--- PASS: TestDefaultMultiAgentChain_SandboxFSEndToEnd (0.12s)
ok  	pieqi/internal/agent	4.402s
NEW_TEST_EXIT=0

$ go test ./internal/agent -run '^TestDefaultMultiAgentChain_SandboxFSEndToEnd$' -count=10 -timeout 120s
ok  	pieqi/internal/agent	4.479s
NEW_TEST_COUNT10_EXIT=0

$ go test ./internal/agent -run 'TestACP(ReadTextFile|WriteTextFile)|TestACPAgentNewSession_SandboxFSPropagated|TestACPAgent_ProcessSurvivesCallerCtxCancel' -count=1 -v
... TestACPWriteTextFile_RejectsFileSymlinkEscape SKIP (A required privilege is not held by the client，环境既有)
--- PASS: TestACPWriteTextFile_SandboxRoutesThroughFilesystemService (0.02s)
--- PASS: TestACPWriteTextFile_SandboxNilServiceFailsClosed (0.02s)
--- PASS: TestACPWriteTextFile_SandboxServiceRejectionPropagates (0.02s)
--- PASS: TestACPWriteTextFile_SandboxRestoresCRLFBeforeServiceWrite (0.02s)
--- PASS: TestACPWriteTextFile_SandboxPrivateConfigRootsFromEnv (0.03s)
--- PASS: TestACPAgentNewSession_SandboxFSPropagated (0.05s)
--- PASS: TestACPReadTextFile_SandboxRoutesThroughSandboxFS (0.02s)
--- PASS: TestACPReadTextFile_SandboxNilServiceFailsClosed (0.02s)
--- PASS: TestACPReadTextFile_SandboxServiceRejectionPropagates (0.01s)
--- PASS: TestACPReadTextFile_SandboxPathGuardRejectsOutsideBeforeService (0.01s)
--- PASS: TestACPAgent_ProcessSurvivesCallerCtxCancel (1.60s)
ok  	pieqi/internal/agent	5.041s
AGENT25_TESTS_EXIT=0

$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	15.828s
ok  	pieqi/internal/sandbox/pipe	2.592s
SANDBOX_EXIT=0

$ go test ./internal/core -run "TestACP|TestSandbox|TestTaskRunner_ACP|TestAgentPerm|TestSandboxFileSystemAdapter_" -count=1 -v
PASS_COUNT=128 FAIL_COUNT=0
--- PASS: TestSandboxFileSystemAdapter_ReadTextFileAndNilFailClosed (0.01s)
ok  	pieqi/internal/core	34.557s
CORE_TARGETED_EXIT=0

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	188.435s
CORE_FULL_EXIT=0

$ go vet ./internal/agent/... ./internal/sandbox/... ./internal/core/... ./internal/api/...
VET_EXIT=0   # 无输出
```
- `-race`：`which gcc/clang/cc` 均无；`go env CGO_ENABLED CC` → `0` / `gcc`，无法运行（沿用遗留验证项，非阻塞）。

六、非阻塞观察/风险（本次不阻断 2.5；新增项 1–4）
1. **TransportFactory 尚无生产注入（既有，非 dc222db 引入；3.2 前必须处置）**：`ManagerConfig.TransportFactory`（`manager.go:54-56`）由 `SetAvailableAgents`（`manager.go:342,347` → `sessionadapter.go:91` → `openACPSession` → `NewACPAgent`）传递；但 `cmd/pieqi/main.go:337-341` 构造 ManagerConfig 未设 TransportFactory，`grep -rn "TransportFactory:" --include="*.go" cmd internal | grep -v _test.go` 仅命中 `sessionadapter.go:91`（OpenParams 字面量），生产无 `NewSandboxFactory`/`SandboxPipeTransport` 接线；`ACPAgent.startInternal` 回退 `transport.LocalFactory`（`acp.go:585-588`）。因此当前生产默认链路下沙箱任务不会自动走沙箱 Named Pipe 传输。属 0.4/1.3 遗留的 seam 接线缺口，不在 F1（仅要求 SandboxFS）范围；建议列为 3.2 真机端到端前置必办项。
2. 同链路既有字段缺口（非安全关键）：`SessionConfig.Mode`（`task_runner.go:1681` 设置；`adapter.go:139-141`）与 `MCP`（`adapter.go:106`）未进 `OpenParams` 与 `openACPSession` 的 SessionConfig 字面量（`provider.go:403`），默认多 agent 链路会丢弃 Mode；当前 TaskRunner 未设 MCP（丢弃侧为 fail-closed）。既有问题，非 dc222db 引入，建议后续单列修复。
3. 新测试全局注册 `sandbox-chain-test-agent`（`sessionadapter_sandbox_test.go:27`）后未清理；包内无 `t.Parallel()`，唯一名且重复运行稳定，不构成阻塞，建议 defer 恢复/删除注册项（参考 `session_test.go:235-237`）。
4. 标题生成 `titleOpenParams`（`title.go:382-390`）只带 Agent/Cwd/Model，沙箱任务当前仍可能以非沙箱参数开标题会话；属既有行为，计划 2.6「沙箱任务跳过标题生成」应闭环，不构成本次回归。
5. 新测试用 `fakeSandboxFS`（非真实 `TaskFilesystem`）验证默认链路的 SandboxFS 透传；真实 TaskFilesystem 的 CheckRead/同句柄读仍由 sandbox/core 单测与 3.2 真机覆盖（沿用首审非阻塞项）。
6. 首审非阻塞风险仍存续（未由 dc222db 改变）：`.git` 读未拒、`readAllowed` 未筛 grant `Operation`、私有读根含 auth 副本属已接受边界、`ReadFile` 错误文案含 resolved 路径等；另 `WriteTextFile` 的 `restoreLineEndings` 仍会在调用 SandboxFS 前对已解析目标 `os.ReadFile` 探测行尾（既有行为，仅读取风格、不回传内容）。
7. `-race` 环境缺失；真机项归 3.2。

七、结论
- 裁决：**PASS**。F1 真实修复（默认 `NewMultiAgentSessionManager → sessionBackedAdapter → Open → openACPSession → 真实 ACPAgent` 收到 SandboxFS）；新集成测试有效、能钉住旧缺陷且连续复跑稳定；其余 2.5 语义/范围/红线/格式合规；独立复跑 agent/sandbox/core 定向+全量与 vet 全绿。
- 允许进入 **2.6**；上述非阻塞项与 3.2 真机门（含 TransportFactory 生产接线）继续挂账。

---

## 2.6 标题生成/doctor 独立审计（2026-12-19）

- 审计对象：仓库 `D:\code\go\pieqi-v5`，分支 `sandbox-mvp/mvp`，基线 `d247b62`，HEAD `cdd25f7575375620f9d28d89041e0327c310ae0a`
- 审计范围：`1158e40`（沙箱任务跳过标题生成）+ `c4593bc`（doctor 原生 token 断言与状态对账）+ `cdd25f7`（台账记录）
- 审计方式：全新上下文、只读审计；未改业务代码/测试、未运行 git 写操作、未启动/停止/访问 3000/3001、未改 `D:\pieqi` 配置、未运行真实 srt-win 写操作（未跑 opt-in gated test）

### 一、提交与工作区合规（独立命令 + 原始输出）

```
$ cd D:/code/go/pieqi-v5 && git branch --show-current && git rev-parse HEAD
sandbox-mvp/mvp
cdd25f7575375620f9d28d89041e0327c310ae0a

$ git rev-parse --abbrev-ref --symbolic-full-name @{u}
fatal: no upstream configured for branch 'sandbox-mvp/mvp'

$ git status --porcelain
?? .tmp-g3c-optin-run/

$ git log --oneline d247b62..HEAD
cdd25f7 docs(sandbox): 记录 2.6 实现提交待审计
c4593bc feat(sandbox): 2.6 doctor 原生 token 断言与状态对账
1158e40 feat(sandbox): 2.6 沙箱任务跳过标题生成

$ git ls-tree -r --name-only HEAD | grep -c 'tmp-g3c'   # 输出 0
TMP_TRACKED=0
$ git ls-tree -r --name-only HEAD | grep -c 'web/dist'  # 输出 0
WEBDIST_TRACKED=0

$ git diff --name-only d247b62..HEAD | grep -E "^(config|web/|services/)"
（无匹配，grep rc=1）
```

- `git show --numstat`：`1158e40` 2 文件（+=58/-=2：`internal/core/title.go` 14/1、`title_test.go` 44/1）；`c4593bc` 16 文件（+=1149/-=29，全部为 sandbox/core/cmd wiring/doctor/对应测试）；`cdd25f7` 1 文件（`docs/notes/sandbox-mvp-progress.md` 5/3）。
- 无无关文件、无 `.tmp-g3c-optin-run/` 入库、无 `config`/`web/`/`services/`/`build/` 改动；`cmd/pieqi/main.go` 仅增 `sandbox-token-probe` 分派（`main.go:59-63`），`sandbox_wiring.go` 仅增 `TokenProbeExe` 映射，属 2.6 计划要求的接线。
- 分支正确且无 upstream（未 push）；工作区在审计落盘前仅既有未跟踪目录 `?? .tmp-g3c-optin-run/`；`web/dist/index.html` 为已忽略临时占位（`!! web/dist/`，未入库、未动）。
- 本审计记录为追加写（追加前 `git status --porcelain docs/notes/sandbox-mvp-supervision.md` 为空），未 commit，属预期审计记录而非被审提交内容。

### 二、代码实读结论（file:line）

1) 沙箱任务跳过标题生成（`1158e40`）
- `internal/core/title.go:51-53` 新增 `errTitleSandboxSkipped`。
- `internal/core/title.go:274-277` `GenerateTitleAsync` 在 `titleInflight.claim` 之前检查 `t.IsSandbox()` 直接 return（不占 inflight、不启 goroutine/后端）。
- `internal/core/title.go:322-325` `generateTitle` 对沙箱任务 fail-closed 返回 `errTitleSandboxSkipped`；`internal/core/title.go:347-350` `titleBackends` 对沙箱任务返回 nil（agent 会话与 `claude -p` 兜底都不会被构造/启动）。
- `internal/core/title.go:581-598`（跳过判据在 `590` 行）`BackfillTitles` 跳过沙箱任务；普通任务未命中跳过。
- `internal/model/task.go:587-609,659-665`：`IsSandbox()` 只看 `SandboxMode`（空/off/旧任务为 false，`sandbox/on/true/1/enabled` 归一为 sandbox），不会误伤普通任务。
- 全仓标题入口检索：`internal/api/tasks.go:180`（创建调用 `GenerateTitleAsync`）、`internal/api/tasks.go:427`（手动 backfill）、`cmd/pieqi/main.go:848`（启动 backfill）；三处均收敛到上述跳过逻辑，无旁路入口。

2) 原生 token/Job 读取与 probe CLI（`c4593bc`）
- `internal/sandbox/token_facts.go:3-13`：`TokenFacts` 字段（`user_sid`/`restricted`/`restricted_sids`/`integrity_rid`/`elevated`/`elevation_type`/`in_job`）。
- `internal/sandbox/token_facts_other.go:9-11`：非 Windows 返回错误（fail-closed）。
- `internal/sandbox/token_facts_windows.go:22-55`：`InspectCurrentTokenFacts` 读当前进程 token：`GetTokenUser` SID、`IsRestricted`、`TokenRestrictedSids`（`58-104` 结构缓冲解析）、`TokenIntegrityLevel` 取末尾 RID（`106-126`）、`IsElevated`（`47`）、`TokenElevationType`（`128-145`，错误返回）、`IsProcessInJob`（`147-168`，原生 kernel32 调用；r1==0 返回错误）。
- `cmd/pieqi/token_probe_cli.go:42-68`：`sandbox-token-probe <write-root>` 只接受 1 个非空参数；先取原生 token facts，失败 exit=1；在 write-root 写常量 marker 并回读比对内容，写失败置 `write_error=write_root_failed`/`write_ok=false`（仍输出纯 JSON，exit=0 供 doctor 解析判定失败）；成功写 `write_ok=true` + 回读路径。
- `cmd/pieqi/main.go:59-63`：分派位于加载配置/env 之前（`main.go:69-90` 才是 `config.Load`）；不加载配置、不起服务。
- `cmd/pieqi/token_probe_cli.go:12-13` 常量与 `sandboxd/doctor/real.go:390-391` marker 文件名/内容逐字一致。

3) doctor `backend.available`（`sandboxd/doctor/real.go:388-655`）
- 常量/JSON 结构：`real.go:388-409`（字段名与 `internal/sandbox/token_facts.go` + CLI 输出一致；`mediumIntegrityRID=0x2000`）。
- `probeBackend`（`real.go:492-655`）逐项核对：
  - `499-527`：`srt-win status` 成功且 user exists；取 status 的 SID（`marker_user_sid` 优先，否则 `user.sid`）；若配置 `SandboxSID` 非空则必须与 status SID 相等（`status_sid_mismatch`）；`TokenProbeExe` 缺失返回 `token_probe_unavailable`（fail-closed）。
  - `529-551`：宿主负对照——同一 probe 在宿主执行，要求 exit=0、纯 JSON、facts 合法、宿主 `user_sid != expectedSID` 且 `restricted=false`，否则 `host_negative_control_failed`。
  - `553-571`：`acl grant --persistent --holder-pid ... --sandbox-user-sid ...`（stdin JSON read/write=`dirs.work`）；defer 中 `cleanupGrant`（revoke/restore/forget）后再次 `srt-win status`，要求 `dirs.work` 已从 `persistent_grants.roots` 消失，否则 cleanup 失败（`probe_cleanup_failed`，含 `status_root_still_present` 分支）。
  - `573-581`：grant 后 `srt-win status` 必须 `persistent_grants.state == "present"` 且 roots 含 `dirs.work`（`holder_grant_not_recorded`）。
  - `583-595`：将 probe exe copy 到工作目录内 staging（失败 `token_probe_stage_failed`），通过 `srt-win exec --quiet --allow-loopback --write-restricted-token --held-by <pid> --write-root <work> -- <staged> sandbox-token-probe <work>` 运行（`execArgs` 见 `real.go:344-354`）；exec 错误/非零退出分别失败。
  - `596-642`：解析纯 JSON；依次断言 `UserSID == expectedSID`（`token_user_sid_mismatch`）、`Restricted==true`（`token_not_restricted`）、`IntegrityRID==0x2000`（`token_integrity_not_medium`）、`!Elevated`（`token_elevated`）、`InJob==true`（`token_not_in_job`）、`WriteOK && WriteError==""`（`write_root_capability_failed`）、`hasWriteCapabilitySID`（`write_root_capability_missing`）、宿主回读 marker 文件内容等于 `TOKEN_PROBE_WRITE_OK`（`write_root_marker_mismatch`）。
  - `643-654`：PASS outcome 的 `Evidence` 与 6 个 sample（`token_identity`/`token_integrity`/`token_job`/`write_root_capability`/`holder_grant_status`/`host_negative_control`）与真机输出逐字一致。

4) TokenProbeExe 接线与 fail-closed
- `cmd/pieqi/sandbox_wiring.go:209-249`：`resolveSandboxDoctorWiringConfig` 新增 `defaultTokenProbeExe`；优先用传入值，空或 `sandbox.ValidateExecutable` 失败则回退 `helperExe`，仍不可用返回错误（fail-closed，错误不含路径原值）。
- `cmd/pieqi/sandbox_wiring.go:307` 传入 main 的 `execPath`（`cmd/pieqi/main.go:149-153` `os.Executable()` + abs）；`326` 映射到 `opts.DoctorTokenProbeExe`。
- `internal/core/sandbox_prod_wiring.go:296-345`：`resolveSandboxDoctorRealProbeConfig` 对 `DoctorTokenProbeExe` 空则回退 `DoctorFSHelperExe`，并 `ValidateExecutable` 校验（缺失/目录/不可用 fail-closed；错误不含路径原文）；`defaultSandboxDoctorProbes` 仅在配置成功后 `RealWindowsProbes`。
- `internal/core/sandbox_prod_wiring.go:116`、`internal/sandbox/acl_validation.go:60-76` 校验逻辑确认为 stat + 非目录 + 非空。

### 三、测试有效性核查

- `internal/core/title_test.go:404-445` `TestSandboxTask_SkipsTitleGeneration`：断言沙箱 `titleBackends` 数量 0、`generateTitle` 返回 `errTitleSandboxSkipped`、直接 `GenerateTitleAsync` 后标题为空、`BackfillTitles(false)==0`；混合普通任务 `BackfillTitles(true)==1` 并等待普通任务失败 WARN、两者标题均未变。能钉住 `titleBackends`/`generateTitle`/`BackfillTitles` 三处缺陷；但对 `GenerateTitleAsync` 自身早退的钉住偏弱（即使删掉该 early-return，若 goroutine 快速失败，断言仍可能通过；建议补 `Busy==false`/无沙箱 WARN 或调用计数断言，见非阻塞项 3）。
- `internal/sandbox/token_facts_windows_test.go:7-18`：验证原生读取成功且 SID/IntegrityRID/ElevationType 非零、Restricted 时 RestrictedSIDs 非空；非空断言而非精确值断言（精确 SID 断言由 doctor 集成/真机覆盖）。
- `cmd/pieqi/token_probe_cli_windows_test.go:13-53`：真机调用子命令写 marker 并回读验证，断言输出为纯 JSON、原生字段非零、marker 文件落盘内容正确；并覆盖无参数 rc=2、缺失目录 rc=0 且 `write_ok=false/write_error=write_root_failed`。
- `cmd/pieqi/sandbox_wiring_doctor_test.go:112-117,173-178,467-503`：验证 `DoctorTokenProbeExe` 用 `execPath`、空值回退 helper、缺失/目录 fail-closed；`internal/core/sandbox_doctor_wiring_test.go:22-52,105-116` 验证映射与 fail-closed（含 missing tokenprobe file/dir）且失败无副作用（不建 sandbox 目录、错误不泄漏路径）。
- `sandboxd/doctor/real_token_test.go:158-212` 通过用例验证：真实调用序列中 host 探针、status 至少 3 次（grant 前/grant 后/cleanup 后）、grant 参数 `--holder-pid 4242 --sandbox-user-sid <sid>`、exec 参数含 `sandbox-token-probe`/`--held-by 4242`/`--write-root`、forget 清理，且 fake runner 仅 grant 后才让 status 报 root（因此 pass 真正钉住 grant→status 对账顺序与 cleanup 后根消失）；`:214-388` 22 个失败子用例覆盖 SID 不符/非 restricted/非 Medium/提升/非 Job/write_ok=false/缺 capability SID/marker 缺失或错误/非 JSON/exec 非零/exec 错误/缺 probe 配置/staging 失败/status SID 不符/grant 未记录/宿主负对照失败（SID 相同/restricted/错误/非 JSON）/cleanup forget 失败/cleanup 后根仍在，均断言失败原因与清理。未见空断言或形式通过；但 `backend_unavailable`（初始 status 失败）、`status_reconcile_failed`、`acl_grant_failed`、`status_reconcile_error` 未见对应单测（见非阻塞项 1）。
- `sandboxd/doctor/real_m5_4_test.go:79-107,661-710` 的 fake runner/stub 只补足测试夹具，未放宽生产断言；`real_windows_test.go:25-192` gated 真机测试明确要求 `PIEQI_M5_4_TOKEN_PROBE_EXE`，且测试后只读校验 `persistent_grants=none/profile_grant=none` 与临时根清理。

### 四、真机证据核对

读取 `D:/pieqi/data/.mvp-probe/t3/real_doctor_out2.txt`（493 行）：
- `--- PASS: TestRealWindowsProbes_Gated (14.44s)`，`ok github.com/chenys101/pieqi/sandboxd/doctor 16.566s`；report_id `doctor-7255bdf3d9686f38cf85dc3b6e6d853a`，`checked_at 2026-12-19T07:23:26.3613901+08:00`，`health: healthy`，`duration_ms: 14190`，`summary: total=10 passed=10 failed=0 skipped=0 required_total=10 required_failed=0`。
- `backend.available` `status=pass`，`evidence` 为 `"native sandbox token verified (sandbox SID/restricted/medium/non-elevated/job/write-root), holder grant reconciled with srt-win status, host negative control passed"`，6 samples 全 `ok=true`：`token_identity`（matched restricted=true）、`token_integrity`（medium elevated=false）、`token_job`（in_job=true）、`write_root_capability`（write_ok=true capability_sid=present marker=true）、`holder_grant_status`（present root=recorded）、`host_negative_control`（sid_diff=true restricted=false）。
- 上述 evidence 与 6 样本的 `name/expected/observed` 与当前 HEAD `sandboxd/doctor/real.go:645-653` 逐字一致；测试尾部还有 `post-run status: persistent_grants=none profile_grant=none`、`probe subdirs cleaned inside D:\pieqi\data\.mvp-probe\t3\.tmp-m5-4-real`、`cleaned temp root ...`。
- 真机主机侧 `pieqi-probe.exe`（`D:/pieqi/data/.mvp-probe/t3/pieqi-probe.exe`，mtime 12-19 07:23）与真实测试时间段一致；未由本轮审计复跑真实 srt-win 写操作（按只读审计约束）。

### 五、独立复跑（命令 + exit + 原始输出摘录）

```
$ cd D:/code/go/pieqi-v5 && go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.673s
ok  	pieqi/internal/sandbox/pipe	2.865s
EXIT=0

$ cd D:/code/go/pieqi-v5 && go test ./internal/core -run 'TestSandboxTask_SkipsTitleGeneration|TestTitle|TestGenerateTitle|TestBackfill|TestSandboxWiring' -count=1 -v
...
--- PASS: TestSandboxTask_SkipsTitleGeneration (0.07s)
PASS
ok  	pieqi/internal/core	6.335s
EXIT=0

$ cd D:/code/go/pieqi-v5 && go test ./cmd/pieqi -run 'TokenProbe|TestSandboxWiring|TestAssembleSandboxRuntimeForServer' -count=1 -v
...
--- PASS: TestSandboxWiring_DoctorTokenProbeExecPathAndFailClosed (0.01s)
...
--- PASS: TestSandboxTokenProbeCLI_NativeFactsAndWriteRoot (0.01s)
PASS
ok  	pieqi/cmd/pieqi	3.158s
EXIT=0

$ cd D:/code/go/pieqi-v5/sandboxd && go test ./... -count=1
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	4.624s
ok  	github.com/chenys101/pieqi/sandboxd/config	4.360s
ok  	github.com/chenys101/pieqi/sandboxd/contract	2.209s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	3.618s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.689s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	4.802s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	5.519s
ok  	github.com/chenys101/pieqi/sandboxd/drill	3.741s
ok  	github.com/chenys101/pieqi/sandboxd/installer	9.699s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	4.781s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
EXIT=0

$ cd D:/code/go/pieqi-v5 && go vet ./internal/sandbox/... ./internal/core/... ./cmd/pieqi/...
VET1_EXIT=0   # 无输出
$ cd D:/code/go/pieqi-v5/sandboxd && go vet ./...
VET2_EXIT=0   # 无输出

# 补充定向（证明新增测试真实执行）
$ cd D:/code/go/pieqi-v5/sandboxd && go test ./doctor -run 'TestDoctorBackend' -count=1 -v
--- PASS: TestDoctorBackend_TokenAssertionsPass (0.03s)
--- PASS: TestDoctorBackend_TokenAssertionFailures (0.36s)   # 22 个子用例全部 PASS
PASS
ok  	github.com/chenys101/pieqi/sandboxd/doctor	2.431s
PIPE_EXIT=0

$ cd D:/code/go/pieqi-v5 && go test ./internal/sandbox -run 'TestInspectCurrentTokenFacts_NativeFields' -count=1 -v
--- PASS: TestInspectCurrentTokenFacts_NativeFields (0.00s)
ok  	pieqi/internal/sandbox	0.344s
EXIT=0
$ cd D:/code/go/pieqi-v5 && go test ./cmd/pieqi -run 'TestSandboxTokenProbeCLI_NativeFactsAndWriteRoot' -count=1 -v
--- PASS: TestSandboxTokenProbeCLI_NativeFactsAndWriteRoot (0.02s)
ok  	pieqi/cmd/pieqi	0.480s
EXIT2=0
```

### 六、非阻塞观察（不阻断 2.6）

1. `sandboxd/doctor/real_token_test.go` 的 22 个失败用例未覆盖 `probeBackend` 少数直路错误分支：初始 `statusInfo` 失败（`backend_unavailable`）、grant 后 status 失败（`status_reconcile_failed`）、`acl grant` 失败（`acl_grant_failed`）、cleanup 后 status 失败（`status_reconcile_error`）；提交信息「全部失败分支」略强于实际。核心断言与主要失败路径均已有用例，非阻断。
2. `sandboxd/doctor/real.go:447-459` `hasWriteCapabilitySID` 只排除 sandbox SID/everyone/restricted，任何其它 restricted SID（如登录 SID `S-1-5-5-*`）都会使该样本通过；它只是辅助样本，真实 write-root 能力由 `write_ok=true` + 宿主读回 marker 内容直接证明，故不构成放行漏洞。可后续收紧为 capability SID 形态校验或调整样本文案。
3. `internal/core/title_test.go:420-427` 对 `GenerateTitleAsync` 沙箱早退的钉住可加强：当前主要靠 `titleBackends`/`generateTitle` 断言与 `BackfillTitles` 计数；若仅删 `GenerateTitleAsync` 早退，快速失败的 goroutine 可能让现有断言仍过（但后端仍不会启动，因 `generateTitle`/`titleBackends` 已守卫）。建议补 `titleInflight.Busy(sb.ID)==false`/沙箱不产生 WARN/后端调用计数断言。
4. `internal/sandbox/token_facts_windows.go:47` 使用 `tok.IsElevated()`；核查 `golang.org/x/sys v0.41.0` 源码 `security_windows.go:757-764` 该函数在 `GetTokenInformation(TokenElevation)` 出错时返回 false。虽同函数随后 `tokenElevationType` 会显式返回错误、实际路径有真机通过证据，仍建议后续改为显式带错误读取 TokenElevation，避免该单项在极端 API 失败下 fail-open。另医生侧未断言 `ElevationType`，只断言 `elevated=false`，与计划「Elevation=0」一致。
5. 时间线说明：真机输出记录时间 `07:23:12–07:23:26` 早于提交 `c4593bc` 的 author/commit 时间 `07:23:44`（工作区先测后提交的常见顺序）；输出字段/样本与当前 HEAD 代码逐字一致，未发现代码漂移。
6. `internal/sandbox/token_facts_windows_test.go:7-18` 为非空/非零断言而非精确 TokenUser SID 比对（精确比对由 doctor/真机链路覆盖）；属测试强度建议。

### 七、结论

- 裁决：**PASS（2026-12-19）**。
- 理由：2.6 三个入口的沙箱标题跳过真实落地且不误伤普通任务；原生 token/Job/probe CLI、doctor 的 SID/restricted/Medium/non-elevated/Job/write-root/marker/holder grant 与 `srt-win status` 对账、cleanup 后根消失校验、宿主负对照均已在代码中实现；TokenProbeExe 接线（execPath→helper 回退、缺失/非法 fail-closed）完整；单测定向与全量 sandbox/sandboxd、cmd/core 定向、`go vet` 独立复跑全绿；真机 doctor 输出 10/10 healthy 且与当前代码一致。
- 允许进入 2.7/Phase 2 门禁审计；上述非阻断观察项建议在后续任务或 3.x 真机门顺带处理（不要求为 2.6 返工）。


---

## Phase 2 门禁独立审计（2026-12-19）

- 审计对象：仓库 `D:\code\go\pieqi-v5`，分支 `sandbox-mvp/mvp`，本轮基线 `d247b62`，HEAD `ac69196`
- 审计范围：Phase 2 任务 2.1–2.6 台账/提交/证据一致性、G0–G7 门禁复核、sandboxd 与 `go vet`、2.6 真机证据核对，以及 Phase 3 前挂账清单
- 审计方式：全新上下文、只读审计；未修改业务代码/测试、未运行 git 写操作、未 push、未启动/停止/访问 3000/3001、未改 `D:\pieqi` 配置、未运行真实 srt-win 写操作、未删除文件；仅向本文件追加本次记录（未 commit）

### 一、提交与工作区合规（独立命令 + 原始输出摘录）

```
$ cd D:/code/go/pieqi-v5 && git branch --show-current && git rev-parse HEAD
sandbox-mvp/mvp
ac69196b0f471282c0c5e13d3bedcf2ac3d41454

$ git log --oneline d247b62..HEAD
ac69196 docs(sandbox): 记录 2.6 审计 PASS（1158e40+c4593bc）
cdd25f7 docs(sandbox): 记录 2.6 实现提交待审计
c4593bc feat(sandbox): 2.6 doctor 原生 token 断言与状态对账
1158e40 feat(sandbox): 2.6 沙箱任务跳过标题生成

$ git log --stat --format="%h %s" d247b62..HEAD
ac69196 ... docs/notes/sandbox-mvp-progress.md | 6 +- ; docs/notes/sandbox-mvp-supervision.md | 168 +++++
cdd25f7 ... docs/notes/sandbox-mvp-progress.md | 8 +++++---
c4593bc ... 16 files changed, 1149 insertions(+), 29 deletions(-)
1158e40 ... 2 files changed, 58 insertions(+), 2 deletions(-)

$ git diff --name-only d247b62..HEAD
cmd/pieqi/main.go
cmd/pieqi/sandbox_wiring.go
cmd/pieqi/sandbox_wiring_doctor_test.go
cmd/pieqi/token_probe_cli.go
cmd/pieqi/token_probe_cli_windows_test.go
docs/notes/sandbox-mvp-progress.md
docs/notes/sandbox-mvp-supervision.md
internal/core/sandbox_doctor_wiring_test.go
internal/core/sandbox_prod_wiring.go
internal/core/title.go
internal/core/title_test.go
internal/sandbox/token_facts.go
internal/sandbox/token_facts_other.go
internal/sandbox/token_facts_windows.go
internal/sandbox/token_facts_windows_test.go
sandboxd/doctor/real.go
sandboxd/doctor/real_m5_4_test.go
sandboxd/doctor/real_test.go
sandboxd/doctor/real_token_test.go
sandboxd/doctor/real_windows_test.go

$ git diff --name-only 9934fcb..HEAD | grep -E '^(config|config\.example|web/|services/|build/|scripts/)'
（无匹配，rc=1）

$ git status --porcelain
?? .tmp-g3c-optin-run/

$ git status --porcelain --ignored=matching web/dist
!! web/dist/

$ git check-ignore -v web/dist/index.html
.gitignore:5:web/dist/	web/dist/index.html

$ git ls-tree -r --name-only HEAD | grep -c 'tmp-g3c'   # 0
$ git ls-tree -r --name-only HEAD | grep -c 'web/dist'  # 0

$ git rev-parse --abbrev-ref --symbolic-full-name @{u}
fatal: no upstream configured for branch 'sandbox-mvp/mvp'

$ for c in 1158e40 c4593bc cdd25f7 ac69196; do git show --check --oneline $c >/dev/null && echo "$c check OK"; done
1158e40 check OK
c4593bc check OK
cdd25f7 check OK
ac69196 check OK
git diff --stat 为空
```

- 本轮 4 个提交范围干净：`1158e40` 仅 `internal/core/title.go` + `title_test.go`；`c4593bc` 全部为 `cmd/pieqi`/`internal/core`/`internal/sandbox`/`sandboxd/doctor` 的 2.6 接线、token probe/断言及测试；`cdd25f7`/`ac69196` 仅台账与 supervision 文档。
- 无 push/service/配置/前端改动；无无关文件入库；既有未跟踪 `.tmp-g3c-optin-run/` 未入库（`ls-tree` 计数 0）；临时 `web/dist/index.html` 被 `.gitignore:5` 忽略、未跟踪未入库。
- 工作区无未提交的已跟踪业务改动（`git status --porcelain` 仅既有 `?? .tmp-g3c-optin-run/`）。

### 二、Phase 2 任务台账与实际 git 历史一致性

- 台账 2.1–2.6 状态均为 PASS；所列提交均在仓库历史且位于 `9934fcb..HEAD` 区间内（逐个 `git cat-file -e`/`git log` 核对通过）：
  - 2.1 写根/deny overlay/占位：`673c491` + `a2df109`
  - 2.2 布局规则：`673c491` + `a2df109`
  - 2.3 同仓单会话锁：`9b4bd91` + `f122b33` + `681b9be` + `46f1948` + `ec12840` + `52222c2`
  - 2.4 生命周期与取消：`138e0cf` + `741166c` + `5ae4845`
  - 2.5 ACP 回调沙箱化：`8b01274` + `dc222db`
  - 2.6 标题生成/doctor：`1158e40` + `c4593bc`（台账记录提交 `cdd25f7` + `ac69196`）
- 未发现漏审任务、未审提交或遗留半成品；`ac69196` 仅追加 2.6 审计记录并更新进度台账。
- 文档同步观察（非阻塞）：进度台账门禁表 G4 文案仍写「PARTIAL（2.5 单测待审）」，2.5 已 PASS，建议协调者在落盘本次门禁结果时同步更新该措辞（本次审计仅允许追加 supervision，未改 progress.md）。

### 三、G0 非沙箱零回归与 cmd/pieqi 既有 staging 失败核实

```
$ cd D:/code/go/pieqi-v5 && go test ./internal/agent/... ./internal/sandbox/... ./internal/core/... ./internal/api/... ./internal/config/... -count=1
ok  	pieqi/internal/agent	19.253s
ok  	pieqi/internal/agent/claude	4.296s
ok  	pieqi/internal/agent/claude/bridge	2.641s
ok  	pieqi/internal/agent/transport	1.236s
ok  	pieqi/internal/sandbox	24.604s
ok  	pieqi/internal/sandbox/pipe	2.969s
ok  	pieqi/internal/core	187.303s
ok  	pieqi/internal/api	40.429s
ok  	pieqi/internal/config	3.510s
G0_EXIT=0
```

- 以上 G0 命令全部 PASS，exit=0；关键单测（0.1 清理顺序、2.1–2.5 写根/overlay/锁/生命周期/ACP 回调、2.6 标题跳过与 doctor token 等）均包含在全量包内通过。
- `cmd/pieqi` 全量独立复跑与既有日志 `/d/pieqi/data/.mvp-probe/t3/phase2_full.log` 完全一致：

```
$ cd D:/code/go/pieqi-v5 && go test ./cmd/pieqi -count=1
--- FAIL: TestResolveStagingDir_DerivesFromConfigLocation (0.01s)
    staging_test.go:45: resolveStagingDir()="", want "...\build"
--- FAIL: TestResolveStagingDir_IndependentOfExecPath (0.01s)
    staging_test.go:65: resolveStagingDir()="", want "...\build"（与 execPath 无关）
--- FAIL: TestResolveStagingDir_RelativeConfigPathIsAbsolutized (0.01s)
    staging_test.go:131: resolveStagingDir()="", want 绝对路径
--- FAIL: TestStagingDirSource (0.01s)
    staging_test.go:142: stagingDirSource()="convention:dataRoot/bin", want "convention:dir(config.yaml)/build"
--- FAIL: TestResolveStagingDir_RelativePathDoesNotLandInCwd (0.00s)
    staging_test.go:249: resolveStagingDir(绝对)="", want "...\build"
FAIL
FAIL	pieqi/cmd/pieqi	77.634s
CMDPIEQI_EXIT=1
```

- 独立核实失败根因与 Phase 2/2.6 无关（既有基线失败）：
  - `git diff d247b62..HEAD -- cmd/pieqi/staging_test.go` 为空；`git diff --stat 9934fcb..HEAD -- cmd/pieqi/staging_test.go` 为空（该测试自基线起未改）。
  - `cmd/pieqi/main.go` 在本轮范围仅新增 5 行 `sandbox-token-probe` 子命令分派（`main.go:59-63`）；staging 函数未改：`cmd/pieqi/main.go:1082 func resolveStagingDir(dataRoot string) string`（返回 `<dataRoot>/bin`）、`cmd/pieqi/main.go:1093 func stagingDirSource(dataRoot string) string`（返回 `convention:dataRoot/bin`）。
  - 而 `cmd/pieqi/staging_test.go:43,64,129,142,241,247` 仍按旧约定 `resolveStagingDir(configPath)` / `dir(config.yaml)/build` 断言。
  - 历史追溯：`git log -1` 显示 `staging_test.go` 最后修改于 `c533fbe`（2026-10-21，`fix(selfrestart)`）；签名改为 `resolveStagingDir(dataRoot string)` 来自 `e4f03cf`（2026-10-22，`git blame -L 1082,1097 cmd/pieqi/main.go` 均指向 `e4f03cf`）；`git merge-base --is-ancestor c533fbe 9934fcb` 与 `e4f03cf 9934fcb` 均成立（均早于 Phase 2 基线 `9934fcb`）。
  - 结论：该 5 项失败属于**既有基线失败**，非 Phase 2/2.6 引入或影响；不构成 REJECT 项，建议作为独立仓库清理事项（如 3.4）另行修复，不得记入 Phase 2 回归。
- `cmd/pieqi` 其余测试均 PASS（本次输出仅列出上述 5 项失败，无其他 FAIL）。

### 四、sandboxd 全量与 go vet

```
$ cd D:/code/go/pieqi-v5/sandboxd && go test ./... -count=1
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	8.258s
ok  	github.com/chenys101/pieqi/sandboxd/config	9.840s
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.958s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	2.344s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.016s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	8.698s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	12.272s
ok  	github.com/chenys101/pieqi/sandboxd/drill	7.147s
ok  	github.com/chenys101/pieqi/sandboxd/installer	18.701s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	9.960s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
SANDBOXD_EXIT=0

$ cd D:/code/go/pieqi-v5 && go vet ./internal/agent/... ./internal/sandbox/... ./internal/core/... ./internal/api/... ./internal/config/... ./cmd/pieqi/...
VET_MAIN_EXIT=0   # 无输出
$ cd D:/code/go/pieqi-v5/sandboxd && go vet ./...
VET_SANDBOXD_EXIT=0   # 无输出
```

### 五、门禁 G0–G7 复核

- **G0 非沙箱零回归**：**PASS**（本次 HEAD 独立复跑 G0 集合 exit=0；core 187.303s、agent 19.253s、api 40.429s 等全绿）。`cmd/pieqi` 5 项 staging 失败经核实为既有基线失败（见第三节），不影响 G0 结论。
- **G1 Transport 契约**：**PASS**（`internal/agent/transport` 1.236s、`internal/agent` 19.253s 全绿，含 local/bounded Close/并发幂等/非 HalfCloser/Start 失败释放等；0.2/0.3/0.4/1.3 已 PASS，真实 Kill 树探针为前述真机证据；2.1–2.6 范围未改 `internal/agent`）。
- **G2 沙箱管道**：**PASS**（`internal/sandbox/pipe` 2.969s、`internal/sandbox` 24.604s 全绿；1.1–1.3 真实 DACL/echo/Kill/身份链探针已 PASS；2.6 未改 `internal/sandbox/pipe`）。
- **G3 ACP 全流程**：**PARTIAL / blocked-to-3.2**（真实 srt-win echo/Kill 已过；真实 CodeBuddy initialize/session/new/prompt、request_permission/fs 回调闭环、大输出背压待 3.2 真机端到端；与台账/监督文档一致，未发现未记录阻塞或与 Phase 2 完成冲突）。
- **G4 安全边界**：**PARTIAL**（Phase 2 单测门已过：2.1–2.6 相关写根/deny overlay/CheckRead/SecretDeny/同仓锁/ACP 回调/doctor 原生 token 断言均在 G0 复跑通过；真机越界写/外连/权限请求闭环留 3.2；继承挂账：`.git` 读未拒、`readAllowed` 未筛 grant `Operation`、生产 `TransportFactory` 未接线）。
- **G5 生命周期**：**PARTIAL**（2.4 单测门 PASS：终态回 idle/取消 settle/0.1 销毁顺序/幂等/TTL/重启孤儿 fail-closed/Attempt+1 销毁同步；实测 core 全量 187.303s 通过；真机多轮/TTL/孤儿/取消 settle 留 3.2）。
- **G6 布局**：**PARTIAL**（2.1/2.2 单测门 PASS：项目根/worktree/需求强制 worktree/元任务不误拦/Attempt+1/API worktree=true；真机两布局端到端留 3.2）。
- **G7 清理**：**pending（按计划留 3.2）**（每个真机门后核对清理/持久 grant 不残留；当前无未记录阻塞或与 Phase 2 完成冲突）。
- Phase 2 单测门与真机门区分：**单测门（G0/G1/G2 及 G4/G5/G6/G7 的 Phase 2 单测覆盖）已过**；**真机门 G3/G4/G5/G6/G7 仍为 PARTIAL/pending，按冻结计划挂账 3.2**，不得据此提前标 PASS。

### 六、2.6 真机证据核对

- `/d/pieqi/data/.mvp-probe/t3/real_doctor_out2.txt` 仍存在（18215 字节，mtime 2026-12-19 07:23），内容与当前 HEAD 代码一致：
  - 原始摘录：`--- PASS: TestRealWindowsProbes_Gated (14.44s)`、`ok github.com/chenys101/pieqi/sandboxd/doctor 16.566s`；report_id `doctor-7255bdf3d9686f38cf85dc3b6e6d853a`，`checked_at 2026-12-19T07:23:26.3613901+08:00`，`duration_ms 14190`，`health: healthy`，`summary: total=10 passed=10 failed=0 skipped=0 required_total=10 required_failed=0`（`grep -c '"status": "pass"'`=10，fail=0）。
  - `backend.available` `status=pass`，evidence 与 6 个样本（`token_identity`、`token_integrity`、`token_job`、`write_root_capability`、`holder_grant_status`、`host_negative_control`）的 name/expected/observed/ok 与 `sandboxd/doctor/real.go:644-655` 当前代码逐字一致。
  - 末尾清理证据：`post-run status: persistent_grants=none profile_grant=none`、`probe subdirs cleaned inside D:\pieqi\data\.mvp-probe\t3\.tmp-m5-4-real`、`cleaned temp root ...`。
- 按只读约束本次未重新运行真实 srt-win 写操作/opt-in 真机探针；证据文件存在且与代码一致。

### 七、挂账到 Phase 3 的门禁与前置待办

1. **3.2 前必办（前置，非 Phase 2 门禁阻断）**：生产 `TransportFactory` 接线缺失仍成立——`grep -rn "TransportFactory" --include="*.go" cmd internal | grep -v _test.go` 显示 `cmd/pieqi`/生产装配无 `TransportFactory:` 赋值，仅 `internal/agent/sessionadapter.go:91` 在 `OpenParams` 传递；`internal/sandbox/pipe/transport.go:45 NewSandboxFactory` 及 `SandboxPipeTransport` 在生产代码中无引用（仅定义/测试）。3.2 真机端到端前必须把沙箱传输工厂接入 `ManagerConfig`/生产启动装配，并复验沙箱任务确实走 Named Pipe 而非回退 `LocalFactory`。
2. **3.2 真机强制门**：G3 真实 CodeBuddy `initialize/session/new/prompt` + `request_permission`/fs 回调 + 大输出背压；1.4 真实 CodeBuddy 认证/完整预置；G4 真实两布局写越界/git 工作流/共享根首次持久 grant 与清理不 `forget`/SecretDeny/外连与权限请求闭环；G5 真机多轮复用/TTL/重启孤儿/取消 settle/无残留；G6 项目根与 worktree 两布局/API `worktree=true` 端到端；G7 每个真机门后清理核对。
3. **3.1**：`-race` 仍因本机无 gcc / `CGO_ENABLED=0` 无法运行（沿用既有环境限制记录），列为 3.1 遗留/环境前置；Transport 契约与关键单测继续全量复跑。
4. **3.3/3.4 遗留**：2.1–2.6 各轮监督记录中的非阻塞观察项继续挂账（如 `.git` 读未拒、`readAllowed` 未筛 grant Operation、Mode/MCP 未进 OpenParams、测试全局 provider 名未清理、标题早退断言偏弱、doctor 直路错误分支覆盖不全、`hasWriteCapabilitySID` 偏宽、`tok.IsElevated` 错误返回 false、`-race` 环境缺失等）。
5. **独立仓库清理建议（非 Phase 2 回归）**：`cmd/pieqi/staging_test.go` 5 项失败为基线既有（`staging_test.go` 旧 `configPath` 约定与 `main.go:1082` `dataRoot` 实现不一致，两者均早于 `9934fcb`），建议在 3.4/后续单独修复并复跑 `go test ./cmd/pieqi`，不要归因于 Phase 2 或作为本轮 REJECT 依据。
6. **台账同步**：协调者落盘本次裁决时更新进度台账门禁表 G4 的陈旧措辞并把 Phase 2 门禁审计记为 PASS（本次审计只追加本文件，未改 `sandbox-mvp-progress.md`）。

### 八、裁决

- **裁决：PASS（2026-12-19）**。Phase 2 任务 2.1–2.6 全部单项 PASS 且台账/提交/证据一致；本轮 `d247b62..ac69196` 提交范围干净、无无关文件/配置/前端/服务改动、无未提交业务改动；G0 独立复跑 exit=0，sandboxd 全量与两模块 `go vet` 全绿；`cmd/pieqi` 5 项 staging 失败已独立核实为既有基线失败，与 Phase 2/2.6 无关；2.6 真机 doctor 证据存在且与代码逐字一致。
- **允许进入 Phase 3**，但 G3/G4/G5/G6/G7 真机门仍为 PARTIAL/pending，必须按第七节挂账在 3.2/3.3 关闭；其中生产 `TransportFactory` 接线为 3.2 真机端到端前置必办项。本次针对 Phase 2 无必须修复（REJECT）项，无 BLOCKED 项。


---

## 3.1 单测/race/契约 独立 Supervisor 审计（2026-12-19）

- 审计对象：仓库 `D:/code/go/pieqi-v5`，分支 `sandbox-mvp/mvp`，HEAD `b923ab5`；基线 `4563e87`；提交范围 `561f7e7`（测试）+ `b923ab5`（台账）。
- 审计模式：全新上下文、只读审计；未修改业务代码/测试、未运行 git 写操作、未启动/停止/访问 3000/3001、未改 `D:/pieqi` 配置、未运行真实 srt-win 写操作、未删除文件。仅用 Python 追加本段记录。

### 一、提交范围与分支核验

```text
$ cd D:/code/go/pieqi-v5 && git branch --show-current && git status --short && git log --oneline -5
sandbox-mvp/mvp
?? .tmp-g3c-optin-run/
b923ab5 docs(sandbox): 记录 3.1 实现提交待审计
561f7e7 test(sandbox): 3.1 补齐 transport 并发契约并同步 staging 测试
4563e87 docs(sandbox): 记录 Phase 2 门禁审计 PASS
ac69196 docs(sandbox): 记录 2.6 审计 PASS（1158e40+c4593bc）
cdd25f7 docs(sandbox): 记录 2.6 实现提交待审计

$ git show --stat --numstat --format=fuller 561f7e7
73  97  cmd/pieqi/staging_test.go
44  0   internal/agent/transport/local_test.go
47  0   internal/sandbox/pipe/transport_test.go
3 files changed, 164 insertions(+), 97 deletions(-)

$ git show --stat --numstat --format=fuller b923ab5
4   2   docs/notes/sandbox-mvp-progress.md
1 file changed, 4 insertions(+), 2 deletions(-)

$ git diff --name-status 4563e87..HEAD
M cmd/pieqi/staging_test.go
M docs/notes/sandbox-mvp-progress.md
M internal/agent/transport/local_test.go
M internal/sandbox/pipe/transport_test.go

$ git diff --name-only 4563e87..HEAD | grep -vE '(_test\.go$|^docs/)'
（无输出，EXIT=0）
```

- 仅改测试与台账；`cmd/pieqi/main.go` 在 `4563e87..HEAD` 无改动（`git diff --stat 4563e87..HEAD -- cmd/pieqi/main.go` 无输出）。无业务代码、前端、配置、服务改动；无无关文件入库。
- 既有未跟踪目录 `.tmp-g3c-optin-run/` 仍为 `??`，`git ls-files | grep '\.tmp-g3c-optin-run'` 无输出，未入库。
- 分支与推送核验：`git for-each-ref --contains 561f7e7 --format='%(refname)' refs/heads refs/remotes` 仅输出 `refs/heads/sandbox-mvp/mvp`；`b923ab5` 同；`git branch -vv --list sandbox-mvp/mvp` 显示无 upstream；无远端引用包含这两提交。父链：`561f7e7^=4563e87`，`b923ab5^=561f7e7`。
- 工作树已跟踪文件无修改（`git diff HEAD --stat` 无输出；`git stash list` 无输出）。

### 二、新增测试有效性审查

- `internal/agent/transport/local_test.go:199-241` `TestLocalTransport_CloseKillWaitConcurrentIdempotent`：真实启动 helper 子进程（`startHelper`），4 组 × Close/Kill/Wait 共 12 goroutine 同时执行并 `wg.Wait()`；断言 4 次 Close 全 nil、4 次 Kill 全 nil、4 次 Wait 返回缓存一致（`waitErrs[i] != waitErrs[0]`）；随后重复调用 Close/Kill/Wait 再次断言 nil/缓存一致。不是假并发/串行空转：Kill 阻塞于 `Wait`、Close 关闭管道，`TestLocalTransport_KillConfirmsExitAndWaitIsCachedConcurrent` 另有 Kill 后 Wait 非 nil 断言（`local_test.go:153-187`）。对照实现：`internal/agent/transport/local.go:113-133` `closeOnce`、`:136-143` `waitOnce+waitDone`、`:146-156` `killOnce`；无死锁，测试 `-count=10` 10/10 PASS。
- `internal/sandbox/pipe/transport_test.go:444-489` `TestSandboxTransport_CloseKillWaitConcurrentIdempotent`：4 组 × Close/Kill/Wait 共 12 goroutine 并发；用 `fakeProcess` 原子计数验证 `KillTree` 只调 1 次（`killN.Load()!=1` 失败）、`proc.Wait` 只调 1 次（`waitN.Load()!=1` 失败）、4 次 Wait 均非 nil 且缓存错误文本一致；重复 Close/Kill/Wait 再次验证不重复杀树/不重入。对照实现：`internal/sandbox/pipe/transport.go:322-339` `closeOnce`、`:342-353` `killOnce`、`:356-368` `waitOnce+waitDone`；`Server.Close` 在 `internal/sandbox/pipe/server.go:170-182` 用 `mu`/`closed` 与 `ioMu` 串行且幂等。测试 `-count=10` 10/10 PASS。
- 3.1 原要求逐点覆盖：
  - transport Close/Kill/Wait 幂等并发：上述两新增单测（10/10 PASS）。
  - 阻塞读写取消：Local 阻塞 Read 取消 `local_test.go:124-151`；Agent 层阻塞 Write 有界 Close `internal/agent/acp_close_bounded_test.go:98-132`（`TestClose_BoundedWhenWriteBlocked` PASS）；Pipe 阻塞 Read/Write 取消 `transport_test.go:271-335`（均 PASS）。
  - PID 校验 fake 快照：`internal/sandbox/pipe/identity_test.go` 10 项（descendant/non-descendant/PID reuse/pre-broker/missing creation time/cycle/depth/invalid/fresh snapshot/identity reject+reconnect/root creation missing）全部 PASS。
  - 清理顺序四路径：`internal/core/sandbox_cleanup_order_test.go:257` CancelACPPath、`:299` CompletedPath、`:329` FailPath、`:356` ForceFailPath 及本组共 11 项全部 PASS。

### 三、`cmd/pieqi/staging_test.go` 对齐核验

- 实现与测试一致：`cmd/pieqi/main.go:1082-1087` `resolveStagingDir(dataRoot)` 返回 `usableStagingDir(filepath.Join(dataRoot, "bin"))`，空串返回 `""`；`main.go:1093-1098` `stagingDirSource` 返回 `"unresolved:empty data root"` / `"convention:dataRoot/bin"`。`cmd/pieqi/main.go` 自基线 `4563e87` 起未改。
- `cmd/pieqi/staging_test.go:19-31` fixture 改为 `<dataRoot>/bin`；`:34-230` 保留并对应覆盖：派生、与 execPath 无关、空/空白返回空、缺 bin 返回空且不代建、bin 为文件拒绝、相对 dataRoot 绝对化、source 字符串、usable 真目录/文件/符号链接、absolutizeConfigPath、相对 dataRoot 不落 cwd。未发现有效覆盖被删除或削弱；原 `build` 断言与现行实现冲突，属基线既有陈旧测试对齐，非本轮引入的功能变更。

### 四、独立复跑命令、exit 与原始输出摘录

```text
$ cd D:/code/go/pieqi-v5 && go test ./internal/agent/transport -count=1
ok      pieqi/internal/agent/transport        2.158s
EXIT=0

$ cd D:/code/go/pieqi-v5 && go test ./internal/agent -run 'TestClose|TestACPAgent_ProcessSurvivesCallerCtxCancel|TestManager.*Close|TestAgentManager_CloseWithReason' -count=1 -v
--- PASS: TestClose_BoundedWhenWriteBlocked (3.02s)
--- PASS: TestClose_ConcurrentIdempotent (0.01s)
--- PASS: TestClose_IdempotentAndDoneSignal (0.01s)
--- PASS: TestClose_CancelsPendingPermission (0.32s)
--- PASS: TestClose_GracefulStdinEOF (0.19s)
--- PASS: TestACPAgent_ProcessSurvivesCallerCtxCancel (1.52s)
--- PASS: TestClose_ReleasesToolInputs (0.02s)
--- PASS: TestClose_ClearsCallbacks (0.02s)
--- PASS: TestManagerClose_IdempotentAndSemRelease (0.00s)
--- PASS: TestManagerCloseAll (0.00s)
--- PASS: TestManagerReaper_ClosesIdleSession (0.00s)
--- PASS: TestAgentManager_CloseWithReason_ConcurrentWaitsForAdapterClose (0.06s)
--- PASS: TestClose_NonHalfCloserSkipsGracefulWait (0.01s)
--- PASS: TestManager_SandboxFailureFailsClosedNoFallback (0.02s)
PASS
ok      pieqi/internal/agent   8.311s
EXIT=0

$ cd D:/code/go/pieqi-v5 && go test ./internal/sandbox/pipe -run 'TestVerifyClient|TestIdentityVerifier|TestServer_Identity|TestSandboxTransport' -count=1 -v
--- PASS: TestVerifyClient_DescendantAccepted (0.00s)
--- PASS: TestVerifyClient_NonDescendantRejected (0.00s)
--- PASS: TestVerifyClient_PIDReuseRootCreationMismatchRejected (0.00s)
--- PASS: TestVerifyClient_PreBrokerCreationRejected (0.00s)
--- PASS: TestVerifyClient_MissingCreationTimeRejected (0.00s)
--- PASS: TestVerifyClient_CycleAndDepthRejected (0.00s)
--- PASS: TestVerifyClient_InvalidInputsRejected (0.00s)
--- PASS: TestIdentityVerifier_TakesFreshSnapshotAndPropagatesErrors (0.00s)
--- PASS: TestServer_IdentityRejectDisconnectsAndAcceptsNext (0.00s)
--- PASS: TestVerifyClient_RootCreationTimeMissingFailsClosed (0.00s)
--- PASS: TestSandboxTransport_WriteBeforeVerifyRejected (0.00s)
--- PASS: TestSandboxTransport_CloseInterruptsBlockedRead (0.02s)
--- PASS: TestSandboxTransport_CloseInterruptsBlockedWrite (0.00s)
--- PASS: TestSandboxTransport_KillIdempotentConfirmsTreeDeath (0.00s)
--- PASS: TestSandboxTransport_KillSkipsTreeWhenAlreadyExited (0.00s)
--- PASS: TestSandboxTransport_WaitCachedConcurrent (0.00s)
--- PASS: TestSandboxTransport_CloseWriteHalfClosesWithoutKill (0.00s)
--- PASS: TestSandboxTransport_CloseKillWaitConcurrentIdempotent (0.00s)
PASS
ok      pieqi/internal/sandbox/pipe     1.597s
EXIT=0

$ cd D:/code/go/pieqi-v5 && go test ./internal/core -run 'TestSandboxCleanupOrder' -count=1 -v
--- PASS: TestSandboxCleanupOrder_CancelACPPath (0.11s)
--- PASS: TestSandboxCleanupOrder_CompletedPath (0.24s)
--- PASS: TestSandboxCleanupOrder_FailPath (0.05s)
--- PASS: TestSandboxCleanupOrder_ForceFailPath (0.05s)
--- PASS: TestSandboxCleanupOrder_CloseBlocksUntilProcessExitThenCleanup (0.10s)
--- PASS: TestSandboxCleanupOrder_CloseErrorStillCleansUpOnce (0.05s)
--- PASS: TestSandboxCleanupOrder_NonSandboxDoesNotForceClose (0.22s)
--- PASS: TestSandboxCleanupOrder_WaitingInputDoesNotCloseOrCleanup (0.05s)
--- PASS: TestSandboxCleanupOrder_RunSandboxTaskCleanupIdempotentAndConcurrent (0.10s)
--- PASS: TestSandboxCleanupOrder_PrintCancelWaitsForProcessExit (0.11s)
--- PASS: TestSandboxCleanupOrder_ConcurrentCloseWaitsBeforeCleanup (0.11s)
PASS
ok      pieqi/internal/core    1.678s
EXIT=0
```

```text
$ cd D:/code/go/pieqi-v5 && go test ./cmd/pieqi -count=1
ok      pieqi/cmd/pieqi 78.097s
EXIT=0
# 环境核对：web/dist/index.html 存在（59 字节，2026-12-19 07:13，被 .gitignore:5 `web/dist/` 忽略）；未删除/未提交。

$ cd D:/code/go/pieqi-v5 && go vet ./internal/agent/transport ./internal/sandbox/pipe ./cmd/pieqi
（无输出）
VET_EXIT=0

$ cd D:/code/go/pieqi-v5 && go env CGO_ENABLED CC && which gcc || true
0
gcc
which: no gcc in (...)
# 注：go env CC 为默认值 gcc，但 PATH 无 gcc 可执行文件。

$ cd D:/code/go/pieqi-v5 && CGO_ENABLED=1 go test -race ./internal/agent/transport -run '^TestLocalTransport_CloseKillWaitConcurrentIdempotent$' -count=1
FAIL    pieqi/internal/agent/transport [build failed]
FAIL
RACE_EXIT=1
# runtime/cgo
cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%
```

补充独立复跑（不改变上述要求）：

```text
$ go test ./internal/sandbox/pipe -count=1
ok      pieqi/internal/sandbox/pipe     3.079s   EXIT=0
$ go test ./internal/agent -count=1
ok      pieqi/internal/agent    14.151s   EXIT=0
$ go test ./internal/agent/transport -run '^TestLocalTransport_CloseKillWaitConcurrentIdempotent$' -count=10 -v
10/10 PASS（耗时 0.04-0.05s/次，首条 0.56s）  EXIT=0
$ go test ./internal/sandbox/pipe -run '^TestSandboxTransport_CloseKillWaitConcurrentIdempotent$' -count=10 -v
10/10 PASS  EXIT=0
```

### 五、台账一致性核验

- `docs/notes/sandbox-mvp-progress.md:7`：Phase 3 3.1 已实现提交待审计，3.2–3.4 未开始；`:28` 3.1 行状态 `submitted（待审计）`、提交 `561f7e7`、证据描述与本次复跑一致（新增 4 路并发幂等单测、identity 10 项、cleanup-order 11 项、`cmd/pieqi` PASS、pipe/agent/transport/vet 全绿、`-race` 环境不可运行）；`:104` 2026-12-19 3.1 待审计记录与提交一致。
- 台账写 `go test ./cmd/pieqi -count=1` 77.44s，本次实测 78.097s（同一退出 0，常规耗时波动）；其余计数/测试项逐条核对吻合。未发现夸大或与证据不符之处。

### 六、观察项（非阻塞）

1. `-race` 因本机 `CGO_ENABLED=0` 且无 gcc 无法构建（`CGO_ENABLED=1` 原始报错见第四节），属可记录的环境遗留，沿台账挂 3.4/环境前置；不构成本轮 REJECT。
2. 两个新增并发用例未设置统一起跑屏障（goroutine 启动由调度器决定交错）；但已重复 `-count=10` 全绿，且 pipe 用例以原子计数强制断言单次 `KillTree`/`Wait`，Local 用例以 `sync.Once` 语义和重复调用缓存断言兜底，未发现假通过或死锁。
3. 继承自 Phase 2 的 `3.2 前生产 TransportFactory 接线`、真机门等挂账不属 3.1 范围，仍按既有监督记录保留。

### 七、裁决

- **裁决：PASS（2026-12-19）**。提交范围干净（仅两个测试文件 + 台账，无业务/配置/服务改动，`.tmp-g3c-optin-run/` 未入库，无推送、分支正确）；新增 Local/Pipe transport Close/Kill/Wait 并发幂等测试真实并发且断言有效；既有阻塞读写取消、PID 校验 fake 快照、清理顺序四路径全覆盖并复跑全绿；`cmd/pieqi/staging_test.go` 仅对齐现行 `<dataRoot>/bin` 实现，未削弱覆盖；要求的所有非 race 命令 exit=0、vet 无输出；`-race` 缺口已实证为无 gcc 环境限制并记录为遗留。
- 必须修复项：无。
- 复验要求：`-race` 待具备 cgo/gcc 环境后按原命令补跑；3.2 前生产 `TransportFactory` 接线等既有挂账继续保留。

## 2026-12-19 任务 3.2 前置：生产 TransportFactory 接线（commit ef1db3d）

### 一、提交范围与红线核验

```text
$ git status --short
?? .tmp-g3c-optin-run/

$ git branch --show-current
sandbox-mvp/mvp

$ git log --oneline -6
ef1db3d feat(sandbox): 3.2 前置接入沙箱 ACP 传输工厂
b7f8e52 docs(sandbox): 同步 scratch 清理后的台账表述
c84771e docs(sandbox): 记录 3.2 真机探针 BLOCKED 待架构裁决
2e95f2e docs(sandbox): 记录 3.1 审计 PASS（561f7e7）
b923ab5 docs(sandbox): 记录 3.1 实现提交待审计
561f7e7 test(sandbox): 3.1 补齐 transport 并发契约并同步 staging 测试

$ git show --stat ef1db3d
 9 files changed, 733 insertions(+), 105 deletions(-)
 cmd/pieqi/main.go                              |  47 +++---
 cmd/pieqi/sandbox_transport_wiring.go          |  48 ++++++
 cmd/pieqi/sandbox_transport_wiring_test.go     | 134 ++++++++++++++++
 cmd/pieqi/sandbox_wiring.go                    |  22 ++-
 internal/core/sandbox_prod_wiring.go           | 200 ++++++++++++++----------
 internal/core/sandbox_transport_wiring.go      | 153 +++++++++++++++++++
 internal/core/sandbox_transport_wiring_test.go | 204 +++++++++++++++++++++++++
 internal/sandbox/current_user_other.go         |  10 ++
 internal/sandbox/current_user_windows.go       |  20 +++

$ git diff --name-only b7f8e52 ef1db3d
cmd/pieqi/main.go
cmd/pieqi/sandbox_transport_wiring.go
cmd/pieqi/sandbox_transport_wiring_test.go
cmd/pieqi/sandbox_wiring.go
internal/core/sandbox_prod_wiring.go
internal/core/sandbox_transport_wiring.go
internal/core/sandbox_transport_wiring_test.go
internal/sandbox/current_user_other.go
internal/sandbox/current_user_windows.go

$ git branch -r --contains ef1db3d
（无输出；远端仅 origin/HEAD、origin/main、origin/agent-8NJV92、origin/trae/agent-*，无对应分支/tag）
```

- 范围仅上述 9 个接线/测试文件；未包含 `.tmp-g3c-optin-run/`、台账/监督文档、`web/dist`、配置或服务改动；无 push。
- 私有根/ACL 红线：`git diff b7f8e52 ef1db3d -- internal/sandbox/env.go internal/sandbox/lease_plan.go` 为空；`cmd/pieqi/sandbox_wiring.go` 仅新增 `CurrentUserSID` 依赖/宿主 SID fail-closed 检查与 4 个 `Transport*` 字段（`:81, 312-325, 351-355`）；`internal/core/sandbox_prod_wiring.go` 仅新增传输配置字段与 `resolveTaskDenySpecs` 抽取。未把 `TaskPrivateRoot` 加入写根：新代码无 `TaskPrivateRoot` 引用，既有唯一非清理引用是 provider 的 `ReadRoots`（`internal/core/sandbox_prod_wiring.go:624-631`，父提交已存在）；`lease_plan.go:154` 默认写根仍仅 `task.WorktreePath`。未改 ACL/写根语义、未启停或访问 3000/3001、未执行真机探针、未改 D:/pieqi 配置。

### 二、语义复核（file:line）

1. **main 装配前移与两处注入**
   - `cmd/pieqi/main.go:286-303`：沙箱装配前移到 feedbackStore 之前；仍在使用前赋值 `sandboxRuntime`，`AttachTaskRunner(runner)` 仍在装配后立即调用（`main.go:296`），`defer Close` 仍注册（`:297-301`）；`AttachFeedbackStore` 在 feedbackStore 创建后仍调用（`:307-311`）；信号处理里的显式 `Close` 仍保留（`:811-815`），`SandboxRuntime.Close` 幂等（`internal/core/sandbox_prod_wiring.go:637` 起，`closed` 保护）。`AttachTaskRunner`/`AttachFeedbackStore` 均为 setter 注入（`internal/core/sandbox_prod_wiring.go:695-720`），不依赖被前移跳过的对象。
   - `cmd/pieqi/main.go:361-367`：多 Agent 路径 `ManagerConfig.TransportFactory: transportFactory`；`cmd/pieqi/main.go:378-379`：旧 `UseACP` 路径 `mcfg.TransportFactory = transportFactory`；`sandbox.enabled=false` 时 `sandboxRuntime==nil`，`sandboxTransportFactoryFor` 返回 nil（`cmd/pieqi/sandbox_transport_wiring.go:20-23`），ACP 回到默认 `transport.LocalFactory`（`internal/agent/acp.go:585-588`）。`TransportFactory` 经 `manager.go:130`（旧路径）、`manager.go:342`/`sessionadapter.go:91`（多 Agent 路径）生效。

2. **分派器 fail-closed 与探测路径**
   - `cmd/pieqi/sandbox_transport_wiring.go:20-47`：`TaskID` 去空白为空→`LocalFactory`（`:25-28`）；`store==nil` 或任务不存在→错误（`:29-35`）；非沙箱任务→`LocalFactory`（`:36-38`）；`spec.Attempt != task.EffectiveAttempt()`→错误（`:39-41`）；沙箱任务→`rt.SandboxTransportFactory(task)` 或直接返回其错误（`:42-46`），无任何回退 `LocalFactory` 分支。
   - 标题/模型探测 `TaskID` 为空已核实：`internal/core/title.go:403` 的 `OpenParams{Agent, Cwd, Model}` 无 `TaskID`；`internal/agent/model_catalog.go:481` 的 `SessionConfig{Cwd: probeDir}` 无 `TaskID`。正常任务调用显式传 `TaskID: task.ID, Attempt: task.EffectiveAttempt()`（`internal/core/task_runner.go:1681-1684`）。
   - Attempt 归一一致：`ACPAgent.NewSession` 先落 `a.taskID/a.attempt` 并把 `<=0` 归一为 1（`internal/agent/acp.go:729-733`），`Spec.TaskID/Attempt` 取 `a.taskID/a.attempt`（`acp.go:576-583`）；`Task.EffectiveAttempt()`/`NormalizeAttempt` 同样 `<=0→1`（`internal/model/task.go:633-645`）。`EffectiveAttempt()=1` 与 `Spec.Attempt=1` 对齐，不会被归一化误伤。

3. **沙箱传输配置推导（`internal/core/sandbox_transport_wiring.go:16-153`）**
   - `SandboxTransportFactory`：nil runtime fail-closed，默认 builder 为 `pipe.NewSandboxFactory`（`:24-34`）；builder 返回 nil 也 fail-closed（`:31-33`）。
   - `sandboxTransportConfig`：closed 检查（`:57-59`）；`srtWin/userSID/sandboxSID/holderPID` 缺失即 `SandboxWiringCodeTransportUnavailable`（`:60-62`）；`ValidateExecutable`（`:63-65`）、两个 SID 的 `ValidateSandboxSID`（`:66-71`）；显式 secret policy nil fail-closed（`:72-74`）；`PlanForTask` 未物化/closed/非沙箱错误原样上抛（`:75-78`，`internal/core/sandbox_prod_wiring.go:817-849`）。
   - WriteRoots 仅取当前 task/Attempt 已物化 `PlanForTask` 的 `OperationWrite` + `Resource.Kind=="path"` grants（`:93-101`），无 roots 报 `LeaseMissing`（`:102-104`）；同仓共享 git roots 仅在 `task.ProjectPath` 非空且该目录存在 `.git` 目录时追加 `sandbox.SharedRootsForRepo`（`:105-115`），条件与 `ensureSharedRoots` 一致（`internal/core/sandbox_prod_wiring.go:1144-1158`）；不包含 `TaskPrivateRoot`（该目录仅作为 provider ReadRoots 预置，不来自 lease grants，且 `lease_plan.go:154` 默认写根只有 WorktreePath）。
   - Deny 列表：调用 `resolveTaskDenySpecs(task, policy)`（`:117-120`），与 `MaterializeTaskLease` 共用同一函数（`internal/core/sandbox_prod_wiring.go:1003-1040, 1095`）；按 `DenyRead`/`DenyWrite` 去重合成 `denyReads/denyWrites`（`:121-143`），覆盖显式 secret deny 与布局 overlay deny。
   - `pipe.SandboxConfig` 映射类型/单位正确：`HolderPID uint32`（core 传 `uint32` 配置，`pipe/transport.go:26`）、`WriteRoots/DenyWrites/DenyReads []string`、`SrtWinPath/UserSID/SandboxSID string`（`:144-151`）；`pipe.StartSandboxTransport` 要求 `UserSID/SandboxSID/SrtWinPath/Command`（`internal/sandbox/pipe/transport.go:156-166`），`buildExecArgs` 输出 `--write-root/--deny-write/--deny-read/--held-by` 与配置一致（`:61-112`）。

4. **宿主用户 SID 与 cmd 装配**
   - `internal/sandbox/current_user_windows.go:13-20`：`windows.GetCurrentProcessToken().GetTokenUser()` 返回 `Sid.String()`；`internal/sandbox/current_user_other.go:7-10`：非 Windows 返回错误（fail-closed）。
   - `cmd/pieqi/sandbox_wiring.go:308-311` 先完成 doctor/ACL 同源配置解析，再解析宿主 SID（`:312-325`），取不到/空/格式非法返回 `SandboxWiringCodeTransportUnavailable`；`defaultSandboxWiringDeps` 注入 `sandbox.CurrentUserSID`（`:81`）；`TransportSrtWinPath/UserSID/SandboxSID/HolderPID` 从 `doctorCfg`/`userSID` 透传（`:351-355`），`core.SandboxWiringOptions` 字段与 runtime 赋值见 `internal/core/sandbox_prod_wiring.go:148-154, 559`。
   - 既有测试错误码顺序未受影响：新检查位于 doctor config 解析之后、`AssembleSandboxRuntime` 之前；既有要求早期错误码（ACL/secret/provider/doctor）的用例仍先命中原检查。Windows 上 `sandbox.CurrentUserSID()` 实际可用：`TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv`（`cmd/pieqi/sandbox_wiring_test.go:151-192`）未注入 `CurrentUserSID`，默认回退真实 SID 并通过。

5. **无行为回归抽取核查**
   - `resolveTaskDenySpecs` 抽取前后错误码/文案/顺序一致（nil policy→`SecretPolicyMissing`；policy 错误→`SecretPolicyFailed`+redact；layout/overlay/placeholder 错误码与旧实现逐项一致，见 `internal/core/sandbox_prod_wiring.go:1003-1040` 对比旧 `MaterializeTaskLease`）；`MaterializeTaskLease` 仍先做 nil policy 检查再调用（`:1075-1081, 1095`）。
   - `overlay.EnsurePlaceholders()` 调用时机未变（仍在 layout/overlay 计算后、生成 plan 前）；传输路径再次调用时幂等（`internal/sandbox/write_overlay.go:186-221`，已存在且类型正确则跳过）。

### 三、测试真实性与独立复跑

新增/相关测试断言核实：
- `internal/core/sandbox_transport_wiring_test.go:37`：用 fake builder 捕获 `pipe.SandboxConfig`，断言传输字段、WriteRoots 精确等于 `[work]+SharedRootsForRepo(work)`（长度+逐项，间接确认无多余/私有根）、DenyReads/DenyWrites 含 secret+overlay deny，并用 sentinel 验证返回的 factory 被实际调用。
- `internal/core/sandbox_transport_wiring_test.go:114`：fail-closed 矩阵覆盖 nil runtime、非沙箱任务、缺传输配置、非法 sandbox SID、未物化 LeasePlan（缺失计划）、closed runtime，逐项断言错误码。
- `cmd/pieqi/sandbox_transport_wiring_test.go:20`：nil runtime 返回 nil；`:26`：TaskID 空/未知任务/非沙箱/attempt 不匹配/沙箱任务路由，断言非沙箱与空 TaskID 落 LocalFactory 而沙箱错误码/文案不回退 LocalFactory；`:64` 校验装配透传 4 字段；`:105` 校验宿主 SID 取不到时 fail-closed（`SandboxWiringCodeTransportUnavailable`）。

独立复跑原始输出摘录（当前工作区；`cmd/pieqi` 已有被忽略的 `web/dist/index.html`（28 字节，审计前即存在），本次未新建/修改）：

```text
$ cd D:/code/go/pieqi-v5 && go test ./internal/core -run 'TestSandboxTransportFactory' -count=1 -v
=== RUN   TestSandboxTransportFactory_ConfigFromPlanDenyAndSharedRoots
--- PASS: TestSandboxTransportFactory_ConfigFromPlanDenyAndSharedRoots (0.22s)
=== RUN   TestSandboxTransportFactory_FailClosedMatrix
    --- PASS: TestSandboxTransportFactory_FailClosedMatrix/nil-runtime (0.04s)
    --- PASS: TestSandboxTransportFactory_FailClosedMatrix/non-sandbox-task (0.08s)
    --- PASS: TestSandboxTransportFactory_FailClosedMatrix/missing-transport-config (0.13s)
    --- PASS: TestSandboxTransportFactory_FailClosedMatrix/invalid-transport-sid (0.13s)
    --- PASS: TestSandboxTransportFactory_FailClosedMatrix/missing-plan (0.08s)
    --- PASS: TestSandboxTransportFactory_FailClosedMatrix/closed-runtime (0.11s)
--- PASS: TestSandboxTransportFactory_FailClosedMatrix (0.58s)
PASS
ok  	pieqi/internal/core	1.175s
EXIT=0

$ go test ./internal/core -run 'TestSandboxAutoLease_MaterializeOrderPersistenceAndDigest|TestSandboxAutoLease_MissingProviderBackendPolicyFailClosed' -count=1
ok  	pieqi/internal/core	1.310s
EXIT=0

$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.101s
ok  	pieqi/internal/sandbox/pipe	2.650s
EXIT=0

$ go test ./cmd/pieqi -run 'TestSandboxTransportFactoryFor|TestAssembleSandboxRuntimeForServer' -count=1 -v
--- PASS: TestSandboxTransportFactoryFor_DisabledReturnsNil (0.00s)
--- PASS: TestSandboxTransportFactoryFor_Dispatch (0.10s)
--- PASS: TestAssembleSandboxRuntimeForServer_TransportWiring (0.11s)
--- PASS: TestAssembleSandboxRuntimeForServer_HostUserSIDFailClosed (0.05s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledNoSideEffects (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSIDFailClosed (0.06s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSecretDenyConfigUnconfigured (0.05s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledIgnoresSecretDenyConfig (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_BuildsSecretPolicyFromConfig (0.05s)
--- PASS: TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv (0.45s)
PASS
ok  	pieqi/cmd/pieqi	1.384s
EXIT=0

$ go vet ./internal/core ./internal/sandbox ./cmd/pieqi
（无输出）
VET_EXIT=0

$ grep -rn "TransportFactory:" --include="*.go" cmd internal | grep -v _test.go
cmd/pieqi/main.go:367:			TransportFactory: transportFactory,
internal/agent/sessionadapter.go:91:	sess, err := a.open(ctx, OpenParams{... TransportFactory: a.transportFactory, Attempt: cfg.Attempt})
internal/core/sandbox_prod_wiring.go:559:		newSandboxTransportFactory: opts.NewSandboxTransportFactory,
# 注：旧 UseACP 路径是赋值形式 `mcfg.TransportFactory = transportFactory`（cmd/pieqi/main.go:379），非冒号字面量；两处生产路径均已接线。
GREP_EXIT=0

$ go test ./internal/core -run 'TestSandbox' -count=1
ok  	pieqi/internal/core	28.656s
EXIT=0
```

### 四、发现项

- **必须修复项：无。**
- 非阻塞观察项：
  1. 宿主 SID 测试覆盖略窄：core 矩阵只测非法 `SandboxSID`（未单测非法 `UserSID`，两者共用 `ValidateSandboxSID` 路径 `internal/core/sandbox_transport_wiring.go:66-71`），cmd 只测 `CurrentUserSID` 返回错误/空，未单测返回格式非法 SID 分支（`cmd/pieqi/sandbox_wiring.go:323-325`）。
  2. 跨平台测试可移植性：`assembleSandboxRuntimeForServerWithDeps` 在 `deps.CurrentUserSID==nil` 时回退真实 `sandbox.CurrentUserSID`，非 Windows stub 必返错；既有 `cmd/pieqi` 测试未注入该依赖（如 `sandbox_wiring_test.go:184-191`），在非 Windows 上会以 `TransportUnavailable` 失败。当前 Windows 产物/宿主上实测通过（既有 Lifecycle 用例无注入仍 PASS），不阻断本轮。
  3. `CurrentUserSID` 在 `err==nil` 但 `user/Sid==nil` 时用 `%w` 包装 nil 错误文案略异常（仍返回非 nil 错误，fail-closed 成立，`internal/sandbox/current_user_windows.go:16-17`）；`TransportHolderPID: uint32(doctorCfg.HolderPID)`（`cmd/pieqi/sandbox_wiring.go:355`）对超过 uint32 的环境 PID 有截断边角（0 会被运行时 fail-closed 拦住，非零截断仅属极端配置）。
  4. 传输启动时再次调用 `resolveTaskDenySpecs` 会重复执行 `EnsurePlaceholders()`；该调用幂等且既有路径不被覆盖（`internal/sandbox/write_overlay.go:189-200`），仅记录为无害副作用。

### 五、裁决

- **裁决：PASS（2026-12-19，仅针对「3.2 前置：生产 TransportFactory 接线」提交 ef1db3d）。**
- 依据：提交范围仅 9 个接线/测试文件且未入库 scratch/台账/web/dist/配置、无 push；生产多 Agent 与旧 UseACP 两路径均已注入分派工厂，disabled 为 nil；分派器对沙箱任务不存在/Attempt 不匹配/配置/租约缺失全部 fail-closed、非任务与非沙箱走 LocalFactory 且标题/探测 TaskID 为空；WriteRoots 仅来自已物化 LeasePlan write path grants + 条件化共享 git roots，未纳入 `TaskPrivateRoot`，Deny 与物化共用 `resolveTaskDenySpecs`；宿主 SID 与传输配置缺失/非法启动或运行时 fail-closed；要求的所有测试与 `go vet` 独立复跑 exit=0。
- 3.2 整体仍因私有根写授权/边界等待架构裁决维持 **BLOCKED**；本裁决不改变台账中 3.2 的状态。本轮未修改台账/代码、未 git add/commit/push。

## 2026-12-19 任务 3.2 裁决落地：方案 B 状态子目录写根（commit 28d4abd）

> 独立 supervisor 只读审计（全新上下文；除本段追加外未改任何文件、未运行 git 写操作）。审计时 HEAD=`28d4abd0f54f1cb789ef05ddb77977a7f3808e37`，分支 `sandbox-mvp/mvp`。

### 一、范围核实

```text
$ git status --short
?? .tmp-g3c-optin-run/
$ git branch --show-current
sandbox-mvp/mvp
$ git log --oneline -4
28d4abd feat(sandbox): 3.2 方案 B 私有根状态子目录写根
6246ca2 docs(sandbox): 记录 3.2 前置传输接线审计 PASS（ef1db3d）
ef1db3d feat(sandbox): 3.2 前置接入沙箱 ACP 传输工厂
b7f8e52 docs(sandbox): 同步 scratch 清理后的台账表述
$ git show --stat 28d4abd
 cmd/pieqi/sandbox_transport_wiring_test.go     |  31 ++++++++
 cmd/pieqi/sandbox_wiring.go                    |  22 ++++++
 internal/core/sandbox_transport_wiring_test.go | 105 +++++++++++++++++++++++++
 internal/sandbox/state_write_roots.go          |  58 ++++++++++++++
 internal/sandbox/state_write_roots_test.go     |  81 +++++++++++++++++++
 5 files changed, 297 insertions(+)
$ git diff --name-only 6246ca2 28d4abd
cmd/pieqi/sandbox_transport_wiring_test.go
cmd/pieqi/sandbox_wiring.go
internal/core/sandbox_transport_wiring_test.go
internal/sandbox/state_write_roots.go
internal/sandbox/state_write_roots_test.go
$ git status -sb | head -1
## sandbox-mvp/mvp
```

- 提交仅 5 个代码/测试文件，无探针、台账、scratch、web/dist、配置、服务改动；分支无 upstream（`## sandbox-mvp/mvp` 无领先/落后计数），未观察到 push。
- 关键既有文件 diff 为空（PASS 核查）：`git diff --stat 6246ca2 28d4abd -- internal/sandbox/env.go internal/sandbox/lease_plan.go internal/sandbox/lease_apply.go internal/sandbox/attempt_binding.go internal/sandbox/overlay.go internal/sandbox/shared_roots.go internal/core/sandbox_prod_wiring.go internal/core/sandbox_transport_wiring.go` 输出为空（`EMPTY_EXEMPT_OK`）。未改 `TaskPrivateRoot`/`BuildTaskEnv` 语义、`PlanLeaseForTask` 语义、deny overlay、共享根语义。
- 未入库探针：`git ls-files | grep -i zz_3_2_probe` 输出为空（`NONE`）；`find . -iname '*zz_3_2_probe*' -not -path './.git/*'` 输出为空。
- 仅存未跟踪目录 `.tmp-g3c-optin-run/`，时间戳 `2026-12-17 10:00`，早于本提交/探针，内容与本提交无关。`web/dist/index.html` 已存在且被 `.gitignore:5 web/dist/` 忽略（本次审计未创建/未提交）。

### 二、语义复核（file:line）

- **最小写面与目录预建**（`internal/sandbox/state_write_roots.go:26-29`）：允许清单仅 `home/.codebuddy/projects` 与 `tmp`（注释第 9–24 行明确 auth/models.json/settings.json/gitconfig 及私有根其余目录保持只读）。`TaskStateWriteRoots`（`:35-58`）要求非空 dataRoot/taskID（`:38-43`），经 `TaskPrivateRoot` 派生（`:44`；`internal/sandbox/env.go:87-95` 对 `attempt<=0` 归一为 1、对 taskID 做 `sanitizeTaskPathSegment`），`filepath.Abs` 规范化（`:45-48`），逐个 `os.MkdirAll(p, 0o700)`（`:50-54`）实现幂等预建，错误带路径包装返回（`:52-54`）。
- **与 `BuildTaskEnv` 布局一致**：`internal/sandbox/env.go:197-200` 定义 `homeDir=<privateRoot>/home`、`codebuddyDir=<homeDir>/.codebuddy`、`tmpDir=<privateRoot>/tmp`，`:270` 设置 `CODEBUDDY_CONFIG_DIR=codebuddyDir`、`:276-278` 设置 `TMP/TEMP/TMPDIR=tmpDir`；与 `state_write_roots.go:27-28` 拼出的 `home/.codebuddy/projects`、`tmp` 同根同后缀。生产 env 构造 `internal/core/task_runner.go:1630` 与生产装配 `cmd/pieqi/main.go:98` 同用 dataRoot=`config.DefaultDataRoot()`，路径不会错位。
- **写根注入保留 worktree 首根**：`cmd/pieqi/sandbox_wiring.go:255-270` 的 `sandboxTaskLeaseWriteRoots` 对 nil task 返回错误（`:257-259`），调用 `TaskStateWriteRoots(dataRoot, task.ID, task.EffectiveAttempt())`（`:260`），先放 `strings.TrimSpace(task.WorktreePath)` 再追加两个状态根（`:264-267`）；`:372` 注入 `LeaseWriteRoots: sandboxTaskLeaseWriteRoots(dataRoot)`。非沙箱不受影响：`PlanLeaseForTask` 先校验 `task.IsSandbox()`（`internal/sandbox/lease_plan.go:119-121`）后才调用 `WriteRoots`；`EnsureTaskReady`/Materialize 通过 `internal/core/sandbox_prod_wiring.go:703-704` 注入并在 `internal/core/sandbox_task_hooks.go:32-44,71-81` 以 `!task.IsSandbox()` 早退；`SandboxTransportFactory` 拒绝非沙箱（`internal/core/sandbox_transport_wiring.go:54-56`）。
- **错误传播/fail-closed**：写根为空时 `normalizeLeasePlanRoot` 返回 `lease_plan_scope_missing`（`internal/sandbox/lease_plan.go:94-99,161-166`），经 `PlanLeaseForTask` 包装（`:146-152,162-165`）返回给调用方；无静默跳过。`sandboxTaskLeaseWriteRoots` 若 WorktreePath 为空仍把空串放首位，由下游 `normalizeLeasePlanRoot` 拒绝——fail-closed 成立，惟状态目录会先在回调内被预建（见非阻塞观察 2）。
- **宿主机物化前顺序**：`MaterializeTaskLease` 先取 `PlanLeaseForTask(task, rt.leasePlanPolicy(specs))`（`internal/core/sandbox_prod_wiring.go:1128`）——此时 `LeasePlanPolicy.WriteRoots=rt.leaseWriteRoots`（`:872`）执行并预建两状态目录——随后才 `apply.MaterializePlanWithSecrets(plan, secretsMap)`（`:1132`）；`EnsureTaskReady` 仅在 WorktreePath 非空时调用 Materialize（`:1234-1237`）。满足「宿主在 LeasePlan 物化前预建目录」。
- **生产 transport 自动覆盖**：`sandboxTransportConfig` 从 `PlanForTask(task)` 的 plan 收集 `Operation == OperationWrite` 且 `Resource.Kind=="path"` 的 grant（`internal/core/sandbox_transport_wiring.go:75-100`），去重后填入 `pipe.SandboxConfig.WriteRoots`（`:147`）；共享 git roots 仍只按既有条件追加（`:103-114`），不受影响。3 个写根 × 3 操作（write/delete/move，`internal/sandbox/lease_plan.go:186-204`）=> 9 条 grant；transport 只取 write 的 3 条。
- **多写根兼容性**：
  - `AttemptRegistry.ClaimRoot`（`internal/sandbox/attempt_binding.go:305-338`）：同一 owner 仅允许相同 canonical 路径重复（`:322-327`），不同路径继续循环不报错，故同 Attempt 的 worktree+projects+tmp 三根可登记；对其他 Attempt 仍按相交拒绝（`:328-334`），状态根在每 Attempt 独立的 `attempt-<n>` 下，不跨任务/Attempt 相交。
  - `LeaseApplyService.RevokeTask`（`internal/sandbox/lease_apply.go:411-448`）按 (TaskID, Attempt) 收集活跃 plan 与已物化表的全部 grant；`revokeGrantACL` 对 Write/Delete/Move 统一 `RevokeWrite`（`:193-220`）。`CleanupTask`（`internal/core/sandbox_prod_wiring.go:1243-1280`）调用 `apply.RevokeTask(task.ID, attempt)` 回收全部根，测试已断言三根均被 revoke。
  - `ensureSharedRoots`（`internal/core/sandbox_prod_wiring.go:1141-1164`）仅处理仓共享 git roots，未改语义；状态根不进入共享根台账。
- **只读副本保持不可写**：未在写根清单内出现 `home/.codebuddy/models.json`、`home/.codebuddy/settings.json`、`home/AppData/Local/CodeBuddyExtension/.../auth`、`gitconfig`；生产 transport 的 `--write-root` 只来自写 grant，不会覆盖到只读副本路径。

### 三、测试真实有效性评估（非空转）

- `internal/sandbox/state_write_roots_test.go:9-59`：断言 `len==2`、绝对路径、精确等于 `<privateRoot>/home/.codebuddy/projects` 与 `<privateRoot>/tmp`（attempt-2），`os.Stat` 为目录、二次调用幂等、attempt=0 归一到 attempt-1、`privateRoot` 与 `.codebuddy` 父目录不得为写根；`:62-80` 断言空 dataRoot/空 taskID 报错、`../evil/../task` 清洗后不逃逸 dataRoot。非空转：若实现改为包含私有根/`.codebuddy` 或改变允许目录集合，精确路径/长度/父目录断言必失败；`:41-44` basename 禁用检查本身偏弱（仅抓直接以 `models.json` 等命名的根），但核心约束由精确清单与父目录断言兜住。
- `internal/core/sandbox_transport_wiring_test.go:206-309`：经 `EnsureTaskReady` 真实物化，断言三根均在宿主存在为目录（`:242-250`）、`plan.Grants==9`（`:252-254`）、每个根有 `OperationWrite` grant（`:255-268`）、`SandboxTransportFactory` 捕获 `WriteRoots` 含全部三根且长度=3（`:270-278`）、`privateRoot` 三次 `Dir` 推导正确且捕获根不含私有根/`.codebuddy`/models/settings/auth 子串（`:279-288`）、`CleanupTask` 后 `HasTaskResources==false` 且 FakeACLBackend 的 `ACLOpRevokeWrite` 覆盖三根（`:290-307`）。非空转：若写根未接入 LeasePlan，grants 数 3≠9 且缺写 grant 立即失败；若 transport 漏传状态根，长度/包含断言失败；若清理只回收 worktree，revoked 集合断言失败。
- `cmd/pieqi/sandbox_transport_wiring_test.go:65-134`：调用生产 `assembleSandboxRuntimeForServerWithDeps` 并用 `DoctorProbeBuilder` 捕获真实注入的 `SandboxWiringOptions`（`:86-103`），断言 `LeaseWriteRoots!=nil` 并实际调用该生产回调（`:104-121`），校验返回 `[worktree, projects, tmp]` 且目录已预建（`:117-131`）、后缀为 `home/.codebuddy/projects`、`/tmp`（`:132-135`）。真实覆盖生产装配，不是测试自造回调。未覆盖：nil task、空 WorktreePath 错误分支（仅轻度缺口，不阻塞）。

### 四、真机探针与系统状态复核

- `D:/pieqi/data/.mvp-probe/optb-final.log`（只读，78 行，8584 bytes）关键原始行：
  - `PRIVATE_ROOT=...\optbprobe\attempt-1 AUTH=true MODELS=true SETTINGS=true`
  - `WRITE_ROOT=...\work` / `...\attempt-1\home\.codebuddy\projects` / `...\attempt-1\tmp`
  - `GRANT_OK` × 3（上述三根）
  - `EXEC_CHECK write-projects-allowed ok=true want=true`、`write-tmp-allowed ok=true want=true`、`write-readonly-denied-models.json/settings.json/Tencent-Cloud.coding-copilot.info ok=false want=false`
  - `OPEN_OK elapsed=6.9435733s sid=01a28c38-47dc-70af-9738-94a6e0ba1a80`
  - ACP Write/Read 工具调用与 `acp permission requested`/`allow` 日志，`PROMPT_ERR=<nil> elapsed=6.5893815s perms=1`
  - `PROMPT_TEXT="The user wants me to write a file and read it back, then reply with only the content. Let me do that.PROBE_OPTION_B_OK"`
  - `CLOSE_OK`；`CLEANUP_REVOKE_OK` × 3（tmp、home\.codebuddy\projects、work）
  - `--- PASS: TestZZOptBProbe (20.86s)` / `ok pieqi/internal/core 21.298s`
- 只读 `C:/ProgramData/pqsrt/srt-win.exe status` 输出（节选）：`"persistent_grants":{"pending":[],"roots":[],"state":"none"}`、`"profile_grant":{"state":"none"}`。
- scratch 仅位于 `D:/pieqi/data/.mvp-probe/`（`optb-final.log` + 历史 `optb-run-*` 目录）；`optb-run-919004594` 中保留预建私有根结构（`gitconfig`、`home/.codebuddy/{models.json,settings.json,projects/}`、`tmp/`）与 work 探针文件。仓库内无探针文件残留（见上）。
- 证据口径提示（非阻塞，见发现项 1）：`grep -in "bash" optb-final.log` 无输出，日志仅直接佐证 ACP Write/Read 与 `srt-win exec` 边界检查；日志中也无「只读文件内容不变」的哈希/字节比对行。

### 五、独立复跑命令与原始输出摘录

> 说明：首次复跑时按 build 口径误将 `GOTMPDIR=D:/code/go/pieqi-v5/build/.gotmp` 传给 `go test`，因 `pieqi-v5` 是主仓 `D:/code/go/pieqi` 的 linked worktree（`git rev-parse --git-common-dir`=`D:/code/go/pieqi/.git`），`testing.T.TempDir()` 落入该 worktree 使两个环境敏感既有用例反转（`TestCanonicalGitCommonDir_RepoWorktreeNestedAndErrors`、`TestRepoSessionLockSet_ContextCancelAndNonGitFallback`，`internal/sandbox/repo_session_lock_test.go:64,190`，报 `git-common:d:\code\go\pieqi\.git`），与本提交无关；按 AGENTS 速查第 4 条去掉 `GOTMPDIR` 后全绿。以下为最终有效输出。

```text
$ go test ./internal/sandbox -run 'TestTaskStateWriteRoots' -count=1 -v
=== RUN   TestTaskStateWriteRoots_OptionBAllowlistAndPrecreate
--- PASS: TestTaskStateWriteRoots_OptionBAllowlistAndPrecreate (0.02s)
=== RUN   TestTaskStateWriteRoots_InvalidAndSanitizedTaskID
--- PASS: TestTaskStateWriteRoots_InvalidAndSanitizedTaskID (0.01s)
PASS
ok  	pieqi/internal/sandbox	0.379s
EXIT=0  (real 2.6s)

$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.170s
ok  	pieqi/internal/sandbox/pipe	2.515s
EXIT=0  (real 18.5s)

$ go test ./internal/core -run 'TestSandboxTransportFactory|TestSandboxLeaseWriteRoots_OptionB|TestSandboxAutoLease_MaterializeOrderPersistenceAndDigest|TestSandboxCleanupOrder' -count=1 -v
--- PASS: TestSandboxAutoLease_MaterializeOrderPersistenceAndDigest (0.40s)
--- PASS: TestSandboxCleanupOrder_*（12 用例全 PASS）
--- PASS: TestSandboxTransportFactory_ConfigFromPlanDenyAndSharedRoots (0.26s)
--- PASS: TestSandboxTransportFactory_FailClosedMatrix（6 子用例全 PASS，0.66s）
--- PASS: TestSandboxLeaseWriteRoots_OptionBStateDirsManagedAndTransport (0.19s)
PASS
ok  	pieqi/internal/core	3.213s
EXIT=0  (real 6.7s)

$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer|TestSandboxTransportFactoryFor' -count=1 -v
--- PASS: TestSandboxTransportFactoryFor_DisabledReturnsNil (0.00s)
--- PASS: TestSandboxTransportFactoryFor_Dispatch (0.11s)
--- PASS: TestAssembleSandboxRuntimeForServer_TransportWiring (0.12s)
--- PASS: TestAssembleSandboxRuntimeForServer_HostUserSIDFailClosed (0.05s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledNoSideEffects (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSIDFailClosed (0.06s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSecretDenyConfigUnconfigured (0.08s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledIgnoresSecretDenyConfig (0.01s)
--- PASS: TestAssembleSandboxRuntimeForServer_BuildsSecretPolicyFromConfig (0.06s)
--- PASS: TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv (0.45s，5 子用例全 PASS)
PASS
ok  	pieqi/cmd/pieqi	1.407s
EXIT=0  (real 5.6s)

$ go vet ./internal/sandbox ./internal/core ./cmd/pieqi
（无输出）
EXIT=0  (real 1.9s)
```

（首次误传 GOTMPDIR 时 `internal/sandbox` 报上述 2 个 FAIL，`real 14.4s`；去掉后 `internal/sandbox/...` 全 PASS，已作为环境因素记录，不构成新失败。）

### 六、发现项

- **必须修复项：无。**
- **非阻塞观察项**：
  1. 探针日志口径：`optb-final.log` 仅见 ACP `Write`/`Read` 工具事件与 `srt-win exec` 的 `EXEC_CHECK`，无 ACP `Bash` 工具调用行；亦无只读副本内容哈希/字节不变比对行（仅有写拒绝 `ok=false` 与 `PRIVATE_ROOT ... AUTH=true MODELS=true SETTINGS=true`）。不影响代码/边界结论，但「Bash 工具执行 OK」「内容不变」两项在交接描述中不应直接归因于本日志。
  2. `sandboxTaskLeaseWriteRoots` 先由回调预建状态目录、随后才由 `PlanLeaseForTask` 校验空写根/deny 策略（`cmd/pieqi/sandbox_wiring.go:260-267`、`internal/sandbox/lease_plan.go:146-165`）：失败时可能残留空的 0700 状态目录（fail-closed，任务销毁/私有根清理会回收）；WorktreePath 为空的拒绝发生得稍晚，建议后续有空时前移校验，但非安全缺陷。
  3. `internal/sandbox/state_write_roots_test.go:41-44` 只读排除用 basename 等值而非路径/子串检查，弱于 core 测试（`internal/core/sandbox_transport_wiring_test.go:279-288`）；因允许清单精确长度与路径断言仍能捕获越界，测试整体非空转。
  4. 工作树存在与本提交无关的旧未跟踪目录 `.tmp-g3c-optin-run/`（mtime 2026-12-17）；scratch 历史 `optb-run-*` 仍留在 `D:/pieqi/data/.mvp-probe/`（非仓库、非系统目录）。均未由本审计删除。
  5. 协调者收尾项：台账（`docs/notes/sandbox-mvp-progress.md` 等）未在本提交同步，按任务约定由协调者在审计后补齐；3.2 全门禁最终验收不在本次裁决范围。

### 七、裁决

- **裁决：PASS（2026-12-19，仅针对「3.2 架构裁决方案 B：私有根状态子目录写根（commit 28d4abd）」）。**
- 依据：提交范围仅 5 个代码/测试文件，未触碰 `env.go`/`lease_plan.go`/deny overlay/共享根/既有接线语义，未入库探针/台账/scratch/web/dist；允许写面严格限定 `home/.codebuddy/projects` 与 `tmp`，两者与 `BuildTaskEnv` 布局同源且以 0700 幂等预建于 LeasePlan 物化前；生产 `LeaseWriteRoots` 保留 worktree 首根并注入状态根，现有 transport 从 plan 的 write path grants 自动生成 `--write-root`，多写根在 ClaimRoot（同 Attempt 多根允许）、RevokeTask/CleanupTask（三根均回收）与 `ensureSharedRoots`（未改）下兼容；只读副本（auth/models/settings/gitconfig）不在写根，真机 `srt-win status` persistent/profile 均为 none；所有指定测试与 `go vet` 去掉误传 GOTMPDIR 后独立复跑 exit=0。非阻塞观察项不改变方案 B 边界结论。
- 本次审计未修改代码/测试/台账/scratch，未执行 `git add`/`commit`/`push`；仅向本监督记录追加本段。

## 2026-12-19 任务 3.3 文档交付（commit 6d427e3）

审计对象：`6d427e3`（`docs(sandbox): 3.3 ADR-0027 与 MVP 收口一页`）；范围：`docs/adr/0027-sandbox-mvp-transport-and-boundary.md`（20 行）、`docs/notes/sandbox-mvp-v6-onepage.md`（13 行）。只读审计，除本段追加外未改任何文件、未执行 git 写操作。

### 一、范围与分支（A）

```bash
$ git branch --show-current
sandbox-mvp/mvp
$ git show --name-status --format="%H %s" 6d427e3
6d427e35e813b887897c279b52b79e258b48c718 docs(sandbox): 3.3 ADR-0027 与 MVP 收口一页
A docs/adr/0027-sandbox-mvp-transport-and-boundary.md
A docs/notes/sandbox-mvp-v6-onepage.md
$ git diff --name-only a1262f3 6d427e3
docs/adr/0027-sandbox-mvp-transport-and-boundary.md
docs/notes/sandbox-mvp-v6-onepage.md
$ git status --short
?? .tmp-g3c-optin-run/
$ git branch -r --contains 6d427e3
（无输出）
$ git diff a1262f3 6d427e3 -- docs/adr/0026-task-sandbox-and-workspace-isolation.md | wc -l
0
```

- 仅两份文档新增，无代码/配置/探针/scratch 入库；未 push（分支无上游跟踪、远端无包含该提交的 ref）；ADR-0026 内容零改动（新 ADR 路径符合计划「更新 0026 或新增 ADR」）。
- 工作树旧未跟踪 `.tmp-g3c-optin-run/`（2026-12-17，非本次提交）仍在，未入库，非阻塞。

### 二、文档事实与代码/台账核对（B）

| 文档断言 | 抽查证据 | 结论 |
|---|---|---|
| Transport 接口 `Read/Write/Close/Kill/Wait` + 可选 `HalfCloser`；`Close` 仅 I/O/幂等/打断阻塞读写/不杀进程；`Kill` 确认退出；`Wait` 缓存；默认 `LocalFactory`/`LocalStdioTransport` | `internal/agent/transport/transport.go:34-61`、`internal/agent/transport/local.go` 存在 | 一致 |
| Named Pipe：OUTBOUND 单实例 `PIPE_REJECT_REMOTE_CLIENTS`；SDDL 宿主 `FA` + 沙箱 `FR`；写前 PPID 链+内核创建时间；overlapped+CancelIoEx；KillTree 按创建时间；Start 失败事务清理 | `internal/sandbox/pipe/server_windows.go:56,78-84`（`pipeRejectRemoteClients`、`pipeAccessOutbound`、`fileFlagFirstPipeInstance`、单实例 `1`）；`server.go:193-211` 构造 `D:P(A;;FA;;;BA)(A;;FA;;;<user>)(A;;GR;;;<sandbox>)`，`server_windows_test.go:241-246` 注明 Windows 归一 GR→FR 并实测；`identity.go:26,57-125`、`identity_windows.go:25-81`、`killtree_windows.go:18-41,70-112`、`transport.go:153-155,278-281` | 主体一致（措辞精度见观察项 1） |
| 生产分派 `cmd/pieqi/sandbox_transport_wiring.go`：沙箱→`SandboxPipeTransport`，写根=LeasePlan write grants+同仓共享 roots，deny=secret+overlay，非沙箱/非任务 `LocalFactory`，缺配置/租约/身份 fail-closed | `cmd/pieqi/sandbox_transport_wiring.go:20-48`；`internal/core/sandbox_transport_wiring.go:16-35,42-153`（WriteRoots 取 `OperationWrite`+`path`，共享 roots 条件追加，`resolveTaskDenySpecs`，SID/srt-win/holder/policy 缺失返回 `SandboxWiringError`） | 一致 |
| 写边界/布局：项目根 8 项、worktree 5 项 deny overlay；共享 roots 首仓持久 grant 不入 LeasePlan；canonical git-common-dir 锁；终态保留至真正销毁（显式删除/空闲 TTL/重启孤儿/环境失效）；cancel settle 可配置；`8/5` | `internal/sandbox/write_overlay.go:64,88,238-247`；`shared_roots.go:15-19,89-146`；`repo_session_lock.go:140-199`；`internal/core/sandbox_prod_wiring.go:160-164,530-566`；`internal/sandbox/lease_plan.go:19-26,80-83,121-235`；`internal/sandbox/state_write_roots.go:26-57`（仅 `home/.codebuddy/projects`、`tmp`，其余只读注释清单）；`cmd/pieqi/sandbox_wiring.go:252-265,372` | 一致 |
| ACP 回调沙箱化：`fs/write_text_file` 经注入 `SandboxFS`（同句柄），`SandboxFS==nil` fail-closed；读经路径守卫+CheckRead+SecretDeny | `internal/agent/acp_fs_sandbox.go:9-28,16-21`；`internal/agent/acp.go:90-95`（nil 且 sandbox=true 写入 fail-closed） | 一致 |
| Doctor：原生 token 断言+write-root capability+holder grant 与 `srt-win status` 对账+宿主负对照；`-race` 无 gcc/CGO | `internal/sandbox/token_facts_windows.go:18-53`；`sandboxd/doctor/real.go:212-236,293,346`；台账 `sandbox-mvp-progress.md:27,28` | 一致 |
| 3.2 余项「列入 `docs/notes/sandbox-mvp-leftovers.md`」 | 文件**不存在**（`git grep -n leftovers -- docs` 仅命中 `docs/adr/0027...:19` 与 `sandbox-mvp-v6-onepage.md:13`；`git status --untracked-files=all` 无该文件）；台账 `sandbox-mvp-progress.md:30` 记「3.2 余下计划项见 3.4 挂账」、`:31` 「挂 3.4/后续」、`:33` 「3.4 遗留 pending」 | **不一致（必须修复）** |
| Onepage 路径/命令 | `internal/sandbox/{lease_plan,lease_apply,write_overlay,env,state_write_roots,secret,repo_session_lock,shared_roots,attempt_binding}.go`、`cmd/pieqi/{sandbox_transport_wiring,sandbox_wiring}.go`、`internal/core/{sandbox_transport_wiring,sandbox_prod_wiring,sandbox_lifecycle,sandbox_task_fs}.go`、`internal/agent/acp_fs_sandbox.go`、`internal/sandbox/token_facts*.go`、`sandboxd/doctor/` 均存在；`go test ./cmd/pieqi` 需 `web/dist`（`web/embed.go` `//go:embed all:dist`）与台账 2.6 备注一致 | 一致 |
| Onepage 结论「完成 Phase 0–3 交付/门禁记录」 | 台账 `sandbox-mvp-progress.md:31` 3.2 真机端到端仍为 `blocked`，`:32/:33` 3.3/3.4 仍 `pending`，`:42-46` G3 `PARTIAL / blocked-to-3.2`、G4/G5/G6 `PARTIAL`、G7 `pending` | **与台账状态口径不一致（必须修复）** |

### 三、3.3 交付判定（C）

- 五类主题覆盖：传输接口（ADR-0027:8、:10）、布局（:11、:13）、安全边界（:9、:11、:12、:13）、认证配置边界（:11、:12、:13 `auth/models/settings` 只读、`gitconfig*`）、Transport 接口（:8、:10）均已覆盖，且未改动 ADR-0026。
- 未做真机项总体表述诚实（ADR-0027:19 明确「未在 3.2 期间独立重复执行……留待」，:20 `-race` 挂起），但遗留指引指向不存在的文件名（与台账 3.4 挂账口径矛盾），且 onepage:3 的「完成 Phase 0–3」与台账 PARTIAL/pending 口径不符。
- 未在 6d427e3 中看到「memory 记录」及台账 3.3 行更新（台账 `:32` 仍 `pending`）；按监督约定台账由协调者审计后补齐，列为观察项，不单独构成 REJECT。

### 四、必须修复项

1. `docs/adr/0027-sandbox-mvp-transport-and-boundary.md:19`、`docs/notes/sandbox-mvp-v6-onepage.md:13`：两处引用不存在的 `docs/notes/sandbox-mvp-leftovers.md`；应改为指向台账现行口径（`docs/notes/sandbox-mvp-progress.md` 3.2 行的「挂 3.4/后续」，或改为「留待 3.4 建立遗留清单」），使遗留指引真实存在且与台账一致。
2. `docs/notes/sandbox-mvp-v6-onepage.md:3`：结论「完成 Phase 0–3 交付/门禁记录」与台账 `docs/notes/sandbox-mvp-progress.md:31-33,42-46`（3.2 真机端到端 blocked、3.3/3.4 pending、G3 PARTIAL/blocked、G4-G6 PARTIAL、G7 pending）不一致；应改为与台账一致的范围表述（如 Phase 0–2 已 PASS，Phase 3 中 3.1/3.2 前置/3.2 方案 B 已 PASS，其余真机门与 3.4 挂账）。

### 五、非阻塞观察项

1. `docs/adr/0027-sandbox-mvp-transport-and-boundary.md:9` 写沙箱 SID `FR`；源码 `BuildSDDL` 生成 `GR`（`internal/sandbox/pipe/server.go:211`），Windows 建管道后 DACL 实测归一为 `FR`（`internal/sandbox/pipe/server_windows_test.go:241-246`），效果表述成立，建议精确为「SDDL 授 GR、实际 DACL 归一 FR」。
2. 工作树存在旧未跟踪目录 `.tmp-g3c-optin-run/`（非本提交产生）；`web/dist/` 为前端产物目录（已在忽略范围），`cmd/pieqi` 测试依赖其存在与台账 2.6 备注一致。
3. 台账 `docs/notes/sandbox-mvp-progress.md:32` 3.3 行仍 `pending`、`:7` 仍写「3.3/3.4 进行中」；3.3 计划要求的 memory 记录亦未见落盘，按监督/协调约定由协调者在审计后补齐（若计划将该记录视为硬性交付，则须补齐后再验收）。
4. `docs/adr/0026-task-sandbox-and-workspace-isolation.md:3` 状态仍为「提案（Proposed）」，而 ADR-0027 标注「Accepted（MVP 范围）」并承接 0026；0026 冻结内容按计划未改，仅记录两 ADR 状态差异供后续收口确认。

### 六、裁决

- **裁决：REJECT（2026-12-19，任务 3.3 文档交付 commit 6d427e3）。**
- 依据：范围干净（仅两份文档、ADR-0026 零改动、无 push/代码/配置/探针/scratch），ADR-0027 五类主题与代码主体一致；但存在两项文档硬性事实缺陷：① 两处遗留指引指向仓库中不存在的 `docs/notes/sandbox-mvp-leftovers.md`，与台账「挂 3.4」不一致；② onepage 结论宣称「完成 Phase 0–3 交付/门禁记录」而台账仍为 3.2 真机端到端 blocked、G3 PARTIAL/blocked、G4–G6 PARTIAL、G7 pending、3.3/3.4 pending。必须修复上述两处并重新提交（补台账/memory 与 `git diff` 说明）后复审。

## 2026-12-19 任务 3.3 文档复审（6d427e3 + bea5139）

审计对象：`bea5139` `docs(sandbox): 修正 3.3 文档事实口径与遗留指引`（修复首审 REJECT 对 `6d427e3`）；分支 `sandbox-mvp/mvp`。只读审计，除本段追加外未改任何文件、未执行 git 写操作。

### 一、提交范围与无 push（A）

```bash
$ git status --short
?? .tmp-g3c-optin-run/
$ git branch --show-current
sandbox-mvp/mvp
$ git show --stat bea5139
 .../adr/0027-sandbox-mvp-transport-and-boundary.md |  4 +-
 docs/notes/sandbox-mvp-supervision.md              | 64 ++++++++++++++++++++++
 docs/notes/sandbox-mvp-v6-onepage.md               |  4 +-
 3 files changed, 68 insertions(+), 4 deletions(-)
$ git diff --name-status 6d427e3 bea5139
M	docs/adr/0027-sandbox-mvp-transport-and-boundary.md
M	docs/notes/sandbox-mvp-supervision.md
M	docs/notes/sandbox-mvp-v6-onepage.md
$ git branch -r --contains bea5139
（无输出）
$ git rev-parse --abbrev-ref --symbolic-full-name @{u}
fatal: no upstream configured for branch 'sandbox-mvp/mvp'
$ git status --short --untracked-files=all | head -14
?? .tmp-g3c-optin-run/data/sandbox/audit/sandbox_audit.db
... （仅旧未跟踪 scratch 目录 .tmp-g3c-optin-run/，非本次提交）
```

- bea5139 仅改 2 份文档 + 追加首审监督记录，无代码/配置/探针/scratch 入库；工作树唯一未跟踪项为旧 `.tmp-g3c-optin-run/`（首审时已存在）；分支无上游、远端无包含 bea5139 的 ref，未 push。

### 二、首审必须修复项复核（B）

1. **遗留指引指向不存在的 leftovers 文件**（已修）：
   - `docs/adr/0027-sandbox-mvp-transport-and-boundary.md:19`：改为「……列为 3.4 遗留（见台账 3.4 行，3.4 落地时建立 leftovers 清单）」——不再给不存在的文件路径，且与台账 `docs/notes/sandbox-mvp-progress.md:33`（3.4 遗留 pending）、`:30`/`:31`「见 3.4 挂账」「挂 3.4/后续」一致。
   - `docs/notes/sandbox-mvp-v6-onepage.md:13`：改为「明确遗留：3.4 行挂账（8–10 并发压测、宿主 ACP SDK 集成、sandboxd Exec 替换 transport、auth 短期凭据、-race 环境、3.2 计划项中本次未独立重复执行的真机复验等；3.4 落地时建立 leftovers 清单）」——不引用死路径（允许的「3.4 落地时建立」措辞）。
   - 核查：
     ```bash
     $ git grep -n "sandbox-mvp-leftovers.md" -- docs/adr docs/notes/sandbox-mvp-v6-onepage.md docs/notes/sandbox-mvp-progress.md
     rc=1
     $ git grep -n "leftovers" -- docs/
     （仅命中 ADR-0027:19 / onepage:13 的「3.4 落地时建立 leftovers 清单」及 supervision 审计记录中的历史引用，无死路径引用）
     $ ls docs/notes/sandbox-mvp-leftovers.md
     ls: cannot access 'docs/notes/sandbox-mvp-leftovers.md': No such file or directory
     ```
     ADR-0027:19 与 onepage:13 已无 `sandbox-mvp-leftovers.md` 路径引用；文件不存在不再被指向为现状。

2. **onepage 结论 overclaim**（已修）：
   - 旧 `6d427e3` onepage:3：「完成 Phase 0–3 交付/门禁记录」。
   - 新 `bea5139` `docs/notes/sandbox-mvp-v6-onepage.md:3`：「Phase 0–2 已 PASS，Phase 3 已完成 3.1/3.2 前置/3.2 方案 B 状态写根与探针/3.3 文档，3.2 计划项中未在本次独立重跑的真机复验与 3.4 遗留/Phase 3 门禁待完成（台账状态为准）」。
   - 与台账 `docs/notes/sandbox-mvp-progress.md` 对照：`:7`「Phase 1 与 Phase 2 已 PASS；Phase 3：3.1 PASS，3.2 前置 ef1db3d PASS，3.2 方案 B … PASS，3.3/3.4 进行中」；`:31` 3.2 真机端到端 blocked（历史，已由方案 B 落地替换，余项挂 3.4/后续）；`:32` 3.3 pending、`:33` 3.4 pending；`:42-46` G3 `PARTIAL / blocked-to-3.2`、G4/G5/G6 `PARTIAL`、G7 `pending`。新表述不再宣称完成 Phase 3 门禁，明确「Phase 3 门禁待完成」「台账状态为准」，与台账口径一致。

3. **沙箱 SID FR/GR 表述**（已精确）：
   - 新 `docs/adr/0027-sandbox-mvp-transport-and-boundary.md:9`：「SDDL 宿主用户 `FA` + 沙箱 SID `FR`（`BuildSDDL` 输出 `GR`，实际 DACL 归一为只读 FR）」。
   - 源码 `internal/sandbox/pipe/server.go:199-211`：`return fmt.Sprintf("D:P(A;;FA;;;BA)(A;;FA;;;%s)(A;;GR;;;%s)", user, sandbox), nil`（输出 GR）。
   - 测试 `internal/sandbox/pipe/server_windows_test.go:241-246`：「Windows 会把 ACE 中的 GENERIC_READ 归一为文件只读掩码 FR（等价 GR）；关键是沙箱 SID 存在且不是 FA/GA 全权」，断言接受 `(A;;FR;;;<sandbox>)` 或 `(A;;GR;;;<sandbox>)`。
   - 结论：ADR 表述与源码/实测一致，准确。

### 三、五类主题覆盖与路径/命令有效性（C）

- 五类主题在 ADR-0027 均覆盖：传输接口（`:8` Transport/HalfCloser/Close/Kill/Wait + 默认 LocalStdioTransport、`:10` 生产 TransportFactory 分派）、布局（`:11` LeasePlan/8+5 deny overlay/共享 git roots/同仓锁/终态销毁、`:13` 方案 B 私有根写面与只读边界）、安全边界（`:9` OUTBOUND 单实例/PIPE_REJECT_REMOTE_CLIENTS/身份与创建时间校验/overlapped+CancelIoEx/KillTree、`:11`、`:12` ACP 回调 SandboxFS fail-closed + CheckRead + SecretDeny、`:13`）、认证配置边界（`:13` 仅 `home/.codebuddy/projects`、`tmp` 可写，auth/models/settings 与 `gitconfig*` 等只读，凭据值不落日志；`:10` 配置/租约/身份缺失 fail-closed）、Transport 接口（`:8` 接口定义、`:10` 生产接线）。ADR-0026 未被 bea5139 改动。
- 路径核查（均存在）：
  ```bash
  $ ls -d internal/agent/transport internal/sandbox/pipe sandboxd/doctor internal/sandbox/lease_plan.go internal/sandbox/write_overlay.go internal/sandbox/shared_roots.go internal/sandbox/repo_session_lock.go internal/sandbox/attempt_binding.go internal/core/sandbox_lifecycle.go internal/core/sandbox_task_fs.go internal/agent/acp_fs_sandbox.go
  （全部列出，exit=0）
  $ ls cmd/pieqi/sandbox_transport_wiring.go cmd/pieqi/sandbox_wiring.go internal/core/sandbox_transport_wiring.go internal/core/sandbox_prod_wiring.go docs/notes/sandbox-mvp-option-b-write-roots.md
  （全部列出）
  $ ls internal/sandbox/token_facts*.go
  internal/sandbox/token_facts.go
  internal/sandbox/token_facts_other.go
  internal/sandbox/token_facts_windows.go
  internal/sandbox/token_facts_windows_test.go
  ```
- onepage:12 验证命令指向包均已存在；`go test ./cmd/pieqi` 需 `web/dist` 的注记与台账 2.6/3.1 记录一致。

### 四、非阻塞观察项

1. 台账 `docs/notes/sandbox-mvp-progress.md:32` 3.3 行仍为 `pending`（`—` 证据/裁决）、`:7` 仍写「3.3/3.4 进行中」：按协调者约定在复审 PASS 后更新，属收尾项，不构成 REJECT。
2. 工作树旧未跟踪目录 `.tmp-g3c-optin-run/`（含 audit/evidence/isolated-config）不在 bea5139 内，非本次提交产生；如需保持工作树干净可由协调者另行清理。
3. `docs/adr/0026-task-sandbox-and-workspace-isolation.md:3` 仍标「提案（Proposed）」而 ADR-0027 标 Accepted 并承接之；按计划未改 0026，沿用首审观察，不影响本次修复结论。
4. 新 onepage:3 仍写「3.3 文档」已在 Phase 3 完成列表中，与台账 3.3 行更新时序相关（见观察 1）；因标注「台账状态为准」且 3.3 交付本身即本次审计对象，不判 overclaim。

### 五、裁决

- **裁决：PASS（2026-12-19，任务 3.3 文档复审，`6d427e3` + `bea5139`）。**
- 依据：首审两项必须修复均已真实闭环——ADR-0027:19 与 onepage:13 不再引用不存在的 `docs/notes/sandbox-mvp-leftovers.md`，改指台账 3.4 挂账并注明 3.4 落地时建立清单（`git grep` 证实文档无死路径引用）；onepage:3 结论改为 Phase 0–2 PASS、Phase 3 已完成 3.1/3.2 前置/3.2 方案 B/3.3 文档、真机复验与 3.4 遗留及 Phase 3 门禁待完成，与台账 3.2/3.3/3.4 行及 G3–G7 表一致，不再 overclaim；ADR-0027:9 精确说明 `BuildSDDL` 输出 GR、实际 DACL 归一 FR，与 `internal/sandbox/pipe/server.go:211` 及 `server_windows_test.go:241-246` 相符；ADR-0027 仍完整覆盖传输接口/布局/安全边界/认证配置边界/Transport 接口五类主题，所引路径与验证命令有效；提交仅含 2 份文档 + 监督记录，无代码/探针/scratch 入库、无 push。非阻塞项：台账 3.3 行由协调者在 PASS 后补齐、旧未跟踪 `.tmp-g3c-optin-run/` 与 ADR-0026/0027 状态差异沿用既有观察。

## 2026-12-19 任务 3.4 遗留与清理（commit 494ab54）

- 审计对象：`494ab54`（`docs(sandbox): 3.4 遗留清单与清理核验`），分支 `sandbox-mvp/mvp`；只读审计，未删除任何文件。
- 提交范围与分支状态：
  ```bash
  $ git show --stat 494ab54
  docs/notes/sandbox-mvp-leftovers.md | 36 ++++++++++++++++++++++++++++++++++++
  1 file changed, 36 insertions(+)
  $ git show --name-status --format='%h %s' 494ab54
  494ab54 docs(sandbox): 3.4 遗留清单与清理核验
  A	docs/notes/sandbox-mvp-leftovers.md
  $ git diff --name-status a4305d8 494ab54
  A	docs/notes/sandbox-mvp-leftovers.md
  $ git status --short
  ?? .tmp-g3c-optin-run/
  $ git rev-parse --abbrev-ref --symbolic-full-name '@{u}'
  fatal: no upstream configured for branch 'sandbox-mvp/mvp'
  ```
  仅新增 1 份遗留文档，无代码/配置/探针入库；无 upstream/无 push 证据；既有未跟踪 `.tmp-g3c-optin-run/`（含 data/evidence/isolated-config.yaml，均未入库）未清理。
- 计划 3.4 四项覆盖（`docs/notes/sandbox-mvp-leftovers.md:9-12`）：
  - `:9` 8–10 并发压测（仅 5 并发单测/生命周期，3.2 未独立重跑）；
  - `:10` Go 宿主真实 ACP SDK 端到端集成（当前自实现协议/握手）；
  - `:11` `sandboxd Exec` 替换 transport（生产直用 `internal/sandbox/pipe`）；
  - `:12` auth 短期凭据（1.4 宿主 auth 只读副本，随销毁删除，与 ADR-0027:13「销毁整根删除」一致；施行动线为短期/可撤销凭据）。
- 3.2 未独立重跑项表述诚实（`:14-21`）：明确方案 B 真机探针覆盖 `initialize → session/new → prompt`、Write/Read/Bash、permission、只读拒绝与清理无残留，并逐项列出未独立重复的多轮/TTL/孤儿/取消 settle、两布局+需求门、真实 fs-helper 回调与越界/SecretDeny、5 并发/抢占/杀树/背压、多次真机门后 status 对账；与 `docs/notes/sandbox-mvp-progress.md:31`「完整 3.2 计划项…未全部在本次独立重跑，挂 3.4/后续」、`docs/notes/sandbox-mvp-option-b-write-roots.md:23-25`、`docs/notes/sandbox-mvp-v6-onepage.md:3,13`、`docs/adr/0027-sandbox-mvp-transport-and-boundary.md:19` 口径一致，无新过度宣称。
- 清理核验（只读）：
  ```bash
  $ test -e /d/pieqi/data/.mvp-probe && echo EXISTS || echo ABSENT
  ABSENT
  $ ls -la /d/code/go/pieqi-v5/web/dist
  ls: cannot access '/d/code/go/pieqi-v5/web/dist': No such file or directory
  $ git ls-files | grep -E 'zz_3_2|\.mvp-probe|\.tmp-g3c|_probe_tmp|probe\.log' || echo "(no temp probe tracked)"
  (no temp probe tracked)
  $ git status --porcelain=v1 --untracked-files=all | head -30
  （仅 `.tmp-g3c-optin-run/` 下既有文件）
  $ /c/ProgramData/pqsrt/srt-win.exe status | grep -o '"persistent_grants":{[^}]*}'
  "persistent_grants":{"pending":[],"roots":[],"state":"none"}
  $ /c/ProgramData/pqsrt/srt-win.exe status | grep -o '"profile_grant":{[^}]*}'
  "profile_grant":{"state":"none"}
  ```
  `D:/pieqi/data` 下无 `.mvp-probe`；`web/dist` 目录不存在（占位已清）；tracked 临时探针文件为空（仓内既有 probe 命名文件均为正常测试/脚本，非本次临时文件）；srt 状态无持久 grant/roots/profile grant 残留；`.tmp-g3c-optin-run/` 为既有未跟踪目录未入库，符合文档 `:30`、`:36` 诚实记录。
- 非阻塞观察：
  1. `docs/adr/0027-sandbox-mvp-transport-and-boundary.md:19`、`docs/notes/sandbox-mvp-v6-onepage.md:13`、`docs/notes/sandbox-mvp-progress.md:32` 仍写「3.4 落地时建立 leftovers 清单」，未直接链接现已建立的 `docs/notes/sandbox-mvp-leftovers.md`；无死链接、无口径冲突，属可后续润色的时态/指针表述。
  2. `sandbox-mvp-leftovers.md:3` 称汇总「0.1–3.3 审计挂账的非阻塞项」，但「审计挂账（非阻塞）」节（`:23-30`）为代表性汇总，未逐条列入 2.4 台账 `progress.md:25` 仍挂账的部分项目（如 cancel destroyed 入口早退、`SyncHolder` 非原子/rollback 重授失败忽略、API 测试覆盖、`buildSandboxTaskEnv` 用 `DefaultDataRoot`、cleanup 失败不重试等，均仍保留在原台账/supervision 中）。建议后续标注为「非穷尽汇总」或补齐，避免误读为全量清单；不影响四项指定遗留与清理核验结论。
- 必须修复项：无。
- **裁决：PASS（2026-12-19，任务 3.4 遗留与清理，`494ab54`）。** 四项计划遗留均覆盖且无过度宣称，3.2 未独立重跑项表述与台账/ADR/onepage/Option B 笔记一致，scratch/占位/临时探针清理及 `srt-win status` 无残留均经只读实测确认，提交仅 1 份文档、无 push；台账 3.4 行待协调者更新。

## 2026-12-19 Phase 3 全门禁审计

- 审计对象：仓库 `D:/code/go/pieqi-v5`，分支 `sandbox-mvp/mvp`，HEAD `101836d`（`101836dd7cb05da8cc7609d78059496125eb5267`）；范围：Phase 3 全部任务与门禁（3.1 `561f7e7`；3.2 前置 `ef1db3d`；3.2 方案 B `28d4abd`；3.3 `6d427e3`+`bea5139`；3.4 `494ab54`；台账/监督至 `101836d`）。
- 审计模式：全新独立 supervisor，只读审计；未改业务代码/测试、未运行 git 写操作、未启停/访问 3000/3001、未改 `D:/pieqi` 配置；仅向本文件追加本段。`cmd/pieqi` 测试与 `go vet` 期间临时创建被忽略的 `web/dist/index.html` 占位，结束后已删除（最终 `web/dist` 不存在，未提交）。全程未传 `GOTMPDIR`（环境未设置）。

### A. 提交范围、分支与红线

```text
$ git log --oneline 6246ca2..101836d
101836d docs(sandbox): 记录 3.4 审计 PASS 并更新门禁表
494ab54 docs(sandbox): 3.4 遗留清单与清理核验
a4305d8 docs(sandbox): 记录 3.3 文档审计 PASS
bea5139 docs(sandbox): 修正 3.3 文档事实口径与遗留指引
6d427e3 docs(sandbox): 3.3 ADR-0027 与 MVP 收口一页
a1262f3 docs(sandbox): 记录 3.2 方案 B 裁决落地与探针证据
28d4abd feat(sandbox): 3.2 方案 B 私有根状态子目录写根
6246ca2 docs(sandbox): 记录 3.2 前置传输接线审计 PASS（ef1db3d）
ef1db3d feat(sandbox): 3.2 前置接入沙箱 ACP 传输工厂
b7f8e52 docs(sandbox): 同步 scratch 清理后的台账表述
c84771e docs(sandbox): 记录 3.2 真机探针 BLOCKED 待架构裁决
2e95f2e docs(sandbox): 记录 3.1 审计 PASS（561f7e7）
b923ab5 docs(sandbox): 记录 3.1 实现提交待审计
561f7e7 test(sandbox): 3.1 补齐 transport 并发契约并同步 staging 测试

$ git status --short
?? .tmp-g3c-optin-run/

$ git branch --show-current
sandbox-mvp/mvp

$ git rev-parse --abbrev-ref --symbolic-full-name '@{u}'
fatal: no upstream configured for branch 'sandbox-mvp/mvp'

$ git branch -r --contains 101836d
（无输出）

$ git for-each-ref --contains 101836d --format='%(refname)' refs/heads refs/remotes
refs/heads/sandbox-mvp/mvp

$ git ls-files | grep -c '\.tmp-g3c-optin-run' || true
0

$ git log --all --oneline -- '.tmp-g3c-optin-run'
（无输出）

$ git show --stat --oneline 561f7e7
 cmd/pieqi/staging_test.go               | 170 ++++++++++++++------------------
 internal/agent/transport/local_test.go  |  44 +++++++++
 internal/sandbox/pipe/transport_test.go |  47 +++++++++
 3 files changed, 164 insertions(+), 97 deletions(-)

$ git diff --name-only 28d4abd^ 28d4abd
cmd/pieqi/sandbox_transport_wiring_test.go
cmd/pieqi/sandbox_wiring.go
internal/core/sandbox_transport_wiring_test.go
internal/sandbox/state_write_roots.go
internal/sandbox/state_write_roots_test.go

$ git diff 6246ca2 101836d -- internal/sandbox/env.go internal/sandbox/lease_plan.go internal/sandbox/shared_roots.go | wc -l
0

$ git diff 6246ca2 101836d --stat -- internal/sandbox/env.go internal/sandbox/lease_plan.go internal/sandbox/shared_roots.go internal/sandbox/write_overlay.go internal/agent internal/core internal/sandbox/pipe
 internal/core/sandbox_transport_wiring_test.go | 105 +++++++++++++++++++++++++
 1 file changed, 105 insertions(+)

$ test -e /d/pieqi/data/.mvp-probe && echo EXISTS || echo ABSENT
ABSENT

$ test -e web/dist && echo EXISTS || echo ABSENT
ABSENT

$ /c/ProgramData/pqsrt/srt-win.exe status | grep -oE '"persistent_grants":\{[^}]*\}|"profile_grant":\{[^}]*\}'
"persistent_grants":{"pending":[],"roots":[],"state":"none"}
"profile_grant":{"state":"none"}
```

- 各提交范围与预期一致：3.1 仅 3 个测试文件；3.2 前置仅 9 个接线/测试文件；3.2 方案 B 仅 5 个代码/测试文件；3.3 仅 ADR/onepage/监督记录；3.4 仅 leftovers；台账/监督提交仅改 docs。无 `.tmp-g3c-optin-run/`、探针、scratch、配置、服务改动入库。
- 方案 B 红线复核：`internal/sandbox/state_write_roots.go:26-29` 允许清单仅 `home/.codebuddy/projects` 与 `tmp`；`cmd/pieqi/sandbox_wiring.go:255-269,372` 将 worktree + 两状态目录注入 `LeaseWriteRoots`；未把整个 `TaskPrivateRoot`、auth/models/settings/gitconfig 纳入写根。`env.go`/`lease_plan.go`/`shared_roots.go` 在 `6246ca2..101836d` 零 diff。分支无 upstream、远端无包含提交的 ref，未 push。
- 工作树残留说明：`.tmp-g3c-optin-run/` 为 2026-12-17 既有未跟踪目录（`find` 时间戳 10:00，早于本 Phase 3），未入库；`docs/notes/sandbox-mvp-leftovers.md:30,36` 已诚实记录。清理核验 `D:/pieqi/data/.mvp-probe` 不存在、`web/dist` 最终不存在、`srt-win status` persistent/profile 均为 none，与台账 3.4/G7 一致。

### B. 门禁与证据一致性核对

- **可接受部分**：3.2 前置（`ef1db3d`）与方案 B（`28d4abd`）的提交范围、fail-closed 接线、写根最小化与测试证据与监督记录一致；3.3 文档复审已修复死路径引用与 overclaim；3.4 leftovers 覆盖计划四项（8–10 并发压测、Go 宿主真实 ACP SDK、sandboxd Exec、auth 短期凭据）与 3.2 未独立重跑项（多轮/取消 settle/TTL/孤儿、两布局+需求门、真实 fs-helper 回调/越界/SecretDeny、5 并发/抢占/杀树/大输出背压、status 对账）。按用户 2026-12-19 指示（方案 B 探针 PASS 后继续 3.3/3.4/Phase 3 门禁），**「MVP 范围 PASS + leftovers 明确挂账」这一框架本身可接受**，不把未独立重跑项视为未挂账硬缺口；但证据表述必须与实际执行/日志一致（见下）。
- **必须修复 1（G1/3.1 并发契约不稳定）**：`561f7e7` 新增的 `TestLocalTransport_CloseKillWaitConcurrentIdempotent` 存在可复现偶发失败（见 C 节原始输出）：并发 Close 关闭 stdin 使 helper 退出（`internal/agent/transport/local_test.go:31-34` helper 读到 EOF 即返回），并发 Kill 调用 `Process.Kill()` 时 Windows 返回 `TerminateProcess: Access is denied.`，`internal/agent/transport/local.go:146-156` 仅忽略 `os.ErrProcessDone`，故 `Kill[0]` 非 nil，测试在 `local_test.go:224` 失败。该测试 50 次压测失败 2 次（另有单次 `-count=1` 失败），与台账 3.1 行「新增 ... 并发幂等单测」PASS、G1 行「幂等/并发安全」PASS 及监督记录「-count=10 10/10 PASS」不一致；G1 当前不能视为稳定通过。必须修复 `LocalStdioTransport.Kill` 的并发/进程已退出竞态（或将测试改为确定性断言并证明产品语义满足契约），并以 `-count=50` 复验全绿。
- **必须修复 2（方案 B 探针证据口径不符）**：台账与文档把「Bash 工具返回 `PROBE_TOOL_OK`」「只读副本内容不变」写成已证事实——`docs/notes/sandbox-mvp-progress.md:30,42,43,111,118`、`docs/notes/sandbox-mvp-option-b-write-roots.md:9,23,24`、`docs/notes/sandbox-mvp-leftovers.md:16,29`、`docs/notes/sandbox-mvp-v6-onepage.md:11`、`docs/adr/0027-sandbox-mvp-transport-and-boundary.md:19` 及提交 `28d4abd` message；但监督记录 3.2 方案 B 审计明确记载：`optb-final.log` 中 `grep -in "bash"` 无输出、仅直接佐证 ACP Write/Read 与 `srt-win exec` 边界检查，且无「只读文件内容不变」的哈希/字节比对行（本文件 `:2530`、`:2587`），并明确提示这两项「不应直接归因于本日志」。当前 scratch 已删（`D:/pieqi/data/.mvp-probe` ABSENT），台账所称「另有工具运行 PASS 记录」在仓库/监督记录中无对应证据可复核。必须二选一：保留/补充可复核的 Bash 工具与只读文件内容比对证据，或统一更正台账/ADR/onepage/leftovers/option-b 与 G3/G4 行，仅陈述日志可证内容（Write/Read 工具、permission 放行、只读写入被拒），将 Bash 工具与「内容不变」标为未独立验证/挂账；不得继续以未证实结论作为 G3/G4 证据。
- **必须修复 3（台账证据陈旧）**：`docs/notes/sandbox-mvp-progress.md:39` G0「最近验证证据」仍写 Phase 2 的「cmd/pieqi 5 项 staging 失败为基线既有」，而 3.1 已对齐 `staging_test.go` 并称全量 PASS；本次独立复跑 `cmd/pieqi` 定向也通过。应更新为 Phase 3 独立复跑证据（非沙箱 agent/sandbox/core/cmd 定向/vet 结果），避免与 3.1 行自相矛盾。
- **其余口径**：3.3/3.4 行状态与监督记录一致；G2（pipe 50 次并发压测通过）、G5/G6（MVP 范围+leftovers）、G7（清理实测）证据链基本一致；ADR-0026 仍为 Proposed、`.tmp-g3c-optin-run/` 未清理、leftovers 为代表性汇总等沿用既有非阻塞观察。

### C. 独立复跑命令、exit 与原始输出摘录

```text
$ go test ./internal/sandbox/... -count=1
ok      pieqi/internal/sandbox        16.391s
ok      pieqi/internal/sandbox/pipe   2.737s
EXIT=0 elapsed=18s

$ go test ./internal/core -run 'TestSandbox' -count=1
ok      pieqi/internal/core   29.147s
EXIT=0 elapsed=32s

$ go test ./internal/agent/... -count=1
ok      pieqi/internal/agent            14.827s
ok      pieqi/internal/agent/claude     3.696s
ok      pieqi/internal/agent/claude/bridge 3.006s
ok      pieqi/internal/agent/transport  1.976s
EXIT=0 elapsed=18s

$ go test ./internal/agent/transport -count=1
--- FAIL: TestLocalTransport_CloseKillWaitConcurrentIdempotent (0.04s)
    local_test.go:224: Kill[0]=TerminateProcess: Access is denied.
FAIL
FAIL    pieqi/internal/agent/transport    2.075s
RC=1

$ for i in 1 2 3 4 5; do go test ./internal/agent/transport -count=1; done
5 次均 ok pieqi/internal/agent/transport（约 2.10-2.27s），EXIT=0

$ go test ./internal/agent/transport -run '^TestLocalTransport_CloseKillWaitConcurrentIdempotent$' -count=50
--- FAIL: TestLocalTransport_CloseKillWaitConcurrentIdempotent (0.04s)
    local_test.go:224: Kill[0]=TerminateProcess: Access is denied.
--- FAIL: TestLocalTransport_CloseKillWaitConcurrentIdempotent (0.04s)
    local_test.go:224: Kill[0]=TerminateProcess: Access is denied.
FAIL
FAIL    pieqi/internal/agent/transport    4.173s
EXIT=1 elapsed=6s

$ go test ./internal/sandbox/pipe -run '^TestSandboxTransport_CloseKillWaitConcurrentIdempotent$' -count=50
ok      pieqi/internal/sandbox/pipe   1.640s
EXIT=0 elapsed=4s

# 临时创建被 .gitignore 忽略的 web/dist/index.html 占位后：
$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer|TestSandboxTransportFactoryFor' -count=1 -v
--- PASS: TestSandboxTransportFactoryFor_DisabledReturnsNil (0.00s)
--- PASS: TestSandboxTransportFactoryFor_Dispatch (0.11s)
--- PASS: TestAssembleSandboxRuntimeForServer_TransportWiring (0.12s)
--- PASS: TestAssembleSandboxRuntimeForServer_HostUserSIDFailClosed (0.07s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledNoSideEffects (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSIDFailClosed (0.06s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSecretDenyConfigUnconfigured (0.05s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledIgnoresSecretDenyConfig (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_BuildsSecretPolicyFromConfig (0.05s)
--- PASS: TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv (0.44s，5 子用例全 PASS)
PASS
ok      pieqi/cmd/pieqi 1.397s
EXIT=0 elapsed=7s

$ go vet ./internal/sandbox/... ./internal/core ./cmd/pieqi
（无输出）
VET_EXIT=0 elapsed=2s
# 注：不创建 web/dist 占位时 go vet 报 web/embed.go:7:12: pattern all:dist: no matching files found（VET_EXIT=1）；占位创建后通过，结束后已删除。

$ go env CGO_ENABLED
0
# -race 仍受本机无 gcc/cgo 限制，沿用台账/leftovers 环境遗留。
```

### D. 发现项与裁决

- **必须修复项**：
  1. 修复 `LocalStdioTransport.Kill` 在并发 `Close` 使子进程退出时的竞态（`internal/agent/transport/local.go:146-156` / `local_test.go:224`），使 `TestLocalTransport_CloseKillWaitConcurrentIdempotent` 确定性通过，并复跑 `-count=50` 与 `./internal/agent/... -count=1`；同步更新 3.1/G1 证据。
  2. 修正方案 B 探针证据口径（台账/G3/G4/ADR-0027/onepage/leftovers/option-b 笔记）：删除或降级无日志支撑的「Bash 工具 `PROBE_TOOL_OK`」「只读副本内容不变」断言，或补充可复核证据；「另有工具运行 PASS 记录」需有落盘依据。
  3. 更新 G0 最近验证证据，去掉与 3.1 修复后事实矛盾的 Phase 2 5 项 staging 失败表述。
- **非阻塞观察**：`.tmp-g3c-optin-run/` 为既有未跟踪目录（未入库，leftovers 已记）；ADR-0026 状态仍 Proposed；leftovers 为代表性汇总；`state_write_roots_test.go:41-44` 只读排除断言偏弱；`sandboxTaskLeaseWriteRoots` 先预建状态目录再校验空 worktree；`cmd/pieqi` 测试/vet 依赖 `web/dist` 占位；`-race` 无 cgo/gcc 环境。
- **裁决：REJECT（2026-12-19 Phase 3 全门禁审计，HEAD `101836d`）。**
- 依据：提交范围、分支/无 push、红线、方案 B 最小写面、清理状态与大部分测试（sandbox/core/agent 全量一次、cmd 定向、vet）均通过；但存在两项实质性阻塞：① 3.1 新增的 Local transport 并发幂等测试可复现偶发失败（50 次失败 2 次，`Kill[0]=TerminateProcess: Access is denied.`），G1/3.1 PASS 不成立；② 方案 B 探针的 Bash 工具与只读内容不变断言与监督记录所载日志事实不符且无补充证据，G3/G4 证据口径不实。须按上述必须修复项修复并重新提交审计（含 `-count=50` 复验与文档口径更正）后方可判定 Phase 3 门禁 PASS。本次审计未修改代码/测试/台账，仅追加本段。

## 2026-12-19 Phase 3 全门禁复审

- 审计对象：仓库 `D:/code/go/pieqi-v5`，分支 `sandbox-mvp/mvp`，HEAD `d2036d0`（`d2036d0ca3bdc6136eea068a4e09ea332a1e4d71`）；复审提交 `dfc1ff7`、`d2036d0`，针对首轮 Phase 3 REJECT 的 3 项必须修复逐项复核。
- 审计模式：全新独立 supervisor，只读审计；未改业务代码/测试、未运行 git 写操作；仅向本文件追加本段。`cmd/pieqi` 定向与 `go vet` 期间临时创建被 `.gitignore` 忽略的 `web/dist/index.html` 占位，结束后已删除（未提交）。

### A. 提交范围、分支与无 push

```text
$ git log --oneline 101836d..HEAD
d2036d0 docs(sandbox): 校正 Phase 3 探针证据口径与 G0 记录
dfc1ff7 fix(agent): 修复 LocalTransport 并发 Kill 与退出竞态

$ git show --stat dfc1ff7
 internal/agent/transport/local.go              |  5 ++++-
 internal/agent/transport/local_kill_other.go   | 12 ++++++++++++
 internal/agent/transport/local_kill_windows.go | 16 ++++++++++++++++
 3 files changed, 32 insertions(+), 1 deletion(-)

$ git show --stat d2036d0
 docs/adr/0027-sandbox-mvp-transport-and-boundary.md |   2 +-
 docs/notes/sandbox-mvp-leftovers.md                |   4 +-
 docs/notes/sandbox-mvp-option-b-write-roots.md     |   6 +-
 docs/notes/sandbox-mvp-progress.md                 |  12 +-
 docs/notes/sandbox-mvp-supervision.md              | 166 +++++++++++++++++++++
 docs/notes/sandbox-mvp-v6-onepage.md               |   2 +-
 6 files changed, 179 insertions(+), 13 deletions(-)

$ git diff --name-only 101836d..HEAD
docs/adr/0027-sandbox-mvp-transport-and-boundary.md
docs/notes/sandbox-mvp-leftovers.md
docs/notes/sandbox-mvp-option-b-write-roots.md
docs/notes/sandbox-mvp-progress.md
docs/notes/sandbox-mvp-supervision.md
docs/notes/sandbox-mvp-v6-onepage.md
internal/agent/transport/local.go
internal/agent/transport/local_kill_other.go
internal/agent/transport/local_kill_windows.go

$ git status --short
?? .tmp-g3c-optin-run/

$ git rev-parse --abbrev-ref --symbolic-full-name '@{u}'
fatal: no upstream configured for branch 'sandbox-mvp/mvp'

$ git branch -r --contains HEAD
（无输出；remote_branch_exit=0）

$ git for-each-ref --contains HEAD --format='%(refname)' refs/heads refs/remotes
refs/heads/sandbox-mvp/mvp

$ git ls-files | grep -c '\.tmp-g3c-optin-run' || true
0

$ git log --all --oneline -- '.tmp-g3c-optin-run' | head -5
（无输出）
```

- 两提交范围仅：`dfc1ff7` 改 3 个 LocalTransport 文件（含 2 个平台 build-tag 文件）；`d2036d0` 仅改 5 处文档 + 监督记录；无探针/scratch/配置/服务改动入库。`.tmp-g3c-optin-run/` 未跟踪、未入库；远端 ref 无包含 HEAD 的分支，无 push。
### B. 三项 REJECT 必须修复逐项闭环

1. **LocalTransport 并发 Kill 竞态（`dfc1ff7`）**
   - 语义核对：`internal/agent/transport/local.go:149-159` 保留 `killOnce` + `t.Wait()` 同步确认退出；仅在 `Process.Kill()` 返回 `benignKillError(err)` 时视为幂等成功，其他错误仍写入 `t.killErr` 返回。`internal/agent/transport/local_kill_windows.go:14-16`（`//go:build windows`）仅将 `os.ErrProcessDone` 与 `syscall.ERROR_ACCESS_DENIED` 判为 benign；`internal/agent/transport/local_kill_other.go:10-12`（`//go:build !windows`）仅 `os.ErrProcessDone`。并发 Close/Kill/Wait 幂等与 Wait 缓存语义未变。
   - 独立复跑（共 2 轮 × 50 = 100 次，0 失败）：

```text
$ go test ./internal/agent/transport -run '^TestLocalTransport_CloseKillWaitConcurrentIdempotent$' -count=50
ok  	pieqi/internal/agent/transport	4.292s
EXIT=0 elapsed=5.665s

$ go test ./internal/agent/transport -run '^TestLocalTransport_CloseKillWaitConcurrentIdempotent$' -count=50
ok  	pieqi/internal/agent/transport	4.346s
EXTRA_EXIT=0 elapsed=5.660s

$ go test ./internal/agent/transport -count=1
ok  	pieqi/internal/agent/transport	2.103s
TRANSPORT_EXIT=0
```

   - 首轮 REJECT 记录的 `Kill[0]=TerminateProcess: Access is denied.`（`-count=50` 失败 2 次）未再复现。非阻塞观察：Windows 分支对 `ERROR_ACCESS_DENIED` 为无条件归为 benign，未能从错误值本身区分「已退出竞态」与假设的「真实权限拒绝」；在本类型只杀自建子进程的范围内该错误对应 TerminateProcess 已退出竞态，真实其他失败仍会报错，可接受并留作观察。

2. **方案 B 探针证据口径与五处文档一致（`d2036d0`）**
   - `docs/notes/sandbox-mvp-progress.md:30`：3.2 方案 B 行改为「内容未变为探针程序断言，日志未单列」「最终日志…含 initialize/session/new/prompt + Write/Read + EXEC_CHECK」「Bash 工具在前一探针迭代观测通过但未留存日志」；`:111`、`:118` 审计记录/探针小节同步收敛；`:42` G3 与 `:43` G4 均不再把 Bash/内容哈希写成最终日志证据。
   - `docs/notes/sandbox-mvp-option-b-write-roots.md:9`、`:23`、`:24`：最终日志仅 `OPEN_OK`/`PROMPT_ERR=<nil>`/Write/Read `PROBE_OPTION_B_OK`/permission `Write` 放行与 `EXEC_CHECK ...` 写入边界；明确 Bash（`echo PROBE_TOOL_OK`）为前一迭代观测通过未留存日志、不列为最终日志证据；内容未变为程序内断言、日志未单列字节比对。
   - `docs/notes/sandbox-mvp-leftovers.md:16`、`:29`：明确 Bash 另一迭代未留日志、只读内容不变为程序断言未日志化，并挂入非阻塞审计挂账。
   - `docs/notes/sandbox-mvp-v6-onepage.md:11`、`docs/adr/0027-sandbox-mvp-transport-and-boundary.md:19`：同一口径（最终日志 Write/Read + 边界 + permission；Bash 未留日志；内容不变为程序断言）。
   - 交叉检索：

```text
$ grep -rn -E '另有工具运行 PASS|Write/Read/Bash 工具|Bash 工具返回|PROBE_TOOL_OK|只读副本写入被拒且内容未变|内容不变' docs/adr/0027-sandbox-mvp-transport-and-boundary.md docs/notes/sandbox-mvp-progress.md docs/notes/sandbox-mvp-option-b-write-roots.md docs/notes/sandbox-mvp-leftovers.md docs/notes/sandbox-mvp-v6-onepage.md
（仅命中已限定口径行：progress.md:43、option-b:23、leftovers:16、onepage:11；无未限定的「另有工具运行 PASS」或「Bash 返回 PROBE_TOOL_OK 为最终日志」表述）
```

3. **G0 记录更新（`d2036d0`）**
   - `docs/notes/sandbox-mvp-progress.md:39`：G0 已改为「PASS（2026-12-19 Phase 3 复核）」，注明 3.1 已将 `cmd/pieqi/staging_test.go` 对齐 `<dataRoot>/bin` 约定、`go test ./cmd/pieqi -count=1` 78.232s PASS、保留「需 `web/dist` 占位或前端构建，占位不入库」说明，并记录 Phase 3 LocalTransport 并发 Kill 竞态已修且 `-count=50` 通过；不再保留 Phase 2 的「5 项 staging 失败为基线既有」陈旧表述。

4. **G3–G7 与 leftovers 挂账一致性**
   - `docs/notes/sandbox-mvp-progress.md:42-45`：G3–G6 均为 `PASS（MVP 范围；附 leftovers 复验项）`，G7（`:46`）为 PASS（清理实测）；G3/G4 已按第 2 项口径降级，未宣称日志含 Bash/内容哈希。
   - `docs/notes/sandbox-mvp-leftovers.md:5-12` 覆盖计划四项（8–10 并发压测、Go 宿主真实 ACP SDK、sandboxd Exec 替换 transport、auth 短期凭据）；`:14-21` 覆盖多轮/取消 settle/TTL/孤儿、两布局+需求门+真实 fs-helper 回调/SecretDeny、5 并发/抢占/杀树/大输出背压、status 对账；`:23-30` 覆盖 Bash 未留日志、内容不变仅断言等挂账。逐项对照 G3–G7 无未挂账硬缺口。
### C. 独立复跑 Phase 3 相关命令与原始输出

```text
$ go test ./internal/sandbox/... -count=1
ok  	pieqi/internal/sandbox	16.976s
ok  	pieqi/internal/sandbox/pipe	1.483s
SANDBOX_EXIT=0 elapsed=24.408s

$ go test ./internal/core -run 'TestSandbox' -count=1
ok  	pieqi/internal/core	29.699s
CORE_EXIT=0 elapsed=42.732s

$ go test ./internal/agent/... -count=1
ok  	pieqi/internal/agent	14.016s
ok  	pieqi/internal/agent/claude	2.317s
ok  	pieqi/internal/agent/claude/bridge	2.093s
ok  	pieqi/internal/agent/transport	0.782s
AGENT_EXIT=0 elapsed=19.852s

$ git check-ignore -v web/dist/index.html
.gitignore:5:web/dist/	web/dist/index.html

# 临时创建被忽略的 web/dist/index.html 占位后：
$ go vet ./internal/sandbox/... ./internal/core ./cmd/pieqi ./internal/agent/transport
（无输出）
VET_EXIT=0 elapsed=7.043s

$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer|TestSandboxTransportFactoryFor' -count=1 -v
--- PASS: TestSandboxTransportFactoryFor_DisabledReturnsNil (0.00s)
--- PASS: TestSandboxTransportFactoryFor_Dispatch (0.10s)
--- PASS: TestAssembleSandboxRuntimeForServer_TransportWiring (0.10s)
--- PASS: TestAssembleSandboxRuntimeForServer_HostUserSIDFailClosed (0.07s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledNoSideEffects (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSIDFailClosed (0.04s)
--- PASS: TestAssembleSandboxRuntimeForServer_MissingSecretDenyConfigUnconfigured (0.06s)
--- PASS: TestAssembleSandboxRuntimeForServer_DisabledIgnoresSecretDenyConfig (0.00s)
--- PASS: TestAssembleSandboxRuntimeForServer_BuildsSecretPolicyFromConfig (0.06s)
--- PASS: TestAssembleSandboxRuntimeForServer_LifecycleTimingsFromConfigAndEnv (0.47s，5 子用例全 PASS)
PASS
ok  	pieqi/cmd/pieqi	1.331s
CMD_EXIT=0 elapsed=6.734s
# 结束后已删除 web/dist/index.html 与空 web/dist

$ test -e web/dist && echo DIST_EXISTS || echo DIST_ABSENT
DIST_ABSENT

$ test -e /d/pieqi/data/.mvp-probe && echo PROBE_EXISTS || echo PROBE_ABSENT
PROBE_ABSENT

$ /c/ProgramData/pqsrt/srt-win.exe status | grep -oE '"persistent_grants":\{[^}]*\}|"profile_grant":\{[^}]*\}'
"persistent_grants":{"pending":[],"roots":[],"state":"none"}
"profile_grant":{"state":"none"}
SRT_EXIT=0

$ git status --short
?? .tmp-g3c-optin-run/

$ go env CGO_ENABLED
0
```

- `D:/pieqi/data/.mvp-probe` 不存在；`web/dist` 审计结束后不存在；`srt-win status` `persistent_grants.state=none`、`roots=[]`、`profile_grant.state=none`；工作树仅既有未跟踪 `.tmp-g3c-optin-run/`；`-race` 仍因 `CGO_ENABLED=0`/无 gcc 挂环境遗留（非本次修复项）。

### D. 发现项与裁决

- **必须修复项**：无。首轮 REJECT 三项（并发 Kill 竞态、方案 B 探针证据口径、G0 陈旧记录）均已真实修复并有复跑/文档证据闭环。
- **非阻塞观察**：
  1. `internal/agent/transport/local_kill_windows.go:14-16` 对 Windows `ERROR_ACCESS_DENIED` 为无条件幂等化，无法从错误值区分真实权限拒绝；在本类型仅终止自建子进程范围内对应已退出竞态，真实非 benign 错误仍会返回（可留待未来 refine）。
  2. `docs/notes/sandbox-mvp-progress.md:6` 当前进度仍写「Phase 3 全门禁审计待执行」、`docs/notes/sandbox-mvp-v6-onepage.md:3` 仍写「3.4 落地时建立 leftovers 清单」，属台账时态/指针措辞滞后，非阻塞。
  3. 方案 B 的 Bash 工具与只读内容比对仍无最终日志（已诚实降级为「未留日志迭代通过/程序断言」并挂账 leftovers）；`.tmp-g3c-optin-run/` 为既有未跟踪目录未清理；`cmd/pieqi` 定向与 `go vet` 依赖被忽略的 `web/dist` 占位；`-race` 无 cgo/gcc 环境。
- **裁决：PASS（2026-12-19 Phase 3 全门禁复审，HEAD `d2036d0`）。**

## 2026-12-19 FIX-C E2E-C 缺陷修复记录（追加）

- 背景：E2E-C 真机验收发现 3 个产品缺陷——项目根布局 `.git/packed-refs` 可写（安全缺口）、沙箱隔离 gitconfig 的 `safe.directory` 未转义 Windows 反斜杠（沙箱内 `git status` exit 128）、worktree 布局缺 `<repo>/.git/worktrees/<id>` 写根（无法写 HEAD/index 等元数据）。
- 修复：`internal/sandbox/write_overlay.go` 项目根 deny overlay 由 8 项增至 9 项（`<repo>/.git/packed-refs`，`IsDir:false`，缺失建 0 字节文件、已有真实文件不覆盖）；`internal/sandbox/env.go` 对 gitconfig `safe.directory` 值做引用/转义并新增回读测试；`internal/sandbox/lease_plan.go` 在 `LayoutWorktree` 时将 `ResolveWorktreeGitDir` 根去重追加进 LeasePlan 写根（进 ClaimRoot、随销毁撤销，`WorktreeOverlay` 仍 deny `commondir`/`gitdir`/`config.worktree`）。同步更新 `write_overlay_test.go`、`env_test.go`、`internal/core/sandbox_overlay_integration_test.go`、`sandbox_repo_session_lock_test.go`、ADR-0027、`docs/notes/sandbox-mvp-option-b-write-roots.md`。
- 独立 supervisor 只读审计报告见 `D:\pieqi-mvp\evidence\fix-c-supervision.md`（PASS 后才 push）；本次仅追加记录，不改历史行。
