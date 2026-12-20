package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pieqi/internal/agent"
)

func TestAPI_ListAgentsExposesMCPPolicy(t *testing.T) {
	_, _, r := setupAPITest(t)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/agents", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		MCPPolicy agent.MCPPolicyCapability `json:"mcp_policy"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.MCPPolicy.SandboxAllowedTransports) != 1 || resp.MCPPolicy.SandboxAllowedTransports[0] != agent.MCPTransportStdio {
		t.Fatalf("mcp_policy allowed=%v, want [stdio]", resp.MCPPolicy.SandboxAllowedTransports)
	}
	if resp.MCPPolicy.DefaultToolAccess != "manual_l2" {
		t.Fatalf("default_tool_access=%q, want manual_l2", resp.MCPPolicy.DefaultToolAccess)
	}
	if len(resp.MCPPolicy.ReadonlyAllowlistDefault) != 0 {
		t.Fatalf("readonly_allowlist_default=%v, want empty", resp.MCPPolicy.ReadonlyAllowlistDefault)
	}
}
