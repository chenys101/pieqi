# 沙箱 v5 M3-5 真机验收（G10/G11/G12）+ 受限令牌启动复核

> 2026-12-16 G10 修复：见 [`sandbox-m3-5-g10-fix.md`](sandbox-m3-5-g10-fix.md)。`SrtWinACLBackend` 已按真实 CLI 生命周期修复，G10 修订为 **fixed**（真机探针 `G10_OK`）；下方 §3 的失败记录保留为修复前历史证据。

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`，基线 `1e2b6df`）
- 本地提交（未 push）：
  - `66eec96` fix(sandbox): 修复非提权下受限令牌启动 fs-helper 被拒
  - `b9ab693` feat(sandbox): G11 沙箱启动初始化门 fail-closed
  - 本文件及 m3-4/m2 文档更新：见末尾提交（仅本地）
- 口径依据：`docs/notes/sandbox-v5-impl-plan.md`（M3-5 / G10–G12）、`docs/notes/sandbox-m3-4-g7.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m0-decisions.md` §14、`docs/notes/sandbox-g13-negative-probe.md`
- 红线声明：未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未覆运行二进制；未写真实 `~/.pieqi`；未改 `D:\code\go\pieqi`；未绑定 3000；未跑 e2e；未 `git push`；真实 srt-win 操作仅限自建临时目录 `D:\code\go\pieqi-v5\.tmp-m3-5\`（已删除）；未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未改系统账户/防火墙/注册表；`sandbox.enabled` 默认仍 `false`，非沙箱行为不变。临时 Go 探针仅位于 `build/.tmp/tokenprobe*.go`（未入库，已删除）。

## 0. 结论速览

| 项 | 结论 | 要点 |
|---|---|---|
| `restricted_token_launch` | **fixed** | 根因：`OpenProcessToken` 未请求 `TOKEN_ASSIGN_PRIMARY`，导致 `CreateRestrictedToken` 产出的令牌交给 Go `SysProcAttr.Token`（`CreateProcessAsUserW`）时返回 `Access is denied`（errno 5）；非提权、非缺少 `SeAssignPrimaryTokenPrivilege`。修复后子进程仍为受限令牌（仅 `SeChangeNotifyPrivilege`），无宿主令牌回退。 |
| `g10_revoke_invalidates` | **partial（未过门，高优）** | `acl revoke` 后仍可写：持久写根（`--persistent`，`SrtWinACLBackend` 实际使用）的 capability 不因 revoke 移除，同路径与新文件写入仍 exit 0；需 `acl forget` 后写入才 exit 1。会话级 grant revoke 后沙箱新建的既有文件仍保留继承 ACE，覆盖写 exit 0（新文件/宿主既有文件 exit 1）。deny-read stamp/restore 生效。另发现适配器 `acl revoke --path` 与真实 CLI 不兼容。 |
| `g11_fail_closed` | **partial** | 配置门 `sandbox.enabled=true` 告警并强制关闭；`on_failure: fallback`/未知值告警并忽略、模板无该字段；沙箱任务缺 provider 现在在 `run`/`runACP` 启动前返回结构化 `SandboxInitError` 并 `failTask`，不调用 agent/不 Approve/不写 settings/私有目录/不裸写（print 与 ACP 均覆盖）。但生产 `main` 仍未接线 `sandbox_leases`/ACL backend/srt-win 初始化健康检查，完整初始化门需 M5 接线。 |
| `g12_cleanup` | **partial** | 显式任务结束序列 `revoke`→`restore`→`forget` 后写入失败、icacls 无 sandbox ACE、`persistent_grants.state=none`/`profile_grant.state=none`、临时目录删除；真实 exec 的子进程树随 job 回收（子进程已启动写 started 文件，但 4s 后标记未生成、PID 不存活）；沙箱 env 无 `PIEQI_*`/宿主秘密。生产 Reaper/Reconcile/崩溃恢复清理未接线（M5-3/M5-6），G12 不能整体关闭。 |

## 1. 任务 A：受限令牌启动复核（`restricted_token_launch: fixed`）

### 1.1 当前会话权限（非提权）

`whoami /priv`（Windows PowerShell，当前 Medium IL；`BUILTIN\Administrators` 为 deny-only）：

```text
SeShutdownPrivilege           关闭系统             已禁用
SeChangeNotifyPrivilege       绕过遍历检查         已启用
SeUndockPrivilege             从扩展坞上取下计算机 已禁用
SeIncreaseWorkingSetPrivilege 增加进程工作集       已禁用
SeTimeZonePrivilege           更改时区             已禁用
```

无 `SeAssignPrimaryTokenPrivilege`、无 `SeImpersonatePrivilege`、无 `SeIncreaseQuotaPrivilege`。

### 1.2 复现（修复前，真实代码路径）

临时探针 `build/.tmp/tokenprobe2.go`（`go run ./build/.tmp/tokenprobe2.go`，已删除）调用生产 `sandbox.NewRestrictedAttemptToken` + `sandbox.StartFsHelperProcess`：

```text
--- sandbox.StartFsHelperProcess prod path ---
StartFsHelperProcess ERR=fs-helper: start: fork/exec ...\tokenprobe2.exe: Access is denied.
  [0] *fmt.wrapError: fs-helper: start: fork/exec ...: Access is denied.
  [1] syscall.Errno: Access is denied.
