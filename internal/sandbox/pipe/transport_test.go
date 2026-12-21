package pipe

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/agent/transport"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

type fakeProcess struct {
	pid int

	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrR *io.PipeReader
	stderrW *io.PipeWriter

	waitOnce sync.Once
	waitDone chan struct{}
	waitErr  error
	waitN    atomic.Int32

	killOnce sync.Once
	killDone chan struct{}
	killErr  error
	killN    atomic.Int32

	closeION atomic.Int32
	closeErr error
}

func newFakeProcess(pid int) *fakeProcess {
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	return &fakeProcess{
		pid:      pid,
		stdoutR:  stdoutR,
		stdoutW:  stdoutW,
		stderrR:  stderrR,
		stderrW:  stderrW,
		waitDone: make(chan struct{}),
		killDone: make(chan struct{}),
	}
}

func (p *fakeProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *fakeProcess) Stderr() io.ReadCloser { return p.stderrR }
func (p *fakeProcess) Pid() int              { return p.pid }

func (p *fakeProcess) finish(err error) {
	p.waitOnce.Do(func() {
		p.waitErr = err
		_ = p.stdoutW.Close()
		_ = p.stderrW.Close()
		close(p.waitDone)
	})
}

func (p *fakeProcess) Wait() error {
	p.waitN.Add(1)
	<-p.waitDone
	return p.waitErr
}

func (p *fakeProcess) KillTree() error {
	p.killN.Add(1)
	p.killOnce.Do(func() {
		close(p.killDone)
		p.finish(errors.New("process killed"))
	})
	return p.killErr
}

func (p *fakeProcess) CloseIO() error {
	p.closeION.Add(1)
	_ = p.stdoutR.Close()
	_ = p.stderrR.Close()
	_ = p.stdoutW.Close()
	_ = p.stderrW.Close()
	return p.closeErr
}

type blockingWriteBackend struct {
	started  chan struct{}
	once     sync.Once
	writeErr error
	closeN   atomic.Int32
	disconnN atomic.Int32
	pid      uint32
}

func newBlockingWriteBackend(pid uint32) *blockingWriteBackend {
	return &blockingWriteBackend{started: make(chan struct{}), pid: pid}
}

func (b *blockingWriteBackend) Connect(ctx context.Context) error { return nil }
func (b *blockingWriteBackend) ClientPID() (uint32, error)        { return b.pid, nil }
func (b *blockingWriteBackend) Disconnect() error                 { b.disconnN.Add(1); return nil }
func (b *blockingWriteBackend) Write(ctx context.Context, p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return 0, ctx.Err()
}
func (b *blockingWriteBackend) Close() error { b.closeN.Add(1); return nil }

func fakeSnapshotWithClient(rootPID, clientPID uint32) ProcessSnapshot {
	now := time.Now()
	return fakeSnapshot{
		rootPID:   {PID: rootPID, PPID: 1, CreationTime: now, Name: "srt-win.exe"},
		clientPID: {PID: clientPID, PPID: rootPID, CreationTime: now.Add(10 * time.Millisecond), Name: "cmd.exe"},
	}
}

func newTestSandboxTransport(t *testing.T, proc *fakeProcess, b backend, snap ProcessSnapshot) (*SandboxPipeTransport, *Server, *[]string) {
	t.Helper()
	srv := newServerWithBackend(`/./pipe/pieqi-acp-test`, Config{}, b)
	var gotArgs []string
	cfg := SandboxConfig{
		SrtWinPath:     "srt-win.exe",
		HolderPID:      4242,
		WriteRoots:     []string{`C:/work`},
		DenyWrites:     []string{`C:/work/.git/config`},
		UserSID:        "S-1-5-18",
		SandboxSID:     "S-1-5-19",
		CmdExe:         `C:/Windows/System32/cmd.exe`,
		ConnectTimeout: 2 * time.Second,
		Snapshot:       func() (ProcessSnapshot, error) { return snap, nil },
		TrustVerifier:  pipeFakeTrustVerifier{},
		newServer: func(Config) (*Server, error) {
			return srv, nil
		},
		spawnProcess: func(ctx context.Context, path string, args []string, dir string, env []string) (agentProcess, error) {
			gotArgs = append([]string(nil), args...)
			return proc, nil
		},
	}
	tr, err := StartSandboxTransport(context.Background(), cfg, transportSpec())
	if err != nil {
		t.Fatalf("StartSandboxTransport: %v", err)
	}
	spt, ok := tr.(*SandboxPipeTransport)
	if !ok {
		t.Fatalf("transport type=%T", tr)
	}
	return spt, srv, &gotArgs
}

