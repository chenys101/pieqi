# 沙箱 v5 M5-5：任务元数据版本记录（contract/backend/payload hash/policy/parser）

- 状态：已实现（仅本地分支 `m5-5` 提交，不 push、不打 tag）。
- 分支/基线：`m5-5`，从 `c482b17`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-m5-5`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-5）、`docs/notes/sandbox-v5-plan.md`（版本记录/可追溯/升级兼容）、`docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m4-1-attempt.md`、`docs/notes/sandbox-m2-12-audit.md`。
- 范围：Task/Attempt 级别版本元数据结构 + 创建/Attempt+1 固化 + SQLite 持久化（JSON payload）+ 旧记录懒回填兼容 + 详情/列表/Attempt API 可读 + 确定性 payload hash + 常量单一来源对齐 + 测试/文档。
- 不做：不改 `sandbox.enabled` 默认 `false`；不改非沙箱行为；不实现 `sandbox_leases` 持久化/真实 sandboxd handshake/升级回滚演练（留 M5-6）；不新增前端展示；不构建 `cmd/pieqi`。

## 1. 字段与结构

`internal/model/version_meta.go` 定义 `TaskMetaVersion`，`model.Task` 新增字段：

```go
VersionMeta *TaskMetaVersion `json:"version_meta,omitempty"`
```

| JSON 字段 | Go 字段 | 来源 / 取值 |
|---|---|---|
| `contract_version` | `ContractVersion int` | 单一来源 `model.SandboxContractVersion = contract.ContractVersion`（`github.com/chenys101/pieqi/sandboxd/contract`，M5-1 wire 契约版本，当前 `1`）。旧/缺失记录为 `0`（unknown，不伪造成当前版本）。 |
| `backend` | `Backend SandboxBackend` | 枚举：`none`（非沙箱默认）、`srt-win`（沙箱模式 v1 目标进程后端）、`fs-helper`（宿主写服务预留枚举，不作 v1 进程后端）、`unknown`（旧/缺失/残缺记录兼容占位）。由任务 `sandbox_mode_at_start` 派生：off → `none`，sandbox → `srt-win`。 |
| `payload_hash` | `PayloadHash string` | 任务执行计划/配置规范化摘要（canonical JSON 的 SHA-256，`sha256:<64 hex>`）；见 §2。旧/缺失为空。 |
| `policy_version` | `PolicyVersion string` | 单一来源 `model.SandboxPolicyVersion = "v5"`；`internal/sandbox.PolicyVersion` 直接别名；`LeaseGrant.PolicyVersion`/审计字段/`core/sandbox_events.go` 统一引用，替换散落的 `"v5"` 字面量。 |
| `parser_version` | `ParserVersion string` | 单一来源 `model.SandboxParserVersion = "1"`；`internal/sandbox.ResolverVersion` 直接别名（全部内置 parser 版本取 `ResolverVersion`）。 |
| `recorded_at` | `RecordedAt time.Time` | 固化时刻（创建/Attempt+1 时 `time.Now()`）；旧记录缺省零值（JSON omitempty）。 |
| `source` | `Source string` | `task_create`（普通创建）/`attempt_next`（Attempt+1 创建）/`legacy_unknown`（加载期懒回填）。 |

- 与 sandboxd M5-1 对齐：`contract_version` 直接消费 `sandboxd/contract.ContractVersion`（`sandboxd/version.ContractVersion()` 同源）；`sandboxd/version.Version` 仍为 `0.1.0-dev` 占位，不写入任务元数据（待真实握手/发布接线，见未决）。
- 与 M1-6/M1-2 对齐：`policy_version` / `parser_version` 与现有租约/审计/Resolver 口径同值，且从现在起共用 model 常量，避免多处硬编码漂移。
- 不存敏感信息：仅版本号、后端枚举、哈希、时间与来源；payload 原文（含路径/凭据等）不入库，哈希摘要也不包含任何凭据或绝对路径（详见 §2 字段白名单）。

## 2. 固化时机与 payload hash

### 2.1 固化时机（创建 / Attempt+1 / 运行期不漂移）

- **统一入口** `TaskStore.createLocked`（HTTP/IM/需求 materialize/reverify/Attempt+1 等所有创建路径最终都经 `Create`→`createLocked`）：
  - 调用 `model.NewTaskMetaVersion(t, source, now)` 生成元数据并强制覆盖 `t.VersionMeta`；
  - `source`：`t.Attempt > 1 || t.AttemptBaseRef != nil` 记 `attempt_next`，否则 `task_create`；
  - **服务端唯一来源**：不信任调用方预填值，API 请求体中的 `version_meta` 字段被忽略（`createTaskReq` 不绑定该字段）。
- **运行期固化**：`TaskStore.Update` 在 mutator 前深拷贝 `VersionMeta`，mutator 返回后强制还原，任何运行期更新（状态/事件/标题等）都不能改写版本元数据；`snapshot`/`Get` 深拷 meta，调用方修改副本不影响 store。
- **Attempt+1**：`buildNextAttemptTask` 只继承/覆盖 `SandboxMode`（缺省继承旧 Attempt；M4-3 降级显式传 `off` 并需确认），不复制旧 `VersionMeta`；`createLocked` 为新 Attempt 重新固化（`source=attempt_next`、新 `recorded_at`、按新模式派生 backend 与新 payload hash）。旧 Attempt 的元数据保持不变，不错误复用旧 Attempt 运行态。策略版本（policy/parser/contract）取固化时刻的当前常量。
- **非沙箱默认**：`sandbox_mode_at_start` 空/off → `backend=none`、`contract_version=1`、`policy_version=v5`、`parser_version=1`、`payload_hash` 确定性摘要；除多出只读元数据字段外行为不变，`sandbox.enabled` 默认仍 `false`。

### 2.2 payload hash（无持久化 LeasePlan 时的配置/计划摘要口径）

当前 `sandbox_leases` 持久化与真实 LeasePlan 载荷留 M5-6，任务创建时尚无租约 payload 结构；按文档以**任务执行计划/配置摘要**作为 M5-5 payload 口径：

```json
{
  "schema": "pieqi.taskmeta.payload.v1",
  "sandbox_mode_at_start": "off|sandbox",
  "backend": "none|srt-win|...",
  "contract_version": 1,
  "policy_version": "v5",
  "parser_version": "1",
  "agent": "claude"
}
```

- canonical JSON：固定结构体字段顺序、`json.Marshal` 无多余空白、值归一（模式 `NormalizeSandboxMode`；backend 小写 trim；policy/parser/agent trim）；不含 map，顺序确定性。
- 摘要：`sha256:<hex(sha256(canonicalJSON))>`。
- 敏感性：`sandbox_mode_at_start` / `backend` / `contract_version` / `policy_version` / `parser_version` / `agent` / `schema` 任一变化都会改变哈希；同输入跨进程/跨次数稳定。
- 边界：只覆盖上述字段，不含租约 grant 明细、路径清单、凭据或环境变量；后续若接入租约 plan payload，须升级 `schema` 常量而不是静默改变 v1 语义。

## 3. 持久化、迁移与兼容

- **SQLite**：Task 整体以 JSON payload 存 `tasks.payload`，`VersionMeta` 走 `omitempty` 随 payload 存取；**无表结构迁移**，迁移/打开幂等（`internal/store/sqlite` 既有 schema 不变）。
- **旧任务/旧 DB 缺失**：`TaskStore.load()` 在既有 `LogicalTaskID/Attempt` 回填旁调用 `model.BackfillTaskVersionMeta(&t)`：
  - 无 `version_meta` → 回填 `{contract_version:0, backend:"unknown", source:"legacy_unknown"}`（policy/parser/payload_hash 空、recorded_at 零值），并持久化；
  - 重复打开幂等（第二次不再变更/不重写当前版本）；
  - 旧 JSON→SQLite 迁移（`MigrateJSONTasks`）后同样经 `load()` 懒回填；
  - 残缺记录（如 `backend` 为空）：只把 backend 归一为 `unknown` 并保留已记录的其他字段，不编造当前 policy/parser/contract 为历史事实。
- **非法/缺失输入 fail-closed / 兼容策略**：
  - 新任务生成侧：`NewTaskMetaVersion(nil task)` / 空 `source` 返回错误，`createLocked` 失败且不落库/不污染内存索引；`sandbox_mode_at_start` 非法值按既有 `NormalizeSandboxMode` 不视为沙箱（与现有行为一致，不升级权限）。
  - 旧数据读取侧：缺失/残缺按 unknown/空兼容读，绝不把未知记录提升为“当前版本已记录”或改变沙箱授权/行为；元数据不参与放行决策（放行仍由现有策略/租约/`sandbox.enabled=false` 门控决定）。

## 4. API 可读性

按既有 API 风格，`model.Task` 直接序列化，`version_meta` 自动随以下响应返回（无需新路由/DTO 复制）：

- `POST /api/tasks` 201 响应 `task.version_meta`（`source=task_create`，非沙箱 `backend=none`）；
- `GET /api/tasks/:id` 详情 `version_meta`；
- `GET /api/tasks` 列表 `TaskSummary` 内嵌 `Task`，含 `version_meta`（轻量视图仍不下发 events/baseline/output）；
- `POST /api/tasks/:id/attempts` 201/幂等 200 响应 `task.version_meta`（`source=attempt_next`；旧 Attempt 元数据不变）；
- 旧任务详情/列表返回懒回填后的 `backend=unknown` / `contract_version=0` / `source=legacy_unknown`；
- 客户端请求体中的 `version_meta` 被忽略（服务端生成，不接受伪造）。

## 5. 测试与结果（2026-12-16，本 worktree，全部临时目录/httptest 127.0.0.1:0）

新增/修改测试：

- `internal/model/version_meta_test.go`：payload hash 确定性/归一化/变更敏感性（模式、backend、contract、policy、parser、agent、schema）；非沙箱默认（backend none / contract 1 / policy v5 / parser 1）、沙箱 backend srt-win；nil task/空 source fail-closed；默认 Task omitempty；旧 JSON 缺失兼容读取与 Effective legacy；懒回填幂等；残缺记录仅归一 backend；round-trip。
- `internal/core/version_meta_test.go`：创建写 meta、Update 冻结（mutator 篡改无效）、snapshot 深拷；关闭重开持久化；旧 payload 无 meta + 残缺 meta 懒回填、幂等、旧 JSON 迁移回填；Attempt+1 新 meta（source/backend/hash 变化、旧 Attempt 不变、降级 off → none、持久化）；版本常量对齐。
- `internal/api/task_version_meta_test.go`：`newG5G6APITestEnv` 临时 `PIEQI_HOME`/SQLite + `httptest 127.0.0.1:0`；POST /api/tasks（伪造 version_meta 被忽略）、GET 详情、GET 列表可读；Attempt+1（沙箱 failed → 降级 off + confirm）meta 变化、旧 meta 不变、幂等重试同 meta。
- `internal/sandbox/version_alignment_test.go`：`ResolverVersion==model.SandboxParserVersion`、`PolicyVersion==model.SandboxPolicyVersion`、`sandboxd/version.ContractVersion()==model.SandboxContractVersion`、全部内置 parser 版本一致。

命令与原始输出：

```text
$ go test ./internal/model -run 'TestTaskMeta|TestNewTaskMeta|TestTaskVersionMeta|TestSandboxFields|TestTaskSummary|TestAttemptFields' -count=1
ok  	pieqi/internal/model	1.349s

