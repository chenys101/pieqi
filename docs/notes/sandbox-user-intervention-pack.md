# 沙箱 v5：用户/外部介入清单（需授权 / 决策 / 证书 / UAC 在场）

- 日期：2026-12-16（2026-12-17 更新：M5-0A 已决策个人自用不做强制 Authenticode，移出待介入项）
- 工作树/分支：`D:\code\go\pieqi-v5-gate-adr`（分支 `gate-adr`，基线 `59f5731`；本地提交，未 push、未打 tag）
- 文档性质：**只汇总需用户/外部介入的事项与现状/引用，不执行任何授权、系统变更、提权、安装、证书操作或真实 srt-win/MCP**；不伪造任何完成状态。
- **总口径（不可违反）**：以下事项未完成前，**M3-7 总门禁不得签通过**，`sandbox.enabled` 保持 `false`、`sandbox.g3c_audit.enabled` 保持 `false`（`internal/config/config.go` 默认值、`config.example.yaml` 同）；已完成的自动化/临时目录/隔离证据不替代真实授权、提权安装、系统服务/登录自启、真实 `~/.pieqi` 部署与用户签收。M5-0A 证书/强制签名已由用户决策按个人自用豁免（N/A/deferred，2026-12-17），不再是待介入项；详见 `docs/notes/sandbox-m5-0a-personal-scope.md` 与 `docs/notes/sandbox-m3-7-gate-status.md`（仍 **NOT PASSED / 不得签通过**）。
- 最新复核证据入口：`docs/notes/sandbox-m5-6-prod-real-gate.md`（生产 enabled=true 装配在临时目录 + 前台 daemon/pipe + 真实 srt-win/fs-helper/ACL/SecretDeny + doctor 10/10 下真实启动通过，但**不替代** M5-3 安装器/UAC/系统服务/登录自启/真实 `~/.pieqi` 部署）、`docs/notes/sandbox-m5-6-daemon-host.md`、`docs/notes/sandbox-m5-6-daemon-config.md`、`docs/notes/sandbox-m5-2a-windows-autostart.md`、`docs/notes/sandbox-m6-layout-d-decision.md`。 G3-C 2026-12-17 授权预检阻断记录见 `docs/notes/sandbox-g3c-optin-run.md`（未提权，前置阶段停止，无系统变更）；同日 10:00 真机 opt-in 运行完成 `RESULT=DONE`（`covered` 3/3、回滚验证通过），证据与记录见 `docs/notes/sandbox-g3c-optin-wiring.md` §3 与 `docs/notes/sandbox-m3-7-gate-status.md` §1/§3。

## 0. 优先级总览

| 优先级 | 事项 | 需要谁介入 | 当前状态（不得高估） |
|---|---|---|---|
| **P0** | 1. M5-3/M5-6 真实提权安装/升级/回滚/repair/崩溃对账演练 | 用户授权 + 用户在场确认 UAC + 目标机/回滚方案 | 安装器核心/fake/dry-run、前台 daemon/配置面、临时布局生产装配真实启动门已过；真实 OSAdapter/ElevationChecker/installer CLI 未实现；真实提权演练**未执行** |
| **P0** | 2. 系统服务 / 登录自启真实注册与真实 `~/.pieqi` 部署验证 | 用户授权 + 目标机 + 本地登录会话/UAC/在场（按机制） | 前台 daemon/CLI 配置面通过；登录自启适配器仅 fake/默认 gate 拒绝真实 schtasks/注册表/服务/Startup；真实注册、真实 `~/.pieqi` 部署**未执行** |
| **P1** | 3. M6 布局 D 决策拍板 | 用户决策（产品/安全/成本取舍） | 仅决策备忘 `sandbox-m6-layout-d-decision.md`；未改代码、未实施；W2 仍 best_effort/not_provided |
| **P1** | 4. 旧审批按钮 v2 产品决策 | 用户产品决策 | v1 `approve_turn`/`approve_session` 保留；OutOfLease scoped session 语义；v2 待定 |
| **P1** | 5. scoped session TTL 是否进配置 | 用户产品/配置决策 | 当前代码常量 `30m` 未进配置；精确 scope + Attempt 绑定；未改默认 |
| **P2** | 6. 其他：多用户/非 Windows 支持范围、独立长存活 `DenyHolderPID` 架构 | 用户范围/架构决策 | v1 单用户本机边界；非 Windows 仅 stub/交叉编译；独立长存活 deny holder 未接线（缺省复用 holder PID 并 warn） |

> 说明：当前 P0 项（M5-3/M5-6 真实提权演练、系统服务/登录自启部署等）直接阻断 M3-7 签通过与生产启用；P1 项是产品/架构方向决策，未拍板前保持现状/不宣称加强；P2 项需明确范围与架构后再安排实现。**本清单本身不构成任何授权或批准。**

> **已完成/已决策（不再列为待用户介入）**：
> - G3-C 真实 opt-in 运行与覆盖率记录——已于 2026-12-17 10:00 完成（`RESULT=DONE`、`covered` 3/3、1 条 `g3c_coverage`、回滚验证通过；证据/记录见 `docs/notes/sandbox-g3c-optin-wiring.md` §3 与 `docs/notes/sandbox-m3-7-gate-status.md` §1/§3）。
> - **个人自用不做强制 Authenticode 签名（2026-12-17 用户决策）**：M5-0A 标记 N/A / deferred，移出 P0 阻断与待介入清单；安装器默认允许未签名 bundle，但必须通过 SHA-256 manifest 完整性校验与显式未签名确认；不采购/管理证书、不强制 publisher pin/时间戳/吊销检查；Authenticode 验证器与严格模式保留为可选（未来对外分发再启用）。风险接受：Windows 会显示“未知发布者”且需手动确认；不声称防篡改/防本机被攻破；仍不得用 fake/dry-run 冒充真实提权安装。详见 `docs/notes/sandbox-m5-0a-personal-scope.md`。
>
> 其余待办（M5-3/M5-6 真实提权演练、系统服务/登录自启真实注册与真实 `~/.pieqi` 部署、M6 布局 D 决策、旧审批按钮 v2、TTL、多用户/非 Windows/DenyHolderPID）仍待用户介入；**M3-7 仍不得签通过**。

