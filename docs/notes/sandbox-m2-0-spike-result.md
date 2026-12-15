# 沙箱 v5 M2-0 spike 结果（srt-win 能力验证）

- 日期：2026-12-15
- 工作树：`D:\code\go\pieqi-v5`（分支 `sandbox-v5`，基线 `4c4432d`）
- 范围：仅验证 M2-11（secret deny-read）与 M2-12a（G3-B 网络代理拒绝结构化事件）两个前置问题。
- 红线遵守：未执行 `srt-win install/uninstall/profile grant`、未创建/修改系统账户、未改防火墙/服务/WFP、
  未写真实 `~/.pieqi`、未重启/停止服务、未执行任何全局 ACL/系统状态修改、未 `git push`。

## 1. 结论速览

| 项 | 结论 | 原因 |
|---|---|---|
| `deny_read_supported` | **blocked（未验证，不得推断 true/false）** | 本机未安装/不可用 `srt-win.exe`，无法查 `--help`/子命令，也无法在受控临时目录执行 deny-read 探针 |
| `g3b_structured_event` | **blocked（未验证，不得推断 true/false）** | 同上，无法执行 `srt-win exec` 网络拒绝探针，无法观察拒绝输出形态 |
| `srt-win status` 版本/状态字段 | **blocked（命令不存在）** | `srt-win status` 退出码 1（命令未找到），无法读取 `user.exists/marker_version/wfp.state/allow_loopback/filters` |
| 真实系统/ACL/临时目录副作用 | **无** | 未创建任何临时目录（含 `.tmp-m2f-*`），未执行 `acl grant/revoke`，无需清理；无残留 |

> 结论：本次 spike 因环境缺少 `srt-win` 被阻塞（blocked），**未得出** srt-win 0.0.1 不支持或支持任一能力的结论。
> M2-0 仍为 M2-11/M2-12a 的硬前置；需在装有 `srt-win` 的主机（或恢复本机 srt-win 后）按最小验证范围重跑本 spike 并填写 true/false。

## 2. 环境可用性检查（实际命令与原始输出）

### 2.1 PATH 与命令查找

```text
$ cmd //c "where srt-win.exe"
信息: 用提供的模式无法找到文件。
EXIT=1

$ cmd //c "where srt-win"
信息: 用提供的模式无法找到文件。
EXIT=1

$ cmd //c "srt-win status"
'srt-win' 不是内部或外部命令，也不是可运行的程序
或批处理文件。
EXIT=1

$ cmd //c "srt-win --help"
'srt-win' 不是内部或外部命令，也不是可运行的程序
或批处理文件。
EXIT=1
```

命令行辅助确认：

```text
C:\ProgramData\pqsrt exists: False
HKLM:\SOFTWARE\pqsrt exists: False
Get-Command: not found
```

### 2.2 常见安装/部署位置递归搜索

以下只读搜索均**无输出**（未找到 `srt-win.exe`）：

```text
$ cmd //c "where /R D:\ srt-win.exe"
(无输出)

$ cmd //c "where /R C:\Users srt-win.exe"
(无输出)

$ cmd //c "where /R C:\Program Files srt-win.exe"
(无输出)

$ cmd //c "where /R C:\Program Files (x86) srt-win.exe"
(无输出)

$ cmd //c "where /R C:\ProgramData srt-win.exe"
(无输出)
```

说明：`docs/notes/windows-sandbox-spike.md` 记载的部署位置 `C:\ProgramData\pqsrt` 及 `HKLM:\SOFTWARE\pqsrt`
均不存在；`Get-Command srt-win.exe,srt-win` 未返回任何命令。

## 3. Q1：secret deny-read 能力（M2-11 前置）

- 计划检查项：`srt-win --help` / 可用子命令 / `docs/notes/windows-sandbox-spike.md` → 确认 0.0.1 CLI 是否提供
  deny-read 语义（或仅 `profile grant` 排除 / 仅写限制）。
- 实际结果：**blocked**。`srt-win` 命令不存在（见 §2.1），无法获取 `--help`/子命令清单，也无法在自建临时目录
  放置测试 secret 文件并执行沙箱账户读取探针。
