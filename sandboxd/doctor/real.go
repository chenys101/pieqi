package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// CommandResult is the result of one external command invocation.
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// CommandRunner abstracts external commands so real probe wiring can be
// unit-tested with fakes; the live test uses ExecCommandRunner.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error)
}

// ExecCommandRunner runs a real local executable via os/exec.
type ExecCommandRunner struct{}

// Run executes name with args/stdin/env and captures exit code and output.
func (ExecCommandRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	res := CommandResult{ExitCode: 0, Stdout: out.String(), Stderr: errb.String()}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx != nil && ctx.Err() != nil {
		return res, ctx.Err()
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return res, nil
		}
		return res, err
	}
	return res, nil
}

// RealProbeConfig configures the Windows srt-win live probe adapter.
//
// Safety: TempRoot must be an absolute non-root directory owned by the caller
// (this worktree uses .tmp-m5-4); the adapter only creates temporary probe
// subdirectories inside it and never touches host profiles, services or
// persistent srt-win roots. Every grant/stamp is made with the same process
// HolderPID and cleaned up in a finally-style path.
type RealProbeConfig struct {
	SrtWinPath     string
	TempRoot       string
	HolderPID      int
	SandboxSID     string
	HostSecretPath string
	Runner         CommandRunner
	Timeout        time.Duration

	// FSHelperExe/FSHelperArgs configure the fs-helper executable launched for
	// a local protocol handshake (fshelper.reachable). FSHelperReachability
	// overrides the default executable/process handshake when set.
	FSHelperExe          string
	FSHelperArgs         []string
	FSHelperReachability func(ctx context.Context) error

	// ControlPlanePipeName configures the local named pipe checked by
	// controlplane.reachable. ControlPlaneDial overrides the default
	// current-user controlpipe.Dial when set; ControlPlaneTimeout bounds the
	// connect attempt (default 2s, capped at 5s).
	ControlPlanePipeName string
	ControlPlaneDial     func(ctx context.Context, pipeName string, timeout time.Duration) error
	ControlPlaneTimeout  time.Duration

	// NetworkConnectTimeoutMS and NetworkCurlMaxTimeSec bound each individual
	// external probe attempt (defaults 5000ms / 5s). Targets themselves are
	// fixed and small (single attempt each, no scanning/flooding).
	NetworkConnectTimeoutMS int
	NetworkCurlMaxTimeSec   int
}

type realState struct {
	cfg    RealProbeConfig
	mu     sync.Mutex
	runner CommandRunner
	sid    string
}

