# TK-04 · N4 隔离环境功能与端到端验收报告（UC-1/2/3）

> 需求：`87d4082e-b338-413b-9e2a-a4131ecf4414` · R1 闸门口径一致：关单对称校验、testing 态、证据前置
> 合入目标分支：`feature/20261210/87d4082e`；本票 worktree 分支：`task/2c9e030a-2b7d-4aba-9036-494658903cf3`
> covers_ac：AC-1.1、AC-1.2、AC-1.3、AC-1.4、AC-1.5、AC-1.6、AC-2.1、AC-2.2、AC-2.3、AC-3.1、AC-3.2、AC-3.3、AC-3.4、AC-3.5、AC-3.6、AC-3.7（共 16 条，只列本票）
> 报告生成：2026-12-10

## 1. 验收环境与前置

- **依赖已合入 req 分支（delivery 第 1 条）**：`git log feature/20261210/87d4082e` 头部依次含 `1930639`（N3/TK-03）、`c9f1bee`（N2/TK-02）、`5c675ed`（N1/TK-01）。`git merge-base HEAD feature/20261210/87d4082e = 1930639`，`git rev-list --left-right --count HEAD...feature/20261210/87d4082e = 0 0` —— 本 worktree HEAD 与需求分支同一提交，三票均已在分支上。
- **构建（速查 #2/#3/#4）**：`cd web && npm ci --no-audit --no-fund` → exit 0（added 232 packages）；`npm run build` → exit 0（✓ built in 7.91s，`web/dist` 更新）；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0（产物 47,726,080 字节，非零）。前端先 build 再编 Go，符合 `//go:embed` 顺序；落点只写 `build/pieqi.new.exe`，未碰 `pieqi.exe`。
- **隔离实例（delivery 第 2 条）**：`build/pieqi.new.exe`，`PIEQI_HOME=<仓内>/build/.e2e-r1-home`、`PIEQI_CONFIG=<该目录>/config.yaml`、`PIEQI_SERVER_PORT=3100`。**不连生产 :3000、不读写 `~/.pieqi`、不起真实 agent**：配置 `channels.*.enabled=false`、`pieqi.enabled=false`、`agents.claude.transport=print` + `print.command=__r1_fake_no_agent__`（不存在的二进制）、`bridge.auto_start=false`。任务一启动即在 spawn 处失败（`failTask` 漏斗），绝不调用真实 LLM。日志实证：`err="agent run: print: spawn claude: ... exec: \"__r1_fake_no_agent__\": executable file not found in %PATH%"`。
- **未伪造绿灯（delivery 第 4 条）**：未缩短任何审批超时（`hook_timeout` 保持默认 2h）、未开启任何免审/自动放行开关（settings.json 保持出厂默认）、未改产品代码、未改基线。`status=testing` 是由真实任务终态漏斗（`completeTask/failTask/forceFailTask → RefreshAcceptanceStage`）写入，非 PATCH 直接置位；唯一一处 PATCH 置 `testing` 仅用于 AC-3.5 造「testing 且证据不足」的派生夹具，且派生判据与状态无关。
- **执行命令与结果**（18 条真实 HTTP 断言 + 5 条真机断言，详见 §3 / §4）：

```text
node <隔离运行目录>/e2e.mjs        -> exit 0, 18 PASS / 0 FAIL（真实 HTTP :3100）
node <隔离运行目录>/ui-check.mjs   -> exit 0, 5 PASS / 0 FAIL（真机 Chrome 1440x900）
GOTMPDIR=build/.gotmp go test ./internal/core -run '^TestX$' -count=1（16 条逐条） -> 全 exit 0
cd web && npm run test -- RequirementsPage -> exit 0, 4 passed (4)
```

