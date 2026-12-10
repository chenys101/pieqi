# Design · R2 产物校验与章节推进

> 章程 `ssdd-8` · 第 3 章（Design）· 需求 id `336a0df1-bf8a-4744-baaa-4b4bcdda999c`
> 输入：`requirement.md`（4 UC / 13 AC，已定稿）
> 落点：`docs/changes/20261210/336a0df1/design.md`
> 本章不改需求、不改 AC；发现需求问题退回第 2 章。规划期不写业务代码、不拆票。

## 1. 现状与约束

**校验侧（已存在）**

| 现状 | 位置 | 约束 |
|---|---|---|
| AC/UC 解析 + 四键判据 + CLI（文件 / `--stdin` / `--json`），退出码 0 / 1 / 2 | `web/scripts/ac-gate.mjs` | 被**运行时**调用（`ac_gate.go` exec `--stdin`），CLI 行为不能改坏 |
| `parseAcBlocks` 返回 `{id,text,block}`，不记行号、不记所属 UC | `ac-gate.mjs:66` | 结构规则要行号，需要**加法式**扩展返回字段 |
| 拆票闸门：`enforceACGate` 读 `requirement.md` → exec node → 有 AC 不合格则 fail-closed；校验器故障 fail-open | `internal/core/ac_gate.go` | fail-open 口径是刻意设计（文件头有理由），本轮不动 |
| 导入器 `ParseRequirementACs` 已返回 `ParsedAC.UseCase` 与 `ACImportResult.NoUC` | `internal/core/requirement_ac_import.go` | UC 归属判据可直接复用它，不必让 node 再解析一遍 |

**推进侧（已存在）**

| 现状 | 位置 | 约束 |
|---|---|---|
| `PlanDraft.Stage` 已存在，默认 `intent`；`SyncDraftFromTasksDoc` 会置 `split` | `internal/model/plan.go`、`internal/core/plan_store.go` | 不需要新建表；`PlanDraft` 随 requirement payload 存 JSON，加字段向后兼容 |
| workflow 包的 `ui_steps` 已有 plan 段：`intent / requirement / design / split` | `internal/workflow/packs/s2-dag.yaml`、`pack.go` | stage 序列应从这里读，不硬编码在会话里 |
| 规划会话收尾走 `soft_complete.go`；`PlanSessionStalled` 判零产出 | `internal/core/soft_complete.go:77` | 推进钩子挂这里；不得把「推进失败」误判成「会话零产出」 |
| 续问已有现成路径：`PlanContinuePrompt` + `ResumeRich` | `internal/api/requirement_docs.go:53`、`task_runner.go:775` | 自动推进复用同一条路径，不另造会话启动逻辑 |

**判据边界（本轮最重要的约束）**

| 判据 | 归属 | 入口 | 输出 | 退出码 | 故障策略 |
|---|---|---|---|---|---|
| **结构校验**：章节齐全（含 UC/AC 是否存在）、最小行数（截断稿）、表格闭合、AC 是否挂 UC（含标记不合规）、AC 与验法块之间空行；风格项只 warn | 新结构校验器 | `ac-gate.mjs --doc` | `structure.violations` / `structure.warnings` | 0 过 / 1 结构不合格 / 2 无法校验 | 章节推进 **fail-closed** |
| **四键校验**：验法 / reach / probe / assert | 拆票闸门（既有） | `ac-gate.mjs --stdin` | `static[]`（每条 AC 的 pass / violations） | 0 过 / 1 四键不合格 / 2 用法或读取错误 | 拆票闸门：文档不合格 fail-closed；校验器不可用 **fail-open** |

两条判据**共用一个解析入口** `parseAcBlocks`（同一份 AC/UC 正则），但**规则、输出、退出码、故障策略各自独立**：不合并成一个 `ok`，不在结构校验器里重跑四键，也不把结构违规混进 `static[]`。

**硬约束**

