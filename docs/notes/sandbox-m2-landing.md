# 沙箱 v5 M2 落地记录与风险（M2-4 / M2-6a / M2-6b）

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 基线：`384148a`（M2-7 之后）
- 范围：本批只做 M2-4 ACL 生命周期/reaper、M2-6a Git 卫生检查、M2-6b W2 best_effort 检测冻结；`sandbox.enabled` 默认仍 `false`，非沙箱路径行为不变。
- **2026-12-16 修订（优先于前文冲突处）**：G3-B 按 B1 降级（G3-B1 真机外连拒绝探针 + G3-B2 `tool_best_effort` 归类；B2 后移）；G13 按负探针实测关闭（`g13_sandbox_can_manage_srt: false`）；deny-read 定为纵深必需项（非任务级秘密隔离）。详见文末修订节及 `docs/notes/sandbox-m0-decisions.md` §14、`docs/adr/0026-task-sandbox-and-workspace-isolation.md` 修订 v4、`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-0-spike-result.md`。

## M2-4 ACL 生命周期 / 路径租约 / reaper

- 新增 `internal/sandbox/acl.go`、`lease_apply.go`、`reaper.go`、`acl_lifecycle_test.go`：
  - `ACLBackend` 接口：`Grant/RevokeRead|Write`、`Grant/RevokeDenyRead`、`ListPrincipals(prefix)`、`RevokePrincipal`。
  - `FakeACLBackend` 内存后端（调用记录/失败注入/ACL 条目查询）用于全部单测；`SrtWinACLBackend` 只写 adapter 代码（命令形状按 spike S3，revoke/list/reap 预留），**单测不调用真实 srt-win 可执行文件**，也未执行任何机器级 `srt-win install/profile grant/acl grant/exec`。
  - `LeaseApplyService`：从 M1-5 `LeasePlan` 物化授权；`Grant/Revoke/RevokeTask` 同步返回 applied revision 并与 `LeaseManager.CurrentRevision()` 对齐；plan revision 必须等于 manager 当前 revision，且 plan 内 grant 必须是 manager 活跃租约（拒绝伪造 plan 扩权）；apply 失败进入 fail-closed（不推进 applied revision、回滚已授 ACL/manager 新租约），只有后续完整成功物化才恢复。
  - 空目录根顺序约束（spike S3）：`ApplyPlanForCheckout` 先检查/创建空目录（非空/链接/非目录拒绝）→ 先授根目录写 ACE → 执行 checkout 填充 → 再授其余 grants（gitdir/refs/logs）；缺根写 grant 或 checkout 失败均 fail-closed 并回滚。
  - `Reaper`：按 `TaskID`/`Attempt` 精确解析 `attempt:<TaskID>:<Attempt>` 前缀回收 ACL/SID（同时撤销 manager 租约），重复回收幂等；前缀边界保证 `task t1 attempt 1` 不误删 `t1 attempt 10`/`t10`/非 attempt 主体；`Reconcile(ctx, active)` 接口预留供 pieqi 启动对账（只回收不在 active 集合的 `attempt:*` 孤儿）。
- 未决/后续：
  - `sandbox_leases` SQLite 持久化与重启对账接线未在本批实现（M2-4 契约层先落抽象/fake；按 M0-0 §9.1 留 M2-4 后续/M5-6，需另票建表/迁移与启动 Reconcile 调用）。
  - 真实 srt-win adapter 的 `acl revoke`/枚举/reaper 子命令形态需在 M5 sandboxd/真实 CLI 复核后启用；本批不得在测试/默认路径执行真实 exe。

## M2-6a Git 卫生检查 + 宿主 git 隔离配置

- 新增 `internal/sandbox/git_hygiene.go`、`git_hygiene_test.go`；core 调用点 `internal/core/sandbox_hygiene.go`（`task_runner.go` 的 print/ACP 沙箱任务进入前调用，非沙箱 no-op）。
- 检查层：`git config --list --show-origin --show-scope --includes -z` 读取 system/global/local/worktree 的：
  - `core.hooksPath` 非空 ⇒ `git_hygiene_hooks_path`；
  - `core.fsmonitor` 非 false/空/0/no/off ⇒ `git_hygiene_fsmonitor`；
  - `filter.*`：local/worktree 配置直接拒绝 `git_hygiene_filter_config`；system/global 定义（如 Git for Windows 自带 `filter.lfs.*`）仅在 worktree `.gitattributes` 引用时拒绝并注明定义来源，避免误拒干净仓库；
  - worktree（递归，跳过 `.git`）`.gitattributes` 与 `.git/info/attributes` 中 `filter=<name>` 引用一律拒绝 `git_hygiene_gitattributes_filter`。
- 不安全返回结构化 `GitHygieneIssue`（code/scope/origin/key/value/file/line/reason/fix_hint）与 `*GitHygieneError`（`RequireGitHygiene`）；读取配置失败等基础设施错误同样 fail-closed，不静默放行。非 git 目录只扫描 `.gitattributes`（避免破坏已有沙箱 env 单测，且无 git 配置层可查）。
- 宿主 git 隔离配置复用 M0-9 `internal/core/host_git.go`（`-c core.fsmonitor=false`、`-c core.hooksPath=<空目录>`、`maintenance.auto=false`/`gc.auto=0`，merge/checkout 临时空 `GIT_CONFIG_GLOBAL`/`GIT_CONFIG_SYSTEM` + `GIT_CONFIG_NOSYSTEM=1` + 身份项），未复制第二套封装；新增 `TestHostGitIsolatedCheckoutConfig` 回归 checkout 也走隔离配置。
- 单测（临时仓库 + 临时 global/system 配置 env，不改真实全局配置）：干净仓库通过、local hooksPath/fsmonitor/filter 被拒、global/system 层 hooksPath/fsmonitor 被拒、`.gitattributes`（含嵌套）filter 引用检出、未引用 system lfs filter 不误拒。

## M2-6b W2 best_effort 检测与冻结

- 新增 `internal/sandbox/w2.go`、`audit.go`、`w2_test.go`；core helper `internal/core/w2_guard.go` + `MergeTaskBranch` merge 前调用点 + `run/runACP` 沙箱任务开始登记守卫；`w2_guard_test.go`。
- 明确声明（代码常量/错误/审计/文档）：`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`、`git_layout=C`。
- 行为：
  - 每 Attempt 创建时快照所有 `refs/heads/task/**`（`NewW2Guard`/`StartW2Attempt`）；同任务同 Attempt 重入复用既有守卫，不重拍快照以免掩盖期间变化。
  - 执行期定期检查（`Check`/`CheckW2Attempt`）与 merge 前检查（`CheckBeforeMerge`/`MergeTaskBranch` 调用）；任何非本任务 ref 的新增/更新/删除触发冻结，返回结构化 `*W2Error`（violations/phase/Frozen/Policy），本任务 ref 变化忽略。
  - 冻结后重试仍拒绝（同一冻结错误返回，不重复写 freeze 审计）；检查本身失败（ref 枚举失败）也 fail-closed 冻结。
  - 独立审计 `AuditSink`/`MemoryAuditSink`：记录 `w2_snapshot`/`w2_freeze` 事件，来源固定 `tool_best_effort`（永不升级为权威 OS 事件），不依赖 Git reflog；冻结事件含 violations 与残余风险声明。
- **布局 C 共享 objects 的残余风险（已写入代码/策略与本文）**：
  - W2 本批只检测 `refs/heads/task/**` 变化，检测点是周期检查/merge 前检查（非持续监控），存在检查通过到 merge 执行的 TOCTOU 窗口；
  - 布局 C 下所有任务共享 `.git/objects`：恶意/篡改对象库（替换 loose object/pack）不改变 ref 即可影响其他任务，W2 快照检测不到；对象库写入/完整性不在本票保证内；
  - 串行调度（同仓仅一个沙箱任务 Git 写阶段）与混合模式互斥是协调约束，**不得当作 W2 证明**；`enforcement=best_effort` 不提供强保证，v2 目标布局 D（M6）。
- 未决/后续：
  - 独立审计持久化到 `sandbox_audit_events` 留 M2-12b；本批为接口 + 内存表。
  - 守卫注册表生命周期（任务删除/进程重启后的清理与对账）留后续接线；`ResetW2Guards` 仅测试用。
  - 真实 srt-win ACL deny-read/网络拒绝事件（G3-B）与 M2-0 spike 仍未在本批范围。（历史批次范围；M2-0 已给出 `deny_read_supported: true` / `g3b_structured_event: false`，后续口径见文末 2026-12-16 修订。）

## M2-8 `fs-helper` 独立子进程 + per-Attempt 受限令牌 + 窄 IPC

