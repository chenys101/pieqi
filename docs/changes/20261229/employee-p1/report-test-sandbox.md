# N22（TK-30）测试报告 · P1-S 沙箱边界验证（UC-29～UC-31）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27`（本工作区 HEAD `d4042e3`）
> 覆盖 AC（本票 covers_ac 全 9 条）：AC-29.1、AC-29.2、AC-29.3、AC-30.1、AC-30.2、AC-30.3、AC-31.1、AC-31.2、AC-31.3
> 依赖：TK-03（`94f18fc` / `f1ab142`）、TK-07（`1f5a172`）、TK-08（`dd2a8a4`）均已在功能测前合入需求分支，`git merge-base --is-ancestor <commit> HEAD` 逐项 YES。
> 规划稿口径：`docs/notes/employee-p1-requirement-plan-20261229.md` 的 UC-29（AC-29.1）、UC-30（AC-30.1）、UC-31（AC-31.1/31.2）拆分成本票 9 条逐项 AC，拆分映射见 §0。

## 0. 本票 9 条 AC 与规划稿条款映射

| 本票 AC | 对应规划稿条款与断言 |
|---|---|
| AC-29.1 | AC-29.1 池命中（taskID=leaseID）+ 四指标在现有日志出口可读出 + 隔离实例 doctor healthy |
| AC-29.2 | AC-29.1 中段：同项目根连续两任务不报 `cross_attempt_root`、共享根 ACE 完好 |
| AC-29.3 | AC-29.1 末段：终态 / 池过期 / 重启对账后池行归零、无孤儿、0 FATAL、清理无残留 |
| AC-30.1 | AC-30.1 正向：沙箱内 CodeBuddy 读宿主 `~/.codebuddy/{auth,models.json,settings.json}` 成功、写 `projects/<slug>` 成功 |
| AC-30.2 | AC-30.1 负向与隔离：读其他路径 / 写只读文件失败；私有非交互窗口站、WinSta0 无 `srt-sb-*` 桌面、无周期 doctor 刷新 |
| AC-30.3 | AC-30.1 末段：清理后无残留 ACE / 进程 / 临时目录 |
| AC-31.1 | AC-31.1：沙箱任务内写 `~/.pieqi/bots/<id>/memory/` 失败（负向）；记忆块由宿主组装注入 |
| AC-31.2 | AC-31.2：沙箱任务绑定 stdio MCP 可用；http/sse MCP 被过滤并记录原因码且任务不失败；MCP 工具默认 L2 |
| AC-31.3 | AC-31.2 末段：失败分类不静默通过、证据写入 test 报告（本文件） |

## 1. 隔离环境与构建