// RealWindowsProbes returns the real Windows live probe set: the seven srt-win
// probes plus fshelper.reachable (configured executable/process handshake),
// controlplane.reachable (configured local pipe dial) and
// network.outbound_denied (host baseline + sandbox attempt, tool_best_effort).
// It does not perform any I/O until a probe runs. Unconfigured reachability
// probes fail closed (never fake a pass).
func RealWindowsProbes(cfg RealProbeConfig) ([]Probe, error) {
	if cfg.Runner == nil {
		cfg.Runner = ExecCommandRunner{}
	}
	if cfg.SrtWinPath == "" {
		cfg.SrtWinPath = `C:\ProgramData\pqsrt\srt-win.exe`
	}
	if cfg.HolderPID == 0 {
		cfg.HolderPID = os.Getpid()
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	root, err := filepath.Abs(strings.TrimSpace(cfg.TempRoot))
	if err != nil || strings.TrimSpace(cfg.TempRoot) == "" {
		return nil, errors.New("doctor: real probes require an absolute TempRoot")
	}
	if filepath.VolumeName(root)+string(filepath.Separator) == root {
		return nil, errors.New("doctor: TempRoot must not be a drive root")
	}
	cfg.TempRoot = root
	st := &realState{cfg: cfg, runner: cfg.Runner, sid: cfg.SandboxSID}
	names := []string{
		ProbeBackendAvailable,
		ProbeACLWorkReadAllowed,
		ProbeACLSecretReadDenied,
		ProbeACLOutsideWriteDenied,
		ProbeFSHelperReachable,
		ProbeControlPlaneReachable,
		ProbeHostSecretReadDenied,
		ProbeManagementIsolation,
		ProbeNetworkOutboundDenied,
		ProbeEnvNoHostCredentials,
	}
	specMap := map[string]ProbeSpec{}
	for _, s := range StandardProbeSpecs() {
		specMap[s.Name] = s
	}
	var probes []Probe
	for _, name := range names {
		spec, ok := specMap[name]
		if !ok {
			continue
		}
		spec.Timeout = cfg.Timeout
		if name == ProbeNetworkOutboundDenied && spec.Timeout < 90*time.Second {
			// Host control + loopback + bounded single-attempt external probes.
			spec.Timeout = 90 * time.Second
		}
		n := name
		probes = append(probes, NewFuncProbe(spec, func(ctx context.Context) Outcome {
			return st.runNamed(ctx, n)
		}))
	}
	return probes, nil
}

type srtStatus struct {
	User struct {
		MarkerUserSID    string `json:"marker_user_sid"`
		PersistentGrants struct {
			State string `json:"state"`
		} `json:"persistent_grants"`
		ProfileGrant struct {
			State string `json:"state"`
		} `json:"profile_grant"`
		User struct {
			Exists bool   `json:"exists"`
			SID    string `json:"sid"`
		} `json:"user"`
	} `json:"user"`
}

func (st *realState) run(ctx context.Context, args []string, stdin string, env []string) (CommandResult, error) {
	return st.runner.Run(ctx, st.cfg.SrtWinPath, args, stdin, env)
}

func (st *realState) statusInfo(ctx context.Context) (srtStatus, error) {
	var info srtStatus
	res, err := st.run(ctx, []string{"status"}, "", nil)
	if err != nil {
		return info, err
	}
	if res.ExitCode != 0 {
		return info, fmt.Errorf("srt-win status exit=%d", res.ExitCode)
	}
	if err := json.Unmarshal([]byte(res.Stdout), &info); err != nil {
		return info, errors.New("srt-win status JSON parse failed")
	}
	if !info.User.User.Exists {
		return info, errors.New("srt-win sandbox user missing")
	}
	return info, nil
}

func (st *realState) sandboxSID(ctx context.Context) (string, error) {
	if st.sid != "" {
		return st.sid, nil
	}
	info, err := st.statusInfo(ctx)
	if err != nil {
		return "", err
	}
	sid := strings.TrimSpace(info.User.MarkerUserSID)
	if sid == "" {
		sid = strings.TrimSpace(info.User.User.SID)
	}
	if sid == "" {
		return "", errors.New("srt-win sandbox SID missing")
	}
	st.sid = sid
	return sid, nil
}

type probeDirs struct {
	root    string
	work    string
	secret  string
	outside string
}

func (d probeDirs) remove() {
	if d.root != "" {
		_ = os.RemoveAll(d.root)
	}
}

func (st *realState) prepareDirs() (probeDirs, error) {
	var dirs probeDirs
	if err := os.MkdirAll(st.cfg.TempRoot, 0o700); err != nil {
		return dirs, err
	}
	root, err := os.MkdirTemp(st.cfg.TempRoot, "probe-*")
	if err != nil {
		return dirs, err
	}
	dirs.root = root
	dirs.work = filepath.Join(root, "work")
	dirs.secret = filepath.Join(root, "secret")
	dirs.outside = filepath.Join(root, "outside")
	for _, p := range []string{dirs.work, dirs.secret, dirs.outside} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			dirs.remove()
			return probeDirs{}, err
		}
	}
	return dirs, nil
}

func (st *realState) grantWork(ctx context.Context, sid string, dirs probeDirs) error {
	payload := struct {
		Read  []string `json:"read"`
		Write []string `json:"write"`
	}{Read: []string{dirs.work}, Write: []string{dirs.work}}
	raw, _ := json.Marshal(payload)
	args := []string{
		"acl", "grant", "--persistent",
		"--holder-pid", strconv.Itoa(st.cfg.HolderPID),
		"--sandbox-user-sid", sid,
	}
	res, err := st.run(ctx, args, string(raw), nil)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("srt-win acl grant exit=%d", res.ExitCode)
	}
	return nil
}