- 新增 `internal/sandbox/fshelper_protocol.go`、`fshelper_server.go`、`fshelper_process.go`、`fshelper_token*.go` 与 `cmd/pieqi/fshelper_cli.go`（`pieqi fs-helper` 子命令；在 `main.go` 配置加载前分发，不加载 config、不读 `PIEQI_*`）。
- 窄 IPC：stdin/stdout 长度前缀（4 字节大端）+ JSON 帧（上限 64 MiB，协议版本 1）；只接受 `validate_write` / `write_file` / `create_file` / `delete` / `rename` 五种操作，每个请求必须携带 `LeasePlan + LeaseID + Operation + RequestedPath`（rename 另带 `DestinationPath`）。严格 JSON 解码拒绝未知字段（`principal`、`acl`、`path` 等一律协议拒绝），服务端不从请求读取任何 ACL/Principal/Forbidden 参数，直接复用 M2-7 `FilesystemService` 同句柄校验语义并在请求结束前关闭句柄。
- 失败/协议异常/越权/未知操作全部返回结构化 `FsHelperResponse{OK:false, Rejection:&FsRejection{...}}`；协议帧/JSON 解码异常写回 `protocol_error` 后退出（fail-closed，避免失步）。
- 子进程隔离：`StartFsHelperProcess` 使用显式最小 env（仅 `SystemRoot/WINDIR/ComSpec/PATHEXT/OS/SystemDrive/NUMBER_OF_PROCESSORS/PROCESSOR_ARCHITECTURE`，经 `FsHelperEnv` 过滤，无 `PIEQI_*`/代理/密钥/PATH/HOME）、不注入宿主句柄，`Close` 关闭管道、回收进程（超时 Kill）并闭环令牌。
- per-Attempt 受限令牌：`RestrictedAttemptToken` 绑定 `(TaskID, Attempt)`（`attempt:<task>:<attempt>`）；Windows 通过 `advapi32!CreateRestrictedToken` + `DISABLE_MAX_PRIVILEGE` 创建，子进程挂 `SysProcAttr.Token`；非 Windows 返回 `ErrRestrictedTokenUnsupported`（不伪造）。本批未接入真实业务写入口、未部署 helper、未执行任何真实 srt-win/系统账户/权限命令。
- 测试：IPC 帧 round-trip/坏帧/未知字段拒绝、未知 op/相对路径/缺少租约拒绝、租约外路径写拒绝（文件字节不变）、子进程 env dump 仅白名单、进程 Close 回收与句柄关闭、Windows `CreateRestrictedToken` 最小单测（权限不足时 skip 并写明）。
- 部署设计约束（本批不部署，供 M2-9/M5 落地）：
  - helper 自身可执行文件/依赖必须位于沙箱可读的安装路径（沙箱只读清单/安装期预置），不得放在宿主私有目录或任何任务租约可写位置；helper 不读取宿主凭据/config，仅经 stdin/stdout 接收只读 plan/lease 上下文。
  - 真实部署时 per-Attempt 受限令牌需与 M2-4/M2-9 的 capability SID/ACL 物化配合并验证；当前仅 `DISABLE_MAX_PRIVILEGE` 的令牌抽象，不构成完整 per-Attempt OS 主体隔离证明。
  - `sandbox.enabled` 默认仍为 `false`；M2-9a～e、M2-11、M2-12b 完成前不得启用。

## M2-10 MCP 策略（仅 stdio、http/sse 禁用、MCP 工具默认非只读）

- 模型与过滤：`internal/agent/adapter.go` 的 `MCPServer` 增加 `Transport`（`stdio`/`http`/`sse`，空时按 `URL` 推断）；新增 `internal/agent/mcp_policy.go`：
  - `FilterMCPServersForSandbox(servers, sandboxMode)`：沙箱模式仅放行 stdio，http/sse/非 stdio 进入 `Rejected` 并带原因码（`sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled` / `sandbox_mcp_nonstdio_disabled`）；非沙箱模式全部放行、保持现状；
  - `ACPAgent.NewSession` 按会话模式过滤 MCP，过滤结果存入 `LastMCPFilter()`（allowed/rejected+原因），沙箱拒绝写结构化 warn 日志；`toACPMcpServers` 只消费 allowed 列表（非沙箱逐字节保持既有出口形状）；
  - 能力声明 `SandboxMCPPolicyCapability()` 并在 `GET /api/agents` 暴露 `mcp_policy`：allowed=`[stdio]`、disabled=`[http,sse,non-stdio]`、默认工具访问=`manual_l2`、只读白名单默认空且必须显式声明。
- 路径发现预留：`internal/sandbox/mcp_paths.go` 提供 `MCPStdioPathSpecs` / `DefaultPathSpecsWithMCP`，把 stdio MCP 启动命令/可执行文件以 `Mode=r` 纳入读清单（`From=path` 绝对路径或 `From=which` 命令名）；http/sse 不进入。`DiscoverPaths` 新增 `from: path` 读路径源（本批仅探测/计划，不做任何真实授权）。
- Resolver / 权限：
  - MCP 工具不得进入只读白名单：`NonCommandToolKind` 拒绝 MCP 工具名、`applyToolKindFix` 将 MCP 工具强制落 `other`（L2 人工）；`Resolver.Resolve` 对 `mcp` parser 默认输出 `other`，只有显式配置在 `SetMCPReadonlyToolAllowlist` 白名单（条目必须含 server+tool，如 `mcp__server__tool`）才赋予 `read`，裸工具名不会被当成只读声明；
  - `sandbox.mcp_readonly_tools` 配置项默认空（模板显式 `[]`），主进程加载后注入 `DefaultResolver()`；
  - `tool_recipe.go` 新增结构化 `ToolIdentity`（`ParseToolIdentity` / `ParseToolIdentityFromRawInput` / `ResolveMCPToolIdentity`），保留 `mcp__server__tool` 的 server/tool 段；`ToolRecipe` 既有末段口径保持兼容；
  - `parseMCP` 的 Resources 保留原始工具名、server、tool、目标路径；`internal/core/agent_perm.go` 的 `buildPermSummary` 对 MCP 工具输出 `MCP server=<server> tool=<tool> target=<path>`（target 从 `file_path`/`path`/嵌套 `arguments` 等解析，解析不到则省略 target）。
- 测试：沙箱 http/sse 过滤/原因/stdio 放行与非沙箱回归、ACP NewSession 过滤结果、工具身份保留 server/tool、MCP 默认非只读（即使 agent 报 read 也落 other/L2 且不被 `auto_approve_l0` read 免审）、显式白名单仅生效于声明的 server+tool、卡片摘要含 server+tool+target、MCP 路径发现读清单、配置默认空与显式加载、API `mcp_policy` 声明。
- 未决/风险：
  - 本批不执行真实外部 MCP 服务、不接真实 HTTP/SSE 白名单（按 v5 沙箱模式直接禁用 http/sse）；
  - `SessionConfig.MCP` 的实际来源（agent 侧配置读取）仍由既有调用方决定，本批只落模型/过滤/策略出口；
  - stdio MCP 在真实 srt-win 沙箱内的行为（自配置目录/缓存/npx）留 M2-11/M5 验证。

## M2-9a～e 宿主写入口统一接入 Filesystem Service

- 基线：`c08190b`（M2-10 后）；范围：M2-9a ACP 代写、M2-9b `hook_settings`、M2-9c checkpoint/rewind
  目标工作区、M2-9d agent 私有配置状态子目录、M2-9e 全仓写入口盘点。`sandbox.enabled` 默认仍 `false`；
  非沙箱路径与既有测试保持原行为；沙箱模式写入口缺服务/缺 provider/租约外一律 fail-closed。
- `internal/sandbox` 扩展：
  - `FilesystemService` 新增 `PutFile`（已存在→`ValidateWrite`+同句柄 Write；不存在→父句柄 `CreateFile`+
    同句柄 Write）与 `EnsureDir`（父目录句柄逐级创建/校验子目录，`MkdirAll` 同句柄语义，
    `platformCreateDirChild` Windows NtCreateFile `FILE_CREATE|FILE_DIRECTORY_FILE`；非 Windows unsupported）。
  - 新增 `TaskFilesystem`（`internal/sandbox/task_fs.go`）：绑定 `LeasePlan+TaskID+Attempt+Service`，
    按 operation+路径包含选择最具体租约；`WriteFile`（先 `EnsureDir` 父目录再 `PutFile`）、`EnsureDir`、
    `Delete`、`Rename`；无服务/无 taskID/无匹配租约/attempt 不匹配均结构化拒绝；`FsRejection` 实现
    `ReasonCode`，新增 `FsRejectionCode/IsFsRejectionCode`。
- M2-9a ACP 代写接入：
  - `internal/agent` 新增 `SandboxFileSystem` 注入接口（避免 sandbox↔agent 循环依赖），
    `SessionConfig.SandboxFS` / `ACPAgent.SetSandboxFileSystem` 注入；`NewSession` 沙箱落定、非沙箱清空。
  - 沙箱 `WriteTextFile` 以 `FsPathGuard.ResolvePath` 作路径形态兜底后，经 `SandboxFileSystem.WriteTextFile`
    完成同句柄写入（`sandbox.TaskFilesystem.WriteFile`）；服务为 nil/拒绝即 fail-closed；非沙箱仍走原
    `FsPathGuard.WriteTextFile`。保留行尾风格还原（CRLF）且发生在写入前。
  - `internal/core` 新增 `sandboxFSProvider` / `sandboxFileSystemAdapter`，`TaskRunner.SetSandboxFilesystemProvider`
    在建 ACP 会话时注入 `SessionConfig.SandboxFS`（缺 provider 保持 nil，由 ACP 写入口 fail-closed）。
- M2-9b `hook_settings`：
  - 新增 `WriteHookSettingsViaFS(ctx, *sandbox.TaskFilesystem, ...)`：`.claude` 父目录经 `EnsureDir`
    （`MkdirAll` 同句柄语义）、`settings.json` 经 `PutFile`；`TaskRunner.injectHookSettings` 对沙箱任务
    使用 provider，写入失败或 provider 缺失时 `failTask` fail-closed；非沙箱仍走原 `WriteHookSettings`。
- M2-9c checkpoint / rewind：
  - `FeedbackStore.SetSandboxFilesystemProvider`；`RewindToTurn` / `RewindFileToTurn` 对沙箱任务把目标工作区
    写/建目录/删除改经 `TaskFilesystem.WriteFile`/`Delete`（缺 provider fail-closed，租约外拒绝）；
    宿主私有 `<root>/checkpoints` 快照（`pre/`、`turnN/`、deleted manifest、Cleanup、copyFileInto）明确
    不属任务租约、保持原 `os.*` 行为；非沙箱 Rewind 分支保持不变。