---

## 1. G3-C 真实 opt-in 授权与提权串行运行（含覆盖率记录；已完成 2026-12-17）

- **现状（已完成 2026-12-17 10:00）**：`sandbox.g3c_audit.enabled` 默认 `false` 未变；诊断入口 `pieqi sandbox g3c diagnose` 已接线（`sandbox.g3c_audit.enabled` 唯一生产消费方，`enabled=false` 零副作用），提权串行 runner `scripts/windows/g3c-m3-7-optin-run.ps1` 在管理员会话执行得到 `RESULT=DONE`：基线 FS/HM 均 0 → 启用后均 2 → 可继承 Failure SACL 规则 0→1 → 观测 `OBSERVED_4656_FAILURE=3` → `DIAGNOSE_STATUS=covered`、`RECORDED=true`、`STATS_TOTAL=1/COVERED=1/SAMPLE=3/COVERED_SAMPLE=3`，隔离审计库出现 1 条 `g3c_coverage`（`denial_source=policy`、`g3c_authoritative_os=false`、无路径明文/原始 4656 内容）；回滚 `auditpol /restore` 后 FS/HM 回 0（基线与回滚备份 CSV 字节级一致）、SACL 回 0、探针目录清理、隔离配置恢复 `false`。证据与逐项核对见 `docs/notes/sandbox-g3c-optin-wiring.md` §3；残余边界：仅覆盖率诊断、非 100% 覆盖、4656 无 `TaskID`/`Attempt` 归属、非权威 OS 拒绝事件、不替代 G3-A/G3-B1。
- **2026-12-17 上午授权预检结果（历史；当时为 blocked）**：用户已授权 G3-C opt-in 诊断与回滚，但执行会话 `CYS\13631` 为 Medium 完整性、`IsInRole(Administrator)=False`、`BUILTIN\Administrators` 为 deny-only；只读 dry-run 显示 `ELEVATED=False`、`auditpol` 返回 1314、SACL 读取缺 `SeSecurityPrivilege`、Security 日志读取/容量未授权。按 runbook §5 在前置阶段停止，**未做任何系统变更**，未采集 4656 Failure，未写入 `g3c_coverage`，覆盖率仍为空；未绕过 UAC。详见 `docs/notes/sandbox-g3c-optin-run.md`；同日 10:00 已完成真机运行并回滚复核（见上）。
- **为什么后续重跑仍需用户介入**：修改系统审计策略（Advanced Audit/`auditpol`）与目标目录 SACL、读取 Security 日志属**系统级变更**，后续重跑仍需用户逐项明确授权与提权会话；不得在运行中 pieqi 上热改或并发执行；`sandbox.enabled` 默认 `false` 不应为此改为 `true`（除非另行授权）。2026-12-17 首次已按授权执行并回滚。
- **后续重跑需要谁做什么**：用户明确授权系统审计策略/SACL 变更范围与时间窗；管理员/提权会话执行；用户在场确认采集窗口、日志容量与隐私边界；由执行者留存基线/命令/原始输出并回滚。
- **后续重跑前置条件（2026-12-17 首次运行已满足并完成）**：用户逐项明确授权（`auditpol` 子类、SACL 目标、Security 日志读取、隔离配置 `sandbox.g3c_audit.enabled=true`）；提权管理员会话（`auditpol /set`、SACL 读写、`SeSecurityPrivilege`）；捕获基线（`Object Access`、File System `{0CCE921D-69AE-11D9-BED3-505054503030}`、Handle Manipulation `{0CCE9223-69AE-11D9-BED3-505054503030}`）；评估 Security 日志大小/记录数/覆盖模式与 4656 事件量；隔离临时探针目录（不指向真实秘密/用户目录/整盘）；隔离配置与真实 `AuditStore`/采集接线确认；`sandbox.enabled` 保持 `false`（除非另行授权）；不得在运行中服务热改。
- **精确命令或引用文档**：
  - 先跑只读 dry-run（无需提权；不触碰真实 `~/.pieqi`）：
    ```powershell
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1 -ConfigPath <isolated-config.yaml> -TargetPath <isolated-temp-dir>
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1 -PrintCommands
    ```
  - 授权后串行真机步骤/精确命令/回滚见 `docs/notes/sandbox-g3c-optin-runbook.md` §5–§6（基线、`auditpol /set` Failure、隔离探针目录 SACL、4656 只读计数、隔离配置运行诊断、回滚 `auditpol /set ... /failure:disable` + 移除 SACL、`G3CCoverageStats` 核对），以及 `docs/notes/sandbox-m3-7-gate-status.md` §3 前置检查清单（已按实际执行勾选）；2026-12-17 实际执行命令为管理员会话 `powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-m3-7-optin-run.ps1 -Execute`，证据见 `docs/notes/sandbox-g3c-optin-wiring.md` §3。
- **风险与回滚**：4656 Failure 事件量/日志滚动/隐私（原始事件含对象路径/主体等敏感信息）→ 只做计数/覆盖率，不落原始 4656 内容/敏感路径明文；策略被组策略覆盖、过滤驱动前失败等导致 4656 缺失（**无 4656 不代表访问未被拒绝**）；回滚必须恢复 `auditpol` 到基线、移除探针目录 SACL、隔离配置恢复 `g3c_audit.enabled=false`、删除临时目录并复核 `auditpol /get`/SACL 无残留、服务状态未受影响；不得宣称 100% 覆盖率或权威 OS 拒绝事件。
- **验收标准（2026-12-17 已满足，证据见 `docs/notes/sandbox-g3c-optin-wiring.md` §3）**：授权与基线留存；提权串行执行成功；隔离目录触发后观察到 4656 Failure 计数/元数据；隔离配置 `g3c_audit.enabled=true` 时 `sandbox_audit_events` 出现 `g3c_coverage` 记录（`g3c_status`/`g3c_sample_count`/`g3c_covered_count`/`g3c_skip_reason`/时间戳/`g3c_coverage_version`，`denial_source=policy`、`g3c_authoritative_os=false`，无敏感明文/原始 4656）；`G3CCoverageStats` 汇总正确；回滚后策略/SACL/配置/临时目录复核干净；记录覆盖率与局限并更新 M3-7 状态文档。
- **不做的后果（历史说明；G3-C 已完成，不再适用）**：G3-C 已不再保持 `blocked` 并已记录覆盖率（`covered` 3/3）；残余边界（仅覆盖率诊断、非 100% 覆盖、无 `TaskID` 归属、非权威 OS 事件、不替代 G3-A/G3-B1）仍须声明，不得把诊断记录当作权威 OS 拒绝事件。