- 规划期不改代码；本章只定方案与验法。
- 不引入新依赖；node 仍是唯一校验运行时（与 `ac_gate.go` 一致）。
- Windows 宿主：exec 必须走 `exechide.Command`，不弹黑窗；超时用变量便于单测。
- 文档格式以 `docs/notes/ssdd-chapters.md` 为准；本仓四章文档的 AC 块是「缩进两格 + `- 验法`」。
- 夹具与命令一律用 worktree 内**相对路径**（如 `web/scripts/testdata/...`）；不写 `/tmp`——Git Bash 的 `/tmp` 与 node 看到的盘符不一致，会白耗时间。

## 2. 方案候选

### 2.1 决策一：校验器怎么复用解析

**方案 A1（选定）：`ac-gate.mjs` 加 `--doc` 子命令，结构规则拆到 `doc-structure.mjs`**

- 思路：`ac-gate.mjs` 仍是唯一入口与唯一解析器；新增 `--doc <file> [--json]` 分支。结构规则放 `web/scripts/doc-structure.mjs`，它 `import { parseAcBlocks } from './ac-gate.mjs'`，只用解析结果 + 行号，不定义 AC/UC 正则。`--doc` **只跑结构规则，不调用 `auditMarkdown`**；`doc-structure.mjs` 也不 import `auditStaticEntry`——四键判据不进入这条路径。`--doc` 分支用**动态 `import()`** 加载 `doc-structure.mjs`，避免与 `ac-gate.mjs` 形成静态循环依赖。
- 改动面：`ac-gate.mjs`（`parseAcBlocks` 增加 `line` / `uc` 字段、`main` 增加 `--doc`）、新增 `doc-structure.mjs`、新增 `doc-validate.selftest.mjs`。
- 代价：单文件变长；动了运行时闸门的文件。
- 风险：`--stdin` 行为被误改 → 拆票闸门回归。
- 缓解：`--stdin` 分支一行不改；`--doc` 只在参数分支新增；补 `--stdin` 回归测试（既有四键合格文档 + 22 条夹具的已知 22 fail 基线，判据不变）。

**方案 A2：新脚本 `doc-validate.mjs` import 同一模块**

- 思路：新 CLI 只做结构校验，`import { parseAcBlocks } from './ac-gate.mjs'`；四键判据仍留在 `--stdin`。
- 改动面：只新增文件，`ac-gate.mjs` 不动。
- 代价：多一个入口、多一套参数解析、多一个 selftest 目标。
- 放弃原因：两个 CLI 共享同一套 0/1/2 语义，调用方很容易把 `--doc` 的 fail-closed 误接到拆票闸门（或反之）；「同一入口」的证据也更弱（只能证明 import，不能证明同一进程）。隔离收益已经由 `doc-structure.mjs` 模块拆分拿到，不需要再拆一个 CLI。

**为什么 A1 能满足「正则只有一处」**

1. `AC_LINE` / `UC_LINE` / `KEY_LINE` 仍只在 `ac-gate.mjs`；`doc-structure.mjs` 只消费 `parseAcBlocks` 的输出。
2. `parseAcBlocks` 增加 `line`（1 基行号）与 `uc`（所属 `UC-n`），结构规则不再需要用正则重新扫 AC/UC 行。
3. 自测 `doc-validate.selftest.mjs` 做源码扫描：`web/scripts/**/*.mjs` 中出现 `AC-\d+\.\d+` 或 `###\s+UC-` 正则字面量的文件只能是 `ac-gate.mjs`（扫描排除 `*.selftest.mjs` 自身）；同时断言 `doc-structure.mjs` 的 import 来自 `./ac-gate.mjs`。
4. npm 脚本 `audit:doc:test` 跑上述自测；CI/本地一条命令可复核。
5. 自测同时断言 `doc-structure.mjs` 不 import `auditStaticEntry` / `auditMarkdown`：结构规则与四键规则在代码层面也是分开的。

### 2.2 决策二：「自动进下一章」推进到哪一步

**方案 B1（选定）：stage 推进 + 自动续跑一轮**

