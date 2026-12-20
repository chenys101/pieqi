#requires -Version 5.1
<#
M3-7 G3-C opt-in real-machine runner (authorized, elevated, serial).

What it does (ONLY with -Execute in an elevated session):
  1. captures baseline audit policy via `auditpol /backup` (exact restore) plus
     parsed File System / Handle Manipulation setting values, and Security log info;
  2. enables Failure auditing on those two subcategories;
  3. adds an inheritable Failure SACL to an isolated probe directory;
  4. runs `pieqi sandbox g3c diagnose` with an isolated config/data-root
     (diagnostic triggers known-failing handle opens, counts 4656 Failure,
      records one g3c_coverage event in the isolated audit DB);
  5. ALWAYS rolls back audit policy to captured baseline (restore preferred) +
     removes the SACL + cleans the probe dir, then verifies the rollback;
  6. writes evidence files + summary.txt under -WorkRoot.

Safety:
  - Refuses to run without -Execute or without elevation.
  - Never touches the real ~/.pieqi, running pieqi, port 3000, services,
    registry, firewall or accounts.
  - Pure ASCII, compatible with Windows PowerShell 5.1.

Exit codes:
  0 ok (diagnostic completed and rollback verified)
  2 usage / -Execute missing
  3 not elevated
  4 baseline capture/parse failed (no change made)
  5 diagnostic or rollback verification failed
#>
[CmdletBinding()]
param(
    [string]$PieqiExe = '',
    [string]$ConfigPath = '',
    [string]$WorkRoot = '',
    [int]$Samples = 3,
    [int]$SettleSeconds = 3,
    [switch]$Execute
)

$ErrorActionPreference = 'Stop'

function Write-Kv {
    param([string]$Key, [string]$Value)
    Write-Output ($Key + '=' + $Value)
}

$script:summary = New-Object System.Collections.ArrayList
function Add-Summary {
    param([string]$Key, [string]$Value)
    [void]$script:summary.Add($Key + '=' + $Value)
    Write-Kv $Key $Value
}

$fsGuid = '{0CCE921D-69AE-11D9-BED3-505054503030}'
$hmGuid = '{0CCE9223-69AE-11D9-BED3-505054503030}'

if (-not $Execute) {
    Write-Output 'G3C_M37_RUNNER=1'
    Write-Output 'EXECUTE=false'
    Write-Output 'NOTE=refusing to run without -Execute (requires explicit user authorization + elevated session)'
    exit 2
}

