# 只读放行：从「命令名白名单」扩到「命令骨架」

- 状态：**提案（未实现）**，等评审
- 日期：2026-11-29
- 关联：ADR-0008（只读降级）、ADR-0015（原文扫描）、ADR-0020（本机回环免审）
- 代码面：`internal/agent/readonly_kind.go`、`internal/core/settings_store.go`、`internal/core/agent_perm.go`

## 背景：审批密度不是「白名单不全」，是「骨架认不出」

2026-11-29 当天日志里 **62 次审批，62 次 tool_kind=execute**（全部来自 dsh 的 shell 工具）。
翻任务库最近 80 个任务的 `tool_use` 事件，取 300 条去重后的真实命令跑现有分类器：

| 判定 | 条数 | 占比 |
| --- | --- | --- |
| 现在就能降为 read/edit（免审） | 98 | 32% |
| 仍落 execute（弹卡） | 202 | 68% |

逐条看这 202 条**为什么**被拦，几乎全部集中在「命令骨架」而不是「命令名不认识」：

| 形态 | 300 条里出现 | 现在判成 | 根因 |
| --- | --- | --- | --- |
| `$x = …` / `$env:GOCACHE = …` 赋值前缀 | 55 | execute | 切段后第一段是 `$env:GOCACHE`，不是命令名 ⇒ 不在白名单 |
| `if (…) { … } else { … }` | 48 | execute | 段首是 `if`，`isReadonlySegment` 只认命令名 |
| `foreach (…) { … }` / `… \| ForEach-Object { … }` | 30 | execute | 同上；块内命令其实常常是 `Get-ChildItem` |
| `Set-Location` / `Push-Location` | 33 | execute | 语义等同 `cd`（进程内状态），但没进白名单 |
| `(Get-Content x).Count` | — | execute | 段首是 `(` |
| `2>$null` / `>NUL` | 11 | unsafe-redirect | `isDiscardTarget` 只认 `/dev/null`、`&1`、`&2` |
| 字符串内 `$($f.Count)` | 9 | unsafe-redirect | 一律当命令替换（保守，本次**不放开**） |
| `New-Item` / `Out-File` / `git push` 等真实写操作 | 42 | execute | **拦得对**，本次不动 |

结论：`git test/build`、`Get-Content`、`git status` 这些**命令本身**早就分好档了
（`goKindFor` 已给 test→read、build/fmt→edit），它们被拦是因为被包在
「环境变量前缀 / 位置切换 / 条件块」里，整条命令连不到分类器。

## 决策

1. **不加新的放行层，扩「证明只读」的骨架识别。** 判定仍发生在分类阶段（ADR-0008 的分工：
   分类决定 kind，放行只看 kind），因此卡片上显示的档位与放行判据依旧是同一个真相。
2. **六条规则，各自可关。** 默认开 R1/R2/R3/R6；R4/R5（条件块 / 循环块）默认**关**，
   先只观测。开关进 Settings，不进 agent 配置。
3. **每次降级必须带规则号。** 日志 `permission downgraded by rule=R6`，事件里合并计数
   （同一 turn 同规则不刷屏），任务详情可展开看到「本任务自动放行 12 条：R1×9、R6×3」。
4. **先观察再生效。** Settings 加 `readonly_rules_dry_run`（默认 true 一周）：
   命中只记「本可放行」，照常弹卡。用这一周的数据决定每条规则能不能开。
5. **硬边界一条不放松**：删除类动词、进程/服务/注册表控制、提权、网络下载后执行
   （`curl … | bash`）只要出现在原文，整条维持 execute —— 沿用 `unsafeTextTokens`，
   规则执行前先过这道闸。

### 规则表

