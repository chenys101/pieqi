# M2-11 硬链接缺口修复（秘密路径登记 fail-closed + 全硬链接枚举诊断）

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5-m2-hardlink`（分支 `m2-hardlink`，基线 `418e757`）
- 前置证据：`docs/notes/sandbox-m2-11-deny-read-probe.md`（项 3 硬链接缺口）、`docs/notes/sandbox-m0-decisions.md` §14、`docs/notes/sandbox-m2-landing.md`
- 红线声明：真实 srt-win 操作仅限自建临时目录 `D:\code\go\pieqi-v5-m2-hardlink\.tmp-m2-hardlink\`（已删除）；同一 PowerShell 进程使用自身 `$PID` 作为 `--holder-pid` 完成 stamp→exec→restore；未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未对 `C:\Users`、`~`、仓库、服务或 `C:\ProgramData` 授权/deny；未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未写真实 `~/.pieqi`；未改 `D:\code\go\pieqi`；未绑定 3000、未跑 e2e；未改系统账户/防火墙/注册表；`sandbox.enabled` 默认仍 `false`；未 `git push`。

## 1. 结论速览

| 项 | 结论 | 要点 |
|---|---|---|
| 多硬链接文件登记 | **fail-closed** | `SecretPolicy.ResolveTargets()` / `SecretDenyManager.AddHolder()` / `LeaseApplyService` / `SrtWinACLBackend` 均返回结构化 `*HardLinkError`（`secret_hardlink_detected`），不物化 deny、不推进 revision、不留部分 ACL；诊断含路径、`link_count`、全部硬链接路径 `aliases` |
| 目录子树内含硬链接 | **fail-closed** | 登记/规划阶段递归扫描目录子树（含嵌套子目录），发现任一普通文件 `NumberOfLinks > 1` 即拒绝；不静默继续、不宣称目录 deny 自动闭合目录外硬链接 |
| 枚举/确认失败 | **fail-closed** | `FindFirstFileNameW`/`FindNextFileNameW` 失败、枚举数量与 `NumberOfLinks` 不一致、元数据读取失败、目录内 reparse 后代无法确认等均返回结构化错误（`secret_hardlink_enum_failed` / `secret_hardlink_inspect_failed`）；非 Windows 平台多硬链接/无法确认返回 `secret_hardlink_unsupported` |
| 单链接文件/安全目录 | **行为不变** | 单链接文件与全单链接普通文件的目录正常登记/物化/释放；原有 `M2-11` 秘密拒绝语义与测试保持 |
| ACL adapter | **同步 fail-closed** | `SrtWinACLBackend.stampDeny` 在调用真实 `srt-win acl stamp` 前做同样硬链接预检；`revokeDenyPath` 对剩余待重 stamp 路径先预检，失败不改动 backend/追踪集合（可重试） |
| Doctor 报告 | **结构化 findings** | `VerifySecretDeny`/`Doctor` 增加 `hard_link_findings`；检查路径含硬链接/枚举失败时 `ok=false` 且给出 finding（路径/码/链接数/别名/详情）；不安静放行 |
| 真机探针 | **通过** | 复核现有缺口：目录 deny 后目录外既有硬链接仍可读（exit 0）；多硬链接文件 `acl stamp` 被拒并整批回滚（exit 1）；先 stamp 单链接后新建硬链接被拒（exit 1）。新逻辑：真实后端+管理器登记含硬链接文件/目录均返回 `secret_hardlink_detected` 且不调用 srt-win/不物化（沙箱读仍 exit 0、`icacls` 无 sandbox ACE）；单链接登记→沙箱读 exit 1→释放→exit 0；最终状态 `persistent_grants.state=none` / `profile_grant.state=none` |

## 2. 设计与实现

### 2.1 策略（fail-closed，与实测约束对齐）

实测约束（M2-11 项 3 + 本轮复核）：

1. 对已有 `NumberOfLinks > 1` 的文件路径执行 `srt-win acl stamp` 会被直接拒绝并整批回滚（`has N hardlink(s); ace_holders rows are path-keyed...`）。
2. 对目录执行 `acl stamp` 只在该目录路径落 ACE，**不能覆盖目录外已存在的硬链接读取**（实测经目录外硬链接读 exit 0）。
3. 先对单链接文件 stamp，再创建硬链接，新硬链接因共享文件对象被拒（exit 1）。

因此本票选择**登记阶段 fail-closed**，而不是声称通过枚举全路径可自动闭合：

- **多硬链接文件**：枚举全部硬链接路径仅用于诊断（`HardLinkError.Aliases`），随后拒绝登记/物化 deny。即使枚举成功，真实 srt-win 仍拒绝多硬链接文件 stamp，全路径逐条 stamp 亦不可行。
- **目录目标**：递归扫描真实目标目录子树内所有普通文件；目录自身的 `NumberOfLinks` 受子目录回链影响，不用于硬链接判定；任一文件硬链接数 > 1 即 fail-closed。
- **无法确认/枚举失败**：`GetFileInformationByHandle` 失败、`NumberOfLinks <= 0`、`FindFirstFileNameW`/`FindNextFileNameW` 失败、枚举数量与 `NumberOfLinks` 不一致、目录读取失败、超深度、目录子树内出现 reparse 后代（无法确认硬链接安全）等全部 fail-closed。
- **不存在路径**：保持原行为（未存在无既有硬链接可检测；仅对存在的真实目标扫描）；ACL adapter 同样只在路径存在时预检，避免改变缺失路径交给后端处理的语义。
- **单链接文件/安全目录**：保持原行为（`ResolvedDenyTarget.HardLinkCount`：文件为 1，目录为 0，不再把目录 link count 当硬链接数）。

### 2.2 平台实现

- **Windows**（`internal/sandbox/hardlink_windows.go`）：
  - `CreateFile` + `GetFileInformationByHandle` 读取 `NumberOfLinks`、`VolumeSerialNumber`、`FileIndexHigh/Low`（`FileIdentity`）；
  - 多链接文件调用 `kernel32!FindFirstFileNameW` / `FindNextFileNameW`（`FindClose` 关闭）枚举全部硬链接路径，经 `GetVolumePathNameW` 转为绝对路径并去重排序；结束错误兼容 `ERROR_NO_MORE_FILES`/`ERROR_HANDLE_EOF`；枚举数量必须等于 `NumberOfLinks`，否则 `secret_hardlink_enum_failed`；
  - 检查钩子 `inspectHardLinkPlatform` / `enumerateHardLinkAliases` 为包内变量，单测可注入元数据读取失败/枚举失败/数量不一致验证 fail-closed。
- **非 Windows**（`internal/sandbox/hardlink_other.go`，build tag `!windows`）：
  - 文件用 `os.Stat` + `syscall.Stat_t.Nlink` 确认单链接可用；`Nlink > 1` 无跨平台硬链接枚举能力，返回 `secret_hardlink_unsupported`（fail-closed）；目录递归同样对子树内多链接文件 fail-closed；
  - 平台限制：非 Windows 不提供全硬链接路径枚举；单链接文件/目录可用（由 `nlink` 确认），目录内 reparse 后代仍 fail-closed。
  - 测试：`secret_hardlink_other_test.go`（`//go:build !windows`）覆盖单链接可用、多硬链接文件/目录 fail-closed；已用 `GOOS=linux GOARCH=amd64 go test -c ./internal/sandbox` 交叉编译验证。

