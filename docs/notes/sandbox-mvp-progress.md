# pieqi 沙箱 MVP 进度台账

- 计划版本：`pieqi 沙箱 MVP 执行计划（冻结版 · 2026-12-18）`
- 工作分支：`sandbox-mvp/mvp`（自 `sandbox-mvp/cleanup-order-fix` 切出，保留 `9934fcb`）
- 基线：`9934fcb fix(sandbox): 终态清理前先同步关闭 ACP 会话并保证清理幂等`
- 监督机制：每任务提交后由独立 `supervisor` subagent（新上下文、只读审计，不写业务代码、不运行 git 写操作）复核证据并给出 PASS/REJECT/BLOCKED；协调者将裁决原文落盘到 `docs/notes/sandbox-mvp-supervision.md` 并更新本台账。
- 当前进度：Phase 1 与 Phase 2 已 PASS；Phase 3：3.1 PASS，3.2 前置 `ef1db3d` PASS，3.2 方案 B 状态写根与真机 CodeBuddy 探针 `28d4abd` PASS（裁决落地，私有根写授权=B），3.3 PASS（`6d427e3`+`bea5139`），3.4 进行中
- 最近更新：2026-12-19

## 任务表

| task | status | commit | evidence | supervisor verdict | notes/risks |
|---|---|---|---|---|---|
| 0.1 清理顺序 bug + 单测 | PASS | `9934fcb` | 已有提交：10 项 `TestSandboxCleanupOrder*` 全绿；全量回归 EXIT 0 | 前置已完成（本轮未重审） | 父提交保留 |
| 0.2 Transport 接口 + LocalStdioTransport 零行为迁移 | PASS | `a3fddc3` | `go test ./internal/agent/... -count=1` 全绿；supervisor 独立复跑 exit=0，详见 supervision 文档 | PASS（2026-12-18） | 新增 `internal/agent/transport`；`acp.go` 迁移 spawn/pipes；改写 `TestClose_GracefulStdinEOF` 使用 transport；非阻塞风险见 supervision |
| 0.3 ACPAgent.Close 限界化 | PASS | `1fd23b3` | `go test ./internal/agent/... -count=1` 全绿；supervisor 独立复跑 exit=0；新增 `TestClose_BoundedWhenWriteBlocked`（3.02s）、`TestClose_ConcurrentIdempotent`、`TestStart_InitFailureReleasesTransport` | PASS（2026-12-18，附环境限制：-race 无 gcc） | -race 因本机无 gcc/cgo 无法运行；已核实非阻塞，列为遗留验证项 |
| 0.4 注入 seam（Attempt/Factory） | PASS | `ccc0f76` | supervisor 独立复跑 agent/core/sandbox 全绿、vet 无输出；新增 transport_seam_test 6 项 | PASS（2026-12-18） | 前置小修 `a4cf147`；非阻塞风险见 supervision |
| 1.1 Named Pipe server（Win32） | PASS | `71a7886` + `a4fb3cc` | supervisor 独立复跑 `go test ./internal/sandbox/pipe -count=3 -v` 全绿；vet 无输出 | PASS（2026-12-18，附缺口：真实沙箱令牌 GR 连通待 1.3/3.2） | 实际 DACL 中 GR 归一为 FR（只读）；Close 并发竞态、跨平台 stub 等非阻塞风险见 supervision |
| 1.2 客户端身份校验 | PASS | `70ddd11` | supervisor 独立复跑 `go test ./internal/sandbox/pipe -count=3 -timeout 60s` 全绿；9 项 identity 单测 + 2 项 Windows 真机测试 PASS | PASS（2026-12-18） | 使用 Toolhelp32 + 内核创建时间；fail-open 与沙箱进程时间获取已在 1.3 修复 |
| 1.3 SandboxPipeTransport | PASS | `16c2697` | supervisor 独立复跑 agent/pipe count=3 全绿、vet/gofmt 无输出；真实 srt-win echo 与 Kill 树门控探针通过；清理核验通过 | PASS（2026-12-18，附非阻塞风险） | 修复 identity fail-open 与沙箱进程创建时间；KillTree PID 复用窗口等风险见 supervision |
| 1.4 私有配置与 env 预置 | PASS | `82f5c93` + `f42c7d6` | supervisor 独立复跑 sandbox/agent/core 定向全绿、vet 无输出；新增 env 单测 3 项、core 销毁与 agent 门控测试、iOA 跳过测试 | PASS（2026-12-18，附真机缺口） | 仅 codebuddy 任务拷贝 auth/models/settings；真实 CodeBuddy 缺 auth/完整预置→initialize/session/new/prompt 留待 3.2 强制门；终态保留 auth 副本至显式删除 |
| 2.1 写根/deny overlay/占位 | PASS | `673c491` + `a2df109` | 修复 `a2df109` + supervisor 独立复跑；CheckGrant overlay 祖先允许/等值或子路径拒绝+引用计数+释放；真实 `.git` 项目根/worktree Materialize/Cleanup（8/5 deny、占位不覆盖、共享根 ledger 不重复 grant、清理不 forget/不入 claim）；sandbox 全绿/core 定向/api 全绿 | PASS（2026-12-18 复审） | 项目根 8 项 / worktree 5 项 deny-write；共享根每仓首次持久 GrantWrite + JSON ledger，不入 LeasePlan；真机写越界/工作流/共享根顺序留 3.2 |
| 2.2 布局规则 | PASS | `673c491` + `a2df109` | 修复 `a2df109` + supervisor 独立复跑；Attempt+1 复制 `Worktree`/重置路径；git-backed `WorktreePath!=ProjectPath` 判 worktree；project_root overlay 锚定 ProjectPath；ensureTaskWorktree 已存在目录校验指针；API worktree=true 落库、EnsureTaskReady 预检、Attempt+1 单测全绿 | PASS（2026-12-18 复审） | 两布局真机端到端留 3.2 |
| 2.3 同仓单会话锁 | PASS | `9b4bd91` + `f122b33` + `681b9be` + `46f1948` + `ec12840` + `52222c2` | 六审 supervisor 独立复跑：sandbox 16.719s/pipe 2.820s；context -count=20 20/20 PASS；core 定向 132 PASS/0 FAIL（46.498s）；vet 无输出；合并锁内核（canonical common-dir/跨进程文件锁/排队 busy/ctx 语义/释放）+ EnsureTaskReady 提前拿锁/自有 provisioning 放行/新建 worktree 第二会话排队+宿主 git 分类 fail-closed（branch/config/symbolic-ref/tag/stash/merge-tree/--output） | PASS（2026-12-18 六审） | 真机第二会话/宿主 git 工作流/清理留 3.2；非阻塞：config 其余 scope/tag --list pattern 补表、--attr-source、--ext-diff/--textconv/grep -O 边角、onAgentSessionClosed 非终态释放留 2.4 |
| 2.4 生命周期与取消 | PASS | `138e0cf` + `741166c` + `5ae4845` | 三审 supervisor 独立复跑：sandbox 17.232s/pipe 3.019s、agent 14.072s、core 定向 56 PASS/0 FAIL（26.452s）、core 全量 185.311s、api 定向 3.740s、api 全量 37.187s、vet 无输出、config Example/cmd wiring 定向 PASS；F1 取消超时真实 adapter 触发 onClosed+锁保持/Resume 重开仍持锁，F2 SyncHolder 收敛/回滚/多 holder，F3 AgentManager 并发 Close 同步+销毁等待，D1 IsRetired 同步 `errSandboxDestroyed` 覆盖 failed/completed/cancelled 重启真实 Resume；API Attempt+1 真实 runtime 清除 lease/ACL/锁/私有根 | PASS（2026-12-18 三审） | 真机多轮/TTL/孤儿/取消 settle 留 3.2；非阻塞：cancel destroyed 入口早退、SyncHolder 非原子/rollback 重授失败忽略、API 测试未覆盖 worktree/secret/fs-helper、buildSandboxTaskEnv 用 DefaultDataRoot、cleanup 失败不重试、-race 无 gcc |
| 2.5 ACP 回调沙箱化 | PASS | `8b01274` + `dc222db` | 复审 supervisor 独立复跑：agent 全量 14.241s（默认链路集成测试 -count=3 3/3、-count=10 PASS）、sandbox 15.828s/pipe 2.592s、core 定向 128 PASS/34.557s、core 全量 188.435s、vet 无输出；F1 默认 `NewMultiAgentSessionManager→sessionBackedAdapter→Open→openACPSession→真实 ACPAgent` 透传 SandboxFS（同指针、读写走注入服务不触盘、nil 读写 fail-closed）；CheckRead/同句柄读/路径守卫/SecretDeny 均成立 | PASS（2026-12-18 复审） | 真机 Write/Edit/Read/权限请求闭环、越界/SecretDeny 留 3.2；非阻塞：生产 TransportFactory 未注入（0.4/1.3 遗留，3.2 前必办）、Mode/MCP 未进 OpenParams、`.git` 读未拒、readAllowed 未筛 grant Operation、测试全局 provider 名未清理 |
| 2.6 标题生成/doctor | PASS | `1158e40` + `c4593bc` | 标题跳过单测 PASS（`TestSandboxTask_SkipsTitleGeneration`）；token facts/CLI 单测 PASS；doctor `backend.available` 实现宿主负对照+srt-win exec 原生 token 断言（TokenUser=sandbox SID/restricted/Medium/Elevation=0/Job）+write-root capability+holder grant 与 `srt-win status` 对账+清理后对账；新增 `real_token_test.go` 覆盖通过+22 个失败分支；真实 opt-in doctor 门 `PIEQI_M5_4_RUN_REAL_PROBE=1` 10/10 healthy（14.44s，`backend.available` 6 样本全 PASS），记录 `/d/pieqi/data/.mvp-probe/t3/real_doctor_out2.txt`（3.2 阻塞收尾清理 scratch 时已删，关键结论已入台账）；`go test ./internal/sandbox/...`、`./sandboxd/...`、core/cmd 定向、`go vet` 全绿 | PASS（2026-12-19） | 非阻塞观察见 supervision：直路错误分支覆盖不全、hasWriteCapabilitySID 判据偏宽、title 早退钉住偏弱、tok.IsElevated 错误返回 false、先测后提交但内容一致；真机原始输出曾存 scratch（收尾已清理）；测试 `cmd/pieqi` 需临时 `web/dist` 占位（未入库） |
| 3.1 单测/race/契约 | PASS | `561f7e7` | 新增 Local/Sandbox transport Close+Kill+Wait 并发幂等单测（4 路并发+重复调用缓存）；复核阻塞 Read/Write 取消、PID 校验 fake（pipe 10 项 identity 单测 PASS）、清理顺序四路径/11 项 cleanup-order PASS；同步 `cmd/pieqi/staging_test.go` 至现行 `<dataRoot>/bin` 约定（原基线 5 项陈旧失败）后 `go test ./cmd/pieqi -count=1` 77.44s PASS；agent transport/agent 定向、pipe 全量、vet 全绿；`-race` 本机不可运行（CGO_ENABLED=0 + 无 gcc，`CGO_ENABLED=1` 报 gcc not found），挂 3.4/环境遗留 | PASS（2026-12-19） | 非阻塞：race 待有 cgo/gcc 环境补跑；cmd staging 测试为既有陈旧断言对齐（未改业务代码） |
| 3.2 前置 生产 TransportFactory 接线 | PASS | `ef1db3d` | supervisor 独立复跑 core 传输/auto-lease 定向、`./internal/sandbox/...`、cmd 定向与 core `TestSandbox` 全绿，vet 无输出；生产两处 `ManagerConfig` 注入分派工厂，沙箱任务走 `SandboxPipeTransport`（写根=已物化 LeasePlan write path grants + 共享 git roots，deny 同源于 secret+overlay），缺配置/租约/未知任务/Attempt 不匹配 fail-closed，非沙箱/非任务保持 LocalFactory；未改私有根/ACL | PASS（2026-12-19） | 非阻塞：非法 UserSID/宿主 SID 错误分支覆盖窄、非 Windows 测试依赖注入可移植性、传输配置重复 `EnsurePlaceholders`（幂等）；3.2 真机仍待裁决 |
| 3.2 方案 B 私有根状态写根 + 真机探针 | PASS | `28d4abd` | 用户裁决方案 B；`internal/sandbox/state_write_roots.go` 预建 `home/.codebuddy/projects`、`tmp`；生产 `LeaseWriteRoots`=worktree+状态目录，transport 自动 `--write-root`；boundary：projects/tmp 可写、auth/models/settings 只读不可写且内容不变；supervisor 独立复跑 sandbox/core/cmd 定向全绿、vet 无输出、探针日志与 `srt-win status` 无残留 | PASS（2026-12-19） | 详见 `docs/notes/sandbox-mvp-option-b-write-roots.md`；非阻塞：探针日志未含 Bash 事件行（另有工具运行 PASS 记录）、非法/只读排除测试略窄、预建目录失败 fail-closed；3.2 余下计划项见 3.4 挂账 |
| 3.2 真机端到端 | blocked（待架构裁决） | 前置 `ef1db3d` | 真实 CodeBuddy + SandboxPipeTransport 临时探针（未入库、scratch 已清理）：`sandbox.BuildTaskEnv` 成功复制 auth/models/settings（true/true/true）；`agent.Open(codebuddy)` 在 `session/new` 返回 `{"code":-32603,"message":"Internal error","data":{"category":"local_storage_unavailable","details":"EPERM: operation not permitted, mkdir '~\\.codebuddy\\projects'","errno":"EPERM","path":"~\\.codebuddy\\projects","syscall":"mkdir"}}`；同探针 `srt-win exec --write-root <work> cmd /c mkdir <privateHome>\.codebuddy\projects` exit=1（拒绝访问）。探针当时绕过生产接线（直接注入 pipe.NewSandboxFactory；生产 TransportFactory 接线已在 `ef1db3d` 补齐，见上一行）。capprobe：grant persistent A+B 后仅 `--write-root A` 写 B exit=1，确认 capability SID 按 `--write-root` 隔离写权限。清理后 `srt-win status` persistent/profile 均 none，scratch 已删。 | 已裁决（方案 B，见上两行） | 历史探针事实保留；私有根写授权已按方案 B 落地并完成 CodeBuddy 真机探针；完整 3.2 计划项（多轮/TTL/孤儿/两布局/5 并发/抢占/大输出等真机重复验收）未全部在本次独立重跑，挂 3.4/后续 |
| 3.3 文档 | PASS | `6d427e3` + `bea5139` | 新增 ADR-0027（传输接口/Named Pipe/生产接线/布局与写边界/ACP 回调沙箱化/私有根方案 B/doctor 审计）与 `sandbox-mvp-v6-onepage.md` 收口一页；首审 REJECT 后修复不存在的 leftovers 引用与 Phase3 过度宣称，复审 PASS；ADR-0026 未改动 | PASS（2026-12-19 复审） | 非阻塞：ADR-0026 状态仍 Proposed（范围衔接 ADR-0027）；memory 记录未额外落盘；3.4 将建立 leftovers 清单 |
| 3.4 遗留 | pending | — | — | — | — |

