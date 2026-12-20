# 沙箱 v5 M6-1：Git 布局 D 决策备忘（仅决策，不改代码、不宣称 W2 强隔离关闭）

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 日期：2026-12-16
- 工作树/分支：`D:\code\go\pieqi-v5-gate-adr`（分支 `gate-adr`，基线 `59f5731`；本地提交，未 push、未打 tag）
- 文档性质：**决策备忘（仅梳理与备选，不改代码/测试/配置，不实施布局 D，不宣称 W2 强隔离关闭）**。布局 D 属 M6：M6-1 为「Git 布局 D 设计评审 + ADR/契约更新」，M6-2 为「布局 D 实现与 W2 升级验收」（`docs/notes/sandbox-v5-impl-plan.md`）。本票需要用户先对 §5 决策点拍板，之后另立 M6-1/M6-2 实施票。
- 口径依据：`docs/notes/sandbox-v5-plan.md`（§1 v4→v5、冻结清单「不变式 W1–W3」「Git 授权与卫生」、施工顺序 M6）、`docs/notes/sandbox-v5-impl-plan.md`（M2-6a/6b、M3-6、M6-1/M6-2 与门映射）、`docs/notes/sandbox-m3-6-mixed-git-w2.md`（现状验收与残余）、`docs/notes/sandbox-m0-decisions.md`（§2 G4/W2 口径）、`docs/notes/sandbox-m3-7-gate-status.md`。
- 默认状态不变：`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`；M3-7 仍 **NOT PASSED / 不得签通过**。

## 0. 结论先行

1. **现状不是强隔离**：v1 布局 C 的 W2 是 `enforcement=best_effort / detection=enabled / guarantee=not_provided`；同仓串行调度与混合模式互斥只是协调约束，**不得当成 W2 证明**（`sandbox-v5-plan.md`、`sandbox-m3-6-mixed-git-w2.md` §1/§5/§7）。
2. **布局 C 残余仍未消**：共享 `.git/objects` 篡改无法由 refs 快照发现；检查通过到 merge 执行存在 TOCTOU；`TaskRunner` 无常驻周期 ticker；工作区改动不在 W2 检测范围；Git 卫生检查不覆盖未跟踪文件/合并冲突；宿主 `git worktree add` 未隔离 global/system config（跨分支残留，仅靠新建前卫生预检）。
3. **推荐方向（供拍板）**：M6-1 以 **方案 A（每任务独立 gitdir/refs/对象库，布局 D 主体）+ 方案 B（宿主强制的检查-合并协议与串行合并门）** 为主，**方案 C（fs-helper/租约管控 git 写入）作为纵深防御**，**方案 D（对象图完整性校验/隔离克隆验证，不新增 `Snapshot` 产品能力）作为验收证据**；不选择「维持布局 C + 仅风险接受」作为默认（除非用户明确接受残余并据此调整 M3-7/上线口径）。成本/风险与待用户拍板问题见 §4/§5；**在接受该方向并完成 M6-1/M6-2 前，不宣称 W2 可证明/可声明，沙箱不因此具备上线通过依据**。
4. **本票不修改代码、不实施布局 D、不关闭 W2 残余**；`sandbox-m3-6-mixed-git-w2.md` 的 `best_effort/not_provided` 结论保持有效。

## 1. 计划口径：M6 / 布局 D 的定义

### 1.1 不变式 W2（v5 冻结）

