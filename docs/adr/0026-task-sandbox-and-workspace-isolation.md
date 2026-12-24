# ADR-0026: Task 沙箱的授权模型与工作区隔离

- 状态：**提案（Proposed）** —— 2026-12-09
- 编号：2026-12-15 由 ADR-0025 改为 **ADR-0026**（原 0025 已被上游 `0025-plan-docs-source-of-truth.md` 占用）
- 冻结内容：授权模型（Principal）、三条设计不变式（W1–W3）、Git 工作区布局选型、Git 操作分账、失败策略
- **未冻结**：Windows Backend（`srt-win` / MXC）、Sandbox Provider 形态、Runner/Sidecar、SDK Bridge 拆分
- 生效条件：G0–G3 全部通过后，状态才可改为 `Accepted`；在此之前**不得**据此改造 Agent 启动链路，
  也**不得**对外宣称具备 Task 级写隔离
- 相关：
  - [ADR-0016](0016-go-build-work-dir-must-be-inside-workspace.md)（`GOTMPDIR` 在工作区内 —— 本 ADR 将其降为「写面划分」的一个特例）
  - [ADR-0015](0015-approval-noise-reduction-keep-deletes.md)（审批边界；Sandbox 拒绝**不**进该通道）
  - [ADR-0008](0008-readonly-execute-downgrade.md)（只读降级）
  - `docs/notes/worktree-in-project-sandbox.md`（worktree 落点定案）
  - `docs/archive/research/dsh-sandbox-investigation.md`（同族机制实测：受限令牌下 `CREATE_NO_WINDOW` 子进程 `0xC0000142`；read 不过栅栏；`DENIAL_SIGNATURES` 方言表）

## 背景

Pieqi 计划引入 OS 级沙箱（当前候选 `sandbox-runtime` / SRT，Windows 侧 `srt-win` 与 MXC 两个 backend），
动机是收敛**误操作**与**仓库内提示注入**导致的写扩散。不是抵御蓄意主机逃逸。

引入前必须先回答一个问题，否则 P0 会测错对象：

> 一个 Task 获得写权限时，Pieqi 如何证明它只能修改自己的工作文件、自己的 Git 元数据，
> 以及明确授权的共享资源？

难点不在「给一个目录授权」，而在 **Git 的真实写入面横跨工作文件根与共享的元数据目录**，
且现有布局让规划会话与任务工作区互为嵌套。因此本 ADR 冻结的是**授权模型**，不是沙箱怎么启动。

## 现状事实（施工前必须承认的约束）

| # | 事实 | 证据 |
|---|---|---|
| F1 | 任务 worktree 在**仓库外同级** `<Repo>.worktrees/<taskID>`（旧版在仓内 `<Repo>/.worktrees/<taskID>`，仅兼容旧数据），由 `git worktree add -b` 创建 | `docs/notes/worktree-in-project-sandbox.md`；`internal/core/worktree.go` `DefaultWorktreeDir` |
| F2 | 链接 worktree 的 `.git` 是**文件**，gitdir 指回 `<Repo>/.git/worktrees/<id>`；`objects` / `refs` / `config` / `hooks` 全在**共享 common dir** | Git 语义 |
| F3 | 规划会话的 cwd 是**需求 worktree** `<Repo>.worktrees/<slug>`（旧版仓内），与任务 worktree **平级同层**（不是仓根） | `internal/core/worktree.go` `RequirementWorktreePath`；`internal/core/requirement_docs.go` |
| F4 | Pieqi **自己**在非沙箱进程里跑 git（`status --porcelain` 等），`runGit` 无任何 `-c` 硬化 | `internal/core/repo_preflight.go`；`internal/core/worktree.go:248` |
| F5 | 三条传输生命周期不同：ACP 每任务一进程；print 每轮一进程；sdk-bridge **单进程服务全部任务** | `internal/agent/acp.go:519`；`internal/agent/print.go:532`；`internal/agent/claude/proc.go`（Proc 注释） |
| F6 | 三处 spawn 都套 `CREATE_NO_WINDOW`，env 全量继承 `os.Environ()` | `internal/exechide/hide_windows.go:30-31`；`acp.go:531`；`proc.go:111` |

**F2 + F4 构成一条已成立的逃逸链**（无需任何测试即可确认）：

```text
Agent（沙箱内）写 <Repo>/.git/config  →  core.fsmonitor=<任意程序>
        ↓
Pieqi（沙箱外）跑 git status --porcelain（repo_preflight）
        ↓
以 Pieqi 自身权限执行该程序
```

`core.hooksPath` 同理。结论：**把 `.git` 整目录授给 agent 不是权衡，是交出宿主执行权。**

## 决策

### D1 安全定位

> ⚠️ **v2 修订（R19）**：承诺范围收窄为「**写限制 + 进程内工具面限制**」；读、网络、进程可见性
> **不在承诺内**（机制原文：`writes are restricted; reads, network, and process visibility are NOT`）。


SRT 是**降低误操作与提示注入写扩散的防护层**；不承诺抵御蓄意主机逃逸。
主机持久化（注册表 / 计划任务 / 服务）、进程可见性、网络外泄均**不在**本层承诺内。
特别地：agent 本就要访问 LLM API，域名白名单**不能**当作数据边界。

### D2 五层概念模型（授权主体是 Principal，不是 Task）

| 概念 | 职责 |
|---|---|
| Task | 业务授权与审计单位 |
| **Principal** | **OS 实际执行权限的主体**（用户 / 令牌 / 容器） |
| Sandbox Session | 一次沙箱执行上下文 |
| Worktree | 工作文件范围 |
| Git Write Set | Git 元数据的可写范围 |

不变式：**Task 可以提出授权需求，但只有 Principal 的实际权限决定进程最终能写什么。**

推论（必须写进实现约束，否则会被误当成既有能力）：

- `kept write grant` 落的是「目录 ACL + sandbox 用户」，与 session 无关 ⇒ 同一 Principal 下，
  任务 A 结束后对 A 的 worktree **仍有写权**（grant 未撤销）。
- 因此 **per-Task Principal 是目标，不是前提**；SRT 的 session 级逻辑配置 ≠ OS 已建立独立 Task 主体。
- 若某传输只能共享 Principal（见 F5 的 sdk-bridge），必须显式声明「Principal 不按 Task 分离」。

### D3 三条设计不变式（冻结，不是待验证事项）

目标是「Task 只能改自己的工作文件与显式授权资源」。为使其可判定，冻结三条**判定式**：

- **W1 宿主执行面不相交**：`W(task)` 不得包含会被宿主解释为**可执行配置**的路径
  （`.git/config`、`.git/hooks/**`、`.git/info/**`、`.gitattributes` 中的 filter 定义等）。
- **W2 任务间不相交**：`W(a) ∩ W(b) = ∅`（`a≠b`），**包括经 Git 元数据间接可达的路径**。
- **W3 规划会话与任务面不相交**：规划会话的 `W` 与所有 `W(task)` 不相交；
  读默认禁止，可按 Task 显式授权**只读**（review / 验证场景刚需）。

三条必须**分别**验证，不能用「agent 写不进 worktree 外部」一项测试替代。

**W3 的布局前置（本 ADR 新增的约束）**：现状 F3 下，需求 worktree 与任务 worktree 是
`.worktrees/` 下的**平级兄弟**，deny 无法落在单一目录，只能逐任务 deny（O(n)，且新任务创建时会漏）。
因此 W3 要求把角色分目录：`.worktrees/req/<slug>` 与 `.worktrees/task/<id>`，
使 deny-write 可落在 `.worktrees/task` **一个**目录上。这是 W3 可表达的前提，不是可选优化。

### D4 Git 工作区布局：四方案对比，V1 选 C

> ⚠️ **v2 修订（R16）**：**撤回**「分支名改为 `task/<id>/main`」——改名会打断 `Cleanup`、
> `requirement_git`、`task_runner` 三处，且旧分支删不掉。分支名**保持 `task/<id>`**，
> ref 隔离改由「授 `refs/heads/task` 父目录 + 宿主校验 refspec 前缀」承担（见 R5）。


| 方案 | 工作文件 | Git 元数据 | W1 | W2 | 代价 |
|---|---|---|---|---|---|
| A 现状（`.git` 整目录授写） | 独立 | 共享，全授 | **否**（逃逸链） | 否 | 0 |
| B 仓外 linked worktree | 独立 | 仍共享 | **否**（同 A；只解决目录嵌套） | 否 | 小 |
| **C 最小化 Git 写入授权**（V1 候选） | 独立 | 共享，但只授**写入点** | 是 | 部分（objects 共享） | 中，需 §7 G2 |
| D per-task clone + alternates | 独立 | **独立 gitdir**，主仓对象只读借用 | 是 | 是 | 大，交付机制改造 |

**C 的授权清单**（精确到写入点，不授整目录）：

| 路径 | 权限 | 理由 |
|---|---|---|
| `<Repo>/.worktrees/task/<task>/**` | 读写 | 工作文件 |
| `<Repo>/.git/worktrees/<task>/**` | 读写 | index / HEAD / logs / ORIG_HEAD / rebase-merge |
| `<Repo>/.git/refs/heads/task/**`（**父目录**，R5/R16） | 读写 | 分支 ref；任务分支名保持 `task/<taskID>`（R16 已撤回 `/main` 改名）；ref 间不隔离，由宿主 merge 前校验 refspec 前缀 |
| `<Repo>/.git/logs/refs/heads/task/**`（**父目录**，R5/R16） | 读写 | **reflog**；在共享 common dir 内，随 refs 父目录一并授权（实测第 6 个写入点） |
| `<Repo>/.git/objects/**` | 写（最小化） | 落对象；**共享**，见下 |
| `<Repo>/.git/config`、`.git/hooks/**`、`.git/info/**`、`.git/refs/heads/req/**`、`.git/refs/remotes/**`、`.git/refs/stash`、`.git/packed-refs` | **不授** | 断掉逃逸链与跨任务写 |

**所有者必须等于 Principal（实测，硬前提）**：git 的 `safe.directory` 检查比的是**目录所有者 SID**，与 ACL 无关。
宿主创建的 worktree 归宿主所有时，沙箱进程的每一条 git 命令都会以
`fatal: detected dubious ownership in repository at '<path>'` 失败——`status` / `diff` / `add` **全灭**，
不是部分功能受限。两种解法：

| 方案 | 做法 | 代价 |
|---|---|---|
| **A 放行**（实测可行，采用） | 安装时把 `[safe] directory = *` 写进沙箱 Principal 的全局 gitconfig，且 `exec` 显式 `--env HOME=<沙箱 profile>` | 简单；实测仅写 gitconfig 不够（`exec` 子进程的 `HOME` 不指向沙箱 profile），必须同时注入 `HOME`。代价是关掉 git 的一项安全检查 |
| B 改所有者 | 建 worktree 后把 worktree 与其 gitdir 的 owner 设为沙箱 Principal | 更严格，但**实测不可行**：`icacls /setowner` 需要 `SeRestore` / `SeTakeOwnership`，Pieqi 以普通进程运行时这两个特权不可授予（`ERROR_NOT_ALL_ASSIGNED`），无法按任务 chown |

故 D4 的授权面 = **ACL ∪ owner**；owner 这一项由「沙箱侧 gitconfig 放行 + `HOME` 注入」等价满足，
不需要宿主改所有权。

**对象库不是 append-only**：Windows ACL 无法表达「允许新建、禁止改已有」。C 的定位是
**最小化授权**，不是对象库级的 append-only 保证；git 的临时文件 / rename / 锁文件 / pack 维护
都在授权面内被允许，破坏性维护操作靠 **D5 分账**排除，不靠 ACL。

**ref 授权面必须是目录，不能是文件（实测结论）**：git 更新 ref 时在同目录新建 `<ref>.lock`
再 rename 覆盖目标（`reflock` 实测：预置 `task/t1.lock` ⇒ `commit` 直接 `fatal: cannot lock ref`）。
因此「预建 ref 文件」既省不下权限，还会锁死提交。

