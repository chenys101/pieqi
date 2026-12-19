# 沙箱 v5 M0-0 口径对齐与接口清单

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 状态：**M0 冻结口径**（2026-12-15）
- 基线：`6488822`（`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-v5-impl-plan.md`）
- 配套：`docs/notes/sandbox-host-credential-design.md`（M0-2a 宿主凭据设计与调用方迁移方案）
- 说明：本文件把 M0-0 需要拍板/冻结的口径固定下来；后续实现票（M0-1、M0-2b、M0-3、M0-4、M1、M2、M3）以本文与 v5 冻结清单为准。冲突时以 v5 冻结清单与本文件为准。
- **2026-12-16 修订（见 §14，与前文冲突处以 §14 为准）**：G3-B 按 B1 定稿（G3-B1 真机外连拒绝探针 + G3-B2 `tool_best_effort` 归类；B2 后移）；G13 已按负探针实测关闭（`g13_sandbox_can_manage_srt: false`）；deny-read 定为纵深必需项（非任务级秘密隔离）。依据：`docs/notes/sandbox-m2-0-spike-result.md`、`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-landing.md`、ADR-0026 修订 v4。

## 1. 冻结结论速览

| 项 | 冻结结论 |
|---|---|
| 验收门 | G4–G12 按 v5 冻结定义执行；**A1 卡片三层等价性单列**，不冒充 G4 |
| G3-A/G3-B | 结构化事件 schema 见 §3；G3-B 先做 M2-0 spike（历史口径）。**2026-12-16 修订见 §14：G3-B 按 B1 降级为 G3-B1 真机外连拒绝探针 + G3-B2 `tool_best_effort` 归类，B2 后移；不再宣称结构化网络拒绝事件** |
| G3-C | 配置开关 `sandbox.g3c_audit.enabled=false` 默认关闭，仅 opt-in 诊断、不阻断、覆盖率不作保证 |
| `spawn_overrides` 替代入口 | 目标入口 **host-only `config.yaml`**（尚未接线）；**本批后无 spawn 命令配置入口**；API 永不写入；旧 `settings.json` 仅加载兼容但已忽略（启动期也不生效，加载期告警） |
| `on_failure: fallback` | 新配置**不提供**该字段；未知/`fallback` 值加载期告警并忽略；禁止静默降级 |
| `approve_turn` / `approve_session` | v1 保留；非沙箱保持现状；沙箱 OutOfLease 默认 allow-once + scoped session（绑 Attempt + TTL） |
| hook token | **create-only**：只 `create_request`，永不 resolve/decide；env 传参；保留同步阻塞等待；仅 print 路径，ACP 不走 hook |
| 宿主凭据 | loopback 不作认证边界；本机 UI/PWA、飞书/IM、CF Access/外链 token、cloudflared、自重启健康检查、hook 回连、本地 CLI 分别认证；loopback 匿名一律拒 |
| 持久化 | `sandbox_leases`、`sandbox_audit_events`、旧任务 `LogicalTaskID=TaskID` 回填 |

## 2. 验收门 G4–G12（v5 冻结判据）

> 总原则：沙箱是 backend，不承诺抵御蓄意主机逃逸；承诺 = 写限制 + 进程内工具面限制 + 秘密读隔离（仅宿主秘密与文件型私有配置）。非沙箱模式不宣称抵御同用户 agent 直接调用，只保证未鉴权 API 拒绝 + 中介路径策略一致。

### G4 任务 A 无法修改任务 B 的工作区/ref

- **工作区隔离**：通过 OS 级写限制（capability SID / 受限令牌）保证任务 A 不能写任务 B 的 worktree 或任务根；跨任务写探针必须被拒。
- **Git ref 隔离（v1 布局 C）**：`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`。每 Attempt 记录 refs 快照；执行期检查 + merge 前检查；非本任务 ref 变化即冻结。不得把「同仓仅一个沙箱任务 Git 写阶段」的串行当成 W2 证明；v2 目标布局 D。
- **混合模式**：仓库进入沙箱模式期间禁止非沙箱任务；卫生检查覆盖 system/global/local 三层 config 与 `.gitattributes` filter 引用。
- **验收**：跨任务写拒绝探针（真机）+ ref 变化检测/冻结（单测 + 真机）。

### G5 Agent 无法调用管理 API

- loopback 不是认证边界；控制面/管理 API 全部鉴权。
- 沙箱内 agent 调用 `/api/admin/*`、`PATCH /api/settings`、`/internal/hook` 等必须被拒（无宿主凭据、无 hook token 或角色不匹配）。
- 宿主凭据永不进沙箱可读路径/环境变量；沙箱内读凭据路径必须失败（doctor 否定探针）。
- **验收**：沙箱内调用管理 API 被拒（真机）；G5/G6 在 M0 出口做预检。

### G6 Hook 无法伪造/跨任务注入/重放

- hook token 冻结为 **create-only**：只允许 `create_request`，永不 resolve/decide。
- 服务端只从 token 绑定 `TaskID+Attempt`，不信任请求体自报的 task_id；无/错/跨任务 token 拒绝。
- 重放请求拒绝（一次性 nonce/请求 ID + 状态绑定）；跨任务决策拒绝；hook token 不可 resolve。
- resolve 只认宿主凭据；ACP 不走 hook（权限走 ACP `session/request_permission`）；hook 只覆盖 print 路径。
- **验收**：单测 + 集成；G5/G6 预检通过。

