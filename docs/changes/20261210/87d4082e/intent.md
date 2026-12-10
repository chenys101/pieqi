# Intent · R1 闸门口径一致：关单对称校验、testing 态、证据前置

> 章程 `ssdd-8` · 第 1 章（Intent）· 需求 id `87d4082e-b338-413b-9e2a-a4131ecf4414`
> 输入：需求说明「R1 闸门口径一致」——背景、三条诉求（P0-1/P0-3/P0-2）、设计要点、AC-R1.1～R1.4
> 落点：`docs/changes/20261210/87d4082e/intent.md`（需求分支 `feature/20261210/87d4082e` 的 worktree 检出）
> 本章只对齐诉求：不写 AC、不写 UserCase、不写技术方案、不拆票。

## 1. 背景与现状

**用户任务（一句话）**：让人看到的「这单能不能关」只有一套判据 —— 拆票时被拦的零 AC，关单时也要拦；票跑完不等于验过，验不过就关不掉。

**触发它的两次事故**：

| # | 现象 | 事实来源 |
|---|---|---|
| A | S（`b2c60d9e`）的 `requirement.md` 写了 22 条 AC，库里 0 条，直接标完成 | 需求说明 |
| B | N7 跑完，证据留在报告正文里没回填 acceptance；页面判红，流程却照走 | 需求说明 |

**现状（代码事实，本会话核对）**：

| 事实 | 代码位置 | 后果 |
|---|---|---|
| 拆票入口对「零 AC」fail-closed：非 deferred AC 集合为空时直接返回 `acceptanceRequiredErr` | `internal/core/split_validate.go:162-173`（调用点 `:141`） | 文档写了 AC、库里没导入 → 拆不了票 |
| 关单入口只问 `CanMarkDone`，而 `CanMarkDone` 在「库里 0 条 AC」时走容器分支：无开放 Issue 即绿 | `internal/core/requirement_outcome.go:82-84`、`:86` | 同一个「零 AC」，拆票拦、关单放 → 口径不对称 |
| `MarkDone` 只调 `DeriveRequirementOutcome` 判绿，不读文档、不比对 AC 条数 | `internal/core/requirement_issue.go:370-388` | 文档 22 条 / 库 0 条照样能 `done`（事故 A 的直因） |
| 证据闸只看「每条已导入 AC 有没有证据」；库里没有 AC 就没有行可判 | `requirement_outcome.go:47-87`、`acHasEvidence` `:95-98` | 证据分母随导入结果缩水，0/0 也是绿（事故 B 的直因） |
| N7 结论回填在任务完成钩子里，失败/无报告时静默返回条数 0 | `requirement_acceptance_result.go:298`、`task_runner.go:403-405` | 「没回填」与「回填了但没证据」在关单侧无法区分 |
| 需求状态只有 `draft / active / done / cancelled` | `internal/model/requirement.go:8-13`；前端 `web/src/types/requirement.ts:3` | 「票跑完」「验过」「能关单」三层压成一态 |
| 终态判定散落在 `done || cancelled` | `requirement_metrics.go:24`、`internal/api/plan.go:195`、`requirement_issue.go:37` | 新增状态必须逐处审，否则新态被当成「未结束」或「已结束」 |
| 上游规范**已经**写了 testing 概念与零 AC 纪律：零 AC 仅作挂靠容器、不得宣称 testing 闭环完成 | `docs/CONTEXT.md:144`；`docs/adr/0021-collaboration-plane-dual-path.md:87`、`:311`（已决问题 2） | 概念有、状态没有：文档承诺了一件代码从未实现的事 |
| 证据非空率被立为上线指标（基线 0% → 目标 100%） | `docs/notes/workflow-execution-efficiency.md:441` | 事故 B 不是偶发，是被记录在案、尚未兑现的欠账 |

**问题归并**：三条诉求是同一个根因的三个面 —— **判据只在各自入口现算，没有一份「这单到底是什么状态」的共同事实**。拆票闸门读文档、关单读库、证据读报告，三处各算一套，于是 22 条 AC 在三个地方是三个数。

## 2. 诉求对照表

