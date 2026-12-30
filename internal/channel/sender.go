package channel

import (
	"context"

	"pieqi/internal/model"
)

// MessageSender 消息发送接口。
// 与接收解耦——某些场景只需要发送能力（如只输出不接收的回调渠道）。
type MessageSender interface {
	// Send 发送消息到指定目标
	Send(ctx context.Context, target model.ReplyTarget, text string) error
}

// ReactionDone 是任务完成时贴到入站消息上的 emoji_type（飞书 DONE = ✅）。
const ReactionDone = "DONE"

// MessageReactor 可选能力：给指定消息贴表情反应（P1-C / AC-19.2）。
//
// 独立于 MessageSender：没有反应能力的渠道 / 测试 fake 不必实现它；
// 调用方按类型断言，缺失或调用失败都不影响回执与任务状态。
type MessageReactor interface {
	React(ctx context.Context, messageID, emojiType string) error
}
