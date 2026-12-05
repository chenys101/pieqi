# 选项（结构化提问）· 现状与结论

| 字段 | 值 |
|---|---|
| 状态 | **调研完成 · 本次不实施**（2026-11-26 决定：只沉淀，不改代码） |
| 日期 | 2026-11-26 |
| 触发 | PE Auto 推进线框的 A/B/C 选项卡评审（[pe-interaction-contract.md](../ui-design/pe-interaction-contract.md) §4（原 `archive/notes/pe-auto-advance-ui.md` §2.1a）） |
| 相关 | `docs/CONTEXT.md`「DecisionKind」、ADR-0008 / ADR-0015（审批降级）、`internal/core/choice_prompt.go`、`internal/agent/acp.go` |

## 0. 一句话

pieqi 今天**没有任何「选项」能力**：用户能点的只有权限卡的「批准 / 拒绝」；`Decision{Kind:choice}` 那条链路是死代码；ACP 里真正的提问通道 `elicitation/create` 我们没实现，生态当前也没人发。**将来要做只能走 MCP 工具**，本次不做。

## 1. 现在真实的交互

```text
agent 在正文写「1. … 2. …」或「A: … B: …」
  → 用户在输入框打一段自然语言
  → POST /api/tasks/:id/intervene {kind: append_prompt, text: "本机 7 天"}
  → agent 从自然语言里再猜一遍
```

三个缺口，都不在 UI 层：

| 层 | 缺什么 | 后果 |
|---|---|---|
| 能力层 | agent 没有「问一个有选项的问题」这个动作可调用，只能说话 | 模型想给选项也只能写在正文里 |
| 数据层 | `Decision.Options []string` 只有文案，没有 id / 说明 / 推荐；`Intervention` 没有 `option_id` | 就算点了按钮，落库也只是「一段话」，没法统计、没法驱动门禁 |
| 渲染层 | 没有「正文某段变成按钮」的逻辑 | 手机端 / IM 只能打字 |

## 2. 代码事实

| 位置 | 事实 |
|---|---|
| `internal/core/task_runner.go:2019` | `maybePauseForChoice` 直接 `return false`（注释写明：非 Claude 后端对 `[CHOICE]` 标记遵从不稳、自创变体） |
| `internal/core/task_runner.go:2028` | 真正的实现 `maybePauseForChoiceDisabled` 保留完整逻辑，**无调用者** |
| `internal/core/task_runner.go:2000` | `setWaitingInputChoice` 只在上面那个 disabled 函数里被调 ⇒ **全仓库无生产者** |
| `internal/core/choice_prompt.go:36` | `ChoicePromptSection`（列方案 + ★ 推荐）**没接线**：`cmd/pieqi/main.go:226` 给 sysPrompt 传 `""`，`config.example.yaml:128` 的 `sys_prompt` 也是空串 |
| `internal/model/task.go:44,88` | `DecisionKindChoice` 与 `Options []string` 还在（纯文本数组） |
| `internal/api/tasks.go:439` | choice 决策只接受 `append_prompt`（把选项文本当新 prompt 发） |
| `internal/core/task_store.go:440,459`、`soft_complete.go:34` | 启动恢复 / 软完成仍按 choice 分支处理 —— **死分支但不是无害**：读代码的人会以为能力存在 |
| `web/src/types/api.ts:45` | 「choice=多选（已废弃，兜底保留）」 |
| `web/src/features/session/components/ApprovalBanner.vue:2` | 「choice（已废弃）→ 提示文本回复」 |

唯一还有结构化选项的地方是**权限审批**：`internal/core/agent_perm.go:860` 用 `Options: ["approve","deny","approve_session","approve_turn"]` 声明「这张卡能显示哪几个按钮」，前端据此渲染。那是允许/拒绝，不是「选 A 还是 B」。

## 3. 死链路长这样

```text
[CHOICE] 文本标记 ──► parseChoiceBlock ──► setWaitingInputChoice ──► waiting_input(choice)
        ▲                                        ▲                         │
        └── 需要 sys_prompt 注入协议（未接线）     └── 调用者已注释禁用        ▼
                                                              用户点选项 = append_prompt(文本)
                                                                         │
                                                              Resume 新进程，agent 再猜一次
```

