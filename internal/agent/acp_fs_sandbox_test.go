package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/config"

	"github.com/coder/acp-go-sdk"
)

type fakeSandboxFS struct {
	calls     int
	paths     []string
	contents  []string
	canonical string
	err       error

	readCalls     int
	readPaths     []string
	readContent   []byte
	readCanonical string
	readErr       error
}

func (f *fakeSandboxFS) WriteTextFile(_ context.Context, path string, content []byte) (string, error) {
	f.calls++
	f.paths = append(f.paths, path)
	f.contents = append(f.contents, string(content))
	if f.err != nil {
		return "", f.err
	}
	if f.canonical != "" {
		return f.canonical, nil
	}
	return path, nil
}

func (f *fakeSandboxFS) ReadTextFile(_ context.Context, path string) (string, []byte, error) {
	f.readCalls++
	f.readPaths = append(f.readPaths, path)
	if f.readErr != nil {
		return "", nil, f.readErr
	}
	if f.readCanonical != "" {
		return f.readCanonical, f.readContent, nil
	}
	return path, f.readContent, nil
}

type recordingGuardNoWrite struct {
	resolveCalls int
	writeCalls   int
	resolved     string
}

func (g *recordingGuardNoWrite) ResolvePath(workDir string, extraRoots []string, p string) (string, error) {
	g.resolveCalls++
	if g.resolved != "" {
		return g.resolved, nil
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	return filepath.Join(workDir, filepath.FromSlash(p)), nil
}

func (g *recordingGuardNoWrite) WriteTextFile(workDir string, extraRoots []string, p, content string) (string, error) {
	g.writeCalls++
	return filepath.Join(workDir, "guard-bare-write.txt"), nil
}

func TestACPWriteTextFile_SandboxRoutesThroughFilesystemService(t *testing.T) {
	work := t.TempDir()
	fake := &fakeSandboxFS{}
	guard := &recordingGuardNoWrite{}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetFsPathGuard(guard)
	a.SetSandboxFileSystem(fake)

	target := filepath.Join(work, "sub", "a.txt")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: target, Content: "via-service\n",
	}); err != nil {
		t.Fatalf("sandbox WriteTextFile: %v", err)
	}
	if fake.calls != 1 || guard.writeCalls != 0 {
		t.Fatalf("calls fs=%d guardWrite=%d, want 1/0", fake.calls, guard.writeCalls)
	}
	if guard.resolveCalls != 1 {
		t.Fatalf("guard ResolvePath calls=%d, want 1 (fallback path check)", guard.resolveCalls)
	}
	if !sameCleanPath(fake.paths[0], target) || fake.contents[0] != "via-service\n" {
		t.Fatalf("fs call path=%q content=%q", fake.paths[0], fake.contents[0])
	}
	// 假服务不落盘：磁盘上不应出现 guard 裸写产物。
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("sandbox path wrote directly to disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "guard-bare-write.txt")); !os.IsNotExist(err) {
		t.Fatalf("guard bare write was used in sandbox mode: %v", err)
	}
}

func TestACPWriteTextFile_SandboxNilServiceFailsClosed(t *testing.T) {
	work := t.TempDir()
	guard := &recordingGuardNoWrite{}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetFsPathGuard(guard)

	target := filepath.Join(work, "a.txt")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: target, Content: "x",
	}); err == nil {
		t.Fatal("sandbox WriteTextFile without filesystem service must fail closed")
	}
	if guard.writeCalls != 0 {
		t.Fatalf("guard bare write called in sandbox mode: %d", guard.writeCalls)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("file created despite fail-closed: %v", err)
	}
}

func TestACPWriteTextFile_SandboxServiceRejectionPropagates(t *testing.T) {
	work := t.TempDir()
	fake := &fakeSandboxFS{err: errors.New("out_of_lease: target outside lease")}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetSandboxFileSystem(fake)

	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: filepath.Join(work, "a.txt"), Content: "x",
	})
	if err == nil {
		t.Fatal("service rejection must propagate")
	}
	var re *acp.RequestError
	if !errors.As(err, &re) {
		t.Fatalf("want *acp.RequestError, got %T: %v", err, err)
	}
	if !strings.Contains(re.Message, "out_of_lease") {
		t.Fatalf("message must carry rejection reason, got %q", re.Message)
	}
}

func TestACPWriteTextFile_SandboxRestoresCRLFBeforeServiceWrite(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "run.bat")
	if err := os.WriteFile(target, []byte("@echo off\r\necho hi\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxFS{}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetSandboxFileSystem(fake)

	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: target, Content: "@echo off\necho bye\n",
	}); err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	if got, want := fake.contents[0], "@echo off\r\necho bye\r\n"; got != want {
		t.Fatalf("service content=%q want %q", got, want)
	}
}

