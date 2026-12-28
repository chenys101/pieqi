package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// initRepo 在 dir 建一个 git repo，含一次 commit，返回 repo 路径。
func initRepo(t *testing.T, dir, branchName string) string {
	t.Helper()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-b", branchName)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "README.md")
	// git commit 需要身份
	mustGit(t, repo, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "init")
	return repo
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

func TestWorktreeManager_DefaultOutsideRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	// worktreeBase 空 → 仓库外同级 <repo>.worktrees（不再放仓内，避免 project_root
	// 沙箱 overlay 反复处理大目录）
	wm := NewWorktreeManager(zap.NewNop(), "")
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	wtPath, err := wm.Create(ctx, project, "task-in-tree")
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := filepath.Join(filepath.Dir(repo), filepath.Base(repo)+".worktrees")
	if !strings.HasPrefix(wtPath, wantPrefix+string(filepath.Separator)) && wtPath != filepath.Join(wantPrefix, "task-in-tree") {
		t.Fatalf("want under %s, got %s", wantPrefix, wtPath)
	}
	// 仓内不再出现 .worktrees 目录。
	if _, statErr := os.Stat(filepath.Join(repo, ".worktrees")); !os.IsNotExist(statErr) {
		t.Fatalf("worktree must not be created under repo .worktrees: err=%v", statErr)
	}
	if _, err := os.Stat(filepath.Join(wtPath, "README.md")); err != nil {
		t.Fatal(err)
	}
	if err := wm.Cleanup(ctx, project, "task-in-tree", wtPath); err != nil {
		t.Fatal(err)
	}
	// 拒删项目根
	if err := wm.Cleanup(ctx, project, "x", repo); err == nil {
		t.Fatal("cleanup of repo root must fail")
	}
}

func TestWorktreeManager_CreateAndCleanup(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wtBase := filepath.Join(dir, "worktrees")

	wm := NewWorktreeManager(zap.NewNop(), wtBase)
	project := &model.Project{ID: "cb", RepoPath: repo}

	ctx := context.Background()
	wtPath, err := wm.Create(ctx, project, "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtPath); os.IsNotExist(err) {
		t.Fatalf("worktree path not created: %s", wtPath)
	}
	if !branchExists(t, repo, "task/task-1") {
		t.Fatal("branch task/task-1 not found")
	}
	if _, err := os.Stat(filepath.Join(wtPath, "README.md")); err != nil {
		t.Fatal("worktree missing README.md")
	}

	if err := wm.Cleanup(ctx, project, "task-1", wtPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatal("worktree dir should be removed after cleanup")
	}
	if branchExists(t, repo, "task/task-1") {
		t.Fatal("branch should be deleted after cleanup")
	}
}

func TestWorktreeManager_CleanupLegacyPieqiBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	// 模拟旧版分支名仍在仓内：Cleanup 须一并删掉 pieqi/<id>。
	mustGit(t, repo, "branch", "pieqi/legacy-1")
	if err := wm.Cleanup(ctx, project, "legacy-1", ""); err != nil {
		t.Fatal(err)
	}
	if branchExists(t, repo, "pieqi/legacy-1") {
		t.Fatal("legacy pieqi/ branch should be deleted")
	}
}

func TestWorktreeManager_CleanupIdempotent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	wtPath, _ := wm.Create(ctx, project, "task-2")
	wm.Cleanup(ctx, project, "task-2", wtPath)

	if err := wm.Cleanup(ctx, project, "task-2", wtPath); err != nil {
		t.Fatalf("double cleanup should be safe, got: %v", err)
	}
}

// 回归：git 已注销 worktree（后续 remove 返回 not found）但 Windows 上只剩空顶层目录时，
// Cleanup 必须清理该残留空目录并视为成功，否则池 lease 永久卡 recycling。
func TestWorktreeManager_CleanupRemovesEmptyResidualDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	wtPath, err := wm.Create(ctx, project, "task-residual-empty")
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 git 已注销 worktree 元数据但空目录残留。
	mustGit(t, repo, "worktree", "remove", "--force", wtPath)
	if _, statErr := os.Stat(wtPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected git to remove worktree dir, err=%v", statErr)
	}
	if err := os.MkdirAll(wtPath, 0755); err != nil {
		t.Fatal(err)
	}

	if err := wm.Cleanup(ctx, project, "task-residual-empty", wtPath); err != nil {
		t.Fatalf("Cleanup should remove empty residual dir and succeed, got: %v", err)
	}
	if _, statErr := os.Stat(wtPath); !os.IsNotExist(statErr) {
		t.Fatalf("empty residual dir should be removed, stat err=%v", statErr)
	}
	if branchExists(t, repo, "task/task-residual-empty") {
		t.Fatal("task branch should be deleted after cleanup")
	}
}

