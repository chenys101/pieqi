package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// --- AC-1.1 两层匹配 ---

func TestBotCommandParse(t *testing.T) {
	cases := []struct {
		in  string
		cmd string
		arg string
	}{
		{"/approve", "approve", ""},
		{"/approve dbg-001", "approve", "dbg-001"},
		{"/APPROVE AbC123", "approve", "AbC123"},
		{"/deny t1 理由充分", "deny", "t1 理由充分"},
		{"批准", "approve", ""},
		{"帮助", "help", ""},
		{"新话题", "new", ""},
		{"状态", "status", ""},
		{"停止", "stop", ""},
		{"拒绝", "deny", ""},
		// 裸别名只做整条精确匹配：夹在正文里不触发。
		{"帮助我写周报", "", ""},
		{"请批准这个方案", "", ""},
		{"帮我看看 /stop 是什么意思", "", ""},
		// 未知斜杠命令不拦截（交给 botFlow 建任务）。
		{"/foo bar", "", ""},
		{"", "", ""},
		{"   ", "", ""},
	}
	for _, c := range cases {
		cmd, arg := parseBotCommand(c.in)
		if cmd != c.cmd || arg != c.arg {
			t.Errorf("parse(%q) = (%q,%q), want (%q,%q)", c.in, cmd, arg, c.cmd, c.arg)
		}
	}
}

// --- 审批链路夹具：真 PermissionWire + 真 TaskRunner（ACP 路径） ---

// cmdFakeRunner 最小 agentRunner：Adapter 返回 perm 夹具的 fake adapter，
// 使 isACPPath=true（审批走 PermissionWire 而非 print hook）。
type cmdFakeRunner struct{ ad agent.AgentAdapter }

func (r *cmdFakeRunner) Open(context.Context, string, string, agent.SessionConfig) (agent.AgentAdapter, bool, error) {
	return nil, false, nil
}
func (r *cmdFakeRunner) Run(context.Context, string, string, string) error { return nil }
func (r *cmdFakeRunner) RunRich(context.Context, string, string, string, []agent.ImageInput) error {
	return nil
}
func (r *cmdFakeRunner) Cancel(context.Context, string) error    { return nil }
func (r *cmdFakeRunner) Close(string) error                      { return nil }
func (r *cmdFakeRunner) CloseWithReason(string, string) error    { return nil }
func (r *cmdFakeRunner) Adapter(string) agent.AgentAdapter       { return r.ad }
func (r *cmdFakeRunner) SessionID(string) string                 { return "" }
func (r *cmdFakeRunner) SupportsImagePrompt(string) bool         { return false }
func (r *cmdFakeRunner) SetOnSessionClosed(func(string, string)) {}

type cmdApprovalEnv struct {
	bridge *Bridge
	sender *fakeSender
	store  *TaskStore
	bots   *BotStore
	runner *TaskRunner
	fa     *fakePermAdapter
	taskID string
	bot    model.Bot
}

func newCmdApprovalEnv(t *testing.T) *cmdApprovalEnv {
	t.Helper()
	fa, bus, _, store, taskID, pw, _ := setupPermWire(t, 30*time.Second)
	runner := NewTaskRunner(zap.NewNop(), store, nil, bus, nil, "全局规则", "bypassPermissions", false, "", 0, nil, 0, 4)
	runner.SetAgentManager(&cmdFakeRunner{ad: fa}, true, 30*time.Second)
	runner.setWires(taskID, nil, pw, nil, nil, nil, nil, nil)
	t.Cleanup(pw.Unwire)

	bots, _ := newTestBotStore(t)
	bot, err := bots.Create(model.Bot{Channel: model.ChannelLark, Name: "小派",
		ExecConfig: model.BotExecConfig{Agent: "dsh", ProjectPath: t.TempDir(), AllowedUsers: []string{"ou_user"}}})
	if err != nil {
		t.Fatal(err)
	}
	// 会话归属：setupPermWire 的任务 OriginChatID=c1；补 OriginBotID 供状态展示。
	_, _ = store.Update(taskID, func(tt *model.Task) bool { tt.OriginBotID = bot.ID; return true })

	sender := &fakeSender{}
	b := NewBridge(zap.NewNop())
	b.RegisterSender("lark", sender)
	b.EnablePieqi(store, runner, bus)
	b.EnableBotFlow(BotFlowConfig{Bots: bots, StartTask: func(context.Context, *model.Task) {}})
	return &cmdApprovalEnv{bridge: b, sender: sender, store: store, bots: bots, runner: runner, fa: fa, taskID: taskID, bot: bot}
}

