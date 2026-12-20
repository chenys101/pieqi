# 沙箱 MVP 3.4 遗留清单

> **档 A（lean）口径**：本分支从 main 重建，仅保留沙箱 MVP 本体与直接依赖。
> 已剥离 M0-1/M0-2b/M0-4/M0-5/M0-6/M0-8、需求 merge 拆分与 sandboxd 发布/安装工程化
> （installer/Authenticode/autostart/drill）。鉴权回到 main 内网放行 + 外网 Access/tunnel token；
> **档 A（lean）已知限制（G5 处置，2026-12-20）**：档 A 回到 main 的鉴权模型——管理 API 的本地/内网鉴权保持 main 行为（loopback/LAN 匿名放行，外网 CF Access / tunnel token），不在 main 之外新增任何收口；沙箱 agent 与宿主进程为同一 Windows 用户，HTTP 层无法可靠区分二者。
> `X-Pieqi-Sandbox-Identity` 头方案因生产无注入点、且同用户 agent 可省略该头绕过，属空转防护，已在 LEAN-2 移除（代码/测试/文档同步）。因此「G5 管理 API 隔离」**不在 lean 分支宣称范围**（已知裁剪项），原 v5 冻结清单的 G5 阻断门在档 A 明确不适用。
> 其余沙箱边界（文件写/读隔离、租约/ACL、同仓锁、secret deny、Named Pipe 对端 PPID 链校验、doctor 10/10）不受影响，仍由 srt-win ACL / 受限令牌 / pipe 校验保证。
> 本文历史记录中涉及宿主凭据/hook token/安装器的描述仅作设计追溯，不代表本分支现行行为。


记录日：2026-12-19。以下为计划 3.4 指定遗留项与 0.1–3.3 审计挂账的非阻塞项，不在 MVP 收口范围内关闭。

## 计划 3.4 指定

| 项 | 现状/原因 | 后续建议 |
|---|---|---|
| 8–10 并发压测 | 仅做过 5 并发相关单测/生命周期验证；3.2 未独立重跑 8–10 并发 | 真机多任务并发 + 模型限流/背压压测 |
| Go 宿主真实 ACP SDK 端到端集成 | 当前 ACPAgent 自实现协议/握手；真实 SDK 互操作未做 | 用官方 SDK 客户端做端到端回归 |
| `sandboxd Exec` 替换 transport | 生产直接使用 `internal/sandbox/pipe` Named Pipe；sandboxd 控制面尚未接入 Exec | sandboxd Exec 落地后替换/桥接 transport |
| auth 短期凭据 | 1.4 仍为私有根内宿主 auth 只读副本（随销毁删除） | 短期/可撤销凭据方案 |

## 3.2 计划项中本次未独立重复执行的真机复验

2026-12-19 方案 B 真机探针完成：`initialize → session/new → prompt`、Write/Read 工具、permission 放行、projects/tmp 可写、只读副本写入拒绝、清理后 `srt-win status` 无残留（Bash 工具另一次未留日志迭代通过；只读内容不变为程序断言未日志化）。以下 3.2 计划项未在本次探针中逐项独立重复，沿用此前单测/真机证据（见台账）：

- 多轮复用、取消 settle、TTL/重启孤儿销毁的真机重复验收；
- 项目根与 worktree 两布局 + 需求门真机端到端（含 `worktree=true`）；真实 fs-helper 回调下的 Write/Edit/Read/越界/SecretDeny；
- 5 并发无串线/管道抢占被拒/holder 杀树 exit26/大输出背压；
- 多次真机门后 `srt-win status` 对账与持久 grant 不残留（本次 Option B 探针已核对无残留）。

## 审计挂账（非阻塞）

