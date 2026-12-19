# 沙箱 v5 M5-6：真实 srt-win + fs-helper + ACL + SecretDeny 端到端真机门

- 日期：2026-12-16
- 分支/基线：`real-gate`，从 `9dec16e` 创建；仅本地 worktree `D:/code/go/pieqi-v5-real-gate` 提交，不 push、不打 tag。
- 新增/修改：
  - `internal/core/sandbox_m56_real_gate_windows_test.go`（显式门：`PIEQI_M56_REAL_GATE=1`，默认 `go test` 只 skip 不触发真实 srt-win）
  - `scripts/windows/m56-real-gate.ps1`（纯 ASCII，Windows PowerShell 5.1；仅调用 gated test + 只读 `srt-win status` 后置校验，失败非 0）
  - 真实门暴露的最小修复（见 §3）：
    - `internal/sandbox/task_fs.go`、`internal/core/sandbox_task_fs.go`、`internal/core/sandbox_prod_wiring.go`：显式 `SecretDenies` 透传到 `TaskFilesystem`，宿主写/删/改名在发往 fs-helper 前拒绝命中秘密 deny 的目标；生产默认 provider 注入 `rt.secrets`。
    - `internal/sandbox/acl.go`：`srtWinPathKey` 正确剥离真实 srt-win 输出里的设备前缀（修复 forget/revoke 解析）；`GrantDenyWrite`/revoke 重 stamp 不再用仅 `denyWrite` 覆盖同一路径的 read-deny `(N)` ACE。
  - 回归测试：`internal/sandbox/task_fs_test.go`、`internal/sandbox/acl_real_semantics_test.go`、`internal/core/sandbox_provider_wiring_test.go`。
- 红线声明：未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未改 `D:/code/go/pieqi`；未绑 3000、未跑 e2e；未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未改系统账户/防火墙/注册表/计划任务/服务；未执行真实 MCP；`sandbox.enabled` 默认仍 `false`。真实 srt-win 操作仅限本 worktree 临时目录 `.tmp-m56-gate/`，同一测试进程 PID 作为 holder/deny-holder 完成 `acl stamp/grant -> srt-win exec -> acl revoke/forget/restore`；结束已关闭 helper、校验 `srt-win status` 为 `persistent_grants.state=none` / `profile_grant.state=none`，并删除临时目录。

## 1. 执行命令

直接 Go 显式门（默认套件不会运行真实 srt-win）：

```bash
PIEQI_M56_REAL_GATE=1 go test ./internal/core -run '^TestM56RealGate_SrtWinFsHelperACLSecretDeny$' -count=1 -v
```

