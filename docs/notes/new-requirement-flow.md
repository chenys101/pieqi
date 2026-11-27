# 新建需求：交互收敛说明

> 2026-11-27 · 涉及 `web/src/pages/NewRequirementPage.vue`、`web/src/features/requirement/SplitBlockedPanel.vue`

## 问题（合并看是三条）

1. **概念前置**：新建页把「执行路径 S1/S2」「流程包 @版本」「入口分立」放在填标题的主路径上。
   这三样都有默认值，答不出也照样能建 —— 让它们占主版面，等于逼用户先做技术选型再填标题。
2. **二次填表**：分支只能到详情页那块橙色闸门里填；而闸门同时把刚填过的说明、AC 又铺一遍，
   用户会怀疑「刚才白填了」。
3. **承诺过大**：主按钮叫「创建需求并启动 PE」，实际只创建 + 跳转，PE 要手动点拆分。

## 改法

### 新建页：三组输入 + 一个折叠

| 旧（7 个视觉块，平铺） | 新 |
|---|---|
| 顶部两行长说明 | 一行轻提示（保留「新建任务」出口） |
| 标题 | ① 标题（15px 主输入） |
| 项目路径（空输入框，暗示要背绝对路径） | ② 项目（默认只读一行 mono + 「更换」才变输入） |
| 说明 + 验收标准（两个孤立字段） | ③ 需求内容卡：说明 + 验收（带 `N 条` 计数、写法提示） |
| 执行路径两张卡片（各带一段解释） | ~~收进「高级」~~ → **不再问**，按材料自动判 + 一行说明（见下节 C1） |
| 流程包一行 + 「更换」展开列表 + 管理链接 | ~~收进「高级」~~ → **不再问**，用设置页默认包 |
| （详情页才有）需求分支 | 收进「高级」，填了就 PATCH 一次 |
| — | ④ 实现方式三选一（C1，主路径上唯一新增的问题） |

高级折叠**默认收起**，summary 上给当前生效值：`自动：S1 轻量 · 分支留空自动生成`，
「分支未设」用 warning 色 —— 不展开也知道还差什么。

展开时自动滚进视口（`scrollIntoView({block:'end'})`）：它常贴在屏幕底部，不滚等于点了没反应。

主按钮改「创建需求」；建完跳详情页，footer 提示下一步「再点『让 Agent 拆分』」。

### 入口闸：只显示缺项

- 标题从「先登记合入分支」改成 `还差 N 项就能开拆`（N 按缺项算）。
- 已填的说明 / AC 折成一行只读摘要：`说明 3 行 · 已填 [改]`、`验收 AC 4 条 · 已填 [改]`。
- 只把缺的字段展开；AC 空时补一句「不写也能拆，但 Agent 多半会反过来问你」。
- 折叠用 `v-show` 而非 `v-if`：DOM 常驻，「改」之后输入框状态不丢，也不破坏既有单测取值。

## 验证

| 项 | 结果 |
|---|---|
| 1366×768 新建页 | 横向溢出 0；高级默认收起；折叠底部 670px（一屏内） |
| 填 2 条 AC | 计数变「2 条」，主按钮从禁用转可用 |
| 展开高级 | 三组字段齐全、`aria-pressed` 正确、无溢出、整块滚入视口（top 465 / bottom 713 < 768） |
| 390×844 | 横向溢出 0；返回箭头在；表单高 689px 可滚 |
| 入口闸（有说明 / 无 AC / 无分支） | 标题「还差 1 项」；分支展开、说明折叠成摘要、AC 展开 |
| 单测 | `newRequirementPageUx.spec` 3 条 + `SplitBlockedPanel.spec` 1 条全绿 |
| 类型 | `vue-tsc -b --force` 通过 |
| console | 无错误 |

全量 `vitest run` 有 2 条失败，均与本次改动无关：`__probe.spec.ts` 的 localStorage 用例（环境性）、
`stores/task.spec.ts` 的 createTask 参数断言（该文件未改动）。

## 还没做

