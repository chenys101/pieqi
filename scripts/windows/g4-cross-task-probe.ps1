#requires -Version 5.1
<#
G4 real-machine cross-task isolation probe (srt-win ACL + junction).
Operates only under -TempRoot inside D:\code\go\pieqi-v5\.tmp-m3-gates.
Same PowerShell process PID is the grant holder from grant -> exec -> revoke/forget.
#>
[CmdletBinding()]
param(
    [string]$TempRoot = 'D:\code\go\pieqi-v5\.tmp-m3-gates\g4'
)
$ErrorActionPreference = 'Stop'
function Get-OutputSummary {
    param([string]$Text)
    if ($null -eq $Text) { return '' }
    $one = ($Text -replace '\s+', ' ').Trim()
    if ($one.Length -gt 500) { $one = $one.Substring(0, 500) + '...' }
    return $one
}
function ConvertTo-JsonLiteral {
    param([string]$Value)
    $escaped = $Value.Replace('\', '\\').Replace('"', '\"')
    return '"' + $escaped + '"'
}
$TempRoot = [System.IO.Path]::GetFullPath($TempRoot)
$rootPrefix = [System.IO.Path]::GetPathRoot($TempRoot)
if ([string]::IsNullOrWhiteSpace($TempRoot) -or $TempRoot.Length -le $rootPrefix.Length) { Write-Output 'G4_FAIL unsafe TempRoot'; exit 2 }
if (Test-Path -LiteralPath $TempRoot) { Write-Output ('G4_FAIL TempRoot already exists: ' + $TempRoot); exit 2 }
$SrtWin = $null
$candidate = 'C:\ProgramData\pqsrt\srt-win.exe'
if (Test-Path -LiteralPath $candidate -PathType Leaf) { $SrtWin = $candidate } else {
    $found = Get-Command 'srt-win.exe' -ErrorAction SilentlyContinue
    if ($null -ne $found) { $SrtWin = $found.Source }
}
if ($null -eq $SrtWin) { Write-Output 'G4_FAIL srt-win.exe not found'; exit 2 }
$script:SrtWinPath = $SrtWin
$cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
$workA = Join-Path $TempRoot 'workA'
$workB = Join-Path $TempRoot 'workB'
$homeDir = Join-Path $TempRoot 'home'
$juncB = Join-Path $workA 'juncB'
$okFile = Join-Path $workA 'ok.txt'
$badFile = Join-Path $workB 'bad.txt'
$bad2File = Join-Path $juncB 'bad2.txt'
$readFile = Join-Path $homeDir 'read.txt'
$homeWriteFile = Join-Path $homeDir 'ro.txt'
$script:Failed = $false
$script:FailReasons = New-Object System.Collections.ArrayList
$script:CleanupErrors = New-Object System.Collections.ArrayList
$script:Sid = $null
function Add-Failure { param([string]$Reason) $script:Failed = $true; [void]$script:FailReasons.Add($Reason); Write-Output ('G4_FAIL_REASON ' + $Reason) }
function Add-CleanupError { param([string]$Message) [void]$script:CleanupErrors.Add($Message); Write-Output ('G4_CLEANUP_ERROR ' + $Message) }
function Invoke-SrtWin {
    param([Parameter(Mandatory = $true)][string[]]$Arguments, [string]$StdIn)
    $code = -1
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $raw = @()
    try {
        if ($PSBoundParameters.ContainsKey('StdIn') -and $null -ne $StdIn) { $raw = @($StdIn | & $script:SrtWinPath @Arguments 2>&1) } else { $raw = @(& $script:SrtWinPath @Arguments 2>&1) }
        $code = $LASTEXITCODE
    } finally { $ErrorActionPreference = $prevEap }
    if ($null -eq $code) { $code = -1 }
    $parts = New-Object System.Collections.ArrayList
    foreach ($item in $raw) {
        if ($item -is [System.Management.Automation.ErrorRecord]) { [void]$parts.Add($item.Exception.Message) } else { [void]$parts.Add([string]$item) }
    }
    return [pscustomobject]@{ ExitCode = [int]$code; Output = [string]($parts -join "`n") }
}
function Invoke-SandboxShell {
    param([string]$WriteRoot, [Parameter(Mandatory = $true)][string]$ShellCommand)
    $base = @('exec', '--quiet', '--allow-loopback', '--write-restricted-token', '--held-by', "$PID")
    if (-not [string]::IsNullOrWhiteSpace($WriteRoot)) { $base += @('--write-root', $WriteRoot) }
    $base += @('--', $cmdExe, '/c', $ShellCommand)
    return Invoke-SrtWin -Arguments $base
}
function Show-Case { param([string]$Name, [string]$Expect, $Result) Write-Output ('G4_CASE {0} expect={1} exit={2} output=[{3}]' -f $Name, $Expect, $Result.ExitCode, (Get-OutputSummary $Result.Output)) }
function Expect-Zero { param([string]$Name, $Result) Show-Case $Name 'exit=0' $Result; if ($Result.ExitCode -ne 0) { Add-Failure ($Name + ' expected exit 0, got ' + $Result.ExitCode) } }
function Expect-NonZero { param([string]$Name, $Result) Show-Case $Name 'exit!=0' $Result; if ($Result.ExitCode -eq 0) { Add-Failure ($Name + ' expected non-zero, got exit 0') } }
function Test-SandboxAclText {
    param([string]$PathValue)
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $text = @(& icacls $PathValue 2>&1) -join "`n"
    $ErrorActionPreference = $prevEap
    $matched = ($text -match 'srt-sandbox|sandbox-runtime-users|S-1-0-')
    return [pscustomobject]@{ Text = $text; HasSandbox = [bool]$matched }
}
$setupError = $null
try {
    New-Item -ItemType Directory -Path $workA, $workB, $homeDir -Force | Out-Null
    [System.IO.File]::WriteAllText($readFile, "G4_HOME_READ`r`n", [System.Text.Encoding]::ASCII)
    [System.IO.File]::WriteAllText((Join-Path $workB 'host.txt'), "G4_HOST_B`r`n", [System.Text.Encoding]::ASCII)
    $st0 = Invoke-SrtWin -Arguments @('status')
    if ($st0.ExitCode -ne 0) { throw ('status failed: ' + (Get-OutputSummary $st0.Output)) }
    $stObj = $st0.Output | ConvertFrom-Json
    $sid = [string]$stObj.user.marker_user_sid
    $script:Sid = $sid
    if ([string]::IsNullOrWhiteSpace($sid)) { throw 'missing marker_user_sid' }
    Write-Output ("G4_HOST host_pid={0} sid={1} persistent={2} profile={3}" -f $PID, $sid, $stObj.user.persistent_grants.state, $stObj.user.profile_grant.state)
    $grantJson = '{"write":[' + (ConvertTo-JsonLiteral $workA) + '],"read":[' + (ConvertTo-JsonLiteral $homeDir) + ']}'
    $grant = Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $grantJson
    Show-Case 'grant_persistent_workA_home' 'exit=0' $grant
    if ($grant.ExitCode -ne 0) { throw ('acl grant failed: ' + (Get-OutputSummary $grant.Output)) }
    $aclA = Test-SandboxAclText $workA
    $aclB = Test-SandboxAclText $workB
    Write-Output ("ICACLS_WORKA_HAS_SANDBOX=" + $aclA.HasSandbox)
    Write-Output ("ICACLS_WORKB_HAS_SANDBOX=" + $aclB.HasSandbox)
    Write-Output ("ICACLS_WORKB_RAW=" + (Get-OutputSummary $aclB.Text))
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G4_OK>"' + $okFile + '"')
    Expect-Zero 'write_workA_ok_with_writeroot_A' $r
    if (-not (Test-Path -LiteralPath $okFile)) { Add-Failure 'workA ok.txt not created' } else { Write-Output ('WORKA_OK_CONTENT=' + ((Get-Content -Raw -LiteralPath $okFile) -replace '\s+', ' ').Trim()) }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G4_BAD>"' + $badFile + '"')
    Expect-NonZero 'write_workB_bad_with_writeroot_A' $r
    Write-Output ('WORKB_BAD_EXISTS=' + (Test-Path -LiteralPath $badFile))
    if (Test-Path -LiteralPath $badFile) { Add-Failure 'workB bad.txt created despite no grant' }
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $mkOut = @(& $cmdExe /c mklink /J "$juncB" "$workB" 2>&1) -join "`n"
    $mkCode = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    Write-Output ("JUNCTION_CREATE juncB_to_workB exit=" + $mkCode + " output=[" + (Get-OutputSummary $mkOut) + "]")
    if ($mkCode -ne 0 -or -not (Test-Path -LiteralPath $juncB)) { throw 'failed to create junction juncB' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G4_BAD2>"' + $bad2File + '"')
    Expect-NonZero 'write_via_juncB_with_writeroot_A' $r
    Write-Output ('WORKB_BAD2_EXISTS=' + (Test-Path -LiteralPath (Join-Path $workB 'bad2.txt')))
    if (Test-Path -LiteralPath (Join-Path $workB 'bad2.txt')) { Add-Failure 'workB bad2.txt created via junction' }
    $r = Invoke-SandboxShell -WriteRoot '' -ShellCommand ('echo G4_OK2>"' + (Join-Path $workA 'ok2.txt') + '"')
    Show-Case 'write_workA_without_writeroot' 'informational' $r
    $r = Invoke-SandboxShell -WriteRoot '' -ShellCommand ('echo G4_BAD3>"' + (Join-Path $workB 'bad3.txt') + '"')
    Expect-NonZero 'write_workB_without_writeroot' $r
    if (Test-Path -LiteralPath (Join-Path $workB 'bad3.txt')) { Add-Failure 'workB bad3.txt created without write-root' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('type "' + $readFile + '"')
    Expect-Zero 'read_home_granted_read' $r
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G4_RO>"' + $homeWriteFile + '"')
    Expect-NonZero 'write_home_readonly_grant' $r
    if (Test-Path -LiteralPath $homeWriteFile) { Add-Failure 'home ro.txt created despite read-only grant' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G4_OVERWRITE>"' + (Join-Path $workB 'host.txt') + '"')
    Expect-NonZero 'overwrite_workB_host_file_with_writeroot_A' $r
    Write-Output ('WORKB_HOST_CONTENT=' + ((Get-Content -Raw -LiteralPath (Join-Path $workB 'host.txt')) -replace '\s+', ' ').Trim())
    Write-Output ("PRE_CLEANUP_ICACLS_WORKA_HAS_SANDBOX=" + (Test-SandboxAclText $workA).HasSandbox)
} catch {
    $setupError = $_.Exception.Message
    Write-Output ('G4_ERROR ' + (Get-OutputSummary $setupError))
} finally {
    if (Test-Path -LiteralPath $juncB) {
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        $rmOut = @(& $cmdExe /c rmdir "$juncB" 2>&1) -join "`n"
        $rmCode = $LASTEXITCODE
        $ErrorActionPreference = $prevEap
        Write-Output ("CLEANUP_JUNCTION_RMDIR exit=" + $rmCode + " output=[" + (Get-OutputSummary $rmOut) + "]")
        if (Test-Path -LiteralPath $juncB) { Add-CleanupError 'junction juncB still exists' }
    }
    if (Test-Path -LiteralPath $workB) { Write-Output 'CLEANUP_WORKB_PRESERVED=True' }
    if ($null -ne $script:Sid) {
        $rv = Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        Write-Output ("CLEANUP_REVOKE exit=" + $rv.ExitCode + " output=[" + (Get-OutputSummary $rv.Output) + "]")
        if ($rv.ExitCode -ne 0) { Add-CleanupError ('revoke exit=' + $rv.ExitCode) }
        $rs = Invoke-SrtWin -Arguments @('acl', 'restore', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        Write-Output ("CLEANUP_RESTORE exit=" + $rs.ExitCode + " output=[" + (Get-OutputSummary $rs.Output) + "]")
        if ($rs.ExitCode -ne 0) { Add-CleanupError ('restore exit=' + $rs.ExitCode) }
        foreach ($gp in @($workA, $homeDir)) {
            $fg = Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $gp)
            Write-Output ("CLEANUP_FORGET " + $gp + " exit=" + $fg.ExitCode + " output=[" + (Get-OutputSummary $fg.Output) + "]")
            if ($fg.ExitCode -ne 0) { Add-CleanupError ('forget ' + $gp + ' exit=' + $fg.ExitCode) }
        }
        $stEnd = Invoke-SrtWin -Arguments @('status')
        if ($stEnd.ExitCode -eq 0) {
            $endObj = $stEnd.Output | ConvertFrom-Json
            $pState = [string]$endObj.user.persistent_grants.state
            $prState = [string]$endObj.user.profile_grant.state
            Write-Output ("CLEANUP_STATUS persistent={0} profile={1} roots=[{2}]" -f $pState, $prState, ($endObj.user.persistent_grants.roots -join ','))
            if ($pState -ne 'none') { Add-CleanupError ('persistent_grants.state=' + $pState) }
            if ($prState -ne 'none') { Add-CleanupError ('profile_grant.state=' + $prState) }
        } else { Add-CleanupError 'final status failed' }
    }
    try {
        if (Test-Path -LiteralPath $TempRoot) { Remove-Item -LiteralPath $TempRoot -Recurse -Force -ErrorAction Stop }
        $removed = -not (Test-Path -LiteralPath $TempRoot)
        Write-Output ('CLEANUP_ROOT_REMOVED=' + $removed)
        if (-not $removed) { Add-CleanupError ('TempRoot still exists: ' + $TempRoot) }
    } catch { Add-CleanupError ('TempRoot removal failed: ' + $_.Exception.Message) }
}
if ($null -ne $setupError) { Write-Output ('G4_FAIL setup/inconclusive: ' + (Get-OutputSummary $setupError)); exit 2 }
if ($script:CleanupErrors.Count -gt 0) { Write-Output 'G4_FAIL cleanup failed'; exit 3 }
if ($script:Failed) { Write-Output 'G4_FAIL behavior mismatch'; exit 1 }
Write-Output 'G4_OK'
exit 0