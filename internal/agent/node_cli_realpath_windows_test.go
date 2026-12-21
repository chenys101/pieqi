//go:build windows

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestJunction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J failed: %v: %s", err, string(out))
	}
}

// 回归：npm 全局前缀是 junction（本机 %APPDATA%\npm -> D:\appData\node\npm-global）时，
// CLI 入口必须解析成真实最终路径；否则沙箱任务用受限令牌启动 node 会在 realpathSync
// 撞上不可遍历的 AppData（EPERM），ACP 初始化失败。
func TestResolveNodeCLI_ResolvesJunctionToRealPath(t *testing.T) {
	base := t.TempDir()
	realRoot := filepath.Join(base, "real-npm")
	entryRel := filepath.Join("@tencent-ai", "codebuddy-code", "bin", "codebuddy")
	entry := filepath.Join(realRoot, entryRel)
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(entry, []byte("// stub\n"), 0o644); err != nil {
		t.Fatalf("write entry: %v", err)
	}
	npmDir := filepath.Join(base, "npm")
	if err := os.MkdirAll(npmDir, 0o755); err != nil {
		t.Fatalf("mkdir npm: %v", err)
	}
	makeTestJunction(t, filepath.Join(npmDir, "node_modules"), realRoot)
	t.Setenv("APPDATA", base)

	got, ok := resolveNodeCLI(entryRel)
	if !ok {
		t.Fatal("resolveNodeCLI did not find entry")
	}
	want := filepath.Join(realRoot, entryRel)
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolveNodeCLI = %q, want real path %q", got, want)
	}
	if strings.Contains(strings.ToLower(got), strings.ToLower(filepath.Join(base, "npm"))) {
		t.Fatalf("resolveNodeCLI returned junction path %q", got)
	}
}

func TestCanonicalNodeCLIPath_FollowsJunction(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	file := filepath.Join(realDir, "entry.js")
	if err := os.WriteFile(file, []byte("// stub\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	link := filepath.Join(base, "link")
	makeTestJunction(t, link, realDir)

	got := canonicalNodeCLIPath(filepath.Join(link, "entry.js"))
	if !strings.EqualFold(got, file) {
		t.Fatalf("canonicalNodeCLIPath = %q, want %q", got, file)
	}
	// 不存在的路径回退原样（不引入新失败面）。
	missing := filepath.Join(link, "missing.js")
	if got := canonicalNodeCLIPath(missing); got != missing {
		t.Fatalf("canonicalNodeCLIPath(missing) = %q, want unchanged %q", got, missing)
	}
}