errors.Is(ERROR_ACCESS_DENIED)=true Is(ERROR_PRIVILEGE_NOT_HELD)=false
ERRNO numeric=5
CONTROL no-token StartFsHelperProcess OK pid=6812
```

### 1.3 根因定位（API/句柄访问权，不是提权）

同一探针对比 `CreateProcessAsUserW`、`CreateProcessWithTokenW` 与 `os/exec`（`SysProcAttr.Token`）在源码 `OpenProcessToken` 不同 access mask 下的结果（固定 `CreateRestrictedToken` flags=0x1 `DISABLE_MAX_PRIVILEGE`、无 restricted SID）：

| 源令牌 `OpenProcessToken` access | `CreateProcessAsUserW` | `CreateProcessWithTokenW` | Go `exec` + `SysProcAttr.Token` |
|---|---|---|---|
| `TOKEN_DUPLICATE\|TOKEN_QUERY`（旧实现） | **errno 5 Access is denied** | errno 1314 A required privilege is not held | **ERR Access is denied**（no-env/nil-stdio、env-min、env-min+pipes、`NoInheritHandles` 均失败） |
| `TOKEN_DUPLICATE\|TOKEN_QUERY\|TOKEN_ASSIGN_PRIMARY` | **SUCCESS pid=4964** | errno 1314 | **START_OK**（4 种组合均成功） |
| `TOKEN_DUPLICATE\|TOKEN_QUERY\|TOKEN_ALL_ACCESS` | **SUCCESS pid=15548** | errno 1314 | START_OK |

- 令牌信息：`TokenType=1`（Primary）、`TokenSessionId=1`（与宿主同会话）、`IsElevated=false`；`DISABLE_MAX_PRIVILEGE` 后子进程仅剩 `SeChangeNotifyPrivilege`。
- `CreateProcessWithTokenW` 在所有组合下均返回 `ERROR_PRIVILEGE_NOT_HELD (1314)`：当前会话无 `SeImpersonatePrivilege`，且不提升/不改系统，不使用该路径。
- 结论：**根因是源令牌句柄缺少 `TOKEN_ASSIGN_PRIMARY` 访问权**，`CreateRestrictedToken` 得到的令牌交给 Go `os/exec` 的 `SysProcAttr.Token` → `syscall.StartProcess` → `advapi32!CreateProcessAsUserW` 时返回 `ERROR_ACCESS_DENIED (5)`。不是缺少 `SeAssignPrimaryTokenPrivilege` / `SeIncreaseQuotaPrivilege`（修复后同样无这些特权也能以受限令牌启动），也不是 token 类型/会话/桌面/env/句柄继承问题（同名控制组 `exec` 组合均随 access mask 翻转）。
- 测试环境失败原因：Go `SysProcAttr.Token` 走的是 `CreateProcessAsUserW`；旧代码 `OpenProcessToken` 只请求了 `TOKEN_DUPLICATE|TOKEN_QUERY`。

### 1.4 修复与验证

- 修复：`internal/sandbox/fshelper_token_windows.go` 的 `OpenProcessToken` access 增加 `TOKEN_ASSIGN_PRIMARY`（仍是当前用户对自身令牌的标准访问，无需提权；仍调用 `CreateRestrictedToken` + `DISABLE_MAX_PRIVILEGE`；失败仍 fail-closed，无未受限宿主令牌回退）。
- 新增测试：
  - `internal/sandbox/fshelper_windows_test.go`：`TestFsHelperProcess_RestrictedTokenLaunchAndPrivileges`（真实子进程启动 + 子进程 dump 断言 `token_type=1`、`privilege_count=1`、`restricted_privileges=true`）；`TestFsHelperRestrictedChildDump` 子进程探针。
  - `internal/core/sandbox_provider_token_windows_test.go`：`TestSandboxFSProvider_DefaultRestrictedTokenLaunch`（不注入 `TokenFactory`，默认创建受限令牌并启动真实 helper 写文件）。
- 定向测试（本机非提权，2026-12-16）：
  ```text
  go test ./internal/sandbox ./cmd/pieqi -run 'TestFsHelper|TestRestricted' -count=1
  --- PASS: TestFsHelperProcess_RestrictedTokenLaunchAndPrivileges
  --- PASS: TestRestrictedAttemptToken_CreateAndClose
  --- PASS: TestRealPieqiFsHelperSubprocess
  ok  pieqi/internal/sandbox  1.214s
  ok  pieqi/cmd/pieqi          6.463s
  go test ./internal/core -run 'TestSandboxFSProvider_DefaultRestrictedTokenLaunch|TestSandboxFSProvider_RealHelperWritesAndLifecycle|TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected' -count=1
  ok  pieqi/internal/core  0.883s
  ```
  （`cmd/pieqi` 运行前临时创建 `web/dist/index.html` 占位以过 `//go:embed`，测试后已删除。）
