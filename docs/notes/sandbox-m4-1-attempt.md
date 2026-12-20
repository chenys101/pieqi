# 沙箱 v5 M4-1 Attempt 正式化 + Attempt+1 创建路径

- 分支：`m4-1`（worktree `D:\code\go\pieqi-v5-m4-1`，基线 `418e757`）
- 范围：M4-1 正式化 `(LogicalTaskID, Attempt)`、显式 Attempt+1 API/最小 UI、`AttemptBaseRef`、复制 Node 依赖/AC、旧 Attempt 保持 failed、下游按 Node completed、事件/租约/审计身份字段对齐。
- 不做：M4-2 跨 Attempt 不继承负探针/租约物化；M4-3 降级确认 UI/`FailureClass` 行为。`sandbox.enabled` 默认仍 `false`，非沙箱行为不变。
- `docs/notes/sandbox-m2-landing.md` 无需修改（本票不改 M2 范围）。

## 1. 契约与语义

### 1.1 身份与 Attempt 正式化

- 执行身份 `(LogicalTaskID, Attempt)`；`TaskID` 每 Attempt 唯一；Attempt+1 **复用** 旧 Attempt 的 `LogicalTaskID`，`Attempt` 递增。
- `TaskStore.Create` 将 `Attempt<=0` 归一为 `1`；`load()` 对旧任务回填 `LogicalTaskID=TaskID`、`Attempt=1`，并给旧事件补齐身份（幂等，仅空时写回）。
- 旧 Attempt 必须为 `failed`；创建 Attempt+1 后**保持 failed**（不就地改 completed），只写：
  - `superseded_by_task_id` / `superseded_at`；
  - 旧任务事件流追加一条 `status` 事件（`已被 Attempt N 接替（task <newID>）`），事件绑定旧 `(LogicalTaskID, Attempt)`。
- 新 Attempt 初始状态为 `planned`；API 缺省 `start=true` 时创建后调用 `runner.Start`（对 planned 先走 `ActivatePlanned` 检查依赖，满足才转 `pending` 开跑；依赖未满足保持 `planned`）。`start=false` 时保持 `planned`，可经现有 `/api/tasks/:id/start` 启动。

### 1.2 AttemptBaseRef

`model.AttemptBaseRef`（`Task.AttemptBaseRef`，JSON `attempt_base_ref,omitempty`）：

| 字段 | 语义 |
|---|---|
| `base_ref` | 新 Attempt worktree 起点：需求 `IntegrationBranch`（合入 tip）优先；否则仓库默认基线；再否则回退旧 Attempt 的 `BaseRef` |
| `commit` | 创建时 `git rev-parse --verify <base_ref>^{commit}` 固化（无 git/失败留空，best-effort） |
| `source_task_id` / `source_attempt` | 被接替的旧 Attempt 身份 |
| `node_id` / `node_status` / `node_completed` | 创建时来源节点（旧 Attempt）状态快照（旧 Attempt failed，`node_completed=false`） |
| `captured_at` | 解析时刻 |

`TaskRunner.projectForTask` 对设置了 `AttemptBaseRef.Commit` 的新 Attempt 以其 commit 作为 worktree 基点（`Project.BaseRef`），避免创建到启动期间合入 tip 漂移。

### 1.3 复制范围（Node 依赖 / AC / 规划上下文）

新 Attempt 从旧 Attempt 复制：
- `RequirementID`、`NodeID`、`Role`、`Skills`、`CoversAC`、`Verify`、`DependsOn`；
- `Prompt`、`Title`、`Agent`、`Model`、`Mode`、`Modes`、`Source` 与 IM origin 字段；
- `SandboxMode`（`sandbox_mode_at_start`）：缺省继承旧 Attempt，可用请求显式覆盖（M4-3 降级将传 `off`）。