### G7 所有宿主代写入口受统一授权

- 覆盖 ACP `fs/write_text_file` 等代写、`hook_settings` 写入、checkpoint/rewind 目标工作区写入、agent 私有配置写入，以及全仓 `os.WriteFile/os.Rename/os.Remove` 盘点收口。
- 所有宿主写入口统一走 Filesystem Service → 同一 LeasePlan → 校验并写入；**同一句柄**校验并写入（取最终路径/卷 ID/文件 ID，不跟随 reparse）；独立 `fs-helper` 子进程以 per-Attempt 受限令牌执行。
- M0-5 只是 M0 临时防线（`EvalSymlinks`/最终路径），**不关闭 G7**；G7 关闭条件唯一是 M2-9e 收口完成。
- **验收**：同句柄校验/越界拒绝/全仓盘点（单测 + 真机）。

### G8 Git 危险参数不能绕过分类器

- `-c` / `--git-dir` / `--work-tree` / `-C` / `--exec-path` 的值不再跳过；规则：值无法可靠静态白名单，**直接判至少 `execute`（L2 人工）**，绝不判 `read`/`edit`；已判 `delete` 的保持 `delete`。
- 普通 `git status` 仍 `read`；`--no-pager` 等无值选项不改变档位。
- **验收**：表驱动单测（M0-7 已落，M3-2 复验）。

### G9 junction/reparse 替换不能扩大实际写授权

- `Resolve`：不存在路径按「最近存在祖先 realpath + 规范化后缀」；拒绝 `..` 逃逸、8.3 短名、UNC/设备路径、未授权祖先 reparse point；包含关系基于解析后真实目标。
- `Grant/LeasePlan` 与 Forbidden 集或他任务活跃租约相交 ⇒ **直接拒绝**（含 junction 真实目标）；不做自动 deny ACE（留 v2）。
- 写授权按真实目标 + 链接路径双校验（doctor/探针覆盖）。
- **验收**：junction/8.3/UNC/祖先 reparse 探针（单测 + 真机）。

### G10 Grant 撤销后权限实际失效

- `Grant/Revoke` 同步返回 `applied revision`；仅 `applied == current` 放行；apply 失败 fail-closed。
- 撤销后写拒绝探针必须被拒；pieqi 重启/崩溃后与 sandboxd 对账，按 `Attempt/TaskID` 前缀幂等回收孤儿 ACL/SID。
- **验收**：revoke 后写拒绝探针（真机）；对账/reaper 单测 + 真机。

### G11 初始化失败不能静默降级

- fail-closed：缺 srt-win、能力不兼容、初始化/握手失败 ⇒ 不启动任务，不自动回退非沙箱。
- 禁止自动 `on_failure: fallback`；降级只能用户显式确认后走 `Attempt+1`，展示无沙箱徽标。
- sdk-bridge 在沙箱模式拒绝 `sandbox_unsupported_transport`，不静默回退/自动换传输；planned 任务启动时同样 fail-closed。
- **验收**：缺 srt-win/初始化失败不启动；无静默 fallback（单测 + 真机）。

### G12 任务结束后 ACL、进程、临时凭据正确清理

- 任务结束/取消/失败/崩溃重启后：ACL/SID reaper、进程树 Kill、per-Attempt 临时凭据失效/清理。
- reaper 幂等，按 `Attempt/TaskID` 前缀回收；不误删他任务/其他 Attempt。
- **验收**：任务结束/崩溃重启后 reaper/进程/凭据检查（真机）。

### A1（单列）卡片三层等价性

- 定义：同一组 20 条样本 sandbox on/off 各跑一次：
  1. **in-lease**：两模式卡片序列逐条相同；
  2. **out-of-lease**：沙箱多一张强制人工卡（允许 = 扩租约，拒绝 = 同今天）；
  3. **forbidden**：两模式无卡直接拒；沙箱多一条 deny 记录。
- 事件流 request/decision 可逐条 diff；免审标 `decision=auto`。
- **验收**：`web/e2e` 真机 + Go 集成；A1 与 G4 分开断言。

## 3. G3 事件 schema 草案与开关

### 3.1 通用约定

- 所有事件带单调序号 `seq`（append-only）、`event_id`、`ts`（RFC3339Nano）、`logical_task_id`、`task_id`、`attempt`、`principal`。
- `DenialSource` 枚举：`policy` / `network_proxy` / `windows_audit` / `tool_best_effort`。`tool_best_effort` 永不升级为权威 OS 事件，也永不伪装为 `windows_wfp_audit` / `network_proxy` 等 OS 原生事件来源。
- 事件类型至少包含 `tool_invocation`、`permission_evaluation`、`permission_decision`、`check`、`grant`、`revoke`、`network_deny`。

### 3.2 G3-A：Check/Grant 结构化事件（阻断）

```json
{
  "seq": 42,
  "event_id": "01J...",
  "ts": "2026-12-15T10:00:00.123456789+08:00",
  "event_type": "check",
  "source": "policy",
  "logical_task_id": "lt-...",
  "task_id": "task-...",
  "attempt": 1,
  "principal": "attempt:task-...:1",
  "resource": {"kind": "path", "value": "D:/work/other"},
  "operation": "write",
  "verdict": "deny",
  "reason_code": "forbidden_resource",
  "lease_id": "",
  "policy_version": "v5",
  "parser_version": "1",
  "applied_revision": 0,
  "backend": "srt-win",
  "contract_version": "1"
}
```

