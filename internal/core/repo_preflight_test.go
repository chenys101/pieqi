package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// gitRun 在仓库 dir 里跑一条 git 命令，失败即 Fatal。
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// gitInitRepo 在临时目录里建一个真仓库（带一次提交）。没有 git 就跳过。
func gitInitRepo(t *testing.T, withCommit bool) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	gitRun(t, dir, "init")
	gitRun(t, dir, "config", "user.email", "t@example.com")
	gitRun(t, dir, "config", "user.name", "t")
	gitRun(t, dir, "config", "commit.gpgsign", "false")
	if withCommit {
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "add", "README.md")
		gitRun(t, dir, "commit", "-m", "init")
	}
	return dir
}

// TestRepoPreflight_EmptyRepoIsBlocker 空仓库（没有提交）判 blocker。
//
// 这正是 sta 那轮的前置状态：仓库能 git init、能 git status，
// 但没有基线提交，分支/worktree 无从拉起。
func TestRepoPreflight_EmptyRepoIsBlocker(t *testing.T) {
	dir := gitInitRepo(t, false)
	pf := RunRepoPreflight(dir)
	if pf == nil {
		t.Fatal("nil preflight")
	}
	if pf.Ready {
		t.Fatalf("空仓库不该判就绪：%+v", pf.Checks)
	}
	probs := strings.Join(pf.Problems(), "；")
	if !strings.Contains(probs, "仓库还没有任何提交") {
		t.Fatalf("应指出缺提交：%s", probs)
	}
}

// TestRepoPreflight_CleanRepoReady 干净仓库直接过。
//
// 「干净」须忽略 `.worktrees/`（规划/任务 worktree 落点）。不配会有一条 warn——
// 所以这里显式写上 .gitignore，而不是放宽断言。不再要求忽略 `.pieqi/`。
func TestRepoPreflight_CleanRepoReady(t *testing.T) {
	dir := gitInitRepo(t, true)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".worktrees/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 必须提交：否则 .gitignore 自己就是「未跟踪文件」，Problems() 不为空。
	gitRun(t, dir, "add", ".gitignore")
	gitRun(t, dir, "commit", "-m", "ignore worktrees")
	pf := RunRepoPreflight(dir)
	if !pf.Ready {
		t.Fatalf("干净仓库应就绪：%+v", pf.Checks)
	}
	if len(pf.Problems()) != 0 {
		t.Fatalf("不该有问题项：%v", pf.Problems())
	}
}

// TestRepoPreflight_NoPieqiIgnoredCheck 产品不再约定写 `.pieqi/`，体检不再查它。
func TestRepoPreflight_NoPieqiIgnoredCheck(t *testing.T) {
	dir := gitInitRepo(t, true)
	pf := RunRepoPreflight(dir)
	for _, c := range pf.Checks {
		if c.Key == "pieqi_ignored" {
			t.Fatalf("不应再有 pieqi_ignored 检查项：%+v", c)
		}
	}
	if probs := strings.Join(pf.Problems(), "；"); strings.Contains(probs, ".pieqi/") {
		t.Fatalf("问题列表不该再提 .pieqi/：%s", probs)
	}
}

// TestRepoPreflight_WorktreesIgnoredNoWarn 配了 .gitignore 就不再报 worktrees。
func TestRepoPreflight_WorktreesIgnoredNoWarn(t *testing.T) {
	dir := gitInitRepo(t, true)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".worktrees/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pf := RunRepoPreflight(dir)
	for _, c := range pf.Checks {
		if c.Key == "worktrees_ignored" && !c.OK {
			t.Fatalf("已忽略不该报：%+v", c)
		}
	}
	if probs := strings.Join(pf.Problems(), "；"); strings.Contains(probs, ".worktrees/") {
		t.Fatalf("已忽略时问题列表不该提 .worktrees/：%s", probs)
	}
}

