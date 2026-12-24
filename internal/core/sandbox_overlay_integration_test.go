package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func resolvedTestPath(p string) string {
	p = strings.TrimSpace(p)
	if r, err := filepath.EvalSymlinks(p); err == nil && r != "" {
		p = r
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return strings.ToLower(filepath.Clean(p))
}

func fakeHasEntryAt(b *sandbox.FakeACLBackend, principal, access, wantPath string) bool {
	want := resolvedTestPath(wantPath)
	for _, e := range b.Entries() {
		if e.Principal == principal && e.Access == access && resolvedTestPath(e.Path) == want {
			return true
		}
	}
	return false
}

func countFakeEntries(b *sandbox.FakeACLBackend, principal, access string) int {
	n := 0
	for _, e := range b.Entries() {
		if e.Principal == principal && e.Access == access {
			n++
		}
	}
	return n
}

func countFakeCalls(b *sandbox.FakeACLBackend, op, principal string) int {
	n := 0
	for _, c := range b.Calls() {
		if c.Op == op && c.Principal == principal {
			n++
		}
	}
	return n
}

func sharedPrincipalForRepo(repo string) string {
	abs, err := filepath.Abs(repo)
	if err == nil {
		repo = abs
	}
	return "shared-root:" + strings.ToLower(filepath.Clean(repo))
}

func assertNoSharedRootClaimedOrGranted(t *testing.T, plan sandbox.LeasePlan, roots []string, shared []string, wantRoots ...string) {
	t.Helper()
	for _, sr := range shared {
		for _, g := range plan.Grants {
			if resolvedTestPath(g.Resource.Value) == resolvedTestPath(sr) {
				t.Fatalf("shared root %q must not be a LeasePlan grant: %+v", sr, g)
			}
		}
		for _, r := range roots {
			if resolvedTestPath(r) == resolvedTestPath(sr) {
				t.Fatalf("shared root %q must not be an AttemptRegistry claim: %v", sr, roots)
			}
		}
	}
	if len(roots) != len(wantRoots)+1 {
		t.Fatalf("attempt claims=%v want work root(s) %v + private read root", roots, wantRoots)
	}
	for _, want := range wantRoots {
		found := false
		for _, r := range roots {
			if resolvedTestPath(r) == resolvedTestPath(want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("attempt claims=%v missing work root %q", roots, want)
		}
	}
	for _, r := range roots {
		isWork := false
		for _, want := range wantRoots {
			if resolvedTestPath(r) == resolvedTestPath(want) {
				isWork = true
				break
			}
		}
		if isWork {
			continue
		}
		foundRead := len(plan.Grants) == 0 // post-cleanup: claims retained, plan already revoked
		for _, g := range plan.Grants {
			if g.Operation == sandbox.OperationRead && resolvedTestPath(g.Resource.Value) == resolvedTestPath(r) {
				foundRead = true
				break
			}
		}
		if !foundRead {
			t.Fatalf("attempt claim %q is neither work root nor an explicit read grant: %v", r, roots)
		}
	}
}

func TestSandboxAutoLease_RealGitRepoOverlaySharedRootsAndCleanup(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	repo := initRepo(t, t.TempDir(), "main")
	cfgBefore, err := os.ReadFile(filepath.Join(repo, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy()))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	task := makeAutoLeaseTask(t, store, repo)
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	cfgAfter, err := os.ReadFile(filepath.Join(repo, ".git", "config"))
	if err != nil || string(cfgAfter) != string(cfgBefore) {
		t.Fatalf("existing .git/config modified: err=%v before=%q after=%q", err, string(cfgBefore), string(cfgAfter))
	}
	for _, want := range []struct {
		path  string
		isDir bool
	}{
		{filepath.Join(repo, ".git", "config.worktree"), false},
		{filepath.Join(repo, ".git", "modules"), true},
		{filepath.Join(repo, ".git", "packed-refs"), false},
		{filepath.Join(repo, ".worktrees"), true},
	} {
		st, serr := os.Stat(want.path)
		if serr != nil {
			t.Fatalf("overlay placeholder %q missing: %v", want.path, serr)
		}
		if st.IsDir() != want.isDir {
			t.Fatalf("overlay placeholder %q isDir=%v want %v", want.path, st.IsDir(), want.isDir)
		}
		if !want.isDir && st.Size() != 0 {
			t.Fatalf("overlay placeholder file %q size=%d want 0", want.path, st.Size())
		}
	}

	ov, err := sandbox.ProjectRootOverlay(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.DenyPaths) != 9 {
		t.Fatalf("project overlay deny=%d want 9", len(ov.DenyPaths))
	}
	for _, dp := range ov.DenyPaths {
		if !fakeHasEntryAt(backend, sandbox.SecretDenyPrincipal, sandbox.ACLAccessDenyWrite, dp) {
			t.Fatalf("overlay deny-write ACE missing for %q: %+v", dp, backend.Entries())
		}
	}
	if got := countFakeEntries(backend, sandbox.SecretDenyPrincipal, sandbox.ACLAccessDenyWrite); got != 9 {
		t.Fatalf("project overlay deny-write entries=%d want 9", got)
	}

	plan, err := rt.PlanForTask(task)
	if err != nil || len(plan.Grants) != 4 {
		t.Fatalf("PlanForTask plan=%+v err=%v", plan, err)
	}
	shared, err := sandbox.SharedRootsForRepo(repo)
	if err != nil || len(shared) != 3 {
		t.Fatalf("SharedRootsForRepo=%v err=%v", shared, err)
	}
	roots := rt.attempts.RootsOf(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1))
	assertNoSharedRootClaimedOrGranted(t, plan, roots, shared, repo)

	sharedPrincipal := sharedPrincipalForRepo(repo)
	if !backend.HasPrincipal(sharedPrincipal) {
		t.Fatalf("shared root principal missing: %+v", backend.Entries())
	}
	for _, sr := range shared {
		if !fakeHasEntryAt(backend, sharedPrincipal, sandbox.ACLAccessWrite, sr) {
			t.Fatalf("shared root persistent grant missing for %q: %+v", sr, backend.Entries())
		}
	}
	if got := countFakeCalls(backend, sandbox.ACLOpGrantWrite, sharedPrincipal); got != 3 {
		t.Fatalf("shared root GrantWrite calls=%d want 3", got)
	}
	ledgerPath := filepath.Join(dataRoot, "sandbox", "shared_roots.json")
	if _, err := os.Stat(ledgerPath); err != nil {
		t.Fatalf("shared roots ledger missing: %v", err)
	}

	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("CleanupTask: %v", err)
	}
	if len(rt.leases.Plan().Grants) != 0 {
		t.Fatalf("lease grants not revoked: %+v", rt.leases.Plan())
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("attempt principal not reclaimed: %+v", backend.Entries())
	}
	if rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatal("secret holder not released")
	}
	if rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatal("attempt not retired")
	}
	if got := countFakeEntries(backend, sandbox.SecretDenyPrincipal, sandbox.ACLAccessDenyWrite); got != 0 {
		t.Fatalf("overlay deny entries left after cleanup: %d %+v", got, backend.Entries())
	}
	if !backend.HasPrincipal(sharedPrincipal) {
		t.Fatalf("task cleanup forgot shared root principal: %+v", backend.Entries())
	}
	for _, sr := range shared {
		if !fakeHasEntryAt(backend, sharedPrincipal, sandbox.ACLAccessWrite, sr) {
			t.Fatalf("task cleanup removed shared root grant %q: %+v", sr, backend.Entries())
		}
	}
	if got := countFakeCalls(backend, sandbox.ACLOpGrantWrite, sharedPrincipal); got != 3 {
		t.Fatalf("shared root GrantWrite calls after cleanup=%d want 3", got)
	}
	if _, err := os.Stat(ledgerPath); err != nil {
		t.Fatalf("shared roots ledger removed by task cleanup: %v", err)
	}
	// 清理后 AttemptRegistry 的 claim 仍只有任务写根，共享根从未被登记为 claim。
	rootsAfter := rt.attempts.RootsOf(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1))
	assertNoSharedRootClaimedOrGranted(t, sandbox.LeasePlan{}, rootsAfter, shared, repo)
}

