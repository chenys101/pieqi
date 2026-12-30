package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/gin-gonic/gin"
)

type healthFakeChannelProvider struct {
	status map[string]core.ChannelRuntimeStatus
}

func (f healthFakeChannelProvider) ChannelRuntimeStatus(botID string) (core.ChannelRuntimeStatus, bool) {
	st, ok := f.status[botID]
	return st, ok
}

// TestBotHealth · P1-D / TK-16（AC-26.2）：健康聚合检查项（员工配置完整性 / MCP 连接 /
// 渠道 / 沙箱 doctor，复用现有 doctor），每项含 status/message/action；实时计算。
func TestBotHealth(t *testing.T) {
	srv, r, bs, ts := newBotP1CTest(t)
	r.GET("/api/bots/:id/health", srv.getBotHealth)
	r.GET("/api/bots/:id/health-checks", srv.getBotHealth)
	r.GET("/api/bots/:id/health-diagnosis", srv.getBotHealth)

	reg := core.NewMCPRegistry(ts.Backend())
	if reg == nil {
		t.Fatal("MCP registry nil")
	}
	srv.SetMCPServerRegistry(reg)
	mcpSrv, err := reg.Create(model.MCPServer{Name: "sta-stocks", Transport: "stdio", Command: "sta-mcp", Enabled: true})
	if err != nil {
		t.Fatalf("create MCP: %v", err)
	}
	project := mkDir(t, t.TempDir(), "proj")
	bot, err := bs.Create(model.Bot{
		Channel: model.ChannelLark, Name: "小派", AppID: "app-health",
		ExecConfig: model.BotExecConfig{
			Agent: "claude", Model: "m-health", ProjectPath: project,
			Sandbox: true, MCPServers: []string{mcpSrv.ID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv.SetMCPTester(func(ctx context.Context, srv model.MCPServer) core.MCPTestResult {
		return core.MCPTestResult{OK: true, LatencyMS: 12, Tools: []core.MCPRemoteTool{{Name: "query_holdings", Readonly: true}}}
	})
	srv.SetChannelHealthProvider(healthFakeChannelProvider{status: map[string]core.ChannelRuntimeStatus{
		bot.ID: {Channel: "lark", Mode: "longconn", Status: core.ChannelStatusConnected, Connected: true},
	}})
	srv.SetSandboxDoctorRunner(func(ctx context.Context) (doctor.Report, error) {
		return doctor.Report{Health: doctor.HealthHealthy, Summary: doctor.Summary{Total: 9, Passed: 9}}, nil
	})

	type healthResp struct {
		BotID         string                `json:"bot_id"`
		Status        string                `json:"status"`
		OverallStatus string                `json:"overall_status"`
		Message       string                `json:"message"`
		Live          bool                  `json:"live"`
		Checks        []botHealthCheck      `json:"checks"`
		HealthChecks  []botHealthCheck      `json:"health_checks"`
		ChannelHealth core.BotChannelHealth `json:"channel_health"`
	}
	get := func(path string) (*healthResp, int) {
		t.Helper()
		w := botExecDo(r, http.MethodGet, path, nil)
		var out healthResp
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return &out, w.Code
	}

	// 1) 全部健康：4 类检查项齐全，每项 {status,message,action}，实时标记 live=true。
	resp, code := get("/api/bots/" + bot.ID + "/health")
	if code != http.StatusOK {
		t.Fatalf("health code=%d", code)
	}
	if resp.BotID != bot.ID || resp.Status != healthStatusHealthy || !resp.Live {
		t.Fatalf("health resp bot=%q status=%q live=%v", resp.BotID, resp.Status, resp.Live)
	}
	if len(resp.Checks) != 4 || len(resp.HealthChecks) != 4 {
		t.Fatalf("checks=%d want 4: %+v", len(resp.Checks), resp.Checks)
	}
	wantIDs := []string{"bot_config", "mcp", "channel", "sandbox_doctor"}
	byID := map[string]botHealthCheck{}
	for i, ck := range resp.Checks {
		if ck.ID != wantIDs[i] {
			t.Errorf("check[%d] id=%q, want %q", i, ck.ID, wantIDs[i])
		}
		if ck.Status != healthStatusHealthy {
			t.Errorf("check %s status=%q, want healthy (msg=%s)", ck.ID, ck.Status, ck.Message)
		}
		if strings.TrimSpace(ck.Message) == "" {
			t.Errorf("check %s empty message", ck.ID)
		}
		if ck.Action == nil || strings.TrimSpace(ck.Action.Label) == "" || strings.TrimSpace(ck.Action.Route) == "" {
			t.Errorf("check %s missing action{label,route}: %+v", ck.ID, ck.Action)
		}
		if strings.TrimSpace(ck.Name) == "" || strings.TrimSpace(ck.Category) == "" {
			t.Errorf("check %s missing name/category: %+v", ck.ID, ck)
		}
		byID[ck.ID] = ck
	}
	if !strings.Contains(byID["mcp"].Message, "sta-stocks") || !strings.Contains(byID["mcp"].Message, "12ms") {
		t.Errorf("mcp check message=%q", byID["mcp"].Message)
	}
	if !strings.Contains(byID["channel"].Message, "正常") {
		t.Errorf("channel check message=%q", byID["channel"].Message)
	}
	if !strings.Contains(byID["sandbox_doctor"].Message, "沙箱 doctor 正常") {
		t.Errorf("sandbox doctor check message=%q", byID["sandbox_doctor"].Message)
	}
	// 别名路由同样返回聚合结构。
	if alias, code := get("/api/bots/" + bot.ID + "/health-checks"); code != http.StatusOK || len(alias.Checks) != 4 {
		t.Fatalf("health-checks alias code=%d checks=%d", code, len(alias.Checks))
	}

	// 2) 失败项可读：MCP 连接失败 / 渠道断线 / 沙箱 doctor 不健康 → error + message 可读。
	srv.SetMCPTester(func(ctx context.Context, srv model.MCPServer) core.MCPTestResult {
		return core.MCPTestResult{OK: false, Error: "命令不存在：sta-mcp"}
	})
	srv.SetChannelHealthProvider(healthFakeChannelProvider{status: map[string]core.ChannelRuntimeStatus{
		bot.ID: {Channel: "lark", Mode: "longconn", Status: core.ChannelStatusDisconnected, Connected: false, LastError: "token expired"},
	}})
	srv.SetSandboxDoctorRunner(func(ctx context.Context) (doctor.Report, error) {
		return doctor.Report{
			Health:  doctor.HealthUnhealthy,
			Summary: doctor.Summary{Total: 9, Passed: 7, Failed: 2},
		}, nil
	})
	resp, code = get("/api/bots/" + bot.ID + "/health")
	if code != http.StatusOK {
		t.Fatalf("unhealthy health code=%d", code)
	}
	if resp.Status != healthStatusError {
		t.Fatalf("overall status=%q, want error", resp.Status)
	}
	failed := map[string]botHealthCheck{}
	for _, ck := range resp.Checks {
		failed[ck.ID] = ck
	}
	if failed["mcp"].Status != healthStatusError || !strings.Contains(failed["mcp"].Message, "命令不存在：sta-mcp") {
		t.Errorf("mcp failed check=%+v", failed["mcp"])
	}
	if failed["channel"].Status != healthStatusError || !strings.Contains(failed["channel"].Message, "断线") {
		t.Errorf("channel failed check=%+v", failed["channel"])
	}
	if failed["sandbox_doctor"].Status != healthStatusError || !strings.Contains(failed["sandbox_doctor"].Message, "不健康") {
		t.Errorf("sandbox doctor failed check=%+v", failed["sandbox_doctor"])
	}

	// 3) 配置不完整：error + action 指向修复入口 /employees。
	bad, err := bs.Create(model.Bot{Channel: model.ChannelLark, Name: "缺配置"})
	if err != nil {
		t.Fatal(err)
	}
	resp, code = get("/api/bots/" + bad.ID + "/health")
	if code != http.StatusOK {
		t.Fatalf("bad bot health code=%d", code)
	}
	if resp.Checks[0].ID != "bot_config" || resp.Checks[0].Status != healthStatusError {
		t.Fatalf("bad config check=%+v", resp.Checks[0])
	}
	if !strings.Contains(resp.Checks[0].Message, "未配置") || resp.Checks[0].Action == nil || resp.Checks[0].Action.Route != "/employees" {
		t.Errorf("bad config check message/action=%+v", resp.Checks[0])
	}
	if resp.Status != healthStatusError {
		t.Errorf("bad bot overall=%q, want error", resp.Status)
	}

	// 4) 不存在的员工 404。
	if w := botExecDo(r, http.MethodGet, "/api/bots/no-such/health", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing bot health code=%d, want 404", w.Code)
	}
}

// TestBotModelTest · P1-D / TK-16（AC-26.3）：模型 / 渠道单项测试入口（延迟 / 可用性），
// 失败可读。
func TestBotModelTest(t *testing.T) {
	srv, r, bs, _ := newBotP1CTest(t)
	r.POST("/api/bots/:id/test-model", srv.postBotModelTest)
	r.POST("/api/bots/:id/model-test", srv.postBotModelTest)
	r.POST("/api/bots/:id/test-channel", srv.postBotChannelTest)
	r.POST("/api/bots/:id/channel-test", srv.postBotChannelTest)

	project := mkDir(t, t.TempDir(), "proj")
	bot, err := bs.Create(model.Bot{
		Channel: model.ChannelLark, Name: "小派",
		ExecConfig: model.BotExecConfig{Agent: "claude", Model: "model-a", ProjectPath: project},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) 模型测试成功：延迟 + 可用性 + 请求模型覆盖。
	var gotAgent, gotModel string
	srv.SetModelTester(func(ctx context.Context, agentName, targetModel string) modelTestResult {
		gotAgent, gotModel = agentName, targetModel
		return modelTestResult{
			OK: true, Status: healthStatusHealthy, LatencyMS: 37,
			Agent: agentName, Model: targetModel, Message: "模型可用（延迟 37ms）",
			AvailableModels: []string{"model-a", "model-b"},
		}
	})
	w := botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/test-model", map[string]any{"model": "model-b"})
	if w.Code != http.StatusOK {
		t.Fatalf("model test code=%d body=%s", w.Code, w.Body.String())
	}
	var mr modelTestResult
	if err := json.Unmarshal(w.Body.Bytes(), &mr); err != nil {
		t.Fatal(err)
	}
	if !mr.OK || mr.Status != healthStatusHealthy || mr.LatencyMS != 37 || mr.Model != "model-b" {
		t.Fatalf("model test resp=%+v", mr)
	}
	if gotAgent != "claude" || gotModel != "model-b" {
		t.Errorf("tester called with agent=%q model=%q, want claude/model-b", gotAgent, gotModel)
	}
	if mr.Message == "" || mr.CheckedAt.IsZero() {
		t.Errorf("model test missing message/checked_at: %+v", mr)
	}
	// 别名 /model-test 可用。
	if w := botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/model-test", nil); w.Code != http.StatusOK {
		t.Fatalf("model-test alias code=%d", w.Code)
	}

	// 2) 模型测试失败：ok=false + 可读中文错误；HTTP 仍为 200（与 MCP 测试同形）。
	srv.SetModelTester(func(ctx context.Context, agentName, targetModel string) modelTestResult {
		return modelTestResult{
			OK: false, Status: healthStatusError, LatencyMS: 5,
			Agent: agentName, Model: targetModel,
			Message: "模型测试失败：模型不可用：" + targetModel,
			Error:   "模型不可用：" + targetModel,
		}
	})
	w = botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/test-model", map[string]any{"model": "no-such-model"})
	if w.Code != http.StatusOK {
		t.Fatalf("failed model test code=%d body=%s", w.Code, w.Body.String())
	}
	var failed modelTestResult
	_ = json.Unmarshal(w.Body.Bytes(), &failed)
	if failed.OK || failed.Status != healthStatusError || !strings.Contains(failed.Message, "模型不可用") || failed.Error == "" {
		t.Fatalf("failed model test resp=%+v", failed)
	}

	// 3) 默认实现：员工未配置 agent 时给出可读失败（不 spawn 任何进程）。
	srv.SetModelTester(nil)
	noAgent, err := bs.Create(model.Bot{Channel: model.ChannelLark, Name: "无引擎"})
	if err != nil {
		t.Fatal(err)
	}
	w = botExecDo(r, http.MethodPost, "/api/bots/"+noAgent.ID+"/test-model", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("no-agent model test code=%d body=%s", w.Code, w.Body.String())
	}
	var noAgentRes modelTestResult
	_ = json.Unmarshal(w.Body.Bytes(), &noAgentRes)
	if noAgentRes.OK || noAgentRes.Status != healthStatusError || !strings.Contains(noAgentRes.Message, "未配置执行引擎") {
		t.Fatalf("no-agent model test resp=%+v", noAgentRes)
	}
	if w := botExecDo(r, http.MethodPost, "/api/bots/no-such/test-model", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing bot model test code=%d, want 404", w.Code)
	}

	// 4) 渠道单项测试：在线 → 可用 + 延迟；断线 → 失败可读。
	srv.SetChannelHealthProvider(healthFakeChannelProvider{status: map[string]core.ChannelRuntimeStatus{
		bot.ID: {Channel: "lark", Mode: "longconn", Status: core.ChannelStatusConnected, Connected: true},
	}})
	w = botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/test-channel", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("channel test code=%d body=%s", w.Code, w.Body.String())
	}
	var cr channelTestResult
	_ = json.Unmarshal(w.Body.Bytes(), &cr)
	if !cr.OK || cr.Status != healthStatusHealthy || cr.LatencyMS < 0 || !strings.Contains(cr.Message, "渠道可用") {
		t.Fatalf("channel test resp=%+v", cr)
	}
	srv.SetChannelHealthProvider(healthFakeChannelProvider{status: map[string]core.ChannelRuntimeStatus{
		bot.ID: {Channel: "lark", Mode: "longconn", Status: core.ChannelStatusDisconnected, Connected: false, LastError: "network down"},
	}})
	w = botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/test-channel", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("channel failed test code=%d", w.Code)
	}
	var crFail channelTestResult
	_ = json.Unmarshal(w.Body.Bytes(), &crFail)
	if crFail.OK || crFail.Status != healthStatusError || !strings.Contains(crFail.Message, "断线") || crFail.Error == "" {
		t.Fatalf("channel failed test resp=%+v", crFail)
	}
	// 无运行态 provider → 未接入运行态可读失败。
	srv.SetChannelHealthProvider(nil)
	w = botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/test-channel", nil)
	var crUnknown channelTestResult
	_ = json.Unmarshal(w.Body.Bytes(), &crUnknown)
	if crUnknown.OK || crUnknown.Status != healthStatusWarning || !strings.Contains(crUnknown.Message, "未接入运行态") {
		t.Fatalf("channel unknown test resp=%+v", crUnknown)
	}
	// 别名路由可用。
	if w := botExecDo(r, http.MethodPost, "/api/bots/"+bot.ID+"/channel-test", nil); w.Code != http.StatusOK {
		t.Fatalf("channel-test alias code=%d", w.Code)
	}
	_ = gin.TestMode
}
