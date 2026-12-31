package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pieqi/internal/config"

	acp "github.com/coder/acp-go-sdk"
)

func TestCodeBuddyBacktickCommand(t *testing.T) {
	pos := []struct {
		title string
		want  string
	}{
		{"`ls -la`", "ls -la"},
		{" `cd repo && git status` ", "cd repo && git status"},
		{"`grep -n foo a.go`", "grep -n foo a.go"},
	}
	for _, tc := range pos {
		if got := codeBuddyBacktickCommand(tc.title); got != tc.want {
			t.Errorf("codeBuddyBacktickCommand(%q)=%q, want %q", tc.title, got, tc.want)
		}
	}
	neg := []string{
		"",
		"Bash",
		"`ls -la",
		"ls -la`",
		"``",
		"`` ``",
		"`ls -la…`",
		"`ls -la...`",
		"`ls -la (truncated)`",
		"`ls -la 截断`",
		"`echo `whoami``",
		"`ls\n-la`",
		"`ls; `rm -rf /``",
	}
	for _, title := range neg {
		if got := codeBuddyBacktickCommand(title); got != "" {
			t.Errorf("codeBuddyBacktickCommand(%q)=%q, want empty", title, got)
		}
	}
}

func TestNormalizeCodeBuddyShellPermission(t *testing.T) {
	// 1) 只有反引号 title：合成 RawInput.command，归一 Bash/execute。
	raw, title, kind := normalizeCodeBuddyShellPermission("`cd repo && git status`", nil, "")
	if title != "Bash" || kind != "execute" {
		t.Fatalf("title=%q kind=%q, want Bash/execute", title, kind)
	}
	if got, ok := commandFromRawInputThenAny(raw); !ok || got != "cd repo && git status" {
		t.Fatalf("raw command=%q ok=%v, want cd repo && git status", got, ok)
	}
	// 2) 已有 RawInput.command：保持原命令，归一 Bash/execute。
	raw2, title2, kind2 := normalizeCodeBuddyShellPermission("`ls -la`", json.RawMessage(`{"command":"ls -la","description":"x"}`), "")
	if title2 != "Bash" || kind2 != "execute" {
		t.Fatalf("title=%q kind=%q, want Bash/execute", title2, kind2)
	}
	if got, _ := commandFromRawInputThenAny(raw2); got != "ls -la" {
		t.Fatalf("raw command=%q, want ls -la", got)
	}
	// 3) 截断 title 且无 RawInput：不合成、不改写（保守）。
	raw3, title3, kind3 := normalizeCodeBuddyShellPermission("`ls -la…`", nil, "")
	if len(raw3) != 0 || title3 != "`ls -la…`" || kind3 != "" {
		t.Fatalf("truncated title must stay conservative: raw=%q title=%q kind=%q", string(raw3), title3, kind3)
	}
	// 4) 截断 title 但有 RawInput：可回填命令但 title 不替换（Resolver 仍无法按名分类 → 保守）。
	raw4, title4, kind4 := normalizeCodeBuddyShellPermission("`ls -la…`", json.RawMessage(`{"command":"ls -la"}`), "")
	if len(raw4) == 0 || title4 != "`ls -la…`" || kind4 != "execute" {
		t.Fatalf("truncated title with raw: raw=%q title=%q kind=%q", string(raw4), title4, kind4)
	}
}

func codeBuddyPermOptions() []acp.PermissionOption {
	return []acp.PermissionOption{
		{OptionId: "opt-allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
		{OptionId: "opt-deny", Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce},
	}
}

// requestCodeBuddyPermission 跑一次 CodeBuddy RequestPermission，返回回调收到的请求并自动批准。
func requestCodeBuddyPermission(t *testing.T, setup func(*ACPAgent), tc acp.ToolCallUpdate) PermissionRequest {
	t.Helper()
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	if setup != nil {
		setup(a)
	}
	got := make(chan PermissionRequest, 1)
	a.OnPermissionRequest(func(r PermissionRequest) { got <- r })
	done := make(chan error, 1)
	go func() {
		_, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
			SessionId: "sess-cb",
			ToolCall:  tc,
			Options:   codeBuddyPermOptions(),
		})
		done <- err
	}()
	select {
	case r := <-got:
		_ = a.Approve(context.Background(), r.ReqID, "opt-allow")
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting RequestPermission return")
		}
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting permission callback")
		return PermissionRequest{}
	}
}