func TestSandboxAutoLease_WorktreeLayoutOverlaySharedRootsAndCleanup(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	repo := initRepo(t, t.TempDir(), "main")
	wt := filepath.Join(repo, ".worktrees", "wt-layout")
	mustGit(t, repo, "worktree", "add", "-b", "task/wt-layout", wt, "main")
	pointerBefore, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	gitDir, err := sandbox.ResolveWorktreeGitDir(wt)
	if err != nil {
		t.Fatalf("ResolveWorktreeGitDir: %v", err)
	}
	commondirBefore, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		t.Fatal(err)
	}

	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy()))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	task, err := store.Create(&model.Task{
		ProjectID: "p-wt-layout", ProjectPath: repo, WorktreePath: wt, Worktree: true,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	pointerAfter, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil || string(pointerAfter) != string(pointerBefore) {
		t.Fatalf("worktree .git pointer overwritten: err=%v before=%q after=%q", err, string(pointerBefore), string(pointerAfter))
	}
	commondirAfter, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil || string(commondirAfter) != string(commondirBefore) {
		t.Fatalf("gitdir/commondir overwritten: err=%v before=%q after=%q", err, string(commondirBefore), string(commondirAfter))
	}
	if _, err := os.Stat(filepath.Join(gitDir, "config.worktree")); err != nil {
		t.Fatalf("worktree overlay config.worktree placeholder missing: %v", err)
	}

	ov, err := sandbox.WorktreeOverlay(wt, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.DenyPaths) != 5 {
		t.Fatalf("worktree overlay deny=%d want 5", len(ov.DenyPaths))
	}
	for _, dp := range ov.DenyPaths {
		if !fakeHasEntryAt(backend, sandbox.SecretDenyPrincipal, sandbox.ACLAccessDenyWrite, dp) {
			t.Fatalf("worktree overlay deny-write ACE missing for %q: %+v", dp, backend.Entries())
		}
	}
	if got := countFakeEntries(backend, sandbox.SecretDenyPrincipal, sandbox.ACLAccessDenyWrite); got != 5 {
		t.Fatalf("worktree overlay deny-write entries=%d want 5", got)
	}
	for _, wantDeny := range []string{
		filepath.Join(gitDir, "commondir"),
		filepath.Join(gitDir, "gitdir"),
		filepath.Join(gitDir, "config.worktree"),
	} {
		found := false
		for _, dp := range ov.DenyPaths {
			if resolvedTestPath(dp) == resolvedTestPath(wantDeny) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("worktree overlay missing deny path %q: %v", wantDeny, ov.DenyPaths)
		}
	}
	if !fakeHasEntryAt(backend, sandbox.AttemptPrincipal(task.ID, 1), sandbox.ACLAccessWrite, gitDir) {
		t.Fatalf("worktree gitdir write ACE missing: %+v", backend.Entries())
	}

	plan, err := rt.PlanForTask(task)
	if err != nil || len(plan.Grants) != 7 {
		t.Fatalf("PlanForTask plan=%+v err=%v", plan, err)
	}
	rootOps := map[string]int{}
	readGrant := false
	privRoot := sandbox.TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())
	for _, g := range plan.Grants {
		if g.Operation == sandbox.OperationRead {
			if !sameTestPath(g.Resource.Value, privRoot) {
				t.Fatalf("worktree layout read grant path=%q want private root %q", g.Resource.Value, privRoot)
			}
			readGrant = true
			continue
		}
		key := resolvedTestPath(g.Resource.Value)
		if key != resolvedTestPath(wt) && key != resolvedTestPath(gitDir) {
			t.Fatalf("worktree layout grant path=%q want %q or %q", g.Resource.Value, wt, gitDir)
		}
		rootOps[key]++
	}
	if rootOps[resolvedTestPath(wt)] != 3 || rootOps[resolvedTestPath(gitDir)] != 3 || !readGrant {
		t.Fatalf("worktree layout grant roots=%v read=%v want wt+gitdir x3 each + private read", rootOps, readGrant)
	}
	shared, err := sandbox.SharedRootsForRepo(repo)
	if err != nil || len(shared) != 3 {
		t.Fatalf("SharedRootsForRepo=%v err=%v", shared, err)
	}
	roots := rt.attempts.RootsOf(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1))
	assertNoSharedRootClaimedOrGranted(t, plan, roots, shared, wt, gitDir)
	sharedPrincipal := sharedPrincipalForRepo(repo)
	if !backend.HasPrincipal(sharedPrincipal) {
		t.Fatalf("shared root principal missing: %+v", backend.Entries())
	}

	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("CleanupTask: %v", err)
	}
	if len(rt.leases.Plan().Grants) != 0 || rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatalf("worktree task cleanup incomplete: plan=%+v", rt.leases.Plan())
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatalf("worktree task cleanup left attempt principal: %+v", backend.Entries())
	}
	if got := countFakeEntries(backend, sandbox.SecretDenyPrincipal, sandbox.ACLAccessDenyWrite); got != 0 {
		t.Fatalf("worktree overlay deny entries left after cleanup: %d %+v", got, backend.Entries())
	}
	if !backend.HasPrincipal(sharedPrincipal) {
		t.Fatalf("worktree task cleanup forgot shared root principal: %+v", backend.Entries())
	}
}

