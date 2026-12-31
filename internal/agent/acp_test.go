package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/agent/transport"
	"pieqi/internal/config"

	"github.com/coder/acp-go-sdk"
)

// --- spawn 参数构建 ---

func TestBuildSpawnCommand_ExplicitOverridesDefault(t *testing.T) {
	cfg := config.ACPConfig{
		AgentType:    "claude-code",
		SpawnCommand: []string{"my-agent", "--acp", "--port", "1234"},
	}
	name, args := buildSpawnCommand(cfg)
	if name != "my-agent" {
		t.Fatalf("name=%q want my-agent", name)
	}
	wantArgs := []string{"--acp", "--port", "1234"}
	if len(args) != len(wantArgs) {
		t.Fatalf("args=%v want %v", args, wantArgs)
	}
	for i := range wantArgs {
		if args[i] != wantArgs[i] {
			t.Fatalf("args[%d]=%q want %q", i, args[i], wantArgs[i])
		}
	}
}

func TestDefaultSpawnCommand(t *testing.T) {
	cases := []struct {
		agentType string
		wantName  string
		wantArgs  []string
	}{
		{"claude-code", "npx", []string{"-y", "@agentclientprotocol/claude-agent-acp@latest"}},
		{"", "npx", []string{"-y", "@agentclientprotocol/claude-agent-acp@latest"}}, // 空=claude-code 默认
		{"qodercli", "qodercli", []string{"--acp"}},
		{"codex", "codex", []string{"--acp"}},
		{"dsh", "dsh", []string{"--profile", "acp"}}, // ACP 是 dsh 的一个 profile，不是 --acp 开关
		{"codebuddy", "codebuddy", []string{"--acp"}},
		{"grok", "grok", []string{"--acp"}}, // 兜底：自身 --acp
	}
	for _, c := range cases {
		name, args := defaultSpawnCommand(c.agentType)
		if name != c.wantName {
			t.Errorf("agentType=%q name=%q want %q", c.agentType, name, c.wantName)
			continue
		}
		if len(args) != len(c.wantArgs) {
			t.Errorf("agentType=%q args=%v want %v", c.agentType, args, c.wantArgs)
			continue
		}
		for i := range c.wantArgs {
			if args[i] != c.wantArgs[i] {
				t.Errorf("agentType=%q args[%d]=%q want %q", c.agentType, i, args[i], c.wantArgs[i])
			}
		}
	}
}