// TestRepoPreflight_WorktreesNotIgnoredIsWarn 仓内旧 .worktrees/ 残留且没被忽略要单独报一条。
//
// 新默认落点已改到仓库外同级 <repo>.worktrees；仓内目录只在旧数据残留时出现。
func TestRepoPreflight_WorktreesNotIgnoredIsWarn(t *testing.T) {
	dir := gitInitRepo(t, true)
	if err := os.MkdirAll(filepath.Join(dir, ".worktrees", "widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	pf := RunRepoPreflight(dir)
	var got *model.RepoCheck
	for i := range pf.Checks {
		if pf.Checks[i].Key == "worktrees_ignored" {
			got = &pf.Checks[i]
		}
	}
	if got == nil {
		t.Fatalf("缺 worktrees_ignored 检查项：%+v", pf.Checks)
	}
	if got.OK || got.Level != "warn" {
		t.Fatalf("未忽略时应为 warn+OK=false：%+v", got)
	}
	if !strings.Contains(got.Detail, ".worktrees/") || !strings.Contains(got.Detail, "git/info/exclude") {
		t.Fatalf("detail 要说清对象与改法：%s", got.Detail)
	}
	if !pf.Ready {
		t.Fatalf("warn 不该判不就绪：%+v", pf.Checks)
	}
}

// TestRepoPreflight_OldWorktreesDirIgnoredStillWarn 旧 .worktrees 目录即使已忽略也应提示清理/迁移。
func TestRepoPreflight_OldWorktreesDirIgnoredStillWarn(t *testing.T) {
	dir := gitInitRepo(t, true)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".worktrees/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".worktrees", "widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	pf := RunRepoPreflight(dir)
	var got *model.RepoCheck
	for i := range pf.Checks {
		if pf.Checks[i].Key == "worktrees_ignored" {
			got = &pf.Checks[i]
		}
	}
	if got == nil || got.OK || got.Level != "warn" {
		t.Fatalf("旧目录存在时应提示迁移：%+v", got)
	}
	if !strings.Contains(got.Detail, "仓库外") || !strings.Contains(got.Detail, "清理") {
		t.Fatalf("detail 要说明新落点与清理建议：%s", got.Detail)
	}
	if probs := strings.Join(pf.Problems(), "；"); !strings.Contains(probs, ".worktrees/") {
		t.Fatalf("问题列表应包含旧目录提示：%s", probs)
	}
}

// TestRepoPreflight_RuntimeDirsNotCountedAsUntracked 未忽略时运行时目录也不能混进「未跟踪文件」。
//
// 混进去的后果是具体的：人会照着「3 个未跟踪文件」去 git add，
// 把 pieqi 的运行时产物（preview / worktree 整棵树）提交进仓库。
func TestRepoPreflight_RuntimeDirsNotCountedAsUntracked(t *testing.T) {
	dir := gitInitRepo(t, true)
	previewDir := filepath.Join(dir, ".pieqi", "preview")
	if err := os.MkdirAll(previewDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(previewDir, "index.html"), []byte("<h1>x</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(dir, ".worktrees", "widget")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "README.md"), []byte("# wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pf := RunRepoPreflight(dir)
	var untracked *model.RepoCheck
	for i := range pf.Checks {
		if pf.Checks[i].Key == "untracked" {
			untracked = &pf.Checks[i]
		}
	}
	if untracked == nil {
		t.Fatalf("缺 untracked 检查项：%+v", pf.Checks)
	}
	if !strings.Contains(untracked.Detail, "1 个未跟踪文件") {
		t.Fatalf("只该数 main.go，实际：%s", untracked.Detail)
	}
	if strings.Contains(untracked.Detail, ".pieqi") || strings.Contains(untracked.Detail, ".worktrees") {
		t.Fatalf("未跟踪明细里不该出现运行时目录：%s", untracked.Detail)
	}
}

// TestWithoutPieqiDir 路径归一：尾斜杠目录形态与反斜杠都要认，两个目录都算运行时。
func TestWithoutPieqiDir(t *testing.T) {
	got := withoutPieqiDir([]string{
		".pieqi/", ".pieqi", ".pieqi/x.md", `.pieqi\x.md`, "./.pieqi/y.md",
		".worktrees/", ".worktrees/widget/x.md", `.worktrees\widget\y.md`,
		"cmd/main.go", "sub/.pieqi/z.md", "docs/changes/widget/intent.md",
	})
	want := []string{"cmd/main.go", "sub/.pieqi/z.md", "docs/changes/widget/intent.md"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
}

// TestStatusLines porcelain 前缀要剥掉，重命名取新路径。
func TestStatusLines(t *testing.T) {
	got := statusLines([]string{"?? .pieqi/x.md", " M cmd/a.go", "R  old.go -> new.go", `?? "有 空格.md"`})
	want := []string{".pieqi/x.md", "cmd/a.go", "new.go", "有 空格.md"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v want %v", got, want)
	}
}

// TestRepoPreflight_UntrackedIsWarnNotBlocker 未跟踪文件只警示、不拦。
//
// sta 那轮的代码全 untracked，但「带病推进」和「必然卡住」是两回事：
// 前者要人知道（合并会被挡），后者（无提交）才该拦住。
func TestRepoPreflight_UntrackedIsWarnNotBlocker(t *testing.T) {
	dir := gitInitRepo(t, true)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pf := RunRepoPreflight(dir)
	if !pf.Ready {
		t.Fatalf("未跟踪只是 warn，不该判不就绪：%+v", pf.Checks)
	}
	probs := strings.Join(pf.Problems(), "；")
	if !strings.Contains(probs, "未跟踪文件") {
		t.Fatalf("应提示未跟踪文件：%s", probs)
	}
	if strings.Contains(probs, "[阻塞]") {
		t.Fatalf("未跟踪不该标阻塞：%s", probs)
	}
}