> 说明：`e2e.mjs` / `ui-check.mjs` 为**隔离运行环境的一次性驱动**（落 `build/.e2e-r1-home/`，该目录按 `.gitignore` 不入库），不属于本票交付面（本票只交「运行环境 + 本报告」）。驱动用 Node 内置 `fetch` + Playwright `channel=chrome`；§3 / §4 已把每条命令、HTTP 状态码、响应体、真机量得的内联数字**逐条写在报告里**，报告自足可核对，不依赖被忽略的脚本文件复跑。

## 2. 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-1.1 | PASS | `go test ./internal/core -run '^TestMarkDoneRejectsZeroImportedAC$' -count=1` -> exit 0, ok 0.097s；隔离 HTTP `POST /api/requirements/:id/done` -> 409, body 含 `acceptance_not_imported`，文案「requirement.md 有 22 条 AC，库内 0 条」 |
| AC-1.2 | PASS | `go test ./internal/core -run '^TestMarkDoneAfterImportPasses$' -count=1` -> exit 0, ok 0.154s；隔离 HTTP 导入 22 条 + 人验补齐 -> `POST /done` 200, `status=done`，无 `acceptance_not_imported` |
| AC-1.3 | PASS | `go test ./internal/core -run '^TestMarkDoneContainerNoDocAC$' -count=1` -> exit 0, ok 0.073s；隔离 HTTP `docs/changes/unknown/requirement.md` 0 条 AC 的容器需求 `POST /done` -> 200, `status=done` |
| AC-1.4 | PASS | `go test ./internal/core -run '^TestMarkDoneMissingDocAllowed$' -count=1` -> exit 0, ok 0.063s；隔离 HTTP requirement.md 不存在的独立项目 `POST /done` -> 200, `status=done`，无 `acceptance_not_imported` |
| AC-1.5 | PASS | `go test ./internal/core -run '^TestMarkDoneDocReadErrorFailClosed$' -count=1` -> exit 0, ok 0.078s；测试缝 `readPlanDocForGate` 注入带路径 `*fs.PathError`，断言返回 nil 需求 + 错误含 `requirement.md` 与 `read`（design §2.3，真实 IO 读失败在 Windows 不可稳定构造，见 §5） |
| AC-1.6 | PASS | `go test ./internal/core -run '^TestMarkDonePartialImportNotThisGate$' -count=1` -> exit 0, ok 0.064s；隔离 HTTP 文档 22 / 库内 3 条 -> `POST /done` 409 `证据比例不足：0/3`，**不含** `acceptance_not_imported` |
| AC-2.1 | PASS | `go test ./internal/core -run '^TestMarkDoneRejectsMissingEvidence$' -count=1` -> exit 0, ok 0.072s；隔离 HTTP 导入 22 条无证据 -> `POST /done` 409, body 含 `证据比例不足` 与 `0/22` |
| AC-2.2 | PASS | `go test ./internal/core -run '^TestMarkDoneEvidenceComplete$' -count=1` -> exit 0, ok 0.103s；隔离 HTTP `POST /acceptance/verify` 批量 22 条 pass（verified=22）-> `POST /done` 200, `status=done` |
| AC-2.3 | PASS | `go test ./internal/core -run '^TestEvidenceRatioSkipsDeferred$' -count=1` -> exit 0, ok 0.020s；1 deferred + 1 人验 pass -> `Denominator=1, Numerator=1`（见 §5：纯派生，隔离 HTTP 未另造 deferred 夹具） |
| AC-3.1 | PASS | `go test ./internal/core -run '^TestRequirementEntersTesting$' -count=1` -> exit 0, ok 0.067s；隔离 HTTP `POST /expand` 建 1 张 backend 执行票（RequirementID 关联）经 `failTask` 终态漏斗 -> `GET /api/requirements/:id` 200, `status=testing`，事件含 `entered testing (acceptance stage refresh)` |
| AC-3.2 | PASS | `go test ./internal/core -run '^TestRequirementStaysActiveWithOpenTasks$' -count=1` -> exit 0, ok 0.156s；4 档开放态（running/planned/waiting_input/pending）表驱动断言保持 active |
| AC-3.3 | PASS | `go test ./internal/core -run '^TestTestingIgnoresMetaTasks$' -count=1` -> exit 0, ok 0.080s；`[split]` running + `[ac]` planned 经 `filterOutMetaTasks` 不影响进入 testing |
| AC-3.4 | PASS | `go test ./internal/core -run '^TestContainerSkipsTesting$' -count=1` -> exit 0, ok 0.125s；容器需求（文档 0 条 AC）全票终态后保持 active |
| AC-3.5 | PASS | `go test ./internal/core -run '^TestTestingDoesNotBypassCanMarkDone$' -count=1` -> exit 0, ok 0.103s；隔离 HTTP testing 态且无证据 `GET /outcome` 200 `can_mark_done=false`，`POST /done` 409 `证据比例不足：0/22` |
| AC-3.6 | PASS | `go test ./internal/core -run '^TestTestingRevertsOnNewWork$' -count=1` -> exit 0, ok 0.110s；隔离 HTTP `POST /api/requirements/:id/issues` -> 201，`GET` -> 200, `status=active`（testing 回退） |
| AC-3.7 | PASS | `cd web && npm run test -- RequirementsPage` -> exit 0, 4 passed (4), 1.39s；真机 Chrome 1440x900 `label textContent="验收中"`，行内不含 `testing`，标签 box w=33 h=16.5 x=1378，scrollWidth=clientWidth=1440 无横向溢出（截图 `build/.e2e-r1-home/ui-1440.png`） |

