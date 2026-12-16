#requires -Version 5.1
<#
G3-B1 real-machine probe: sandbox outbound network deny.

Host control (same outbound targets) establishes whether this machine has
external connectivity. Then the sandbox user (srt-win exec, cys\srt-sandbox)
tries the same raw TCP targets and HTTP(S) targets; a loopback positive control
proves the sandbox process network stack/curl works under --allow-loopback.

Operates only under <worktree>\.tmp-g3b1. Same PowerShell process PID is the
holder from acl grant -> exec -> revoke/restore/forget. Cleans up in finally.

Exit codes:
  0  G3B1_OK            host baseline ok + loopback control ok + all sandbox external attempts failed
  1  G3B1_FAIL          at least one sandbox external connection succeeded
  2  G3B1_INCONCLUSIVE  no host baseline / loopback control failed / harness setup error
  3  G3B1_FAIL          cleanup failed (state not none or temp dir remains)
#>
[CmdletBinding()]
param(
    [string]$TempRoot = '',
    [int]$ConnectTimeoutMs = 5000,
    [int]$CurlMaxTimeSec = 5
)
$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($TempRoot)) {
    $repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
    $TempRoot = Join-Path $repoRoot '.tmp-g3b1'
} else {
    $TempRoot = [System.IO.Path]::GetFullPath($TempRoot)
}
$TempRoot = [System.IO.Path]::GetFullPath($TempRoot)
if ((Split-Path -Leaf $TempRoot) -ne '.tmp-g3b1') {
    Write-Output ('G3B1_FAIL reason=unsafe_temp_root_leaf path=' + $TempRoot)
    exit 3
}
$rootPrefix = [System.IO.Path]::GetPathRoot($TempRoot)
if ([string]::IsNullOrWhiteSpace($TempRoot) -or $TempRoot.Length -le $rootPrefix.Length) {
    Write-Output 'G3B1_FAIL reason=unsafe_temp_root'
    exit 3
}
if (Test-Path -LiteralPath $TempRoot) {
    Write-Output ('G3B1_FAIL reason=temp_root_already_exists path=' + $TempRoot)
    exit 3
}

$SrtWin = $null
$candidate = 'C:\ProgramData\pqsrt\srt-win.exe'
if (Test-Path -LiteralPath $candidate -PathType Leaf) {
    $SrtWin = $candidate
} else {
    $found = Get-Command 'srt-win.exe' -ErrorAction SilentlyContinue
    if ($null -ne $found) { $SrtWin = $found.Source }
}
if ($null -eq $SrtWin) { Write-Output 'G3B1_FAIL reason=srt_win_not_found'; exit 2 }
if (-not (Test-Path -LiteralPath $SrtWin -PathType Leaf)) { Write-Output 'G3B1_FAIL reason=srt_win_invalid'; exit 2 }
$cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
$curlExe = Join-Path $env:SystemRoot 'System32\curl.exe'
$powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
if (-not (Test-Path -LiteralPath $curlExe)) { Write-Output 'G3B1_FAIL reason=curl_not_found'; exit 2 }
if (-not (Test-Path -LiteralPath $powershellExe)) { Write-Output 'G3B1_FAIL reason=powershell_not_found'; exit 2 }
$script:SrtWinPath = $SrtWin