// TestRequestPermission_CodeBuddyRawInputBackfill 复现真实形态：请求自带空 RawInput `{}`、
// 无 title/kind；tool_call 备忘录有命令。回填后应带 RawInput.command、Bash/execute → 只读降级。
func TestRequestPermission_CodeBuddyRawInputBackfill(t *testing.T) {
	r := requestCodeBuddyPermission(t, func(a *ACPAgent) {
		a.rememberToolInput("tc-cb-1", "`cd repo && git status`", json.RawMessage(`{"command":"cd repo && git status"}`))
	}, acp.ToolCallUpdate{
		ToolCallId: "tc-cb-1",
		RawInput:   map[string]any{},
	})
	if got, ok := commandFromRawInputThenAny(r.RawInput); !ok || got != "cd repo && git status" {
		t.Fatalf("RawInput command=%q ok=%v, want backfilled", got, ok)
	}
	if r.ToolTitle != "Bash" {
		t.Fatalf("ToolTitle=%q, want Bash", r.ToolTitle)
	}
	if r.ToolKind != "read" {
		t.Fatalf("ToolKind=%q, want read (readonly downgraded)", r.ToolKind)
	}
}

// TestRequestPermission_CodeBuddyBacktickTitleFallback 备忘录只有反引号 title、无 RawInput 时，
// 从完整包裹的 title 还原命令。
func TestRequestPermission_CodeBuddyBacktickTitleFallback(t *testing.T) {
	r := requestCodeBuddyPermission(t, func(a *ACPAgent) {
		a.rememberToolInput("tc-cb-2", "`ls -la && grep -n foo a.go`", nil)
	}, acp.ToolCallUpdate{ToolCallId: "tc-cb-2"})
	if got, ok := commandFromRawInputThenAny(r.RawInput); !ok || got != "ls -la && grep -n foo a.go" {
		t.Fatalf("RawInput command=%q ok=%v, want derived from title", got, ok)
	}
	if r.ToolKind != "read" {
		t.Fatalf("ToolKind=%q, want read", r.ToolKind)
	}
}

// TestRequestPermission_CodeBuddyTruncatedTitleStaysConservative 截断 title 不得被当成命令：
// 不合成 RawInput、不降级（保持保守人工审）。
func TestRequestPermission_CodeBuddyTruncatedTitleStaysConservative(t *testing.T) {
	r := requestCodeBuddyPermission(t, func(a *ACPAgent) {
		a.rememberToolInput("tc-cb-3", "`ls -la && git status…`", nil)
	}, acp.ToolCallUpdate{ToolCallId: "tc-cb-3"})
	if len(r.RawInput) != 0 {
		t.Fatalf("truncated title must not synthesize RawInput: %s", string(r.RawInput))
	}
	if r.ToolKind == "read" || r.ToolKind == "edit" {
		t.Fatalf("truncated title must not downgrade: kind=%q", r.ToolKind)
	}
}

func TestDowngradeReadonlyPermission_CodeBuddyShellMatrix(t *testing.T) {
	positive := []string{
		"cd /repo && git status",
		"grep -n foo a.go",
		"ls -la",
		"sed -n '1,20p' a.go",
	}
	for _, cmd := range positive {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		req := PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: raw}
		got := DowngradeReadonlyPermission(req)
		if got.ToolKind != "read" && got.ToolKind != "edit" {
			t.Errorf("cmd=%q kind=%q, want read/edit", cmd, got.ToolKind)
		}
	}
	negative := []string{
		"sed -i 's/a/b/' a.go",
		"echo hi > a.txt",
		"echo $(pwd)",
		"rm -rf tmp",
		"ls && rm -rf tmp",
	}
	for _, cmd := range negative {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		req := PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: raw}
		got := DowngradeReadonlyPermission(req)
		if got.ToolKind != "execute" {
			t.Errorf("cmd=%q kind=%q, want execute (manual)", cmd, got.ToolKind)
		}
	}
	// 截断 title 不经 normalize 时没有 RawInput，直接降级必须保持保守。
	req := PermissionRequest{ToolTitle: "`ls -la…`", ToolKind: "execute"}
	if got := DowngradeReadonlyPermission(req); got.ToolKind != "execute" {
		t.Fatalf("no RawInput must not downgrade: kind=%q", got.ToolKind)
	}
	if !strings.Contains(string(req.ToolTitle), "…") {
		t.Fatal("test fixture expected truncation marker")
	}
}
