# N18（TK-26）测试报告 · P1-A 记忆骨架与 B2 预览作用域验收（UC-2 / UC-9～UC-13）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27`（本工作区 HEAD `ead987b`）
> 覆盖 AC（本票 covers_ac 全 21 条）：AC-2.1、AC-2.2、AC-2.4、AC-9.1、AC-9.2、AC-9.3、AC-9.4、AC-10.1、AC-10.2、AC-10.3、AC-10.4、AC-11.1、AC-11.2、AC-11.3、AC-11.4、AC-12.1、AC-12.2、AC-12.3、AC-13.1、AC-13.2、AC-13.3
> 依赖：TK-03 / TK-04 / TK-05（`06a5c0f`，合入 `4c01b42`）、TK-19（`83c9944`）、TK-20（`ead987b`）均已合入需求分支后才开始功能测；`git merge-base --is-ancestor` 逐项确认。

## 1. 隔离环境与构建

| 项 | 值 |
|---|---|
| 前端构建 | `cd web && npm run build` → exit 0，`[guard-dist] OK assets=41 bytes=965174 sha256=9f0c39b7ced7aad14788e48f9b99551546ee6af4a408c0893be098c4d8c656ec` |
| Go 构建 | `GOTMPDIR="$PWD/build/.gotmp" GOMODCACHE="$PWD/build/.modcache" GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0，52890112 bytes |
| 隔离实例二进制 | `build/pieqi.new.exe` copy 至宿主部署位 `E:/appData/AICache/.pieqi/bin/pieqi-n26.exe`，经 `PIEQI_E2E_BIN` 注入；不覆盖 `:3000` 生产 `pieqi.exe`，不在写根内执行可执行镜像 |
| 隔离端口 / 数据目录 | `PIEQI_SERVER_PORT=3200`（`run-sandbox.mjs` 注入），`build/.e2e-employees-memory-home` / `build/.e2e-employees-context-home` 及各自 `config.yaml`；`debug_skip_all_auth: true`、`auth` 仅对该隔离实例生效，不连 `:3000`、不读写 `~/.pieqi` |
| 浏览器通道 | 唯一授权入口 `node web/e2e/run-sandbox.mjs --spec ... --port 3200`，钉版 `chrome-headless-shell.exe`（`PIEQI_E2E_BROWSER` 注入 + SHA-256 校验）；无系统 Chrome / `channel:'chrome'` |
| Agent / 审批 | 夹具引擎名 `no-such-agent`，不启动真实 agent；不缩短审批超时、不 auto-approve |

### 测试脚本自身修正（授权通道适配，非产品缺陷）

`web/e2e/employees-memory.spec.mjs` 原用裸 `chromium.launch({ channel: 'chrome' })`，会被 `run-sandbox.mjs` 硬规则预检拦截；按 N17 / N20 同一方式改为 `launchE2EBrowser({ headless: true })`（沙箱通道走钉版 headless shell），断言内容不变。

## 2. 改前红证据（负向对照）

### 2.1 真机 e2e「改前」二进制对照

用宿主既有旧二进制 `PIEQI_E2E_BIN=E:/appData/AICache/.pieqi/bin/pieqi.exe`（51893760 bytes，无记忆 tab / 上下文检查器）跑同一授权通道与同一批 spec：

- `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-memory.spec.mjs --spec web/e2e/employees-context.spec.mjs --port 3200` → exit 1，`沙箱侧 e2e 通道完成：0/2 通过`：
  - `[memory] [AC-12.1] FAIL API 列表= 空态=undefined`，`waiting for locator('[data-testid="emp-tab-memory"]')` Timeout 30000ms。
  - `[context] [AC-2.2] FAIL 会话 A 作用域 CTX/owner 个人记忆隔离 personal=`、`[context] [AC-2.2] FAIL 预览与注入逐字一致 conv-a len=undefined/undefined`、`waiting for locator('[data-testid="emp-tab-chat"]')` Timeout 30000ms。
- 切换到本票新构建 `pieqi-n26.exe` 后同样命令 → exit 0，`2/2 通过`（40/40 断言 PASS），证明上述 FAIL 由 P1-A / B2 实现缺失造成。

### 2.2 Go 单测单点注入（`build/.pre-red/n26-negative-control.py`）

每轮备份源文件字节，注入一处缺陷跑对应定向用例，按字节还原并核对 SHA-256；6/6 注入后 FAIL、还原后定向基线 PASS，证明断言非恒绿。

| 对应 AC | 注入缺陷 | 注入后 | 还原后 |
|---|---|---|---|
| AC-2.1 / AC-2.4 | `bot_prompt.go` `ctxText += "\n会话：" + scope.ConversationID` → `"fixed-conv"` | `go test ./internal/core ./internal/api -run TestBotPromptScope -count=1` → exit 1，`--- FAIL: TestBotPromptScope` | exit 0 |
| AC-9.3 | `bot_memory.go` `DailyPath` → 返回 `MEMORY.md` | `go test ./internal/core -run TestBotMemoryLayoutAndTiers -count=1` → exit 1，`--- FAIL: TestBotMemoryLayoutAndTiers` | exit 0 |
| AC-10.2 | `bot_memory.go` `if omitted > 0` → `if omitted > 99999` | `go test ./internal/core -run TestBotMemoryInjectionBudget -count=1` → exit 1，`--- FAIL: TestBotMemoryInjectionBudget` | exit 0 |
| AC-10.4 | `bot_prompt.go` `resident.Data = true` → `false` | `go test ./internal/core ./internal/api -run 'TestBotPromptBlocks|TestBotPromptScope' -count=1` → exit 1，`--- FAIL: TestBotPromptScope` | exit 0 |
| AC-11.1 / AC-11.2 / AC-11.3 | `bot_memory_extract.go` `MemoryExtractMinMessages = 4` → `99` | `go test ./internal/core -run 'TestBotMemoryExtractThresholdAndCooldown|TestBotMemoryExtractOnTaskTerminalCallback' -count=1` → exit 1，`--- FAIL: TestBotMemoryExtractThresholdAndCooldown` | exit 0 |
| AC-12.1 / AC-12.2 / AC-13.3 | `bot_memory.go` `if len(matches) > 1` → `if false && len(matches) > 1` | `go test ./internal/core ./internal/api -run 'TestBotMemorySectionEdit|TestBotMemoryAPI' -count=1` → exit 1，`--- FAIL: TestBotMemorySectionEdit` + `TestBotMemoryAPI` | exit 0 |

## 3. 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-2.1 | PASS | `go test ./internal/core ./internal/api -run 'TestBotMemory|TestBotPrompt' -count=1 -v` -> exit 0; `ok pieqi/internal/core 1.915s`, `ok pieqi/internal/api 0.787s` (18/18 PASS); `TestBotPromptScope` 无参保持旧 3 块 `L1/L3/CTX`、带 `owner_key`/`identity`/`conversationId` 按作用域组装且 `scope_source` 可区分；`TestBotPromptPreview` preview 与注入 blocks 同源；改前红注入 `fixed-conv` -> exit 1 |
| AC-2.2 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-context.spec.mjs --port 3200` -> exit 0; `24/24 PASS`; `抽屉绑定员工/会话/owner = e2e-ctx/conv-a/web:admin`, `预览与注入逐字一致 conv-a len=794/794`, `同员工两会话 CTX 不串台 A!=B -> B=会话：conv-b`, `切换会话后重新请求携带 conv-b + owner`, JS-0；旧二进制对照 `[AC-2.2] FAIL` |
| AC-2.4 | PASS | `go test ./internal/core -run '^(TestBotPromptScope|TestBotPromptBlocks)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.423s`; 同员工两会话 CTX 含不同 `conversationId`、各自 owner 的 PERSONAL 块，切回后块数/内容一致；`go test ./internal/api -run '^(TestBotPromptScope|TestBotPromptPreview)$' -count=1` -> exit 0；改前红注入 `fixed-conv` -> exit 1 |
| AC-9.1 | PASS | `go test ./internal/core -run '^(TestBotMemoryLayoutAndTiers|TestBotMemorySectionEdit)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.549s`; `MemoryRoot = <botsDir>/<id>/memory` 含 `SOUL.md`/`PROFILE.md`/`MEMORY.md` 与 `memory/YYYY-MM-DD.md` 四类文件，展示名 `memory/2026-12-29.md`，宿主原子写 |
| AC-9.2 | PASS | `go test ./internal/core -run '^(TestBotMemoryLayoutAndTiers|TestBotMemorySectionEdit)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.549s`; `NormalizeOwnerKey` 归一 `lark:ou_x` / `web:u1` / `debug→web:u1`；`PERSONAL=(bot,owner)`、`TEAM=bot`、`GLOBAL=全局`，ownerA 不可见 ownerB PERSONAL |
| AC-9.3 | PASS | `go test ./internal/core -run '^TestBotMemoryExtractThresholdAndCooldown$' -count=1` -> exit 0; 每日笔记只追加（2 次追加均保留 `- ` 行）且不进入 ResidentText/PersonalText 注入；`extractorDoesNotWriteSoul`（SOUL.md 提取前后逐字节相等）；改前红 `DailyPath` 改指 `MEMORY.md` -> exit 1 |
| AC-9.4 | PASS | `go test ./internal/core -run '^TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox$' -count=1` -> exit 0; `ok pieqi/internal/core 0.458s`; 沙箱内写记忆目录被拒（负向），宿主完成回调路径写记忆成功，不依赖沙箱对 `~/.pieqi` 的权限 |
| AC-10.1 | PASS | `go test ./internal/core -run '^(TestBotMemoryInjectionScopeAndAntiInjection|TestBotMemoryInjectionBudget|TestBotMemoryFileTruncation)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.638s`; preview blocks 与注入 blocks 逐字一致（块数相同、逐块相等），TEAM/GLOBAL 常驻 + PERSONAL 按 owner 预取，无记忆时占位 `（暂无记忆）`/`（暂无个人记忆）` |
| AC-10.2 | PASS | `go test ./internal/core -run '^TestBotMemoryInjectionBudget$' -count=1` -> exit 0; 字符/条数均在上限内（常驻 1500 / PERSONAL 800 / 每块 12 条），LRU 丢弃最老条目、保留最新条目，块尾披露「已省略 N 条」；改前红 `omitted > 99999` -> exit 1 |
| AC-10.3 | PASS | `go test ./internal/core -run '^TestBotMemoryFileTruncation$' -count=1` -> exit 0; `ok pieqi/internal/core 0.638s`; 超限读取在 `##` 标题边界截断且保留头部、代码块不切半，文件内容未被改写 |
| AC-10.4 | PASS | `go test ./internal/core -run '^TestBotMemoryInjectionScopeAndAntiInjection$' -count=1` -> exit 0; MEM 块 `Data=true`、`<memory_data>` 数据语义，记忆文本含指令句时 L1/L3 系统层逐字不变；`go test ./internal/core -run '^(TestBotPromptScope|TestBotPromptBlocks)$' -count=1` -> exit 0；改前红 `resident.Data=false` -> exit 1 |
| AC-11.1 | PASS | `go test ./internal/core -run '^(TestBotMemoryExtractThresholdAndCooldown|TestBotMemoryExtractAsyncLockAndFailure|TestBotMemoryExtractOnTaskTerminalCallback)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.614s`; 终态回调异步 goroutine 不阻塞（Caller 立即返回）、提取失败任务仍 `completed` 且回复不受影响；门槛 3 条/末条短消息不写、≥4 条且末条 ≥10 字写、显式「记住这个」绕过门槛 |
| AC-11.2 | PASS | `go test ./internal/core -run '^(TestBotMemoryExtractAsyncLockAndFailure|TestBotMemoryExtractOnTaskTerminalCallback)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.614s`; 异步提取不阻塞回执/推送，`invalid bot id` 提取失败被容忍并仅日志，任务状态 `completed` 不变 |
| AC-11.3 | PASS | `go test ./internal/core -run '^TestBotMemoryExtractThresholdAndCooldown$' -count=1` -> exit 0; 同桶 5 分钟冷却内第二次不写、异桶可写、冷却后恢复；`TestBotMemoryExtractAsyncLockAndFailure` 并发第二次提取被锁跳过，锁释放后首次成功 |
| AC-11.4 | PASS | `go test ./internal/core -run '^TestBotMemoryExtractThresholdAndCooldown$' -count=1` -> exit 0; 提取与显式记住写入条目均带 `owner`、`source`、`timestamp` 元数据（逐条校验无缺失） |
| AC-12.1 | PASS | `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-memory.spec.mjs --port 3200` -> exit 0; `16/16 PASS`; `API 列表=SOUL.md,PROFILE.md,MEMORY.md,memory/2026-12-29.md 空态=true`, `保存回读一致：msg=已保存并回读一致（SOUL.md · ## 职责）`, `多匹配拒绝：歧义冲突：章节「## 人设」匹配多处，已拒绝写入（原文件未改动）`, `无匹配拒绝：没有找到「## 不存在的章节」`, `1366/390 无横向溢出`, JS-0；`go test ./internal/api -run '^TestBotMemoryAPI$' -count=1` -> exit 0；旧二进制对照 `[AC-12.1] FAIL` |
| AC-12.2 | PASS | `go test ./internal/api -run '^(TestBotPromptScope|TestBotPromptPreview|TestBotMemoryAPI|TestBotMemoryImportZipRoundTrip)$' -count=1` -> exit 0; `ok pieqi/internal/api 0.735s`; `GET /api/bots/:id/memory/file?heading=` 只返回选中章节且其余不动；切换员工/文件不串内容，第二员工读第一员工 `SOUL.md` -> 404；`go test ./internal/core -run '^TestBotMemorySectionEdit$' -count=1` -> exit 0 |
| AC-12.3 | PASS | `go test ./internal/api -run '^TestBotMemoryAPI$' -count=1` -> exit 0; 外网身份对记忆列表/文件/编辑/检索/导出/导入全部 403；检索命中含文件名+行号+片段、无命中空数组；ZIP 导出头 `PK` 且 `TestBotMemoryImportZipRoundTrip` 导出→preview 全 skip、apply 一致；e2e `[AC-12.1] PASS 导出文件名=bot-e2e-mem-memory.zip size=716 头=PK`、`干跑分类=新建 1覆盖 1跳过 2 未确认不写` |
| AC-13.1 | PASS | `go test ./internal/core -run '^(TestBotMemoryLayoutAndTiers|TestBotMemorySectionEdit)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.549s`; 同 bot 两用户 PERSONAL 互不可见，注入只含当前 owner PERSONAL + 该 bot TEAM + GLOBAL；两 bot 的 TEAM/PERSONAL 互不可见、GLOBAL 全 bot 全 owner 可见；`TestBotMemoryInjectionScopeAndAntiInjection` 对照 preview/injected 一致 |
| AC-13.2 | PASS | `go test ./internal/core -run '^(TestBotMemoryInjectionScopeAndAntiInjection|TestBotMemoryInjectionBudget|TestBotMemoryFileTruncation)$' -count=1` -> exit 0; `ok pieqi/internal/core 0.638s`; owner 缺失不落 PERSONAL（`TestBotMemoryLayoutAndTiers` 拒绝无主 PERSONAL 写入）、不注入任何 PERSONAL 块，GLOBAL 档仍全 owner 可见 |
| AC-13.3 | PASS | `go test ./internal/core ./internal/api -run 'TestBotMemorySectionEdit|TestBotMemoryAPI' -count=1` -> exit 0; 两 bot 文件读取/章节编辑命名空间隔离（跨 bot 读 404、编辑不互相覆盖），多匹配歧义拒绝写入；`go test ./internal/core -run '^TestBotMemoryLayoutAndTiers$' -count=1` -> exit 0；改前红 `len(matches)>1` 移除 -> exit 1 |