func (e *cmdApprovalEnv) msg(content string) model.Message {
	return model.Message{Channel: model.ChannelLark, BotID: e.bot.ID, ChatID: "c1",
		UserID: "ou_user", Content: content, ChatType: "p2p", MessageID: "om_" + content}
}

func (e *cmdApprovalEnv) lastReply(t *testing.T) string {
	t.Helper()
	if len(e.sender.sent) == 0 {
		t.Fatal("no reply sent")
	}
	return e.sender.sent[len(e.sender.sent)-1]
}

// --- AC-1.2 / 1.3 / 1.7：批准闭环 + targeting + 不建新任务 ---

func TestBotCommandApprove(t *testing.T) {
	e := newCmdApprovalEnv(t)
	e.fa.emitPerm(permReq("req-1", "Write file", "edit", standardOptions()))
	waitForStatus(t, e.store, e.taskID, model.TaskWaitingInput, time.Second)
	before := len(e.store.List())

	e.bridge.handlePieqiMessage(e.msg("/approve"), "/approve")
	waitForStatus(t, e.store, e.taskID, model.TaskRunning, time.Second)
	if got := e.fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1", got)
	}
	reply := e.lastReply(t)
	if !strings.Contains(reply, "已批准") || !strings.Contains(reply, shortID(e.taskID)) {
		t.Errorf("reply 缺复述: %q", reply)
	}
	// AC-1.7：命令不建任务。
	if got := len(e.store.List()); got != before {
		t.Errorf("task count %d -> %d, command must not create task", before, got)
	}

	// AC-1.5：过期卡（CurrentDecision 仍指已 settled 的 id）重复批准 → 「已处理」且不二次驱动。
	_, _ = e.store.Update(e.taskID, func(tt *model.Task) bool {
		tt.Status = model.TaskWaitingInput
		tt.CurrentDecision = &model.Decision{ID: "req-1", Kind: model.DecisionKindApproval, Risk: model.RiskL2, Summary: "Write file"}
		return true
	})
	e.bridge.handlePieqiMessage(e.msg("/approve"), "/approve")
	if got := e.fa.approveCount(); got != 1 {
		t.Errorf("settled repeat drove adapter again: %d", got)
	}
	if r := e.lastReply(t); !strings.Contains(r, "已处理") {
		t.Errorf("settled repeat reply = %q, want 已处理", r)
	}

	// AC-1.3：跨会话带号 targeting 拒绝。
	m := e.msg("/approve " + shortID(e.taskID))
	m.ChatID = "oc_other"
	e.bridge.handlePieqiMessage(m, "/approve "+shortID(e.taskID))
	if r := e.lastReply(t); !strings.Contains(r, "找不到") {
		t.Errorf("cross-chat reply = %q, want 找不到", r)
	}
}

// --- AC-1.4：L3 与 choice 文字不可批 ---

func TestBotCommandApproveL3(t *testing.T) {
	e := newCmdApprovalEnv(t)
	e.fa.emitPerm(permReq("req-l3", "Delete repo", "delete", standardOptions()))
	waitForStatus(t, e.store, e.taskID, model.TaskWaitingInput, time.Second)

	e.bridge.handlePieqiMessage(e.msg("/approve"), "/approve")
	if r := e.lastReply(t); !strings.Contains(r, "PWA") || !strings.Contains(r, "L3") {
		t.Errorf("L3 reply = %q, want PWA 引导", r)
	}
	if got := e.fa.approveCount(); got != 0 {
		t.Errorf("L3 approved via text: %d", got)
	}
	tt, _ := e.store.Get(e.taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Errorf("L3 task status changed: %q", tt.Status)
	}

	// choice 类决策同样拒绝。
	_, _ = e.store.Update(e.taskID, func(tt *model.Task) bool {
		tt.CurrentDecision = &model.Decision{ID: "req-c", Kind: model.DecisionKindChoice, Summary: "选哪个"}
		return true
	})
	e.bridge.handlePieqiMessage(e.msg("/approve"), "/approve")
	if r := e.lastReply(t); !strings.Contains(r, "PWA") {
		t.Errorf("choice reply = %q, want PWA 引导", r)
	}
}

