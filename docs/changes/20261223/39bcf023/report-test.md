# Report · 39bcf023 测试票结论（TK-06 / TK-07）

> test 票自验证据表。实现票不自验。环境：Windows / Go 1.27 / 系统 Chrome / 隔离端口 3200。
> 日期：2026-12-24（跨夜会话）

## 1. 后端定向单测（TK-06）

| AC | 结论 | 命令 -> 结果 |
|---|---|---|
| AC-1.1 | PASS | `go test ./internal/core -run TestBotCommandParse` -> ok（17 组匹配用例：裸别名整条精确 / 斜杠首词+参数 / 大小写 / 正文夹带不触发） |
| AC-1.2 | PASS | `TestBotCommandApprove` -> ok（approve 续跑 running + 复述回执；deny 同链路） |
| AC-1.3 | PASS | 同上子用例（不带号取同会话最近待决；跨会话带号回「找不到」） |
| AC-1.4 | PASS | `TestBotCommandApproveL3` -> ok（L3 与 choice 文字批准被拒、回 PWA 引导、状态不变、adapter 零驱动） |
| AC-1.5 | PASS | 同上子用例（settled 重复批准回「已处理」、approveCalls 不增） |
| AC-1.6 | PASS | `TestBotCommandAuth` -> ok（非白名单回「未授权」） |
| AC-1.7 | PASS | `TestBotCommandApprove` 断言 store 计数不变（命令不建任务） |
| AC-2.1 | PASS | `TestBotCommandNewTopic` -> ok（/new 后旧 Topic=closed；续接正例复用 sess-A；/new 后不再复用） |
| AC-2.2 | PASS | `TestBotCommandStatusStop` -> ok（/stop 无在途回执、/status 含员工/引擎/在途、/help 列命令） |
| AC-3.1 | PASS | `TestBotFlowSandboxFlag` -> ok（sandbox true/false → IsSandbox 对应） |
| AC-3.2 | PASS | `go test ./internal/api -run TestBotExecConfigSandbox` -> ok（PATCH 落盘回显 + 整体替换漏键清空） |
| AC-4.1 | PASS | `TestBotPromptBlocks` + `TestBotPromptPreview` -> ok（三块序 L1/L3/CTX、chars 自洽、预览与注入同源构造） |
| AC-4.2 | PASS | `TestPrintSysPromptBotSkip` -> ok（bot 任务 nil、非 bot 保留 append、空 sysPrompt nil） |
| AC-4.3 | PASS | `TestBotsDTOMasking` -> ok（列表/PATCH 无 sys_prompt 明文、has/len 齐全、exec_config 六键） |
| AC-4.4 | PASS | `TestBotPromptEchoGate` -> ok（外网 403 / 内网明文） |
| AC-4.5 | PASS | `TestBotPromptLengthCap` -> ok（2001 字 400 不落盘、2000 字可存） |
| AC-5.1 | PASS | `TestBotDebugTask` -> ok（201、origin=debug、Source=IM、三块前缀、零 Conversation、未配置 409、空消息 400） |
| AC-5.2 | PASS | `TestBotPromptPreview` -> ok（total=各块和） |
| AC-5.3 | PASS | `TestBotDebugTask` 沙箱子断言 + `TestBotFlowSandboxFlag`（项目锁复用既有实现，未新造） |

## 2. 全量回归基线对比（TK-06，AGENTS 硬规则 4）

- 改后：`go test ./internal/... -count=1` → 失败 3 条：`TestA1Harness_IsolationAnd20Samples`、`TestM31_A1CardEquivalence20Samples`、`TestM31_OutOfLeaseScopedSessionSemantics`（a1e2e / core）。
- 基线归因：干净 main HEAD worktree 跑同包 **ok**；构造 **WIP-only** worktree（HEAD + sandbox v5 未提交 WIP，回退本次全部改动）跑同包 **失败集合与改后逐条一致**（仅耗时差）。
- 结论：**本次零新增失败**；3 条失败属 sandbox v5 未提交 WIP 的既有基线（租约/审批语义变更未同步等价性测试），不在本需求范围。
- 前端：`npm run build`（vue-tsc -b 严格）绿；`npm run test` 614→616 用例中仅 `__probe.spec.ts` 环境守卫红（Node localStorage 遮蔽翻转，文件零改动，环境基线）；RobotList spec 5/5 绿。

## 3. 隔离真机 e2e（TK-07，`web/e2e/employees.spec.mjs`，端口 3200）

31 条断言全 PASS（1366×768 与 390×844）：

| AC | 结论 | 证据 |
|---|---|---|
| AC-6.1 | PASS | 标题 3 名=3 行；筛选 3/2/1/0；横幅 1 名；待配置筛选 1 行；搜索 1 行 |
| AC-6.2 | PASS | 计数器=文本长；沙箱回显 true；路径空报错且不落盘（API 复核）；合法保存成功提示 |
| AC-6.3 | PASS | 预览 3 块且总字=API total；空消息不建任务；运行卡 debug 标记；打开会话页跳 /sessions/:id |
| AC-6.4 | PASS | 双视口 doc/body 横向溢出=0；390 侧栏收起、配置单列、主操作/发送按钮视口内 |
| AC-6.5 | PASS | 设置页入口 + 侧栏入口存在且跳转 /employees |
| AC-4.3/4.4/5.1/5.2 | PASS | API 面：脱敏六键、内网回显、debug 任务 origin、预览自洽 |
| JS-0 | PASS | 全程 0 pageerror / console error |

## 4. 部署验证（:3000，2026-12-24 03:40）

- 提交：e53b322(docs) → 96e683a(feat bot) → e0d293a(feat api) → c14d3c5(feat web)，分支 `feature/20261223/39bcf023`。
- 部署：`cmd //c build\restart.bat` swap-and-restart（explorer 脱离 Job，不连坐）；旧 PID 4388 → 新 PID 28408。
  bat 的 30s 等待窗因计时解析损坏 + 沙箱启动慢报 WARNING，属误报：端口随后正常监听。
- 判据全过：首页 `index-UVEwb76d.js` = web/dist 实产；今日日志 0 FATAL；`main.go:777/812` 与源码同句对齐；
  `GET /api/admin/restart` staged=false（顺手消费了 12-22 残留旧 staged 产物，防下次 API 重启回退）。
- 只读复量（Playwright chrome，1366×768 / 390×844）：/employees 列表 2 名=2 行、配置态提示词回显、
  调试预览 3 块、双视口横向溢出 0、0 pageerror。截图 `_shots/emp-3000-1366.png / emp-3000-390.png`。
- 清理：无监听僵尸实例 PID 12448（21:06 残留）已 Stop-Process，防 swap 窗口抢端口假成功。
- **未做**：真飞书消息端到端（隔离与单测覆盖命令链路）；main 合并待 sandbox v5 WIP 提交后进行
  （主工作区 48 个 WIP 脏文件，ff 合并会被本地改动拒绝）。

## 5. 降级与未验项（如实记录）

- IM 文字审批的**真飞书链路**未端到端验（隔离实例 lark enabled=false）；命令解析/审批/权限由单测覆盖，飞书投递路由复用既有 NotifyOrigin（ed5e2024 已验）。
- 会话层 BindSession 生产接线由 main 装配，单测以 ConversationService 直连覆盖；真 agent 续接（ACP session/load）未在本轮起真 agent 验证。
- a1e2e / M3-1 三条 WIP 基线失败未修（非本需求范围，留 sandbox v5 收尾）。