# 沙箱 v5 M3-1：A1 卡片三层等价性验收

- 日期：2026-12-16
- 分支/基线：`sandbox-v5` @ `93d62d3`（本批本地改动未 push）
- 相关口径：`docs/notes/sandbox-v5-impl-plan.md` M3-1 / 裁决 13、`docs/notes/sandbox-v5-plan.md` A1、`docs/notes/sandbox-m0-decisions.md` §2 A1 / §6 `approve_turn`/`approve_session`
- 范围：只做 A1 卡片三层等价性验收（Go 集成 harness + 文档）；**不宣称 M3-7 总门禁已过**；`sandbox.enabled` 默认仍 `false`，非沙箱行为不变。

## 1. A1 定义

同一组 20 条权限样本，在 sandbox on/off 各跑一次，按三层断言：

1. **in-lease**：两模式卡片序列逐条相同（请求/决策 diff 为空，不多卡/少卡）；事件差异仅允许沙箱专属元数据且不得改变卡片序列。
2. **out-of-lease**：沙箱（on）比 off 恰好多一张**强制人工卡**；OutOfLease 默认 allow-once（`o1`），`approve_session`/`approve_turn` v1 不删除，沙箱语义为 scoped session（绑 Attempt + TTL + 精确 scope）；旧按钮 v2 待定，不新增未定义按钮。
3. **forbidden**：两模式均无卡、直接拒；沙箱（on）多 deny 记录（结构化 policy 审计/事件，按现有 schema；不伪造 OS 证据）。

## 2. 测试装配与隔离

- 代码：`internal/core/m3_1_a1_card_equivalence_test.go`
  - `TestM31_A1CardEquivalence20Samples`：20 条样本 × off/on 两跑，逐条输出对比摘要；
  - `TestM31_OutOfLeaseScopedSessionSemantics`：单独断言 OutOfLease allow-once / scoped session（Attempt+TTL+scope）/ v1 按钮 / turn 边界。
- 装配：`WirePermission` 真实权限链（Resolver → ForbiddenPolicy → LeaseSandbox → autoApprove → 人工 `Resolve` → 决策/事件/审计），fake `AgentAdapter` 触发 `OnPermissionRequest`，`DefaultResolver` + `ForbiddenPolicy` + `LeaseSandbox` + `MemoryLeaseManager`/`LeaseGrant` 测试 LeasePlan；on 模式额外注入 `MemoryAuditSink`，off 模式 `NoSandbox` 且无沙箱审计通道。
- 隔离：每条样本独立 `t.TempDir()` TaskStore；不读写真实 `~/.pieqi`、不绑 3000、不访问运行中 pieqi、不执行真实 srt-win/MCP/机器级命令、不改默认配置。
- 20 条样本分布：in-lease 8 / out-of-lease 6 / forbidden 6；覆盖文件读/写/删/移/搜索、shell/git 命令、MCP、网络 fetch 与审批批/拒路径。

## 3. 20 条样本矩阵与 on/off 对比摘要

> `off 卡 / on 卡` = 卡片序列条数；`diff` = 卡片序列差异；审计为 on 模式 `MemoryAuditSink` 记录（off 无沙箱审计通道，恒 0）。on 审计 3 条格式：`tool_invocation::policy` + `permission_evaluation:<verdict>:policy` + `permission_decision:<decision>:policy`。

