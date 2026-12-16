# 沙箱 v5 G3-C opt-in 真机执行记录（2026-12-17）：前置阶段阻断

- 日期：2026-12-17
- 工作树/分支：`D:\code\go\pieqi-v5-g3c-optin`（分支 `g3c-optin`，基线 `573a815`；本地提交，未 push、未打 tag）
- 对应 runbook：`docs/notes/sandbox-g3c-optin-runbook.md`
- 授权：用户明确授权 G3-C opt-in 诊断所需的真实 Windows 审计策略/SACL/4656 Failure 采集与覆盖率记录，并按 runbook 前置清单与回滚执行；未授权重启/停止 pieqi、MCP、真实提权安装/服务、其他系统变更、修改 `D:\code\go\pieqi`、push。
- **结论：BLOCKED（前置阶段停止，未执行任何系统变更）。** 当前执行会话未提权（Medium 完整性、Administrators 组为 deny-only），无法满足 runbook §5 的提权/基线捕获/日志容量检查前置；按红线未绕过 UAC，未修改 auditpol/SACL/配置/服务，4656 Failure 未采集、`g3c_coverage` 未记录，G3-C 保持 `blocked`，M3-7 总体仍 **NOT PASSED**。

## 1. 前置检查原始证据（只读）

执行环境：Windows 11（`Microsoft Windows NT 10.0.26300.0`），PowerShell `5.1.26100.10248`，当前用户 `CYS\13631`（未记录凭据）。

### 1.1 提权检查

读取当前进程令牌（`[Security.Principal.WindowsIdentity]::GetCurrent()` / `WindowsPrincipal.IsInRole(Administrator)`）与 `whoami /groups`、`whoami /priv` 原始要点：

```text
USER=CYS\13631
IS_ADMIN=False
Integrity: Mandatory Label\Medium Mandatory Level (S-1-16-8192)
BUILTIN\Administrators (S-1-5-32-544): 只用于拒绝的组 (deny-only, UAC filtered token)
SeChangeNotifyPrivilege: 已启用；其余列出的特权均为已禁用/不可用
```

当前进程未提权，且没有已配置的合法非交互提权路径；未尝试任何 UAC 绕过（未注册计划任务/服务/脚本自启等）。

### 1.2 只读 dry-run 脚本

