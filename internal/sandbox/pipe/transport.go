package pipe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pieqi/internal/agent/transport"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

const (
	defaultConnectTimeout = 30 * time.Second
	defaultMaxLineBytes   = 32 * 1024 * 1024
)

// SandboxConfig configures the sandboxed ACP transport.
type SandboxConfig struct {
	SrtWinPath     string
	HolderPID      uint32 // 0 => current process PID
	WriteRoots     []string
	DenyWrites     []string
	DenyReads      []string
	UserSID        string
	SandboxSID     string
	BufferSize     int
	CmdExe         string
	ConnectTimeout time.Duration
	MaxLineBytes   int
	// Snapshot optionally overrides process snapshot (tests).
	Snapshot func() (ProcessSnapshot, error)
	// TrustVerifier verifies SrtWinPath before every spawn. Production default
	// (nil) uses the built-in release-manifest allowlist and platform path/
	// reparse/hash/owner+DACL checks; tests inject fakes.
	TrustVerifier trust.Verifier
	// AllowNetworkEgress 表示运维已显式放开沙箱出站网络（sandbox.allow_network_egress，
	// 配合 `srt-win wfp uninstall` 移除 WFP 出站过滤）。此时 srt-win 的已安装网络
	// fence 模式为 closed（无过滤器），exec 不能再带 --allow-loopback，否则 srt-win
	// 以 wfp_loopback_mismatch（exit 19）拒绝启动。默认 false = 带 --allow-loopback。
	AllowNetworkEgress bool

	// Test seams (unexported).
	spawnProcess func(ctx context.Context, path string, args []string, dir string, env []string) (agentProcess, error)
	newServer    func(Config) (*Server, error)
}

// NewSandboxFactory returns a transport.Factory that creates SandboxPipeTransport.
func NewSandboxFactory(cfg SandboxConfig) transport.Factory {
	return func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		return StartSandboxTransport(ctx, cfg, spec)
	}
}

// buildExecArgs builds the srt-win exec command line per the frozen MVP plan:
//
//	srt-win exec --quiet --allow-loopback --write-restricted-token --held-by <holder>
//	  [--write-root ...] [--deny-write ...] [--env K=V ...] --
//	  cmd.exe /d /c "\"<node>\" \"<entry>\" --acp < \.\pipe\<name>"
func buildExecArgs(cfg SandboxConfig, spec transport.Spec, pipeName string) ([]string, error) {
	if strings.TrimSpace(cfg.SrtWinPath) == "" {
		return nil, errors.New("pipe: srt-win path is required")
	}
	if strings.TrimSpace(spec.Command) == "" {
		return nil, errors.New("pipe: sandbox inner command is required")
	}
	holder := cfg.HolderPID
	if holder == 0 {
		holder = uint32(os.Getpid())
	}
	args := []string{
		"exec",
		"--quiet",
	}
	if !cfg.AllowNetworkEgress {
		// 仅当 srt-win 以 --allow-loopback 安装（网络 fence 生效）时才声明该模式；
		// 出站网络放开后 fence 被移除，srt-win 认为已安装模式为 closed，带此参数
		// 会被以 wfp_loopback_mismatch（exit 19）拒绝。
		args = append(args, "--allow-loopback")
	}
	args = append(args,
		"--write-restricted-token",
		"--held-by", strconv.FormatUint(uint64(holder), 10),
	)
	for _, p := range cfg.WriteRoots {
		if p != "" {
			args = append(args, "--write-root", p)
		}
	}
	for _, p := range cfg.DenyWrites {
		if p != "" {
			args = append(args, "--deny-write", p)
		}
	}
	for _, p := range cfg.DenyReads {
		if p != "" {
			args = append(args, "--deny-read", p)
		}
	}
	for _, kv := range spec.Env {
		if kv == "" {
			continue
		}
		if !strings.Contains(kv, "=") {
			return nil, fmt.Errorf("pipe: invalid env entry %q", kv)
		}
		args = append(args, "--env", kv)
	}
	args = append(args, "--")
	cmdExe := strings.TrimSpace(cfg.CmdExe)
	if cmdExe == "" {
		cmdExe = strings.TrimSpace(os.Getenv("COMSPEC"))
	}
	if cmdExe == "" {
		cmdExe = "cmd.exe"
	}
	// Pass the inner command as separate argv tokens rather than one quoted
	// string: the shell's /c parser does not understand MSVC-style \" escaping,
	// so a single pre-quoted argument breaks redirection and quoting. Letting
	// the OS/Rust quote each token keeps paths with spaces intact while `<` and
	// the pipe path remain separate tokens for redirection.
	args = append(args, cmdExe, "/d", "/c", spec.Command)
	args = append(args, spec.Args...)
	args = append(args, "<", pipeName)
	return args, nil
}

