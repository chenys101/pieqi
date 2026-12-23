# Intent · 员工管理台 MVP（命令审批 / 沙箱开关 / 提示词注入 / 管理页 / 调试台）

> 章程 `ssdd-8` · 第 1 章（Intent）· 需求 id `39bcf023`（分支 `feature/20261223/39bcf023`）
> 输入：`docs/notes/bot-product-plan.md` v1.2（D1～D7 已决策，2026-12-23）+ 会话 ddbbde0e 排查评审
> 上游已落地：`docs/changes/20261209/ed5e2024/`（BotExecConfig / bot_flow / Conversation 层）
> 本章只对齐诉求：不写 AC、不写 UC、不写技术方案、不拆票。

## 1. 背景与现状（代码事实，2026-12-23 核实）

| 事实 | 位置 | 后果 |
|---|---|---|
| 审批推送写「回复 /approve 或 /deny」，但 IM 无解析：非隧道命令全进 botFlow 建新任务 | `core/bridge.go handlePieqiMessage`、`agent_perm.go notifyApproval` | 飞书回 /approve 建出 prompt="/approve" 的新任务；IM 审批无闭环 |
| `Bot.SysPrompt` 全链路存在但**零消费者** | `model/bot.go`；S0-S1 R2 / S3 §4.2 曾设计注入 | UI 承诺「已设预设提示词」不生效（欠账） |
| `GET /api/bots` 明文下发 SysPrompt | `api/bots.go listBots` 直接下发 model.Bot | S3 缺口 C4 未闭合 |
| bot 建任务不设 SandboxMode | `core/bot_flow.go` | 沙箱策略对 IM 不生效 |
| bot 任务 prompt 只有裸文本，无发送者上下文 | `core/bot_flow.go` | agent 不知道谁在问 |
| Bot 管理嵌在设置页，无独立路由；无页面调试 | `web/src/pages/SettingsPage.vue` | 调 bot 必须往返飞书 |
| 群聊/单聊准入、幂等、项目锁、Conversation→Topic→Turn 已落地 | ed5e2024 | 地基齐全，本需求不重做 |

## 2. 诉求对照（MVP 七件，规划 §7）

| # | 诉求 | 标准表述 | 适配性 |
|---|---|---|---|
| I-1 | 命令注册表 + 文字审批 | IM `/` 命令与中文别名在进 botFlow 前统一拦截；/approve /deny 闭环待决审批（targeting、白名单、L3 拒绝、幂等回执） | 可做；审批决议复用 `runner.Intervene` 既有路径 |
| I-2 | /new /status /stop /help | 话题与状态命令；/new 关闭当前 active Topic | 可做；Topic 增 closed 状态 |
| I-3 | Bot 级沙箱开关 | exec_config 增 sandbox（默认关，D2）；bot 任务按开关写 SandboxMode | 可做 |
| I-4 | 发送者上下文 + SysPrompt 三级注入 | bot 任务 prompt 统一前缀块 L1+L3+CTX；print 路径对 bot 任务跳过全局 append 防重复 | 可做；注入与预览同源 |
| I-5 | 脱敏 / 回显 / 长度上限 | 列表与写响应只给 has_sys_prompt + sys_prompt_len；内网回显端点；2000 字上限（S3 已定案） | 可做 |
| I-6 | 调试任务 + 提示词预览 API | POST debug 走真实 bot_flow（OriginChannel=debug、不进 Conversation、统计隔离）；GET preview 返回组装块 | 可做；D7 真跑 |
| I-7 | /employees 管理页三视图 | 列表 / 配置 / 调试，按原型 `docs/ui-design/prototype/employees.html`（54 断言全绿）落地 | 可做 |

## 3. 边界（不做）

- 不做：记忆骨架、MCP 注册与绑定、角色模板库、飞书卡片审批（D5）、流式卡片、页内执行时间线（P1+）。
- 不做：L3 硬边界文字豁免（D1：必须 PWA）；调试任务安全豁免（项目锁/沙箱/审批同规则）。
- 不做：代码标识符改名（D6：产品/UI 称员工，代码保留 Bot）；多 bot 共享 profile；主动推送。
- 群聊保持必须 @bot；白名单默认拒绝沿用。

## 4. 仓库就绪度

主工作区存在 sandbox v5 未提交 WIP（55 文件），且**运行中的 :3000 二进制含该 WIP**
（exe mtime 2026-12-23 20:04 晚于末次提交 12-22）。故本需求在主工作区的需求分支上开发
（携带 WIP、只提交本需求文件），**不**从干净 worktree 构建（会回退现网行为）；
合回 main 待 WIP 提交后进行。基线对比以当前脏态为改前基线。