## 2. M5-0A（已决策：个人自用不做强制 Authenticode，2026-12-17；N/A / deferred）

- **决策状态**：用户原文「个人自用，不做强制 Authenticode 签名」；M5-0A 已从个人自用 P0 阻断/待用户介入清单移除，标记 **N/A / deferred**，未来对外分发再启用。详见 `docs/notes/sandbox-m5-0a-personal-scope.md`。
- **已完成/已决策内容**：
  - 安装器默认 `SigningPolicy.RequireSignature=false`：未签名 bundle 允许，但必须先通过 manifest SHA-256 完整性校验（缺文件/篡改/`hash_mismatch` fail-closed）并通过显式未签名确认门（`UnsignedConfirmation`；默认 `DisabledUnsignedConfirmation` fail-closed，`ErrUnsignedConfirmationRequired`/`unsigned_confirmation_required`）；既有 `ElevationChecker`（`Elevated && UserConfirmed`）保持。
  - 带签名 bundle 若签名无效/过期/撤销/verifier 报错/已配置 publisher pin 冲突仍 fail-closed（不能静默忽略坏签名）；未配置 pin 时不强制 publisher pin；默认 `NewEngine` 不注入/不调用真实 `WinVerifyTrust`。
  - `RealAuthenticodeVerifier`（只读 WinVerifyTrust）与 `RequireSignature=true` 严格模式保留为可选，供未来对外分发启用；脚本 `scripts/windows/m5-3-installer.ps1` 默认只读 dry-run/`-PrintCommands` 输出个人自用策略字段。
- **风险接受（明确记录）**：Windows 会显示“未知发布者”，用户需手动确认；**不声称**防篡改/防本机被攻破——SHA-256 manifest 只能校验 bundle 与 manifest 一致，不能防御同时替换 manifest+payload 的攻击者或已攻破本机/同权限恶意进程；不采购/管理证书，不强制 publisher pin/时间戳/吊销检查。
- **不做的事项**：证书采购/导入/管理、证书库/信任根修改、真实签名正例/发布流水线、真实 UAC/提权安装/服务/注册表/计划任务/ACL/SID/真实 `~/.pieqi` 操作。
- **何时重新启用**：对外分发/公共下载/多机部署/组织合规或用户改变决策时，采购证书、确定发布者/缩略图 pin 与发布哈希/签名流水线，显式 `RequireSignature=true` 并用真实自产签名 payload 复跑严格模式与真实提权演练。
- **精确命令或引用文档**：`docs/notes/sandbox-m5-0a-personal-scope.md`、`docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-m5-3-authenticode.md`、`scripts/windows/m5-3-installer.ps1`、`sandboxd/installer/personal_scope_test.go`、`docs/notes/sandbox-m3-7-gate-status.md`。
- **边界/后果**：M5-0A 不再阻断个人自用；但 **M3-7 总体仍 NOT PASSED / 不得签通过**（其余 P0 阻断如 M5-3/M5-6 真实提权演练、系统服务/登录自启/真实 `~/.pieqi` 部署、G7/G11/G12 真机闭环等未闭）；`sandbox.enabled=false` 默认保持。
## 3. M5-3 / M5-6 真实提权安装 / 升级 / 回滚 / repair / 崩溃对账演练

- **现状**：安装器前置模型（bundle manifest/SHA-256、Authenticode 验证器、发布者 pin/链/过期/撤销/降级 fail-closed、安装/升级 drain 超时 abort/显式回滚/repair/卸载幂等、per-user 布局/ACL 计划、ACL-SID/secret-holder reaper、脱敏审计）与只读 dry-run 脚本通过（`docs/notes/sandbox-m5-3-installer.md`）；前台 `sandboxd run --config`/`config validate`、`sandboxd/daemon`+controlpipe 与 pieqi `control_plane_pipe` 联调通过；生产 `enabled=true` 装配真实启动门在**临时目录** + 前台 in-process daemon/pipe + 真实 srt-win/fs-helper/ACL/SecretDeny + doctor 10/10 下通过（`docs/notes/sandbox-m5-6-prod-real-gate.md`）；Windows 登录自启适配器仅 fake/默认 gate（`docs/notes/sandbox-m5-2a-windows-autostart.md`）。**真实提权演练未执行**：真实 `OSAdapter`/`ElevationChecker`/自启/进程控制仍 fake/禁用占位，无 installer/lifecycle CLI 接线；真实 `install/upgrade/rollback/repair/uninstall` 与真实 ACL/SID/账户/服务/计划任务物化未实现/未执行；M5-6 drill 仅 fake harness + dry-run。
- **为什么需要用户介入**：真实一次性 UAC 提权必须由**用户在场亲手确认**（禁止无人值守提权/持久化改执行策略）；需指定目标机/隔离环境与维护窗口、备份/回滚方案，并明确授权执行会修改本机安装布局、ACL/SID、进程/自启与状态文件的操作；真实演练还依赖 M5-3 真实实现与 CLI 接线（工程阻断）；个人自用默认允许未签名 bundle（SHA-256 manifest + 显式确认），不再依赖 M5-0A 证书/签名流水线（严格模式可选，见 §2）。
- **需要谁做什么**：用户授权真实演练范围/时间窗/目标机并确认回滚方案；用户在 UAC 弹窗现场确认一次性提权；发布/构建负责人提供个人自用未签名 bundle 的 SHA-256 manifest 与显式未签名确认流程（若显式启用严格模式则提供 M5-0A 签名产物与 publisher/SHA-256 pin）；工程侧先完成真实 `OSAdapter`/`ElevationChecker`/installer/lifecycle CLI 接线与真实自启 provider/进程控制、状态文件 ACL 收紧；执行者按 runbook 串行执行并留存证据/清理。
- **前置条件**：
  - 签名策略按个人自用默认：未签名 bundle 通过 SHA-256 manifest 校验 + 显式未签名确认（无需证书）；若显式 `RequireSignature=true` 严格模式则需通过 Authenticode + publisher/SHA-256 pin 校验（M5-0A 未来对外分发再启用）；
  - M5-3 真实实现接线完成（真实 OSAdapter/ElevationChecker/只读 self-check/真实 installer CLI 子命令；禁止静默自动升级；保留旧 payload 供显式回滚）；
  - 目标机：当前登录用户非系统/服务/机器账户；无其他 lifecycle 实例持锁；`sandbox.enabled=false` 默认；备份现有状态与配置；记录当前版本/契约/自启状态；
  - 回滚准备：保留上一版 payload、显式 rollback + doctor 活探重验 + ACL/SID reaper；drain 超时 abort 保留旧进程/版本/自启；准备目标机卸载/恢复步骤；
  - 用户在场确认 UAC；串行执行、不并发；真实 `~/.pieqi` 不在运行中 pieqi 上直接热改（如涉真实数据根需按约定停服/隔离验证）；
  - 测试/演练前建议先跑只读 dry-run/预检脚本并留存输出。
