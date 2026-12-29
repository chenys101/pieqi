# N3（TK-03 / TK-04 / TK-05）交接 · 员工 P1-A 记忆骨架与预览作用域

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N3（backend）
> 覆盖 AC：AC-9.1～9.4、AC-10.1～10.4、AC-11.1～11.4、AC-12.2～12.3、AC-13.1～13.3、AC-23.3、AC-2.1、AC-2.4

## 1. 实现结论

- **TK-03 记忆核心**（`internal/core/bot_memory.go`、`bot_memory_extract.go`、`bot_prompt.go`、`task_runner.go`）
  - 布局：`<botsDir>/<id>/memory/{SOUL,PROFILE,MEMORY}.md` + `memory/YYYY-MM-DD.md`（每日笔记只追加、不注入）；GLOBAL 在 `<dataRoot>/memory/GLOBAL.md`；PERSONAL 在 `owners/<owner-hash>/`；全部宿主进程原子写（tmp+rename）。
  - owner_key 归一：`lark:<OriginIdentity>` / `web:<OriginIdentity>`（`debug` 归一到 `web`，无 debug 身份）。
  - 三档隔离：PERSONAL=(bot,owner)、TEAM=bot、GLOBAL=全局；owner 缺失不注入/不落 PERSONAL。
  - 两段式注入：常驻块（TEAM+GLOBAL）+ 按 owner 预取 PERSONAL；预算常驻 1500 字 / PERSONAL 800 字 / 每块 12 条，超限 LRU 丢最老并披露「已省略 N 条」；文件读取在 `##` 标题边界截断（不改文件，代码块不切半）；记忆块 `Data=true` / Layer=`MEM`，以数据语义注入，L1/L3 系统层不被污染。
  - 异步提取：TaskRunner 终态回调异步 goroutine（不阻塞回执），失败仅日志不影响任务终态；门槛 ≥4 条消息且末条 ≥10 字符；同桶 5 分钟冷却 + 并发锁；「记住这个」绕过门槛；条目带 owner / source / timestamp 元数据；提取器不改写 SOUL.md。
- **TK-04 记忆 API**（`internal/api/bots_memory.go`、`router.go`）
  - 路由全部在 `botsWrite`（BindOpGate 仅内网，外网 403）：
    - `GET /api/bots/:id/memory`（文件列表 + 内容 + empty）
    - `GET /api/bots/:id/memory/file?name=&heading=`（原文 + sections + 可选单章节）
    - `PUT|POST /api/bots/:id/memory/section`（`##` 章节编辑；多匹配 409 `section_ambiguous`、无匹配 404 `section_not_found`，均不写）
    - `GET|POST /api/bots/:id/memory/search`（文件名 + 行号 + 80 字片段 + 相关度；无命中空数组）
    - `GET /api/bots/:id/memory/export`（ZIP）
    - `POST /api/bots/:id/memory/import/preview`（create/update/skip，不写）
    - `POST /api/bots/:id/memory/import/apply`（临时文件 + rename 原子应用，失败回滚）
    - `POST /api/bots/:id/memory/entries`（写 PERSONAL，建议芯片入口）
- **TK-05 提示词作用域**（`internal/core/bot_prompt.go`、`internal/api/bots.go`、`internal/core/bot_flow.go`）
  - `BotPromptBlocks(global, bot, ctx, BotPromptScope)`（变参，无作用域保持旧三块向后兼容）支持 `owner_key` / `identity` / `conversationId`；CTX 输出会话与 owner 行；记忆块按作用域组装。
  - `prompt-preview` 透传 `owner_key` / `identity` / `conversationId`（含 `conversation_id` 别名、`channel` / `chat_type`），响应含 `scope` 与 `scope_source`（无参=`default`）。
  - bot_flow 建任务与 debug 均传同一作用域与记忆存储，预览与注入共用同一组装函数；同员工两会话可区分且切回一致。

## 2. 自检证据

- `go test ./internal/core -run 'TestBotMemory|TestBotPromptScope' -count=1` → PASS（布局/三档/隔离/注入预算/截断/防注入/提取门槛/冷却/并发锁/显式记住/沙箱负向/宿主写/章节歧义/作用域）。
- `go test ./internal/api -run 'TestBotMemory|TestBotPromptScope|TestBotPromptPreview' -count=1` → PASS（章节歧义拒绝 409/无匹配 404、保存回读、列表含内容、搜索、导出 ZIP、导入 preview 不写/apply 原子、跨 bot 隔离、外网 403、preview 作用域与记忆块同源）。
- `go test ./internal/api -count=1` → PASS（全量 api 套件）。
- `go test ./internal/core ./internal/api -count=1`：api 全绿；core 仅 2 个既有环境/并发相关失败（`TestWirePermission_ForbiddenAlwaysRunsInLegacyChain`、`TestWireContentDelta_ConcurrentFlushNoLoss`），与本节点改动文件无交集，单跑确认非本票引入。
- `go vet ./internal/core ./internal/api` → 无输出。
- `go build ./cmd/pieqi`（临时 web/dist 占位验证）→ rc=0。

## 3. 备注

- 记忆目录每日笔记落点为 `<memoryRoot>/memory/YYYY-MM-DD.md`（与 AC-9.1 / 原型 `memory/YYYY-MM-DD.md` 展示名一致）。
- 测试 `internal/core/bot_prompt_test.go` / `internal/api/bot_memory_test.go` 为新增定向用例；`internal/api/bots_test.go` 追加 `TestBotPromptScope`。
