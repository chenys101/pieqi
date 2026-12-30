# Provision the pinned chromium-headless-shell for sandbox browser e2e.
# Pure ASCII: Windows PowerShell 5.1 parses UTF-8 without BOM as ANSI (GBK).
#
# Why headless shell: full Chrome/Chromium runs a blank-password probe
# (LogonUser with empty password) on every fresh profile on non-domain Windows;
# each probe = one 4625 failed logon; 10/10min locks the shared srt-sandbox
# account and fail-closes every sandbox task. headless shell has no
# chrome/browser password manager and never probes (verified 26+ cold launches).
#
# The expected SHA-256 is pinned in the repo manifest
# (internal/sandbox/e2e_browser_manifest.json). The launcher and the status
# endpoint verify the binary against it, so a redirected settings path cannot
# execute arbitrary code.
#
# Usage (host side, no elevation needed for the default dest):
#   powershell -NoProfile -ExecutionPolicy Bypass -File build\provision-e2e-browser.ps1 -Dest E:\appData\pieqi\e2e-browser
#   powershell -NoProfile -ExecutionPolicy Bypass -File build\provision-e2e-browser.ps1 -Dest E:\appData\pieqi\e2e-browser -CheckOnly
#
# After provisioning: set the same path in Settings page -> sandbox browser e2e
# (settings.json e2e_browser_path). pieqi injects it into sandbox tasks as
# PIEQI_E2E_BROWSER; web/e2e/run-sandbox.mjs is the only sanctioned entry.

param(
    [string]$Dest = (Join-Path $env:ProgramData 'pieqi\e2e-browser'),
    [string]$Source = '',
    [switch]$CheckOnly
)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
if (-not $Source) {
    $Source = Join-Path $repoRoot 'build\.hs-probe\chrome-headless-shell-win64'
}
$manifestPath = Join-Path $repoRoot 'internal\sandbox\e2e_browser_manifest.json'
$manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
$exeName = $manifest.exe
$expected = $manifest.sha256.ToLower()

function Get-Sha256([string]$path) {
    $h = [System.Security.Cryptography.SHA256]::Create()
    $f = [System.IO.File]::OpenRead($path)
    try { return ([BitConverter]::ToString($h.ComputeHash($f)) -replace '-', '').ToLower() }
    finally { $f.Dispose(); $h.Dispose() }
}

$destExe = Join-Path $Dest $exeName

if ($CheckOnly) {
    if (-not (Test-Path -LiteralPath $destExe)) {
        Write-Output "CHECK=missing exe=$destExe"
        exit 1
    }
    $actual = Get-Sha256 $destExe
    if ($actual -ne $expected) {
        Write-Output "CHECK=hash_mismatch expected=$expected actual=$actual"
        exit 1
    }
    Write-Output "CHECK=ok rev=$($manifest.revision) version=$($manifest.version) exe=$destExe"
    exit 0
}

# Idempotent: already provisioned with the pinned hash -> nothing to do.
if (Test-Path -LiteralPath $destExe) {
    $actual = Get-Sha256 $destExe
    if ($actual -eq $expected) {
        Write-Output "PROVISION=already_ok rev=$($manifest.revision) dest=$Dest"
        exit 0
    }
    Write-Output "Existing dest hash mismatch; re-provisioning."
}

$srcExe = Join-Path $Source $exeName
if (-not (Test-Path -LiteralPath $srcExe)) {
    Write-Output "ERROR: source exe not found: $srcExe"
    Write-Output "Download chromium-headless-shell rev $($manifest.revision) (Playwright $($manifest.playwright)) into build\.hs-probe\chrome-headless-shell-win64 first."
    exit 2
}
$srcHash = Get-Sha256 $srcExe
if ($srcHash -ne $expected) {
    Write-Output "ERROR: source hash mismatch (expected=$expected actual=$srcHash). Refusing to provision."
    exit 2
}

New-Item -ItemType Directory -Path $Dest -Force | Out-Null
# Copy the full runtime tree (exe + pak/dll resources); robocopy exit codes 0-7 are success.
$rc = Start-Process -FilePath robocopy -ArgumentList @($Source, $Dest, '/E', '/NFL', '/NDL', '/NJH', '/NJS', '/NP') -Wait -PassThru -NoNewWindow
if ($rc.ExitCode -ge 8) {
    Write-Output "ERROR: robocopy failed exit=$($rc.ExitCode)"
    exit 3
}
$destHash = Get-Sha256 $destExe
if ($destHash -ne $expected) {
    Write-Output "ERROR: dest hash mismatch after copy (expected=$expected actual=$destHash)"
    exit 3
}

# ACL hardening: sandbox account read+execute only, explicit write deny.
# Failures here are warnings (e.g. account absent on machines without sandbox):
# the WRITE_RESTRICTED token already blocks sandbox writes outside write roots.
$sandboxUser = 'srt-sandbox'
$icacls = Get-Command icacls.exe -ErrorAction SilentlyContinue
if ($icacls) {
    & icacls.exe $Dest /grant "${sandboxUser}:(OI)(CI)RX" | Out-Null
    if ($LASTEXITCODE -ne 0) { Write-Output "WARN: icacls grant RX failed (exit=$LASTEXITCODE)" }
    & icacls.exe $Dest /deny "${sandboxUser}:(OI)(CI)(WD,AD,DE,WEA,WA)" | Out-Null
    if ($LASTEXITCODE -ne 0) { Write-Output "WARN: icacls deny write failed (exit=$LASTEXITCODE)" }
} else {
    Write-Output 'WARN: icacls.exe not found; skipping ACL hardening'
}

Write-Output "PROVISION=ok rev=$($manifest.revision) version=$($manifest.version) dest=$Dest"
Write-Output "NEXT: set e2e_browser_path=$Dest in Settings page (sandbox browser e2e)."
exit 0