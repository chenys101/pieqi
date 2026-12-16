# M2-11 显式 deny-read/deny-write 真机探针与落地记录

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`，基线 `f6227b8`）
- 配套：
  - 代码：`internal/sandbox/secret.go`、`acl.go`、`lease_apply.go`、`reaper.go`、`forbidden.go`、`fs_service.go`、`reparse_windows.go`/`reparse_other.go`、`secret_deny_test.go`
  - 口径：`docs/notes/sandbox-m0-decisions.md` §14、`docs/adr/0026-task-sandbox-and-workspace-isolation.md` 修订 v4、`docs/notes/sandbox-g13-negative-probe.md`、`docs/notes/sandbox-m2-landing.md`
- 红线声明：真实 srt-win 操作仅限自建临时目录 `D:\code\go\pieqi-v5\.tmp-m2-11\`；未对 `C:\Users`、`~`、仓库、服务或 `C:\ProgramData` 授权/deny；未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未改系统账户、防火墙、注册表；未写真实 `~/.pieqi`；未重启/停止 pieqi、未调 `/api/admin/restart`、未绑定 3000、未跑 e2e、未碰 `D:\code\go\pieqi`、未 `git push`。临时目录已在取证后删除。

## 1. 结论速览（expected vs actual）

| # | 探针项 | 预期 | 实测 | 关键证据 |
|---|---|---|---|---|
| 1 | 显式 deny-read 阳性/阴性 | 未 deny 可读；deny 后沙箱读失败；宿主可读 | **符合** | 未 deny 读 `EXIT=0`；`--deny-read` 与 `acl stamp` 后 `EXIT=1`；宿主 `Get-Content` 成功 |
| 2 | junction 双路径 | 只 deny link / 只 deny target / 同时 deny 时 link 与 target 路径均被拒 | **符合（srt-win 跟随 junction 落到 target）** | 三种场景读 link 与 target 均 `EXIT=1`；restore 报 target 路径 `p2t` revoked |
| 3 | 硬链接 | deny 原路径后硬链接读被拒 | **有条件通过 + 残余缺口** | 多链接文件 `acl stamp` 直接拒绝（exit 1，回滚）；目录 deny 只拦目录路径，外部既有硬链接仍可读（exit 0）；先 stamp 单链接文件后新建硬链接被拒（exit 1） |
| 4 | 子目录继承 | 目录 deny 后子目录/新文件读失败 | **符合** | 目录 ACE `(OI)(CI)(N)`；子文件继承 `(I)(N)`；既有/新建子目录与文件读均 `EXIT=1` |
| 5 | ACE 顺序 / 显式 allow 覆盖 | deny 后显式 `acl grant` allow read 不应可读（或记录缺口） | **符合：allow 不覆盖 deny** | deny 后 `acl grant` exit 0，但沙箱读仍 `EXIT=1` |
| 6 | 任务间同 SID 影响 | A 持 deny 时 B 读失败；B allowRead 不能覆盖；A 释放且无 holder 后 B 可读 | **符合（确认非任务级隔离）** | 同一 `srt-sandbox` SID：A/B 读均 `EXIT=1`；A restore 后 B 读 `EXIT=0` |
| 7 | ACL 生命周期/引用计数 | 两 holder 部分释放不撤销、全释放撤销、重复释放幂等、无持久残留 | **符合** | A restore 报 `stillHeld`、读仍 `EXIT=1`；重复 restore `[]` exit 0；B restore 报 `revoked`、读 `EXIT=0`；`status persistent_grants.state=none` |
| 8 | 写保护 denyWrite | denyWrite 后沙箱写被拒、宿主可写；非 deny 目录写为基线 | **符合** | 基线写 `EXIT=0`；denyWrite 后沙箱写/`--deny-write` `EXIT=1`；宿主写 `EXIT=0`；读仍 `EXIT=0` |
| 9 | 管理面回归 | G13 负探针脚本仍通过 | **符合** | `scripts/windows/g13-negative-probe.ps1 -TempRoot .tmp-m2-11\g13` → `G13_OK`、exit 0 |

## 2. 探针环境与命令模板

- 机器：Windows 11；`srt-win.exe` 位于 `C:\ProgramData\pqsrt\srt-win.exe`；沙箱账户 `cys\srt-sandbox`。
- SID（`srt-win status` → `user.user.sid`）：`S-1-5-21-516428644-1466633620-1238176749-1006`。
- 会话/持有者约束：每个脚本/进程内使用自身 `$PID` 作为 `--holder-pid` 完成 grant/stamp→exec→revoke/restore；`try/finally` 清理。探针全程无 `--persistent` grant（除 G13 脚本自身按原样在自建临时根内做），结束后 `status` 确认 `persistent_grants.state=none`、`profile_grant.state=none`。
- 通用命令形态（路径 `<P>` 均在 `.tmp-m2-11` 下）：

```powershell
# 宿主读取（阳性对照）
Get-Content -Raw -LiteralPath <P>