- 思路：会话收尾 → 校验当前章 → 通过则 `PlanDraft.Stage` 前进一格、记事件 → 用 `PlanContinuePrompt` + `ResumeRich` 自动发下一轮，agent 按章程写下一章。每章最多自动续跑一轮；任何失败都不续跑。
- 改动面：`soft_complete.go` 增加钩子；新增 `plan_stage.go`；`PlanDraft` 增加 `StageDocSHA` 做幂等。
- 代价：自动续跑会消耗 token；需要防重入/防重复推进。
- 风险：agent 一轮没写文档 → 零产出判定失败；下一轮不得再次推进（靠 `StageDocSHA` 拦住）。
- 收益：真正消掉 intent 里那 7 次人工「下一章」。

**方案 B2：只推进 stage，不自动续跑**

- 思路：stage 字段前进，界面步骤条跟着走；人仍点「继续」才发下一轮。
- 改动面：更小，不动 `ResumeRich`。
- 代价：7 次人工开关只从「想下一章写什么」降成「点一下继续」，痛点只解一半。
- 放弃原因：intent 的诉求是「校验通过自动进下一章」，只改字段等于把自动化做成装饰；而且 stage 前进了、文档没写，界面与实际不一致。

## 3. 选定方案与理由

**选定 A1 + B1。** 一条链路：

```
规划会话收尾 (soft_complete)
  → maybeAdvancePlanStage
    → 取当前 stage 对应文档（intent.md / requirement.md / design.md / tasks.md）
    → runDocValidator：node web/scripts/ac-gate.mjs --doc <file> --json（5s 超时）
      → doc-structure.mjs：min_size / missing_section / table_unclosed /
        blank_line / ac_without_uc（硬拦）+ style_*（warn）
      → 只跑结构规则；四键判据不在这条链路里
    → 0：算文档 SHA；与 PlanDraft.StageDocSHA 相同 → 不重复推进
         不同 → Stage 前进一格 + 记事件 + 更新 SHA
    → 1 / 2：不推进、不续跑，记事件说明原因（fail-closed）
  → 若推进成功且还有下一章：PlanContinuePrompt + ResumeRich 自动续跑一轮
```

**四键判据在哪**：只在拆票闸门 `ac_gate.go → ac-gate.mjs --stdin` 里跑，输出 `static[]`，与本章节推进链路互不调用。两条判据共用 `parseAcBlocks`，但各自统计、各自退出码（见 §6）。

**为什么 A1**：同一入口、同一解析器，最直接满足 AC-1.4；结构规则仍独立成模块，不把 `ac-gate.mjs` 变成大杂烩。

**为什么 B1**：只有续跑才叫「进下一章」；stage 单独前进会让界面说谎。B1 的风险用三个闸门兜住：校验不过不续跑、SHA 未变不重复推进、零产出判定把空转轮判失败。

**幂等设计**：`PlanDraft.StageDocSHA` 记录「上一次推进时当前章文档的 SHA-256」。同一份文档再次收尾（用户追问、agent 复述）不会二次推进；文档改了才会重新校验并推进。

## 4. 每条 AC 的实现落点与验法

