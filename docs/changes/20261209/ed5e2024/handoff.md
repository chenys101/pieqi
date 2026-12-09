# Handoff · 飞书智能体执行配置与项目内对话

> 需求 id `ed5e2024-a254-4f20-b9a8-998abd8c88c0` · 集成分支 `feature/20261209/ed5e2024`
> 本文件由 **N1 / TK-01** 落地后写回（结论 + 证据）。后续票 Start 请「只读本文 + covers_ac 相关代码」，
> 不要把前票 transcript 整段塞进上下文。各票结论可续写「票级结论」小节。

## Goal / 范围

TK-01（N1 唯一票）：扩 Bot 执行配置 —— **模型 + 存储 + API 一次改完**，避免 API 与 store 短暂不一致。
覆盖 **AC-1.1、AC-1.2**。
**不含**：设置页表单（TK-02）、飞书入口 / 建任务（TK-04/05）、会话 / 锁 / 闸门（TK-06~09）、隔离验收（TK-10/11）。

## Decisions（本票拍定的实现口径）

1. `Bot.ExecConfig` 是**值类型** `model.BotExecConfig`，`json:"exec_config"` 无 `omitempty` → 每台 Bot 永远带五键对象。
   五字段：`agent` / `model` / `project_path` / `conversation_enabled` / `allowed_users`。
2. `BotExecConfig.MarshalJSON`：nil `allowed_users` 序列化为 `[]` 而非 `null`（否则 AC-1.1 的 `Array.isArray` 判据不成立）。
   存量 `index.json` 缺该对象 → 反序列化零值 = 「未配置」，**无迁移脚本**；重新序列化仍补齐五键。
3. `BotPatch.ExecConfig *model.BotExecConfig` = **整体替换**：`nil` = 不改；非 nil = 整个对象赋值（对象里没给的字段归零值 = 显式清空）。
   `index.json` 读写随结构体字段自动生效（无迁移、无兼容代码）。
4. **GET `/api/bots` 无需改 handler**：`List()` 返回 `[]model.Bot` 自带 `exec_config`。
   **PATCH `/api/bots/:id`** body 增 `exec_config`（指针）；校验通过后才 `Update`。
5. `validateExecConfig(cfg, allowedRoot)`（`internal/api/bots.go`）：`project_path` 空 = 未配置（合法、可清空，不回落 cwd）；
   非空必须「绝对路径 / 存在 / 是目录 / 无 `..` 段 / 解析后不越出允许根目录」。
   校验失败 → **400 且不落盘**（在 `Update` 之前返回，整份配置保持原值，AC-1.2 assert）。
   顺带 `AllowedUsers` 去空白 / 去空项 / 去重（requirement UC-1「重复项去除」）。
6. `allowedRoot` 当前传 `""`（无配置化工作区根）：默认以 `project_path` 自身所在目录为允许根，防符号链接把 agent 带到磁盘别处。
   **函数已支持显式根**，日后接入「允许根目录」配置只需在 `updateBot` 传入实际根，校验逻辑不动。
7. **POST `/api/bots` 不接收 `exec_config`**（design §5.2 只列 GET/PATCH）；新 bot 先创建、再 PATCH 配置。

## Constraints（本票守住的硬规则）

- 只改 3 个源文件：`internal/model/bot.go`、`internal/core/bots_store.go`、`internal/api/bots.go`（+3 个 `*_test.go`）。
  `router.go` **未改**（曾计划加注入字段，因会引发 CRLF 全文件 churn 且生产无处接线，改为函数参数 + 定向单测覆盖，已还原）。
- 自测 = 定向单测 / 组件测，**不起服务、不编前端、不产出 exe**（交付约定）。
- 不 `push`、不动 `main`、不改基线；提交后再合并回需求分支。

## Current state（含命令证据）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| model | `internal/model/bot.go` | `BotExecConfig` 五字段、`Bot.ExecConfig` 值字段、`MarshalJSON` |
| core | `internal/core/bots_store.go` | `BotPatch.ExecConfig` + `Update` 整体替换 |
| api | `internal/api/bots.go` | `updateBot` 接收 `exec_config`、`validateExecConfig` / `dedupUsers`；`listBots` 注释点明 AC-1.1 |

**验法（默认环境，default env；均为 EXIT=0）**

- `go test ./internal/api -run TestBotExecConfig` → `ok pieqi/internal/api`
  用例：`ListBotsHasAllFiveKeys`(AC-1.1) / `PatchRoundTrip` / `RejectInvalidProjectPath`(AC-1.2，4 子用例：不存在 / 是文件 / `..` / 相对路径) / `AllowedRootContainment` / `NilPatchLeavesUntouched` / `EmptyProjectPathAllowed` / `AllowedUsersDedup`。
- `go test ./internal/core -run TestBotsStoreExecConfig` → `ok pieqi/internal/core`（`RoundTrip` / `OverallReplacement` / `DefaultEmpty`）
- `go test ./internal/model -run TestBotExecConfig` → `ok pieqi/internal/model`（`JSONShape` / `LegacyCompat`）
- 全量回归 `go test ./internal/...` → **EXIT=0，全绿**（agent/api/auth/channel/config/core/larkreg/logging/model/store/workflow 均 ok）。

**证据补充 / 降级项（如实记录，不写 PASS）**