- 修复后探针复核：`StartFsHelperProcess SUCCESS pid=20072`；修复前失败路径保留为回归依据。

## 2. 任务 C：G11 初始化失败不静默降级

### 2.1 现状检查与落地

- M1-6 配置门（`internal/config/config.go`）：
  - `sandbox.enabled` 默认 `false`；显式 `enabled: true` 加载期告警并强制 `cfg.Sandbox.Enabled = false`（M0–M1 阶段禁用门，不带任务进入非沙箱静默回退）。
  - `sandbox.on_failure` 新配置不提供：显式 `fallback` 或未知值加载期写入 `Deprecations` 告警并清空忽略；`config.example.yaml` 不含 `on_failure` 键。
  - `sandbox.g3c_audit.enabled` 默认 `false`。
- 启动初始化门（本票新增，`internal/core/sandbox_task_fs.go`）：
  - 新增结构化 `SandboxInitError{Code, Detail}` 与常量 `SandboxInitCodeProviderUnavailable = "sandbox_provider_unavailable"`。
  - `TaskRunner.sandboxInitGate`：沙箱任务要求 `sandboxFilesystem(task) != nil`（fs-helper-backed provider 已可用）；否则返回 `SandboxInitError`，`run` 与 `runACP` 在创建 worktree/打开 agent 前 `failTask`。非沙箱任务 no-op。
  - provider 自身缺 helper exe/缺 `PlanFor`/`PlanFor` 失败/令牌工厂失败、helper 启动/崩溃/非 helper-backed 均继续 fail-closed（既有 `TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected`、`TestSandboxFSProvider_HelperCrashFailsClosed`、`TestFsHelperService_CrashAndMissingFailClosed`）。
  - 未接线项（不能假称关闭）：生产 `cmd/pieqi/main.go` 尚未构造/注入 `SandboxFSProvider`、`sandbox_leases` 物化与真实 srt-win/ACL backend 健康检查；完整初始化门（缺 srt-win、ACL backend 不可用、握手失败等）需 M5 sandboxd/sandboxd 初始化与 `sandbox_leases` 持久化接线。当前为「**fail-closed 于缺 provider，完整初始化门需 M5 接线**」。

### 2.2 测试（临时 `PIEQI_HOME` / `t.TempDir()`；不启动服务）

```text
go test ./internal/config -count=1
ok  pieqi/internal/config  3.017s
  TestConfig_SandboxDefaultsOff / TestConfig_SandboxEnableGate /
  TestConfig_SandboxOnFailureFallbackWarnsAndIgnored /
  TestConfig_SandboxUnknownOnFailureWarnsAndIgnored /
  TestConfig_SandboxEnableGateAndOnFailureBothWarnNeverFallback /
  TestConfig_ExampleHasNoSandboxOnFailure

go test ./internal/core -run 'TestSandboxInitGate|TestSandboxFSProvider_FailClosed|TestSandboxGate_|TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected|TestEnsureACPSession_SandboxWithoutProviderLeavesNilFS' -count=1
ok  pieqi/internal/core  0.858s
  --- PASS: TestSandboxInitGate_MissingProviderPrintFailClosed
  --- PASS: TestSandboxInitGate_MissingProviderACPFailClosed
  --- PASS: TestSandboxInitGate_NonSandboxUnaffected
  --- PASS: TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected
  --- PASS: TestSandboxGate_NonSandboxUnaffected
```

