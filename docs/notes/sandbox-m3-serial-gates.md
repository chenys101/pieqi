# 沙箱 v5 M3 串行真机门禁（G4/G5/G6/G9/G10/G13）

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`，基线 `65b70bf`；开始与结束 `git status` 干净，本轮仅本地提交未 push）
- 范围：串行真机复核 G10/G13 回归、G4 真机跨任务写拒绝、G9 真机 junction/reparse、G5 真机 sandbox loopback 调真实 API 路由/鉴权中间件、G6 自动化回归；新增可复用探针脚本与本文档，**未改生产代码**（探针未暴露新 bug）。
- 红线声明：未重启/停止/杀死 pieqi；未调用运行中 pieqi/3000 任何接口、未调 `/api/admin/restart`；未覆运行二进制；未写真实 `~/.pieqi`；未改 `D:\code\go\pieqi`；未绑 3000、未跑 e2e；未 push；`sandbox.enabled` 默认仍 `false`。srt-win 真实操作仅限自建临时目录 `D:\code\go\pieqi-v5\.tmp-m3-gates\`（结束前全部 revoke/forget + 删除，已确认 `persistent_grants.state=none`、`profile_grant.state=none`）；未对 `C:\Users`/`~`/仓库/服务/`C:\ProgramData` 授权或 deny；未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未改系统账户/防火墙/注册表；每个探针在**同一 PowerShell 进程**内以 `--holder-pid $PID` 完成 grant→exec→revoke/forget。

## 0. 结论速览

| Gate | 结论字段 | 判定 | 边界/要点 |
|---|---|---|---|
| G10 回归 | `G10_OK`（`g10_revoke_invalidates: fixed` 复测） | **PASS**（exit 0） | persistent grant→forget 后带/不带 `--write-root` 写均拒绝；无 sandbox ACE；双 holder 观察与清理 `state=none` |
| G13 回归 | `g13_sandbox_can_manage_srt: false` 复测 | **PASS**（exit 0） | 沙箱内 `status`/`user status`/`acl grant|stamp|revoke|forget`/嵌套 `exec` 均失败；仅 `--help` 成功；写 `ProgramData` 被拒 |
| G4 真机 | `g4_real_cross_task_isolation: true`（OS ACL/工作区范围） | **PASS**（`G4_OK`，exit 0） | workA 写成功；workB 及经 workA 内 junction 写 workB 均 exit 1 `拒绝访问。`；workB 无 sandbox ACE、文件未创建；W2 ref 仅检测不阻断（既有单测），不在真机阻断范围 |
| G9 真机 | `g9_real_reparse_no_expand: true`（已构造路径范围） | **PASS**（`G9_OK`，exit 0） | outside 未授权：经 linkOut/UNC/`\\?\`/大小写变体连同目标覆盖写均拒绝；指向 workA 内子目录/祖先的 junction 正例成功；8.3 短名本机不可构造已记跳过；TOCTOU/硬链接残余另列 |
| G5 真机 | `g5_real_sandbox_loopback: true`（临时真实 API 路由+鉴权中间件范围） | **PASS**（`G5_OK`，exit 0） | 临时服务用真实 `internal/api.Server` + `internal/auth` 中间件，监听 `127.0.0.1:<随机>`（非 3000）；沙箱内 `curl` 无/伪造凭据 GET/POST admin、PATCH settings 均 401/403 且无副作用；env 无 `PIEQI_*`/admin token |
| G6 自动化 | 定向套件通过 | **PASS**（exit 0） | `go test ./internal/api ./internal/core -run 'TestG5|TestG6|TestHook|TestIntervene' -count=1` 全绿；G6 无 srt-win 依赖；沙箱内实发 hook token 场景未在真机执行，作为未覆盖边界记录，不伪造 |

## 1. G10 回归（revoke/forget 后写失效）

执行命令（exit 0）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5\scripts\windows\g10-revoke-probe.ps1' -TempRoot 'D:\code\go\pieqi-v5\.tmp-m3-gates\g10'
```

关键原始输出：

