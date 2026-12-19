#requires -Version 5.1
<#
M5-3 one-time elevated installer DRY-RUN preflight/plan script.

Safety:
- Default mode is READ-ONLY preflight and plan output only.
- This script NEVER installs/uninstalls/upgrades/rolls back/repairs sandboxd,
  NEVER triggers UAC or elevates, NEVER starts/stops any service/background
  process, NEVER writes the registry, scheduled tasks, startup items, accounts,
  firewall, ACLs, SIDs, audit policy, or the real ~/.pieqi directory, and NEVER
  executes srt-win/MCP or machine-level commands.
- Change commands are printed only with -PrintCommands; they are NOT executed.
  There is no apply/install/commit switch in this script.
- Default policy is personal self-use: unsigned bundles are allowed after the
  installer verifies the SHA-256 manifest and the user explicitly confirms the
  install; no Authenticode certificate is required. Authenticode verification
  stays available as an optional check (bad/mismatched signed bundle is
  rejected fail-closed; strict RequireSignature=true mode is reserved for
  future public distribution).
- Real elevated install/upgrade/rollback/repair/uninstall still requires M5-3
  elevated installer, explicit user authorization, an explicit unsigned
  acknowledgement when the bundle is unsigned, and a human present at UAC.
- Does not require elevation; denied read-only queries are reported and the
  dry-run continues.
- Pure ASCII, compatible with Windows PowerShell 5.1.

Exit codes:
  0  dry-run completed (or -PrintCommands printed commands)
  1  unexpected script error
#>
[CmdletBinding()]
param(
    [string]$BundleDir = '',
    [string]$ManifestPath = '',
    [string]$InstallerPath = '',
    [string]$SandboxdPath = '',
    [string]$InstallRoot = '',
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
    $s = ($Text -replace '[ \t\r\n]+', ' ').Trim()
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
        Write-Kv ($Label + '_CHECK') 'NOT_CHECKED (no path provided; script does not guess paths)'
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
}
function Get-NumericVersion {
    param([string]$Text)
    if ([string]::IsNullOrWhiteSpace($Text)) { return $null }
    if ($Text -match '^([0-9]+\.[0-9]+\.[0-9]+)') {
        try { return [version]$Matches[1] } catch { return $null }
    }
    return $null
}

