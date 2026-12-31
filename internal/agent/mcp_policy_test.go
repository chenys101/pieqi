package agent

import (
	"encoding/json"
	"testing"
)

func TestMCPTransportResolution(t *testing.T) {
	cases := []struct {
		name string
		s    MCPServer
		want string
	}{
		{"explicit stdio", MCPServer{Name: "a", URL: "npx foo", Transport: "stdio"}, MCPTransportStdio},
		{"explicit http", MCPServer{Name: "b", URL: "npx foo", Transport: "http"}, MCPTransportHTTP},
		{"explicit https alias", MCPServer{Name: "c", URL: "x", Transport: "https"}, MCPTransportHTTP},
		{"explicit streamable-http", MCPServer{Name: "d", URL: "x", Transport: "streamable-http"}, MCPTransportHTTP},
		{"explicit sse", MCPServer{Name: "e", URL: "http://127.0.0.1:1/sse", Transport: "sse"}, MCPTransportSSE},
		{"infer http url", MCPServer{Name: "f", URL: "http://127.0.0.1:60711/mcp"}, MCPTransportHTTP},
		{"infer https url", MCPServer{Name: "g", URL: "https://example.com/mcp"}, MCPTransportHTTP},
		{"infer sse scheme", MCPServer{Name: "h", URL: "sse://127.0.0.1:60711/events"}, MCPTransportSSE},
		{"infer sse path", MCPServer{Name: "i", URL: "http://127.0.0.1:60711/sse"}, MCPTransportSSE},
		{"infer stdio command", MCPServer{Name: "j", URL: "npx -y @modelcontextprotocol/server-memory"}, MCPTransportStdio},
		{"infer stdio abs path", MCPServer{Name: "k", URL: `C:\tools\mcp-server.exe --stdio`}, MCPTransportStdio},
		{"unknown explicit", MCPServer{Name: "l", URL: "x", Transport: "websocket"}, "websocket"},
	}
	for _, c := range cases {
		if got := MCPServerResolvedTransport(c.s); got != c.want {
			t.Errorf("%s: transport=%q, want %q", c.name, got, c.want)
		}
	}
}

func TestFilterMCPServersForSandbox(t *testing.T) {
	servers := []MCPServer{
		{Name: "stdio-ok", URL: "npx -y @scope/mcp", Transport: "stdio"},
		{Name: "http-bad", URL: "http://127.0.0.1:60711/mcp", Transport: "http"},
		{Name: "sse-bad", URL: "http://127.0.0.1:60711/sse"},
		{Name: "infer-stdio", URL: `C:\tools\mcp.exe`},
	}
	sandbox := FilterMCPServersForSandbox(servers, true)
	if len(sandbox.Allowed) != 2 {
		t.Fatalf("sandbox allowed=%+v, want 2 stdio", sandbox.Allowed)
	}
	for _, a := range sandbox.Allowed {
		if MCPServerResolvedTransport(a) != MCPTransportStdio {
			t.Fatalf("non-stdio allowed in sandbox: %+v", a)
		}
	}
	if len(sandbox.Rejected) != 2 {
		t.Fatalf("sandbox rejected=%+v, want 2", sandbox.Rejected)
	}
	reasons := map[string]string{}
	for _, r := range sandbox.Rejected {
		reasons[r.Name] = r.Reason
	}
	if reasons["http-bad"] != MCPRejectReasonHTTPDisabled {
		t.Fatalf("http-bad reason=%q, want %s", reasons["http-bad"], MCPRejectReasonHTTPDisabled)
	}
	if reasons["sse-bad"] != MCPRejectReasonSSEDisabled {
		t.Fatalf("sse-bad reason=%q, want %s", reasons["sse-bad"], MCPRejectReasonSSEDisabled)
	}

	// 非沙箱模式保持现状：全部放行、不产生 rejected。
	nonSandbox := FilterMCPServersForSandbox(servers, false)
	if len(nonSandbox.Allowed) != len(servers) || len(nonSandbox.Rejected) != 0 {
		t.Fatalf("non-sandbox filter changed behavior: %+v", nonSandbox)
	}

	// 出口映射按传输各归其位：stdio→Stdio、http→Http、sse→Sse（N22 补验修正：
	// 历史曾全部塞成 Stdio、command=URL，agent 侧 spawn URL 必失败）。
	acpServers := toACPMcpServers(nonSandbox.Allowed, false)
	if len(acpServers) != len(servers) {
		t.Fatalf("toACPMcpServers=%d, want %d", len(acpServers), len(servers))
	}
	for i, s := range acpServers {
		name := nonSandbox.Allowed[i].Name
		switch MCPServerResolvedTransport(nonSandbox.Allowed[i]) {
		case MCPTransportHTTP:
			if s.Http == nil || s.Http.Name != name {
				t.Fatalf("http must map to Http variant: %+v", s)
			}
		case MCPTransportSSE:
			if s.Sse == nil || s.Sse.Name != name {
				t.Fatalf("sse must map to Sse variant: %+v", s)
			}
		default:
			if s.Stdio == nil || s.Stdio.Name != name {
				t.Fatalf("stdio must map to Stdio variant: %+v", s)
			}
		}
	}

	cap := SandboxMCPPolicyCapability()
	if len(cap.SandboxAllowedTransports) != 1 || cap.SandboxAllowedTransports[0] != MCPTransportStdio {
		t.Fatalf("capability allowed=%v, want [stdio]", cap.SandboxAllowedTransports)
	}
	if cap.DefaultToolAccess != "manual_l2" || len(cap.ReadonlyAllowlistDefault) != 0 {
		t.Fatalf("capability=%+v, want manual_l2 + empty readonly default", cap)
	}
}

