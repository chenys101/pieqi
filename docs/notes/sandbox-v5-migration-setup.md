# srt-win 部署迁移、升级、卸载与 `pieqi sandbox setup`（契约 v5 P2/P4）

本文档给出旧机器从 legacy `C:\ProgramData\pqsrt\srt-win.exe` 迁移到
`HKLM\SOFTWARE\pieqi\srt` 注册表契约的可执行顺序，以及 `pieqi sandbox setup`
的 `--register` / `--migrate` / `--upgrade` / `--uninstall` 用法、退出码/原因码、
ACL 目标与注册表提交/回滚顺序。

> 本仓库批次的单测只用 fake/临时目录，不会访问真实 HKLM、修改真实 ACL、执行
> 真实 srt-win 或安装 `srt-win`。真实机器执行与验收在部署批次由用户批准后进行。

## 1. 迁移顺序（旧机器）

1. 升级 pieqi 到包含 `sandbox setup` 的版本。
2. 诊断（只读，不写系统）：
   ```bash
   pieqi sandbox doctor --json
   pieqi sandbox status --json
   ```
   旧机器注册表键不存在时 resolver 走 legacy 回退，`resolver.source` 为
   `legacy` 且 `resolver.warning` 带弃用告警（`source=legacy` 可作为脚本断言）。
3. **提权**执行注册（必须在管理员/提权终端）：
   ```bash
   pieqi sandbox setup --register
   # 或显式指定目录/版本：
   pieqi sandbox setup --register --install-dir "C:\ProgramData\pqsrt" --json
   ```
   - 若 `doctor` 显示 `trust.reason_code=srt_win_acl_insecure`，这是本批解决的
     真实现网阻断点：旧 `C:\ProgramData\pqsrt` 目录带有继承的 `Users:(CI)(WD,AD,WEA,WA)`。
     升级后 trust 校验会拒绝该 ACL；必须先运行 `setup --register` 加固目录与
     `srt-win.exe` 的受保护 DACL，再让 trust 校验通过，不能通过放宽校验绕过。
4. 再次诊断：
   ```bash
   pieqi sandbox doctor --json
   ```
   期望 `healthy=true`、`resolver.source=registry`、`trust.status=PASS`。
5. 重启 pieqi 服务（让服务端重新装配沙箱解析/授权）。重启前确认无在途任务；
   提交/编译/重启顺序遵循仓库 `AGENTS.md` 的发版纪律。

### 迁移前后脚本断言示例

```powershell
# 迁移前：resolver.source=legacy（registry 契约缺失的迁移期兼容）
$before = pieqi sandbox status --json | ConvertFrom-Json
if ($before.resolver.source -ne "legacy") { throw "expected legacy source" }
if (-not $before.resolver.warning) { throw "expected legacy deprecation warning" }

# 提权执行
pieqi sandbox setup --register --json

# 迁移后：resolver.source=registry 且健康
$after = pieqi sandbox doctor --json | ConvertFrom-Json
if ($after.resolver.source -ne "registry") { throw "expected registry source" }
if (-not $after.healthy) { throw "doctor not healthy after setup" }
```

`pieqi sandbox status --json` 始终返回 0（信息性）；`pieqi sandbox doctor --json`
在 `healthy=false` 时返回 1。两者都不受 `sandbox.enabled=false` 限制。

## 2. `pieqi sandbox setup` 用法

```
usage: pieqi sandbox setup [--register|--migrate|--upgrade|--uninstall] [--install-dir <abs>] [--version <v>] [--force] [--json]
```

- 动作（互斥；同时给多个动作参数 → 退出码 2）：
  - 无动作参数、`--register`、`--migrate` 均表示 **register**（`--migrate`
    是迁移别名；首次登记/修复，不执行卸载/升级 grant 清理）。
  - `--upgrade`：升级已有完整契约（见 §5）。
  - `--uninstall`：先清 pieqi 持久 grant（仅当 srt-win 已信任），再删除
    `HKLM\SOFTWARE\pieqi\srt`（见 §6）。
- `--install-dir <abs>`：待登记安装目录（本地绝对固定路径，拒绝 UNC/设备/相对/
  reparse/卷根），目录下固定查找 `srt-win.exe`。省略时使用 legacy
  `C:\ProgramData\pqsrt`。仅 register/upgrade 使用。
- `--version <v>`：显式版本；省略时在 trust 校验通过后查询已验证 exe；仍未知时
  写入显式占位符 `unknown`（不猜版本；resolver 要求 Version 非空）。
