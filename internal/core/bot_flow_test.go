package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// --- fixture ---

type botTestEnv struct {
	bridge   *Bridge
	sender   *fakeSender
	tasks    *TaskStore
	tasksDir string
	bots     *BotStore
	started  []*model.Task
}

// newBotTaskStore 建临时任务库并返回其目录（用于「关库重开」验证持久化）。
// 目录落在仓库 build/：沙箱下系统 Temp 常不可写（同 newTestTaskStore）。
func newBotTaskStore(t *testing.T) (*TaskStore, string) {
	t.Helper()
	base := os.Getenv("PIEQI_TEST_TMP")
	if base == "" {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatalf("cwd: %v", err)
		}
		base = filepath.Clean(filepath.Join(wd, "..", "..", "build"))
	}
	dir, err := os.MkdirTemp(base, "pieqi-bot-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return newTestTaskStoreDir(t, dir), dir
}

// newBotTestEnv 组装「Bridge + Pieqi store + bot 入口」的最小链路。
// StartTask 记下任务而不真起 agent —— 本票验的是建任务结果，不是执行。
func newBotTestEnv(t *testing.T, admin AdminBinding) *botTestEnv {
	t.Helper()
	env := &botTestEnv{
		sender: &fakeSender{},
	}
	env.tasks, env.tasksDir = newBotTaskStore(t)
	env.bots, _ = newTestBotStore(t)

	b := NewBridge(zap.NewNop())
	b.RegisterSender("lark", env.sender)
	b.EnablePieqi(env.tasks, nil, NewEventBus())
	b.EnableTunnelOps(&fakeTunnel{}, admin)
	b.EnableBotFlow(BotFlowConfig{
		Bots: env.bots,
		StartTask: func(_ context.Context, task *model.Task) {
			env.started = append(env.started, task)
		},
	})
	env.bridge = b
	return env
}

func (e *botTestEnv) createBot(t *testing.T, cfg model.BotExecConfig) model.Bot {
	t.Helper()
	bot, err := e.bots.Create(model.Bot{Channel: model.ChannelLark, ExecConfig: cfg})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	return bot
}

func (e *botTestEnv) taskCount(t *testing.T) int {
	t.Helper()
	return len(e.tasks.List())
}

func p2pMsg(botID, userID, messageID, content string) model.Message {
	return model.Message{
		Channel:   model.ChannelLark,
		BotID:     botID,
		ChatID:    "oc_p2p",
		UserID:    userID,
		Content:   content,
		ChatType:  "p2p",
		MessageID: messageID,
	}
}

func groupMsg(botID, userID, messageID, content string, mentionBot bool) model.Message {
	msg := p2pMsg(botID, userID, messageID, content)
	msg.ChatID = "oc_group"
	msg.ChatType = "group"
	msg.MentionBot = mentionBot
	return msg
}

// execConfigFor 造一份可用的执行配置（ProjectPath 指向真实目录）。
func execConfigFor(project string, allowed ...string) model.BotExecConfig {
	return model.BotExecConfig{
		Agent:        "claude",
		Model:        "magpie",
		ProjectPath:  project,
		AllowedUsers: allowed,
	}
}

// --- AC-2.1 / AC-4.1 / AC-7.1 ---

func TestBridgeBotCreatesTaskFromExecConfig(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	project := t.TempDir()
	bot := env.createBot(t, execConfigFor(project, "ou_user"))
	abs, _ := filepath.Abs(project)

	msg := p2pMsg(bot.ID, "ou_user", "om_1", "帮我看看本周数据")
	env.bridge.handlePieqiMessage(msg, strings.TrimSpace(msg.Content))

	tasks := env.tasks.List()
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(tasks))
	}
	task := tasks[0]
	if task.ProjectPath != abs {
		t.Errorf("ProjectPath = %q, want %q", task.ProjectPath, abs)
	}
	if task.Agent != bot.ExecConfig.Agent {
		t.Errorf("Agent = %q, want %q", task.Agent, bot.ExecConfig.Agent)
	}
	if task.Model != bot.ExecConfig.Model {
		t.Errorf("Model = %q, want %q", task.Model, bot.ExecConfig.Model)
	}
	// AC-4.1：在项目内执行 = cwd 就是 ProjectPath（不建 worktree）。
	if task.WorktreePath != abs {
		t.Errorf("WorktreePath = %q, want %q (project root)", task.WorktreePath, abs)
	}
	if task.Source != model.SourceIM {
		t.Errorf("Source = %q, want %q", task.Source, model.SourceIM)
	}
	// 39bcf023 AC-4.1：prompt = 三块前缀 + 用户原文（注入与预览同源）。
	if !strings.Contains(task.Prompt, "帮我看看本周数据") {
		t.Errorf("Prompt 缺用户原文: %q", task.Prompt)
	}
	if !strings.HasPrefix(task.Prompt, "--- L1 ") {
		t.Errorf("Prompt 应以 L1 块开头: %q", task.Prompt)
	}
	if len(task.Events) != 1 || task.Events[0].Type != model.EventUser {
		t.Errorf("first event should be the user prompt: %+v", task.Events)
	}
	if len(env.started) != 1 || env.started[0].ID != task.ID {
		t.Errorf("task should be started exactly once: %+v", env.started)
	}
	if len(env.sender.sent) != 1 || !strings.Contains(env.sender.sent[0], "已受理") {
		t.Errorf("accepted receipt missing: %v", env.sender.sent)
	}
}