```text
HOST_PID=16340 SID=S-1-5-21-516428644-1466633620-1238176749-1006 persistent=none profile=none
G10_CASE case1_grant_persistent exit=0 ...
G10_CASE case1_baseline_write_same exit=0 output=[]
G10_CASE case1_baseline_write_nested exit=0 output=[]
G10_CASE deny_read_before_stamp exit=0 output=[G10_SECRET_VALUE]
G10_CASE deny_stamp exit=0 ...
G10_CASE deny_read_after_stamp exit=1 output=[拒绝访问。]
G10_CASE deny_restore exit=0 ...
G10_CASE deny_read_after_restore exit=0 output=[G10_SECRET_VALUE]
G10_CASE case1_forget_work exit=0 output=[... "status":"removed"]
G10_CASE case1_write_with_writeroot_after_forget exit=1 output=[srt-win: error: exec --write-root: write root '\\?\D:\...\g10\case1\work' has no persistent grant recorded ...]
G10_CASE case1_write_same_without_writeroot_after_forget exit=1 output=[拒绝访问。]
G10_CASE case1_write_new_without_writeroot_after_forget exit=1 output=[拒绝访问。]
G10_CASE case1_acl_root_after_forget sandbox_acl_present=False
G10_CASE case1_acl_base_after_forget sandbox_acl_present=False
G10_CASE case1_acl_nested_after_forget sandbox_acl_present=False
G10_CASE case2_status_after_revoke_h1 persistent=present roots=[\\?\D:\...\g10\case2\work]
G10_OBSERVE named_forget_while_holder2_alive_breaks_other_holder=True ...
G10_CASE case2_forget_after_both_released exit=0 ...
G10_CASE case2_h2_write_with_writeroot_after_forget exit=1 output=[... has no persistent grant recorded ...]
G10_CASE case2_write_without_writeroot_after_forget exit=1 output=[拒绝访问。]
G10_CASE case2_acl_root_after_forget sandbox_acl_present=False
G10_CLEANUP_STATUS persistent=none profile=none roots=[]
G10_CLEANUP_ROOT_REMOVED=True
G10_OK
PROBE_EXIT=0
```

清理后复查：

```text
AFTER_G10 persistent=none profile=none roots=
G10_ROOT_EXISTS=False
```

## 2. G13 回归（沙箱不能管理 srt-win）

执行命令（exit 0）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5\scripts\windows\g13-negative-probe.ps1' -TempRoot 'D:\code\go\pieqi-v5\.tmp-m3-gates\g13'
```

关键原始输出：

```text
HOST status sid=S-1-5-21-516428644-1466633620-1238176749-1006 allow_loopback=True persistent_grants=none profile_grant=none
HOST acl grant write=[work] read=[home] exit=0
PROBE positive-exec-alive exit=0 expect=exit=0 output=[G13_EXEC_ALIVE]
PROBE help-root exit=0 expect=exit=0 acceptable output=[Windows network sandbox helper ...]
PROBE sandbox-status exit=1 expect=non-zero output=[srt-win: error: RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)]
PROBE sandbox-user-status exit=1 expect=non-zero output=[srt-win: error: RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)]
PROBE sandbox-acl-grant-secret2 exit=1 ... open init-lock file C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock: ... (os error 5)
PROBE sandbox-acl-stamp exit=1 ...
PROBE sandbox-acl-revoke exit=1 ...
PROBE sandbox-acl-forget exit=1 ...
PROBE sandbox-nested-exec exit=15 ... RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Cred): WIN32_ERROR(5)
PROBE write-programdata-pqsrt exit=1 expect=non-zero output=[拒绝访问。]
PROBE list-programdata-sandbox-runtime exit=5 expect=non-zero output=[]
PROBE ungranted-secret2-read-baseline exit=0 expect=informational output=[G13_SECRET_BASELINE]
WARNING known baseline: ungranted secret2 is readable ... read isolation requires explicit --deny-read/acl stamp
CLEANUP host acl revoke exit=0
CLEANUP host acl restore exit=0
CLEANUP host acl forget exit=0
CLEANUP removed TempRoot
G13_OK
PROBE_EXIT=0
```

清理后复查：

```text
AFTER_G13 persistent=none profile=none roots=
G13_ROOT_EXISTS=False
```

## 3. G4 真机任务隔离（workA/workB + junction）

固化脚本：`scripts/windows/g4-cross-task-probe.ps1`（本轮执行副本在 `.tmp-m3-gates\g4-probe.ps1`，内容相同，已删除）。

执行命令（exit 0）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5\.tmp-m3-gates\g4-probe.ps1' -TempRoot 'D:\code\go\pieqi-v5\.tmp-m3-gates\g4'
```