// TestBuildSpawnCommand_ResolvesLocalAdapter 验证 claude-code 默认命令会优先解析到
// 已安装的 adapter（项目本地 node_modules），绕开 npx 的 Windows 挂死问题，且结果
// 是绝对路径（无绝对路径依赖 cwd 之外的配置）。环境无关：用临时目录伪造 adapter。
func TestBuildSpawnCommand_ResolvesLocalAdapter(t *testing.T) {
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	tmp := t.TempDir()
	adapter := filepath.Join(tmp, "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js")
	if err := os.MkdirAll(filepath.Dir(adapter), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adapter, []byte("// fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	name, args := buildSpawnCommand(config.ACPConfig{AgentType: "claude-code"})
	if name != "node" {
		t.Fatalf("name=%q want node (resolve adapter, not npx)", name)
	}
	if len(args) != 1 || args[0] != adapter {
		t.Fatalf("args=%v want [%q]", args, adapter)
	}
	if !filepath.IsAbs(args[0]) {
		t.Fatalf("resolved path must be absolute, got %q", args[0])
	}
}

// TestResolveNodeCLI_GlobalCandidate 验证 Windows 全局候选路径形态
// （%APPDATA%\npm\node_modules\...），不依赖全局是否真实安装。
func TestResolveNodeCLI_GlobalCandidate(t *testing.T) {
	oldAppData, had := os.LookupEnv("APPDATA")
	oldWd, _ := os.Getwd()
	defer func() {
		if had {
			os.Setenv("APPDATA", oldAppData)
		} else {
			os.Unsetenv("APPDATA")
		}
		_ = os.Chdir(oldWd)
	}()

	tmp := t.TempDir()
	os.Setenv("APPDATA", tmp)
	os.Chdir(t.TempDir()) // 本地无 node_modules

	for _, agentType := range []string{"claude-code", "dsh", "codebuddy"} {
		entryRel, _, ok := nodeCLIAgent(agentType, mustDefaultSpawnName(t, agentType))
		if !ok {
			t.Fatalf("agentType=%q 应在 node 直启候选里", agentType)
		}
		global := filepath.Join(tmp, "npm", "node_modules", entryRel)
		if err := os.MkdirAll(filepath.Dir(global), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(global, []byte("// fake"), 0644); err != nil {
			t.Fatal(err)
		}
		p, ok := resolveNodeCLI(entryRel)
		if !ok {
			t.Fatalf("agentType=%q 应从全局 node_modules 解析到入口", agentType)
		}
		if p != global {
			t.Fatalf("got %q want %q", p, global)
		}
	}
}

// mustDefaultSpawnName 取某 agent_type 默认命令的可执行名（nodeCLIAgent 判据的输入）。
func mustDefaultSpawnName(t *testing.T, agentType string) string {
	t.Helper()
	name, _ := defaultSpawnCommand(agentType)
	return name
}

// TestBuildSpawnCommand_DshNodeEntry 验证 dsh 在装了 npm 全局包时以 node 直启入口拉起
// （绕开 Windows 的 .cmd shim），且 --profile acp 参数保留；显式写 [dsh,--profile,acp]
// 时同样改写（对应的包是固定的），但显式写了别的命令名就不动。
func TestBuildSpawnCommand_DshNodeEntry(t *testing.T) {
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	tmp := t.TempDir()
	entry := filepath.Join(tmp, "node_modules", "@deepseek-ai", "dsh", "lib", "bin.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("// fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	for _, cfg := range []config.ACPConfig{
		{AgentType: "dsh"},
		{AgentType: "dsh", SpawnCommand: []string{"dsh", "--profile", "acp"}},
	} {
		name, args := buildSpawnCommand(cfg)
		if name != "node" {
			t.Fatalf("cfg=%+v name=%q want node", cfg, name)
		}
		want := []string{entry, "--profile", "acp"}
		if len(args) != len(want) {
			t.Fatalf("cfg=%+v args=%v want %v", cfg, args, want)
		}
		for i := range want {
			if args[i] != want[i] {
				t.Fatalf("cfg=%+v args[%d]=%q want %q", cfg, i, args[i], want[i])
			}
		}
	}

	// 用户显式指向别的可执行文件（含写死路径）时绝不改写。
	name, args := buildSpawnCommand(config.ACPConfig{AgentType: "dsh", SpawnCommand: []string{"/opt/dsh", "--profile", "acp"}})
	if name != "/opt/dsh" || len(args) != 2 {
		t.Fatalf("显式路径被改写: name=%q args=%v", name, args)
	}
}

// TestBuildSpawnCommand_CodebuddyNodeEntry 验证 codebuddy 在装了 npm 全局包时以 node
// 直启入口拉起（绕开 Windows 的 .cmd shim），且 --acp 参数保留；显式写
// [codebuddy,--acp] 时同样改写，但显式写了别的可执行文件就不动。
func TestBuildSpawnCommand_CodebuddyNodeEntry(t *testing.T) {
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	tmp := t.TempDir()
	entry := filepath.Join(tmp, "node_modules", "@tencent-ai", "codebuddy-code", "bin", "codebuddy")
	if err := os.MkdirAll(filepath.Dir(entry), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("// fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	for _, cfg := range []config.ACPConfig{
		{AgentType: "codebuddy"},
		{AgentType: "codebuddy", SpawnCommand: []string{"codebuddy", "--acp"}},
	} {
		name, args := buildSpawnCommand(cfg)
		if name != "node" {
			t.Fatalf("cfg=%+v name=%q want node", cfg, name)
		}
		want := []string{entry, "--acp"}
		if len(args) != len(want) {
			t.Fatalf("cfg=%+v args=%v want %v", cfg, args, want)
		}
		for i := range want {
			if args[i] != want[i] {
				t.Fatalf("cfg=%+v args[%d]=%q want %q", cfg, i, args[i], want[i])
			}
		}
	}

	// 用户显式指向别的可执行文件（含写死路径）时绝不改写。
	name, args := buildSpawnCommand(config.ACPConfig{AgentType: "codebuddy", SpawnCommand: []string{"/opt/codebuddy", "--acp"}})
	if name != "/opt/codebuddy" || len(args) != 1 {
		t.Fatalf("显式路径被改写: name=%q args=%v", name, args)
	}
}

// TestBuildSpawnCommand_ExplicitNpxNotRewritten 守住「不替用户换包」：
// claude-code 的 npx 参数决定装哪个包，显式配置时即使命中 shim 名也不换成全局入口。
func TestBuildSpawnCommand_ExplicitNpxNotRewritten(t *testing.T) {
	old := nodeCLIResolver
	nodeCLIResolver = func(string) (string, bool) { return "/should/not/be/used", true }
	defer func() { nodeCLIResolver = old }()

	name, args := buildSpawnCommand(config.ACPConfig{
		AgentType:    "claude-code",
		SpawnCommand: []string{"npx", "-y", "some-community-fork@next"},
	})
	if name != "npx" || args[0] != "-y" || args[1] != "some-community-fork@next" {
		t.Fatalf("显式 npx 命令被改写: name=%q args=%v", name, args)
	}
}

// --- M1 核心：SessionUpdate → OnContentDelta 回调分发 ---

// TestSessionUpdate_AgentMessageChunkToDelta 验证 M1 端到端出文本的核心逻辑：
// AgentMessageChunk.Content.Text 经 SessionUpdate 回调落到 OnContentDelta（回答正文）。
func TestSessionUpdate_AgentMessageChunkToDelta(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	var got []ContentDelta
	a.OnContentDelta(func(d ContentDelta) { got = append(got, d) })

	ctx := context.Background()
	err := a.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateAgentMessageText("hello "),
	})
	if err != nil {
		t.Fatalf("SessionUpdate: %v", err)
	}
	if err := a.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateAgentMessageText("world"),
	}); err != nil {
		t.Fatalf("SessionUpdate 2: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("got %d deltas, want 2", len(got))
	}
	if got[0].Text != "hello " || got[0].IsThought {
		t.Errorf("delta[0]=%+v want Text=hello IsThought=false", got[0])
	}
	if got[1].Text != "world" || got[1].IsThought {
		t.Errorf("delta[1]=%+v want Text=world IsThought=false", got[1])
	}
	if got[0].SessionID != "sess-1" {
		t.Errorf("delta[0].SessionID=%q want sess-1", got[0].SessionID)
	}
}

// TestSessionUpdate_AgentThoughtChunkToDelta 验证思考过程增量走同一回调（IsThought=true）。
func TestSessionUpdate_AgentThoughtChunkToDelta(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	var got []ContentDelta
	a.OnContentDelta(func(d ContentDelta) { got = append(got, d) })

	err := a.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateAgentThoughtText("reasoning..."),
	})
	if err != nil {
		t.Fatalf("SessionUpdate: %v", err)
	}
	if len(got) != 1 || !got[0].IsThought || got[0].Text != "reasoning..." {
		t.Fatalf("got=%+v want IsThought=true Text=reasoning...", got)
	}
}

