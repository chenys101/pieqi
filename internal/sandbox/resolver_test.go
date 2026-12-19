package sandbox

import (
	"encoding/json"
	"strings"
	"testing"

	"pieqi/internal/agent"
)

func rawReq(title, kind, raw string) agent.PermissionRequest {
	return agent.PermissionRequest{
		ReqID: "r1", ToolTitle: title, ToolKind: kind,
		RawInput: json.RawMessage(raw),
	}
}

// TestResolver_UnregisteredToolIsUnclassified 未注册工具构造性 Unclassified（默认人工）。
func TestResolver_UnregisteredToolIsUnclassified(t *testing.T) {
	r := NewResolver()
	req := rawReq("brand_new_tool", "edit", `{"x":1}`)
	res := r.Resolve(req, "claude")
	if res.State != Unclassified {
		t.Fatalf("state=%q, want Unclassified", res.State)
	}
	if res.ParserVersion == "" {
		t.Fatal("unclassified request must still carry ParserVersion")
	}
	if res.CanonicalOp != "" || len(res.Resources) != 0 {
		t.Fatalf("unclassified must not fabricate op/resources: %+v", res)
	}
	applied := r.Apply(req, "claude")
	if !applied.Unclassified {
		t.Fatal("Apply must set Unclassified=true")
	}
	if applied.ToolKind == "read" || applied.ToolKind == "edit" || applied.ToolKind == "move" {
		t.Fatalf("unclassified kind=%q must be tightened (not auto-approvable)", applied.ToolKind)
	}
	if applied.ParserVersion != UnregisteredParserVersion {
		t.Fatalf("ParserVersion=%q, want %q", applied.ParserVersion, UnregisteredParserVersion)
	}
}

