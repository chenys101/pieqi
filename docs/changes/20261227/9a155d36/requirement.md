# Requirement · 沙箱预热池 P0：长空闲验证 + 池指标埋点 + 自重启卡死根因

> 章程 `ssdd-8` · 第 2 章（Requirement）· 输入：`intent.md`（I-1～I-5）
> 本章才出现 UserCase 与 AC；AC 用 `### UC-n` / `- **AC-n.m**` 标记，验法块按 `docs/notes/ssdd-chapters.md` 的静态档格式（reach 填 `repo`、probe 填路径、assert 为可解析表达式）。
> 本章不写实现方案、不拆票；验法出处在第 3 章 §4 逐条落实。

## 1. 目标与非目标

**目标**：把预热租约池从「灰度可跑」推进到「有长期证据、有可观测数值、已知卡死场景有根因与修复」，即 I-1 / I-2 / I-3 三项 P0。

**非目标**：P0-4（sandboxd 登录自启）、P0-5（灰度转正/回退判定门）、改 `pool_enabled` 默认灰度配置、claude sdk-bridge 沙箱门禁与外部账号/凭据问题（见 `intent.md` §7）。

**AC 归属**：全部 AC 挂在具体 UC 下（`UC-1` 长空闲验证、`UC-2` 池指标、`UC-3` 自重启卡死、`UC-4` 交付证据与纪律）；不存在游离 AC。

## 2. UserCase

### UC-1 长空闲验证循环

- 角色：验证执行人（工程），观察方为需求评审人。
- 触发 / 前置：运行位灰度配置为 `sandbox.enabled=true, pool_enabled=true, pool_size=1, pool_ttl=10m`，`sandboxd.exe` 在跑；隔离端口与数据目录已备好；本需求任务开启沙箱、走池化路径。
- 主流程：1) 发同键沙箱任务触发池 worker 预置 ready lease；2) 空闲跨过 TTL 触发过期回收；3) 再发同键任务走冷启动；4) 重启并做 startup reconcile 对账；5) 逐项采集断言结果写入证据报告。
- 分支与异常：TTL 未触发回收、池行未归零、persistent roots 未回 6 条、出现孤儿私有根/worktree、FATAL 非 0、doctor 不 healthy —— 任一命中即判该轮 FAIL，保留该轮日志与证据，不静默重跑覆盖；真实 10m 轮与短 TTL 加速轮分别标注。
- 对应诉求：I-1。
- 验收标准：

  - **AC-1.1** 仓库内存在可重复执行、参数可指定布局/TTL/轮次的长空闲验证脚本，且产物不只放在 `.codebuddy-scratch`。

    - 验法：`scripts/verify_pool_long_idle.ps1`
    - reach：`repo`
    - probe：`scripts/verify_pool_long_idle.ps1`
    - assert：`"script exists && params include layout, ttl, rounds"`

  - **AC-1.2** 验证完成 ≥10 轮循环，覆盖 `project_root` 与 `worktree`，≥1～2 轮用真实 `pool_ttl=10m`、其余用短 TTL 加速，每轮四步（预置/过期/冷启动/重启对账）证据齐全。

    - 验法：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - assert：`"rounds >= 10 && realTtlRounds >= 2 && layouts == 2"`

  - **AC-1.3** 每轮断言 `sandbox_leases` 池行归零，且重启对账日志可读。

    - 验法：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - reach：`repo`
    - probe：`internal/store/sqlite/db.go`
    - assert：`"poolRows == 0 && reconcileLogReadable"`

  - **AC-1.4** 每轮断言 srt-win persistent roots 回基线 6 条，且无孤儿私有根/worktree。

    - 验法：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - reach：`repo`
    - probe：`internal/sandbox/shared_roots.go`
    - assert：`"persistentRoots == 6 && orphanRoots == 0 && orphanWorktrees == 0"`

  - **AC-1.5** 每轮断言 0 FATAL 且 doctor healthy。

    - 验法：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - assert：`"fatalCount == 0 && doctorHealthy == true"`

  - **AC-1.6** 仓库内存在证据报告，逐轮给结论与总评，并写明脚本可复现的执行方式。

    - 验法：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - assert：`"report has perRoundVerdict && totalVerdict && reproduceCommand"`