- `--force`：仅 register 用于覆盖与本次请求不一致的既有注册表契约；默认拒绝覆盖并返回
  `setup_registry_conflict`。
- `--json`：输出结构化 JSON（与文本输出等价，均不含 SID/token 明文）。
- 需要提权管理员令牌；非提权立即返回 `elevation_required`，不触碰 ACL/注册表/文件/
  srt-win。

### 退出码

| 退出码 | 含义 |
|---|---|
| 0 | 成功（含幂等无变更；uninstall 在注册键不存在时也算成功） |
| 1 | 失败；输出含结构化 `reason_code`（例如 `elevation_required`） |
| 2 | 用法/参数错误（含动作参数互斥冲突） |

### 主要原因码

| 原因码 | 含义 |
|---|---|
| `elevation_required` | 未提权/非管理员令牌，零副作用失败 |
| `srt_win_reparse_rejected` / `srt_win_path_invalid` | 安装目录或 exe 路径含 reparse / 非法本地绝对路径 |
| `setup_install_dir_missing` / `setup_install_dir_not_directory` | 安装目录不存在/不是目录 |
| `setup_install_exe_missing` / `setup_install_exe_is_directory` | `srt-win.exe` 缺失/是目录 |
| `sid_invalid` / `sid_broad_rejected` | 显式 `PIEQI_SANDBOX_USER_SID` 非法或为宽泛主体 |
| `setup_acl_inspect_failed` / `setup_acl_harden_failed` / `setup_acl_verify_failed` | ACL 读取/加固/回读失败（失败时尝试回滚旧 DACL） |
| `setup_acl_rollback_failed` | 回滚旧 DACL 失败（附 warning；仍 fail-closed） |
| `srt_win_hash_mismatch` / `srt_win_acl_insecure` / `srt_win_owner_untrusted` 等 | 批次 1 trust 校验失败（原样透传结构化 trust 码） |
| `setup_registry_read_failed` / `setup_registry_security_failed` | 注册表读取/建键+安全描述符设置失败 |
| `setup_registry_conflict` | 既有契约不一致且未给 `--force`（不静默覆盖） |
| `setup_registry_write_failed` / `setup_registry_verify_failed` | 写值/回读校验失败；保证 `Complete!=1` |
| `setup_registry_rollback_failed` | 注册表回滚清理失败（附 warning） |
| `setup_final_verify_failed` | 最终 resolver/注册表校验失败（若本次已提交则回滚为 `Complete=0`/删键） |
| `setup_upgrade_no_contract` | `--upgrade` 时不存在既有注册表契约（首次安装请用 `--register`） |
| `setup_upgrade_contract_invalid` | `--upgrade` 时既有契约不完整（`Complete!=1`）或字段非法（不触碰 ACL/注册表） |
| `setup_uninstall_srt_unverified` | 卸载时 srt-win 不可信/未验证：**不执行** srt-win；仍删除注册键，并明确报告未做 grant/账户清理（`grants.status=skipped_unverified`） |
| `setup_uninstall_grant_query_failed` | 已信任 exe 但 `srt-win status` 查询持久 grant 失败；未删注册键（fail-closed，可重试） |
| `setup_uninstall_grant_forget_failed` | 对某个 pieqi 持久 grant 执行 `acl forget` 失败；未删注册键（fail-closed，残留列在 `grants.residual`） |
| `setup_uninstall_grant_cleaner_unavailable` | 已信任 exe 但未配置 grant cleaner（内部依赖缺失，未删注册键） |
| `setup_uninstall_grant_residual` | 警告级原因码：存在无法归属 pieqi 或 pending 的持久 grant，已保留并报告残留（不猜、不删除） |
| `setup_registry_delete_failed` / `setup_registry_delete_verify_failed` | 删除注册键失败 / 删除后回读仍存在 |

## 3. 严格执行顺序

