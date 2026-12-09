# Intent · 飞书智能体执行配置与项目内对话

> 章程 `ssdd-8` · 第 1 章（Intent）· 需求 id `ed5e2024-a254-4f20-b9a8-998abd8c88c0`
> 输入：需求说明「飞书智能体执行配置与项目内对话」（诉求 I-1～I-4 + 设计定稿 §3 + 不做 §4）
> 落点：`docs/changes/20261209/ed5e2024/intent.md`（需求分支 `feature/20261209/ed5e2024` 的 worktree）
> 本章只对齐诉求：不写 AC、不写 UserCase、不写技术方案、不拆票。

## 1. 背景与现状

**用户任务（一句话）**：人已经在飞书里，想直接问「这个项目最近的数据怎么样」，而不必打开面板、新建任务、手填项目路径、再回到飞书贴结果。

**现状（代码事实，本会话核对）**：

| 事实 | 代码位置 | 后果 |
|---|---|---|
| `Bot` 只有 `ID / Channel / Name / Role / SysPrompt / AppID`，无 Agent、Model、ProjectPath、会话开关、白名单 | `internal/model/bot.go:28-36` | 收到消息只能走单机器人默认行为，无法按 bot 决定「用哪个 agent、在哪个目录干活」 |
| `ProjectPath` 是 **Task 的创建参数**，不是 bot 属性 | `internal/api/*_test.go` 的 `createTaskReq.ProjectPath` | 飞书侧要建任务就只能让用户/面板挑路径，做不到「一句话即建」 |
| `ReplyTarget` 只有 `ChatID` + `ReplyTo` | `internal/model/types.go:28-32` | 群聊里无法 @ 回提问者 |
| `MentionBot` 只在 **webhook** 路径解析（`mentions[i].name==""` 视为 @ 机器人） | `internal/channel/lark/lark.go:303-323` | 长连接路径 `convertP2Message` 完全不解析 mentions（`internal/channel/lark/longconn.go:90-136`）→ 群聊过滤在长连接下失效 |
| 无 `Conversation` / `Topic` / `OriginBotID` 任何实体或字段 | 全仓 `grep` 零命中 | 「按 bot+chat+user 组织多轮主题」「回复走来源 bot」都无落点 |
| 无项目级执行锁 | 全仓 `grep` 零命中 | 同项目并发 turn 会互相踩工作区 |
| 无 trace 校验（`verify-trace` / `TraceGate`） | 全仓 `grep` 零命中 | 「数字必须可反查」目前只靠 agent 自觉 |

**问题归并**：I-1 与 I-2 是同一根因（执行配置不在 bot 上，所以任务必须手填路径）；I-3 是入口准入；I-4 是质量闸门。设计定稿已把这四条收敛成一套实体与闸门，本章只确认「该不该做、做到什么边界」。

## 2. 诉求对照表

