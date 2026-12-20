package agent

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/agent/transport"
	"pieqi/internal/config"

	acp "github.com/coder/acp-go-sdk"
)

// blockedWriteTransport blocks Write until CloseWrite/Close/Kill is called,
// simulating an SDK write stuck behind a non-draining transport.
type blockedWriteTransport struct {
	writeStarted chan struct{}
	unblock      chan struct{}
	startOnce    sync.Once
	unblockOnce  sync.Once
	waitOnce     sync.Once
	waitDone     chan struct{}
	closeCount   atomic.Int32
	closeWrite   atomic.Int32
	killCount    atomic.Int32
}

func newBlockedWriteTransport() *blockedWriteTransport {
	return &blockedWriteTransport{
		writeStarted: make(chan struct{}),
		unblock:      make(chan struct{}),
		waitDone:     make(chan struct{}),
	}
}

func (t *blockedWriteTransport) finish() {
	t.waitOnce.Do(func() { close(t.waitDone) })
}

func (t *blockedWriteTransport) Read(p []byte) (int, error) {
	<-t.waitDone
	return 0, io.EOF
}

func (t *blockedWriteTransport) Write(p []byte) (int, error) {
	t.startOnce.Do(func() { close(t.writeStarted) })
	<-t.unblock
	return 0, io.ErrClosedPipe
}

func (t *blockedWriteTransport) CloseWrite() error {
	t.closeWrite.Add(1)
	t.unblockOnce.Do(func() { close(t.unblock) })
	t.finish()
	return nil
}

func (t *blockedWriteTransport) Close() error {
	t.closeCount.Add(1)
	t.unblockOnce.Do(func() { close(t.unblock) })
	t.finish()
	return nil
}

func (t *blockedWriteTransport) Kill() error {
	t.killCount.Add(1)
	t.unblockOnce.Do(func() { close(t.unblock) })
	t.finish()
	return nil
}

func (t *blockedWriteTransport) Wait() error {
	<-t.waitDone
	return nil
}

var _ transport.Transport = (*blockedWriteTransport)(nil)
var _ transport.HalfCloser = (*blockedWriteTransport)(nil)

type blockingCloseSessionConn struct {
	acpConn // 仅使用 CloseSession/Done，其余方法不会被调用
	tr      transport.Transport
	done    chan struct{}
}

func (c *blockingCloseSessionConn) CloseSession(ctx context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	_, err := c.tr.Write([]byte(`{"jsonrpc":"2.0","method":"session/close"}`))
	return acp.CloseSessionResponse{}, err
}

func (c *blockingCloseSessionConn) Done() <-chan struct{} { return c.done }

// TestClose_BoundedWhenWriteBlocked 传输 Write 阻塞时 Close 仍需在 CloseSession
// 上限（3s）附近返回：CloseSession 不能同步死等，随后 CloseWrite 打断阻塞写并收尾。
func TestClose_BoundedWhenWriteBlocked(t *testing.T) {
	tr := newBlockedWriteTransport()
	conn := &blockingCloseSessionConn{tr: tr, done: make(chan struct{})}
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	a.tr = tr
	a.conn = conn
	a.started = true
	go a.watchExit()

	start := time.Now()
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	elapsed := time.Since(start)

	select {
	case <-tr.writeStarted:
	default:
		t.Fatal("CloseSession did not attempt a write; test did not exercise blocked Write")
	}
	if elapsed > closeSessionWait+500*time.Millisecond {
		t.Fatalf("Close took %v, want <= ~%v with blocked Write", elapsed, closeSessionWait)
	}
	if tr.closeWrite.Load() == 0 {
		t.Fatal("Close did not call HalfCloser.CloseWrite")
	}
	select {
	case <-a.Done():
	default:
		t.Fatal("Done() not closed after Close")
	}
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

// closeCountTransport 用于并发幂等 Close 测试；Close/Kill 线程安全且计数。
type closeCountTransport struct {
	waitDone   chan struct{}
	closeCalls atomic.Int32
	killCalls  atomic.Int32
	waitOnce   sync.Once
}

func newCloseCountTransport() *closeCountTransport {
	t := &closeCountTransport{waitDone: make(chan struct{})}
	close(t.waitDone) // 模拟进程已退出：Close 的等 done 分支立即返回
	return t
}

func (t *closeCountTransport) Read(p []byte) (int, error)  { return 0, io.EOF }
func (t *closeCountTransport) Write(p []byte) (int, error) { return len(p), nil }
func (t *closeCountTransport) Close() error                { t.closeCalls.Add(1); return nil }
func (t *closeCountTransport) Kill() error                 { t.killCalls.Add(1); return nil }
func (t *closeCountTransport) Wait() error {
	<-t.waitDone
	return nil
}

func TestClose_ConcurrentIdempotent(t *testing.T) {
	tr := newCloseCountTransport()
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	a.tr = tr
	a.markDone() // 进程已退出

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = a.Close(context.Background())
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Close[%d]=%v", i, err)
		}
	}
	if tr.closeCalls.Load() < 1 {
		t.Fatal("transport Close was never called")
	}
	select {
	case <-a.Done():
	default:
		t.Fatal("Done() not closed after concurrent Close")
	}
}

// eofTransport 让 initialize 握手立即读到 EOF，用于验证 init/auth 失败路径释放传输。
type eofTransport struct {
	waitDone   chan struct{}
	closeCalls atomic.Int32
	killCalls  atomic.Int32
	waitOnce   sync.Once
}

func newEOFTransport() *eofTransport {
	return &eofTransport{waitDone: make(chan struct{})}
}

func (t *eofTransport) finish() { t.waitOnce.Do(func() { close(t.waitDone) }) }
func (t *eofTransport) Read(p []byte) (int, error) {
	return 0, io.EOF
}
func (t *eofTransport) Write(p []byte) (int, error) { return len(p), nil }
func (t *eofTransport) Close() error {
	t.closeCalls.Add(1)
	t.finish()
	return nil
}
func (t *eofTransport) Kill() error {
	t.killCalls.Add(1)
	t.finish()
	return nil
}
func (t *eofTransport) Wait() error {
	<-t.waitDone
	return nil
}

func TestStart_InitFailureReleasesTransport(t *testing.T) {
	tr := newEOFTransport()
	a := NewACPAgent(config.ACPConfig{
		AgentType:    "fake-acp",
		SpawnCommand: []string{"fake-acp"},
		InitTimeout:  2 * time.Second,
	}, nil)
	a.transportFactory = func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		return tr, nil
	}

	if err := a.Start(context.Background()); err == nil {
		t.Fatal("Start with EOF transport returned nil, want initialize failure")
	}
	select {
	case <-a.Done():
	default:
		t.Fatal("Done() not closed after init failure")
	}
	if tr.closeCalls.Load() < 1 {
		t.Fatal("transport Close not called on init failure")
	}
	if tr.killCalls.Load() < 1 {
		t.Fatal("transport Kill not called on init failure (EOF tears connection down)")
	}
}