| 项 | 值 |
|---|---|
| 前端构建 | `cd web && npm run build` → exit 0，`[guard-dist] OK assets=41 bytes=976350 sha256=22c0ec256c4fe2cb17e25b653b3e837ef334337fd18b70f590aa133497c0d6c9` |
| Go 构建 | `GOTMPDIR="$PWD/build/.gotmp" GOMODCACHE="$PWD/build/.modcache" GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0，52901376 bytes，`sha256=ecd7e1a2bed83d5302e27d64ed777534b97d84135d184f92d66b917fcca76ba4` |
| 隔离端口 / 数据目录 | `PIEQI_SERVER_PORT=3222`、`PIEQI_HOME=build/.e2e-n22-home`、`PIEQI_CONFIG=build/.e2e-n22-home/config.yaml`；未连 `:3000` 生产实例，未读写 `~/.pieqi`，未投放/覆盖宿主部署位二进制 |
| 隔离配置 | `sandbox.enabled=true`、`pool_enabled=true`、`pool_size=1`、`pool_ttl=10m`、`idle_ttl=30s`、`allow_network_egress=true`、`control_plane_pipe=\\.\pipe\pieqi-sandboxd-mvp-3001`、`auth.debug_skip_all_auth=true`（仅隔离实例）、`secret_deny` 指向工作区内 canary 路径；未改 `config.example.yaml` 的 `pool_enabled: false` |
| 宿主沙箱前置 | `PIEQI_SANDBOX_USER_SID=S-1-5-21-516428644-1466633620-1238176749-1006`、`PIEQI_SANDBOX_FSHELPER_PATH=E:/appData/AICache/.pieqi/bin/pieqi.exe`、`PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT=30s` |
| Agent / 审批 | 未启动真实 agent；未缩短审批超时、未 auto-approve、未关闭或伪造 doctor 活探 |
| 纪律 | 工作区 `git diff --ignore-cr-at-eol` 为空（除 CRLF 行尾外无产品代码改动）；GOTMPDIR 只给构建未给 `go test`；未执行 `git push` / `reset` / `git add -A` |

## 2. 改前红证据（负向对照，6/6 注入后 FAIL、还原后 PASS）

脚本 `build/.e2e-n22-evidence/pre-red.py`：每轮备份源文件字节、注入单点缺陷、跑对应定向用例，再逐字节还原并核对 SHA-256；结果 `build/.e2e-n22-evidence/pre-red-results.txt`。

| 对应 AC | 注入缺陷 | 注入后 | 还原后 |
|---|---|---|---|
| AC-29.1 | `internal/core/sandbox_pool_metrics.go` 首条 spec `Unit: PoolMetricUnitMS` → `"s"` | `go test ./internal/core -run '^TestPoolMetricsDefinitions$' -count=1` → exit 1，`--- FAIL: TestPoolMetricsDefinitions` | exit 0，`RESTORED` |
| AC-29.2 | `internal/sandbox/lease_plan.go` `Shared: shared` → `Shared: shared && false` | `go test ./internal/sandbox -run '^TestPlanLeaseForTask_MarksSharedProjectRootOnly$' -count=1` → exit 1，`--- FAIL: TestPlanLeaseForTask_MarksSharedProjectRootOnly` | exit 0，`RESTORED` |
| AC-29.3 | `internal/core/sandbox_pool_reconciler.go` `case PoolLeaseStateRecycled` 跳过 `pool.Delete` | `go test ./internal/core -run '^TestReconcilePoolLeasesOnStartup_ClassifiesAndReclaims$' -count=1` → exit 1，`--- FAIL: TestReconcilePoolLeasesOnStartup_ClassifiesAndReclaims` | exit 0，`RESTORED` |
| AC-30.1 | `internal/sandbox/codebuddy_host.go` 读文件清单去掉 `paths.SettingsFile` | `go test ./internal/sandbox -run '^TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles$' -count=1` → exit 1，`--- FAIL: TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles` | exit 0，`RESTORED` |
| AC-31.1 | `internal/core/bot_memory.go` `res.PersonalText = personalText` → `""` | `go test ./internal/core -run '^TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox$' -count=1` → exit 1，`--- FAIL: TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox` | exit 0，`RESTORED` |
| AC-31.2 | `internal/agent/mcp_policy.go` `MCPRejectReasonHTTPDisabled` → `MCPRejectReasonNonStdioDisabled` | `go test ./internal/agent -run '^TestMCPServersACPMappingAndFilter$' -count=1` → exit 1，`--- FAIL: TestMCPServersACPMappingAndFilter` | exit 0，`RESTORED` |

## 3. 真实隔离环境阻塞证据（环境硬边界，非产品代码回归）

按 ticket 验法在隔离端口 3222 + 独立 `PIEQI_HOME` 启动 `sandbox.enabled=true, pool_enabled=true, pool_size=1, pool_ttl=10m`：

1. **启动 fail-closed**：`PIEQI_HOME=.../build/.e2e-n22-home PIEQI_CONFIG=.../config.yaml PIEQI_SERVER_PORT=3222 ... ./build/pieqi.new.exe` → exit 1，`pieqi/main.go:293 FATAL sandbox startup wiring failed (fail-closed)`，`code=sandbox_doctor_unhealthy`，`required probe backend.available status=fail reason=acl_grant_failed`。日志 `build/.e2e-n22-evidence/service.log`。
2. **doctor 探针明细**（`build/.e2e-n22-home/sandbox/audit/sandbox_audit.db` `doctor_check`）：9 项中仅 `fshelper.reachable=pass`；`backend.available`、`acl.work_read_allowed`、`acl.secret_read_denied`、`acl.outside_write_denied`、`credential.host_secret_read_denied`、`isolation.management_api_denied`、`env.no_host_credentials` 均 `fail/acl_grant_failed`，`controlplane.reachable=fail/controlplane_unreachable`。
3. **根因 A（ACL 权限）**：`C:/ProgramData/pqsrt/srt-win.exe status` → exit 1，`srt-win: error: RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`；`srt-win acl grant --persistent --holder-pid <pid> --sandbox-user-sid S-1-5-21-...-1006` → exit 1，设置可写 `LOCALAPPDATA` 后仍报 `SetNamedSecurityInfoW('\\?\D:\...\build\.e2e-n22-evidence\grant-probe'): WIN32_ERROR=0x00000005`（当前 `srt-sandbox` 身份无权修改 ACL/状态目录 DACL）。即使经提权申请复核，结果同样为 `WIN32_ERROR=0x00000005`（`SetNamedSecurityInfoW` 被拒）。
4. **根因 B（控制面管道）**：宿主 `sandboxd` 进程存在（`sandboxd.exe PID 31028`），但沙箱内 `Test-Path '\\.\pipe\pieqi-sandboxd-mvp-3001'` → `拒绝访问`，对应 `controlplane.reachable=controlplane_unreachable`。

因此本 Attempt 无法在隔离环境启动任何真实 `srt-win` 沙箱会话（预热池/共享根 ACE/窗口站/CodeBuddy 读写/记忆负向/stdio MCP 进程均不可达）；不伪造 doctor、不改落点加白名单、不绕过沙箱。`AC-29.1～AC-31.2` 的真实环境断言据此判 FAIL，逻辑层证据单列。

## 4. 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-29.1 | FAIL | 隔离实例 `PIEQI_HOME=build/.e2e-n22-home PIEQI_SERVER_PORT=3222` + `sandbox.enabled=true,pool_enabled=true,pool_size=1,pool_ttl=10m` 启动 -> exit 1，`FATAL sandbox_doctor_unhealthy`（`backend.available=acl_grant_failed`, `controlplane.reachable=controlplane_unreachable`）；`C:/ProgramData/pqsrt/srt-win.exe acl grant` -> exit 1，`SetNamedSecurityInfoW WIN32_ERROR=0x00000005`；Fix 前 `go test ./internal/core -run '^TestClaimPooledSandbox_CommitBindingAndPrompt$' -count=1` -> exit 1，`pool lease State:recycled Err:cleanup_lease_artifacts`（根因 `CreateRestrictedToken: The parameter is incorrect` + 宿主 `USERPROFILE` 只读），§6.1 Fix 后 -> exit 0（active/owner=task/task_id=leaseID）；四指标逻辑层 `go test ./internal/core -run 'TestPoolMetrics' -count=1` -> exit 0，7/7 PASS；改前红单位改 `"s"` -> exit 1，还原 exit 0；真实池命中 taskID=leaseID 与四指标日志出口未获真机证据 |
| AC-29.2 | FAIL | 共享根逻辑层 `GOMODCACHE=build/.modcache go test ./internal/sandbox -run 'TestSharedProjectRoot_|TestPlanLeaseForTask_MarksSharedProjectRootOnly|TestContainmentPolicy_SharedProjectRootAllowed|TestMemoryLeaseManager_SharedRootGrantPlanAcrossTasks' -count=1` -> exit 0，5/5 PASS；改前红 `lease_plan.go Shared: shared && false` -> exit 1 `--- FAIL: TestPlanLeaseForTask_MarksSharedProjectRootOnly`，还原 exit 0；但真实隔离环境无 `cross_attempt_root` 与共享根 ACE 完好断言需 srt-win ACL，实测 `acl grant` -> exit 1 `WIN32_ERROR=0x00000005`，隔离实例启动 exit 1 fail-closed，真实 ACE 未获证据 |
| AC-29.3 | FAIL | 回收/对账逻辑层 `GOMODCACHE=build/.modcache go test ./internal/core -run 'TestCleanupLeaseArtifacts_RemovesOwnArtifactsAndPreservesOthers|TestCleanupLeaseArtifacts_FailClosedKeepsRecyclingThenRetries|TestReconcilePoolLeasesOnStartup_ClassifiesAndReclaims|TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries|TestSandboxPoolProvisioner_|TestSandboxPool_HandoffPreparesAndResumesOnRollback' -count=1` -> exit 0，11/11 PASS（§6.1 Fix 前 4/4 provisioner + handoff 因宿主 env 快照未透传而失败）；改前红跳过 recycled 行删除 -> exit 1，还原 exit 0；全量 `GOMODCACHE=build/.modcache go test ./internal/core ./internal/sandbox -count=1` -> Fix 前 exit 1 19 项 FAIL，Fix 后 exit 1 13 项 FAIL（无新增失败），隔离实例 fail-closed，无法验证终态/池过期/重启对账后池行归零、无孤儿、0 FATAL 与 doctor healthy |
| AC-30.1 | FAIL | CodeBuddy 宿主范围逻辑层 `GOMODCACHE=build/.modcache go test ./internal/sandbox -run 'TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles|TestTaskFilesystem_CodeBuddyHostScope|TestTaskStateWriteRootsForTask_CodeBuddyHostVsOther|TestCodeBuddyProjectSlug_|TestMCPReadonlyTaskScopedAllowlist' -count=1` + `go test ./internal/core -run '^TestSandboxRuntime_CodeBuddyHostLeasePlanSharedAndCleanup$' -count=1` -> exit 0，5 PASS/1 SKIP；改前红 `codebuddy_host.go` 去掉 `SettingsFile` -> exit 1 `--- FAIL: TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles`，还原 exit 0；真实沙箱内 CodeBuddy 读三文件与写 `projects/<slug>` 需 srt-win，`srt-win status` -> exit 1 `RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`、`acl grant` -> exit 1 `0x00000005`，未获真机正向证据 |
| AC-30.2 | FAIL | 私有窗口站实现与无周期 doctor 刷新：`cd sandboxd && GOMODCACHE=../build/.modcache go test ./winwinsta -count=1` -> exit 0，5/5 PASS；`grep -n 'startDoctorCacheRefresher' internal/core/sandbox_prod_wiring.go` -> 仅 `DoctorRefreshInterval>0` 启动（默认 <=0 不启），`sandboxd/winwinsta/winsta_windows.go` 经 `CreateWindowStationW(NULL)` 建私有非交互窗口站；但负向「读其他路径/写只读文件失败」与 WinSta0 无 `srt-sb-*` 桌面枚举需真实 srt-win 会话，`acl grant` -> exit 1 `SetNamedSecurityInfoW WIN32_ERROR=0x00000005`，无法验证 |
| AC-30.3 | FAIL | `GOMODCACHE=build/.modcache go test ./internal/sandbox -run 'TestCapabilityACE_AddInheritRemove|TestExplicitCapabilitySIDs_IgnoresInheritedACE' -count=1` -> exit 1，`acl_capability_windows_test.go:27 AddCapabilityWriteACE: Access is denied`、`acl_capability_windows_test.go:78 AddCapabilityWriteACE(parent): Access is denied`；`srt-win acl grant` -> exit 1 `SetNamedSecurityInfoW WIN32_ERROR=0x00000005`；隔离实例启动 `FATAL sandbox_doctor_unhealthy` exit 1，清理后无残留 ACE/进程/临时目录未获真机证据 |
| AC-31.1 | FAIL | 记忆隔离逻辑层 `GOMODCACHE=build/.modcache go test ./internal/core -run '^TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox$' -count=1` -> exit 0，`0.07s`，`sandboxConfinedWrite` 写宿主 memory 目录返回 `out_of_lease`、宿主 `completeTask` 落盘且 `BuildInjection` 含记忆；改前红 `bot_memory.go` 清空 `res.PersonalText` -> exit 1，还原 exit 0；但「沙箱任务内写失败」在真实隔离环境的 OS 层拒绝需 srt-win ACL，实测 `acl grant` -> exit 1 `0x00000005`，真实负向未获证据 |
| AC-31.2 | FAIL | MCP 过滤/默认 L2 逻辑层 `GOMODCACHE=build/.modcache go test ./internal/core ./internal/sandbox ./internal/agent -run 'TestMCPPlanSandboxFilterAndReasons|TestMCPReadonlyRiskBoundaries|TestMCPInjectionAndIdentityPassthrough|TestMCPMissingProvenanceWarnOnly|TestMCPReadonlyTaskScopedAllowlist|TestMCPServersACPMappingAndFilter' -count=1` -> exit 0，6/6 PASS（`sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled`、任务不失败、`RiskOfKind(other)=L2`）；改前红 `mcp_policy.go` 改 HTTP 原因码 -> exit 1，还原 exit 0；但「沙箱任务绑定 stdio MCP 可用」需真实沙箱进程会话，隔离实例 exit 1 fail-closed，未获真实执行证据 |
| AC-31.3 | PASS | `GOMODCACHE=build/.modcache go test ./internal/sandbox -run 'TestClassifyToolDenialText_G3B2ToolBestEffort|TestClassifyG3CCoverage_Mapping|TestToolBestEffort_NeverWFP5157ByDefault' -count=1` -> exit 0，3/3 PASS（`denial_source=tool_best_effort`、永不产出 `windows_wfp_audit`）；本票 8 条 FAIL 均逐条写明环境阻塞根因、命令与退出码，未缩短审批超时、未 auto-approve、未 fake doctor 放行，结论为「总评：FAIL」不静默通过 |

## 5. 定向与全量套件汇总

- 定向逻辑全套（本票所有可离线核验的断言）：`GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/sandbox ./internal/agent -run 'TestPoolMetrics|TestCleanupLeaseArtifacts_RemovesOwnArtifactsAndPreservesOthers|TestCleanupLeaseArtifacts_FailClosedKeepsRecyclingThenRetries|TestReconcilePoolLeasesOnStartup_ClassifiesAndReclaims|TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries|TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox|TestMCPPlanSandboxFilterAndReasons|TestMCPReadonlyRiskBoundaries|TestMCPInjectionAndIdentityPassthrough|TestMCPMissingProvenanceWarnOnly|TestMCPServersACPMappingAndFilter|TestSharedProjectRoot_|TestPlanLeaseForTask_MarksSharedProjectRootOnly|TestContainmentPolicy_SharedProjectRootAllowed|TestMemoryLeaseManager_SharedRootGrantPlanAcrossTasks|TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles|TestTaskFilesystem_CodeBuddyHostScope|TestTaskStateWriteRootsForTask_CodeBuddyHostVsOther|TestCodeBuddyProjectSlug_|TestMCPReadonlyTaskScopedAllowlist|TestSandboxRuntime_CodeBuddyHostLeasePlanSharedAndCleanup|TestClassifyToolDenialText_G3B2ToolBestEffort|TestClassifyG3CCoverage_Mapping|TestToolBestEffort_NeverWFP5157ByDefault' -count=1` → **exit 0，31/31 PASS**（日志 `build/.e2e-n22-evidence/targeted.log`）。
- 改前红：`python build/.e2e-n22-evidence/pre-red.py` → **exit 0，6/6 RED_OK + 6/6 RESTORED**（`build/.e2e-n22-evidence/pre-red-results.txt`）。
- 全量基线：`GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/sandbox -count=1` → **exit 1，19 项 FAIL**（core 15 / sandbox 4，日志 `build/.e2e-n22-evidence/gotest-full.log`），失败集中于 `SetNamedSecurityInfoW Access is denied`、`CreateRestrictedToken: The parameter is incorrect`、`AddCapabilityWriteACE: Access is denied`、`cleanup_lease_artifacts` 等 srt-win / ACL / 受限令牌环境能力，与 N18/N19/N21 报告的宿主沙箱环境失败同类；工作区无产品代码改动，无新失败。
- 产物（均在 `.gitignore` 忽略目录 `build/`，未入库）：`build/pieqi.new.exe`、`build/.e2e-n22-home/`、`build/.e2e-n22-evidence/{service.log,gotest-full.log,targeted.log,pre-red.py,pre-red-results.txt,srtwin-status.txt,grant-probe}`。

## 6. 阻塞与复验建议

本 Attempt 身份 `srt-sandbox` 无法执行 `srt-win acl grant`（`SetNamedSecurityInfoW WIN32_ERROR=0x00000005`）且无法拨号宿主 `sandboxd` 控制面管道，故 AC-29.1～AC-31.2 的**真实隔离环境断言**未获证据。需在具备 HKLM/HKCU ACL 写权限与 `\\.\pipe\pieqi-sandboxd-mvp-3001` 可达的宿主侧环境（独立端口 + 独立 `PIEQI_HOME`，不占 `:3000`）按 §1 配置复跑：bot 沙箱任务命中预热池与四指标日志、同项目根双任务共享根 ACE、池过期/重启对账、CodeBuddy 三文件读与负向、私有窗口站与清理无残留、记忆目录写负向、stdio MCP 实跑与 http/sse 过滤原因码。复验通过前本票不得标记 completed。

## 6.1 Fix 轮（本 Attempt：修复逻辑层假失败与宿主 env 接线缺口）

§3 的环境硬阻塞（srt-win HKLM/DACL 写权限、控制面管道不可达）属于 OS 身份边界，无法在沙箱内绕过，也未伪造 doctor / 缩短审批超时 / auto-approve。但复现 §4 的 `TestClaimPooledSandbox_CommitBindingAndPrompt` 与 4/4 `TestSandboxPoolProvisioner_*` 后发现两处可修缺陷：

1. **产品接线缺口**：`cmd/pieqi/sandbox_wiring.go` 支持注入 `HostEnv`（注释明确「测试注入隔离 USERPROFILE/LOCALAPPDATA」），`sandbox_prod_wiring.go:892` 已写入 `tr.sandboxHostEnv`，但 `internal/core/task_runner.go:buildSandboxTaskEnv` 未把它传给 `sandbox.BuildTaskEnv`，导致 `TaskEnvOptions.HostEnv=nil` 退回进程 `os.Environ()`。在宿主家目录只读的受限身份下，`EnsureHostCodeBuddyProjectDir` 误使租约规划 fail-closed。修复：透传 `HostEnv: tr.sandboxHostEnv`（nil 仍退回 `os.Environ()`，生产语义不变），新增回归 `TestBuildSandboxTaskEnv_UsesInjectedHostEnvSnapshot`（去掉该行 -> exit 1 `mkdir .../home/.codebuddy/projects: Access is denied`，恢复 -> exit 0）。
2. **接线测试宿主依赖**：`internal/core/sandbox_prod_wiring_test.go` 的 `wiringTestProvider` 默认走 `NewRestrictedAttemptToken`（在已被限制的进程里 `CreateRestrictedToken: The parameter is incorrect`），改为仅测试注入 `TokenFactory` 返回 nil token（FakeACLBackend，不验证 OS 受限令牌；生产默认不变）；`wiringTestHostEnv` 与 `newClaimTestEnv` 的 `SetSandboxDataRoot(rt.dataRoot)` 让测试私有根/宿主 env 落在测试数据根，不再回退到宿主 `~/.pieqi`。

证据（均在 `GOMODCACHE="$PWD/build/.modcache" GOPROXY=https://goproxy.cn,direct` 下）：