- `docs/notes/sandbox-v5-plan.md`「不变式 W1–W3」：**W2 逻辑任务状态隔离**：v1 用 Git 布局 C，`enforcement=best_effort / detection=enabled / guarantee=not_provided`；同仓仅一个沙箱任务 Git 写阶段，且**仓库进入沙箱模式期间禁止非沙箱任务**；每 Attempt 记录 refs 快照 + 执行期检查 + merge 前检查；非本任务 ref 变化即冻结；**不得把串行当 W2 证明**；**v2 目标布局 D**。
- 施工顺序 M6：「**Git 布局 D（每任务独立 gitdir/refs/对象库策略），按 v2 目标替换布局 C 的 best_effort W2**」；出口条件：「**布局 D 设计评审 + W2 升级为可证明/可声明**」。
- 实施计划票：**M6-1**「Git 布局 D 设计评审 + ADR/契约更新」（依赖 M3-6/M2-6b）；**M6-2**「布局 D 实现与 W2 升级验收」（依赖 M6-1）；验收门映射 M6 出口 =「评审记录 + 真机 git 集成」。
- 边界提醒（避免臆造计划外承诺）：v5 冻结清单明确 `Snapshot` **不做**；`docs/notes/sandbox-m5-0b-contract-spike.md` / M5-1 契约也保持「无 Snapshot」。因此下文方案 D 只讨论「对象图完整性校验 / 隔离克隆验证」，**不引入 Snapshot 产品接口**；若要把任何验证结果产品化，须先走 M6-1 的 ADR/契约评审，不得静默扩大承诺。

### 1.2 Git 授权与卫生口径（现状布局 C）

- 写集（v5 冻结清单「Git 授权与卫生」）：worktree（不含 `.git` 指针）、`.git/worktrees/<id>`、`refs/heads/task` 父目录、`logs/refs/heads/task` 父目录、`.git/objects`、工作文件；**不授** config/hooks/info/req refs/remotes/stash/packed-refs；分支保持 `task/<TaskID>`；关闭 `maintenance.auto/gc.auto`。
- 卫生检查覆盖 system/global/local 的 `core.hooksPath`、`core.fsmonitor`、`filter.*` 及 worktree `.gitattributes` 的 filter 引用；宿主 git 全程 `-c core.fsmonitor=false -c core.hooksPath=<真实空目录>`，merge/checkout 使用隔离 git config（临时空 global/system + 必要身份项）；任一不满足拒绝进入沙箱。
- 布局 C 的写集包含共享 `.git/objects`，这是「对象被篡改但 refs 不变」无法由当前 W2 快照检测的结构性原因；布局 D 的核心就是改变这一共享写面（每任务独立 gitdir/refs/对象库策略）。

## 2. 现状证据、已做缓解与未闭风险

### 2.1 已做缓解（M3-6 / M2-6a / M2-6b，commit `65b70bf`）

- **混合模式互斥**：仓库级运行时门 `sandbox_mixed_mode_conflict`（对称拒绝、planned skip、同模式/异仓放行）；仅协调约束，不是 W2 证明。
- **宿主 git 最小硬化（M0-9）**：`hostGitCommand` 全程 `-c core.fsmonitor=false -c core.hooksPath=<dataRoot>/git-hooks-empty -c maintenance.auto=false -c gc.auto=0`；`merge`/`checkout` 使用临时空 `GIT_CONFIG_GLOBAL/SYSTEM` + `GIT_CONFIG_NOSYSTEM=1` + 必要身份项；`MergeTaskBranch` 源分支严格 `refs/heads/task/<taskID>`（拒绝 `task/.`/`task/-x` 等）；`MergeIntegrationBranch` 源仅 `feature/`/`req/`。
- **Git 卫生检查（M2-6a）**：`CheckGitHygiene/RequireGitHygiene` 读 system/global/local/worktree 配置及 `.gitattributes`/`info/attributes` filter 引用；新增新建 worktree 前预检 `checkSandboxGitHygienePreWorktree`，避免宿主 `git worktree add` 先在脏 repo 触发本地 `filter.*`；`runACP` 在 agent Open 前 fail-closed。
- **W2 best_effort 检测与冻结（M2-6b）**：`W2Guard`/`StartW2Attempt` 快照 `refs/heads/task/**`；`Check`/`CheckW2Attempt` 执行期检查与 `CheckBeforeMerge` merge 前检查；非本任务 ref 新增/更新/删除 → 冻结 `w2_foreign_ref_changed`；冻结后重试仍拒绝、`MergeTaskBranch` 拒绝；审计固定 `source=tool_best_effort`、`enforcement=best_effort`、`detection=enabled`、`guarantee=not_provided`、`git_layout=C`、`residual_risk` 声明共享 objects/“not a W2 proof”。
- **已验收范围**：`sandbox-m3-6-mixed-git-w2.md` §6 定向测试通过；`internal/core`/`internal/sandbox`/`internal/config` 相关测试与 API 沙箱门回归通过；W2 行测试覆盖执行期冻结、merge 前冻结、工作区改动不触发冻结（显式记录范围）。

