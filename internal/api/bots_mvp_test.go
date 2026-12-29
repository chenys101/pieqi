// bots_mvp_test.go · 39bcf023 TK-04 / TK-06 · 员工 API 的脱敏 / 回显 / 上限 / 预览 / 调试。
//
// 定向单测：最小 gin engine + 真实 BotStore / TaskStore / TaskRunner；
// 内网/外网用 RemoteAddr 区分（BindOpGate 真实语义，同 binding_test）。
package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type botMvpEnv struct {
	srv   *Server
	r     *gin.Engine
	bots  *core.BotStore
	tasks *core.TaskStore
}

func newBotMvpTest(t *testing.T) *botMvpEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	bs, err := core.NewBotStore(apiTestTempDir(t) + "/bots")
	if err != nil {
		t.Fatal(err)
	}
	ts, err := core.NewTaskStore(apiTestTempDir(t) + "/tasks")
	if err != nil {
		t.Fatal(err)
	}
	bus := core.NewEventBus()
	runner := core.NewTaskRunner(zap.NewNop(), ts, nil, bus, nil, "全局规则", "bypassPermissions", false, "", 0, nil, 0, 2)
	srv := &Server{auth: newAuthSvcForTest(t), bots: bs, store: ts, runner: runner, bus: bus}
	r := gin.New()
	r.GET("/api/bots", srv.listBots)
	r.POST("/api/bots", srv.createBot)
	r.PATCH("/api/bots/:id", srv.updateBot)
	gate := srv.auth.BindOpGateMiddleware()
	r.GET("/api/bots/:id/prompt", gate, srv.getBotPrompt)
	r.GET("/api/bots/:id/prompt-preview", gate, srv.getBotPromptPreview)
	r.POST("/api/bots/:id/debug", gate, srv.postBotDebug)
	return &botMvpEnv{srv: srv, r: r, bots: bs, tasks: ts}
}

