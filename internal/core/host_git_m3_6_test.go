package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidateMergeBranchRef_M3_6Table 任务合入源仅允许 refs/heads/task/<taskID>；
// 拒绝危险 refspec/选项注入/任意 ref/.. /通配。
func TestValidateMergeBranchRef_M3_6Table(t *testing.T) {
	good := map[string]string{
		"task/t1": "refs/heads/task/t1",
		"task/123e4567-e89b-12d3-a456-426614174000": "refs/heads/task/123e4567-e89b-12d3-a456-426614174000",
		"task/task_1": "refs/heads/task/task_1",
	}
	for in, want := range good {
		got, err := validateMergeBranchRef(in)
		if err != nil || got != want {
			t.Fatalf("validateMergeBranchRef(%q)=%q,%v want %q,nil", in, got, err, want)
		}
	}
	bad := []string{
		"", " ", "main", "evil", "HEAD",
		"feature/x", "req/x", "refs/heads/task/t1", "refs/heads/evil",
		"task/", "task/t1/sub", "task/t1..x", "task/..", "task/.", "task/-x", "task/--upload-pack=x",
		"task/*", "task/t?", "task/t[0]", "task/t1~1", "task/t1^", "task/t1:refs/heads/x",
		"task/t1@{0}", "task/t1.lock", "task/ t1", "task\\t1",
		"-c", "--upload-pack=evil", ":task/t1", "task/t1 --no-ff", "task/t1\nmain",
	}
	for _, in := range bad {
		if got, err := validateMergeBranchRef(in); err == nil {
			t.Errorf("validateMergeBranchRef(%q)=%q, want error", in, got)
		}
	}
}

