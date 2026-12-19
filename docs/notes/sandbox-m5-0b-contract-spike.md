# 沙箱 v5 M5-0B：sandboxd 契约 spike

- 状态：验证性 spike（可编译/可测原型 + 契约文档）；**不实现 M5-1/M5-2，不修改任何生产代码**。
- 分支/基线：`m5-0b`，从 `418e757`（`sandbox-v5`）创建。
- 依据：`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-v5-impl-plan.md`（M5-0B/M5-1 裁决）、`docs/notes/sandbox-m0-decisions.md` §14、`docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m3-5-g10-g11-g12.md`、`docs/notes/sandbox-m3-1-a1-card-equivalence.md`。
- 原型位置：`sandboxd/contract/`（package `contract`，仅标准库；M5-1 加 `sandboxd/go.mod` 后可直接作为独立 module 的契约包）。
- 结论：契约形状、版本/能力协商（拒绝未知 required 能力）、LeasePlan revision 握手（无 Snapshot）、流式 Exec 帧状态机（顺序/取消/超时/错误/背压）、ValidateWrite 语义（revision/越界/租约外/禁止路径/同句柄边界）、Events/DenialSource（ACL 拒绝仅 best_effort）、SelfTest 能力背书均已有原型与单测；**fs-helper 与 sandboxd 的职责/协议冲突、TTL 余额单位、同句柄写归属等需 M5-1 拍板（见 §9）**。

## 1. 冻结裁决回顾（本 spike 必须遵守）

- sandboxd 是独立控制面组件：v1 同仓独立 module（`github.com/chenys101/pieqi/sandboxd`，`sandboxd/contract`、`replace ./sandboxd`、独立 tag `sandboxd/vX.Y.Z`）；与 pieqi 编排层边界是版本化契约，不是 pieqi 的 Go interface。
- 两层：**每用户后台进程**（无管理员；Resolve/ValidateWrite/Exec/用户对象 ACL 物化/事件）+ **一次性提权 installer**（WFP、沙箱账户、srt-win、profile grant，仅状态/能力）；**不设 LocalSystem 常驻守护**。控制面命名管道 + DACL 拒绝沙箱账户/capability SID + 对端令牌校验属 M5-2b，不在本 spike。
- `Resolve`/`ValidateWrite`/policy 事件为 pieqi/sandboxd 自研结构化事件；**OS ACL 拒绝没有结构化 OS 事件，只能 `tool_best_effort`**（G3-B B1 分层；永不伪装 `windows_wfp_audit` / `windows_audit` / `network_proxy`）。
- LeasePlan 带 revision 为单一真相；sandboxd 物化并回报 `applied_revision`；**不做 `Snapshot`**。
- 能力声明必须 SelfTest/doctor 实测背书；契约 `{min,max}` 区间求交 + feature flags；未知能力拒绝；不兼容禁用沙箱并给可行动错误。
- 契约接口：`Info / Resolve / Grant / Revoke / ValidateWrite / Exec（流式双向 stdio+stderr+退出码+进程树 Kill）/ Kill / Destroy / Events(cursor+ack) / SelfTest`；无 Snapshot。
- Dsh/bridge 等不在本票；本票只做契约 spike，不启用 `sandbox.enabled`，不执行真实 srt-win/MCP/机器级命令。

## 2. 消息/流式模型

### 2.1 帧与信封（`sandboxd/contract/wire.go`）

- 传输无关的帧格式沿用 fs-helper 窄帧思路：**4 字节大端长度 + JSON 载荷**，单帧上限 `MaxFrameBytes = 1 MiB`（`frame_too_large`）；空帧/截断/非法 JSON/未知字段/尾随数据均返回结构化 `WireError` 并 fail-closed。
- 严格解码：`DisallowUnknownFields` + 拒绝尾随 JSON；`Message` 信封字段：
  - `contract_version`（整数，当前 `1`；不匹配 → `version_incompatible`）
  - `request_id`（必填；响应/流帧复用同一 id；缺失 → `invalid_request`）
  - `kind`（见消息类型；**`snapshot`/`snapshot_result` 明确返回 `snapshot_not_supported`**；未知 → `unsupported_operation`）
  - `payload`（对应 RPC 类型的严格 JSON 对象）+ `error`（`WireError`）
