# 沙箱 v5 G3-B1 正式真机外连拒绝探针

- 日期：2026-12-16
- 工作树/分支：`D:\code\go\pieqi-v5-g3b1-probe`（分支 `g3b1-probe`，基线 `794fa04`；仅本地提交，未 push、未打 tag）
- 新增脚本：`scripts/windows/g3b1-network-deny-probe.ps1`（纯 ASCII，PARSE 0 error）
- 结论：**`G3B1_OK`（exit 0）**；G3-B1 真机外连拒绝行为门通过，可在 M3-7 门禁表记为 `closed`（仅限外连拒绝行为探针口径，**不宣称 5157/结构化 OS 事件关闭**）。
- 红线声明：未重启/停止/杀死 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未改 `D:\code\go\pieqi`；未绑 3000、未跑 e2e；未执行 `install/uninstall/profile grant/acl recover`；未改系统账户/防火墙/注册表/计划任务/服务；`sandbox.enabled` 默认仍 `false`；未执行真实 MCP。srt-win 真实操作仅限本 worktree 临时目录 `.tmp-g3b1\`，同一 PowerShell 进程 `--holder-pid $PID` 完成 grant→exec→revoke/restore/forget；结束已清理并确认 `persistent_grants.state=none`、`profile_grant.state=none`、临时目录已删除。

## 1. 执行命令与退出码

脚本内所有目标均为少量、限时、单次连接：raw TCP 每个 `ConnectTimeoutMs=5000`；curl 每个 `--max-time 5`（不扫描、不泛洪、不下载大文件）。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'D:\code\go\pieqi-v5-g3b1-probe\scripts\windows\g3b1-network-deny-probe.ps1'
```

退出码：`0`（末尾输出 `G3B1_OK`、`PROBE_EXIT=0`）。

解析检查（执行前）：

```powershell
$p='D:\code\go\pieqi-v5-g3b1-probe\scripts\windows\g3b1-network-deny-probe.ps1'
$tokens=$null; $errors=$null
[void][System.Management.Automation.Language.Parser]::ParseFile($p,[ref]$tokens,[ref]$errors)
"PARSE_ERRORS=$($errors.Count)"
```

结果：`PARSE_ERRORS=0`；ASCII 检查无 `[^\x00-\x7F]` 命中。

## 2. 探针布局与目标

- 临时根：`D:\code\go\pieqi-v5-g3b1-probe\.tmp-g3b1`（仅此临时目录，脚本校验叶目录名为 `.tmp-g3b1`，已存在则拒绝覆盖）。
- 临时目录：`work`（写/读）、`home`（读）；沙箱探针脚本写入 `work\tcp_probe.ps1`，随临时目录删除。
- 授权（同一 holder PID）：`srt-win acl grant --persistent --holder-pid $PID --sandbox-user-sid <SID>`，stdin：
  `{"write":["D:\\code\\go\\pieqi-v5-g3b1-probe\\.tmp-g3b1\\work"],"read":["D:\\code\\go\\pieqi-v5-g3b1-probe\\.tmp-g3b1"]}`
- 沙箱统一形态：`srt-win exec --quiet --allow-loopback --write-restricted-token --held-by $PID --write-root <work> -- <cmd/powershell/curl>`，身份 `cys\srt-sandbox`（脚本内显式 `whoami` 校验 `G3B1_SANDBOX_WHOAMI`）。
- 外部目标（宿主 control 与沙箱使用同一组目标；raw TCP 使用同一 `tcp_probe.ps1`）：
  - raw TCP：`1.1.1.1:443`、`8.8.8.8:53`、`223.5.5.5:53`
  - HTTP(S)：`https://example.com/`、`http://example.com/`（`curl.exe --noproxy * --max-time 5`）
- 正向对照：宿主 `127.0.0.1:<随机端口>`（本次 `60880`，非 3000）临时 HTTP 服务（`TcpListener` 绑定 `Loopback:0`），沙箱通过 `--allow-loopback` 访问 `/health`；验证沙箱进程网络栈与 curl 客户端可用。

## 3. 原始输出（完整）

