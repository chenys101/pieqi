package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestForbiddenSet_GitPointerDenyWrite(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(work, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(work, ".git")
	if err := os.WriteFile(pointer, []byte("gitdir: "+filepath.Join(base, "repo", ".git", "worktrees", "t1")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := ResolveOptions{}
	res, err := NewWorktreeForbiddenSet(work).CheckPath(pointer, opts)
	if err == nil {
		t.Fatalf("write to .git pointer must be rejected: %+v", res)
	}
	if got := ReasonCode(err); got != ReasonForbiddenGitPointer {
		t.Fatalf("code=%q, want %q (err=%v)", got, ReasonForbiddenGitPointer, err)
	}
	if err := CheckWorktreeGitPointerWrite(work, pointer, opts); ReasonCode(err) != ReasonForbiddenGitPointer {
		t.Fatalf("CheckWorktreeGitPointerWrite err=%v, want forbidden_git_pointer", err)
	}
	if _, err := NewWorktreeForbiddenSet(work).CheckPath(filepath.Join(work, "src", "main.go"), opts); err != nil {
		t.Fatalf("normal worktree path must be allowed: %v", err)
	}
}

func TestForbiddenSet_SubtreeBoundaryAndHardLink(t *testing.T) {
	base := t.TempDir()
	forbiddenDir := filepath.Join(base, "secret")
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(forbiddenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	forbiddenFile := filepath.Join(forbiddenDir, "token.txt")
	if err := os.WriteFile(forbiddenFile, []byte("classified"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := NewForbiddenSet(ForbiddenEntry{Path: forbiddenDir}, ForbiddenEntry{Path: forbiddenFile})
	opts := ResolveOptions{}

	if _, err := set.CheckPath(filepath.Join(forbiddenDir, "token.txt"), opts); ReasonCode(err) != ReasonForbiddenPath {
		t.Fatalf("subtree write err=%v, want forbidden_path", err)
	}
	if _, err := set.CheckPath(filepath.Join(base, "secret2", "ok.txt"), opts); err != nil {
		t.Fatalf("secret2 must not be treated as inside secret: %v", err)
	}

	alias := filepath.Join(work, "alias.txt")
	if err := os.Link(forbiddenFile, alias); err != nil {
		t.Skipf("hard link unavailable: %v", err)
	}
	if runtime.GOOS != "windows" {
		t.Skip("hard link identity intersection verified on windows")
	}
	_, err := set.CheckPath(alias, opts)
	if err == nil {
		t.Fatalf("hard link to forbidden file must be rejected")
	}
	if got := ReasonCode(err); got != ReasonForbiddenPath {
		t.Fatalf("hard link reason=%q, want %q (err=%v)", got, ReasonForbiddenPath, err)
	}
}

func TestContainmentPolicy_JunctionRealTargetIntersectsForbidden(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	secretDir := filepath.Join(outside, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "linked")
	makeDirJunctionOrSkip(t, link, outside)

	grant := LeaseGrant{
		LeaseID: "l1", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource:  Resource{Kind: "path", Value: filepath.Join(link, "secret", "x.txt")},
		Operation: OperationWrite, PolicyVersion: "v5",
	}
	policy := &ContainmentPolicy{
		Forbidden:      NewForbiddenSet(ForbiddenEntry{Path: secretDir}),
		ResolveOptions: ResolveOptions{AuthorizedReparsePaths: []string{link}},
	}
	if err := policy.ValidateGrant(grant); ReasonCode(err) != ReasonForbiddenPath {
		t.Fatalf("junction real target forbidden err=%v, want forbidden_path", err)
	}
	policyUnauth := &ContainmentPolicy{Forbidden: policy.Forbidden}
	if err := policyUnauth.ValidateGrant(grant); ReasonCode(err) != ReasonUnauthorizedReparse {
		t.Fatalf("unauthorized junction err=%v, want unauthorized_reparse_point", err)
	}
	grantOK := grant
	grantOK.Resource.Value = filepath.Join(work, "ok", "file.txt")
	if err := policy.ValidateGrant(grantOK); err != nil {
		t.Fatalf("disjoint grant must pass: %v", err)
	}
}

func TestContainmentPolicy_ActiveLeaseIntersection(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	for _, d := range []string{"taskA", "taskB"} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mgr := NewMemoryLeaseManager(nil)
	gA := LeaseGrant{
		LeaseID: "leaseA", TaskID: "taskA", Attempt: 1, Principal: "attempt:taskA:1",
		Resource:  Resource{Kind: "path", Value: filepath.Join(work, "taskA")},
		Operation: OperationWrite, PolicyVersion: "v5",
	}
	if _, err := mgr.Grant(gA); err != nil {
		t.Fatal(err)
	}
	if got := len(mgr.ActiveGrants()); got != 1 {
		t.Fatalf("active grants=%d, want 1", got)
	}

	policy := &ContainmentPolicy{Leases: mgr}
	overlap := LeaseGrant{
		LeaseID: "leaseB1", TaskID: "taskB", Attempt: 1, Principal: "attempt:taskB:1",
		Resource: Resource{Kind: "path", Value: work}, Operation: OperationWrite, PolicyVersion: "v5",
	}
	if err := policy.ValidateGrant(overlap); ReasonCode(err) != ReasonLeaseIntersection {
		t.Fatalf("ancestor overlap err=%v, want lease intersection", err)
	}
	descendant := overlap
	descendant.LeaseID = "leaseB2"
	descendant.Resource.Value = filepath.Join(work, "taskA", "nested")
	if err := policy.ValidateGrant(descendant); ReasonCode(err) != ReasonLeaseIntersection {
		t.Fatalf("descendant overlap err=%v, want lease intersection", err)
	}
	disjoint := overlap
	disjoint.LeaseID = "leaseB3"
	disjoint.Resource.Value = filepath.Join(work, "taskB")
	if err := policy.ValidateGrant(disjoint); err != nil {
		t.Fatalf("disjoint task path must pass: %v", err)
	}
	sameTask := overlap
	sameTask.LeaseID = "leaseA2"
	sameTask.TaskID = "taskA"
	sameTask.Principal = "attempt:taskA:1"
	if err := policy.ValidateGrant(sameTask); err != nil {
		t.Fatalf("overlap within same task/attempt must pass: %v", err)
	}

	planConflict := LeasePlan{Revision: 2, Grants: []LeaseGrant{
		gA,
		{LeaseID: "leaseB4", TaskID: "taskB", Attempt: 1, Principal: "attempt:taskB:1",
			Resource: Resource{Kind: "path", Value: filepath.Join(work, "taskA", "x")}, Operation: OperationWrite, PolicyVersion: "v5"},
	}}
	if err := policy.ValidatePlan(planConflict); ReasonCode(err) != ReasonLeaseIntersection {
		t.Fatalf("plan conflict err=%v, want lease intersection", err)
	}

	if _, err := mgr.Revoke("leaseA"); err != nil {
		t.Fatal(err)
	}
	if got := len(mgr.ActiveGrants()); got != 0 {
		t.Fatalf("active grants after revoke=%d, want 0", got)
	}
	if err := policy.ValidateGrant(descendant); err != nil {
		t.Fatalf("after revoke overlap should pass: %v", err)
	}
}

func runTempGit(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestValidateWorktreeGitDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	base := t.TempDir()
	emptyCfg := filepath.Join(base, "empty-gitconfig")
	if err := os.WriteFile(emptyCfg, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+emptyCfg,
		"GIT_CONFIG_SYSTEM="+emptyCfg,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runTempGit(t, env, repo, "init", "-b", "main")
	runTempGit(t, env, repo, "-c", "user.name=pieqi", "-c", "user.email=pieqi@localhost", "commit", "--allow-empty", "-m", "init")
	wt := filepath.Join(repo, ".worktrees", "t1")
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	runTempGit(t, env, repo, "worktree", "add", "-b", "task/t1", wt)

	got, err := ValidateWorktreeGitDir(context.Background(), wt, repo, "t1")
	if err != nil {
		t.Fatalf("ValidateWorktreeGitDir(worktree) failed: %v", err)
	}
	want, err := WorktreeGitDirExpected(repo, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !sameResolvedPath(canonicalForGitCompare(got), canonicalForGitCompare(want)) {
		t.Fatalf("validated gitdir=%q, want %q", got, want)
	}

	_, err = ValidateWorktreeGitDir(context.Background(), wt, repo, "other")
	if !errors.Is(err, ErrGitDirMismatch) {
		t.Fatalf("wrong id err=%v, want ErrGitDirMismatch", err)
	}
	if ReasonCode(err) != ReasonGitDirMismatch {
		t.Fatalf("wrong id reason=%q, want %q", ReasonCode(err), ReasonGitDirMismatch)
	}
	var me *GitDirMismatchError
	if !errors.As(err, &me) || me.Expected == "" || me.Actual == "" {
		t.Fatalf("expected *GitDirMismatchError with paths, got %T %v", err, err)
	}

	if _, err := ValidateWorktreeGitDir(context.Background(), repo, repo, "t1"); !errors.Is(err, ErrGitDirMismatch) {
		t.Fatalf("main repo prefix err=%v, want ErrGitDirMismatch", err)
	}

	fakeWT := filepath.Join(base, "fakewt")
	if err := os.MkdirAll(fakeWT, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeWT, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateWorktreeGitDir(context.Background(), fakeWT, repo, "t1"); !errors.Is(err, ErrGitDirMismatch) {
		t.Fatalf("fake pointer err=%v, want ErrGitDirMismatch", err)
	}

	if _, err := ValidateWorktreeGitDir(context.Background(), wt, repo, "../evil"); ReasonCode(err) != ReasonInvalidPath {
		t.Fatalf("invalid id err=%v, want invalid_path", err)
	}
}
