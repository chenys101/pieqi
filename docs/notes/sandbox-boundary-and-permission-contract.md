# 沙箱边界与权限契约（草稿）

| 字段 | 值 |
|---|---|
| 状态 | **草稿**（未立项，未施工；配套 ADR-0026，拍板后并入 ADR-0026） |
| 登记日 | 2026-12-12 |
| 相关 | ADR-0026（沙箱授权模型）/ 0008 / 0015 / 0020 / 0024；`notes/worktree-in-project-sandbox.md` |
| 代码 | `internal/auth/middleware.go`、`internal/agent/{acp.go,git_kind.go,readonly_kind.go}`、`internal/core/{hook.go,hook_settings.go,settings_store.go,git_diff.go,worktree.go}`、`internal/api/{router.go,tasks.go,settings.go}` |

## 0. 一句话

**沙箱是 backend，不是 pieqi 的分支。** 编排层对"有没有沙箱"无感知；两种模式下**同一处产生卡片**、卡片序列逐条相同，差异只在"允许之后落到哪"。

## 1. 这份草稿要解决什么

三轮对抗评审（2026-12-11/12，基线 `f323e04`）把"沙箱 v2"的漏洞收敛成 6 条**事实**，全部落在"agent 与 pieqi 同机同用户"这个前提上：

| # | 事实 | 位置 |
|---|---|---|
| P1 | `/internal/hook` 完全不鉴权，且 `RegisterPending` 阻塞、按 taskID 单槽 ⇒ 可跨任务占坑 / 注入假卡 | `internal/api/router.go:394`、`internal/core/hook.go:67-104` |
| P2 | `POST /api/tasks/:id/intervene` 只过 `ExternalAuth`，handler 无来源校验；`Resolve` 明确忽略 decisionID 不匹配 ⇒ **可自批自己的 L2/L3 卡** | `router.go:278`、`tasks.go:401+`、`hook.go:125-127` |
| P3 | `PATCH /api/settings` 接受 `agents.spawn_overrides`，校验只覆盖 `Enabled`/`ClaudeTransport`；OnChange 热应用 ⇒ **一条请求把 agent 启动命令换成任意 exe** | `settings.go:78-101`、`main.go:408`、`main.go:892-894` |
| P4 | ACP `fs/write_text_file` 由**宿主** `os.WriteFile` 代写，只做词法前缀校验 ⇒ 写隔离在主路径上不存在（junction / `fsExtraRoots` 都可绕） | `acp.go:595`、`acp.go:2325-2344`、`acp.go:2390-2413`、`acp_cursor.go:364-376` |
| P5 | `hook_tools` 默认 `[Bash, Write, Edit, NotebookEdit]`，**不含 PowerShell** ⇒ Windows 上 agent 走 PowerShell 时 hook 不跑，`bypassPermissions` 直接放行 | `config.go:344`、`config.example.yaml:65`、`hook_settings.go:47-48` |
| P6 | 分类器把 `-c/--git-dir/--work-tree/-C/--exec-path` 的值当"吃一个值"跳过，值从不检查 ⇒ `git -c core.fsmonitor=<bat> status` 判 `read` 且**实测执行** | `git_kind.go:141-142`、`readonly_kind.go:497` |

另有三条"宿主侧"事实：宿主两条 git 路径都没有 `-c`（`git_diff.go:28-42`、`worktree.go:248-254`）；服务监听 `0.0.0.0`（`main.go:730`），端口范围隔离管不到 LAN 直连；merge/cleanup 只按 `refs/heads` 分支名判（`requirement_git.go:166`）。

**结论**：P1–P3、P6 不是"沙箱没做好"，是**权限面本身没有分类**。所以先定契约，再谈隔离强度。

## 2. 原则

1. **无感知**：沙箱 on/off 不改变协议、卡片、文案、幂等语义。
2. **只有一处产生卡片**：新增的判定层插在 `autoApprove` **之前**，不产生第二张卡。
3. **边界只做硬拒绝**：内核层（ACL / VM / netns）的拒绝是执行器，不是审批面。
4. **反原则**：不为了"统一"把硬边界做成软审批。`/api/admin/restart`、`spawn_overrides` 这类能力在两种模式下都应当**不存在**，而不是"需要点一下"。

## 3. 契约

```go
type Verdict int

const (
    InLease    Verdict = iota // 交回原链路：L0/L1 可免审，L2/L3 照旧弹卡
    OutOfLease                // 强制人工卡；允许 = 扩租约，拒绝 = 同今天
    Forbidden                 // 直接拒，不产生卡；两种模式都拒
)

type Sandbox interface {
    // 非沙箱实现恒返回 InLease（无感知是构造性的，不靠约定）
    Check(task Task, req PermissionRequest) Verdict
    // 允许后如何落地：非沙箱 = 空操作；沙箱 = 扩 ACL / 挂卷 / 放行域名
    Grant(task Task, req PermissionRequest, scope Scope) error
}

// Scope 必须可去重、可过期：{资源, 操作, TTL 或次数}
```

