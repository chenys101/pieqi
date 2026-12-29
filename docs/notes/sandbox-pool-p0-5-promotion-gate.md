# 沙箱预热池 P0-5：灰度转正 / 回退判定门

日期：2026-12-29
状态：判定门已定义；本轮结论＝**PASS（保留 `pool_enabled: true` 为默认候选，灰度参数不变）**。
范围：只定判据与记录结论，不改 `config.example.yaml` 默认值（仍 `pool_enabled: false`），不扩大灰度。

## 1. 判定门（全部满足才可保留 / 转正；任一不满足即回退）

| 门 | 判据 | 本轮证据 | 结论 |
|---|---|---|---|
| G1 长空闲 | ≥10 轮 × `project_root`/`worktree` 两布局；≥1~2 轮真实 `pool_ttl=10m`；20/20 用例 PASS；每轮 `poolRows=0`、`persistentRoots=6`、`orphanRoots/Worktrees/PrivateRoots=0/0/0`、`FATAL=0`、doctor healthy、四步（预置/过期/冷启动/重启对账）齐全 | `docs/notes/sandbox-pool-p0-1-long-idle-report.md`、证据 `docs/notes/sandbox-pool-p0-1-evidence/20261229-reverify-or10/`（20/20 PASS，含 2 个真实 10m；worktree 轮 `orphanSettleSec=11~12s`） | PASS |
| G2 指标可观测 | 四指标（`pool_claim_overhead` / `repo_lock_wait` / `project_slot_wait` / `first_model_request`）口径写在一处；定向单测通过；池命中与冷启动数值可对比、现有日志出口可核验 | `internal/core/sandbox_pool_metrics.go` + `sandbox_pool_metrics_test.go`；`docs/notes/sandbox-pool-p0-2-metrics-evidence.md`：`pool_claim_overhead=32021ms`（池命中）vs 冷启动无数值、`first_model_request=448ms vs 7189ms`、`repo_lock_wait=9362ms/5879ms`、`project_slot_wait=42109ms` | PASS |
| G3 自重启可靠 | 「池 + recycling 行」卡死根因定位并有修复；同场景自重启完成交接（新实例 ready、旧 PID 退出、端口无残留、`staged=false`）；准备超时兜底/回滚有回归测试 | `docs/notes/sandbox-pool-p0-3-restart-hang.md`；`docs/notes/sandbox-pool-p0-2-evidence/restart-phase.json`（新 PID 26520 在 11755ms ready，旧 PID 25528 退出，`:3100` listeners=[26520]）；`TestRestartReady_HandoffPrepTimeoutAbortsAndKeepsServing` 等回归 PASS | PASS |
| G4 运维兜底 | sandboxd 登录自启或启动兜底可恢复（sandboxd 不可达时 pieqi fail-closed 不再需要人工救场） | `docs/notes/sandbox-pool-p0-4-sandboxd-autostart.md`：Startup 项 + `build/ensure-sandboxd.ps1` + preflight/restart/deploy 接线 + 启动提示；实测停 sandboxd 后 ensure 拉起恢复 | PASS |
| G5 收尾与纪律 | 需求验收 19/19 AC green、`open_issues=0`、需求 `done`；灰度默认未改（`config.example.yaml` 仍 `pool_enabled: false`）；无新失败测试 | 需求 `9a155d36` outcome（7 real + 12 human，`missing_evidence=null`，`open_issues=0`）；N5 报告全量测试改前/改后失败集合一致 | PASS |

**一票否决 / 立即回退触发条件**（出现任一即回退 `pool_enabled: false` + 重启）：
- 池路径出现 FATAL / 启动 fail-closed；
- 任一租约残留（`sandbox_leases` 池行不归零）或孤儿私有根/worktree 泄漏；
- 自重启交接超过 60s 未 ready，或旧 PID 占端口；
- doctor 非 healthy；
- 四指标在日志出口缺失/口径漂移。

## 2. 本轮结论（2026-12-29）

- G1~G5 全部 PASS ⇒ **`pool_enabled: true` 保留为默认候选**。
- 灰度参数维持现状：运行位 `pool_enabled: true, pool_size: 1, pool_ttl: 10m`（30 机灰度口径，`docs/notes` 与本文件记录）。
- `config.example.yaml` 默认仍 `pool_enabled: false`：新部署默认关闭，必须显式开启并复跑本判定门。
- 本次不扩大 `pool_size`、不改默认值；扩大灰度前需补：更高并发压测、真实负载观察窗口、重启机器后的登录自启实测。

## 3. 回退操作

1. 运行位 `%USERPROFILE%\.pieqi\bin\config.yaml`（及仓库 `config.yaml`，两者需一致）设 `pool_enabled: false`；
2. 重启服务（`build\restart.bat` 或 `POST /api/admin/restart`）；
3. 确认 `sandbox runtime assembled` 日志 `pool_enabled=false`，池行不再补位；
4. 在本文件记录回退原因与现场证据路径。

## 4. 下次复评

出现以下情况之一重新过门：扩大灰度（pool_size/机器数）、改默认值、升级 srt-win/sandboxd 版本、或触发任一否决项后修复完成。
