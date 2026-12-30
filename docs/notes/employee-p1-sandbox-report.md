# P1-S 沙箱边界验证报告（UC-29～UC-31 · N22/TK-30）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27` · 完整证据与改前红明细见 `docs/changes/20261229/employee-p1/report-test-sandbox.md`。
> 隔离环境：`PIEQI_SERVER_PORT=3222`、`PIEQI_HOME=build/.e2e-n22-home`、`sandbox.enabled=true, pool_enabled=true, pool_size=1, pool_ttl=10m`、Go 构建 `build/pieqi.new.exe`（52901376 bytes，`sha256=ecd7e1a2bed83d5302e27d64ed777534b97d84135d184f92d66b917fcca76ba4`）。
> 环境硬阻塞：隔离服务启动 `FATAL sandbox_doctor_unhealthy`（`backend.available=acl_grant_failed`、`controlplane.reachable=controlplane_unreachable`）；`C:/ProgramData/pqsrt/srt-win.exe acl grant` -> exit 1 `SetNamedSecurityInfoW ... WIN32_ERROR=0x00000005`；`srt-win status` -> exit 1 `RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`。逻辑层定向 `go test ./internal/core ./internal/sandbox ./internal/agent -run '...' -count=1` -> exit 0，31/31 PASS；改前红 6/6 RED_OK + 6/6 RESTORED；全量 `go test ./internal/core ./internal/sandbox -count=1` -> exit 1，19 项宿主 ACL/令牌环境失败，无产品代码改动。

## 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-29.1 | FAIL | 隔离实例启动 -> exit 1 `FATAL sandbox_doctor_unhealthy`（`backend.available=acl_grant_failed`）；`go test ./internal/core -run '^TestClaimPooledSandbox_CommitBindingAndPrompt$' -count=1` -> exit 1 `State:recycled Err:cleanup_lease_artifacts`；四指标 `go test ./internal/core -run 'TestPoolMetrics' -count=1` -> exit 0 7/7 PASS；真实池命中与四指标日志出口未获真机证据 |
| AC-29.2 | FAIL | `go test ./internal/sandbox -run 'TestSharedProjectRoot_\|TestPlanLeaseForTask_MarksSharedProjectRootOnly\|TestContainmentPolicy_SharedProjectRootAllowed\|TestMemoryLeaseManager_SharedRootGrantPlanAcrossTasks' -count=1` -> exit 0 5/5 PASS；改前红 `Shared: shared && false` -> exit 1；真实共享根 ACE 完好需 `srt-win acl grant` -> exit 1 `WIN32_ERROR=0x00000005`，未获证据 |
| AC-29.3 | FAIL | `go test ./internal/core -run 'TestCleanupLeaseArtifacts_\|TestReconcilePoolLeasesOnStartup_ClassifiesAndReclaims\|TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries' -count=1` -> exit 0 6/6 PASS；全量 `go test ./internal/core ./internal/sandbox -count=1` -> exit 1 19 项 FAIL；隔离实例 fail-closed，池行归零/无孤儿/0 FATAL/doctor healthy 未获真机证据 |
| AC-30.1 | FAIL | `go test ./internal/sandbox -run 'TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles\|TestTaskFilesystem_CodeBuddyHostScope\|TestTaskStateWriteRootsForTask_CodeBuddyHostVsOther\|TestCodeBuddyProjectSlug_' -count=1` + `go test ./internal/core -run '^TestSandboxRuntime_CodeBuddyHostLeasePlanSharedAndCleanup$' -count=1` -> exit 0 5 PASS/1 SKIP；`srt-win status` -> exit 1 `WIN32_ERROR(5)`、`acl grant` -> exit 1 `0x00000005`，真实 CodeBuddy 进程读写未获证据 |
| AC-30.2 | FAIL | `cd sandboxd && go test ./winwinsta -count=1` -> exit 0 5/5 PASS；`startDoctorCacheRefresher` 默认 <=0 关闭；真实负向读/写与 WinSta0 无 `srt-sb-*` 桌面枚举需 srt-win 会话，`acl grant` -> exit 1 `WIN32_ERROR=0x00000005`，未获证据 |
| AC-30.3 | FAIL | `go test ./internal/sandbox -run 'TestCapabilityACE_AddInheritRemove\|TestExplicitCapabilitySIDs_IgnoresInheritedACE' -count=1` -> exit 1 `AddCapabilityWriteACE: Access is denied`；`acl grant` -> exit 1 `0x00000005`，清理后无残留 ACE 未获证据 |
| AC-31.1 | FAIL | `go test ./internal/core -run '^TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox$' -count=1` -> exit 0 0.07s（负向 `out_of_lease` + 宿主注入）；改前红清空 `res.PersonalText` -> exit 1；真实 OS 层写记忆目录拒绝需 srt-win ACL，`acl grant` -> exit 1 `0x00000005`，未获证据 |
| AC-31.2 | FAIL | `go test ./internal/core ./internal/sandbox ./internal/agent -run 'TestMCPPlanSandboxFilterAndReasons\|TestMCPReadonlyRiskBoundaries\|TestMCPInjectionAndIdentityPassthrough\|TestMCPMissingProvenanceWarnOnly\|TestMCPReadonlyTaskScopedAllowlist\|TestMCPServersACPMappingAndFilter' -count=1` -> exit 0 6/6 PASS；改前红改 HTTP 原因码 -> exit 1；真实沙箱 stdio MCP 实跑需 srt-win，隔离实例 exit 1 fail-closed，未获证据 |
| AC-31.3 | PASS | `go test ./internal/sandbox -run 'TestClassifyToolDenialText_G3B2ToolBestEffort\|TestClassifyG3CCoverage_Mapping\|TestToolBestEffort_NeverWFP5157ByDefault' -count=1` -> exit 0 3/3 PASS；8 条 FAIL 逐条写明环境阻塞原因与命令/退出码，未 fake green、未缩短审批超时、未 auto-approve |

总评：FAIL