- 消息类型（`MessageKind`）：`hello`/`hello_result`、`lease_plan_apply`/`lease_plan_apply_result`、`resolve`/`resolve_result`、`validate_write`/`validate_write_result`、`exec`/`exec_frame`、`kill`/`kill_result`、`destroy`/`destroy_result`、`events`/`events_result`、`events_ack`/`events_ack_result`、`selftest`/`selftest_result`、`info`/`info_result`。
- 错误码稳定表（`wire.go` 常量，`IsKnownErrorCode` 校验）：`invalid_request`、`protocol_error`、`frame_too_large`、`version_incompatible`、`unsupported_feature`、`unsupported_operation`、`snapshot_not_supported`、`stale_revision`、`lease_not_found`、`out_of_lease`、`operation_not_allowed`、`forbidden_path`、`forbidden_git_pointer`、`forbidden_capability`、`invalid_path`、`path_traversal`、`short_name_8_3`、`unc_device_path`、`colon_ads`、`windows_reserved_device_name`、`unauthorized_reparse_point`、`reparse_not_followed`、`identity_mismatch`、`exec_not_allowed`、`exec_timeout`、`exec_cancelled`、`backpressure_violation`、`stream_sequence_error`、`event_sequence_error`、`event_gap_detected`、`invalid_denial_source`、`capability_unverified`、`selftest_failed`、`internal_error`。
- 语义：每个请求一条结构化响应；失败必须带 `error`/`rejection`，不允许“无错误但无结果”的静默成功（对应 fail-closed 口径）。

### 2.2 流式 Exec（`sandboxd/contract/stream.go`）

- 启动帧 `exec_start` 携带 `ExecRequest`：`contract_version`、`request_id`、`plan_revision`（必须 >0；无沙箱/无已应用计划拒绝，对应“拒绝无沙箱 Exec”）、`task_id`、`attempt`、`principal`、`command`、`timeout_ms`（>0）、`window_bytes`；`request_id` 必须与流一致。
- 帧类型：客户端→服务端 `exec_start` / `stdin` / `cancel` / `window`；服务端→客户端 `started` / `stdout` / `stderr` / `exit` / `error`。`StreamFrame` 带 `contract_version`/`request_id`/`seq`/`kind`/`data`（JSON base64）/`window`/`exit_code`/`reason_code`/`error`。
- **两方向各自独立 `seq`，均从 0 开始严格连续递增**（客户端 `exec_start` 必须 seq=0 且为首帧；服务端 `started` 必须 seq=0 且为首帧；服务端 `error` 可直接以 seq=0 作为首个终止帧）。
- 终止：`exit`（必须有 `exit_code` 或 `reason_code`；`reason_code` 仅允许 `exec_cancelled`/`exec_timeout`）或 `error`（必须是已知错误码）。终止后任何帧 → `stream_sequence_error`；服务端数据帧在 `started` 之前 → `stream_sequence_error`；`seq` 跳号/重复/乱序 → `stream_sequence_error`。
- 取消：客户端 `cancel` 后禁止再发任何客户端帧；服务端必须终止进程树（Job/kill tree 由 sandboxd 实现，本 spike 只固化语义），终止帧 `exit.reason_code=exec_cancelled`（或超时竞态 `exec_timeout`），正常 exit 结果视为协议错误。
- 超时：服务端按 `timeout_ms` 终止进程树，`exit.reason_code=exec_timeout`（或 `error.code=exec_timeout`）；不得静默挂起或当作成功退出。
- 背压：输出流按 `window_bytes`（默认 `DefaultStreamWindowBytes = 64 KiB`）做 credit 流控；`stdout`/`stderr` 数据字节超剩余窗口 → `backpressure_violation`（不消费该帧，可在补充 credit 后重试）；客户端 `window` 帧增加 credit（`window=0` 拒绝）；对称的 stdin credit 由服务端 `window` 帧表达，M5-1 在 stdin 流补全。
- 协议错误/超时/Kill：本 spike 覆盖帧/状态机校验；真实进程树 Kill、管道断开检测与执行器调度留 M5-1/M5-2b。

