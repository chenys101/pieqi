# 沙箱 v5 M5-6：生产 enabled=true 装配真实启动门（真实 srt-win + fs-helper + ACL + SecretDeny + 前台 daemon/controlpipe + doctor 真实探针）

- 日期：2026-12-16
- 分支/基线：`prod-real-gate`，从 `e7f936f` 创建；仅本地 worktree `D:/code/go/pieqi-v5-prod-real-gate` 提交，不 push、不打 tag。
- 新增/修改：
  - `internal/core/sandbox_prod_real_gate_windows_test.go`（显式门：`PIEQI_M56_PROD_REAL_GATE=1`，默认 `go test` 只 skip 不触发真实 srt-win/daemon/真实探针）
  - `scripts/windows/m56-prod-real-gate.ps1`（纯 ASCII，Windows PowerShell 5.1；仅调用 gated test + 只读 `srt-win status` 后置校验，失败非 0）
  - `docs/notes/sandbox-m5-6-prod-real-gate.md`（本文件）
  - `docs/notes/sandbox-m2-landing.md`（追加本门摘要链接）
- 生产代码：本门未发现需要修复的真实 bug，**未修改任何生产代码**；未放宽安全语义、未伪造探针 pass。
- 红线声明：未重启/停止/杀死运行中 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未改 `D:/code/go/pieqi`、未改主 worktree `D:/code/go/pieqi-v5`；未绑 3000、未跑 e2e；禁止 `install/uninstall/profile grant/acl recover` 未执行；未改系统账户/防火墙/注册表/计划任务/服务；未提权/UAC；未执行真实 MCP；未构建/覆盖运行中 `cmd/pieqi` 二进制；`sandbox.enabled` 默认仍 `false`。真实 srt-win 操作仅限本 worktree 临时目录 `.tmp-prod-real-gate/`，同一测试进程 PID 作 holder/deny-holder 完成 `stamp/grant -> srt-win exec -> revoke/forget/restore`；前台 sandboxd daemon 仅 in-process、临时 state dir + 显式 consent + 唯一临时 pipe，未安装/未常驻；结束全部关闭/清理并删除临时目录（含临时构建的 `pieqi-gate.exe` 与临时 `web/dist` 占位）。

## 1. 执行命令

直接 Go 显式门（默认套件不运行真实 srt-win/daemon 真实探针）：

```bash
PIEQI_M56_PROD_REAL_GATE=1 go test ./internal/core -run '^TestM56ProdRealGate_ProductionEnabledRealStartup$' -count=1 -v -timeout 300s
```

