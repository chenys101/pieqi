package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type fakeGrantCleaner struct {
	rec          *setupRecorder
	mu           sync.Mutex
	status       PersistentGrantStatus
	listErr      error
	forgetErr    map[string]error
	forgetStatus map[string]string
	listCalls    int
	forgetCalls  []string
}

func newFakeGrantCleaner(rec *setupRecorder, roots ...string) *fakeGrantCleaner {
	return &fakeGrantCleaner{
		rec:          rec,
		status:       PersistentGrantStatus{State: "present", Roots: append([]string(nil), roots...)},
		forgetErr:    map[string]error{},
		forgetStatus: map[string]string{},
	}
}

func (f *fakeGrantCleaner) ListPersistentGrants(string) (PersistentGrantStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.rec != nil {
		f.rec.add("grant_list")
	}
	if f.listErr != nil {
		return PersistentGrantStatus{}, f.listErr
	}
	return f.status, nil
}

func (f *fakeGrantCleaner) ForgetPersistentGrant(_ string, root string) (GrantForgetResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgetCalls = append(f.forgetCalls, root)
	if f.rec != nil {
		f.rec.add("grant_forget:" + root)
	}
	if err := f.forgetErr[root]; err != nil {
		return GrantForgetResult{}, err
	}
	st := f.forgetStatus[root]
	if st == "" {
		st = "removed"
	}
	return GrantForgetResult{Path: root, Status: st}, nil
}

func (f *fakeGrantCleaner) forgetCopy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.forgetCalls...)
}

type grantOwnershipRule struct {
	owned bool
	known bool
}

type fakeGrantOwnership struct {
	rules map[string]grantOwnershipRule
}

func (f *fakeGrantOwnership) Owns(root string) (bool, bool) {
	rule, ok := f.rules[strings.ToLower(root)]
	if !ok {
		return false, false
	}
	return rule.owned, rule.known
}

func setupOldContract(installDir string) SrtContract {
	return SrtContract{
		Schema:      1,
		InstallPath: installDir,
		Version:     "0.0.0-old",
		ExeSHA256:   strings.Repeat("B", 64),
		Complete:    1,
	}
}

func TestRunSetupUninstall_NotElevatedZeroSideEffects(t *testing.T) {
	e := newSetupTestEnv(t)
	e.elevation.value = false
	e.preloadRegistry(setupOldContract(t.TempDir()))
	fc := newFakeGrantCleaner(e.rec, `C:\work`)
	e.deps.Grants = fc
	e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{
		`c:\work`: {owned: true, known: true},
	}}
	res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
	if res.OK || res.ReasonCode != SetupCodeElevationRequired {
		t.Fatalf("uninstall non-elevated res ok=%v code=%q", res.OK, res.ReasonCode)
	}
	if len(res.Steps) != 1 || res.Steps[0].Name != "elevation" || res.Steps[0].Status != setupStepFailed {
		t.Fatalf("steps=%+v", res.Steps)
	}
	if fc.listCalls != 0 || len(fc.forgetCopy()) != 0 {
		t.Fatalf("grant cleaner touched despite non-elevation: list=%d forget=%v", fc.listCalls, fc.forgetCopy())
	}
	if e.registry.deleteCalls != 0 || len(e.registry.writesCopy()) != 0 || len(e.registry.calls) != 0 {
		t.Fatalf("registry touched despite non-elevation: calls=%v", e.registry.calls)
	}
	if e.trust.Calls() != 0 || e.acl.countOp("inspect") != 0 {
		t.Fatalf("trust/ACL touched despite non-elevation: trust=%d acl=%+v", e.trust.Calls(), e.acl.callsCopy())
	}
}