| AC | 实现落点（文件 / 函数） | 验法（命令 / 观察点） | 在哪验 |
|----|------------------------|----------------------|--------|
| AC-1.1 | `doc-structure.mjs` `min_size`；夹具 `web/scripts/testdata/intent-truncated-5l.md` | `node web/scripts/ac-gate.mjs --doc <夹具> --json`；观察 `ok=false`、`violations` 含 `min_size` | repo |
| AC-1.2 | `doc-structure.mjs` `stats`（lines/bytes）；夹具 `intent-155l-14413b.md` | 同上；观察 `ok=true`、`violations.length=0`、`stats.lines=155`、`stats.bytes=14413` | repo |
| AC-1.3 | `doc-structure.mjs` `blank_line`；夹具 `requirement-22-blank.md` / `-fixed.md` | 同上两版；观察 `blank_line` 计数 22 → 0；补齐版 `--doc` exit 0（四键不参与） | repo |
| AC-1.4 | `ac-gate.mjs` 的 `AC_LINE`/`UC_LINE`；`doc-structure.mjs` 只 import `parseAcBlocks`；`doc-validate.selftest.mjs` 源码扫描 | `grep -rn "AC-\\\\d" web/scripts --include=*.mjs`；`grep -rn "parseAcBlocks\\|auditMarkdown" web/scripts --include=*.mjs`；`npm run audit:doc:test` | repo |
| AC-1.5 | `doc-structure.mjs` `missing_section`/`table_unclosed`/`style_*`；两份夹具 | `--doc` 两份夹具；只判结构/风格：缺节 `ok=false`、风格件 `ok=true` + `warnings>0` | repo |
| AC-1.6 | `ac-gate.mjs` `main()` 的 `--doc` 0/1/2 分支 | `--doc` 三种输入各跑一次；观察结构三态退出码 0 / 1 / 2 | repo |
| AC-2.1 | `internal/core/ac_gate.go` `enforceUCGate(md)`，在 `acGateForProposal` 里跟在 `enforceACGate` 之后 | `go test ./internal/core -run TestACGateUC -v`；观察错误点名 `AC-9.9` 与「未归属 UserCase」 | repo |
| AC-2.2 | 同上；**不写**反向检查 | `go test ./internal/core -run TestACGateUCOneWay -v`；观察空 UC 不产生错误 | repo |
| AC-3.1 | 新增 `internal/core/plan_stage.go` `advancePlanStage`；`soft_complete.go` 钩子；`PlanDraft.StageDocSHA` | 隔离环境 `go test ./internal/core -run TestPlanStageAdvance -v` + `GET /api/requirements/:id` 观察 `stage` | 隔离环境 |
| AC-3.2 | `plan_stage.go` 的 fail-closed 分支；`internal/core/doc_gate.go` `runDocValidator` | `go test ./internal/core -run TestPlanStageFailClosed -v`；四个故障子例 | repo |
| AC-3.3 | `plan_stage.go` `planStageSequence(pack)`（读 `UISteps` 的 plan 组）；越级拒绝 | `go test ./internal/workflow -run TestPlanStageSequence`；`go test ./internal/core -run TestPlanStageNoSkip` | repo |
| AC-4.1 | `docs/CONTEXT.md` 新增词条「规划文档（Plan Docs）」 | `grep -n "规划期唯一真相" docs/CONTEXT.md`；观察词条含「四章文档」「body」「只读」 | repo |
| AC-4.2 | 同词条的冲突段 + `docs/adr/0025-plan-docs-source-of-truth.md` | `grep -n "以四章文档为准"`、`grep -n "不回写"` | repo |

**覆盖检查：13 / 13，无缺项。** 没有「只写文档、不落代码」的 AC；AC-4.1/4.2 的落点就是文档本身，符合第 1 章「口径是规划产物、执行只落笔」的定性。

**本表所有 `--doc` 验法都不包含四键判据。** 四键的回归留在拆票闸门既有测试（`npm run audit:ac:test`、`go test ./internal/core -run TestACGate`），本轮不改 `ac-gate.mjs` 的四键规则、不为夹具放宽 probe/assert。

## 5. 阈值校准与夹具边界

### 5.1 三份真实样本跑出的数字

阈值规则：`lines < 20 || bytes < 1000` → `min_size` 硬拦。`bytes` 指文件 UTF-8 字节数（与 `git cat-file -s` / `wc -c` 同口径），不是字符数。

| 样本 | 行 | UTF-8 字节 | 与阈值的关系 |
|---|---:|---:|---|
| 截断稿（sta b2c60d9e Write seq 62 原文） | 5 | 129（content 78 字；payload 209 字节） | 行 **−15**（0.25×）；字节 **−871**（0.13×）；两条都触发 |
| 正常 intent 首版（sta `9ddfc68`） | 155 | 14413 | 行 **+135**（7.75×）；字节 **+13413**（14.41×）；余量充足 |
| 22 处缺空行 requirement（sta `39d5ab2`） | 245 | 19227 | 行 +225（12.25×）；字节 +18227（19.23×） |
| 补齐空行后（sta `fa62b01`） | 267 | 19249 | 行 +247；字节 +18249 |
| 26 份真实规划文档里最小的一份（sta `5afc8691/tasks.md`） | 92 | 5960 | 行 +72（4.6×）；字节 +4960（5.96×） |