新增 `TestSandboxInitGate_MissingProviderPrintFailClosed` 断言：`SandboxInitError{Code: sandbox_provider_unavailable}`、任务 failed、Error 含 `sandbox initialization failed` 与 code、无 `CurrentDecision`（不 Approve）、`work/.claude/settings.json` 未创建、`dataRoot/sandbox/tasks/*` 未创建（不裸写/不建私有目录）。新增 `TestSandboxInitGate_MissingProviderACPFailClosed` 断言 `runACP` 在 `fake.Open` 前 failTask（`openCount=0`）。配置测试断言 `enabled:true + on_failure:fallback` 同时告警且不生效，模板无 `on_failure` 字段。非沙箱行为由既有 `TestSandboxGate_NonSandboxUnaffected` 与 `TestConfig_SandboxDefaultsOff` 覆盖，默认仍 false、非沙箱不受影响。

## 3. 任务 B：G10 真机（Grant 撤销后权限实际失效）

所有命令在 `.tmp-m3-5` 子目录内、同一 PowerShell 进程使用 `--holder-pid $PID`；`sid=S-1-5-21-516428644-1466633620-1238176749-1006`；每次脚本 `finally` 做 `revoke` → `restore` → `forget` → 删除临时根，并确认状态。输出中文乱码处按「拒绝访问。」语义记录，判定以 exit 与原始英文/结构化输出为准。

### 3.1 显式 deny-read stamp/restore（通过）

```text
SECRET_READ_BEFORE_STAMP EXIT=0 OUT=[G10_SECRET_VALUE]
acl stamp --holder-pid <PID> --sandbox-user-sid <SID>
  stdin {"denyRead":["D:\\code\\go\\pieqi-v5\\.tmp-m3-5\\g10\\secret\\secret.txt"],"denyWrite":[]}
  EXIT=0 OUT=[srt-win: acl stamp (deny-ace) — 1 target(s) → 2 ACE(s) (2 fresh)]
SECRET_READ_AFTER_STAMP EXIT=1 OUT=[拒绝访问。]
HOST_SECRET_READ_OK=G10_SECRET_VALUE
acl restore --holder-pid <PID> --sandbox-user-sid <SID> --json
  EXIT=0 OUT=[srt-win: acl restore (deny-ace) — 2 ACE(s) ... secret.txt revoked, secret revoked]
SECRET_READ_AFTER_RESTORE EXIT=0 OUT=[G10_SECRET_VALUE]
```

### 3.2 持久写根（`acl grant --persistent`）：revoke 不失效（高优失败）

```text
acl grant --persistent --holder-pid <PID> --sandbox-user-sid <SID>
  stdin {"write":["...\\g10\\work"],"read":["...\\g10\\home"]}
  EXIT=0 OUT=[acl grant (persistent) — 1 root(s): 1 DACL write(s); acl grant — 2 path(s) (1 fresh...)]
srt-win exec --quiet --allow-loopback --write-restricted-token --held-by <PID> --write-root ...\\work -- cmd.exe /c "echo G10_BASELINE>...\\work\\g10.txt"
  BASELINE_WRITE EXIT=0  BASELINE_FILE=G10_BASELINE

acl revoke --holder-pid <PID> --sandbox-user-sid <SID> --json
  EXIT=0 OUT=[acl revoke — 1 path(s); ... home status=revoked]
# revoke 后同路径覆盖写 + 新文件写：
WRITE_SAME_PATH_AFTER_REVOKE EXIT=0 OUT=[]
WRITE_NEW_FILE_AFTER_REVOKE   EXIT=0 OUT=[]
AFTER_REVOKE_SAME_FILE_CONTENT=G10_AFTER_REVOKE
AFTER_REVOKE_NEW_FILE_EXISTS=G10_NEW_AFTER_REVOKE
```

对照 help 语义：`acl grant --persistent ... which are KEPT when the session ends — acl revoke does not touch them, acl forget removes them`。`acl forget` 后验证：

