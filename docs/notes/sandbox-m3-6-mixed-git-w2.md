# 沙箱 v5 M3-6：混合模式互斥 + 宿主 git 隔离配置 + W2 best_effort 验收

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 基线：`c0d962b`（分支 `m3-6`，独立 worktree `D:/code/go/pieqi-v5-m3-6`）
- 范围：M3-6 验收测试/文档；仅补真实缺口（混合模式互斥缺失、新建 worktree 前卫生检查顺序、任务合入源 taskID 形态收紧）并配回归；未改主工作树、未 push、未重启/操作 pieqi、未写真实 `~/.pieqi`、未跑真实 srt-win/MCP、未绑 3000/未跑 e2e。
- 默认：`sandbox.enabled=false` 仍默认关闭；非沙箱路径行为不变（相关断言见下）。

## 1. 门定义与本票结论

| 验收项 | v5/M0-0 定义 | 本票结论 |
|---|---|---|
| 混合模式互斥 | 仓库进入沙箱模式期间禁止非沙箱任务；不得把串行调度/混合模式互斥当作 W2 证明 | 补上仓库级运行时互斥门（结构化拒绝 `sandbox_mixed_mode_conflict`），测试覆盖对称拒绝/planned 跳过/同模式与异仓放行；非沙箱默认行为不变 |
| 配置默认与门 | `sandbox.enabled` 默认 false；`enabled=true` 加载期告警并强制关闭；`on_failure` 无字段/告警忽略 | 既有实现/测试保持；新增显式 `enabled: false` 无告警回归 |
| 宿主 git 最小硬化（M0-9） | 空 `core.hooksPath`、`-c core.fsmonitor=false`、关闭 maintenance/gc、merge/checkout 隔离 `GIT_CONFIG_GLOBAL/SYSTEM`、refspec 仅 `refs/heads/task/<taskID>` | 复核 + 新增 refspec 表驱动/实际合并拒绝/恶意 global 配置不执行 hooks·filter 行为回归；收紧 `task/-x`、`task/.` 等 taskID 形态 |
| Git 卫生检查（M2-6a） | 三层 config hooksPath/fsmonitor/filter + `.gitattributes`/info attributes filter 引用；进入沙箱前拒绝 | 既有测试复核；新增新建 worktree 前预检调用点（避免 host `git worktree add` 在拒绝前触发 repo 本地 filter.*）；测试覆盖脏体检在 agent Open 前 fail-closed |
| W2 best_effort（M2-6b） | 每 Attempt 快照 `refs/heads/task/**`、执行期/merge 前检查、非本任务 ref 变化冻结；best_effort/no guarantee；布局 C 残余记录 | 既有测试复核；新增 `CheckW2Attempt` 执行期检查冻结 + merge 继续拒绝 + 审计声明/残余风险断言；显式记录工作区改动不在 W2 检测范围 |
| M3-6 是否“全部关闭” | 仅 best_effort 检测可用；布局 D 属 M6 | **不宣称 W2 强保证关闭**：`enforcement=best_effort / guarantee=not_provided`、布局 C 共享 objects/TOCTOU 残余未消；M6 布局 D 未决；周期调度与部分边界见 §7 |

## 2. 混合模式互斥

### 2.1 口径与既有缺口

- 冻结口径（`docs/notes/sandbox-v5-plan.md`、`sandbox-m0-decisions.md` §2 G4）：仓库进入沙箱模式期间禁止非沙箱任务；混合模式互斥只是协调约束，**不**当作 W2 证明。
- 改前状态：只有 `sandbox.enabled=true` 加载期强制关闭（配置门）与 `Task.SandboxMode` 快照/M1-7 传输门；`internal/core` 里没有按仓库检查“沙箱任务 ↔ 非沙箱任务”共存的门。同仓同时运行两类任务会静默放行（真实缺口）。

### 2.2 本次修复（源码）

