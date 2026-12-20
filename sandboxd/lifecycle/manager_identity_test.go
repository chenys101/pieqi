package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestManagerRejectsSystemAndNonCurrentIdentity(t *testing.T) {
	// 当前用户本身是系统账户：拒绝启动管理器。
	root := t.TempDir()
	probe := &FakeProbe{User: `NT AUTHORITY\SYSTEM`, PID: 100, Alive: map[int]bool{100: true}}
	if _, err := NewManager(Options{RootDir: root, Probe: probe, Process: NewFakeProcessController(), Now: testNowFunc}); !errors.Is(err, ErrSystemIdentityForbidden) {
		t.Fatalf("system current user err=%v, want ErrSystemIdentityForbidden", err)
	}

	// 显式服务账户配置：拒绝。
	probe2 := &FakeProbe{User: "tester", PID: 100, Alive: map[int]bool{100: true}}
	root2 := t.TempDir()
	if _, err := NewManager(Options{
		RootDir:  root2,
		Probe:    probe2,
		Identity: &IdentityConfig{User: "tester", IsService: true},
		Process:  NewFakeProcessController(),
		Now:      testNowFunc,
	}); !errors.Is(err, ErrSystemIdentityForbidden) {
		t.Fatalf("service identity err=%v, want ErrSystemIdentityForbidden", err)
	}
	if _, err := NewManager(Options{
		RootDir:  root2,
		Probe:    probe2,
		Identity: &IdentityConfig{User: "other"},
		Process:  NewFakeProcessController(),
		Now:      testNowFunc,
	}); !errors.Is(err, ErrNonCurrentUser) {
		t.Fatalf("other identity err=%v, want ErrNonCurrentUser", err)
	}
	if _, err := NewManager(Options{
		RootDir:  root2,
		Probe:    probe2,
		Identity: &IdentityConfig{User: "LocalSystem"},
		Process:  NewFakeProcessController(),
		Now:      testNowFunc,
	}); !errors.Is(err, ErrSystemIdentityForbidden) {
		t.Fatalf("LocalSystem identity err=%v, want ErrSystemIdentityForbidden", err)
	}

	m, err := NewManager(Options{
		RootDir:   t.TempDir(),
		Probe:     probe2,
		Identity:  &IdentityConfig{User: "TESTER"},
		Process:   NewFakeProcessController(),
		Autostart: NewMemoryAutostartProvider(MechanismScheduledTask, "tester", testNowFunc),
		Now:       testNowFunc,
	})
	if err != nil {
		t.Fatalf("valid identity manager: %v", err)
	}
	defer m.Close()

	// 未同意/非法用户的自启 spec 在 Manager 层被拒。
	ctx := context.Background()
	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
	exe := filepath.Join(t.TempDir(), "sandboxd.exe")
	cases := []struct {
		spec AutostartSpec
		want error
	}{
		{AutostartSpec{User: "other", Mechanism: MechanismScheduledTask, ExecutablePath: exe}, ErrNonCurrentUser},
		{AutostartSpec{User: `NT AUTHORITY\SYSTEM`, Mechanism: MechanismScheduledTask, ExecutablePath: exe}, ErrSystemIdentityForbidden},
		{AutostartSpec{User: "tester", Mechanism: MechanismScheduledTask, ExecutablePath: "relative.exe"}, ErrInvalidAutostartSpec},
		{AutostartSpec{User: "tester", Mechanism: MechanismRunKey, ExecutablePath: exe}, ErrInvalidAutostartSpec},
	}
	for i, tc := range cases {
		if err := m.EnableAutostart(ctx, tc.spec); !errors.Is(err, tc.want) {
			t.Fatalf("case %d err=%v, want %v", i, err, tc.want)
		}
	}
}

func TestManagerSingleInstanceAndConcurrentStart(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.mustInstallConsent(t)

	// 同根目录第二个管理器因单实例锁被拒。
	if _, err := NewManager(Options{
		RootDir:        e.root,
		Probe:          e.probe,
		Process:        NewFakeProcessController(),
		Autostart:      NewMemoryAutostartProvider(MechanismScheduledTask, "tester", testNowFunc),
		Now:            testNowFunc,
		ExecutablePath: e.exe,
	}); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second manager err=%v, want ErrAlreadyRunning", err)
	}

	// 并发 Start 只创建一个进程。
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- e.m.Start(ctx)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Start: %v", err)
		}
	}
	if e.proc.StartCount() != 1 {
		t.Fatalf("StartCount = %d, want 1", e.proc.StartCount())
	}
	if e.m.State().State != StateRunning {
		t.Fatalf("state = %+v", e.m.State())
	}

	// Close 释放锁后，同根目录可重新获取并保留状态。
	if err := e.m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	m2, err := NewManager(Options{
		RootDir:        e.root,
		Probe:          e.probe,
		Process:        NewFakeProcessController(),
		Autostart:      NewMemoryAutostartProvider(MechanismScheduledTask, "tester", testNowFunc),
		Now:            testNowFunc,
		ExecutablePath: e.exe,
	})
	if err != nil {
		t.Fatalf("reopen manager: %v", err)
	}
	defer m2.Close()
	// 新 controller 中旧 PID 已死，reconcile 后应为 stopped。
	if st := m2.State(); st.State != StateStopped || st.Consent == nil {
		t.Fatalf("reopened state = %+v", st)
	}
}

func TestManagerCorruptStateRecoveryFailClosed(t *testing.T) {
	root := t.TempDir()
	probe := &FakeProbe{User: "tester", PID: 100, Alive: map[int]bool{100: true}}
	if err := os.WriteFile(filepath.Join(root, "lifecycle-state.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	proc := NewFakeProcessController()
	autostart := NewMemoryAutostartProvider(MechanismScheduledTask, "tester", testNowFunc)
	m, err := NewManager(Options{
		RootDir:        root,
		Probe:          probe,
		Process:        proc,
		Autostart:      autostart,
		Now:            testNowFunc,
		ExecutablePath: filepath.Join(root, "sandboxd.exe"),
	})
	if err != nil {
		t.Fatalf("NewManager with corrupt state: %v", err)
	}
	defer m.Close()
	if !m.RecoveredFromCorruption() {
		t.Fatal("RecoveredFromCorruption = false")
	}
	if st := m.State(); st.State != StateNotInstalled || st.Consent != nil {
		t.Fatalf("recovered state = %+v", st)
	}
	ctx := context.Background()
	if err := m.Start(ctx); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Start after corrupt recovery err=%v", err)
	}
	if err := m.EnableAutostart(ctx, AutostartSpec{User: "tester", Mechanism: MechanismScheduledTask, ExecutablePath: filepath.Join(root, "sandboxd.exe")}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("EnableAutostart after corrupt recovery err=%v", err)
	}
	if autostart.RegisterCount() != 0 || proc.StartCount() != 0 {
		t.Fatal("corrupt recovery must not start/autostart")
	}
}
