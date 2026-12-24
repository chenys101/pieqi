# 立项：Agent worktree —— pieqi 只建议，不定死各家策略

| 字段 | 值 |
|---|---|
| 状态 | **已落地**（需求分支 `req/bb2f5ab5`；2026-12-23 调整为仓库外同级） |
| 登记日 | 2026-11-05 |
| 相关 | ADR-0016（GOTMPDIR 工作区）；V2.0.1 终验「后端票单测 Access is denied」复盘 |

## 问题

pieqi 是编排层，不是 coding agent。旧默认把 git worktree 建在 `~/.pieqi/worktrees/<task>`，再把 Cursor/dsh/Claude 的 **cwd** 指过去。

真实 agent 的沙箱可写根通常是**用户打开的项目仓**。仓外 cwd → `go` work dir / `t.TempDir()` 拒写。  
各宿主还有自己的约定（Cursor：`~/.cursor/worktrees`；dsh：不建 worktree，只用给定 cwd）。**pieqi 不该代替它们定落点。**

## 定案

| 项 | 结论 |
|---|---|
| 角色 | pieqi **只建议**隔离目录；可用 `use_worktrees: false` 完全交给宿主 |
| 默认路径（`use_worktrees: true` 且 `worktree_base` 空） | **仓库外同级 `<RepoPath>.worktrees/<taskID>`**（`<repo父目录>/<repo名>.worktrees`，通用名，非 `.pieqi` 品牌目录） |
| `worktree_base` 非空 | 覆盖根（`<base>/<projectID?>/<taskID>`） |
| `use_worktrees: false` | **不建** git worktree；`WorktreePath = ProjectPath` |
| `~/.pieqi` | 只放 tasks / logs / db / settings，不当 agent 源码 cwd |
| Cleanup | 不得删项目根；仅移除独立 worktree 路径与 `task/<taskID>` 分支（兼容旧 `pieqi/<taskID>`） |
| 旧仓内目录 | `<RepoPath>/.worktrees` 仅作历史兼容：巡检提示残留、清理边界仍允许旧路径；新 worktree 不再写入 |

## 为什么从仓内移到仓库外同级（2026-12-23）

原方案把 worktree 放在仓内 `<Repo>/.worktrees/`，是为了让「agent 沙箱可写根 = 项目仓」时 worktree 天然在沙箱内。
但 pieqi 自己的 project_root 沙箱布局把 `<Repo>/.worktrees` 列为 overlay deny-write 目录，`srt-win acl stamp/restore`
会对该目录做 ACL 继承传播：目录越大越慢（实测 34 个旧 worktree、约 8.9 万文件时单次数十秒，doctor 清理 15s 超时），
且 worktree 内的 junction（如 `web/node_modules`）会触发硬链接 fail-closed。仓库外同级的 `<Repo>.worktrees`
不进入项目根，仓内 overlay 目录保持为空占位（毫秒级）；worktree 布局的沙箱任务仍以 worktree 路径为写根授权，
隔离边界由写根决定，不依赖该目录在仓内。

历史兼容：旧的仓内 `<Repo>/.worktrees` 不会被自动搬迁；清理边界（`ProjectWorktreeRoots`）同时允许新基目录与旧
`<Repo>/.worktrees`，巡检（`worktrees_ignored`）会在旧目录仍存在时提示清理。

## 与编译权限

worktree 布局下沙箱写根就是 worktree 本身（仓库外同级），`srt-win exec --write-root` 会为其授权；非沙箱模式下
cursor/agent 的 cwd 同样指向该 worktree 绝对路径。再配合 ADR-0016（`GOTMPDIR` 在工作区内）即可编过。  
`t.TempDir()` 仍可能撞系统 `%TEMP%`——那是单测环境变量问题，与「是否拷源码」无关。

## 非目标

- 不模仿 Cursor 把默认指到 `~/.cursor/worktrees`
- 不取消「可选的」git worktree 并行隔离