## 3. Events 结构（对齐 M2-12 / DenialSource）

- wire `Event` 字段（`sandboxd/contract/events.go`）：`seq`（事件流单调序号，>0）、`event_id`、`ts`（RFC3339Nano，解析校验）、`event_type`、`denial_source`、`logical_task_id`、`task_id`、`attempt`、`principal`、`resource`（`kind/value` 路径或 `kind/host/port/protocol` 网络）、`operation`、`verdict`、`reason_code`、`lease_id`、`applied_revision`、`policy_version`、`parser_version`、`backend`、`contract_version`，以及 M2-6b/W2 可选的 `enforcement`/`detection`/`guarantee`。
- 与 **M2-12 schema 对齐**：字段对应 `internal/sandbox/audit.go` 的 `AuditRecord` 与 `sandbox_audit_events` 列；使用 `denial_source`（不是 M0-0 §3.1 样例里的 `source`），入库时 `resource` 序列化进 `resource_json`、`ts` 写 `ts`/`event_time`/`event_ts_ns`。M0-0 旧样例字段映射留在 M5-1 适配层，不改变 M2-12 列。
- 事件类型常量：`tool_invocation`、`permission_evaluation`、`permission_decision`、`check`、`grant`、`revoke`、`network_deny`、`acl_denial`、`exec_denied`。Resolve/ValidateWrite/policy 自研判定用 `check`/`grant`/`revoke` 且 `denial_source=policy`；OS ACL 实际拒绝用 `acl_denial` 且**只能** `tool_best_effort`。
- `DenialSource` 枚举字符串与 `internal/model.DenialSource` 完全一致：`policy` / `network_proxy` / `windows_audit` / `tool_best_effort`。**线格式只接受四个冻结值**；`windows_wfp_audit`（及任何未知值）返回 `invalid_denial_source`，不得改名洗白；`NormalizeDenialSource` 仅作为与 model 对齐的便捷函数（未知 → `tool_best_effort`，空 → `policy`），线协议校验不做静默归一。
- 权威性：`IsAuthoritativeOS()` 仅 `windows_audit`/`network_proxy`；`acl_denial` 事件带权威 OS 来源会被 `ValidateEvent` 以 `invalid_denial_source` 拒绝，只能 `tool_best_effort`（策略层拒绝则 `policy`）。**没有结构化事件 ≠ 拒绝未发生**；`tool_best_effort` 永不升级。
- 事件分页/确认：`EventsRequest{cursor,limit,wait_ms}`（limit 1..1000）；`EventsResult{events,next_cursor,head_seq,dropped}` 校验 seq 严格递增且如 `dropped==0` 则必须连续（缺口 → `event_gap_detected`，`dropped>0` 允许缺口但仍严格递增，对应 M2-12 丢弃计数/健康告警）；`EventsAckRequest{consumer,cursor}` 校验 `cursor <= head_seq` 且非负；`next_cursor` 必须等于本页最后一个 seq（空页沿用 cursor），`head_seq >= next_cursor`。M2-12 现状未实现消费者 seq 缺口自动检测，M5-1 可复用本校验器在消费侧检测。

## 4. ValidateWrite / Resolve 语义

### 4.1 ValidateWrite（`sandboxd/contract/write.go`）

