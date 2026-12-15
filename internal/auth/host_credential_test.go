package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestHostCredentials_GeneratePersistAndRoles(t *testing.T) {
	root := t.TempDir()
	h, err := NewHostCredentials(root)
	if err != nil {
		t.Fatalf("NewHostCredentials: %v", err)
	}
	if _, err := os.Stat(HostCredentialsPath(root)); err != nil {
		t.Fatalf("credential file not created: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(HostCredentialsPath(root))
		if info.Mode().Perm() != 0600 {
			t.Fatalf("credential file mode = %v, want 0600", info.Mode().Perm())
		}
	}
	for _, role := range []string{HostRoleAdmin, HostRoleTunnel, HostRoleHealth} {
		tok, err := h.RoleToken(role)
		if err != nil || tok == "" {
			t.Fatalf("role %s token missing: %q err=%v", role, tok, err)
		}
		gotRole, ok := h.Validate(tok)
		if !ok || gotRole != role {
			t.Fatalf("Validate(%s token) = (%q,%v), want (%q,true)", role, gotRole, ok, role)
		}
	}
	if _, ok := h.Validate("host:admin:forged"); ok {
		t.Fatal("forged token must fail")
	}
	if _, ok := h.Validate(""); ok {
		t.Fatal("empty token must fail")
	}
	h2, err := NewHostCredentials(root)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	admin1, _ := h.RoleToken(HostRoleAdmin)
	admin2, _ := h2.RoleToken(HostRoleAdmin)
	if admin1 != admin2 {
		t.Fatal("reloaded credentials should derive the same admin token")
	}
	h3, err := NewHostCredentials(t.TempDir())
	if err != nil {
		t.Fatalf("other root: %v", err)
	}
	otherAdmin, _ := h3.RoleToken(HostRoleAdmin)
	if otherAdmin == admin1 {
		t.Fatal("different installs must not share host credentials")
	}
	if _, ok := h.Validate(otherAdmin); ok {
		t.Fatal("token from another install must not validate")
	}
}

func TestHostCredentials_CorruptFailsClosed(t *testing.T) {
	root := t.TempDir()
	path := HostCredentialsPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHostCredentials(root); err == nil {
		t.Fatal("corrupt host credential file must fail closed")
	}
}

func TestHostSessionBootstrapSingleUseAndTTL(t *testing.T) {
	now := time.Now()
	s := NewHostSessionStoreWithNow(func() time.Time { return now })
	code, err := s.IssueBootstrap(HostRoleAdmin, time.Minute)
	if err != nil || code == "" {
		t.Fatalf("issue bootstrap: %q %v", code, err)
	}
	session, role, ok := s.ExchangeBootstrap(code)
	if !ok || role != HostRoleAdmin || session == "" {
		t.Fatalf("exchange = (%q,%q,%v)", session, role, ok)
	}
	if _, _, ok := s.ExchangeBootstrap(code); ok {
		t.Fatal("bootstrap code must be single-use")
	}
	if r, ok := s.ValidateSession(session); !ok || r != HostRoleAdmin {
		t.Fatalf("session should validate as admin: %q %v", r, ok)
	}
	expired, _ := s.IssueBootstrap(HostRoleAdmin, time.Second)
	now = now.Add(2 * time.Second)
	if _, _, ok := s.ExchangeBootstrap(expired); ok {
		t.Fatal("expired bootstrap must be rejected")
	}
}

func hostTestService(t *testing.T) (*Service, *HostCredentials) {
	t.Helper()
	creds, err := NewHostCredentials(t.TempDir())
	if err != nil {
		t.Fatalf("host creds: %v", err)
	}
	bindings, err := NewBindingStore(filepath.Join(t.TempDir(), "b.json"))
	if err != nil {
		t.Fatalf("binding store: %v", err)
	}
	svc := &Service{
		Debug:           NewDebugSwitch(false),
		Bindings:        bindings,
		Tokens:          NewTokenStore(),
		Limiter:         NewIPLimiter(1000, time.Minute),
		HostCredentials: creds,
		HostSessions:    NewHostSessionStore(),
	}
	return svc, creds
}

func hostReq(ip, method, path string, header string, val string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = ip + ":1234"
	if header != "" {
		req.Header.Set(header, val)
	}
	return req
}

func TestMW_HostCredentialRoles(t *testing.T) {
	svc, creds := hostTestService(t)
	admin, _ := creds.RoleToken(HostRoleAdmin)
	health, _ := creds.RoleToken(HostRoleHealth)
	tunnel, _ := creds.RoleToken(HostRoleTunnel)

	mw := svc.ExternalAuthMiddleware()
	if got := runWithMW(mw, hostReq("127.0.0.1", "GET", "/x", "", "")); got != 401 {
		t.Fatalf("loopback anonymous = %d, want 401", got)
	}
	if got := runWithMW(mw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, admin)); got != 200 {
		t.Fatalf("host admin header = %d, want 200", got)
	}
	if got := runWithMW(mw, hostReq("127.0.0.1", "GET", "/x", "Authorization", "Bearer "+admin)); got != 200 {
		t.Fatalf("host admin bearer = %d, want 200", got)
	}
	if got := runWithMW(mw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, health)); got != 403 {
		t.Fatalf("host health on business = %d, want 403", got)
	}
	if got := runWithMW(mw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, tunnel)); got != 401 {
		t.Fatalf("host tunnel alone = %d, want 401", got)
	}
	tok, _ := svc.Tokens.Issue(time.Minute)
	req := hostReq("127.0.0.1", "GET", "/x?token="+tok, HostCredentialHeader, tunnel)
	if got := runWithMW(mw, req); got != 200 {
		t.Fatalf("tunnel + remote token = %d, want 200", got)
	}
	if got := runWithMW(mw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, "host:admin:bad")); got != 401 {
		t.Fatalf("invalid host cred = %d, want 401", got)
	}

	rmw := svc.ReadyAuthMiddleware()
	if got := runWithMW(rmw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, health)); got != 200 {
		t.Fatalf("ready health = %d, want 200", got)
	}
	if got := runWithMW(rmw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, admin)); got != 403 {
		t.Fatalf("ready admin = %d, want 403", got)
	}
	if got := runWithMW(rmw, hostReq("127.0.0.1", "GET", "/x", "", "")); got != 401 {
		t.Fatalf("ready anonymous = %d, want 401", got)
	}

	bmw := svc.BindOpGateMiddleware()
	if got := runWithMW(bmw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, admin)); got != 200 {
		t.Fatalf("bind admin = %d, want 200", got)
	}
	if got := runWithMW(bmw, hostReq("127.0.0.1", "GET", "/x", HostCredentialHeader, health)); got != 403 {
		t.Fatalf("bind health = %d, want 403", got)
	}
	if got := runWithMW(bmw, hostReq("127.0.0.1", "GET", "/x", "", "")); got != 401 {
		t.Fatalf("bind anonymous = %d, want 401", got)
	}
}

