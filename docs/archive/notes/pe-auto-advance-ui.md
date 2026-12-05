# PE Auto 推进 · UI 交互定案（v2）

> ⚠️ **已归档（2026-12-05）**：交互契约已并入 [`docs/ui-design/pe-interaction-contract.md`](../../ui-design/pe-interaction-contract.md)。本文只作设计过程与论证保留，**改交互不要改这里**。

| 字段 | 值 |
|---|---|
| 状态 | **交互定案 · 待你点头后换线框进施工** |
| 日期 | 2026-11-26 |
| 线框 | [ui-mock-pe-autopilot.html](ui-mock-pe-autopilot.html) |
| 前置 | [pe-autopilot-ui.md](pe-autopilot-ui.md)（入口/升格仍有效）；复盘样本 `5450ab88` |
| 相关 | ADR-0023、[plan-engineering.md](plan-engineering.md)、[structured-choice.md](structured-choice.md)（OQ 选项卡依赖的「结构化提问」尚未实现，本稿只定交互） |

## 0. 一句话

**阶段是规划会话里的章节，不是票。**  
人看到的默认面是「进度条 + 当前章摘要 + 决策收件箱」。收件箱空且未暂停 → runner 自己切章 / 过门 / Publish+物化 / 按依赖 Start。  
**禁止**再把 Intent/Business/System… 手填成 6 张一词 prompt 的票。

## 1. 为什么现行 PE 是垃圾（交互层定罪）

| 现行 `PlanEngineeringPanel` | 人以为在干什么 | 实际发生 |
|---|---|---|
| 下拉选 stage +「加节点」 | 在规划 | 在造执行票；`prompt = title` |
| 「发布并物化」常带 `force:true` | 过了门禁 | 断言空 = 门禁空转；pack `max_nodes`/串行未约束 |
| 阶段名当票名 | IBSER 流程 | 6 张并行、无依赖、正文不进 prompt |
| 无规划会话面 | Autopilot | 无人推进；全靠人手点 Start |

交互目标：**把「造 DAG」从人的主路径拿掉**，改成「看进度 / 答决策 / 确认 Publish 预览」。

## 2. 自动推进状态机（产品面）

```text
idle
  → pe_running          # runner 在写当前章（同一规划会话）
  ⇄ pe_waiting_decision # 仅 OpenQuestion / 未接受 Assumption / Publish 预检失败
  → pe_publish_preview  # 门禁过：展示最终票 prompt/依赖/合入策略（人可一键确认或设自动）
  → exec_running        # 已 Pin+物化；根节点自动 Start
  ⇄ exec_waiting_human  # 真·L2+/L3 工具审批；或启动前体检失败
  → done | failed | paused
```

### 2.1 章（流程）≠ 票（执行）

| 章 | 产物真源 | 会不会物化成票 |
|---|---|---|
| Intent | **`docs/plans/req-<id8>-intent.md`**（可短）+ 断言索引 | **否** |
| Business | **`docs/plans/req-<id8>-business.md`**（AC 正文主要在这）+ 断言索引 | **否** |
| System / Solution | 同目录 `…-solution.md` 等 | **否** |
| Engineering | PlanRevision 节点 DAG（prompt 可引用上述 md） | Publish 后才物化 |
| Publish | 不可变 Revision + Pin；规划 md 已在 `req/<id8>` 上 | — |
| Run | 执行票；读 plans md / 每票 handoff 文件 | 票在这里才出现 |

### 2.1-md 章产物用 Markdown 承接（尤其 Business）

**合适，而且定为默认。** 会话聊过就散；卡片摘要装不下 Business。真需求的连续性放在**仓库里的 md**，UI/门禁/后续票都读文件。

| 问题 | 定案 |
|---|---|
| Intent 往往很薄？ | **允许。** intent.md 可以短（Goal / 不做 / Decisions / 开放问题）。薄不是缺陷，是诚实。 |
| Business 靠啥变厚？ | **business.md 长出来。** agent 读 intent.md + 项目上下文写 AC 表；人「告诉 agent」也是改这个文件。 |
| UI 转正卡还要吗？ | 要，但是 **md 的投影**：摘要 + 过门清单 +「打开 / 预览 md」。不以卡片当唯一正文。 |
| PlanDraft 断言？ | **索引 / 门禁用**（OQ、Assumption、accepted_risk）。由 agent 写 md 时同步；冲突以 md 为准再抽一次。 |
| 路径 | 固定：`docs/plans/req-<id8>-intent.md`、`…-business.md`（按需求隔离，禁止多票抢同一个 `handoff/req-*.md` 当章正文）。 |
| 何时落盘 | 规划会话在项目 cwd（或挂 `req/<id8>` 的规划 worktree）**边写边存**；过门确认 = 内容冻结意涵，不是「此时才第一次创建文件」。 |
| 俗语、内容少 | 先对齐项目 → 仍先落一版短 intent.md → Business 再扩；**不**等用户写长需求再开始。 |