- **精确命令或引用文档**：
  - 只读 dry-run/预检（无需提权、无 apply/commit 开关、不访问真实 `~/.pieqi` 除非显式隔离参数）：
    ```powershell
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m5-6-drill.ps1
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m56-prod-real-gate.ps1
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m5-3-installer.ps1
    ```
  - 真实提权步骤矩阵/命令形态/预期/回滚：`docs/notes/sandbox-m5-6-drill-runbook.md` §1（13 场景）、§3.2（step 0 preflight → install → consent → autostart → health → enable/start → upgrade → rollback → repair → uninstall → crash reconcile → G13 复跑）与 `docs/notes/sandbox-m5-3-installer.md` §3/§6。**注意**：§3.2 的 `sandboxd-lifecycle ...`/`sandboxd doctor`/`sandboxd reconcile` 与安装器 CLI 当前仍是计划命令形态（未接线），**不得把占位命令当已可用 CLI 执行**；真实执行前须完成 M5-3 接线并以实际 CLI/安装器为准。
  - 升级/重装后必须复跑 G13 负探针（`scripts/windows/g13-negative-probe.ps1`，见 `docs/notes/sandbox-m3-7-gate-status.md` §5.2 与 `docs/notes/sandbox-g13-negative-probe.md`）。
- **风险与回滚**：真实提权/ACL/SID/账户/计划任务/状态文件变更风险；drain 超时/健康失败/版本、manifest 哈希或坏签名不符必须 abort 且保留旧版本/进程/自启；回滚 = 保留旧 payload + 显式 rollback + doctor 重验 + ACL/SID reaper；卸载需注销自启/删除 payload/状态/SID 并回收孤儿 attempt ACL/SID/secret holder；状态文件损坏隔离、陈旧 PID/锁恢复；失败不得推进状态/静默降级；结束确认 `persistent_grants.state=none`/`profile_grant.state=none`、无残留计划任务/服务/临时目录。禁止伪造演练结果。
- **验收标准**：签名策略按配置通过（个人自用：SHA-256 manifest + 显式未签名确认；严格模式：Authenticode + publisher/SHA-256 pin）；真实安装后 `consent_required`、显式同意 `installed`、每用户自启无 LocalSystem/无密码；doctor 10 项必需探针全 pass 且审计版本一致；升级显式且 drain 超时可 abort；回滚/repair/卸载/重装幂等且清理干净；崩溃重启后 stale PID/损坏状态/stale lock/孤儿 ACL-SID-lease 对账不误伤活跃任务；升级/重装后 G13 负探针复跑仍关闭；全程 `sandbox.enabled` 默认仍为 `false` 直到所有门完成且用户明确签收；留存命令/输出/清理复核证据并更新 M3-7 状态。
- **不做的后果**：M5-3 真实提权安装/回滚/repair 与 M5-6 真实演练保持未执行；M3-7 P0 阻断不闭；无法验证真实安装布局、真实 ACL/SID/计划任务/状态文件 ACL、真实崩溃对账；不得用临时目录真实启动门（`m5-6-prod-real-gate.md`）或 fake/dry-run 冒充真实提权演练通过。

## 4. 系统服务 / 登录自启真实注册与真实 `~/.pieqi` 部署验证

