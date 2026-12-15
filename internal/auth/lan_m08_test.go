package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestExternalAuth_LANCredentialAndCookieSecureConditional(t *testing.T) {
	svc, _ := hostTestService(t)
	tok, err := svc.Tokens.Issue(time.Minute)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RedactTokenQueryMiddleware())
	r.GET("/api/tasks", svc.ExternalAuthMiddleware(), func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	do := func(remoteAddr, rawURL string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", rawURL, nil)
		req.RemoteAddr = remoteAddr
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// loopback 匿名与 LAN 匿名一律 401。
	if w := do("127.0.0.1:1234", "/api/tasks", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("loopback anonymous = %d, want 401", w.Code)
	}
	if w := do("192.168.1.50:1234", "/api/tasks", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("LAN anonymous = %d, want 401", w.Code)
	}

	// LAN 来源带有效外链 token 可访问业务 API；HTTP LAN cookie 不强制 Secure。
	w := do("192.168.1.50:1234", "/api/tasks?token="+tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("LAN with token = %d, want 200 body=%s", w.Code, w.Body.String())
	}
	var cookie *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == tunnelTokenCookie {
			cookie = ck
		}
	}
	if cookie == nil || cookie.Value != tok {
		t.Fatalf("missing/invalid %s cookie: %+v", tunnelTokenCookie, cookie)
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie must keep HttpOnly/SameSite: %+v", cookie)
	}
	if cookie.Secure {
		t.Fatalf("HTTP LAN cookie must not be Secure (browser would not resend): %+v", cookie)
	}

	// HTTPS（X-Forwarded-Proto）下必须 Secure。
	w2 := do("192.168.1.50:1234", "/api/tasks?token="+tok, map[string]string{"X-Forwarded-Proto": "https"})
	if w2.Code != http.StatusOK {
		t.Fatalf("LAN HTTPS forward with token = %d, want 200", w2.Code)
	}
	var cookie2 *http.Cookie
	for _, ck := range w2.Result().Cookies() {
		if ck.Name == tunnelTokenCookie {
			cookie2 = ck
		}
	}
	if cookie2 == nil || !cookie2.Secure {
		t.Fatalf("HTTPS-forwarded cookie must be Secure: %+v", cookie2)
	}

	// 直接 TLS 请求同样 Secure。
	w3 := do("192.168.1.50:1234", "https://192.168.1.50:3000/api/tasks?token="+tok, nil)
	if w3.Code != http.StatusOK {
		t.Fatalf("TLS LAN with token = %d, want 200", w3.Code)
	}
	var cookie3 *http.Cookie
	for _, ck := range w3.Result().Cookies() {
		if ck.Name == tunnelTokenCookie {
			cookie3 = ck
		}
	}
	if cookie3 == nil || !cookie3.Secure {
		t.Fatalf("TLS cookie must be Secure: %+v", cookie3)
	}
}
