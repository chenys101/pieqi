package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TestCheckSandboxGitHygienePreWorktree 新建 worktree 之前对项目仓库预检：
// repo 本地 filter.*/hooksPath 在 host git worktree add 之前即被拒绝；已有 worktree 时交给进入前检查。
func TestCheckSandboxGitHygienePreWorktree(t *testing.T) {
	requireGit(t)
	isolateCoreHygieneEnv(t)
	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "config", "--local", "core.hooksPath", filepath.Join(t.TempDir(), "evil-hooks"))

	plain := &model.Task{ID: "plain", ProjectPath: repo}
	if err := checkSandboxGitHygienePreWorktree(context.Background(), plain); err != nil {
		t.Fatalf("non-sandbox pre-worktree hygiene must be no-op: %v", err)
	}
	sb := &model.Task{ID: "sb", ProjectPath: repo, WorktreePath: "", SandboxMode: model.SandboxModeSandbox}
	err := checkSandboxGitHygienePreWorktree(context.Background(), sb)
	var he *sandbox.GitHygieneError
	if !errors.As(err, &he) || he.ReasonCode() != sandbox.GitHygieneCodeHooksPath {
		t.Fatalf("pre-worktree hygiene err=%v, want *GitHygieneError hooks_path", err)
	}
	// WorktreePath 已存在 → 预检跳过（由 run/runACP 进入前检查覆盖该 worktree）。
	existing := t.TempDir()
	sbExisting := &model.Task{ID: "sb2", ProjectPath: repo, WorktreePath: existing, SandboxMode: model.SandboxModeSandbox}
	if err := checkSandboxGitHygienePreWorktree(context.Background(), sbExisting); err != nil {
		t.Fatalf("existing worktree should skip pre-worktree check: %v", err)
	}
}

// TestSandboxRunACP_HygieneRejectedBeforeAgentOpen 沙箱 ACP 任务进入前调用点：脏 repo 在
// agent Open 之前 fail-closed（结构化 git hygiene 错误），不启动 agent。
func TestSandboxRunACP_HygieneRejectedBeforeAgentOpen(t *testing.T) {
	requireGit(t)
	isolateCoreHygieneEnv(t)
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "config", "--local", "core.hooksPath", filepath.Join(t.TempDir(), "evil-hooks"))

	p := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:    os.Args[0],
		HelperArgs:   testHelperProcessArgs(),
		HostEnv:      append([]string(nil), os.Environ()...),
		CallTimeout:  15 * time.Second,
		TokenFactory: noRestrictedTokenForTest,
		PlanFor: func(tk *model.Task) (sandbox.LeasePlan, error) {
			return coreFSPlan(tk.ID, tk.EffectiveAttempt(), tk.WorktreePath), nil
		},
	})
	t.Cleanup(p.Close)
	tr.SetSandboxFSProvider(p)

	task, err := store.Create(&model.Task{
		ID: "t-sb-hygiene-acp", ProjectID: "p-hygiene", ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: "qoder", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.runACP(context.Background(), task, "", "", nil)
	if fake.openCount() != 0 {
		t.Fatalf("agent Open called %d time(s) despite git hygiene rejection", fake.openCount())
	}
	got, ok := store.Get(task.ID)
	if !ok || got == nil || got.Status != model.TaskFailed {
		t.Fatalf("task status=%v, want failed", got)
	}
	if !strings.Contains(got.Error, "sandbox git hygiene") || !strings.Contains(got.Error, sandbox.GitHygieneCodeHooksPath) {
		t.Fatalf("Error=%q, want structured git hygiene hooks_path rejection", got.Error)
	}
}

// TestSandboxRunACP_PreWorktreeHygieneRejectsBeforeWorktreeCreate 新建 worktree 场景：
// 恶意 repo 配置在 git worktree add 之前即被预检拒绝（不产生 .worktrees/<id>）。
func TestSandboxRunACP_PreWorktreeHygieneRejectsBeforeWorktreeCreate(t *testing.T) {
	requireGit(t)
	isolateCoreHygieneEnv(t)
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "config", "--local", "core.hooksPath", filepath.Join(t.TempDir(), "evil-hooks"))

	p := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:    os.Args[0],
		HelperArgs:   testHelperProcessArgs(),
		HostEnv:      append([]string(nil), os.Environ()...),
		CallTimeout:  15 * time.Second,
		TokenFactory: noRestrictedTokenForTest,
		PlanFor: func(tk *model.Task) (sandbox.LeasePlan, error) {
			return coreFSPlan(tk.ID, tk.EffectiveAttempt(), filepath.Join(repo, ".worktrees", tk.ID)), nil
		},
	})
	t.Cleanup(p.Close)
	tr.SetSandboxFSProvider(p)

	task, err := store.Create(&model.Task{
		ID: "t-sb-prewt", ProjectID: "p-prewt", ProjectPath: repo,
		Prompt: "p", Agent: "qoder", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.runACP(context.Background(), task, "", "", nil)
	if fake.openCount() != 0 {
		t.Fatalf("agent Open called %d time(s) despite pre-worktree hygiene rejection", fake.openCount())
	}
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskFailed || !strings.Contains(got.Error, sandbox.GitHygieneCodeHooksPath) {
		t.Fatalf("task=%+v, want failed with git_hygiene_hooks_path", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".worktrees", task.ID)); !os.IsNotExist(err) {
		t.Fatalf("worktree must not be created before hygiene rejects: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(repo, ".worktrees"))
	if len(entries) != 0 {
		t.Fatalf("unexpected .worktrees entries after rejected start: %v", entries)
	}
}
