# 沙箱 v5 M3-7：总门禁状态 / 阻塞项清单与验收证据索引

- 日期：2026-12-16
- 工作树/分支：`D:\code\go\pieqi-v5-m3-7-status`（分支 `m3-7-status`，基线 `5e17737`；本地提交，未 push、未打 tag）
- 文档性质：**只汇总，不签通过**；不改测试/生产代码/配置默认；不替代各票验收记录。
- 口径依据：`docs/notes/sandbox-v5-impl-plan.md`（M3-7、M3-1～M3-6、A1/G3-B/G3-C/G4–G12 门表）、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m0-decisions.md` §14、`docs/notes/sandbox-m2-landing.md`、各已落地验收文档。
- 默认状态：`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`（`internal/config/config.go` 默认值；`config.example.yaml` 同）；本文档不改变默认。
- 2026-12-16 更新（G3-B1 正式真机外连拒绝探针）：新增 `docs/notes/sandbox-g3b1-network-deny-probe.md` 与 `scripts/windows/g3b1-network-deny-probe.ps1`，实测 `G3B1_OK`（exit 0）；G3-B1 从 `open` → `closed`（仅行为探针口径，不提供 5157/结构化 OS 事件；G3-B3 opt-in 不变）。**M3-7 总体仍 NOT PASSED**（M5-0A/M5-3/真实安装演练/G3-C 等未闭）。

## 0. 结论摘要（不得代签）

**M3-7 总门禁结论：NOT PASSED / 不得签通过。**

- 已落地的自动化/隔离/临时真机证据只能说明「对应票已验收或部分验收」，**不等于上线通过**；沙箱功能不得据此启用。
- **G3-B 不得写成「已关闭为结构化事件」**：当前口径是 G3-B1 真机外连拒绝探针（阻断）+ G3-B2 工具层 `tool_best_effort` 归类（必须实现、不要求 OS 级证据）+ G3-B3 WFP 5157 仅 opt-in（默认不采集）；B2 结构化网络拒绝事件后移。M2-0 历史探针给出 `g3b_structured_event: false`；**G3-B1 已由正式真机外连拒绝探针 `G3B1_OK`（exit 0，host baseline 成立 + loopback 正向对照成功 + 沙箱 3 个 raw TCP `AccessDenied:10013` / 2 个 curl exit 7）关闭为行为门 `closed`**（见 §1、`docs/notes/sandbox-g3b1-network-deny-probe.md`），仍不提供 5157/结构化 OS 事件。
- **G3-C 为 blocked/待用户授权**：配置校验、覆盖率审计记录语义、runbook 与只读 dry-run 脚本已准备，但真实 opt-in 运行（Advanced Audit/auditpol + SACL + 4656 Failure 采集/覆盖率记录）未执行，覆盖率未记录。
- **M3-7 不得代签**：本文档仅汇总状态与阻塞项，不签署任何上线批准；最终门禁与上线决定须由用户在全部阻断项关闭并复核证据后另行确认。

### 0.1 状态图例

| 状态 | 含义 |
|---|---|
| `closed` | 该门验收标准已有可复核证据满足（仍受残余风险约束，不等于上线通过） |
| `partial` | 有部分自动化/隔离/临时真机证据，但存在明确未覆盖边界或未闭环项，不构成整体关闭 |
| `open` | 缺少正式门验收证据（或仅有历史探针/代码骨架），尚未形成关闭依据 |
| `blocked` | 依赖外部授权/前置票/用户在场，当前不能执行 |

### 0.2 总览计数（按 §1 明细）

- `closed`：G8、G10、G13、G3-B1（正式真机外连拒绝行为探针 `G3B1_OK`；不提供 5157/结构化事件）、G3-B2（均为对应门/子项口径下的自动化或真机通过，残余风险见明细）。
- `partial`：A1（M3-1）、G4、G9、G5、G6、G7、G11、G12、M3-6、G3-A。
- `open`：G3-B3（opt-in 未采集，不阻断但未执行）、M5-0A、M5-3（见 §2/§4）。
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
| **G7（M3-4）** | ACP/`hook_settings`/checkpoint-rewind/agent 私有配置/worktree 管理面等所有宿主代写入口统一经 Filesystem Service 同句柄授权；由独立 `fs-helper` 子进程以 per-Attempt 受限令牌执行 | `docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-host-write-inventory.md`；`internal/sandbox/fshelper_service.go`、`internal/core/sandbox_task_fs.go` 等（`f0d9466`）；回归测试/文档（`1e2b6df`）；受限令牌启动修复（`66eec96`） | **partial（未整体关闭）** | 5 类写入口已接 `SandboxFSProvider → FsHelperService → fs-helper` 子进程，窄协议、helper 内同句柄校验、失败 fail-closed、不回退同进程/裸写；协议边界/失败矩阵/真实 helper 子进程测试通过；M0-5 不计入关闭。**未关闭项**：真实 srt-win 真机 G7 门（跨任务/越界/句柄校验正反探针）未执行；生产 provider/LeasePlan 物化/sandboxd/安装器未完成；`DenyHolderPID`/显式 deny-read/deny-write 与 fs-helper 组合未实机验证；受限令牌真实服务/提权环境复验未做（当前仅 `DISABLE_MAX_PRIVILEGE` 的受限令牌抽象，完整 per-Attempt capability SID/restricted SID 留 M5）；生产默认无 provider 时 fail-closed。 |
| **G10（M3-5 + 修复 + 串行回归）** | Grant 撤销后权限实际失效（persistent write root 撤销/会话 grant/deny-read 生命周期） | `docs/notes/sandbox-m3-5-g10-g11-g12.md`（历史失败记录）、`docs/notes/sandbox-m3-5-g10-fix.md`、`docs/notes/sandbox-m3-serial-gates.md` §1；修复 `c0d962b`；`scripts/windows/g10-revoke-probe.ps1`；单测 `internal/sandbox/g10_acl_revoke_test.go`；真机 `G10_OK`（`c0d962b`/`93d62d3` 复测） | **closed**（真机门通过；残余风险保留） | persistent write root 撤销改用 `acl forget --json <path>`（walk tree 清 capability/group ACE），adapter 按 `(principal,path)` 引用计数只在最后 claim 释放时 forget；真机 `G10_OK`：forget 后带/不带 `--write-root` 写均拒绝、无 sandbox ACE、双 holder 不误伤/最终清理 `persistent_grants.state=none`/`profile_grant.state=none`、deny-read stamp/restore 回归。残余：多 holder 引用计数仅在单 pieqi 进程内（多进程 broker 需 M5 跨进程协调）；adapter 追踪表为内存态，崩溃孤儿回收依赖 M5 Reaper/Reconcile；会话级 grant 在沙箱新建子文件上的残留继承 ACE 是 srt-win 0.0.1 限制（规避：写授权只用 persistent root + forget）；read 撤销整 holder revoke 后重授剩余路径，并发/性能待 M5 复核；`ListPrincipals`/`RevokePrincipal` 只覆盖本 adapter 追踪的 allow claim。 |
| **G11（M3-5 + M5-6 接线）** | 初始化失败不能静默降级：缺 srt-win/初始化失败不启动；无自动 fallback | `docs/notes/sandbox-m3-5-g10-g11-g12.md` §2、`docs/notes/sandbox-m5-6-prod-wiring.md`；`b9ab693`（provider 初始化门）、`c88d1c9`（M5-6 生产启动装配）；`internal/config/sandbox_test.go`、`internal/core/sandbox_*test.go` | **partial** | 配置层：默认 `false`，`on_failure`（含 `fallback`/未知值）加载期告警忽略、模板无该字段；缺 provider 时 print/ACP 启动前返回结构化 `SandboxInitError` 并 `failTask`（不调用 agent/不 Approve/不写 settings/不建私有目录）。M5-6 已落启动期 fail-closed 装配代码（`AssembleSandboxRuntime`：审计目录/`AuditStore`/`sandbox_leases` 对账/doctor/Reaper/provider/任务前重验/终态回收）与测试。**未闭环**：完整生产初始化（真实 srt-win/ACL backend/sandboxd/`sandbox_leases` 物化）未真机验证；真实环境 doctor 标准 Required 含 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`，真实适配器未合成这些项 → 真实 `sandbox.enabled=true` 启动会被有意 fail-closed 拒绝（不伪造探针）；生产 ACL 身份需 `PIEQI_SANDBOX_USER_SID`；生产无自动 LeasePlan 物化路径；真实任务启动/失败分类未真机验证。 |
| **G12（M3-5 + M5-6 接线）** | 任务结束后 ACL、进程、临时凭据正确清理（含崩溃重启后 reaper/对账） | `docs/notes/sandbox-m3-5-g10-g11-g12.md` §4、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-drill-runbook.md`；`internal/sandbox/reaper.go`、`lease_persist.go`、`lease_reconcile.go`、`m5_6_drill_test.go`（`c88d1c9`、`5e9d1c8`） | **partial** | 真机显式序列通过：`revoke`→`restore`→`forget` 后写拒绝、icacls 无 sandbox ACE、状态 none、临时目录删除；exec 子进程树随 job 回收（子进程已启动写 started，4s 后 late marker 未生成、PID 不存活）；沙箱 env 无 `PIEQI_*`/宿主秘密；代码层受限令牌为内核句柄、helper Close/`releaseSandboxFS` 终态回收测试通过。M5-6 已落 `sandbox_leases` SQLite 持久化/启动对账、`Reaper.Reconcile` 孤儿租约/Attempt 回收与终态回收钩子（可注入测试）。**未闭环**：生产 Reaper/Reconcile/崩溃重启清理未真实接线/真机演练；真实 srt-win/daemon/安装器未验；真实 ACL-SID reaper/跨进程协调未验；崩溃场景不能宣称已关闭。 |
| **M3-6（混合模式/git 隔离/W2）** | 同仓混合模式互斥；宿主 git 最小硬化/隔离配置；Git 卫生检查；W2 best_effort 检测与冻结 | `docs/notes/sandbox-m3-6-mixed-git-w2.md`；`internal/core/sandbox_mixed.go`、`host_git.go`、`sandbox_hygiene.go` 等（`65b70bf`）；定向 `go test ./internal/core ./internal/sandbox ./internal/config -run 'Sandbox|GitHygiene|HostGit|W2|Mixed|...'` 通过 | **partial** | 混合模式互斥（结构化 `sandbox_mixed_mode_conflict`，对称拒绝/planned skip/同模式异仓放行）、宿主 git 隔离（`-c`/空 hooksPath/关闭 maintenance/gc/merge-checkout 临时空 global/system 配置/refspec 收紧）、卫生检查新建 worktree 前预检、W2 快照/执行期检查/merge 前冻结/审计测试通过。**残余**：W2 仅 `enforcement=best_effort`、`guarantee=not_provided`，布局 C 共享 `.git/objects` 篡改/检查到 merge TOCTOU 未消；TaskRunner 未启动常驻周期 ticker；工作区改动不在 W2 检测范围；Git 卫生检查不含未跟踪文件/合并冲突；**宿主 `git worktree add` 未隔离 global/system config**（跨分支残留，仅靠新建前卫生预检）；M6 布局 D 未决/未开始；不宣称 W2 强隔离关闭。 |
| **G3-A（支撑项）** | Check/Grant/结构化事件 + 独立审计存储 | `docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`；`internal/sandbox/audit*.go`、`internal/core/sandbox_events.go`（`e9f75dd`、`c88d1c9`） | **partial** | G3-A `tool_invocation`/`permission_evaluation`/`permission_decision` 同步落库，写失败 fail-closed（不 Approve、立即 Deny、结构化 `audit_write_failed`）；SQLite WAL `synchronous=FULL`、单写者锁、迁移/查询/ack/清理/导出/脱敏测试通过。**未闭环/边界**：轻量单写者 SQLite，**非不可篡改/合规不可抵赖审计**（宿主可改库）；生产 `AuditStore` 仅在 `sandbox.enabled=true` 启动装配代码路径（默认 false；真实启用未验）；保留期定时维护/健康 API/消费者 seq 缺口检测未接线；`dataRoot` symlink/同步盘风险靠部署约束；异步队列崩溃可能丢失（计数/健康可见）；G3-A 事件不等于权威 OS 拒绝证据。 |
| **G3-B1（网络外连拒绝阻断门）** | 真机外连拒绝探针：沙箱内默认外连必须被拒绝（行为探针即可，不要求 OS 结构化事件） | `docs/notes/sandbox-g3b1-network-deny-probe.md`、`scripts/windows/g3b1-network-deny-probe.ps1`（2026-12-16，`G3B1_OK` exit 0）；历史证据：`docs/notes/sandbox-m2-0-spike-result.md` §5（`964ea68`，`AccessDenied:10013`、`g3b_structured_event: false`）；`docs/notes/sandbox-g13-negative-probe.md` §6 | **closed**（真机行为门；不宣称结构化事件） | 正式真机探针结果：host control `host_baseline=True`（`8.8.8.8:53`、`223.5.5.5:53` raw TCP OK，https/http `example.com` curl exit 0/HTTP 200；`1.1.1.1:443` 宿主超时）；沙箱身份 `cys\srt-sandbox`（whoami exit 0）；临时 loopback 正向对照成功（`127.0.0.1:60880` 非 3000，沙箱 curl exit 0 返回 `G3B1_LOOPBACK_OK`）；沙箱对外 5/5 尝试失败（3 个 raw TCP `AccessDenied:10013`，2 个 curl exit 7 `http_code=000`）；清理后 `persistent_grants.state=none`/`profile_grant.state=none`、临时目录删除。残余/边界：仅外连拒绝行为探针，**不提供 5157/结构化 OS 事件**，不得宣称 `windows_wfp_audit`/`network_proxy`/`windows_audit` 权威事件；拒绝形态可为 AccessDenied/超时/DNS/curl 连接失败，仅作 `tool_best_effort`；依赖本机外网基线（宿主无基线记 INCONCLUSIVE）；G3-B3 opt-in 不变；doctor 必需探针 `network.outbound_denied` 真实适配器仍未合成（G3-B1 行为门通过不等于该适配器已实现）。 |
| **G3-B2（工具层归类）** | `tool_best_effort` 归类必须实现（不要求 OS 级证据）；永不伪装为权威 OS 事件 | `docs/notes/sandbox-m2-12-audit.md` §8；`internal/sandbox/audit_classify.go`、`internal/core/sandbox_events.go`（`e9f75dd`）；`internal/sandbox/audit_classify_test.go`、`internal/core/sandbox_events_m2_12_test.go` | **closed**（自动化） | 识别 `AccessDenied:10013`、curl/WinHTTP/access denied、srt-win stderr 等，统一 `denial_source=tool_best_effort`、`event_type=tool_denial`，`authoritative_os=false`；永不产出 `windows_audit`/`network_proxy`/`windows_wfp_audit`；payload 脱敏（命令/stderr 仅摘要）。残余：工具层 best_effort 可能误报/漏报、无 OS 证据、无跨任务归属证明；不替代 G3-B1；`TaskRunner` 归类仅在沙箱任务且注入 sink 时调用，真实沙箱启用未真机。 |
| **G3-B3（WFP 5157 opt-in）** | WFP 事件 5157 仅 opt-in 诊断/补充，不阻断、不作覆盖率保证，不得作为 G3-B1/B2 前置 | `docs/notes/sandbox-m2-12-audit.md` §8；`WFP5157EventID=5157`/`AuditEventTypeWFP5157OptIn` 仅预留枚举，默认路径不采集/不发射 | **open（opt-in 未执行，不阻断）** | 默认不采集；未执行任何 5157 opt-in 采集/诊断；无 5157 不代表网络未被拒绝，有 5157 也不代表能归属 `TaskID`/`Attempt`。 |
| **G3-C（opt-in 覆盖率）** | Advanced Audit + SACL + 4656 Failure；`sandbox.g3c_audit.enabled=false` 默认；启用写覆盖率审计（不阻断） | `docs/notes/sandbox-g3c-optin-runbook.md`、`scripts/windows/g3c-optin-audit.ps1`、`internal/config/config.go` 配置校验、`internal/sandbox/g3c_audit.go` 等（`3ecf067`） | **blocked（待用户授权）** | 准备完成：配置校验（默认 false、未知字段/类型错误告警忽略/强制 false）、`g3c_coverage` 审计记录语义/脱敏/统计/非阻断健康告警、runbook、纯 ASCII 只读 dry-run 脚本（无 apply/commit 开关）。**真实 opt-in 运行未执行**：未改 auditpol/Advanced Audit、未写 SACL、未采集 4656 Failure、未启用隔离配置运行诊断、覆盖率未记录；且生产 `AuditStore`/G3-C 覆盖率采集接线与真实启用需确认（默认 `sandbox.enabled=false`，不得在运行中服务热改）；需用户明确授权 + 提权串行真机执行（见 §3）。 |
| **G13（管理面负探针）** | 沙箱内不能管理 srt-win（`g13_sandbox_can_manage_srt: false`） | `docs/notes/sandbox-g13-negative-probe.md`、`scripts/windows/g13-negative-probe.ps1`；真机 `G13_OK`（`f6227b8`；`93d62d3` 回归） | **closed**（升级/重装须复跑） | 沙箱内 `status`/`user status`/`acl grant|stamp|revoke|forget`/嵌套 `exec`/写 `ProgramData` 均失败，仅 `--help` 成功；未授权 `secret2` 可读基线为 warning（未授权≠不可读，deny-read 需显式 `--deny-read`/`acl stamp`）。升级/重装、账户/ACL/安装版本/WFP/profile/grant 状态变化后必须复跑负探针；`srt-win.exe` 可读可执行残留面（仅 help 成功，建议可选 deny RX，非阻断）。 |

## 2. 支撑票（M4/M5）状态（与上线阻断相关）

| 票 / 项 | 证据路径或 commit | 状态 | 残余风险 / 阻断原因 |
|---|---|---|---|
| **M4-1** Attempt 正式化 + Attempt+1 | `docs/notes/sandbox-m4-1-attempt.md`；`3ee5761` | **partial**（已实现/定向测试通过） | 创建/复制/幂等/鉴权/租约绑定/事件审计测试通过；API 缺省 `start=true` 的真实 agent 自动启动未在本批执行；前端仅类型检查+jsdom 单测；未跑 e2e/真机。 |
| **M4-2** 跨 Attempt 不继承 + 根拒绝 | `docs/notes/sandbox-m4-2-cross-attempt.md`；`26bd290` | **partial** | `AttemptRegistry` + 租约/ACL/秘密 holder/TaskFilesystem/FilesystemService/fs-helper/hook token/scoped session 的 `(LogicalTaskID, TaskID, Attempt)` 绑定与跨 Attempt 根拒绝负探针测试通过；**真实 srt-win 跨 Attempt 根拒绝真机探针未执行**；生产 `sandbox_leases` 持久化/重启对账由 M5-6 代码接线但真实环境未验；fs-helper 子进程部署接线/跨进程对账未完成。 |
| **M4-3** 降级确认 UI + 无沙箱徽标 + FailureClass | `docs/notes/sandbox-m4-3-downgrade-ui.md`；`2b891e4` | **partial** | 后端定向测试 + 前端 `vue-tsc`/vitest 通过；未跑 `web/e2e`/真机视觉尺寸验收；无自动 fallback；旧 `approve_turn/approve_session` v1 保留、v2 待定。 |
| **M5-0A** 签名与发布流程 | **本基线 `5e17737` 无 `sandbox-m5-0a*` 文档/实现**；`docs/notes/sandbox-m5-6-drill-runbook.md` 将其列为阻塞前置 | **open / blocked** | Authenticode 证书采购、签名流水线、发布者校验、离线 bundle 签名/哈希未落地；阻塞 M5-3 与真实提权演练。 |
| **M5-0B** sandboxd 契约 spike | `docs/notes/sandbox-m5-0b-contract-spike.md`；`2f404ec` | **closed**（spike） | 仅契约/原型/测试；不承载真实 daemon/ACL/管道/安装器；不得据此宣称 G7/G9/秘密隔离关闭。 |
| **M5-1** sandboxd 独立 module 骨架 | `docs/notes/sandbox-m5-1-module.md`；`9e7f081` | **closed**（骨架） | 独立 module/contract/TTL 整秒/revision 握手/digest 冲突测试通过；`cmd/sandboxd` 仅 `-version`/`-capabilities` 占位，无 daemon/安装器/真实 ACL；Forbidden/SecretDenies/Reparse 不下发；无 tag。 |
| **M5-2a** 每用户后台进程生命周期 | `docs/notes/sandbox-m5-2a-lifecycle.md`；`dedeaa9` | **partial** | 状态机/显式同意门/自启抽象/单实例锁/陈旧 PID/损坏隔离/升级回滚 drain/无 LocalSystem 校验与 fake 测试通过；真实自启注册/卸载、Windows 真实 provider 仍为禁用占位（M5-3）；状态文件真实 ACL 收紧待 M5-3。 |
| **M5-2b** 命名管道控制面 | `docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m5-2b-real-probe.md`；`74c18f7`、`5e17737` | **partial** | 控制面原型/DACL/对端令牌/严格协议/hello/LeasePlan 握手测试通过；真实 srt-sandbox 连接控制管道被 DACL 拒绝（`UnauthorizedAccessException`/`0x80070005`，服务端 `ActiveConnections=0`），当前用户 hello 正例通过，沙箱阳性对照通过；**非真实 daemon/生命周期/安装器接线**；PID 复用残余窗口；未放宽 DACL 验证真实沙箱令牌 `PeerInspector` 路径。 |
| **M5-3** 一次性提权 installer | **本基线 `5e17737` 无 `sandbox-m5-3-installer.md` 文档/实现**；`docs/notes/sandbox-m5-6-drill-runbook.md` 将其列为阻塞前置；`sandboxd/cmd/sandboxd` 仍占位 | **open / blocked** | 一次性 UAC 提权安装/升级/回滚/repair/卸载、真实自启/进程控制、ACL/SID reaper、状态文件 ACL 收紧未实现；真实提权演练未执行；阻塞 M5-6 真机演练与上线。 |
| **M5-4** 健康 doctor 活探 | `docs/notes/sandbox-m5-4-doctor.md`；`d9f1260`（竞态修复 `a5167f6`） | **partial** | fake 单测（正反探针/缓存/时钟回拨/审计脱敏/敏感端口告警）通过；真实 srt-win 7 项探针显式门实跑 7/7 pass 并清理 `state=none`；**真实适配器未合成 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`**；`cmd/sandboxd`/控制面 SelfTest 未接 doctor；M5-6 已把 doctor 接入启动/任务前强制活探，但真实启用会因缺失必需探针 fail-closed（有意，不伪造）。 |
| **M5-5** 任务元数据版本记录 | `docs/notes/sandbox-m5-5-meta-version.md`；`15300c6` | **closed**（元数据范围） | Task `version_meta`（contract/backend/payload hash/policy/parser）创建/Attempt+1 固化、Update 冻结、旧数据懒回填、API 可读、单测通过；真实 sandboxd handshake 写入/版本发布/前端展示未做。 |
| **M5-6** 生产启动装配 + 演练 | `docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-drill-runbook.md`；`c88d1c9`、`5e9d1c8` | **partial** | 生产装配代码（`AssembleSandboxRuntime`、`PersistentLeaseManager`/启动对账、AuditStore/doctor/Reaper/AttemptRegistry/终态回收/任务前重验，默认 `enabled=false` 无副作用，失败 fail-closed）与 fake 演练 harness/dry-run 脚本测试通过；**真实提权演练未执行**（依赖 M5-0A + M5-3 + 用户在场 UAC）；真实 srt-win/daemon/安装器未接线；真实任务 LeasePlan 物化/ACL SID 来源/真实 doctor 探针缺口；`sandboxd-lifecycle`/`doctor`/`reconcile` CLI 仍为计划占位。 |