- 新增 `internal/core/sandbox_mixed.go`：
  - `SandboxMixedModeCode = "sandbox_mixed_mode_conflict"`；`SandboxMixedModeError`（`code/repo_path/task_id/task_mode/conflict_task_id/conflict_mode/conflict_status/detail` + `ReasonCode()/Error()` 结构化文本）。
  - 仓库键：`ProjectPath` 优先、缺省回退 `WorktreePath`，abs+clean；Windows 小写归一。
  - 活跃集合：`pending/running/waiting_input`（空状态按 pending）；`planned/completed/failed/cancelled` 不参与冲突判定。
  - 对称规则：沙箱任务在非沙箱活跃任务存在时拒绝，非沙箱任务在沙箱活跃任务存在时拒绝；同模式、异仓放行；`nil`/无仓库路径 no-op。
  - `TaskRunner.sandboxMixedModeGate` 读取 `store.List()` 快照检查。
- 接线点：
  - `TaskRunner.Start` / `StartRich`：启动前拒绝；普通任务 `failTask` 带结构化错误；planned 保持 `planned` 并日志告警（不静默启动）。
  - `TaskRunner.run` / `runACP`：执行入口再次检查（覆盖直接调用与竞态防御），冲突 `failTask`。
  - `dag_schedule.startPlannedTasks`：新增稳定 skip reason `sandbox_mixed_mode_conflict`；冲突 planned 票留在 planned，待另一模式任务终态后可正常启动。

### 2.3 测试（临时 `t.TempDir()`，不碰真实仓库/服务）

- 新增 `internal/core/sandbox_mixed_test.go`：
  - `TestSandboxMixedMode_CheckTable`：双向活跃冲突、异仓放行、同模式沙箱/非沙箱放行、planned/completed/failed/cancelled 不阻塞、错误码/冲突任务/结构化消息断言。
  - `TestSandboxMixedMode_StartRejectsMixedRepo`：`Start` 双向拒绝，任务明确 `failed` 且 Error 含 `sandbox_mixed_mode_conflict`。
  - `TestSandboxMixedMode_PlannedTaskSkippedNotActivated`：`startPlannedTasks` 返回 `sandbox_mixed_mode_conflict`，不激活 planned、不调用启动回调；冲突任务终态后允许启动。
  - `TestSandboxMixedMode_GateNilSafeAndPlainUnaffected`：nil gate no-op；同仓多个非沙箱任务不被混合门拦截（非沙箱行为不变）。
- 配置侧既有/新增（`internal/config/sandbox_test.go`）：
  - 既有 `TestConfig_SandboxDefaultsOff`（默认 `enabled=false`、`g3c_audit=false`、无 `on_failure`、无 sandbox 告警）、`TestConfig_SandboxEnableGate`、`TestConfig_SandboxOnFailureFallbackWarnsAndIgnored`、`TestConfig_SandboxEnableGateAndOnFailureBothWarnNeverFallback`、`TestConfig_ExampleSandboxSection`、`TestConfig_ExampleHasNoSandboxOnFailure`。
  - 新增 `TestConfig_SandboxExplicitDisabledNoWarn`：显式 `sandbox.enabled: false` 保持关闭且无 sandbox 告警。

## 3. 宿主 git 隔离配置（M0-9 复核）

- 既有实现（`internal/core/host_git.go`）：所有宿主 git 经 `hostGitCommand`：
  - 全程 `-c core.fsmonitor=false -c core.hooksPath=<dataRoot>/git-hooks-empty -c maintenance.auto=false -c gc.auto=0`（hooks 目录真实存在且为空、位于数据根、不落租约/仓库）；
  - `merge`/`checkout` 额外使用临时空 `GIT_CONFIG_GLOBAL`/`GIT_CONFIG_SYSTEM` + `GIT_CONFIG_NOSYSTEM=1` + `-c user.name=pieqi -c user.email=pieqi@localhost`，执行后清理临时目录；
  - `runGit`（`worktree.go`）、`git_diff.go`、`requirement_git.go`、`repo_preflight.go` 统一走该封装；`MergeTaskBranch` source 严格 `refs/heads/task/<taskID>`，`MergeIntegrationBranch` source 仅已持久化 `feature/`/`req/` 短分支。
