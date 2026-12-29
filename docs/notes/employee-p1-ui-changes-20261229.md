# 员工 P1 · UI 改造点与断言规格（收敛定稿 · 2026-12-29）

> 状态：已按双方评审结论收敛（选项 A + B1/B2/B3 + M1～M7）。
> 基线：`65b7b38`；需求分支：`feature/20261229/2bff5a27`。
> 证据口径：**「原型实测」** = 对 `docs/ui-design/prototype/employees-p1.html` 的脚本断言；**「真实页面实测」** = 对真实 `/employees` 页面注入测量（`web/e2e/` Playwright 脚本）。未真机验证的能力一律标「未证」，不得写成「已验证」。

## 1. 布局基线

### 1.2 移动底栏

- 真实基线：`web/src/components/ui/BottomNav.vue:35-56`、`:93`。
- 移动底栏为 **3 项「首页 / 任务 / 设置」**、**高 57h**、**3 列**、字号 **`10.5px`**（对应 `text-[10.5px]`）；高亮只落在 3 项之一（当前路由归属）。
- 原型 `employees-p1.html`、校验脚本 `_verify-employees-p1.mjs` 与本节三方一致；原 4 项写法与「员工 / 仪表盘」高亮断言已删除。
- 登记：**如要第 4 项，须先改真实 `BottomNav.vue` 并跑全量 e2e（本需求不采纳）**。员工入口放首页或侧栏，不新增底栏项。

### 1.3 桌面骨架与抽屉

- 侧栏 256px（原型 196px 缩放仅用于 1366 视口预览），主区可滚动；抽屉从右侧滑出（宽 420px，移动端最大 92vw）。
- 原型工具栏（桌面/移动切换、浅/深主题切换）不属于产品 UI，不计入 token 审计。

## 2. T-00 设计基线收敛（先行独立提交）

- **T-00 施工前**必须完成**真实页面实测**：在隔离端口 + 独立 `PIEQI_HOME` 下，对真实 `/employees` 页面用 Playwright 注入测量字号 / padding / 圆角 / 主色操作数，并把空间账回填到本文件 §2.1；预算值不得冒充实测值。
- **不删除** `web/src/styles/tokens.css:60-64` 现有 `--radius-xs/sm/md/lg/xl`（4/6/8/12/16px）。
- 定义**新视图允许子集**：
  - 字号：`16 / 13 / 11`；`20` 仅统计数字例外；`10.5` 仅移动底栏例外（与 `BottomNav.vue` 同源）。
  - padding：`4 / 8 / 12 / 16 / 20`。
  - 圆角：`6 / 8 / 999`（胶囊）。
- **例外登记**：
  | 例外 | 值 | 位置 | 原因 |
  |---|---|---|---|
  | 移动底栏字号 | `10.5px` | `BottomNav.vue:93` / 原型 `.m-nav button` | 与真实底栏同源 |
  | 统计数字 | `20px` | 仪表盘「本周概览」 | 统计数字层级 |
  | 现有 radius token | 4/6/8/12/16px | `tokens.css:60-64` | 保留不删，仅新视图收敛到子集 |
- 本仓没有 `tokens.cjs` / `dom-skeleton.cjs` / `inject-preview.cjs`；真实页面注入测量脚本落在 `web/e2e/employees-tokens.spec.mjs`（TK-02 新建）。原型脚本 `_verify-employees-p1.mjs` 的 `tokenAudit()` 只负责**原型实测**。

### 2.1 空间账（实测回填）

| 视图 | 证据口径 | 字号 | padding | 圆角 | 主色操作数 | 状态 |
|---|---|---|---|---|---|---|
| 列表 / 配置 / 记忆 / 对话 / 会话 / 设置 / 仪表盘 / 抽屉 / 弹窗（浅色 + 深色） | 原型实测 | 16/13/11（20 统计例外、10.5 底栏例外） | 4/8/12/16/20 | 6/8/999 | 每屏 1 个主操作 | 已由 `_verify-employees-p1.mjs` 实测通过 |
| 真实 `/employees` 页面 | 真实页面实测 | 待 T-00 注入实测回填 | 待回填 | 待回填 | 待回填 | **未证**（T-00 施工前补） |