```text
原话（少）
  → pe-sess 读仓库
  → 写短 intent.md（真源）→ UI 投影过门
  → 同会话读 intent.md → 写/改 business.md（真源）
  → UI 投影 AC 过门
  → Solution / Engineering 只引用这些 md，不靠聊天记录
```

**禁止：** 章正文只活在 SQLite/卡片里、worktree 里看不见；Business 阶段还让人在对话框里「回忆」Intent。

UI 进度条固定：

`Intent → Business → Solution → Engineering → Publish → Run`

（System 并入 Solution 章内小节，不占独立进度位，避免再被手填成票。）

### 2.1a Intent / Business：随口一句怎么「转正」（本版补钉）

这两章的产品职责不是「再聊两句」，而是 **把不合格输入变成可过门的结构化产物**（真源见 §2.1-md）。主面必须同时看到：**原话**、**md 投影（转正稿/AC）**、**过门清单**、**打开 md**。

> **施工前置**：本节的 A/B/C 选项卡、`决策收件箱`、「答完写 Decision」依赖「结构化提问」能力，pieqi 现在**没有**（`Decision{Kind:choice}` 是无生产者的死代码）。缺口、三条实现路径与数据模型改动见 [structured-choice.md](structured-choice.md)。在此之前，选项只能靠正文文字 + 用户打字。


#### 规划会话：Intent/Business **必须**有（且同一条）

**要。** 这两章不是表单引擎，是 **一条持续的规划会话** 在跑：

| 要会话承接的原因 | UI / 行为 |
|---|---|
| 俗语/模糊要先落地到**本仓库** | 进 Intent 后先「读项目上下文」；主面「对齐项目中…」 |
| 原话 ↔ 代码事实关联 | 依据写进 intent.md（或链接）；卡上可展开 |
| 改稿要理解前文 | 「告诉 agent」→ 同会话改 **md**；人不通改正文 |
| Intent → Business 不断档 | 同 `pe-sess-*`；Business **读 intent.md、写 business.md** |
| Intent 内容少 | 正常；厚内容长在 business.md，不靠聊天气泡 |

默认面：进度 + md 投影卡 +「打开 md / 打开规划会话」。人不必盯会话流。

**禁止：** 无会话纯规则填 Goal；两章各起互不相关 agent；Business 不落盘只存在 UI。

#### 改动模型：人发起意思，agent 落笔

| 角色 | 做什么 | 不做什么 |
|---|---|---|
| 人 | 答 OQ 选项；点确认过门；点「改…」并写一句大致意思 / 选预设反馈 | 主路径里当编辑器改 Goal/AC 长文 |
| Agent（规划会话） | 读上下文 → **写/改对应 md** → 同步门禁断言；把模糊话钉到项目事实 | 等人手改完字再过门；只改卡片不改文件 |

改动入口统一成 **「告诉 agent」抽屉**（一句反馈 + 作用范围）：

- Intent → 改 `…-intent.md`  
- Business → 改 `…-business.md`（整份或某 AC 节）  

提交后主面「agent 正在改 md」→ 投影卡从文件刷新 → 人再确认。人主路径不直接当 md 编辑器（高级可「在仓库打开」）。

#### 输入从哪来（都可能很烂）

| 来源 | 典型原话 | Intent 起始姿态 |
|---|---|---|
| 新建需求 · 只有标题 | 「搞个记住我」 | **全量转正**：必跑澄清 → 草案卡 → 人过门 |
| 新建需求 · 说明很水 | 「优化一下登录」+ 空 AC | 同全量；从说明抽候选 Goal |
| 新建需求 · 材料较满 | 三段说明 + 3 条 AC | **轻量转正**：自动填草案，OQ=0 时可一键过门（仍展示转正稿，不静默跳过屏） |
| 会话升格 | 打磨 Task 摘要 + 轻确认里改过的说明/AC | **种子热启动**：Intent 预填；缺项才问；够格仍展示对照再确认 |