- `go test ./internal/core -run '^TestClaimPooledSandbox_CommitBindingAndPrompt$' -count=1` -> exit 0（Fix 前 exit 1 `State:recycled Err:cleanup_lease_artifacts`）；注入回退 `TokenFactory` -> exit 1，还原 -> exit 0。
- `go test ./internal/core -run 'TestSandboxPoolProvisioner_|TestSandboxPool_HandoffPreparesAndResumesOnRollback|TestClaimPooledSandbox_' -count=1` -> exit 0（Fix 前 5 项 FAIL）。
- `go test ./internal/core -run '^TestBuildSandboxTaskEnv_UsesInjectedHostEnvSnapshot$' -count=1` -> exit 0；去掉 `HostEnv` 透传 -> exit 1，还原 -> exit 0。
- 定向逻辑全套（在 §5 原 31 条基础上增加 `TestClaimPooledSandbox_CommitBindingAndPrompt`）-> **exit 0，32/32 PASS**（`build/.n22-fix-targeted.log`）。
- 改前红复跑 `python build/.n22-fix-prered.py` -> **exit 0，6/6 RED_OK + 6/6 RESTORED**（源字节逐字节还原，工作区仅留 4 个 Fix 文件改动）。
- 全量 `go test ./internal/core ./internal/sandbox -count=1` -> **exit 1，13 项 FAIL**（Fix 前 19 项；core 9 / sandbox 4，日志 `build/.n22-fix-core-sandbox2.log`），全部为宿主 ACL/受限令牌、`$GIT_DIR` 过长（超长 `TMPDIR`）、宿主注入 gitconfig 非空及既有 GET `/api/admin/restart` 用例漂移，无新失败、与本票 9 条 AC 逻辑层无交集。

