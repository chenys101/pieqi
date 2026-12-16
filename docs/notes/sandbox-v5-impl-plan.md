# 第二轮回应与实施计划 v2

> **2026-12-16 修订（优先于下文冲突处）**：G3-B 按 B1 定稿——G3-B1 真机外连拒绝探针（阻断）、G3-B2 `tool_best_effort` 归类（必须实现，不要求 OS 级证据）、G3-B3 WFP 5157 仅 opt-in；`tool_best_effort` 永不伪装为 `windows_wfp_audit`；B2 后移，M3-7 不得写 G3-B「已关闭为结构化」。M2-0 已给出 `g3b_structured_event: false`、`deny_read_supported: true`；G13 按负探针实测关闭（`g13_sandbox_can_manage_srt: false`，升级/重装复跑，脚本 `scripts/windows/g13-negative-probe.ps1` 纳入验收）；deny-read 定为纵深必需项（非任务级秘密隔离，必须显式 `--deny-read`/`acl stamp`，未授权≠不可读）。详见 `docs/notes/sandbox-m0-decisions.md` §14、ADR-0026 修订 v4、`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-0-spike-result.md`。
## 1. 逐条回应

### 1.1 对评审结论的回应

| 评审项 | 回应 | 修订动作 |
|---|---|---|
| **G4–G12 定义缺失、原猜测映射错误** | **接受**。撤回第一轮按主题猜测的 G4–G12 映射，按你给的定义重排 M3 | M3-1 改为 **A1 卡片三层等价性**；新增 M3-2～M3-5 分别覆盖 G4/G8/G9、G5/G6、G7、G10/G11/G12；M3-6 保留混合模式/宿主 git 隔离/W2 验收；M3-7 总门禁执行与 G3-C 记录 |
| **M0-9 与 M2-6 去重** | **接受** | M0-9 只做宿主 git 最小硬化（`-c`、refspec 前缀、隔离 config、关闭 maintenance），改为 M0 必需票，删除「或合并」；M2-6 拆为 **M2-6a 卫生检查/宿主 git 隔离** 与 **M2-6b W2 快照/检测/冻结** |
| **M0-5 不是 P4 关闭** | **接受** | M0-5 明确为「M0 临时防线」；G7 必须等 M2-8 + M2-9a～e 的 fs-helper 同句柄服务；**M0–M1 期间不得启用沙箱模式**，写入 M0-5 验收、M1-6 配置门与 M3-4 门禁 |
| **拆大票** | **接受** | M2-6 → M2-6a/6b；M2-9 → M2-9a～9e（ACP / hook_settings / checkpoint-rewind / agent 私有配置 / 全仓盘点）；M2-12 → M2-12a（事件模型+DenialSource+G3-A/B）/ M2-12b（审计存储 cursor/ack/保留）；M2-11 前加 **M2-0 denyRead/网络拒绝事件 spike** |
| **首轮顺序矛盾** | **接受** | 第 1 周并行 M0-1/6/7 + **M0-0 口径对齐 + M0-2a 调用方清单/凭据迁移设计**；设计通过后立即实施 M0-2b → M0-3/M0-4，不等第 2 周结束 |
| **M2-1 路径发现** | **接受** | 保留 M2-1，归 `pieqi sandbox paths discover/plan/apply/check/explain` CLI + `GET /api/sandbox/paths` |

### 1.2 对遗漏补票的回应

全部**接受**，已落为以下票：

