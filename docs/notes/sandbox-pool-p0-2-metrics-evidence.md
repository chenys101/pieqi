# P0-2 指标对比与 P0-3 自重启交接复验（TK-05 / N5）

> 需求 `9a155d36-8a16-4749-a869-23264af5c03a` · 执行节点 **N5 / TK-05**
> 覆盖 AC：**AC-2.5、AC-3.1、AC-3.3、AC-4.1、AC-4.2**
> 被测提交：`62e4c3b`（需求分支 `feature/20261227/9a155d36`，已含 N1 四指标埋点 `b3c5228`/`43e2bc8` 与 N2 自重启交接修复 `91bec4c`）
> 隔离环境：API 端口 **3100**；独立 `PIEQI_HOME`：`C:\Users\13631\verify-n5\home-metrics`、`C:\Users\13631\verify-n5\home-restart`；隔离测试项目仓 `C:\Users\13631\verify-n5\proj`；隔离运行副本 `C:\Users\13631\verify-n5\bin\pieqi-n5.exe`（由 `build/pieqi.new.exe` copy，sha256 前缀 `3cebc3d4a0f1bd4c`）。全程未触碰现网 `:3000`（PID 18740）与 `~/.pieqi` 运行位。

## 1. 构建与隔离环境（AC-4.2 / AC-4.1 证据）

| 步骤 | 命令 | 结果 |
|---|---|---|
| 前端构建 | `cd web && npm run build` | 退出码 0；`[guard-dist] OK assets=36 bytes=870707 sha256=42f4ed52774559d98b464328c86342ddd4d2a05098ad2e1ca9a2b3c9727a5af0` |
| 后端构建（仅构建带 `GOTMPDIR`） | `GOTMPDIR="$(pwd -W)/build/.gotmp" go build -o build/pieqi.new.exe ./cmd/pieqi` | 退出码 0；产物 `build/pieqi.new.exe` 51772928 字节，sha256 前缀 `3cebc3d4a0f1bd4c` |
| 隔离运行副本 | `cp build/pieqi.new.exe C:/Users/13631/verify-n5/bin/pieqi-n5.exe`（重启阶段另 copy 到 `home-restart/bin/pieqi.new.exe` 作为 staged 产物） | 三者 sha256 前缀一致 `3cebc3d4a0f1bd4c` |
| 隔离配置 | 由 `config.example.yaml` 复制生成，**`pool_enabled` 保持 `false`**；池开关通过隔离进程环境变量 `PIEQI_SANDBOX_POOL_ENABLED=true`、`PIEQI_SANDBOX_POOL_SIZE=1` 开启；端口由 `PIEQI_SERVER_PORT=3100` 覆盖 | `config.example.yaml:162` 仍为 `pool_enabled: false`；`git diff feature/20261227/9a155d36 -- config.example.yaml` 为空 |
| 服务启动 | 隔离副本 + 独立 `PIEQI_HOME` + 独立 config，`PIEQI_SANDBOX_ENABLED=true` | 3100 可访问 `GET /api/tasks` 200；日志 `sandbox runtime assembled {"pool_enabled": true, "pool_size": 1, "doctor_health": "healthy"}` |

> 说明：隔离项目仓为本次新建的干净 git 仓（`C:\Users\13631\verify-n5\proj`，提交 `e6f64b3`），不触碰主工作区/其他项目。两条任务均使用 `agent=codebuddy`、`sandbox_mode=sandbox`、`worktree=false`（`project_root` 布局）；codebuddy 账号返回 `429 Quota exceeded`，任务以 `failed` 终态结束，但模型请求已经发出，因此 `first_model_request` 埋点合法触发，不影响四指标出口数值核验。

## 2. AC-2.5：池命中 vs 冷启动任务四指标数值对比

### 2.1 两条任务

| 任务 | 类型 | taskID | 终态 | 池状态 |
|---|---|---|---|---|
| 冷启动任务 | 首次创建，无 ready lease | `7e8d806a-c152-47e5-bfbd-65a6f34fa87d` | failed（codebuddy 429） | 创建时 `ReadyCount=0` → miss，走冷启动并登记补池需求 |
| 池命中任务 | 池预置完成后同键创建 | `83283507-a9dc-464e-a058-13c0d0f565da` | failed（codebuddy 429） | 认领 ready lease `83283507-a9dc-464e-a058-13c0d0f565da`（`lease_id=task_id`），日志 `runACP: claimed pooled lease ... generation 3` |

