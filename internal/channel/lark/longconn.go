package lark

import (
	"context"
	"encoding/json"
	"fmt"

	"pieqi/internal/model"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
	"go.uber.org/zap"
)

// startLongConnection 用飞书官方 SDK 建立长连接事件订阅。
//
// 触发条件:cfg.Channels.Lark.EventMode == "longconn"。
// 与 webhook 模式互斥:webhook 模式靠飞书回调到 /webhook/lark,
// 长连接模式由 Pieqi 主动 wss 到 open.feishu.cn,无需公网。
//
// SDK 内置断线重连 + 心跳,事件通过 dispatcher 投递。Pieqi 这里只做
// 事件 → model.Message 的转换,然后调 Adapter.onMessage 回调(与
// webhook 路径共用同一回调,保证 Bridge 无感知)。
//
// 长连接模式注意事项(PRD §4 已调研):
//   - 仅企业自建应用可用(Pieqi 本就是内部工具)
//   - 事件处理必须 ≤ 3s,长任务异步化(Adapter.onMessage 已是
//     go b.handleMessage,无阻塞风险)
//   - 集群模式不广播:多副本部署时同一事件只投递一个副本
func (a *Adapter) startLongConnection(ctx context.Context, logger *zap.Logger) error {
	appID, appSecret, _, _, _ := a.configSnapshot()
	if appID == "" || appSecret == "" {
		return fmt.Errorf("long-connection mode requires app_id + app_secret")
	}

	// dispatcher 的两个参数在长连接模式下必须为空字符串
	// (webhook 模式下分别是 VerificationToken + EncryptKey)
	dispatcher := dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(_ context.Context, event *larkim.P2MessageReceiveV1) error {
			// 收到事件说明长连接在线：刷新渠道健康状态。
			a.markConnected()
			msg := convertP2Message(event)
			// 标注来源机器人（多机器人下同一渠道有多条长连接，
			// 不标注则 Bridge 无法区分是哪台收到的）。
			msg.BotID = a.botID
			if a.onMessage != nil {
				a.onMessage(msg)
			}
			return nil
		})

	cli := larkws.NewClient(
		appID, appSecret,
		larkws.WithEventHandler(dispatcher),
		larkws.WithAutoReconnect(true),
	)
	if logger != nil {
		cli = larkws.NewClient(
			appID, appSecret,
			larkws.WithEventHandler(dispatcher),
			larkws.WithAutoReconnect(true),
			larkws.WithLogLevel(larkcore.LogLevelInfo),
		)
	}

	a.markConnecting()
	if logger != nil {
		logger.Info("lark long-connection starting", zap.String("app_id", appID))
	}
	// 阻塞调用,ctx 取消时返回。SDK 自带重连,通常不会退出。
	if err := cli.Start(ctx); err != nil {
		a.markDisconnected(err)
		if logger != nil {
			logger.Error("lark long-connection exited", zap.Error(err))
		}
		return err
	}
	a.markDisconnected(nil)
	return nil
}

// convertP2Message 把 SDK 的 *P2MessageReceiveV1 事件转成 Pieqi 内部的
// model.Message。逻辑与 webhook 模式的 convertMessage 等价,只是数据
// 源从手撸 larkEvent struct 变成 SDK 的 typed event —— 两条路径必须给出
// **同一结论**（AC-3.2）:长连接漏解析 mentions 会让群聊准入只在 webhook 下生效。
//
// 重点字段:
//   - Sender.SenderId.OpenId  → model.Message.UserID(身份绑定核心字段)
//   - Message.Content         → JSON 字符串,需解析出 {"text":"..."}
//   - Message.ChatId          → model.Message.ChatID(回推目标)
//   - Message.ChatType        → p2p/group,群聊准入依据
//   - Message.MessageId       → 入口幂等键（AC-2.3）
//   - Message.Mentions        → MentionBot + 清洗正文里的 @ 占位符
//
// nil-safe:所有 SDK 字段都是 *string,需要解引用前判空。
func convertP2Message(event *larkim.P2MessageReceiveV1) model.Message {
	if event == nil || event.Event == nil {
		return model.Message{Channel: model.ChannelLark}
	}
	ev := event.Event

	// userID:OpenID 优先(身份绑定用),fallback UserID
	userID := ""
	if ev.Sender != nil && ev.Sender.SenderId != nil {
		if ev.Sender.SenderId.OpenId != nil {
			userID = *ev.Sender.SenderId.OpenId
		} else if ev.Sender.SenderId.UserId != nil {
			userID = *ev.Sender.SenderId.UserId
		}
	}

	// content:解析 {"text":"..."}
	text := ""
	if ev.Message != nil && ev.Message.Content != nil {
		var c struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(*ev.Message.Content), &c) == nil {
			text = c.Text
		} else {
			text = *ev.Message.Content // 非标准 JSON 时降级用原文
		}
	}

	// mentions / chat_type / message_id
	mentionBot := false
	keys := make([]string, 0, 4)
	chatID, chatType, messageID := "", "", ""
	if ev.Message != nil {
		if ev.Message.ChatId != nil {
			chatID = *ev.Message.ChatId
		}
		if ev.Message.ChatType != nil {
			chatType = *ev.Message.ChatType
		}
		if ev.Message.MessageId != nil {
			messageID = *ev.Message.MessageId
		}
		for _, m := range ev.Message.Mentions {
			if m == nil {
				continue
			}
			key, name, mentionedType := "", "", ""
			if m.Key != nil {
				key = *m.Key
			}
			if m.Name != nil {
				name = *m.Name
			}
			if m.MentionedType != nil {
				mentionedType = *m.MentionedType
			}
			keys = append(keys, key)
			if isBotMention(name, mentionedType) {
				mentionBot = true
			}
		}
	}
	text = cleanMentionText(text, keys)

	return model.Message{
		Channel:    model.ChannelLark,
		ChatID:     chatID,
		UserID:     userID,
		Content:    text,
		MentionBot: mentionBot,
		ChatType:   chatType,
		MessageID:  messageID,
		Raw:        event,
	}
}
