# Requirement · R2 产物校验与章节推进

> 章程 `ssdd-8` · 第 2 章（Requirement）· 需求 id `336a0df1-bf8a-4744-baaa-4b4bcdda999c`
> 输入：`intent.md`（I-1～I-4；三处默认值已由需求方确认：阈值「<20 行或 <1000 字节」、四章文档为规划期唯一真相、UC 归属只做单向校验）
> 落点：`docs/changes/20261210/336a0df1/requirement.md`
> 本章只定义产品行为与验收标准：不写实现方案、不拆票、不改第 1 章结论。

## 1. 目标与非目标

**目标**：把「四章文档写得对不对」从人眼判断变成机器判据，并让「这一章过了」直接驱动下一章，不再靠 7 次人工「继续」。

**非目标**（与第 1 章 §7 一致）：

- 不重写 AC 四键验法块判据，不改 `ParseRequirementACs` 的续行吞并语义。
- 不自动修复文档内容；校验只判定与定位。
- 不做文件监听式实时校验，不引入新的校验框架或依赖。
- 不改审批 / 权限 / 任务状态机，不改拆票闸门的 fail-open 口径。

## 2. UserCase

### UC-1 规划产物静态校验

- **角色**：规划会话里的 agent，以及提交四章文档的人。
- **触发 / 前置**：一章文档已落盘（或准备提交），要对它做结构判定；前置是文件存在、校验器可运行。
- **主流程**：1) 对单份文档运行校验器；2) 校验器按「结构 / 风格」两类输出结论；3) 结构不合格 → 非 0 退出并逐条定位（文件、AC 编号或行号、规则名）；4) 全过 → 0 退出，风格问题只进 warn。
- **分支与异常**：文件不存在 / 参数错误 → 退出码 2；校验器自身故障不得伪装成「通过」；多份文档一次校验时逐份给结论，不因一份失败而跳过其余。
- **对应诉求**：I-1（P1-4）。

- **AC-1.1** 5 行 / 175 字的真实截断稿（事故现场 Write 入参）被校验器硬拦，且报告点名最小行数规则。

  - 验法：`node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-truncated-5l.md --json`；夹具逐字取自 sta 仓库 b2c60d9e 规划会话的 Write 事件（seq 62），content 78 字 + file_path 97 字 = 175 字，payload 209 字节
  - reach：repo
  - probe：`web/scripts/testdata/intent-truncated-5l.md`、`web/scripts/ac-gate.mjs`
  - assert：`report.ok === false && report.violations.filter(v => v.rule === "min_size").length >= 1 && report.violations.some(v => v.ac === "" || v.line > 0)`

- **AC-1.2** 正常 `intent.md` 首版（真实样本 155 行 / 14413 字节）通过校验，最小行数规则零命中（负向断言）。

  - 验法：`node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-155l-14413b.md --json`；夹具取自 sta 仓库提交 9ddfc68 的 `docs/changes/20261209/b2c60d9e/intent.md`
  - reach：repo
  - probe：`web/scripts/testdata/intent-155l-14413b.md`
  - assert：`report.ok === true && report.violations.length === 0 && report.stats.lines === 155 && report.stats.bytes === 14413`

- **AC-1.3** 22 处「AC 与验法块之间缺空行」的真实 `requirement.md` 被硬拦并报出 22 条，同一文件补齐空行后该规则 0 命中。

  - 验法：分别对 `web/scripts/testdata/requirement-22-blank.md`（sta 39d5ab2，245 行 / 22 条 AC）与 `...-fixed.md`（sta fa62b01）运行 `node web/scripts/ac-gate.mjs --doc <file> --json`
  - reach：repo
  - probe：`web/scripts/testdata/requirement-22-blank.md`、`web/scripts/testdata/requirement-22-blank-fixed.md`
  - assert：`broken.violations.filter(v => v.rule === "blank_line").length === 22 && fixed.violations.filter(v => v.rule === "blank_line").length === 0`

- **AC-1.4** 新增校验复用 `ac-gate.mjs` 的解析，`web/scripts` 下 UC/AC 正则仍只有 `ac-gate.mjs` 一处，不出现第二份实现。

  - 验法：`grep -rn "AC-\\\\d" web/scripts --include=*.mjs` 与 `grep -rn "parseAcBlocks\\|auditMarkdown" web/scripts --include=*.mjs`
  - reach：repo
  - probe：`web/scripts/ac-gate.mjs`、`web/scripts`
  - assert：`regexHits.every(h => h.file.endsWith("ac-gate.mjs")) && imports.some(h => !h.file.endsWith("ac-gate.mjs") || h.text.includes("--doc"))`