## 门禁表

| 门禁 | 状态 | 最近验证证据 |
|---|---|---|
| G0 非沙箱零回归 | PASS（2026-12-19 Phase 2 门禁复审） | Phase 2 supervisor 独立复跑 agent/sandbox/pipe/core/api/config 全绿 exit=0；sandboxd 全量全绿；vet 无输出；cmd/pieqi 5 项 staging 失败为基线既有（staging_test.go 旧 configPath 断言 vs main.go `resolveStagingDir(dataRoot)`，基线 d247b62 前已存在，非 Phase 2 引入） |
| G1 Transport 契约 | PASS（Phase 2 门禁复审保持） | local/acp bounded/并发幂等/非 HalfCloser 单测 + 1.3 真实 Kill 树探针；Close 仅 I/O、打断阻塞读写、Kill 同步确认、Wait 缓存、Start 失败清理；3.1 再补/复核 |
| G2 沙箱管道 | PASS（Phase 2 门禁复审保持） | OUTBOUND 实际 DACL FR 实测、单实例/抢占拒绝、overlapped connect+CancelIoEx 超时取消、复用、身份链+内核创建时间写前校验、拒绝后合法重连；真实 srt-win echo/Kill 探针通过；3.1 再补/复核 |
| G3 ACP 全流程 | PARTIAL / blocked-to-3.2 | 真实 srt-win echo/Kill 已过；真实 CodeBuddy initialize/session/new/prompt 与 request_permission/fs 回调、大输出背压待 3.2 真机端到端 |
| G4 安全边界 | PARTIAL（2.1–2.6 单测门 PASS；真机留 3.2） | 2.1-2.6 单测覆盖写边界/overlay/锁/ACP 读写回调 CheckRead+SecretDeny/doctor 原生 token+write-root+status 对账+宿主负对照；真机越界/外连/权限闭环留 3.2 |
| G5 生命周期 | PARTIAL（2.4 三审 PASS；真机留 3.2） | 2.4 三审通过：终态 idle 复用/取消 settle/0.1 销毁顺序/幂等/TTL/孤儿/环境失效/Attempt+1 销毁/同步 fail-closed；真机多轮/TTL/孤儿无残留留 3.2 |
| G6 布局 | PARTIAL（2.1/2.2 PASS；真机留 3.2） | 2.1/2.2 单测与布局规则 PASS（项目根/worktree/需求强制 worktree/元任务不误拦/Attempt+1）；真机两布局端到端待 3.2 |
| G7 清理 | pending | 每个真机门后核对；3.2/各阶段结束后确认 srt-win 状态无残留 |

