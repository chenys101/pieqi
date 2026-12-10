# Handoff · R2 产物校验与章节推进

> 需求 id `336a0df1-bf8a-4744-baaa-4b4bcdda999c` · 集成分支 `feature/20261210/336a0df1`
> 本文件由 **N1 / TK-01 + TK-02** 落地后写回（结论 + 证据）。后续票 Start 请「只读本文 + covers_ac 相关代码」，
> 不要把前票 transcript 整段塞进上下文。各票结论可续写「票级结论」小节。

## Goal / 范围

N1 是首波唯一实现节点，两张票一次 PR 交付：

| 票 | 做什么 | covers_ac | 涉及面 |
|---|---|---|---|
| **TK-01** | 结构校验器：`--doc` 分支、`parseAcBlocks.line/uc`、`doc-structure.mjs` 五类规则 + style warn、selftest | AC-1.4 / 1.5 / 1.6 | `web/scripts/ac-gate.mjs`、`doc-structure.mjs`(新)、`doc-validate.selftest.mjs`(新)、`web/package.json` |
| **TK-02** | 拆票闸门补 UC 归属：`enforceUCGate(md)` 纯 Go | AC-2.1 / 2.2 | `internal/core/ac_gate.go`、`internal/core/ac_gate_test.go` |

**不含**：真实夹具与验收报告（TK-06 / N4）、章节推进（TK-03/04 / N2）、真相口径（TK-05 / N3）、隔离验收（TK-07 / N5）。
按 tasks.md 口径，实现票**只用内联合成输入**，不碰 `web/scripts/testdata/`。

## Decisions（本节点拍定的实现口径）

### TK-01 · 结构校验

1. **单一入口 + 动态 import**：`ac-gate.mjs` 仍是唯一 CLI 与唯一解析器；新增 `--doc <file> [--json]` 分支。
   `doc-structure.mjs` **静态** `import { parseAcBlocks } from './ac-gate.mjs'`，`ac-gate.mjs` 在 `--doc` 分支
   用**动态** `await import('./doc-structure.mjs')` —— 避免静态循环依赖，且满足 AC-1.4「正则只有一处」。
2. **`parseAcBlocks` 加法字段**：每条 AC 增 `line`（1 基行号）与 `uc`（所属 `UC-n` id，无归属为 `''`）。
   四键链路（`entryFromAc` / `auditMarkdown` / `mergeBlocks`）只看 `id/text/block`，**一行未改**。
3. **`--stdin` 一行不改**：`main()`、`usage()` 之外的四键分支、`process.exit(main(argv))` 入口全部保留原样；
   `--doc` 是底部新增的参数分支，用 `process.exitCode` 让 stdout 自然刷完。
4. **`--doc` 恒输出 JSON**（不依赖 `--json`），形状：
   `{source, doc, mode:"structure", ok, stats:{lines,bytes,acs,ucs}, violations[], warnings[]}`。
   `violations[]` 每条 `{rule, line, ac, message}`；`warnings[]` 每条 `{rule, line, message}`。
   **没有 `static[]`、没有四键条目**；`warnings` 不影响 `ok` 与退出码。
5. **退出码三态**：`0` 结构全过（warn 可有）；`1` 有 `violations`；`2` 用法错 / 文件不存在 / 校验器自身故障
   （输出 `{error: "..."}`）。与 `--stdin` 同义但判据、输出、故障策略各自独立，**不合并 `ok`**。
6. **文档类型按 basename 前缀判**：`intent*` / `requirement*` / `design*` / `tasks*` / 其它=`generic`。
   夹具命名（`intent-missing-section.md` 等）直接决定 `missing_section` 判据，TK-06 造夹具时务必沿用前缀。
