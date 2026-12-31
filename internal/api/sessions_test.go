package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

type sessionsTestEnv struct {
	srv *Server
	r   *gin.Engine
	ts  *core.TaskStore
	bs  *core.BotStore
}

func newSessionsTestEnv(t *testing.T) *sessionsTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	ts, err := core.NewTaskStore(filepath.Join(home, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	bs, err := core.NewBotStore(filepath.Join(home, "bots"))
	if err != nil {
		t.Fatalf("NewBotStore: %v", err)
	}
	srv := &Server{store: ts, bots: bs, bus: core.NewEventBus()}
	r := gin.New()
	r.GET("/api/sessions", srv.listSessions)
	r.PATCH("/api/sessions/:id", srv.patchSession)
	return &sessionsTestEnv{srv: srv, r: r, ts: ts, bs: bs}
}

func (e *sessionsTestEnv) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

type sessionListResp struct {
	Sessions         []sessionItem `json:"sessions"`
	Items            []sessionItem `json:"items"`
	Total            int           `json:"total"`
	Page             int           `json:"page"`
	PageSize         int           `json:"page_size"`
	TotalPages       int           `json:"total_pages"`
	HasMore          bool          `json:"has_more"`
	Stats            sessionStats  `json:"stats"`
	NoDebugIsolation bool          `json:"no_debug_isolation"`
	DebugIsolated    bool          `json:"debug_isolated"`
	NoDebugSource    bool          `json:"no_debug_source"`
	StatsNotIsolated bool          `json:"stats_not_isolated"`
	SourceBadges     []string      `json:"source_badges"`
}

// TestSessions · P1-D / TK-17（AC-27.1 / AC-6.2）：
// GET /api/sessions 按员工/渠道/来源筛选与标题/ID 搜索（服务端分页）；
// 来源徽标区分 Web 对话/飞书、无 debug 来源、统计不隔离；
// PATCH /api/sessions/:id 原地改默认模型并落盘。
func TestSessions(t *testing.T) {
	e := newSessionsTestEnv(t)
	botA, err := e.bs.Create(model.Bot{Channel: model.ChannelLark, Name: "数据问答 · 小派"})
	if err != nil {
		t.Fatal(err)
	}
	botB, err := e.bs.Create(model.Bot{Channel: model.ChannelWeCom, Name: "开发助手"})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, title, botID, origin string) {
		t.Helper()
		_, err := e.ts.Create(&model.Task{
			ID: id, Title: title, Prompt: "prompt " + title,
			OriginBotID: botID, OriginChannel: origin,
			Status: model.TaskCompleted, Model: "model-a",
		})
		if err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	mk("s-1", "自选股复盘", botA.ID, "web")
	mk("s-2", "飞书问答", botA.ID, "lark")
	mk("s-3", "旧调试遗留", botA.ID, "debug")
	mk("s-4", "代码审查", botB.ID, "web")
	mk("s-5", "企业微信巡检", botB.ID, "lark")

	// 1) 全量列表：来源徽标 Web 对话 / 飞书；无 debug 来源；统计同口径不隔离。
	w := e.do(t, http.MethodGet, "/api/sessions", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	var all sessionListResp
	if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
		t.Fatalf("parse list: %v body=%s", err, w.Body.String())
	}
	if all.Total != 5 || len(all.Sessions) != 5 || len(all.Items) != 5 {
		t.Fatalf("list total=%d len=%d", all.Total, len(all.Sessions))
	}
	if !all.NoDebugIsolation || all.DebugIsolated || !all.NoDebugSource || !all.StatsNotIsolated {
		t.Errorf("debug/stat flags wrong: %+v", all)
	}
	if all.Stats.WebCount != 3 || all.Stats.FeishuCount != 2 || all.Stats.Total != 5 {
		t.Errorf("stats=%+v, want web=3 feishu=2 total=5 (debug 归一 web，同口径计入)", all.Stats)
	}
	badges := strings.Join(all.SourceBadges, ",")
	if !strings.Contains(badges, "Web 对话") || !strings.Contains(badges, "飞书") {
		t.Errorf("source_badges=%v", all.SourceBadges)
	}
	for _, it := range all.Sessions {
		if it.Source == "debug" || it.SourceBadge == "debug" || it.SourceName == "debug" {
			t.Errorf("session %s leaked debug source: %+v", it.ID, it)
		}
		switch it.ID {
		case "s-1", "s-4":
			if it.Source != "web" || it.SourceBadge != "Web 对话" {
				t.Errorf("session %s source=%q badge=%q, want web/Web 对话", it.ID, it.Source, it.SourceBadge)
			}
		case "s-2", "s-5":
			if it.Source != "lark" || it.SourceBadge != "飞书" {
				t.Errorf("session %s source=%q badge=%q, want lark/飞书", it.ID, it.Source, it.SourceBadge)
			}
		case "s-3":
			// 旧 debug 来源归一为 Web 对话（无 debug 来源）。
			if it.Source != "web" || it.SourceBadge != "Web 对话" {
				t.Errorf("legacy debug session source=%q badge=%q, want web/Web 对话", it.Source, it.SourceBadge)
			}
		}
	}
	if strings.Contains(w.Body.String(), `"source":"debug"`) || strings.Contains(w.Body.String(), `"debug"`) && strings.Contains(w.Body.String(), `"source_name":"debug"`) {
		t.Errorf("response leaks debug source: %s", w.Body.String())
	}

	// 2) 按员工筛选。
	w = e.do(t, http.MethodGet, "/api/sessions?bot_id="+botA.ID, "")
	var byBot sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &byBot)
	if byBot.Total != 3 {
		t.Fatalf("bot filter total=%d, want 3: %+v", byBot.Total, byBot.Sessions)
	}
	for _, it := range byBot.Sessions {
		if it.BotID != botA.ID || it.BotName != "数据问答 · 小派" {
			t.Errorf("bot filter item=%+v", it)
		}
	}

	// 3) 按来源筛选（web / lark）。
	w = e.do(t, http.MethodGet, "/api/sessions?source=web", "")
	var bySrcWeb sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &bySrcWeb)
	if bySrcWeb.Total != 3 {
		t.Fatalf("source=web total=%d, want 3", bySrcWeb.Total)
	}
	for _, it := range bySrcWeb.Sessions {
		if it.Source != "web" || !strings.Contains(it.SourceBadge, "Web 对话") {
			t.Errorf("source=web item=%+v", it)
		}
	}
	w = e.do(t, http.MethodGet, "/api/sessions?source=lark", "")
	var bySrcLark sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &bySrcLark)
	if bySrcLark.Total != 2 {
		t.Fatalf("source=lark total=%d, want 2", bySrcLark.Total)
	}
	for _, it := range bySrcLark.Sessions {
		if it.SourceBadge != "飞书" {
			t.Errorf("source=lark item=%+v", it)
		}
	}

	// 4) 按渠道筛选（bot 渠道 lark 的 3 条；含其 Web 对话与旧 debug 归一）。
	w = e.do(t, http.MethodGet, "/api/sessions?channel=lark", "")
	var byChannel sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &byChannel)
	if byChannel.Total != 3 {
		t.Fatalf("channel=lark total=%d, want 3: %+v", byChannel.Total, byChannel.Sessions)
	}
	for _, it := range byChannel.Sessions {
		if it.Channel != "lark" {
			t.Errorf("channel=lark item=%+v", it)
		}
	}

	// 5) 标题 / ID 搜索（大小写不敏感）。
	w = e.do(t, http.MethodGet, "/api/sessions?q=%E8%87%AA%E9%80%89%E8%82%A1", "") // 自选股
	var byTitle sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &byTitle)
	if byTitle.Total != 1 || byTitle.Sessions[0].ID != "s-1" {
		t.Fatalf("search title total=%d sessions=%+v", byTitle.Total, byTitle.Sessions)
	}
	w = e.do(t, http.MethodGet, "/api/sessions?q=S-4", "")
	var byID sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &byID)
	if byID.Total != 1 || byID.Sessions[0].ID != "s-4" {
		t.Fatalf("search id total=%d sessions=%+v", byID.Total, byID.Sessions)
	}

	// 6) 服务端分页。
	w = e.do(t, http.MethodGet, "/api/sessions?page=1&page_size=2", "")
	var p1 sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &p1)
	if p1.Total != 5 || len(p1.Sessions) != 2 || p1.Page != 1 || p1.PageSize != 2 || p1.TotalPages != 3 || !p1.HasMore {
		t.Fatalf("page1=%+v", p1)
	}
	w = e.do(t, http.MethodGet, "/api/sessions?page=3&page_size=2", "")
	var p3 sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &p3)
	if p3.Total != 5 || len(p3.Sessions) != 1 || p3.Page != 3 || p3.HasMore {
		t.Fatalf("page3=%+v", p3)
	}
	if w := e.do(t, http.MethodGet, "/api/sessions?page=0", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad page status=%d, want 400", w.Code)
	}
	if w := e.do(t, http.MethodGet, "/api/sessions?page_size=abc", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad page_size status=%d, want 400", w.Code)
	}

	// 7) PATCH 原地改默认模型并落盘。
	w = e.do(t, http.MethodPatch, "/api/sessions/s-1", `{"model":"model-b"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", w.Code, w.Body.String())
	}
	var patchResp struct {
		OK      bool         `json:"ok"`
		Changed bool         `json:"changed"`
		Model   string       `json:"model"`
		Session *sessionItem `json:"session"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &patchResp)
	if !patchResp.OK || !patchResp.Changed || patchResp.Model != "model-b" || patchResp.Session == nil || patchResp.Session.Model != "model-b" {
		t.Fatalf("patch resp=%+v", patchResp)
	}
	stored, _ := e.ts.Get("s-1")
	if stored == nil || stored.Model != "model-b" {
		t.Fatalf("model not persisted: %+v", stored)
	}
	// 再读列表回显新模型。
	w = e.do(t, http.MethodGet, "/api/sessions?q=s-1", "")
	var reread sessionListResp
	_ = json.Unmarshal(w.Body.Bytes(), &reread)
	if reread.Total != 1 || reread.Sessions[0].Model != "model-b" {
		t.Fatalf("reread after patch=%+v", reread.Sessions)
	}
	// 同值幂等（changed=false）；default_model 别名可用；不存在 404；缺字段 400。
	w = e.do(t, http.MethodPatch, "/api/sessions/s-1", `{"model":"model-b"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"changed":false`) {
		t.Fatalf("same model patch status=%d body=%s", w.Code, w.Body.String())
	}
	w = e.do(t, http.MethodPatch, "/api/sessions/s-2", `{"default_model":"model-c"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("default_model alias status=%d body=%s", w.Code, w.Body.String())
	}
	if stored, _ := e.ts.Get("s-2"); stored == nil || stored.Model != "model-c" {
		t.Errorf("default_model alias not persisted: %+v", stored)
	}
	if w := e.do(t, http.MethodPatch, "/api/sessions/no-such", `{"model":"x"}`); w.Code != http.StatusNotFound {
		t.Fatalf("patch missing status=%d, want 404", w.Code)
	}
	if w := e.do(t, http.MethodPatch, "/api/sessions/s-1", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("patch missing model status=%d, want 400", w.Code)
	}
	_ = time.Now
}

func TestSessionTitle_FallbackOnlyUserContent(t *testing.T) {
	// Prompt 含注入块 + 用户消息围栏：只取围栏后的用户消息。
	prompt := "--- L1 全局 · config.yaml ---\n（未配置全局系统提示词）\n\n--- 用户消息 ---\n帮我修复登录超时"
	tk := &model.Task{ID: "t1", Prompt: prompt}
	if got := sessionTitle(tk); got != "帮我修复登录超时" {
		t.Fatalf("sessionTitle=%q want 用户消息", got)
	}
	// EventUser 优先于 Prompt。
	tk.Events = []model.TaskEvent{{Type: model.EventUser, Text: "事件里的消息"}}
	if got := sessionTitle(tk); got != "事件里的消息" {
		t.Fatalf("EventUser 优先 sessionTitle=%q", got)
	}
	// 压成单行。
	tk.Events = nil
	tk.Prompt = "--- 用户消息 ---\n第一行\n第二行"
	if got := sessionTitle(tk); got != "第一行 第二行" {
		t.Fatalf("单行折叠 sessionTitle=%q", got)
	}
	// 限长 24 个 rune（+ …）。
	long := strings.Repeat("字", 30)
	tk.Prompt = "--- 用户消息 ---\n" + long
	got := sessionTitle(tk)
	if got != strings.Repeat("字", 24)+"…" {
		t.Fatalf("限长 24 sessionTitle=%q", got)
	}
	// 空用户消息退回 ID。
	if got := sessionTitle(&model.Task{ID: "t2"}); got != "t2" {
		t.Fatalf("空 prompt sessionTitle=%q want t2", got)
	}
}