- 文档核对（仅记录事实，不替代本次真机验证）：
  - `docs/notes/windows-sandbox-spike.md` 的 `acl grant` 示例只写了 `read`/`write` 授权形态与
    `--persistent/--sandbox-user-sid` 参数，未记录 `srt-win acl` 的 deny-read 子命令；
  - `docs/adr/0026-task-sandbox-and-workspace-isolation.md` 历史实测段落记录了 `denyRead 子目录读 READ DENIED`，
    但本次无法核实该历史观测对应的 CLI/库形态及当前 0.0.1 子命令，不据此下结论。
- 未执行：未创建临时目录、未写测试 secret、未执行 `acl grant/revoke`、未执行 `icacls`、未改任何账户/全局 ACL。
- 结论字段：`deny_read_supported: blocked`（原因：srt-win unavailable；未验证 true/false）。
- 后续重跑后的分支处置（条件性，非本次结论）：
  - 若后续真机验证为 **false**：M2-11 必须走 v5 回退——宿主秘密只留内存/管道、不落沙箱可读路径，
    并以否定探针验证「沙箱读凭据路径/常见落盘位置均失败/不存在」。
  - 若为 **true**：仍需按实现计划第 16 条验证 junction 真实目标 + 链接路径双 deny-read 等约束。

## 4. Q2：G3-B 网络代理拒绝结构化事件（M2-12a 前置）

- 计划检查项：按文档化 `srt-win exec` 方式（临时目录 cwd）执行不触网/被默认拒绝的外部域名或地址探针，
  记录退出码、stdout/stderr 关键片段，判断是否输出结构化事件（JSON/字段：host/port/rule/reason 等）或仅 stderr 文本。
- 实际结果：**blocked**。`srt-win` 命令不存在（见 §2.1），无法执行任何 `srt-win exec` 探针，未运行网络探针，
  未产生 stdout/stderr 或退出码样本，也未创建临时 cwd。
- 未执行：未执行 `srt-win exec`、未执行网络连接、未执行 `acl grant/revoke`。
- 结论字段：`g3b_structured_event: blocked`（原因：srt-win unavailable；未验证 true/false）。
- 后续重跑后的分支处置（条件性，非本次结论）：
  - 若后续真机验证为 **false**：M2-12a 只能标 `tool_best_effort`/stderr 归类，不能宣称 G3-B 结构化阻断，
    且必须回 v5 裁决（不静默降级）。
  - 若为 **true**：记录实际命令、退出码、可解析字段与样本，供 M2-12a 接入 `network_deny` 事件 schema。

## 5. `srt-win status` 与临时目录/清理结果

- `srt-win status`：**无法执行**（命令不存在，exit=1，输出见 §2.1）。因此 `user.exists`、`marker_version`、
  `wfp.state`、`allow_loopback`、`filters` 等字段均 **未观测（blocked）**；未调用任何 install/uninstall/profile 命令。
- 本次 M2-0 未创建任何临时目录（无 `D:\code\go\pieqi-v5\.tmp-m2f-*`，无系统临时目录探针目录），
  未做 `acl grant`，因此无需 `acl revoke`；无残留文件/ACL/进程。
- 工作树中仅新增本结果文档，未改动真实 `~/.pieqi`、未操作运行服务。

## 6. 未决项 / 重跑条件

1. 需在装有 `srt-win` 0.0.1 且具备已安装状态（或可完成最小验证）的主机重跑本 spike，补齐：
   `srt-win status` 字段、`srt-win --help`/子命令清单、临时目录 deny-read 读取探针、`exec` 网络拒绝 stdout/stderr/exit code。
2. 重跑时继续遵守最小验证红线：仅只读查询 + 针对自建临时目录的 `acl grant/revoke` 与目录内探针；
   不执行 `install/uninstall/profile grant`、不对 `C:\Users`/`~`/仓库/服务目录授权、不改系统账户/防火墙/服务；
   若遇需管理员/全局状态修改立即停止并记录 blocked。
3. 在 `deny_read_supported` / `g3b_structured_event` 得出 true/false 前，M2-11/M2-12a 不得假定能力已成立，
   也不得静默降级。
