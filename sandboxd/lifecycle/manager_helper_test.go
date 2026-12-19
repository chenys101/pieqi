package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func testNowFunc() time.Time { return testNow }

type testEnv struct {
	m         *Manager
	proc      *FakeProcessController
	autostart *MemoryAutostartProvider
	probe     *FakeProbe
	root      string
	exe       string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	probe := &FakeProbe{User: "tester", PID: 100, Alive: map[int]bool{100: true}}
	proc := NewFakeProcessController()
	autostart := NewMemoryAutostartProvider(MechanismScheduledTask, "tester", testNowFunc)
	exe := filepath.Join(root, "sandboxd.exe")
	m, err := NewManager(Options{
		RootDir:        root,
		Probe:          probe,
		Process:        proc,
		Autostart:      autostart,
		Now:            testNowFunc,
		ExecutablePath: exe,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return &testEnv{m: m, proc: proc, autostart: autostart, probe: probe, root: root, exe: exe}
}

func (e *testEnv) spec() AutostartSpec {
	return AutostartSpec{
		User:           "tester",
		Mechanism:      MechanismScheduledTask,
		ExecutablePath: e.exe,
		Args:           []string{"--background"},
		DelayedStart:   true,
	}
}

func (e *testEnv) mustInstallConsent(t *testing.T) {
	t.Helper()
	if err := e.m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := e.m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
}

func blockingDrain(ctx context.Context, pid int, timeout time.Duration) error {
	<-ctx.Done()
	return ctx.Err()
}