$ go test ./internal/core -run 'TestTaskVersionMeta|TestTaskStore_CreateGet|TestTaskStore_CreateFillsDefaults|TestLogicalTaskID|TestCreateNextAttempt' -count=1
ok  	pieqi/internal/core	6.076s

$ go test ./internal/sandbox -run 'TestVersionConstantsAligned|TestResolver_ParserVersionInRequest' -count=1
ok  	pieqi/internal/sandbox	0.369s

$ go test ./internal/model ./internal/sandbox ./internal/api -count=1
ok  	pieqi/internal/model	1.384s
ok  	pieqi/internal/sandbox	14.457s
ok  	pieqi/internal/api	33.053s

$ go test ./internal/core -run 'TestTaskStore|TestLogicalTaskID|TestCreateNextAttempt|TestAttempt|TestM4|TestTaskVersionMeta|TestM31' -count=1
ok  	pieqi/internal/core	10.354s

$ go test ./internal/store/... ./internal/config -count=1
?   	pieqi/internal/store	[no test files]
ok  	pieqi/internal/store/sqlite	2.426s
ok  	pieqi/internal/config	2.664s

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	150.185s
```

- 未运行 e2e、未绑定 3000、未构建 `cmd/pieqi`；`sandbox.enabled` 默认仍 `false`。

## 6. 未决 / 后续票

- **M5-6 升级/回滚演练**：版本元数据的真实升级兼容矩阵、回滚/repair/崩溃后对账回收演练（本票只做字段/固化/迁移/兼容读取，不宣称升级演练通过）。
- **sandbox_leases 生产接线**：`sandbox_leases` 建表/持久化/重启对账（M2-4 遗留、M5-6）未在本票实现；因此 payload hash 目前是任务计划/配置摘要口径，尚未纳入持久化 LeasePlan grants payload（接入时升级 payload schema，不静默改 v1 语义）。
- **真实 sandboxd handshake 写入**：`backend=srt-win` 是 v1 目标后端选择，不是运行时自证；真实 `Hello/协商` 返回 backend/contract_version 与 sandboxd 制品版本写入任务/审计留 M5-2b/M5-3/M5-6 接线。
- **审计 TEXT 列映射**：`sandbox_audit_events` 已有 contract/policy/parser/backend 列并与本票共用 policy/parser 常量口径；任务元数据到审计记录的端到端关联写入待生产接线。
- **`fs-helper` backend**：仅预留枚举（`fs-helper` 是宿主写服务，不是 v1 进程沙箱后端）；是否在任务元数据中记录写服务后端/版本需后续契约决定。
- **前端展示**：本票只保证 API 可读与最终报告/审计可用；UI 展示版本元数据不在范围。

## 7. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-5`（分支 `m5-5`）并本地 commit；未 push、未打 tag，未改主 worktree `D:\code\go\pieqi-v5` / 主分支，未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死 pieqi、未调用 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`（测试全部 `t.TempDir()` / 临时 `PIEQI_HOME` + httptest `127.0.0.1:0`）；未运行 e2e、未执行真实 srt-win/MCP/机器级命令、未构建 `cmd/pieqi`。
- `sandbox.enabled` 默认仍 `false`，非沙箱任务行为不变；无临时目录 `.tmp-m5-5` 残留。
