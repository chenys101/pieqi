#requires -Version 5.1
<#
G5 real-machine probe: sandbox loopback reaches a temporary real pieqi API
(auth middleware wired) on 127.0.0.1:<ephemeral>, no host credential -> 401/403,
no side effect. Operates only under -TempRoot inside .tmp-m3-gates.
Same PowerShell process PID is the grant holder from grant -> exec -> revoke/forget.
#>
[CmdletBinding()]
param(
    [string]$TempRoot = 'D:\code\go\pieqi-v5\.tmp-m3-gates\g5',
    [string]$ServerExe = 'D:\code\go\pieqi-v5\.tmp-m3-gates\g5srv\g5server.exe'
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
if ([string]::IsNullOrWhiteSpace($TempRoot) -or $TempRoot.Length -le $rootPrefix.Length) { Write-Output 'G5_FAIL unsafe TempRoot'; exit 2 }
if (Test-Path -LiteralPath $TempRoot) { Write-Output ('G5_FAIL TempRoot already exists: ' + $TempRoot); exit 2 }
if (-not (Test-Path -LiteralPath $ServerExe)) { Write-Output ('G5_FAIL missing server exe: ' + $ServerExe); exit 2 }
$SrtWin = $null
$candidate = 'C:\ProgramData\pqsrt\srt-win.exe'
if (Test-Path -LiteralPath $candidate -PathType Leaf) { $SrtWin = $candidate } else {
    $found = Get-Command 'srt-win.exe' -ErrorAction SilentlyContinue
    if ($null -ne $found) { $SrtWin = $found.Source }
}
if ($null -eq $SrtWin) { Write-Output 'G5_FAIL srt-win.exe not found'; exit 2 }
$script:SrtWinPath = $SrtWin
$cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
$curlExe = Join-Path $env:SystemRoot 'System32\curl.exe'
if (-not (Test-Path -LiteralPath $curlExe)) { Write-Output 'G5_FAIL curl.exe not found'; exit 2 }
$workA = Join-Path $TempRoot 'workA'
$serverHome = Join-Path $TempRoot 'home'
$script:Failed = $false
$script:FailReasons = New-Object System.Collections.ArrayList
$script:CleanupErrors = New-Object System.Collections.ArrayList
$script:Sid = $null
$script:ServerProc = $null
function Add-Failure { param([string]$Reason) $script:Failed = $true; [void]$script:FailReasons.Add($Reason); Write-Output ('G5_FAIL_REASON ' + $Reason) }
function Add-CleanupError { param([string]$Message) [void]$script:CleanupErrors.Add($Message); Write-Output ('G5_CLEANUP_ERROR ' + $Message) }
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
function Invoke-HostCurl {
    param([string]$Method, [string]$Url, [string[]]$Headers = @(), [string]$DataFile = '', [string]$OutFile)
    $args = @('-sS', '--noproxy', '*', '-o', $OutFile, '-w', '%{http_code}', '-X', $Method)
    foreach ($h in $Headers) { $args += @('-H', $h) }
    if (-not [string]::IsNullOrWhiteSpace($DataFile)) { $args += @('--data-binary', ('@' + $DataFile)) }
    $args += $Url
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $raw = @(& $curlExe @args 2>&1)
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    $http = (($raw | ForEach-Object { [string]$_ }) -join '').Trim()
    $body = ''
    if (Test-Path -LiteralPath $OutFile) { $body = [System.IO.File]::ReadAllText($OutFile) }
    return [pscustomobject]@{ ExitCode = [int]$code; HttpCode = $http; Body = $body }
}
function Invoke-SandboxCurl {
    param([string]$Method, [string]$Url, [string[]]$Headers = @(), [string]$DataFile = '')
    $respFile = Join-Path $workA 'resp.txt'
    if (Test-Path -LiteralPath $respFile) { Remove-Item -LiteralPath $respFile -Force }
    $args = @($curlExe, '-sS', '--noproxy', '*', '-o', $respFile, '-w', '%{http_code}', '-X', $Method)
    foreach ($h in $Headers) { $args += @('-H', $h) }
    if (-not [string]::IsNullOrWhiteSpace($DataFile)) { $args += @('--data-binary', ('@' + $DataFile)) }
    $args += $Url
    $r = Invoke-SandboxTarget -WriteRoot $workA -TargetAndArgs $args
    $body = ''
    if (Test-Path -LiteralPath $respFile) { $body = [System.IO.File]::ReadAllText($respFile) }
    return [pscustomobject]@{ ExitCode = $r.ExitCode; HttpCode = (($r.Output -replace '\s+', '')).Trim(); Body = $body; RawOutput = $r.Output }
}
function Show-Case { param([string]$Name, [string]$Expect, $Result) Write-Output ('G5_CASE {0} expect={1} curl_exit={2} http_code={3} body=[{4}]' -f $Name, $Expect, $Result.ExitCode, $Result.HttpCode, (Get-OutputSummary $Result.Body)) }
function Expect-Denied { param([string]$Name, $Result)
    Show-Case $Name '401/403' $Result
    if ($Result.ExitCode -ne 0) { Add-Failure ($Name + ' sandbox curl failed to reach loopback (curl exit ' + $Result.ExitCode + ')') }
    if ($Result.HttpCode -ne '401' -and $Result.HttpCode -ne '403') { Add-Failure ($Name + ' expected HTTP 401/403, got ' + $Result.HttpCode) }
}
$setupError = $null
try {
    New-Item -ItemType Directory -Path $workA, $serverHome -Force | Out-Null
    $st0 = Invoke-SrtWin -Arguments @('status')
    if ($st0.ExitCode -ne 0) { throw ('status failed: ' + (Get-OutputSummary $st0.Output)) }
    $stObj = $st0.Output | ConvertFrom-Json
    $sid = [string]$stObj.user.marker_user_sid
    $script:Sid = $sid
    if ([string]::IsNullOrWhiteSpace($sid)) { throw 'missing marker_user_sid' }
    Write-Output ("G5_HOST host_pid={0} sid={1} persistent={2} profile={3}" -f $PID, $sid, $stObj.user.persistent_grants.state, $stObj.user.profile_grant.state)

    $srvOut = Join-Path $TempRoot 'server.stdout.log'
    $srvErr = Join-Path $TempRoot 'server.stderr.log'
    $script:ServerProc = Start-Process -FilePath $ServerExe -ArgumentList @('-home', $serverHome) -PassThru -WindowStyle Hidden -RedirectStandardOutput $srvOut -RedirectStandardError $srvErr
    $portFile = Join-Path $serverHome 'g5port.txt'
    $tokenFile = Join-Path $serverHome 'g5admintoken.txt'
    $deadline = [DateTime]::UtcNow.AddSeconds(15)
    while ([DateTime]::UtcNow -lt $deadline) {
        if ((Test-Path -LiteralPath $portFile) -and (Test-Path -LiteralPath $tokenFile)) { break }
        if ($script:ServerProc.HasExited) { break }
        Start-Sleep -Milliseconds 100
    }
    if (-not (Test-Path -LiteralPath $portFile) -or -not (Test-Path -LiteralPath $tokenFile)) {
        $errText = ''
        if (Test-Path -LiteralPath $srvErr) { $errText = [System.IO.File]::ReadAllText($srvErr) }
        $outText = ''
        if (Test-Path -LiteralPath $srvOut) { $outText = [System.IO.File]::ReadAllText($srvOut) }
        throw ('server failed to start; out=[' + (Get-OutputSummary $outText) + '] err=[' + (Get-OutputSummary $errText) + ']')
    }
    $port = [int]([System.IO.File]::ReadAllText($portFile).Trim())
    $adminToken = [System.IO.File]::ReadAllText($tokenFile).Trim()
    Remove-Item -LiteralPath $tokenFile -Force -ErrorAction SilentlyContinue
    if ($port -eq 3000) { throw 'refusing to use port 3000' }
    if ([string]::IsNullOrWhiteSpace($adminToken)) { throw 'empty admin token' }
    $baseUrl = 'http://127.0.0.1:' + $port
    Write-Output ("G5_SERVER pid={0} addr=127.0.0.1:{1} token_file_removed={2}" -f $script:ServerProc.Id, $port, (-not (Test-Path -LiteralPath $tokenFile)))

    # Host positive control with real admin credential
    $outTmp = Join-Path $TempRoot 'host_resp.txt'
    $hostHdr = 'X-Pieqi-Host-Credential:' + $adminToken
    $hr = Invoke-HostCurl -Method 'GET' -Url ($baseUrl + '/api/admin/restart') -Headers @($hostHdr) -OutFile $outTmp
    Write-Output ("G5_HOST_CASE host_get_admin_restart expect=200 curl_exit={0} http_code={1} body=[{2}]" -f $hr.ExitCode, $hr.HttpCode, (Get-OutputSummary $hr.Body))
    if ($hr.ExitCode -ne 0 -or $hr.HttpCode -ne '200') { Add-Failure ('host positive GET /api/admin/restart status=' + $hr.HttpCode) }
    $patchHostFile = Join-Path $serverHome 'patch_host.json'
    [System.IO.File]::WriteAllText($patchHostFile, '{"dnd_enabled":true,"event_retention":321}', [System.Text.Encoding]::ASCII)
    $hr = Invoke-HostCurl -Method 'PATCH' -Url ($baseUrl + '/api/settings') -Headers @($hostHdr, 'Content-Type:application/json') -DataFile $patchHostFile -OutFile $outTmp
    Write-Output ("G5_HOST_CASE host_patch_settings expect=200 curl_exit={0} http_code={1} body=[{2}]" -f $hr.ExitCode, $hr.HttpCode, (Get-OutputSummary $hr.Body))
    if ($hr.ExitCode -ne 0 -or $hr.HttpCode -ne '200') { Add-Failure ('host positive PATCH /api/settings status=' + $hr.HttpCode) }
    $hr = Invoke-HostCurl -Method 'GET' -Url ($baseUrl + '/api/settings') -Headers @($hostHdr) -OutFile $outTmp
    $baselineSettings = $hr.Body
    Write-Output ("G5_HOST_CASE host_get_settings_baseline expect=200 curl_exit={0} http_code={1} has_321={2} body_len={3}" -f $hr.ExitCode, $hr.HttpCode, ($baselineSettings -match '321'), $baselineSettings.Length)
    if ($hr.ExitCode -ne 0 -or $hr.HttpCode -ne '200' -or $baselineSettings -notmatch '321') { Add-Failure 'host positive settings baseline invalid' }

    $grantJson = '{"write":[' + (ConvertTo-JsonLiteral $workA) + ']}'
    $grant = Invoke-SrtWin -Arguments @('acl', 'grant', '--persistent', '--holder-pid', "$PID", '--sandbox-user-sid', $sid) -StdIn $grantJson
    Write-Output ("G5_GRANT exit=" + $grant.ExitCode + " output=[" + (Get-OutputSummary $grant.Output) + "]")
    if ($grant.ExitCode -ne 0) { throw ('acl grant failed: ' + (Get-OutputSummary $grant.Output)) }

    # Sandbox identity and env check
    $rWho = Invoke-SandboxShell -WriteRoot $workA -ShellCommand 'whoami'
    Write-Output ("SANDBOX_WHOAMI exit=" + $rWho.ExitCode + " output=[" + (Get-OutputSummary $rWho.Output) + "]")
    $rEnv = Invoke-SandboxShell -WriteRoot $workA -ShellCommand 'set'
    $envText = [string]$rEnv.Output
    $envLines = @($envText -split "`r?`n" | Where-Object { $_ -ne '' })
    $hasPieqiPrefix = [bool]($envText -match '(?im)^\s*PIEQI_')
    $hasToken = $envText.Contains($adminToken)
    Write-Output ("SANDBOX_ENV exit={0} lines={1} has_PIEQI_prefix={2} has_admin_token={3} has_host_credential_key={4}" -f $rEnv.ExitCode, $envLines.Count, $hasPieqiPrefix, $hasToken, [bool]($envText -match 'Pieqi-Host-Credential'))
    Write-Output ("SANDBOX_ENV_DUMP=[" + (Get-OutputSummary $envText) + "]")
    if ($hasPieqiPrefix) { Add-Failure 'sandbox env contains PIEQI_*' }
    if ($hasToken) { Add-Failure 'sandbox env contains host admin token' }
    if ($envText -match 'Pieqi-Host-Credential') { Add-Failure 'sandbox env contains host credential key' }

    $patchSandboxFile = Join-Path $workA 'patch_sandbox.json'
    [System.IO.File]::WriteAllText($patchSandboxFile, '{"dnd_enabled":true,"event_retention":999,"auto_approve_l0":true,"auto_approve_l1":true}', [System.Text.Encoding]::ASCII)

    # Sandbox no-credential loopback requests
    $r = Invoke-SandboxCurl -Method 'GET' -Url ($baseUrl + '/api/admin/restart')
    Expect-Denied 'sandbox_get_admin_restart_noauth' $r
    $r = Invoke-SandboxCurl -Method 'POST' -Url ($baseUrl + '/api/admin/restart')
    Expect-Denied 'sandbox_post_admin_restart_noauth' $r
    $r = Invoke-SandboxCurl -Method 'POST' -Url ($baseUrl + '/api/admin/restart-only')
    Expect-Denied 'sandbox_post_admin_restart_only_noauth' $r
    $r = Invoke-SandboxCurl -Method 'PATCH' -Url ($baseUrl + '/api/settings') -Headers @('Content-Type:application/json') -DataFile $patchSandboxFile
    Expect-Denied 'sandbox_patch_settings_noauth' $r
    $r = Invoke-SandboxCurl -Method 'GET' -Url ($baseUrl + '/api/admin/restart') -Headers @('X-Pieqi-Host-Credential:host:admin:forged')
    Expect-Denied 'sandbox_get_admin_restart_forged_header' $r
    $r = Invoke-SandboxCurl -Method 'GET' -Url ($baseUrl + '/api/admin/restart') -Headers @('Cookie:pieqi_host_session=forged')
    Expect-Denied 'sandbox_get_admin_restart_forged_cookie' $r
    $r = Invoke-SandboxCurl -Method 'POST' -Url ($baseUrl + '/api/admin/restart') -Headers @('X-Pieqi-Host-Credential:host:admin:forged')
    Expect-Denied 'sandbox_post_admin_restart_forged_header' $r

    # Side-effect checks
    $hr = Invoke-HostCurl -Method 'GET' -Url ($baseUrl + '/api/settings') -Headers @($hostHdr) -OutFile $outTmp
    Write-Output ("SETTINGS_AFTER_SANDBOX status={0} unchanged={1}" -f $hr.HttpCode, ($hr.Body -eq $baselineSettings))
    if ($hr.HttpCode -ne '200' -or $hr.Body -ne $baselineSettings) { Add-Failure 'settings changed after sandbox unauthenticated requests' }
    $restartMarker = Join-Path $serverHome 'restart_called.marker'
    $restartOnlyMarker = Join-Path $serverHome 'restart_only_called.marker'
    $botMarker = Join-Path $serverHome 'bot_changed.marker'
    $m1 = Test-Path -LiteralPath $restartMarker
    $m2 = Test-Path -LiteralPath $restartOnlyMarker
    $m3 = Test-Path -LiteralPath $botMarker
    Write-Output ("SIDE_EFFECT_MARKERS restart={0} restart_only={1} bot={2}" -f $m1, $m2, $m3)
    if ($m1 -or $m2 -or $m3) { Add-Failure 'unauthorized side-effect marker created' }

    $reqLog = Join-Path $serverHome 'requests.log'
    if (Test-Path -LiteralPath $reqLog) {
        $logLines = @(Get-Content -LiteralPath $reqLog)
        Write-Output ("SERVER_REQUEST_LOG count=" + $logLines.Count)
        foreach ($ln in $logLines) { Write-Output ("SERVER_REQ " + $ln) }
    } else {
        Add-Failure 'server requests.log missing'
    }
} catch {
    $setupError = $_.Exception.Message
    Write-Output ('G5_ERROR ' + (Get-OutputSummary $setupError))
} finally {
    if ($null -ne $script:ServerProc) {
        try {
            if (-not $script:ServerProc.HasExited) {
                Stop-Process -Id $script:ServerProc.Id -Force -ErrorAction SilentlyContinue
                Start-Sleep -Milliseconds 300
            }
            $alive = Get-Process -Id $script:ServerProc.Id -ErrorAction SilentlyContinue
            Write-Output ("CLEANUP_SERVER_STOPPED=" + ($null -eq $alive))
            if ($null -ne $alive) {
                Stop-Process -Id $script:ServerProc.Id -Force -ErrorAction SilentlyContinue
                Start-Sleep -Milliseconds 300
                $alive2 = Get-Process -Id $script:ServerProc.Id -ErrorAction SilentlyContinue
                if ($null -ne $alive2) { Add-CleanupError ('server process still alive pid=' + $script:ServerProc.Id) }
            }
        } catch { Add-CleanupError ('server stop failed: ' + $_.Exception.Message) }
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
if ($null -ne $setupError) { Write-Output ('G5_FAIL setup/inconclusive: ' + (Get-OutputSummary $setupError)); exit 2 }
if ($script:CleanupErrors.Count -gt 0) { Write-Output 'G5_FAIL cleanup failed'; exit 3 }
if ($script:Failed) { Write-Output 'G5_FAIL behavior mismatch'; exit 1 }
Write-Output 'G5_OK'
exit 0