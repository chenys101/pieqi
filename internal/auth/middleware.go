package auth

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Service is the top-level auth facade wired into the gin router. Holds
// all subsystems and exposes the four middleware factories.
type Service struct {
	Debug    *DebugSwitch
	Bindings *BindingStore
	Tokens   *TokenStore
	Limiter  *IPLimiter
	Audit    *AuditLogger
	// Access 是 Cloudflare Access 的源站侧 JWT 校验器；nil = 未启用。
	Access *AccessVerifier
	// HostCredentials 宿主主凭据（M0-2b）；nil = 未接线，宿主凭据一律校验失败（fail-closed）。
	HostCredentials *HostCredentials
	// HostSessions 本机 UI/PWA 一次性 bootstrap / HttpOnly 会话存储；nil = 未接线。
	HostSessions *HostSessionStore
	// TokenDisabled 关闭「外链 ?token=」这道凭据（Access-only 模式）。
	//
	// 取反命名是为了让零值语义正确：Service 到处以结构体字面量构造，
	// 零值必须保持"token 可用"以兼容既有行为与测试。只有显式置 true
	// （配置 cloudflare_access.token_fallback=false）才关掉它。
	//
	// ⚠️ Access 与 token 同时关闭 = 外网无任何凭据通道 → 中间件一律 401
	// （deny-by-default），启动时另打 WARN。
	TokenDisabled bool
}

// accessEmailContextKey 保存 Access 校验通过后的身份邮箱，供下游 handler 审计。
const accessEmailContextKey = "auth.access_email"

// AccessEmailFrom 取当前请求经 Cloudflare Access 验证出的身份邮箱（可能为空）。
func AccessEmailFrom(c *gin.Context) string {
	if v, ok := c.Get(accessEmailContextKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// ExternalAuthMiddleware enforces external access control. Order:
// debug → internal → rate-limit-blacklist → Cloudflare Access → tunnel token.
//
// Auth policy:
//   - 内网直连 / 本机进程 → 全放行（见 IsInternalRequest，其可信性依赖
//     ClientIP 的转发头信任纪律）。
//   - 外网 → 两道凭据通道，任一通过即可：
//     ① Cloudflare Access：源站自行验签 Cf-Access-Jwt-Assertion（RS256 +
//     aud/iss/exp）。这是**密码学**判定，与来源 IP 无关，故不受转发头
//     影响。域名固定后证书会进 CT 日志（可被公开枚举），Access 是把
//     "谁发现域名谁能进"变成"按人授权、可随时撤销"的正确姿势。
//     ② 外链 ?token=（32 位随机、内存态、随隧道重启轮换）：作为兜底保留，
//     可用 cloudflare_access.token_fallback=false 关掉走 Access-only。
//
// 两道都关掉时外网一律 401（deny-by-default），不会出现"裸奔"。
//
// 历史上 external 曾要求 X-Feishu-Openid 身份，2026-08 起身份判定已移出
// HTTP 层（现在只用于 IM 隧道命令，见 core.Bridge.handleTunnelCommand）。
func (s *Service) ExternalAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.Debug != nil && s.Debug.BypassAll() {
			s.audit(c, "biz.api", AuditEvent{TokenOK: true, IdentityOK: true, Debug: true, AuthMethod: "debug"})
			c.Next()
			return
		}

		// M0-2b：loopback 不再直接放行。先看宿主凭据/本机会话 cookie。
		// 角色语义：
		//   - host:admin / 本机会话 → 业务+管理 API 放行；
		//   - host:health → 仅 /ready，业务 API 拒绝；
		//   - host:tunnel → 仅作回源附加证明，仍必须继续通过远程用户凭据。
		role, hostMethod, hostPresent, hostOK := s.authenticateHost(c)
		if hostPresent {
			if !hostOK {
				s.audit(c, "biz.api.token_fail", AuditEvent{AuthMethod: "host_invalid"})
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid host credential"})
				return
			}
			switch role {
			case HostRoleAdmin:
				s.audit(c, "biz.api", AuditEvent{TokenOK: true, IdentityOK: true, AuthMethod: hostMethod})
				c.Next()
				return
			case HostRoleHealth:
				s.audit(c, "biz.api.token_fail", AuditEvent{AuthMethod: hostMethod})
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "health credential only valid for /ready"})
				return
			case HostRoleTunnel:
				// 继续走远程用户凭据校验；tunnel 凭据本身不授予业务访问。
			default:
				s.audit(c, "biz.api.token_fail", AuditEvent{AuthMethod: hostMethod})
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unknown host role"})
				return
			}
		}

		ip := ClientIP(c.Request)
		if s.Limiter != nil && !s.Limiter.Allow(ip) {
			s.audit(c, "biz.api.blacklisted", AuditEvent{AuthMethod: "none"})
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "ip blacklisted"})
			return
		}

		// ① Cloudflare Access（主通道）：验签通过即放行。
		if s.Access.Enabled() {
			if id, err := s.Access.Verify(c.Request); err == nil {
				c.Set(accessEmailContextKey, id.Email)
				method := "access"
				if role == HostRoleTunnel {
					method = "tunnel+access"
				}
				s.audit(c, "biz.api", AuditEvent{TokenOK: true, IdentityOK: true,
					AuthMethod: method, AccessEmail: id.Email})
				c.Next()
				return
			}
			if s.Audit != nil {
				s.Audit.Debug(c.Request, "biz.api.access_fail")
			}
		}

		// ② 外链 token（兜底）：可被显式关闭。
		if !s.TokenDisabled {
			tok := extractToken(c)
			if s.Tokens != nil && s.Tokens.Validate(tok) {
				// M0-8：Secure 按 TLS/X-Forwarded-Proto 条件设置（LAN HTTP 需回传 cookie）；
				// HttpOnly/SameSite 不降低（Lax 与现有 preview 子资源同源语义兼容）。
				http.SetCookie(c.Writer, &http.Cookie{
					Name:     tunnelTokenCookie,
					Value:    tok,
					Path:     "/",
					HttpOnly: true,
					Secure:   isSecureRequest(c.Request),
					SameSite: http.SameSiteLaxMode,
				})
				method := "token"
				if role == HostRoleTunnel {
					method = "tunnel+token"
				}
				s.audit(c, "biz.api", AuditEvent{TokenOK: true, IdentityOK: true, AuthMethod: method})
				c.Next()
				return
			}
			if s.Limiter != nil && tok != "" && !looksLikeToken(tok) {
				s.Limiter.NoteFailure(ip)
			}
		}

		s.audit(c, "biz.api.token_fail", AuditEvent{AuthMethod: "none"})
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
	}
}