// TestSessionUpdate_EmptyTextNoCallback 验证空文本块不触发回调（避免空增量噪声）。
func TestSessionUpdate_EmptyTextNoCallback(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	calls := 0
	a.OnContentDelta(func(d ContentDelta) { calls++ })

	_ = a.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateAgentMessageText(""),
	})
	if calls != 0 {
		t.Fatalf("empty text fired %d callbacks, want 0", calls)
	}
}

// TestSessionUpdate_ToolCallDispatch 验证 ToolCall/ToolCallUpdate 走 OnToolCallUpdate 回调。
func TestSessionUpdate_ToolCallDispatch(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	var got []ToolCallUpdateInfo
	a.OnToolCallUpdate(func(u ToolCallUpdateInfo) { got = append(got, u) })

	ctx := context.Background()
	// 新工具调用开始
	_ = a.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.StartToolCall("tc-1", "Bash: ls -la"),
	})
	// 工具调用状态变更（completed）
	completed := acp.ToolCallStatusCompleted
	_ = a.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateToolCall("tc-1", acp.WithUpdateStatus(completed)),
	})

	if len(got) != 2 {
		t.Fatalf("got %d tool updates, want 2", len(got))
	}
	if !got[0].IsNew || got[0].ToolCallID != "tc-1" || got[0].Title != "Bash: ls -la" {
		t.Errorf("tool[0]=%+v want IsNew ToolCallID=tc-1", got[0])
	}
	if got[1].IsNew || got[1].Status != "completed" {
		t.Errorf("tool[1]=%+v want IsNew=false Status=completed", got[1])
	}
}