- `TestBotExecConfigRejectSymlinkEscape` 在本机（Windows）`os.Symlink` 报
  `A required privilege is not held by the client` → **SKIP**（建目录符号链接需特权/开发者模式）。
  越界判定主路径已由 `TestBotExecConfigAllowedRootContainment`（显式根内放行 / 根外拒绝）与
  `RejectInvalidProjectPath/dotdot_traversal` 覆盖，**不依赖符号链接**；符号链接仅是最易触发该分支的一种输入。
- `go test ./cmd/pieqi` 因 `web/embed.go` 的 `//go:embed all:dist`（本 worktree 无 `web/dist`）setup failed —— 前端未构建的**既有前置条件**，与本票无关；本票按交付约定只跑 `internal` 单测，未编前端 / 未起服务。

## Next（下游票怎么接）

- **TK-02（设置页）**：从 `GET /api/bots` 取 `bot.exec_config` 五键回填；保存用 `PATCH /api/bots/:id` 的 `exec_config`（整体替换，**五字段一起发**，漏字段会被清空）。响应恒不含 `app_secret`。
- **TK-04 / TK-05（飞书入口 / 建任务）**：读 `Bot.ExecConfig` 的 `Agent/Model/ProjectPath/AllowedUsers/ConversationEnabled` 做准入与建任务。
  `validateExecConfig` 在 `internal/api` 包（core 不可反向依赖 api），core 侧的「未配置预检」需自建（design §4 AC-2.2），不要试图 import api。
- **配置化「允许根目录」** 目前未接线（`updateBot` 传 `""`）；若 TK-10 验收要收紧，改 `updateBot` 传实际根即可，`validateExecConfig` 不用动。

## Watch outs

- `exec_config` 是**整体替换**：PATCH 时对象里没给的字段归零值，别只发单字段去「改一项」。
- `allowed_users` 恒为数组（不会是 `null`），前端类型按 `string[]`。
- `model.Bot` 因含 `[]string` 字段**不再可比较**（不能 `==`、不能作 map key）；本票已 grep 确认全仓无此类用法，下游别引入。
- `project_path` 空串 = 未配置（合法保存）；AC-2.2 的「未配置拒绝建任务」在 TK-04，不在本票范围。
- **GOTMPDIR**：AGENTS #4 的 `build/.gotmp` 只对 `go build` 必要；跑 `go test` 时把 `GOTMPDIR` 塞进 git 工作区会让若干依赖「临时目录在仓库外」的测试（checkpoint / journal / msys sh）失败。本票验法一律用**默认环境**。

## 票级结论（续写用）

| 票 | 节点 | covers_ac | 结论 | 证据 |
|---|---|---|---|---|
| TK-01 | N1 | AC-1.1、AC-1.2 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见上「Current state」 |
| TK-02 | N2 | AC-1.3 | **完成**（已并入 `feature/20261209/ed5e2024`） | 见下「TK-02 结论」 |

## TK-02 结论（设置页执行配置表单）

**改动落点**

| 文件 | 内容 |
|---|---|
| `web/src/types/api.ts` | 新增 `BotExecConfigDto` 五字段；`BotDto.exec_config` 必填（与 AC-1.1 对齐） |
| `web/src/services/api/bots.ts` | `updateBot` 接 `execConfig` → `exec_config`；注释固定「整体替换、必须五键」 |
| `web/src/features/settings/components/BotExecForm.vue`（新增） | 五字段表单；管理员与成员的就地编辑共用 |
| `web/src/features/settings/components/RobotList.vue` | 编辑态读出 `exec_config` 回填；保存发全量五键；成功后按响应回显并保持表单打开；400 错误就地显示 |
| `web/src/features/settings/components/RobotList.spec.ts`（新增） | 5 个组件用例 |

**验法（EXIT=0）**

- `cd web && npm run typecheck` → 通过（含 `tsconfig.e2e.json`）
- `cd web && npm run test -- RobotList` → 1 file / 5 tests 全绿
- 全量 `cd web && npm run test` → 57 files / 557 tests 全绿
- `cd web && npm run build` → 通过（验证 SFC 模板能在生产编译下工作；未编 Go、未起服务，符合交付约定）

**给 TK-11（真机 e2e）的探针**

- 表单根：`.bot-exec-form`（在编辑面板内，点「配置」后出现）
- 字段：`.exec-agent`（input）、`.exec-model`（input）、`.exec-path`（input）、`.exec-conversation`（button，`aria-checked`）、`.exec-allowed`（textarea，一行一个）
- 保存成功：`[data-testid="bot-exec-saved"]`（同时带 `.bot-exec-saved`），文案「已保存」；**表单保存后不关闭**，回显可当场断言
- 无 secret：表单内无 `input[type=password]`，也没有 name/id/autocomplete 含 `secret` 的控件；`updateBot` 请求体不含 `app_secret`
- 陷阱：`web/e2e/mock-api.mjs` 目前**写操作一律 405**，且 `botsResponse = { bots: [] }`。TK-11 若要验「保存后回显」，必须给夹具补一台带 `exec_config` 的 bot 并让 PATCH 可回写（或改走真实隔离实例，不要打 :3000 现场）。

**口径提醒**

- 允许名单在「空白 / 中英文逗号 / 中英文分号」处切分，保存前去空去重（与服务端 `dedupUsers` 同口径）；回显以服务端返回值覆盖本地草稿。
- `project_path` 留空＝未配置（合法保存）；非法路径由服务端 400，前端只展示服务端文案，不另做一套校验（避免口径分叉）。
- AppSecret：本表单不含该字段；「一键创建 / 手动配置」弹层里的一次性 secret 输入是既有创建流程，不属于执行配置回显（AC-1.3 的 `form.exec_secret` 指执行配置表单）。