$elevated = $false
try {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    $elevated = (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
} catch {
    $elevated = $false
}

$repoRoot = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
if ([string]::IsNullOrWhiteSpace($PieqiExe)) { $PieqiExe = Join-Path $repoRoot 'build\pieqi-g3c.exe' }
if ([string]::IsNullOrWhiteSpace($WorkRoot)) { $WorkRoot = Join-Path $repoRoot '.tmp-g3c-optin-run' }
if ([string]::IsNullOrWhiteSpace($ConfigPath)) { $ConfigPath = Join-Path $WorkRoot 'isolated-config.yaml' }

$evidenceDir = Join-Path $WorkRoot 'evidence'
$probeDir = Join-Path $WorkRoot 'probe'
$dataRoot = Join-Path $WorkRoot 'data'

if (-not (Test-Path -LiteralPath $WorkRoot)) { [void](New-Item -ItemType Directory -Path $WorkRoot -Force) }
if (-not (Test-Path -LiteralPath $evidenceDir)) { [void](New-Item -ItemType Directory -Path $evidenceDir -Force) }
# clear previous run evidence files so stale errors/summary never mix with this run
Get-ChildItem -LiteralPath $evidenceDir -File -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue

function Save-Summary {
    $path = Join-Path $evidenceDir 'summary.txt'
    $timestamp = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    $lines = New-Object System.Collections.ArrayList
    [void]$lines.Add('timestamp_utc=' + $timestamp)
    foreach ($l in $script:summary) { [void]$lines.Add($l) }
    Set-Content -LiteralPath $path -Value $lines -Encoding Ascii
}

if (-not $elevated) {
    Add-Summary 'ELEVATED' 'false'
    Add-Summary 'RESULT' 'BLOCKED_NOT_ELEVATED'
    Save-Summary
    Write-Output 'RESULT=BLOCKED_NOT_ELEVATED'
    exit 3
}
Add-Summary 'ELEVATED' 'true'

if (-not (Test-Path -LiteralPath $PieqiExe -PathType Leaf)) {
    Add-Summary 'PIEQI_EXE' 'missing'
    Add-Summary 'RESULT' 'BLOCKED_PIEQI_EXE_MISSING'
    Save-Summary
    exit 2
}
Add-Summary 'PIEQI_EXE_PRESENT' 'true'

# auditpol /get /r output on zh-CN is localized/unreliable to parse; use auditpol /backup CSV instead:
# rows look like "<machine>,<target>,<subcategory>,{GUID},<inclusion>,<exclusion>,<setting 0-3>".
# Parse by locating the row containing the target GUID and scanning fields from the right for an integer.
function Get-AuditSettingFromBackup {
    param([string]$File, [string]$Guid)
    if (-not (Test-Path -LiteralPath $File)) { throw 'auditpol backup file missing' }
    $lines = Get-Content -LiteralPath $File
    foreach ($ln in $lines) {
        $s = [string]$ln
        if (-not $s.ToLowerInvariant().Contains($Guid.ToLowerInvariant())) { continue }
        $fields = $s.Split(',')
        if ($fields.Count -lt 2) { continue }
        for ($i = $fields.Count - 1; $i -ge 0; $i--) {
            $t = $fields[$i].Trim().Trim('"')
            $n = 0
            if ([int]::TryParse($t, [ref]$n)) { return $n }
        }
    }
    throw 'cannot parse setting value from auditpol backup'
}

# Read-only snapshot: auditpol /backup to the given file (does not modify policy), returns exit code.
function Save-AuditBackup {
    param([string]$File)
    if (Test-Path -LiteralPath $File) { Remove-Item -LiteralPath $File -Force -ErrorAction SilentlyContinue }
    $out = & auditpol.exe /backup ('/file:' + $File) 2>&1
    return $LASTEXITCODE
}

function Set-AuditSubcategory {
    param([string]$Guid, [int]$Value)
    $succ = 'disable'
    $fail = 'disable'
    if (($Value -band 1) -ne 0) { $succ = 'enable' }
    if (($Value -band 2) -ne 0) { $fail = 'enable' }
    $out = & auditpol.exe /set ('/subcategory:' + $Guid) ('/success:' + $succ) ('/failure:' + $fail) 2>&1
    return $LASTEXITCODE
}

$fsBaseline = -1
$hmBaseline = -1
$backupFile = Join-Path $evidenceDir 'auditpol-baseline.csv'
$backupOk = $false
$policyChanged = $false
$saclAdded = $false
$diagnoseExit = -1
$diagStatus = ''
$diagRecorded = ''

try {
    # 1) baseline (read-only, needs elevation): backup first, then parse settings from backup CSV
    $bakCode = Save-AuditBackup $backupFile
    if (($bakCode -eq 0) -and (Test-Path -LiteralPath $backupFile)) {
        $backupOk = $true
    }
    Add-Summary 'AUDITPOL_BACKUP_OK' ([string]$backupOk)
    Add-Summary 'AUDITPOL_BACKUP_EXIT' ([string]$bakCode)
    if (-not $backupOk) { throw 'auditpol backup failed; refusing to change policy without baseline' }

    $fsBaseline = Get-AuditSettingFromBackup $backupFile $fsGuid
    $hmBaseline = Get-AuditSettingFromBackup $backupFile $hmGuid
    Add-Summary 'BASELINE_FS_SETTING' ([string]$fsBaseline)
    Add-Summary 'BASELINE_HM_SETTING' ([string]$hmBaseline)
    Set-Content -LiteralPath (Join-Path $evidenceDir 'baseline-auditpol.txt') -Encoding Ascii -Value @(
        ('FS_SETTING=' + $fsBaseline),
        ('HM_SETTING=' + $hmBaseline),
        ('BACKUP_OK=' + $backupOk)
    )
    try {
        $secLog = Get-WinEvent -ListLog Security -ErrorAction Stop
        $logLines = @(
            ('SECURITY_LOG_MAX_SIZE=' + [string]$secLog.MaximumSizeInBytes),
            ('SECURITY_LOG_RECORDS=' + [string]$secLog.RecordCount),
            ('SECURITY_LOG_MODE=' + [string]$secLog.LogMode),
            ('SECURITY_LOG_IS_ENABLED=' + [string]$secLog.IsEnabled)
        )
        Set-Content -LiteralPath (Join-Path $evidenceDir 'baseline-security-log.txt') -Encoding Ascii -Value $logLines
        Add-Summary 'SECURITY_LOG_INFO' 'captured'
    } catch {
        Add-Summary 'SECURITY_LOG_QUERY' 'failed'
    }

    # 2) isolated layout + config
    if (Test-Path -LiteralPath $probeDir) {
        Remove-Item -LiteralPath $probeDir -Recurse -Force -ErrorAction SilentlyContinue
    }
    [void](New-Item -ItemType Directory -Path $probeDir -Force)
    if (Test-Path -LiteralPath $dataRoot) {
        Remove-Item -LiteralPath $dataRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
    [void](New-Item -ItemType Directory -Path $dataRoot -Force)
    $cfgText = "server:`n  port: 3000`nsandbox:`n  enabled: false`n  g3c_audit:`n    enabled: true`n"
    Set-Content -LiteralPath $ConfigPath -Value $cfgText -Encoding Ascii
    $aclBefore = Get-Acl -LiteralPath $probeDir -Audit
    Add-Summary 'PROBE_SACL_RULES_BEFORE' ([string]@($aclBefore.Audit).Count)

    # 3) enable Failure auditing on the two subcategories
    $policyChanged = $true
    $codeFs = Set-AuditSubcategory $fsGuid 2
    $codeHm = Set-AuditSubcategory $hmGuid 2
    Add-Summary 'AUDITPOL_SET_EXIT_FS' ([string]$codeFs)
    Add-Summary 'AUDITPOL_SET_EXIT_HM' ([string]$codeHm)

    $enabledBackup = Join-Path $evidenceDir 'auditpol-enabled.csv'
    $enCode = Save-AuditBackup $enabledBackup
    Add-Summary 'AUDITPOL_ENABLED_SNAPSHOT_EXIT' ([string]$enCode)
    $fsAfter = -1
    $hmAfter = -1
    if ($enCode -eq 0) {
        $fsAfter = Get-AuditSettingFromBackup $enabledBackup $fsGuid
        $hmAfter = Get-AuditSettingFromBackup $enabledBackup $hmGuid
    }
    Add-Summary 'AFTER_ENABLE_FS_SETTING' ([string]$fsAfter)
    Add-Summary 'AFTER_ENABLE_HM_SETTING' ([string]$hmAfter)
    $policyOk = ((($fsAfter -band 2) -ne 0) -and (($hmAfter -band 2) -ne 0))
    Add-Summary 'POLICY_ENABLE_VERIFIED' ([string]$policyOk)
    if (-not $policyOk) { throw 'failure auditing not verifiably enabled' }

    # 4) inheritable Failure SACL on the isolated probe dir
    # NOTE: 5-arg FileSystemAuditRule(IdentityReference, rights, inheritance, propagation, auditFlags)
    # -- auditFlags is LAST, and SID S-1-1-0 avoids localized account-name resolution.
    $inherit = [System.Security.AccessControl.InheritanceFlags]'ContainerInherit,ObjectInherit'
    $prop = [System.Security.AccessControl.PropagationFlags]::None
    $everyone = New-Object System.Security.Principal.SecurityIdentifier('S-1-1-0')
    $rule = New-Object System.Security.AccessControl.FileSystemAuditRule(
        $everyone,
        [System.Security.AccessControl.FileSystemRights]::FullControl,
        $inherit,
        $prop,
        [System.Security.AccessControl.AuditFlags]::Failure)
    $acl = Get-Acl -LiteralPath $probeDir -Audit
    $acl.AddAuditRule($rule)
    Set-Acl -LiteralPath $probeDir -AclObject $acl
    $saclAdded = $true
    $aclAfter = Get-Acl -LiteralPath $probeDir -Audit
    Add-Summary 'PROBE_SACL_RULES_AFTER' ([string]@($aclAfter.Audit).Count)

    # 5) run the diagnostic (isolated config + isolated data root + isolated probe dir)
    $diagOut = Join-Path $evidenceDir 'diagnose.json'
    $diagErr = Join-Path $evidenceDir 'diagnose.stderr.txt'
    $settleArg = ([string]$SettleSeconds) + 's'
    $p = Start-Process -FilePath $PieqiExe -ArgumentList @(
        'sandbox', 'g3c', 'diagnose',
        '--config', $ConfigPath,
        '--data-root', $dataRoot,
        '--probe-dir', $probeDir,
        '--samples', [string]$Samples,
        '--settle', $settleArg,
        '--task-id', 'g3c-m3-7-optin',
        '--json'
    ) -NoNewWindow -Wait -PassThru -RedirectStandardOutput $diagOut -RedirectStandardError $diagErr
    $diagnoseExit = $p.ExitCode
    Add-Summary 'DIAGNOSE_EXIT' ([string]$diagnoseExit)

    if (Test-Path -LiteralPath $diagOut) {
        $jsonText = Get-Content -LiteralPath $diagOut -Raw
        try {
            $res = $jsonText | ConvertFrom-Json
            $diagStatus = [string]$res.status
            $diagRecorded = ([string]$res.recorded).ToLowerInvariant()
            Add-Summary 'DIAGNOSE_STATUS' $diagStatus
            Add-Summary 'DIAGNOSE_RECORDED' $diagRecorded
            Add-Summary 'DIAGNOSE_POLICY_ENABLED' ([string]$res.policy_enabled)
            Add-Summary 'DIAGNOSE_SACL_CONFIGURED' ([string]$res.sacl_configured)
            Add-Summary 'DIAGNOSE_ATTEMPTS' ([string]$res.attempts)
            Add-Summary 'DIAGNOSE_OBSERVED_4656_FAILURE' ([string]$res.observed_4656_failure)
            if ($null -ne $res.error_code) { Add-Summary 'DIAGNOSE_ERROR_CODE' ([string]$res.error_code) }
            if ($null -ne $res.skip_reason) { Add-Summary 'DIAGNOSE_SKIP_REASON' ([string]$res.skip_reason) }
            Add-Summary 'DIAGNOSE_STATS_TOTAL' ([string]$res.stats.total)
            Add-Summary 'DIAGNOSE_STATS_COVERED' ([string]$res.stats.covered)
            Add-Summary 'DIAGNOSE_STATS_SAMPLE_COUNT' ([string]$res.stats.sample_count)
            Add-Summary 'DIAGNOSE_STATS_COVERED_SAMPLE_COUNT' ([string]$res.stats.covered_sample_count)
            Add-Summary 'DIAGNOSE_RECORDER_HEALTH_FAILURES' ([string]$res.recorder_health.failures)
            Add-Summary 'DIAGNOSE_STORE_HEALTH_DROPPED' ([string]$res.store_health.dropped)
            Add-Summary 'DIAGNOSE_STORE_HEALTH_WRITE_FAILURES' ([string]$res.store_health.write_failures)
        } catch {
            Add-Summary 'DIAGNOSE_JSON_PARSE' 'failed'
        }
    }
} catch {
    Add-Summary 'RUNNER_ERROR' 'exception'
    $errText = $_.Exception.ToString()
    if ($errText.Length -gt 4000) { $errText = $errText.Substring(0, 4000) }
    Set-Content -LiteralPath (Join-Path $evidenceDir 'runner-error.txt') -Value $errText -Encoding UTF8
} finally {
    $policyFinalOk = $true
    # rollback audit policy to captured baseline (restore preferred, manual fallback)
    if ($policyChanged) {
        $restored = $false
        if ($backupOk -and (Test-Path -LiteralPath $backupFile)) {
            $resOut = & auditpol.exe /restore ('/file:' + $backupFile) 2>&1
            $resCode = $LASTEXITCODE
            Add-Summary 'ROLLBACK_POLICY_RESTORE_EXIT' ([string]$resCode)
            if ($resCode -eq 0) { $restored = $true }
        }
        if (-not $restored -and $fsBaseline -ge 0 -and $hmBaseline -ge 0) {
            $r1 = Set-AuditSubcategory $fsGuid $fsBaseline
            $r2 = Set-AuditSubcategory $hmGuid $hmBaseline
            Add-Summary 'ROLLBACK_POLICY_SET_FS' ([string]$r1)
            Add-Summary 'ROLLBACK_POLICY_SET_HM' ([string]$r2)
        }
        $fsRestored = -1
        $hmRestored = -1
        try {
            $rollbackBackup = Join-Path $evidenceDir 'auditpol-rollback.csv'
            $rbCode = Save-AuditBackup $rollbackBackup
            Add-Summary 'AUDITPOL_ROLLBACK_SNAPSHOT_EXIT' ([string]$rbCode)
            if ($rbCode -eq 0) {
                $fsRestored = Get-AuditSettingFromBackup $rollbackBackup $fsGuid
                $hmRestored = Get-AuditSettingFromBackup $rollbackBackup $hmGuid
            }
        } catch { }
        $policyFinalOk = (($fsRestored -eq $fsBaseline) -and ($hmRestored -eq $hmBaseline))
        Add-Summary 'ROLLBACK_FS_SETTING' ([string]$fsRestored)
        Add-Summary 'ROLLBACK_HM_SETTING' ([string]$hmRestored)
        Add-Summary 'ROLLBACK_POLICY_RESTORED' ([string]$policyFinalOk)
    }
    # remove SACL audit rule(s) from the isolated probe dir (fresh dir baseline = 0 rules)
    if ($saclAdded) {
        try {
            $aclNow = Get-Acl -LiteralPath $probeDir -Audit
            $aclNow.RemoveAuditRuleSpecific($rule)
            Set-Acl -LiteralPath $probeDir -AclObject $aclNow
            $aclFinal = Get-Acl -LiteralPath $probeDir -Audit
            $remaining = @($aclFinal.Audit)
            if ($remaining.Count -gt 0) {
                foreach ($rr in $remaining) { $aclNow.RemoveAuditRuleSpecific($rr) }
                Set-Acl -LiteralPath $probeDir -AclObject $aclNow
                $aclFinal = Get-Acl -LiteralPath $probeDir -Audit
                $remaining = @($aclFinal.Audit)
            }
            $ruleCountFinal = [string]$remaining.Count
            Add-Summary 'ROLLBACK_SACL_RULES_FINAL' $ruleCountFinal
            $saclOk = ($ruleCountFinal -eq '0')
        } catch {
            $saclOk = $false
            Add-Summary 'ROLLBACK_SACL_ERROR' 'exception'
        }
    } else {
        $saclOk = $true
    }
    # cleanup probe dir
    try {
        if (Test-Path -LiteralPath $probeDir) {
            Get-ChildItem -LiteralPath $probeDir -Force -ErrorAction SilentlyContinue | ForEach-Object {
                & icacls.exe $_.FullName /reset /Q 2>&1 | Out-Null
            }
            Remove-Item -LiteralPath $probeDir -Recurse -Force -ErrorAction SilentlyContinue
        }
        Add-Summary 'PROBE_DIR_CLEANED' ([string](-not (Test-Path -LiteralPath $probeDir)))
    } catch {
        Add-Summary 'PROBE_DIR_CLEANED' 'false'
    }
    # isolated config returned to enabled=false
    try {
        $cfgOff = "server:`n  port: 3000`nsandbox:`n  enabled: false`n  g3c_audit:`n    enabled: false`n"
        Set-Content -LiteralPath $ConfigPath -Value $cfgOff -Encoding Ascii
        Add-Summary 'ISOLATED_CONFIG_RESTORED_FALSE' 'true'
    } catch {
        Add-Summary 'ISOLATED_CONFIG_RESTORED_FALSE' 'false'
    }

    $diagOk = ($diagnoseExit -eq 0) -and ($diagStatus -eq 'covered') -and ($diagRecorded -eq 'true')
    Add-Summary 'DIAGNOSE_RESULT_OK' ([string]$diagOk)
    $allOk = $diagOk -and ($saclOk -eq $true) -and ($policyFinalOk -eq $true)
    if ($allOk) { Add-Summary 'RESULT' 'DONE' } else { Add-Summary 'RESULT' 'FAILED' }
    Save-Summary
}

foreach ($line in $script:summary) {
    if ($line -eq 'RESULT=FAILED') { exit 5 }
}
exit 0
