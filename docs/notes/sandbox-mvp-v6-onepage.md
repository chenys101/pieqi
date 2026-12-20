# 沙箱 MVP 收口一页（2026-12-19）

> **档 A（lean）口径**：本分支从 main 重建，仅保留沙箱 MVP 本体与直接依赖。
> 已剥离 M0-1/M0-2b/M0-4/M0-5/M0-6/M0-8、需求 merge 拆分与 sandboxd 发布/安装工程化
> （installer/Authenticode/autostart/drill）。鉴权回到 main 内网放行 + 外网 Access/tunnel token；
> **档 A（lean）已知限制**：管理 API 鉴权保持 main 行为（内网放行 + 外网 Access/tunnel token），不在 main 之外新增收口；「G5 管理 API 隔离」不在 lean 分支宣称范围（已知裁剪项），`X-Pieqi-Sandbox-Identity` 头方案因生产无注入点、空转已移除。详见 `docs/notes/sandbox-mvp-leftovers.md` 档 A 口径。
> 本文历史记录中涉及宿主凭据/hook token/安装器的描述仅作设计追溯，不代表本分支现行行为。


- 结论：MVP 写隔离主路径落地；Phase 0–2 已 PASS，Phase 3 全部任务（3.1/3.2 前置/3.2 方案 B 状态写根与探针/3.3 文档/3.4 遗留清理）与 Phase 3 全门禁复审 PASS（MVP 范围，未独立重跑项明确挂 leftovers）；授权模型承接 ADR-0026，实现决策见 ADR-0027，私有根写授权按方案 B（最小写面）。
- 请求链路：渠道/HTTP/WebSocket → `internal/core`（TaskRunner/LeasePlan/生命周期/同仓锁/审计）→ `internal/agent`（Manager/Session/ACPAgent）→ `transport`（Local 或 `SandboxPipeTransport` Named Pipe）→ 真实 agent（srt-win 沙箱内）。
- 关键落点：
  - 传输：`internal/agent/transport/`、`internal/sandbox/pipe/`；生产分派 `cmd/pieqi/sandbox_transport_wiring.go`。
  - 写边界/布局：`internal/sandbox/{lease_plan,lease_apply,write_overlay,env,state_write_roots,secret,repo_session_lock,shared_roots,attempt_binding}.go`。
  - 装配/生命周期/回调：`internal/core/sandbox_prod_wiring.go`、`sandbox_transport_wiring.go`、`sandbox_lifecycle.go`、`sandbox_task_fs.go`、`internal/agent/acp_fs_sandbox.go`。
  - Doctor/CLI：`internal/sandbox/token_facts*.go`、`cmd/pieqi/sandbox_wiring.go`、`sandboxd/doctor/`。
- 私有根允许写：`home/.codebuddy/projects`、`tmp`；只读：auth 副本、`models.json`、`settings.json`、`gitconfig*` 及其他私有目录（`docs/notes/sandbox-mvp-option-b-write-roots.md`）。
- 真机证据：Option B 探针（临时未入库，日志已随 scratch 清理）记录 `initialize/session/new/prompt`、Write/Read 工具、permission 放行、projects/tmp 可写、只读副本写入拒绝（内容不变为程序断言）、清理后 `srt-win status persistent/profile=none`；Bash 工具另一次未留日志迭代通过。既有 1.1/1.3 真实 pipe echo/Kill、2.6 真实 doctor 10/10 证据见台账。
- 验证命令：`go test ./internal/agent/... ./internal/sandbox/... ./internal/core/... ./internal/api/... ./internal/config/... -count=1`、`cd sandboxd && go test ./...`、`go test ./cmd/pieqi -count=1`（需 `web/dist` 占位或前端构建）、`go vet ./...`。
- 明确遗留：见 `docs/notes/sandbox-mvp-leftovers.md`（8–10 并发压测、宿主 ACP SDK 集成、sandboxd Exec 替换 transport、auth 短期凭据、-race 环境、3.2 计划项中本次未独立重复执行的真机复验等）。
