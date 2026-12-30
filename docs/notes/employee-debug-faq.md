# 员工排障 FAQ（日志开启方式 + 症状 / 可能原因 / 排查入口）

> 适用对象：使用员工（Web 对话 / 飞书）时遇到异常的员工管理员。
> 口径：Web 对话与飞书走同一 `bot_flow` 入口（`OriginChannel=web` 与飞书同口径计入统计，无 debug 隔离）；员工详情第二个 tab 统一称 **「对话」**。

## 1. 常用入口速查

| 入口 | 路径 / 选择器 | 用途 |
|---|---|---|
| Web 对话入口 | `/employees` → 选择员工 → **「对话」** tab（`chat-panel` / `chat-conv-list`，输入 `#chatInp` / `#chatSend`） | 与员工对话、看分段回复 / 工具卡（`chat-tool-card` / `emp-tool-detail`）、内嵌 L2 审批卡、错误卡、导出轨迹 |
| 上下文检查器 | `/employees` → 员工 → 对话页上下文（`emp-context`） | 只读查看注入 prompt 全块、生效工具（含 MCP 绑定）、沙箱开关、渠道绑定、记忆文件清单、最近活动；绑定「当前员工 + 当前会话 + owner」 |
| 健康抽屉 | `/employees` → 健康（`emp-health`） | 聚合检查项（员工配置完整性 / MCP 连接 / 渠道 / 沙箱 doctor），每项 `status + message + action`；打开 / 刷新实时请求 |
| 记忆 tab | `/employees` → 员工 → 「记忆」tab（`memory-files`） | 查看 / 编辑 `SOUL.md` / `PROFILE.md` / `MEMORY.md` / 每日笔记；章节级编辑；检索 / 导入导出 |
| 员工配置 tab | `/employees` → 员工 → 配置（`emp-config-draft` / `emp-config-cancel` / `mcp-bindings` / `role-template`） | 提示词、角色模板、MCP 绑定、沙箱开关；草稿 → 保存生效，取消回滚 |
| 最近活动 | `/employees` → 员工 → 最近活动（`emp-activity`） | 成功率与来源徽标（Web 对话 / 飞书） |
| 仪表盘异常告警 | `/dashboard` → `emp-abnormal-block` / `emp-abnormal-item` | 有异常才出现：卡死 / 孤儿任务，行内处置与「批量处置…」 |
| 会话管理 | `/tasks`（`session-row`） | 按员工 / 渠道 / 来源筛选与标题 / ID 搜索；来源徽标 Web 对话 / 飞书；原地改默认模型 |
| 对话偏好 | `/settings` → 对话偏好（`chat-prefs`） | 「显示思考」「显示全部轮次」开关（默认开，只影响渲染不影响落库） |
| 诊断日志导出 | `/settings` → 数据与关于 → 诊断日志 → 导出（或 `GET /api/diagnostics/export`） | 导出最近 7 天日志 zip（含 `meta.json`） |

## 2. 日志开启方式

### 2.1 调整日志级别 / 格式

- 配置文件 `config.yaml` 的 `server.mode`：
  - `debug`（默认，见 `config.example.yaml`）：控制台彩色 + **DEBUG** 级别，日志文件为可读文本（无 ANSI 色码）。
  - `release`：控制台 + 文件均为 JSON 格式，**INFO** 级别。
- 可用环境变量覆盖：`PIEQI_SERVER_MODE=debug`（或 `release`）；配置文件路径可用 `PIEQI_CONFIG` 指定，数据根可用 `PIEQI_HOME` 指定（默认 `~/.pieqi`）。
- 修改 `server.mode` 后需重启服务生效。

### 2.2 日志落盘位置

- 服务日志按天滚动：`<数据根>/logs/pieqi-YYYY-MM-DD.log`，其中数据根 = `$PIEQI_HOME`（未设置时为 `~/.pieqi`）。
- 进程同时写控制台（stderr）与上述文件；文件 sink 建不起来（磁盘 / 权限问题）时会**降级为仅控制台**，此时表现为「端口在听但日志零增长」，见 §3 对应行。
- Claude SDK 桥日志默认落在 `<数据根>/bridge.log`。

