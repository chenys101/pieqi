package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestProjectRootOverlay_Has9DenyItemsAndPlaceholders(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(gitDir, "config")
	if err := os.WriteFile(cfgPath, []byte("[core]\n\trepositoryformatversion = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	packedRefsPath := filepath.Join(gitDir, "packed-refs")
	existingPackedRefs := "# pack-refs with: peeled fully-peeled sorted\n"
	if err := os.WriteFile(packedRefsPath, []byte(existingPackedRefs), 0o600); err != nil {
		t.Fatal(err)
	}
	ov, err := ProjectRootOverlay(repo)
	if err != nil {
		t.Fatalf("ProjectRootOverlay: %v", err)
	}
	if len(ov.DenyPaths) != 9 || len(ov.Placeholders) != 9 {
		t.Fatalf("deny=%d placeholders=%d want 9/9", len(ov.DenyPaths), len(ov.Placeholders))
	}
	want := []string{
		filepath.Join(gitDir, "config"),
		filepath.Join(gitDir, "hooks"),
		filepath.Join(gitDir, "info"),
		filepath.Join(gitDir, "objects", "info"),
		filepath.Join(gitDir, "modules"),
		filepath.Join(gitDir, "worktrees"),
		filepath.Join(gitDir, "config.worktree"),
		filepath.Join(gitDir, "packed-refs"),
		filepath.Join(repo, ".worktrees"),
	}
	for i, p := range want {
		if !sameResolvedPath(ov.DenyPaths[i], p) {
			t.Fatalf("deny[%d]=%q want %q", i, ov.DenyPaths[i], p)
		}
	}
	if err := ov.EnsurePlaceholders(); err != nil {
		t.Fatalf("EnsurePlaceholders: %v", err)
	}
	// 已有 .git/config 不能被覆盖。
	b, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(b), "repositoryformatversion") {
		t.Fatalf("existing .git/config overwritten: %q", string(b))
	}
	// 已有 .git/packed-refs 真实内容不能被覆盖。
	b, _ = os.ReadFile(packedRefsPath)
	if string(b) != existingPackedRefs {
		t.Fatalf("existing .git/packed-refs overwritten: %q", string(b))
	}
	for _, it := range ov.Placeholders {
		st, err := os.Stat(it.Path)
		if err != nil {
			t.Fatalf("placeholder %q missing: %v", it.Path, err)
		}
		if st.IsDir() != it.IsDir {
			t.Fatalf("placeholder %q isDir=%v want %v", it.Path, st.IsDir(), it.IsDir)
		}
		if !it.IsDir && !sameResolvedPath(it.Path, cfgPath) && !sameResolvedPath(it.Path, packedRefsPath) && st.Size() != 0 {
			t.Fatalf("placeholder file %q size=%d want 0", it.Path, st.Size())
		}
	}
	specs := ov.DenySpecs()
	if len(specs) != 9 {
		t.Fatalf("DenySpecs=%d want 9", len(specs))
	}
	for _, sp := range specs {
		if !sp.DenyWrite || sp.DenyRead {
			t.Fatalf("overlay spec must be deny-write only: %+v", sp)
		}
	}
}

func TestWorktreeOverlay_Has5DenyItemsAndValidatesPointer(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	wtGitDir := filepath.Join(gitDir, "worktrees", "wt1")
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "gitdir"), []byte("D:/nonexistent/wt/.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(repo, "wt1")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	pointer := "gitdir: " + wtGitDir + "\n"
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte(pointer), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateWorktreeGitDirPointer(wt, repo); err != nil {
		t.Fatalf("ValidateWorktreeGitDirPointer: %v", err)
	}
	ov, err := WorktreeOverlay(wt, repo)
	if err != nil {
		t.Fatalf("WorktreeOverlay: %v", err)
	}
	if len(ov.DenyPaths) != 5 {
		t.Fatalf("deny=%d want 5: %v", len(ov.DenyPaths), ov.DenyPaths)
	}
	want := []string{
		filepath.Join(wt, ".git"),
		filepath.Join(gitDir, "objects", "info"),
		filepath.Join(wtGitDir, "commondir"),
		filepath.Join(wtGitDir, "gitdir"),
		filepath.Join(wtGitDir, "config.worktree"),
	}
	for i, p := range want {
		if !sameResolvedPath(ov.DenyPaths[i], p) {
			t.Fatalf("deny[%d]=%q want %q", i, ov.DenyPaths[i], p)
		}
	}
	if err := ov.EnsurePlaceholders(); err != nil {
		t.Fatalf("EnsurePlaceholders: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(wt, ".git"))
	if string(b) != pointer {
		t.Fatalf("wt/.git pointer overwritten: %q", string(b))
	}
	if _, err := os.Stat(filepath.Join(wtGitDir, "config.worktree")); err != nil {
		t.Fatalf("config.worktree placeholder missing: %v", err)
	}
	// 非法指针 fail-closed。
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, ".git"), []byte("not-a-pointer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WorktreeOverlay(bad, repo); err == nil {
		t.Fatal("malformed worktree .git pointer accepted")
	}
}

func TestSharedRootLedger_GrantsOnceAndNotForgottenByTaskCleanup(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(t.TempDir(), "sandbox", "shared_roots.json")
	ledger, err := OpenSharedRootLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	backend := NewFakeACLBackend()
	principal := "shared-root:" + strings.ToLower(repo)
	granted1, err := ledger.EnsureSharedRoots(context.Background(), backend, repo, principal)
	if err != nil {
		t.Fatalf("EnsureSharedRoots #1: %v", err)
	}
	if len(granted1) != 3 {
		t.Fatalf("granted1=%d want 3: %v", len(granted1), granted1)
	}
	if _, err := os.Stat(ledgerPath); err != nil {
		t.Fatalf("ledger not saved: %v", err)
	}
	// 重新加载 ledger，第二次调用不得重复 grant。
	ledger2, err := OpenSharedRootLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	granted2, err := ledger2.EnsureSharedRoots(context.Background(), backend, repo, principal)
	if err != nil {
		t.Fatalf("EnsureSharedRoots #2: %v", err)
	}
	if len(granted2) != 0 {
		t.Fatalf("second ensure granted again: %v", granted2)
	}
	grantCount := 0
	for _, c := range backend.Calls() {
		if c.Op == ACLOpGrantWrite && c.Principal == principal {
			grantCount++
		}
	}
	if grantCount != 3 {
		t.Fatalf("shared GrantWrite calls=%d want 3", grantCount)
	}
	if !backend.HasPrincipal(principal) {
		t.Fatal("shared principal missing after ensure")
	}
	// 任务清理只回收 attempt principal，不触碰共享根 principal。
	if err := backend.GrantWrite(AttemptPrincipal("task-1", 1), filepath.Join(repo, "work")); err != nil {
		t.Fatal(err)
	}
	if err := backend.RevokePrincipal(AttemptPrincipal("task-1", 1)); err != nil {
		t.Fatal(err)
	}
	if !backend.HasPrincipal(principal) {
		t.Fatal("task cleanup revoked shared root principal")
	}
	for _, c := range backend.Calls() {
		if (c.Op == ACLOpRevokeWrite || c.Op == ACLOpRevokeAll) && c.Principal == principal {
			t.Fatalf("shared principal revoked by task cleanup: %+v", c)
		}
	}
}

func TestPlanLeaseForTask_AppliesProjectOverlayInsideGitRepoOnly(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	task := &model.Task{ID: "t-overlay", ProjectID: "p", ProjectPath: repo, WorktreePath: repo, SandboxMode: model.SandboxModeSandbox}
	plan, specs, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
	})
	if err != nil {
		t.Fatalf("PlanLeaseForTask: %v", err)
	}
	if len(specs) != 9 {
		t.Fatalf("specs=%d want 9 overlay deny-write specs", len(specs))
	}
	packedRefsDenied := false
	for _, sp := range specs {
		if !sp.DenyWrite || sp.DenyRead || sp.Reason != overlayDenyReason {
			t.Fatalf("bad overlay spec: %+v", sp)
		}
		if sameResolvedPath(sp.Path, filepath.Join(repo, ".git", "packed-refs")) {
			packedRefsDenied = true
		}
	}
	if !packedRefsDenied {
		t.Fatalf("overlay specs missing .git/packed-refs: %+v", specs)
	}
	if len(plan.Grants) != 3 {
		t.Fatalf("grants=%d want 3 write roots only", len(plan.Grants))
	}
	shared, _ := SharedRootsForRepo(repo)
	for _, g := range plan.Grants {
		for _, sr := range shared {
			if sameResolvedPath(g.Resource.Value, sr) {
				t.Fatalf("shared root %q must not be a LeasePlan grant", sr)
			}
		}
	}
	// 非 git 临时目录不附加 overlay（保持既有行为）。
	plainDir := t.TempDir()
	plainTask := &model.Task{ID: "t-plain", ProjectID: "p", ProjectPath: plainDir, WorktreePath: plainDir, SandboxMode: model.SandboxModeSandbox}
	_, plainSpecs, err := PlanLeaseForTask(plainTask, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plainSpecs) != 0 {
		t.Fatalf("non-git project got overlay specs: %v", plainSpecs)
	}
}