- 本机无 gcc/CGO，`-race` 无法运行，待具备 cgo 环境补跑（transport 并发/阻塞取消等）。
- `.git` 路径读未拒；`readAllowed` 未筛 grant `Operation`；`Mode/MCP` 未进 `OpenParams`。
- 测试全局 provider 名清理、doctor 直路错误分支覆盖、`hasWriteCapabilitySID` 判据偏宽、`tok.IsElevated` 错误返回 false。
- 2.3 宿主 git 分类表边角（`config` 其余 scope/`tag --list pattern`/`--attr-source`/`--ext-diff`/`--textconv`/`grep -O`）。
- Option B 最终探针日志未包含 Bash 事件行（Bash 工具曾在前一迭代观测通过但未持久化证据）；只读副本「内容未变」仅程序断言未日志化；非法 `UserSID`/宿主 SID 错误分支覆盖略窄；非 Windows 测试依赖注入可移植性；传输配置重复 `EnsurePlaceholders`（幂等）；宿主 SID `uint32` 极端截断。
- `cmd/pieqi` 测试需要 `web/dist` 占位或先构建前端；`.tmp-g3c-optin-run/` 为既有未跟踪目录，未入库/未清理。

## 3.4 清理核验（2026-12-19）

- 已删除临时探针文件（未入库）与 scratch `D:/pieqi/data/.mvp-probe/`（含探针运行目录与日志）；已删除测试用 `web/dist/index.html` 占位。
- `srt-win status`：`persistent_grants.state=none`、`roots=[]`、`profile_grant.state=none`。
- `git status --short` 仅剩既有未跟踪 `.tmp-g3c-optin-run/`。

## 3.5 FIX-D 修复记录与遗留判定（2026-12-19）

- **已修（并发 doctor 超时级联）**：E2E-D 的 8 并发沙箱任务全部死于 `sandbox_doctor_unhealthy / probe_timeout`。取证见 `D:\pieqi-mvp\evidence\fix-d-rootcause.md` 与 `fix-d-report.md`。修复为 doctor 单飞 + `PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT` 接线；不改 `realState.mu`、不缓存失败、不并行化 ACL/srt-win 探针。
- **遗留 / 判定**：
  - `cross_attempt_root`：复用"曾失败过的 repo"创建新 Attempt 时触发。代码事实：`AttemptRegistry.Retire/RetireByTask` 只把身份标记为 retired，根归属 `roots` 永久保留；`ClaimRoot/CheckRoot` 明确拒绝与其他 Attempt（含已退休）根相交。这是防跨 Attempt 根别名绕过的 fail-closed 语义，不是本次并发级联的成因；改动会削弱隔离，故不在本次范围。建议：每次 Attempt 使用全新 repo，或未来另立"已退休 Attempt 根显式回收"的安全设计。
  - `projectSem` 口径：`internal/agent/manager.go` 与 `internal/core/task_runner.go` 按 `projectID`（仓名）取 4 槽信号量，8 个不同 repo 得到 8 个独立信号量，全局 running 可达 8；不存在全局 ≤4 上限。若要全局背压需另设全局闸并重测。
  - 3001 生命周期：由任务内 `Start-Process` 启动的进程位于 agent 进程树内，会被回收（E2E-C/D 多次无 FATAL 消失）。属测试部署方式，非 doctor 修复范围；建议长期用脱离进程树的启动方式。
  - 审计丢弃：并发高峰时 doctor_check 审计行数少于实际调用数（异步 sink 丢弃）；审计只作旁证，任务侧日志/证据为准。

## 3.6 FIX-E 根归属回收（2026-12-20）