// looksLikeToken 判断 token 是否符合隧道 token 的格式（32 位小写 base32：
// 字符集 a-z2-7，randomToken 的产物）。用于区分"曾有效的过期 token"
// （不拉黑）与"乱猜的错误 token"（拉黑，防暴力破解）。32 位随机串恰好
// 命中格式的概率可忽略，故格式匹配即可认为曾是合法签发的 token。
func looksLikeToken(tok string) bool {
	if len(tok) != 32 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= 'a' && c <= 'z') || (c >= '2' && c <= '7')) {
			return false
		}
	}
	return true
}

// TunnelOpGateMiddleware enforces PRD §5.2: tunnel start/stop/reset are
// only allowed from external Feishu mobile webview (Lark/Feishu UA).
// Internal IPs, PC browsers, and debug-off regular browsers all blocked.
// (Debug ON bypasses — same as everywhere else.)
func (s *Service) TunnelOpGateMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.Debug != nil && s.Debug.BypassAll() {
			s.audit(c, "tunnel.op", AuditEvent{TokenOK: true, IdentityOK: true, Debug: true, AuthMethod: "debug"})
			c.Next()
			return
		}
		if IsInternalRequest(c.Request) {
			s.audit(c, "tunnel.op.internal_blocked", AuditEvent{AuthMethod: "internal"})
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "tunnel ops forbidden from internal network"})
			return
		}
		ua := c.GetHeader("User-Agent")
		if !isLarkMobileUA(ua) {
			s.audit(c, "tunnel.op.non_mobile_blocked", AuditEvent{AuthMethod: "none"})
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "tunnel ops only allowed from Feishu mobile"})
			return
		}
		s.audit(c, "tunnel.op", AuditEvent{TokenOK: true, IdentityOK: true, AuthMethod: "external-lark-mobile"})
		c.Next()
	}
}

