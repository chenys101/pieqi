# 沙箱 v5 M1 落地记录与风险

- 状态：随 M1-4 / M1-5 / M1-6 / M1-7 逐票追加
- 基线：`685bfce`（M1-3 之后）

## M1-4 事件模型（ToolInvocation / PermissionEvaluation / PermissionDecision + DenialSource）

- 事件类型：`model.EventToolInvocation` / `EventPermissionEvaluation` / `EventPermissionDecision`（旧 `tool_use`/`tool_result` 保留，旧前端忽略未知事件类型）。
- `DenialSource`：`policy` / `network_proxy` / `windows_audit` / `tool_best_effort`；`tool_best_effort` 永不升级为权威 OS 事件（`IsAuthoritativeOS()` 仅对 `windows_audit` / `network_proxy` 为 true）。
- 发射点：
  - ACP 工具调用：`internal/core/agent_toolcall.go`（每条新 `tool_use` 追加 `ToolInvocation`，按 ToolUseID 去重/补全）；
  - 权限请求/判定：`internal/core/agent_perm.go`（每次请求必产 `ToolInvocation` + `PermissionEvaluation` + `PermissionDecision`；免审 `decision=auto`；forbidden 产 `policy_deny`；人工/超时/放弃也产 decision）；
  - print 路径：`internal/core/task_runner.go`（stream `tool_use` 产 `ToolInvocation`；HookService pending/decision 产 evaluation/decision）。
- 只读标记：payload 带 `read_only=true`（基于 Resolver/`DowngradeReadonlyPermission` 判定），前端后续据此不把只读调用渲染成审批卡；本批不改前端。
- 单调 `seq`：全部走 `TaskStore.AppendEvent`，沿用任务事件序号。

### 已知风险 / TODO（M2-12）

- **eventRetention 裁剪**：这些事件存在 `Task.Events` 中，受设置页 `event_retention` 上限裁剪（丢弃最旧事件）。它们不是不可变审计记录；权威审计须落独立 append-only 表 `sandbox_audit_events`（M2-12b），不受 `eventRetention` 裁剪，并带 cursor/ack/丢失检测。
- M2-12 之前不得把任务事件流当作合规审计证据。
- M1-5 持久化：LeaseManager 本批为内存实现；`sandbox_leases` SQLite 表/迁移/重启对账按 M0-0 §9.1 设计，留 M2-4/M5-6（本批仅类型/接口 + 内存状态，契约测试覆盖 revision/TTL/MaxUses/幂等）。

## M1-5 LeasePlan / LeaseGrant 契约与 revision 语义

- 新增 `internal/sandbox/lease.go`、`internal/sandbox/lease_sandbox.go`：`Resource` / `Operation` / `LeaseGrant`（TaskID+Attempt+Principal+Resource+Operation+TTL/MaxUses/PolicyVersion）/ `LeasePlan` / `LeaseManager` 接口与 `MemoryLeaseManager` 内存实现。
- revision 语义：`Grant`/`Revoke`/`RevokeTask` 同步返回 applied revision；`ValidateApplied` 仅 `applied == current` 放行（stale 返回 `ErrStaleRevision`）；apply 失败（非法 grant/冲突绑定）不改 revision 且 fail-closed。
- 幂等：相同 Grant 重复调用不递增 revision、不复活已撤销租约；Revoke 不存在/已撤销返回当前 revision。
- TTL/MaxUses：`CheckLease` 到期拒绝（`lease_expired` / `max_uses_exhausted`），`Consume` 计入使用次数；租约绑定 Attempt，不跨 Attempt 继承。
- `Sandbox.Check` 占位接入：`NoSandbox` / 默认关（`LeaseSandbox{Enabled:false}` 或 Manager=nil）恒 `InLease`；启用后按 revision/身份/资源/操作/TTL/MaxUses 判定，未命中返回 `OutOfLease`（强制人工，不直接 Forbidden）。
- 持久化：本批仅内存状态；`sandbox_leases` SQLite 表/迁移/重启对账按 M0-0 §9.1 留 M2-4/M5-6（本批不建表，已在 M1-4 风险节记录）。

## M1-6 沙箱配置 / 能力矩阵骨架 + 字段落地

- `internal/config`：新增 `sandbox` 段（`enabled=false` 默认、`g3c_audit.enabled=false`、`on_failure` 仅兼容读取）；`config.example.yaml` 同步且不写 on_failure。
  - `sandbox.on_failure`（含 `fallback`/未知值）加载期 Deprecation 告警并清空忽略（禁止 fallback/静默降级）。
  - M0–M1 启用门：`sandbox.enabled=true` 加载期告警并强制关闭（默认 false 不改变现有任务行为）。
  - `listen_addr` 保持只在 `server` 段，不混入 sandbox。
- `internal/model`：`Task.SandboxMode`（JSON `sandbox_mode_at_start`，omitempty；默认空/off，旧任务兼容）与 `Task.FailureClass`（omitempty）；`Requirement.SandboxEnabled`（JSON `sandbox_enabled`，默认 false）；`NormalizeSandboxMode`/`IsSandbox` 等 helper。
- `internal/api` 需求创建/PATCH 支持 `sandbox_enabled`；`internal/core/plan_materialize.go` 物化时按需求快照 `SandboxMode`（false 留空，保持旧任务 JSON 不变）。
- 能力矩阵骨架见 M1-7（`internal/agent/capability.go`）。

## M1-7 能力矩阵与 sdk-bridge 传输禁用

- 新增 `internal/agent/capability.go`：agent×transport 能力矩阵 `SandboxCapabilities()`（claude 依次 sdk-bridge/print，ACP 系 qoder/dsh/codebuddy/cursor 为 acp）。
  - `claude/sdk-bridge` 标记不支持沙箱，`reason_code=sandbox_unsupported_transport`；hint 明确要求用户显式切 `print` 或改用 ACP agent，并提示切换传输的会话连续性影响；配置不会被自动修改。
  - `CheckSandboxTransport(agentName, transport)` 返回结构化 `*SandboxTransportError`（code/agent/transport/supported_transports/hint）。
- 任务创建门禁：`POST /api/tasks` 支持可选 `sandbox_mode` / `sandbox_enabled` / `sandbox` 标记沙箱任务（默认关闭）；沙箱任务若 agent×transport 为 sdk-bridge 在落库前拒绝，返回 HTTP 400 + `code=sandbox_unsupported_transport`（结构化字段含 hint/supported_transports），不静默回退 print/ACP、不自动换传输。
- planned 启动门禁：
  - `POST /api/tasks/:id/start` 对已存在沙箱 planned 票 fail-closed（返回结构化错误、状态保持 planned、不改配置/传输）；
  - `internal/core/dag_schedule.go` `startPlannedTasks` 在激活前按同一能力矩阵跳过（skip reason `sandbox_unsupported_transport`）；
  - `internal/core/task_runner.go` `Start`/`StartRich`/`run` 启动前同一门禁（planned 保持 planned；pending 置 failed 带结构化错误文案）。
- 传输来源：`Server.effectiveClaudeTransport()`（运行期设置 `agents.claude_transport` > 配置 `agents.claude.transport` > 默认 sdk-bridge）；`TaskRunner.SetClaudeTransport` 由 main 启动与设置热应用注入（默认 sdk-bridge）。
- 能力矩阵查询：`GET /api/agents` 新增 `claude_transport` 与 `sandbox_capabilities` 字段（内部可查 `agent.SandboxCapabilities()` / `agent.SandboxCapabilityFor`）。