7. **五类硬规则（规则名即 `v.rule`）**：

   | rule | 判据 | 定位字段 |
   |---|---|---|
   | `min_size` | `lines < 20 \|\| bytes < 1000`（整份文档；bytes = UTF-8 字节） | `line:1, ac:''` |
   | `missing_section` | 章节齐全（见下表，按文档类型） | `line:1, ac:''` |
   | `table_unclosed` | 表格行未以 `\|` 闭合，或同一表格块内列数不一致（`\\|` 转义不拆列） | `line:行号, ac:''` |
   | `ac_without_uc` | `parseAcBlocks` 的 `uc === ''`；外加「像 AC 条目但没被解析入口认出」的标记不合规行 | `line:行号, ac:AC-id` |
   | `blank_line` | AC 行的**下一行**非空且是验法块起始行（`验法/reach/probe/assert`，允许无项目符号 / 缩进） | `line:下一行号, ac:AC-id` |

   `missing_section` 按类型：
   - `intent.md`：8 个语义节，各节标题（**只认 `##` 主节**）含任一同义词即算存在 ——
     背景/现状、诉求/需求、业界/调研/规范对照、适配/可行、就绪/仓库、术语/名词/词汇、范围/边界、未定/未决/开放问题。
   - `requirement.md`：`≥4` 个 `##`、`≥1` 个 `### UC-n`、`≥1` 条 AC。
   - `design.md`：`≥4` 个 `##`、`≥1` 个含 `AC-n.m` 引用的表格行（用字符判断，不引入 AC 正则）。
   - `tasks.md`：`≥4` 个 `##`、`≥1` 个 `**TK-` 行、`≥1` 个 `**N` 行。
   - `generic`：只受其它四类通用规则约束，不猜章节。

   **风格 warn（4 条，只报不拦）**：`style_extra_blank`（连续 ≥2 空行）、`style_heading_jump`（层级跳 >1）、
   `style_line_width`（行宽 >120 字符）、`style_table_align`（分隔线短横线数量不一致）。
8. **单源证据**：`grep -rnF 'AC-\d' web/scripts --include=*.mjs` 只命中 `ac-gate.mjs`；
   `doc-structure.mjs` 不含 `AC-\d` / `UC-\d` / `###\s+` 字面量，也不 import `auditStaticEntry` / `auditMarkdown`。
   selftest 用字符拼接构造扫描针，自身也不含这些字面量（否则外部 grep 会命中自测文件）。

### TK-02 · UC 归属闸门

1. `enforceUCGate(md string) error` 是**纯 Go 包级函数**，不 exec node、不读盘；复用
   `ParseRequirementACs(md)` 的 `UseCase` 字段，保证「闸门看到的 AC」＝「导入会创建的 AC」。
2. 错误信息形如 `UC 归属闸门未通过：N 条 AC 未归属 UserCase（须位于 requirement.md 的某个 ### UC-n 下）：\n- AC-9.9 ...`，
   含 `AC-9.9` / `UserCase` / `未归属` 三个 AC-2.1 断言需要的串；逐条点名游离 AC。
3. **不写反向检查**：不要求「每个 UC 至少一条 AC」，空 UC、全无 UC/AC 的空文档都不报错（AC-2.2）。
4. **挂点偏离 design §4/§7 的「接在 acGateForProposal」，改挂在 `enforceACGate` 末尾**——这是本节点唯一有意偏离：
   - `requirement_confirm.go:358` 的 Confirm 路径**直接**调 `s.enforceACGate(r)`，不经过 `acGateForProposal`；
     若只挂在 `acGateForProposal`，Confirm 开票就漏判，与 UC-2「PUT /proposal 或 POST /confirm」不符。
   - 挂在本文件末尾能同时覆盖两个入口，且**不必改 `requirement_confirm.go`**（不在 TK-02 涉及面）。
   - 把原四键主体抽成 `enforceFourKeyGate(r, md)`；`ReadPlanDoc` 成功后依次
     `enforceFourKeyGate` → `enforceUCGate(md)`。四键 fail-open 时 `enforceFourKeyGate` 返回 nil，
     UC 判据照常生效 —— 正是 design §6.3「校验器故障放行、本地判据仍生效」的语义。
   - `skip_ac_gate=true` 仍在 `acGateForProposal` 早退，两道闸门一起跳过（留痕不变）。
5. `stats.ucs` 口径 = 「至少拥有一条 AC 的 UC 数」（不是 UC 标题总数），空 UC 不计入；空 UC 因此也不可能被反向检查。

