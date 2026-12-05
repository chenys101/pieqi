# PE 自动推进 · 原型版本记录（v3 → v5.2）

> ⚠️ **已归档（2026-12-05）**：版本流水保留在此；**现行契约见 [`docs/ui-design/pe-interaction-contract.md`](../../ui-design/pe-interaction-contract.md)**。文中「真缺 7 条」已过时，以契约 §10 为准。

| 字段 | 值 |
|---|---|
| 状态 | **v5.2 已发布**；交互定案仍以 [pe-ui-interaction.md](pe-ui-interaction.md)（v3 九项拍板 D1–D9）为准，本文只记版本与后端账 |
| 日期 | 2026-11-27 |
| 原型 | `build/_pe_analysis/pe-ui-v3.html`（文件名停在 v3，内容已到 v5.2；每版留 `pe-ui-v{ver}-backup.html`） |
| 线上 | `pe-ui-v4.app.workbuddy.host`（带 sharecode，链接见会话/发布记录）。链接名与 URL 恒为 v4：平台按工作区映射已建应用，换目录/改名都不新建 |
| 验证 | `_check_v52.mjs`（结构 + 五视口 + 对比度）、截图 `shots-v52/` |

## 0. 一句话

交互面在 v3 就定了（一个容器四章 + 分叉 + 票会话）。v4 之后没再动流程，只做三件事：**待答区吸底**（v4）、**AC 落成可展开文档**（v5/v5.1）、**把后端改动的账算清**（v5.2）。

## 1. 版本表

| 版本 | 屏 | 主题 | 关键改动 | 实测 |
|---|---|---|---|---|
| v3 | 15 | 会话式取代表单式 | 删七屏表单，新增 `cv0`（Intent）/ `cv5`（票会话），`cv3` 改任务列表；九项拍板 D1–D9 | 断链 0 |
| v3.1 | 16 | 五屏并进容器 | `s1`/`chgx`/`s8`/`s10`/`s5` 并入会话与列表；补分叉点 `eng`（确认改动点 + 4 项自检）；阶段条砍成 `done/cur/rev`；统一「规划记录」叫法 | 6 视口 × 深浅 |
| v4 | 16 | 吸底 + 对比度 | 待答区做成 `.askdock`（滚动容器直接子级，307 → 210px）；选项不再预选；`--text4` 并入 `--text3`（2.57 → 4.8:1）；拆 `--accent-solid`（白字 3.49 → 5.2） | 四视口 0 越界 |
| v5 | 17 | 决策面 / 文档面 | 四章映射 SDD（Intent+Business=requirement、Solution=design、Engineering=task）；AC 搬进 `acdoc` 屏（38 条 / 4 组 / 可折叠 / 可筛）；一条 AC 只有「有歧义」或「有代价」才升级成决策 | 17 屏 0 断链 |
| v5.1 | 17 | 三个补丁 | 补 `.stt.def`（第三种 AC 态，v5 文案承诺「标黄」但样式只有两态）；一票多次执行仍一行（`①②` 角标）；交付拆四态（任务完成/验收通过/合并/发布） | 标签数字 17/17 自洽 |
| v5.2 | 18 | **后端现状** | 新增 `bes`：已有 5 条 / 真缺 7 条（带落点与「不做会怎样」）；规划会话定为特殊 Task + 四豁免；md 降级为渲染结果 | 五视口横向溢出 0；回归与 v5.1 一致 |

## 2. v5.2 干的事：把后端改动的账算清

起因是一句追问「后端改动也清晰了吗」。v5.1 的九项第三列只写「能不能做」，评审时会被当成「已经清楚了」——实际是**把已有能力标成了缺口**。

> 注意：原型里的 Bot、38 条 AC 都是**示例数据**，不是需求。这一节说的是 PE 机制本身。

### 2.1 已经在跑 —— 不用做

| 能力 | 代码事实 |
|---|---|
| 版本与 pin | `PlanRevision{Immutable}` + `ExecutionPin`；`PublishPlan` / `PinPlanRevision` / `PinnedRevision`（`plan_store.go:75 / 124 / 185`） |
| 一票一任务 | `MaterializePinnedPlan` 逐条 `NodeRevision` 建 `TaskPlanned`，带 `NodeID` / `DependsOn` / `CoversAC` / `Verify` / `Attempt`（`plan_materialize.go:92`） |
| 门禁骨架 | `PublishBlockers` / `CanPublish`；目前只判 assertion 的 open_question 与未确认 assumption |
| 需求分支 | `IntegrationBranch` 真拉分支，票以它为 base，合入目标也是它 |
| 审计 | `appendReqEvent` 记 publish / pin / change |

⇒ 「确认改动点后按票开跑、每票一条会话」在后端基本现成，缺的是**前面那条规划会话**和**后面几项自检**。

### 2.2 真缺的 7 条

