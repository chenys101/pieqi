# 员工 P1 明细需求规划（收敛定稿 · 2026-12-29）

> 状态：已按双方评审结论收敛（选项 A + B1/B2/B3 + M1～M7），可作为 SSDD 第 2/3/4 章基线。
> 基线代码：`65b7b38`；需求分支：`feature/20261229/2bff5a27`。
> 本稿共 **76 条 AC**（AC-1.1～AC-31.2），每条均带 `验法 / reach / probe / assert` 验法块。

## 1. 收敛结论与范围

- **选项 A（移动底栏）**：与真实 `web/src/components/ui/BottomNav.vue` 同源，保持 3 项「首页 / 任务 / 设置」、`10.5px`、高 57px、3 列；不新增第 4 项「员工」。原型、校验脚本、UI 改造点 §1.2 三方一致。
- **B1**：移动底栏原型/脚本 4 项与真实 3 项不一致，按选项 A 收敛。
- **B2**：上下文检查器绑定「当前对话员工 + 当前会话 + owner」；`GET /api/bots/:id/prompt-preview` 支持 `owner_key` / `identity` / `conversationId` 作用域参数；预览与真实注入逐字一致；同员工两会话切换不串台。
- **B3（文档自洽）**：
  1. 仪表盘口径统一：**仪表盘新增异常告警区块（有异常才出现、无异常隐藏），不新建独立实时页、不加运行中区块、侧栏不挂告警**；旧稿与此矛盾的表述已删除。
  2. 统计口径统一：**`OriginChannel=web` 与飞书同口径计入统计，无 debug 隔离**；旧统计隔离字段已删除，不再保留任何隔离开关。
  3. 会话管理入口 `reach` 为 **`/tasks`**（真实路由无 `/sessions` 列表页，见 `web/src/app/router.ts`）。
  4. 异常处置统一为 **「批量处置… + 影响清单 + 卡死默认软停 + 二次确认」**，旧回收按钮口径已删除。
  5. §9 待拍板 #4 / #11 已关闭并写明结论（见 §9）。
  6. 全部 76 条 AC 补齐验法块（`ac-gate` 全通过）。
- **M1**：配置保存原子性——改动只入草稿、取消回滚、保存才生效、超长/非法拒绝且不落盘；挂到 TK-B1（员工配置）与 TK-C1（MCP 绑定）。
- **M2**：2 条异常（1 卡死 + 1 孤儿）时批量处置先列影响清单，确认（`cfm-ok`）后卡死保留「已请求软停」禁用态、孤儿回收；取消列表不变；强停 / 回收 / 批量处置 / 删除 MCP 四类危险操作均有确认与取消分支。
- **M3**：`tokenAudit()` 覆盖配置 / 记忆 / 对话 / 会话 / 设置 / 抽屉 / 弹窗与深色主题；区分「原型实测」与「真实页面实测」，未真机验证标「未证」；保留 `tokens.css:60-64` 现有 radius token，定义新视图允许子集（字号 16/13/11、20 统计例外；padding 4/8/12/16/20；圆角 6/8/999 胶囊）并登记例外。
- **M4**：AC probe 与脚本选择器统一：`memory-files` / `mcp-bindings` / `role-template` / `chat-msg-ai` / `chat-prefs` / `emp-context` / `chat-panel` / `chat-conv-list` / `emp-tool-detail` / `emp-abnormal-block` / `emp-abnormal-item` / `emp-health` / `emp-activity` / `session-row` / `confirm-dialog` / `cfm-ok` / `cfm-cancel`。
- **M5**：补齐 AC 覆盖——配置草稿/取消回滚/保存/超长拒绝、无匹配章节拒绝、GLOBAL 与 owner 隔离、Enter/Shift+Enter、审批拒绝与重复 approve 幂等、刷新保留、复制/状态徽标、服务端分页、对话偏好与排障 FAQ、健康抽屉 status/message/action、写工具不可勾只读。
- **M6**：`web/e2e/employees.spec.mjs:196` 的 `origin_channel === 'debug'` 断言纳入 P1 改造清单（TK-B2 执行期改代码），改为真实入口断言（Web 对话 / 飞书同口径、无 debug 来源标记）。
- **M7**：术语与计数清理——统一称「对话」，旧称已清理；设置页分组计数更正为 **「原 5 组 + 新增 2 组 = 7 组」**（`SettingsPage.vue:281/436/558/656/684` 为原 5 组，新增「MCP 服务」「对话偏好」）；明确「原型实测」表述。

## 2. 需求与验收标准（76 条）

### UC-1 移动底栏同源（选项 A / B1）

  - **AC-1.1** 原型 `employees-p1.html` 移动底栏为 3 项「首页 / 任务 / 设置」、字号 `10.5px`、高 57px、3 列，无第 4 项「员工」，高亮仅落在 3 项之一。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/employees-p1.html`
    - assert：`"mobileNav.btns === 3 && labels == ['首页','任务','设置'] && fontSize == '10.5px' && no4thItem"`

  - **AC-1.2** 校验脚本 `_verify-employees-p1.mjs` 移动端断言改回 3 项，删除 `mt.btns === 4 && mt.on === '员工'` 与 `mt.on === '仪表盘'` 两处错误断言，并保留「底栏高 57 / 3 项」断言。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"asserts3Items && removedBtns4Employee && removedOnDashboard && height57"`

  - **AC-1.3** UI 改造点 `employee-p1-ui-changes-20261229.md` §1.2 移动底栏描述与真实 3 项一致（3 项 / 57h / 3 列），并登记「如要第 4 项须先改真实 `BottomNav.vue` 并跑全量 e2e（本需求不采纳）」。

    - 验法：`docs/notes/employee-p1-ui-changes-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-ui-changes-20261229.md`
    - assert：`"mobileTab3Items && 57h && 3cols && 4thItemNotAdopted"`