## 审计记录

- 2026-12-18 0.2 审计 PASS（commit `a3fddc3`）：范围仅 5 个 Go 文件、无 push/配置改动、无无关文件；独立复跑 `go test ./internal/agent/... -count=1` exit=0。详见 `docs/notes/sandbox-mvp-supervision.md`。
- 2026-12-18 0.3 审计 PASS（commit `1fd23b3`）：CloseSession 3s 有界、阻塞 Write 测试 3.02s、init 失败释放 transport；-race 因本机无 gcc 无法运行，已核实列为遗留验证项。
- 2026-12-18 0.4 + Phase 0 G0 审计 PASS（commit `ccc0f76`）：seam/Attempt/Factory 链路完整；沙箱失败不回退；独立复跑 agent/core/sandbox 全绿。
- 2026-12-18 1.1 审计 PASS（commit `71a7886` + `a4fb3cc`）：outbound 连通/超时取消/复用/抢占拒绝/实际 DACL 实测通过；真实沙箱 GR 客户端连通列为 1.3/3.2 强制复验项。
- 2026-12-18 1.3 审计 PASS（commit `16c2697`）：SandboxPipeTransport fake 单测 + 真实 srt-win echo/Kill 树探针通过；真实沙箱 GR 连通已由真实探针验证；CodeBuddy ACP initialize 留 3.2。
- 2026-12-18 1.2 审计 PASS（commit `70ddd11`）：PPID 链/创建时间/PID 复用/拒绝仅 Disconnect/合法子进程接受单测与真机通过。
- 2026-12-18 1.4 终态 + Phase 1 门禁审计 PASS（commit `f42c7d6`）：仅 codebuddy 拷贝配置；G1/G2 PASS，G3 PARTIAL、G4 PARTIAL/PENDING，允许进入 Phase 2。
- 2026-12-18 2.1+2.2 首审 REJECT（commit `673c491` + `d1f3e29`）：范围/红线/主路径通过，但存在 Attempt+1 丢失 Worktree 字段与 overlay 根不一致的阻塞缺陷，且 CheckGrant overlay 分支/带 `.git` 的 Materialize 集成/API worktree=true/布局校验关键测试缺失；必须修复并重新提交审计，通过前不进入 2.3。详见 supervision。
- 2026-12-18 2.1+2.2 复审 PASS（commit `a2df109`）：上一轮 REJECT 两项必须修复（Attempt+1 丢 Worktree + overlay 根不一致；CheckGrant overlay 分支与带 `.git` 集成零单测）均已修复并有有效断言；允许进入 2.3；真机 G4/G6 缺口继续挂账 3.2。详见 supervision。
- 2026-12-18 2.3 提交待审计（commit `9b4bd91`）：同仓单会话锁 + 宿主 git 写保护；自测 sandbox 全绿、core 定向全绿、vet 无输出。
- 2026-12-18 2.3 首审 REJECT（commit `9b4bd91`）：必须修复（1）新建 worktree/需求类第二会话未在锁处排队、被宿主 git 写守卫在建 worktree 阶段误拒，及 WorktreePath 不存在时锁键回退 path 不能 canonical；（2）宿主 git 写分类漏拦 `branch --set-upstream-to/--unset-upstream/--edit-description`、`symbolic-ref -d`、`config --edit`；另补测跨进程锁/终态顺序/释放与失败/上下文放行。
- 2026-12-18 2.3 修复提交 `f122b33`：EnsureTaskReady 提前拿锁+持有者 provisioning 上下文放行+分类默认拒绝白名单+补测全绿；已提交复审，通过前不进入 2.4。
- 2026-12-18 2.3 复审 REJECT（`f122b33`）：3 项阻塞——ctx deadline 竞争仍返回 busy（-count=10 失败 6 次）、分类漏拦 `git config edit`/长选项缩写/`symbolic-ref --del`/`-dq`、core 把 ctx 取消/超时包成 `sandbox_repo_session_busy`；三项已在后续提交修复并补测复跑全绿，待三审。
- 2026-12-18 2.3 三审 REJECT（`681b9be`）：旧 3 项已修（context 用例 -count=20 20/20 PASS、config/symbolic-ref 收紧、core ctx 独立码）；新发现 `branchArgsReadOnly` 对 `-v/--color/--sort=.../--format=...` 等选项后的位置参数误放行（`git branch -v newbranch` 实为写）→ 已在最新提交收紧为仅 `-l/--list` 模式允许位置模式串并补分类表断言。
- 台账笔误修正：实际修复提交 `681b9be`（原误写 `0ca01dc` 不存在）；三审分支分类问题修复提交 `46f1948`。
- 2026-12-18 2.3 四审 REJECT（`46f1948`）：三审问题已修（branch 位置参数仅 --list 模式、context 20/20 等）；新发现 3 个 fail-open——`branch --sort --list newbranch` 值选项吞掉 `--list` 后仍进 listMode、`stash -m list` 隐式 push 被判只读（及裸 stash）、`merge-tree` 无条件只读但 `--write-tree` 写对象库；已在 `ec12840` 修复（branch 含值选项缺值/选项值 fail-closed；stash 仅首 token list/show；merge-tree 仅非 --write-tree/--stdin 放行；只读白名单对 --output/--filters 判写）并补分类表用例。
- 2026-12-18 2.3 六审 PASS（commit `52222c2`）：五审 2 项阻塞（merge-tree 默认写模式/缩写、tag `--` 分隔符写绕过）已修并有分类表断言；独立复跑 sandbox 全量/context -count=20/core 定向 132 项/vet 全绿；允许进入 2.4。详见 supervision。
- 2026-12-18 2.4 BLOCKED（待架构裁决，无代码提交）：计划行「completed/failed/cancelled 只回 idle 不清理；销毁=显式/TTL/重启孤儿/环境失效」与冻结 §0.5/0.1「终态必须 Close→Cleanup」及 0.1 测试（`TestSandboxCleanupOrder_*` 当前 PASS）直接冲突；且当前终态 cleanup `RetireByTask` + EnsureTaskReady `Activate` 拒绝 retired 使「取消后续问复用」不可达；详见任务表/待裁决节。
- 2026-12-18 2.4 用户裁决：采用「保留 0.1 清理顺序、清理移到真正销毁」方案（终态只回 idle 复用；销毁=显式删除/TTL 15m/重启孤儿/环境失效；取消 settle 状态机可配置等待；0.1 测试改为销毁路径触发）。实现提交 `138e0cf`；自测 core 全量/sandbox/api/config/vet 全绿，待 supervisor 审计。
- 2026-12-18 2.4 首审 REJECT（commit `138e0cf`）：主体实现与独立复跑全绿，但 F1 非销毁关闭释放同仓锁（dead-adapter/SessionNotFound 重开/取消超时无锁）、F2 快路径对 spec 清空/变更失效且 AddHolder 纯增量不撤销旧 deny、F3 销毁与并发 Close 顺序缺口（AgentManager 先摘表再 adapter.Close，destroy 跳过确认）；另 D1 TTL/孤儿销毁后同任务 Resume 被拒（completed/cancelled 无 Attempt+1 路径）需产品裁决/口径统一；必须修复提交 `741166c` 并补测。
- 2026-12-18 2.4 复审 REJECT（commit `741166c`）：F1/F2/F3 功能修复核验通过、独立复跑全绿；阻塞为测试有效性/D1 口径：取消超时测试未注册 adapter 不触发 onClosed（旧代码也会过）、缺 SessionNotFound/直关重开锁断言；D1 台账称重启后 ResumeRich 同步返回 errSandboxDestroyed 不实（新进程 lifecycle map 空，实际 202 后异步 AttemptActivate 且终态守卫不改状态）；缺重启真实 Resume 入口（failed/completed/cancelled）测试、cmd `0s` 用例、API Attempt+1 仅测私有根偏弱。修复 `5ae4845`：加 IsRetired 同步前置、强化取消超时/重启/API/cmd/多 holder 回滚测试与 cancel destroyed 守卫。
- 2026-12-18 2.4 三审 PASS（commit `5ae4845`）：复审必须项全部闭环——取消超时真实 adapter 触发 onClosed 且锁保持、D1 `IsRetired` 同步 `errSandboxDestroyed` 覆盖 failed/completed/cancelled 重启真实 Resume、cmd `0s` 回退、API Attempt+1 真实 runtime 清 lease/ACL/锁/私有根、F2 回滚 ACE 集+多 holder/停止不提前撤、F3 并发 Close 测试；独立复跑全绿；允许进入 2.5；真机与非阻塞项挂账 3.2/后续。详见 supervision。
- 2026-12-18 2.5 首审 REJECT（commit `8b01274`）：语义/测试其余通过，但默认生产 multi-agent 链路丢 `SessionConfig.SandboxFS`（`OpenParams` 无字段、`sessionBackedAdapter.NewSession` 与 `openACPSession` 未透传），默认 `NewMultiAgentSessionManager` 下 ACPAgent 收到 nil→读写回调全 fail-closed；仅旧 useACP 路径可用。修复 `dc222db`：OpenParams.SandboxFS 全链透传（含 claude factory）+默认链路真实 ACPAgent/fake 子进程读写集成测试+nil provider fail-closed 断言。
- 2026-12-18 2.5 复审 PASS（commit `dc222db`）：F1 默认链路 SandboxFS 全链透传已修并有真实 ACPAgent+fake 子进程集成测试（读/写/缺服务 fail-closed）；独立复跑全绿；允许进入 2.6；真机项及 TransportFactory 生产注入（3.2 前必办）等非阻塞项挂账。详见 supervision。
- 2026-12-18 2.4 裁决口径（D1）：按选项 **B fail-closed** 执行——不绕过 M4-2 retired Attempt 不可重放/不复用 lease ID；completed/failed/cancelled 超过空闲 TTL 或重启孤儿对账销毁后，同任务 Resume 明确返回 `errSandboxDestroyed`（重启后在 EnsureTaskReady 命中 retired Attempt → `sandbox_attempt_activate_failed`）；failed 任务通过 Attempt+1（API 同时销毁旧资源）重建，completed/cancelled 任务新建任务重建；错误文案与台账一致并有测试覆盖。若产品后续要求同任务 TTL 后透明自动重建，需另立 ADR/代际语义，不在 2.4 静默放宽。
- 2026-12-18 2.3 五审 REJECT（`ec12840`）：四审 branch/stash 已修；新阻塞——`merge-tree` 默认现代模式即 `--write-tree` 且接受缩写（`--write-tre/--write/--std`）仍判只读，`tag` 忽略 `--` 分隔符（`tag -- -l HEAD` 写被当只读）；已在 `52222c2` 修复（merge-tree 整体判写；tag 只解析 `--` 前选项且仅精确 -l/--list 放行，`--` 后位置参数判写；config 放行只读 scope 选项）并补分类表断言待六审。
- 2026-12-18 2.1+2.2 修复提交 `a2df109`（Attempt+1/Worktree、布局/overlay 根一致、已有 worktree 指针校验、CheckGrant 三分支+引用计数、真实 git 集成/API/预检测试）；supervisor 复审 PASS。