1. **提权检查**：未提权立即 `elevation_required`，零副作用。
2. **定位安装**：校验本地绝对路径、存在性、非目录、路径链无 reparse。
3. **ACL 加固（先于 trust 的 ACL 项）**：
   - 对安装目录与 `srt-win.exe` 设置**受保护 DACL**
     （`PROTECTED_DACL_SECURITY_INFORMATION`，断开继承）。
   - Owner 保持/设为 `SYSTEM` 或 `Administrators`。
   - 目标 ACE（SDDL 等价模板，`<SANDBOX_SID>` 为真实沙箱 SID 占位）：
     - 文件：`O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)`，若 SID 可用再追加
       `(D;;0x000D0156;;;<SANDBOX_SID>)(A;;FRFX;;;<SANDBOX_SID>)`
     - 目录：同上但 ACE 带 `OICI`（`SUB_CONTAINERS_AND_OBJECTS_INHERIT`）继承标记。
     - 实际由 `ACLFromEntries` 构造：`SYSTEM: Full`、`Administrators: Full`、
       `Users: RX`（无写/追写/删除/删子/改权限/改属主），并移除继承来的
       `Users:(CI)(WD,AD,WEA,WA)`；沙箱 SID 可用时加 `srt-sandbox: RX` +
       显式 `DENY Write/Append/WriteEA/WriteAttributes/Delete/DeleteChild/WriteDAC/WriteOwner`
       （不含读/执行位）。
   - SID 来源：先看显式 `PIEQI_SANDBOX_USER_SID`（经 `ValidateSandboxSID` 校验）；
     否则在 trust 校验通过后才允许执行 `srt-win status` 发现 SID，并再次加固以加入
     沙箱 ACE（随后重新做 trust 校验）。无法获得 SID 时**不伪造**，先按无沙箱授权
     加固，并在结果中给出 `sandbox_sid_applied=false` 与需重跑/校验（或由 srt-win
     profile grant 处理）的明确提示。
   - 加固后立即回读验证：Owner 可信、DACL 受保护且无继承 ACE、无普通用户写
     allow ACE、`Users/Authenticated Users` 仅有 RX、沙箱 SID 存在时具备 RX 与显式
     deny-write。验证或加固失败时回滚到旧 DACL（若可）并 fail-closed。
4. **信任校验**：使用批次 1 trust 验证 exe（路径/reparse/句柄最终路径/哈希允许
   清单/Owner+DACL）；`ExeSHA256` 取自验证通过的小写哈希。trust 失败时回滚 ACL。
5. **状态查询/SID 发现（可选）**：仅在 trust 通过后执行；版本来源优先级
   `--version` → exe 状态查询 → `unknown`。
6. **注册表登记**（`HKLM\SOFTWARE\pieqi\srt`，`KEY_WOW64_64KEY`）：
   - 建键并显式设置安全描述符：Owner `Administrators`；`SYSTEM`/`Administrators`
     `KEY_ALL_ACCESS`；`Users` `KEY_READ`；禁止普通用户写/DELETE/WDAC。
     SDDL：`O:BAD:P(A;CI;KA;;;SY)(A;CI;KA;;;BA)(A;CI;KR;;;BU)`。
   - 提交顺序：`EnsureKey`（建键+安全描述符）→ `Complete=0(DWORD)` →
     `Schema=1(DWORD)` → `InstallPath`（无尾分隔符绝对路径）→ `Version` →
     `ExeSHA256`（小写 64 hex）→ 回读校验（此时 `Complete` 必须为 0）→
     **最后** `Complete=1(DWORD)` → 回读校验全部字段。
   - 任一步失败：本次新建键则删键；既有键则确保 `Complete=0`（必要时删键）；
     任何失败路径都不会留下 `Complete=1`。
   - 幂等：已存在且与请求一致的完整契约 → 不写注册表，校验后成功（`registry.action=unchanged`）；
     不一致且无 `--force` → `setup_registry_conflict` 拒绝覆盖。
7. **最终校验**：用 resolver 验证注册表契约（屏蔽 override 环境变量，专门验证
   `HKLM` 契约）→ `source=registry`、路径/版本/哈希一致；若失败且本次修改过注册表，
   回滚为 `Complete=0`/删键。

## 4. 升级（`pieqi sandbox setup --upgrade`）

升级用于已有完整 `HKLM\SOFTWARE\pieqi\srt` 契约的机器（例如替换 `srt-win.exe`
或迁移到新安装目录）。它与 `--register` 的差别是：

1. **提权检查**（同 register，非提权零副作用）。
2. **校验当前契约**：读取既有注册表契约，要求存在、`Complete=1`、`Schema=1`、
   `InstallPath` 为合法本地绝对非卷根路径、`Version` 非空且无控制字符、
   `ExeSHA256` 为 64 位 hex；否则返回 `setup_upgrade_no_contract` /
   `setup_upgrade_contract_invalid`，**在触碰 ACL/trust 之前失败**。
3. **校验新 exe/ACL**：与 register 相同顺序（路径/reparse → 受保护 DACL 加固与
   回读 → trust 校验 → SID/版本查询），失败回滚 ACL。