**总评：PASS**

> 16 条 covers_ac 全部 PASS，逐条均有命令 + 退出码 + 关键数字；18 条隔离 HTTP 断言、5 条真机断言 0 FAIL。按 delivery 第 3 条，本票可标 completed；无 FAIL 项，无需开 blocker Issue。

## 3. 端到端真实 HTTP：命令 / 响应 / 结论（隔离 :3100）

驱动 `node build/.e2e-r1-home/e2e.mjs`（Node 内置 fetch，18 断言 exit 0）。以下为关键断言实际响应。

### UC-1 关单对称校验（doc 22 AC）

| # | 命令 | 响应 | 结论 |
|---|---|---|---|
| A1 | `POST /api/requirements/:id/done`（库内 0 条） | `HTTP 409` `{"error":"acceptance_not_imported: requirement.md 有 22 条 AC，库内 0 条，请先「导入验收项」再关单"}` | PASS：409 + `acceptance_not_imported`（AC-1.1 关键断言） |
| A2 | `POST /api/requirements/:id/acceptance/import` | `HTTP 200` `{"result":{"added":22,...,"total":22}}` | PASS：导入 22 条 |
| A6 | `POST /done`（requirement.md 不存在的项目） | `HTTP 200` `status=done` | PASS：文档缺失放行（AC-1.4） |
| A7 | `POST /done`（文档 0 条 AC 容器） | `HTTP 200` `status=done` | PASS：容器放行（AC-1.3） |
| A7b/A8 | `PATCH acceptance` 置 3 条；`POST /done` | `HTTP 409` `证据比例不足：0/3`，不含 `acceptance_not_imported` | PASS：部分导入不拦（AC-1.6） |

### UC-2 证据比例闸

| # | 命令 | 响应 | 结论 |
|---|---|---|---|
| A3 | `POST /done`（导入后 22 条全无证据） | `HTTP 409` `{"error":"证据比例不足：0/22 条 AC 有证据（缺 AC-1.1 ... 等 22 条）"}` | PASS：409 + `证据比例不足` + `0/22`（AC-2.1 关键断言） |
| A4 | `POST /acceptance/verify`（items=22 全 pass） | `HTTP 200` `verified=22` | PASS：真实证据通道写入 |
| A5 | `POST /done`（证据齐备） | `HTTP 200` `status=done` | PASS：200 + `status=done`（AC-1.2 / AC-2.2 关键断言） |

