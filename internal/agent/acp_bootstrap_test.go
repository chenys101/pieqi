package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/coder/acp-go-sdk"
	"go.uber.org/zap"

	"pieqi/internal/config"
)

// 预置期 Bootstrap 隔离（I8）：开启后任务级交互一律 fail-closed，且不依赖任何回调。
func TestACPAgent_BootstrapMode_FailClosed(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, zap.NewNop(), nil)
	if !a.SetBootstrapMode(true) || !a.BootstrapMode() {
		t.Fatal("ACPAgent must support bootstrap mode")
	}

	// 1) 权限请求：即使未注册 OnPermissionRequest（M1 会「自动放行首个 allow 选项」），
	//    Bootstrap 隔离下也必须直接拒绝（Cancelled），绝不 Selected。
	title := "Bash: rm -rf /tmp/x"
	resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: "sess-1",
		ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-1", Title: &title},
		Options: []acp.PermissionOption{
			{OptionId: "opt-allow", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
		},
	})
	if err != nil {
		t.Fatalf("RequestPermission: %v", err)
	}
	if resp.Outcome.Selected != nil || resp.Outcome.Cancelled == nil {
		t.Fatalf("bootstrap must reject permission request, got outcome=%+v", resp.Outcome)
	}

	// 2) 会话事件推送：丢弃，不进入任何回调。
	var deltas, plans int
	a.OnContentDelta(func(ContentDelta) { deltas++ })
	a.OnPlanUpdate(func(PlanUpdate) { plans++ })
	if err := a.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateAgentMessageText("hello "),
	}); err != nil {
		t.Fatalf("SessionUpdate: %v", err)
	}
	if err := a.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: "sess-1",
		Update: acp.SessionUpdate{Plan: &acp.SessionUpdatePlan{
			Entries: []acp.PlanEntry{{Content: "x", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusPending}},
		}},
	}); err != nil {
		t.Fatalf("SessionUpdate plan: %v", err)
	}
	if deltas != 0 || plans != 0 {
		t.Fatalf("bootstrap must drop session updates: deltas=%d plans=%d", deltas, plans)
	}

	// 3) 宿主 fs 代读/代写：直接拒绝。
	if _, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: "any.txt"}); err == nil {
		t.Fatal("ReadTextFile must be denied in bootstrap mode")
	}
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: "any.txt", Content: "x"}); err == nil {
		t.Fatal("WriteTextFile must be denied in bootstrap mode")
	}

	// 4) prompt：认领提交（解除隔离）前拒绝发送模型请求。
	if err := a.promptOnce(context.Background(), "sess-1", "hi", nil); !errors.Is(err, ErrBootstrapMode) {
		t.Fatalf("promptOnce err=%v, want ErrBootstrapMode", err)
	}

	// 解除隔离后行为恢复原语义（无回调自动放行首个 allow 选项；事件正常回调）。
	if !a.SetBootstrapMode(false) || a.BootstrapMode() {
		t.Fatal("SetBootstrapMode(false) failed")
	}
	resp2, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: "sess-1",
		ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-2", Title: &title},
		Options: []acp.PermissionOption{
			{OptionId: "opt-allow", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
		},
	})
	if err != nil {
		t.Fatalf("RequestPermission after release: %v", err)
	}
	if resp2.Outcome.Selected == nil || string(resp2.Outcome.Selected.OptionId) != "opt-allow" {
		t.Fatalf("after release expect M1 auto-approve, got outcome=%+v", resp2.Outcome)
	}
	if err := a.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: "sess-1",
		Update:    acp.UpdateAgentMessageText("hello"),
	}); err != nil {
		t.Fatalf("SessionUpdate after release: %v", err)
	}
	if deltas != 1 {
		t.Fatalf("after release deltas=%d, want 1", deltas)
	}
}