- 本次收紧：`validateMergeBranchRef` 除前缀/`..`/通配/选项注入外，进一步拒绝 taskID 为 `.`、`..`、以 `-` 开头（与 `taskWorktreeRef` 对齐，拒绝 `task/-x`/`task/.`）。
- 既有测试复核：`internal/core/host_git_m09_test.go`（有效配置/空 hooks 目录、恶意本地 hooksPath/fsmonitor 不执行、merge/checkout 隔离参数与清理、非 task 前缀拒绝、worktree ref 校验、task 源分支白名单）与 `sandbox_git_hygiene_test.go` 的 `TestHostGitIsolatedCheckoutConfig`。
- 新增 `internal/core/host_git_m3_6_test.go`：
  - `TestValidateMergeBranchRef_M3_6Table`：合法仅 `task/t1`、UUID、下划线；拒绝空/`main`/`evil`/`feature/x`/`req/x`/完整 `refs/...`/`task/`/多级/`..`/`.`/`-x`/`--upload-pack=x`/通配 `* ? [ ]`/`~ ^ : @{} .lock`/空格/反斜杠/选项注入/`task/t1 --no-ff`/换行。
  - `TestValidateIntegrationBranchRef_M3_6Table`：仅 `feature/`、`req/` 短本地分支；拒绝完整 refs、任意分支、`task/`、`..`、通配、选项注入。
  - `TestMergeTaskBranch_RejectsDangerousRefspecsNoMerge`：临时真实 git 仓存在 `evil`/`req/target` 等分支，危险 refspec 全拒绝且不把 `evil.txt` 带入目标分支。
  - `TestHostGitIsolation_GlobalConfigHooksAndFiltersIgnored`：临时仓 + 恶意 global 配置（`core.hooksPath` 写标记脚本、`core.fsmonitor`、`filter.evil.clean/smudge/process` required）；宿主 `runGit checkout` 与 `MergeTaskBranch` 均成功且不触发标记脚本、`raw.txt` 内容保持 `raw`；hooks 守卫目录位于数据根且为空。
- 边界/未决：
  - 隔离临时空 global/system 配置仅覆盖 `merge`/`checkout`（M0-9 口径）；仓库本地 `.git/config` 的恶意 `filter.*` 由卫生检查拒绝，混合模式互斥阻止运行期非沙箱任务改写；`git worktree add` 未套用空 global/system，仍可能受宿主 global filter 影响（若目标分支 `.gitattributes` 引用 filter）→ 列入 §7 未决/残余，不宣称完全闭合。

## 4. Git 卫生检查（M2-6a 复核 + 调用点补强）

- 既有实现（`internal/sandbox/git_hygiene.go`）：`CheckGitHygiene/RequireGitHygiene` 读取 system/global/local/worktree 配置：
  - 非空 `core.hooksPath` → `git_hygiene_hooks_path`；
  - `core.fsmonitor` 非 false/0/no/off/空 → `git_hygiene_fsmonitor`；
  - local/worktree 的 `filter.*` 直接拒绝 `git_hygiene_filter_config`；system/global 定义（如 Git for Windows `filter.lfs.*`）仅在被 worktree `.gitattributes` 引用时拒绝并注明来源；
  - worktree 递归 `.gitattributes` 与 `.git/info/attributes` 的 `filter=<name>` 引用 → `git_hygiene_gitattributes_filter`；
  - 配置读取等基础设施错误 fail-closed；非 git 目录只扫 `.gitattributes`。
  - **按现有实现**：不检查未跟踪文件/合并冲突（合并路径另有工作区脏拒绝；未跟踪文件不属卫生检查项，未在本票扩展）。