### UC-2 上下文检查器作用域与预览=注入（B2）

  - **AC-2.1** `GET /api/bots/:id/prompt-preview` 接受 `owner_key` / `identity` / `conversationId` 作用域参数，按作用域组装 blocks；无参调用保持向后兼容并明确标注作用域来源。

    - 验法：`internal/api/bots_test.go`
    - reach：`repo`
    - probe：`internal/api/bots.go`
    - assert：`"previewAcceptsScopeParams && defaultBackwardCompatible"`

  - **AC-2.2** 上下文检查器绑定当前对话员工 + 当前会话 + owner；同员工两会话切换时检查器内容随会话/owner 变化，不串台。

    - 验法：`web/e2e/employees-context.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-context"]`
    - assert：`"boundEmpAndConversationAndOwner && sameEmpTwoSessionsNoLeak"`

  - **AC-2.3** 校验脚本补「同员工两会话切换」与「预览与真实注入逐字一致」两条断言，需求 AC 同步补齐（不得只测 e1→e2 切换）。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"sameEmpTwoSessionsSwitch && previewEqualsInjectedVerbatim"`

  - **AC-2.4** 同员工两会话（不同 `conversationId` 或 owner）下预览内容可区分且与各自真实注入逐字一致；切换后不回退为另一会话内容。

    - 验法：`internal/core/bot_prompt_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_prompt.go`
    - assert：`"scopeByConversationAndOwner && previewEqualsInjectedPerSession"`

### UC-3 文档自洽清理（B3）

  - **AC-3.1** 仪表盘口径统一：TK-D4 / AC-4.3 / UI 改造点 T-D9 一致为「仪表盘新增异常告警区块（有异常才出现、无异常隐藏），不新建独立实时页、不在仪表盘加运行中区块、侧栏不重复挂告警」；删除 TK-D4 旧矛盾表述。

    - 验法：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - assert：`"dashboardAlertBlockUnified && noLivePage && noConflictTKD4"`

  - **AC-3.2** 统计口径统一：删除旧统计隔离字段，统一为「`OriginChannel=web` 与飞书同口径计入统计，无 debug 隔离」。

    - 验法：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - assert：`"oldStatsIsolationFieldRemoved && webAndIMSameStats && noDebugIsolation"`

  - **AC-3.3** 会话管理 AC-6.2 的 `reach` 由失效路由 `/sessions` 改为 `/tasks`（与 `web/src/app/router.ts` 一致）。

    - 验法：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - reach：`repo`
    - probe：`web/src/app/router.ts`
    - assert：`"ac62ReachEqualsTasks && noSessionsListRoute"`

  - **AC-3.4** 异常处置 AC-4.3 统一为「批量处置… + 影响清单 + 卡死默认软停 + 二次确认」，旧回收按钮口径已删除，并与 UI 改造点 §7 / 原型一致。

    - 验法：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - assert：`"ac43BatchDisposeWithImpactList && softStopDefault && confirmRequired"`

  - **AC-3.5** §9 待拍板 #4（只读白名单作用域）与 #11（debug 端点去留）按已定 AC 关闭并写明结论（#4 任务级 resolver 白名单、不改全局配置；#11 废弃 `POST /api/bots/:id/debug` 为正式入口，统一 Web 对话 / 飞书）。

    - 验法：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - assert：`"openQuestion4Closed && openQuestion11Closed"`

  - **AC-3.6** 需求规划稿全部 76 条 AC 均带 `验法 / reach / probe / assert` 验法块，无缺失。

    - 验法：`web/scripts/ac-gate.mjs`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - assert：`"all76AcsHaveBlocks && zeroMissingAssert"`

### UC-4 配置原子性与异常处置（M1 / M2）

  - **AC-4.1** 配置改动（沙箱开关 / 白名单 / MCP 绑定）只改草稿并显示未保存态，未保存前不落盘。

    - 验法：`web/e2e/employees-config.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-config-draft"]`
    - assert：`"draftOnly && unsavedHintShown && notPersistedBeforeSave"`

  - **AC-4.2** 取消配置后沙箱开关 / 白名单 / MCP 绑定 / 模板覆盖全部回滚为已保存配置，并有「已还原为已保存配置」反馈。

    - 验法：`web/e2e/employees-config.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-config-cancel"]`
    - assert：`"cancelRestoresAll && rollbackToastShown"`

  - **AC-4.3** 异常处置：仪表盘异常任务告警区块（有异常才出现、无异常隐藏）顶部提供「批量处置…」，点击后先列影响清单（默认软停 / 不直接强停 / 孤儿回收），经 `confirm-dialog` 二次确认（`cfm-ok` / `cfm-cancel`）；确认后卡死保留「已请求软停」禁用态、孤儿回收；取消列表不变。不新建独立实时页、不加运行中区块、侧栏不挂告警。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"batchDisposeWithImpactList && softStopDefault && confirmRequired && cfmOkAndCancel"`

  - **AC-4.4** 保存配置才生效并回显；提示词超过 2000 字或非法输入被拒绝且不落盘（服务端同样拒绝）。

    - 验法：`internal/api/bots_test.go`
    - reach：`repo`
    - probe：`internal/api/bots.go`
    - assert：`"savePersists && overlongRejected && invalidRejectedNoWrite"`

### UC-5 危险操作确认分支（M2 / I2）

  - **AC-5.1** 2 条异常（1 卡死 + 1 孤儿）时点批量处置弹二次确认并列出影响清单（默认软停 / 不直接强停 / 回收），取消后列表仍为 2 条。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"batchConfirmListsImpact && cancelKeeps2Items"`

  - **AC-5.2** 确认（`cfm-ok`）批量处置后：卡死仍保留为「已请求软停」禁用态（不删除条目），孤儿被回收，断言命中确认后的列表状态。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"stuckStaysSoftStoppedDisabled && orphanRecycled && cfmOkClicked"`

  - **AC-5.3** UI 改造点 §7 断言规格补 `cfm-ok` 点击；强停 / 回收 / 批量处置 / 删除 MCP 的确认与取消分支均入断言。

    - 验法：`docs/notes/employee-p1-ui-changes-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-ui-changes-20261229.md`
    - assert：`"assertSpecHasCfmOk && allDangerConfirmAndCancelBranches"`

### UC-6 设计令牌审计、实测与会话管理（M3 / B3）

  - **AC-6.1** `tokenAudit()` 覆盖配置 / 记忆 / 对话 / 会话 / 设置 / 抽屉 / 弹窗与深色主题，逐视图输出字号 / padding / 圆角 / 主色操作数并断言档位收敛。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"auditCoversAllViews && drawers && modals && darkTheme"`

  - **AC-6.2** 会话管理入口 `reach` 为 `/tasks`：按员工 / 渠道 / 来源筛选与按标题 / ID 搜索（服务端分页），列表每行可原地改默认模型并落盘、可跳转会话页；来源徽标区分 Web 对话 / 飞书（同口径计入统计，无 debug 来源与统计隔离）。

    - 验法：`web/e2e/employees-sessions.spec.mjs`
    - reach：`/tasks`
    - probe：`[data-testid="session-row"]`
    - assert：`"reachTasks && inlineModelEditPersists && webAndIMBadgeDistinct && statsNotIsolated"`

  - **AC-6.3** 不删除 `tokens.css:60-64` 现有 `--radius-xs/sm/md/lg/xl`；定义新视图允许子集（字号 16/13/11，20 统计例外；padding 4/8/12/16/20；圆角 6/8/999 胶囊）并登记例外。

    - 验法：`web/src/styles/tokens.css`
    - reach：`repo`
    - probe：`web/src/styles/tokens.css`
    - assert：`"radiusXsToXlRetained && allowedSubsetDefined && exceptionsRegistered"`

  - **AC-6.4** T-00 施工前用真实页面注入实测回填空间账，文档区分「原型实测」与「真实页面实测」两种证据口径，未真机验证的能力标「未证」。

    - 验法：`docs/notes/employee-p1-ui-changes-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-ui-changes-20261229.md`
    - assert：`"realPageInjectionMeasured && evidenceKindsDistinguished && unverifiedMarked"`