命令（在 `D:\code\go\pieqi-v5-g3c-optin`）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/g3c-optin-audit.ps1 -TargetPath .tmp-g3c-optin
```

原始关键输出（两次运行均 `SCRIPT_EXIT=0`）：

```text
G3C_OPTIN_DRY_RUN=1
MODE=read-only-check
CHANGES_APPLIED=none
ELEVATED=False
PRIVILEGE_NOTE=non-elevated session: audit policy/SACL/event log queries may be denied and are reported below
AUDITPOL_EXIT_File_System=1314
AUDITPOL_UNAVAILABLE_File_System=发生错误 0x00000522: 客户端没有所需的特权。
AUDITPOL_EXIT_Handle_Manipulation=1314
AUDITPOL_UNAVAILABLE_Handle_Manipulation=发生错误 0x00000522: 客户端没有所需的特权。
SACL_CHECK=SKIPPED (no -TargetPath provided; script never touches ~/.pieqi)
SACL_READABLE=False
SACL_ERROR=该进程不具有执行此操作所需的“SeSecurityPrivilege”特权。
SECURITY_LOG_READABLE=False
SECURITY_LOG_ERROR=尝试执行未经授权的操作。
SECURITY_LOG_CAPACITY_ERROR=无法检索到有关 Security 日志的信息。错误: 尝试执行未经授权的操作。。
```

另：`auditpol /get /category:"Object Access"` 在本机（`zh-CN` 界面、`auditpol /list /subcategory:*` 可列出“对象访问/文件系统/句柄操作”等子类）返回参数错误 0x57/退出码 87；使用 GUID 的 dry-run 脚本则因权限返回 1314。无论哪种方式都未获得策略基线。

### 1.3 前置条件核对（runbook §5）

| 前置 | 结果 | 证据 |
|---|---|---|
| 1. 用户明确授权 | 满足 | 本次授权范围见文首；仅授权诊断与回滚 |
| 2. 提权会话 | **不满足** | `IS_ADMIN=False`、Medium 完整性、Administrators deny-only；`auditpol` 返回 1314 |
| 3. 基线捕获 | **不满足** | `auditpol /get` 因权限失败（1314/无所需特权），无法保存原始基线用于精确回滚 |
| 4. 日志容量/可读性 | **不满足** | Security 日志读取与容量查询均“未经授权”，最大大小/记录数/覆盖模式未知 |
| 5. 隐私评估/隔离目录 | 未进入执行阶段 | 未创建/修改 SACL；临时目录已清理 |
| 6. 隔离配置与回滚准备 | 未进入执行阶段 | 未启用 `sandbox.g3c_audit.enabled=true`；未触碰真实 `~/.pieqi` |

磁盘只读检查：D 盘可用约 108.3 GB（`Free=108326690816`），但无法弥补提权/基线/日志可读性前置缺失。

## 2. 实际执行与未执行项

- **未修改**任何系统审计策略（未执行 `auditpol /set`）、未写入或移除任何 SACL、未修改 Security 日志配置、注册表、服务、账户、防火墙、计划任务或注册表启动项。
- **未启动/停止/杀死** pieqi，未调用 `/api/admin/restart`，未访问运行中 pieqi/3000，未绑定 3000，未跑 e2e，未执行真实 MCP，未写真实 `~/.pieqi`，未修改 `D:\code\go\pieqi`，未 push/tag。
- 配置默认保持：`internal/config/config.go` 中 `sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`（`SetDefault`），`config.example.yaml` 中 `g3c_audit.enabled: false`；本票未改代码/配置模板。
- 未触发任何已知失败句柄打开探针，未产生本次可归属的 4656 Failure 采集；未启用隔离配置运行诊断，`sandbox_audit_events` 中未写入任何 `g3c_coverage` 记录。
- 覆盖率记录：**空/未记录**（不是覆盖率 0% 的测量结论，只是诊断未执行）；`g3c_status`/样本数/跳过原因等无记录，不得宣称任何覆盖率。

## 3. 回滚与清理

- 因未做系统变更，无 auditpol/SACL/日志配置需要回滚；没有变更残留。
- 本票临时目录 `.tmp-g3c-optin`（仅保存上述只读输出）已删除，未留在已提交工作树中。
- 唯一改动：新增本执行记录并更新相关状态文档；仅在 `g3c-optin` 分支本地提交。

## 4. 解除阻断的条件与下一步

需用户在本机以**管理员/提权 PowerShell**（High 完整性、`IsInRole(Administrator)=True`、具备 `SeSecurityPrivilege`）在隔离目录/临时布局下按 `docs/notes/sandbox-g3c-optin-runbook.md` §5–§6 串行执行：

1. 先只读捕获 `auditpol /get /category:"Object Access"` 与原 `File System`/`Handle Manipulation` 子类基线、Security 日志容量/模式，确认前置满足后保存原始输出；
2. 仅在授权范围内启用子类 Failure 审计并对隔离探针目录添加 Failure SACL，验证策略/SACL 生效；
3. 触发已知失败句柄打开，只读核对时间窗内 4656 Failure 计数/元数据（不落原始事件内容/敏感路径明文）；
4. 以隔离配置 `sandbox.g3c_audit.enabled=true` 运行诊断并记录 `g3c_coverage`（或按当前代码边界说明生产接线状态），核对 `G3CCoverageStats` 与脱敏；
5. 严格按基线回滚 auditpol、移除探针 SACL、清理临时目录/进程，复核 `auditpol /get`、SACL、日志可读性与配置默认值已恢复，更新 `docs/notes/sandbox-m3-7-gate-status.md` 并留存原始输出。

## 5. 边界声明

本记录仅说明 2026-12-17 已按授权启动预检但被非提权会话阻断；不构成 G3-C 诊断完成、不构成 4656 Failure 覆盖证据、不改变 `sandbox.enabled=false` / `sandbox.g3c_audit.enabled=false` 默认、不关闭 M3-7 其他阻断项（M5-0A/M5-3/G7/G11/G12 等），**M3-7 总体仍 NOT PASSED / 不得签通过**。