4. **更新契约（Complete=0 → 字段 → 回读 → Complete=1 → 回读）**：
   `EnsureKey`（显式安全描述符）→ `Complete=0` → `Schema` → `InstallPath` →
   `Version` → `ExeSHA256` → 回读校验（`Complete` 必须为 0 且字段为新值）→
   `Complete=1` → 回读校验全部字段。结果 `registry.action=upgraded`。
5. **失败保留旧契约完整状态**：本次升级写注册表后任一步失败（写值失败、
   pre-commit 校验失败、`Complete=1` 写失败、post-commit 校验失败、最终 resolver
   校验失败），都会回滚为**旧契约的完整状态**：先写 `Complete=0`，再写回旧
   `Schema`/`InstallPath`/`Version`/`ExeSHA256`，最后写 `Complete=1` 并回读校验。
   回滚成功标记 `registry.rolled_back=true`；回滚本身失败附
   `setup_registry_rollback_failed` 与 warning（仍 fail-closed）。
6. **幂等**：既有契约与新安装完全一致时 `registry.action=unchanged`，不写注册表。
7. `--upgrade` 不需要 `--force`；`--force` 只影响 `--register` 的冲突覆盖语义。

## 5. 卸载（`pieqi sandbox setup --uninstall`）

卸载只移除 **pieqi 自己的注册表契约与可归属的持久 grant**，不是 `srt-win`
卸载器。严格顺序（fail-closed）：

1. **提权检查**：非提权立即 `elevation_required`，零副作用（不读注册表、不调
   cleaner、不验证 exe）。
2. **读取当前契约/resolver 状态**（只读）：读取 `HKLM\SOFTWARE\pieqi\srt` 契约；
   有 resolver 时调用 resolver 解析当前部署（resolver 内部只做路径/信任校验，
   **不执行** srt-win）。
3. **验证候选 srt-win 可执行文件**（只 stat/校验，不执行）：
   - 若 resolver 给出路径，或注册表契约给出合法 `InstallPath\srt-win.exe`，
     调用 trust verifier 校验。
   - **不可信/未验证**：绝不执行该 exe；跳过 grant 查询/清理，输出
     `grants.status=skipped_unverified`、
     `grants.reason_code=setup_uninstall_srt_unverified`、明确 warning
     （srt-win 未验证，未执行 grant 清理/账户清理），**仍然删除注册表契约**；
     不得静默声称清理完成。
4. **已信任时清理持久 grant（在删除注册键之前）**：
   - 通过已信任 exe 执行 `srt-win status`，解析
     `user.persistent_grants.{state,roots,pending}`（命令与输出格式来自仓库
     已有实测：`docs/notes/sandbox-m2-0-spike-result.md`、
     `docs/notes/sandbox-m3-5-g10-fix.md`；不臆造新命令）。
   - 归属判定**保守**：只对可归属 pieqi 的根执行
     `srt-win acl forget --json <path>`（持久根的官方移除方式；`acl revoke`
     只作用于 holder 会话 claim，且仓库实测 `acl revoke` 不触碰 persistent
     root）。当前生产归属来源：`<dataRoot>/sandbox/shared_roots.json`
     记录的 shared roots，以及 `<dataRoot>/sandbox/` 前缀下的任务私有根。
   - 不属于 pieqi（`not_pieqi_owned`）或无法判断归属（`ownership_unknown`）
     的根**一律不删除**，列入 `grants.residual` 并给出
     `setup_uninstall_grant_residual` 警告；`pending` 根同样作为残留报告。
   - 幂等：`acl forget --json` 返回 `removed` 或 `absent` 均视为成功。
   - 失败分类：`status` 查询失败 → `setup_uninstall_grant_query_failed`；
     `acl forget` 失败/输出非法/缺目标路径 → `setup_uninstall_grant_forget_failed`；
     两类失败都**不删除注册键**（保留状态供重试），残留列入 `grants.residual`。
5. **删除 `HKLM\SOFTWARE\pieqi\srt`**（64 位视图）：存在则 `DeleteKey` 并回读确认
   键不存在；不存在视为已清理成功（`registry.action=absent`，幂等，不调用删除）。
   删除失败 `setup_registry_delete_failed`；回读仍存在
   `setup_registry_delete_verify_failed`。
6. **结构化输出**：`grants`（`status`/`state`/`found`/`cleaned`/`residual`/
   `reason_code`/`note`）、`registry.action`（`deleted`/`absent`）、`boundaries`、
   `warnings`、`reason_codes`；文本输出对应 `GRANTS_*`、`GRANT_CLEANED=`、
   `GRANT_RESIDUAL=... reason=...`、`BOUNDARY=` 行。