### UC-2 池指标可观测

- 角色：工程 / 运维（读数值），需求评审人（看对比结论）。
- 触发 / 前置：池化路径可用；四个指标口径已统一并写在代码一处；现有日志/指标出口可用。
- 主流程：1) 在链路各处埋点；2) 跑一条池命中任务与一条冷启动任务；3) 从出口读出四指标数值并做对比；4) 定向单测锁口径。
- 分支与异常：某指标起止点缺失（如无 ready lease）时不打点并明确标注，不伪造 0；单位统一为毫秒；口径定义与实现不一致以单测判红。
- 对应诉求：I-2。
- 验收标准：

  - **AC-2.1** 四个指标名在代码中均有实现，且起止点、单位、缺失值语义统一写在一处。

    - 验法：`internal/core/sandbox_pool_metrics.go`
    - reach：`repo`
    - probe：`internal/core/sandbox_pool_metrics.go`
    - assert：`"metrics.length == 4 &&口径 == singleSourceOfTruth"`

  - **AC-2.2** `pool_claim_overhead` 从 ready lease `created_at` 到 claim 完成计时，池命中任务可读出数值。

    - 验法：`internal/core/sandbox_pool_claim.go`
    - reach：`repo`
    - probe：`internal/core/sandbox_pool_claim.go`
    - assert：`"pool_claim_overhead >= 0 && start == created_at && end == claim_done"`

  - **AC-2.3** `repo_lock_wait` 与 `project_slot_wait` 分别记录等仓库锁、等项目并发槽的时长。

    - 验法：`internal/sandbox/repo_session_lock_windows.go`
    - reach：`repo`
    - probe：`internal/sandbox/repo_session_lock_windows.go`
    - assert：`"repo_lock_wait >= 0 && project_slot_wait >= 0"`

  - **AC-2.4** `first_model_request` 记录任务创建/认领到首次模型请求的时长。

    - 验法：`internal/core/task_runner.go`
    - reach：`repo`
    - probe：`internal/core/task_runner.go`
    - assert：`"first_model_request >= 0 && start == task_created_or_claimed && end == first_model_request"`

  - **AC-2.5** 一条池命中任务与一条冷启动任务的指标数值可对比，且数值在现有日志/指标出口可核验。

    - 验法：`docs/notes/sandbox-pool-p0-2-metrics-evidence.md`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-2-metrics-evidence.md`
    - assert：`"hitTask && coldTask && comparableNumbers"`

  - **AC-2.6** 有定向单测覆盖四指标口径，且 `go test` 通过。

    - 验法：`internal/core/sandbox_pool_metrics_test.go`
    - reach：`repo`
    - probe：`internal/core/sandbox_pool_metrics_test.go`
    - assert：`"go test passed"`

### UC-3 自重启卡死根因与修复

- 角色：工程（定位与修复），自愈链上的测试角色（隔离环境复验）。
- 触发 / 前置：构造「池 + 卡死回收行（recycling）」场景；隔离端口 3100 + 独立 `PIEQI_HOME`，不占现网 :3000 与运行位；改前复现记录留存。
- 主流程：1) 复现旧 PID 交接未完成、旧实例占端口的卡死；2) 逐条判四个候选阻塞点（池行回收 / `apply.RevokeTask` / srt-win 慢调用 / restart-ready 超时兜底为何没走回滚）；3) 修复交接阻塞与兜底失效；4) 同场景复验；5) 补回归测试。
- 分支与异常：交接超时仍不 ready → 必须走回滚或明确退路，不得挂死占端口；若改到 `internal/core/selfrestart*.go`，按 AGENTS 纪律请用户资源管理器双击 `restart.bat`，重启前看在途任务，用管理重启端点 GET restart 查 `staged` 回 `false`。
- 对应诉求：I-3。
- 验收标准：

  - **AC-3.1** 存在「池 + recycling 行」自重启卡死的可复现用例（隔离端口/数据目录），并有改前复现记录含旧 PID 占端口现象。

    - 验法：`internal/core/selfrestart_reload_test.go`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-3-restart-hang.md`
    - assert：`"reproCaseExists && preFixRecord && oldPidHoldsPort"`

  - **AC-3.2** 根因报告对四个候选阻塞点逐条给「是/不是根因」结论及依据。

    - 验法：`docs/notes/sandbox-pool-p0-3-restart-hang.md`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-3-restart-hang.md`
    - assert：`"fourCandidatesEachHasVerdictAndEvidence"`

  - **AC-3.3** 修复后同场景自重启完成交接、新实例 ready、端口无旧实例残留。

    - 验法：`docs/notes/sandbox-pool-p0-3-restart-hang.md`
    - reach：`repo`
    - probe：`internal/core/selfrestart.go`
    - assert：`"handoffDone && newInstanceReady && noStalePortOwner"`

  - **AC-3.4** restart-ready 超时未达时走回滚或明确退路，且该兜底行为有回归测试覆盖。

    - 验法：`internal/core/selfrestart_test.go`
    - reach：`repo`
    - probe：`internal/core/selfrestart_test.go`
    - assert：`"timeoutFallback == rollback_or_defined_exit && regressionCover"`

  - **AC-3.5** 回归测试在 `go test` 通过，与 stash 前后基线对比无新失败。

    - 验法：`internal/core/selfrestart_test.go`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-3-restart-hang.md`
    - assert：`"regressionPassed && noNewFailuresVsBaseline"`