§3 的真实隔离环境断言仍未获证；需按 §6 在具备 HKLM/HKCU ACL 写权限与 `\\.\pipe\pieqi-sandboxd-mvp-3001` 可达的宿主侧环境复验后方可改判 PASS。

## 6.2 Re-verify 轮（Fix 合入后复验，Issue `d14ab357`）

本 Attempt 以 `ed1be19`（含 Fix 提交 `e0a93ce`）为基线复验，未改产品代码；`git status --short` 干净、`git diff --ignore-cr-at-eol` 为空。所有命令在 `GOMODCACHE="$PWD/build/.modcache" GOPROXY=https://goproxy.cn,direct` 下执行，`GOTMPDIR="$PWD/build/.gotmp"` 只给 Go 构建。

| 项 | 命令 | 结果 |
|---|---|---|
| 前端构建 | `cd web && npm install`（`npm_config_cache` 落 `build/.npm-cache`）→ `npm run build` | exit 0，`[guard-dist] OK assets=41 bytes=976350 sha256=7ee0c8bd86e0bc182d3e747973b8b560ae9d8daee57b6515eb7ef8b0ef372da1` |
| Go 构建 | `GOTMPDIR="$PWD/build/.gotmp" ... go build -o build/pieqi.new.exe ./cmd/pieqi` | exit 0，52901376 bytes，`sha256=a3328f30283acaffac22a51451db43de041a92fbd86b70c241d3fa53a7bece40` |
| 定向逻辑全套 | `go test ./internal/core ./internal/sandbox ./internal/agent -run '<§5 全集 + TestClaimPooledSandbox_|TestSandboxPoolProvisioner_|TestSandboxPool_HandoffPreparesAndResumesOnRollback|TestBuildSandboxTaskEnv_UsesInjectedHostEnvSnapshot>' -count=1 -v` | **exit 0，42 PASS / 1 SKIP**（顶层 `--- PASS:` 42 条，日志 `build/.n22-reverify-targeted.log`）；含 `TestClaimPooledSandbox_CommitBindingAndPrompt`、`TestBuildSandboxTaskEnv_UsesInjectedHostEnvSnapshot` |
| 改前红 | `python build/.n22-reverify-evidence/pre-red.py` | **exit 0，7/7 RED_OK + RESTORED**（6 条 AC 缺陷 + 1 条 Fix `HostEnv` 透传回退，逐字节还原并核对 SHA-256；`build/.n22-reverify-evidence/pre-red-results.txt`） |
| 全量基线 | `go test ./internal/core ./internal/sandbox -count=1` | **exit 1，13 项 FAIL**（与 Fix 轮 13 项完全一致、无新失败，日志 `build/.n22-reverify-full.log`）：`TestWirePermission_ForbiddenAlwaysRunsInLegacyChain`、`TestHostGitIsolatedMergeConfig`、`TestSandboxLifecycle_ExplicitDeleteDestroysResourcesWorktreeAndPrivateRoot`、`TestSandboxWiring_*`（3）、`TestSandboxFSProvider_DefaultRestrictedTokenLaunch`、`TestSandboxRepoSessionLock_*`（2）、`TestCapabilityACE_AddInheritRemove`、`TestExplicitCapabilitySIDs_IgnoresInheritedACE`、`TestRestrictedAttemptToken_CreateAndClose`、`TestFsHelperProcess_RestrictedTokenLaunchAndPrivileges` |
| AC-30.2 窗口站 | `cd sandboxd && go test ./winwinsta -count=1` | exit 0，`ok github.com/chenys101/pieqi/sandboxd/winwinsta 1.623s` |
| AC-30.3 能力 ACE | `go test ./internal/sandbox -run 'TestCapabilityACE_AddInheritRemove\|TestExplicitCapabilitySIDs_IgnoresInheritedACE' -count=1` | exit 1，`acl_capability_windows_test.go:27/78 AddCapabilityWriteACE: Access is denied` |
| AC-31.3 失败分类 | `go test ./internal/sandbox -run 'TestClassifyToolDenialText_G3B2ToolBestEffort\|TestClassifyG3CCoverage_Mapping\|TestToolBestEffort_NeverWFP5157ByDefault' -count=1` | exit 0，3/3 PASS |

