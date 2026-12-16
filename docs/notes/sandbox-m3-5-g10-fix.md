# 沙箱 v5 G10 修复：Grant 撤销后权限实际失效（srt-win acl 生命周期 + SrtWinACLBackend）

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`；修复前基线 `d1c88e2`）
- 前置证据：`docs/notes/sandbox-m3-5-g10-g11-g12.md`（G10 失败记录）、`docs/notes/sandbox-m2-11-deny-read-probe.md`
- 红线声明：未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未覆运行二进制；未写真实 `~/.pieqi`；未改 `D:\code\go\pieqi`；未绑定 3000/未跑 e2e；未 `git push`；`sandbox.enabled` 默认仍 `false`，非沙箱行为不变。srt-win 真实操作仅限自建临时目录 `D:\code\go\pieqi-v5\.tmp-g10`（已删除）；未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未改系统账户/防火墙/注册表；多 holder 场景使用自建短存活 PowerShell 子进程，结束已停止。

## 0. 结论

| 项 | 结论 | 要点 |
|---|---|---|
| `g10_revoke_invalidates` | **fixed**（本轮修复；真机探针 `G10_OK`） | `SrtWinACLBackend.RevokeWrite` 走真实 `acl forget --json <path>`（walk tree 清 capability SID / group ACE / 持久记录），撤销后沙箱写拒绝；`RevokeRead` 走 `acl revoke --json`（不再传 `--path`）并按追踪表重授剩余 read 路径；多 principal 引用计数避免误伤；会话级 grant 残留 ACE 记为 srt-win 0.0.1 限制并由「写授权只用 persistent root」规避。 |
| 真机探针 | **G10_OK（exit 0）** | `scripts/windows/g10-revoke-probe.ps1` 覆盖 persistent grant→revoke/forget→写拒绝、双 holder、deny-read restore 回归、清理 `persistent_grants.state=none` / `profile_grant.state=none`，临时目录已删。 |
| 单测 | **pass** | 新增 `internal/sandbox/g10_acl_revoke_test.go`；`go test ./internal/sandbox -count=1` 通过，含既有 `TestSecretDeny*` / `TestLeaseApply*` / `TestReaper*`。 |

## 1. srt-win 0.0.1 acl 真实语义（只读 help + `.tmp-g10` 小实验）

### 1.1 help 关键参数

- `srt-win acl grant --help`：`acl grant [OPTIONS] --holder-pid <PID> --sandbox-user-sid <SID>`；
  `--persistent` 文档原文：每个 `write` 路径成为 persistent root（独立 capability SID + 沙箱组 ACE；
  **`acl revoke` 不触碰它们，`acl forget` 才移除**）；`read` 路径仍是 per-session。
- `srt-win acl revoke --help`：只支持 `--holder-pid`、`--sandbox-user-sid`、`--json`；
  **没有 `--path`**（传 `--path` 实测 `exit 2 unexpected argument '--path' found`）；语义是「Drop the holder's
  claim on every granted path」，即按 holder 全量释放 session claim。
- `srt-win acl restore --help`：只能按 holder 释放 deny ACE；holder 仍有 grant 记录时拒绝。
- `srt-win acl forget --help`：`acl forget [OPTIONS] [PATH]...`；按命名路径移除 persistent root（root 的 ACE、
  deny ACE、capability SID、记录；「One walk of the tree per root」）；`--unless-held-by-others <PID>` 只能与
  `--all` 搭配，**命名路径 forget 不做其他存活 holder 检查**。
- `srt-win acl stamp --help`：deny ACE 按 holder 引用计数，`acl restore` 释放；与 M2-11 记录一致。

### 1.2 实验矩阵（同一 PowerShell 进程内 `--holder-pid $PID`；临时根 `.tmp-g10`）

1. **persistent 单 holder**（`exp1`）：
   - `acl grant --persistent`（stdin `{"write":["...\\work"],"read":["...\\home"]}`）exit 0；沙箱写 `base.txt` exit 0。
   - `acl revoke --holder-pid <PID> --sandbox-user-sid <SID> --json` exit 0，输出 `home status=revoked`；
     之后写同路径/新文件仍 exit 0，`icacls work` 仍可见 `sandbox-runtime-users:(OI)(CI)(M)` 与
     `S-1-0-...:(OI)(CI)(M)`。
   - `acl forget --json ...\work` exit 0，输出 `status:"removed"`；之后带 `--write-root` 写 exit 1（`write root ... has no
     persistent grant recorded`）；**不带 `--write-root` 写同文件/新文件均 exit 1（拒绝访问）**；
     `icacls` root/base.txt/nested 无 `srt-sandbox` / `sandbox-runtime-users` / `S-1-0-` ACE。
   - 结论：persistent root 的撤销必须 `acl forget`；`acl forget` 递归清理树内 capability/group ACE（含沙箱新建子文件）。

2. **persistent 双 holder**（`exp2`，holder2 为自建存活 PowerShell 子进程 PID）：
   - 先 holder1、再 holder2 对同一根执行 `acl grant --persistent` 均 exit 0；第二次输出 `0 DACL write(s), 1 path(s)
     unchanged`，`status` roots 仅一个（persistent root 是 per-user 全局记录，不是按 holder 的引用计数）。
   - `acl revoke --holder-pid holder1 --json` exit 0，输出 `0 path(s); ... []`；`status` 仍 `persistent_grants.state=present`；
     holder2 写 `--write-root` exit 0。
   - **误伤确认**：holder2 仍存活时执行 `acl forget --json ...\work` exit 0 (`status:"removed"`)；随后 holder2
     `--write-root` 写 exit 1（`has no persistent grant recorded`）。即 CLI 命名 forget 不检查其他存活 holder，
     多 holder 下直接 forget 会误伤。
   - `acl revoke holder2 --json` exit 0 输出 `0 path(s)`；最终 `persistent_grants.state=none`。
   - 替代/修复：适配器按 `(principal,path)` 维护本地引用计数，只在最后一个 claim 释放时调用 `forget`（见 §2）。

3. **会话级 grant（无 `--persistent`）**（`exp3`）：
   - `acl grant --holder-pid <PID> --sandbox-user-sid <SID>` 授写 `work` exit 0；沙箱覆盖宿主文件、创建 `sb.txt` 均 exit 0。
   - `acl revoke --json` exit 0（`home revoked`, `work revoked`）；`icacls`：`work` 与宿主既有 `host.txt` 无 sandbox ACE，
     但**沙箱新建的 `sb.txt` 仍保留 `cys\srt-sandbox:(I)(M)`**；沙箱覆盖写 `sb.txt` 仍 exit 0，新建/改写宿主文件 exit 1。
   - 后续尝试清理全部失败：`acl forget --json <work>` 报 `status:"absent"`；`acl restore --json` 报 `0 ACE(s)`；
     再授 `--persistent` + `acl forget` 后 `sb.txt` 仍是 `cys\srt-sandbox:(I)(M)`，覆盖写仍 exit 0。
   - 结论：srt-win 0.0.1 **无命令能清理会话级 grant 在沙箱新建子文件上留下的继承 ACE**；这是 CLI 限制。
     规避：任务写工作区只用 `--persistent` root + `acl forget`（walk tree 清理）；禁止对任务写区使用会话级 grant。
     如已有残留，只能由宿主删除/重建该文件或 worktree（本票未引入 icacls 生产依赖）。

4. **read grant 与 persistent 共存 / 会话 grant 被拒**（`exp4`）：
   - 已有 persistent write root 时，单独 `acl grant --persistent` stdin `{"read":["...\\home"]}` exit 0（`0 root(s)`）；
     `status` roots 仅 write root；宿主在授权后新建的 `newhost.txt` 与既有 `pre.txt` 在 `acl revoke --json` 后均无
     sandbox ACE；`acl forget ...\home` 报 `status:"absent"`。
   - 无 `--persistent` 的 `acl grant` 在 persistent root 存在时 exit 1：`1 persistent write grant(s) exist ... grants for
     the ordinary token are refused until srt-win acl forget --all`。
   - 单独只读 grant（无 write root）exit 0 且 `persistent_grants.state=none`；`acl revoke --json` stdout 为纯 JSON
     `[{"path":"...","status":"revoked"}]`。
## 2. 代码修复

### 2.1 `internal/sandbox/acl.go`（`SrtWinACLBackend`）

- 移除真实 CLI 不支持的 `acl revoke ... --path`；所有 revoke/forget 改按真实参数与 `--json` 输出：
  - `RevokeWrite(principal, path)`：write 是 persistent root，最后一个 principal claim 释放时执行
    `acl forget --json <path>`；解析 stdout JSON 数组，仅允许 `status` 为 `removed` / `absent` 且必须包含目标路径
    （`\\?\` 前缀与大小写/斜杠归一化比较）；exit 非零、空输出、坏 JSON、`failed` 状态、缺目标路径均返回 `ACLError`
    fail-closed，并恢复 claim 供重试。
  - `RevokeRead(principal, path)`：read 是 session claim；最后一个 principal claim 释放时执行
    `acl revoke --holder-pid <PID> --sandbox-user-sid <SID> --json`（不带 `--path`），解析 JSON 仅允许
    `revoked` / `absent`；随后把本 adapter 仍在追踪的其余 read 路径重新 `acl grant --persistent ... {"read":[...]}`。
    若 revoke 失败恢复 claim 并返回错误；若重授剩余路径失败置 `readDirty=true` 并返回错误，后续重试会先再 revoke 再重授，
    仅在所有剩余 read 重授成功后才清除 dirty（fail-closed，不静默保留半状态）。
  - `GrantRead/GrantWrite`：成功后才记录 `pathKey -> {path, principals}`；stdin 统一用 `encoding/json` 生成
    `{"read"/"write":[...]}`，避免 `%q` 潜在的非 ASCII/转义问题。
  - 引用计数：per `(principal, path)` set（principal 为空时落 `holder:<pid>`）；同一路径多 principal 时，释放任一
    principal 不触发 CLI 撤销，最后一个释放才 revoke/forget；重复释放幂等（无匹配 claim 直接返回 nil，不再发 CLI）。
    路径 key 归一化 `\\?\` 前缀、`/`→`\`、`filepath.Clean`、小写。
  - `ListPrincipals(prefix)`：返回追踪表中仍有 allow claim 的前缀匹配 principal；`RevokePrincipal(principal)`：回收该
    principal 的 read/write claim（read 走 revoke+重授其余，write 按最后 claim forget），失败保留对应 claim 并返回错误。
    因此 `Reaper.Reap/ReapAttempt/Reconcile` 可经 `ListPrincipals`/`RevokePrincipal` 回收 adapter 追踪的主体（重复回收幂等）。
  - deny-read/deny-write（`acl stamp` / `acl restore`）语义与单测保持原样。
  - 注释明确写授权只走 persistent root + forget，禁止会话级 grant 用于任务写工作区。
- `LeaseApplyService` / `Reaper`：复用既有 `LeaseGrant`/`LeaseApplyService` 生命周期；共享 root 场景下不同
  attempt 的 `GrantWrite` 由 adapter per-principal 引用计数保护，`Revoke` 只撤对应 principal，最后一租约撤销后才
  forget（新增 `TestLeaseApply_G10AdapterWriteRevokeForgetSharedRoot` 回归）。`Reaper` 通过新增的
  `ListPrincipals`/`RevokePrincipal` 实现真实 adapter 的按 attempt 回收（新增 `TestSrtWinACLBackend_G10ListAndRevokePrincipalReaper`）。

### 2.2 单测（`internal/sandbox/g10_acl_revoke_test.go` + 既有测试）

新增：

- `TestSrtWinACLBackend_G10WriteUsesPersistentForgetNotPath`：GrantWrite 参数 `--persistent` / stdin write；
  RevokeWrite 精确调用 `acl forget --json <path>`；全调用不含 `--path`；重复释放幂等；RevokeRead 为
  `acl revoke --holder-pid ... --sandbox-user-sid ... --json`（无 `--path`）+ 重授剩余 read（JSON 仅剩余路径）。
- `TestSrtWinACLBackend_G10MultiHolderRefcount`：同一 write root 两 principal：revoke 第一个不触发 forget，
  第二个 release 才 forget，重复释放无额外 CLI；read 路径两 principal 同理只在最后一个触发 revoke。
- `TestSrtWinACLBackend_G10RevokeFailureFailClosedAndRetry`：forget exit 非零保留 claim 可重试；forget `status:"failed"`
  仍 fail-closed 保留 claim；revoke exit 非零 / 坏 JSON 保留 claim；重授失败置 dirty，重试重新 revoke+重授后收敛。
- `TestSrtWinACLBackend_G10ListAndRevokePrincipalReaper`：ListPrincipals/RevokePrincipal + Reaper 回收与重复幂等。
- `TestLeaseApply_G10AdapterWriteRevokeForgetSharedRoot`：LeaseApplyService 两任务共享 root：撤销第一个不 forget，
  撤销最后租约 forget；无 `--path`。
- 既有 `TestSrtWinACLBackend_DenyCLIMapping` / `TestSecretDeny*` / `TestLeaseApply*` / `TestReaper*` 全部保留通过。

执行结果（本地，2026-12-16）：

```text
$ go test ./internal/sandbox -count=1
ok  	pieqi/internal/sandbox	12.431s

