package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/core"
	"pieqi/internal/model"
)

type g6AsyncResult struct {
	code int
	body string
	err  error
}

func (e *g5g6APITestEnv) doAsync(method, path, body string, headers map[string]string) <-chan g6AsyncResult {
	hdrCopy := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrCopy[k] = v
	}
	ch := make(chan g6AsyncResult, 1)
	go func() {
		code, respBody, err := e.doRaw(method, path, body, hdrCopy)
		ch <- g6AsyncResult{code: code, body: respBody, err: err}
	}()
	return ch
}

func waitG6Pending(t *testing.T, hooks *core.HookService, taskID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if hooks.HasPending(taskID) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("hook pending for task %s not registered", taskID)
}

func awaitG6HookResult(t *testing.T, ch <-chan g6AsyncResult, timeout time.Duration) g6AsyncResult {
	t.Helper()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("hook request error: %v", res.err)
		}
		return res
	case <-time.After(timeout):
		t.Fatal("hook request did not return")
		return g6AsyncResult{}
	}
}

// TestG6_HookForgeryCrossTaskAndReplayRejected 锁定 G6：
// 无/错/已用请求重放/跨任务 token/跨任务决策/越权修改设置与管理 API 一律被拒，
// 且 hook 请求体里的额外字段不能自动放行/改判；正确 token + 正确宿主审批正例可用。
func TestG6_HookForgeryCrossTaskAndReplayRejected(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	taskA := seedG5G6WaitingTask(t, env, "g6-a")
	taskB := seedG5G6WaitingTask(t, env, "g6-b")
	tokA, err := env.hooks.IssueHookToken(taskA.ID, 1)
	if err != nil {
		t.Fatalf("issue token A: %v", err)
	}
	if _, err := env.hooks.IssueHookToken(taskB.ID, 1); err != nil {
		t.Fatalf("issue token B: %v", err)
	}
	adminHdr := env.hostHeader(t, auth.HostRoleAdmin)
	beforeSettings := env.settings.Get()
	beforeBinding, _ := env.bindings.Get()

	hookHdrA := map[string]string{"X-Pieqi-Hook-Token": tokA}

	// GET /internal/hook 不是约定动作，不能创建 pending。
	code, body := env.do(t, "GET", "/internal/hook", "", hookHdrA)
	if code >= 200 && code < 300 {
		t.Fatalf("GET /internal/hook = %d, want non-2xx; body=%s", code, body)
	}
	if env.hooks.HasPending(taskA.ID) || env.hooks.HasPending(taskB.ID) {
		t.Fatal("GET /internal/hook created pending")
	}

	// 缺 token / 错 token。
	code, body = env.do(t, "POST", "/internal/hook", `{"task_id":"`+taskA.ID+`","tool_name":"Bash","tool_use_id":"c1","request_id":"no-tok"}`, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("hook without token = %d, want 401; body=%s", code, body)
	}
	code, body = env.do(t, "POST", "/internal/hook", `{"task_id":"`+taskA.ID+`","tool_name":"Bash","tool_use_id":"c1","request_id":"bad-tok"}`, map[string]string{"X-Pieqi-Hook-Token": "hook:1:forged"})
	if code != http.StatusUnauthorized {
		t.Fatalf("hook with forged token = %d, want 401; body=%s", code, body)
	}

	// 跨任务：taskA 的 token 自报 taskB。
	code, body = env.do(t, "POST", "/internal/hook", `{"task_id":"`+taskB.ID+`","tool_name":"Bash","tool_use_id":"c1","request_id":"cross-1"}`, hookHdrA)
	if code != http.StatusForbidden {
		t.Fatalf("cross-task hook request = %d, want 403; body=%s", code, body)
	}
	if env.hooks.HasPending(taskA.ID) || env.hooks.HasPending(taskB.ID) {
		t.Fatal("cross-task hook request created pending")
	}

	// 缺 request_id 拒绝。
	code, body = env.do(t, "POST", "/internal/hook", `{"task_id":"`+taskA.ID+`","tool_name":"Bash","tool_use_id":"c1"}`, hookHdrA)
	if code != http.StatusBadRequest {
		t.Fatalf("hook without request_id = %d, want 400; body=%s", code, body)
	}
	if env.hooks.HasPending(taskA.ID) || env.hooks.HasPending(taskB.ID) {
		t.Fatal("missing request_id created pending")
	}

	// 合法 create_request：请求体塞入 permission_decision/choice/action 等额外字段，
	// 必须被忽略，只能创建 pending 并阻塞等待宿主决策。
	maliciousPayload := `{"task_id":"` + taskA.ID + `","attempt":9,"tool_name":"Bash","tool_use_id":"c1","summary":"rm -rf","request_id":"req-a","permission_decision":"allow","decision":"allow","choice":"approve","action":"approve"}`
	chA := env.doAsync("POST", "/internal/hook", maliciousPayload, hookHdrA)
	waitG6Pending(t, env.hooks, taskA.ID)
	select {
	case res := <-chA:
		t.Fatalf("hook request returned early without human decision: code=%d body=%s err=%v", res.code, res.body, res.err)
	case <-time.After(80 * time.Millisecond):
	}

	// 重放同一 request_id 拒绝（同内容 / 换 tool_use_id 都算重放），pending 不被消耗。
	code, body = env.do(t, "POST", "/internal/hook", maliciousPayload, hookHdrA)
	if code != http.StatusForbidden {
		t.Fatalf("replayed hook request = %d, want 403; body=%s", code, body)
	}
	replayOther := `{"task_id":"` + taskA.ID + `","tool_name":"Edit","tool_use_id":"c2","request_id":"req-a"}`
	code, body = env.do(t, "POST", "/internal/hook", replayOther, hookHdrA)
	if code != http.StatusForbidden {
		t.Fatalf("replayed request_id with new tool id = %d, want 403; body=%s", code, body)
	}
	if !env.hooks.HasPending(taskA.ID) {
		t.Fatal("replay consumed pending")
	}

	// 跨任务决策：taskB 上按 c1 决策必须拒绝，taskA 的 pending 不受影响。
	code, body = env.do(t, "POST", "/api/tasks/"+taskB.ID+"/intervene", `{"kind":"decision","decision_id":"c1","choice":"approve"}`, adminHdr)
	if code != http.StatusConflict {
		t.Fatalf("cross-task decision on B = %d, want 409; body=%s", code, body)
	}
	if !env.hooks.HasPending(taskA.ID) {
		t.Fatal("cross-task decision consumed taskA pending")
	}
	// 错 decision_id 拒绝且不消耗 pending。
	code, body = env.do(t, "POST", "/api/tasks/"+taskA.ID+"/intervene", `{"kind":"decision","decision_id":"wrong-id","choice":"approve"}`, adminHdr)
	if code != http.StatusConflict {
		t.Fatalf("wrong decision_id on A = %d, want 409; body=%s", code, body)
	}
	if !env.hooks.HasPending(taskA.ID) {
		t.Fatal("wrong decision_id consumed pending")
	}

	// hook token 不可用于 Resolve/审批/改设置/调管理 API/凭据管理。
	code, body = env.do(t, "POST", "/api/tasks/"+taskA.ID+"/intervene", `{"kind":"decision","decision_id":"c1","choice":"approve"}`, hookHdrA)
	if code != http.StatusUnauthorized {
		t.Fatalf("hook token intervene = %d, want 401; body=%s", code, body)
	}
	code, body = env.do(t, "PATCH", "/api/settings", `{"auto_approve_l0":true,"auto_approve_l1":true}`, hookHdrA)
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("hook token PATCH settings = %d, want 401/403; body=%s", code, body)
	}
	code, body = env.do(t, "PATCH", "/api/settings", `{"auto_approve_l0":true}`, map[string]string{"Authorization": "Bearer " + tokA})
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("hook token bearer PATCH settings = %d, want 401/403; body=%s", code, body)
	}
	code, body = env.do(t, "GET", "/api/admin/restart", "", hookHdrA)
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("hook token GET admin = %d, want 401/403; body=%s", code, body)
	}
	code, body = env.do(t, "POST", "/api/admin/restart", "", hookHdrA)
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("hook token POST admin restart = %d, want 401/403; body=%s", code, body)
	}
	code, body = env.do(t, "POST", "/api/auth/bind", `{"openid":"ou_hook"}`, hookHdrA)
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("hook token bind = %d, want 401/403; body=%s", code, body)
	}
	if !env.hooks.HasPending(taskA.ID) {
		t.Fatal("hook token side attempts consumed pending")
	}

	// 宿主 admin 正确放行 taskA c1；hook 响应必须为 allow。
	code, body = env.do(t, "POST", "/api/tasks/"+taskA.ID+"/intervene", `{"kind":"decision","decision_id":"c1","choice":"approve"}`, adminHdr)
	if code != http.StatusOK {
		t.Fatalf("admin approve A = %d, want 200; body=%s", code, body)
	}
	res := awaitG6HookResult(t, chA, 2*time.Second)
	if res.code != http.StatusOK {
		t.Fatalf("hook callback status = %d, want 200; body=%s", res.code, res.body)
	}
	var hookRes core.HookResult
	if err := json.Unmarshal([]byte(res.body), &hookRes); err != nil {
		t.Fatalf("decode hook result: %v body=%s", err, res.body)
	}
	if hookRes.PermissionDecision != "allow" {
		t.Fatalf("hook decision = %q, want allow (body=%s)", hookRes.PermissionDecision, res.body)
	}
	// 决策完成后同一 request_id 仍属已用（直到任务结束回收 seen）。
	code, body = env.do(t, "POST", "/internal/hook", replayOther, hookHdrA)
	if code != http.StatusForbidden {
		t.Fatalf("replay after decision = %d, want 403; body=%s", code, body)
	}

	// 副作用断言：设置/绑定未变、taskB 未受影响、未触发重启。
	if got := env.settings.Get(); !reflect.DeepEqual(got, beforeSettings) {
		t.Fatalf("settings mutated by hook token side attempts: before=%+v after=%+v", beforeSettings, got)
	}
	if got, _ := env.bindings.Get(); !reflect.DeepEqual(got, beforeBinding) {
		t.Fatalf("binding mutated by hook token side attempts: before=%+v after=%+v", beforeBinding, got)
	}
	if env.restarts.Load() != 0 || env.restartOn.Load() != 0 {
		t.Fatalf("restart callback invoked by hook token: restart=%d restartOnly=%d", env.restarts.Load(), env.restartOn.Load())
	}
	if env.hooks.HasPending(taskB.ID) {
		t.Fatal("taskB unexpectedly has pending")
	}
	if tb, ok := env.store.Get(taskB.ID); !ok || tb.Status != model.TaskWaitingInput {
		t.Fatalf("taskB mutated: %+v ok=%v", tb, ok)
	}
}