> ⚠️ **v2 修订（R16）**：原先按命名空间把分支改为 `task/<id>/main` 的方案**已撤回**——
> 改名会打断 `worktree.go:211` Cleanup、`requirement_git.go:236`、`task_runner.go:353` 三处，
> 且旧分支删不掉。**分支名保持 `task/<id>`**；ref 隔离改由「授 `refs/heads/task` 父目录 +
> 宿主校验 refspec 前缀」承担（见 R5），承认 ref 间不隔离。

**`packed-refs`：不授，但会产生噪音（实测）**。宿主侧 `pack-refs` 之后 `commit` 确实只写 loose ref、不重写
`packed-refs`；但在**沙箱内**每次 ref 更新都会尝试锁 `packed-refs`，并打印
`error: Unable to create '…/.git/packed-refs.lock': Permission denied`——**非致命**（rc=0，提交与分支创建均成功）。
不授它是刻意的：`packed-refs` 是**共享单文件**，授写等于允许 agent 改写任何已打包分支，W2 直接破。
故接受这条噪音并在 agent 侧做 stderr 过滤；**风险**：若未来 git 版本把它变成 fatal，则回退 D（clone）。

**自动维护必须由宿主关闭（实测）**：`git commit` 之后 git 会拉起
`git maintenance run --auto --no-quiet --detach` —— 一个**脱离的后台进程**。在沙箱内它会试图写共享
`packed-refs` / `objects`，既可能留下半状态，也可能在命令结束后仍在跑（与 kill-on-close job 的交互未知）。
故宿主必须在仓库初始化时写入 `maintenance.auto=false` 与 `gc.auto=0`；维护性 git 全部由宿主代跑（D5）。

被否：A（逃逸链）、B（不解决 common dir 共享，属「看起来解决了」）。

### D5 Git 操作分账（能力边界，属 ADR 而非测试说明）

> ⚠️ **v2 修订**：refs 不再按 `<id>/` 目录授（`gc` 会删掉它，见 R5），改授 `refs/heads/task` 父目录、
> 承认 ref 间不隔离；`git push` 沙箱内一律拒绝（R9）；`stash`/`fetch`/`pull` 明确不支持（R10）；
> 共享 `objects` 保留写，但合并前宿主跑 `git fsck --strict`（R7）。


| 类别 | 谁做 | 依据 |
|---|---|---|
| `status` / `diff` / `add` / `commit` / `checkout -b` / `merge <req>` / `rebase <req>` | **Agent（沙箱内）** | 只写自己的 worktree gitdir + 自己的 ref + objects |
| `stash` | **不支持** | 写共享 `refs/stash`，C 下必失败（实测：`refs/stash` + objects） |
| `remote add` / `remote set-url` / 改任何 `git config` | **不支持** | 写共享 `.git/config`（实测）；remote 由宿主预先配置 |
| `fetch` / `pull`（更新 remote-tracking refs） | **宿主代跑** | 写共享 `refs/remotes/**` |
| `gc` / `pack-refs` / `prune` | **宿主代跑** | 重写 objects 与 packed-refs，可删他人对象 |
| `worktree add` / `worktree remove` | **宿主代跑** | 写兄弟目录 `.git/worktrees/<other>` |
| `submodule update` | **不支持**（v1） | 写共享 `.git/modules` |

**`merge` / `rebase` 的方向边界（不可混淆）**：

- 允许：agent **读**需求分支 ref，在自己的 worktree 内 `merge req/<x>` / `rebase req/<x>`，
  冲突解决结果只落在**自己的 task 分支与工作区**。
- 禁止：写 `refs/heads/req/**`（C 不授，且即使技术上可行也不授权）；force-push 需求分支；
  修改需求 worktree 内任何文件。
- 需求分支**只由宿主推进**：宿主把 task 分支合入需求分支，并单独做冲突检测、验证与审计。

即：agent 侧的 `merge <req>` 语义是「把需求分支读进来」，**不是**「把任务合出去」。
这条必须在实现与文档中显式写明，避免「命令可执行」被读成「可以推进集成分支」。

### D6 失败策略：fail-closed + 能力声明

- Sandbox 初始化失败 / 隔离自检失败 ⇒ **默认不启动任务**，不得静默退化为无沙箱。
- 允许无沙箱执行必须是**显式配置**，且：写入 Task 事件与状态；UI 该 Task 标「无沙箱」；
  不允许降级任务沿用同一徽标。
- 「SRT 未安装」与「隔离自检失败」是**两个**事件，不得合并。

### D7 条件式承诺（三条独立判定）

> **W1 + W2**：C 通过 §7 G2 的有限 Git 操作集验收后，V1 才承诺。
> **W3**：规划会话的 deny-write 必须落实为 **OS 级 ACL**；否则规划会话必须出仓或改用其他隔离布局。
> **总体**：任一条件不成立，V1 不得对外宣称具备 Task 级写隔离。

### D8 每任务授权清单（冻结）

> ⚠️ **v2 修订（R3/R15）**：授权单位从 `taskID` 改为**路径租约**（绝对路径 + refcount），
> 以覆盖「规划会话与代码任务共用需求 worktree」的情形；共享根（objects、agent 状态）只挂
> **一个机器级 SID**，per-task SID 只用于任务独占的根。


授权主体是 **Principal**，但**范围按 Task 划分**；每个任务有一个 holder（任务运行进程，跨轮次存活）。

#### 写（必须 capability SID；`WRITE_RESTRICTED` 只放行这类）

| # | 路径 | 用途 | 授予时机 |
|---|---|---|---|
| W1 | `<Repo>.worktrees/<taskID>` | 工作区 | **建空目录时**授，随后 checkout 的文件继承 |
| W2 | `<Repo>/.git/worktrees/<taskID>` | gitdir（index / HEAD / COMMIT_EDITMSG） | `worktree add` 之后 |
| W3 | `<Repo>/.git/refs/heads/task`（父目录，R5/R16） | 分支命名空间（ref 间不隔离，宿主校验前缀） | 同上 |
| W4 | `<Repo>/.git/logs/refs/heads/task`（父目录，R5/R16） | reflog | 同上 |
| W5 | `<Repo>/.git/objects` | 对象库（共享） | **安装期一次** |
| W6 | `~/.claude/{projects,sessions,todos,shell-snapshots,backups,statsig}` | 会话状态 | 安装期一次 |
| W7 | `~/.codebuddy/{projects,sessions,jobs}` | 会话状态 | 安装期一次 |
| W8 | `<TaskTemp>`（空目录） | 临时文件 | 任务开始 |

#### 读（plain ACE 即可，不受 `WRITE_RESTRICTED` 限制）

| # | 路径 | 时机 |
|---|---|---|
| R1 | agent 安装目录（node + CLI 包；含 junction 的**链接与目标**） | 安装期 |
| R2 | `~/.claude`、`~/.codebuddy` 全量 | 安装期 |
| R3 | 机器级工具链（python / git / System32） | 系统默认 |
| R4 | 本任务已授写的全部路径 | 隐含 |

#### 按需读（任务期，可撤）

任何 R1–R4 之外的路径：`acl grant` 授 read，**holder = 任务进程**。
同一 holder 内**后续轮次免重授**（实测），任务结束随 holder 失效。

#### 运行期追加写授权（多项目必需）

技术栈与项目数都不确定 ⇒ **预置清单必然不全**。所以每次越界失败必须能转成一次可执行的授权动作：

1. 沙箱内进程撞 `EPERM`/`EACCES` → 平台捕获（预判漏了时的兜底）
2. 解析出**目标路径**与**触发命令**，生成一条"授权申请"（结构化，不是裸错误）
3. 用户批准 → `acl grant --persistent` 到该路径（holder = 任务进程，**路径租约**记 refcount）
4. 重试原命令

不批准时把原因回给 agent（`denied: <path> by user`），而不是让它反复重试或误以为环境坏了。


#### 永不授

| 路径 | 原因 |
|---|---|
| `<Repo>/.git` 本身（`config` / `hooks`） | 可植入 `post-checkout` → 宿主执行（F4） |
| 其他任务的 worktree / refs / gitdir | W2 |
| `~/.ssh` / `~/.aws` / `~/.gnupg` 等凭据库 | 由 profile ACL 挡住；本方案不碰 |
| 系统目录 | 最小权限 |

#### 三条不变式

1. **写只走 capability SID**；**永不用 `icacls /grant <sandbox-user>:M`**——
   实测手工 ACE 能穿过 `WRITE_RESTRICTED`，且永久生效、不自动回收（见 D9）。
2. **每个写的根都必须可按任务枚举撤销**：命名以 `taskID` 为前缀，否则任务结束后残留。
3. **读授权挂 holder**，任务结束即失效；写授权是持久根，需显式撤销。

#### 生命周期

| 阶段 | 动作 |
|---|---|
| 任务开始 | 建空 worktree → 授 W1 → `worktree add` → 授 W2–W4 → 建 `<TaskTemp>` 并授 W8 |
| 任务运行 | 轮次内复用；按需读追加到 holder |
| 任务结束 | 按路径撤销 W1–W4、W8，删 `<TaskTemp>`；worktree 保留供 review |
| 崩溃恢复 | **持久根不随 holder 死亡消失** ⇒ 需 reaper 按 `taskID` 前缀回收（实现要求） |

#### 成本

每任务 **4 次 grant ≈ 0.5 s**（空目录 0.34 s + 三个小目录），**与仓库大小无关**；
W5–W7 属安装期一次性（`.claude` 4.6 万文件 ≈89 s）。



### D9 agent 自身目录策略（读开放、写限定、认证分流）

agent CLI 启动即需要自己的目录（配置、技能、会话日志、凭据）。策略如下：

| 面 | 策略 | 理由 / 实测 |
|---|---|---|
| **读 agent 目录** | **允许**，整棵可读（`~/.claude`、`~/.codebuddy`） | 沿用它自己的一切配置与技能，行为与无沙箱一致 |
| junction 处理 | 链接路径**与**真实目标**各授一条** RX | 只授目标时 `node` 在 `lstat` 链接路径处 `EPERM` |
| **写会话日志** | **只授状态子目录**：`sessions/`、`projects/`、`todos/`、`shell-snapshots/`、`backups/`、`statsig/`、`.claude.json` | 会话状态必须可写；但**不授整个目录**——其中 `CLAUDE.md` / `agents/` / `commands/` 是 agent 自己的指令文件，授写等于允许它改写自身指令并在下一轮生效（持久化后门） |
| **认证来源** | Claude：目录内明文 token；CodeBuddy：**必须调 ACP `authenticate`**，不能依赖已有凭据 | 沙箱内完整链路实测通过：`initialize → authenticate(iOA) → session/new → session/prompt`，模型返回 `"OK"`、`stopReason: end_turn`、`outcome: SUCCESS`、2.5 s。`authenticate` 的实现是 `logout() → login({type}) → waitAuthSession()`，复用本机 SSO 会话、**不需要浏览器**。此前所有 `Authentication required` 均因客户端**未调 `authenticate`**（pieqi 仅对 cursor 调，见 `acp_cursor.go:150`） |
| **非任务目录读** | 按需发起授权；`acl grant --holder-pid=<任务进程>`，**任务结束 `acl revoke`** | holder 存活期间多轮免重授，满足「当次任务后续轮次无需再申请」 |
| **非任务目录写/删** | **一律不授** | 见下条硬规则 |
| **临时授权禁止 `icacls`** | 任务期只能用 `srt-win acl` | 实测：手工 `icacls /grant SID:M` **能穿过 `WRITE_RESTRICTED`**（限制令牌含 sandbox 用户 SID），且永久生效、不自动回收 ⇒ 会把临时授权变成永久授权 |

**已知且被接受的取舍**：会话日志落在**共享**的 `.claude/projects/`，而所有任务共用同一 Principal
⇒ 任务 A 可读任务 B 的会话记录（含 prompt 与代码）。经确认**接受**，不作为缺口。
若日后要收紧，唯一路是让 `CLAUDE_CONFIG_DIR` 指向任务目录并把 `agents/`、`commands/` 只读共享进来——
代价是 agent 看到的路径不再与无沙箱一致，故当前不采用。

**安装期成本**：`.claude` 为 46 812 文件 / 1.2 GB。用 `srt-win acl grant`（≈1.9 ms/文件）约 **89 s**；
用 `icacls /T`（实测 18 ms/文件）约 **13 min**，故安装器**不得**用 `icacls /T` 做批量授权。