**创建门禁（相对旧稿放宽）：** 新建需求 **允许仅标题**（标题+cwd 即可提交）。说明|AC 空不阻断创建，只把姿态标成「材料薄 · 全量转正」。旧「说明|AC 至少一侧非空」降为**推荐**，不再挡随口一句进 PE。

禁止：材料一粘就 `Intent ✓` 且主面无转正稿（旧线框的漏洞）。

#### Intent 章：机器做什么 / 人看到什么

```text
原话（只读条）
  → 规划会话启动（若无）· 先读项目上下文并关联原话
  → 同会话写转正稿（可展开「依据」）
  → 缺口 → 决策收件箱 OQ（选项优先）
  → 主区「Intent 转正卡」
  → 人若要不满意：开「告诉 agent」写大致意思 → agent 改稿 → 回转正卡
  → 过门清单全绿 → 「确认 Intent，进入 Business」
```

**进章后强制前奏（主面可见，可离开）：**

1. **对齐项目**：扫 cwd 相关模块（如已有登录/session/cookie）  
2. **关联原话**：把「搞个记住我」映射到「登录页 + remember cookie」一类事实  
3. 再写 Goal；关联不上或冲突 → 先抛 OQ，不瞎编合格 Goal  

**转正稿字段（UI 必显）：**

| 字段 | 合格线 |
|---|---|
| Goal | 一句、可验证；禁止复述口头禅；应能对照到项目某处 |
| 不做 | ≥1 条，或「暂无并接受风险」→ Assumption |
| Decisions | 已拍板约束 |
| OpenQuestions | 未答则不能过门 |
| Assumptions | 未 `accepted_risk` 则不能过门 |
| 依据（可折叠） | 读过的路径 / 与原话的对应一句 |

**过门清单（Intent → Business 前）：**

1. 已完成至少一轮「对齐项目」  
2. `docs/plans/req-<id8>-intent.md` 已存在（可短）  
3. Goal 非空且 ≠ 原标题原话  
4. 不做已填或 Assumption 已接受  
5. 阻断级 OQ = 0  
6. 人点过「确认 Intent」

主面布局（Intent ●）：

- 顶：原话 + 状态「对齐项目中 / 转正中 / 待确认」+ intent.md 路径  
- 中：转正稿（md 投影）+ 折叠依据  
- 底：过门清单 +「确认 Intent」  
- 次要：**告诉 agent 改 md** · 打开/预览 intent.md · 打开规划会话 · 暂停  

#### Business 章：同会话长 AC（决策 + 人发起、agent 改）

| 类型 | 何时 | UI |
|---|---|---|
| **A. 系统要你决策** | 口径/测法/是否超范围 | 决策卡 OQ（Business ●） |
| **B. 你要改** | 某条不对 | 「对这条告诉 agent」→ 一句意思 → agent 改该条 |
| **C. 你不满意整份** | 矩阵整体歪 | 「告诉 agent 重写全部」+ 反馈句 · 或「退回改 Intent」 |

```text
已确认 Intent（同 pe-sess 续写）
  → agent 带着项目上下文 + Intent 起草 AC
  ⇄ Business OQ
  → 人「告诉 agent」改一条/全部 → agent 落笔
  → 清单全绿 +「确认 Business」
```

**A. 典型 OQ：** Done= 人工 vs 自动；「7 天」墙钟 vs 滑动；是否补「默认关」AC；与「不做」冲突 → 删/deferred/退回 Intent。

**B. 单条（主路径，无正文编辑器）**

| 操作 | 作用 |
|---|---|
| 告诉 agent… | 抽屉：大致意思 → 规划会话改该条 |
| deferred | 人可直接勾（轻量状态，不必 agent） |
| 变成问题 | 升 OQ；Goal 错了则退回 Intent ● |
| 不要这条 | 告诉 agent「删掉 AC2」或一键「请 agent 删除」 |

**C. 整卡**

| CTA | 作用 |
|---|---|
| 确认 Business | 清单全绿可点 |
| 告诉 agent 重写全部 | 同会话按反馈重生成；Intent 不动 |
| 退回改 Intent | 撤 Intent ✓；可附带一句给 agent |
| 请 agent 补一条 | 人一句「还要验退出登录」→ agent 加 AC+Done= |

