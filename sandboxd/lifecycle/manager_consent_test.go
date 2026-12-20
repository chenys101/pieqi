package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConsentGateInstallStartAutostartRevoke(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	if got := e.m.State().State; got != StateNotInstalled {
		t.Fatalf("initial state = %s", got)
	}
	if err := e.m.Start(ctx); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Start before install err=%v", err)
	}
	if err := e.m.EnableAutostart(ctx, e.spec()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("EnableAutostart before install err=%v", err)
	}

	if err := e.m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	st := e.m.State()
	if st.State != StateConsentRequired || st.Consent != nil || st.InstalledVersion == "" {
		t.Fatalf("after Install state = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(e.root, "payload", "manifest.json")); err != nil {
		t.Fatalf("payload manifest missing after install: %v", err)
	}
	if err := e.m.Start(ctx); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("Start without consent err=%v, want ErrConsentRequired", err)
	}
	if err := e.m.EnableAutostart(ctx, e.spec()); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("EnableAutostart without consent err=%v, want ErrConsentRequired", err)
	}
	if e.autostart.RegisterCount() != 0 {
		t.Fatalf("autostart registered without consent: %d", e.autostart.RegisterCount())
	}
	if e.proc.StartCount() != 0 {
		t.Fatalf("process started without consent: %d", e.proc.StartCount())
	}
	if err := e.m.GrantConsent(ConsentVersion+1, testNow); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("GrantConsent wrong version err=%v", err)
	}
	if err := e.m.GrantConsent(ConsentVersion, testNow.Add(time.Hour)); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("GrantConsent future time err=%v", err)
	}
	if err := e.m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
	st = e.m.State()
	if st.State != StateInstalled || st.Consent == nil || st.Consent.User != "tester" || st.Consent.Version != ConsentVersion || !st.Consent.GrantedAt.Equal(testNow) {
		t.Fatalf("after GrantConsent state = %+v", st)
	}
	if err := e.m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent idempotent: %v", err)
	}
	if err := e.m.EnableAutostart(ctx, e.spec()); err != nil {
		t.Fatalf("EnableAutostart: %v", err)
	}
	if _, ok, _ := e.autostart.Status(ctx, "tester"); !ok {
		t.Fatal("autostart not registered after consent")
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := e.m.State().PID
	if e.m.State().State != StateRunning || pid <= 0 || !e.proc.Alive(pid) {
		t.Fatalf("after Start state = %+v", e.m.State())
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start idempotent: %v", err)
	}
	if e.proc.StartCount() != 1 {
		t.Fatalf("StartCount = %d, want 1", e.proc.StartCount())
	}
	if err := e.m.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if e.m.State().State != StateStopped || e.proc.Alive(pid) {
		t.Fatalf("after Stop state = %+v alive=%v", e.m.State(), e.proc.Alive(pid))
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("restart: %v", err)
	}
	pid2 := e.m.State().PID
	if err := e.m.RevokeConsent(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("RevokeConsent: %v", err)
	}
	st = e.m.State()
	if st.State != StateConsentRequired || st.Consent != nil || st.PID != 0 || st.AutostartRegistered {
		t.Fatalf("after RevokeConsent state = %+v", st)
	}
	if e.proc.Alive(pid2) {
		t.Fatal("process still alive after revoke consent")
	}
	if _, ok, _ := e.autostart.Status(ctx, "tester"); ok {
		t.Fatal("autostart still registered after revoke consent")
	}
	if err := e.m.Start(ctx); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("Start after revoke err=%v", err)
	}
	if err := e.m.EnableAutostart(ctx, e.spec()); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("EnableAutostart after revoke err=%v", err)
	}
}

func TestDeclineConsentAndRevokeDrainTimeoutForcesStop(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	if err := e.m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := e.m.DeclineConsent(ctx); err != nil {
		t.Fatalf("DeclineConsent: %v", err)
	}
	st := e.m.State()
	if st.State != StateConsentRequired || st.Consent != nil || st.AutostartRegistered || st.PID != 0 {
		t.Fatalf("after decline state = %+v", st)
	}
	if err := e.m.Start(ctx); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("Start after decline err=%v", err)
	}

	e2 := newTestEnv(t)
	e2.mustInstallConsent(t)
	if err := e2.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := e2.m.State().PID
	e2.proc.DrainFunc = blockingDrain
	if err := e2.m.RevokeConsent(ctx, 20*time.Millisecond); err != nil {
		t.Fatalf("RevokeConsent with drain timeout: %v", err)
	}
	st = e2.m.State()
	if st.State != StateConsentRequired || st.Consent != nil || st.PID != 0 {
		t.Fatalf("after forced revoke state = %+v", st)
	}
	if e2.proc.Alive(pid) {
		t.Fatal("process should be force stopped on revoke timeout")
	}
	if e2.proc.StopCount() == 0 {
		t.Fatal("expected force Stop call")
	}
}