### 2.3 接入点

- `internal/sandbox/secret_hardlink.go`（新增）：`ReasonHardLinkDetected` / `ReasonHardLinkEnumFailed` / `ReasonHardLinkUnsupported` / `ReasonHardLinkInspectFailed`、`HardLinkError`（含 `Path`/`LinkCount`/`Aliases`/`Detail`）、`scanSecretPathHardLinks`（单文件/目录递归）、`preflightSecretHardLinks`、`SecretHardLinkFinding`。
- `internal/sandbox/secret.go`：
  - `SecretPolicy.ResolveTargets()`：存在目标扫描失败直接返回错误（规划阶段 fail-closed），不再静默忽略 `fileLinkCountForPath` 错误；
  - `SecretDenyManager.AddHolder` 经 `ResolveTargets` 在锁/后端调用前失败，状态/revision 不变；`LeaseApplyService.GrantWithSecrets`/`ApplyPlanWithSecrets`/`ApplyPlanForCheckout` 透传错误并保持既有 fail-closed/回滚路径；
  - `SecretDenyVerifyReport.HardLinkFindings`：`VerifySecretDeny`/`Doctor` 对检查路径做硬链接检查，finding 非空时 `OK=false`。
- `internal/sandbox/acl.go`：
  - `stampDeny` 在调用 `srt-win acl stamp` 前预检所有路径（存在时），失败不调用命令、不记录追踪；
  - `revokeDenyPath` 在 restore→重 stamp 剩余路径前先预检剩余路径，失败恢复追踪集合并返回错误，不产生部分撤销/重 stamp 状态。
