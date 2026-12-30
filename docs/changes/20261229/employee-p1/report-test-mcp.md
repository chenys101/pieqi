# N19（TK-27）测试报告 · P1-B MCP 注册表与 sta 工具接入验收（UC-14～UC-18）

> 需求：`2bff5a27` · 需求分支：`feature/20261229/2bff5a27`（本工作区 HEAD `de6db6b`）
> 覆盖 AC（本票 covers_ac 全 18 条）：AC-14.1、AC-14.2、AC-14.3、AC-14.4、AC-15.1、AC-15.2、AC-15.3、AC-16.1、AC-16.2、AC-16.3、AC-16.4、AC-17.1、AC-17.2、AC-17.3、AC-18.1、AC-18.2、AC-18.3、AC-18.4
> 依赖：TK-06 / TK-07 / TK-08（`0a611c4`，合入 `2552443`）、TK-09（`b2af651`）均已在开始功能测前合入需求分支；`git merge-base --is-ancestor` 对 `0a611c4`、`2552443`、`b2af651` 逐项确认 `feature/20261229/2bff5a27` 与 HEAD 均为 YES。

## 1. 隔离环境与构建

| 项 | 值 |
|---|---|
| 前端构建 | `cd web && npm run build` → exit 0，`[guard-dist] OK assets=41 bytes=976350 sha256=168c2fec09bbbf040ef35ff00f29679f0f1c431715a9db4f6fc5e9f9da0ddfd4` |
| Go 构建 | `GOTMPDIR="$PWD/build/.gotmp" GOMODCACHE="$PWD/build/.modcache" GOPROXY=https://goproxy.cn,direct go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0，52901376 bytes，`sha256=698fc7ff00e02003b0a6c4f17afc8e0351b31591538de004d353590c616d2385` |
| 隔离实例二进制 | `PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe"` 注入唯一授权入口，未写 `E:/appData/AICache/.pieqi/bin/`、未覆盖 `:3000` 生产 `pieqi.exe`（51901440 bytes）、不在写根内直接执行可执行镜像 |
| 隔离端口 / 数据目录 | `PIEQI_SERVER_PORT=3216`（`run-sandbox.mjs` 注入），`build/.e2e-employees-mcp-home` / `build/.e2e-employees-mcp-proj` 及 `build/.e2e-n19-home`；`debug_skip_all_auth: true` 仅对本隔离实例生效，不连 `:3000`、不读写 `~/.pieqi` |
| 浏览器通道 | 唯一授权入口 `node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216`，钉版 `chrome-headless-shell.exe`（`PIEQI_E2E_BROWSER` 注入 + SHA-256 校验）；无系统 Chrome / `channel:'chrome'` / `playwright test` / `npm run test:e2e` |
| Agent / 审批 | 不启动真实 agent；不缩短审批超时、不 auto-approve；本票未改动任何产品代码 |

## 2. 改前红证据（负向对照）

### 2.1 真机 e2e 旧二进制对照（AC-18.1～18.4）

宿主既有 P1-B 前端前的二进制 `PIEQI_E2E_BIN=E:/appData/AICache/.pieqi/bin/pieqi.exe`（51901440 bytes）：

- `PIEQI_E2E_BIN="E:/appData/AICache/.pieqi/bin/pieqi.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216` → exit 1，`沙箱侧 e2e 通道完成：0/1 通过`，`[employees-mcp] 环境/启动失败: locator.waitFor: Timeout 30000ms exceeded. waiting for locator('[data-testid="emp-config-draft"]')`。
- 切到本票新构建 `build/pieqi.new.exe` 后同样命令 → exit 0，`1/1 通过`（24/24 断言 PASS），证明上述 FAIL 由 P1-B MCP 前端实现缺失造成。

### 2.2 Go 单测单点注入（`build/.pre-red/n19-negative-control.py`）

每轮备份源文件字节、注入一处缺陷、跑对应定向用例，再逐字节还原并核对 SHA-256；8/8 注入后 FAIL、还原后定向基线 PASS，证明断言非恒绿。

