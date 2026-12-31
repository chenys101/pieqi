package agent

import (
	"context"
	"testing"
	"time"
)

// TestManagerReaper_SkipsApprovalWait 审批等待期间会话处于 running（RequestPermission 阻塞在
// SendPrompt 内），即使 lastActivity 很旧，reaper 也不得回收它——否则审批卡会变成无主僵尸。
func TestManagerReaper_SkipsApprovalWait(t *testing.T) {
	m := NewAgentManager(ManagerConfig{IdleTimeout: time.Minute}, nil)
	fa := newFakeAdapter("sess-approval")
	fa.sendPromptBlock = true
	fa.sendPromptStarted = make(chan struct{}, 1)
	m.primary = fakeFactory(fa, AgentKindACP)
	m.fallback = nil

	if _, _, err := m.Open(context.Background(), "task-approval", "proj-1", SessionConfig{Cwd: "/tmp"}); err != nil {
		t.Fatalf("Open: %v", err)
	}
	runDone := make(chan error, 1)
	go func() { runDone <- m.Run(context.Background(), "task-approval", "hi", "") }()
	select {
	case <-fa.sendPromptStarted:
	case <-time.After(time.Second):
		t.Fatal("SendPrompt not started")
	}

	sess := m.session("task-approval")
	if sess == nil {
		t.Fatal("session nil")
	}
	sess.runMu.Lock()
	running := sess.running
	sess.lastActivity = time.Now().Add(-2 * time.Minute)
	sess.runMu.Unlock()
	if !running {
		t.Fatal("approval wait must keep session running=true")
	}
	m.CloseIdle(time.Now())

	if m.Adapter("task-approval") == nil {
		t.Fatal("reaper must not close session waiting for approval")
	}
	if fa.closeCount() != 0 {
		t.Fatalf("adapter Close calls=%d, want 0", fa.closeCount())
	}

	_ = m.Cancel(context.Background(), "task-approval")
	select {
	case <-runDone:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after Cancel")
	}
	_ = m.Close("task-approval")
}
