package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

type mcpAPITestEnv struct {
	srv  *Server
	r    *gin.Engine
	reg  *core.MCPRegistry
	ts   *core.TaskStore
	bots *core.BotStore
}

func newMCPAPITestEnv(t *testing.T) *mcpAPITestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	ts, err := core.NewTaskStore(filepath.Join(home, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	reg := core.NewMCPRegistry(ts.Backend())
	if reg == nil {
		t.Fatal("NewMCPRegistry nil for sqlite backend")
	}
	bs, err := core.NewBotStore(filepath.Join(home, "bots"))
	if err != nil {
		t.Fatalf("NewBotStore: %v", err)
	}
	srv := &Server{mcpServers: reg, bots: bs}
	r := gin.New()
	r.GET("/api/mcp-servers", srv.listMCPServers)
	r.GET("/api/mcp-servers/:id", srv.getMCPServer)
	r.POST("/api/mcp-servers", srv.createMCPServer)
	r.PUT("/api/mcp-servers/:id", srv.updateMCPServer)
	r.PATCH("/api/mcp-servers/:id", srv.updateMCPServer)
	r.DELETE("/api/mcp-servers/:id", srv.deleteMCPServer)
	r.POST("/api/mcp-servers/:id/test", srv.testMCPServer)
	return &mcpAPITestEnv{srv: srv, r: r, reg: reg, ts: ts, bots: bs}
}

func (e *mcpAPITestEnv) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		switch b := body.(type) {
		case []byte:
			raw = b
		case string:
			raw = []byte(b)
		default:
			raw, _ = json.Marshal(body)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func parseMCPServerResp(t *testing.T, w *httptest.ResponseRecorder) model.MCPServer {
	t.Helper()
	var out struct {
		Server model.MCPServer `json:"server"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("parse MCP server response %q: %v", w.Body.String(), err)
	}
	return out.Server
}

// TestMCPServers · AC-14.1 / AC-26.1：
// CRUD 往返（SQLite mcp_servers 表）+ secret env 脱敏（列表/详情不回显明文）+
// 测试连接（延迟 + 工具清单 + 可读错误）+ 删除自动解除员工绑定。
func TestMCPServers(t *testing.T) {
	e := newMCPAPITestEnv(t)

	createBody := map[string]any{
		"name": "sta-stocks", "transport": "stdio", "command": "sta-mcp", "args": []string{"serve"},
		"env": map[string]string{
			"STA_TOKEN":    "super-secret-token-123",
			"STA_ENDPOINT": "http://127.0.0.1:9999",
		},
		"enabled":        true,
		"readonly_tools": []string{"query_holdings", "get_quote"},
		"tools": []map[string]any{
			{"name": "query_holdings", "description": "查询持仓", "readonly": true},
			{"name": "group_create", "description": "新建分组", "readonly": false},
		},
	}
	w := e.do(t, http.MethodPost, "/api/mcp-servers", createBody)
	if w.Code != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "super-secret-token-123") {
		t.Fatalf("create response leaked secret env plaintext: %s", w.Body.String())
	}
	created := parseMCPServerResp(t, w)
	if created.ID == "" || created.Name != "sta-stocks" || !created.Enabled {
		t.Fatalf("created server=%+v", created)
	}
	if created.Env["STA_TOKEN"] != core.MaskedMCPEnvValue || created.Env["STA_ENDPOINT"] != "http://127.0.0.1:9999" {
		t.Fatalf("secret env masking wrong: %+v", created.Env)
	}

	// 真实存储保留明文（供注入 MCP 进程），只是 API 响应脱敏。
	raw, ok, err := e.reg.Get(created.ID)
	if err != nil || !ok {
		t.Fatalf("reg.Get: ok=%v err=%v", ok, err)
	}
	if raw.Env["STA_TOKEN"] != "super-secret-token-123" {
		t.Fatalf("stored secret env = %q, want plaintext retained for injection", raw.Env["STA_TOKEN"])
	}

	// 列表 / 详情均脱敏。
	w = e.do(t, http.MethodGet, "/api/mcp-servers", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "super-secret-token-123") {
		t.Fatalf("GET list status=%d body=%s", w.Code, w.Body.String())
	}
	var listOut struct {
		Servers []model.MCPServer `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listOut); err != nil {
		t.Fatalf("parse list: %v", err)
	}
	if len(listOut.Servers) != 1 || listOut.Servers[0].Env["STA_TOKEN"] != core.MaskedMCPEnvValue {
		t.Fatalf("list servers=%+v", listOut.Servers)
	}
	w = e.do(t, http.MethodGet, "/api/mcp-servers/"+created.ID, nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "super-secret-token-123") {
		t.Fatalf("GET detail status=%d body=%s", w.Code, w.Body.String())
	}
	detail := parseMCPServerResp(t, w)
	if detail.ID != created.ID || len(detail.Args) != 1 || detail.Args[0] != "serve" {
		t.Fatalf("detail=%+v", detail)
	}

	// PUT 更新：回传脱敏占位不应覆盖真实 secret；其他字段更新生效。
	updateBody := map[string]any{
		"name": "sta-stocks", "transport": "stdio", "command": "sta-mcp", "args": []string{"serve", "--v2"},
		"env": map[string]string{
			"STA_TOKEN":    core.MaskedMCPEnvValue,
			"STA_ENDPOINT": "http://127.0.0.1:9998",
		},
		"enabled":        true,
		"readonly_tools": []string{"query_holdings", "get_quote"},
		"tools": []map[string]any{
			{"name": "query_holdings", "description": "查询持仓（v2）", "readonly": true},
		},
	}
	w = e.do(t, http.MethodPut, "/api/mcp-servers/"+created.ID, updateBody)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "super-secret-token-123") {
		t.Fatalf("PUT response leaked secret: %s", w.Body.String())
	}
	updated := parseMCPServerResp(t, w)
	if len(updated.Args) != 2 || updated.Args[1] != "--v2" || updated.Env["STA_ENDPOINT"] != "http://127.0.0.1:9998" {
		t.Fatalf("updated=%+v", updated)
	}
	if updated.Env["STA_TOKEN"] != core.MaskedMCPEnvValue {
		t.Fatalf("updated secret not masked: %+v", updated.Env)
	}
	raw, _, _ = e.reg.Get(created.ID)
	if raw.Env["STA_TOKEN"] != "super-secret-token-123" {
		t.Fatalf("masked update overwrote real secret: %q", raw.Env["STA_TOKEN"])
	}

	// 重名 / 非法 transport / 缺 command 均 400/409。
	if w := e.do(t, http.MethodPost, "/api/mcp-servers", map[string]any{
		"name": "sta-stocks", "transport": "stdio", "command": "x",
	}); w.Code != http.StatusConflict {
		t.Fatalf("duplicate name status=%d, want 409 body=%s", w.Code, w.Body.String())
	}
	if w := e.do(t, http.MethodPost, "/api/mcp-servers", map[string]any{
		"name": "bad-transport", "transport": "websocket", "command": "x",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad transport status=%d, want 400 body=%s", w.Code, w.Body.String())
	}
	if w := e.do(t, http.MethodPost, "/api/mcp-servers", map[string]any{
		"name": "no-command", "transport": "stdio",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing command status=%d, want 400 body=%s", w.Code, w.Body.String())
	}

	// AC-26.1：测试连接返回延迟 + 工具清单；可读错误。
	e.srv.mcpTester = func(_ context.Context, srv model.MCPServer) core.MCPTestResult {
		return core.MCPTestResult{
			OK: true, LatencyMS: 42,
			Tools: []core.MCPRemoteTool{{Name: "query_holdings", Description: "查询持仓", Readonly: true}},
		}
	}
	w = e.do(t, http.MethodPost, "/api/mcp-servers/"+created.ID+"/test", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("test status=%d body=%s", w.Code, w.Body.String())
	}
	var testOut core.MCPTestResult
	if err := json.Unmarshal(w.Body.Bytes(), &testOut); err != nil {
		t.Fatalf("parse test result %q: %v", w.Body.String(), err)
	}
	if !testOut.OK || testOut.LatencyMS != 42 || len(testOut.Tools) != 1 || testOut.Tools[0].Name != "query_holdings" {
		t.Fatalf("test result=%+v", testOut)
	}

	// 失败：使用真实 TestMCPConnection 的可读错误（stdio 缺 command），不 panic/不泄漏 secret。
	e.srv.mcpTester = nil
	bad, err := e.reg.Create(model.MCPServer{
		Name: "broken", Transport: "stdio", Command: "does-not-exist-mcp-binary-xyz", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create broken: %v", err)
	}
	// 通过直接调用 core.TestMCPConnection 验证失败错误可读（不经外部进程路径依赖）。
	badRes := core.TestMCPConnection(context.Background(), model.MCPServer{
		Name: "no-cmd", Transport: "stdio", Enabled: true,
	})
	if badRes.OK || badRes.Error == "" || !strings.Contains(badRes.Error, "command") {
		t.Fatalf("bad test result=%+v, want readable command error", badRes)
	}
	_ = bad

	// 删除：解除员工绑定。
	bot, err := e.bots.Create(model.Bot{
		Channel: model.ChannelLark, Name: "绑定用户",
		ExecConfig: model.BotExecConfig{MCPServers: []string{created.ID}},
	})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	w = e.do(t, http.MethodDelete, "/api/mcp-servers/"+created.ID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE status=%d body=%s", w.Code, w.Body.String())
	}
	if _, ok, _ := e.reg.Get(created.ID); ok {
		t.Fatal("deleted MCP server still present")
	}
	gotBot, _ := e.bots.Get(bot.ID)
	if len(gotBot.ExecConfig.MCPServers) != 0 {
		t.Fatalf("deleted MCP server still bound to bot: %v", gotBot.ExecConfig.MCPServers)
	}
}
