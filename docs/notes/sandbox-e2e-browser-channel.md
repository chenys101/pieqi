# 沙箱浏览器 e2e 双通道：根因、决策与验收（2026-12-30）

> 状态：**已发布并验收**（2026-12-30 17:12，提交 d366344；4625 增量=0 提权门 PASS）。
> 上游事故：2026-12-30 09:55 / 11:08 两波沙箱任务批量
> fail-closed（8+10 张票），根因是沙箱内 agent 自测跑系统 Chrome e2e 锁死共享账户。

## 1. 根因链（第一性原理，每环有证据）

1. **Chromium 空密码探测**：`chrome/browser/password_manager/password_manager_util_win.cc`
   的 `CheckBlankPasswordWithPrefs` 在非域 Windows 初始化**全新 profile** 时，以空密码调
   `LogonUser(当前用户, ".", "", LOGON32_LOGON_INTERACTIVE)` 探测"该账户是否无密码"。
   上游：Chromium #562403601 / #541310282、Playwright #43036。
2. srt-sandbox **有密码** → 探测必然失败 → **4625**（LogonType=2，0xC000006D/0xC000006A，
   caller=chrome.exe）。与用户提权导出的 20 条事件逐条吻合（2026-12-30 11:23）。
3. Playwright `chromium.launch()` 每次建全新临时 profile（`playwright_chromiumdev_profile-*`），
   无 `Local State` 缓存（`password_manager.os_password_blank`）→ **每次冷启动 = 一次错密**。
   时间对齐：每条 4625 紧跟 e2e 启动 5–114s（多数 6–7s）。
4. 本机策略 `net accounts` = 阈值 10 / 锁定 10min / 观测 10min → **4740 锁定**。
5. 锁定 → srt-win `CreateProcessWithLogonW` **0x80070775**（ERROR_ACCOUNT_LOCKED_OUT=1909）
   → doctor `token_probe_failed` → 沙箱装配 fail-closed → 整批票 failed，需手工重建 Attempt。
6. 本机系统 Chrome **159.0.8154.113** 正是上游复现版本线；Playwright 默认已带 `--no-sandbox`
   仍触发（排除"Chrome 自身沙箱初始化"假说）；**crashpad 理论不成立**（crashpad 不调 LogonUser）。
7. **headless shell 免疫**：content-shell 血统，不含 chrome/browser 密码管理器。
   实测累计 26+ 次全新 profile 冷启动零锁定（13:54 / 14:00 / 16:02 / 16:38 探针）。
8. **同一机制威胁宿主账户**：宿主侧系统 Chrome + 临时 profile 高频跑会锁死 13631 本身
   （V2EX 真实事故：用户被锁出桌面）。方案一并修。

## 2. 方案（已实现）

### 2.1 沙箱通道（授权入口）
- 钉版 **chromium-headless-shell 151.0.7922.34 rev1234**（匹配 Playwright 1.62.1）。
  manifest 唯一真相：`internal/sandbox/e2e_browser_manifest.json`（Go embed + web/e2e 运行时读同一文件），
  期望 SHA-256 `ce4635cd0e5dc0e21494542a701f347e91c1f1d821970578d97ed8df4ced50ef`。
- 预装：`build/provision-e2e-browser.ps1 -Dest <目录>`（宿主侧、免提权、幂等、`-CheckOnly`）；
  复制钉版源（`build/.hs-probe/chrome-headless-shell-win64`）+ 哈希校验 + ACL 硬化
  （srt-sandbox RX + 显式写 DENY）。
- 路径**配置驱动零硬编码**：设置页「沙箱浏览器 e2e」→ `settings.json e2e_browser_path`
  （`PATCH /api/settings`，绝对路径校验，空=停用）→ pieqi 经 `buildSandboxTaskEnv` 注入
  `PIEQI_E2E_BROWSER`（直跑与池化共用注入点）+ `PIEQI_E2E_BIN`（部署二进制，写根内镜像拒执行）。
- 启动器 `web/e2e/lib/isolated-host.mjs#launchSandboxBrowser`：只认 env 路径，**拒绝
  channel/executablePath 覆盖**，启动前按钉版哈希校验（路径可配 ≠ 可执行任意代码）。
- 授权入口 `web/e2e/run-sandbox.mjs`：环境预检（配置/哈希/二进制）→ 起隔离实例 →
  逐 spec 跑（`PIEQI_E2E_SANDBOX=1`）→ EvidenceRef 结论表。spec 统一经 `launchE2EBrowser()`。