### UC-3 testing 态（真实终态漏斗）

| # | 命令 | 响应 | 结论 |
|---|---|---|---|
| B0 | `POST /acceptance/import` | `HTTP 200` `total=22` | PASS：阶段推进前提 hasPlannedAC |
| B1 | `POST /requirements/:id/expand`（1 张 backend 执行票，RequirementID 关联） | `HTTP 200` `status=active`；任务经 `failTask` -> `status=failed`（日志 `task failed` + 假二进制 spawn 失败） | PASS：进入 active，票落终态，未 spawn 真实 agent |
| B2 | `GET /api/requirements/:id` | `HTTP 200` `status=testing`；事件 `["entered testing (acceptance stage refresh)"]` | PASS：全票终态 -> `GET` `status=testing`（AC-3.1 关键断言） |
| B3/B4 | `POST /requirements/:id/issues`；`GET` | `HTTP 201`；`HTTP 200` `status=active` | PASS：开 Issue 回退 active（AC-3.6） |
| B5/B6 | `GET /outcome`；`POST /done`（testing 且证据不足） | `HTTP 200` `can_mark_done=false`；`HTTP 409` `证据比例不足：0/22` | PASS：testing 不绕过 CanMarkDone（AC-3.5） |

## 4. 真机 1440 需求页显示「验收中」

`node build/.e2e-r1-home/ui-check.mjs`（Playwright `channel=chrome`，viewport 1440x900，5 断言 exit 0）。数据来自隔离实例真实 `testing` 需求（`63fb6698...`，经上述终态漏斗进入，非 PATCH）。

| # | 断言 | 关键数字 | 结论 |
|---|---|---|---|
| U0 | `/requirements` 渲染 req-row | viewport 1440x900, req-row count=8 | PASS |
| U1 | 命中 testing 需求行「TK04-UI 真机显示验收中」 | matched rows=1 | PASS |
| U2 | 状态标签 = 「验收中」 | `label textContent="验收中"` | PASS（AC-3.7 关键断言） |
| U3 | 行内不显示原始英文串 `testing` | `row contains "testing"=false` | PASS |
| U4 | 标签可见 + 无横向溢出 | box x=1378 y=662.25 w=33 h=16.5；scrollWidth=1440=clientWidth | PASS（速查 #11 真机量数字） |

截图 `build/.e2e-r1-home/ui-1440.png` 目视复核：该行右侧显示「验收中」，`TK04-A gate chain` 显示「已完成」、`TK04-B testing` 显示「进行中」、`TK04-A2 partial` 显示「草案」，无一处出现英文 `testing` 串。

## 5. 降级 / 未验项（如实记录，不写虚证）

- **AC-1.5「文档存在但读失败」经测试缝注入**：真实 IO 故障（权限/占用/半删）在 Windows/CI 无法稳定复现，design §2.3 已定 `readPlanDocForGate` 缝。该 AC 结论来自 `go test ... TestMarkDoneDocReadErrorFailClosed`（exit 0），隔离 HTTP 未构造真实读失败。
- **AC-2.3「deferred 跳过分母」为纯派生**：结论来自 `go test ... TestEvidenceRatioSkipsDeferred`（exit 0, 1/1）。隔离 HTTP 未另造 deferred 夹具；判据在 `evidenceRatioOf`，与状态/文档无关。
- **UC-3 的 `testing` 由 failTask 漏斗真实推进**，但隔离实例无真实 agent（delivery 第 4 条不允许自动放行伪造绿灯，亦不应起真实 LLM）：任务以不存在的二进制在 spawn 处失败（这是 intent U-15 的预期降级，与 N7 隔离验收同款取舍）。`RefreshAcceptanceStage`、`completeTask/failTask`、事件写入均为真实代码路径；未验「真实 agent 成功完成一票」那条路径，属环境取舍而非产品缺陷。
- **AC-3.2/3.3/3.4 为状态机分支单测**：4 档开放态 / meta 票 / 容器需求的三条结论来自各自定向单测（全 exit 0），隔离 HTTP 未逐分支造票；这些分支不改变放行公式，由单测锁住。
- **AC-4.x 快照回归不属本票**（covers_ac 不含），由 N5/TK-05 承接；本票只跑 `internal/core` 全包回归作隔离环境健全性旁证（见下）。