不继承（初始权限/审批/运行态不继承）：
- 新 `TaskID`、新 `ClaudeSessionID`/`ACPSessionID`；requirement 票新 `WorktreePath` 留空（由 Start 以 `task/<newTaskID>` 新建 worktree），短路径直接目录（`WorktreePath==ProjectPath`）保持原路径；
- 不复制 `Events`、`Output`、`Error`、`CurrentDecision`、`Interventions`、`Baseline`、`DiffStat`、`ArtifactCheck`、`Usage`、`FailureClass`；
- 审批/免审/租约/凭据不跨 Attempt 继承：新 TaskID 对应新会话/新 hook token/新 Attempt principal；沙箱租约按 `TaskID+Attempt` 绑定，旧 Attempt 租约对新 Attempt 不命中（M4-2 再补负探针与物化接线）。

### 1.4 下游按 Node completed

- `DepsSatisfied` / `TaskStore.depsSatisfiedLocked`（`ActivatePlanned`）解析依赖票所属逻辑节点的**最新 Attempt**（同 `LogicalTaskID`，旧数据回退 `RequirementID+NodeID`），只有最新 Attempt 满足 `NodeDone`（completed 且产物校验非 fail）才算节点完成。
- 下游 `DependsOn` 仍保留原边（指向旧 Attempt ID）；`scheduleReadyDependents` 的显式依赖匹配同时认直接 TaskID 与同一逻辑节点的旧 Attempt，因此新 Attempt 成功后下游照常被唤醒。
- 新 Attempt 未完成/再次失败时下游继续等待。

## 2. API 契约

`POST /api/tasks/:id/attempts`（显式用户动作；挂在 `/api` 组，沿用 host:admin / 远程有效凭据鉴权；hook token 不可调用）。

请求体（全部可选，空 body 等价 `{}`）：

```json
{
  "sandbox_mode": "off|sandbox",
  "sandbox_enabled": false,
  "sandbox": false,
  "idempotency_key": "可选幂等键",
  "start": true
}
```

- `idempotency_key` 也可经 `Idempotency-Key` 请求头传入（body 优先；CORS 已放行该头）。
- `start` 缺省 `true`；`false` 时新 Attempt 保持 `planned`。
- 沙箱模式覆盖若开启沙箱，按 M1-7 能力矩阵校验（claude/sdk-bridge 等不支持 → `400` + `code=sandbox_unsupported_transport`，不落库、不改配置）。

成功响应：`201 Created`（新建）；幂等命中既有 Attempt 返回 `200 OK`：

```json
{
  "task": { "...新 Task 完整对象..." },
  "task_id": "新 TaskID",
  "logical_task_id": "复用旧 LogicalTaskID",
  "attempt": 2,
  "previous_task_id": "旧 TaskID",
  "idempotent": false,
  "attempt_base_ref": { "base_ref": "...", "commit": "...", "source_task_id": "...", "source_attempt": 1, "node_id": "N1", "node_status": "failed", "captured_at": "..." }
}
```

错误码：

| HTTP | `code` | 场景 |
|---|---|---|
| 400 | — | JSON 非法 / `sandbox_unsupported_transport`（结构化字段同 createTask） |
| 404 | `task_not_found` | 来源任务不存在 |
| 409 | `attempt_source_not_failed` | 来源非 `failed`（pending/running/waiting_input/completed/cancelled/planned） |
| 409 | `attempt_in_progress` | 同一 LogicalTaskID 已有活跃 Attempt（planned/pending/running/waiting_input） |
| 409 | `attempt_not_latest` | 来源不是最新 Attempt（且无直接后继记录） |
| 409 | `attempt_already_exists` | 同一来源的后继 Attempt 已存在（终态）且未带匹配幂等键 |
| 409 | `attempt_idempotency_conflict` | 已有后继 Attempt 的幂等键与本次不同 |
| 409 | `attempt_meta_task_not_allowed` | 需求编排 meta 任务（`[plan]`/`[split]`/`[ac]`）不可重试 |

幂等与并发：
- 校验与创建在 `TaskStore` 写锁内一次完成；并发同来源同幂等键只会落一条新 Attempt，其余返回既有 Attempt（`200`, `idempotent=true`）。
- 无幂等键并发：先到者创建，其余返回 `409 attempt_in_progress`。
- 同一来源后续 Attempt 创建须从**最新 failed Attempt** 发起（stale 来源拒绝）。

