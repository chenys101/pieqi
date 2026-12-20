# 沙箱 MVP 3.2 私有根写授权（方案 B，2026-12-19 架构裁决）

- 裁决：**方案 B（最小写面）**。保留每任务私有根目录 `<dataRoot>/sandbox/tasks/<task>/attempt-<n>` 不变；不把整个 `TaskPrivateRoot` 授写；仅将 CodeBuddy 必需的状态写入子目录作为该 Attempt 的附加写根加入 `LeasePlan`，由宿主在物化前预建；auth/models/settings 等只读副本保持不可写。

## 最终允许写目录（每任务私有根内相对路径）

| 目录 | 用途 | 证据 |
|---|---|---|
| `home/.codebuddy/projects` | CodeBuddy ACP 会话 JSONL / 项目状态（`<projects>/<slug>/<session>.jsonl`） | 探针先前 `session/new` 报 `EPERM mkdir '~\.codebuddy\projects'`；仅加入该写根后 `initialize/session/new/prompt` 与 Write/Read 工具通过（最终日志）；Bash 工具另一次探针迭代通过（未留日志） |
| `tmp` | 任务临时目录（`BuildTaskEnv` 的 `TEMP/TMP/TMPDIR` 合同），仅任务内临时文件 | 探针 `srt-win exec` 写入验证可写；不属于只读配置 |

实现：`internal/sandbox/state_write_roots.go`（`TaskStateWriteRoots` 预建目录 0700 并返回绝对路径），生产 `cmd/pieqi/sandbox_wiring.go` 注入 `LeaseWriteRoots` = `WorktreePath` + 上述状态目录；worktree 布局另由 `internal/sandbox/lease_plan.go` 在判定 `LayoutWorktree` 后将 `<repo>/.git/worktrees/<id>`（由 `<worktree>/.git` 指针解析）作为该 Attempt 独占写根加入 LeasePlan（存在性校验、去重、进 ClaimRoot、随销毁撤销；`commondir`/`gitdir`/`config.worktree` 仍由 5 项 worktree overlay deny）。既有 `TransportFactory` 从 LeasePlan write grants 自动生成 `--write-root`。清理：这些写根属于本 Attempt 的 LeasePlan，`CleanupTask` 随租约/ACL 一并 revoke；私有根销毁仍整根删除。

## 仍保持只读（禁止进入写根）

- 宿主预置只读副本：`home/AppData/Local/CodeBuddyExtension/Data/Public/auth/Tencent-Cloud.coding-copilot.info`、`home/.codebuddy/models.json`、`home/.codebuddy/settings.json`；
- 隔离 git 配置：`gitconfig`、`gitconfig-system`（`safe.directory` 值以 git config 语法引用/转义，精确指向该任务 workDir）；
- 私有根内其余目录：`home/`、`.claude/`、`.config/`、`.cache/`、`.local/share/`、`AppData/Roaming`、`AppData/Local`（除只读 auth 文件外）等。

## 真机探针证据（2026-12-19）

- 临时 gated 探针（未入库，跑后已删）；scratch 日志 `D:/pieqi/data/.mvp-probe/optb-final.log`（访问结束后清理）。
- 写根仅 `workDir` + `home/.codebuddy/projects` + `tmp`：最终探针日志（`optb-final.log`，已随 scratch 清理）记录 `OPEN_OK`（约 6.94s）、`PROMPT_ERR=<nil>`、Write/Read 工具返回 `PROBE_OPTION_B_OK`、permission `Write` 自动放行成功；Bash 工具（`echo PROBE_TOOL_OK`）在前一探针迭代观测通过但未留存日志，不列为最终日志证据。
- `srt-win exec --write-restricted-token --held-by <holder> --write-root ...` 边界核验（日志 `EXEC_CHECK write-projects-allowed/write-tmp-allowed ok=true`、`write-readonly-denied-models.json/settings.json/Tencent-Cloud.coding-copilot.info ok=false`）：projects/tmp 写入成功；只读副本写入被拒；内容未变为探针程序内断言（日志未单列字节比对）。
- 清理：探针 `RevokeWrite` 全部成功；`srt-win status` `persistent_grants.state=none`、`roots=[]`、`profile_grant.state=none`。