| # | 业务原话 | 标准表述 | 本项目适配性 |
|---|---|---|---|
| I-1 | 「Bot 只有身份字段，没有 agent、model、工作目录」 | Bot 记录新增执行配置：`Agent`、`Model`、`ProjectPath`、`ConversationEnabled`、`AllowedUsers`；由设置页维护、随 bot 下发；密钥类字段仍只留 per-bot 凭据文件，不进 API 响应 | 可做（字段与 API 均须扩，见 §4） |
| I-2 | 「用户在飞书一句话即建任务，不选路径」 | 飞书消息 → 一条 Task；`Agent / Model / ProjectPath` 取自该 Bot 的执行配置，用户不提供路径；配置缺失时拒绝建任务并回明确提示，不落默认真实目录 | 可做 |
| I-3 | 「白名单按人，非允许用户拒绝」 | 按飞书用户身份（`open_id` 优先，缺失回落 `user_id`）判定；不在 `AllowedUsers` 内则不建 Task、回一句拒绝；群聊仅处理 @bot 的消息，回复 @ 提问者 | 可做，但长连接 mention 解析是前置缺口（§4.2） |
| I-4 | 「agent 在 ProjectPath 内工作，调用项目自己的 CLI 取数；回答里的数字必须可反查」 | agent 的工作目录即 `ProjectPath`，可用项目内 CLI 取数；回答中的数字须带可校验的 trace，校验非 0 时按 `TraceGate` 档位处理（off 不校验 / mark 标注 / require 重试一次仍失败则不发结论） | 有条件做（依赖被问项目自带 `datahub verify-trace`；无此 CLI 的项目按 off 档降级，见 §7） |
| I-5 | 「设计定稿（已评审）：Conversation→Topic→Task；AppendTurn 与 Resume 分离；群聊 @；项目级锁；OriginBotID」 | 作为**上游契约**接收：实体层级、turn 与 recovery 的职责分离、按 `ProjectPath` 的 turn 级 OS 文件锁、Task 增 `OriginBotID`、`ReplyTarget` 扩 `MentionUserID`。本轮不重评 | 可做（部分为新增实体与迁移，见 §4.3） |
| I-6 | 「不做：主动推送、定时调度、notify 契约、STA 专属命令」 | 明确排除在范围外；本轮不因「顺手」引入 | 不做（见 §7） |

> 标准表述要满足「业务与产品指着同一句都认」：I-1/I-2 的共同落点是「bot 决定在哪、用什么干活」，I-3 是「谁能触发」，I-4 是「结论能不能信」。

## 3. 业界对照

| 惯例 | 通行做法 | 我们现在的差异 | 有意还是没意识到 |
|---|---|---|---|
| Bot = 配置化执行入口 | IM bot 绑定一个 profile（模型 / 工具集 / 工作区），用户只发言不选参数（Slack app / Copilot / 各类 agent bot 均如此） | Bot 只有身份与提示词，执行参数在每次任务创建时填 | **没意识到**（bot 建模停在「身份 + 提示词」） |
| 会话分层：Conversation → Thread/Topic → Run | 一次对话可含多轮独立主题；单轮失败不终结会话 | 只有 Task，无会话/主题层 | **没意识到**（当前是「一条消息一次任务」） |
| 群聊需显式 @ 触发 | 群里只有在被 @ 时才响应，回复带 @ 指向提问者，避免噪音 | webhook 有 `MentionBot`，长连接无；回复不带 @ | **没意识到**（长连接是后加路径，漏了同一套语义） |
| 按工作区串行化 | 同一仓库/工作目录上的写入型操作加锁（文件锁 / 队列），避免并发互踩 | 无项目级锁，并发靠人 | **没意识到** |
| 结论要有出处（citation / provenance） | 对外给出的数字必须能回溯到可复现查询；校验不过就不下结论 | 全靠 agent 自觉，无闸门 | **有意差异**在实现形态（本地 CLI + 校验非 0），**没意识到**在「没有兜底闸门」 |
| 准入控制（ACL / allowlist） | 按用户身份白名单，默认拒绝 | 仅有 `Role=admin/member`，无按人白名单 | **没意识到**（role 解决「特权命令」，不解决「谁能用」） |

## 4. 适配性结论

### 4.1 诉求对象判定

- **主诉求对象是代码行为**：四条诉求全部落在 `internal/model/bot.go`、`internal/channel/lark/*`、`internal/core/*`、`internal/api/*` 与设置页。不是「评审一份既有方案能否开工」。
- 输入中夹带一份 **§3 设计定稿（已评审）**，它是**上游契约**，本章按「已定」接收，不重新评审；但必须指出它与代码的**缺口**（下述 4.2 / 4.3），这些是代码缺口，属于实现面，不是文档评审面。
- 因此第 2 章不需要「逐条评审既有文档」的结论表；第 4 章**不得**出现「评审设计定稿」类执行票。若执行期发现定稿与代码事实冲突，退回第 2/3 章改，不在票里拍。