### 2.3 导出诊断日志（员工无需登服务器）

- 页面：`/settings` → 「数据与关于」→ 「诊断日志」→ 点「导出」，下载最近 7 天日志 zip（`pieqi-diagnostics-<时间戳>.zip`），内含 `meta.json`（服务模式、启动时间、运行时长、任务 / 员工数等）与按日期命名的日志文件。
- 接口：`GET /api/diagnostics/export`（内网或携带有效外链 token；外网无凭据 401）。
- 没有任何日志文件时也会生成只含 `meta.json` 的 zip —— 「没有日志」本身即排查线索，请确认 `PIEQI_HOME` 是否指向了另一个数据根。
- 日志里可能含项目路径、任务标题等私有信息，转发前请脱敏。

### 2.4 复现问题时的建议顺序

1. 先确认 `server.mode=debug` 并重启，让 DEBUG 细节落盘。
2. 在 Web 对话入口（`/employees` → 「对话」tab）复现一次，记录时间点、员工、会话 ID、来源（Web 对话 / 飞书）。
3. 用「上下文检查器 `emp-context`」核对注入 prompt / 工具 / 沙箱 / 渠道 / 记忆清单。
4. 用「健康抽屉 `emp-health`」跑一次实时检查，按 `action` 跳修复入口。
5. 仍无法定位时从设置页导出最近 7 天诊断日志。

## 3. 症状 / 可能原因 / 排查入口表