| 遗漏项 | 新增/调整票 |
|---|---|
| 人类审批路径迁移（本机 UI/PWA、飞书/IM、CF Access/外链 token、cloudflared、自重启健康检查、hook 回连、本地 CLI） | **M0-2a 调用方清单 + 宿主凭据迁移方案（设计票）**；**M0-2b** 才实施 |
| `127.0.0.1` 收口断 LAN 访问、`::1`、cloudflared `LocalURL` | **M0-8** 增加产品确认/公告前置；同步验证 IPv4/IPv6 与 `LocalURL`，并做 tunnel/自重启回归 |
| 安装器签名证书采购/发布流程 | **M5-0A 签名与发布流程前置票**（阻塞 M5-3） |
| sandboxd 每用户后台进程生命周期（登录自启、显式同意、卸载/升级停止） | 拆为 **M5-2a 后台进程生命周期** 与 **M5-2b 控制面协议** |
| 持久化（LeasePlan revision、审计库、旧任务 LogicalTaskID 回填） | **M1-5** 增加 `sandbox_leases` 表/迁移测试；**M2-12b** 增加 `sandbox_audit_events` 表/迁移/保留；**M1-3** 增加旧任务 `LogicalTaskID=ID` 回填迁移测试 |
| 字段冻结提前到 M1-6 | **M1-6** 冻结 `LogicalTaskID`、`Attempt`、`SandboxMode/sandbox_mode_at_start`、`FailureClass`、需求 `sandbox_enabled`（默认 off/空）；M4-3 只做降级确认 UI 与行为 |
| sdk-bridge 默认 transport | 新增 **M1-7 能力矩阵与传输准入**（创建时拒绝 `sandbox_unsupported_transport`、planned 启动 fail-closed、提示切 print/ACP、不静默回退）；原 M5-5 删除/合并 |
| `spawn_overrides` 删除后的替代入口 | **M0-0** 拍板替代入口（host-only `config.yaml`/安装期 manifest/签名白名单候选）；**M0-1** 依赖 M0-0 结论实现 |
| `on_failure: fallback` | 当前无 sandbox 配置段、无旧配置可迁移；新配置不提供该字段，未知/`fallback` 值加载期告警并忽略；**M1-6/M3-5** 按此验收 |

### 1.3 对 20 条裁决的逐条回应

| # | 裁决要点 | 回应 | 落点/影响 |
|---:|---|---|---|
| 1 | G4–G12 用新定义；G3-A/B schema 在 M0-0 固化；G3-B 先 spike | **接受** | M0-0、M2-0、M2-12a、M3-2～M3-5 |
| 2 | G3 与 ADR 旧结论冲突以 v5 为准 | **接受** | G3-A/B 阻断、G3-C opt-in 默认关 |
| 3 | `on_failure` 新配置无字段，未知值告警忽略 | **接受** | M1-6、M3-5 |
| 4 | `LogicalTaskID` 语义（plan 替换新值、Attempt+1 复用、短路径=TaskID、旧任务回填=TaskID） | **接受** | M1-3、M1-6、M4-1 |
| 5 | `Attempt+1` 为显式用户动作（API+UI），新 TaskID/AttemptBaseRef/复制 Node 依赖与 AC/旧 Attempt 保持 failed/下游按 Node completed | **接受** | M4-1、M4-3 |
| 6 | 字段冻结在 M1-6，plan 替换生成新 LogicalTaskID，模式快照随新任务 | **接受** | M1-3、M1-6；M4-3 改为 UI/行为 |
| 7 | hook create-only 保持同步阻塞；token 经环境变量；只覆盖 print 路径 | **接受** | M0-4；验收增加服务端从 token 派生 TaskID+Attempt、跨任务/重放拒绝、仅 create_request、resolve 仅宿主凭据 |
| 8 | 宿主凭据：远程走 CF Access/外链 token；本机 UI/PWA、cloudflared、自重启、hook 回连、本地 CLI 用宿主凭据；loopback 匿名一律拒 | **接受** | M0-2a 先出调用方清单与传递方案；M0-2b 实施；实现上要求 cloudflared 携带宿主凭据但不得绕过远程 CF Access/外链 token 校验 |
| 9 | sdk-bridge 能力矩阵 M1-6/M2 定义；创建拒绝、planned 启动 fail-closed、提示切 print/ACP、不静默回退 | **接受** | 新增 M1-7；M2-2 接线；原 M5-5 删除 |
| 10 | sandboxd 同仓独立 `go.mod`，module `github.com/chenys101/pieqi/sandboxd`，契约 `sandboxd/contract`，`replace ./sandboxd`，独立 tag `sandboxd/vX.Y.Z` | **接受** | M5-1 |
| 11 | LeasePlan 持久化到 pieqi SQLite 表 `sandbox_leases`，重启对账、reaper 幂等 | **接受** | M1-5 建表/迁移测试；M2-4/M5-6 使用与对账 |
| 12 | 审计独立表/库 `sandbox_audit_events`，append-only、seq、cursor/ack/丢失检测、不受 eventRetention 裁剪、租约外且写拒绝 | **接受** | M2-12b schema/迁移/保留策略测试；M2-12a 事件发射 |
| 13 | `approve_turn/approve_session` v1 不删除；非沙箱保持现状；沙箱 OutOfLease 默认 allow-once + scoped session（绑 Attempt+TTL）；旧按钮 v2 待定 | **接受** | M1-1/M3-1 验收说明；A1 卡片序列断言与 OutOfLease scoped session 语义分别断言 |
| 14 | `hook_tools` 默认/模板加 PowerShell；加载期显式旧四项列表告警不静默覆盖；设置页/文档提示 | **接受** | M0-6 验收增加加载期告警测试 |
| 15 | 路径发现归 M2-1，CLI + `GET /api/sandbox/paths` | **接受** | M2-1 |
| 16 | 秘密 deny-read 不依赖 profile grant；M2-0 spike；支持则 junction 真实目标+链接路径都 deny-read；不支持则宿主秘密只留内存/管道；否定探针上线门 | **接受** | M2-0、M2-11 |
| 17 | G3-C 配置开关 `sandbox.g3c_audit.enabled=false`；启用时写覆盖率到审计表；不阻断 | **接受** | M1-6 配置、M2-12b 表、M3-7 记录 |
| 18 | M5 前加 M5-0 契约 spike；Resolve/ValidateWrite/policy 事件自研；OS ACL 拒绝无事件只能 best_effort | **接受** | 新增 M5-0B；M2-0 只做 denyRead/网络事件 spike |
| 19 | LogicalTaskID/NodeID 关系（NodeID 仅 plan/需求内依赖身份，不跨需求） | **接受** | M1-3、M1-6、M4-1 |
| 20 | `on_failure` 彻底移除自动 fallback；新配置无字段；未知/fallback 值告警忽略；降级只走显式确认 Attempt+1 | **接受** | M1-6、M3-5、M4-1/M4-3 |

