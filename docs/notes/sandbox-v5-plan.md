# Pieqi 沙箱方案 v5（冻结版）

> **档 A（lean）口径**：本分支从 main 重建，仅保留沙箱 MVP 本体与直接依赖。
> 已剥离 M0-1/M0-2b/M0-4/M0-5/M0-6/M0-8、需求 merge 拆分与 sandboxd 发布/安装工程化
> （installer/Authenticode/autostart/drill）。鉴权回到 main 内网放行 + 外网 Access/tunnel token；
> **档 A（lean）已知限制**：管理 API 鉴权保持 main 行为（内网放行 + 外网 Access/tunnel token），不在 main 之外新增收口；「G5 管理 API 隔离」不在 lean 分支宣称范围（已知裁剪项），`X-Pieqi-Sandbox-Identity` 头方案因生产无注入点、空转已移除。详见 `docs/notes/sandbox-mvp-leftovers.md` 档 A 口径。
> 本文历史记录中涉及宿主凭据/hook token/安装器的描述仅作设计追溯，不代表本分支现行行为。


- 状态：**已冻结，可进入施工拆分**（2026-12-15）
- 来源：v4 冻结版经 304456.xyz（codebuddy / group/wb-df-flash）三轮对抗评审收敛（任务 f2d05fd5-23ac-49a2-889a-b76cf11cc236）
- 配套：`docs/adr/0026-task-sandbox-and-workspace-isolation.md`（授权模型与背景）、`docs/notes/sandbox-boundary-and-permission-contract.md`（权限契约草稿）、`docs/notes/windows-sandbox-spike.md`（实测与施工单）
- 说明：本文为 v5 定稿；与 ADR-0026 前文/v3 冲突时以本文与 v5 冻结清单为准。
- **2026-12-16 修订（优先于本文冲突处）**：G3-B 按 B1 定稿（G3-B1 真机外连拒绝探针 + G3-B2 `tool_best_effort` 归类，B2 后移；不宣称结构化网络拒绝事件）；G13 按负探针实测关闭（`g13_sandbox_can_manage_srt: false`，升级/重装复跑）；deny-read 定为纵深必需项（非任务级秘密隔离，必须显式 `--deny-read`/`acl stamp`，未授权≠不可读）。详见 `docs/notes/sandbox-m0-decisions.md` §14、ADR-0026 修订 v4、`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-0-spike-result.md`。

## 0. 背景与定位

Pieqi 是 Windows 上的 Go 服务（任务编排 / 审批 / 多 agent 调度：Claude Code、CodeBuddy、Cursor、dsh；传输有 ACP、print、claude-sdk-bridge）。引入 OS 级沙箱（Anthropic sandbox-runtime / SRT，Windows 侧 srt-win 0.0.1）的目标是收敛**误操作**与**仓库内提示注入**导致的写扩散；不承诺抵御蓄意主机逃逸。沙箱是 backend，不是 pieqi 的分支；编排层对有无沙箱无感知，交互流程、卡片序列、幂等语义两种模式一致，只是权限判定不同。

第三轮对抗评审确认的 6 条权限面事实（P1–P6）与宿主侧事实是 v4/v5 的前置：`/internal/hook` 无鉴权、`intervene` 可自批、`PATCH /api/settings` 的 `spawn_overrides` 可换任意 exe、ACP `fs/write_text_file` 宿主代写、`hook_tools` 缺 PowerShell、Git 分类器不检查 `-c/--git-dir/--work-tree/-C/--exec-path` 值；宿主两条 git 路径无 `-c`、监听 `0.0.0.0`、merge/cleanup 只按 refs/heads 分支名判。

## 1. v4 → v5 关键变化（相对 v4 冻结版）

- **Forbidden 拆两段**：`Classify → ForbiddenPolicy（两模式恒执行）→（沙箱? LeaseCheck）→ autoApprove → 卡片`；非沙箱不宣称抗同用户 agent。
- **worktree `.git` 指针**显式 deny-write + 宿主校验 `rev-parse --absolute-git-dir`。
- **祖先授权**与 Forbidden 集或他任务活跃租约相交 ⇒ 直接拒绝（含 junction 真实目标）。
- **宿主写服务**：同一句柄校验并写入 + 独立 `fs-helper` 子进程 + per-Attempt 受限令牌。
- **秘密读隔离**升为独立承诺（仅宿主秘密与文件型私有配置）；不承诺 per-Attempt 凭据对其他沙箱任务进程内存/env 隔离。
- **hook token** 冻结为 create-only；**sdk-bridge** 沙箱模式拒绝 `sandbox_unsupported_transport`。
- **身份模型**：新增 `LogicalTaskID`，执行身份 `(LogicalTaskID, Attempt)`；NodeID 不作全局键。
- **混合模式**：仓库进入沙箱模式期间禁止非沙箱任务；卫生检查覆盖三层 config + `.gitattributes` filter；宿主 git 用隔离 config。
- **Unclassified 默认人工**；所有工具 kind 强制注册 parser。
- **卡片等价性**改分层断言（in-lease / out-of-lease / forbidden）。
- **sandboxd** 两层（每用户无管理员后台进程 + 一次性提权 installer，不设 LocalSystem 守护）；同仓独立 module/制品/安装包；控制面命名管道 + DACL 拒绝沙箱 + 对端令牌校验；接口补全，Snapshot 不做；LeasePlan revision 单一真相。
- **安装/升级/健康**：签名原生 exe + 哈希/Authenticode + 离线 bundle；drain 超时 abort、禁止静默自动升级；doctor 正反探针（含凭据读必须失败）。