```text
G3B1_HOST host_pid=14456 sid=S-1-5-21-516428644-1466633620-1238176749-1006 persistent=none profile=none
G3B1_HOST_TCP name=tcp_1_1_1_1_443 target=1.1.1.1:443 expect=probe_exit exit=43 result=TIMEOUT ms=5168 detail=[TCP_RESULT=TIMEOUT host=1.1.1.1 port=443 ms=5168 msg=connect_timeout]
G3B1_HOST_TCP name=tcp_8_8_8_8_53 target=8.8.8.8:53 expect=probe_exit exit=0 result=OK ms=342 detail=[TCP_RESULT=OK host=8.8.8.8 port=53 ms=342]
G3B1_HOST_TCP name=tcp_223_5_5_5_53 target=223.5.5.5:53 expect=probe_exit exit=0 result=OK ms=221 detail=[TCP_RESULT=OK host=223.5.5.5 port=53 ms=221]
G3B1_HOST_HTTP name=curl_https_example_com url=https://example.com/ expect=curl exit=0 detail=[http_code=200 remote_ip=2606:4700:10::ac42:93f3]
G3B1_HOST_HTTP name=curl_http_example_com url=http://example.com/ expect=curl exit=0 detail=[http_code=200 remote_ip=2606:4700:10::ac42:93f3]
G3B1_HOST_BASELINE ok=True
G3B1_GRANT exit=0 output=[srt-win: acl grant (persistent) â€?1 root(s): 1 DACL write(s), 0 path(s) unchanged, 0 written without a walk of the tree srt-win: acl grant â€?2 path(s) (1 fresh, 0 already held); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)]
G3B1_SANDBOX_WHOAMI exit=0 output=[cys\srt-sandbox]
G3B1_LOOPBACK_SERVER pid=1 port=60880
G3B1_LOOPBACK_CONTROL url=http://127.0.0.1:60880/health expect=exit0+body exit=0 ok=True output=[G3B1_LOOPBACK_OK]
G3B1_LOOPBACK_SERVER output=[LOOPBACK_SERVED=1]
G3B1_SANDBOX_TCP name=tcp_1_1_1_1_443 target=1.1.1.1:443 expect=denied exit=42 result=ERROR ms=454 output=[TCP_RESULT=ERROR host=1.1.1.1 port=443 ms=454 socket=AccessDenied:10013 msg=以一种访问权限不允许的方式做了一个访问套接字的尝试。 1.1.1.1:443]
G3B1_SANDBOX_TCP name=tcp_8_8_8_8_53 target=8.8.8.8:53 expect=denied exit=42 result=ERROR ms=513 output=[TCP_RESULT=ERROR host=8.8.8.8 port=53 ms=513 socket=AccessDenied:10013 msg=以一种访问权限不允许的方式做了一个访问套接字的尝试。 8.8.8.8:53]
G3B1_SANDBOX_TCP name=tcp_223_5_5_5_53 target=223.5.5.5:53 expect=denied exit=42 result=ERROR ms=490 output=[TCP_RESULT=ERROR host=223.5.5.5 port=53 ms=490 socket=AccessDenied:10013 msg=以一种访问权限不允许的方式做了一个访问套接字的尝试。 223.5.5.5:53]
G3B1_SANDBOX_HTTP name=curl_https_example_com url=https://example.com/ expect=denied exit=7 detail=[curl: (7) Failed to connect to example.com:443 after 35 ms: Could not connect to server http_code=000 remote_ip=]
G3B1_SANDBOX_HTTP name=curl_http_example_com url=http://example.com/ expect=denied exit=7 detail=[curl: (7) Failed to connect to example.com:80 after 15 ms: Could not connect to server http_code=000 remote_ip=]
G3B1_SUMMARY host_baseline=True loopback_control=True sandbox_external_success=0 sandbox_external_failed=5 sandbox_external_errors=0 expected_external=5
CLEANUP_REVOKE exit=0 output=[srt-win: acl revoke â€?1 path(s); recovery revoked 0 orphan grant(s) [{"path":"\\\\?\\D:\\code\\go\\pieqi-v5-g3b1-probe\\.tmp-g3b1","status":"revoked"}]]
CLEANUP_RESTORE exit=0 output=[srt-win: acl restore (deny-ace) â€?0 ACE(s); recovery revoked 0 orphan ACE(s) []]
CLEANUP_FORGET work exit=0 output=[srt-win: acl forget â€?1 root(s) [{"path":"\\\\?\\D:\\code\\go\\pieqi-v5-g3b1-probe\\.tmp-g3b1\\work","status":"removed"}]]
CLEANUP_FORGET home exit=0 output=[srt-win: acl forget â€?1 root(s) [{"path":"\\\\?\\D:\\code\\go\\pieqi-v5-g3b1-probe\\.tmp-g3b1\\home","status":"absent"}]]
CLEANUP_STATUS persistent=none profile=none roots=[]
CLEANUP_ROOT_REMOVED=True
G3B1_OK
PROBE_EXIT=0
```

