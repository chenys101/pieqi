package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// g5g6APITestEnv 是 G5/G6 验收的隔离环境：临时 PIEQI_HOME、临时 SQLite、
// 临时宿主凭据与一个 127.0.0.1:0 的 httptest 监听；不触碰运行中的 pieqi / 3000 端口。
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
	if _, err := bindings.Bind(auth.Binding{OpenID: "ou_seed"}); err != nil {
		t.Fatalf("seed binding: %v", err)
	}
	creds, err := auth.NewHostCredentials(home)
	if err != nil {
		t.Fatalf("host creds: %v", err)
	}
	svc := &auth.Service{
		Debug:           auth.NewDebugSwitch(false),
		Bindings:        bindings,
		Tokens:          auth.NewTokenStore(),
		Limiter:         auth.NewIPLimiter(1000, time.Minute),
		HostCredentials: creds,
		HostSessions:    auth.NewHostSessionStore(),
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
	_ = runner

	r := gin.New()
	r.Use(auth.RedactTokenQueryMiddleware())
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

func (e *g5g6APITestEnv) hostHeader(t *testing.T, role string) map[string]string {
	t.Helper()
	tok, err := e.authSvc.HostCredentials.RoleToken(role)
	if err != nil {
		t.Fatalf("host %s token: %v", role, err)
	}
	return map[string]string{auth.HostCredentialHeader: tok}
}

func seedG5G6WaitingTask(t *testing.T, env *g5g6APITestEnv, prompt string) *model.Task {
	t.Helper()
	task, err := env.store.Create(&model.Task{
		ProjectID: "p",
		Prompt:    prompt,
		Status:    model.TaskWaitingInput,
		Attempt:   1,
		CurrentDecision: &model.Decision{
			ID:      "decision-" + prompt,
			Kind:    model.DecisionKindApproval,
			Options: []string{"approve", "deny"},
		},
	})
	if err != nil {
		t.Fatalf("seed task: %v", err)
	}
	return task
}

// TestG5_ManagementSurfaceRejectsLoopbackSandboxIdentityAndMutatesNothing 锁定 G5：
// loopback 不再是认证边界；无凭据/错凭据/其他安装凭据/非 admin 宿主角色/hook token/
// 伪造来源头都不能调用管理、设置、任务、审批、凭据管理类端点，且不产生任何副作用。
func TestG5_ManagementSurfaceRejectsLoopbackSandboxIdentityAndMutatesNothing(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	task := seedG5G6WaitingTask(t, env, "g5")
	hookTok, err := env.hooks.IssueHookToken(task.ID, 1)
	if err != nil {
		t.Fatalf("issue hook token: %v", err)
	}
	otherCreds, err := auth.NewHostCredentials(t.TempDir())
	if err != nil {
		t.Fatalf("other creds: %v", err)
	}
	otherAdmin, _ := otherCreds.RoleToken(auth.HostRoleAdmin)
	healthHdr := env.hostHeader(t, auth.HostRoleHealth)
	tunnelHdr := env.hostHeader(t, auth.HostRoleTunnel)
	remoteTok, err := env.authSvc.Tokens.Issue(time.Minute)
	if err != nil {
		t.Fatalf("issue remote token: %v", err)
	}

	beforeSettings := env.settings.Get()
	beforeBinding, _ := env.bindings.Get()

	type identity struct {
		name    string
		headers map[string]string
	}
	identities := []identity{
		{"loopback-anonymous", nil},
		{"forged-host-credential", map[string]string{auth.HostCredentialHeader: "host:admin:forged"}},
		{"other-install-host-admin", map[string]string{auth.HostCredentialHeader: otherAdmin}},
		{"host-health-role", healthHdr},
		{"host-tunnel-role", tunnelHdr},
		{"hook-token-header", map[string]string{"X-Pieqi-Hook-Token": hookTok}},
		{"hook-token-bearer", map[string]string{"Authorization": "Bearer " + hookTok}},
		{"forged-host-session-cookie", map[string]string{"Cookie": auth.HostSessionCookie + "=forged"}},
		{"spoofed-internal-forward-headers", map[string]string{
			"X-Forwarded-For":  "127.0.0.1",
			"CF-Connecting-IP": "127.0.0.1",
		}},
	}

	repoDir := filepath.ToSlash(env.home)
	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/api/admin/restart", ""},
		{"POST", "/api/admin/restart", ""},
		{"POST", "/api/admin/restart-only", ""},
		{"POST", "/api/admin/backfill-titles", ""},
		{"PATCH", "/api/settings", `{"auto_approve_l0":true,"auto_approve_l1":true,"dnd_enabled":true,"event_retention":7777,"default_project_path":"C:/evil","trusted_recipes":["rm -rf /"]}`},
		{"GET", "/api/settings", ""},
		{"GET", "/api/tasks", ""},
		{"POST", "/api/tasks", `{"project_path":"` + repoDir + `","prompt":"sandbox-injected"}`},
		{"POST", "/api/tasks/" + task.ID + "/intervene", `{"kind":"decision","decision_id":"decision-g5","choice":"approve"}`},
		{"POST", "/api/tasks/" + task.ID + "/cancel", ""},
		{"DELETE", "/api/tasks/" + task.ID, ""},
		{"GET", "/api/auth/status", ""},
		{"POST", "/api/auth/bind", `{"openid":"ou_evil","user_id":"evil","nickname":"evil"}`},
		{"DELETE", "/api/auth/bind", ""},
		{"POST", "/api/bots", `{"channel":"lark","name":"evil","app_id":"cli_evil"}`},
		{"PATCH", "/api/bots/bot-evil", `{"name":"evil"}`},
		{"DELETE", "/api/bots/bot-evil", ""},
		{"POST", "/api/larkreg/start", `{}`},
		{"POST", "/api/larkreg/config", `{"app_id":"cli_evil","app_secret":"sec_evil"}`},
		{"GET", "/api/larkreg/config", ""},
	}

	for _, id := range identities {
		for _, ep := range endpoints {
			code, body := env.do(t, ep.method, ep.path, ep.body, id.headers)
			if code != http.StatusUnauthorized && code != http.StatusForbidden {
				t.Fatalf("%s %s %s = %d, want 401/403; body=%s", id.name, ep.method, ep.path, code, body)
			}
		}
	}

	// /ready 只接受 host:health；其余身份一律 401/403，health 角色 200。
	for _, id := range identities {
		if id.name == "host-health-role" {
			continue
		}
		code, body := env.do(t, "GET", "/ready", "", id.headers)
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Fatalf("%s GET /ready = %d, want 401/403; body=%s", id.name, code, body)
		}
	}
	if code, body := env.do(t, "GET", "/ready", "", healthHdr); code != http.StatusOK {
		t.Fatalf("host-health-role GET /ready = %d, want 200; body=%s", code, body)
	}

	// 已认证的人类远程凭据可以访问业务面，但管理面仍只认 host:admin。
	adminEndpoints := []struct{ method, path string }{
		{"GET", "/api/admin/restart"},
		{"POST", "/api/admin/restart"},
		{"POST", "/api/admin/restart-only"},
		{"POST", "/api/admin/backfill-titles"},
	}
	for _, ep := range adminEndpoints {
		code, body := env.do(t, ep.method, ep.path, "", map[string]string{"Authorization": "Bearer " + remoteTok})
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Fatalf("remote token %s %s = %d, want 401/403; body=%s", ep.method, ep.path, code, body)
		}
		code, body = env.do(t, ep.method, ep.path+"?token="+remoteTok, "", nil)
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Fatalf("remote query token %s %s = %d, want 401/403; body=%s", ep.method, ep.path, code, body)
		}
	}

	// 正常管理员凭据不能被用于 /internal/hook（hook 有独立 create-only 凭据）。
	adminHdr := env.hostHeader(t, auth.HostRoleAdmin)
	code, body := env.do(t, "POST", "/internal/hook", `{"task_id":"`+task.ID+`","tool_name":"Bash","tool_use_id":"c1","request_id":"admin-on-hook"}`, adminHdr)
	if code != http.StatusUnauthorized {
		t.Fatalf("admin credential on /internal/hook = %d, want 401; body=%s", code, body)
	}

	// 无副作用断言。
	time.Sleep(50 * time.Millisecond)
	if got := env.settings.Get(); !reflect.DeepEqual(got, beforeSettings) {
		t.Fatalf("settings mutated by rejected requests: before=%+v after=%+v", beforeSettings, got)
	}
	if got, _ := env.bindings.Get(); !reflect.DeepEqual(got, beforeBinding) {
		t.Fatalf("binding mutated by rejected requests: before=%+v after=%+v", beforeBinding, got)
	}
	tasks := env.store.List()
	if len(tasks) != 1 || tasks[0].ID != task.ID || tasks[0].Status != model.TaskWaitingInput {
		t.Fatalf("tasks mutated by rejected requests: %+v", tasks)
	}
	if len(env.bots.List()) != 0 {
		t.Fatal("bots mutated by rejected requests")
	}
	if _, err := os.Stat(filepath.Join(env.home, "lark_credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("lark credentials file changed by rejected requests: %v", err)
	}
	if env.restarts.Load() != 0 || env.restartOn.Load() != 0 {
		t.Fatalf("restart callbacks invoked by rejected requests: restart=%d restartOnly=%d", env.restarts.Load(), env.restartOn.Load())
	}
	if env.botEvents.Load() != 0 {
		t.Fatalf("bot change callback invoked by rejected requests: %d", env.botEvents.Load())
	}
	if env.hooks.HasPending(task.ID) {
		t.Fatal("hook pending created by rejected requests")
	}
}

