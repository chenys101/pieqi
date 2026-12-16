package core

import (
	"errors"
	"testing"
	"time"
)

// TestG6_RevokedHookTokenRejectedAtCreateRequest：任务终态回收后的 token 不能再创建 pending。
func TestG6_RevokedHookTokenRejectedAtCreateRequest(t *testing.T) {
	h := NewHookService(2 * time.Second)
	tok, err := h.IssueHookToken("task-a", 1)
	if err != nil || tok == "" {
		t.Fatalf("issue token: %q %v", tok, err)
	}
	h.RevokeHookTokens("task-a")
	if _, _, ok := h.AuthenticateHookToken(tok); ok {
		t.Fatal("revoked token still authenticates")
	}
	_, err = h.RegisterPendingWithToken(tok, HookPayload{
		TaskID: "task-a", ToolName: "Bash", ToolUseID: "c1", RequestID: "r1",
	})
	if !errors.Is(err, ErrHookTokenInvalid) {
		t.Fatalf("revoked token register err = %v, want ErrHookTokenInvalid", err)
	}
	if h.HasPending("task-a") {
		t.Fatal("revoked token created pending")
	}
}

// TestG6_CrossTaskMismatchNoSideEffectAndRequestIDReusable：跨任务自报被拒时不写 seen、
// 不创建 pending，合法任务仍可用同一 request_id 创建；归属由 token 派生（body attempt 被忽略），
// 跨任务/错 attempt 的决策被拒且不消耗 pending。
func TestG6_CrossTaskMismatchNoSideEffectAndRequestIDReusable(t *testing.T) {
	h := NewHookService(2 * time.Second)
	tok, err := h.IssueHookToken("task-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.RegisterPendingWithToken(tok, HookPayload{
		TaskID: "task-b", ToolName: "Bash", ToolUseID: "c1", RequestID: "req-1",
	})
	if !errors.Is(err, ErrHookTaskMismatch) {
		t.Fatalf("cross-task err = %v, want ErrHookTaskMismatch", err)
	}
	if h.HasPending("task-a") || h.HasPending("task-b") {
		t.Fatal("cross-task mismatch created pending")
	}

	// 同一 request_id 未被污染，合法任务（token 派生 task-a，body attempt 9 被忽略）可创建。
	done := make(chan HookResult, 1)
	go func() {
		res, err := h.RegisterPendingWithToken(tok, HookPayload{
			ToolName: "Bash", ToolUseID: "c2", RequestID: "req-1", Attempt: 9,
		})
		if err != nil {
			done <- HookResult{PermissionDecision: "err", Reason: err.Error()}
			return
		}
		done <- res
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !h.HasPending("task-a") {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.HasPending("task-a") || h.HasPending("task-b") {
		t.Fatal("pending not registered under token-derived task")
	}

	// 跨任务/错 attempt 的决策拒绝且不消耗 pending。
	if err := h.ResolveAttempt("task-b", 1, "c2", "approve"); err == nil {
		t.Fatal("cross-task resolve must fail")
	}
	if err := h.ResolveAttempt("task-a", 2, "c2", "approve"); err == nil {
		t.Fatal("wrong-attempt resolve must fail")
	}
	if !h.HasPending("task-a") {
		t.Fatal("rejected resolves consumed pending")
	}
	if err := h.ResolveAttempt("task-a", 1, "c2", "approve"); err != nil {
		t.Fatalf("correct resolve failed: %v", err)
	}
	select {
	case res := <-done:
		if res.PermissionDecision != "allow" {
			t.Fatalf("decision = %q (%s), want allow", res.PermissionDecision, res.Reason)
		}
	case <-time.After(time.Second):
		t.Fatal("hook did not return")
	}
}
