package core

import (
	"errors"
	"fmt"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/store/sqlite"
)

func newConversationFixture(t *testing.T) (*ConversationService, *sqlite.DB) {
	t.Helper()
	db, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewConversationService(db), db
}

func conversationInput(enabled bool) AppendTurnInput {
	return AppendTurnInput{
		BotID:               "bot-1",
		ChatID:              "chat-1",
		UserID:              "user-1",
		ConversationEnabled: enabled,
	}
}

func mustAppend(t *testing.T, svc *ConversationService, in AppendTurnInput) AppendTurnResult {
	t.Helper()
	res, err := svc.AppendTurn(in)
	if err != nil {
		t.Fatalf("append turn: %v", err)
	}
	return res
}

// AC-5.1：同一 (bot, chat, user) 两条消息 → 1 Conversation / 1 Topic / 2 turns，
// 第二条复用第一条的 session_id。
func TestConversationAppendTurnSameTopic(t *testing.T) {
	svc, db := newConversationFixture(t)

	in := conversationInput(true)
	in.MessageID = "m-1"
	in.Text = "first"
	first := mustAppend(t, svc, in)
	if first.ResumeSessionID != "" {
		t.Fatalf("first turn should start new session, got %q", first.ResumeSessionID)
	}
	if first.Turn.Seq != 1 {
		t.Fatalf("first seq=%d want 1", first.Turn.Seq)
	}
	if err := svc.BindSession(first.Topic.ID, "sess-1"); err != nil {
		t.Fatalf("bind session: %v", err)
	}

	in.MessageID = "m-2"
	in.Text = "second"
	second := mustAppend(t, svc, in)

	if second.Topic.ID != first.Topic.ID {
		t.Fatalf("second topic=%s want same as %s", second.Topic.ID, first.Topic.ID)
	}
	if second.ResumeSessionID != "sess-1" {
		t.Fatalf("second resume=%q want sess-1", second.ResumeSessionID)
	}
	if second.Turn.Seq != 2 {
		t.Fatalf("second seq=%d want 2", second.Turn.Seq)
	}

	convs, err := db.ListConversations()
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 {
		t.Fatalf("conversations=%d want 1", len(convs))
	}
	topics, err := db.ListTopics(first.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 {
		t.Fatalf("topics=%d want 1", len(topics))
	}
	turns, err := db.ListTurns(first.Topic.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns=%d want 2", len(turns))
	}
}

// AC-5.2：一次 Task 失败后 Topic 仍 active，下一条消息继续追加到同一 Topic。
func TestTopicSurvivesFailedAttempt(t *testing.T) {
	svc, db := newConversationFixture(t)

	in := conversationInput(true)
	in.MessageID = "m-1"
	in.Text = "will fail"
	first := mustAppend(t, svc, in)
	if err := svc.BindSession(first.Topic.ID, "sess-1"); err != nil {
		t.Fatalf("bind session: %v", err)
	}

	if err := svc.FailTurn(first.Turn.ID, errors.New("agent exited 1")); err != nil {
		t.Fatalf("fail turn: %v", err)
	}
	topic, ok, err := db.GetTopic(first.Topic.ID)
	if err != nil || !ok {
		t.Fatalf("get topic: ok=%v err=%v", ok, err)
	}
	if topic.State != model.TopicActive {
		t.Fatalf("topic state=%q want active", topic.State)
	}

	in.MessageID = "m-2"
	in.Text = "after failure"
	second := mustAppend(t, svc, in)
	if second.Topic.ID != first.Topic.ID {
		t.Fatalf("second topic=%s want same as %s", second.Topic.ID, first.Topic.ID)
	}
	topics, err := db.ListTopics(first.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 {
		t.Fatalf("topics=%d want 1 (failure must not fork topic)", len(topics))
	}
}

// AC-5.3：正常追加不触发 Resume；仅 session 丢失时恢复一次。
func TestResumeOnlyOnSessionLost(t *testing.T) {
	svc, db := newConversationFixture(t)

	in := conversationInput(true)
	in.MessageID = "m-1"
	in.Text = "first"
	first := mustAppend(t, svc, in)
	if err := svc.BindSession(first.Topic.ID, "sess-1"); err != nil {
		t.Fatalf("bind session: %v", err)
	}

	// 正常追加（带普通执行错误）不恢复。
	normalResumeCalls := 0
	if resumed, err := svc.ResumeAfterSessionLost(first.Topic.ID, errors.New("command failed: exit 1")); err != nil {
		t.Fatalf("normal resume: %v", err)
	} else if resumed {
		normalResumeCalls++
	}

	// agent 报会话不存在 → 恢复一次。
	recoveryResumeCalls := 0
	lost := fmt.Errorf("load session: %w", agent.ErrSessionNotFound)
	if resumed, err := svc.ResumeAfterSessionLost(first.Topic.ID, lost); err != nil {
		t.Fatalf("recovery resume: %v", err)
	} else if resumed {
		recoveryResumeCalls++
	}
	// 同一段会话只恢复一次。
	if resumed, err := svc.ResumeAfterSessionLost(first.Topic.ID, lost); err != nil {
		t.Fatalf("second recovery resume: %v", err)
	} else if resumed {
		t.Fatal("resume must happen at most once per lost session")
	}

	if normalResumeCalls != 0 || recoveryResumeCalls != 1 {
		t.Fatalf("normalResumeCalls=%d recoveryResumeCalls=%d want 0/1", normalResumeCalls, recoveryResumeCalls)
	}

	topic, ok, err := db.GetTopic(first.Topic.ID)
	if err != nil || !ok {
		t.Fatalf("get topic: ok=%v err=%v", ok, err)
	}
	if topic.SessionID != "" {
		t.Fatalf("lost session should be cleared, got %q", topic.SessionID)
	}

	// 续接成功：新会话建立后，后续轮次复用新 id。
	in.MessageID = "m-2"
	in.Text = "recovered"
	second := mustAppend(t, svc, in)
	if second.ResumeSessionID != "" {
		t.Fatalf("turn after recovery should start new session, got %q", second.ResumeSessionID)
	}
	if err := svc.BindSession(second.Topic.ID, "sess-2"); err != nil {
		t.Fatalf("bind new session: %v", err)
	}
	in.MessageID = "m-3"
	in.Text = "continue"
	third := mustAppend(t, svc, in)
	if third.ResumeSessionID != "sess-2" {
		t.Fatalf("third resume=%q want sess-2", third.ResumeSessionID)
	}
}

// AC-5.4：ConversationEnabled=false 时每条消息新建 Topic，第二条 session 不同。
func TestConversationDisabledNewTopicPerMessage(t *testing.T) {
	svc, db := newConversationFixture(t)

	in := conversationInput(false)
	in.MessageID = "m-1"
	in.Text = "first"
	first := mustAppend(t, svc, in)
	if err := svc.BindSession(first.Topic.ID, "sess-1"); err != nil {
		t.Fatalf("bind session: %v", err)
	}

	in.MessageID = "m-2"
	in.Text = "second"
	second := mustAppend(t, svc, in)

	if second.Topic.ID == first.Topic.ID {
		t.Fatal("disabled conversation must create a new topic per message")
	}
	if second.ResumeSessionID == "sess-1" {
		t.Fatal("second message must not reuse the previous topic session")
	}
	if second.ResumeSessionID != "" {
		t.Fatalf("new topic should have no session yet, got %q", second.ResumeSessionID)
	}

	topics, err := db.ListTopics(first.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(topics) != 2 {
		t.Fatalf("topics=%d want 2", len(topics))
	}
}

// 幂等：同一 message_id 重放不新增 turn，也不新建 Topic（AC-2.3 的数据层基础）。
func TestConversationAppendTurnIdempotent(t *testing.T) {
	svc, db := newConversationFixture(t)

	in := conversationInput(true)
	in.MessageID = "m-1"
	in.Text = "first"
	first := mustAppend(t, svc, in)

	replay := mustAppend(t, svc, in)
	if !replay.Replayed {
		t.Fatal("duplicate message_id should be marked replayed")
	}
	if replay.Turn.ID != first.Turn.ID || replay.Topic.ID != first.Topic.ID {
		t.Fatal("replay should return the original turn/topic")
	}
	turns, err := db.ListTurns(first.Topic.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 {
		t.Fatalf("turns=%d want 1 after replay", len(turns))
	}
}
