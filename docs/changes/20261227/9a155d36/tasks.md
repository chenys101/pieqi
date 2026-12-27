# Split · 沙箱预热池 P0：长空闲验证 + 池指标埋点 + 自重启卡死根因

> 章程 `ssdd-8` · 第 4 章（Split）· 输入：`design.md` + `requirement.md`
> 先拆票再聚合节点；票号 TK-01 起、节点号 N1 起连续编号；`covers_ac` 逐条写 AC-n.m；节点依赖由票的 `depends_on` 推出，不手写。
> 验法全部摘自 `design.md` §4，不另编一套；没有「评审既有文档」类执行票（第 2 章评审结论不适用）。

## 1. 票

| 票 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 四指标口径一处定义、链路埋点并补定向单测 | `internal/core/sandbox_pool_metrics.go`、`internal/core/sandbox_pool_claim.go`、`internal/core/task_runner.go`、`internal/sandbox/repo_session_lock_windows.go`、`internal/core/sandbox_pool_metrics_test.go` | — | AC-2.1、AC-2.2、AC-2.3、AC-2.4、AC-2.6 | `go test ./internal/core -run TestPoolMetrics` 等定向单测通过；检查四名口径（起止点、ms、缺失值）写在一处 |
| **TK-02** | 构造「池 + recycling 行」复现用例、定位四候选阻塞点并修复交接阻塞与超时兜底、补回归测试 | `internal/core/selfrestart*.go`、`internal/core/sandbox_pool_reconciler.go`、`internal/sandbox/lease_apply.go`、`internal/core/selfrestart_test.go`、`docs/notes/sandbox-pool-p0-3-restart-hang.md` | — | AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-3.5 | 隔离端口 3100 + 独立 `PIEQI_HOME` 复现并留存改前记录；`go test ./internal/core -run TestRestartReady` 与回滚、recycling 交接回归用例通过；与 stash 前后基线对比无新失败；根因报告四候选逐条结论 |
| **TK-03** | 落笔参数化长空闲验证脚本与报告模板/使用说明并合入分支 | `scripts/verify_pool_long_idle.ps1`、`docs/notes/sandbox-pool-p0-1-long-idle-report.md` | — | AC-1.1、AC-1.6 | 检查脚本存在且参数含布局/TTL/轮次；`-Help` 可打印用法；报告含逐轮结论、总评、复现方式三节 |
| **TK-04** | 在隔离环境执行 ≥10 轮长空闲验证（2 轮真实 10m + 短 TTL 加速、两布局），逐轮断言并产出报告，逐条给结论与总评 PASS/FAIL | `docs/notes/sandbox-pool-p0-1-long-idle-report.md`、隔离端口 3100 与独立 `PIEQI_HOME` | TK-03 | AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-1.6、AC-4.1 | 跑脚本 `-Rounds 10 -RealTtlRounds 2 -Layouts project_root,worktree`；每轮查池行 0、persistent roots 6、无孤儿私有根/worktree、0 FATAL、doctor healthy、对账日志可读；报告逐轮结论 + 总评 PASS/FAIL |
| **TK-05** | 在隔离环境端到端验收 P0-2 指标对比与 P0-3 自重启交接复验，逐条给结论并写总评 PASS/FAIL | `docs/notes/sandbox-pool-p0-2-metrics-evidence.md`、`docs/notes/sandbox-pool-p0-3-restart-hang.md`、隔离端口 3100 与独立 `PIEQI_HOME` | TK-01、TK-02 | AC-2.5、AC-3.1、AC-3.3、AC-4.1、AC-4.2 | 跑一条池命中与一条冷启动任务从出口读四指标数值对比；同场景复验交接完成/新实例 ready/端口无旧实例残留；管理重启端点 GET restart 查 `staged` 回 `false`；查 `config.example.yaml` 仍为 `pool_enabled: false`、`go test ./internal/...` 与 stash 前后基线对比 |

## 2. 执行节点

| 节点 | 含哪些票 | 为什么合成一个节点 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01 | 四指标口径与埋点同一次改动、同上下文，一次 PR 独立合入；Done 只到定向单测 | `feat(sandbox): P0-2 四指标埋点与单测` | backend |
| **N2** | TK-02 | 复现、根因定位、修复与回归测试是同一处交接链路的一次改动，拆开会出现「修了但没复现」的半票 | `fix(sandbox): P0-3 自重启交接卡死修复与回归` | backend |
| **N3** | TK-03 | 脚本与报告模板/使用说明同为纯新增产物，一次 PR 落笔并合入分支即可 | `chore(sandbox): P0-1 长空闲验证脚本与报告模板` | backend |
| **N4** | TK-04 | 测试票单独成节点，挂功能测纪律与自愈链；隔离环境端到端验收，不写新功能 | `test(sandbox): P0-1 长空闲验证隔离环境端到端验收` | test |
| **N5** | TK-05 | 同一次隔离环境的验收上下文：指标对比与交接复验共用端口/数据目录与报告出口 | `test(sandbox): P0-2 指标对比与 P0-3 交接复验` | test |

