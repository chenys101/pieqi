package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	hookTokenContextKey   = "pieqi.hook_token"
	hookTaskContextKey    = "pieqi.hook_task_id"
	hookAttemptContextKey = "pieqi.hook_attempt"
	hookTokenHeader       = "X-Pieqi-Hook-Token"
)

func extractHookToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get(hookTokenHeader)); tok != "" {
		return tok
	}
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(authz, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if strings.HasPrefix(tok, "hook:") {
			return tok
		}
	}
	return ""
}

// hookAuthMiddleware 保护 /internal/hook：只接受 hook:<attempt> create-only token。
// hook token 只能创建 pending；不能访问业务/管理 API，也不能 resolve/decide。
func (s *Server) hookAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.hooks == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "hook service not configured"})
			return
		}
		token := extractHookToken(c.Request)
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "hook token required"})
			return
		}
		taskID, attempt, ok := s.hooks.AuthenticateHookToken(token)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid hook token"})
			return
		}
		c.Set(hookTokenContextKey, token)
		c.Set(hookTaskContextKey, taskID)
		c.Set(hookAttemptContextKey, attempt)
		c.Next()
	}
}
