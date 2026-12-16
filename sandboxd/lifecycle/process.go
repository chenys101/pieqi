package lifecycle

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// DefaultDrainTimeout 是 drain 默认超时（调用方传 <=0 时使用）。
const DefaultDrainTimeout = 30 * time.Second

// ProcessSpec 描述后台进程启动规格（仅交给注入的 controller，不执行真实命令）。
type ProcessSpec struct {
	ExecutablePath string   `json:"executable_path"`
	Args           []string `json:"args,omitempty"`
	User           string   `json:"user"`
}

// ProcessController 抽象后台进程启停/排空/存活查询。
// 真实实现留 M5-2b/M5-3；本票只用 Fake 与 Unavailable（不执行真实进程操作）。
type ProcessController interface {
	Start(ctx context.Context, spec ProcessSpec) (pid int, err error)
	Drain(ctx context.Context, pid int, timeout time.Duration) error
	Stop(ctx context.Context, pid int) error
	Alive(pid int) bool
}

// UnavailableProcessController 是 fail-closed 占位：任何真实启停都返回禁用错误。
type UnavailableProcessController struct{}

func (UnavailableProcessController) Start(ctx context.Context, spec ProcessSpec) (int, error) {
	return 0, ErrSystemMutationDisabled
}
func (UnavailableProcessController) Drain(ctx context.Context, pid int, timeout time.Duration) error {
	return ErrSystemMutationDisabled
}
func (UnavailableProcessController) Stop(ctx context.Context, pid int) error {
	return ErrSystemMutationDisabled
}
func (UnavailableProcessController) Alive(pid int) bool { return false }

// FakeProcessController 是内存进程控制器（测试用；可注入 DrainFunc 模拟超时/阻塞）。
type FakeProcessController struct {
	mu        sync.Mutex
	nextPID   int
	alive     map[int]bool
	DrainFunc func(ctx context.Context, pid int, timeout time.Duration) error
	FailStart error
	starts    []ProcessSpec
	drains    []int
	stops     []int
}

// NewFakeProcessController 创建 fake 进程控制器。
func NewFakeProcessController() *FakeProcessController {
	return &FakeProcessController{nextPID: 1000, alive: make(map[int]bool)}
}

func (f *FakeProcessController) Start(ctx context.Context, spec ProcessSpec) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailStart != nil {
		return 0, f.FailStart
	}
	if f.nextPID == 0 {
		f.nextPID = 1000
	}
	pid := f.nextPID
	f.nextPID++
	f.alive[pid] = true
	f.starts = append(f.starts, spec)
	return pid, nil
}

func (f *FakeProcessController) Drain(ctx context.Context, pid int, timeout time.Duration) error {
	f.mu.Lock()
	f.drains = append(f.drains, pid)
	fn := f.DrainFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, pid, timeout)
	}
	return nil
}

func (f *FakeProcessController) Stop(ctx context.Context, pid int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, pid)
	delete(f.alive, pid)
	return nil
}

func (f *FakeProcessController) Alive(pid int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive[pid]
}

// SetAlive 设置某个 PID 的存活状态（测试陈旧 PID/对账用）。
func (f *FakeProcessController) SetAlive(pid int, alive bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if alive {
		f.alive[pid] = true
	} else {
		delete(f.alive, pid)
	}
}

// StartCount 返回 Start 成功次数。
func (f *FakeProcessController) StartCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts)
}

// LastStart 返回最后一次 Start 的规格。
func (f *FakeProcessController) LastStart() (ProcessSpec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.starts) == 0 {
		return ProcessSpec{}, false
	}
	return f.starts[len(f.starts)-1], true
}

// DrainCount 返回 Drain 调用次数。
func (f *FakeProcessController) DrainCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.drains)
}

// StopCount 返回 Stop 调用次数。
func (f *FakeProcessController) StopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.stops)
}

// drainTimeoutError 模拟等待排空超时的 helper（测试可用）。
func drainWaitUntilContext(ctx context.Context, pid int, timeout time.Duration) error {
	select {
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("%w: pid %d", ErrDrainTimeout, pid)
		}
		return ctx.Err()
	case <-time.After(timeout):
		return fmt.Errorf("%w: pid %d", ErrDrainTimeout, pid)
	}
}