## 6. 隔离环境健全性与全包回归（旁证，不计入结论表）

- **全包回归如实记录**：`GOTMPDIR=<仓内 build\.gotmp> go test ./internal/core -count=1` -> **exit 1**，2 条失败，均为**环境产物、非产品回归、且不在本票 covers_ac**：
  - `TestJournalPath_IsUnderDataRoot`：仅当 `GOTMPDIR` 用正/反斜杠混写的路径（如 `d:/.../build/.gotmp`）时 `t.TempDir()` 产生混合分隔符，`filepath.Dir(p) != dir` 字符串比较失败。改用 Windows 原生反斜杠 `d:\...\build\.gotmp`（速查 #4 的正确形态）或不设 GOTMPDIR 时，该用例 `go test ... -run '^TestJournalPath_IsUnderDataRoot$' -count=1` -> **exit 0, PASS**。
  - `TestCheckRunner_RerunLifecycle`：`CheckRunner` 执行 `sh -c`，Git-Bash msys 的 `sh.exe` 在本沙箱受限令牌下 `NtCreateDirectoryObject(\BaseNamedObjects\msys-...): 0xC0000022`（拒绝创建命名对象）而失败；隔离单跑 3/3 复现，原生 PowerShell 下 `sh` 不在 PATH 亦失败。属沙箱对子进程的限制，按 AGENTS「不要用改落点/加白名单/去沙箱外跑来绕开，正解是提权申请」——**不绕过、不伪绿**，如实记录。
  - 归属说明：`git diff 4ab117a 1930639` 中 `checks*.go` / `restart_*.go` / `restart_initiator_test.go` / `checks_test.go` **零改动**（功能 diff 仅含 `requirement_*.go`、`task_runner.go`、`model/requirement.go`、前端三件）。「全包 `go test ./internal/core` 退出码 0」是 **AC-4.3 / TK-05（N5）** 的验法，不在本票 covers_ac；此处如实交代供下游核对基线，不据此改写本票结论。
- **本票 16 条 AC 各自的定向验法全部 exit 0**（见 §2 结论表），不受上述两条环境产物影响。
- 构建产物 `build/pieqi.new.exe` 47,726,080 字节，隔离实例 `:3100` 全程 `GET /api/requirements` `HTTP 200`；生产 `:3000` / `~/.pieqi` 未被占用或写入。

## 7. 结论

UC-1/2/3 的关单两闸、证据 100% 前置、testing 全票终态推进与回退、需求页「验收中」展示，在独立 `PIEQI_HOME` + 独立端口 `:3100` 的真实二进制上逐条复核通过，逐 AC 均有命令 + 退出码 + 关键数字；16/16 PASS，总评 PASS。无 FAIL，不触发 blocker Issue 自愈链。

**为何全包回归 exit 1 仍判 PASS（不伪绿、不隐藏）**：`go test ./internal/core -count=1` 的「退出码 0」是 **AC-4.3 / TK-05** 的验法，不在本票 covers_ac，由 N5 在代码冻结后承接；本票按 delivery 第 5 条只对 covers_ac 的 16 条 AC 出结论。§6 如实记录全包 2 条失败均为环境产物（`GOTMPDIR` 分隔符、msys `sh.exe` 沙箱拒绝），且落在功能 diff 零改动的文件上，已隔离复现、未绕过沙箱、未改基线。本票 16 条定向验法与 18 条真实 HTTP、5 条真机断言全部 exit 0，故总评 PASS；上述环境产物留给 TK-05/N5 在具备提权的环境核对，不作为本票 AC 的红灯。
