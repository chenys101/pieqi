package installer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestPersonalUseDefaultUnsignedInstall(t *testing.T) {
	ctx := context.Background()
	confirm := &FakeUnsignedConfirmation{Confirmed: true}
	// Nil verifier + personal-use policy: the real WinVerifyTrust verifier must
	// not be invoked, and the non-PE test payload is accepted as unsigned.
	h := newHarnessWithSigning(t, personalSigningPolicy(), nil, confirm)
	bundle := initialBundle(t)

	plan, err := h.engine.PlanInstall(ctx, bundle)
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.SignatureStatus != SignatureStatusUnsignedAllowed || plan.SignatureRequired || !plan.RequiresUnsignedConfirmation {
		t.Fatalf("unexpected plan signature fields: %+v", plan)
	}
	if len(h.os.Calls()) != 0 {
		t.Fatalf("PlanInstall mutated OS adapter: %+v", h.os.Calls())
	}
	if confirm.Calls != 0 {
		t.Fatal("PlanInstall must not consume explicit unsigned confirmation")
	}

	if err := h.engine.Install(ctx, bundle); err != nil {
		t.Fatalf("Install personal-use unsigned: %v", err)
	}
	if confirm.Calls != 1 || confirm.LastAction != "install" || confirm.LastVersion != version.Version {
		t.Fatalf("confirmation calls=%d action=%q version=%q", confirm.Calls, confirm.LastAction, confirm.LastVersion)
	}
	st := h.state(t)
	if st.State != InstallerInstalled || st.Current == nil || st.Current.Version != version.Version {
		t.Fatalf("state after install = %+v", st)
	}
	if data, ok := h.recordBytes(t, st.Current, "sandboxd.exe"); !ok || string(data) != "sandboxd-binary-"+version.Version {
		t.Fatalf("payload bytes = %q ok=%v", data, ok)
	}
	events := h.audit.Events()
	if len(events) == 0 {
		t.Fatal("missing install audit event")
	}
	last := events[len(events)-1]
	if last.Outcome != "ok" || !strings.Contains(last.Detail, "signature_status=unsigned_allowed") || !strings.Contains(last.Detail, "signature_required=false") {
		t.Fatalf("install audit event missing policy fields: %+v", last)
	}
}

func TestPersonalUseUnsignedRequiresExplicitConfirmation(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		confirm UnsignedConfirmation
	}{
		{name: "default disabled gate", confirm: nil},
		{name: "unconfirmed fake", confirm: &FakeUnsignedConfirmation{Confirmed: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarnessWithSigning(t, personalSigningPolicy(), nil, tc.confirm)
			err := h.engine.Install(ctx, initialBundle(t))
			if !errors.Is(err, ErrUnsignedConfirmationRequired) || CodeOf(err) != "unsigned_confirmation_required" {
				t.Fatalf("err = %v code=%q, want ErrUnsignedConfirmationRequired", err, CodeOf(err))
			}
			if len(h.os.Calls()) != 0 {
				t.Fatalf("OS mutated on unconfirmed unsigned install: %+v", h.os.Calls())
			}
			if st := h.state(t); st.State != InstallerAbsent {
				t.Fatalf("state mutated on unconfirmed unsigned install: %+v", st)
			}
			if info, _ := h.os.Stat(versionDir(h.installRoot, version.Version)); info.Exists {
				t.Fatal("payload dir created on unconfirmed unsigned install")
			}
		})
	}

	// Upgrade of an unsigned bundle is also fail-closed until explicitly confirmed.
	confirm := &FakeUnsignedConfirmation{Confirmed: true}
	h := newHarnessWithSigning(t, personalSigningPolicy(), nil, confirm)
	h.installAndConsent(t, initialBundle(t))
	before := h.state(t)
	confirm.Confirmed = false
	newBundle := upgradeBundle(t, "0.2.0")
	err := h.engine.Upgrade(ctx, UpgradeRequest{BundleDir: newBundle, Explicit: true, DrainTimeout: time.Second})
	if !errors.Is(err, ErrUnsignedConfirmationRequired) || CodeOf(err) != "unsigned_confirmation_required" {
		t.Fatalf("unsigned upgrade err = %v code=%q", err, CodeOf(err))
	}
	if h.proc.DrainCount() != 0 {
		t.Fatal("unconfirmed unsigned upgrade drained")
	}
	if after := h.state(t); after.Current.Version != before.Current.Version || after.Previous != nil {
		t.Fatalf("state changed on unconfirmed unsigned upgrade: %+v", after)
	}
}

func TestPersonalUseManifestHashFailClosedForUnsigned(t *testing.T) {
	ctx := context.Background()
	confirm := &FakeUnsignedConfirmation{Confirmed: true}

	t.Run("tampered payload", func(t *testing.T) {
		h := newHarnessWithSigning(t, personalSigningPolicy(), nil, confirm)
		dir := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
		if err := os.WriteFile(filepath.Join(dir, "sandboxd.exe"), []byte("tampered"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := h.engine.PlanInstall(ctx, dir); !errors.Is(err, ErrHashMismatch) || CodeOf(err) != "hash_mismatch" {
			t.Fatalf("PlanInstall tampered err = %v code=%q", err, CodeOf(err))
		}
		if err := h.engine.Install(ctx, dir); !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("Install tampered err = %v", err)
		}
		if len(h.os.Calls()) != 0 {
			t.Fatalf("tampered unsigned bundle mutated OS: %+v", h.os.Calls())
		}
		if st := h.state(t); st.State != InstallerAbsent {
			t.Fatalf("tampered unsigned bundle mutated state: %+v", st)
		}
	})

	t.Run("missing payload file", func(t *testing.T) {
		h := newHarnessWithSigning(t, personalSigningPolicy(), nil, confirm)
		dir := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
		if err := os.Remove(filepath.Join(dir, "sandboxd.exe")); err != nil {
			t.Fatal(err)
		}
		if err := h.engine.Install(ctx, dir); !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("Install missing payload err = %v", err)
		}
		if len(h.os.Calls()) != 0 {
			t.Fatalf("missing payload unsigned bundle mutated OS: %+v", h.os.Calls())
		}
		if st := h.state(t); st.State != InstallerAbsent {
			t.Fatalf("missing payload unsigned bundle mutated state: %+v", st)
		}
	})
}