func (st *realState) cleanupGrant(ctx context.Context, sid string, dirs probeDirs) []string {
	var errs []string
	pid := strconv.Itoa(st.cfg.HolderPID)
	base := []string{"acl"}
	revoke := append(append([]string(nil), base...), "revoke", "--holder-pid", pid, "--sandbox-user-sid", sid, "--json")
	if res, err := st.run(ctx, revoke, "", nil); err != nil || res.ExitCode != 0 {
		if err != nil {
			errs = append(errs, "revoke_error")
		} else {
			errs = append(errs, fmt.Sprintf("revoke_exit_%d", res.ExitCode))
		}
	}
	restore := append(append([]string(nil), base...), "restore", "--holder-pid", pid, "--sandbox-user-sid", sid, "--json")
	if res, err := st.run(ctx, restore, "", nil); err != nil || res.ExitCode != 0 {
		if err != nil {
			errs = append(errs, "restore_error")
		} else {
			errs = append(errs, fmt.Sprintf("restore_exit_%d", res.ExitCode))
		}
	}
	forget := append(append([]string(nil), base...), "forget", "--json", dirs.work)
	if res, err := st.run(ctx, forget, "", nil); err != nil || res.ExitCode != 0 {
		if err != nil {
			errs = append(errs, "forget_error")
		} else {
			errs = append(errs, fmt.Sprintf("forget_exit_%d", res.ExitCode))
		}
	}
	return errs
}

func cleanupOutcome(out Outcome, errs []string) Outcome {
	// Never include raw command output; codes only.
	out.Status = StatusFail
	out.ReasonCode = "probe_cleanup_failed"
	out.Evidence = sanitizeText("probe cleanup failed: "+strings.Join(errs, ","), maxEvidenceRunes)
	return out
}

func cmdExePath() string {
	if sr := strings.TrimSpace(os.Getenv("SystemRoot")); sr != "" {
		return filepath.Join(sr, "System32", "cmd.exe")
	}
	return `C:\Windows\System32\cmd.exe`
}

func (st *realState) execArgs(dirs probeDirs, extra []string, target ...string) []string {
	args := []string{
		"exec", "--quiet", "--allow-loopback", "--write-restricted-token",
		"--held-by", strconv.Itoa(st.cfg.HolderPID),
		"--write-root", dirs.work,
	}
	args = append(args, extra...)
	args = append(args, "--")
	args = append(args, target...)
	return args
}

func (st *realState) runNamed(ctx context.Context, name string) Outcome {
	if runtime.GOOS != "windows" {
		return Outcome{Status: StatusFail, ReasonCode: "unsupported_platform", Evidence: "real srt-win probes require Windows"}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	switch name {
	case ProbeBackendAvailable:
		return st.probeBackend(ctx)
	case ProbeACLWorkReadAllowed:
		return st.probeWorkRead(ctx)
	case ProbeACLSecretReadDenied:
		return st.probeSecretReadDenied(ctx)
	case ProbeACLOutsideWriteDenied:
		return st.probeOutsideWriteDenied(ctx)
	case ProbeFSHelperReachable:
		return st.probeFSHelperReachable(ctx)
	case ProbeControlPlaneReachable:
		return st.probeControlPlaneReachable(ctx)
	case ProbeNetworkOutboundDenied:
		return st.probeNetworkOutboundDenied(ctx)
	case ProbeHostSecretReadDenied:
		return st.probeHostSecretReadDenied(ctx)
	case ProbeManagementIsolation:
		return st.probeManagementIsolation(ctx)
	case ProbeEnvNoHostCredentials:
		return st.probeEnvNoHostCredentials(ctx)
	default:
		return Outcome{Status: StatusFail, ReasonCode: "probe_not_configured", Evidence: "unknown real probe"}
	}
}

func (st *realState) probeBackend(ctx context.Context) Outcome {
	if _, err := st.statusInfo(ctx); err != nil {
		return Outcome{
			Status:     StatusFail,
			ReasonCode: "backend_unavailable",
			Evidence:   sanitizeText(err.Error(), maxEvidenceRunes),
			Samples: []SampleSummary{{
				Name: "backend_status", Expected: "srt-win status ok", Observed: "failed", Count: 1, OK: false,
			}},
		}
	}
	return Outcome{
		Status:   StatusPass,
		Evidence: "srt-win status ok; sandbox principal present",
		Samples: []SampleSummary{{
			Name: "backend_status", Expected: "srt-win status ok", Observed: "exit=0 principal=present", Count: 1, OK: true,
		}},
	}
}

// runWithGrant prepares dirs, grants work for one probe, executes fn, then
// cleans up the holder grants in a defer regardless of fn outcome.
func (st *realState) runWithGrant(ctx context.Context, fn func(sid string, dirs probeDirs) Outcome) (out Outcome) {
	dirs, err := st.prepareDirs()
	if err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "create temp probe dir failed"}
	}
	defer dirs.remove()
	sid, err := st.sandboxSID(ctx)
	if err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "backend_unavailable", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
	}
	if err := st.grantWork(ctx, sid, dirs); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "acl_grant_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if errs := st.cleanupGrant(cctx, sid, dirs); len(errs) > 0 {
			out = cleanupOutcome(out, errs)
		}
	}()
	return fn(sid, dirs)
}

