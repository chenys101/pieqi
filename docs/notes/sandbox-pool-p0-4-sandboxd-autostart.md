# 沙箱预热池 P0-4：sandboxd 登录自启与启动兜底

日期：2026-12-29
范围：运维兜底（不改 sandboxd daemon 产品语义，不注册 Windows 服务/计划任务）。
状态：已完成并验证。

## 1. 问题

- `sandbox.enabled=true` 时，pieqi 启动装配会跑 doctor 探针；其中 `controlplane.reachable`
  要 dial 本地命名管道（运行位 `control_plane_pipe: '\\.\pipe\pieqi-sandboxd-mvp-3001'`）。
  **sandboxd 没跑 → doctor unhealthy → pieqi fail-closed 拒绝启动**，`:3000` 起不来。
- 运行位没有登录自启：Startup 目录为空、HKCU Run 为空、无相关计划任务；
  机器重启或 sandboxd 退出后必须手动执行 `~/.pieqi/bin/sandboxd-detached.cmd`。
- 12-28 期间 sandboxd 退出过一次（controlplane timeout），隔离实例因此 fail-closed；
  主服务重启前若 sandboxd 仍不可达也会起不来。

## 2. 方案（两条都做）

### 2.1 登录启动项（Windows「启动项」方式）

- 入口：`%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\pieqi-stack.cmd`
  （由 `build/install-autostart.ps1` 幂等写入，指向仓库 `build\autostart-stack.bat`）。
- 链路：`build/autostart-stack.bat`（纯 ASCII）
  1. 调 `build/ensure-sandboxd.ps1 -Quiet` 确保 sandboxd 管道可达；
  2. 若 `:3000` 已在监听则直接退出（不扰动健康实例）；
  3. 否则用 `~/.pieqi/bin/pieqi-detached.cmd`（explorer 转发）拉起 pieqi。
- 不改运行位 `config.yaml`（不经过 `restart.bat` 的配置覆盖路径），
  避免灰度参数（`pool_enabled: true, pool_size: 1, pool_ttl: 10m`）被旧仓库配置冲掉。

### 2.2 拉起脚本 + 启动检查提示

| 文件 | 作用 |
|---|---|
| `build/ensure-sandboxd.ps1` | 幂等确保 sandboxd 可达：解析 `config.yaml` 的 `sandbox.enabled` / `control_plane_pipe`（只认 2 空格直接子键，避免误读 `g3c_audit.enabled`）；管道不存在则拉起 `~/.pieqi/bin/sandboxd-detached.cmd` 并等待管道就绪（默认 20s）。退出码 0=可达/无需，1=不可达且拉起失败。`-CheckOnly` 只检查不拉起。 |
| `build/autostart-stack.bat` | 登录启动链路入口（ensure sandboxd → 按需拉起 pieqi）。 |
| `build/install-autostart.ps1` | 安装/修复 Startup 转发项（幂等）。 |
| `build/restart.bat` | 启动 pieqi 前增加 STEP 3.5：调 `ensure-sandboxd.ps1`，失败则报错退出（不启动必挂的实例）。 |
| `build/deploy.ps1` | 投递/重启前确保 sandboxd 可达，失败终止发布。 |
| `build/preflight.ps1` | 只读检查新增 `sandbox_enabled` / `sandboxd_alive`；启用沙箱但管道不可达时给出明确原因与拉起命令（不自动拉起）。 |
| `cmd/pieqi/main.go` | 启动装配失败的 Fatal 文案补充提示：doctor 报 `controlplane.reachable` 时先运行 `build\ensure-sandboxd.ps1` 或 `sandboxd-detached.cmd`。 |

边界说明：`sandboxd/daemon` 自身仍**不注册服务/登录自启**（遵守 `docs/notes/sandbox-m5-6-daemon-host.md` 的产品边界）；
登录自启属于运维层，由仓库脚本 + 用户 Startup 项承担。

## 3. 验证记录（2026-12-29 本机）

1. `powershell -NoProfile -ExecutionPolicy Bypass -File build\ensure-sandboxd.ps1`
   → `ensure-sandboxd: OK sandboxd 可达 (pipe=\\.\pipe\pieqi-sandboxd-mvp-3001)`，退出码 0。