**结论：可做。** 四条诉求方向一致、互不冲突，且都能在本仓现有分层（渠道 → core → agent）内落地。

### 4.2 逐条适配性

| 诉求 | 结论 | 条件 / 说明 |
|---|---|---|
| I-1 Bot 执行配置 | 可做 | 需扩 `model.Bot` + `bots_store` + `api/bots` + 设置页表单；`ProjectPath` 须做存在性与越界校验（默认拒绝不存在目录） |
| I-2 一句话建任务 | 可做 | 依赖 I-1；配置不全时**拒绝并回提示**，不得回落到进程 cwd（否则等于在服务目录里跑 agent，风险高） |
| I-3 白名单 + 群聊 @ | 有条件做 | 条件：先补长连接 mention 解析（`convertP2Message` 目前 `MentionBot` 恒 false），并扩 `ReplyTarget.MentionUserID`；否则群聊语义只在一半入口成立 |
| I-4 项目内取数 + 数字可反查 | 有条件做 | 条件：`TraceGate` 默认 `off`（兼容无 `verify-trace` 的项目）；`require` 档须由项目侧显式开启；校验失败不得「编一个结论发出去」 |
| I-5 实体与锁 | 可做 | `Conversation/Topic` 为新增表（SQLite，ADR-0022 同库）；`OriginBotID` 为 Task 增列（需迁移）；项目锁为进程内 OS 文件锁，不影响现网单任务行为 |
| I-6 不做项 | 不做 | 见 §7 |

### 4.3 设计定稿与代码的三处硬缺口（必须在第 3 章定形态）

1. **长连接 mention 缺失**：`longconn.go:90-136` 不解析 mentions，也不判 chat_type。群聊过滤若只改 webhook，等于「部署在长连接下就失效」。
2. **`ReplyTarget` 无 `MentionUserID`**：`types.go:28-32` 只有 `ChatID/ReplyTo`；要 @ 提问者必须扩结构并让 lark `Send` 支持 `<at user_id>` 片段。
3. **无 `Conversation/Topic` 承载**：Task 目前是唯一持久实体（`~/.pieqi/tasks/pieqi.db`）。新增两层要么同库建表，要么放独立文件；第 3 章定，不在本章拍。

## 5. 仓库就绪度

**体检结果：通过，无阻塞。**

| 项 | 实测 | 结论 |
|---|---|---|
| 当前分支 | `feature/20261209/ed5e2024`（worktree 检出） | 正确，文档随分支走 |
| 工作区 | `git status --porcelain` 为空 | 干净 |
| 提交基线 | 有历史（`a8b479e` 起） | 不是「代码没进过 git」 |
| 远端 | 有 `origin`（github.com/chenys101/pieqi） | 可合入、可 review |
| `.worktrees/` 忽略 | `.gitignore:144` 已含 `.worktrees/` | 不会污染 `git status`、不挡合并前脏检查 |

- 前置约定：本轮**只写文档**，不改代码、不建票 worktree、不跑构建；运行期数据在 `~/.pieqi/`，不入仓。
- 唯一需在交付末期确认的事：合回 `feature/20261209/ed5e2024`（本 worktree 已基于该分支），不直接推 main。

## 6. 术语表

> 以下为本轮新增概念，**尚未并入 `docs/CONTEXT.md`**；第 3 章定形态后由实现票同步补 CONTEXT（避免术语两处打架）。

