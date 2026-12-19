package core

import (
	"strings"
	"testing"
	"time"
)

func TestHookService_ResolveStrictOwnership(t *testing.T) {
	h := NewHookService(2 * time.Second)
	done := make(chan HookResult, 1)
	go func() {
		done <- h.RegisterPending(HookPayload{
			TaskID: "t1", Attempt: 2, ToolName: "Bash", ToolUseID: "call_1",
		})
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !h.HasPending("t1") {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.HasPending("t1") {
		t.Fatal("pending not registered")
	}
	// 错 decisionID 拒绝，且不消耗 pending。
	if err := h.Resolve("t1", "wrong_id", "approve"); err == nil {
		t.Fatal("mismatched decision_id must be rejected")
	}
	if !h.HasPending("t1") {
		t.Fatal("mismatched resolve must not consume pending")
	}
	// 错 task 拒绝。
	if err := h.Resolve("t2", "call_1", "approve"); err == nil {
		t.Fatal("wrong task must be rejected")
	}
	// 错 attempt 拒绝（TaskRunner 传 task.Attempt；默认 0 按 1 不匹配 2）。
	if err := h.ResolveAttempt("t1", 1, "call_1", "approve"); err == nil {
		t.Fatal("wrong attempt must be rejected")
	}
	// 空 decision_id 拒绝。
	if err := h.Resolve("t1", "", "approve"); err == nil {
		t.Fatal("empty decision_id must be rejected")
	}
	// 正确归属放行。
	if err := h.ResolveAttempt("t1", 2, "call_1", "approve"); err != nil {
		t.Fatalf("correct resolve failed: %v", err)
	}
	select {
	case r := <-done:
		if r.PermissionDecision != "allow" {
			t.Fatalf("decision = %q, want allow", r.PermissionDecision)
		}
	case <-time.After(time.Second):
		t.Fatal("hook did not return after resolve")
	}
}

func TestPermissionWire_ResolveRejectsEmptyDecisionID(t *testing.T) {
	fa := newFakePermAdapter()
	pw := WirePermission(fa, NewEventBus(), nil, "task-empty", nil, time.Minute, nil, nil)
	defer pw.Unwire()
	if err := pw.Resolve("", "approve"); err == nil || !strings.Contains(err.Error(), "decision_id") {
		t.Fatalf("empty decision_id should be rejected, got %v", err)
	}
	if _, err := pw.ResolveRepeated("", "approve"); err == nil {
		t.Fatal("empty decision_id in ResolveRepeated should be rejected")
	}
}
