#requires -Version 5.1
<#
M3-7 gate status read-only helper.

Safety:
- READ-ONLY: only prints status and checks local documentation/script/config files.
- NEVER accesses running pieqi, port 3000, real ~/.pieqi, system audit policy,
  SACL, registry, services, or any network endpoint.
- Does not run srt-win, MCP, e2e, or destructive commands.
- Does not change config defaults: sandbox.enabled and sandbox.g3c_audit.enabled
  are expected to remain false.
- Pure ASCII, compatible with Windows PowerShell 5.1.

Usage:
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m3-7-gate-status.ps1
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/windows/m3-7-gate-status.ps1 -ConfigPath <isolated-config.yaml>
#>
[CmdletBinding()]
param(
    [string]$ConfigPath = ''
)

$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
$notes = Join-Path $root 'docs\notes'
$scripts = Join-Path $root 'scripts\windows'

function Write-Kv {
    param([string]$Key, [string]$Value)
    Write-Output ($Key + '=' + $Value)
}

Write-Kv 'M37_GATE_STATUS_SCRIPT' 'read-only'
Write-Kv 'M37_OVERALL' 'NOT_PASSED'
Write-Kv 'M37_SIGNOFF' 'FORBIDDEN_DO_NOT_SIGN_PASSED'
Write-Kv 'CHANGES_APPLIED' 'none'
Write-Kv 'SANDBOX_ENABLED_DEFAULT' 'false'
Write-Kv 'G3C_AUDIT_ENABLED_DEFAULT' 'false'

$docs = @(
    'sandbox-v5-impl-plan.md',
    'sandbox-v5-plan.md',
    'sandbox-m0-decisions.md',
    'sandbox-m2-landing.md',
    'sandbox-m3-1-a1-card-equivalence.md',
    'sandbox-m3-1-e2e.md',
    'sandbox-m3-2-g4-g8-g9.md',
    'sandbox-m3-3-g5-g6.md',
    'sandbox-m3-4-g7.md',
    'sandbox-m3-5-g10-g11-g12.md',
    'sandbox-m3-5-g10-fix.md',
    'sandbox-m3-serial-gates.md',
    'sandbox-m3-6-mixed-git-w2.md',
    'sandbox-m3-7-gate-status.md',
    'sandbox-g3c-optin-runbook.md',
    'sandbox-g3b1-network-deny-probe.md',
    'sandbox-m2-11-hardlink-fix.md',
    'sandbox-m5-2b-control-pipe.md',
    'sandbox-m5-2b-real-probe.md',
    'sandbox-m5-3-installer.md',
    'sandbox-m5-3-authenticode.md',
    'sandbox-m5-4-doctor.md',
    'sandbox-m5-4-real-probes.md',
    'sandbox-m5-6-prod-wiring.md',
    'sandbox-m5-6-drill-runbook.md',
    'sandbox-m5-6-auto-lease.md',
    'sandbox-m5-6-secret-deny-policy.md',
    'sandbox-m5-6-provider-wiring.md',
    'sandbox-m5-6-doctor-wiring.md',
    'sandbox-m5-6-real-gate.md'
)
$missingDocs = 0
foreach ($d in $docs) {
    $p = Join-Path $notes $d
    if (Test-Path -LiteralPath $p -PathType Leaf) {
        Write-Kv ('DOC_PRESENT:' + $d) 'true'
    } else {
        Write-Kv ('DOC_PRESENT:' + $d) 'false'
        $missingDocs++
    }
}

$scriptsList = @(
    'g3c-optin-audit.ps1',
    'g13-negative-probe.ps1',
    'g10-revoke-probe.ps1',
    'g4-cross-task-probe.ps1',
    'g9-junction-probe.ps1',
    'g5-loopback-probe.ps1',
    'g3b1-network-deny-probe.ps1',
    'm5-3-installer.ps1',
    'm5-6-drill.ps1',
    'm56-real-gate.ps1',
    'm3-7-gate-status.ps1'
)
foreach ($s in $scriptsList) {
    $p = Join-Path $scripts $s
    if (Test-Path -LiteralPath $p -PathType Leaf) {
        Write-Kv ('SCRIPT_PRESENT:' + $s) 'true'
    } else {
        Write-Kv ('SCRIPT_PRESENT:' + $s) 'false'
    }
}