池预置证据：`sandbox pool lease ready {"lease":"83283507-a9dc-464e-a058-13c0d0f565da","layout":"project_root","agent":"codebuddy","ttl":"2m0s"}`；DB 快照 `metrics-pool-rows.json` 显示该行 `created_at=2026-12-29T00:40:45.8227808Z`，与 `pool_claim_overhead` 起点一致。

### 2.2 现有日志出口数值（`sandbox pool metric`，单位统一 `ms`）

| 指标 | 池命中任务 `83283507…` | 冷启动任务 `7e8d806a…` | 核验与口径 |
|---|---|---|---|
| `pool_claim_overhead` | **32021 ms**（`{"metric":"pool_claim_overhead","task":"83283507-...","unit":"ms","pool_claim_overhead":32021,"lease":"83283507-..."}`） | **无值**：DEBUG 标注 `sandbox pool metric skipped {"metric":"pool_claim_overhead","task":"","reason":"cold start: no ready lease",...}`（没有指标数值字段，按口径记「不打点」，不填 0） | 起点 ready lease `created_at` → claim CAS 完成；缺失值语义见 `internal/core/sandbox_pool_metrics.go` |
| `repo_lock_wait` | **9362 ms**（`{"metric":"repo_lock_wait","task":"83283507-...","unit":"ms","repo_lock_wait":9362}`，池预置期间与冷启动任务争用仓库会话锁） | 未等待 → 不打点（口径） | 首次争用开始等待 → 拿到锁 |
| `project_slot_wait` | 本阶段两条任务未发生槽排队 → 不打点（口径）；独立并发复验（`max_concurrent_per_project: 1`，同仓同时提交两条任务 `40a8e5b3…` / `4ebc6937…`）中第二条记录 **42109 ms**：`{"metric":"project_slot_wait","task":"4ebc6937-...","unit":"ms","project_slot_wait":42109,"project":"proj"}` | 未等待 → 不打点（口径） | 槽满排队开始 → 拿到槽；同一并发复验还记录 `repo_lock_wait=5879 ms`（task `4ebc6937…`） |
| `first_model_request` | **448 ms** | **7189 ms** | 起点 `task.created_at` → 首次模型请求发出；池命中任务因免去冷启动建会话/物化链路明显更短 |

**对比结论**：池命中任务在现有结构化日志出口有 `pool_claim_overhead=32021 ms`，冷启动任务同指标按缺失值语义仅出 skipped 标注无数值；两任务 `first_model_request` 分别为 448 ms / 7189 ms；`repo_lock_wait`、`project_slot_wait` 在真实争用场景均有数值落日志（未争用按口径不打点）。所有数值均来自现有日志出口 `sandbox pool metric`（`logs/pieqi-2026-12-29.log`），未新增表/端点/前端计算。

**证据文件**：
- `docs/notes/sandbox-pool-p0-2-evidence/metrics-lines.txt`（5 条原始指标行：cold skipped、cold first_model_request、pool provision repo_lock_wait、pool-hit pool_claim_overhead、pool-hit first_model_request）
- `docs/notes/sandbox-pool-p0-2-evidence/home-metrics-service.log`（隔离实例完整服务日志）
- `docs/notes/sandbox-pool-p0-2-evidence/metrics-pool-rows.json`（`sandbox_pool_leases` 池行快照）
- `docs/notes/sandbox-pool-p0-2-evidence/home-restart-service.log`（并发争用 `project_slot_wait=42109`、`repo_lock_wait=5879` 的原始日志）
- `docs/notes/sandbox-pool-p0-2-evidence/restart-phase.json`（步骤记录）

## 3. AC-3.1 / AC-3.3：隔离端口 3100「池 + recycling 行」自重启交接复验

### 3.1 同场景构造（真实状态机，不伪造池行）

- 隔离 `home-restart`：`sandbox.pool_ttl: 20s`、`pieqi.max_concurrent_per_project: 1`；`sandbox.pool_enabled: false` 保持不变，进程环境变量开启池；`home-restart\bin\pieqi.new.exe` 投放 staged 产物（sha256 前缀 `3cebc3d4a0f1bd4c`）。
- 真实预置池 Lease `6f5aaaa0-b7b8-4e87-995f-8efe77718070` 于 `09:07:40.795` 进入 `ready`（`created_at=2026-12-29T01:07:35.8898815Z`，`expires_at=...01:08:00.7940382Z`）。
- 在该 Lease 私有根 `C:\Users\13631\verify-n5\home-restart\sandbox\tasks\6f5aaaa0-...\attempt-1` 内持有 `n5-lock.bin` 文件句柄（不带 `FILE_SHARE_DELETE`），使 TTL 到期后的 `RemoveTaskPrivateRoot`/清理无法完成；轮询 DB 实测池行进入并保持 **`state=recycling`**（`restart-phase.json` step `pool_recycling_row_observed`）。旧实例日志同时记录有界失败：`sandbox pool recycle failed; keep recycling for retry ... sandbox pool cleanup timed out (terminate lease process); lease kept in recycling for retry` 与 `sandbox pool shutdown cleanup failed ... state:"recycling" ... deadline exceeded`（均受 8s 单条回收上限/30s 准备上限约束，未卡死）。

