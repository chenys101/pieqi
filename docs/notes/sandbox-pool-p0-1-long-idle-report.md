# P0-1 长空闲验证报告（沙箱预热池）

> 需求 `9a155d36` · 票 TK-03 落笔脚本与报告模板/使用说明，票 TK-04 在隔离环境执行 ≥10 轮并回填本报告。
> 对应 AC：AC-1.1、AC-1.6（本票）；AC-1.2～AC-1.5 由 TK-04 执行后在本报告逐轮体现。
> 产物：`scripts/verify_pool_long_idle.ps1`（脚本）、本报告（证据报告模板/使用说明）；均入库，不只放 `.codebuddy-scratch`。
> 当前状态：**NOT RUN（模板）**。TK-04 跑脚本后由脚本按同一三节结构覆写为带逐轮结论与总评 PASS/FAIL 的正式报告。

## 1. 逐轮结论（perRoundVerdict）

参数口径：`-Rounds 10 -RealTtlRounds 2 -Layouts project_root,worktree -RealTtl 10m -ShortTtl 30s`；隔离端口 3100 + 独立 `PIEQI_HOME`。
10 轮中前 2 轮用真实 `pool_ttl=10m`，其余 8 轮用短 TTL 加速（短 TTL 仍 < `pieqi.acp.idle_timeout=15m`）；每轮依次覆盖 `project_root` 与 `worktree` 两个布局，即 20 个（轮次, 布局）用例。

| 轮次 | 布局 | TTL | 预置 | 过期 | 冷启动 | 重启对账 | poolRows | reconcile | roots | orphan(roots/wt/private) | FATAL | doctor | 结论 | 证据目录 |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| — | — | — | NOT RUN（TK-04 执行脚本后逐行填充，失败轮保留日志与证据，不静默重跑覆盖） | | | | | | | | | | | |

每个用例的四步与断言原始证据落在 `docs/notes/sandbox-pool-p0-1-evidence/<runId>/round-NN-<layout>-<ttlTag>/`：

| 文件 | 四步 | 记录内容 |
|---|---|---|
| `provision.json` | 预置 | 同键沙箱任务的 taskID/终态、`sandbox_pool_leases` 出现 `ready` 行 |
| `expiry.json` | 过期 | 跨 TTL 空闲等待时长、`ready` 行被回收后的池行快照 |
| `coldstart.json` | 冷启动 | 再次发同键任务、终态、本轮 `claimed pooled lease` 日志行数为 0 |
| `reconcile.json` | 重启对账 | `POST /api/admin/restart-only` 前后 PID、`sandbox pool startup reconcile` 的 kept/recycled/deleted 行 |
| `assertions.json` | 断言汇总 | 下列六组断言的数值与孤儿清单 |

逐轮断言（任一命中即该轮 FAIL，对应 AC-1.3/1.4/1.5）：

1. `sandbox_pool_leases` 池行计数为 0（只读探针读 `<PIEQI_HOME>/tasks/pieqi.db`，不加列、不做迁移）；
2. 重启对账日志可读：出现 `sandbox pool startup reconcile` 且 kept/recycled/deleted 字段可读；
3. srt-win persistent roots 回基线 **6 条**（`D:/code/go/pieqi` 与 `D:/code/go/sta` 各 3 条共享 git 根），且相对开局基线无新增根；
4. 无孤儿私有根（`<PIEQI_HOME>/sandbox/tasks/*`）与孤儿 worktree（`git worktree list --porcelain` 相对开局基线）；
5. 本轮日志切片 0 条 FATAL；
6. `pieqi sandbox doctor --json` 的 `healthy=true`。

## 2. 总评（totalVerdict）

**总评：NOT RUN（待 TK-04）**。判定规则：20 个用例全部 PASS 才写 PASS；任一 FAIL/INCONCLUSIVE、用例数不足、preflight/runner 报错即写 FAIL，并在本节列出失败轮与证据路径。探针不可用一律记 FAIL，不伪造数值。

与 ADR/需求纪律的一致性由 TK-05 复核（AC-4.2）：`config.example.yaml` 仍为 `pool_enabled: false`、未用 `git add -A`、`GOTMPDIR=build/.gotmp` 只给构建不传给 `go test`、先提交再编译再重启。

## 3. 复现方式（reproduceCommand）

前置：隔离端口 3100 与独立 `PIEQI_HOME`；运行位 `pieqi.exe` 与 `sandboxd.exe` 可用；不触碰现网 `:3000`、`~/.pieqi` 与 `config.example.yaml` 默认值（`pool_enabled: false` 不变，隔离实例通过自身环境 `PIEQI_SANDBOX_POOL_ENABLED=true` 开启）。

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -Rounds 10 -RealTtlRounds 2 -Layouts project_root,worktree -RealTtl 10m -ShortTtl 30s -Port 3100 -PieqiHome "<隔离数据目录>" -ExePath "%USERPROFILE%\.pieqi\bin\pieqi.exe"
```

组件自检（不起服务、不作完成判据）与用法打印：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -Help
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -SelfTest
```

