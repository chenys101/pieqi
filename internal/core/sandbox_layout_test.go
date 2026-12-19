package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func makeWorktreePointer(t *testing.T, repo, id string) string {
	t.Helper()
	gitDir := filepath.Join(repo, ".git", "worktrees", id)
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(repo, "wt-"+id)
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return wt
}

func TestSandboxTaskLayout_ProjectRootAndWorktree(t *testing.T) {
	repo := t.TempDir()
	wt := makeWorktreePointer(t, repo, "t1")

	// 单任务默认项目根布局。
	plain := &model.Task{ID: "single-default", ProjectPath: repo, WorktreePath: repo, SandboxMode: model.SandboxModeSandbox}
	layout, err := sandboxTaskLayout(plain, false)
	if err != nil || layout != sandbox.LayoutProjectRoot {
		t.Fatalf("plain layout=%q err=%v want project_root", layout, err)
	}
	// 单任务 worktree=true 强制 worktree 且需有效 gitdir 指针。
	wtTask := &model.Task{ID: "single-wt", ProjectPath: repo, WorktreePath: wt, Worktree: true, SandboxMode: model.SandboxModeSandbox}
	layout, err = sandboxTaskLayout(wtTask, false)
	if err != nil || layout != sandbox.LayoutWorktree {
		t.Fatalf("wt task layout=%q err=%v want worktree", layout, err)
	}
	badWT := &model.Task{ID: "single-wt-bad", ProjectPath: repo, WorktreePath: filepath.Join(repo, "missing"), Worktree: true, SandboxMode: model.SandboxModeSandbox}
	if _, err := sandboxTaskLayout(badWT, false); sandbox.LayoutErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
		t.Fatalf("bad worktree err=%v want sandbox_worktree_required", err)
	}
}

func TestSandboxTaskLayout_RequirementWorktreeRequiredAndMetaAllowed(t *testing.T) {
	repo := t.TempDir()
	wt := makeWorktreePointer(t, repo, "req1")
	// 需求交付任务无 worktree（WorktreePath==ProjectPath）→ 拒。
	reqNoWT := &model.Task{ID: "req-no-wt", RequirementID: "r1", ProjectPath: repo, WorktreePath: repo, SandboxMode: model.SandboxModeSandbox}
	if _, err := sandboxTaskLayout(reqNoWT, true); sandbox.LayoutErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
		t.Fatalf("req no-wt err=%v want sandbox_worktree_required", err)
	}
	// 预检阶段空 WorktreePath 允许通过（等待 ensureTaskWorktree 创建）。
	reqPre := &model.Task{ID: "req-pre", RequirementID: "r1", ProjectPath: repo, SandboxMode: model.SandboxModeSandbox}
	if layout, err := sandboxTaskLayout(reqPre, true); err != nil || layout != sandbox.LayoutWorktree {
		t.Fatalf("req pre layout=%q err=%v", layout, err)
	}
	if _, err := sandboxTaskLayout(reqPre, false); sandbox.LayoutErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
		t.Fatalf("req pre materialize err=%v want sandbox_worktree_required", err)
	}
	// 有效 worktree 通过。
	reqWT := &model.Task{ID: "req-wt", RequirementID: "r1", ProjectPath: repo, WorktreePath: wt, SandboxMode: model.SandboxModeSandbox}
	if layout, err := sandboxTaskLayout(reqWT, false); err != nil || layout != sandbox.LayoutWorktree {
		t.Fatalf("req wt layout=%q err=%v", layout, err)
	}
	// 元任务不误拦（[plan] 允许项目根布局）。
	meta := &model.Task{ID: "req-plan", RequirementID: "r1", Title: planSessionTitlePrefix + " demo", ProjectPath: repo, WorktreePath: repo, SandboxMode: model.SandboxModeSandbox}
	if layout, err := sandboxTaskLayout(meta, false); err != nil || layout != sandbox.LayoutProjectRoot {
		t.Fatalf("meta layout=%q err=%v want project_root", layout, err)
	}
	// ensureTaskWorktree：use_worktrees=false 时需求交付沙箱任务必须拒绝。
	tr, _, _, _ := newTestTaskRunner(t)
	tr.SetUseWorktrees(false)
	if _, err := tr.ensureTaskWorktree(context.Background(), reqPre, &model.Project{ID: "p", RepoPath: repo}); sandbox.LayoutErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
		t.Fatalf("ensureTaskWorktree use_worktrees=false err=%v want sandbox_worktree_required", err)
	}
}

func TestEnsureTaskWorktree_ExistingDirValidatesPointerAndRejectsMalformed(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	task := &model.Task{ID: "t-existing-wt", ProjectPath: repo, WorktreePath: wt, Worktree: true, SandboxMode: model.SandboxModeSandbox}
	tr, _, _, _ := newTestTaskRunner(t)
	if _, err := tr.ensureTaskWorktree(context.Background(), task, &model.Project{ID: "p", RepoPath: repo}); sandbox.LayoutErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
		t.Fatalf("existing wt dir without .git pointer err=%v code=%q want %s", err, sandbox.LayoutErrorCode(err), sandbox.LayoutCodeWorktreeRequired)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("not-a-pointer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.ensureTaskWorktree(context.Background(), task, &model.Project{ID: "p", RepoPath: repo}); sandbox.LayoutErrorCode(err) != sandbox.LayoutCodeWorktreeRequired {
		t.Fatalf("malformed wt .git pointer err=%v code=%q want %s", err, sandbox.LayoutErrorCode(err), sandbox.LayoutCodeWorktreeRequired)
	}
	gitDir := filepath.Join(repo, ".git", "worktrees", "t-existing-wt")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := tr.ensureTaskWorktree(context.Background(), task, &model.Project{ID: "p", RepoPath: repo})
	if err != nil {
		t.Fatalf("valid existing worktree err=%v", err)
	}
	if got == nil || !sameTestPath(got.WorktreePath, wt) {
		t.Fatalf("valid existing worktree got=%+v want path %q", got, wt)
	}
}

func TestSandboxLayoutSnapshot(t *testing.T) {
	repo := t.TempDir()
	wt := makeWorktreePointer(t, repo, "snap")

	cases := []struct {
		name string
		task *model.Task
		want string
	}{
		{"non-sandbox leaves empty", &model.Task{ID: "off", ProjectPath: repo, WorktreePath: repo}, ""},
		{"sandbox project root", &model.Task{ID: "root", ProjectPath: repo, WorktreePath: repo, SandboxMode: model.SandboxModeSandbox}, "project_root"},
		{"sandbox worktree flag", &model.Task{ID: "wt-flag", ProjectPath: repo, Worktree: true, SandboxMode: model.SandboxModeSandbox}, "worktree"},
		{"sandbox existing worktree", &model.Task{ID: "wt-existing", ProjectPath: repo, WorktreePath: wt, SandboxMode: model.SandboxModeSandbox}, "worktree"},
		{"requirement forces worktree", &model.Task{ID: "req", RequirementID: "r1", ProjectPath: repo, SandboxMode: model.SandboxModeSandbox}, "worktree"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SandboxLayoutSnapshot(tc.task); got != tc.want {
				t.Fatalf("SandboxLayoutSnapshot=%q want %q", got, tc.want)
			}
		})
	}
}