// TestSessionUpdate_ToolCallRawInputOutput 验证 ToolCall/ToolCallUpdate 的 RawInput/RawOutput
// 被填充到 ToolCallUpdateInfo（→ EventToolUse.Input / EventToolResult.Result）。
func TestSessionUpdate_ToolCallRawInputOutput(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	var got []ToolCallUpdateInfo
	a.OnToolCallUpdate(func(u ToolCallUpdateInfo) { got = append(got, u) })

	ctx := context.Background()
	// 新工具调用开始：带 RawInput（map）和 RawOutput（map）。
	_ = a.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: "sess-1",
		Update: acp.StartToolCall("tc-1", "Bash: ls -la",
			acp.WithStartRawInput(map[string]any{"command": "ls -la"}),
			acp.WithStartRawOutput(map[string]any{"preview": "init"}),
		),
	})
	// 状态变更（completed）：带 RawOutput（map）。
	completed := acp.ToolCallStatusCompleted
	_ = a.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: "sess-1",
		Update: acp.UpdateToolCall("tc-1",
			acp.WithUpdateStatus(completed),
			acp.WithUpdateRawOutput(map[string]any{"stdout": "total 0"}),
		),
	})

	if len(got) != 2 {
		t.Fatalf("got %d tool updates, want 2", len(got))
	}
	// ToolCall（开始）：RawInput/RawOutput 应为对应 JSON（单键 map，键名升序确定）。
	if !got[0].IsNew {
		t.Errorf("tool[0] IsNew=%v want true", got[0].IsNew)
	}
	if string(got[0].RawInput) != `{"command":"ls -la"}` {
		t.Errorf("tool[0] RawInput=%q want {\"command\":\"ls -la\"}", string(got[0].RawInput))
	}
	if string(got[0].RawOutput) != `{"preview":"init"}` {
		t.Errorf("tool[0] RawOutput=%q want {\"preview\":\"init\"}", string(got[0].RawOutput))
	}
	// ToolCallUpdate（completed）：RawOutput 应为结果 JSON。
	if got[1].IsNew {
		t.Errorf("tool[1] IsNew=%v want false", got[1].IsNew)
	}
	if string(got[1].RawOutput) != `{"stdout":"total 0"}` {
		t.Errorf("tool[1] RawOutput=%q want {\"stdout\":\"total 0\"}", string(got[1].RawOutput))
	}
}

// TestSessionUpdate_ToolCallRawInputString 验证 string 型 RawInput 走"直接转"路径
// （视作已序列化的 JSON，避免 json.Marshal 二次编码加引号）。
func TestSessionUpdate_ToolCallRawInputString(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	var got ToolCallUpdateInfo
	a.OnToolCallUpdate(func(u ToolCallUpdateInfo) { got = u })

	_ = a.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: "sess-1",
		Update: acp.StartToolCall("tc-2", "Bash",
			acp.WithStartRawInput(`{"path":"/tmp/x"}`),
		),
	})
	if string(got.RawInput) != `{"path":"/tmp/x"}` {
		t.Errorf("RawInput=%q want raw JSON {\"path\":\"/tmp/x\"} (no double encoding)", string(got.RawInput))
	}
}

