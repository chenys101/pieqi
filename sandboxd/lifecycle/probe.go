package lifecycle

// SystemProbe 抽象 OS 查询（当前用户/当前 PID/进程存活），便于在测试中注入 fake。
type SystemProbe interface {
	CurrentUser() (string, error)
	CurrentPID() int
	ProcessAlive(pid int) bool
}

// FakeProbe 是内存探针（测试用）。
type FakeProbe struct {
	User  string
	PID   int
	Alive map[int]bool
}

func (f *FakeProbe) CurrentUser() (string, error) {
	if f.User == "" {
		return "", ErrInvalidIdentity
	}
	return f.User, nil
}

func (f *FakeProbe) CurrentPID() int { return f.PID }

func (f *FakeProbe) ProcessAlive(pid int) bool {
	if f.Alive == nil {
		return false
	}
	return f.Alive[pid]
}

// OSProbe 是真实 OS 查询实现（平台文件 probe_windows.go / probe_other.go）。
type OSProbe struct{}