func transportSpec() transport.Spec {
	return transport.Spec{
		Command: `C:/node/node.exe`,
		Args:    []string{`C:/entry/codebuddy.js`, "--acp"},
		Dir:     `C:/work`,
		Env:     []string{"HOME=C:/home", "PATH=C:/Windows"},
		TaskID:  "task-1",
		Attempt: 1,
	}
}

func TestStartSandboxTransport_BuildsArgsAndVerifiesBeforeWrite(t *testing.T) {
	proc := newFakeProcess(2000)
	fb := &fakeBackend{pids: []uint32{3000}}
	snap := fakeSnapshotWithClient(2000, 3000)
	spt, _, gotArgs := newTestSandboxTransport(t, proc, fb, snap)
	defer func() {
		_ = spt.Close()
		proc.finish(nil)
		_ = spt.Wait()
	}()

	args := *gotArgs
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"exec", "--quiet", "--allow-loopback", "--write-restricted-token",
		"--held-by 4242", "--write-root C:/work", "--deny-write C:/work/.git/config",
		"--env HOME=C:/home", "--env PATH=C:/Windows", "--",
		`C:/Windows/System32/cmd.exe`, "/d", "/c",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("srt-win args missing %q: %v", want, args)
		}
	}
	tail := strings.Join(args[len(args)-5:], " ")
	for _, want := range []string{`C:/node/node.exe`, `C:/entry/codebuddy.js`, "--acp", "< " + spt.srv.Name()} {
		if !strings.Contains(tail, want) {
			t.Fatalf("inner cmd tail %q missing %q", tail, want)
		}
	}
	if !spt.verified.Load() {
		t.Fatal("transport not marked verified after WaitForClient")
	}
	if _, err := spt.Write([]byte("hello")); err != nil {
		t.Fatalf("Write after verify: %v", err)
	}
	if fb.writeN != 1 || string(fb.lastWrite) != "hello" {
		t.Fatalf("writeN=%d lastWrite=%q", fb.writeN, fb.lastWrite)
	}
}

func TestSandboxTransport_WriteBeforeVerifyRejected(t *testing.T) {
	proc := newFakeProcess(2001)
	srv := newServerWithBackend(`/./pipe/test`, Config{}, &fakeBackend{pids: []uint32{3001}})
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spt := &SandboxPipeTransport{
		srv: srv, proc: proc, stdout: strings.NewReader(""),
		writeCtx: ctx, writeCancel: cancel,
		waitDone: make(chan struct{}), drainDone: make(chan struct{}),
	}
	if _, err := spt.Write([]byte("x")); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Write before verify err=%v want ErrNotConnected", err)
	}
	if fb, ok := srv.b.(*fakeBackend); ok && fb.writeN != 0 {
		t.Fatalf("backend Write called %d times before verification", fb.writeN)
	}
}

func TestStartSandboxTransport_FailureCleansUp(t *testing.T) {
	proc := newFakeProcess(2002)
	fb := &fakeBackend{pids: []uint32{3002}, connectErr: errors.New("no client")}
	srv := newServerWithBackend(`/./pipe/test`, Config{}, fb)
	cfg := SandboxConfig{
		SrtWinPath: "srt-win.exe", UserSID: "S-1-5-18", SandboxSID: "S-1-5-19",
		ConnectTimeout: 50 * time.Millisecond,
		Snapshot:       func() (ProcessSnapshot, error) { return fakeSnapshotWithClient(2002, 3002), nil },
		TrustVerifier:  pipeFakeTrustVerifier{},
		newServer:      func(Config) (*Server, error) { return srv, nil },
		spawnProcess: func(ctx context.Context, path string, args []string, dir string, env []string) (agentProcess, error) {
			return proc, nil
		},
	}
	if _, err := StartSandboxTransport(context.Background(), cfg, transportSpec()); err == nil {
		t.Fatal("StartSandboxTransport succeeded without verified client")
	}
	if proc.killN.Load() != 1 {
		t.Fatalf("KillTree called %d times, want 1", proc.killN.Load())
	}
	if proc.closeION.Load() < 1 {
		t.Fatal("CloseIO not called on start failure")
	}
	if fb.closeN != 1 {
		t.Fatalf("server Close called %d times, want 1", fb.closeN)
	}
}

