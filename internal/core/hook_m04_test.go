package core

import (
	"errors"
	"testing"
	"time"
)

func TestHookService_TokenIssueRevokeAndBinding(t *testing.T) {
	h := NewHookService(2 * time.Second)
	tok1, err := h.IssueHookToken("task-a", 1)
	if err != nil || tok1 == "" {
		t.Fatalf("issue token: %q %v", tok1, err)
	}
	// 同一 task+attempt 幂等；不同 attempt 不同 token。
	tok1Again, _ := h.IssueHookToken("task-a", 1)
	if tok1Again != tok1 {
		t.Fatal("same task+attempt should reuse token")
	}
	tok2, _ := h.IssueHookToken("task-a", 2)
	if tok2 == tok1 {
		t.Fatal("different attempt must get different hook token")
	}
	taskID, attempt, ok := h.AuthenticateHookToken(tok2)
	if !ok || taskID != "task-a" || attempt != 2 {
		t.Fatalf("auth token = (%q,%d,%v)", taskID, attempt, ok)
	}
	if _, _, ok := h.AuthenticateHookToken("hook:1:forged"); ok {
		t.Fatal("forged hook token must fail")
	}
	h.RevokeHookTokens("task-a")
	if _, _, ok := h.AuthenticateHookToken(tok1); ok {
		t.Fatal("revoked token must fail")
	}
	if _, _, ok := h.AuthenticateHookToken(tok2); ok {
		t.Fatal("revoked token must fail")
	}
}