| # | 业务原话 | 标准表述 | 本项目适配性 |
|---|---|---|---|
| I-1（P0-1） | 「零 AC 在拆票闸门被拒，却在关单链路被当成容器需求放行」 | `MarkDone` 入口增加对称校验：以 `requirement.md` 解析出的 AC 条数 `docACCount` 为准，`docACCount>0` 且库内 `Acceptance` 为空时拒绝关单，错误码 `acceptance_not_imported`；派生层 `DeriveRequirementOutcome` 保持纯函数，不塞文档 I/O | 可做（改动面小，但需定「文档不存在」与「存在但读失败」两档口径，见 §8 U-5/U-6） |
| I-2（P0-3） | 「N7 完成后证据留在报告、没回填 acceptance，页面判红但流程照走」 | 关单前加证据比例闸：非 deferred AC 中有证据（`EvidenceKind=real` 或人验 pass）的比例低于阈值时拒绝关单，错误文案含「证据比例不足」及分子分母 | 可做（阈值口径需定，见 §8 U-1；闸门挂在哪一层见 §8 U-3） |
| I-3（P0-2） | 「状态只有四态，跑完/验过/能关单没有分层」 | 需求状态机增 `testing`：`active → testing → done`，仅由「该需求下全部票进入终态」触发；`testing` 不参与关单放行判断，放行仍只看 `CanMarkDone` | 可做，但**与 ADR-0021 §2.4 的「零 AC 不得宣称 testing」存在交界**，口径须在第 2 章定死（§8 U-2） |
| I-4（AC-R1.4） | 「不破坏零 AC 容器需求的关单路径」 | 文档确实 0 条 AC 的容器需求，关单行为保持现状（无开放 Issue 即可 done）；对称校验只对「文档有 AC」的需求生效 | 可做（这是 I-1 的边界条件，不是独立功能） |

> 「业务与产品指着同一句都认」的检验：I-1 说「拆票拦的关单也得拦」，I-2 说「没证据不算验过」，I-3 说「跑完先挂 testing 再等人关」。三句合起来是一句：**关单是唯一出口，出口的判据必须同时看文档、看证据、看票。**

## 3. 业界对照

| 惯例 | 通行做法 | 我们现在的差异 | 有意还是没意识到 |
|---|---|---|---|
| 完成定义（DoD）单一出口 | 交付物的「关闭」只有一个动作，判据由一份 Definition of Done 决定；入口校验与出口校验共用同一份判据 | 拆票闸门读 `requirement.md`、关单读库、证据读报告，三套现算 | **没意识到**：两处各自演化，谁也没错，合起来就是漏 |
| 验收态与执行态分离 | 工单系统普遍有 `in progress → in review / verifying → closed`；「活干完了」与「验收通过」是两个状态 | 只有 `active / done`，票全绿即「能关单」 | **有意省略**（早期为了少一个状态），但 ADR-0021 已承诺 testing 概念，等于欠账未还 |
| 证据分母固定 | 验收统计以「计划验收项」为分母，不是以「已采集到的条目」为分母（否则漏采越多、绿得越彻底） | 分母 = `len(req.Acceptance)`，导入失败即分母归零 | **没意识到**：`0/0` 被当成 100% |
| 闸门 fail-closed / fail-open 分档 | 判据来源缺失时明确选一侧并留痕；校验器自身故障不与「内容不合格」混为一谈 | 拆票侧已有明确分档（`ac_gate.go:30-41` 的 fail-open 约定），关单侧没有任何分档 | **没意识到**：关单侧缺少同类纪律，需要本章给口径（§8 U-5） |

## 4. 适配性结论

### 4.1 诉求对象判定

- **主诉求对象是代码行为**：四条诉求分别落在 `internal/core/requirement_issue.go`（关单入口）、`internal/core/requirement_outcome.go`（派生）、`internal/core/requirement_acceptance_result.go`（回填）、`internal/model/requirement.go` + 前端类型（状态枚举）。不是「评审一份既有方案能否开工」。
- 需求说明里的「设计要点」是**输入假设**，不是待评审文档；本章按「待验证的方向」接收，具体形态由第 3 章定。
- 仓库里**确实存在**与本需求相交的上游规范（ADR-0021、CONTEXT、workflow-execution-efficiency）。它们不是被评审对象，而是**约束**：本需求是去兑现它们，不是去改它们。因此第 2 章不需要「逐条评审既有文档」的结论表。
- 但两处**规范与需求字面冲突**必须在第 2 章定死，不能留给执行期：
  1. **testing 与零 AC 的交界**：ADR-0021 §2.4 / 已决问题 2 说零 AC 容器「不得宣称 testing 闭环完成」，而 P0-2 说「全部票终态 → testing」。若容器需求也进 testing，就等于违反 ADR。默认口径见 §8 U-2。
  2. **「全部票终态」是否含 meta 票**：需求下存在拆分建议票、AC 起草票、fix/reverify 票（`filterOutMetaTasks` 已有分类）。若把 meta 票算进「全部票」，容器需求可能永远等不到 testing。默认口径见 §8 U-4。

**结论：可做。** 三条诉求方向一致（都是收紧/澄清同一套判据），互不冲突，且都能在现有分层内落地，不引入新存储、不改拆票闸门判据。

