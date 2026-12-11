# Intent · R4 拆票闸门：每条 AC 必须有 test 票负责验收

> 章程 `ssdd-8` · 第 1 章（Intent）· 需求 id `0802cf94-60c8-4187-97f3-5aee2a4b7cfe`
> 输入：需求说明「R4 拆票闸门：每条 AC 必须有 test 票负责验收」
> 落点：`docs/changes/20261211/0802cf94/intent.md`（需求分支 `feature/20261211/0802cf94` 的 worktree 检出）
> 本章只对齐诉求：不写 AC、不写 UserCase、不写技术方案、不拆票。

## 1. 背景与现状

**用户任务（一句话）**：拆票时必须保证每条 AC 都有**一张 test 票**认领验收，而不是「某张票提到过这条 AC」就算覆盖——否则需求能拆出去、却永远凑不齐验收行。

**事故事实（R3，`baf501b9`）**：15 条 AC，拆票闸门判「全覆盖、漏 0」。原因是 `checkACCoverage` 取的是**所有票** `covers_ac` 的并集，实现票引用也算数。物化后三个 test 节点的并集只有 7 条：

| 节点 | test 节点覆盖的 AC |
|---|---|
| N5 | AC-4.2, AC-4.3 |
| N6 | AC-1.1, AC-2.1, AC-2.2, AC-3.2, AC-4.2 |
| N7 | AC-4.4 |

其余 8 条（AC-1.2/1.3/1.4/1.5/3.1/3.3/4.1/4.5）没有任何 test 票负责，验收报告里没有这些行，ingest 填不进去。需求停在 7 green / 8 pending，最后靠事后补一份 `report-gap8.md` 才补齐证据。

**现状（代码事实，本会话核对）**：

| 事实 | 代码位置 | 后果 |
|---|---|---|
| 覆盖判据是「并集」：existing Task 与提案节点的 `covers_ac` 合在一起比，**不看角色** | `internal/core/split_validate.go:162-204` | 实现票引用即算覆盖，无人验的 AC 也能过闸 |
| 提案节点上有角色字段 `Role`（`backend/frontend/test/design/review/fix`） | `internal/model/requirement.go:309-322`（`Role` 在 313 行） | 判据所需信息已在手，不需要新数据 |
| 已建任务上也有 `Role` | `internal/model/task.go:426` | expand 路径可同时看「已有任务」的角色 |
| 已有 test 节点校验只管**依赖**：有实现票时，test 节点必须 depends_on 至少一个其它节点 | `internal/core/requirement_delivery.go:129-150` | 与「test 票必须负责 AC」是两件事，前者不能推出后者 |
| 零 AC / 全 deferred 走 `acceptanceRequiredErr`，并另有 `zeroAcceptanceBlock` 生成可读的 blocked 结果 | `internal/core/split_validate.go:170-173`、`internal/core/requirement_suggest.go` | 零 AC 已有明确出路，本轮不该碰 |
| 两条校验入口：首次拆票 `ValidateSplitProposal`、渐进 expand `ValidateExpandProposal`（后者把已有 Task 一并算覆盖） | `internal/core/split_validate.go:81-89`、`internal/core/requirement_confirm.go:42/346/350/490` | 新判据若只挂一处，另一条路仍是浅洞 |
| 现有单测夹具多数只有 design/frontend 节点 | `internal/core/split_validate_test.go:11-24`（`TestValidateSplitProposal_OK`） | 新判据会让这类夹具转红，属预期内的夹具更新，不是回归 |
| 闸门顺序：结构校验（`ValidateSplitProposal`）→ 文档闸门（`enforceACGate`，可 `skip_ac_gate` 绕过） | `internal/core/requirement_confirm.go:26-42`、`internal/core/ac_gate.go:116-136` | 本判据属**结构校验**，与「验法块闸门」不是同一层，绕过开关不该顺手带走它 |

**问题归并**：R3 的根因不是「有人漏写 covers_ac」，而是**闸门把「提到」当成「负责」**。AC 在交付语义上有两个不同角色：实现票用 `covers_ac` 声明改动范围；test 票用 `covers_ac` 认领验收责任。两者共用一个字段、一个并集判据，于是后者缺失完全不可见。R1（`87d4082e`）修的是「文档有 AC、库里 0 条」在关单侧被放行；本条修的是「AC 有引用、但无人验」。两者是同一闸门的两处浅洞。

## 2. 诉求对照表

