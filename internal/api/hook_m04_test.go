package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

func TestAPI_InternalHookTokenCreateOnly(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	task, err := srv.store.Create(&model.Task{ProjectID: "p", Prompt: "x", Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	post := func(token string, p core.HookPayload) *httptest.ResponseRecorder {
		b, _ := json.Marshal(p)
		req := httptest.NewRequest("POST", "/internal/hook", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:1234"
		if token != "" {
			req.Header.Set("X-Pieqi-Hook-Token", token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 无/错 token 拒绝。
	if w := post("", core.HookPayload{TaskID: task.ID, RequestID: "r0"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("no hook token = %d, want 401", w.Code)
	}
	if w := post("hook:1:forged", core.HookPayload{TaskID: task.ID, RequestID: "r0"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong hook token = %d, want 401", w.Code)
	}
	// 错 token 不能调用业务 API / intervene。
	req := httptest.NewRequest("GET", "/api/tasks", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Pieqi-Hook-Token", "hook:1:forged")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("hook token on /api/tasks = %d, want 401", w.Code)
	}

	tok, err := srv.hooks.IssueHookToken(task.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	// 跨任务 body task_id 拒绝。
	if w := post(tok, core.HookPayload{TaskID: "other-task", RequestID: "r1", ToolUseID: "c1"}); w.Code != http.StatusForbidden {
		t.Fatalf("cross-task hook request = %d, want 403 body=%s", w.Code, w.Body.String())
	}
	// 缺 request_id 拒绝。
	if w := post(tok, core.HookPayload{TaskID: task.ID, ToolUseID: "c1"}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing request_id = %d, want 400", w.Code)
	}

	// 合法 create_request：阻塞等待人工决策。
	resCh := make(chan int, 1)
	go func() {
		w := post(tok, core.HookPayload{
			TaskID: task.ID, ToolName: "Bash", ToolUseID: "c1", RequestID: "req-1", Summary: "rm",
		})
		resCh <- w.Code
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !srv.hooks.HasPending(task.ID) {
		time.Sleep(5 * time.Millisecond)
	}
	if !srv.hooks.HasPending(task.ID) {
		t.Fatal("pending not registered")
	}
	// 重放同一 request_id 拒绝。
	if w := post(tok, core.HookPayload{TaskID: task.ID, ToolName: "Bash", ToolUseID: "c1", RequestID: "req-1"}); w.Code != http.StatusForbidden {
		t.Fatalf("replayed hook request = %d, want 403", w.Code)
	}
	// hook token 不能 resolve/decide：intervene 只认人类/宿主凭据。
	reqI := httptest.NewRequest("POST", "/api/tasks/"+task.ID+"/intervene", bytes.NewReader([]byte(`{"kind":"decision","decision_id":"c1","choice":"approve"}`)))
	reqI.Header.Set("Content-Type", "application/json")
	reqI.RemoteAddr = "127.0.0.1:1234"
	reqI.Header.Set("X-Pieqi-Hook-Token", tok)
	wI := httptest.NewRecorder()
	r.ServeHTTP(wI, reqI)
	if wI.Code != http.StatusUnauthorized {
		t.Fatalf("hook token resolve intervene = %d, want 401", wI.Code)
	}

	// 人类经 host:admin 审批后 hook 返回 allow。
	h, adminTok := adminHeader(t, srv.auth)
	reqA := httptest.NewRequest("POST", "/api/tasks/"+task.ID+"/intervene", bytes.NewReader([]byte(`{"kind":"decision","decision_id":"c1","choice":"approve"}`)))
	reqA.Header.Set("Content-Type", "application/json")
	reqA.RemoteAddr = "127.0.0.1:1234"
	reqA.Header.Set(h, adminTok)
	wA := httptest.NewRecorder()
	r.ServeHTTP(wA, reqA)
	if wA.Code != http.StatusOK {
		t.Fatalf("admin approve = %d body=%s", wA.Code, wA.Body.String())
	}
	select {
	case code := <-resCh:
		if code != http.StatusOK {
			t.Fatalf("hook callback status = %d, want 200", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hook callback did not return")
	}
}
