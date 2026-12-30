package sandbox

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func TestResolver_MCPToolsDefaultNonReadonly(t *testing.T) {
	r := NewResolver()
	cases := []agent.PermissionRequest{
		rawReq("mcp__srv__read", "read", `{"file_path":"a.txt"}`),
		rawReq("mcp__srv__memory_recall", "other", `{}`),
		rawReq("memory_recall", "other", ``),
		rawReq("CallMcpTool", "other", `{"toolName":"mcp__srv__definition","query":"x"}`),
	}
	for _, req := range cases {
		res := r.Resolve(req, "dsh")
		applied := r.Apply(req, "dsh")
		if res.CanonicalOp != OpMCPCall {
			t.Fatalf("%q op=%q, want %q", req.ToolTitle, res.CanonicalOp, OpMCPCall)
		}
		if res.ToolKind != "other" || applied.ToolKind != "other" {
			t.Errorf("%q kind res=%q applied=%q, want other (L2 manual; MCP never readonly by default)",
				req.ToolTitle, res.ToolKind, applied.ToolKind)
		}
		if applied.Unclassified {
			t.Errorf("%q unexpectedly Unclassified", req.ToolTitle)
		}
	}
}

func TestResolver_MCPReadonlyAllowlistExplicitOnly(t *testing.T) {
	r := NewResolver()
	// 默认空；裸工具名不能声明只读。
	r.SetMCPReadonlyToolAllowlist([]string{"memory_recall", "not a key"})
	if got := r.MCPReadonlyToolAllowlist(); len(got) != 0 {
		t.Fatalf("bare/invalid entries must be ignored, got %v", got)
	}
	// 显式 server+tool 声明后仅该工具可读。
	r.SetMCPReadonlyToolAllowlist([]string{"mcp__srv__read_only"})
	got := r.MCPReadonlyToolAllowlist()
	if len(got) != 1 || got[0] != "mcp__srv__read_only" {
		t.Fatalf("allowlist=%v", got)
	}
	req := rawReq("mcp__srv__read_only", "other", `{"file_path":"a.txt"}`)
	applied := r.Apply(req, "dsh")
	if applied.ToolKind != "read" || applied.CanonicalOp != OpMCPCall {
		t.Fatalf("explicit allowlist tool kind=%q op=%q, want read/%s", applied.ToolKind, applied.CanonicalOp, OpMCPCall)
	}
	// 同工具名不同 server 不得被放行。
	other := r.Apply(rawReq("mcp__other__read_only", "other", `{}`), "dsh")
	if other.ToolKind != "other" {
		t.Fatalf("other server kind=%q, want other", other.ToolKind)
	}
	// 清空白名单恢复默认非只读。
	r.SetMCPReadonlyToolAllowlist(nil)
	if again := r.Apply(req, "dsh"); again.ToolKind != "other" {
		t.Fatalf("after clear kind=%q, want other", again.ToolKind)
	}
}

func TestResolver_MCPResourcesPreserveServerToolAndTarget(t *testing.T) {
	r := NewResolver()
	req := agent.PermissionRequest{
		ReqID: "r", ToolTitle: "mcp__agentmemory__memory_save", ToolKind: "other",
		RawInput: json.RawMessage(`{"toolName":"mcp__agentmemory__memory_save","file_path":"D:/work/a.txt"}`),
	}
	res := r.Resolve(req, "claude")
	if res.State != Classified || res.CanonicalOp != OpMCPCall {
		t.Fatalf("res=%+v", res)
	}
	joined := strings.Join(res.Resources, "|")
	for _, want := range []string{"mcp__agentmemory__memory_save", "agentmemory", "memory_save", "D:/work/a.txt"} {
		if !strings.Contains(joined, want) {
			t.Errorf("Resources=%v missing %q", res.Resources, want)
		}
	}
}