## 3. 改造点清单（T-00 + 27 项）

| 编号 | 位置 | 改造点 |
|---|---|---|
| T-00 | `tokens.css` / `DESIGN.md` / `web/e2e/employees-tokens.spec.mjs` | 设计基线收敛：保留现有 radius token、定义新视图允许子集与例外登记、真实页面注入测量先行并跑全量 e2e 基线 |
| T-A1 | `employees-p1.html` 移动底栏 | 改回 3 项「首页 / 任务 / 设置」、`10.5px`、57h、3 列；删除第 4 项「员工」与「仪表盘」高亮 |
| T-A2 | `_verify-employees-p1.mjs` 移动端断言 | 3 项断言；删除 `mt.btns === 4 && mt.on === '员工'` 与 `mt.on === '仪表盘'`；保留 57h / 3 项 |
| T-A3 | 员工详情页第二个 tab 与相关文案 | 统一称 **「对话」**（员工对话 / Web 对话入口），不再使用旧称；Web 对话与飞书同走 `bot_flow`，来源徽标只有「Web 对话 / 飞书」 |
| T-A4 | 原型/脚本/AC 选择器 | 统一 data-testid 命名（见 §6），脚本按 AC probe 断言，不并存第二套私有 id |
| T-B1 | 员工配置视图 | 配置草稿原子性：改动只入草稿、未保存提示、取消回滚为已保存配置并 toast、保存生效、超长（>2000 字）/ 非法拒绝且不落盘 |
| T-B2 | 员工配置视图 | 角色模板选择器 `role-template`（3 模板：数据问答 / 代码审查 / 需求助手，人设 / 职责 / 工具引导三段）；覆盖手改提示词用统一 `confirm-dialog`（非原生 confirm），随草稿回滚 |
| T-B3 | 对话 tab（原员工详情第二 tab） | 重构为 **「对话」**：左侧会话列表分组（置顶/今天/昨天/近7天）、右侧头部字段（员工/就绪态/沙箱徽标/会话 ID/模型/上下文/轨迹）、分段渲染、输入区、审批卡内嵌 |
| T-B4 | 对话消息 | 思考折叠 + 耗时、工具卡 + 详情弹窗 `emp-tool-detail`（完整请求参数与响应输出、复制、状态徽标）、正文、每段耗时、阶段提示 `chat-phase`；刷新后保留 |
| T-B5 | 对话输入区 | `#chatInp` / `#chatSend`；Enter 发送、Shift+Enter 换行、空消息拦截、字符计数、模型切换、建议芯片 `chat-suggest`（设为员工记忆 → PERSONAL +1） |
| T-B6 | 上下文检查器 `emp-context` | 只读聚合注入 prompt 全块 / 工具与 MCP / 沙箱 / 渠道 / 记忆文件 / 最近活动；绑定当前员工 + 当前会话 + owner；同员工两会话切换不串台；预览与注入逐字一致；给「去记忆 tab」跳转 |
| T-B7 | 记忆 tab | 文件列表 `memory-files`（SOUL/PROFILE/MEMORY/每日笔记，空态）、`##` 章节编辑（多匹配/无匹配歧义拒绝）、检索、导出 ZIP、导入干跑 preview 分类与确认后应用 |
| T-B8 | 设置页 | 按功能分 4 tab 归位（审批与自动化 / 流程包 / 连接与账号 / 外观与对话），**原 5 组全保留**并追加「MCP 服务」「对话偏好」= 7 组；MCP 注册表 CRUD / 启停 / 测试连接 / 删除二次确认；`chat-prefs` 默认开仅渲染 |
| T-C1 | 员工配置 · 工具（MCP） | `mcp-bindings` 勾选绑定、只读白名单只读展示、写工具不可勾为只读、空态 `mcp-empty` |
| T-C2 | 仪表盘 | 新增异常告警区块 `emp-abnormal-block`（有异常才出现、无异常隐藏）；只列卡死 / 孤儿；保留待审批 / 本周概览；不新建独立实时页、不加运行中区块、侧栏不挂告警 |
| T-C3 | 异常处置 | 行内软停 / 强停 / 回收 + 顶部「批量处置…」；批量处置先列影响清单（默认软停 / 不直接强停 / 孤儿回收），二次确认 `confirm-dialog` + `cfm-ok` / `cfm-cancel`；确认后卡死保留「已请求软停」禁用态、孤儿回收；取消不变 |
| T-C4 | 健康抽屉 `emp-health` | 聚合检查项（员工配置完整性 / MCP 连接 / 渠道 / 沙箱 doctor），每项 `{status, message, action?}`；打开 / 刷新实时请求 |
| T-C5 | 最近活动 `emp-activity` | 成功率与来源徽标（Web 对话 / 飞书），明确标注同口径统计、无 debug 隔离 |
| T-D1 | 会话管理（`/tasks`） | 按员工 / 渠道 / 来源筛选、标题 / ID 搜索、服务端分页；`session-row` 原地改默认模型并落盘、跳会话页；来源徽标 Web 对话 / 飞书；不新建 `/sessions` 列表页 |
| T-D2 | 轨迹导出 | 对话头「轨迹」导出纯文本，按执行顺序含各段与 superseded 标记，UI 显示每段耗时；只读、越权 403 |
| T-D3 | 角色模板选择器 | `role-template` 可见、保存回显、取消覆盖提示词不变、取消配置回滚模板 |
| T-D4 | 渠道健康 | 长连接 / webhook 状态与最近重连窗口；断线明确状态；无渠道显示未绑定 |
| T-D5 | 配置测试入口 | 模型 / 渠道单项测试（延迟 / 可用性），失败可读 |
| T-D6 | 对话偏好 | 设置页「对话偏好」分组 `chat-prefs`：显示思考 / 显示全部轮次（默认开，localStorage 即可，只影响渲染不影响落库） |
| T-D7 | 排障 FAQ | `docs/notes/employee-debug-faq.md`：日志开启方式 + 症状 / 可能原因 / 排查入口表（含 Web 对话入口） |
| T-D8 | MCP 测试连接 | 返回延迟 + 工具清单 + 可读错误；删除 MCP 走统一确认弹层 |
| T-D9 | 仪表盘异常告警区块 | 与 T-C2 / TK-D4 统一口径：仪表盘新增异常告警区块（有异常才出现、无异常隐藏），不新建独立实时页、不加运行中区块、侧栏不挂告警 |
| M6 | `web/e2e/employees.spec.mjs:196` | 现有 `origin_channel === 'debug'` 断言纳入 P1 改造清单并改掉（执行期改代码）：改为真实入口断言（Web 对话 `OriginChannel=web` / 飞书同口径、无 debug 来源标记） |

