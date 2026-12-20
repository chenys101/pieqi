# ADR-0027: 沙箱 MVP 传输、边界与私有配置落点

> **档 A（lean）口径**：本分支从 main 重建，仅保留沙箱 MVP 本体与直接依赖。
> 已剥离 M0-1/M0-2b/M0-4/M0-5/M0-6/M0-8、需求 merge 拆分与 sandboxd 发布/安装工程化
> （installer/Authenticode/autostart/drill）。鉴权回到 main 内网放行 + 外网 Access/tunnel token；
> **档 A（lean）已知限制**：管理 API 鉴权保持 main 行为（内网放行 + 外网 Access/tunnel token），不在 main 之外新增收口；「G5 管理 API 隔离」不在 lean 分支宣称范围（已知裁剪项），`X-Pieqi-Sandbox-Identity` 头方案因生产无注入点、空转已移除。详见 `docs/notes/sandbox-mvp-leftovers.md` 档 A 口径。
> 本文历史记录中涉及宿主凭据/hook token/安装器的描述仅作设计追溯，不代表本分支现行行为。


- 状态：**Accepted（MVP 范围，2026-12-19）**；承接 [ADR-0026](0026-task-sandbox-and-workspace-isolation.md)（授权模型/布局），细化 Phase 0–3 落地。
- 相关：ADR-0008（只读降级）、ADR-0015（审批降噪）、ADR-0016（工作区约束）；证据台账 `docs/notes/sandbox-mvp-progress.md`、监督记录 `docs/notes/sandbox-mvp-supervision.md`。

## 决策

1. **Transport 接口**（`internal/agent/transport`）：统一 `Transport`（Read/Write/Close/Kill/Wait）+ 可选 `HalfCloser`；`Close` 只关 I/O、幂等并打断阻塞读写、不杀进程；`Kill` 终止并同步确认退出；`Wait` 缓存结果。默认 `LocalStdioTransport` 保持非沙箱零回归。
2. **沙箱 Named Pipe 传输**（`internal/sandbox/pipe`）：Win32 OUTBOUND 单实例 `PIPE_REJECT_REMOTE_CLIENTS`；SDDL 宿主用户 `FA` + 沙箱 SID `FR`（`BuildSDDL` 输出 `GR`，实际 DACL 归一为只读 FR）；写前校验客户端 PID 的 PPID 链与内核创建时间（防 PID 复用）；overlapped Connect/Write + `CancelIoEx`；`KillTree` 按创建时间确认树死；`Start` 失败事务式清理。
3. **生产接线**：`agent.ManagerConfig.TransportFactory` 注入按 `TaskID/Attempt` 分派工厂（`cmd/pieqi/sandbox_transport_wiring.go`）：沙箱任务用 `SandboxPipeTransport`（`--write-root` 来自 LeasePlan write path grants + 同仓共享 roots，`--deny-*` 来自 secret 策略 + 布局 overlay），配置/租约/身份缺失 fail-closed；非沙箱/非任务继续 `LocalFactory`。
4. **写边界与布局**（`internal/sandbox` + `internal/core/sandbox_prod_wiring.go`）：每任务/Attempt 生成并持久化 LeasePlan（write/delete/move + secret deny）；默认项目根 9 项 deny overlay（含 `.git/packed-refs`；缺失时建 0 字节占位、已有真实文件不覆盖）、worktree 5 项；worktree 布局另将 `<repo>/.git/worktrees/<id>`（由 `<worktree>/.git` 指针解析）作为该 Attempt 独占写根加入 LeasePlan（`--write-root` 自动包含、进 ClaimRoot、随销毁撤销；gitdir 内 `commondir`/`gitdir`/`config.worktree` 仍由 overlay deny）；共享 git roots 每仓首次持久 grant（ledger 记录，不入 LeasePlan/ClaimRoot，任务清理不 forget）；同仓单会话锁以 canonical git-common-dir 为键，宿主 git 写分类默认拒绝白名单；终态保留资源至真正销毁（显式删除/空闲 TTL/重启孤儿/环境失效），取消走可配置 settle 状态机，销毁前先同步 Close 确认进程退出再清理。
5. **ACP 回调沙箱化**：`fs/write_text_file` 经注入 `SandboxFS`（fs-helper 同句柄服务）写入，`SandboxFS==nil` 时 fail-closed；读经路径守卫 + `CheckRead` + SecretDeny；权限请求仍走现有审批链路。
6. **私有根与只读边界（2026-12-19 方案 B）**：私有根 `<dataRoot>/sandbox/tasks/<task>/attempt-<n>` 保留；只授写 `home/.codebuddy/projects`（CodeBuddy 会话/项目状态）与 `tmp`；`auth/models/settings` 只读副本与 `gitconfig*` 等保持不可写；隔离 `gitconfig` 的 `safe.directory` 值按 git config 语法引用并转义（`\` 与 `"`），精确指向任务 workDir 且不写 `*`；销毁整根删除，凭据值不落日志（详见 `docs/notes/sandbox-mvp-option-b-write-roots.md`）。
7. **Doctor/审计**：原生 token 断言（TokenUser=沙箱 SID、restricted、Medium、Elevation=0、Job）+ write-root capability + holder grant 与 `srt-win status` 对账 + 宿主负对照；实验性 opt-in 路径失败 fail-closed，不静默降级。

