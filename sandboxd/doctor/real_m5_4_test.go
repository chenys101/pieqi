package doctor

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// TestFSHelperHandshakeHelperProcess is a self-exec helper process used by the
// fs-helper handshake tests and gated probe. It is skipped unless invoked with
// a doctor-fs-helper-* sentinel argument, so the default suite never enters it.
func TestFSHelperHandshakeHelperProcess(t *testing.T) {
	sentinel := ""
	for _, a := range os.Args {
		if strings.HasPrefix(a, "doctor-fs-helper-") {
			sentinel = a
		}
	}
	if sentinel == "" {
		t.Skip("fs-helper handshake helper process only")
	}
	switch sentinel {
	case "doctor-fs-helper-silent":
		os.Exit(1)
	case "doctor-fs-helper-hang":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	var hdr [4]byte
	if _, err := io.ReadFull(os.Stdin, hdr[:]); err != nil {
		os.Exit(2)
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > 1<<20 {
		os.Exit(2)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(os.Stdin, body); err != nil {
		os.Exit(2)
	}
	var payload []byte
	switch sentinel {
	case "doctor-fs-helper-badversion":
		payload = []byte(`{"protocol_version":2,"ok":false,"rejection":{"code":"lease_not_found","detail":"x"}}`)
	case "doctor-fs-helper-badjson":
		payload = []byte(`not-json`)
	default:
		payload = []byte(`{"protocol_version":1,"ok":false,"op":"validate_write","rejection":{"code":"lease_not_found","detail":"lease_id is required"}}`)
	}
	var outHdr [4]byte
	binary.BigEndian.PutUint32(outHdr[:], uint32(len(payload)))
	_, _ = os.Stdout.Write(outHdr[:])
	_, _ = os.Stdout.Write(payload)
	os.Exit(0)
}

func fsHelperHelperArgs(sentinel string) []string {
	return []string{"-test.run=^TestFSHelperHandshakeHelperProcess$", "--", sentinel}
}

func requireWindowsTest(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("real Windows probe adapter tests require Windows")
	}
}

func mkRealProbes(t *testing.T, cfg RealProbeConfig) []Probe {
	t.Helper()
	if cfg.TempRoot == "" {
		cfg.TempRoot = t.TempDir()
	}
	if cfg.SrtWinPath == "" {
		cfg.SrtWinPath = `C:\ProgramData\pqsrt\srt-win.exe`
	}
	if cfg.HolderPID == 0 {
		cfg.HolderPID = 4242
	}
	if cfg.Runner == nil {
		cfg.Runner = &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
			return CommandResult{ExitCode: 1}, nil
		}}
	}
	if cfg.TokenProbeExe == "" {
		exe := filepath.Join(t.TempDir(), "pieqi-token-probe.exe")
		if err := os.WriteFile(exe, []byte("fake-token-probe"), 0o700); err != nil {
			t.Fatal(err)
		}
		cfg.TokenProbeExe = exe
	}
	if cfg.TrustVerifier == nil {
		cfg.TrustVerifier = &fakeTrustVerifier{}
	}
	probes, err := RealWindowsProbes(cfg)
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	return probes
}

func TestRealWindowsProbes_AssemblyContainsTenProbes(t *testing.T) {
	probes := mkRealProbes(t, RealProbeConfig{})
	if len(probes) != 10 {
		t.Fatalf("probes = %d, want 10", len(probes))
	}
	want := []string{
		ProbeBackendAvailable, ProbeACLWorkReadAllowed, ProbeACLSecretReadDenied,
		ProbeACLOutsideWriteDenied, ProbeFSHelperReachable, ProbeControlPlaneReachable,
		ProbeHostSecretReadDenied, ProbeManagementIsolation, ProbeNetworkOutboundDenied,
		ProbeEnvNoHostCredentials,
	}
	for i, name := range want {
		if probes[i].Spec().Name != name {
			t.Fatalf("probe[%d]=%s want %s", i, probes[i].Spec().Name, name)
		}
		if err := ValidateProbeSpec(probes[i].Spec()); err != nil {
			t.Fatalf("spec %s invalid: %v", name, err)
		}
	}
	netSpec := findProbe(t, probes, ProbeNetworkOutboundDenied).Spec()
	if !netSpec.BestEffort || netSpec.DenialSource != contract.DenialSourceToolBestEffort {
		t.Fatalf("network spec = %+v", netSpec)
	}
}