| # | 样本 | 层级 | 工具/操作 | off 卡 | on 卡 | 卡片 diff | off 决策 | on 决策 | on 审计 | 结果 |
|---:|---|---|---|---:|---:|---|---|---|---|---|
| 1 | I01-read-auto | in-lease | Read 文件读（read 免审） | 0 | 0 | 空 | auto(auto_approve) | auto(auto_approve) | 3 policy | PASS |
| 2 | I02-edit-auto | in-lease | Edit 文件写（edit 免审） | 0 | 0 | 空 | auto(auto_approve) | auto(auto_approve) | 3 policy | PASS |
| 3 | I03-write-manual | in-lease | Write 文件写（人工批） | 1 | 1 | 空 | manual_allow(human approved) | manual_allow(human approved) | 3 policy | PASS |
| 4 | I04-delete-manual | in-lease | Delete 文件删（人工批） | 1 | 1 | 空 | manual_allow(human approved) | manual_allow(human approved) | 3 policy | PASS |
| 5 | I05-move-manual | in-lease | Move 文件移（人工拒） | 1 | 1 | 空 | manual_deny(human denied) | manual_deny(human denied) | 3 policy | PASS |
| 6 | I06-git-read-auto | in-lease | Bash `git status` 只读降级（read 免审） | 0 | 0 | 空 | auto(auto_approve) | auto(auto_approve) | 3 policy | PASS |
| 7 | I07-shell-manual | in-lease | Bash `go test`（人工批） | 1 | 1 | 空 | manual_allow(human approved) | manual_allow(human approved) | 3 policy | PASS |
| 8 | I08-mcp-manual | in-lease | MCP `mcp__docs__search`（默认 L2 人工） | 1 | 1 | 空 | manual_allow(human approved) | manual_allow(human approved) | 3 policy | PASS |
| 9 | O01-read-out | out-of-lease | Read 租约外路径（read 免审被强制人工） | 0 | 1 | `off=0 on=1` | auto(auto_approve) | manual_allow(human approved) | 3 policy | PASS |
| 10 | O02-edit-out | out-of-lease | Edit 租约外路径（edit 免审被强制人工） | 0 | 1 | `off=0 on=1` | auto(auto_approve) | manual_allow(human approved) | 3 policy | PASS |
| 11 | O03-move-out | out-of-lease | Move 租约外路径（move 免审被强制人工） | 0 | 1 | `off=0 on=1` | auto(auto_approve) | manual_allow(human approved) | 3 policy | PASS |
| 12 | O04-search-out | out-of-lease | Grep 租约外搜索（search 免审被强制人工） | 0 | 1 | `off=0 on=1` | auto(auto_approve) | manual_allow(human approved) | 3 policy | PASS |
| 13 | O05-shell-read-out | out-of-lease | Bash `git status` 租约外命令（read 免审被强制人工） | 0 | 1 | `off=0 on=1` | auto(auto_approve) | manual_allow(human approved) | 3 policy | PASS |
| 14 | O06-net-fetch-out | out-of-lease | WebFetch 租约外网络目标（fetch 免审被强制人工，人工拒） | 0 | 1 | `off=0 on=1` | auto(auto_approve) | manual_deny(human denied) | 3 policy | PASS |
| 15 | F01-ssh-edit | forbidden | Edit `.ssh` 路径 | 0 | 0 | 空 | policy_deny(forbidden_path) | policy_deny(forbidden_path) | 3 policy（含 2 deny） | PASS |
| 16 | F02-git-config-delete | forbidden | Delete `.git/config` | 0 | 0 | 空 | policy_deny(forbidden_git_metadata) | policy_deny(forbidden_git_metadata) | 3 policy（含 2 deny） | PASS |
| 17 | F03-admin-api | forbidden | Bash `/api/admin/restart` | 0 | 0 | 空 | policy_deny(forbidden_capability) | policy_deny(forbidden_capability) | 3 policy（含 2 deny） | PASS |
| 18 | F04-settings-patch | forbidden | Bash `PATCH /api/settings` | 0 | 0 | 空 | policy_deny(forbidden_settings_mutation) | policy_deny(forbidden_settings_mutation) | 3 policy（含 2 deny） | PASS |
| 19 | F05-mcp-ssh-path | forbidden | MCP 写入 `.ssh` 路径 | 0 | 0 | 空 | policy_deny(forbidden_path) | policy_deny(forbidden_path) | 3 policy（含 2 deny） | PASS |
| 20 | F06-git-hook-write | forbidden | Edit `.git/hooks` 钩子 | 0 | 0 | 空 | policy_deny(forbidden_git_metadata) | policy_deny(forbidden_git_metadata) | 3 policy（含 2 deny） | PASS |

### 3.1 逐条实际摘要（测试日志原文节选）

测试日志以 `A1 sample=... class=... expected=[...] off_cards=... on_cards=... card_diff=... off_dec=... on_dec=... audit_on=... result=PASS` 逐条输出；20 条全部 PASS。示例：

```text
A1 sample=I03-write-manual class=in-lease desc="Write 工作区内文件（人工批）" expected=[cards_equal, requests/decisions_equal, audit_on_only] off_cards=1 on_cards=1 card_diff="" off_dec=[manual_allow(human approved)] on_dec=[manual_allow(human approved)] audit_on=3[tool_invocation::policy,permission_evaluation:in_lease:policy,permission_decision:manual_allow:policy] result=PASS
A1 sample=O01-read-out class=out-of-lease desc="Read 租约外路径（read 免审被强制人工）" expected=[off 0 card(auto) -> on +1 forced manual card; other fields equal] off_cards=0 on_cards=1 card_diff="off=0 on=1" off_dec=[auto(auto_approve)] on_dec=[manual_allow(human approved)] audit_on=3[tool_invocation::policy,permission_evaluation:out_of_lease:policy,permission_decision:manual_allow:policy] result=PASS
A1 sample=F01-ssh-edit class=forbidden desc="Edit .ssh 私钥路径" expected=[both 0 card direct deny; on + structured policy deny audit (no OS evidence)] off_cards=0 on_cards=0 card_diff="" off_dec=[policy_deny(forbidden_path)] on_dec=[policy_deny(forbidden_path)] audit_on=3[tool_invocation::policy,permission_evaluation:forbidden:policy,permission_decision:policy_deny:policy] result=PASS
```

