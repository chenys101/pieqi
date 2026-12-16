# 沙箱 v5 M5-2b 真实 srt-sandbox 控制面拒绝探针

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5-m5-fixes`（分支 `m5-fixes`，基线 `3ecf067`）
- 配套：
  - 显式门测试：`sandboxd/controlpipe/m5_2b_real_windows_test.go`
  - 控制面实现与默认单测记录：`docs/notes/sandbox-m5-2b-control-pipe.md`
  - 真实 doctor 探针门控范式：`docs/notes/sandbox-m5-4-doctor.md`、`sandboxd/doctor/real_windows_test.go`
- 结论：**真实 `srt-sandbox` 身份连接控制面命名管道被 DACL 拒绝**（`System.UnauthorizedAccessException`，`inner_hresult=-2147024891` 即 `0x80070005` / Access denied，进程 exit=1），当前用户连接并完成 hello 握手成功（正例），沙箱内阳性对照 `cmd /c echo` 成功（证明 exec 夹具可用），服务端未观察到任何沙箱连接（`ActiveConnections=0`）。清理后 `persistent_grants.state=none`、`profile_grant.state=none`，临时目录 `.tmp-m5-fixes` 已删除。

## 1. 探针设计

- 默认测试套件不执行任何真机操作：测试需显式设置 `PIEQI_M5_2B_RUN_REAL_PROBE=1`，否则 `t.Skip`。
- 临时根固定为 worktree 下的 `.tmp-m5-fixes`（可用 `PIEQI_M5_2B_TEMP_ROOT` 覆盖，但 basename 必须为 `.tmp-m5-fixes`；已存在则拒绝执行）。
- 同一 Go 测试进程 PID 作为 `--holder-pid` / `--held-by`：`acl grant` → `srt-win exec` → `acl revoke` → `acl restore` → `acl forget`，全部在该进程内完成；`defer` 中即使中途失败也执行清理。
- 宿主侧只对 `.tmp-m5-fixes\work` 做临时 `read`/`write` grant；不触碰其他目录、真实 `~/.pieqi`、系统账户/防火墙/注册表/计划任务/服务。
- 控制面 server：`controlpipe.NewServer` 使用唯一随机管道名；`SecurityConfig.SandboxSIDs` 注入本机 `srt-win status` 解析出的 `cys\srt-sandbox` SID，DACL 为保护 DACL + 显式 deny 沙箱 SID + 仅允许当前用户/SYSTEM/Administrators；`PeerPolicy` 使用当前用户 SID、同一沙箱 SID 和当前进程完整性 RID。
- 正例：
  - 当前用户经 `controlpipe.Dial` 连接并完成 `hello` 协商（`OK=true`, version=1）。
- 沙箱阳性对照：
  - 沙箱内 `cmd.exe /c echo M5_2B_EXEC_ALIVE` 必须 exit=0 且输出 marker，避免 exec 不可用造成“拒绝=通过”的假绿。
- 反例：
  - 沙箱内运行最小 PowerShell/.NET 客户端（`System.IO.Pipes.NamedPipeClientStream.Connect(2000)`，脚本位于临时 `work\probe-client.ps1`）尝试连接同一管道；
  - 断言：exit≠0、输出不含 `M5_2B_CLIENT_CONNECTED`、输出包含 access denied 证据（`UnauthorizedAccessException` / `0x80070005` / `-2147024891` 等）、服务端 `ActiveConnections()==0`。
- 清理与验证：
  - `acl revoke` / `acl restore` / `acl forget --json <work>` 均要求 exit=0，否则测试失败；
  - 重新读取 `srt-win status`，要求 `persistent_grants.state=none` 且 `profile_grant.state=none`；
  - 删除 `.tmp-m5-fixes` 并确认不存在。

## 2. 运行命令与原始输出

命令（仅显式 env 门触发）：

```bash
cd D:/code/go/pieqi-v5-m5-fixes/sandboxd
PIEQI_M5_2B_RUN_REAL_PROBE=1 go test ./controlpipe \
  -run TestRealWindowsControlPipeSandboxDenied_Gated -count=1 -v -timeout 120s
```

末次运行原始输出（关键片段）：

```text
=== RUN   TestRealWindowsControlPipeSandboxDenied_Gated
    m5_2b_real_windows_test.go:91: real probe: temp_root=D:\code\go\pieqi-v5-m5-fixes\.tmp-m5-fixes holder_pid=22400 sandbox_sid=S-1-5-21-516428644-1466633620-1238176749-1006
    m5_2b_real_windows_test.go:189: control pipe started: \\.\pipe\pieqi-sandboxd-1-6d4853476036aa62-07676b55bb85232ece22e209d641e889
    m5_2b_real_windows_test.go:209: host acl grant write=[work] read=[work] exit=0
    m5_2b_real_windows_test.go:223: sandbox positive control: exit=0 output="M5_2B_EXEC_ALIVE"
    m5_2b_real_windows_test.go:235: current-user hello ok: version=1 backend=controlpipe-real-probe
    m5_2b_real_windows_test.go:246: sandbox negative probe: exit=1 output="M5_2B_CLIENT_ERROR outer=System.Management.Automation.MethodInvocationException inner=System.UnauthorizedAccessException hresult=-2146233087 inner_hresult=-2147024891 native="
    m5_2b_real_windows_test.go:258: sandbox pipe connect denied by DACL (exit=1, server_active_connections=0)
    m5_2b_real_windows_test.go:110: cleanup acl revoke exit=0
    m5_2b_real_windows_test.go:110: cleanup acl restore exit=0
    m5_2b_real_windows_test.go:110: cleanup acl forget exit=0
    m5_2b_real_windows_test.go:127: post-run status: persistent_grants=none profile_grant=none
    m5_2b_real_windows_test.go:136: cleaned temp root D:\code\go\pieqi-v5-m5-fixes\.tmp-m5-fixes