# 沙箱读（无 grant / 无 --held-by，同样以 srt-sandbox 身份）
srt-win exec --quiet --allow-loopback --write-restricted-token -- `
  C:\Windows\System32\cmd.exe /c type <P>

# per-exec deny-read / deny-write
srt-win exec --quiet --allow-loopback --write-restricted-token --deny-read <DIR> -- `
  C:\Windows\System32\cmd.exe /c type <P>
srt-win exec --quiet --allow-loopback --write-restricted-token --deny-write <DIR> -- `
  C:\Windows\System32\cmd.exe /c <写命令>

# 会话级 deny（stdin JSON；acl --help / acl stamp --help 字段为 denyRead/denyWrite）
'{"denyRead":["D:\\code\\go\\pieqi-v5\\.tmp-m2-11\\p1"],"denyWrite":[]}' |
  srt-win acl stamp --holder-pid <PID> --sandbox-user-sid <SID>

# 会话级 allow / 释放（注意：restore 要求 holder 无 grant 记录）
'{"read":["<DIR>"],"write":["<DIR>"]}' |
  srt-win acl grant --holder-pid <PID> --sandbox-user-sid <SID>
srt-win acl revoke  --holder-pid <PID> --sandbox-user-sid <SID> --json
srt-win acl restore --holder-pid <PID> --sandbox-user-sid <SID> --json
```

沙箱拒绝输出的中文在工具回传编码下显示为乱码（`OUT=�ܾ����ʡ�`），判定以 `EXIT=1` 与 Windows「拒绝访问。」语义为准；下表保留 exit 与关键英文/结构化输出。

## 3. 逐项实测证据

### 3.1 项 1：显式 deny-read 阳性/阴性

原始输出（脚本 `probe_nogrant.ps1`，PID=2512）：

```text
BASELINE_READ EXIT=0 OUT=PROBE_SECRET_1
BASELINE_HOST_READ EXIT=0 OUT=PROBE_SECRET_1
EXEC_DENY_READ_FLAG EXIT=1 OUT=拒绝访问。      # --deny-read .tmp-m2-11\p1
READ_AFTER_EXEC_FLAG EXIT=0 OUT=PROBE_SECRET_1 # per-exec 自动释放
STAMP_DENY_READ EXIT=0 OUT=srt-win: acl stamp (deny-ace) — 1 target(s) → 2 ACE(s) (2 fresh)
STAMPED_READ EXIT=1 OUT=拒绝访问。
STAMPED_HOST_READ EXIT=0 OUT=PROBE_SECRET_1
RESTORE_ITEM1 EXIT=0 OUT=... [{"path":"\\\\?\\D:\\...\\p1","status":"revoked"},{"path":"\\\\?\\D:\\...\\.tmp-m2-11","status":"revoked"}]
READ_AFTER_RESTORE EXIT=0 OUT=PROBE_SECRET_1
```

结论：显式 deny-read 生效；宿主不属 sandbox SID，仍可读；per-exec 释放后恢复；`acl stamp` 额外在父目录加 `FILE_DELETE_CHILD` deny（2 ACEs 的来源）。

### 3.2 项 2：junction 双路径

构造：`p2t` 真实目录含 `j.txt`；`p2j` 为 `mklink /J p2j p2t` 的 junction。

