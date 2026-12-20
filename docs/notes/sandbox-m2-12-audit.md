# 沙箱 v5 M2-12a/b 落地记录：审计事件持久化 + G3-B2 `tool_best_effort` 归类

- 基线：`cc6b03b`（分支 `sandbox-v5`）；本次新增/修改：`internal/sandbox/audit*.go`、`internal/core/sandbox_events.go`、`internal/core/agent_perm.go`、`internal/core/task_runner.go`、`internal/core/sandbox_audit.go` 及对应测试。
- 范围：M2-12a（M1-4 事件接入可注入 `AuditSink`、G3-A 同步落库 fail-closed、G3-B2 工具层 `tool_best_effort` 归类、G3-B3 5157 仅预留枚举）+ M2-12b（独立 SQLite WAL 审计存储、schema/迁移、单写者锁、cursor/ack、保留期清理、导出留痕、脱敏）。
- 红线：`sandbox.enabled` 默认仍 `false`；未接管/重启/停止任何服务，未写真实 `~/.pieqi`，未执行真实 srt-win/MCP/机器级命令；测试全部使用 `t.TempDir()` 临时目录 SQLite。

## 1. 边界声明（必须保留）

- 审计存储是**轻量单写者 SQLite**，不是完整事件平台（不是 Kafka/消息队列/不可篡改审计系统）。
- **不宣称防篡改/合规不可抵赖**：append-only 仅是应用层约定；宿主账户（具有文件写权限的主体）可以直接改写/删除库文件。它只能降低误删/裁剪风险，并把拒绝/策略事件从任务事件流（受 `event_retention` 裁剪）中独立出来。
- **绝不宣称 G3-B 已关闭为结构化 OS 网络拒绝事件**：G3-B1 行为探针（阻断）与 G3-B2 `tool_best_effort` 工具层归类是当前口径；G3-B3 WFP 5157 仅 opt-in 预留，默认不采集；无 5157 不代表网络未被拒绝。
- `tool_best_effort` 永不伪装/升级为 `windows_audit`、`network_proxy` 等权威 OS 来源，也不得产出 `windows_wfp_audit` 伪事件。
- OS/工具层异步事件允许队列降级，但**必须显式计数/健康告警**（`Dropped` / `WriteFailures` / `Degraded`），不静默丢失。
- 库目录需位于宿主私有目录并对沙箱（如 `srt-sandbox`）做 deny-read/deny-write；DB、`-wal`、`-shm` 与锁文件都不应位于任何任务租约内；测试使用临时目录。

## 2. `sandbox_audit_events` schema 与迁移

保留 M0-0 §9.2 冻结列名并扩展 M2-12b 需要字段（`internal/sandbox/audit_store.go`）：

- 核心字段：`seq INTEGER PRIMARY KEY AUTOINCREMENT`（cursor/单调序）、`event_id TEXT NOT NULL UNIQUE`、`ts TEXT NOT NULL`、`event_time TEXT`（与 `ts` 同值）、`event_ts_ns INTEGER`（保留期比较用）、`ingest_time TEXT`。
- 身份字段：`logical_task_id`、`task_id`、`attempt`、`principal`。
- 类型/结论：`event_type TEXT NOT NULL`、`denial_source TEXT NOT NULL`、`verdict`、`reason_code`、`resource_json`（资源摘要）、`operation`、`lease_id`、`applied_revision`、`policy_version`、`parser_version`、`backend`、`contract_version`。
- 去重/载荷：`source_channel`、`source_record_id`、`payload_json`（**脱敏后** JSON）、`acked_at`。
- 索引：
  - `idx_sandbox_audit_task ON (logical_task_id, attempt, seq)`（冻结索引）；
  - `idx_sandbox_audit_type ON (event_type, ts)`（冻结索引）；
  - `idx_sandbox_audit_task_attempt_type_time ON (task_id, attempt, event_type, event_time)`；
  - **唯一部分索引** `idx_sandbox_audit_source_record ON (source_channel, source_record_id) WHERE length(source_channel) > 0 AND length(source_record_id) > 0`（`windows_audit` 源级去重；空来源不冲突）；
  - `idx_sandbox_audit_unacked ON (seq) WHERE acked_at IS NULL`。
