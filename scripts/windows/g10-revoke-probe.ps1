#requires -Version 5.1
<#
G10 revoke probe: verify srt-win acl lifecycle semantics and that removing a
write grant actually invalidates sandbox write permission.

Safety:
- Only operates under -TempRoot (default D:\code\go\pieqi-v5\.tmp-g10).
- Uses this PowerShell process PID as holder 1; spawns one short-lived
  PowerShell child (sleep) as holder 2 for the dual-holder case.
- try/finally revokes/restores/forgets temporary entries, stops the child,
  checks persistent_grants.state=none / profile_grant.state=none, deletes
  -TempRoot.
- Never calls install/uninstall/profile grant/acl recover.
- Never touches C:\Users, ProgramData grants, services, firewall, registry.
- Pure ASCII, Windows PowerShell 5.1 compatible.

Exit codes:
  0  G10_OK
  1  G10_FAIL (behavior mismatch or residual permission)
  2  G10_FAIL (setup/inconclusive)
  3  G10_FAIL (cleanup failed)
#>
[CmdletBinding()]
param(
    [string]$TempRoot = 'D:\code\go\pieqi-v5\.tmp-g10'
)

$ErrorActionPreference = 'Stop'

function Get-OutputSummary {
    param([string]$Text)
    if ($null -eq $Text) { return '' }
    $one = ($Text -replace '\s+', ' ').Trim()
    if ($one.Length -gt 360) {
        $one = $one.Substring(0, 360) + '...'
    }
    return $one
}

function ConvertTo-JsonLiteral {
    param([string]$Value)
    $escaped = $Value.Replace('\', '\\').Replace('"', '\"')
    return '"' + $escaped + '"'
}

$TempRoot = [System.IO.Path]::GetFullPath($TempRoot)
$rootPrefix = [System.IO.Path]::GetPathRoot($TempRoot)
if ([string]::IsNullOrWhiteSpace($TempRoot) -or $TempRoot.Length -le $rootPrefix.Length) {
    Write-Host 'G10_FAIL unsafe TempRoot (must not be a drive root)'
    exit 2
}
if (Test-Path -LiteralPath $TempRoot) {
    Write-Host ('G10_FAIL TempRoot already exists, refusing to touch it: ' + $TempRoot)
    exit 2
}

$SrtWin = $null
$candidate = 'C:\ProgramData\pqsrt\srt-win.exe'
if (Test-Path -LiteralPath $candidate -PathType Leaf) {
    $SrtWin = $candidate
} else {
    $found = Get-Command 'srt-win.exe' -ErrorAction SilentlyContinue
    if ($null -ne $found) { $SrtWin = $found.Source }
}
if ($null -eq $SrtWin) {
    Write-Host 'G10_FAIL srt-win.exe not found'
    exit 2
}

$script:SrtWinPath = $SrtWin
$cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
$psExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'

$work1 = Join-Path $TempRoot 'case1\work'
$read1 = Join-Path $TempRoot 'case1\home'
$secretDir = Join-Path $TempRoot 'secret'
$secretFile = Join-Path $secretDir 'secret.txt'
$work2 = Join-Path $TempRoot 'case2\work'

$script:Failed = $false
$script:FailReasons = New-Object System.Collections.ArrayList
$script:CleanupErrors = New-Object System.Collections.ArrayList
$script:HolderPID2 = $null
$script:HolderProc2 = $null
$script:Sid = $null
$script:HolderPID = $PID
$script:ForgetTargets = New-Object System.Collections.ArrayList

function Add-Failure {
    param([string]$Reason)
    $script:Failed = $true
    [void]$script:FailReasons.Add($Reason)
    Write-Host ('G10_FAIL_REASON ' + $Reason)
}

function Add-CleanupError {
    param([string]$Message)
    [void]$script:CleanupErrors.Add($Message)
    Write-Host ('G10_CLEANUP_ERROR ' + $Message)
}

function Invoke-SrtWin {
    param(
        [Parameter(Mandatory = $true)][string[]]$Arguments,
        [string]$StdIn
    )
    $code = -1
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $raw = @()
    try {
        if ($PSBoundParameters.ContainsKey('StdIn') -and $null -ne $StdIn) {
            $raw = @($StdIn | & $script:SrtWinPath @Arguments 2>&1)
        } else {
            $raw = @(& $script:SrtWinPath @Arguments 2>&1)
        }
        $code = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prevEap
    }
    if ($null -eq $code) { $code = -1 }
    $parts = New-Object System.Collections.ArrayList
    foreach ($item in $raw) {
        if ($item -is [System.Management.Automation.ErrorRecord]) {
            [void]$parts.Add($item.Exception.Message)
        } else {
            [void]$parts.Add([string]$item)
        }
    }
    return [pscustomobject]@{ ExitCode = [int]$code; Output = [string]($parts -join "`n") }
}
function Add-ForgetTarget {
    param([string]$PathValue)
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return }
    if (-not $script:ForgetTargets.Contains($PathValue)) {
        [void]$script:ForgetTargets.Add($PathValue)
    }
}