- **回查口径**：E2E-D（mvp，HEAD `00e69c8`）把「DELETE A 后同仓 C 成功」记为 PASS，但证据显示 A 在 PID 12388 上认领根；3001 于 16:28:55 无 FATAL 消失，16:34:24 以 PID 16408 重启后，phase2 证据记 `current_3001_pid=16408`，C 于 16:36:42 创建并成功。进程级 `AttemptRegistry` 随重启清零，且启动 Reconcile 只重建**活跃** Attempt 的根（A 已完成），故 C 未看到 A 的根归属——该 PASS 是重启假象，不是锁/根回收语义。E2E-LEAN-D2（PID 15680 全程未重启）C/C2 稳定 `cross_attempt_root` 才是同一进程内的真实语义。
- **修复**：`AttemptRegistry` 根归属新增 `reclaimed` 状态，仅在 `SandboxRuntime.CleanupTask` 确认 revoke/ACL/reap/secret 全部成功后由 `MarkRootsReclaimed` 标记；`ClaimRoot/CheckRoot` 跳过已被回收且请求方为**不同 LogicalTaskID** 的旧根。Attempt+1 继任（同 LogicalTaskID）、仍活跃 Attempt、未确认回收 Attempt 的根继续拒绝，fail-closed 不变。
- **判定**：旧「建议每次 Attempt 用全新 repo」不再是唯一解；显式 DELETE/失败清理后的新逻辑任务可复用同 repo，但需真机复测 D1（本任务不部署/不重启 3001）。

## P1 复核结论（FE-IMPL-C，2026-12-19）

需求级沙箱默认值 UI 与 `sandbox_layout` 快照口径复核。以下为**追加**，不删历史。

### sandbox_layout 口径表（file:line 为复核后现状）

| 创建路径 | 位置 | SandboxMode 值 | SandboxLayout 快照 | 说明 |
|---|---|---|---|---|
| 短路径创建（沙箱） | `internal/api/tasks.go:162,170` | `sandboxModeForCreate(sandboxOn)` → `sandbox` | `SandboxLayoutSnapshot(newTask)`；沙箱+项目根→`project_root`；`worktree:true`→`worktree`（WorktreePath 预建留空） | 创建时快照，`allowMissingWorktree=true` |
| 短路径创建（非沙箱） | `internal/api/tasks.go:162,170` | `""`（NormalizeSandboxMode off） | `""`（`SandboxLayoutSnapshot` 对非沙箱返回空，omitempty 不下发） | 同上 |
| 需求任务物化（PE plan） | `internal/core/plan_materialize.go:93,103,109` | `r.SandboxEnabled` → `sandbox`，否则 `""` | **本批补齐**：`task.SandboxLayout = SandboxLayoutSnapshot(task)`；需求任务有 `RequirementID` ⇒ 沙箱时强制 `worktree`，非沙箱留空 | A 批此前只写 `SandboxMode`、漏写 `SandboxLayout`；本批修 |
| 旧版 confirm/expand（`applyProposal`） | `internal/core/requirement_confirm.go:311,400-416` | 不设置（零值 `""`） | 不设置（空） | 旧路径未接需求沙箱默认；评审已定默认只在 PE 物化生效，本批不改此路径语义 |
| Attempt+1（继承/降级/新模式） | `internal/core/attempt.go:300,319` | 继承 `src.SandboxMode` 或按新 Attempt 重算 | `SandboxLayoutSnapshot(next)`，按**新** Attempt 模式重算（降级后不沿用旧 worktree 布局） | 与创建同一时点快照 |
| runner 建 worktree 后 | `internal/core/task_runner.go:443-449` | 不改 | **不回写 snapshot**；只更新 `WorktreePath` | 布局是预检快照，运行期实测不改写，避免把快照当实测 |

`SandboxLayoutSnapshot` 委托 `sandboxTaskLayout(task, true)`（`internal/core/sandbox_layout.go:90-99`），不复制第二份口径：需求任务强制 worktree（`RequirementID != ""` 且非 meta）、`worktree:true` 且 `WorktreePath` 为空允许预建、项目根布局、`.git` 探测；非沙箱任务刻意留空。

**结论**：短路径创建与 Attempt+1 在 A 批已固化；唯一缺口是 PE 物化路径漏写 `SandboxLayout`，本批补齐并加针对性单测（`TestMaterializePinnedPlan_SandboxLayoutSnapshot`：沙箱开→`worktree`、关→空）。旧版 confirm 路径本就不接需求沙箱默认（评审口径），不构成回归。运行期 worktree 建成不回写快照，符合快照语义。
