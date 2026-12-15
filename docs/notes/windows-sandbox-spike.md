# Windows 沙箱施工单（Spike 产物）

> **决策**在 [`docs/adr/0026-task-sandbox-and-workspace-isolation.md`](../adr/0026-task-sandbox-and-workspace-isolation.md)；
> 本文只写「怎么做、怎么验、什么时候停」。所有数字均为本机实测（2026-12-09 / 12-10），标注 `待测` 的除外。

---

## 0. 边界（不做什么）

用户明确要求：**不改 agent CLI 安装位置、不改 node 路径、不动账户文件**。因此本方案的前提是：

| 不做 | 用什么替代 |
|---|---|
| 不把 CLI / node 迁到 `Program Files` | 给沙箱账户授读它们**实际所在**的路径（含 junction 的目标） |
| 不把 `HOME` 改到别处 | 用 `CLAUDE_CONFIG_DIR` / `CODEBUDDY_CONFIG_DIR` 把 **agent 状态目录**重定向（产物路径不变） |
| 不改账户/凭据文件 | 沙箱账户直接读原目录；凭据由 agent 自己持有 |

透明性契约（已实测）：cwd、仓库路径、产物内容（git 树哈希 `13b5a399…` 两侧一致）、git 行为、命令与参数均不变。

---

## 1. 数字基线

| 项 | 实测值 | 说明 |
|---|---|---|
| `exec` 启动开销 | **≈0.4 s** | 含 grant 记账；不计业务耗时 |
| `acl grant` 首次（2000 文件） | **4.4 s**（2.2 ms/文件） | 逐文件线性 |
| `acl grant` 首次（5000 文件） | **9.3 s**（1.9 ms/文件） | 同上 |
| `acl grant` 空目录 | **0.34 s** | 与文件数无关；**生产配方依赖此值** |
| `acl grant` 已持有（同根） | **0.3 s** | refcount 命中 |
| `icacls /T` | **18 ms/文件**（8946 文件 159 s） | 比 srt-win 慢 ~10×，**禁止用于批量** |
| `git worktree add` | **0.6 s** | 4 文件的小仓；随仓库大小增长 |
| 生产配方总耗时（空目录授权+add+3 次小授权） | **≈1.0 s** | 与仓库大小**无关** |
| `.claude` 目录规模 | **46 812 文件 / 1.2 GB** | 首次全量授权 ≈ **89 s**（srt-win 口径） |
| `.codebuddy` 目录规模 | **8 946 文件 / 131 MB** | 用 srt-win ≈ 17 s |
| `paths` 下的 junction 单次授权 | **142 s** | 授 `AppData\Roaming\npm`（目标 2.2 GB，会跟随） |
| 并发两路 `exec` | 各 **1.3 s**（含 0.9 s 业务写），互不干扰 | |
| ACP 一轮（initialize→authenticate→session/new→prompt） | **2.5 s** | codebuddy，本地网关模型 |
| 进程树回收 | `DETACHED_PROCESS` 孙进程在 `exec` 返回后**被回收** | kill-on-close job |

---

## 2. 止损线

任一条触发即**停**，不要「再调调看」——这些阈值都留了余量，超了说明假设已破。

| 指标 | 阈值 | 依据 |
|---|---|---|
| 单任务 spawn 额外开销（p95） | **> 3 s** | 基线 1.0 s，留 3× |
| 单任务首次授权耗时 | **> 5 s** | 配方应恒定 ≈1 s；变慢说明走了逐文件路径 |
| 安装/首次授权总耗时 | **> 15 min** | `.claude` 89 s + 其余，留 10× |
| 任一条传输无法完成一轮真实推理 | 出现即停 | ACP / print / bridge 三条均已实测通过 |
| 沙箱内出现 `dubious ownership` / `EPERM mkdir` / `EACCES` | 出现即停 | 三者分别对应 owner、写授权、loopback，都是硬前置 |
| 无沙箱基线对比 p95 劣化 | **> 30 %** | 需先测无沙箱基线并 commit 留痕（见 ADR 未决） |