// AC-7.1：经飞书创建的任务带来源机器人 id，并随任务持久化。
func TestTaskOriginBotIDFromChannel(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	project := t.TempDir()
	env.createBot(t, execConfigFor(project, "ou_user")) // 首台自动 admin
	botB, err := env.bots.Create(model.Bot{
		ID:         "bot-b",
		Channel:    model.ChannelLark,
		ExecConfig: execConfigFor(project, "ou_user"),
	})
	if err != nil {
		t.Fatalf("Create bot-b: %v", err)
	}

	msg := p2pMsg(botB.ID, "ou_user", "om_b", "看下")
	env.bridge.handlePieqiMessage(msg, msg.Content)

	tasks := env.tasks.List()
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(tasks))
	}
	if tasks[0].OriginBotID != botB.ID {
		t.Fatalf("OriginBotID = %q, want %q", tasks[0].OriginBotID, botB.ID)
	}
	if tasks[0].OriginChannel != "lark" || tasks[0].OriginChatID != "oc_p2p" ||
		tasks[0].OriginIdentity != "ou_user" {
		t.Errorf("origin routing fields = (%q, %q, %q)", tasks[0].OriginChannel,
			tasks[0].OriginChatID, tasks[0].OriginIdentity)
	}

	// 持久化：关库重开仍能读回（SQLite payload，不是内存态）。
	_ = env.tasks.Close()
	reopened, err := NewTaskStore(env.tasksDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	persisted, ok := reopened.Get(tasks[0].ID)
	if !ok {
		t.Fatal("task not found after reopen")
	}
	if persisted.OriginBotID != botB.ID {
		t.Errorf("persisted OriginBotID = %q, want %q", persisted.OriginBotID, botB.ID)
	}
}

// --- AC-2.2 ---

