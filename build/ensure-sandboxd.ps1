# 确保本机 sandboxd 控制面可达（P0-4 运维兜底：幂等、只补拉起、不动已运行的实例）。
#
# 背景：sandbox.enabled=true 时 pieqi 启动装配会做 doctor 探针，其中
# controlplane.reachable 要 dial 本地命名管道；sandboxd 没跑 → doctor unhealthy →
# pieqi fail-closed 拒绝启动（:3000 起不来）。机器重启/进程退出后需要有人把它拉起来。
#
# 2026-12-31：拉起通道改为 Explorer 转发（explorer.exe <sandboxd-detached.cmd>）：
#   - 在 WorkBuddy/Agent 会话等带 Job 的调用方里，直接 cmd/start 拉起的 sandboxd 会
#     继承调用方 Job，调用会话结束/运行时释放时被连坐硬杀（表现为状态文件残留
#     running、无日志、之后所有沙箱任务 controlplane_timeout）。
#   - Explorer 转发把新进程挂到常驻用户 shell 下，脱离调用方 Job（与 build\restart.bat
#     经 explorer 启动 pieqi 的方式一致）。
#   - sandboxd 的 stdout/stderr 追加重定向到 %USERPROFILE%\.pieqi\sandbox\sandboxd.log，
#     下次退出可查原因。
#
# 用法：
#   powershell -NoProfile -ExecutionPolicy Bypass -File build\ensure-sandboxd.ps1
#   ... -CheckOnly      # 只检查不拉起（preflight / 诊断）
#   ... -Quiet          # 静默输出（登录启动项用）
#   ... -ConfigPath <yaml> -PipeName <pipe>   # 隔离测试用
#
# 退出码：0 = sandboxd 可达（或 sandbox.enabled=false 无需）；1 = 不可达且拉起失败。
[CmdletBinding()]
param(
    [switch]$CheckOnly,
    [switch]$Quiet,
    [string]$ConfigPath = '',
    [string]$PipeName = '',
    [int]$WaitSec = 20
)

$ErrorActionPreference = 'Stop'

function Say([string]$msg) { if (-not $Quiet) { Write-Host $msg } }

if (-not $ConfigPath) { $ConfigPath = Join-Path $env:USERPROFILE '.pieqi\bin\config.yaml' }
if (-not (Test-Path -LiteralPath $ConfigPath)) {
    Say ("ensure-sandboxd: 配置文件不存在: {0}（按 sandbox 未启用处理）" -f $ConfigPath)
    exit 0
}

# 解析 sandbox 段：enabled 与 control_plane_pipe（不引入 YAML 依赖）。
$inSandbox = $false
$enabled = $false
$cfgPipe = ''
foreach ($line in (Get-Content -LiteralPath $ConfigPath -Encoding UTF8)) {
    if ($line -match '^sandbox:\s*(#.*)?$') { $inSandbox = $true; continue }
    if ($inSandbox -and $line -match '^\S') { break }
    if (-not $inSandbox) { continue }
    # 只认 sandbox 的直接子键（缩进恰为 2 空格）；g3c_audit.enabled 等嵌套键不算。
    if ($line -match '^  enabled:\s*(true|false)\b') { $enabled = ($Matches[1] -eq 'true') }
    if ($line -match '^  control_plane_pipe:\s*[''"]?([^''"#\s]+)[''"]?') { $cfgPipe = $Matches[1] }
}
if (-not $enabled) {
    Say 'ensure-sandboxd: sandbox.enabled=false，无需 sandboxd'
    exit 0
}
if (-not $PipeName) { $PipeName = $cfgPipe }
if (-not $PipeName) { $PipeName = '\\.\pipe\pieqi-sandboxd-mvp-3001' }
if ($PipeName -notmatch '^\\\\\.\\pipe\\') { $PipeName = '\\.\pipe\' + $PipeName }

function Test-PipeAlive([string]$name) {
    try {
        $pipes = [System.IO.Directory]::GetFiles('\\.\pipe\')
        return ($pipes -contains $name)
    } catch { return $false }
}

if (Test-PipeAlive $PipeName) {
    Say ("ensure-sandboxd: OK sandboxd 可达 (pipe={0})" -f $PipeName)
    exit 0
}

if ($CheckOnly) {
    Write-Host ("ensure-sandboxd: sandboxd 不可达 (pipe={0})" -f $PipeName)
    Write-Host '  sandbox.enabled=true 时 pieqi 启动会 fail-closed 拒绝启动。'
    Write-Host '  拉起：powershell -NoProfile -ExecutionPolicy Bypass -File build\ensure-sandboxd.ps1'
    Write-Host '        （或运行 %USERPROFILE%\.pieqi\bin\sandboxd-detached.cmd）'
    exit 1
}

$runDir = Join-Path $env:USERPROFILE '.pieqi\bin'
$detached = Join-Path $runDir 'sandboxd-detached.cmd'
$exe = Join-Path $runDir 'sandboxd.exe'
$sbxConfig = Join-Path $env:USERPROFILE '.pieqi\sandbox\sandboxd.json'
$logPath = Join-Path $env:USERPROFILE '.pieqi\sandbox\sandboxd.log'

Say ("ensure-sandboxd: sandboxd 不可达 (pipe={0})，尝试拉起 ..." -f $PipeName)
if (-not (Test-Path -LiteralPath $exe) -or -not (Test-Path -LiteralPath $sbxConfig)) {
    Write-Host ("ensure-sandboxd: 缺少启动件: {0} / {1}" -f $exe, $sbxConfig)
    exit 1
}
if (-not (Test-Path -LiteralPath $runDir)) { New-Item -ItemType Directory -Force -Path $runDir | Out-Null }

# 规范 launcher（幂等重写）：stdout/stderr 追加到日志，统一经 Explorer 转发脱离 Job。
# 路径用 %~dp0..\sandbox\... 相对 bin 解析（纯 ASCII，兼容中文用户名）。
$launcher = @(
    '@echo off',
    'cd /d "%~dp0"',
    'start "" /min cmd /c ""%~dp0sandboxd.exe" run --config "%~dp0..\sandbox\sandboxd.json" >> "%~dp0..\sandbox\sandboxd.log" 2>&1"'
)
Set-Content -LiteralPath $detached -Value ($launcher -join "`r`n") -Encoding ASCII -NoNewline

# 经 Explorer 转发（ShellExecute）挂到常驻用户 shell 下：直接 Start-Process/cmd 拉起的
# sandboxd 会继承调用方 Job，调用会话结束被连坐硬杀。
& explorer.exe $detached

$deadline = (Get-Date).AddSeconds($WaitSec)
while ((Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 500
    if (Test-PipeAlive $PipeName) {
        Say ("ensure-sandboxd: OK 已拉起 sandboxd (pipe={0})" -f $PipeName)
        exit 0
    }
}
Write-Host ("ensure-sandboxd: 拉起失败：{0}s 内 pipe 仍不可达 ({1})" -f $WaitSec, $PipeName)
Write-Host ("  诊断：pieqi sandbox doctor；查看 sandboxd 日志 {0}" -f $logPath)
exit 1