---

## 3. 施工步骤

### S0 前置检查

```powershell
# 确认 srt-win 版本与状态
& <srt-win.exe> status
# 期望：user.exists=true, marker_version=3, wfp.state=installed

# 确认三个 agent 的实际路径（后面要授读）
(Get-Command claude).Source
(Get-Command codebuddy).Source
(Get-Command node).Source
```

**前置条件**：Windows 10 1809+ / Server 2019+；`Secondary Logon`（seclogon）= Running。

### S0.5 准入验证（4 条，**2026-12-11 已全部通过**）

| # | 验证 | 结果 | 证据 |
|---|---|---|---|
| 1 | 孙进程 + 管道 stdio | ✅ | 沙箱内 `node -e` spawn `git` 抓到 stdout：`CHILD_OK: git version 2.55.0` |
| 2 | 写入隔离 | ✅ | `A: WROTE` / `B: DENIED EPERM` |
| 3 | 宿主建文件后沙箱可写 | ✅ | 授权空目录 → 宿主建文件 → 沙箱 append 成功 |
| 4 | 规划会话路径 | ✅ | 宿主建 `plan/docs/changes/` → 沙箱写 `y.md` 成功 |

**验证过程中踩到的三条新约束（已并入 S1/S2）**：

1. **`profile grant` 必须做**（opt-in，不随 install 自动）：否则 C: 上的 agent CLI 直接
   `CreateProcessAsUserW: 0x80070005`；做了之后 `claude.exe --version` 正常。它只授读、排除凭据库。
2. **`exec` 的 cwd 不能放 `C:`**：会报 `mapped_drive_cwd … C:\ is DRIVE_REMOTE`（.NET 报的是 `Fixed`，
   属工具误判）。所有 exec 的 cwd 用 `D:`。
3. **每次 `acl grant` 生成独立 capability SID**：exec 时必须把对应 `--write-root` 全传进去，
   否则路径不在限制令牌里；重复 grant 会产生新 SID，旧 ACE 不自动清。

### S1 安装（一次性，需真正提权）

```powershell
& <runpriv.exe> <srt-win.exe> install --allow-loopback --force
```

- `--allow-loopback` 是**必需**：codebuddy 依赖本地 daemon（动态端口，实测 60880），
  srt-win 默认只放通 60080–60089 ⇒ 否则 `connect EACCES`。
- 代价（已接受）：沙箱内可连本机**任意** loopback 端口，含 pieqi 自己的 `:3000`。
  **v3 收敛（ADR-0026 V3.3）**：边界改为凭据化——特权 API 要求沙箱读不到的宿主凭据
  （令牌文件放进 srt-win 凭据类），hook 用每任务 scoped token；回环不再等于已鉴权。

验证：

```powershell
& <srt-win.exe> status   # 期望 allow_loopback=true, filters>=6, marker_version=3
```

**紧接着必须做 profile 读授权**（opt-in，install 不会自动做；不做则 C: 上的 agent CLI 起不来）：

```powershell
& <srt-win.exe> profile grant    # 只授读、排除凭据库；实测 247 ms
& <srt-win.exe> profile status   # 期望 state=current
```

失败模式：

| 报错 | 含义 | 处理 |
|---|---|---|
| `SeTakeOwnershipPrivilege not held — machine store requires elevation` | 提权令牌里该特权**存在但未启用** | 用 `AdjustTokenPrivileges` 先启用四个特权再调 install；**仅"以管理员运行"不够** |
| `CreateProcessWithLogonW/AsUser: 0x80070005` | 目标 exe 在 C: 但**没做 profile grant**；或 exe 不在可读路径 | 先 `profile grant`，再把工具放 D: |
| `mapped_drive_cwd … C:\ is DRIVE_REMOTE` | cwd 落在 C:（工具误判，.NET 报的是 `Fixed`） | exec 的 cwd 一律用 D: |
| `ensure seclogon is running`（但其实正常） | 极可能是 cwd 或 exe 路径不可读 | 先换到 D: 的本地目录再试 |

