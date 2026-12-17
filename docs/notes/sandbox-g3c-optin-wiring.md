# 沙箱 v5 G3-C 诊断入口接线（`pieqi sandbox g3c diagnose`）与 M3-7 真机 opt-in 运行

- 日期：2026-12-17
- 分支/工作树：`D:\code\go\pieqi-v5`，分支 `sandbox-v5`，基线 `5f7e3be`（未 push、未打 tag）
- 对应 runbook：`docs/notes/sandbox-g3c-optin-runbook.md`；上一票真机预检记录：`docs/notes/sandbox-g3c-optin-run.md`

## 1. 本票做了什么

补齐 runbook §2.2 / §4 明确指出的「生产接线未完成」缺口：`sandbox.g3c_audit.enabled` 此前在代码里没有任何消费方，设为 `true` 也不会产生 `g3c_coverage` 记录。

- `internal/sandbox/g3c_diagnose.go`
  - `G3CDiagnosticObservation`（只含 bool/计数/短码）、`G3CDiagnosticOptions`；
  - `ClassifyG3CCoverage`：纯映射（error → `error`；策略未启用 → `skipped/audit_policy_disabled`；SACL 无 Failure ACE → `skipped/sacl_not_configured`；未发起探针 → `skipped/no_probe_attempted`；0 条 4656 → `not_covered`；有事件 → `covered`，`covered=min(observed, attempts)` 且不超过 `sample`）；
  - `RunG3CHostDiagnostic` / `runG3CDiagnosticWith`：策略查询 → SACL 查询 → 隔离探针文件（含继承后的文件 SACL 复核，防 runbook 示例里「SACL 未继承」的坑）→ `samples` 次预期被拒写打开 → settle → 窗口内 4656 Failure 计数。
- `internal/sandbox/g3c_probe_windows.go`（`!windows` 下 `g3c_probe_other.go` 占位）
  - 只读：`AuditQuerySystemPolicy`（File System / Handle Manipulation GUID，非本地化名称）判断 Failure 启用（第 3 参数为 `PAUDIT_POLICY_INFORMATION*`，指针的指针，需 `AuditFree`）；`GetNamedSecurityInfo(..., SACL_SECURITY_INFORMATION)` + ACL 字节遍历判断 Failure 审计 ACE；`wevtapi`（`EvtQuery`/`EvtNext`）只计数 `Security` 通道时间窗内 4656 Failure 条数（不读/不落原始事件内容）；
  - 探针：在给定隔离目录创建 `g3c-probe-<pid>.tmp`，`icacls /deny *S-1-1-0:(W)` 后 `CreateFile(GENERIC_WRITE)` 预期 `ERROR_ACCESS_DENIED`；结束清理探针文件；
  - 仅尝试启用当前进程已持有的 `SeSecurityPrivilege`（不绕过、不提权）。
- `cmd/pieqi/g3c_cli.go` + `cmd/pieqi/sandbox_cli.go`
  - `pieqi sandbox g3c diagnose --config <yaml> --data-root <isolated-dir> --probe-dir <isolated-probe-dir> [--samples 3] [--settle 2s] [--task-id ID] [--json]`；
  - `g3c_audit.enabled=false`（默认）：不打开审计库、不建目录、不写记录、退出 0（零副作用）；
  - `enabled=true`：必须显式 `--data-root`（须为既有非 symlink 目录）与 `--probe-dir`，在 `<data-root>/sandbox/audit` 打开 `AuditStore`，经 `G3CCoverageRecorder`（同步 sink，便于当场回读）写入一条 `g3c_coverage`，输出 `status/policy_enabled/sacl_configured/attempts/observed_4656_failure/recorded/health` 与 `G3CCoverageStats`；输出不含探针目录明文。
