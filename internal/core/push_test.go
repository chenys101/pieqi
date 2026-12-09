// push_test.go Evidence Push 单测（p2-design.md §8）：
// 注册表、SenderProvider 适配、WebhookProvider HTTP、终态自动推送。
package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"pieqi/internal/channel"
	"pieqi/internal/model"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// pushFakeSender 记录发送内容的 MessageSender 桩。
type pushFakeSender struct {
	mu   chan struct{}
	sent []string
	gate chan struct{} // 一次性闸门：收到第一条后关闭
}

func (f *pushFakeSender) Send(_ context.Context, _ model.ReplyTarget, text string) error {
	f.sent = append(f.sent, text)
	if f.gate != nil {
		close(f.gate)
		f.gate = nil
	}
	return nil
}

func (f *pushFakeSender) Name() string { return "fake" }

func TestPushRegistry_SenderProvider(t *testing.T) {
	fs := &pushFakeSender{}
	r := NewPushRegistry(nil, nil)
	r.Register(NewSenderProvider("lark", fs))

	err := r.Push(context.Background(), "lark", PushTarget{ChatID: "c1"},
		EvidencePushContent{Kind: "outcome", Text: "done"})
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if len(fs.sent) != 1 || fs.sent[0] != "done" {
		t.Fatalf("sent: %+v", fs.sent)
	}
	// 空 ChatID 拒绝
	if err := r.Push(context.Background(), "lark", PushTarget{}, EvidencePushContent{}); err == nil {
		t.Fatal("empty chat_id must fail")
	}
	// 未注册 provider
	if err := r.Push(context.Background(), "nope", PushTarget{ChatID: "c"}, EvidencePushContent{}); err == nil {
		t.Fatal("unknown provider must fail")
	}
}

func TestPushRegistry_WebhookProvider(t *testing.T) {
	var got EvidencePushContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(200)
	}))
	defer srv.Close()

	p := NewWebhookProvider(srv.URL)
	if p.Name() != "webhook" {
		t.Fatalf("name: %s", p.Name())
	}
	if err := p.Push(context.Background(), PushTarget{}, EvidencePushContent{Kind: "evidence", Text: "hi"}); err != nil {
		t.Fatalf("webhook push: %v", err)
	}
	if got.Kind != "evidence" || got.Text != "hi" {
		t.Fatalf("webhook received: %+v", got)
	}
}

func TestPushRegistry_PushOrigin(t *testing.T) {
	fs := &pushFakeSender{}
	r := NewPushRegistry(nil, nil)
	r.Register(NewSenderProvider("lark", fs))

	// 无 OriginChannel → 明确错误
	if err := r.PushOrigin(context.Background(), &model.Task{ID: "t"}, EvidencePushContent{}); err == nil {
		t.Fatal("no origin must fail")
	}
	task := &model.Task{ID: "t", OriginChannel: "lark", OriginChatID: "oc1"}
	if err := r.PushOrigin(context.Background(), task, EvidencePushContent{Text: "hello"}); err != nil {
		t.Fatalf("push origin: %v", err)
	}
	if len(fs.sent) != 1 || fs.sent[0] != "hello" {
		t.Fatalf("sent: %+v", fs.sent)
	}
}

func TestPushRegistry_WatchBus_AutoPushOnTerminal(t *testing.T) {
	store := newTestTaskStore(t)
	task, _ := store.Create(&model.Task{
		ProjectID: "p", ProjectPath: t.TempDir(), WorktreePath: t.TempDir(),
		Prompt: "do it", Status: model.TaskPending,
		OriginChannel: "lark", OriginChatID: "oc1",
	})

	fs := &pushFakeSender{gate: make(chan struct{})}
	r := NewPushRegistry(nil, store)
	r.Register(NewSenderProvider("lark", fs))

	bus := NewEventBus()
	r.WatchBus(bus)

	// 终态事件 → 自动推 Outcome 摘要
	bus.Publish(Event{Type: "task_completed", TaskID: task.ID, Task: task})
	select {
	case <-fs.gate:
	case <-time.After(2 * time.Second):
		t.Fatal("auto push not received within 2s")
	}
	if len(fs.sent) != 1 || fs.sent[0] == "" {
		t.Fatalf("sent: %+v", fs.sent)
	}
}

// 编译期接口断言：pushFakeSender 同时实现 MessageSender（供 SenderProvider 适配）。
var _ channel.MessageSender = (*pushFakeSender)(nil)

// --- TK-09 / N6：回执按来源 Bot 路由（AC-7.2 / 7.3）---

// routeSender 记录「谁发的 / 发到哪个会话」，供路由断言用。
type routeSender struct {
	name  string
	sent  []string
	chats []string
}

func (s *routeSender) Name() string { return s.name }

func (s *routeSender) Send(_ context.Context, target model.ReplyTarget, text string) error {
	s.sent = append(s.sent, text)
	s.chats = append(s.chats, target.ChatID)
	return nil
}

// fakeBotRoutes 是 PushRegistry.BotRouteResolver 的桩（真身是 *Bridge）。
type fakeBotRoutes struct {
	senders map[string]channel.MessageSender
	exists  map[string]bool
}

func (f *fakeBotRoutes) BotSender(botID string) (channel.MessageSender, bool) {
	s, ok := f.senders[botID]
	return s, ok
}

func (f *fakeBotRoutes) BotExists(botID string) bool {
	ok, found := f.exists[botID]
	return found && ok
}