- **AC-1.5** 结构缺失（章节缺节、表格未闭合、UC/AC 标记不合规）硬拦，纯风格问题只 warn 且不改变 0 退出码。

  - 验法：`node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-missing-section.md --json` 与 `node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-style-warn.md --json`
  - reach：repo
  - probe：`web/scripts/testdata/intent-missing-section.md`、`web/scripts/testdata/intent-style-warn.md`
  - assert：`missing.ok === false && missing.violations.some(v => v.rule === "missing_section") && style.ok === true && style.warnings.length > 0`

- **AC-1.6** 校验器退出码三态可区分：通过 0、不合格 1、用法错误或读不到输入 2，且不合格时报告逐条可定位。

  - 验法：`node web/scripts/ac-gate.mjs --doc <合格夹具> --json`、`--doc <不合格夹具> --json`、`--doc <不存在的文件> --json` 各跑一次
  - reach：repo
  - probe：`web/scripts/ac-gate.mjs`
  - assert：`pass.exit === 0 && fail.exit === 1 && broken.exit === 2 && fail.violations.every(v => typeof v.rule === "string" && (v.line > 0 || v.ac.length > 0))`

### UC-2 拆票闸门的 UC 归属校验

- **角色**：在需求详情页提交拆分提案的人 / 确认提案的人。
- **触发 / 前置**：`PUT /proposal` 或 `POST /confirm` 触发既有 AC 验法块闸门；前置是 `requirement.md` 可读。
- **主流程**：1) 先跑既有四键闸门；2) 再判每条 AC 是否挂在某个 `### UC-n` 下；3) 有游离 AC → 拒绝并列出 AC 编号；4) 全有归属 → 放行。
- **分支与异常**：校验器自身故障沿用拆票闸门的 fail-open（放行 + warn），不因新增判据改变既有口径；不反向要求「每个 UC 至少一条 AC」。
- **对应诉求**：I-2（P1-5）。

- **AC-2.1** 存在未挂任何 UserCase 的 AC 时，拆票闸门拒绝提案并点名该 AC 编号。

  - 验法：`go test ./internal/core -run TestACGateUC -v`；夹具为含游离 AC（`AC-9.9`，位于所有 `### UC-n` 之前）的 requirement.md
  - reach：repo
  - probe：`internal/core/ac_gate.go`、`internal/core/ac_gate_test.go`
  - assert：`out.includes("AC-9.9") && out.includes("UserCase") && out.includes("未归属") && !out.includes("PASS: TestACGateUC")`

- **AC-2.2** 空 UC（有 `### UC-n` 但其下没有 AC）不被闸门拒绝，反向校验不存在。

  - 验法：`go test ./internal/core -run TestACGateUCOneWay -v`；夹具为一个空 UC + 一个正常 UC/AC
  - reach：repo
  - probe：`internal/core/ac_gate_test.go`
  - assert：`out.includes("PASS") && out.indexOf("UC 无 AC") === -1 && out.indexOf("empty usecase") === -1`

### UC-3 章节自动推进

- **角色**：规划会话（系统侧）与规划负责人。
- **触发 / 前置**：规划会话收尾（一章文档落盘后）；前置是 workflow 定义了 stage 序列且校验器可用。
- **主流程**：1) 取当前章；2) 对该章产物跑 UC-1 的校验；3) 通过 → 推进到序列中的下一章并留痕（事件 + stage 落库）；4) 未通过 → 停在原章并回显原因。
- **分支与异常**：校验器起不来 / 超时 / 输出不可解析 / 文档未生成 → **不推进**并报错（fail-closed）；越级推进（跳过中间章）被拒；人可回退到前一章重写。
- **对应诉求**：I-3（P1-6）。

- **AC-3.1** 当前章校验通过后 stage 自动推进到序列中的下一章，并留下可查的推进事件。

  - 验法：隔离环境 `go test ./internal/core -run TestPlanStageAdvance -v`（独立 `PIEQI_HOME` 与端口），断言 `GET /api/requirements/:id` 的 `plan_draft.stage`
  - reach：隔离环境
  - probe：`internal/core`、`internal/model/plan.go`
  - assert：`stage === "requirement" && events.some(e => e.includes("stage") && e.includes("requirement"))`

- **AC-3.2** 校验器故障（node 缺失 / 超时 / 非 JSON / 文档未生成）时 stage 保持原值并返回错误，不静默放行。

  - 验法：`go test ./internal/core -run TestPlanStageFailClosed -v`，四个子例分别注入上述故障
  - reach：repo
  - probe：`internal/core`
  - assert：`cases.length === 4 && cases.every(c => c.stage === c.before && c.err !== "")`