- 权限层 `SandboxBrowserE2EForbidden`：按命令分段剥离授权入口调用后判禁；
  `node web/e2e/run-sandbox.mjs && chrome.exe ...` 仍拒；`.mjs.bak` 不享受豁免；
  raw JSON 整段不重复扫（转义归一误伤）。保留 reject_once 语义。

### 2.2 宿主通道硬化
- `launchHostBrowser` 改 `launchPersistentContext(build/.e2e-chrome-profile)` +
  `--disable-features=AutofillAiWalletPrivatePasses,AutofillAmbientAutofill`
  （上游 Chrome 153/156/159 验证的抑制开关）+ `--no-sandbox`。返回 `ctx.browser()`，
  spec 的 `newContext/close` API 不变。持久 profile 缓存探测结果，双开关抑制探测。

### 2.3 锁定韧性（纵深防御，不改锁定阈值）
- doctor 源头：token probe 错误文本含 0x80070775/00000775/ACCOUNT_LOCKED_OUT/已锁定
  → reason `token_probe_account_locked`（sandboxd/doctor/real.go）。
- wiring：`doctorFailureCode` 映射为 `SandboxWiringCodeAccountLocked`（两处 doctor 门）。
- 启动路径（claude/ACP × materialize/init 共 4 点）：`handleSandboxAccountLocked`
  记录退避窗口（11min = 10min 锁定 + 1min 裕量）、清理半成品；**需求票退回 planned**
  由调度器窗口后自动重试；非需求票 fail 但带明确原因。
- 调度器：`sandboxAccountLockedGate` 窗口内跳过沙箱候选（skip reason `sandbox_account_locked`，
  与 `sandbox_repo_session_busy` 同语义）。

### 2.4 落点决策（本机 E 盘，跨机器配置化）
- 本机：`E:\appData\pieqi\e2e-browser`（用户不愿占 C 盘；与既有沙箱任务数据
  `E:\appData\AICache\.pieqi` 同盘）。实测沙箱身份完整 Playwright e2e 4/4 PASS。
- 无数据盘机器回落 `%ProgramData%\pieqi\e2e-browser`（同为 srt-win ambient，实测可执行）。
- **不放 ~/.pieqi**：数据根混机器级二进制（备份/迁移/reaper 膨胀）、私有根 secret-deny
  信任区耦合、可执行性依赖 undocumented 自动 stamp ACL、per-user 重复 230MB。
  （技术可行已实测：doctor token probe 本就 stage 在 ~/.pieqi/sandbox/doctor-tmp 沙箱内执行。）
- **不放 Public 独立目录**：用户可见共享区，扎眼且散。
- **不放工作区/ms-playwright 缓存**：srt-win 拒执行会话写根内镜像（esbuild EPERM 同根因）；
  浏览器镜像另需 ambient/系统路径（14:00 对照实验）。
- srt-win 执行规则（探针实证）：① 会话 `--write-root` 内的可执行镜像拒执行；
  ② 浏览器镜像须在 ambient/系统路径；③ exec 直接目标用系统 cmd.exe 包装、node 走沙箱 PATH。

## 3. 验收门（发布前）

| 门 | 判据 |
|---|---|
| 沙箱全量 spec | run-sandbox.mjs 跑 employees/bot-exec 全 PASS（沙箱身份、E 盘浏览器） |
| 宿主全量 spec | run-host.mjs 31 断言 PASS（持久 profile + 双开关） |
| **4625 增量=0** | **PASS**（17:12 用户提权导出：过去 60min 双账户 4625 Count=0，NoMatchingEventsFound=零事件，覆盖全部探针与双通道验证窗口） |
| doctor | healthy；锁定韧性单测 + doctor 分类单测过 |
| 回归 | go test 基线对比无新失败；vitest；vue-tsc build（比 typecheck 严） |
| 发布纪律 | 先提交 → 前端 build → go build → restart.bat（查在途）→ 新 PID/hash/0 FATAL |

提权 4625 查询（管理员 PowerShell）：
```powershell
Get-WinEvent -FilterHashtable @{LogName='Security';Id=4625;StartTime=(Get-Date).AddMinutes(-30)} |
  Where-Object { $_.Message -match 'srt-sandbox|13631' } | Measure-Object | Select-Object Count
```

