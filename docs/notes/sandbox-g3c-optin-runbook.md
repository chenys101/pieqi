# 沙箱 v5 G3-C opt-in 覆盖率 Runbook（Advanced Audit + SACL + 4656 Failure）

- 日期：2026-12-16
- 范围：G3-C opt-in 覆盖率代码缺口最小补齐 + 安全 dry-run 脚本 + 本 runbook。
- **本票未执行真实审计策略变更**：未修改 Advanced Audit/auditpol、SACL、注册表、服务、账户、防火墙；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未重启/停止服务；未绑定 3000；未跑 e2e；未 push。`sandbox.enabled` 与 `sandbox.g3c_audit.enabled` 默认仍为 `false`。
- **M3-7 真机 opt-in 运行已按本清单执行并通过（2026-12-17 10:00，`RESULT=DONE`）**：本清单准备配置/审计记录语义/安全 dry-run 检查与命令清单；真实启用审计策略、SACL 与 4656 Failure 采集已由用户授权并在管理员/提权会话串行执行通过并回滚复核（见下条与 §9）。**后续如需重跑，仍需用户明确授权、提权串行执行与回滚/证据留存。**
- **2026-12-17 更新（已执行完成）**：诊断入口已接线（`pieqi sandbox g3c diagnose`），提权串行 runner `scripts/windows/g3c-m3-7-optin-run.ps1` 同日 10:00 在管理员会话执行得到 `RESULT=DONE`（`covered` 3/3、1 条 `g3c_coverage`、策略/SACL 回滚复核一致）；详见 `docs/notes/sandbox-g3c-optin-wiring.md` §3 与 §9 勾选项。默认 `sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false` 未变。以下 §6.2 示例中的手工命令为历史草案（其中 `FileSystemAuditRule` 4 参/`None` 继承写法不可直接照搬到探针文件），实际执行以 runner 为准。

## 1. 目标与非目标

### 目标

- 核对并最小补齐 `sandbox.g3c_audit.enabled` 配置校验（默认 `false`，未知字段/类型错误告警并忽略/强制关闭）。
- 定义 G3-C 覆盖率语义并落地 `sandbox_audit_events` 的 `g3c_coverage` 记录 helper/API、脱敏、查询统计、非阻断健康告警与单测。
- 提供只读 dry-run 脚本 `scripts/windows/g3c-optin-audit.ps1`：默认仅检查并打印；变更命令只在 `-PrintCommands` 与文档中展示，不实际执行。
- 明确 G3-C 前置条件、精确命令、4656 Failure 覆盖范围/局限、字段映射、审批/风险接受与验收标准。

### 非目标

- 不默认启用 G3-C；不阻断任务/审批/工具调用；不宣称覆盖率 100%。
- 不在本票采集真实 OS 事件、解析真实 4656、接真实 SACL、改生产默认行为。
- 不把 G3-C 覆盖率记录当作权威 OS 拒绝事件，不替代 G3-A/G3-B1，不伪造 `windows_wfp_audit` / `windows_audit` / `network_proxy`。
- 不在脚本中提供静默 apply/commit 开关。

## 2. 现状与最小补齐摘要

### 2.1 配置（`internal/config`）

- 已有：`sandbox.g3c_audit.enabled` 字段、默认 `false`（`SetDefault`）、`config.example.yaml` 示例节。
- 补齐：加载期 `normalizeG3CAuditConfig` 校验：
  - 未知字段（如 `sandbox.g3c_audit.foo`）→ `Deprecations` 告警并忽略；
  - `enabled` 非 bool 且不可解析为 bool（如 `"yes"`、`1`、列表）→ 告警并强制 `false`；
  - `g3c_audit` 整节为标量/列表 → 告警并强制 `enabled=false`；
  - 可解析的 bool 字符串（如 `"true"`，兼容环境变量覆盖）接受；
  - 默认/未配置不产生告警，不改变生产默认行为。

### 2.2 审计记录与覆盖率语义（`internal/sandbox`）