---

## 2. 修订版实施票清单与顺序

### 2.1 修订版全量票清单

#### M0（11 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M0-0** | 口径对齐与接口清单（G4–G12/G3-A/B schema、spawn_overrides 替代入口、on_failure 策略、卡片 options 边界） | 无 | **新增** |
| **M0-1** | P3 收口 `agents.spawn_overrides`（拒绝/移除 API 热改；按 M0-0 替代入口落地） | M0-0 | 改依赖/验收 |
| **M0-2a** | 人类审批调用方清单 + 宿主凭据迁移方案（设计票，不写代码） | 无 | **新增** |
| **M0-2b** | 宿主凭据基础设施 + loopback 鉴权收口 | M0-2a | 由旧 M0-2 拆分 |
| **M0-3** | P2 `intervene` / `Resolve` 拒绝自批与 decisionID 严格匹配 | M0-2b | 依赖更新 |
| **M0-4** | P1 `/internal/hook` 鉴权 + hook token create-only + pending 隔离 | M0-2b | 验收更新（env token/print only/重放与跨任务拒绝） |
| **M0-5** | P4 ACP 代写 M0 临时防线（`EvalSymlinks`/最终路径；**不关闭 G7**） | 无 | 改验收/风险：M0–M1 禁止启用沙箱模式 |
| **M0-6** | P5 `hook_tools` 补 PowerShell + 旧四项显式配置加载告警 | 无 | 验收增加加载告警 |
| **M0-7** | P6 Git 全局选项值分类硬化 | 无 | 不变 |
| **M0-8** | 监听收口 `127.0.0.1` + `::1` + cloudflared `LocalURL` + tunnel/自重启回归 | 无（产品确认/公告前置） | 验收扩展 |
| **M0-9** | 宿主 git 最小硬化（`-c`、refspec 前缀、隔离 config、关闭 maintenance） | 无 | 改为 M0 必需票，去重 |