if (Test-Path -LiteralPath (Join-Path $scripts 'g3b1-network-deny-probe.ps1') -PathType Leaf) {
    Write-Kv 'G3B1_PROBE_SCRIPT_PRESENT' 'true'
    Write-Kv 'G3B1_STATUS' 'closed_behaviour_probe_only_no_structured_events'
} else {
    Write-Kv 'G3B1_PROBE_SCRIPT_PRESENT' 'false'
    Write-Kv 'G3B1_STATUS' 'open_missing_formal_gate_probe_script'
}

function Test-Note {
    param([string]$Name, [string]$Key)
    if (Test-Path -LiteralPath (Join-Path $notes $Name) -PathType Leaf) {
        Write-Kv $Key 'present'
    } else {
        Write-Kv $Key 'missing'
    }
}

Test-Note 'sandbox-m5-6-real-gate.md' 'M5_6_REAL_GATE_DOC'
Test-Note 'sandbox-m5-4-real-probes.md' 'M5_4_REAL_PROBES_DOC'
Test-Note 'sandbox-m5-2b-real-probe.md' 'M5_2B_REAL_PROBE_DOC'
Test-Note 'sandbox-m5-3-authenticode.md' 'M5_3_AUTHENTICODE_DOC'
Test-Note 'sandbox-m5-3-installer.md' 'M5_3_INSTALLER_DOC'

Write-Kv 'M5_6_REAL_GATE_STATUS' 'passed_fshelper_acl_secretdeny_only_not_installer_daemon_controlpipe'
Write-Kv 'M5_4_REAL_PROBES_STATUS' 'explicit_gate_10_of_10_supporting_evidence_only_not_prod_enabled'
Write-Kv 'M5_3_AUTHENTICODE_STATUS' 'verifier_readonly_implemented_cert_blocked_m5_0a'
Write-Kv 'M5_3_INSTALLER_STATUS' 'prep_fake_dryrun_only_real_elevated_install_not_executed'
Write-Kv 'G7_STATUS' 'partial_real_gate_passed_daemon_controlpipe_installer_e2e_not_closed'
Write-Kv 'G11_STATUS' 'partial_prod_wiring_injected_install_post_doctor_real_start_not_closed'
Write-Kv 'G12_STATUS' 'partial_reaper_reconcile_fake_dryrun_real_crash_reconcile_not_closed'
Write-Kv 'M3_6_W2_STATUS' 'partial_best_effort_layout_c'
Write-Kv 'M5_0A_STATUS' 'open_blocked_external_certificate_signing_pipeline'

$cfg = $ConfigPath
if ([string]::IsNullOrEmpty($cfg)) {
    $cfg = Join-Path $root 'config.example.yaml'
    Write-Kv 'CONFIG_SOURCE' 'config.example.yaml (template only; real ~/.pieqi not accessed)'
} else {
    Write-Kv 'CONFIG_SOURCE' $ConfigPath
}
if (Test-Path -LiteralPath $cfg -PathType Leaf) {
    $text = Get-Content -LiteralPath $cfg -Raw -ErrorAction Stop
    $sandboxFalse = $false
    $g3cFalse = $false
    if ($text -match '(?ms)^sandbox:\s*\r?\n(?:\s+[^\r\n]*\r?\n)*?\s+enabled:\s*false\b') { $sandboxFalse = $true }
    if ($text -match '(?ms)^\s+g3c_audit:\s*\r?\n(?:\s+[^\r\n]*\r?\n)*?\s+enabled:\s*false\b') { $g3cFalse = $true }
    Write-Kv 'CONFIG_SANDBOX_ENABLED_FALSE' $sandboxFalse.ToString().ToLower()
    Write-Kv 'CONFIG_G3C_AUDIT_ENABLED_FALSE' $g3cFalse.ToString().ToLower()
    if ($text -match '(?m)^\s*on_failure\s*:') {
        Write-Kv 'CONFIG_HAS_ON_FAILURE' 'true'
    } else {
        Write-Kv 'CONFIG_HAS_ON_FAILURE' 'false'
    }
} else {
    Write-Kv 'CONFIG_CHECK' 'file_not_found'
}

Write-Kv 'MISSING_DOC_COUNT' $missingDocs.ToString()
Write-Kv 'BLOCKING_ITEMS' 'M5-0A,M5-3_real_elevated_install,M5-6_real_elevated_drill,G7_sandboxd_daemon_controlpipe_installer_e2e,G11_G12_prod_init_post_install_doctor_reaper_crash_reconcile,G3-C_authorization'
Write-Kv 'G3C_STATUS' 'blocked_pending_user_authorization'
Write-Kv 'G3B_STATUS' 'not_closed_as_structured_event'
Write-Kv 'NETWORK_ACCESS' 'none'
Write-Kv 'SERVICE_ACCESS' 'none'
exit 0
