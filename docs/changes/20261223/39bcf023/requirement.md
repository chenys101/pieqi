# Requirement · 员工管理台 MVP

> 章程 `ssdd-8` · 第 2 章 · 需求 id `39bcf023` · 上游 `intent.md`（I-1～I-7）
> 本章只写产品行为与验收标准：不写实现方案、不拆票。

## 1. 口径与约束

- **命令优先**：隧道命令 > 员工命令 > botFlow 建任务。命令不烧 token、不建任务。
- **两层匹配**：裸中文别名只做**整条消息精确匹配**（「帮助我写周报」是正常提问）；斜杠形式按**首词**匹配、其余为参数；大小写不敏感。
- **审批 targeting**：`/approve [任务号]` 带号按 id 前缀匹配且必须属于**同一 IM 会话**（OriginChatID）；不带号取同会话最近一条 waiting_input(approval)。
- **权限**：命令审批仅白名单用户（绑定管理员豁免沿用）；**L3 与 choice 类决策文字不可批**，回复引导 PWA（D1）。
- **幂等**：重复批准已 settled 决策回「已处理」复述，不报 no pending（沿用审批幂等口径）。
- **注入同源**：bot 任务 prompt 前缀块 = 预览 API 返回块，逐字一致（L1 全局 + L3 员工 + CTX 发送者）；print 路径 bot 任务不再 append 全局 sys_prompt（防双份）。
- **脱敏**：外网可见响应永不带 sys_prompt 明文；明文仅内网回显端点；上限 2000 字。
- **调试隔离**：debug 任务不进 Conversation/Topic（对话统计天然隔离）；项目锁/沙箱/L3 与真实任务同规则；OriginChannel=debug。
- **沙箱默认关**（D2）：exec_config.sandbox 缺省 false；存量 Bot 反序列化零值兼容。

## 2. UserCase 与 AC

### UC-1 命令注册表与文字审批（I-1）

- **AC-1.1** 两层匹配：整条「帮助」命中 help；「帮助我写周报」不命中任何命令、走建任务；`/approve abc123` 解析出参数 abc123；`/APPROVE` 大小写不敏感。
  - 验法：`go test ./internal/core -run TestBotCommandParse`
- **AC-1.2** `/approve` 使同会话待决任务续跑（status 回 running），回执含任务号前 8 位与操作摘要；`/deny` 拒绝并回执。
  - 验法：`go test ./internal/core -run TestBotCommandApprove`
- **AC-1.3** 不带号取同会话最近待决；带号前缀匹配跨会话任务拒绝（回「不属于本会话」）。
  - 验法：同 AC-1.2 用例子用例
- **AC-1.4** L3 决策与 choice 类决策文字批准被拒，回执含「PWA」引导；任务状态不变。
  - 验法：`go test ./internal/core -run TestBotCommandApproveL3`
- **AC-1.5** 对已 settled 决策重复 /approve 回「已处理」，不报 no pending、不二次驱动 adapter。
  - 验法：同 AC-1.2 用例子用例
- **AC-1.6** 非白名单且非绑定管理员发 /approve 回「未授权」，任务状态不变。
  - 验法：`go test ./internal/core -run TestBotCommandAuth`
- **AC-1.7** 回归：飞书文本 `/approve` 不再建出新任务（task 数不变）。
  - 验法：同 AC-1.2 用例断言 store 计数

### UC-2 话题与状态命令（I-2）

- **AC-2.1** `/new` 后当前 active Topic 状态=closed；下一条消息新建 Topic 且 resume session 为空。
  - 验法：`go test ./internal/core -run TestBotCommandNewTopic`
- **AC-2.2** `/stop` 取消同会话 running 任务并回执；无 running 回「没有正在执行的任务」；`/status` 回执含员工名/引擎/项目与在途数；`/help` 列出全部命令。
  - 验法：`go test ./internal/core -run TestBotCommandStatusStop`

### UC-3 沙箱开关（I-3）

