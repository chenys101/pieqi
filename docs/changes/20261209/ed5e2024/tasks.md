# Split · 飞书智能体执行配置与项目内对话

> 章程 `ssdd-8` · 第 4 章（Split）· 需求 id `ed5e2024-a254-4f20-b9a8-998abd8c88c0`
> 上游：`requirement.md`（7 UC / 25 AC）、`design.md`（§4 落点与验法）
> 落点：`docs/changes/20261209/ed5e2024/tasks.md`
> 票表与节点表列序固定，供「按文档生成节点」解析。本章只写文档，不拆票、不物化。

## 1. 票表

| 票号 | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|---|---|---|---|---|---|
| **TK-01** | 扩 Bot 执行配置：新增 `BotExecConfig` 五字段、`BotPatch` 整体替换语义、index.json 读写、GET/PATCH `/api/bots` 与 project_path 校验 | `internal/model/bot.go`；`internal/core/bots_store.go`；`internal/api/bots.go` | — | AC-1.1、AC-1.2 | `go test ./internal/api -run TestBotExecConfig` 与 `go test ./internal/core -run TestBotsStoreExecConfig` |
| **TK-02** | 设置页 Bot 卡片加执行配置表单与类型：五字段编辑、回显、错误提示 | `web/src/features/settings/components/RobotList.vue`；`web/src/services/api/bots.ts`；`web/src/types/api.ts` | TK-01 | AC-1.3 | `cd web && npm run typecheck && npm run test -- RobotList` |
| **TK-03** | 飞书通道补齐群聊语义：长连接解析 mentions/chat_type，`ReplyTarget` 扩 `MentionUserID`，`Send` 拼 at 片段 | `internal/channel/lark/longconn.go`；`internal/channel/lark/lark.go`；`internal/model/types.go` | — | AC-3.2、AC-3.4 | `go test ./internal/channel/lark -run TestConvertP2MessageMentions` 与 `go test ./internal/channel/lark -run TestSendMentionsUser` |
| **TK-04** | 新增 bot 对话入口与准入：白名单（管理员绑定豁免）、群聊需 @、执行配置预检、message_id 幂等占位；不抢隧道命令 | `internal/core/bot_flow.go`；`internal/core/bridge.go` | TK-01, TK-03 | AC-2.2、AC-2.3、AC-3.1、AC-3.3 | `go test ./internal/core -run TestBridgeBot` 与 `go test ./internal/core -run TestBridgeRejectsNonAllowedUser` 与 `go test ./internal/core -run TestBridgeGroupRequiresMention` |
| **TK-05** | bot 对话建任务：执行配置带入 Task、`WorktreePath=ProjectPath`、写入 `OriginBotID/OriginChannel/OriginChatID`、挂接会话续接入口 | `internal/core/bot_flow.go`；`internal/model/task.go`；`internal/core/bridge.go` | TK-01, TK-04 | AC-2.1、AC-4.1、AC-7.1 | `go test ./internal/core -run TestBridgeBotCreatesTaskFromExecConfig` 与 `go test ./internal/core -run TestTaskOriginBotIDFromChannel` |
| **TK-06** | 会话主题层：SQLite 三表（conversations/topics/turns）、AppendTurn 与 Resume 分离、Task 失败不终结 Topic | `internal/core/conversation.go`；`internal/store/sqlite/db.go`；`internal/store/store.go` | TK-05 | AC-5.1、AC-5.2、AC-5.3、AC-5.4 | `go test ./internal/core -run TestConversation` 与 `go test ./internal/core -run TestTopicSurvives` 与 `go test ./internal/core -run TestResumeOnlyOnSessionLost` |
| **TK-07** | 项目级执行锁：按 ProjectPath 加 OS 文件锁，turn 级持有，waiting_input 释放 | `internal/core/project_lock.go`；`internal/core/project_lock_unix.go`；`internal/core/project_lock_windows.go`；`internal/core/task_runner.go` | TK-05 | AC-6.1、AC-6.2、AC-6.3、AC-6.4 | `go test ./internal/core -run 'TestProjectLock'` |
| **TK-08** | TraceGate 三档：解析 trace 块、调用项目 verify-trace、require 重试一次后阻断 | `internal/core/trace_gate.go`；`internal/core/bot_flow.go` | TK-05 | AC-4.2、AC-4.3、AC-4.4 | `go test ./internal/core -run 'TestTraceGate'` |
| **TK-09** | 回执路由：`NotifyOrigin` 按 `OriginBotID` 选 sender，空值回落默认，`PushOrigin` 同步 | `internal/core/bridge.go`；`internal/core/push.go` | TK-05 | AC-7.2、AC-7.3 | `go test ./internal/core -run TestReplyRoutesViaOriginBot` 与 `go test ./internal/core -run TestReplyFallsBackWithoutOriginBot` |
| **TK-10** | 隔离环境功能测与端到端验收（后端链路）：独立 PIEQI_HOME 与端口、fake 飞书事件、fake verify-trace；逐条给结论并写总评 | `web/e2e/bot-exec-backend.spec.mjs`；`docs/changes/20261209/ed5e2024/report-backend.md` | TK-01, TK-03, TK-04, TK-05, TK-06, TK-07, TK-08, TK-09 | AC-1.2、AC-2.1、AC-2.2、AC-2.3、AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-4.1、AC-4.2、AC-4.3、AC-4.4、AC-5.1、AC-5.2、AC-5.3、AC-5.4、AC-6.1、AC-6.2、AC-6.3、AC-6.4、AC-7.1、AC-7.2、AC-7.3 | 隔离实例跑 `PIEQI_HOME=<tmp> PIEQI_SERVER_PORT=3100 node web/e2e/bot-exec-backend.spec.mjs`；报告逐条 PASS/FAIL 并写总评 |
| **TK-11** | 设置页真机 e2e：执行配置表单编辑与回显、响应不含 secret；逐条结论并写总评 | `web/e2e/bot-exec.spec.mjs`；`docs/changes/20261209/ed5e2024/report-frontend.md` | TK-01, TK-02 | AC-1.1、AC-1.3 | 隔离端口 `PIEQI_SERVER_PORT=3100 npm run test:e2e -- bot-exec` @1440；报告逐条 PASS/FAIL 并写总评 |

