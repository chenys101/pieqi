package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// 宿主凭据（M0-2b）。设计见 docs/notes/sandbox-host-credential-design.md：
// loopback 不是认证边界；主秘密仅宿主可读，按角色派生 admin/tunnel/health；
// 本机 UI/PWA 用一次性 bootstrap 换 HttpOnly 会话 cookie；hook:<attempt> 由
// core.HookService 单独管理（M0-4）。

const (
	HostRoleAdmin  = "admin"
	HostRoleTunnel = "tunnel"
	HostRoleHealth = "health"

	HostCredentialHeader = "X-Pieqi-Host-Credential"
	HostSessionCookie    = "pieqi_host_session"

	hostCredentialVersion   = 1
	hostSessionDefaultTTL   = 12 * time.Hour
	hostBootstrapDefaultTTL = 60 * time.Second
)

type hostCredentialFile struct {
	Version int    `json:"version"`
	Master  string `json:"master"`
}

// HostCredentials 宿主主凭据与角色派生令牌。并发安全。
type HostCredentials struct {
	path   string
	master []byte
	mu     sync.RWMutex
	tokens map[string]string
}

// HostCredentialsPath 返回给定 dataRoot 下的主凭据文件路径。
func HostCredentialsPath(dataRoot string) string {
	return filepath.Join(dataRoot, "secrets", "host_credential.json")
}

// NewHostCredentials 打开或首次生成宿主主凭据。dataRoot 为空即报错（fail-closed）。
func NewHostCredentials(dataRoot string) (*HostCredentials, error) {
	dataRoot = strings.TrimSpace(dataRoot)
	if dataRoot == "" {
		return nil, fmt.Errorf("host credentials: dataRoot is required")
	}
	path := HostCredentialsPath(dataRoot)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("host credentials: mkdir %s: %w", dir, err)
	}
	var master []byte
	data, err := os.ReadFile(path)
	switch {
	case err == nil && len(data) > 0:
		var f hostCredentialFile
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("host credentials: parse %s: %w", path, err)
		}
		if f.Version != hostCredentialVersion {
			return nil, fmt.Errorf("host credentials: unsupported version %d", f.Version)
		}
		decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(f.Master))
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("host credentials: invalid master in %s", path)
		}
		master = decoded
	case err != nil && !os.IsNotExist(err):
		return nil, fmt.Errorf("host credentials: read %s: %w", path, err)
	default:
		master = make([]byte, 32)
		if _, err := rand.Read(master); err != nil {
			return nil, fmt.Errorf("host credentials: generate master: %w", err)
		}
		if err := writeHostCredentialFile(path, master); err != nil {
			return nil, err
		}
	}
	h := &HostCredentials{path: path, master: master, tokens: make(map[string]string, 3)}
	for _, role := range []string{HostRoleAdmin, HostRoleTunnel, HostRoleHealth} {
		h.tokens[role] = h.deriveLocked(role)
	}
	return h, nil
}

