# 确保本机 sandboxd 控制面可达（P0-4 运维兜底：幂等、只补拉起、不动已运行的实例）。
#
# 背景：sandbox.enabled=true 时 pieqi 启动装配会做 doctor 探针，其中
# controlplane.reachable 要 dial 本地命名管道；sandboxd 没跑 → doctor unhealthy →
# pieqi fail-closed 拒绝启动（:3000 起不来）。机器重启/进程退出后需要有人把它拉起来。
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

Say ("ensure-sandboxd: sandboxd 不可达 (pipe={0})，尝试拉起 ..." -f $PipeName)
if (Test-Path -LiteralPath $detached) {
    & cmd /c "`"$detached`""
} elseif (Test-Path -LiteralPath $exe -and (Test-Path -LiteralPath $sbxConfig)) {
    Start-Process -FilePath $exe -ArgumentList @('run', '--config', $sbxConfig) -WindowStyle Hidden
} else {
    Write-Host ("ensure-sandboxd: 缺少启动件: {0} / {1}" -f $detached, $exe)
    exit 1
}

$deadline = (Get-Date).AddSeconds($WaitSec)
while ((Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 500
    if (Test-PipeAlive $PipeName) {
        Say ("ensure-sandboxd: OK 已拉起 sandboxd (pipe={0})" -f $PipeName)
        exit 0
    }
}
Write-Host ("ensure-sandboxd: 拉起失败：{0}s 内 pipe 仍不可达 ({1})" -f $WaitSec, $PipeName)
Write-Host '  诊断：pieqi sandbox doctor；查看 %USERPROFILE%\.pieqi\sandbox\sandboxd.err.log'
exit 1