// BindOpGateMiddleware enforces PRD §3.2.4 + §5.3: binding/unbinding is
// internal-IP-only. External requests always rejected (even with valid
// token + identity — binding is a privileged local op).
func (s *Service) BindOpGateMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.Debug != nil && s.Debug.BypassAll() {
			s.audit(c, "auth.bind", AuditEvent{TokenOK: true, IdentityOK: true, Debug: true, AuthMethod: "debug"})
			c.Next()
			return
		}
		// M0-2b：管理/绑定类特权操作只接受 host:admin（或本机 admin 会话 cookie）。
		// 外网/回环匿名一律拒绝；host:tunnel/health/hook 不得冒充 admin。
		role, method, present, ok := s.authenticateHost(c)
		if !ok {
			s.audit(c, "auth.bind.denied", AuditEvent{AuthMethod: "none"})
			if present {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "host admin credential required"})
			} else {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "host admin credential required"})
			}
			return
		}
		if role != HostRoleAdmin {
			s.audit(c, "auth.bind.denied", AuditEvent{AuthMethod: method})
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "host admin credential required"})
			return
		}
		s.audit(c, "auth.bind", AuditEvent{TokenOK: true, IdentityOK: true, AuthMethod: method})
		c.Next()
	}
}

// ReadyAuthMiddleware 保护 /ready：只接受 host:health（或 debug 开发旁路）。
func (s *Service) ReadyAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.Debug != nil && s.Debug.BypassAll() {
			s.audit(c, "ready", AuditEvent{TokenOK: true, IdentityOK: true, Debug: true, AuthMethod: "debug"})
			c.Next()
			return
		}
		role, method, present, ok := s.authenticateHost(c)
		if !ok || role != HostRoleHealth {
			s.audit(c, "ready.denied", AuditEvent{AuthMethod: method})
			if present && ok {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "health credential required"})
			} else {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "health credential required"})
			}
			return
		}
		s.audit(c, "ready", AuditEvent{TokenOK: true, IdentityOK: true, AuthMethod: method})
		c.Next()
	}
}

// isLarkMobileUA reports whether ua indicates a Feishu/Lark mobile app
// webview. PRD §2.2.3: only this UA may perform tunnel ops externally.
// Matches both "Lark/..." (international) and "Feishu/..." (China).
func isLarkMobileUA(ua string) bool {
	if ua == "" {
		return false
	}
	lower := strings.ToLower(ua)
	// Must look like a mobile app webview — exclude the desktop client.
	// Feishu mobile UA contains "lark" or "feishu" plus a mobile marker.
	if !strings.Contains(lower, "lark") && !strings.Contains(lower, "feishu") {
		return false
	}
	// Reject desktop variants ("LarkClient", "feishu-desktop", etc.)
	if strings.Contains(lower, "desktop") || strings.Contains(lower, "larkclient") {
		return false
	}
	return true
}

// tunnelTokenCookie 子资源鉴权 cookie（同名同源）。
// 外部打开预览外链时，文档请求凭 ?token= 通过鉴权，中间件随即种下该 cookie；
// 此后 preview 子资源（<script src>/@vite/client/依赖/HMR WebSocket）无法携带
// header 或 query，靠同源 cookie 通过 ExternalAuth。token 轮换/过期后 cookie 一并失效。
const tunnelTokenCookie = "pieqi_token"

// extractToken pulls the tunnel token from Authorization header, ?token=
// query, or the same-origin cookie (for preview sub-resource requests that
// cannot attach headers/query).
func extractToken(c *gin.Context) string {
	// URL ?token= 可能已被 RedactTokenQueryMiddleware 替换为 REDACTED；原值在 context。
	if tok := originalTokenFromContext(c); tok != "" {
		return tok
	}
	if auth := c.GetHeader("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if !strings.HasPrefix(tok, "host:") {
			return tok
		}
	}
	if tok := c.Query("token"); tok != "" && tok != "REDACTED" {
		return tok
	}
	if tok, err := c.Cookie(tunnelTokenCookie); err == nil && tok != "" {
		return tok
	}
	return ""
}

// audit 是 nil-safe 包装：Ev.Op 由 op 参数统一填充，避免调用点重复写。
func (s *Service) audit(c *gin.Context, op string, ev AuditEvent) {
	if s.Audit == nil {
		return
	}
	ev.Op = op
	s.Audit.Log(c.Request, ev)
}
