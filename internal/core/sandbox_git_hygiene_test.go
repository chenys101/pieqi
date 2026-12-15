package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func isolateCoreHygieneEnv(t *testing.T) (globalPath, systemPath string) {
	t.Helper()
	dir := t.TempDir()
	globalPath = filepath.Join(dir, "global.gitconfig")
	systemPath = filepath.Join(dir, "system.gitconfig")
	if err := os.WriteFile(globalPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(systemPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalPath)
	t.Setenv("GIT_CONFIG_SYSTEM", systemPath)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	return globalPath, systemPath
}

func TestCheckSandboxGitHygiene_NonSandboxNoop(t *testing.T) {
	task := &model.Task{ID: "plain", WorktreePath: filepath.Join(t.TempDir(), "does-not-exist")}
	if err := checkSandboxGitHygiene(context.Background(), task); err != nil {
		t.Fatalf("non-sandbox task must not run hygiene check: %v", err)
	}
}

func TestCheckSandboxGitHygiene_RejectsUnsafeAndAllowsClean(t *testing.T) {
	requireGit(t)
	isolateCoreHygieneEnv(t)
	repo := initRepo(t, t.TempDir(), "main")
	task := &model.Task{
		ID: "sb-hygiene", ProjectPath: repo, WorktreePath: repo,
		SandboxMode: model.SandboxModeSandbox,
	}
	if err := checkSandboxGitHygiene(context.Background(), task); err != nil {
		t.Fatalf("clean sandbox repo rejected: %v", err)
	}

	// 恶意 local hooksPath 必须拒绝并给结构化原因/修复提示。
	fixtureGit(t, repo, "config", "--local", "core.hooksPath", filepath.Join(t.TempDir(), "evil-hooks"))
	err := checkSandboxGitHygiene(context.Background(), task)
	var he *sandbox.GitHygieneError
	if !errors.As(err, &he) {
		t.Fatalf("malicious hooksPath err=%v, want *sandbox.GitHygieneError", err)
	}
	if he.ReasonCode() != sandbox.GitHygieneCodeHooksPath {
		t.Fatalf("reason code=%q, want %q", he.ReasonCode(), sandbox.GitHygieneCodeHooksPath)
	}
	if len(he.Issues) == 0 || he.Issues[0].FixHint == "" {
		t.Fatalf("hygiene error missing fix hint: %+v", he.Issues)
	}
	if !strings.Contains(he.Error(), "git hygiene rejected") {
		t.Fatalf("error message not structured: %s", he.Error())
	}

	// 恶意 .gitattributes filter 引用也必须拒绝。
	repo2 := initRepo(t, t.TempDir(), "main")
	if err := os.WriteFile(filepath.Join(repo2, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	task2 := &model.Task{
		ID: "sb-hygiene-2", ProjectPath: repo2, WorktreePath: repo2,
		SandboxMode: model.SandboxModeSandbox,
	}
	var he2 *sandbox.GitHygieneError
	if err := checkSandboxGitHygiene(context.Background(), task2); !errors.As(err, &he2) {
		t.Fatalf("malicious .gitattributes err=%v, want *sandbox.GitHygieneError", err)
	}
	if he2.ReasonCode() != sandbox.GitHygieneCodeAttrFilter {
		t.Fatalf("reason code=%q, want %q", he2.ReasonCode(), sandbox.GitHygieneCodeAttrFilter)
	}
}

func TestHostGitIsolatedCheckoutConfig(t *testing.T) {
	requireGit(t)
	root := setTestHostGitRoot(t)
	repo := initRepo(t, t.TempDir(), "main")
	cmd, cleanup, err := hostGitCommand(context.Background(), repo, "checkout", "-b", "iso-checkout")
	if err != nil {
		t.Fatalf("hostGitCommand checkout: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"core.fsmonitor=false", "core.hooksPath=" + filepath.Join(root, "git-hooks-empty"),
		"maintenance.auto=false", "gc.auto=0", "user.name=pieqi", "user.email=pieqi@localhost",
		"checkout", "-b", "iso-checkout",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("checkout args missing %q: %s", want, args)
		}
	}
	env := strings.Join(cmd.Env, "\n")
	if !strings.Contains(env, "GIT_CONFIG_GLOBAL=") || !strings.Contains(env, "GIT_CONFIG_SYSTEM=") ||
		!strings.Contains(env, "GIT_CONFIG_NOSYSTEM=1") {
		t.Fatalf("checkout env missing isolated config vars: %s", env)
	}
	cleanup()
	if out, err := runGit(context.Background(), repo, "checkout", "-b", "iso-checkout-2"); err != nil {
		t.Fatalf("isolated checkout via runGit: %v\n%s", err, out)
	}
	if _, err := runGit(context.Background(), repo, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		t.Fatalf("rev-parse after checkout: %v", err)
	}
}