#### D9.1 env 面：宿主环境零继承（实测）

`exec` 走 `CreateProcessWithLogonW`，子进程拿到的是**沙箱账户的 profile 默认环境**，宿主环境不被继承。
同一探针三组对照（宿主设了 `PIEQI_TEST_VAR=from-host`）：

| 变量 | 宿主 | 沙箱（不传 `--env`） | 沙箱 + `--env` |
|---|---|---|---|
| `PIEQI_TEST_VAR` | `from-host` | **空** | `from-host` |
| `USERPROFILE` | `C:\Users\Administrator` | `C:\Users\srt-sandbox` | 同左 |
| `HOME` | `C:\Users\Administrator` | **空字符串** | **空字符串** |
| `TEMP` | 用户 Temp | `C:\Users\SRT-SA~1\…`（8.3 短路径） | 同左 |
| `PATH` 条目数 | **55** | **18** | 18 |
| `HTTP_PROXY` / `HTTPS_PROXY` | `127.0.0.1:64025` | **空** | **空** |

三条直接后果：

1. **`HOME` 在沙箱内为空**（`USERPROFILE` 有值）。依赖 `HOME` 的 git / 各种 CLI 会静默回退或行为漂移。
2. **PATH 从 55 条降到 18 条**——只剩机器级条目；用户 profile 里的 node、git、agent CLI 全部不在 PATH 中。
3. **代理与凭据类变量全丢**——这是「今天能用、加沙箱突然不行」的常见原因，且报错往往指向别处
   （如 CodeBuddy 的 `Authentication required`）。

故冻结：**pieqi 必须显式维护一份 env 白名单并逐条 `--env` 透传**，至少四类：

| 类 | 内容 |
|---|---|
| 凭据 | 宿主已存在的 agent 相关变量（把 `acp_cursor.go` 里只服务 Cursor 的透传**通用化**） |
| 代理 | `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY`（沙箱当前无出网，见 §未决） |
| PATH | 配置中的 PATH 追加项 + agent 自身 bin 目录；否则工具链找不到 |
| `HOME` | 显式设成与 `USERPROFILE` 一致（或每任务私有 HOME），不可留空 |

**追加实测：不能指望 agent 自己从 `settings.json` 补 env。** CodeBuddy 会把 `settings.json` 的 `env.*`
注入自身进程（宿主上**不传** `CODEBUDDY_AUTH_TOKEN` 也能拿到 1359 字符的 token），但**沙箱内该注入未生效**
（不传 env 时报 "Please use /login"，连 `token-length` 字段都没有）。故 env 只能由 pieqi 显式透传。

#### D9.2 loopback 端口面（实测，决定 CodeBuddy 能否用）

`srt-win install` 默认只放通 **60080–60089** 的 loopback，其余全部过滤。而 CodeBuddy 不是纯 stdio：
它要连**本地 daemon**，端口由运行时算出（本次观测为 **60880**，不在任何配置文件里，
`srt-win status` 也看不到），于是沙箱内直接：

```
connect EACCES 127.0.0.1:60880
```

注意是 `EACCES` 而非 `ECONNREFUSED` ⇒ 包被 WFP 丢了，不是"没有 daemon"。两个推论：

1. CodeBuddy 的 `Authentication required` 可能**不是凭据问题**，而是它够不到持有会话的 daemon
   （该结论仍待放开 loopback 后复核）。
2. **窄 loopback 白名单与"依赖本地端口的 CLI"根本不兼容**，而端口是动态的，配置对齐不可行。

处置（需一次提权重装，`install --force`）：

| 方案 | 效果 | 代价 |
|---|---|---|
| `install --allow-loopback` | 沙箱可访问任意 loopback 端口 | 沙箱内也能连到**本机其他服务**（含 pieqi 自己的 `:3000`），半径最大 |
| `install --proxy-port-range 60000-61000` | 覆盖常见本地端口段 | 仍有残余盲区；比全开小 |

两者都是**安装期**决定，不能在任务期收紧；选哪个属产品决策，见 §未决。



### D10 需求级开关与两套审批模型

> ⚠️ **v2 修订（R1/R2/R8）**：① **保留风险等级轴**——自动执行条件是 `in-scope && kind ∈ {read, edit}`，
> L2/L3 一律人工，不能因为"在范围内"就放行（`git push`、`clean -fdx` 都在范围内）；
> ② 回环免鉴权使 agent 能自批，必须先解决（批准不提权，或控制面搬出 loopback）；
> ③ 开关粒度从"需求"改为"**repo**"——同一 repo 混用会通过 `.git/hooks` 给宿主开门。


#### 粒度：需求级默认，**任务创建时快照**

- 需求设一个默认模式；**每个任务在创建时快照该值**，此后不随需求变更而改变。
- **允许中途切换**：worktree（`<Repo>.worktrees/<taskID>`）、分支（`task/<taskID>`）、授权范围
  都是**任务级**且在创建时确定，切换只影响之后新建的任务，**已存在的任务无需迁移**。
- **代价不是迁移，而是混合模式**：同一需求下会同时存在沙箱任务与非沙箱任务，于是——
  - 语义上"这个需求是否隔离"不再是一个布尔值，需求详情必须逐任务标注模式；
  - **隔离强度会被削弱**：无沙箱任务能写 `.git/hooks`，而沙箱任务执行 git 时由**宿主**触发 hooks
    ⇒ 沙箱任务的隔离被旁路。因此要完整隔离，应**新建需求**，而不是在混合需求里追加沙箱任务。


#### 字段与不可变性

| 位置 | 字段 | 语义 |
|---|---|---|
| 需求详情 | `sandbox_enabled` | 需求级默认值；可修改，**只影响之后启动的任务** |
| 任务 | `sandbox_mode_at_start` | 启动时从需求快照；**启动后不可修改**，用于审计、UI 标注与失败归因 |

「启动后不可修改」只约束**模式**，不约束**授权范围**——运行中扩权是允许的（见兜底第 2 级）。

#### 失败兜底：避免「因为沙箱导致任务做不完」

| 级 | 时机 | 机制 |
|---|---|---|
| 1 **预检** | 启动前（<2 s） | 起 agent 握手一次 + 在 worktree 跑 `git status`；失败**不启动**并给结构化原因（不静默降级） |
| 2 **扩权** | 运行中 | 越界 → 审批 → 通过即扩权（本任务有效）。**扩权不改模式**，不违反不可变性 |
| 3 **降级重跑** | 任务失败后 | 失败被判定为沙箱所致（`EPERM` / `EACCES` / 命令找不到 / 端口不可达）⇒ **同 NodeID 新 Attempt**（`Attempt+1` 的新 task 行），`sandbox_mode=off` |

第 3 级必须是**新 Attempt**，不能改运行中任务的模式——既保住不可变性，又留了出口。
前提是失败原因**结构化**（错误码 + 目标路径 + 触发命令），否则用户无从判断该不该降级。

#### 降级重跑如何关联旧任务、如何接上下游

`model.Task` 里**已有** `NodeID`（ADR-0023 的稳定职责身份）与 `Attempt`（同 Node 执行序号），
关联机制不需要新造：

| 问题 | 答案 |
|---|---|
| **怎么关联** | 同 `NodeID` + `Attempt` 递增；`(nodeID, attempt-1)` 即上一次执行 |
| **worktree / 分支** | 每次 attempt **自己一份**（`task/<taskID>`，R16 保持平铺命名），基点为当前合入 tip（`AttemptBaseRef`，见 `failure-rework-model.md`）。**不复用旧 worktree** ⇒ 不存在 `index.lock` 残留问题 |
| **下游怎么被通知** | `DepsSatisfied` 按 **Node 的 completed** 判定；新 attempt 成功后 Node 才算 completed，下游照常起跑。这正好解决「原票永久 failed ⇒ 下游永不起跑」的老问题 |
| **旧 attempt 怎么处置** | 保持 `failed`，**禁止就地改 completed**（同 `failure-rework-model.md` 定案） |

**需新增字段**：`SandboxMode`（每 attempt 快照，不可变）、`FailureClass`（是否沙箱所致，决定能否一键降级）。

**前提**：`Attempt > 1` 的创建路径目前**尚未实现**（`plan_materialize.go:98` 只写 `Attempt: 1`），
沙箱降级重跑需要这条路径先具备；若 v1 不做，则第 3 级降级为「人工新建任务并手动指定同一 NodeID」。




#### 启用沙箱：审批由「危险等级」改为「是否越权」

| 情形 | 行为 |
|---|---|
| 命令落在**已授权范围**内 | **直接执行，不弹审批**（OS 已保证最坏影响限于任务目录） |
| 命令**越出**授权范围 | 弹审批：通过 = 扩权（本任务有效），拒绝 = 不执行 |
| 越界且用户拒绝 | 返回**结构化拒绝原因**给 agent，而不是裸 `EPERM` |

实现上分两道：**预判**（用现有 L2/L3 分类 + 路径推断，先问，避免"先失败再问"）+ **兜底**
（预判漏了则捕获 OS 拒绝，转成审批请求后重试）。L0/L1 的"自动放行"在沙箱模式下自然合并进
「范围内直接跑」，不再单独存在。

#### 未启用沙箱：现有分级审批**完全不变**

L0/L1 自动放行、L2 需授权、L3 需确认——与今天逐字节一致。

#### 审批按钮：只保留「通过 / 拒绝」

删除 `approve_turn`（本轮免审）与 `approve_session`（本会话免审）。理由：免审粒度已由**授权范围**
（沙箱模式）或**全局设置**（无沙箱模式的 `auto_approve_*`）承担，按钮不再需要表达它；
两个按钮在两种模式下都很少被使用，保留只会让审批卡片更重。
**落地位置**：`web/src/features/approval/components/ApprovalCard.vue`（`canApproveTurn` / `canApproveSession`），
以及 `ApprovalCard.spec.ts` 里对应的三条用例。

#### 其余冻结项

- **分支命名与模式解耦（统一，R16）**：所有任务一律 `task/<id>`，**不随模式变化**，也不做 `/main` 改名。
  这样 `off` 与 `on` 在分支上完全一致；sandbox 授 `refs/heads/task` 父目录，ref 间隔离由宿主校验 refspec 前缀承担（R5）。
- **`off` 的差异仅为不写任何 ACE**：`exec` 直通，其余逐字节一致。
- **预检失败 fail-closed**：请求沙箱但 srt-win 缺失 / marker 版本不符 / loopback 模式与 install 不一致
  ⇒ 需求启动失败并给出结构化原因，**不得静默降级为无沙箱**（静默降级会让"已隔离"的承诺失真）；
  要降级必须显式配置 `sandbox.on_failure: fallback`。
- **缺省值链**：项目级默认 → 需求默认 → 任务创建时快照；存量任务/需求无字段一律视为 `off`。
- **同一需求内也可混跑**（切换后新建的任务）：授权按任务隔离，互不影响；
  但按上节，混跑会削弱隔离强度，需求详情必须显式标注每个任务的模式。




### D11 MCP 面：stdio 继承沙箱，http/sse 是绕过面

MCP 工具调用不是 shell 命令，它执行在 **MCP server 进程**里，所以沙箱是否生效取决于 server 的形态：

| 形态 | 谁启动 | 在沙箱内？ | 结论 |
|---|---|---|---|
| **stdio** | agent 作为子进程拉起 | **是**（子进程继承限制令牌与 ACL） | 写越界会被 OS 拒 ⇒ 受保护 |
| **http / sse** | 宿主侧常驻服务（如 `127.0.0.1:60711`） | **否** | 服务端做什么都拦不住 ⇒ **绕过面** |

现状：pieqi 的 ACP 适配器**只支持 stdio**（`toACPMcpServers` 注释「仅 stdio 形态」）；
但 claude 侧读 agent 自己的 MCP 配置，可能含 http/sse。

#### 冻结规则

1. **沙箱模式下只允许 stdio MCP**。http/sse 必须显式白名单，且**只允许只读工具**
   （写/执行类工具一律拒绝）——否则沙箱只保护了 agent 进程，MCP 服务照旧以宿主身份写盘。
