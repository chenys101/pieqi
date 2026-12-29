# 安装/修复登录自启项（P0-4）：在当前用户 Startup 目录写入 pieqi-stack.cmd。
# 只写一个指向仓库 build\autostart-stack.bat 的转发脚本（幂等；不注册 Windows 服务/计划任务）。
#
# 用法：powershell -NoProfile -ExecutionPolicy Bypass -File build\install-autostart.ps1
[CmdletBinding()]
param([string]$Repo = '')

$ErrorActionPreference = 'Stop'
if (-not $Repo) { $Repo = Split-Path -Parent $PSScriptRoot }
$target = Join-Path $Repo 'build\autostart-stack.bat'
if (-not (Test-Path -LiteralPath $target)) {
    Write-Error "missing autostart script: $target"
    exit 1
}
$startup = [Environment]::GetFolderPath('Startup')
if (-not $startup) { $startup = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Startup' }
if (-not (Test-Path -LiteralPath $startup)) { New-Item -ItemType Directory -Force -Path $startup | Out-Null }
$entry = Join-Path $startup 'pieqi-stack.cmd'
$content = "@echo off`r`nREM P0-4 logon autostart entry: delegate to repo script (sandboxd ensure + pieqi start).`r`ncall `"$target`"`r`n"
Set-Content -LiteralPath $entry -Value $content -Encoding ASCII -NoNewline
Write-Host ("installed: {0} -> {1}" -f $entry, $target)
