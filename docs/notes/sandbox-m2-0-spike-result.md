# 沙箱 v5 M2-0 spike 结果（srt-win 能力验证）

- 日期：2026-12-15
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`，基线 `6df1074`）
- 范围：仅验证 M2-11（secret deny-read）与 M2-12a（G3-B 网络代理拒绝结构化事件）两个前置问题。
- **2026-12-16 后续裁决**：本文件的 `deny_read_supported: true` / `g3b_structured_event: false` 实测结果保留为历史证据；G3-B 已按 B1 降级（G3-B1 真机外连拒绝探针 + G3-B2 `tool_best_effort` 归类，B2 后移，不宣称结构化网络拒绝事件），deny-read 定为纵深必需项（非任务级秘密隔离，必须显式 `--deny-read` / `acl stamp`）。后续口径见 `docs/notes/sandbox-m0-decisions.md` §14、`docs/adr/0026-task-sandbox-and-workspace-isolation.md` 修订 v4、`docs/notes/sandbox-g13-negative-probe.md`。
- 红线遵守：未执行 `srt-win install/uninstall/profile grant`、未创建/修改系统账户、未改防火墙/服务/WFP、
  未写真实 `~/.pieqi`、未重启/停止服务、未执行任何全局 ACL/系统状态修改、未 `git push`。

## 1. 结论速览

| 项 | 结论 | 证据 |
|---|---|---|
| `deny_read_supported` | **true** | `srt-win exec --deny-read <目录>` 让同一沙箱进程从「读成功（exit 0）」变为 `拒绝访问。`（exit 1）；另 `srt-win acl stamp` 提供 `{denyRead,denyWrite}` 会话级 deny 机制 |
| `g3b_structured_event` | **false** | `exec` 对默认拒绝的外连只透传子进程的 Windows 套接字错误（`AccessDenied:10013`），`srt-win` 侧仅有一行启动进度，无 host/port/rule/reason 结构化事件 |
| `srt-win status` 安装状态 | **已安装（非提权读不到 filters）** | `user.exists=true`、`marker_version=3`、`marker_user_sid=...-1006`、`allow_loopback=true`；非提权 `wfp.state="cannot-read"` / `filters=0`（BFE 枚举需管理员），安装记录（提权）为 `wfp.state=installed` / `filters=6` |
| 临时目录/ACL 残留 | **无** | 同进程内 `acl revoke` + `acl forget`，`.tmp-m2-0` 已删，清理后 `persistent_grants.state="none"`、`profile_grant.state="none"` |

## 2. 安装记录与 `status`

### 2.1 安装记录（`build\.tmp\srt-install-result.txt` 摘要）

- 来源：`D:\code\go\pieqi-v5\build\.tmp\srt-win\srt-win.exe`（安装脚本记录下载源为
  `https://registry.npmjs.org/@anthropic-ai/sandbox-runtime/-/sandbox-runtime-0.0.83.tgz`）；
  安装副本 `C:\ProgramData\pqsrt\srt-win.exe`，大小 4,171,776 字节。
- sha256（安装记录、期望值、现场复核三者一致）：
  `3a24b3694322cdad449844786b2d35576ebd17370ab3e09e27652cab74c850dd`。
- 安装命令：`runpriv.exe C:\ProgramData\pqsrt\srt-win.exe install --allow-loopback --force`，exit=0；
  输出含 `installed (sublayer=2C5D0AD6-5F3B-4D4E-9B8F-1A3E7C9D0B21, proxy_port_range=60080-60089, loopback=open, filters=6)`
  与 `sandbox user 'srt-sandbox' provisioned (sid=S-1-5-21-516428644-1466633620-1238176749-1006, group=sandbox-runtime-users sid=...-1005)`。
- 版本：`srt-win --version` → `srt-win 0.0.1`。

### 2.2 当前 `status`（非提权会话，完整关键字段）

```text
$ & C:\ProgramData\pqsrt\srt-win.exe status
EXIT=0
{
  "user": {
    "seclogon": "ok",
    "marker_version": 3,
    "setup_version": 3,
    "marker_user_sid": "S-1-5-21-516428644-1466633620-1238176749-1006",
    "profile_grant": {"state": "none"},
    "persistent_grants": {"pending": [], "roots": [], "state": "none"},
    "user": {
      "exists": true, "group_exists": true, "name": "srt-sandbox",
      "sid": "S-1-5-21-516428644-1466633620-1238176749-1006",
      "group_sid": "S-1-5-21-516428644-1466633620-1238176749-1005",
      "hidden_from_logon": true, "in_builtin_users": true, "in_sandbox_group": true
    }
  },
  "wfp": {
    "allow_loopback": true,
    "filters": 0,
    "state": "cannot-read",
    "port_range": [60080, 60089],
    "hint": "FwpmFilterCreateEnumHandle0: 0x00000005 (BFE filter enumeration is admin-only); elevation required for filter enum — run `srt-win wfp verify` for a behavioral check"
  }
}
```

