# 沙箱宿主写入口盘点（M2-9e）

> **档 A（lean）历史口径提示**：本文记录的宿主凭据 / hook token / FsPathGuard / 需求集成 merge 等设计或验收结论属于 `sandbox-mvp/mvp` 阶段，本分支已剥离或改写；仅作追溯，不代表当前行为。当前口径见 `docs/notes/sandbox-mvp-v6-onepage.md` 顶部的档 A 说明。

- 范围：`internal/core`、`internal/agent`、`internal/api` 非测试 Go 文件中的宿主文件写操作
  （`os.WriteFile` / `os.Create` / `os.CreateTemp` / `os.OpenFile` / `os.Rename` / `os.Remove` /
  `os.RemoveAll` / `os.MkdirAll` / `os.MkdirTemp`，含经由 `writeFileSynced` / `renameWithRetry` 的间接写）。
- 基线：`D:\code\go\pieqi-v5` 分支 `sandbox-v5`，M2-9a～d 完成后（HEAD 见交付 commit）。
- 口径：`sandbox.enabled` 默认仍 `false`；非沙箱路径必须保持原写入行为不变；沙箱任务
  「任务工作区 / agent 私有配置」写入口必须经 Filesystem Service（`ValidateWrite/PutFile/
  EnsureDir/CreateFile/Delete/Rename` 同句柄校验）或明确 fail-closed。
- 分类：
  - **任务工作区-必须接服务**：任务 worktree/工作文件及需求 worktree 的宿主写入。
  - **agent 私有配置-必须接**：agent 自有目录/私有 HOME 下状态与会话数据的宿主写入。
  - **宿主私有-租约外**：`~/.pieqi`（dataRoot）下的配置/凭据/索引/快照/锁/日志/自重启文件、
    OS 设备等，明确不属任务租约，不纳入 Filesystem Service。
  - **测试-忽略**：本表已排除 `*_test.go`；测试夹具随各票单测构造。
- 测试漏报防护：`internal/api` 非测试代码**无**宿主文件写操作（只有 `os.Stat/os.ReadFile/os.Open` 读）。

## 逐条盘点

