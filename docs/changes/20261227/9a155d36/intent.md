# Intent · 沙箱预热池 P0：长空闲验证 + 池指标埋点 + 自重启卡死根因

> 章程 `ssdd-8` · 第 1 章（Intent）· 需求 id `9a155d36-8a16-4749-a869-23264af5c03a`（分支 `feature/20261227/9a155d36`）
> 输入：需求说明、2026-12-25/26 工作日志、`.codebuddy-scratch/pool-gray-30machine-report.md`、`.codebuddy-scratch/agent-sandbox-pool-verify-30machine.md`、仓库现状（2026-12-27 核实）。
> 本章只对齐诉求：不写 AC、不写 UC、不写技术方案、不拆票。

## 1. 背景与现状

| 事实 | 位置 / 证据 | 后果 |
|---|---|---|
| 预热租约池（Phase 2）灰度可跑：运行位 `config.yaml` 为 `sandbox.enabled=true, pool_enabled=true, pool_size=1, pool_ttl=10m`，`sandboxd.exe` 在跑；仓库模板默认值仍是 `pool_enabled: false` | `config.example.yaml:162`、`internal/config/config.go:638`、灰度报告 | 「灰度可跑」≠「可转正」：缺长空闲验证、缺指标数值、缺一个已知卡死场景的根因 |
| 已验证的只是**秒级命中**：冷启动触发补池 → 池 worker 预置 ready lease → 第二次同键任务认领（`runACP: claimed pooled lease`，taskID=leaseID）→ 重启对账清理 | `pool-gray-30machine-report.md`、`agent-sandbox-pool-verify-30machine.md`、`internal/core/sandbox_pool_claim.go` | 没有跨 TTL 的空闲回收 → 再冷启动的反复循环验证；资源泄漏（池行/私有根/worktree/persistent roots）没有长期证据 |
| 池化已支持 codebuddy / qoder / dsh 的 `project_root` 与 `worktree` 两种布局 | 灰度报告、`sandboxPoolLayoutAllowed`、`provisionOne` | 两种布局的长期行为都需覆盖；claude 因 `sdk-bridge` 门禁返回 `sandbox_unsupported_transport`，不在本需求范围 |
| 四个指标名 `pool_claim_overhead` / `repo_lock_wait` / `project_slot_wait` / `first_model_request` 在仓内 **零命中**（全仓 grep 核实） | 灰度报告「遗留/待裁决」节亦记「代码尚无埋点，本轮未给数值」 | 「池命中比冷启动快多少、慢在哪一段」无法用数字回答，只能靠日志时间戳人肉估；口径也未统一 |
| 12-26 在「池 + 卡死回收行（recycling）」场景自重启卡过一次：旧 PID 20244 交接未完成、旧实例仍占端口，靠 kill + 后台直跑恢复，**未做根因分析** | `pool-gray-30machine-report.md` 遗留节 | 交接关键路径存在未定位的阻塞；`selfrestart.go` 已有 restart-ready 超时兜底与 `rollbackBinary`，但该场景没走回滚，兜底失效原因不明 |
| 清理基线口径：srt-win persistent roots 基线 **6 条**（`D:/code/go/pieqi` 与 `D:/code/go/sta` 各 3 条共享 git 根）；`pool startup reconcile {"kept":0,"recycled":4,"deleted":0}`；doctor healthy 9 checks；今日 FATAL 0 | `agent-sandbox-pool-verify-30machine.md` 清理节 | 长空闲验证的「归零」判据有现成基线可对照 |
| 已修过的相关坑（非本需求重做）：无 Task 记录时按池 lease 解析 transport、独立 deny holder 子进程、无 active 租约历史行跳过 `apply.RevokeTask`（修 stale applied revision 回收卡死）、共享根 capability ACE 重建后重新 GrantWrite | 灰度报告提交表 `23bb919`～`6bd5ff4` | P0-3 定位时要区分「已修」与「仍会卡」的交接阻塞点，避免把旧修复当根因重复做 |

**诉求对象判定**：本需求要动的是**代码行为**（池回收/交接链路、指标埋点）与**待新建的验证产物**（脚本 + 证据报告），不是评审一份已存在的方案/设计/规范。上面两份 30machine 报告与工作日志是**现状证据输入**，不作为「后续实现的基线」被评审，也不冻结成方案；故第 2 章的「评审既有文档逐条结论表」对本需求不适用。规划期不新增、不改名任何既有方案文档。