- **现状**：`sandboxd/daemon` 前台宿主、`sandboxd run --config`/`config validate` 与 `sandboxd/config` 严格配置面已实现，临时 state dir/显式 consent/唯一临时 pipe 的 in-process 联调与 pieqi `control_plane_pipe` 一致性/in-process Dial 测试通过（`docs/notes/sandbox-m5-6-daemon-host.md`、`docs/notes/sandbox-m5-6-daemon-config.md`）；生产 `enabled=true` 装配真实启动门在**临时目录** + 前台 in-process daemon/pipe 下通过（`docs/notes/sandbox-m5-6-prod-real-gate.md`）；Windows 每用户登录自启适配器 `WindowsScheduledTaskAutostart` 已实现骨架（ONLOGON `/RL LIMITED` 交互令牌不存凭据、动作 `run --config`、XML 电池/延迟/LeastPrivilege、Startup 文件夹显式非默认回退计划），但默认 `AllowSystemChanges=false` + `ExecCommandRunner.AllowRealCommands=false` 双 gate 拒绝真实 schtasks/注册表/服务/Startup 写入，仅 `FakeCommandRunner`/fake 测试（`docs/notes/sandbox-m5-2a-windows-autostart.md`）。**真实登录自启注册/注销、任务 XML/`.lnk` 物化、后台常驻托管、真实 `~/.pieqi` 部署验证均未执行**；v1 设计为每用户后台进程、**不设 LocalSystem 服务/守护**（`sandbox-v5-plan.md`「sandboxd 组件化」）；`sandboxd` 目前仍只能前台运行，无真实后台服务/托管入口；生产 daemon selftest 仅注入内存 doctor 报告，daemon 自身真实探针生产配置（`allow_real_probes=true` 实际运行）未在真机门执行；`cmd/pieqi` env/config 入口未在真实安装布局/真实 `~/.pieqi` 下复跑。
- **为什么需要用户介入**：真实注册登录自启（计划任务/Startup/服务）会修改用户/系统持久启动状态，属影响系统的变更，需用户授权、指定目标机与用户、确认机制与回滚；真实 `~/.pieqi` 是生产运行数据根，写入/变更涉及现有服务与数据，必须由用户批准维护窗口/备份/回滚，不能在运行中 pieqi 上热改或由自动票擅自写入；若用户需要「系统服务」形态，需先确认是否超出 v1「无 LocalSystem 守护」设计（范围决策，见 §8）。
- **需要谁做什么**：用户授权真实自启注册/注销与 `~/.pieqi` 部署验证的范围/目标机/维护窗口；用户确认自启机制（默认建议每用户 `scheduled_task` ONLOGON `/RL LIMITED`，Startup 文件夹仅显式回退且需确认）；用户在场/必要时确认 UAC；工程侧需先完成 M5-3 安装器对 `OSAdapter`/自启适配器的真实接线与真实 runner gate 显式启用、`sandboxd` 后台/自启入口与 pipe 名注入；执行者备份 `~/.pieqi`、记录当前启动项/计划任务、串行执行并回滚复核。
- **前置条件**：
  - M5-3 真实安装器/接线完成并能按个人自用策略安装未签名 bundle（SHA-256 manifest + 显式确认；或显式 `RequireSignature=true` 签名产物）（见 §2/§3）；适配器双重 gate 仅在授权安装器流程显式打开；不得在测试/默认路径开启；
  - 目标机/用户：当前登录用户非系统/服务/机器账户；无其他 lifecycle 实例持锁；drain 零活跃沙箱任务；`sandbox.enabled=false` 默认；备份真实 `~/.pieqi`（含 tasks/pieqi.db、sandbox 审计/租约、config.yaml、secrets 等）与现有计划任务/Startup 目录；
  - 明确自启机制与回滚命令（计划任务名称 `\Pieqi\Sandboxd-<sanitized user>-<session>-<hash12>`；回滚含 `schtasks /Delete /TN <task> /F` 或等价适配器接口、清理 Startup `.lnk`、停止/卸载后台进程、恢复配置/状态）；注意任务查询输出本地化限制（未识别非零查询 fail-closed）与 XML/CLI 参数一致性问题（电池/延迟设置尚未由 CLI 注册路径应用，需 M5-3 定 XML 写入流程）；
  - 真实 `~/.pieqi` 部署验证需在用户授权窗口进行；确认 `PIEQI_SANDBOX_USER_SID`/`PIEQI_SANDBOX_SRTWIN_PATH`/`PIEQI_SANDBOX_FSHELPER_PATH`/`PIEQI_SANDBOX_HOLDER_PID`/`PIEQI_SANDBOX_DENY_HOLDER_PID`/`sandbox.control_plane_pipe`（或 `PIEQI_SANDBOX_CONTROL_PIPE_NAME`）由安装器/启动点生成并注入（随机默认 pipe 名无法被 pieqi 预知）；配置与状态文件权限/ACL 收紧；真实 doctor 10 项活探（含 `fshelper.reachable`/`controlplane.reachable`/`network.outbound_denied`）与真实 `cmd/pieqi` 入口启动/失败分类验证。
- **精确命令或引用文档**：
  - 登录自启适配器/机制与安全边界：`docs/notes/sandbox-m5-2a-windows-autostart.md`（§2 任务定义/命令规格、§3 fail-closed、§4 双 gate、§5 Startup 回退、§8 未决）；`docs/notes/sandbox-m5-2a-lifecycle.md`；`sandboxd/lifecycle/autostart_adapter.go`（默认 gate）与 `sandboxd/lifecycle/autostart_runner_exec.go`（真实 runner 默认拒绝）；
  - 前台 daemon/config：`docs/notes/sandbox-m5-6-daemon-host.md`、`docs/notes/sandbox-m5-6-daemon-config.md`、`sandboxd/config.example.json`（真实探针默认关 `allow_real_probes=false`）；
  - 真实安装/演练命令形态与回滚：`docs/notes/sandbox-m5-6-drill-runbook.md` §3.2 step 3（自启）/step 4（doctor live）/step 5（启用启动）/step 10（崩溃对账）/step 11（G13 复跑），以及 `docs/notes/sandbox-m5-3-installer.md` §3/§6；只读 dry-run：`scripts/windows/m5-6-drill.ps1`、`scripts/windows/m56-prod-real-gate.ps1`（`powershell -NoProfile -ExecutionPolicy Bypass -File ...`，只读不执行安装/注册）；
  - 说明：真实 `schtasks`/服务/注册表/Startup 变更命令本清单**不执行**、也不提供可直接运行的提权脚本；应在 M5-3 接线完成后经用户批准按实际安装器/适配器 CLI 执行并记录。
- **风险与回滚**：残留计划任务/Startup 项、后台进程/pipe 残留、状态文件损坏、配置/凭据权限过宽、真实 `~/.pieqi` 数据被改动、pipe 名称与 pieqi 配置不一致导致 fail-closed/不可拨号、日志/审计内容敏感；回滚：注销删除计划任务/Startup 快捷方式、停止后台进程、卸载/清理状态与临时目录、恢复 `~/.pieqi` 备份、恢复 `sandbox.enabled=false`、复核 `srt-win status persistent_grants.state=none profile_grant.state=none`、无残留 pipe/进程/任务、doctor 恢复预期状态；失败按 fail-closed 不启用/不启动，不得静默降级。
- **验收标准**：真实授权与备份记录；M5-3 安装后真实注册每用户自启（无 LocalSystem/无存储密码，命令/XML/Startup 状态符合设计，注销幂等干净）；后台/前台启动与 `control_plane_pipe` 注入使 pieqi doctor `controlplane.reachable`/`fshelper.reachable`/`network.outbound_denied` 等 10 项真实活探在真实安装布局下 10/10 pass 并写入 `doctor_check` 审计；真实 `~/.pieqi` 下 `cmd/pieqi` 生产入口 `sandbox.enabled=true` 启动成功（或按失败分类 fail-closed 证据）且真实任务隔离/清理/崩溃对账复验；真实 daemon 自身真实探针配置运行验证；结束清理并复核无残留；更新状态文档；全程默认 `sandbox.enabled` 仍 `false` 直至用户签收。
- **不做的后果**：G7/G11/G12 仍只能停留在临时布局 `partial`；真实安装布局/系统服务或登录自启/真实 `~/.pieqi` 部署未验证；M3-7 P0 阻断不闭、不得签通过；不得用前台 in-process daemon 或临时目录 gate 冒充真实部署通过。