**真实隔离环境复跑（仍然 fail-closed，与 §3 同因）**：

1. `PIEQI_HOME="$PWD/build/.n22-reverify-home" PIEQI_CONFIG="$PWD/build/.n22-reverify-evidence/config.yaml" PIEQI_SERVER_PORT=3222 PIEQI_SANDBOX_USER_SID=S-1-5-21-516428644-1466633620-1238176749-1006 PIEQI_SANDBOX_FSHELPER_PATH=E:/appData/AICache/.pieqi/bin/pieqi.exe PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT=30s ./build/pieqi.new.exe` → exit 1，`pieqi/main.go:293 FATAL sandbox startup wiring failed (fail-closed)`，`code=sandbox_doctor_unhealthy`、`required probe backend.available status=fail reason=acl_grant_failed`（`build/.n22-reverify-evidence/service.log`）。
2. 隔离审计库 `build/.n22-reverify-home/sandbox/audit/sandbox_audit.db` `doctor_check`：`9` 项中仅 `fshelper.reachable=pass`；`backend.available`、`acl.work_read_allowed`、`acl.secret_read_denied`、`acl.outside_write_denied`、`credential.host_secret_read_denied`、`isolation.management_api_denied`、`env.no_host_credentials` 均 `fail/acl_grant_failed`，`controlplane.reachable=fail/controlplane_unreachable`。
3. `C:/ProgramData/pqsrt/srt-win.exe status` → exit 1 `RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`；把 `LOCALAPPDATA` 指向工作区可写目录后 `srt-win acl grant --persistent --holder-pid <pid> --sandbox-user-sid S-1-5-21-...-1006` ← `{"read":[],"write":[".../grant-probe"]}` → exit 1 `SetNamedSecurityInfoW('\\?\D:\...\grant-probe'): WIN32_ERROR=0x00000005`。
4. `Test-Path '\\.\pipe\pieqi-sandboxd-mvp-3001'` → `False` + `拒绝访问`（exit 1）。

结论：**Fix 消除了逻辑层假失败（定向 42 PASS/1 SKIP、改前红 7/7、全量 19→13 无新失败），但未解除 srt-win HKLM/DACL 写权限与控制面管道不可达的 OS 身份边界**。AC-29.1～AC-31.2 的真实隔离环境断言仍无证据，维持 FAIL；AC-31.3 维持 PASS；不伪造 doctor、不缩短审批超时、不 auto-approve。需按 §6 在具备 HKLM/HKCU ACL 写权限与 `\\.\pipe\pieqi-sandboxd-mvp-3001` 可达的宿主侧环境复验后方可改判 PASS。

## 7. 总评

总评：FAIL（Fix 后逻辑层全绿；AC-29.1～AC-31.2 真实隔离环境断言仍受 srt-win ACL / 控制面管道环境阻塞，未获证；AC-31.3 PASS）