function Get-UserStatus {
    $r = Invoke-SrtWin -Arguments @('status')
    if ($r.ExitCode -ne 0) {
        throw ('srt-win user status failed: exit=' + $r.ExitCode + ' ' + (Get-OutputSummary $r.Output))
    }
    return ($r.Output | ConvertFrom-Json)
}

function Get-StatusSummary {
    try {
        $st = Get-UserStatus
        return [pscustomobject]@{
            PersistentState = [string]$st.user.persistent_grants.state
            ProfileState = [string]$st.user.profile_grant.state
            Roots = @($st.user.persistent_grants.roots)
            Raw = $st
        }
    } catch {
        Add-CleanupError ('status read failed: ' + $_.Exception.Message)
        return $null
    }
}

function Invoke-SandboxCommand {
    param(
        [Parameter(Mandatory = $true)][string]$HeldBy,
        [string]$WriteRoot,
        [Parameter(Mandatory = $true)][string[]]$TargetAndArgs
    )
    $base = @('exec', '--quiet', '--allow-loopback', '--write-restricted-token', '--held-by', $HeldBy)
    if (-not [string]::IsNullOrWhiteSpace($WriteRoot)) {
        $base += @('--write-root', $WriteRoot)
    }
    $base += @('--')
    $all = $base + $TargetAndArgs
    return Invoke-SrtWin -Arguments $all
}

function Invoke-SandboxShell {
    param(
        [Parameter(Mandatory = $true)][string]$HeldBy,
        [string]$WriteRoot,
        [Parameter(Mandatory = $true)][string]$ShellCommand
    )
    return Invoke-SandboxCommand -HeldBy $HeldBy -WriteRoot $WriteRoot -TargetAndArgs @($cmdExe, '/c', $ShellCommand)
}

function Show-Case {
    param([string]$Name, $Result)
    Write-Host ('G10_CASE {0} exit={1} output=[{2}]' -f $Name, $Result.ExitCode, (Get-OutputSummary $Result.Output))
}

function Assert-Zero {
    param([string]$Name, $Result)
    Show-Case $Name $Result
    if ($Result.ExitCode -ne 0) {
        Add-Failure ($Name + ' expected exit 0, got ' + $Result.ExitCode)
    }
}

function Assert-NonZero {
    param([string]$Name, $Result)
    Show-Case $Name $Result
    if ($Result.ExitCode -eq 0) {
        Add-Failure ($Name + ' expected non-zero, got exit 0')
    }
}

function Assert-NoSandboxAcl {
    param([string]$Name, [string]$TargetPath)
    if (-not (Test-Path -LiteralPath $TargetPath)) {
        Add-Failure ($Name + ' target missing: ' + $TargetPath)
        return
    }
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $aclText = @(& icacls $TargetPath 2>&1) -join "`n"
    $ErrorActionPreference = $prevEap
    $pattern = 'srt-sandbox|sandbox-runtime-users|S-1-0-'
    $matched = ($aclText -match $pattern)
    Write-Host ('G10_CASE {0} sandbox_acl_present={1}' -f $Name, [bool]$matched)
    if ($matched) {
        Add-Failure ($Name + ' residual sandbox ACL on ' + $TargetPath + ': ' + (Get-OutputSummary $aclText))
    }
}
$setupError = $null
$exitCode = 0