- 元数据表 `sandbox_audit_meta(key,value)` 保存 `consumer_cursor`（Ack 后推进）。
- 迁移幂等：`CREATE TABLE IF NOT EXISTS` → `PRAGMA table_info` 检查缺列并 `ALTER TABLE ADD COLUMN`（兼容旧冻结 schema）→ `CREATE INDEX IF NOT EXISTS` → `PRAGMA user_version=1`；重复迁移/旧表升级均在单测覆盖。

## 3. WAL / 同步 / 单写者 / 目录约束

- 打开时强制 `PRAGMA journal_mode=WAL`、`PRAGMA synchronous=FULL`（读回校验必须为 `wal` / `2`）、`PRAGMA busy_timeout=<ms>`（默认 5s，读回校验）、`PRAGMA wal_autocheckpoint=256`，单连接（`SetMaxOpenConns(1)`）。
- **单写者进程锁**：OS 文件锁（Windows `LockFileEx` / Unix `flock` 非阻塞独占）锁 `<dir>/sandbox_audit.lock` + 进程内 `sync.Mutex`；同目录二次 `OpenAuditStore` 返回 `ErrAuditStoreLocked`；进程崩溃由内核释放锁；锁文件不删除避免竞态。
- **WAL checkpoint/大小上限**：每 64 次成功追加检查一次，或 `-wal` 文件大小达到阈值（默认 4 MiB）时执行 `PRAGMA wal_checkpoint(TRUNCATE)`；`Checkpoint()` 可显式调用；`Close` 在关闭连接前 checkpoint（若 checkpoint 失败返回结构化错误但继续关闭以免泄漏句柄）。
- 文件落点：`<Dir>/sandbox_audit.db`（以及 SQLite 自动生成的 `-wal`/`-shm`）与 `sandbox_audit.lock`。生产 `<Dir>` 必须是宿主私有真实路径（见 §9 symlink/备份风险），不能放进任何任务可读写租约。

## 4. API 与游标/ack/保留/导出

`internal/sandbox/audit_store.go` 暴露：

| API | 语义 |
|---|---|
| `OpenAuditStore(AuditStoreOptions)` | 建目录、取单写者锁、设 pragma、幂等迁移、启动异步队列 worker |
| `Append(rec) (AuditRecord, error)` | 同步持久写（`synchronous=FULL`）；返回入库记录（含 seq/event_id）；源级重放幂等返回既有记录；重复 `event_id` 返回 `audit_duplicate_event_id` |
| `Record(rec) error` / `AppendSync` 语义 | 实现 `AuditSink`，供 G3-A 策略事件放行/拒绝前调用 |
| `Enqueue(rec) error` | 有界异步队列（默认 256）；满返回 `ErrAuditQueueFull` 并计数丢弃；实现 `AsyncAuditSink` |
| `Query(AuditQuery) (AuditPage,error)` | 过滤 `TaskID`/`LogicalTaskID`/`Attempt`/`EventType`/`EventTypes`/`Source`/`AfterSeq`/`UnackedOnly`/`Limit`；按 seq 升序；返回 `NextCursor` 与 `HasMore` |
| `Ack(seq)` / `AckUpTo(seq)` / `Cursor()` | 将 `seq <= N` 置 `acked_at`（重复幂等），推进 meta `consumer_cursor`；`Cursor` 返回已 ack 游标 |
| `Cleanup(AuditRetentionOptions) (AuditRetentionResult,error)` | 默认 90 天保留期；只删 `event_ts_ns < cutoff` 且已 ack 且非活跃任务关联的事件；返回删除/保留计数与动作事件 ID；清理动作写 `retention_cleanup` 审计 |
| `Export(AuditQuery, io.Writer) (int,error)` | 按查询流式输出 JSONL，并追加 `audit_export` 动作审计（含导出条数/过滤器摘要） |
| `Checkpoint() error` | 手动 `wal_checkpoint(TRUNCATE)` |
| `Health() AuditHealth` / `DroppedCount()` | `Dropped`、`WriteFailures`、`QueueLen/Cap`、`Degraded`、脱敏后的 `LastError`/时间；`Health` 不阻塞在写者互斥上 |
| `Close() error` | 幂等：关闭队列→等 worker 排空→checkpoint→关库→释放锁 |