// --- AC-1.6：非白名单拒绝 ---

func TestBotCommandAuth(t *testing.T) {
	e := newCmdApprovalEnv(t)
	m := e.msg("/approve")
	m.UserID = "ou_outsider"
	e.bridge.handlePieqiMessage(m, "/approve")
	if r := e.lastReply(t); !strings.Contains(r, "未授权") {
		t.Errorf("outsider reply = %q, want 未授权", r)
	}
	if got := e.fa.approveCount(); got != 0 {
		t.Errorf("outsider approved: %d", got)
	}
}

// --- AC-2.2：/stop 无在途 / /status / /help ---

func TestBotCommandStatusStop(t *testing.T) {
	e := newCmdApprovalEnv(t)
	// 夹具任务初始 running：先落终态，验「无在途」分支。
	_, _ = e.store.Update(e.taskID, func(tt *model.Task) bool { tt.Status = model.TaskCompleted; return true })
	e.bridge.handlePieqiMessage(e.msg("/stop"), "/stop")
	if r := e.lastReply(t); !strings.Contains(r, "没有正在执行") {
		t.Errorf("stop idle reply = %q", r)
	}
	e.bridge.handlePieqiMessage(e.msg("/status"), "/status")
	r := e.lastReply(t)
	if !strings.Contains(r, "小派") || !strings.Contains(r, "dsh") || !strings.Contains(r, "running") {
		t.Errorf("status reply = %q", r)
	}
	e.bridge.handlePieqiMessage(e.msg("/help"), "/help")
	if r := e.lastReply(t); !strings.Contains(r, "/approve") || !strings.Contains(r, "/new") {
		t.Errorf("help reply = %q", r)
	}
}

// --- AC-2.1：/new 关闭 active Topic，下条消息新 Topic ---

func TestBotCommandNewTopic(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	conv := NewConversationService(env.tasks.Backend())
	env.bridge.botFlow.appendTurn = conv.AppendTurn
	env.bridge.botFlow.newTopic = conv.NewTopic
	project := t.TempDir()
	cfg := execConfigFor(project, "ou_user")
	cfg.ConversationEnabled = true // 续接开启，/new 的「新」才有对照
	bot := env.createBot(t, cfg)

	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m1", "第一轮"), "第一轮")
	c1, ok, err := conv.repo.GetConversationByTriple(bot.ID, "oc_p2p", "ou_user")
	if err != nil || !ok {
		t.Fatalf("conversation after msg1: ok=%v err=%v", ok, err)
	}
	topics1, _ := conv.repo.ListTopics(c1.ID)
	if len(topics1) != 1 {
		t.Fatalf("topics after msg1 = %d, want 1", len(topics1))
	}

	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m2", "/new"), "/new")
	if r := env.sender.sent[len(env.sender.sent)-1]; !strings.Contains(r, "新话题") {
		t.Errorf("new reply = %q", r)
	}
	got, _, _ := conv.repo.GetTopic(topics1[0].ID)
	if got.State != model.TopicClosed {
		t.Errorf("old topic state = %q, want closed", got.State)
	}

	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m3", "第二轮"), "第二轮")
	topics2, _ := conv.repo.ListTopics(c1.ID)
	if len(topics2) != 2 {
		t.Fatalf("topics after msg3 = %d, want 2", len(topics2))
	}
	tasks := env.tasks.List()
	last := tasks[len(tasks)-1]
	if last.ClaudeSessionID == tasks[0].ClaudeSessionID {
		t.Errorf("new topic reused old session %q", last.ClaudeSessionID)
	}

	// 续接正例：绑定 sid 后下一条消息复用（证明 /new 的「新」是有对照的）。
	if err := conv.BindSessionByTriple(bot.ID, "oc_p2p", "ou_user", "sess-A"); err != nil {
		t.Fatal(err)
	}
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m4", "第三轮"), "第三轮")
	tasks = env.tasks.List()
	if got := tasks[len(tasks)-1].ClaudeSessionID; got != "sess-A" {
		t.Errorf("resume session = %q, want sess-A", got)
	}
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m5", "/new"), "/new")
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m6", "第四轮"), "第四轮")
	tasks = env.tasks.List()
	if got := tasks[len(tasks)-1].ClaudeSessionID; got == "sess-A" {
		t.Errorf("after /new still resumes sess-A")
	}
}