func TestRunSetupUninstall_TrustedCleansOwnedGrantsBeforeDeletingRegistry(t *testing.T) {
	e := newSetupTestEnv(t)
	e.preloadRegistry(setupOldContract(t.TempDir()))
	e.withRegistryResolver(setupTestVersion)
	owned := `D:\pieqi\work`
	foreign := `D:\other\work`
	unknown := `D:\unknown\work`
	fc := newFakeGrantCleaner(e.rec, owned, foreign, unknown)
	fc.status.Pending = []string{`D:\pending\work`}
	e.deps.Grants = fc
	e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{
		strings.ToLower(owned):   {owned: true, known: true},
		strings.ToLower(foreign): {owned: false, known: true},
	}}

	res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
	if !res.OK {
		t.Fatalf("uninstall failed: code=%q reason=%q steps=%+v", res.ReasonCode, res.Reason, res.Steps)
	}
	if res.Action != SetupActionUninstall {
		t.Fatalf("action=%q", res.Action)
	}
	if res.Registry == nil || res.Registry.Action != "deleted" || res.Registry.Complete != 0 {
		t.Fatalf("registry report=%+v", res.Registry)
	}
	if _, found := e.registry.state(); found {
		t.Fatal("registry contract still present after uninstall")
	}
	if e.registry.deleteCalls != 1 {
		t.Fatalf("delete calls=%d want 1", e.registry.deleteCalls)
	}
	if fc.listCalls != 1 {
		t.Fatalf("grant list calls=%d want 1", fc.listCalls)
	}
	if got := fc.forgetCopy(); len(got) != 1 || got[0] != owned {
		t.Fatalf("forget calls=%v want [%s] (foreign/unknown must be preserved)", got, owned)
	}
	if res.Grants == nil || res.Grants.Status != "residual" {
		t.Fatalf("grants report=%+v", res.Grants)
	}
	if len(res.Grants.Cleaned) != 1 || res.Grants.Cleaned[0] != owned {
		t.Fatalf("cleaned=%v", res.Grants.Cleaned)
	}
	residualByPath := map[string]string{}
	for _, r := range res.Grants.Residual {
		residualByPath[r.Path] = r.Reason
	}
	if residualByPath[foreign] != "not_pieqi_owned" || residualByPath[unknown] != "ownership_unknown" ||
		residualByPath[`D:\pending\work`] != "pending" {
		t.Fatalf("residual=%+v", res.Grants.Residual)
	}
	if !slices.Contains(res.ReasonCodes, SetupCodeGrantResidual) {
		t.Fatalf("reason_codes=%v missing %s", res.ReasonCodes, SetupCodeGrantResidual)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected residual warning")
	}
	if len(res.Boundaries) == 0 {
		t.Fatal("expected uninstall boundaries")
	}
	joinedBoundaries := strings.Join(res.Boundaries, " | ")
	for _, want := range []string{"srt-win.exe", "sandbox account", "residual"} {
		if !strings.Contains(joinedBoundaries, want) {
			t.Fatalf("boundaries missing %q: %q", want, joinedBoundaries)
		}
	}
	// Ordering: grant query -> forget -> registry delete.
	if e.rec.indexOf(t, "grant_list") > e.rec.indexOf(t, "grant_forget:"+owned) ||
		e.rec.indexOf(t, "grant_forget:"+owned) > e.rec.indexOf(t, "registry_delete_key") {
		t.Fatalf("wrong uninstall order: %v", e.rec.list())
	}
	text := FormatSetupText(res)
	js, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{text, string(js)} {
		if strings.Contains(out, setupTestSID) {
			t.Fatalf("uninstall output leaked SID:\n%s", out)
		}
	}
	for _, want := range []string{"GRANTS_STATUS=residual", "GRANT_CLEANED=" + owned, "BOUNDARY="} {
		if !strings.Contains(text, want) {
			t.Fatalf("text missing %q:\n%s", want, text)
		}
	}
}

