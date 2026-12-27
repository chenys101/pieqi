# Design · 沙箱预热池 P0：长空闲验证 + 池指标埋点 + 自重启卡死根因

> 章程 `ssdd-8` · 第 3 章（Design）· 输入：`requirement.md`（4 个 UC / 19 条 AC）+ 现状代码
> 本章不改需求、不改 AC；§4 逐条覆盖全部 AC，是第 4 章票「验法」列的唯一来源。

## 1. 现状与约束

| 模块 | 现状 | 对本需求的约束 |
|---|---|---|
| `internal/core/sandbox_pool*.go`（provisioner / claim / reconciler / wiring） | 按真实请求组合预置 ready lease；claim 时 taskID=leaseID 并打 `runACP: claimed pooled lease`；启动对账打 `pool startup reconcile` | 池行、认领时刻、对账日志都是现成观测点；指标埋点不得改变 claim 语义与状态机 |
| `internal/store/sqlite/db.go` | `sandbox_leases` 表（含 `created_at`、`state`、`shared` 等，见 `db.go:164` 起） | `pool_claim_overhead` 起点取池行 `created_at`；归零判据 = 池行 0；**不新增列、不做迁移** |
| `internal/sandbox/repo_session_lock*.go`、`internal/core/task_runner.go` | 仓库会话锁、项目并发槽、任务状态机 | `repo_lock_wait` / `project_slot_wait` 在等待前后取时刻；`first_model_request` 起点取任务创建/认领、终点取首次模型请求；不动锁与状态机语义 |
| 现有日志/指标出口 | `logf` / slog 风格的结构化日志（如 `pool startup reconcile {...}`、`runACP: claimed pooled lease`）；`internal/core/requirement_metrics.go` 已确立「口径写在一处，不在界面算」先例 | 四指标接现有出口，不引入新监控栈、不加表、不加端点；单位统一毫秒，缺失值不打点并标注 |
| `internal/core/selfrestart*.go` | 有 restart-ready 握手、超时兜底、`rollbackBinary`、`staged` 状态（管理重启端点 POST restart / GET restart 可查） | P0-3 必须解释「超时兜底为何没走回滚」；改到此目录须按 AGENTS 纪律请用户双击 `restart.bat`，重启前看在途任务 |
| `internal/sandbox/lease_apply.go`、`internal/core/sandbox_pool_reconciler.go`、srt-win | 已修过：无 active 租约历史行跳过 `apply.RevokeTask`、独立 deny holder、共享根 capability ACE 重建后 GrantWrite | 四个候选阻塞点要逐条判「是/不是根因」，不把旧修复当新根因重复做 |
| `config.example.yaml` / 运行位配置 | 模板默认 `pool_enabled: false`；运行位 `pool_enabled=true, pool_size=1, pool_ttl=10m`；TTL 建议小于 `acp.idle_timeout`(15m) | 不改默认值、不把灰度转正写成默认；短 TTL 加速仍受 idle_timeout 约束 |
| 测试与构建纪律 | `go test ./internal/...`；`GOTMPDIR=build/.gotmp` 只给构建；判新失败只认 stash 前后基线对比；先提交再编译再重启 | 所有票的 Done 只到定向单测/组件测；真机/端到端归 test 票在隔离环境做 |

**不能动的**：`pool_enabled` 默认灰度配置、鉴权与任务状态机、claude 的 sdk-bridge 门禁、P0-4 / P0-5 范围、主工作区文件、`config.example.yaml` 默认语义。

**第 2 章评审结论承接**：`requirement.md` §6 判定「评审既有文档」不适用，本章无需改任何既有方案文档；没有「改哪几处」的动作，也不存在影响已有 AC 的改动。若后续发现需求本身有问题，退回第 2 章改 AC，不在本章改。

## 2. 方案候选

### 方案 A 最小增量：结构化日志出口 + 入库验证脚本 + 交接超时隔离（推荐）

- **思路**：四指标在 `internal/core/sandbox_pool_metrics.go` 一处定义口径（起止点、单位 ms、缺失值语义），在链路各点埋计时并写现有结构化日志字段；池命中与冷启动两条任务从日志读出对比数值；验证脚本放 `scripts/verify_pool_long_idle.ps1`（参数：布局 / TTL / 轮次），报告放 `docs/notes/`；P0-3 在隔离环境构造「池 + recycling 行」复现，定位后把交接关键路径上的慢回收与超时兜底隔离，补回归测试。
- **改动面**：`internal/core/sandbox_pool_metrics.go`（新）、`sandbox_pool_claim.go`、`task_runner.go`、`internal/sandbox/repo_session_lock_windows.go`、`internal/core/selfrestart*.go` 与 `sandbox_pool_reconciler.go`（视根因）、对应 `*_test.go`、`scripts/`、`docs/notes/`。
- **代价**：工期最短，改动集中在 Go 后端与新增脚本/报告；不动 store 迁移、不动 API、不动前端。风险在两处：起止点选错会让数值不可比（由单测锁口径）；改 `selfrestart*.go` 后宿主自重启装载不了本次修复（按 AGENTS 纪律请用户双击 `restart.bat`）。
- **风险与缓解**：真实 10m 轮耗时固定 → 2 轮真实 + 8 轮短 TTL；重启打断自身 → 重启前看在途任务、用管理重启端点 GET restart 查 `staged`；测试基线漂移 → 同一套命令 stash 前后各跑一次对比。
- **放弃原因**：无（推荐）。

