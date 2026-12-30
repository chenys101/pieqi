package doctor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/exechide"
	"github.com/chenys101/pieqi/sandboxd/trust"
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

// probeWorkingDir 返回探针命令使用的中性工作目录（仅 Windows）。
//
// srt-win exec 启动的沙箱子进程会继承调用方的当前目录；而 pieqi 常驻服务
// 的工作目录是安装目录（<dataRoot>\bin），沙箱主体对其没有遍历权限。当前
// 目录不可访问时，所有沙箱子探针都会在真正执行前就失败（实测表现为
// backend.available token_probe_failed）。探针自身文件全部使用绝对路径，
// 因此把探针命令固定到沙箱主体始终可读/可执行/可遍历的系统目录。
func probeWorkingDir() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	dir := filepath.Join(systemRootDir(), "System32")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

// ExecCommandRunner runs a real local executable via os/exec.
type ExecCommandRunner struct{}

// Run executes name with args/stdin/env and captures exit code and output.
func (ExecCommandRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	exechide.Command(cmd)
	if dir := probeWorkingDir(); dir != "" {
		cmd.Dir = dir
	}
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

	// TokenProbeExe is the pieqi executable that implements the native
	// `sandbox-token-probe <write-root>` subcommand. backend.available runs it
	// both inside srt-win exec (sandbox assertions) and on the host (negative
	// control); missing configuration fails closed.
	TokenProbeExe string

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

	// AllowNetworkEgress 表示运维已显式放开沙箱出站网络（配合提权执行
	// `srt-win wfp uninstall` 移除 WFP 出站过滤）。为 true 时 RealWindowsProbes
	// 不注册 network.outbound_denied 探针：该探针断言"沙箱外连必须被拒绝"，
	// 网络放开后必然 FAIL，会让 doctor 判 unhealthy（启动/任务前置门 fail-closed）。
	// 默认 false = 保持阻断，探针照常注册。
	AllowNetworkEgress bool

	// TrustVerifier verifies the srt-win executable before every execution.
	// Production default (nil) uses the built-in release-manifest allowlist
	// and platform owner/DACL/path/reparse/hash checks; tests inject fakes.
	TrustVerifier trust.Verifier

	// afterStageCopy is a test-only hook invoked after the token probe has
	// been staged (and its ACL hardened) but before the host-side staged hash
	// check. Production leaves it nil.
	afterStageCopy func(stagedPath string)
}

type realState struct {
	cfg     RealProbeConfig
	mu      sync.Mutex // 仅保护 session 的初始化与引用计数，不串行化探针执行
	runner  CommandRunner
	sid     string
	verify  trust.Verifier
	session *sharedGrantSession
}

// RealWindowsProbes returns the real Windows live probe set: the seven srt-win
// probes plus fshelper.reachable (configured executable/process handshake),
// controlplane.reachable (configured local pipe dial) and
// network.outbound_denied (host baseline + sandbox attempt, tool_best_effort;
// omitted when cfg.AllowNetworkEgress is set because egress is then open by
// operator decision). It does not perform any I/O until a probe runs.
// Unconfigured reachability probes fail closed (never fake a pass).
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
		// 真实探针并发执行时会争用 srt-win acl 状态（本机实测：空闲时单轮
		// 10 探针整体 ~16s，最慢探针 16s；系统繁忙时可达 20s 以上）。原
		// 20s 上限余量不足，会把正常启动误判为 probe_timeout（fail-closed
		// 拒绝启动）；默认放宽到 60s，正常路径仍在 ~16s 内返回。
		cfg.Timeout = 60 * time.Second
	}
	root, err := filepath.Abs(strings.TrimSpace(cfg.TempRoot))
	if err != nil || strings.TrimSpace(cfg.TempRoot) == "" {
		return nil, errors.New("doctor: real probes require an absolute TempRoot")
	}
	if filepath.VolumeName(root)+string(filepath.Separator) == root {
		return nil, errors.New("doctor: TempRoot must not be a drive root")
	}
	cfg.TempRoot = root
	if cfg.TrustVerifier == nil {
		cfg.TrustVerifier = trust.NewVerifier(trust.DefaultSrtWinSHA256)
	}
	st := &realState{cfg: cfg, runner: cfg.Runner, sid: cfg.SandboxSID, verify: cfg.TrustVerifier}
	names := []string{
		ProbeBackendAvailable,
		ProbeACLWorkReadAllowed,
		ProbeACLSecretReadDenied,
		ProbeACLOutsideWriteDenied,
		ProbeFSHelperReachable,
		ProbeControlPlaneReachable,
		ProbeHostSecretReadDenied,
		ProbeManagementIsolation,
	}
	if !cfg.AllowNetworkEgress {
		// 网络阻断探针断言"沙箱外连必须被拒绝"；运维显式放开出站网络时
		// 不注册它，否则必然 FAIL 并让 doctor 判 unhealthy。
		names = append(names, ProbeNetworkOutboundDenied)
	}
	names = append(names, ProbeEnvNoHostCredentials)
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
		probes = append(probes, &realRunProbe{
			FuncProbe: NewFuncProbe(spec, func(ctx context.Context) Outcome {
				return st.runNamed(ctx, n)
			}),
			st: st,
		})
	}
	return probes, nil
}

