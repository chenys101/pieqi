# 沙箱 v5 M5-6：生产 SecretDenyPolicy 来源配置与接线（secret-policy）

- 状态：已实现（仅本地分支 `secret-policy` 提交，不 push、不打 tag）。
- 分支/基线：`secret-policy`，从 `794fa04` 创建；工作位置仅 worktree `D:/code/go/pieqi-v5-secret-policy`。
- 依据：`docs/notes/sandbox-m5-6-auto-lease.md`（未决：生产 `cmd/pieqi` 未配置显式 secret deny 策略来源，导致 `sandbox_secret_policy_missing` fail-closed）、`docs/notes/sandbox-m5-6-prod-wiring.md`、`docs/notes/sandbox-m2-11-deny-read-probe.md`、`docs/notes/sandbox-m2-11-hardlink-fix.md`、`docs/notes/sandbox-m4-2-cross-attempt.md`、`docs/notes/sandbox-host-credential-design.md`、`internal/core/sandbox_prod_wiring.go`/`sandbox_task_fs.go`、`internal/sandbox/secret.go`/`secret_hardlink.go`/`lease_plan.go`/`lease_apply.go`、`internal/config`、`cmd/pieqi` 启动装配。
- 范围：在 `internal/config` 增加显式 `sandbox.secret_deny` 配置并规范化；实现可注入且 fail-closed 的生产策略构建器（宿主私有秘密基线 + 显式条目）；把策略注入 `cmd/pieqi` 启动装配 → `SandboxWiringOptions.SecretDenyPolicy` → `MaterializeTaskLease`/`PlanLeaseForTask`；补齐路径/硬链接/配置失败测试与敏感路径脱敏；更新示例配置与文档。
- 不做：不实现真实 srt-win / sandboxd daemon / 安装器；不跑 M5-6 真机演练；不改非沙箱行为；`sandbox.enabled` 默认仍 `false`；不访问/写入真实 `~/.pieqi`，测试全部 `t.TempDir()`/临时 `PIEQI_HOME` 与 fake 后端。

## 1. 配置字段与规范化（`internal/config`）

`SandboxConfig` 新增显式字段（`internal/config/config.go`）：

```yaml
sandbox:
  enabled: true
  secret_deny:
    - path: "C:/Users/<you>/.pieqi/secrets"   # 必须为当前平台绝对路径
      deny_read: true                         # 省略默认 true
      deny_write: true                        # 省略默认 true
      reason: host_private                    # 可选，仅说明用途
```

- 字段对齐 `sandbox.DenySpec`：`path` / `deny_read` / `deny_write` / `reason`；`deny_read`/`deny_write` 省略默认 `true`（安全默认），显式布尔字符串按 `strconv.ParseBool` 解析。
- `normalizeSandboxSecretDenyConfig`（G3-C `normalizeG3CAuditConfig` 同风格）：
  - `secret_deny` 非列表（标量/映射/bool）→ `Deprecations` 告警并忽略（空列表）；
  - 条目非映射、`path` 非字符串/为空 → 告警并跳过该条目；
  - 未知字段 → 告警忽略；`reason` 非字符串 → 告警忽略；
  - `deny_read`/`deny_write` 类型非法 → 告警并按 `true`（安全默认）处理；
  - 显式 `deny_read=false` 且 `deny_write=false` → 告警跳过该条目；
  - 路径做 `filepath.Clean` 规范化（盘符/大小写/分隔符交由后续绝对路径与 `sandbox.ResolvePath` 校验；相对路径保留到装配期结构化拒绝）。
- 默认 `secret_deny` 为空列表：配置加载不告警；`sandbox.enabled=true` 启动装配时 fail-closed `sandbox_secret_policy_unconfigured`。
- `config.example.yaml` 更新：注释说明字段、默认安全口径、宿主基线合并、绝对路径要求与解析/硬链接规则（示例为注释块，不默认启用）。

### 默认/宿主基线策略（`config.DefaultSandboxSecretDenySpecs`）