| 症状 | 可能原因 | 排查入口 |
|---|---|---|
| Web 对话发送后无回复 / 一直转圈 | 服务未启动或未就绪；未通过鉴权（401）；员工未启用 / 渠道未绑定；项目锁排队中 | `/employees` → 「对话」tab（`chat-panel`、错误卡）；`/tasks` 看任务是否 running / 排队；`emp-health` 看渠道与配置状态；日志搜任务 ID |
| 点击发送提示鉴权失败 / 外网 401、403 | 无域名场景外链 `?token=` 过期；有域名需 Cloudflare Access JWT；非管理员访问管理接口 403 | 重新获取外链 token 或检查 CF Access 登录态；`emp-health` 渠道项；日志审计记录 |
| Web 对话与飞书表现不一致，怀疑走了旧「调试」入口 | 旧 `POST /api/bots/:id/debug` 已废弃；两者应同走 `bot_flow`（`OriginChannel=web` / 飞书同口径，无 debug 来源与统计隔离） | `/tasks`（`session-row`）看来源徽标是否为「Web 对话 / 飞书」；`emp-activity` 看来源分布；日志搜 `bot_flow` |
| 对话里看不到思考过程 / 看不到全部轮次 | 设置页「对话偏好」中「显示思考」或「显示全部轮次」被关闭（仅影响渲染，不影响落库） | `/settings` → 对话偏好（`chat-prefs`）重新打开；刷新页面后已落盘消息仍在 |
| 回复里没有工具调用，或绑定的 MCP 工具不生效 | 员工未绑定该 MCP server；沙箱模式下 http/sse MCP 被过滤（日志 `sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled`）；server 未启用 | `/employees` 配置 → `mcp-bindings` 检查绑定并保存；`emp-context` 看生效工具；健康抽屉 `emp-health` 的 MCP 连接项；日志搜 `sandbox_mcp_` |
| 工具调用卡在「等待审批」 / 重复 approve 报 no pending | `waiting_input` 分两类：`approval`（进程活）与 `choice`（进程死，需 `--resume`）；重复批准按幂等应视为成功；L3 硬边界必须 PWA 人工，Web 对话不可豁免 | 对话内审批卡（允许一次 / 拒绝）；`/dashboard` 待审批；日志搜 `agent_perm`；若审批已 settled 前端改投 `approve_same` |
| 仪表盘出现异常告警（卡死 / 孤儿任务） | 卡死：任务 running 且长空窗无事件（沿用 stalled >30min 口径）或工具挂起 / 审批超时未决；孤儿：running 但无活跃 adapter / 轮次 | `/dashboard` → `emp-abnormal-block` 行内处置或「批量处置…」（先列影响清单，默认软停 + 二次确认 `confirm-dialog` / `cfm-ok` / `cfm-cancel`）；健康抽屉 `emp-health` |
| 创建任务 500 / 端口在听但日志零增长 | 用仓库内 exe 当服务跑：Windows Low 完整性 ⇒ 写不了 `~/.pieqi`（日志 sink 建不起会静默降级为仅控制台） | 改用安装位 `~/.pieqi/bin/` 的 exe 或 `restart.bat`；确认 `<数据根>/logs/` 是否增长；导出诊断日志查看 `meta.json` 的 `server_mode` / 运行时长 |
| 日志里找不到某天的记录 / 导出包为空 | 只导出最近 7 天（按文件名日期挑选）；`PIEQI_HOME` 指向了别的数据根；服务刚启动还没写日志；磁盘 / 权限导致文件 sink 降级 | 检查 `<数据根>/logs/pieqi-YYYY-MM-DD.log` 是否存在并增长；核对 `PIEQI_HOME` / `PIEQI_CONFIG`；设置页重新导出并看 `meta.json` |
| 记忆不生效 / 写了记不住 / 提示写入失败 | 记忆由宿主写入（沙箱任务内写 `~/.pieqi/bots/<id>/memory/` 会被拒绝，属预期）；`PERSONAL` 仅当前 owner 可见（`lark:<OriginIdentity>` / Web 为 `web:<OriginIdentity>`）；章节编辑无匹配或多匹配会拒绝写入；注入超预算按 LRU 省略并在块尾披露 | `/employees` → 记忆 tab（`memory-files`）检查文件与章节；`emp-context` 看记忆文件清单与注入块；日志搜记忆提取 / 写入记录 |
| 上下文检查器内容与实际注入不一致 / 切换会话串台 | 检查器需绑定当前员工 + 当前会话 + owner（`owner_key` / `identity` / `conversationId`）；同员工两会话切换应随会话变化 | `/employees` → `emp-context` 切换会话核对；`GET /api/bots/:id/prompt-preview` 带作用域参数与真实注入逐字比对 |
| 模型或渠道不可用 / 最近活动成功率骤降 | 模型配置错误、凭据失效、渠道长连接 / webhook 断线；模型 / 渠道单项测试失败 | `emp-health` 的 status / message / action 跳转修复；设置页模型 / 渠道单项测试（延迟 / 可用性）；`emp-activity` 成功率与来源徽标；日志搜渠道重连 |
| 员工配置保存失败 / 提示词无法保存 | 提示词超过 2000 字或含非法输入（服务端同样拒绝且不落盘）；引用了不存在的 MCP server（400）；改动仅在草稿未点保存 | `/employees` 配置 tab 看 `emp-config-draft` 错误提示；取消配置（`emp-config-cancel`）回滚为已保存配置；日志搜保存请求错误 |
| 会话管理里找不到某次 Web 对话 | 筛选了其他员工 / 渠道 / 来源；无独立 `/sessions` 列表页（已统一到 `/tasks`） | `/tasks`（`session-row`）清空筛选，按标题 / ID 搜索，确认来源徽标为「Web 对话」 |
| 轨迹导出为空 / 403 | 任务无事件可导出；越权访问返回 403；导出只读，不改变任务状态 | 对话头「轨迹」或任务页导出；确认当前账号权限；日志搜轨迹导出请求 |
| 沙箱相关报错 / 工具读写受限 | 沙箱策略按预期拒绝宿主路径读写（如写 `~/.pieqi/bots/<id>/memory/`、读未授权路径）；MCP http/sse 在沙箱被过滤；只读白名单仅任务级 resolver 生效，写工具 / 未知工具默认 L2，L3 必须人工 | `emp-health` 沙箱 doctor 项；`emp-context` 看沙箱开关与生效工具；日志搜 `sandbox_` 原因码；`/dashboard` 异常告警 |