$ go test ./internal/sandbox ./internal/core -run 'TestSrtWinACLBackend|TestLeaseApply|TestReaper|TestG10|TestSecretDeny' -count=1
ok  	pieqi/internal/sandbox	0.532s
ok  	pieqi/internal/core	0.458s [no tests to run]
```

## 3. 真机复测

脚本：`scripts/windows/g10-revoke-probe.ps1`（纯 ASCII，PowerShell 5.1；默认 `-TempRoot D:\code\go\pieqi-v5\.tmp-g10`；
`try/finally` 清理并检查 `persistent_grants.state=none` / `profile_grant.state=none` 与临时目录删除；成功输出
`G10_OK` 退出 0，失败输出 `G10_FAIL` 非 0）。

执行命令：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5\scripts\windows\g10-revoke-probe.ps1'
```

实际运行结果（关键行；完整输出见本轮本地提交说明/对话记录）：

```text
HOST_PID=24208 SID=S-1-5-21-...-1006 persistent=none profile=none
G10_CASE case1_grant_persistent exit=0 ...
G10_CASE case1_baseline_write_same exit=0 output=[]
G10_CASE case1_baseline_write_nested exit=0 output=[]
G10_CASE deny_read_before_stamp exit=0 output=[G10_SECRET_VALUE]
G10_CASE deny_read_after_stamp exit=1 output=[拒绝访问。]
G10_CASE deny_read_after_restore exit=0 output=[G10_SECRET_VALUE]
G10_CASE case1_observe_write_after_revoke_only exit=0 output=[]
G10_OBSERVE revoke_alone_keeps_persistent_root (must use forget; adapter maps RevokeWrite to forget)
G10_CASE case1_forget_work exit=0 output=[... "status":"removed"]
G10_CASE case1_write_with_writeroot_after_forget exit=1 ...
G10_CASE case1_write_same_without_writeroot_after_forget exit=1 output=[拒绝访问。]
G10_CASE case1_write_new_without_writeroot_after_forget exit=1 output=[拒绝访问。]
G10_CASE case1_acl_root_after_forget sandbox_acl_present=False
G10_CASE case1_acl_base_after_forget sandbox_acl_present=False
G10_CASE case1_acl_nested_after_forget sandbox_acl_present=False
G10_CASE case2_grant_holder1 exit=0 ...
G10_CASE case2_grant_holder2_same_root exit=0 ...
G10_CASE case2_h1_write_before_revoke exit=0 output=[]
G10_CASE case2_h2_write_before_revoke exit=0 output=[]
G10_CASE case2_revoke_holder1 exit=0 output=[... 0 path(s) ...]
G10_CASE case2_status_after_revoke_h1 persistent=present roots=[\\?\D:\...\case2\work]
G10_CASE case2_h2_write_after_revoke_h1 exit=0 output=[]
G10_CASE case2_forget_named_while_h2_alive exit=0 output=[... "status":"removed"]
G10_CASE case2_observe_h2_write_after_named_forget_while_alive exit=1 ...
G10_OBSERVE named_forget_while_holder2_alive_breaks_other_holder=True (adapter refcount defers forget until last claim)
G10_CASE case2_revoke_holder2 exit=0 ...
G10_CASE case2_forget_after_both_released exit=0 ...
G10_CASE case2_h2_write_with_writeroot_after_forget exit=1 ...
G10_CASE case2_write_without_writeroot_after_forget exit=1 output=[拒绝访问。]
G10_CASE case2_acl_root_after_forget sandbox_acl_present=False
G10_CLEANUP_STATUS persistent=none profile=none roots=[]
G10_CLEANUP_ROOT_REMOVED=True
G10_OK
```