**过门清单：** ≥1 未 deferred AC；每条 Done=；Goal 被覆盖；Business OQ=0；人点确认。

主面：Goal 条 · AC 列表（告诉 agent / deferred / 变成问题）· 决策卡可压上 · 底栏确认。

线框：I1 含「对齐项目」；I2/Biz「告诉 agent」；Biz2 决策；Biz3 重写反馈。

#### 随口一句完整示例

| 步 | 人 | 系统（同一 pe-sess） |
|---|---|---|
| 入 | 「搞个记住我」 | Intent ●；读登录/session 相关代码 |
| 对齐 | 可离开 | 依据：已有 JWT cookie；原话≈记住我 |
| 澄清 | 点「7 天本机」 | Decision |
| 确认 | 「确认 Intent」 | Intent ✓ → Business ●（同会话） |
| AC | 可离开 | 按 Intent+仓库生成 AC |
| 决策 | 点「人工点验」 | 改 Done= 口径 |
| 改稿 | 「AC2 别写清会话」 | agent 改 AC2，人不通改字 |
| 确认 | 「确认 Business」 | Business ✓ → Solution ● |

OQ 不答则不过门，绝不静默打钩。

### 2.2 什么叫「自动」

| 自动（默认开） | 不自动 |
|---|---|
| 章写完且门禁空 → 切下一章 | 升格（须人点） |
| Engineering 门禁空 → 进入 Publish 预览 | 覆盖已有 running/completed 票（二次确认） |
| 预览确认（或设置「空收件箱自动 Publish」）→ 物化 | L2+/L3 工具审批 |
| 依赖已满足的 planned 票 → Start | 启动前体检失败（脏工作区等） |
| 合入 `req/*` 由 pieqi 执行（人看不见合入审批卡） | `git push` / 删 / 工作区外写 |

暂停：「暂停自动推进」冻结切章与自动 Start；已在跑的票不杀。

## 3. 人介入白名单（只这些打断）

### 规划期（决策收件箱）

1. **OpenQuestion** — 选项卡或自由答；未关不得 **Intent/Business 过门**，更不得进 Publish 预览  
2. **Assumption** — 「接受风险」或改写成 Decision（含「暂无不做」）  
3. **Intent / Business 过门确认** — 默认须人点「确认 Intent / 确认 Business」（见 §2.1a）；转正稿不合格时 CTA 禁用并标红清单  
4. **Publish 预检失败** — prompt=标题、无依赖的多节点、超过 pack `max_nodes`、缺 covers_ac（有 AC 时）→ 展示原因，可「回 Engineering 改」或（显式）Force  

### 执行期（审批收件箱，复用既有 ApprovalCard）

4. 真高风险工具（L2+/L3）；**不含**合入 `req/*`（系统代做）  
5. **启动前体检** — 主工作区未提交且会影响 worktree 可见性 → 阻断 Start，CTA：「去提交 / 仍强制」（强制须勾确认）

### 明确不弹

阶段切章、保存草案、选 Agent/模型（走设置默认）、L0、依赖齐后的 Start、合入 req 分支、只读自检配方。

## 4. 页面信息架构（需求详情 = 唯一主面）

替换现行双轨里的手填 `PlanEngineeringPanel`。

### 4.0 宽屏双栏（定案）

**宽屏（建议 ≥1100px）默认就是你圈的那种交互：**

```text
┌─────────────────────────────┬──────────────────────────┐
│ 左 · PE 结构化面              │ 右 · 规划会话 pe-sess-*   │
│ Header + 进度条               │ 同会话事件流（对齐/思考/   │
│ 原话 · md 投影 · 过门清单      │ 工具/依据）               │
│ OpenQuestion 选项卡（主路径）  │ 底：输入框（告诉 agent /   │
│ Publish 预览 / Run 列表       │ 自由补充，非第二会话）     │
└─────────────────────────────┴──────────────────────────┘
```

| 侧 | 职责 | 不职责 |
|---|---|---|
| **左** | 进度、md 投影、**OQ 选项一键答**、过门确认、Publish/Run | 不替代会话；不藏决策只靠右栏聊天 |
| **右** | 渲染**同一条**规划会话；输入框 = 「告诉 agent」与自由补充 | 不另开 Intent 会话；选项题不以聊天为唯一答法 |

**联动：**