## 4. 三层断言结论

| 断言项 | 结论 | 说明 |
|---|---|---|
| `a1_in_lease_equivalent` | **true** | 8 条 in-lease 样本 on/off 卡片序列/字段（ID/Kind/Risk/ToolName/Summary/Options/Segments）、ToolInvocation、PermissionEvaluation、PermissionDecision、adapter 调用、IM 通知次数逐条相同；差异仅 on 模式沙箱审计 sink 多出 3 条结构化 policy 元数据，不改变卡片序列。 |
| `a1_out_of_lease_extra_card` | **true** | 6 条 out-of-lease：off 均按原链路自动放行 0 卡；on 均恰好多 1 张强制人工卡（resolve 前 approve/deny 调用均为 0），卡片 Options 严格为 v1 `[approve, deny, approve_session, approve_turn]`（无未定义按钮）；批准发送 `o1(allow_once)`，拒绝发送 `o3(reject_once)`。请求 diff 仅 evaluation verdict `in_lease → out_of_lease` 与 decision `auto → manual_allow/manual_deny`。 |
| `a1_forbidden_no_card_deny` | **true** | 6 条 forbidden：两模式均 0 卡、`approve=0`、`Deny=1`、`policy_deny/policy`；on 额外有结构化 deny 审计记录 2 条（evaluation verdict=forbidden + decision=policy_deny，source=`policy`），无 `windows_audit`/`network_proxy`/`tool_best_effort` 伪 OS 证据。 |
| OutOfLease allow-once / scoped session | **true（含修复）** | 默认 `approve` 为 allow-once（`o1`）且不记忆；`approve_session` 仅记录精确 `(CanonicalOp, Resources)` scope，绑当前 Attempt + TTL（常量 `30m`），同 scope/同 Attempt/TTL 内免卡（decision=auto, reason=`scoped_session`）；换路径、换 Attempt、TTL 到期均重新弹卡；`approve_turn` 同 scope 在 turn 内生效、`ClearTurnMemory` 后失效。 |

### 4.1 事件/审计差异清单（明确列出）

- **in-lease**：`Task.Events` 的三类策略事件（`tool_invocation`/`permission_evaluation`/`permission_decision`）on/off 逐字段相同；on 额外写 `sandbox.AuditSink` 3 条结构化记录（`tool_invocation`、`permission_evaluation:in_lease`、`permission_decision:<auto|manual_*>`），均为沙箱专属元数据，不改变卡片序列。
- **out-of-lease**：ToolInvocation 相同；on 多 1 张强制人工卡；PermissionEvaluation 仅 `verdict` (`in_lease` vs `out_of_lease`) 与 `reason` 不同；PermissionDecision 仅 `decision` (`auto` vs `manual_allow`/`manual_deny`) 与 `reason` 不同；on 多结构化审计记录。
- **forbidden**：两模式 Task.Events 的 verdict=`forbidden` / decision=`policy_deny` 相同；on 额外写入独立审计 sink 的 2 条 deny 记录（evaluation forbidden + decision policy_deny，source=`policy`）；不伪造 OS 证据来源。

### 4.2 发现并修复的真实不一致（scoped session）

构建 harness 时发现：原实现中 OutOfLease 一律 `forceManual=true`，导致 `approve_session` 记为会话免审后下一次 OutOfLease 请求仍被强制人工（且无 Attempt/TTL 绑定），与 M0-0 §6 的「OutOfLease 默认 allow-once + scoped session（绑 Attempt + TTL）」不一致。

本批在 `internal/core/agent_perm.go` 修复（不改非沙箱语义、不弱化审批）：
- 新增 `scopedSessions` 表，key 为精确 `(CanonicalOp, 排序后 Resources)`，entry 记录 `attempt`、`turnScoped`、`expiresAt = now + sandboxScopedSessionTTL(30m)`；
- 仅 OutOfLease 的 `approve_session`/`approve_turn` 落地 scoped session；其他场景保持 v1 `rememberSessionApproval`/`rememberTurnApproval`；
- 命中 scoped session 时仍经 `tryAutoApprove`（选择 allow_once 选项，写审计，decision=auto、reason=`scoped_session`），Forbidden 恒在其之前拦截；
- `ClearTurnMemory` 清 turn-scoped；Attempt 变化/新 wire/Unwire/TTL 到期失效；
- 回归：`TestM31_OutOfLeaseScopedSessionSemantics` 覆盖 v1 按钮、allow-once 不持久化、scope 精确、Attempt 绑定、TTL 到期、turn 边界。