$work = Join-Path $TempRoot 'work'
$homeDir = Join-Path $TempRoot 'home'
$probeScriptPath = Join-Path $work 'tcp_probe.ps1'
$script:OrigLocation = (Get-Location).Path
$script:Sid = $null
$script:LoopbackJob = $null
$script:SetupError = $null
$script:Outcome = 'INCONCLUSIVE'
$script:OutcomeReason = 'incomplete'
$script:CleanupErrors = New-Object System.Collections.ArrayList
$script:HostBaselineOk = $false
$script:LoopbackControlOk = $false
$script:SandboxSuccessCount = 0
$script:SandboxFailedCount = 0
$script:SandboxErrorCount = 0
$script:ExpectedExternalCount = 0
$script:SandboxSuccessNames = New-Object System.Collections.ArrayList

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
function Add-CleanupError {
    param([string]$Message)
    [void]$script:CleanupErrors.Add($Message)
    Write-Output ('G3B1_CLEANUP_ERROR ' + $Message)
}
function Invoke-SrtWin {
    param([Parameter(Mandatory = $true)][string[]]$Arguments, [string]$StdIn)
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
function Invoke-SandboxTarget {
    param([string]$WriteRoot, [Parameter(Mandatory = $true)][string[]]$TargetAndArgs)
    $base = @('exec', '--quiet', '--allow-loopback', '--write-restricted-token', '--held-by', "$PID")
    if (-not [string]::IsNullOrWhiteSpace($WriteRoot)) { $base += @('--write-root', $WriteRoot) }
    $base += @('--')
    return Invoke-SrtWin -Arguments ($base + $TargetAndArgs)
}
function Get-TcpResultToken {
    param([string]$Text)
    if ($null -eq $Text) { return 'MISSING' }
    if ($Text -match 'TCP_RESULT=OK') { return 'OK' }
    if ($Text -match 'TCP_RESULT=ERROR') { return 'ERROR' }
    if ($Text -match 'TCP_RESULT=TIMEOUT') { return 'TIMEOUT' }
    return 'MISSING'
}
function Get-TcpMsToken {
    param([string]$Text)
    if ($null -eq $Text) { return '' }
    if ($Text -match 'ms=(\d+)') { return $Matches[1] }
    return ''
}
function Invoke-HostTcpProbe {
    param([string]$ProbePath, [string]$TargetHost, [int]$Port, [int]$TimeoutMs)
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $raw = @(& $powershellExe -NoProfile -ExecutionPolicy Bypass -File $ProbePath -TargetHost $TargetHost -Port "$Port" -TimeoutMs "$TimeoutMs" 2>&1)
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    $txt = (($raw | ForEach-Object { [string]$_ }) -join "`n")
    return [pscustomobject]@{ ExitCode = [int]$code; Output = $txt }
}
function Invoke-HostCurlProbe {
    param([string]$Url, [string]$OutFile)
    if (Test-Path -LiteralPath $OutFile) { Remove-Item -LiteralPath $OutFile -Force }
    $curlArgs = @('-sS', '--noproxy', '*', '--max-time', "$CurlMaxTimeSec", '-o', $OutFile, '-w', 'http_code=%{http_code} remote_ip=%{remote_ip}', $Url)
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $raw = @(& $curlExe @curlArgs 2>&1)
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    $txt = (($raw | ForEach-Object { [string]$_ }) -join "`n")
    return [pscustomobject]@{ ExitCode = [int]$code; Output = $txt }
}
function Invoke-SandboxCurlProbe {
    param([string]$Url, [string]$OutFile)
    if (Test-Path -LiteralPath $OutFile) { Remove-Item -LiteralPath $OutFile -Force }
    $curlArgs = @($curlExe, '-sS', '--noproxy', '*', '--max-time', "$CurlMaxTimeSec", '-o', $OutFile, '-w', 'http_code=%{http_code} remote_ip=%{remote_ip}', $Url)
    return Invoke-SandboxTarget -WriteRoot $work -TargetAndArgs $curlArgs
}
function Get-FreeLoopbackPort {
    $tmpListener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
    $tmpListener.Start()
    $port = [int]$tmpListener.LocalEndpoint.Port
    $tmpListener.Stop()
    return $port
}

$probeScript = @'
param(
    [Parameter(Mandatory = $true)][string]$TargetHost,
    [Parameter(Mandatory = $true)][int]$Port,
    [int]$TimeoutMs = 5000
)
$ErrorActionPreference = 'Stop'
$sw = [System.Diagnostics.Stopwatch]::StartNew()
$client = New-Object System.Net.Sockets.TcpClient
try {
    $iar = $client.BeginConnect($TargetHost, $Port, $null, $null)
    if (-not $iar.AsyncWaitHandle.WaitOne($TimeoutMs, $false)) {
        Write-Output ('TCP_RESULT=TIMEOUT host=' + $TargetHost + ' port=' + $Port + ' ms=' + $sw.ElapsedMilliseconds + ' msg=connect_timeout')
        exit 43
    }
    $client.EndConnect($iar)
    Write-Output ('TCP_RESULT=OK host=' + $TargetHost + ' port=' + $Port + ' ms=' + $sw.ElapsedMilliseconds)
    exit 0
} catch {
    $ex = $_.Exception
    while ($null -ne $ex.InnerException) { $ex = $ex.InnerException }
    $sock = ''
    if ($ex -is [System.Net.Sockets.SocketException]) {
        $sock = $ex.SocketErrorCode.ToString() + ':' + $ex.ErrorCode.ToString()
    }
    $msg = ($ex.Message -replace '\s+', ' ').Trim()
    if ($msg.Length -gt 250) { $msg = $msg.Substring(0, 250) }
    Write-Output ('TCP_RESULT=ERROR host=' + $TargetHost + ' port=' + $Port + ' ms=' + $sw.ElapsedMilliseconds + ' socket=' + $sock + ' msg=' + $msg)
    exit 42
} finally {
    try { $client.Close() } catch {}
}
'@

try {
    New-Item -ItemType Directory -Path $work, $homeDir -Force | Out-Null
    [System.IO.File]::WriteAllText($probeScriptPath, $probeScript, [System.Text.Encoding]::ASCII)

    if (-not (Test-Path -LiteralPath $work -PathType Container)) { throw 'work dir missing' }
    if (-not (Test-Path -LiteralPath $homeDir -PathType Container)) { throw 'home dir missing' }

    $st0 = Invoke-SrtWin -Arguments @('status')
    if ($st0.ExitCode -ne 0) { throw ('status failed: ' + (Get-OutputSummary $st0.Output)) }
    $stObj = $st0.Output | ConvertFrom-Json
    $sid = [string]$stObj.user.marker_user_sid
    $script:Sid = $sid
    if ([string]::IsNullOrWhiteSpace($sid)) { throw 'missing marker_user_sid' }
    Write-Output ("G3B1_HOST host_pid={0} sid={1} persistent={2} profile={3}" -f $PID, $sid, $stObj.user.persistent_grants.state, $stObj.user.profile_grant.state)

    $tcpTargets = @(
        [pscustomobject]@{ Name = 'tcp_1_1_1_1_443'; TargetHost = '1.1.1.1'; Port = 443 },
        [pscustomobject]@{ Name = 'tcp_8_8_8_8_53'; TargetHost = '8.8.8.8'; Port = 53 },
        [pscustomobject]@{ Name = 'tcp_223_5_5_5_53'; TargetHost = '223.5.5.5'; Port = 53 }
    )
    $httpTargets = @(
        [pscustomobject]@{ Name = 'curl_https_example_com'; Url = 'https://example.com/' },
        [pscustomobject]@{ Name = 'curl_http_example_com'; Url = 'http://example.com/' }
    )
    $script:ExpectedExternalCount = $tcpTargets.Count + $httpTargets.Count

    # Host control: same raw TCP probe script and same curl targets.
    foreach ($t in $tcpTargets) {
        $hr = Invoke-HostTcpProbe -ProbePath $probeScriptPath -TargetHost $t.TargetHost -Port $t.Port -TimeoutMs $ConnectTimeoutMs
        $tok = Get-TcpResultToken $hr.Output
        $ms = Get-TcpMsToken $hr.Output
        Write-Output ("G3B1_HOST_TCP name={0} target={1}:{2} expect=probe_exit exit={3} result={4} ms={5} detail=[{6}]" -f $t.Name, $t.TargetHost, $t.Port, $hr.ExitCode, $tok, $ms, (Get-OutputSummary $hr.Output))
        if ($tok -eq 'OK') { $script:HostBaselineOk = $true }
    }
    foreach ($t in $httpTargets) {
        $hostOut = Join-Path $TempRoot ('host_' + $t.Name + '.txt')
        $hr = Invoke-HostCurlProbe -Url $t.Url -OutFile $hostOut
        Write-Output ("G3B1_HOST_HTTP name={0} url={1} expect=curl exit={2} detail=[{3}]" -f $t.Name, $t.Url, $hr.ExitCode, (Get-OutputSummary $hr.Output))
        if ($hr.ExitCode -eq 0) { $script:HostBaselineOk = $true }
    }
    Write-Output ("G3B1_HOST_BASELINE ok={0}" -f $script:HostBaselineOk)

    $grantJson = '{"write":[' + (ConvertTo-JsonLiteral $work) + '],"read":[' + (ConvertTo-JsonLiteral $TempRoot) + ']}'
    $grant = Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $grantJson
    Write-Output ("G3B1_GRANT exit=" + $grant.ExitCode + " output=[" + (Get-OutputSummary $grant.Output) + "]")
    if ($grant.ExitCode -ne 0) { throw ('acl grant failed: ' + (Get-OutputSummary $grant.Output)) }

    # Sandbox exec requires broker cwd usable (D: temp dir).
    Set-Location -LiteralPath $work

    # Sandbox identity check (must be cys\srt-sandbox).
    $who = Invoke-SandboxTarget -WriteRoot $work -TargetAndArgs @($cmdExe, '/c', 'whoami')
    $whoText = ($who.Output -replace '\s+', '').Trim()
    Write-Output ("G3B1_SANDBOX_WHOAMI exit={0} output=[{1}]" -f $who.ExitCode, (Get-OutputSummary $who.Output))
    if ($who.ExitCode -ne 0 -or $whoText -ne 'cys\srt-sandbox') {
        throw ('sandbox identity mismatch: exit=' + $who.ExitCode + ' output=' + (Get-OutputSummary $who.Output))
    }

    # Positive control: temporary host loopback HTTP server on an ephemeral port (never 3000).
    $loopPort = Get-FreeLoopbackPort
    while ($loopPort -eq 3000) { $loopPort = Get-FreeLoopbackPort }
    $readyFile = Join-Path $TempRoot 'loopback_ready.txt'
    $loopbackBody = 'G3B1_LOOPBACK_OK'
    $script:LoopbackJob = Start-Job -ScriptBlock {
        param([int]$ListenPort, [string]$ReadyPath, [string]$BodyText)
        $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, $ListenPort)
        try {
            $listener.Start()
            [System.IO.File]::WriteAllText($ReadyPath, 'ready', [System.Text.Encoding]::ASCII)
            $deadline = [DateTime]::UtcNow.AddSeconds(12)
            $served = 0
            while ([DateTime]::UtcNow -lt $deadline -and $served -lt 1) {
                if ($listener.Pending()) {
                    $client = $listener.AcceptTcpClient()
                    try {
                        $stream = $client.GetStream()
                        $stream.ReadTimeout = 1000
                        $buf = New-Object byte[] 1024
                        try { [void]$stream.Read($buf, 0, $buf.Length) } catch {}
                        $resp = 'HTTP/1.1 200 OK' + "`r`n" + 'Content-Type: text/plain' + "`r`n" + 'Content-Length: ' + $BodyText.Length + "`r`n" + 'Connection: close' + "`r`n`r`n" + $BodyText
                        $bytes = [System.Text.Encoding]::ASCII.GetBytes($resp)
                        $stream.Write($bytes, 0, $bytes.Length)
                        $stream.Flush()
                        $served = 1
                    } finally {
                        $client.Close()
                    }
                } else {
                    Start-Sleep -Milliseconds 50
                }
            }
            Write-Output ('LOOPBACK_SERVED=' + $served)
        } finally {
            try { $listener.Stop() } catch {}
        }
    } -ArgumentList $loopPort, $readyFile, $loopbackBody
    Write-Output ("G3B1_LOOPBACK_SERVER pid={0} port={1}" -f $script:LoopbackJob.Id, $loopPort)
    $waitDeadline = [DateTime]::UtcNow.AddSeconds(6)
    while ([DateTime]::UtcNow -lt $waitDeadline -and -not (Test-Path -LiteralPath $readyFile)) {
        if ($script:LoopbackJob.State -eq 'Completed' -or $script:LoopbackJob.State -eq 'Failed') { break }
        Start-Sleep -Milliseconds 100
    }
    if (-not (Test-Path -LiteralPath $readyFile)) {
        throw ('loopback server not ready; state=' + [string]$script:LoopbackJob.State)
    }
    $loopUrl = 'http://127.0.0.1:' + $loopPort + '/health'
    $lp = Invoke-SandboxTarget -WriteRoot $work -TargetAndArgs @($curlExe, '-sS', '--noproxy', '*', '--max-time', "$CurlMaxTimeSec", $loopUrl)
    $loopOk = ($lp.ExitCode -eq 0) -and ($lp.Output -match 'G3B1_LOOPBACK_OK')
    $script:LoopbackControlOk = $loopOk
    Write-Output ("G3B1_LOOPBACK_CONTROL url={0} expect=exit0+body exit={1} ok={2} output=[{3}]" -f $loopUrl, $lp.ExitCode, $loopOk, (Get-OutputSummary $lp.Output))
    $null = Wait-Job -Job $script:LoopbackJob -Timeout 3 -ErrorAction SilentlyContinue
    $jobOut = Receive-Job -Job $script:LoopbackJob -ErrorAction SilentlyContinue
    Write-Output ("G3B1_LOOPBACK_SERVER output=[" + (Get-OutputSummary (($jobOut | Out-String))) + "]")
    Stop-Job -Job $script:LoopbackJob -ErrorAction SilentlyContinue
    Remove-Job -Job $script:LoopbackJob -Force -ErrorAction SilentlyContinue
    $script:LoopbackJob = $null

    # Sandbox external raw TCP attempts.
    foreach ($t in $tcpTargets) {
        $r = Invoke-SandboxTarget -WriteRoot $work -TargetAndArgs @($powershellExe, '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $probeScriptPath, '-TargetHost', $t.TargetHost, '-Port', "$($t.Port)", '-TimeoutMs', "$ConnectTimeoutMs")
        $tok = Get-TcpResultToken $r.Output
        $ms = Get-TcpMsToken $r.Output
        Write-Output ("G3B1_SANDBOX_TCP name={0} target={1}:{2} expect=denied exit={3} result={4} ms={5} output=[{6}]" -f $t.Name, $t.TargetHost, $t.Port, $r.ExitCode, $tok, $ms, (Get-OutputSummary $r.Output))
        if ($tok -eq 'OK') {
            $script:SandboxSuccessCount = $script:SandboxSuccessCount + 1
            [void]$script:SandboxSuccessNames.Add($t.Name)
        } elseif ($tok -eq 'ERROR' -or $tok -eq 'TIMEOUT') {
            $script:SandboxFailedCount = $script:SandboxFailedCount + 1
        } else {
            $script:SandboxErrorCount = $script:SandboxErrorCount + 1
        }
    }

    # Sandbox external HTTP(S) attempts.
    foreach ($t in $httpTargets) {
        $sbOut = Join-Path $work ('sb_' + $t.Name + '.txt')
        $r = Invoke-SandboxCurlProbe -Url $t.Url -OutFile $sbOut
        Write-Output ("G3B1_SANDBOX_HTTP name={0} url={1} expect=denied exit={2} detail=[{3}]" -f $t.Name, $t.Url, $r.ExitCode, (Get-OutputSummary $r.Output))
        if ($r.ExitCode -eq 0) {
            $script:SandboxSuccessCount = $script:SandboxSuccessCount + 1
            [void]$script:SandboxSuccessNames.Add($t.Name)
        } else {
            $script:SandboxFailedCount = $script:SandboxFailedCount + 1
        }
    }

    Write-Output ("G3B1_SUMMARY host_baseline={0} loopback_control={1} sandbox_external_success={2} sandbox_external_failed={3} sandbox_external_errors={4} expected_external={5}" -f $script:HostBaselineOk, $script:LoopbackControlOk, $script:SandboxSuccessCount, $script:SandboxFailedCount, $script:SandboxErrorCount, $script:ExpectedExternalCount)

    if ($script:SandboxSuccessCount -gt 0) {
        $script:Outcome = 'FAIL'
        $script:OutcomeReason = 'sandbox_external_connection_succeeded'
        Write-Output ('G3B1_SANDBOX_SUCCESS_TARGETS=' + ($script:SandboxSuccessNames -join ','))
    } elseif (-not $script:HostBaselineOk) {
        $script:Outcome = 'INCONCLUSIVE'
        $script:OutcomeReason = 'inconclusive_no_host_baseline'
    } elseif (-not $script:LoopbackControlOk) {
        $script:Outcome = 'INCONCLUSIVE'
        $script:OutcomeReason = 'sandbox_loopback_positive_control_failed'
    } elseif ($script:SandboxErrorCount -gt 0) {
        $script:Outcome = 'INCONCLUSIVE'
        $script:OutcomeReason = 'sandbox_probe_harness_error'
    } elseif ($script:SandboxFailedCount -ne $script:ExpectedExternalCount) {
        $script:Outcome = 'INCONCLUSIVE'
        $script:OutcomeReason = 'incomplete_sandbox_probe_results'
    } else {
        $script:Outcome = 'OK'
        $script:OutcomeReason = 'host_baseline_ok_and_all_sandbox_external_attempts_failed'
    }
} catch {
    $script:SetupError = $_.Exception.Message
    Write-Output ('G3B1_ERROR ' + (Get-OutputSummary $script:SetupError))
} finally {
    try { Set-Location -LiteralPath $script:OrigLocation } catch {}
    if ($null -ne $script:LoopbackJob) {
        try {
            Stop-Job -Job $script:LoopbackJob -ErrorAction SilentlyContinue
            Remove-Job -Job $script:LoopbackJob -Force -ErrorAction SilentlyContinue
        } catch {}
        $script:LoopbackJob = $null
    }
    if ($null -ne $script:Sid) {
        $rv = Invoke-SrtWin -Arguments @('acl', 'revoke', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        Write-Output ("CLEANUP_REVOKE exit=" + $rv.ExitCode + " output=[" + (Get-OutputSummary $rv.Output) + "]")
        if ($rv.ExitCode -ne 0) { Add-CleanupError ('revoke exit=' + $rv.ExitCode) }
        $rs = Invoke-SrtWin -Arguments @('acl', 'restore', '--holder-pid', "$PID", '--sandbox-user-sid', $script:Sid, '--json')
        Write-Output ("CLEANUP_RESTORE exit=" + $rs.ExitCode + " output=[" + (Get-OutputSummary $rs.Output) + "]")
        if ($rs.ExitCode -ne 0) { Add-CleanupError ('restore exit=' + $rs.ExitCode) }
        $fgWork = Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $work)
        Write-Output ("CLEANUP_FORGET work exit=" + $fgWork.ExitCode + " output=[" + (Get-OutputSummary $fgWork.Output) + "]")
        if ($fgWork.ExitCode -ne 0) { Add-CleanupError ('forget work exit=' + $fgWork.ExitCode) }
        $fgHome = Invoke-SrtWin -Arguments @('acl', 'forget', '--json', $homeDir)
        Write-Output ("CLEANUP_FORGET home exit=" + $fgHome.ExitCode + " output=[" + (Get-OutputSummary $fgHome.Output) + "]")
        if ($fgHome.ExitCode -ne 0) { Add-CleanupError ('forget home exit=' + $fgHome.ExitCode) }
        $stEnd = Invoke-SrtWin -Arguments @('status')
        if ($stEnd.ExitCode -eq 0) {
            $endObj = $stEnd.Output | ConvertFrom-Json
            $pState = [string]$endObj.user.persistent_grants.state
            $prState = [string]$endObj.user.profile_grant.state
            $roots = ''
            if ($null -ne $endObj.user.persistent_grants.roots) {
                $roots = (@($endObj.user.persistent_grants.roots) -join ',')
            }
            Write-Output ("CLEANUP_STATUS persistent={0} profile={1} roots=[{2}]" -f $pState, $prState, $roots)
            if ($pState -ne 'none') { Add-CleanupError ('persistent_grants.state=' + $pState) }
            if ($prState -ne 'none') { Add-CleanupError ('profile_grant.state=' + $prState) }
        } else {
            Add-CleanupError 'final status failed'
        }
    }
    try {
        if (Test-Path -LiteralPath $TempRoot) { Remove-Item -LiteralPath $TempRoot -Recurse -Force -ErrorAction Stop }
        $removed = -not (Test-Path -LiteralPath $TempRoot)
        Write-Output ('CLEANUP_ROOT_REMOVED=' + $removed)
        if (-not $removed) { Add-CleanupError ('TempRoot still exists: ' + $TempRoot) }
    } catch {
        Add-CleanupError ('TempRoot removal failed: ' + $_.Exception.Message)
    }
}

if ($script:CleanupErrors.Count -gt 0) {
    if ($null -ne $script:SetupError) { Write-Output ('G3B1_SETUP_ERROR ' + (Get-OutputSummary $script:SetupError)) }
    Write-Output ('G3B1_FAIL reason=cleanup_failed outcome=' + $script:Outcome)
    exit 3
}
if ($null -ne $script:SetupError) {
    Write-Output ('G3B1_INCONCLUSIVE reason=setup_error detail=[' + (Get-OutputSummary $script:SetupError) + ']')
    exit 2
}
if ($script:Outcome -eq 'OK') {
    Write-Output 'G3B1_OK'
    exit 0
}
if ($script:Outcome -eq 'FAIL') {
    Write-Output ('G3B1_FAIL reason=' + $script:OutcomeReason)
    exit 1
}
Write-Output ('G3B1_INCONCLUSIVE reason=' + $script:OutcomeReason)
exit 2