- 新增 `g3c_audit.go`：
  - `AuditEventTypeG3CCoverage = "g3c_coverage"`；版本 `g3c-coverage-v1`；目标事件 `4656` + `failure`。
  - `NewG3CCoverageAuditRecord`：构造脱敏记录；状态枚举 `covered | not_covered | skipped | error`；校验 `covered_count <= sample_count`。
  - `G3CCoverageRecorder`：默认 `enabled=false` 时不产生任何审计；启用时非阻断写入（`Record` 不返回错误），失败计入 `Health()`（`attempts/recorded/failures/degraded/last_error/last_failure_at`）并打脱敏 warn 日志；`AuditStore` 的 `Dropped/WriteFailures/Health` 继续覆盖异步队列失败。
  - `SummarizeG3CCoverage` 与 `(*AuditStore).G3CCoverageStats(taskID)`：按状态与样本数汇总。
- 脱敏白名单（`audit_redact.go`）加入 `g3c_*` 键；路径样短码（含 `/`、`\`、`://`）只保存 `sha256:` 摘要；不保存敏感路径明文、不保存原始 4656 事件内容；`resource` 为空。
- 生产接线（准备票时未完成；2026-12-17 追加见 `docs/notes/sandbox-g3c-optin-wiring.md`）：新增 `pieqi sandbox g3c diagnose` 作为 `sandbox.g3c_audit.enabled` 的唯一生产消费方——`enabled=false` 零副作用；`enabled=true` 在显式隔离 `--data-root` 下打开 `AuditStore`，只读观测策略/SACL、对隔离探针文件发起预期被拒写打开、计数时间窗内 4656 Failure（只计数不落内容），经 `G3CCoverageRecorder` 写入并回读 `G3CCoverageStats`。服务启动路径仍不自动采集 4656，默认 `false` 时无额外审计。

## 3. 覆盖率字段映射与脱敏

`sandbox_audit_events` 记录映射：

| 列/字段 | 值 |
|---|---|
| `event_type` | `g3c_coverage` |
| `denial_source` | `policy`（诊断来源；永不伪装为权威 OS 来源） |
| `source_channel` | `g3c_optin` |
| `operation` | `g3c_coverage` |
| `verdict` | `observe` |
| `reason_code` | `g3c_coverage_<status>`（`covered` / `not_covered` / `skipped` / `error`） |
| `parser_version` | `g3c-coverage-v1` |
| `backend` | `host` |
| `resource_json` | 空（不落路径） |
| `ts` / `event_time` / `event_ts_ns` | 记录时间戳 |

`payload_json` 白名单字段：

| payload 键 | 语义 |
|---|---|
| `g3c_coverage_version` | 覆盖率 schema 版本 `g3c-coverage-v1` |
| `g3c_status` | `covered` / `not_covered` / `skipped` / `error` |
| `g3c_probe` | 探针短码（默认 `handle_open_4656_failure`；路径样输入转摘要） |
| `g3c_skip_reason` | 跳过/错误原因短码（可选；路径样输入转摘要；token 等脱敏） |
| `g3c_audit_policy` | 审计类别短码（默认 `Object Access`） |
| `g3c_audit_subcategory` | 审计子类短码（默认 `File System`；路径样输入转摘要） |
| `g3c_event_id` | 固定 `4656` |
| `g3c_result` | 固定 `failure` |
| `g3c_sample_count` | 本次诊断样本数 |
| `g3c_covered_count` | 观测到覆盖的样本数（`<= sample_count`） |
| `g3c_policy_enabled` | 诊断时审计策略是否启用（bool） |
| `g3c_sacl_configured` | 诊断时目标 SACL 是否配置（bool） |
| `g3c_authoritative_os` | 固定 `false` |
| `g3c_note` | 边界说明：仅 opt-in 诊断，不是 OS 拒绝事件，不是 G3-A/G3-B 证据；无 4656 Failure 不代表访问未被拒绝 |

脱敏与隐私：

- 不记录敏感路径明文、不记录原始 4656 事件内容（不保存 SubjectUserName/ObjectName/原始消息/进程命令行等）。
- 路径样短码只存 `sha256:<hex>` 摘要；`token/secret/password/Authorization` 等经 `RedactAuditString` 脱敏。
- 默认 `sandbox.g3c_audit.enabled=false` 时不产生任何额外审计记录。
- 写失败不阻断（opt-in 诊断非阻断），但必须通过 `G3CCoverageRecorder.Health()` 的 `failures/degraded/last_error` 与 warn 日志可见；异步队列满/写失败由 `AuditStore.Health()` 的 `Dropped/WriteFailures/Degraded` 暴露。
- 与 G3-B B1 分层不冲突：本记录 `denial_source=policy`、`g3c_authoritative_os=false`，不产出 `windows_wfp_audit`/`windows_audit`/`network_proxy` 伪事件，不作为 G3-A/G3-B1 的替代。

