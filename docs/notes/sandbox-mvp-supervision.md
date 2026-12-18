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
