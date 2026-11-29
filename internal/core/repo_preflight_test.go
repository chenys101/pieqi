package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitInitRepo 在临时目录里建一个真仓库（带一次提交）。没有 git 就跳过。
func gitInitRepo(t *testing.T, withCommit bool) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "t")
	run("config", "commit.gpgsign", "false")
	if withCommit {
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", "README.md")
		run("commit", "-m", "init")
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
func TestRepoPreflight_CleanRepoReady(t *testing.T) {
	dir := gitInitRepo(t, true)
	pf := RunRepoPreflight(dir)
	if !pf.Ready {
		t.Fatalf("干净仓库应就绪：%+v", pf.Checks)
	}
	if len(pf.Problems()) != 0 {
		t.Fatalf("不该有问题项：%v", pf.Problems())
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
	if !strings.Contains(probs, "基线可能没提交") {
		t.Fatalf("应提示未跟踪文件：%s", probs)
	}
	if strings.Contains(probs, "[阻塞]") {
		t.Fatalf("未跟踪不该标阻塞：%s", probs)
	}
}