## 5. M6 布局 D 决策拍板

- **现状**：M3-6 的混合模式互斥/宿主 git 最小硬化/Git 卫生检查/W2 best_effort 检测与冻结已验收通过，但 W2 仍 `enforcement=best_effort / guarantee=not_provided`，布局 C 共享 `.git/objects` 篡改、检查到 merge TOCTOU、无周期 ticker、宿主 `git worktree add` 未隔离 global/system config 等残余未闭（`docs/notes/sandbox-m3-6-mixed-git-w2.md` §7）；M6 布局 D 未实施。本票仅新增决策备忘 `docs/notes/sandbox-m6-layout-d-decision.md`（未改代码、未宣称 W2 强隔离关闭）。
- **为什么需要用户介入**：布局 D 涉及安全保证（W2 是否可声明）、`git_layout C|D` 契约/ADR、磁盘/IO/合并吞吐成本、旧任务迁移、与 `sandbox.enabled=true` 生产签收的关系，需要用户/产品/发布负责人做取舍；不能由实现票静默改冻结口径。
- **需要谁做什么**：用户按 `sandbox-m6-layout-d-decision.md` §5 对 D1–D7 决策点拍板（方案范围 A+B / 是否加 C/D、隔离粒度/身份映射、合并协议与写入权限、是否作为生产启用前置、旧布局 C 迁移、`worktree add` 隔离、W2「可证明/可声明」验收标准）；随后另立 M6-1（设计评审 + ADR/契约更新）与 M6-2（实现与真机验收）。
- **前置条件**：用户明确决策并记录（建议以 ADR/评审记录留存）；明确 v5 冻结清单「Snapshot 不做」边界（方案 D 仅对象图校验/隔离克隆验证，不新增 Snapshot 产品接口，除非另走 ADR）；M3-6 既有残余清单作为输入；接受成本/资源测量需在 M6-1 先做。
- **精确命令或引用文档**：`docs/notes/sandbox-m6-layout-d-decision.md`（§1 计划口径、§2 残余、§3 候选方案与权衡、§4 推荐与成本/风险、§5 决策点表）；`docs/notes/sandbox-m3-6-mixed-git-w2.md`；`docs/notes/sandbox-v5-plan.md`（W1–W3/Git 授权与卫生/M6）；`docs/notes/sandbox-v5-impl-plan.md`（M6-1/M6-2）。
- **风险与回滚**：布局 D 改动大（任务 worktree/Attempt/合并/清理/GC/存储），选型不当或 alternates 共享未证明只读会回归共享篡改风险；合并门可能影响吞吐；旧任务迁移/混合布局需 fail-closed；本决策本身不改代码，后续实现须保留旧 payload/任务与回退方案（M6-1 设计评审把控）。
- **验收标准**：用户对 D1–D7 给出明确选择并留存；M6-1 产出 ADR/设计评审/契约更新（含验收测试矩阵）；M6-2 以真机 git 集成/对抗测试证明 W2 升级为可证明/可声明；在此之前保持 M3-6 现状与 `best_effort/not_provided` 声明。
- **不做的后果**：M6 不启动；W2 持续 `best_effort/not_provided`；M3-7 P1 残余（布局 C/TOCTOU/worktree add 等）保持；若未拍板即宣称 W2 强隔离或生产启用，属于越过决策与证据。

## 6. 旧审批按钮 v2 产品决策

- **现状**：v1 `approve_turn` / `approve_session` 保留、不删除；非沙箱保持现状；沙箱 OutOfLease 默认 allow-once（`o1`），`approve_session` 为 scoped session（精确 `(CanonicalOp, Resources)` scope、绑当前 Attempt + TTL、常量 `30m`），同 scope/同 Attempt/TTL 内免卡（`decision=auto, reason=scoped_session`），换路径/换 Attempt/TTL 到期重新弹卡；`approve_turn` 同 scope 在 turn 内生效、`ClearTurnMemory` 后失效；卡片 Options 保持 v1 `[approve, deny, approve_session, approve_turn]`，不新增未定义按钮（`docs/notes/sandbox-m3-1-a1-card-equivalence.md`、`docs/notes/sandbox-m0-decisions.md` §6、`docs/notes/sandbox-m4-3-downgrade-ui.md`）；旧按钮 v2 仍**待定**。
- **为什么需要用户介入**：旧按钮 v2 是产品交互/授权语义决策（按钮拆分/命名/是否区分 allow-once/session/turn、是否改变非沙箱行为、前端/多语言/文案/兼容性），涉及用户对审批体验与安全默认的偏好；当前口径为「再定」，实现票不应擅自改 v1 契约。
- **需要谁做什么**：用户/产品决定是否启动 v2 设计、v2 按钮集合与语义（含旧 v1 兼容/迁移周期）、是否影响非沙箱模式、是否与 scoped session/Attempt 绑定语义联动；如需变更，另立票做 API/类型/前端/测试/文档更新。
- **前置条件**：明确 v2 需求与 A1 卡片等价性基线不回归（in-lease 两模式相同、out-of-lease 沙箱多一强制卡、forbidden 无卡直接拒）；评估沙箱/非沙箱行为差异与旧客户端兼容；不在未拍板前改按钮契约。
- **精确命令或引用文档**：`docs/notes/sandbox-m0-decisions.md` §6（`approve_turn`/`approve_session` v1）；`docs/notes/sandbox-m3-1-a1-card-equivalence.md`（OutOfLease scoped session、Options v1、未覆盖边界点击/并发/超时）；`docs/notes/sandbox-m4-3-downgrade-ui.md`（v2 待定，本票不越界）；`docs/notes/sandbox-v5-impl-plan.md` 裁决 13。
- **风险与回滚**：擅自改按钮契约会破坏 A1 等价性/旧客户端/现有测试；v2 若扩大 session 免审范围可能弱化安全默认；回滚/兼容策略需保留 v1 解析/旧选项映射（具体由决策后的票定义）；当前保持现状无风险。
- **验收标准**：用户给出 v2 是否做/范围/语义的明确结论并记录；若不做的结论也需记录（继续 v1）；若做，则另立验收包含 A1 三层次、API 向后兼容、浏览器点击/scoped session 边界测试与文档更新。
- **不做的后果**：旧按钮 v2 持续待定；A1 边界中 `approve_session`/`approve_turn` 浏览器点击与并发/超时/过期卡覆盖仍留作残余（M3-7 P1 A1 边界），不影响当前 v1 功能但不扩大验收覆盖。

