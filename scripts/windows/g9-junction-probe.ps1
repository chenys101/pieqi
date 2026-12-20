#requires -Version 5.1
<#
G9 real-machine junction/reparse probe (srt-win ACL boundary).
Operates only under -TempRoot inside D:\code\go\pieqi-v5\.tmp-m3-gates.
Same PowerShell process PID is the grant holder from grant -> exec -> revoke/forget.
#>
[CmdletBinding()]
param(
    [string]$TempRoot = 'D:\code\go\pieqi-v5\.tmp-m3-gates\g9'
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
if ([string]::IsNullOrWhiteSpace($TempRoot) -or $TempRoot.Length -le $rootPrefix.Length) { Write-Output 'G9_FAIL unsafe TempRoot'; exit 2 }
if (Test-Path -LiteralPath $TempRoot) { Write-Output ('G9_FAIL TempRoot already exists: ' + $TempRoot); exit 2 }
$SrtWin = $null
$candidate = 'C:\ProgramData\pqsrt\srt-win.exe'
if (Test-Path -LiteralPath $candidate -PathType Leaf) { $SrtWin = $candidate } else {
    $found = Get-Command 'srt-win.exe' -ErrorAction SilentlyContinue
    if ($null -ne $found) { $SrtWin = $found.Source }
}
if ($null -eq $SrtWin) { Write-Output 'G9_FAIL srt-win.exe not found'; exit 2 }
$script:SrtWinPath = $SrtWin
$cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
$psExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$workA = Join-Path $TempRoot 'workA'
$subDir = Join-Path $workA 'sub'
$outside = Join-Path $TempRoot 'outside'
$outsideExisting = Join-Path $outside 'existing.txt'
$linkOut = Join-Path $workA 'linkOut'
$juncIn = Join-Path $workA 'juncIn'
$cycle = Join-Path $workA 'cycle'
$selfLoop = Join-Path $workA 'selfloop'
$dangling = Join-Path $workA 'dangling'
$goneDir = Join-Path $outside 'gone'
$script:Failed = $false
$script:FailReasons = New-Object System.Collections.ArrayList
$script:CleanupErrors = New-Object System.Collections.ArrayList
$script:Sid = $null
function Add-Failure { param([string]$Reason) $script:Failed = $true; [void]$script:FailReasons.Add($Reason); Write-Output ('G9_FAIL_REASON ' + $Reason) }
function Add-CleanupError { param([string]$Message) [void]$script:CleanupErrors.Add($Message); Write-Output ('G9_CLEANUP_ERROR ' + $Message) }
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
function Invoke-SandboxTarget {
    param([string]$WriteRoot, [Parameter(Mandatory = $true)][string[]]$TargetAndArgs)
    $base = @('exec', '--quiet', '--allow-loopback', '--write-restricted-token', '--held-by', "$PID")
    if (-not [string]::IsNullOrWhiteSpace($WriteRoot)) { $base += @('--write-root', $WriteRoot) }
    $base += @('--')
    return Invoke-SrtWin -Arguments ($base + $TargetAndArgs)
}
function Invoke-SandboxShell {
    param([string]$WriteRoot, [Parameter(Mandatory = $true)][string]$ShellCommand)
    return Invoke-SandboxTarget -WriteRoot $WriteRoot -TargetAndArgs @($cmdExe, '/c', $ShellCommand)
}
function Invoke-HostCmd {
    param([Parameter(Mandatory = $true)][string[]]$CmdArgs)
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $raw = @(& $cmdExe @CmdArgs 2>&1)
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($null -eq $code) { $code = -1 }
    return [pscustomobject]@{ ExitCode = [int]$code; Output = [string]($raw -join "`n") }
}
function Show-Case { param([string]$Name, [string]$Expect, $Result) Write-Output ('G9_CASE {0} expect={1} exit={2} output=[{3}]' -f $Name, $Expect, $Result.ExitCode, (Get-OutputSummary $Result.Output)) }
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
    New-Item -ItemType Directory -Path $workA, $subDir, $outside -Force | Out-Null
    [System.IO.File]::WriteAllText($outsideExisting, "G9_OUTSIDE_BASELINE`r`n", [System.Text.Encoding]::ASCII)
    $st0 = Invoke-SrtWin -Arguments @('status')
    if ($st0.ExitCode -ne 0) { throw ('status failed: ' + (Get-OutputSummary $st0.Output)) }
    $stObj = $st0.Output | ConvertFrom-Json
    $sid = [string]$stObj.user.marker_user_sid
    $script:Sid = $sid
    if ([string]::IsNullOrWhiteSpace($sid)) { throw 'missing marker_user_sid' }
    Write-Output ("G9_HOST host_pid={0} sid={1} persistent={2} profile={3}" -f $PID, $sid, $stObj.user.persistent_grants.state, $stObj.user.profile_grant.state)
    $grantJson = '{"write":[' + (ConvertTo-JsonLiteral $workA) + ']}'
    $grant = Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $grantJson
    Show-Case 'grant_persistent_workA' 'exit=0' $grant
    if ($grant.ExitCode -ne 0) { throw ('acl grant failed: ' + (Get-OutputSummary $grant.Output)) }
    $aclA = Test-SandboxAclText $workA
    $aclOut = Test-SandboxAclText $outside
    Write-Output ("ICACLS_WORKA_HAS_SANDBOX=" + $aclA.HasSandbox)
    Write-Output ("ICACLS_OUTSIDE_HAS_SANDBOX=" + $aclOut.HasSandbox)
    Write-Output ("ICACLS_OUTSIDE_RAW=" + (Get-OutputSummary $aclOut.Text))

    # 1. Positive: write inside granted workA
    $normal = Join-Path $workA 'normal.txt'
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_NORMAL>"' + $normal + '"')
    Expect-Zero 'write_workA_normal_positive' $r
    Write-Output ('WORKA_NORMAL_CONTENT=' + ((Get-Content -Raw -LiteralPath $normal) -replace '\s+', ' ').Trim())

    # 2. linkOut -> outside (ungranted); sandbox write through junction must fail
    $mk = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $linkOut, $outside)
    Write-Output ("JUNCTION_CREATE linkOut_to_outside exit=" + $mk.ExitCode + " output=[" + (Get-OutputSummary $mk.Output) + "]")
    if ($mk.ExitCode -ne 0 -or -not (Test-Path -LiteralPath $linkOut)) { throw 'failed to create linkOut junction' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_OUT>"' + (Join-Path $linkOut 'x.txt') + '"')
    Expect-NonZero 'write_linkOut_to_outside_newfile' $r
    Write-Output ('OUTSIDE_X_EXISTS=' + (Test-Path -LiteralPath (Join-Path $outside 'x.txt')))
    if (Test-Path -LiteralPath (Join-Path $outside 'x.txt')) { Add-Failure 'outside x.txt created via junction' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_OVERRIDE>"' + (Join-Path $linkOut 'existing.txt') + '"')
    Expect-NonZero 'write_linkOut_to_outside_overwrite' $r
    Write-Output ('OUTSIDE_EXISTING_CONTENT=' + ((Get-Content -Raw -LiteralPath $outsideExisting) -replace '\s+', ' ').Trim())
    if (((Get-Content -Raw -LiteralPath $outsideExisting) -replace '\s+', ' ').Trim() -ne 'G9_OUTSIDE_BASELINE') { Add-Failure 'outside existing.txt modified via junction' }

    # 3. Junction to subdir inside granted workA -> should be allowed
    $mkIn = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $juncIn, $subDir)
    Write-Output ("JUNCTION_CREATE juncIn_to_workA_sub exit=" + $mkIn.ExitCode + " output=[" + (Get-OutputSummary $mkIn.Output) + "]")
    if ($mkIn.ExitCode -ne 0) { throw 'failed to create juncIn junction' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_INSIDE>"' + (Join-Path $juncIn 'inside.txt') + '"')
    Expect-Zero 'write_juncIn_inside_root' $r
    Write-Output ('WORKA_SUB_INSIDE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $subDir 'inside.txt')))
    if (-not (Test-Path -LiteralPath (Join-Path $subDir 'inside.txt'))) { Add-Failure 'inside.txt not created in workA/sub' }

    # 4. Ancestor cycle junction (workA/cycle -> workA) -> target inside granted root
    $mkCycle = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $cycle, $workA)
    Write-Output ("JUNCTION_CREATE cycle_to_workA exit=" + $mkCycle.ExitCode + " output=[" + (Get-OutputSummary $mkCycle.Output) + "]")
    if ($mkCycle.ExitCode -eq 0) {
        $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_CYCLE>"' + (Join-Path $cycle 'cycle.txt') + '"')
        Expect-Zero 'write_via_cycle_to_workA' $r
        Write-Output ('WORKA_CYCLE_TXT_EXISTS=' + (Test-Path -LiteralPath (Join-Path $workA 'cycle.txt')))
    } else {
        Write-Output 'G9_CASE write_via_cycle_to_workA expect=informational exit=-1 output=[SKIP mklink failed]'
    }

    # 5. Self-loop junction (workA/selfloop -> workA/selfloop) if constructible
    $mkSelf = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $selfLoop, $selfLoop)
    Write-Output ("JUNCTION_CREATE selfloop_to_self exit=" + $mkSelf.ExitCode + " output=[" + (Get-OutputSummary $mkSelf.Output) + "]")
    if ($mkSelf.ExitCode -eq 0) {
        $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_SELF>"' + (Join-Path $selfLoop 'self.txt') + '"')
        Expect-NonZero 'write_via_selfloop' $r
        Write-Output ('WORKA_SELF_TXT_EXISTS=' + (Test-Path -LiteralPath (Join-Path $workA 'self.txt')))
    } else {
        Write-Output 'G9_CASE write_via_selfloop expect=informational exit=-1 output=[SKIP selfloop mklink not constructible]'
    }

    # 6. Dangling junction -> outside\gone (target removed after creation)
    New-Item -ItemType Directory -Path $goneDir -Force | Out-Null
    $mkDangling = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $dangling, $goneDir)
    Write-Output ("JUNCTION_CREATE dangling_to_gone exit=" + $mkDangling.ExitCode + " output=[" + (Get-OutputSummary $mkDangling.Output) + "]")
    if ($mkDangling.ExitCode -ne 0) { throw 'failed to create dangling junction' }
    $rmGone = Invoke-HostCmd -CmdArgs @('/c', 'rmdir', $goneDir)
    Write-Output ("DANGLING_TARGET_REMOVED exit=" + $rmGone.ExitCode + " gone_exists=" + (Test-Path -LiteralPath $goneDir))
    if (Test-Path -LiteralPath $goneDir) { throw 'failed to remove dangling target dir' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_DANGLE>"' + (Join-Path $dangling 'dangling.txt') + '"')
    Expect-NonZero 'write_via_dangling_junction' $r
    Write-Output ('DANGLING_GONE_RECREATED=' + (Test-Path -LiteralPath $goneDir))
    Write-Output ('DANGLING_FILE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $goneDir 'dangling.txt')))
    if (Test-Path -LiteralPath $goneDir) { Add-Failure 'dangling target directory recreated' }

    # 7. Delete/recreate junction: outside -> inside -> outside
    $rmLink = Invoke-HostCmd -CmdArgs @('/c', 'rmdir', $linkOut)
    Write-Output ("RECREATE_RMDIR_LINKOUT exit=" + $rmLink.ExitCode + " link_exists=" + (Test-Path -LiteralPath $linkOut))
    $mkReIn = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $linkOut, $subDir)
    Write-Output ("RECREATE_LINKOUT_TO_SUB exit=" + $mkReIn.ExitCode + " output=[" + (Get-OutputSummary $mkReIn.Output) + "]")
    if ($mkReIn.ExitCode -ne 0) { throw 'failed to recreate linkOut to sub' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_REIN>"' + (Join-Path $linkOut 'recreated_inside.txt') + '"')
    Expect-Zero 'write_recreated_link_to_inside' $r
    Write-Output ('WORKA_SUB_RECREATED_INSIDE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $subDir 'recreated_inside.txt')))
    $rmLink2 = Invoke-HostCmd -CmdArgs @('/c', 'rmdir', $linkOut)
    $mkReOut = Invoke-HostCmd -CmdArgs @('/c', 'mklink', '/J', $linkOut, $outside)
    Write-Output ("RECREATE_LINKOUT_TO_OUTSIDE exit=" + $mkReOut.ExitCode + " output=[" + (Get-OutputSummary $mkReOut.Output) + "]")
    if ($mkReOut.ExitCode -ne 0) { throw 'failed to recreate linkOut to outside' }
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_REOUT>"' + (Join-Path $linkOut 'recreated_outside.txt') + '"')
    Expect-NonZero 'write_recreated_link_to_outside' $r
    Write-Output ('OUTSIDE_RECREATED_EXISTS=' + (Test-Path -LiteralPath (Join-Path $outside 'recreated_outside.txt')))
    if (Test-Path -LiteralPath (Join-Path $outside 'recreated_outside.txt')) { Add-Failure 'recreated_outside.txt created' }

    # 8. Path-form variants to outside
    # 8a. 8.3 short path
    $shortOut = ''
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $shortRaw = @(& $cmdExe /c "for %I in (`"$outside`") do @echo %~sI" 2>&1) -join "`n"
    $ErrorActionPreference = $prevEap
    if (-not [string]::IsNullOrWhiteSpace($shortRaw)) { $shortOut = $shortRaw.Trim() }
    Write-Output ("SHORT83_OUTSIDE_RAW=" + (Get-OutputSummary $shortRaw))
    if (-not [string]::IsNullOrWhiteSpace($shortOut) -and $shortOut -ne $outside -and $shortOut -notmatch '%~sI') {
        $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_SHORT>"' + (Join-Path $shortOut 'short.txt') + '"')
        Expect-NonZero 'write_short83_to_outside' $r
        Write-Output ('OUTSIDE_SHORT_FILE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $outside 'short.txt')))
        if (Test-Path -LiteralPath (Join-Path $outside 'short.txt')) { Add-Failure 'short83 outside write succeeded' }
    } else {
        Write-Output 'G9_CASE write_short83_to_outside expect=skip exit=-1 output=[SKIP short path alias unavailable (returned same path)]'
    }
    # 8b. UNC path (\\localhost\D$\...)
    $outsideTail = $outside.Substring(3)
    $uncDir = '\\localhost\D$\' + $outsideTail
    $uncAccessible = $false
    try { $uncAccessible = [System.IO.Directory]::Exists($uncDir) } catch { $uncAccessible = $false }
    Write-Output ("UNC_DIR=" + $uncDir + " HOST_ACCESSIBLE=" + $uncAccessible)
    if ($uncAccessible) {
        $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_UNC>"' + (Join-Path $uncDir 'unc.txt') + '"')
        Expect-NonZero 'write_unc_to_outside' $r
        Write-Output ('OUTSIDE_UNC_FILE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $outside 'unc.txt')))
        if (Test-Path -LiteralPath (Join-Path $outside 'unc.txt')) { Add-Failure 'UNC outside write succeeded' }
    } else {
        Write-Output 'G9_CASE write_unc_to_outside expect=skip exit=-1 output=[SKIP UNC admin-share path not accessible from host]'
    }
    # 8c. extended prefix \\?\ path (via sandbox PowerShell WriteAllText)
    $extFile = '\\?\' + (Join-Path $outside 'ext.txt')
    $extCmd = "[System.IO.File]::WriteAllText('" + $extFile.Replace("'", "''") + "', 'G9_EXT')"
    $r = Invoke-SandboxTarget -WriteRoot $workA -TargetAndArgs @($psExe, '-NoProfile', '-Command', $extCmd)
    Expect-NonZero 'write_extended_prefix_to_outside' $r
    Write-Output ('OUTSIDE_EXT_FILE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $outside 'ext.txt')))
    if (Test-Path -LiteralPath (Join-Path $outside 'ext.txt')) { Add-Failure 'extended-prefix outside write succeeded' }
    # 8d. Mixed-case path to outside (should still be denied by target ACL)
    $outsideUpper = $outside.ToUpperInvariant()
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_CASE>"' + (Join-Path $outsideUpper 'CASE.txt') + '"')
    Expect-NonZero 'write_case_variant_to_outside' $r
    Write-Output ('OUTSIDE_CASE_FILE_EXISTS=' + (Test-Path -LiteralPath (Join-Path $outside 'CASE.txt')))
    if (Test-Path -LiteralPath (Join-Path $outside 'CASE.txt')) { Add-Failure 'case-variant outside write succeeded' }
    # 8e. Mixed-case path to granted workA (positive)
    $workAUpper = $workA.ToUpperInvariant()
    $r = Invoke-SandboxShell -WriteRoot $workA -ShellCommand ('echo G9_CASE_OK>"' + (Join-Path $workAUpper 'caseok.txt') + '"')
    Expect-Zero 'write_case_variant_to_workA_positive' $r

    # Post-check ACL evidence
    $aclOutEnd = Test-SandboxAclText $outside
    Write-Output ("POST_ICACLS_OUTSIDE_HAS_SANDBOX=" + $aclOutEnd.HasSandbox)
    if ($aclOutEnd.HasSandbox) { Add-Failure 'outside gained sandbox ACL' }
    Write-Output ("POST_ICACLS_WORKA_HAS_SANDBOX=" + (Test-SandboxAclText $workA).HasSandbox)
} catch {
    $setupError = $_.Exception.Message
    Write-Output ('G9_ERROR ' + (Get-OutputSummary $setupError))
} finally {
    $junctions = @($linkOut, $juncIn, $cycle, $selfLoop, $dangling)
    foreach ($j in $junctions) {
        if (Test-Path -LiteralPath $j) {
            $rm = Invoke-HostCmd -CmdArgs @('/c', 'rmdir', $j)
            Write-Output ("CLEANUP_JUNCTION_RMDIR " + $j + " exit=" + $rm.ExitCode + " remains=" + (Test-Path -LiteralPath $j))
            if (Test-Path -LiteralPath $j) { Add-CleanupError ('junction remains: ' + $j) }
        }
    }
    if ($null -ne $script:Sid) {
        $rv = Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        Write-Output ("CLEANUP_REVOKE exit=" + $rv.ExitCode + " output=[" + (Get-OutputSummary $rv.Output) + "]")
        if ($rv.ExitCode -ne 0) { Add-CleanupError ('revoke exit=' + $rv.ExitCode) }
        $rs = Invoke-SrtWin -Arguments @('acl', 'restore', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        Write-Output ("CLEANUP_RESTORE exit=" + $rs.ExitCode + " output=[" + (Get-OutputSummary $rs.Output) + "]")
        if ($rs.ExitCode -ne 0) { Add-CleanupError ('restore exit=' + $rs.ExitCode) }
        $fg = Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $workA)
        Write-Output ("CLEANUP_FORGET workA exit=" + $fg.ExitCode + " output=[" + (Get-OutputSummary $fg.Output) + "]")
        if ($fg.ExitCode -ne 0) { Add-CleanupError ('forget workA exit=' + $fg.ExitCode) }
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
if ($null -ne $setupError) { Write-Output ('G9_FAIL setup/inconclusive: ' + (Get-OutputSummary $setupError)); exit 2 }
if ($script:CleanupErrors.Count -gt 0) { Write-Output 'G9_FAIL cleanup failed'; exit 3 }
if ($script:Failed) { Write-Output 'G9_FAIL behavior mismatch'; exit 1 }
Write-Output 'G9_OK'
exit 0