## 3. 依赖图

节点间依赖由票的 `depends_on` 推出（TK-04 → TK-03、TK-05 → TK-01/TK-02）：

```mermaid
graph LR
  N3 --> N4
  N1 --> N5
  N2 --> N5
```

- N1 / N2 / N3 无入边，可并行起步。
- N4 只在 N3 之后；N5 在 N1 与 N2 之后；N4 与 N5 之间无边，可并行。
- 无环；每张票只属于一个节点；节点引用票号均存在。

## 4. AC 覆盖矩阵

| AC | 票 | 节点 |
|---|---|---|
| AC-1.1 | TK-03 | N3 |
| AC-1.2 | TK-04 | N4 |
| AC-1.3 | TK-04 | N4 |
| AC-1.4 | TK-04 | N4 |
| AC-1.5 | TK-04 | N4 |
| AC-1.6 | TK-03、TK-04 | N3、N4 |
| AC-2.1 | TK-01 | N1 |
| AC-2.2 | TK-01 | N1 |
| AC-2.3 | TK-01 | N1 |
| AC-2.4 | TK-01 | N1 |
| AC-2.5 | TK-05 | N5 |
| AC-2.6 | TK-01 | N1 |
| AC-3.1 | TK-02、TK-05 | N2、N5 |
| AC-3.2 | TK-02 | N2 |
| AC-3.3 | TK-02、TK-05 | N2、N5 |
| AC-3.4 | TK-02 | N2 |
| AC-3.5 | TK-02 | N2 |
| AC-4.1 | TK-04、TK-05 | N4、N5 |
| AC-4.2 | TK-05 | N5 |

19 条 AC 全部至少被一张票覆盖；票与节点均从上述两张表可检出。

## 5. 执行顺序与并行度

1. **第一波（3 路并行，backend 实现类）**：N1（指标埋点）、N2（自重启修复 + 回归）、N3（验证脚本与报告模板），互不依赖，各自 Done 只到定向单测/组件测，不起服务跑整条链路。
2. **第二波（2 路并行，test 类）**：N4 等 N3，N5 等 N1 与 N2。两张测试票都在隔离端口 3100 + 独立 `PIEQI_HOME` 上做功能测与端到端验收，报告逐条结论并写「总评：PASS / FAIL」；失败由 `role=test` 的自愈链接管（blocker Issue → fix 票 → 重验票）。
3. **纪律**：先提交再编译再重启；`GOTMPDIR=build/.gotmp` 只给构建不传 `go test`；判新失败只认 stash 前后基线对比；真实 10m 轮耗时固定，不与加速轮并跑；改到 `internal/core/selfrestart*.go` 时请用户资源管理器双击 `restart.bat`。
4. **收尾**：证据路径写入交付说明（AC-4.1），合回目标分支 `feature/20261227/9a155d36`，不直接推 main。

## 6. 拆不动的阻断项

| 阻断项 | 卡在哪一章 | 需要谁 / 什么条件 |
|---|---|---|
| 主工作区 52 个未跟踪文件与 1 处未提交改动的基线归属（`intent.md` §5、Q-6） | 第 1 章仓库就绪度；合并前脏检查 | 用户在本需求合分支前于主工作区提交为基线或清理；本规划与执行票都不动主工作区 |
| 若要求 P0-3 在运行位而非隔离环境复现（Q-5） | 第 1 章未定问题 | 需用户明确批准（会影响现网 :3000 与运行位），否则按默认隔离环境执行 |
| 四个指标口径若被改为非毫秒/需 API 暴露（Q-4） | 第 2/3 章 AC 与验法 | 需退回第 2 章改 AC 后同步改第 3、4 章；不默认变更 |
| 改到 `internal/core/selfrestart*.go` 后的自重启装载 | AGENTS 发版纪律（第 1 章约束） | 用户资源管理器双击 `restart.bat`；会话内自重启装载不了这次修复 |
| 提交若被审批拦下 | 每章定稿提交 / 执行票提交 | 停下等人放行，不跳过、不换路径绕过 |