## 7. scoped session TTL 是否进配置

- **现状**：OutOfLease scoped session TTL 当前为代码常量 `30m`（`sandboxScopedSessionTTL`，未进配置；`docs/notes/sandbox-m3-1-a1-card-equivalence.md` §边界/§69/§123）；只覆盖精确 `(CanonicalOp, Resources)` scope、不跨 Attempt 继承；`sandbox.enabled` 默认 `false`，未改配置默认。
- **为什么需要用户介入**：TTL 长度是产品/安全默认取舍（过长扩大免审窗口，过短造成重复弹卡）；是否暴露到配置会影响配置 schema、验证边界（下限/上限/非法值 fail-closed/未知字段告警）、文档/模板与测试，属产品/配置口径决策。
- **需要谁做什么**：用户决定是否把 TTL 变成配置项、配置键名/所在段、默认值/允许范围/上限、非法值处理（fail-closed/告警忽略）、是否按模式/环境变量覆盖；若决定进配置，另立票实现并保持 `sandbox.enabled=false` 默认与非沙箱行为不变。
- **前置条件**：明确默认值与安全边界（不能无上限或 0 导致无限免审）；与 `Attempt`/turn 语义和 A1 等价性一致；评估配置加载/规范化/模板（`config.example.yaml`）与 `TestConfig_Example` 约束；未拍板前不改代码默认（保持 30m 常量）。
- **精确命令或引用文档**：`docs/notes/sandbox-m3-1-a1-card-equivalence.md`（scoped session 语义、TTL 常量/未进配置说明）；`docs/notes/sandbox-m0-decisions.md` §6；`internal/config`（配置规范/告警模式）；`docs/notes/sandbox-m3-7-gate-status.md` §4.1 A1 边界。
- **风险与回滚**：配置校验过宽可能允许过长/无限 TTL 弱化安全；新增字段需同步模板/文档/测试且不能触发 `on_failure` 等旧问题；回滚为恢复常量默认并清理配置字段（需兼容旧配置告警忽略）；当前不改无风险。
- **验收标准**：用户明确「进配置 / 不进配置（保留常量 30m）」决定并记录；若进配置：默认值/范围/非法值 fail-closed/告警、`config` 单测/示例模板约束、A1 scoped session 测试（TTL 到期换 Attempt 换路径）通过、无敏感默认改变。
- **不做的后果**：TTL 继续为不可调代码常量 `30m`；若生产需要不同窗口只能改代码；该产品决策保持待定，不阻碍现有测试但记录为未决口径。

## 8. 其他需要用户拍板/介入的事项

### 8.1 多用户 / 非 Windows 支持范围

- **现状**：v5 冻结口径为「v1 单用户本机边界；多用户按用户命名空间隔离或明确警告；sandboxd 仅本机，协议不设计为可远程复用」（`docs/notes/sandbox-v5-plan.md`「安装/升级/健康」）；当前 `sandboxd/controlpipe` 非 Windows 为 stub、`daemon.Start` 在非 Windows 返回 `pipe_start_failed`/`ErrUnsupported`，仅交叉编译/配置/单元路径；`sandboxd/daemon` 未决明确「多用户并发实例、真实沙箱账户/SID 解析与跨会话隔离仍待 M5-3/真机验证」；M5-3/M5-6 未决亦记录多用户/多 session 命名空间未覆盖；`sandboxd/config` 的 pipe 留空自动生成随机 nonce 无法被 pieqi 预知（生产需安装器写入配置）。
- **为什么需要用户介入**：是否正式支持多用户/多会话并发、是否支持非 Windows 运行（当前无隔离实现仅 stub）、v1 是否以「单用户本机 + 明确警告」封版，是产品范围/安全承诺决策；决定是否投入开发与测试。
- **需要谁做什么**：用户明确 v1 支持范围（单用户本机/多用户/多会话）与非 Windows 定位（仅构建/不支持沙箱/未来支持）；若要求多用户/多会话，另立设计票定义每用户命名空间/pipe 名/DACL/账户与 SID 解析/数据根隔离/升级与卸载交互；若非 Windows 需支持，另立设计票（当前无实现）。
- **前置条件**：用户范围决定与文档口径（v1 边界/警告）一致；涉及多用户需先明确账户/SID 模型、安装器 per-machine vs per-user、锁/状态/pipe 命名与真实测试；不能把交叉编译通过当作非 Windows 运行支持。
- **精确命令或引用文档**：`docs/notes/sandbox-v5-plan.md`（v1 单用户本机边界、sandboxd 组件化）；`docs/notes/sandbox-m5-6-daemon-host.md` §9（非 Windows stub/多用户）；`docs/notes/sandbox-m5-6-daemon-config.md` §9（多用户/pipe 名）；`docs/notes/sandbox-m5-6-drill-runbook.md` §5（多用户/多实例）；`docs/notes/sandbox-m5-3-installer.md` §8。
- **风险与回滚**：无边界扩大多用户/跨会话可能引入权限/命名冲突/数据根串扰；非 Windows 若误称支持会与实际 stub 不符；当前不改变实现，无回滚风险；后续如扩展需保留单用户默认与 fail-closed。
- **验收标准**：用户明确「v1 单用户本机封版并加警告」或「支持范围扩展 + 设计/验收票」；文档在状态/README/配置注释中体现最终范围；不满足时不得宣称多用户/非 Windows 支持。
- **不做的后果**：范围模糊，可能在多用户/多 session 环境误用单用户假设；非 Windows 行为/文档不一致；不影响当前 M3-7 P0 阻断但属上线范围说明缺口。