## 4. Opt-in 配置

```yaml
sandbox:
  enabled: false          # 生产默认仍 false（加载期门禁当前强制关闭）
  g3c_audit:
    enabled: false        # G3-C opt-in 诊断开关；默认关、不阻断、不保证覆盖率
```

- 仅诊断/验收时在隔离配置中把 `sandbox.g3c_audit.enabled` 设为 `true`；回滚时恢复 `false`。
- 未知字段/类型错误会在加载期告警并按 `false` 处理，不使整个配置加载失败。
- `sandbox.enabled` 默认仍 `false`（M5-6 起加载期不再强制关闭）；服务启动路径不自动采集 4656。M3-7 opt-in 运行已于 2026-12-17 按本清单完成；后续重跑仍需先在隔离配置/隔离 data-root 下完成授权变更，再以 `pieqi sandbox g3c diagnose` 运行诊断（见 §6.3 与 `docs/notes/sandbox-g3c-optin-wiring.md`），不得在运行中服务上热改。

## 5. 前置条件（真实 opt-in 运行前 / 后续重跑仍需满足）

1. **用户明确授权**：修改系统审计策略（Advanced Audit/auditpol）与 SACL 属系统级变更，必须逐项获得用户明确授权；提权串行真机执行，不并发、不在运行中 pieqi 上直接改。
2. **提权**：管理员/提权会话（`auditpol /set`、SACL 读取/写入、Security 日志读取通常需提权/SeSecurityPrivilege）。
3. **基线**：变更前捕获 `auditpol /get /category:"Object Access"` 与目标子类当前值，保存用于精确回滚。
4. **日志容量**：检查 Security 日志最大大小、当前记录数、保留/覆盖模式；评估 4656 事件量、日志滚动/丢事件风险，必要时扩容并规划采集窗口。
5. **隐私评估**：4656 含对象/主体等敏感信息；只做计数/覆盖率诊断，不把原始事件内容写入 `sandbox_audit_events`；限制采集范围到隔离临时探针目录，不指向真实秘密/用户目录/整盘。
6. **隔离与回滚**：使用隔离配置/临时目录；先跑 dry-run；准备回滚命令并验证恢复基线；结束后恢复 `sandbox.g3c_audit.enabled=false` 并清理临时目录。

## 6. 精确命令清单

> 标注说明：
> - **[只读]**：不修改系统状态；脚本默认模式/查询命令。
> - **[需用户明确授权 + 提权串行真机执行]**：会修改系统审计策略或 SACL；2026-12-17 已按授权执行一次并回滚复核，**后续重跑仍须用户明确授权与提权串行执行**，脚本不会自动执行。

### 6.1 安全 dry-run（只读；无需提权，不触碰真实 `~/.pieqi`）

```powershell
# 默认只读检查（不传 ConfigPath 时不会读取真实 ~/.pieqi）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1
# 对隔离配置与临时探针目录做只读检查
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1 -ConfigPath <isolated-config.yaml> -TargetPath <isolated-temp-dir>
# 只打印变更/回滚命令（不执行）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1 -PrintCommands
```

脚本检查项：当前权限（是否提权）、`auditpol /get` 只读查询（无权/失败记录 exit code 与错误，不中断）、目标子类/策略、SACL 现状（只读 `Get-Acl -Audit`）、Security 日志可读性与容量、可选配置状态、覆盖率记录方式说明。脚本不提供 apply/commit 开关。

### 6.2 基线与启用（**[需用户明确授权 + 提权串行真机执行]**）