| 文件:行 | 用途 | 归类 | 处理结果 | G7 状态（M3-4） |
|---|---|---|---|---|
| `internal/core/attachments.go:78` | 建 `<dataRoot>/attachments` 目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/attachments.go:85` | 创建附件原子写临时文件（`CreateTemp`） | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/attachments.go:94` | 失败清理临时附件 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/attachments.go:103` | 临时附件 rename 到内容寻址目标 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/bots_store.go:56` | 建 bots 目录（dataRoot） | 宿主私有-租约外（凭据/绑定） | 保持原行为；宿主凭据/绑定不属任务租约 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/bots_store.go:302` | 删除 bot 凭据文件 | 宿主私有-租约外（凭据/绑定） | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/bots_store.go:330` | 写 bots 索引 tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/bots_store.go:333` | rename bots 索引 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checkpoint.go:116` | 建 checkpoint `pre/` 快照目录 | 宿主私有-租约外 | 保持原行为（M2-9c 明确快照存储不属租约） | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checkpoint.go:214` | 建 `turnN/` 快照目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checkpoint.go:227` | 写 deleted manifest（快照元数据） | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checkpoint.go:339` | RewindToTurn：目标工作区父目录 MkdirAll（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9c）**：沙箱分支经 `TaskFilesystem.WriteFile`（EnsureDir+PutFile 同句柄）；本行为非沙箱保留分支 | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/checkpoint.go:342` | RewindToTurn：写目标工作区文件（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9c）** | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/checkpoint.go:353` | RewindToTurn：删除目标工作区文件（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9c）**：沙箱经 `TaskFilesystem.Delete` | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/checkpoint.go:411` | RewindFileToTurn：目标工作区父目录 MkdirAll（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9c）** | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/checkpoint.go:414` | RewindFileToTurn：写目标工作区文件（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9c）** | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/checkpoint.go:424` | RewindFileToTurn：删除目标工作区文件（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9c）** | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/checkpoint.go:487` | Cleanup 删除任务 checkpoint 快照根 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checkpoint.go:504` | 快照拷贝建父目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checkpoint.go:507` | 快照拷贝写文件 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checks.go:248` | 建重跑 checks 审计目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checks.go:256` | 写 `checks.json` 审计 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/checks.go:292` | Cleanup 删除任务 checks 目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/hook_settings.go:54` | worktree 下 `.claude` 目录 MkdirAll（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9b）**：沙箱经 `WriteHookSettingsViaFS`→`TaskFilesystem.WriteFile`（EnsureDir 同句柄） | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/hook_settings.go:57` | 写 `.claude/settings.json`（非沙箱分支） | 任务工作区-必须接服务 | **本批已接（M2-9b）**：沙箱经 Filesystem Service；缺 provider/拒绝即 fail-closed | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/host_git.go:57` | 建宿主 git 空 hooks 目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/host_git.go:92` | 建宿主 git 隔离 config 根 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/host_git.go:95` | 建临时隔离 git config 目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/host_git.go:99` | 清理临时隔离 git config 目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/host_git.go:102` | 写空 global gitconfig | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/host_git.go:106` | 写空 system gitconfig | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/sandbox/env.go:149` | 沙箱启动期私有目录/gitconfig bootstrap（`BuildTaskEnv`：`os.MkdirAll` 建 private home/config/tmp，`os.WriteFile` 写 gitconfig global/system） | 宿主启动期初始化-租约外（非 agent 写入口） | **已复核（M2-9g）**：任务执行前宿主 bootstrap，不属 agent 写入口，保持原行为；`DataRoot` 模式下私有根仅由宿主按 `DataRoot` + 清洗后的 `TaskID` + `Attempt` 派生，拒绝同时传 `PrivateRoot` 覆盖；`WorkDir` 拒绝控制字符防 gitconfig 注入；测试覆盖宿主派生与注入拒绝 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/plan_docs_migrate.go:149` | 分支短名变化迁移 `docs/changes/<slug>` 父目录 MkdirAll | 任务工作区-必须接服务（需求/项目 worktree） | **已接（M2-9f）**：沙箱任务上下文经 `TaskFilesystem.EnsureDir`（Filesystem Service 父目录句柄逐级创建）；缺 provider/越界 fail-closed；非沙箱保留原 `os.MkdirAll` | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/plan_docs_migrate.go:152` | 分支短名变化 rename `docs/changes/<old>`→`<new>` | 任务工作区-必须接服务（需求/项目 worktree） | **已接（M2-9f）**：沙箱任务上下文经 `TaskFilesystem.Rename`（源/目标父句柄与源句柄同句柄校验）；缺 provider/越界 fail-closed；非沙箱保留原 `os.Rename` | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/preview.go:242` | 建 preview 日志目录（dataRoot） | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/preview.go:243` | 打开/追加 preview 日志（`OpenFile`） | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/project_lock.go:117` | 建 `<dataRoot>/locks` | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/project_lock.go:122` | 打开/创建项目锁文件 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/requirement_git.go:465` | 需求 worktree 清理时 `RemoveAll(wt)` | 任务工作区-必须接服务（需求 worktree 目录） | **已接（M2-9f）**：沙箱任务保留 `git worktree remove --force` 优先路径，失败回退删除改经 `TaskFilesystem.DeleteTree`（逐项 `FilesystemService.Delete` 同句柄校验，不跟随 reparse；`.git` 指针仍按 M2-5 deny-write）；缺 provider/越界 fail-closed，不回退裸 `os.RemoveAll`；非沙箱保留原逻辑 | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/core/restart_journal.go:115` | rename 自重启交接单 tmp→正式 | 宿主私有-租约外 | 保持原行为（`writeFileSynced`/`renameWithRetry` 见 helper） | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/restart_journal.go:116` | 失败清理交接单 tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/restart_journal.go:145` | 清理交接单 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/restart_journal.go:317` | rename 自重启 ready 文件 tmp→正式 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/restart_journal.go:318` | 失败清理 ready tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/restart_journal.go:326` | 清理 ready 文件 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/restart_journal.go:112,313` | 经 `writeFileSynced` 写交接单/ready tmp | 宿主私有-租约外 | 保持原行为（helper 落点 `task_store.go:536`） | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:213` | 清理上一轮 exe 备份 | 宿主私有-租约外（服务二进制/自重启） | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:214` | 当前 exe rename 成备份 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:225` | 回滚备份 rename 回 exe | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:324` | 清理 staged 二进制 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:343` | 写 staged tmp 二进制（`OpenFile`） | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:349,353,357` | 失败清理 staged tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:356` | rename staged tmp→最终 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart.go:584-590` | 失败路径 exe/备份/failed 互换 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart_unix.go:22` | 打开 `os.DevNull` | 宿主私有-租约外（OS 设备） | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/selfrestart_windows.go:30` | 打开 `os.DevNull` | 宿主私有-租约外（OS 设备） | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/session_map.go:120` | 建 session mapping 目录 | 宿主私有-租约外 | 保持原行为（当前未被调用，仍按宿主私有归类） | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/session_map.go:121` | 写 session mapping JSON | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/settings_store.go:357` | 建 settings 目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/settings_store.go:626` | 写 settings tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/settings_store.go:629` | rename settings tmp→正式 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/task_store.go:100` | 建 tasks 数据目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/core/task_store.go:536` | `writeFileSynced` 通用同步写 helper（当前调用方：`restart_journal.go` 宿主私有文件） | 宿主私有-租约外 | 保持原行为；未用于任务工作区写 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/acp_fs_guard.go:92` | ACP `WriteTextFile` 默认 guard 建父目录 | 任务工作区-必须接服务 / agent 私有配置-必须接 | **本批已接（M2-9a/9d）**：沙箱模式不再调用 guard.WriteTextFile，改走 `SandboxFileSystem`→`sandbox.TaskFilesystem`（EnsureDir/PutFile 同句柄）；本行仅非沙箱分支执行 | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/agent/acp_fs_guard.go:104` | ACP `WriteTextFile` 默认 guard 写文件 | 任务工作区-必须接服务 / agent 私有配置-必须接 | **本批已接（M2-9a/9d）**：沙箱走 Filesystem Service；非沙箱保持原行为 | 已接 fs-helper（M3-4：provider→TaskFilesystem→FsHelperService 子进程） |
| `internal/agent/claude/proc.go:105` | 建 claude-sdk-bridge 日志目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/claude/proc.go:108` | 打开/追加 bridge 日志（`OpenFile`） | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/model_catalog.go:351` | 删除模型清单磁盘缓存 | 宿主私有-租约外 | 保持原行为（pieqi 缓存） | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/model_catalog.go:438` | 建模型缓存目录 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/model_catalog.go:442` | 写模型缓存 tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/model_catalog.go:445` | rename 模型缓存 | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/model_catalog.go:446` | 失败清理模型缓存 tmp | 宿主私有-租约外 | 保持原行为 | 不适用（租约外/宿主私有，非沙箱代写入口） |
| `internal/agent/model_catalog.go:473` | 建模型探测临时工作目录（`os.TempDir()/pieqi-model-probe`） | 宿主私有-租约外（非任务上下文探测） | 保持原行为；非任务沙箱租约 | 不适用（租约外/宿主私有，非沙箱代写入口） |