## 4. 术语与计数（M7）

- 员工详情第二个 tab 统一称 **「对话」**；全文不把员工对话称为旧称。
- 设置页分组计数：**原 5 组 + 新增 2 组 = 7 组**。原 5 组为 `SettingsPage.vue:281/436/558/656/684` 的「审批与自动化 / 流程包 / 连接与账号 / 外观与偏好 / 数据与关于」，新增「MCP 服务」「对话偏好」；按功能分 4 tab 归位但不删旧组。
- 实测表述：明确区分**原型实测**与**真实页面实测**；未真机验证标「未证」。

## 5. tokenAudit 覆盖（M3）

`tokenAudit()` 遍历以下全部视图 / 抽屉 / 弹窗，并在浅色与深色主题各跑一遍：

| 覆盖对象 | 选择器 / 标记 | 断言 |
|---|---|---|
| 配置 | `#view-config` / `emp-config-draft` | 字号 / padding / 圆角落在允许子集；一屏一个主操作 |
| 记忆 | `#view-memory` / `memory-files` | 同上 |
| 对话 | `#view-chat` / `chat-panel` / `chat-msg-ai` | 同上 |
| 会话 | `#view-sessions` / `session-row` | 同上 |
| 设置 | `#view-settings` / `chat-prefs` | 7 组 = 原 5 + 新 2；4 tab |
| 仪表盘 | `#view-dashboard` / `emp-abnormal-block` | 20px 统计例外；告警区块仅异常时出现 |
| 抽屉 | `emp-context` / `emp-health` | 同上 |
| 弹窗 | `confirm-dialog` / `emp-tool-detail` | 同上 |
| 深色主题 | `html[data-theme="dark"]` | 对等切换、阴影 none、token 审计同样通过 |