func TestProjectRootOverlay_PackedRefsPlaceholderCreatedEmptyWhenMissing(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ov, err := ProjectRootOverlay(repo)
	if err != nil {
		t.Fatalf("ProjectRootOverlay: %v", err)
	}
	if err := ov.EnsurePlaceholders(); err != nil {
		t.Fatalf("EnsurePlaceholders: %v", err)
	}
	st, err := os.Stat(filepath.Join(gitDir, "packed-refs"))
	if err != nil {
		t.Fatalf("packed-refs placeholder missing: %v", err)
	}
	if st.IsDir() || st.Size() != 0 {
		t.Fatalf("packed-refs placeholder isDir=%v size=%d want file/0", st.IsDir(), st.Size())
	}
}

func TestPlanLeaseForTask_WorktreeLayoutAddsGitDirWriteRootAndKeepsDenies(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git", "worktrees", "wt-plan")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "gitdir"), []byte("D:/wt/.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(repo, ".worktrees", "wt-plan")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := &model.Task{ID: "t-wt-plan", ProjectID: "p", ProjectPath: repo, WorktreePath: wt, Worktree: true, SandboxMode: model.SandboxModeSandbox}
	plan, specs, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		WriteRoots:   func(*model.Task) ([]string, error) { return []string{wt, gitDir, wt}, nil },
	})
	if err != nil {
		t.Fatalf("PlanLeaseForTask: %v", err)
	}
	if len(plan.Grants) != 6 {
		t.Fatalf("grants=%d want 6 (worktree + gitdir x 3 ops): %+v", len(plan.Grants), plan.Grants)
	}
	rootOps := map[string]map[Operation]int{}
	for _, g := range plan.Grants {
		key := leasePlanPathKey(g.Resource.Value)
		if rootOps[key] == nil {
			rootOps[key] = map[Operation]int{}
		}
		rootOps[key][g.Operation]++
	}
	if len(rootOps) != 2 {
		t.Fatalf("unexpected granted roots: %+v", rootOps)
	}
	for _, wantRoot := range []string{wt, gitDir} {
		ops := rootOps[leasePlanPathKey(wantRoot)]
		for _, op := range []Operation{OperationWrite, OperationDelete, OperationMove} {
			if ops[op] != 1 {
				t.Fatalf("root %q op %q grants=%d want 1 (all=%+v)", wantRoot, op, ops[op], plan.Grants)
			}
		}
	}
	wantDenies := map[string]bool{
		filepath.Join(wt, ".git"):                      false,
		filepath.Join(repo, ".git", "objects", "info"): false,
		filepath.Join(gitDir, "commondir"):             false,
		filepath.Join(gitDir, "gitdir"):                false,
		filepath.Join(gitDir, "config.worktree"):       false,
	}
	if len(specs) != len(wantDenies) {
		t.Fatalf("specs=%d want %d: %+v", len(specs), len(wantDenies), specs)
	}
	for _, sp := range specs {
		for p := range wantDenies {
			if sameResolvedPath(sp.Path, p) {
				wantDenies[p] = true
			}
		}
	}
	for p, seen := range wantDenies {
		if !seen {
			t.Fatalf("overlay deny spec missing for %q: %+v", p, specs)
		}
	}
}

