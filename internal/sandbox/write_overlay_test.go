package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestProjectRootOverlay_Has8DenyItemsAndPlaceholders(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(gitDir, "config")
	if err := os.WriteFile(cfgPath, []byte("[core]\n\trepositoryformatversion = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ov, err := ProjectRootOverlay(repo)
	if err != nil {
		t.Fatalf("ProjectRootOverlay: %v", err)
	}
	if len(ov.DenyPaths) != 8 || len(ov.Placeholders) != 8 {
		t.Fatalf("deny=%d placeholders=%d want 8/8", len(ov.DenyPaths), len(ov.Placeholders))
	}
	want := []string{
		filepath.Join(gitDir, "config"),
		filepath.Join(gitDir, "hooks"),
		filepath.Join(gitDir, "info"),
		filepath.Join(gitDir, "objects", "info"),
		filepath.Join(gitDir, "modules"),
		filepath.Join(gitDir, "worktrees"),
		filepath.Join(gitDir, "config.worktree"),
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
	for _, it := range ov.Placeholders {
		st, err := os.Stat(it.Path)
		if err != nil {
			t.Fatalf("placeholder %q missing: %v", it.Path, err)
		}
		if st.IsDir() != it.IsDir {
			t.Fatalf("placeholder %q isDir=%v want %v", it.Path, st.IsDir(), it.IsDir)
		}
		if !it.IsDir && !sameResolvedPath(it.Path, cfgPath) && st.Size() != 0 {
			t.Fatalf("placeholder file %q size=%d want 0", it.Path, st.Size())
		}
	}
	specs := ov.DenySpecs()
	if len(specs) != 8 {
		t.Fatalf("DenySpecs=%d want 8", len(specs))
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
	if len(specs) != 8 {
		t.Fatalf("specs=%d want 8 overlay deny-write specs", len(specs))
	}
	for _, sp := range specs {
		if !sp.DenyWrite || sp.DenyRead || sp.Reason != overlayDenyReason {
			t.Fatalf("bad overlay spec: %+v", sp)
		}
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