### 8.2 独立长存活 `DenyHolderPID` holder 架构

- **现状**：`SrtWinACLBackend` 已有 `HolderPID`/`DenyHolderPID` 字段，生产装配支持 `PIEQI_SANDBOX_DENY_HOLDER_PID` 覆盖（须正整数，默认复用 `HolderPID`，未显式配置时写 warn `sandbox deny holder reuses session holder pid; independent long-lived holder service not wired (pending)`，`docs/notes/sandbox-m5-6-provider-wiring.md`）；**独立长存活 holder 服务/进程未接线**；M5-6 真实门与生产 enabled=true 真实启动门均使用同一测试进程 PID 作 session+deny holder（`docs/notes/sandbox-m5-6-prod-real-gate.md` §5、`docs/notes/sandbox-m5-6-real-gate.md`）；已知约束：srt-win 在 holder 仍有 grant 记录时拒绝 `acl restore`，清理顺序须先撤 allow（`RevokeWrite`/最后 claim `forget`）再 `restore`；同 holder 下 `restore` 与 grant 并存的并发/失败语义未真机验证（`docs/notes/sandbox-m2-11-deny-read-probe.md`、`sandbox-m2-11-hardlink-fix.md`）。
- **为什么需要用户介入**：holder 进程的生命周期/归属/自启/崩溃恢复/安全主体（每用户后台进程？由 sandboxd/登录自启托管？还是其他架构）涉及架构选型与 v1「无 LocalSystem 守护」边界、安装器/服务/自启职责划分和失败恢复语义；若不解决就启用生产，长驻 deny ACE 可能绑定短命 pieqi PID 导致孤儿 deny/restore 失败风险，需用户决策架构与优先级。
- **需要谁做什么**：用户/架构负责人拍板独立 holder 方案：谁启动/托管（如由 sandboxd 每用户后台进程或独立每用户 holder 进程，禁止 LocalSystem 守护与静默提权）、PID/生命周期与崩溃重启/升级 drain/卸载时如何与 deny ACE 对账、与 `HolderPID`/`DenyHolderPID` 语义及清理顺序的关系、`acl restore` 在 grant 存在时的处理策略、是否要求成为 `sandbox.enabled=true` 生产签收前置；随后另立实现票并补真实跨进程验证。
- **前置条件**：明确架构决策与非系统服务边界；定义 holder 启动/健康/崩溃恢复/单实例/状态持久化/升级卸载协作；先复验 `acl restore` 与 grant 并存、跨进程 holder 语义、孤儿 deny 回收；与 M5-3 安装器/登录自启接线协调；不改变当前默认 `sandbox.enabled=false`；不伪造独立 holder。
- **精确命令或引用文档**：`docs/notes/sandbox-m5-6-provider-wiring.md` §1/§5（env 入口/默认复用 warn/未决）；`docs/notes/sandbox-m5-6-prod-real-gate.md` §5（同测试 PID 作 session+deny holder）；`docs/notes/sandbox-m5-6-real-gate.md` §5（同 holder 清理顺序）；`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`（`acl restore` 与 grant 约束）；`docs/notes/sandbox-m5-6-doctor-wiring.md`（holder PID 配置映射）；`docs/notes/sandbox-v5-plan.md`（sandboxd 两层、无 LocalSystem 守护）。
- **风险与回滚**：若 holder 进程崩溃/被回收，deny ACE 可能长期绑定已死 PID 导致后续 `acl stamp/restore` 失败或孤儿 ACL 残留；若由高权限服务托管可能违反无 LocalSystem 设计与提权边界；回滚：保持当前默认复用 holder PID 并在启动日志告警（现状），清理时按先撤 allow 再 restore 的既有语义并在失败时保持 deny fail-closed；实现后需保留显式 feature/配置门与回退。
- **验收标准**：用户拍板 holder 架构与是否作为生产启用前置；若实现：独立跨进程 holder 在真实 srt-win 下通过 `acl stamp`/deny-read/deny-write/清理（先 forget 后 restore）/`acl restore` 与 grant 并存/崩溃恢复/升级 drain/卸载/孤儿 reaper 真机验证；启动日志不再出现待接线告警；不违反无 LocalSystem 守护边界；文档/状态同步。
- **不做的后果**：继续保持「复用会话 holder PID + 启动 warn + 仅临时布局同 PID 验证」；生产 `enabled=true` 若直接使用短命 pieqi PID 作为 deny holder 的可靠性/清理语义未证明；M3-7 独立长存活 `DenyHolderPID` 未决保持（G7/G12 残余），不得宣称生产关闭。

---

## 9. 本清单边界与红线声明

- 本清单仅汇总与引用，**不授予任何授权、不执行任何系统变更/提权/安装/证书操作/真实审计策略变更/真实 schtasks/服务/注册表/Startup 写入/真实 `~/.pieqi` 写入**；不重启/停止/杀死 pieqi、不调 `/api/admin/restart`、不访问运行中 pieqi/3000、不绑 3000、不跑 e2e、不执行真实 srt-win/MCP/机器级命令；`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false` 默认保持；临时目录 `.tmp-gate-adr` 结束删除。
- 上述尚未完成事项（尤其 §3–§4 P0；§1 G3-C 与 §2 M5-0A 个人自用豁免已于 2026-12-17 完成/决策，不再列为待办）未完成并通过证据复核前，**M3-7 不得签通过**、`sandbox.enabled` 保持 `false`；不得伪造完成状态或用临时目录/fake/dry-run/占位命令冒充真实授权/证书/提权/系统服务/登录自启/`~/.pieqi` 部署/真机演练结果。任何签收须由用户在全部阻断项关闭并复核证据后另行确认。
- 本清单只更新文档（新增本文件、`docs/notes/sandbox-m6-layout-d-decision.md`，更新 `docs/notes/sandbox-m3-7-gate-status.md`、`docs/notes/sandbox-m2-landing.md` 与只读脚本），未修改生产/测试代码；仅本地 commit，未 push、未打 tag。