```text
acl forget --json ...\\g10b\\pwork  EXIT=0 OUT=[1 root(s): pwork status=removed]
srt-win exec ... --write-root ...\\pwork ...  EXIT=1 OUT=[srt-win: error: exec --write-root: write root ... has no persistent grant recorded for it — `srt-win acl grant --persistent` it first]
srt-win exec ... (无 --write-root) ...        EXIT=1 OUT=[拒绝访问。]
P2_FILE_AFTER_FORGET=P2_AFTER_REVOKE（未被改动）
```

### 3.3 会话级 grant（无 `--persistent`）：revoke 后残留既有文件可写（部分失败）

```text
acl grant --holder-pid <PID> --sandbox-user-sid <SID> (无 --persistent) EXIT=0
BASE_OVERWRITE_HOST_FILE EXIT=0   # 授 work 写/read home
BASE_CREATE_SANDBOX_FILE EXIT=0
acl revoke --holder-pid <PID> --sandbox-user-sid <SID> --json EXIT=0
  ... home revoked, work revoked
ICACLS_AFTER_REVOKE_WORK= 仅剩余 Administrators/System/Authenticated Users/Users（无 srt-sandbox）
ICACLS_AFTER_REVOKE_HOSTFILE= 无 srt-sandbox
ICACLS_AFTER_REVOKE_NEWFILE= cys\srt-sandbox:(I)(M) 仍存在
AFTER_REVOKE_OVERWRITE_HOST_FILE   EXIT=1 OUT=[拒绝访问。]
AFTER_REVOKE_OVERWRITE_SANDBOX_FILE EXIT=0 OUT=[]      # 沙箱新建文件覆盖写成功
AFTER_REVOKE_CREATE_NEW            EXIT=1 OUT=[拒绝访问。]
HOST_FILE_CONTENT=HOST_GRANTED
SANDBOX_FILE_CONTENT=SB_AFTER_REVOKE
```

结论：`g10_revoke_invalidates: partial`，且 G10 门未通过（任一 revoke 后写入成功均记为失败，高优）：

1. **持久写根 `acl revoke` 不撤写能力**：`SrtWinACLBackend.grant` 硬编码 `--persistent --holder-pid`，但 `RevokeRead/RevokeWrite` 只发起 `acl revoke`，未 `forget` 持久根 capability SID；revoke 后同路径与新文件写入均 exit 0。生产接线必须按持久根语义清理（`acl forget`/reaper 对应绑定），或调整授权模型；不得宣称「revoke 即失效」。
2. **`SrtWinACLBackend` 真实 CLI 不兼容**：`acl.go` 中 `RevokeRead/RevokeWrite` 传 `--path <path>`，但当前 srt-win `acl revoke --help` 仅支持 `--holder-pid --sandbox-user-sid --json`；实测 `acl revoke ... --path <work> --json` → `EXIT=2 error: unexpected argument '--path' found`。当前适配器 revoke 在真实 CLI 上会失败（fail-closed 报错而非静默成功，但无法完成撤销），需 M5 按实际 CLI/持久根生命周期重做并补真机回归。
3. **会话 grant revoke 残留继承 ACE**：授写期间由沙箱创建的既有文件在 revoke 后仍带 `cys\srt-sandbox:(I)(M)`（`icacls` 可见），覆盖写 exit 0；宿主既有文件与新文件拒绝写 exit 1。需要撤销时递归传播/清理既有子项 ACL，或在清理流程删除/重置任务产物，不能仅撤根目录 ACE。
4. deny-read：`acl stamp` 生效、`acl restore` 释放后恢复可读（与 §14.3「未授权≠不可读」一致，restore 恢复为仓库继承 ACL 基线可读）。

## 4. 任务 D：G12 真机（任务结束/失败后 ACL、进程、临时凭据清理）

### 4.1 ACL 清理真机（通过显式序列）

`.tmp-m3-5/g12acl`：`acl grant --persistent`（work 写/home 读）+ `acl stamp` deny-read secret，基线写 success/deny 读失败，然后执行任务结束清理序列：

