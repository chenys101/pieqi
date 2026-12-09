# TK-10 · N7 隔离环境功能测与端到端验收报告（后端链路）

> 需求：`ed5e2024-a254-4f20-b9a8-998abd8c88c0` · 飞书智能体执行配置与项目内对话
> 合入目标分支：`feature/20261209/ed5e2024`；本票 worktree 分支：`task/11a3a427-ade0-49af-9fb8-40d419d072fd`
> covers_ac：AC-1.2、AC-2.1、AC-2.2、AC-2.3、AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-4.1、AC-4.2、AC-4.3、AC-4.4、AC-5.1、AC-5.2、AC-5.3、AC-5.4、AC-6.1、AC-6.2、AC-6.3、AC-6.4、AC-7.1、AC-7.2、AC-7.3（共 23 条，只列本票）
> 报告生成：2026-12-09 18:46 +0800

## 1. 验收环境与前置

- **依赖已合入 req 分支**：TK-01（`6d11365`）、TK-02（`7593916`）、TK-03/04/05（`53bf9fc`）、TK-06（`44a96d8`）、TK-07（`1f5a172`/`2261a2b`）、TK-08/09（`a61df1c`）均已在 `git log feature/20261209/ed5e2024` 中；本 worktree 与该分支同一提交（`git log feature/20261209/ed5e2024..HEAD` 输出为空、exit 0）。满足 delivery 第 1 条。
- **构建**：`cd web && npm run typecheck` → exit 0；`cd web && npm run build` → exit 0（✓ built in 12.55s）；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0（产物非零）。前端先 build 再编 Go，符合 `//go:embed` 顺序。
- **隔离实例**：`web/e2e/bot-exec-backend.spec.mjs` 自启 `build/pieqi.new.exe`，`PIEQI_HOME=<仓内 build/.e2e-backend-home>`、`PIEQI_CONFIG=<该目录>/config.yaml`、`PIEQI_SERVER_PORT=3100`。不连 :3000 现场、不读写 `~/.pieqi`、不起真实 agent（执行配置指向不存在的 agent 名，任务创建成功但执行立即失败，符合 intent U-15 的预期降级）。**未缩短任何审批超时、未开启自动放行**。
- **fake 飞书事件**：两台 webhook 模式 Bot（一台配置完整、一台未配置）的 per-bot 凭据落盘；用 `POST /webhook/lark/:bot_id` 注入 `im.message.receive_v1` 事件，带合法 `verify_token`，覆盖单聊 / 群聊 @ / 非白名单 / message_id 重推。
- **fake verify-trace**：ProjectPath 下预置 `bin/datahub(.cmd)` 假 CLI（stdin 读入、exit 0）。本轮隔离实例 `pieqi.trace_gate=off`（默认档），闸门三档逻辑由定向单测 AC-4.2/4.3/4.4 覆盖；**未用 fake CLI 冒充 require 档端到端绿灯**，见 §3 降级项。
- **执行命令与结果**：

```
GOTMPDIR=build/.gotmp go test ./internal/api -run TestBotExecConfig -v -count=1     -> exit 0, ok 0.199s
GOTMPDIR=build/.gotmp go test ./internal/channel/lark -run 'TestConvertP2MessageMentions|TestSendMentionsUser' -v -count=1 -> exit 0, ok 0.032s
GOTMPDIR=build/.gotmp go test ./internal/core -run 'TestBridgeBot|TestBridgeRejectsNonAllowedUser|TestBridgeGroupRequiresMention|TestTraceGate|TestConversation|TestTopicSurvives|TestResumeOnlyOnSessionLost|TestProjectLock|TestTaskOriginBotIDFromChannel|TestReplyRoutesViaOriginBot|TestReplyFallsBackWithoutOriginBot' -v -count=1 -> exit 0, ok 1.616s
GOTMPDIR=build/.gotmp go test ./internal/agent -run TestNewSession_SetsWorkDirBeforeSpawn -v -count=1 -> exit 0, ok 0.090s
PIEQI_SERVER_PORT=3100 node web/e2e/bot-exec-backend.spec.mjs                       -> exit 0, 8/8 PASS
```