- `scripts/windows/g3c-m3-7-optin-run.ps1`
  - 已授权、提权、串行的真机 runner：`auditpol /backup` 精确基线 + 解析基线 Setting Value（从备份 CSV 解析，不依赖本地化 `/get` 输出）→ 启用两子类 Failure → 隔离探针目录加**可继承**（`ContainerInherit,ObjectInherit`）Failure SACL（SID `S-1-1-0`）→ 运行上面的 CLI → `finally` 中 `auditpol /restore`（失败回退 `/set` 到基线值）+ 移除 SACL + 清理探针目录 + 隔离配置回 `enabled=false` + 复核；证据写 `<WorkRoot>/evidence`（`summary.txt`、`diagnose.json`、`baseline-*.txt`、`auditpol-*.csv`）。
  - 无 `-Execute` 或未提权直接拒绝；纯 ASCII、PS 5.1 解析 0 错误；`DIAGNOSE_RESULT_OK` 要求 `status=covered` 且 `recorded=true` 才给 `RESULT=DONE`。
- 单测：`internal/sandbox/g3c_diagnose_test.go`（映射表 + 注入 fake probe 的主流程/校验）、`cmd/pieqi/g3c_cli_test.go`（disabled 零副作用、enabled 记录落库/字段/脱敏/统计、缺隔离参数拒绝、error 状态入库）。

## 2. 验证结果

```text
go vet ./internal/sandbox/ ./cmd/pieqi/                       -> ok
go test ./internal/sandbox/ -run "G3C|Classify|ACLHasFailed" -> ok
go test ./cmd/pieqi/ -run TestSandboxG3C                     -> ok
go test ./internal/config/                                   -> ok
```

- 全量 `go test ./cmd/pieqi/` 当前仍有一个既有环境性失败 `TestResolveStagingDir_RelativePathDoesNotLandInCwd`（用 `git stash -u` 在干净树上同样失败，与本票无关）。
- 非提权隔离冒烟（临时目录，随后已删）：`sandbox.g3c_audit.enabled=true` 的隔离配置下运行 `pieqi sandbox g3c diagnose`，得到 `status=skipped / skip_reason=audit_policy_disabled / recorded=true`，隔离库内出现 1 条 `g3c_coverage` 记录（说明默认未启用 Failure 审计时如实 skipped，不伪造 `not_covered`/`covered`）。

## 3. 真机 M3-7 运行：已完成（2026-12-17 10:00，`RESULT=DONE`）

前置：本会话始终为非提权（Medium 完整性、`Administrators` deny-only），尝试从会话内拉起提权进程被环境安全防护拦截；按红线未绕过 UAC。最终由用户在**管理员 PowerShell** 中执行已授权 runner：

```text
cd D:\code\go\pieqi-v5
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\g3c-m3-7-optin-run.ps1 -Execute
```

共执行 4 次，前 3 次失败均发生在变更前/变更后并已由 runner 的 `finally` 回滚，系统回到基线；第 4 次成功。过程中修正了 3 个脚本/代码问题（属真机调试发现，已入库）：

1. `auditpol /get /r` 在中文系统输出本地化导致基线解析失败（发生在任何变更之前）→ 改用 `auditpol /backup` CSV 解析基线/启用后/回滚后的 Setting Value（并保存完整备份用于 `/restore`）。
2. `FileSystemAuditRule` 5 参构造顺序为 `(identity, rights, inheritanceFlags, propagationFlags, auditFlags)`，`auditFlags` 在最后；并改用 SID `S-1-1-0` 避免账户名本地化（失败发生在 `Set-Acl` 之前，SACL 未写入）。
3. `AuditQuerySystemPolicy` 第 3 个参数是 `PAUDIT_POLICY_INFORMATION*`（指针的指针，API 分配数组，调用方 `AuditFree`）；原实现传结构体指针导致 `AuditingInformation` 恒为 0、误判 `policy_enabled=false` → 已改为 `**auditPolicyInfo` + `AuditFree`。

### 3.1 最终运行证据（`.tmp-g3c-optin-run/evidence/`，本地临时目录，未入库）

`summary.txt` 关键项：