func TestRunSetupUninstall_UntrustedExeSkipsSrtWinAndStillRemovesContract(t *testing.T) {
	for _, tc := range []struct {
		name         string
		withResolver bool
		trustErr     error
	}{
		{"resolver-verifies-but-trust-fails", true, &TrustError{Code: TrustCodeHashMismatch, Reason: "injected"}},
		{"resolver-fails-contract-candidate-trust-fails", false, &TrustError{Code: TrustCodeACLInsecure, Reason: "injected"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSetupTestEnv(t)
			e.preloadRegistry(setupOldContract(t.TempDir()))
			if tc.withResolver {
				e.withRegistryResolver(setupTestVersion)
			}
			e.trust.err = tc.trustErr
			fc := newFakeGrantCleaner(e.rec, `D:\pieqi\work`)
			e.deps.Grants = fc
			e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{
				`d:\pieqi\work`: {owned: true, known: true},
			}}

			res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
			if !res.OK {
				t.Fatalf("uninstall with untrusted exe should still remove contract: code=%q reason=%q", res.ReasonCode, res.Reason)
			}
			if fc.listCalls != 0 || len(fc.forgetCopy()) != 0 {
				t.Fatalf("untrusted exe must not execute srt-win: list=%d forget=%v", fc.listCalls, fc.forgetCopy())
			}
			if _, found := e.registry.state(); found {
				t.Fatal("registry contract not removed when srt-win untrusted")
			}
			if res.Registry == nil || res.Registry.Action != "deleted" {
				t.Fatalf("registry report=%+v", res.Registry)
			}
			if res.Grants == nil || res.Grants.Status != "skipped_unverified" ||
				res.Grants.ReasonCode != SetupCodeSrtWinUnverified {
				t.Fatalf("grants report=%+v", res.Grants)
			}
			if !slices.Contains(res.ReasonCodes, SetupCodeSrtWinUnverified) {
				t.Fatalf("reason_codes=%v missing %s", res.ReasonCodes, SetupCodeSrtWinUnverified)
			}
			warnings := strings.Join(res.Warnings, " | ")
			if !strings.Contains(warnings, "unverified") || !strings.Contains(warnings, "not executed") {
				t.Fatalf("warnings not explicit: %q", warnings)
			}
			text := FormatSetupText(res)
			for _, want := range []string{"GRANTS_STATUS=skipped_unverified", "GRANTS_REASON_CODE=" + SetupCodeSrtWinUnverified} {
				if !strings.Contains(text, want) {
					t.Fatalf("text missing %q:\n%s", want, text)
				}
			}
			// srt-win was never executed.
			for _, ev := range e.rec.list() {
				if strings.HasPrefix(ev, "grant_") {
					t.Fatalf("grant command ran for untrusted exe: %v", e.rec.list())
				}
			}
		})
	}
}

func TestRunSetupUninstall_GrantIdempotentAndFailureClassification(t *testing.T) {
	t.Run("absent-is-idempotent-success", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.preloadRegistry(setupOldContract(t.TempDir()))
		e.withRegistryResolver(setupTestVersion)
		owned := `D:\pieqi\work`
		fc := newFakeGrantCleaner(e.rec, owned)
		fc.forgetStatus[owned] = "absent"
		e.deps.Grants = fc
		e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{
			strings.ToLower(owned): {owned: true, known: true},
		}}
		res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
		if !res.OK {
			t.Fatalf("absent forget should succeed: code=%q reason=%q", res.ReasonCode, res.Reason)
		}
		if res.Grants == nil || res.Grants.Status != "cleaned" || len(res.Grants.Cleaned) != 1 {
			t.Fatalf("grants=%+v", res.Grants)
		}
	})
	t.Run("forget-failure-aborts-before-registry-delete", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.preloadRegistry(setupOldContract(t.TempDir()))
		e.withRegistryResolver(setupTestVersion)
		owned := `D:\pieqi\work`
		fc := newFakeGrantCleaner(e.rec, owned)
		fc.forgetErr[owned] = errors.New("injected forget failure")
		e.deps.Grants = fc
		e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{
			strings.ToLower(owned): {owned: true, known: true},
		}}
		res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeGrantForgetFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeGrantForgetFailed)
		}
		if e.registry.deleteCalls != 0 {
			t.Fatalf("registry deleted despite grant cleanup failure: delete_calls=%d", e.registry.deleteCalls)
		}
		if _, found := e.registry.state(); !found {
			t.Fatal("registry contract should remain for retry after grant cleanup failure")
		}
		if res.Grants == nil || res.Grants.Status != "failed" || res.Grants.ReasonCode != SetupCodeGrantForgetFailed {
			t.Fatalf("grants=%+v", res.Grants)
		}
		if len(res.Grants.Residual) != 1 || res.Grants.Residual[0].Reason != "forget_failed" {
			t.Fatalf("residual=%+v", res.Grants.Residual)
		}
	})
	t.Run("query-failure-aborts-before-registry-delete", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.preloadRegistry(setupOldContract(t.TempDir()))
		e.withRegistryResolver(setupTestVersion)
		fc := newFakeGrantCleaner(e.rec)
		fc.listErr = errors.New("injected status failure")
		e.deps.Grants = fc
		res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeGrantQueryFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeGrantQueryFailed)
		}
		if e.registry.deleteCalls != 0 {
			t.Fatalf("registry deleted despite grant query failure")
		}
		if _, found := e.registry.state(); !found {
			t.Fatal("registry contract should remain after query failure")
		}
	})
	t.Run("cleaner-unavailable-fails-closed", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.preloadRegistry(setupOldContract(t.TempDir()))
		e.withRegistryResolver(setupTestVersion)
		e.deps.Grants = nil
		res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeGrantCleanerUnavailable {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeGrantCleanerUnavailable)
		}
		if e.registry.deleteCalls != 0 {
			t.Fatalf("registry deleted without grant cleaner")
		}
	})
}

