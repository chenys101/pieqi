package api

import (
	"errors"
	"net/http"
	"strings"

	"pieqi/internal/agent"

	"github.com/gin-gonic/gin"
)

// effectiveClaudeTransport 返回当前生效的 claude 传输（运行期设置 > 配置 > 默认 sdk-bridge）。
func (s *Server) effectiveClaudeTransport() string {
	if s != nil && s.settings != nil {
		if t := strings.TrimSpace(s.settings.Get().Agents.ClaudeTransport); t != "" {
			return t
		}
	}
	if s != nil && s.cfg != nil {
		if t := strings.TrimSpace(s.cfg.Agents.Claude.Transport); t != "" {
			return t
		}
	}
	return agent.TransportSDKBridge
}

// writeSandboxTransportError 输出结构化 sandbox_unsupported_transport 错误（不静默改配置）。
func writeSandboxTransportError(c *gin.Context, err error) {
	var te *agent.SandboxTransportError
	if errors.As(err, &te) {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":                te.Error(),
			"code":                 te.Code,
			"agent":                te.Agent,
			"transport":            te.Transport,
			"supported_transports": te.SupportedTransports,
			"hint":                 te.Hint,
		})
		return
	}
	c.JSON(http.StatusBadRequest, gin.H{
		"error": err.Error(),
		"code":  agent.SandboxUnsupportedTransportCode,
	})
}