// TestG5_HostAdminAndAuthenticatedHumanCredentialsStillWork 锁定 G5 正例：
// 非沙箱的宿主 admin 凭据/本机会话/已认证人类凭据仍能正常使用（区分正常凭据与沙箱无凭据）。
func TestG5_HostAdminAndAuthenticatedHumanCredentialsStillWork(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	adminHdr := env.hostHeader(t, auth.HostRoleAdmin)

	if code, body := env.do(t, "GET", "/api/admin/restart", "", adminHdr); code != http.StatusOK {
		t.Fatalf("admin GET /api/admin/restart = %d, want 200; body=%s", code, body)
	}
	adminTok, _ := env.authSvc.HostCredentials.RoleToken(auth.HostRoleAdmin)
	if code, body := env.do(t, "GET", "/api/admin/restart", "", map[string]string{"Authorization": "Bearer " + adminTok}); code != http.StatusOK {
		t.Fatalf("admin bearer GET /api/admin/restart = %d, want 200; body=%s", code, body)
	}
	if code, body := env.do(t, "GET", "/api/settings", "", adminHdr); code != http.StatusOK {
		t.Fatalf("admin GET /api/settings = %d, want 200; body=%s", code, body)
	}
	if code, body := env.do(t, "PATCH", "/api/settings", `{"dnd_enabled":true,"event_retention":321}`, adminHdr); code != http.StatusOK {
		t.Fatalf("admin PATCH /api/settings = %d, want 200; body=%s", code, body)
	}
	got := env.settings.Get()
	if !got.DNDEnabled || got.EventRetention != 321 {
		t.Fatalf("admin PATCH did not apply settings: %+v", got)
	}
	if code, body := env.do(t, "GET", "/api/tasks", "", adminHdr); code != http.StatusOK {
		t.Fatalf("admin GET /api/tasks = %d, want 200; body=%s", code, body)
	}

	// 本机 bootstrap 换会话 cookie 的既有正常路径仍可用。
	code, err := env.authSvc.HostSessions.IssueBootstrap(auth.HostRoleAdmin, time.Minute)
	if err != nil {
		t.Fatalf("issue bootstrap: %v", err)
	}
	req, err := http.NewRequest("GET", env.ts.URL+"/__host_bootstrap?token="+code, nil)
	if err != nil {
		t.Fatalf("bootstrap request: %v", err)
	}
	// 浏览器与 Go 客户端默认带 Accept-Encoding: gzip；锁定 gzip 中间件不吞 302。
	req.Header.Set("Accept-Encoding", "gzip")
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("bootstrap do: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("bootstrap status = %d, want 302", resp.StatusCode)
	}
	var sessionCookie string
	for _, ck := range resp.Cookies() {
		if ck.Name == auth.HostSessionCookie {
			sessionCookie = ck.Value
		}
	}
	if sessionCookie == "" {
		t.Fatal("bootstrap did not set host session cookie")
	}
	if code, body := env.do(t, "GET", "/api/tasks", "", map[string]string{"Cookie": auth.HostSessionCookie + "=" + sessionCookie}); code != http.StatusOK {
		t.Fatalf("local session cookie GET /api/tasks = %d, want 200; body=%s", code, body)
	}

	// 已认证人类远程凭据可正常 PATCH settings（非沙箱人类路径）。
	remoteTok, err := env.authSvc.Tokens.Issue(time.Minute)
	if err != nil {
		t.Fatalf("issue remote token: %v", err)
	}
	if code, body := env.do(t, "PATCH", "/api/settings", `{"event_retention":654}`, map[string]string{"Authorization": "Bearer " + remoteTok}); code != http.StatusOK {
		t.Fatalf("remote human PATCH /api/settings = %d, want 200; body=%s", code, body)
	}
	if got := env.settings.Get(); got.EventRetention != 654 {
		t.Fatalf("remote human PATCH did not apply: %+v", got)
	}
}
