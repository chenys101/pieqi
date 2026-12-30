package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

// TestBotContext · P1-D / TK-14（AC-23.1）：上下文检查器只读聚合 prompt 全块 / 工具
// （含 MCP 绑定）/ 沙箱 / 渠道 / 记忆文件清单 / 最近活动；绑定当前员工+会话+owner，
// 切换会话或 owner 不串台，导出只读不改任何状态。
func TestBotContext(t *testing.T) {
	e := newBotMvpTest(t)
	gate := e.srv.auth.BindOpGateMiddleware()
	e.r.GET("/api/bots/:id/context", gate, e.srv.getBotContext)

	project := t.TempDir()
	bot, err := e.bots.Create(model.Bot{
		Channel: model.ChannelLark, Name: "小派", SysPrompt: "只答可溯源数字", AppID: "app-ctx",
		ExecConfig: model.BotExecConfig{
			Agent: "claude", Model: "magpie", ProjectPath: project,
			ConversationEnabled: true, Sandbox: true, AllowedUsers: []string{"ou_a"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.bots.Create(model.Bot{
		Channel: model.ChannelLark, Name: "别人", ExecConfig: model.BotExecConfig{Agent: "claude", ProjectPath: project},
	})
	if err != nil {
		t.Fatal(err)
	}

	ms := e.srv.memoryStore()
	if ms == nil {
		t.Fatal("memory store not derived")
	}
	ownerA := core.NormalizeOwnerKey("web", "admin")
	ownerB := core.NormalizeOwnerKey("web", "ou_b")
	if err := ms.AddEntry(bot.ID, "", core.MemoryTierTeam, "团队记忆：口径统一"); err != nil {
		t.Fatal(err)
	}
	if err := ms.AddEntry(bot.ID, ownerA, core.MemoryTierPersonal, "A 的私有记忆"); err != nil {
		t.Fatal(err)
	}
	if err := ms.AddEntry(bot.ID, ownerB, core.MemoryTierPersonal, "B 的私有记忆"); err != nil {
		t.Fatal(err)
	}
	memBefore, _ := ms.ReadFile(bot.ID, core.MemoryFileMemory)

	now := time.Now().UTC()
	mkTask := func(id, botID, chatID string, at time.Time) {
		t.Helper()
		_, err := e.tasks.Create(&model.Task{
			ID: id, OriginBotID: botID, OriginChannel: "web", OriginIdentity: "admin",
			OriginChatID: chatID, Status: model.TaskCompleted, Prompt: "任务 " + id,
			CreatedAt: at, UpdatedAt: at,
		})
		if err != nil {
			t.Fatalf("create task %s: %v", id, err)
		}
	}
	mkTask("ctx-t1", bot.ID, "conv-ctx-1", now.Add(-3*time.Minute))
	mkTask("ctx-t2", bot.ID, "conv-ctx-1", now.Add(-2*time.Minute))
	// 另一员工的任务不应出现在当前员工最近活动里。
	_, err = e.tasks.Create(&model.Task{
		ID: "ctx-other", OriginBotID: other.ID, OriginChannel: "web", OriginIdentity: "admin",
		OriginChatID: "conv-other", Status: model.TaskCompleted, Prompt: "别人的任务",
		CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	tasksBefore := len(e.tasks.List())

	type ctxResp struct {
		BotID    string `json:"bot_id"`
		ReadOnly bool   `json:"read_only"`
		Scope    struct {
			OwnerKey       string `json:"owner_key"`
			Identity       string `json:"identity"`
			ConversationID string `json:"conversationId"`
			Channel        string `json:"channel"`
			ChatType       string `json:"chat_type"`
			Source         string `json:"source"`
		} `json:"scope"`
		Blocks []struct {
			Layer  string `json:"layer"`
			Source string `json:"source"`
			Text   string `json:"text"`
			Chars  int    `json:"chars"`
			Data   bool   `json:"data"`
		} `json:"blocks"`
		TotalChars int `json:"total_chars"`
		Prompt     struct {
			Blocks     []map[string]any `json:"blocks"`
			TotalChars int              `json:"total_chars"`
		} `json:"prompt"`
		Tools struct {
			Agent       string   `json:"agent"`
			Model       string   `json:"model"`
			MCPBindings []any    `json:"mcp_bindings"`
			ReadonlyMCP []string `json:"readonly_mcp_tools"`
		} `json:"tools"`
		Sandbox struct {
			Enabled bool   `json:"enabled"`
			Mode    string `json:"mode"`
		} `json:"sandbox"`
		Channel struct {
			Channel string `json:"channel"`
			Bound   bool   `json:"bound"`
			AppID   string `json:"app_id"`
			Ready   bool   `json:"ready"`
		} `json:"channel"`
		Memory struct {
			OwnerKey string `json:"owner_key"`
			Count    int    `json:"count"`
			Files    []struct {
				Name string `json:"name"`
			} `json:"files"`
		} `json:"memory"`
		Activity struct {
			Count  int `json:"count"`
			Total  int `json:"total"`
			Recent []struct {
				ID            string `json:"id"`
				Status        string `json:"status"`
				OriginChannel string `json:"origin_channel"`
			} `json:"recent"`
		} `json:"activity"`
	}
	getCtx := func(path string, internal bool) (*httptest.ResponseRecorder, ctxResp) {
		t.Helper()
		w := e.do(t, "GET", path, nil, internal)
		var out ctxResp
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}

	base := "/api/bots/" + bot.ID + "/context"
	w, resp := getCtx(base+"?owner_key=web:admin&identity=admin&conversationId=conv-ctx-1&channel=web&chat_type=p2p", true)
	if w.Code != http.StatusOK {
		t.Fatalf("context code=%d body=%s", w.Code, w.Body.String())
	}
	if resp.BotID != bot.ID || !resp.ReadOnly {
		t.Errorf("context header = bot=%q readonly=%v", resp.BotID, resp.ReadOnly)
	}
	if resp.Scope.OwnerKey != ownerA || resp.Scope.ConversationID != "conv-ctx-1" ||
		resp.Scope.Channel != "web" || resp.Scope.Source != "query" {
		t.Errorf("scope = %+v", resp.Scope)
	}
	if len(resp.Blocks) < 5 {
		t.Fatalf("blocks = %d, want >=5 (L1/L3/CTX/MEM resident/MEM personal)", len(resp.Blocks))
	}
	if resp.TotalChars == 0 || len(resp.Prompt.Blocks) != len(resp.Blocks) {
		t.Errorf("prompt blocks mismatch: total=%d nested=%d", resp.TotalChars, len(resp.Prompt.Blocks))
	}
	findBlock := func(layer, substr string) string {
		for _, b := range resp.Blocks {
			if b.Layer == layer && (substr == "" || strings.Contains(b.Text, substr)) {
				return b.Text
			}
		}
		return ""
	}
	ctxText := findBlock("CTX", "")
	if !strings.Contains(ctxText, "会话：conv-ctx-1") || !strings.Contains(ctxText, "owner："+ownerA) ||
		!strings.Contains(ctxText, "Web 对话") {
		t.Errorf("CTX block = %q", ctxText)
	}
	personal := findBlock("MEM", "A 的私有记忆")
	if personal == "" || strings.Contains(personal, "B 的私有记忆") || !strings.Contains(personal, "A 的私有记忆") {
		t.Errorf("personal memory block leaked/wrong: %q", personal)
	}
	if resp.Tools.Agent != "claude" || resp.Tools.Model != "magpie" {
		t.Errorf("tools agent/model = %+v", resp.Tools)
	}
	if resp.Tools.MCPBindings == nil {
		t.Errorf("tools.mcp_bindings should be explicit array, got nil")
	}
	if !resp.Sandbox.Enabled || resp.Sandbox.Mode != "sandbox" {
		t.Errorf("sandbox = %+v", resp.Sandbox)
	}
	if resp.Channel.Channel != "lark" || !resp.Channel.Bound || resp.Channel.AppID != "app-ctx" || !resp.Channel.Ready {
		t.Errorf("channel = %+v", resp.Channel)
	}
	if resp.Memory.Count == 0 || len(resp.Memory.Files) == 0 {
		t.Errorf("memory files = %+v", resp.Memory)
	}
	foundMemoryFile := false
	for _, f := range resp.Memory.Files {
		if f.Name == core.MemoryFileMemory {
			foundMemoryFile = true
		}
	}
	if !foundMemoryFile {
		t.Errorf("memory files missing %s: %+v", core.MemoryFileMemory, resp.Memory.Files)
	}
	if resp.Activity.Total != 2 || resp.Activity.Count != 2 {
		t.Errorf("activity counts = count=%d total=%d, want 2/2", resp.Activity.Count, resp.Activity.Total)
	}
	seenIDs := map[string]bool{}
	for _, it := range resp.Activity.Recent {
		seenIDs[it.ID] = true
		if it.OriginChannel != "web" {
			t.Errorf("activity item channel = %q, want web", it.OriginChannel)
		}
	}
	if !seenIDs["ctx-t1"] || !seenIDs["ctx-t2"] || seenIDs["ctx-other"] {
		t.Errorf("activity items = %+v", resp.Activity.Recent)
	}

	// 切换会话：CTX 随会话变化，不串台。
	w2, resp2 := getCtx(base+"?owner_key=web:admin&identity=admin&conversationId=conv-ctx-2&channel=web&chat_type=p2p", true)
	if w2.Code != http.StatusOK {
		t.Fatalf("context switch code=%d body=%s", w2.Code, w2.Body.String())
	}
	if resp2.Scope.ConversationID != "conv-ctx-2" {
		t.Errorf("scope did not switch: %+v", resp2.Scope)
	}
	ctx2 := ""
	for _, b := range resp2.Blocks {
		if b.Layer == "CTX" {
			ctx2 = b.Text
		}
	}
	if !strings.Contains(ctx2, "会话：conv-ctx-2") || strings.Contains(ctx2, "conv-ctx-1") {
		t.Errorf("CTX after switch = %q", ctx2)
	}
	if ctx2 == ctxText {
		t.Errorf("CTX identical across conversations")
	}

	// 切换 owner：个人记忆只给当前 owner，不泄漏别人的。
	w3, resp3 := getCtx(base+"?owner_key=web:ou_b&identity=ou_b&conversationId=conv-ctx-1&channel=web&chat_type=p2p", true)
	if w3.Code != http.StatusOK {
		t.Fatalf("context owner switch code=%d body=%s", w3.Code, w3.Body.String())
	}
	personal3 := ""
	for _, b := range resp3.Blocks {
		if b.Layer == "MEM" && strings.Contains(b.Source, "个人记忆") {
			personal3 = b.Text
		}
	}
	if !strings.Contains(personal3, "B 的私有记忆") || strings.Contains(personal3, "A 的私有记忆") {
		t.Errorf("owner switch leaked personal memory: %q", personal3)
	}

	// 无参默认作用域明确（Web 管理员，非 debug）。
	_, def := getCtx(base, true)
	if def.Scope.Source != "default" || def.Scope.OwnerKey != "web:admin" || def.Scope.Channel != "web" {
		t.Errorf("default scope = %+v", def.Scope)
	}
	for _, b := range def.Blocks {
		if strings.Contains(strings.ToLower(b.Text), "debug") {
			t.Errorf("default context leaked debug: %q", b.Text)
		}
	}

	// 只读：任务数 / 状态 / 记忆文件内容均不变。
	if got := len(e.tasks.List()); got != tasksBefore {
		t.Errorf("context mutated task count: %d -> %d", tasksBefore, got)
	}
	memAfter, _ := ms.ReadFile(bot.ID, core.MemoryFileMemory)
	if memAfter != memBefore {
		t.Errorf("context mutated memory file")
	}

	// 越权（外网）403。
	wExt := e.do(t, "GET", base, nil, false)
	if wExt.Code != http.StatusForbidden {
		t.Errorf("external context code=%d, want 403", wExt.Code)
	}
}

// TestBotTrajectory · P1-D / TK-14（AC-24.1）：任务/会话轨迹导出纯文本 —— 顺序段、
// superseded 标记、只读不改任务、越权 403、长会话分页/流式。
func TestBotTrajectory(t *testing.T) {
	e := newBotMvpTest(t)
	gate := e.srv.auth.BindOpGateMiddleware()
	e.r.GET("/api/bots/:id/trajectory", gate, e.srv.getBotTrajectory)
	e.r.GET("/api/bots/:id/chat/trajectory", gate, e.srv.getBotTrajectory)
	e.r.GET("/api/tasks/:id/trajectory", e.srv.getTaskTrajectory)

	project := t.TempDir()
	botA, err := e.bots.Create(model.Bot{
		Channel: model.ChannelLark, Name: "甲", ExecConfig: model.BotExecConfig{Agent: "claude", ProjectPath: project},
	})
	if err != nil {
		t.Fatal(err)
	}
	botB, err := e.bots.Create(model.Bot{
		Channel: model.ChannelLark, Name: "乙", ExecConfig: model.BotExecConfig{Agent: "claude", ProjectPath: project},
	})
	if err != nil {
		t.Fatal(err)
	}

	convSvc := core.NewConversationService(e.tasks.Backend())
	convA, err := convSvc.AppendTurn(core.AppendTurnInput{
		BotID: botA.ID, ChatID: "chatA", UserID: "admin", MessageID: "traj-m1", Text: "旧问题",
	})
	if err != nil {
		t.Fatal(err)
	}
	convB, err := convSvc.AppendTurn(core.AppendTurnInput{
		BotID: botB.ID, ChatID: "chatB", UserID: "admin", MessageID: "traj-m2", Text: "别人的问题",
	})
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	supAt := t0.Add(2 * time.Second)
	finished := t0.Add(11 * time.Second)
	oldTask := &model.Task{
		ID: "traj-old", Attempt: 1, Status: model.TaskFailed,
		OriginBotID: botA.ID, OriginChannel: "web", OriginIdentity: "admin", OriginChatID: "chatA",
		SupersededByTaskID: "traj-new", SupersededAt: &supAt,
		CreatedAt: t0, UpdatedAt: t0.Add(2 * time.Second),
		Events: []model.TaskEvent{
			{Seq: 1, Type: model.EventUser, Text: "旧问题", At: t0},
			{Seq: 2, Type: model.EventText, Text: "旧回答保留", At: t0.Add(time.Second)},
		},
	}
	newTask := &model.Task{
		ID: "traj-new", Attempt: 2, Status: model.TaskCompleted,
		OriginBotID: botA.ID, OriginChannel: "web", OriginIdentity: "admin", OriginChatID: "chatA",
		CreatedAt: t0.Add(3 * time.Second), UpdatedAt: finished, FinishedAt: &finished,
		Events: []model.TaskEvent{
			{Seq: 1, Type: model.EventUser, Text: "新问题", At: t0.Add(3 * time.Second)},
			{Seq: 2, Type: model.EventThinking, Text: "先思考", At: t0.Add(4 * time.Second)},
			{Seq: 3, Type: model.EventToolUse, ToolName: "Bash", Input: json.RawMessage(`{"command":"echo hi"}`), At: t0.Add(5 * time.Second)},
			{Seq: 4, Type: model.EventToolResult, ToolName: "Bash", Result: "hi", At: t0.Add(6 * time.Second)},
			{Seq: 5, Type: model.EventText, Text: "最终回答：hi", At: t0.Add(10 * time.Second)},
		},
	}
	otherTask := &model.Task{
		ID: "traj-b", Attempt: 1, Status: model.TaskCompleted,
		OriginBotID: botB.ID, OriginChannel: "web", OriginIdentity: "admin", OriginChatID: "chatB",
		CreatedAt: t0, UpdatedAt: t0.Add(time.Second),
		Events: []model.TaskEvent{
			{Seq: 1, Type: model.EventUser, Text: "别人的轨迹", At: t0},
			{Seq: 2, Type: model.EventText, Text: "别人的回答", At: t0.Add(time.Second)},
		},
	}
	for _, task := range []*model.Task{oldTask, newTask, otherTask} {
		if _, err := e.tasks.Create(task); err != nil {
			t.Fatalf("create %s: %v", task.ID, err)
		}
	}
	beforeOld, _ := json.Marshal(mustGetTask(t, e.tasks, "traj-old"))
	beforeNew, _ := json.Marshal(mustGetTask(t, e.tasks, "traj-new"))
	tasksBefore := len(e.tasks.List())

	// 单任务导出：纯文本、顺序段、只读。
	w := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=traj-new", nil, true)
	if w.Code != http.StatusOK {
		t.Fatalf("trajectory code=%d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Errorf("content-type = %q, want text/plain", ct)
	}
	if w.Header().Get("X-Trajectory-Read-Only") != "true" {
		t.Errorf("read-only header = %q", w.Header().Get("X-Trajectory-Read-Only"))
	}
	body := w.Body.String()
	order := []string{"用户消息", "新问题", "思考", "先思考", "工具调用 · Bash", "echo hi", "观察 · Bash", "最终回答", "最终回答：hi"}
	last := -1
	for _, marker := range order {
		idx := strings.Index(body, marker)
		if idx < 0 {
			t.Errorf("trajectory body missing %q:\n%s", marker, body)
			continue
		}
		if idx <= last {
			t.Errorf("trajectory order broken at %q", marker)
		}
		last = idx
	}
	if strings.Contains(body, "旧回答保留") {
		t.Errorf("single-task export leaked superseded task content")
	}

	// 任务路由导出同内容。
	wt := e.do(t, "GET", "/api/tasks/traj-new/trajectory", nil, true)
	if wt.Code != http.StatusOK || !strings.Contains(wt.Body.String(), "最终回答：hi") {
		t.Fatalf("task trajectory code=%d body=%s", wt.Code, wt.Body.String())
	}

	// 会话导出：旧 Attempt 叙述保留并标记 superseded；顺序旧→新。
	wc := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?conversation_id="+convA.Conversation.ID, nil, true)
	if wc.Code != http.StatusOK {
		t.Fatalf("conversation trajectory code=%d body=%s", wc.Code, wc.Body.String())
	}
	cbody := wc.Body.String()
	for _, marker := range []string{"旧回答保留", "superseded", "新问题", "最终回答：hi"} {
		if !strings.Contains(cbody, marker) {
			t.Errorf("conversation trajectory missing %q:\n%s", marker, cbody)
		}
	}
	if strings.Index(cbody, "旧回答保留") > strings.Index(cbody, "最终回答：hi") {
		t.Errorf("conversation order wrong (old should come before new):\n%s", cbody)
	}
	if wc.Header().Get("X-Trajectory-Total") != "7" {
		t.Errorf("X-Trajectory-Total = %q, want 7", wc.Header().Get("X-Trajectory-Total"))
	}

	// 分页（format=json）：limit/offset 与 has_more/next_offset。
	wj := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=traj-new&format=json&limit=2&offset=0", nil, true)
	if wj.Code != http.StatusOK {
		t.Fatalf("json trajectory code=%d body=%s", wj.Code, wj.Body.String())
	}
	var page core.TrajectoryExport
	if err := json.Unmarshal(wj.Body.Bytes(), &page); err != nil {
		t.Fatalf("parse json trajectory: %v body=%s", err, wj.Body.String())
	}
	if page.Total != 5 || len(page.Segments) != 2 || !page.HasMore || page.NextOffset != 2 ||
		!page.ReadOnly || page.Segments[0].Index != 1 || page.Segments[1].Kind != "thinking" {
		t.Errorf("page1 = %+v", page)
	}
	if wj.Header().Get("X-Trajectory-Has-More") != "true" || wj.Header().Get("X-Trajectory-Total") != "5" {
		t.Errorf("pagination headers = total=%q more=%q",
			wj.Header().Get("X-Trajectory-Total"), wj.Header().Get("X-Trajectory-Has-More"))
	}
	wj2 := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=traj-new&format=json&limit=2&offset=2", nil, true)
	var page2 core.TrajectoryExport
	if err := json.Unmarshal(wj2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("parse page2: %v", err)
	}
	if page2.Segments[0].Index != 3 || !page2.HasMore || page2.NextOffset != 4 {
		t.Errorf("page2 = %+v", page2)
	}

	// 流式导出（stream=1）：逐段写出，内容完整。
	ws := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=traj-new&stream=1", nil, true)
	if ws.Code != http.StatusOK || !strings.Contains(ws.Body.String(), "最终回答：hi") ||
		!strings.Contains(ws.Body.String(), "工具调用 · Bash") {
		t.Fatalf("stream code=%d body=%s", ws.Code, ws.Body.String())
	}

	// 只读：导出不改任务状态/内容，不增任务。
	afterOld, _ := json.Marshal(mustGetTask(t, e.tasks, "traj-old"))
	afterNew, _ := json.Marshal(mustGetTask(t, e.tasks, "traj-new"))
	if string(beforeOld) != string(afterOld) || string(beforeNew) != string(afterNew) {
		t.Errorf("trajectory export mutated tasks")
	}
	if got := len(e.tasks.List()); got != tasksBefore {
		t.Errorf("trajectory export created tasks: %d -> %d", tasksBefore, got)
	}

	// 越权 403：跨员工任务、跨员工会话、外网访问。
	if wf := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=traj-b", nil, true); wf.Code != http.StatusForbidden {
		t.Errorf("cross-bot task code=%d, want 403", wf.Code)
	}
	if wf := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?conversation_id="+convB.Conversation.ID, nil, true); wf.Code != http.StatusForbidden {
		t.Errorf("cross-bot conversation code=%d, want 403", wf.Code)
	}
	if wf := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=traj-new", nil, false); wf.Code != http.StatusForbidden {
		t.Errorf("external trajectory code=%d, want 403", wf.Code)
	}

	// 参数校验与找不到。
	if wb := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory", nil, true); wb.Code != http.StatusBadRequest {
		t.Errorf("missing selector code=%d, want 400", wb.Code)
	}
	if wn := e.do(t, "GET", "/api/bots/"+botA.ID+"/trajectory?task_id=no-such", nil, true); wn.Code != http.StatusNotFound {
		t.Errorf("missing task code=%d, want 404", wn.Code)
	}
}

func mustGetTask(t *testing.T, store *core.TaskStore, id string) *model.Task {
	t.Helper()
	tk, ok := store.Get(id)
	if !ok {
		t.Fatalf("task %s not found", id)
	}
	return tk
}