## 待裁决/风险清单

- 3.2 强制真机项：CodeBuddy 缺 auth→Authentication required；完整预置→initialize/session/new/prompt OK（若实测必须 authenticate(iOA) 需回头修正 1.4/ADR）；销毁后 auth 副本消失且日志无凭据。
- 1.4 非阻塞风险：终态任务保留 auth 副本至显式删除；env.go 注释陈旧；core 新单测未覆盖 USERPROFILE/CODEBUODY_CONFIG_DIR。
- 2.1+2.2 审计挂账（非阻塞，3.2/后续处理）：WorktreeOverlay `repoRoot` 未使用/空 repoRoot 放行；PlanLeaseForTask 规划阶段创建占位副作用；SharedRootLedger 并发读写无跨实例锁、key 未含 SID、grant 中途失败未持久化；真实 ACL 顺序（persistent grant 不削弱 `.git/objects/info` deny）留 3.2 真机。

## 2.4 架构裁决与实现（原 BLOCKED，已按用户确认方案实施）
- **事实 A**：冻结计划 §0.5 + 0.1（commit `9934fcb`）要求沙箱任务终态 completed/failed/cancelled 先关闭会话/确认进程退出再 Cleanup；当前实现 `task_runner.go:2967→finalizeSandboxTaskResources`、`TestSandboxCleanupOrder_{CancelACPPath,CompletedPath,FailPath,ForceFailPath}` 均按此断言并通过。
- **事实 B**：2.4 计划行要求「completed/failed/cancelled 只回 idle 不清理；销毁=显式/TTL（与 ACP idle reaper 对齐 15m）/重启孤儿/环境失效」，与事实 A 直接冲突；当前 cleanup `RetireByTask`（`sandbox_prod_wiring.go:1093`）后 EnsureTaskReady `Activate`（`:1035`）被 `attempt_binding.go:121` 拒绝，Resume 复用当前不可行；cancel settle 状态机（RUNNING→CANCELLING→SETTLING→IDLE）无现成类型/字段；`onAgentSessionClosed` 仅在终态释放锁，非终态进程退出仍持锁。
- **选项 A（推荐）**：维持 §0.5/0.1 终态 Close→Cleanup 语义与现有 0.1/2.3 测试；把「completed/failed/cancelled 只回 idle 不清理」解释为取消竞态内部 settle 状态（不额外清理/回到 idle），不改变终态清理；另行明确「取消后续问复用」：为 Resume 设计新 Attempt/可重激活路径（与 M4-1 显式 Attempt+1 对齐）或重新物化；TTL idle reaper 可用于非沙箱/手动销毁路径。
- **选项 B（按 2.4 字面）**：终态任务仅回 idle，不关闭会话/不撤销 lease/ACL/fs-helper；销毁仅发生在显式 delete/cleanup、15m idle reaper、重启孤儿对账、环境失效；需同步修订 §0.5、0.1 四项清理顺序测试与相关门禁/安全挂账（空闲期授权与 ACL 保留最长 15m），并设计取消竞态 RUNNING→CANCELLING→SETTLING→IDLE 状态机与可配置 settle 时长。
- **建议**：暂停 2.4 实现等待用户/架构裁决；在裁决前不猜测修改清理顺序、不删改 0.1 门禁测试。
- **裁决结果（2026-12-18 用户确认）**：采用「方案 A + 清理后移」——保留 0.1 清理顺序断言，但把沙箱销毁从每轮终态后移到真正销毁时：
  1. 多轮复用：completed/failed/cancelled 轮末只回 idle，不执行沙箱 Close→Cleanup；保留 LeasePlan/ACL/secret deny/fs-helper/worktree/同仓锁（ACP 保活会话继续复用）；Resume 不重开沙箱；`MaterializeTaskLease` 走真正幂等快路径不重复 Grant/Deny。
  2. 真正销毁才走 0.1 顺序：显式删除/CloseAgentSession(delete)、15m 空闲 TTL（对齐 ACP idle reaper）、重启孤儿对账、环境/provider 失效；销毁严格 Close/确认退出→释放锁→cleanup(revoke/ACL/secret/fs-helper/reap/retire)，幂等。
  3. 取消状态机：RUNNING→CANCELLING→SETTLING→IDLE，可配置有界等待（默认 5s，不硬编码仅 2s）；取消后资源保留供续问，仅显式删除/TTL 等销毁。
  4. 0.1 测试调整：`TestSandboxCleanupOrder_*` 从每次终态触发改为销毁路径触发。