// --- 权限审批（M1 默认放行 + Approve/Deny 投递管线） ---

// TestRequestPermission_AutoApproveNoCallback 无回调时自动放行首个 allow 选项（M1 端到端用）。
func TestRequestPermission_AutoApproveNoCallback(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	// 不注册 OnPermissionRequest → 走自动放行

	title := "Bash: rm -rf /tmp/x"
	resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: "sess-1",
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: "tc-1",
			Title:      &title,
		},
		Options: []acp.PermissionOption{
			{OptionId: "opt-allow", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: "opt-deny", Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce},
		},
	})
	if err != nil {
		t.Fatalf("RequestPermission: %v", err)
	}
	if resp.Outcome.Selected == nil {
		t.Fatal("auto-approve returned Cancelled, want Selected")
	}
	if string(resp.Outcome.Selected.OptionId) != "opt-allow" {
		t.Fatalf("selected=%q want opt-allow", resp.Outcome.Selected.OptionId)
	}
}

// TestRequestPermission_AutoApproveNoAllowIsCancelled 只有 reject、没有 allow 时必须 Cancelled。
// 旧行为曾退而选「首个任意选项」，会在 Cursor 等 agent 上错选成 reject；归一层改为宁可不干。
func TestRequestPermission_AutoApproveNoAllowIsCancelled(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: "sess-1",
		ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-1"},
		Options: []acp.PermissionOption{
			{OptionId: "opt-only", Name: "Only", Kind: acp.PermissionOptionKindRejectOnce},
		},
	})
	if err != nil {
		t.Fatalf("RequestPermission: %v", err)
	}
	if resp.Outcome.Cancelled == nil {
		t.Fatalf("want Cancelled when no allow option, got selected=%+v", resp.Outcome.Selected)
	}
}

// TestRequestPermission_AutoApproveNoOptionsCancelled 无任何选项 → Cancelled。
func TestRequestPermission_AutoApproveNoOptionsCancelled(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: "sess-1",
		ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-1"},
	})
	if err != nil {
		t.Fatalf("RequestPermission: %v", err)
	}
	if resp.Outcome.Cancelled == nil {
		t.Fatal("want Cancelled outcome when no options")
	}
}