func TestEnsureTaskReady_WorktreeLayoutPrecheckFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*model.Task)
	}{
		{"single-worktree-equals-project-root", func(task *model.Task) { task.Worktree = true }},
		{"requirement-task-without-worktree", func(task *model.Task) { task.RequirementID = "req-layout"; task.Title = "delivery task" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newWiringTestStore(t)
			backend := sandbox.NewFakeACLBackend()
			rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy()))
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			repo := t.TempDir()
			if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			task := makeAutoLeaseTask(t, store, repo)
			tc.mutate(task)
			updated, err := store.Update(task.ID, func(x *model.Task) bool {
				x.Worktree = task.Worktree
				x.RequirementID = task.RequirementID
				x.Title = task.Title
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			if updated != nil {
				task = updated
			}
			err = rt.EnsureTaskReady(context.Background(), task)
			if SandboxWiringErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
				t.Fatalf("EnsureTaskReady err=%v code=%q want %s", err, SandboxWiringErrorCode(err), sandbox.LayoutCodeWorktreeRequired)
			}
			if rt.leases.CurrentRevision() != 0 || len(rt.leases.Plan().Grants) != 0 {
				t.Fatalf("layout rejection advanced lease state: rev=%d plan=%+v", rt.leases.CurrentRevision(), rt.leases.Plan())
			}
			if len(backend.Entries()) != 0 {
				t.Fatalf("layout rejection materialized ACL entries: %+v", backend.Entries())
			}
		})
	}
}