- 基线由 `dataRoot` 派生，始终与显式条目合并（显式只能追加，不能去掉基线保护）：
  - `<dataRoot>/secrets`（覆盖 `secrets/host_credential.json` 等宿主主凭据）
  - `<dataRoot>/feishu_binding.json`
  - `<dataRoot>/lark_credentials.json`
  - `<dataRoot>/cloudflared_token`
  - `<dataRoot>/config.yaml`
  - 另合并配置中的宿主凭据文件路径：`auth.feishu_binding_file`、`channels.lark.credentials_file`、`auth.cloudflared.tunnel_token_file`
- 每条基线固定 `deny_read=true` + `deny_write=true`，`reason=host_private`；只产出路径规格，不读取文件内容，不写入任何凭据明文。
- 测试通过临时 `dataRoot` 构造并断言基线路径均落在临时目录下，不触碰真实 `~/.pieqi`。
- 显式 `secret_deny` 缺失/为空 → `sandbox_secret_policy_unconfigured`（不静默空策略）。

## 2. 生产策略构建器与边界（`internal/core/sandbox_secret_policy.go`）

`core.BuildSandboxSecretDenyPolicy(cfg, dataRoot)` 返回 `func(*model.Task) ([]sandbox.DenySpec, error)`：

1. `cfg == nil` 或 `len(cfg.Sandbox.SecretDeny) == 0` → `SandboxWiringError{Code: sandbox_secret_policy_unconfigured}`；
2. `dataRoot` 为空 → `sandbox_secret_policy_invalid`；
3. 合并基线（见 §1）+ 显式条目；逐条校验：
   - 空路径 / 含 NUL / 非绝对路径（Windows 盘符相对 `C:vault` 等）/ 文件系统根 → `sandbox_secret_policy_invalid`，错误 Detail 仅写 `path redacted`，不拼路径明文；
   - `deny_read` 与 `deny_write` 均 false → `sandbox_secret_policy_invalid`；
4. 按平台路径键（Windows 大小写不敏感）去重合并 deny 标志；
5. 冻结返回副本（每次回调浅拷贝 DenySpec 列表，避免调用方修改共享状态）。

- 模块边界可注入：`cmd/pieqi/sandbox_wiring.go` 暴露包级变量 `sandboxSecretPolicyBuilder`（默认 `core.BuildSandboxSecretDenyPolicy`），测试可替换断言装配期调用与错误传播；核心构建器本身可直接注入 `SandboxWiringOptions.SecretDenyPolicy`。
- 路径解析复用既有 `sandbox.SecretPolicy.ResolveTargets`（给定路径 + junction/symlink 规范化真实目标双登记、Windows 大小写、`(OI)(CI)` 子树、硬链接 fail-closed），不在配置层另写一套解析。
- 脱敏：
  - 配置/构建错误不含路径明文；
  - 任务规划/物化错误经 `redactSandboxPolicyError` 包装为结构化原因码（`ReasonError`/`HardLinkError`/`ACLError` 去 path/aliases/含路径 detail），`SandboxWiringError.Error()` 再走 `sandbox.RedactAuditString`；任务 Error / 事件文本经 runner `SandboxEvent`/`SanitizeAuditTextForLog` 脱敏；
  - 测试断言硬链接/非法路径错误与任务事件不含秘密目录/文件/别名路径。

## 3. 生产装配接线（`cmd/pieqi` → `internal/core`）

`cmd/pieqi/sandbox_wiring.go`：