### UC-7 AC probe 与脚本选择器统一（M4）

  - **AC-7.1** AC probe 与脚本选择器统一：`memory-files` / `mcp-bindings` / `role-template` / `chat-msg-ai` / `chat-prefs` 等，脚本按 AC probe 断言。

    - 验法：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-requirement-plan-20261229.md`
    - assert：`"probeSelectorEqualsScriptSelector && fiveNamedSelectorsAligned"`

  - **AC-7.2** 原型 / 脚本 / AC 三处选择器不存在两套命名并存（负向断言：脚本不出现与 AC probe 不同的私有 id 作为唯一断言入口）。

    - 验法：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - reach：`repo`
    - probe：`docs/ui-design/prototype/_verify-employees-p1.mjs`
    - assert：`"noDualNaming && scriptAssertsByAcProbe"`

### UC-8 遗留清理（M6 / M7）

  - **AC-8.1** `web/e2e/employees.spec.mjs:196` 的 `origin_channel === 'debug'` 断言纳入 P1 改造清单，并改为真实入口断言（Web 对话 / 飞书同口径，无 debug 来源标记）。

    - 验法：`docs/notes/employee-p1-ui-changes-20261229.md`
    - reach：`repo`
    - probe：`web/e2e/employees.spec.mjs`
    - assert：`"debugOriginAssertionRemoved && webOriginAsserted"`

  - **AC-8.2** T-A3 / T-B3 等文案统一称「对话」，全文不残留旧称。

    - 验法：`docs/notes/employee-p1-ui-changes-20261229.md`
    - reach：`repo`
    - probe：`docs/notes/employee-p1-ui-changes-20261229.md`
    - assert：`"debugPageTerminologyReplacedWithChat"`

  - **AC-8.3** 设置页分组计数更正为「原 5 组 + 新增 2 组 = 7 组」（对应 `SettingsPage.vue:281/436/558/656/684`），并明确「原型实测」表述。

    - 验法：`docs/notes/employee-p1-ui-changes-20261229.md`
    - reach：`repo`
    - probe：`web/src/pages/SettingsPage.vue`
    - assert：`"original5PlusNew2Equals7 && prototypeMeasuredTermExplicit"`

### UC-9 记忆落盘与三档归属（P1-A）

  - **AC-9.1** 记忆根目录为 `~/.pieqi/bots/<id>/memory/`，含 `SOUL.md`、`PROFILE.md`、`MEMORY.md` 与按日 `memory/YYYY-MM-DD.md`，写入由宿主进程执行。

    - 验法：`internal/core/bot_memory_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"memoryRootLayout && fourFileKinds && hostWrites"`

  - **AC-9.2** `owner_key` 归一为 `lark:<OriginIdentity>`（Web 对话为 `web:<OriginIdentity>`）；三档可见性 `PERSONAL=(bot,user)`、`TEAM=bot`、`GLOBAL=全局`；不同 owner 的 PERSONAL 互不可见。

    - 验法：`internal/core/bot_memory_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"ownerKeyNormalized && personalVisibleOnlyToOwner"`

  - **AC-9.3** 每日笔记只追加、不进入注入；`SOUL.md` 只由人工编辑 / 角色模板写入，提取器不改写。

    - 验法：`internal/core/bot_memory_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"dailyNoteAppendOnly && dailyNoteNotInjected && extractorDoesNotWriteSoul"`

  - **AC-9.4** 沙箱任务内写记忆目录失败（负向）；记忆落盘只在宿主完成回调路径发生，不依赖沙箱对 `~/.pieqi` 的读写权限。

    - 验法：`internal/core/bot_memory_sandbox_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"sandboxWriteMemoryDenied && hostWritesMemoryOutsideSandbox"`

### UC-10 两段式注入与尺寸闸（P1-A）

  - **AC-10.1** 记忆注入块与 `GET /api/bots/:id/prompt-preview` 返回的 blocks 逐字一致；TEAM/GLOBAL 为常驻块，PERSONAL 按当前 owner 预取；无记忆时给占位说明。

    - 验法：`internal/core/bot_prompt_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_prompt.go`
    - assert：`"previewBlocksEqualsInjectedBlocks && personalScopedToOwner"`

  - **AC-10.2** 注入预算有字符 / 条数上限；超限按 LRU 丢弃最老条目，并在块尾披露「已省略 N 条」。

    - 验法：`internal/core/bot_memory_inject_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"injectedCharsWithinBudget && omittedCountDisclosed"`

  - **AC-10.3** 文件上限：读取时在 `##` 标题边界截断保留头部，不截半个标题 / 代码块，不改写文件本身。

    - 验法：`internal/core/bot_memory_inject_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"truncatedAtHeadingBoundary && fileUnchanged"`

  - **AC-10.4** 防注入：记忆块以数据 / 用户消息语义注入，不提升为系统指令；记忆文本含指令句不改变系统提示层。

    - 验法：`internal/core/bot_memory_inject_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_prompt.go`
    - assert：`"memoryBlockTaggedAsData && systemLayerUnchanged"`

