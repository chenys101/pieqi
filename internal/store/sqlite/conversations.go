package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"pieqi/internal/model"
)

// GetOrCreateConversation 按 `(bot_id, chat_id, user_id)` 取或建 Conversation。
//
// 单条 SQL 完成「不存在才插入」，避免先查后插的并发窗口；返回已存在的行
// （created=false）而不是调用方传入的 id。
func (s *DB) GetOrCreateConversation(c *model.Conversation) (*model.Conversation, bool, error) {
	if c == nil || c.ID == "" {
		return nil, false, fmt.Errorf("get or create conversation: missing id")
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return nil, false, fmt.Errorf("marshal conversation: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get or create conversation: store closed")
	}
	res, err := s.db.Exec(`
INSERT INTO conversations (id, bot_id, chat_id, user_id, created_at, updated_at, payload)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(bot_id, chat_id, user_id) DO NOTHING
`, c.ID, c.BotID, c.ChatID, c.UserID, c.CreatedAt.UnixNano(), c.UpdatedAt.UnixNano(), payload)
	if err != nil {
		return nil, false, fmt.Errorf("get or create conversation: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return c, true, nil
	}
	got, ok, err := s.getConversationByTripleUnlocked(c.BotID, c.ChatID, c.UserID)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, fmt.Errorf("get or create conversation: conflict without row")
	}
	return got, false, nil
}

// GetConversation 按 id 取。
func (s *DB) GetConversation(id string) (*model.Conversation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get conversation: store closed")
	}
	var payload []byte
	err := s.db.QueryRow(`SELECT payload FROM conversations WHERE id = ?`, id).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var c model.Conversation
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, false, fmt.Errorf("decode conversation: %w", err)
	}
	return &c, true, nil
}

// GetConversationByTriple 按 `(bot, chat, user)` 取。
func (s *DB) GetConversationByTriple(botID, chatID, userID string) (*model.Conversation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get conversation: store closed")
	}
	return s.getConversationByTripleUnlocked(botID, chatID, userID)
}

func (s *DB) getConversationByTripleUnlocked(botID, chatID, userID string) (*model.Conversation, bool, error) {
	var payload []byte
	err := s.db.QueryRow(`
SELECT payload FROM conversations WHERE bot_id = ? AND chat_id = ? AND user_id = ?
`, botID, chatID, userID).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var c model.Conversation
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, false, fmt.Errorf("decode conversation: %w", err)
	}
	return &c, true, nil
}