1. `sandbox.enabled=false`（默认）：`assembleSandboxRuntimeForServer` 立即返回 `(nil, nil)`，不调用策略构建器/不读路径/不建目录/DB/探针/Reaper；非沙箱行为不变。
2. `sandbox.enabled=true`：
   - 先校验 TaskStore / 生产 ACL backend（保留既有 `PIEQI_SANDBOX_USER_SID` 缺失 → `sandbox_acl_backend_unavailable` 行为）；
   - 再调用 `sandboxSecretPolicyBuilder(cfg, dataRoot)` 构造生产 `SecretDenyPolicy`；缺失/空/非法/构建失败直接返回结构化 `SandboxWiringError`（在打开 AuditStore、doctor、租约对账、provider 之前 fail-closed，不建 `sandbox/` 目录）；
   - 通过 `core.SandboxWiringOptions{SecretDenyPolicy: secretPolicy, ...}` 注入 `AssembleSandboxRuntime` → `SandboxRuntime.secretDenyPolicy`；
   - `MaterializeTaskLease` 在任务启动（`EnsureTaskReady`/post-worktree 钩子）调用策略 → `PlanLeaseForTask` 规划阶段 `SecretPolicy.ResolveTargets` 预检（非法/硬链接 fail-closed，不触碰 ACL/manager 状态）→ `MaterializePlanWithSecrets` 严格按「显式 secret deny → allow ACL/lease → 单 revision 持久化」物化；
   - 任一步失败：不启动 agent、不弹审批卡、不写 hook settings、不裸写、不推进 revision、不残留 ACL/secret/lease 行。
3. 任务级 `sandbox_secret_policy_missing` 不再因生产配置未接线出现；生产缺配置为启动期 `sandbox_secret_policy_unconfigured`，其余装配/物化失败保持既有结构化错误码。

## 4. fail-closed 失败矩阵

| 场景 | 错误码/行为 | 结果 |
|---|---|---|
| `sandbox.enabled=false`（默认） | 直接返回 `(nil,nil)` | 不调用策略构建器、不读路径、不建目录/DB/探针，非沙箱不变 |
| `enabled=true` 且未配置/空 `sandbox.secret_deny` | `sandbox_secret_policy_unconfigured`（启动装配期） | 拒绝启动；无 AuditStore/doctor/lease/sandbox 目录 |
| `secret_deny` 非列表/条目非法/未知字段/非法 bool | 配置加载期 `Deprecations` 告警并忽略/安全默认 true | 配置不中断加载；若有效条目为空则装配期 `unconfigured` |
| 显式路径为空/相对路径/盘符相对/NUL/根路径 | `sandbox_secret_policy_invalid`（Detail 不含路径明文） | 拒绝启动，无副作用 |
| `deny_read=false` 且 `deny_write=false` | `sandbox_secret_policy_invalid` | 拒绝启动，不静默空拒绝 |
| 生产缺显式策略回调（非生产注入 nil） | `sandbox_secret_policy_missing`（任务启动期） | 任务 failed `sandbox_init_failed`，不生成 lease/ACL/secret |
| 策略回调错误 | `sandbox_secret_policy_failed`（脱敏包装） | 同上，不推进 revision |
| `sandbox.secret_deny` 路径含硬链接文件/目录子树硬链接 | `sandbox_lease_plan_failed`（内层 `secret_hardlink_detected`/`secret_hardlink_*`） | 不触碰 backend/manager，无 lease/ACL/secret/revision；错误/事件无路径明文 |
| 路径非法/解析失败（junction/symlink 未授权 reparse 等） | `sandbox_lease_plan_failed`（内层 `invalid_path`/`unauthorized_reparse_point` 等） | 同上，路径脱敏 |
| secret deny backend 应用失败 | `sandbox_lease_materialize_failed`（内层 `acl_apply_failed`） | 回滚 deny，不物化 allow，不推进 revision |
| allow ACL 应用失败 / `sandbox_leases` 持久化失败 | `sandbox_lease_materialize_failed` / `lease_store_persist_failed` | 回滚 ACL + secret holder，不推进 revision |
| 任务终态回收失败 | `sandbox_cleanup_failed` | 任务事件可见（脱敏），不静默吞 |

## 5. 测试与结果

新增/修改测试：