func (e *botMvpEnv) do(t *testing.T, method, path string, body any, internal bool) *httptest.ResponseRecorder {
	t.Helper()
	raw := []byte(nil)
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if internal {
		req.RemoteAddr = "127.0.0.1:5555"
	} else {
		req.RemoteAddr = "192.0.2.9:5555"
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func (e *botMvpEnv) seedBot(t *testing.T, prompt string, cfg model.BotExecConfig) model.Bot {
	t.Helper()
	b, err := e.bots.Create(model.Bot{Channel: model.ChannelLark, Name: "小派", SysPrompt: prompt, ExecConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// --- AC-4.3：列表 / 写响应脱敏 ---

func TestBotsDTOMasking(t *testing.T) {
	e := newBotMvpTest(t)
	e.seedBot(t, "只答可溯源数字", model.BotExecConfig{})

	w := e.do(t, "GET", "/api/bots", nil, false)
	if w.Code != 200 {
		t.Fatalf("list code=%d", w.Code)
	}
	var resp struct {
		Bots []map[string]any `json:"bots"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Bots) != 1 {
		t.Fatalf("bots=%d", len(resp.Bots))
	}
	b := resp.Bots[0]
	if _, leaked := b["sys_prompt"]; leaked {
		t.Errorf("list leaks sys_prompt plaintext")
	}
	if b["has_sys_prompt"] != true {
		t.Errorf("has_sys_prompt=%v", b["has_sys_prompt"])
	}
	if int(b["sys_prompt_len"].(float64)) != len([]rune("只答可溯源数字")) {
		t.Errorf("sys_prompt_len=%v", b["sys_prompt_len"])
	}
	// exec_config 六键齐全（sandbox 第六键，存量 false）。
	ec := b["exec_config"].(map[string]any)
	for _, k := range []string{"agent", "model", "project_path", "conversation_enabled", "allowed_users", "sandbox"} {
		if _, ok := ec[k]; !ok {
			t.Errorf("exec_config missing key %s", k)
		}
	}
	if ec["sandbox"] != false {
		t.Errorf("legacy sandbox=%v, want false", ec["sandbox"])
	}

	// PATCH 响应同样脱敏。
	w = e.do(t, "PATCH", "/api/bots/"+b["id"].(string), map[string]any{"name": "改名"}, true)
	if w.Code != 200 {
		t.Fatalf("patch code=%d body=%s", w.Code, w.Body.String())
	}
	var pr struct {
		Bot map[string]any `json:"bot"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &pr)
	if _, leaked := pr.Bot["sys_prompt"]; leaked {
		t.Errorf("patch response leaks sys_prompt")
	}
}

// --- AC-4.5：2000 字上限 ---

func TestBotPromptLengthCap(t *testing.T) {
	e := newBotMvpTest(t)
	b := e.seedBot(t, "短", model.BotExecConfig{})
	long := strings.Repeat("字", 2001)
	w := e.do(t, "PATCH", "/api/bots/"+b.ID, map[string]any{"sys_prompt": long}, true)
	if w.Code != 400 {
		t.Fatalf("cap code=%d, want 400", w.Code)
	}
	got, _ := e.bots.Get(b.ID)
	if got.SysPrompt != "短" {
		t.Errorf("over-cap prompt persisted: %d runes", len([]rune(got.SysPrompt)))
	}
	// 边界 2000 可存。
	w = e.do(t, "PATCH", "/api/bots/"+b.ID, map[string]any{"sys_prompt": strings.Repeat("字", 2000)}, true)
	if w.Code != 200 {
		t.Fatalf("2000-rune code=%d", w.Code)
	}
}

// --- AC-4.4：明文回显仅内网 ---

func TestBotPromptEchoGate(t *testing.T) {
	e := newBotMvpTest(t)
	b := e.seedBot(t, "秘密人设", model.BotExecConfig{})
	w := e.do(t, "GET", "/api/bots/"+b.ID+"/prompt", nil, false)
	if w.Code != 403 {
		t.Fatalf("external echo code=%d, want 403", w.Code)
	}
	w = e.do(t, "GET", "/api/bots/"+b.ID+"/prompt", nil, true)
	if w.Code != 200 {
		t.Fatalf("internal echo code=%d", w.Code)
	}
	var resp struct {
		SysPrompt string `json:"sys_prompt"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.SysPrompt != "秘密人设" {
		t.Errorf("echo=%q", resp.SysPrompt)
	}
}

// --- AC-4.1 / 5.2：预览与注入同源、字数自洽 ---

func TestBotPromptPreview(t *testing.T) {
	e := newBotMvpTest(t)
	b := e.seedBot(t, "只答可溯源数字", model.BotExecConfig{Agent: "dsh", ProjectPath: t.TempDir()})
	w := e.do(t, "GET", "/api/bots/"+b.ID+"/prompt-preview", nil, true)
	if w.Code != 200 {
		t.Fatalf("preview code=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Blocks []struct {
			Layer string `json:"layer"`
			Text  string `json:"text"`
			Chars int    `json:"chars"`
		} `json:"blocks"`
		Total int `json:"total_chars"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Blocks) < 3 {
		t.Fatalf("blocks=%d, want >=3", len(resp.Blocks))
	}
	sum := 0
	for _, blk := range resp.Blocks {
		if blk.Chars != len([]rune(blk.Text)) {
			t.Errorf("chars mismatch %s", blk.Layer)
		}
		sum += blk.Chars
	}
	if resp.Total != sum {
		t.Errorf("total=%d sum=%d", resp.Total, sum)
	}
	if resp.Blocks[0].Text != "全局规则" || resp.Blocks[1].Text != "只答可溯源数字" {
		t.Errorf("L1/L3 text = %q / %q", resp.Blocks[0].Text, resp.Blocks[1].Text)
	}
	if !strings.Contains(resp.Blocks[2].Text, "debug-admin") {
		t.Errorf("CTX = %q", resp.Blocks[2].Text)
	}
}

// --- AC-5.1 / 5.3：debug 真跑、不进会话层、沙箱跟随 ---

func TestBotDebugTask(t *testing.T) {
	e := newBotMvpTest(t)
	project := t.TempDir()
	b := e.seedBot(t, "人设", model.BotExecConfig{Agent: "no-such-agent", ProjectPath: project, Sandbox: true})

	// 空消息 400。
	w := e.do(t, "POST", "/api/bots/"+b.ID+"/debug", map[string]any{"message": "  "}, true)
	if w.Code != 400 {
		t.Fatalf("empty message code=%d", w.Code)
	}
	// 真跑建任务。
	w = e.do(t, "POST", "/api/bots/"+b.ID+"/debug", map[string]any{"message": "我的自选股有哪些"}, true)
	if w.Code != 201 {
		t.Fatalf("debug code=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Task model.Task `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	tk := resp.Task
	if tk.OriginChannel != "debug" || tk.OriginBotID != b.ID {
		t.Errorf("origin = %q / %q", tk.OriginChannel, tk.OriginBotID)
	}
	if tk.Source != model.SourceIM {
		t.Errorf("source=%q", tk.Source)
	}
	if !tk.IsSandbox() {
		t.Errorf("debug task should follow bot sandbox flag")
	}
	if !strings.HasPrefix(tk.Prompt, "--- L1 ") || !strings.Contains(tk.Prompt, "我的自选股有哪些") {
		t.Errorf("debug prompt = %q", tk.Prompt)
	}
	if tk.WorktreePath != project {
		t.Errorf("worktree=%q", tk.WorktreePath)
	}
	// 不进 Conversation/Topic（对话统计隔离）。
	convs, err := e.tasks.Backend().ListConversations()
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 0 {
		t.Errorf("debug created %d conversations, want 0", len(convs))
	}

	// 未配置员工 409。
	bare := e.seedBot(t, "", model.BotExecConfig{})
	w = e.do(t, "POST", "/api/bots/"+bare.ID+"/debug", map[string]any{"message": "hi"}, true)
	if w.Code != 409 {
		t.Fatalf("unconfigured debug code=%d, want 409", w.Code)
	}
}

// --- AC-3.2：sandbox 开关 PATCH 落盘回显 + 整体替换语义 ---

func TestBotExecConfigSandbox(t *testing.T) {
	e := newBotMvpTest(t)
	b := e.seedBot(t, "", model.BotExecConfig{Agent: "dsh", ProjectPath: t.TempDir()})
	w := e.do(t, "PATCH", "/api/bots/"+b.ID, map[string]any{
		"exec_config": model.BotExecConfig{Agent: "dsh", ProjectPath: b.ExecConfig.ProjectPath, Sandbox: true},
	}, true)
	if w.Code != 200 {
		t.Fatalf("patch code=%d body=%s", w.Code, w.Body.String())
	}
	got, _ := e.bots.Get(b.ID)
	if !got.ExecConfig.Sandbox {
		t.Errorf("sandbox not persisted")
	}
	// 整体替换：漏 sandbox 键 = 显式清空。
	w = e.do(t, "PATCH", "/api/bots/"+b.ID, map[string]any{
		"exec_config": model.BotExecConfig{Agent: "dsh", ProjectPath: b.ExecConfig.ProjectPath},
	}, true)
	if w.Code != 200 {
		t.Fatalf("patch2 code=%d", w.Code)
	}
	got, _ = e.bots.Get(b.ID)
	if got.ExecConfig.Sandbox {
		t.Errorf("whole-replacement should clear sandbox when key omitted")
	}
}