保留期保护规则（`Cleanup`）：
- 未 ack（`acked_at IS NULL`）永不删除；
- 活跃任务关联事件（`task_id` 或 `logical_task_id` 在 `ActiveTaskIDs`）永不删除；
- 未超期事件不删；
- 删除后追加 `retention_cleanup` 动作事件；重复清理幂等（第二次 deleted=0，但动作继续留痕）。

## 5. 写失败分档矩阵

| 事件/操作 | 调用路径 | 写失败/异常行为 | 结构化错误/告警 |
|---|---|---|---|
| G3-A 关键策略事件（`tool_invocation` / `permission_evaluation` / `permission_decision`，含 Forbidden/人工审批/拒绝/超时/Abandon） | `PermissionWire` → `persistAudit` → `sink.Record`（同步） | **fail-closed**：不调用 `adapter.Approve`、不展示审批卡、不继续放行；立即 `adapter.Deny`；`Resolve("approve")` 返回错误；任务事件记 `policy_deny` / `reason=audit_write_failed`；不写「审计失败事件」避免递归 | `*sandbox.AuditError{Code: audit_write_failed}`；错误文本脱敏；日志只写 task/req/event 元数据 |
| 自动免审放行 | `tryAutoApprove` 在 `adapter.Approve` 前同步写 decision=auto | 写失败直接返回错误，由 `failClosedAudit` 统一 Deny 一次（不双 Deny） | 同上 |
| G3-B2 工具层 `tool_best_effort` | `RecordToolBestEffort`（同步）/`RecordToolBestEffortAsync`（有队列用队列） | 同步失败返回 `audit_write_failed`；异步队列满/写失败 → `Dropped++`、`WriteFailures++`、`Degraded=true`、warn 日志（脱敏、不含 payload）；不递归写失败审计 | `ErrAuditQueueFull` / `Dropped` / `Health` |
| 异步 OS 事件 | `AuditStore.Enqueue` 有界队列 | 队列满立即拒绝并计数；worker 写失败计数丢弃并告警；`Close` 排空队列（失败同样计数） | 同上，不静默 |
| 库打开/损坏/锁冲突 | `OpenAuditStore` | 锁冲突返回 `ErrAuditStoreLocked`；坏库/pragma/迁移失败返回 `audit_schema_failed`；不静默降级为内存或临时库 | `*AuditError` |
| 清理/导出动作审计失败 | `Cleanup` / `Export` 末尾动作写 | 返回 `audit_cleanup_failed` / `audit_export_failed`（清理若已删会报告错误，重复调用幂等；导出数据已写出但动作未落库时明确报错） | `*AuditError` |
| 关闭后操作 | `Append`/`Query`/`Ack`/`Enqueue`/`Cleanup` | 返回 `audit_store_closed` | `*AuditError` |

## 6. 脱敏（序列化前按字段白名单）

`internal/sandbox/audit_redact.go` 在写入前对整个记录脱敏，`MemoryAuditSink` 与 `AuditStore` 都调用，`payload_json` 不保留自由原文：