### 方案 B 独立指标通道：SQLite metrics 表 + 查询端点 + 前端展示

- **思路**：新增 metrics 表与写入/查询链路，把四指标落成可持久化、可页面查看的数值。
- **改动面**：`internal/store/sqlite/db.go`（新表 + 迁移）、`internal/api/router.go` 与新增端点、`web/` 页面与 vitest、`internal/core/` 埋点改造。
- **代价**：工期与风险显著上升（迁移、API 分层、前端口径漂移），维护面扩到三层；与 `DeriveRequirementMetrics` 已有「口径写在一处」先例冲突，容易出现两份口径。
- **风险**：新增表影响 `sandbox_leases` 同库迁移与既有测试；端点改动牵动鉴权分层（AGENTS 安全节）。
- **放弃原因**：需求只要求「接到现有日志/指标出口、能读出数值对比」，不要求持久化与页面；`intent.md` §3 已把「不引入新监控栈」定为有意约束，方案 B 超范围。

### P0-1 / P0-3 的次级取舍（不另立方案，写清选定理由）

- P0-1：脚本参数化 + 入库（A）vs 一次性人工验证只留报告（弃）。后者不满足「可重复执行的验证脚本」诉求，且证据不可复核。
- P0-3：把交接关键路径上的池行回收/`apply.RevokeTask`/srt-win 慢调用做超时隔离并让兜底可达（A）vs 只在旧实例侧加 kill 看门狗（弃）。后者只掩盖症状，无法解释「超时兜底为何没走回滚」，不满足根因定位诉求。

## 3. 选定方案与理由

选**方案 A**。理由：三个 P0 都是「补齐证据与观测、修一个已知缺陷」，不涉及换存储、改协议、动权限模型，没有需要列 2～3 个完整方案的结构性取舍；方案 A 改动面最小、不改灰度默认、不动鉴权与状态机，且四项指标的口径集中在一处，符合项目既有先例。P0-1 与 P0-3 的次级取舍按上节选定：脚本入库参数化、交接关键路径做超时隔离而非加看门狗。

**四个指标口径（定稿）**：

| 指标 | 起点 | 终点 | 单位 | 缺失值 |
|---|---|---|---|---|
| `pool_claim_overhead` | ready lease 池行 `created_at` | claim 完成 | ms | 冷启动无 ready lease → 不打点并标注 |
| `repo_lock_wait` | 开始等仓库会话锁 | 拿到锁 | ms | 未等待 → 不打点 |
| `project_slot_wait` | 开始等项目并发槽 | 拿到槽 | ms | 未等待 → 不打点 |
| `first_model_request` | 任务创建/认领 | 首次模型请求发出 | ms | 未到模型（如审批卡住）→ 不打点并标注 |

口径写在 `internal/core/sandbox_pool_metrics.go` 一处，输出为现有结构化日志字段；单测断言起止点、单位与缺失值语义。不改 `config.example.yaml` 默认，不加开关。

## 4. 每条 AC 的验法