## 2. 节点表

| 节点 | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
|---|---|---|---|---|
| **N1** | TK-01 | 同一处配置契约（模型 + 存储 + API）一次改完，分开合会让 API 与 store 短暂不一致 | `feat(bot): Bot 执行配置读写` | backend |
| **N2** | TK-02 | 只碰设置页与前端类型，独立成 PR 便于 UI review | `feat(settings): Bot 执行配置表单` | frontend |
| **N3** | TK-03, TK-04, TK-05 | 同一入口链路：通道解析 → 准入 → 建任务，共用一套夹具与回归，分三个 PR 会互相等待 | `feat(bot): 飞书一句话建任务` | backend |
| **N4** | TK-06 | 会话存储与续接是独立数据层改动，与入口分开审 | `feat(conversation): 主题与续接` | backend |
| **N5** | TK-07 | 锁是独立子系统，含平台分叉文件，单独 review | `feat(core): 项目级执行锁` | backend |
| **N6** | TK-08, TK-09 | 都在「结论输出」这一段：闸门决定发不发，路由决定从哪发，同一处改动 | `feat(core): trace 闸门与回执路由` | backend |
| **N7** | TK-10, TK-11 | 同一轮隔离验收：共用隔离实例与报告模板，一条链只出一个总评 | `test(20261209/ed5e2024): 隔离环境验收与报告` | test |

## 3. 依赖图

```
N1 ──┬─→ N2 ──┐
     ├─→ N3 ──┼─→ N4 ──┐
     │        ├─→ N5 ──┼─→ N7
     │        └─→ N6 ──┘
     └────────────→ N7
```

- 票级：TK-02→TK-01；TK-04→TK-01/TK-03；TK-05→TK-01/TK-04；TK-06/07/08/09→TK-05；TK-10→全部实现票；TK-11→TK-01/TK-02。
- 无环：所有边均从低波次指向高波次（N1→N2/N3→N4/N5/N6→N7）。