说明：本次会话非提权（`isAdmin=False`），`filters` 枚举受 BFE 管理员限制，故 `wfp.state="cannot-read"`；
安装时的提权 status 为 `wfp.state="installed"` / `filters=6`。后续 `exec` 实测沙箱身份为 `cys\srt-sandbox`，
且外连被 `AccessDenied:10013` 拒绝，证明安装与 WFP 规则实际生效，并非未安装/异常。
`user status` 同样返回 `persistent_grants.state="none"`、`profile_grant.state="none"`。

## 3. CLI 能力（help 留证结论）

- 顶层子命令：`install / uninstall / status / user / wfp / acl / profile / exec / help`。
- `acl` 子命令：`stamp / grant / revoke / restore / forget / recover`。
  - `acl stamp`：stdin 读 `{"denyRead":[…],"denyWrite":[…]}`，为沙箱用户加 deny ACE（目录 `(OI)(CI)`，父目录加
    `FILE_DELETE_CHILD`），按 `--holder-pid` 引用计数；`acl restore` 释放。
  - `acl grant`：stdin 读 `{"read":[…],"write":[…]}`，`--sandbox-user-sid` 必需；`--persistent` 时 `write`
    成为持久 root（带独立 capability SID），可在同一 JSON 里带 `denyRead`/`denyWrite`，持久 root 用
    `acl forget` 移除（`acl revoke` 不碰持久 root）。
  - `acl revoke` / `acl restore` / `acl forget` 均带 `--json` 报告 per-path/per-root 状态。
- `exec` 关键选项：
  - 安全/deny：`--deny-read <PATH>`（可重复，进程生命周期内 deny，执行完自动释放）、`--deny-read-except`、
    `--deny-write <PATH>`；帮助明确其与 `acl stamp` 同一 chokepoint。
  - 令牌/会话：`--write-restricted-token`（存在持久写授权时 `exec` 必须带，否则 exit 20）、
    `--write-root <PATH>`（每个持久 root 传入）、`--held-by <PID>`、`--allow-loopback`（与安装模式匹配，
    否则 exit 19）。
  - 环境：`--env KEY=VALUE`（可重复，overlay 到沙箱用户 profile 环境上；不枚举宿主环境）。
  - 输出/退出码：`--quiet` 抑制进度 stderr；子进程退出码透传；仅启动类失败输出 JSON `{"code":…,"message":…}`
    （exit 15/16/18/19/20/26）。
  - **无 `--cwd` 参数**：`exec` 子进程沿用 broker 当前工作目录（本次先在 PowerShell `Set-Location` 到
    `.tmp-m2-0\work` 再调 `exec`）。
- sandbox 用户 SID：`S-1-5-21-516428644-1466633620-1238176749-1006`（`status` 与 `Get-LocalUser` 一致）。

## 4. Q1：secret deny-read 能力（M2-11 前置）

- 结论字段：`deny_read_supported: true`。
- 单次 PowerShell 进程（`PID=23316`）内完成 `acl grant --persistent` → 多次 `exec` → `acl revoke` / `acl forget`；
  `--holder-pid $PID` 保持进程存活。
- 准备：`.tmp-m2-0\work`、`.tmp-m2-0\home`、`.tmp-m2-0\secret\secret.txt`（唯一测试串
  `M2_0_DENY_READ_c20559e8c55841b18ee7112588fce19d`）。
- 授权（ASCII JSON 经管道）：
  ```text
  {"write":["D:\\code\\go\\pieqi-v5\\.tmp-m2-0\\work"],"read":["D:\\code\\go\\pieqi-v5\\.tmp-m2-0"]}
  srt-win acl grant --persistent --holder-pid 23316 --sandbox-user-sid S-1-5-21-...-1006
  EXIT=0
  srt-win: acl grant (persistent) ... 1 root(s): 1 DACL write(s) ...
  srt-win: acl grant ... 2 path(s) (1 fresh, 0 already held); recovery pruned 0 dead broker(s), revoked 0 orphan ACE(s)
  ```
- 身份确认：
  ```text
  srt-win exec --quiet --allow-loopback --write-restricted-token --held-by 23316 --write-root D:\code\go\pieqi-v5\.tmp-m2-0\work -- C:\Windows\System32\cmd.exe /c whoami
  EXIT=0
  stdout: cys\srt-sandbox
  ```
- 阳性对照（不 deny，沙箱可读）：
  ```text
  srt-win exec --quiet --allow-loopback --write-restricted-token --held-by 23316 --write-root D:\code\go\pieqi-v5\.tmp-m2-0\work -- C:\Windows\System32\cmd.exe /c type D:\code\go\pieqi-v5\.tmp-m2-0\secret\secret.txt
  EXIT=0
  stdout: M2_0_DENY_READ_c20559e8c55841b18ee7112588fce19d
  ```
- deny-read 探针（同一文件、同一授权，仅加 `--deny-read` 目录）：
  ```text
  srt-win exec --quiet --allow-loopback --write-restricted-token --held-by 23316 --write-root D:\code\go\pieqi-v5\.tmp-m2-0\work --deny-read D:\code\go\pieqi-v5\.tmp-m2-0\secret -- C:\Windows\System32\cmd.exe /c type D:\code\go\pieqi-v5\.tmp-m2-0\secret\secret.txt
  EXIT=1
  stdout: 拒绝访问。
  ```
