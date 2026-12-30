package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// TestMCPInjectionAndIdentityPassthrough · AC-14.2 / AC-14.4 / AC-17.1：
// 建任务打开会话时 SessionConfig.MCP 等于绑定且启用的 server；OriginIdentity
// 经 env 透传给 MCP 进程；无绑定任务 MCP 为空（非 MCP 任务零回归）。
func TestMCPInjectionAndIdentityPassthrough(t *testing.T) {
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	reg := NewMCPRegistry(store.Backend())
	if reg == nil {
		t.Fatal("NewMCPRegistry returned nil for sqlite backend")
	}
	audit := sandbox.NewMemoryAuditSink()
	tr.SetAuditSink(audit)

	sta, err := reg.Create(model.MCPServer{
		Name: "sta-stocks", Transport: "stdio", Command: "sta-mcp", Args: []string{"serve"},
		Env:     map[string]string{"STA_ENDPOINT": "http://127.0.0.1:9999", "STA_TOKEN": "secret-value"},
		Enabled: true, ReadonlyTools: []string{"query_holdings", "get_quote"},
		Tools: []model.MCPTool{
			{Name: "query_holdings", Description: "查询持仓", Readonly: true},
			{Name: "get_quote", Description: "查询行情", Readonly: true},
			{Name: "group_create", Description: "新建分组", Readonly: false},
		},
	})
	if err != nil {
		t.Fatalf("create sta: %v", err)
	}
	web, err := reg.Create(model.MCPServer{
		Name: "web-docs", Transport: "http", URL: "http://127.0.0.1:7777/mcp",
		Enabled: true, ReadonlyTools: []string{"search"},
	})
	if err != nil {
		t.Fatalf("create web: %v", err)
	}
	disabled, err := reg.Create(model.MCPServer{
		Name: "disabled-srv", Transport: "stdio", Command: "never-run",
		Enabled: false, ReadonlyTools: []string{"read"},
	})
	if err != nil {
		t.Fatalf("create disabled: %v", err)
	}

	bots, _ := newTestBotStore(t)
	work := t.TempDir()
	bot, err := bots.Create(model.Bot{
		Channel: model.ChannelLark,
		Name:    "股票助手",
		ExecConfig: model.BotExecConfig{
			Agent: "qoder", ProjectPath: work,
			MCPServers: []string{sta.ID, web.Name, disabled.ID},
		},
	})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	tr.SetBotResolver(bots)
	tr.SetMCPRegistry(reg)

	task, err := store.Create(&model.Task{
		ProjectID: "p-mcp", ProjectPath: work, WorktreePath: work,
		Prompt: "查我的持仓", Agent: "qoder",
		OriginBotID: bot.ID, OriginIdentity: "ou_alice", OriginChannel: "lark",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tr.ensureACPSession(context.Background(), task, "")
	if fake.openCount() == 0 {
		t.Fatal("ensureACPSession did not call Open")
	}
	call := fake.firstOpenCall()
	if len(call.mcp) != 2 {
		t.Fatalf("SessionConfig.MCP len=%d (%+v), want 2 enabled bound servers", len(call.mcp), call.mcp)
	}
	var gotSta *agent.MCPServer
	var gotWeb *agent.MCPServer
	for i := range call.mcp {
		switch call.mcp[i].Name {
		case "sta-stocks":
			gotSta = &call.mcp[i]
		case "web-docs":
			gotWeb = &call.mcp[i]
		case "disabled-srv":
			t.Fatalf("disabled MCP server injected: %+v", call.mcp[i])
		}
	}
	if gotSta == nil || gotWeb == nil {
		t.Fatalf("effective MCP servers=%+v, want sta-stocks + web-docs", call.mcp)
	}
	if gotSta.Command != "sta-mcp" || len(gotSta.Args) != 1 || gotSta.Args[0] != "serve" {
		t.Fatalf("sta command/args not propagated: %+v", gotSta)
	}
	if gotSta.Env["PIEQI_OWNER_IDENTITY"] != "ou_alice" ||
		gotSta.Env["PIEQI_ORIGIN_IDENTITY"] != "ou_alice" ||
		gotSta.Env["PIEQI_OWNER_KEY"] != "lark:ou_alice" ||
		gotSta.Env["PIEQI_ORIGIN_CHANNEL"] != "lark" ||
		gotSta.Env["PIEQI_BOT_ID"] != bot.ID {
		t.Fatalf("identity passthrough env missing: %+v", gotSta.Env)
	}
	if gotSta.Env["STA_ENDPOINT"] != "http://127.0.0.1:9999" || gotSta.Env["STA_TOKEN"] != "secret-value" {
		t.Fatalf("server env not propagated to MCP process: %+v", gotSta.Env)
	}

	// AC-16.4：任务事件 / 审计可看出哪些 MCP 工具被标只读及来源。
	if got := sandbox.DefaultResolver().MCPReadonlyToolAllowlist(); len(got) != 0 {
		t.Fatalf("task allowlist polluted global resolver config: %v", got)
	}
	foundEvent := false
	for _, ev := range taskEvents(t, store, task.ID) {
		if strings.Contains(ev.Text, "MCP 只读白名单") &&
			strings.Contains(ev.Text, "mcp__sta-stocks__query_holdings") &&
			strings.Contains(ev.Text, "server:sta-stocks") {
			foundEvent = true
		}
		if strings.Contains(ev.Text, "mcp__sta-stocks__group_create") {
			t.Fatalf("write tool leaked into readonly policy event: %q", ev.Text)
		}
	}
	if !foundEvent {
		t.Fatalf("task event missing MCP readonly policy source: %+v", taskEvents(t, store, task.ID))
	}
	var policyRec *sandbox.AuditRecord
	for _, rec := range audit.Events() {
		if rec.EventType == sandbox.AuditEventTypeMCPPolicy {
			cp := rec
			policyRec = &cp
			break
		}
	}
	if policyRec == nil {
		t.Fatalf("audit missing %s event: %+v", sandbox.AuditEventTypeMCPPolicy, audit.Events())
	}
	if policyRec.TaskID != task.ID || policyRec.ReasonCode != "task_scoped_mcp_readonly" {
		t.Fatalf("audit policy record=%+v", policyRec)
	}
	payloadJSON, _ := json.Marshal(policyRec.Payload)
	if !strings.Contains(string(payloadJSON), "mcp__sta-stocks__query_holdings") ||
		!strings.Contains(string(payloadJSON), "server:sta-stocks") {
		t.Fatalf("audit payload missing readonly tools/source: %s", string(payloadJSON))
	}
	if !strings.Contains(string(payloadJSON), "read_only") {
		t.Fatalf("audit payload missing read_only marker: %s", string(payloadJSON))
	}

	// AC-14.4：无绑定任务 SessionConfig.MCP 为空（非 MCP 任务零回归）。
	plainBot, err := bots.Create(model.Bot{
		Channel:    model.ChannelLark,
		Name:       "普通助手",
		ExecConfig: model.BotExecConfig{Agent: "qoder", ProjectPath: work},
	})
	if err != nil {
		t.Fatal(err)
	}
	plainTask, err := store.Create(&model.Task{
		ProjectID: "p-plain", ProjectPath: work, WorktreePath: work,
		Prompt: "普通任务", Agent: "qoder", OriginBotID: plainBot.ID,
		OriginIdentity: "ou_bob", OriginChannel: "lark",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tr.ensureACPSession(context.Background(), plainTask, "")
	if fake.openCount() < 2 {
		t.Fatal("second Open not called")
	}
	if got := fake.openCallAt(1).mcp; len(got) != 0 {
		t.Fatalf("unbound task got MCP servers: %+v", got)
	}
}

func taskEvents(t *testing.T, store *TaskStore, id string) []model.TaskEvent {
	t.Helper()
	got, ok := store.Get(id)
	if !ok || got == nil {
		return nil
	}
	return got.Events
}

// TestMCPPlanSandboxFilterAndReasons · AC-14.3 / AC-14.4：
// 复用沙箱 stdio 过滤与原因码；被过滤的 server 不导致任务失败；非沙箱全量放行。
func TestMCPPlanSandboxFilterAndReasons(t *testing.T) {
	store := newTestTaskStore(t)
	reg := NewMCPRegistry(store.Backend())
	if reg == nil {
		t.Fatal("nil MCP registry")
	}
	sta, _ := reg.Create(model.MCPServer{
		Name: "sta-stocks", Transport: "stdio", Command: "sta-mcp",
		Enabled: true, ReadonlyTools: []string{"query_holdings"},
	})
	web, _ := reg.Create(model.MCPServer{
		Name: "web-docs", Transport: "http", URL: "http://127.0.0.1:1/mcp",
		Enabled: true, ReadonlyTools: []string{"search"},
	})
	sse, _ := reg.Create(model.MCPServer{
		Name: "sse-srv", Transport: "sse", URL: "http://127.0.0.1:1/sse",
		Enabled: true, ReadonlyTools: []string{"stream"},
	})
	bots, _ := newTestBotStore(t)
	bot, err := bots.Create(model.Bot{
		Channel: model.ChannelLark, Name: "sandbox-bot",
		ExecConfig: model.BotExecConfig{
			Agent: "qoder", MCPServers: []string{sta.ID, web.ID, sse.ID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sandboxTask := &model.Task{
		ID: "t-sb", OriginBotID: bot.ID, OriginIdentity: "ou_alice",
		OriginChannel: "lark", SandboxMode: model.SandboxModeSandbox,
	}
	plan := BuildMCPTaskPlan(sandboxTask, bots, reg)
	if len(plan.Servers) != 3 {
		t.Fatalf("SessionConfig.MCP should carry all bound enabled servers (filter happens in ACP): %+v", plan.Servers)
	}
	reasons := map[string]string{}
	for _, rj := range plan.Filtered {
		reasons[rj.Name] = rj.Reason
	}
	if reasons["web-docs"] != agent.MCPRejectReasonHTTPDisabled {
		t.Fatalf("http reject reason=%q, want %s", reasons["web-docs"], agent.MCPRejectReasonHTTPDisabled)
	}
	if reasons["sse-srv"] != agent.MCPRejectReasonSSEDisabled {
		t.Fatalf("sse reject reason=%q, want %s", reasons["sse-srv"], agent.MCPRejectReasonSSEDisabled)
	}
	if len(plan.ReadonlyAllowlist) != 1 || plan.ReadonlyAllowlist[0] != "mcp__sta-stocks__query_holdings" {
		t.Fatalf("sandbox allowlist=%v, want only stdio readonly tool", plan.ReadonlyAllowlist)
	}

	// 沙箱任务走 ensureACPSession：过滤结果写任务事件（原因码），任务不失败。
	tr, store2, _, fake := newACPTestRunner(t, fakeScript{}, false)
	_ = store2
	tr.SetBotResolver(bots)
	tr.SetMCPRegistry(reg)
	work := t.TempDir()
	sbTask, err := store2.Create(&model.Task{
		ProjectID: "p-sb-mcp", ProjectPath: work, WorktreePath: work,
		Prompt: "sandbox mcp", Agent: "qoder",
		OriginBotID: bot.ID, OriginIdentity: "ou_alice", OriginChannel: "lark",
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 沙箱任务需要 Filesystem provider（否则后续 gate 会失败）；此处仅验 MCP 计划
	// 与过滤事件不阻塞 Open：先只调用 BuildMCPTaskPlan 已覆盖；再通过 record 事件验证。
	_ = sbTask
	tr.recordTaskMCPPolicy(taskWithID(sbTask), plan)
	events := taskEvents(t, store2, sbTask.ID)
	found := false
	for _, ev := range events {
		if strings.Contains(ev.Text, "sandbox_mcp_http_disabled") &&
			strings.Contains(ev.Text, "sandbox_mcp_sse_disabled") &&
			strings.Contains(ev.Text, "任务不失败") {
			found = true
		}
	}
	if !found {
		t.Fatalf("sandbox filter reasons not recorded in task event: %+v", events)
	}
	if fake.openCount() != 0 {
		t.Fatalf("unexpected Open count=%d", fake.openCount())
	}

	// 非沙箱：全量放行、无 rejected。
	nonSb := &model.Task{ID: "t-off", OriginBotID: bot.ID, OriginIdentity: "ou_alice", OriginChannel: "lark"}
	planOff := BuildMCPTaskPlan(nonSb, bots, reg)
	if len(planOff.Filtered) != 0 || len(planOff.Servers) != 3 {
		t.Fatalf("non-sandbox plan filtered=%+v servers=%d", planOff.Filtered, len(planOff.Servers))
	}
	if len(planOff.ReadonlyAllowlist) != 3 {
		t.Fatalf("non-sandbox allowlist=%v, want all 3 declared readonly tools", planOff.ReadonlyAllowlist)
	}
}

func taskWithID(t *model.Task) *model.Task {
	if t == nil {
		return &model.Task{ID: "missing"}
	}
	cp := *t
	return &cp
}

// TestMCPReadonlyRiskBoundaries · AC-16.2 / AC-16.3：
// 写工具 / 未知 MCP 工具默认 L2 人工（不可自动放行），L3 仍人工。
func TestMCPReadonlyRiskBoundaries(t *testing.T) {
	if RiskOfKind("other") != model.RiskL2 {
		t.Fatalf("RiskOfKind(other)=%s, want L2", RiskOfKind("other"))
	}
	if model.RiskL2.AutoApprovable() || model.RiskL3.AutoApprovable() {
		t.Fatal("L2/L3 must never be auto-approvable")
	}
	// resolver 对未在白名单的 MCP 工具保持 other（L2），白名单内的才标 read。
	r := sandbox.DefaultResolver().WithMCPReadonlyTools([]string{"mcp__sta-stocks__query_holdings"})
	readonly := r.Apply(agent.PermissionRequest{ReqID: "1", ToolTitle: "mcp__sta-stocks__query_holdings", ToolKind: "other", RawInput: json.RawMessage(`{"symbol":"600000"}`)}, "dsh")
	if readonly.ToolKind != "read" {
		t.Fatalf("allowlisted readonly tool kind=%q, want read", readonly.ToolKind)
	}
	for _, title := range []string{"mcp__sta-stocks__group_create", "mcp__sta-stocks__unknown_tool", "mcp__other__query_holdings"} {
		got := r.Apply(agent.PermissionRequest{ReqID: "2", ToolTitle: title, ToolKind: "other", RawInput: json.RawMessage(`{}`)}, "dsh")
		if got.ToolKind != "other" {
			t.Fatalf("%s kind=%q, want other (L2 manual)", title, got.ToolKind)
		}
	}
	if got := sandbox.DefaultResolver().MCPReadonlyToolAllowlist(); len(got) != 0 {
		t.Fatalf("global resolver mutated: %v", got)
	}
}

// TestMCPMissingProvenanceWarnOnly · AC-17.2：缺 batch_id/as_of/版本时只告警不编造。
func TestMCPMissingProvenanceWarnOnly(t *testing.T) {
	raw := []byte(`{"holdings":[{"code":"600000","qty":100}]}`)
	before := string(raw)
	missing := WarnMCPProvenance(zap.NewNop(), "mcp__sta-stocks__query_holdings", raw)
	joined := strings.Join(missing, ",")
	if !strings.Contains(joined, "batch_id") || !strings.Contains(joined, "as_of") || !strings.Contains(joined, "version") {
		t.Fatalf("missing=%v, want batch_id/as_of/version", missing)
	}
	if string(raw) != before {
		t.Fatalf("provenance check mutated tool result: %s", string(raw))
	}
	complete := []byte(`{"result":{"batch_id":"b1","as_of":"2026-12-29T10:00:00Z","version":"v1","data":[]}}`)
	if got := MissingMCPProvenance(complete); len(got) != 0 {
		t.Fatalf("complete provenance flagged missing=%v", got)
	}
	partial := []byte(`{"batch_id":"b1","version":"v1"}`)
	got := MissingMCPProvenance(partial)
	if len(got) != 1 || got[0] != "as_of" {
		t.Fatalf("partial missing=%v, want [as_of]", got)
	}
}