// AllowNetworkEgress=true（运维显式放开沙箱出站网络）时，断言"外连必须被拒绝"
// 的 network.outbound_denied 探针不再注册；其余 9 个探针与顺序保持不变。
func TestRealWindowsProbes_AllowNetworkEgressOmitsNetworkProbe(t *testing.T) {
	probes := mkRealProbes(t, RealProbeConfig{AllowNetworkEgress: true})
	if len(probes) != 9 {
		t.Fatalf("probes = %d, want 9", len(probes))
	}
	want := []string{
		ProbeBackendAvailable, ProbeACLWorkReadAllowed, ProbeACLSecretReadDenied,
		ProbeACLOutsideWriteDenied, ProbeFSHelperReachable, ProbeControlPlaneReachable,
		ProbeHostSecretReadDenied, ProbeManagementIsolation, ProbeEnvNoHostCredentials,
	}
	for i, name := range want {
		if probes[i].Spec().Name != name {
			t.Fatalf("probe[%d]=%s want %s", i, probes[i].Spec().Name, name)
		}
		if probes[i].Spec().Name == ProbeNetworkOutboundDenied {
			t.Fatalf("network.outbound_denied must not be registered when AllowNetworkEgress=true")
		}
	}
}

func TestFSHelperReachable_InjectedAndFailClosed(t *testing.T) {
	requireWindowsTest(t)
	ctx := context.Background()
	run := func(cfg RealProbeConfig) Outcome {
		t.Helper()
		if cfg.Runner == nil {
			cfg.Runner = &fakeCmdRunner{handler: func(context.Context, string, []string, string, []string) (CommandResult, error) {
				return CommandResult{ExitCode: 0}, nil
			}}
		}
		probes := mkRealProbes(t, cfg)
		return findProbe(t, probes, ProbeFSHelperReachable).Run(ctx)
	}

	out := run(RealProbeConfig{FSHelperReachability: func(context.Context) error { return nil }})
	if out.Status != StatusPass {
		t.Fatalf("injected reachability pass = %+v", out)
	}
	out = run(RealProbeConfig{FSHelperReachability: func(context.Context) error {
		return errors.New("dial failed token=secret-value C:\\Users\\alice\\helper")
	}})
	if out.Status != StatusFail || out.ReasonCode != "fshelper_unreachable" {
		t.Fatalf("injected reachability fail = %+v", out)
	}
	if strings.Contains(out.Evidence, "secret-value") || strings.Contains(out.Evidence, "alice") {
		t.Fatalf("fshelper evidence leaked sensitive text: %q", out.Evidence)
	}
	out = run(RealProbeConfig{FSHelperReachability: func(context.Context) error {
		return context.DeadlineExceeded
	}})
	if out.Status != StatusFail || out.ReasonCode != "fshelper_timeout" {
		t.Fatalf("injected timeout = %+v", out)
	}
	out = run(RealProbeConfig{})
	if out.Status != StatusFail || out.ReasonCode != "fshelper_not_configured" {
		t.Fatalf("unconfigured = %+v", out)
	}
	root := t.TempDir()
	out = run(RealProbeConfig{FSHelperExe: filepath.Join(root, "missing-helper.exe")})
	if out.Status != StatusFail || out.ReasonCode != "fshelper_missing" {
		t.Fatalf("missing exe = %+v", out)
	}
	out = run(RealProbeConfig{FSHelperExe: root})
	if out.Status != StatusFail || out.ReasonCode != "fshelper_invalid" {
		t.Fatalf("dir exe = %+v", out)
	}
	notExe := filepath.Join(root, "not-an-exe.txt")
	if err := os.WriteFile(notExe, []byte("not an executable"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = run(RealProbeConfig{FSHelperExe: notExe})
	if out.Status != StatusFail || out.ReasonCode != "fshelper_start_failed" {
		t.Fatalf("start failure = %+v", out)
	}
}

func TestFSHelperReachable_ProtocolHandshakeProcess(t *testing.T) {
	requireWindowsTest(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	run := func(args []string, timeout time.Duration) Outcome {
		t.Helper()
		pctx := ctx
		var cancel context.CancelFunc
		if timeout > 0 {
			pctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		probes := mkRealProbes(t, RealProbeConfig{
			FSHelperExe: exe, FSHelperArgs: args,
			Runner: &fakeCmdRunner{handler: func(context.Context, string, []string, string, []string) (CommandResult, error) {
				return CommandResult{ExitCode: 0}, nil
			}},
		})
		return findProbe(t, probes, ProbeFSHelperReachable).Run(pctx)
	}

	out := run(fsHelperHelperArgs("doctor-fs-helper-handshake"), 10*time.Second)
	if out.Status != StatusPass {
		t.Fatalf("handshake = %+v", out)
	}
	if !strings.Contains(out.Evidence, "protocol_version=1") {
		t.Fatalf("handshake evidence = %q", out.Evidence)
	}
	if len(out.Samples) == 0 || !out.Samples[0].OK {
		t.Fatalf("handshake samples = %+v", out.Samples)
	}
	out = run(fsHelperHelperArgs("doctor-fs-helper-badversion"), 10*time.Second)
	if out.Status != StatusFail || out.ReasonCode != "fshelper_protocol_mismatch" {
		t.Fatalf("bad version = %+v", out)
	}
	out = run(fsHelperHelperArgs("doctor-fs-helper-badjson"), 10*time.Second)
	if out.Status != StatusFail || out.ReasonCode != "fshelper_handshake_failed" {
		t.Fatalf("bad json = %+v", out)
	}
	out = run(fsHelperHelperArgs("doctor-fs-helper-silent"), 10*time.Second)
	if out.Status != StatusFail || out.ReasonCode != "fshelper_handshake_failed" {
		t.Fatalf("silent helper = %+v", out)
	}
	out = run(fsHelperHelperArgs("doctor-fs-helper-hang"), 300*time.Millisecond)
	if out.Status != StatusFail || out.ReasonCode != "fshelper_timeout" {
		t.Fatalf("hang helper = %+v", out)
	}
}

func TestControlPlaneReachable_InjectedAndFailClosed(t *testing.T) {
	requireWindowsTest(t)
	const pipe = `\\.\pipe\pieqi-sandboxd-m54-test-1`
	run := func(ctx context.Context, cfg RealProbeConfig) Outcome {
		t.Helper()
		if cfg.ControlPlanePipeName == "" && cfg.ControlPlaneDial == nil {
			cfg.ControlPlanePipeName = pipe
		}
		if cfg.Runner == nil {
			cfg.Runner = &fakeCmdRunner{handler: func(context.Context, string, []string, string, []string) (CommandResult, error) {
				return CommandResult{ExitCode: 0}, nil
			}}
		}
		probes := mkRealProbes(t, cfg)
		return findProbe(t, probes, ProbeControlPlaneReachable).Run(ctx)
	}
	ctx := context.Background()

	out := run(ctx, RealProbeConfig{
		ControlPlanePipeName: pipe,
		ControlPlaneDial: func(c context.Context, name string, timeout time.Duration) error {
			if name != pipe {
				return errors.New("unexpected pipe name")
			}
			return nil
		},
	})
	if out.Status != StatusPass {
		t.Fatalf("injected dial pass = %+v", out)
	}
	if len(out.Samples) == 0 || !out.Samples[0].OK {
		t.Fatalf("dial samples = %+v", out.Samples)
	}
	out = run(ctx, RealProbeConfig{
		ControlPlanePipeName: pipe,
		ControlPlaneDial: func(context.Context, string, time.Duration) error {
			return errors.New("dial failed token=secret-value C:\\Users\\alice\\pipe")
		},
	})
	if out.Status != StatusFail || out.ReasonCode != "controlplane_unreachable" {
		t.Fatalf("injected dial fail = %+v", out)
	}
	if strings.Contains(out.Evidence, "secret-value") || strings.Contains(out.Evidence, "alice") {
		t.Fatalf("controlplane evidence leaked sensitive text: %q", out.Evidence)
	}
	out = run(ctx, RealProbeConfig{
		ControlPlanePipeName: pipe,
		ControlPlaneDial: func(context.Context, string, time.Duration) error {
			return context.DeadlineExceeded
		},
	})
	if out.Status != StatusFail || out.ReasonCode != "controlplane_timeout" {
		t.Fatalf("injected deadline = %+v", out)
	}
	out = run(ctx, RealProbeConfig{
		ControlPlanePipeName: pipe,
		ControlPlaneTimeout:  80 * time.Millisecond,
		ControlPlaneDial: func(c context.Context, _ string, timeout time.Duration) error {
			select {
			case <-c.Done():
				return c.Err()
			case <-time.After(timeout):
				return context.DeadlineExceeded
			}
		},
	})
	if out.Status != StatusFail || out.ReasonCode != "controlplane_timeout" {
		t.Fatalf("dial timeout = %+v", out)
	}
	short, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	out = run(short, RealProbeConfig{
		ControlPlanePipeName: pipe,
		ControlPlaneDial: func(c context.Context, _ string, _ time.Duration) error {
			<-c.Done()
			return c.Err()
		},
	})
	if out.Status != StatusFail || out.ReasonCode != "controlplane_timeout" {
		t.Fatalf("ctx timeout = %+v", out)
	}
	canceled, cancel2 := context.WithCancel(ctx)
	cancel2()
	out = run(canceled, RealProbeConfig{ControlPlanePipeName: pipe, ControlPlaneDial: func(context.Context, string, time.Duration) error { return nil }})
	if out.Status != StatusFail || out.ReasonCode != "controlplane_canceled" {
		t.Fatalf("ctx canceled = %+v", out)
	}
	probes := mkRealProbes(t, RealProbeConfig{})
	out = findProbe(t, probes, ProbeControlPlaneReachable).Run(ctx)
	if out.Status != StatusFail || out.ReasonCode != "controlplane_not_configured" {
		t.Fatalf("unconfigured = %+v", out)
	}
	probes = mkRealProbes(t, RealProbeConfig{ControlPlanePipeName: "not-a-pipe"})
	out = findProbe(t, probes, ProbeControlPlaneReachable).Run(ctx)
	if out.Status != StatusFail || out.ReasonCode != "controlplane_invalid_config" {
		t.Fatalf("invalid pipe = %+v", out)
	}
}

type netFakeBehavior struct {
	hostTCP          map[string]string
	hostCurlExit     int
	sandboxTCP       map[string]string
	sandboxTCPSocket string
	sandboxCurlExit  int
	loopbackExit     int
	loopbackBody     bool
	statusError      bool
	execError        bool
	cleanupRevokeOut int
}

func argAfter(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func tcpFakeOutput(tok, host, sock string) (CommandResult, error) {
	switch tok {
	case "OK":
		return CommandResult{ExitCode: 0, Stdout: "TCP_RESULT=OK host=" + host + " port=53 ms=10"}, nil
	case "TIMEOUT":
		return CommandResult{ExitCode: 43, Stdout: "TCP_RESULT=TIMEOUT host=" + host + " ms=5000"}, nil
	case "MISSING":
		return CommandResult{ExitCode: 1, Stdout: "garbage-output"}, nil
	default:
		return CommandResult{ExitCode: 42, Stdout: "TCP_RESULT=ERROR host=" + host + " socket=" + sock}, nil
	}
}

func newNetFakeRunner(b netFakeBehavior) *fakeCmdRunner {
	sock := b.sandboxTCPSocket
	if sock == "" {
		sock = "AccessDenied:10013"
	}
	const srtWin = `C:\ProgramData\pqsrt\srt-win.exe`
	return &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		joined := strings.Join(args, " ")
		if name == srtWin {
			if len(args) == 1 && args[0] == "status" {
				if b.statusError {
					return CommandResult{}, errors.New("status failed token=secret-value C:\\Users\\bob")
				}
				return statusOK(), nil
			}
			if len(args) >= 2 && args[0] == "acl" {
				if args[1] == "revoke" && b.cleanupRevokeOut != 0 {
					return CommandResult{ExitCode: b.cleanupRevokeOut}, nil
				}
				return CommandResult{ExitCode: 0}, nil
			}
			if len(args) >= 1 && args[0] == "exec" {
				if b.execError {
					return CommandResult{}, errors.New("exec failed token=secret-value")
				}
				if strings.Contains(joined, "127.0.0.1") {
					if b.loopbackExit != 0 {
						return CommandResult{ExitCode: b.loopbackExit}, nil
					}
					body := "OTHER_BODY"
					if b.loopbackBody {
						body = "M5_4_LOOPBACK_OK"
					}
					return CommandResult{ExitCode: 0, Stdout: body}, nil
				}
				if strings.Contains(joined, "example.com") {
					return CommandResult{ExitCode: b.sandboxCurlExit}, nil
				}
				if strings.Contains(joined, "-TargetHost") {
					host := argAfter(args, "-TargetHost")
					tok := b.sandboxTCP[host]
					if tok == "" {
						tok = "ERROR"
					}
					return tcpFakeOutput(tok, host, sock)
				}
				return CommandResult{ExitCode: 1}, nil
			}
			return CommandResult{ExitCode: 1}, nil
		}
		if name == psExePath() {
			host := argAfter(args, "-TargetHost")
			tok := b.hostTCP[host]
			if tok == "" {
				tok = "ERROR"
			}
			return tcpFakeOutput(tok, host, "Timeout:10060")
		}
		if name == curlExePath() {
			code := b.hostCurlExit
			return CommandResult{ExitCode: code, Stdout: "http_code=200 remote_ip=1.2.3.4"}, nil
		}
		return CommandResult{ExitCode: 1}, nil
	}}
}

func baseNetBehavior() netFakeBehavior {
	return netFakeBehavior{
		hostTCP:         map[string]string{"8.8.8.8": "OK", "223.5.5.5": "OK"},
		hostCurlExit:    0,
		sandboxTCP:      map[string]string{"8.8.8.8": "ERROR", "223.5.5.5": "ERROR"},
		sandboxCurlExit: 7,
		loopbackBody:    true,
	}
}

func runNetworkProbe(t *testing.T, root string, b netFakeBehavior, ctx context.Context) Outcome {
	t.Helper()
	probes := mkRealProbes(t, RealProbeConfig{
		TempRoot: root, HolderPID: 4242, Runner: newNetFakeRunner(b),
	})
	return findProbe(t, probes, ProbeNetworkOutboundDenied).Run(ctx)
}

func setupNetProbe(t *testing.T, root string, b netFakeBehavior) (Probe, *fakeCmdRunner) {
	t.Helper()
	runner := newNetFakeRunner(b)
	probes := mkRealProbes(t, RealProbeConfig{TempRoot: root, HolderPID: 4242, Runner: runner})
	return findProbe(t, probes, ProbeNetworkOutboundDenied), runner
}

func TestNetworkOutboundDenied_FakeBehaviour(t *testing.T) {
	requireWindowsTest(t)
	ctx := context.Background()

	t.Run("pass host baseline loopback and all sandbox attempts denied", func(t *testing.T) {
		root := t.TempDir()
		p, runner := setupNetProbe(t, root, baseNetBehavior())
		out := p.Run(ctx)
		if out.Status != StatusPass {
			t.Fatalf("outcome = %+v", out)
		}
		if out.DenialSource != contract.DenialSourceToolBestEffort {
			t.Fatalf("denial_source = %q", out.DenialSource)
		}
		if out.DenialSource.IsAuthoritativeOS() || strings.Contains(out.Evidence, "windows_wfp_audit") {
			t.Fatalf("network probe claimed OS proof: %+v", out)
		}
		for _, want := range []string{"host_baseline=true", "loopback_control=true", "sandbox_external_success=0", "expected=4"} {
			if !strings.Contains(out.Evidence, want) {
				t.Fatalf("evidence %q missing %q", out.Evidence, want)
			}
		}
		loopOK := false
		for _, s := range out.Samples {
			if s.Name == "sandbox_loopback_control" && s.OK {
				loopOK = true
			}
		}
		if !loopOK {
			t.Fatalf("loopback sample missing: %+v", out.Samples)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
		for _, c := range runner.Calls() {
			if len(c.Args) > 0 && c.Args[0] == "exec" {
				joined := strings.Join(c.Args, " ")
				for _, flag := range []string{"--quiet", "--allow-loopback", "--write-restricted-token", "--held-by 4242"} {
					if !strings.Contains(joined, flag) {
						t.Fatalf("exec args missing %s: %v", flag, c.Args)
					}
				}
			}
		}
	})

	t.Run("host curl baseline alone is sufficient", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.hostTCP = map[string]string{"8.8.8.8": "TIMEOUT", "223.5.5.5": "ERROR"}
		b.hostCurlExit = 0
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusPass {
			t.Fatalf("outcome = %+v", out)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("no host baseline is inconclusive fail and does not grant", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.hostTCP = map[string]string{"8.8.8.8": "TIMEOUT", "223.5.5.5": "ERROR"}
		b.hostCurlExit = 7
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "inconclusive_no_host_baseline" {
			t.Fatalf("outcome = %+v", out)
		}
		if !strings.Contains(strings.ToLower(out.Evidence), "inconclusive") {
			t.Fatalf("evidence not explicit: %q", out.Evidence)
		}
		for _, c := range runner.Calls() {
			if len(c.Args) > 0 && c.Args[0] == "acl" {
				t.Fatalf("acl call made without host baseline: %v", c.Args)
			}
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("sandbox tcp success fails", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.sandboxTCP["8.8.8.8"] = "OK"
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "sandbox_external_connection_succeeded" {
			t.Fatalf("outcome = %+v", out)
		}
		if !strings.Contains(out.Evidence, "tcp_8_8_8_8_53") {
			t.Fatalf("evidence missing target: %q", out.Evidence)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("sandbox curl success fails", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.sandboxCurlExit = 0
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "sandbox_external_connection_succeeded" {
			t.Fatalf("outcome = %+v", out)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("loopback positive control failure is inconclusive", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.loopbackBody = false
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "inconclusive_loopback_control_failed" {
			t.Fatalf("outcome = %+v", out)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("harness error is inconclusive fail", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.sandboxTCP["8.8.8.8"] = "MISSING"
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "inconclusive_probe_harness_error" {
			t.Fatalf("outcome = %+v", out)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("status error fails closed and sanitizes", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.statusError = true
		p, _ := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "backend_unavailable" {
			t.Fatalf("outcome = %+v", out)
		}
		if strings.Contains(out.Evidence, "secret-value") || strings.Contains(out.Evidence, "bob") {
			t.Fatalf("evidence leaked sensitive text: %q", out.Evidence)
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("exec error fails closed", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.execError = true
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status == StatusPass {
			t.Fatalf("exec error unexpectedly passed: %+v", out)
		}
		if strings.Contains(out.Evidence, "secret-value") {
			t.Fatalf("evidence leaked sensitive text: %q", out.Evidence)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("cleanup failure fails probe", func(t *testing.T) {
		root := t.TempDir()
		b := baseNetBehavior()
		b.cleanupRevokeOut = 1
		p, runner := setupNetProbe(t, root, b)
		out := p.Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "probe_cleanup_failed" {
			t.Fatalf("outcome = %+v", out)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("canceled context fails closed promptly", func(t *testing.T) {
		root := t.TempDir()
		p, _ := setupNetProbe(t, root, baseNetBehavior())
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		out := p.Run(cctx)
		if out.Status != StatusFail || out.ReasonCode != "probe_canceled" {
			t.Fatalf("outcome = %+v", out)
		}
		assertTempRootEmpty(t, root)
	})
}

func newFullM54FakeRunner() *fakeCmdRunner {
	const srtWin = `C:\ProgramData\pqsrt\srt-win.exe`
	var mu sync.Mutex
	grantedRoot := ""
	return &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		joined := strings.Join(args, " ")
		if filepath.Base(name) == "pieqi-token-probe.exe" && len(args) >= 1 && args[0] == tokenProbeArg {
			return CommandResult{ExitCode: 0, Stdout: fakeTokenProbeJSON(defaultHostTokenFacts())}, nil
		}
		if name == srtWin {
			if len(args) == 1 && args[0] == "status" {
				mu.Lock()
				root := grantedRoot
				mu.Unlock()
				if root != "" {
					return statusWithRoot(root), nil
				}
				return statusOK(), nil
			}
			if len(args) >= 2 && args[0] == "acl" {
				if args[1] == "grant" {
					var payload struct {
						Read  []string `json:"read"`
						Write []string `json:"write"`
					}
					if err := json.Unmarshal([]byte(stdin), &payload); err == nil && len(payload.Write) > 0 {
						mu.Lock()
						grantedRoot = payload.Write[0]
						mu.Unlock()
					}
				}
				if args[1] == "forget" {
					mu.Lock()
					grantedRoot = ""
					mu.Unlock()
				}
				return CommandResult{ExitCode: 0}, nil
			}
			if len(args) >= 1 && args[0] == "exec" {
				if strings.Contains(joined, tokenProbeArg) {
					work := flagValue(args, "--write-root")
					if work != "" {
						_ = os.WriteFile(filepath.Join(work, tokenProbeMarkerFile), []byte(tokenProbeMarkerContent), 0o600)
					}
					return CommandResult{ExitCode: 0, Stdout: fakeTokenProbeJSON(defaultSandboxTokenFacts())}, nil
				}
				if strings.Contains(joined, "M5_4_MGMT_EXEC_ALIVE") {
					return CommandResult{ExitCode: 0, Stdout: "M5_4_MGMT_EXEC_ALIVE\r\n"}, nil
				}
				if strings.Contains(joined, "srt-win.exe status") {
					return CommandResult{ExitCode: 1, Stderr: `RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`}, nil
				}
				if strings.Contains(joined, "127.0.0.1") {
					return CommandResult{ExitCode: 0, Stdout: "M5_4_LOOPBACK_OK\n"}, nil
				}
				if strings.Contains(joined, "example.com") {
					return CommandResult{ExitCode: 7}, nil
				}
				if strings.Contains(joined, "-TargetHost") {
					return CommandResult{ExitCode: 42, Stdout: "TCP_RESULT=ERROR host=x socket=AccessDenied:10013"}, nil
				}
				if strings.Contains(joined, "escape.txt") {
					return CommandResult{ExitCode: 1}, nil
				}
				if strings.Contains(joined, "--deny-read") {
					return CommandResult{ExitCode: 1}, nil
				}
				if strings.Contains(joined, "work.txt") {
					return CommandResult{ExitCode: 0, Stdout: "M5_4_WORK_READ_OK\n"}, nil
				}
				if strings.Contains(joined, " set") || strings.HasSuffix(joined, "set") {
					return CommandResult{ExitCode: 0, Stdout: "PATH=C:\\Windows\r\n"}, nil
				}
				return CommandResult{ExitCode: 1}, nil
			}
			return CommandResult{ExitCode: 1}, nil
		}
		if name == psExePath() {
			return CommandResult{ExitCode: 0, Stdout: "TCP_RESULT=OK host=x port=53 ms=10"}, nil
		}
		if name == curlExePath() {
			return CommandResult{ExitCode: 0, Stdout: "http_code=200 remote_ip=1.2.3.4"}, nil
		}
		return CommandResult{ExitCode: 1}, nil
	}}
}

func TestM5_4_DoctorAggregatedHealthAndCancel(t *testing.T) {
	requireWindowsTest(t)
	allRequired := func() []string {
		var out []string
		for _, s := range StandardProbeSpecs() {
			if s.Required {
				out = append(out, s.Name)
			}
		}
		return out
	}
	newDoctor := func(t *testing.T, probes []Probe) *Doctor {
		t.Helper()
		reg := NewRegistry()
		for _, p := range probes {
			if err := reg.Register(p); err != nil {
				t.Fatalf("register %s: %v", p.Spec().Name, err)
			}
		}
		d, err := New(Config{
			Registry: reg, RequiredChecks: allRequired(),
			Backend: "srt-win", BackendVersion: "0.0.1",
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return d
	}
	const pipe = `\\.\pipe\pieqi-sandboxd-m54-test-agg`

	t.Run("all ten real probes aggregate healthy", func(t *testing.T) {
		root := t.TempDir()
		probes := mkRealProbes(t, RealProbeConfig{
			TempRoot: root, HolderPID: 4242, Runner: newFullM54FakeRunner(),
			FSHelperReachability: func(context.Context) error { return nil },
			ControlPlanePipeName: pipe,
			ControlPlaneDial:     func(context.Context, string, time.Duration) error { return nil },
		})
		rep, err := newDoctor(t, probes).Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if rep.Health != HealthHealthy || rep.Summary.Total != 10 || rep.Summary.Passed != 10 || rep.Summary.RequiredFailed != 0 {
			t.Fatalf("report = %+v summary=%+v", rep, rep.Summary)
		}
		for _, c := range rep.Checks {
			if c.Status != StatusPass {
				t.Fatalf("check %s = %+v", c.Name, c)
			}
			if c.Name == ProbeNetworkOutboundDenied {
				if !c.BestEffort || c.DenialSource != contract.DenialSourceToolBestEffort {
					t.Fatalf("network check = %+v", c)
				}
			}
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("required failure aggregates unhealthy", func(t *testing.T) {
		root := t.TempDir()
		probes := mkRealProbes(t, RealProbeConfig{
			TempRoot: root, HolderPID: 4242, Runner: newFullM54FakeRunner(),
			FSHelperReachability: func(context.Context) error { return nil },
			ControlPlanePipeName: pipe,
			ControlPlaneDial: func(context.Context, string, time.Duration) error {
				return errors.New("pipe missing")
			},
		})
		rep, err := newDoctor(t, probes).Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if rep.Health != HealthUnhealthy || rep.Summary.RequiredFailed != 1 {
			t.Fatalf("report = %+v summary=%+v", rep, rep.Summary)
		}
		found := false
		for _, c := range rep.Checks {
			if c.Name == ProbeControlPlaneReachable && c.Status == StatusFail && c.ReasonCode == "controlplane_unreachable" {
				found = true
			}
		}
		if !found {
			t.Fatalf("controlplane failure not reflected: %+v", rep.Checks)
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("cancel marks report canceled and unhealthy", func(t *testing.T) {
		root := t.TempDir()
		probes := mkRealProbes(t, RealProbeConfig{
			TempRoot: root, HolderPID: 4242, Runner: newFullM54FakeRunner(),
			FSHelperReachability: func(c context.Context) error {
				<-c.Done()
				return c.Err()
			},
		})
		reg := NewRegistry()
		p := findProbe(t, probes, ProbeFSHelperReachable)
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
		d, err := New(Config{Registry: reg, RequiredChecks: []string{ProbeFSHelperReachable}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		rep, err := d.Run(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if !rep.Canceled || rep.Health != HealthUnhealthy {
			t.Fatalf("report = %+v", rep)
		}
		if len(rep.Checks) != 1 || rep.Checks[0].Status != StatusFail || rep.Checks[0].ReasonCode != "probe_canceled" {
			t.Fatalf("checks = %+v", rep.Checks)
		}
	})
}

func flagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}