- **payload 键白名单**（未列入的键丢弃并写 `omitted_field_count`）：工具名/类型/规范化操作、`verdict`/`reason`/`reason_code`/`decision`/`source`、策略版本/租约/revision/backend、`resources`/`resource`（摘要）、W2 载荷（`refs`/`violations`/`phase`/`detail`/`enforcement`/`detection`/`guarantee`/`git_layout`/`residual_risk`）、G3-B2 分类字段（`classification`/`authoritative_os`/`probe`/`note`/`error_code`/`exit_code`）、保留/导出动作计数等。
- **只存摘要的原始字段**：`command`/`cmd`、`stderr`/`stderr_text`、`stdout`、`env`/`environment`、`headers`、`url`、`input`/`raw_input`、`error`/`error_text`/`message` 一律转为 `<key>_sha256 = sha256:<hex>`，不存原文。
- **文本脱敏**：URL 去 userinfo/query/fragment（`https://host/path?[REDACTED]#[REDACTED]`）；`Authorization`/`Cookie`/`x-api-key`/`api_key`/`token`/`secret`/`password`/`credential` 等键值（含 `PIEQI_HOOK_TOKEN=...` 这类环境变量名）替换 `[REDACTED]`；`Bearer/Basic` 凭据、`ghp_*`、`sk-*`、`xox?-*`、JWT 样式串替换 `[REDACTED]`。
- **资源摘要**：`Resource`/`resources` 去用户 home 前缀（`~`）、脱敏、限长 160 runes，并附 `#<sha256 前 4 字节>`；避免完整个人路径与 URL 查询 token 入库。
- **错误/日志**：`AuditError.Error()`、`Health.LastError`、日志字段均经 `RedactAuditString`；单测用带 token 样本断言 SQLite 数据、WAL/SHM 原始文件字节、Zap 日志、错误文本均不含明文。
- **顶部字段**：`ReasonCode`/`Operation`/`Principal` 也过脱敏；`Resource` 走资源摘要；`EventID`/`TaskID`/`LogicalTaskID`/`SourceChannel`/`SourceRecordID` 保留用于查询与去重。

## 7. 源级去重与 EventID

- `windows_audit` 等有源标识事件：按 `(source_channel, source_record_id)` 唯一索引去重；同源重放（即使调用方生成不同 `event_id`）幂等返回既有行、不新增记录；不能只信任自生成 UUID。
- `event_id` 自身唯一：重复 `event_id` 返回 `AuditCodeDuplicateEventID`（带既有 seq），不是静默覆盖/静默幂等。
- 来源归一化：空来源按 `policy`；未知来源保守归一到 `tool_best_effort`（不当作权威 OS）；`tool_best_effort` 的 `IsAuthoritativeOS()` 恒为 false。

## 8. M2-12a 事件接线与 G3-B2 归类

- 注入点：`PermissionWire.SetAuditSink(sink)`、`TaskRunner.SetAuditSink(sink)`；**默认 nil 保持现状**（非沙箱/未注入时不强制新审计库，`Task.Events` 既有行为与顺序不变，原测试全绿）。`TaskRunner` 新建 ACP wire 时把 sink 传给 `PermissionWire`，并把 sink 传给 `StartW2Attempt`（W2 审计持久化）。
- `PermissionWire` G3-A 同步落库点（写失败 fail-closed）：
  - `onPermissionRequest`：先写 `tool_invocation` → 评估后写 `permission_evaluation` → Forbidden 写 `permission_decision` 后再 `rejectForbidden`；自动免审在 `adapter.Approve` **之前**写 `decision=auto`；超时冷却、`task unavailable`、超时、`Abandon` 均先写拒绝/超时 decision 再 Deny；人工 `Resolve` 在调用 `Approve`/`Deny` 之前写 `manual_allow`/`manual_deny`。
  - 写失败：不调用 `Approve`、立即 `Deny`、记录 `policy_deny` + `audit_write_failed` 任务事件；`Resolve` 返回 `*sandbox.AuditError`（`audit_write_failed`），错误文本脱敏。
- G3-B2 helper（`internal/sandbox/audit_classify.go`）：
  - `ClassifyToolDenialText(text, exitCode)`：识别 `AccessDenied:10013`/`WSAEACCES`、curl 连接失败（`curl: (7)`、`Failed to connect`、`Connection refused`）、Windows WinHTTP/命令行连接错误（`Unable to connect to the remote server`、`WinHttpException`）、`Access is denied`/`Permission denied`、`srt-win`/`sandbox-runtime` stderr。
  - `NewToolBestEffortAuditRecord(ToolDenialInput)` 产出 `event_type=tool_denial`、`denial_source=tool_best_effort`、`verdict=deny`、`reason_code=tool_best_effort_*`；payload 固定 `classification=tool_best_effort`、`authoritative_os=false`、`probe`、`note`（说明不是 OS 证据、无 5157 不代表未拒绝），命令/stderr 仅摘要。
  - 永不产出 `windows_audit`/`network_proxy` 伪事件；**永不产出 `windows_wfp_audit`**。`WFP5157EventID=5157` / `AuditEventTypeWFP5157OptIn` 仅预留枚举，默认路径不采集/不发射。
  - `TaskRunner.recordSandboxToolDenial` 只在 `task.IsSandbox()` 且注入 sink 时调用；写失败 warn 日志脱敏不静默；沙箱任务 stderr/错误在写入任务失败信息前也经 `SanitizeAuditTextForLog` 脱敏。