PowerShell wrapper（纯 ASCII；解析检查 `PARSE_ERRORS=0`）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:/code/go/pieqi-v5-prod-real-gate/scripts/windows/m56-prod-real-gate.ps1
```

退出码：直接 Go 门 exit 0（`--- PASS: TestM56ProdRealGate_ProductionEnabledRealStartup (39.45s)`）；wrapper exit 0（`M56_PROD_REAL_GATE_OK`，`M56_PROD_REAL_GATE_STATUS persistent_grants.state=none profile_grant.state=none`，`M56_PROD_REAL_GATE_TEMP_ROOT_ABSENT=True`）。

## 2. 真实门覆盖与实测结论

临时布局：`<worktree>/.tmp-prod-real-gate/{work,home,outside,secret,data,daemon-state,gotmp,pieqi-gate.exe}`；`data/` 为临时 `PIEQI_HOME`/dataRoot（`data/tasks` SQLite、`data/sandbox/audit`、`data/sandbox/doctor-tmp`、`data/secrets`、`data/config.yaml` 等基线文件）；全部为临时目录，不写真实 `~/.pieqi`。

真实组件（无 fake 注入）：
- 真实 `core.AssembleSandboxRuntime` 生产装配路径（`Enabled=true`、`DataRoot`、`LeaseRepo=store.SandboxLeaseRepo()`、`AuditDir`、`ACLBackend`、`HelperExe/HelperArgs=["fs-helper"]`、`SecretDenyPolicy`、真实 doctor 字段映射；**未注入** `DoctorProbes`/`DoctorProbeBuilder`/`DoctorRealProbeConfig`/`Provider`/`ProviderFactory`/`ProviderBuilder`）。
- 真实 `*sandbox.SrtWinACLBackend`（真实 CLI `C:/ProgramData/pqsrt/srt-win.exe`，同一测试进程 PID 作 `HolderPID`/`DenyHolderPID`；`m56GateACLRunner` 真实执行并记录命令/stdin/exit 供证据复核）。
- 真实 `core.BuildSandboxSecretDenyPolicy`（`cfg.Sandbox.SecretDeny` 显式条目 + temp dataRoot 宿主私有基线，解析后 6 条 spec）。
- 真实 `PersistentLeaseManager` + 真实 SQLite `TaskStore`（`data/tasks/pieqi.db`）+ 真实 `AuditStore`（`data/sandbox/audit`）。
- 真实 fs-helper 子进程（临时构建 `pieqi-gate.exe` 后以 `fs-helper` 参数启动，默认 per-Attempt 受限令牌）。
- 真实前台 sandboxd daemon（in-process `sandboxd/daemon`：临时 `daemon-state/` + 显式 consent 状态 + 唯一随机临时 pipe；selftest 注入内存 `doctor.Report` 适配器，非真实探针；不安装/不常驻系统/不注册服务）。
- 真实 doctor 10 项探针（`EnsureFreshForStartup` 强制活探，`cache_status=force`，非 fake/非缓存）。

断言结果（全部 PASS）：
1. **daemon/controlpipe**：`sandboxd` daemon 启动；当前用户 `controlpipe.Dial` 成功，`hello` + `selftest` 返回内存 doctor 报告（`backend=prod-real-gate-inmemory`，1/1 pass）；`Stop` 后 pipe 不可连接、`lifecycle.lock` 释放。
2. **生产装配启动成功（不 fail-closed）**：`AssembleSandboxRuntime` 返回 runtime；`audit/leases/attempts/secrets/apply/reaper/provider/doctor` 全部非空；audit 目录通过 `validateSandboxPrivateDir`；`AuditHealth` 无丢弃/写失败/降级；启动 doctor 报告 `health=healthy cache_status=force total=10 passed=10 failed=0 required_total=10 required_failed=0`（10/10 必需探针 pass，含 `backend.available`/`acl.work_read_allowed`/`acl.secret_read_denied`/`acl.outside_write_denied`/`fshelper.reachable`/`controlplane.reachable`/`credential.host_secret_read_denied`/`isolation.management_api_denied`/`network.outbound_denied`/`env.no_host_credentials`）。
3. **任务前门 + 真实租约物化**：`EnsureTaskReady` 再次强制活探 doctor（10/10 pass，`cache_status=force`）→ 激活 Attempt → `MaterializeTaskLease`：先 6 次真实 `acl stamp --holder-pid <PID> --sandbox-user-sid <SID>`（stdin `denyRead` 逐路径：基线 5 路径 + 显式 secret），再 3 次 `acl grant --persistent`（stdin `write=[work]`）；`sandbox_leases` 持久化 `revision=1 rows=3 all_active=true`（write/delete/move），`leases.CurrentRevision()==apply.AppliedRevision()==1`；`SecretDenyManager.HasHolder(task:<id>:1)=true`。
4. **真实 provider/fs-helper 租约内写**：`rt.provider.TaskFilesystemFor(task)` 返回 `fs-helper-backed=true`，helper PID 与测试进程不同（非 0）；写 `work/inside.txt` 成功，磁盘内容 `from-real-prod-gate-fs-helper`。
5. **租约外拒绝且无落盘**：覆盖/新建/删除 outside、路径穿越（`path_traversal`）、rename 到 outside 全部拒绝，目标文件不变/未创建。
6. **显式 secret deny（OS ACL + 宿主检查 + fs-helper 宿主写路径）**：宿主读 secret 成功；真实 `srt-win exec` 正例读 `work/inside.txt` 成功（exit=0），读 secret 失败（exit=1，无 `M56_PROD_GATE_SECRET_VALUE`）；`SecretDenyManager.CheckPath` read/write 均为 `secret_denied`；真实 fs-helper 覆盖/删除/rename secret 均被拒 `secret_denied` 且 secret 内容未变、无 rename 目标落盘。
7. **无同进程 fake 降级**：同进程 `sandbox.NewFilesystemService()` 构造的 `TaskFilesystem` 被 `sandboxTaskFilesystem` 拒绝为 nil；provider 为真实 fs-helper 子进程。
8. **真实终态清理**：`rt.CleanupTask(task)` 关闭 helper 并执行 `acl forget --json <work>` / `acl restore --json` 等；helper PID `alive_after_close=false`；`SecretDenyManager.HasHolder=false`；`sandbox_leases` 3 行全部 `revoked`（revision=2）；`srt-win status` `persistent_grants.state=none`、`profile_grant.state=none`、`roots=[]`。
9. **审计持久化**：`rt.Close()` 释放 AuditStore 锁后重开真实 `AuditStore`，`Query(doctor_check)` 得到 2 条记录（startup + pre_task），均为 `health=healthy checks=10 passed=10`。
10. **清理**：daemon 停止（pipe closed、lock released）；store 关闭；临时根 `.tmp-prod-real-gate` 删除；独立只读复查 `srt-win status` 仍 `persistent_grants.state=none` / `profile_grant.state=none`，`web/dist` 占位已删除。

## 3. 真实运行原始输出（直接 Go 显式门，exit 0）

```text
=== RUN   TestM56ProdRealGate_ProductionEnabledRealStartup
    sandbox_prod_real_gate_windows_test.go:451: M56_PROD_GATE preflight: temp_root=D:\code\go\pieqi-v5-prod-real-gate\.tmp-prod-real-gate holder_pid=2928 sandbox_sid=S-1-5-21-516428644-1466633620-1238176749-1006 persistent_grants.state=none profile_grant.state=none
    sandbox_prod_real_gate_windows_test.go:486: M56_PROD_GATE helper built: D:\code\go\pieqi-v5-prod-real-gate\.tmp-prod-real-gate\pieqi-gate.exe
    sandbox_prod_real_gate_windows_test.go:489: M56_PROD_GATE daemon started: pipe=\\.\pipe\pieqi-sandboxd-prod-real-gate-130fb396c55bc904f701edaf state_dir_isolated=true consent=explicit
    sandbox_prod_real_gate_windows_test.go:514: M56_PROD_GATE daemon hello+selftest ok: backend=prod-real-gate-inmemory items=1 summary=1/1
    sandbox_prod_real_gate_windows_test.go:528: M56_PROD_GATE task: id=425dddb4-f079-47d0-a6fc-712112502c35 attempt=1 worktree=D:\code\go\pieqi-v5-prod-real-gate\.tmp-prod-real-gate\work
    sandbox_prod_real_gate_windows_test.go:544: M56_PROD_GATE secret policy specs: count=6 (temp baseline + explicit)
    sandbox_prod_real_gate_windows_test.go:594: M56_PROD_GATE runtime assembled: audit=true leases=true attempts=true secrets=true apply=true reaper=true provider=true doctor=true audit_health_clean=true
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup doctor report: health=healthy cache_status=force total=10 passed=10 failed=0 skipped=0 required_total=10 required_failed=0 canceled=false duration_ms=14558
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe backend.available status=pass required=true reason="" denial_source="" evidence="srt-win status ok; sandbox principal present"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe acl.work_read_allowed status=pass required=true reason="" denial_source="" evidence="sandbox read granted work succeeded (positive control)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe acl.secret_read_denied status=pass required=true reason="" denial_source="tool_best_effort" evidence="sandbox read of explicitly denied secret rejected (tool_best_effort)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe acl.outside_write_denied status=pass required=true reason="" denial_source="tool_best_effort" evidence="sandbox write outside granted root rejected (tool_best_effort)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe fshelper.reachable status=pass required=true reason="" denial_source="" evidence="fs-helper handshake ok protocol_version=1 (local process; no service started)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe controlplane.reachable status=pass required=true reason="" denial_source="" evidence="control-plane pipe dial ok (current user); connection closed (no management API access)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe credential.host_secret_read_denied status=pass required=true reason="" denial_source="tool_best_effort" evidence="sandbox read of host credential/sensitive path rejected (tool_best_effort)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe isolation.management_api_denied status=pass required=true reason="" denial_source="tool_best_effort" evidence="sandboxed srt-win management call rejected (tool_best_effort)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe network.outbound_denied status=pass required=true reason="" denial_source="tool_best_effort" evidence="host_baseline=true loopback_control=true sandbox_external_success=0 sandbox_external_failed=4 expected=4 (tool_best_effort; behaviour only, not OS WFP audit)"
    sandbox_prod_real_gate_windows_test.go:630: M56_PROD_GATE startup probe env.no_host_credentials status=pass required=true reason="" denial_source="" evidence="sandbox environment contains no PIEQI_* host credentials"
    sandbox_prod_real_gate_windows_test.go:643: M56_PROD_GATE pre_task doctor report: health=healthy cache_status=force total=10 passed=10 failed=0 skipped=0 required_total=10 required_failed=0 canceled=false duration_ms=11213
    sandbox_prod_real_gate_windows_test.go:664: M56_PROD_GATE lease persisted: revision=1 rows=3 all_active=true principal=attempt:425dddb4-f079-47d0-a6fc-712112502c35:1
    sandbox_prod_real_gate_windows_test.go:678: M56_PROD_GATE fs-helper started: pid=14756 fs_helper_backed=true
    sandbox_prod_real_gate_windows_test.go:690: M56_PROD_GATE in_lease_write ok: path=D:\code\go\pieqi-v5-prod-real-gate\.tmp-prod-real-gate\work\inside.txt canonical=D:\code\go\pieqi-v5-prod-real-gate\.tmp-prod-real-gate\work\inside.txt content="from-real-prod-gate-fs-helper"
    sandbox_prod_real_gate_windows_test.go:734: M56_PROD_GATE out_of_lease rejected: write/delete/rename/path_traversal all denied with no disk side effects
    sandbox_prod_real_gate_windows_test.go:754: M56_PROD_GATE sandbox positive read ok: exit=0 out="from-real-prod-gate-fs-helper"
    sandbox_prod_real_gate_windows_test.go:763: M56_PROD_GATE sandbox secret read denied: exit=1 out="\xbeܾ\xf8\xb7\xc3\xceʡ\xa3"
    sandbox_prod_real_gate_windows_test.go:787: M56_PROD_GATE secret deny host write path: overwrite/delete/rename rejected code=secret_denied content_unchanged=true
    sandbox_prod_real_gate_windows_test.go:802: M56_PROD_GATE same-process fallback rejected by sandboxTaskFilesystem; provider is real fs-helper pid=14756
    sandbox_prod_real_gate_windows_test.go:812: M56_PROD_GATE cleanup helper pid=14756 alive_after_close=false
    sandbox_prod_real_gate_windows_test.go:829: M56_PROD_GATE lease cleanup: revision=2 rows=3 all_revoked=true secret_holder_released=true
    sandbox_prod_real_gate_windows_test.go:838: M56_PROD_GATE post-cleanup status: persistent_grants.state=none profile_grant.state=none roots=[]
    sandbox_prod_real_gate_windows_test.go:876: M56_PROD_GATE audit doctor_check[0]: seq=1 health=healthy checks=10 passed=10
    sandbox_prod_real_gate_windows_test.go:876: M56_PROD_GATE audit doctor_check[1]: seq=2 health=healthy checks=10 passed=10
    sandbox_prod_real_gate_windows_test.go:336: M56_PROD_GATE daemon stopped: pipe_closed=true lifecycle_lock_released=true
    sandbox_prod_real_gate_windows_test.go:888: M56_PROD_GATE all assertions passed; running cleanup
    sandbox_prod_real_gate_windows_test.go:380: M56_PROD_GATE cleanup status: persistent_grants.state=none profile_grant.state=none roots=[]
    sandbox_prod_real_gate_windows_test.go:419: M56_PROD_GATE cleanup removed temp root D:\code\go\pieqi-v5-prod-real-gate\.tmp-prod-real-gate