- M2-9d agent 私有配置（状态子目录策略）：
  - 沙箱 `fsExtraRoots()` 改从 `SandboxEnv` 取任务私有 HOME/agent 配置目录（不再 `os.UserHomeDir()`）；
  - 按 ADR-0026 D9 / spike 2.3 实行「读开放、写仅状态子目录」：`WriteTextFile` 沙箱写路径在
    Filesystem Service 前再校验 `sandboxWriteAllowed`，仅允许 workDir、agent 配置目录下
    `projects/sessions/jobs/todos/shell-snapshots/backups/statsig` 与精确状态文件 `.claude.json(.backup)`；
    拒绝 `CLAUDE.md`/`agents/`/`commands/` 等指令文件写入（持久化后门）。
  - 宿主私有凭据/绑定（如 `bots_store.go`）不属任务租约，不纳入服务。
- M2-9e 盘点：
  - 新增 `docs/notes/sandbox-host-write-inventory.md`（逐条 文件:行/用途/归类/处理结果；`internal/api`
    非测试代码无宿主写）。未接项：**M2-9f** 需求/项目 worktree 文档迁移与清理目录写入
    （`plan_docs_migrate.go:115/118`、`requirement_git.go:427`）；补充观察 **M2-9g** 沙箱启动期
    `internal/sandbox/env.go` 私有目录/gitconfig bootstrap 复核。
- 测试：`internal/sandbox`（`EnsureDir/PutFile/TaskFilesystem` fake + Windows 真实同句柄/父句柄建目录）；
  `internal/agent`（沙箱走注入服务/fake 断言、nil fail-closed、拒绝透传、CRLF、私有状态子目录允许/指令文件拒绝、
  宿主家目录拒绝）；`internal/core`（`WriteHookSettingsViaFS` fake 断言/拒绝、TaskRunner provider 缺失 fail-closed、
  Rewind fake + Windows 真实临时目录、TaskRunner 沙箱会话注入 `SandboxFS` 及租约外拒绝）。未跑 e2e/未执行真实
  srt-win/MCP/机器级命令。
- 未决/风险：
  - 生产 `sandboxFSProvider`（LeasePlan 物化/`sandbox_leases` 持久化与任务生命周期绑定）仍由后续
    M2-4/M5-6 接线；当前沙箱任务无 provider 一律 fail-closed，`sandbox.enabled` 保持 false。
  - `internal/sandbox/env.go` 启动期私有目录/gitconfig bootstrap（M2-9g）与需求 worktree 管理面写
    （M2-9f）未在本批接入；M3-4 G7 真机门前需复核收口。
  - 本批 Filesystem Service 直接调用同进程 `FilesystemService`（经注入 `TaskFilesystem`/fake 验证），
    尚未把业务写入口切到独立 `fs-helper` 子进程 IPC；`fs-helper` 协议/进程已在 M2-8 就绪，后续按
    M3-4/M5 接线以最终关闭 G7（M0-5 临时防线不计入关闭）。

## 2026-12-16 修订（G3-B 降级 / G13 实测 / deny-read 纵深）

> 本节覆盖本文件前文与下列口径冲突的旧描述；M2-4/M2-6a/M2-6b/M2-8/M2-10/M2-9a～e 的既有落地记录保留为历史。依据：`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-0-spike-result.md`、`docs/notes/sandbox-m0-decisions.md` §14、`docs/adr/0026-task-sandbox-and-workspace-isolation.md` 修订 v4。

### G3-B 按 B1 定稿（B2 后移）

- **G3-B1（阻断）**：真机外连拒绝探针——沙箱内默认外连必须被拒绝（行为探针即可，不要求 OS 结构化事件）。
- **G3-B2（必须实现）**：工具层 `tool_best_effort` 归类（不要求 OS 级证据）；`tool_best_effort` 永不伪装为 `windows_wfp_audit`（也不得伪装/升级为 `network_proxy`、`windows_audit` 等权威 OS 事件）。
- **G3-B3（仅 opt-in）**：WFP 事件 5157 仅作 opt-in 诊断/补充，不阻断；无 5157 事件不代表网络未被拒绝；有 5157 事件也不代表能归属 `TaskID`/`Attempt`；不自研网络代理/TLS MITM/WFP Callout。
- **B2 后移**：独立结构化 G3-B 网络拒绝事件后移；ADR-0026 显式记录 M2-0 `g3b_structured_event: false` 与残余风险接受；**M3-7 不得把 G3-B 写成“已关闭为结构化事件”**。

### G13 实测关闭依据

- 结论：**`g13_sandbox_can_manage_srt: false`**；探针证据与防线层级见 `docs/notes/sandbox-g13-negative-probe.md`。
- 防线：HKLM `Ca`/`Cred` 访问拒绝 + `C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock` 打开拒绝 + `ProgramData` ACL（`pqsrt` 显式 DENY `DE,WD,AD,WEA,WA`、`sandbox-runtime` 全拒绝）+ 受限令牌（无 `WRITE_DAC`/管理员）。
- 升级/重装必须复跑 `scripts/windows/g13-negative-probe.ps1`；残留面：`srt-win.exe` 可读可执行（仅 `--help` 成功），建议可选 deny RX 加固但**非阻断**；负探针脚本纳入 G13/上线验收。

### deny-read 定为纵深必需项

- **非任务级隔离**：deny-read 是 SID 级共享 + 显式 deny ACE 的纵深必需项；禁止“任务级秘密隔离”声称，不得依赖未授权即不可读。
- 未授权 ≠ 不可读：仓库继承 `Authenticated Users:(I)(M)` / `BUILTIN\Users:(I)(RX)` 下未 grant 的 `secret2\secret.txt` 仍可读（exit 0）、写被拒（exit 1）；读隔离必须显式 `--deny-read` / `acl stamp`。
- 必须覆盖：junction 真实目标 + 链接路径双 deny-read、硬链接、继承/ACE 顺序、ACL 生命周期、任务间负探针；管理凭据只留宿主内存/IPC；Secret Broker 仅管凭据路径。
- 优先级：G13 实测关闭依据 → 私有 HOME/显式 deny-read + junction/硬链接/ACE/ACL 生命周期 → G3-A → G3-B1/B2 探针与归类 → 审计存储（M2-12b）→ G4–G13 验收；M2-11 保持在 M2-12 之前，B2 后移不等于 G3-B2 可跳过。

## M2-11 显式 deny-read/deny-write + ACL 生命周期 + 任务间负探针

- 基线：`f6227b8`；本批新增 `internal/sandbox/secret.go`、`secret_deny_test.go`，扩展 `acl.go` / `lease_apply.go` / `reaper.go` / `forbidden.go` / `fs_service.go`。
- 代码口径：
  - 显式拒绝只来自 `DenySpec` 列表（不依赖未授权/未 grant）；`DenySpec` 分别表达 `DenyRead`/`DenyWrite`；`SecretPolicy.ResolveTargets()` 同时登记**给定路径**与**解析后真实目标**（junction/symlink 双条目），记录 `FileIdentity`、`HardLinkCount`、`Subtree=true`、`Inheritance=(OI)(CI)`。
  - `ACLBackend` 扩展 deny-write apply/revoke + `RestoreDenies`；`FakeACLBackend` 单测、`SrtWinACLBackend` 映射真实 CLI：`acl stamp` stdin `{"denyRead":[...], ...}` / `{"denyWrite":[...]}`、`acl restore --json`；单路径撤销在适配器内做 restore→重 stamp 剩余路径（失败 fail-closed），生产接线应使用独立 `DenyHolderPID`。
  - `SecretDenyManager`：路径(+FileIdentity) → holders(`task:<taskID>:<attempt>`) / effective denyRead|denyWrite / revision；backend deny 仅 0→1 物化、1→0 撤销；apply/revoke 失败回滚且状态不变（fail-closed）；`CheckResolved/CheckPath/CheckGrant` 拒绝被 deny 覆盖的目标/allow 冲突；`VerifySecretDeny`/`Doctor` 输出结构化自检（simulated / 注入 Probe 的 real）。
  - `LeaseApplyService`：`Secrets` 可选；`GrantWithSecrets`/`ApplyPlanWithSecrets`/`ApplyPlanForCheckout(Secrets)` 严格先应用秘密 deny，再 `Manager.Grant`/allow ACL/checkout；deny 失败不推进 revision、不物化 allow、无活跃租约；`Revoke/RevokeTask` 先撤 allow 再释放 holder deny；`Reaper.Reap/Reconcile` 精确按 Attempt 释放（重复幂等，不误删其他任务仍持有的 deny）；`FilesystemService` 经 `ValidateWriteRequest.SecretDenies` 在宿主代写路径同样拒绝。
  - 非沙箱/`sandbox.enabled=false` 默认路径不变（`Secrets=nil` 时 `LeaseApplyService` 行为与旧版一致）。
- 真机探针结论（完整命令/exit/输出见 `docs/notes/sandbox-m2-11-deny-read-probe.md`，仅操作 `.tmp-m2-11`，已清理）：
  - 显式 deny-read 生效（未 deny 可读 exit 0；`--deny-read`/`acl stamp` 后 exit 1；宿主可读）；`denyWrite` 只拦沙箱写，宿主可写，读仍可。
  - junction：只 deny link / 只 deny target / 同时 deny 时 link 与真实目标路径读均 exit 1；srt-win 跟随 junction 落到真实目标（restore 报告 target），策略层仍登记双路径。
  - 继承：目录 stamp 自动落 `(OI)(CI)(N)`（父目录加 `FILE_DELETE_CHILD` deny），既有/新建子文件继承 deny，无需手工继承参数。
  - ACE 顺序：deny 后显式 `acl grant` allow read 仍 exit 1（deny 优先）；代码仍以 `CheckGrant` 拒绝相交 allow，不依赖 OS 顺序。
  - 同 SID：Task B 持 allowRead 仍被 Task A deny 压过；A 释放后 B 可读（确认非任务级隔离）。
  - 生命周期：两个 holder 部分释放报 `stillHeld` 且读仍失败；最后 holder 释放报 `revoked` 恢复可读；重复 restore 幂等；最终 `persistent_grants.state=none` / `profile_grant.state=none`。
  - G13 脚本以 `-TempRoot .tmp-m2-11\g13` 复跑 `G13_OK` exit 0；未授权 secret2 可读基线仍为 warning。