## Constraints（本节点守住的硬规则）

- 自测 = 单元 / 定向测试，**不起服务、不编前端、不产出 exe**、不装依赖（交付约定）。
- 只改票面列出的文件：4 改 + 2 新增 + 1 新增 handoff；未动 `requirement_confirm.go` / `internal/model` / `docs/CONTEXT.md`。
- `--stdin` 输出逐字节不变（selftest 用 `deepEqual(out, {source:'stdin', ...auditMarkdown(md)})` 锁定）。
- 不 `push`、不动 `main`、不改基线；提交后 merge 回需求分支（不推 main）。
- 真实夹具来自 `D:/code/go/sta` 的 `9ddfc68` / `39d5ab2` / `fa62b01`，仅用于**本机校准**（`build/_calib/`，gitignored，已清理），
  未复制入仓；`web/scripts/testdata/` 由 TK-06 交付。

## Current state（含命令证据）

**改动落点**

| 层 | 文件 | 内容 |
|---|---|---|
| 脚本 | `web/scripts/ac-gate.mjs` | `parseAcBlocks` 增 `line/uc`；`usage()` 增 `--doc`；新增 `mainDoc`（动态 import）；底部入口新增 `--doc` 分支 |
| 脚本 | `web/scripts/doc-structure.mjs`（新） | `validateStructure(md, name)`：五类硬规则 + 4 类 style warn |
| 脚本 | `web/scripts/doc-validate.selftest.mjs`（新） | 18 条 `node:test`：合成输入、三态 CLI、正则单源、四键隔离、`--stdin` 回归 |
| 配置 | `web/package.json` | 新增 `audit:doc:test` |
| Go | `internal/core/ac_gate.go` | `enforceACGate` 拆分 + `enforceFourKeyGate` + `enforceUCGate` |
| Go | `internal/core/ac_gate_test.go` | +5 个 UC 闸门用例（含 parity） |

**验法（默认环境，均 EXIT=0）**

- `cd web && npm run audit:doc:test` → **18 tests / 18 pass / 0 fail**（`node --test scripts/doc-validate.selftest.mjs`）。
  覆盖：`line/uc`、五类规则各拦一次、`style warn` 只进 warnings、每条违规可定位、`stats.lines/bytes` 精确、
  CLI 三态 0/1/2 + 用法错 2、正则单源扫描、不 import 四键规则、`--stdin` 输出与四键基线不变。
- `cd web && npm run audit:ac:test` → **19 tests / 19 pass**（既有四键 selftest 全绿，回归）。
- `go test ./internal/core -run TestACGate -v -count=1` → **10 PASS**（5 既有 + 5 新增）。
- `go test ./internal/core -run TestACGateUC -v -count=1` → PASS；输出含 `AC-9.9` / `UserCase` / `未归属`（AC-2.1）。
- `go test ./internal/core -run TestACGateUCOneWay -v -count=1` → PASS；无 `UC 无 AC` / `empty usecase`（AC-2.2）。
- `go test ./internal/core -count=1` → `ok pieqi/internal/core`（83s）。
- `go test ./internal/... -count=1` → **EXIT=0 全绿**（agent / api / auth / config / core / model / sqlite / workflow 等 16 包）。
- `node web/scripts/ac-gate.mjs --doc <合格> --json` → exit 0；`--doc <不合格> --json` → exit 1；
  `--doc <不存在> --json` / `--doc --json` → exit 2，输出 `{error}`（AC-1.6 三态）。
- `grep -rnF 'AC-\d' web/scripts --include=*.mjs` → **仅 `web/scripts/ac-gate.mjs`**；
  `grep -rn 'parseAcBlocks\|auditMarkdown' web/scripts --include=*.mjs` 额外命中 `doc-structure.mjs` 的 import（AC-1.4）。
- `printf ... \| node web/scripts/ac-gate.mjs --stdin` → `{source:'stdin', acs:1, static:[...], ok:true}`，与改造前一致。