| AC | 怎么验（命令 / 观察点 / 人验步骤） | 在哪验 |
|---|---|---|
| AC-1.1 | 检查 `scripts/verify_pool_long_idle.ps1` 存在、参数含布局/TTL/轮次；`powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -Help` 可打印用法 | 仓库源码 + 本机 PowerShell |
| AC-1.2 | 跑脚本指定 `-Rounds 10 -RealTtlRounds 2 -Layouts project_root,worktree`；读报告逐轮四步（预置/过期/冷启动/重启对账）证据与轮次标注 | 隔离环境 + `docs/notes/sandbox-pool-p0-1-long-idle-report.md` |
| AC-1.3 | 每轮查 `sandbox_leases` 池行计数为 0；日志出现 `pool startup reconcile` 且 kept/recycled/deleted 可读 | 隔离环境 SQLite + 运行日志 |
| AC-1.4 | 每轮查 srt-win persistent roots 为 6 条（两仓各 3 条）、孤儿私有根与 worktree 各 0，写进报告 | 隔离环境 + 报告 |
| AC-1.5 | 每轮统计当日 FATAL 数为 0、doctor healthy 9 checks，写进报告 | 隔离环境 + 运行日志 + 报告 |
| AC-1.6 | 人验读报告：逐轮结论、总评 PASS/FAIL、复现执行命令三节齐全 | `docs/notes/sandbox-pool-p0-1-long-idle-report.md` |
| AC-2.1 | 检查 `sandbox_pool_metrics.go` 四名与口径定义在一处；`go test ./internal/core -run TestPoolMetricsDefinitions` | 源码 + 定向单测 |
| AC-2.2 | 单测造 ready lease 与 claim 完成时刻，断言 `pool_claim_overhead` 起止点与毫秒值；池命中任务日志可读出数值 | `internal/core/sandbox_pool_metrics_test.go` + 隔离任务日志 |
| AC-2.3 | 单测造锁等待与槽等待时长，断言两指标分别取自等待前后时刻；出口字段可核验 | 定向单测 + 隔离任务日志 |
| AC-2.4 | 单测造任务创建/认领到首次模型请求时刻，断言 `first_model_request` 起止点；出口字段可核验 | 定向单测 + 隔离任务日志 |
| AC-2.5 | 隔离环境跑一条池命中与一条冷启动任务，从日志/指标出口抄四指标数值写入对比报告并给结论 | `docs/notes/sandbox-pool-p0-2-metrics-evidence.md` |
| AC-2.6 | `go test ./internal/core -run TestPoolMetrics` 等定向单测（四指标口径各一组）全部通过 | 定向单测 |
| AC-3.1 | 隔离端口 3100 + 独立 `PIEQI_HOME` 构造「池 + recycling 行」复现卡死；留存改前复现记录（旧 PID 占端口现象） | 隔离环境 + `docs/notes/sandbox-pool-p0-3-restart-hang.md` |
| AC-3.2 | 人验读根因报告：四候选（池行回收 / `apply.RevokeTask` / srt-win 慢调用 / restart-ready 超时兜底为何没走回滚）逐条结论 + 依据 | 根因报告 |
| AC-3.3 | 修复后同场景复验：交接完成、新实例 ready、端口无旧实例残留；管理重启端点 GET restart 查 `staged` 回 `false` | 隔离环境 + 运行日志 |
| AC-3.4 | 定向跑 `go test ./internal/core -run TestRestartReady` 与回滚、recycling 交接相关回归用例，断言超时未达走回滚/明确退路 | 回归测试 |
| AC-3.5 | `go test ./internal/...` 与 stash 前后同一套命令基线对比，失败项一致即无新失败 | 基线对比 |
| AC-4.1 | 人验读交付说明：每项交付都列出证据路径（测试结果/真机证据/报告），路径在分支可检出 | `tasks.md` 票验法列 + 分支文件 |
| AC-4.2 | 查 `config.example.yaml` 仍为 `pool_enabled: false`；查提交历史无 `git add -A`、构建产物为 `build/pieqi.new.exe`、先提交再编译再重启顺序可核 | 配置 + 提交历史 + 构建落点 |

## 5. 架构影响

- **模块**：新增 `internal/core/sandbox_pool_metrics.go`（口径与埋点）、`scripts/verify_pool_long_idle.ps1`、`docs/notes/sandbox-pool-p0-*.md` 报告；改 `sandbox_pool_claim.go`、`task_runner.go`、`internal/sandbox/repo_session_lock_windows.go`、`internal/core/selfrestart*.go` 与 `sandbox_pool_reconciler.go`（P0-3 视根因定点）；各模块补 `*_test.go`。
- **接口**：不新增 HTTP 端点、不改请求/响应契约；四指标以现有结构化日志字段输出，字段名即需求给定的四个名字。鉴权分层、任务状态机、ACP agent 清单均不动。
- **数据与迁移**：`sandbox_leases` 不加列、不做迁移；指标不落库；`config.example.yaml` 与运行位配置默认值不变。
- **兼容**：`pool_enabled=false` 冷启动路径行为不变；claude sdk-bridge 门禁不变；已修过的旧坑（deny holder、`apply.RevokeTask` 跳过、capability ACE 重建）保持。
- **回滚**：指标埋点是附加日志字段，去掉即回退；验证脚本与报告是纯新增文件，回退提交即可；自重启修复随二进制回滚（若改到 `selfrestart*.go`，按 AGENTS 纪律请用户资源管理器双击 `restart.bat`，会话内自重启装载不了这次修复）。

## 6. 明确不做

- P0-4（sandboxd 登录自启）、P0-5（灰度转正/回退判定门）；不改 `pool_enabled` 默认灰度配置。
- 不引入新监控栈、不加 metrics 表 / 端点 / 前端（方案 B 已弃）；不改 `config.example.yaml` 默认语义。
- 不改鉴权、任务状态机、ACP agent 清单；不动 claude sdk-bridge 门禁与外部账号/凭据问题。
- 不改任何既有方案文档（第 2 章评审结论不适用）；不在本章改 AC，需求有问题退回第 2 章。
- 规划期不碰代码、不建 worktree、不跑构建、不动主工作区。