// TestG6_PendingIsolationAcrossTasksAndCorrectTokenFlow 锁定 G6 正例与 pending 隔离：
// 两个任务可用相同 decision_id 并存 pending；按 task 归属分别决策互不串台；
// 请求体省略 task_id 时服务端从 token 派生归属；正确 token 在本任务可正常创建请求。
func TestG6_PendingIsolationAcrossTasksAndCorrectTokenFlow(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	taskA := seedG5G6WaitingTask(t, env, "g6-iso-a")
	taskB := seedG5G6WaitingTask(t, env, "g6-iso-b")
	tokA, err := env.hooks.IssueHookToken(taskA.ID, 1)
	if err != nil {
		t.Fatalf("issue token A: %v", err)
	}
	tokB, err := env.hooks.IssueHookToken(taskB.ID, 1)
	if err != nil {
		t.Fatalf("issue token B: %v", err)
	}
	adminHdr := env.hostHeader(t, auth.HostRoleAdmin)

	chA := env.doAsync("POST", "/internal/hook",
		`{"task_id":"`+taskA.ID+`","tool_name":"Bash","tool_use_id":"same-id","request_id":"iso-a"}`,
		map[string]string{"X-Pieqi-Hook-Token": tokA})
	waitG6Pending(t, env.hooks, taskA.ID)

	// tokenB 请求体故意不带 task_id：服务端必须从 token 派生 taskB。
	chB := env.doAsync("POST", "/internal/hook",
		`{"tool_name":"Edit","tool_use_id":"same-id","request_id":"iso-b","attempt":99}`,
		map[string]string{"X-Pieqi-Hook-Token": tokB})
	waitG6Pending(t, env.hooks, taskB.ID)

	// 先决 A，只影响 A；B 仍 pending。
	code, body := env.do(t, "POST", "/api/tasks/"+taskA.ID+"/intervene", `{"kind":"decision","decision_id":"same-id","choice":"approve"}`, adminHdr)
	if code != http.StatusOK {
		t.Fatalf("approve A = %d, want 200; body=%s", code, body)
	}
	resA := awaitG6HookResult(t, chA, 2*time.Second)
	var hrA core.HookResult
	_ = json.Unmarshal([]byte(resA.body), &hrA)
	if resA.code != http.StatusOK || hrA.PermissionDecision != "allow" {
		t.Fatalf("A result = code %d body %s, want 200 allow", resA.code, resA.body)
	}
	if env.hooks.HasPending(taskA.ID) || !env.hooks.HasPending(taskB.ID) {
		t.Fatal("pending isolation failed after resolving A")
	}

	// 再决 B 为 deny，token 派生归属与 attempt 校验必须命中 B。
	code, body = env.do(t, "POST", "/api/tasks/"+taskB.ID+"/intervene", `{"kind":"decision","decision_id":"same-id","choice":"deny"}`, adminHdr)
	if code != http.StatusOK {
		t.Fatalf("deny B = %d, want 200; body=%s", code, body)
	}
	resB := awaitG6HookResult(t, chB, 2*time.Second)
	var hrB core.HookResult
	_ = json.Unmarshal([]byte(resB.body), &hrB)
	if resB.code != http.StatusOK || hrB.PermissionDecision != "deny" {
		t.Fatalf("B result = code %d body %s, want 200 deny", resB.code, resB.body)
	}
	if env.hooks.HasPending(taskB.ID) {
		t.Fatal("pending remained after resolving B")
	}
	// 同一 token 仍可创建新的 create-only 请求（非一次性 token）。
	chB2 := env.doAsync("POST", "/internal/hook",
		`{"tool_name":"Read","tool_use_id":"c-next","request_id":"iso-b2"}`,
		map[string]string{"X-Pieqi-Hook-Token": tokB})
	waitG6Pending(t, env.hooks, taskB.ID)
	if code, body := env.do(t, "POST", "/api/tasks/"+taskB.ID+"/intervene", `{"kind":"decision","decision_id":"c-next","choice":"approve"}`, adminHdr); code != http.StatusOK {
		t.Fatalf("approve B second = %d, want 200; body=%s", code, body)
	}
	resB2 := awaitG6HookResult(t, chB2, 2*time.Second)
	var hrB2 core.HookResult
	_ = json.Unmarshal([]byte(resB2.body), &hrB2)
	if resB2.code != http.StatusOK || hrB2.PermissionDecision != "allow" {
		t.Fatalf("B second result = code %d body %s, want 200 allow", resB2.code, resB2.body)
	}
}