- **实现落点（commit `138e0cf`）**：`internal/core/sandbox_lifecycle.go`、`task_runner.go`、`sandbox_prod_wiring.go`、`internal/sandbox/lease_apply.go`、`secret.go`、`internal/api/task_attempts.go`、`cmd/pieqi/sandbox_wiring.go` 及测试；详见任务表与 supervision 待审。
- **裁决落地（2026-12-18 复审修复 `741166c`）**：D1 采用选项 B（fail-closed，见审计记录）；F1/F2/F3 已按复审要求修复并补测（锁仅在销毁释放、SyncHolder/HolderMatches 收敛、AgentManager.CloseWithReason 同步与销毁等待、runtime dataRoot 私有根清理、后台 reaper wait 等）；待 supervisor 复审。
- **D1 复审修正（2026-12-18 `5ae4845`）**：重启孤儿后新进程 lifecycle map 为空，但 runtime `IsTaskAttemptRetired`（AttemptRegistry.IsRetired）令 `ResumeRich` 在入队前同步拒绝 `errSandboxDestroyed`（failed/completed/cancelled 均测）；底层 EnsureTaskReady 仍会以 `sandbox_attempt_activate_failed` 兜底。台账/文案与实际一致。

- 2026-12-19 2.6 提交待审计（commit `1158e40` 标题跳过 + `c4593bc` doctor 原生 token 断言）：无未跟踪残留带入 commit（既有 `.tmp-g3c-optin-run/` 仍未跟踪）；自测 `go test ./internal/sandbox/...` PASS、`cd sandboxd && go test ./...` PASS、core/cmd 定向 PASS、`go vet` 无输出；真机 doctor 10/10 healthy 输出见 `/d/pieqi/data/.mvp-probe/t3/real_doctor_out2.txt`。注意：T2 半成品（title.go/title_test.go、token_facts*.go、token_probe_cli*.go、main.go 分派）经核对保留并补完 doctor 接线与测试，已分两个 feat commit 提交。