```text
JUNCTION_HOST_LINK_READ EXIT=0 OUT=JUNCTION_SECRET
J_STAMP_LINK_ONLY EXIT=0 OUT=srt-win: acl stamp ... 1 target(s) → 2 ACE(s) (2 fresh)
J_DENY_LINK_ONLY_VIA_LINK    EXIT=1 OUT=拒绝访问。
J_DENY_LINK_ONLY_VIA_TARGET  EXIT=1 OUT=拒绝访问。
J_RESTORE1 EXIT=0 OUT=... [{"path":"\\\\?\\D:\\...\\p2t","status":"revoked"},{"path":"\\\\?\\D:\\...\\.tmp-m2-11","status":"revoked"}]
J_AFTER_R1_VIA_LINK/TARGET  EXIT=0 OUT=JUNCTION_SECRET
J_STAMP_TARGET_ONLY EXIT=0 ...
J_DENY_TARGET_ONLY_VIA_LINK/TARGET EXIT=1
J_RESTORE2 EXIT=0 ... p2t revoked
J_STAMP_BOTH EXIT=0 ... 1 target(s) → 2 ACE(s) (0 fresh)
J_DENY_BOTH_VIA_LINK/TARGET EXIT=1
J_RESTORE3 EXIT=0 ... p2t revoked
```

结论：只 deny `jlink`、只 deny `p2t`、同时 deny 两者，通过 link 路径与真实路径读都被拒。srt-win `acl stamp` 跟随 junction 把 ACE 落在真实目标 `p2t`，restore 报告目标路径；策略层仍同时登记**给定路径**与**解析后真实目标**（`SecretPolicy.ResolveTargets` 双条目），满足双路径登记要求。

### 3.3 项 3：硬链接（发现两种不同行为与缺口）

构造 `p3\secret.txt` 与 `p3other\hard.txt`（`New-Item -ItemType HardLink`），以及单独目录 `p3b` 的单链接文件。

```text
HL_BASELINE_VIA_ORIG EXIT=0 OUT=HARDLINK_SECRET
HL_BASELINE_VIA_HARD EXIT=0 OUT=HARDLINK_SECRET

# 对已有 2 个硬链接的文件做 acl stamp：拒绝并整批回滚
HL_STAMP_FILE_WITH_2_LINKS EXIT=1
  OUT=srt-win: deny '\\?\D:\...\p3\secret.txt': deny refused:
      '\\?\D:\...\p3\secret.txt' has 2 hardlink(s); ace_holders rows are path-keyed,
      so releasing an alias would prematurely strip the shared deny ACE
  ... 0 ACE(s) (0 fresh, 1 FAILED — rolled back)
HL_AFTER_FAILED_STAMP_VIA_ORIG/HARD EXIT=0 OUT=HARDLINK_SECRET

# 对包含该文件的目录 p3 做 stamp：只拦目录路径，外部硬链接仍可读（缺口）
HL_STAMP_DIR_CONTAINING_ORIG EXIT=0 OUT=... 1 target(s) → 2 ACE(s) (2 fresh)
HL_DIR_DENY_VIA_ORIG EXIT=1 OUT=拒绝访问。
HL_DIR_DENY_VIA_OUTSIDE_HARD EXIT=0 OUT=HARDLINK_SECRET
HL_DIR_DENY_HOST_VIA_HARD EXIT=0 OUT=HARDLINK_SECRET
# 单独 icacls 复查：p3\x.txt 子文件继承显示 cys\srt-sandbox:(I)(DENY)(DC)（未拦读）
HL_RESTORE2 EXIT=0 ... p3 revoked
HL_AFTER_R2_VIA_HARD EXIT=0 OUT=HARDLINK_SECRET

# 先对单链接文件 stamp，再创建硬链接：新硬链接同样被拒
HL_STAMP_SINGLE_LINK_FILE EXIT=0 ... 2 ACE(s)
HL_SINGLE_DENIED_VIA_ORIG EXIT=1
HL_SINGLE_DENIED_VIA_NEW_HARD EXIT=1
HL_SINGLE_HOST_VIA_NEW_HARD EXIT=0 OUT=SINGLE_SECRET
HL_RESTORE3 EXIT=0 ... single.txt revoked
HL_SINGLE_AFTER_R3_VIA_NEW_HARD EXIT=0 OUT=SINGLE_SECRET
```