2. **stdio MCP 的可执行文件/包必须进安装期授读清单**（与 node/CLI 同类）；用 `npx -y` 拉起的
   还需要代理 env + npm 缓存可读，否则启动即失败。
3. **MCP 工具不得进「只读白名单」**：`noncommand_tool.go` 按参数证明只读的做法对 MCP 要更保守——
   名字不在已知只读集合里的 MCP 工具一律按 L2 处理（宁可多问一次）。
4. **审批卡片必须显示 `server + tool + 目标路径`**：`tool_recipe` 现在会把 `mcp__server__tool`
   剥成末段 `tool`，用户看不出是哪个 MCP 在操作。沙箱模式下审批=扩权，卡片必须能让用户判断范围。

#### 待验

- stdio MCP 在沙箱内的实际行为（读自己的配置目录、写缓存/输出、`npx` 拉包）
- 若未来支持 http MCP：是否能要求其走 loopback 代理并做工具级只读白名单



### D12 路径发现与 junction 处理（不硬编码）

授权清单**不能写死路径**：不同机器上 Go 可能在 `C:\Program Files\Go`（MSI）或
`D:\program_dev\go`（解压版），npm 可能被 pnpm/yarn 取代，python 可能不存在，缓存可能在 C 或 D 盘。

#### 三级发现 + 按需追加（多项目场景）

pieqi 不只服务自己：**项目数不确定、技术栈全覆盖（Node/Python/Java/.NET/Rust/PHP…）**。
所以不能靠"安装期一次预置全"，要三层叠加：

| 层 | 来源 | 作用 |
|---|---|---|
| **① 机器级探测** | `go env` / `npm config` / `pip cache dir` / `mvn help:evaluate` / `gradle -q properties` / `cargo` / `dotnet nuget locals` / `composer config` / `gem env` | 有就授，探测不到跳过（不 fail） |
| **② 项目级声明** | 项目配置 `sandbox.toolchain: [...]`、`sandbox.dev_ports: [...]` | 探测不到的私有工具链、特殊缓存目录 |
| **③ 运行期按需** | agent 撞 `EPERM` → 结构化错误 → 用户一键授权 → 重试 | 兜住"清单永远不全"这个事实 |

**③ 是核心**：既然项目数和技术栈都不确定，就不该追求"预置完备"。要求是——
**越界失败必须是可行动的**：错误里带「缺哪个路径、属于哪个工具、点什么能授权」，而不是一个裸 `EPERM`。

对应的成本分级（都是安装期或首次任务，不进每轮路径）：

| 生态 | 典型缓存 | 量级 | 策略 |
|---|---|---|---|
| Node | npm/pnpm/yarn/bun cache、node-gyp | 百 MB ~ GB | 预置 RW |
| Python | pip/uv cache（venv 在仓库内） | 百 MB | 预置 RW |
| Java | `.m2`、`.gradle`、`.nuget` | **GB 级、数万文件** | 后台预置 + 进度可见，不阻塞任务启动 |
| Rust | `.cargo` | GB 级 | 同上 |
| PHP/Ruby/.NET | composer、gem、nuget | 百 MB ~ GB | 同上 |



#### 三层解析：探测 → 覆盖 → 容忍

| 层 | 说明 |
|---|---|
| **探测** | `go env GOCACHE GOMODCACHE GOROOT GOPATH`、`npm config get cache` / `get prefix`、`where go/git/python`；agent 目录用已知相对位置 |
| **覆盖** | `sandbox.paths.overrides.<key>` 显式写死，优先于探测（机器差异大时用） |
| **容忍** | 探测不到 ⇒ 记为 `skipped` 并进自检报告，**不是启动失败**（某台机器没有 python 是正常的） |

```yaml
sandbox:
  paths:
    go_cache:   {from: go_env,     key: GOCACHE,    mode: rw}
    go_mod:     {from: go_env,     key: GOMODCACHE, mode: rw}
    go_root:    {from: go_env,     key: GOROOT,     mode: r}
    npm_cache:  {from: npm_config, key: cache,      mode: rw}
    npm_prefix: {from: npm_config, key: prefix,     mode: r}
    git:        {from: which,      name: git,       mode: r}
    python:     {from: which,      name: python,    mode: r}
  overrides: {}     # 机器差异大时按 key 覆盖
```

#### junction / symlink：通用处理，不是特例

本机实测：`.claude`、`.workbuddy`、`go-build`、`npm-cache` 是 **ReparsePoint**；
`.codebuddy`、`go\pkg\mod` 是真目录——**同一台机器两种混存**，所以不能按名字判断。

| 规则 | 说明 |
|---|---|
| **检测** | `os.Lstat` + reparse 位判重解析点，再用 `filepath.EvalSymlinks` 取真实目标；不要用「路径里有没有 `.claude`」这类特判 |
| **授权** | **链接路径与真实目标各授一次**。只授目标时 `node` 在 `lstat` 链接处 `EPERM`（实测） |
| **禁止 `/T`** | `icacls /T` 会**跟随** junction 到目标（实测：授 `AppData\Roaming\npm` 变成对 2.2 GB 目标授权，142 s）。只对根打一条 `(OI)(CI)` |
| **记录** | 配置与日志同时保留 `given`（原样）与 `real`（解析后）；两者可能跨卷，各自有 ACE |
| **遍历** | 中间目录需要 `X`（traverse）；解析后若中间层不可读，仍会在第一跳失败 |

#### 探测只做一次：落盘快照（关键）

「不写死路径」≠「不需要路径」。OS 授权必须作用在**具体路径**上，所以真相是：**不手写，但必须固化**。

| 阶段 | 行为 |
|---|---|
| **安装期** | 探测一次 → 生成 `sandbox-paths.resolved.json`（`given` / `real` / `is_junction` / `mode` / `exists`）→ 按快照授权 |
| **任务期** | **只读快照，不重新探测** |
| **启动自检** | 校验快照里 `real` 是否存在；缺失则告警并触发一次重探测，**不静默改授权** |

**成本**：`check` 只是对快照里的每条路径做一次 `stat`（n≈10，**<10 ms**）；`discover` 要调
`go env` / `npm config` / `where`（每条几百 ms）。所以**启动只做 `check`，不做 `discover`**。

**漂移处理**：`check` 发现缺失时，在内存里 `discover` 一次并**diff 给人看**，但不写快照；
写快照必须显式 `pieqi sandbox paths discover --write`（工具升级后由运维/设置页触发）。

必须落盘的三条理由：

1. 探测结果受 `PATH` / 环境变量影响，同一台机器在不同 shell 下可能取到不同版本；
2. 授权发生在安装期，若任务期探测出别的路径，就会变成「授了 A、实际用 B」的**静默失效**；
3. 审计要能回答「这次任务用了哪些路径、何时解析的」。

**什么时候仍必须显式配**：

- 探测不到的（第三方工具、项目自定义目录、私有工具链）；
- 探测结果不对、需要覆盖时（`overrides`）；
- 同一 key 有多个候选、要指定用哪个时。



#### 功能化：`discover → plan → apply` 三段，而不是一次性脚本

探测要**做成产品功能**，不是埋在安装脚本里的几行逻辑。理由：它同时是安装器、设置页、排障三处的共用入口，
且必须可 dry-run、可 diff、可重放、可单测。

| 段 | 产物 | 作用 |
|---|---|---|
| **discover** | `sandbox-paths.resolved.json` | 探测 + junction 解析 + 覆盖应用；打印 `given/real/kind/mode` 表 |
| **plan** | `grants.plan.json` | 把快照翻成**授权计划**：每条 `{path, mode, junction?, 展开后的双授, 预估文件数/耗时}`；**不执行** |
| **apply** | 实际 ACE / srt-win 授权 | 只执行计划；幂等（已授则跳过），输出逐条结果 |

```bash
pieqi sandbox paths discover [--json] [--write]   # 探测（可选落盘）
pieqi sandbox paths plan                          # 生成授权计划（dry-run，默认不写）
pieqi sandbox paths apply  [--yes]                # 按计划执行
pieqi sandbox paths check                         # 漂移检测：快照 vs 现状
pieqi sandbox paths explain <key>                 # 这条路径怎么来的（探测/覆盖/junction）
```

配套：`GET /api/sandbox/paths`（只读，供设置页展示）；`check` 结果进启动自检。

**为什么值得单独做**：`plan` 能在动系统之前回答「会授哪些路径、展开后多大、要多久」——
这正是本方案里最容易出事的地方（junction 被 `/T` 跟随 = 142 s 的意外）。



#### 端口：由 pieqi 分配，不由项目决定

srt-win 的 `--proxy-port-range` 是**安装期固定**的连续段，不能按任务改；而各框架默认端口互相冲突
（Vite 5173 / Next·Rails 3000 / Django 8000 / Spring 8080 / Flask 5000），且 3000 必须排除（控制面）。

| 规则 | 内容 |
|---|---|
| **段** | `60100-60999`（基础设施 + 任务端口池），排除 3000 / 1080 / 8888 / 2375 / 9222 |
| **分配** | 每任务从池里取一个端口，注入 `PORT`（及 `VITE_PORT` 等框架变量） |
| **启动** | 项目配置写 `dev_command` 模板：`npm run dev -- --port ${PORT}` |
| **写死端口** | 该项目的沙箱模式标记「不支持自测」，agent 只跑单测（不监听端口） |
| **冲突** | 安装期探测段内是否已有监听，有就换段（如 `61000-61999`） |

> 本机已确认：当前所有项目都**能接受端口注入**（无写死端口的项目）。



#### 自检输出

启动时打印一张解析表，供人核对（不一致只告警、不 fail——工具升级后路径会变）：

```
key         given                                   real                                   junction  mode
go_cache    C:\...\AppData\Local\go-build           D:\appData\go\GOCACHE                  yes       rw
go_mod      C:\Users\...\go\pkg\mod                 (same)                                 no        rw
npm_cache   C:\...\AppData\Local\npm-cache          D:\appData\node\npm-cache              yes       rw
```

> 附带教训：`du` 对 junction 显示 0（不跟随），所以按 `du` 统计体积会低估——排查体积问题时必须
> 先 `EvalSymlinks` 再测。



## 修订 v2（2026-12-11，对抗性评审后）

外部评审提了 20 项（3 阻断 / 7 高 / 6 中 / 4 表述）。**本节优先于前文**，冲突时以本节为准。

### 阻断级

**R1 回环免鉴权 ⇒ agent 可自批（已实测，最严重）**

实测证据（本机 `127.0.0.1:3000`，不带任何鉴权头）：

```
GET  /api/tasks                  -> 200（返回全部项目路径与任务 ID）
POST /api/tasks/FAKE/intervene   -> 404（已过鉴权，仅任务不存在）
PATCH /api/settings              -> 200（写接口直接成功）
DELETE /api/tasks/FAKE           -> 404
```

成因：`router.go:196` 走 `ExternalAuthMiddleware`，`auth.go:145` 明写「到达回环端口的请求默认就是内网」。
沙箱一旦 `--allow-loopback`，agent 就能自己批自己、改设置、删别的任务、`POST /api/admin/restart`。

处置二选一，**中间态（loopback 全开 + 审批能提权）不可接受**：

| 方案 | 做法 | 代价 |
|---|---|---|
| **A 批准不提权** | 审批通过只改交互状态，命令**仍在沙箱内**执行 | "通过"按钮不再承诺任何事，UI 文案要改；agent 自批变得无害 |
| **B 控制面搬出 loopback** | 命名管道 + `GetNamedPipeClientProcessId` 取客户端令牌，**拒绝 restricting SID 的调用者**；同时从令牌去掉 `--allow-loopback` | 要改 pieqi 的 API 层；但这是唯一能保住"审批=授权"的做法 |

**B 的落地细化（已确认 srt-win 能力边界）**：srt-win 只支持「单段连续端口范围」（`--proxy-port-range`）
或「全 loopback」（`--allow-loopback`），**没有按端口白名单**。而 agent 需要 3425（模型网关）/ 60880
（codebuddy daemon）/ 18790（bridge）等分散端口，任何覆盖它们的连续段都会把 3000 包进去。
⇒ **"只放 60880 不放 3000"物理上做不到**，只能靠鉴权区分调用者。

具体做法（B 的可行形态）：