- 既有测试复核：`internal/sandbox/git_hygiene_test.go`（干净仓库、local hooksPath/fsmonitor/filter、global/system 层、`.gitattributes` 含嵌套、system lfs 未引用不误拒）、`internal/core/sandbox_git_hygiene_test.go`（非沙箱 no-op、沙箱脏仓拒绝并带结构化 `ReasonCode`/`FixHint`、.gitattributes filter）。
- 本次修复与新增测试（`internal/core/sandbox_hygiene.go` + `sandbox_hygiene_m3_6_test.go`）：
  - 缺口：原调用点 `run`/`runACP` 在 `ensureTaskWorktree` 之后才做卫生检查；新建 worktree 时 host `git worktree add` 可能先执行 repo 本地 filter.*。
  - 修复：新增 `checkSandboxGitHygienePreWorktree`，在 `run`/`runACP` 的 `ensureTaskWorktree` 之前对 `ProjectPath` 预检（WorktreePath 为空或尚未存在时）；已有 worktree 由原进入前检查覆盖。原进入前检查保留（覆盖分支 worktree 属性）。
  - `TestCheckSandboxGitHygienePreWorktree`：非沙箱 no-op；沙箱 + 恶意 local hooksPath 预检返回 `*GitHygieneError`/`git_hygiene_hooks_path`；已有 worktree 时跳过预检。
  - `TestSandboxRunACP_HygieneRejectedBeforeAgentOpen`：真实 helper provider + 脏 repo，`runACP` 在 agent Open 前 fail-closed（`fake.openCount()==0`，错误含 `sandbox git hygiene` 与 `git_hygiene_hooks_path`）。
  - `TestSandboxRunACP_PreWorktreeHygieneRejectsBeforeWorktreeCreate`：WorktreePath 为空的新建场景，恶意 repo 在 `git worktree add` 之前被拒，`.worktrees/<id>` 未创建。

## 5. W2 best_effort 检测与冻结（M2-6b 复核）

- 既有声明（`internal/sandbox/w2.go` + 审计）：`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`、`git_layout=C`；审计来源固定 `tool_best_effort`（永不伪装权威 OS 来源），不依赖 reflog。
- 既有行为：`NewW2Guard`/`StartW2Attempt` 在沙箱 Attempt 开始时快照所有 `refs/heads/task/**`（同 Attempt 重入复用、不重拍）；`Check`/`CheckW2Attempt` 执行期检查与 `CheckBeforeMerge` merge 前检查对比快照；非本任务 ref 新增/更新/删除 ⇒ 冻结并返回 `*W2Error`（`w2_foreign_ref_changed`，violations/phase/Frozen/Policy），本任务 ref 变化忽略；检查/枚举失败 fail-closed 冻结；冻结后重试仍拒绝且不重复写 freeze 审计；`MergeTaskBranch` 在 merge 前调用 `CheckW2BeforeMerge`（非沙箱无守卫 no-op）；`EndW2Attempt` 注销守卫。
- 既有测试复核：`internal/sandbox/w2_test.go`（快照覆盖/策略与布局 C 残余、本任务 ref 放行 + 非本任务 ref 冻结、新建/删除/非 task ref 范围、lister 失败 fail-closed/快照失败）、`internal/core/w2_guard_test.go`（`StartW2Attempt` 复用、非沙箱不登记、merge 前冻结阻止合入、审计 best_effort、本任务 ref 变化合入成功）。
- 新增 `internal/core/w2_m3_6_test.go`：
  - `TestW2PeriodicCheck_FreezesAndMergeRejected`：`CheckW2Attempt`（phase=periodic）发现非同任务 ref 变化冻结；重试/`MergeTaskBranch` 继续以冻结 `*W2Error` 拒绝且不产生 `task.txt`；审计恰好一条 `w2_freeze`，`source=tool_best_effort`、`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`、payload `git_layout=C` 且 `residual_risk` 含共享 objects 与 “not a W2 proof”。
  - `TestW2Scope_WorktreeChangeNotFrozenByDesign`：显式记录 W2 只覆盖 `refs/heads/task/**`；本任务工作区脏文件/未跟踪文件不触发冻结（工作区隔离由 OS ACL 承担，见 G4/M3-2；W2 不是工作区快照）。
- **布局 C 残余风险（不宣称强保证）**：
  - 共享 `.git/objects`：恶意/篡改 loose object/pack 不改变 ref 即可影响其他任务，快照检测不到；
  - 检查通过到 merge 执行存在 TOCTOU 窗口，周期检查不是持续监控；
  - 同仓串行调度与混合模式互斥是协调约束，**不得当作 W2 证明**；
  - 目标布局 D 属 M6（未开始）。