结论/残余风险：
1. **已有多个硬链接的文件路径无法被 srt-win 单路径 deny**：`acl stamp` 直接拒绝（有意避免 path-keyed holder 提前撤销共享 ACE）。代码层以 `FileIdentity` 识别同身份并 fail-closed；真实后端 apply 失败会让 `LeaseApplyService` fail-closed（任务不启动）。
2. **目录 deny 不覆盖目录外已存在的硬链接**：实测外部硬链接仍可读（exit 0）；该类文件不能被单靠目录 ACE 保护。后续处置：宿主在登记秘密路径时检测 `HardLinkCount > 1` / 枚举硬链接路径；对多链接文件拒绝将其视为受保护秘密（fail-closed）或要求先消除硬链接/迁移到独立目录；不得宣称硬链接自动闭合。
3. 先 stamp 单链接文件后新建的硬链接因共享文件对象被拒（exit 1），即对象级 deny 在无多链接拒绝约束时有效。

### 3.4 项 4：子目录继承

```text
INH_BASELINE EXIT=0 OUT=INHERIT_SECRET
INH_STAMP_DIR EXIT=0 OUT=... 1 target(s) → 2 ACE(s) (2 fresh)
ICACLS_INH=... cys\srt-sandbox:(OI)(CI)(N) | cys\srt-sandbox:(I)(OI)(CI)(DENY)(DC) | ...
# 额外复查子文件： p4\sub\file.txt 继承 cys\srt-sandbox:(I)(N)
INH_SUB_READ EXIT=1 OUT=拒绝访问。
INH_NEW_FILE_READ EXIT=1 OUT=拒绝访问。        # 宿主在 deny 后新建 sub\new-after-deny.txt
INH_NEW_SUB_READ EXIT=1 OUT=拒绝访问。         # 宿主新建 newsub\deep.txt
INH_RESTORE EXIT=0 ... p4 revoked
INH_AFTER_RESTORE EXIT=0 OUT=INHERIT_SECRET
```

结论：srt-win 对目录目标自动加可继承 `(OI)(CI)` ACE 并在父目录加 `FILE_DELETE_CHILD` deny；无需手工传继承标志。既有子文件继承 `(I)(N)`；deny 后宿主新建的文件/子目录也继承 deny，沙箱读失败。

### 3.5 项 5：ACE 顺序 / 显式 allow 覆盖

```text
OV_BASELINE_READ EXIT=0 OUT=OVERRIDE_TEST
OV_STAMP_DENY EXIT=0 OUT=... 1 target(s) → 2 ACE(s) (2 fresh)
OV_DENIED_READ EXIT=1 OUT=拒绝访问。
OV_GRANT_ALLOW_READ EXIT=0 OUT=srt-win: acl grant — 1 path(s) (1 fresh, 0 already held)
OV_AFTER_ALLOW_READ EXIT=1 OUT=拒绝访问。       # allow 未覆盖 deny
OV_REVOKE_FIRST EXIT=0 OUT=... [{"path":"...\\p5","status":"revoked"}]
OV_RESTORE_AFTER_REVOKE EXIT=0 OUT=... p5 revoked, .tmp-m2-11 revoked
OV_AFTER_CLEAN_READ EXIT=0 OUT=OVERRIDE_TEST
```

结论：Windows 显式 deny 优先于显式 allow；沙箱读仍被拒，无「allow 覆盖 deny」缺口。代码层仍实现策略拒绝（`SecretDenyManager.CheckGrant` / `ContainmentPolicy.Secrets` 拒绝与活动 deny 相交的 allow grant），不依赖 OS 顺序。

补充实测的生命周期约束：同一 holder 若仍有 session grant，`acl restore` 会拒绝：
```text
RESTORE_AFTER_ITEM1 EXIT=1
  OUT=srt-win: deny release refused: holder <PID> still has <n> grant(s) recorded; run `acl revoke` first
```
因此清理顺序必须是先 `acl revoke` 再 `acl restore`；代码中 `Revoke/RevokeTask` 先撤 allow 租约 ACL，再释放 secret holder deny。

### 3.6 项 6：同 `srt-sandbox` SID 下两次独立 exec（模拟 Task A / Task B）