func fakeHasDenyEntryAt(b *FakeACLBackend, principal, path, access string) bool {
	for _, e := range b.Entries() {
		if e.Principal == principal && e.Access == access && pathCompareKey(e.Path) == pathCompareKey(path) {
			return true
		}
	}
	return false
}

func TestSecretDenyManager_CheckGrantOverlayBranchesAndRefCount(t *testing.T) {
	repo := t.TempDir()
	hooks := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := NewFakeACLBackend()
	mgr := NewSecretDenyManager(backend)
	overlaySpec := DenySpec{Path: hooks, DenyWrite: true, Reason: overlayDenyReason}
	if _, err := mgr.AddHolder("task:ov:1", overlaySpec); err != nil {
		t.Fatalf("AddHolder: %v", err)
	}
	if !fakeHasDenyEntryAt(backend, SecretDenyPrincipal, hooks, ACLAccessDenyWrite) {
		t.Fatalf("overlay deny-write ACE not materialized: %+v", backend.Entries())
	}
	grant := func(id, p string) LeaseGrant {
		return LeaseGrant{LeaseID: id, Operation: OperationWrite, Resource: Resource{Kind: "path", Value: p}}
	}
	// 祖先授权允许（overlay 位于写根内，写根本身可以授权；deny 仍拦截其子树）。
	for _, ancestor := range []string{filepath.Join(repo, ".git"), repo} {
		if err := mgr.CheckGrant(grant("g-ancestor", ancestor)); err != nil {
			t.Fatalf("ancestor grant %q must be allowed for overlay deny: %v", ancestor, err)
		}
	}
	// 与 deny 相同或位于 deny 子树内仍拒绝。
	if err := mgr.CheckGrant(grant("g-equal", hooks)); ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("equal grant err=%v code=%q want %s", err, ReasonCode(err), ReasonSecretDenied)
	}
	if err := mgr.CheckGrant(grant("g-child", filepath.Join(hooks, "post-commit"))); ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("child grant err=%v code=%q want %s", err, ReasonCode(err), ReasonSecretDenied)
	}

	// 第二 holder：同 SID deny 只物化一次，引用计数生效。
	callsBefore := len(backend.Calls())
	if _, err := mgr.AddHolder("task:ov:2", overlaySpec); err != nil {
		t.Fatalf("AddHolder 2: %v", err)
	}
	if len(backend.Calls()) != callsBefore {
		t.Fatalf("second holder must not re-apply SID deny ACE: %+v", backend.Calls()[callsBefore:])
	}
	if _, err := mgr.RemoveHolder("task:ov:1"); err != nil {
		t.Fatalf("RemoveHolder 1: %v", err)
	}
	if !mgr.HasHolder("task:ov:2") {
		t.Fatal("second holder missing after first removal")
	}
	if !fakeHasDenyEntryAt(backend, SecretDenyPrincipal, hooks, ACLAccessDenyWrite) {
		t.Fatalf("overlay deny ACE revoked while holder remains: %+v", backend.Entries())
	}
	if err := mgr.CheckGrant(grant("g-equal-2", hooks)); ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("equal grant after partial release err=%v code=%q", err, ReasonCode(err))
	}
	// 最后一个 holder 释放：ACE 撤销，overlay 不再拒绝等值/子路径授权。
	if _, err := mgr.RemoveHolder("task:ov:2"); err != nil {
		t.Fatalf("RemoveHolder 2: %v", err)
	}
	if len(mgr.Snapshot()) != 0 {
		t.Fatalf("snapshot not empty after last holder: %+v", mgr.Snapshot())
	}
	if fakeHasDenyEntryAt(backend, SecretDenyPrincipal, hooks, ACLAccessDenyWrite) {
		t.Fatalf("overlay deny ACE left after last holder release: %+v", backend.Entries())
	}
	if err := mgr.CheckGrant(grant("g-after", hooks)); err != nil {
		t.Fatalf("grant after last holder release err=%v", err)
	}

	// 非 overlay 的显式 deny 仍保持祖先/等值/子树相交一律拒绝。
	secret := filepath.Join(repo, "credential-secret")
	if err := os.MkdirAll(secret, 0o755); err != nil {
		t.Fatal(err)
	}
	other := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := other.AddHolder("task:cred:1", DenySpec{Path: secret, DenyWrite: true, Reason: "credential"}); err != nil {
		t.Fatal(err)
	}
	if err := other.CheckGrant(grant("g-non-overlay-ancestor", repo)); ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("non-overlay ancestor grant err=%v code=%q want %s", err, ReasonCode(err), ReasonSecretDenied)
	}
	if err := other.CheckGrant(grant("g-non-overlay-equal", secret)); ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("non-overlay equal grant err=%v code=%q want %s", err, ReasonCode(err), ReasonSecretDenied)
	}
	if err := other.CheckGrant(grant("g-non-overlay-outside", filepath.Join(repo, "other"))); err != nil {
		t.Fatalf("non-overlay unrelated grant err=%v", err)
	}
}