## 2. 诉求：原话 → 标准表述

| # | 业务原话 | 标准表述 | 业界惯例 | 本项目适配性 |
|---|---|---|---|---|
| I-1 | 「P0-1 长空闲验证（≥10 次）」：每轮走「触发池预置 ready lease → 空闲跨过 TTL 触发过期回收 → 再发同键任务冷启动 → 重启对账」，覆盖 project_root 与 worktree；每轮断言池行归零、persistent roots 回基线 6 条、无孤儿私有根/worktree、0 FATAL、doctor healthy；至少 1~2 轮真实 `pool_ttl=10m`，其余短 TTL 加速；产物是可重复执行的验证脚本/证据报告，放仓库内合适位置 | 把预热租约池的「空闲 TTL 过期回收 → 冷启动 → 重启对账」循环做成 ≥10 轮可重复执行的验证：每轮两种布局各自断言资源归零（池行 0、persistent roots 6、无孤儿私有根/worktree、0 FATAL、doctor healthy）；轮次含真实 10m TTL 与加速短 TTL 两类；脚本与证据报告入库 | 预热池（CI runner pool / microVM pool / Lambda 预置并发）通行做法：空闲 TTL 后确定性回收、启动时 reconcile、泄漏检测（无孤儿资源）、soak/长空闲循环测试作为转正前置 | **有条件做**：条件见 §4；不改 `pool_enabled` 默认灰度配置，产物不能只放 `.codebuddy-scratch`，真机证据 + 报告才算验收 |
| I-2 | 「P0-2 四个指标埋点」：`pool_claim_overhead`（ready lease created_at → claim 完成）、`repo_lock_wait`（等仓库锁）、`project_slot_wait`（等项目并发槽）、`first_model_request`（任务创建/认领 → 首次模型请求）；统一口径、接到现有日志/指标出口，跑一条池命中与一条冷启动任务能读出数值对比，并加单测 | 在任务沙箱链路上新增 4 个时延度量，各自有唯一、写明的起止点与单位；接入现有日志/指标出口（不引入新监控栈）；用「池命中 + 冷启动」两条真实任务产出可对比数值；补定向单测锁口径 | 池化系统按 RED/USE 方法至少观测 claim latency、lock/slot contention、TTFMR；用结构化字段或直方图统一口径，缺失值语义明确 | **有条件做**：条件见 §4；四名零命中属新建埋点而非改名，需先统一口径再落代码 |
| I-3 | 「P0-3 自重启卡死根因与修复」：定位交接阻塞点（池行回收 / `apply.RevokeTask` / srt-win 慢调用 / restart-ready 超时兜底为何没走回滚），构造「池 + recycling 行」场景复现并修复，补回归测试 | 对 12-26「旧 PID 20244 交接未完成、旧实例仍占端口」的自重启卡死做根因定位；构造同场景可复现用例；修复交接阻塞与超时兜底未生效问题；补回归测试防再退化 | 热切换/蓝绿交接通行做法：新实例 ready 握手 + 超时回滚、交接关键路径不含慢外部调用、共享资源由单一 owner 幂等回收、watchdog 明确退出 | **有条件做**：条件见 §4；复现须在隔离环境，改 `selfrestart*.go` 时遵守 AGENTS 自重启纪律 |
| I-4 | 「不做 P0-4（sandboxd 登录自启）」 | 不实现、不设计、不拆票；由用户另行整理文档 | — | **不做**：需求明确排除，用户另行交付 |
| I-5 | 「不做 P0-5（灰度转正/回退判定门）」 | 不实现、不设计、不拆票；由用户另行整理文档 | — | **不做**：需求明确排除，用户另行交付 |

## 3. 业界规范对照