## 3. 数据模型 / 持久化 / 事件 / 租约 / 审计

- `model.Task` 新增：`attempt_base_ref`、`superseded_by_task_id`、`superseded_at`、`attempt_idempotency_key`（全部 `omitempty`，SQLite 仍存 Task JSON payload，无表结构迁移）。
- `model.TaskEvent` 新增：`logical_task_id`、`attempt`；`TaskStore.AppendEvent` 与 `Create` 统一补齐事件身份（旧事件在 `load()` 回填）。
- `TaskStore.Create` 拆出 `createLocked` 供 Attempt+1 原子创建复用；创建失败/旧任务落盘失败时回滚新任务。
- 租约引用字段对齐：
  - `LeaseGrant`/`LeaseCheckRequest` 已有 `LogicalTaskID`/`TaskID`/`Attempt`/`Principal`；`validateGrant`/`normalizeLeaseGrant` 缺省 `LogicalTaskID=TaskID`（与 `EffectiveLogicalTaskID` 一致），`sameGrant` 兼容旧空值；
  - `LeaseSandbox.Check` 校验 `LogicalTaskID`（与 Attempt/TaskID/Principal 一起绑定）；
  - `ValidateWriteRequest`、`TaskFilesystemOptions`、fs-helper 协议请求透传 `LogicalTaskID` 并在租约匹配/校验中检查。
- 审计：`buildPermissionAuditRecord` / W2 / `tool_best_effort` 既有字段已带 `LogicalTaskID/TaskID/Attempt/Principal`；测试验证新 Attempt 的权限事件/审计记录绑定 `(LogicalTaskID, Attempt=2)`。

## 4. UI / 前端（最小接入）

- 类型/适配：`web/src/types/api.ts`、`web/src/types/task.ts`、`web/src/services/api/client.ts` 增加 `logical_task_id`、`attempt_base_ref`、`superseded_by_task_id`、`sandbox_mode_at_start`、`failure_class` 与事件身份字段。
- API/Store：`services/api/tasks.ts` 新增 `createNextAttempt(taskId, payload)`；`stores/task.ts` 新增 `createNextAttempt`（成功后 upsert 新任务）。
- `SessionHeader.vue`：failed 任务显示「重试」入口（桌面 ghost 按钮 / 移动标题旁文字，`data-testid=session-retry-attempt`，emit `retry`）；`attempt > 1` 时展示 `Attempt N` 徽标。
- `SessionPage.vue` + `useSessionPage.ts`：点击重试弹出内联确认条（非原生 confirm，沿用删除确认口径）「将创建新的 Attempt（新任务），旧 Attempt 保持 failed；新 Attempt 初始不继承旧审批/租约。确认继续？」，确认后调用 `taskStore.createNextAttempt(id, { start: true })` 并跳转新任务；失败 toast 展示后端错误。
- 前端验证（仅本地单测/类型检查，不跑 e2e/3000）：
  - `cd web && npx vue-tsc --noEmit` → exit 0；
  - `cd web && npx vitest run src/features/session/components/sessionHeaderUx.spec.ts src/stores/task.spec.ts` → 2 files / 27 tests passed（含新增 failed 重试入口与 Attempt 徽标用例）。

## 5. 测试与结果