### 2.2 未闭风险（布局 C / W2 残余，逐项）

| # | 残余 | 现状/证据 | 影响（为何不能称 W2 强隔离） | 与布局 D 的关系 |
|---|---|---|---|---|
| 1 | **共享 `.git/objects` 篡改** | 布局 C 写集含 `.git/objects`；W2 只快照 `refs/heads/task/**`（`sandbox-m3-6-mixed-git-w2.md` §5/§7、`internal/sandbox/w2.go`） | 恶意/篡改 loose object/pack 可不改变 ref 而影响其他任务或被 merge 带入；快照检测看不到 | 布局 D 的核心动因：每任务独立对象库/写隔离 |
| 2 | **W2 仅 best_effort 检测** | `enforcement=best_effort`、`guarantee=not_provided`（v5 冻结清单、W2 审计声明） | 只能检测并冻结，不阻止共享对象被写/被影响；不能承诺强隔离 | 需布局 D + 协议升级才能声明可证明 |
| 3 | **检查到 merge 的 TOCTOU** | `CheckBeforeMerge` 与 `MergeTaskBranch` 之间非原子；周期检查不是持续监控 | 检查通过后、merge 执行前若 ref/对象变化仍可能带入 | B 方案（强制合并门/串行化）可收紧；根因仍需 A 的对象隔离 |
| 4 | **无常驻周期 ticker** | `TaskRunner` 未启动常驻周期检查；仅 API `CheckW2Attempt` + merge 前检查已接线（`sandbox-m3-6-mixed-git-w2.md` §7.2） | 执行期发现延迟，依赖最终 merge 前检查 | 需调度/检查频率与失败处置设计（M6-1 决策） |
| 5 | **工作区改动不在 W2 检测范围** | W2 只覆盖 `refs/heads/task/**`；工作区隔离由 OS ACL（G4/M3-2）承担（§7.3） | W2 不是工作区快照；工作区隔离依赖 ACL 真机门 | 布局 D 不应把 W2 扩成工作区快照；边界需保持清晰 |
| 6 | **Git 卫生检查范围有限** | 不含未跟踪文件/合并冲突（§7.4）；冲突/脏工作区由合并前置条件拒绝 | 并未覆盖所有仓库状态；依赖其他门 | 布局 D 的卫生/对象校验需说明互补关系，不重复承诺 |
| 7 | **宿主 `git worktree add` 未隔离 global/system config** | 仅 `merge`/`checkout` 套用空 global/system；`worktree add` 仍受宿主 global/system 影响（若目标分支 `.gitattributes` 引用 host global filter，可能在 worktree add 期间触发）；M3-6 只加了新建前项目仓库卫生预检，跨分支残留未关闭（§7.5） | 宿主创建 worktree 时仍可能执行宿主配置/filter | 布局 D 设计需决定 `worktree add` 是否一并使用隔离 config；见 §5 D6 |
| 8 | **串行/混合互斥不是 W2 证明** | 仅协调约束；冻结口径明确不得当证明 | 不可用串行/互斥替代状态隔离 | 布局 D 与 W2 升级必须独立于串行策略 |

### 2.3 现状结论

- M3-6 / W2：**partial**；不宣称 W2 强隔离关闭；当前 `sandbox.enabled=false`，生产未启用。
- 本决策备忘新增后，M3-7 仍 **NOT PASSED / 不得签通过**；`docs/notes/sandbox-m3-7-gate-status.md` 同步标注「M6 布局 D 未决（仅决策备忘，未改代码/未实施）」。

## 3. 布局 D 候选方案与权衡

> 说明：以下方案按 v5 计划口径（每任务独立 gitdir/refs/对象库策略、W2 升级为可证明/可声明、M6-1 设计评审 + ADR/契约更新）展开；**不添加计划外承诺**（不新增 Snapshot 产品接口、不把网络/进程可见性纳入 W2、不把工作区快照塞进 W2）；各方案可组合，但均需 M6-1 明确契约、写入集与验收后再进入 M6-2。

