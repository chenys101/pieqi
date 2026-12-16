package installer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestRepairIdempotentAndRestoresMissingPayload(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	bundle := initialBundle(t)
	h.installAndConsent(t, bundle)
	before := h.state(t)
	if err := h.engine.Repair(ctx, ""); err != nil {
		t.Fatalf("Repair intact: %v", err)
	}
	acls1, _ := h.os.ListACLs()
	if err := h.engine.Repair(ctx, ""); err != nil {
		t.Fatalf("second Repair intact: %v", err)
	}
	acls2, _ := h.os.ListACLs()
	if len(acls1) != len(acls2) {
		t.Fatalf("repair duplicated ACLs: %d -> %d", len(acls1), len(acls2))
	}
	if after := h.state(t); after.Current.Version != before.Current.Version || after.State != InstallerInstalled {
		t.Fatalf("state changed by repair: %+v", after)
	}
	if data, ok := h.recordBytes(t, before.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("payload after repair = %q ok=%v", data, ok)
	}

	if err := h.os.RemoveAll(recordPath(h.installRoot, before.Current, "sandboxd.exe")); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.Repair(ctx, ""); !errors.Is(err, ErrRepairSourceRequired) {
		t.Fatalf("repair without bundle err = %v", err)
	}
	if err := h.engine.Repair(ctx, upgradeBundle(t, "0.2.0")); !errors.Is(err, lifecycle.ErrVersionIncompatible) {
		t.Fatalf("repair with wrong-version bundle err = %v", err)
	}
	if err := h.engine.Repair(ctx, bundle); err != nil {
		t.Fatalf("Repair restore: %v", err)
	}
	if data, ok := h.recordBytes(t, before.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("restored payload = %q ok=%v", data, ok)
	}
	if err := h.manager.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := h.engine.Repair(ctx, ""); !errors.Is(err, lifecycle.ErrRepairNotAllowed) {
		t.Fatalf("repair while running err = %v", err)
	}
}

func TestUninstallDrainTimeoutAbortIdempotentReaperAndReinstall(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	bundle := initialBundle(t)
	h.installAndConsent(t, bundle)
	st0 := h.state(t)
	if err := h.manager.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := h.manager.State().PID
	h.os.SeedACL(ACLRecord{Path: "C:/work/a", Principal: "attempt:t-old:1", Type: "allow", Rights: []string{"write"}})
	h.os.SeedACL(ACLRecord{Path: "C:/work/b", Principal: "host:admin", Type: "allow", Rights: []string{"read"}})
	h.os.SeedSID(SIDInfo{SID: "S-1-5-21-9-9-9-1", Name: "attempt-t-old", Principal: "attempt:t-old:1"})
	h.os.SeedSecretHolder(SecretHolder{Path: "C:/secret", Holder: "task:t-old:1"})

	h.proc.DrainFunc = func(ctx context.Context, pid int, timeout time.Duration) error {
		<-ctx.Done()
		return ctx.Err()
	}
	if err := h.engine.Uninstall(ctx, 20*time.Millisecond); !errors.Is(err, lifecycle.ErrDrainTimeout) {
		t.Fatalf("uninstall drain timeout err = %v", err)
	}
	if st := h.state(t); st.State != InstallerInstalled || st.Current.Version != st0.Current.Version {
		t.Fatalf("state mutated on uninstall abort: %+v", st)
	}
	if lc := h.manager.State(); lc.State != lifecycle.StateRunning || lc.PID != pid {
		t.Fatalf("lifecycle mutated on uninstall abort: %+v", lc)
	}
	if data, ok := h.recordBytes(t, st0.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("payload damaged on uninstall abort: %q ok=%v", data, ok)
	}
	h.proc.DrainFunc = nil

	if err := h.engine.Uninstall(ctx, time.Second); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if st := h.state(t); st.State != InstallerAbsent {
		t.Fatalf("state after uninstall = %+v", st)
	}
	if lc := h.manager.State(); lc.State != lifecycle.StateNotInstalled {
		t.Fatalf("lifecycle after uninstall = %+v", lc)
	}
	if info, _ := h.os.Stat(versionsDir(h.installRoot)); info.Exists {
		t.Fatal("versions dir left after uninstall")
	}
	if info, _ := h.os.Stat(statePath(h.installRoot)); info.Exists {
		t.Fatal("installer state file left after uninstall")
	}
	if sids, _ := h.os.ListSIDs(); len(sids) != 0 {
		t.Fatalf("SIDs left after uninstall/reaper: %+v", sids)
	}
	acls, _ := h.os.ListACLs()
	for _, a := range acls {
		if a.Principal == "attempt:t-old:1" {
			t.Fatalf("orphan attempt ACL not reaped: %+v", a)
		}
		if a.Principal == "host:admin" && cleanPath(a.Path) != cleanPath("C:/work/b") {
			t.Fatalf("non-attempt ACL damaged: %+v", a)
		}
	}
	holders, _ := h.os.ListSecretHolders()
	for _, hd := range holders {
		if hd.Holder == "task:t-old:1" {
			t.Fatalf("orphan secret holder not reaped: %+v", hd)
		}
	}
	if err := h.engine.Uninstall(ctx, time.Second); err != nil {
		t.Fatalf("idempotent second Uninstall: %v", err)
	}
	if err := h.engine.Install(ctx, bundle); err != nil {
		t.Fatalf("reinstall after uninstall: %v", err)
	}
	if st := h.state(t); st.State != InstallerInstalled || st.Current.Version != version.Version {
		t.Fatalf("state after reinstall = %+v", st)
	}
	if lc := h.manager.State(); lc.State != lifecycle.StateConsentRequired {
		t.Fatalf("lifecycle after reinstall = %+v", lc)
	}
}