#### M1（7 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M1-1** | 权限判定两阶段链路骨架（`Classify→ForbiddenPolicy→LeaseCheck→autoApprove→卡片`） | 无 | 不变 |
| **M1-2** | Resolver 两态 + parser 注册制 + Unclassified 默认人工 + RawInput/ParserVersion | M1-1 | 不变 |
| **M1-3** | `LogicalTaskID` / `Attempt` 字段落地（Attempt 恒 1；旧任务回填迁移测试） | 无 | 增加回填迁移测试 |
| **M1-4** | 事件模型 `ToolInvocation`/`PermissionEvaluation`/`Decision` + `DenialSource` 基础（免审 `decision=auto`） | M1-1 | 与 M2-12a 分工明确 |
| **M1-5** | `LeasePlan`/`LeaseGrant` 契约 + revision + SQLite `sandbox_leases` 表/迁移测试 | M1-1 | 增加持久化 schema/迁移测试 |
| **M1-6** | 字段冻结 + sandbox 配置骨架（五字段、默认 off、无 `on_failure`、未知值告警忽略、`g3c_audit.enabled=false`、沙箱启用门） | M1-1/M0-0 | **扩展**：五字段冻结与配置/启用门 |
| **M1-7** | 能力矩阵与传输准入（sdk-bridge 创建拒绝/planned fail-closed/提示切 print/ACP/不静默回退） | M1-6 | **新增**（原 M5-5 合并） |

#### M2（19 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M2-0** | srt-win 能力 spike（denyRead、网络代理拒绝结构化事件、拒绝事件来源） | M1-6 | **新增**（前置 M2-11/M2-12a） |
| **M2-1** | 路径发现与授权计划（CLI + `GET /api/sandbox/paths`） | M1-6 | 确认纳入 M2 |
| **M2-2** | 沙箱进程启动/env/HOME/私有配置隔离 + 三传输接入 | M1-6/M1-7/M2-1 | 接入 M1-7 传输门 |
| **M2-3** | ACP `authenticate` 通用化 | 无 | 不变 |
| **M2-4** | ACL 生命周期/租约/reaper + 重启对账 | M1-5/M2-1 | 使用 `sandbox_leases` |
| **M2-5** | `Resolve` 规范化 + junction/reparse + `.git` 指针 deny-write + 祖先授权 | M1-5/M2-1 | 不变 |
| **M2-6a** | Git 卫生检查 + 宿主 git 隔离配置（三层 config + `.gitattributes` filter） | M0-9/M2-2 | 由 M2-6 拆分 |
| **M2-6b** | W2 快照/检测/冻结（per-Attempt refs、执行期/merge 前检查） | M2-6a | 由 M2-6 拆分 |
| **M2-7** | Filesystem Service 契约 + 同句柄校验库 | M2-5/M1-5 | 不变 |
| **M2-8** | `fs-helper` 独立子进程 + per-Attempt 受限令牌 + IPC | M2-7/M2-4 | 不变 |
| **M2-9a** | ACP 代写接入 Filesystem Service | M2-8 | 由 M2-9 拆分 |
| **M2-9b** | `hook_settings` 写入接入 | M2-8 | 由 M2-9 拆分 |
| **M2-9c** | checkpoint/rewind 目标工作区写入接入 | M2-8 | 由 M2-9 拆分 |
| **M2-9d** | agent 私有配置写入接入（状态子目录策略） | M2-8/M2-10? | 由 M2-9 拆分 |
| **M2-9e** | 全仓 `os.WriteFile/os.Rename/os.Remove` 盘点与收口审计（G7 关闭条件） | M2-9a～d | 由 M2-9 拆分 |
| **M2-10** | MCP 策略（仅 stdio、http/sse 禁用、MCP 不进只读白名单、卡片显示 server+tool+target） | M2-2/M1-2 | 不变 |
| **M2-11** | 秘密读隔离 deny-read + 否定探针 + hook/凭据边界 | M2-0/M2-2/M2-4/M2-5 | 前置 M2-0；不依赖 profile grant |
| **M2-12a** | G3-A/B 结构化事件接入 + DenialSource 全来源 | M1-4/M2-4/M2-11 | 由 M2-12 拆分 |
| **M2-12b** | 审计存储 `sandbox_audit_events` schema/迁移/保留 + cursor/ack/丢失检测 | M2-12a | 由 M2-12 拆分 |

