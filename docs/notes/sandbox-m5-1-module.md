# 沙箱 v5 M5-1：sandboxd 独立 module 骨架 + 版本化契约/能力协商/LeasePlan revision 握手

- 状态：已实现（仅本地分支 `m5-1` 提交，不 push、不打 tag）。
- 分支/基线：`m5-1`，从 `8deb9ea`（`sandbox-v5`）创建；工作位置仅 worktree `D:\code\go\pieqi-v5-m5-1`。
- 依据：`docs/notes/sandbox-v5-impl-plan.md`（M5-1 定义/裁决 10）、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m5-0b-contract-spike.md`、已合入的 `sandboxd/contract/*`。
- 范围：独立 module 骨架 + 契约层版本/能力协商、TTL wire 单位冻结、LeasePlan revision 握手与同 revision 内容冲突检测（无 Snapshot）、最小入口占位与文档；**不实现** daemon 生命周期、命名管道/DACL、安装器、真实 ACL/srt-win 适配、同句柄写入（留 M5-2a/M5-2b/M5-3 等后续票）。`sandbox.enabled` 默认仍 `false`。

## 1. module 布局与 replace/import 关系

```text
sandboxd/
  go.mod                 module github.com/chenys101/pieqi/sandboxd, go 1.25.0, 仅标准库
  README.md              module 布局/tag 规则/测试命令
  contract/              版本化契约（package contract，保留 M5-0B 全部文件与测试）
  version/version.go     制品版本/模块路径/契约版本单一来源
  cmd/sandboxd/main.go   M5-1 最小入口骨架（仅 -version / -capabilities，无 daemon）
```

- **独立 module**：`sandboxd/go.mod` 声明 `module github.com/chenys101/pieqi/sandboxd`；`sandboxd/contract` 只依赖标准库，**不 import `pieqi/internal`**（Go 的 `internal/` 规则也禁止独立 module 这样做）。`cd sandboxd && go test ./...` 独立可跑。
- **根 module 关系**：根 `go.mod` 增加：

  ```text
  require github.com/chenys101/pieqi/sandboxd v0.0.0
  replace github.com/chenys101/pieqi/sandboxd => ./sandboxd
  ```

  当前生产代码尚未 import 该契约（M5-2b 控制面接线时再引入）；`replace` 固定本地路径，避免独立 tag/版本节奏与主仓发布耦合。
- **nested module 测试口径**：Go 不会把 nested module 纳入根 `./...`；实测根目录 `go test ./sandboxd/...` 报 `directory prefix sandboxd does not contain main module or its selected dependencies`（加 require/replace 后仍报 `main module (pieqi) does not contain package pieqi/sandboxd/cmd/sandboxd`），这是 Go module 边界而非配置错误。验收/CI 须**双跑**：
  - `cd sandboxd && go test ./... -count=1`
  - 根目录 `go test github.com/chenys101/pieqi/sandboxd/... -count=1`（经 require+replace）
  - 根 `go test ./internal/...` 不受影响。
- **独立 tag 规则**：制品/契约版本使用 `sandboxd/vX.Y.Z`（与主仓 tag 分离；本票**不打 tag、不 push**）。`version.Version` 当前为占位 `0.1.0-dev`，正式发布由 M5-3/M5-5 打包流程与签名/制品 hash 元数据对齐；`version.ContractVersion()` 直接取 `contract.ContractVersion`（单一来源）。
- **最小入口骨架**：`cmd/sandboxd` 只支持 `-version` 与 `-capabilities`（输出 `version`/`module`/`contract_version`/`profile`/`daemon_implemented:false`）。`profile.features` 故意为空、`backend="unimplemented"`——**不虚报能力**（能力声明后续必须由 SelfTest/doctor 实测背书）；不常驻、不监听、不建命名管道、不安装、不执行任何机器级命令；本票未产出二进制。

## 2. 契约语义（M5-1 冻结）

### 2.1 版本与能力协商

- `VersionRange{min,max}` 闭区间：双方区间合法（`min>=1 && max>=min`）否则 `invalid_request`；求交取共同区间**最高版本**；无交集返回 `version_incompatible`（带双方区间）。
- `HelloRequest.request_id` 必填，缺失返回 `invalid_request`（M5-1 补严）。
- 能力协商：未知 `required_features` → `unsupported_feature`；已知但服务端不支持 required → `unsupported_feature`；未知 `optional_features` 忽略（前向兼容）；已知且服务端支持的 optional 回显；required 全部回显并去重。
- 冻结 feature flags：`git_layout:C|D`、`deny_read`、`per_attempt_principal`、`exec_streaming`、`loopback_mode:named_pipe`、`event_sources:policy|tool_best_effort|windows_audit|network_proxy`。
- Exec 启动 `ExecRequest.contract_version` 与 SelfTest 响应 `contract_version` 必须等于 `ContractVersion`（不匹配 → `version_incompatible`；沿用 M5-0B 原型与测试）。

### 2.2 TTL wire 单位冻结（M5-0B 未决项）

- 线格式**唯一单位**：`LeaseGrant.ttl_seconds`（int64，**整秒**）；`internal/sandbox.LeaseGrant.TTL` 是 Go `time.Duration`（JSON 整数纳秒），**禁止**把纳秒整数直接写入 `ttl_seconds`。
- 适配函数（契约层）：`LeaseGrant.TTL() time.Duration` 返回 `ttl_seconds * time.Second`；`TTLSecondsFromDuration(d)` 要求 `d >= 0` 且为整秒，负数或含亚秒余量返回 `invalid_request`（fail-closed，不静默取整）。
- `ValidateLeasePlan` 要求 `ttl_seconds >= 0`、`max_uses >= 0`（0 允许，表示不按该项限制/沿用既有语义）；严格解码拒绝旧 `ttl`（纳秒）字段（`DisallowUnknownFields`）。测试 `TestM51TTLWireUnitFrozen` 覆盖。

### 2.3 LeasePlan revision 握手（无 Snapshot）

- 结构校验 `ValidateLeasePlan`：`revision > 0`；`lease_id` 必填且 plan 内唯一（重复 → `invalid_request`）；`task_id`/`principal`/`resource.value` 必填；`operation` 合法；`ttl_seconds`/`max_uses >= 0`。
- 状态迁移 `ApplyLeasePlanState(current AppliedLeasePlanState, req)`（`AppliedLeasePlanState{Revision,Digest}`）：
  - `expected_applied_revision != 0 && != current.Revision` → `stale_revision`（客户端先对账；0 为通配）；
  - `plan.revision < current.Revision` → `stale_revision`（绝不回退单一真相）；
  - `plan.revision == current.Revision`：摘要一致 → 幂等成功（返回当前 revision/摘要）；摘要不一致（同 revision 不同 grants）→ `stale_revision`，状态不变；
  - `plan.revision > current.Revision` → 成功，记录新 revision 与摘要；
  - 所有失败均返回原状态（fail-closed，不部分推进）。
- 旧接口 `ApplyLeasePlan(currentApplied uint64, req)` 保留为无摘要状态包装（M5-0B 测试兼容）；`ApplyLeasePlanResponse` 新增可选 `plan_digest` 字段。
- **Plan digest**（M5-0B 未决项）：`PlanDigest(plan)` 先按 `lease_id` 排序 grants（同内容不同顺序等价），再对规范化 JSON 取 SHA-256 hex；经 JSON 往返稳定。
- **无 Snapshot**：信封校验对 `snapshot` / `snapshot_result` 返回 `snapshot_not_supported`；错误码表冻结不变（未新增错误码，`IsKnownErrorCode` 测试全表覆盖）。

### 2.4 Forbidden / SecretDenies / Reparse 策略字段（M5-1 决定）

- **M5-1 不在 wire 扩展这些字段**：`ApplyLeasePlanRequest`/`LeasePlan` 不携带 `ForbiddenPaths`、`SecretDenies`、`AuthorizedReparsePaths`；`ServerView.ForbiddenPaths` 等服务端约束仍由 sandboxd 可信侧持有，`ValidateWriteRequest` 的 `Forbidden`/`SecretDenies`/`AuthorizedReparsePaths` 仍为 `json:"-"`（不随客户端下发）。
- 理由（最小化 + 不制造伪安全）：M5-1 尚无 daemon/服务端策略配置载体；若现在把策略放进客户端可写的 wire 字段，等于允许弱化策略，违背 M5-0B §8 #4；真实下发/物化需与 M5-2b 控制面 DACL/对端令牌、M5-3 installer 及 `sandboxd` 服务端配置一起设计。
- 影响：M5-1 不声称关闭 G7/G9/秘密读隔离；服务端策略字段与 `internal/sandbox` 适配器留 M5-2b/M5-3，同句柄写归属仍是未决（见 §4）。

## 3. 与 M5-0B 的差异

- 新增独立 module（`sandboxd/go.mod`、`version/`、`cmd/sandboxd`、`README.md`）与根 `go.mod` 的 require+replace；原 `sandboxd/contract` 文件路径/包路径不变（导入路径变为 `github.com/chenys101/pieqi/sandboxd/contract`），M5-0B 全部既有测试保持通过。
- `NegotiateHello` 补 `request_id` 必填校验。
- TTL 单位冻结 + `TTL()`/`TTLSecondsFromDuration` + 旧 `ttl` 纳秒字段严格拒绝测试。
- 新增 `PlanDigest`、`AppliedLeasePlanState`、`ApplyLeasePlanState` 同 revision 内容冲突检测（`stale_revision`）与测试；`ApplyLeasePlan` 旧签名保留。
- 新增 `sandboxd/contract/m5_1_test.go`（协商边界、TTL、digest/冲突、snapshot_result、稳定错误码全表）。
- 明确不扩展 Forbidden/SecretDenies/Reparse wire 字段（§2.4）。

## 4. 未决 / 后续票

- **M5-2a**：每用户后台进程生命周期（登录自启、显式同意、卸载/升级停止、无 LocalSystem 常驻）；`cmd/sandboxd` 目前仅查询占位。
- **M5-2b**：命名管道控制面 + DACL 拒绝沙箱账户/capability SID + 对端令牌校验 + 服务端约束；hello/apply/validate 的真实传输与并发/断连重连对账。
- **同句柄写归属**：跨命名管道不能传 OS handle；sandboxd 做决策还是同句柄写入（或授权 fs-helper 写）未拍板，M5-1 不实现写路径；`ValidateWrite` 仍不伪造 `FileIdentity`。
- **Forbidden/SecretDenies/Reparse 下发**：可信服务端策略配置/物化与 wire 映射留 M5-2b/M5-3；在此之前不声称关闭 G7/G9/秘密读隔离。
- **请求幂等/重放**：`request_id` 去重窗口、apply 重放语义、Exec 重连未知终态由 Kill/Destroy 收敛。
- **Exec 流式**：stdin 对称 credit、服务端主动取消、cancel/超时竞态 reason_code 细化、真实进程树 Kill。
- **Resolve/OS 语义**：真实 junction/硬链接/8.3/UNC/同句柄身份在 sandboxd 侧实现（当前仍只是词法边界参考）。
- **版本/发布**：`sandboxd/vX.Y.Z` tag 与签名/制品 hash/安装包（M5-3/M5-5）；`contract_version` 与审计 TEXT 列映射（M2-12/M5-5）；Events 消费侧缺口检测接线。

## 5. 测试结果（2026-12-16，本 worktree）

```text
$ cd sandboxd && go test ./... -count=1
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.423s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ go test github.com/chenys101/pieqi/sandboxd/... -count=1   # 根目录，经 require+replace
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.721s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ go test ./internal/sandbox ./internal/core -run '^$' -count=1
ok  	pieqi/internal/sandbox	0.348s [no tests to run]
ok  	pieqi/internal/core	0.486s [no tests to run]

$ go test ./internal/sandbox -run 'Lease|Forbidden|ValidateWrite' -count=1
ok  	pieqi/internal/sandbox	0.610s

$ cd sandboxd && go vet ./...     # 无输出，exit 0
```

- 根 `go build ./...`：仓库当前无 `web/dist`（`//go:embed all:dist` 需要嵌入产物）；按红线仅在验证期间临时放 `web/dist/index.html` 占位，`go build ./...` exit 0（不生成 `pieqi.exe`/`build/pieqi.new.exe`），结束已删除占位并确认 `web/dist` 不存在。
- 根目录 `go test ./sandboxd/...` 因 nested module 报错（见 §1）；按实际布局用 `cd sandboxd && go test ./...` 与 `go test github.com/chenys101/pieqi/sandboxd/...` 双跑。
- 未运行 e2e、未绑定 3000、未执行真实 srt-win/MCP/机器级命令、未构建/运行 `cmd/pieqi` 服务。

## 6. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-1`（分支 `m5-1`）并本地 commit；未 push、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死 pieqi、未调用 `/api/admin/restart`、未写真实 `~/.pieqi`、未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令、未构建 `cmd/pieqi`（临时 `web/dist` 占位已删除）；`sandbox.enabled` 默认仍 `false`；未实现 M5-2a/2b 后台生命周期/命名管道控制面。
- 临时目录 `.tmp-m5-1` 已在结束前删除。