## 2. 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-1.2 | PASS | `go test ./internal/api -run TestBotExecConfig -v -count=1` -> exit 0, ok 0.199s；`TestBotExecConfigRejectInvalidProjectPath` 4/4 子例 PASS（non_existent / is_a_file / dotdot_traversal / relative_path）；`node web/e2e/bot-exec-backend.spec.mjs` -> exit 0，`PATCH /api/bots/e2e-bot` 非法路径 -> 400、stored.project_path 不变 |
| AC-2.1 | PASS | `go test ./internal/core -run TestBridgeBotCreatesTaskFromExecConfig -v -count=1` -> exit 0 (0.08s)；e2e -> exit 0，`webhook -> 200`，新增 task=1，project_path/agent/model 三字段与 Bot exec_config 逐项相等 |
| AC-2.2 | PASS | `go test ./internal/core -run TestBridgeBotRejectsMissingExecConfig -v -count=1` -> exit 0，2/2 子例（missing_project_path / missing_agent）；e2e -> exit 0，未配置 Bot 新增 task=0 |
| AC-2.3 | PASS | `go test ./internal/core -run TestBridgeBotMessageIDIdempotent -v -count=1` -> exit 0 (0.03s)；e2e -> exit 0，同 `message_id` 投递 2 次新增 task=1 |
| AC-3.1 | PASS | `go test ./internal/core -run TestBridgeRejectsNonAllowedUser -v -count=1` -> exit 0，3/3 子例（not_in_allowed_users / empty_allowlist_denies_non-admin / bound_admin_is_exempt）；e2e -> exit 0，非白名单新增 task=0 + `bot message rejected: user not allowed` 日志 |
| AC-3.2 | PASS | `go test ./internal/channel/lark -run 'TestConvertP2MessageMentions\|TestSendMentionsUser' -v -count=1` -> exit 0, ok 0.032s，3/3 PASS（含 webhook/长连接 parity） |
| AC-3.3 | PASS | `go test ./internal/core -run TestBridgeGroupRequiresMention -v -count=1` -> exit 0 (0.03s)；e2e -> exit 0，群聊未 @ 新增 task=0、@ 后新增 task=1 |
| AC-3.4 | FAIL | 未验：无可用真机飞书 tenant 与测试群（tasks.md §6 阻断项 3），无法执行人验「真机飞书群 @Bot 提问，看回复首段」。代码层 `<at user_id=…>` 拼装由 `go test ./internal/channel/lark -run TestSendMentionsUser` -> exit 0 覆盖，但不替代真机人验；须开 blocker Issue，待有测试群后补验 |
| AC-4.1 | PASS | `go test ./internal/agent -run TestNewSession_SetsWorkDirBeforeSpawn -v -count=1` -> exit 0, ok 0.090s；`go test ./internal/core -run TestBridgeBotCreatesTaskFromExecConfig -v -count=1` -> exit 0，断言 `WorktreePath == abs(ProjectPath)`；e2e 日志 `worktree=<隔离 ProjectPath>` |
| AC-4.2 | PASS | `go test ./internal/core -run TestTraceGateRequireRetryThenBlock -v -count=1` -> exit 0 (0.00s)；同包 `TestTraceGateBlocksNotifyOriginConclusion` -> exit 0 |
| AC-4.3 | PASS | `go test ./internal/core -run TestTraceGateMarkAnnotates -v -count=1` -> exit 0 (0.00s)；同包 `TestTraceGateMarksNotifyOriginConclusion` -> exit 0 |
| AC-4.4 | PASS | `go test ./internal/core -run TestTraceGateOffSkipsVerify -v -count=1` -> exit 0 (0.00s)；同包 `TestTraceGateNilIsOff` / `TestTraceGateUnavailableDegradesToOff` -> exit 0 |
| AC-5.1 | PASS | `go test ./internal/core -run TestConversationAppendTurnSameTopic -v -count=1` -> exit 0 (0.03s) |
| AC-5.2 | PASS | `go test ./internal/core -run TestTopicSurvivesFailedAttempt -v -count=1` -> exit 0 (0.04s) |
| AC-5.3 | PASS | `go test ./internal/core -run TestResumeOnlyOnSessionLost -v -count=1` -> exit 0 (0.04s) |
| AC-5.4 | PASS | `go test ./internal/core -run TestConversationDisabledNewTopicPerMessage -v -count=1` -> exit 0 (0.03s) |
| AC-6.1 | PASS | `go test ./internal/core -run TestProjectLockSerializesSameProject -v -count=1` -> exit 0 (0.19s) |
| AC-6.2 | PASS | `go test ./internal/core -run TestProjectLockReleasedOnWaitingInput -v -count=1` -> exit 0 (0.15s) |
| AC-6.3 | PASS | `go test ./internal/core -run TestProjectLockParallelDifferentProjects -v -count=1` -> exit 0 (0.60s) |
| AC-6.4 | PASS | `go test ./internal/core -run TestProjectLockUsesOSFileLock -v -count=1` -> exit 0；源码观测：`internal/core/project_lock_windows.go:22` 含 `windows.LockFileEx`、`internal/core/project_lock_unix.go:17` 含 `syscall.Flock`（OS 级，非进程内 mutex） |
| AC-7.1 | PASS | `go test ./internal/core -run TestTaskOriginBotIDFromChannel -v -count=1` -> exit 0 (0.02s)；e2e -> exit 0，`GET /api/tasks` 中 `origin_bot_id=e2e-bot` 的任务数=3 |
| AC-7.2 | PASS | `go test ./internal/core -run TestReplyRoutesViaOriginBot -v -count=1` -> exit 0 (0.00s) |
| AC-7.3 | PASS | `go test ./internal/core -run TestReplyFallsBackWithoutOriginBot -v -count=1` -> exit 0，3/3 子例（empty_origin_bot_id / deleted_origin_bot / deleted_origin_bot_via_IM_receipt） |