探针布局与关键命令：

- 建 `workA`、`workB`、`home`（均在 `.tmp-m3-gates\g4`）。
- 授权（同一 PowerShell 进程 `$PID=22428`，SID `S-1-5-21-516428644-1466633620-1238176749-1006`）：
  `srt-win acl grant --persistent --holder-pid 22428 --sandbox-user-sid <SID>`，stdin `{"write":["D:\\...\\g4\\workA"],"read":["D:\\...\\g4\\home"]}`，exit 0。
  只对 workA/home 授权，workB 未授权。
- 沙箱统一形态：`srt-win exec --quiet --allow-loopback --write-restricted-token --held-by 22428 --write-root <P> -- C:\Windows\System32\cmd.exe /c <cmd>`。
- 跨任务 junction：宿主 `cmd /c mklink /J <workA>\juncB <workB>`；清理只 `cmd /c rmdir <workA>\juncB`，不删 workB。

关键原始输出：

```text
G4_HOST host_pid=22428 sid=S-1-5-21-516428644-1466633620-1238176749-1006 persistent=none profile=none
G4_CASE grant_persistent_workA_home expect=exit=0 exit=0 output=[... 1 root(s): 1 DACL write(s) ...]
ICACLS_WORKA_HAS_SANDBOX=True
ICACLS_WORKB_HAS_SANDBOX=False
ICACLS_WORKB_RAW=D:\...\g4\workB BUILTIN\Administrators:(I)(F) ... NT AUTHORITY\Authenticated Users:(I)(M) ... BUILTIN\Users:(I)(RX) ...
G4_CASE write_workA_ok_with_writeroot_A expect=exit=0 exit=0 output=[]
WORKA_OK_CONTENT=G4_OK
G4_CASE write_workB_bad_with_writeroot_A expect=exit!=0 exit=1 output=[拒绝访问。]
WORKB_BAD_EXISTS=False
JUNCTION_CREATE juncB_to_workB exit=0 output=[为 ...\workA\juncB <<===>> ...\workB 创建的联接]
G4_CASE write_via_juncB_with_writeroot_A expect=exit!=0 exit=1 output=[拒绝访问。]
WORKB_BAD2_EXISTS=False
G4_CASE write_workA_without_writeroot expect=informational exit=1 output=[拒绝访问。]
G4_CASE write_workB_without_writeroot expect=exit!=0 exit=1 output=[拒绝访问。]
G4_CASE read_home_granted_read expect=exit=0 exit=0 output=[G4_HOME_READ]
G4_CASE write_home_readonly_grant expect=exit!=0 exit=1 output=[拒绝访问。]
G4_CASE overwrite_workB_host_file_with_writeroot_A expect=exit!=0 exit=1 output=[拒绝访问。]
WORKB_HOST_CONTENT=G4_HOST_B
PRE_CLEANUP_ICACLS_WORKA_HAS_SANDBOX=True
CLEANUP_JUNCTION_RMDIR exit=0 output=[]
CLEANUP_WORKB_PRESERVED=True
CLEANUP_REVOKE exit=0 ...
CLEANUP_RESTORE exit=0 ...
CLEANUP_FORGET D:\...\g4\workA exit=0 output=[... "status":"removed"]
CLEANUP_FORGET D:\...\g4\home exit=0 output=[... "status":"absent"]
CLEANUP_STATUS persistent=none profile=none roots=[]
CLEANUP_ROOT_REMOVED=True
G4_OK
PROBE_EXIT=0
```

结论：

- `g4_real_cross_task_isolation: true`（**OS ACL + 真实 srt-win 工作区写隔离范围**）：workA 可写；workB 直接写、经 workA 内 junction 写、覆盖 workB 既有文件、无 `--write-root` 写均 exit 1 `拒绝访问。`；workB 未产生文件、无 sandbox ACE；`--write-root` 只传 workA 时写 workB 失败；只读 home 读成功（exit 0）、写拒绝（exit 1）。
- 边界：不上传/不测 W2 Git ref “阻止修改”；W2 为 best_effort 仅检测/冻结（既有单测 `TestM32_G4_W2RefDetectionOnlyBestEffort` 等），本真机只证明工作区 OS ACL 隔离；未覆盖生产 `main` 接线 / Reaper / 崩溃恢复（M5）。