- 非沙箱/`sandbox.enabled=false` 默认路径不变；`SecretDenyManager` 的既有拒绝/引用计数/镜像 `FileIdentity` 拦截（先 stamp 单链接后新建硬链接）语义保持。

## 3. 单测

新增 `internal/sandbox/secret_hardlink_test.go`（Windows 真临时目录创建 hardlink）与 `secret_hardlink_other_test.go`（`!windows`）：

- 多硬链接文件：`ResolveTargets`/`AddHolder` fail-closed（`secret_hardlink_detected`；结构化字段含 path/link_count/aliases；JSON 含诊断）；无 backend 调用/条目/状态/revision；重复失败幂等；`GrantWithSecrets` 无 lease/allow/secret 状态且 service fail-closed；
- 单链接文件/安全目录：`HardLinkCount` 语义（文件 1、目录 0）、登记/拒绝嵌套文件/释放清理正常；
- 目录（含嵌套子目录）内文件存在外部硬链接：对目录/嵌套目录/文件登记均 fail-closed（finding 指向子树文件，别名含目录内外路径），无状态；
- 枚举失败 fail-closed：注入枚举原始错误（`secret_hardlink_enum_failed` 含 path/link_count/reason）、枚举数量不符（expected 校验）、元数据读取失败（`secret_hardlink_inspect_failed`），均零 backend 调用/零状态；
- 回滚/幂等：已有安全 holder 状态不被失败登记改变（revision/snapshot/backend calls 不变）；`ApplyPlanWithSecrets` 两个 holder（先安全目录后硬链接）失败后回滚先前已物化 deny，无 allow/materialized；
- Doctor：安全目录 OK 无 finding；登记后新建外部硬链接 -> `OK=false` + 结构化 finding（code/path/link_count/aliases，JSON `hard_link_findings`）；未登记多硬链接文件同样 finding；
- SrtWin adapter：多硬链接文件/目录 `GrantDenyRead`/`GrantDenyWrite` 预检失败且零 runner 调用、无 deny 追踪；单链接 stamp/revoke 正常；剩余路径后来变为多硬链接时 revoke 预检失败且不执行 restore/重 stamp、追踪保留可重试；
- 既有 `TestSecretDeny_HardLinkIdentityBlocksAlias` 调整为「先登记单链接文件→再创建硬链接→同 `FileIdentity` 别名被拒」并补充新登记多硬链接 fail-closed 断言（原意保留，反映新策略）。

定向测试（2026-12-16）：