## 4. AC 覆盖矩阵

| AC | 覆盖票 | 节点 |
|---|---|---|
| AC-1.1 | TK-01、TK-11 | N1、N7 |
| AC-1.2 | TK-01、TK-10 | N1、N7 |
| AC-1.3 | TK-02、TK-11 | N2、N7 |
| AC-2.1 | TK-05、TK-10 | N3、N7 |
| AC-2.2 | TK-04、TK-10 | N3、N7 |
| AC-2.3 | TK-04、TK-10 | N3、N7 |
| AC-3.1 | TK-04、TK-10 | N3、N7 |
| AC-3.2 | TK-03、TK-10 | N3、N7 |
| AC-3.3 | TK-04、TK-10 | N3、N7 |
| AC-3.4 | TK-03、TK-10 | N3、N7 |
| AC-4.1 | TK-05、TK-10 | N3、N7 |
| AC-4.2 | TK-08、TK-10 | N6、N7 |
| AC-4.3 | TK-08、TK-10 | N6、N7 |
| AC-4.4 | TK-08、TK-10 | N6、N7 |
| AC-5.1 | TK-06、TK-10 | N4、N7 |
| AC-5.2 | TK-06、TK-10 | N4、N7 |
| AC-5.3 | TK-06、TK-10 | N4、N7 |
| AC-5.4 | TK-06、TK-10 | N4、N7 |
| AC-6.1 | TK-07、TK-10 | N5、N7 |
| AC-6.2 | TK-07、TK-10 | N5、N7 |
| AC-6.3 | TK-07、TK-10 | N5、N7 |
| AC-6.4 | TK-07、TK-10 | N5、N7 |
| AC-7.1 | TK-05、TK-10 | N3、N7 |
| AC-7.2 | TK-09、TK-10 | N6、N7 |
| AC-7.3 | TK-09、TK-10 | N6、N7 |

**覆盖结论**：25/25 有票；每条 AC 至少被一张实现票引用，且都在 test 票（TK-10 / TK-11）的验收范围内。

## 5. 执行顺序与并行度

| 波次 | 节点 | 并行度 | 说明 |
|---|---|---|---|
| 1 | N1 | 1 | 配置契约先行，其余票的夹具依赖它 |
| 2 | N2、N3 | 2 | 前端表单与入口链路无交集，可并行 |
| 3 | N4、N5、N6 | 3 | 会话、锁、闸门/路由互不依赖，各自独立 PR |
| 4 | N7 | 1 | 隔离验收，依赖全部实现票与前端票 |

- 实现票 Done 只到定向单测（`go test -run` / `vitest`），不要求起服务跑通链路。
- N7 单独成节点、角色 `test`：失败进自愈链（自动开 blocker → fix → 重验），实现节点不自证完成。
- TK-10 与 TK-11 可并行跑，但共用同一份隔离实例与端口时需串行；报告合并为一个总评。

## 6. 拆不动的阻断项

| # | 阻断项 | 影响票 | 处理 |
|---|---|---|---|
| 1 | `verify-trace` 调用契约未定（`design.md` U-16） | TK-08、TK-10 | 按默认契约（`datahub verify-trace --stdin`、退出码判 0）实现适配层；项目侧不同只改适配层，不影响其他票 |
| 2 | 隔离验收需要真实 agent CLI（claude / dsh）与桥 | TK-10 | CLI 不可用时用 fake agent 覆盖除 AC-4.1 外的链路，报告须写明降级项，不得写 PASS |
| 3 | 真机飞书群（AC-3.4）需可用 tenant 与测试群 | TK-10、TK-11 | 无可用群时该条按「未验」结项并留 Issue；其余条照常出结论 |
| 4 | 存量 Bot 无执行配置会拒绝建任务 | TK-04、TK-10 | 属预期行为（AC-2.2）；验收环境须显式配置一个可用 Bot，不靠默认值 |