**总评：FAIL**

> 失败项只有 AC-3.4（真机飞书群人验，环境不具备）。按 delivery 第 3 / 5 条：本票**不得标 completed**，须开 blocker Issue；其余 22 条均 PASS。N7 是唯一允许进自愈链的测试节点（tasks.md §5 波次 4）。

## 3. 降级项与口径说明

- **AC-3.4（未验，非失败实现）**：本机无可用飞书 tenant 与测试群，人验无法执行。`TestSendMentionsUser` 只证明 payload 里拼了 `<at user_id=…>`，不证明真机群首段文本与 @ 对象正确。需在有群的环境补验后再把本条改判 PASS。
- **AC-4.1 测试名差异**：design.md §4 写的 `TestSessionWorkingDirFromTask` 在仓库中不存在；实际覆盖是 `internal/agent/acp_workdir_test.go:TestNewSession_SetsWorkDirBeforeSpawn`（cwd 在 spawn 前设置）+ `internal/core/bot_flow_test.go:TestBridgeBotCreatesTaskFromExecConfig`（断言 `WorktreePath == abs(ProjectPath)`）。两者合起来覆盖 AC-4.1 断言，证据如上。
- **AC-1.2 符号链接子例 SKIP**：`TestBotExecConfigRejectSymlinkEscape` 在 Windows 无特权/开发者模式时 `t.Skip`（`A required privilege is not held by the client`）。另有 4 个非法路径子例 PASS，且 `TestBotExecConfigAllowedRootContainment` PASS，AC-1.2 主体成立；符号链接分支在本机未验，记为已知降级。
- **fake agent / fake verify-trace 的边界**：e2e 用不存在的 agent 名让任务执行立即失败（intent U-15 的预期行为），只验「建任务」链路；fake `datahub` 脚本已预置但隔离实例 `trace_gate=off`，未用它冒充 require 档端到端绿灯。闸门三档的可信结论来自 AC-4.2/4.3/4.4 的定向单测。
- **回执文案**：e2e 的飞书 sender 用假凭据，回复文本发不出去也不落日志，故 AC-2.2 的「未配置」与 AC-3.1 的「未授权」文案由单测断言（fake sender 捕获），e2e 只验「不建任务」的行为与拒绝日志。

## 4. 脚本与落点

- `web/e2e/bot-exec-backend.spec.mjs`：本票新增，隔离实例驱动 + 逐条打印 `[AC-x.y] PASS/FAIL`，退出码 0/1；日志落 `build/.e2e-backend-home/server.log`。
- 与 TK-11 共用报告模板与「一条链一个总评」口径；两份报告分别给分，节点总评按 FAIL 优先。