### UC-11 异步提取（P1-A）

  - **AC-11.1** 任务终态后异步提取，不阻塞回执 / 推送路径；提取失败不影响任务状态与回复；门槛为 ≥4 条消息且末条 ≥10 字符；同桶 5 分钟冷却与并发锁；显式「记住这个」绕过门槛。

    - 验法：`internal/core/bot_memory_extract_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory_extract.go`
    - assert：`"extractAsync && errorTolerated && threshold4and10 && cooldown5m && explicitRemember"`

### UC-12 记忆浏览与章节级编辑（P1-A）

  - **AC-12.1** 员工详情页可查看该员工的 `SOUL.md` / `PROFILE.md` / `MEMORY.md` 与每日笔记列表；无文件时展示空态；按 `##` 章节编辑，多匹配 / 无匹配明确报歧义冲突并拒绝写入（不静默覆盖），保存回读一致，外网身份 403。

    - 验法：`web/e2e/employees-memory.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="memory-files"]`
    - assert：`"filesListed && emptyStateWhenMissing && ambiguousHeadingRejected && saveThenGetEquals"`

### UC-13 不串台与隔离（P1-A）

  - **AC-13.1** 同 bot 两用户的 PERSONAL 记忆互不可见；注入只含当前 owner 的 PERSONAL + 该 bot 的 TEAM + GLOBAL；两 bot 的 TEAM/PERSONAL 互不可见，GLOBAL 全 bot 全 owner 可见。

    - 验法：`internal/core/bot_memory_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"personalIsolatedPerOwner && botTeamIsolated && globalShared"`

  - **AC-13.2** owner 缺失时不注入任何 PERSONAL，也不落 PERSONAL；GLOBAL 档与 owner 隔离显式覆盖。

    - 验法：`internal/core/bot_memory_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"globalVisibleAllOwners && personalStrictlyOwnerScoped && missingOwnerNoPersonal"`

### UC-14 MCP 注册表与生产注入（P1-B）

  - **AC-14.1** MCP 注册表持久化 + CRUD API（name/transport/command/args/env/url/enabled）；列表 / 详情接口对 secret 类 env 脱敏不回显明文；测试连接返回延迟、工具清单与可读错误。

    - 验法：`internal/api/mcp_test.go`
    - reach：`repo`
    - probe：`internal/api/mcp_servers.go`
    - assert：`"crudRoundtrip && secretEnvMasked && testConnectionReadable"`

  - **AC-14.2** 生产注入：任务打开会话时 `SessionConfig.MCP` 非空并被 `ACPAgent.NewSession` 收到；无绑定任务 `SessionConfig.MCP` 为空，非 MCP 任务零回归。

    - 验法：`internal/core/mcp_wiring_test.go`
    - reach：`repo`
    - probe：`internal/core/task_runner.go`
    - assert：`"sessionConfigMCPEqualsEffectiveServers && noBindingEmpty"`

  - **AC-14.3** 沙箱模式仅放行 stdio；http/sse 被过滤并记录 `sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled`，任务不失败；非沙箱全量放行。

    - 验法：`internal/agent/mcp_policy_test.go`
    - reach：`repo`
    - probe：`internal/agent/mcp_policy.go`
    - assert：`"sandboxRejectsNonStdioWithReason && taskUnaffected"`

  - **AC-14.4** 沙箱过滤复用现有策略不重写；被过滤 server 不导致任务失败；未启用 / 无绑定走空列表。

    - 验法：`internal/core/mcp_wiring_test.go`
    - reach：`repo`
    - probe：`internal/core/task_runner.go`
    - assert：`"reuseExistingPolicy && disabledServersExcluded"`

### UC-15 bot 绑定与提示词引导（P1-B）

  - **AC-15.1** `BotExecConfig` 增 `mcp_servers` 绑定列表（键显式下发、缺省 `[]`、存量兼容）；引用不存在的 server 保存 400 不落盘。

    - 验法：`internal/api/bots_test.go`
    - reach：`repo`
    - probe：`internal/api/bots.go`
    - assert：`"mcpServersKeyPresent && unknownServerRejected"`

  - **AC-15.2** 渐进披露：prompt 只注入该员工绑定工具的引导段（工具名 / 用途 / 「数字必须来自工具」），不注入未绑定工具；无绑定不注入；`prompt-preview` 与真实注入逐字一致。

    - 验法：`internal/core/bot_prompt_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_prompt.go`
    - assert：`"onlyBoundToolsInGuide && noBindingNoGuide && previewEqualsInjected"`

### UC-16 只读白名单同步与审批边界（P1-B）

  - **AC-16.1** 只读工具同步进该任务 resolver 的 MCP 只读白名单，沙箱内 InLease 免审直跑；不修改全局 `sandbox.mcp_readonly_tools`，不影响其他 bot；写操作工具与未知 MCP 工具默认 L2，L3 仍人工；只读决策可审计。

    - 验法：`internal/sandbox/mcp_policy_test.go`
    - reach：`repo`
    - probe：`internal/sandbox/mcp_policy.go`
    - assert：`"taskScopedReadonlyAllowlist && globalConfigUnchanged && writeAndUnknownL2"`