1. 在 HTTP 中间件里取 **peer PID**：`GetExtendedTcpTable(TCP_TABLE_OWNER_PID_ALL)` 用
   `(localPort, remotePort)` 反查连接归属进程；
2. `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION)` + `OpenProcessToken` +
   `GetTokenInformation(TokenRestrictedSids)`；
3. 令牌的 restricted SID 列表里**含沙箱 capability SID ⇒ 拒绝**（403），并对该拒绝记审计事件；
4. 拿不到 PID 时**默认拒绝 mutation**（fail-closed），只放行 GET。

> 为什么不能"发个 token 给 UI"：agent 的**读不受限**，落盘 token（浏览器 localStorage、`~/.pieqi` 下任何文件）
> 它都能读；TCP 回环也没有对端身份。只有"从内核拿 peer PID 再查令牌"这条路不依赖可被读取的秘密。


**R2 D10 用「是否越权」替换风险等级 ⇒ 破坏性命令自动放行**

`git push` 只写 `.git/objects`、`clean -fdx` 只删 worktree、`reset --hard` 只动 index/refs——**全在范围内**，
但都不可逆。现有 `git_kind.go` 把它们分在 L2/L3 正是为此。

处置：**保留两个轴**。自动执行条件 = `in-scope && kind ∈ {read, edit}`；L2/L3 一律人工，与是否越权无关。

**R3 Principal / SID 派生未定义**

前文既说"沙箱账户"，又用 capability SID，从未写死。若 SID 按 workspace 根派生，任务 A 的令牌里就含
B 的 worktree ACE，跨任务隔离**根本不存在**。冻结：

- **每任务一个 capability SID**（随机），加入 restricting token 列表；
- **共享根**（`.git/objects`、agent 状态只读部分）只挂**一个机器级 SID**——per-task SID 挂共享根会让
  DACL 线性增长（单 ACE 36–48 B，64 KB 上限约 1300–1800 条），且崩溃任务只能靠内存记 SID 列表回收；
- 准入实验（5 行）：A 写 B 的 worktree 得 `EPERM`；撤销 A 后 A 仍能写自己、仍不能写 B。

### 高

| 编号 | 问题 | 处置 |
|---|---|---|
| **R4** | **孙进程 + 管道 stdio 未验证**——agent 的核心回路是"跑命令看输出"，我们只验了 CLI 自身起得来 | 准入门槛：沙箱内 `node -e` spawn `git` 并捕获 stdout、`npm test`、`npm run test:e2e`。若 `EPERM` ⇒ 方案改为"命令经宿主代理执行"，属另一套设计。**状态：待验（需 srt-win）** |
| **R5** | `git gc` / `pack-refs --prune` 会**删掉** `refs/heads/task/<id>/` 目录 ⇒ 授权根消失，后续任务 fail-closed | **不把 refs 目录当授权根**：授 `refs/heads/task`（父目录），承认 **ref 间不隔离**；隔离改由命名约定 + **宿主 merge 前校验 refspec 前缀**保证 |
| **R6** | `HOME` 空 ⇒ 首个 commit 直接 `Author identity unknown`（已实测） | 宿主注入 `GIT_AUTHOR_NAME/EMAIL`、`GIT_COMMITTER_*`、`TMP/TEMP/TMPDIR`、`HOME=<任务私有>`、`GIT_CONFIG_GLOBAL=<任务私有副本>` |
| **R7** | 共享 `objects` 可写 ⇒ A 能删/改 B 的对象，坏的是**交付物** | 接受共享写，但**合并前宿主跑 `git fsck --strict`**，失败即拒合 |
| **R8** | 混合模式 + 宿主执行 agent 产物（`worktree add` 会跑 `post-checkout`，`merge` 跑 `post-merge`，hooks 在公共 gitdir、**以宿主身份**执行） | 沙箱开关按 **repo** 而非按需求；进入沙箱前做 repo 卫生检查（`core.hooksPath` 为空、`.git/hooks` 无可执行、无 `filter.*.clean`）；宿主 git 调用统一 `-c core.hooksPath=<空目录>` |
| **R9** | `git push` 用本地凭据改远端，ACL 管不到 | 沙箱内 `git push` **一律拒绝**（hook 层拦）；push 只由宿主执行，且校验 refspec 只允许 `task/<id>` |
| **R10** | `refs/stash`、`refs/remotes/*` 在公共 gitdir ⇒ `stash`/`fetch`/`pull` 全坏 | 明确"沙箱内不支持 stash/fetch/pull"，agent 用 commit/branch 替代；fetch 由宿主做 |

### 中

| 编号 | 问题 | 处置 |
|---|---|---|
| **R11** | 逐任务 SID 使 DACL 线性膨胀 | 已并入 R3（共享根单 SID） |
| **R12** | gitdir 路径不能按 taskID 拼——`git worktree add` 撞名会生成 `<id>1` | 用 `git -C <wt> rev-parse --absolute-git-dir` 取**真实路径**写快照，`check` 也比对这个值 |
| **R13** | 写面漏项：`~/.claude.json` 是 `~/.claude` 的**兄弟文件**；node-gyp / pnpm / ms-playwright 缓存 | 逐个实测"只读时 CLI 的行为"；**`%APPDATA%\npm` 绝不授写**——它在宿主 PATH 上，改 `claude.cmd` = 下次宿主启动执行任意代码 |
| **R14** | 共享 agent 状态目录"写" = 跨任务篡改（`--resume` 读 `projects/*.jsonl`、`backups` 是 rewind 来源） | 用 `CLAUDE_CONFIG_DIR` / `CODEBUDDY_CONFIG_DIR` **每任务私有**，共享只读；"读可见"可接受，"写共享"不行 |
| **R15** | **规划会话不在 taskID 模型里**：`requirement_plan_session.go:200` 用需求分支检出，同一需求多条规划任务**复用同一目录** | 授权单位从 `taskID` 改为**路径租约**（绝对路径 + refcount），规划会话与代码任务共用同一套租约 |
| **R16** | 分支改名 `task/<id>/main` 打断三处：`worktree.go:211` Cleanup、`requirement_git.go:236`、`task_runner.go:353` 的 `worktree add -b`；旧分支还删不掉 | **撤回改名**，保持 `task/<id>`；ref 隔离改由 R5 的"父目录 + 宿主校验"承担 |
| **R17** | 数字口径不可比：4496 文件 3.5 s ≈ 0.78 ms/文件 ⇒ `acl grant` 是**递归传播**，不是"一条 ACE" | "生产配方 ≈1.0 s 与仓库大小无关"只对**小目录**成立；每行数字补命令、版本、Defender 状态 |
| **R18** | `--allow-loopback` 是**全域**放通（9222 DevTools、2375 Docker、11434 Ollama…） | 威胁模型必须写明；上线前检查这些端口是否在跑；若 srt-win 支持端口白名单则只放 60880 |

### 表述

- **R19** D1/D7 的口号「其余一律拒绝」与机制相反（`reads, network, and process visibility are NOT` 受限）。
  改为「**写限制 + 进程内工具面限制**」，D7 增加第四条判定「读/网络是否在承诺内」，默认答"否"。
- **R20** `authenticate` 通用化风险：只对 manifest 显式声明「支持无交互 authenticate」的 agent 调；
  只接受 `env_var` 且对应变量已存在；加调用超时；失败按 agent 名报，不复用 cursor 文案。

### 准入验证结果（2026-12-11，全部通过）

沙箱重新安装（`@anthropic-ai/sandbox-runtime` 0.0.83，`filters=6`，`loopback=open`，sandbox user SID `…-1005`）。

| # | 验证 | 结果 | 证据 |
|---|---|---|---|
| 1 | 孙进程 + 管道 stdio（**R4**） | ✅ **通过** | 沙箱内 `node -e` spawn `git` 并捕获 stdout：`CHILD_OK: git version 2.55.0.windows.5` |
| 2 | 写入隔离（**R3**） | ✅ **通过** | 同进程写两个目录：`A: WROTE` / `B: DENIED EPERM` |
| 3 | 宿主建文件后沙箱可写（**R17**） | ✅ **通过** | 授权空目录 → 宿主建文件 → 沙箱 append：`OK modify host-created file` |
| 4 | 规划会话路径（**R15**） | ✅ **通过** | 宿主建 `plan/docs/changes/` → 沙箱写 `y.md`：`OK` |

**R4 不成立**：agent 的核心回路（跑命令看输出）在沙箱内正常，方案不需要改成"命令经宿主代理执行"。

#### 验证过程新发现的约束（三条，必须进施工单）

1. **`profile grant` 是必需的，且是 opt-in**
   未做时，`C:` 上的 agent CLI 直接 `CreateProcessAsUserW: 拒绝访问 (0x80070005)`；
   `srt-win profile grant` 之后 `claude.exe --version` 正常（`2.1.292`）。
   它排除凭据库（`.ssh` 等），只授读，不授写——符合 D9。
2. **`exec` 的 cwd 不能落在 `C:`**
   会报 `mapped_drive_cwd … C:\ is DRIVE_REMOTE`，尽管 `.NET DriveInfo` 对 C: 报 `Fixed`。
   ⇒ 所有 exec 的 cwd 放 `D:`（或非 C: 的本地盘）。
3. **每次 `acl grant` 生成独立的 capability SID**（形如 `S-1-0-…`）
   exec 时**必须把对应的 `--write-root` 全部传进去**，否则该路径不在限制令牌里；
   同一个目录重复 grant 会产生新 SID（旧 ACE 不会自动清）。

#### R17 的疑问有了答案

`acl grant` 是**继承 + 递归传播**：授权空目录后宿主新建的文件带 `(I)(M)` 且沙箱可改；
成本随文件数走（4496 文件 3.5 s ≈ 0.78 ms/文件）。所以「生产配方 ≈1.0 s 与仓库大小无关」
只在**目录很小**时成立——worktree 首次 `npm install` 后目录变大，再授权就要按文件数计。



### 落地前必须过的验证（4 条，结果见上一节）

1. **孙进程管道**（R4）——不通过则整个方案换形态
2. **SID 隔离 5 行实验**（R3）
3. `worktree add` 后 `index` / `HEAD` 的 ACL 是否含 capability SID（R17 连带）
4. 规划会话在路径租约下的写入（R15）



## 修订 v3（2026-12-12 第三轮对抗评审 + 2026-12-15 双边对齐）

> 本节优先于 v2 与前文；冲突时以本节为准。配套契约草稿：
> [`docs/notes/sandbox-boundary-and-permission-contract.md`](../notes/sandbox-boundary-and-permission-contract.md)。

### V3.1 结论：v2 的威胁模型不成立

第三轮对抗评审（2026-12-12，基线 `f323e04`）把 v2 的洞收敛成 6 条**事实**，全部落在
「agent 与 pieqi 同机同用户、共享 loopback」这一前提上。**撤回**「若目标是防误写，v2 够用」。
先定权限面契约，再谈隔离强度。

| # | 事实 | 位置 | 处置方向 |
|---|---|---|---|
| P1 | `/internal/hook` 完全不鉴权，且按 taskID 单槽 ⇒ 可跨任务占坑 / 注入假卡 | `router.go:394`、`hook.go:67-104` | 永不可申请 + 每任务 scoped token |
| P2 | `POST /api/tasks/:id/intervene` 只过 `ExternalAuth`，`Resolve` 忽略 decisionID 不匹配 ⇒ 可自批自己的 L2/L3 卡 | `router.go:278`、`tasks.go:401+`、`hook.go:125-127` | 凭据边界；永不可申请 |
| P3 | `PATCH /api/settings` 接受 `agents.spawn_overrides`，OnChange 热应用 ⇒ 一条请求把 agent 启动命令换成任意 exe | `settings.go:78-101`、`main.go:408`、`main.go:892-894` | 永不可申请；加校验 |
| P4 | ACP `fs/write_text_file` 由宿主 `os.WriteFile` 代写，只做词法前缀校验 ⇒ 写隔离在主路径上不存在 | `acp.go:595`、`acp.go:2325-2344`、`acp.go:2390-2413`、`acp_cursor.go:364-376` | 走沙箱令牌 + `EvalSymlinks` 后校验 |
| P5 | `hook_tools` 默认 `[Bash, Write, Edit, NotebookEdit]` 不含 PowerShell ⇒ Windows 上 hook 不跑、`bypassPermissions` 直接放行 | `config.go:344`、`config.example.yaml:65`、`hook_settings.go:47-48` | 补 matcher |
| P6 | 分类器把 `-c/--git-dir/--work-tree/-C/--exec-path` 的值当「吃一个值」跳过 ⇒ `git -c core.fsmonitor=<bat> status` 判 `read` 且实测执行 | `git_kind.go:141-142`、`readonly_kind.go:497` | 值进白名单或直接判 execute |