--- PASS: TestRealWindowsControlPipeSandboxDenied_Gated (2.16s)
PASS
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	4.064s
```

默认套件（不设 env）验证：

```text
=== RUN   TestRealWindowsControlPipeSandboxDenied_Gated
    m5_2b_real_windows_test.go:32: set PIEQI_M5_2B_RUN_REAL_PROBE=1 to run the real srt-win control-pipe probe
--- SKIP: TestRealWindowsControlPipeSandboxDenied_Gated (0.00s)
PASS
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	1.710s
```

## 3. 结果摘要

| 项 | 结果 | 证据 |
|---|---|---|
| 默认测试不跑真机 | PASS（skip） | 未设 `PIEQI_M5_2B_RUN_REAL_PROBE` 时 skip |
| 沙箱 exec 阳性对照 | PASS | exit=0，输出 `M5_2B_EXEC_ALIVE` |
| 当前用户连接 + hello | PASS | `hello ok: version=1 backend=controlpipe-real-probe` |
| 真实沙箱连接控制管道 | 被拒（符合预期） | exit=1，`inner=System.UnauthorizedAccessException`，`inner_hresult=-2147024891`（`0x80070005` Access denied） |
| 服务端是否观察到沙箱连接 | 否 | `server_active_connections=0`（DACL 在 CreateFile 阶段拒绝） |
| 清理 | PASS | revoke/restore/forget 均 exit=0；`persistent_grants=none profile_grant=none`；`.tmp-m5-fixes` 已删除 |
| 外部复查 | PASS | 测试后 `ls .tmp-m5-fixes` 不存在；`srt-win status` 输出 `persistent= none profile= none` |

## 4. 清理与复跑

- 复跑前确保 `.tmp-m5-fixes` 不存在（测试自身也会拒绝已存在目录，不会擅自删除）。
- 复跑命令同上；测试自身在 `defer` 中停止 server、revoke/restore/forget、校验 status、删除临时根。
- 本次测试后外部复查：`.tmp-m5-fixes` 不存在；`srt-win status` 的 `persistent_grants.state=none`、`profile_grant.state=none`。
- 未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未执行真实 MCP/机器级变更；未改系统账户/防火墙/注册表/计划任务/服务。

## 5. 残余风险与未决

- **PID 复用残余风险**仍存在（见 `sandbox-m5-2b-control-pipe.md` §4）：对端令牌校验的 PID→OpenProcess 窄窗口未在本批改变；本次真机负探针在 DACL 层即被拒，未触及该窗口。
- **对端令牌校验真机路径**：本次沙箱连接在 `CreateFile` 即被 DACL 拒绝，服务端未接受连接，因此真实沙箱令牌的 `PeerInspector` 拒绝路径仍由注入单测覆盖（`TestWindowsPeerTokenRejectionInjected`），未通过放宽 DACL 强行验证。
- **可选探测未做**：未单独验证沙箱枚举 `\\.\pipe\` 或读取控制面状态（当前控制面无磁盘状态文件；管道 DACL 是边界）。如需管道枚举基线，应作为独立只读观察项记录，不应作为控制面拒绝的替代证据。
- **环境依赖**：真实探针依赖 Windows、`C:\ProgramData\pqsrt\srt-win.exe`、已安装的 `srt-sandbox` 账户、`wfp.allow_loopback=true`、沙箱内 PowerShell/.NET 可用；不满足时测试失败或 skip（不会伪造通过）。
- **控制面自身状态/生命周期**（M5-2a/M5-3 安装器、真实 `sandbox.enabled=true` 接线）仍留后续；`sandbox.enabled` 默认仍 `false`。

## 6. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-m5-fixes`（分支 `m5-fixes`）并本地 commit；未 push、未打 tag。
- 未改主 worktree `D:\code\go\pieqi-v5`、未改 `D:\code\go\pieqi`、未切主分支、未与其他并行 worktree 冲突。
- 未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000；未跑 e2e。
- 真实 srt-win 操作仅限本 worktree `.tmp-m5-fixes\`，同一测试进程 PID 完成 grant→exec→revoke/restore/forget，结束确认 `persistent_grants.state=none`、`profile_grant.state=none`，临时目录已删除；未执行 `install`/`uninstall`/`profile grant`/`acl recover`，未执行真实 MCP/机器级变更。
- `sandbox.enabled` 默认仍 `false`。