调用位置（现有链路**不动**，只插一层）：

```
applyToolKindFix → DowngradeReadonlyPermission → Sandbox.Check → autoApprove → 卡片
```

`Check` 必须在 `autoApprove` 之前：否则 L0 读一个租约外路径会被自动放行。

### 3.1 资源分三类

| 类 | 例子 | 非沙箱 | 沙箱 |
|---|---|---|---|
| 可申请 | 租约外路径、命令、出网域名 | 卡片（或免审） | 同一张卡；允许=扩租约 |
| **永不可申请** | `/api/admin/*`、`PATCH /api/settings`、`/internal/hook`、`.git/commondir`、`spawn_overrides`、`.ssh` | 直接拒 | 直接拒 |
| 不可见 | ACL、SID、PID、租约内部结构 | — | 不出现在协议里 |

"永不可申请"清单是**唯一真相表**，两种模式共用；它挡的是 P1/P2/P3 这类"能力本身不该有"。

## 4. 事件模型改动（这条是"一致"的前提）

今天"免审"= **不产生申请**，事件流里没有 request。要能证明两种模式一致，必须改成：

- 每次工具调用**都**产生 `PermissionRequest`；
- decision 多一个 `auto` 来源（`auto_approve_l0/l1` / `in_lease`）；
- 卡片仍只在需要人时出现。

否则无法逐条 diff，"无感知"只是一句口号。

## 5. 租约

- **由编排层在任务创建时推导**：`project_path` + worktree + 工具链缓存 + agent 私有配置目录。
- **不接受来自请求参数**：`POST /api/tasks` 的 `project_path` 只用来选项目，不能直接当租约根（`use_worktrees=false` 时今天就是这样，`config.go:118`）。
- 运行期只能通过 `OutOfLease` 的卡**扩**，不能由 agent 自证。

## 6. 失败语义

沙箱拦截必须翻译成与"没有权限"同源的错误：

```json
{"error":"sandbox_denied","resource":"D:/x/y","hint":"request_permission"}
```

不要裸 `Access is denied` / `EPERM`——否则 agent 会学成"绕过"（`mklink /J`、改 `.git`、换路径），一致就退化成"看起来一致"。

## 7. 验收（可执行）

同一组 20 条命令（覆盖 read/edit/execute/delete、越界路径、`.git` 写入、`git -c`、出网），sandbox on/off 各跑一次：

- **卡片序列逐条相同**；
- `Forbidden` 类在沙箱下多一条 `deny` 记录，且**没有卡**；
- 事件流里 request/decision 条数相同，差异只在 decision 来源。

落 `web/e2e`（真机），不进单测。

## 8. 与 sandboxd / microVM 的关系

| 层 | 内容 | 何时做 |
|---|---|---|
| D1 | 抽出 `sandboxd`：窄 API（`Create/Exec/Snapshot/Destroy/Policy` + 事件流），srt-win 是第一个 backend | 先做；与本文契约同期 |
| D2 | 接口按 E2B 语义设计（`create/run_code/files`），换 backend 不改业务代码 | 随 D1 |
| D3 | 给"不需要 Windows"的任务加 Linux microVM backend | 后置 |

参考：CubeSandbox（RustVMM+KVM，<60ms，E2B 兼容，Apache-2.0，13.6k★，v0.9.0）只能当 **Linux backend**：guest 只有 Linux、宿主需 KVM/PVM、`/data/cubelet` 要 XFS。它能把 P1/P2/P3/P4 整类问题归零（VM 自有 netns 与文件系统），但**不能承载 pieqi 自己的 dogfooding**（Windows 服务 + Playwright + PowerShell）。

## 9. 非目标

- 不做 Web IDE / 云桌面 / 录屏（ADR-0007）。
- 不把内核层拒绝做成第二张卡。
- 不追求"沙箱内 RCE 宿主"的绝对安全；承诺仍是"写限制 + 进程内工具面限制"。
- 不改 `completeTask` 判据（见 `notes/approval-miss-and-soft-complete.md`）。

## 10. 未定问题（需要拍板）

| # | 问题 | 影响 |
|---|---|---|
| O1 | 非沙箱模式是否也强制产出 request 事件（会改事件流体量与前端渲染） | §4 是否成立 |
| O2 | "永不可申请"清单的粒度：端点级还是能力级？谁维护 | P1–P3 是否真关死 |
| O3 | 新建任务页允许用户改租约根吗？改了就等于"可申请" | §5 |
| O4 | `OutOfLease` 的卡是否给"本会话都允许"（等价于扩大租约） | 交互负担 |
| O5 | Windows 侧 backend：继续 srt-win，还是 Job Object / AppContainer | D1 的实现 |
| O6 | 20 条验收样本从哪来（真实会话采样还是手写） | §7 是否可复现 |