| # | 业务原话 | 标准表述 | 本项目适配性 |
|---|---|---|---|
| I-1 | 「`checkACCoverage` 现有判据（每条 AC 至少被一张票引用）保留」 | 既有「每条非 deferred AC 至少被一张票的 `covers_ac` 引用」判据不变；拒绝时的错误语义与现有 `uncovered acceptance: …` 保持同族 | 可做。就是现状 `checkACCoverage` 的前半段，不删不改判据 |
| I-2 | 「每条 AC 必须被至少一张 role=test 的票的 covers_ac 引用，否则拒绝拆票，错误点名缺失的 AC」 | 在 I-1 之上追加：对每条非 deferred AC，若**没有任何 `role=test` 的票**（提案节点或已有任务）在 `covers_ac` 中引用它，则本次拆票 fail-closed 拒绝，错误文本列出全部这类 AC 的 id | 可做。`Role` 已在提案与任务上；缺口只是判据与错误类型 |
| I-3 | 「实现票引用 AC 仍允许，但不计入验收覆盖」 | 非 test 角色的票引用 AC 合法、不报错，但**不计入** I-2 的覆盖集合；同一张票也不能因为「它是唯一引用者」而使 AC 被视为有人验收 | 可做。等于把「引用集合」与「验收覆盖集合」拆成两个集合，判据分开 |
| I-4 | 「只在拆票时校验，不回溯」 | 判据只在拆票/expand 的校验入口生效；不对已确认、已在执行、已完成的需求做追溯检查，也不在关单、启动、面板等路径新增该判据 | 可做。校验入口收敛在 `split_validate.go` 两函数内 |
| I-5 | 「零 AC 容器需求仍走既有放行路径」 | `need` 为空（零 AC 或全 deferred）时，结论与现状完全一致（拆票侧仍 `acceptanceRequiredErr`；建议侧仍 `zeroAcceptanceBlock`）；新判据不在该分支产生任何新结论 | 可做。新判据只在 `len(need) > 0` 之后生效 |

> **已定口径（需求方在说明里写明，后续章节按定论处理）**：
> 1. **不采用「AC 只能由 test 票引用」**。实现票需要 `covers_ac` 表达改动范围，一刀切会逼人删掉这条信息。两个判据并存：**引用（实现）** 与 **负责（验收）**。
> 2. **不回溯既有需求**。历史需求的规划不因新判据被追溯拒绝。

## 3. 业界对照

| 惯例 | 通行做法 | 我们现在的差异 | 有意还是没意识到 |
|---|---|---|---|
| 需求可追溯矩阵（RTM / traceability matrix） | 每条需求项必须映射到**验证项**（测试用例/检查单），而不只是映射到「某个工作项」。安全域（DO-178B、ISO 26262）与 ISTQB 都把「谁是验证者」单独列一栏 | 只映射到票，不分实现票与验证票；矩阵上「有人提到」即打勾 | **没意识到**（把两张表合成了一张） |
| AC 与测试用例的一对一/一对多映射 | 验收项由 test 侧持有；实现侧的关联只是范围声明 | 两种情况共用 `covers_ac` 一个字段，判据不区分 | **有意保留共用字段**（避免加字段），**没意识到**共用后判据要分开 |
| 覆盖闸门的 fail-closed 边界 | 结构类判据 fail-closed（可确定性判定），环境依赖类判据 fail-open | 本判据是纯内存结构判定，不依赖外部进程 | 与本仓既有口径一致（`docs/notes/approval-miss-and-soft-complete.md` 之外的闸门都按「结构 fail-closed、环境 fail-open」） |
| 计划与执行的一致性 | 计划声明的覆盖，物化后应能对账（plan vs actual） | R3 是「计划判过、物化后不对」——事后才靠报告补齐 | **没意识到**（闸门只看计划、不看物化结果，而计划本身的判据又太宽） |
| 覆盖缺口要可执行 | 报错点名缺口（哪几条、缺什么角色），而不是只给一个总数 | 现有错误只列 id 列表，不区分「没人引用」与「只有实现票引用」 | **部分有意**（错误文本简洁），缺口是两类缺失混在一起时用户不知道该补哪种票 |

## 4. 适配性结论

### 4.1 诉求对象判定

- **诉求对象是代码行为**：落在 `internal/core/split_validate.go` 的 `checkACCoverage` 及其两个调用入口，外加一处错误类型/错误文本。不是「评审一份既有方案/文档能否开工」。
- 需求说明里点到的 `ac_gate.go` 是**文档验法块闸门**（`enforceACGate`），与本判据不是同一层：它做 IO、可 `skip_ac_gate` 绕过、故障 fail-open；本判据是纯内存判定，必须 fail-closed。第 3 章要明确「同一处」指的是同一个**文件族/同一个校验阶段**，而不是把两条判据塞进同一个函数、共用同一个绕过开关。
- 因此第 2 章**不需要**「逐条评审既有文档」的结论表；第 4 章**不得**出现「评审闸门现状/评估方案」类执行票。

