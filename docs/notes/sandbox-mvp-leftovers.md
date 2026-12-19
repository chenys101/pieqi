# 沙箱 MVP 3.4 遗留清单

记录日：2026-12-19。以下为计划 3.4 指定遗留项与 0.1–3.3 审计挂账的非阻塞项，不在 MVP 收口范围内关闭。

## 计划 3.4 指定

| 项 | 现状/原因 | 后续建议 |
|---|---|---|
| 8–10 并发压测 | 仅做过 5 并发相关单测/生命周期验证；3.2 未独立重跑 8–10 并发 | 真机多任务并发 + 模型限流/背压压测 |
| Go 宿主真实 ACP SDK 端到端集成 | 当前 ACPAgent 自实现协议/握手；真实 SDK 互操作未做 | 用官方 SDK 客户端做端到端回归 |
| `sandboxd Exec` 替换 transport | 生产直接使用 `internal/sandbox/pipe` Named Pipe；sandboxd 控制面尚未接入 Exec | sandboxd Exec 落地后替换/桥接 transport |
| auth 短期凭据 | 1.4 仍为私有根内宿主 auth 只读副本（随销毁删除） | 短期/可撤销凭据方案 |

## 3.2 计划项中本次未独立重复执行的真机复验

2026-12-19 方案 B 真机探针完成：`initialize → session/new → prompt`、Write/Read 工具、permission 放行、projects/tmp 可写、只读副本写入拒绝、清理后 `srt-win status` 无残留（Bash 工具另一次未留日志迭代通过；只读内容不变为程序断言未日志化）。以下 3.2 计划项未在本次探针中逐项独立重复，沿用此前单测/真机证据（见台账）：

- 多轮复用、取消 settle、TTL/重启孤儿销毁的真机重复验收；
- 项目根与 worktree 两布局 + 需求门真机端到端（含 `worktree=true`）；真实 fs-helper 回调下的 Write/Edit/Read/越界/SecretDeny；
- 5 并发无串线/管道抢占被拒/holder 杀树 exit26/大输出背压；
- 多次真机门后 `srt-win status` 对账与持久 grant 不残留（本次 Option B 探针已核对无残留）。

## 审计挂账（非阻塞）

- 本机无 gcc/CGO，`-race` 无法运行，待具备 cgo 环境补跑（transport 并发/阻塞取消等）。
- `.git` 路径读未拒；`readAllowed` 未筛 grant `Operation`；`Mode/MCP` 未进 `OpenParams`。
- 测试全局 provider 名清理、doctor 直路错误分支覆盖、`hasWriteCapabilitySID` 判据偏宽、`tok.IsElevated` 错误返回 false。
- 2.3 宿主 git 分类表边角（`config` 其余 scope/`tag --list pattern`/`--attr-source`/`--ext-diff`/`--textconv`/`grep -O`）。
- Option B 最终探针日志未包含 Bash 事件行（Bash 工具曾在前一迭代观测通过但未持久化证据）；只读副本「内容未变」仅程序断言未日志化；非法 `UserSID`/宿主 SID 错误分支覆盖略窄；非 Windows 测试依赖注入可移植性；传输配置重复 `EnsurePlaceholders`（幂等）；宿主 SID `uint32` 极端截断。
- `cmd/pieqi` 测试需要 `web/dist` 占位或先构建前端；`.tmp-g3c-optin-run/` 为既有未跟踪目录，未入库/未清理。

## 3.4 清理核验（2026-12-19）

- 已删除临时探针文件（未入库）与 scratch `D:/pieqi/data/.mvp-probe/`（含探针运行目录与日志）；已删除测试用 `web/dist/index.html` 占位。
- `srt-win status`：`persistent_grants.state=none`、`roots=[]`、`profile_grant.state=none`。
- `git status --short` 仅剩既有未跟踪 `.tmp-g3c-optin-run/`。