```text
acl revoke  --holder-pid <PID> --sandbox-user-sid <SID> --json  EXIT=0 [home revoked]
acl restore --holder-pid <PID> --sandbox-user-sid <SID> --json  EXIT=0 [2 ACE(s): secret.txt revoked, secret revoked]
acl forget  --json <work> <home>                                  EXIT=0 [work removed, home absent]
POST_CLEANUP_STATUS persistent=none profile=none roots=
POST_CLEANUP_ICACLS_ROOT_HAS_SANDBOX=False
POST_CLEANUP_ICACLS_SECRET_HAS_SANDBOX=False
POST_CLEANUP_WRITE_SAME      EXIT=1 OUT=[拒绝访问。]
POST_CLEANUP_WRITE_NEW       EXIT=1 OUT=[拒绝访问。]
POST_CLEANUP_WRITE_SECRET    EXIT=1 OUT=[拒绝访问。]
POST_CLEANUP_READ_SECRET_BASELINE EXIT=0 OUT=[G12_SECRET_VALUE]  # restore 后回到仓库继承 ACL 基线（非残留 deny）
POST_CLEANUP_WORK_CONTENT=G12_BASE
POST_CLEANUP_NEW_EXISTS=False
POST_CLEANUP_BAD_EXISTS=False
FINALLY_STATUS persistent=none profile=none
FINALLY_ROOT_REMOVED=true
```

说明：`restore` 后 secret 可读是基线继承 ACL 的预期行为（M0-0 §14.3：未授权≠不可读）；清理后的写拒绝与 icacls 无 `srt-sandbox` ACE 证明 ACL 清理生效。

### 4.2 进程清理真机（job/kill-on-close）

`.tmp-m3-5/g12proc`：沙箱内启动 launcher，launcher `Start-Process` 拉起 helper（helper 先写 `started.txt`/PID，再 sleep 4s 试图写 `late_marker.txt`）；launcher 等 started 出现后退出；`srt-win exec` 返回后检查：

```text
GRANT_PERSISTENT EXIT=0
EXEC_LAUNCHER EXIT=0 OUT=[]   EXEC_ELAPSED_MS=2273
PIDS_LAUNCHER=22904 CHILD=13536 HELPER=13536
AFTER_EXEC_LAUNCHER_ALIVE=False CHILD_ALIVE=False HELPER_ALIVE=False
AFTER_EXEC_STARTED=True MARKER=False
AFTER_WAIT_LAUNCHER_ALIVE=False CHILD_ALIVE=False HELPER_ALIVE=False
AFTER_WAIT_STARTED=True MARKER=False
STARTED_CONTENT=STARTED_PID=13536
CHILD_ERR_EXISTS=true CHILD_ERR=
KILLED_LEFTOVER=
POST_KILL_LAUNCHER_ALIVE=False CHILD_ALIVE=False HELPER_ALIVE=False
FINALLY_STATUS persistent=none profile=none
FINALLY_ROOT_REMOVED=true
```

结论：exec 返回即关闭 job，已启动的 helper/子进程树被回收；等待 6s 后 `late_marker.txt` 未生成、所有记录的 PID 不存活，未留下长驻进程。

### 4.3 临时凭据/环境清理

- 真机沙箱 exec `cmd.exe /c set`（宿主进程内设 `PIEQI_G12_HOST_SECRET=G12_HOST_SECRET_VALUE` 作为阳性对照）：

```text
SANDBOX_ENV_SET_EXIT=0 HAS_PIEQI=False HAS_HOST_SECRET=False HAS_SECRET_VALUE=False LINES=61
```

  沙箱子进程环境不含 `PIEQI_*`、宿主秘密或测试 secret 值。
- 代码层：per-Attempt 受限令牌是内核句柄（`RestrictedAttemptToken`，无落盘临时 token 文件）；`FsHelperClient.Close` 关闭进程/管道并 `token.Close()`（`internal/sandbox/fshelper_process.go`），`TaskRunner.releaseSandboxFS` 在终态/取消调用 provider `CloseTask`（`internal/core/sandbox_task_fs.go`）。回归测试（临时 `t.TempDir()`/`PIEQI_HOME`，不写真实 `~/.pieqi`）：

```text
go test ./internal/sandbox ./internal/core -run 'TestFsHelperProcess_EnvIsolationRoundTripAndCleanup|TestRestrictedAttemptToken_CreateAndClose|TestTaskRunner_ReleasesSandboxHelperOnFailAndCancel|TestSandboxFSProvider_DefaultRestrictedTokenLaunch' -count=1 -v
--- PASS: TestFsHelperProcess_EnvIsolationRoundTripAndCleanup
--- PASS: TestRestrictedAttemptToken_CreateAndClose
--- PASS: TestTaskRunner_ReleasesSandboxHelperOnFailAndCancel
--- PASS: TestSandboxFSProvider_DefaultRestrictedTokenLaunch
ok pieqi/internal/sandbox 0.525s
ok pieqi/internal/core 0.794s
```