func TestRunSetupUninstall_RegistryAbsentIdempotent(t *testing.T) {
	e := newSetupTestEnv(t)
	e.withRegistryResolver(setupTestVersion)
	fc := newFakeGrantCleaner(e.rec)
	fc.status = PersistentGrantStatus{State: "none"}
	e.deps.Grants = fc
	e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{}}
	res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
	if !res.OK {
		t.Fatalf("absent registry uninstall failed: code=%q reason=%q", res.ReasonCode, res.Reason)
	}
	if res.Registry == nil || res.Registry.Action != "absent" {
		t.Fatalf("registry report=%+v", res.Registry)
	}
	if e.registry.deleteCalls != 0 {
		t.Fatalf("delete called for absent key: %d", e.registry.deleteCalls)
	}
	if res.Grants == nil || res.Grants.Status != "cleaned" {
		t.Fatalf("grants=%+v", res.Grants)
	}
	// Repeat is still idempotent.
	res2 := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
	if !res2.OK || res2.Registry == nil || res2.Registry.Action != "absent" {
		t.Fatalf("repeat uninstall res=%+v", res2)
	}
}

func TestRunSetupUninstall_RegistryDeleteFailures(t *testing.T) {
	t.Run("delete-error", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.preloadRegistry(setupOldContract(t.TempDir()))
		e.withRegistryResolver(setupTestVersion)
		fc := newFakeGrantCleaner(e.rec)
		fc.status = PersistentGrantStatus{State: "none"}
		e.deps.Grants = fc
		e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{}}
		e.registry.deleteErr = errors.New("injected delete failure")
		res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryDeleteFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryDeleteFailed)
		}
		if _, found := e.registry.state(); !found {
			t.Fatal("registry state unexpectedly cleared on delete failure")
		}
	})
	t.Run("delete-verify-still-present", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.preloadRegistry(setupOldContract(t.TempDir()))
		e.withRegistryResolver(setupTestVersion)
		fc := newFakeGrantCleaner(e.rec)
		fc.status = PersistentGrantStatus{State: "none"}
		e.deps.Grants = fc
		e.deps.GrantOwnership = &fakeGrantOwnership{rules: map[string]grantOwnershipRule{}}
		e.registry.deleteNoop = true
		res := RunSetup(SetupOptions{Action: SetupActionUninstall}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryDeleteVerifyFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryDeleteVerifyFailed)
		}
	})
}