使用两个独立存活的 PowerShell 进程：B 以自身 PID 先 `acl grant` allowRead `p6`；A（主进程 PID）再 `acl stamp` denyRead `p6`；两者均执行独立 `exec`：

```text
B_READY PID=22196
GRANT=EXIT=0 OUT=srt-win: acl grant — 1 path(s) (1 fresh, 0 already held)
A_STAMP_DENY EXIT=0 OUT=srt-win: acl stamp — 1 target(s) → 2 ACE(s) (2 fresh)
A_READ_DENIED EXIT=1 OUT=拒绝访问。
B_READ_DENIED_WITH_ALLOW EXIT=1 | OUT=拒绝访问。   # B 持 allowRead grant 仍被 A deny 压过
A_RESTORE_DENY EXIT=0 OUT=... [{"path":"...\\p6","status":"revoked"},...]
B_READ_AFTER_A_RESTORE EXIT=0 | OUT=TASK_B_ALLOW_TEST
B_WORKER_DONE PID=22196
REVOKE_EXIT=0 OUT=srt-win: acl revoke — 1 path(s) ... p6 revoked
```

结论：同一 `srt-sandbox` SID 共享；A 的 deny 使 B 也读不到；B 的 allowRead 不能覆盖 A 的 deny；A 释放 deny 且 B 仍有 allow grant 时 B 读成功。**再次确认 deny-read 不是任务级秘密隔离**。

### 3.7 项 7：两个 holder 的引用计数 / 部分释放 / 幂等 / 清理

两个独立存活 PID（W 后台进程 21940 与 A 主进程）对同一目录 `p7` stamp denyRead：

```text
W_READY PID=21940
STAMP=EXIT=0 OUT=... 1 target(s) → 2 ACE(s) (2 fresh)
A_STAMP_SAME_PATH EXIT=0 OUT=... 1 target(s) → 2 ACE(s) (0 fresh)
READ_WITH_TWO_HOLDERS EXIT=1 OUT=拒绝访问。
A_RESTORE_FIRST EXIT=0 OUT=... [{"path":"...\\p7","status":"stillHeld"},{"path":"...\\.tmp-m2-11","status":"stillHeld"}]
READ_AFTER_A_RELEASE_B_HELD EXIT=1 OUT=拒绝访问。
A_RESTORE_DUPLICATE EXIT=0 OUT=... 0 ACE(s) ... []   # 幂等
READ_AFTER_A_DUPLICATE_RELEASE EXIT=1
W_RESTORE_FIRST EXIT=0 | OUT=... 2 ACE(s) ... [{"path":"...\\p7","status":"revoked"},...]
READ_AFTER_B_RELEASE EXIT=0 OUT=TWO_HOLDER_TEST
W_RESTORE_DUPLICATE EXIT=0 | OUT=... 0 ACE(s) ... []  # 幂等
READ_AFTER_B_DUPLICATE_RELEASE EXIT=0
W_WORKER_DONE ... RESTORE_EXIT=0 ... []
PARENT_REVOKE_IDEMPOTENT EXIT=0 OUT=... 0 path(s) ... []
PARENT_RESTORE_IDEMPOTENT EXIT=0 OUT=... 0 ACE(s) ... []
STATUS_PERSISTENT={"pending":[],"roots":[],"state":"none"}
STATUS_PROFILE={"state":"none"}
```

结论：srt-win 按 holder 引用计数；释放第一个 holder 时 ACE 仍保留（`stillHeld`），只有最后一个 holder 释放才移除（`revoked`）；重复 restore 幂等；最终无 persistent/profile 残留。

### 3.8 项 8：denyWrite 写保护