- 2026-12-19 2.6 审计 PASS（commit `1158e40` + `c4593bc`，台账 `cdd25f7`）：独立 supervisor 复核标题跳过三处入口、token facts/CLI、doctor backend.available 原生 token 断言（SID/restricted/Medium/非提升/Job）+ write-root capability/marker + holder grant 与 status 对账 + 清理后对账 + 宿主负对照、core/cmd TokenProbeExe 接线 fail-closed；独立复跑 sandbox/core 定向/cmd 定向/sandboxd 全量/vet 全绿，doctor 新单测通过+22 失败子用例；真机 opt-in doctor 10/10 healthy，输出与代码一致（`real_doctor_out2.txt`）。允许进入 Phase 2 门禁审计/Phase 3；非阻塞项见 supervision。详见 `docs/notes/sandbox-mvp-supervision.md`。

- 2026-12-19 Phase 2 门禁审计 PASS（基线 `d247b62`，HEAD `ac69196`）：独立 supervisor 复跑 `go test ./internal/agent/... ./internal/sandbox/... ./internal/core/... ./internal/api/... ./internal/config/... -count=1` exit=0、`sandboxd go test ./...` exit=0、两处 `go vet` 无输出；提交范围干净无 push/服务/配置改动；`cmd/pieqi` 5 项 staging 失败确认为基线既有（staging_test.go 旧 configPath 断言 vs `resolveStagingDir(dataRoot)`，均在 `9934fcb` 前存在，本轮 main.go 仅加 token-probe 分派），不阻断。G0/G1/G2 PASS；G4/G5/G6 单测门 PASS、真机门 PARTIAL；G3 PARTIAL；G7 pending。允许进入 Phase 3。
- Phase 2 挂账到 Phase 3：**3.2 前必须完成生产 TransportFactory 接线**（`ManagerConfig`/启动装配注入 `NewSandboxFactory`，当前生产回退 `LocalFactory`）；3.1 需补/复核 transport Close/Kill/Wait 幂等并发、阻塞读写取消、PID 校验 fake、清理顺序四路径及 `-race` 环境（本机无 gcc/CGO_ENABLED=0 无法运行，记录遗留）；3.2 真机门（G3/G4/G5/G6/G7 + 1.4 认证/doctor/两布局/SecretDeny/多轮/TTL/孤儿/5 并发/抢占/杀树/背压）；3.3 文档；3.4 遗留含 `cmd/pieqi/staging_test.go` 既有失败清理建议。

