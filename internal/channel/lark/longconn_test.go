package lark

import (
	"encoding/json"
	"testing"

	"pieqi/internal/model"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// TestConvertP2MessageToModel 验证长连接事件(SDK 的 *P2MessageReceiveV1)
// 被正确转成 Pieqi 内部的 model.Message。重点验证:
// 1. sender open_id 落到 model.Message.UserID(身份绑定链路用)
// 2. message.content(JSON 字符串)被解析出纯文本
// 3. chat_id/chat_type 正确传递
// 4. p2p 与 group 两种会话类型都能处理
func TestConvertP2MessageToModel(t *testing.T) {
	// 构造一条 SDK 风格的 fake event(用指针,因为 SDK 字段都是 *string)
	strPtr := func(s string) *string { return &s }

	fake := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderId: &larkim.UserId{
					OpenId: strPtr("ou_test_admin"),
					UserId: strPtr("abcd1234"),
				},
				SenderType: strPtr("user"),
			},
			Message: &larkim.EventMessage{
				ChatType:    strPtr("p2p"),
				ChatId:      strPtr("oc_chat_1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"hello pieqi"}`),
			},
		},
	}

	msg := convertP2Message(fake)
	if msg.UserID != "ou_test_admin" {
		t.Fatalf("UserID = %q, want ou_test_admin", msg.UserID)
	}
	if msg.ChatID != "oc_chat_1" {
		t.Fatalf("ChatID = %q, want oc_chat_1", msg.ChatID)
	}
	if msg.Content != "hello pieqi" {
		t.Fatalf("Content = %q, want hello pieqi", msg.Content)
	}
	if msg.Channel != model.ChannelLark {
		t.Fatalf("Channel = %q, want %q", msg.Channel, model.ChannelLark)
	}
}

// AC-3.2：长连接路径解析 mentions / chat_type / message_id。
// @ 机器人的消息 MentionBot=true；未 @ 的为 false；@ 他人不算 @ 机器人。
func TestConvertP2MessageMentions(t *testing.T) {
	str := func(s string) *string { return &s }

	groupEvent := func(content string, mentions ...*larkim.MentionEvent) *larkim.P2MessageReceiveV1 {
		return &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: str("ou_user")}},
			Message: &larkim.EventMessage{
				ChatType:  str("group"),
				ChatId:    str("oc_group"),
				MessageId: str("om_msg_1"),
				Content:   str(content),
				Mentions:  mentions,
			},
		}}
	}

	atBot := convertP2Message(groupEvent(`{"text":"@_user_1 帮我看下"}`, &larkim.MentionEvent{
		Key:           str("@_user_1"),
		MentionedType: str("bot"),
	}))
	if !atBot.MentionBot {
		t.Fatal("MentionBot = false, want true when the bot is @-ed")
	}
	if atBot.Content != "帮我看下" {
		t.Errorf("Content = %q, want mention placeholder stripped", atBot.Content)
	}
	if atBot.ChatType != "group" {
		t.Errorf("ChatType = %q, want group", atBot.ChatType)
	}
	if atBot.MessageID != "om_msg_1" {
		t.Errorf("MessageID = %q, want om_msg_1", atBot.MessageID)
	}

	plain := convertP2Message(groupEvent(`{"text":"帮我看下"}`))
	if plain.MentionBot {
		t.Fatal("plain message must have MentionBot=false")
	}
	if plain.Content != "帮我看下" {
		t.Errorf("plain Content = %q", plain.Content)
	}

	// @ 的是同事（mentioned_type=user），不是机器人。
	atPerson := convertP2Message(groupEvent(`{"text":"@_user_2 帮我看下"}`, &larkim.MentionEvent{
		Key:           str("@_user_2"),
		Name:          str("张三"),
		MentionedType: str("user"),
	}))
	if atPerson.MentionBot {
		t.Fatal("@ 同事 must not be treated as @ bot")
	}
	if atPerson.Content != "帮我看下" {
		t.Errorf("Content = %q, want both mention placeholders stripped", atPerson.Content)
	}
}

// AC-3.2 的「两种模式下同一事件结论一致」：把等价的飞书事件分别喂给
// webhook / 长连接两条转换路径，结论必须相同（长连接曾漏解析 mentions）。
func TestConvertP2MessageMentionsParityWithWebhook(t *testing.T) {
	str := func(s string) *string { return &s }

	var webhookEvent larkEvent
	raw := `{"event":{"sender":{"sender_id":{"open_id":"ou_user"}},` +
		`"message":{"message_id":"om_msg_1","chat_id":"oc_group","chat_type":"group",` +
		`"content":"{\"text\":\"@_user_1 帮我看下\"}",` +
		`"mentions":[{"key":"@_user_1","mentioned_type":"bot"}]}}}`
	if err := json.Unmarshal([]byte(raw), &webhookEvent); err != nil {
		t.Fatalf("unmarshal webhook event: %v", err)
	}
	fromWebhook := (&Adapter{}).convertMessage(&webhookEvent)

	fromLongConn := convertP2Message(&larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{
		Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: str("ou_user")}},
		Message: &larkim.EventMessage{
			ChatType:  str("group"),
			ChatId:    str("oc_group"),
			MessageId: str("om_msg_1"),
			Content:   str(`{"text":"@_user_1 帮我看下"}`),
			Mentions: []*larkim.MentionEvent{{
				Key:           str("@_user_1"),
				MentionedType: str("bot"),
			}},
		},
	}})

	if fromWebhook.MentionBot != fromLongConn.MentionBot {
		t.Errorf("MentionBot differs: webhook=%v longconn=%v", fromWebhook.MentionBot, fromLongConn.MentionBot)
	}
	for _, got := range []model.Message{fromWebhook, fromLongConn} {
		if !got.MentionBot || got.Content != "帮我看下" || got.ChatType != "group" || got.MessageID != "om_msg_1" {
			t.Errorf("converted message = %+v", got)
		}
	}
}