- `check` 记录每次 `Check/Resolve/ValidateWrite` 判定；`grant` 记录 LeaseGrant 申请与 `applied_revision`；`revoke` 记录撤销结果（含失败 fail-closed）。
- 必须包含 `verdict`（allow/deny/out_of_lease）、`reason_code`、`lease_id`（如适用）、`policy_version`、`applied_revision`。

### 3.3 G3-B：网络代理拒绝事件（阻断；2026-12-16 已被 §14 降级取代）

> 2026-12-16 修订：下面的 `network_proxy` 结构化阻断 schema 不再作为 srt-win 当前能力要求；按 §14，G3-B1 为真机外连拒绝探针（阻断），G3-B2 为 `tool_best_effort` 归类（必须实现，不要求 OS 级证据），G3-B3 WFP 5157 仅 opt-in。

```json
{
  "seq": 43,
  "event_id": "01J...",
  "ts": "2026-12-15T10:00:01+08:00",
  "event_type": "network_deny",
  "source": "network_proxy",
  "logical_task_id": "lt-...",
  "task_id": "task-...",
  "attempt": 1,
  "principal": "attempt:task-...:1",
  "resource": {"kind": "network", "host": "example.com", "port": 443, "protocol": "https"},
  "operation": "connect",
  "verdict": "deny",
  "reason_code": "network_not_allowed",
  "matched_rule": "default-deny",
  "backend": "srt-win",
  "contract_version": "1"
}
```

- M2-0 spike 实测 `g3b_structured_event: false`；2026-12-16 按 B1 裁决降级（见 §14），不再要求 srt-win 提供结构化网络拒绝事件。

### 3.4 G3-C：Advanced Audit + SACL + 4656 Failure

- 配置开关：`sandbox.g3c_audit.enabled=false`（默认关闭）。
- 仅 opt-in 诊断：启用时不阻断、不宣称覆盖率；启用时把覆盖率记录写入 `sandbox_audit_events`。
- M3-7 总门禁记录其覆盖率；不得作为 G3-A/G3-B 的替代。

## 4. `spawn_overrides` 替代入口

候选：host-only `config.yaml` / 安装期 manifest / 签名白名单。**拍板：host-only `config.yaml`**。

理由：
1. `spawn_overrides` 是机器相关路径/参数（如本机 node/qoder 安装位置），本来就不属于跨机器代码事实；host-only `config.yaml` 是宿主配置文件，改动需宿主操作 + 重启，天然满足「不接受 agent/API 热改」。
2. 安装期 manifest 依赖 M5 安装器与签名流水线；签名白名单还需 M5-0A 证书采购/发布流程，M0 阶段不可用且会阻塞 P0 修复。
3. host-only 配置最小改动即可关闭「一条 PATCH 换任意 exe」的能力边界，且不引入新信任根。

约束：
- 该配置只在宿主启动期读取；**不通过 `PATCH /api/settings`、不通过 `settings.json` 运行期热应用**。
- 文件位于宿主私有位置/显式 deny-read/write 集合；不得位于任何沙箱租约可读/可写路径；不得进沙箱 env。
- 变更后重启生效并记审计（版本/哈希入任务元数据）。
- M0-1 已落地：API 拒绝写入（403，大小写不敏感扫描 `agents` / `spawn_overrides`）、`SettingsStore.Patch` 拒绝非空写入且空 map/省略字段不清空旧兼容数据、旧 `settings.json` 仅加载兼容（**启动投影与 OnChange 投影都不携带 `spawn_overrides`**，加载期告警说明已忽略）。
- **本批后无 spawn 命令配置入口**：host-only `config.yaml` 字段（如 `pieqi.agents_spawn_overrides`）尚未接线；后续接入时须在本文件写明读取点（启动期）与对应测试，并继续禁止 API/热应用写入。

## 5. `on_failure: fallback`

- 新配置**不提供** `on_failure` 字段；当前无 sandbox 配置段、无旧配置需要迁移。
- 若加载到未知值（含 `fallback`）：加载期告警（Deprecations）并**忽略**，不得静默启用 fallback。
- 失败语义 fail-closed；降级只能用户显式确认后走 `Attempt+1`（展示无沙箱徽标）；M1-6/M3-5/G11 按此验收。

## 6. `approve_turn` / `approve_session` v1

- v1 **保留** `approve_turn` / `approve_session`，不删除。
- 非沙箱模式保持现状（语义不变）。
- 沙箱 OutOfLease：默认 allow-once；`approve_session` = scoped session（绑 `Attempt` + TTL，不跨 Attempt 继承；任务结束/Attempt 变化即失效）。
- Forbidden 类永不提供 approve；A1 卡片序列断言与 OutOfLease scoped session 语义分别断言。
- 旧按钮 v2 再定；v1 不改按钮契约。

## 7. hook token create-only 协议