## 4. 残余风险与边界

- 文本策略挡不住**蓄意改写 worktree 内启动器源码**的绕过（需写根权限）；由锁定韧性层兜底
  blast radius（退避重试而非整批 fail）。沙箱威胁模型主要防 agent 意外自伤。
- headless shell 与 full Chrome 渲染有差异：**视觉基线仍留宿主 Chrome 通道**；
  沙箱通道跑数值/交互断言（换通道需重拍基线，ui-e2e.md §8 已有纪律）。
- Chrome/Playwright 升级：按 manifest 钉版复核（rev/sha256 同步更新 + 重跑预装）；
  抑制开关随版本可能变化，持久 profile 是跨版本兜底。
- 锁定退避窗口常量 11min（不读 net accounts）；策略改长则窗口后多试一轮再退避。
- 非 Windows / 沙箱关闭机器：只需宿主通道，无需预装浏览器。

## 5. 证据索引

- 日常流水：`.workbuddy/memory/2026-12-30.md`（07:26→16:40 全链路）。
- 探针：13:54/14:00（headless shell ×24 + EPERM 对照）、16:02（Public 完整 e2e 5/5）、
  16:20（ProgramData --version）、16:30（~/.pieqi 完整 e2e 4/4）、16:38（E 盘完整 e2e 4/4）。
- 上游：Chromium #562403601 / #541310282（comment 16）、Playwright #43036、
  win-chrome-lockout-triage（Chrome 159 实测双开关 1→0）。
## 6. 后续强化（2026-12-30 17:30，第二轮提交）

1. **引导固化**：`withSandboxGuidance` 把沙箱执行规则（run-sandbox 授权通道 / 禁系统 Chrome /
   写根内镜像拒执行 / 租约纪律）注入每个沙箱任务**首轮 prompt**（claude/ACP 两路径，续问不重复）。
   不靠人工注入引导词、不依赖章程版本。
2. **失败分类**：`OnTaskFailed` 结构化 `failure_class` 优先（sandbox_denied / sandbox_init_failed
   直接跳过自愈链）；`isInfraFailure` 增补沙箱装配/重启打断前缀与沙箱错误码关键词。
   infra 失败不再开 issue/fix 票（消除账户锁定连坐派生的空转 fix 票）；真实测试 FAIL 照常自愈。
   `prompt cancelled` 维持既有钉死判据（不算 infra）。
3. **auth 文件刷新自愈**：CodeBuddy 扩展刷新 token 会原子重写 auth info 文件（换 NTFS file_id），
   srt-win 拒重授导致暖池 restamp 持续失败（12-29 起）。`GrantRead` 遇 `file_id changed` →
   holder 级 revoke 清旧记录 + 全量重授追踪中的 read + 重试一次。**不能改目录级授权**：
   auth 目录含其他产品（workbuddy-desktop 等）凭据，精确文件授权是信任边界。
   取舍：revoke 同时 drop 会话级写扩租（persistent 写根不受影响），需重新审批——极罕见。

## 7. prompt cancelled 不再导致任务失败（2026-12-30 18:30，第三轮）

**事故（0d926059，P1-D 上下文检查器 UI）**：agent 为省 npm install，想
`cp -r ../40309efe.../web/node_modules web/node_modules`（邻票 worktree）→ OutOfLease 卡 →
用户 18:16 批准 → Grant 撞 `cross_attempt_root` 硬边界（其他活跃 Attempt 的根，人工批准也授不了）
→ fail-closed deny → codebuddy 对端取消整轮（stopReason=cancelled）→ `failTask("prompt cancelled")`。
审批与值守都没错；错在「对端取消整轮」被当成任务失败，以及弹了一张永远批不成的卡。

**修复（四层）**：
1. **弹卡前预检**：`LeaseSandbox.PrecheckGrant` 与 Grant 同源构造扩租约目标，只读干跑
   `AttemptRegistry.CheckRoot`；结构性不可授权（cross_attempt_root / 无可授权根）→
   `policy_deny（sandbox_grant_precheck:*）`，不弹卡、不浪费人工审批。
2. **限额自动续跑**：非用户拒绝的 `ErrPromptCancelled`（策略 deny / stall / 对端取消）→
   每 Attempt 最多 2 次自动续跑（`prompt_cancel_recover.go`），恢复 prompt 告知取消原因
   与沙箱纪律；用户主动拒绝仍走 cancelAfterDeny（落 cancelled 不变）。