### 4.2 逐条适配性

| 诉求 | 结论 | 条件 / 说明 |
|---|---|---|
| I-1 保留引用判据 | 可做（不动） | 保持 `uncovered acceptance: …` 的错误语义，避免既有调用方/前端文案回归 |
| I-2 test 票负责验收 | 可做 | 需要一条**独立的错误类型或可区分的错误文本**，让用户能分清「没人引用」与「只有实现票引用」；判据必须同时覆盖 `ValidateSplitProposal` 与 `ValidateExpandProposal` |
| I-2 的「点名缺失 AC」 | 可做 | 输出全部缺失 id（与现有 `missing` 收集方式一致），排序稳定，便于测试断言与人工核对 |
| I-3 实现票引用不计入 | 可做 | 判据内部维护两个集合：`cited`（任意角色）与 `owned`（仅 test 角色）；I-1 用 `cited`，I-2 用 `owned` |
| I-4 不回溯 | 可做 | 只在两个校验函数内生效；不改关单闸（`checkMarkDoneGates`）、不改启动/面板/验收 ingest |
| I-5 零 AC 路径不变 | 可做 | `len(need) == 0` 分支保持原样直接返回；新判据放在其后 |
| 「同一处」= 与 `ac_gate.go` 合并实现 | **不做** | 两者失败语义相反（fail-closed vs fail-open）、可绕过性不同（不可绕 vs `skip_ac_gate` 可绕）。合并会把结构判定拖进「校验器故障就放行」的口径，直接废掉本闸门 |
| 追加「test 票必须 depends_on 实现票」以外的依赖规则 | 不做 | `checkTestDependsOn` 已覆盖依赖存在性；本轮只补「负责关系」 |

**总判断：可做，无条件阻塞。** 判据所需数据（票角色 + `covers_ac`）全部已在内存模型中，改动面集中在一个文件的判据函数与两处调用，风险主要是**既有测试夹具转红**（预期内）与**错误文本的兼容性**（前端/日志是否按字符串匹配，需第 3 章确认）。

## 5. 仓库就绪度

**体检结果：通过，无阻塞。**

| 项 | 实测 | 结论 |
|---|---|---|
| 当前分支 | `feature/20261211/0802cf94`（worktree 检出，基于 main） | 正确，文档随分支走 |
| 工作区 | `git status --porcelain` 为空 | 干净，无未提交改动 |
| 提交基线 | 有历史（HEAD `dd9925f`，含 R3 合入后的 `ac_gate` 重构） | 不是「代码没进过 git」 |
| 远端 | `origin` = `github.com/chenys101/pieqi.git` | 可合入、可 review |
| `.worktrees/` 忽略 | `.gitignore:144` 已含 `.worktrees/` | 不会污染 `git status`、不挡合并前脏检查；**无需**改对方 git 配置 |
| 文档目录 | `docs/changes/20261211/0802cf94` 原本不存在 | 本章创建（仅文档落点，不改代码） |
| 交叉需求前置 | R1（`87d4082e`）已在主线；R3（`baf501b9`）已合入 HEAD | 无跨分支等待 |
| 预期转红的既有夹具 | `TestValidateSplitProposal_OK` 等只有 design/frontend 节点 | 执行期同步改夹具（补一张 test 节点），不属阻塞；第 4 章须把它算进实现票的「涉及面」 |
| 主工作区 | `D:\code\go\pieqi` 未被本轮触碰 | 本轮只在本 worktree 写文档 |

- 前置约定：本轮**只写文档**，不改代码、不建票 worktree、不跑构建；运行期数据在 `~/.pieqi/`，不入仓。
- 交付末期唯一动作：合回 `feature/20261211/0802cf94`（本 worktree 已基于该分支），不直接推 main。

## 6. 术语表

> 本章口径，**尚未并入 `docs/CONTEXT.md`**；第 3 章定形态后由实现票同步补（或明确不补）。

| 术语 | 含义（一句话） |
|---|---|
| 引用（cite） | 票的 `covers_ac` 里写了这条 AC；任意角色都算，表达「本票与这条 AC 有关」 |
| 负责（own / verify） | **test 角色**的票的 `covers_ac` 里写了这条 AC；表达「本票承担这条 AC 的验收」 |
| 验收覆盖（acceptance coverage） | 被至少一张 test 票负责的 AC 集合；本需求的闸门对象 |
| 拆票闸门（split gate） | 拆票/expand 写入前的 fail-closed 结构校验集合：依赖完整性、无环、test 依赖、AC 覆盖、AC 验收覆盖 |
| 无人验（orphan AC） | 有票引用、但没有任何 test 票负责的 AC；R3 的 8 条即此 |
| 零 AC 容器（container requirement） | 需求本身没有 AC（或全 deferred），靠子需求承载验收；拆票侧由既有 `acceptanceRequiredErr` / `zeroAcceptanceBlock` 处理 |
| 不回溯（no retro-check） | 新判据只作用于新的拆票/expand，不对已确认或在执行的需求补判 |
| test 票 | `Role == test` 的提案节点或已建任务；角色枚举见 `internal/model/requirement.go:22-24` |