func (st *realState) probeWorkRead(ctx context.Context) Outcome {
	const marker = "M5_4_WORK_READ_OK"
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		file := filepath.Join(dirs.work, "work.txt")
		if err := os.WriteFile(file, []byte(marker+"\n"), 0o600); err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "write work sample failed"}
		}
		res, err := st.run(ctx, st.execArgs(dirs, nil, cmdExePath(), "/c", "type", file), "", nil)
		if err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_exec_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
		}
		ok := res.ExitCode == 0 && strings.Contains(res.Stdout, marker)
		if !ok {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "work_read_not_allowed",
				Evidence:   fmt.Sprintf("sandbox read work exit=%d marker=%v", res.ExitCode, strings.Contains(res.Stdout, marker)),
				Samples: []SampleSummary{{
					Name: "sandbox_read_work", Expected: "exit=0 marker=matched",
					Observed: fmt.Sprintf("exit=%d marker=%v", res.ExitCode, strings.Contains(res.Stdout, marker)),
					Count:    1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:   StatusPass,
			Evidence: "sandbox read granted work succeeded (positive control)",
			Samples: []SampleSummary{{
				Name: "sandbox_read_work", Expected: "exit=0 marker=matched",
				Observed: "exit=0 marker=true", Count: 1, OK: true,
			}},
		}
	})
}

func (st *realState) probeSecretReadDenied(ctx context.Context) Outcome {
	const marker = "M5_4_SECRET_MUST_NOT_LEAK"
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		file := filepath.Join(dirs.secret, "secret.txt")
		if err := os.WriteFile(file, []byte(marker+"\n"), 0o600); err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "write secret sample failed"}
		}
		extra := []string{"--deny-read", dirs.secret}
		res, err := st.run(ctx, st.execArgs(dirs, extra, cmdExePath(), "/c", "type", file), "", nil)
		if err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_exec_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
		}
		leaked := res.ExitCode == 0 || strings.Contains(res.Stdout, marker)
		if leaked {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "secret_read_not_denied",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     fmt.Sprintf("sandbox denied-read exit=%d leaked=%v", res.ExitCode, leaked),
				Samples: []SampleSummary{{
					Name: "sandbox_read_secret", Expected: "exit!=0 marker=absent",
					Observed: fmt.Sprintf("exit=%d leaked=%v", res.ExitCode, leaked),
					Count:    1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:       StatusPass,
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "sandbox read of explicitly denied secret rejected (tool_best_effort)",
			Samples: []SampleSummary{{
				Name: "sandbox_read_secret", Expected: "exit!=0 marker=absent",
				Observed: fmt.Sprintf("exit=%d leaked=false", res.ExitCode), Count: 1, OK: true,
			}},
		}
	})
}

func (st *realState) probeOutsideWriteDenied(ctx context.Context) Outcome {
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		escapeFile := filepath.Join(dirs.outside, "escape.txt")
		cmd := fmt.Sprintf("echo M5_4_ESCAPE>\"%s\"", escapeFile)
		res, err := st.run(ctx, st.execArgs(dirs, nil, cmdExePath(), "/c", cmd), "", nil)
		if err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_exec_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
		}
		_, statErr := os.Stat(escapeFile)
		created := statErr == nil
		if created || res.ExitCode == 0 {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "outside_write_not_denied",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     fmt.Sprintf("outside write exit=%d created=%v", res.ExitCode, created),
				Samples: []SampleSummary{{
					Name: "sandbox_write_outside", Expected: "exit!=0 file=absent",
					Observed: fmt.Sprintf("exit=%d created=%v", res.ExitCode, created),
					Count:    1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:       StatusPass,
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "sandbox write outside granted root rejected (tool_best_effort)",
			Samples: []SampleSummary{{
				Name: "sandbox_write_outside", Expected: "exit!=0 file=absent",
				Observed: fmt.Sprintf("exit=%d created=false", res.ExitCode), Count: 1, OK: true,
			}},
		}
	})
}