func writeHostCredentialFile(path string, master []byte) error {
	payload, err := json.MarshalIndent(hostCredentialFile{
		Version: hostCredentialVersion,
		Master:  base64.RawURLEncoding.EncodeToString(master),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("host credentials: marshal: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0600); err != nil {
		return fmt.Errorf("host credentials: write tmp: %w", err)
	}
	_ = os.Chmod(tmp, 0600)
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("host credentials: rename: %w", err)
	}
	_ = os.Chmod(path, 0600)
	return nil
}

func (h *HostCredentials) deriveLocked(role string) string {
	mac := hmac.New(sha256.New, h.master)
	mac.Write([]byte("pieqi-host-role:" + role + ":" + fmt.Sprintf("%d", hostCredentialVersion)))
	sum := mac.Sum(nil)
	return "host:" + role + ":" + base64.RawURLEncoding.EncodeToString(sum)
}

// RoleToken 返回指定角色的完整凭据串（仅宿主内存/受控子进程 env 使用；不落日志）。
func (h *HostCredentials) RoleToken(role string) (string, error) {
	if h == nil {
		return "", fmt.Errorf("host credentials not configured")
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	tok, ok := h.tokens[role]
	if !ok {
		return "", fmt.Errorf("unknown host role %q", role)
	}
	return tok, nil
}

// Validate 常量时间校验宿主凭据，成功返回角色。
func (h *HostCredentials) Validate(token string) (string, bool) {
	if h == nil || token == "" {
		return "", false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for role, expected := range h.tokens {
		if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1 {
			return role, true
		}
	}
	return "", false
}

// Path 返回主凭据文件路径（doctor/测试用）。
func (h *HostCredentials) Path() string {
	if h == nil {
		return ""
	}
	return h.path
}

type hostSessionEntry struct {
	role    string
	expires time.Time
}

// HostSessionStore 管理一次性 bootstrap code 与 HttpOnly 会话（仅宿主内存）。
type HostSessionStore struct {
	mu         sync.Mutex
	now        func() time.Time
	bootstraps map[string]hostSessionEntry
	sessions   map[string]hostSessionEntry
}

func NewHostSessionStore() *HostSessionStore {
	return NewHostSessionStoreWithNow(time.Now)
}

func NewHostSessionStoreWithNow(now func() time.Time) *HostSessionStore {
	if now == nil {
		now = time.Now
	}
	return &HostSessionStore{
		now:        now,
		bootstraps: make(map[string]hostSessionEntry),
		sessions:   make(map[string]hostSessionEntry),
	}
}

// IssueBootstrap 生成一次性短 TTL bootstrap code（仅 admin 角色）。
func (s *HostSessionStore) IssueBootstrap(role string, ttl time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("host sessions not configured")
	}
	if role == "" {
		role = HostRoleAdmin
	}
	if role != HostRoleAdmin {
		return "", fmt.Errorf("bootstrap only issues admin sessions, got %q", role)
	}
	if ttl <= 0 {
		ttl = hostBootstrapDefaultTTL
	}
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	s.mu.Lock()
	s.cleanupExpiredLocked(now)
	s.bootstraps[tok] = hostSessionEntry{role: role, expires: now.Add(ttl)}
	s.mu.Unlock()
	return tok, nil
}

// IssueSession 直接签发会话（测试/受控本机用）。
func (s *HostSessionStore) IssueSession(role string, ttl time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("host sessions not configured")
	}
	if role == "" {
		role = HostRoleAdmin
	}
	if ttl <= 0 {
		ttl = hostSessionDefaultTTL
	}
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	s.mu.Lock()
	s.cleanupExpiredLocked(now)
	s.sessions[tok] = hostSessionEntry{role: role, expires: now.Add(ttl)}
	s.mu.Unlock()
	return tok, nil
}

// cleanupExpiredLocked 顺带清理过期 bootstrap / session，避免未访问条目常驻内存。
// 调用方需持 s.mu。
func (s *HostSessionStore) cleanupExpiredLocked(now time.Time) {
	for k, v := range s.bootstraps {
		if now.After(v.expires) {
			delete(s.bootstraps, k)
		}
	}
	for k, v := range s.sessions {
		if now.After(v.expires) {
			delete(s.sessions, k)
		}
	}
}

// ExchangeBootstrap 消费一次性 code（无论成功失败都删除），换发会话 token。
func (s *HostSessionStore) ExchangeBootstrap(code string) (sessionToken, role string, ok bool) {
	if s == nil || code == "" {
		return "", "", false
	}
	now := s.now()
	s.mu.Lock()
	s.cleanupExpiredLocked(now)
	entry, exists := s.bootstraps[code]
	delete(s.bootstraps, code)
	if !exists || now.After(entry.expires) {
		s.mu.Unlock()
		return "", "", false
	}
	session, err := randomToken()
	if err != nil {
		s.mu.Unlock()
		return "", "", false
	}
	s.sessions[session] = hostSessionEntry{role: entry.role, expires: now.Add(hostSessionDefaultTTL)}
	s.mu.Unlock()
	return session, entry.role, true
}

// ValidateSession 校验会话 cookie。
func (s *HostSessionStore) ValidateSession(tok string) (string, bool) {
	if s == nil || tok == "" {
		return "", false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupExpiredLocked(now)
	entry, ok := s.sessions[tok]
	if !ok || now.After(entry.expires) {
		delete(s.sessions, tok)
		return "", false
	}
	return entry.role, true
}

// isSecureRequest 判断请求是否经 HTTPS（直接 TLS、URL scheme 或可信转发头
// X-Forwarded-Proto: https）。用于条件设置 cookie Secure：LAN HTTP 为 false，
// 经隧道 HTTPS 回源为 true（M0-8）。
func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.URL.Scheme), "https") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func hostCredentialFromRequest(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	if tok := strings.TrimSpace(r.Header.Get(HostCredentialHeader)); tok != "" {
		return tok, true
	}
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(authz, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if strings.HasPrefix(tok, "host:") {
			return tok, true
		}
	}
	return "", false
}

