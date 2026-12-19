package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func setupHostAuthAPITest(t *testing.T) (*Server, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store, _ := core.NewTaskStore(apiTestTempDir(t))
	bus := core.NewEventBus()
	hooks := core.NewHookService(5 * time.Second)
	wm := core.NewWorktreeManager(zap.NewNop(), apiTestTempDir(t))
	runner := core.NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	cfg := &config.Config{}
	cfg.API.Enabled = true
	srv := NewServer(cfg, store, runner, hooks, bus, nil, nil)
	svc := newAuthSvcForTest(t)
	srv.SetAuth(svc, nil)
	settings, err := core.NewSettingsStore("")
	if err != nil {
		t.Fatalf("settings store: %v", err)
	}
	srv.SetSettingsStore(settings)
	r := gin.New()
	r.Use(auth.RedactTokenQueryMiddleware())
	srv.Register(r)
	return srv, r
}

func adminHeader(t *testing.T, svc *auth.Service) (string, string) {
	t.Helper()
	tok, err := svc.HostCredentials.RoleToken(auth.HostRoleAdmin)
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}
	return auth.HostCredentialHeader, tok
}

func TestAPI_LoopbackAnonymousRejectedAndHostAdminAllowed(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	// loopback 匿名 mutation/read 全部拒绝（M0-2b 移除回环放行）。
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/tasks"},
		{"PATCH", "/api/settings"},
		{"POST", "/api/tasks/t1/intervene"},
		{"GET", "/api/admin/restart"},
		{"GET", "/api/settings"},
		{"GET", "/api/auth/status"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
			t.Fatalf("%s %s loopback anonymous = %d, want 401/403", tc.method, tc.path, w.Code)
		}
	}
	// host:admin 放行业务 API / 设置读取。
	h, tok := adminHeader(t, srv.auth)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/tasks"},
		{"GET", "/api/settings"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set(h, tok)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s with host admin = %d body=%s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	// PATCH /api/settings with host admin accepted (valid body).
	req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(`{"dnd_enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set(h, tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH /api/settings with host admin = %d body=%s", w.Code, w.Body.String())
	}
	// 管理 API 只接受 host:admin：health/tunnel 均拒绝。
	healthTok, _ := srv.auth.HostCredentials.RoleToken(auth.HostRoleHealth)
	req2 := httptest.NewRequest("GET", "/api/admin/restart", nil)
	req2.RemoteAddr = "127.0.0.1:1234"
	req2.Header.Set(auth.HostCredentialHeader, healthTok)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("admin API with health cred = %d, want 403", w2.Code)
	}
}

func TestAPI_ReadyOnlyAcceptsHealth(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	healthTok, _ := srv.auth.HostCredentials.RoleToken(auth.HostRoleHealth)
	adminTok, _ := srv.auth.HostCredentials.RoleToken(auth.HostRoleAdmin)

	req := httptest.NewRequest("GET", "/ready", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("/ready anonymous = %d, want 401", w.Code)
	}
	req = httptest.NewRequest("GET", "/ready", nil)
	req.Header.Set(auth.HostCredentialHeader, healthTok)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("/ready health = %d, want 200", w.Code)
	}
	req = httptest.NewRequest("GET", "/ready", nil)
	req.Header.Set(auth.HostCredentialHeader, adminTok)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("/ready admin = %d, want 403", w.Code)
	}
}

func TestAPI_TunnelCredentialDoesNotReplaceRemoteAuth(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	tunnelTok, _ := srv.auth.HostCredentials.RoleToken(auth.HostRoleTunnel)

	req := httptest.NewRequest("GET", "/api/tasks", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set(auth.HostCredentialHeader, tunnelTok)
	req.Header.Set("CF-Connecting-IP", "4.4.4.4")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("tunnel cred alone = %d, want 401", w.Code)
	}
	remoteTok, _ := srv.auth.Tokens.Issue(time.Minute)
	req2 := httptest.NewRequest("GET", "/api/tasks?token="+remoteTok, nil)
	req2.RemoteAddr = "127.0.0.1:1234"
	req2.Header.Set(auth.HostCredentialHeader, tunnelTok)
	req2.Header.Set("CF-Connecting-IP", "4.4.4.4")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("tunnel cred + remote token = %d body=%s", w2.Code, w2.Body.String())
	}
}

func TestAPI_HostBootstrapCookieFlow(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	code, err := srv.auth.HostSessions.IssueBootstrap(auth.HostRoleAdmin, time.Minute)
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	req := httptest.NewRequest("GET", "/__host_bootstrap?token="+code, nil)
	req.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("bootstrap status = %d body=%s", w.Code, w.Body.String())
	}
	var cookie *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == auth.HostSessionCookie {
			cookie = ck
		}
	}
	if cookie == nil || cookie.Value == "" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("bad session cookie: %+v", cookie)
	}
	// cookie 访问业务 API 成功。
	req2 := httptest.NewRequest("GET", "/api/tasks", nil)
	req2.RemoteAddr = "127.0.0.1:1234"
	req2.AddCookie(cookie)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("session cookie GET /api/tasks = %d body=%s", w2.Code, w2.Body.String())
	}
}

func TestAPI_RemoteTokenCanInterveneButLoopbackAnonymousRejected(t *testing.T) {
	srv, r := setupHostAuthAPITest(t)
	tok, err := srv.auth.Tokens.Issue(time.Minute)
	if err != nil {
		t.Fatalf("issue remote token: %v", err)
	}
	body := `{"kind":"decision","decision_id":"d1","choice":"approve"}`
	// 远程人类凭据（外链 token）可进入 intervene 链路；无 t1 任务应为 404，不是 401/403。
	req := httptest.NewRequest("POST", "/api/tasks/t1/intervene?token="+tok, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "4.4.4.4:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden {
		t.Fatalf("remote token intervene = %d, want passed auth (404 expected) body=%s", w.Code, w.Body.String())
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("remote token intervene = %d, want 404 (task t1 absent) body=%s", w.Code, w.Body.String())
	}
	// loopback 匿名仍 401。
	req2 := httptest.NewRequest("POST", "/api/tasks/t1/intervene", strings.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.RemoteAddr = "127.0.0.1:1234"
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("loopback anonymous intervene = %d, want 401", w2.Code)
	}
}
