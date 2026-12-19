package api

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"pieqi/internal/auth"
)

// TestG5Lean_SandboxIdentityCannotCallManagementEndpoints 锁定档 A 的 G5 最小适配：
//   - 非沙箱 loopback 回到 main 行为（匿名放行，无需宿主凭据）；
//   - 携带沙箱身份头的请求不得触达管理/绑定端点（401/403），且不产生副作用；
//   - 沙箱身份头对普通业务端点无影响（边界只在管理面）。
func TestG5Lean_SandboxIdentityCannotCallManagementEndpoints(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	before := srv.settings.Get()

	// 非沙箱 loopback：main 语义，匿名可读业务 API。
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("anonymous loopback GET /api/tasks = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	// 沙箱身份 + 管理端点：一律 403。
	sandboxHeaders := map[string]string{
		auth.SandboxIdentityHeader: "attempt-1",
	}
	management := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPatch, "/api/settings", `{"auto_approve_l0":true}`},
		{http.MethodPost, "/api/admin/restart", `{}`},
		{http.MethodPost, "/api/auth/bind", `{"openid":"ou_evil"}`},
		{http.MethodPost, "/api/bots", `{"channel":"lark","name":"evil"}`},
		{http.MethodPost, "/api/larkreg/start", `{}`},
	}
	for _, tc := range management {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Content-Type", "application/json")
		for k, v := range sandboxHeaders {
			req.Header.Set(k, v)
		}
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
			t.Fatalf("sandbox %s %s = %d, want 401/403; body=%s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// 无副作用。
	if got := srv.settings.Get(); !reflect.DeepEqual(got, before) {
		t.Fatalf("settings mutated: before=%+v after=%+v", before, got)
	}

	// 沙箱身份头对普通业务端点无影响。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set(auth.SandboxIdentityHeader, "attempt-1")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("sandbox GET /api/tasks = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}
