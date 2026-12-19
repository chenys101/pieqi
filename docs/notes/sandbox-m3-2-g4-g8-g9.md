# 沙箱 v5 M3-2（G4/G8/G9）验收测试与文档

- 状态：**本地单测/本地验收已补齐并通过；真实 srt-win 真机 G4/G9 探针待后续串行真机门，本票暂不宣称整体关闭**
- 基线：`c0d962b`（分支 `m3-2`，独立 worktree）
- 范围：只做验收测试/文档；发现 G8 分类器漏判 `git fetch --upload-pack=...` 并修复（`internal/agent/git_kind.go`）；未改其余生产逻辑。
- 红线：未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未写真实 `~/.pieqi`（测试仅 `t.TempDir()`）、未改 `D:\code\go\pieqi` 与主工作树、未绑 3000、未跑 e2e、未执行真实 srt-win/MCP/机器级命令、未构建 `cmd/pieqi`、未 push；`sandbox.enabled` 默认仍为 `false`。

## 1. G4 任务隔离（工作区隔离通过；Git ref 仅检测）

### 1.1 Gate 定义（`docs/notes/sandbox-m0-decisions.md` §2 G4）

- 工作区隔离：任务 A 不能写任务 B 的 worktree/任务根；跨任务写/删/rename 必须被拒。
- Git ref 隔离（v1 布局 C）：`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`；每 Attempt 记录 `refs/heads/task/**` 快照，执行期/merge 前检查，非本任务 ref 变化即冻结；**只检测/标记，不阻止 ref 修改**。
- 真机验收还需 OS 级 ACL/受限令牌跨任务写拒绝探针。

### 1.2 已有覆盖（复核后引用）

| 覆盖点 | 已有测试 |
|---|---|
| Resolve 规范化/越界/短名/UNC/ADS/保留设备名/硬链接身份 | `internal/sandbox/resolve_test.go`：`TestResolvePath_RejectsUnsafeForms`、`TestResolvePath_NonexistentAndExisting`、`TestResolvePath_JunctionRealTargetAndAuthorization`、`TestResolvePath_HardLinkSharesIdentity` |
| Forbidden 集 `.git` 指针 deny-write、子树边界、junction 真实目标命中、活跃租约相交 | `internal/sandbox/forbidden_test.go`：`TestForbiddenSet_GitPointerDenyWrite`、`TestForbiddenSet_SubtreeBoundaryAndHardLink`、`TestContainmentPolicy_JunctionRealTargetIntersectsForbidden`、`TestContainmentPolicy_ActiveLeaseIntersection` |
| LeasePlan/TaskFilesystem 租约筛选与 fail-closed | `internal/sandbox/task_fs_test.go`、`task_fs_windows_test.go` |
| 同句柄 FilesystemService 跨租约写拒绝 | `internal/sandbox/fs_service_windows_test.go`、`fs_service_windows_ops_test.go` |
| W2 快照/检测/冻结/审计（M2-6b） | `internal/sandbox/w2_test.go`：`TestW2_SnapshotCoverageAndPolicyDeclaration`、`TestW2_OwnRefChangeAllowedForeignRefChangeFreezes`、`TestW2_NewForeignTaskRefCreatedDetectedAndNewRefIsForeign`、`TestW2_CheckFailureFailClosedAndSnapshotFailure`；`internal/core` 侧接线测试见 `sandbox_events_m2_12_test.go` |
| 宿主写入口统一经 FilesystemService（M3-4/M2-9） | `internal/core/sandbox_worktree_fs_test.go`、`checkpoint_sandbox_test.go`、`hook_settings_sandbox_test.go`、`internal/sandbox/fshelper_service_test.go` |

### 1.3 新增测试（M3-2）

- `internal/sandbox/m3_2_g4_test.go`
  - `TestM32_G4_TaskFilesystemCrossLeaseIsolation`：任务 A 的 `TaskFilesystem` 对他任务路径的写/删在调用服务前返回 `out_of_lease`，服务零调用；本任务路径正常。
  - `TestM32_G4_G9_ContainmentJunctionAncestorAndBoundary`：授权 junction 指向他任务命中 `active_lease_intersection`；未授权 junction 返回 `unauthorized_reparse_point`；祖先 reparse 未授权拒绝、授权后按真实目标与他任务活跃租约/Forbidden 相交拒绝；前缀相似目录 `taskA2` 与 `taskA` 不误判相交。
  - `TestM32_G4_W2RefDetectionOnlyBestEffort`：任务 A 的 W2 守卫快照后改写任务 B ref；测试先断言 ref **实际已改成功**（证明 W2 不阻断），再断言 `Check`/`CheckBeforeMerge` 返回 `w2_foreign_ref_changed` 并冻结，审计为 `tool_best_effort` + `guarantee=not_provided`。