| 方案 | 思路/做法 | 能封闭/缓解什么 | 不能封闭什么 | 成本/风险（定性，待 M6-1 量化） |
|---|---|---|---|---|
| **A. 每任务独立 gitdir + 独立对象库（布局 D 主体）** | 每任务/每 Attempt 使用独立 gitdir/refs/对象库（按 plan：「每任务独立 gitdir/refs/对象库策略」；具体用独立 clone、独立 `GIT_DIR`/对象目录或经评审的等价方案由 M6-1 决定）；任务只写自己的对象/refs，宿主以受控 fetch/merge 流程合入集成分支 | 从结构上消除共享 `.git/objects` 被跨任务篡改与 ref 互相影响的写面；让 W2 从「检测 refs 变化」升级为「任务状态天然隔离」；可明确声明对象/refs 边界 | 不自动解决检查到 merge 的宿主侧串行/协议竞态（仍需 B）；不自动解决宿主 global/system config（`worktree add` 需另硬化）；若独立 clone 仍引用共享只读 alternates，需证明只读且不可被任务写，否则残余仍在 | 改动面大：任务启动/Attempt+1/合并/清理/GC、Storage/磁盘与 I/O 随仓库规模增长（具体预算待 M6-1 实测）；与现有 `task/<TaskID>` 分支、worktree 管理面和 ACL/租约写集需同步调整；迁移旧布局 C 任务需策略 |
| **B. 强制检查-合并协议（先检查后 merge 硬化）** | 宿主合并门前强制串行/互斥：合并期间暂停或关停沙箱 Git 写入阶段；在 merge 前紧邻时刻重取 refs/对象指纹（不止周期检查）；任何非本任务 ref/对象不匹配即冻结并拒绝；合并由宿主独占执行 | 缩小或消除检查到 merge 的 TOCTOU 窗口；把「merge 前冻结」变成可执行强制门；可配周期检查/失败告警；不改变当前 best_effort 声明为强保证前仍受其他残余限制 | 单独使用时不阻止任务在合并前直接篡改共享对象（布局 C 根因）；若没有对象隔离，恶意对象仍可能已影响其他任务；无常驻 ticker 的问题需另定调度策略；串行化本身不是 W2 证明 | 中等：改动 `MergeTaskBranch`/W2/调度与失败处置，可能引入合并等待/吞吐影响；需要冻结/解锁/恢复与错误可见性设计；需真机 git 集成测试（并发合并、冻结重试、检查-合并竞争） |
| **C. fs-helper / 租约管控 Git 写入** | 将任务侧 Git 写入（对象/refs/worktree 指针等）统一收口到 Filesystem Service/fs-helper 与 per-Attempt 租约：限制可写路径与单写者；宿主 git 写保持宿主侧独立；任何越界/共享对象直写拒绝并可审计 | 降低绕过审批/租约直接写共享对象的路径；为 A/B 提供纵深防御；可把「谁能写哪个 gitdir/对象库」变成可检查的授权面 | 不是单独完整布局 D：Git 写入文件形态多、性能与协议兼容性需验证；若 A 未隔离共享对象，授权白名单仍可能覆盖共享写入；不解决宿主 global/system config 与 TOCTOU | 中高：fs-helper 协议/路径规则/性能/兼容性（pack、临时文件、rename、原子锁文件等）；需明确 git 自身读写模型与失败回滚；与 M3-4/M2-8 既有 fs-helper 边界复用，不破坏窄协议 |
| **D. 对象图完整性校验 / 隔离克隆验证（非 Snapshot 产品）** | 在 A 的独立对象库基础上，对任务 refs 可达对象做哈希/一致性校验（如 fsck/对象摘要校验）与隔离克隆验证；发现缺失/篡改/异常即拒绝/冻结并给出可复核证据；验收时用隔离克隆重建 merge 结果验证不依赖共享可变状态 | 检测对象层篡改/损坏；为「布局 D 生效」提供可重复的验收证据；与 A/B/C 组合后支撑 W2「可证明/可声明」的测试矩阵 | 在共享对象库（布局 C）上单独做校验只能事后发现，不能阻止已发生的影响；不是产品 `Snapshot`（v5 明确不做 Snapshot），不得据此新增 Snapshot 契约或伪装权威 OS 证据 | 中等：校验耗时/大仓库性能（待 M6-1 量化）；需要明确校验对象范围（可达对象 vs 全部松散/pack）与失败处置；与现有 `git_layout`/`contract` 元数据字段的对齐需 ADR |