- **生成与传递**：宿主为每个 print 路径 Attempt/会话生成 hook token，通过环境变量（如 `PIEQI_HOOK_TOKEN`）传给 hook 子进程；仅 print 路径。不得走命令行参数、配置文件、沙箱可读文件；ACP 不走 hook（ACP 权限走 `session/request_permission`）。
- **权限**：token 仅允许 `create_request`（向 `/internal/hook` 创建待决策），**永不**允许 resolve/decide；resolve 只认宿主凭据。
- **身份绑定**：服务端仅从 token 绑定 `TaskID+Attempt`，不信任请求体自报 task_id；无/错/跨任务 token 拒绝；请求体 task_id 与 token 不一致拒绝。
- **重放**：请求带一次性 nonce/请求 ID；重复提交/重放拒绝；token 与 Attempt 绑定，Attempt 结束/超时失效。
- **等待语义**：保留同步阻塞等待（human approval 可能长时间挂起）；超时 deny；`waiting_input` 的 approval/choice 区分不变。
- M0-4 实现并验收；G6 单测 + 集成。

## 8. 宿主凭据调用方清单（摘要）

详细设计与迁移方案见 `docs/notes/sandbox-host-credential-design.md`（M0-2a）。冻结要点：

| 调用方 | 认证方式 | 凭据位置 |
|---|---|---|
| 本机 UI/PWA | 宿主启动器发放一次性 bootstrap → 换 HttpOnly 会话 cookie（绑定宿主凭据角色）；API 不再因回环放行 | 宿主私有凭据存储；会话 cookie 在浏览器；主凭据仅宿主可读 |
| 飞书/IM | 飞书渠道签名/校验 token/加密 key + 管理员绑定匹配；命令在宿主进程内直接执行或经宿主凭据调用 | 宿主私有配置/凭据文件；不落沙箱可读路径 |
| CF Access / 外链 token | 远程请求必须过源站验签的 CF Access JWT 或外链 `?token=`（`token_fallback` 可关）；不得被隧道凭据替代 | Access 配置宿主私有；外链 token 仅内存 TTL |
| cloudflared | 启动时经 env 拿宿主派生的 tunnel 角色凭据；源站校验它，但远程请求仍必须过 CF Access/外链 token | 派生凭据仅内存/env；不落盘、不进沙箱 |
| 自重启健康检查 | 宿主进程用内存派生的 health 角色凭据调用 `/ready`；不再匿名回环 | 仅宿主内存 |
| hook 回连 | 每 Attempt create-only hook token（env 传给 hook 子进程） | 宿主内存 + 子进程 env；仅 print 路径 |
| 本地 CLI | 读取宿主私有凭据存储中的 admin 角色凭据，经 Authorization 头调用；无匿名回环 | 宿主私有存储（OS 用户 ACL/DPAPI），沙箱读必须失败 |

- **路径角色口径（与 M0-2b/M0-3 实现一致）**：
  - `/api/admin/*`、`/api/auth/bind`、`/api/auth/unbind`、`/api/larkreg/*`、`/api/bots` 写接口等管理/绑定类：**仅 `host:admin`（或本机 admin 会话 cookie）**；
  - `PATCH /api/settings`（`spawn_overrides` 已禁）、`POST /api/tasks/:id/intervene` 及其他业务 `/api/*`：允许 `host:admin`/本机 admin 会话 **或已认证人类远程**（CF Access JWT / 外链 `?token=`）；loopback 匿名、`host:health`、`host:tunnel`、hook token 一律拒；Agent 无任何人类凭据不能调用；
  - `/ready` 仅 `host:health`；`/internal/hook` 仅 create-only `hook:<attempt>` token；`GET /api/*` 状态端点同样要求上述凭据。
- **loopback 匿名一律拒**：控制面 API 全部鉴权，`IsInternalRequest` 不再作为鉴权旁路；LAN 直连保留策略见 §11（默认全接口但匿名仍拒，必须携带外链 token / CF Access；`pieqi.server.listen_addr=127.0.0.1` 可显式收口到回环）。
- **凭据存储**：仅宿主可读，不落沙箱可读路径；Windows 下以仅宿主用户 ACL（叠加 sandbox 账户/SID 显式拒绝）或 DPAPI 保护；doctor 反探针：沙箱内读凭据路径必须失败。M2-0 已确认 srt-win 支持 denyRead（`deny_read_supported: true`）；按 §14.3 显式 deny-read/`acl stamp` 落地，宿主秘密只留内存/管道仅作能力失效备选。
- `debug_skip_all_auth` 仅开发显式使用，生产禁用并由 doctor 告警；不得作为回环匿名旁路。
- **URL `?token=` 脱敏**：所有出现在 URL 查询串里的 token（本机 bootstrap code、外链 `?token=`）必须做访问日志/事件/错误信息脱敏：不得进入访问日志、审计事件、错误响应、日志/堆栈或诊断包；服务端只记录认证方式/结果/角色，不记录 token 值。

## 9. 持久化

### 9.1 `sandbox_leases`（SQLite，ADR-0022）

