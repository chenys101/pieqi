package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeFakeGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return repo
}

func makeFakeLinkedWorktree(t *testing.T, repo, id string) string {
	t.Helper()
	gitDir := filepath.Join(repo, ".git", "worktrees", id)
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "wt-"+id)
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return wt
}

func TestCanonicalGitCommonDir_RepoWorktreeNestedAndErrors(t *testing.T) {
	repo := makeFakeGitRepo(t)
	wt := makeFakeLinkedWorktree(t, repo, "wt1")
	nested := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	want, err := CanonicalGitCommonDir(repo)
	if err != nil {
		t.Fatalf("repo common dir: %v", err)
	}
	for _, p := range []string{nested, wt} {
		got, err := CanonicalGitCommonDir(p)
		if err != nil {
			t.Fatalf("common dir for %q: %v", p, err)
		}
		if got != want {
			t.Fatalf("common dir for %q = %q, want %q", p, got, want)
		}
	}
	if _, err := CanonicalGitCommonDir(t.TempDir()); !errors.Is(err, ErrNotGitRepository) {
		t.Fatalf("non-git err=%v want ErrNotGitRepository", err)
	}
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, ".git"), []byte("not-a-pointer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CanonicalGitCommonDir(bad); err == nil || errors.Is(err, ErrNotGitRepository) {
		t.Fatalf("malformed .git pointer err=%v want fail-closed non-sentinel error", err)
	}
}