// 回归：git 已注销但残留目录非空（不可安全删除）时，Cleanup 必须保持错误（fail-closed）。
func TestWorktreeManager_CleanupKeepsErrorForNonEmptyResidualDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	wtPath, err := wm.Create(ctx, project, "task-residual-nonempty")
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "worktree", "remove", "--force", wtPath)
	if err := os.MkdirAll(wtPath, 0755); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(wtPath, "leftover.txt")
	if err := os.WriteFile(leftover, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := wm.Cleanup(ctx, project, "task-residual-nonempty", wtPath); err == nil {
		t.Fatal("Cleanup must return error when residual dir is non-empty")
	}
	if _, statErr := os.Stat(leftover); statErr != nil {
		t.Fatalf("non-empty residual content must not be deleted: %v", statErr)
	}
}

// 缺陷 1：宿主 git 写门禁（同仓活跃沙箱会话）拒绝 worktree remove 时，Cleanup 必须
// 返回错误而非只 WARN 后返回 nil；锁释放后重试成功，worktree 与分支消失。
func TestWorktreeManager_CleanupReturnsErrorWhenBlockedByActiveSession(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dataRoot := t.TempDir()
	oldHostRoot := hostGitDataRoot()
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })

	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()
	wtPath, err := wm.Create(ctx, project, "task-blocked")
	if err != nil {
		t.Fatal(err)
	}

	locks := sandbox.NewRepoSessionLockSet(dataRoot)
	lock, err := locks.Acquire(ctx, repo, "active-task", time.Second)
	if err != nil {
		t.Fatalf("acquire active repo session lock: %v", err)
	}
	defer lock.Release()

	err = wm.Cleanup(ctx, project, "task-blocked", wtPath)
	if err == nil {
		t.Fatal("Cleanup returned nil while active sandbox session blocks host git write")
	}
	if sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("Cleanup err=%v code=%q want %s", err, sandbox.RepoSessionErrorCode(err), sandbox.RepoSessionCodeHostGitBlocked)
	}
	if _, statErr := os.Stat(wtPath); statErr != nil {
		t.Fatalf("worktree must remain while blocked: %v", statErr)
	}
	if !branchExists(t, repo, "task/task-blocked") {
		t.Fatal("task branch must remain while blocked")
	}

	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := wm.Cleanup(ctx, project, "task-blocked", wtPath); err != nil {
		t.Fatalf("Cleanup after lock release: %v", err)
	}
	if _, statErr := os.Stat(wtPath); !os.IsNotExist(statErr) {
		t.Fatalf("worktree still present after lock release retry: %v", statErr)
	}
	if branchExists(t, repo, "task/task-blocked") {
		t.Fatal("task branch still present after lock release retry")
	}
}

func TestWorktreeManager_ConcurrentCreatesSerialize(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	const n = 5
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := wm.Create(ctx, project, "task-c-"+strconv.Itoa(i)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent create failed: %v", err)
	}
	for i := 0; i < n; i++ {
		if !branchExists(t, repo, "task/task-c-"+strconv.Itoa(i)) {
			t.Fatalf("branch task/task-c-%d missing after concurrent creates", i)
		}
	}
}

func TestWorktreeManager_CreateOnMasterRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	// 业务仓常见：默认分支是 master，没有 main。
	repo := initRepo(t, dir, "master")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(dir, "wt"))
	project := &model.Project{ID: "cb", RepoPath: repo}
	ctx := context.Background()

	wtPath, err := wm.Create(ctx, project, "task-biz")
	if err != nil {
		t.Fatalf("Create on master-only repo failed: %v", err)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree missing: %v", err)
	}
	got, err := resolveBaseRef(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got != "master" {
		t.Fatalf("resolved base=%q, want master", got)
	}
}

func TestResolveBaseRef_OriginHEAD(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	// 本地检出 develop，但 origin/HEAD 指向 master —— 应以远端默认为准。
	repo := initRepo(t, dir, "master")
	mustGit(t, repo, "checkout", "-b", "develop")
	mustGit(t, repo, "remote", "add", "origin", repo)
	mustGit(t, repo, "update-ref", "refs/remotes/origin/master", "master")
	mustGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")

	ctx := context.Background()
	got, err := resolveBaseRef(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got != "master" {
		t.Fatalf("got %q, want master (from origin/HEAD)", got)
	}
}

func TestResolveBaseRef_NoUsableRef(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "empty")
	if err := os.MkdirAll(repo, 0755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-b", "orphan-tmp")
	ctx := context.Background()

	if _, err := resolveBaseRef(ctx, repo); err == nil {
		t.Fatal("empty repo should fail to resolve base")
	}
}

func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "-C", repo, "rev-parse", "--verify", branch)
	return cmd.Run() == nil
}