复测表：

| 场景 | 期望 | 实测 |
|---|---|---|
| persistent 单 holder：grant 写成功 → revoke → forget | forget 后写拒绝（带/不带 write-root 均非零），无 sandbox ACE | PASS（exit 1；icacls 无 sandbox/capability ACE） |
| persistent 双 holder：grant 两 holder → revoke holder1 → holder2 写 | holder2 仍可写；状态 present | PASS（exit 0，present） |
| named forget 误伤检查（holder2 存活） | 记录 CLI 语义；适配器引用计数规避 | OBSERVE：CLI 命名 forget 误伤 holder2（holder2 随后写 exit 1）；adapter 单测验证最后 claim 才 forget |
| 双 holder 最终 revoke+forget | 写拒绝、状态 none、ACE 清理 | PASS（带/不带 write-root exit 1；icacls False；state none） |
| deny-read stamp/restore 回归 | stamp 后读拒绝；restore 后恢复基线可读 | PASS（exit 1 → exit 0） |
| 清理 | `persistent_grants.state=none`、`profile_grant.state=none`、临时目录删除 | PASS |

## 4. 残余风险与限制

1. **多 holder 引用计数仅在 adapter 进程内**：srt-win persistent root 是按用户全局记录，命名 `acl forget <path>` 不检查
   其他存活 holder；`--unless-held-by-others` 仅对 `--all` 生效，不能安全按根使用。当前修复在单个
   `SrtWinACLBackend`（单 pieqi 进程）内按 `(principal,path)` 计数；若未来出现多进程 broker 共用同一用户持久根，
   仍可能被另一进程的 forget 提前撤销，需在 M5 sandboxd 引入跨进程协调/单写者约束或启动对账。