func TestMCPStdioPathSpecsAndDiscovery(t *testing.T) {
	base := t.TempDir()
	absExe := filepath.Join(base, "mcp-server.exe")
	if err := os.WriteFile(absExe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	npxFile := filepath.Join(base, "npx")
	if err := os.WriteFile(npxFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	servers := []agent.MCPServer{
		{Name: "abs", URL: `"` + absExe + `" --stdio`, Transport: "stdio"},
		{Name: "npx", URL: "npx -y @scope/mcp", Transport: "stdio"},
		{Name: "http", URL: "http://127.0.0.1:60711/mcp", Transport: "http"},
		{Name: "sse", URL: "http://127.0.0.1:60711/sse"},
	}
	specs := MCPStdioPathSpecs(servers)
	if len(specs) != 2 {
		t.Fatalf("specs=%+v, want 2 stdio read specs (http/sse excluded)", specs)
	}
	byKey := map[string]PathSpec{}
	for _, sp := range specs {
		byKey[sp.Key] = sp
		if sp.Mode != "r" {
			t.Errorf("mcp spec %+v mode=%q, want read-only r", sp, sp.Mode)
		}
	}
	if byKey["mcp_server_abs"].From != "path" || byKey["mcp_server_abs"].KeyName != absExe {
		t.Fatalf("abs spec=%+v", byKey["mcp_server_abs"])
	}
	if byKey["mcp_server_npx"].From != "which" || byKey["mcp_server_npx"].Name != "npx" {
		t.Fatalf("npx spec=%+v", byKey["mcp_server_npx"])
	}
	// 默认清单 + MCP 读清单可一起发现（仅探测/计划，不做任何真实授权）。
	allSpecs := DefaultPathSpecsWithMCP(servers)
	if len(allSpecs) != len(DefaultPathSpecs())+2 {
		t.Fatalf("allSpecs=%d, want default+2", len(allSpecs))
	}
	prober := &fakePathProber{which: map[string]string{"npx": npxFile}}
	snap := DiscoverPaths(context.Background(), specs, nil, prober)
	if len(snap.Entries) != 2 {
		t.Fatalf("entries=%+v", snap.Entries)
	}
	for _, e := range snap.Entries {
		if !e.Exists || e.Status != PathStatusOK || e.Mode != "r" {
			t.Errorf("entry=%+v, want exists ok read", e)
		}
	}
}

// TestMCPReadonlyTaskScopedAllowlist · AC-16.1 / AC-16.2 / AC-16.3：
// 任务级 allowlist 由绑定 server 的只读工具生成（不修改全局配置/不影响其他 bot）；
// 写工具与未知 MCP 工具不进白名单，保持 other（默认 L2 人工）。
func TestMCPReadonlyTaskScopedAllowlist(t *testing.T) {
	servers := []model.MCPServer{
		{
			ID: "mcp_sta", Name: "sta-stocks", Transport: "stdio", Enabled: true,
			ReadonlyTools: []string{"query_holdings", "get_quote", "group_create"},
			Tools: []model.MCPTool{
				{Name: "query_holdings", Description: "持仓", Readonly: true},
				{Name: "get_quote", Description: "行情", Readonly: true},
				{Name: "group_create", Description: "新建分组", Readonly: false},
				{Name: "group_promote", Description: "置顶分组", Readonly: false},
				{Name: "import_blk", Description: "导入板块", Readonly: false},
			},
		},
		{
			ID: "mcp_fs", Name: "files-ops", Transport: "stdio", Enabled: true,
			ReadonlyTools: []string{"write_file"}, // 写工具即使被误列也不得进只读
			Tools:         []model.MCPTool{{Name: "write_file", Readonly: false}},
		},
		{
			ID: "mcp_off", Name: "disabled-srv", Transport: "stdio", Enabled: false,
			ReadonlyTools: []string{"read"},
		},
	}
	allowlist, sources := MCPTaskAllowlist(servers)
	want := []string{"mcp__sta-stocks__get_quote", "mcp__sta-stocks__query_holdings"}
	if len(allowlist) != len(want) {
		t.Fatalf("task allowlist=%v, want %v", allowlist, want)
	}
	for i := range want {
		if allowlist[i] != want[i] {
			t.Fatalf("allowlist[%d]=%q, want %q", i, allowlist[i], want[i])
		}
		if sources[want[i]] != "server:sta-stocks" {
			t.Fatalf("source[%s]=%q, want server:sta-stocks", want[i], sources[want[i]])
		}
	}

	// 全局默认 resolver 未变（不修改 sandbox.mcp_readonly_tools / 不影响其他 bot）。
	globalBefore := DefaultResolver().MCPReadonlyToolAllowlist()
	taskResolver := DefaultResolver().WithMCPReadonlyTools(allowlist)
	globalAfter := DefaultResolver().MCPReadonlyToolAllowlist()
	if len(globalBefore) != len(globalAfter) {
		t.Fatalf("global allowlist changed: %v -> %v", globalBefore, globalAfter)
	}
	for i := range globalBefore {
		if globalBefore[i] != globalAfter[i] {
			t.Fatalf("global allowlist changed: %v -> %v", globalBefore, globalAfter)
		}
	}

	// 只读工具（InLease 免审直跑的前提）：ToolKind=read、op=mcp.call。
	for _, tool := range []string{"mcp__sta-stocks__query_holdings", "mcp__sta-stocks__get_quote"} {
		res := taskResolver.Apply(agent.PermissionRequest{
			ReqID: "r", ToolTitle: tool, ToolKind: "other", RawInput: json.RawMessage(`{"account":"A"}`),
		}, "dsh")
		if res.ToolKind != "read" || res.CanonicalOp != OpMCPCall {
			t.Fatalf("%s kind=%q op=%q, want read/mcp.call", tool, res.ToolKind, res.CanonicalOp)
		}
	}
	// 写操作工具 / 未知 MCP 工具 / 其他 server 工具 / 被禁用 server：都不是只读。
	for _, tool := range []string{
		"mcp__sta-stocks__group_create",
		"mcp__sta-stocks__group_promote",
		"mcp__sta-stocks__import_blk",
		"mcp__sta-stocks__delete_unknown",
		"mcp__files-ops__write_file",
		"mcp__other__query_holdings",
		"mcp__disabled-srv__read",
	} {
		res := taskResolver.Apply(agent.PermissionRequest{
			ReqID: "r", ToolTitle: tool, ToolKind: "other", RawInput: json.RawMessage(`{}`),
		}, "dsh")
		if res.ToolKind != "other" {
			t.Fatalf("%s kind=%q, want other (default L2 manual)", tool, res.ToolKind)
		}
		if res.Unclassified {
			t.Fatalf("%s unexpectedly Unclassified", tool)
		}
	}
	// 任务级 resolver 只影响自己：另一个 bot 的 resolver 不放行这些只读工具。
	other := DefaultResolver().WithMCPReadonlyTools(nil)
	if got := other.Apply(agent.PermissionRequest{
		ReqID: "r", ToolTitle: "mcp__sta-stocks__query_holdings", ToolKind: "other", RawInput: json.RawMessage(`{}`),
	}, "dsh"); got.ToolKind != "other" {
		t.Fatalf("other bot resolver leaked readonly allowlist: kind=%q", got.ToolKind)
	}
}