- 新约束 / 残余风险（已同步写入口径 §14.5）：
  - **硬链接缺口（2026-12-16 修复）**：对已有多个硬链接的文件做 `acl stamp` 被 srt-win 拒绝（exit 1，整批回滚，reason: path-keyed holder 会提前撤销共享 ACE）；对目录 stamp 不阻止目录外已存在硬链接读取（实测 exit 0）；先对单链接文件 stamp 再建硬链接则新硬链接也被拒（exit 1）。**已按后续票修复**：`internal/sandbox/secret_hardlink.go`/`hardlink_windows.go`/`hardlink_other.go` 在登记/规划/Doctor/ACL adapter 预检阶段检测/枚举硬链接；多硬链接文件、目录子树内含硬链接、无法确认/枚举失败/平台不支持一律 fail-closed 返回结构化 `*HardLinkError`（含 path/link_count/aliases），不物化 deny、不留部分状态；单链接保持原行为。详见 `docs/notes/sandbox-m2-11-hardlink-fix.md`；仍不宣称硬链接自动闭合（TOCTOU/登记后变化为残余风险，Doctor 可报告 findings）。
  - **`acl restore` 与 grant 的 holder 约束**：srt-win 在 holder 仍有 grant 记录时拒绝 restore（exit 1，deny 保留）。调用顺序必须先撤 allow 再 restore deny；生产接线给 deny 独立 `DenyHolderPID`。
  - **SrtWin adapter 单路径 revoke 窗口**：srt-win 无按路径 restore，只能 holder 级 restore 后重 stamp 剩余路径；同步执行且失败返回错误 fail-closed，真实接线前在 M5 sandboxd 复核并发/性能。
  - **口径不变**：deny-read 是 SID 级共享 + 显式 deny ACE 的纵深必需项，不是任务级秘密隔离；未授权≠不可读；管理凭据只留宿主内存/IPC；Secret Broker 仅管凭据路径；不伪造 OS 事件来源。
## M2-12a/b 审计事件持久化 + G3-B2 `tool_best_effort` 归类

> 详细设计/失败矩阵/残余风险/测试见 `docs/notes/sandbox-m2-12-audit.md`。基线 `cc6b03b`；`sandbox.enabled` 默认仍 false，非沙箱/未注入 `AuditSink` 时行为不变。

- M2-12a（事件接线 + G3-B2）：
  - `PermissionWire.SetAuditSink` / `TaskRunner.SetAuditSink` 可注入审计通道；默认 nil。`TaskRunner` 新建 ACP wire 时传递 sink，并传给 `StartW2Attempt`。
  - G3-A 策略事件（`tool_invocation` / `permission_evaluation` / `permission_decision`，含 Forbidden/自动免审/人工 Resolve/超时/冷却/Abandon）在放行或拒绝前**同步**写入 sink；写失败 fail-closed：不 Approve、立即 Deny、返回结构化 `audit_write_failed`，任务事件记 `policy_deny/audit_write_failed`，错误/日志脱敏，不递归写失败审计。
  - G3-B2：新增 `ClassifyToolDenialText` / `NewToolBestEffortAuditRecord` / `RecordToolBestEffort(Async)`，识别 `AccessDenied:10013`、curl/WinHTTP/access denied、`srt-win`/sandbox-runtime stderr，统一归类 `denial_source=tool_best_effort`、`event_type=tool_denial`；永不产出 `windows_audit`/`network_proxy`/`windows_wfp_audit` 伪事件；G3-B3 5157 仅预留枚举、默认不采集。`TaskRunner` 对沙箱 stderr/错误归类并脱敏。
  - 脱敏：`payload_json` 按字段白名单；command/stderr/env/headers/url 等只存 sha256；URL 去 userinfo/query/fragment；Authorization/Cookie/token/secret/env 键值等 `[REDACTED]`；资源路径摘要去 home + hash；SQLite/WAL/日志/错误响应单测断言无明文。
- M2-12b（独立审计存储，`internal/sandbox/audit_store.go`）：
  - SQLite 独立库 `<Dir>/sandbox_audit.db`，`journal_mode=WAL`、`synchronous=FULL`、`busy_timeout`（默认 5s）、`wal_autocheckpoint=256` + 64 次/4MiB 阈值手动 `wal_checkpoint(TRUNCATE)`；`Checkpoint()`/`Close` 显式 checkpoint。
  - 单写者：OS 文件锁（Windows `LockFileEx` / Unix `flock`）+ 进程内 mutex；重复打开返回 `ErrAuditStoreLocked`。
  - `sandbox_audit_events` 保留 M0-0 §9.2 冻结列并扩展 `event_time`/`event_ts_ns`/`ingest_time`/`source_channel`/`source_record_id`/`acked_at`；迁移幂等（`PRAGMA table_info` + `ALTER TABLE ADD COLUMN`）。索引 `(task_id, attempt, event_type, event_time)`、`(logical_task_id, attempt, seq)`、`(event_type, ts)`；唯一部分索引 `(source_channel, source_record_id)` 做 `windows_audit` 源级去重（重放幂等返回既有行）；`event_id` UNIQUE 重复返回 `audit_duplicate_event_id`。
  - API：`Append`/`Record`（同步）、`Enqueue`（有界队列，满/写失败计数丢弃+健康告警，不静默、不递归写失败审计）、`Query`（TaskID/LogicalTaskID/Attempt/EventType/Source/AfterSeq/UnackedOnly/Limit + NextCursor/HasMore）、`Ack`/`AckUpTo`/`Cursor`（acked_at + meta consumer_cursor）、`Cleanup`（默认 90 天，保留未 ack 与活跃任务事件，追加 `retention_cleanup` 动作审计，重复幂等）、`Export`（JSONL + `audit_export` 动作审计）、`Health`/`DroppedCount`/`Close`。
  - DB/WAL/SHM 需落宿主私有目录并对沙箱 deny；`dataRoot` 经 symlink/reparse 或同步备份盘覆盖的风险写入文档（未在 Open 内自动拒绝 symlink，属未决项）。
- 边界/未决：**不宣称防篡改/合规不可抵赖**（应用层 append-only，宿主可改库）；不宣称 G3-B 已关闭为结构化 OS 事件；生产 main 审计库自动打开/注入、保留期定时维护、G3-C 覆盖率记录与消费者 seq 缺口检测未在本票接线；`sandbox.enabled` 仍 false。

## M3-5 真机复核补充（G10/G11/G12，2026-12-16）

详见 `docs/notes/sandbox-m3-5-g10-g11-g12.md`（仅本地临时目录真机，未启用 sandbox.enabled）：

- G10：`g10_revoke_invalidates: partial`（高优未过门）。持久写根 `acl revoke` 不撤 capability（需 `acl forget`）；会话 grant revoke 后沙箱新建既有文件仍保留继承 sandbox ACE 可覆盖写；`SrtWinACLBackend` 的 `acl revoke --path` 与真实 CLI 不兼容；deny-read `stamp`/`restore` 生效。
- G11：`g11_fail_closed: partial`。配置门 `enabled:true` 告警强制关闭、`on_failure` fallback/未知值告警忽略、模板无该字段；新增启动前 provider 初始化门（缺 provider/不可用返回结构化 `SandboxInitError`，print/ACP 均 fail-closed 不启动/不 Approve/不裸写）；完整初始化门（srt-win/ACL backend/sandbox_leases）需 M5 接线。另修复受限令牌启动缺 `TOKEN_ASSIGN_PRIMARY` 问题。
- G12：`g12_cleanup: partial`。显式 `revoke`→`restore`→`forget` 后写拒绝、icacls 无 sandbox ACE、状态 none、临时目录删除；exec 子进程树随 job 回收（标记文件未生成）；沙箱 env 无 `PIEQI_*`/宿主秘密；生产 Reaper/Reconcile/崩溃清理未接线（M5-3/M5-6）。
## G10 修复补充（2026-12-16）

- 见 `docs/notes/sandbox-m3-5-g10-fix.md`：`g10_revoke_invalidates` 修订为 fixed。persistent write root 撤销改用 `acl forget --json <path>`（walk tree 清 capability/group ACE）；read session claim 用 `acl revoke --json` 后重授剩余 read 路径；adapter 按 principal/path 维护引用计数避免多 holder 误伤；会话级 grant 在沙箱新建文件上的残留继承 ACE 记为 srt-win 0.0.1 限制，写授权只用 persistent root + forget。
- 真机探针：`scripts/windows/g10-revoke-probe.ps1`（纯 ASCII、仅 `.tmp-g10`、try/finally 清理）实测 `G10_OK`，状态 `persistent_grants.state=none` / `profile_grant.state=none`；单测 `internal/sandbox/g10_acl_revoke_test.go` 通过。

## M3 串行真机门禁补充（G4/G5/G6/G9/G10/G13，2026-12-16）

详见 `docs/notes/sandbox-m3-serial-gates.md`（仅本地临时目录 `.tmp-m3-gates` 串行真机，结束已清理，状态 none；未启用 `sandbox.enabled`）：

