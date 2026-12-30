package core

import (
	"fmt"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/store"

	"github.com/google/uuid"
)

// ConversationService 是会话主题层（AC-5.x）的唯一入口。
//
// 职责边界：
//   - **正常追加**（AppendTurn）：把一条用户消息归入 Conversation 的当前 Topic，
//     并返回本轮应复用的 agent 会话 id。正常追加**不**触发 Resume。
//   - **恢复**（ResumeAfterSessionLost）：只在 agent 明确报「会话不存在」时清掉
//     失效 session id，让调用方以新会话重跑；同一段会话只恢复一次。
//   - **失败隔离**（FailTurn）：Task 失败只改这一轮的状态，Topic 保持 active。
//
// 它只做数据层，不启动 agent、不发消息；入口编排（bot_flow）负责在合适时机
// 调用并消费返回值。
type ConversationService struct {
	repo  store.ConversationRepo
	now   func() time.Time
	newID func() string
}

// NewConversationService 注入持久化实现（生产传 *sqlite.DB 或 TaskStore.Backend()）。
func NewConversationService(repo store.ConversationRepo) *ConversationService {
	return &ConversationService{
		repo:  repo,
		now:   time.Now,
		newID: uuid.NewString,
	}
}

// AppendTurnInput 一次消息归入会话所需的全部信息。
type AppendTurnInput struct {
	// BotID / ChatID / UserID 会话三元组；任一为空是调用方错误。
	BotID  string
	ChatID string
	UserID string
	// MessageID 渠道消息 id；非空时同会话重复投递幂等（返回 Replayed=true）。
	MessageID string
	// TaskID 本轮对应的 Task；建任务在 AppendTurn 之后时可为空，事后再绑定。
	TaskID string
	Text   string
	// ConversationEnabled 关闭时每条消息新建 Topic，不复用旧 session（AC-5.4）。
	ConversationEnabled bool
}

// AppendTurnResult 本轮归属与续接信息。
type AppendTurnResult struct {
	Conversation *model.Conversation
	Topic        *model.Topic
	Turn         *model.ConversationTurn
	// ResumeSessionID 本轮要复用的 agent 会话 id；空 = 起新会话。
	ResumeSessionID string
	// Replayed 同 message_id 的重复投递：调用方不应再建任务。
	Replayed bool
}