**特权启用的最小脚本**：`SeTakeOwnership` / `SeRestore` / `SeBackup` / `SeSecurity` 逐个
`AdjustTokenPrivileges` 到 `rc=0`，再在同一进程内调 install（等价于当年的 `runpriv.exe`）。
注意 PowerShell 5.1 按 ANSI 读 `.ps1`，脚本必须**纯 ASCII**，否则中文字符串会把语法搞崩。

### S2 路径与权限

**2.1 `srt-win.exe` 必须放沙箱可读路径**（不能放 `%USERPROFILE%`）：

```powershell
New-Item -ItemType Directory -Force C:\ProgramData\pqsrt | Out-Null
Copy-Item <srt-win.exe> C:\ProgramData\pqsrt\ -Force
icacls C:\ProgramData\pqsrt /grant "*<SANDBOX_SID>:(OI)(CI)RX"
```

**2.2 agent CLI 与 node**：仍在原处，只授读。若所在目录是 junction（本机 `AppData\Roaming\npm`、
`.workbuddy`、`.claude` 均被搬到 D 盘），**必须同时授链接路径与真实目标**，否则 `node` 在 `lstat` 处 `EPERM`。

```powershell
# 真实目标（用 junction 目标地址，避免 142 s 的跟随）
icacls "<REAL_PKG_DIR>" /grant "*<SANDBOX_SID>:(OI)(CI)RX" /T /C
# 链接本身（否则 stat 失败）
icacls "<JUNCTION_PATH>" /grant "*<SANDBOX_SID>:(OI)(CI)RX"
```

> 注意：`icacls /T` 是 18 ms/文件。`.claude` 这种 4.6 万文件的目录请改用 srt-win 的 `acl grant`
> （1.9 ms/文件），或**只对根目录打一条可继承 ACE**。

**2.3 agent 目录：读全量 + 只写状态子目录**

```powershell
# 读（整棵可读）
'{"read":["<AGENT_DIR>"],"write":[]}' |
  & <srt-win> acl grant --persistent --holder-pid <HOST_PID> --sandbox-user-sid <SANDBOX_SID>

# 写（仅状态子目录；绝不给整个 .claude/.codebuddy 写）
'{"write":["<AGENT_DIR>\\projects","<AGENT_DIR>\\sessions","<AGENT_DIR>\\jobs"]}' |
  & <srt-win> acl grant --persistent --holder-pid <HOST_PID> --sandbox-user-sid <SANDBOX_SID>
```

**不授整目录写的理由**：`CLAUDE.md` / `agents/` / `commands/` 是 agent 自己的指令文件，
授写等于允许它改写自身指令并在下一轮生效（持久化后门）。

**2.4 预置授权清单：本机构建面**（安装期一次，不随任务变化）

沙箱**零继承宿主环境**，且 profile 里除少数目录外都不可读，所以构建缓存必须显式预置。
下表是**本机实测值，仅作示例**；实际清单由启动时**探测**得出（`go env` / `npm config get` / `where`），
机器差异用 `sandbox.paths.overrides` 覆盖，探测不到就记 `skipped`。机制见 ADR-0026 D12。