## 6. 选择器统一（M4）

| 用途 | AC probe / 脚本选择器 |
|---|---|
| 记忆文件列表 | `memory-files` |
| MCP 绑定 | `mcp-bindings` |
| MCP 空态 | `mcp-empty` |
| 角色模板 | `role-template` |
| AI 回复 | `chat-msg-ai` |
| 工具卡 / 详情 | `chat-tool-card` / `emp-tool-detail` |
| 对话面板 / 会话列表 | `chat-panel` / `chat-conv-list` |
| 输入 / 发送 / 建议 | `#chatInp` / `#chatSend` / `chat-suggest` |
| 阶段提示 | `chat-phase` |
| 上下文检查器 | `emp-context` |
| 异常区块 / 行 | `emp-abnormal-block` / `emp-abnormal-item` |
| 健康抽屉 | `emp-health` |
| 最近活动 | `emp-activity` |
| 会话行 | `session-row` |
| 确认弹层 | `confirm-dialog` / `cfm-ok` / `cfm-cancel` |
| 对话偏好 | `chat-prefs` |
| 配置草稿 / 取消 | `emp-config-draft` / `emp-config-cancel` |

原型、脚本、AC probe 三处一致；不出现与 AC probe 不同的私有 id 作为唯一断言入口。

## 7. 断言规格

### 7.1 移动底栏

- 底栏按钮数 = 3，文案依次为「首页 / 任务 / 设置」，无第 4 项「员工」。
- 底栏高 57px、3 列（`grid-template-columns: repeat(3, 1fr)`）、按钮字号 `10.5px`。
- 高亮仅落在 3 项之一；不得出现「仪表盘」高亮。

### 7.2 批量处置与危险操作确认（M2）

- 2 条异常（1 卡死 + 1 孤儿）时点「批量处置…」→ 打开 `confirm-dialog`，列出影响清单（默认软停 / 不直接强停 / 孤儿回收）。
- 点 `cfm-cancel`：弹层关闭，列表仍为 2 条（状态不变）。
- 点 `cfm-ok`：卡死仍保留为「已请求软停」禁用态（不删除条目），孤儿被回收；断言命中确认后的列表状态。
- 四类危险操作均需确认弹层 + 取消分支：
  1. 强停（`hard-stop`）：点确认前取消不改状态；确认后条目消失 / 终态一致。
  2. 回收（`recycle`）：取消不变；确认后回收。
  3. 批量处置（`batch-dispose`）：见上。
  4. 删除 MCP（`mcp-delete`）：取消不删除；确认后删除并解除绑定。

### 7.3 上下文作用域（B2）

- 检查器 `emp-context` 绑定「当前员工 + 当前会话 + owner」。
- 同员工两个会话（`c1` / `c2`）切换：块内容随会话变化，切回后恢复，不串台。
- 预览与注入逐字一致（同一 `promptBlocks` 组装函数）。

### 7.4 选择器与 token

- 脚本按 AC probe 断言；扫描原型不存在第二套私有 id 命名。
- `tokenAudit()` 覆盖 §5 全部对象与深色主题，字号 / padding / 圆角落在允许子集（例外见 §2）。

## 8. 验收命令

```bash
# 需求规划稿 76 条 AC 验法块闸门
node web/scripts/ac-gate.mjs --stdin < docs/notes/employee-p1-requirement-plan-20261229.md

# 原型实测（静态 + 逻辑 + tokenAudit）
node docs/ui-design/prototype/_verify-employees-p1.mjs
```

## 9. 未证与待回填

- 真实 `/employees` 页面注入实测（空间账 §2.1 第二行）：**未证**，T-00 施工前由 TK-02 补建 `web/e2e/employees-tokens.spec.mjs` 后回填。
- `web/e2e/employees.spec.mjs:196` 的 debug 断言改造属 M6，由执行期 TK-B2 改代码，本阶段只登记不修改测试代码。