### 3.1 组合建议

- 推荐组合：**A（主体隔离）+ B（宿主强制合并门）** 作为布局 D 最小闭环；**C 作为纵深防御**（若评审认为任务侧 git 写入仍可能触及共享路径/需要统一授权面）；**D 作为验收与运行期完整性证据**（范围/频率由 M6-1 决定，避免把校验当产品 Snapshot）。
- 不推荐默认组合：**仅 E（维持布局 C + 风险接受）**——除非用户明确接受「W2 仍 `best_effort/not_provided`、布局 C 残余不闭」并按 §5 D4 重新确认上线/签收口径；不得在文档/对外声明中把 E 写成 W2 已加强。

## 4. 推荐方向、成本/风险与推进顺序

### 4.1 推荐方向（待用户拍板）

- **M6-1（设计评审 + ADR/契约更新）**：以方案 A+B 为核心设计布局 D，明确以下契约点：每个任务/Attempt 的 gitdir、refs、对象库边界与生命周期；宿主合并协议（串行/冻结/指纹时机）；布局 D 与 `LogicalTaskID`/`TaskID`/`Attempt`、`task/<TaskID>` 分支、worktree 管理面、fs-helper/ACL 写集的关系；对象校验/隔离克隆验证口径；旧任务兼容/迁移；`git worktree add` 隔离 config；验收测试矩阵。产出独立 ADR/设计评审记录与契约更新（不静默改冻结口径）。
- **M6-2（实现与 W2 升级验收）**：按 M6-1 实现布局 D；将 W2 从布局 C `best_effort` 升级为可证明/可声明（具体声明措辞与保证边界由 ADR 定）；补真机 git 集成/对抗测试；更新 M3-6/M3-7 证据与残余。
- **过渡期**：在 M6-1/M6-2 完成前，保持布局 C 现状与 `best_effort/not_provided` 声明；不启用 `sandbox.enabled=true` 生产部署；M3-7 不得签通过。

### 4.2 成本与风险（定性摘要）

- **实现/维护复杂度**：A 改动任务 worktree/Attempt/合并/清理/GC 与磁盘布局；与 `LogicalTaskID`/Attempt+1 语义、`TaskStore`/`sandbox_leases` 生命周期、宿主 `MergeTaskBranch` 及 `host_git.go` 隔离封装耦合，需要 M6-1 拆清依赖与阶段（避免大爆炸重构）。
- **资源开销**：独立对象库/克隆会增加磁盘占用与初始/合并 I/O（幅度取决于仓库大小、克隆策略与是否使用本地只读 alternates；**M6-1 须先实测给出数字**，本备忘不编造阈值）。
- **兼容与迁移**：既有 `task/<TaskID>` 分支、worktree 引用、旧布局 C 任务与合并流程需要迁移/冻结策略；布局 D 期间混合新旧布局的仓库行为必须 fail-closed 且在卫生检查/混合门中明确。
- **安全边界**：A 若选本地 alternates/硬链接克隆需证明只读与不可被任务写（否则共享篡改残余回归）；B 的合并等待/冻结可能影响任务吞吐与失败可见性；C 的 Git 文件形态/rename/锁文件需实测，不破坏窄协议/同句柄校验；D 的校验范围/耗时需权衡，不得引入未定义 Snapshot 契约。
- **验收成本**：需真机 git 集成/对抗测试覆盖：跨任务共享对象篡改（布局 D 下应被结构隔离/拒绝）、非本任务 ref 变化冻结、检查-merge TOCTOU 模拟、`git worktree add` 被全局 hooks/filter 影响、Attempt+1 新隔离、清理/GC/reaper、并行/并发合并竞争、失败回滚；并以 M6 出口「评审记录 + 真机 git 集成」为准。

## 5. 需要用户拍板的决策问题