// TestRequestPermission_ApproveDelivery 注册回调后，Approve 投递响应唤醒 RequestPermission。
// 这是 M3 审批管线的核心；M1 阶段验证管线畅通即可（不接 IM）。
func TestRequestPermission_ApproveDelivery(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	gotReq := make(chan PermissionRequest, 1)
	a.OnPermissionRequest(func(r PermissionRequest) {
		gotReq <- r
	})

	title := "Write: foo.txt"
	respCh := make(chan acp.RequestPermissionResponse, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall: acp.ToolCallUpdate{
				ToolCallId: "tc-42",
				Title:      &title,
			},
			Options: []acp.PermissionOption{
				{OptionId: "opt-allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "opt-deny", Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	// 等回调通知（含 ReqID）
	select {
	case r := <-gotReq:
		if r.ToolCallID != "tc-42" || r.ToolTitle != "Write: foo.txt" {
			t.Fatalf("callback req=%+v want ToolCallID=tc-42", r)
		}
		if len(r.Options) != 2 || r.Options[0].ID != "opt-allow" {
			t.Fatalf("callback options=%+v", r.Options)
		}
		// 投递批准
		if err := a.Approve(context.Background(), r.ReqID, "opt-allow"); err != nil {
			t.Fatalf("Approve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for permission callback")
	}

	select {
	case resp := <-respCh:
		if resp.Outcome.Selected == nil || string(resp.Outcome.Selected.OptionId) != "opt-allow" {
			t.Fatalf("response=%+v want Selected opt-allow", resp.Outcome)
		}
	case err := <-errCh:
		t.Fatalf("RequestPermission error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for RequestPermission response")
	}
}

// TestRequestPermission_DenyDelivery Deny 投递 → Cancelled outcome。
func TestRequestPermission_DenyDelivery(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	gotReq := make(chan PermissionRequest, 1)
	a.OnPermissionRequest(func(r PermissionRequest) { gotReq <- r })

	respCh := make(chan acp.RequestPermissionResponse, 1)
	go func() {
		resp, _ := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-deny"},
			Options: []acp.PermissionOption{
				{OptionId: "opt-allow", Kind: acp.PermissionOptionKindAllowOnce},
			},
		})
		respCh <- resp
	}()

	r := <-gotReq
	if err := a.Deny(context.Background(), r.ReqID); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	select {
	case resp := <-respCh:
		if resp.Outcome.Cancelled == nil {
			t.Fatalf("Deny returned %v, want Cancelled", resp.Outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for Deny response")
	}
}

// TestApprove_NoPending 对不存在的 ReqID 调 Approve 返回错误。
func TestApprove_NoPending(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	err := a.Approve(context.Background(), "nonexistent", "opt")
	if err == nil {
		t.Fatal("Approve on nonexistent req returned nil, want error")
	}
}

// --- ACP 路径不支持的操作 ---

// TestInjectToolResult_NotSupported ACP 路径不支持注入 tool_result。
func TestInjectToolResult_NotSupported(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	err := a.InjectToolResult(context.Background(), "sess-1", "tc-1", "result", false)
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("err=%v want ErrNotSupported", err)
	}
}

// TestSendPrompt_BeforeStart 未启动时 SendPrompt 报错。
func TestSendPrompt_BeforeStart(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	if err := a.SendPrompt(context.Background(), "sess-1", "hi"); err == nil {
		t.Fatal("SendPrompt before Start returned nil, want error")
	}
}

// TestCancel_BeforeStart 未启动时 Cancel 报错。
func TestCancel_BeforeStart(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	if err := a.Cancel(context.Background(), "sess-1"); err == nil {
		t.Fatal("Cancel before Start returned nil, want error")
	}
}

// TestNewSession_EmptyCwd Cwd 空时 NewSession 报错（不会去 Start 真进程）。
func TestNewSession_EmptyCwd(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	_, err := a.NewSession(context.Background(), SessionConfig{})
	if err == nil {
		t.Fatal("NewSession with empty Cwd returned nil, want error")
	}
}

// TestStart_NonexistentCommandFails spawn 命令不存在时 Start 立即失败（不挂起、不泄漏 goroutine）。
// 用一个确定不存在的二进制名，避免触发 npx 拉包（沙箱无网络/无 Claude 凭证）。
func TestStart_NonexistentCommandFails(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{
		SpawnCommand: []string{"acp-test-nonexistent-binary-xyz-12345"},
		InitTimeout:  2 * time.Second,
	}, nil)

	err := a.Start(context.Background())
	if err == nil {
		t.Fatal("Start with nonexistent command returned nil, want error")
	}
	// 失败后 started 仍为 false，且 Start 幂等返回同一错误
	if a.started {
		t.Fatal("started=true after failed Start")
	}
	if err2 := a.Start(context.Background()); err2 != err {
		t.Fatalf("second Start err=%v, want same as first=%v", err2, err)
	}
}

// TestStart_EmptyCommandFails 空命令（agent_type 兜底后仍空）时 Start 报错。
func TestStart_EmptyCommandFails(t *testing.T) {
	// 用显式空 SpawnCommand + 让 buildSpawnCommand 走默认；
	// 这里直接验证 cmdName 为空时 Start 报错：构造一个 cmdName 被清空的 agent。
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	a.cmdName = "" // 模拟异常配置
	if err := a.Start(context.Background()); err == nil {
		t.Fatal("Start with empty cmdName returned nil, want error")
	}
}

// --- 生命周期清理 ---

// TestClose_IdempotentAndDoneSignal Close 幂等且关闭 Done channel。
// 对应 Phase 1 liveProc.done / cancel 语义：Close 后 Done() 必须可读。
func TestClose_IdempotentAndDoneSignal(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	// Done 应已关闭
	select {
	case <-a.Done():
	default:
		t.Fatal("Done() not closed after Close")
	}
	// 幂等：再次 Close 不 panic 不报错
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close 2 (idempotent): %v", err)
	}
}

// TestClose_CancelsPendingPermission Close 时取消挂起的权限请求（不让 RequestPermission 死等）。
func TestClose_CancelsPendingPermission(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	gotReq := make(chan PermissionRequest, 1)
	a.OnPermissionRequest(func(r PermissionRequest) { gotReq <- r })

	respCh := make(chan acp.RequestPermissionResponse, 1)
	go func() {
		resp, _ := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-pending"},
			Options: []acp.PermissionOption{
				{OptionId: "opt-allow", Kind: acp.PermissionOptionKindAllowOnce},
			},
		})
		respCh <- resp
	}()

	<-gotReq // 等回调注册 pending
	// Close 应取消挂起请求
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case resp := <-respCh:
		if resp.Outcome.Cancelled == nil {
			t.Fatalf("pending permission after Close=%+v, want Cancelled", resp.Outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout: Close did not cancel pending permission")
	}
}