3. **infra 兜底**：续跑预算用尽才落 failed，`prompt cancelled` 归 isInfraFailure——
   不派生 issue/fix 票（覆盖旧「不算 infra」钉死判据，用户 2026-12-30 明确指示）。
4. **引导固化**：sandboxExecutionGuidance 增「禁止读写其他票 worktree（跨 Attempt 硬边界）/
   依赖用 npm install、禁复制邻票 node_modules」。

**回归**：`TestPrecheckGrant_CrossAttemptRoot`（fs.write + shell cp 双形态、只读不登记根）、
`TestNotePromptCancelRecovery`（限额/Attempt 重置）、`TestWirePermission_OutOfLeaseGrantPrecheck`
（不可授权不弹卡 / 可授权照常弹卡）、isInfraFailure 与引导断言更新。
`TestWirePermission_ForbiddenAlwaysRunsInLegacyChain` 为 12-29 已记录基线失败
（isReadOnlyAdminRestartStatus 豁免冲突），HEAD 与 d366344 基线 worktree 复跑同失败，非本轮引入。

## 8. 沙箱票构建产物提升（2026-12-30 19:40，第四轮）

**事故（c0f57a1d，test P1-D 验收）**：test 票要验自己的构建，`cp build/pieqi.new.exe
E:/appData/AICache/.pieqi/bin/pieqi-n29.exe` 想找个可执行位置——被第三轮预检拒
（`sandbox_grant_precheck:cross_attempt_root`：bin 目录已被另一 Attempt 的获批扩租登记）。
预检+续跑都按设计工作（2 次恢复、无废卡），但 agent 换不了路径：写根内镜像被 srt-win
拒执行、ambient 目录沙箱写不了、部署位二进制不含本票改动——**工作流缺一条正路**。
第三次取消（19:19，偶发 stall 非 deny）用尽预算落 failed。

**修复**：
1. **宿主代拷提升接口** `POST /api/tasks/:id/e2e-bin`：源固定为本票 worktree 的
   `build/pieqi.new.exe`，目标 `<e2e_browser_path 父级>/e2e-bin/<taskID>/pieqi.exe`
   （ambient、沙箱只读+执行、WRITE_RESTRICTED 令牌写不了 → 提升后不可篡改）。
   临时文件+rename 原子落盘；未构建/未配置/非沙箱给明确 4xx。
2. **run-sandbox.mjs**：有本票构建且带 PIEQI_TASK_ID → 自动调提升接口用新二进制；
   失败退回 PIEQI_E2E_BIN（部署位）。test 票从此「构建完直接跑 run-sandbox」即可。
3. **引导词**：明示提升正路，禁止自行 cp 二进制到 bin/其他目录。
4. **续跑预算 2→3**：第三次取消多为偶发 stall，多给一次机会；用尽仍归 infra 不派 fix 票。

**回归**：`TestPostTaskE2EBin`（成功/未构建/非沙箱/未知任务/未配置）、预算与恢复 prompt
断言按常量计算、引导断言更新。遗留：e2e-bin/<taskID> 目录随任务终结的回收（reaper）未做。

## 9. 模型网关瞬断退避重试（2026-12-30 20:40，第五轮）

**事故（a49fbad3 / 065392ec）**：codebuddy 模型流量经本机 magpie 代理（127.0.0.1:3425）；
20:17 magpie 瞬断，两张 test 票的首个模型请求同时 `ECONNREFUSED`（-32001 Network error 502）
→ 被当成任务失败判死。网络瞬断是环境问题，不是测试结论。

**修复**：`net_retry.go`——`isTransientNetworkError`（-32001 + 连接类标记：ECONNREFUSED/
ECONNRESET/ETIMEDOUT/EPIPE/socket hang up/Network error/502/503）命中且会话仍活 →
每 Attempt 限额 3 次退避重试（20s/40s/60s），沿用原 prompt（会话历史已有本轮进度）。
配额 -32003 / 鉴权 401 / 无标记不重试。用尽仍落 `agent run:` infra 失败，不派 fix 票。

**回归**：`TestIsTransientNetworkError`（实际落盘错误正例 + 配额/鉴权/无标记负例）、
`TestNoteNetRetry`（限额/Attempt 重置/退避值）。