### UC-17 sta 只读 MCP 契约接入（P1-B）

  - **AC-17.1** pieqi 侧支持注册 sta MCP stdio server 并绑定到员工；`OriginIdentity` 经 env/参数透传给 MCP 进程；缺 `batch_id` / `as_of` / 版本时只告警不编造；sta 外壳与契约测试归 sta 仓（`docs/notes/employee-p1-sta-mcp-contract.md`）。

    - 验法：`internal/core/mcp_wiring_test.go`
    - reach：`repo`
    - probe：`internal/core/mcp_wiring.go`
    - assert：`"identityPassthroughToMCP && missingProvenanceWarnOnly && staOwnedContract"`

### UC-18 MCP 绑定管理 UI 与配置原子性（P1-B / M1）

  - **AC-18.1** 员工详情页可勾选 / 取消绑定 MCP server 并保存回显；只读工具白名单只读展示，写操作工具不可勾为只读；绑定 / 沙箱 / 白名单改动走草稿、取消回滚、保存生效，超长 / 非法拒绝不落盘。

    - 验法：`web/e2e/employees-mcp.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="mcp-bindings"]`
    - assert：`"bindSaveEcho && writeToolNotReadonlySelectable && draftOnly && cancelRollback && savePersists"`

  - **AC-18.2** 无 MCP server 时展示空态与引导，不报错、无控制台错误。

    - 验法：`web/e2e/employees-mcp.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="mcp-empty"]`
    - assert：`"emptyStateShown && noConsoleError"`

### UC-19 话题列表、排队回执与完成反应（P1-C）

  - **AC-19.1** `/topics`（及中文别名「话题」）列出当前会话话题（id 摘要 / 状态 / 最近时间），空态明确；命令不建任务。

    - 验法：`internal/core/bot_commands_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_commands.go`
    - assert：`"topicsListed && taskCountUnchanged"`

  - **AC-19.2** 项目锁等待时回「排队中」回执（含前序任务号），开始执行不重复刷屏；任务完成回执后给入站消息贴 ✅ 反应，失败不影响回执与任务状态。

    - 验法：`internal/core/bot_flow_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_flow.go`
    - assert：`"queuedReceiptOnceWithBlockerId && doneReactionFailureTolerated"`

### UC-20 角色模板（P1-C）

  - **AC-20.1** 预置 3 个模板（数据问答 / 代码审查 / 需求助手），各含人设 / 职责 / 工具引导三段；创建 / 编辑员工可一键选用并落到 SysPrompt（可继续编辑）。

    - 验法：`internal/core/bot_role_templates_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_role_templates.go`
    - assert：`"threeTemplates && eachHasThreeSections && appliedToSysPrompt"`

  - **AC-20.2** 未知模板 400 不落盘；覆盖已手改 SysPrompt 前有统一弹层确认（`confirm-dialog`，非原生 confirm）；模板选择器为 `role-template`，保存回显、取消覆盖与取消配置均回滚。

    - 验法：`web/e2e/employees-role-template.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="role-template"]`
    - assert：`"unknownTemplateRejected && overwriteRequiresConfirm && savedTemplateEchoed && cancelRollsBack"`

### UC-21 渠道健康与最近活动（P1-C）

  - **AC-21.1** 渠道健康展示长连接 / webhook 状态与最近重连窗口；断线有明确状态；无渠道显示未绑定；最近活动与成功率按员工统计最近 N 条任务终态，Web 对话（`OriginChannel=web`）与飞书同口径计入，无 debug 隔离。

    - 验法：`internal/core/bot_activity_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_activity.go`
    - assert：`"channelHealthStatusExplicit && unboundState && webAndIMSameStats && noDebugIsolation"`

  - **AC-21.2** 最近活动 UI 展示成功率与来源徽标（Web 对话 / 飞书），明确标注无 debug 隔离。

    - 验法：`web/e2e/employees-activity.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-activity"]`
    - assert：`"successRateShown && sourceBadgeWebAndIM && noDebugIsolationNote"`

### UC-22 Web 员工对话（P1-D）

  - **AC-22.1** 员工详情提供「对话」tab：左侧会话列表（员工筛选、日期分组 置顶/今天/昨天/近7天、标题/消息数/时间、新建会话）+ 右侧对话面板（员工名/就绪态/沙箱徽标/会话 ID/模型切换/上下文/轨迹入口）。

    - 验法：`web/e2e/employees-chat.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="chat-panel"]`、`[data-testid="chat-conv-list"]`
    - assert：`"convListGroups && chatHeaderFieldsComplete"`

  - **AC-22.2** 发送消息走 `bot_flow` 同一入口建真实 Task（`OriginChannel=web`；身份=管理员；项目锁/沙箱/L3 审批与飞书一致；按 Conversation/Topic/Turn 续接）；无 debug 任务 / 统计隔离；不再存在独立「调试消息」入口。

    - 验法：`internal/core/bot_flow_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_flow.go`
    - assert：`"webEntryUsesBotFlow && sameRulesAsIM && noDebugIsolation"`

  - **AC-22.3** 回复分段渲染：思考默认折叠（「已深度思考（用时 Ns）」可展开）、工具调用卡（名称/参数/结果摘要 + 查看详情弹窗显示完整请求参数与响应输出、复制、状态徽标）、正文、每段耗时与阶段提示；刷新后已落盘消息仍在。

    - 验法：`web/e2e/employees-chat.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="chat-msg-ai"]`、`[data-testid="chat-tool-card"]`、`[data-testid="emp-tool-detail"]`
    - assert：`"segmentsRendered && toolDetailFullPayload && copyAndStatusBadge && surviveReload"`

  - **AC-22.4** 输入区：Enter 发送 / Shift+Enter 换行；空消息不发送；字符计数；模型切换生效；建议芯片（如设为员工记忆）点击有反馈并作用于记忆（PERSONAL +1）。

    - 验法：`web/e2e/employees-chat.spec.mjs`
    - reach：`/employees`
    - probe：`#chatInp`、`#chatSend`、`[data-testid="chat-suggest"]`
    - assert：`"enterSendsShiftEnterNewline && emptyBlocked && suggestActsOnMemory"`

  - **AC-22.5** 审批内嵌：L2 审批卡在对话内可允许一次 / 拒绝（复用审批幂等口径：拒绝后重复 approve 幂等、不报 no pending）；L3 硬边界仍必须 PWA 人工，Web 对话不可豁免；错误显示可操作错误卡（原因 + 修复入口）。

    - 验法：`internal/core/bot_flow_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_flow.go`
    - assert：`"inlineL2ApprovalAllowDeny && repeatedApproveIdempotent && l3RequiresPWA && errorCardActionable"`