- **创建后自动拆分**：现在建完跳详情页，还差一次点击。可加「创建后立即让 Agent 拆分」勾选（默认关，因为会消耗一次 agent 会话）。
- **分支候选自动填**：前端拿不到「仓库当前 HEAD」，只有 409 响应里带 `candidate_branch`。要么后端在 `GET /requirements/:id` 里给候选，要么新建页不预填（现状）。
- **AC 行级编辑**：现在仍是一行一条的 textarea。行级增删 + 行内序号要另立一轮（牵动 `AcceptanceItem.id` 的稳定生成）。

---

# 第二次收敛：把三个问题拆到三个时间点

> 2026-11-27（同日）· 涉及 `NewRequirementPage.vue`、`ChapterSolution.vue`、`model.Requirement`、
> `api/requirements.go`、`core/requirement_suggest.go`

上一版把「路径 / 流程包 / 分支」一起塞进「高级」——解决了「不挡路」，但没解决「该不该问」。
真正的问题不是放哪，而是**这些问题各自属于哪个时间点**：

| 问题 | 用户此刻答得出吗 | 结论 |
|---|---|---|
| 叫什么、在哪做、怎样算完成 | 答得出（事实） | 主路径 |
| 实现方式你有没有想法 | 答得出（自我状态，且答错代价低） | 主路径，三选一 |
| 走 S1 还是 S2、用哪个流程包 | 答不出（要先知道「多大、几个人」） | 不问，自动判 |
| 要不要两个方案对比 | 此刻只是猜，调研后才有资格拍 | 只映射成一种「态度」，具体对比在 Solution 章 |

## C1 建需求入口

删掉：路径 A/B 胶囊、「建议」徽标。
**流程包下拉不删** —— 见下面的「修正」一节，它是行为开关，必须能改。
新增一个问题，三档（默认第三档）：

| 选项 | `solution_preference` | 后果 |
|---|---|---|
| 有，我说一下 | `user_idea` | 展开描述框（必填），Solution 章不出方案卡，按这段拆票 |
| 没有，你调研后给我对比 | `force_compare` | Solution 章强制两条路 + 各自代价 |
| 没想过，按你的判断来（默认） | `auto` | 交回 D6 的三态判断 |

- **选 A 不写描述 → 拦住**（前端禁用 + 后端 `solution_idea_required` 400）。
  理由：它既不能让 agent 沿用思路，又告诉它别给方案 —— 这不是「更省事」，是没法执行的状态。
- **路径与流程包照旧落库**，只是不再让人改：`recomputeHeuristic()` 按 AC 条数与「多仓 / 多模块」
  字样判 S1/S2。这是「按规模自动判」在没有规模估算引擎时的诚实实现 —— 判据是能数出来的东西。
- 高级折叠只剩分支；折叠里加一行说明，把「自动定了什么、去哪改」写清楚，不让人以为漏了字段。

> ⚠️ 上面 C1 这两条是初版，**当天就被推翻了**（用户一句「怎么把流程选择去除了？默认轻量？」点破）。
> 保留原文是为了记住这个坑怎么踩的，结论见下面的「修正：自动判必须判在包上」。

## C2 Solution 章三态

| 态 | 触发 | 界面 |
|---|---|---|
| 3 · 按你的描述 | `user_idea` | 引用用户原话 + 「不再给方案对比」；卡语气转 ok |
| 2 · 要求对比 | `force_compare` | 有取舍数据就摆两条；没有就明说「这一轮还没到」，不伪造对比 |
| 1 · 一条路 | `auto` 且无分叉 | 补一句 **「为什么没得选」**（原来缺这句，用户会以为漏了） |

D6（不许编假路线）、D7（超 5 轮才给 2 个方案）不变；C1 只是给用户一个能覆盖的入口。

## C3 数据

`Requirement.solution_preference`（`auto` / `user_idea` / `force_compare`）+ `Requirement.solution_idea`。
**路径和方案数不落库** —— 它们是 Solution 章的产物，写进 `design.md`。

后端行为：

- 不传 = `auto`（旧客户端不受影响）
- 非 `user_idea` 时丢弃 `solution_idea`（避免出现「auto 但挂了段描述」的自相矛盾数据）
- 非法值 400 `invalid_solution_preference`（不静默改成合法值）

## 拆分 prompt 也要吃到这个字段