1. **预热池的长空闲与泄漏验证**：行业里预热池转正前的门槛是「soak 测试 + 资源泄漏检测」——跨 TTL 的空闲回收、重启对账、孤儿资源清零要有可重复的自动化循环，且至少一轮用生产 TTL 而非全部加速。我们目前只做过秒级命中与一次性清理（`pool startup reconcile` 一轮），差异属于**没意识到/灰度欠账**，不是有意设计：正因为没验长空闲，才无法回答「池放一夜还干净吗」。
2. **可观测性**：池化系统普遍把「拿到资源要等多久」拆成 claim latency、锁等待、槽位等待、首个请求时延四段，用结构化字段或直方图统一口径，避免前端或人肉按日志时间戳各算一套（本项目 `DeriveRequirementMetrics` 已确立「口径写在一处、不在界面算」的先例）。我们四个指标零命中，差异是**欠账**；但「不引入 Prometheus 全家桶、接现有日志/指标出口」与本项目单机部署定位一致，是**有意约束**。
3. **自重启交接**：业界热切换要求 ready 握手有超时且超时必回滚、旧实例在交接完成前不释放监听、共享状态由单一 owner 幂等回收、交接关键路径不做慢 OS 调用。我们已有 restart-ready 兜底与 `rollbackBinary`，但「池 + recycling 行」场景实际卡死且兜底未生效，差异是**缺陷**，不是有意取舍；根因必须在本需求内闭环，不能留到灰度转正时再赌。

## 4. 适配性结论

- **I-1 有条件做**。条件：① 验证在真实池化路径上跑（`sandbox_enabled=true`、运行位灰度配置、`sandboxd.exe` 在跑），不把 `pool_enabled` 改成默认开启、不改 `config.example.yaml` 默认；② ≥10 轮，两种布局都覆盖，至少 1~2 轮真实 `pool_ttl=10m`，其余用短 TTL 加速；③ 每轮断言清单化、脚本可重复执行，脚本与证据报告入库到仓库内合适位置（不只放 `.codebuddy-scratch`）；④ 遵守 AGENTS：先提交再编译再重启、`GOTMPDIR=build/.gotmp`、判「新失败」只认 stash 前后基线对比；⑤ 验收证据 = 测试/真机证据 + 报告。风险：真实 10m TTL 轮次耗时固定、重启会打断宿主自身，执行期需按在途任务纪律操作。
- **I-2 有条件做**。条件：① 四个起止点与单位先统一口径、写在代码一处（建议毫秒，缺失值不打点或明确标注），口径确定前不落代码；② 接现有日志/指标出口，不新建监控栈、不动鉴权与状态机语义；③ 用一条池命中任务与一条冷启动任务读出数值对比并留证；④ 补定向单测。风险：起止点选错会让数值不可比，故口径属于第 2/3 章须定稿的内容。
- **I-3 有条件做**。条件：① 复现与验证在隔离环境（独立端口如 `PIEQI_SERVER_PORT=3100` + 独立 `PIEQI_HOME`，不占现网 :3000 与运行位）；② 定位须覆盖四个候选阻塞点并给出「是/不是根因」的结论，不把已修过的旧坑当新根因；③ 修复 + 回归测试同批交付；④ 若改到 `internal/core/selfrestart*.go`，按 AGENTS 纪律请用户资源管理器双击 `restart.bat`，重启前看在途任务，用管理重启端点 GET restart 查 `staged` 回 `false`；⑤ 验收证据 = 复现记录 + 回归测试结果。
- **I-4 / I-5 不做**：需求明确排除，由用户另行整理文档；本需求不引用其结论、不为其预留开关或桩。
- 共性适配：本需求任务开启沙箱（`sandbox_enabled=true`），执行时走池化路径；每项交付都要有可核验的验收证据（测试结果 / 真机证据 / 报告）。

## 5. 仓库就绪度

**当前需求 worktree 状态**（2026-12-27 核实）：分支 `feature/20261227/9a155d36`，`git status --short` 为空，干净；文档目录 `docs/changes/20261227/9a155d36/` 原不存在，本章新建。四份规划文档写这里才随需求分支走；**主工作区保持干净，不动它**。

**建需求时自动跑的仓库体检结果**（描述的是主工作区/建需求时状态，须在本章写清「先做什么」，不留到执行期）：

