package installer

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestPlanInstallAndInstallSuccess(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	bundle := initialBundle(t)

	plan, err := h.engine.PlanInstall(ctx, bundle)
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Operation != "install" || !plan.RequiresElevation || !plan.RequiresUACConfirmation || !plan.NoSilentAutoUpgrade || !plan.NoLocalSystemService {
		t.Fatalf("unexpected plan flags: %+v", plan)
	}
	if plan.Layout.VersionDir != versionDir(h.installRoot, version.Version) || len(plan.Layout.ACLs) == 0 || len(plan.Layout.Files) == 0 {
		t.Fatalf("unexpected layout: %+v", plan.Layout)
	}
	if len(h.os.Calls()) != 0 {
		t.Fatalf("PlanInstall mutated OS adapter: %+v", h.os.Calls())
	}

	if err := h.engine.Install(ctx, bundle); err != nil {
		t.Fatalf("Install: %v", err)
	}
	st := h.state(t)
	if st.State != InstallerInstalled || st.Current == nil || st.Current.Version != version.Version {
		t.Fatalf("state after install = %+v", st)
	}
	if st.SandboxSID == "" || st.SandboxSID != "<pending-sandbox-sid>" {
		if st.SandboxSID == "" {
			t.Fatal("sandbox SID not recorded")
		}
	}
	lc := h.manager.State()
	if lc.State != lifecycle.StateConsentRequired || lc.Consent != nil || lc.PID != 0 || lc.AutostartRegistered {
		t.Fatalf("lifecycle state after install = %+v", lc)
	}
	if _, ok, _ := h.autostart.Status(ctx, testUser); ok {
		t.Fatal("autostart registered before consent")
	}
	data, ok := h.recordBytes(t, st.Current, "sandboxd.exe")
	if !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("payload bytes = %q ok=%v", data, ok)
	}
	for _, c := range h.os.Calls() {
		if c.Op == "install_service" || c.Op == "remove_service" || c.Op == "set_registry" || c.Op == "create_scheduled_task" {
			t.Fatalf("installer must not call privileged service/registry/task op: %+v", c)
		}
		if (c.Op == "write_file" || c.Op == "apply_acl" || c.Op == "mkdir_all") && !strings.HasPrefix(c.Target, h.installRoot) {
			t.Fatalf("write outside install root: %+v", c)
		}
	}
	calls := h.os.Calls()
	idxSID, idxACL, idxWrite := -1, -1, -1
	for i, c := range calls {
		if c.Op == "ensure_sid" && idxSID < 0 {
			idxSID = i
		}
		if c.Op == "apply_acl" && idxACL < 0 {
			idxACL = i
		}
		if c.Op == "write_file" && idxWrite < 0 {
			idxWrite = i
		}
	}
	if idxSID < 0 || idxACL < 0 || idxWrite < 0 || !(idxSID < idxACL && idxACL < idxWrite) {
		t.Fatalf("unexpected OS call sequence: sid=%d acl=%d write=%d calls=%+v", idxSID, idxACL, idxWrite, calls)
	}
	acls, _ := h.os.ListACLs()
	sawSandboxDeny := false
	for _, a := range acls {
		if a.Principal == st.SandboxSID && a.Type == "deny" {
			sawSandboxDeny = true
		}
	}
	if !sawSandboxDeny {
		t.Fatalf("ACL plan missing sandbox deny: %+v", acls)
	}

	writesBefore := h.os.CountOp("write_file")
	if err := h.engine.Install(ctx, bundle); err != nil {
		t.Fatalf("idempotent reinstall: %v", err)
	}
	if h.os.CountOp("write_file") != writesBefore {
		t.Fatal("idempotent reinstall rewrote payload")
	}
	events := h.audit.Events()
	if len(events) == 0 || events[len(events)-1].Outcome != "ok" || events[len(events)-1].Code != "idempotent" {
		t.Fatalf("idempotent audit = %+v", events)
	}
}