// AC-7.2：PushOrigin 使用 OriginBotID 对应的 sender，目标仍是任务原 ChatID。
func TestReplyRoutesViaOriginBot(t *testing.T) {
	def := &routeSender{name: "default"}
	botB := &routeSender{name: "bot-b"}

	r := NewPushRegistry(nil, nil)
	r.Register(NewSenderProvider("lark", def))
	r.SetBotRoutes(&fakeBotRoutes{
		senders: map[string]channel.MessageSender{"bot-b": botB},
		exists:  map[string]bool{"bot-b": true},
	})

	task := &model.Task{ID: "t", OriginChannel: "lark", OriginChatID: "oc_origin", OriginBotID: "bot-b"}
	if err := r.PushOrigin(context.Background(), task, EvidencePushContent{Text: "结论"}); err != nil {
		t.Fatalf("push origin: %v", err)
	}
	if len(botB.sent) != 1 || botB.sent[0] != "结论" {
		t.Fatalf("reply should go via bot-b, got %v", botB.sent)
	}
	if len(botB.chats) != 1 || botB.chats[0] != "oc_origin" {
		t.Fatalf("reply chat = %v, want oc_origin", botB.chats)
	}
	if len(def.sent) != 0 {
		t.Fatalf("default sender must not be used when the origin bot is alive, got %v", def.sent)
	}
}

// AC-7.3：OriginBotID 为空 / 来源 Bot 已删除 → 回落默认 sender；删除时留告警日志。
func TestReplyFallsBackWithoutOriginBot(t *testing.T) {
	t.Run("empty origin bot id", func(t *testing.T) {
		obs, logs := observer.New(zap.WarnLevel)
		def := &routeSender{name: "default"}

		r := NewPushRegistry(zap.New(obs), nil)
		r.Register(NewSenderProvider("lark", def))

		task := &model.Task{ID: "t", OriginChannel: "lark", OriginChatID: "oc_1"}
		if err := r.PushOrigin(context.Background(), task, EvidencePushContent{Text: "hi"}); err != nil {
			t.Fatalf("empty origin bot must not error: %v", err)
		}
		if len(def.sent) != 1 || def.sent[0] != "hi" {
			t.Fatalf("should fall back to the default provider, got %v", def.sent)
		}
		if n := logs.FilterMessage("origin bot no longer exists; push falls back to default provider").Len(); n != 0 {
			t.Fatalf("empty origin bot must not warn, got %d entries", n)
		}
	})

	t.Run("deleted origin bot", func(t *testing.T) {
		obs, logs := observer.New(zap.WarnLevel)
		def := &routeSender{name: "default"}

		r := NewPushRegistry(zap.New(obs), nil)
		r.Register(NewSenderProvider("lark", def))
		r.SetBotRoutes(&fakeBotRoutes{ // 机器人已从登记表删除，也没有 sender
			senders: map[string]channel.MessageSender{},
			exists:  map[string]bool{"bot-gone": false},
		})

		task := &model.Task{ID: "t", OriginChannel: "lark", OriginChatID: "oc_1", OriginBotID: "bot-gone"}
		if err := r.PushOrigin(context.Background(), task, EvidencePushContent{Text: "hi"}); err != nil {
			t.Fatalf("deleted origin bot must not error: %v", err)
		}
		if len(def.sent) != 1 {
			t.Fatalf("should fall back to the default provider, got %v", def.sent)
		}
		if n := logs.FilterMessage("origin bot no longer exists; push falls back to default provider").Len(); n != 1 {
			t.Fatalf("deleted origin bot must warn once, got %d entries", n)
		}
	})

	t.Run("deleted origin bot via IM receipt", func(t *testing.T) {
		obs, logs := observer.New(zap.WarnLevel)
		def := &routeSender{name: "default"}

		b := NewBridge(zap.New(obs))
		b.RegisterSender("lark", def)
		b.bots = fakeBotLookup{} // 登记表里没有 bot-gone

		b.NotifyOrigin(&model.Task{
			ID: "t", Status: model.TaskCompleted,
			OriginChannel: "lark", OriginChatID: "oc_1", OriginBotID: "bot-gone",
		}, "✅ 任务完成")

		if len(def.sent) != 1 {
			t.Fatalf("IM receipt should fall back to the default sender, got %v", def.sent)
		}
		if n := logs.FilterMessage("origin bot no longer exists; reply falls back to default sender").Len(); n != 1 {
			t.Fatalf("deleted origin bot must warn on IM receipt, got %d entries", n)
		}
	})
}

// fakeBotLookup 是 BotResolver 的最小桩（只用于判断来源 Bot 是否还存在）。
type fakeBotLookup map[string]model.Bot

func (f fakeBotLookup) Get(id string) (model.Bot, bool) {
	b, ok := f[id]
	return b, ok
}

// IM 回执（NotifyOrigin）与推送（PushOrigin）同口径：完成通知从来源 Bot 发出。
func TestNotifyOriginUsesOriginBotSender(t *testing.T) {
	def := &routeSender{name: "default"}
	botB := &routeSender{name: "bot-b"}
	b := NewBridge(zap.NewNop())
	b.RegisterSender("lark", def)
	b.SyncBotSenders([]BotSenderRef{{BotID: "bot-b", Channel: "lark", Sender: botB}})

	b.NotifyOrigin(&model.Task{
		ID: "t", Status: model.TaskCompleted,
		OriginChannel: "lark", OriginChatID: "oc_origin", OriginBotID: "bot-b",
	}, "✅ 任务完成")

	if len(botB.sent) != 1 || botB.chats[0] != "oc_origin" {
		t.Fatalf("NotifyOrigin should send via bot-b to oc_origin, got %v/%v", botB.sent, botB.chats)
	}
	if len(def.sent) != 0 {
		t.Fatalf("default sender must not be used, got %v", def.sent)
	}
}