### UC-23 员工上下文检查器（P1-D / B2）

  - **AC-23.1** 上下文检查器只读聚合展示：注入 prompt 全块、生效工具（含 MCP 绑定）、沙箱开关、渠道绑定状态、记忆文件清单、最近 N 条任务活动；数据来自真实配置 / 事件，且绑定当前对话员工 + 当前会话 + owner（切换会话不串台）。

    - 验法：`web/e2e/employees-context.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-context"]`
    - assert：`"allSectionsRendered && dataFromRealConfig && boundToCurrentEmpAndConversationAndOwner"`

  - **AC-23.2** 同员工两会话切换时检查器随会话 / owner 变化不串台；预览与真实注入逐字一致（preview == injected），切换会话后仍保持一致。

    - 验法：`web/e2e/employees-context.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-context"]`
    - assert：`"sameEmpTwoSessionsNoLeak && previewEqualsInjectedVerbatim && perSessionConsistent"`

  - **AC-23.3** 记忆操作（章节编辑 / 导出 ZIP / 导入干跑 preview 分类 create/update/skip 后原子应用 / 关键词检索）集中在员工详情「记忆」tab；上下文检查器只读并给跳转入口；未确认前不写任何文件；无匹配 / 多匹配章节拒绝写入。

    - 验法：`internal/api/bot_memory_test.go`
    - reach：`repo`
    - probe：`internal/api/bots_memory.go`
    - assert：`"importPreviewClassifies && noWriteBeforeConfirm && contextReadonlyWithJump && ambiguousRejected"`

### UC-24 轨迹导出（P1-D）

  - **AC-24.1** 任务 / 会话可导出轨迹纯文本，按执行顺序含用户消息、思考、工具调用、观察、最终回答；superseded 阶段叙述保留并标记；UI 显示每段耗时；导出只读不改任务状态、不触发新执行；越权 403。

    - 验法：`internal/core/bot_trajectory_test.go`
    - reach：`repo`
    - probe：`internal/core/bot_trajectory.go`
    - assert：`"orderedSections && supersededMarked && exportReadOnly && forbidden403"`

### UC-25 异常任务检测与处置（P1-D / M2）

  - **AC-25.1** 异常判定口径明确：任务 running 且长空窗无事件（沿用 stalled >30min 口径）或工具挂起 / 审批超时未决 → 卡死；任务 running 但无活跃 adapter / 轮次 → 孤儿；正常在跑的 running 不进入异常列表；数据来自任务库 + 运行时状态，阈值可配置，非管理员 403。

    - 验法：`internal/core/agent_runtime_test.go`
    - reach：`repo`
    - probe：`internal/core/agent_runtime.go`
    - assert：`"stuckCriteriaExplicit && orphanCriteriaExplicit && normalRunningExcluded && nonAdminForbidden"`

  - **AC-25.2** 告警入口在仪表盘且不新建页面：仪表盘新增异常告警区块（有异常才出现、无异常隐藏、不留 0 项空盒子），只列卡死 / 孤儿并给行内处置；原有「待审批」「本周概览」保留；不新建独立实时页、不在仪表盘加运行中区块、不在侧栏重复挂告警（负向）。

    - 验法：`web/e2e/employees-abnormal.spec.mjs`
    - reach：`/dashboard`
    - probe：`[data-testid="emp-abnormal-block"]`
    - assert：`"dashboardAlertBlockOnlyWhenAbnormal && listsAbnormalOnly && existingBlocksKept && noStandaloneLivePage"`

### UC-26 配置可测试与健康诊断（P1-D）

  - **AC-26.1** 健康抽屉聚合检查项，每项含 status(healthy/warning/error) + message + 可选 action{label,route} 跳修复入口；打开 / 刷新时请求实时结果；模型 / 渠道配置提供单项测试入口（延迟 / 可用性），失败可读。

    - 验法：`web/e2e/employees-health.spec.mjs`
    - reach：`/employees`
    - probe：`[data-testid="emp-health"]`
    - assert：`"checksHaveStatusMessageAction && refreshLive && modelAndChannelTestReadable"`

### UC-27 会话管理（P1-D / B3）

  - **AC-27.1** 会话管理支持按员工 / 渠道 / 来源筛选与按标题 / ID 搜索，服务端分页；来源徽标区分 Web 对话与飞书，且两者同口径计入统计（无 debug 来源、无统计隔离）。

    - 验法：`internal/api/sessions_test.go`
    - reach：`repo`
    - probe：`internal/api/sessions.go`
    - assert：`"filterByBotChannelOrigin && searchPaged && serverSidePagination && webAndIMBadgeDistinct && statsNotIsolated"`