## 后果与限制

- 写隔离依赖 srt-win ACL/受限令牌；`--allow-loopback` 为全域 loopback 放通（威胁模型已知边界）。
- MVP 真机 CodeBuddy 验证覆盖 Option B 写根下的 `initialize/session/new/prompt`、Write/Read 工具、permission 与只读边界（Bash 工具另一次未留日志迭代通过；内容未变为程序断言）；未在 3.2 期间独立重复执行的多轮/TTL/孤儿/两布局/5 并发/抢占/大输出压测等列为 3.4 遗留（`docs/notes/sandbox-mvp-leftovers.md`）。
- 本机无 gcc/CGO，`-race` 留待具备 cgo 环境补跑。

## 追加：并发 doctor 单飞与探针超时接线（2026-12-19，FIX-D）

- **决策**：同一 `Doctor` 实例上的并发 live 运行合并为一次在途执行（single-flight），后来者等待并共享同一份报告；每个调用方仍各自写审计。该机制位于 `doctor.runLive`，与 `CacheStore` 无关，因此在 `cache_enabled=false` 且 pre-start 强制 `force=true` 的路径上同样生效。生产装配新增 `PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT`（非法值 fail-closed），显式传入 `RealProbeConfig.Timeout` 与 `doctor.Config.DefaultProbeTimeout`，消除"配置 30s、实际 20s"的口径不一致。
- **理由**：E2E-D 8 并发真机两轮全部 `probe_timeout`。审计 16:38–16:39 连续 8 次强制 live doctor：9 项探针恰好 20000–20002ms 超时，报告总耗时 35s→75s 递增。根因是所有任务共享一个 `Doctor`/`realState`（`st.mu` 串行 10 项真实探针），每个探针在排队等锁时已开始消耗自己的超时预算；缓存未接线且 force 路径绕过缓存，无法缓解。
- **保持不变**：不并行化 ACL/srt-win 探针，不改 `st.mu` 互斥；不缓存失败结果，不把 unhealthy 转成 healthy；等待者自身 ctx 取消时返回 fail-closed 的 canceled 报告，且不影响共享运行与其他等待者。放宽超时代替单飞被明确排除。
- **范围外**：`cross_attempt_root`（AttemptRegistry 保留已退休 Attempt 的根归属，属于跨 Attempt 隔离的 fail-closed 语义）、`projectSem` 按仓名分桶（非全局背压闸）、3001 由任务内启动会被回收（测试部署方式）均记为遗留，不在本次修复内。