- `internal/config/sandbox_test.go`：`secret_deny` 显式解析/默认 deny 标志/路径 Clean/布尔字符串/未知字段/非法类型/空路径/非法标志/根类型错误告警忽略、相对路径保留、示例配置校验、`DefaultSandboxSecretDenySpecs` 仅绑定临时 `dataRoot` 的基线完整性与去重。
- `internal/core/sandbox_secret_policy_test.go`：构建器合并基线 + 显式 + 配置凭据路径、Windows 大小写去重、缺失/空/非法/相对/盘符相对/无标志/dataRoot 空 fail-closed 与错误不含路径明文；配置驱动策略装配后自动生成/物化 LeasePlan（deny 先于 allow、ACL/baseline+显式快照、holder、`sandbox_leases` 持久化 revision/行数）；junction 双路径预检；硬链接 fail-closed（任务 failed `sandbox_init_failed`、无 agent/卡/hook settings/lease/ACL/secret/持久化、任务错误与事件不含路径/别名明文）。
- `cmd/pieqi/sandbox_wiring_test.go`：`enabled=true` 缺 `secret_deny` → `sandbox_secret_policy_unconfigured` 且不建 `sandbox/`；`enabled=false` 忽略非法 `secret_deny` 且无副作用；生产装配调用可注入策略构建器并在其失败时 fail-closed 无副作用（原有缺 SID → `sandbox_acl_backend_unavailable` 回归保持）。
- 既有 `internal/sandbox` 保留 dual-path/junction/symlink 与硬链接 `SecretPolicy.ResolveTargets` 回归。

命令与原始输出（2026-12-16，本 worktree，临时目录/临时 `PIEQI_HOME`；`cmd/pieqi` 临时 `web/dist` 占位验证后已删除）：

```text
$ go test ./internal/config -count=1
ok  	pieqi/internal/config	3.006s

$ go test ./internal/sandbox -count=1
ok  	pieqi/internal/sandbox	15.601s

$ go test ./internal/core -run 'TestSandboxSecretPolicy_|TestSandboxAutoLease_|TestSandboxWiring_' -count=1
ok  	pieqi/internal/core	5.575s

$ go test ./internal/core -count=1
ok  	pieqi/internal/core	161.384s

$ go test ./internal/api -run 'TestAPI_CreateSandboxTask|TestAPI_StartPlannedSandboxTask|TestAPI_M43_|TestAPI_File_HTMLSandboxed' -count=1
ok  	pieqi/internal/api	2.952s

$ go test ./cmd/pieqi -run 'TestAssembleSandboxRuntimeForServer|TestSandboxDoctorPortConfig' -count=1
ok  	pieqi/cmd/pieqi	0.584s
```

## 6. 未决 / 限制

- **真实 srt-win / sandboxd daemon / 安装器未接线**：沿用 M5-3/M5-6 真机门；本票只验证配置/构建器/装配接线与 fake ACL backend/测试 provider + 临时目录，不宣称 M5-6 真机演练通过。
- **真实 `~/.pieqi` 凭据路径与真实材料**：基线按 `dataRoot` 推导并覆盖设计文档列出的宿主私有文件；生产启用前仍需在隔离真机环境确认实际用户凭据路径、权限与 doctor 反探针（M5-3/M5-6 演练），不得写入真实凭据内容。
- **生产 ACL 身份来源**：仍要求 `PIEQI_SANDBOX_USER_SID` + `PIEQI_SANDBOX_SRTWIN_PATH`（缺 SID fail-closed）；安装器解析/升级回滚/repair 留 M5-3。
- **真实路径解析边界**：junction/symlink 双路径与硬链接 fail-closed 复用既有 `SecretPolicy.ResolveTargets`；真实 srt-win `acl stamp` 硬链接行为仍以 M2-11 真机记录为准，未在单测中执行真实 srt-win。
- **LeasePlan 策略粒度**：仅 host 级 secret deny 列表（read/write），未按任务角色/工具/网络细分；`LeaseWriteRoots`/`LeaseTTL`/`LeaseMaxUses` 仍由既有注入点提供。
- **AuditStore/doctor 未决**：沿用 `docs/notes/sandbox-m5-6-prod-wiring.md`；真实探针/异步丢弃/保留清理未在本票扩大。

## 7. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-secret-policy`（分支 `secret-policy`）并本地 commit；未 `git push`、未打 tag。
- 未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死运行中 pieqi；未调 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`（测试全部 `t.TempDir()`/临时 `PIEQI_HOME`）；未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级授权/安装命令；未构建/覆盖运行二进制；未安装/启动/停止后台服务。
- `sandbox.enabled` 默认仍 `false`，非沙箱行为不变；`web/dist` 占位已删除；临时脚本/目录已清理。
