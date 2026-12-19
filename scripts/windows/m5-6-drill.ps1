#requires -Version 5.1
<#
M5-6 install/upgrade/rollback/repair/crash-reconcile drill DRY-RUN planner.

Safety:
- Default mode is READ-ONLY preflight and plan output only.
- This script NEVER installs/uninstalls/upgrades/repairs sandboxd, NEVER starts
  or stops any service/background process, NEVER writes the registry, scheduled
  tasks, startup items, accounts, firewall, audit policy, or the real ~/.pieqi
  directory, and NEVER executes srt-win or MCP commands.
- Change commands are printed only with -PrintCommands; they are NOT executed.
  There is no apply/commit switch in this script.
- Real elevated install/upgrade/rollback/repair/uninstall requires M5-0A signed
  payload, M5-3 elevated installer, explicit user authorization, and a human
  present at UAC. This script is dry-run/fake-harness only.
- Does not require elevation; denied read-only queries are reported and the
  dry-run continues.
- Pure ASCII, compatible with Windows PowerShell 5.1.

Exit codes:
  0  dry-run completed (or -PrintCommands printed commands)
  1  unexpected script error
#>
[CmdletBinding()]
param(
    [string]$InstallerPath = '',
    [string]$SandboxdPath = '',
    [string]$StateRoot = '',
    [string]$ConfigPath = '',
    [string]$ExpectedPublisher = '',
    [string]$ExpectedSha256 = '',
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

function Get-CurrentUserName {
    try {
        return [Security.Principal.WindowsIdentity]::GetCurrent().Name
    } catch {
        return 'unknown'
    }
}

function Test-ReadOnlyFileMetadata {
    param(
        [string]$Label,
        [string]$Path,
        [string]$ExpectedPublisherValue,
        [string]$ExpectedSha256Value
    )
    if ([string]::IsNullOrWhiteSpace($Path)) {
        Write-Kv ($Label + '_CHECK') 'NOT_CHECKED (no path provided; script does not guess install paths)'
        return
    }
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        Write-Kv ($Label + '_CHECK') ('NOT_FOUND (' + $Path + ')')
        return
    }
    Write-Kv ($Label + '_PATH') $Path
    try {
        $sig = Get-AuthenticodeSignature -LiteralPath $Path -ErrorAction Stop
        Write-Kv ($Label + '_SIGNATURE_STATUS') ([string]$sig.Status)
        if ($null -ne $sig.SignerCertificate) {
            Write-Kv ($Label + '_SIGNER_SUBJECT') (Get-OneLine ([string]$sig.SignerCertificate.Subject))
            Write-Kv ($Label + '_SIGNER_THUMBPRINT') ([string]$sig.SignerCertificate.Thumbprint)
            if (-not [string]::IsNullOrWhiteSpace($ExpectedPublisherValue)) {
                $match = ([string]$sig.SignerCertificate.Subject).IndexOf($ExpectedPublisherValue, [System.StringComparison]::OrdinalIgnoreCase) -ge 0
                Write-Kv ($Label + '_PUBLISHER_MATCH') ([string]$match)
            }
        } else {
            Write-Kv ($Label + '_SIGNER_SUBJECT') 'none'
        }
    } catch {
        Write-Kv ($Label + '_SIGNATURE_ERROR') (Get-OneLine $_.Exception.Message)
    }
    try {
        $hash = (Get-FileHash -LiteralPath $Path -Algorithm SHA256 -ErrorAction Stop).Hash
        Write-Kv ($Label + '_SHA256') $hash
        if (-not [string]::IsNullOrWhiteSpace($ExpectedSha256Value)) {
            $normExpected = ($ExpectedSha256Value -replace '^sha256:', '').ToUpperInvariant()
            Write-Kv ($Label + '_SHA256_MATCH') ([string]($hash.ToUpperInvariant() -eq $normExpected))
        }
    } catch {
        Write-Kv ($Label + '_SHA256_ERROR') (Get-OneLine $_.Exception.Message)
    }
    try {
        $fi = Get-Item -LiteralPath $Path -ErrorAction Stop
        Write-Kv ($Label + '_SIZE_BYTES') ([string]$fi.Length)
        if (-not [string]::IsNullOrWhiteSpace($fi.VersionInfo.FileVersion)) {
            Write-Kv ($Label + '_FILE_VERSION') ([string]$fi.VersionInfo.FileVersion)
        }
    } catch {
        Write-Kv ($Label + '_METADATA_ERROR') (Get-OneLine $_.Exception.Message)
    }
}