## grep 命中但非写操作（注释）

| 文件:行 | 说明 |
|---|---|
| `internal/core/rename_windows.go:18` | 注释描述 `os.Rename` 瞬时错误，非写调用 |
| `internal/core/task_store.go:293-294` | 注释说明并发写/rename 风险，非写调用 |
| `internal/core/selfrestart.go:181` | 冻结纪律注释，非写调用 |
| `internal/core/sandbox_task_fs.go:14` | 注释说明 fail-closed，非写调用 |
| `internal/agent/acp_fs_sandbox.go:14` | 注释说明不回落裸 `os.WriteFile`，非写调用 |

## 后续票（未接项，不得漏报）

| 后续票（建议编号） | 范围 | 被盘点项 | 说明 |
|---|---|---|---|
| **M2-9f** | 需求/项目 worktree 宿主写入接 Filesystem Service | `internal/core/plan_docs_migrate.go:149`（MkdirAll）、`:152`（Rename）；`internal/core/requirement_git.go:465`（RemoveAll 需求 worktree 目录） | **已完成**：新增 `MigratePlanDocsOnBranchChangeWithFS` 与 `RequirementStore.SetSandboxFilesystemProvider`（需求含沙箱任务时自动走 FS，缺 provider fail-closed）；新增 `ReapRequirementWorktreesWithFS`，沙箱任务回退删除经 `TaskFilesystem.DeleteTree`。非沙箱路径行为不变；测试覆盖 fake/临时目录与 Windows 真实同句柄服务。 |
| **M2-9g** | 沙箱启动期私有目录/gitconfig bootstrap 复核（超出本次 grep 范围，补充观察） | `internal/sandbox/env.go` 的 `BuildTaskEnv`（`os.MkdirAll` 建 private home/config/tmp、`os.WriteFile` 写 gitconfig/global/system） | **已完成**：唯一处置＝「宿主启动期初始化、租约外，不属 agent 写入口」，不接 Filesystem Service、保持原行为。生产路径 `TaskRunner.buildSandboxTaskEnv` 改传 `DataRoot`，私有根只由宿主按 `DataRoot`+清洗 `TaskID`+`Attempt` 派生；`BuildTaskEnv` 拒绝 `DataRoot` 与 `PrivateRoot` 同传覆盖、拒绝 `WorkDir` 控制字符（防 gitconfig 注入）；单测证明路径派生/越界拒绝。`sandbox.enabled` 仍默认 false。 |

## 补充说明