**真实夹具校准（sta blob 拷到 `build/_calib/` 后跑 `--doc --json`，非仓内文件）**

| 夹具（sta 提交） | ok | lines / bytes | acs / ucs | violations | exit |
|---|---|---|---|---|---|
| `9ddfc68` intent.md（155 行 / 14413 字节） | true | 155 / 14413 | 0 / 0 | `{}` | 0 |
| `39d5ab2` requirement.md（22 处缺空行） | false | 245 / 19227 | 22 / 6 | `blank_line ×22` | 1 |
| `fa62b01` 补齐空行版 | true | 267 / 19249 | 22 / 6 | `{}` | 0 |

与 design §5.1 / §5.3 的数字逐项吻合：AC-1.2 的 155/14413、AC-1.3 的 22→0 均已在真实样本上验证。
另用合成 `intent-missing-section.md` / `intent-style-warn.md` 验证 `missing_section` 硬拦、`style.ok===true && warnings>0`（AC-1.5）。

**降级 / 未验项（如实记录，不写 PASS）**

- **AC-1.1 的真实 5 行截断稿未跑**：夹具由 TK-06 交付；本票只用合成 5 行稿验证 `min_size` 命中。
  截断稿若名为 `intent-*`，`missing_section` 也会命中（8 节全缺），不影响 AC-1.1 的 `min_size` 断言。
- **未起服务 / 未编前端 / 未产出 exe**：`web/scripts/*.mjs` 不进 `//go:embed all:dist`，无需 `npm run build`；
  `go test ./internal/...` 已编译全部改动包。本 worktree 无 `web/dist`，未尝试 `go build ./cmd/pieqi`（既有前置条件，见 ed5e2024 handoff）。
- 本机 calibration 用到工作区外的 sta 仓库，仅读数、未写入；产物在 `build/_calib/`（gitignored），交付前已清理。

## N2 落地（TK-03 / TK-04）

> 节点：N2 · 分支 `task/997845a1-1d25-4164-be40-3193d4e311c2` · 合入 `feature/20261210/336a0df1`

### 改了什么

| 文件 | 内容 |
|---|---|
| `internal/core/doc_gate.go`（新） | `runDocValidator`：node / `--doc <abs>` / `--json` / 5s / `exechide`；exit 0/1 → 报告，exit 2 / 超时 / 非 JSON / node 缺失 → error（校验器不可用） |
| `internal/core/plan_stage.go`（新） | `planStagesFromPack`（`ui_steps` 的 `group=plan`）、`planStageSequence`（缺省回落四章）、`advancePlanStage[To]`、`StageDocSHA`、`maybeAdvancePlanStage` |
| `internal/model/plan.go` | `PlanDraft.StageDocSHA string`（`omitempty`，无迁移） |
| `internal/core/soft_complete.go` | `completeTask` 之后调 `maybeAdvancePlanStage` |
| `internal/core/plan_stage_test.go`（新） | 序列 / 越级 / 四故障子例 / 真实校验器冒烟 |
| `internal/core/plan_stage_hook_test.go`（新） | 收尾钩子：stage 前进、事件、续跑一次、同 SHA 不重复 |
| `internal/workflow/pack_test.go` | `TestPlanStageSequence`：s1 / s2 的规划段 = `intent>requirement>design>split` |

### 实现口径

1. **序列**：`PackFor` → `ui_steps` 中 `group=plan` 的 id 顺序；包没有 plan 组（如 `s0-single`）→ 回落四章。越级由 `advancePlanStageTo(id, target)` 拒绝：`target` 必须等于序列中的下一章。
2. **fail-closed**：`runDocValidator` 只在 exit 0/1 返回报告；exit 1 由 `report.OK=false` 表达。exit 2 / 超时 / 非 JSON / node 缺失 / 文档未生成全部返回 error，`advancePlanStage` 不写库。
3. **幂等**：只比 `StageDocSHA`；相同 → no-op（不校验、不推进、不记事件）。最后一章（split）校验通过只写 SHA、不推进；因此同 SHA 二次收尾也不会重复跑校验器。
4. **钩子**：只在 `IsPlanSessionTask && RequirementID != ""` 时触发；推进成功且有下一章 → `PlanContinuePrompt` + `ResumeRich` 一轮。续跑失败只记 `ReqEventPlan`，任务终态不动。
5. **测试注入点**：`planStageRunValidator`（四个故障子例）与 `planStageResume`（断言续跑次数）。`planStageResume` 用包级 nil 变量而非初始化表达式 —— 默认实现引用 `ResumeRich → completeAfterTurn → maybeAdvancePlanStage`，写成初始化表达式会触发 Go init cycle。
6. **事件文案**：推进为 `plan stage advanced: <from> → <to>`（含 `stage` / 下一章名，满足 AC-3.1 断言）；失败为 `plan stage not advanced: ...` / `... auto-resume failed: ...`。