### 4.2 逐条适配性

| 诉求 | 结论 | 条件 / 说明 |
|---|---|---|
| I-1 对称校验 | 可做 | 条件：文档 I/O 只在 `MarkDone` 内做（`RequirementStore` 已持有 `ReadPlanDoc`，见 `requirement_docs.go:152`）；`DeriveRequirementOutcome` 签名不动，避免所有单测要落盘 |
| I-2 证据比例闸 | 有条件做 | 条件：阈值与分母口径先定（§8 U-1/U-3）；「有证据」沿用 `acHasEvidence`（real / human），不新造判据，否则又长出一套真相 |
| I-3 testing 态 | 有条件做 | 条件：① 触发条件与 ADR-0021 的零 AC 纪律对齐（§8 U-2）；② 新增状态后逐处审 `done || cancelled` 的终态判断（`requirement_metrics.go:24`、`api/plan.go:195`、`requirement_issue.go:37`、前端 `statusLabel`）；③ 前端类型与标签最小适配，否则 testing 在页面上显示成原始英文串 |
| I-4 容器需求不回归 | 可做 | 条件：对称校验的触发条件必须是 `docACCount>0`，不能用「`len(Acceptance)==0` 就拒」——后者会把合法容器一并打死 |

### 4.3 必须在第 3 章定形态的三处

1. **testing 是 `status` 枚举值还是派生字段**：需求原文写的是 `active → testing → done`，即枚举值；但新增枚举会牵动终态判断、指标时长、API 守卫、前端类型共四处。第 3 章必须给出「新增值 + 逐处修改清单」，不能只说「加个状态」。放弃派生字段的理由也要写（前端 `statusLabel` 只认 `status`，派生字段会变成第二个真相）。
2. **证据比例闸挂在哪一层**：候选是 `MarkDone`（需求关单）与 test 票 `completeTask`（单票完成）。前者分母是全量 AC、后者只覆盖部分 AC；挂在单票上会互相误杀。第 3 章定，并说明为什么不是另一层。
3. **`docACCount` 的解析器**：必须复用 `ParseRequirementACs`（`requirement_ac_import.go:65`），与「导入验收项」同一契约；再写一套正则会立刻出现「导入 22 条、校验数出 21 条」的分叉。

## 5. 仓库就绪度

**体检结果：通过，无阻塞。**

| 项 | 实测 | 结论 |
|---|---|---|
| 当前分支 | `feature/20261210/87d4082e`（worktree 检出） | 正确，文档随分支走 |
| 工作区 | `git status --porcelain` 为空 | 干净，可直接落盘 |
| 提交基线 | 有历史（`bbd0879` 起） | 不是「代码没进过 git」 |
| 远端 | 有 `origin`（github.com/chenys101/pieqi） | 可合入、可 review |
| `.worktrees/` 忽略 | `.gitignore:144` 已含 `.worktrees/` | 不会污染 `git status`、不挡合并前脏检查 |
| 构建前提 | 本机 Go / Node 工具链按 AGENTS.md 已就绪（前端 `npm run build` → `go build`） | 交付章按此顺序执行，不另行验证 |

- 前置约定：本轮**只写文档**，不改代码、不为票建 worktree、不跑构建；运行期数据在 `~/.pieqi/`，不入仓。
- 交付末期只做一次合入动作：merge 回 `feature/20261210/87d4082e`（本 worktree 已基于该分支），不直接推 `main`。
- 无阻塞项，**不需要「先补什么才能开工」**。

## 6. 术语表

> 本轮新增/收紧的概念；第 3 章定形态后由实现票同步补 `docs/CONTEXT.md`（避免术语两处打架）。

| 术语 | 含义（一句话） |
|---|---|
| 文档 AC 数（`docACCount`） | 用 `ParseRequirementACs` 从 `requirement.md` 解析出的 AC 条数（含 deferred），代表「这单计划验收多少条」 |
| 已导入 AC（`len(req.Acceptance)`） | 库里 `Requirement.Acceptance` 的条数，代表「系统认识多少条」；它是验收分母的唯一来源 |
| 对称校验 | 拆票闸门与关单闸门对「零 AC」给出同一结论：计划有 AC 而库里没有，两侧都拒绝 |
| `acceptance_not_imported` | 关单拒绝原因码：文档有 AC、库里 0 条，须先「导入验收项」 |
| testing 态 | 需求状态机新增值：所有执行票进入终态、等待人验收/关单的挂起态；**不参与**关单放行判断 |
| 证据比例 | 非 deferred AC 中「有证据」的条数 / 非 deferred AC 总条数；「有证据」沿用 `acHasEvidence`（real 或人验 pass） |
| 终态票 | `completed / failed / cancelled` 之一；「全部票终态」不含 `planned / pending / running / waiting_input` |
| 容器需求 | `docACCount == 0` 的挂靠型需求；无开放 Issue 即可 `done`，但不得进入 testing（ADR-0021） |
| deferred AC | 不进本次验收分母的 AC；不参与证据比例，也不参与拆票覆盖要求 |

