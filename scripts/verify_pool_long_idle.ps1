#requires -Version 5.1
<#
P0-1 sandbox pre-warmed lease pool: long-idle verification harness.

Pure ASCII, Windows PowerShell 5.1 compatible. Runs against an ISOLATED pieqi
instance (own port, own PIEQI_HOME, own config). It never touches the production
:3000 instance, ~/.pieqi, or config.example.yaml defaults.

One round = one TTL setting, repeated for every layout in -Layouts. Each
(round, layout) case executes four steps:
  1 provision   : POST a same-key sandbox task, wait for a ready pool lease
  2 expire      : idle past pool_ttl, wait for the ready lease to be recycled
  3 cold-start  : POST the same key again, assert no pooled lease was claimed
  4 restart     : POST /api/admin/restart-only, assert startup reconcile log

Per-case assertions (AC-1.3 / AC-1.4 / AC-1.5):
  poolRows == 0, startup reconcile log readable, persistent roots back to the
  captured baseline (default 6), no orphan private roots / worktrees,
  0 FATAL, `pieqi sandbox doctor --json` healthy.

Outputs (all inside the repo, not .codebuddy-scratch):
  -ReportPath   markdown report: per-round verdicts, overall verdict, reproduction
  -EvidenceDir  per-case JSON evidence + service stdout/stderr logs

Exit codes: 0 all PASS, 1 any FAIL/INCONCLUSIVE, 2 preflight/runner error.
Run -Help for the full parameter list and -SelfTest for a no-service component check.
#>
[CmdletBinding()]
param(
    [switch]$Help,
    [switch]$SelfTest,
    [int]$Rounds = 10,
    [int]$RealTtlRounds = 2,
    [string]$Layouts = 'project_root,worktree',
    [string]$RealTtl = '10m',
    [string]$ShortTtl = '30s',
    [int]$Port = 3100,
    [string]$PieqiHome = '',
    [string]$ConfigPath = '',
    [string]$ExePath = '',
    [string]$RepoRoot = '',
    [string]$SrtWin = 'C:\ProgramData\pqsrt\srt-win.exe',
    [string]$PythonExe = 'python',
    [string]$ReportPath = '',
    [string]$EvidenceDir = '',
    [int]$BaselineRootCount = 6,
    [string]$TaskPrompt = 'Reply with OK and stop.',
    [string]$Agent = 'codebuddy',
    [int]$ProvisionTimeoutSec = 300,
    [int]$TaskTimeoutSec = 600,
    [int]$RestartTimeoutSec = 180,
    [int]$ExpireMarginSec = 30,
    [int]$PollSec = 2,
    [int]$OrphanSettleGraceSec = 90,
    [int]$OrphanSettlePollSec = 5,
    [switch]$StopOnFail
)

$ErrorActionPreference = 'Stop'
[System.Net.WebRequest]::DefaultWebProxy = $null
$script:RepoDir = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path

function Write-Kv {
    param([string]$Key, [string]$Value)
    Write-Host ('POOL_LONG_IDLE ' + $Key + '=' + $Value)
}

function Show-Usage {
    @'
USAGE
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -Help
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -SelfTest
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 `
      -Rounds 10 -RealTtlRounds 2 -Layouts project_root,worktree `
      -Port 3100 -PieqiHome <isolated-home> -ExePath <run-position-pieqi.exe>

WHY / SCOPE
  Repeatable long-idle soak loop for the pre-warmed lease pool (AC-1.1 .. AC-1.6).
  Uses an ISOLATED instance: own port, own PIEQI_HOME, own config copied from
  config.example.yaml. No production :3000 / ~/.pieqi / config.example.yaml change.
  pool_enabled default in config.example.yaml is NOT modified; the isolated
  instance is enabled via PIEQI_SANDBOX_POOL_ENABLED=true in its own environment.

PARAMETERS (layout / TTL / rounds are the three required knobs)
  -Rounds <int>             loop count (default 10); >=10 needed for AC-1.2
  -RealTtlRounds <int>      first N rounds use -RealTtl (default 2)
  -Layouts <csv>            project_root,worktree (default both; AC-1.2 layouts==2)
  -RealTtl <go-duration>    real TTL for real rounds (default 10m; e.g. 10m)
  -ShortTtl <go-duration>   accelerated TTL for the other rounds (default 30s,
                            must stay below pieqi.acp.idle_timeout=15m)
  -Port <int>               isolated API port (default 3100)
  -PieqiHome <path>         isolated data root (default <repo>/build/verify_pool_long_idle/home-<port>)
  -ConfigPath <path>        isolated config.yaml (default <EvidenceDir>/config.yaml,
                            copied from config.example.yaml)
  -ExePath <path>           pieqi executable (default %USERPROFILE%\.pieqi\bin\pieqi.exe;
                            NEVER use build/pieqi.new.exe as the service)
  -RepoRoot <path>          project_path for the same-key tasks (default <repo>)
  -SrtWin <path>            srt-win.exe for persistent roots status
  -PythonExe <path>         python with sqlite3 used as read-only DB probe
  -ReportPath <path>        markdown report (default docs/notes/sandbox-pool-p0-1-long-idle-report.md)
  -EvidenceDir <path>       per-case evidence root (default docs/notes/sandbox-pool-p0-1-evidence/<runId>)
  -BaselineRootCount <int>  expected srt-win persistent roots (default 6, two repos x 3)
  -TaskPrompt <string>      sandbox task prompt (same key every step)
  -Agent <name>             agent for the same-key sandbox task (default codebuddy;
                            sandbox pooling requires a pool-capable ACP agent, not claude)
  -ProvisionTimeoutSec / -TaskTimeoutSec / -RestartTimeoutSec / -ExpireMarginSec / -PollSec
  -OrphanSettleGraceSec <int> bounded wait after restart reconcile for orphan roots /
                            worktrees / private roots and pool rows to converge (default 90)
  -OrphanSettlePollSec <int>  sampling interval while waiting for orphan convergence (default 5)
  -StopOnFail               stop after first FAIL (default: keep going, never rerun a case)
  -Help                     print this usage and exit 0
  -SelfTest                 component check only: params, TTL parsing, -Help text,
                            report template sections, tool availability; does NOT
                            start pieqi or any service

FOUR STEPS PER (round, layout)
  1 provision  POST /api/tasks {project_path,sandbox_mode:sandbox,worktree:<layout>}
               then wait until sandbox_pool_leases has a `ready` row.
  2 expire     idle pool_ttl + margin; wait until ready rows are gone.
  3 cold-start POST the same key again; assert no `claimed pooled lease` log line.
  4 restart    POST /api/admin/restart-only, wait for a new PID + healthy port,
               assert `sandbox pool startup reconcile` with kept/recycled/deleted.

ASSERTIONS PER CASE (any miss => that case FAIL, evidence kept, no silent rerun)
  poolRows == 0                       (read-only probe: sqlite3 on <PIEQI_HOME>/tasks/pieqi.db)
  reconcile log readable              (kept / recycled / deleted keys)
  persistent roots == baseline count  (srt-win status user.persistent_grants.roots)
  orphan roots / worktrees == 0       (diff against baseline captured at start)
  orphan convergence wait             (poll up to -OrphanSettleGraceSec after restart;
                                       transient cleanup retried by reaper tick must
                                       settle; persistent orphan past grace => FAIL;
                                       waited seconds recorded as orphanSettleSec)
  FATAL count == 0                    (<PIEQI_HOME>/logs/pieqi-YYYY-MM-DD.log slice)
  doctor healthy == true              (pieqi sandbox doctor --json)

OUTPUT
  Report sections: per-round verdicts / overall verdict / reproduction (AC-1.6).
  Evidence: <EvidenceDir>/round-NN-<layout>-<ttlTag>/{provision,expiry,coldstart,reconcile,assertions}.json
  Exit codes: 0 all PASS, 1 any FAIL, 2 preflight/runner error.

DISCIPLINE (AGENTS.md)
  Isolated port + independent PIEQI_HOME; never `git add -A`; never change
  pool_enabled default; GOTMPDIR=build/.gotmp only for builds, not for go test;
  commit before compile before restart; check in-flight tasks before any restart.
'@
}