| 规则 | 判据 | 正例 | 反例（必须仍然拦） |
| --- | --- | --- | --- |
| R1 赋值前缀 | 段形如 `$name = <右侧>`；右侧只允许字面量/引号串/白名单 cmdlet 调用（如 `Join-Path (Get-Location) "x"`），不含 `$(` 与引号外反引号 | `$env:GOTMPDIR = "build\.gotmp"; go test ./…` | `$x = Get-Content a; Remove-Item a`；`$x = $(Get-Content a)` |
| R2 位置切换 | 段为 `Set-Location`/`Push-Location`/`Pop-Location`/`cd` + 单个路径参数 | `Push-Location D:\code\x; git status` | `Set-Location C:\; Remove-Item -Recurse x`（写操作在别的段，整条仍拦） |
| R3 括号包装 | 段整体被 `( … )` / `@( … )` 包住，剥壳后按内部命令判 | `(Get-Content a).Count` | `(Remove-Item x)`；`@(Get-Content a; Remove-Item a)` |
| R4 条件块（默认关） | `if (cond) { body } [else { body }]`：cond 只允许白名单 cmdlet 与比较运算；body 逐段判 | `if (Test-Path go.mod) { Get-Content go.mod }` | `if (Test-Path x) { Remove-Item x }` |
| R5 循环块（默认关） | `foreach ($v in <expr>) { body }`、`… \| ForEach-Object { body }`：expr 与 body 逐段判 | `foreach ($d in Get-ChildItem .) { $d.Name }` | `foreach ($d in Get-ChildItem .) { Remove-Item $d }` |
| R6 丢弃重定向 | `2>$null`、`2>NUL`、`>NUL`、`2>&1` 等价于丢弃输出 | `git status 2>$null` | `> out.txt`（写文件，仍 unsafe） |

R4/R5 默认关的理由：这两条要求**解析块结构**，而现有实现是"剥掉引号与块内容后切段"的
正则路线（`stripDataLiterals`）。一旦改成"解析块内内容"，出错方向从"少放行"变成"多放行"，
必须先用 dry-run 攒够语料，再开。

## 否决的方案

- **扩命令名白名单**（把 `Set-Location`、`Test-Path` 等塞进 `readonlyCommands`）：
  只解决 R2 一类，占比约 11%；剩下 57% 是骨架问题，塞名字等于白干。
- **给整档 execute 开免审开关**：等于把装依赖、跑任意脚本放行，违反 ADR-0020 的判断。
- **在 `PermissionWire` 里加一层「命令文本再判一次就放行」**：会产生第二个判定真相，
  卡片显示 L2 而实际不弹卡 —— 用户看到的强度就是谎言（`setWaitingApproval` 的注释已经
  明确这条约束）。
- **放开字符串内 `$($x.Prop)`**：那是真的能执行命令（`$($(Invoke-WebRequest …))`），
  9 条收益换一个可执行面，不值。
- **给 `[plan]` 会话整体免审**：计划会话要写四份文档（`New-Item`/`Out-File`），
  放行的是写操作；那是「任务授权范围」问题（按任务类型预授权目录），不是只读放行，另议。

## 后果

**收益（实测 + 估算）**：R1+R2+R3 用这批语料跑过一遍，32% → 42%（126/300，实测算出来的）；
R6 在这批语料上**增量 0** —— 含 `2>$null` 的命令同时都带 `if`/`foreach`，它是 R4/R5 的前置而不是独立收益；
R4+R5 再开可到约 55%（估算，必须靠 dry-run 核实）；
剩余 45% 是真实写操作、外网 curl（36 条，属 ADR-0020 范畴）、`git push` 与 `go mod tidy` 这类
"该人工看一眼"的动作 —— 这些**本来就不该自动过**。

**代价**：

- 分类器从"认命令名"变成"认骨架"，出错方向靠 dry-run 与表驱动反例压住；
- 每条规则都要有反例测试（不是正例）。反例一律取自真实语料，语料固化成
  `internal/agent/testdata/readonly_corpus.txt`，注释里标明来源（2026-11-29 任务库）；
- 设置页多 5 个开关 + 1 个 dry-run，需要写清「关了会怎样」。

## 验证

1. **表驱动**：每条规则 ≥10 正例 + ≥10 反例；反例必须包含上表最后一列的写法。
2. **语料回归**：`readonly_corpus.txt` 里 300 条跑一遍，断言"放行集合"只增不减、
   且新增的每一条都能归到某条规则（防止规则互相借力放大）。
3. **真机**：隔离实例（:3200）跑一个只读探查型任务，数审批次数 before/after；
   部署后在 :3000 抽查 5 条被放行的命令，确认没有写操作混进去。
4. **dry-run 数据**：一周后统计每条规则的命中数与命中样本，逐条决定开/关。

## 落地顺序

1. R1/R2/R3/R6 + dry-run + 规则号日志（低风险，先量）
2. 任务详情「自动放行」汇总 + 设置页开关
3. R4/R5（块内逐段解析，默认关；语料够了再开）
4. 外网 curl 归 fetch（需 URL 级白名单，另开 ADR）