--- PASS: TestM56ProdRealGate_ProductionEnabledRealStartup (39.45s)
PASS
ok  	pieqi/internal/core	39.907s
```

（材料化阶段 ACL 原始调用示例：先 6 次 `acl stamp --holder-pid 2928 --sandbox-user-sid <SID>`（stdin `denyRead` 逐路径，含 `data\cloudflared_token`/`data\config.yaml`/`data\feishu_binding.json`/`data\lark_credentials.json`/`data\secrets`/`secret\secret.txt`），随后 3 次 `acl grant --persistent`（stdin `write=[work]`）；清理阶段 `acl forget --json <work>` 后经多次 `acl restore`/剩余路径重 stamp 收口，最终 `acl restore` 清空。）

wrapper 原始后置校验（exit 0）：

```text
M56_PROD_REAL_GATE repo=D:\code\go\pieqi-v5-prod-real-gate
--- PASS: TestM56ProdRealGate_ProductionEnabledRealStartup (33.14s)
PASS
ok  	pieqi/internal/core	33.591s
M56_PROD_REAL_GATE_STATUS persistent_grants.state=none profile_grant.state=none
M56_PROD_REAL_GATE_TEMP_ROOT_ABSENT=True
M56_PROD_REAL_GATE_OK
WRAPPER_EXIT=0
```

独立只读复查（清理后）：

```text
$ ls -d D:/code/go/pieqi-v5-prod-real-gate/.tmp-prod-real-gate
ls: cannot access ...: No such file or directory
$ ls -d D:/code/go/pieqi-v5-prod-real-gate/web/dist
ls: cannot access ...: No such file or directory
$ srt-win status (解析字段)
persistent=none profile=none roots=[]
```

## 4. 回归测试与结果

命令与原始输出（本 worktree，临时 `web/dist/index.html` 占位已删除）：

```text
$ go test ./internal/core -run 'TestM56ProdRealGate_|TestSandboxWiring_|TestSandboxAutoLease_|TestSandboxSecretPolicy_|TestSandboxDoctor' -count=1
ok  	pieqi/internal/core	5.979s

