package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"pieqi/internal/config"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func secretPolicyContainsPath(specs []sandbox.DenySpec, want string) bool {
	key := filepath.Clean(want)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	for _, sp := range specs {
		got := filepath.Clean(sp.Path)
		if runtime.GOOS == "windows" {
			got = strings.ToLower(got)
		}
		if got == key {
			return true
		}
	}
	return false
}

func snapshotContainsPath(states []sandbox.SecretDenyState, want string) bool {
	key := filepath.Clean(want)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	for _, st := range states {
		got := filepath.Clean(st.Path)
		if runtime.GOOS == "windows" {
			got = strings.ToLower(got)
		}
		if got == key {
			return true
		}
		canon := filepath.Clean(st.CanonicalPath)
		if runtime.GOOS == "windows" {
			canon = strings.ToLower(canon)
		}
		if canon == key {
			return true
		}
	}
	return false
}

func TestSandboxSecretPolicy_BuildFromConfigIncludesBaselineAndExplicit(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	extraBinding := filepath.Join(dataRoot, "custom_feishu_binding.json")
	extraLark := filepath.Join(dataRoot, "custom_lark_credentials.json")
	explicitDir := filepath.Join(t.TempDir(), "vault")
	cfg := &config.Config{}
	cfg.Auth.FeishuBindingFile = extraBinding
	cfg.Channels.Lark.CredentialsFile = extraLark
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
		{Path: explicitDir, DenyRead: true, DenyWrite: true, Reason: "configured"},
		{Path: explicitDir, DenyRead: true, DenyWrite: true, Reason: "duplicate"},
	}
	if runtime.GOOS == "windows" {
		cfg.Sandbox.SecretDeny = append(cfg.Sandbox.SecretDeny,
			config.SandboxSecretDenySpec{Path: strings.ToLower(explicitDir), DenyRead: true, DenyWrite: false, Reason: "case-dup"})
	}
	policy, err := BuildSandboxSecretDenyPolicy(cfg, dataRoot)
	if err != nil {
		t.Fatalf("BuildSandboxSecretDenyPolicy: %v", err)
	}
	specs, err := policy(&model.Task{ID: "t-policy"})
	if err != nil {
		t.Fatalf("policy callback: %v", err)
	}
	for _, want := range []string{
		explicitDir,
		extraBinding,
		extraLark,
		filepath.Join(dataRoot, "secrets"),
		filepath.Join(dataRoot, "feishu_binding.json"),
		filepath.Join(dataRoot, "lark_credentials.json"),
		filepath.Join(dataRoot, "cloudflared_token"),
		filepath.Join(dataRoot, "config.yaml"),
	} {
		if !secretPolicyContainsPath(specs, want) {
			t.Fatalf("policy missing %q: %+v", want, specs)
		}
	}
	countExplicit := 0
	for _, sp := range specs {
		if filepath.Clean(sp.Path) == filepath.Clean(explicitDir) ||
			(runtime.GOOS == "windows" && strings.EqualFold(filepath.Clean(sp.Path), filepath.Clean(explicitDir))) {
			countExplicit++
			if !sp.DenyRead || !sp.DenyWrite {
				t.Fatalf("explicit merged spec must keep deny_read+deny_write: %+v", sp)
			}
		}
		if sp.DenyRead == false && sp.DenyWrite == false {
			t.Fatalf("empty deny spec leaked: %+v", sp)
		}
	}
	if countExplicit != 1 {
		t.Fatalf("explicit path should be deduped to 1 spec, got %d: %+v", countExplicit, specs)
	}
}