- **AC-3.3** 推进顺序严格取自 workflow 的 stage 序列，越级推进被拒绝。

  - 验法：`go test ./internal/workflow -run TestPlanStageSequence` 与 `go test ./internal/core -run TestPlanStageNoSkip`
  - reach：repo
  - probe：`internal/workflow/packs/s2-dag.yaml`、`internal/core`
  - assert：`seq.join(">") === "intent>requirement>design>split" && skipRejected === true`

### UC-4 body 与四章文档的真相口径

- **角色**：产品、规划负责人、实现者。
- **触发 / 前置**：需要判断「改 body 还是改四章文档」、或两者冲突时以谁为准。
- **主流程**：1) 查 `docs/CONTEXT.md` 的唯一口径词条；2) 按口径判定：四章文档是规划期唯一真相，body 是只读的入口诉求快照；3) 冲突以文档为准，body 差异不自动同步、不触发重跑。
- **分支与异常**：若口径需要变更，走新 ADR，不静默改词义；ADR 与 CONTEXT 必须互链。
- **对应诉求**：I-4（P2-9）。

- **AC-4.1** `docs/CONTEXT.md` 存在唯一口径词条，明确「四章文档是规划期唯一真相，body 是只读入口快照」。

  - 验法：`grep -n "规划期唯一真相" docs/CONTEXT.md` 与 `grep -n "body" docs/CONTEXT.md`
  - reach：repo
  - probe：`docs/CONTEXT.md`
  - assert：`hits.some(h => h.text.includes("四章文档") && h.text.includes("唯一真相")) && hits.some(h => h.text.includes("body") && h.text.includes("只读"))`

- **AC-4.2** 口径写明冲突处理：body 与四章文档冲突以文档为准，body 改动不回写文档、不自动重跑规划。

  - 验法：`grep -n "以四章文档为准" docs/CONTEXT.md` 与 `grep -n "不回写" docs/CONTEXT.md`
  - reach：repo
  - probe：`docs/CONTEXT.md`
  - assert：`conflictHits.length >= 1 && noWriteHits.length >= 1 && conflictHits[0].text.includes("body")`

## 3. 验收标准汇总

| AC | 内容 | 验法类型（命令 / 观察点 / 人验） |
|----|------|----------------------------------|
| AC-1.1 | 5 行截断稿硬拦 | 命令：`ac-gate.mjs --doc` 真实夹具；观察 `min_size` 命中 |
| AC-1.2 | 155 行正常稿不误伤 | 命令 + 负向断言：`violations.length === 0`、`lines/bytes` 精确匹配 |
| AC-1.3 | 22 处缺空行被拦 | 命令：前后两版真实夹具；观察 `blank_line` 22 → 0 |
| AC-1.4 | 复用同一解析 | 命令：grep 正则与 import；观察仅 `ac-gate.mjs` 一处 |
| AC-1.5 | 结构硬拦 / 风格 warn | 命令：两份夹具；观察退出码与 `warnings` |
| AC-1.6 | 退出码三态 | 命令：三种输入；观察 0 / 1 / 2 |
| AC-2.1 | 游离 AC 被拒 | 命令：`go test ./internal/core -run TestACGateUC`；观察错误点名 AC |
| AC-2.2 | 空 UC 不拦 | 命令：同族测试；观察无反向校验 |
| AC-3.1 | 通过即推进 | 隔离环境：测试 + `GET` 观察 `stage` |
| AC-3.2 | 故障停在原章 | 命令：四个故障子例；观察 stage 不变 + err 非空 |
| AC-3.3 | 序列不可越级 | 命令：workflow + core 测试；观察顺序与拒绝 |
| AC-4.1 | 真相口径存在 | 命令：grep CONTEXT；观察词条内容 |
| AC-4.2 | 冲突处理写明 | 命令：grep CONTEXT；观察「以文档为准 / 不回写」 |

## 4. 追溯矩阵

| 诉求 | UserCase | AC |
|------|----------|----|
| I-1 产物静态校验 | UC-1 | AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-1.6 |
| I-2 拆票闸门补 UC 归属 | UC-2 | AC-2.1、AC-2.2 |
| I-3 章节自动推进 | UC-3 | AC-3.1、AC-3.2、AC-3.3 |
| I-4 body 与四章真相口径 | UC-4 | AC-4.1、AC-4.2 |

## 5. 口径与约束

**阈值（需求方已确认）**：文档行数 < 20 **或** 正文字节 < 1000 即硬拦。5 行 / 175 字必拦；155 行 / 14413 字节必过。阈值按整份文档算，不按单节算。

**真相口径（需求方已确认）**：四章文档是规划期唯一真相；`Requirement.Body` 只是建需求时的入口诉求快照，只读、不回写、不因文档定稿而同步。两者冲突以四章文档为准。

**UC 归属（需求方已确认）**：只做单向校验——每条 AC 必须挂在某个 `### UC-n` 下；**不**反向要求「每个 UC 至少一条 AC」，后者仍由第 2 章出章条件与人工评审把关。

