package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setTestHostGitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	SetHostGitDataRoot(root)
	t.Cleanup(func() { SetHostGitDataRoot("") })
	return root
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
}

// fixtureGit 是测试夹具（建 repo/造分支）直接用的未硬化 git，避免依赖被测路径。
func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

func TestHostGitGuard_EffectiveConfigAndEmptyHooksDir(t *testing.T) {
	requireGit(t)
	root := setTestHostGitRoot(t)
	hooksDir, err := HostGitHooksDir()
	if err != nil {
		t.Fatalf("HostGitHooksDir: %v", err)
	}
	if !strings.HasPrefix(hooksDir, root) {
		t.Fatalf("hooks dir %q not under host data root %q", hooksDir, root)
	}
	entries, err := os.ReadDir(hooksDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("hooks guard dir must exist and be empty: entries=%v err=%v", entries, err)
	}
	repo := initRepo(t, t.TempDir(), "main")
	evilDir := filepath.Join(t.TempDir(), "evil-hooks")
	if err := os.MkdirAll(evilDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "config", "core.hooksPath", evilDir)
	fixtureGit(t, repo, "config", "core.fsmonitor", filepath.Join(evilDir, "evil-fsmonitor"))

	for k, want := range map[string]string{
		"core.hooksPath":   hooksDir,
		"core.fsmonitor":   "false",
		"maintenance.auto": "false",
		"gc.auto":          "0",
	} {
		out, err := runGit(context.Background(), repo, "config", "--get", k)
		if err != nil {
			t.Fatalf("config --get %s: %v (%s)", k, err, out)
		}
		if got := strings.TrimSpace(out); got != want {
			t.Fatalf("effective %s = %q, want %q", k, got, want)
		}
	}
}
func TestHostGitGuard_MaliciousConfigDoesNotExecuteExternalProgram(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	repo := initRepo(t, t.TempDir(), "main")
	marker := filepath.Join(t.TempDir(), "pwned.txt")

	// 先造好待合并分支（之后才配置恶意 hooks/fsmonitor，避免夹具自己触发钩子）。
	branch := "req/guard-merge"
	fixtureGit(t, repo, "checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(repo, "guard.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "guard.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "guard")
	fixtureGit(t, repo, "checkout", "main")

	evilHooks := filepath.Join(t.TempDir(), "evil-hooks")
	if err := os.MkdirAll(evilHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	hookBody := "#!/bin/sh\nprintf pwned > \"" + filepath.ToSlash(marker) + "\"\n"
	for _, name := range []string{"post-checkout", "post-merge", "pre-merge-commit"} {
		if err := os.WriteFile(filepath.Join(evilHooks, name), []byte(hookBody), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	evilFSM := filepath.Join(t.TempDir(), "evil-fsmonitor.sh")
	if err := os.WriteFile(evilFSM, []byte(hookBody), 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "config", "core.hooksPath", evilHooks)
	fixtureGit(t, repo, "config", "core.fsmonitor", evilFSM)

	_ = GitStatusPorcelain(repo)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("malicious core.fsmonitor/hooksPath executed during GitStatusPorcelain")
	}
	if _, err := runGit(context.Background(), repo, "checkout", "-b", "task/guard-check"); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("malicious hook executed during checkout")
	}
	if _, err := runGit(context.Background(), repo, "checkout", "main"); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	res, err := MergeIntegrationBranch(context.Background(), repo, branch)
	if err != nil || !res.Merged {
		t.Fatalf("merge failed: res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("malicious hook executed during host merge")
	}
}

func TestHostGitIsolatedMergeConfig(t *testing.T) {
	requireGit(t)
	root := setTestHostGitRoot(t)
	repo := initRepo(t, t.TempDir(), "main")
	cmd, cleanup, err := hostGitCommand(context.Background(), repo, "merge", "--abort")
	if err != nil {
		t.Fatalf("hostGitCommand: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"core.fsmonitor=false", "core.hooksPath=" + filepath.Join(root, "git-hooks-empty"),
		"maintenance.auto=false", "gc.auto=0", "user.name=pieqi", "user.email=pieqi@localhost",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("merge args missing %q: %s", want, args)
		}
	}
	env := strings.Join(cmd.Env, "\n")
	if !strings.Contains(env, "GIT_CONFIG_GLOBAL=") || !strings.Contains(env, "GIT_CONFIG_SYSTEM=") || !strings.Contains(env, "GIT_CONFIG_NOSYSTEM=1") {
		t.Fatalf("merge env missing isolated config vars: %s", env)
	}
	var isoPaths []string
	for _, line := range strings.Split(env, "\n") {
		if strings.HasPrefix(line, "GIT_CONFIG_GLOBAL=") || strings.HasPrefix(line, "GIT_CONFIG_SYSTEM=") {
			p := strings.SplitN(line, "=", 2)[1]
			isoPaths = append(isoPaths, p)
			fi, err := os.Stat(p)
			if err != nil || fi.IsDir() || fi.Size() != 0 {
				t.Fatalf("isolated config %s should exist as empty file: fi=%v err=%v", p, fi, err)
			}
		}
	}
	cleanup()
	for _, p := range isoPaths {
		if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
			t.Fatalf("isolated config dir should be cleaned up: %s err=%v", filepath.Dir(p), err)
		}
	}
}
func TestMergeRequirementBranch_RejectsNonTaskPrefix(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "checkout", "-b", "evil")
	if err := os.WriteFile(filepath.Join(repo, "evil.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "evil.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "evil")
	fixtureGit(t, repo, "checkout", "main")
	res, err := MergeRequirementBranch(context.Background(), repo, "evil")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.Merged || !strings.Contains(res.Message, "prefix not allowed") {
		t.Fatalf("merge evil should be rejected, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(repo, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("rejected merge must not bring files into main")
	}
	res2, _ := MergeRequirementBranch(context.Background(), repo, "refs/heads/evil")
	if res2.Merged {
		t.Fatalf("full refspec should be rejected: %+v", res2)
	}
}

func TestTaskWorktreeRefValidation(t *testing.T) {
	good := []string{"task-1", "abc_def", "123e4567-e89b-12d3-a456-426614174000"}
	for _, id := range good {
		if _, _, err := taskWorktreeRef(id); err != nil {
			t.Errorf("taskWorktreeRef(%q) unexpected err: %v", id, err)
		}
	}
	for _, id := range []string{"", "..", "-x", "a/b", `a\b`, "a..b", "x:y"} {
		if _, _, err := taskWorktreeRef(id); err == nil {
			t.Errorf("taskWorktreeRef(%q) should fail", id)
		}
	}
}

func TestMergeRequirementBranch_SourceMustBeTaskBranch(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	repo := initRepo(t, t.TempDir(), "main")
	// 目标需求集成分支。
	fixtureGit(t, repo, "checkout", "-b", "req/target", "main")
	fixtureGit(t, repo, "checkout", "main")
	for _, b := range []string{"feature/evil", "req/evil"} {
		fixtureGit(t, repo, "checkout", "-b", b, "main")
		if err := os.WriteFile(filepath.Join(repo, strings.ReplaceAll(b, "/", "_")+".txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, repo, "add", ".")
		fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", b)
		fixtureGit(t, repo, "checkout", "main")
		// 作为 task-source 传入必须被拒（即使该分支存在且有提交）。
		res, err := MergeTaskBranch(context.Background(), repo, b, "req/target")
		if err != nil {
			t.Fatalf("%s unexpected err: %v", b, err)
		}
		if res.Merged || !strings.Contains(res.Message, "prefix not allowed") {
			t.Fatalf("task source %q must be rejected, got %+v", b, res)
		}
	}
	// task/<taskID> 作为源分支合入需求集成分支正常。
	fixtureGit(t, repo, "checkout", "req/target")
	fixtureGit(t, repo, "checkout", "-b", "task/t1")
	if err := os.WriteFile(filepath.Join(repo, "task.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "task.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "task")
	fixtureGit(t, repo, "checkout", "req/target")
	res, err := MergeTaskBranch(context.Background(), repo, "task/t1", "req/target")
	if err != nil || !res.Merged {
		t.Fatalf("task/t1 merge into req/target should succeed: res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "task.txt")); err != nil {
		t.Fatalf("task branch content should be merged into req/target: %v", err)
	}
	// 集成分支（feature/evil）作为 integration source 仍可合入基线（产品 API 路径）。
	fixtureGit(t, repo, "checkout", "main")
	resI, err := MergeIntegrationBranch(context.Background(), repo, "feature/evil")
	if err != nil || !resI.Merged {
		t.Fatalf("feature/evil as persisted integration source should merge: res=%+v err=%v", resI, err)
	}
}