后端定向（不碰 3000；API 测试用 `newG5G6APITestEnv` 临时 `PIEQI_HOME` + `httptest 127.0.0.1:0`）：
- 新增 `internal/core/attempt_test.go`：
  - `TestCreateNextAttempt_CopiesNodeDepsACAndBaseRef`：新 TaskID/同 LogicalTaskID/Attempt+1；Node 依赖与 AC/Verify/Role/Skills/Prompt 复制；`AttemptBaseRef`（集成分支 + commit + 来源节点 failed/未完成）；旧 Attempt 保持 failed + `SupersededByTaskID` + 事件；不继承会话/审批/事件/输出/基线；重开 SQLite 持久化验证。
  - `TestCreateNextAttempt_DownstreamByNodeCompleted`：新 Attempt planned/failed 时下游 `DepsSatisfied=false`；新 Attempt completed 后下游满足，`scheduleReadyDependents` 唤醒下游（下游 DependsOn 仍指旧 Attempt ID）。
  - `TestCreateNextAttempt_RejectsInvalidStatesAndIdempotency`：非 failed 状态/meta 任务/缺失拒绝；同 key 幂等、异 key 冲突、活跃 Attempt 拒绝、Attempt3、stale 来源拒绝；沙箱模式覆盖 `off`；短路径 direct path 语义；8 并发同 key 只落一条。
  - `TestProjectForTaskUsesAttemptBaseRefCommit`：worktree 基点使用 `AttemptBaseRef.Commit`。
  - `TestAttemptIdentity_EventsAuditLeaseBound`：新 Attempt 事件绑定 `(LogicalTaskID, Attempt=2)`；PermissionWire 审计记录绑定新 TaskID/LogicalTaskID/Attempt/Principal；旧 Attempt 租约对新 Attempt `OutOfLease`、新租约命中、`LogicalTaskID` 不匹配拒绝。
- 新增 `internal/model/attempt_test.go`：新字段 JSON/omitempty/round-trip 与事件身份。
- 新增 `internal/sandbox/attempt_identity_test.go`：`LeaseGrant` 逻辑任务 ID 绑定/缺省回退；`ValidateWriteRequest` 逻辑任务 ID 不匹配 `out_of_lease`。
- 新增 `internal/api/task_attempts_test.go`：鉴权（匿名 401、hook token 401/403、host:admin 201）；幂等 201→200、异 key/活跃 Attempt/非 failed 冲突 409、404；请求头 `Idempotency-Key`；需求物化后 Attempt+1 复制 Node/AC/依赖与 `AttemptBaseRef`；沙箱覆盖走 M1-7 门禁 400 且不落库。

命令与结果：
- `go test ./internal/model ./internal/sandbox ./internal/api -count=1` → `ok pieqi/internal/model`、`ok pieqi/internal/sandbox`、`ok pieqi/internal/api`。
- `go test ./internal/core -run 'TestCreateNextAttempt|TestProjectForTaskUsesAttemptBaseRefCommit|TestAttemptIdentity' -count=1` → `ok pieqi/internal/core 3.776s`。
- `go test ./internal/core -count=1`（不传 `GOTMPDIR`）→ `ok pieqi/internal/core 152.372s`。
  - 备注：不要把 `GOTMPDIR` 传给 `go test`；传正斜杠路径会让 `t.TempDir()` 与 `filepath.Dir` 分隔符错配，导致既有 sandbox rewind / host-git 用例假红（同一套用例去掉 GOTMPDIR 后通过）。

## 6. 未决 / 后续票

- **M4-2**：跨 Attempt 不继承的负探针（沙箱内读旧 Attempt 根/凭据/租约拒绝）、租约/凭据/事件持久化物化接线、跨 Attempt 根拒绝真机探针。本票只做身份字段对齐 + 旧租约不继承单测，不宣称 M4-2 通过。
- **M4-3**：降级确认 UI、无沙箱徽标、`FailureClass` 写入与行为；本票 API 已支持 `sandbox_mode` 覆盖，但未做降级判定/确认 UI。
- **UI 验收边界**：仅类型检查 + jsdom 单测；未跑 `web/e2e`、未绑 3000、未构建 `cmd/pieqi`/`web/dist`。
- **默认自动启动**：API 缺省 `start=true` 会调用 `runner.Start`；本批 API 测试均传 `start:false` 避免起真实 agent 进程，自动启动的真实 agent 路径未在本批执行（沿用既有 createTask/Start 路径）。
- **既有口径**：需求 metrics/outcome 仍按 Task 行统计（多 Attempt 行会各计一张票/失败票），未在本票调整；旧事件在 `load()` 回填身份，`event_retention` 裁剪逻辑不变。