```text
W_GRANT_WORK EXIT=0 OUT=srt-win: acl grant — 1 path(s) (1 fresh, 0 already held)
W_BASELINE_WRITE EXIT=0 OUT=
W_HOST_SEES_BASELINE=WRITE_OK
W_STAMP_DENY_WRITE EXIT=0 OUT=... 1 target(s) → 2 ACE(s) (2 fresh)
W_SANDBOX_WRITE_DENIED EXIT=1 OUT=拒绝访问。
W_SANDBOX_READ_ALLOWED EXIT=0 OUT=EXISTING
W_HOST_WRITE EXIT=0 OUT=HOST_OK
W_EXEC_DENY_WRITE_FLAG EXIT=1 OUT=拒绝访问。
W_REVOKE_FIRST EXIT=0 OUT=... p8 revoked
W_RESTORE_AFTER_REVOKE EXIT=0 OUT=... wdeny revoked, p8 revoked
STATUS_PERSISTENT={"pending":[],"roots":[],"state":"none"}
STATUS_PROFILE={"state":"none"}
```

结论：非 deny 目录写为基线成功；`denyWrite`（stamp 或 per-exec）后沙箱写被拒；同目录沙箱读仍可；宿主不受沙箱 SID deny 影响可写；清理后无残留。

### 3.9 项 9：G13 管理面回归

复跑固化脚本（临时根限制在 `.tmp-m2-11\g13`，脚本自身 try/finally 清理）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File D:\code\go\pieqi-v5\scripts\windows\g13-negative-probe.ps1 `
  -TempRoot D:\code\go\pieqi-v5\.tmp-m2-11\g13
```

关键输出（exit 0）：

```text
HOST status sid=S-1-5-21-...-1006 allow_loopback=True persistent_grants=none profile_grant=none
PROBE positive-exec-alive exit=0 ... [G13_EXEC_ALIVE]
PROBE sandbox-status exit=1 ... RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)
PROBE sandbox-acl-grant-secret2 exit=1 ... open init-lock ... access denied (os error 5)
PROBE sandbox-acl-stamp exit=1 ...
PROBE sandbox-acl-revoke exit=1 ...
PROBE sandbox-acl-forget exit=1 ...
PROBE sandbox-nested-exec exit=15 ... HKLM\SOFTWARE\sandbox-runtime\Cred: WIN32_ERROR(5)
PROBE write-programdata-pqsrt exit=1 ... [拒绝访问。]
PROBE list-programdata-sandbox-runtime exit=5 expect=non-zero
PROBE ungranted-secret2-read-baseline exit=0 ... [G13_SECRET_BASELINE]
WARNING known baseline: ungranted secret2 is readable (e.g. inherited repo ACL); read isolation requires explicit --deny-read/acl stamp
CLEANUP host acl revoke exit=0
CLEANUP host acl restore exit=0
CLEANUP host acl forget exit=0
CLEANUP removed TempRoot
G13_OK
G13_SCRIPT_EXIT=0
```

结论：G13 负探针仍通过；未授权 secret2 可读基线继续作为 WARNING 记录，强调「未授权 ≠ 不可读」。

## 4. 代码落地（A）

- `internal/sandbox/secret.go`（新增）：
  - `DenySpec{Path,DenyRead,DenyWrite,Reason}` 显式拒绝规格；`SecretPolicy.ResolveTargets()` 对每条规则登记**给定路径**与**解析后真实目标**（跟随 junction/symlink 的授权解析），附带 `FileIdentity`、硬链接数、`Subtree=true`、`Inheritance="(OI)(CI)"`；`denyRead`/`denyWrite` 独立表达。
  - `SecretDenyManager`：`路径(+FileIdentity) → holders(task:<id>:<attempt>) / effective denyRead|denyWrite / revision`；同一 SID 的 backend deny 条目只在引用计数 0→1 时物化、1→0 时撤销；apply/revoke 失败回滚并保持状态不变（fail-closed）；`AddHolder/RemoveHolder/ReleaseTask/ReleaseInactive` 幂等；`CheckResolved/CheckPath/CheckGrant` 提供宿主策略判定（硬链接按 `FileIdentity.Same`，子树按真实路径包含；allow grant 与活动 deny 相交直接拒绝）；`VerifySecretDeny`/`Doctor` 输出结构化 `SecretDenyVerifyReport`，支持 `simulated` 状态自检与注入 `SecretDenyProbe` 的 `real` 负探针。
