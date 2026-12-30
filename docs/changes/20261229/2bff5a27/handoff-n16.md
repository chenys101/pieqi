# N16（TK-24）交接 · M6 断言改造：真实入口来源

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N16（test）
> 覆盖 AC：AC-8.1

## 1. 实现结论

- `web/e2e/employees.spec.mjs`
  - 删除 `origin_channel === 'debug'` 断言；改为经真实 Web 对话入口 `POST /api/bots/:id/chat`（与飞书同走 `bot_flow`）建任务，断言返回 201 且任务 `origin_channel === 'web'`、`origin_bot_id === 'e2e-qa'`、`origin_channel !== 'debug'`。
  - 增加负向断言：旧 `POST /api/bots/:id/debug` 返回 410 且 `code === 'debug_deprecated'`（无 debug 来源入口/标记）。
  - 依赖收敛带来的夹具同步：提示词预览块由 3 块更新为 5 块（L1/L3/CTX + 常驻/个人记忆，N3 记忆注入后的真实口径）；会话页对不存在引擎的模型查询做空清单 200 夹具路由，避免无害 400 污染 JS-0。
- 未改产品代码；仅改 e2e 断言并同步验法所需夹具断言。

## 2. 自检证据

- 构建：`cd web && npm run build` → PASS；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS（临时使用工作区 `build/.tmpmodcache` 与代理 `goproxy.cn`，构建后已清理缓存目录）。
- 隔离 e2e：`node web/e2e/employees.spec.mjs`（独立 `PIEQI_HOME=build/.e2e-employees-home`、`PIEQI_CONFIG` 同目录、端口 3200）→ `✓ 全部 PASS（32 条断言）`，rc=0。
  - `[AC-22.1] PASS Web 对话入口建任务 status=201 ... code=accepted`
  - `[AC-8.1] PASS 真实入口任务 origin=web/e2e-qa`
  - `[AC-8.1] PASS 旧 debug 入口已废弃 status=410 code=debug_deprecated`
- 静态检查：`web/e2e/employees.spec.mjs` 无 `origin_channel === 'debug'` 断言，含 `origin_channel === 'web'` 真实入口断言。

## 3. 备注

- 本节点基于需求分支最新 `265358b`（含 N7/N9 Web 对话入口）；任务分支已 fast-forward 到该提交后提交本改动并合并回需求分支。
- 隔离 e2e 不连 `:3000`、不读写 `~/.pieqi`、不启动真实 agent。