### UC-4 交付证据与纪律

- 角色：工程（交付），需求评审人（核验）。
- 触发 / 前置：I-1 / I-2 / I-3 任一交付完成，准备合入需求分支。
- 主流程：1) 归档证据（测试结果 / 真机证据 / 报告）；2) 提交进当前分支；3) 目标分支可检出、别人可 review。
- 分支与异常：提交若被审批拦下就停下等人放行，不跳过；`git push` / `git reset` 及同族破坏性操作须先经用户批准。
- 对应诉求：I-1、I-2、I-3 的共性约束。
- 验收标准：

  - **AC-4.1** 每项交付有可核验证据（测试结果/真机证据/报告），证据路径写入交付说明。

    - 验法：`docs/changes/20261227/9a155d36/tasks.md`
    - reach：`repo`
    - probe：`docs/notes/sandbox-pool-p0-1-long-idle-report.md`
    - assert：`"eachDeliveryHasEvidencePath"`

  - **AC-4.2** 执行遵守 AGENTS 纪律（先提交再编译再重启、`GOTMPDIR=build/.gotmp` 且不传给 `go test`、未用 `git add -A`、未改 `pool_enabled` 默认灰度配置）可核验。

    - 验法：`config.example.yaml`
    - reach：`repo`
    - probe：`config.example.yaml`
    - assert：`"pool_enabled == false && disciplineChecked"`

## 3. 验收标准汇总

| AC | 内容 | 验法类型 |
|---|---|---|
| AC-1.1 | 可重复执行、参数化的长空闲验证脚本入库 | 命令（跑脚本）/ 源码路径 |
| AC-1.2 | ≥10 轮、两布局、真实 10m 与短 TTL 混合、四步证据齐全 | 报告逐轮结论 |
| AC-1.3 | 每轮池行归零 + 重启对账日志可读 | 报告 + 观察点 |
| AC-1.4 | 每轮 persistent roots 6 条、无孤儿私有根/worktree | 报告 + 观察点 |
| AC-1.5 | 每轮 0 FATAL、doctor healthy | 报告 + 观察点 |
| AC-1.6 | 证据报告逐轮结论 + 总评 + 复现方式入库 | 人验（读报告） |
| AC-2.1 | 四指标口径统一、写在一处 | 源码路径 + 单测 |
| AC-2.2 | pool_claim_overhead 起止点与池命中数值 | 单测 + 出口观察 |
| AC-2.3 | repo_lock_wait / project_slot_wait 各自计时 | 单测 + 出口观察 |
| AC-2.4 | first_model_request 起止点计时 | 单测 + 出口观察 |
| AC-2.5 | 池命中与冷启动数值对比可核验 | 报告（真机两条任务） |
| AC-2.6 | 定向单测 go test 通过 | 命令 |
| AC-3.1 | 可复现卡死用例 + 改前复现记录 | 隔离环境复现 |
| AC-3.2 | 四候选阻塞点逐条结论与依据 | 人验（读根因报告） |
| AC-3.3 | 修复后交接完成、新实例 ready、端口无残留 | 隔离环境复现 |
| AC-3.4 | 超时兜底走回滚/明确退路且有回归覆盖 | 命令（定向 go test） |
| AC-3.5 | 回归测试通过与基线对比无新失败 | 命令 + 基线对比 |
| AC-4.1 | 每项交付证据路径写入交付说明 | 人验（读交付说明） |
| AC-4.2 | AGENTS 纪律可核验、灰度默认未改 | 配置观察点 + 提交历史 |