真实 10m 轮耗时固定，不与加速轮并跑；重启前按 AGENTS 纪律看在途任务（`GET /api/tasks` 筛 `running`/`waiting_input`），`POST /api/admin/restart` 不返回，用 `GET /api/admin/restart` 看 `staged` 回 `false`；本脚本用的是 `POST /api/admin/restart-only`（返回 202 且不动二进制）。

## 4. 脚本使用说明

参数（布局 / TTL / 轮次为必需的三类旋钮，其余为隔离环境与超时）：

| 参数 | 默认 | 说明 |
|---|---|---|
| `-Rounds` | 10 | 循环轮数；每轮依次跑 `-Layouts` 的每个布局 |
| `-RealTtlRounds` | 2 | 前 N 轮用 `-RealTtl`，其余用 `-ShortTtl` |
| `-Layouts` | `project_root,worktree` | 逗号分隔的布局清单，只允许这两个值 |
| `-RealTtl` | `10m` | 真实 TTL（`<n>s|m|h`） |
| `-ShortTtl` | `30s` | 加速 TTL，须短于真实 TTL 且 < 15m |
| `-Port` | 3100 | 隔离 API 端口 |
| `-PieqiHome` | `<repo>/build/verify_pool_long_idle/home-<port>` | 隔离数据根，DB 在 `<home>/tasks/pieqi.db`、日志在 `<home>/logs/` |
| `-ConfigPath` | `<EvidenceDir>/config.yaml` | 从 `config.example.yaml` 复制的隔离配置；脚本只改其中的 `pool_ttl` |
| `-ExePath` | `%USERPROFILE%\.pieqi\bin\pieqi.exe` | 运行位二进制；**绝不用** `build/pieqi.new.exe` 当服务 |
| `-RepoRoot` | 仓库根 | 同键任务的 `project_path` |
| `-ReportPath` | 本文件 | 脚本按本章三节结构覆写 |
| `-EvidenceDir` | `docs/notes/sandbox-pool-p0-1-evidence/<runId>` | 每轮 JSON 证据与服务 stdout/stderr |
| `-BaselineRootCount` | 6 | srt-win persistent roots 基线 |
| `-TaskPrompt` | `Reply with OK and stop.` | 同键沙箱任务 prompt |
| `-SrtWin` / `-PythonExe` | 系统路径 / `python` | roots 状态与只读 SQLite 探针 |
| `-ProvisionTimeoutSec` / `-TaskTimeoutSec` / `-RestartTimeoutSec` / `-ExpireMarginSec` / `-PollSec` | 300/600/180/30/2 | 各阶段等待与轮询 |
| `-StopOnFail` | 关 | 打开则首个 FAIL 后停止；默认跑完全部轮次但绝不静默重跑覆盖 |
| `-Help` / `-SelfTest` | — | 打印用法 / 只做组件自检（不启动被测系统） |

四步（每个「轮次, 布局」用例）：① 预置：发同键沙箱任务并等到 `ready` 池行；② 过期：空闲 `pool_ttl + margin` 后等 `ready` 行回收；③ 冷启动：再发同键任务，断言本轮无 `claimed pooled lease`；④ 重启对账：`POST /api/admin/restart-only`，等新 PID 与端口 ready，断言 `sandbox pool startup reconcile` 可读。

退出码：`0` 全 PASS，`1` 有 FAIL/INCONCLUSIVE，`2` preflight/runner 错误。证据目录已存在时脚本报错退出，不覆盖旧证据（对应 UC-1「不静默重跑覆盖」）。

## 5. 本票结论与自检证据（TK-03 / N3）

结论：**TK-03 完成**（AC-1.1、AC-1.6 的脚本与报告/使用说明落笔）。脚本入库且参数含布局/TTL/轮次，`-Help` 可打印用法；报告含逐轮结论、总评、复现方式三节（另含脚本使用说明与结论证据节）。**AC-1.2～AC-1.5 的真机逐轮证据由 TK-04 跑脚本后回填本报告**，本票不起服务、不产出 exe、不改 `config.example.yaml` 默认灰度。

自检证据（组件测，未启动被测系统）：

| 检查 | 命令 / 判据 | 结果 |
|---|---|---|
| 语法 | `[System.Management.Automation.Language.Parser]::ParseFile` | `PARSE_OK` |
| 用法 | `powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -Help` | `EXIT=0`，含 `-Rounds` / `-RealTtl` / `-Layouts` / `reproduction` |
| 组件自检 | 同脚本 `-SelfTest` | `POOL_LONG_IDLE_SELFTEST_OK`，`SELFTEST_SERVICE_STARTED=false`，10 项全 ok |
| 参数反向 | `-Rounds 10 -Layouts bogus` | `PARAM_ERROR=unknown layout`，`EXIT=2`，未起服务 |
| 函数级组件测 | 布局/TTL 解析、参数校验与拒绝、reconcile 日志判读、孤儿差集、SQLite 只读探针（临时 DB）、隔离配置 TTL 改写、报告三节与逐轮表格生成 | 全项 ok；`config.example.yaml` 的 `pool_enabled: false` 未变 |

证据路径：`scripts/verify_pool_long_idle.ps1`、`docs/notes/sandbox-pool-p0-1-long-idle-report.md`（本文件）；TK-04 执行后的逐轮证据落在 `docs/notes/sandbox-pool-p0-1-evidence/<runId>/`。