func TestSandboxSecretPolicy_MissingEmptyInvalidFailClosed(t *testing.T) {
	dataRoot := t.TempDir()
	absPath := filepath.Join(t.TempDir(), "vault")
	cases := []struct {
		name string
		cfg  *config.Config
		code string
	}{
		{"nil-cfg", nil, SandboxWiringCodeSecretPolicyUnconfigured},
		{"missing", &config.Config{}, SandboxWiringCodeSecretPolicyUnconfigured},
		{"empty-list", &config.Config{Sandbox: config.SandboxConfig{SecretDeny: []config.SandboxSecretDenySpec{}}}, SandboxWiringCodeSecretPolicyUnconfigured},
		{"empty-path", &config.Config{Sandbox: config.SandboxConfig{SecretDeny: []config.SandboxSecretDenySpec{{Path: "   ", DenyRead: true}}}}, SandboxWiringCodeSecretPolicyInvalid},
		{"relative-path", &config.Config{Sandbox: config.SandboxConfig{SecretDeny: []config.SandboxSecretDenySpec{{Path: "relative/vault", DenyRead: true, DenyWrite: true}}}}, SandboxWiringCodeSecretPolicyInvalid},
		{"drive-relative", &config.Config{Sandbox: config.SandboxConfig{SecretDeny: []config.SandboxSecretDenySpec{{Path: "C:vault", DenyRead: true, DenyWrite: true}}}}, SandboxWiringCodeSecretPolicyInvalid},
		{"no-flags", &config.Config{Sandbox: config.SandboxConfig{SecretDeny: []config.SandboxSecretDenySpec{{Path: absPath}}}}, SandboxWiringCodeSecretPolicyInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := BuildSandboxSecretDenyPolicy(tc.cfg, dataRoot)
			if policy != nil || err == nil {
				t.Fatalf("policy=%v err=%v want nil,error", policy != nil, err)
			}
			if got := SandboxWiringErrorCode(err); got != tc.code {
				t.Fatalf("code=%q want %q (err=%v)", got, tc.code, err)
			}
			msg := err.Error()
			if strings.Contains(msg, absPath) || strings.Contains(msg, "relative/vault") || strings.Contains(msg, "C:vault") {
				t.Fatalf("error leaked secret path plaintext: %q", msg)
			}
		})
	}
	// dataRoot 为空：基线无法构造，fail-closed。
	cfg := &config.Config{}
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{{Path: absPath, DenyRead: true, DenyWrite: true}}
	if _, err := BuildSandboxSecretDenyPolicy(cfg, ""); SandboxWiringErrorCode(err) != SandboxWiringCodeSecretPolicyInvalid {
		t.Fatalf("empty data root err=%v code=%q", err, SandboxWiringErrorCode(err))
	}
}

func TestSandboxSecretPolicy_AutoLeaseMaterializeWithConfiguredPolicy(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	work := t.TempDir()
	secretDir, _ := newAutoLeaseSecretDir(t)
	cfg := &config.Config{}
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
		{Path: secretDir, DenyRead: true, DenyWrite: true, Reason: "configured_credential"},
	}
	policy, err := BuildSandboxSecretDenyPolicy(cfg, dataRoot)
	if err != nil {
		t.Fatalf("BuildSandboxSecretDenyPolicy: %v", err)
	}
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, policy)
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer rt.Close()
	if rt.secretDenyPolicy == nil {
		t.Fatal("production secret deny policy was not injected into runtime")
	}
	task := makeAutoLeaseTask(t, store, work)
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	plan, err := rt.PlanForTask(task)
	if err != nil {
		t.Fatalf("PlanForTask: %v", err)
	}
	if plan.Revision == 0 || len(plan.Grants) != 4 {
		t.Fatalf("auto lease plan=%+v grants=%d", plan, len(plan.Grants))
	}
	calls := backend.Calls()
	firstAllow, lastDeny, denyCount := -1, -1, 0
	for i, c := range calls {
		switch c.Op {
		case sandbox.ACLOpGrantDenyRead, sandbox.ACLOpGrantDenyWrite:
			denyCount++
			lastDeny = i
		case sandbox.ACLOpGrantWrite:
			if firstAllow < 0 {
				firstAllow = i
			}
		}
	}
	if denyCount < 2 || firstAllow < 0 || lastDeny >= firstAllow {
		t.Fatalf("materialize order wrong (deny must precede allow): calls=%+v", calls)
	}
	if !backend.HasEntry(sandbox.SecretDenyPrincipal, secretDir, sandbox.ACLAccessDenyRead) ||
		!backend.HasEntry(sandbox.SecretDenyPrincipal, secretDir, sandbox.ACLAccessDenyWrite) {
		t.Fatalf("configured secret deny not materialized: entries=%+v", backend.Entries())
	}
	if !rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatal("secret deny holder not present")
	}
	snap := rt.secrets.Snapshot()
	if !snapshotContainsPath(snap, secretDir) || !snapshotContainsPath(snap, filepath.Join(dataRoot, "secrets")) {
		t.Fatalf("snapshot missing explicit/baseline secret paths: %+v", snap)
	}
	rows, savedRev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || savedRev != plan.Revision || len(rows) != 4 {
		t.Fatalf("persisted rows=%d rev=%d err=%v planRev=%d", len(rows), savedRev, err, plan.Revision)
	}
}