## 6. 测试命令与结果

定向命令（未跑全量/e2e/3000；未设置 `GOTMPDIR` 给 `go test`）：

```bash
cd D:/code/go/pieqi-v5-m3-6
go test ./internal/core ./internal/sandbox ./internal/config -run 'Sandbox|GitHygiene|HostGit|W2|Mixed|ValidateMergeBranchRef|ValidateIntegrationBranchRef|MergeTaskBranch|MergeRequirementBranch|Config_Sandbox' -count=1
```

原始输出：

```text
ok  	pieqi/internal/core	32.385s
ok  	pieqi/internal/sandbox	9.218s
ok  	pieqi/internal/config	2.318s
```

补充 API 沙箱门回归：

```bash
go test ./internal/api -run 'Sandbox' -count=1
```

原始输出：

```text
ok  	pieqi/internal/api	0.922s
```

## 7. 未决与不宣称项

1. **W2 仅 best_effort**：不提供强保证；`guarantee=not_provided`、布局 C 共享 objects 篡改/TOCTOU 残余、串行/互斥不作为证明；M6 布局 D 未决，M3-6 不宣称 W2 强隔离关闭。
2. **执行期周期检查调度**：`CheckW2Attempt`/`W2Guard.Check` API 已实现并由测试覆盖，`MergeTaskBranch` 的 merge 前检查已接线；`TaskRunner` 当前未启动常驻周期 ticker（仅提供检查入口），完整执行期周期调度与对账留后续/M6 验收进一步收口。
3. **工作区变化不在 W2 检测范围**：W2 只快照 `refs/heads/task/**`；worktree 文件隔离由 OS ACL（G4/M3-2 真机/单元探针）承担，本票未把工作区快照加入 W2。
4. **Git 卫生检查范围**：按现有实现只覆盖 hooksPath/fsmonitor/filter/`.gitattributes`；不检查未跟踪文件或合并冲突（冲突/脏工作区由合并前置条件拒绝）。
5. **宿主 git `worktree add` 未隔离 global/system config**：M0-9 仅对 `merge`/`checkout` 隔离；`worktree add` 仍受宿主 global/system config 影响（若目标分支 `.gitattributes` 引用 host global filter，可能在 worktree add 期间触发）。本票已加新建 worktree 前项目仓库卫生预检，但该跨分支残留未在本票关闭。
6. **`sandbox.enabled` 仍默认 false 且加载期强制关闭**：生产沙箱启用门/完整初始化（srt-win、sandbox_leases、provider 接线）按既有票（M5/M3-7）未在本票完成；本票不启用沙箱。
7. **M3-6 结论**：混合模式互斥、宿主 git 隔离（refspec/global 配置）、卫生检查调用点、W2 best_effort 检测/冻结的验收测试与文档已补齐并通过定向测试；因上述 1–5（尤其 W2 仅 best_effort、布局 C 残余、M6 布局 D 未决）不宣称 M3-6 全部门关闭为强保证。

## 8. 变更文件

- 源码：
  - `internal/core/sandbox_mixed.go`（新增：混合模式互斥规则/结构化错误/gate）
  - `internal/core/task_runner.go`（Start/StartRich/run/runACP 接入混合门；run/runACP 新建 worktree 前卫生预检）
  - `internal/core/dag_schedule.go`（planned 调度 skip `sandbox_mixed_mode_conflict`）
  - `internal/core/sandbox_hygiene.go`（新增 `checkSandboxGitHygienePreWorktree`）
  - `internal/core/host_git.go`（`validateMergeBranchRef` 拒绝 `task/.`、`task/-x` 等 taskID）
- 测试：
  - `internal/core/sandbox_mixed_test.go`（新增）
  - `internal/core/host_git_m3_6_test.go`（新增）
  - `internal/core/sandbox_hygiene_m3_6_test.go`（新增）
  - `internal/core/w2_m3_6_test.go`（新增）
  - `internal/config/sandbox_test.go`（新增显式 false 无告警回归）
- 文档：
  - `docs/notes/sandbox-m3-6-mixed-git-w2.md`（本文）