**155 行那份的余量**：行数 135 行（阈值的 7.75 倍），字节 13413 字节（阈值的 14.41 倍）。即使把阈值抬到 50 行 / 5000 字节，它仍然通过；但 50 行会误伤 92 行的最小真实 tasks.md 吗？不会（92 > 50），余量只剩 1.84×。20 / 1000 的选择是为了「拦 5 行」而不是「卡正常稿」，所以留大余量。

**为什么不是别的数**：5 行与 92 行之间是断崖；20 行落在断崖中间偏下，既能拦住截断稿，也不给「短小但完整」的首版制造焦虑。字节阈值 1000 是兜底：防止一份 25 行、每行 10 个字的空壳稿靠行数混过。

### 5.2 章节齐全按文档类型判

| 文档 | 硬性结构（缺一即 `missing_section`；UC/AC 缺失算章节不全） |
|---|---|
| `intent.md` | 8 个语义节：背景 / 诉求 / 业界 / 适配性 / 就绪 / 术语 / 范围 / 未定（标题含关键词即可，允许同义词） |
| `requirement.md` | ≥4 个 `##`；≥1 个 `### UC-`；≥1 条 AC；每条 AC 有 UC 归属 |
| `design.md` | ≥4 个 `##`；≥1 个含 `AC-n.m` 的表格行 |
| `tasks.md` | ≥4 个 `##`；≥1 个 `**TK-` 行；≥1 个 `**N` 行 |

通用结构：表格闭合（同一表格块列数一致，`\|` 转义不拆列）、最小行数、AC 后空行。代码围栏、标题层级、行宽等只进 style warn，不硬拦。

### 5.3 22 处夹具的边界（两条判据分开看）

`fa62b01` 只补了 22 个空行，**没有**给验法块加项目符号，也没有把自然语言 probe/assert 改成可解析表达式。同一份文件在两条判据下的结论不同，这是预期的：

| 判据 | 补齐前（39d5ab2） | 补齐后（fa62b01） | 说明 |
|---|---|---|---|
| 结构校验 `--doc` | `blank_line` 22 条，exit 1 | `blank_line` 0 条，其余结构规则 0 条，**exit 0** | 6 个 `##`、6 个 UC、22 条 AC、表格闭合、无围栏 |
| 四键校验 `--stdin` | 22 条 `规则1 缺 assert` | 22 条仍不合格（probe 自然语言、assert 非 JS 表达式） | 这份文档本来就不是本仓四键格式 |

所以：

- **AC-1.3 只统计结构类的 `blank_line`（22 → 0）**，补齐版在 `--doc` 下整份通过；断言不涉及四键。
- 四键在 `--stdin` 下仍红，**不是本需求的回归目标**；不改 `ac-gate.mjs` 的规则、不给夹具补项目符号、不改 probe/assert。
- 结构校验的输出里没有四键条目；四键的输出里没有结构条目。两套统计不交叉（见 §6.1）。

**Windows 路径**：夹具与命令都用 worktree 内相对路径（`web/scripts/testdata/...`），不用 `/tmp`；Git Bash 的 `/tmp` 与 node 看到的盘符不一致，跨工具传参会白耗时间。

## 6. 退出码与故障语义

### 6.1 两条判据各自的 0 / 1 / 2

**结构校验（`--doc`，本轮新增）**

| 退出码 | 含义 | 输出 | 章节推进动作 |
|---|---|---|---|
| 0 | 结构全过；warn 不影响 | `structure.warnings` 可有 | 推进 |
| 1 | 结构不合格 | `structure.violations[]`（规则、行号、AC 编号） | 不推进 |
| 2 | **无法校验**：用法错、文件不存在、node 内部异常、超时 | `{error: "..."}`（能打就打） | 不推进 |

**四键校验（`--stdin`，既有，不改）**

| 退出码 | 含义 | 输出 | 拆票闸门动作 |
|---|---|---|---|
| 0 | 全部 AC 四键通过 | `static[]` 全 pass | 放行 |
| 1 | 有 AC 四键不合格 | `static[]` + 每条 violations | 拒绝 |
| 2 | 用法或读取错误 | 可能非 JSON | **放行 + warn**（fail-open） |