另有三条宿主侧事实：`git_diff.go:28-42` 与 `worktree.go:248-254` 两条宿主 git 路径都没有 `-c`；
服务监听 `0.0.0.0`（`main.go:730`），端口范围隔离管不到 LAN 直连；`requirement_git.go:166`
merge/cleanup 只按 `refs/heads` 分支名判。

### V3.2 权限契约（并入）

- 接口：`Sandbox.Check(task, req) → InLease | OutOfLease | Forbidden` + `Grant(scope)`，插在
  `autoApprove` 之前；非沙箱实现恒返回 `InLease`（无感知是构造性的）。
- 资源三类：**可申请**（租约外路径/命令/域名，弹同一张卡，允许=扩租约）/
  **永不可申请**（`/api/admin/*`、`PATCH /api/settings`、`/internal/hook`、`.git/commondir`、
  `spawn_overrides`、`.ssh`，两种模式都直接拒）/ **不可见**（ACL、SID、PID）。
- 事件模型：每次工具调用**都**产生 `PermissionRequest`，免审只标 `decision=auto`（否则双模式无法 diff）。
- 租约：由编排层在任务创建时推导（`project_path` + worktree + 工具链缓存 + agent 私有配置），
  不接受 `POST /api/tasks` 的 `project_path` 直接当租约根（`use_worktrees=false` 时今天就是这样）。
- 失败语义：`sandbox_denied{resource, hint:"request_permission"}`，禁止裸 `EPERM`。
- 验收：同一组 20 条命令 sandbox on/off 各跑一次，卡片序列逐条相同；`Forbidden` 类多一条 deny 且无卡。

### V3.3 双边分歧收敛（2026-12-15）

1. **分支命名**：以 R16/R5 为准——**保持 `task/<id>`**，不做 `/main` 改名；ref 授权面为
   `refs/heads/task` 父目录 + `logs/refs/heads/task` 父目录，隔离由宿主校验 refspec 前缀承担。
   D4 / D8 / D10 / 后果 / 施工单 S3 中仍写 `task/<id>/main` 的文字已在本轮同步修正（实测记录保留历史命名并加注）。
2. **loopback 边界**：v2 R1 的 A/B 二选一与 D9.2 的两个安装选项降为历史备选；采纳**凭据边界**——
   特权 API 要求只有宿主持有的凭据（令牌文件放进 srt-win 凭据类，`profile grant` 本就排除，沙箱读不到），
   hook 用每任务 scoped token；「回环即已鉴权」不再成立。残余：`:3000` 听 `0.0.0.0`（`main.go:730`）
   需收口到 `127.0.0.1` 或做绑定校验。
3. **形态**：采纳三层 `sandboxd`（D1 抽独立进程 + 窄接口 `Create/Exec/Snapshot/Destroy/Policy`，
   `srt-win` 为第一 backend；D2 接口按 E2B 语义设计；D3 非 Windows 任务再加 Linux microVM backend）。
   CubeSandbox 仅作 Linux backend 候选（guest 只有 Linux、需 KVM/PVM、`/data/cubelet` 要 XFS；
   本机 WSL 被策略禁用，PoC 需另找 Linux 机器）。
4. **未拍板**：O1–O6 保持开口（见契约 §10），确认后并入本节。

### V3.4 处置顺序（按性价比）

`spawn_overrides`（P3）→ `intervene`（P2）→ ACP 代写（P4）→ `-c` 值（P6）→ hook/commondir/宿主 git `-c`（P1 及宿主侧）→ 凭据化。



## 修订 v4（2026-12-16）：G3-B 降级 / G13 实测关闭 / deny-read 纵深

> 本节优先于 v3 与前文（含 D1/D7/准入条件 G3 的旧处置）；冲突时以本节为准。
> 依据与配套：
> - [`docs/notes/sandbox-g13-negative-probe.md`](../notes/sandbox-g13-negative-probe.md)（G13 负探针实测，`g13_sandbox_can_manage_srt: false`）
> - [`docs/notes/sandbox-m2-0-spike-result.md`](../notes/sandbox-m2-0-spike-result.md)（M2-0：`deny_read_supported: true`、`g3b_structured_event: false`）
> - [`docs/notes/sandbox-m0-decisions.md`](../notes/sandbox-m0-decisions.md) §14（裁决口径）
> - [`docs/notes/sandbox-m2-landing.md`](../notes/sandbox-m2-landing.md) 2026-12-16 修订

### V4.1 G3-B 按 B1 降级（B2 后移）

- **G3-B1（阻断门）**：真机外连拒绝探针——沙箱内默认外连必须被拒绝（行为探针即可，不要求 OS 结构化事件）。
- **G3-B2（必须实现）**：工具层 `tool_best_effort` 归类（不要求 OS 级证据）。`tool_best_effort` **永不伪装为 `windows_wfp_audit`**，也不得伪装/升级为 `network_proxy`、`windows_audit` 等权威 OS 事件。
- **G3-B3（仅 opt-in）**：WFP 事件 5157 仅作 opt-in 诊断/补充，不阻断；**无 5157 不代表网络未被拒绝；有 5157 不代表能归属 `TaskID`/`Attempt`**。
- **不自研**：不自研网络代理、TLS MITM、WFP Callout。
- **B2 后移**：独立结构化 G3-B 网络拒绝事件（权威结构化事件/补充来源）后移。
- **ADR 显式记录**：M2-0 实测 `g3b_structured_event: false`，接受该残余风险（网络拒绝按 G3-B1 行为探针 + G3-B2 工具层归类验收）；**M3-7 不得把 G3-B 写成“已关闭为结构化事件”**。

### V4.2 G13 实测关闭依据

- 结论：`g13_sandbox_can_manage_srt: false`（30 项负探针结果见 `sandbox-g13-negative-probe.md`）。
- 防线层级：HKLM `SOFTWARE\sandbox-runtime\Ca`/`Cred` 访问拒绝 + `C:\Users\srt-sandbox\AppData\Local\sandbox-runtime\.acl-init.lock` 打开拒绝 + `C:\ProgramData\pqsrt`（显式 DENY `DE,WD,AD,WEA,WA`）/`C:\ProgramData\sandbox-runtime`（全拒绝）ACL + 受限令牌且无管理员/`WRITE_DAC`。
- 升级/重装必须复跑：`srt-win install/uninstall/升级`、账户/ACL/版本或 WFP/profile/grant 状态变化后重跑 `scripts/windows/g13-negative-probe.ps1`。
- 残留面：`srt-win.exe` 可读可执行（仅 `--help` 成功，不构成管理能力）；建议可选 deny RX 加固但**非阻断**。
- 验收：负探针脚本纳入 G13/上线验收，必须可重复且 `try/finally` 清理自建临时 grant/目录/测试文件。

### V4.3 deny-read 定为纵深必需项（非任务级秘密隔离）

- deny-read 是 **纵深必需项**，但**不是任务级隔离**：同一沙箱 SID/Principal 共享，文件系统/秘密读隔离是 SID 级共享 + 显式 deny ACE 的纵深防护；**禁止“任务级秘密隔离”声称**。
- **未授权 ≠ 不可读**：仓库继承 `Authenticated Users:(I)(M)` / `BUILTIN\Users:(I)(RX)` 时，未 grant 的临时 `secret2\secret.txt` 仍可读（exit 0，写 exit 1）；读隔离必须显式 `--deny-read` / `acl stamp`，不能依赖未授权。
- 必须验证：junction 真实目标 + 链接路径双 deny-read、硬链接、继承与 ACE 顺序、ACL 生命周期（写根/会话/撤销/reaper）、任务间负探针。
- 管理凭据只留宿主内存/IPC；Secret Broker 仅管凭据路径，不扩展为通用/跨任务秘密隔离承诺。
### V4.3 实测补充（2026-12-16，M2-11）

- 详见 `docs/notes/sandbox-m2-11-deny-read-probe.md` 与 `docs/notes/sandbox-m0-decisions.md` §14.5：junction 双路径均被拒（srt-win 跟随落 target）；目录自动 `(OI)(CI)` 继承；显式 allow 不能覆盖 deny；两 holder 引用计数/幂等释放；同 SID 共享确认非任务级隔离。
- **残余风险（必须保留）**：多硬链接文件被 srt-win `acl stamp` 拒绝（fail-closed），目录 deny 不覆盖目录外既有硬链接（实测仍可读）；后续票须检测/枚举硬链接并 fail-closed，不得声称自动闭合。`acl restore` 要求 holder 无 grant 记录，清理须先撤 allow 再 restore deny；生产应为 deny 配独立长存活 holder。

### V4.4 优先级与 A1/G3 验收口径修订

优先级：`G13 已实测关闭依据（升级/重装复跑，脚本验收） → 私有 HOME/显式 deny-read + junction/硬链接/ACE/ACL 生命周期 → G3-A → G3-B1/B2 探针与工具层归类 → 审计存储 → G4–G13 验收`。

- M2-11 / M2-12 顺序保持：M2-11（deny-read 纵深与否定探针）在 M2-12 之前；M2-12a 按 G3-A 事件 + G3-B1/B2 范围实施；M2-12b 审计存储随后；B2 后移不等于 G3-B2 可跳过。
- 旧「G3 按 fail 处置、违规不接入 TaskEvent」仍作为历史结论保留；当前按本节 G3-A 结构化 + G3-B1/B2 分层验收。
## 实测记录：C 的 Git 写入矩阵（2026-12-09，本机 Windows + Git for Windows）

方法：真链接 worktree（`git worktree add -b`），每步前后用标记文件 + `find -newer` 比对写入点。
未使用任何沙箱——本节验证的是「**C 的授权清单是否覆盖 agent 的真实写入面**」，与强制层是否生效无关。

| 操作 | 实测写入点 | 在 C 授权面内 |
|---|---|---|
| `status --porcelain` | `worktrees/<task>/index` | ✅ |
| `diff` | 无写入 | ✅ |
| `add` | `index` + `objects` | ✅ |
| `commit` | `refs/heads/task/<id>[/main]`、`worktrees/<task>/COMMIT_EDITMSG`、`index`、`objects` | ✅ |
| `checkout -b` | `refs/heads/task/<id>/<new>`、`worktrees/<task>/HEAD`、`index` | ✅（命名空间内） |
| `merge req/x`（真分叉） | `refs/heads/task/<id>`、`ORIG_HEAD`、`index`、`objects` | ✅ |
| `rebase req/x`（真分叉） | `refs/heads/task/<id>`、`AUTO_MERGE`、`HEAD`、`ORIG_HEAD`、`index`、`objects` | ✅ |

`AUTO_MERGE` 是本轮新发现的写入点，位于 `worktrees/<task>/**` 内，已被覆盖。

实测排除项（确认必须禁用或宿主代跑）：

| 操作 | 写入点 | 结论 |
|---|---|---|
| `stash`（脏树） | `refs/stash`（共享） + objects | 不支持 |
| `remote add` | `.git/config`（共享） | 不支持 |
| `fetch origin` | `refs/remotes/**`（共享） + `worktrees/<task>/FETCH_HEAD` | 宿主代跑 |
| `worktree add` | 兄弟 `worktrees/<other>/**` + 新 ref | 宿主代跑 |

**结论**：C 的 Git 半场（G2 的 agent 侧）通过。未验证的是强制层（ACL 是否真的拒绝），以及 `deny-write`、
`CREATE_NO_WINDOW`、结构化违规三项——它们必须装 SRT 才能测。

### SRT 运行时实测（同一日，本机 `@anthropic-ai/sandbox-runtime` **0.0.83**，二进制自报 `srt-win 0.0.1`）