// --- AC-19.1：/topics（含中文别名「话题」）列出话题、空态明确、不建任务 ---

func TestBotTopics(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	conv := NewConversationService(env.tasks.Backend())
	env.bridge.botFlow.appendTurn = conv.AppendTurn
	env.bridge.botFlow.newTopic = conv.NewTopic
	env.bridge.botFlow.listTopics = conv.ListTopics
	project := t.TempDir()
	cfg := execConfigFor(project, "ou_user")
	cfg.ConversationEnabled = true
	bot := env.createBot(t, cfg)

	// 空态：还没有话题，明确说明，且不建任务。
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "t0", "/topics"), "/topics")
	if r := env.sender.sent[len(env.sender.sent)-1]; !strings.Contains(r, "没有话题") {
		t.Errorf("empty /topics reply = %q", r)
	}
	if got := env.taskCount(t); got != 0 {
		t.Fatalf("empty /topics created tasks: %d", got)
	}

	// 两条消息 + /new → 两个话题（1 closed / 1 active）。
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m1", "第一轮"), "第一轮")
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m2", "/new"), "/new")
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m3", "第二轮"), "第二轮")
	before := env.taskCount(t)
	c1, ok, err := conv.repo.GetConversationByTriple(bot.ID, "oc_p2p", "ou_user")
	if err != nil || !ok {
		t.Fatalf("conversation: ok=%v err=%v", ok, err)
	}
	topics, _ := conv.repo.ListTopics(c1.ID)
	if len(topics) != 2 {
		t.Fatalf("topics = %d, want 2", len(topics))
	}

	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "t1", "/topics"), "/topics")
	r := env.sender.sent[len(env.sender.sent)-1]
	for _, tp := range topics {
		if !strings.Contains(r, shortID(tp.ID)) {
			t.Errorf("/topics reply missing topic %s: %q", shortID(tp.ID), r)
		}
		if !strings.Contains(r, string(tp.State)) {
			t.Errorf("/topics reply missing state %s: %q", tp.State, r)
		}
	}
	if got := env.taskCount(t); got != before {
		t.Errorf("/topics created tasks: %d -> %d", before, got)
	}

	// 中文别名「话题」整条发送等价。
	env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "t2", "话题"), "话题")
	if r2 := env.sender.sent[len(env.sender.sent)-1]; !strings.Contains(r2, "本会话话题") {
		t.Errorf("alias 话题 reply = %q", r2)
	}
	if got := env.taskCount(t); got != before {
		t.Errorf("alias 话题 created tasks: %d -> %d", before, got)
	}
}

// --- AC-3.1 / 5.3：沙箱开关写任务快照 ---

func TestBotFlowSandboxFlag(t *testing.T) {
	for _, on := range []bool{true, false} {
		env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
		cfg := execConfigFor(t.TempDir(), "ou_user")
		cfg.Sandbox = on
		bot := env.createBot(t, cfg)
		env.bridge.handlePieqiMessage(p2pMsg(bot.ID, "ou_user", "m1", "查数据"), "查数据")
		tasks := env.tasks.List()
		if len(tasks) != 1 {
			t.Fatalf("tasks = %d", len(tasks))
		}
		if got := tasks[0].IsSandbox(); got != on {
			t.Errorf("sandbox=%v → IsSandbox=%v", on, got)
		}
	}
}