| 对应 AC | 注入缺陷 | 注入后 | 还原后 |
|---|---|---|---|
| AC-14.1 | `internal/core/mcp_registry.go` `if IsSecretMCPEnvKey(k) {` → `if false && IsSecretMCPEnvKey(k) {` | `go test ./internal/api -run '^TestMCPServers$' -count=1` → exit 1，`--- FAIL: TestMCPServers` | exit 0，`sha256=3d1a60a7aaad` |
| AC-14.2 / AC-14.4 / AC-17.1 | `internal/core/mcp_wiring.go` `env[MCPEnvOwnerIdentity] = identity` → `""` | `go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` → exit 1，`--- FAIL: TestMCPInjectionAndIdentityPassthrough` | exit 0，`sha256=3551d0caa9e9` |
| AC-14.3 | `internal/agent/mcp_policy.go` `reason = MCPRejectReasonHTTPDisabled` → `MCPRejectReasonNonStdioDisabled` | `go test ./internal/core -run '^TestMCPPlanSandboxFilterAndReasons$' -count=1` → exit 1，`http reject reason="sandbox_mcp_nonstdio_disabled", want sandbox_mcp_http_disabled`；`TestMCPServersACPMappingAndFilter` 同步 FAIL | exit 0，`sha256=503ca5cc328a` |
| AC-15.1 | `internal/api/bots.go` `ValidateBindings(cfg.MCPServers)` → `error(nil)` | `go test ./internal/api -run '^TestBotMCPServers$' -count=1` → exit 1，`unknown MCP server PATCH status=200, want 400` | exit 0，`sha256=263d556d7b75` |
| AC-15.2 / AC-15.3 / AC-17.2 | `internal/core/bot_prompt.go` `数字必须来自工具` → `数字应尽量参考工具` | `go test ./internal/core ./internal/api -run 'TestBotPromptMCPGuide' -count=1` → exit 1，`--- FAIL: TestBotPromptMCPGuide` + `--- FAIL: TestBotMCPServers` | exit 0，`sha256=874fc16a0123` |
| AC-16.1 / AC-16.2 / AC-16.3 | `internal/sandbox/mcp_policy.go` `if _, isWrite := writes[name]; isWrite {` → `if false {` | `go test ./internal/sandbox -run '^TestMCPReadonlyTaskScopedAllowlist$' -count=1` → exit 1，`task allowlist=[mcp__files-ops__write_file mcp__sta-stocks__get_quote mcp__sta-stocks__group_create mcp__sta-stocks__query_holdings], want [mcp__sta-stocks__get_quote mcp__sta-stocks__query_holdings]` | exit 0，`sha256=bb15d8545af0` |
| AC-16.4 | `internal/core/mcp_wiring.go` `srcParts = append(srcParts, tool+" <- "+src)` → 去掉来源 | `go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` → exit 1（audit payload 缺 `server:sta-stocks`） | exit 0，`sha256=3551d0caa9e9` |
| AC-17.2 | `internal/core/mcp_wiring.go` `missing := []string{"batch_id", "as_of", "version"}` → `[]string{}` | `go test ./internal/core -run '^TestMCPMissingProvenanceWarnOnly$' -count=1` → exit 1，`missing=[], want batch_id/as_of/version` | exit 0，`sha256=3551d0caa9e9` |

## 3. 逐条 AC 结论（证据表）