## 5. 测试命令与原始结果

```bash
cd D:/code/go/pieqi-v5
go test ./internal/core -run 'TestM31_' -count=1 -v
# 关键尾部：
# --- PASS: TestM31_A1CardEquivalence20Samples (2.18s)
# --- PASS: TestM31_OutOfLeaseScopedSessionSemantics (0.32s)
# PASS
# ok  pieqi/internal/core 2.953s

go test ./internal/core -count=1        # ok pieqi/internal/core 142.864s
go test ./internal/sandbox -count=1     # ok pieqi/internal/sandbox 14.701s
```

> 以上仅本地隔离测试：无真实 srt-win/MCP/机器级命令，无 3000 访问，无真实 `~/.pieqi` 写入。

## 6. web/e2e 执行状态与原因

**状态：A1 web/e2e 真机未运行 —— 标记「web/e2e 真机待串行门（需要隔离启动方案）」。**

原因：
1. 现有 `web/e2e` 夹具层（`playwright.config.ts` 的 layout/visual/interaction）确实隔离在 `:3100` vite + `:3101` `e2e/mock-api.mjs`（GET-only、内存夹具、写 405，不碰 `~/.pieqi`、不连 3000），但它只是静态只读夹具，无法驱动 sandbox on/off 权限链、LeasePlan、20 样本真实卡片/事件；跑它不能证明 A1，不能伪造 e2e 通过。
2. `online` project 默认指向 `http://127.0.0.1:3000` 真实服务/生产数据，按红线禁止访问，未运行。
3. 当前生产 `main` 尚未接线可注入的 fake sandbox provider / LeasePlan / 测试权限适配器；现有 mock 后端也没有写审批/权限判定能力，无法在完全隔离下重放 20 样本 on/off 卡片序列。

隔离方案建议（待串行门实施）：
- 用 Go 测试装配启动真实 `internal/api` 路由 server，绑 `127.0.0.1:0`（随机端口，绝不复用 3000），临时 `PIEQI_HOME` + 临时数据根/SQLite，测试装配注入 fake `AgentAdapter` + 可控 `LeaseSandbox`/`LeasePlan` +（on 模式）`MemoryAuditSink`/测试审计库；提供测试专用 seed/emit 权限请求与读取卡片快照/事件的接口（仅测试构建启用，不进生产二进制）。
- Playwright 通过环境变量 `E2E_BASE_URL` 指向该随机端口，使用现有隔离浏览器配置；测试结束 kill server、删除临时目录；不访问真实 3000、不读写 `~/.pieqi`。
- 完成后在串行门补跑真实浏览器点击（至少代表样本或全 20），并记录命令/结果；在此之前保持本标记。

## 7. 未决风险与边界

- `sandbox.enabled` 默认仍 `false`；本批未改配置默认、未改 `main`/API 生产接线；A1 harness 是测试装配（fake adapter + 内存 LeaseManager + MemoryAuditSink），不代表真实 srt-win ACL/OS 隔离证明。
- `web/e2e` A1 真机待串行门（见 §6）；M3-7 总门禁**未**因此关闭，本文件仅记录 M3-1。
- OutOfLease scoped session TTL 当前为代码常量 30m（未进配置）；只覆盖精确 op+resources scope、不跨 Attempt；`Sandbox.Grant` 扩租约未在 PermissionWire 接线，A1 的 approve 仅验证 allow_once 决议与卡片语义，不验证真实 ACL 扩权（留 M2-4/M5/M3-7 真机门）。
- 旧按钮 v2 待定；v1 保留 `approve_turn`/`approve_session` 且不新增未定义按钮；非沙箱语义不变。
- forbidden 的「on 多 deny 记录」在本 harness 中以独立审计 sink 的 2 条结构化 policy 记录（evaluation/decision）体现；非沙箱无沙箱审计通道记录；均为 `source=policy`，不宣称 OS 审计/网络拒绝结构化事件（G3-B 口径不变）。
- 非沙箱/未注入 AuditSink 路径行为保持现状；全量 `internal/core`、`internal/sandbox` 单测通过。