func TestInstallElevationAndSignatureFailClosed(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	bundle := initialBundle(t)

	h.elevation.Status = ElevationStatus{Elevated: false}
	if err := h.engine.Install(ctx, bundle); !errors.Is(err, ErrElevationRequired) {
		t.Fatalf("non-elevated err = %v", err)
	}
	if len(h.os.Calls()) != 0 {
		t.Fatalf("non-elevated mutated OS: %+v", h.os.Calls())
	}
	h.elevation.Status = ElevationStatus{Elevated: true, UserConfirmed: false}
	if err := h.engine.Install(ctx, bundle); !errors.Is(err, ErrUserConfirmationRequired) {
		t.Fatalf("unconfirmed err = %v", err)
	}
	h.elevation.Status = ElevationStatus{Elevated: true, UserConfirmed: true}

	info := validSignatureInfo()
	info.Signed = false
	h.verifier.Info = info
	if err := h.engine.Install(ctx, bundle); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("unsigned install err = %v", err)
	}
	if st := h.state(t); st.State != InstallerAbsent {
		t.Fatalf("state mutated on signature failure: %+v", st)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, version.Version)); info.Exists {
		t.Fatal("payload dir created on signature failure")
	}
	if h.manager.State().State != lifecycle.StateNotInstalled {
		t.Fatalf("lifecycle mutated on signature failure: %+v", h.manager.State())
	}
	foundErrAudit := false
	for _, ev := range h.audit.Events() {
		if ev.Action == "install" && ev.Outcome == "error" && ev.Code == "no_signature" {
			foundErrAudit = true
		}
	}
	if !foundErrAudit {
		t.Fatalf("missing failed install audit: %+v", h.audit.Events())
	}
}

func TestInstallRejectsWrongVersionAndContract(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	wrongVersion := writeBundle(t, "", "0.2.0", version.ContractVersion(), testPublisher, nil)
	if err := h.engine.Install(ctx, wrongVersion); !errors.Is(err, lifecycle.ErrVersionIncompatible) {
		t.Fatalf("wrong version err = %v", err)
	}
	wrongContract := writeBundle(t, "", version.Version, version.ContractVersion()+1, testPublisher, nil)
	if err := h.engine.Install(ctx, wrongContract); !errors.Is(err, lifecycle.ErrContractIncompatible) {
		t.Fatalf("wrong contract err = %v", err)
	}
	if st := h.state(t); st.State != InstallerAbsent {
		t.Fatalf("state mutated: %+v", st)
	}
}

func TestInstallMaterializeAndStateSaveFailuresDoNotDamageState(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	bundle := initialBundle(t)

	h.os.SetFailIf(func(op, target string) error {
		if op == "write_file" && strings.Contains(target, "sandboxd.exe") {
			return errors.New("injected payload write failure")
		}
		return nil
	})
	if err := h.engine.Install(ctx, bundle); err == nil {
		t.Fatal("expected materialize failure")
	}
	if st := h.state(t); st.State != InstallerAbsent {
		t.Fatalf("state after materialize failure = %+v", st)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, version.Version)); info.Exists {
		t.Fatal("failed version dir not cleaned")
	}
	if h.manager.State().State != lifecycle.StateNotInstalled {
		t.Fatalf("lifecycle mutated after materialize failure: %+v", h.manager.State())
	}
	if sids, _ := h.os.ListSIDs(); len(sids) != 0 {
		t.Fatalf("sandbox SID not cleaned: %+v", sids)
	}
	h.os.ClearFailures()

	h.os.SetFailIf(func(op, target string) error {
		if op == "write_file" && strings.Contains(target, "installer-state.json.tmp") {
			return errors.New("injected state save failure")
		}
		return nil
	})
	if err := h.engine.Install(ctx, bundle); err == nil {
		t.Fatal("expected state save failure")
	}
	if st := h.state(t); st.State != InstallerAbsent {
		t.Fatalf("state after save failure = %+v", st)
	}
	if info, _ := h.os.Stat(versionDir(h.installRoot, version.Version)); info.Exists {
		t.Fatal("version dir not cleaned after state save failure")
	}
	if h.manager.State().State != lifecycle.StateNotInstalled {
		t.Fatalf("lifecycle not compensated after state save failure: %+v", h.manager.State())
	}
	if sids, _ := h.os.ListSIDs(); len(sids) != 0 {
		t.Fatalf("SID not cleaned after state save failure: %+v", sids)
	}
	h.os.ClearFailures()
	if err := h.engine.Install(ctx, bundle); err != nil {
		t.Fatalf("install after clearing failures: %v", err)
	}
	if st := h.state(t); st.State != InstallerInstalled {
		t.Fatalf("final state = %+v", st)
	}
}
