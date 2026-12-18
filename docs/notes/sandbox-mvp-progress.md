# pieqi 沙箱 MVP 进度台账

- 计划版本：`pieqi 沙箱 MVP 执行计划（冻结版 · 2026-12-18）`
- 工作分支：`sandbox-mvp/mvp`（自 `sandbox-mvp/cleanup-order-fix` 切出，保留 `9934fcb`）
- 基线：`9934fcb fix(sandbox): 终态清理前先同步关闭 ACP 会话并保证清理幂等`
- 监督机制：每任务提交后由独立 `supervisor` subagent（新上下文、只读审计，不写业务代码、不运行 git 写操作）复核证据并给出 PASS/REJECT/BLOCKED；协调者将裁决原文落盘到 `docs/notes/sandbox-mvp-supervision.md` 并更新本台账。
- 最近更新：2026-12-18

## 任务表

| task | status | commit | evidence | supervisor verdict | notes/risks |
|---|---|---|---|---|---|
| 0.1 清理顺序 bug + 单测 | PASS | `9934fcb` | 已有提交：10 项 `TestSandboxCleanupOrder*` 全绿；全量回归 EXIT 0 | 前置已完成（本轮未重审） | 父提交保留 |
| 0.2 Transport 接口 + LocalStdioTransport 零行为迁移 | PASS | `a3fddc3` | `go test ./internal/agent/... -count=1` 全绿；supervisor 独立复跑 exit=0，详见 supervision 文档 | PASS（2026-12-18） | 新增 `internal/agent/transport`；`acp.go` 迁移 spawn/pipes；改写 `TestClose_GracefulStdinEOF` 使用 transport；非阻塞风险见 supervision |
| 0.3 ACPAgent.Close 限界化 | PASS | `1fd23b3` | `go test ./internal/agent/... -count=1` 全绿；supervisor 独立复跑 exit=0；新增 `TestClose_BoundedWhenWriteBlocked`（3.02s）、`TestClose_ConcurrentIdempotent`、`TestStart_InitFailureReleasesTransport` | PASS（2026-12-18，附环境限制：-race 无 gcc） | -race 因本机无 gcc/cgo 无法运行；已核实非阻塞，列为遗留验证项 |
| 0.4 注入 seam（Attempt/Factory） | PASS | `ccc0f76` | supervisor 独立复跑 agent/core/sandbox 全绿、vet 无输出；新增 transport_seam_test 6 项 | PASS（2026-12-18） | 前置小修 `a4cf147`；非阻塞风险见 supervision |
| 1.1 Named Pipe server（Win32） | PASS | `71a7886` + `a4fb3cc` | supervisor 独立复跑 `go test ./internal/sandbox/pipe -count=3 -v` 全绿；vet 无输出 | PASS（2026-12-18，附缺口：真实沙箱令牌 GR 连通待 1.3/3.2） | 实际 DACL 中 GR 归一为 FR（只读）；Close 并发竞态、跨平台 stub 等非阻塞风险见 supervision |
| 1.2 客户端身份校验 | submitted | `70ddd11` | `go test ./internal/sandbox/pipe -count=3 -timeout 60s` 全绿；新增 identity 单测 9 项（后代/非后代/PID 复用/早于 broker/缺时间/环/深度/无效输入/新鲜快照）与 Windows 真机 2 项（attacker 拒绝+holder 存活、合法子进程接受） | pending | 使用 Toolhelp32 + GetProcessTimes 内核创建时间（等价 CIM Win32_Process.CreationDate）；拒绝仅 Disconnect 不杀进程 |
| 1.3 SandboxPipeTransport | PASS | `16c2697` | supervisor 独立复跑 agent/pipe count=3 全绿、vet/gofmt 无输出；真实 srt-win echo 与 Kill 树门控探针通过；清理核验通过 | PASS（2026-12-18，附非阻塞风险） | 修复 identity fail-open 与沙箱进程创建时间；KillTree PID 复用窗口等风险见 supervision |
| 1.4 私有配置与 env 预置 | submitted | `82f5c93` | `go test ./internal/sandbox ./internal/agent/... ./internal/core -run ...` 全绿；新增 env 单测 3 项（auth/models/settings 私有拷贝、缺 auth 不生成、RemoveAuthCopy）、core 销毁测试、agent iOA 跳过测试；`go vet` 无输出 | pending | 真实 CodeBuddy 缺 auth→Authentication required / 完整预置→session/new+prompt OK 未执行，留待 3.2 真机端到端（需完整沙箱 write-root/lease 接线） |
| 2.1 写根/deny overlay/占位 | pending | — | — | — | — |
| 2.2 布局规则 | pending | — | — | — | — |
| 2.3 同仓单会话锁 | pending | — | — | — | — |
| 2.4 生命周期与取消 | pending | — | — | — | — |
| 2.5 ACP 回调沙箱化 | pending | — | — | — | — |
| 2.6 标题生成/doctor | pending | — | — | — | — |
| 3.1 单测/race/契约 | pending | — | — | — | — |
| 3.2 真机端到端 | pending | — | — | — | — |
| 3.3 文档 | pending | — | — | — | — |
| 3.4 遗留 | pending | — | — | — | — |

## 门禁表

| 门禁 | 状态 | 最近验证证据 |
|---|---|---|
| G0 非沙箱零回归 | PASS（2026-12-18） | supervisor 独立复跑：agent 14.228s、core 183.843s、sandbox 15.492s 全绿，EXIT=0；vet 无输出；关键用例与 0.1 清理顺序 10 项全 PASS |
| G1 Transport 契约 | pending | 0.3 完成后验证 Close/Kill/Wait 与阻塞取消 |
| G2 沙箱管道 | pending | Phase 1 |
| G3 ACP 全流程 | pending | Phase 1/3 |
| G4 安全边界 | pending | Phase 1/2 |
| G5 生命周期 | pending | Phase 2 |
| G6 布局 | pending | Phase 2 |
| G7 清理 | pending | 每个真机门后核对 |

## 审计记录

- 2026-12-18 0.2 审计 PASS（commit `a3fddc3`）：范围仅 5 个 Go 文件、无 push/配置改动、无无关文件；独立复跑 `go test ./internal/agent/... -count=1` exit=0。详见 `docs/notes/sandbox-mvp-supervision.md`。
- 2026-12-18 0.3 审计 PASS（commit `1fd23b3`）：CloseSession 3s 有界、阻塞 Write 测试 3.02s、init 失败释放 transport；-race 因本机无 gcc 无法运行，已核实列为遗留验证项。
- 2026-12-18 0.4 + Phase 0 G0 审计 PASS（commit `ccc0f76`）：seam/Attempt/Factory 链路完整；沙箱失败不回退；独立复跑 agent/core/sandbox 全绿。
- 2026-12-18 1.1 审计 PASS（commit `71a7886` + `a4fb3cc`）：outbound 连通/超时取消/复用/抢占拒绝/实际 DACL 实测通过；真实沙箱 GR 客户端连通列为 1.3/3.2 强制复验项。
- 2026-12-18 1.3 审计 PASS（commit `16c2697`）：SandboxPipeTransport fake 单测 + 真实 srt-win echo/Kill 树探针通过；真实沙箱 GR 连通已由真实探针验证；CodeBuddy ACP initialize 留 3.2。

## 待裁决/风险清单

- 无（0.2 进行中）。