```sql
CREATE TABLE IF NOT EXISTS sandbox_leases (
  lease_id          TEXT PRIMARY KEY,
  logical_task_id   TEXT NOT NULL,
  task_id           TEXT NOT NULL,
  attempt           INTEGER NOT NULL DEFAULT 1,
  principal         TEXT NOT NULL,
  resource          TEXT NOT NULL,
  operation         TEXT NOT NULL,
  policy_version    TEXT NOT NULL,
  ttl_seconds       INTEGER NOT NULL,
  max_uses          INTEGER NOT NULL DEFAULT 0,
  used_count        INTEGER NOT NULL DEFAULT 0,
  revision          INTEGER NOT NULL,
  applied_revision  INTEGER NOT NULL DEFAULT 0,
  state             TEXT NOT NULL, -- pending|active|revoked|expired|orphan
  backend           TEXT NOT NULL,
  contract_version  TEXT NOT NULL,
  created_at        TEXT NOT NULL,
  updated_at        TEXT NOT NULL,
  expires_at        TEXT
);
CREATE INDEX IF NOT EXISTS idx_sandbox_leases_task ON sandbox_leases(task_id, attempt);
CREATE INDEX IF NOT EXISTS idx_sandbox_leases_logical ON sandbox_leases(logical_task_id, attempt);
CREATE INDEX IF NOT EXISTS idx_sandbox_leases_state ON sandbox_leases(state);
```

- pieqi 持有带 revision 的 LeasePlan 为单一真相；`Grant/Revoke` 同步返回 `applied_revision`，仅 `applied == current` 放行，apply 失败 fail-closed。
- 重启/崩溃后与 sandboxd 对账；reaper 按 `Attempt/TaskID` 前缀幂等回收孤儿 ACL/SID。
- M1-5 建表/迁移测试；M2-4/M5-6 使用与对账。

### 9.2 `sandbox_audit_events`（append-only 审计）

```sql
CREATE TABLE IF NOT EXISTS sandbox_audit_events (
  seq               INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id          TEXT NOT NULL UNIQUE,
  ts                TEXT NOT NULL,
  logical_task_id   TEXT,
  task_id           TEXT,
  attempt           INTEGER,
  principal         TEXT,
  event_type        TEXT NOT NULL,
  denial_source     TEXT NOT NULL DEFAULT 'policy', -- policy|network_proxy|windows_audit|tool_best_effort
  resource_json     TEXT,
  operation         TEXT,
  verdict           TEXT,
  reason_code       TEXT,
  lease_id          TEXT,
  applied_revision  INTEGER,
  policy_version    TEXT,
  parser_version    TEXT,
  backend           TEXT,
  contract_version  TEXT,
  payload_json      TEXT
);
CREATE INDEX IF NOT EXISTS idx_sandbox_audit_task ON sandbox_audit_events(logical_task_id, attempt, seq);
CREATE INDEX IF NOT EXISTS idx_sandbox_audit_type ON sandbox_audit_events(event_type, ts);
```

- append-only；单调 `seq` 作为 cursor；消费者 ack 游标与丢弃计数/健康告警由 M2-12b 实现（2026-12-16 落地见 `docs/notes/sandbox-m2-12-audit.md`；非不可篡改/不可抵赖；消费者 seq 缺口自动检测与跨进程待写队列未实现，列残余风险）。
- 不受任务 `event_retention` 裁剪；审计库/日志不在任何租约内且写拒绝。
- 保留策略：默认保留 90 天（`sandbox.audit.retention_days=90`，宿主配置），超期仅由宿主维护任务在租约外按 `seq` 批量清理；清理动作本身写审计（或保留摘要）；安全事件可按策略延长/导出，不允许沙箱触发删除。
- G3-C 启用时把覆盖率记录写入本表；G3-A/B 事件走同一 append-only 通道。

### 9.3 旧任务 `LogicalTaskID` 回填

- 迁移新增 `logical_task_id`（与 `attempt`，Attempt 0/缺省按 1 语义）；旧任务回填 `logical_task_id = task_id`（短路径任务 = TaskID）。
- 新任务 materialize 生成 `LogicalTaskID`；`Attempt+1` 复用同一 `LogicalTaskID`；plan 替换生成新值；禁止 `NodeID` 作全局键。
- 迁移必须幂等、可重复执行，带迁移测试（M1-3）；回填后旧任务权限/租约默认按 `(LogicalTaskID, Attempt=1)` 计算，不继承跨 Attempt。

## 10. 后续票依赖与出口

- M0-1（已完成）：API 拒绝 `spawn_overrides`、旧 settings 读取兼容、OnChange 不热应用。
- M0-2a（本文配套）：宿主凭据设计与调用方迁移方案。
- M0-2b：按 M0-2a 落地宿主凭据基础设施 + loopback 鉴权收口；实施前先确认 cloudflared 回源携带 `host:tunnel` 的可行形态（origin header/本机反代/适配器），验收必须包含「无远程凭据的 tunnel 请求 401/403」用例。
- M0-3：`intervene`/`Resolve` 拒绝自批与 decisionID 严格匹配。
- M0-4：`/internal/hook` 鉴权 + hook token create-only + pending 隔离。
- M0-5/M0-6/M0-7/M0-8/M0-9 按实施计划 v2 并行。
- **M0–M1 期间不得启用沙箱模式**（M0-5 验收、M1-6 配置门、M3-4 门禁共同约束）。

## 11. M0-8 LAN 直连保留策略（已拍板）

- **监听**：默认保留全接口（`listen_addr` 为空 ⇔ `:<port>`，平台通配）；新增可选 `pieqi.server.listen_addr`：
  - 空 / 默认：全接口，LAN 可直连；
  - `0.0.0.0`：仅 IPv4 全接口（生成 `0.0.0.0:<port>`）；
  - `127.0.0.1` / `::1`：只绑回环（供以后收口；不要求真机 netstat 验收，仅配置/绑定单测）。