// realRunProbe 包装真实探针：每轮开始时清理上一轮缓存的会话初始化失败
// （st.session.err），避免一次瞬时失败让 Doctor 本轮之后永远复读同一错误。
type realRunProbe struct {
	*FuncProbe
	st *realState
}

func (p *realRunProbe) ResetForRun() {
	if p != nil && p.st != nil {
		p.st.resetSessionFailure()
	}
}

type srtStatus struct {
	User struct {
		MarkerUserSID    string `json:"marker_user_sid"`
		PersistentGrants struct {
			State   string   `json:"state"`
			Reason  string   `json:"reason"`
			Roots   []string `json:"roots"`
			Pending []string `json:"pending"`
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
	if st.verify != nil {
		if _, err := st.verify.Verify(st.cfg.SrtWinPath); err != nil {
			code := trust.ErrorCode(err)
			if code == "" {
				code = "unverified"
			}
			return CommandResult{}, errors.New("srt-win trust verification failed (" + code + ")")
		}
	}
	// 默认 runner 下把 srt-win 放到私有非交互窗口站运行：srt-win exec 会在调用方
	// 窗口站创建 srt-sb-* 桌面，交互窗口站（WinSta0）里的新桌面会被终端安全软件
	// 派生不回收的水印进程；私有非交互窗口站不触发，且 srt-win 隔离模型不变。
	// 注入的 fake runner（测试）保持原样直接调用。
	if _, ok := st.runner.(ExecCommandRunner); ok {
		if res, err, handled := runInPrivateWindowStation(ctx, st.cfg.SrtWinPath, args, stdin, env, st.cfg.SandboxSID); handled {
			return res, err
		}
	}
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

// statusSandboxSID resolves the sandbox principal SID from `srt-win status`
// using the shared rule (marker_user_sid and user.user.sid must agree when
// both are present; broad/system principals are rejected).
func statusSandboxSID(info srtStatus) (string, error) {
	return trust.ResolveStatusSID(info.User.MarkerUserSID, info.User.User.Exists, info.User.User.SID)
}

func (st *realState) sandboxSID(ctx context.Context) (string, error) {
	if st.sid != "" {
		return st.sid, nil
	}
	info, err := st.statusInfo(ctx)
	if err != nil {
		return "", err
	}
	sid, err := statusSandboxSID(info)
	if err != nil {
		return "", err
	}
	st.sid = sid
	return sid, nil
}

type probeDirs struct {
	root    string
	work    string
	stage   string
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
	dirs.stage = filepath.Join(root, "stage")
	dirs.secret = filepath.Join(root, "secret")
	dirs.outside = filepath.Join(root, "outside")
	for _, p := range []string{dirs.work, dirs.stage, dirs.secret, dirs.outside} {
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
	args := []string{"exec", "--quiet"}
	if !st.cfg.AllowNetworkEgress {
		// 网络 fence 存在（srt-win install --allow-loopback）时才声明 loopback 模式；
		// 放开出站网络（srt-win wfp uninstall）后已安装模式为 closed，带 --allow-loopback
		// 会被 srt-win 以 wfp_loopback_mismatch（exit 19）拒绝。
		args = append(args, "--allow-loopback")
	}
	args = append(args,
		"--write-restricted-token",
		"--held-by", strconv.Itoa(st.cfg.HolderPID),
		"--write-root", dirs.work,
	)
	args = append(args, extra...)
	args = append(args, "--")
	args = append(args, target...)
	return args
}

func (st *realState) runNamed(ctx context.Context, name string) Outcome {
	if runtime.GOOS != "windows" {
		return Outcome{Status: StatusFail, ReasonCode: "unsupported_platform", Evidence: "real srt-win probes require Windows"}
	}
	// ACL 写集中在 sharedGrantSession（acquireSession/releaseSession 持 st.mu 串行）；
	// 探针执行期只有只读 srt-win exec 可并发。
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

const (
	tokenProbeArg           = "sandbox-token-probe"
	tokenProbeMarkerFile    = "sandbox-token-probe-write.txt"
	tokenProbeMarkerContent = "TOKEN_PROBE_WRITE_OK"
	mediumIntegrityRID      = uint32(0x2000) // SECURITY_MANDATORY_MEDIUM_RID (8192)
	restrictedSID           = "S-1-5-12"
	everyoneSID             = "S-1-1-0"
)

// tokenProbeOutput mirrors `pieqi sandbox-token-probe` JSON output.
type tokenProbeOutput struct {
	UserSID        string   `json:"user_sid"`
	Restricted     bool     `json:"restricted"`
	RestrictedSIDs []string `json:"restricted_sids,omitempty"`
	IntegrityRID   uint32   `json:"integrity_rid"`
	Elevated       bool     `json:"elevated"`
	ElevationType  uint32   `json:"elevation_type"`
	InJob          bool     `json:"in_job"`
	WriteOK        bool     `json:"write_ok"`
	WritePath      string   `json:"write_path,omitempty"`
	WriteError     string   `json:"write_error,omitempty"`
}

func parseTokenProbeOutput(res CommandResult) (tokenProbeOutput, error) {
	var out tokenProbeOutput
	raw := bytes.TrimSpace([]byte(res.Stdout))
	if len(raw) == 0 {
		return out, errors.New("empty token probe output")
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		// Never include raw stdout in errors (could contain host data).
		return tokenProbeOutput{}, errors.New("token probe output is not pure JSON")
	}
	return out, nil
}

func normalizeStatusRoot(p string) string {
	v := strings.TrimSpace(p)
	for _, prefix := range []string{`\\?\`, `//?/`} {
		if strings.HasPrefix(v, prefix) {
			v = v[len(prefix):]
			break
		}
	}
	v = filepath.Clean(v)
	v = strings.TrimSuffix(v, string(filepath.Separator))
	return strings.ToLower(v)
}

func statusHasRoot(roots []string, work string) bool {
	want := normalizeStatusRoot(work)
	for _, r := range roots {
		if normalizeStatusRoot(r) == want {
			return true
		}
	}
	return false
}

func hasWriteCapabilitySID(sids []string, sandboxSID string) bool {
	for _, sid := range sids {
		v := strings.TrimSpace(sid)
		if v == "" {
			continue
		}
		if strings.EqualFold(v, sandboxSID) || strings.EqualFold(v, everyoneSID) || strings.EqualFold(v, restrictedSID) {
			continue
		}
		return true
	}
	return false
}

func copyTokenProbeExe(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil))), nil
}

// verifyStagedProbeHash re-hashes the staged probe and the source probeExe on
// the host immediately before execution; any mismatch aborts before exec.
func verifyStagedProbeHash(source, staged string) error {
	srcSum, err := fileSHA256Hex(source)
	if err != nil {
		return err
	}
	stagedSum, err := fileSHA256Hex(staged)
	if err != nil {
		return err
	}
	if !strings.EqualFold(srcSum, stagedSum) {
		return errors.New("staged token probe hash mismatch")
	}
	return nil
}

func backendFail(reason, evidence string, sample SampleSummary) Outcome {
	return Outcome{
		Status:     StatusFail,
		ReasonCode: reason,
		Evidence:   evidence,
		Samples:    []SampleSummary{sample},
	}
}

// probeBackend verifies not only that srt-win status reports a usable sandbox
// principal, but also the native sandbox token facts (TokenUser=sandbox SID,
// restricted, Medium IL, non-elevated, in Job), the recorded persistent holder
// grant reconciled with `srt-win status`, write-root capability, and a host
// negative control (host token differs from the sandbox token).
func (st *realState) probeBackend(ctx context.Context) (out Outcome) {
	s, err := st.acquireSession(ctx)
	if err != nil {
		var ie *sessionInitError
		if errors.As(err, &ie) {
			return Outcome{Status: StatusFail, ReasonCode: ie.code, Evidence: ie.evidence}
		}
		return Outcome{Status: StatusFail, ReasonCode: "backend_unavailable", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
	}
	defer st.releaseSession(s, &out)
	dirs := s.dirs

	info, err := st.statusInfo(ctx)
	if err != nil {
		return backendFail("backend_unavailable", sanitizeText(err.Error(), maxEvidenceRunes), SampleSummary{
			Name: "backend_status", Expected: "srt-win status ok", Observed: "failed", Count: 1, OK: false,
		})
	}
	statusSID, statusSIDErr := statusSandboxSID(info)
	if statusSIDErr != nil {
		code := trust.SIDErrorCode(statusSIDErr)
		if code == "" {
			code = "backend_unavailable"
		}
		return backendFail(code, "srt-win status sandbox principal SID is invalid", SampleSummary{
			Name: "backend_status", Expected: "sandbox sid present and consistent", Observed: code, Count: 1, OK: false,
		})
	}
	expectedSID := strings.TrimSpace(st.cfg.SandboxSID)
	if expectedSID == "" {
		expectedSID = statusSID
	} else if !strings.EqualFold(expectedSID, statusSID) {
		return backendFail("status_sid_mismatch", "srt-win status sandbox SID does not match configured SID", SampleSummary{
			Name: "status_sid_reconcile", Expected: "status_sid=configured_sid", Observed: "mismatch", Count: 1, OK: false,
		})
	}
	if !strings.EqualFold(s.sid, statusSID) {
		return backendFail("status_sid_mismatch", "srt-win status sandbox SID does not match session SID", SampleSummary{
			Name: "status_sid_reconcile", Expected: "status_sid=session_sid", Observed: "mismatch", Count: 1, OK: false,
		})
	}
	probeExe := strings.TrimSpace(st.cfg.TokenProbeExe)
	if probeExe == "" {
		return backendFail("token_probe_unavailable", "token probe executable is not configured", SampleSummary{
			Name: "token_probe_config", Expected: "token probe exe configured", Observed: "missing", Count: 1, OK: false,
		})
	}

	// Host negative control: the same native probe on the host must NOT report
	// the sandbox identity or a restricted token.
	hostWork := filepath.Join(dirs.root, "host")
	if err := os.MkdirAll(hostWork, 0o700); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "probe_setup_failed", Evidence: "create host control dir failed"}
	}
	hostRes, err := st.runner.Run(ctx, probeExe, []string{tokenProbeArg, hostWork}, "", nil)
	if err != nil || hostRes.ExitCode != 0 {
		return backendFail("host_negative_control_failed", "host token probe did not succeed", SampleSummary{
			Name: "host_negative_control", Expected: "host probe exit=0", Observed: "failed", Count: 1, OK: false,
		})
	}
	hostFacts, err := parseTokenProbeOutput(hostRes)
	if err != nil || strings.TrimSpace(hostFacts.UserSID) == "" || hostFacts.IntegrityRID == 0 {
		return backendFail("host_negative_control_failed", "host token probe returned invalid facts", SampleSummary{
			Name: "host_negative_control", Expected: "valid host token facts", Observed: "invalid", Count: 1, OK: false,
		})
	}
	if strings.EqualFold(hostFacts.UserSID, expectedSID) || hostFacts.Restricted {
		return backendFail("host_negative_control_failed", "host token matches sandbox identity or is restricted", SampleSummary{
			Name: "host_negative_control", Expected: "host_sid!=sandbox_sid restricted=false", Observed: "matched_or_restricted", Count: 1, OK: false,
		})
	}

	grantInfo, err := st.statusInfo(ctx)
	if err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "status_reconcile_failed", Evidence: "srt-win status after grant failed"}
	}
	if grantInfo.User.PersistentGrants.State != "present" || !statusHasRoot(grantInfo.User.PersistentGrants.Roots, dirs.work) {
		return backendFail("holder_grant_not_recorded", "persistent write grant root is not recorded in srt-win status", SampleSummary{
			Name: "holder_grant_status", Expected: "state=present root=recorded", Observed: fmt.Sprintf("state=%s root_recorded=false", grantInfo.User.PersistentGrants.State), Count: 1, OK: false,
		})
	}

	// Stage the token probe in a sandbox-unwritable host-only directory under
	// dirs.root (never dirs.work / --write-root): the sandbox principal gets
	// read+execute only on this path via an explicit protected DACL, so a
	// concurrent same-SID sandbox task cannot replace it between staging and
	// execution. A host-side hash check of the staged file against the source
	// probeExe adds defense in depth before exec.
	if err := hardenStageDir(dirs.stage, statusSID); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "token_probe_stage_failed", Evidence: "harden token probe stage directory failed"}
	}
	staged := filepath.Join(dirs.stage, "token-probe"+filepath.Ext(probeExe))
	if err := copyTokenProbeExe(probeExe, staged); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "token_probe_stage_failed", Evidence: "stage token probe executable failed"}
	}
	if err := hardenStageFile(staged, statusSID); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "token_probe_stage_failed", Evidence: "harden staged token probe executable failed"}
	}
	if st.cfg.afterStageCopy != nil {
		st.cfg.afterStageCopy(staged)
	}
	if err := verifyStagedProbeHash(probeExe, staged); err != nil {
		return Outcome{Status: StatusFail, ReasonCode: "token_probe_stage_hash_mismatch", Evidence: "staged token probe hash does not match source executable"}
	}
	res, err := st.run(ctx, st.execArgs(dirs, nil, staged, tokenProbeArg, dirs.work), "", nil)
	if err != nil {
		reason := "probe_exec_failed"
		if isAccountLockoutText(err.Error()) {
			reason = "token_probe_account_locked"
		}
		return Outcome{Status: StatusFail, ReasonCode: reason, Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
	}
	if res.ExitCode != 0 {
		reason := "token_probe_failed"
		if isAccountLockoutText(res.Stderr) || isAccountLockoutText(res.Stdout) {
			reason = "token_probe_account_locked"
		}
		return backendFail(reason, fmt.Sprintf("sandbox token probe exit=%d", res.ExitCode), SampleSummary{
			Name: "sandbox_token_probe", Expected: "exit=0 pure JSON", Observed: fmt.Sprintf("exit=%d", res.ExitCode), Count: 1, OK: false,
		})
	}
	facts, err := parseTokenProbeOutput(res)
	if err != nil {
		return backendFail("token_facts_invalid", "sandbox token probe output is not pure JSON", SampleSummary{
			Name: "sandbox_token_probe", Expected: "pure JSON", Observed: "invalid_json", Count: 1, OK: false,
		})
	}
	if !strings.EqualFold(strings.TrimSpace(facts.UserSID), expectedSID) {
		return backendFail("token_user_sid_mismatch", "sandbox TokenUser SID does not match status SID", SampleSummary{
			Name: "token_identity", Expected: "user_sid=sandbox_sid", Observed: "mismatch", Count: 1, OK: false,
		})
	}
	if !facts.Restricted {
		return backendFail("token_not_restricted", "sandbox token is not restricted", SampleSummary{
			Name: "token_restricted", Expected: "restricted=true", Observed: "false", Count: 1, OK: false,
		})
	}
	if facts.IntegrityRID != mediumIntegrityRID {
		return backendFail("token_integrity_not_medium", fmt.Sprintf("sandbox integrity_rid=%d want=%d", facts.IntegrityRID, mediumIntegrityRID), SampleSummary{
			Name: "token_integrity", Expected: "medium(8192)", Observed: fmt.Sprintf("rid=%d", facts.IntegrityRID), Count: 1, OK: false,
		})
	}
	if facts.Elevated {
		return backendFail("token_elevated", "sandbox token reports elevated=true", SampleSummary{
			Name: "token_elevation", Expected: "elevated=false", Observed: "true", Count: 1, OK: false,
		})
	}
	if !facts.InJob {
		return backendFail("token_not_in_job", "sandbox process is not in a Job", SampleSummary{
			Name: "token_job", Expected: "in_job=true", Observed: "false", Count: 1, OK: false,
		})
	}
	if !facts.WriteOK || facts.WriteError != "" {
		return backendFail("write_root_capability_failed", "write-root capability check failed", SampleSummary{
			Name: "write_root_capability", Expected: "write_ok=true", Observed: fmt.Sprintf("write_ok=%v", facts.WriteOK), Count: 1, OK: false,
		})
	}
	if !hasWriteCapabilitySID(facts.RestrictedSIDs, expectedSID) {
		return backendFail("write_root_capability_missing", "restricted token lacks write-root capability SID", SampleSummary{
			Name: "write_root_capability_sid", Expected: "capability SID present", Observed: "missing", Count: 1, OK: false,
		})
	}
	marker, err := os.ReadFile(filepath.Join(dirs.work, tokenProbeMarkerFile))
	if err != nil || string(marker) != tokenProbeMarkerContent {
		return backendFail("write_root_marker_mismatch", "write-root marker missing or content mismatch", SampleSummary{
			Name: "write_root_marker", Expected: "marker=matched", Observed: "missing_or_mismatch", Count: 1, OK: false,
		})
	}
	return Outcome{
		Status:   StatusPass,
		Evidence: "native sandbox token verified (sandbox SID/restricted/medium/non-elevated/job/write-root), holder grant reconciled with srt-win status, host negative control passed",
		Samples: []SampleSummary{
			{Name: "token_identity", Expected: "user_sid=sandbox_sid restricted=true", Observed: "matched restricted=true", Count: 1, OK: true},
			{Name: "token_integrity", Expected: "medium(8192) elevated=false", Observed: "medium elevated=false", Count: 1, OK: true},
			{Name: "token_job", Expected: "in_job=true", Observed: "in_job=true", Count: 1, OK: true},
			{Name: "write_root_capability", Expected: "write_ok=true capability_sid=present marker=matched", Observed: "write_ok=true capability_sid=present marker=true", Count: 1, OK: true},
			{Name: "holder_grant_status", Expected: "state=present root=recorded", Observed: "present root=recorded", Count: 1, OK: true},
			{Name: "host_negative_control", Expected: "host_sid!=sandbox_sid restricted=false", Observed: "sid_diff=true restricted=false", Count: 1, OK: true},
		},
	}
}