`maybePauseForChoice` 的 `return false` 是这条链上唯一的开关。恢复它只是「半天工作量」，但**当初证伪的原因还在**，而且答案依旧只能靠文本回灌（见 §7 的 P3）。

## 4. ACP 里的两件事，必须分开

| | `session/request_permission` | `elicitation/create` |
|---|---|---|
| 语义 | 允许 / 拒绝**这次工具调用** | 向用户**提一个结构化问题** |
| 选项形态 | `optionId` + `name` + `kind`，kind 只有 allow_once / allow_always / reject_once / reject_always | form 模式带 JSON Schema，`properties` 里给 enum / oneOf 就是选项 |
| pieqi 状态 | **已完整对接**（`acp.go` + `perm_kind.go` + 审批卡） | **未实现** |
| 协议状态 | 稳定 | **UNSTABLE**（`acp-go-sdk v0.13.5` 的 `ClientMethodElicitationCreate`） |

pieqi 侧的具体缺口：

- `internal/agent/acp.go:594` 的 `Initialize` 只声明 `ClientCapabilities{Fs:{ReadTextFile,WriteTextFile}}`。
- SDK 里 `ClientCapabilities.Elicitation *ElicitationCapabilities` 是有的，我们留 `nil` ⇒ 能力为 false，规范实现方不会发。
- 也没有实现 `UnstableCreateElicitation` 处理器 ⇒ 就算对方硬发也是 method not found。

权限选项装不下业务选项的原因很直接：optionId 由 agent 给、语义固定为放行/拒绝；「本机 7 天 / 30 天 / 跨设备同步」这种业务语义没有位置可放。

## 5. 生态实测（2026-11-26）

| Agent | elicitation | 依据 |
|---|---|---|
| **dsh**（`@deepseek-ai/dsh` 0.2.1-alpha.2） | **明确不做** | `dsh-acp` README：`session/load, modes, commands, plans, terminals, client filesystem operations, and elicitation remain outside this automation surface`；并写明 `MCP tools only` |
| **claude-agent-acp**（0.112.0） | v1 **没有**，v2 preview 才有 | README 的 v1 方法清单只有 `initialize / session/new / session/load / session/prompt / session/cancel` + slash 命令 + MCP-over-ACP；v2 preview 才列 `permission requests, elicitation`。pieqi 拉的是 `npx -y @agentclientprotocol/claude-agent-acp@latest` 的 v1 默认路径 |
| **cursor-agent** | 不作为 ACP agent 发 | 包内 `elicitation` 只出现在它作为 **MCP 客户端**处理服务器请求的路径（`elicitationFactory`）；`ask_user` 是 computer-use 失败时的建议动作枚举，不是提问工具 |
| **Claude Code TUI** | 自渲染，不经协议 | 内置 `AskUserQuestion` 工具（本机 `claude.exe` 字符串命中 52 次），选项卡由 CLI 自己画 |

结论：**现在实现 elicitation 买不到任何东西** —— 三个 agent 一个都不会发。最多保留一个能力探测位。

## 6. 结论：CLI 的「选项提问」本质是 tool call

| 形态 | 机制 | 选项怎么出来 |
|---|---|---|
| Claude Code TUI | 内置 `AskUserQuestion` 工具 | CLI 自己渲染，不经 MCP 也不经 ACP |
| Claude Code 走 ACP | 适配器没有映射到 permission / elicitation | 能力在适配器这层丢了，只剩正文文字 |
| dsh | 没有内置提问工具，`MCP tools only` | 只能正文写，或靠 MCP 工具 |
| cursor-agent | 有权限通道，无提问工具 | 只能正文写 |

差别只在「谁渲染、谁回答」。所以 **MCP 不是「大家都在用的做法」，而是唯一一条 pieqi 能控制、且几家都实现的注入面**。

## 7. 若将来要做