function Show-ConfigSummary {
    param([string]$Path)
    if ([string]::IsNullOrWhiteSpace($Path)) {
        Write-Kv 'CONFIG_CHECK' 'NOT_CHECKED (no -ConfigPath provided; real ~/.pieqi is not accessed)'
        return
    }
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        Write-Kv 'CONFIG_CHECK' ('NOT_FOUND (' + $Path + ')')
        return
    }
    $sandboxEnabled = 'unknown'
    $g3cEnabled = 'unknown'
    $inSandbox = $false
    $inG3c = $false
    foreach ($rawLine in (Get-Content -LiteralPath $Path)) {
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
    Write-Kv 'CONFIG_PATH' $Path
    Write-Kv 'CONFIG_SANDBOX_ENABLED' $sandboxEnabled
    Write-Kv 'CONFIG_G3C_AUDIT_ENABLED' $g3cEnabled
}
if ($PrintCommands) {
    Write-Output 'M56_DRILL_COMMANDS_ONLY=1'
    Write-Output 'NOTE=NOT EXECUTED; each change requires explicit user authorization, M5-0A signed payload, M5-3 elevated installer and a human at UAC'
    Write-Output 'CMD_PRECHECK_SIGNATURE=Get-AuthenticodeSignature -LiteralPath <INSTALLER>; Get-FileHash -LiteralPath <INSTALLER> -Algorithm SHA256'
    Write-Output 'CMD_INSTALL_ELEVATED=<SANDBOXD-SETUP-SIGNED>.exe --install --publisher <PUBLISHER> --sha256 <HASH> (user confirms UAC)'
    Write-Output 'CMD_GRANT_CONSENT=<INSTALL_DIR>\sandboxd-lifecycle.exe consent grant --version 1 --user <CURRENT_USER> (interactive explicit consent)'
    Write-Output 'CMD_ENABLE_AUTOSTART=<INSTALL_DIR>\sandboxd-lifecycle.exe autostart enable --mechanism scheduled_task --user <CURRENT_USER> --exe <INSTALL_DIR>\sandboxd.exe --delayed'
    Write-Output 'CMD_DOCTOR_LIVE=<INSTALL_DIR>\sandboxd.exe doctor --live --json (all required positive/negative probes must pass; audit record written)'
    Write-Output 'CMD_ENABLE_CONFIG=set sandbox.enabled=true in host config only after doctor healthy (default stays false)'
    Write-Output 'CMD_UPGRADE=<INSTALL_DIR>\sandboxd-lifecycle.exe upgrade --target <NEW_VERSION> --contract 1 --drain-timeout 30s --apply (explicit only; timeout aborts)'
    Write-Output 'CMD_ROLLBACK=<INSTALL_DIR>\sandboxd-lifecycle.exe rollback --drain-timeout 30s (restores recorded previous version)'
    Write-Output 'CMD_REPAIR=<INSTALL_DIR>\sandboxd-lifecycle.exe repair (idempotent manifest/autostart repair)'
    Write-Output 'CMD_UNINSTALL=<INSTALL_DIR>\sandboxd-lifecycle.exe uninstall --drain-timeout 30s (timeout aborts; success cleans state/payload/autostart)'
    Write-Output 'CMD_RECONCILE=<INSTALL_DIR>\sandboxd.exe reconcile --active <ACTIVE_TASK:ATTEMPT,...> (reclaim orphan attempt:* ACL/SID/leases only)'
    Write-Output 'CMD_ROLLBACK_SAFETY=keep previous payload; abort on drain timeout/health fail/version mismatch; explicit rollback then doctor live + reaper'
    Write-Output 'SCOPE_LIMIT=Dry-run/commands only. This script never applies changes, never writes registry/scheduled tasks/services, never starts/stops processes, never runs srt-win/MCP.'
    exit 0
}