func TestHostBootstrapCookieAndRedaction(t *testing.T) {
	svc, _ := hostTestService(t)
	code, err := svc.HostSessions.IssueBootstrap(HostRoleAdmin, time.Minute)
	if err != nil {
		t.Fatalf("issue bootstrap: %v", err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RedactTokenQueryMiddleware())
	r.GET("/__host_bootstrap", svc.HostBootstrapHandler)
	r.GET("/x", svc.ExternalAuthMiddleware(), func(c *gin.Context) {
		c.String(http.StatusOK, c.Request.URL.RawQuery)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/__host_bootstrap?token="+code, nil)
	req.RemoteAddr = "127.0.0.1:1234"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("bootstrap status = %d body=%s", w.Code, w.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == HostSessionCookie {
			sessionCookie = ck
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatal("bootstrap did not set host session cookie")
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags wrong: %+v", sessionCookie)
	}
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest("GET", "/__host_bootstrap?token="+code, nil))
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("replayed bootstrap = %d, want 401", w2.Code)
	}

	req3 := httptest.NewRequest("GET", "/x?token=SHOULD_NOT_LEAK", nil)
	req3.RemoteAddr = "127.0.0.1:1234"
	req3.AddCookie(sessionCookie)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("session cookie access = %d, want 200", w3.Code)
	}
	if strings.Contains(w3.Body.String(), "SHOULD_NOT_LEAK") || !strings.Contains(w3.Body.String(), "REDACTED") {
		t.Fatalf("token query not redacted: %q", w3.Body.String())
	}
	remoteTok, _ := svc.Tokens.Issue(time.Minute)
	req4 := httptest.NewRequest("GET", "/x?token="+remoteTok, nil)
	req4.RemoteAddr = "4.4.4.4:1234"
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK {
		t.Fatalf("remote token after redaction = %d, want 200", w4.Code)
	}
	if strings.Contains(w4.Body.String(), remoteTok) {
		t.Fatal("remote token leaked into handler-visible URL")
	}
}

func TestHostSessionStore_ExpiredEntriesCleaned(t *testing.T) {
	now := time.Now()
	s := NewHostSessionStoreWithNow(func() time.Time { return now })

	// 过期 bootstrap 换发失败且条目已被删除。
	code, _ := s.IssueBootstrap(HostRoleAdmin, time.Second)
	now = now.Add(2 * time.Second)
	if _, _, ok := s.ExchangeBootstrap(code); ok {
		t.Fatal("expired bootstrap must fail")
	}
	s.mu.Lock()
	bootstrapCount := len(s.bootstraps)
	s.mu.Unlock()
	if bootstrapCount != 0 {
		t.Fatalf("expired bootstrap should be cleaned, still have %d", bootstrapCount)
	}

	// 过期 session 校验失败且条目已被删除。
	sess, _ := s.IssueSession(HostRoleAdmin, time.Second)
	now = now.Add(2 * time.Second)
	if _, ok := s.ValidateSession(sess); ok {
		t.Fatal("expired session must fail")
	}
	s.mu.Lock()
	sessionCount := len(s.sessions)
	s.mu.Unlock()
	if sessionCount != 0 {
		t.Fatalf("expired session should be cleaned, still have %d", sessionCount)
	}

	// IssueBootstrap/IssueSession 时顺带清理过期项。
	oldCode, _ := s.IssueBootstrap(HostRoleAdmin, time.Second)
	oldSess, _ := s.IssueSession(HostRoleAdmin, time.Second)
	now = now.Add(2 * time.Second)
	newCode, _ := s.IssueBootstrap(HostRoleAdmin, time.Minute)
	s.mu.Lock()
	_, oldCodeExists := s.bootstraps[oldCode]
	_, oldSessExists := s.sessions[oldSess]
	_, newCodeExists := s.bootstraps[newCode]
	s.mu.Unlock()
	if oldCodeExists || oldSessExists || !newCodeExists {
		t.Fatalf("IssueBootstrap cleanup wrong: oldCode=%v oldSess=%v newCode=%v", oldCodeExists, oldSessExists, newCodeExists)
	}

	// ExchangeBootstrap 时顺带清理其它过期项。
	validCode, _ := s.IssueBootstrap(HostRoleAdmin, time.Minute)
	expiredSess, _ := s.IssueSession(HostRoleAdmin, time.Second)
	now = now.Add(2 * time.Second)
	if _, _, ok := s.ExchangeBootstrap(validCode); !ok {
		t.Fatal("valid bootstrap should exchange")
	}
	s.mu.Lock()
	_, expiredSessExists := s.sessions[expiredSess]
	s.mu.Unlock()
	if expiredSessExists {
		t.Fatal("ExchangeBootstrap should clean expired sessions")
	}

	// ValidateSession 时顺带清理过期 bootstrap。
	validSess, _ := s.IssueSession(HostRoleAdmin, time.Minute)
	expiredCode, _ := s.IssueBootstrap(HostRoleAdmin, time.Second)
	now = now.Add(2 * time.Second)
	if _, ok := s.ValidateSession(validSess); !ok {
		t.Fatal("valid session should validate")
	}
	s.mu.Lock()
	_, expiredCodeExists := s.bootstraps[expiredCode]
	s.mu.Unlock()
	if expiredCodeExists {
		t.Fatal("ValidateSession should clean expired bootstraps")
	}
}

func TestHostBootstrapCookieSecureConditional(t *testing.T) {
	svc, _ := hostTestService(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/__host_bootstrap", svc.HostBootstrapHandler)

	getCookie := func(req *http.Request) *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Fatalf("bootstrap status = %d body=%s", w.Code, w.Body.String())
		}
		for _, ck := range w.Result().Cookies() {
			if ck.Name == HostSessionCookie {
				return ck
			}
		}
		t.Fatal("missing host session cookie")
		return nil
	}

	code1, _ := svc.HostSessions.IssueBootstrap(HostRoleAdmin, time.Minute)
	plainReq := httptest.NewRequest("GET", "http://127.0.0.1:3000/__host_bootstrap?token="+code1, nil)
	plainCookie := getCookie(plainReq)
	if plainCookie.Secure {
		t.Fatal("plain local HTTP cookie should not be Secure")
	}

	code2, _ := svc.HostSessions.IssueBootstrap(HostRoleAdmin, time.Minute)
	fwdReq := httptest.NewRequest("GET", "http://127.0.0.1:3000/__host_bootstrap?token="+code2, nil)
	fwdReq.Header.Set("X-Forwarded-Proto", "https")
	fwdCookie := getCookie(fwdReq)
	if !fwdCookie.Secure {
		t.Fatal("X-Forwarded-Proto: https cookie must be Secure")
	}

	code3, _ := svc.HostSessions.IssueBootstrap(HostRoleAdmin, time.Minute)
	tlsReq := httptest.NewRequest("GET", "https://example.com/__host_bootstrap?token="+code3, nil)
	tlsCookie := getCookie(tlsReq)
	if !tlsCookie.Secure {
		t.Fatal("TLS request cookie must be Secure")
	}
}