## 4. 真机 e2e 与全量套件汇总

- `PIEQI_E2E_BIN=E:/appData/AICache/.pieqi/bin/pieqi-n26.exe node web/e2e/run-sandbox.mjs --spec web/e2e/employees-memory.spec.mjs --spec web/e2e/employees-context.spec.mjs --port 3200 --home "$PWD/build/.e2e-n26-sandbox-home"` → **exit 0，`沙箱侧 e2e 通道完成：2/2 通过`**，`employees-memory.spec.mjs` 16/16 + `employees-context.spec.mjs` 24/24 = 40/40 断言 PASS，页面 JS 异常/控制台错误均为 0；除本票 AC 外，上下文抽屉聚合、去记忆 tab 跳转、轨迹每段耗时等断言亦全绿。
- `go test ./internal/core ./internal/api -run 'TestBot' -count=1` → exit 0，`ok pieqi/internal/core 1.949s`，`ok pieqi/internal/api 1.514s`（全部 Bot 相关用例全绿）。
- `go test ./internal/core ./internal/api -count=1`：api 全绿 `ok pieqi/internal/api 22.310s`；core 存在与沙箱宿主环境相关的既有失败（`acl_apply_failed: Access is denied`、`CreateRestrictedToken: The parameter is incorrect`、`fatal: '$GIT_DIR' too big` 等，133.264s），与记忆/提示词模块无交集；本票未改动任何 Go 产品代码，故非新失败。

## 5. 总评

总评：PASS