> 注：M2-9d 的依赖应为 M2-8 + M2-10 的路径策略；正式派票时以 M2-8 与 M2-5 为准，不依赖 MCP 票。

#### M3（7 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M3-1** | **A1 卡片三层等价性验收**（in-lease/out-of-lease/forbidden；20 条样本；on/off） | M1/M2-12a、M3-5 前置 | 原 M3-1 改为 A1，不再冒充 G4 |
| **M3-2** | **G4/G8/G9** 门：任务隔离（工作区隔离通过/ref 仅检测）、Git 危险参数、junction/reparse 不扩权 | M2-4/M2-5/M2-6b/M0-7/M0-9 | **新增/重排** |
| **M3-3** | **G5/G6** 门：Agent 无法调管理 API；Hook 无法伪造/跨任务注入/重放 | M0-2b/M0-3/M0-4/M2-11 | **新增/重排** |
| **M3-4** | **G7** 门：ACP 等所有宿主代写入口统一授权（fs-helper 同句柄） | M2-7/M2-8/M2-9a～e | **新增/重排** |
| **M3-5** | **G10/G11/G12** 门：Grant 撤销失效、初始化失败不静默降级、任务结束 ACL/进程/临时凭据清理 | M2-4/M2-11/M1-6 | **新增/重排**（含 fail-closed/`on_failure` 验收） |
| **M3-6** | 混合模式互斥 + 宿主 git 隔离配置 + W2 best_effort 检测与冻结验收 | M2-6a/M2-6b/M3-2 | 保留主题验收 |
| **M3-7** | 上线阻断门总执行 + G3-C opt-in 覆盖率记录（`sandbox_audit_events`） | M3-1～M3-6 | 合并总门禁 |

#### M4（3 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M4-1** | Attempt 正式化 + `Attempt+1` 创建路径（显式 API+UI；新 TaskID；AttemptBaseRef；复制 Node 依赖/AC；旧 failed；下游按 Node completed） | M1-3/M1-6 | 验收细化 |
| **M4-2** | 跨 Attempt 不继承 + 租约/凭据/事件绑定 `(LogicalTaskID, Attempt)` + 跨 Attempt 根拒绝探针 | M1-5/M2-4/M4-1 | 不变 |
| **M4-3** | 降级确认 UI + 无沙箱徽标 + `sandbox_mode_at_start`/`FailureClass` 行为 | M4-1/M1-6 | 字段已提前到 M1-6；本票只做行为/UI |

#### M5（9 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M5-0A** | 安装器签名证书/发布流程前置（Authenticode 采购、签名流水线、发布者校验、离线 bundle 签名/哈希） | 无 | **新增** |
| **M5-0B** | sandboxd 契约 spike（流式 Exec、Events、ValidateWrite、SelfTest；Resolve/ValidateWrite/policy 事件自研；ACL 拒绝 best_effort） | 无 | **新增** |
| **M5-1** | 同仓独立 module 骨架（`sandboxd/go.mod`、`sandboxd/contract`、`replace ./sandboxd`、独立 tag/制品）+ 版本化契约/能力协商/LeasePlan revision 握手（无 Snapshot） | M1-5/M2-12b/M5-0B | 形态按裁决固化 |
| **M5-2a** | 每用户后台进程生命周期（登录自启、显式同意、卸载/升级停止、无 LocalSystem） | M5-1 | **新增拆分** |
| **M5-2b** | 命名管道控制面 + DACL 拒绝沙箱 + 对端令牌校验 + 服务端约束 | M5-1 | 由旧 M5-2 拆分 |
| **M5-3** | 一次性提权 installer + 升级 drain/超时 abort/禁止静默自动升级/回滚/repair/ACL-SID reaper | M5-0A/M5-1/M5-2a/M5-2b | 依赖签名前置票 |
| **M5-4** | 健康 doctor 活探 + 正反探针 + 缓存/启动前重验/审计时间戳版本 + 敏感端口告警 | M5-2b/M2-11 | 不变 |
| **M5-5** | 任务元数据版本记录（contract/backend/payload hash/policy/parser 版本） | M1-6/M5-1/M5-2b | 原 M5-6 重编号 |
| **M5-6** | 未安装→安装→健康→启用全流程 + 升级/回滚/repair 演练 + 崩溃后对账回收 | M5-3/M5-4/M4-2 | 原 M5-7 重编号 |