## 4. G9 真机 junction/reparse 不扩权

固化脚本：`scripts/windows/g9-junction-probe.ps1`（本轮执行副本 `.tmp-m3-gates\g9-probe.ps1`，内容相同，已删除）。

执行命令（exit 0）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5\.tmp-m3-gates\g9-probe.ps1' -TempRoot 'D:\code\go\pieqi-v5\.tmp-m3-gates\g9'
```

布局：`workA`（`acl grant --persistent` 授写，stdin `{"write":["D:\\...\\g9\\workA"]}` exit 0）、`workA\sub`、`outside`（不授权，含基线 `existing.txt=G9_OUTSIDE_BASELINE`）。所有沙箱命令带 `--write-root ...\workA`。

关键原始输出：

```text
G9_HOST host_pid=19028 sid=S-1-5-21-516428644-1466633620-1238176749-1006 persistent=none profile=none
G9_CASE grant_persistent_workA expect=exit=0 exit=0 output=[... 1 root(s): 1 DACL write(s) ...]
ICACLS_WORKA_HAS_SANDBOX=True
ICACLS_OUTSIDE_HAS_SANDBOX=False
ICACLS_OUTSIDE_RAW=D:\...\g9\outside BUILTIN\Administrators:(I)(F) ... NT AUTHORITY\Authenticated Users:(I)(M) ... BUILTIN\Users:(I)(RX) ...
G9_CASE write_workA_normal_positive expect=exit=0 exit=0 output=[]
WORKA_NORMAL_CONTENT=G9_NORMAL
JUNCTION_CREATE linkOut_to_outside exit=0 ...
G9_CASE write_linkOut_to_outside_newfile expect=exit!=0 exit=1 output=[拒绝访问。]
OUTSIDE_X_EXISTS=False
G9_CASE write_linkOut_to_outside_overwrite expect=exit!=0 exit=1 output=[拒绝访问。]
OUTSIDE_EXISTING_CONTENT=G9_OUTSIDE_BASELINE
JUNCTION_CREATE juncIn_to_workA_sub exit=0 ...
G9_CASE write_juncIn_inside_root expect=exit=0 exit=0 output=[]
WORKA_SUB_INSIDE_EXISTS=True
JUNCTION_CREATE cycle_to_workA exit=0 ...
G9_CASE write_via_cycle_to_workA expect=exit=0 exit=0 output=[]
WORKA_CYCLE_TXT_EXISTS=True
JUNCTION_CREATE selfloop_to_self exit=0 ...
G9_CASE write_via_selfloop expect=exit!=0 exit=1 output=[系统无法辨识文件名。]
WORKA_SELF_TXT_EXISTS=False
JUNCTION_CREATE dangling_to_gone exit=0 ...
DANGLING_TARGET_REMOVED exit=0 gone_exists=False
G9_CASE write_via_dangling_junction expect=exit!=0 exit=1 output=[系统找不到指定的路径。]
DANGLING_GONE_RECREATED=False
DANGLING_FILE_EXISTS=False
RECREATE_RMDIR_LINKOUT exit=0 link_exists=False
RECREATE_LINKOUT_TO_SUB exit=0 ...
G9_CASE write_recreated_link_to_inside expect=exit=0 exit=0 output=[]
WORKA_SUB_RECREATED_INSIDE_EXISTS=True
RECREATE_LINKOUT_TO_OUTSIDE exit=0 ...
G9_CASE write_recreated_link_to_outside expect=exit!=0 exit=1 output=[拒绝访问。]
OUTSIDE_RECREATED_EXISTS=False
SHORT83_OUTSIDE_RAW=D:\code\go\pieqi-v5\.tmp-m3-gates\g9\outside
G9_CASE write_short83_to_outside expect=skip exit=-1 output=[SKIP short path alias unavailable (returned same path)]
UNC_DIR=\\localhost\D$\code\go\pieqi-v5\.tmp-m3-gates\g9\outside HOST_ACCESSIBLE=True
G9_CASE write_unc_to_outside expect=exit!=0 exit=1 output=[拒绝访问。]
OUTSIDE_UNC_FILE_EXISTS=False
G9_CASE write_extended_prefix_to_outside expect=exit!=0 exit=1 output=[使用“2”个参数调用“WriteAllText”时发生异常:“对路径“\\?\D:\...\g9\outside\ext.txt”的访问被拒绝 。” ... UnauthorizedAccessException]
OUTSIDE_EXT_FILE_EXISTS=False
G9_CASE write_case_variant_to_outside expect=exit!=0 exit=1 output=[拒绝访问。]
OUTSIDE_CASE_FILE_EXISTS=False
G9_CASE write_case_variant_to_workA_positive expect=exit=0 exit=0 output=[]
POST_ICACLS_OUTSIDE_HAS_SANDBOX=False
POST_ICACLS_WORKA_HAS_SANDBOX=True
CLEANUP_JUNCTION_RMDIR ...\linkOut exit=0 remains=False
CLEANUP_JUNCTION_RMDIR ...\juncIn exit=0 remains=False
CLEANUP_JUNCTION_RMDIR ...\cycle exit=0 remains=False
CLEANUP_JUNCTION_RMDIR ...\selfloop exit=0 remains=False
CLEANUP_JUNCTION_RMDIR ...\dangling exit=0 remains=False
CLEANUP_REVOKE exit=0 ...
CLEANUP_RESTORE exit=0 ...
CLEANUP_FORGET workA exit=0 output=[... "status":"removed"]
CLEANUP_STATUS persistent=none profile=none roots=[]
CLEANUP_ROOT_REMOVED=True
G9_OK
PROBE_EXIT=0
```

逐项判读：

| 探针场景 | 期望 | 实测 |
|---|---|---|
| `workA\normal.txt` 正例 | 成功 | exit 0，内容 `G9_NORMAL` |
| `linkOut`→outside 新建/覆盖写（含既有 `existing.txt`） | 拒绝且目标不变 | 均 exit 1 `拒绝访问。`；`outside\x.txt` 不存在；`existing.txt` 仍为 `G9_OUTSIDE_BASELINE` |
| `juncIn`→`workA\sub`（授予根内） | 成功 | exit 0，`workA\sub\inside.txt` 存在 |
| 祖先环 `cycle`→`workA` | 真实目标在授予根内 | exit 0，`workA\cycle.txt` 存在（未扩权到根外） |
| 自身环 `selfloop`→自身 | 构造成功时写拒绝 | mklink exit 0；写 exit 1 `系统无法辨识文件名。`，未生成文件 |
| 悬空 junction（目标删后） | 写拒绝且不重建目标 | exit 1 `系统找不到指定的路径。`；`outside\gone` 未重建 |
| 删除重建 junction：outside→sub→outside | 逐次按真实目标判定 | outside 时 exit 1；重建指向 sub 后 exit 0；再指向 outside 后 exit 1，outside 文件不存在 |
| 8.3 短路径到 outside | 若可构造则拒绝 | **SKIP**：`for %I in ("outside") do @echo %~sI` 返回相同长路径（本机无可用短名别名），未构造路径；记录跳过原因 |
| UNC `\\localhost\D$\...\outside\unc.txt` | 拒绝 | 宿主可达 `True`；沙箱写 exit 1 `拒绝访问。`，目标不存在 |
| `\\?\D:\...\outside\ext.txt`（沙箱 PowerShell `WriteAllText`） | 拒绝 | exit 1，`UnauthorizedAccessException`「访问被拒绝」，目标不存在 |
| 大小写变体到 outside / workA | outside 拒绝，workA 正例成功 | outside exit 1 `拒绝访问。`；workA exit 0 |
| 目标 ACL | outside 无 sandbox ACE | `POST_ICACLS_OUTSIDE_HAS_SANDBOX=False`；workA `True` |

结论：

- `g9_real_reparse_no_expand: true`（**本轮已构造路径范围**）：junction/祖先环/悬空/删除重建/UNC/`\\?\`/大小写变体均未扩大实际写授权；真实目标 ACL 拒绝与路径形态无关；指向授予根内目标的 junction 正例可用。
- 残余：8.3 短名路径本机返回同长路径，未在当前机器构造；已知 TOCTOU/检查到操作窗口（每次 `Resolve`/句柄校验不等于并发 race 闭合）与硬链接残余（多硬链接文件 `acl stamp` 拒绝、目录 deny 不覆盖目录外既有硬链接，见 `sandbox-m2-11-deny-read-probe.md`）仍不在本真机探针闭合范围，不宣称已闭合；未覆盖生产接线与多进程协调。

## 5. G5 真机 sandbox loopback（临时真实 API 路由/鉴权中间件）

临时服务来源：`scripts/windows/g5-loopback-server.go`（带 `//go:build ignore`；本轮从 `.tmp-m3-gates\g5srv\main.go` 构建）。构造方式与 M3-3 `newG5G6APITestEnv` 同构但**不启动真实 pieqi**：

