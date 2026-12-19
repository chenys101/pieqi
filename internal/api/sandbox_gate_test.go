package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/core"
	"pieqi/internal/model"
)

func TestAPI_CreateSandboxTaskRejectsSDKBridge(t *testing.T) {
	srv, store, r := setupAPITest(t)
	repoDir := t.TempDir()
	body, _ := json.Marshal(map[string]any{
		"project_path": repoDir,
		"prompt":       "sandbox task",
		"agent":        agent.AgentClaude,
		"sandbox_mode": "sandbox",
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/tasks", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
	}
	var resp struct {
		Error               string   `json:"error"`
		Code                string   `json:"code"`
		Agent               string   `json:"agent"`
		Transport           string   `json:"transport"`
		Hint                string   `json:"hint"`
		SupportedTransports []string `json:"supported_transports"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != agent.SandboxUnsupportedTransportCode {
		t.Fatalf("code=%q, want %s", resp.Code, agent.SandboxUnsupportedTransportCode)
	}
	if resp.Agent != agent.AgentClaude || resp.Transport != agent.TransportSDKBridge {
		t.Fatalf("agent/transport=%q/%q", resp.Agent, resp.Transport)
	}
	if !strings.Contains(resp.Hint, "print") || !strings.Contains(resp.Hint, "会话连续性") {
		t.Fatalf("hint=%q must mention print/ACP + session continuity", resp.Hint)
	}
	if len(resp.SupportedTransports) == 0 {
		t.Fatal("supported_transports empty")
	}
	// 未创建任务（拒绝发生在落库前）。
	if tasks := store.List(); len(tasks) != 0 {
		t.Fatalf("rejected task was persisted: %d tasks", len(tasks))
	}
	// 不静默改配置：服务端 transport 仍为 sdk-bridge。
	if got := srv.effectiveClaudeTransport(); got != agent.TransportSDKBridge {
		t.Fatalf("transport silently changed to %q", got)
	}
}

func TestAPI_CreateSandboxTaskAllowedWithPrintTransport(t *testing.T) {
	srv, _, r := setupAPITest(t)
	settings, err := core.NewSettingsStore("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Patch(core.SettingsPatch{Agents: &core.AgentSelection{ClaudeTransport: agent.TransportPrint}}); err != nil {
		t.Fatal(err)
	}
	srv.SetSettingsStore(settings)

	repoDir := t.TempDir()
	body, _ := json.Marshal(map[string]any{
		"project_path": repoDir,
		"prompt":       "sandbox task print",
		"agent":        agent.AgentClaude,
		"sandbox_mode": "sandbox",
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/tasks", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s, want 201", w.Code, w.Body.String())
	}
	var created model.Task
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.IsSandbox() || created.SandboxMode != model.SandboxModeSandbox {
		t.Fatalf("sandbox mode not snapshotted: %q", created.SandboxMode)
	}
}

func TestAPI_StartPlannedSandboxTaskFailClosed(t *testing.T) {
	srv, store, r := setupAPITest(t)
	planned, err := store.Create(&model.Task{
		ID: "t-planned-sb", Status: model.TaskPlanned, Prompt: "p",
		Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", "/api/tasks/"+planned.ID+"/start", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
	}
	var resp struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Code != agent.SandboxUnsupportedTransportCode {
		t.Fatalf("code=%q, want %s", resp.Code, agent.SandboxUnsupportedTransportCode)
	}
	got, _ := store.Get(planned.ID)
	if got.Status != model.TaskPlanned {
		t.Fatalf("planned task status=%q, want still planned (fail-closed)", got.Status)
	}
	if srv.effectiveClaudeTransport() != agent.TransportSDKBridge {
		t.Fatalf("transport silently changed to %q", srv.effectiveClaudeTransport())
	}
}

func TestAPI_ListAgentsExposesSandboxCapabilities(t *testing.T) {
	_, _, r := setupAPITest(t)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/agents", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		ClaudeTransport     string                             `json:"claude_transport"`
		SandboxCapabilities []agent.SandboxTransportCapability `json:"sandbox_capabilities"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ClaudeTransport != agent.TransportSDKBridge {
		t.Fatalf("claude_transport=%q, want sdk-bridge", resp.ClaudeTransport)
	}
	foundSDK := false
	for _, c := range resp.SandboxCapabilities {
		if c.Agent == agent.AgentClaude && c.Transport == agent.TransportSDKBridge {
			foundSDK = true
			if c.SandboxSupported || c.ReasonCode != agent.SandboxUnsupportedTransportCode {
				t.Fatalf("sdk-bridge capability=%+v", c)
			}
		}
		if c.Agent == agent.AgentClaude && c.Transport == agent.TransportPrint && !c.SandboxSupported {
			t.Fatalf("print capability=%+v, want supported", c)
		}
	}
	if !foundSDK {
		t.Fatalf("sandbox_capabilities missing claude/sdk-bridge: %+v", resp.SandboxCapabilities)
	}
}