| # | 缺什么 | 落点 | 不做会怎样 |
|---|---|---|---|
| 1 | 规划会话载体 | `AgentManager` 的键是 taskID（`manager.go:81`）；新增 `TaskKind=planning`，不动键 | 四章推进只能靠表单，「一条会话贯穿」是空话 |
| 2 | 冻结没有写保护 | `SavePlanDraft` 整份覆盖（`cp := *draft`），`Stage` 是自由串（`plan_store.go:44 / 51`） | 「已冻结」只是文案，任何一次保存都能改任何章 |
| 3 | 依赖成环不拦 | 物化只校验 `depends_on` 指向存在（`plan_materialize.go:55–64`），不判环 | 环照样物化成功，到执行期才死锁 |
| 4 | 改动点这一层是平的 | `NodeRevision` 无 group / parent（`model/plan.go:33`） | 分组列表没有数据依据，只能前端硬凑 |
| 5 | 轮次无处落 | `PlanDraft` 无 round 字段 | 阶段条上「第 1 轮」是编的，跨端更对不上 |
| 6 | 4 项自检只 1 项能算 | AC 覆盖 = `CoversAC` 并集 vs `Requirement.Acceptance`；每票有验法 = `Verify` 非空；预览可构建已有 | 过门条显示「全部通过」，其实只查了一项 |
| 7 | stage 枚举与四章冲突 | 代码 6 个常量含 `system` / `review`（`plan.go:14–21`），产品是四章 + Publish | 老数据 `stage="system"` 无处映射 |

### 2.3 决策 A：规划会话 ＝ 一条特殊 Task

放弃的另一种做法是**独立 Session**：它要把 `AgentManager` 那套以 taskID 为键的会话机制抽象一遍，审批归属和自重启接回（`PIEQI_TASK_ID`）都得另开通路——等于把项目最脏的两处（审批幂等、自重启交接）重新验一次，换来的只是语义干净。

选 A，代价是**四处豁免**，缺一不可：

1. **不进默认列表** —— 默认落地页是任务列表，混进去就是 7 条「任务」
2. **不占执行并发槽** —— 横跨四章几十轮的长活，会把票挤出去
3. **不算 `HasProgressedWork`** —— `plan_materialize.go:39` 用它决定要不要 force；算进去就是「重新物化永远要 force」，看起来像脏工作区
4. **启动恢复可续** —— 现在 running 孤儿一律打成 `failed`，规划会话应该能接着聊

不用 `Role` 顶替：它的注释写明是「选 agent / skills 的提示，非独立聚合」，不参与调度判据。让展示字段决定并发与列表，第二个人接手必踩。

### 2.4 顺带拍板两条

- **md 是渲染结果，不是源**：`PlanDraft.Assertions` / `Nodes` 才是源，`requirement.md` 由服务端导出。不许 agent 写 md 再解析回结构——那是自造一个脆弱解析器。
- **产物落 Requirement，不落 worktree**：规划改的是需求本身，票的 worktree 是执行期临时物。

## 3. 施工顺序（建议）

| 步 | 做什么 | 为什么排这儿 |
|---|---|---|
| 1 | ADR-0024「规划会话」 | 7 条要同时改 `model/plan.go`、`plan_store.go`、`plan_materialize.go`、`agent/manager.go`；AGENTS.md 第 1 条要求冲突决策写 ADR，否则会被静默推翻 |
| 2 | 最小闭环：一条真会话跑完 Intent → Business | 唯一不能靠读代码推断的环节（ACP 跨章续、结构写回、规划期审批卡）。这步不通，后面都白做 |
| 3 | 冻结写保护 + round 落库 | 小改动，依赖第 2 步的 stage 推进 |
| 4 | 分组 + 判环 + 两项自检算法 | 纯计算，可单测，不依赖 UI |
| 5 | stage 枚举读时映射 | 依 ADR-0023 第 6 条「不管旧数据迁移」：读时映射，不写迁移脚本 |

## 4. 仍未处理

- 阶段条 `Publish +自检` 中英混排且「+」读作「加」——v6 改「设计」/「自检」
- `eng` 屏 1280×720 需滚 80px（三栏外壳吃宽度，v4 起就记着）
- `tokens.css` 的实改走单独 PR，原型只示范值
- ChangeSet 交接、revision 影响面、L0–L3 决策分级 → 应写 ADR，不进线框

## 5. 文件与命令

```bash
# 原型（单文件，左栏导航由 JS 生成）
build/_pe_analysis/pe-ui-v3.html

# 检查：屏数 / 断链 / bes 五视口横向溢出 / 深浅对比度 / 回归计数
node build/_pe_analysis/_check_v52.mjs

# 发布：源文件先 cp 到发布目录再逐字节比对，然后走 sites deploy（static）
cp build/_pe_analysis/pe-ui-v3.html build/_pe_analysis/publish-v5/index.html
```

每版说明另存 `build/_pe_analysis/changes-v{ver}.md`（v3.1 / v4 / v5 / v5.1 / v5.2）。

## 6. 两条排版坑（改原型必看）

- **`text-transform:uppercase` 会改显示不改数据**：`.card-h` / `.spec .lb` 都带它，标题里写 `Task` 会渲成 `TASK`、`v5.1` 会渲成 `V5.1`。会被转换的位置只写中文，标识符放到正文。v3 曾把 `intent.md` 渲成 `INTENT.MD`。
- **追加 CSS 必须放在样式表最末尾**：`table.ac td` 与 `table.bsplit td` 同特异性，媒体查询不加特异性，靠先后分胜负。v5.2 的窄屏堆叠规则就是靠这点生效（表 460 → 328 = 容器宽，横向溢出从 132 归零）。