## v5 冻结清单

| 域 | 冻结内容 |
|---|---|
| **定位与承诺** | 沙箱是 backend；目标是收敛误操作与仓库内提示注入导致的写扩散，不抵御蓄意主机逃逸。承诺 = 写限制 + 进程内工具面限制 + **秘密读隔离（仅宿主秘密与文件型私有配置）**；读、网络、进程可见性不承诺；跨任务会话日志可见已接受，但不覆盖宿主秘密。**非沙箱模式不宣称抵御同用户 agent 直接调用**，只保证未鉴权 API 拒绝 + 中介路径策略一致。 |
| **身份模型** | 逻辑任务 = `LogicalTaskID`（materialize 生成；Attempt+1 复用；plan 替换生成新值；短路径任务 = TaskID）；执行身份 = `(LogicalTaskID, Attempt)`；`TaskID` 每 Attempt 唯一；worktree/分支以 `TaskID` 为键；禁止 `NodeID` 作全局键；跨 Attempt 权限/租约/凭据默认不继承；`Attempt` 为真实字段（0/缺省按 1）。 |
| **不变式 W1–W3** | W1 宿主执行面不相交：不授 `.git/config`、hooks、info、可执行配置；`<worktree>/.git` 指针显式 deny-write，宿主每次使用前校验 `rev-parse --absolute-git-dir` == `.git/worktrees/<id>`，不等即冻结。W2 逻辑任务状态隔离：v1 用 Git 布局 C，`enforcement=best_effort / detection=enabled / guarantee=not_provided`；同仓仅一个沙箱任务 Git 写阶段，且**仓库进入沙箱模式期间禁止非沙箱任务**；每 Attempt 记录 refs 快照 + 执行期检查 + merge 前检查；非本任务 ref 变化即冻结；不得把串行当 W2 证明；v2 目标布局 D。W3 规划会话与任务面不相交。 |
| **Git 授权与卫生** | 写集：worktree（不含 `.git` 指针）、`.git/worktrees/<id>`、`refs/heads/task` 父目录、`logs/refs/heads/task` 父目录、`.git/objects`、工作文件；不授 config/hooks/info/req refs/remotes/stash/packed-refs；分支保持 `task/<TaskID>`；关闭 `maintenance.auto/gc.auto`。卫生检查覆盖 system/global/local 的 `core.hooksPath`、`core.fsmonitor`、`filter.*` 及 worktree `.gitattributes` 的 filter 引用；宿主 git 全程 `-c core.fsmonitor=false -c core.hooksPath=<真实空目录>`，merge/checkout 用隔离 git config（临时空 global/system + 必要身份项）；任一不满足拒绝进入沙箱。 |
| **权限判定** | 链路：`Classify → ForbiddenPolicy →（沙箱? LeaseCheck）→ autoApprove → 卡片`。`ForbiddenPolicy` 模式无关、两模式恒执行（共用单测）；`LeaseCheck` 仅沙箱，非沙箱恒 `InLease`。Resolver 两态：`Classified / Unclassified`；**Unclassified 默认人工**（Forbidden 类才拒）；解析失败 ≠ 只读；所有工具 kind 强制注册 parser，未注册构造性 Unclassified；扩权/重试一律从 `RawInput` 重新规范化，不信任 agent 回报路径，stderr 仅触发重解析；请求带 `RawInput/CanonicalOp/Resources/ParserVersion`。资源三类：可申请 / 永不可申请（能力级优先）/ 不可见。 |
| **Lease 与写入** | `LeaseGrant` 绑 `TaskID+Attempt+Principal+Resource+Operation+TTL/MaxUses/PolicyVersion`。`Grant/Revoke` 同步返回 `applied revision`；仅 `applied == current` 放行，apply 失败 fail-closed；pieqi 重启/崩溃后与 sandboxd 对账并按 `Attempt/TaskID` 前缀幂等回收孤儿 ACL/SID。`Resolve`：不存在路径按「最近存在祖先 realpath + 规范化后缀」；拒绝 `..` 逃逸、8.3 短名、UNC/设备路径、未授权祖先 reparse point；包含关系基于解析后真实目标。`Grant/LeasePlan` 与 Forbidden 集或他任务活跃租约相交 ⇒ **直接拒绝**（含 junction 真实目标）；不做自动 deny ACE（留 v2）。所有宿主写入口（write/create dir/rename/delete/copy/move/edit/ACP 代写/agent 私有配置）统一 Filesystem Service → 同一 LeasePlan → 校验并写入；**同一句柄**校验（不跟随 reparse，取最终路径/卷 ID/文件 ID）并写入；创建校验父目录句柄，删除/重命名校验父目录句柄，重命名同时校验源与目标句柄；写服务由**独立 helper 子进程**以 per-Attempt 受限令牌执行，不做 Go 进程内令牌模拟，不继承宿主 env/凭据/句柄，不暴露任意路径写 API。 |
| **安全边界与凭据** | loopback 不作认证边界：控制面 API 全部鉴权；管理 API 用宿主凭据，永不进沙箱可读路径；hook token 冻结为 **create-only**（只 `create_request`，永不 resolve/decide），服务端仅从 token 绑定 `TaskID+Attempt`，resolve 只认宿主凭据。秘密读隔离为独立承诺：秘密只存宿主内存或显式 deny-read ACE 位置，不依赖 `profile grant`；沙箱内读凭据路径必须失败，作为 doctor/上线门否定探针。**不承诺 per-Attempt 凭据对其他沙箱任务进程内存/env 隔离**（per-Attempt OS 主体推迟）。每任务私有 HOME + 精确 `safe.directory`（不再 `*`）+ 固定 `GIT_CONFIG_GLOBAL/SYSTEM/COUNT`；沙箱 env 零继承、显式透传四类（凭据/代理/PATH/HOME），高权限宿主凭据绝不进 env。凭据策略归 pieqi，sandboxd 只接收 opaque per-Attempt 凭据并负责隔离注入。sdk-bridge 在沙箱模式声明不提供 W2：创建时拒绝 `sandbox_unsupported_transport`，不静默回退/自动换传输；能力矩阵按 agent×transport 暴露；planned 任务启动时同样 fail-closed。 |
| **失败与降级** | fail-closed；删除自动 `on_failure: fallback`（既有配置加载期显式告警迁移）；初始化失败不启动；降级只能用户显式确认后走 `Attempt+1`（展示无沙箱徽标）；不做静默降级。 |
| **事件与审计** | 每次工具调用必产 `ToolInvocation`；`PermissionEvaluation / Decision` 分离，免审标 `decision=auto`；前端不把只读调用渲染成卡片。`DenialSource` 分 `policy / network_proxy / windows_audit / tool_best_effort`，后者永不升级为权威 OS 事件；事件带单调序号 + cursor/ack + 丢失检测；审计库/日志不在任何租约内且写拒绝。G3-A（Check/Grant 结构化事件）+ G3-B（网络代理拒绝事件）阻断（2026-12-16 修订：G3-B 按 B1 降级为 G3-B1 探针 + G3-B2 `tool_best_effort` 归类，B2 后移；见 ADR-0026 v4 / m0-decisions §14）；G3-C（Advanced Audit + SACL + 4656 Failure）默认关闭、仅 opt-in 诊断、不阻断、覆盖率不作保证。 |
| **验收等价性** | 分层断言：in-lease 两模式卡片序列逐条相同；out-of-lease 沙箱多一张强制人工卡；forbidden 两模式无卡直接拒（沙箱多一条 deny 记录）。验收样本按三层分别断言。 |
| **sandboxd 组件化** | v1 同仓独立 module：`cmd/sandboxd` + 独立版本号/制品/安装包/服务，不拆独立 git 仓库（第二消费方再拆，双向 pin + 契约测试）。两层：**每用户后台进程**（登录用户身份、无管理员：Resolve/ValidateWrite/Exec/用户对象 ACL 物化/事件）+ **一次性提权 installer**（WFP、沙箱账户、srt-win 安装/升级、profile grant，仅暴露状态/能力）；不设 LocalSystem 常驻守护。控制面命名管道 + DACL 显式拒绝沙箱账户/capability SID + 对端 PID→令牌 restricted SID 校验；禁止任何未鉴权 loopback mutation；`/v1/info` 若走 HTTP 仅只读非敏感并绑 `127.0.0.1`。服务端自己强制约束（Forbidden 路径、包含关系、最大 TTL、Attempt 主体、拒绝无沙箱 Exec、拒绝卷根/系统目录 Grant）。 |
| **契约与接口** | `Info / Resolve / Grant / Revoke / ValidateWrite / Exec（流式双向 stdio+stderr+退出码+进程树 Kill）/ Kill / Destroy / Events(cursor+ack) / SelfTest`；`Snapshot` 不做。契约协商：`{min,max}` 区间求交 + feature flags（`git_layout C|D`、`deny_read`、`per_attempt_principal`、`event_sources`、`exec_streaming`、`loopback_mode`）；Create/Exec 握手复核；能力声明必须 doctor 实测背书；不兼容禁用沙箱并给可行动错误。pieqi 持有带 revision 的 `LeasePlan` 为单一真相，sandboxd 物化并回报 applied revision；ACL 与 Filesystem Service 同源物化。任务元数据记录 contract/backend/payload hash/policy/parser 版本。 |
| **安装/升级/健康** | 签名原生 exe 安装器（不用特权 `.ps1`）；pieqi 只启动已签名 setup，UAC 由用户显式确认；哈希 + Authenticode 发布者双校验；离线 bundle 内嵌 payload/本地镜像，运行期不静默下载。升级：drain 到零活跃沙箱进程（含孙进程、waiting_input、同 Attempt 跨轮）后升级；超时 abort（不杀任务不强行升级）；禁止静默自动升级（`--check` 通知 + 用户显式 `--apply`）；回滚 = 保留旧 payload + 显式 repair + doctor 重验 + ACL/SID reaper。健康 = 活探（WFP filter/marker/账户/受控 exec），非状态文件；正反探针：租约内写成功、租约外写拒绝、凭据路径读必须失败、跨 Attempt 根拒绝、管理 API 拒绝、拒绝事件产生；短 TTL 缓存 + 任务启动前重验 + 时间戳/版本入审计。v1 单用户本机边界；多用户按用户命名空间隔离或明确警告；sandboxd 仅本机，协议不设计为可远程复用。doctor 探测敏感 loopback 端口并告警。 |
| **v1 明确不做** | 独立 git 仓库、`Snapshot`、多 backend 抽象/E2B/microVM（只留 backend 字段与能力位）、自动升级/自动回滚流水线、G3-C 默认启用、完整 Credential Broker（v1 显式 env 白名单 + 凭据不进沙箱 + 秘密读否定探针）、跨机器 sandboxd、敏感端口自动处置。 |