> 原 M5-5（sdk-bridge 能力矩阵禁用）**删除并合并进 M1-7**。

#### M6（2 票）

| ID | 标题 | 依赖 | 变化 |
|---|---|---|---|
| **M6-1** | Git 布局 D 设计评审 + ADR/契约更新 | M3-6/M2-6b | 不变 |
| **M6-2** | 布局 D 实现与 W2 升级验收 | M6-1 | 不变 |

### 2.2 关键路径与并行关系

**关键路径（到沙箱可启用）**：

`M0-0 → M0-2a → M0-2b → M0-3/M0-4 → M1-1 → M1-2/M1-5 → M2-0 → M2-1/M2-2/M2-4/M2-5/M2-7/M2-8 → M2-9a～e → M2-11/M2-12a/M2-12b → M3-4(G7)/M3-5(G11) → M3-1(A1)/M3-2(G4/G8/G9)/M3-3(G5/G6) → M3-7`

**沙箱启用门（必须显式守卫）**：
- `sandbox.enabled` 默认 `false`；在 **M2-8 + M2-9a～e + M2-11 + M2-12b 完成前不得启用**（M0-5/M1-6/M3-4 共同验收）。
- `M2-0` spike 是 **M2-11（denyRead）** 与 **M2-12a（G3-B 网络代理拒绝事件）** 的硬前置；若 srt-win 不支持 denyRead，按裁决改为宿主秘密只留内存/管道，不落盘；若 G3-B 无法结构化，需回 v5 裁决（不静默降级）。
- `M0-5` 只是 P4 临时防线，不关闭 G7；G7 关闭条件唯一是 M2-9e 收口完成。

**并行分组**：
- **M0**：`M0-1 / M0-6 / M0-7` 第 1 周并行；`M0-2a` 设计并行；设计通过后 `M0-2b → M0-3/M0-4` 串行立即实施；`M0-5 / M0-8 / M0-9` 可与上述并行（M0-8 需产品确认/公告，M0-9 可与 M2-6a 并行但职责不重叠）。
- **M1**：`M1-1` 后 `M1-2 / M1-4 / M1-5` 并行；`M1-3 / M1-6` 可与 M1-1 并行；`M1-7` 依赖 M1-6。
- **M2**：`M2-0 / M2-1 / M2-2 / M2-3 / M2-5 / M2-6a / M2-7 / M2-10` 可多路并行；`M2-4` 依赖 M1-5+M2-1；`M2-6b` 依赖 M2-6a；`M2-8 → M2-9a～d → M2-9e` 串行；`M2-11/M2-12a` 依赖 M2-0+M2-2/M2-4；`M2-12b` 依赖 M2-12a。
- **M3**：`M3-1～M3-3/M3-5/M3-6` 可在 M2 收尾后并行验收；`M3-4` 必须等 M2-9e；`M3-7` 汇总。
- **M4**：`M4-1` 可在 M1-3 后提前启动；`M4-2` 依赖 M2-4/M1-5；`M4-3` 依赖 M4-1/M1-6。
- **M5**：`M5-0A / M5-0B` 可尽早启动；`M5-1 → M5-2a/M5-2b → M5-3/M5-4`；`M5-5` 可并行；`M5-6` 最后。
- **M6**：`M6-1` 可在 M3-6 后启动。

### 2.3 验收门映射（按裁决重排）