| AC | 结论 | 证据 |
|---|---|---|
| AC-14.1 | PASS | `go test ./internal/api -run '^TestMCPServers$' -count=1` -> exit 0; `ok pieqi/internal/api 0.609s`; CRUD 往返（POST/GET 列表/GET 详情/PUT/DELETE）+ `STA_TOKEN=******` 脱敏且存储保留明文、回传占位不覆盖真实值；测试连接 `latency_ms=42` + `tools=[query_holdings]` + 可读错误；重名 409 / 非法 transport 400 / 缺 command 400；改前红关闭 secret 判断 -> exit 1 |
| AC-14.2 | PASS | `go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` -> exit 0; `ok pieqi/internal/core 0.618s`; `ensureACPSession` 收到 `SessionConfig.MCP len=2`（sta-stocks + web-docs），`sta-mcp serve` 命令参数透传，disabled server 未注入；改前红清空 `PIEQI_OWNER_IDENTITY` -> exit 1 |
| AC-14.3 | PASS | `go test ./internal/core -run '^TestMCPPlanSandboxFilterAndReasons$' -count=1` -> exit 0; `ok pieqi/internal/core 0.618s`; 沙箱过滤记录 `sandbox_mcp_http_disabled` / `sandbox_mcp_sse_disabled` 与「任务不失败」，白名单仅 stdio 只读工具；`go test ./internal/agent -run '^TestMCPServersACPMappingAndFilter$' -count=1` -> exit 0; `ok pieqi/internal/agent 1.975s` 非沙箱全量放行；改前红改原因码 -> exit 1 |
| AC-14.4 | PASS | `go test ./internal/core -run '^TestMCPPlanSandboxFilterAndReasons$' -count=1` -> exit 0; 复用 `agent.FilterMCPServersForSandbox` 不重写策略，非沙箱 `servers=3 filtered=0 allowlist=3`；`go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` -> exit 0; 无绑定任务 `SessionConfig.MCP len=0` 非 MCP 任务零回归；改前红 -> exit 1 |
| AC-15.1 | PASS | `go test ./internal/api -run '^TestBotMCPServers$' -count=1` -> exit 0; `ok pieqi/internal/api 0.609s`; `BotExecConfig.mcp_servers` 键恒显式下发（nil -> `[]`）、空数组归一 nil 存量兼容、未知 server PATCH 400 不落盘；改前红跳过 `ValidateBindings` -> exit 1（`status=200, want 400`） |
| AC-15.2 | PASS | `go test ./internal/core -run '^TestBotPromptMCPGuide$' -count=1` -> exit 0; `ok pieqi/internal/core 0.618s`; `Layer=MCP` 引导块只含绑定工具名/用途/「数字必须来自工具」/「无溯源不下结论」/写操作 L2，未绑定工具 `secret_unbound_tool` 不出现、无绑定不注入 MCP 块；改前红改引导语句 -> exit 1 |
| AC-15.3 | PASS | `go test ./internal/api -run '^TestBotMCPServers$' -count=1` -> exit 0; `ok pieqi/internal/api 0.609s`; `prompt-preview` 含 MCP 引导块且与真实注入共用 `BotPromptBlocks` 逐字一致；`go test ./internal/core -run '^TestBotPromptMCPGuide$' -count=1` -> exit 0；改前红 -> exit 1 |
| AC-16.1 | PASS | `go test ./internal/sandbox -run '^TestMCPReadonlyTaskScopedAllowlist$' -count=1` -> exit 0; `ok pieqi/internal/sandbox 0.358s`; 任务白名单 `[mcp__sta-stocks__get_quote mcp__sta-stocks__query_holdings]`、来源 `server:sta-stocks`，`ToolKind=read` 且 `CanonicalOp=mcp.call`（InLease 免审前提），全局 resolver 前后逐项相等；改前红放行写工具 -> exit 1 |
| AC-16.2 | PASS | `go test ./internal/sandbox -run '^TestMCPReadonlyTaskScopedAllowlist$' -count=1` -> exit 0; `globalBefore == globalAfter` 且另一 bot resolver 对 `mcp__sta-stocks__query_holdings` 为 `kind=other`；`go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` -> exit 0; `DefaultResolver().MCPReadonlyToolAllowlist()` 长度 0，不改 `sandbox.mcp_readonly_tools` |
| AC-16.3 | PASS | `go test ./internal/core -run '^TestMCPReadonlyRiskBoundaries$' -count=1` -> exit 0; `ok pieqi/internal/core 0.618s`; `RiskOfKind(other)=L2`、`L2/L3 AutoApprovable=false`；写工具 `group_create` / 未知 MCP 工具 / 跨 server 工具均 `ToolKind=other`（默认 L2 人工），L3 仍人工；改前红 -> exit 1 |
| AC-16.4 | PASS | `go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` -> exit 0; 任务事件含 `MCP 只读白名单（任务级，来源 bot=…）` 与 `mcp__sta-stocks__query_holdings <- server:sta-stocks`，写工具 `group_create` 未泄漏；审计 `mcp_readonly_policy` payload 含 `mcp_readonly_tools` / `mcp_readonly_source` / `read_only` / `mcp_rejected_servers`；改前红去掉来源 -> exit 1 |
| AC-17.1 | PASS | `go test ./internal/core -run '^TestMCPInjectionAndIdentityPassthrough$' -count=1` -> exit 0; `ok pieqi/internal/core 0.618s`; sta stdio server 注册并绑定，`PIEQI_OWNER_IDENTITY=ou_alice` / `PIEQI_ORIGIN_IDENTITY=ou_alice` / `PIEQI_OWNER_KEY=lark:ou_alice` / `PIEQI_ORIGIN_CHANNEL=lark` / `PIEQI_BOT_ID` 与 `STA_ENDPOINT` / `STA_TOKEN` 经 env 透传；`go test ./internal/agent -run '^TestMCPServersACPMappingAndFilter$' -count=1` -> exit 0；改前红 -> exit 1 |
| AC-17.2 | PASS | `go test ./internal/core -run '^TestMCPMissingProvenanceWarnOnly$' -count=1` -> exit 0; `ok pieqi/internal/core 0.618s`; 缺溯源 `missing=[batch_id as_of version]` 且原始工具结果逐字节未改（只告警不伪造），完整溯源 `[]`、部分缺失 `[as_of]`；改前红 `MissingMCPProvenance` 返回空 -> exit 1 |
| AC-17.3 | PASS | `grep -c 'sta 仓' docs/notes/employee-p1-sta-mcp-contract.md` -> exit 0; `4`（契约明确 sta 仓负责 MCP 外壳、查询与契约测试，pieqi 仓只做注册/绑定/身份透传/提示词引导，不实现 sta 查询逻辑）；`go test ./internal/core -run '^TestMCPMissingProvenanceWarnOnly$' -count=1` -> exit 0; 原始结果未改写不编造字段 |
| AC-18.1 | PASS | `PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216` -> exit 0; `24/24 PASS`，`[AC-18.1] PASS` 11 条：只读白名单只读展示 `get_quote / query_holdings`、写工具 `{"checked":false,"disabled":true}`、绑定只入草稿 `dirty=true serverMcp=0`、取消回滚、保存落盘与刷新回显、取消绑定生效、非法空路径拒绝不落盘；旧二进制对照 `[data-testid="emp-config-draft"]` Timeout 30000ms |
| AC-18.2 | PASS | `PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216` -> exit 0; `[AC-18.2] PASS` 3 条：`mcp-bindings count=0`、空态「尚未注册 MCP 服务，请先到设置 → MCP 服务添加。」、全程无 JS 异常/控制台错误=0；旧二进制对照 0/1 |
| AC-18.3 | PASS | `PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216` -> exit 0; `[AC-18.3] PASS` 9 条：设置页 4 tab=审批与自动化/流程包/连接与账号/外观与对话、7 组全保留、MCP 新增/编辑落盘且 `API_TOKEN=******` 脱敏、启停切换落盘、测试连接可读错误、删除确认取消不删与确认后移除、1366 无横向溢出 `settings={"doc":0,"body":0} config={"doc":0,"body":0}` |
| AC-18.4 | PASS | `PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216` -> exit 0; `[AC-18.4] PASS` 2 条：超长提示词拒绝且不落盘 `mcp=mcp_87b65bb067b0`、MCP 选择器统一设置页 `mcp-servers` 与员工页 `mcp-bindings` 不混用；配合 `[AC-18.1] PASS` 非法空路径拒绝不落盘 |