func TestACPAgentNewSession_MCPFilterByMode(t *testing.T) {
	dir := t.TempDir()
	servers := []MCPServer{
		{Name: "stdio", URL: "npx -y @scope/mcp"},
		{Name: "http", URL: "http://127.0.0.1:60711/mcp"},
		{Name: "sse", URL: "http://127.0.0.1:60711/sse"},
	}
	// 沙箱：http/sse 被过滤并记录原因；NewSession 随后因死 spawn 命令失败，但过滤已落定。
	a := NewACPAgent(deadAgentCfg(), nil)
	_, _ = a.NewSession(t.Context(), SessionConfig{
		Cwd: dir, Sandbox: true, SandboxEnv: []string{"SystemRoot=C:\\Windows"}, MCP: servers,
	})
	f := a.LastMCPFilter()
	if !f.Sandbox || len(f.Allowed) != 1 || f.Allowed[0].Name != "stdio" || len(f.Rejected) != 2 {
		t.Fatalf("sandbox MCP filter=%+v, want stdio allowed + http/sse rejected", f)
	}
	seen := map[string]string{}
	for _, r := range f.Rejected {
		seen[r.Transport] = r.Reason
	}
	if seen[MCPTransportHTTP] != MCPRejectReasonHTTPDisabled || seen[MCPTransportSSE] != MCPRejectReasonSSEDisabled {
		t.Fatalf("rejected reasons=%v", seen)
	}

	// 非沙箱：保持现状（全部保留、无 rejected）。
	b := NewACPAgent(deadAgentCfg(), nil)
	_, _ = b.NewSession(t.Context(), SessionConfig{Cwd: dir, MCP: servers})
	fb := b.LastMCPFilter()
	if fb.Sandbox || len(fb.Allowed) != 3 || len(fb.Rejected) != 0 {
		t.Fatalf("non-sandbox MCP filter changed: %+v", fb)
	}
}

func TestToolIdentityPreservesMCPServerAndTool(t *testing.T) {
	id := ParseToolIdentity("mcp__agentmemory__memory_recall")
	if !id.IsMCP || id.Server != "agentmemory" || id.Tool != "memory_recall" || id.Recipe != "memory_recall" {
		t.Fatalf("identity=%+v", id)
	}
	// 兼容既有 ToolRecipe 口径（末段工具名）。
	if got := ToolRecipe("mcp__agentmemory__memory_recall"); got != "memory_recall" {
		t.Fatalf("ToolRecipe=%q", got)
	}
	if got := ParseToolIdentity("MCP__AgentMemory__Memory_Save"); got.Server != "agentmemory" || got.Tool != "memory_save" {
		t.Fatalf("case-insensitive identity=%+v", got)
	}
	if got := ParseToolIdentity("memory_recall"); got.IsMCP || got.Recipe != "memory_recall" {
		t.Fatalf("bare identity=%+v", got)
	}

	raw := json.RawMessage(`{"toolName":"mcp__srv__write_file","file_path":"D:/work/a.txt"}`)
	rid := ParseToolIdentityFromRawInput(raw)
	if !rid.IsMCP || rid.Server != "srv" || rid.Tool != "write_file" {
		t.Fatalf("raw identity=%+v", rid)
	}
	resolved, ok := ResolveMCPToolIdentity("CallMcpTool", raw)
	if !ok || resolved.Server != "srv" || resolved.Tool != "write_file" {
		t.Fatalf("resolved=%+v ok=%v", resolved, ok)
	}
	if got := MCPToolTargetFromRawInput(raw); got != "D:/work/a.txt" {
		t.Fatalf("target=%q", got)
	}
	nested := json.RawMessage(`{"arguments":{"path":"D:/work/nested.txt"}}`)
	if got := MCPToolTargetFromRawInput(nested); got != "D:/work/nested.txt" {
		t.Fatalf("nested target=%q", got)
	}
	// 从 server+tool 原始字段解析。
	srvRaw := json.RawMessage(`{"server":"s2","tool":"read_only","path":"x.txt"}`)
	if sid, ok := ResolveMCPToolIdentity("", srvRaw); !ok || sid.Server != "s2" || sid.Tool != "read_only" {
		t.Fatalf("server/tool raw=%+v ok=%v", sid, ok)
	}
}

