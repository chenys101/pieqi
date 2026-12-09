package model

// Channel 渠道类型
type Channel string

const (
	ChannelLark   Channel = "lark"
	ChannelWeCom  Channel = "wecom"
	ChannelWeChat Channel = "wechat"
)

// Message 渠道无关的统一消息格式
type Message struct {
	Channel Channel `json:"channel"`
	// BotID 是接收该消息的机器人 id（model.Bot.ID），由各 receiver 在投递时填充。
	// 多机器人下同一渠道（lark）可有多个实例，仅凭 Channel 无法区分；
	// 特权命令按机器人收紧时依赖它（见 core.Bridge.handleTunnelCommand）。
	// 空串 = 投递方未标注来源（单机器人 / 旧路径），调用方不应据此收紧。
	BotID      string `json:"bot_id,omitempty"`
	ChatID     string `json:"chat_id"`
	UserID     string `json:"user_id"`
	UserName   string `json:"user_name"`
	Content    string `json:"content"`
	MentionBot bool   `json:"mention_bot"`
	// ChatType 会话类型：p2p / group。群聊准入依赖它（group 需 @ 机器人）。
	// 空串 = 投递方未提供，按单聊处理（不收紧）。
	ChatType string `json:"chat_type,omitempty"`
	// MessageID 渠道侧消息 id（飞书 message_id）。入口按它做幂等：
	// 同一 id 重复投递（飞书重推）只建一条任务（AC-2.3）。
	MessageID string      `json:"message_id,omitempty"`
	Raw       interface{} `json:"raw,omitempty"`
}

// ReplyTarget 回复目标
type ReplyTarget struct {
	ChatID  string `json:"chat_id"`
	ReplyTo string `json:"reply_to,omitempty"` // 回复某条消息
	// MentionUserID 非空时，回复正文前拼 `<at user_id="...">` 片段（群聊 @ 提问者）。
	// 这里是渠道侧身份（飞书 open_id / user_id），不是显示名。
	MentionUserID string `json:"mention_user_id,omitempty"`
}