- G10 回归：`scripts/windows/g10-revoke-probe.ps1` → `G10_OK` exit 0；G13 回归：`scripts/windows/g13-negative-probe.ps1` → `G13_OK` exit 0。
- G4 真机：`g4_real_cross_task_isolation: true`（OS ACL/工作区范围）；workA 写成功，workB 及经 workA 内 junction 写 workB 均 exit 1 `拒绝访问。`，workB 无 sandbox ACE；W2 ref 仅检测不阻断为残余。
- G9 真机：`g9_real_reparse_no_expand: true`（已构造路径范围）；junction 指向 outside/UNC/`\\?\`/大小写变体写均拒绝、指向授予根内目标正例成功；8.3 短名因本机无别名记跳过；TOCTOU/硬链接残余保留。
- G5 真机：`g5_real_sandbox_loopback: true`（临时真实 `internal/api` 路由+`internal/auth` 中间件、临时数据根、127.0.0.1:0 非 3000）；沙箱内无/伪造凭据调 admin/settings 均 401/403 且无副作用；env 无 `PIEQI_*`/admin token；生产 main 接线/完整部署未由本探针关闭。
- G6 自动化：`go test ./internal/api ./internal/core -run 'TestG5|TestG6|TestHook|TestIntervene' -count=1` → `ok pieqi/internal/api 1.082s`、`ok pieqi/internal/core 0.458s`；G6 无需 srt-win 真机，沙箱内实发 hook token 场景作为未覆盖边界记录。
- 固化脚本：`scripts/windows/g4-cross-task-probe.ps1`、`g9-junction-probe.ps1`、`g5-loopback-probe.ps1`、`g5-loopback-server.go`（`//go:build ignore`）；未改生产代码、未 push。

## M3-1 A1 卡片三层等价性验收补充（2026-12-16）

详见 `docs/notes/sandbox-m3-1-a1-card-equivalence.md`：

- Go 集成 harness：`internal/core/m3_1_a1_card_equivalence_test.go`（20 样本 × sandbox on/off，in-lease 8 / out-of-lease 6 / forbidden 6，全部 PASS）：
  - `a1_in_lease_equivalent: true`、`a1_out_of_lease_extra_card: true`、`a1_forbidden_no_card_deny: true`；
  - in-lease 卡片/请求/决策 on/off 逐条相同（差异仅 on 模式沙箱审计 3 条 policy 元数据）；out-of-lease on 恰好多 1 张强制人工卡且 Options 保持 v1 四项；forbidden 两模式 0 卡直接拒，on 多 2 条结构化 policy deny 审计（无 OS 证据伪造）。
- 顺带修复 OutOfLease scoped session 真实不一致：`internal/core/agent_perm.go` 增加精确 `(CanonicalOp, Resources)` scope + Attempt + TTL（30m）的 scoped session（仅 OutOfLease 的 `approve_session`/`approve_turn` 生效；默认 `approve` 仍 allow-once；非沙箱语义不变），回归 `TestM31_OutOfLeaseScopedSessionSemantics`。
- 定向：`go test ./internal/core -run 'TestM31_' -count=1 -v` → PASS（2.953s）；全量 `internal/core`（142.864s）与 `internal/sandbox`（14.701s）通过；仅本地隔离，无真实 srt-win/MCP/3000/`~/.pieqi`。
- **web/e2e（2026-12-16 补）**：A1 隔离真机门已落地并实跑通过（详见 `docs/notes/sandbox-m3-1-e2e.md`）：真实 `internal/api` 路由 + 真实 auth/中间件 + 临时 `PIEQI_HOME`/SQLite + fake agent + LeaseSandbox/MemoryLeaseManager/MemoryAuditSink，监听 `127.0.0.1:0` 随机端口；Playwright `sandbox-a1` 22/22 通过（20 样本 × off/on + 隔离/矩阵对账 + 仪表盘 ApprovalCard 专项）。`sandbox.enabled` 默认仍 false，M3-7 总门禁未宣称通过；`:3100/:3101` 只读 mock 仍不用于 A1，online project 指向 3000 禁止使用。

## M5-1 sandboxd 独立 module 骨架补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-1-module.md`：新增同仓独立 module `sandboxd/`（`github.com/chenys101/pieqi/sandboxd`，`replace ./sandboxd`，独立 tag `sandboxd/vX.Y.Z` 规则）；`sandboxd/contract` 保持零 `pieqi/internal` 依赖并冻结 TTL wire 单位 `ttl_seconds`（整秒）、能力协商、LeasePlan revision 握手与同 revision digest 冲突检测（无 Snapshot）；仅最小 `cmd/sandboxd` 查询占位，不含 daemon/管道/安装器。
- 未改任何 `internal/` 生产代码与行为，`sandbox.enabled` 仍默认 `false`；M5-2a/2b、同句柄写归属与 Forbidden/SecretDenies/Reparse 下发仍为未决。

## M4-2 跨 Attempt 不继承补充（2026-12-16）

- 详见 `docs/notes/sandbox-m4-2-cross-attempt.md`：新增 `AttemptRegistry`（`internal/sandbox/attempt_binding.go`）与租约/ACL/秘密 holder/TaskFilesystem/FilesystemService/fs-helper/hook token/scoped session 的 `(LogicalTaskID, TaskID, Attempt)` 绑定及跨 Attempt 根拒绝负探针。
- M2-4 留下的「`sandbox_leases` SQLite 持久化/重启对账」仍未关闭，继续由 M5-6 负责；本补充不改变 `sandbox.enabled=false` 默认与非沙箱行为。

## M5-2a 每用户后台进程生命周期补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-2a-lifecycle.md`：新增 `sandboxd/lifecycle`（状态机、显式同意门、登录自启接口+内存/临时文件 fake+Windows 禁用占位/计划、单实例锁与陈旧 PID、原子状态存储/损坏隔离、无 LocalSystem 身份校验、与 M5-1 `version`/contract 对齐的升级/回滚兼容策略、drain 超时 abort/回滚与卸载幂等）。
- 仅代码/契约/fake 模拟测试与文档，**不安装任何真实组件、不写注册表/启动项/计划任务/服务、不启停真实后台进程**；未改 `internal/` 生产代码，`sandbox.enabled` 仍默认 `false`；真实自启安装/卸载留 M5-3/M5-6 演练，控制面管道启动/停止协作留 M5-2b。

## M5-4 健康 doctor 活探补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-4-doctor.md`：新增 `sandboxd/doctor`（正反探针 `Probe` 接口/注册表、TTL/版本/clock-rollback fail-closed 缓存与启动前强制重验、M2-12 对齐的 `doctor_check` 结构化审计记录与 `tool_best_effort` 边界、敏感监听/端口配置告警、可选真实 Windows srt-win 探针适配器）。
- 默认单测全部 fake/显式注入；真实 srt-win 正反探针仅通过 `PIEQI_M5_4_RUN_REAL_PROBE=1` 显式运行于本 worktree `.tmp-m5-4` 并以同一进程 PID 为 holder 完成清理（`persistent_grants.state=none`/`profile_grant.state=none`）。未改 `internal/` 生产代码，`sandbox.enabled` 仍默认 `false`；main 启动接线、M5-3 安装后活探仍未接线。2026-12-16 分支 `m5-4-real` 已补齐 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 三项真实探针适配器（`RealWindowsProbes` 10 项，显式门 `.tmp-m5-4-real` 10/10 pass、清理 none、临时目录删除），详见 `docs/notes/sandbox-m5-4-real-probes.md`；生产 main 对 fs-helper 路径/控制面 pipe 的配置接线仍未完成（未配置 fail-closed）。

## M5-5 任务元数据版本记录补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-5-meta-version.md`：Task 新增 `version_meta`（`contract_version` 取 `sandboxd/contract.ContractVersion`；`backend` 非沙箱 `none`/沙箱 `srt-win`/旧记录 `unknown`；`payload_hash` 为 canonical JSON 计划摘要 SHA-256；`policy_version`/`parser_version` 与 `internal/sandbox` 共用 model 单一来源常量；含 `recorded_at`/`source`）。
- 创建与 Attempt+1 在 `TaskStore.createLocked` 固化（服务端唯一来源；`Update` 冻结不改写；旧任务/旧 DB/JSON 迁移懒回填 `legacy_unknown`，幂等）；详情/列表/Attempt API 随 Task 可读，客户端伪造字段被忽略。
- 未改 `sandbox.enabled=false` 默认与非沙箱行为；未实现 `sandbox_leases` 持久化/真实 sandboxd handshake/升级演练/前端展示（留 M5-6 等后续票）；未 push、未打 tag。

## M5-6 生产启动装配补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-prod-wiring.md`：`sandbox_leases` SQLite 持久化/启动对账（`PersistentLeaseManager` + `ReconcileLeasesOnStartup` + Reaper/AttemptRegistry）、`AuditStore` 启动打开/注入/关闭与 doctor 审计适配、`doctor.EnsureFreshForStartup` 启动前/任务前重验、任务终态/取消/失败回收钩子与失败可见性，全部 fail-closed 且可注入测试。
- 配置加载期 M0–M1「enabled=true 强制关闭」门由启动装配取代：默认仍 `false`；`enabled=true` 在启动前做 fail-closed 装配，初始化失败拒绝启动，绝不静默降级。M2-4 遗留的 `sandbox_leases` 持久化/重启对账接线已落地（真实 srt-win/daemon/安装器与 M5-6 真机演练仍未关闭）。

## M5-6 修订（Reaper.Reconcile 对账补齐）

- `internal/sandbox/reaper.go` 的 `Reconcile` 在原有 ACL principal / secret holder 回收基础上补齐：按解析出的 `(TaskID, Attempt)` 同步撤销孤儿 manager 租约（含只有 manager 租约、后端 ACL principal 已不存在的崩溃残留），并在配置 `Attempts` 注册表时退休孤儿 Attempt 身份；活跃集合内 Attempt 与非 `attempt:*` 主体一律保留；重复对账幂等。
- 回归测试：`internal/sandbox/m5_6_drill_test.go`（`TestReaper_ReconcileReclaimsOrphanLeasesAndRetiresAttempts`、`TestM56Drill_FullFlowWithRealReaperAndMetaVersion`）；演练矩阵与 dry-run 脚本见 `docs/notes/sandbox-m5-6-drill-runbook.md`。
- 仍保留未决：真实提权演练待 M5-3（`sandbox_leases` SQLite 持久化与 main 启动对账接线已由 prod-wiring 补充落地；M5-0A 按 2026-12-17 用户决策个人自用 N/A/deferred，不再阻断默认安装路径）。