function Convert-TtlToSeconds {
    param([string]$Ttl)
    $m = [regex]::Match($Ttl, '^(\d+)(s|m|h)$')
    if (-not $m.Success) { throw ('bad TTL (use <n>s|m|h): ' + $Ttl) }
    $n = [int]$m.Groups[1].Value
    switch ($m.Groups[2].Value) {
        's' { return $n }
        'm' { return $n * 60 }
        'h' { return $n * 3600 }
    }
    throw ('bad TTL unit: ' + $Ttl)
}

function Get-LayoutList {
    param([string]$Csv)
    $out = @()
    foreach ($p in ($Csv -split ',')) {
        $v = $p.Trim().ToLowerInvariant()
        if ($v -ne '') { $out += $v }
    }
    if ($out.Count -eq 0) { throw 'layouts is empty' }
    foreach ($v in $out) {
        if ($v -ne 'project_root' -and $v -ne 'worktree') {
            throw ('unknown layout (project_root|worktree): ' + $v)
        }
    }
    return $out
}

function Test-Params {
    param([int]$R, [int]$Real, [string]$Csv, [string]$RealT, [string]$ShortT, [int]$P)
    if ($R -lt 1) { throw 'Rounds must be >= 1' }
    if ($Real -lt 0 -or $Real -gt $R) { throw 'RealTtlRounds must be within [0, Rounds]' }
    [void](Get-LayoutList -Csv $Csv)
    $rSec = Convert-TtlToSeconds -Ttl $RealT
    $sSec = Convert-TtlToSeconds -Ttl $ShortT
    if ($sSec -ge $rSec) { throw 'ShortTtl must be shorter than RealTtl' }
    if ($sSec -ge 15 * 60 -or $rSec -ge 15 * 60) { throw 'TTL must stay below acp.idle_timeout (15m)' }
    if ($P -le 0 -or $P -gt 65535) { throw 'Port out of range' }
    return $true
}

function Write-Text {
    param([string]$Path, [string]$Text)
    $enc = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($Path, $Text, $enc)
}

function Write-JsonEvidence {
    param([string]$Path, $Value)
    Write-Text -Path $Path -Text (($Value | ConvertTo-Json -Depth 8) + "`n")
}

function Invoke-Api {
    param([string]$Method, [string]$Path, $Body = $null, [int]$TimeoutSec = 15)
    $uri = 'http://127.0.0.1:' + $Port + $Path
    $args = @{ Uri = $uri; Method = $Method; TimeoutSec = $TimeoutSec; UseBasicParsing = $true }
    if ($null -ne $Body) {
        $args.Body = ($Body | ConvertTo-Json -Depth 6)
        $args.ContentType = 'application/json'
    }
    try { return Invoke-RestMethod @args } catch { return $null }
}

function Get-PoolRows {
    $db = Join-Path $PieqiHome 'tasks\pieqi.db'
    if (-not (Test-Path -LiteralPath $db -PathType Leaf)) {
        return [pscustomobject]@{ available = $false; total = -1; states = @{}; rows = @(); db = $db }
    }
    # Single quotes only: Windows PowerShell 5.1 mangles embedded double quotes
    # when passing a here-string to a native command.
    $py = @'
import json, sqlite3, sys
con = sqlite3.connect('file:' + sys.argv[1] + '?mode=ro', uri=True)
cur = con.cursor()
cur.execute('select state, count(*) from sandbox_pool_leases group by state')
states = {r[0]: r[1] for r in cur.fetchall()}
cur.execute('select count(*) from sandbox_pool_leases')
total = cur.fetchone()[0]
cur.execute('select lease_id,state,pool_key,worktree_path,private_root,created_at,expires_at from sandbox_pool_leases')
rows = [{'lease_id': r[0], 'state': r[1], 'pool_key': r[2], 'worktree_path': r[3],
         'private_root': r[4], 'created_at': r[5], 'expires_at': r[6]} for r in cur.fetchall()]
print(json.dumps({'total': total, 'states': states, 'rows': rows}))
'@
    $raw = (& $PythonExe -c $py $db 2>&1 | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $raw.StartsWith('{')) {
        return [pscustomobject]@{ available = $false; total = -1; states = @{}; rows = @(); db = $db; error = $raw }
    }
    $o = $raw | ConvertFrom-Json
    return [pscustomobject]@{ available = $true; total = [int]$o.total; states = $o.states; rows = @($o.rows); db = $db }
}

function Get-PersistentRoots {
    if (-not (Test-Path -LiteralPath $SrtWin -PathType Leaf)) {
        return [pscustomobject]@{ available = $false; roots = @(); error = 'srt-win missing' }
    }
    $raw = (& $SrtWin status 2>&1 | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) {
        return [pscustomobject]@{ available = $false; roots = @(); error = ('srt-win status exit=' + $LASTEXITCODE) }
    }
    try {
        $st = $raw | ConvertFrom-Json
        return [pscustomobject]@{ available = $true; roots = @($st.user.persistent_grants.roots); state = [string]$st.user.persistent_grants.state }
    } catch {
        return [pscustomobject]@{ available = $false; roots = @(); error = $_.Exception.Message }
    }
}