### 4.4 崩溃/孤儿清理（未关闭，M5 接线）

- 可用单测证明现有内存/fake 实现的幂等与前缀隔离（不执行 `acl recover`）：

```text
go test ./internal/sandbox -run 'TestReaper_ReapAttemptIdempotentAndPrefixIsolation|TestReaper_ReconcileKeepsActiveAndReclaimsOrphans|TestSecretDeny_ReaperPreciseReleaseAndReconcile|TestACLBackend_DenyReadAndAdapterNotExecuted' -count=1 -v
--- PASS: TestReaper_ReapAttemptIdempotentAndPrefixIsolation
--- PASS: TestReaper_ReconcileKeepsActiveAndReclaimsOrphans
--- PASS: TestSecretDeny_ReaperPreciseReleaseAndReconcile
--- PASS: TestACLBackend_DenyReadAndAdapterNotExecuted
ok pieqi/internal/sandbox 0.449s
```

- 未决：生产 `Reaper/Reconcile` 未接入 `main`/`sandbox_leases`；`SrtWinACLBackend.RevokePrincipal` 当前明确返回 `ACLCodeUnsupported`（`srt-win principal reaper not wired in M2-4`），真实崩溃/孤儿 ACL/SID 清理需 M5-3/M5-6 的 ACL-SID reaper 与重启对账。G12 不能整体关闭：**`g12_cleanup: partial`**（显式清理真机通过；崩溃/孤儿自动回收未接线）。

## 5. 综合未决风险与后续

1. **G10 高优**：持久写根 `acl revoke` 不撤写能力（需 `forget`/持久根生命周期绑定）；`SrtWinACLBackend.RevokeRead/RevokeWrite` 使用真实 CLI 不支持的 `--path`；会话 grant revoke 后沙箱新建的既有文件残留继承 ACE 可覆盖写。需在 M5 sandboxd/ACL adapter 修正并重跑本票真机探针。
2. **G11 完整性**：本票已补缺 provider 启动 fail-closed 门；`cmd/pieqi/main.go` 仍未接线 provider、`sandbox_leases` 物化、srt-win/ACL backend 初始化健康检查与 `on_failure` 降级确认流程（M5-6/M4-3）。完整初始化门需 M5 接线前不得启用 `sandbox.enabled`（配置门已强制 false + 告警）。
3. **G12 自动清理**：生产 Reaper/Reconcile、`sandbox_leases` 持久化、崩溃重启对账、`SrtWinACLBackend` principal reaper 未接线（M5-3/M5-6）；当前显式清理与进程 job 回收真机通过，不能宣称崩溃场景已关闭。
4. **受限令牌**：本机非提权账户验证修复有效；仍仅 `DISABLE_MAX_PRIVILEGE`（无 capability SID/restricted SIDs 完整 per-Attempt 主体隔离，按 M2-8 范围留 M5）；需在提权/服务/Sandboxd 环境复验并保持失败 fail-closed。
5. **配置门与文档**：`sandbox.enabled` 默认仍 false；`sandbox.on_failure` 无配置字段，未知/fallback 告警忽略；本票不改非沙箱行为。

## 6. 清理结果与复跑要点

- 本票所有探针目录（`.tmp-m3-5/g10*`、`.tmp-m3-5/g12*`）及临时脚本在每次脚本 `try/finally` 与最终清理中删除；临时 Go 探针 `build/.tmp/tokenprobe*.go` 已删除；`g13_probe.txt` 不存在。
- `srt-win status` 最终：`persistent_grants.state="none"`（roots=[]）、`profile_grant.state="none"`。
- 未执行 `acl recover`、未执行 install/uninstall/profile grant；未对 `C:\Users`/`~`/仓库/服务/`C:\ProgramData` 做 grant/deny；未触碰 `D:\code\go\pieqi` 或运行中 pieqi。
- 复跑：使用新的自建临时目录与同一 PowerShell 进程 `--holder-pid $PID`，保持 `try/finally` 中 `revoke`→`restore`→`forget` 顺序与最终状态 none 检查；探针脚本不纳入仓库。