- `internal/sandbox/m3_2_g4_g9_windows_test.go`
  - `TestM32_G4_WindowsCrossTaskWorkspaceIsolation`：真实同句柄 `FilesystemService` + `TaskFilesystem` 下，任务 A 对任务 B 文件覆盖写/新建、删除、跨任务 rename（A→B、B→A）均 `out_of_lease`；直接构造请求（A 租约指向 B）、伪造 B 租约 ID 自报任务 A、Attempt 不匹配均被拒；磁盘内容/文件存在性验证未受影响。

### 1.4 未决 / 残余

- **真实 srt-win 跨任务写拒绝探针（OS ACL/受限令牌）待后续串行真机门**：本票仅在临时目录验证应用层租约/同句柄校验，未执行真实 `srt-win exec`。
- W2 只检测/冻结、不阻断 ref 修改；布局 C 共享 `.git/objects` 篡改、检查到 merge 的 TOCTOU 窗口不在保证内（见 M2-6b 文档与 `DefaultW2Policy().ResidualRisk`）；不得用串行调度或混合模式互斥冒充 W2 证明。

## 2. G8 Git 危险参数不能绕过分类器

### 2.1 Gate 定义（M0-0 G8 / M0-7）

- `-c` / `--git-dir` / `--work-tree` / `-C` / `--exec-path` 的值无法可靠静态白名单 ⇒ 至少 `execute`（L2 人工），绝不 `read`/`edit`；已判 `delete` 保持 `delete`；普通 `git status`/`git fetch` 仍 `read`；未识别形态维持不认识（调用方维持 L2）。

### 2.2 已有覆盖

- `internal/agent/git_kind_test.go`：`TestGitKindFor_GlobalOptionsAreSkipped`、`TestGitKindFor_DangerousGlobalOptionValuesAreNotRead`、`TestGitKindFor_ReadOnly` 等 M0-7 表驱动测试。

### 2.3 发现并修复的漏判

- 问题：`git fetch --upload-pack=<cmd>` / `git fetch --upload-pack <cmd>` 中 `--upload-pack` 是子命令级选项，不是全局选项；`fetch` 基础档位为 `read` 且 `gitDangerousFlags` 未覆盖 fetch 子命令级选项，旧分类器返回 `("read", true)`，可借 `fetch` 免审执行任意 upload-pack 程序。
- 修复：`internal/agent/git_kind.go` 新增 `gitUnsafeSubcommandOptions = {"--upload-pack","--receive-pack","--exec"}` 与 `hasUnsafeGitSubcommandOption(rest)`；在升级判定中与 `unsafeGlobal` 同规则处理：`kind != "delete"` 时升为 `execute`，已 `delete` 保持。不改变其它分档语义。

### 2.4 新增测试（M3-2）

- `internal/agent/git_kind_m3_2_test.go`
  - `TestM32_G8_GitDangerousParamsCannotBypass`：表驱动覆盖 `-c`（含 `-c core.sshCommand=... status/fetch`、贴写 `-ccore.sshCommand=...`）、`--git-dir`、`--work-tree`、`-C`、`--exec-path`（等号/分隔/贴写/组合）、`--upload-pack`/`--receive-pack`/`--exec`（fetch/pull/push/clone）、更高档位保持 `delete`（`reset --hard`/`clean -fd`/`push --force`），以及全局位置危险/未知参数维持 `ok=false`（`--upload-pack` 全局位、`--config-env`、未知 flag），普通只读命令仍 `read`。
  - `TestM32_G8_UploadPackBypassRegression`：钉住 `git fetch --upload-pack=...`/空格形态必须为 `execute`，不得 `read`/`edit`。

### 2.5 状态

- G8 的验收方式为**单测**（impl plan 门表）；新增/既有表驱动测试全部通过，**G8 单测门已覆盖**。未执行真实 `git` 危险参数命令；未放宽任何安全语义。

## 3. G9 junction/reparse 不扩权

### 3.1 Gate 定义（M0-0 G9）

- `Resolve` 拒绝 `..`、8.3 短名、UNC/设备路径、冒号/ADS、Windows 保留设备名；未授权祖先 reparse 拒绝；包含关系按解析后真实目标判断。
- Grant/LeasePlan 与 Forbidden 或他任务活跃租约相交 ⇒ 直接拒绝（含 junction 真实目标）。
- 写授权按真实目标 + 链接路径双校验；junction/8.3/UNC/祖先 reparse 探针（单测 + 真机）。

### 3.2 新增测试（M3-2，Windows，临时目录 `mklink /J`）

`internal/sandbox/m3_2_g4_g9_windows_test.go::TestM32_G9_WindowsJunctionNoEscalation`：

