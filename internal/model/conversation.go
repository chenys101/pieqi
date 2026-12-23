package model

import "time"

// Conversation 一个 `(bot, chat, user)` 维度上的连续对话容器。
//
// 与 Task 解耦：Task 是一次**执行尝试**（attempt），Conversation 是长期容器，
// 因此一次 Task 失败不会结束 Conversation，也不会结束它下面的 Topic（AC-5.2）。
// 同一三元组只允许一条 Conversation（store 侧唯一约束）。
type Conversation struct {
	ID     string `json:"id"`
	BotID  string `json:"bot_id"`
	ChatID string `json:"chat_id"`
	UserID string `json:"user_id"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TopicState Topic 的生命周期状态。
//
// 当前只有 active：没有「结束主题」的用户操作，失败也不改状态。
type TopicState string

const (
	// TopicActive 仍可追加新轮次；ConversationEnabled=true 时后续消息复用它。
	TopicActive TopicState = "active"
	// TopicClosed 已被 /new 命令关闭：不再复用其 session，下一条消息新建 Topic。
	// 失败不改状态（AC-5.2 口径不变）；closed 只来自用户显式开新话题。
	TopicClosed TopicState = "closed"
)

// Topic 会话内的一个主题，是 agent session 的归属容器。
//
// SessionID 是该主题复用的 agent 会话 id：首轮执行前为空，agent 建立会话后
// 由调用方回填；之后同一主题的后续轮次用它续接。会话丢失时只清空该字段
// （见 core.ConversationService.ResumeAfterSessionLost）。
type Topic struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	SessionID      string     `json:"session_id,omitempty"`
	State          TopicState `json:"state"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ConversationTurnState 单轮执行状态。
//
// 只描述这一轮对应的 Task/attempt，不回写 Topic：failed 是轮次失败，
// 不是主题结束。
type ConversationTurnState string

const (
	ConversationTurnPending   ConversationTurnState = "pending"
	ConversationTurnRunning   ConversationTurnState = "running"
	ConversationTurnCompleted ConversationTurnState = "completed"
	ConversationTurnFailed    ConversationTurnState = "failed"
)

// ConversationTurn 一条用户消息在某个 Topic 下的一轮。
//
// 注意与 CONTEXT 里的 **Turn**（Task 内 EventUser 到下一个 EventUser 的执行段）
// 区分：本类型是**会话层**的一轮，一个 ConversationTurn 通常对应一个 Task。
// 表名沿用设计稿的 `turns`。
type ConversationTurn struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversation_id"`
	TopicID        string `json:"topic_id"`
	MessageID      string `json:"message_id,omitempty"`
	TaskID         string `json:"task_id,omitempty"`
	// Seq 该轮在 Topic 内的序号，从 1 开始；用于排序与「第几轮」展示。
	Seq   int                   `json:"seq"`
	Text  string                `json:"text,omitempty"`
	State ConversationTurnState `json:"state"`
	Error string                `json:"error,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