function Show-BundlePreflight {
    param(
        [string]$Dir,
        [string]$ManifestFile,
        [string]$ExpectedPublisherValue
    )
    if ([string]::IsNullOrWhiteSpace($Dir) -and [string]::IsNullOrWhiteSpace($ManifestFile)) {
        Write-Kv 'BUNDLE_CHECK' 'NOT_CHECKED (no -BundleDir/-ManifestPath provided; script does not guess paths)'
        return
    }
    if ([string]::IsNullOrWhiteSpace($ManifestFile)) {
        if ([string]::IsNullOrWhiteSpace($Dir)) {
            Write-Kv 'BUNDLE_CHECK' 'NOT_CHECKED (manifest path unknown)'
            return
        }
        $ManifestFile = Join-Path $Dir 'manifest.json'
    }
    if ([string]::IsNullOrWhiteSpace($Dir)) {
        $Dir = Split-Path -Parent $ManifestFile
    }
    Write-Kv 'BUNDLE_DIR' $Dir
    Write-Kv 'MANIFEST_PATH' $ManifestFile
    if (-not (Test-Path -LiteralPath $ManifestFile -PathType Leaf)) {
        Write-Kv 'BUNDLE_CHECK' ('MANIFEST_NOT_FOUND (' + $ManifestFile + ')')
        return
    }
    try {
        $m = Get-Content -LiteralPath $ManifestFile -Raw | ConvertFrom-Json
    } catch {
        Write-Kv 'BUNDLE_CHECK' 'MANIFEST_CORRUPT (real installer fails closed)'
        Write-Kv 'MANIFEST_ERROR' (Get-OneLine $_.Exception.Message)
        return
    }
    Write-Kv 'MANIFEST_SCHEMA_VERSION' ([string]$m.schema_version)
    Write-Kv 'MANIFEST_VERSION' ([string]$m.version)
    Write-Kv 'MANIFEST_CONTRACT_VERSION' ([string]$m.contract_version)
    Write-Kv 'MANIFEST_PUBLISHER' ([string]$m.publisher)
    Write-Kv 'MANIFEST_ENTRY_POINT' ([string]$m.entry_point)
    $files = @($m.files)
    Write-Kv 'MANIFEST_FILE_COUNT' ([string]$files.Count)
    if (-not [string]::IsNullOrWhiteSpace($ExpectedPublisherValue) -and -not [string]::IsNullOrWhiteSpace([string]$m.publisher)) {
        $pm = ([string]$m.publisher).Equals($ExpectedPublisherValue, [System.StringComparison]::OrdinalIgnoreCase)
        Write-Kv 'MANIFEST_PUBLISHER_PINNED_MATCH' ([string]$pm)
    }
    $mismatch = 0
    $checked = 0
    $entryFull = ''
    $entryRel = [string]$m.entry_point
    foreach ($f in $files) {
        $rel = [string]$f.path
        $checked = $checked + 1
        if ([string]::IsNullOrWhiteSpace($rel) -or $rel.Contains('..') -or $rel.StartsWith('/') -or $rel.Contains(':') -or $rel.Contains('\')) {
            $mismatch = $mismatch + 1
            continue
        }
        $full = Join-Path $Dir $rel
        if ($rel -eq $entryRel) { $entryFull = $full }
        if (-not (Test-Path -LiteralPath $full -PathType Leaf)) {
            $mismatch = $mismatch + 1
            continue
        }
        try {
            $hash = (Get-FileHash -LiteralPath $full -Algorithm SHA256 -ErrorAction Stop).Hash
            $want = ([string]$f.sha256 -replace '^sha256:', '').ToUpperInvariant()
            if ($hash.ToUpperInvariant() -ne $want) { $mismatch = $mismatch + 1 }
        } catch {
            $mismatch = $mismatch + 1
        }
    }
    Write-Kv 'BUNDLE_FILES_CHECKED' ([string]$checked)
    Write-Kv 'BUNDLE_HASH_MISMATCHES' ([string]$mismatch)
    Write-Kv 'BUNDLE_HASH_OK' ([string]($mismatch -eq 0 -and $checked -gt 0))
    if (-not [string]::IsNullOrWhiteSpace($entryFull)) {
        Test-ReadOnlyFileMetadata -Label 'BUNDLE_ENTRY' -Path $entryFull -ExpectedPublisherValue $ExpectedPublisherValue -ExpectedSha256Value ''
    } else {
        Write-Kv 'BUNDLE_ENTRY_CHECK' 'NOT_FOUND (entry point not matched in file list)'
    }
}

function Show-InstallState {
    param(
        [string]$InstallRootDir,
        [string]$StateRootDir,
        [string]$ManifestVersion,
        [string]$ManifestContract
    )
    if ([string]::IsNullOrWhiteSpace($InstallRootDir)) {
        Write-Kv 'INSTALLER_STATE_CHECK' 'NOT_CHECKED (no -InstallRoot provided; script does not guess install paths)'
    } else {
        $stPath = Join-Path $InstallRootDir 'installer-state.json'
        Write-Kv 'INSTALL_ROOT' $InstallRootDir
        Write-Kv 'INSTALLER_STATE_PATH' $stPath
        if (-not (Test-Path -LiteralPath $stPath -PathType Leaf)) {
            Write-Kv 'INSTALLER_STATE' 'NOT_FOUND (absent/not installed)'
            Write-Kv 'ROLLBACK_AVAILABLE' 'False'
        } else {
            try {
                $st = Get-Content -LiteralPath $stPath -Raw | ConvertFrom-Json
                $cur = [string]$st.current.version
                $prev = [string]$st.previous.version
                Write-Kv 'INSTALLER_STATE' ([string]$st.state)
                Write-Kv 'CURRENT_VERSION' $cur
                Write-Kv 'PREVIOUS_VERSION' $prev
                Write-Kv 'CURRENT_CONTRACT_VERSION' ([string]$st.current.contract_version)
                Write-Kv 'SANDBOX_SID_PRESENT' ([string](-not [string]::IsNullOrWhiteSpace([string]$st.sandbox_sid)))
                Write-Kv 'LAST_OPERATION' ([string]$st.last_operation)
                $prevPayload = $false
                if (-not [string]::IsNullOrWhiteSpace($prev)) {
                    $prevExe = Join-Path $InstallRootDir ('versions/' + $prev + '/sandboxd.exe')
                    $prevPayload = Test-Path -LiteralPath $prevExe -PathType Leaf
                }
                Write-Kv 'ROLLBACK_PREVIOUS_PAYLOAD_PRESENT' ([string]$prevPayload)
                Write-Kv 'ROLLBACK_AVAILABLE' ([string](-not [string]::IsNullOrWhiteSpace($prev) -and $prevPayload))
                if (-not [string]::IsNullOrWhiteSpace($ManifestVersion) -and -not [string]::IsNullOrWhiteSpace($cur)) {
                    Write-Kv 'TARGET_SAME_AS_CURRENT' ([string]($ManifestVersion -eq $cur))
                    $tv = Get-NumericVersion $ManifestVersion
                    $cv = Get-NumericVersion $cur
                    if ($null -ne $tv -and $null -ne $cv) {
                        Write-Kv 'CROSS_MAJOR_REJECT' ([string]($tv.Major -ne $cv.Major))
                        Write-Kv 'TARGET_LT_CURRENT' ([string]($tv -lt $cv))
                        Write-Kv 'TARGET_GT_CURRENT' ([string]($tv -gt $cv))
                    } else {
                        Write-Kv 'VERSION_COMPARE' 'UNPARSED (Go lifecycle policy enforces semver)'
                    }
                }
            } catch {
                Write-Kv 'INSTALLER_STATE' 'CORRUPT_OR_UNREADABLE (real installer fails closed)'
                Write-Kv 'INSTALLER_STATE_ERROR' (Get-OneLine $_.Exception.Message)
            }
        }
    }
    if ([string]::IsNullOrWhiteSpace($StateRootDir)) {
        Write-Kv 'LIFECYCLE_STATE_CHECK' 'NOT_CHECKED (no -StateRoot provided; real ~/.pieqi is not accessed)'
    } else {
        $lcPath = Join-Path $StateRootDir 'lifecycle-state.json'
        Write-Kv 'STATE_ROOT' $StateRootDir
        Write-Kv 'LIFECYCLE_STATE_PATH' $lcPath
        if (-not (Test-Path -LiteralPath $lcPath -PathType Leaf)) {
            Write-Kv 'LIFECYCLE_STATE' 'NOT_FOUND (default not_installed)'
        } else {
            try {
                $lc = Get-Content -LiteralPath $lcPath -Raw | ConvertFrom-Json
                Write-Kv 'LIFECYCLE_STATE' ([string]$lc.state)
                Write-Kv 'LIFECYCLE_INSTALLED_VERSION' ([string]$lc.installed_version)
                Write-Kv 'LIFECYCLE_PREVIOUS_VERSION' ([string]$lc.previous_version)
                Write-Kv 'LIFECYCLE_PID' ([string]$lc.pid)
                Write-Kv 'CONSENT_PRESENT' ([string]($null -ne $lc.consent))
                Write-Kv 'AUTOSTART_REGISTERED' ([string]$lc.autostart_registered)
                Write-Kv 'LAST_ERROR' ([string]$lc.last_error)
            } catch {
                Write-Kv 'LIFECYCLE_STATE' 'CORRUPT_OR_UNREADABLE (lifecycle quarantines and fails closed)'
                Write-Kv 'LIFECYCLE_STATE_ERROR' (Get-OneLine $_.Exception.Message)
            }
        }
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
        if ($line -match '^[ ]*#') { continue }
        if ($line -match '^sandbox:[ ]*(#.*)?$') { $inSandbox = $true; $inG3c = $false; continue }
        if ($inSandbox -and $line -match '^[^ ]') { $inSandbox = $false; $inG3c = $false; continue }
        if (-not $inSandbox) { continue }
        if ($line -match '^  enabled:[ ]*([^#]+)') { $sandboxEnabled = $Matches[1].Trim(); continue }
        if ($line -match '^  g3c_audit:[ ]*(#.*)?$') { $inG3c = $true; continue }
        if ($inG3c -and $line -match '^  [^ ]') { $inG3c = $false }
        if ($inG3c -and $line -match '^    enabled:[ ]*([^#]+)') { $g3cEnabled = $Matches[1].Trim(); $inG3c = $false }
    }
    Write-Kv 'CONFIG_PATH' $Path
    Write-Kv 'CONFIG_SANDBOX_ENABLED' $sandboxEnabled
    Write-Kv 'CONFIG_G3C_AUDIT_ENABLED' $g3cEnabled
}

if ($PrintCommands) {
    Write-Output 'M53_INSTALLER_COMMANDS_ONLY=1'
    Write-Output 'NOTE=NOT EXECUTED; each change requires explicit user authorization, M5-3 elevated installer, explicit confirmation for unsigned bundles, and a human at UAC'
    Write-Output 'CMD_VERIFY_SIGNATURE=Get-FileHash -LiteralPath <BUNDLE-OR-INSTALLER> -Algorithm SHA256; Get-AuthenticodeSignature is optional preflight info only (unsigned allowed under personal-use policy; bad signature still rejected)'
    Write-Output 'CMD_INSTALL=<INSTALLER>.exe --install --bundle <DIR> --confirm-unsigned (SHA256 manifest verified; unsigned allowed with explicit confirmation; UAC confirmed by user)'
    Write-Output 'CMD_UPGRADE=<INSTALLER>.exe --upgrade --bundle <DIR> --explicit --confirm-unsigned --drain-timeout 30s (user confirms UAC; timeout aborts)'
    Write-Output 'CMD_ROLLBACK=<INSTALLER>.exe --rollback --explicit --drain-timeout 30s (user confirms UAC; timeout aborts)'
    Write-Output 'CMD_REPAIR=<INSTALLER>.exe --repair --bundle <SAME-VERSION-BUNDLE-DIR> --confirm-unsigned (user confirms UAC)'
    Write-Output 'CMD_UNINSTALL=<INSTALLER>.exe --uninstall --drain-timeout 30s (user confirms UAC; timeout aborts)'
    Write-Output 'CMD_REAPER=<INSTALLER>.exe --reaper --active <TASK:ATTEMPT,...> (orphan attempt ACL/SID/secret holders only)'
    Write-Output 'CMD_DOCTOR_LIVE=<INSTALL_ROOT>\versions\<VERSION>\sandboxd.exe doctor --live --json (required positive/negative probes)'
    Write-Output 'CMD_ENABLE_CONFIG=set sandbox.enabled=true in host config only after doctor healthy (default stays false)'
    Write-Output 'SCOPE_LIMIT=Dry-run/commands only. This script never applies changes, never elevates, never writes registry/scheduled tasks/services/ACL/SID/accounts, never starts/stops processes, never runs srt-win/MCP.'
    exit 0
}

try {
    Write-Kv 'M53_INSTALLER_DRY_RUN' '1'
    Write-Kv 'MODE' 'read-only-preflight-and-plan'
    Write-Kv 'CHANGES_APPLIED' 'none'
    Write-Kv 'NOTE' 'dry-run only; no install/upgrade/rollback/repair/uninstall, no elevation/UAC, no service/process/registry/scheduled-task/ACL/SID/config mutation, no srt-win/MCP execution'

    $elevated = Test-IsElevated
    $user = Get-CurrentUserName
    Write-Kv 'ELEVATED' ([string]$elevated)
    Write-Kv 'CURRENT_USER' $user
    $systemUser = ($user -match '(?i)(^SYSTEM$|\\SYSTEM$|LocalSystem|LocalService|NetworkService|NT AUTHORITY\\|NT SERVICE\\)')
    Write-Kv 'CURRENT_USER_SYSTEM_ACCOUNT' ([string]$systemUser)
    Write-Kv 'UAC_REQUIRED_FOR_REAL_APPLY' 'True (one-time UAC confirmed by human in external launcher; this script never elevates)'
    if (-not $elevated) {
        Write-Kv 'ELEVATION_NOTE' 'non-elevated session: dry-run needs no elevation; real installer requires one-time UAC confirmed by user'
    } else {
        Write-Kv 'ELEVATION_NOTE' 'elevated session: dry-run still makes no changes; real apply still requires explicit user authorization'
    }
    Write-Kv 'SANDBOX_ENABLED_DEFAULT' 'false'
    Write-Kv 'CONTRACT_VERSION_EXPECTED' '1'
    Write-Kv 'SANDBOXD_VERSION_PLACEHOLDER' '0.1.0-dev'
    Write-Kv 'NO_LOCALSYSTEM_SERVICE' 'True (per-user background process only; no LocalSystem service/daemon)'
    Write-Kv 'NO_SILENT_AUTO_UPGRADE' 'True (explicit authorization required for upgrade/rollback)'
    Write-Kv 'SIGNING_POLICY' 'personal_use_unsigned_allowed_sha256_manifest_explicit_confirmation'
    Write-Kv 'SIGNATURE_REQUIRED_DEFAULT' 'False'
    Write-Kv 'UNSIGNED_ALLOWED_DEFAULT' 'True'
    Write-Kv 'UNSIGNED_EXPLICIT_CONFIRMATION_REQUIRED' 'True'
    Write-Kv 'AUTHENTICODE_OPTIONAL' 'True'
    Write-Kv 'STRICT_REQUIRE_SIGNATURE_MODE' 'available_when_explicitly_enabled_future_public_distribution'
    Write-Kv 'SIGNING_REQUIREMENT' 'Personal-use default: unsigned bundle allowed after SHA256 manifest verification + explicit user confirmation; no Authenticode certificate required; bad/mismatched signed bundle still rejected fail-closed'

    if ([string]::IsNullOrWhiteSpace($ExpectedPublisher)) { Write-Kv 'EXPECTED_PUBLISHER' 'NOT_PROVIDED' } else { Write-Kv 'EXPECTED_PUBLISHER' $ExpectedPublisher }
    if ([string]::IsNullOrWhiteSpace($ExpectedSha256)) { Write-Kv 'EXPECTED_SHA256' 'NOT_PROVIDED' } else { Write-Kv 'EXPECTED_SHA256' $ExpectedSha256 }
    Test-ReadOnlyFileMetadata -Label 'INSTALLER' -Path $InstallerPath -ExpectedPublisherValue $ExpectedPublisher -ExpectedSha256Value $ExpectedSha256
    Test-ReadOnlyFileMetadata -Label 'SANDBOXD' -Path $SandboxdPath -ExpectedPublisherValue $ExpectedPublisher -ExpectedSha256Value $ExpectedSha256

    Show-BundlePreflight -Dir $BundleDir -ManifestFile $ManifestPath -ExpectedPublisherValue $ExpectedPublisher

    $manifestVersion = ''
    if (-not [string]::IsNullOrWhiteSpace($BundleDir)) {
        $mf = Join-Path $BundleDir 'manifest.json'
        if (Test-Path -LiteralPath $mf -PathType Leaf) {
            try {
                $mm = Get-Content -LiteralPath $mf -Raw | ConvertFrom-Json
                $manifestVersion = [string]$mm.version
            } catch {
                $manifestVersion = ''
            }
        }
    }
    Show-InstallState -InstallRootDir $InstallRoot -StateRootDir $StateRoot -ManifestVersion $manifestVersion -ManifestContract ''
    Show-ConfigSummary -Path $ConfigPath

    Write-Kv 'HEALTH_CHECK' 'PLANNED_LIVE_DOCTOR (not executed by dry-run)'
    Write-Kv 'HEALTH_REQUIRED_PROBES' 'backend.available,acl.work_read_allowed,acl.secret_read_denied,acl.outside_write_denied,fshelper.reachable,controlplane.reachable,credential.host_secret_read_denied,isolation.management_api_denied,network.outbound_denied,env.no_host_credentials'
    Write-Kv 'HEALTH_FAIL_CLOSED' 'any required probe non-pass/missing/cancel => unhealthy => start/task refused; no silent fallback'
    Write-Kv 'VERSION_POLICY' 'install contract=1 and bundle version matches sandboxd; upgrade same major and target>=current; downgrade rejected (explicit rollback only); cross-major rejected; rollback requires recorded previous version and verified payload; explicit only'
    Write-Kv 'REAPER_POLICY' 'reclaim only non-active attempt:* ACL/SID/secret holders; active attempts and non-attempt principals (installer SID/host) untouched; idempotent'

    Write-Kv 'PLAN_STEP[0]' 'preflight: elevation status, bundle SHA256 manifest/hash, optional Authenticode info (bad signature still fail-closed), existing install/version/health/rollback availability, explicit user authorization'
    Write-Kv 'PLAN_STEP[1]' 'install: elevated installer verifies SHA256 manifest fail-closed (unsigned allowed under personal-use policy with explicit unsigned confirmation; no certificate required) -> per-user versions/<version> layout + ACL plan (user full, sandbox SID deny) -> lifecycle install -> consent_required; no autostart/start/consent; no LocalSystem service'
    Write-Kv 'PLAN_STEP[2]' 'upgrade: explicit authorization only (no silent auto upgrade); contract/same-major/no-downgrade gate; stage new payload; drain active tasks; timeout abort keeps old version/process; retain previous payload'
    Write-Kv 'PLAN_STEP[3]' 'rollback: explicit; verify previous payload hashes; drain timeout abort keeps current version; restore previous payload/state; reaper orphan attempt ACL/SID/secret holders'
    Write-Kv 'PLAN_STEP[4]' 'repair: idempotent; intact payload reapplies ACL plan; missing/corrupt payload requires verified same-version bundle; refused while running/draining/not_installed'
    Write-Kv 'PLAN_STEP[5]' 'uninstall: drain timeout abort keeps running process/payload/state/consent; success removes payload/state/SID, unregisters autostart, reaps orphans; repeated idempotent; reinstall idempotent'
    Write-Kv 'PLAN_STEP[6]' 'reaper: old/orphan attempt:* ACL/SID/secret holders reclaimed; active/non-attempt untouched; repeated idempotent'
    Write-Kv 'PLAN_STEP[7]' 'audit/log: installer audit records sanitized (token/secret/home redacted); no plaintext credentials'

    Write-Kv 'MANUAL_AUTHORIZATION_STEP[1]' 'verify SHA256 manifest/hash of installer/bundle out of band; Authenticode signature check is optional under personal-use policy'
    Write-Kv 'MANUAL_AUTHORIZATION_STEP[1A]' 'explicitly confirm unsigned bundle when signature_status=unsigned_allowed; default fails closed without explicit confirmation'
    Write-Kv 'MANUAL_AUTHORIZATION_STEP[2]' 'user must be present and confirm one-time UAC; no unattended elevation'
    Write-Kv 'MANUAL_AUTHORIZATION_STEP[3]' 'explicit user authorization for upgrade/rollback/repair/uninstall (never silent/automatic)'
    Write-Kv 'MANUAL_AUTHORIZATION_STEP[4]' 'after install, run live doctor positive/negative probes before enabling sandbox.enabled (default stays false)'
    Write-Kv 'MANUAL_AUTHORIZATION_STEP[5]' 'after rollback/repair, re-run live doctor and ACL-SID reaper before resuming tasks'

    Write-Kv 'ROLLBACK_PLAN' 'abort on drain timeout/health fail/version mismatch/manifest hash mismatch/bad signature; keep previous payload and running old process; explicit rollback + doctor revalidate + ACL/SID reaper; never silent fallback'
    Write-Kv 'PRECONDITION_M5_0A' 'na_personal_use_unsigned_scope_decision_20261217_certificate_deferred_not_blocking'
    Write-Kv 'PRECONDITION_M5_3' 'elevated installer with UAC user confirmation and explicit unsigned confirmation when unsigned required (blocking real drill)'
    Write-Kv 'PRECONDITION_USER' 'explicit user authorization and user present for UAC; no unattended elevation'
    Write-Kv 'PRECONDITION_FAKE_TESTS' 'cd sandboxd && go test ./installer -count=1 covers fake OS/verifier/elevation/reaper/dry-run script'
    Write-Kv 'REAL_ELEVATED_INSTALL_STATUS' 'NOT_EXECUTED (dry-run/fake only in this ticket)'
    exit 0
} catch {
    Write-Kv 'M53_INSTALLER_DRY_RUN_ERROR' (Get-OneLine $_.Exception.Message)
    exit 1
}