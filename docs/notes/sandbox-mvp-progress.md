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
| 0.4 注入 seam（Attempt/Factory） | submitted | `ccc0f76` | `go test ./internal/agent/... -count=1` 全绿（agent 14.295s / claude 3.707s / bridge 3.176s / transport 1.902s）；`go vet ./internal/agent/... ./internal/core/...` 无输出；新增 transport_seam_test 6 项 | pending | 前置小修 `a4cf147`（transport 阻塞读测试稳定性）；Phase 0 全门禁证据见 G0 |
| 1.1 Named Pipe server | pending | — | — | — | — |
| 1.2 客户端身份校验 | pending | — | — | — | — |
| 1.3 SandboxPipeTransport | pending | — | — | — | — |
| 1.4 私有配置与 env 预置 | pending | — | — | — | — |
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
| G0 非沙箱零回归 | pending（待 supervisor 复核） | `go test ./internal/agent/... -count=1` 全绿；`go test ./internal/core/... -count=1` → `ok pieqi/internal/core 173.631s`；`go test ./internal/sandbox/... -count=1` → `ok pieqi/internal/sandbox 16.137s`；`go vet` 无输出 |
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

## 待裁决/风险清单

- 无（0.2 进行中）。