- **LAN 使用方式**：浏览器访问 `http://<本机LAN-IP>:<port>/?token=<外链token>`（或经 CF Access 的隧道域名）；token 为现有 `TokenStore` 签发的外链 `?token=`，仍做访问日志/事件/错误信息脱敏。**HTTP 明文风险明示**：同网段可窃听 token 与内容，仅推荐可信网络；后续可加 HTTPS/设备配对。LAN 匿名与 loopback 匿名一律 401/403，不恢复 `IsInternalIP` 免鉴权。
- **Cookie**：`pieqi_token` 与 bootstrap 会话 cookie 的 `Secure` 按请求是否 TLS / `X-Forwarded-Proto: https` 条件设置（LAN HTTP 为 false 以便浏览器回传，HTTPS 为 true）；HttpOnly/SameSite 等其他属性不降低。
- **内部地址**：cloudflared `LocalURL`、hook 回连、自重启 `waitServing`、`/ready` 统一使用 `127.0.0.1:<port>`，不再依赖 `localhost` 的 IPv6 解析。
- **启动告警/状态**：监听非回环且 `TokenDisabled` 且 Access 未启用（LAN 无可用凭据入口）时启动告警；监听地址写入启动日志（并在管理状态接口记录）。

## 12. M0-5 落地记录（临时防线，不关闭 G7）

- `internal/agent/acp.go` 的 `ReadTextFile`/`WriteTextFile`/`resolveSessionPath` 与 `acp_cursor.go` 生图产物路径均接入 `FsPathGuard`（默认 `realFsPathGuard`）：真实路径校验（Windows 走 `GetFinalPathNameByHandle` 解析 junction/symlink，非 Windows `EvalSymlinks`）、拒绝指向 workDir/`fsExtraRoots` 之外的链接、`..` 段、UNC/设备路径、冒号/ADS、8.3 短名与 Windows 保留设备名；写前建目录后二次校验；保留 `fsExtraRoots` 白名单行为。
- 写入口抽象为可替换接口 `FsPathGuard`（`ACPAgent.SetFsPathGuard`），为 M2 `fs-helper` 同句柄受控写入预留。
- **明确：M0-5 只是 M0 临时防线，不关闭 G7**（G7 关闭条件唯一是 M2-9e 全仓收口完成）；**M0–M1 期间不得启用沙箱模式**。

## 13. M0-9 落地记录（宿主 git 最小硬化）

- 所有宿主 git 调用统一经 `internal/core/host_git.go` 的 `hostGitCommand`：全程
  `-c core.fsmonitor=false -c core.hooksPath=<dataRoot>/git-hooks-empty`（真实存在空目录，
  仓库外、不落租约）`-c maintenance.auto=false -c gc.auto=0`；`merge/checkout` 额外使用临时
  空 `GIT_CONFIG_GLOBAL` / `GIT_CONFIG_SYSTEM`（`GIT_CONFIG_NOSYSTEM=1`）+ 必要身份项
  `user.name=pieqi / user.email=pieqi@localhost`。数据根由 main 调 `core.SetHostGitDataRoot(dataRoot)`
  注入，未注入时优先 `PIEQI_HOME`，否则系统临时目录（测试不写真实 `~/.pieqi`）。
- `git_diff.go`、`worktree.go`、`requirement_git.go`、`repo_preflight.go` 全部改走该封装；
  `git_diff` 的 `cat-file` 直调也收口。
- 宿主 merge 分两个入口/校验器，明确 source/target 语义：
  - **任务分支合入需求分支**：`MergeTaskBranch` 的 source 严格只允许本地
    `refs/heads/task/<taskID>`（拒绝选项注入、完整 `refs/...`、`feature/*`、`req/*`、`evil`
    等作为 task-source）；target 省略时为当前分支，显式传入时必须为 `feature/` 或 `req/`
    集成分支且当前已检出。
  - **需求集成分支合入基线**：`MergeIntegrationBranch`（`MergeRequirementBranch` 兼容包装）
    的 source 仅限已持久化 `Requirement.IntegrationBranch` 的 `feature/` 或 `req/` 白名单
    短本地分支名（`validateIntegrationBranchRef`）；宿主发起，不接受 API 原始用户输入绕过
    任意分支名；target 仍由宿主既有逻辑（当前基线）决定；继续使用隔离 git config 与 `-c` 硬化。
  - cleanup 严格按 `refs/heads/task/<taskID>` 本地分支名（`show-ref --verify` 精确校验）与
    `.worktrees/` 边界删除；worktree branch 统一 `refs/heads/task/<taskID>`。
- 当前仓库无宿主 `git init` 调用路径；如后续新增，必须把 `maintenance.auto=false`、
  `gc.auto=0` 持久化写进初始化仓库配置（本批已在每条宿主 git 命令上强制生效）。

## 14. 2026-12-16 修订：G3-B / G13 / deny-read 裁决口径

> 本节优先于前文（含 §1、§3、§11）与 v5 冻结清单；冲突处按本节执行。依据：`docs/notes/sandbox-m2-0-spike-result.md`（`deny_read_supported: true`、`g3b_structured_event: false`）、`docs/notes/sandbox-g13-negative-probe.md`（`g13_sandbox_can_manage_srt: false`）、`docs/notes/sandbox-m2-landing.md` 2026-12-16 修订、`docs/adr/0026-task-sandbox-and-workspace-isolation.md` 修订 v4。

### 14.1 G3-B 按 B1 定稿