### UC-28 对话偏好与排障文档（P1-D）

  - **AC-28.1** 系统设置提供「显示思考」「显示全部轮次」开关（默认开），只影响渲染不影响落库；选择器为 `chat-prefs`。

    - 验法：`web/e2e/employees-chat.spec.mjs`
    - reach：`/settings`
    - probe：`[data-testid="chat-prefs"]`
    - assert：`"prefsDefaultOn && renderOnly && persistsNotAffected"`

  - **AC-28.2** 提供排障文档 `docs/notes/employee-debug-faq.md`：日志开启方式 + 症状 / 可能原因 / 排查入口表（含 Web 对话入口）。

    - 验法：`docs/notes/employee-debug-faq.md`
    - reach：`repo`
    - probe：`docs/notes/employee-debug-faq.md`
    - assert：`"hasDebugLogHowto && symptomCauseActionTable"`

### UC-29 预热池与共享项目根（P1-S）

  - **AC-29.1** 隔离环境下 bot 沙箱任务命中预热池（taskID=leaseID），四指标在日志出口可读出；同项目根连续两条任务不报 `cross_attempt_root` 且共享根 ACE 完好；终态 / 池过期 / 重启对账后池行归零、无孤儿、0 FATAL、doctor healthy。

    - 验法：`docs/notes/employee-p1-sandbox-report.md`
    - reach：`repo`
    - probe：`internal/core/sandbox_pool_claim.go`
    - assert：`"poolHitTaskIdEqualsLeaseId && sharedRootAceIntact && poolRowsZero && fatalZero"`

### UC-30 沙箱边界（P1-S）

  - **AC-30.1** 沙箱内 CodeBuddy 读宿主 `~/.codebuddy/{auth,models.json,settings.json}` 成功、读其他路径与写只读文件失败（负向）、写 `projects/<slug>` 成功；进程在私有非交互窗口站、WinSta0 无 `srt-sb-*` 桌面、无周期 doctor 刷新；清理后无残留 ACE / 进程 / 临时目录。

    - 验法：`docs/notes/employee-p1-sandbox-report.md`
    - reach：`repo`
    - probe：`internal/sandbox/codebuddy_host.go`
    - assert：`"readThreeFilesTrue && negativeReadWriteFalse && privateWindowStation && cleanupNoResidual"`

### UC-31 P1 新能力的沙箱边界（P1-S）

  - **AC-31.1** 沙箱任务内写 `~/.pieqi/bots/<id>/memory/` 失败（负向）；记忆块由宿主组装注入，不依赖沙箱读宿主记忆文件。

    - 验法：`docs/notes/employee-p1-sandbox-report.md`
    - reach：`repo`
    - probe：`internal/core/bot_memory.go`
    - assert：`"sandboxWriteMemoryDenied && memoryInjectedByHost"`

  - **AC-31.2** 沙箱任务绑定 stdio MCP 可用；绑定 http/sse MCP 被过滤并记录原因码且任务不失败；MCP 工具默认 L2 生效；证据写入 test 报告，失败分类不静默通过。

    - 验法：`docs/notes/employee-p1-sandbox-report.md`
    - reach：`repo`
    - probe：`internal/agent/mcp_policy.go`
    - assert：`"stdioMcpWorksInSandbox && httpSseFilteredWithReason && defaultL2 && failuresClassified"`

## 3. 票清单（收敛与归属）

| 票 | 做什么 | 关键 AC |
|---|---|---|
| TK-A1 | 原型与校验脚本收敛（底栏 3 项、批量处置确认流、选择器统一、tokenAudit 全视图+深色） | AC-1.1、AC-1.2、AC-2.3、AC-4.3、AC-5.1～5.2、AC-6.1、AC-7.2 |
| TK-A2 | UI 改造点与需求规划稿文案/口径清理（术语「对话」、7 组计数、原型实测、M6 纳入清单） | AC-1.3、AC-3.1～3.6、AC-5.3、AC-6.4、AC-7.1、AC-8.1～8.3 |
| TK-B1 | 员工配置（草稿 / 取消回滚 / 保存生效 / 超长与非法拒绝、角色模板选择器、MCP 绑定分组） | AC-4.1、AC-4.2、AC-4.4、AC-18.1、AC-18.2、AC-20.2 |
| TK-B2 | 对话前端与 M6：`employees.spec.mjs:196` 的 debug 断言改为真实入口断言 | AC-8.1、AC-22.1～22.4、AC-28.1 |
| TK-C1 | MCP 注册表 / 绑定 / 任务级只读白名单 / 提示词引导 | AC-14.1～14.4、AC-15.1～15.2、AC-16.1、AC-17.1、AC-18.1 |
| TK-C2 | 记忆存储 / 注入 / 提取 / 记忆 tab / 隔离 | AC-9.1～9.4、AC-10.1～10.4、AC-11.1、AC-12.1、AC-13.1～13.2 |
| TK-C3 | 上下文检查器作用域与 preview 参数 | AC-2.1、AC-2.2、AC-2.4、AC-23.1～23.3 |
| TK-C4 | 体验补齐（/topics、排队回执、✅ 反应、渠道健康与最近活动） | AC-19.1～19.2、AC-20.1、AC-21.1～21.2 |
| TK-C5 | 轨迹导出、异常任务、健康诊断、会话管理 | AC-24.1、AC-25.1～25.2、AC-26.1、AC-27.1、AC-6.2 |
| TK-C6 | 排障 FAQ 文档 | AC-28.2 |
| TK-S1 | 沙箱边界验证（隔离环境） | AC-29.1、AC-30.1、AC-31.1～31.2 |
| **TK-D4** | 仪表盘异常告警区块（与 AC-4.3 统一口径）：**仪表盘新增异常告警区块（有异常才出现、无异常隐藏），不新建独立实时页、不加运行中区块、侧栏不挂告警**；保留待审批与本周概览 | AC-3.1、AC-4.3、AC-25.2 |

> 说明：TK-D4 已按统一口径修订；旧稿与此矛盾的表述已删除，与 AC-4.3 / UI 改造点 T-D9 一致。

## 4. 选择器统一表（M4 / AC probe）

