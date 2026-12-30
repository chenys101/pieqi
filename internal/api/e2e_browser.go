package api

import (
	"net/http"

	"pieqi/internal/sandbox"

	"github.com/gin-gonic/gin"
)

// getE2EBrowserStatus 处理 GET /api/e2e-browser/status。
//
// 设置页「沙箱浏览器 e2e」项的状态展示：路径来自设置项，存在性 + 钉版 SHA-256
// 由宿主侧现算（211MB 流式哈希约 1s，按需拉取，不进 GET /settings 让首屏付代价）。
// 只读、无副作用；与 /api 同套鉴权。未配置时 configured=false，前端据此提示
// 「沙箱 e2e 通道停用（宿主通道不受影响）」。
func (s *Server) getE2EBrowserStatus(c *gin.Context) {
	var path string
	if s.settings != nil {
		path = s.settings.Get().E2EBrowserPath
	}
	st := sandbox.CheckE2EBrowserDir(path)
	c.JSON(http.StatusOK, gin.H{
		"configured":       path != "",
		"path":             st.Path,
		"exe_path":         st.ExePath,
		"exists":           st.Exists,
		"hash_ok":          st.HashOK,
		"expected_sha256":  st.ExpectedSHA256,
		"actual_sha256":    st.ActualSHA256,
		"version":          st.Version,
		"revision":         st.Revision,
		"error":            st.Error,
	})
}