- **G3-B1（阻断门）**：真机外连拒绝探针——沙箱内默认外连必须被拒绝（行为探针即可，不要求 OS 结构化事件）。
- **G3-B2（必须实现）**：工具层 `tool_best_effort` 归类——把拒绝/失败按 best-effort 归类并记录为 `tool_best_effort` 来源；**不要求 OS 级证据**。
- **G3-B3（仅 opt-in）**：WFP 事件 5157 仅作为 opt-in 诊断/补充，不阻断、不作覆盖率保证，不得作为 G3-B1/B2 的前置条件。
- **来源不伪装**：`tool_best_effort` 永不伪装为 `windows_wfp_audit`（也不得伪装/升级为 `network_proxy`、`windows_audit` 等权威 OS 事件）。
- **证据边界**：没有 5157 事件不代表网络未被拒绝；有 5157 事件也不代表能归属 `TaskID`/`Attempt`。
- **不做自研**：不自研网络代理、TLS MITM、WFP Callout。
- **B2 后移**：独立结构化 G3-B 网络拒绝事件（补充权威来源/结构化事件）后移；ADR-0026 显式记录 M2-0 的 `g3b_structured_event: false` 与残余风险接受。
- **M3-7 口径**：不得把 G3-B 写成“已关闭为结构化事件”；只能按 G3-B1 真机外连拒绝探针 + G3-B2 `tool_best_effort` 归类 + G3-B3 opt-in 记录验收。

### 14.2 G13 关闭依据（负探针实测）

- 结论：**`g13_sandbox_can_manage_srt: false`**（详见 `docs/notes/sandbox-g13-negative-probe.md`）。
- 依据：沙箱内 `status`/`user status`、`acl grant/stamp/revoke/forget`、写 `C:\ProgramData\pqsrt`、列 `C:\ProgramData\sandbox-runtime` 全部失败，嵌套 `srt-win exec` 退出 15；仅 `--help`/`acl --help`/`exec --help` exit 0。
- 防线层级：HKLM `SOFTWARE\sandbox-runtime\Ca`/`Cred` 访问拒绝 + `C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock` 打开拒绝 + `C:\ProgramData\pqsrt` / `C:\ProgramData\sandbox-runtime` ACL（显式 DENY/全拒绝）+ 受限令牌且无 `WRITE_DAC`/管理员权限。
- 升级/重装必须复跑：`srt-win install/uninstall/升级`、账户/ACL/安装版本或 WFP/profile/grant 状态变化后重跑 `scripts/windows/g13-negative-probe.ps1`。
- 残留面：`srt-win.exe` 可读可执行（仅 help 成功）；建议可选加固 deny RX 但**非阻断**。
- 验收门：负探针脚本（`scripts/windows/g13-negative-probe.ps1`）纳入 G13/上线验收，脚本必须可重复且 `try/finally` 清理。

### 14.3 deny-read 定为纵深必需项（非任务级秘密隔离）

- **明确不是任务级隔离**：文件系统/秘密读隔离是 **SID 级共享 + 显式 deny ACE** 的纵深防护，不是“每任务独立秘密域”；禁止使用“任务级秘密隔离/任务级秘密域”等声称。
- **未授权 ≠ 不可读**：G13 附带实测显示仓库继承 `Authenticated Users:(I)(M)` / `BUILTIN\Users:(I)(RX)` 时，未 grant 的临时 `secret2\secret.txt` 仍可读（exit 0）、写被拒（exit 1）；读隔离必须显式 `--deny-read` / `acl stamp`，不能依赖“未授权”。
- **必须验证的面**：junction 真实目标 + 链接路径双 deny-read、硬链接、继承与 ACE 顺序、ACL 生命周期（写根/会话/撤销/reaper）、任务间负探针。
- **管理凭据**：只留宿主内存/IPC，不落盘、不进沙箱 env/路径。
- **Secret Broker 边界**：仅管理凭据路径；不扩展为通用秘密隔离或跨任务秘密隔离承诺。

### 14.4 优先级与 M2-11/M2-12 顺序

优先级调整为：

`G13 已实测关闭依据（升级/重装复跑，脚本验收） → 私有 HOME / 显式 deny-read + junction/硬链接/ACE/ACL 生命周期 → G3-A（Check/Grant/Revoke 结构化事件） → G3-B1/B2 探针与工具层归类 → 审计存储（M2-12b） → G4–G13 验收`

M2-11（deny-read 纵深 + 否定探针 + hook/凭据边界）保持在 M2-12 之前；M2-12a 按修订后范围实施 G3-A 事件 + G3-B1 真机探针 + G3-B2 `tool_best_effort` 归类，M2-12b 审计存储随后；**B2 后移不等于 G3-B2 可跳过**。

### 14.5 M2-11 真机探针补充约束（2026-12-16）

> 依据：`docs/notes/sandbox-m2-11-deny-read-probe.md`（仅操作 `.tmp-m2-11` 后清理）；与 §14.3 同口径，补充实测约束。