| 术语 | 含义（一句话） |
|---|---|
| Bot 执行配置 | Bot 上的 `Agent / Model / ProjectPath / ConversationEnabled / AllowedUsers` 五元组，决定「在哪、用什么、谁能用」 |
| Conversation | 按 `(bot, chat, user)` 组织的会话容器，一个飞书对话里的长期上下文 |
| Topic | Conversation 下的一个话题（`session_id`、`summary`、`transcript`），对应 agent 侧一段可续接的会话 |
| Task (attempt) | 一次执行尝试；Task 失败**不等于** Topic 结束 |
| Turn | 一次「用户发言 → agent 回答」的完整回合 |
| AppendTurn | 在已有 Topic 上追加一轮（正常对话路径） |
| Resume | 仅用于 recovery：进程/会话丢失后按 `session_id` 续跑，不承担正常对话 |
| ReplyTarget | 回复目标：`ChatID`、`ReplyTo`，本轮扩 `MentionUserID` |
| MentionBot | 本条消息是否 @ 了机器人；群聊准入依据 |
| TraceGate | trace 校验闸门三档：`off` / `mark`（标注不拦）/ `require`（非 0 重试一次，仍失败不发结论） |
| 项目级执行锁 | 按 `ProjectPath` 的 turn 级 OS 文件锁；进入 `waiting_input` 释放 |
| AllowedUsers | 允许使用该 Bot 的飞书用户身份列表（默认拒绝） |

## 7. 范围

**做**

- I-1 Bot 执行配置（字段 + 存储 + API + 设置页）。
- I-2 飞书一句话建 Task，执行参数取自 Bot 配置。
- I-3 按人白名单 + 群聊 @bot 过滤 + 回复 @ 提问者（含长连接路径补齐）。
- I-4 agent 在 `ProjectPath` 内工作，`TraceGate` 三档闸门。
- 支撑实体：Conversation / Topic、Task `OriginBotID`、项目级执行锁。

**明确不做**

- 主动推送、定时调度、notify 契约、STA 专属命令（输入 §4）。
- 不改本仓鉴权模型（`internal/auth` 的 CF Access / `?token=` 不动）；白名单只作用于 bot 消息入口。
- 不新增 IM 渠道（wecom / wechat 不纳入本轮）。
- 不做会话历史的 UI 回放页（Topic transcript 只作 agent 续接与审计，不新建前端浏览界面）。
- 不做多 Bot 并发调度改造（并发槽仍是现有机制）。
- 不重评「设计定稿 §3」（已评审，作为约束接收）。

## 8. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| U-1 | `AllowedUsers` 为空时是「放行所有人」还是「拒绝所有人」 | **拒绝所有非管理员**（安全默认） | 若产品希望「空=不限」，第 2 章改；影响 I-3 的 UC |
| U-2 | 白名单身份用 `open_id` 还是 `user_id` | `open_id` 优先，缺失回落 `user_id`（与现有 `userID` 解析一致） | 若飞书侧只稳定给一种 ID，第 2 章收敛 |
| U-3 | `Model` 为空时语义 | 继承 agent 默认模型 | agent 侧无默认模型时需强制必填 |
| U-4 | `ProjectPath` 不存在 / 非目录 / 符号链接越界 | 建任务前校验，不通过则拒绝并提示，不回落进程 cwd | 若允许「先建任务后补目录」，改 I-2 的异常分支 |
| U-5 | 非白名单用户的回复话术 | 明确回一句「未授权使用」，不静默丢弃 | 若担心暴露 bot 存在，改静默 |
| U-6 | `ConversationEnabled=false` 语义 | 每条消息新建 Topic，不续历史 | 若希望「只保留最近 N 轮」，另立诉求 |
| U-7 | 项目锁等待策略与超时 | 等待 + 超时回「排队中」提示；具体时长待定 | 长任务场景需实测后定阈值 |
| U-8 | `TraceGate` 默认档 | `off`（兼容无 `verify-trace` 的项目） | 若默认 `require`，必须所有被问项目自带该 CLI |
| U-9 | 群聊回复是否必须 @ 提问者 | 是（`MentionUserID` 非空则拼 @） | 飞书 API 对 `<at>` 片段有限制时降级 |
| U-10 | 被问项目无 `datahub verify-trace` 时 | 按 `off` 档运行，回答标注「未校验」 | 若要求「无校验即不发结论」，则等同强制 `require` |

> 以上均为「默认值 + 标注待确认」，不写成定论；第 2 章据此起草 UC/AC，若用户拍板不同口径再回改本章对应行。