func TestRunSetupUpgrade_UpdatesCompleteSequenceAndIdempotent(t *testing.T) {
	e := newSetupTestEnv(t)
	e.env[SetupEnvUserSID] = setupTestSID
	e.withRegistryResolver(setupTestVersion)
	oldDir := t.TempDir()
	e.preloadRegistry(setupOldContract(oldDir))
	res := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e.dir}, e.deps)
	if !res.OK {
		t.Fatalf("upgrade failed: code=%q reason=%q steps=%+v", res.ReasonCode, res.Reason, res.Steps)
	}
	if res.Registry == nil || res.Registry.Action != "upgraded" || res.Registry.Complete != 1 ||
		res.Registry.InstallPath != e.dir || res.Registry.Version != setupTestVersion ||
		res.Registry.ExeSHA256 != setupTestLowerSHA {
		t.Fatalf("registry report=%+v", res.Registry)
	}
	contract, found := e.registry.state()
	if !found || !contractMatches(contract, SrtContract{
		Schema: 1, InstallPath: e.dir, Version: setupTestVersion, ExeSHA256: setupTestLowerSHA, Complete: 1,
	}) {
		t.Fatalf("contract after upgrade=%+v", contract)
	}
	writes := e.registry.writesCopy()
	wantNames := []string{"Complete", "Schema", "InstallPath", "Version", "ExeSHA256", "Complete"}
	if len(writes) != len(wantNames) {
		t.Fatalf("writes=%+v want %v", writes, wantNames)
	}
	for i, w := range writes {
		if w.Name != wantNames[i] {
			t.Fatalf("write[%d]=%q want %q", i, w.Name, wantNames[i])
		}
	}
	if writes[0].Value != uint32(0) || writes[len(writes)-1].Value != uint32(1) {
		t.Fatalf("Complete order wrong: %+v", writes)
	}

	// Idempotent upgrade: matching contract -> unchanged, no writes.
	e2 := newSetupTestEnv(t)
	e2.env[SetupEnvUserSID] = setupTestSID
	e2.withRegistryResolver(setupTestVersion)
	e2.preloadHardenedACL(setupTestSID)
	e2.preloadRegistry(SrtContract{
		Schema: 1, InstallPath: e2.dir, Version: setupTestVersion,
		ExeSHA256: setupTestLowerSHA, Complete: 1,
	})
	res2 := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e2.dir}, e2.deps)
	if !res2.OK {
		t.Fatalf("idempotent upgrade failed: code=%q reason=%q", res2.ReasonCode, res2.Reason)
	}
	if res2.Registry == nil || res2.Registry.Action != "unchanged" {
		t.Fatalf("registry report=%+v", res2.Registry)
	}
	if len(e2.registry.writesCopy()) != 0 {
		t.Fatalf("idempotent upgrade wrote registry: %+v", e2.registry.writesCopy())
	}
}

func TestRunSetupUpgrade_FailuresRestoreOldCompleteContract(t *testing.T) {
	oldDir := func(t *testing.T) string { return t.TempDir() }

	t.Run("mid-write-failure-restores-old", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.env[SetupEnvUserSID] = setupTestSID
		old := setupOldContract(oldDir(t))
		e.preloadRegistry(old)
		e.registry.writeErrFn = func(name string, value any) error {
			if name == "Version" && value == setupTestVersion {
				return errors.New("injected version write failure")
			}
			return nil
		}
		res := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e.dir}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryWriteFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryWriteFailed)
		}
		contract, found := e.registry.state()
		if !found || !contractMatches(contract, old) || contract.Complete != 1 {
			t.Fatalf("old contract not restored: %+v (want %+v)", contract, old)
		}
		if res.Registry == nil || !res.Registry.RolledBack {
			t.Fatalf("registry report=%+v", res.Registry)
		}
	})
	t.Run("complete-one-failure-restores-old", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.env[SetupEnvUserSID] = setupTestSID
		old := setupOldContract(oldDir(t))
		e.preloadRegistry(old)
		completeOneFailures := 0
		e.registry.writeErrFn = func(name string, value any) error {
			if name == "Complete" && value == uint32(1) {
				completeOneFailures++
				if completeOneFailures == 1 {
					return errors.New("injected Complete=1 failure")
				}
			}
			return nil
		}
		res := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e.dir}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeRegistryWriteFailed {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeRegistryWriteFailed)
		}
		contract, found := e.registry.state()
		if !found || !contractMatches(contract, old) || contract.Complete != 1 {
			t.Fatalf("old contract not restored: %+v (want %+v)", contract, old)
		}
	})
	t.Run("final-verify-failure-restores-old", func(t *testing.T) {
		e := newSetupTestEnv(t)
		e.env[SetupEnvUserSID] = setupTestSID
		old := setupOldContract(oldDir(t))
		e.preloadRegistry(old)
		e.withRegistryResolver(setupTestVersion)
		e.resolver.err = &ResolverError{Code: ResolverCodeContractInvalid, Reason: "injected final verify failure"}
		res := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e.dir}, e.deps)
		if res.OK || res.ReasonCode != ResolverCodeContractInvalid {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, ResolverCodeContractInvalid)
		}
		contract, found := e.registry.state()
		if !found || !contractMatches(contract, old) || contract.Complete != 1 {
			t.Fatalf("old contract not restored after final verify failure: %+v (want %+v)", contract, old)
		}
		if res.Registry == nil || !res.Registry.RolledBack {
			t.Fatalf("registry report=%+v", res.Registry)
		}
	})
}