## M5-3 安装器前置补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-3-installer.md`：新增 `sandboxd/installer`（离线 bundle manifest/SHA-256 + `AuthenticodeVerifier` fake/真实占位、发布者 pin/证书链/过期/撤销/降级 fail-closed、安装/升级 drain 超时 abort/显式回滚/repair/卸载幂等、per-user 布局/ACL 计划、ACL-SID/secret-holder reaper、脱敏审计）与只读 dry-run 脚本 `scripts/windows/m5-3-installer.ps1`（纯 ASCII、无 apply/install/commit 开关）。
- 全部 OS 特权操作走 `OSAdapter`/`ElevationChecker` fake/禁用占位；真实 Authenticode/WinVerifyTrust 保留为可选/严格模式（2026-12-17 个人自用默认允许未签名 + SHA-256 manifest + 显式确认，M5-0A N/A/deferred），真实提权演练待 M5-2a/2b+M5-6+M5-3 真实接线与用户 UAC 在场；未改 `internal/` 与 `sandbox.enabled=false` 默认。

## M5-6 自动 LeasePlan 生成与物化补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-auto-lease.md`：沙箱任务/新 Attempt 启动路径在 worktree 就绪后自动按 task/Attempt/worktree 写入范围/显式 secret deny 策略生成 LeasePlan，严格按「secret deny（含硬链接 fail-closed）→ allow ACL/lease → provider/fs-helper/agent」顺序物化；`sandbox_leases` 以单 revision 原子持久化（`GrantPlan` + `ContractPlan`/`PlanDigest` 对齐 M5-1/M5-2b），失败不推进 revision 并回滚部分资源；终态回收/Attempt+1 新租约/重启对账沿用 M4-2 与 prod-wiring 接线。
- 缺 provider/backend/secret policy fail-closed（结构化错误，无 agent/卡/hook settings/lease）；`sandbox.enabled` 默认仍 `false`，非沙箱行为不变；真实 srt-win/daemon/安装器/生产 secret 策略来源仍未接线（见该文未决）。

## M5-6 secret-policy 生产来源接线补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-secret-deny-policy.md`：`sandbox.secret_deny` 显式配置（路径/deny_read/deny_write/reason，G3-C 同风格规范化告警忽略）+ `config.DefaultSandboxSecretDenySpecs(dataRoot)` 宿主私有基线（`secrets`/`feishu_binding.json`/`lark_credentials.json`/`cloudflared_token`/`config.yaml` 及配置凭据文件路径，始终合并不可去掉）；`core.BuildSandboxSecretDenyPolicy` 缺失/空/非法/相对路径 fail-closed（`sandbox_secret_policy_unconfigured`/`sandbox_secret_policy_invalid`），路径/硬链接错误脱敏不含明文。
- `cmd/pieqi` 在 `sandbox.enabled=true` 启动装配时构建并注入 `SecretDenyPolicy` 到 `AssembleSandboxRuntime`/`MaterializeTaskLease`/`PlanLeaseForTask`，严格「secret deny（含硬链接 fail-closed）→ allow ACL/lease → 持久化 revision」；失败不启动 agent/不写 hook settings/不推进 revision；`enabled=false` 不调用构建器、不读路径、无副作用。
- 回归测试：`internal/config`、`internal/core/sandbox_secret_policy_test.go`、`cmd/pieqi/sandbox_wiring_test.go`（临时目录/临时 `PIEQI_HOME`/fake 后端，不跑真实 srt-win/MCP/安装器）；真实 `~/.pieqi`/srt-win/sandboxd/安装器/M5-6 演练仍未决。

## M3-7 总门禁状态汇总补充（2026-12-16）

- 详见 `docs/notes/sandbox-m3-7-gate-status.md`：汇总 A1/G3-B/G3-C/G4–G13 与 M4/M5 支撑票的门禁状态、残余风险、阻塞项优先级、G3-C 授权前置检查清单与证据索引。
- **M3-7 结论：NOT PASSED / 不得签通过**；已验收（含隔离真机/临时真机）不等于上线通过。`sandbox.enabled` 与 `sandbox.g3c_audit.enabled` 默认仍为 `false`。
- 主要未闭环阻断（历史口径；2026-12-17 起 M5-0A 按个人自用决策 N/A/deferred，不再列为阻断）：M5-0A 当时签名与发布流程（已豁免/deferred）、M5-3 提权安装器与真实提权演练、G7 最终真机门、G11/G12 完整生产初始化/Reaper/崩溃对账、G3-B1 正式真机外连拒绝门（M2-0 仅历史 spike 行为观察，**不得写成结构化关闭**）、G3-C 真实 opt-in 运行（blocked/待用户授权，覆盖率未记录）；M3-6 W2 仍为 best_effort（布局 C 残余、M6 布局 D 未决）。
- 本补充只新增/更新文档，不改测试/生产代码，不 push；不代签总门禁。

## G3-B1 正式真机外连拒绝探针补充（2026-12-16）

- 详见 `docs/notes/sandbox-g3b1-network-deny-probe.md`：新增 `scripts/windows/g3b1-network-deny-probe.ps1`（纯 ASCII、PARSE 0 error、仅 worktree `.tmp-g3b1`、同一 PowerShell 进程 holder `grant`→`exec`→`revoke`/`restore`/`forget`、try/finally 清理）并单独实跑，结果 `G3B1_OK` exit 0。
- 沙箱身份 `cys\srt-sandbox`（whoami exit 0）；Host control `host_baseline=True`（`8.8.8.8:53` / `223.5.5.5:53` raw TCP OK；https/http `example.com` curl exit 0/HTTP 200；`1.1.1.1:443` 宿主超时）；沙箱临时 loopback 正向对照成功（`127.0.0.1:60880` 非 3000，`G3B1_LOOPBACK_OK`）；沙箱内 3 个 raw TCP 均 `AccessDenied:10013`、2 个 curl 均 exit 7，外连 5/5 失败。
- 清理后 `persistent_grants.state=none`、`profile_grant.state=none`、临时目录删除；`sandbox.enabled` 默认仍 `false`，未 push。
- 边界：仅外连拒绝行为探针，不提供 5157/结构化 OS 事件；G3-B1 记 `closed`（行为门），G3-B3 opt-in 不变；M3-7 总体仍 NOT PASSED。

## M5-6 provider/ACL 生产接线补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-provider-wiring.md`：`cmd/pieqi` 生产装配在 `sandbox.enabled=true` 时默认构造真实 `SrtWinACLBackend`（`PIEQI_SANDBOX_USER_SID` 必填且校验格式、`PIEQI_SANDBOX_SRTWIN_PATH` 缺省 `C:\ProgramData\pqsrt\srt-win.exe` 且必须存在/非目录、可选 `PIEQI_SANDBOX_HOLDER_PID`/`PIEQI_SANDBOX_DENY_HOLDER_PID`）与真实 fs-helper-backed `SandboxFSProvider`（`PIEQI_SANDBOX_FSHELPER_PATH` 或当前 pieqi 可执行文件 + `fs-helper` 子命令，必须存在/可执行）；缺配置/非法/不可执行/启动失败一律 fail-closed 结构化错误（`sandbox_acl_backend_unavailable`/`sandbox_provider_unavailable`/`sandbox_secret_policy_unconfigured`），装配失败不建 `sandbox/` 目录、不推进 revision。
- 保留可注入依赖 `sandboxWiringDeps`（`Getenv`/`ACLRunner`/`ACLBackendFactory`/`ProviderFactory`/`SecretPolicyBuilder`/doctor probes/`Now`）与 `core.SandboxWiringOptions.ACLBackendFactory`/`ProviderFactory`；测试用 fake CLI runner/fake probes/真实 adapter + 临时目录/测试 helper 子进程验证 secret deny → allow ACL → 持久化 revision → cleanup（`acl forget --json` 先于 `acl restore`，全程无 `--path`）及同进程 fake 拒绝；不执行真实 srt-win/系统修改。
- `enabled=false` 完全不读 env、不调用工厂、不建目录/不启进程，非沙箱行为不变；真实 srt-win/sandboxd/安装器端到端真机门、独立长存活 deny holder 服务、doctor 真实 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 探针与真实 `~/.pieqi` 验证仍待串行。

## M5-6 doctor 真实探针/配置注入补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-doctor-wiring.md`：`cmd/pieqi` 在 `sandbox.enabled=true` 时复用 provider 配置解析 fs-helper（`PIEQI_SANDBOX_FSHELPER_PATH` 或当前 pieqi exe + `fs-helper`）、srt-win 路径、sandbox SID、holder PID，并通过新增 `sandbox.control_plane_pipe` / `PIEQI_SANDBOX_CONTROL_PIPE_NAME`（环境变量优先，默认空 fail-closed）提供控制面 pipe；`internal/core` 默认探针构建器把这些字段映射到 `doctor.RealProbeConfig` 并构造全部 10 项真实探针（含 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`），随后 `EnsureFreshForStartup` 强制活探。
- 缺/非法 fs-helper 或 pipe、探针失败/超时/部分失败/无基线一律结构化 fail-closed（`sandbox_provider_unavailable`/`sandbox_doctor_config_invalid`/`sandbox_doctor_unhealthy`），配置类失败在创建 `sandbox/` 前拒绝、无目录/租约/provider/agent；`enabled=false` 不读 env、不构造探针/无目录；仅代码 seam `SandboxRuntime.DoctorSelfTestProvider()` 供后续 sandboxd daemon 注入，不启动/伪造 daemon/管道。
- 回归测试：`internal/config`、`internal/core/sandbox_doctor_wiring_test.go`、`cmd/pieqi/sandbox_wiring_doctor_test.go`、`sandboxd/...`（fake/注入/临时目录，不跑真实 srt-win/网络/daemon）；真实 srt-win/daemon/安装器/真实探针运行仍待串行真机。