### 3.2 自重启交接实测

| 检查项 | 实测结果 | 证据 |
|---|---|---|
| 重启前管理状态 | `GET /api/admin/restart` → 200 `{"available": true, "staged": true}` | `restart-phase.json` `admin_status_before_restart` |
| 重启前旧实例 | PID `25528` 持有 `:3100`（alive=true） | `before_restart_pid` / netstat |
| 触发重启 | `POST /api/admin/restart` → 202 `{"mode":"swap-and-restart","ok":true,"restarting":true,"swapped":true}`，响应耗时 20 ms | `restart_posted` |
| 交接完成 | 旧实例日志 `self-restart: handoff written, spawning new instance` → `releasing listening port so the new instance can bind {"addr":":3100"}` → `new instance reported ready, exiting old process` | `home-restart-service.log` |
| 新实例 ready | 新 PID `26520`，`GET /api/tasks` 200；从 POST 到新实例可服务 **11755 ms** | `new_instance_ready` |
| 端口无旧实例残留 | `:3100` LISTEN owners=`[26520]`，`old_pid_present=false`；旧 PID `25528` `tasklist` 已不存在（alive=false） | `port_3100_listeners` / `new_instance_ready` |
| 重启后管理状态 | `GET /api/admin/restart` → 200 `{"available": true, "staged": false}`（staged 产物已消费） | `admin_status_after_restart` |
| recycling 行收敛 | 新实例启动对账初次 `failed:1`（私有根被锁，有界不阻塞启动），释放文件锁后池行收敛为 `[]`（0 行） | `pool_rows_after_lock_release` + 日志 `sandbox pool startup reconcile finished with failures` |

隔离实例已在复验后停止（`pieqi-n5` 进程退出，`:3100` 无监听）；现网 `:3000` 仍由原 PID 18740 监听，未受影响。

### 3.3 AC-3.1 可复现用例与改前记录

- 改前复现记录（含旧 PID 占端口现象）：`docs/notes/sandbox-pool-p0-3-restart-hang.md` §2（历史真机记录：旧 PID 20244 交接未完成、旧实例仍占端口，靠 kill + 后台直跑恢复），并给出隔离端口 3100 / 独立数据目录 runbook。
- 可复现回归用例（隔离端口/独立临时数据目录）：`internal/core/selfrestart_test.go` 的 `TestRestartReady_HandoffPrepTimeoutAbortsAndKeepsServing`、`internal/core/sandbox_pool_reconciler_test.go` 的 `TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries`、`TestRestartReady_PoolRecyclingRowHandoffCompletes`。
- 本次复跑命令：`go test ./internal/core -run 'TestRestartReady_HandoffPrepTimeoutAbortsAndKeepsServing|TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries|TestRestartReady_PoolRecyclingRowHandoffCompletes|TestPoolMetricsDefinitions|TestPoolMetrics_PoolClaimOverhead' -count=1 -v` → 退出码 0，5 个用例全 PASS，`ok pieqi/internal/core 3.529s`（输出存 `build/pieqi-n5-targeted-tests.txt`，未入库）。真实隔离端口 3100 同场景复验见 §3.1/§3.2。

## 4. 逐 AC 结论

