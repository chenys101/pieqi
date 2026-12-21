# srt-win 部署迁移与 `pieqi sandbox setup`（契约 v5 P2）

本文档给出旧机器从 legacy `C:\ProgramData\pqsrt\srt-win.exe` 迁移到
`HKLM\SOFTWARE\pieqi\srt` 注册表契约的可执行顺序，以及 `pieqi sandbox setup`
的用法、退出码/原因码、ACL 目标与注册表提交/回滚顺序。

> 本仓库批次的单测只用 fake/临时目录，不会访问真实 HKLM、修改真实 ACL 或安装
> `srt-win`。真实机器执行与验收在后续批次进行。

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
usage: pieqi sandbox setup [--register|--migrate] [--install-dir <abs>] [--version <v>] [--force] [--json]
```

- 动作：无动作参数、`--register`、`--migrate` 均表示 **register**（`--migrate`
  是迁移别名，不执行卸载/升级 grant 清理）。
- `--install-dir <abs>`：待登记安装目录（本地绝对固定路径，拒绝 UNC/设备/相对/
  reparse/卷根），目录下固定查找 `srt-win.exe`。省略时使用 legacy
  `C:\ProgramData\pqsrt`。
- `--version <v>`：显式版本；省略时在 trust 校验通过后查询已验证 exe；仍未知时
  写入显式占位符 `unknown`（不猜版本；resolver 要求 Version 非空）。
- `--force`：仅用于覆盖与本次请求不一致的既有注册表契约；默认拒绝覆盖并返回
  `setup_registry_conflict`。
- `--json`：输出结构化 JSON（与文本输出等价，均不含 SID/token 明文）。
- 需要提权管理员令牌；非提权立即返回 `elevation_required`，不触碰 ACL/注册表/文件。

### 退出码

| 退出码 | 含义 |
|---|---|
| 0 | 成功（含幂等无变更） |
| 1 | 失败；输出含结构化 `reason_code`（例如 `elevation_required`） |
| 2 | 用法/参数错误 |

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

## 4. 本批不实现（留给后续批次）

- uninstall/upgrade 的持久 grant 清理执行；
- 许可/SBOM 审计；
- 真实机器回滚演练；
- 不自动删除沙箱账户或已有授权。