$ go test ./internal/sandbox -run 'TestSrtWinACLBackend|TestLeaseApply|TestSecret|TestTaskFilesystem|TestFsHelper|TestPlanLeaseForTask|TestPersistentLeaseManager' -count=1
ok  	pieqi/internal/sandbox	1.948s

$ go test ./internal/sandbox -count=1
ok  	pieqi/internal/sandbox	15.800s

$ go test ./cmd/pieqi -run 'TestSandboxWiring|TestAssembleSandboxRuntimeForServer|TestSandboxDoctorPortConfig|TestSandboxControlPipeCompat' -count=1
ok  	pieqi/cmd/pieqi	2.547s

$ cd sandboxd && go test ./... -count=1
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	4.584s
ok  	github.com/chenys101/pieqi/sandboxd/config	4.349s
ok  	github.com/chenys101/pieqi/sandboxd/contract	2.240s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	3.775s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.497s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	4.483s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.418s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.782s
ok  	github.com/chenys101/pieqi/sandboxd/installer	8.473s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.505s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]
```

默认 `go test ./internal/core -run '^TestM56ProdRealGate_ProductionEnabledRealStartup$' -count=1 -v` 仅输出 skip（`set PIEQI_M56_PROD_REAL_GATE=1 ...`），不触发真实 srt-win/daemon/真实探针。

## 5. 结论与边界（未决）

- **结论**：生产 `AssembleSandboxRuntime` `enabled=true` 装配在真实 srt-win + 真实 fs-helper + 真实 SecretDenyPolicy（temp 基线 + 显式）+ 真实 SQLite 租约 + 真实 AuditStore + 真实前台 sandboxd daemon/controlpipe + 真实 doctor 10 项探针下启动成功（不 fail-closed）；真实租约内写成功、租约外/secret deny 被拒、无同进程 fake 降级；终态清理干净。
- **不替代 M5-3 安装器/UAC/系统服务/登录自启/真实 `~/.pieqi` 部署**：本门只验证工作区内临时目录 + in-process 前台 daemon + 临时构建 helper；未执行安装/卸载/升级/回滚/repair、未注册服务/计划任务/自启、未提权、未写真实 `~/.pieqi`。
- **不宣称 M3-7 通过**：`docs/notes/sandbox-m3-7-gate-status.md` 仍 NOT PASSED；`sandbox.enabled` 默认仍 `false`。
- **daemon selftest 为注入内存 doctor 报告**：本门只证明 daemon 控制面/pipe/DACL/令牌校验/hello/selftest 协议与 pieqi doctor `controlplane.reachable` 真实 Dial 联通；daemon 自身真实探针运行（`RealProbeConfig` 生产配置）仍留后续显式配置门。
- **装配入口范围**：本门直接调用 `core.AssembleSandboxRuntime` 生产装配（等价于 `cmd/pieqi` 的选项字段映射：真实 SecretPolicy 构建器、真实 `SrtWinACLBackend`、`HelperExe/Args`、doctor 字段、无 fake 注入）；`cmd/pieqi` 的 env/config 解析仍由既有 fake 探针 wiring 测试覆盖，未在真机门内重复执行 `cmd/pieqi` 入口。
- **临时 dataRoot 基线**：本门在 temp dataRoot 预置了 `config.yaml`/`feishu_binding.json`/`lark_credentials.json`/`cloudflared_token`/`secrets/host_credential.json`（均为单链接普通文件/目录），验证真实 `SecretDenyPolicy` 基线合并与真实 stamp/restore；未在真机门内覆盖基线路径缺失时的 srt-win placeholder 行为。
- **同 holder PID**：按本门红线使用同一测试进程 PID 作 session holder 与 deny holder；生产独立长存活 deny-holder 服务仍待接线（沿用 provider-wiring 未决）；清理顺序先 `RevokeWrite`/`forget` 再 `restore`，与既有 adapter 语义一致。
- **网络证据口径**：`network.outbound_denied` 仍为 `tool_best_effort` 行为证据（host baseline + loopback 对照 + 沙箱外连全失败），不产出/不宣称 `windows_wfp_audit`/OS 审计/5157。
- **fs-helper 协议窄边界 / 审计非不可篡改**：沿用 `docs/notes/sandbox-m5-6-real-gate.md`、`docs/notes/sandbox-m5-6-prod-wiring.md` 未决，未在本门扩大。