## 3. G3-C 授权与运行前置检查清单（待用户授权）

依据：`docs/notes/sandbox-g3c-optin-runbook.md`（runbook）、`scripts/windows/g3c-optin-audit.ps1`（只读 dry-run，`3ecf067`）。**当前状态：blocked；以下全部为未勾选/待执行项。**

- [ ] **用户明确授权**：修改系统审计策略（Advanced Audit/auditpol）与目标目录 SACL、读取 Security 日志属系统级变更，须逐项获得用户明确授权；**提权串行真机执行**，不并发、不在运行中 pieqi 上热改。
- [ ] **提权会话**：管理员/提权会话（`auditpol /set`、SACL 读写、Security 日志读取需提权/`SeSecurityPrivilege`）。
- [ ] **隔离配置与接线确认**：仅在隔离配置中把 `sandbox.g3c_audit.enabled` 设为 `true`；确认生产 `AuditStore` 打开/注入与 G3-C 覆盖率采集/4656 采集接线已具备（当前默认 `sandbox.enabled=false`，M5-6 装配代码存在但真实启用未验；不得在运行中服务热改）；`sandbox.enabled` 保持默认 `false`（除非另行授权）。
- [ ] **基线捕获**：变更前保存 `auditpol /get /category:"Object Access"`、File System（`{0CCE921D-...}`）、Handle Manipulation（`{0CCE9223-...}`）原始输出用于精确回滚。
- [ ] **日志容量与隐私评估**：检查 Security 日志最大大小/记录数/覆盖模式与 4656 事件量；只做计数/覆盖率诊断，不把原始 4656 内容/敏感路径写入 `sandbox_audit_events`；探针只指向隔离临时目录（不指向真实秘密/用户目录/整盘）。
- [ ] **只读 dry-run**：先运行 `scripts/windows/g3c-optin-audit.ps1`（Windows PowerShell 5.1，默认只读，不读真实 `~/.pieqi`）；按需传 `-ConfigPath <isolated-config.yaml> -TargetPath <isolated-temp-dir>`；`-PrintCommands` 仅打印变更/回滚命令，不执行。
- [ ] **串行真机执行（授权后）**：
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
| **P0** | M5-0A 签名与发布流程 | 本基线无文档/实现；阻塞 M5-3/真实演练 | Authenticode 证书/发布者 pin/签名流水线/离线 bundle 哈希未落地 |
| **P0** | M5-3 一次性提权 installer | 本基线无 `sandbox-m5-3-installer.md`/实现；真实自启/进程仍禁用占位；`sandboxd` CLI 占位 | 无法进行真实安装/升级/回滚/repair/卸载；ACL-SID reaper/状态文件 ACL 收紧未实现 |
| **P0** | 真实提权演练（M5-6） | 仅 fake harness + dry-run；真实演练未执行 | 需 M5-0A + M5-3 + 用户授权且在场确认 UAC；需完成真实 CLI/入口接线；真实 doctor 必需探针缺 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied` |
| **P0** | G7 最终门 | M3-4 仅代码/测试面完成；未整体关闭 | 真实 srt-win 真机 G7 门、生产 provider/sandboxd/安装器、`DenyHolderPID`/显式 deny 组合、受限令牌真实服务/提权环境复验未完成 |
| **P0** | G11/G12 最终门 | 仅部分自动化/显式真机序列 + M5-6 可注入装配 | 完整生产初始化（真实 srt-win/ACL backend/`sandbox_leases` 物化）、生产 Reaper/Reconcile/崩溃对账未真机闭环；G10 仍有进程内引用计数/崩溃孤儿残余 |
| **P0（待授权）** | G3-C 真实 opt-in 运行与覆盖率记录 | 准备完成；真实运行未执行、覆盖率未记录 | 需用户明确授权 + 提权串行真机；按 §3/runbook 执行并回滚 |
| **P1** | 生产 `main` 沙箱启用/装配真实验证 | M5-6 装配代码 + 单测；`sandbox.enabled=false` 默认；真实启用会被缺失必需 doctor 探针 fail-closed | 需在 M5-3 安装/服务/控制面/fs-helper 端点完成后复跑（G3-B1 行为门证据已于 2026-12-16 关闭；`network.outbound_denied` 真实适配器仍未实现）；确认 `SetAuth`/监听收口/真实凭据/生产配置门 |
| **P1** | G5/G6 真机补边界 | G5 临时真实 API 路由/鉴权中间件通过但非生产 main；G6 自动化通过但未真机沙箱内 hook 往返 | 真实沙箱内 print 路径 hook token 往返、token 生命周期 TTL/限流/重启丢失等残余需最终门确认 |
| **P1** | A1 边界补强 | Go 20 + e2e 22/22 通过；测试替身、按钮点击/并发/超时未覆盖 | 如需更完整验收：补 `approve_session`/`approve_turn` 浏览器点击 + scoped session、并发/超时/过期卡；明确其仍非真实 srt-win 证明 |
| **P1** | M3-6/W2 残余 | 混合模式/git 隔离/卫生/W2 best_effort 测试通过 | 布局 C 共享 objects/TOCTOU、W2 仅检测、无周期 ticker、宿主 `git worktree add` 未隔离 global/system config；M6 布局 D 设计/实现未开始 |
| **P1** | M4-2/M4-3 真机边界 | M4-2 应用层/同句柄负探针通过；M4-3 API/core + jsdom 单测通过 | 真实 srt-win 跨 Attempt 根拒绝真机探针未执行；M4-3 未跑真机 e2e UI；旧审批按钮 v2 待定 |
| **P2** | M2-11 硬链接/deny-read 残余 | 硬链接登记 fail-closed + Doctor findings 已落（`8deb9ea`）；真机探针通过 | TOCTOU（登记后新建硬链接/替换子树）与目录 deny 下新建硬链接覆盖性未证明；deny-read 是 SID 级共享 + 显式 deny 的纵深项，**非任务级秘密隔离**；未授权≠不可读 |
| **P2** | 审计边界 | G3-A/审计存储测试通过（`e9f75dd`）；M5-6 接线代码 | 非不可篡改/不可抵赖；生产保留维护/健康 API/消费者 seq 缺口检测未接线；异步队列崩溃可能丢事件；`dataRoot` symlink/同步盘风险靠部署约束 |

> 已关闭不再作为阻断项：G3-B1 正式真机外连拒绝门（2026-12-16 正式探针 `G3B1_OK` exit 0；仅外连拒绝行为证据，不提供 5157/结构化事件；残余与边界见 §1 与 `docs/notes/sandbox-g3b1-network-deny-probe.md`；G3-B3 opt-in 不变）。

### 4.2 建议下一步（串行顺序）

1. **决策/落实 M5-0A**：明确签名证书与发布流程（发布者/哈希 pin、离线 bundle 签名），否则 M5-3 无法开工。
2. **实现 M5-3**：一次性提权 installer（UAC 确认、安装/升级/回滚/repair/卸载、真实自启/进程控制、ACL-SID reaper、状态文件 ACL 收紧）与 `sandboxd` 真实 CLI/服务入口接线。
3. **补齐生产缺口**：真实 doctor 适配器 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`（与 G3-B1 探针证据策略配套，不伪造）；生产 `SandboxFSProvider`/`LeasePlan` 物化/ACL SID 身份解析/真实 `DenyHolderPID` 组合；G7/G11/G12 生产路径接线与真实任务启动验证。
4. **串行真机门复跑**（用户授权、临时目录、try/finally 清理、结束确认 `persistent_grants.state=none`/`profile_grant.state=none`）：
   - G3-B1 正式真机外连拒绝探针：**已完成（2026-12-16 `G3B1_OK`，固化脚本 `scripts/windows/g3b1-network-deny-probe.ps1` + 证据 `docs/notes/sandbox-g3b1-network-deny-probe.md`；明确不宣称结构化 OS 事件）**；
   - G7 真机（fs-helper 同句柄/越界/跨任务/禁止路径正反探针）；
   - G11/G12 生产初始化失败 fail-closed、Reaper/Reconcile/崩溃对账、ACL/进程/临时凭据清理；
   - G4/G9/G5/G6/G10/G13 回归（安装/升级后必须复跑 G13）；
   - M4-2 跨 Attempt 根拒绝真机探针、M4-3/A1 真机 UI 边界（如需要）。