func TestBridgeBotRejectsMissingExecConfig(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	project := t.TempDir()

	cases := []struct {
		name string
		cfg  model.BotExecConfig
	}{
		{"missing project path", model.BotExecConfig{Agent: "claude", AllowedUsers: []string{"ou_user"}}},
		{"missing agent", model.BotExecConfig{ProjectPath: project, AllowedUsers: []string{"ou_user"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bot := env.createBot(t, c.cfg)
			before := env.taskCount(t)
			msg := p2pMsg(bot.ID, "ou_user", "om_cfg_"+c.name, "看下数据")
			env.bridge.handlePieqiMessage(msg, msg.Content)

			if got := env.taskCount(t) - before; got != 0 {
				t.Fatalf("tasks created = %d, want 0", got)
			}
			if len(env.sender.sent) == 0 || !strings.Contains(env.sender.sent[len(env.sender.sent)-1], "未配置") {
				t.Fatalf("reply should say 未配置: %v", env.sender.sent)
			}
			cwd, _ := os.Getwd()
			for _, task := range env.tasks.List() {
				if task.ProjectPath == cwd {
					t.Errorf("must not fall back to process cwd: %+v", task)
				}
			}
		})
	}
}

// 配置了路径但目录不可用：拒绝且提示指向「路径」，不是「未配置」。
func TestBridgeBotRejectsInvalidProjectPath(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	missing := filepath.Join(t.TempDir(), "not-there")
	bot := env.createBot(t, execConfigFor(missing, "ou_user"))

	msg := p2pMsg(bot.ID, "ou_user", "om_missing", "看下数据")
	env.bridge.handlePieqiMessage(msg, msg.Content)

	if got := env.taskCount(t); got != 0 {
		t.Fatalf("tasks = %d, want 0", got)
	}
	reply := env.sender.sent[len(env.sender.sent)-1]
	if !strings.Contains(reply, "项目路径") {
		t.Fatalf("reply should point at the project path: %q", reply)
	}
}

// --- AC-2.3 ---

func TestBridgeBotMessageIDIdempotent(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	project := t.TempDir()
	bot := env.createBot(t, execConfigFor(project, "ou_user"))

	msg := p2pMsg(bot.ID, "ou_user", "om_same", "看下数据")
	env.bridge.handlePieqiMessage(msg, msg.Content)
	env.bridge.handlePieqiMessage(msg, msg.Content) // 飞书重推

	if got := env.taskCount(t); got != 1 {
		t.Fatalf("tasks = %d, want 1 (idempotent by message_id)", got)
	}

	// 不同 message_id 仍是两条（去重只按 id，不是按内容）。
	next := p2pMsg(bot.ID, "ou_user", "om_other", "看下数据")
	env.bridge.handlePieqiMessage(next, next.Content)
	if got := env.taskCount(t); got != 2 {
		t.Fatalf("tasks = %d, want 2 after a new message_id", got)
	}
}

// --- AC-3.1 ---

func TestBridgeRejectsNonAllowedUser(t *testing.T) {
	t.Run("not in allowed_users", func(t *testing.T) {
		env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
		project := t.TempDir()
		bot := env.createBot(t, execConfigFor(project, "ou_ok"))

		msg := p2pMsg(bot.ID, "ou_bad", "om_bad", "看下数据")
		env.bridge.handlePieqiMessage(msg, msg.Content)

		if got := env.taskCount(t); got != 0 {
			t.Fatalf("tasks = %d, want 0", got)
		}
		if len(env.sender.sent) != 1 || !strings.Contains(env.sender.sent[0], "未授权") {
			t.Fatalf("reply should say 未授权: %v", env.sender.sent)
		}
	})

	t.Run("empty allowlist denies non-admin", func(t *testing.T) {
		env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
		project := t.TempDir()
		bot := env.createBot(t, execConfigFor(project)) // 空名单 = 无人可用

		msg := p2pMsg(bot.ID, "ou_anyone", "om_none", "看下数据")
		env.bridge.handlePieqiMessage(msg, msg.Content)
		if got := env.taskCount(t); got != 0 {
			t.Fatalf("tasks = %d, want 0", got)
		}
	})

	t.Run("bound admin is exempt from allowlist", func(t *testing.T) {
		env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
		project := t.TempDir()
		bot := env.createBot(t, execConfigFor(project)) // 空名单 + 管理员绑定 → 放行

		msg := p2pMsg(bot.ID, "ou_admin", "om_admin", "看下数据")
		env.bridge.handlePieqiMessage(msg, msg.Content)
		if got := env.taskCount(t); got != 1 {
			t.Fatalf("tasks = %d, want 1 (admin exemption)", got)
		}
	})
}

// --- AC-3.3 / AC-3.4 ---

func TestBridgeGroupRequiresMention(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	project := t.TempDir()
	bot := env.createBot(t, execConfigFor(project, "ou_user"))

	// 未 @：不响应（无任务、无回复）。
	plain := groupMsg(bot.ID, "ou_user", "om_plain", "大家看下这个", false)
	env.bridge.handlePieqiMessage(plain, plain.Content)
	if got := env.taskCount(t); got != 0 {
		t.Fatalf("tasks after plain = %d, want 0", got)
	}
	if len(env.sender.sent) != 0 {
		t.Fatalf("plain group message must stay silent: %v", env.sender.sent)
	}

	// @ 了机器人：1 条任务，回执 @ 提问者。
	mention := groupMsg(bot.ID, "ou_user", "om_mention", "帮我看下", true)
	env.bridge.handlePieqiMessage(mention, mention.Content)
	if got := env.taskCount(t); got != 1 {
		t.Fatalf("tasks after mention = %d, want 1", got)
	}
	if len(env.sender.targets) != 1 {
		t.Fatalf("replies = %d, want 1", len(env.sender.targets))
	}
	if env.sender.targets[0].MentionUserID != "ou_user" {
		t.Errorf("group reply should mention the asker, got %q", env.sender.targets[0].MentionUserID)
	}

	// 纯 @（清洗后正文为空）：忽略。
	pure := groupMsg(bot.ID, "ou_user", "om_pure", "", true)
	env.bridge.handlePieqiMessage(pure, pure.Content)
	if got := env.taskCount(t); got != 1 {
		t.Fatalf("pure mention should not create a task, got %d", got)
	}
}

// AC-3.4 在渠道层的落点是 Send 拼 <at>；这里只保证入口把目标交给 sender。

// --- 隧道优先级 ---

func TestBridgeBotDoesNotStealTunnelCommand(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	project := t.TempDir()
	env.createBot(t, execConfigFor(project, "ou_admin"))

	msg := p2pMsg("", "ou_admin", "om_tunnel", "")
	env.bridge.handlePieqiMessage(msg, "隧道")

	tun := env.bridge.tunnel.(*fakeTunnel)
	if !tun.startCalled {
		t.Fatal("tunnel command must keep priority over the bot entry")
	}
	if got := env.taskCount(t); got != 0 {
		t.Fatalf("tunnel command must not create a task, got %d", got)
	}
}

// 老路径 / 绑定失效：不收紧，仍回 PWA 引导、不建任务。
func TestBridgeBotUnknownBotFallsBackToGuide(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	msg := p2pMsg("", "ou_user", "om_legacy", "看下数据") // BotID 空 = 渠道级/老路径
	env.bridge.handlePieqiMessage(msg, msg.Content)
	if got := env.taskCount(t); got != 0 {
		t.Fatalf("legacy path must not create a task, got %d", got)
	}
	if len(env.sender.sent) != 1 || !strings.Contains(env.sender.sent[0], "PWA") {
		t.Fatalf("legacy path should keep the PWA guide: %v", env.sender.sent)
	}
}

// --- P1-D / TK-13（AC-22.2 / AC-22.5 / AC-22.6）---

// TestBotWebChat：Web 对话入口复用 bot_flow —— OriginChannel=web、身份=管理员、
// 与飞书同规则、按 Conversation/Topic/Turn 续接、无 debug 标记与统计隔离、
// 错误卡带原因与修复入口；旧调试入口不再是正式入口。
func TestBotWebChat(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	conv := NewConversationService(env.tasks.Backend())
	env.bridge.botFlow.appendTurn = conv.AppendTurn
	env.bridge.botFlow.bindTurnTask = conv.BindTurnTask

	project := t.TempDir()
	cfg := execConfigFor(project, "ou_other") // 管理员对白名单豁免（Web 身份=管理员）
	cfg.ConversationEnabled = true
	bot := env.createBot(t, cfg)
	abs, _ := filepath.Abs(project)

	res1 := env.bridge.BotChat(BotChatInput{
		BotID: bot.ID, ChatID: "conv-web-1", Content: "第一问", MessageID: "wm1",
	})
	if res1.Status != "accepted" || res1.Task == nil {
		t.Fatalf("first web chat = %+v", res1)
	}
	t1 := res1.Task
	if t1.OriginChannel != "web" || t1.OriginIdentity != "admin" || t1.OriginBotID != bot.ID {
		t.Fatalf("origin = (%q,%q,%q), want web/admin/%s", t1.OriginChannel, t1.OriginIdentity, t1.OriginBotID, bot.ID)
	}
	if t1.OriginChatID != "conv-web-1" {
		t.Errorf("OriginChatID = %q, want conv-web-1", t1.OriginChatID)
	}
	if t1.Source != model.SourceIM {
		t.Errorf("Source = %q, want %q (复用 bot_flow)", t1.Source, model.SourceIM)
	}
	if t1.ProjectPath != abs || t1.WorktreePath != abs {
		t.Errorf("project path = (%q,%q), want %q", t1.ProjectPath, t1.WorktreePath, abs)
	}
	if !strings.Contains(t1.Prompt, "Web 对话") || !strings.Contains(t1.Prompt, "admin") ||
		!strings.Contains(t1.Prompt, "web:admin") {
		t.Errorf("prompt missing web admin scope: %q", t1.Prompt)
	}
	if strings.Contains(strings.ToLower(t1.Prompt), "debug") || strings.Contains(t1.OriginChannel, "debug") {
		t.Errorf("web chat must not carry debug marker: %q / %q", t1.OriginChannel, t1.Prompt)
	}
	if res1.ConversationID == "" || res1.TopicID == "" || res1.TurnID == "" {
		t.Fatalf("missing conversation/topic/turn: %+v", res1)
	}
	// Conversation/Topic/Turn 落库，且 Turn 关联到本轮 Task。
	c, ok, err := conv.repo.GetConversationByTriple(bot.ID, "conv-web-1", "admin")
	if err != nil || !ok || c.ID != res1.ConversationID {
		t.Fatalf("conversation not persisted: ok=%v err=%v c=%+v", ok, err, c)
	}
	turns1, _ := conv.repo.ListTurns(res1.TopicID)
	if len(turns1) != 1 || turns1[0].ID != res1.TurnID || turns1[0].TaskID != t1.ID {
		t.Fatalf("turn not bound to task: %+v", turns1)
	}

	// 续接：绑定 session 后同一 Conversation 第二条复用同一 Topic/session。
	if err := conv.BindSessionByTriple(bot.ID, "conv-web-1", "admin", "sess-web-1"); err != nil {
		t.Fatal(err)
	}
	res2 := env.bridge.BotChat(BotChatInput{
		BotID: bot.ID, ChatID: "conv-web-1", Content: "第二问", MessageID: "wm2",
	})
	if res2.Status != "accepted" || res2.Task == nil {
		t.Fatalf("second web chat = %+v", res2)
	}
	if res2.ConversationID != res1.ConversationID || res2.TopicID != res1.TopicID {
		t.Errorf("second message did not continue conversation/topic: %+v vs %+v", res2, res1)
	}
	if res2.Task.ClaudeSessionID != "sess-web-1" {
		t.Errorf("resume session = %q, want sess-web-1", res2.Task.ClaudeSessionID)
	}
	turns2, _ := conv.repo.ListTurns(res1.TopicID)
	if len(turns2) != 2 || turns2[1].Seq != 2 || turns2[1].TaskID != res2.Task.ID {
		t.Errorf("second turn = %+v", turns2)
	}

	// 另一个 Conversation 不串台。
	res3 := env.bridge.BotChat(BotChatInput{
		BotID: bot.ID, ChatID: "conv-web-2", Content: "另一个会话", MessageID: "wm3",
	})
	if res3.Status != "accepted" || res3.Task == nil {
		t.Fatalf("third web chat = %+v", res3)
	}
	if res3.ConversationID == res1.ConversationID {
		t.Errorf("different chat id reused conversation %q", res3.ConversationID)
	}

	// 统计隔离：无 debug 来源；全部是 web 任务（同口径计入统计）。
	tasks := env.tasks.List()
	if len(tasks) != 3 {
		t.Fatalf("tasks=%d, want 3", len(tasks))
	}
	for _, tk := range tasks {
		if tk.OriginChannel != "web" {
			t.Errorf("task %s OriginChannel=%q, want web (no debug)", tk.ID, tk.OriginChannel)
		}
	}

	// 同规则：沙箱开关跟随员工配置。
	cfgSandbox := execConfigFor(t.TempDir(), "ou_x")
	cfgSandbox.ConversationEnabled = true
	cfgSandbox.Sandbox = true
	botSB := env.createBot(t, cfgSandbox)
	resSB := env.bridge.BotChat(BotChatInput{BotID: botSB.ID, ChatID: "conv-sb", Content: "沙箱里跑"})
	if resSB.Task == nil || !resSB.Task.IsSandbox() {
		t.Errorf("sandbox flag not carried to web task: %+v", resSB.Task)
	}

	// 可操作错误卡：原因 + 修复入口（不建任务）。
	before := env.taskCount(t)
	resMissing := env.bridge.BotChat(BotChatInput{BotID: "missing-bot", Content: "hi"})
	if resMissing.Code != "bot_not_found" || resMissing.Action == nil || resMissing.Error == "" {
		t.Errorf("missing bot error card = %+v", resMissing)
	}

	emptyBot := env.createBot(t, model.BotExecConfig{ConversationEnabled: true})
	resNotCfg := env.bridge.BotChat(BotChatInput{BotID: emptyBot.ID, Content: "hi"})
	if resNotCfg.Code != "not_configured" || resNotCfg.Action == nil ||
		!strings.Contains(resNotCfg.Action.Route, emptyBot.ID) {
		t.Errorf("not configured error card = %+v", resNotCfg)
	}

	badPathBot := env.createBot(t, execConfigFor(filepath.Join(t.TempDir(), "missing-dir"), "x"))
	resBadPath := env.bridge.BotChat(BotChatInput{BotID: badPathBot.ID, Content: "hi"})
	if resBadPath.Code != "project_path_invalid" || resBadPath.Action == nil {
		t.Errorf("bad path error card = %+v", resBadPath)
	}

	disabled := true
	disabledBot := env.createBot(t, execConfigFor(t.TempDir(), "x"))
	if _, err := env.bots.Update(disabledBot.ID, BotPatch{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	resDisabled := env.bridge.BotChat(BotChatInput{BotID: disabledBot.ID, Content: "hi"})
	if resDisabled.Code != "bot_disabled" || resDisabled.Action == nil {
		t.Errorf("disabled error card = %+v", resDisabled)
	}

	// 重复 message_id 不重复建任务。
	resDup := env.bridge.BotChat(BotChatInput{
		BotID: bot.ID, ChatID: "conv-web-1", Content: "第一问", MessageID: "wm1",
	})
	if resDup.Status != "ignored" || resDup.Code != "duplicate_message" {
		t.Errorf("duplicate = %+v", resDup)
	}
	if got := env.taskCount(t); got != before {
		t.Errorf("tasks after errors/duplicate = %d, want %d", got, before)
	}
}

// TestBotFlowApproval：Web 内嵌审批与 IM 同口径 —— L2 允许/拒绝、重复 approve 幂等
// （拒绝后重复 approve 仍幂等成功、不报 no pending）、L3 硬边界引导 PWA（不可豁免）。
func TestBotFlowApproval(t *testing.T) {
	e := newCmdApprovalEnv(t)
	decide := func(decisionID, choice string) BotDecisionResult {
		return e.bridge.BotDecision(BotDecisionInput{
			BotID: e.bot.ID, ChatID: "c1", TaskID: e.taskID,
			DecisionID: decisionID, Choice: choice, Source: model.SourceHTTP,
		})
	}

	// L2 允许一次。
	e.fa.emitPerm(permReq("req-web-allow", "Edit file", "edit", standardOptions()))
	waitForStatus(t, e.store, e.taskID, model.TaskWaitingInput, time.Second)
	res := decide("req-web-allow", "approve")
	if !res.OK || res.Code != "approved" {
		t.Fatalf("approve result = %+v", res)
	}
	waitForStatus(t, e.store, e.taskID, model.TaskRunning, time.Second)
	if got := e.fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1", got)
	}
	// 重复 approve：幂等成功（不报 no pending、不二次驱动 adapter）。
	dup := decide("req-web-allow", "approve")
	if !dup.OK || !dup.AlreadySettled || dup.Code != "settled" || !strings.Contains(dup.Reply, "已处理") {
		t.Fatalf("repeat approve = %+v", dup)
	}
	if got := e.fa.approveCount(); got != 1 {
		t.Errorf("repeat approve drove adapter again: %d", got)
	}

	// L2 拒绝 → 重复 approve 幂等成功（拒绝后不报 no pending）。
	beforeDeny := e.fa.approveCount()
	e.fa.emitPerm(permReq("req-web-deny", "Run command", "execute", standardOptions()))
	waitForStatus(t, e.store, e.taskID, model.TaskWaitingInput, time.Second)
	dres := decide("req-web-deny", "deny")
	if !dres.OK || dres.Code != "denied" || !strings.Contains(dres.Reply, "已拒绝") {
		t.Fatalf("deny result = %+v", dres)
	}
	// 有 reject 选项时 PermissionWire 走 Select+reject option（o3），只驱动一次 adapter。
	if got := e.fa.approveCount(); got != beforeDeny+1 {
		t.Fatalf("adapter calls after deny=%d, want %d", got, beforeDeny+1)
	}
	if reqID, opt, ok := e.fa.lastApprove(); !ok || reqID != "req-web-deny" || opt != "o3" {
		t.Fatalf("deny did not select reject option: req=%q opt=%q ok=%v", reqID, opt, ok)
	}
	denyAgain := decide("req-web-deny", "approve")
	if !denyAgain.OK || !denyAgain.AlreadySettled || denyAgain.Code != "settled" {
		t.Fatalf("approve after deny should be idempotent settled: %+v", denyAgain)
	}
	if strings.Contains(strings.ToLower(denyAgain.Reply+denyAgain.Error), "no pending") {
		t.Errorf("repeat approve reported no pending: %+v", denyAgain)
	}
	if got := e.fa.approveCount(); got != beforeDeny+1 {
		t.Errorf("approve after deny drove adapter: %d", got)
	}

	// L3 硬边界：必须 PWA 人工，Web 不可豁免；返回可操作错误卡。
	beforeApprove := e.fa.approveCount()
	e.fa.emitPerm(permReq("req-web-l3", "Delete repository", "delete", standardOptions()))
	waitForStatus(t, e.store, e.taskID, model.TaskWaitingInput, time.Second)
	l3 := decide("req-web-l3", "approve")
	if l3.OK || l3.Code != "pwa_required" {
		t.Fatalf("L3 result = %+v, want pwa_required", l3)
	}
	if !strings.Contains(l3.Reply, "PWA") || !strings.Contains(l3.Reply, "L3") {
		t.Errorf("L3 reply = %q, want PWA + L3 guidance", l3.Reply)
	}
	if l3.Action == nil || !strings.Contains(l3.Action.Route, e.taskID) {
		t.Errorf("L3 error card action = %+v", l3.Action)
	}
	if got := e.fa.approveCount(); got != beforeApprove {
		t.Errorf("L3 approved via web/decision: %d", got)
	}
	tt, _ := e.store.Get(e.taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Errorf("L3 task status changed: %q", tt.Status)
	}

	// 选项类决策同样不可文字批（引导 PWA）。
	_, _ = e.store.Update(e.taskID, func(x *model.Task) bool {
		x.Status = model.TaskWaitingInput
		x.CurrentDecision = &model.Decision{ID: "req-web-choice", Kind: model.DecisionKindChoice, Summary: "选哪个"}
		return true
	})
	ch := decide("req-web-choice", "approve")
	if ch.OK || ch.Code != "pwa_required" || !strings.Contains(ch.Reply, "PWA") {
		t.Errorf("choice result = %+v", ch)
	}

	// 无效动作与找不到任务的错误卡。
	bad := decide("", "maybe")
	if bad.OK || bad.Code != "invalid_choice" {
		t.Errorf("invalid choice = %+v", bad)
	}
	notFound := e.bridge.BotDecision(BotDecisionInput{
		BotID: e.bot.ID, ChatID: "c1", TaskID: "no-such-task", Choice: "approve", Source: model.SourceHTTP,
	})
	if notFound.OK || notFound.Code != "not_found" || notFound.Action == nil {
		t.Errorf("not found = %+v", notFound)
	}
}

// --- AC-19.2：项目锁等待「排队中」回执一次（含前序任务号），开始执行不重复刷屏 ---

type notifyRecorder struct {
	mu   sync.Mutex
	sent []string
}

func (r *notifyRecorder) Send(_ context.Context, _ model.ReplyTarget, text string) error {
	r.mu.Lock()
	r.sent = append(r.sent, text)
	r.mu.Unlock()
	return nil
}

func (r *notifyRecorder) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.sent))
	copy(out, r.sent)
	return out
}

