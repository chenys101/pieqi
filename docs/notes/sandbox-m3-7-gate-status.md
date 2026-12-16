# 沙箱 v5 M3-7：总门禁状态 / 阻塞项清单与验收证据索引

- 日期：2026-12-16
- 工作树/分支：`D:\code\go\pieqi-v5-m3-7-status2`（分支 `m3-7-status2`，基线 `05fc57c`；本地提交，未 push、未打 tag）
- 文档性质：**只汇总，不签通过**；不改测试/生产代码/配置默认；不替代各票验收记录。
- 口径依据：`docs/notes/sandbox-v5-impl-plan.md`（M3-7、M3-1～M3-6、A1/G3-B/G3-C/G4–G12 门表）、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m0-decisions.md` §14、`docs/notes/sandbox-m2-landing.md`、各已落地验收文档。
- 默认状态：`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`（`internal/config/config.go` 默认值；`config.example.yaml` 同）；本文档不改变默认。
- 2026-12-16 复核更新（纳入最新真实门/Authenticode/doctor 装配证据）：把下列证据纳入状态与边界说明：`docs/notes/sandbox-g3b1-network-deny-probe.md`（G3-B1 正式探针 `G3B1_OK`，`closed` 行为门）、`docs/notes/sandbox-m5-6-real-gate.md`（真实 srt-win/fs-helper/ACL/SecretDeny 端到端门通过 + 3 缺陷修复）、`docs/notes/sandbox-m5-4-real-probes.md`（doctor 真实 10 项探针显式门 10/10 pass）、`docs/notes/sandbox-m5-2b-real-probe.md`（真实 srt-sandbox 控制面 pipe DACL 拒绝）、`docs/notes/sandbox-m5-2b-control-pipe.md` §9（selftest 注入 provider/doctor 报告映射）、`docs/notes/sandbox-m5-3-authenticode.md`（只读 WinVerifyTrust 验证器）、`docs/notes/sandbox-m5-3-installer.md`（安装器前置与 dry-run）、`docs/notes/sandbox-m5-6-auto-lease.md`/`sandbox-m5-6-secret-deny-policy.md`/`sandbox-m5-6-provider-wiring.md`/`sandbox-m5-6-doctor-wiring.md`/`sandbox-m5-6-drill-runbook.md`（生产装配/配置/演练 dry-run）。**M3-7 总体仍 NOT PASSED / 不得签通过**（M5-0A 证书与发布流水线、M5-3 真实提权安装与 M5-6 真实演练、G7 sandboxd daemon/控制面/安装器端到端真机门、G11/G12 安装后 doctor/Reaper/崩溃对账真机闭环、G3-C 真实 opt-in 授权运行与覆盖率记录等均未闭）。

## 0. 结论摘要（不得代签）

**M3-7 总门禁结论：NOT PASSED / 不得签通过。**

- 已落地的自动化/隔离/临时真机证据只能说明「对应票已验收或部分验收」，**不等于上线通过**；沙箱功能不得据此启用。
- **G3-B 不得写成「已关闭为结构化事件」**：当前口径是 G3-B1 真机外连拒绝探针（阻断）+ G3-B2 工具层 `tool_best_effort` 归类（必须实现、不要求 OS 级证据）+ G3-B3 WFP 5157 仅 opt-in（默认不采集）；B2 结构化网络拒绝事件后移。M2-0 历史探针给出 `g3b_structured_event: false`；**G3-B1 已由正式真机外连拒绝探针 `G3B1_OK`（exit 0，host baseline 成立 + loopback 正向对照成功 + 沙箱 3 个 raw TCP `AccessDenied:10013` / 2 个 curl exit 7）关闭为行为门 `closed`**（见 §1、`docs/notes/sandbox-g3b1-network-deny-probe.md`），仍不提供 5157/结构化 OS 事件。
- **M5-6 真实门通过 ≠ 总门关闭**：真实 `srt-win`/`fs-helper`/ACL/`SecretDeny` 端到端门已过（覆盖租约物化、真实 fs-helper 子进程租约内写/租约外拒绝、沙箱 secret 读拒绝与宿主写拒绝、清理 `state=none`），但**不覆盖** sandboxd daemon/命名管道控制面、安装器/升级/回滚/repair、真实 doctor `controlplane.reachable`/`fshelper.reachable`/`network.outbound_denied` 生产启动、独立长存活 `DenyHolderPID`、真实 `~/.pieqi` 布局（见 `docs/notes/sandbox-m5-6-real-gate.md` §5）。
- **M5-4 真实 doctor 探针显式门 10/10 pass 仅为支撑证据**：不等于生产 `sandbox.enabled=true` 可运行；生产 daemon 未启动/未安装，`sandbox.control_plane_pipe` 默认空 fail-closed，`DoctorSelfTestProvider` 仅代码 seam，显式门使用测试 harness/同进程临时 pipe/临时 helper 进程，安装后活探与真实服务未验证。
- **G3-C 为 blocked/待用户授权**：配置校验、覆盖率审计记录语义、runbook 与只读 dry-run 脚本已准备，但真实 opt-in 运行（Advanced Audit/auditpol + SACL + 4656 Failure 采集/覆盖率记录）未执行，覆盖率未记录。
- **M3-7 不得代签**：本文档仅汇总状态与阻塞项，不签署任何上线批准；最终门禁与上线决定须由用户在全部阻断项关闭并复核证据后另行确认。

### 0.1 状态图例

| 状态 | 含义 |
|---|---|
| `closed` | 该门验收标准已有可复核证据满足（仍受残余风险约束，不等于上线通过） |
| `partial` | 有部分自动化/隔离/临时真机证据，但存在明确未覆盖边界或未闭环项，不构成整体关闭 |
| `open` | 缺少正式门验收证据（或仅有历史探针/代码骨架），尚未形成关闭依据 |
| `blocked` | 依赖外部授权/前置票/用户在场，当前不能执行 |

### 0.2 总览计数（按 §1/§2 明细）

- `closed`：G8、G10、G13、G3-B1（正式真机外连拒绝行为探针 `G3B1_OK`；不提供 5157/结构化事件）、G3-B2（均为对应门/子项口径下的自动化或真机通过，残余风险见明细）；支撑票骨架/spike/元数据范围：M5-0B（契约 spike）、M5-1（骨架）、M5-5（元数据范围）。
- `partial`：A1（M3-1）、G4、G9、G5、G6、G7、G11、G12、M3-6、G3-A；支撑票：M4-1、M4-2、M4-3、M5-2a、M5-2b、M5-4、M5-6。
- `open`：G3-B3（opt-in 未采集，不阻断但未执行）、M5-0A、M5-3（真实提权安装未执行；安装器前置与只读 Authenticode 验证器已实现，按 open/blocked 口径保留）。
- `blocked`：G3-C（待用户授权 + 提权串行真机）。
- **M3-7 总体：NOT PASSED / 不得签通过。**

## 1. 门禁状态表

> 说明：`closed`/`partial` 均不构成「上线通过」；「残余风险/阻断原因」列中的未闭环项均须在最终门禁前复核。

| Gate / 项 | 定义 | 证据路径或 commit | 状态 | 残余风险 / 阻断原因 |
|---|---|---|---|---|
| **A1（M3-1）** | 卡片三层等价性：in-lease 两模式卡片序列相同；out-of-lease 沙箱多一张强制人工卡；forbidden 两模式无卡直接拒（沙箱多 deny 记录） | `docs/notes/sandbox-m3-1-a1-card-equivalence.md`、`docs/notes/sandbox-m3-1-e2e.md`；Go 20 样本 `internal/core/m3_1_a1_card_equivalence_test.go`（`93f12b3`）；e2e `internal/a1fixture`、`internal/a1e2e`、`cmd/pieqi-a1-e2e`、`web/e2e/sandbox/a1-card-equivalence.spec.mjs`、`web/e2e/sandbox/run-a1.mjs`（`c482b17`） | **partial**（已验收但非上线通过） | Go 20 样本 × sandbox on/off 全 PASS（in-lease 8 / out-of-lease 6 / forbidden 6）；Playwright `sandbox-a1` 22/22 通过（20 样本 + 隔离/矩阵对账 + 仪表盘专项）。边界：`approve_session`/`approve_turn` 仅断言按钮存在/v1 集合，浏览器未实际点击其 scoped session；无并发多卡队列、超时拒绝、过期卡 `approve_same` 覆盖；e2e 使用 fake agent + LeaseSandbox/MemoryLeaseManager/MemoryAuditSink 测试替身，**非真实 srt-win ACL/OS 隔离证明**；on 模式任务在启动门后由 harness 标记 `SandboxMode`，未覆盖真实沙箱启动失败（G11）真机；`Sandbox.Grant` 扩租约未接线。 |
| **G4（M3-2 + 串行真机）** | 任务 A 无法修改任务 B 工作区/ref（工作区隔离通过；Git ref 仅检测/冻结，不阻断） | `docs/notes/sandbox-m3-2-g4-g8-g9.md`、`docs/notes/sandbox-m3-serial-gates.md`；`internal/sandbox/m3_2_g4_test.go`、`m3_2_g4_g9_windows_test.go`（`55e3b2e`）；`scripts/windows/g4-cross-task-probe.ps1`；真机 `G4_OK`（`93d62d3`） | **partial** | 真机 `g4_real_cross_task_isolation: true`（OS ACL/工作区范围）：workA 可写；workB 直接写、经 workA 内 junction 写 workB、覆盖既有文件、无 `--write-root` 写均 exit 1，workB 无 sandbox ACE。W2 ref 仅检测/冻结、不阻止修改；布局 C 共享 `.git/objects` 篡改与检查到 merge 的 TOCTOU 残余未消；真机未执行 ref 修改阻断探针；生产 `main` 接线/Reaper/崩溃恢复未由本探针关闭；不得用串行调度或混合模式互斥冒充 W2 证明。 |
| **G8（M3-2）** | Git 危险参数不能绕过分类器（`-c`/`--git-dir`/`--work-tree`/`-C`/`--exec-path` 等至少 `execute`，绝不 `read`/`edit`；`delete` 保持） | `docs/notes/sandbox-m3-2-g4-g8-g9.md` §2；`internal/agent/git_kind_m3_2_test.go`、`internal/agent/git_kind_test.go`（`55e3b2e`，修复 `internal/agent/git_kind.go` 的 `git fetch --upload-pack` 漏判） | **closed**（单测门） | 门表验收方式为单测；表驱动覆盖 `-c`/`--git-dir`/`--work-tree`/`-C`/`--exec-path`、`--upload-pack`/`--receive-pack`/`--exec` 等，普通只读仍 `read`；未执行真实 `git` 危险参数命令（非本门要求），未放宽安全语义。 |
| **G9（M3-2 + 串行真机）** | junction/reparse 替换不能扩大实际写授权；Resolve 拒绝 `..`/8.3/UNC/设备/ADS/保留名；祖先 reparse 未授权拒绝；Grant/Forbidden/他任务活跃租约按真实目标相交拒绝 | `docs/notes/sandbox-m3-2-g4-g8-g9.md` §3、`docs/notes/sandbox-m3-serial-gates.md` §4；`m3_2_g4_g9_windows_test.go`（`55e3b2e`）；`scripts/windows/g9-junction-probe.ps1`；真机 `G9_OK`（`93d62d3`） | **partial** | 真机 `g9_real_reparse_no_expand: true`（已构造路径范围）：junction 指向 outside/UNC/`\\?\`/大小写变体写均拒绝，指向授予根内目标正例成功，悬空/删除重建逐次重校验，outside 无 sandbox ACE。残余：8.3 短名因本机无别名记 **SKIP**（未构造）；TOCTOU（检查到操作锁外窗口/未并发压测）与硬链接残余（M2-11：多链接文件 `acl stamp` 拒绝、目录 deny 不覆盖目录外既有硬链接）未闭合；未覆盖多进程/生产 sandboxd 协调。 |
| **G5（M3-3 + 串行真机）** | Agent 无法调用管理 API：loopback 非认证边界，沙箱内无/错/跨安装/角色不匹配/hook token 调 `/api/admin/*`、`PATCH /api/settings` 等被拒且无副作用 | `docs/notes/sandbox-m3-3-g5-g6.md`、`docs/notes/sandbox-m3-serial-gates.md` §5；`internal/api/g5_acceptance_test.go`（`922a45f`）；`scripts/windows/g5-loopback-probe.ps1`、`g5-loopback-server.go`；真机 `G5_OK`（`93d62d3`） | **partial** | 自动化：9 类身份 × 21 个管理/设置/任务/凭据端点 httptest 全 401/403 且无副作用；正例 host:admin/认证人类凭据正常。真机 `g5_real_sandbox_loopback: true`：真实 `internal/api` 路由 + 真实 `internal/auth` 中间件 + 临时数据根 + `127.0.0.1:<随机>`（非 3000），沙箱内 7 次请求均 401/403、无副作用、env 无 `PIEQI_*`/admin token。边界：**非运行中 pieqi/3000/生产 main 装配**（`SetAuth`/监听收口/配置门/`sandbox.enabled=false` 未由本探针验证）；cookie 正例仅 httptest；真实远程凭据/完整部署形态未验。 |
| **G6（M3-3 + 串行自动化）** | Hook 无法伪造/跨任务注入/重放：hook token create-only，只允许 `create_request`；服务端只从 token 派生 `TaskID+Attempt`；无/错/跨任务/重放拒绝；resolve 只认宿主/人类凭据 | `docs/notes/sandbox-m3-3-g5-g6.md` §4、`docs/notes/sandbox-m3-serial-gates.md` §6；`internal/api/g6_acceptance_test.go`、`internal/core/hook_g6_acceptance_test.go`（`922a45f`）；定向 `go test ./internal/api ./internal/core -run 'TestG5|TestG6|TestHook|TestIntervene' -count=1`（`93d62d3`） | **partial**（自动化通过） | 自动化验收通过（缺/错/跨任务 token 401/403、重放 403、跨任务决策 409、pending 按 task/decision/attempt 隔离、hook token 不能 resolve/调管理 API、任务终态撤销后旧 token 401、请求体自报/伪造 attempt 被忽略、无副作用）。边界：**未在真实沙箱子进程内实发 `PIEQI_HOOK_TOKEN` / print 路径 hook 往返**（G6 无 srt-win 依赖，整合留最终真机门）；hook token 仅内存、无独立 per-token TTL/限流、`seen` 表随请求增长至终态清理、进程重启内存 token 丢失；仅 print 路径、ACP 不走 hook 由代码审计确认未新增 ACP 真机测试。 |
| **G7（M3-4，M3-4 代码 + 生产 provider 接线 + 真实 srt-win/fs-helper/ACL/SecretDeny 真机门）** | ACP/`hook_settings`/checkpoint-rewind/agent 私有配置/worktree 管理面等所有宿主代写入口统一经 Filesystem Service 同句柄授权；由独立 `fs-helper` 子进程以 per-Attempt 受限令牌执行 | `docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-host-write-inventory.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-6-real-gate.md`、`scripts/windows/m56-real-gate.ps1`；`internal/sandbox/fshelper_service.go`、`internal/core/sandbox_task_fs.go`、`internal/core/sandbox_m56_real_gate_windows_test.go`；`f0d9466`、`1e2b6df`、`66eec96`、`d867a60`、`b79b023`（含真实门暴露的 `SecretDenies` 透传/设备前缀/同路径 deny mask 3 项修复） | **partial（未整体关闭）** | 5 类写入口已接 `SandboxFSProvider → FsHelperService → fs-helper` 子进程，窄协议、helper 内同句柄校验、失败 fail-closed、不回退同进程/裸写；生产 `cmd/pieqi` 默认构造真实 fs-helper-backed provider（per-Attempt 受限令牌）；**真实 srt-win/fs-helper/ACL/SecretDeny 真机门通过**（`M56_GATE` 全部断言 PASS：真实 `SrtWinACLBackend` + `SecretDenyManager` + `LeaseApplyService` + `PersistentLeaseManager` + 临时构建 `pieqi-gate.exe fs-helper` 子进程 + 真实 `srt-win exec`；租约内写成功、租约外/穿越/junction 写拒绝无落盘、沙箱 secret 读失败、宿主 secret 写/删/改名拒绝 `secret_denied`、缺 helper/同进程回退/错 LeaseID/伪造 TaskID fail-closed；清理后 `persistent_grants.state=none`、`profile_grant.state=none`、helper 退出、临时目录删除）。**未关闭项**：sandboxd daemon 命名管道控制面/安装器/真实安装后控制面端到端真机门未执行；真实 `cmd/pieqi` 生产 `enabled=true` 启动（需 daemon/pipe/安装布局）未验证；独立长存活 `DenyHolderPID` 服务未接线（当前同进程/复用 holder，门内同 PID 作 session+deny holder）；真实提权/低完整性/受限账户环境与 `PIEQI_SANDBOX_*` 部署布局未复验；`DenyHolderPID`/显式 deny-read/deny-write 与 fs-helper 组合的真实跨进程 holder 语义仍待复验；`DenyHolderPID` 同 holder 下清理顺序先 `forget` 再 `restore` 已验证，但生产独立 holder 的 `acl restore` 并发/失败语义未真机验证；不宣称任务级秘密隔离（所有沙箱共享 `srt-sandbox` SID）。 |
| **G10（M3-5 + 修复 + 串行回归）** | Grant 撤销后权限实际失效（persistent write root 撤销/会话 grant/deny-read 生命周期） | `docs/notes/sandbox-m3-5-g10-g11-g12.md`（历史失败记录）、`docs/notes/sandbox-m3-5-g10-fix.md`、`docs/notes/sandbox-m3-serial-gates.md` §1；修复 `c0d962b`；`scripts/windows/g10-revoke-probe.ps1`；单测 `internal/sandbox/g10_acl_revoke_test.go`；真机 `G10_OK`（`c0d962b`/`93d62d3` 复测） | **closed**（真机门通过；残余风险保留） | persistent write root 撤销改用 `acl forget --json <path>`（walk tree 清 capability/group ACE），adapter 按 `(principal,path)` 引用计数只在最后 claim 释放时 forget；真机 `G10_OK`：forget 后带/不带 `--write-root` 写均拒绝、无 sandbox ACE、双 holder 不误伤/最终清理 `persistent_grants.state=none`/`profile_grant.state=none`、deny-read stamp/restore 回归。残余：多 holder 引用计数仅在单 pieqi 进程内（多进程 broker 需 M5 跨进程协调）；adapter 追踪表为内存态，崩溃孤儿回收依赖 M5 Reaper/Reconcile；会话级 grant 在沙箱新建子文件上的残留继承 ACE 是 srt-win 0.0.1 限制（规避：写授权只用 persistent root + forget）；read 撤销整 holder revoke 后重授剩余路径，并发/性能待 M5 复核；`ListPrincipals`/`RevokePrincipal` 只覆盖本 adapter 追踪的 allow claim。 |
| **G11（M3-5 + M5-6 接线）** | 初始化失败不能静默降级：缺 srt-win/初始化失败不启动；无自动 fallback | `docs/notes/sandbox-m3-5-g10-g11-g12.md` §2、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-auto-lease.md`、`docs/notes/sandbox-m5-6-secret-deny-policy.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`；`b9ab693`（provider 初始化门）、`c88d1c9`（M5-6 生产启动装配）、`f413b88`（自动 LeasePlan 物化）、`09c23a0`（生产 SecretDenyPolicy 来源）、`d867a60`（真实 ACL/fs-helper provider 接线）、`b56f2b9`（真实 doctor 探针）、`8acbacf`（doctor 配置注入/启动收口）；测试 `cmd/pieqi/sandbox_wiring*_test.go`、`internal/core/sandbox_*test.go`、`sandboxd/...` | **partial** | 配置层：默认 `false`，`on_failure`（含 `fallback`/未知值）加载期告警忽略、模板无该字段；缺 provider 时 print/ACP 启动前返回结构化 `SandboxInitError` 并 `failTask`（不调用 agent/不 Approve/不写 settings/不建私有目录）。M5-6 已落生产装配：`AssembleSandboxRuntime`（审计目录/`AuditStore`/`sandbox_leases` 对账/doctor 10 项真实探针/Reaper/provider/任务前重验/终态回收）、自动生成并物化 LeasePlan（secret deny → allow ACL/lease → provider/agent，单 revision 原子持久化）、生产 `SecretDenyPolicy` 配置来源（`sandbox.secret_deny` + 宿主私有基线）、默认真实 `SrtWinACLBackend` 与真实 fs-helper provider、真实 doctor 探针配置映射（fs-helper 路径/pipe/srt-win/SID/holder）+ `EnsureFreshForStartup` 强制活探；缺配置/非法/探针失败一律结构化 fail-closed、不建 `sandbox/`。**未闭环**：真实 sandboxd daemon 未安装/未启动、无宿主启动点生成/注入控制面管道（`sandbox.control_plane_pipe` 默认空 → `sandbox_doctor_config_invalid`；无 env 配置 → `enabled=true` 真实启动仍 fail-closed 拒绝，不伪造）；真实安装后 doctor 活探/真实 `~/.pieqi` 布局/真实任务启动与失败分类未真机验证；独立长存活 `DenyHolderPID` 服务未接线；真实 `PIEQI_SANDBOX_*` 生产启用未验证。 |
| **G12（M3-5 + M5-6 接线）** | 任务结束后 ACL、进程、临时凭据正确清理（含崩溃重启后 reaper/对账） | `docs/notes/sandbox-m3-5-g10-g11-g12.md` §4、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-drill-runbook.md`、`docs/notes/sandbox-m5-6-real-gate.md`；`internal/sandbox/reaper.go`、`lease_persist.go`、`lease_reconcile.go`、`m5_6_drill_test.go`（`c88d1c9`、`5e9d1c8`、`b79b023`） | **partial** | 真机显式序列通过：`revoke`→`restore`→`forget` 后写拒绝、icacls 无 sandbox ACE、状态 none、临时目录删除；exec 子进程树随 job 回收（子进程已启动写 started，4s 后 late marker 未生成、PID 不存活）；沙箱 env 无 `PIEQI_*`/宿主秘密；代码层受限令牌为内核句柄、helper Close/`releaseSandboxFS` 终态回收测试通过。M5-6 已落 `sandbox_leases` SQLite 持久化/启动对账、`Reaper.Reconcile` 孤儿租约/Attempt 回收与终态回收钩子（可注入测试）；真实门 `CleanupTask` 关闭真实 helper、`acl forget` 先于 `acl restore`、`state=none` 且临时目录删除。**未闭环**：生产 Reaper/Reconcile/崩溃重启清理未真实接线/真机演练（drill 仅 fake/dry-run；真实提权安装/升级/回滚/崩溃重启场景未执行）；真实 sandboxd daemon/安装器未验；真实 ACL-SID reaper/跨进程协调/独立长存活 deny holder 未验；崩溃场景不能宣称已关闭。 |
| **M3-6（混合模式/git 隔离/W2）** | 同仓混合模式互斥；宿主 git 最小硬化/隔离配置；Git 卫生检查；W2 best_effort 检测与冻结 | `docs/notes/sandbox-m3-6-mixed-git-w2.md`；`internal/core/sandbox_mixed.go`、`host_git.go`、`sandbox_hygiene.go` 等（`65b70bf`）；定向 `go test ./internal/core ./internal/sandbox ./internal/config -run 'Sandbox|GitHygiene|HostGit|W2|Mixed|...'` 通过 | **partial** | 混合模式互斥（结构化 `sandbox_mixed_mode_conflict`，对称拒绝/planned skip/同模式异仓放行）、宿主 git 隔离（`-c`/空 hooksPath/关闭 maintenance/gc/merge-checkout 临时空 global/system 配置/refspec 收紧）、卫生检查新建 worktree 前预检、W2 快照/执行期检查/merge 前冻结/审计测试通过。**残余**：W2 仅 `enforcement=best_effort`、`guarantee=not_provided`，布局 C 共享 `.git/objects` 篡改/检查到 merge TOCTOU 未消；TaskRunner 未启动常驻周期 ticker；工作区改动不在 W2 检测范围；Git 卫生检查不含未跟踪文件/合并冲突；**宿主 `git worktree add` 未隔离 global/system config**（跨分支残留，仅靠新建前卫生预检）；M6 布局 D 未决/未开始；不宣称 W2 强隔离关闭。 |
| **G3-A（支撑项）** | Check/Grant/结构化事件 + 独立审计存储 | `docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`；`internal/sandbox/audit*.go`、`internal/core/sandbox_events.go`（`e9f75dd`、`c88d1c9`） | **partial** | G3-A `tool_invocation`/`permission_evaluation`/`permission_decision` 同步落库，写失败 fail-closed（不 Approve、立即 Deny、结构化 `audit_write_failed`）；SQLite WAL `synchronous=FULL`、单写者锁、迁移/查询/ack/清理/导出/脱敏测试通过。**未闭环/边界**：轻量单写者 SQLite，**非不可篡改/合规不可抵赖审计**（宿主可改库）；生产 `AuditStore` 仅在 `sandbox.enabled=true` 启动装配代码路径（默认 false；真实启用未验，见 G11）；保留期定时维护/健康 API/消费者 seq 缺口检测未接线；`dataRoot` symlink/同步盘风险靠部署约束；异步队列崩溃可能丢失（计数/健康可见）；G3-A 事件不等于权威 OS 拒绝证据。 |
| **G3-B1（网络外连拒绝阻断门）** | 真机外连拒绝探针：沙箱内默认外连必须被拒绝（行为探针即可，不要求 OS 结构化事件） | `docs/notes/sandbox-g3b1-network-deny-probe.md`、`scripts/windows/g3b1-network-deny-probe.ps1`（2026-12-16，`G3B1_OK` exit 0）；历史证据：`docs/notes/sandbox-m2-0-spike-result.md` §5（`964ea68`，`AccessDenied:10013`、`g3b_structured_event: false`）；`docs/notes/sandbox-g13-negative-probe.md` §6 | **closed**（真机行为门；不宣称结构化事件） | 正式真机探针结果：host control `host_baseline=True`（`8.8.8.8:53`、`223.5.5.5:53` raw TCP OK，https/http `example.com` curl exit 0/HTTP 200；`1.1.1.1:443` 宿主超时）；沙箱身份 `cys\srt-sandbox`（whoami exit 0）；临时 loopback 正向对照成功（`127.0.0.1:60880` 非 3000，沙箱 curl exit 0 返回 `G3B1_LOOPBACK_OK`）；沙箱对外 5/5 尝试失败（3 个 raw TCP `AccessDenied:10013`，2 个 curl exit 7 `http_code=000`）；清理后 `persistent_grants.state=none`/`profile_grant.state=none`、临时目录删除。残余/边界：仅外连拒绝行为探针，**不提供 5157/结构化 OS 事件**，不得宣称 `windows_wfp_audit`/`network_proxy`/`windows_audit` 权威事件；拒绝形态可为 AccessDenied/超时/DNS/curl 连接失败，仅作 `tool_best_effort`；依赖本机外网基线（宿主无基线记 INCONCLUSIVE）；G3-B3 opt-in 不变；doctor 必需探针 `network.outbound_denied` 真实适配器已实现（M5-4 `real_network.go`，显式门 10/10 pass 支撑证据；`denial_source=tool_best_effort`），但生产 `enabled=true` 启动仍需 daemon/pipe/真实部署配置且未真机验证。 |
| **G3-B2（工具层归类）** | `tool_best_effort` 归类必须实现（不要求 OS 级证据）；永不伪装为权威 OS 事件 | `docs/notes/sandbox-m2-12-audit.md` §8；`internal/sandbox/audit_classify.go`、`internal/core/sandbox_events.go`（`e9f75dd`）；`internal/sandbox/audit_classify_test.go`、`internal/core/sandbox_events_m2_12_test.go` | **closed**（自动化） | 识别 `AccessDenied:10013`、curl/WinHTTP/access denied、srt-win stderr 等，统一 `denial_source=tool_best_effort`、`event_type=tool_denial`，`authoritative_os=false`；永不产出 `windows_audit`/`network_proxy`/`windows_wfp_audit`；payload 脱敏（命令/stderr 仅摘要）。残余：工具层 best_effort 可能误报/漏报、无 OS 证据、无跨任务归属证明；不替代 G3-B1；`TaskRunner` 归类仅在沙箱任务且注入 sink 时调用，真实沙箱启用未真机。 |
| **G3-B3（WFP 5157 opt-in）** | WFP 事件 5157 仅 opt-in 诊断/补充，不阻断、不作覆盖率保证，不得作为 G3-B1/B2 前置 | `docs/notes/sandbox-m2-12-audit.md` §8；`WFP5157EventID=5157`/`AuditEventTypeWFP5157OptIn` 仅预留枚举，默认路径不采集/不发射 | **open（opt-in 未执行，不阻断）** | 默认不采集；未执行任何 5157 opt-in 采集/诊断；无 5157 不代表网络未被拒绝，有 5157 也不代表能归属 `TaskID`/`Attempt`。 |
| **G3-C（opt-in 覆盖率）** | Advanced Audit + SACL + 4656 Failure；`sandbox.g3c_audit.enabled=false` 默认；启用写覆盖率审计（不阻断） | `docs/notes/sandbox-g3c-optin-runbook.md`、`scripts/windows/g3c-optin-audit.ps1`、`internal/config/config.go` 配置校验、`internal/sandbox/g3c_audit.go` 等（`3ecf067`）；生产 `AuditStore` 装配见 `docs/notes/sandbox-m5-6-prod-wiring.md` | **blocked（待用户授权）** | 准备完成：配置校验（默认 false、未知字段/类型错误告警忽略/强制 false）、`g3c_coverage` 审计记录语义/脱敏/统计/非阻断健康告警、runbook、纯 ASCII 只读 dry-run 脚本（无 apply/commit 开关）。**真实 opt-in 运行未执行**：未改 auditpol/Advanced Audit、未写 SACL、未采集 4656 Failure、未启用隔离配置运行诊断、覆盖率未记录；生产 `AuditStore` 在 `sandbox.enabled=true` 装配代码路径已接线（M5-6），但 G3-C 覆盖率/4656 采集真实接线与真实启用需确认（默认 `sandbox.enabled=false`，不得在运行中服务热改）；需用户明确授权 + 提权串行真机执行（见 §3/runbook）。 |
| **G13（管理面负探针）** | 沙箱内不能管理 srt-win（`g13_sandbox_can_manage_srt: false`） | `docs/notes/sandbox-g13-negative-probe.md`、`scripts/windows/g13-negative-probe.ps1`；真机 `G13_OK`（`f6227b8`；`93d62d3` 回归） | **closed**（升级/重装须复跑） | 沙箱内 `status`/`user status`/`acl grant|stamp|revoke|forget`/嵌套 `exec`/写 `ProgramData` 均失败，仅 `--help` 成功；未授权 `secret2` 可读基线为 warning（未授权≠不可读，deny-read 需显式 `--deny-read`/`acl stamp`）。升级/重装、账户/ACL/安装版本/WFP/profile/grant 状态变化后必须复跑负探针；`srt-win.exe` 可读可执行残留面（仅 help 成功，建议可选 deny RX，非阻断）。 |

## 2. 支撑票（M4/M5）状态（与上线阻断相关）

| 票 / 项 | 证据路径或 commit | 状态 | 残余风险 / 阻断原因 |
|---|---|---|---|
| **M4-1** Attempt 正式化 + Attempt+1 | `docs/notes/sandbox-m4-1-attempt.md`；`3ee5761` | **partial**（已实现/定向测试通过） | 创建/复制/幂等/鉴权/租约绑定/事件审计测试通过；API 缺省 `start=true` 的真实 agent 自动启动未在本批执行；前端仅类型检查+jsdom 单测；未跑 e2e/真机。 |
| **M4-2** 跨 Attempt 不继承 + 根拒绝 | `docs/notes/sandbox-m4-2-cross-attempt.md`；`26bd290` | **partial** | `AttemptRegistry` + 租约/ACL/秘密 holder/TaskFilesystem/FilesystemService/fs-helper/hook token/scoped session 的 `(LogicalTaskID, TaskID, Attempt)` 绑定与跨 Attempt 根拒绝负探针测试通过；**真实 srt-win 跨 Attempt 根拒绝真机探针未执行**；生产 `sandbox_leases` 持久化/重启对账由 M5-6 代码接线并在 M5-6 真实门覆盖同 Attempt 清理与回收（`b79b023`），但真实多 Attempt 重启对账未真机；fs-helper 子进程部署接线/跨进程对账仍未全。 |
| **M4-3** 降级确认 UI + 无沙箱徽标 + FailureClass | `docs/notes/sandbox-m4-3-downgrade-ui.md`；`2b891e4` | **partial** | 后端定向测试 + 前端 `vue-tsc`/vitest 通过；未跑 `web/e2e`/真机视觉尺寸验收；无自动 fallback；旧 `approve_turn/approve_session` v1 保留、v2 待定。 |
| **M5-0A** 签名与发布流程 | **无 `sandbox-m5-0a*` 文档/实现**；`docs/notes/sandbox-m5-3-authenticode.md`、`docs/notes/sandbox-m5-6-drill-runbook.md` 将其列为阻塞前置 | **open / blocked** | Authenticode 证书采购、真实自产 payload 签名、发布者 pin/哈希签发流水线、离线 bundle 签名/发布哈希未落地；只读 WinVerifyTrust 验证器已实现但无自产已签名 payload 正例；阻塞 M5-3 真实提权安装与 M5-6 真实演练。 |
| **M5-0B** sandboxd 契约 spike | `docs/notes/sandbox-m5-0b-contract-spike.md`；`2f404ec` | **closed**（spike） | 仅契约/原型/测试；不承载真实 daemon/ACL/管道/安装器；不得据此宣称 G7/G9/秘密隔离关闭。 |
| **M5-1** sandboxd 独立 module 骨架 | `docs/notes/sandbox-m5-1-module.md`；`9e7f081` | **closed**（骨架） | 独立 module/contract/TTL 整秒/revision 握手/digest 冲突测试通过；`cmd/sandboxd` 仅 `-version`/`-capabilities` 占位，无 daemon/安装器/真实 ACL；Forbidden/SecretDenies/Reparse 不下发；无 tag。 |
| **M5-2a** 每用户后台进程生命周期 | `docs/notes/sandbox-m5-2a-lifecycle.md`；`dedeaa9` | **partial** | 状态机/显式同意门/自启抽象/单实例锁/陈旧 PID/损坏隔离/升级回滚 drain/无 LocalSystem 校验与 fake 测试通过；真实自启注册/卸载、Windows 真实 provider 仍为禁用占位（M5-3）；状态文件真实 ACL 收紧待 M5-3；真实 sandboxd 后台进程启动点仍未接线。 |
| **M5-2b** 命名管道控制面 | `docs/notes/sandbox-m5-2b-control-pipe.md`（含 §9 controlpipe selftest 注入 provider/doctor 适配子包）、`docs/notes/sandbox-m5-2b-real-probe.md`；`74c18f7`、`5e17737`、`be5abf9`、`9dec16e` | **partial** | 控制面原型/DACL/对端令牌/严格协议/hello/LeasePlan 握手测试通过；**真实 `srt-sandbox` 连接控制管道被 DACL 拒绝**（`UnauthorizedAccessException`/`0x80070005`，服务端 `ActiveConnections=0`），当前用户 hello 正例通过，沙箱阳性对照通过；`selftest` 已接注入 provider（doctor report 映射适配器下沉子包），provider 未注入保持 `selftest_unavailable` fail-closed；**非真实 daemon/生命周期/安装器接线**，生产尚未构造 `controlpipe.Server` 或真实 doctor 组装；PID 复用残余窗口；真实沙箱令牌 `PeerInspector` 路径仅在 CreateFile 前 DACL 拒绝未触达（注入单测覆盖）；`SandboxRuntime.DoctorSelfTestProvider` 仅代码 seam；未放宽 DACL。 |
| **M5-3** 一次性提权 installer | `docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-m5-3-authenticode.md`、`scripts/windows/m5-3-installer.ps1`；`1c96cf8`、`05fc57c`；`sandboxd/cmd/sandboxd` 仍占位 | **open / blocked**（前置实现/只读验证器已落；真实提权安装未执行） | 安装器核心模型（离线 bundle manifest/SHA-256、`AuthenticodeVerifier` fake/真实 `WinVerifyTrust` 只读实现、发布者 pin/证书链/过期/撤销/降级 fail-closed、安装/升级 drain 超时 abort/显式回滚/repair/卸载幂等、per-user 布局/ACL 计划、ACL-SID/secret-holder reaper、审计脱敏）与只读 dry-run 脚本测试通过；真实 `OSAdapter`/`ElevationChecker`/自启/进程控制仍为 fake/禁用占位，无 install 子命令 CLI 接线；真实 Authenticode 证书签名正例待 M5-0A（无自产签名 payload）；一次性 UAC 提权安装/升级/回滚/repair/卸载与真实 ACL/SID/账户/服务/计划任务物化均未实现/未执行；阻塞 M5-6 真实演练与上线。 |
| **M5-4** 健康 doctor 活探 | `docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-4-real-probes.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`；`d9f1260`（竞态修复 `a5167f6`）、`b56f2b9`、`8acbacf` | **partial**（真实探针显式门 10/10 pass 为支撑证据） | fake 单测（正反探针/缓存/时钟回拨/审计脱敏/敏感端口告警）通过；`RealWindowsProbes` 已补齐为 10 项（原 7 项 srt-win 探针 + `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 真实适配器）；显式门 `PIEQI_M5_4_RUN_REAL_PROBE=1` 实跑 **10/10 必需 pass、`health=healthy`**、清理 `state=none`、临时目录删除（`network.outbound_denied` 恒 `denial_source=tool_best_effort`，只留行为证据不产出 5157/权威 OS 事件）。生产装配已注入全部 10 项真实探针配置并在启动前 `EnsureFreshForStartup` 强制活探；缺配置/失败 fail-closed。**仍未闭**：生产 sandboxd daemon 未安装/未启动，无托管控制面 pipe 供 `controlplane.reachable` dial；显式门使用测试 harness（同进程临时 controlpipe server、测试二进制自执行 fs-helper 握手、临时 srt-win exec 夹具），非安装布局/真实 `pieqi fs-helper` 常驻/真实 daemon 活探；`cmd/sandboxd` 未接 doctor/selftest 宿主启动；生产 `enabled=true` 真实环境启动未验证；`DoctorSelfTestProvider` 仅代码 seam。 |
| **M5-5** 任务元数据版本记录 | `docs/notes/sandbox-m5-5-meta-version.md`；`15300c6` | **closed**（元数据范围） | Task `version_meta`（contract/backend/payload hash/policy/parser）创建/Attempt+1 固化、Update 冻结、旧数据懒回填、API 可读、单测通过；真实 sandboxd handshake 写入/版本发布/前端展示未做。 |
| **M5-6** 生产启动装配 + 演练 + 真实门 | `docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-drill-runbook.md`、`docs/notes/sandbox-m5-6-auto-lease.md`、`docs/notes/sandbox-m5-6-secret-deny-policy.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`、`docs/notes/sandbox-m5-6-real-gate.md`、`scripts/windows/m5-6-drill.ps1`、`scripts/windows/m56-real-gate.ps1`；`c88d1c9`、`5e9d1c8`、`f413b88`、`09c23a0`、`d867a60`、`b56f2b9`、`8acbacf`、`b79b023` | **partial** | 生产装配代码（`AssembleSandboxRuntime`、`PersistentLeaseManager`/启动对账、AuditStore/doctor/Reaper/AttemptRegistry/终态回收/任务前重验、自动 LeasePlan 生成与单 revision 物化、`SecretDenyPolicy` 生产来源、真实 ACL backend/fs-helper provider、doctor 10 项真实探针配置注入与 `EnsureFreshForStartup`，默认 `enabled=false` 无副作用，失败 fail-closed）与 fake 演练 harness/dry-run 脚本测试通过；**真实 srt-win/fs-helper/ACL/SecretDeny 端到端真机门通过**（`M56_GATE` 全部断言 PASS，真实 `SrtWinACLBackend`+`SecretDenyManager`+`LeaseApplyService/PersistentLeaseManager`+真实 fs-helper 子进程+srt-win exec；修复 fs-helper 宿主写路径 SecretDenies 接线、srtWinPathKey 设备前缀、同路径 read/write deny mask 覆盖 3 缺陷；清理 none/helper 退出/临时目录删除）。**未闭环**：真实提权演练未执行（依赖 M5-0A 签名 + M5-3 真实提权 installer + 用户在场 UAC）；真实 `sandboxd` daemon/控制面命名管道/安装器/真实安装布局未接线；真实 doctor `controlplane.reachable`（无 daemon pipe）与 `fshelper.reachable` 在安装后的真实环境未验证；独立长存活 `DenyHolderPID` 未接线；`sandboxd-lifecycle`/`doctor`/`reconcile`/installer CLI 仍为计划占位；真实 `enabled=true` 生产启动/崩溃对账真机闭环未验；真实门使用同测试 PID 作 session+deny holder，不宣称任务级秘密隔离。 |

### 2.1 「已完成但仍有边界」的证据说明（不得据此关闭总门）

| 已有证据 | 覆盖/结论 | 不覆盖/边界（不得外推） |
|---|---|---|
| **G3-B1 正式真机探针**（`d47886d`；`G3B1_OK` exit 0） | 沙箱身份 `cys\srt-sandbox`；host baseline 成立；loopback 正向对照成功；沙箱外连 5/5 被拒（raw TCP `AccessDenied:10013` / curl exit 7）；清理 `state=none`、临时目录删除 | 仅**外连拒绝行为探针**：不提供 WFP 5157/结构化 OS 事件，不宣称 `windows_wfp_audit`/`windows_audit`/`network_proxy`；依赖本机外网基线；拒绝形态可为 AccessDenied/超时/DNS/curl 失败，仅作 `tool_best_effort`；不替代 G3-A/G3-B2/G3-C；doctor `network.outbound_denied` 适配器虽同口径通过显式门，但生产启用仍未验。 |
| **M5-6 真实 srt-win/fs-helper/ACL/SecretDeny 真机门**（`b79b023`；`docs/notes/sandbox-m5-6-real-gate.md`） | 真实组件端到端：多硬链接 fail-closed 预检；真实 `SecretDenyManager`/`LeaseApplyService`/`PersistentLeaseManager`/`AssembleSandboxRuntime` + `SrtWinACLBackend` 真实 `acl stamp`/`acl grant --persistent`（stamp 先于 grant）；`sandbox_leases` revision=1 持久化；真实 `pieqi-gate.exe fs-helper` 子进程（受限令牌）租约内写成功；租约外/穿越/rename/junction 写拒绝无落盘；沙箱 `srt-win exec` 读工作区/读根成功、读 secret 失败（exit=1 无明文）；宿主 secret 覆盖/删/改名被拒 `secret_denied`；缺 helper/同进程回退/错 LeaseID/伪造 TaskID fail-closed；清理 `forget` 先于 `restore`、helper 退出、状态 none、临时目录删除；真实门暴露 3 缺陷修复并回归 | 覆盖 **fs-helper/ACL/SecretDeny**，**不替代安装器/daemon 门**：未覆盖 sandboxd daemon/命名管道控制面/安装/升级/回滚/repair；未覆盖经安装布局的真实 `pieqi fs-helper` 常驻与控制面 pipe；未覆盖独立长存活 `DenyHolderPID`（门内同 PID 作 session+deny holder）；未覆盖真实 doctor `controlplane.reachable`/`fshelper.reachable` 生产启动；未验证真实 `~/.pieqi` 路径与权限；无 `sandbox.enabled=true` 生产主服务启动/任务分类验证；不宣称任务级秘密隔离（所有沙箱共享 `srt-sandbox` SID；fs-helper 协议不传 SecretDenies，由宿主预检+OS deny ACE 兜底）。 |
| **M5-4 真实 doctor 探针显式门**（`b56f2b9`；`docs/notes/sandbox-m5-4-real-probes.md`） | `PIEQI_M5_4_RUN_REAL_PROBE=1` 显式门实跑 10/10 必需项 pass、`health=healthy`；`network.outbound_denied` host baseline + loopback 对照 + 沙箱外连 4/4 失败（`tool_best_effort`）；`fshelper.reachable` 本地子进程协议握手 `protocol_version=1`；`controlplane.reachable` 同进程临时 controlpipe server 当前用户 Dial 可达；清理状态 none/临时目录删除 | 显式门 **10/10 pass 不等于生产 `enabled=true` 可运行**：生产 daemon 未启动/未安装；显式门为测试 harness（临时 controlpipe server、测试二进制自执行 fs-helper、临时 srt-win 夹具），不是安装后真实服务；`pieqi fs-helper` 常驻/管道宿主启动点未接线；生产配置缺 `sandbox.control_plane_pipe`/fs-helper 时仍 fail-closed；真实探针不采集/不宣称 5157 或权威 OS 事件；host baseline 依赖本机外网。 |
| **M5-2b 真实控制面拒绝探针 + selftest**（`5e17737`、`docs/notes/sandbox-m5-2b-real-probe.md`；`be5abf9`/`9dec16e`、`sandbox-m5-2b-control-pipe.md` §9） | 真实 `srt-sandbox` 经 `srt-win exec` 连接真实控制面 pipe 被 DACL 拒绝（`UnauthorizedAccessException`/`0x80070005`，`ActiveConnections=0`）；当前用户 Dial+hello 成功；沙箱 `cmd /c echo` 阳性对照成功；清理 none；`selftest` 接注入 provider 与 doctor report 映射子包，未注入 fail-closed | 非 daemon/安装器/生命周期接线；真实沙箱在 CreateFile 即被 DACL 拒绝，未触达真实服务端 `PeerInspector` 令牌路径（注入单测覆盖）；PID 复用窗口残余；`selftest` 仅注入 provider/内存报告，未接真实 doctor 组装/真实探针/daemon 宿主；生产无 `controlpipe.Server` 启动点。 |
| **M5-3 Authenticode 只读验证器 + 安装器前置**（`05fc57c`、`1c96cf8`；`docs/notes/sandbox-m5-3-authenticode.md`、`sandbox-m5-3-installer.md`） | `RealAuthenticodeVerifier` 升级为 Windows 原生只读 `WinVerifyTrust`（cache-only 离线撤销、subject/SHA-1 缩略图/有效期提取、过期/链/撤销/哈希/未知码 fail-closed、非 Windows stub）；缺失/空/坏 PE/截断/取消 fail-closed；本机已安装内嵌签名 PE 只读正例提取成功、错误 publisher pin 被拒；catalog-only（notepad）按 unsigned 拒绝；安装器 fake 模型/回滚/repair/reaper/dry-run 通过 | **未签正例待证书**：无 M5-0A 真实发布证书，无法对自产 `sandboxd`/安装器 exe 做真实签名正例与真实 subject/thumbprint pin 验证；无签名/发布流水线/离线 bundle 签名哈希工件；`OSAdapter`/`ElevationChecker`/真实自启/进程控制仍 fake/禁用占位；真实提权 UAC 安装/升级/回滚/repair/卸载未实现/未执行；WFP/沙箱账户/srt-win 安装未在安装器内物化；dry-run 脚本仅只读计划。 |
| **M5-6 生产配置/装配接线**（`f413b88`、`09c23a0`、`d867a60`、`8acbacf`；对应 auto-lease/secret-deny-policy/provider-wiring/doctor-wiring 文档） | 自动 LeasePlan 生成与单 revision 物化（secret deny → allow ACL/lease → provider/agent）；`sandbox.secret_deny` + 宿主基线策略构建并注入；默认真实 `SrtWinACLBackend`/真实 fs-helper provider、10 项真实 doctor 探针配置映射与启动前强制活探；缺配置/非法/探针失败结构化 fail-closed，`enabled=false` 无副作用 | 仅代码 seam/注入 fake/临时目录测试；真实 `enabled=true` 生产启动仍依赖未安装的 daemon/控制面 pipe/安装后布局与 `PIEQI_SANDBOX_*` 环境；缺 `control_plane_pipe` 仍 `sandbox_doctor_config_invalid` fail-closed；真实 `~/.pieqi` 权限/凭据路径/真实任务启动/独立 `DenyHolderPID`/崩溃对账未真机验证；不宣称 M5-6 真实演练通过。 |
| **M5-6 演练 runbook / fake harness**（`5e9d1c8`、`docs/notes/sandbox-m5-6-drill-runbook.md`） | 13 场景矩阵 fake harness 通过（安装/同意/自启/doctor/升级/回滚/repair/卸载/崩溃状态/孤儿租约对账/版本一致）；dry-run 脚本只读计划，`CHANGES_APPLIED=none`，`-PrintCommands` 仅打印 | 真实提权演练未执行（需 M5-0A + M5-3 + 用户在场 UAC）；`sandboxd-lifecycle`/`doctor`/`reconcile`/installer CLI 为计划占位；fake OS/自启/进程；真实状态文件 ACL 收紧/真实崩溃重启对账未执行；不得把 dry-run 当真实演练结果。 |

## 3. G3-C 授权与运行前置检查清单（待用户授权）

依据：`docs/notes/sandbox-g3c-optin-runbook.md`（runbook，含精确只读/需授权命令清单）、`scripts/windows/g3c-optin-audit.ps1`（只读 dry-run，`3ecf067`）。**当前状态：blocked；以下全部为未勾选/待执行项。** 可参考 `docs/notes/sandbox-m5-6-drill-runbook.md` 的只读 dry-run/授权模式（仅参考流程，不执行任何演练/变更）。

- [ ] **用户明确授权**：修改系统审计策略（Advanced Audit/auditpol）与目标目录 SACL、读取 Security 日志属系统级变更，须逐项获得用户明确授权；**提权串行真机执行**，不并发、不在运行中 pieqi 上热改。
- [ ] **提权会话**：管理员/提权会话（`auditpol /set`、SACL 读写、Security 日志读取需提权/`SeSecurityPrivilege`）。
- [ ] **隔离配置与接线确认**：仅在隔离配置中把 `sandbox.g3c_audit.enabled` 设为 `true`；确认生产 `AuditStore` 打开/注入与 G3-C 覆盖率采集/4656 采集接线已具备（M5-6 已在 `sandbox.enabled=true` 装配路径接线 `AuditStore`，但 `sandbox.enabled=false` 默认且真实启用/daemon/安装后布局未验；不得在运行中服务热改）；`sandbox.enabled` 保持默认 `false`（除非另行授权）。
- [ ] **基线捕获**：变更前保存 `auditpol /get /category:"Object Access"`、File System（`{0CCE921D-...}`）、Handle Manipulation（`{0CCE9223-...}`）原始输出用于精确回滚。
- [ ] **日志容量与隐私评估**：检查 Security 日志最大大小/记录数/覆盖模式与 4656 事件量；只做计数/覆盖率诊断，不把原始 4656 内容/敏感路径写入 `sandbox_audit_events`；探针只指向隔离临时目录（不指向真实秘密/用户目录/整盘）。
- [ ] **只读 dry-run**：先运行 `scripts/windows/g3c-optin-audit.ps1`（PowerShell 5.1 只读，不读真实 `~/.pieqi`）；按需传 `-ConfigPath <isolated-config.yaml> -TargetPath <isolated-temp-dir>`；`-PrintCommands` 仅打印变更/回滚命令，不执行。
- [ ] **串行真机执行（授权后，按 `sandbox-g3c-optin-runbook.md` §5/§6）**：
  1. 捕获基线（上）；
  2. 启用目标子类 Failure 审计（`auditpol /set /subcategory:"File System" /success:disable /failure:enable` 与 Handle Manipulation 同理；仅在授权后）；
  3. 仅在隔离临时探针目录添加 Failure SACL（`Get-Acl -Audit` + `FileSystemAuditRule('Everyone','FullControl','Failure','None')` + `Set-Acl`）；
  4. 触发已知失败句柄打开，只读检查 4656 Failure 事件出现/计数（`Get-WinEvent` 只看计数/元数据，不落原始敏感内容）；
  5. 以隔离配置（`sandbox.g3c_audit.enabled=true`）运行诊断，确认 `sandbox_audit_events` 出现 `g3c_coverage` 记录（`g3c_status`/`g3c_sample_count`/`g3c_covered_count`/`g3c_skip_reason`/时间戳/`g3c_coverage_version`，`denial_source=policy`、`g3c_authoritative_os=false`，无敏感明文/原始 4656 内容），`G3CCoverageStats` 汇总正确；
  6. 回滚：按基线恢复 `auditpol`（若基线关闭：`/failure:disable`），移除探针目录 SACL 规则，隔离配置恢复 `g3c_audit.enabled=false`，清理临时目录；
  7. 复核：`auditpol /get` 与基线一致、SACL 无残留、临时目录删除、服务状态未受影响；留存命令与原始输出证据并更新本状态文档。
- [ ] **覆盖率记录**：当前**未记录**；真实 opt-in 完成后记录覆盖率（含 `not_covered`/`skipped` 原因与限制），不得宣称 100% 覆盖，不得把 G3-C 记录当作权威 OS 拒绝事件或 G3-A/G3-B1 替代。

## 4. 剩余上线阻断项（优先级）与建议下一步

### 4.1 阻断项优先级

| 优先级 | 阻断项 | 现状 | 影响/说明 |
|---|---|---|---|
| **P0** | M5-0A 证书与发布流水线 | 无 `sandbox-m5-0a*` 文档/实现；只读 Authenticode 验证器已实现但无自产签名正例 | 外部 Authenticode 证书采购、发布者/缩略图 pin 字符串、签名流水线、离线 bundle 签名/哈希流水线未落地；阻塞 M5-3 真实提权安装与 M5-6 真实演练 |
| **P0** | M5-3 真实提权安装 + M5-6 真实演练 | 安装器前置模型/fake/dry-run 与只读验证器已落；真实 `OSAdapter`/自启/进程/installer CLI 未实现；真实提权演练未执行 | 无法验证真实一次性 UAC 安装/升级/回滚/repair/卸载、真实自启/进程控制、ACL-SID reaper、状态文件 ACL 收紧；需 M5-0A + 用户授权且在场确认 UAC；按 `docs/notes/sandbox-m5-6-drill-runbook.md` 的 dry-run/真实步骤形态执行（当前不得执行） |
| **P0** | G7 sandboxd daemon/控制面/安装器端到端真机门 | fs-helper/ACL/SecretDeny 真实门已通过，但仅覆盖该段；`cmd/sandboxd` 仍占位，无真实 daemon/pipe 宿主启动点；控制面真实拒绝探针仅进程内 server | 需 daemon 启停/命名管道 DACL/hello/selftest/控制面端到端、安装器真实安装后布局、`DenyHolderPID` 独立长存活 holder、真实 `sandbox.enabled=true` 生产启动与 10 项 doctor 活探闭环；真实门不替代 daemon/安装器门 |
| **P0** | G11/G12 完整生产初始化/安装后 doctor/Reaper/崩溃对账真机闭环 | 生产装配/auto-lease/secret policy/provider/doctor 配置代码与注入测试已落；真实安装/daemon/控制面 pipe 未接线，真实 `enabled=true` 启动未验；Reaper/对账仅 fake/dry-run + 真实门清理单任务 | 需在 M5-3 安装/daemon/控制面/fs-helper 端点完成后跑真实启动/失败分类、安装后 live doctor（10 项真实探针）、Reaper/Reconcile/崩溃重启清理真机演练；G10 仍有进程内引用计数/崩溃孤儿残余，独立 deny holder 未接线 |
| **P0（待授权）** | G3-C 真实 opt-in 运行与覆盖率记录 | 准备完成；真实运行未执行、覆盖率未记录 | 需用户明确授权 + 提权串行真机；按 §3/`docs/notes/sandbox-g3c-optin-runbook.md` 执行并回滚；不得宣称 100% 覆盖或权威 OS 事件 |
| **P1** | 生产 `main` 沙箱启用/装配真实验证 | M5-6 装配代码 + 注入测试；`sandbox.enabled=false` 默认；真实 probe 适配器/配置注入已实现，但缺 daemon/控制面 pipe/安装布局时 `enabled=true` 仍 fail-closed | 需在 M5-3 安装/daemon/控制面/fs-helper 端点完成后复跑真实 `PIEQI_SANDBOX_*` 配置与 `sandbox.enabled=true` 启动（含 `control_plane_pipe`、host baseline 网络探针、真实 `~/.pieqi` 布局）；确认 `SetAuth`/监听收口/真实凭据/生产配置门 |
| **P1** | G5/G6 真机补边界 | G5 临时真实 API 路由/鉴权中间件通过但非生产 main；G6 自动化通过但未真机沙箱内 hook 往返 | 真实沙箱内 print 路径 hook token 往返、token 生命周期 TTL/限流/重启丢失等残余需最终门确认；真实 `enabled=true` 生产 main 下复跑 G5 |
| **P1** | A1 边界补强 | Go 20 + e2e 22/22 通过；测试替身、按钮点击/并发/超时未覆盖 | 如需更完整验收：补 `approve_session`/`approve_turn` 浏览器点击 + scoped session、并发/超时/过期卡；明确其仍非真实 srt-win 证明 |
| **P1** | M3-6/W2 残余 | 混合模式/git 隔离/卫生/W2 best_effort 测试通过 | 布局 C 共享 objects/TOCTOU、W2 仅检测、无周期 ticker、宿主 `git worktree add` 未隔离 global/system config；M6 布局 D 设计/实现未开始 |
| **P1** | M4-2/M4-3 真机边界 | M4-2 应用层/同句柄负探针通过（M5-6 真实门覆盖单 Attempt 清理与回收）；M4-3 API/core + jsdom 单测通过 | 真实 srt-win 跨 Attempt 根拒绝真机探针未执行；多 Attempt 重启对账未真机；M4-3 未跑真机 e2e UI；旧审批按钮 v2 待定 |
| **P2** | M2-11 硬链接/deny-read 残余 | 硬链接登记 fail-closed + Doctor findings 已落（`8deb9ea`）；真机探针通过；M5-6 真实门覆盖硬链接 fail-closed 预检与 secret deny 端到端 | TOCTOU（登记后新建硬链接/替换子树）与目录 deny 下新建硬链接覆盖性未证明；deny-read 是 SID 级共享 + 显式 deny 的纵深项，**非任务级秘密隔离**；未授权≠不可读 |
| **P2** | 审计边界 | G3-A/审计存储测试通过（`e9f75dd`）；M5-6 装配接线 `AuditStore` | 非不可篡改/不可抵赖；生产保留维护/健康 API/消费者 seq 缺口检测未接线；异步队列崩溃可能丢事件；`dataRoot` symlink/同步盘风险靠部署约束；`g3c_audit` 采集接线真实启用未验 |

> 已关闭/已完成但仍有边界、不再作为独立阻断项的条目：G3-B1 正式真机外连拒绝门（2026-12-16 正式探针 `G3B1_OK` exit 0；仅外连拒绝行为证据，不提供 5157/结构化事件；残余与边界见 §1/§2.1 与 `docs/notes/sandbox-g3b1-network-deny-probe.md`；G3-B3 opt-in 不变）；M5-6 真实 srt-win/fs-helper/ACL/SecretDeny 门（覆盖该段，不替代 G7 daemon/控制面/安装器门与 G11/G12 真机闭环）；M5-4 真实 doctor 探针显式门 10/10（支撑证据，不等于生产 `enabled=true` 可运行）；M5-2b 真实控制面 DACL 拒绝探针（进程内 server 证据，非 daemon/安装器）；M5-3 只读 Authenticode 验证器（未签自产正例待证书）。

### 4.2 建议下一步（串行顺序）

1. **决策/落实 M5-0A**：明确签名证书与发布流程（发布者/缩略图 pin、离线 bundle 签名/哈希流水线），否则 M5-3 真实提权安装无法开工；证书落地后用真实自产签名 payload 复跑只读 Authenticode 正例与 pin 校验。
2. **实现/接线 M5-3 真实提权 installer**：真实 `OSAdapter`（ACL/SID/账户/文件）、`ElevationChecker`（一次性 UAC 外部确认）、真实每用户自启/进程控制、真实 installer CLI 子命令、安装/升级 drain/回滚/repair/卸载物化、状态文件 ACL 收紧；随后按 `docs/notes/sandbox-m5-6-drill-runbook.md` 在用户授权且在场确认 UAC 下执行真实 M5-6 演练（当前仅 fake/dry-run，不执行）。
3. **补齐 sandboxd daemon/控制面/安装器端到端**：真实 daemon 宿主启动点（每用户后台进程、登录自启、控制面 `controlpipe.Server` 命名管道生成/注入 DACL、`DoctorSelfTestProvider` 注入 selftest）、独立长存活 `DenyHolderPID` 服务；`sandboxd/cmd/sandboxd` 实现 `doctor`/`reconcile`/lifecycle/installer CLI 接线；在安装后布局复跑真实 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` 10 项 doctor 活探与 `sandbox.enabled=true` 生产启动。
4. **串行真机门复跑**（用户授权、临时目录、try/finally 清理、结束确认 `persistent_grants.state=none`/`profile_grant.state=none`；本票不执行）：
   - G3-B1 正式真机外连拒绝探针：**已完成（2026-12-16 `G3B1_OK`，固化脚本 `scripts/windows/g3b1-network-deny-probe.ps1` + 证据 `docs/notes/sandbox-g3b1-network-deny-probe.md`；明确不宣称结构化 OS 事件；安装/网络环境变化后按需复跑）**；
   - G7 最终门（daemon/控制面/安装器端到端 + fs-helper 同句柄/越界/跨任务/禁止路径正反探针 + 独立 deny holder）；
   - G11/G12 生产初始化失败 fail-closed、安装后 doctor 活探、Reaper/Reconcile/崩溃重启对账、ACL/进程/临时凭据清理；
   - G4/G9/G5/G6/G10/G13 回归（安装/升级后必须复跑 G13）；
   - M4-2 跨 Attempt 根拒绝真机探针、M4-3/A1 真机 UI 边界（如需要）。
5. **G3-C**：在用户明确授权后按 §3/`docs/notes/sandbox-g3c-optin-runbook.md` 提权串行执行 opt-in 诊断、记录 `g3c_coverage` 与覆盖率，回滚并复核基线。
6. **重新汇总 M3-7**：待全部 P0 阻断项关闭、证据可复核后，再更新本状态文档并交用户确认；在此之前保持 `sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`，**不得签通过、不得启用沙箱**。

## 5. 证据索引

### 5.1 docs/notes 文档

- 计划/口径：`docs/notes/sandbox-v5-impl-plan.md`、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m0-decisions.md`（§14）、`docs/notes/sandbox-m2-landing.md`
- 契约/模块/安装器/演练：`docs/notes/sandbox-m5-0b-contract-spike.md`、`docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m5-2a-lifecycle.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m5-2b-real-probe.md`、`docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-m5-3-authenticode.md`、`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-4-real-probes.md`、`docs/notes/sandbox-m5-5-meta-version.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-auto-lease.md`、`docs/notes/sandbox-m5-6-secret-deny-policy.md`、`docs/notes/sandbox-m5-6-provider-wiring.md`、`docs/notes/sandbox-m5-6-doctor-wiring.md`、`docs/notes/sandbox-m5-6-real-gate.md`、`docs/notes/sandbox-m5-6-drill-runbook.md`
- 安全/秘密/审计：`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-0-spike-result.md`、`docs/notes/sandbox-g3b1-network-deny-probe.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`、`docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-host-write-inventory.md`
- M3 验收：`docs/notes/sandbox-m3-1-a1-card-equivalence.md`、`docs/notes/sandbox-m3-1-e2e.md`、`docs/notes/sandbox-m3-2-g4-g8-g9.md`、`docs/notes/sandbox-m3-3-g5-g6.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m3-5-g10-g11-g12.md`、`docs/notes/sandbox-m3-5-g10-fix.md`、`docs/notes/sandbox-m3-serial-gates.md`、`docs/notes/sandbox-m3-6-mixed-git-w2.md`
- M4：`docs/notes/sandbox-m4-1-attempt.md`、`docs/notes/sandbox-m4-2-cross-attempt.md`、`docs/notes/sandbox-m4-3-downgrade-ui.md`
- G3-C：`docs/notes/sandbox-g3c-optin-runbook.md`（本文档：`docs/notes/sandbox-m3-7-gate-status.md`）
- **仍缺失文档**：`sandbox-m5-0a*` 不存在（M5-0A 为外部证书/发布流程阻塞项）。

### 5.2 脚本

- `scripts/windows/g3c-optin-audit.ps1`（G3-C 只读 dry-run，`3ecf067`）
- `scripts/windows/g13-negative-probe.ps1`（G13 负探针，`f6227b8`）
- `scripts/windows/g10-revoke-probe.ps1`（G10 真机探针）
- `scripts/windows/g4-cross-task-probe.ps1`、`g9-junction-probe.ps1`、`g5-loopback-probe.ps1`、`g5-loopback-server.go`（串行真机探针，`93d62d3`）
- `scripts/windows/m5-3-installer.ps1`（M5-3 只读 dry-run 预检/计划，无 apply/install/commit 开关，`1c96cf8`）
- `scripts/windows/m5-6-drill.ps1`（M5-6 dry-run，`5e9d1c8`）
- `scripts/windows/m56-real-gate.ps1`（M5-6 真实 srt-win/fs-helper/ACL/SecretDeny 端到端门 wrapper，纯 ASCII，`b79b023`）
- `scripts/windows/m3-7-gate-status.ps1`（本票只读状态/证据文件检查脚本；纯 ASCII，不访问 3000/真实 `~/.pieqi`/系统审计策略/服务；保持 `M37_OVERALL=NOT_PASSED`）
- `scripts/windows/g3b1-network-deny-probe.ps1`（G3-B1 正式真机外连拒绝探针，纯 ASCII、仅 `.tmp-g3b1`、try/finally 清理；2026-12-16 `G3B1_OK` exit 0）

### 5.3 关键 commit（`sandbox-v5` 祖先，本地未 push）

- `05fc57c` feat(sandboxd): 实现只读 Windows Authenticode WinVerifyTrust 验证器（本工作树基线）
- `b79b023` test(sandbox): 增加 M5-6 真实 srt-win/fs-helper/SecretDeny 真机门
- `8acbacf` feat(sandbox): 注入生产 doctor 真实探针配置并收口 enabled 启动
- `9dec16e` fix(sandboxd): 下沉 doctor 适配器子包以打破 controlpipe import cycle
- `be5abf9` feat(sandboxd): controlpipe selftest 接入注入 provider 与 doctor 报告映射
- `d867a60` feat(sandbox): 接线生产真实 ACL/fs-helper provider 并 fail-closed
- `b56f2b9` feat(sandbox): 补齐 M5-4 真实 doctor 探针并 fail-closed 装配
- `09c23a0` fix(sandbox): 接线生产 SecretDenyPolicy 配置来源并 fail-closed
- `d47886d` test(sandbox): G3-B1 正式真机外连拒绝探针与验收记录
- `794fa04` docs(sandbox): M3-7 总门禁状态汇总与阻塞项清单
- `f413b88` feat(sandbox): M5-6 生产自动生成并物化 LeasePlan
- `1c96cf8` feat(sandboxd): 增加 M5-3 安装器前置实现与 dry-run 预检
- `5e17737` test(sandboxd): 补 M5-2b 真实 srt-sandbox 控制面拒绝探针
- `5e9d1c8` feat(sandbox): M5-6 演练 harness 与安装/升级/回滚/崩溃对账 dry-run
- `c88d1c9` feat(sandbox): M5-6 生产启动装配与 fail-closed 接线
- `3ecf067` feat(sandbox): G3-C opt-in 覆盖率准备（配置校验/覆盖率审计/runbook/dry-run 脚本）
- `15300c6` feat(sandbox): M5-5 任务元数据版本记录
- `d9f1260` feat(sandbox): M5-4 健康 doctor 活探/缓存重验/审计与敏感端口告警
- `c482b17` test(e2e): M3-1 A1 卡片等价性隔离真机门
- `93f12b3` test(sandbox): M3-1 A1 卡片三层等价性验收与 OutOfLease scoped session
- `93d62d3` docs(sandbox): 补齐 M3 串行真机门禁 G4/G5/G6/G9/G10/G13 验收记录
- `65b70bf` feat(core,sandbox): M3-6 混合模式互斥与宿主 git/W2 验收回归
- `922a45f` test(sandbox): M3-3 补齐 G5/G6 验收测试并修复 gzip 状态码回归
- `55e3b2e` test(sandbox): M3-2 G4/G8/G9 验收测试与文档
- `c0d962b` fix(sandbox): G10 撤销 Grant 后权限实际失效
- `d1c88e2` docs(sandbox): M3-5 G10/G11/G12 真机验收与受限令牌复核记录
- `b9ab693` feat(sandbox): G11 沙箱启动初始化门 fail-closed
- `66eec96` fix(sandbox): 修复非提权下受限令牌启动 fs-helper 被拒
- `1e2b6df` test(sandbox): M3-4 G7 fs-helper 回归测试与盘点/门禁文档
- `f0d9466` feat(sandbox): M3-4 fs-helper 服务适配器与统一 provider 接线
- `e9f75dd` feat(sandbox): M2-12a/b 审计事件持久化与 G3-B2 `tool_best_effort` 归类
- `8deb9ea` fix(sandbox): M2-11 硬链接登记 fail-closed 与全路径枚举诊断
- `964ea68` docs(sandbox): M2-0 srt-win 真机验证结果（deny_read 支持、G3-B 无结构化事件）
- `f6227b8` docs(sandbox): 落盘 G13 负探针并固化脚本与 B1/deny-read 口径
- `2f404ec` docs(sandbox): M5-0B sandboxd 契约 spike 与可测原型
- `9e7f081` feat(sandboxd): M5-1 独立 module 骨架与契约协商/LeasePlan revision 握手
- `dedeaa9` feat(sandboxd): M5-2a 每用户后台进程生命周期模型与可测骨架
- `74c18f7` feat(sandboxd): M5-2b 命名管道控制面原型与安全边界
- `3ee5761` feat(core,api): M4-1 Attempt 正式化与 Attempt+1 创建路径
- `26bd290` feat(sandbox): M4-2 跨 Attempt 不继承绑定与根拒绝负探针
- `2b891e4` feat(core,api,web): M4-3 降级确认 UI、无沙箱徽标与 FailureClass 行为

## 6. 红线声明（本汇总票）

- 仅在本 worktree `D:\code\go\pieqi-v5-m3-7-status2`（分支 `m3-7-status2`，基线 `05fc57c`）操作并本地 commit；未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未修改 `D:\code\go\pieqi`；未 push、未打 tag。
- 未重启/停止/杀死 pieqi；未调用 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑定 3000；未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令/真实审计策略变更/提权安装；`sandbox.enabled` 默认保持 `false`、`sandbox.g3c_audit.enabled` 默认保持 `false`。
- 本票只新增/更新文档（及只读状态脚本）；不修改测试/生产代码；不创建临时目录（`.tmp-m3-7-status2` 未使用）；只读脚本运行不访问 3000/真实 `~/.pieqi`/服务/网络/系统审计策略与 SACL，不改系统状态。
- 前文各证据文档中的 srt-win/真机/探针操作、清理记录与红线声明属于对应历史票，不在本票重复执行；本票只做证据复核与状态索引更新，不改变既有默认配置与行为。