// SandboxPipeTransport implements transport.Transport + HalfCloser for an
// ACP agent launched inside srt-win with stdin fed by our outbound Named Pipe.
type SandboxPipeTransport struct {
	cfg  SandboxConfig
	spec transport.Spec
	srv  *Server
	proc agentProcess

	stdout io.Reader

	writeCtx    context.Context
	writeCancel context.CancelFunc

	verified atomic.Bool
	exited   atomic.Bool

	waitOnce sync.Once
	waitDone chan struct{}
	waitErr  error

	drainDone chan struct{}

	closeOnce sync.Once
	closeErr  error

	killOnce sync.Once
	killErr  error

	writeMu sync.Mutex
}

var (
	_ transport.Transport  = (*SandboxPipeTransport)(nil)
	_ transport.HalfCloser = (*SandboxPipeTransport)(nil)
)

// StartSandboxTransport creates the pipe, spawns srt-win exec, waits for a
// verified client (identity-checked before any write), and returns the transport.
// Any failure along the way is cleaned up transactionally.
func StartSandboxTransport(ctx context.Context, cfg SandboxConfig, spec transport.Spec) (transport.Transport, error) {
	if strings.TrimSpace(cfg.UserSID) == "" || strings.TrimSpace(cfg.SandboxSID) == "" {
		return nil, errors.New("pipe: sandbox transport requires UserSID and SandboxSID")
	}
	if strings.TrimSpace(cfg.SrtWinPath) == "" {
		return nil, errors.New("pipe: sandbox transport requires SrtWinPath")
	}
	if strings.TrimSpace(spec.Command) == "" {
		return nil, errors.New("pipe: sandbox transport requires inner command")
	}
	trustVerifier := cfg.TrustVerifier
	if trustVerifier == nil {
		trustVerifier = trust.NewVerifier(trust.DefaultSrtWinSHA256)
	}
	if _, err := trustVerifier.Verify(cfg.SrtWinPath); err != nil {
		code := trust.ErrorCode(err)
		if code == "" {
			code = "unverified"
		}
		return nil, fmt.Errorf("pipe: srt-win trust verification failed (%s; fail-closed)", code)
	}
	newSrv := cfg.newServer
	if newSrv == nil {
		newSrv = NewServer
	}
	srv, err := newSrv(Config{UserSID: cfg.UserSID, SandboxSID: cfg.SandboxSID, BufferSize: cfg.BufferSize})
	if err != nil {
		return nil, err
	}
	brokerStart := time.Now()
	args, err := buildExecArgs(cfg, spec, srv.Name())
	if err != nil {
		_ = srv.Close()
		return nil, err
	}
	spawn := cfg.spawnProcess
	if spawn == nil {
		sandboxSID := cfg.SandboxSID
		spawn = func(ctx context.Context, path string, args []string, dir string, env []string) (agentProcess, error) {
			return spawnOSProcessWinsta(ctx, path, args, dir, env, sandboxSID)
		}
	}
	proc, err := spawn(ctx, cfg.SrtWinPath, args, spec.Dir, os.Environ())
	if err != nil {
		_ = srv.Close()
		return nil, fmt.Errorf("pipe: spawn sandbox exec: %w", err)
	}
	writeCtx, writeCancel := context.WithCancel(context.Background())
	maxLine := cfg.MaxLineBytes
	if maxLine <= 0 {
		maxLine = defaultMaxLineBytes
	}
	var stdout io.Reader = strings.NewReader("")
	if proc.Stdout() != nil {
		stdout = newBoundedLineReader(proc.Stdout(), maxLine)
	}
	t := &SandboxPipeTransport{
		cfg:         cfg,
		spec:        spec,
		srv:         srv,
		proc:        proc,
		stdout:      stdout,
		writeCtx:    writeCtx,
		writeCancel: writeCancel,
		waitDone:    make(chan struct{}),
		drainDone:   make(chan struct{}),
	}
	go t.drainStderr()

	snapFn := cfg.Snapshot
	if snapFn == nil {
		snapFn = NewProcessSnapshot
	}
	snap, err := snapFn()
	if err != nil {
		t.cleanupStartFailure()
		return nil, fmt.Errorf("pipe: snapshot after spawn: %w", err)
	}
	rootPID := uint32(proc.Pid())
	node, ok := snap.Process(rootPID)
	if !ok {
		t.cleanupStartFailure()
		return nil, fmt.Errorf("pipe: spawned root pid %d missing from snapshot", rootPID)
	}
	verifier := &IdentityVerifier{
		Policy: IdentityPolicy{
			RootPIDs:          []uint32{rootPID},
			RootCreationTimes: map[uint32]time.Time{rootPID: node.CreationTime},
			BrokerStart:       brokerStart,
		},
		Snapshot: snapFn,
	}
	timeout := cfg.ConnectTimeout
	if timeout <= 0 {
		timeout = defaultConnectTimeout
	}
	connectCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	go func() { _ = t.Wait() }()
	type waitRes struct {
		err error
	}
	clientCh := make(chan waitRes, 1)
	go func() {
		_, err := srv.WaitForClient(connectCtx, verifier.Verify)
		clientCh <- waitRes{err: err}
	}()
	select {
	case res := <-clientCh:
		if res.err != nil {
			t.cleanupStartFailure()
			return nil, fmt.Errorf("pipe: wait verified client: %w", res.err)
		}
	case <-t.waitDone:
		cancel()
		<-clientCh
		t.cleanupStartFailure()
		return nil, fmt.Errorf("pipe: sandbox exec exited before verified client (wait=%v)", t.waitErr)
	}
	t.verified.Store(true)
	return t, nil
}