## 施工顺序

| 阶段 | 内容 | 出口条件 |
|---|---|---|
| **M0** | 修 P1–P6：`spawn_overrides` → `intervene` → `/internal/hook`（含 hook token create-only 改造）→ ACP 代写 → PowerShell matcher → Git `-c` 值分类；同时修 API 鉴权与监听收口（`127.0.0.1` 需 tunnel 回归） | P1–P6 回归测试；G5/G6 预检通过 |
| **M1** | 统一权限模型：`Classify → ForbiddenPolicy → LeaseCheck` 两阶段；Resolver 两态 + 工具 parser 注册制 + Unclassified 默认人工；`LogicalTaskID` 字段落地（Attempt 恒 1）；事件模型（ToolInvocation/PermissionEvaluation/Decision、DenialSource）；`LeasePlan` + `LeaseGrant` 契约与 revision 语义 | 两模式 Forbidden 共用单测；事件流 request/decision 可逐条 diff |
| **M2** | SRT 完善（进程内阶段）：HOME/私有配置隔离、ACL 生命周期与 reaper、junction/reparse 规则、`Resolve` 规范化、`.git` 指针 deny-write、Git 卫生检查、`fs-helper` 独立子进程 + 同句柄校验写入、MCP 策略（仅 stdio）、秘密读隔离 deny-read + 否定探针、G3-A/B 事件、hook/凭据边界 | 正反探针全绿；G7/G8/G9/G10/G11/G12 通过 |
| **M3** | 验收 G4–G12（含卡片三层等价性断言、混合模式互斥、宿主 git 隔离配置、W2 best_effort 检测与冻结） | 上线阻断门全部通过；G3-C 仅记录 opt-in 覆盖率 |
| **M4** | Attempt 正式化：Attempt+1 创建路径、跨 Attempt 不继承、按 `(LogicalTaskID, Attempt)` 绑定租约/凭据/事件；降级确认 UI | Attempt+1 端到端；跨 Attempt 根拒绝探针 |
| **M5** | sandboxd 抽出：同仓 `cmd/sandboxd`、每用户后台进程 + 一次性提权 installer、命名管道控制面 + 对端令牌校验、版本化契约与能力协商、活探健康、升级 drain/回滚/repair、离线 bundle 与签名校验、sdk-bridge 能力矩阵禁用、任务元数据版本记录 | 契约测试；升级/回滚/repair 演练；未安装→安装→健康→启用全流程；无 LocalSystem 守护 |
| **M6** | Git 布局 D（每任务独立 gitdir/refs/对象库策略），按 v2 目标替换布局 C 的 best_effort W2 | 布局 D 设计评审 + W2 升级为可证明/可声明 |

**v5 冻结，可进入施工拆分。**