### 命令证据（默认环境，均 EXIT=0）

- `go test ./internal/core -run TestPlanStage -v -count=1` → 7 PASS（`TestPlanStageAdvance`、`TestPlanStageHookResumeFailureKeepsTask`、`TestPlanStageSequence`、`TestPlanStageNoSkip`、`TestPlanStageFailClosed` 4 子例、`TestPlanStageCoreAdvance`、`TestPlanStageStructureFail`）。
- `go test ./internal/workflow -run TestPlanStageSequence -v -count=1` → PASS；s1 / s2 均为 `intent>requirement>design>split`。
- `go test ./internal/core -run TestRunDocValidator_Smoke -v -count=1` → PASS（真实 node + `ac-gate.mjs --doc`：合格稿 ok、短稿 exit 1 并命中 `min_size`；无 node / 脚本时 skip）。
- `go test ./internal/core -count=1` → `ok pieqi/internal/core`（96s）。
- `go test ./internal/... -count=1` → 17 包全绿（EXIT=0）。

### 未验 / 留给 N5

- 未起隔离实例、未编前端、未产出 exe（交付约定：自测只到单测）。
- AC-3.1 的 `GET /api/requirements/:id` 观察 `stage` 由 TK-07 在隔离环境做；本节点已用 fake runner 断言 stage + 事件 + `ResumeRich` 一次。

## Next（下游票怎么接）

### TK-06 / N4（结构与拆票闸门验收）必读

- **夹具命名决定 `missing_section` 判据**：`intent-*` 必须有 8 个 `##` 语义节且 `≥20 行 / ≥1000 字节`；
  `requirement-*` 必须 `≥4` 个 `##`、`≥1` 个 `### UC-n`、`≥1` 条 AC。
  - `intent-style-warn.md` 请**在完整 8 节 intent 稿上叠风格问题**（多余空行 / `####` 跳级 / 长行），
    否则 `min_size` 或 `missing_section` 会把 `ok` 打成 false，AC-1.5 的 `style.ok === true` 不成立。
  - `intent-missing-section.md` 请删掉恰好一个语义节、同时保持 `≥20 行 / ≥1000 字节`，避免 `min_size` 抢戏。
- AC-1.3 只统计 `blank_line`（22→0）；**不要**把四键 `--stdin` 结果记成 FAIL（design §5.3 已定：22 处夹具本就不是本仓四键格式）。
- AC-1.4 的 grep 建议用 `grep -rnF 'AC-\d' web/scripts --include=*.mjs`（GNU grep BRE 下 `AC-\d` 的 `\d` 不保证按 PCRE 解释；
  固定串最稳），并断言 `doc-structure.mjs` 的 import 来自 `./ac-gate.mjs`。
- AC-1.6 的「合格 / 不合格 / 不存在」三份输入，`fail.violations` 每条都带 `line>0` 与 `ac` 字符串，可直接断言。
- **AC-2.1 断言里 `!out.includes("PASS: TestACGateUC")` 需要 TK-06 明确 `out` 的口径**：本票已提供名为
  `TestACGateUC` 的**通过**用例（`go test -v` 会打印 `--- PASS: TestACGateUC`）。若 `out` 取的是整段
  go test stdout，该断言会与「用例通过」自相矛盾；建议 `out` 取闸门错误信息（本票已用 `t.Logf("UC 归属闸门错误信息：%s", msg)`
  逐字打印，含 `AC-9.9` / `UserCase` / `未归属`），或按票面重新确认该负向断言的意图。**本票不臆改 AC。**