- 左出现 OQ 卡时，右栏滚到对应提问气泡（高亮）；点选项 A/B/C = 写入 Decision，右栏出现「你选了 A」类回显。  
- 选项不够用：在**右栏输入框**打大致意思（等同「告诉 agent」），agent 改 md / 抛新 OQ，左投影刷新。  
- 右栏默认在 Intent/Business **展开**；Solution+ 可收成窄条或图标，一键展开。  
- Run 期右栏可切到**当前执行票会话**（仍一栏，不叠两个聊天）。

**窄屏 / 移动：有交互，且不跳转会话路由。**

单列仍是结构化主面（原话 / 对齐 / OQ 选项 / 过门）。规划会话**不** `navigate` 到独立 SessionPage，而是**本页内浮层**：

| 形态 | 何时 | 行为 |
|---|---|---|
| **底栏条** | 默认常驻 | `规划会话 · pe-sess…` + 未读/状态；点开上拉 |
| **半屏 sheet**（默认） | 点底栏 / 「告诉 agent」/ 想看对齐过程 | 盖住下半屏：会话流 + 输入框；上半仍可见进度与当前卡 |
| **近全屏 sheet** | 人上拉或点展开 | 仍是同一路由上的 sheet，返回 = 收起，不是浏览器返回离页 |
| **输入捷径** | 点「告诉 agent」 | 直接拉起 sheet 并聚焦输入，不必先翻历史 |

OQ **选项始终在主列**（与宽屏左栏同），不强制开会话也能点 A/B/C。  
只有选项不够用、或要看 agent 依据时，才开 sheet——**同页、同 `pe-sess`，无路由跳转**。

**禁止：** 窄屏「打开规划会话」跳到 `/sessions/...` 丢需求上下文；宽屏只有聊天没有结构化卡；左右/上下各绑不同 agent。

### 4.1 默认面（`pe_running`，收件箱 = 0）

分章：

| 当前章 | 主区主内容 | 底栏 |
|---|---|---|
| Intent | **转正卡**（原话 + Goal/不做/已决）+ 过门清单；机器还在写时清单灰显「起草中」 | 决策 0 · 可离开；或「确认 Intent」可点 |
| Business | **AC 转正卡** + Goal 覆盖线 + 过门清单 | 「确认 Business」 |
| Solution+ | 大字「正在写…」+ 折叠摘要（旧 §4.1） | 决策 0 · 可离开 |

人**不应**看到「加节点 / 填 prompt」表单。

### 4.1b Intent 转正面 / Business AC 面

详见 §2.1a / §4.0；线框：**I1** 单列、**I1w** 宽屏、**I1n** 窄屏本页 sheet、**I2** / **Biz**。

### 4.2 决策面（`pe_waiting_decision`）

- 进度条停在当前章（Intent 澄清时停在 Intent）  
- 主区一张卡：kind pill + 问题 + **选项优先**（少作文）+ 次要「稍后」  
- 答完 → 回到 **转正卡**（不是跳到下一章）；清单刷新后再等人点过门  
- Publish 预检项 → 进预览或回 Engineering

### 4.3 Publish 预览面（`pe_publish_preview`）——**新增，止血关键屏**

门禁空之后、物化之前，**强制经过此屏**（除非用户在设置打开「收件箱空自动 Publish」且预检全绿）。

展示：

| 块 | 内容 |
|---|---|
| Pack 约束 | 如 S1：`max_nodes≤5` · `max_parallel_implement=1` · 是否满足（红/绿） |
| 节点表 | title · role · depends_on · covers_ac · **prompt 全文可展开**（禁止只显示标题） |
| 合入 | `req/<id8>` · 「合入由 pieqi 执行，不进审批卡」 |
| 体检 | 工作区干净？需求正文已注入每票上下文？handoff 种子路径 |

CTA：

- 主：**确认发布并启动**（Publish + 物化 + 根 Start）  
- 次：只发布不 Start · 回 Engineering · Force（仅预检黄灯时出现，二次确认）

**预检硬红（不可 Force 静默过）：** 任一节点 `prompt` 与 `title` 相同或 prompt 长度 &lt; N（建议 80 字）；多实现节点且无 depends_on 链。

### 4.4 Run 面（`exec_running`）

- 进度条到 Run  
- 节点列表：状态 · 依赖 · 打开执行会话  
- 合入中：显示「pieqi 正在合入 req/…」而非审批卡  
- 次要：暂停后续自动 Start · 查看 Revision · 回看规划会话  
- 票失败：行内原因 +「重试 / 跳过依赖下游 / 回 PE 改计划」