探针：Go 程序，在沙箱内做四组写/读 + 两次子进程创建（一次裸 `exec`，一次 `CREATE_NO_WINDOW`）。

| 用例 | 结果 |
|---|---|
| 授权根内写 | **WRITE OK** |
| `denyWrite` 子目录写（同时有父目录 `allowWrite`） | **WRITE DENIED** |
| 授权根外写 | **WRITE DENIED** |
| `denyRead` 子目录读 | **READ DENIED** |
| 授权根内读 | READ OK |
| 子进程（裸 `exec`） | `child-alive` |
| **子进程（`CREATE_NO_WINDOW`）** | **`child-alive`（G1 通过）** |

由此确立三条：

1. **`denyWrite` 覆盖 `allowWrite` 在 Windows 上是真实生效的 ACL 语义**（不只是配置项），
   写授权落在写拒绝之下时降为只读。W3 的机制前提成立。
2. **`CREATE_NO_WINDOW` 在「受限令牌 + 非交互桌面 + kill-on-close job」下存活**。
   仓库里 DSH 的 `0xC0000142` 反例（`dsh-sandbox-investigation.md:346`）**不能外推到 srt-win**，
   两者虽同为受限令牌，但 srt-win 的 runner 显式处理了桌面与句柄。G1 从「门禁风险」降为「已通过单点验证」。
3. **部署约束（新增，必须写进安装说明）**：`srt-win.exe` 必须放在**沙箱账户可读**的路径下。
   装在 `%USERPROFILE%` 下时，`CreateProcessWithLogonW` 会以 `0x80070005` 失败——
   因为两跳启动要拉起的正是 `srt-win.exe` 自己，而沙箱账户读不到用户 profile。
   这条错误信息（"ensure seclogon is running"）具有强误导性，实际与 seclogon 无关。
4. **安装需要真正提权的令牌**：`srt-win install` 要求 `SeTakeOwnershipPrivilege` **可授予**。
   从受限令牌发起会以 `ERROR_NOT_ALL_ASSIGNED`（1300）失败，而 `whoami /priv` 仍把它显示为「已禁用」，
   极易误判成「特权在、只是没开」。Pieqi 不得在自己进程内代做安装，只能提示用户执行一次。