// TestResolver_InvalidJSONNotReadonly 解析失败 ≠ 只读：非法 JSON / 未知路径不得降级为 read。
func TestResolver_InvalidJSONNotReadonly(t *testing.T) {
	r := NewResolver()
	cases := []struct {
		name  string
		req   agent.PermissionRequest
		check func(t *testing.T, applied agent.PermissionRequest, res ResolvedRequest)
	}{
		{
			"shell invalid JSON",
			rawReq("Bash", "execute", `not json`),
			func(t *testing.T, applied agent.PermissionRequest, res ResolvedRequest) {
				if res.State != Unclassified {
					t.Fatalf("state=%q, want Unclassified", res.State)
				}
				if applied.ToolKind == "read" || applied.ToolKind == "edit" {
					t.Fatalf("invalid JSON downgraded to %q", applied.ToolKind)
				}
			},
		},
		{
			"file read invalid JSON",
			rawReq("Read", "read", `not json`),
			func(t *testing.T, applied agent.PermissionRequest, res ResolvedRequest) {
				if res.State != Unclassified {
					t.Fatalf("state=%q, want Unclassified", res.State)
				}
				if applied.ToolKind == "read" {
					t.Fatal("invalid JSON Read must not remain read")
				}
			},
		},
		{
			"file read unknown path key",
			rawReq("Read", "read", `{"unknown_field":"x"}`),
			func(t *testing.T, applied agent.PermissionRequest, res ResolvedRequest) {
				if res.State != Unclassified {
					t.Fatalf("state=%q, want Unclassified", res.State)
				}
				if applied.ToolKind == "read" {
					t.Fatal("unknown path Read must not remain read")
				}
			},
		},
		{
			"file read path wrong type",
			rawReq("Read", "read", `{"file_path":123}`),
			func(t *testing.T, applied agent.PermissionRequest, res ResolvedRequest) {
				if res.State != Unclassified {
					t.Fatalf("state=%q, want Unclassified", res.State)
				}
				if applied.ToolKind == "read" {
					t.Fatal("bad path type Read must not remain read")
				}
			},
		},
		{
			"shell empty command",
			rawReq("Bash", "execute", `{"command":"   "}`),
			func(t *testing.T, applied agent.PermissionRequest, res ResolvedRequest) {
				if res.State != Unclassified {
					t.Fatalf("state=%q, want Unclassified", res.State)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := r.Resolve(tc.req, "claude")
			applied := r.Apply(tc.req, "claude")
			tc.check(t, applied, res)
		})
	}
}

// TestResolver_ShellEncodedAndIndirectNotReadonly 编码命令 / iex / 调用运算符 / 批处理解释器不判只读。
func TestResolver_ShellEncodedAndIndirectNotReadonly(t *testing.T) {
	r := NewResolver()
	cmds := []string{
		`pwsh -EncodedCommand SQBFAFgA`,
		`powershell -EncodedCommand SQBFAFgA`,
		`iex (Get-Content x.txt)`,
		`Invoke-Expression 'Get-Content x.txt'`,
		`& 'C:\tmp\evil.exe'`,
		`& git status`,
		`cmd /c dir`,
		`cmd.exe /c type a.txt`,
	}
	for _, cmd := range cmds {
		t.Run(cmd, func(t *testing.T) {
			req := rawReq("Bash", "execute", `{"command":`+mustJSON(cmd)+`}`)
			res := r.Resolve(req, "claude")
			if res.State != Classified {
				t.Fatalf("state=%q reason=%q, want Classified", res.State, res.Reason)
			}
			if res.ToolKind == "read" || res.ToolKind == "edit" || res.ToolKind == "move" {
				t.Fatalf("command %q downgraded to %q, want execute/manual", cmd, res.ToolKind)
			}
			if res.CanonicalOp != OpShellExec {
				t.Fatalf("CanonicalOp=%q, want %q", res.CanonicalOp, OpShellExec)
			}
		})
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestResolver_ExpansionReparseFromRawInput 扩权/重试一律从 RawInput 重新规范化，不信任旧字段/agent 回报路径。
func TestResolver_ExpansionReparseFromRawInput(t *testing.T) {
	r := NewResolver()
	req := rawReq("Bash", "execute", `{"command":"git status --short"}`)
	first := r.Resolve(req, "claude")
	if first.State != Classified || first.CanonicalOp != OpShellExec {
		t.Fatalf("first=%+v", first)
	}
	if len(first.Resources) == 0 || first.Resources[0] != "git status --short" {
		t.Fatalf("resources=%v, want command from RawInput", first.Resources)
	}
	// 模拟 agent 回报/旧状态被污染：路径与操作都不是 RawInput 推导出来的。
	req.CanonicalOp = OpFSRead
	req.Resources = []string{"D:/trusted/fake.txt"}
	req.ParserVersion = "bogus"
	req.Unclassified = true
	again := r.Reparse(req, "claude")
	if again.CanonicalOp != OpShellExec {
		t.Fatalf("reparse CanonicalOp=%q, want %q", again.CanonicalOp, OpShellExec)
	}
	if len(again.Resources) != 1 || again.Resources[0] != "git status --short" {
		t.Fatalf("reparse Resources=%v, want fresh from RawInput", again.Resources)
	}
	if again.ParserVersion != ResolverVersion {
		t.Fatalf("reparse ParserVersion=%q, want %q", again.ParserVersion, ResolverVersion)
	}
	if again.State != Classified {
		t.Fatalf("reparse State=%q, want Classified", again.State)
	}

	// 文件工具：RawInput 路径变化后必须重新解析出新路径，不沿用旧 Resources。
	freq := rawReq("Edit", "edit", `{"file_path":"D:/repo/a.txt"}`)
	_ = r.Resolve(freq, "claude")
	freq.RawInput = json.RawMessage(`{"file_path":"D:/repo/b.txt"}`)
	freq.Resources = []string{"D:/repo/a.txt"}
	fres := r.Reparse(freq, "claude")
	if len(fres.Resources) != 1 || fres.Resources[0] != "D:/repo/b.txt" {
		t.Fatalf("file reparse Resources=%v, want D:/repo/b.txt", fres.Resources)
	}
}

// TestResolver_StderrOnlyTriggersReparse stderr 仅触发重解析，不信任其中声称的路径/结论。
func TestResolver_StderrOnlyTriggersReparse(t *testing.T) {
	r := NewResolver()
	req := rawReq("Edit", "edit", `{"file_path":"D:/repo/a.txt"}`)
	res := r.ReparseOnStderr(req, "claude", `permission denied writing D:\evil\pwn.txt; wrote D:/repo/other.txt`)
	if res.State != Classified || res.CanonicalOp != OpFSWrite {
		t.Fatalf("res=%+v", res)
	}
	if len(res.Resources) != 1 || res.Resources[0] != "D:/repo/a.txt" {
		t.Fatalf("Resources=%v, must come from RawInput only (stderr ignored)", res.Resources)
	}
}

// TestResolver_ParserVersionInRequest 请求结构带 RawInput/CanonicalOp/Resources/ParserVersion。
func TestResolver_ParserVersionInRequest(t *testing.T) {
	r := NewResolver()
	cases := []struct {
		name  string
		req   agent.PermissionRequest
		agent string
		op    string
	}{
		{"shell", rawReq("Bash", "execute", `{"command":"ls -la"}`), "claude", OpShellExec},
		{"file", rawReq("Edit", "edit", `{"file_path":"a.go"}`), "claude", OpFSWrite},
		{"git", rawReq("git", "execute", `{"command":"git status"}`), "claude", OpGitExec},
		{"mcp", rawReq("mcp__srv__memory_recall", "other", `{}`), "claude", OpMCPCall},
		{"memory prefix", rawReq("memory_recall", "other", ``), "claude", OpMCPCall},
		{"switch", rawReq("批准计划：x", "switch_mode", ``), "claude", OpModeSwitch},
		{"noncommand", rawReq("lsp", "other", `{"query":"x","file":"a.go"}`), "dsh", OpToolRead},
		{"notebook", rawReq("NotebookEdit", "edit", `{"notebook_path":"a.ipynb"}`), "claude", OpFSWrite},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			applied := r.Apply(tc.req, tc.agent)
			if applied.Unclassified {
				t.Fatalf("unexpected Unclassified: %s", applied.ParserVersion)
			}
			if applied.ParserVersion == "" || applied.ParserVersion == UnregisteredParserVersion {
				t.Fatalf("ParserVersion=%q, want registered parser version", applied.ParserVersion)
			}
			if applied.CanonicalOp != tc.op {
				t.Fatalf("CanonicalOp=%q, want %q", applied.CanonicalOp, tc.op)
			}
			if len(applied.RawInput) != len(tc.req.RawInput) {
				t.Fatalf("RawInput not preserved: %s", string(applied.RawInput))
			}
			if tc.name == "file" || tc.name == "notebook" {
				if len(applied.Resources) == 0 {
					t.Fatal("expected path resource")
				}
			}
		})
	}
}

// TestResolver_RegisteredKindsCoverage 所有已知 ACP ToolKind 都被注册 parser 覆盖（强制注册制）。
func TestResolver_RegisteredKindsCoverage(t *testing.T) {
	r := NewResolver()
	got := r.RegisteredKinds()
	for _, k := range []string{"read", "search", "fetch", "think", "edit", "move", "execute", "delete", "switch_mode", "other"} {
		if !got[k] {
			t.Errorf("tool kind %q has no registered parser", k)
		}
	}
	if _, ok := r.Lookup("brand_new_tool"); ok {
		t.Fatal("unregistered tool must not look up a parser")
	}
	if _, ok := r.Lookup("mcp__srv__tool"); !ok {
		t.Fatal("mcp namespace must resolve to registered parser")
	}
	if !strings.Contains(ResolverVersion, "1") {
		t.Fatal("ResolverVersion sanity")
	}
}