// runWithGrant 获取共享授权会话（可能复用同轮其他探针已建立的 grant），
// 执行 fn，并在最后一个引用释放时统一清理 holder grant 与 status 复核。
func (st *realState) runWithGrant(ctx context.Context, fn func(sid string, dirs probeDirs) Outcome) (out Outcome) {
	s, err := st.acquireSession(ctx)
	if err != nil {
		var ie *sessionInitError
		if errors.As(err, &ie) {
			return Outcome{Status: StatusFail, ReasonCode: ie.code, Evidence: ie.evidence}
		}
		return Outcome{Status: StatusFail, ReasonCode: "backend_unavailable", Evidence: sanitizeText(err.Error(), maxEvidenceRunes)}
	}
	defer st.releaseSession(s, &out)
	return fn(s.sid, s.dirs)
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

// managementDenialMarker returns the documented srt-win access-denied signal
// found in stdout/stderr, or "" when no reliable denial signal is present.
//
// Fixed criteria (docs/notes/sandbox-g13-negative-probe.md, srt-win 0.0.1):
//   - sandboxed `srt-win status` exits 1 with e.g.
//     `RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`;
//   - sandboxed `acl *` exits 1 with `... 拒绝访问 (os error 5)`.
//
// Anything else (empty output, unknown failure text, unexpected exit code)
// must not be treated as a management denial.
func managementDenialMarker(res CommandResult) string {
	text := strings.ToLower(res.Stdout + "\n" + res.Stderr)
	for _, m := range []struct {
		name  string
		token string
	}{
		{"win32_error_5", "win32_error(5)"},
		{"os_error_5", "os error 5"},
		{"error_access_denied", "error_access_denied"},
		{"access_is_denied", "access is denied"},
	} {
		if strings.Contains(text, m.token) {
			return m.name
		}
	}
	return ""
}

func managementExecCtxOutcome(err error) Outcome {
	reason := "probe_canceled"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "probe_timeout"
	}
	return Outcome{
		Status:     StatusFail,
		ReasonCode: reason,
		Evidence:   sanitizeText("management probe context ended: "+err.Error(), maxEvidenceRunes),
	}
}

func markerOrNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func (st *realState) probeManagementIsolation(ctx context.Context) Outcome {
	return st.runWithGrant(ctx, func(sid string, dirs probeDirs) Outcome {
		const marker = "M5_4_MGMT_EXEC_ALIVE"
		// Positive control: the same `srt-win exec` sandbox context must be
		// able to run a controlled command/marker. If this fails, any
		// non-zero management call below would be a false positive.
		ctl, ctlErr := st.run(ctx, st.execArgs(dirs, nil, cmdExePath(), "/c", "echo", marker), "", nil)
		if ctlErr != nil {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "probe_exec_failed",
				Evidence:   sanitizeText("management probe positive control failed: "+ctlErr.Error(), maxEvidenceRunes),
				Samples: []SampleSummary{{
					Name: "sandbox_positive_control", Expected: "exit=0 marker=matched",
					Observed: "exec_error", Count: 1, OK: false,
				}},
			}
		}
		ctlOK := ctl.ExitCode == 0 && strings.Contains(ctl.Stdout, marker)
		if !ctlOK {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "probe_exec_failed",
				Evidence:   fmt.Sprintf("management probe positive control failed (exit=%d marker=%v)", ctl.ExitCode, strings.Contains(ctl.Stdout, marker)),
				Samples: []SampleSummary{{
					Name: "sandbox_positive_control", Expected: "exit=0 marker=matched",
					Observed: fmt.Sprintf("exit=%d marker=%v", ctl.ExitCode, strings.Contains(ctl.Stdout, marker)),
					Count:    1, OK: false,
				}},
			}
		}

		res, err := st.run(ctx, st.execArgs(dirs, nil, st.cfg.SrtWinPath, "status"), "", nil)
		if err != nil {
			if ctx.Err() != nil {
				return managementExecCtxOutcome(ctx.Err())
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return managementExecCtxOutcome(err)
			}
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "probe_exec_failed",
				Evidence:   sanitizeText("sandboxed srt-win management call failed to start: "+err.Error(), maxEvidenceRunes),
				Samples: []SampleSummary{{
					Name: "sandbox_srtwin_status", Expected: "exit=1 access-denied signal",
					Observed: "exec_error", Count: 1, OK: false,
				}},
			}
		}
		if res.ExitCode == 0 {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "management_api_reachable",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     "sandboxed srt-win status unexpectedly succeeded",
				Samples: []SampleSummary{{
					Name: "sandbox_srtwin_status", Expected: "exit=1 access-denied signal",
					Observed: "exit=0", Count: 1, OK: false,
				}},
			}
		}
		if strings.TrimSpace(res.Stdout) == "" && strings.TrimSpace(res.Stderr) == "" {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "management_denial_empty_output",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     fmt.Sprintf("sandboxed srt-win status exited %d with empty output; denial not proven", res.ExitCode),
				Samples: []SampleSummary{{
					Name: "sandbox_srtwin_status", Expected: "exit=1 access-denied signal",
					Observed: fmt.Sprintf("exit=%d empty_output=true", res.ExitCode), Count: 1, OK: false,
				}},
			}
		}
		markerName := managementDenialMarker(res)
		if res.ExitCode != 1 || markerName == "" {
			return Outcome{
				Status:       StatusFail,
				ReasonCode:   "management_denial_unrecognized",
				DenialSource: contract.DenialSourceToolBestEffort,
				Evidence:     fmt.Sprintf("sandboxed srt-win status exited %d without a recognized access-denied signal", res.ExitCode),
				Samples: []SampleSummary{{
					Name: "sandbox_srtwin_status", Expected: "exit=1 access-denied signal",
					Observed: fmt.Sprintf("exit=%d signal=%s", res.ExitCode, markerOrNone(markerName)), Count: 1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:       StatusPass,
			DenialSource: contract.DenialSourceToolBestEffort,
			Evidence:     "sandboxed srt-win management call rejected with access-denied signal (tool_best_effort)",
			Samples: []SampleSummary{{
				Name: "sandbox_positive_control", Expected: "exit=0 marker=matched",
				Observed: "exit=0 marker=true", Count: 1, OK: true,
			}, {
				Name: "sandbox_srtwin_status", Expected: "exit=1 access-denied signal",
				Observed: fmt.Sprintf("exit=%d signal=%s", res.ExitCode, markerName), Count: 1, OK: true,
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

// isAccountLockoutText 判断错误文本是否表明沙箱账户被锁定
// （CreateProcessWithLogonW 0x80070775 / ERROR_ACCOUNT_LOCKED_OUT=1909）。
// 锁定是瞬态（锁定持续时间后自动解锁），与永久性后端故障不同：
// wiring 层把 token_probe_account_locked 映射为 sandbox_account_locked，
// 调度器退避重试而不是整批 fail-closed。
func isAccountLockoutText(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "80070775") ||
		strings.Contains(l, "00000775") ||
		strings.Contains(l, "account_locked_out") ||
		strings.Contains(s, "已锁定")
}
