package installer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestUpgradeExplicitDrainRollbackFlow(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.installAndConsent(t, initialBundle(t))
	before := h.state(t)
	newBundle := upgradeBundle(t, "0.2.0")

	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: false}); !errors.Is(err, ErrExplicitAuthorizationRequired) {
		t.Fatalf("non-explicit upgrade err = %v", err)
	}
	if h.proc.DrainCount() != 0 {
		t.Fatal("non-explicit upgrade drained")
	}
	if after := h.state(t); after.Current.Version != before.Current.Version || after.Previous != nil {
		t.Fatalf("state changed on rejected upgrade: %+v", after)
	}

	plan, err := h.engine.PlanUpgrade(ctx, newBundle)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	if plan.CurrentVersion != version.Version || plan.TargetVersion != "0.2.0" || !plan.RequiresExplicitAuthorization {
		t.Fatalf("plan = %+v", plan)
	}

	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second}); err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	st := h.state(t)
	if st.Current.Version != "0.2.0" || st.Previous == nil || st.Previous.Version != version.Version {
		t.Fatalf("state after upgrade = %+v", st)
	}
	if lc := h.manager.State(); lc.State != lifecycle.StateInstalled || lc.InstalledVersion != "0.2.0" || lc.PreviousVersion != version.Version {
		t.Fatalf("lifecycle after upgrade = %+v", lc)
	}
	if oldData, ok := h.recordBytes(t, st.Previous, "sandboxd.exe"); !ok || string(oldData) != "sandboxd-binary-"+version.Version {
		t.Fatalf("previous payload not retained: %q ok=%v", oldData, ok)
	}
	if newData, ok := h.recordBytes(t, st.Current, "helper.txt"); !ok || string(newData) != "helper-0.2.0" {
		t.Fatalf("new payload missing: %q ok=%v", newData, ok)
	}
	writes := h.os.CountOp("write_file")
	if err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second}); err != nil {
		t.Fatalf("same-version idempotent upgrade: %v", err)
	}
	if h.os.CountOp("write_file") != writes {
		t.Fatal("same-version upgrade rewrote payload")
	}

	if err := h.engine.Rollback(ctx, time.Second); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	st = h.state(t)
	if st.Current.Version != version.Version || st.Previous != nil {
		t.Fatalf("state after rollback = %+v", st)
	}
	if lc := h.manager.State(); lc.InstalledVersion != version.Version || lc.PreviousVersion != "" {
		t.Fatalf("lifecycle after rollback = %+v", lc)
	}
	if data, ok := h.recordBytes(t, st.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("rolled back payload = %q ok=%v", data, ok)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, "0.2.0")); info.Exists {
		t.Fatal("rolled-back-from version dir not removed")
	}
	if err := h.engine.Rollback(ctx, time.Second); !errors.Is(err, lifecycle.ErrNoRollbackTarget) {
		t.Fatalf("second rollback err = %v", err)
	}
}

func TestUpgradeRejectsDowngradeCrossMajorAndContract(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.installAndConsent(t, initialBundle(t))
	before := h.state(t)
	writesBefore := h.os.CountOp("write_file")
	cases := []struct {
		name string
		ver  string
		ct   int
		want error
	}{
		{name: "downgrade", ver: "0.0.9", ct: version.ContractVersion(), want: lifecycle.ErrDowngradeNotAllowed},
		{name: "cross major", ver: "1.0.0", ct: version.ContractVersion(), want: lifecycle.ErrVersionIncompatible},
		{name: "contract mismatch", ver: "0.2.0", ct: version.ContractVersion() + 1, want: lifecycle.ErrContractIncompatible},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bundle := writeBundle(t, "", tc.ver, tc.ct, testPublisher, nil)
			err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: bundle, Explicit: true, DrainTimeout: time.Second})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if h.os.CountOp("write_file") != writesBefore {
		t.Fatal("rejected upgrade wrote payload")
	}
	if h.proc.DrainCount() != 0 {
		t.Fatal("rejected upgrade drained")
	}
	if after := h.state(t); after.Current.Version != before.Current.Version || after.Previous != nil {
		t.Fatalf("state changed: %+v", after)
	}
}