`buildSplitSuggestPrompt` 按 preference 追加一段：`user_idea` 把用户原话原样写进去并要求
「不要另起方案」；`force_compare` 要求先给两条路及代价；`auto` 一个字不加。
不这么做，用户在入口选的那一档会在拆票这里被静默丢掉 —— 比没有这个功能更糟。

## 验证

- Go：`TestAPI_CreateRequirement_SolutionPreference`（5 个子用例）、
  `TestBuildSplitSuggestPrompt_SolutionPreference`（3 个）
- 前端：`newRequirementPageUx.spec`（三档齐、默认 auto、A 缺描述拦住、填了能建）、
  `ChapterSolution.spec`（三态 + 历史需求无字段按 auto 兜底）
- 全量 vitest 仅 2 条既有环境性失败（`__probe` localStorage、`stores/task.spec` createTask 参数）

## 还没做

- 老需求页不能改 `solution_preference`（PATCH 未开这一项）
- `force_compare` 下「两条路」仍靠 assertion 的 decision 承载，没有结构化的 A/B + 代价字段

---

# 修正：自动判必须判在包上（同日，被用户一句问出来的）

> 现象：删掉流程包选择后，用户立刻问「怎么把流程选择去除了？默认轻量？」
> 一查，**他猜对了**：包里默认 `s1-plan-serial`，任何规模的需求都跑串行。

## 为什么"按规模自动判"当时是假的

`recomputeHeuristic()` 写的是 `Requirement.Path`（s1/s2），但这个字段**后端没有消费点**：

```
$ grep -rn '\.Path' internal/core internal/api | grep -E 'req\.Path|r\.Path'
requirement_store.go:63  if r.Path == "" { r.Path = PathS1 }        // 空值兜底
requirement_store.go:66  if r.Path != PathS0 { ...钉包... }          // 只用来跳过 S0
```

真正决定角色数、是否并行、门禁多严的是 `WorkflowID` → `PackFor()`。于是：

| 材料 | 界面显示 | 实际落库 | 后果 |
|---|---|---|---|
| AC ≥5 | 自动：S2 协作平面 | `path=s2` + `workflow_id=s1-plan-serial` | 界面在说谎，跑的还是串行 |

一句话：**路径是个标签，包才是开关**。判在标签上等于没判。

## 现在的规则

- `workflowId` 是唯一真相，`path` 由**包 id 前缀**反推（`core.PathForPack` / 前端 `path` computed）：
  `s2*` → S2、`s0*` → S0、其余 → S1。两处同规则，不再各判一份。
- 启发式改为**选包**：AC ≥5 条或正文/标题出现「多仓 / 前后端 / 微服务」→ 升到 S2 系包；
  否则回到设置里的默认包。判据只用能数出来、可核对的东西。
- S0 包不出现在下拉里 —— S0 是「短路径 Task」，入口在 `/tasks/new`，不该从需求里开出。
- **包下拉留在「高级」**（默认收起、summary 显示当前包）。判错要能就地改，
  不能只能去设置页改全局默认 —— 那等于让一条需求的判断污染之后所有需求。
- 手动改过包后停掉自动跟随（`packTouched`），说明文案同时改成「已手动指定」。

## 后端也要收紧，不然从别的入口又坏了

- `requirement_store.Create`：钉包之后 `r.Path = PathForPack(r.WorkflowID)`。
  调用方传的 path 只在能对上包时才有意义，对不上以包为准。
- `PATCH /api/requirements/:id` 只传 `workflow_id` 时，`path` 跟着包走（原来保持旧值）。
  否则详情页改一次包，又会造出同款矛盾记录。

## 验证

- `TestPathForPack`（7 种 id，含大小写/空格/自定义名）、
  `TestAPI_PatchWorkflowSyncsPath`（建 → 只 PATCH 包 → path 变 s2）
- 前端 `newRequirementPageUx.spec`：默认包正确、AC≥5 换包、手改后不被覆盖、提交时 path 与包一致
- 真机 1366×768：下拉 556×32、展开后完整在视口内、默认 `s1-plan-serial`、
  5 条 AC 后切 `s2-dag`、手改回再给多仓标题不动；390×844 下拉撑满 346、横向溢出 0、console 无错