## M5-3 真实 Authenticode 只读验证器补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-3-authenticode.md`：`RealAuthenticodeVerifier` 从 fail-closed 占位升级为 Windows 原生只读实现（`wintrust.dll` `WinVerifyTrust` + `WINTRUST_ACTION_GENERIC_VERIFY_V2`，`WTD_UI_NONE`/`WTD_CHOICE_FILE`/`WTD_REVOKE_WHOLECHAIN`/`WTD_REVOCATION_CHECK_CHAIN`/`WTD_CACHE_ONLY_URL_RETRIEVAL` 离线无网络；`CertNameToStrW` 取 signer subject、`CERT_CONTEXT` 编码 SHA-1 取 thumbprint、FILETIME 取有效期；只读不提权不改证书库/注册表/信任根）；非 Windows 保持 fail-closed stub；`AuthenticodeVerifier` 接口、fake、`VerifySignature`/`ValidatePublisherPin`/`VerifyBundle` 策略语义不变。
- 只读测试：缺失/空路径/目录/取消 ctx → 结构化 `invalid_signature`；非 PE/截断/空文件 → unsigned/invalid fail-closed；PATH 中已内嵌签名 PE 只读正例提取 subject/thumbprint/有效期，错误 publisher pin 被拒绝；catalog-only 系统文件（本机 `notepad.exe`）按 unsigned fail-closed。`cd sandboxd && go test ./... -count=1`、`go vet ./...`、`GOOS=linux GOARCH=amd64 go build ./...` 全部通过；未 push、未打 tag、未改 `D:\code\go\pieqi`；`sandbox.enabled` 默认仍 `false`。

## M5-6 前台 daemon 宿主与 selftest 接线补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-daemon-host.md`：新增 `sandboxd/daemon` 前台 daemon 宿主（`Config`/`New`/`Start`/`Run`/`Stop`，结构化脱敏错误）与 `sandboxd/cmd/sandboxd run` 前台本地控制管道子命令；复用 `lifecycle` 显式同意/状态机/单实例锁/原子状态存储/陈旧 PID 与陈旧锁恢复，复用 `controlpipe` DACL（显式拒绝沙箱 SID）+ 对端令牌校验 + selftest 严格约束/脱敏/大小上限，接线 `doctor.Doctor` + `doctoradapter` 注入 provider（默认 nil → `selftest_unavailable`；真实探针仅显式 `RealProbeConfig` 注入，默认不跑；CLI 不暴露真实探针），通过 ctx/Stop 优雅关闭并取消在途 selftest/连接。
- 仅代码/临时状态目录/唯一临时 pipe 的本地测试（Windows 真实命名管道 + 非 Windows 交叉编译/纯测试）；**不安装/卸载/启动/停止系统服务或常驻进程，不写注册表/启动项/计划任务/服务，不提权**；未改 `internal/`、`sandbox.enabled` 默认仍 `false`；M5-3 安装器/提权自启/服务托管、真实 srt-win/fs-helper/doctor 真实探针运行、多用户命名空间仍为未决。

## 测试稳定性修复补充（2026-12-16）

- 详见 `docs/notes/sandbox-test-stability.md`：修复两处并行/全套负载下的 flaky——（1）`sandboxd/doctor` `TestControlPlaneReachable_DefaultDialTempServer`：临时 server 启动后增加就绪轮询、正向探针超时放宽到 2s，`controlpipe.Dial` 超时错误包装 `context.DeadlineExceeded` 使移除 pipe 后确定性归类 `controlplane_timeout`（fail-closed 不变）；（2）`internal/core` `TestResolveRestartHandoff_WaitsForLateJournal`：`readRestartJournal` 对 Windows 瞬时共享占用做有限重试而非误判损坏并删除交接单，等待窗口内遇瞬时占用继续重试，测试不再忽略写入错误并将窗口放宽到 3s。
- 验证：doctor 目标 `-count=200`、doctor `-count=20`、`sandboxd/... -count=1`、controlpipe `-count=20`、core 目标 `-count=100`、core 重启相关 `-count=10` 与 `internal/core -count=1` 全绿；仅本地 commit，不 push/tag；`sandbox.enabled` 默认仍 `false`。

## M3-7 总门禁状态复核更新补充（2026-12-16）

- 详见 `docs/notes/sandbox-m3-7-gate-status.md`（2026-12-16 复核更新，工作树 `D:\code\go\pieqi-v5-m3-7-status2`，分支 `m3-7-status2`，基线 `05fc57c`）：纳入 G3-B1 正式探针关闭、M5-6 真实 srt-win/fs-helper/ACL/SecretDeny 端到端门、M5-4 真实 doctor 探针显式门 10/10、M5-2b 真实控制面拒绝探针与 controlpipe selftest、M5-3 Authenticode 只读验证器/安装器前置、M5-6 生产 auto-lease/secret-policy/provider/doctor 配置接线等证据；**M3-7 总体仍 NOT PASSED / 不得签通过**，`sandbox.enabled` 与 `sandbox.g3c_audit.enabled` 默认仍为 `false`。
- 真实门/探针证据链接：`docs/notes/sandbox-m5-6-real-gate.md`、`scripts/windows/m56-real-gate.ps1`、`docs/notes/sandbox-m5-4-real-probes.md`、`docs/notes/sandbox-m5-2b-real-probe.md`、`docs/notes/sandbox-m5-2b-control-pipe.md` §9（controlpipe selftest）、`docs/notes/sandbox-m5-3-authenticode.md`、`docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-m5-6-auto-lease.md`、`docs/notes/sandbox-m5-6-secret-deny-policy.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`。
- 边界口径：M5-6 真实门覆盖 fs-helper/ACL/SecretDeny，不替代安装器/daemon/控制面门；M5-4 显式门 10/10 不等于生产 `enabled=true` 可运行（daemon 未启动/控制面 pipe 未配置 fail-closed/selftest 宿主边界）；Authenticode 验证器已实现但无 M5-0A 证书签名正例与真实提权安装（2026-12-17 个人自用默认允许未签名 + SHA-256 manifest + 显式确认，M5-0A N/A/deferred；严格模式可选）；仍阻塞项为 M5-3 真实提权安装 + M5-6 真实演练、G7 sandboxd daemon/控制面/安装器端到端真机门、G11/G12 完整生产初始化/安装后 doctor/Reaper/崩溃对账真机闭环、G3-C 真实 opt-in 授权运行与覆盖率记录。
- 只读状态脚本 `scripts/windows/m3-7-gate-status.ps1` 已同步更新证据存在检查与阻塞项输出，保持 `M37_OVERALL=NOT_PASSED`、`CHANGES_APPLIED=none`；本补充未改测试/生产代码、未启用沙箱。

## M5-6 sandboxd CLI/config 配置面与 control_plane_pipe 联调补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-daemon-config.md`：新增 `sandboxd/config` 严格 JSON schema v1（`state_dir`/`pipe_name`/`user_sid`（兼容 `user`）/`sandbox_sids`/`sandbox_accounts`/`self_test_timeout`/`doctor`/`lifecycle` 只读期望；拒绝未知字段/类型错误/尾随数据/凭据字段），解析与校验不创建目录/不执行探针。
- CLI：`sandboxd run --config FILE [--doctor-config FILE]`（CLI > config > 默认优先级；`--pipe` 为 `--pipe-name` 别名；参数/配置错误结构化脱敏 exit 2，运行门失败 exit 1；保留 `-version`/`-capabilities`）；`sandboxd config validate --config FILE` 只读校验并打印脱敏摘要（exit 0/2）；错误/日志不含 state_dir/路径/pipe/SID/凭据明文。
- doctor：`doctor.enabled`/`probe_timeout`/`cache_enabled`/`cache_ttl` 映射 `doctor.Config`；`allow_real_probes` 默认 false，`real_probes` 与门不匹配/缺 exe/pipe/sid/temp_root/相对路径/盘符根等 fail-closed；显式开启时映射 `doctor.RealProbeConfig` 全字段（不设置回调），本任务不执行真实探针；lifecycle/consent 仅只读期望（不自动同意/不写状态/不绕过 consent 门）。示例 `sandboxd/config.example.json`。
- 本机联调：Windows 测试用临时 state dir + 显式 consent 状态 + 唯一临时 pipe，配置化启动 in-process `sandboxd run` daemon，当前用户 Dial+hello+selftest 返回 doctor 报告（fake probe 注入），Stop/ctx 取消优雅退出并清理 pipe/lock/状态保留；CLI `run --config` 前台启停；`cmd/pieqi` 新增跨 module 配置一致性测试与 Windows in-process daemon + pieqi doctor `controlplane.reachable` 探针 Dial 成功测试（不启动真实 pieqi/3000、不写真实 `~/.pieqi`）。
- 验证：`cd sandboxd && go test ./... -count=1` 全绿、`GOOS=linux GOARCH=amd64 go build ./...` + `go vet ./...` 通过、`go test ./cmd/pieqi -run 'TestSandboxControlPipeCompat' -count=1` 通过（root 测试临时 `web/dist/index.html` 占位已删除）；仅本地 commit，不 push/tag；`sandbox.enabled` 默认仍 `false`；真实探针运行/服务安装/真机 pieqi 联调仍待后续授权门。