## 7. 范围

**做**

- I-1：`MarkDone` 入口的文档 AC 数对称校验 + `acceptance_not_imported` 原因码。
- I-2：关单前的证据比例闸（分子分母与不足时的提示可解释）。
- I-3：`testing` 状态加入需求状态机，由「全部执行票终态」自动进入；逐处审终态判断并调整。
- I-4：容器需求（文档 0 条 AC）关单路径保持现状。
- 最小配套：前端需求状态类型与标签容纳 `testing`；`DeriveRequirementOutcome` 的注释中「不得宣称 testing」与实现对齐。

**明确不做**

- 不改 `DeriveRequirementOutcome` 的签名与纯度（不引入文档 I/O、不做派生层查询）。
- 不加新表 / 新持久化字段来存「验收阶段」——状态复用 `Requirement.Status`。
- 不改拆票闸门（`checkACCoverage` / AC 验法块闸门）的判据，本轮只让关单侧向它看齐。
- 不做「按人验项豁免」的阈值配置化；本期阈值固定（口径见 §8 U-1）。
- 不做 testing 态的完整页面（阶段时间线、验收进度卡）；只做不显示成原始串的最小适配。
- 不做 testing → active 的自动回退之外的重开流程改造（回退口径见 §8 U-7）。
- 不重评 ADR-0021 的零 AC 纪律；冲突按「testing 仅对 docACCount>0 生效」收敛，不写新 ADR。

## 8. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| U-1 | 证据比例阈值取多少 | **100%**：所有非 deferred AC 都要有证据（real 或人验 pass） | 若人验项大量存在导致长期卡单，改为「人验项可 pending」或按比例放行；第 2 章定 |
| U-2 | 容器需求（docACCount=0）全部票终态后是否进 testing | **不进**：直接保持 active，可 `MarkDone`（遵 ADR-0021 §2.4） | 若产品希望容器也走 testing 展示，需先改 ADR-0021，不在本需求内 |
| U-3 | 证据比例闸挂在关单（`MarkDone`）还是单张 test 票完成 | **`MarkDone`**：分母是全量 AC，单票只覆盖部分，挂单票会互相误杀 | 若未来要「单票证据不足即打回」，另立需求，不并进本闸 |
| U-4 | 「全部票终态」是否含 meta 票（拆分建议 / AC 起草 / fix / reverify） | **不含** meta 票；fix/reverify 属于执行票，**计入** | 若发现 fix 循环让需求长期停在 active，改为「含 fix 且其所属 Issue 已 resolve」 |
| U-5 | `requirement.md` **不存在**（老需求本来就没有文档）时怎么判 | **按 `docACCount=0` 放行**：这是合法历史状态，不拦关单，不报 `acceptance_not_imported` | 若确定要「没文档就不许关单」，需先给出批量补文档的迁移方案，否则存量需求全部卡死 |
| U-6 | `requirement.md` **存在但读取失败**（IO 错误 / 权限 / 解析异常）时怎么判 | **fail-closed**：拒绝关单并报错，错误信息带文档路径与底层原因；绝不静默按 0 放行——否则刚堵的洞换个入口又开了 | 若读取层能可靠区分「不存在」与「读失败」（如 `os.IsNotExist`），实现按该判据分档；不能区分时一律按本行处理 |
| U-7 | testing 状态下新开 Issue / 新票入图，是否回退 active | **回退 active**：有活干就不是「等待验收」 | 若希望 testing 只增不减，则不回退，但页面会出现「testing 且有 running 票」 |
| U-8 | `acceptance_not_imported` 是错误码字段还是错误文案 | **文案前缀固定包含该串**（现有 API 只回 `{"error": ...}`，不加结构化 code 字段） | 若前端要按码分支处理，则扩 `error_code`，涉及 API 契约 |
| U-9 | 证据比例不足的错误文案是否列出缺失 AC id | **列出**，最多前 10 条 + 「等 N 条」，便于直接定位 | 若确定会很长（>50 条）改为只给数量，附报告链接 |
| U-10 | testing 是否写需求事件 | **写** `ReqEventStatus`（`testing: all tickets terminal`），便于复盘时长 | 若事件流噪音过大，改为只写首次进入 |

> 以上均为「默认值 + 标注待确认」，不写成定论；第 2 章据此起草 UC/AC，若用户拍板不同口径再回改本章对应行。