```text
$ go test ./internal/sandbox -run 'TestSecretHardLink|TestSecretDeny_HardLinkIdentityBlocksAlias|TestSrtWinACLBackend_HardLinkPreflight' -count=1 -v
=== RUN   TestSecretDeny_HardLinkIdentityBlocksAlias
--- PASS: TestSecretDeny_HardLinkIdentityBlocksAlias (0.02s)
=== RUN   TestSecretHardLink_MultiLinkFileFailsClosed
--- PASS: TestSecretHardLink_MultiLinkFileFailsClosed (0.03s)
=== RUN   TestSecretHardLink_SingleLinkAndDirectoryNormal
--- PASS: TestSecretHardLink_SingleLinkAndDirectoryNormal (0.01s)
=== RUN   TestSecretHardLink_DirectoryWithHardLinkFailsClosed
--- PASS: TestSecretHardLink_DirectoryWithHardLinkFailsClosed (0.03s)
=== RUN   TestSecretHardLink_EnumerationFailureFailsClosed
--- PASS: TestSecretHardLink_EnumerationFailureFailsClosed (0.02s)
=== RUN   TestSecretHardLink_RollbackPreservesExistingState
--- PASS: TestSecretHardLink_RollbackPreservesExistingState (0.01s)
=== RUN   TestSecretHardLink_ApplyPlanWithSecretsRollbackAcrossHolders
--- PASS: TestSecretHardLink_ApplyPlanWithSecretsRollbackAcrossHolders (0.02s)
=== RUN   TestSecretHardLink_DoctorReportsFindings
--- PASS: TestSecretHardLink_DoctorReportsFindings (0.04s)
=== RUN   TestSrtWinACLBackend_HardLinkPreflightFailClosed
--- PASS: TestSrtWinACLBackend_HardLinkPreflightFailClosed (0.03s)
PASS
ok  	pieqi/internal/sandbox	0.497s
```

全量包测试：`go test ./internal/sandbox -count=1` → `ok pieqi/internal/sandbox 14.803s`；定向 `TestSecret|TestSrtWinACLBackend_DenyCLIMapping` → `ok pieqi/internal/sandbox 0.694s`；Linux 交叉编译 `GOOS=linux GOARCH=amd64 go test -c ./internal/sandbox` 成功。

## 4. 真机探针（仅 `.tmp-m2-hardlink`，已清理）

脚本形态（PowerShell 单进程，`$holder = $PID`，ASCII 探针文件）：

```powershell
# 目录 deny（stdin JSON）
'{"denyRead":["<DIR>"]}' | srt-win acl stamp --holder-pid $PID --sandbox-user-sid <SID>
# 沙箱读
srt-win exec --quiet --allow-loopback --write-restricted-token -- C:\Windows\System32\cmd.exe /c type <PATH>
# 释放（无 grant 记录时可直接 restore）
srt-win acl restore --holder-pid $PID --sandbox-user-sid <SID> --json
```

本轮原始结果（`STATUS_INITIAL`/`STATUS_FINAL`：`persistent_state=none profile_state=none sid=S-1-5-21-516428644-1466633620-1238176749-1006`；stderr 中文拒绝信息在 PowerShell 捕获下显示为「拒绝访问。」或编码乱码，判定以 exit code 为准）：

