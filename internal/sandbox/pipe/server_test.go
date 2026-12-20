package pipe

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeBackend struct {
	mu          sync.Mutex
	connectN    int
	disconnectN int
	closeN      int
	writeN      int
	lastWrite   []byte
	connectErr  error
	connectHook func(ctx context.Context, n int) error
	pids        []uint32
	pidErr      error
}

func (f *fakeBackend) Connect(ctx context.Context) error {
	f.mu.Lock()
	f.connectN++
	n := f.connectN
	hook := f.connectHook
	err := f.connectErr
	f.mu.Unlock()
	if hook != nil {
		if herr := hook(ctx, n); herr != nil {
			return herr
		}
	}
	return err
}

func (f *fakeBackend) ClientPID() (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pidErr != nil {
		return 0, f.pidErr
	}
	idx := f.connectN - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(f.pids) {
		return 0, errors.New("fake: no pid")
	}
	return f.pids[idx], nil
}

func (f *fakeBackend) Disconnect() error {
	f.mu.Lock()
	f.disconnectN++
	f.mu.Unlock()
	return nil
}

func (f *fakeBackend) Write(ctx context.Context, p []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f.mu.Lock()
	f.writeN++
	f.lastWrite = append([]byte(nil), p...)
	f.mu.Unlock()
	return len(p), nil
}

func (f *fakeBackend) Close() error {
	f.mu.Lock()
	f.closeN++
	f.mu.Unlock()
	return nil
}

func TestBuildSDDL(t *testing.T) {
	sddl, err := BuildSDDL("S-1-5-18", "S-1-5-19")
	if err != nil {
		t.Fatalf("BuildSDDL: %v", err)
	}
	want := "D:P(A;;FA;;;BA)(A;;FA;;;S-1-5-18)(A;;GR;;;S-1-5-19)"
	if sddl != want {
		t.Fatalf("sddl=%q want %q", sddl, want)
	}
	if _, err := BuildSDDL("", "S-1-5-19"); err == nil {
		t.Fatal("empty user SID must fail")
	}
	if _, err := BuildSDDL("not-a-sid", "S-1-5-19"); err == nil {
		t.Fatal("invalid user SID must fail")
	}
	if _, err := BuildSDDL("S-1-5-18", ""); err == nil {
		t.Fatal("empty sandbox SID must fail")
	}
}

func TestWaitForClient_RejectThenReuse(t *testing.T) {
	fb := &fakeBackend{pids: []uint32{111, 222}}
	srv := newServerWithBackend(`\.\pipe\test`, Config{}, fb)
	rejects := 0
	verify := func(ci ClientInfo) error {
		if ci.PID == 111 {
			rejects++
			return errors.New("not our broker")
		}
		return nil
	}
	info, err := srv.WaitForClient(context.Background(), verify)
	if err != nil {
		t.Fatalf("WaitForClient: %v", err)
	}
	if info.PID != 222 {
		t.Fatalf("pid=%d want 222", info.PID)
	}
	if rejects != 1 || fb.connectN != 2 || fb.disconnectN != 1 {
		t.Fatalf("rejects=%d connectN=%d disconnectN=%d, want 1/2/1", rejects, fb.connectN, fb.disconnectN)
	}
}

func TestWaitForClient_ContextCancelPropagates(t *testing.T) {
	fb := &fakeBackend{connectHook: func(ctx context.Context, n int) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	srv := newServerWithBackend(`\.\pipe\test`, Config{}, fb)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := srv.WaitForClient(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v want context.DeadlineExceeded", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("cancel took too long: %v", time.Since(start))
	}
}

func TestServer_WriteAndClose(t *testing.T) {
	fb := &fakeBackend{pids: []uint32{7}}
	srv := newServerWithBackend(`\.\pipe\test`, Config{}, fb)
	if _, err := srv.WaitForClient(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	n, err := srv.Write([]byte("abc"))
	if err != nil || n != 3 {
		t.Fatalf("Write=(%d,%v) want (3,nil)", n, err)
	}
	if string(fb.lastWrite) != "abc" || fb.writeN != 1 {
		t.Fatalf("lastWrite=%q writeN=%d", fb.lastWrite, fb.writeN)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := srv.WriteContext(ctx, []byte("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("WriteContext canceled err=%v want context.Canceled", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Close idempotent: %v", err)
	}
	if fb.closeN != 1 {
		t.Fatalf("backend Close called %d times, want 1", fb.closeN)
	}
	if _, err := srv.Write([]byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Write after Close err=%v want ErrClosed", err)
	}
	if _, err := srv.WaitForClient(context.Background(), nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("WaitForClient after Close err=%v want ErrClosed", err)
	}
}

func TestRandomPipeName(t *testing.T) {
	a, err := RandomPipeName()
	if err != nil {
		t.Fatal(err)
	}
	b, err := RandomPipeName()
	if err != nil {
		t.Fatal(err)
	}
	prefix := string([]byte{92, 92, '.', 92}) + "pipe" + string([]byte{92}) + "pieqi-acp-"
	if !strings.HasPrefix(a, prefix) || len(a) != len(prefix)+32 {
		t.Fatalf("unexpected pipe name %q (want prefix %q)", a, prefix)
	}
	if a == b {
		t.Fatalf("random pipe names collided: %q", a)
	}
}