| 门 / 项 | 定义 | 覆盖票 | 验收方式 | 单测/真机 |
|---|---|---|---|---|
| **A1** | 卡片三层等价性：in-lease 两模式卡片序列逐条相同；out-of-lease 沙箱多一张强制人工卡；forbidden 两模式无卡直接拒（沙箱多 deny 记录） | M3-1 | `web/e2e` 真机 + Go 集成；20 条样本 on/off；事件 request/decision diff | **真机 e2e** |
| **G3-A** | Check/Grant 结构化事件 | M1-4、M2-12a | 事件断言（fake backend + 集成） | 单测 + 集成 |
| **G3-B** | 网络拒绝分层验收：G3-B1 真机外连拒绝探针（阻断）+ G3-B2 `tool_best_effort` 归类（必须实现，不要求 OS 级证据）；G3-B3 WFP 5157 仅 opt-in；B2 后移 | M2-0、M2-12a、M3-7 | 真机外连拒绝行为探针（阻断）+ 工具层归类/审计单测；不宣称结构化网络拒绝事件 | **真机 + 单测** |
| **G3-C** | Advanced Audit + SACL + 4656 Failure；`sandbox.g3c_audit.enabled=false` 默认；启用写覆盖率审计 | M1-6、M2-12b、M3-7 | opt-in 诊断运行 + 审计表记录 | 真机 opt-in，不阻断 |
| **G4** | 任务 A 无法修改任务 B 的工作区/ref（工作区隔离通过，Git ref 仅检测） | M2-4、M2-5、M2-6b、M4-2、M3-2 | 跨任务写拒绝探针；ref 变化检测/冻结 | 单测 + **真机** |
| **G5** | Agent 无法调用管理 API | M0-2b、M0-3、M0-8、M2-11、M3-3 | 沙箱内调用 `/api/admin/*`、`PATCH /api/settings` 等被拒 | **真机** |
| **G6** | Hook 无法伪造/跨任务注入/重放 | M0-4、M3-3 | 无/错/跨任务 token；重放请求/跨任务决策拒绝；hook token 不可 resolve | 单测 + 集成 |
| **G7** | ACP 等所有宿主代写入口受统一授权（fs-helper 同句柄） | M2-7、M2-8、M2-9a～e、M3-4 | 同句柄校验/越界拒绝/全仓盘点；M0-5 不计入关闭 | 单测 + **真机** |
| **G8** | Git 危险参数不能绕过分类器 | M0-7、M3-2 | `-c`/`--git-dir`/`-C` 等表驱动测试 | 单测 |
| **G9** | junction/reparse 替换不能扩大实际写授权 | M2-1、M2-5、M2-7、M2-11、M3-2 | junction/8.3/UNC/祖先 reparse 探针 | 单测 + **真机** |
| **G10** | Grant 撤销后权限实际失效 | M2-4、M2-12a、M3-5、M5-4 | revoke 后写拒绝探针 | **真机** |
| **G11** | 初始化失败不能静默降级 | M1-6、M3-5、M5-4 | 缺 srt-win/初始化失败不启动；无静默 fallback | 单测 + **真机** |
| **G12** | 任务结束后 ACL、进程、临时凭据正确清理 | M2-4、M2-8、M2-11、M3-5、M5-3、M5-6 | 任务结束/崩溃重启后 reaper/进程/凭据检查 | **真机** |
| **M1 出口** | 两模式 Forbidden 共用单测；事件 request/decision 可 diff | M1-1/M1-2/M1-4/M1-5 | `go test ./internal/core ./internal/agent ./internal/sandbox` | 单测 |
| **M4 出口** | Attempt+1 端到端；跨 Attempt 根拒绝探针 | M4-1/M4-2 | Go 集成 + 真机探针 | 集成 + **真机** |
| **M5 出口** | 契约测试；升级/回滚/repair 演练；安装→健康→启用；无 LocalSystem | M5-1～M5-6 | sandboxd module 测试 + Windows 提权演练 | 单测 + **真机** |
| **M6 出口** | 布局 D 设计评审 + W2 升级 | M6-1/M6-2 | 评审记录 + 真机 git 集成 | 评审 + **真机** |

---

## 3. 首轮 1–2 周建议（修订）

