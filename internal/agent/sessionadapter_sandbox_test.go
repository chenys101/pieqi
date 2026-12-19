package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/config"

	"github.com/coder/acp-go-sdk"
)

// TestDefaultMultiAgentChain_SandboxFSEndToEnd exercises the production default
// route: NewMultiAgentSessionManager -> sessionBackedAdapter -> Open -> openACPSession
// -> real ACPAgent.NewSession with a spawned fake ACP peer. It asserts SandboxFS is
// not lost (Read/Write callbacks route to the injected SandboxFS) and nil SandboxFS
// fails closed on both callbacks.
func TestDefaultMultiAgentChain_SandboxFSEndToEnd(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	const agentName = "sandbox-chain-test-agent"
	RegisterSessionProvider(agentName, func(ctx context.Context, p OpenParams) (AgentSession, error) {
		return openACPSession(ctx, config.ACPConfig{
			AgentType:    "fake-acp",
			SpawnCommand: []string{exe, "-test.run=^TestFakeACPHelperProcess$"},
			InitTimeout:  15 * time.Second,
		}, p)
	})
	mgr := NewMultiAgentSessionManager([]string{agentName}, agentName, ManagerConfig{}, nil)
	defer func() { _ = mgr.CloseAll() }()

	work := t.TempDir()
	target := filepath.Join(work, "file.txt")
	if err := os.WriteFile(target, []byte("from-disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSandboxFS{readContent: []byte("via-sandbox-fs")}
	env := []string{
		"SystemRoot=" + os.Getenv("SystemRoot"),
		"PATH=" + os.Getenv("PATH"),
		"TEMP=" + os.TempDir(),
		"TMP=" + os.TempDir(),
		fakeACPHelperEnv + "=1",
	}
	sb, _, err := mgr.Open(context.Background(), "task-chain-25", "proj-chain", SessionConfig{
		Cwd: work, TaskID: "task-chain-25", Sandbox: true, SandboxEnv: env, SandboxFS: fs,
	})
	if err != nil {
		t.Fatalf("default manager chain Open: %v", err)
	}
	backed, ok := sb.(*sessionBackedAdapter)
	if !ok {
		t.Fatalf("adapter type=%T want *sessionBackedAdapter", sb)
	}
	backed.mu.Lock()
	sess := backed.sess
	backed.mu.Unlock()
	sa, ok := sess.(*sessionAdapter)
	if !ok {
		t.Fatalf("session type=%T want *sessionAdapter", sess)
	}
	acpAgent, ok := sa.adapter.(*ACPAgent)
	if !ok {
		t.Fatalf("inner adapter type=%T want *ACPAgent", sa.adapter)
	}
	if acpAgent.sandboxFS != fs {
		t.Fatalf("SandboxFS lost through default chain: acp.sandboxFS=%v want injected %v", acpAgent.sandboxFS, fs)
	}

	// Read callback routes to injected SandboxFS (not host os.ReadFile of disk decoy).
	resp, err := acpAgent.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: target})
	if err != nil {
		t.Fatalf("ReadTextFile through default chain: %v", err)
	}
	if resp.Content != "via-sandbox-fs" || fs.readCalls != 1 {
		t.Fatalf("read content=%q calls=%d want via-sandbox-fs/1", resp.Content, fs.readCalls)
	}
	// Write callback routes to injected SandboxFS (fake does not touch disk).
	if _, err := acpAgent.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: target, Content: "new\n"}); err != nil {
		t.Fatalf("WriteTextFile through default chain: %v", err)
	}
	if fs.calls != 1 || len(fs.contents) != 1 || fs.contents[0] != "new\n" {
		t.Fatalf("write calls=%d contents=%v want 1/[new]", fs.calls, fs.contents)
	}
	if disk, _ := os.ReadFile(target); string(disk) != "from-disk" {
		t.Fatalf("sandbox write bypassed injected SandboxFS to disk: %q", string(disk))
	}

	// 缺 SandboxFS（沙箱 provider 缺失）必须 fail-closed：读写都不得回退宿主裸操作。
	sb2, _, err := mgr.Open(context.Background(), "task-chain-25-nil", "proj-chain", SessionConfig{
		Cwd: work, TaskID: "task-chain-25-nil", Sandbox: true, SandboxEnv: env,
	})
	if err != nil {
		t.Fatalf("Open nil SandboxFS: %v", err)
	}
	backed2 := sb2.(*sessionBackedAdapter)
	backed2.mu.Lock()
	sess2 := backed2.sess
	backed2.mu.Unlock()
	acpAgent2 := sess2.(*sessionAdapter).adapter.(*ACPAgent)
	if acpAgent2.sandboxFS != nil {
		t.Fatal("nil SandboxFS unexpectedly populated")
	}
	if _, err := acpAgent2.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: target}); err == nil || !strings.Contains(err.Error(), "read_text_file") {
		t.Fatalf("nil SandboxFS read err=%v want fail-closed read_text_file", err)
	}
	if _, err := acpAgent2.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: target, Content: "x"}); err == nil || !strings.Contains(err.Error(), "write_text_file") {
		t.Fatalf("nil SandboxFS write err=%v want fail-closed write_text_file", err)
	}
}
