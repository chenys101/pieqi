package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// g5g6APITestEnv 保留历史名字以最小化测试改动。档 A（lean）回到 main 鉴权：
// loopback 匿名放行；无宿主凭据/会话。仅用于 M4 等业务逻辑测试，不再做 G5/G6 鉴权验收。
type g5g6APITestEnv struct {
	srv       *Server
	ts        *httptest.Server
	home      string
	authSvc   *auth.Service
	store     *core.TaskStore
	hooks     *core.HookService
	settings  *core.SettingsStore
	bindings  *auth.BindingStore
	bots      *core.BotStore
	restarts  atomic.Int32
	restartOn atomic.Int32
	botEvents atomic.Int32
}

func newG5G6APITestEnv(t *testing.T, hookTimeout time.Duration) *g5g6APITestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	home := t.TempDir()
	t.Setenv("PIEQI_HOME", home)

	env := &g5g6APITestEnv{home: home}
	store := openTaskStore(t, filepath.Join(home, "tasks"))
	bus := core.NewEventBus()
	hooks := core.NewHookService(hookTimeout)
	wm := core.NewWorktreeManager(zap.NewNop(), home)
	runner := core.NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	cfg := &config.Config{}
	cfg.API.Enabled = true
	cfg.Channels.Lark.CredentialsFile = filepath.Join(home, "lark_credentials.json")

	srv := NewServer(cfg, store, runner, hooks, bus, nil, nil)

	bindings, err := auth.NewBindingStore(filepath.Join(home, "binding.json"))
	if err != nil {
		t.Fatalf("binding store: %v", err)
	}
	svc := &auth.Service{
		Debug:    auth.NewDebugSwitch(false),
		Bindings: bindings,
		Tokens:   auth.NewTokenStore(),
		Limiter:  auth.NewIPLimiter(1000, time.Minute),
	}
	srv.SetAuth(svc, nil)

	settings, err := core.NewSettingsStore(filepath.Join(home, "settings.json"))
	if err != nil {
		t.Fatalf("settings store: %v", err)
	}
	srv.SetSettingsStore(settings)

	bots, err := core.NewBotStore(filepath.Join(home, "bots"))
	if err != nil {
		t.Fatalf("bot store: %v", err)
	}
	srv.SetBotStore(bots)
	srv.SetBotChangeHook(func() { env.botEvents.Add(1) })
	srv.SetLarkReg(&fakeReg{}, cfg.Channels.Lark.CredentialsFile)
	srv.SetSelfRestart(
		func() bool { return false },
		func(string) { env.restarts.Add(1) },
		func() string { return filepath.Join(home, "pieqi.new.exe") },
	)
	srv.SetRestartOnly(func(string) { env.restartOn.Add(1) })

	r := gin.New()
	srv.Register(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	env.srv = srv
	env.ts = ts
	env.authSvc = svc
	env.store = store
	env.hooks = hooks
	env.settings = settings
	env.bindings = bindings
	env.bots = bots
	return env
}

func (e *g5g6APITestEnv) doRaw(method, path, body string, headers map[string]string) (int, string, error) {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, r)
	if err != nil {
		return 0, "", err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", err
	}
	return resp.StatusCode, string(b), nil
}

func (e *g5g6APITestEnv) do(t *testing.T, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	code, respBody, err := e.doRaw(method, path, body, headers)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return code, respBody
}

// hostHeader 兼容旧测试调用；档 A 下 loopback 匿名放行，返回空 header。
func (e *g5g6APITestEnv) hostHeader(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{}
}

// setupHostAuthAPITest 兼容 M0-3 测试；档 A 下无宿主凭据，loopback 匿名放行。
func setupHostAuthAPITest(t *testing.T) (*Server, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := openTaskStore(t, apiTestTempDir(t))
	bus := core.NewEventBus()
	hooks := core.NewHookService(5 * time.Second)
	wm := core.NewWorktreeManager(zap.NewNop(), apiTestTempDir(t))
	runner := core.NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	cfg := &config.Config{}
	cfg.API.Enabled = true
	srv := NewServer(cfg, store, runner, hooks, bus, nil, nil)
	svc := &auth.Service{
		Debug:    auth.NewDebugSwitch(false),
		Bindings: mustBindingStore(t, filepath.Join(apiTestTempDir(t), "binding.json")),
		Tokens:   auth.NewTokenStore(),
		Limiter:  auth.NewIPLimiter(1000, time.Minute),
	}
	srv.SetAuth(svc, nil)
	settings, err := core.NewSettingsStore("")
	if err != nil {
		t.Fatalf("settings store: %v", err)
	}
	srv.SetSettingsStore(settings)
	r := gin.New()
	srv.Register(r)
	return srv, r
}

func mustBindingStore(t *testing.T, path string) *auth.BindingStore {
	t.Helper()
	b, err := auth.NewBindingStore(path)
	if err != nil {
		t.Fatalf("binding store: %v", err)
	}
	return b
}