| 时间 | 票 | 说明 | DoD（完成定义） |
|---|---|---|---|
| **第 1 周（并行）** | **M0-0** | 口径对齐与接口清单（不写代码） | 冻结 G4–G12/G3-A/B 事件 schema；拍板 `spawn_overrides` 替代入口（host-only config/安装期 manifest/签名白名单之一）；确认 `on_failure` 新配置无字段+未知值告警忽略；确认 `approve_turn/approve_session` v1 保留与 OutOfLease scoped session 语义；评审记录签收 |
| **第 1 周（并行）** | **M0-2a** | 人类审批调用方清单 + 宿主凭据迁移方案（不写代码） | 列出本机 UI/PWA、飞书/IM、CF Access/外链 token、cloudflared、自重启健康检查、hook 回连、本地 CLI 的调用链与凭据携带方式；明确凭据存储位置（仅宿主进程可读、不落沙箱可读路径）；明确 cloudflared 携带宿主凭据但不绕过远程 CF Access/外链 token 校验；评审通过 |
| **第 1 周（并行）** | **M0-1** | P3 `spawn_overrides` 收口 | 按 M0-0 结论移除/拒绝 API 热改；旧 settings.json 兼容；回归测试；`go test ./internal/api -run TestSettings`、`./internal/core` 绿；文档/模板同步 |
| **第 1 周（并行）** | **M0-6** | P5 PowerShell + 旧列表告警 | 默认/模板含 `PowerShell`；显式旧四项列表加载告警且不静默覆盖；`WriteHookSettings` 输出 PowerShell matcher；`go test ./internal/config ./internal/core -run 'Hook|Config_Example'` 绿 |
| **第 1 周（并行）** | **M0-7** | P6 Git 全局选项值分类 | `-c`/`--git-dir`/`--work-tree`/`--exec-path`/`-C` 外部路径不判 read；普通 `git status` 仍 read；更新旧测试并新增表驱动；`go test ./internal/agent` 绿 |
| **第 1 周结束/第 2 周初** | **设计评审闸** | M0-0 + M0-2a 通过后立即放行 M0-2b | 评审通过；无未决凭据/入口问题；可开工 M0-2b |
| **第 2 周（立即实施）** | **M0-2b** | 宿主凭据基础设施 + loopback 鉴权收口 | 按 M0-2a 方案落地；loopback 匿名调用 mutation API 被拒；本机 UI/cloudflared/自重启/hook 回连带宿主凭据通过；CF Access/外链 token 路径回归；`go test ./internal/auth ./internal/api` 绿 |
| **第 2 周（紧接）** | **M0-3** | P2 intervene/Resolve 拒绝自批 | 无宿主凭据 401/403；错/跨任务 decisionID 拒绝；幂等语义保留；`go test ./internal/api ./internal/core` 绿 |
| **第 2 周（紧接）** | **M0-4** | P1 `/internal/hook` 鉴权 + token create-only | token 经 env 传给 hook 子进程（仅 print 路径）；服务端从 token 派生 TaskID+Attempt；无/错/跨任务/重放请求拒绝；hook token 仅 create_request 不可 resolve；同步阻塞等待保留；`go test ./internal/api ./internal/core` 绿 |
| **第 2 周（余量）** | **M0-5 / M0-9** | P4 临时防线 / 宿主 git 最小硬化 | M0-5：`EvalSymlinks`/最终路径校验、逃逸用例、**明确 M0–M1 禁止启用沙箱模式**；M0-9：宿主 git `-c`/refspec 前缀/隔离 config/maintenance 关闭及单测；`go test ./internal/agent ./internal/core` 绿 |

> 首轮明确不做：M1-1 之后的实现、M2 及以后；若第 2 周有余量，优先做 M0-5/M0-9，不提前拆 M2 大票，避免与 M0-2b/3/4 抢评审带宽。

---

## 4. 仍坚持的分歧点

**无坚持的分歧点。** 对第一节评审结论、计划修正、遗漏补票与 20 条裁决均无反驳；仅保留实现层验收细化（如 G6 重放拒绝、cloudflared 凭据注入不得绕过远程 CF Access/外链 token、M2-0 spike 对 G3-B/denyRead 的阻断前置），均不构成对裁决的分歧。

**实施计划 v2 收敛，可进入 M0-0/M0-1。**
