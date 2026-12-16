#requires -Version 5.1
<#
G3-C opt-in audit dry-run checker (Advanced Audit + SACL + 4656 Failure).

Safety:
- Default mode is READ-ONLY checks only: privilege, auditpol /get,
  SACL readability (Get-Acl -Audit), Security log readability/capacity,
  optional config file status, and how coverage would be recorded.
- This script NEVER changes audit policy, SACL, registry, services,
  accounts, firewall, running pieqi, or the real ~/.pieqi directory.
- Change commands are printed only with -PrintCommands; they are not
  executed. There is no apply/commit switch in this script.
- Does not require elevation; denied queries are reported and the
  dry-run continues.
- Pure ASCII, compatible with Windows PowerShell 5.1.

Exit codes:
  0  dry-run completed (or -PrintCommands printed commands)
  1  unexpected script error
#>
[CmdletBinding()]
param(
    [string]$ConfigPath = '',
    [string]$TargetPath = '',
    [switch]$PrintCommands
)

$ErrorActionPreference = 'Stop'

function Write-Kv {
    param([string]$Key, [string]$Value)
    Write-Output ($Key + '=' + $Value)
}

function Get-OneLine {
    param([string]$Text)
    if ($null -eq $Text) { return '' }
    $s = ($Text -replace '\s+', ' ').Trim()
    if ($s.Length -gt 240) { $s = $s.Substring(0, 240) + '...' }
    return $s
}

function Test-IsElevated {
    try {
        $id = [Security.Principal.WindowsIdentity]::GetCurrent()
        $principal = New-Object Security.Principal.WindowsPrincipal($id)
        return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    } catch {
        return $false
    }
}

function Invoke-ReadOnly {
    param([string]$FilePath, [string[]]$Arguments)
    $oldEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $out = & $FilePath @Arguments 2>&1
        $code = $LASTEXITCODE
        $parts = @()
        foreach ($item in $out) {
            if ($item -is [System.Management.Automation.ErrorRecord]) {
                $parts += [string]$item.Exception.Message
            } else {
                $parts += [string]$item
            }
        }
        return @{ ExitCode = $code; Output = (($parts -join ' ').Trim()) }
    } catch {
        return @{ ExitCode = -1; Output = (Get-OneLine $_.Exception.Message) }
    } finally {
        $ErrorActionPreference = $oldEap
    }
}
if ($PrintCommands) {
    Write-Output 'G3C_OPTIN_COMMANDS_ONLY=1'
    Write-Output 'NOTE=NOT EXECUTED; each change requires explicit user authorization and elevated serial real-machine execution'
    Write-Output 'BASELINE_CAPTURE=auditpol /get /category:"Object Access"'
    Write-Output 'ENABLE_FILE_SYSTEM_FAILURE=auditpol /set /subcategory:"File System" /success:disable /failure:enable'
    Write-Output 'ENABLE_HANDLE_MANIPULATION_FAILURE=auditpol /set /subcategory:"Handle Manipulation" /success:disable /failure:enable'
    Write-Output 'ENABLE_SACL_PROBE_TARGET=Get-Acl -LiteralPath <TARGET> -Audit; add FileSystemAuditRule(Everyone, FullControl, Failure, None); Set-Acl -LiteralPath <TARGET> -AclObject <ACL>'
    Write-Output 'VERIFY_POLICY=auditpol /get /subcategory:"File System"; auditpol /get /subcategory:"Handle Manipulation"'
    Write-Output 'VERIFY_EVENTS=Get-WinEvent -FilterHashtable @{LogName=Security; Id=4656; StartTime=(Get-Date).AddMinutes(-10)} -MaxEvents 20'
    Write-Output 'ROLLBACK_POLICY=restore exact baseline captured before enable; conservative off: auditpol /set /subcategory:"File System" /success:disable /failure:disable; auditpol /set /subcategory:"Handle Manipulation" /success:disable /failure:disable'
    Write-Output 'ROLLBACK_SACL=Get-Acl -LiteralPath <TARGET> -Audit; remove the added FileSystemAuditRule; Set-Acl -LiteralPath <TARGET> -AclObject <ACL>'
    Write-Output 'SCOPE_LIMIT=G3-C coverage is opt-in diagnostic only; non-blocking; never an authoritative OS denial event; not a substitute for G3-A/G3-B1'
    exit 0
}

