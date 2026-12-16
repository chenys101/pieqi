package installer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestUpgradeDrainTimeoutAbortsAndKeepsOldVersion(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.installAndConsent(t, initialBundle(t))
	if err := h.manager.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := h.manager.State().PID
	h.proc.DrainFunc = func(ctx context.Context, pid int, timeout time.Duration) error {
		<-ctx.Done()
		return ctx.Err()
	}
	newBundle := upgradeBundle(t, "0.2.0")
	err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: 20 * time.Millisecond})
	if !errors.Is(err, lifecycle.ErrDrainTimeout) {
		t.Fatalf("drain timeout err = %v, want ErrDrainTimeout", err)
	}
	st := h.state(t)
	if st.Current.Version != version.Version || st.Previous != nil {
		t.Fatalf("state mutated on drain timeout: %+v", st)
	}
	lc := h.manager.State()
	if lc.State != lifecycle.StateRunning || lc.PID != pid || lc.InstalledVersion != version.Version {
		t.Fatalf("lifecycle mutated on drain timeout: %+v", lc)
	}
	if !h.proc.Alive(pid) {
		t.Fatal("old process killed on drain timeout")
	}
	if data, ok := h.recordBytes(t, st.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("old payload damaged: %q ok=%v", data, ok)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, "0.2.0")); info.Exists {
		t.Fatal("staged new version dir left behind after drain timeout")
	}
	h.proc.DrainFunc = nil
	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second}); err != nil {
		t.Fatalf("upgrade after drain timeout: %v", err)
	}
	if st := h.state(t); st.Current.Version != "0.2.0" {
		t.Fatalf("retry upgrade state = %+v", st)
	}
}

func TestUpgradeMaterializeAndStateSaveFailuresPreserveOldVersion(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.installAndConsent(t, initialBundle(t))
	old := h.state(t)
	newBundle := upgradeBundle(t, "0.2.0")

	h.os.SetFailIf(func(op, target string) error {
		if op == "write_file" && strings.Contains(target, "0.2.0") {
			return errors.New("injected upgrade payload failure")
		}
		return nil
	})
	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second}); err == nil {
		t.Fatal("expected upgrade materialize failure")
	}
	st := h.state(t)
	if st.Current.Version != old.Current.Version || st.Previous != nil {
		t.Fatalf("state changed on materialize failure: %+v", st)
	}
	if lc := h.manager.State(); lc.InstalledVersion != version.Version || lc.PreviousVersion != "" {
		t.Fatalf("lifecycle changed on materialize failure: %+v", lc)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, "0.2.0")); info.Exists {
		t.Fatal("new version dir not cleaned on materialize failure")
	}
	if data, ok := h.recordBytes(t, st.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("old payload damaged: %q ok=%v", data, ok)
	}
	h.os.ClearFailures()

	h.os.SetFailIf(func(op, target string) error {
		if op == "write_file" && strings.Contains(target, "installer-state.json.tmp") {
			return errors.New("injected upgrade state save failure")
		}
		return nil
	})
	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second}); err == nil {
		t.Fatal("expected upgrade state save failure")
	}
	st = h.state(t)
	if st.Current.Version != old.Current.Version || st.Previous != nil {
		t.Fatalf("state changed on save failure: %+v", st)
	}
	lc := h.manager.State()
	if lc.InstalledVersion != version.Version || lc.PreviousVersion != "" {
		t.Fatalf("lifecycle not compensated after state save failure: %+v", lc)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, "0.2.0")); info.Exists {
		t.Fatal("new version dir not cleaned after state save failure")
	}
	h.os.ClearFailures()
	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second}); err != nil {
		t.Fatalf("upgrade after clearing failures: %v", err)
	}
}

func TestRollbackCorruptPreviousPayloadFailsClosed(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.installAndConsent(t, initialBundle(t))
	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: upgradeBundle(t, "0.2.0"), Explicit: true, DrainTimeout: time.Second}); err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	st := h.state(t)
	if st.Previous == nil {
		t.Fatal("previous record missing")
	}
	if err := h.os.WriteFile(recordPath(h.installRoot, st.Previous, "sandboxd.exe"), []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := h.engine.Rollback(ctx, time.Second)
	if !errors.Is(err, ErrRollbackPayloadInvalid) {
		t.Fatalf("corrupt previous rollback err = %v, want ErrRollbackPayloadInvalid", err)
	}
	if after := h.state(t); after.Current.Version != "0.2.0" || after.Previous == nil || after.Previous.Version != version.Version {
		t.Fatalf("state changed on corrupt previous rollback: %+v", after)
	}
	if lc := h.manager.State(); lc.InstalledVersion != "0.2.0" {
		t.Fatalf("lifecycle changed on corrupt previous rollback: %+v", lc)
	}
}