2. **adapter 追踪表是内存态**：进程崩溃/重启后本地 claim 丢失，而 persistent root 仍留在 srt-win 状态中；
   崩溃孤儿回收仍依赖 M5 的 `Reaper.Reconcile` 接线/`acl forget` 清理（本票未调用 `acl recover`，生产 Reaper/Reconcile
   未接入 `main` 的现状不变；G12 整体仍需 M5 接线）。
3. **会话级 grant 残留 ACE 是 srt-win 0.0.1 限制**：沙箱在会话级 grant 期间新建的子文件保留继承 ACE，
   `acl revoke`/`restore`/`forget` 都无法清理。已规避：adapter 的写授权只生成 persistent root 并用 `acl forget`
   递归清理；生产/调用方禁止对任务写工作区使用无 `--persistent` 的会话级 grant。若历史残留已产生，只能由宿主
   删除/重建该文件或 worktree（不得继续使用该文件作为可写租约目标）。
4. **read 授权仍是 session claim 且 CLI 无按路径 revoke**：单路径撤销会整 holder revoke 后重授剩余 read 路径；
   同步执行且失败 fail-closed，但重授窗口与并发调用同一 holder 的其他组件需在 M5 接线时串行化/隔离
   （deny 已使用独立 `DenyHolderPID`）。
5. **`ListPrincipals`/`RevokePrincipal` 只覆盖本 adapter 追踪到的 allow claim**：无法枚举/回收外部 CLI 直接创建的
   persistent root 或外部 principal；不影响本轮显式 grant→revoke 语义。
6. **deny-read 单路径撤销沿用既有 restore→重 stamp 机制**：未在本次改动范围扩展其失败重试状态机（既有单测通过）；
   真实接线前仍按 M2-11 文档复核并发/性能。