## 9. `dataRoot` symlink / 备份同步残余风险

- 若 `dataRoot`（或审计库目录）经 symlink/junction/reparse 指向共享位置，DB/WAL/SHM 可能暴露给非预期主体，或被同步盘/备份工具回滚/覆盖（导致已落库审计“消失”或与 WAL 不一致）。生产要求：
  - 启动前解析真实路径并校验不是 symlink/reparse（至少确保位于宿主私有卷目录），对沙箱账户/组显式 deny；
  - 不把审计库放进云同步目录/自动回滚备份目录；备份需在 checkpoint 后一致复制 db（含/或已 checkpoint 的 WAL），恢复需校验（`PRAGMA integrity_check`）；
  - 宿主维护任务清理（保留期）在租约外执行，沙箱内不得触发删除。
- 本次仅文档约束与 `Dir` 参数；未新增路径解析/deny ACL 自动化（见未决项）。

## 10. 测试与结果

- 新增单测：
  - `internal/sandbox/audit_store_test.go`：WAL/FULL/busy_timeout 校验、单写者锁拒绝二次打开、迁移幂等（含旧冻结 schema 升级）、EventID 唯一与 `(channel,record_id)` 去重/重放、Query 过滤/分页 cursor/ack、保留期不删未 ack/活跃任务、清理幂等与动作留痕、Export JSONL + 动作审计 + 脱敏、同步写失败/异步队列满丢弃/健康计数/错误日志脱敏、故障注入（清理/追加/损坏库/关闭后操作）、WAL 崩溃复制恢复与重开。
  - `internal/sandbox/audit_redact_test.go`：命令/env/URL/Authorization/Cookie/token 脱敏、payload 白名单/摘要、资源摘要、SQLite/WAL/日志/错误无明文。
  - `internal/sandbox/audit_classify_test.go`：G3-B2 样本表、未命中不产出、来源权威性边界、无 5157 默认发射、持久化与脱敏、异步路径。
  - `internal/core/sandbox_events_m2_12_test.go`：PermissionWire 三事件同步落库、Forbidden policy deny、自动免审/人工 Resolve 写失败 fail-closed（不 Approve、单次 Deny、结构化错误且不泄密）、TaskRunner G3-B2 归类持久化且非沙箱不产出。
- 命令：`go test ./internal/sandbox ./internal/model ./internal/core`（结果见提交/报告）。

## 11. 未决项与残余风险

- 非不可篡改审计：宿主可改库文件；没有签名链/远程副本/不可抵赖证明（不在本票范围）。
- 生产接线未完成：`main`/配置尚未自动打开并注入 `AuditStore`（`sandbox.enabled` 仍 false；默认 nil 保持现状）；保留期定时维护任务、`GET` 健康暴露、导出 CLI/API 尚未接线；G3-C 覆盖率记录（`sandbox.g3c_audit.enabled` opt-in）未在本票实现，M2-12b 只落表与存储。
- 异步队列仅内存：进程崩溃时队列中未写事件会丢失（仅关键 G3-A 走同步 `synchronous=FULL`）；丢失通过 `Dropped`/`WriteFailures`/`Health` 暴露，但没有跨进程持久化的待写队列。
- 未实现消费者侧 seq 缺口自动检测器（仅有单调 seq、cursor/ack 与丢弃计数）；后续可在维护/健康接口增加 gap 计算。
- G3-B2 只是工具层 best_effort 归类，可能误报/漏报、无 OS 证据、无跨任务归属证明；G3-B3 WFP 5157 仍仅预留，未采集；B2 独立结构化网络拒绝事件按裁决后移。
- `dataRoot` symlink/同步盘风险靠部署约束（§9），尚未在 `OpenAuditStore` 内自动拒收 symlink 路径。