func TestPersonalUseBadSignedBundleFailClosed(t *testing.T) {
	ctx := context.Background()
	confirm := &FakeUnsignedConfirmation{Confirmed: true}

	t.Run("signed invalid status", func(t *testing.T) {
		info := validSignatureInfo()
		info.Status = "HashMismatch"
		v := &FakeAuthenticodeVerifier{Info: info}
		h := newPersonalHarness(t, v, confirm)
		if _, err := h.engine.PlanInstall(ctx, initialBundle(t)); !errors.Is(err, ErrInvalidSignature) || CodeOf(err) != "invalid_signature" {
			t.Fatalf("err = %v code=%q", err, CodeOf(err))
		}
		if err := h.engine.Install(ctx, initialBundle(t)); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("Install err = %v", err)
		}
		if st := h.state(t); st.State != InstallerAbsent {
			t.Fatalf("state mutated on bad signed bundle: %+v", st)
		}
		if confirm.Calls != 0 {
			t.Fatal("bad signed bundle must fail before unsigned confirmation")
		}
	})

	t.Run("verifier error", func(t *testing.T) {
		v := &FakeAuthenticodeVerifier{Err: errors.New("verifier boom")}
		h := newPersonalHarness(t, v, confirm)
		if _, err := h.engine.PlanInstall(ctx, initialBundle(t)); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("PlanInstall err = %v, want ErrInvalidSignature", err)
		}
	})

	t.Run("publisher pin conflict", func(t *testing.T) {
		policy := personalSigningPolicy()
		policy.PinnedPublishers = []string{"CN=Other Publisher"}
		v := &FakeAuthenticodeVerifier{Info: validSignatureInfo()}
		h := newHarnessWithSigning(t, policy, v, confirm)
		if _, err := h.engine.PlanInstall(ctx, initialBundle(t)); !errors.Is(err, ErrPublisherMismatch) || CodeOf(err) != "publisher_mismatch" {
			t.Fatalf("err = %v code=%q", err, CodeOf(err))
		}
	})

	t.Run("manifest publisher conflicts with configured pin", func(t *testing.T) {
		policy := personalSigningPolicy()
		policy.PinnedPublishers = []string{testPublisher}
		v := &FakeAuthenticodeVerifier{Info: validSignatureInfo()}
		h := newHarnessWithSigning(t, policy, v, confirm)
		bundle := writeBundle(t, "", version.Version, version.ContractVersion(), "CN=Other Publisher", nil)
		if _, err := h.engine.PlanInstall(ctx, bundle); !errors.Is(err, ErrPublisherMismatch) {
			t.Fatalf("err = %v, want ErrPublisherMismatch", err)
		}
	})

	t.Run("signed valid without pin allowed", func(t *testing.T) {
		v := &FakeAuthenticodeVerifier{Info: validSignatureInfo()}
		confirm := &FakeUnsignedConfirmation{Confirmed: true}
		h := newPersonalHarness(t, v, confirm)
		bundle := initialBundle(t)
		plan, err := h.engine.PlanInstall(ctx, bundle)
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if plan.SignatureStatus != SignatureStatusSignedValid || plan.SignatureRequired || plan.RequiresUnsignedConfirmation {
			t.Fatalf("unexpected signed plan fields: %+v", plan)
		}
		if err := h.engine.Install(ctx, bundle); err != nil {
			t.Fatalf("Install signed valid without pin: %v", err)
		}
		if confirm.Calls != 0 {
			t.Fatal("signed bundle must not consume unsigned confirmation")
		}
	})

	t.Run("signed valid with matching pin allowed", func(t *testing.T) {
		policy := personalSigningPolicy()
		policy.PinnedPublishers = []string{testPublisher}
		policy.PinnedThumbprints = []string{testThumb}
		v := &FakeAuthenticodeVerifier{Info: validSignatureInfo()}
		h := newHarnessWithSigning(t, policy, v, confirm)
		if err := h.engine.Install(ctx, initialBundle(t)); err != nil {
			t.Fatalf("Install signed matched pin: %v", err)
		}
	})
}

func TestRequireSignatureStrictStillRejectsUnsigned(t *testing.T) {
	ctx := context.Background()
	bundle := initialBundle(t)
	if _, err := VerifyBundle(ctx, bundle, nil, defaultSigningPolicy()); !errors.Is(err, ErrNoSignature) || CodeOf(err) != "no_signature" {
		t.Fatalf("strict nil verifier err = %v code=%q", err, CodeOf(err))
	}
	info := validSignatureInfo()
	info.Signed = false
	if _, err := VerifyBundle(ctx, bundle, &FakeAuthenticodeVerifier{Info: info}, defaultSigningPolicy()); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("strict unsigned err = %v", err)
	}
	vb, err := VerifyBundle(ctx, bundle, &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, defaultSigningPolicy())
	if err != nil {
		t.Fatalf("strict valid signed err = %v", err)
	}
	if vb.SignatureStatus != SignatureStatusSignedValid || !vb.SignatureRequired {
		t.Fatalf("strict verified status = %q required=%v", vb.SignatureStatus, vb.SignatureRequired)
	}
}

var _ = lifecycle.StateNotInstalled