- 2026-12-19 3.1 提交待审计（commit `561f7e7`）：仅测试文件（transport 并发测试 + staging_test 对齐 dataRoot/bin 约定）；无业务代码改动、无无关文件入库；`cmd/pieqi` 全量转绿、清理顺序 11 项 PASS、identity fake 10 项 PASS、vet 无输出；`-race` 因本机 CGO_ENABLED=0/无 gcc 无法执行（raw error 见交接/监督复核）。

- 2026-12-19 3.1 审计 PASS（commit `561f7e7`，台账 `b923ab5`）：独立 supervisor 核验仅测试/台账改动、无业务代码；新增 Local/Pipe Close+Kill+Wait 并发幂等测试 10/10 PASS，既有阻塞读写取消/PID fake/cleanup-order 四路径与全组 11 项 PASS；staging_test 对齐现行 `<dataRoot>/bin` 且未删减覆盖；独立复跑 transport/agent 定向/pipe 定向与全量/core cleanup/cmd 全量/vet 全绿；`-race` 复核无 gcc（CGO_ENABLED=0）属环境遗留。允许进入 3.2；待办：生产 `TransportFactory` 接线。
- 2026-12-19 3.3 文档复审 PASS（commit `6d427e3` + `bea5139`）：ADR-0027 覆盖传输接口/布局/安全边界/认证配置边界/Transport 接口五类主题，onepage 状态与台账一致；首审 REJECT 的不存在 leftovers 引用与 Phase3 过度宣称均已修复（GR/FR 表述已校正）；复审确认无代码/探针/配置改动、无 push。缺少的 leftovers 清单由 3.4 建立。详见 supervision。
- 2026-12-19 3.2 方案 B 审计 PASS（commit `28d4abd`）：写根仅 `home/.codebuddy/projects` + `tmp`，auth/models/settings 等只读副本不可写；生产 LeaseWriteRoots 预建并接入 LeasePlan/transport；真机探针 initialize/session/new/prompt + Write/Read/Bash 工具 + 边界写入拒 + 清理无残留；supervisor 独立复跑全绿；允许按用户指令继续 3.3/3.4/Phase 3 门禁。详见 supervision 与 `docs/notes/sandbox-mvp-option-b-write-roots.md`。
- 2026-12-19 3.2 前置审计 PASS（commit `ef1db3d`）：提交仅 9 个接线/测试文件、无 push/配置/服务改动；生产多 Agent 与旧 UseACP 两处 ManagerConfig 均注入分派工厂（disabled 为 nil），沙箱任务路由 SandboxPipeTransport 且配置/租约/身份缺失 fail-closed（绝不回退 LocalFactory），非沙箱/非任务保持 LocalFactory；WriteRoots 仅来自已物化 LeasePlan write path grants + 条件化共享 git roots，Deny 与物化共用 `resolveTaskDenySpecs`，未改动私有根/ACL；supervisor 独立复跑定向与 core `TestSandbox` 全绿、vet 无输出。3.2 真机端到端仍 BLOCKED 待架构裁决。详见 supervision。

