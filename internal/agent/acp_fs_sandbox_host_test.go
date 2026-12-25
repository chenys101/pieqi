package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/codebuddy"
	"pieqi/internal/config"

	"github.com/coder/acp-go-sdk"
)

func newHostCodeBuddyAgent(t *testing.T) (*ACPAgent, *fakeSandboxFS, string, string, string, string, string) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	home := filepath.Join(base, "private-home")
	hostHome := filepath.Join(base, "host-home")
	hostLocal := filepath.Join(base, "host-local")
	hostCB := filepath.Join(hostHome, ".codebuddy")
	for _, d := range []string{work, home, filepath.Join(hostCB, "projects"), filepath.Join(hostCB, "memory")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	models := filepath.Join(hostCB, "models.json")
	settings := filepath.Join(hostCB, "settings.json")
	other := filepath.Join(hostCB, "other.txt")
	authDir := filepath.Join(hostLocal, "CodeBuddyExtension", "Data", "Public", "auth")
	if err := os.MkdirAll(authDir, 0o755); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(authDir, "Tencent-Cloud.coding-copilot.info")
	for _, f := range []string{models, settings, other, auth} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	slug, err := codebuddy.CompressProjectSlug(filepath.Clean(work))
	if err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(hostCB, "projects", slug)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxFS{readContent: []byte("ok")}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.sandboxEnv = []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"),
		"CODEBUDDY_CONFIG_DIR=" + hostCB,
		codebuddy.EnvHostProjectDir + "=" + projectDir,
		codebuddy.EnvHostAuthFile + "=" + auth,
		"SystemRoot=C:\\Windows",
	}
	a.SetSandboxFileSystem(fake)
	return a, fake, hostCB, projectDir, models, settings, auth
}

func TestACPSandboxHostCodeBuddy_ReadWhitelistAndDeny(t *testing.T) {
	a, fake, hostCB, projectDir, models, settings, auth := newHostCodeBuddyAgent(t)

	for _, allowed := range []string{
		models,
		settings,
		auth,
		filepath.Join(projectDir, "memory", "MEMORY.md"),
	} {
		before := fake.readCalls
		if _, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: allowed}); err != nil {
			t.Fatalf("ReadTextFile allowed %q: %v", allowed, err)
		}
		if fake.readCalls != before+1 {
			t.Fatalf("ReadTextFile %q did not call service (calls %d -> %d)", allowed, before, fake.readCalls)
		}
	}
	// 其余宿主路径必须在 guard 层拒绝，且不调用服务。
	for _, denied := range []string{
		filepath.Join(hostCB, "other.txt"),
		filepath.Join(hostCB, "settings.local.json"),
		filepath.Join(hostCB, ".mcp.json"),
		filepath.Join(hostCB, "memory", "global.md"),
		filepath.Join(hostCB, "projects", "other-project", "a.jsonl"),
		hostCB,
		filepath.Join(hostCB, "projects"),
	} {
		before := fake.readCalls
		if _, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: denied}); err == nil {
			t.Fatalf("ReadTextFile host path %q must be rejected", denied)
		}
		if fake.readCalls != before {
			t.Fatalf("service called for denied read %q", denied)
		}
	}
	if len(fake.readPaths) == 0 {
		t.Fatal("fake service never received allowed reads")
	}
	// fsExtraRoots 不能整体放行宿主 ~/.codebuddy。
	for _, r := range a.fsExtraRoots() {
		if sameCleanPath(r, hostCB) {
			t.Fatalf("host ~/.codebuddy leaked into sandbox extra roots: %v", a.fsExtraRoots())
		}
	}
}

func TestACPSandboxHostCodeBuddy_WriteWhitelistAndDeny(t *testing.T) {
	a, fake, hostCB, projectDir, models, settings, auth := newHostCodeBuddyAgent(t)

	allowedWrite := filepath.Join(projectDir, "memory", "MEMORY.md")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: allowedWrite, Content: "m\n"}); err != nil {
		t.Fatalf("WriteTextFile own slug: %v", err)
	}
	if fake.calls != 1 || !sameCleanPath(fake.paths[0], allowedWrite) {
		t.Fatalf("service write calls=%d paths=%v", fake.calls, fake.paths)
	}
	for _, denied := range []string{
		models,
		settings,
		auth,
		filepath.Join(hostCB, "memory", "global.md"),
		filepath.Join(hostCB, "projects", "other-project", "s.jsonl"),
		filepath.Join(hostCB, "projects"),
		hostCB,
		filepath.Join(hostCB, "settings.local.json"),
		filepath.Join(hostCB, "CLAUDE.md"),
	} {
		before := fake.calls
		if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: denied, Content: "x"}); err == nil {
			t.Fatalf("WriteTextFile host path %q must be rejected", denied)
		}
		if fake.calls != before {
			t.Fatalf("service called for denied write %q", denied)
		}
	}
}

func TestACPSandboxHostCodeBuddy_FallbackSlugFromWorkDir(t *testing.T) {
	a, fake, hostCB, projectDir, _, _, _ := newHostCodeBuddyAgent(t)
	// 去掉宿主注入的 project 路径 env，仍应按工作目录 slug 计算当前 slug 并拒绝父目录。
	newEnv := make([]string, 0, len(a.sandboxEnv))
	for _, kv := range a.sandboxEnv {
		if strings.HasPrefix(kv, codebuddy.EnvHostProjectDir+"=") {
			continue
		}
		newEnv = append(newEnv, kv)
	}
	a.sandboxEnv = newEnv
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: filepath.Join(projectDir, "s.jsonl"), Content: "{}",
	}); err != nil {
		t.Fatalf("fallback slug write rejected: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("fallback slug write service calls=%d want 1", fake.calls)
	}
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: filepath.Join(hostCB, "projects", "other-project", "s.jsonl"), Content: "{}",
	}); err == nil {
		t.Fatal("fallback must still reject other project slug")
	}
}