func TestBotFlowQueue(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	rec := &notifyRecorder{}
	env.bridge.RegisterSender("lark", rec)

	root := projectLockTestDir(t)
	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	bus := NewEventBus()
	runner := NewTaskRunner(zap.NewNop(), env.tasks, nil, bus, nil, "", "bypassPermissions", false, "", 0, nil, 0, 4)
	runner.SetProjectLock(NewProjectLock(root, zap.NewNop()), 5*time.Second)
	runner.SetNotifier(env.bridge.NotifyOrigin)
	env.bridge.EnablePieqi(env.tasks, runner, bus)

	bot := env.createBot(t, execConfigFor(project, "ou_user"))

	// 任务 A 先占住项目锁（模拟前序任务正在执行）。
	msgA := p2pMsg(bot.ID, "ou_user", "qa", "任务A")
	env.bridge.handlePieqiMessage(msgA, msgA.Content)
	tasks := env.tasks.List()
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(tasks))
	}
	taskA := tasks[0]
	if !runner.acquireTurnLock(taskA) {
		t.Fatal("task A acquireTurnLock = false")
	}
	defer runner.releaseTurnLock(taskA.ID)

	// 任务 B 同项目 → 等待锁期间回一次「排队中」，含 A 的任务号。
	msgB := p2pMsg(bot.ID, "ou_user", "qb", "任务B")
	env.bridge.handlePieqiMessage(msgB, msgB.Content)
	tasks = env.tasks.List()
	var taskB *model.Task
	for i := range tasks {
		if tasks[i].ID != taskA.ID {
			taskB = tasks[i]
		}
	}
	if taskB == nil {
		t.Fatal("task B not created")
	}

	acquired := make(chan bool, 1)
	go func() { acquired <- runner.acquireTurnLock(taskB) }()

	// 等「排队中」回执出现（回调在等锁首次 busy 时同步发出）。
	deadline := time.Now().Add(2 * time.Second)
	var queued []string
	for time.Now().Before(deadline) {
		queued = nil
		for _, m := range rec.messages() {
			if strings.Contains(m, "排队中") {
				queued = append(queued, m)
			}
		}
		if len(queued) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(queued) != 1 {
		t.Fatalf("queued receipts = %d, want 1 (messages=%v)", len(queued), rec.messages())
	}
	if !strings.Contains(queued[0], shortID(taskA.ID)) {
		t.Errorf("queued receipt missing blocker id %s: %q", shortID(taskA.ID), queued[0])
	}

	// 释放 A → B 开始执行；整个过程不重复刷「排队中」。
	runner.releaseTurnLock(taskA.ID)
	select {
	case ok := <-acquired:
		if !ok {
			t.Fatal("task B acquireTurnLock = false after release")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("task B did not acquire lock after A released")
	}
	runner.releaseTurnLock(taskB.ID)

	time.Sleep(30 * time.Millisecond)
	queued = nil
	for _, m := range rec.messages() {
		if strings.Contains(m, "排队中") {
			queued = append(queued, m)
		}
	}
	if len(queued) != 1 {
		t.Errorf("queued receipts after acquire = %d, want 1 (messages=%v)", len(queued), rec.messages())
	}
}

// --- AC-19.2：完成回执后给入站消息贴 ✅ 反应；失败不影响回执与任务状态 ---

type reactionRecorder struct {
	mu       sync.Mutex
	sent     []string
	reacted  []string
	reactErr error
}

func (r *reactionRecorder) Send(_ context.Context, _ model.ReplyTarget, text string) error {
	r.mu.Lock()
	r.sent = append(r.sent, text)
	r.mu.Unlock()
	return nil
}

func (r *reactionRecorder) React(_ context.Context, messageID, emojiType string) error {
	r.mu.Lock()
	r.reacted = append(r.reacted, messageID+"|"+emojiType)
	r.mu.Unlock()
	return r.reactErr
}

func (r *reactionRecorder) snapshot() (sent, reacted []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sent...), append([]string(nil), r.reacted...)
}