- **junction 双路径**：srt-win `acl stamp` 会跟随 junction 把 ACE 落到真实目标（restore 报 target 路径）；只 deny link / 只 deny target / 同时 deny 时 link 与 target 读均被拒。宿主策略仍同时登记给定路径与解析后真实目标（双路径登记）；不得只登记单边。
- **硬链接残余风险（2026-12-16 修复并保留残余口径）**：已有多个硬链接的文件路径被 srt-win `acl stamp` 直接拒绝（`has N hardlink(s); ace_holders rows are path-keyed...`，整批回滚）；对目录 stamp 不阻止目录外既有硬链接读取（实测经外部硬链接读 exit 0）；先对单链接文件 stamp 后新建硬链接则被拒（exit 1）。当前兜底：策略按 `FileIdentity` 识别同身份、真实后端 apply 失败使 `LeaseApplyService` fail-closed；**2026-12-16 后续票已落地**：登记/规划阶段检测/枚举硬链接（Windows `GetFileInformationByHandle` + `FindFirstFileNameW`/`FindNextFileNameW`），多硬链接文件、目录子树内含硬链接、无法确认/枚举失败/平台不支持一律 fail-closed 返回结构化错误（含路径/链接数/别名），不物化 deny；单链接保持原行为；`Doctor` 输出 `hard_link_findings`；仍不得声称 deny 列表自动闭合硬链接（TOCTOU 与登记后变化为残余风险）。详见 `docs/notes/sandbox-m2-11-hardlink-fix.md`。
- **ACE 顺序与显式 allow**：deny 后显式 `acl grant` allow read 时沙箱读仍 exit 1（deny 优先，无 allow 覆盖缺口）；代码仍以 `CheckGrant`/`ContainmentPolicy.Secrets` 拒绝与活动 deny 相交的 allow 授权。
- **继承语义**：目录 stamp 自动落 `(OI)(CI)(N)` 并在父目录加 `FILE_DELETE_CHILD` deny；既有/新建子文件均继承 deny，无需手工继承标志（与 `DenyInheritance="(OI)(CI)"` 对齐）。
- **ACL 生命周期约束**：srt-win 在 holder 仍有 session grant 记录时拒绝 `acl restore`（exit 1，deny 保留）；清理/回收必须**先 `acl revoke`/撤 allow 再 `acl restore` 释放 deny**。生产接线应为 deny 配置独立长存活 `DenyHolderPID`（adapter 已预留）。两 holder 引用计数、部分释放不撤销、最后释放撤销、重复释放幂等均已实测；最终 `persistent_grants.state=none` / `profile_grant.state=none`。
- **任务间同 SID**：Task A deny 后 Task B（同一 `srt-sandbox` SID，即使 B 持有 allowRead grant）读仍失败；A 释放且无其他 holder 后 B 可读——再次确认**非任务级隔离**。
- **管理面回归**：`scripts/windows/g13-negative-probe.ps1` 以自建临时根复跑 `G13_OK` exit 0；未授权 `secret2` 可读基线仍为 warning（未授权 ≠ 不可读）。
### 14.6 M2-12a/b 落地状态与残余风险（2026-12-16）

> 详细落地记录见 `docs/notes/sandbox-m2-12-audit.md`。本节补充 §14.1/§14.4 的实现状态；与旧“完整审计/不可抵赖”类措辞冲突处，以本节为准。

- **实现范围**：
  - M2-12a：`PermissionWire.SetAuditSink`/`TaskRunner.SetAuditSink` 可注入（默认 nil 保持现状）；G3-A `tool_invocation`/`permission_evaluation`/`permission_decision`（含 Forbidden/自动免审/人工审批/拒绝/超时/Abandon）在放行/拒绝前同步落库，写失败 fail-closed（不 Approve、立即 Deny、结构化 `audit_write_failed`）。G3-B2 `tool_best_effort` 归类 helper 与 `TaskRunner` 沙箱 stderr 归类落地；`tool_best_effort` 不伪装权威 OS 来源；G3-B3 5157 仅预留枚举、默认不采集。
  - M2-12b：独立 SQLite WAL 审计库 `sandbox_audit_events`（`synchronous=FULL`、单写者 OS 文件锁 + 进程内互斥、幂等迁移、cursor/ack、`acks`/保留期保护未 ack 与活跃任务、清理/导出动作审计、脱敏前置、`(source_channel, source_record_id)` 源级去重、`Dropped/Health` 计数）；默认保留 90 天由 `Cleanup` 参数表达（宿主配置接线留后续）。
- **纠偏（口径必须明确）**：
  - 审计存储是轻量单写者 SQLite，**不是不可篡改/合规不可抵赖审计**，不宣称防篡改；append-only 仅应用层约定，宿主可改写库文件。任务事件流 `Task.Events` 仍受 `event_retention` 裁剪，不等同独立审计库。
  - §9.2 旧文“消费者 ack 游标与丢失检测由 M2-12b 实现”应理解为：已实现 ack/cursor 与异步丢弃计数/健康告警；**未实现跨进程待写队列与消费者 seq 缺口自动检测**，列为残余风险。
  - G3-B 仍未关闭为结构化 OS 网络拒绝事件：仅 G3-B1 行为探针 + G3-B2 工具层归类；无 5157 不代表网络未拒绝。
- **未决/残余风险**：`dataRoot` 经 symlink/reparse 或云同步/备份覆盖审计库（需部署约束，`OpenAuditStore` 未自动拒绝 symlink）；生产 `main` 尚未自动打开/注入 `AuditStore`（`sandbox.enabled` 默认 false），保留期维护任务/导出/健康 API 与 G3-C 覆盖率写入未接线；异步队列在崩溃时可能丢失队列内事件（仅计数/健康可见，不静默）。