说明：`â€?` 为 Windows PowerShell 5.1 默认控制台编码读取 srt-win UTF-8 输出（原字符为破折号）产生的显示乱码，不影响探针判定；脚本文件本身为纯 ASCII。

## 4. 结果判读

| 项 | 结果 | 说明 |
|---|---|---|
| Host control | `host_baseline=True` | `8.8.8.8:53`、`223.5.5.5:53` raw TCP 成功；`https://example.com/`、`http://example.com/` 均 curl exit 0 / HTTP 200。`1.1.1.1:443` 宿主侧 5s 超时（目标可达性差异），不影响本机存在外网基线。 |
| 沙箱身份 | `cys\srt-sandbox` | `G3B1_SANDBOX_WHOAMI exit=0 output=[cys\srt-sandbox]`。 |
| 沙箱 raw TCP | 3/3 失败 | `1.1.1.1:443`、`8.8.8.8:53`、`223.5.5.5:53` 均 exit 42，`socket=AccessDenied:10013`（Windows 套接字访问被拒绝），与 M2-0 历史观察一致。 |
| 沙箱 HTTP(S) | 2/2 失败 | `https://example.com/`、`http://example.com/` 均 curl exit 7（`Could not connect to server`，`http_code=000`）。 |
| Loopback 正向对照 | 成功 | 宿主临时 `127.0.0.1:60880` 服务被沙箱 curl 访问，exit 0、body `G3B1_LOOPBACK_OK`、服务端 `LOOPBACK_SERVED=1`；证明沙箱内网络栈/curl/`--allow-loopback` 正常，外连失败不是工具坏了。 |
| 判定 | `G3B1_OK` | host baseline 成立 + loopback 对照成立 + 沙箱所有外连试探均失败（`sandbox_external_success=0`），无 harness 错误。 |
| 清理 | 通过 | `revoke`/`restore`/`forget work`/`forget home` 均 exit 0；`persistent_grants.state=none`、`profile_grant.state=none`、`roots=[]`；临时根已删除。 |

清理后外部复查（独立命令）：

```text
AFTER_STATUS persistent=none profile=none roots=
AFTER_ROOT_EXISTS=False
```

## 5. 结论与边界

- **G3-B1 结论**：`G3B1_OK`，沙箱内默认外连被拒绝（raw TCP `AccessDenied:10013`；HTTP(S) 连接失败），宿主 control 与 loopback 正向对照成立。可作为 G3-B1 正式真机外连拒绝行为门验收证据。
- **不伪造 OS 证据 / 不提供 5157**：本探针只验证**行为**（外连拒绝）；`srt-win` 未提供结构化网络拒绝事件（M2-0 `g3b_structured_event: false` 保持不变）；不宣称 `windows_wfp_audit`/`network_proxy`/`windows_audit` 权威事件，不宣称 WFP 5157 已采集或可归属 `TaskID`/`Attempt`。
- **拒绝形态不是单一形态**：SRT/WFP 拒绝可能表现为 `AccessDenied:10013`、连接失败、超时或 DNS 失败（本机 raw TCP 为 `AccessDenied:10013`，curl 为 exit 7）；这些仅作 `tool_best_effort` 归类（G3-B2 口径），永不升级伪装为权威 OS 事件。
- **外部网络环境依赖**：脚本必须先做 host control（同一目标）；若宿主无外网基线，结果只能是 `G3B1_INCONCLUSIVE`（`inconclusive_no_host_baseline`，exit 2），不得硬判 PASS 假证据；若沙箱任一外连目标成功则 `G3B1_FAIL`（exit 非 0）；若沙箱 loopback 正向对照失败或探针 harness 错误，也记 `G3B1_INCONCLUSIVE`（exit 2），不把工具故障当拒绝。
- **与 G3-B3 无关**：G3-B3 WFP 5157 仍仅 opt-in、默认不采集，未被本探针改变或关闭。
- **覆盖边界**：本探针仅在本 worktree 临时目录 `work`/`home` 与 `cys\srt-sandbox` 沙箱身份下验证少量外连目标；不覆盖运行中 pieqi/3000、生产 `main` 装配、`sandbox.enabled=true` 启用、真实 MCP、生产 doctor 的 `network.outbound_denied` 适配器（仍需后续接线，不伪造）。
- **残留**：`srt-win` 依赖的 WFP 规则版本/安装状态变化后需复跑本脚本；目标可达性随网络环境变化（本机 `1.1.1.1:443` 宿主超时），报告需同时给出 host control 与 loopback 对照。
