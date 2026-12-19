package auth

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// SandboxIdentityHeader 是档 A（lean）G5 最小沙箱适配使用的沙箱身份标记。
//
// 档 A 回到 main 的鉴权模型：loopback/LAN 匿名放行，宿主凭据与会话机制整体移除。
// main 模型下 loopback 不是认证边界，因此需要一个最小的沙箱专属拒绝面：携带该头的
// 请求（来自沙箱侧 HTTP 调用）不得触达管理/绑定类端点。非沙箱 loopback 不受影响。
//
// 注意：这是"最小适配"，不是完整的进程级认证。沙箱真正的边界仍由 srt-win ACL、
// 受限令牌与 Named Pipe 对端校验（internal/sandbox/pipe）保证；本中间件只覆盖
// 沙箱侧可能发起的 HTTP 管理调用，作为纵深防御。
const SandboxIdentityHeader = "X-Pieqi-Sandbox-Identity"

// IsManagementPath 判断路径是否属于管理/绑定类端点（G5 保护面）。
func IsManagementPath(path string) bool {
	for _, prefix := range []string{
		"/api/admin/", "/api/auth/", "/api/bots", "/api/larkreg/",
		"/api/settings",
	} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	if strings.HasSuffix(path, "/intervene") || strings.HasPrefix(path, "/internal/hook") {
		return true
	}
	return false
}

// SandboxGuardMiddleware 拒绝携带沙箱身份头的管理/绑定请求。
// 无头（非沙箱 loopback）请求原样放行，保持 main 行为。
func SandboxGuardMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader(SandboxIdentityHeader) != "" && IsManagementPath(c.Request.URL.Path) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "sandbox identity cannot access management endpoints",
			})
			return
		}
		c.Next()
	}
}