**不合并**：两条判据不共享 `ok`，不把结构 violations 与四键 violations 塞进同一个数组；需要同时看时，调用方分别调用、分别统计。实际调用方本来就是分开的：拆票闸门只调 `--stdin`，章节推进只调 `--doc`。

### 6.2 两套故障策略并存，不统一

| 路径 | 调用 | 判据 | 文档不合格（1） | 校验器不可用（2 / 非 JSON / 超时 / node 缺失） |
|---|---|---|---|---|
| 拆票闸门 | `ac_gate.go` → `ac-gate.mjs --stdin` | 四键 | fail-closed（拒绝提案） | **fail-open**（放行 + warn） |
| 章节推进 | `plan_stage.go` → `ac-gate.mjs --doc` | 结构 | fail-closed（停在原章） | **fail-closed**（停在原章 + 报错） |

**为什么不统一**：两条路径的代价不对称。拆票是「人已经在等结果」，全局停机比漏拦更糟（`ac_gate.go` 文件头）；章节推进是「系统在自动跑」，把未校验的文档推进下一章会让错误级联，停住只损失一次自动 turn。

**防漂移**：不抽公共的 `classifyExit` 策略函数（抽了就会有人把两边合成一种）；用两条回归测试锁住相反行为：

- `TestACGateFailOpenOnValidatorError`：node 缺失 / 超时 → `enforceACGate` 返回 nil（四键路径，保持既有）。
- `TestPlanStageFailClosedOnValidatorError`：同样故障 → stage 不变、错误非空（结构路径）。

### 6.3 UC 归属闸门的位置

`enforceUCGate(md)` 是**纯 Go** 判据，不 exec node；它跟在 `enforceACGate` 之后。node 故障时 `enforceACGate` fail-open，但 UC 归属仍然生效——这不违反拆票闸门的 fail-open，因为 fail-open 只针对「校验器不可用」，不针对一个确定性的本地判据。判据复用 `ParseRequirementACs` 的 `UseCase` 字段，保证「闸门看到的 AC」就是「导入会创建的 AC」。

**与结构校验的 UC 规则对拍**：结构校验器也判「AC 是否挂 UC」（`ac_without_uc`），但它走 node 的 `parseAcBlocks`；拆票闸门走 Go 的 `ParseRequirementACs`。两处语义相同、实现不同，用同一组夹具做对拍测试（`TestUCGateParity`），防止一边改了口径另一边不知道。两处的输出仍各自统计，不合并。

## 7. 架构影响

**模块**

| 模块 | 变更 |
|---|---|
| `web/scripts/ac-gate.mjs` | `parseAcBlocks` 增 `line`/`uc`（加法）；`main` 增 `--doc`（只跑结构规则，不调用 `auditMarkdown`）；动态 import `doc-structure.mjs` |
| `web/scripts/doc-structure.mjs`（新） | 五类结构规则（章节齐全 / 最小行数 / 表格闭合 / AC 挂 UC / AC 后空行）+ 风格 warn；只 import `parseAcBlocks`，不 import `auditStaticEntry` / `auditMarkdown`，不定义 AC/UC 正则 |
| `web/scripts/doc-validate.selftest.mjs`（新） | 夹具断言 + 正则单源扫描；`npm run audit:doc:test` |
| `internal/core/doc_gate.go`（新） | `runDocValidator`：LookPath / 超时 / JSON / 退出码分类 |
| `internal/core/plan_stage.go`（新） | `planStageSequence`、`advancePlanStage`、SHA 幂等 |
| `internal/core/soft_complete.go` | 规划会话收尾后调用 `maybeAdvancePlanStage` |
| `internal/core/ac_gate.go` | 增 `enforceUCGate`，接在 `acGateForProposal` |
| `internal/model/plan.go` | `PlanDraft` 增 `StageDocSHA string`（`omitempty`） |
| `docs/CONTEXT.md` + `docs/adr/0025-*.md` | 真相口径词条 + ADR |

**接口**