**结构 vs 风格**：影响机器解析或章节完整性的（缺节、表格未闭合、UC/AC 标记不合规、AC 后缺空行、最小行数）为结构，硬拦；不影响解析的（多余空行、标题层级跳级、行宽）为风格，只 warn，不改变退出码。

**fail-closed / fail-open 分界**：章节推进（UC-3）用 fail-closed——校验器故障一律不推进；拆票闸门（UC-2）沿用 fail-open——校验器故障放行 + warn。两处都必须在代码注释里写明理由，禁止统一。

**夹具真实性（不可替换为虚构字符串）**：

| 夹具 | 来源 | 行 / 字节 | SHA-256（入库前核对） |
|---|---|---|---|
| `intent-truncated-5l.md` | sta b2c60d9e 规划会话 Write 事件 seq 62 的 `content` 原文 | 5 行 / 78 字（含 file_path 共 175 字，payload 209 字节） | `af073076afb3a22ad6775f972d6a6a0a3515caeca54e9ac02e0d0ab71b9d93b5` |
| `intent-155l-14413b.md` | sta 提交 9ddfc68 的 `docs/changes/20261209/b2c60d9e/intent.md` | 155 行 / 14413 字节 | `c75793c6361541d4d34e905543a0e44fd147258f2fdb60d741eca3500243bd17` |
| `requirement-22-blank.md` | sta 提交 39d5ab2（fa62b01 的父提交）同名文件 | 245 行 / 22 条 AC | `b6e0990b19285aab04a963840683b39671e9a81bb3221c9426e81a15e8adde5c` |
| `requirement-22-blank-fixed.md` | sta 提交 fa62b01 同名文件 | 245 + 22 行 | `6e33f5a238e8256fe6a6481ab96877189caecfcf1768a5fe557e9b90f214ac61` |

**夹具范围说明**：22 处缺空行的夹具里，验法块是无项目符号的纯文本；AC-1.3 只断言「空行规则」的 22 → 0，不把该夹具当作四键块的合格样本。四键判据**不在结构校验器里重跑**，仍只由拆票闸门（`ac-gate.mjs --stdin` + `ac_gate.go`）负责；它的回归用拆票闸门既有测试，不用 AC-1.5 的夹具。结构校验与四键校验共用解析入口，但输出、退出码、故障策略各自独立。

**入口约定**：校验器入口默认 `node web/scripts/ac-gate.mjs --doc <file>`（同一脚本、同一解析函数）；若第 3 章改为新增脚本并 import 同一解析函数，AC-1.4 的断言仍成立，但 AC-1.x 的命令需同步改写——这属于第 2 章改动，不属于第 3 章改 AC。

**文档自身格式**：本文件每条 AC 后留一个空行再写验法块，四键（验法 / reach / probe / assert）缩进两格并以 `- ` 起行；这是 `ParseRequirementACs` 不吞并、`ac-gate.mjs` 能识别的唯一形态。

## 6. 未定问题

| 问题 | 我按什么默认值写的 | 什么情况下要改 |
|---|---|---|
| 校验器入口是 `ac-gate.mjs --doc` 还是新脚本 import | 默认前者（同一入口，最直接满足 AC-1.4） | 若 `ac-gate.mjs` 的 CLI 改造风险大于新建脚本，改后者并同步 AC-1.x 的命令 |
| 风格 warn 的具体清单 | 默认 4 条：多余空行、标题层级跳级、行宽、表格对齐；全部只报不拦 | 若 warn 噪音大到没人看，收敛成只报「可能影响解析」的项 |
| 自动推进的触发点 | 默认规划会话收尾时由后端跑校验并推进 stage | 若要求「每写一次文件就校验」，需文件监听，成本与误触发风险重估 |
| 自动推进是否保留人工确认 | 默认「校验通过即推进 + 留痕」，人可回退重写前一章 | 若产品要求每章必须人点，I-3 退化为提醒，自动化收益减半 |
| 155 行样本的跨仓获取 | 默认从 sta 仓库 9ddfc68 拷入本仓 `web/scripts/testdata/` 并核对 SHA-256 | 若执行环境无法访问 sta 仓库，改用本仓 `20261209/ed5e2024/intent.md`（145 行 / 13942 字节）作为「正常稿」夹具，但 AC-1.2 的精确数字需同步改写 |
| 结构校验是否覆盖 design.md / tasks.md 的专有表格 | 默认覆盖四份文档的通用结构（章节、表格闭合、AC/UC），design/tasks 的列序判据仍由第 4 章导入器负责 | 若发现 design.md 的验法表列序错误常导致拆票缺验法，把该列序纳入结构校验并新增 AC |
