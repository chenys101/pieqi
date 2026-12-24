# Report · 39bcf023 飞书 smoke 验收（2026-12-24）

> 真飞书链路 smoke：用户手动在飞书「昆仑智能体」单聊发送（chat `oc_1ad4…`，bot `bot_2075…` / cli_a93ba…），
> 服务端取证：`/api/tasks/:id`、飞书会话实录（lark-cli `--as bot` 拉取）、pieqi 日志。
> 消息原文见 `build/.smoke-chat*.json`（本地临时件，不入库）。

## 1. 结果总表

| # | 发送内容 | 预期 | 结果 | 证据 |
|---|---|---|---|---|
| 1 | `帮助` | 命令清单回复，不建任务 | **PASS** | 07:53 回复含 /approve /deny /new /status /stop /help 与中文别名；无任务产生 |
| 2 | `帮我写周报` | 负例：正常建任务、不触发 help | **PASS（附发现 F-2）** | 任务 `7b9be254`，Prompt 以三块前缀开头+原文；18 次 IM `/approve` 全部生效（Interventions source=im） |
| 2b | `/deny`（周报第 19 次决策） | 拒绝并回执 | **PASS（附发现 F-2）** | 08:33 回执「已拒绝任务 #7b9be254」；随后 codebuddy 以 `prompt cancelled` 结束本轮 → 任务 failed |
| 3 | `运行 systeminfo…`（第 1 次） | 建任务→L2 卡 | **设计内失败（脚本缺陷）** | 任务 `1666d530` failed：`前面还有任务在同一个项目里执行（等待 30s 未轮到本轮）`——项目锁按设计串行，周报任务正 running 持锁 |
| 4 | `运行 systeminfo…`（第 2 次） | 受理→L2 卡→approve→完成 | **PASS** | 任务 `425b9e41`：08:39 受理 → 08:40 ⚠️ L2 卡（`systeminfo \| iconv`）→ `/approve` → 08:40「已批准」→ 08:40「✅ 任务完成」+ 摘要；Interventions 1 条 `decision/approve/im`；事件含 permission_evaluation/decision |
| 5 | 完成后 `/approve` | 空态幂等 | **PASS** | 08:41「本会话当前没有待决审批。」 |
| 6 | `/status` | 配置+在途计数 | **PASS** | 08:41「员工：昆仑智能体 \| 引擎：codebuddy · 项目：D:\code\go\sta \| 沙箱：关 · 多轮续接：false \| 本会话在途：running 0 / waiting_input 0」 |

## 2. smoke 发现

### F-1（已修）终态推送泄漏注入前缀
- 现象：08:40 完成后「📋 任务 425b9e41… 描述：--- L1 全局 · config.yaml ---（未配置全局系统提示词）--- L3 员工提示词…」——内部提示词块被当任务描述发进聊天。
- 根因：`core/push.go OutcomePushText` 用 `task.Prompt` 当描述；39bcf023 注入后 Prompt 是三块前缀拼装文本。
- 修复：描述改取首条用户事件原文（回落 Prompt），截断 120 字；回归测试 `TestOutcomePushTextNoPrefixLeak`（断言不含 L1/CTX/人设块）。已提交并重新部署。

### F-2（开放，P1）`/deny` 在 codebuddy 上等于中止本轮
- 现象：拒绝最后一个工具后 agent 以 `prompt cancelled` 结束 → 任务判 **failed**，推送「❌ 任务失败: prompt cancelled」，用户期望的「拒绝后继续回答」不出现。
- 定性：agent 侧语义（codebuddy 拒绝=取消 prompt；claude print 路径拒绝后继续），非本次功能 bug。
- 建议：① `/deny` 回执补一句「拒绝后引擎可能结束本轮」；② `prompt cancelled` 映射为已取消/文案改「工具被拒绝，引擎中止本轮」而非「任务失败」。

### F-3（开放，P1）L2 审批马拉松
- 现象：周报任务在 sta 项目跑 shell 读日志，每条非只读 shell 都 L2 → 连续 19 张卡（18 批 1 拒）。
- 建议：IM 文字审批增加 `/approve session` 别名映射 `approve_session`（审批卡本就提供该选项），只读查询类命令纳入降噪白名单。

### F-4（设计确认）项目锁 fail-fast
- 同项目有任务 running 时新 IM 消息等 30s 未轮到即 failed，文案清晰。属 ed5e2024 U-14 设计；smoke 脚本应先等前任务结束再发下一条。

## 3. 结论

- 命令注册表、文字审批（批/拒/空态幂等/状态/帮助）、L2 审批卡推送、完成推送、会话续接关闭态全部**真飞书链路验过**。
- 1 个真实回归（F-1）已修并回归测试守住；2 个产品改进项（F-2/F-3）记 P1；1 个设计行为确认（F-4）。