- `ValidateWriteRequest`：`request_id`、`plan`（`LeasePlan{revision, grants}`）、`lease_id`、`operation`（本线仅 `write`/`delete`/`move`）、`requested_path`、`destination_path`（仅 move 必填）、可选 `task_id`/`attempt`/`principal` 身份绑定。
- 纯参考判定 `EvaluateValidateWrite(req, ServerView)` 固定顺序与结果（fail-closed）：
  1. **LeasePlan revision**：`plan.revision == 0` → `invalid_request`；`plan.revision != server.applied_revision` → `stale_revision`（先对账/重握手，不允许旧计划写）。
  2. 路径词法边界（`CanonicalizeLexical`，线协议级近似，真实 OS 解析在 sandboxd）：拒绝 `..`（`path_traversal`）、8.3 短名 `~N`（`short_name_8_3`）、UNC/`\?\`/`\.\`（`unc_device_path`）、冒号/ADS（`colon_ads`）、Windows 保留设备名（`windows_reserved_device_name`）、相对/盘符相对路径（`invalid_path`）；`move` 缺目标 → `invalid_request`，非 move 带目标 → `invalid_request`。
  3. 操作：非 mutation 或租约 `operation` 不匹配 → `operation_not_allowed`；lease 不在 plan → `lease_not_found`；`resource.kind` 非 path 族 → `operation_not_allowed`。
  4. 身份与生命周期：`task_id`/`attempt`（0/负按 1 归一）/`principal` 不匹配、`lease_state != active`、已过期 → `out_of_lease`。
  5. 包含关系：目标（及 move 目标）必须位于租约 `resource.value` 规范化子树内，否则 `out_of_lease`；比较大小写不敏感、按路径分隔边界（不把 `D:/work2` 误判进 `D:/work`）。
  6. 禁止路径（**服务端策略**，不随 wire 下发）：目标/目标子树与服务端 `ForbiddenPaths` 相交（双向包含，含祖先/子目录）→ `forbidden_path`；目标路径出现 `.git` 组件（指针/元数据，含 `.git/config`）→ `forbidden_git_pointer`。
  7. 成功返回 `ok=true`、`canonical_path`、`applied_revision`；**不返回/不编造文件身份**（`Identity` 仅由真正打开并校验句柄的进程填充）。
- **同句柄边界（关键）**：`ValidateWrite` 只是校验/决策；同一句柄（不跟随 reparse、用最终路径/卷 ID/文件 ID 校验并写入；创建校验父目录句柄，删除/重命名校验父/源/目标句柄）的写必须在打开句柄的进程内完成。跨命名管道传 OS handle 不可行，M5-1 必须明确“谁打开句柄、谁写”（见 §9）。本 spike 的纯函数原型不冒充 OS 句柄校验。
- **Resolve 语义**（契约类型 `ResolveRequest`/`ResolveResult`；真实实现留 sandboxd）：不存在路径按“最近存在祖先真实路径 + 规范化后缀”；拒绝 `..`、8.3、UNC/设备路径、冒号/ADS、保留设备名、未授权祖先 reparse（`authorized_reparse_paths` 显式按路径双授）；包含关系基于解析后真实目标。本 spike 只实现词法部分与拒绝码，真实 `realpath/junction/硬链接/同句柄身份` 不能由纯词法冒充。

## 5. 版本/能力协商与 LeasePlan revision 握手

- 协商（`sandboxd/contract/lease.go`）：`HelloRequest{versions:{min,max}, required_features, optional_features}` 与 `ServerProfile{versions, features, backend}`：
  - 版本区间求交，取交集最高版本；无交集 → `version_incompatible`（带双方区间），非法区间 → `invalid_request`；
  - 已知 feature flags：`git_layout:C|D`、`deny_read`、`per_attempt_principal`、`exec_streaming`、`loopback_mode:named_pipe`、`event_sources:policy|tool_best_effort|windows_audit|network_proxy`；
  - **未知 required 能力 → `unsupported_feature`**；已知但服务端不支持 required 能力 → `unsupported_feature`；未知 optional 能力忽略（前向兼容），已知且支持则接受并回显协商结果；
  - Exec 启动时 `ExecRequest.contract_version` 必须等于协商版本（不匹配 → `version_incompatible`）；`SelfTestResponse.contract_version` 同样校验。
- **LeasePlan revision 握手（无 Snapshot）**：`ApplyLeasePlanRequest{request_id, plan, expected_applied_revision}` → `ApplyLeasePlanResponse{ok, applied_revision, error}`：
  - plan 结构校验：revision>0、lease_id 唯一/必填、task_id/principal/resource/operation 合法、ttl_seconds/max_uses ≥0；
  - `expected_applied_revision != 0 && != current_applied` → `stale_revision`（客户端视图过期，先对账）；
  - `plan.revision < current_applied` → `stale_revision`（绝不回退单一真相）；
  - `plan.revision == current_applied` → 幂等成功返回 `current_applied`；
  - `plan.revision > current_applied` → 成功返回新 revision，sandboxd 物化 ACL/文件服务授权并同步回报；
  - **不存在 snapshot 消息类型**：`snapshot`/`snapshot_result` 在信封校验即返回 `snapshot_not_supported`。
  - 未决：同 revision 但不同 grants 内容的冲突检测需要 plan digest（本 spike 未含），见 §9。

## 6. SelfTest 与能力背书

- `SelfTestRequest{request_id, timeout_ms, capabilities, include_optional}`：未知 capability → `unsupported_feature`。
- `SelfTestResponse{ok, contract_version, items, capabilities, error}`：
  - item：`name`、`kind`（`positive`/`negative`/`acl_denial`）、`capability`（可选，需为已知 feature）、`required`、`status`（`pass`/`fail`/`skipped`）、`evidence`、`reason_code`、`denial_source`；
  - `ok=true` 时所有 `required` item 必须 `pass`，否则 `selftest_failed`（失败不得靠状态文件/自报成功）；
  - `capabilities` 中每个能力必须有对应 `capability` item 且 `status=pass` 且 `evidence` 非空，否则 `capability_unverified`；
  - ACL 拒绝探针（`kind=acl_denial`）的 `denial_source` 只能是空或 `tool_best_effort`，带 `windows_audit`/`network_proxy`/`windows_wfp_audit` → `invalid_denial_source`；
  - M5-1 能力声明必须由 doctor/SelfTest 实测背书（正探针写成功、越界/租约外/禁止路径拒绝、凭据读失败、跨 Attempt 拒绝、管理 API 拒绝、ACL 拒绝归类 best_effort 等）。

## 7. 失败、断连与重连语义

- **fail-closed**：协议错误/版本不兼容/未知 required 能力/能力无背书/apply 失败/校验失败均不得静默降级到无沙箱或同进程裸写；不兼容给出可行动错误（升级/重新 doctor/显式确认降级走 Attempt+1，后者不在本契约内自动触发）。
- 请求关联：所有消息/流帧带 `request_id`；服务端必须按 id 关联并拒绝跨 id 帧（原型返回 `protocol_error`）；M5-1 需实现幂等重放窗口（见 §9 未决）。
- **断连**：控制管道断开时在途 Exec 必须由 sandboxd 终止进程树（不能孤儿运行），客户端产出结构化失败并在重连后通过 `Kill`/`Destroy`/reconcile 确认；事件消费从最后 `ack cursor` 续拉，重连不重置 cursor。
- **重连握手**：重新 `hello`（版本/能力可变化，能力回退必须显式失败而非沿用缓存）→ `ApplyLeasePlan` 对账（`expected_applied_revision` 不匹配 → `stale_revision`，先拉取当前 applied/重新物化）→ Events 从 cursor 续拉（`event_gap_detected` 时告警/重建）。
- 超时：Exec 由 `timeout_ms` 终止并产出 `exec_timeout`；RPC 级超时（SelfTest/单次校验/帧读写）由调用方超时 + sandboxd 取消上下文，任何超时不得被当作成功。

## 8. 与现有 fs-helper 窄协议的关系及冲突（M5-1 迁移点）

现状（不改生产代码，仅记录）：`internal/sandbox/fshelper_protocol.go` + `fshelper_server.go` + `fshelper_service.go` 是 pieqi 在每 Attempt 启动的独立子进程窄协议，使用 4 字节大端长度 + JSON、`FsHelperProtocolVersion=1`、最大 64 MiB；单请求单响应顺序处理；7 个操作 `validate_write`/`write_file`/`put_file`/`create_file`/`delete`/`rename`/`ensure_dir`；请求自带完整只读 `LeasePlan`、`LeaseID`、`Operation`、`RequestedPath`、`DestinationPath`、内容与 TaskID/Attempt；真正同句柄校验与写入在 helper 子进程的 `FilesystemService` 内完成。

与 sandboxd 契约的差异/冲突：

| # | 项 | fs-helper 现状 | sandboxd 契约 spike | M5-1 需处理 |
|---|---|---|---|---|
| 1 | 进程/生命周期 | pieqi 按 Attempt 启动/回收 helper | 每用户后台 daemon（M5-2a/2b），无 LocalSystem | 决定 daemon 与 helper 并存或收敛；helper 的 per-Attempt 令牌/进程隔离不能丢，共享状态与重启对账要设计 |
| 2 | 租约真相/revision | 请求自带 `Plan`；`validateWriteLease` 只查传入 grants，不校验 `Plan.Revision` 与权威 applied/current | `LeasePlan.revision` 握手；ValidateWrite 要求 `plan.revision == applied_revision`，落后即 `stale_revision` | helper/sandboxd 都需校验 revision/applied；防重放旧 plan（含 TTL/MaxUses 语义）；明确权威在 pieqi 还是 sandboxd 缓存 |
| 3 | 同句柄写归属 | helper 进程内打开句柄校验并写入（真实同句柄） | 契约接口列 `ValidateWrite`，原型不含 write/putfile/content 操作 | **关键未决**：跨管道不能传 OS handle。若 sandboxd 只做决策，实际写必须仍由打开句柄的 helper 同句柄完成，且 helper 必须信任服务端策略；若 sandboxd 做写，需要扩展 write/stream RPC 并在 sandboxd 内实现 per-Attempt 受限令牌/impersonation |
| 4 | 服务端 Forbidden/Secret/Reparse 策略 | `FsHelperRequest` 不传 Principal/Forbidden/SecretDenies/AuthorizedReparsePaths（`fshelper_server.go` 注释明确拒收）；`ValidateWriteRequest` 的 `Forbidden`/`SecretDenies`/`AuthorizedReparsePaths` 为 `json:"-"`，helper 服务端实际拿不到客户侧策略 | 服务端强制约束（`ServerView.ForbiddenPaths` 不随 wire 下发；ACL/secret deny 服务端物化） | M5-1 必须把 Forbidden/秘密 deny 策略放到可信服务端（plan apply 附带/服务端配置/daemon 进程内策略），不能依赖客户端下发；否则 G7/G9/秘密读隔离不能声称关闭 |
| 5 | 操作面 | 7 个窄写操作 + 内容 | 本 spike 仅 ValidateWrite 决策 + Resolve 类型/Exec/Events/SelfTest/Kill/Destroy；无内容写操作 | M5-1 补全写路径（见 #3），并保持“不暴露任意路径写 API” |
| 6 | TTL 编码 | `LeaseGrant.TTL time.Duration` JSON `ttl`（Go 整数纳秒） | `LeaseGrant.TTLSeconds int64` JSON `ttl_seconds` | 冻结统一 wire 单位并加双向适配/兼容测试；注意纳秒/秒混用会导致租约时长错误 |
| 7 | 帧/流模型 | 4+JSON、64 MiB、单请求/响应、无取消/背压/多路复用 | 4+JSON、1 MiB、request_id/seq 流帧、取消/超时/credit 背压 | 定义控制面帧上限/通道；流式/事件不能复用一次性请求响应语义；协议错误行为需保留 fail-closed |
| 8 | 版本/能力协商 | 单常量 `protocol_version=1`，响应校验；无区间/能力位 | `{min,max}` 区间 + feature flags + 未知 required 能力拒绝 + Exec/SelfTest 版本复核 | M5-1 在控制面 `hello` 实现；fs-helper 若保留需升级协议版本或由 sandboxd 代理背书写入能力 |
| 9 | 错误码 | `FsCode*` + 路径 `Reason*`；`fs_helper_unavailable` 仅客户端；协议错误后永久 broken | 统一错误码表（含 revision/version/stream/event/denial source） | 建映射表，避免同一失败在两侧不同码；`fs_helper_unavailable` 明确归入连接/不可用错误 |
| 10 | Events/SelfTest/Resolve | 无 | 有 | sandboxd 新增；事件入库/审计消费需接 `AuditStore`（M2-12 residual：跨进程队列/seq 缺口检测未实现） |
| 11 | 失败重连 | 任何传输/协议错误标记 broken 并关 helper，后续持续拒绝 | daemon 重连 + hello/plan 对账 + cursor 续拉；fail-closed 不静默降级 | 明确 per-Attempt 失败是否回收重建、daemon 重启后对账与孤儿 ACL/SID reaper（M5-3/M5-6） |

> 另：`internal/sandbox/resolve.go` 的真实 `ResolvePath`（最近存在祖先 realpath、reparse/file identity）比本 spike 的词法校验强得多；M5-1 不能在 sandboxd 里用词法近似替代它。本 spike 的 `CanonicalizeLexical` 只是 wire 边界可测试语义。

## 9. sandboxd 独立 module 边界与 M5-1 落地建议

- **包边界**：`sandboxd/contract` 仅 `package contract` + 标准库，零 `pieqi/internal` 依赖（Go 的 `internal/` 规则也禁止独立 module import 主仓 internal）。当前分支根 module 仍为 `pieqi`，所以文件暂时位于根 module 下可 `go test ./sandboxd/contract`；M5-1 建 `sandboxd/go.mod` 后：
  - module path `github.com/chenys101/pieqi/sandboxd`，包路径变 `github.com/chenys101/pieqi/sandboxd/contract`，本目录文件无需移动；
  - 主仓 `go.mod` 需 `require github.com/chenys101/pieqi/sandboxd v...` + `replace github.com/chenys101/pieqi/sandboxd => ./sandboxd`（或消费方在集成时接入）；
  - root `go test ./...` 不会自动进入 nested module，CI/验收须显式跑 `cd sandboxd && go test ./...`；独立 tag `sandboxd/vX.Y.Z` 与制品/payload hash 元数据（M5-5）对齐；
  - `sandboxd/contract` 不承载命名管道/DACL/对端令牌/ACL 物化/进程管理真实实现（M5-2a/2b/M5-3 等）。
- **M5-1 落地建议（按优先级）**：
  1. 先拍板 §8 #3/#4：确定同句柄写入归属（sandboxd 写 vs sandboxd 授权+fs-helper 写），并把服务端 Forbidden/secret deny 策略放到可信侧；在此之前不要声称 sandboxd 关闭 G7/G9。
  2. 冻结 wire 编码（TTL 单位、帧上限、错误码映射、`contract_version` 类型）与 `LeasePlan` digest/冲突检测；统一 `internal/sandbox` 与契约类型转换适配器。
  3. 建独立 module + `replace`、CI 双跑（root + sandboxd）；实现 `hello` 协商、`ApplyLeasePlan` revision 握手、`ValidateWrite`/`Resolve` 契约到真实 ACL/OS 句柄的适配（fail-closed，缺 srt-win/不兼容不启动）。
  4. 接 `Events` 到 `AuditStore`（字段映射 `denial_source`/`resource_json`，保留 dropped/cursor/ack）；G3-B2 ACL 拒绝统一 `tool_best_effort`，禁止 `windows_wfp_audit` 写入。
  5. 实现 Exec 流式进程管理（per-Attempt 令牌、Job/进程树 Kill、断连/超时回收）、Kill/Destroy、SelfTest doctor 探针；M5-2a/2b 实现每用户后台进程与命名管道安全边界。
  6. 回归现有 M2-4/M2-11/M3-4/M3-5 测试与真机探针；`sandbox.enabled` 默认保持 false 直到 M3-7/M5-6 门禁。
- **未决问题（需后续票/评审拍板）**：
  1. 同句柄写归属与 fs-helper 去留（§8 #3/#4）；跨管道不能传 OS handle。
  2. LeasePlan 同 revision 内容冲突检测（需要 plan hash/digest）；`ApplyLeasePlan` 幂等重放窗口。
  3. 请求幂等/重放：request_id 去重表、TTL、内存/持久化边界；Exec 重连后未知终态如何由 Kill/Destroy 收敛。
  4. 背压/取消的并发语义：stdin 对称 credit、服务端主动取消、超时与 cancel 竞态的 reason_code 细化。
  5. `contract_version` 类型（本 spike 用整数；M2-12 audit 的 `contract_version` 是 TEXT 列，M5-1 需统一映射）；TTL 编码（§8 #6）。
  6. 事件来源权威性：`tool_best_effort` 归类与 `policy` 的边界、`network_deny` 在无结构化事件下的表达；`windows_wfp_audit` 仅在历史文档出现，wire 必须拒绝。
  7. `Resolve` 的真实 OS 语义（junction/硬链接/8.3/UNC/同句柄身份）在 sandboxd 的实现与真机探针；纯词法部分只作 wire 校验。
  8. 控制面传输细节（命名管道名/DACL/对端令牌/帧上限/断连检测）留 M5-2b，本 spike 不做。

## 10. 原型文件与验证性测试

- 新增文件（仅文档 + 独立原型包，不改生产代码）：
  - `sandboxd/contract/wire.go`：帧编解码（4 字节大端 + JSON）、严格 JSON 解码、Message/MessageKind 信封与 Snapshot 拒绝、错误码表；
  - `sandboxd/contract/lease.go`：VersionRange/FeatureFlag/HelloRequest/HelloResponse 协商、LeasePlan/Grant、ApplyLeasePlan revision 握手；
  - `sandboxd/contract/write.go`：FileIdentity、Resolve 类型、ValidateWriteRequest/Result、ServerView、词法路径规范化/包含关系/禁止路径、`EvaluateValidateWrite`；
  - `sandboxd/contract/stream.go`：ExecRequest、StreamFrame 帧类型、严格编解码、`StreamValidator` 顺序/取消/超时/错误/背压状态机；
  - `sandboxd/contract/events.go`：DenialSource 枚举与校验（拒绝 `windows_wfp_audit`/ACL 权威伪装）、Event 结构、Events cursor/ack/缺口检测；
  - `sandboxd/contract/selftest.go`：SelfTest 请求/响应、必需探针与能力 evidence 背书、ACL 拒绝 best_effort 校验；
  - `sandboxd/contract/contract_test.go`：上述行为的单测。
- 定向命令与原始结果：

```text
$ go test ./sandboxd/contract -count=1
ok  	pieqi/sandboxd/contract	1.210s
```

- 测试覆盖：帧/JSON 严格解码与超限/截断；Message 版本不匹配/未知 kind/Snapshot 拒绝；版本区间求交、未知 required 能力拒绝、可选未知忽略；LeasePlan revision 握手/幂等/落后拒绝/重复 lease/序列化；ValidateWrite 成功与 23 类拒绝子用例（revision、租约、操作、遍历/8.3/UNC/设备路径/ADS/保留名、越界、身份/状态/过期、禁止路径/祖先交集、`.git`、move 目标等）与编码往返；流式帧编解码、Exec 版本/缺失字段、正常顺序、乱序/重复/终止后帧、取消、超时、错误终止、背压 credit；Events JSON、DenialSource 对齐、ACL 拒绝仅 best_effort、缺口/重复检测、cursor/ack；SelfTest 未知能力、必需探针失败、能力无证据、ACL 拒绝伪权威来源拒绝。
- 红线声明：未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未写真实 `~/.pieqi`、未改 `D:\code\go\pieqi` 或主 worktree `D:\code\go\pieqi-v5`、未构建 `cmd/pieqi`、未执行真实 srt-win/MCP/机器级命令、未跑 e2e/未绑 3000、`sandbox.enabled` 仍默认 false；仅本地分支 `m5-0b` 提交，未 push。
