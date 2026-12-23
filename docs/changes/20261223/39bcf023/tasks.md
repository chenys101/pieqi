# Split · 员工管理台 MVP

> 章程 `ssdd-8` · 第 4 章 · 需求 id `39bcf023` · 上游 `design.md`
> 先拆票再聚合节点；每条 AC 必须有 test 票认领（R4 闸门）。

## 1. 票表

| 票 | 内容 | 落点 | 依赖 | covers_ac | 验法 |
|---|---|---|---|---|---|
| TK-01 | 命令注册表 + IM 文字审批闭环（解析/targeting/L3/幂等/权限/回执） | `internal/core/bot_commands.go`(新)、`bridge.go`、`bot_flow.go`(config 增 NewTopic)、`cmd/pieqi/main.go` 接线 | — | AC-1.1～1.7 | `go test ./internal/core -run 'TestBotCommand'` |
| TK-02 | /new 话题：TopicClosed + ConversationService.NewTopic | `internal/model/conversation.go`、`internal/core/conversation.go` | — | AC-2.1 | `go test ./internal/core -run TestBotCommandNewTopic` |
| TK-03 | 沙箱开关 + 三块注入同源 + print 去重 | `internal/model/bot.go`、`internal/core/bot_prompt.go`(新)、`bot_flow.go`、`task_runner.go` | — | AC-3.1、AC-4.1、AC-4.2、AC-5.3 | `go test ./internal/core -run 'TestBotPromptBlocks\|TestBotFlowSandboxFlag\|TestPrintSysPromptBotSkip'` |
| TK-04 | bots API：DTO 脱敏 / 回显 / 上限 / preview / debug | `internal/api/bots.go`、`router.go` | TK-03 | AC-3.2、AC-4.3～4.5、AC-5.1、AC-5.2 | `go test ./internal/api -run 'TestBot'` |
| TK-05 | 前端 /employees 三视图 + 入口 + API 客户端 | `web/src/pages/EmployeesPage.vue`、`features/employees/*`、`router.ts`、`AppSidebar.vue`、`services/api/bots.ts`、`types/api.ts`、`SettingsPage/RobotList` 入口 | TK-04 | AC-6.1～6.3、AC-6.5 | `cd web && npm run typecheck && npm run build` |
| TK-06 | test 后端：定向单测补齐 + 全量回归基线对比 | `internal/core/*_test.go`、`internal/api/bots_test.go` | TK-01～04 | AC-1.1～5.3 | 改前改后 `go test ./internal/...` 失败项一致 |
| TK-07 | test 隔离验收：双视口 e2e + 命令链路 smoke | `web/e2e/employees.spec.mjs`(新) | TK-05 | AC-6.1～6.5 | 隔离实例 3200 跑 spec，逐条 PASS/FAIL + 总评 |

## 2. 节点聚合

| 节点 | 票 | 理由 | commit |
|---|---|---|---|
| N1 | TK-02, TK-03 | 数据与注入地基，互不碰同文件 | `feat(bot): 话题命令与提示词注入地基` |
| N2 | TK-01, TK-04 | 命令入口与 API 都消费 N1 的块构造/话题能力 | `feat(bot): IM 命令审批闭环与员工 API` |
| N3 | TK-05 | 前端独立 review | `feat(web): 员工管理台三视图` |
| N4 | TK-06, TK-07 | 同一轮验收：单测基线 + 隔离 e2e 共用结论表 | `test(20261223/39bcf023): 回归基线与隔离验收` |

## 3. AC 覆盖矩阵

| AC | 实现票 | test 票 |
|---|---|---|
| AC-1.1～1.7 | TK-01 | TK-06 |
| AC-2.1 | TK-02 | TK-06 |
| AC-2.2 | TK-01 | TK-06 |
| AC-3.1 | TK-03 | TK-06 |
| AC-3.2 | TK-04 | TK-06 |
| AC-4.1 | TK-03 | TK-06 |
| AC-4.2 | TK-03 | TK-06 |
| AC-4.3～4.5 | TK-04 | TK-06 |
| AC-5.1～5.2 | TK-04 | TK-06 |
| AC-5.3 | TK-03 | TK-06 |
| AC-6.1～6.5 | TK-05 | TK-07 |

## 4. 验收证据口径

test 票结论表 `| AC-x.y | PASS/FAIL | 命令 -> 结果 |` 落 `docs/changes/20261223/39bcf023/report-*.md`；
实现票不自验（backend/frontend 不收证据）。部署验证另附 :3000 只读复量记录。