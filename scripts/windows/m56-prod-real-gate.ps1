#requires -Version 5.1
<#
M5-6 production enabled=true real startup gate wrapper (explicit env gate,
temporary directory only).

Calls the gated Go test with PIEQI_M56_PROD_REAL_GATE=1, then verifies
read-only srt-win status and that .tmp-prod-real-gate was removed. It never
runs install, uninstall, profile grant, acl recover, service/registry/firewall
changes, and never starts/stops pieqi or touches port 3000.

Exit codes:
  0  M56_PROD_REAL_GATE_OK
  1  gate test or post-check failed
  2  preflight failed (missing srt-win or pre-existing .tmp-prod-real-gate)
#>
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$tempRoot = Join-Path $repoRoot '.tmp-prod-real-gate'
$srtWin = 'C:\ProgramData\pqsrt\srt-win.exe'

Write-Host ('M56_PROD_REAL_GATE repo=' + $repoRoot)
if (-not (Test-Path -LiteralPath $srtWin -PathType Leaf)) {
    Write-Host ('M56_PROD_REAL_GATE_FAIL srt-win missing: ' + $srtWin)
    exit 2
}
if (Test-Path -LiteralPath $tempRoot) {
    Write-Host ('M56_PROD_REAL_GATE_FAIL pre-existing temp root: ' + $tempRoot)
    exit 2
}

$prevGate = $env:PIEQI_M56_PROD_REAL_GATE
$exitCode = 1
try {
    $env:PIEQI_M56_PROD_REAL_GATE = '1'
    Push-Location -LiteralPath $repoRoot
    try {
        & go test ./internal/core -run '^TestM56ProdRealGate_ProductionEnabledRealStartup$' -count=1 -v -timeout 300s
        $exitCode = $LASTEXITCODE
    } finally {
        Pop-Location
    }
} catch {
    Write-Host ('M56_PROD_REAL_GATE_FAIL test invocation error: ' + $_.Exception.Message)
    $exitCode = 1
} finally {
    if ($null -eq $prevGate) {
        Remove-Item Env:PIEQI_M56_PROD_REAL_GATE -ErrorAction SilentlyContinue
    } else {
        $env:PIEQI_M56_PROD_REAL_GATE = $prevGate
    }
}

$statusOk = $true
try {
    $raw = & $srtWin status
    if ($LASTEXITCODE -ne 0) {
        $statusOk = $false
        Write-Host ('M56_PROD_REAL_GATE_STATUS_ERROR exit=' + $LASTEXITCODE)
    } else {
        $st = $raw | ConvertFrom-Json
        $p = [string]$st.user.persistent_grants.state
        $g = [string]$st.user.profile_grant.state
        Write-Host ('M56_PROD_REAL_GATE_STATUS persistent_grants.state=' + $p + ' profile_grant.state=' + $g)
        if ($p -ne 'none' -or $g -ne 'none') {
            $statusOk = $false
        }
    }
} catch {
    $statusOk = $false
    Write-Host ('M56_PROD_REAL_GATE_STATUS_ERROR ' + $_.Exception.Message)
}

$tempAbsent = -not (Test-Path -LiteralPath $tempRoot)
Write-Host ('M56_PROD_REAL_GATE_TEMP_ROOT_ABSENT=' + [string]$tempAbsent)

if ($exitCode -ne 0 -or -not $statusOk -or -not $tempAbsent) {
    Write-Host ('M56_PROD_REAL_GATE_FAIL exit=' + $exitCode + ' status_ok=' + [string]$statusOk + ' temp_absent=' + [string]$tempAbsent)
    exit 1
}
Write-Host 'M56_PROD_REAL_GATE_OK'
exit 0