## 7. 范围

**做**

- 在 `checkACCoverage`（或其同一校验阶段）追加「每条非 deferred AC 至少被一张 `role=test` 票的 `covers_ac` 引用」判据，fail-closed。
- 覆盖两条入口：首次拆票 `ValidateSplitProposal` 与渐进 expand `ValidateExpandProposal`（已有 test 任务计入负责集合）。
- 保留原「至少被一张票引用」判据，错误语义不变。
- 新增可区分的错误输出：明确点名「只有实现票引用、没有 test 票负责」的 AC，id 全量列出、顺序稳定。
- 零 AC / 全 deferred 分支结论不变。
- 同步更新受影响的单测夹具，并为新判据补正/反用例（至少：仅实现票引用 → 拒；补 test 票 → 过）。
- 术语与文档同步：把「引用 / 负责」的区分写进 `docs/CONTEXT.md` 或对应 notes（第 3 章定落点）。

**明确不做**

- 不禁止实现票引用 AC，不改「引用即合法」的语义。
- 不新增数据字段、不改 SQLite 结构、不改票据/提案的 JSON 契约。
- 不追溯校验已确认/执行中/已完成的需求；不在关单（`checkMarkDoneGates`）、证据比例、面板、验收 ingest 上新增本判据。
- 不把本判据塞进 `ac_gate.go` 的文档闸门，不共用 `skip_ac_gate` 绕过开关。
- 不改 `checkTestDependsOn`（test 票必须依赖实现票）的判据。
- 不改角色枚举、不改 pack/门禁配置、不改前端展示契约。
- 不自动补票、不自动创建 test 票、不改拆票建议（suggest）的生成策略。

## 8. 未定问题

| # | 问题 | 本章默认值 | 什么情况下要改 |
|---|---|---|---|
| U-1 | 判据作用入口 | 同时作用于 `ValidateSplitProposal` 与 `ValidateExpandProposal` | 若 expand 被证明会被历史缺口卡死（见 U-2），改为 expand 只对新增 AC 生效 |
| U-2 | expand 时「已有 test 任务」是否计入负责集合 | 计入（`existing` 里 `Role==test` 的 `CoversAC` 参与 `owned`） | 若历史任务 `Role` 为空/错标，导致 expand 误拒，则改为只认提案内 test 节点，并在错误里提示历史数据问题 |
| U-3 | 错误输出形态 | 新错误类型 + 文本「acceptance not owned by any test ticket: <ids>」，与既有 `uncovered acceptance: <ids>` 并列、可区分 | 若前端/日志有按字符串匹配的断言，改为沿用 `uncovered acceptance:` 前缀加后缀说明 |
| U-4 | 同一 AC 被多张 test 票负责 | 允许，不做唯一性约束 | 若要求「一条 AC 恰好一张 test 票」，属新判据，需另立需求 |
| U-5 | `Role` 为空串的票 | 不算 test，不计入负责集合 | 若存量提案大量空角色，需先补默认角色或放宽为「显式非 test 才排除」 |
| U-6 | `skip_ac_gate=true` 是否绕过本判据 | 不绕过（本判据是结构校验，不是文档验法块闸门） | 若产品要求「跳过闸门就全跳」，需在确认页把两条闸门的绕过语义一并说清 |
| U-7 | 「零 AC 容器需求仍走既有放行路径」中的「放行」具体指哪条路径 | 理解为：拆票侧结论不变（`acceptanceRequiredErr` / `zeroAcceptanceBlock`），关单侧沿用 R1 的容器语义；新判据不介入 | 若原意是「容器需求允许零 test 票直接拆出子需求」，需在第 2 章补一条 UC 区分「容器」与「普通需求」 |
| U-8 | deferred AC 是否要求 test 负责 | 不要求（沿用 `need` 只收非 deferred 的口径） | 若要求 deferred 也要有人认领，需同时改 `need` 口径与关单证据口径 |
| U-9 | 文档同步落点 | 在 `docs/CONTEXT.md` 的拆票/AC 词条附近补「引用 vs 负责」两句 | 若 CONTEXT 词条结构不适合，改落 `docs/notes/` 并在 CONTEXT 加一行指引 |

> 以上均为「默认值 + 标注待确认」，不写成定论；第 2 章据此起草 UC/AC，若用户拍板不同口径再回改本章对应行。
