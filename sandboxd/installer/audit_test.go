package installer

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

func TestSanitizeTextRedactsSecretsAndHome(t *testing.T) {
	in := `token=supersecret C:\Users\alice\secret.txt Bearer abcdefgh123456 PIEQI_TOKEN=zzz`
	out := SanitizeText(in)
	for _, leak := range []string{"supersecret", "alice", "abcdefgh123456", "zzz"} {
		if strings.Contains(out, leak) {
			t.Fatalf("sanitized output leaked %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, "[REDACTED]") || !strings.Contains(out, "%USERPROFILE%") {
		t.Fatalf("sanitized output missing markers: %s", out)
	}
	if len(SanitizeText(strings.Repeat("a", 1000))) > maxAuditDetailRunes+4 {
		t.Fatal("sanitized output not bounded")
	}
}

func TestEngineAuditRedactsVerifierSecretAndDisabledDefaults(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.verifier.Fn = func(ctx context.Context, path string) (SignatureInfo, error) {
		return SignatureInfo{}, errors.New(`token=leakme C:\Users\alice\secret`)
	}
	err := h.engine.Install(ctx, initialBundle(t))
	if err == nil {
		t.Fatal("expected verifier failure")
	}
	events := h.audit.Events()
	if len(events) == 0 {
		t.Fatal("no audit event recorded")
	}
	for _, ev := range events {
		if strings.Contains(ev.Detail, "leakme") || strings.Contains(ev.Detail, "alice") {
			t.Fatalf("audit detail leaked secret: %+v", ev)
		}
	}
	if events[len(events)-1].Outcome != "error" {
		t.Fatalf("audit outcome = %+v", events)
	}

	// Disabled production placeholders fail closed without OS mutation.
	dis := DisabledOSAdapter{}
	if err := dis.WriteFile("x", nil, 0); !errors.Is(err, ErrSystemMutationDisabled) {
		t.Fatalf("disabled write err = %v", err)
	}
	if err := dis.ApplyACL(ACLPlan{}); err == nil {
		t.Fatal("disabled ApplyACL should fail")
	}
	status, err := (DisabledElevationChecker{}).Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Elevated || status.UserConfirmed {
		t.Fatal("disabled elevation reported elevated/confirmed")
	}
}

func TestCorruptStateAndPlanErrorsFailClosed(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	if err := h.os.WriteFile(statePath(h.installRoot), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadState(h.os, h.installRoot); !errors.Is(err, ErrStateCorrupt) {
		t.Fatalf("load corrupt state err = %v", err)
	}
	if err := h.engine.Install(ctx, initialBundle(t)); !errors.Is(err, ErrStateCorrupt) {
		t.Fatalf("install with corrupt state err = %v", err)
	}
	if h.manager.State().State != lifecycle.StateNotInstalled {
		t.Fatalf("lifecycle mutated with corrupt state: %+v", h.manager.State())
	}
}