func TestRunSetupUpgrade_PrecheckRejectsMissingOrInvalidContract(t *testing.T) {
	t.Run("missing-contract", func(t *testing.T) {
		e := newSetupTestEnv(t)
		res := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e.dir}, e.deps)
		if res.OK || res.ReasonCode != SetupCodeUpgradeNoContract {
			t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeUpgradeNoContract)
		}
		if e.acl.countOp("inspect") != 0 || e.acl.countOp("harden") != 0 || e.trust.Calls() != 0 {
			t.Fatalf("upgrade precheck touched ACL/trust: acl=%+v trust=%d", e.acl.callsCopy(), e.trust.Calls())
		}
	})
	for _, tc := range []struct {
		name     string
		contract SrtContract
	}{
		{"incomplete", SrtContract{Schema: 1, InstallPath: `C:\x`, Version: "1", ExeSHA256: strings.Repeat("B", 64), Complete: 0}},
		{"bad-schema", SrtContract{Schema: 99, InstallPath: `C:\x`, Version: "1", ExeSHA256: strings.Repeat("B", 64), Complete: 1}},
		{"bad-hash", SrtContract{Schema: 1, InstallPath: `C:\x`, Version: "1", ExeSHA256: "short", Complete: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSetupTestEnv(t)
			e.preloadRegistry(tc.contract)
			res := RunSetup(SetupOptions{Action: SetupActionUpgrade, InstallDir: e.dir}, e.deps)
			if res.OK || res.ReasonCode != SetupCodeUpgradeContractInvalid {
				t.Fatalf("res ok=%v code=%q want %q", res.OK, res.ReasonCode, SetupCodeUpgradeContractInvalid)
			}
			if e.acl.countOp("inspect") != 0 || e.trust.Calls() != 0 {
				t.Fatalf("invalid upgrade contract touched ACL/trust")
			}
		})
	}
}

type setupGrantRunner struct {
	mu        sync.Mutex
	calls     [][]string
	statusOut string
	statusErr error
	forgetOut func(path string) string
	forgetErr error
}

func (r *setupGrantRunner) Run(_ context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string(nil), args...))
	if len(args) == 1 && args[0] == "status" {
		if r.statusErr != nil {
			return "", "status failed", r.statusErr
		}
		return r.statusOut, "", nil
	}
	if len(args) >= 2 && args[0] == "acl" && args[1] == "forget" {
		if r.forgetErr != nil {
			return "", "forget failed", r.forgetErr
		}
		path := ""
		for i, a := range args {
			if a == "--json" && i+1 < len(args) {
				path = args[i+1]
			}
		}
		if r.forgetOut != nil {
			return r.forgetOut(path), "", nil
		}
		return "", "", nil
	}
	return "", "", nil
}

func TestSrtWinGrantCleaner_CLIFormAndParsing(t *testing.T) {
	runner := &setupGrantRunner{
		statusOut: `{"user":{"persistent_grants":{"state":"present","roots":["\\\\?\\D:\\pieqi\\work","D:/pieqi/home",""],"pending":[]}}}`,
		forgetOut: func(path string) string {
			b, _ := json.Marshal([]map[string]string{{"path": path, "status": "removed"}})
			return string(b)
		},
	}
	cleaner := NewSrtWinGrantCleaner(runner, 0)
	status, err := cleaner.ListPersistentGrants(`C:\ProgramData\pqsrt\srt-win.exe`)
	if err != nil {
		t.Fatalf("ListPersistentGrants: %v", err)
	}
	if status.State != "present" || len(status.Roots) != 2 ||
		status.Roots[0] != `D:\pieqi\work` || status.Roots[1] != `D:\pieqi\home` {
		t.Fatalf("status=%+v", status)
	}
	if len(runner.calls) != 1 || strings.Join(runner.calls[0], " ") != "status" {
		t.Fatalf("status command args=%v", runner.calls)
	}

	res, err := cleaner.ForgetPersistentGrant(`C:\ProgramData\pqsrt\srt-win.exe`, `\\?\D:\pieqi\work`)
	if err != nil {
		t.Fatalf("ForgetPersistentGrant: %v", err)
	}
	if res.Status != "removed" || res.Path != `D:\pieqi\work` {
		t.Fatalf("forget result=%+v", res)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("calls=%v", runner.calls)
	}
	gotArgs := strings.Join(runner.calls[1], " ")
	if gotArgs != `acl forget --json D:\pieqi\work` {
		t.Fatalf("forget args=%q", gotArgs)
	}

	// absent is idempotent success.
	runner.forgetOut = func(path string) string {
		b, _ := json.Marshal([]map[string]string{{"path": path, "status": "absent"}})
		return string(b)
	}
	res, err = cleaner.ForgetPersistentGrant(`C:\ProgramData\pqsrt\srt-win.exe`, `D:\pieqi\home`)
	if err != nil || res.Status != "absent" {
		t.Fatalf("absent forget res=%+v err=%v", res, err)
	}

	// unexpected status / missing path / command failure are errors.
	runner.forgetOut = func(path string) string {
		b, _ := json.Marshal([]map[string]string{{"path": path, "status": "failed"}})
		return string(b)
	}
	if _, err := cleaner.ForgetPersistentGrant(`C:\ProgramData\pqsrt\srt-win.exe`, `D:\x`); err == nil {
		t.Fatal("unexpected forget status accepted")
	}
	runner.forgetOut = func(string) string { return `[{"path":"D:\\other","status":"removed"}]` }
	if _, err := cleaner.ForgetPersistentGrant(`C:\ProgramData\pqsrt\srt-win.exe`, `D:\x`); err == nil {
		t.Fatal("forget output missing target path accepted")
	}
	runner.forgetErr = errors.New("exit 1")
	runner.forgetOut = nil
	if _, err := cleaner.ForgetPersistentGrant(`C:\ProgramData\pqsrt\srt-win.exe`, `D:\x`); err == nil {
		t.Fatal("forget command failure accepted")
	}
	runner.statusErr = errors.New("exit 1")
	if _, err := cleaner.ListPersistentGrants(`C:\ProgramData\pqsrt\srt-win.exe`); err == nil {
		t.Fatal("status command failure accepted")
	}
}