| 体检项 | 结果 | 是否阻塞 | 先做什么 |
|---|---|---|---|
| 52 个未跟踪文件（如 `.codebuddy-scratch/_tmp3000.json`、`_tmp3001.json`、`agent-sandbox-pool-verify-30machine.md`） | 基线可能没提交；合分支时会被脏检查挡 | **阻塞（合并前）** | 由用户在**主工作区**把现有代码/证据提交成基线或按需清理（本规划不动主工作区、不代提交）；至少在交付末期合分支前完成，否则「代码从没进过 git」等于整轮白做 |
| 1 处未提交改动 | 不会带进需求分支 | 不阻塞本分支，合并前需留意 | 用户确认该改动归属；不要在本 worktree 里 `checkout --` / `restore` 丢改动 |
| 仓内旧 `.worktrees/` 目录残留 | 新 worktree 已改到仓库外同级 `<repo>.worktrees`；旧目录会让 project_root 沙箱 ACL 反复处理大目录、进 `git status` 把累计改动算成代码并挡住合并前脏检查 | 警告（可本地修复） | 见下方本地修复命令；本需求 worktree 已无该目录，且仓库 `.gitignore:144` 已忽略 `.worktrees/` |
| 无提交 / 无远端 | 体检未报；本分支已有提交历史 | 不阻塞 | 每章定稿按约定 `git add docs/changes/20261227/9a155d36 && git commit -m "docs(20261227/9a155d36): <章名>"` 提交；禁止 `git add -A` / `git add .` |

**旧 `.worktrees/` 的本地修复命令（只给出，不自己动手改对方 git 配置）**：

```bash
# 1) 先确认没有注册的 worktree 还指向它
git -C d:/code/go/pieqi worktree list
# 2) 清理失效注册
git -C d:/code/go/pieqi worktree prune
# 3) 删除目录（PowerShell，单目录 -LiteralPath，禁止通配 Remove-Item * -Recurse -Force）
#    Remove-Item -LiteralPath 'D:\code\go\pieqi\.worktrees' -Recurse -Force
# 或仅做本地忽略（不改共享 .gitignore）：
#    echo .worktrees/ >> .git/info/exclude
```

结论：**可以承接交付**，但 52 个未跟踪文件的基线归属必须在合分支前由用户处理；本需求自身不改代码、不建 worktree、不跑构建，规划四章都是入库文档产物。

## 6. 术语表