func TestSandboxSecretPolicy_HardLinkFailClosedRedactedNoState(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hardlink enumeration tests")
	}
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	work := t.TempDir()
	secretDir := filepath.Join(t.TempDir(), "credential-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "host_credential.txt")
	if err := os.WriteFile(secretFile, []byte("not-a-real-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliasFile := filepath.Join(t.TempDir(), "alias_credential.txt")
	if err := os.Link(secretFile, aliasFile); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	cfg := &config.Config{}
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
		{Path: secretDir, DenyRead: true, DenyWrite: true, Reason: "credential"},
	}
	policy, err := BuildSandboxSecretDenyPolicy(cfg, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, policy))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)
	task := makeAutoLeaseTask(t, store, work)
	runner.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskFailed || got.FailureClass != model.FailureClassSandboxInitFailed {
		t.Fatalf("task=%+v want failed/%s", got, model.FailureClassSandboxInitFailed)
	}
	if !strings.Contains(got.Error, sandbox.ReasonHardLinkDetected) {
		t.Fatalf("Error=%q want %s", got.Error, sandbox.ReasonHardLinkDetected)
	}
	for _, leaked := range []string{secretDir, filepath.Base(secretDir), secretFile, aliasFile, filepath.Base(aliasFile)} {
		if strings.Contains(got.Error, leaked) {
			t.Fatalf("task error leaked secret path %q: %q", leaked, got.Error)
		}
		for _, ev := range got.Events {
			if strings.Contains(ev.Text, leaked) {
				t.Fatalf("task event leaked secret path %q: %+v", leaked, ev)
			}
		}
	}
	if got.CurrentDecision != nil {
		t.Fatalf("must not show approval card: %+v", got.CurrentDecision)
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings written despite hardlink failure: %v", err)
	}
	if rt.leases.CurrentRevision() != 0 || len(rt.leases.Plan().Grants) != 0 {
		t.Fatalf("lease/revision advanced on hardlink failure: rev=%d plan=%+v", rt.leases.CurrentRevision(), rt.leases.Plan())
	}
	if len(backend.Entries()) != 0 || len(rt.secrets.Snapshot()) != 0 {
		t.Fatalf("ACL/secret state leaked on hardlink failure: entries=%+v secrets=%+v", backend.Entries(), rt.secrets.Snapshot())
	}
	rows, rev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || len(rows) != 0 || rev != 0 {
		t.Fatalf("persisted lease rows leaked: rows=%d rev=%d err=%v", len(rows), rev, err)
	}
}

func TestSandboxSecretPolicy_ResolveTargetsDualPathForLink(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "credential-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretDir, "host_credential.txt"), []byte("not-a-real-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link-vault")
	if err := os.Symlink(secretDir, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		out, jerr := exec.Command("cmd", "/c", "mklink", "/J", link, secretDir).CombinedOutput()
		if jerr != nil {
			t.Skipf("symlink/junction unavailable: %v (%s)", jerr, strings.TrimSpace(string(out)))
		}
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	cfg := &config.Config{}
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{
		{Path: link, DenyRead: true, DenyWrite: true, Reason: "linked_credential"},
	}
	policy, err := BuildSandboxSecretDenyPolicy(cfg, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	specs, err := policy(nil)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := (&sandbox.SecretPolicy{Specs: specs}).ResolveTargets()
	if err != nil {
		t.Fatalf("ResolveTargets: %v", err)
	}
	foundGiven, foundTarget := false, false
	for _, tg := range targets {
		if !tg.DenyRead || !tg.DenyWrite {
			t.Fatalf("deny flags lost: %+v", tg)
		}
		if sameCleanSecretPolicyPath(tg.Path, link) {
			foundGiven = true
		}
		if sameCleanSecretPolicyPath(tg.Path, secretDir) || sameCleanSecretPolicyPath(tg.CanonicalPath, secretDir) {
			foundTarget = true
		}
	}
	if !foundGiven || !foundTarget {
		t.Fatalf("link and target dual paths must both be registered: given=%v target=%v targets=%+v",
			foundGiven, foundTarget, targets)
	}
}

func sameCleanSecretPolicyPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