## 4. 追溯矩阵

| 诉求 | UserCase | AC |
|------|----------|----|
| I-1 长空闲验证 | UC-1 | AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-1.6 |
| I-2 四指标埋点 | UC-2 | AC-2.1、AC-2.2、AC-2.3、AC-2.4、AC-2.5、AC-2.6 |
| I-3 自重启卡死根因与修复 | UC-3 | AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-3.5 |
| I-1/I-2/I-3 共性：证据与纪律 | UC-4 | AC-4.1、AC-4.2 |
| I-4 不做 P0-4 | — | — |
| I-5 不做 P0-5 | — | — |

## 5. 口径与约束

- **数据口径**：四个指标单位统一为毫秒，起止点按 `intent.md` §2 与 UC-2 定义写在代码一处；不适用/缺失值不打点并明确标注，不伪造 0。池行归零指 `sandbox_leases` 池行 0；persistent roots 基线 6 条（`D:/code/go/pieqi` 与 `D:/code/go/sta` 各 3 条共享 git 根）。
- **权限**：删除 = L3，永远人工审；工作区外写、`git push`、改基线同属硬边界（ADR-0015 / AGENTS 速查第 7、9 条）。
- **兼容**：不改 `config.example.yaml` 默认（`pool_enabled: false`）、不改运行位灰度配置默认值、不动鉴权与任务状态机语义；claude sdk-bridge 门禁保持。
- **容量/环境**：`pool_size=1`、真实 `pool_ttl=10m` 至少 1～2 轮，其余短 TTL 加速且仍小于 `acp.idle_timeout`(15m)；≥10 轮覆盖两布局；P0-2/P0-3 复现在独立端口 3100 + 独立 `PIEQI_HOME` 的隔离环境，不占现网与运行位。
- **执行纪律**：先提交再编译再重启；`GOTMPDIR=build/.gotmp` 只给构建不传 `go test`；判「新失败」只认 stash 前后基线对比；禁止 `git add -A` / `git add .`；本需求任务开启沙箱、走池化路径。
- **验法出处**：每条 AC 的「命令 / 观察点 / 人验步骤」在第 3 章 §4 逐条给出，第 4 章票的验法从那里摘。

## 6. 评审结论（仅当诉求是评审既有文档）

**不适用**：本需求无「评审既有方案 / 设计 / 规范」的诉求。诉求对象判定见 `intent.md` §1——要动的是代码行为与待新建的验证产物；两份 30machine 报告与工作日志只是现状证据输入，不作为后续实现的基线被评审。故本章不产出逐条结论表，第 3 章也无需改既有方案文档。

## 7. 未定问题承接

`intent.md` §8 的 Q-1～Q-5 在本章按默认值定稿（脚本 `scripts/`、报告 `docs/notes/`、2 轮真实 10m + 8 轮短 TTL、单位 ms、隔离复现）；Q-6（主工作区 52 个未跟踪文件与 1 处未提交改动）与 Q-7（P0-4/P0-5 另行文档接口）仍待用户处理/确认，不构成本章 AC 的前提。
