package core

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func TestBuildPermSummary_MCPIncludesServerToolTarget(t *testing.T) {
	req := agent.PermissionRequest{
		ReqID: "r", ToolTitle: "mcp__agentmemory__memory_save", ToolKind: "other",
		RawInput: json.RawMessage(`{"file_path":"D:/repo/a.txt"}`),
	}
	got := buildPermSummary(req)
	for _, want := range []string{"server=agentmemory", "tool=memory_save", "target=D:/repo/a.txt"} {
		if !strings.Contains(got, want) {
			t.Errorf("MCP summary=%q missing %q", got, want)
		}
	}
	// 目标路径嵌套在 arguments 中也可解析。
	req.RawInput = json.RawMessage(`{"toolName":"mcp__srv__write","arguments":{"path":"D:/repo/b.txt"}}`)
	got = buildPermSummary(agent.PermissionRequest{ReqID: "r", ToolTitle: "CallMcpTool", RawInput: req.RawInput})
	if !strings.Contains(got, "server=srv") || !strings.Contains(got, "tool=write") || !strings.Contains(got, "target=D:/repo/b.txt") {
		t.Fatalf("nested MCP summary=%q", got)
	}
	// 非 MCP 摘要不变。
	plain := buildPermSummary(agent.PermissionRequest{ReqID: "r", ToolTitle: "Bash"})
	if plain != "Bash" {
		t.Fatalf("non-MCP summary changed: %q", plain)
	}
}

func TestWirePermission_MCPNotAutoApprovedAsReadAndSummaryHasTarget(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"read"})
	defer pw.Unwire()
	raw, _ := json.Marshal(map[string]any{
		"toolName":  "mcp__agentmemory__memory_save",
		"file_path": "D:/repo/target.txt",
	})
	req := agent.PermissionRequest{
		ReqID: "req-mcp-sandbox", SessionID: "sess", ToolCallID: "req-mcp-sandbox",
		ToolTitle: "mcp__agentmemory__memory_save",
		ToolKind:  "read", // agent 误报只读也不得免审
		RawInput:  raw,
		Options:   standardOptions(),
	}
	fa.emitPerm(req)
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if fa.approveCount() != 0 {
		t.Fatalf("MCP tool was auto-approved by read whitelist (approveCount=%d)", fa.approveCount())
	}
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision == nil {
		t.Fatal("CurrentDecision nil")
	}
	cd := tt.CurrentDecision
	if cd.Risk != model.RiskL2 {
		t.Fatalf("MCP decision risk=%q, want L2 manual", cd.Risk)
	}
	for _, want := range []string{"server=agentmemory", "tool=memory_save", "target=D:/repo/target.txt"} {
		if !strings.Contains(cd.Summary, want) {
			t.Errorf("decision summary=%q missing %q", cd.Summary, want)
		}
	}
}