```text
ELEVATED=true
AUDITPOL_BACKUP_OK=True
BASELINE_FS_SETTING=0 / BASELINE_HM_SETTING=0
SECURITY_LOG_INFO=captured   (最大 20971520 / 记录 30290 / Circular / Enabled)
PROBE_SACL_RULES_BEFORE=0
AUDITPOL_SET_EXIT_FS=0 / AUDITPOL_SET_EXIT_HM=0
AFTER_ENABLE_FS_SETTING=2 / AFTER_ENABLE_HM_SETTING=2
POLICY_ENABLE_VERIFIED=True
PROBE_SACL_RULES_AFTER=1
DIAGNOSE_STATUS=covered
DIAGNOSE_RECORDED=true
DIAGNOSE_POLICY_ENABLED=True
DIAGNOSE_SACL_CONFIGURED=True
DIAGNOSE_ATTEMPTS=3
DIAGNOSE_OBSERVED_4656_FAILURE=3
DIAGNOSE_STATS_TOTAL=1 / COVERED=1 / SAMPLE_COUNT=3 / COVERED_SAMPLE_COUNT=3
DIAGNOSE_RECORDER_HEALTH_FAILURES=0 / STORE_HEALTH_DROPPED=0 / WRITE_FAILURES=0
ROLLBACK_POLICY_RESTORE_EXIT=0
ROLLBACK_FS_SETTING=0 / ROLLBACK_HM_SETTING=0 / ROLLBACK_POLICY_RESTORED=True
ROLLBACK_SACL_RULES_FINAL=0
PROBE_DIR_CLEANED=True
ISOLATED_CONFIG_RESTORED_FALSE=true
DIAGNOSE_RESULT_OK=True
RESULT=DONE
```

独立核对（只读）：

- `auditpol-baseline.csv` 与 `auditpol-rollback.csv` 字节级一致（`diff` 无差异）；`auditpol-enabled.csv` 中 `{0CCE921D-…}` 与 `{0CCE9223-…}` 的 Setting Value 均为 `2`，基线与回滚均为 `0`。
- 隔离审计库 `.tmp-g3c-optin-run/data/sandbox/audit/sandbox_audit.db` 中 `sandbox_audit_events` 有且仅有 1 条 `event_type='g3c_coverage'`：`denial_source=policy`、`source_channel=g3c_optin`、`operation=g3c_coverage`、`verdict=observe`、`reason_code=g3c_coverage_covered`、`parser_version=g3c-coverage-v1`、`backend=host`、`resource_json=''`、`task_id=g3c-m3-7-optin`、`attempt=1`；`payload_json` 含 `g3c_status=covered`、`g3c_sample_count=3`、`g3c_covered_count=3`、`g3c_event_id=4656`、`g3c_result=failure`、`g3c_policy_enabled=true`、`g3c_sacl_configured=true`、`g3c_authoritative_os=false`、`g3c_coverage_version=g3c-coverage-v1`、`g3c_probe=handle_open_4656_failure` 与边界说明；记录中不含隔离目录/探针文件路径、不含原始 4656 事件内容。
- 隔离探针目录已删除；隔离配置已恢复 `sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`；仓库默认配置未改。
- 未触碰运行中的 pieqi/3000、`~/.pieqi`、服务、注册表、防火墙；未 push。

### 3.2 覆盖率口径与结论

- 本次观测：3 次已知失败的写打开（探针文件被 deny write）在 File System Failure 审计 + 可继承 Failure SACL 下产生了 3 条 4656 Failure（时间窗内观测计数，非按探针归属），故 `g3c_status=covered`、`sample=3`、`covered=3`（`covered=min(observed, attempts)`）。
- 该记录只是 **opt-in 诊断覆盖**，不是 OS 拒绝事件、不是 G3-A/G3-B1 证据，不代表 100% 覆盖；回滚后系统审计策略恢复到运行前基线（两子类均 No Auditing）。

## 4. 边界声明

- 本票新增能力仅为 opt-in 诊断：`g3c_coverage` 是 `denial_source=policy` 的诊断记录，非权威 OS 拒绝事件，不替代 G3-A/G3-B1，不产出 `windows_wfp_audit` / `windows_audit` / `network_proxy`。
- 4656 无法可靠归属到具体 `TaskID`/`Attempt`，窗口内可能混入其它进程事件；不宣称 100% 覆盖率；没有 4656 不代表访问未被拒绝。
- 服务启动路径不自动采集 4656、不改默认配置、不阻断任务/审批/工具调用；写失败只体现在 `recorder.Health()` / `AuditStore.Health()`。
