# TK-11 · N7 设置页真机 e2e 验收报告

> 需求：`ed5e2024-a254-4f20-b9a8-998abd8c88c0` · 飞书智能体执行配置与项目内对话
> 合入目标分支：`feature/20261209/ed5e2024`；本票 worktree 分支：`task/11a3a427-ade0-49af-9fb8-40d419d072fd`
> covers_ac：AC-1.1、AC-1.3（共 2 条，只列本票）
> 报告生成：2026-12-09 18:46 +0800

## 1. 验收环境与前置

- **依赖已合入 req 分支**：TK-01（`6d11365`）、TK-02（`7593916`）已在 `git log feature/20261209/ed5e2024` 中；本 worktree 与 req 分支同一提交（`git log feature/20261209/ed5e2024..HEAD` 输出为空、exit 0）。满足 delivery 第 1 条。
- **构建**：`cd web && npm run typecheck` → exit 0；`cd web && npm run build` → exit 0（✓ built in 12.55s）；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0（产物非零，内嵌新 dist）。
- **隔离实例**：`web/e2e/bot-exec.spec.mjs` 自启 `build/pieqi.new.exe`，`PIEQI_HOME=<仓内 build/.e2e-frontend-home>`、`PIEQI_CONFIG=<该目录>/config.yaml`、`PIEQI_SERVER_PORT=3100`。不连 :3000 现场、不读写 `~/.pieqi`。**未缩短任何审批超时、未开启自动放行**。TK-10 与 TK-11 串行跑（共用 3100 端口）。
- **真机判据**：Playwright `chromium.launch({ channel: 'chrome', headless: true })`，viewport **1440×900**，系统 Chrome 真浏览器；量 DOM 探针、input 值、请求/响应文本，`pageerror` 必须为 0。不靠 jsdom / vitest 绿灯。
- **执行命令与结果**：

```
PIEQI_SERVER_PORT=3100 node web/e2e/bot-exec.spec.mjs -> exit 0, 4/4 PASS
```

## 2. 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-1.1 | PASS | `node web/e2e/bot-exec.spec.mjs` -> exit 0，`[AC-1.1] GET /api/bots -> 200, bots=1, 五键齐全=true`；补充 `go test ./internal/api -run TestBotExecConfigListBotsHasAllFiveKeys -v -count=1` -> exit 0 (0.05s) |
| AC-1.3 | PASS | `node web/e2e/bot-exec.spec.mjs` -> exit 0, 4/4 PASS：`[AC-1.3] 五字段探针=true,true,true,true,true, password输入=0, 页面含secret字样=false, pageerror=0`；`回显 agent=e2e-ui-agent model=e2e-ui-model path=<隔离 ProjectPath> allowed=ou_ui_a\|ou_ui_b`（保存时重复项去重）；`GET /api/bots 响应长度=425, 含secret=false` |

**总评：PASS**

## 3. 逐条明细

- **AC-1.1**：`GET /api/bots` 返回 200、`bots=1`，每台 `exec_config` 五个键（`agent` / `model` / `project_path` / `conversation_enabled` / `allowed_users`）齐全且 `allowed_users` 为数组（空值显式下发为 `[]`）。HTTP 层与单测 `TestBotExecConfigListBotsHasAllFiveKeys` 双证据。
- **AC-1.3**：真机打开 `/settings/bots` → 点「配置」→ `.bot-exec-form` 出现，五个探针 `.exec-agent` / `.exec-model` / `.exec-path` / `.exec-conversation` / `.exec-allowed` 各 1 个；填五值、点「保存」后 `[data-testid="bot-exec-saved"]` 可见且表单保持打开，四值回显等于输入（allowed 文本域两行 `ou_ui_a` 去重为 `ou_ui_a|ou_ui_b`）。页面无 `input[type=password]`、正文无 `app_secret` 字样、`pageerror=0`；`GET /api/bots` 原始响应 425 字节、不含 `app_secret` 或假 secret 值。
- **AC-3.4 说明**：ticket 原文把 AC-3.4 列在 N7 节点 covers 中，但拆票表 `tasks.md` 与票面 covers_ac 均把 AC-3.4 归 TK-10（真机飞书群），本票不重复结项；见 `report-backend.md` 的 FAIL 说明。

## 4. 脚本落点

- `web/e2e/bot-exec.spec.mjs`：本票新增，自启隔离实例 + 系统 Chrome 1440×900 真机断言，逐条打印 `[AC-x.y] PASS/FAIL`，退出码 0/1；日志落 `build/.e2e-frontend-home/server.log`。