| 业务说法 | 本项目的叫法 | 含义 |
|---|---|---|
| 预热池 / 预热租约池 | `sandbox.pool_enabled`（Phase 2 预热租约池）、`internal/core/sandbox_pool*.go` | 按真实请求组合按需预置待命租约，同键任务可直接认领 |
| ready lease / 池行 | `sandbox_leases` 表中待命池租约行 | `internal/store/sqlite/db.go:164`；归零指池行 0 |
| 认领 | claim（`sandbox_pool_claim.go`，日志 `runACP: claimed pooled lease`，taskID=leaseID） | 同键任务直接复用预置租约，跳过冷启动 |
| 冷启动 | 无池行时的正常沙箱创建链路 | 与池命中构成 I-2 的两条对比任务 |
| TTL / 空闲过期 | `sandbox.pool_ttl`（默认 10m，模板 `config.example.yaml:164`） | 待命 Lease 保留期；配置注释建议小于 `pieqi.acp.idle_timeout`（15m） |
| 重启对账 | startup reconcile（日志 `pool startup reconcile {"kept":…,"recycled":…,"deleted":…}`） | 新实例启动时回收/清理池行 |
| 共享项目根 / persistent roots | srt-win persistent roots | 基线 6 条：`D:/code/go/pieqi` 与 `D:/code/go/sta` 各 3 条共享 git 根 |
| 私有根 / 孤儿私有根 | `home/.{qoder,dsh,cursor,claude}` 等按 agent 授写目录 | 孤儿 = 无 active 租约的历史残留（灰度曾清 16 个） |
| 仓库锁 / 项目并发槽 | `internal/sandbox/repo_session_lock*.go` / 项目并发槽 | 分别对应 `repo_lock_wait`、`project_slot_wait` |
| doctor | sandbox doctor healthy（9 checks） | 沙箱健康检查 |
| 自重启交接 | `internal/core/selfrestart*.go`：restart-ready 握手、`rollbackBinary`、管理重启端点 POST restart / GET restart 的 `staged` | 旧实例退出 → 新实例 ready → 回滚兜底 |
| recycling 行 | 卡死回收行（池行回收卡住的状态） | 12-26 自重启卡死场景的触发条件 |
| 运行位 | `~/.pieqi/bin\`（`config.yaml`、`pieqi.new.exe`） | 灰度配置在这里；仓库内 exe 不当服务跑 |

## 7. 范围

- **做**：
  - I-1 长空闲验证 ≥10 轮（真实 10m TTL 至少 1~2 轮 + 短 TTL 加速），覆盖 `project_root` 与 `worktree`；每轮断言 `sandbox_leases` 池行归零、srt-win persistent roots 回基线 6 条、无孤儿私有根/worktree、0 FATAL、doctor healthy；产出入库的可重复验证脚本与证据报告。
  - I-2 四个指标 `pool_claim_overhead` / `repo_lock_wait` / `project_slot_wait` / `first_model_request`：统一口径、接现有日志/指标出口、池命中与冷启动数值对比、加单测。
  - I-3 自重启卡死根因定位（池行回收 / `apply.RevokeTask` / srt-win 慢调用 / restart-ready 超时兜底为何没走回滚）、构造场景复现、修复、补回归测试。
  - 共性：每项交付附可核验验收证据（测试结果 / 真机证据 / 报告）；本需求任务开启沙箱、走池化路径。
- **明确不做**：
  - P0-4（sandboxd 登录自启）、P0-5（灰度转正/回退判定门）—— 用户另行整理文档。
  - 不改 `pool_enabled` 灰度配置为默认值（模板 `pool_enabled: false` 保持），不改 `config.example.yaml` 默认语义。
  - claude 的 sdk-bridge 沙箱门禁（`sandbox_unsupported_transport`）、切 print transport 的待裁决项；qoder 403 / dsh 无 API key / cursor initialize 超时等外部账号、凭据问题。
  - 不重做已修过的旧坑（独立 deny holder、`apply.RevokeTask` 跳过、共享根 capability ACE 重建等），除非 P0-3 根因定位证明确有残留缺陷。
  - 规划期不碰代码、不建 worktree、不跑构建；不动主工作区。
- **约束**：遵守 `AGENTS.md`（先提交再编译再重启、`GOTMPDIR=build/.gotmp` 在工作区内且只给构建不传 `go test`、判新失败只认 stash 前后基线对比、禁止 `git add -A` / `git add .`、`git push` / `git reset` 须先经用户批准）；提交若被审批拦下就停下等人放行，不跳过。

## 8. 未定问题

| # | 问题 | 我按什么默认值写的 | 什么情况下要改 |
|---|---|---|---|
| Q-1 | P0-1 验证脚本与证据报告落在仓库哪个路径（要求「仓库内合适位置，别只放 .codebuddy-scratch」） | 脚本默认 `scripts/`，证据报告默认 `docs/notes/`，均入库 | 用户指定其他位置，或要求脚本与报告同目录 |
| Q-2 | ≥10 轮中真实 `pool_ttl=10m` 的轮数 | 默认 2 轮真实 10m，其余 8 轮短 TTL 加速；两种布局都覆盖 | 灰度门或用户要求更多真实 TTL 轮次 |
| Q-3 | 加速用的短 TTL 具体值 | 默认由执行期经 `PIEQI_` 前缀覆盖配置设短值，暂定 1m，且仍小于 `acp.idle_timeout`(15m) | 短 TTL 与回收触发/空闲超时约束冲突，或用户指定值 |
| Q-4 | 四个指标的精确口径（起止点、单位、缺失值语义、输出形式） | 默认在第 2/3 章定稿：单位 ms、口径写在代码一处、接现有结构化日志出口、缺失值不打点并标注 | 用户要求直方图/API 暴露/其他单位，或现有出口不满足 |
| Q-5 | P0-3 复现是否允许在隔离环境 | 默认允许且要求隔离（独立端口 3100 + 独立 `PIEQI_HOME`，不占现网 :3000 与运行位） | 必须在运行位复现（会影响现网，需用户明确批准） |
| Q-6 | 52 个未跟踪文件与 1 处未提交改动由谁、何时处理 | 默认由用户在本需求合分支前于主工作区提交为基线或清理；本规划不动主工作区 | 用户要求把其中某些文件纳入本需求分支（需给明确清单） |
| Q-7 | P0-4 / P0-5 另行文档与本需求的接口 | 默认不设依赖，本需求不引用其结论、不预留开关或桩 | 用户后续要求转正判定门依赖本需求的验证证据 |