- 本票提供的用例名：`TestACGateUC`（游离 AC 拒绝）、`TestACGateUCWiredIntoPutProposal`（经 PutProposal 接线）、
  `TestACGateUCOneWay`（空 UC 不拦）、`TestACGateUCMultipleFree`、`TestACGateUCParity`（Go 与 node 对拍）。

### TK-07 / N5（章节推进验收）必读

- 实现口径与命令证据见上面「N2 落地」；`TestPlanStageFailClosed` 的四个子例走
  `planStageRunValidator` 注入点，**不依赖真实 node / 墙钟超时**；`TestRunDocValidator_Smoke`
  才真跑 node，缺 node 时 skip。
- AC-3.1 的隔离实例验法：起独立 `PIEQI_HOME` + 端口 → 让规划会话写 `intent.md` 并正常收尾 →
  `GET /api/requirements/:id` 看 `plan_draft.stage` 是否为 `requirement`，事件里是否有
  `plan stage advanced`。自动续跑会真的起下一轮（消耗 token），观察后可用取消任务停住。
- `StageDocSHA` 是**单字段**：记录「上次成功校验的当前章文档」。回退 stage 后文档没改 → 不重复推进
  （`TestPlanStageAdvance` 已锁）。若 N5 要验证「改一版再推进」，请真的改文档内容。
- 勾 `resume` 只看 `planStageResume` 的调用次数，别在测试里起真实会话。


## Watch outs

- `--doc` 是「结构」判据，**不跑四键**：AC 缺 `assert` 的文档在 `--doc` 下可能整份通过（设计使然）。
- `blank_line` 只认「AC 的紧邻下一行是验法块起始行」；AC 后直接跟普通段落不拦（那是 `ParseRequirementACs` 的续行语义，本轮不动）。
- `doc-structure.mjs` 里不要新增 `AC-\d` / `UC-\d` / `###\s+` 正则字面量 —— selftest 的源码扫描会红，AC-1.4 也会红。
  需要引用 AC 引用时用字符判断（现有 `hasAcRef` 即范例）。
- `enforceUCGate` 是包级纯函数（无 receiver），下游若要在别处复用直接调 `enforceUCGate(md)`；
  不要把它改成读盘 / exec node 的方法，那会破坏 design §6.3 的 fail-open 分界。
- AGENTS #4 的 `GOTMPDIR=build/.gotmp` 只对 `go build` 必要；跑 `go test` 用默认环境（ed5e2024 handoff 已记）。

## 票级结论（续写用）

| 票 | 节点 | covers_ac | 结论 | 证据 |
|---|---|---|---|---|
| TK-01 | N1 | AC-1.4、AC-1.5、AC-1.6 | **完成**（已并入 `feature/20261210/336a0df1`，merge `6f9da3e`） | `npm run audit:doc:test` 18/18；三态 0/1/2；真实夹具校准；`--stdin` 回归 |
| TK-02 | N1 | AC-2.1、AC-2.2 | **完成**（已并入 `feature/20261210/336a0df1`，merge `6f9da3e`） | `go test ./internal/core -run TestACGate -v` 10 PASS；`go test ./internal/...` 全绿 |
| TK-03 | N2 | AC-3.2、AC-3.3 | **完成**（本节点提交；合入 `feature/20261210/336a0df1`） | `go test ./internal/core -run TestPlanStageFailClosed -v` 4/4；`TestPlanStageSequence` + `TestPlanStageNoSkip`；`TestRunDocValidator_Smoke`；`go test ./internal/...` 全绿 |
| TK-04 | N2 | AC-3.1 | **完成**（本节点提交；合入 `feature/20261210/336a0df1`） | `go test ./internal/core -run TestPlanStageAdvance -v`：stage→requirement、事件、续跑 1 次、同 SHA 不再推进；`TestPlanStageHookResumeFailureKeepsTask` 终态不变 |