## 4. 定向与全量套件汇总

- 定向全套（本票验法）：`GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api ./internal/agent ./internal/sandbox -run 'TestMCP|TestBotMCPServers|TestBotPrompt' -count=1 -v` → **exit 0，18/18 用例 PASS**：`ok pieqi/internal/core 0.618s`（7）、`ok pieqi/internal/api 0.609s`（6）、`ok pieqi/internal/agent 1.975s`（3）、`ok pieqi/internal/sandbox 0.358s`（2）。
- 授权通道真机 e2e：`PIEQI_E2E_BIN="$PWD/build/pieqi.new.exe" node web/e2e/run-sandbox.mjs --spec web/e2e/employees-mcp.spec.mjs --port 3216 --home "$PWD/build/.e2e-n19-home" --out build/.e2e-n19-evidence.md` → **exit 0，`沙箱侧 e2e 通道完成：1/1 通过`**，24/24 断言 PASS，页面 JS 异常/控制台错误 0，1366 无横向溢出。
- 四包全量基线：`GOMODCACHE="$PWD/build/.modcache" go test ./internal/core ./internal/api ./internal/agent ./internal/sandbox -count=1`（日志 `build/.e2e-n19-gotest-full.log`）：`ok pieqi/internal/api 22.768s`、`ok pieqi/internal/agent 11.153s`；`internal/core 135.082s`、`internal/sandbox 11.057s` 存在与沙箱宿主环境相关的既有失败（`acl_apply_failed: Access is denied`、`CreateRestrictedToken: The parameter is incorrect`、`fatal: '$GIT_DIR' too big`、gitconfig 非空、`$GIT_DIR` 过长等 20 项），与 N18/N21 报告同类，且与 MCP / BotPrompt / 只读白名单模块无交集。本票未改动任何产品代码，无新失败。
- 产物：`build/pieqi.new.exe`、证据表 `build/.e2e-n19-evidence.md`、负向对照 `build/.pre-red/n19-results.txt`、全量日志 `build/.e2e-n19-gotest-full.log`（均在 `.gitignore` 忽略目录，未入库）；`git status --short` 干净。

## 5. 总评

总评：PASS