func TestACPWriteTextFile_SandboxPrivateConfigRootsFromEnv(t *testing.T) {
	hostHome := t.TempDir()
	t.Setenv("USERPROFILE", hostHome)
	t.Setenv("HOME", hostHome)
	work := t.TempDir()
	privateHome := filepath.Join(t.TempDir(), "attempt-1", "home")
	privateCB := filepath.Join(privateHome, ".codebuddy")
	if err := os.MkdirAll(privateCB, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxFS{}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.sandboxEnv = []string{
		"HOME=" + privateHome,
		"USERPROFILE=" + privateHome,
		"CODEBUDDY_CONFIG_DIR=" + privateCB,
	}
	a.SetSandboxFileSystem(fake)

	// 任务私有 HOME 下的 agent 状态子目录：走服务。
	state := filepath.Join(privateCB, "projects", "p1", "memory", "MEMORY.md")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: state, Content: "- 记忆\n",
	}); err != nil {
		t.Fatalf("private config state write: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("service calls=%d, want 1", fake.calls)
	}
	// 指令文件（CLAUDE.md / agents/ / commands/）不在状态子目录内：拒绝且不调服务。
	for _, p := range []string{
		filepath.Join(privateCB, "CLAUDE.md"),
		filepath.Join(privateCB, "agents", "a.md"),
		filepath.Join(privateCB, "commands", "c.md"),
	} {
		if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: p, Content: "x"}); err == nil {
			t.Fatalf("non-state agent config path %q must be rejected", p)
		}
	}
	if fake.calls != 1 {
		t.Fatalf("service called for forbidden agent config path: calls=%d", fake.calls)
	}
	// 精确状态文件（~/.claude.json）允许。
	stateFile := filepath.Join(privateHome, ".claude.json")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: stateFile, Content: "{}",
	}); err != nil {
		t.Fatalf("exact state file write: %v", err)
	}
	if fake.calls != 2 {
		t.Fatalf("service calls=%d, want 2", fake.calls)
	}
	// 宿主家目录路径：即使沙箱有服务，也必须在 guard 路径根校验被拒（不调服务）。
	hostTarget := filepath.Join(hostHome, ".codebuddy", "host-secret.json")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: hostTarget, Content: "x",
	}); err == nil {
		t.Fatal("host home path must be rejected in sandbox mode")
	}
	if fake.calls != 2 {
		t.Fatalf("service called for host path: calls=%d", fake.calls)
	}
	roots := a.fsExtraRoots()
	if len(roots) == 0 {
		t.Fatal("sandbox extra roots empty")
	}
	for _, r := range roots {
		if sameCleanPath(r, hostHome) {
			t.Fatalf("host home leaked into sandbox extra roots: %v", roots)
		}
	}
}

func TestACPAgentNewSession_SandboxFSPropagated(t *testing.T) {
	fake := &fakeSandboxFS{}
	a := NewACPAgent(deadAgentCfg(), nil)
	_, _ = a.NewSession(t.Context(), SessionConfig{
		Cwd: t.TempDir(), Sandbox: true, SandboxEnv: []string{"SystemRoot=C:\\Windows"}, SandboxFS: fake,
	})
	if a.sandboxFS != fake {
		t.Fatal("SessionConfig.SandboxFS not propagated in sandbox mode")
	}
	b := NewACPAgent(deadAgentCfg(), nil)
	b.SetSandboxFileSystem(fake)
	_, _ = b.NewSession(t.Context(), SessionConfig{Cwd: t.TempDir()})
	if b.sandboxFS != nil {
		t.Fatal("non-sandbox NewSession must clear sandboxFS")
	}
}

func TestACPReadTextFile_SandboxRoutesThroughSandboxFS(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "a.txt")
	// 磁盘诱饵：沙箱读必须走 SandboxFS，不直接 os.ReadFile。
	if err := os.WriteFile(target, []byte("from-disk-must-not-be-used"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxFS{readContent: []byte("a\r\nb\r\n")}
	guard := &recordingGuardNoWrite{resolved: target}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetFsPathGuard(guard)
	a.SetSandboxFileSystem(fake)

	resp, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: target})
	if err != nil {
		t.Fatalf("sandbox ReadTextFile: %v", err)
	}
	if fake.readCalls != 1 || guard.resolveCalls != 1 || guard.writeCalls != 0 {
		t.Fatalf("calls read=%d resolve=%d write=%d want 1/1/0", fake.readCalls, guard.resolveCalls, guard.writeCalls)
	}
	if !sameCleanPath(fake.readPaths[0], target) {
		t.Fatalf("service path=%q want %q", fake.readPaths[0], target)
	}
	if resp.Content != "a\nb\n" {
		t.Fatalf("sandbox read content=%q want CRLF normalized service content", resp.Content)
	}
}

func TestACPReadTextFile_SandboxNilServiceFailsClosed(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "secret.txt")
	if err := os.WriteFile(target, []byte("host-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	guard := &recordingGuardNoWrite{resolved: target}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetFsPathGuard(guard)

	resp, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: target})
	if err == nil {
		t.Fatal("sandbox ReadTextFile without filesystem service must fail closed")
	}
	if resp.Content != "" {
		t.Fatalf("fail-closed read returned content=%q", resp.Content)
	}
	if !strings.Contains(err.Error(), "read_text_file") {
		t.Fatalf("error=%q want missing filesystem service message", err.Error())
	}
}

func TestACPReadTextFile_SandboxServiceRejectionPropagates(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "secret.txt")
	fake := &fakeSandboxFS{readErr: errors.New("secret_denied: explicit deny-read")}
	guard := &recordingGuardNoWrite{resolved: target}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetFsPathGuard(guard)
	a.SetSandboxFileSystem(fake)

	_, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: target})
	if err == nil {
		t.Fatal("service rejection must propagate")
	}
	var re *acp.RequestError
	if !errors.As(err, &re) {
		t.Fatalf("want *acp.RequestError, got %T: %v", err, err)
	}
	if !strings.Contains(re.Message, "secret_denied") {
		t.Fatalf("message must carry rejection reason, got %q", re.Message)
	}
	if fake.readCalls != 1 || fake.calls != 0 {
		t.Fatalf("calls read=%d write=%d", fake.readCalls, fake.calls)
	}
}

func TestACPReadTextFile_SandboxPathGuardRejectsOutsideBeforeService(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxFS{readContent: []byte("must-not-return")}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	a.sandbox = true
	a.SetSandboxFileSystem(fake)

	_, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: outside})
	if err == nil {
		t.Fatal("outside path must be rejected by path guard")
	}
	if fake.readCalls != 0 {
		t.Fatalf("service called for outside path: readCalls=%d", fake.readCalls)
	}
}