// TestClose_GracefulStdinEOF 优雅 Close 的孤儿防线：Close 关 stdin（EOF）→ 子进程自行退出
// （exit 0），而非 Process.Kill（TerminateProcess 只杀本进程、留 claude 子进程孤儿）。
// 用真实 node 子进程验证"关 stdin 触发优雅退出"机制；node 不可用则 skip。
func TestClose_GracefulStdinEOF(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	// stdin EOF → exit(0)（优雅路径）；5s 内没收到 EOF → exit(2)（区分"被 EOF 触发退出"与超时）
	script := "process.stdin.resume(); process.stdin.on('end', () => process.exit(0)); setTimeout(() => process.exit(2), 5000)"
	tr, err := transport.LocalFactory(context.Background(), transport.Spec{
		Command: "node",
		Args:    []string{"-e", script},
	})
	if err != nil {
		t.Fatalf("start transport: %v", err)
	}

	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	a.tr = tr
	// 模拟 watchExit：进程退出时 markDone 关 a.done，Close 的等退出分支据此返回
	waitErrCh := make(chan error, 1)
	go func() {
		err := tr.Wait()
		a.markDone()
		waitErrCh <- err
	}()

	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case waitErr := <-waitErrCh:
		if waitErr != nil {
			t.Fatalf("process wait err=%v, want nil (graceful exit 0, not killed)", waitErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("process did not exit within 3s after Close (stdin EOF should trigger graceful exit)")
	}
}

// TestRequestPermission_DoneCancels agent 退出（Done 关闭）时挂起的权限请求被取消。
func TestRequestPermission_DoneCancels(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)

	gotReq := make(chan PermissionRequest, 1)
	a.OnPermissionRequest(func(r PermissionRequest) { gotReq <- r })

	respCh := make(chan acp.RequestPermissionResponse, 1)
	go func() {
		resp, _ := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-done"},
			Options: []acp.PermissionOption{
				{OptionId: "opt-allow", Kind: acp.PermissionOptionKindAllowOnce},
			},
		})
		respCh <- resp
	}()

	<-gotReq
	// 模拟 agent 进程退出：直接关闭 done（绕过 Close，因为 Close 还会 Kill nil 进程——安全）
	a.markDone()
	select {
	case resp := <-respCh:
		if resp.Outcome.Cancelled == nil {
			t.Fatalf("permission after Done=%+v, want Cancelled", resp.Outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout: Done did not cancel pending permission")
	}
}

// --- 跨轮保活：进程生命周期与调用方 per-turn ctx 解耦 ---

// fakeACPHelperEnv 标记"本进程是被测代码 spawn 出来的假 ACP agent 子进程"。
const fakeACPHelperEnv = "PIEQI_FAKE_ACP_HELPER"

// TestFakeACPHelperProcess 假 ACP agent：line-delimited JSON-RPC 2.0，只应答请求。
// 由 TestACPAgent_ProcessSurvivesCallerCtxCancel 以 fakeACPHelperEnv=1 启动；
// 平时（无 env）直接 skip，避免被当普通测试跑导致读 stdin 阻塞。
//
// 之所以不 os.Exit：在 -test.paniconexit0 下测试内调 os.Exit(0) 会 panic；
// 正常 return 只在 stdin EOF（父进程 Close）后发生，此时 testing 打印的 "PASS"
// 落在已进入关停流程的管道上，无副作用。
func TestFakeACPHelperProcess(t *testing.T) {
	if os.Getenv(fakeACPHelperEnv) != "1" {
		t.Skip("helper process for TestACPAgent_ProcessSurvivesCallerCtxCancel")
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil || len(req.ID) == 0 {
			continue // 非法消息 / 通知：无 id 不需应答
		}
		result := "{}"
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":1,"agentCapabilities":{},"authMethods":[]}`
		case "session/new", "session/load", "session/resume":
			// 可选捕获：把收到的 session 参数原样落盘，供线路透传回归断言
			// （MCP 是否真上了 mcpServers 线路，N22 补验根因回归）。
			if cap := os.Getenv("PIEQI_FAKE_ACP_CAPTURE"); cap != "" {
				if f, ferr := os.OpenFile(cap, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); ferr == nil {
					fmt.Fprintf(f, "%s %s\n", req.Method, string(req.Params))
					_ = f.Close()
				}
			}
			result = `{"sessionId":"fake-sess"}`
		case "session/prompt":
			result = `{"stopReason":"end_turn"}`
		}
		fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", req.ID, result)
	}
}