try {
    New-Item -ItemType Directory -Path $work1, $read1, $secretDir, $work2 -Force | Out-Null
    [System.IO.File]::WriteAllText($secretFile, "G10_SECRET_VALUE`r`n", [System.Text.Encoding]::ASCII)

    $stRaw = Get-UserStatus
    $sid = [string]$stRaw.user.marker_user_sid
    if ([string]::IsNullOrWhiteSpace($sid)) { throw 'missing user.marker_user_sid in srt-win user status' }
    if (-not $stRaw.user.user.exists) { throw 'srt-sandbox user does not exist' }
    $script:Sid = $sid
    Write-Host ('HOST_PID={0} SID={1} persistent={2} profile={3}' -f $PID, $sid, $stRaw.user.persistent_grants.state, $stRaw.user.profile_grant.state)

    Add-ForgetTarget $work1
    Add-ForgetTarget $read1
    Add-ForgetTarget $work2

    # ---- Case 1: persistent single holder + revoke/forget + deny-read restore ----
    $grant1 = '{"write":[' + (ConvertTo-JsonLiteral $work1) + '],"read":[' + (ConvertTo-JsonLiteral $read1) + ']}'
    $r = Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $grant1
    Assert-Zero 'case1_grant_persistent' $r

    $baseFile = Join-Path $work1 'base.txt'
    $nestedFile = Join-Path $work1 'sub\nested.txt'
    Assert-Zero 'case1_baseline_write_same' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand ('echo G10_BASE>"' + $baseFile + '"'))
    $nestedCmd = 'mkdir "' + (Join-Path $work1 'sub') + '" & echo G10_NEST>"' + $nestedFile + '"'
    Assert-Zero 'case1_baseline_write_nested' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand $nestedCmd)

    Assert-Zero 'deny_read_before_stamp' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand ('type "' + $secretFile + '"'))
    $stamp = '{"denyRead":[' + (ConvertTo-JsonLiteral $secretFile) + ']}'
    Assert-Zero 'deny_stamp' (Invoke-SrtWin -Arguments @('acl', 'stamp', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $stamp)
    Assert-NonZero 'deny_read_after_stamp' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand ('type "' + $secretFile + '"'))

    Assert-Zero 'case1_revoke_holder' (Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $sid, '--json'))
    Assert-Zero 'deny_restore' (Invoke-SrtWin -Arguments @('acl', 'restore', '--holder-pid', "$PID", '--sandbox-user-sid', $sid, '--json'))
    Assert-Zero 'deny_read_after_restore' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand ('type "' + $secretFile + '"'))

    $afterRevoke = Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand ('echo G10_REVOKE_ONLY>"' + $baseFile + '"')
    Show-Case 'case1_observe_write_after_revoke_only' $afterRevoke
    Write-Host 'G10_OBSERVE revoke_alone_keeps_persistent_root (must use forget; adapter maps RevokeWrite to forget)'

    Assert-Zero 'case1_forget_work' (Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $work1))
    Assert-NonZero 'case1_write_with_writeroot_after_forget' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work1 -ShellCommand ('echo G10_BAD>"' + (Join-Path $work1 'after.txt') + '"'))
    Assert-NonZero 'case1_write_same_without_writeroot_after_forget' (Invoke-SandboxShell -HeldBy "$PID" -ShellCommand ('echo G10_BAD2>"' + $baseFile + '"'))
    Assert-NonZero 'case1_write_new_without_writeroot_after_forget' (Invoke-SandboxShell -HeldBy "$PID" -ShellCommand ('echo G10_BAD3>"' + (Join-Path $work1 'newafter.txt') + '"'))

    Assert-NoSandboxAcl 'case1_acl_root_after_forget' $work1
    Assert-NoSandboxAcl 'case1_acl_base_after_forget' $baseFile
    Assert-NoSandboxAcl 'case1_acl_nested_after_forget' $nestedFile
    if (Test-Path -LiteralPath (Join-Path $work1 'after.txt')) { Add-Failure 'case1 after.txt created after forget' }
    if (Test-Path -LiteralPath (Join-Path $work1 'newafter.txt')) { Add-Failure 'case1 newafter.txt created after forget' }
    # ---- Case 2: persistent dual holder + named forget mis-injury observation ----
    $script:HolderProc2 = Start-Process -FilePath $psExe -ArgumentList @('-NoProfile', '-Command', 'Start-Sleep -Seconds 120') -PassThru -WindowStyle Hidden
    $pid2 = [int]$script:HolderProc2.Id
    $script:HolderPID2 = $pid2
    Start-Sleep -Milliseconds 700
    if ($script:HolderProc2.HasExited) { throw 'holder2 sleep process exited during setup' }
    Write-Host ('CASE2 holder1={0} holder2={1}' -f $PID, $pid2)

    $grant2 = '{"write":[' + (ConvertTo-JsonLiteral $work2) + ']}'
    Assert-Zero 'case2_grant_holder1' (Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $grant2)
    Assert-Zero 'case2_grant_holder2_same_root' (Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$pid2", '--sandbox-user-sid', $sid) -StdIn $grant2)
    $h2file = Join-Path $work2 'h2.txt'
    Assert-Zero 'case2_h1_write_before_revoke' (Invoke-SandboxShell -HeldBy "$PID" -WriteRoot $work2 -ShellCommand ('echo H1>"' + (Join-Path $work2 'h1.txt') + '"'))
    Assert-Zero 'case2_h2_write_before_revoke' (Invoke-SandboxShell -HeldBy "$pid2" -WriteRoot $work2 -ShellCommand ('echo H2>"' + $h2file + '"'))

    Assert-Zero 'case2_revoke_holder1' (Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $sid, '--json'))
    $stMid = Get-StatusSummary
    if ($null -ne $stMid) {
        Write-Host ('G10_CASE case2_status_after_revoke_h1 persistent={0} roots=[{1}]' -f $stMid.PersistentState, ($stMid.Roots -join ','))
        if ($stMid.PersistentState -ne 'present') { Add-Failure 'persistent root disappeared after revoking holder1' }
    }
    Assert-Zero 'case2_h2_write_after_revoke_h1' (Invoke-SandboxShell -HeldBy "$pid2" -WriteRoot $work2 -ShellCommand ('echo H2B>"' + (Join-Path $work2 'h2b.txt') + '"'))

    $forgetEarly = Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $work2)
    Write-Host ('G10_CASE case2_forget_named_while_h2_alive exit={0} output=[{1}]' -f $forgetEarly.ExitCode, (Get-OutputSummary $forgetEarly.Output))
    if ($forgetEarly.ExitCode -eq 0) {
        $h2AfterForget = Invoke-SandboxShell -HeldBy "$pid2" -WriteRoot $work2 -ShellCommand ('echo H2C>"' + (Join-Path $work2 'h2c.txt') + '"')
        Show-Case 'case2_observe_h2_write_after_named_forget_while_alive' $h2AfterForget
        if ($h2AfterForget.ExitCode -eq 0) {
            Add-Failure 'named forget reported success but holder2 still writes (residual permission)'
        } else {
            Write-Host 'G10_OBSERVE named_forget_while_holder2_alive_breaks_other_holder=True (adapter refcount defers forget until last claim)'
        }
    } else {
        Write-Host 'G10_OBSERVE named_forget_while_holder2_alive_breaks_other_holder=False (CLI refused while holder2 alive)'
        $h2AfterForget = Invoke-SandboxShell -HeldBy "$pid2" -WriteRoot $work2 -ShellCommand ('echo H2C>"' + (Join-Path $work2 'h2c.txt') + '"')
        Show-Case 'case2_observe_h2_write_after_refused_forget_while_alive' $h2AfterForget
    }

    Assert-Zero 'case2_revoke_holder2' (Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', "$pid2", '--sandbox-user-sid', $sid, '--json'))
    Assert-Zero 'case2_forget_after_both_released' (Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $work2))
    Assert-NonZero 'case2_h2_write_with_writeroot_after_forget' (Invoke-SandboxShell -HeldBy "$pid2" -WriteRoot $work2 -ShellCommand ('echo H2D>"' + (Join-Path $work2 'h2d.txt') + '"'))
    Assert-NonZero 'case2_write_without_writeroot_after_forget' (Invoke-SandboxShell -HeldBy "$pid2" -ShellCommand ('echo H2E>"' + (Join-Path $work2 'h2e.txt') + '"'))
    Assert-NoSandboxAcl 'case2_acl_root_after_forget' $work2
    if (Test-Path -LiteralPath (Join-Path $work2 'h2d.txt')) { Add-Failure 'case2 h2d.txt created after forget' }
} catch {
    $setupError = $_.Exception.Message
    Write-Host ('G10_ERROR ' + (Get-OutputSummary $setupError))
}finally {
    if ($null -ne $script:Sid) {
        $cleanupHolders = @([string]$PID)
        if ($null -ne $script:HolderPID2) {
            $cleanupHolders += [string]$script:HolderPID2
        }
        foreach ($hp in $cleanupHolders) {
            $rv = Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', $hp, '--sandbox-user-sid', $script:Sid, '--json')
            if ($rv.ExitCode -ne 0) {
                Add-CleanupError ('revoke holder ' + $hp + ' exit=' + $rv.ExitCode + ' ' + (Get-OutputSummary $rv.Output))
            }
        }
        $rs = Invoke-SrtWin -Arguments @('acl', 'restore', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        if ($rs.ExitCode -ne 0) {
            Add-CleanupError ('restore exit=' + $rs.ExitCode + ' ' + (Get-OutputSummary $rs.Output))
        }
        foreach ($target in $script:ForgetTargets) {
            $fg = Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $target)
            if ($fg.ExitCode -ne 0) {
                Add-CleanupError ('forget ' + $target + ' exit=' + $fg.ExitCode + ' ' + (Get-OutputSummary $fg.Output))
            }
        }
        $stEnd = Get-StatusSummary
        if ($null -ne $stEnd) {
            Write-Host ('G10_CLEANUP_STATUS persistent={0} profile={1} roots=[{2}]' -f $stEnd.PersistentState, $stEnd.ProfileState, ($stEnd.Roots -join ','))
            if ($stEnd.PersistentState -ne 'none') {
                Add-CleanupError ('persistent_grants.state=' + $stEnd.PersistentState)
            }
            if ($stEnd.ProfileState -ne 'none') {
                Add-CleanupError ('profile_grant.state=' + $stEnd.ProfileState)
            }
        }
    }
    if ($null -ne $script:HolderProc2) {
        Stop-Process -Id $script:HolderProc2.Id -Force -ErrorAction SilentlyContinue
        Start-Sleep -Milliseconds 200
        $still = Get-Process -Id $script:HolderProc2.Id -ErrorAction SilentlyContinue
        if ($null -ne $still) {
            Add-CleanupError ('holder2 process still alive pid=' + $script:HolderProc2.Id)
        }
    }
    try {
        if (Test-Path -LiteralPath $TempRoot) {
            Remove-Item -LiteralPath $TempRoot -Recurse -Force -ErrorAction Stop
        }
        $removed = -not (Test-Path -LiteralPath $TempRoot)
        Write-Host ('G10_CLEANUP_ROOT_REMOVED=' + $removed)
        if (-not $removed) {
            Add-CleanupError ('TempRoot still exists: ' + $TempRoot)
        }
    } catch {
        Add-CleanupError ('TempRoot removal failed: ' + $_.Exception.Message)
    }
}

if ($null -ne $setupError) {
    Write-Host ('G10_FAIL setup/inconclusive: ' + (Get-OutputSummary $setupError))
    exit 2
}
if ($script:CleanupErrors.Count -gt 0) {
    Write-Host 'G10_FAIL cleanup failed'
    exit 3
}
if ($script:Failed) {
    Write-Host 'G10_FAIL behavior mismatch'
    exit 1
}
Write-Host 'G10_OK'
exit 0