| 路径 | 谁写 | 体积 | 授权 | 坑 |
|---|---|---|---|---|
| `D:\appData\go\GOCACHE`（← `%LOCALAPPDATA%\go-build` junction） | `go build` / `go test` | 788 MB / 4 496 | **RW** | 是 junction，**链接与目标都要授** |
| `C:\Users\Administrator\go\pkg\mod` | `go mod` / toolchain | 840 MB | **RW** | GOROOT 也在这里（下载式工具链）⇒ 授写等于同时给了工具链写权限 |
| `D:\appData\node\npm-cache`（← `%LOCALAPPDATA%\npm-cache` junction） | `npm install` | 大到 `du` 超时 | **RW** | 同上，junction 双授 |
| `%LOCALAPPDATA%\ms-playwright` | `npm run test:e2e` | 0（未装） | RW | 首次跑 e2e 才下载浏览器 |
| `D:\program_dev\go\bin` | — | — | **R** | `go.exe` |
| `D:\program_dev\others\Git\cmd` | — | — | **R** | `git.exe` |
| `D:\program_dev\others\python314` | hooks / 脚本 | — | **R** | |
| `<node 目录>`（`.workbuddy\binaries\node\versions\*`） | — | 294 MB | **R** | npm 全局 prefix 也在这里面 |

**仓库内、随 worktree 授权即可（不用预置）**：`build/`（含 `GOTMPDIR=build\.gotmp`）、
`web/dist`、`web/node_modules`（127 MB，**每个 worktree 首次 `npm install` 要重装**）。

**授权写法：根目录一条可继承 ACE，不要 `/T`**

**通用规则（junction 必守，本机 4 条路径命中）**：

1. 先 `EvalSymlinks` 取真实目标（`.claude` / `.workbuddy` / `go-build` / `npm-cache` 都是 ReparsePoint，
   而 `.codebuddy` / `go\pkg\mod` 不是——**不能按名字判断**）
2. **链接与目标各授一次**：只授目标时 `node` 在 `lstat` 链接处 `EPERM`
3. **不要对 junction 用 `/T`**：会跟随到目标（实测授 `AppData\Roaming\npm` → 对 2.2 GB 目标授权 142 s）


```powershell
icacls "<CACHE_ROOT>" /grant "*<SANDBOX_SID>:(OI)(CI)M"
```

实测：GOCACHE（4 496 文件 / 788 MB）根目录授权 **3.5 s**，深层已存在文件自动继承 `(I)`；
逐文件 `/T` 是 18 ms/文件（同体量约 80 s）。仍随文件数线性，但快一个量级。

**已知取舍**：GOCACHE / GOMODCACHE 是**共享写**——任务之间会看到彼此的缓存。Go 的缓存键是内容哈希，
投毒需要构造哈希碰撞，风险低但非零；要彻底隔离只能 per-task GOCACHE，代价是首次构建全冷。

**多项目（pieqi 不只服务自己）**：项目数不确定、技术栈全覆盖（Node/Python/Java/.NET/Rust/PHP），
所以**预置清单必然不全**，采用三级叠加：

1. **机器探测**：`go env` / `npm config get` / `pip cache dir` / `mvn` / `gradle` / `cargo` / `dotnet nuget locals` / `composer` / `gem`——有就授，没有跳过
2. **项目声明**：项目配置 `sandbox.toolchain` / `sandbox.dev_ports`
3. **运行期按需**：撞 `EPERM` → 结构化错误（缺哪个路径、哪个工具）→ 一键授权 → 重试

第 3 条是重点：**越界失败必须可行动**，不能给 agent 一个裸 `EPERM` 让它反复重试。
`.m2` / `.gradle` / `.cargo` 这类 GB 级缓存**后台预置 + 进度可见**，不阻塞任务启动。

### S3 仓库与 worktree 配方

**顺序不能颠倒**——先授权空目录，再填充：

```powershell
# 1) 建空目录
New-Item -ItemType Directory -Force <WT> | Out-Null
# 2) 授权（空目录 ≈0.34 s，与仓库大小无关）
'{"write":["<WT>"]}' | & <srt-win> acl grant --persistent --holder-pid <HOST_PID> --sandbox-user-sid <SANDBOX_SID>
# 3) 再检出（新文件继承根上的 ACE）
git -C <REPO> worktree add <WT> -b task/<taskID> <req-branch>
# 4) 三个小目录（gitdir / ref 父目录 / reflog 父目录；R5/R16）
'{"write":["<REPO>\\.git\\worktrees\\<taskID>","<REPO>\\.git\\refs\\heads\\task","<REPO>\\.git\\logs\\refs\\heads\\task"]}' |
  & <srt-win> acl grant --persistent --holder-pid <HOST_PID> --sandbox-user-sid <SANDBOX_SID>
```