// --- AC-4.1：三块注入同源 ---

func TestBotPromptBlocks(t *testing.T) {
	bot := model.Bot{Name: "小派", SysPrompt: "只答可溯源数字"}
	ctx := BotSenderContext{Channel: "lark", ChatType: "p2p", SenderID: "ou_user", At: time.Now()}
	blocks := BotPromptBlocks("全局规则", bot, ctx)
	if len(blocks) != 3 {
		t.Fatalf("blocks = %d, want 3", len(blocks))
	}
	if blocks[0].Layer != "L1" || blocks[1].Layer != "L3" || blocks[2].Layer != "CTX" {
		t.Errorf("layer order = %s/%s/%s", blocks[0].Layer, blocks[1].Layer, blocks[2].Layer)
	}
	for _, b := range blocks {
		if b.Chars != len([]rune(b.Text)) {
			t.Errorf("chars mismatch on %s", b.Layer)
		}
	}
	if !strings.Contains(blocks[2].Text, "ou_user") || !strings.Contains(blocks[2].Text, "飞书") {
		t.Errorf("CTX block = %q", blocks[2].Text)
	}
	prompt := AssembleBotPrompt(blocks, "我的自选股有哪些")
	if !strings.HasPrefix(prompt, "--- L1 ") || !strings.Contains(prompt, "--- 用户消息 ---\n我的自选股有哪些") {
		t.Errorf("assembled prompt = %q", prompt)
	}
	// 空提示词给占位块（预览不撒谎）。
	empty := BotPromptBlocks("", model.Bot{Name: "x"}, ctx)
	if !strings.Contains(empty[0].Text, "未配置") || !strings.Contains(empty[1].Text, "未设置") {
		t.Errorf("empty placeholders = %q / %q", empty[0].Text, empty[1].Text)
	}
}

// --- AC-4.2：print 全局 sys_prompt 对 bot 任务去重 ---

func TestPrintSysPromptBotSkip(t *testing.T) {
	tr := &TaskRunner{sysPrompt: "全局规则"}
	if got := tr.printSysPromptArgs(&model.Task{}); len(got) != 2 || got[0] != "--append-system-prompt" {
		t.Errorf("non-bot args = %v", got)
	}
	if got := tr.printSysPromptArgs(&model.Task{OriginBotID: "b1"}); got != nil {
		t.Errorf("bot args = %v, want nil (L1 已在前缀)", got)
	}
	tr2 := &TaskRunner{}
	if got := tr2.printSysPromptArgs(&model.Task{}); got != nil {
		t.Errorf("empty sysPrompt args = %v", got)
	}
}

// --- 39bcf023 smoke 发现：终态推送描述不得泄漏注入前缀 ---

func TestOutcomePushTextNoPrefixLeak(t *testing.T) {
	tk := &model.Task{
		ID: "abc12345", Status: model.TaskCompleted,
		Prompt: "--- L1 全局 · config.yaml ---\n秘密全局规则\n\n--- L3 员工提示词 · 小派 ---\n人设\n\n--- CTX 发送者上下文 · 自动注入 ---\n渠道：飞书\n\n--- 用户消息 ---\n运行 systeminfo 并总结",
		Events: []model.TaskEvent{{Type: model.EventUser, Text: "运行 systeminfo 并总结"}},
	}
	got := OutcomePushText(tk)
	if !strings.Contains(got, "描述：运行 systeminfo 并总结") {
		t.Errorf("描述应为用户原文: %q", got)
	}
	if strings.Contains(got, "L1") || strings.Contains(got, "秘密全局规则") || strings.Contains(got, "CTX") {
		t.Errorf("推送泄漏注入前缀: %q", got)
	}
	// 无事件回落 Prompt，且截断 120 字。
	long := &model.Task{ID: "x", Status: model.TaskFailed, Prompt: strings.Repeat("字", 300)}
	if got := OutcomePushText(long); strings.Contains(got, strings.Repeat("字", 121)) || !strings.Contains(got, "…") {
		t.Errorf("长描述未截断: %d", len([]rune(got)))
	}
}