| 场景 | 命令/动作 | 结果 |
|---|---|---|
| 基线 | 宿主读 orig/hard | `HARDLINK_SECRET` / `HARDLINK_SECRET` |
| 基线 | 沙箱读 orig / 硬链接 | `EXIT=0` / `EXIT=0` |
| S1 目录 deny 后 | stamp `denyRead=[p1]` | `EXIT=0`（`1 target(s) → 2 ACE(s) (2 fresh)`） |
| S1 | 沙箱读目录内 orig | `EXIT=1`（拒绝访问） |
| S1 缺口复现 | 沙箱读目录外既有硬链接 | `EXIT=0`（`HARDLINK_SECRET`） |
| S1 清理 | `acl restore --json` | `EXIT=0`，report `p1`/`work` `revoked`；随后硬链接读 `EXIT=0` |
| S2 多硬链接文件 stamp | stamp `denyRead=[p1\secret.txt]` | `EXIT=1`；`has 2 hardlink(s); ace_holders rows are path-keyed...`；`0 ACE(s) (0 fresh, 1 FAILED — rolled back)`；随后 orig/hard 读 `EXIT=0` |
| S3 先 stamp 单链接 | stamp `denyRead=[p3\single.txt]` | `EXIT=0`；沙箱读 orig `EXIT=1` |
| S3 | 宿主新建硬链接 `p3-new-hard.txt` 后沙箱读新硬链接 | `EXIT=1`（拒绝）；宿主读成功 `SINGLE_SECRET` |
| S3 清理 | restore | `EXIT=0`，`p3\single.txt`/`p3` revoked；新硬链接沙箱读 `EXIT=0` |
| S4 新逻辑（真实 `SrtWinACLBackend`+`SecretDenyManager` Go 探针，`holder_pid=20932`） | `AddHolder` 多硬链接文件 | `ERR=true CODE=secret_hardlink_detected`，JSON 含 `path`、`link_count=2`、`aliases=[orig, hard]`，`SNAPSHOT=0` |
| S4 | `AddHolder` 硬链接别名 | `ERR=true CODE=secret_hardlink_detected`，`aliases` 同两路径，`SNAPSHOT=0` |
| S4 | `AddHolder` 含硬链接文件目录 | `ERR=true CODE=secret_hardlink_detected`，finding 指向目录内文件，`SNAPSHOT=0` |
| S4 未物化证据 | fail-closed 后沙箱读 orig / 目录外硬链接 | `EXIT=0` / `EXIT=0`（无 deny 生效）；`icacls p1\secret.txt` 无 `srt-sandbox` ACE（仅 Administrators/SYSTEM/Authenticated Users/Users） |
| S4 单链接真实链路 | `AddHolder` 单链接文件 → 沙箱读 | `ERR=false REV=1`；读 `EXIT=1 OUT=拒绝访问。` |
| S4 清理 | 同进程 `RemoveHolder` → 沙箱读 | `ERR=false REV=2`；读 `EXIT=0 OUT=P4_SINGLE`；`SNAPSHOT=0` |
| 最终清理 | `acl restore --holder-pid $PID ... --json` | `EXIT=0`，`0 ACE(s)`；`STATUS_FINAL persistent_state=none profile_state=none` |

清理结果：所有 session deny 均 restore；最终 `srt-win status` 确认 `persistent_grants.state="none"`、`profile_grant.state="none"`；`.tmp-m2-hardlink` 目录（含探针脚本、goprobe、临时硬链接/目录）已删除。

## 5. 残余风险与限制

1. **TOCTOU**：登记扫描通过后、后端 stamp 前存在窗口；本轮仅在登记阶段检测，不能原子阻止并发的硬链接创建。先 stamp 单链接后再建硬链接的共享对象 deny 已实测（exit 1），但目录 deny 下新建硬链接的覆盖性未由本票证明（不宣称自动闭合）。
2. **目录内容变化**：登记后宿主新建硬链接或替换子树文件不会被登记阶段阻断；`Doctor` 可在自检时报告 `hard_link_findings`，但不提供持续监控。
3. **真实后端与 fake 后端**：`FakeACLBackend` 的 fail-closed 由管理器在调用前保证；`SrtWinACLBackend` 亦增加预检；直接调用其他/未来 ACL backend 绕过 `SecretDenyManager` 时需复用 `preflightSecretHardLinks`/`scanSecretPathHardLinks`。
4. **非 Windows 平台限制**：无跨平台硬链接全路径枚举（`FindFirstFileNameW` 等价能力缺失）；单链接可确认，多链接/目录含多链接一律 fail-closed（`secret_hardlink_unsupported`），未声称跨平台枚举闭合。
5. **目录内 reparse 后代**：目录子树内若存在 junction/symlink 等 reparse 后代，本票按无法确认 fail-closed（`secret_hardlink_inspect_failed`），未扩展为 reparse 全量枚举策略。
6. **既有口径不变**：deny-read 是 SID 级共享 + 显式 deny ACE 的纵深必需项，不是任务级秘密隔离；未授权 ≠ 不可读；管理凭据只留宿主内存/IPC；Secret Broker 仅管凭据路径；`sandbox.enabled` 默认仍 `false`。
7. **非本票范围**：未接入生产 `LeaseApplyService/Secrets` 初始化接线（仍由 M5 沙箱初始化门负责）；未更改 `sandbox_leases` 持久化；未执行 `acl recover`/系统级账户/防火墙/注册表操作。
