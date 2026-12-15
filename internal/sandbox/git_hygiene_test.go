package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func hygieneRequireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
}

func isolateGitConfigEnv(t *testing.T) (globalPath, systemPath string) {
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

func hygieneGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

func newHygieneRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	hygieneGit(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	hygieneGit(t, repo, "add", "README.md")
	hygieneGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "init")
	return repo
}

func TestGitHygiene_CleanRepoPasses(t *testing.T) {
	hygieneRequireGit(t)
	isolateGitConfigEnv(t)
	repo := newHygieneRepo(t)
	// 良性 .gitattributes（无 filter）也不误拒。
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt text eol=lf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatalf("CheckGitHygiene: %v", err)
	}
	if !res.OK || !res.IsRepo || len(res.Issues) != 0 {
		t.Fatalf("clean repo should pass: %+v", res)
	}
	if err := RequireGitHygiene(context.Background(), repo); err != nil {
		t.Fatalf("RequireGitHygiene on clean repo: %v", err)
	}
}

func TestGitHygiene_LocalHooksPathRejected(t *testing.T) {
	hygieneRequireGit(t)
	isolateGitConfigEnv(t)
	repo := newHygieneRepo(t)
	evil := filepath.Join(t.TempDir(), "evil-hooks")
	hygieneGit(t, repo, "config", "--local", "core.hooksPath", evil)
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("hooksPath repo must be rejected: %+v", res)
	}
	found := false
	for _, is := range res.Issues {
		if is.Code == GitHygieneCodeHooksPath && is.Scope == "local" && strings.Contains(is.FixHint, "core.hooksPath") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing hooksPath issue: %+v", res.Issues)
	}
	var he *GitHygieneError
	if err := RequireGitHygiene(context.Background(), repo); !errors.As(err, &he) || he.ReasonCode() != GitHygieneCodeHooksPath {
		t.Fatalf("RequireGitHygiene err=%v, want *GitHygieneError hooks_path", err)
	}
}

func TestGitHygiene_LocalFsmonitorRejected(t *testing.T) {
	hygieneRequireGit(t)
	isolateGitConfigEnv(t)
	repo := newHygieneRepo(t)
	hygieneGit(t, repo, "config", "--local", "core.fsmonitor", "true")
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("fsmonitor repo must be rejected: %+v", res)
	}
	found := false
	for _, is := range res.Issues {
		if is.Code == GitHygieneCodeFsmonitor && is.Scope == "local" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing fsmonitor issue: %+v", res.Issues)
	}
}

func TestGitHygiene_GlobalAndSystemLayersRejected(t *testing.T) {
	hygieneRequireGit(t)
	globalPath, systemPath := isolateGitConfigEnv(t)
	repo := newHygieneRepo(t)
	if err := os.WriteFile(globalPath, []byte("[core]\n\thooksPath = /evil/global-hooks\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(systemPath, []byte("[core]\n\tfsmonitor = /evil/system-fsmon\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("global hooksPath + system fsmonitor must be rejected: %+v", res)
	}
	scopes := map[string]string{}
	for _, is := range res.Issues {
		scopes[is.Code] = is.Scope
	}
	if scopes[GitHygieneCodeHooksPath] != "global" {
		t.Fatalf("hooksPath issue scope=%q, want global: %+v", scopes[GitHygieneCodeHooksPath], res.Issues)
	}
	if scopes[GitHygieneCodeFsmonitor] != "system" {
		t.Fatalf("fsmonitor issue scope=%q, want system: %+v", scopes[GitHygieneCodeFsmonitor], res.Issues)
	}
}

func TestGitHygiene_LocalFilterConfigRejected(t *testing.T) {
	hygieneRequireGit(t)
	isolateGitConfigEnv(t)
	repo := newHygieneRepo(t)
	hygieneGit(t, repo, "config", "--local", "filter.evil.clean", "cmd /c whoami")
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("local filter config must be rejected: %+v", res)
	}
	found := false
	for _, is := range res.Issues {
		if is.Code == GitHygieneCodeFilterConf && is.Scope == "local" && is.Key == "filter.evil.clean" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing filter config issue: %+v", res.Issues)
	}
}

func TestGitHygiene_GitattributesFilterReferenceDetected(t *testing.T) {
	hygieneRequireGit(t)
	isolateGitConfigEnv(t)
	repo := newHygieneRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("# comment\n*.txt filter=evil\n*.bin text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf(".gitattributes filter reference must be rejected: %+v", res)
	}
	found := false
	for _, is := range res.Issues {
		if is.Code == GitHygieneCodeAttrFilter && is.File == ".gitattributes" && is.Line == 2 && is.Value == "evil" {
			found = true
			if !strings.Contains(is.FixHint, ".gitattributes") {
				t.Fatalf("fix hint missing file hint: %+v", is)
			}
		}
	}
	if !found {
		t.Fatalf("missing gitattributes filter issue: %+v", res.Issues)
	}

	// 嵌套 .gitattributes 的 filter 引用也要检出。
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".gitattributes"), []byte("*.dat filter=nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	foundNested := false
	for _, is := range res2.Issues {
		if is.Code == GitHygieneCodeAttrFilter && is.File == "sub/.gitattributes" && is.Value == "nested" {
			foundNested = true
		}
	}
	if !foundNested {
		t.Fatalf("nested .gitattributes filter not detected: %+v", res2.Issues)
	}
}

func TestGitHygiene_SystemLfsFilterWithoutReferencePasses(t *testing.T) {
	hygieneRequireGit(t)
	_, systemPath := isolateGitConfigEnv(t)
	// 模拟 Git for Windows 自带 git-lfs system filter；无 .gitattributes 引用应通过。
	body := "[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n\tsmudge = git-lfs smudge -- %f\n\tprocess = git-lfs filter-process\n\trequired = true\n"
	if err := os.WriteFile(systemPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := newHygieneRepo(t)
	res, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("unreferenced system lfs filter must not reject clean repo: %+v", res)
	}
	// 一旦 .gitattributes 引用它，必须被拒并注明定义来源。
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.bin filter=lfs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := CheckGitHygiene(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if res2.OK {
		t.Fatal("referenced system filter must be rejected")
	}
	found := false
	for _, is := range res2.Issues {
		if is.Code == GitHygieneCodeAttrFilter && is.Value == "lfs" && strings.Contains(is.Reason, "system config") {
			found = true
		}
	}
	if !found {
		t.Fatalf("filter definition origin not reported: %+v", res2.Issues)
	}
}