func TestRepoSessionLockSet_AcquireBusyQueueReleaseAndActive(t *testing.T) {
	dataRoot := t.TempDir()
	repo := makeFakeGitRepo(t)
	wt := makeFakeLinkedWorktree(t, repo, "wt1")
	set := NewRepoSessionLockSet(dataRoot)
	ctx := context.Background()

	l1, err := set.Acquire(ctx, repo, "task-1", time.Second)
	if err != nil {
		t.Fatalf("Acquire l1: %v", err)
	}
	if l1.TaskID() != "task-1" || !strings.HasPrefix(l1.Key(), "git-common:") {
		t.Fatalf("lock metadata wrong: task=%q key=%q", l1.TaskID(), l1.Key())
	}
	holder, err := RepoSessionActive(dataRoot, repo)
	if err != nil || holder == nil || holder.TaskID != "task-1" {
		t.Fatalf("RepoSessionActive repo holder=%+v err=%v", holder, err)
	}
	holderWT, err := RepoSessionActive(dataRoot, wt)
	if err != nil || holderWT == nil || holderWT.TaskID != "task-1" {
		t.Fatalf("RepoSessionActive worktree holder=%+v err=%v", holderWT, err)
	}

	start := time.Now()
	_, err = set.Acquire(ctx, repo, "task-2", 60*time.Millisecond)
	if RepoSessionErrorCode(err) != RepoSessionCodeBusy {
		t.Fatalf("second acquire err=%v code=%q want %s", err, RepoSessionErrorCode(err), RepoSessionCodeBusy)
	}
	var re *RepoSessionError
	if !errors.As(err, &re) || re.HolderTaskID != "task-1" || !strings.Contains(err.Error(), "task-1") {
		t.Fatalf("busy error missing holder: %+v", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("second acquire did not wait for queue timeout: elapsed=%s", elapsed)
	}
	set2 := NewRepoSessionLockSet(dataRoot)
	if _, err := set2.Acquire(ctx, wt, "task-wt", 30*time.Millisecond); RepoSessionErrorCode(err) != RepoSessionCodeBusy {
		t.Fatalf("worktree/same-repo acquire err=%v code=%q want %s", err, RepoSessionErrorCode(err), RepoSessionCodeBusy)
	}

	if err := l1.Release(); err != nil {
		t.Fatalf("Release l1: %v", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("Release l1 idempotent: %v", err)
	}
	if holder, err := RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("holder after release=%+v err=%v", holder, err)
	}
	l2, err := set.Acquire(ctx, wt, "task-wt", time.Second)
	if err != nil {
		t.Fatalf("Acquire after release via worktree: %v", err)
	}
	if holder, err := RepoSessionActive(dataRoot, repo); err != nil || holder == nil || holder.TaskID != "task-wt" {
		t.Fatalf("repo active after worktree acquire holder=%+v err=%v", holder, err)
	}
	if err := l2.Release(); err != nil {
		t.Fatalf("Release l2: %v", err)
	}
}

func TestRepoSessionLockSet_QueuesUntilRelease(t *testing.T) {
	dataRoot := t.TempDir()
	repo := makeFakeGitRepo(t)
	set := NewRepoSessionLockSet(dataRoot)
	l1, err := set.Acquire(context.Background(), repo, "task-holder", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	type res struct {
		lock *RepoSessionLock
		err  error
	}
	done := make(chan res, 1)
	go func() {
		l, err := set.Acquire(context.Background(), repo, "task-waiter", 2*time.Second)
		done <- res{l, err}
	}()
	time.Sleep(120 * time.Millisecond)
	holder, err := RepoSessionActive(dataRoot, repo)
	if err != nil || holder == nil || holder.TaskID != "task-holder" {
		t.Fatalf("holder while waiter queued=%+v err=%v", holder, err)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.lock == nil {
			t.Fatalf("queued acquire failed after release: lock=%v err=%v", r.lock, r.err)
		}
		if r.lock.TaskID() != "task-waiter" {
			t.Fatalf("queued lock task=%q", r.lock.TaskID())
		}
		if err := r.lock.Release(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued acquire did not complete after holder release")
	}
	if holder, err := RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("holder after queued release=%+v err=%v", holder, err)
	}
}

func TestRepoSessionLockSet_ContextCancelAndNonGitFallback(t *testing.T) {
	dataRoot := t.TempDir()
	dir := t.TempDir()
	set := NewRepoSessionLockSet(dataRoot)
	l, err := set.Acquire(context.Background(), dir, "task-dir", time.Second)
	if err != nil {
		t.Fatalf("non-git acquire: %v", err)
	}
	defer l.Release()
	if !strings.HasPrefix(l.Key(), "path:") {
		t.Fatalf("non-git lock key=%q want path: prefix", l.Key())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = set.Acquire(ctx, dir, "task-dir-2", time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled waiter err=%v want DeadlineExceeded", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("ctx cancel wait too long: %s", time.Since(start))
	}
	if holder, err := RepoSessionActive(dataRoot, dir); err != nil || holder == nil || holder.TaskID != "task-dir" {
		t.Fatalf("non-git active holder=%+v err=%v", holder, err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, ".git"), []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := set.Acquire(context.Background(), bad, "task-bad", time.Second); err == nil || RepoSessionErrorCode(err) == RepoSessionCodeBusy {
		t.Fatalf("malformed .git acquire err=%v want fail-closed error", err)
	}
	if _, err := RepoSessionActive(dataRoot, bad); err == nil {
		t.Fatal("malformed .git active check must fail closed")
	}
}

func TestRepoSessionLockHelperProcess(t *testing.T) {
	if os.Getenv("PIEQI_REPO_LOCK_HELPER") != "1" {
		return
	}
	set := NewRepoSessionLockSet(os.Getenv("PIEQI_REPO_LOCK_DATA"))
	l, err := set.Acquire(context.Background(), os.Getenv("PIEQI_REPO_LOCK_PATH"), "child-task", 80*time.Millisecond)
	if err != nil {
		var re *RepoSessionError
		if RepoSessionErrorCode(err) == RepoSessionCodeBusy && errors.As(err, &re) {
			fmt.Printf("busy:%s\n", re.HolderTaskID)
			os.Exit(0)
		}
		fmt.Printf("err:%v\n", err)
		os.Exit(2)
	}
	fmt.Printf("acquired:%s\n", l.TaskID())
	_ = l.Release()
	os.Exit(0)
}

func runRepoLockHelper(t *testing.T, dataRoot, repo string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRepoSessionLockHelperProcess$")
	cmd.Env = append(os.Environ(),
		"PIEQI_REPO_LOCK_HELPER=1",
		"PIEQI_REPO_LOCK_DATA="+dataRoot,
		"PIEQI_REPO_LOCK_PATH="+repo,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("lock helper process failed: %v output=%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRepoSessionLockSet_CrossProcessFileLockAndHolderMetadata(t *testing.T) {
	dataRoot := t.TempDir()
	repo := makeFakeGitRepo(t)
	set := NewRepoSessionLockSet(dataRoot)
	l, err := set.Acquire(context.Background(), repo, "parent-task", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := runRepoLockHelper(t, dataRoot, repo); got != "busy:parent-task" {
		t.Fatalf("child process result=%q want busy:parent-task", got)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if got := runRepoLockHelper(t, dataRoot, repo); got != "acquired:child-task" {
		t.Fatalf("child process after release=%q want acquired:child-task", got)
	}
	if holder, err := RepoSessionActive(dataRoot, repo); err != nil || holder != nil {
		t.Fatalf("holder after child release=%+v err=%v", holder, err)
	}
}