5. **G3-C**：在用户明确授权后按 §3/runbook 提权串行执行 opt-in 诊断、记录 `g3c_coverage` 与覆盖率，回滚并复核基线。
6. **重新汇总 M3-7**：待全部 P0 阻断项关闭、证据可复核后，再更新本状态文档并交用户确认；在此之前保持 `sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`，**不得签通过、不得启用沙箱**。

## 5. 证据索引

### 5.1 docs/notes 文档

- 计划/口径：`docs/notes/sandbox-v5-impl-plan.md`、`docs/notes/sandbox-v5-plan.md`、`docs/notes/sandbox-m0-decisions.md`（§14）、`docs/notes/sandbox-m2-landing.md`
- 契约/模块：`docs/notes/sandbox-m5-0b-contract-spike.md`、`docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m5-2a-lifecycle.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m5-2b-real-probe.md`、`docs/notes/sandbox-m5-4-doctor.md`、`docs/notes/sandbox-m5-5-meta-version.md`、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m5-6-drill-runbook.md`
- 安全/秘密/审计：`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-0-spike-result.md`、`docs/notes/sandbox-g3b1-network-deny-probe.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`、`docs/notes/sandbox-m2-12-audit.md`、`docs/notes/sandbox-host-write-inventory.md`
- M3 验收：`docs/notes/sandbox-m3-1-a1-card-equivalence.md`、`docs/notes/sandbox-m3-1-e2e.md`、`docs/notes/sandbox-m3-2-g4-g8-g9.md`、`docs/notes/sandbox-m3-3-g5-g6.md`、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m3-5-g10-g11-g12.md`、`docs/notes/sandbox-m3-5-g10-fix.md`、`docs/notes/sandbox-m3-serial-gates.md`、`docs/notes/sandbox-m3-6-mixed-git-w2.md`
- M4：`docs/notes/sandbox-m4-1-attempt.md`、`docs/notes/sandbox-m4-2-cross-attempt.md`、`docs/notes/sandbox-m4-3-downgrade-ui.md`
- G3-C：`docs/notes/sandbox-g3c-optin-runbook.md`（本文档：`docs/notes/sandbox-m3-7-gate-status.md`）
- **缺失/未落文档**：`sandbox-m5-0a*`、`sandbox-m5-3-installer.md` 在本基线 `5e17737`（及 `D:\code\go\pieqi-v5`）不存在；M5-0A/M5-3 仅作为阻塞前置被引用。