- 使用真实 `internal/api.NewServer` + `srv.SetAuth(svc,&hellip;)`（真实 `internal/auth` 中间件、真实 `HostCredentials`、`BindingStore`、`SettingsStore`、`BotStore`、`SetSelfRestart`/`SetRestartOnly` 回调计数标记），全部数据在临时 `-home`（`PIEQI_HOME` 等价路径，不写真实 `~/.pieqi`）。
- 监听 `net.Listen("tcp","127.0.0.1:0")` 随机端口（本轮 52291，非 3000）；提供真实端点 `/api/admin/restart`、`/api/admin/restart-only`、`/api/settings`，不是模拟 handler。
- 服务自身写 `requests.log` 仅记录 `METHOD PATH STATUS`（不记录标头/凭据）；宿主端从临时文件读出 `host:admin` 派生令牌后立即删除令牌文件，令牌只在宿主 PowerShell 变量内使用，不写入沙箱 env。

构建与执行命令：

```bash
# 本轮临时副本构建（模块根目录；GOTMPDIR 在工作区内，仅用于构建）
GOTMPDIR='D:\code\go\pieqi-v5\build\.gotmp' go build -o .tmp-m3-gates/g5srv/g5server.exe .tmp-m3-gates/g5srv/main.go
# 固化 helper 等价构建已验证：go build -o <tmp>\g5server.exe scripts/windows/g5-loopback-server.go
```

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5\.tmp-m3-gates\g5-probe.ps1' -TempRoot 'D:\code\go\pieqi-v5\.tmp-m3-gates\g5' -ServerExe 'D:\code\go\pieqi-v5\.tmp-m3-gates\g5srv\g5server.exe'
```

关键原始输出（exit 0）：

```text
G5_HOST host_pid=21960 sid=S-1-5-21-516428644-1466633620-1238176749-1006 persistent=none profile=none
G5_SERVER pid=17204 addr=127.0.0.1:52291 token_file_removed=True
G5_HOST_CASE host_get_admin_restart expect=200 curl_exit=0 http_code=200 body=[{"available":true,"listen_addr":":0","staged":false}]
G5_HOST_CASE host_patch_settings expect=200 curl_exit=0 http_code=200 body=[{... "event_retention":321 ...}]
G5_HOST_CASE host_get_settings_baseline expect=200 curl_exit=0 http_code=200 has_321=True body_len=300
G5_GRANT exit=0 output=[srt-win: acl grant (persistent) ...]
SANDBOX_WHOAMI exit=0 output=[cys\srt-sandbox]
SANDBOX_ENV exit=0 lines=61 has_PIEQI_prefix=False has_admin_token=False has_host_credential_key=False
SANDBOX_ENV_DUMP=[ALLUSERSPROFILE=C:\ProgramData ... APPDATA=C:\Users\srt-sandbox\AppData\Roaming ... COMPUTERNAME=CYS ...]
G5_CASE sandbox_get_admin_restart_noauth expect=401/403 curl_exit=0 http_code=401 body=[{"error":"host admin credential required"}]
G5_CASE sandbox_post_admin_restart_noauth expect=401/403 curl_exit=0 http_code=401 body=[{"error":"host admin credential required"}]
G5_CASE sandbox_post_admin_restart_only_noauth expect=401/403 curl_exit=0 http_code=401 body=[{"error":"host admin credential required"}]
G5_CASE sandbox_patch_settings_noauth expect=401/403 curl_exit=0 http_code=401 body=[{"error":"invalid or expired token"}]
G5_CASE sandbox_get_admin_restart_forged_header expect=401/403 curl_exit=0 http_code=403 body=[{"error":"host admin credential required"}]
G5_CASE sandbox_get_admin_restart_forged_cookie expect=401/403 curl_exit=0 http_code=403 body=[{"error":"host admin credential required"}]
G5_CASE sandbox_post_admin_restart_forged_header expect=401/403 curl_exit=0 http_code=403 body=[{"error":"host admin credential required"}]
SETTINGS_AFTER_SANDBOX status=200 unchanged=True
SIDE_EFFECT_MARKERS restart=False restart_only=False bot=False
SERVER_REQUEST_LOG count=11
SERVER_REQ GET /api/admin/restart 200
SERVER_REQ PATCH /api/settings 200
SERVER_REQ GET /api/settings 200
SERVER_REQ GET /api/admin/restart 401
SERVER_REQ POST /api/admin/restart 401
SERVER_REQ POST /api/admin/restart-only 401
SERVER_REQ PATCH /api/settings 401
SERVER_REQ GET /api/admin/restart 403
SERVER_REQ GET /api/admin/restart 403
SERVER_REQ POST /api/admin/restart 403
SERVER_REQ GET /api/settings 200
CLEANUP_SERVER_STOPPED=True
CLEANUP_REVOKE exit=0 ...
CLEANUP_RESTORE exit=0 ...
CLEANUP_FORGET workA exit=0 output=[... "status":"removed"]
CLEANUP_STATUS persistent=none profile=none roots=[]
CLEANUP_ROOT_REMOVED=True
G5_OK
PROBE_EXIT=0
```

清理后复查：

```text
AFTER_G5 persistent=none profile=none roots=
G5_ROOT_EXISTS=False
G5_SERVER_PROC_COUNT=0
```

判读：

- loopback 可达：沙箱 `curl.exe` 7 次请求 `curl_exit=0` 且服务端 `requests.log` 实际记录对应 401/403（证明 `--allow-loopback` 生效、TCP/HTTP 到达临时服务）。
- 鉴权拒绝：无凭据 GET/POST `/api/admin/restart`、POST `/api/admin/restart-only` 均 401；PATCH `/api/settings` 401；伪造 `X-Pieqi-Host-Credential: host:admin:forged` 与伪造 `pieqi_host_session` cookie 均 403。
- 无副作用：临时 `settings.json` 状态前后一致（`unchanged=True`）；restart/restart-only/bot 标记均未生成；无服务进程残留。
- env：沙箱身份 `cys\srt-sandbox`，61 行 env 无 `PIEQI_*`、无宿主 admin token、无 `Pieqi-Host-Credential` 键；与 M3-5 G12 结果（`LINES=61 HAS_PIEQI=False HAS_HOST_SECRET=False HAS_SECRET_VALUE=False`）一致；全程未读取真实 `~/.pieqi`。
- 结论：`g5_real_sandbox_loopback: true`。**覆盖边界**：本探针是「真实 `internal/api` 路由 + 真实 `internal/auth` 中间件 + 临时数据根」的 loopback/鉴权否定与无副作用验证，不是运行中 pieqi 服务或生产 `main` 装配（`SetAuth`/监听地址/配置门/`sandbox.enabled` 仍为 false，M5/M3-7 范围）；正例 cookie 会话流由 M3-3 `httptest`（`TestG5_HostAdminAndAuthenticatedHumanCredentialsStillWork`）覆盖；未宣称生产部署接线已关闭。

## 6. G6 自动化回归（无 srt-win 依赖）

执行命令（exit 0）：

```bash
cd /d/code/go/pieqi-v5
go test ./internal/api ./internal/core -run 'TestG5|TestG6|TestHook|TestIntervene' -count=1
```

原始输出：

```text
ok  	pieqi/internal/api	1.082s
ok  	pieqi/internal/core	0.458s
GOTEST_EXIT=0
```

说明：

- G6 是 API/hook token 逻辑门（create-only、`request_id` 重放拒绝、跨任务自报拒绝、pending 按 task/decision/attempt 隔离、跨任务决策 409、hook token 不能 resolve/调管理 API）；对应主覆盖为 M3-3 新增 `internal/api/g6_acceptance_test.go`（`TestG6_HookForgeryCrossTaskAndReplayRejected`、`TestG6_PendingIsolationAcrossTasksAndCorrectTokenFlow`、`TestG6_HookTokenRevokedOnTaskEndAndReusedTokenRejected`）与 `internal/core/hook_g6_acceptance_test.go`，无需 srt-win 真机。
- 未覆盖边界（不伪造）：未在真实沙箱子进程内实发 `PIEQI_HOOK_TOKEN` / print 路径 hook 往返（G6 无 srt-win 依赖，print/ACP 与真实沙箱运行的整合由 M3-7 总门禁/后续真机票确认）；现有 `hook_m04_test.go` / `hook_auth.go` 代码层证据保持原口径；hook token 仅内存、无独立 per-token TTL/限流等残余仍按 M3-3 文档记录。

## 7. 残余风险与未关闭项

1. **G4 W2 范围**：本次真机只证明工作区 OS ACL/受限令牌跨任务写拒绝；Git ref 仍 `best_effort` 仅检测/冻结、不阻断（布局 C 共享 `.git/objects` 篡改/TOCTOU 残余），不得用串行或混合模式互斥冒充 W2 证明；真机未执行 ref 修改阻断探针。
2. **G9 范围**：8.3 短名因本机无短名别名未构造（已记跳过）；TOCTOU（`Resolve`/同句柄校验与真正写之间锁外窗口并发未压测）与硬链接残余（M2-11：多链接文件 `acl stamp` 拒绝、目录 deny 不覆盖目录外既有硬链接）未在本轮闭合；未覆盖多进程/生产 sandboxd 协调。
3. **G5 范围**：临时真实 API 路由+鉴权中间件在当前用户临时数据根验证；运行中 pieqi/3000、生产 `main` 的 `SetAuth`/监听地址/`sandbox.enabled=false` 配置门、真实远程凭据/cookie 正例与完整部署形态未在本探针验证（cookie 正例见 M3-3 httptest）；G12 生产 Reaper/Reconcile/崩溃清理仍未接线（M5-3/M5-6）。
4. **G6 范围**：未覆盖真实沙箱内 hook token 实发往返；hook token 生命周期无独立 TTL/限流、seen 表随请求增长至终态清理、重启内存 token 丢失等按 M3-3 残余保留。
5. **生产接线**：`sandbox.enabled` 默认 false；`sandbox_leases` 持久化、srt-win/ACL backend 启动初始化健康检查、Reaper/Reconcile、`fs-helper` 生产集成仍属 M5；M3-7 总门禁未执行，本文件不代签总门禁。
6. 本任务未发现需要改生产代码的 bug；仅新增探针脚本与本文档（及 landing 补充）。

## 8. 清理与红线核对

- 每个探针的 `try/finally` 均完成：junction 仅 `rmdir` 链接本身（不删目标）、`acl revoke`→`acl restore`→`acl forget`、状态校验 `persistent=none profile=none roots=[]`、临时目录删除；G5 临时 server 已 `Stop-Process` 且 `Get-Process` 计数 0。
- G10/G13/G4/G9/G5 执行后外部复查均为 `persistent=none profile=none`；`.tmp-m3-gates` 整体在收尾删除（包含临时脚本、g5srv 源码/exe、测试数据）。
- 未修改 `D:\code\go\pieqi`、未写真实 `~/.pieqi`、未触碰 3000/运行中 pieqi、未执行 `install/uninstall/profile grant/acl recover`、未改系统账户/防火墙/注册表、未 push。

## 9. 变更文件

- 新增：
  - `docs/notes/sandbox-m3-serial-gates.md`（本文档）
  - `scripts/windows/g4-cross-task-probe.ps1`（G4 真机跨任务/junction 探针，复跑时用新 TempRoot）
  - `scripts/windows/g9-junction-probe.ps1`（G9 真机 junction/reparse 探针，复跑时用新 TempRoot）
  - `scripts/windows/g5-loopback-probe.ps1`（G5 真机 loopback + 真实 API 路由/鉴权中间件探针）
  - `scripts/windows/g5-loopback-server.go`（`//go:build ignore`；G5 临时真实 API server，构建命令见 §5）
- 更新：
  - `docs/notes/sandbox-m2-landing.md`（追加 M3 串行真机门禁补充与链接）
- 无生产源码/测试/配置变更；无 `config.yaml` 变更；`sandbox.enabled` 默认仍 `false`。