func (t *SandboxPipeTransport) drainStderr() {
	defer close(t.drainDone)
	r := t.proc.Stderr()
	if r == nil {
		return
	}
	w := t.spec.Stderr
	if w == nil {
		w = io.Discard
	}
	_, _ = io.Copy(w, r)
}

func (t *SandboxPipeTransport) cleanupStartFailure() {
	_ = t.srv.Close()
	_ = t.proc.KillTree()
	_ = t.proc.CloseIO()
	done := make(chan struct{})
	go func() {
		_ = t.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

// Read reads ACP JSON-RPC bytes from the sandbox exec stdout (line-bounded).
func (t *SandboxPipeTransport) Read(p []byte) (int, error) {
	if t.stdout == nil {
		return 0, io.EOF
	}
	return t.stdout.Read(p)
}

// Write writes to the outbound pipe only after a verified client connected.
func (t *SandboxPipeTransport) Write(p []byte) (int, error) {
	if !t.verified.Load() {
		return 0, ErrNotConnected
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if err := t.writeCtx.Err(); err != nil {
		return 0, err
	}
	return t.srv.WriteContext(t.writeCtx, p)
}

// CloseWrite closes the pipe write side (agent stdin EOF) without killing the process.
func (t *SandboxPipeTransport) CloseWrite() error {
	t.writeCancel()
	return t.srv.Close()
}

// Close closes I/O only (pipe + stdout/stderr readers) and unblocks pending
// Read/Write. It does not kill the process; Wait remains callable.
func (t *SandboxPipeTransport) Close() error {
	t.closeOnce.Do(func() {
		t.writeCancel()
		var errs []error
		if err := t.srv.Close(); err != nil {
			errs = append(errs, err)
		}
		if err := t.proc.CloseIO(); err != nil {
			errs = append(errs, err)
		}
		select {
		case <-t.drainDone:
		case <-time.After(500 * time.Millisecond):
		}
		t.closeErr = errors.Join(errs...)
	})
	return t.closeErr
}

// Kill terminates the process tree and synchronously confirms exit via Wait.
func (t *SandboxPipeTransport) Kill() error {
	t.killOnce.Do(func() {
		t.writeCancel()
		if !t.exited.Load() {
			t.killErr = t.proc.KillTree()
		}
		_ = t.srv.Close()
		_ = t.proc.CloseIO()
	})
	_ = t.Wait()
	return t.killErr
}

// Wait blocks until the exec process exits and returns the cached result.
func (t *SandboxPipeTransport) Wait() error {
	t.waitOnce.Do(func() {
		t.waitErr = t.proc.Wait()
		t.exited.Store(true)
		close(t.waitDone)
		select {
		case <-t.drainDone:
		case <-time.After(2 * time.Second):
		}
	})
	<-t.waitDone
	return t.waitErr
}

type boundedLineReader struct {
	r   io.Reader
	max int
	cur int
}

func newBoundedLineReader(r io.Reader, max int) *boundedLineReader {
	return &boundedLineReader{r: r, max: max}
}

func (b *boundedLineReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		for _, c := range p[:n] {
			if c == '\n' {
				b.cur = 0
				continue
			}
			b.cur++
			if b.max > 0 && b.cur > b.max {
				return n, fmt.Errorf("pipe: stdout line exceeds %d bytes", b.max)
			}
		}
	}
	return n, err
}