| 用途 | data-testid / 选择器 |
|---|---|
| 记忆文件列表 | `memory-files` |
| MCP 绑定分组 | `mcp-bindings` |
| MCP 空态 | `mcp-empty` |
| 角色模板选择器 | `role-template` |
| AI 回复分段 | `chat-msg-ai` |
| 工具调用卡 | `chat-tool-card` |
| 工具详情弹窗 | `emp-tool-detail` |
| 对话面板 | `chat-panel` |
| 会话列表 | `chat-conv-list` |
| 对话输入框 / 发送 | `#chatInp` / `#chatSend` |
| 建议芯片 | `chat-suggest` |
| 阶段提示 | `chat-phase` |
| 上下文检查器 | `emp-context` |
| 异常告警区块 / 行 | `emp-abnormal-block` / `emp-abnormal-item` |
| 健康抽屉 | `emp-health` |
| 最近活动 | `emp-activity` |
| 会话管理行 | `session-row` |
| 统一确认弹层 | `confirm-dialog` / `cfm-ok` / `cfm-cancel` |
| 对话偏好 | `chat-prefs` |
| 配置草稿 / 取消 | `emp-config-draft` / `emp-config-cancel` |

原型、校验脚本、AC probe 三处一致，不并存第二套私有 id 命名。

## 5. M5 覆盖补齐清单

- 配置草稿 / 取消回滚 / 保存 / 超长拒绝：AC-4.1、AC-4.2、AC-4.4、AC-18.1。
- 无匹配 / 多匹配章节拒绝：AC-12.1、AC-23.3。
- GLOBAL 与 owner 隔离：AC-13.1、AC-13.2。
- Enter / Shift+Enter、空消息拦截、建议芯片：AC-22.4。
- 审批拒绝与重复 approve 幂等、L3 需 PWA：AC-22.5。
- 刷新保留、复制 / 状态徽标、工具详情完整载荷：AC-22.3。
- 服务端分页与筛选搜索：AC-27.1、AC-6.2。
- 对话偏好与排障 FAQ：AC-28.1、AC-28.2。
- 健康抽屉 status / message / action：AC-26.1。
- 写工具不可勾为只读：AC-18.1。

## 6. 术语与计数

- 员工详情页第二个 tab 统一称 **「对话」**（旧称已全部清理），Web 对话与飞书同走 `bot_flow`，来源徽标只有「Web 对话 / 飞书」，无 debug 来源与统计隔离。
- 设置页分组：**原 5 组 + 新增 2 组 = 7 组**。原 5 组为审批与自动化 / 流程包 / 连接与账号 / 外观与偏好 / 数据与关于（`SettingsPage.vue:281/436/558/656/684`），新增「MCP 服务」「对话偏好」；按功能分 4 tab 归位但不删旧组。
- 实测证据分两种口径：**「原型实测」** = 对 `employees-p1.html` 的脚本断言；**「真实页面实测」** = 对真实 `/employees` 页面注入测量（`web/e2e/` Playwright 脚本）；未真机验证的能力一律标「未证」。

## 7. 验收纪律

- 每条 AC 带 `验法 / reach / probe / assert` 验法块，`node web/scripts/ac-gate.mjs --stdin < 本文件` 全通过。
- `node docs/ui-design/prototype/_verify-employees-p1.mjs` 全绿：底栏 3 项、批量处置 `cfm-ok`、选择器统一、`tokenAudit()` 全视图 + 深色。
- 改前红原始输出留存；观测对象命中 + 多观测点同帧；未真机验证只标「未证」。

## 8. 明确不做

- 移动底栏第 4 项；新建独立实时页 / 大屏、侧栏告警 chip、仪表盘运行中区块、独立 `/sessions` 列表页。
- debug 来源与统计隔离、独立「调试消息」正式入口。
- 删除设置页既有 5 组或 `tokens.css:60-64` 现有 radius token。
- `git push`、绕过沙箱边界 / 加白名单、改 `config.example.yaml` 的 `pool_enabled: false`。

## 9. 待拍板项（已收敛）

| # | 议题 | 状态 | 结论 |
|---|---|---|---|
| 1 | 拆分立项形态 | 关闭 | 单需求内按 P1-A/B/C/D/S 拆票与 test 票 |
| 2 | 记忆提取器规则/模型 | 关闭 | 规则 + 摘要先做，不烧模型；夜间巩固不做 |
| 3 | MCP 注册表存储 | 关闭 | 沿用 SQLite `pieqi.db` 单库，新增 `mcp_servers` 表，纯增量 |
| 4 | 只读白名单作用域 | **已关闭** | **任务级 resolver 白名单**：建任务时按该 bot 绑定 server 的只读工具生成 allowlist 注入，**不改全局配置** `sandbox.mcp_readonly_tools`；写工具/未知工具默认 L2，L3 人工 |
| 5 | sta MCP 外壳排期 | 关闭 | sta 仓实现外壳与契约测试；pieqi 侧只做注册/绑定/身份透传/契约文档，联调证据单列，不伪造数据 |
| 6 | 沙箱验证强制范围 | 关闭 | 所有 test 票在沙箱模式 + loopback 模型执行；P1-S 在隔离环境验证 |
| 7 | P1-D 分批 | 关闭 | 按票清单分后端/前端节点推进 |
| 8 | 会话列表路由 | 关闭 | 扩展 `/tasks`，不新建 `/sessions` 列表页（AC-6.2 `reach=/tasks`） |
| 9 | 移动底栏第 4 项 | 关闭 | 不采纳选项 B；如要第 4 项须先改真实 `BottomNav.vue` 并跑全量 e2e |
| 10 | 轨迹导出格式 | 关闭 | 纯文本，按事件顺序，含每段耗时与 superseded 标记 |
| 11 | debug 端点去留 | **已关闭** | **废弃 `POST /api/bots/:id/debug` 为正式入口**，统一走 Web 对话 / 飞书同一 `bot_flow` 入口（`OriginChannel=web`），无 debug 来源与统计隔离 |
| 12 | 真实页面实测工具落点 | 关闭 | 本仓无 `tokens.cjs` / `inject-preview.cjs`，在 `web/e2e/` 用 Playwright 补建注入测量脚本，区分原型实测与真实页面实测 |