func newDirectSandboxTransport(t *testing.T, proc *fakeProcess, b backend) *SandboxPipeTransport {
	t.Helper()
	srv := newServerWithBackend("/pipe/test", Config{}, b)
	if _, err := srv.WaitForClient(context.Background(), nil); err != nil {
		t.Fatalf("WaitForClient: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	spt := &SandboxPipeTransport{
		srv:         srv,
		proc:        proc,
		stdout:      newBoundedLineReader(proc.Stdout(), 1024),
		writeCtx:    ctx,
		writeCancel: cancel,
		waitDone:    make(chan struct{}),
		drainDone:   make(chan struct{}),
	}
	spt.verified.Store(true)
	go spt.drainStderr()
	return spt
}

func TestSandboxTransport_CloseInterruptsBlockedRead(t *testing.T) {
	proc := newFakeProcess(2100)
	spt := newDirectSandboxTransport(t, proc, &fakeBackend{pids: []uint32{3100}})
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := spt.Read(buf)
		readErr <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := spt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("blocked Read returned nil after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not unblock Read")
	}
	if proc.killN.Load() != 0 {
		t.Fatalf("Close killed process tree %d times, want 0 (I/O only)", proc.killN.Load())
	}
	proc.finish(nil)
	if err := spt.Wait(); err != nil {
		t.Fatalf("Wait after Close: %v", err)
	}
}

func TestSandboxTransport_CloseInterruptsBlockedWrite(t *testing.T) {
	proc := newFakeProcess(2101)
	b := newBlockingWriteBackend(3101)
	spt := newDirectSandboxTransport(t, proc, b)
	writeErr := make(chan error, 1)
	go func() {
		_, err := spt.Write([]byte("blocked"))
		writeErr <- err
	}()
	select {
	case <-b.started:
	case <-time.After(2 * time.Second):
		t.Fatal("Write never reached backend")
	}
	start := time.Now()
	if err := spt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-writeErr:
		if err == nil {
			t.Fatal("blocked Write returned nil after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not unblock Write")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("Close+unblock took %v", time.Since(start))
	}
	if proc.killN.Load() != 0 {
		t.Fatal("Close killed process on blocked Write")
	}
	proc.finish(nil)
	_ = spt.Wait()
}

func TestSandboxTransport_KillIdempotentConfirmsTreeDeath(t *testing.T) {
	proc := newFakeProcess(2102)
	spt := newDirectSandboxTransport(t, proc, &fakeBackend{pids: []uint32{3102}})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = spt.Kill()
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Kill[%d]=%v", i, err)
		}
	}
	if proc.killN.Load() != 1 {
		t.Fatalf("KillTree called %d times, want 1", proc.killN.Load())
	}
	if proc.waitN.Load() != 1 {
		t.Fatalf("Wait called %d times, want 1", proc.waitN.Load())
	}
	if err := spt.Wait(); err == nil {
		t.Fatal("Wait after Kill returned nil, want cached kill error")
	}
	if err := spt.Kill(); err != nil {
		t.Fatalf("second Kill: %v", err)
	}
	if proc.killN.Load() != 1 {
		t.Fatalf("second Kill called KillTree again (%d)", proc.killN.Load())
	}
}

func TestSandboxTransport_KillSkipsTreeWhenAlreadyExited(t *testing.T) {
	proc := newFakeProcess(2103)
	spt := newDirectSandboxTransport(t, proc, &fakeBackend{pids: []uint32{3103}})
	proc.finish(nil)
	if err := spt.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if err := spt.Kill(); err != nil {
		t.Fatalf("Kill after exit: %v", err)
	}
	if proc.killN.Load() != 0 {
		t.Fatalf("KillTree called %d times after process already exited", proc.killN.Load())
	}
}