func TestParsePersistentGrantsStatusJSON_Invalid(t *testing.T) {
	if _, err := ParsePersistentGrantsStatusJSON([]byte("not-json")); err == nil {
		t.Fatal("invalid status JSON accepted")
	}
	// Default state derivation when state omitted.
	st, err := ParsePersistentGrantsStatusJSON([]byte(`{"user":{"persistent_grants":{"roots":["D:\\a"]}}}`))
	if err != nil || st.State != "present" || len(st.Roots) != 1 {
		t.Fatalf("derived state=%+v err=%v", st, err)
	}
	st, err = ParsePersistentGrantsStatusJSON([]byte(`{"user":{"persistent_grants":{"state":"none","roots":[]}}}`))
	if err != nil || st.State != "none" {
		t.Fatalf("none state=%+v err=%v", st, err)
	}
}

func TestDataRootGrantOwnership_LedgerAndPrefix(t *testing.T) {
	dataRoot := t.TempDir()
	ledgerDir := filepath.Join(dataRoot, "sandbox")
	if err := os.MkdirAll(ledgerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sharedRoot := filepath.Join(t.TempDir(), "repo", ".git", "objects")
	ledger := `{"repos":{"repo":["` + strings.ReplaceAll(sharedRoot, `\`, `\\`) + `"]}}`
	if err := os.WriteFile(filepath.Join(ledgerDir, "shared_roots.json"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	own := NewDataRootGrantOwnership(dataRoot)
	if owned, known := own.Owns(sharedRoot); !owned || !known {
		t.Fatalf("shared root ownership=%v/%v want true/true", owned, known)
	}
	taskRoot := filepath.Join(dataRoot, "sandbox", "tasks", "t1", "attempt-1", "home")
	if owned, known := own.Owns(taskRoot); !owned || !known {
		t.Fatalf("data-root task ownership=%v/%v want true/true", owned, known)
	}
	if owned, known := own.Owns(filepath.Join(t.TempDir(), "unrelated")); owned || known {
		t.Fatalf("unrelated root ownership=%v/%v want false/false", owned, known)
	}
	// Malformed ledger stays conservative for non-data-root paths.
	if err := os.WriteFile(filepath.Join(ledgerDir, "shared_roots.json"), []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	own2 := NewDataRootGrantOwnership(dataRoot)
	if owned, known := own2.Owns(sharedRoot); owned || known {
		t.Fatalf("malformed ledger root ownership=%v/%v want false/false", owned, known)
	}
	if owned, known := own2.Owns(taskRoot); !owned || !known {
		t.Fatalf("data-root task ownership with malformed ledger=%v/%v want true/true", owned, known)
	}
}