```powershell
# 基线（只读但需提权；先保存原始输出用于精确回滚）
auditpol /get /category:"Object Access"
auditpol /get /subcategory:{0CCE921D-69AE-11D9-BED3-505054503030}   # File System
auditpol /get /subcategory:{0CCE9223-69AE-11D9-BED3-505054503030}   # Handle Manipulation

# 启用 Failure 审计（仅在用户授权后执行）
auditpol /set /subcategory:"File System" /success:disable /failure:enable
auditpol /set /subcategory:"Handle Manipulation" /success:disable /failure:enable

# 仅在隔离临时探针目录添加 Failure SACL（示例；替换 <PROBE_DIR>；不要指向真实秘密/用户目录/整盘）
$acl = Get-Acl -LiteralPath '<PROBE_DIR>' -Audit
$rule = New-Object System.Security.AccessControl.FileSystemAuditRule('Everyone','FullControl','Failure','None')
$acl.AddAuditRule($rule)
Set-Acl -LiteralPath '<PROBE_DIR>' -AclObject $acl
```

### 6.3 验证、采集与覆盖率核对（**[需用户明确授权 + 提权串行真机执行]**）

```powershell
# 策略验证
auditpol /get /subcategory:"File System"
auditpol /get /subcategory:"Handle Manipulation"

# 触发已知失败的句柄打开后，只读检查 4656 Failure 事件（仅看计数/元数据，不落原始敏感内容）
Get-WinEvent -FilterHashtable @{LogName='Security'; Id=4656; StartTime=(Get-Date).AddMinutes(-10)} -MaxEvents 20

# 隔离配置中把 sandbox.g3c_audit.enabled 设为 true 后运行 opt-in 诊断（2026-12-17 已完成接线与授权执行；后续重跑仍需授权）
# 覆盖率核对：查询 sandbox_audit_events 中 event_type='g3c_coverage' 的记录/统计
# 代码层 API：AuditStore.G3CCoverageStats(taskID) / SummarizeG3CCoverage(events)

# 诊断入口（2026-12-17 接线）：在隔离 data-root / 隔离探针目录下运行，输出 JSON 并回读统计
go build -o build\pieqi-g3c.exe .\cmd\pieqi
build\pieqi-g3c.exe sandbox g3c diagnose --config <isolated-config.yaml> --data-root <isolated-data-dir> --probe-dir <isolated-probe-dir> --samples 3 --settle 3s --task-id g3c-m3-7-optin --json
# 或使用已授权提权 runner（自动完成 6.2 启用 + 诊断 + 6.4 回滚并留存 evidence）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\g3c-m3-7-optin-run.ps1 -Execute
```

覆盖率核对字段：`g3c_status` 分布、`g3c_sample_count` / `g3c_covered_count`、`g3c_skip_reason`、时间戳、`g3c_coverage_version`；确认无敏感路径明文/原始 4656 内容入库。

### 6.4 回滚（**[需用户明确授权 + 提权串行真机执行]**）

```powershell
# 恢复基线：优先按 6.2 捕获的原始值恢复；若基线为关闭，使用：
auditpol /set /subcategory:"File System" /success:disable /failure:disable
auditpol /set /subcategory:"Handle Manipulation" /success:disable /failure:disable

# 移除探针目录 SACL 中新增的审计规则（示例；替换 <PROBE_DIR>）
$acl = Get-Acl -LiteralPath '<PROBE_DIR>' -Audit
$rule = New-Object System.Security.AccessControl.FileSystemAuditRule('Everyone','FullControl','Failure','None')
$acl.RemoveAuditRuleSpecific($rule)
Set-Acl -LiteralPath '<PROBE_DIR>' -AclObject $acl
```

回滚后复核 `auditpol /get` 与基线一致、SACL 无残留、隔离配置恢复 `g3c_audit.enabled=false`、临时目录删除、服务状态未受影响。
## 7. 预期 4656 Failure 覆盖范围与局限

- **Windows 审计本身限制**：`4656`（A handle to an object was requested）受本机 Advanced Audit 子类策略、对象 SACL、审计子系统启用状态影响；不同对象类型可能落在 File System / Handle Manipulation / Registry 等子类，需按目标对象确认子类。
- **非 100% 覆盖**：只有到达审计路径并命中 SACL 的失败句柄打开才可能产生 4656 Failure；过滤驱动/权限检查前失败、内核对象路径、未配置 SACL 的路径、策略未生效/被组策略覆盖等情况可能不产生事件。**没有 4656 不代表访问未被拒绝**。
- **事件量/滚动/丢失**：Failure 审计可能产生大量事件；Security 日志容量不足会滚动覆盖，采集窗口外或高负载下可能丢事件；不能把日志中事件数当作完整覆盖。
- **归属与权威性**：4656 事件无法可靠归属到具体 `TaskID`/`Attempt`，也不含 pieqi 策略上下文；G3-C 覆盖率记录是 host 诊断记录（`denial_source=policy`），不是权威 OS 拒绝事件，不能替代 G3-A/G3-B1，也不得被表述为结构化网络/沙箱拒绝证据。
- **隐私**：原始 4656 可能含对象路径/账户等敏感信息；本票覆盖率记录只保存枚举/计数/脱敏短码/摘要，不保存原始事件内容或敏感路径明文。