| ID | 决策点 | 选项 | 默认建议 | 影响 |
|---|---|---|---|---|
| **D1** | 布局 D 方案范围 | (a) A+B（主体隔离+强制合并门）；(b) A+B+C（加 fs-helper 管控 git 写入）；(c) C/D 组合但不做独立对象库；(d) 维持布局 C + 显式风险接受（E） | **默认建议 (a)，C 按 M6-1 评审结论追加为纵深；不默认 (d)** | 决定 M6-1/M6-2 工作量、改动面、磁盘/IO 与后续上线依据；选 (d) 则 W2 仍 `best_effort/not_provided`，须明示影响 M3-7 签收 |
| **D2** | 隔离粒度与身份映射 | (a) 按 `TaskID`（每 Attempt 唯一）每任务独立 gitdir/refs/对象库；(b) 按 `LogicalTaskID` 复用/隔离；(c) 其他（需 ADR 论证） | **默认建议 (a)**：与 v5「worktree/分支以 `TaskID` 为键」及跨 Attempt 不继承一致；具体映射写入 M6-1 ADR | 决定 Attempt+1 新隔离、旧 Attempt 清理、合并源分支/refs 生命周期与存储回收 |
| **D3** | 合并协议与谁可写共享仓库 | (a) 宿主独占合并/fetch；任务永远不写共享仓库；合并期间禁止/隔离任务 git 写入（强制门）；(b) 允许受控共享写入（需额外证明） | **默认建议 (a)** | 决定 `MergeTaskBranch`/W2 调度/冻结语义、能否声明 W2 强隔离；影响吞吐与失败恢复设计 |
| **D4** | 布局 D 是否作为生产启用的前置 | (a) 是：布局 D 完成并验收前不得将 `sandbox.enabled=true` 作为生产签收；(b) 否：用户显式接受 W2 残余并按风险接受推进（须记录在案） | **默认建议 (a)** | 决定 M3-7 P1/W2 拦截强度与上线时间表；选 (b) 须在状态文档/签收中明示残余为已接受风险而非已关闭 |
| **D5** | 旧布局 C/旧任务兼容与迁移 | (a) 新任务走布局 D，旧任务只读/冻结或按策略迁移，混合仓库 fail-closed；(b) 提供在线双读迁移（需额外设计）；(c) 忽略旧任务（不推荐） | **默认建议 (a)** | 决定迁移脚本/清理策略、磁盘回收、混合模式门/卫生检查改动与用户升级窗口 |
| **D6** | 宿主 `git worktree add` 隔离 global/system config | (a) 纳入 M6-1 前置修复（与 merge/checkout 同样隔离空 global/system）；(b) 只保留新建前卫生预检、残余显式记录 | **默认建议 (a)**（M3-6 §7.5 跨分支残留不应带入布局 D 验收） | 决定跨分支 global filter 风险的关闭时机与 `host_git.go`/worktree 创建调用点改动范围 |
| **D7** | 「W2 可证明/可声明」的验收标准 | (a) 对抗式真机 git 集成测试 + 对象校验/隔离克隆证据 + ADR 明确保证边界；(b) 仅单测/文档声明（不满足 M6 出口） | **默认建议 (a)**：以 M6-1 评审记录 + M6-2 真机 git 集成为准；未过前保持 `partial/best_effort` | 决定 M6-2 验收门槛、可对用户声明什么保证；避免再次出现「文档声明强隔离但无证据」 |

## 6. 本票边界与红线

- 本票仅新增决策备忘（`docs/notes/sandbox-m6-layout-d-decision.md`）并更新 M3-7 状态/索引/只读状态脚本；**未修改任何生产/测试代码与默认配置**，**未实施布局 D**，**未宣称 W2 强隔离关闭**。
- 本票未触碰主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`；未 push、未打 tag；未重启/停止/杀死 pieqi；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未执行真实 srt-win/MCP/系统变更/提权；`sandbox.enabled=false` 默认保持。
- 后续：用户按 §5 拍板后，另立 M6-1（ADR/设计评审/契约更新）与 M6-2（实现/真机验收）票；在两者完成并通过前，`sandbox-m3-6-mixed-git-w2.md` 的布局 C 残余与 M3-7 NOT PASSED 结论保持有效。