// TestACPAgent_ProcessSurvivesCallerCtxCancel 回归：agent 进程不能随调用方（per-turn）ctx
// 的取消而死。
//
// 回归背景：TaskRunner.runACP 用 ctx, defer cancel() 包住一轮，若 ACPAgent 用该 ctx 作
// exec.CommandContext 的 ctx，进程会在轮末被顺手杀掉——跨轮保活（runACPTurn keepAlive=true）
// 形同虚设，续问写向已关闭的 stdin 报 "write |1: file already closed"。
// 这里用真实子进程验证：轮末 cancel 后进程仍存活，且能在**同一会话**上再跑一轮。
func TestACPAgent_ProcessSurvivesCallerCtxCancel(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv(fakeACPHelperEnv, "1") // 子进程继承：声明自己是假 agent

	a := NewACPAgent(config.ACPConfig{
		AgentType:    "fake-acp",
		SpawnCommand: []string{exe, "-test.run=^TestFakeACPHelperProcess$"},
		InitTimeout:  15 * time.Second,
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Start(ctx); err != nil {
		t.Fatalf("Start (initialize 握手): %v", err)
	}
	sid, err := a.NewSession(ctx, SessionConfig{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := a.SendPrompt(ctx, sid, "第一轮"); err != nil {
		t.Fatalf("SendPrompt #1: %v", err)
	}

	// 模拟 runACP 轮末的 defer cancel()
	cancel()
	select {
	case <-a.Done():
		t.Fatal("agent 进程随调用方 ctx 取消而退出：spawn 绑错 ctx，跨轮保活被打破")
	case <-time.After(500 * time.Millisecond):
		// 仍存活：符合预期
	}

	// 同会话第二轮（keepAlive 语义：不重新 spawn / 不 LoadSession）
	if err := a.SendPrompt(context.Background(), sid, "第二轮"); err != nil {
		t.Fatalf("SendPrompt #2（轮末之后复用同会话）: %v", err)
	}

	// Close：优雅关停（关 stdin → 子进程 EOF 自行退出），Done 必须关闭
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-a.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timeout: Close 后 Done 未关闭")
	}
}