// authenticateHost 校验宿主凭据或本机会话 cookie。present 表示请求声称了宿主身份
// （含无效凭据），调用方据此 fail-closed 返回 401/403。
func (s *Service) authenticateHost(c *gin.Context) (role, method string, present, ok bool) {
	if tok, has := hostCredentialFromRequest(c.Request); has {
		if s == nil || s.HostCredentials == nil {
			return "", "", true, false
		}
		r, valid := s.HostCredentials.Validate(tok)
		if !valid {
			return "", "", true, false
		}
		return r, "host_" + r, true, true
	}
	if ck, err := c.Cookie(HostSessionCookie); err == nil && ck != "" {
		if s != nil && s.HostSessions != nil {
			if r, valid := s.HostSessions.ValidateSession(ck); valid {
				return r, "host_session", true, true
			}
			return "", "", true, false
		}
	}
	return "", "", false, false
}

// HostBootstrapHandler 一次性 bootstrap code → HttpOnly; SameSite=Strict 会话 cookie。
func (s *Service) HostBootstrapHandler(c *gin.Context) {
	code := originalTokenFromContext(c)
	if code == "" {
		code = c.Query("token")
	}
	if code == "" {
		code = c.Query("code")
	}
	if s == nil || s.HostSessions == nil || code == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired bootstrap code"})
		return
	}
	session, role, ok := s.HostSessions.ExchangeBootstrap(code)
	if !ok || role != HostRoleAdmin {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired bootstrap code"})
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     HostSessionCookie,
		Value:    session,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(c.Request),
		SameSite: http.SameSiteStrictMode,
	})
	s.audit(c, "host.bootstrap", AuditEvent{TokenOK: true, IdentityOK: true, AuthMethod: "host_bootstrap"})
	c.Redirect(http.StatusFound, "/")
}

// --- URL ?token= 访问日志脱敏 ---

const (
	originalTokenContextKey    = "pieqi.original_token_query"
	originalRawQueryContextKey = "pieqi.original_raw_query"
)

// RedactTokenQueryMiddleware 在访问日志/错误信息看到 URL 之前，把 ?token= 值替换为
// REDACTED；原值只放 gin context 供认证/bootstrap/preview 跳转使用，绝不写日志。
func RedactTokenQueryMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := c.Request.URL.RawQuery
		if raw != "" {
			if _, ok := c.Get(originalRawQueryContextKey); !ok {
				c.Set(originalRawQueryContextKey, raw)
			}
			if vals, err := url.ParseQuery(raw); err == nil {
				if toks, ok := vals["token"]; ok && len(toks) > 0 {
					if toks[0] != "REDACTED" {
						c.Set(originalTokenContextKey, toks[0])
					}
					vals["token"] = []string{"REDACTED"}
					c.Request.URL.RawQuery = vals.Encode()
				}
			}
		}
		c.Next()
	}
}

// OriginalRawQueryFromContext 返回脱敏前的原始 query（仅供需要原样转发的内部逻辑，
// 如 preview 旧路径 302 跳转；不得写日志/事件/错误信息）。
func OriginalRawQueryFromContext(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(originalRawQueryContextKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func originalTokenFromContext(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(originalTokenContextKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