| 路径 | 做法 | 成本 | 评价 |
|---|---|---|---|
| **P1 前端派生** | 约定 agent 用有序列表 / 任务列表写选项，前端把行渲染成按钮，点击 = 发送该行原文 | 1–2 天 | 止血/演示可用；无结构化回传，IM 用不了，门禁算不出 OQ 关闭 |
| **P2 MCP 工具（推荐）** | pieqi 起进程内 MCP server，提供 `ask_choice{question, options[], default}`；agent 调用 → 建 `Decision{Kind:choice}` + `waiting_input` → 用户选 → **`option_id` 作为 tool_result 返回**，同一 turn 继续 | 3–5 天 | 不退出进程、不 resume、不解析文本；答案结构化可落断言；PWA/IM 共用一张卡。风险：宿主重启会断阻塞中的 tool call（与审批卡同类问题，可复用恢复机制） |
| P3 复活路径 B | 把 `return false` 换回调用 disabled 实现 | 半天 | 不推荐：靠模型自造标记，已证伪一次，答案仍靠文本回灌 |

走 P2 时必须同时补数据模型，否则能力有了也存不下「他选了哪个」：

- `Decision.Options`：`[]string` → `[]{id, label, detail, recommended}`（线框要展示的「后果提示 / 推荐」无处安放）。
- `Intervention`：加 `option_id`（现在只有 `choice` 的 approve 家族与 `text`）。

## 8. 待验假设（动手前必须先验）

**假设**：`claude-agent-acp` 可能把 `AskUserQuestion` 映射成 `session/request_permission`，用自定义 optionId 承载选项。

若成立，现有的放行逻辑会静默答错：审批卡只显示「批准 / 拒绝」，`PickAllowOptionID`（`internal/agent/perm_kind.go:33`）优先取 `allow_once` 的 optionId ⇒ 用户点「批准」等于恒定回答「第一个 allow 选项」，与他在 A/B 里真正想选的无关，而且他根本看不到 A/B。

**验法**：起一个隔离 HOME 的 claude ACP 会话，prompt 写「用 AskUserQuestion 工具问我选 A 还是 B」，看 pieqi 日志里的 `acp permission` 行：

- options 里出现非 `approve/deny/approve_session/approve_turn` 的 optionId ⇒ 假设成立，必须先解决语义压缩再谈选项。
- 日志只有 text 事件、正文里出现 A/B ⇒ 假设不成立，走 P2 即可。

## 9. 什么时候重新评估

1. `claude-agent-acp` 的 v2 转正、v1 也带 `elicitation`；
2. dsh 松口支持 `elicitation`（README 那条「outside this automation surface」被删掉）；
3. 需要把「用户选了哪个」入库 / 统计 / 驱动门禁（PE 的 `OpenQuestion` = 0 才过门，现在就卡在这）；
4. 有大屏之外的强需求：飞书 / 移动端要能点选项而不是打字。

## 10. 非目标

- 不实现 `elicitation/create`（生态未跟上，见 §5）。
- 不复活 `[CHOICE]` 文本标记协议（§7 P3）。
- 不改审批卡语义（批准/拒绝 ≠ 选方案，两者不要合并）。
- 不为「选项」新增独立菜单 / 页面 —— 它只能是决策卡的一种形态。

## 11. 证据附录（可复现）

```bash
# 死链路开关
grep -n "maybePauseForChoice" -A 4 internal/core/task_runner.go
# 生产者归零
grep -rn "setWaitingInputChoice\|DecisionKindChoice" --include=*.go internal cmd | grep -v _test
# sys_prompt 未接线
grep -n "ChoicePromptSection" -r --include=*.go . ; grep -n "sys_prompt" config.example.yaml
# ACP 能力声明
grep -n "ClientCapabilities" -A 3 internal/agent/acp.go
# SDK 的 elicitation（UNSTABLE）
grep -rn "ClientMethodElicitationCreate" ~/go/pkg/mod/github.com/coder/acp-go-sdk@v0.13.5/constants_gen.go
# 生态（路径按本机 node 全局安装布局，换机器按 command -v 推一下）
D=$(dirname "$(command -v dsh)")/node_modules/@deepseek-ai/dsh/node_modules/@deepseek-ai/dsh-acp
grep -n -i "elicitation" "$D/README.md"
grep -a -c "AskUserQuestion" "$(dirname "$(command -v claude)")/node_modules/@anthropic-ai/claude-code/bin/claude.exe"
```