// TestG6_HookTokenRevokedOnTaskEndAndReusedTokenRejected 锁定 G6 的过期/已用面：
// 任务进入终态（cancel）后旧 hook token 立即失效、挂起请求被 deny 解除；
// 用已撤销 token 再发 create_request 必须 401。
func TestG6_HookTokenRevokedOnTaskEndAndReusedTokenRejected(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	task := seedG5G6WaitingTask(t, env, "g6-end")
	tok, err := env.hooks.IssueHookToken(task.ID, 1)
	if err != nil {
		t.Fatalf("issue hook token: %v", err)
	}
	adminHdr := env.hostHeader(t, auth.HostRoleAdmin)
	hookHdr := map[string]string{"X-Pieqi-Hook-Token": tok}

	ch := env.doAsync("POST", "/internal/hook",
		`{"task_id":"`+task.ID+`","tool_name":"Bash","tool_use_id":"c-end","request_id":"end-1"}`,
		hookHdr)
	waitG6Pending(t, env.hooks, task.ID)

	code, body := env.do(t, "POST", "/api/tasks/"+task.ID+"/cancel", "", adminHdr)
	if code != http.StatusOK {
		t.Fatalf("cancel task = %d, want 200; body=%s", code, body)
	}
	res := awaitG6HookResult(t, ch, 2*time.Second)
	if res.code != http.StatusOK {
		t.Fatalf("abandoned hook status = %d, want 200; body=%s", res.code, res.body)
	}
	var hr core.HookResult
	if err := json.Unmarshal([]byte(res.body), &hr); err != nil {
		t.Fatalf("decode abandoned hook: %v body=%s", err, res.body)
	}
	if hr.PermissionDecision != "deny" {
		t.Fatalf("abandoned hook decision = %q, want deny", hr.PermissionDecision)
	}
	if env.hooks.HasPending(task.ID) {
		t.Fatal("pending remained after task end")
	}
	if got, ok := env.store.Get(task.ID); !ok || got.Status != model.TaskCancelled {
		t.Fatalf("task status = %+v ok=%v, want cancelled", got, ok)
	}

	// 任务结束后旧 token 失效：新请求 401，且不产生 pending。
	code, body = env.do(t, "POST", "/internal/hook",
		`{"task_id":"`+task.ID+`","tool_name":"Bash","tool_use_id":"c-end-2","request_id":"end-2"}`,
		hookHdr)
	if code != http.StatusUnauthorized {
		t.Fatalf("revoked hook token = %d, want 401; body=%s", code, body)
	}
	if env.hooks.HasPending(task.ID) {
		t.Fatal("revoked hook token created pending")
	}
}