## M5-6 生产 enabled=true 装配真实启动门补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-6-prod-real-gate.md`：新增显式门 `internal/core/sandbox_prod_real_gate_windows_test.go`（`PIEQI_M56_PROD_REAL_GATE=1`，默认 skip）与纯 ASCII wrapper `scripts/windows/m56-prod-real-gate.ps1`；在 `.tmp-prod-real-gate` 临时目录 + in-process 前台 sandboxd daemon（临时 state dir/显式 consent/唯一临时 pipe/注入内存 doctor 报告 selftest）下，走生产 `AssembleSandboxRuntime` enabled=true 装配：真实 srt-win ACL/deny、真实 `BuildSandboxSecretDenyPolicy`（temp dataRoot 基线 + 显式）、真实 `PersistentLeaseManager`/SQLite/AuditStore、真实 fs-helper 子进程、真实 doctor 10 项探针（startup 与 pre_task 均 10/10、`cache_status=force`）；真实租约内写成功、租约外/secret deny 被拒、无同进程 fake 降级；清理后 helper 退出、租约 revoked、`srt-win status` 为 `none/none`、临时目录与临时 `web/dist` 占位删除。
- 边界：不替代 M5-3 安装器/UAC/系统服务/登录自启/真实 `~/.pieqi` 部署，不宣称 M3-7 通过；`sandbox.enabled` 默认仍 `false`；未修改生产代码。

## M5-2a Windows 每用户登录自启适配器骨架补充（2026-12-16）

- 详见 `docs/notes/sandbox-m5-2a-windows-autostart.md`：在 `sandboxd/lifecycle` 增加 `CommandRunner`/`FakeCommandRunner`/`ExecCommandRunner`（真实 runner 仅定义，`AllowRealCommands`/`AllowSystemChanges` 默认 false 双 gate）、`WindowsScheduledTaskAutostart` 骨架（任务名含用户/session/hash、per-user ONLOGON `/RL LIMITED` 不存凭据、动作 `run --config`、Query/Create/Change/Disable/Delete/Status fake 测试、XML 电池/延迟/交互令牌/LeastPrivilege 定义、结构化脱敏错误）、`StartupFolderFallback` 显式非默认计划（拒绝 RunKey、不写文件）及与 lifecycle Manager consent/撤回/升级/repair/卸载协作测试；`AutostartSpec`/`PersistedState` 透传可选 `ConfigPath`。
- 验证：`cd sandboxd && go test ./... -count=1`、`go vet ./...`、`GOOS=linux GOARCH=amd64 go build ./...` 与 `go vet ./...` 全通过；仅本地 commit，不 push/tag；未实际注册计划任务/写注册表/Startup/服务/任务 XML，未调用真实 `schtasks`，`sandbox.enabled` 默认仍 `false`；真实 UAC/安装器物化与登录自启真机演练留 M5-3/M5-6。

## M3-7 最终阻塞复核补充（2026-12-16，基线 `59f5731`）

- 详见 `docs/notes/sandbox-m3-7-gate-status.md`（最终阻塞复核更新，工作树 `D:\code\go\pieqi-v5-gate-adr`，分支 `gate-adr`）：纳入 `docs/notes/sandbox-m5-6-prod-real-gate.md`（生产 `enabled=true` 装配真实启动门在临时目录 + 真实 srt-win/fs-helper/ACL/SecretDeny + 前台 daemon/controlpipe + doctor 10/10 真实探针下通过，真实租约物化/租约内写/租约外与 secret deny 拒绝/清理/`doctor_check` 审计通过）、`docs/notes/sandbox-m5-6-daemon-host.md`（前台 daemon 宿主 + controlpipe selftest）、`docs/notes/sandbox-m5-6-daemon-config.md`（严格配置面/CLI 与 pieqi `control_plane_pipe` 联调）、`docs/notes/sandbox-m5-2a-windows-autostart.md`（Windows 登录自启适配器骨架，仅 fake/默认 gate 拒绝真实 schtasks/注册表/服务/Startup）、`docs/notes/sandbox-test-stability.md`（doctor controlplane 与重启交接单并行 flaky 修复）。
- **M3-7 总体仍 NOT PASSED / 不得签通过**；`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false` 默认保持。生产 enabled=true 临时布局真实启动门通过**不替代** M5-3 安装器/UAC/系统服务/登录自启/真实 `~/.pieqi` 部署；G7/G11/G12 仍 `partial`（已补前台/临时布局真实启动证据但仍非安装器/UAC 关闭）；M5-0A 证书/签名流水线当时未落（2026-12-17 个人自用豁免 N/A/deferred，不再阻断；严格模式可选）与 M5-3 真实提权安装/回滚/repair 未做；G3-C 真实 opt-in 授权运行与覆盖率记录当时未执行（2026-12-17 10:00 已完成）。
- 只读状态脚本 `scripts/windows/m3-7-gate-status.ps1` 同步更新新文档/脚本检查项与状态输出，保持 `M37_OVERALL=NOT_PASSED`、`M37_SIGNOFF=FORBIDDEN_DO_NOT_SIGN_PASSED`、`CHANGES_APPLIED=none`；纯 ASCII、只读、不访问网络/服务/真实 `~/.pieqi`/系统变更。

## M6 布局 D 决策备忘补充（2026-12-16）

- 详见 `docs/notes/sandbox-m6-layout-d-decision.md`：梳理 v5 plan/impl-plan 的 M6/布局 D 定义与 M6-1/M6-2 出口、M3-6/W2 布局 C 残余（共享 `.git/objects` 篡改、`best_effort/guarantee=not_provided`、检查到 merge TOCTOU、无周期 ticker、工作区改动不在范围、Git 卫生检查范围、宿主 `git worktree add` 未隔离 global/system config 等）、候选方案（A 每任务独立 gitdir/对象库、B 强制检查-合并协议、C fs-helper 管控 git 写入、D 对象图完整性校验/隔离克隆验证（非 Snapshot 产品）、E 维持布局 C+风险接受）、推荐方向（A+B 为主、C 纵深、D 验收证据）与成本/风险，及需用户拍板的 D1–D7 决策点（方案范围/隔离粒度/合并协议/是否生产启用前置/旧任务迁移/`worktree add` 隔离/W2 可证明验收标准）。
- 本票**仅决策备忘**：未改代码/测试/配置、未实施布局 D、未宣称 W2 强隔离关闭；M3-6 的 `best_effort/not_provided` 结论与 M3-7 NOT PASSED 保持；需用户拍板后另立 M6-1（ADR/设计评审/契约更新）与 M6-2（实现/真机验收）。

## 用户/外部介入清单补充（2026-12-16）

- 详见 `docs/notes/sandbox-user-intervention-pack.md`：汇总需用户/外部介入事项与优先级——P0：G3-C 真实 opt-in 授权与提权串行运行（runbook/只读 dry-run/前置检查/回滚/覆盖率记录空）、M5-0A 证书采购/发布者身份/启用 pin/签名与发布流水线（验证器已就绪但无真实证书/自产签名正例）、M5-3/M5-6 真实提权安装/升级/回滚/repair/崩溃对账演练（需 M5-0A + M5-3 真实接线 + 用户在场确认 UAC/目标机/回滚方案；M5-6 计划 CLI 仍为占位不可当已可用）、系统服务/登录自启真实注册与真实 `~/.pieqi` 部署验证（自启适配器仅 fake/默认 gate，前台 daemon 非安装服务，v1 无 LocalSystem 守护）；P1：M6 布局 D 决策、旧审批按钮 v2 产品决策、scoped session TTL（当前代码常量 `30m` 未进配置）是否进配置；P2：多用户/非 Windows 支持范围、独立长存活 `DenyHolderPID` holder 架构（当前缺省复用 holder PID + 启动 warn，真实门同 PID）。
- 每项列明现状/为什么需要用户介入/需要谁做什么/前置条件/精确命令或引用文档/风险与回滚/验收标准/不做的后果；明确这些事项未完成前 **M3-7 不得签通过、`sandbox.enabled` 保持 `false`**，不伪造完成。

## M5-0A 个人自用策略与总门禁索引补充（2026-12-17）

- 详见 `docs/notes/sandbox-m5-0a-personal-scope.md`：用户决策「个人自用，不做强制 Authenticode 签名」；M5-0A 标记 **N/A / deferred（用户决策 2026-12-17）**，从 P0 阻断/待介入与 `BLOCKING_ITEMS` 移除；安装器默认 `SigningPolicy.RequireSignature=false`：未签名 bundle 允许但必须通过 manifest SHA-256 完整性校验 + 显式未签名确认（`UnsignedConfirmation`，默认 fail-closed；`ErrUnsignedConfirmationRequired`/`unsigned_confirmation_required`）；带签名但无效/verifier 错误/pin 冲突仍 fail-closed；默认不调用真实 WinVerifyTrust；`RequireSignature=true` 严格模式保留未来对外分发。
- 同步更新：`docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-m5-3-authenticode.md`（默认个人自用未签名策略与 verifier 可选）、`docs/notes/sandbox-m3-7-gate-status.md`（M5-0A N/A/deferred；保留 M5-3/M5-6 真实提权演练、系统服务/登录自启/真实 `~/.pieqi` 部署、G7/G11/G12 真机闭环、M6 等阻断；**M3-7 总体仍 NOT PASSED / 不得签通过**）、`docs/notes/sandbox-user-intervention-pack.md`（M5-0A 移出待办，记录已完成/已决策与风险接受）、`scripts/windows/m3-7-gate-status.ps1`（`M5_0A_STATUS=na_personal_use_unsigned_scope_decision_20261217_cert_deferred`、`BLOCKING_ITEMS` 不含 M5-0A）、`scripts/windows/m5-3-installer.ps1`（只读 dry-run 输出个人自用策略字段，仍无 apply/install/commit 开关）。
- 代码/测试：`sandboxd/installer`（`SigningPolicy.RequireSignature`、`VerifyBundle` 个人自用分支、`UnsignedConfirmation` 确认门、`ActionPlan`/审计字段 `signature_status`/`signature_required`）、`sandboxd/drill`（默认个人自用未签名确认 vs `RequireSignature=true` 严格模式）与 `personal_scope_test.go`；`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false` 默认保持，未执行真实 UAC/提权/安装/服务/注册表/计划任务/ACL/SID/证书操作/真实 srt-win/MCP。