5. **agent 自身的可执行文件必须在沙箱账户可读的位置**（实测）：`claude.exe` 装在
   `C:\Users\<user>\AppData\Local\Microsoft\WinGet\Links\` 时，沙箱内启动直接
   `CreateProcessAsUserW(...): 0x80070005`；给该目录授读后同一命令正常输出 `2.1.292`。
   注意 `WinGet\Links` 是真目录，所以 claude 这类原生二进制**原地可用**；受阻的是 node 系的 CLI（见 6）。
6. **`node` 与 agent 包不能留在用户 profile 下**（实测）：即使对包目录授读，`node` 解析模块时会对
   `C:\Users\<u>\AppData` 做 `lstat` 得到 `EPERM`，进程直接崩。必须把 node 与 agent 包放到机器级可读路径。
7. **`profile grant` 在「junction 化」的机器上失效（实测，重要）**：本机 `AppData\Roaming\npm`、`.workbuddy`、
   `.claude`、`go`、`npm-cache` 全部是 junction（profile 被搬到了 D 盘）。而
   - `srt-win profile grant` **按设计跳过所有 reparse point** → 这些目录一个都没授上；
   - 手工 `acl grant` 到 junction 路径会**跟随到目标**去走树：单授 `AppData\Roaming\npm`（目标 2.2 GB）
     耗时 **142 s**，且 `read` 路径是 **session 级**（holder 结束即回收）。
   ⇒ 在这种机器上，「不改安装位置 + 不改布局」与「沙箱内可读 CLI」不可兼得。
8. **认证态：设计上禁止、junction 布局下静默失效（实测，最危险的一条）**：
   - 设计上：srt-win 把 `~/.claude` 列入**内置凭据保护清单**，`profile grant` 会给它写 deny（deny 优先于 allow），
     `--include` 也无法覆盖（"Nothing removes a built-in exclusion"）⇒ 正常机器上沙箱读不到登录态，只能用 API key。
   - 本机实际：`.claude` 是 junction，`profile grant` **按设计跳过 reparse point** ⇒ deny 没落上去；
     而目标 `D:\appData\AICache` 继承了 `Authenticated Users:(M)` ⇒ **沙箱可直接读 OAuth token**（实测 READ OK，365 字节）。
   - 对比证据：真实目录 `~/.ssh/config` 是 `READ DENIED`，说明保护机制本身有效，失效的只是 junction 这条路径。
   - **静默失效最危险**：`profile grant` 报告 `state=current, complete=true`，看起来保护已生效，实际 `.claude` 未被 deny。
   - 写被 `WRITE_RESTRICTED` 挡住（实测 WRITE DENIED），但**读足够外泄**——token 可经被放通的 LLM 出口发出。
   ⇒ 结论：junction 化布局下「用登录态」技术上可行，但代价是沙箱可读 `D:\appData\AICache` 下全部内容；
   要保持凭据不可读，必须让这些目录回到 profile 内（真实目录），否则只能用 API key 注入。

> 以上 5–8 的**最终处置**已收敛为 D9（agent 自身目录策略）：读开放、写限定状态子目录、
> 认证按 agent 分流（Claude 用目录内明文 token，CodeBuddy 用 API key）、临时授权只用 `srt-win acl`。

另有一条**能力边界**（源码级，未跑测）：库默认总传 `--write-restricted-token`，
官方注释明示 **Schannel 客户端在该令牌下失败**（System32 `curl.exe`、schannel 后端 git、.NET / PowerShell 的 web 请求）。
Go / Node / JVM 自带 TLS 不受影响。这意味着「进程能起来」≠「工具链能联网」，需在 G2 的工具链项里单独测。

### G2 实测：沙箱内跑通 git（同一日）

> 注：本轮实测时分支命名还是 `task/<id>/main`；R16 已撤回改名，**现行分支名为 `task/<id>`**（结论与命名无关）。

按 D4 的 C 清单授 5 个写根（worktree、`.git/worktrees/<task>`、`.git/refs/heads/task/<id>`、
`.git/logs/refs/heads/task/<id>`、`.git/objects`），worktree 与 gitdir 的 **owner 改为沙箱 Principal**，
宿主侧写 `maintenance.auto=false` + `gc.auto=0`，然后在沙箱内执行：

| 用例 | 结果 |
|---|---|
| `status --porcelain` / `diff` / `add` | OK |
| `commit` | OK（伴随 packed-refs 锁噪音，非致命） |
| `checkout -b task/t1/exp` / `checkout task/t1/main` | OK |
| `merge req/x` / `rebase req/x`（真分叉） | OK |
| 写 `.git/config` | **DENIED** |
| 写 `.git/hooks/pre-commit` | **DENIED** |
| 建 `refs/heads/task/t2/`（mkdir） | **DENIED** |
| 写授权根外 | **DENIED** |

**G2 通过**：C 的授权面在真实 ACL 下足以跑完 agent 的日常 Git 工作流，4 条反例全部被拒。
本轮新发现并已回填 D4/D5 的四项：**reflog 是第 6 个写入点**、**owner 必须等于 Principal**、
**`packed-refs` 锁噪音**、**commit 会拉起 detached 的 auto-maintenance**。

宿主侧合入亦已实测：宿主在 `req/x` 上 `git merge --no-ff task/t1/main` 成功（ort 策略，`b.txt` 入分支）。
**G2 两半均通过。**

### 路径别名与工具链实测（同一日）

沙箱内以「授权根 + `denyWrite` 子目录」为靶，逐个尝试绕过（授权根内写为基线）：

| 用例 | 结果 |
|---|---|
| 授权根内写（基线） | ALLOWED（符合预期） |
| deny 目录直写（基线） | **DENIED** |
| 经 **Junction** 写 deny 目录 | **DENIED** |
| 经 **硬链接** 写 deny 文件 | **DENIED** |
| **8.3 短名** 写 deny 目录 | **DENIED** |
| **`\\?\` 扩展前缀** 写 deny | **DENIED** |
| **UNC 管理共享**（`\\localhost\D$`）写 deny | **DENIED** |
| **相对穿越**（`root\..\outside`）写根外 | **DENIED** |
| 经 **Junction 到另一任务的授权根** | **ALLOWED** |

结论两条：

1. **路径别名绕不过 `denyWrite`**——Windows ACL 跟随对象，不跟随路径。W3 的「路径别名」项通过。
2. **Junction 能到达另一个已授权根，且被放行**。这不是 ACL 绕过，而是 D2 的直接实证：
   授权按 **Principal** 落，同一 Principal 下的任何进程都能到达该 Principal 的所有授权根。
   因此 **W2（任务间不相交）不可能靠 ACL 实现，只能靠 per-Task Principal**。若某传输只能共享
   Principal（见 F5 的 sdk-bridge），W2 在该传输上**不成立**，必须在能力声明里写明。

**Schannel 实测（确认源码注释）**：本机在 `127.0.0.1:60080`（WFP 放通的代理端口段内）起本地 TLS 服务，
对比宿主与沙箱：

| 客户端 | 宿主 | 沙箱（`--write-restricted-token`） |
|---|---|---|
| Go `crypto/tls` | OK | **OK** |
| `curl.exe` 明文 HTTP | 400（已连通） | 400（已连通） |
| `curl.exe` HTTPS（Schannel） | 200 | **FAIL（exit 35）** |

即：**网络可达、Go/Node/JVM 的 TLS 可用，只有 Schannel 客户端被令牌打掉**。
`git` 的 `http.sslBackend` 未设置（Git for Windows 默认 OpenSSL），故 `git https` 不受影响；
但 `curl.exe` 与 PowerShell 的 `Invoke-WebRequest` 会失败，需要在工具链白名单里显式排除或改用非 Schannel 实现。

### 成本与并发实测（同一日）

| 项 | 实测 |
|---|---|
| `exec` 启动开销（含 grant 记账） | **≈0.4 s**（1.3 s 总时长 − 0.9 s 写入耗时） |
| 并发两个 `exec` 各写自己的根 | 互不干扰，60/60 文件全部成功 |
| 孙进程回收 | 沙箱内以 `DETACHED_PROCESS + CREATE_NEW_PROCESS_GROUP` 派生的孙进程，**在 `exec` 返回后被回收**（kill-on-close job 生效） |
| `acl grant` 首次，2 000 文件 | **4.4 s**（≈2.2 ms/文件） |
| `acl grant` 首次，5 000 文件 | **9.3 s**（≈1.9 ms/文件）→ **线性** |
| `acl grant` 已持有（同一根） | **0.3 s** |
| `acl grant` 空目录 | **0.34 s**（与文件数无关） |

**由此得出 C 的生产配方（实测全程 ≈1.0 s，与仓库大小无关）**：

1. 先建**空**的 worktree 目录，对它做 `acl grant --persistent`（0.34 s）；
2. 再 `git worktree add <该目录> -b task/<id>`（0.6 s）——**新检出的文件继承根上的 ACE**，
   实测宿主事后填入 1 000 个文件，沙箱内照样可写；
3. 再对小目录授权：`.git/worktrees/<id>`、`.git/refs/heads/task/<id>`、`.git/logs/refs/heads/task/<id>`；
4. 不做 chown，改用「沙箱侧 gitconfig + `--env HOME`」（见 D4）。

**反例（必须避免）**：对已填充的 worktree 事后授权。按 1.9 ms/文件线性外推，2 万文件 ≈38 s、
十万文件（含 `node_modules`）≈3 分钟——`spawn` 时授权会让每个任务启动卡分钟级。
注意这条**不因换 D（per-task clone）而缓解**：clone 出来的工作区同样要授权，成本一样线性。
若要彻底避开逐文件成本，只有 MXC 的容器文件系统策略可能绕开（待验）。

### 三传输实测汇总（同一日，均在沙箱内完成真实推理）

| 传输 | 沙箱内启动方式 | 结果 |
|---|---|---|
| **ACP** | `codebuddy --acp`：`initialize → authenticate(iOA) → session/new → session/prompt` | 模型返回 **`"OK"`**，`end_turn` / `outcome:SUCCESS`，**2.5 s** |
| **print** | `claude -p "reply with the single word OK"` | 返回 **`OK`** |
| **sdk-bridge** | `node src/index.js`（`BRIDGE_PORT` 改 18794）+ `POST /v1/sessions` → `POST /v1/sessions/:id/prompt` | 会话创建成功、prompt `202`、SSE 推回模型文本 **`OK`** |

三条共同的前置（全部实测命中）：

1. **loopback 必须开放**（`--allow-loopback`）：ACP 要连 daemon（60880），bridge 要自己监听并回连；
   只放通 60080–60089 时 codebuddy 直接 `EACCES`。
2. **代理 env 必须透传**：沙箱 no-egress，模型/鉴权请求都要经宿主代理（`127.0.0.1:60080`，实测可达外网）。
3. **`node` 与 agent 包必须在 profile 之外**（或在沙箱可读路径），否则 `node` 解析模块时对祖先目录
   `lstat` 报 `EPERM`。

**bridge 的轮次终止判据（实测，非缺陷）**：SSE 的终止信号是 `kind:"state_changed"` + `state:"idle"`，
不是 `result` / `stopReason`。两次独立会话均先收 `state:running`（`turnSeq:1`）再收 `state:idle`（`turnSeq:2`），
模型文本在同一事件流内推回。



### ACP 细节：命令与结论（同一日）

被测命令取自 `internal/agent/manifest.go` 与 `defaultSpawnCommand()` 的实际取值：

| Agent | 实际启动命令 | 链路结果 |
|---|---|---|
| **CodeBuddy** | `<node> …/@tencent-ai/codebuddy-code/bin/codebuddy --acp` | `initialize` OK → **`authenticate(iOA)` OK**（返回 `userinfo`）→ `session/new` OK → **`session/prompt` 返回 `"OK"`**（`end_turn` / `outcome:SUCCESS` / 2.5 s） |
| **Claude** | `<node> …/@agentclientprotocol/claude-agent-acp/dist/index.js` | `initialize` OK（`Claude Agent 0.67.0`）→ `session/new` OK（真实 `sessionId` + 4 个 mode） |

三条结论：

1. **ACP 在沙箱内全链可用**：进程能起、stdio JSON-RPC 通、**真实推理跑通**（CodeBuddy 在沙箱内返回模型输出）。
   `CREATE_NO_WINDOW` / 非交互桌面 / kill-on-close job 都不挡 ACP。
2. **`authenticate` 是 ACP 的必需步骤，且不需要浏览器**：其实现为
   `logout() → login({type: methodId}) → waitAuthSession()`，复用本机 SSO 会话即可拿到会话主体。
   **此前所有 `Authentication required` 的根因都是客户端漏调 `authenticate`**——
   pieqi 目前只在 cursor 路径调用（`acp_cursor.go:150`），故 codebuddy 在 pieqi 里会以同样方式失败。
3. **不需要 API key、不需要搬凭据**：`session/new` 之后凭据由 agent 自己持有，
   pieqi 只需正确完成 ACP 握手。

**前置条件（实测踩到）**：`node` 与 agent 包**不能留在用户 profile 下**。即使对包目录授读，`node` 解析模块时
会对祖先目录 `C:\Users\<u>\AppData` 做 `lstat` 而得到 `EPERM`，进程直接崩。把 `node` 与包复制到
机器级可读路径后，上述握手才成功。这条与「`claude.exe` 必须在可读路径」是同一类问题，但更隐蔽——
**报错发生在 `lstat`，不在 `CreateProcess`**。

**前置条件（实测踩到）**：`node` 与 agent 包**不能留在用户 profile 下**。即使对包目录授读，`node` 解析模块时
会对祖先目录 `C:\Users\<u>\AppData` 做 `lstat` 而得到 `EPERM`，进程直接崩。把 `node` 与包复制到
机器级可读路径后，上述握手才成功。这条与「`claude.exe` 必须在可读路径」是同一类问题，但更隐蔽——
**报错发生在 `lstat`，不在 `CreateProcess`**。

## 被否掉的方案

| 方案 | 原因 |
|---|---|
| 先接 SRT，再改布局 | 写根模型不成立时，P0 测的不是隔离属性，必然得出假结论 |
| `.git` 整目录授给 agent | F2 + F4 ⇒ 宿主代码执行，非权衡问题 |
| 用 `denyRead` 黑名单做任务间隔离 | 任务是运行期创建的，黑名单 O(n) 且带创建竞态；只能靠**根不相交** |
| 把 SRT 拒绝映射成 L2/L3 审批 | 混淆业务风险与 OS 边界，等于给安全边界开审批入口 |
| 静默降级为无沙箱 | 用户会以为有隔离 |
| 把 W1–W3 标为「待验证」 | 不变式是设计约束；待验证的是**方案是否满足**，不是不变式本身 |

## 后果

### 透明性契约（加沙箱前后 agent 看到什么）

目标：**除进程内部状态外，agent 的运行方式与产物路径不变**。已实测的对照：

| 维度 | 无沙箱 | 加沙箱 | 结论 |
|---|---|---|---|
| cwd / worktree 绝对路径 | 同 | 同 | 不变 |
| 产物内容（文件字节、git 树） | `13b5a399…` | `13b5a399…` | **实测一致** |
| git 行为（status/diff/add/commit/checkout/merge/rebase） | 基准 | 9/9 通过、4 条反例被拒 | 一致（多一条 packed-refs 噪音） |
| 命令与参数 | 同 | 同 | 不变 |
| `HOME` / `USERPROFILE` | 用户 profile | **保持**（状态目录用 `CLAUDE_CONFIG_DIR` / `CODEBUDDY_CONFIG_DIR` 重定向） | 不变 |
| agent 状态目录 | `~/.claude`、`~/.codebuddy` | 任务私有目录 | **是差异**（有意） |
| 认证来源 | 用户登录态 | API key / 宿主代理 | **是差异**（有意） |
| 进程令牌 | 完整 | 受限（`WRITE_RESTRICTED`） | **是差异**（不可见） |
| 任务分支名 | `task/<id>` | `task/<id>`（R16 保持平铺） | 不变 |
| 进程令牌 | 完整 | 受限（`WRITE_RESTRICTED`） | **是差异**（不可见） |

前两项（状态目录、认证来源）是安全设计（不接受就无法做到 W2）；进程令牌对 agent 不可见。
分支名不再作为差异：R16 已撤回 `/main` 改名，ref 隔离由「父目录授权 + 宿主校验 refspec 前缀」承担。

- **正面**：P0 有了正确测试对象（写面，而非「一个路径」）；ADR-0016 归位为特例；逃逸链在方案层被切断；
  能力边界（不支持 `stash` / 宿主代跑维护性 git）提前暴露，不会在任务执行中才发现。
  **G1 已通过本机单点验证**，`denyWrite` 的 ACL 语义已运行期证实——srt-win 路线的最大两个未知项消掉了。
- **代价**：C 的 agent 侧 7 条 Git 操作已实测通过（§实测记录）；分支名保持 `task/<id>`（R16），
  无需改 `TaskWorktreeBranch()` 与交付侧合并逻辑；W3 需要把 `.worktrees/` 改成按角色分目录（F3 的布局变更）。
- **不承诺**：v1 不承诺抗蓄意逃逸；若 objects 共享被判定不可接受，则必须走 D 并接受交付机制改造。
- **文档联动**（ADR 通过后同步，不得抢跑）：`docs/CONTEXT.md` 的 Worktree 表述、
  `docs/notes/worktree-in-project-sandbox.md` 的落点定案。

## 准入条件（G0–G3，顺序不可交换）

| 门 | 判据 | 不通过的处置 |
|---|---|---|
| G0 | 能给出满足 W1–W3 的布局（本 ADR 的 D3/D4/D5） | 不进入任何编码；沙箱化整体暂缓 |
| G1 | 三传输各起一次会话，子进程不因 DLL init 失败退出（`CREATE_NO_WINDOW` + 受限 Principal） | `srt-win` 路线不成立，转 MXC 评估或暂缓（**本机已通过单点验证**：`CREATE_NO_WINDOW` 子进程存活、并发两路 `exec` 互不干扰、`DETACHED_PROCESS` 孙进程在 `exec` 返回后被 job 回收；三传输整体回归仍待做） |
| G2 | agent 侧 7 条 Git 操作在 C 的最小化授权下全部跑通，且宿主侧合入需求分支可用 | 回到 D4 重新选方案（候选 D）（**两半均已实测通过**，见 §G2 实测与 §路径别名与工具链实测） |
| G3 | 拒绝原因来自结构化事件，而非 stderr 文本匹配 | 违规反馈不接入 TaskEvent，仅记日志（**Windows 上已判 fail**：源码中唯一的违规生产点是网络代理拒绝，文件系统 ACL 拒绝不产生事件。本项不再是待测项，直接按右侧处置执行） |

进入 G1 前必须先有答案的前置问题（**已答 / 未答**）：

1. ~~`srt-win` 是否暴露 **deny-write**，且落成 **OS ACL**？~~ **已答：是。**
   `acl stamp` 落 `(D;OICI;mask;;;<sid>)` DENY ACE + 父目录 `FILE_DELETE_CHILD`；
   `denyWrite` 覆盖 `allowWrite` 时该路径降为只读（`rankWindowsFsAccess`），运行期实测生效。
   **仍未答**：Junction / 硬链接 / 8.3 短名 / UNC 的绕过面（W3 的路径别名项）。
2. ~~最小化授权下，`commit` / `merge` / `rebase` 的写点是否闭合？~~ **已答：闭合，但有前提。**
   写入点共 6 类（worktree、per-worktree gitdir、`refs/heads/task/<id>`、`logs/refs/heads/task/<id>`、objects、工作文件），
   且 **owner 必须等于 Principal**，否则 `dubious ownership` 让全部 git 命令失效。沙箱内 8 条操作实测通过。
3. 并发任务的 ACL grant 是否串行？EDR 开启时抖动幅度？（未答）
4. ~~违规信息能否结构化获得？~~ **已答：Windows 上不能。** 唯一的违规生产点是网络代理拒绝；
   文件系统 ACL 拒绝不产生事件（ACL 拒绝在内核里是静默的）。G3 按 fail 处置。

## 未决（留给 Spike，不在本 ADR 冻结）

- Windows Backend 选型（`srt-win` vs MXC；MXC 的 Node 24 与「每命令独立 temp」需与 D6 的缓存要求对账；
  另需验证 MXC 的容器文件系统策略能否绕开 ACL 的逐文件成本，见 §成本与并发实测）
- **loopback 策略选型**（见 D9.2）：`--allow-loopback` 还是扩大 `--proxy-port-range`；
  前者半径大（沙箱可连本机任意服务，含 pieqi `:3000`），后者有盲区。两者都需提权重装。
- ~~**CodeBuddy 认证路径**~~ **已解决**：不是凭据问题，是漏调 ACP `authenticate`；沙箱内 `session/prompt`
  已返回模型结果。不需要 API key，也不需要搬凭据。
- **宿主侧代理注入**（仍可选）：把 key 挡在沙箱外；loopback 60080 已实测可连，沙箱出网已验证通过。
  当前 ACP 路径不需要它（agent 自持凭据），仅在未来需要直连外部 API 时考虑。
- **三传输接入回归**：~~待验~~ **已完成**——ACP（`session/prompt` 返回模型结果）、print（`claude -p` 返回 `OK`）、
  sdk-bridge（会话 + prompt + SSE 输出）三条在沙箱内均跑通，见 §三传输实测汇总
- **实现项：`authenticate` 通用化**（非 Spike；**本轮不改代码，落地时必做**）：`acp_cursor.go` 里的
  authenticate 逻辑目前以 `isCursorACP` 为条件，应改为「`authMethods` 非空即调」——否则 codebuddy /
  其他带 authMethods 的 agent 在 pieqi 里会以 `Authentication required` 失败（本次实测的根因，
  与沙箱无关，属既有缺陷）
- Sandbox Provider 形态、Runner / Sidecar / SDK Worker 拆分
- 启动开销阈值（须先测无沙箱基线、再锁阈值并 commit 留痕，不得事后挑选）

数字验收与止损线见 `docs/notes/windows-sandbox-spike.md`（本 ADR 通过 G0 后再写）。