- **AC-3.1** `GET /api/bots` 每台 exec_config 含 sandbox 键（存量 false）；sandbox=true 的 bot 建出的任务 `IsSandbox()==true`，false 为非沙箱。
  - 验法：`go test ./internal/core -run TestBotFlowSandboxFlag` + `go test ./internal/api -run TestBotExecConfig`
- **AC-3.2** PATCH exec_config.sandbox=true 落盘且 GET 回显 true；整体替换语义不变（漏键=显式清空）。
  - 验法：`go test ./internal/api -run TestBotExecConfigSandbox`

### UC-4 提示词注入与脱敏（I-4、I-5）

- **AC-4.1** bot 任务 Prompt 以三个块按序开头：L1 全局、L3 员工、CTX 发送者（含渠道/发送者/时间行）；与 `GET /api/bots/:id/prompt-preview` 的 blocks 文本逐字一致。
  - 验法：`go test ./internal/core -run TestBotPromptBlocks` + `go test ./internal/api -run TestBotPromptPreview`
- **AC-4.2** print 路径：bot 任务 args 不含 `--append-system-prompt`（L1 已在前缀）；非 bot 任务仍含全局 sys_prompt。
  - 验法：`go test ./internal/core -run TestPrintSysPromptBotSkip`
- **AC-4.3** `GET /api/bots` 与 POST/PATCH 响应不含 sys_prompt 明文键，含 has_sys_prompt(bool) 与 sys_prompt_len(int)。
  - 验法：`go test ./internal/api -run TestBotsDTOMasking`
- **AC-4.4** `GET /api/bots/:id/prompt` 内网返回明文；外网身份 403。
  - 验法：`go test ./internal/api -run TestBotPromptEchoGate`
- **AC-4.5** sys_prompt 超 2000 字 POST/PATCH 400 且不落盘。
  - 验法：`go test ./internal/api -run TestBotPromptLengthCap`

### UC-5 调试任务与预览（I-6）

- **AC-5.1** `POST /api/bots/:id/debug` 建出真实任务：OriginChannel=debug、Source=IM、prompt 含三块前缀；**不**产生 Conversation/Topic/turn 记录；未配置引擎/路径的 bot 409 拒绝。
  - 验法：`go test ./internal/api -run TestBotDebugTask`
- **AC-5.2** preview 返回 3 块，各块 chars 与文本长度自洽，total=各块之和。
  - 验法：同 AC-4.1 api 用例
- **AC-5.3** debug 任务沙箱跟随 bot 开关；项目锁对同 ProjectPath 的真实任务互斥（复用既有锁，不新造）。
  - 验法：`go test ./internal/core -run TestBotFlowSandboxFlag`（debug 子用例）

### UC-6 员工管理页（I-7）

- **AC-6.1** `/employees` 列表：标题数量=行数；筛选计数 全部=就绪+待配置+停用；待配置横幅数量=待配置行数；搜索过滤生效。
  - 验法：隔离实例 Playwright `web/e2e/employees.spec.mjs` @1366
- **AC-6.2** 配置视图：提示词计数器=文本长度；引擎已配+路径空保存→报错不落盘；沙箱开关保存后回显；白名单增删生效。
  - 验法：同 spec
- **AC-6.3** 调试视图：预览 3 块且总字数=各块和；发送测试消息出现带 debug 标记的运行卡；「打开会话页」跳 `/sessions/:id`；空消息不建任务。
  - 验法：同 spec
- **AC-6.4** 1366×768 与 390×844：documentElement 与主容器横向溢出=0；移动端侧栏收起、单列；每个可见 button/a/select 有 handler 或 data-static+title。
  - 验法：同 spec 双视口段
- **AC-6.5** 侧栏「员工」入口与设置页机器人卡入口均跳转 /employees；路由直达可渲染。
  - 验法：同 spec

## 3. 未定问题（默认值起草）

- U-1 命令别名集 MVP 固定六个（approve/deny/new/status/stop/help + 批准/拒绝/新话题/状态/停止/帮助），不做自定义别名。
- U-2 /status 不含 token 用量（P1）。
- U-3 调试运行历史 MVP 不持久化（页面内存态，刷新即空）；持久化 P1。