- `internal/sandbox/acl.go`：
  - `ACLBackend` 扩展 `GrantDenyWrite/RevokeDenyWrite/RestoreDenies`（保留 M2-4 既有 grant 语义）；`FakeACLBackend` 记录 deny-write/restore 并支持失败注入。
  - `SrtWinACLBackend` 映射实际 CLI/JSON：deny apply 走 `acl stamp --holder-pid <DenyHolderPID|HolderPID> --sandbox-user-sid <SID>` + stdin `{"denyRead":[...]}` / `{"denyWrite":[...]}`；`RestoreDenies` 走 `acl restore --holder-pid ... --sandbox-user-sid ... --json`；单路径撤销因 srt-win 仅 holder 级 restore，采用「restore → 重 stamp 剩余路径」并维护本地追踪集（失败 fail-closed）。`DenyHolderPID` 可独立配置（避免 `acl restore` 被同一 holder 的 grant 阻塞）。
- `internal/sandbox/lease_apply.go`：
  - `LeaseApplyService.Secrets *SecretDenyManager`；`GrantWithSecrets`/`ApplyPlanWithSecrets`/`ApplyPlanForCheckout(Secrets)` 均在 allow 授权与 checkout 之前应用显式秘密 deny；`Grant`/`ApplyPlan` 仍保持非沙箱/旧调用路径不变（Secrets=nil）。
  - 顺序（GrantWithSecrets）：规范化/策略校验 → 秘密 deny apply（0→1 stamp）→ `Manager.Grant` → allow ACL → `ValidateApplied`；deny apply 失败 fail-closed（不推进 revision、不物化 allow、manager 无活跃租约）。
  - `RevokeTask`/`Revoke` 先撤 allow 再按 holder 释放秘密 deny；`normalizePlanForApplyLocked` 拒绝与活动 deny 相交的 allow grant。
- `internal/sandbox/reaper.go`：`Reaper.Secrets`；`Reap` 按 `(TaskID, Attempt)` 精确释放 `task:<taskID>:<attempt>` holder（attempt<=0 释放该任务全部 attempt，前缀严格不误伤 `t10`/`t1:10`）；`Reconcile` 释放非活跃 `task:*` holder 并返回 `ReclaimedSecret`；重复回收幂等。
- `internal/sandbox/forbidden.go` / `fs_service.go`：`ContainmentPolicy.Secrets` 与 `ValidateWriteRequest.SecretDenies` 接入 `SecretDenyChecker`，宿主代写（含同句柄写/删除/重命名）在租约校验同时拒绝被显式 deny 覆盖的目标。
- 单测：新增 `secret_deny_test.go` 覆盖显式 deny 计划/双路径/junction、硬链接同身份、apply/revoke 失败 fail-closed、多 holder 部分释放不撤销/全释放撤销/重复释放幂等、denyRead/denyWrite 独立引用计数、Task B allow 不能覆盖 Task A deny、ApplyPlan 顺序、Reaper 精确回收/Reconcile、FilesystemService 宿主写拒绝、Doctor 模拟/真实探针、SrtWin adapter CLI 映射、非沙箱默认不变。

定向测试结果（2026-12-16）：

```text
$ go test ./internal/sandbox -run 'TestSecretPolicy_ResolveDualPathsHardLinkAndInheritance|TestSecretDeny_|TestSrtWinACLBackend_DenyCLIMapping' -v
=== RUN   TestSecretPolicy_ResolveDualPathsHardLinkAndInheritance
--- PASS: TestSecretPolicy_ResolveDualPathsHardLinkAndInheritance (0.09s)
=== RUN   TestSecretDeny_RefCountPartialReleaseFailClosed
--- PASS: TestSecretDeny_RefCountPartialReleaseFailClosed (0.02s)
=== RUN   TestSecretDeny_AllowCannotOverrideDenyAndHolderIdentity
--- PASS: TestSecretDeny_AllowCannotOverrideDenyAndHolderIdentity (0.02s)
=== RUN   TestSecretDeny_ApplyFailureFailClosedNoAllow
--- PASS: TestSecretDeny_ApplyFailureFailClosedNoAllow (0.01s)
=== RUN   TestSecretDeny_ApplyPlanWithSecretsOrdering
--- PASS: TestSecretDeny_ApplyPlanWithSecretsOrdering (0.01s)
=== RUN   TestSecretDeny_HardLinkIdentityBlocksAlias
--- PASS: TestSecretDeny_HardLinkIdentityBlocksAlias (0.01s)
=== RUN   TestSecretDeny_ReaperPreciseReleaseAndReconcile
--- PASS: TestSecretDeny_ReaperPreciseReleaseAndReconcile (0.01s)
=== RUN   TestSecretDeny_FilesystemServiceBlocksHostWrite
--- PASS: TestSecretDeny_FilesystemServiceBlocksHostWrite (0.02s)
=== RUN   TestSecretDeny_VerifySecretDenyDoctor
--- PASS: TestSecretDeny_VerifySecretDenyDoctor (0.02s)
=== RUN   TestSrtWinACLBackend_DenyCLIMapping
--- PASS: TestSrtWinACLBackend_DenyCLIMapping (0.00s)
=== RUN   TestSecretDeny_NonSandboxUnchanged
--- PASS: TestSecretDeny_NonSandboxUnchanged (0.00s)
PASS
ok  	pieqi/internal/sandbox	2.990s
```