### 4.5 规划会话（宽屏右栏 / 窄屏本页 sheet）

同一条 `pe-sess-*`；章折叠为块；**不是**每章一张票。  
- **宽屏：** 右栏常驻（§4.0）。  
- **窄屏：** 本页底栏 → 半屏/近全屏 sheet（§4.0）；**不跳 Session 路由**。  
升格热启动：Intent 种子摘要 + 转正卡预填；不够格仍问 OQ，禁止静默打钩。

## 5. 启动前体检（UI 文案）

Start 任一执行票前（含自动 Start）：

| 检查 | 失败时主区 |
|---|---|
| 主工作区相对 HEAD 有未提交改动 | 「worktree 看不到这些文件。先提交到主干/基线，或勾选强制。」 |
| 需求 body 与 AC 均为空 | 不应到达（创建门禁）；若历史数据 → 阻断并引导补材料 |
| handoff 文件不存在 | 系统静默写种子，UI 仅在摘要里显示路径（不打断） |

## 6. 与旧稿 / 入口的关系

- [pe-autopilot-ui.md](pe-autopilot-ui.md) §0–§2 **入口分立、升格、单规划会话** 仍成立，不重开。  
- 本文件 **只钉死「需求页上怎么 auto」**，并废掉手填面板作为主路径。  
- 施工时：需求页撕掉 `PlanEngineeringPanel` 主 CTA；手填仅保留在「高级 / 调试」折叠（默认隐藏）。

## 7. 屏流（线框 tab 映射）

| Tab | 屏 | 目的 |
|---|---|---|
| A–A3 | 入口 / 新建需求 / 会话 / 升格 | 沿用，不改心智 |
| **I1** | Intent · 原话 + 澄清中（单列） | 随口一句入场 |
| **I1w** | Intent · **宽屏双栏** | 左 OQ + 右规划会话+输入框 |
| **I1n** | Intent · **窄屏本页 sheet** | 主列 OQ + 底栏上拉会话（不跳转） |
| **I2** | Intent · 转正卡 + 过门 | **确认后才 Intent ✓** |
| **Biz** | Business · AC 卡 | agent 落笔；确认后才 ✓ |
| **Biz2** | Business · 决策卡 | Done= / 范围 OQ |
| **告诉 agent** | 改稿抽屉 | 人写大致意思 → 同会话改 Intent/AC |
| B | Solution 自动推进中 | §4.1 后半 |
| B2 | 规划会话章结构 | 章≠票 |
| C | 决策卡（OQ 选项） | §4.2 |
| C2 | Publish 预览 | §4.3 |
| C3 | 预检失败 / 脏工作区 | §3 / §5 |
| D | Run 节点推进 | §4.4 |
| E | 对照：现行垃圾 vs 本定案 | 定罪 |

## 8. 非目标（本期交互）

- 主 UI 按章绑不同 Agent  
- 人在主路径手填 DAG（调试通道除外）  
- 自动升格；合并仪表盘双入口  
- 把审批降噪（D1 配方）画成新页面——只在 Run 面体现「合入无卡」  
- 要求用户会写「标准需求文档」或手改 Goal/AC 长文——人答选项、丢修改意思、点确认；agent 写 md  
- Intent/Business 无规划会话、或两章各起互不相关会话  
- 章正文只存 DB/卡片、仓库无 `docs/plans/req-*` md

## 9. 验收（交互）

1. 任意演示路径：**看不到**「加节点 + 标题变 prompt」作为主 CTA。  
2. **只有标题「搞个记住我」** 进入后：主面能看到原话 → OQ → 转正稿 → 手点确认 Intent；在此之前进度条不得显示 Intent ✓。宽屏左 OQ、右同会话；窄屏 OQ 在主列，会话用本页 sheet，**不跳** Session 路由。  
3. 章真源是 `docs/plans/req-<id8>-{intent,business}.md`；UI 为投影。Intent md 可短；Business 正文长在 business.md。改动入口「告诉 agent」改文件，非主路径富文本编辑。  
4. 从合格 Intent 到 Run，人必经：Intent 确认 + Business 确认 +（0..n 决策，含 Business）+ Publish 预览（若未开自动）。  
5. Publish 预览能展开每张票完整 prompt；一词 prompt 显示为硬红。  
6. Run 面合入不出现审批卡文案。  
7. 决策收件箱为 0 且未到过门确认时，页上明确「可以离开」。