try {
    Write-Kv 'M56_DRILL_DRY_RUN' '1'
    Write-Kv 'MODE' 'read-only-preflight-and-plan'
    Write-Kv 'CHANGES_APPLIED' 'none'
    Write-Kv 'NOTE' 'dry-run only; no install/upgrade/rollback/repair/uninstall, no service/process/registry/scheduled-task/config mutation, no srt-win/MCP execution'

    $elevated = Test-IsElevated
    $user = Get-CurrentUserName
    Write-Kv 'ELEVATED' ([string]$elevated)
    Write-Kv 'CURRENT_USER' $user
    $systemUser = ($user -match '(?i)(^SYSTEM$|\\SYSTEM$|LocalSystem|LocalService|NetworkService|NT AUTHORITY\\|NT SERVICE\\)')
    Write-Kv 'CURRENT_USER_SYSTEM_ACCOUNT' ([string]$systemUser)
    if (-not $elevated) {
        Write-Kv 'PRIVILEGE_NOTE' 'non-elevated session: dry-run needs no elevation; real install/autostart mutation requires one-time UAC confirmed by user'
    }
    Write-Kv 'SANDBOX_ENABLED_DEFAULT' 'false'
    Write-Kv 'CONTRACT_VERSION_EXPECTED' '1'
    Write-Kv 'SANDBOXD_VERSION_PLACEHOLDER' '0.1.0-dev'
    Write-Kv 'NO_LOCALSYSTEM_DESIGN' 'per-user background process only; no LocalSystem service/daemon'

    Write-Kv 'SIGNING_REQUIREMENT' 'M5-0A Authenticode signed installer + publisher pin + SHA256 pin; unsigned/mismatched payload must be rejected fail-closed'
    if ([string]::IsNullOrWhiteSpace($ExpectedPublisher)) { Write-Kv 'EXPECTED_PUBLISHER' 'NOT_PROVIDED' } else { Write-Kv 'EXPECTED_PUBLISHER' $ExpectedPublisher }
    if ([string]::IsNullOrWhiteSpace($ExpectedSha256)) { Write-Kv 'EXPECTED_SHA256' 'NOT_PROVIDED' } else { Write-Kv 'EXPECTED_SHA256' $ExpectedSha256 }
    Test-ReadOnlyFileMetadata -Label 'INSTALLER' -Path $InstallerPath -ExpectedPublisherValue $ExpectedPublisher -ExpectedSha256Value $ExpectedSha256
    Test-ReadOnlyFileMetadata -Label 'SANDBOXD' -Path $SandboxdPath -ExpectedPublisherValue $ExpectedPublisher -ExpectedSha256Value $ExpectedSha256

    $srtWin = 'C:\ProgramData\pqsrt\srt-win.exe'
    Write-Kv 'SRT_WIN_PRESENT' ([string](Test-Path -LiteralPath $srtWin -PathType Leaf))
    Write-Kv 'SRT_WIN_EXECUTED' 'false (this script never runs srt-win)'

    if ([string]::IsNullOrWhiteSpace($StateRoot)) {
        Write-Kv 'INSTALL_STATE_CHECK' 'NOT_CHECKED (no -StateRoot provided; real ~/.pieqi is not accessed)'
    } else {
        $statePath = Join-Path $StateRoot 'lifecycle-state.json'
        Write-Kv 'STATE_ROOT' $StateRoot
        Write-Kv 'STATE_PATH' $statePath
        Write-Kv 'STATE_LOCK_PRESENT' ([string](Test-Path -LiteralPath (Join-Path $StateRoot 'lifecycle.lock')))
        if (-not (Test-Path -LiteralPath $statePath -PathType Leaf)) {
            Write-Kv 'INSTALL_STATE' 'NOT_FOUND (default not_installed)'
        } else {
            try {
                $st = Get-Content -LiteralPath $statePath -Raw | ConvertFrom-Json
                Write-Kv 'INSTALL_STATE' ([string]$st.state)
                Write-Kv 'INSTALLED_VERSION' ([string]$st.installed_version)
                Write-Kv 'CONTRACT_VERSION' ([string]$st.contract_version)
                Write-Kv 'PREVIOUS_VERSION' ([string]$st.previous_version)
                Write-Kv 'TRACKED_PID' ([string]$st.pid)
                Write-Kv 'CONSENT_PRESENT' ([string]($null -ne $st.consent))
                Write-Kv 'AUTOSTART_REGISTERED' ([string]$st.autostart_registered)
                Write-Kv 'AUTOSTART_MECHANISM' ([string]$st.autostart_mechanism)
                Write-Kv 'LAST_ERROR' ([string]$st.last_error)
            } catch {
                Write-Kv 'INSTALL_STATE' 'CORRUPT_OR_UNREADABLE (would quarantine and fail-closed to not_installed)'
                Write-Kv 'INSTALL_STATE_ERROR' (Get-OneLine $_.Exception.Message)
            }
        }
    }
    Show-ConfigSummary -Path $ConfigPath

    Write-Kv 'HEALTH_CHECK' 'PLANNED_LIVE_DOCTOR (not executed by dry-run)'
    Write-Kv 'HEALTH_REQUIRED_PROBES' 'backend.available,acl.work_read_allowed,acl.secret_read_denied,acl.outside_write_denied,fshelper.reachable,controlplane.reachable,credential.host_secret_read_denied,isolation.management_api_denied,network.outbound_denied,env.no_host_credentials'
    Write-Kv 'HEALTH_FAIL_CLOSED' 'any required probe non-pass/missing or cancel => unhealthy => start/task refused; cache cleared; startup force=true live revalidation'
    Write-Kv 'HEALTH_AUDIT' 'doctor_check audit record with doctor/contract/backend/policy versions and timestamps; ACL/network denials stay tool_best_effort'
    Write-Kv 'VERSION_POLICY' 'install contract=1; upgrade same major and target>=current; downgrade rejected (explicit rollback only); rollback requires recorded previous version'
    Write-Kv 'TASK_META_VERSION' 'contract_version=1 backend=srt-win policy_version=v5 parser_version=1 payload_hash=sha256'

    Write-Kv 'PLAN_STEP[0]' 'preflight: elevation, M5-0A Authenticode publisher+SHA256 match, existing state/health/version, explicit user authorization'
    Write-Kv 'PLAN_STEP[1]' 'install: run signed elevated installer -> payload installed + consent_required (no autostart/start/consent yet)'
    Write-Kv 'PLAN_STEP[2]' 'consent: user grants explicit consent -> installed; decline/revoke keeps fail-closed consent_required and clears autostart/consent'
    Write-Kv 'PLAN_STEP[3]' 'autostart: register per-user ONLOGON scheduled task (no LocalSystem, no stored password); only after consent'
    Write-Kv 'PLAN_STEP[4]' 'health: live doctor positive+negative probes; all required pass; audit record; fail => no enable/start'
    Write-Kv 'PLAN_STEP[5]' 'enable/start: sandbox.enabled=true only after healthy (default stays false); background start gated by consent+health'
    Write-Kv 'PLAN_STEP[6]' 'upgrade: explicit --apply only (no silent auto upgrade); version/contract gate; drain active sandbox tasks; timeout abort keeps old version/process'
    Write-Kv 'PLAN_STEP[7]' 'rollback: explicit rollback to recorded previous version; drain timeout abort; doctor revalidate; ACL/SID reaper reconcile'
    Write-Kv 'PLAN_STEP[8]' 'repair: idempotent payload manifest + autostart repair; preserves consent/version; refused while running/draining/not_installed'
    Write-Kv 'PLAN_STEP[9]' 'uninstall: drain timeout abort keeps running/payload/autostart; success unregisters autostart, removes payload/state, reaper reclaims orphan attempt ACL/SID/leases'
    Write-Kv 'PLAN_STEP[10]' 'crash reconcile: stale PID running/draining -> stopped (consent kept); corrupt state -> quarantine + not_installed no consent; stale lock reclaimed; Reconcile keeps active attempts and reclaims orphan attempt:*'

    Write-Kv 'ROLLBACK_PLAN' 'abort on drain timeout/health fail/version mismatch/signature mismatch; keep previous payload and running old process; explicit rollback + doctor revalidate + ACL/SID reaper; never silent fallback'
    Write-Kv 'PRECONDITION_M5_0A' 'signed native installer with Authenticode publisher + SHA256 pin required (blocking)'
    Write-Kv 'PRECONDITION_M5_3' 'elevated installer with UAC user confirmation required (blocking real drill)'
    Write-Kv 'PRECONDITION_USER' 'explicit user authorization and user present for UAC; no unattended elevation'
    Write-Kv 'PRECONDITION_FAKE_HARNESS' 'cd sandboxd && go test ./drill -count=1 covers fake full-flow/crash/reconcile without system mutation'
    Write-Kv 'REAL_ELEVATED_DRILL_STATUS' 'NOT_EXECUTED (dry-run/fake only in this ticket)'
    exit 0
} catch {
    Write-Kv 'M56_DRILL_DRY_RUN_ERROR' (Get-OneLine $_.Exception.Message)
    exit 1
}