// AppendTurn 把一条消息追加到会话/主题，返回本轮应复用的 session id。
//
// 顺序：取或建 Conversation → message_id 幂等检查 → 选/建 Topic → 分配 seq →
// 插入 Turn。ConversationEnabled=true 复用当前 active Topic；false 每条新建
// Topic，因此不会拿到旧 session id。
func (s *ConversationService) AppendTurn(in AppendTurnInput) (AppendTurnResult, error) {
	if in.BotID == "" || in.ChatID == "" || in.UserID == "" {
		return AppendTurnResult{}, fmt.Errorf("append turn: missing conversation key")
	}
	now := s.now().UTC()
	conv, _, err := s.repo.GetOrCreateConversation(&model.Conversation{
		ID:        s.newID(),
		BotID:     in.BotID,
		ChatID:    in.ChatID,
		UserID:    in.UserID,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		return AppendTurnResult{}, fmt.Errorf("append turn: conversation: %w", err)
	}

	// 幂等重放：同一 message_id 已记过，原样返回原轮次与 Topic。
	if in.MessageID != "" {
		replayed, err := s.replayedTurn(conv, in.MessageID)
		if err != nil {
			return AppendTurnResult{}, err
		}
		if replayed != nil {
			return *replayed, nil
		}
	}

	topic, err := s.topicFor(conv, in.ConversationEnabled, now)
	if err != nil {
		return AppendTurnResult{}, err
	}
	seq, err := s.repo.NextTurnSeq(topic.ID)
	if err != nil {
		return AppendTurnResult{}, fmt.Errorf("append turn: next seq: %w", err)
	}
	turn := &model.ConversationTurn{
		ID:             s.newID(),
		ConversationID: conv.ID,
		TopicID:        topic.ID,
		MessageID:      in.MessageID,
		TaskID:         in.TaskID,
		Seq:            seq,
		Text:           in.Text,
		State:          model.ConversationTurnPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	inserted, err := s.repo.AppendTurn(turn)
	if err != nil {
		return AppendTurnResult{}, fmt.Errorf("append turn: %w", err)
	}
	if !inserted {
		// 并发重复投递：唯一约束挡下后按重放返回已存在的那一轮。
		replayed, err := s.replayedTurn(conv, in.MessageID)
		if err != nil {
			return AppendTurnResult{}, err
		}
		if replayed != nil {
			return *replayed, nil
		}
		return AppendTurnResult{}, fmt.Errorf("append turn: not inserted and no existing turn")
	}
	return AppendTurnResult{
		Conversation:    conv,
		Topic:           topic,
		Turn:            turn,
		ResumeSessionID: topic.SessionID,
	}, nil
}

// replayedTurn 找到同会话同 message_id 的已有轮次；未找到返回 nil。
func (s *ConversationService) replayedTurn(conv *model.Conversation, messageID string) (*AppendTurnResult, error) {
	turn, ok, err := s.repo.GetTurnByMessage(conv.ID, messageID)
	if err != nil {
		return nil, fmt.Errorf("append turn: lookup replay: %w", err)
	}
	if !ok {
		return nil, nil
	}
	topic, ok, err := s.repo.GetTopic(turn.TopicID)
	if err != nil {
		return nil, fmt.Errorf("append turn: replay topic: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("append turn: replay turn references missing topic %s", turn.TopicID)
	}
	return &AppendTurnResult{
		Conversation:    conv,
		Topic:           topic,
		Turn:            turn,
		ResumeSessionID: topic.SessionID,
		Replayed:        true,
	}, nil
}

// topicFor 选当前 active Topic（enabled）或新建 Topic（disabled / 无 active）。
// 新建的 Topic 没有 session id —— 首次执行结束后由 BindSession 回填。
func (s *ConversationService) topicFor(conv *model.Conversation, enabled bool, now time.Time) (*model.Topic, error) {
	if enabled {
		topic, ok, err := s.repo.GetActiveTopic(conv.ID)
		if err != nil {
			return nil, fmt.Errorf("append turn: active topic: %w", err)
		}
		if ok {
			return topic, nil
		}
	}
	topic := &model.Topic{
		ID:             s.newID(),
		ConversationID: conv.ID,
		State:          model.TopicActive,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.repo.UpsertTopic(topic); err != nil {
		return nil, fmt.Errorf("append turn: create topic: %w", err)
	}
	return topic, nil
}

// ListTopics 列出当前 (bot, chat, user) 会话的话题（/topics 命令，AC-19.1）。
// 无会话返回空列表（不是错误）；命令只读，不建任务。
func (s *ConversationService) ListTopics(botID, chatID, userID string) ([]*model.Topic, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("list topics: conversation layer not configured")
	}
	if botID == "" || chatID == "" || userID == "" {
		return nil, fmt.Errorf("list topics: missing conversation key")
	}
	conv, ok, err := s.repo.GetConversationByTriple(botID, chatID, userID)
	if err != nil {
		return nil, fmt.Errorf("list topics: conversation: %w", err)
	}
	if !ok {
		return nil, nil
	}
	topics, err := s.repo.ListTopics(conv.ID)
	if err != nil {
		return nil, fmt.Errorf("list topics: %w", err)
	}
	return topics, nil
}

// NewTopic 关闭当前 active Topic（/new 命令，39bcf023 AC-2.1）。
// 无会话 / 无 active Topic 视为成功（幂等）：下一条 AppendTurn 自然新建 Topic。
// 失败不改其它 Topic 状态；closed 只来自用户显式开新话题。
func (s *ConversationService) NewTopic(botID, chatID, userID string) error {
	conv, ok, err := s.repo.GetConversationByTriple(botID, chatID, userID)
	if err != nil {
		return fmt.Errorf("new topic: conversation: %w", err)
	}
	if !ok {
		return nil
	}
	topic, ok, err := s.repo.GetActiveTopic(conv.ID)
	if err != nil {
		return fmt.Errorf("new topic: active topic: %w", err)
	}
	if !ok {
		return nil
	}
	topic.State = model.TopicClosed
	topic.UpdatedAt = s.now().UTC()
	return s.repo.UpsertTopic(topic)
}

// BindSessionByTriple 按会话三元组把 agent 会话 id 回填到 active Topic。
// sessionID 为空 = 清空（会话丢失时解除死 sid，避免每轮重试 resume）。
// 无会话 / 无 active Topic（debug / 续接关闭）为 no-op。
func (s *ConversationService) BindSessionByTriple(botID, chatID, userID, sessionID string) error {
	conv, ok, err := s.repo.GetConversationByTriple(botID, chatID, userID)
	if err != nil {
		return fmt.Errorf("bind session by triple: conversation: %w", err)
	}
	if !ok {
		return nil
	}
	topic, ok, err := s.repo.GetActiveTopic(conv.ID)
	if err != nil {
		return fmt.Errorf("bind session by triple: active topic: %w", err)
	}
	if !ok {
		return nil
	}
	if topic.SessionID == sessionID {
		return nil
	}
	topic.SessionID = sessionID
	topic.UpdatedAt = s.now().UTC()
	return s.repo.UpsertTopic(topic)
}

// BindSession 把 agent 建立的会话 id 回填到 Topic。
//
// 首轮执行前 Topic 无 session id；agent 建会话后调用本方法，后续 AppendTurn
// 才能返回同一个 id 做续接（AC-5.1）。恢复后写入新 session id 也走这里。
func (s *ConversationService) BindSession(topicID, sessionID string) error {
	if topicID == "" || sessionID == "" {
		return nil
	}
	topic, ok, err := s.repo.GetTopic(topicID)
	if err != nil {
		return fmt.Errorf("bind session: %w", err)
	}
	if !ok {
		return fmt.Errorf("bind session: topic %s not found", topicID)
	}
	if topic.SessionID == sessionID {
		return nil
	}
	topic.SessionID = sessionID
	topic.UpdatedAt = s.now().UTC()
	if err := s.repo.UpsertTopic(topic); err != nil {
		return fmt.Errorf("bind session: %w", err)
	}
	return nil
}

// BindTurnTask 把建好的 Task 回填到这一轮 Turn（轨迹/上下文按会话来关联任务）。
func (s *ConversationService) BindTurnTask(turnID, taskID string) error {
	if turnID == "" || taskID == "" {
		return nil
	}
	turn, ok, err := s.repo.GetTurn(turnID)
	if err != nil {
		return fmt.Errorf("bind turn task: %w", err)
	}
	if !ok {
		return fmt.Errorf("bind turn task: turn %s not found", turnID)
	}
	if turn.TaskID == taskID {
		return nil
	}
	turn.TaskID = taskID
	turn.UpdatedAt = s.now().UTC()
	if err := s.repo.UpdateTurn(turn); err != nil {
		return fmt.Errorf("bind turn task: %w", err)
	}
	return nil
}

// FailTurn 把一轮标记为失败。
//
// **只动 Turn，不动 Topic**：Task 是一次 attempt，失败不代表主题结束；下一条
// 消息仍追加到同一 Topic（AC-5.2）。cause 只做记录，不参与状态判定。
func (s *ConversationService) FailTurn(turnID string, cause error) error {
	turn, ok, err := s.repo.GetTurn(turnID)
	if err != nil {
		return fmt.Errorf("fail turn: %w", err)
	}
	if !ok {
		return fmt.Errorf("fail turn: turn %s not found", turnID)
	}
	turn.State = model.ConversationTurnFailed
	if cause != nil {
		turn.Error = cause.Error()
	}
	turn.UpdatedAt = s.now().UTC()
	if err := s.repo.UpdateTurn(turn); err != nil {
		return fmt.Errorf("fail turn: %w", err)
	}
	return nil
}

// ResumeAfterSessionLost 是会话丢失这一种错误的唯一恢复入口。
//
// 判据：只有 `agent.IsSessionNotFound(cause)` 为真才恢复；普通执行错误返回
// (false, nil)，保证「正常追加不触发 Resume」。恢复动作 = 清掉 Topic 上失效的
// session id，让调用方以新会话重跑本轮；清空后再次调用返回 false，保证同一段
// 会话只恢复一次（AC-5.3）。
func (s *ConversationService) ResumeAfterSessionLost(topicID string, cause error) (bool, error) {
	if !agent.IsSessionNotFound(cause) {
		return false, nil
	}
	topic, ok, err := s.repo.GetTopic(topicID)
	if err != nil {
		return false, fmt.Errorf("resume: %w", err)
	}
	if !ok || topic.SessionID == "" {
		return false, nil
	}
	topic.SessionID = ""
	topic.UpdatedAt = s.now().UTC()
	if err := s.repo.UpsertTopic(topic); err != nil {
		return false, fmt.Errorf("resume: %w", err)
	}
	return true, nil
}
