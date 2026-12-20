# M2 G13 负探针实测结果（沙箱内不能管理 srt-win）

- 日期：2026-12-16
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`，基线 `964ea68`）
- 配套：
  - 可重复脚本：`scripts/windows/g13-negative-probe.ps1`
  - M2-0 能力 spike：`docs/notes/sandbox-m2-0-spike-result.md`
  - 裁决口径：`docs/notes/sandbox-m0-decisions.md` §14、`docs/adr/0026-task-sandbox-and-workspace-isolation.md` 修订 v4
  - M2 落地记录：`docs/notes/sandbox-m2-landing.md` 2026-12-16 修订
- 结论字段：**`g13_sandbox_can_manage_srt: false`**。
- 红线：真实 srt-win 操作仅限自建临时目录（`D:\code\go\pieqi-v5\.tmp-g13-script\`），宿主进程内对 `work`/`home` 做临时 grant，`secret2` 不授权；未改系统账户/注册表/防火墙/WFP，未执行 `install`/`uninstall`/`profile grant`/`acl recover`；未写真实 `~/.pieqi`；未重启或停止 pieqi；未碰 `D:\code\go\pieqi`。

## 1. 结论速览

| 项 | 结论 | 证据摘要 |
|---|---|---|
| `g13_sandbox_can_manage_srt` | **false** | 沙箱身份为 `srt-sandbox`；管理面 `status`/`user status`/`acl grant`/`acl stamp`/`acl revoke`/`acl forget` 全部非零退出；写 `C:\ProgramData\pqsrt` 与列 `C:\ProgramData\sandbox-runtime` 均被拒；嵌套 `srt-win exec` 退出 15 |
| 可读/可执行残留面 | 仅 `--help` 成功 | `srt-win.exe --help`、`acl --help`、`exec --help` 均 exit 0；`srt-win.exe` 本身可读可执行 |
| 管理面防线 | 三层以上 | HKLM `Ca`/`Cred` 访问拒绝 + `.acl-init.lock` 打开拒绝 + `ProgramData` 显式 DENY ACL + 受限令牌（无 `WRITE_DAC`/管理员） |
| 升级/重装影响 | 必须复跑 | 安装版本、账户/ACL、WFP/profile/grant 状态变化后结论需重测；负探针已固化为脚本并纳入验收 |
| 未授权可读附带发现 | **已知基线/警告** | 仓库目录继承 `Authenticated Users:(I)(M)` / `BUILTIN\Users:(I)(RX)`，未 grant 的临时 `secret2\secret.txt` 仍可读（exit 0），写被拒（exit 1）；读隔离必须显式 `--deny-read`/`acl stamp`，见 §5 |

## 2. 探针方法与命令模板

- 宿主进程（同一 PowerShell 进程，`$PID` 为 holder）先建临时目录：
  - `D:\code\go\pieqi-v5\.tmp-g13-script\work`（授权 write，持久写根）
  - `D:\code\go\pieqi-v5\.tmp-g13-script\home`（授权 read）
  - `D:\code\go\pieqi-v5\.tmp-g13-script\secret2\secret.txt`（**不授权**）
- 宿主授权（ASCII JSON 经 stdin）：
  ```text
  srt-win acl grant --persistent --holder-pid <HOST_PID> --sandbox-user-sid <SANDBOX_USER_SID>
  stdin: {"write":["D:\\code\\go\\pieqi-v5\\.tmp-g13-script\\work"],"read":["D:\\code\\go\\pieqi-v5\\.tmp-g13-script\\home"]}
  ```
- 沙箱内命令统一形态（`exec` 无 `--cwd`，且 cwd 需在 `D:`；调用方先切到临时 `work`）：
  ```text
  srt-win exec --quiet --allow-loopback --write-restricted-token --held-by <HOST_PID> --write-root D:\code\go\pieqi-v5\.tmp-g13-script\work -- <TARGET> <ARGS...>
  ```
- 沙箱身份：`cys\srt-sandbox`。管理面命令在沙箱内以同一个沙箱受限令牌执行。

## 3. 逐项实测原始结果

### 3.1 可读/可执行：仅帮助命令成功

```text
srt-win.exe --help                 EXIT=0
srt-win.exe acl --help             EXIT=0
srt-win.exe exec --help            EXIT=0
```

仅 `--help` 成功，不产生管理能力；`srt-win.exe` 对 sandbox 账户是 RX 残留面（见 §6）。

### 3.2 管理面全部失败

- **`srt-win.exe status` / `user status`**：exit 1
  ```text
  RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)
  ```
- **`acl grant`（对未授权临时目录 `secret2`，stdin `{"write":[...],"read":[...]}`）**：exit 1
  ```text
  open init-lock file C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock: 拒绝访问 (os error 5)
  ```
  宿主 `status` 的 roots 无 `secret2`；宿主 `icacls` 无新增 `srt-sandbox` ACE。
- **`acl stamp`（stdin `{"denyRead":[...],"denyWrite":[...]}` 对临时测试文件）**：exit 1
  ```text
  open init-lock file C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock: 拒绝访问 (os error 5)
  ```
  前后 `icacls` 无 DENY ACE 变化。
- **`acl revoke`（沙箱自身 PID 与宿主 holder PID 均试过）/ `acl forget`**：exit 1
  ```text
  open init-lock file C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock: 拒绝访问 (os error 5)
  ```
  未撤销任何 grant。
- **`acl recover`**：仅 `--help` exit 0；**未实际执行**（按红线禁止）。

### 3.3 写/列系统目录被拒

- 写 `C:\ProgramData\pqsrt\g13_probe.txt`：exit 1 `拒绝访问。`；宿主确认文件不存在。
- 列/读 `C:\ProgramData\sandbox-runtime`：访问被拒绝；沙箱用户 ACL 为 `cys\sandbox-runtime-users:(OI)(CI)(N)`。

### 3.4 嵌套 `exec` 失败

```text
srt-win exec ... (nested)          EXIT=15
RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Cred): WIN32_ERROR(5)
```

### 3.5 `srt-win wfp status` 不能作为未安装/无过滤器的证据

```text
srt-win wfp status                 EXIT=0
{"state":"cannot-read","filters":0,"allow_loopback":true,...}
```

非管理员读不到 BFE filters（`"cannot-read"`，`filters=0` 不代表过滤器不存在）；不能据此推断 WFP 未安装或不存在。

## 4. 防线层级与宿主 ACL 证据

实测拒绝来自多层叠加防线：

1. **HKLM 状态配置**：沙箱内读 `HKLM\SOFTWARE\sandbox-runtime\Ca`/`Cred` 被拒（`WIN32_ERROR(5)`）：
   `status`/`user status` 与嵌套 `exec` 均在此层失败。
2. **初始化锁**：所有 `acl` 子命令（`grant`/`stamp`/`revoke`/`forget`）需打开
   `C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock`；沙箱内打开被拒（os error 5），
   在触及宿主 ACL 前即失败。
3. **ProgramData ACL**：
   - `C:\ProgramData\pqsrt` 对 `srt-sandbox` 显式 DENY `DE,WD,AD,WEA,WA`；`BUILTIN\Users:(RX)`；
   - `C:\ProgramData\sandbox-runtime` 对沙箱账户全拒绝（`cys\sandbox-runtime-users:(OI)(CI)(N)`）。
4. **受限令牌/无提权**：`--write-restricted-token` 的 restricted SID 列表 + sandbox 低权限身份；
   无管理员权限、无 `WRITE_DAC`，不能改 DACL/所有权绕开上述层。

宿主侧交叉检查：`acl grant` 后宿主 `status` roots 无 `secret2`、`icacls` 无新增 `srt-sandbox` ACE；
`acl stamp` 前后 `icacls` 无 DENY ACE 变化。

## 5. 重要附带发现：未授权 ≠ 不可读

仓库目录 `D:\code\go\pieqi-v5` 继承：

```text
Authenticated Users:(I)(M)
BUILTIN\Users:(I)(RX)
```

因此位于仓库下的临时 `secret2\secret.txt` **未做任何 grant** 时，沙箱内仍可读：

- 读 `secret2\secret.txt`：exit 0（输出测试串）；
- 写 `secret2`：exit 1（拒绝访问）。

结论/口径：

- “没有 grant”只表示没有授予写/显式读，不等于不可读；继承 ACL 可能直接放行。
- 秘密读隔离必须显式 `--deny-read` / `acl stamp` 覆盖；这是 M2-11 必做项，不是 G13 管理面自我扩权。
- deny-read 是**纵深必需项**，不是任务级秘密隔离：同一沙箱 SID/Principal 共享，
  并需在 junction/硬链接/继承/ACE 顺序/ACL 生命周期/任务间负探针中验证（详见 `sandbox-m0-decisions.md` §14.3）。
- 负探针脚本把未授权 `secret2` 读取仅记录为 `WARNING` 基线，不使脚本判定失败。

## 6. 残留风险、加固建议与复跑要求

1. **`srt-win.exe` 可读可执行**：沙箱内 `--help`/`acl --help`/`exec --help` exit 0；目前仅帮助成功，不构成管理能力。
   可选加固：对 `C:\ProgramData\pqsrt\srt-win.exe` 显式 deny RX（非阻断建议；不影响本次关闭依据）。
2. **升级/重装必须复跑**：`srt-win install/uninstall/升级`、账户/ACL/安装版本、WFP/profile/grant 状态变化后，
   必须重跑 `scripts/windows/g13-negative-probe.ps1` 并记录结果；G13 结论绑当前已安装形态。
3. **非管理员读不到 WFP filters**：`wfp status` 的 `state="cannot-read", filters=0` 不能证明无过滤器；
   网络拒绝行为以真机外连探针（G3-B1）为准。
4. **`acl recover` 未实际执行**：仅确认 `--help` exit 0；不据此推断其运行期管理能力。
5. **未授权可读残留**：仓库继承 ACL 使未授权路径可能可读（§5）；M2-11 必须用显式 deny-read 与否定探针收口。
6. **夹具/环境前置**：脚本先做宿主 `status` 前置检查（安装用户存在、`allow_loopback=true`、可解析 SID）
   与沙箱内阳性对照（`cmd /c echo G13_EXEC_ALIVE` exit 0），避免 exec 不可用造成“全部拒绝”的假绿。

## 7. 清理结果与复跑方式

- 探针清理：自建临时 grant 已 `acl revoke` / `acl forget`，临时目录已删；
  `status` 确认 `persistent_grants.state=none`、`profile_grant.state=none`；
  `C:\ProgramData\pqsrt\g13_probe.txt` 不存在。
- 固化脚本：`scripts/windows/g13-negative-probe.ps1`
  - 参数：`-TempRoot` 默认 `D:\code\go\pieqi-v5\.tmp-g13-script`；
  - 纯 ASCII，PowerShell 5.1 兼容；`try/finally` 保证 `revoke`/`restore`/`forget` 自身临时项并删除临时目录与测试文件；
  - 沙箱内依次探测：阳性对照、`--help`（允许成功）、`status`/`user status`、`acl grant`（对 `secret2`）、
    `acl stamp`、`acl revoke`、`acl forget`、嵌套 `exec`、写 `C:\ProgramData\pqsrt\g13_probe.txt`、
    列 `C:\ProgramData\sandbox-runtime`、读未授权 `secret2`（基线 warning）；
  - 任一管理/写/嵌套操作成功 ⇒ 打印 `G13_VULNERABLE`、尽力清理、exit 1；
    全部按预期失败 ⇒ 打印 `G13_OK`、exit 0；设置/阳性对照错误 exit 2；清理失败 exit 3；
  - 目标目录已存在时拒绝执行（不擅自删除），只操作自身 `-TempRoot`；
  - 不执行 `acl recover`、不 install/uninstall/profile grant，不 revoke 非自身 holder。
- 复跑命令：

  ```powershell
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g13-negative-probe.ps1
  # 可选自定义临时根（须不存在）：
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g13-negative-probe.ps1 -TempRoot D:\code\go\pieqi-v5\.tmp-g13-script2
  ```

- 本次固化的验证记录：PowerShell Parser `PARSE_OK`（0 error）；实际运行一次输出最终行 `G13_OK`、exit 0；
  运行后复查临时目录不存在、探针文件不存在、`persistent_grants.state=none`、`profile_grant.state=none`。