func TestBotFlowReaction(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	rec := &reactionRecorder{}
	env.bridge.RegisterSender("lark", rec)
	project := t.TempDir()
	bot := env.createBot(t, execConfigFor(project, "ou_user"))

	// 入口记录入站消息 id（反应目标）。
	msg := p2pMsg(bot.ID, "ou_user", "om_react", "查一下")
	env.bridge.handlePieqiMessage(msg, msg.Content)
	tasks := env.tasks.List()
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(tasks))
	}
	if tasks[0].OriginMessageID != "om_react" {
		t.Fatalf("OriginMessageID = %q, want om_react", tasks[0].OriginMessageID)
	}

	done := &model.Task{
		ID: "task-done", Status: model.TaskCompleted, Output: "ok",
		OriginChannel: "lark", OriginChatID: "oc_p2p", OriginBotID: bot.ID,
		OriginMessageID: "om_react",
	}
	rec.sent, rec.reacted = nil, nil
	env.bridge.NotifyOrigin(done, "✅ 任务完成 #task-done")
	sent, reacted := rec.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0], "任务完成") {
		t.Fatalf("completion receipt missing: %v", sent)
	}
	if len(reacted) != 1 || reacted[0] != "om_react|DONE" {
		t.Fatalf("reaction = %v, want [om_react|DONE]", reacted)
	}

	// 反应失败容错：回执照常发出，任务状态不变。
	rec.reactErr = errors.New("reaction api down")
	rec.sent, rec.reacted = nil, nil
	env.bridge.NotifyOrigin(done, "✅ 任务完成 #task-done")
	sent, reacted = rec.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0], "任务完成") {
		t.Fatalf("receipt missing on reaction failure: %v", sent)
	}
	if len(reacted) != 1 {
		t.Fatalf("react should still be attempted once: %v", reacted)
	}
	if done.Status != model.TaskCompleted {
		t.Errorf("task status changed on reaction failure: %q", done.Status)
	}

	// 非完成态不贴反应。
	rec.reactErr = nil
	rec.sent, rec.reacted = nil, nil
	failed := *done
	failed.Status = model.TaskFailed
	env.bridge.NotifyOrigin(&failed, "❌ 任务失败 #task-done")
	_, reacted = rec.snapshot()
	if len(reacted) != 0 {
		t.Errorf("failed task should not get reaction: %v", reacted)
	}
}