// ListConversations 返回全部会话（无序；调用方排序）。
func (s *DB) ListConversations() ([]*model.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, fmt.Errorf("list conversations: store closed")
	}
	rows, err := s.db.Query(`SELECT payload FROM conversations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Conversation
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var c model.Conversation
		if err := json.Unmarshal(payload, &c); err != nil {
			return nil, fmt.Errorf("decode conversation: %w", err)
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// UpsertTopic 插入或覆盖整份 Topic（会话 id / session_id 变更都走这里）。
func (s *DB) UpsertTopic(t *model.Topic) error {
	if t == nil || t.ID == "" {
		return fmt.Errorf("upsert topic: missing id")
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("marshal topic: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("upsert topic: store closed")
	}
	_, err = s.db.Exec(`
INSERT INTO topics (id, conversation_id, state, session_id, created_at, updated_at, payload)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  conversation_id=excluded.conversation_id,
  state=excluded.state,
  session_id=excluded.session_id,
  created_at=excluded.created_at,
  updated_at=excluded.updated_at,
  payload=excluded.payload
`, t.ID, t.ConversationID, string(t.State), t.SessionID,
		t.CreatedAt.UnixNano(), t.UpdatedAt.UnixNano(), payload)
	if err != nil {
		return fmt.Errorf("upsert topic %s: %w", t.ID, err)
	}
	return nil
}

// GetTopic 按 id 取。
func (s *DB) GetTopic(id string) (*model.Topic, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get topic: store closed")
	}
	var payload []byte
	err := s.db.QueryRow(`SELECT payload FROM topics WHERE id = ?`, id).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var t model.Topic
	if err := json.Unmarshal(payload, &t); err != nil {
		return nil, false, fmt.Errorf("decode topic: %w", err)
	}
	return &t, true, nil
}

// GetActiveTopic 取会话下最近创建的 active Topic。
func (s *DB) GetActiveTopic(conversationID string) (*model.Topic, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get active topic: store closed")
	}
	var payload []byte
	err := s.db.QueryRow(`
SELECT payload FROM topics
WHERE conversation_id = ? AND state = ?
ORDER BY created_at DESC, rowid DESC
LIMIT 1
`, conversationID, string(model.TopicActive)).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var t model.Topic
	if err := json.Unmarshal(payload, &t); err != nil {
		return nil, false, fmt.Errorf("decode topic: %w", err)
	}
	return &t, true, nil
}

// ListTopics 返回会话下全部 Topic（按创建顺序）。
func (s *DB) ListTopics(conversationID string) ([]*model.Topic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, fmt.Errorf("list topics: store closed")
	}
	rows, err := s.db.Query(`
SELECT payload FROM topics WHERE conversation_id = ? ORDER BY created_at, rowid
`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Topic
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var t model.Topic
		if err := json.Unmarshal(payload, &t); err != nil {
			return nil, fmt.Errorf("decode topic: %w", err)
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// AppendTurn 插入一轮。`(conversation_id, message_id)` 重复时 inserted=false，
// 调用方据此把重复投递当成幂等重放（AC-2.3）。
func (s *DB) AppendTurn(t *model.ConversationTurn) (bool, error) {
	if t == nil || t.ID == "" {
		return false, fmt.Errorf("append turn: missing id")
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return false, fmt.Errorf("marshal turn: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return false, fmt.Errorf("append turn: store closed")
	}
	res, err := s.db.Exec(`
INSERT INTO turns (id, conversation_id, topic_id, message_id, task_id, seq, state, created_at, updated_at, payload)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING
`, t.ID, t.ConversationID, t.TopicID, t.MessageID, t.TaskID, t.Seq, string(t.State),
		t.CreatedAt.UnixNano(), t.UpdatedAt.UnixNano(), payload)
	if err != nil {
		return false, fmt.Errorf("append turn %s: %w", t.ID, err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// GetTurn 按 id 取。
func (s *DB) GetTurn(id string) (*model.ConversationTurn, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get turn: store closed")
	}
	var payload []byte
	err := s.db.QueryRow(`SELECT payload FROM turns WHERE id = ?`, id).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var t model.ConversationTurn
	if err := json.Unmarshal(payload, &t); err != nil {
		return nil, false, fmt.Errorf("decode turn: %w", err)
	}
	return &t, true, nil
}

// GetTurnByMessage 按会话 + message_id 取（幂等重放定位原轮次）。
func (s *DB) GetTurnByMessage(conversationID, messageID string) (*model.ConversationTurn, bool, error) {
	if messageID == "" {
		return nil, false, nil // 空 id 不参与幂等
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, fmt.Errorf("get turn: store closed")
	}
	var payload []byte
	err := s.db.QueryRow(`
SELECT payload FROM turns WHERE conversation_id = ? AND message_id = ?
`, conversationID, messageID).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var t model.ConversationTurn
	if err := json.Unmarshal(payload, &t); err != nil {
		return nil, false, fmt.Errorf("decode turn: %w", err)
	}
	return &t, true, nil
}

// ListTurns 返回 Topic 下全部轮次（按 seq 升序）。
func (s *DB) ListTurns(topicID string) ([]*model.ConversationTurn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, fmt.Errorf("list turns: store closed")
	}
	rows, err := s.db.Query(`
SELECT payload FROM turns WHERE topic_id = ? ORDER BY seq, rowid
`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.ConversationTurn
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var t model.ConversationTurn
		if err := json.Unmarshal(payload, &t); err != nil {
			return nil, fmt.Errorf("decode turn: %w", err)
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// NextTurnSeq 返回 Topic 内下一轮序号（空 Topic 为 1）。
func (s *DB) NextTurnSeq(topicID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, fmt.Errorf("next turn seq: store closed")
	}
	var seq int
	if err := s.db.QueryRow(`
SELECT COALESCE(MAX(seq), 0) + 1 FROM turns WHERE topic_id = ?
`, topicID).Scan(&seq); err != nil {
		return 0, err
	}
	return seq, nil
}

// UpdateTurn 覆盖一轮的状态 / task 关联（payload 整体重写）。
func (s *DB) UpdateTurn(t *model.ConversationTurn) error {
	if t == nil || t.ID == "" {
		return fmt.Errorf("update turn: missing id")
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("marshal turn: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("update turn: store closed")
	}
	res, err := s.db.Exec(`
UPDATE turns SET
  conversation_id=?, topic_id=?, message_id=?, task_id=?, seq=?, state=?,
  created_at=?, updated_at=?, payload=?
WHERE id=?
`, t.ConversationID, t.TopicID, t.MessageID, t.TaskID, t.Seq, string(t.State),
		t.CreatedAt.UnixNano(), t.UpdatedAt.UnixNano(), payload, t.ID)
	if err != nil {
		return fmt.Errorf("update turn %s: %w", t.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("turn not found: %s", t.ID)
	}
	return nil
}