func TestSandboxTransport_WaitCachedConcurrent(t *testing.T) {
	proc := newFakeProcess(2104)
	spt := newDirectSandboxTransport(t, proc, &fakeBackend{pids: []uint32{3104}})
	proc.finish(errors.New("exit 1"))
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = spt.Wait()
		}(i)
	}
	wg.Wait()
	if proc.waitN.Load() != 1 {
		t.Fatalf("proc.Wait called %d times, want 1", proc.waitN.Load())
	}
	for i := range errs {
		if errs[i] == nil || errs[i].Error() != errs[0].Error() {
			t.Fatalf("Wait[%d]=%v want %v", i, errs[i], errs[0])
		}
	}
}

func TestSandboxTransport_CloseWriteHalfClosesWithoutKill(t *testing.T) {
	proc := newFakeProcess(2105)
	fb := &fakeBackend{pids: []uint32{3105}}
	spt := newDirectSandboxTransport(t, proc, fb)
	if err := spt.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	if fb.closeN != 1 {
		t.Fatalf("pipe Close called %d times, want 1", fb.closeN)
	}
	if proc.killN.Load() != 0 {
		t.Fatal("CloseWrite killed process")
	}
	if _, err := spt.Write([]byte("x")); err == nil {
		t.Fatal("Write after CloseWrite succeeded")
	}
	_ = spt.Close()
	proc.finish(nil)
	_ = spt.Wait()
}

func TestBoundedLineReader(t *testing.T) {
	r := newBoundedLineReader(strings.NewReader("abc\ndef\n"), 5)
	buf := make([]byte, 16)
	if n, err := r.Read(buf); err != nil || string(buf[:n]) != "abc\ndef\n" {
		t.Fatalf("Read=(%q,%v)", string(buf[:n]), err)
	}
	long := newBoundedLineReader(strings.NewReader("1234567890"), 5)
	if _, err := long.Read(make([]byte, 16)); err == nil {
		t.Fatal("line exceeding max did not error")
	}
}

func TestSandboxTransport_CloseKillWaitConcurrentIdempotent(t *testing.T) {
	proc := newFakeProcess(2106)
	spt := newDirectSandboxTransport(t, proc, &fakeBackend{pids: []uint32{3106}})
	const n = 4
	var wg sync.WaitGroup
	closeErrs := make([]error, n)
	killErrs := make([]error, n)
	waitErrs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(3)
		go func(i int) { defer wg.Done(); closeErrs[i] = spt.Close() }(i)
		go func(i int) { defer wg.Done(); killErrs[i] = spt.Kill() }(i)
		go func(i int) { defer wg.Done(); waitErrs[i] = spt.Wait() }(i)
	}
	wg.Wait()
	for i := range closeErrs {
		if closeErrs[i] != nil {
			t.Fatalf("Close[%d]=%v", i, closeErrs[i])
		}
	}
	for i := range killErrs {
		if killErrs[i] != nil {
			t.Fatalf("Kill[%d]=%v", i, killErrs[i])
		}
	}
	if proc.killN.Load() != 1 {
		t.Fatalf("KillTree called %d times, want 1", proc.killN.Load())
	}
	if proc.waitN.Load() != 1 {
		t.Fatalf("proc.Wait called %d times, want 1", proc.waitN.Load())
	}
	for i := range waitErrs {
		if waitErrs[i] == nil || waitErrs[i].Error() != waitErrs[0].Error() {
			t.Fatalf("Wait[%d]=%v want cached %v", i, waitErrs[i], waitErrs[0])
		}
	}
	if err := spt.Close(); err != nil {
		t.Fatalf("Close repeat: %v", err)
	}
	if err := spt.Kill(); err != nil {
		t.Fatalf("Kill repeat: %v", err)
	}
	if err := spt.Wait(); err == nil || err.Error() != waitErrs[0].Error() {
		t.Fatalf("Wait repeat=%v want %v", err, waitErrs[0])
	}
}

type pipeFakeTrustVerifier struct{}

func (pipeFakeTrustVerifier) Verify(path string) (trust.TrustedExec, error) {
	return trust.TrustedExec{Path: path, SHA256: "fake"}, nil
}