## 8. 审批与风险接受

- **系统变更审批**：启用 Advanced Audit 子类、写 SACL、修改日志容量等均需用户明确授权 + 提权串行真机执行；准备票未执行这些变更；2026-12-17 10:00 由已授权 runner 在管理员会话执行并已回滚复核（见 §9 与 `docs/notes/sandbox-g3c-optin-wiring.md` §3）。
- **风险接受**：
  - 覆盖率非 100%，仅作 opt-in 诊断参考；
  - 4656 无任务归属，不能作为权威 OS 拒绝事件或 G3-A/G3-B1 替代；
  - 生产 `AuditStore`/诊断接线（`pieqi sandbox g3c diagnose`）与真机采集已于 2026-12-17 完成并回滚复核；后续重跑仍需单独授权、提权串行执行与回滚；
  - 记录失败不阻断业务，但需监控 `G3CCoverageRecorder.Health()` 与 `AuditStore.Health()` 告警。

## 9. 验收标准

本票（准备票）验收：

- [x] `sandbox.g3c_audit.enabled` 默认 `false`；未知字段/类型错误告警并忽略/强制 `false`，有单测。
- [x] `g3c_coverage` 记录类型/字段/脱敏/非阻断健康告警/查询统计有代码与单测。
- [x] 默认 `false` 时不产生额外审计；不伪造 `windows_wfp_audit`/`windows_audit`/`network_proxy`。
- [x] `scripts/windows/g3c-optin-audit.ps1` 纯 ASCII、PowerShell Parser 无错误、默认 dry-run 可在无提权/无权限情况运行并输出检查结果；变更命令仅在 `-PrintCommands`/文档展示。
- [x] 本 runbook 明确准备票未执行真实审计策略变更；M3-7 真机 opt-in 运行已于 2026-12-17 执行完成（`RESULT=DONE`，见 §9 与 `docs/notes/sandbox-g3c-optin-wiring.md` §3）。

M3-7 真机 opt-in 运行验收（**2026-12-17 10:00 已由管理员 PowerShell 执行 `scripts/windows/g3c-m3-7-optin-run.ps1 -Execute` 完成：`RESULT=DONE`**；证据与逐项核对见 `docs/notes/sandbox-g3c-optin-wiring.md` §3）：

- [x] 提权会话捕获基线（`auditpol /backup`，FS/HM 基线 Setting Value 均为 0；Security 日志 20971520/30290/Circular/Enabled）。
- [x] 启用目标子类 Failure 审计（FS/HM 均变为 2，`/backup` 复核 `POLICY_ENABLE_VERIFIED=True`）与隔离探针目录可继承（`ContainerInherit,ObjectInherit`）Failure SACL（规则数 0→1）。
- [x] 触发已知失败句柄打开（3 次预期被拒写打开）并只计数时间窗内 4656 Failure（`OBSERVED_4656_FAILURE=3`，不落原始事件内容）。
- [x] 隔离配置 `sandbox.g3c_audit.enabled=true` 运行诊断：`DIAGNOSE_STATUS=covered`、`RECORDED=true`、`STATS_TOTAL=1/COVERED=1/SAMPLE=3/COVERED_SAMPLE=3`。
- [x] `sandbox_audit_events` 出现 1 条 `g3c_coverage` 记录（`denial_source=policy`、`g3c_authoritative_os=false`、`g3c_coverage_version=g3c-coverage-v1`、状态/样本数/时间戳齐全），无敏感路径明文/原始 4656 内容。
- [x] 回滚复核：`auditpol /restore` 后 FS/HM 均回 0（基线与回滚备份 CSV 字节级一致）、SACL 规则数回 0、探针目录已清理、隔离配置恢复 `enabled=false`、`sandbox.enabled=false` 默认未变。