PowerShell wrapper（纯 ASCII；解析检查 `PARSE_ERRORS=0`）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:/code/go/pieqi-v5-real-gate/scripts/windows/m56-real-gate.ps1
```

退出码：`0`（`M56_REAL_GATE_OK`）。

## 2. 真实门覆盖与实测结论

- 临时布局：`<worktree>/.tmp-m56-gate/{work,home,secret,outside,data,...}`；helper 临时可执行 `pieqi-gate.exe` 在临时根内构建（`web/dist` 占位仅在缺失时创建并在测试结束清理）；SQLite `TaskStore`/`sandbox_leases` 与 AuditStore 全部为临时目录。
- 真实组件：真实 `*sandbox.SrtWinACLBackend`（真实 CLI `C:/ProgramData/pqsrt/srt-win.exe`，同一测试 PID 作 holder/deny-holder）；真实 `SecretDenyManager` + 真实 `LeaseApplyService` + `PersistentLeaseManager` + `AssembleSandboxRuntime` + 默认真实 `SandboxFSProvider` + 临时构建的 `pieqi-gate.exe fs-helper` 子进程（默认 per-Attempt 受限令牌）+ 真实 `srt-win exec`。
- 断言结果（全部 PASS）：
  1. **多硬链接 fail-closed 预检**：给 secret 文件建硬链接别名后，`PlanLeaseForTask` 返回 `secret_hardlink_detected`，未触碰 ACL（`srt-win status` 仍全 `none`）。
  2. **租约物化**：`EnsureTaskReady` → `PlanLeaseForTask` + `MaterializePlanWithSecrets`：真实 srt-win `acl stamp`（secret denyRead/denyWrite，stamp 先于 grant）→ `acl grant --persistent`（work 写根）；`sandbox_leases` 持久化 revision=1 / 3 行 active；再以同一 holder PID `GrantRead(home)` 写入真实读根。
  3. **真实 fs-helper 子进程租约内写**：`pieqi-gate.exe fs-helper` PID 与测试进程不同、`fs-helper-backed=true`；写 `work/inside.txt` 成功，磁盘内容 `from-real-pieqi-fs-helper`。
  4. **租约外拒绝且无落盘**：覆盖写/新建/删除 outside、路径穿越（`path_traversal`）、rename 到 outside、以及 `work` 内 junction 指向 outside（`unauthorized_reparse_point`）全部拒绝，目标文件不变/未创建。
  5. **显式 secret deny**：宿主读 secret 成功；真实沙箱 `srt-win exec` 正例读 `work/inside.txt` 与读根 `home/readme.txt` 成功，读 secret 失败（exit=1，无 `M56_SECRET_VALUE`）；`SecretDenyManager.CheckPath` read/write 均为 `secret_denied`；真实 fs-helper 写路径覆盖/删除/rename secret 均被拒 `secret_denied` 且 secret 内容未变、无 rename 目标落盘。
  6. **失败 fail-closed**：缺 helper 可执行文件的 provider `TaskFilesystemFor` 返回错误/`ForTask=nil`；同进程 `NewFilesystemService` 被 `sandboxTaskFilesystem` 拒绝（不降级）；真实 fs-helper 对错误 LeaseID 返回 `lease_not_found`、对合法 lease 伪造 TaskID 返回 `out_of_lease`，均无落盘。
  7. **清理**：手动读根 claim `RevokeRead` → `CleanupTask` 关闭 helper 并 `acl forget work` + `acl restore` 秘密 deny；helper PID `alive_after_close=false`；`srt-win status`：`persistent_grants.state=none`、`profile_grant.state=none`；临时根 `.tmp-m56-gate` 已删除。
- 备注：真实物化阶段若把 secretDenyWrite 路径放进被租约写根内，`MaterializePlanWithSecrets` 会 fail-closed（`sandbox: secret_denied: path policy rejected`，`CheckGrant` 拒绝 allow 租约与活动 deny 相交）。因此本门把 secret 放在独立临时目录 `secret/`，同时用 fs-helper 宿主写路径断言 secret 被显式 deny 拒绝；这是现行策略口径，不绕过。

## 3. 真实门暴露并修复的缺陷

1. **fs-helper 宿主写路径未接线 `SecretDenies`**：`TaskFilesystemOptions` / `SandboxFSProviderConfig` 原本没有显式秘密 deny 检查，provider→fs-helper 宿主写/删/改名可能绕过 `SecretDenyManager` 的策略拒绝（只在 `sameHandleFS` 直接调用且调用方自行传 `SecretDenies` 时生效）。修复：`TaskFilesystem.requestFor`（写/删/改源）与 `Rename` 目标解析后先做 `SecretDenies.CheckResolved` 检查并返回 `secret_denied`；`SandboxFSProviderConfig.SecretDenies` 透传；`buildDefaultProvider` 注入 `rt.secrets`。回归：`TestTaskFilesystem_SecretDeniesBlockHostMutationWithinLease`、`TestSandboxWiring_FactoriesConstructRealProviderAndACL` 断言 provider 秘密管理器接线。
2. **`srtWinPathKey` 未剥离设备前缀**：真实 srt-win `acl forget --json <root>` / `acl revoke --json` 返回 `\\?\` 开头的路径，适配器原实现只 trim 少一个前导反斜杠的形态，导致 `forget output missing target path`，进而 `LeaseApplyService.RevokeTask` 失败、`CleanupTask` 无法推进到 secret `restore`。修复 `srtWinPathKey` 后清理恢复成功。回归：`TestSrtWinACLBackend_DevicePrefixStatusMatches`。
3. **同路径 read/write deny stamp 互相覆盖**：真实 srt-win 同一 holder 同一路径只保留一个 deny ACE，mask 由最近一次 stamp 决定；原 adapter 连续调用 `GrantDenyRead`（`(N)`，同时拒读/写）再 `GrantDenyWrite`（仅写拒绝）会把 `(N)` 覆盖成 write-only，导致沙箱重新可读 secret（本门首轮实测 `exit=0 out=M56_SECRET_VALUE`）。修复：read deny 已持有该路径时 `GrantDenyWrite` 不再发 `denyWrite` stamp（只记录追踪）；revoke 重 stamp 时 read 路径不再被 write-only 覆盖。回归：`TestSrtWinACLBackend_DenyReadWriteSamePathPreservesReadDeny`（模拟实测 stamp mask 语义）。

## 4. 真实运行原始输出（直接 Go 显式门，exit 0）

```text
=== RUN   TestM56RealGate_SrtWinFsHelperACLSecretDeny
    sandbox_m56_real_gate_windows_test.go:438: M56_GATE preflight: temp_root=D:\code\go\pieqi-v5-real-gate\.tmp-m56-gate holder_pid=7716 sandbox_sid=S-1-5-21-516428644-1466633620-1238176749-1006 persistent_grants.state=none profile_grant.state=none
    sandbox_m56_real_gate_windows_test.go:464: M56_GATE helper built: D:\code\go\pieqi-v5-real-gate\.tmp-m56-gate\pieqi-gate.exe
    sandbox_m56_real_gate_windows_test.go:477: M56_GATE task: id=bbad7b53-f343-405a-819c-80c9528b52a3 attempt=1 worktree=D:\code\go\pieqi-v5-real-gate\.tmp-m56-gate\work
    sandbox_m56_real_gate_windows_test.go:501: M56_GATE preflight hardlink fail-closed: code=secret_hardlink_detected (no srt-win grants applied)
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE materialize acl_call exit=0 args="acl stamp --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006" stdin="{\"denyRead\":[\"D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\secret\\\\secret.txt\"]}" stdout="" stderr="srt-win: acl stamp (deny-ace) — 1 target(s) → 2 ACE(s) (2 fresh); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE materialize acl_call exit=0 args="acl grant --persistent --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006" stdin="{\"write\":[\"D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\work\"]}" stdout="" stderr="srt-win: acl grant (persistent) — 1 root(s): 1 DACL write(s), 0 path(s) unchanged, 0 written without a walk of the tree srt-win: acl grant — 1 path(s) (0 fresh, 0 already held); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE materialize acl_call exit=0 args="acl grant --persistent --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006" stdin="{\"write\":[\"D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\work\"]}" stdout="" stderr="srt-win: acl grant (persistent) — 1 root(s): 0 DACL write(s), 1 path(s) unchanged, 0 written without a walk of the tree srt-win: acl grant — 1 path(s) (0 fresh, 0 already held); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE materialize acl_call exit=0 args="acl grant --persistent --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006" stdin="{\"write\":[\"D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\work\"]}" stdout="" stderr="srt-win: acl grant (persistent) — 1 root(s): 0 DACL write(s), 1 path(s) unchanged, 0 written without a walk of the tree srt-win: acl grant — 1 path(s) (0 fresh, 0 already held); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:568: M56_GATE lease persisted: revision=1 rows=3 all_active=true principal=attempt:bbad7b53-f343-405a-819c-80c9528b52a3:1
    sandbox_m56_real_gate_windows_test.go:569: M56_GATE materialize order: stamp_before_grant=true first_stamp=0 first_grant=1
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE read_grant acl_call exit=0 args="acl grant --persistent --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006" stdin="{\"read\":[\"D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\home\"]}" stdout="" stderr="srt-win: acl grant (persistent) — 0 root(s): 0 DACL write(s), 0 path(s) unchanged, 0 written without a walk of the tree srt-win: acl grant — 1 path(s) (1 fresh, 0 already held); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:590: M56_GATE fs-helper started: pid=20900 fs_helper_backed=true
    sandbox_m56_real_gate_windows_test.go:602: M56_GATE in_lease_write ok: path=D:\code\go\pieqi-v5-real-gate\.tmp-m56-gate\work\inside.txt canonical=D:\code\go\pieqi-v5-real-gate\.tmp-m56-gate\work\inside.txt content="from-real-pieqi-fs-helper"
    sandbox_m56_real_gate_windows_test.go:646: M56_GATE out_of_lease rejected: write/delete/rename/path_traversal all denied with no disk side effects
    sandbox_m56_real_gate_windows_test.go:663: M56_GATE junction outside write rejected: code=unauthorized_reparse_point no_disk_write=true
    sandbox_m56_real_gate_windows_test.go:679: M56_GATE sandbox positive read ok: exit=0 out="from-real-pieqi-fs-helper"
    sandbox_m56_real_gate_windows_test.go:688: M56_GATE sandbox read root ok: exit=0 out="home-read-allowed"
    sandbox_m56_real_gate_windows_test.go:698: M56_GATE sandbox secret read denied: exit=1 out="\xbeܾ\xf8\xb7\xc3\xceʡ\xa3"
    sandbox_m56_real_gate_windows_test.go:729: M56_GATE secret deny host write path: overwrite/delete/rename rejected code=secret_denied content_unchanged=true
    sandbox_m56_real_gate_windows_test.go:746: M56_GATE missing helper fail-closed: err="sandbox fs provider: helper executable unavailable: executable is unavailable"
    sandbox_m56_real_gate_windows_test.go:760: M56_GATE same-process fallback rejected by sandboxTaskFilesystem
    sandbox_m56_real_gate_windows_test.go:777: M56_GATE wrong-lease probe helper pid=6968
    sandbox_m56_real_gate_windows_test.go:789: M56_GATE wrong lease rejected: code=lease_not_found
    sandbox_m56_real_gate_windows_test.go:803: M56_GATE wrong task identity rejected: code=out_of_lease
    sandbox_m56_real_gate_windows_test.go:810: M56_GATE all assertions passed; running cleanup
    sandbox_m56_real_gate_windows_test.go:331: M56_GATE cleanup manual read root claim revoked
    sandbox_m56_real_gate_windows_test.go:339: M56_GATE cleanup rt.CleanupTask ok (helper close + revoke/restore/forget)
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE cleanup acl_call exit=0 args="acl revoke --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006 --json" stdin="" stdout="[{\"path\":\"\\\\\\\\?\\\\D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\home\",\"status\":\"revoked\"}]" stderr="srt-win: acl revoke — 1 path(s); recovery revoked 0 orphan grant(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE cleanup acl_call exit=0 args="acl forget --json D:\\code\\go\\pieqi-v5-real-gate\\.tmp-m56-gate\\work" stdin="" stdout="[{\"path\":\"\\\\\\\\?\\\\D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\work\",\"status\":\"removed\"}]" stderr="srt-win: acl forget — 1 root(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE cleanup acl_call exit=0 args="acl restore --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006 --json" stdin="" stdout="[{\"path\":\"\\\\\\\\?\\\\D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\secret\\\\secret.txt\",\"status\":\"revoked\"},{\"path\":\"\\\\\\\\?\\\\D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\secret\",\"status\":\"revoked\"}]" stderr="srt-win: acl restore (deny-ace) — 2 ACE(s); recovery revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE cleanup acl_call exit=0 args="acl stamp --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006" stdin="{\"denyWrite\":[\"D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\secret\\\\secret.txt\"]}" stdout="" stderr="srt-win: acl stamp (deny-ace) — 1 target(s) → 2 ACE(s) (2 fresh); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:312: M56_GATE cleanup acl_call exit=0 args="acl restore --holder-pid 7716 --sandbox-user-sid S-1-5-21-516428644-1466633620-1238176749-1006 --json" stdin="" stdout="[{\"path\":\"\\\\\\\\?\\\\D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\secret\\\\secret.txt\",\"status\":\"revoked\"},{\"path\":\"\\\\\\\\?\\\\D:\\\\code\\\\go\\\\pieqi-v5-real-gate\\\\.tmp-m56-gate\\\\secret\",\"status\":\"revoked\"}]" stderr="srt-win: acl restore (deny-ace) — 2 ACE(s); recovery revoked 0 orphan ACE(s)" err=""
    sandbox_m56_real_gate_windows_test.go:349: M56_GATE cleanup helper pid=20900 alive_after_close=false
    sandbox_m56_real_gate_windows_test.go:365: M56_GATE cleanup status: persistent_grants.state=none profile_grant.state=none roots=[]
    sandbox_m56_real_gate_windows_test.go:405: M56_GATE cleanup removed temp root D:\code\go\pieqi-v5-real-gate\.tmp-m56-gate
--- PASS: TestM56RealGate_SrtWinFsHelperACLSecretDeny (11.29s)
PASS
ok  	pieqi/internal/core	11.752s
```

wrapper 后置校验（exit 0）：`M56_REAL_GATE_STATUS persistent_grants.state=none profile_grant.state=none`、`M56_REAL_GATE_TEMP_ROOT_ABSENT=True`、`M56_REAL_GATE_OK`。

## 5. 清理与未决边界

- 清理确认：最终 `srt-win status` 输出 `persistent_grants.state=none profile_grant.state=none`；helper 进程已退出；`.tmp-m56-gate` 已删除；本 worktree 无遗留输出临时文件。
- **本门不等于安装器/daemon 真机门**：未覆盖 sandboxd 控制面命名管道、安装/升级/回滚/repair、真实 doctor `controlplane.reachable`/`network.outbound_denied`/`fshelper.reachable` 探针合成；测试装配中 doctor 仍用 fake pass probes 以隔离本门关注点。
- **`DenyHolderPID` 同 holder**：按本门红线使用同一测试进程 PID 作 session holder 与 deny holder，并验证清理顺序先 `RevokeRead`/`forget` 再 `restore`；生产独立长存活 deny-holder 服务仍待接线（沿用 provider-wiring 未决）。
- **fs-helper 协议窄边界**：协议不传输 `SecretDenies`（避免任意 ACL/Principal 参数）；显式 secret deny 由宿主 `TaskFilesystem` 在发请求前拒绝 + 真实 OS deny ACE 兜底，且真实物化层的 `CheckGrant` 禁止 allow 租约与活动 deny 相交。此组合下不宣称任务级秘密隔离（所有沙箱共享 `srt-sandbox` SID 口径不变）。
- **srt-win 行为观察**：实测 denyRead ACE 为 `(N)`（同时拒绝读写），仅 denyWrite 为写拒绝；本门按显式 deny 目标同时拒绝沙箱读与宿主写路径，不改变既有 srt-win 语义，也不宣称 denyRead 与 denyWrite 在 OS 层完全独立。