| AC | 结论 | 证据 |
|---|---|---|
| AC-2.5 | PASS | 隔离端口 3100 跑冷启动任务 `7e8d806a…` 与池命中任务 `83283507…`：现有日志出口 `sandbox pool metric` 读出 `pool_claim_overhead=32021ms`（池命中）vs cold `skipped: cold start: no ready lease`（无数值）、`first_model_request=448ms` vs `7189ms`、`repo_lock_wait=9362ms`；并发复验补 `project_slot_wait=42109ms`、`repo_lock_wait=5879ms`；原始日志与 DB 快照见 `docs/notes/sandbox-pool-p0-2-evidence/{metrics-lines.txt,home-metrics-service.log,metrics-pool-rows.json,home-restart-service.log}` |
| AC-3.1 | PASS | 定向回归 `go test ./internal/core -run TestRestartReady_HandoffPrepTimeoutAbortsAndKeepsServing -count=1 -v` -> PASS 1.21s（同批 `TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries` 0.40s、`TestRestartReady_PoolRecyclingRowHandoffCompletes` 0.89s 均 PASS，命令退出码 0，`ok pieqi/internal/core 3.529s`）；改前记录（旧 PID 20244 占端口）见 `docs/notes/sandbox-pool-p0-3-restart-hang.md` §2；隔离端口 3100 + 独立 `PIEQI_HOME` 实跑「池 Lease `6f5aaaa0…` 进入 recycling 行 → 自重启」见 `docs/notes/sandbox-pool-p0-2-evidence/restart-phase.json` |
| AC-3.3 | PASS | 隔离端口 3100 同场景：`GET /api/admin/restart` 前 staged=true，`POST /api/admin/restart` 202 swap-and-restart；新 PID 26520 在 11755ms ready（`GET /api/tasks` 200），旧 PID 25528 已退出，`:3100` listeners=[26520] old_pid_present=false，重启后 `GET /api/admin/restart` 200 staged=false；日志 `self-restart: new instance reported ready, exiting old process`；证据 `docs/notes/sandbox-pool-p0-2-evidence/restart-phase.json` 与 `home-restart-service.log` |
| AC-4.1 | PASS | 交付证据路径：本报告 `docs/notes/sandbox-pool-p0-2-metrics-evidence.md`；证据目录 `docs/notes/sandbox-pool-p0-2-evidence/`（`metrics-lines.txt`、`home-metrics-service.log`、`metrics-pool-rows.json`、`home-restart-service.log`、`restart-phase.json`）；构建产物 `build/pieqi.new.exe` sha256 前缀 `3cebc3d4a0f1bd4c` 复制到 `C:\Users\13631\verify-n5\bin\pieqi-n5.exe`（隔离运行副本）；定向测试 `build/pieqi-n5-targeted-tests.txt`；全量测试基线 `build/pieqi-n5-gotest-before.txt` / `build/pieqi-n5-gotest-after.txt` |
| AC-4.2 | PASS | 遵守 AGENTS 纪律：构建前 HEAD=`62e4c3b`（被测代码已提交，构建前工作区干净）；`GOTMPDIR=build/.gotmp` 仅用于 `go build`（退出码 0），`go test ./internal/... -count=1` 未带 `GOTMPDIR`；`config.example.yaml:162` 仍 `pool_enabled: false` 且 `git diff feature/20261227/9a155d36 -- config.example.yaml` 为空；`go test ./internal/... -count=1` 改前/改后均退出码 0、`--- FAIL` 数 0/0、失败集合 diff 为空（`IDENTICAL_FAILURE_SET`）；未用 `git add -A`/`git add .`（仅 `git add -- <路径>`）；隔离端口 3100 + 独立 `PIEQI_HOME`，未触碰现网 `:3000`/`~/.pieqi` 运行位，未缩短审批超时/未自动放行 |

**总评：PASS**

## 5. 复现命令摘要

```bash
# 1) 构建（仅构建带 GOTMPDIR；前端先 build）
cd web && npm run build
cd .. && GOTMPDIR="$(pwd -W)/build/.gotmp" go build -o build/pieqi.new.exe ./cmd/pieqi
# 2) 隔离副本与独立数据目录（勿占现网 :3000 / ~/.pieqi）
cp build/pieqi.new.exe C:/Users/13631/verify-n5/bin/pieqi-n5.exe
# 3) 隔离启动（端口 3100；配置由 config.example.yaml 复制且 pool_enabled 保持 false，环境变量开启池）
#    PIEQI_HOME=<独立目录> PIEQI_CONFIG=<独立config> PIEQI_SERVER_PORT=3100 \
#    PIEQI_SANDBOX_ENABLED=true PIEQI_SANDBOX_POOL_ENABLED=true PIEQI_SANDBOX_POOL_SIZE=1
#    <隔离副本>   （脚本 build/n5_restart_phase.py 通过变量拼 URL 调用隔离实例管理端点）
# 4) 指标筛选：日志 logs/pieqi-YYYY-MM-DD.log 中 grep 'sandbox pool metric'
# 5) 回归：go test ./internal/... -count=1（不传 GOTMPDIR）
```

> 备注：`build/` 下驱动脚本与测试原始输出被 `.gitignore` 忽略，未入库；入库证据均在 `docs/notes/`。本次为验收票，无 Go 源码改动。