| 子场景 | 断言 |
|---|---|
| `junction_to_other_task` | 未授权 junction → `unauthorized_reparse_point`；显式授权但真实目标在他任务 → 写/删/rename/直接服务请求均 `out_of_lease`；任务 B 文件未变化。 |
| `junction_to_system_dir` | junction 指向 `%SystemRoot%`：授权后写入探针文件 `out_of_lease` 且系统目录无文件；删除 junction 本身也按真实目标 `out_of_lease` 且 junction 保留；未授权 `unauthorized_reparse_point`（不触碰系统文件）。 |
| `ancestor_reparse` | 祖先 junction 未授权 `unauthorized_reparse_point`；授权后 `CanonicalPath` 等于真实目标；ContainmentPolicy 对他任务活跃租约 `active_lease_intersection`、对 Forbidden `forbidden_path`。 |
| `dangling_junction` | 目标目录被删除后的悬空 junction：未授权 `unauthorized_reparse_point`；授权解析失败产生错误；经其写入失败且悬空目标不被重建。 |
| `recreate_revalidates_not_race_proof` | 每次操作重新 `Resolve`/校验句柄；junction 删后重建指向租约内目录，仅当真实目标在租约内且链接仅作中间祖先时放行（直接父目录/目标为 reparse ⇒ `reparse_not_followed`）；重建指回他任务后再次拒绝，B 文件未变。**仅验证逐次重校验，不构成并发 race/TOCTOU 闭合证明**。 |
| `unsafe_forms_case_and_long_path` | 经 TaskFilesystem 覆盖 8.3 短名、UNC（反斜杠/正斜杠）、设备路径、`\?\` 扩展前缀、ADS 冒号、`..` 遍历、保留设备名；租约根小写/目标大写的大小写不敏感包含判定；>260 字符长路径经父句柄逐级创建并写入成功（不使用 `\?\` 前缀）。 |
| `deletetree_with_junction_to_other_task_fails_closed` | 目录树含指向他任务的 junction 时 `DeleteTree` fail-closed（`reparse_not_followed`/`out_of_lease`/`unauthorized_reparse_point` 之一），任务 B 文件未被删除。 |

### 3.3 语义记录（据实现与测试）

- 授权 reparse 链接**不能**作为写目标或直接父目录（`platformOpenExisting`/`NtCreateFile` 以 `FILE_FLAG_OPEN_REPARSE_POINT` 打开，`checkHandleState` 见 `isReparse` 即返回 `reparse_not_followed`）；仅当链接作为中间祖先、解析后真实目标在租约内且句柄最终路径/卷 ID/文件 ID 一致时才放行。
- 悬空 junction 不被当作可创建目标（解析真实祖先失败 fail-closed）。
- 大小写：Windows 路径比较 `pathCompareKey` 小写化，租约包含判定大小写不敏感；长路径：`Resolve` 用「最近存在祖先真实路径 + 规范化后缀」，服务层经父句柄相对创建，支持普通 >260 长路径；`\?\`/`\.\` 显式前缀按 `unc_device_path` 拒绝。

### 3.4 未决 / 残余（不夸大已闭合）

- **真实 srt-win G9 真机探针待后续串行执行**：junction/8.3/UNC/祖先 reparse 的 OS ACL/受限令牌真机行为（含 deny-read 双路径）未在本票执行；srt-win `acl stamp` 双路径与硬链接约束见 `docs/notes/sandbox-m2-11-deny-read-probe.md`、M0 decisions §14.5。
- **junction 删除/重建 race / TOCTOU 已知边界**：本票测试只证明每次 API 调用会重新解析并校验打开句柄（不跟随 reparse + 身份/最终路径校验），未做并发攻击注入，也不承诺检查与句柄操作之间不存在锁外窗口；布局 C 共享对象库/检查到 merge TOCTOU 残余同 M2-6b。
- 硬链接残余风险（多硬链接文件/目录 stamp 的已知边界）不在本票闭合范围，沿用 M2-11 结论。

## 4. 测试执行与结果

```bash
go test ./internal/sandbox -run 'TestM32_|TestResolvePath|TestForbidden|TestContainmentPolicy|TestTaskFilesystem|TestFilesystemService_Windows|TestW2_' -count=1
go test ./internal/agent -run 'TestGitKindFor|TestM32_G8' -count=1
go test ./internal/core -run 'TestMigratePlanDocsOnBranchChangeWithFS|TestChangeIntegrationBranch_SandboxRequiresProvider|TestReapRequirementWorktreesWithFS|TestFeedbackStore_RewindSandbox|TestWriteHookSettingsViaFS|TestWirePermission_Forbidden|TestWirePermission_LeaseCheck' -count=1
```

- 结果摘要（2026-12-16 本机 Windows 11，独立 worktree `m3-2`）：上述三条命令均 `ok`（见提交说明/最终报告）。
- 未运行全量 `go test ./internal/core`（避免长时间/非定向）与任何 e2e/3000 端口测试。

## 5. 当前状态

| 项 | 状态 |
|---|---|
| G8（单测门） | 已覆盖（表驱动通过，含修复 `git fetch --upload-pack` 漏判） |
| G4 应用层隔离 + W2 检测/冻结单测 | 已覆盖并通过（临时目录） |
| G4 真机跨任务写拒绝（srt-win OS ACL/受限令牌） | **待后续串行真机门** |
| G9 本地 junction/reparse 验收 | 已覆盖并通过（临时目录/`mklink /J`） |
| G9 真机探针（srt-win） | **待后续串行真机门** |
| M3-2 整体 | **未关闭**（等串行真机 G4/G9 门执行并记录；W2 ref 仅检测不阻断） |