- `internal/core/worktree.go`、`requirement_git.go` 等处经 `exec git` 子进程创建/合并/清理 worktree、refs；
  它们不是 `os.*` 直接写，未在本表 grep 行内展开，分别由 M2-6a Git 卫生/宿主 git 隔离与 M2-6b W2 检测覆盖；
  G7 真机门（M3-4）仍需按其设计清单复核。
- `internal/core/hook_settings.go` 与 `checkpoint.go` 的非沙箱分支保留原 `os.*` 代码（红线条 3：非沙箱行为与
  既有测试不变）；沙箱任务分支在进入前读取 `task.IsSandbox()` 并强制 Filesystem Service / fail-closed。
- 宿主私有凭据/绑定（`bots_store.go` 等）明确不属任务租约，不进入 Filesystem Service。

## M3-4（G7）fs-helper 同句柄服务接线状态

- 结论口径：**5 类业务写入口均已从同进程 `TaskFilesystem` 适配改为注入 provider → `FsHelperService` → 独立 `fs-helper` 子进程（窄协议 + 同句柄校验在 helper 内完成）**；缺 provider、非 helper-backed 实例、helper 崩溃/协议错误/超时一律 fail-closed，不回退同进程服务或裸 `os.*`。
- 逐类入口：
  1. **ACP `fs/write_text_file`**（`internal/agent/acp.go` / `SandboxFileSystem`、`internal/core/task_runner.go` `ensureACPSession`）：已接 fs-helper（M3-4）；`SessionConfig.SandboxFS` 仅由 provider 产出 helper-backed `TaskFilesystem` 适配，ACP 写入口在 `sandboxFS == nil` 时 fail-closed。
  2. **`hook_settings`**（`internal/core/hook_settings.go` `WriteHookSettingsViaFS` / `TaskRunner.injectHookSettings`）：已接 fs-helper（M3-4）；`.claude` 目录与 `settings.json` 经 helper `ensure_dir`/`put_file` 同句柄完成，失败 fail-closed。
  3. **checkpoint/rewind**（`internal/core/checkpoint.go` `RewindToTurn`/`RewindFileToTurn` + `FeedbackStore.SetSandboxFSProvider`）：已接 fs-helper（M3-4）；目标工作区写/删经 helper，宿主私有快照目录仍租约外保持原行为。
  4. **agent 私有配置**（`internal/agent/acp_fs_sandbox.go` 状态子目录策略 + `internal/sandbox/env.go` 私有 HOME）：已接 fs-helper（M3-4）；沙箱 ACP 写私有 HOME/状态子目录同样经 provider→helper，指令文件（`CLAUDE.md`/`agents/`/`commands/`）拒绝。
  5. **`plan_docs_migrate` / `requirement_git` worktree 管理面**（`internal/core/plan_docs_migrate.go:149/152`、`internal/core/requirement_git.go:465` + `RequirementStore.SetSandboxFSProvider`）：已接 fs-helper（M3-4）；`EnsureDir`/`Rename`/`DeleteTree` 经 helper，缺 provider/越界/拒绝 fail-closed。
- **M2-9g 沙箱启动期私有目录/gitconfig bootstrap**：仍为宿主启动期初始化、租约外，不属 agent 写入口；不接 fs-helper（不适用），保持原行为。
- **M0-5 `FsPathGuard` 临时防线**：仅保留为沙箱 ACP 写入口的路径形态预检/兜底，**不计入 G7 关闭**；真正授权与同句柄写入只由 fs-helper 完成。
- **M3-4 未关闭项 / 后续票（不得写「G7 已关闭」）**：
  - 生产 `SandboxFSProvider` 接线（`cmd/pieqi/main.go`）：`sandbox_leases` SQLite 持久化、LeasePlan 物化、`ForbiddenSet`/SecretDenies 注入、生产 `TokenFactory` 与真实 helper 可执行路径注入；当前生产默认无 provider → 沙箱任务 fail-closed（`sandbox.enabled` 仍默认 false）。
  - `DenyHolderPID` / 显式 deny-read/deny-write 生命周期（M2-11/M5）与 fs-helper 同句柄服务组合的实机复核。
  - 真实 srt-win 真机 G7 门（跨任务/越界/句柄校验在 OS 沙箱内的正反探针）未在本票执行（红线禁止执行机器级命令）；由 M3-7/上线门执行。
  - 受限令牌挂载：`FsHelperService`/provider 支持 per-Attempt `RestrictedAttemptToken`，但本机测试环境 `CreateProcessAsUser`（Go `SysProcAttr.Token`）启动子进程返回 `Access is denied`；单元测试通过显式 `TokenFactory` 关闭挂载验证协议/边界，真实部署需在 M5/真机门验证令牌可用性（不得静默降级为无令牌而不记录）。
- 详情/失败矩阵/测试证据见 `docs/notes/sandbox-m3-4-g7.md`。