function Convert-NormalizedPath {
    param([string]$Path)
    if ([string]::IsNullOrWhiteSpace($Path)) { return '' }
    try {
        return [System.IO.Path]::GetFullPath($Path).TrimEnd([char[]]@('\', '/'))
    } catch {
        return $Path.Trim()
    }
}

function Get-WorktreeRootEntries {
    param([string]$Repo)
    $out = @()
    $repoFull = Convert-NormalizedPath $Repo
    if ($repoFull -eq '') { return @() }
    $roots = @()
    $parent = Split-Path -Parent $repoFull
    $leaf = Split-Path -Leaf $repoFull
    if ($parent -ne '' -and $leaf -ne '') {
        $roots += (Join-Path $parent ($leaf + '.worktrees'))
    }
    $roots += (Join-Path $repoFull '.worktrees')
    foreach ($root in @($roots | Select-Object -Unique)) {
        if (Test-Path -LiteralPath $root -PathType Container) {
            foreach ($e in @(Get-ChildItem -LiteralPath $root -Force -ErrorAction SilentlyContinue)) {
                $p = Convert-NormalizedPath $e.FullName
                if ($p -ne '') { $out += $p }
            }
        }
    }
    return @($out)
}

function Get-WorktreeList {
    # Union of git worktree registrations and actual entries under the worktree
    # root dirs. A worktree that git already unregistered (e.g. empty residual
    # dir left on Windows) is invisible to `git worktree list`; counting real
    # directory entries catches that orphan (AC-1.4).
    $out = @()
    $raw = (& git -C $RepoRoot worktree list --porcelain 2>&1 | Out-String)
    foreach ($line in ($raw -split "`r?`n")) {
        if ($line.StartsWith('worktree ')) {
            $p = Convert-NormalizedPath ($line.Substring(9).Trim())
            if ($p -ne '') { $out += $p }
        }
    }
    $out += @(Get-WorktreeRootEntries -Repo $RepoRoot)
    return @($out | Select-Object -Unique)
}

function Get-PrivateRootDirs {
    # Actual private roots are <tasks>/<taskID>/attempt-N (TaskPrivateRoot). The
    # parent <taskID> container is left empty by RemoveTaskPrivateRoot and is
    # NOT a private root; count attempt-* dirs so any real leftover is caught.
    $base = Join-Path $PieqiHome 'sandbox\tasks'
    if (-not (Test-Path -LiteralPath $base -PathType Container)) { return @() }
    $out = @()
    foreach ($taskDir in @(Get-ChildItem -LiteralPath $base -Directory)) {
        $out += @(Get-ChildItem -LiteralPath $taskDir.FullName -Directory -Filter 'attempt-*' -ErrorAction SilentlyContinue | ForEach-Object { $_.FullName })
    }
    return $out
}

function Get-LogPath { return (Join-Path $PieqiHome ('logs\pieqi-' + (Get-Date -Format 'yyyy-MM-dd') + '.log')) }

function Get-LogLines {
    $p = Get-LogPath
    if (-not (Test-Path -LiteralPath $p -PathType Leaf)) { return @() }
    return @(Get-Content -LiteralPath $p)
}

function Invoke-Doctor {
    $raw = (& $ExePath sandbox doctor --json 2>&1 | Out-String).Trim()
    $code = $LASTEXITCODE
    try {
        $d = $raw | ConvertFrom-Json
        return [pscustomobject]@{ available = $true; healthy = [bool]$d.healthy; checks = @($d.checks).Count; exit = $code; raw = $raw }
    } catch {
        return [pscustomobject]@{ available = $false; healthy = $false; checks = 0; exit = $code; raw = $raw }
    }
}

function Get-OwningPid {
    # Informational only: in low-integrity sessions Get-NetTCPConnection can be
    # denied, and the new-instance marker is the startup reconcile log line.
    try {
        $c = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction Stop | Select-Object -First 1
        if ($null -ne $c) { return [int]$c.OwningProcess }
    } catch { }
    try {
        $name = [System.IO.Path]::GetFileNameWithoutExtension($ExePath)
        $p = Get-Process -Name $name -ErrorAction Stop | Select-Object -First 1
        if ($null -ne $p) { return [int]$p.Id }
    } catch { }
    return 0
}

function Wait-ServiceReady {
    param([int]$TimeoutSec)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    while ((Get-Date) -lt $deadline) {
        $r = Invoke-Api -Method Get -Path '/api/tasks' -TimeoutSec 5
        if ($null -ne $r) { return [pscustomobject]@{ ok = $true; pid = (Get-OwningPid) } }
        Start-Sleep -Seconds $PollSec
    }
    return [pscustomobject]@{ ok = $false; pid = (Get-OwningPid) }
}

function Set-ConfigTtl {
    param([string]$Ttl)
    $lines = @(Get-Content -LiteralPath $ConfigPath)
    $done = $false
    for ($i = 0; $i -lt $lines.Count; $i++) {
        if (-not $done -and $lines[$i] -match '^\s*pool_ttl\s*:') {
            $lines[$i] = '  pool_ttl: ' + $Ttl
            $done = $true
        }
    }
    if (-not $done) { throw ('pool_ttl key missing in isolated config: ' + $ConfigPath) }
    Write-Text -Path $ConfigPath -Text (($lines -join "`n") + "`n")
}

function Start-Instance {
    param([string]$Ttl)
    Set-ConfigTtl -Ttl $Ttl
    $env:PIEQI_HOME = $PieqiHome
    $env:PIEQI_CONFIG = $ConfigPath
    $env:PIEQI_SERVER_PORT = [string]$Port
    $env:PIEQI_SANDBOX_ENABLED = 'true'
    $env:PIEQI_SANDBOX_POOL_ENABLED = 'true'
    $env:PIEQI_SANDBOX_POOL_SIZE = '1'
    $stdout = Join-Path $EvidenceDir 'service.stdout.log'
    $stderr = Join-Path $EvidenceDir 'service.stderr.log'
    $p = Start-Process -FilePath $ExePath -WorkingDirectory $PieqiHome -PassThru `
        -RedirectStandardOutput $stdout -RedirectStandardError $stderr
    Write-Kv 'INSTANCE_STARTED' ('pid=' + $p.Id + ' port=' + $Port + ' ttl=' + $Ttl)
    return [int]$p.Id
}

function New-SandboxTask {
    param([string]$Layout)
    $body = @{
        project_path = $RepoRoot
        prompt       = $TaskPrompt
        agent        = $Agent
        sandbox_mode = 'sandbox'
        worktree     = ($Layout -eq 'worktree')
    }
    return Invoke-Api -Method Post -Path '/api/tasks' -Body $body -TimeoutSec 30
}

function Wait-TaskTerminal {
    param([string]$Id, [int]$TimeoutSec)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    $last = 'unknown'
    while ((Get-Date) -lt $deadline) {
        $t = Invoke-Api -Method Get -Path ('/api/tasks/' + $Id) -TimeoutSec 10
        if ($null -ne $t -and $t.status) { $last = [string]$t.status }
        if ($last -in @('completed', 'failed', 'cancelled')) { return $last }
        Start-Sleep -Seconds $PollSec
    }
    return ('timeout:' + $last)
}

function Wait-PoolReady {
    param([int]$TimeoutSec)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    $last = Get-PoolRows
    while ((Get-Date) -lt $deadline) {
        $cur = Get-PoolRows
        $last = $cur
        if ($cur.available -and $cur.states.PSObject.Properties.Name -contains 'ready') { return $cur }
        Start-Sleep -Seconds $PollSec
    }
    return $last
}

function Test-PoolSettled {
    # Expired means the old lease has been recycled and no replacement
    # ready/building/claiming/claimed/active lease exists. Only an in-flight
    # recycling row is tolerated (it is asserted on poolRows == 0 later).
    param($Rows)
    if ($null -eq $Rows -or -not $Rows.available) { return $false }
    $names = @()
    if ($null -ne $Rows.states) { $names = @($Rows.states.PSObject.Properties.Name) }
    foreach ($name in $names) {
        $n = [string]$name
        if ($n -eq '') { continue }
        if ($n -ne 'recycling') { return $false }
    }
    return $true
}

function Wait-PoolExpired {
    param([int]$TimeoutSec)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    $last = Get-PoolRows
    while ((Get-Date) -lt $deadline) {
        $cur = Get-PoolRows
        $last = $cur
        if (Test-PoolSettled -Rows $cur) { return $cur }
        Start-Sleep -Seconds $PollSec
    }
    return $last
}

function Test-ReconcileLog {
    param([string[]]$Lines)
    foreach ($l in $Lines) {
        if ($l -match 'sandbox pool startup reconcile') {
            $readable = ($l -match 'kept') -and ($l -match 'recycled') -and ($l -match 'deleted')
            return [pscustomobject]@{ found = $true; readable = $readable; line = $l.Trim() }
        }
    }
    return [pscustomobject]@{ found = $false; readable = $false; line = '' }
}

function Wait-ReconcileLog {
    param([int]$TimeoutSec, [int]$BeforeLogLines)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    $last = [pscustomobject]@{ found = $false; readable = $false; line = '' }
    while ((Get-Date) -lt $deadline) {
        $slice = @(@(Get-LogLines) | Select-Object -Skip $BeforeLogLines)
        $last = Test-ReconcileLog -Lines $slice
        if ($last.found -and $last.readable) { return $last }
        Start-Sleep -Seconds $PollSec
    }
    return $last
}

function Get-Orphans {
    param([string[]]$Baseline, [string[]]$Current)
    $b = @{}
    foreach ($x in $Baseline) { $b[$x.ToLowerInvariant()] = $true }
    $out = @()
    foreach ($x in $Current) { if (-not $b.ContainsKey($x.ToLowerInvariant())) { $out += $x } }
    return $out
}

function Get-OrphanSnapshot {
    param([string[]]$BaseRoots, [string[]]$BaseWorktrees, [string[]]$BasePrivateRoots)
    $pool = Get-PoolRows
    $roots = Get-PersistentRoots
    if ($roots.available) {
        $orphanRoots = @(Get-Orphans -Baseline $BaseRoots -Current @($roots.roots))
    } else {
        $orphanRoots = @('probe-unavailable')
    }
    $orphanWorktrees = @(Get-Orphans -Baseline $BaseWorktrees -Current (Get-WorktreeList))
    $orphanPrivate = @(Get-Orphans -Baseline $BasePrivateRoots -Current (Get-PrivateRootDirs))
    return [pscustomobject]@{
        pool               = $pool
        roots              = $roots
        orphanRoots        = $orphanRoots
        orphanWorktrees    = $orphanWorktrees
        orphanPrivateRoots = $orphanPrivate
    }
}

function Wait-OrphansSettled {
    # Transient worktree cleanup failures (e.g. Windows Permission denied on
    # `git worktree remove`) are retried by the product's startup reconcile /
    # idle reaper tick. Poll for a bounded grace window so convergence is not
    # misjudged as FAIL; a persistent orphan past the deadline still fails.
    param(
        [string[]]$BaseRoots, [string[]]$BaseWorktrees, [string[]]$BasePrivateRoots,
        [int]$GraceSec, [int]$SampleSec, [scriptblock]$Probe = $null
    )
    $started = Get-Date
    $deadline = $started.AddSeconds($GraceSec)
    $polls = 0
    while ($true) {
        $polls++
        if ($null -ne $Probe) {
            $snap = & $Probe $polls
        } else {
            $snap = Get-OrphanSnapshot -BaseRoots $BaseRoots -BaseWorktrees $BaseWorktrees -BasePrivateRoots $BasePrivateRoots
        }
        $nRoots = @($snap.orphanRoots).Count
        $nWt = @($snap.orphanWorktrees).Count
        $nPriv = @($snap.orphanPrivateRoots).Count
        $poolSettled = (-not [bool]$snap.pool.available) -or ([int]$snap.pool.total -eq 0)
        $settled = ($nRoots -eq 0) -and ($nWt -eq 0) -and ($nPriv -eq 0) -and $poolSettled
        $elapsed = [int][math]::Round(((Get-Date) - $started).TotalSeconds)
        if ($settled -or (Get-Date) -ge $deadline) {
            return [pscustomobject]@{
                settled            = $settled
                waitedSec          = $elapsed
                polls              = $polls
                pool               = $snap.pool
                roots              = $snap.roots
                orphanRoots        = @($snap.orphanRoots)
                orphanWorktrees    = @($snap.orphanWorktrees)
                orphanPrivateRoots = @($snap.orphanPrivateRoots)
            }
        }
        if ($SampleSec -gt 0) { Start-Sleep -Seconds $SampleSec }
    }
}

function Test-Case {
    param(
        [int]$Round, [string]$Layout, [string]$Ttl, [int]$TtlSec, [string]$TtlTag,
        [string]$NextTtl,
        [string[]]$BaseRoots, [string[]]$BaseWorktrees, [string[]]$BasePrivateRoots,
        [int]$BeforeLogLines
    )
    $caseDir = Join-Path $EvidenceDir ('round-' + ('{0:d2}' -f $Round) + '-' + $Layout + '-' + $TtlTag)
    if (Test-Path -LiteralPath $caseDir) { throw ('evidence case dir already exists (no silent overwrite): ' + $caseDir) }
    [void](New-Item -ItemType Directory -Path $caseDir -Force)
    $case = [pscustomobject]@{ round = $Round; layout = $Layout; ttl = $Ttl; ttl_seconds = $TtlSec; evidence = $caseDir; steps = @{}; assertions = @{}; verdict = 'FAIL' }

    # Step 1: provision (same-key sandbox task -> ready pool lease).
    $task = New-SandboxTask -Layout $Layout
    if ($null -eq $task -or -not $task.id) {
        Write-JsonEvidence -Path (Join-Path $caseDir 'provision.json') -Value @{ step = 'provision'; ok = $false; reason = 'POST /api/tasks failed' }
        $case.steps.provision = $false
        $case.verdict = 'FAIL'
        return $case
    }
    $state = Wait-TaskTerminal -Id ([string]$task.id) -TimeoutSec $TaskTimeoutSec
    $ready = Wait-PoolReady -TimeoutSec $ProvisionTimeoutSec
    $provOk = ($state -in @('completed', 'failed', 'cancelled')) -and $ready.available -and ($ready.states.PSObject.Properties.Name -contains 'ready')
    Write-JsonEvidence -Path (Join-Path $caseDir 'provision.json') -Value @{
        step = 'provision'; ok = $provOk; task_id = [string]$task.id; task_state = $state; pool = $ready
    }
    $case.steps.provision = $provOk

    # Step 2: expire (idle past TTL + margin -> ready lease recycled).
    Start-Sleep -Seconds ($TtlSec + $ExpireMarginSec)
    $expired = Wait-PoolExpired -TimeoutSec ($TtlSec + $ExpireMarginSec)
    $expOk = Test-PoolSettled -Rows $expired
    Write-JsonEvidence -Path (Join-Path $caseDir 'expiry.json') -Value @{
        step = 'expire'; ok = $expOk; waited_seconds = ($TtlSec + $ExpireMarginSec); pool = $expired
    }
    $case.steps.expire = $expOk

    # Step 3: cold start (same key again, no pooled claim).
    $logBefore = @(Get-LogLines)
    $task2 = New-SandboxTask -Layout $Layout
    $state2 = 'no-task'
    if ($null -ne $task2 -and $task2.id) { $state2 = Wait-TaskTerminal -Id ([string]$task2.id) -TimeoutSec $TaskTimeoutSec }
    $logAfter = @(Get-LogLines)
    $newLines = @($logAfter | Select-Object -Skip $logBefore.Count)
    $claims = @($newLines | Where-Object { $_ -match 'claimed pooled lease' })
    $coldOk = ($null -ne $task2) -and ($state2 -in @('completed', 'failed', 'cancelled')) -and ($claims.Count -eq 0)
    Write-JsonEvidence -Path (Join-Path $caseDir 'coldstart.json') -Value @{
        step = 'cold-start'; ok = $coldOk; task_id = $(if ($task2) { [string]$task2.id } else { '' });
        task_state = $state2; pooled_claim_lines = $claims.Count
    }
    $case.steps.'cold-start' = $coldOk

    # Step 4: restart + startup reconcile.
    # The next round's TTL is written into the isolated config BEFORE the restart,
    # so the newly started instance reads it (config is loaded at process start).
    Set-ConfigTtl -Ttl $NextTtl
    $pidBefore = Get-OwningPid
    $restartResp = Invoke-Api -Method Post -Path '/api/admin/restart-only' -TimeoutSec 20
    $readyAfter = Wait-ServiceReady -TimeoutSec $RestartTimeoutSec
    # startup reconcile is only logged by a freshly started process; waiting for
    # it in THIS round's log slice is the new-instance marker (no PID ACL needed).
    $recon = Wait-ReconcileLog -TimeoutSec $RestartTimeoutSec -BeforeLogLines $BeforeLogLines
    $roundLines = @(@(Get-LogLines) | Select-Object -Skip $BeforeLogLines)
    $restartOk = ($null -ne $restartResp) -and $readyAfter.ok -and $recon.found -and $recon.readable
    Write-JsonEvidence -Path (Join-Path $caseDir 'reconcile.json') -Value @{
        step = 'restart'; ok = $restartOk; pid_before = $pidBefore; pid_after = $readyAfter.pid;
        next_ttl = $NextTtl; restart_response = $restartResp; reconcile = $recon
    }
    $case.steps.restart = $restartOk

    # Bounded convergence wait: the product retries transient cleanup failures on
    # the reaper tick, so give orphans a grace window to settle before asserting.
    $settle = Wait-OrphansSettled -BaseRoots $BaseRoots -BaseWorktrees $BaseWorktrees `
        -BasePrivateRoots $BasePrivateRoots -GraceSec $OrphanSettleGraceSec -SampleSec $OrphanSettlePollSec
    $pool = $settle.pool
    $roots = $settle.roots
    $orphanRoots = @($settle.orphanRoots)
    $orphanWorktrees = @($settle.orphanWorktrees)
    $orphanPrivate = @($settle.orphanPrivateRoots)

    # Per-case assertions (AC-1.3 / AC-1.4 / AC-1.5).
    $roundLines = @(@(Get-LogLines) | Select-Object -Skip $BeforeLogLines)
    $fatal = @($roundLines | Where-Object { $_ -match '\bFATAL\b' })
    $doctor = Invoke-Doctor

    $a = [pscustomobject]@{
        poolRows             = [int]$pool.total
        poolProbeAvailable   = [bool]$pool.available
        reconcileLogReadable = [bool]($recon.found -and $recon.readable)
        persistentRoots      = @($roots.roots).Count
        rootsProbeAvailable  = [bool]$roots.available
        orphanRoots          = $orphanRoots.Count
        orphanWorktrees      = $orphanWorktrees.Count
        orphanPrivateRoots   = $orphanPrivate.Count
        orphanSettleSec      = [int]$settle.waitedSec
        orphanSettlePolls    = [int]$settle.polls
        fatalCount           = $fatal.Count
        doctorHealthy        = [bool]$doctor.healthy
        doctorChecks         = [int]$doctor.checks
        doctorAvailable      = [bool]$doctor.available
        fourStepsOk          = [bool]($case.steps.provision -and $case.steps.expire -and $case.steps.'cold-start' -and $case.steps.restart)
    }
    $a | Add-Member -NotePropertyName orphanRootList -NotePropertyValue $orphanRoots
    $a | Add-Member -NotePropertyName orphanWorktreeList -NotePropertyValue $orphanWorktrees
    $a | Add-Member -NotePropertyName orphanPrivateRootList -NotePropertyValue $orphanPrivate
    $a | Add-Member -NotePropertyName reconcileLine -NotePropertyValue $recon.line
    Write-JsonEvidence -Path (Join-Path $caseDir 'assertions.json') -Value $a
    $case.assertions = $a

    $pass = $a.poolProbeAvailable -and $a.poolRows -eq 0 -and $a.reconcileLogReadable `
        -and $a.rootsProbeAvailable -and $a.persistentRoots -eq $BaselineRootCount `
        -and $a.orphanRoots -eq 0 -and $a.orphanWorktrees -eq 0 -and $a.orphanPrivateRoots -eq 0 `
        -and $a.fatalCount -eq 0 -and $a.doctorAvailable -and $a.doctorHealthy -and $a.fourStepsOk
    $case.verdict = if ($pass) { 'PASS' } else { 'FAIL' }
    Write-Kv 'ROUND' ('r=' + $Round + ' layout=' + $Layout + ' ttl=' + $Ttl + ' verdict=' + $case.verdict + ' poolRows=' + $a.poolRows + ' roots=' + $a.persistentRoots + ' fatal=' + $a.fatalCount + ' settleSec=' + $a.orphanSettleSec)
    return $case
}

function U {
    param([int[]]$Codes)
    return (-join ($Codes | ForEach-Object { [char]$_ }))
}

function Write-Report {
    param([string]$Reproduce, $Cases, [string]$Overall, [string]$Note)
    # Chinese section names are emitted as Unicode code points to keep this
    # script pure ASCII (Windows PowerShell 5.1 reads .ps1 as ANSI by default).
    $perRound = U -Codes @(0x9010, 0x8F6E, 0x7ED3, 0x8BBA)   # zhu lun jie lun
    $total = U -Codes @(0x603B, 0x8BC4)                        # zong ping
    $repro = U -Codes @(0x590D, 0x73B0, 0x65B9, 0x5F0F)      # fu xian fang shi
    $evid = U -Codes @(0x8BC1, 0x636E)                          # zheng ju
    $lines = @()
    $lines += '# P0-1 long-idle verification report (sandbox pre-warmed lease pool)'
    $lines += ''
    $lines += ('> Generated by `scripts/verify_pool_long_idle.ps1`; runId=' + $RunId + '; generated=' + (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'))
    $lines += '> Covers AC-1.1 / AC-1.6 (perRoundVerdict, totalVerdict, reproduceCommand); per-case assertions cover AC-1.3 / AC-1.4 / AC-1.5.'
    $lines += ''
    $lines += '## 1. ' + $perRound + ' / Per-round verdict (perRoundVerdict)'
    $lines += ''
    $lines += ('Params: Rounds=' + $Rounds + ', RealTtlRounds=' + $RealTtlRounds + ', Layouts=' + $Layouts + ', RealTtl=' + $RealTtl + ', ShortTtl=' + $ShortTtl + ', Port=' + $Port + ', BaselineRootCount=' + $BaselineRootCount)
    $lines += ''
    $lines += '| Round | Layout | TTL | provision | expire | cold-start | restart | poolRows | reconcile | roots | orphan(roots/wt/private) | FATAL | doctor | Verdict | Evidence |'
    $lines += '|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|'
    foreach ($c in $Cases) {
        $a = $c.assertions
        $steps = @('provision', 'expire', 'cold-start', 'restart') | ForEach-Object { if ($c.steps.$_) { 'OK' } else { 'MISS' } }
        $recon = if ($a.reconcileLogReadable) { 'readable' } else { 'missing' }
        $orph = '' + $a.orphanRoots + '/' + $a.orphanWorktrees + '/' + $a.orphanPrivateRoots
        $doctor = if ($a.doctorHealthy) { 'healthy(' + $a.doctorChecks + ')' } else { 'unhealthy' }
        $lines += ('| ' + $c.round + ' | ' + $c.layout + ' | ' + $c.ttl + ' | ' + ($steps -join ' | ') + ' | ' + $a.poolRows + ' | ' + $recon + ' | ' + $a.persistentRoots + ' | ' + $orph + ' | ' + $a.fatalCount + ' | ' + $doctor + ' | ' + $c.verdict + ' | `' + $c.evidence + '` |')
    }
    if ($Cases.Count -eq 0) {
        $lines += '| - | - | - | NOT RUN (template placeholder; filled by TK-04 after running the script) |'
    }
    $lines += ''
    $lines += 'Four steps per case (provision / expire / cold-start / restart reconcile) and six assertion groups have raw JSON under each row''s evidence dir. Failed cases keep their logs and evidence; no silent rerun-overwrite.'
    $lines += ''
    $lines += '## 2. ' + $total + ' / Overall verdict (totalVerdict)'
    $lines += ''
    $lines += ('**Overall: ' + $Overall + '**')
    $passN = @($Cases | Where-Object { $_.verdict -eq 'PASS' }).Count
    $failN = @($Cases | Where-Object { $_.verdict -ne 'PASS' }).Count
    $lines += ('Cases ' + $Cases.Count + ': PASS ' + $passN + ', FAIL/INCONCLUSIVE ' + $failN + '; rounds ' + $Rounds + ', real-TTL rounds ' + $RealTtlRounds + ', layouts ' + (@(Get-LayoutList -Csv $Layouts)).Count + '.')
    if ($Note -ne '') { $lines += ''; $lines += ('Note: ' + $Note) }
    $lines += ''
    $lines += '## 3. ' + $repro + ' / Reproduction (reproduceCommand)'
    $lines += ''
    $lines += 'Prerequisites: isolated port + independent PIEQI_HOME; run-position pieqi.exe and sandboxd.exe available; never touch production :3000, ~/.pieqi or config.example.yaml defaults.'
    $lines += ''
    $lines += '```powershell'
    $lines += ('powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 ' + $Reproduce)
    $lines += '```'
    $lines += ''
    $lines += '```powershell'
    $lines += 'powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -Help'
    $lines += 'powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify_pool_long_idle.ps1 -SelfTest'
    $lines += '```'
    $lines += ''
    $lines += ('Parameter meanings and four-step/assertion semantics: see `-Help`; ' + $evid + ' root: `' + $EvidenceDir + '`; service log: `' + (Get-LogPath) + '`.')
    $lines += 'Exit codes: 0 all PASS, 1 any FAIL/INCONCLUSIVE, 2 preflight/runner error.'
    $lines += ''
    Write-Text -Path $ReportPath -Text (($lines -join "`n") + "`n")
}

function Invoke-SelfTest {
    $ok = $true
    $r = @{}
    try { [void](Test-Params -R 10 -Real 2 -Csv 'project_root,worktree' -RealT '10m' -ShortT '30s' -P 3100); $r.params = 'ok' } catch { $r.params = 'FAIL'; $ok = $false }
    try {
        if ((Convert-TtlToSeconds -Ttl '10m') -ne 600) { throw '10m' }
        if ((Convert-TtlToSeconds -Ttl '30s') -ne 30) { throw '30s' }
        $r.ttl_parse = 'ok'
    } catch { $r.ttl_parse = 'FAIL'; $ok = $false }
    try {
        $bad = $false
        try { [void](Test-Params -R 10 -Real 2 -Csv 'bogus' -RealT '10m' -ShortT '30s' -P 3100) } catch { $bad = $true }
        if (-not $bad) { throw 'bad layout accepted' }
        $r.param_reject = 'ok'
    } catch { $r.param_reject = 'FAIL'; $ok = $false }
    try {
        $empty = [pscustomobject]@{ available = $true; total = 0; states = [pscustomobject]@{} }
        $ready = [pscustomobject]@{ available = $true; total = 1; states = [pscustomobject]@{ ready = 1 } }
        $building = [pscustomobject]@{ available = $true; total = 1; states = [pscustomobject]@{ building = 1 } }
        $recycling = [pscustomobject]@{ available = $true; total = 1; states = [pscustomobject]@{ recycling = 1 } }
        if (-not (Test-PoolSettled -Rows $empty)) { throw 'empty not settled' }
        if (Test-PoolSettled -Rows $ready) { throw 'ready accepted as expired' }
        if (Test-PoolSettled -Rows $building) { throw 'building accepted as expired' }
        if (-not (Test-PoolSettled -Rows $recycling)) { throw 'recycling rejected' }
        $r.pool_expire = 'ok'
    } catch { $r.pool_expire = 'FAIL'; $ok = $false }
    try {
        $tmpRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('pieqi-pool-selftest-' + [guid]::NewGuid().ToString('N'))
        $proj = Join-Path $tmpRoot 'proj'
        $stale = Join-Path (Join-Path $tmpRoot 'proj.worktrees') 'stale-entry'
        [void](New-Item -ItemType Directory -Path $stale -Force)
        $entries = @(Get-WorktreeRootEntries -Repo $proj)
        $hasStale = $false
        foreach ($e in $entries) {
            if ($e.ToLowerInvariant() -eq (Convert-NormalizedPath $stale).ToLowerInvariant()) { $hasStale = $true }
        }
        [System.IO.Directory]::Delete($tmpRoot, $true)
        if (-not $hasStale) { throw 'residual worktree dir not detected' }
        $r.orphan_dir = 'ok'
    } catch { $r.orphan_dir = 'FAIL'; $ok = $false }
    try {
        # Transient orphan (1st poll dirty, 2nd poll clean) must converge.
        $transientProbe = {
            param([int]$n)
            $wt = @()
            if ($n -lt 2) { $wt = @('wt-transient') }
            return [pscustomobject]@{
                pool = [pscustomobject]@{ available = $true; total = 0 }
                roots = [pscustomobject]@{ available = $true; roots = @() }
                orphanRoots = @(); orphanWorktrees = $wt; orphanPrivateRoots = @()
            }
        }
        $conv = Wait-OrphansSettled -BaseRoots @() -BaseWorktrees @() -BasePrivateRoots @() -GraceSec 5 -SampleSec 0 -Probe $transientProbe
        if (-not $conv.settled -or $conv.polls -lt 2) { throw 'transient orphan not converged' }
        # Persistent orphan past grace window must NOT be accepted.
        $stuckProbe = {
            param([int]$n)
            return [pscustomobject]@{
                pool = [pscustomobject]@{ available = $true; total = 0 }
                roots = [pscustomobject]@{ available = $true; roots = @() }
                orphanRoots = @(); orphanWorktrees = @('wt-stuck'); orphanPrivateRoots = @()
            }
        }
        $stuck = Wait-OrphansSettled -BaseRoots @() -BaseWorktrees @() -BasePrivateRoots @() -GraceSec 0 -SampleSec 0 -Probe $stuckProbe
        if ($stuck.settled) { throw 'persistent orphan accepted as settled' }
        # Non-zero pool rows also block settlement until they drain.
        $poolProbe = {
            param([int]$n)
            $total = 1
            if ($n -ge 2) { $total = 0 }
            return [pscustomobject]@{
                pool = [pscustomobject]@{ available = $true; total = $total }
                roots = [pscustomobject]@{ available = $true; roots = @() }
                orphanRoots = @(); orphanWorktrees = @(); orphanPrivateRoots = @()
            }
        }
        $poolRes = Wait-OrphansSettled -BaseRoots @() -BaseWorktrees @() -BasePrivateRoots @() -GraceSec 5 -SampleSec 0 -Probe $poolProbe
        if (-not $poolRes.settled -or $poolRes.polls -lt 2) { throw 'pool rows not waited for convergence' }
        $r.orphan_settle = 'ok'
    } catch { $r.orphan_settle = 'FAIL'; $ok = $false }
    $usage = Show-Usage
    $r.help = if (($usage -match '-Rounds') -and ($usage -match '-RealTtl') -and ($usage -match '-Layouts') -and ($usage -match 'reproduction') -and ($usage -match 'OrphanSettleGraceSec')) { 'ok' } else { 'FAIL' }
    if ($r.help -eq 'FAIL') { $ok = $false }
    $tpl = if (Test-Path -LiteralPath $ReportPath -PathType Leaf) { [System.IO.File]::ReadAllText($ReportPath) } else { '' }
    $h1 = U -Codes @(0x9010, 0x8F6E, 0x7ED3, 0x8BBA)
    $h2 = U -Codes @(0x603B, 0x8BC4)
    $h3 = U -Codes @(0x590D, 0x73B0, 0x65B9, 0x5F0F)
    $r.report_sections = if (($tpl.Contains($h1)) -and ($tpl.Contains($h2)) -and ($tpl.Contains($h3))) { 'ok' } else { 'FAIL' }
    if ($r.report_sections -eq 'FAIL') { $ok = $false }
    $r.example_config = if (Test-Path -LiteralPath (Join-Path $script:RepoDir 'config.example.yaml') -PathType Leaf) { 'ok' } else { 'FAIL' }
    if ($r.example_config -eq 'FAIL') { $ok = $false }
    $probe = (& $PythonExe -c 'import sqlite3; print(sqlite3.sqlite_version)' 2>&1 | Out-String).Trim()
    $r.sqlite_probe = if ($LASTEXITCODE -eq 0 -and $probe -match '^\d+\.\d+') { 'ok' } else { 'FAIL' }
    if ($r.sqlite_probe -eq 'FAIL') { $ok = $false }
    $r.srt_win = if (Test-Path -LiteralPath $SrtWin -PathType Leaf) { 'ok' } else { 'absent' }
    $r.git = if ((& git --version 2>&1 | Out-String) -match 'git version') { 'ok' } else { 'FAIL' }
    if ($r.git -eq 'FAIL') { $ok = $false }
    foreach ($k in ($r.Keys | Sort-Object)) { Write-Kv ('SELFTEST_' + $k) $r[$k] }
    Write-Kv 'SELFTEST_SERVICE_STARTED' 'false'
    if ($ok) { Write-Host 'POOL_LONG_IDLE_SELFTEST_OK'; return 0 }
    Write-Host 'POOL_LONG_IDLE_SELFTEST_FAIL'
    return 1
}

# ---------------------------------------------------------------- main ----

if ($Help) { Show-Usage; exit 0 }

$RunId = (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + $PID
if ($PieqiHome -eq '') { $PieqiHome = Join-Path $script:RepoDir ('build\verify_pool_long_idle\home-' + $Port) }
if ($RepoRoot -eq '') { $RepoRoot = $script:RepoDir }
if ($ExePath -eq '') { $ExePath = Join-Path $env:USERPROFILE '.pieqi\bin\pieqi.exe' }
if ($ReportPath -eq '') { $ReportPath = Join-Path $script:RepoDir 'docs\notes\sandbox-pool-p0-1-long-idle-report.md' }
if ($EvidenceDir -eq '') { $EvidenceDir = Join-Path $script:RepoDir ('docs\notes\sandbox-pool-p0-1-evidence\' + $RunId) }
if ($ConfigPath -eq '') { $ConfigPath = Join-Path $EvidenceDir 'config.yaml' }

if ($SelfTest) { exit (Invoke-SelfTest) }

try {
    [void](Test-Params -R $Rounds -Real $RealTtlRounds -Csv $Layouts -RealT $RealTtl -ShortT $ShortTtl -P $Port)
} catch {
    Write-Kv 'PARAM_ERROR' $_.Exception.Message
    exit 2
}

$cases = @()
$overall = 'FAIL'
$note = ''
$exit = 0
try {
    $layoutList = @(Get-LayoutList -Csv $Layouts)
    $realSec = Convert-TtlToSeconds -Ttl $RealTtl
    $shortSec = Convert-TtlToSeconds -Ttl $ShortTtl
    $repro = '-Rounds ' + $Rounds + ' -RealTtlRounds ' + $RealTtlRounds + ' -Layouts ' + $Layouts +
        ' -RealTtl ' + $RealTtl + ' -ShortTtl ' + $ShortTtl + ' -Port ' + $Port +
        ' -PieqiHome "' + $PieqiHome + '" -ExePath "' + $ExePath + '"'

    [void](New-Item -ItemType Directory -Path $EvidenceDir -Force)
    [void](New-Item -ItemType Directory -Path $PieqiHome -Force)
    if (-not (Test-Path -LiteralPath $ConfigPath -PathType Leaf)) {
        Copy-Item -LiteralPath (Join-Path $script:RepoDir 'config.example.yaml') -Destination $ConfigPath
    }

    # Preflight: tools, executable, config, and baseline captured before any round.
    $preflight = [pscustomobject]@{
        runId = $RunId; port = $Port; pieqiHome = $PieqiHome; configPath = $ConfigPath; exePath = $ExePath
        exeExists = (Test-Path -LiteralPath $ExePath -PathType Leaf)
        configExists = (Test-Path -LiteralPath $ConfigPath -PathType Leaf)
        srtWinExists = (Test-Path -LiteralPath $SrtWin -PathType Leaf)
        poolProbe = (Get-PoolRows).available
        baselineRootCount = $BaselineRootCount
    }
    $baseRoots = @((Get-PersistentRoots).roots)
    $baseWorktrees = @(Get-WorktreeList)
    $basePrivateRoots = @(Get-PrivateRootDirs)
    $preflight | Add-Member -NotePropertyName baselineRoots -NotePropertyValue $baseRoots
    $preflight | Add-Member -NotePropertyName baselineWorktrees -NotePropertyValue $baseWorktrees
    $preflight | Add-Member -NotePropertyName baselinePrivateRoots -NotePropertyValue $basePrivateRoots
    $preflight | Add-Member -NotePropertyName baselineRootsOk -NotePropertyValue ($baseRoots.Count -eq $BaselineRootCount)
    Write-JsonEvidence -Path (Join-Path $EvidenceDir 'preflight.json') -Value $preflight
    if (-not ($preflight.exeExists -and $preflight.configExists -and $preflight.srtWinExists -and $preflight.baselineRootsOk)) {
        $note = 'preflight failed: exe/config/srt-win/baseline roots not ready (see preflight.json)'
        Write-Kv 'PREFLIGHT' 'FAIL'
        Write-Report -Reproduce $repro -Cases $cases -Overall 'FAIL' -Note $note
        exit 2
    }
    Write-Kv 'PREFLIGHT' ('OK roots=' + $baseRoots.Count + ' evidence=' + $EvidenceDir)

    # Isolated instance: env overrides only, config.example.yaml default unchanged.
    $firstTtl = if ($RealTtlRounds -gt 0) { $RealTtl } else { $ShortTtl }
    [void](Start-Instance -Ttl $firstTtl)
    $ready = Wait-ServiceReady -TimeoutSec $RestartTimeoutSec
    if (-not $ready.ok) {
        $note = 'isolated instance did not become ready (see service.stdout.log / service.stderr.log)'
        Write-Report -Reproduce $repro -Cases $cases -Overall 'FAIL' -Note $note
        exit 2
    }

    for ($r = 1; $r -le $Rounds; $r++) {
        $ttl = if ($r -le $RealTtlRounds) { $RealTtl } else { $ShortTtl }
        $ttlSec = if ($r -le $RealTtlRounds) { $realSec } else { $shortSec }
        $tag = if ($r -le $RealTtlRounds) { 'real-' + $RealTtl } else { 'short-' + $ShortTtl }
        # The LAST layout's restart switches the isolated config to the next
        # round's TTL; earlier cases in this round keep the current TTL.
        $nextTtl = if ($r -lt $Rounds) { if (($r + 1) -le $RealTtlRounds) { $RealTtl } else { $ShortTtl } } else { $ttl }
        foreach ($layout in $layoutList) {
            $caseNextTtl = $ttl
            if ($r -lt $Rounds -and $layout -eq $layoutList[$layoutList.Count - 1]) { $caseNextTtl = $nextTtl }
            $beforeLines = @(Get-LogLines).Count
            $c = Test-Case -Round $r -Layout $layout -Ttl $ttl -TtlSec $ttlSec -TtlTag $tag `
                -NextTtl $caseNextTtl `
                -BaseRoots $baseRoots -BaseWorktrees $baseWorktrees -BasePrivateRoots $basePrivateRoots `
                -BeforeLogLines $beforeLines
            $cases += $c
            if ($StopOnFail -and $c.verdict -ne 'PASS') { break }
        }
        if ($StopOnFail -and @($cases | Where-Object { $_.verdict -ne 'PASS' }).Count -gt 0) { break }
    }
} catch {
    $note = 'runner error: ' + $_.Exception.Message
    Write-Kv 'RUNNER_ERROR' $note
    $exit = 2
}

if (Test-Path -LiteralPath $EvidenceDir -PathType Container) {
    try {
        Write-JsonEvidence -Path (Join-Path $EvidenceDir 'summary.json') -Value @{
            runId = $RunId; rounds = $Rounds; realTtlRounds = $RealTtlRounds; layouts = $Layouts
            realTtl = $RealTtl; shortTtl = $ShortTtl; port = $Port; cases = $cases; note = $note
        }
    } catch { Write-Kv 'SUMMARY_WRITE_ERROR' $_.Exception.Message }
}
if ($exit -eq 2 -and $cases.Count -eq 0) {
    try { Write-Report -Reproduce $repro -Cases $cases -Overall 'FAIL' -Note $note } catch { Write-Kv 'REPORT_ERROR' $_.Exception.Message }
    exit 2
}
$fails = @($cases | Where-Object { $_.verdict -ne 'PASS' }).Count
$overall = if ($exit -eq 2 -or $fails -gt 0 -or $cases.Count -lt ($Rounds * @(Get-LayoutList -Csv $Layouts).Count)) { 'FAIL' } else { 'PASS' }
try { Write-Report -Reproduce $repro -Cases $cases -Overall $overall -Note $note } catch { Write-Kv 'REPORT_ERROR' $_.Exception.Message }
Write-Kv 'OVERALL' $overall
Write-Kv 'REPORT' $ReportPath
Write-Kv 'EVIDENCE' $EvidenceDir
if ($exit -eq 2) { exit 2 }
if ($overall -ne 'PASS') { exit 1 }
exit 0