### 残留边界（谁负责清理）

| 对象 | `setup --uninstall` 行为 | 责任方 |
|---|---|---|
| `HKLM\SOFTWARE\pieqi\srt` 注册键 | 删除（幂等） | pieqi（本命令） |
| pieqi 可归属持久 grant（shared roots / dataRoot 任务根） | `acl forget --json <path>`（幂等） | pieqi（本命令） |
| 无法归属 pieqi 的持久 grant | **保留**，`grants.residual` + warning | 人工核对后自行 `srt-win acl forget --json <path>` |
| 任务 worktree 等不在台账中的持久 grant | **保留**并报告 `ownership_unknown`（不猜） | 人工核对后清理 |
| `srt-win.exe` 二进制 | **不删除** | srt-win 安装器 / 人工 |
| `srt-win` 沙箱账户（`srt-sandbox`）与系统级安装（WFP/profile/`HKLM\SOFTWARE\sandbox-runtime`） | **不删除** | srt-win 安装器 / 人工 |
| pieqi 业务数据（`~/.pieqi`、任务库） | **不删除** | 用户自行决定 |

### 失败恢复

- 非提权：无任何副作用。
- exe 不可信：仅删除注册键，grant/账户清理未执行且显式报告；之后可修复
  trust/ACL 后重跑以清理 grant（若注册键已删，仍会尝试从契约/resolver 候选
  验证 exe；无候选时继续报告未验证）。
- grant 查询/forget 失败：注册键保留，修复后重跑即可（`absent` 幂等）。
- 注册键删除失败：键仍在，重跑重试；删除后回读失败明确报
  `setup_registry_delete_verify_failed`，不得假定已删除。
- 重复执行：注册键已不存在 + 无 pieqi 持久 grant 时返回成功
  （`registry.action=absent`、`grants.status=cleaned`）。

## 6. 与 ADR-0026 的对应

- ADR-0026 明确「`kept write grant` 落的是目录 ACL + sandbox 用户，与 session
  无关」且 `acl grant --persistent` 的持久根不会被 `acl revoke` 撤销（见
  `docs/adr/0026-task-sandbox-and-workspace-isolation.md` D2、§G10 修复记录）。
  因此卸载/升级必须先处理持久 grant：`acl forget --json <path>` 是移除
  persistent root 的方式；本批在删除注册键前执行，且仅针对可归属 pieqi 的根。
- ADR-0026 的 G10/G13 结论绑定当前已安装形态：升级/重装 `srt-win` 或改变
  账户/ACL/WFP/profile/grant 状态后，仍需复跑
  `scripts/windows/g13-negative-probe.ps1`（见 ADR-0026 与
  `docs/notes/sandbox-g13-negative-probe.md`）。
- ADR-0026 的部署前提（`srt-win.exe` 必须在沙箱账户可读路径、安装需真正提权
  令牌、junction 下 `profile grant` 静默失效等）仍由 `--register` 的受保护 DACL
  与 `doctor` 诊断承接；本批不改真实系统 ACL/注册表。

## 7. 真机部署验收步骤（留待用户批准后执行）

本批**未做真机执行**。在 30 机器上按以下顺序验收（先备份/记录当前状态）：

1. 记录基线：`pieqi sandbox status --json`、`pieqi sandbox doctor --json`、
   `srt-win status`（只读）。
2. 提权执行 `pieqi sandbox setup --register --json`（迁移/修复 ACL 与注册表），
   确认 `status=ok`、`registry.action=created|updated|unchanged`、
   `final_verification.ok=true`。
3. 复跑 `pieqi sandbox doctor --json`：期望 `healthy=true`、
   `resolver.source=registry`、`trust.status=PASS`。
4. 按仓库发版纪律提交/编译/重启 pieqi 服务；重启前确认无在途任务。
5. 升级演练（如适用）：提权 `pieqi sandbox setup --upgrade --json`，确认
   `registry.action=upgraded` 且 `doctor` 仍健康。
6. 卸载演练（在可丢弃环境）：提权 `pieqi sandbox setup --uninstall --json`，
   确认 `registry.action=deleted`、`grants.status` 与 `grants.residual` 符合预期；
   再执行一次验证幂等（`registry.action=absent`）；人工核对 `srt-win status`
   与残留边界表。
7. 升级/重装后复跑 G13 负探针与 G10 撤销探针，记录原始输出。
