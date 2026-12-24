// Package store 定义 Collaboration Plane / 短路径 Task 的统一持久化接口（ADR-0022）。
//
// 业务代码只依赖本接口；默认实现是 SQLite（internal/store/sqlite），预留 PG。
// 禁止 JSON Task 文件与库并行双真相。
package store

import "pieqi/internal/model"

// TaskRepo 短路径与长路径共用的 Task 持久化。
type TaskRepo interface {
	UpsertTask(t *model.Task) error
	GetTask(id string) (*model.Task, bool, error)
	ListTasks() ([]*model.Task, error)
	DeleteTask(id string) error
}

// RequirementRepo 需求 CRUD（P0）；split/confirm 等编排在更高层。
type RequirementRepo interface {
	UpsertRequirement(r *model.Requirement) error
	GetRequirement(id string) (*model.Requirement, bool, error)
	ListRequirements() ([]*model.Requirement, error)
	DeleteRequirement(id string) error
}

// ConversationRepo 会话主题层持久化：conversations / topics / turns 三表。
//
// 语义边界：Conversation 是 `(bot, chat, user)` 容器，Topic 是 agent 会话
// 归属，ConversationTurn 是一次用户消息对应的执行轮次。Task 失败只更新
// Turn，不回写 Topic（AC-5.2）。
type ConversationRepo interface {
	// GetOrCreateConversation 按三元组取；不存在则落库。created 表示本次插入。
	GetOrCreateConversation(c *model.Conversation) (got *model.Conversation, created bool, err error)
	GetConversation(id string) (*model.Conversation, bool, error)
	GetConversationByTriple(botID, chatID, userID string) (*model.Conversation, bool, error)
	ListConversations() ([]*model.Conversation, error)

	UpsertTopic(t *model.Topic) error
	GetTopic(id string) (*model.Topic, bool, error)
	// GetActiveTopic 取会话下最近创建的 active Topic。
	GetActiveTopic(conversationID string) (*model.Topic, bool, error)
	ListTopics(conversationID string) ([]*model.Topic, error)

	// AppendTurn 插入一轮；`(conversation_id, message_id)` 重复时 inserted=false。
	AppendTurn(t *model.ConversationTurn) (inserted bool, err error)
	GetTurn(id string) (*model.ConversationTurn, bool, error)
	GetTurnByMessage(conversationID, messageID string) (*model.ConversationTurn, bool, error)
	ListTurns(topicID string) ([]*model.ConversationTurn, error)
	// NextTurnSeq 返回 Topic 内下一轮的序号（空 Topic 为 1）。
	NextTurnSeq(topicID string) (int, error)
	UpdateTurn(t *model.ConversationTurn) error
}

// SandboxLeaseRow 是 sandbox_leases 表的一行（M1-5/M5-6 冻结 schema）。
// 持久化字段与 docs/notes/sandbox-m0-decisions.md §9.1 对齐；revision 单一真相存 meta 表。
type SandboxLeaseRow struct {
	LeaseID         string
	LogicalTaskID   string
	TaskID          string
	Attempt         int
	Principal       string
	Resource        string
	Operation       string
	PolicyVersion   string
	TTLSeconds      int64
	MaxUses         int
	UsedCount       int
	Revision        uint64
	AppliedRevision uint64
	State           string
	Backend         string
	ContractVersion string
	CreatedAt       string
	UpdatedAt       string
	ExpiresAt       string
	// Shared 标记共享项目根租约（project_root 布局多任务共用同一项目根）。
	Shared bool
}

// SandboxLeaseRepo 沙箱租约表持久化（pieqi.db 内 sandbox_leases 表；由 internal/sandbox
// PersistentLeaseManager 消费）。SaveSandboxLeases 必须在单事务内替换整份计划并写 revision。
type SandboxLeaseRepo interface {
	ListSandboxLeases() (rows []SandboxLeaseRow, revision uint64, err error)
	SaveSandboxLeases(rows []SandboxLeaseRow, revision uint64) error
}

// Store 统一入口。Close 释放底层连接。
type Store interface {
	TaskRepo
	RequirementRepo
	ConversationRepo
	Close() error
}
