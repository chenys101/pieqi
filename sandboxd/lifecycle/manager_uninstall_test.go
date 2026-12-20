package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUninstallDrainTimeoutAbortAndIdempotentCleanup(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.mustInstallConsent(t)
	if err := e.m.EnableAutostart(ctx, e.spec()); err != nil {
		t.Fatalf("EnableAutostart: %v", err)
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := e.m.State().PID

	// drain 超时：卸载 abort，保持 running/自启/payload/consent。
	e.proc.DrainFunc = blockingDrain
	if err := e.m.Uninstall(ctx, 20*time.Millisecond); !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("Uninstall timeout err=%v, want ErrDrainTimeout", err)
	}
	st := e.m.State()
	if st.State != StateRunning || st.PID != pid || st.Consent == nil {
		t.Fatalf("after uninstall abort state = %+v", st)
	}
	if !e.proc.Alive(pid) {
		t.Fatal("process should still be alive after uninstall abort")
	}
	if _, ok, _ := e.autostart.Status(ctx, "tester"); !ok {
		t.Fatal("autostart should remain after uninstall abort")
	}
	if _, err := os.Stat(filepath.Join(e.root, "payload", "manifest.json")); err != nil {
		t.Fatalf("payload should remain after uninstall abort: %v", err)
	}

	// 正常卸载：排空停止 -> 注销自启 -> 清 payload/状态 -> not_installed。
	e.proc.DrainFunc = nil
	if err := e.m.Uninstall(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	st = e.m.State()
	if st.State != StateNotInstalled || st.PID != 0 || st.Consent != nil || st.InstalledVersion != "" {
		t.Fatalf("after Uninstall state = %+v", st)
	}
	if e.proc.Alive(pid) {
		t.Fatal("process alive after uninstall")
	}
	if _, ok, _ := e.autostart.Status(ctx, "tester"); ok {
		t.Fatal("autostart still registered after uninstall")
	}
	if _, err := os.Stat(filepath.Join(e.root, "payload")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("payload dir should be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "lifecycle-state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file should be removed, err=%v", err)
	}

	// 重复卸载幂等。
	if err := e.m.Uninstall(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("repeat Uninstall: %v", err)
	}
	if err := e.m.Uninstall(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("repeat Uninstall 2: %v", err)
	}
	if e.m.State().State != StateNotInstalled {
		t.Fatalf("state after repeat uninstall = %+v", e.m.State())
	}

	// 重开管理器仍为 not_installed，重复卸载幂等。
	if err := e.m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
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
		t.Fatalf("reopen NewManager: %v", err)
	}
	defer m2.Close()
	if m2.State().State != StateNotInstalled {
		t.Fatalf("reopened state = %+v", m2.State())
	}
	if err := m2.Uninstall(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("reopened Uninstall: %v", err)
	}
}

func TestUninstallFromConsentRequiredAndRepair(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	if err := e.m.Repair(ctx); !errors.Is(err, ErrRepairNotAllowed) {
		t.Fatalf("Repair before install err=%v", err)
	}
	if err := e.m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := e.m.Repair(ctx); err != nil {
		t.Fatalf("Repair in consent_required: %v", err)
	}
	if e.m.State().State != StateConsentRequired {
		t.Fatalf("repair changed consent_required: %+v", e.m.State())
	}
	if err := e.m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
	if err := e.m.Repair(ctx); err != nil {
		t.Fatalf("Repair in installed: %v", err)
	}
	if e.m.State().State != StateInstalled {
		t.Fatalf("repair installed state = %+v", e.m.State())
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := e.m.Repair(ctx); !errors.Is(err, ErrRepairNotAllowed) {
		t.Fatalf("Repair while running err=%v", err)
	}
	if err := e.m.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := e.m.Repair(ctx); err != nil {
		t.Fatalf("Repair in stopped: %v", err)
	}
	if e.m.State().State != StateInstalled {
		t.Fatalf("repair stopped state = %+v", e.m.State())
	}

	e2 := newTestEnv(t)
	if err := e2.m.Install(); err != nil {
		t.Fatalf("Install 2: %v", err)
	}
	if err := e2.m.Uninstall(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("Uninstall from consent_required: %v", err)
	}
	if e2.m.State().State != StateNotInstalled {
		t.Fatalf("state = %+v", e2.m.State())
	}
	if _, err := os.Stat(filepath.Join(e2.root, "payload")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("payload not removed: %v", err)
	}
}