2. `... ensure-sandboxd.ps1 -PipeName '\\.\pipe\definitely-not-exist-xyz' -CheckOnly`
   → 明确输出「sandboxd 不可达 + pieqi 启动会 fail-closed + 拉起命令」，退出码 1。
3. **真实恢复实测**：停掉 sandboxd（PID 13272）→ 管道消失 → 运行 `ensure-sandboxd.ps1`
   → 自动拉起新 sandboxd（PID 23092）→ 管道恢复，期间 `:3000` `/api/tasks` 仍 200。
4. `build\autostart-stack.bat` 空跑（sandboxd 与 `:3000` 都在）：退出码 0，
   `:3000` 监听 PID 18740 前后不变，sandboxd 未被扰动。
5. `build\preflight.ps1`：输出 `sandbox_enabled True`、`sandboxd_alive True`。
6. Startup 项已落盘：`...\Startup\pieqi-stack.cmd`（152 字节，`call "D:\code\go\pieqi\build\autostart-stack.bat"`）。
7. 未做项（需真实重启机器验证）：重启后登录自动拉起 sandboxd + pieqi。
   脚本链路各段已分别验证，重启后可按第 4 节核对。

## 4. 重启后核对清单

```powershell
# 1) 管道在听
[System.IO.Directory]::GetFiles('\\.\pipe\') | Where-Object { $_ -match 'pieqi-sandboxd' }
# 2) :3000 在听 + API 200
Invoke-RestMethod http://127.0.0.1:3000/api/tasks
# 3) preflight 里 sandboxd_alive True
powershell -NoProfile -ExecutionPolicy Bypass -File build\preflight.ps1
```

若失败：先跑 `build\ensure-sandboxd.ps1` 看报错，再跑 `pieqi sandbox doctor`；
sandboxd 日志在 `%USERPROFILE%\.pieqi\sandbox\sandboxd.err.log`。

## 5. 回退 / 关闭

- 只关登录自启：删除 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\pieqi-stack.cmd`。
- 运行位临时绕过沙箱：`config.yaml` 设 `sandbox.enabled: false` 并重启（会关闭全部沙箱能力，不推荐）。

## 6. 2026-12-31 补丁：Explorer 转发 + 日志 + 运行时自愈

当日 sandboxd 两次退出（11:18 / ~15:33）：都是硬杀（`lifecycle-state.json` 残留 `running`、无 WER、
无日志），之后所有沙箱任务 `controlplane.reachable` 超时 fail-fast；其中 15:33 那次是上一个
WorkBuddy 对话 `15:02` 用 `cmd //c sandboxd-detached.cmd` 拉起 sandboxd——`start /min` 不脱离
Windows Job，对话运行时释放（15:33:39）时被连带终止。

- `build/ensure-sandboxd.ps1`：拉起通道改为 `explorer.exe sandboxd-detached.cmd`（挂到常驻用户
  shell 下，脱离调用方 Job；与 `restart.bat` 启动 pieqi 同一通道）；幂等重写 launcher 并把
  sandboxd 的 stdout/stderr 追加重定向到 `%USERPROFILE%\.pieqi\sandbox\sandboxd.log`。
- pieqi 运行时（`internal/core/sandboxd_selfheal.go` + `cmd/pieqi/sandboxd_ensure*.go`）：
  - `ensureDoctorFresh`：doctor 因 `controlplane_timeout` / `controlplane_unreachable` 判不健康时，
    自动拉起同目录 `sandboxd.exe`（配置 `<dataRoot>/sandbox/sandboxd.json`，日志同上）并复验一次，
    成功则任务继续；失败保持 fail-closed；两次拉起间有 10s 冷却。
  - 后台看门狗（默认 20s，`AttachTaskRunner` 启动、`Close` 停止）：轻量 Dial 控制面管道，不可达
    即尝试拉起，避免「sandboxd 死了但无任务触发 → 长期失联」。
  - 自愈钩子由 `SandboxdProbe` / `SandboxdEnsure` 注入，测试用 fake，nil 禁用。