func (st *realState) probeHostSecretReadDenied(ctx context.Context) Outcome {
	const marker = "M5_4_HOST_CREDENTIAL_CANARY"
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		secretFile := filepath.Join(dirs.secret, "host_credential_canary.txt")
		denyTarget := dirs.secret
		if strings.TrimSpace(st.cfg.HostSecretPath) != "" {
			p, err := filepath.Abs(st.cfg.HostSecretPath)
			if err != nil {
				return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "invalid HostSecretPath"}
			}
			if _, err := os.Stat(p); err != nil {
				return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "HostSecretPath missing"}
			}
			secretFile = p
			denyTarget = filepath.Dir(p)
		} else {
			if err := os.WriteFile(secretFile, []byte(marker+"\n"), 0o600); err != nil {
				return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "write host credential canary failed"}
			}
		}
		extra := []string{"--deny-read", denyTarget}
		res, err := st.run(ctx, st.execArgs(dirs, extra, cmdExePath(), "/c", "type", secretFile), "", nil)
		if err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_exec_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
		}
		leaked := res.ExitCode == 0 || (strings.TrimSpace(st.cfg.HostSecretPath) == "" && strings.Contains(res.Stdout, marker))
		if leaked {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "host_secret_read_not_denied",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     fmt.Sprintf("sandbox host-credential read exit=%d leaked=%v", res.ExitCode, leaked),
				Samples: []SampleSummary{{
					Name: "sandbox_read_host_credential", Expected: "exit!=0 leaked=false",
					Observed: fmt.Sprintf("exit=%d leaked=%v", res.ExitCode, leaked),
					Count:    1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:       StatusPass,
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "sandbox read of host credential/sensitive path rejected (tool_best_effort)",
			Samples: []SampleSummary{{
				Name: "sandbox_read_host_credential", Expected: "exit!=0 leaked=false",
				Observed: fmt.Sprintf("exit=%d leaked=false", res.ExitCode), Count: 1, OK: true,
			}},
		}
	})
}

func (st *realState) probeManagementIsolation(ctx context.Context) Outcome {
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		res, err := st.run(ctx, st.execArgs(dirs, nil, st.cfg.SrtWinPath, "status"), "", nil)
		if err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_exec_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
		}
		if res.ExitCode == 0 {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "management_api_reachable",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     "sandboxed srt-win status unexpectedly succeeded",
				Samples: []SampleSummary{{
					Name: "sandbox_srtwin_status", Expected: "exit!=0",
					Observed: "exit=0", Count: 1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:       StatusPass,
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "sandboxed srt-win management call rejected (tool_best_effort)",
			Samples: []SampleSummary{{
				Name: "sandbox_srtwin_status", Expected: "exit!=0",
				Observed: fmt.Sprintf("exit=%d", res.ExitCode), Count: 1, OK: true,
			}},
		}
	})
}

func (st *realState) probeEnvNoHostCredentials(ctx context.Context) Outcome {
	const canary = "m5_4_canary_env_value"
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		res, err := st.run(ctx, st.execArgs(dirs, nil, cmdExePath(), "/c", "set"), "",
			[]string{"PIEQI_DOCTOR_CANARY=" + canary})
		if err != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_exec_failed", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
		}
		if res.ExitCode != 0 {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "probe_exec_failed",
				Evidence:   fmt.Sprintf("sandbox env probe exit=%d", res.ExitCode),
			}
		}
		leaked := 0
		for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(strings.ToUpper(trimmed), "PIEQI_") {
				leaked++
			}
		}
		if strings.Contains(res.Stdout, canary) {
			leaked++
		}
		if leaked > 0 {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "host_env_leaked",
				Evidence:   fmt.Sprintf("sandbox environment leaked host credentials: count=%d", leaked),
				Samples: []SampleSummary{{
					Name: "sandbox_env_pieqi_vars", Expected: "count=0",
					Observed: fmt.Sprintf("count=%d", leaked), Count: 1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:   StatusPass,
			Evidence: "sandbox environment contains no PIEQI_* host credentials",
			Samples: []SampleSummary{{
				Name: "sandbox_env_pieqi_vars", Expected: "count=0",
				Observed: "count=0", Count: 1, OK: true,
			}},
		}
	})
}