> **反例**：对已填充的 worktree 事后授权 —— 按 1.9 ms/文件线性，2 万文件 ≈38 s、十万文件 ≈3 min。
> 换 D（per-task clone）也不缓解，clone 出来的树一样要授权。

**3.1 git 放行（owner 问题）**：宿主创建的 worktree 归宿主所有 ⇒ `dubious ownership`，全部 git 命令失效。
不要改 owner（需 `SeRestore`，普通进程做不到），改用：

```powershell
# 沙箱账户的全局 gitconfig（一次性）
Set-Content -Path "<SANDBOX_PROFILE>\.gitconfig" -Value "[safe]`ndirectory = *" -Encoding ascii
```
并**在每次 `exec` 显式注入 `HOME`**（`exec` 子进程的 `HOME` 默认是**空**）。

**3.2 关闭自动维护**（否则 `commit` 会拉起 detached 维护进程，在沙箱里写共享 `packed-refs`）：

```powershell
git -C <REPO> config maintenance.auto false
git -C <REPO> config gc.auto 0
```

**3.3 分支命名（R16/R5）**：保持平铺 `task/<id>`，**不做 `/main` 改名**；ref 授权面为
`refs/heads/task` 父目录（+ `logs/refs/heads/task`），承认 ref 间不隔离，由宿主在 merge 前校验
refspec 前缀（只允许 `refs/heads/task/<taskID>`）承担 W2。

### S4 运行时注入（env 白名单）

沙箱**零继承宿主环境**（实测：PATH 55→18、`HTTP_PROXY` 空、`HOME` 空）。必须显式传：

```powershell
& <srt-win> exec --quiet --allow-loopback --write-restricted-token `
  --env "HOME=<USER_PROFILE>" --env "USERPROFILE=<USER_PROFILE>" `
  --env "HTTPS_PROXY=http://127.0.0.1:60080" --env "HTTP_PROXY=http://127.0.0.1:60080" `
  --env "NO_PROXY=127.0.0.1,localhost" `
  --env "CLAUDE_CONFIG_DIR=<USER_PROFILE>\.claude" `
  --env "CODEBUDDY_CONFIG_DIR=<USER_PROFILE>\.codebuddy" `
  --write-root <ROOT> -- <AGENT_CMD> ...