try {
    Write-Kv 'G3C_OPTIN_DRY_RUN' '1'
    Write-Kv 'MODE' 'read-only-check'
    Write-Kv 'CHANGES_APPLIED' 'none'
    Write-Kv 'NOTE' 'read-only checks only; no audit policy, SACL, registry, service, account or firewall change is performed'

    $elevated = Test-IsElevated
    Write-Kv 'ELEVATED' ([string]$elevated)
    if (-not $elevated) {
        Write-Kv 'PRIVILEGE_NOTE' 'non-elevated session: audit policy/SACL/event log queries may be denied and are reported below'
    }

    $subcategories = @(
        @{ Name = 'File System'; Guid = '{0CCE921D-69AE-11D9-BED3-505054503030}' },
        @{ Name = 'Handle Manipulation'; Guid = '{0CCE9223-69AE-11D9-BED3-505054503030}' }
    )
    foreach ($item in $subcategories) {
        $sub = [string]$item.Name
        $label = ($sub -replace ' ', '_')
        $arg = '/subcategory:' + [string]$item.Guid
        $res = Invoke-ReadOnly -FilePath 'auditpol.exe' -Arguments @('/get', $arg)
        Write-Kv ('AUDITPOL_EXIT_' + $label) ([string]$res.ExitCode)
        if ($res.ExitCode -ne 0) {
            Write-Kv ('AUDITPOL_UNAVAILABLE_' + $label) (Get-OneLine $res.Output)
            continue
        }
        $lines = $res.Output -split "`r?`n"
        foreach ($line in $lines) {
            $trim = $line.Trim()
            if ($trim.Length -eq 0) { continue }
            Write-Output ('AUDITPOL_LINE[' + $sub + ']=' + (Get-OneLine $trim))
        }
    }
    if ([string]::IsNullOrWhiteSpace($TargetPath)) {
        Write-Kv 'SACL_CHECK' 'SKIPPED (no -TargetPath provided; script never touches ~/.pieqi)'
    } elseif (-not (Test-Path -LiteralPath $TargetPath)) {
        Write-Kv 'SACL_CHECK' ('SKIPPED (target not found: ' + $TargetPath + ')')
    } else {
        try {
            $acl = Get-Acl -LiteralPath $TargetPath -Audit -ErrorAction Stop
            $rules = @($acl.Audit | ForEach-Object {
                ([string]$_.AuditFlags) + '|' + ([string]$_.IdentityReference) + '|' + ([string]$_.FileSystemRights)
            })
            Write-Kv 'SACL_READABLE' 'True'
            Write-Kv 'SACL_AUDIT_RULE_COUNT' ([string]$rules.Count)
            foreach ($r in $rules) {
                Write-Output ('SACL_AUDIT_RULE=' + (Get-OneLine $r))
            }
        } catch {
            Write-Kv 'SACL_READABLE' 'False'
            Write-Kv 'SACL_ERROR' (Get-OneLine $_.Exception.Message)
        }
    }

    try {
        $ev = Get-WinEvent -LogName Security -MaxEvents 1 -ErrorAction Stop
        Write-Kv 'SECURITY_LOG_READABLE' 'True'
        if ($null -ne $ev) {
            Write-Kv 'SECURITY_LOG_LAST_EVENT_TIME' ([string]$ev.TimeCreated)
        }
    } catch {
        Write-Kv 'SECURITY_LOG_READABLE' 'False'
        Write-Kv 'SECURITY_LOG_ERROR' (Get-OneLine $_.Exception.Message)
    }
    try {
        $log = Get-WinEvent -ListLog Security -ErrorAction Stop
        Write-Kv 'SECURITY_LOG_MAX_SIZE_BYTES' ([string]$log.MaximumSizeInBytes)
        Write-Kv 'SECURITY_LOG_RECORD_COUNT' ([string]$log.RecordCount)
        Write-Kv 'SECURITY_LOG_MODE' ([string]$log.LogMode)
    } catch {
        Write-Kv 'SECURITY_LOG_CAPACITY_ERROR' (Get-OneLine $_.Exception.Message)
    }

    if ([string]::IsNullOrWhiteSpace($ConfigPath)) {
        Write-Kv 'G3C_CONFIG' 'NOT_CHECKED (no -ConfigPath provided; real ~/.pieqi is not accessed)'
    } elseif (-not (Test-Path -LiteralPath $ConfigPath)) {
        Write-Kv 'G3C_CONFIG' ('NOT_FOUND (' + $ConfigPath + ')')
    } else {
        $sandboxEnabled = 'unknown'
        $g3cEnabled = 'unknown'
        $inSandbox = $false
        $inG3c = $false
        foreach ($rawLine in (Get-Content -LiteralPath $ConfigPath)) {
            $line = [string]$rawLine
            if ($line -match '^\s*#') { continue }
            if ($line -match '^sandbox:\s*(#.*)?$') { $inSandbox = $true; $inG3c = $false; continue }
            if ($inSandbox -and $line -match '^\S') { $inSandbox = $false; $inG3c = $false; continue }
            if (-not $inSandbox) { continue }
            if ($line -match '^  enabled:\s*([^#]+)') { $sandboxEnabled = $Matches[1].Trim(); continue }
            if ($line -match '^  g3c_audit:\s*(#.*)?$') { $inG3c = $true; continue }
            if ($inG3c -and $line -match '^  \S') { $inG3c = $false }
            if ($inG3c -and $line -match '^    enabled:\s*([^#]+)') { $g3cEnabled = $Matches[1].Trim(); $inG3c = $false }
        }
        Write-Kv 'G3C_CONFIG_PATH' $ConfigPath
        Write-Kv 'G3C_CONFIG_SANDBOX_ENABLED' $sandboxEnabled
        Write-Kv 'G3C_CONFIG_G3C_AUDIT_ENABLED' $g3cEnabled
    }
    if (-not [string]::IsNullOrWhiteSpace($env:PIEQI_SANDBOX_G3C_AUDIT_ENABLED)) {
        Write-Kv 'G3C_ENV_OVERRIDE_PRESENT' 'true'
    }

    Write-Kv 'COVERAGE_EVENT_TYPE' 'g3c_coverage'
    Write-Kv 'COVERAGE_DENIAL_SOURCE' 'policy (diagnostic; never authoritative OS source)'
    Write-Kv 'COVERAGE_PAYLOAD' 'g3c_coverage_version, g3c_status(covered|not_covered|skipped|error), g3c_probe, g3c_skip_reason, g3c_audit_policy, g3c_audit_subcategory, g3c_event_id=4656, g3c_result=failure, g3c_sample_count, g3c_covered_count, g3c_policy_enabled, g3c_sacl_configured, g3c_note'
    Write-Kv 'COVERAGE_PRIVACY' 'no sensitive path plaintext; no raw 4656 event content; path-like codes are hashed; default enabled=false writes no extra audit'
    Write-Kv 'COVERAGE_FAILURE_MODE' 'non-blocking; failures counted in recorder health and warn logs'
    Write-Kv 'LAYERING' 'G3-C coverage never emits windows_wfp_audit/windows_audit/network_proxy and does not replace G3-A/G3-B1'
    exit 0
} catch {
    Write-Kv 'G3C_OPTIN_DRY_RUN_ERROR' (Get-OneLine $_.Exception.Message)
    exit 1
}