- `ac-gate.mjs --doc <file> --json` 的 JSON：`{source, doc, mode:"structure", ok, stats:{lines,bytes,acs,ucs}, violations[], warnings[]}`。只有结构条目，没有四键条目。
- `ac-gate.mjs --stdin` 的 JSON：`{source, acs, static[], ok}`，**保持不变**；只有四键条目，没有结构条目。
- `PlanDraft.Stage` 取值仍是 `intent|requirement|design|split`；`StageDocSHA` 为新增可选字段。

**数据与迁移**：无 SQLite 迁移（`PlanDraft` 是 requirement payload 里的 JSON）；旧记录没有 `StageDocSHA` 视为空，首次推进时写入。

**兼容**：`--stdin` 一行不改；现有拆票闸门行为不变；`--doc` 是新增模式，旧调用方不受影响。

**回滚**：删掉 `--doc` 分支与 `maybeAdvancePlanStage` 调用即可；stage 字段仍在，不影响既有数据；无迁移需要回滚。

**并发**：同一需求只有一条规划会话（`StartPlanSession` 复用），推进在会话收尾串行执行；`Update` 时校验 `Stage` 仍是期望值，避免重复推进。

**安全**：不新增网络入口；不写用户目录外；node 调用沿用 `exechide` 与 5s 超时；文档路径来自 `PlanDocsDir` 固定文件名，不拼用户输入。

## 8. 明确不做

- 不改 `ParseRequirementACs` 的续行吞并语义；不改四键判据。
- 不在结构校验器里重跑四键判据；四键仍只由拆票闸门 `--stdin` 判，输出与退出码各自独立。
- 不为夹具放宽/修改 `ac-gate.mjs` 的四键规则（probe 可解析、assert 可求值），也不给 22 处夹具补项目符号。
- 不自动修复文档（不补空行、不补项目符号、不改 probe/assert）。
- 不做文件监听式实时校验；只在会话收尾与拆票入口触发。
- 不把拆票闸门改成 fail-closed，也不把章节推进改成 fail-open。
- 不引入新的校验框架、lint 依赖或第二个 node 解析器。
- 不自动提交文档；提交仍由规划会话按章程执行，stage 推进不代提交。
- 不做文档在线编辑器，不做存量文档批量回扫。
- 不为 22 处夹具补项目符号/改写 probe——它不是本仓格式，不追求整份通过（见 §5.3）。
- 不提供「静默跳过校验」的推进开关；校验器坏了就停在原章，修好再推进。

## 9. 未定问题

| 问题 | 我按什么默认值写的 | 什么情况下要改 |
|---|---|---|
| 自动续跑是否可关闭 | 默认不可关；要停就取消当前任务，stage 不前进 | 若用户反馈 token 消耗不可接受，加设置项 `plan.auto_advance`（默认 true） |
| 自动续跑的轮数上限 | 默认每章一轮，四章最多四轮；不额外做预算控制 | 若出现 agent 反复空转，加「连续两次零产出即停」的熔断 |
| `StageDocSHA` 放 PlanDraft 还是事件 | 默认放 `PlanDraft`（JSON，无迁移） | 若 PlanDraft 被其他流程整体覆盖导致 SHA 丢失，改存需求级事件并回读 |
| 结构规则是否回扫存量文档 | 默认只用于新文档与推进，不做批量回扫 | 若要把存量四章文档一次性治理，另立需求，不在本轮 |
| 章节关键词的别名表 | 默认 8 组关键词 + 常见同义词（如「适配性」也认「可行性」） | 若实测误报多，改为显式小节编号匹配 |
| 结构校验是否也报告四键违规 | 默认不报告：四键只在拆票闸门 `--stdin` 输出；结构 JSON 里没有四键条目 | 若产品要求「一份报告看全部」，另加 `--all` 聚合模式，但退出码仍按两条判据分别给，不合并 |
| 22 处夹具是否另建规范四键版 | 默认不建；它在 `--doc` 下结构已通过，在 `--stdin` 下四键红属预期 | 若要它也能过拆票闸门，需新建一份符合本仓四键格式的合成夹具，并明确它不是真实样本 |
| `--doc` 是否也校验 `tasks.md` 的票/节点列序 | 默认只查 `**TK-` / `**N` 存在性；列序仍由第 4 章导入器负责 | 若列序错误导致导入失败频繁，把列序纳入结构规则并新增 AC |