// TestValidateIntegrationBranchRef_M3_6Table 需求集成分支合入基线仅允许已持久化的 feature/ 或 req/ 短本地分支。
func TestValidateIntegrationBranchRef_M3_6Table(t *testing.T) {
	for in, want := range map[string]string{
		"feature/x": "refs/heads/feature/x",
		"req/x":     "refs/heads/req/x",
	} {
		got, err := validateIntegrationBranchRef(in)
		if err != nil || got != want {
			t.Fatalf("validateIntegrationBranchRef(%q)=%q,%v want %q,nil", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "main", "evil", "task/t1", "refs/heads/feature/x",
		"feature/", "feature/..", "feature/*", "feature/a~1", "req/a^", "req/a@{0}",
		"feature/a:refs/heads/x", "-c", "--no-ff", "feature/a b",
	} {
		if got, err := validateIntegrationBranchRef(in); err == nil {
			t.Errorf("validateIntegrationBranchRef(%q)=%q, want error", in, got)
		}
	}
}

// TestMergeTaskBranch_RejectsDangerousRefspecsNoMerge 实际仓库下危险 refspec 全部拒绝且不改写目标分支。
func TestMergeTaskBranch_RejectsDangerousRefspecsNoMerge(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	repo := initRepo(t, t.TempDir(), "main")
	// 相关分支都存在且有可合内容，确保拒绝来自校验而非“分支不存在”。
	fixtureGit(t, repo, "checkout", "-b", "evil")
	if err := os.WriteFile(filepath.Join(repo, "evil.txt"), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "evil.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "evil")
	fixtureGit(t, repo, "checkout", "-b", "req/target", "main")
	for _, ref := range []string{
		"evil", "refs/heads/evil", "main", "task/*", "task/t1..evil",
		"task/t1 --no-ff", "task/-x", "req/target",
	} {
		res, err := MergeTaskBranch(context.Background(), repo, ref, "req/target")
		if err != nil {
			t.Fatalf("MergeTaskBranch(%q) unexpected err: %v", ref, err)
		}
		if res == nil || res.Merged {
			t.Fatalf("MergeTaskBranch(%q) must be rejected, got %+v", ref, res)
		}
		if _, statErr := os.Stat(filepath.Join(repo, "evil.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("rejected refspec %q brought evil.txt into target: %v", ref, statErr)
		}
	}
}

// TestHostGitIsolation_GlobalConfigHooksAndFiltersIgnored 宿主 merge/checkout 使用隔离
// GIT_CONFIG_GLOBAL/SYSTEM + -c 硬化，不受恶意 global hooksPath/fsmonitor/filter 影响。
func TestHostGitIsolation_GlobalConfigHooksAndFiltersIgnored(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	iso := t.TempDir()
	emptyGlobal := filepath.Join(iso, "empty-global.gitconfig")
	emptySystem := filepath.Join(iso, "empty-system.gitconfig")
	if err := os.WriteFile(emptyGlobal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(emptySystem, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyGlobal)
	t.Setenv("GIT_CONFIG_SYSTEM", emptySystem)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "checkout", "-b", "task/t1")
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "raw.txt"), []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", ".gitattributes", "raw.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "task filter attrs")
	fixtureGit(t, repo, "checkout", "main")
	fixtureGit(t, repo, "checkout", "-b", "req/target")

	marker := filepath.Join(t.TempDir(), "pwned.txt")
	script := "#!/bin/sh\nprintf pwned > \"" + filepath.ToSlash(marker) + "\"\n"
	evilHooks := filepath.Join(t.TempDir(), "evil-hooks")
	if err := os.MkdirAll(evilHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"post-checkout", "post-merge", "pre-merge-commit"} {
		if err := os.WriteFile(filepath.Join(evilHooks, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	evilFSM := filepath.Join(t.TempDir(), "evil-fsmonitor.sh")
	if err := os.WriteFile(evilFSM, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	evilFilter := filepath.Join(t.TempDir(), "evil-filter.sh")
	if err := os.WriteFile(evilFilter, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	maliciousGlobal := filepath.Join(t.TempDir(), "malicious-global.gitconfig")
	globalBody := "[core]\n" +
		"\thooksPath = " + filepath.ToSlash(evilHooks) + "\n" +
		"\tfsmonitor = " + filepath.ToSlash(evilFSM) + "\n" +
		"[filter \"evil\"]\n" +
		"\tclean = sh \"" + filepath.ToSlash(evilFilter) + "\"\n" +
		"\tsmudge = sh \"" + filepath.ToSlash(evilFilter) + "\"\n" +
		"\tprocess = sh \"" + filepath.ToSlash(evilFilter) + "\"\n" +
		"\trequired = true\n"
	if err := os.WriteFile(maliciousGlobal, []byte(globalBody), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", maliciousGlobal)

	// checkout 走宿主隔离配置：不触发恶意 global hooks/filter。
	if out, err := runGit(context.Background(), repo, "checkout", "-b", "iso-checkout"); err != nil {
		t.Fatalf("host checkout: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("malicious global hooks/filter executed during host checkout")
	}
	if out, err := runGit(context.Background(), repo, "checkout", "req/target"); err != nil {
		t.Fatalf("host checkout req/target: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("malicious global hooks/filter executed during host checkout req/target")
	}
	// merge 走宿主隔离配置：成功合入且不触发恶意 global hooks/filter。
	res, err := MergeTaskBranch(context.Background(), repo, "task/t1", "req/target")
	if err != nil || res == nil || !res.Merged {
		t.Fatalf("host merge task/t1: res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("malicious global hooks/filter executed during host merge")
	}
	if b, err := os.ReadFile(filepath.Join(repo, "raw.txt")); err != nil || string(b) != "raw" {
		t.Fatalf("raw.txt content=%q err=%v, want raw (filter must not run)", string(b), err)
	}
	// 隔离配置临时目录已清理（宿主机 hooks 守卫目录仍位于数据根、为空）。
	hooksDir := filepath.Join(hostGitDataRoot(), "git-hooks-empty")
	entries, err := os.ReadDir(hooksDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("host hooks guard dir entries=%v err=%v", entries, err)
	}
	if strings.HasPrefix(strings.ToLower(hooksDir), strings.ToLower(repo)) {
		t.Fatalf("hooks guard dir %q must be outside repo %q", hooksDir, repo)
	}
}