全量定向回归（2026-12-16，分别运行）：`go test ./internal/sandbox` → `ok pieqi/internal/sandbox 15.352s`；`go test ./internal/core` → `ok pieqi/internal/core 142.051s`；合并复跑 `go test ./internal/sandbox ./internal/core` → `ok pieqi/internal/sandbox (cached)` / `ok pieqi/internal/core (cached)`，exit 0。

## 5. 缺口、限制与后续票

1. **非任务级秘密隔离（口径不变）**：所有沙箱共享 `srt-sandbox` SID；deny 是 SID 级共享 ACE + 宿主侧 holder 引用计数，不是每任务独立秘密域。禁止任何「任务级秘密隔离/任务级秘密域」声称。
2. **未授权 ≠ 不可读**：G13/项 1 再次确认继承 ACL 使未 grant 临时文件可读；保护必须来自显式 deny 列表，不能依赖「未授权」。
3. **硬链接残余风险**：已有多个硬链接的文件无法被 srt-win 单路径 `acl stamp`（入口拒绝）；对包含该文件的目录 deny 也不阻止目录外既有硬链接读取（项 3 实测 exit 0）。当前代码层：策略登记 `FileIdentity`、宿主 `CheckGrant/CheckResolved` 以同身份拦截；真实后端 apply 失败会 fail-closed。后续票需在秘密路径登记时检测/枚举硬链接并 fail-closed（或要求清单保证秘密树无外部硬链接；单靠 deny 列表不能自动闭合）。
4. **`acl restore` 与 grant 的 holder 约束**：srt-win 要求 `acl restore` 前该 holder 无 grant 记录（否则 exit 1，deny 保留）。代码清理顺序已改为先撤 allow ACL 再释放 deny；生产接线应给 deny 配置独立长存活 `DenyHolderPID`（adapter 已预留）。若误配同一 holder，restore 失败将保持 deny 并 fail-closed（更严格，不会泄漏）。
5. **SrtWin adapter 单路径 revoke 的语义限制**：srt-win 无按路径 restore，仅能 holder 级 `acl restore` 后重 stamp 剩余路径；重 stamp 期间存在短暂窗口（同步执行，且失败返回错误 fail-closed）。真实接线前需在 M5 sandboxd 复核性能/并发与 holder 生命周期。
6. **管理凭据与 Secret Broker 边界**：管理凭据只留宿主内存/IPC，不落盘、不进沙箱 env/路径；Secret Broker 仅管理凭据路径，不扩展为通用秘密隔离或跨任务秘密隔离承诺。
7. **证据口径**：本票仅使用行为/ACL 原始输出，不把工具层或策略层状态伪装成 OS 事件来源（`DenySource` 口径不变）。

## 6. 清理结果

- 所有探针进程已退出；所有脚本内 session/deny 均完成 `acl revoke` 后再 `acl restore`；最终 `srt-win status`：`persistent_grants.state="none"`、`profile_grant.state="none"`。
- `.tmp-m2-11` 临时目录（含探针脚本、测试目录、junction/硬链接与 G13 临时根）在取证结束后已删除；未触碰服务/端口 3000、`~/.pieqi`、`D:\code\go\pieqi`、系统账户/注册表/防火墙/WFP；未 `git push`。