func TestMCPToolNotReadonlyInClassifier(t *testing.T) {
	// 末段名字命中 definition（原本非 shell 只读白名单）也不能把 MCP 工具判只读。
	if kind, ok := NonCommandToolKind("mcp__lsp__definition", []byte(`{"query":"x"}`)); ok || kind != "" {
		t.Fatalf("MCP tool classified readonly: kind=%q ok=%v", kind, ok)
	}
	// dsh 报 read 的 MCP 工具也被纠回 other(L2 人工)。
	got := ApplyToolKindFix(PermissionRequest{
		ReqID: "r", ToolTitle: "mcp__srv__read", ToolKind: "read",
		RawInput: json.RawMessage(`{"path":"a.txt"}`),
	}, "dsh")
	if got.ToolKind != "other" {
		t.Fatalf("MCP tool kind=%q, want other (L2 manual)", got.ToolKind)
	}
}

// TestMCPServersACPMappingAndFilter · AC-14.3 / AC-17.1：
// 注册表 server 的 command/args/env（含 OriginIdentity 透传）经 toACPMcpServers
// 映射为 ACP stdio 配置；沙箱模式仅放行 stdio 并记录 http/sse 原因码，非沙箱全量放行。
func TestMCPServersACPMappingAndFilter(t *testing.T) {
	servers := []MCPServer{
		{
			Name: "sta-stocks", Transport: "stdio", Command: "sta-mcp", Args: []string{"serve", "--stdio"},
			Env: map[string]string{"PIEQI_OWNER_IDENTITY": "ou_alice", "STA_TOKEN": "secret"},
		},
		{Name: "web-docs", Transport: "http", URL: "http://127.0.0.1:60711/mcp"},
		{Name: "sse-docs", Transport: "sse", URL: "http://127.0.0.1:60711/sse"},
	}
	acpServers := toACPMcpServers(servers, false)
	if len(acpServers) != 3 {
		t.Fatalf("toACPMcpServers=%d, want 3", len(acpServers))
	}
	stdio := acpServers[0].Stdio
	if stdio == nil {
		t.Fatalf("first server should map to stdio: %+v", acpServers[0])
	}
	if stdio.Name != "sta-stocks" || stdio.Command != "sta-mcp" || len(stdio.Args) != 2 || stdio.Args[0] != "serve" {
		t.Fatalf("stdio mapping command/args wrong: %+v", stdio)
	}
	env := map[string]string{}
	for _, e := range stdio.Env {
		env[e.Name] = e.Value
	}
	if env["PIEQI_OWNER_IDENTITY"] != "ou_alice" || env["STA_TOKEN"] != "secret" {
		t.Fatalf("stdio env mapping wrong: %+v", stdio.Env)
	}
	// 非沙箱：http/sse 走 ACP 标准 type+url 变体（历史曾全部塞成 Stdio、command=URL，
	// agent 把 URL 当可执行文件 spawn 必失败；N22 补验后修正）。stdio 带 alwaysLoad
	// 让 agent 立即装载并原生索引工具。
	if stdio.Meta["alwaysLoad"] != true {
		t.Fatalf("stdio must carry _meta.alwaysLoad=true: %+v", stdio.Meta)
	}
	if acpServers[1].Http == nil || acpServers[1].Http.Name != "web-docs" || acpServers[1].Http.Url != "http://127.0.0.1:60711/mcp" {
		t.Fatalf("http must map to Http variant with url: %+v", acpServers[1])
	}
	if acpServers[2].Sse == nil || acpServers[2].Sse.Name != "sse-docs" || acpServers[2].Sse.Url != "http://127.0.0.1:60711/sse" {
		t.Fatalf("sse must map to Sse variant with url: %+v", acpServers[2])
	}

	// 沙箱过滤：仅 stdio 放行，http/sse 记录原因码；任务不因此失败（过滤返回结果而非错误）。
	filtered := FilterMCPServersForSandbox(servers, true)
	if len(filtered.Allowed) != 1 || filtered.Allowed[0].Name != "sta-stocks" {
		t.Fatalf("sandbox allowed=%+v, want only stdio", filtered.Allowed)
	}
	reasons := map[string]string{}
	for _, rj := range filtered.Rejected {
		reasons[rj.Name] = rj.Reason
	}
	if reasons["web-docs"] != MCPRejectReasonHTTPDisabled || reasons["sse-docs"] != MCPRejectReasonSSEDisabled {
		t.Fatalf("sandbox rejected reasons=%v", reasons)
	}
	// 非沙箱：全量放行。
	all := FilterMCPServersForSandbox(servers, false)
	if len(all.Allowed) != 3 || len(all.Rejected) != 0 {
		t.Fatalf("non-sandbox filter=%+v, want all allowed", all)
	}
}
