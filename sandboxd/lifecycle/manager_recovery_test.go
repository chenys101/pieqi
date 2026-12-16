package lifecycle

import (
	"context"
	"errors"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestManagerStalePIDRecoveryAndProcessExit(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.mustInstallConsent(t)
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	oldPID := e.m.State().PID
	if err := e.m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 新 controller 中旧 PID 不存活 → 恢复为 stopped，保留同意。
	proc2 := NewFakeProcessController()
	autostart2 := NewMemoryAutostartProvider(MechanismScheduledTask, "tester", testNowFunc)
	m2, err := NewManager(Options{
		RootDir:        e.root,
		Probe:          e.probe,
		Process:        proc2,
		Autostart:      autostart2,
		Now:            testNowFunc,
		ExecutablePath: e.exe,
	})
	if err != nil {
		t.Fatalf("NewManager after crash: %v", err)
	}
	st := m2.State()
	if st.State != StateStopped || st.PID != 0 || st.Consent == nil || st.LastError != "stale_pid_recovered" {
		t.Fatalf("stale PID recovery state = %+v", st)
	}
	if proc2.Alive(oldPID) {
		t.Fatal("old pid should not be alive in new controller")
	}
	if err := m2.Start(ctx); err != nil {
		t.Fatalf("Start after stale recovery: %v", err)
	}
	pid := m2.State().PID
	if pid <= 0 {
		t.Fatalf("new pid invalid: %d", pid)
	}
	if err := m2.ProcessExit(9999); err == nil {
		t.Fatal("ProcessExit with wrong pid should fail")
	}
	if err := m2.ProcessExit(pid); err != nil {
		t.Fatalf("ProcessExit: %v", err)
	}
	if m2.State().State != StateStopped || m2.State().PID != 0 {
		t.Fatalf("after ProcessExit state = %+v", m2.State())
	}
	if err := m2.ProcessExit(pid); !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("second ProcessExit err=%v", err)
	}
	if err := m2.Close(); err != nil {
		t.Fatalf("Close m2: %v", err)
	}

	// 陈旧 draining（PID 已死）→ stopped。
	store, err := NewStore(e.root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	consent := &ConsentRecord{Version: ConsentVersion, User: "tester", GrantedAt: testNow}
	stale := PersistedState{
		SchemaVersion:         SchemaVersion,
		State:                 StateDraining,
		InstalledVersion:      version.Version,
		ContractVersion:       version.ContractVersion(),
		PID:                   777,
		Consent:               consent,
		LastError:             "draining",
		AutostartMechanism:    MechanismScheduledTask,
		AutostartRegistered:   true,
		AutostartExecutable:   e.exe,
		AutostartDelayedStart: true,
	}
	if err := store.Save(stale); err != nil {
		t.Fatalf("save stale draining: %v", err)
	}
	proc3 := NewFakeProcessController()
	m3, err := NewManager(Options{RootDir: e.root, Probe: e.probe, Process: proc3, Now: testNowFunc, ExecutablePath: e.exe})
	if err != nil {
		t.Fatalf("NewManager stale draining: %v", err)
	}
	if st := m3.State(); st.State != StateStopped || st.PID != 0 {
		t.Fatalf("stale draining recovery = %+v", st)
	}
	_ = m3.Close()

	// 进程仍存活：保持 running。
	alive := stale
	alive.State = StateRunning
	alive.PID = 555
	if err := store.Save(alive); err != nil {
		t.Fatalf("save alive running: %v", err)
	}
	proc4 := NewFakeProcessController()
	proc4.SetAlive(555, true)
	m4, err := NewManager(Options{RootDir: e.root, Probe: e.probe, Process: proc4, Now: testNowFunc, ExecutablePath: e.exe})
	if err != nil {
		t.Fatalf("NewManager alive running: %v", err)
	}
	if st := m4.State(); st.State != StateRunning || st.PID != 555 {
		t.Fatalf("alive running state = %+v", st)
	}
	_ = m4.Close()

	// 无同意记录的 running 陈旧 PID → consent_required 且清空 consent（fail-closed）。
	noConsent := stale
	noConsent.State = StateRunning
	noConsent.PID = 888
	noConsent.Consent = nil
	if err := store.Save(noConsent); err != nil {
		t.Fatalf("save stale no-consent: %v", err)
	}
	proc5 := NewFakeProcessController()
	m5, err := NewManager(Options{RootDir: e.root, Probe: e.probe, Process: proc5, Now: testNowFunc, ExecutablePath: e.exe})
	if err != nil {
		t.Fatalf("NewManager stale no-consent: %v", err)
	}
	if st := m5.State(); st.State != StateConsentRequired || st.Consent != nil || st.PID != 0 {
		t.Fatalf("stale no-consent recovery = %+v", st)
	}
	_ = m5.Close()
}