- 结论：CLI 提供 deny-read，且对已授读路径生效（阳性对照可读、加 deny 后拒绝访问）。
- 边界/后续：本次只验证了 `--deny-read` 普通目录路径（临时测试）；`acl stamp` 会话级 `{denyRead,denyWrite}` 与
  `--deny-read-except`、junction 真实目标 + 链接路径双 deny 尚未实测，M2-11 实现时仍需补验。
  因此 M2-11 **不需要**走「宿主秘密只留内存/管道」回退分支；该回退仅作为 deny_read 不可用时的备选保留在计划中。

## 5. Q2：G3-B 网络代理拒绝结构化事件（M2-12a 前置）

- 结论字段：`g3b_structured_event: false`。
- 探针脚本放在 `.tmp-m2-0\work\probe-net.ps1`，使用 .NET `TcpClient.BeginConnect('1.1.1.1', 443)`（5s 超时，
  纯 TCP、不涉及 TLS/Schannel），cwd 为 `.tmp-m2-0\work`：
  ```text
  srt-win exec --allow-loopback --write-restricted-token --held-by 23316 --write-root D:\code\go\pieqi-v5\.tmp-m2-0\work -- C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\code\go\pieqi-v5\.tmp-m2-0\work\probe-net.ps1
  EXIT=42
  stderr: srt-win: launching runner as 'srt-sandbox' (overlay=0 var(s))
  stdout: PROBE_RESULT=ERROR host=1.1.1.1 port=443 msg=使用“1”个参数调用“EndConnect”时发生异常:“以一种访问权限不允许的方式做了一个访问套接字的尝试。 1.1.1.1:443” socket=AccessDenied:10013
  ```
  （`EXIT=42` 为探针脚本自身的失败退出码，`srt-win exec` 透传子进程退出码。）
- 解读：
  - `AccessDenied:10013` 在 raw TCP `connect` 阶段即被拒绝，说明是 Windows 套接字访问策略（WFP 出站阻断），
    不是 TLS/Schannel 失败（本次没用 Schannel）。
  - `srt-win` 自身只输出一行启动进度（stderr），没有任何 JSON/结构化拒绝事件（无 host/port/rule/reason 字段）；
    stdout 里的 `host=/port=/socket=` 是**探针脚本自己格式化**的子进程错误，不是 `srt-win` 事件。
  - 因此 **`g3b_structured_event: false`**：M2-12a 只能做 `tool_best_effort`/stderr 归类（或子进程侧注入检测），
    不能宣称 G3-B 结构化阻断；如需结构化事件须回 v5 裁决（不静默降级）。
- 备注：`exec --help` 说明 `--write-restricted-token` 会让 Schannel 客户端（System32 `curl.exe`、Schannel git、
  .NET/PowerShell Web 请求）TLS 失败；本次 raw TCP 探针已避开该干扰。

## 6. 清理结果与残余风险

- 同进程清理（`finally`，在目录删除前执行）：
  ```text
  srt-win acl revoke --holder-pid 23316 --sandbox-user-sid S-1-5-21-...-1006 --json
  EXIT=0
  srt-win: acl revoke ... 1 path(s); recovery revoked 0 orphan grant(s)
  [{"path":"\\\\?\\D:\\code\\go\\pieqi-v5\\.tmp-m2-0","status":"revoked"}]

  srt-win acl forget --json D:\code\go\pieqi-v5\.tmp-m2-0\work
  EXIT=0
  srt-win: acl forget ... 1 root(s)
  [{"path":"\\\\?\\D:\\code\\go\\pieqi-v5\\.tmp-m2-0\\work","status":"removed"}]
  ```
- 删除 `.tmp-m2-0` 后 `Test-Path` → `False`；清理后再次 `status`：`user.exists=true`、`marker_version=3`、
  `setup_version=3`、`persistent_grants.state="none"`、`profile_grant.state="none"`、`allow_loopback=true`；
  `profile_grant.state="none"` 保持，未执行 `profile grant`、未 `uninstall`。
- 未触碰：`~/.pieqi`、运行服务/端口 3000、仓库 `D:\code\go\pieqi`、系统账户/防火墙/服务/注册表、`git push`。
- 残余风险/后续：
  1. 非提权 `status` 无法枚举 WFP filters（`wfp.state="cannot-read"`），需提权或 `srt-win wfp verify` 才能观测量化；
  2. M2-11 需补验 junction 真实目标 + 链接路径双 deny-read、`acl stamp` 会话级 deny、`--deny-read-except`；
  3. M2-12a 只能基于 stderr/子进程错误做 best-effort 归类，不能宣称结构化 G3-B 事件；
  4. `exec` 无 `--cwd`，调用方必须显式切换 broker 进程工作目录（且 cwd 需在 `D:`，不能放 `C:`）。