func TestHookService_TokenCreateOnlyValidationAndReplay(t *testing.T) {
	h := NewHookService(2 * time.Second)
	tok, _ := h.IssueHookToken("task-1", 1)
	// 无/错 token。
	if _, err := h.RegisterPendingWithToken("bad", HookPayload{RequestID: "r0"}); !errors.Is(err, ErrHookTokenInvalid) {
		t.Fatalf("bad token err = %v", err)
	}
	// 跨任务 body task_id 拒绝。
	if _, err := h.RegisterPendingWithToken(tok, HookPayload{TaskID: "other-task", RequestID: "r1"}); !errors.Is(err, ErrHookTaskMismatch) {
		t.Fatalf("cross-task err = %v", err)
	}
	// request_id 必填。
	if _, err := h.RegisterPendingWithToken(tok, HookPayload{}); !errors.Is(err, ErrHookRequestIDRequired) {
		t.Fatalf("missing request_id err = %v", err)
	}

	// 合法请求：服务端从 token 派生 taskID+attempt（忽略/不信任 body 的 attempt）。
	done := make(chan HookResult, 1)
	go func() {
		res, err := h.RegisterPendingWithToken(tok, HookPayload{
			ToolName: "Bash", ToolUseID: "c1", RequestID: "req-1", Attempt: 9,
		})
		if err != nil {
			done <- HookResult{PermissionDecision: "deny", Reason: err.Error()}
			return
		}
		done <- res
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !h.HasPending("task-1") {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.HasPending("task-1") {
		t.Fatal("pending not registered")
	}
	// 重放同一 request_id 拒绝（即使前一个 pending 还在）。
	if _, err := h.RegisterPendingWithToken(tok, HookPayload{ToolName: "Bash", ToolUseID: "c1", RequestID: "req-1"}); !errors.Is(err, ErrHookReplay) {
		t.Fatalf("replay err = %v", err)
	}
	// 正确 attempt=1（来自 token，不是 body 的 9）放行。
	if err := h.ResolveAttempt("task-1", 1, "c1", "approve"); err != nil {
		t.Fatalf("resolve: %v", err)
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

func TestHookService_PendingIsolationByDecisionID(t *testing.T) {
	h := NewHookService(2 * time.Second)
	resCh := make(chan HookResult, 2)
	go func() {
		resCh <- h.RegisterPending(HookPayload{TaskID: "task-1", Attempt: 1, ToolName: "Bash", ToolUseID: "c1"})
	}()
	go func() {
		resCh <- h.RegisterPending(HookPayload{TaskID: "task-1", Attempt: 1, ToolName: "Edit", ToolUseID: "c2"})
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		n := len(h.pending)
		h.mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.mu.Lock()
	n := len(h.pending)
	h.mu.Unlock()
	if n != 2 {
		t.Fatalf("expected 2 isolated pending decisions, got %d", n)
	}
	if err := h.Resolve("task-1", "c2", "deny"); err != nil {
		t.Fatalf("resolve c2: %v", err)
	}
	if err := h.Resolve("task-1", "c1", "approve"); err != nil {
		t.Fatalf("resolve c1: %v", err)
	}
	got := map[string]int{}
	for i := 0; i < 2; i++ {
		select {
		case r := <-resCh:
			got[r.PermissionDecision]++
		case <-time.After(time.Second):
			t.Fatal("pending hook did not return")
		}
	}
	if got["allow"] != 1 || got["deny"] != 1 {
		t.Fatalf("decisions = %v, want one allow and one deny", got)
	}
}

func TestHookService_AbandonTaskDeniesPending(t *testing.T) {
	h := NewHookService(2 * time.Second)
	resCh := make(chan HookResult, 1)
	go func() { resCh <- h.RegisterPending(HookPayload{TaskID: "task-x", Attempt: 1, ToolUseID: "cx"}) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !h.HasPending("task-x") {
		time.Sleep(5 * time.Millisecond)
	}
	h.AbandonTask("task-x")
	select {
	case r := <-resCh:
		if r.PermissionDecision != "deny" {
			t.Fatalf("abandoned decision = %q, want deny", r.PermissionDecision)
		}
	case <-time.After(time.Second):
		t.Fatal("abandoned hook did not return")
	}
	if h.HasPending("task-x") {
		t.Fatal("abandon should clear pending")
	}
}

func TestHookService_PendingIsolationByAttempt(t *testing.T) {
	h := NewHookService(2 * time.Second)
	resCh := make(chan HookResult, 2)
	go func() { resCh <- h.RegisterPending(HookPayload{TaskID: "task-a", Attempt: 1, ToolUseID: "same-id"}) }()
	go func() { resCh <- h.RegisterPending(HookPayload{TaskID: "task-a", Attempt: 2, ToolUseID: "same-id"}) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		n := len(h.pending)
		h.mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := h.ResolveAttempt("task-a", 1, "same-id", "approve"); err != nil {
		t.Fatalf("resolve attempt 1: %v", err)
	}
	if err := h.ResolveAttempt("task-a", 2, "same-id", "deny"); err != nil {
		t.Fatalf("resolve attempt 2: %v", err)
	}
	got := map[string]int{}
	for i := 0; i < 2; i++ {
		select {
		case r := <-resCh:
			got[r.PermissionDecision]++
		case <-time.After(time.Second):
			t.Fatal("pending hook did not return")
		}
	}
	if got["allow"] != 1 || got["deny"] != 1 {
		t.Fatalf("decisions = %v, want one allow and one deny", got)
	}
}

func TestHookService_RevokeAndAbandonCleanSeenEntries(t *testing.T) {
	h := NewHookService(2 * time.Second)
	tokClean, _ := h.IssueHookToken("task-clean", 1)
	tokKeep, _ := h.IssueHookToken("task-keep", 1)
	done := make(chan HookResult, 1)
	go func() {
		res, _ := h.RegisterPendingWithToken(tokClean, HookPayload{
			ToolName: "Bash", ToolUseID: "c-clean", RequestID: "r-clean",
		})
		done <- res
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !h.HasPending("task-clean") {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.HasPending("task-clean") {
		t.Fatal("pending not registered")
	}
	// 另一任务的 seen 条目作为对照（不相关任务不得被误删）。
	h.mu.Lock()
	h.seen[tokKeep+"|r-keep"] = struct{}{}
	h.mu.Unlock()

	h.RevokeHookTokens("task-clean")
	h.AbandonTask("task-clean") // 解除阻塞等待（终态回收路径两者都会调用）
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("revoked hook pending did not return")
	}
	h.mu.Lock()
	_, cleanSeen := h.seen[tokClean+"|r-clean"]
	_, keepSeen := h.seen[tokKeep+"|r-keep"]
	h.mu.Unlock()
	if cleanSeen {
		t.Fatal("RevokeHookTokens must clean seen entries for revoked tokens")
	}
	if !keepSeen {
		t.Fatal("RevokeHookTokens must not clean other tasks' seen entries")
	}

	// AbandonTask 单独调用也按该任务 token 前缀清理 seen。
	h.mu.Lock()
	h.seen[tokKeep+"|r-keep2"] = struct{}{}
	h.mu.Unlock()
	h.AbandonTask("task-keep")
	h.mu.Lock()
	_, keepSeen2 := h.seen[tokKeep+"|r-keep"]
	_, keepSeen3 := h.seen[tokKeep+"|r-keep2"]
	h.mu.Unlock()
	if keepSeen2 || keepSeen3 {
		t.Fatal("AbandonTask must clean seen entries for that task's tokens")
	}
}
