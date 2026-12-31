package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pieqi/internal/config"
	"pieqi/internal/core"

	"github.com/gin-gonic/gin"
)

// TestSettings_SandboxEnabledDefault 后端全局 sandbox.enabled 要下发给前端：
// 新建任务未传 sandbox_enabled 时后端按它决定是否沙箱；前端开关若仍恒显关，
// 用户会看到"沙箱关"却创建出沙箱任务（并撞上混模式冲突）。
func TestSettings_SandboxEnabledDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := core.NewSettingsStore("")
	if err != nil {
		t.Fatalf("store: %v", err)
	}

	for _, want := range []bool{false, true} {
		s := &Server{cfg: &config.Config{Sandbox: config.SandboxConfig{Enabled: want}}}
		s.SetSettingsStore(store)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/api/settings", nil)
		s.getSettings(c)
		if w.Code != http.StatusOK {
			t.Fatalf("GET status=%d body=%s", w.Code, w.Body.String())
		}
		var got settingsDto
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got.SandboxEnabledDefault != want {
			t.Fatalf("sandbox_enabled_default=%v, want %v", got.SandboxEnabledDefault, want)
		}
	}

	// 未接线 settings store 时的回退分支也要带出 cfg 的默认值。
	s := &Server{cfg: &config.Config{Sandbox: config.SandboxConfig{Enabled: true}}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/settings", nil)
	s.getSettings(c)
	var got settingsDto
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode fallback: %v", err)
	}
	if !got.SandboxEnabledDefault {
		t.Fatal("fallback defaults should still expose sandbox_enabled_default=true from cfg")
	}
}
