package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/config"
)

// TestDefaultMultiAgentChain_MCPWireEndToEnd 回归（N22 补验根因）：bot 绑定的 MCP
// server 必须从 SessionConfig.MCP 一路透传到 ACP session/new 的 mcpServers 线路。
// 历史缺陷：sessionBackedAdapter.NewSession 重建 OpenParams、openACPSession 重建
// SessionConfig 时都漏了 MCP —— 审计有 plan、agent 侧 dynamic 恒为空，工具静默不可用。
// 走生产默认链：NewMultiAgentSessionManager → sessionBackedAdapter → Open →
// openACPSession → 真实 ACPAgent.NewSession → spawn 假 ACP peer 捕获线路参数。
func TestDefaultMultiAgentChain_MCPWireEndToEnd(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	capture := filepath.Join(t.TempDir(), "acp-capture.jsonl")
	t.Setenv(fakeACPHelperEnv, "1")
	t.Setenv("PIEQI_FAKE_ACP_CAPTURE", capture)

	const agentName = "mcp-chain-test-agent"
	RegisterSessionProvider(agentName, func(ctx context.Context, p OpenParams) (AgentSession, error) {
		return openACPSession(ctx, config.ACPConfig{
			AgentType:    "fake-acp",
			SpawnCommand: []string{exe, "-test.run=^TestFakeACPHelperProcess$"},
			InitTimeout:  15 * time.Second,
		}, p)
	})
	mgr := NewMultiAgentSessionManager([]string{agentName}, agentName, ManagerConfig{}, nil)
	defer func() { _ = mgr.CloseAll() }()

	mcp := []MCPServer{
		{Name: "n22-echo-stdio", Transport: "stdio", Command: "node", Args: []string{"server.js"}},
	}
	sb, _, err := mgr.Open(context.Background(), "task-mcp-chain", "proj-mcp", SessionConfig{
		Cwd: t.TempDir(), TaskID: "task-mcp-chain", MCP: mcp,
	})
	if err != nil {
		t.Fatalf("default manager chain Open: %v", err)
	}
	defer func() { _ = sb.Close(context.Background()) }()

	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	var params struct {
		McpServers []struct {
			Name    string `json:"name"`
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "session/new ") {
			continue
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "session/new ")), &params); err != nil {
			t.Fatalf("parse session/new params: %v", err)
		}
		found = true
	}
	if !found {
		t.Fatalf("no session/new captured; raw=%s", string(raw))
	}
	if len(params.McpServers) != 1 || params.McpServers[0].Name != "n22-echo-stdio" || params.McpServers[0].Command != "node" {
		t.Fatalf("mcpServers lost on the wire: %+v（OpenParams/openACPSession 透传缺口回归）", params.McpServers)
	}
}

// TestDefaultMultiAgentChain_MCPSandboxFilterOnWire 沙箱模式下线路只允许 stdio：
// http/sse 在 ACP 入口被过滤（原因码审计在 core 侧），stdio 保留。
func TestDefaultMultiAgentChain_MCPSandboxFilterOnWire(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	capture := filepath.Join(t.TempDir(), "acp-capture.jsonl")
	env := []string{
		"SystemRoot=" + os.Getenv("SystemRoot"),
		"PATH=" + os.Getenv("PATH"),
		"TEMP=" + os.TempDir(),
		"TMP=" + os.TempDir(),
		fakeACPHelperEnv + "=1",
		"PIEQI_FAKE_ACP_CAPTURE=" + capture,
	}
	const agentName = "mcp-sandbox-chain-test-agent"
	RegisterSessionProvider(agentName, func(ctx context.Context, p OpenParams) (AgentSession, error) {
		return openACPSession(ctx, config.ACPConfig{
			AgentType:    "fake-acp",
			SpawnCommand: []string{exe, "-test.run=^TestFakeACPHelperProcess$"},
			InitTimeout:  15 * time.Second,
		}, p)
	})
	mgr := NewMultiAgentSessionManager([]string{agentName}, agentName, ManagerConfig{}, nil)
	defer func() { _ = mgr.CloseAll() }()

	mcp := []MCPServer{
		{Name: "echo-stdio", Transport: "stdio", Command: "node", Args: []string{"server.js"}},
		{Name: "dummy-http", Transport: "http", URL: "http://127.0.0.1:9/mcp"},
		{Name: "dummy-sse", Transport: "sse", URL: "http://127.0.0.1:9/sse"},
	}
	sb, _, err := mgr.Open(context.Background(), "task-mcp-sb", "proj-mcp-sb", SessionConfig{
		Cwd: t.TempDir(), TaskID: "task-mcp-sb", Sandbox: true, SandboxEnv: env, MCP: mcp,
	})
	if err != nil {
		t.Fatalf("sandbox chain Open: %v", err)
	}
	defer func() { _ = sb.Close(context.Background()) }()

	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	var params struct {
		McpServers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "session/new ") {
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "session/new ")), &params); err != nil {
				t.Fatalf("parse session/new params: %v", err)
			}
		}
	}
	if len(params.McpServers) != 1 || params.McpServers[0].Name != "echo-stdio" {
		t.Fatalf("sandbox wire must carry only stdio MCP, got %+v", params.McpServers)
	}
}