```

四类必须传：**凭据 / 代理 / PATH 追加 / HOME**。注意 `HOME` 留空会让 git 静默跑偏（gitconfig 读不到）。

**4.1 ACP 必须调 `authenticate`**：`initialize` 之后、`session/new` 之前，
`{"method":"authenticate","params":{"methodId":"iOA"}}`（任一 `authMethods` 皆可）。
不调 ⇒ `Authentication required`。pieqi 目前只对 cursor 调（`acp_cursor.go:150`），属既有缺陷。

**4.2 MCP 策略（沙箱模式下）**：

- **只允许 stdio MCP**。stdio server 是 agent 的子进程，继承限制令牌 ⇒ 写越界会被 OS 拒。
- **http/sse MCP 是绕过面**：服务端在沙箱外，以宿主身份写盘。必须过滤，或白名单 + 只允许只读工具。
- stdio server 的可执行文件/包要加进 S2 的授读清单；`npx -y` 拉起的还需代理 env 与 npm 缓存可读。
- 审批卡片要显示 `server + tool + 目标路径`（`tool_recipe` 会剥掉 `mcp__server__` 前缀）。

**4.3 端口：由 pieqi 分配，注入环境变量**

srt-win 的端口段是**安装期固定**的，不能按任务改；各框架默认端口又互相冲突（5173/3000/8000/8080），
且 3000 必须排除（控制面）。所以：

```powershell
# 段固定 60100-60999（排除 3000/1080/8888/2375/9222）
--proxy-port-range 60100-60999
# 每任务从池里取一个，注入
--env "PORT=60810" --env "VITE_PORT=60810"
```

项目配置写 `dev_command: "npm run dev -- --port ${PORT}"`。
本机已确认**所有项目都能接受端口注入**（无写死端口），所以不需要"降级为不支持自测"。

### S5 验收

| 门 | 命令 | 期望 |
|---|---|---|
| G0 | 见 S3 全流程 | 6 类写入点齐备 |
| G1 | 沙箱内起一条 `CREATE_NO_WINDOW` 子进程 + 三条传输各一轮 | 子进程存活；**任一条传输拿到模型输出**（MCP 轮次待验后补入） |
| G2 | 沙箱内 `status/diff/add/commit/checkout -b/checkout/merge/rebase`；宿主 `merge --no-ff` | 9/9 通过；4 条反例（config/hooks/refs/根外）全 DENIED |
| G3 | — | **判 fail**（Windows 无 fs 违规事件），违规只记 stderr，不接入 TaskEvent |

### S6 回滚

```powershell
& <runpriv.exe> <srt-win.exe> uninstall      # 移除 WFP 过滤器 + 沙箱账户 + 凭据 + marker
# 手工清理：icacls 授出去的用户 ACE、临时目录、D:\... 测试分支与 worktree
```

---

## 4. 已知限制（不是缺陷，是取舍）

| 限制 | 表现 | 处置 |
|---|---|---|
| `packed-refs` 噪音 | 每次 ref 更新打一条 `error: Unable to create packed-refs.lock`，**rc=0** | 不授（授写会破 W2）；agent 侧过滤 stderr。若未来 git 版本变 fatal → 回退 D |
| Schannel | `curl.exe` / PowerShell `Invoke-WebRequest` 的 HTTPS 失败（`exit 35`） | `WRITE_RESTRICTED` 令牌所致；git 默认 OpenSSL 不受影响。工具链白名单排除 |
| 跨任务会话日志可见 | 任务 A 能读任务 B 的 `.claude/projects/*` | **已确认接受**（同一 Principal 的固有属性） |
| junction 布局下 `profile grant` 失效 | 保护疑似生效（`state=current, complete=true`）实际未生效 | 本方案不依赖它：直接授读 + 写仅状态子目录 |
| 首次授权成本 | `.claude` 89 s、junction 目标 142 s | 作为**安装期一次性**成本，不做进任务路径 |

---

## 5. 待测（不在 v1 验收内）

- **stdio MCP 在沙箱内实跑**（用本机的 `agentmemory` server，`type=stdio` + node 启动）：
  1. server 二进制/包在沙箱内可读；若走 `npx -y` 拉包，还需代理 env + npm 缓存可读
  2. 能读自己的配置目录（如 `~/.agentmemory`）——读不到会让 MCP 静默降级
  3. 缓存/输出写在授权范围内
  4. **越界写被 OS 拒后能转成审批请求**，而不是给 agent 一个裸 `EPERM`
- **http/sse MCP 的禁用验证**：沙箱模式下应被过滤或拒绝（本机 6 个 MCP 里 5 个是 http）；
  若开白名单，需验证「只允许只读工具」这条真的生效
- MXC backend（Node 24+；容器文件系统策略可能绕开逐文件 ACL 成本）
- 并发 grant 抖动（EDR 开启下的 p95）
- 宿主侧代理注入 key（当前 ACP 路径不需要：agent 自持凭据）
- 无沙箱基线对比（必须先测基线并 commit 留痕，再锁阈值）
