package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

func TestAPI_InterveneAuthAndStrictDecisionOwnership(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	task, err := srv.store.Create(&model.Task{
		ProjectID: "p", Prompt: "x", Status: model.TaskWaitingInput, Attempt: 1,
		CurrentDecision: &model.Decision{ID: "d1", Kind: model.DecisionKindApproval, Options: []string{"approve", "deny"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	post := func(body string, admin bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/tasks/"+task.ID+"/intervene", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:1234"
		if admin {
			h, tok := adminHeader(t, srv.auth)
			req.Header.Set(h, tok)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// loopback 匿名拒绝（M0-2b/M0-3）。
	if w := post(`{"kind":"decision","decision_id":"d1","choice":"approve"}`, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous intervene = %d, want 401", w.Code)
	}
	// decision 缺少 decision_id → 400。
	if w := post(`{"kind":"decision","choice":"approve"}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("missing decision_id = %d, want 400 body=%s", w.Code, w.Body.String())
	}

	// hook pending：错误 decision_id 拒绝且不消耗 pending；正确 decision_id 放行。
	resultCh := make(chan core.HookResult, 1)
	go func() {
		resultCh <- srv.hooks.RegisterPending(core.HookPayload{
			TaskID: task.ID, Attempt: 1, ToolName: "Bash", ToolUseID: "c1", Summary: "rm",
		})
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !srv.hooks.HasPending(task.ID) {
		time.Sleep(5 * time.Millisecond)
	}
	if !srv.hooks.HasPending(task.ID) {
		t.Fatal("pending not registered")
	}
	if w := post(`{"kind":"decision","decision_id":"wrong","choice":"approve"}`, true); w.Code != http.StatusConflict {
		t.Fatalf("wrong decision_id = %d, want 409 body=%s", w.Code, w.Body.String())
	}
	if !srv.hooks.HasPending(task.ID) {
		t.Fatal("wrong decision_id must not consume pending")
	}
	if w := post(`{"kind":"decision","decision_id":"c1","choice":"approve"}`, true); w.Code != http.StatusOK {
		t.Fatalf("correct decision_id = %d body=%s", w.Code, w.Body.String())
	}
	select {
	case res := <-resultCh:
		if res.PermissionDecision != "allow" {
			t.Fatalf("hook decision = %q, want allow", res.PermissionDecision)
		}
	case <-time.After(time.Second):
		t.Fatal("hook did not return")
	}
}
