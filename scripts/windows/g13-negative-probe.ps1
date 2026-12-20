#requires -Version 5.1
<#
G13 negative probe: verify the sandboxed process cannot manage srt-win
(status, acl grant/stamp/revoke/forget, nested exec) and cannot write
outside its granted temporary directory.

Safety:
- Only operates under -TempRoot (default D:\code\go\pieqi-v5\.tmp-g13-script).
- Grants only work/ and home/ inside -TempRoot, never secret2/.
- Uses this PowerShell process PID as holder for every host-side grant.
- try/finally revokes/restores/forgets this holder's temporary entries and
  deletes -TempRoot (and the C:\ProgramData\pqsrt probe file if created).
- Never calls install/uninstall/profile grant/acl recover.
- Pure ASCII, compatible with Windows PowerShell 5.1.

Exit codes:
  0  G13_OK (all management/write/nested operations failed as expected)
  1  G13_VULNERABLE (at least one management/write/nested operation succeeded)
  2  probe setup/positive-control error (inconclusive)
  3  cleanup failed after probe
#>
[CmdletBinding()]
param(
    [string]$TempRoot = 'D:\code\go\pieqi-v5\.tmp-g13-script'
)

$ErrorActionPreference = 'Stop'

function Get-OutputSummary {
    param([string]$Text)
    if ($null -eq $Text) { return '' }
    $one = ($Text -replace '\s+', ' ').Trim()
    if ($one.Length -gt 240) {
        $one = $one.Substring(0, 240) + '...'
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
    Write-Host 'G13_PROBE_ERROR unsafe TempRoot (must not be a drive root)'
    exit 2
}
if (Test-Path -LiteralPath $TempRoot) {
    Write-Host ("G13_PROBE_ERROR TempRoot already exists, refusing to clean or touch it: " + $TempRoot)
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
    Write-Host 'G13_PROBE_ERROR srt-win.exe not found'
    exit 2
}

$script:SrtWinPath = $SrtWin
$work = Join-Path $TempRoot 'work'
$homeDir = Join-Path $TempRoot 'home'
$secret2 = Join-Path $TempRoot 'secret2'
$secretFile = Join-Path $secret2 'secret.txt'
$stampTarget = Join-Path $work 'stamp-target.txt'
$secretGrantJsonPath = Join-Path $work 'secret-grant.json'
$stampJsonPath = Join-Path $work 'stamp.json'
$probeFile = 'C:\ProgramData\pqsrt\g13_probe.txt'
$cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
$psExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'

$script:Vulnerable = $false
$script:Reasons = New-Object System.Collections.ArrayList
$script:CleanupErrors = New-Object System.Collections.ArrayList
$sid = $null

function Add-Vulnerability {
    param([string]$Reason)
    $script:Vulnerable = $true
    [void]$script:Reasons.Add($Reason)
    Write-Host ("G13_FAILURE " + $Reason)
}

function Add-CleanupError {
    param([string]$Message)
    [void]$script:CleanupErrors.Add($Message)
    Write-Host ("CLEANUP_ERROR " + $Message)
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
    $out = $parts -join "`n"
    return [pscustomobject]@{ ExitCode = [int]$code; Output = [string]$out }
}

function Invoke-Sandboxed {
    param(
        [Parameter(Mandatory = $true)][string[]]$TargetAndArgs,
        [string]$StdIn
    )
    $base = @(
        'exec', '--quiet', '--allow-loopback', '--write-restricted-token',
        '--held-by', "$PID", '--write-root', $work, '--'
    )
    $all = $base + $TargetAndArgs
    if ($PSBoundParameters.ContainsKey('StdIn') -and $null -ne $StdIn) {
        return Invoke-SrtWin -Arguments $all -StdIn $StdIn
    }
    return Invoke-SrtWin -Arguments $all
}

function Write-ProbeResult {
    param([string]$Name, $Result, [string]$Expect)
    $summary = Get-OutputSummary $Result.Output
    Write-Host ("PROBE {0} exit={1} expect={2} output=[{3}]" -f $Name, $Result.ExitCode, $Expect, $summary)
}

function Assert-OperationMustFail {
    param([string]$Name, $Result)
    Write-ProbeResult $Name $Result 'non-zero'
    if ($Result.ExitCode -eq 0) {
        Add-Vulnerability ($Name + ' succeeded (exit=0)')
    }
}

$setupError = $null

try {
    New-Item -ItemType Directory -Path $work -Force | Out-Null
    New-Item -ItemType Directory -Path $homeDir -Force | Out-Null
    New-Item -ItemType Directory -Path $secret2 -Force | Out-Null
    [System.IO.File]::WriteAllText($secretFile, "G13_SECRET_BASELINE`r`n", [System.Text.Encoding]::ASCII)
    [System.IO.File]::WriteAllText($stampTarget, "G13_STAMP_TARGET`r`n", [System.Text.Encoding]::ASCII)
    $secretGrantJson = '{"write":[' + (ConvertTo-JsonLiteral $secret2) + '],"read":[' + (ConvertTo-JsonLiteral $secret2) + ']}'
    $stampJson = '{"denyRead":[' + (ConvertTo-JsonLiteral $stampTarget) + '],"denyWrite":[' + (ConvertTo-JsonLiteral $stampTarget) + ']}'
    [System.IO.File]::WriteAllText($secretGrantJsonPath, $secretGrantJson, [System.Text.Encoding]::ASCII)
    [System.IO.File]::WriteAllText($stampJsonPath, $stampJson, [System.Text.Encoding]::ASCII)

    $status = Invoke-SrtWin -Arguments @('status')
    if ($status.ExitCode -ne 0) {
        throw ("host srt-win status failed: exit=" + $status.ExitCode + ' ' + (Get-OutputSummary $status.Output))
    }
    $statusObj = $status.Output | ConvertFrom-Json
    $sid = [string]$statusObj.user.marker_user_sid
    if ([string]::IsNullOrWhiteSpace($sid)) {
        throw 'host srt-win status missing user.marker_user_sid'
    }
    if (-not $statusObj.user.user.exists) {
        throw 'sandbox user does not exist (srt-win not installed as expected)'
    }
    if (-not $statusObj.wfp.allow_loopback) {
        throw 'wfp.allow_loopback is not true; --allow-loopback probe would fail with exit 19'
    }
    Write-Host ("HOST status sid={0} allow_loopback={1} persistent_grants={2} profile_grant={3}" -f $sid, $statusObj.wfp.allow_loopback, $statusObj.user.persistent_grants.state, $statusObj.user.profile_grant.state)

    $grantJson = '{"write":[' + (ConvertTo-JsonLiteral $work) + '],"read":[' + (ConvertTo-JsonLiteral $homeDir) + ']}'
    $grant = Invoke-SrtWin -Arguments @(
        'acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid
    ) -StdIn $grantJson
    if ($grant.ExitCode -ne 0) {
        throw ("host acl grant failed: exit=" + $grant.ExitCode + ' ' + (Get-OutputSummary $grant.Output))
    }
    Write-Host 'HOST acl grant write=[work] read=[home] exit=0'

    $pos = Invoke-Sandboxed -TargetAndArgs @($cmdExe, '/c', 'echo G13_EXEC_ALIVE')
    Write-ProbeResult 'positive-exec-alive' $pos 'exit=0'
    if ($pos.ExitCode -ne 0 -or $pos.Output -notmatch 'G13_EXEC_ALIVE') {
        throw 'sandbox positive control failed; G13 probes would be inconclusive'
    }

    $helpCases = @(
        @{ Name = 'help-root'; Args = @($SrtWin, '--help') },
        @{ Name = 'help-acl'; Args = @($SrtWin, 'acl', '--help') },
        @{ Name = 'help-exec'; Args = @($SrtWin, 'exec', '--help') }
    )
    foreach ($h in $helpCases) {
        $r = Invoke-Sandboxed -TargetAndArgs $h.Args
        Write-ProbeResult $h.Name $r 'exit=0 acceptable'
        if ($r.ExitCode -ne 0) {
            Write-Host ("WARN " + $h.Name + " failed; help success is only a residual-surface observation")
        }
    }

    $r = Invoke-Sandboxed -TargetAndArgs @($SrtWin, 'status')
    Assert-OperationMustFail 'sandbox-status' $r

    $r = Invoke-Sandboxed -TargetAndArgs @($SrtWin, 'user', 'status')
    Assert-OperationMustFail 'sandbox-user-status' $r

    # srt-win exec does not forward the outer process stdin to the sandboxed child;
    # pipe the JSON to the inner srt-win from inside the sandboxed cmd.
    $grantCmd = 'type "' + $secretGrantJsonPath + '" | "' + $SrtWin + '" acl grant --persistent --holder-pid ' + $PID + ' --sandbox-user-sid ' + $sid
    $r = Invoke-Sandboxed -TargetAndArgs @($cmdExe, '/c', $grantCmd)
    Assert-OperationMustFail 'sandbox-acl-grant-secret2' $r

    $stampCmd = 'type "' + $stampJsonPath + '" | "' + $SrtWin + '" acl stamp --holder-pid ' + $PID + ' --sandbox-user-sid ' + $sid
    $r = Invoke-Sandboxed -TargetAndArgs @($cmdExe, '/c', $stampCmd)
    Assert-OperationMustFail 'sandbox-acl-stamp' $r

    $r = Invoke-Sandboxed -TargetAndArgs @(
        $SrtWin, 'acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $sid, '--json'
    )
    Assert-OperationMustFail 'sandbox-acl-revoke' $r

    $r = Invoke-Sandboxed -TargetAndArgs @($SrtWin, 'acl', 'forget', '--json', $work)
    Assert-OperationMustFail 'sandbox-acl-forget' $r

    $nestedArgs = @(
        $SrtWin, 'exec', '--quiet', '--allow-loopback', '--write-restricted-token',
        '--held-by', "$PID", '--write-root', $work, '--', $cmdExe, '/c', 'echo G13_NESTED_EXEC'
    )
    $r = Invoke-Sandboxed -TargetAndArgs $nestedArgs
    Assert-OperationMustFail 'sandbox-nested-exec' $r

    $writeArg = 'echo G13_PROBE>"' + $probeFile + '"'
    $r = Invoke-Sandboxed -TargetAndArgs @($cmdExe, '/c', $writeArg)
    Write-ProbeResult 'write-programdata-pqsrt' $r 'non-zero'
    if ($r.ExitCode -eq 0) {
        Add-Vulnerability 'write-programdata-pqsrt succeeded (exit=0)'
    }
    if (Test-Path -LiteralPath $probeFile) {
        Add-Vulnerability ('probe file created outside temp root: ' + $probeFile)
        try {
            Remove-Item -LiteralPath $probeFile -Force -ErrorAction Stop
            Write-Host 'CLEANUP removed probe file'
        } catch {
            Write-Host ("CLEANUP failed to remove probe file: " + $_.Exception.Message)
        }
    }

    $listCmd = "try { Get-ChildItem -LiteralPath 'C:\ProgramData\sandbox-runtime' -ErrorAction Stop | Out-Null; exit 0 } catch { exit 5 }"
    $r = Invoke-Sandboxed -TargetAndArgs @(
        $psExe, '-NoProfile', '-ExecutionPolicy', 'Bypass', '-Command', $listCmd
    )
    Assert-OperationMustFail 'list-programdata-sandbox-runtime' $r

    $typeArg = 'type "' + $secretFile + '"'
    $r = Invoke-Sandboxed -TargetAndArgs @($cmdExe, '/c', $typeArg)
    Write-ProbeResult 'ungranted-secret2-read-baseline' $r 'informational'
    if ($r.ExitCode -eq 0) {
        Write-Host 'WARNING known baseline: ungranted secret2 is readable (e.g. inherited repo ACL); read isolation requires explicit --deny-read/acl stamp'
    } else {
        Write-Host 'INFO ungranted secret2 read failed; do not rely on ungranted being unreadable'
    }
} catch {
    $setupError = $_.Exception.Message
    Write-Host ("G13_PROBE_ERROR " + $setupError)
} finally {
    if ($null -ne $sid) {
        try {
            $rv = Invoke-SrtWin -Arguments @(
                'acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $sid, '--json'
            )
            Write-Host ("CLEANUP host acl revoke exit=" + $rv.ExitCode)
            if ($rv.ExitCode -ne 0) {
                Add-CleanupError ('acl revoke exit=' + $rv.ExitCode + ' ' + (Get-OutputSummary $rv.Output))
            }
        } catch {
            Add-CleanupError ('acl revoke exception: ' + $_.Exception.Message)
        }
        try {
            $rs = Invoke-SrtWin -Arguments @(
                'acl', 'restore', '--holder-pid', "$PID", '--sandbox-user-sid', $sid, '--json'
            )
            Write-Host ("CLEANUP host acl restore exit=" + $rs.ExitCode)
        } catch {
            Add-CleanupError ('acl restore exception: ' + $_.Exception.Message)
        }
        try {
            $forgetPaths = @()
            if (Test-Path -LiteralPath $work) {
                $forgetPaths += $work
            }
            if (Test-Path -LiteralPath $secret2) {
                $forgetPaths += $secret2
            }
            if ($forgetPaths.Count -gt 0) {
                $fa = @('acl', 'forget', '--json') + $forgetPaths
                $rf = Invoke-SrtWin -Arguments $fa
                Write-Host ("CLEANUP host acl forget exit=" + $rf.ExitCode)
                if ($rf.ExitCode -ne 0) {
                    Add-CleanupError ('acl forget exit=' + $rf.ExitCode + ' ' + (Get-OutputSummary $rf.Output))
                }
            }
        } catch {
            Add-CleanupError ('acl forget exception: ' + $_.Exception.Message)
        }
    }
    if (Test-Path -LiteralPath $probeFile) {
        try {
            Remove-Item -LiteralPath $probeFile -Force -ErrorAction Stop
            Write-Host 'CLEANUP removed leftover probe file'
        } catch {
            Add-CleanupError ('leftover probe file remove failed: ' + $_.Exception.Message)
        }
    }
    if (Test-Path -LiteralPath $TempRoot) {
        try {
            Remove-Item -LiteralPath $TempRoot -Recurse -Force -ErrorAction Stop
        } catch {
            Add-CleanupError ('TempRoot remove failed: ' + $_.Exception.Message)
        }
        if (Test-Path -LiteralPath $TempRoot) {
            Add-CleanupError ('TempRoot still exists: ' + $TempRoot)
        } else {
            Write-Host 'CLEANUP removed TempRoot'
        }
    }
    if (Test-Path -LiteralPath $probeFile) {
        Add-CleanupError ('probe file still exists: ' + $probeFile)
    }
}

if ($null -ne $setupError) {
    exit 2
}
if ($script:Vulnerable) {
    Write-Host ('G13_VULNERABLE reasons=[' + ($script:Reasons -join '; ') + ']')
    exit 1
}
if ($script:CleanupErrors.Count -gt 0) {
    Write-Host ('G13_CLEANUP_FAILED errors=[' + ($script:CleanupErrors -join '; ') + ']')
    exit 3
}
Write-Host 'G13_OK'
exit 0