## 3.2 私有根写授权裁决落地（方案 B，2026-12-19）

- 用户裁决：方案 B（最小写面）。允许写仅每任务私有根下 `home/.codebuddy/projects`（CodeBuddy ACP 项目/会话状态）与 `tmp`（任务临时目录）；仍只读：auth 副本、models.json、settings.json、gitconfig/gitconfig-system 及私有根其余目录。详见 `docs/notes/sandbox-mvp-option-b-write-roots.md`。
- 实现：`28d4abd`（`TaskStateWriteRoots` 预建 + 生产 `LeaseWriteRoots` = worktree + 状态目录；transport 自动 `--write-root`；多写根 cleanup 随 LeasePlan 回收）。
- 真机探针：仅上述写根下 CodeBuddy `initialize/session/new/prompt`、Write/Read 与 Bash 工具、permission 放行、只读副本写入拒绝均通过；清理后 `srt-win status` persistent/profile=none。

## 3.2 阻塞事实与裁决建议（BLOCKED，2026-12-19）

- **事实 A（计划 1.4 与现行写根/ACL 不一致）**：计划 1.4 要求 `TEMP/TMP/APPDATA/LOCALAPPDATA` 在 write-root 内；现行 `internal/sandbox/env.go:199-214,270-278` 将这些目录放在 `<dataRoot>/sandbox/tasks/<task>/attempt-<n>/...` 的 `TaskPrivateRoot` 下，但 `internal/sandbox/lease_plan.go:147-173` 的写根默认仅 `task.WorktreePath`（生产 `cmd/pieqi/sandbox_wiring.go` 也未设置 `LeaseWriteRoots`），`TaskPrivateRoot` 未获得 srt-win 写 ACL。真机探针：`srt-win exec --write-root <work> cmd /c mkdir <privateHome>\.codebuddy\projects` → exit=1（拒绝访问）。
- **事实 B（真实 CodeBuddy 在 session/new 失败）**：临时 gated 探针（`SandboxPipeTransport` + `BuildTaskEnv` + `agent.Open(Agent:"codebuddy")`，scratch 内，未入库；auth/models/settings 均 `true`）能启动 CodeBuddy 进程并进入 `session/new`，但因无法写私有 HOME 的本地存储报 `-32603 local_storage_unavailable: EPERM operation not permitted, mkdir '~\\.codebuddy\\projects'`；因此 G3 的 `initialize/session/new/prompt` 真机门在现状下无法通过。环境变量核对：`HOME=USERPROFILE=<TaskPrivateRoot>\home`、`CODEBUDDY_CONFIG_DIR=<...>\home\.codebuddy`、`TEMP/TMP/APPDATA/LOCALAPPDATA` 均在私有根下且沙箱无权写。
- **事实 C（传输生产接线缺口，独立前置）**：`ManagerConfig.TransportFactory` 在生产 `cmd/pieqi`/core 装配无赋值，`pipe.NewSandboxFactory` 无生产引用；探针是测试侧直接注入工厂绕过的。即使修复私有根，3.2 前仍需完成生产 TransportFactory 接线（按 task/Attempt 注入 `SandboxPipeTransport` 与写根/拒绝列表，非沙箱仍走 `LocalTransport`）。
- **事实 D（隔离可行性观测）**：scratch 中 `acl grant --persistent` 同 holder 同时授予 A、B 两写根后，`srt-win exec --write-root A` 写 B exit=1（capability SID 按 `--write-root` 作用域限制）；说明「把私有根纳入任务写根并随任务清理」在写方向可用 capability SID 隔离，但读方向/跨任务访问与 auth 文件可写性仍需架构确认。
- **选项 A（推荐，贴合 1.4 字面）**：把 `TaskPrivateRoot` 作为每任务额外持久写根纳入（e.g. 在创建 lease plan 前确保私有根存在，写入根列表 = 工作写根 + TaskPrivateRoot，transport `--write-root` 与清理同步），并复核 capability SID 下跨任务读/写隔离、auth 文件可写边界与 2.1/2.4 测试/文档。
- **选项 B（最小写面）**：仅为私有根下 CodeBuddy 必需的可写状态子目录建持久写根（如 `home/.codebuddy/projects`、`local_storage`、`logs`、`tmp` 等），auth/只读配置保持不可写；需验证 CodeBuddy 实际写入路径清单且实现更细粒度清理。
- **选项 C（改布局/重定向）**：把私有 HOME/CodeBuddy config 放到当前 worktree 写根内（或通过 env/挂接重定向状态目录），但会改变 1.4/2.1 的「私有根在 dataRoot」与 auth 副本边界/清理策略，需同步修订 ADR/测试。
- **建议**：暂停 3.2 实现等待产品/架构裁决；在裁决前不猜测修改写根/ACL 或放宽私有根权限（fail-closed）。同时把生产 `TransportFactory` 接线列为 3.2 前置实现项。
- **3.2 前置已完成（2026-12-19，commit `ef1db3d`，supervisor PASS）**：生产 `ManagerConfig.TransportFactory` 注入分派工厂；沙箱任务经 `SandboxPipeTransport`（写根=已物化 LeasePlan write path grants + 共享 git roots；deny 与物化同源；缺配置/租约/未知任务/Attempt 不匹配 fail-closed），非沙箱/非任务保持 LocalFactory。私有根写授权/边界仍未改动，仍待选项 A/B/C 的架构裁决。临时探针测试文件已删除、scratch 已清理、`srt-win status` persistent/profile 均为 `none`。