### 5.2 脚本

- `scripts/windows/g3c-optin-audit.ps1`（G3-C 只读 dry-run，`3ecf067`）
- `scripts/windows/g13-negative-probe.ps1`（G13 负探针，`f6227b8`）
- `scripts/windows/g10-revoke-probe.ps1`（G10 真机探针）
- `scripts/windows/g4-cross-task-probe.ps1`、`g9-junction-probe.ps1`、`g5-loopback-probe.ps1`、`g5-loopback-server.go`（串行真机探针，`93d62d3`）
- `scripts/windows/m5-6-drill.ps1`（M5-6 dry-run，`5e9d1c8`）
- `scripts/windows/m3-7-gate-status.ps1`（本票可选只读状态/证据文件检查脚本；纯 ASCII，不访问 3000/真实 `~/.pieqi`/系统审计策略/服务）
- `scripts/windows/g3b1-network-deny-probe.ps1`（G3-B1 正式真机外连拒绝探针，纯 ASCII、仅 `.tmp-g3b1`、try/finally 清理；2026-12-16 `G3B1_OK` exit 0）。

### 5.3 关键 commit（`sandbox-v5` 祖先，本地未 push）

- `5e17737` test(sandboxd): 补 M5-2b 真实 srt-sandbox 控制面拒绝探针（本工作树基线）
- `5e9d1c8` feat(sandbox): M5-6 演练 harness 与安装/升级/回滚/崩溃对账 dry-run
- `c88d1c9` feat(sandbox): M5-6 生产启动装配与 fail-closed 接线
- `3ecf067` feat(sandbox): G3-C opt-in 覆盖率准备（配置校验/覆盖率审计/runbook/dry-run 脚本）
- `15300c6` feat(sandbox): M5-5 任务元数据版本记录
- `d9f1260` feat(sandboxd): M5-4 健康 doctor 活探/缓存重验/审计与敏感端口告警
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

- 仅在本 worktree `D:\code\go\pieqi-v5-m3-7-status`（分支 `m3-7-status`，基线 `5e17737`）操作并本地 commit；未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未修改 `D:\code\go\pieqi`；未 push、未打 tag。
- 未重启/停止/杀死 pieqi；未调用 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑定 3000；未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令/真实审计策略变更/提权安装；`sandbox.enabled` 默认保持 `false`、`sandbox.g3c_audit.enabled` 默认保持 `false`。
- 本票只新增/更新文档（及可选只读状态脚本）；不修改测试/生产代码；未创建临时目录（`.tmp-m3-7` 未使用）。
- 2026-12-16 G3-B1 更新（分支 `g3b1-probe`，worktree `D:\code\go\pieqi-v5-g3b1-probe`）：srt-win 操作仅限临时目录 `.tmp-g3b1`（同进程 holder `grant`→`exec`→`revoke`/`restore`/`forget`，结束确认 `persistent_grants.state=none`、`profile_grant.state=none`、临时目录删除）；未重启/停止 pieqi、未访问 3000、未写真实 `~/.pieqi`、未启用沙箱、未 push。