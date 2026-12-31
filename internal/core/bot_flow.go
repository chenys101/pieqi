package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// BotWebChannel 是 Web 对话的来源渠道标记（OriginChannel=web）。
// 与飞书同口径计入统计，不产生 debug 来源与统计隔离（AC-22.2）。
const BotWebChannel model.Channel = "web"

// BotWebAdminIdentity 是 Web 对话的管理员身份（AC-22.2：身份=管理员）。
const BotWebAdminIdentity = "admin"

// BotResolver 按 id 取机器人记录（生产实现为 *BotStore）。
type BotResolver interface {
	Get(id string) (model.Bot, bool)
}

// BotTurnHook 是会话续接入口（TK-06 的 Conversation/Topic 层在此落地）。
//
// 返回本轮要复用的 agent 会话 id（空 = 新会话）。接入会话层后，同一
// Conversation 的后续消息据此带上原 session_id 续接；当前 TK-04/05 只负责
// 「把入口挂上并让它流进 Task」，不实现会话与主题的存储。
type BotTurnHook func(botID, chatID, userID string) (resumeSessionID string)

// BotFlowConfig 注入 bot 对话入口的依赖。
type BotFlowConfig struct {
	Bots BotResolver
	// StartTask 启动已建好的任务（生产传 TaskRunner.Start）。
	// nil = 只登记任务不执行 —— 仅供单测断言建任务结果，避免真起 agent。
	StartTask func(ctx context.Context, task *model.Task)
	// Turn 会话续接入口；nil = 每条消息新会话（TK-06 前的现状）。
	Turn BotTurnHook
	// AppendTurn 会话层完整入口（39bcf023 生产接线）：记录 turn + 选 Topic +
	// 返回续接 session id；Replayed=true 时调用方不得建任务。nil = 回落 Turn。
	AppendTurn func(AppendTurnInput) (AppendTurnResult, error)
	// NewTopic /new 命令入口（关闭当前 active Topic）；nil = 命令回「未启用」。
	NewTopic func(botID, chatID, userID string) error
	// ListTopics /topics 命令入口（列出当前会话话题）；nil = 命令回「未启用」。
	ListTopics func(botID, chatID, userID string) ([]*model.Topic, error)
	// BindTurnTask 建任务后回填 Turn.TaskID（轨迹/上下文按会话关联任务）。
	BindTurnTask func(turnID, taskID string) error
	// TraceGate 结论闸门（TK-08）；nil = 不校验（默认 off）。
	// 只在**任务完成**的回执上生效：受理回执 / 审批通知不是结论，不经过闸门。
	TraceGate *TraceGate
	// Memory 记忆存储（P1-A）；nil = 不注入记忆（占位说明）。
	Memory *BotMemoryStore
	// MCP MCP 注册表（P1-B）；nil = 不注入 MCP 引导块。
	MCP *MCPRegistry

	// 以下为 Web 对话 / 独立调用入口所需依赖；Bridge.EnableBotFlow 会自动从
	// Bridge 补齐，不要求调用方显式传。Server 没有 Bridge 时按真实 store/runner 组装。
	Store           *TaskStore
	Runner          *TaskRunner
	Bus             *EventBus
	Admin           AdminBinding
	Logger          *zap.Logger
	Send            func(msg model.Message, text string)
	GlobalSysPrompt func() string
}

// BotErrorAction 是可操作错误卡里的修复入口（AC-22.5/22.6）。
type BotErrorAction struct {
	Label string `json:"label"`
	Route string `json:"route"`
}

// BotFlowResult 是一次 bot 对话入口处理的结构化结果。
// IM 路径只消费 Reply（发回原渠道）；Web 路径返回完整结构（含错误卡与任务信息）。
type BotFlowResult struct {
	Status         string          `json:"status,omitempty"` // accepted / replayed / rejected / ignored / error
	Code           string          `json:"code,omitempty"`
	Reply          string          `json:"reply,omitempty"`
	Error          string          `json:"error,omitempty"`
	Action         *BotErrorAction `json:"action,omitempty"`
	Task           *model.Task     `json:"task,omitempty"`
	ChatID         string          `json:"chat_id,omitempty"`
	ConversationID string          `json:"conversation_id,omitempty"`
	TopicID        string          `json:"topic_id,omitempty"`
	TurnID         string          `json:"turn_id,omitempty"`
	Replayed       bool            `json:"replayed,omitempty"`
}

// BotChatInput 是 Web 对话入口的一次发送请求。
type BotChatInput struct {
	BotID     string
	ChatID    string // 对话容器 id（Conversation 的 chat_id；空 = 默认 web-admin 会话）
	UserID    string // 空 = admin
	MessageID string
	Content   string
	Model     string // 可选按条覆盖模型
}

// BotDecisionInput 是一次审批决策（L2 允许/拒绝；L3 会引导 PWA）。
type BotDecisionInput struct {
	BotID      string
	ChatID     string
	UserID     string
	TaskID     string
	DecisionID string
	Choice     string // approve / deny（兼容 allow / reject）
	Source     model.TaskSource
}

// BotDecisionResult 是审批决策的结构化结果（IM 回执 / Web 内嵌审批卡共用口径）。
type BotDecisionResult struct {
	OK             bool            `json:"ok"`
	Code           string          `json:"code"` // approved / denied / settled / pwa_required / not_found / error
	Reply          string          `json:"reply,omitempty"`
	Error          string          `json:"error,omitempty"`
	TaskID         string          `json:"task_id,omitempty"`
	DecisionID     string          `json:"decision_id,omitempty"`
	AlreadySettled bool            `json:"already_settled,omitempty"`
	Action         *BotErrorAction `json:"action,omitempty"`
}

// BotFlow 是对话入口（IM 与 Web 共用）的唯一编排。
//
// 只做编排：准入 → 预检 → 幂等 → 建任务 → 启动。它**不**解析隧道命令
// （那一步在 Bridge.handlePieqiMessage 里先做，隧道命令优先级不变）。
type BotFlow struct {
	bridge *Bridge // IM 侧桥接（可选；独立 Server 组装时为 nil）

	bots         BotResolver
	start        func(ctx context.Context, task *model.Task)
	turn         BotTurnHook
	appendTurn   func(AppendTurnInput) (AppendTurnResult, error)
	newTopic     func(botID, chatID, userID string) error
	listTopics   func(botID, chatID, userID string) ([]*model.Topic, error)
	bindTurnTask func(turnID, taskID string) error
	gate         *TraceGate
	memory       *BotMemoryStore
	mcp          *MCPRegistry
	seen         *botMessageSeen

	store      *TaskStore
	runner     *TaskRunner
	bus        *EventBus
	admin      AdminBinding
	logger     *zap.Logger
	send       func(msg model.Message, text string)
	globalFunc func() string
}

// EnableBotFlow 打开 bot 对话入口。
// 由 main.go 在 BotStore 创建后调用；未调用时 IM 非命令消息保持原引导行为。
func (b *Bridge) EnableBotFlow(cfg BotFlowConfig) {
	if cfg.Bots == nil {
		return
	}
	if cfg.Store == nil && b.pieqi != nil {
		cfg.Store = b.pieqi.store
	}
	if cfg.Runner == nil && b.pieqi != nil {
		cfg.Runner = b.pieqi.runner
	}
	if cfg.Bus == nil && b.pieqi != nil {
		cfg.Bus = b.pieqi.bus
	}
	if cfg.Admin == nil {
		cfg.Admin = b.adminBinding
	}
	if cfg.Logger == nil {
		cfg.Logger = b.logger
	}
	b.bots = cfg.Bots
	b.botFlow = NewBotFlow(cfg)
	if b.botFlow != nil {
		b.botFlow.bridge = b
	}
}

// NewBotFlow 构造一个对话入口实例（IM 与 Web 共用同一套准入/建任务/审批规则）。
func NewBotFlow(cfg BotFlowConfig) *BotFlow {
	if cfg.Bots == nil {
		return nil
	}
	if cfg.Logger == nil {
		cfg.Logger = zap.NewNop()
	}
	return &BotFlow{
		bots:         cfg.Bots,
		start:        cfg.StartTask,
		turn:         cfg.Turn,
		appendTurn:   cfg.AppendTurn,
		newTopic:     cfg.NewTopic,
		listTopics:   cfg.ListTopics,
		bindTurnTask: cfg.BindTurnTask,
		gate:         cfg.TraceGate,
		memory:       cfg.Memory,
		mcp:          cfg.MCP,
		store:        cfg.Store,
		runner:       cfg.Runner,
		bus:          cfg.Bus,
		admin:        cfg.Admin,
		logger:       cfg.Logger,
		send:         cfg.Send,
		globalFunc:   cfg.GlobalSysPrompt,
		seen:         newBotMessageSeen(),
	}
}

// BotFlow 返回 Bridge 上的对话入口实例（nil = 未启用）。
func (b *Bridge) BotFlow() *BotFlow {
	if b == nil {
		return nil
	}
	return b.botFlow
}

// BotChat 供 Web / API 入口复用同一条 bot_flow（OriginChannel=web）。
func (b *Bridge) BotChat(in BotChatInput) BotFlowResult {
	if b == nil || b.botFlow == nil {
		return BotFlowResult{
			Status: "error", Code: "bot_flow_unavailable", Error: "bot 对话入口未启用",
		}
	}
	return b.botFlow.HandleWebChat(in)
}

// BotDecision 供 IM 命令与 Web 内嵌审批卡复用同一套审批幂等口径。
func (b *Bridge) BotDecision(in BotDecisionInput) BotDecisionResult {
	if b == nil || b.botFlow == nil {
		return BotDecisionResult{Code: "error", Error: "bot 对话入口未启用"}
	}
	return b.botFlow.Decide(in)
}

func (f *BotFlow) log() *zap.Logger {
	if f.logger != nil {
		return f.logger
	}
	if f.bridge != nil && f.bridge.logger != nil {
		return f.bridge.logger
	}
	return zap.NewNop()
}

func (f *BotFlow) taskStore() *TaskStore {
	if f.store != nil {
		return f.store
	}
	if f.bridge != nil && f.bridge.pieqi != nil {
		return f.bridge.pieqi.store
	}
	return nil
}

func (f *BotFlow) taskRunner() *TaskRunner {
	if f.runner != nil {
		return f.runner
	}
	if f.bridge != nil && f.bridge.pieqi != nil {
		return f.bridge.pieqi.runner
	}
	return nil
}

func (f *BotFlow) eventBus() *EventBus {
	if f.bus != nil {
		return f.bus
	}
	if f.bridge != nil && f.bridge.pieqi != nil {
		return f.bridge.pieqi.bus
	}
	return nil
}

func (f *BotFlow) adminBinding() AdminBinding {
	if f.admin != nil {
		return f.admin
	}
	if f.bridge != nil {
		return f.bridge.adminBinding
	}
	return nil
}

// botMessageSeen 是 message_id 幂等占位（AC-2.3）。
//
// 内存去重而不是落盘：真正的幂等键最终属于会话层的 turns 唯一约束
// （design §5.3 `UNIQUE(conversation_id, message_id)`，TK-06）。本票先把
// 「重复投递不重复建任务」这条行为立住，重启丢失去重窗口是已知降级。
type botMessageSeen struct {
	mu  sync.Mutex
	at  map[string]time.Time
	ttl time.Duration
	max int
}

func newBotMessageSeen() *botMessageSeen {
	return &botMessageSeen{
		at:  make(map[string]time.Time),
		ttl: 10 * time.Minute,
		max: 4096,
	}
}

// seenBefore 报告该 message_id 是否已处理过；首次出现时登记。
// 空 id 无法去重（老路径 / 渠道未给 id），按「未见过」处理。
func (s *botMessageSeen) seenBefore(id string, now time.Time) bool {
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.at == nil {
		s.at = make(map[string]time.Time)
	}
	if _, ok := s.at[id]; ok {
		return true
	}
	if len(s.at) >= s.max {
		s.pruneUnlocked(now)
	}
	s.at[id] = now
	return false
}

// forget 撤销一次 seenBefore 的登记。建任务失败时调用，否则这次投递会被
// 当成「已处理」吞掉，用户重发（同 message_id）也再建不出任务。
func (s *botMessageSeen) forget(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	delete(s.at, id)
	s.mu.Unlock()
}

// pruneUnlocked 先清过期项；仍然超限时按时间淘汰最旧的一条（保证集合有界）。
func (s *botMessageSeen) pruneUnlocked(now time.Time) {
	oldestID, oldestAt := "", now
	for id, t := range s.at {
		if now.Sub(t) > s.ttl {
			delete(s.at, id)
			continue
		}
		if t.Before(oldestAt) {
			oldestID, oldestAt = id, t
		}
	}
	if len(s.at) >= s.max && oldestID != "" {
		delete(s.at, oldestID)
	}
}

const (
	// botReplyLegacyGuide 没有可解析的机器人（BotID 空 / 绑定已删除）时的引导语，
	// 与改造前 handlePieqiMessage 的非命令回复一致（老路径保持现状）。
	botReplyLegacyGuide = "💡 请在 PWA 新建任务（选择项目 + 填写描述），任务进展会推送到这里。"

	// botReplyNotConfigured 含「未配置」字样（AC-2.2 判据）。
	botReplyNotConfigured = "尚未配置执行参数（Agent / 项目路径），请先在设置页为该机器人配置后再试。"

	// botReplyPathInvalid 配置了路径但目录不可用：与「未配置」区分，否则用户
	// 会去设置页改一个已经填好的值（真正的问题是目录被删/挪走）。
	botReplyPathInvalid = "配置的项目路径不存在或不是目录，请到设置页修改后再试。"

	// botReplyUnauthorized 含「未授权」字样（AC-3.1 判据）。
	botReplyUnauthorized = "未授权使用：你不在该机器人的允许用户名单内。"

	botReplyAccepted = "已受理，任务已开始执行。结果会推送到本会话。"
)

// handle 处理一条非隧道命令的 IM 消息（原 Bridge 路径，保持既有回复行为）。
//
// 顺序固定（UC-3 主流程）：空文本忽略 → 群聊需 @ → 白名单（管理员绑定豁免）
// → 执行配置预检 → message_id 幂等 → 建任务 → 启动。
func (f *BotFlow) handle(msg model.Message, content string) {
	res := f.HandleMessage(msg, content)
	if res.Reply == "" {
		return
	}
	if res.Status == "ignored" {
		return
	}
	f.sendReply(msg, res.Reply)
}

// HandleMessage 处理一条任意渠道的 bot 消息，返回结构化结果（不发 IM 回执）。
func (f *BotFlow) HandleMessage(msg model.Message, content string) BotFlowResult {
	return f.handleMessage(msg, content, "")
}

// HandleWebChat 是 Web 对话入口：与 IM 同一条 bot_flow（OriginChannel=web、
// 身份=管理员、同规则、按 Conversation/Topic/Turn 续接）。
func (f *BotFlow) HandleWebChat(in BotChatInput) BotFlowResult {
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return BotFlowResult{Status: "rejected", Code: "empty_message", Error: "message 不能为空", Reply: "message 不能为空"}
	}
	chatID := strings.TrimSpace(in.ChatID)
	if chatID == "" {
		chatID = "web-" + BotWebAdminIdentity
	}
	userID := strings.TrimSpace(in.UserID)
	if userID == "" {
		userID = BotWebAdminIdentity
	}
	msg := model.Message{
		Channel:    BotWebChannel,
		BotID:      in.BotID,
		ChatID:     chatID,
		UserID:     userID,
		Content:    content,
		ChatType:   "p2p",
		MentionBot: true,
		MessageID:  strings.TrimSpace(in.MessageID),
	}
	res := f.handleMessage(msg, content, strings.TrimSpace(in.Model))
	res.ChatID = chatID
	// Web 没有 IM sender；错误统一进 Error 字段方便错误卡渲染（Reply 仍保留人读文案）。
	if res.Error == "" && res.Status != "accepted" && res.Status != "replayed" && res.Reply != "" {
		res.Error = res.Reply
	}
	return res
}

func (f *BotFlow) handleMessage(msg model.Message, content, modelOverride string) BotFlowResult {
	if content == "" {
		return BotFlowResult{Status: "ignored", Code: "empty_message"} // 空文本 / 纯 @：忽略，不回复
	}
	// 群聊未 @ 机器人不响应（避免群内噪音；AC-3.3）。
	if msg.ChatType == "group" && !msg.MentionBot {
		return BotFlowResult{Status: "ignored", Code: "not_mentioned"}
	}

	bot, ok := f.bots.Get(msg.BotID)
	if msg.BotID == "" || !ok {
		if msg.BotID != "" {
			f.log().Warn("bot not found for message; fall back to guide",
				zap.String("bot_id", msg.BotID), zap.String("chat_id", msg.ChatID))
		}
		return BotFlowResult{
			Status: "rejected", Code: "bot_not_found",
			Reply: botReplyLegacyGuide, Error: botReplyLegacyGuide,
			Action: &BotErrorAction{Label: "查看员工列表", Route: "/employees"},
		}
	}

	if !f.authorizedFor(bot, msg.UserID, msg.Channel) {
		f.log().Info("bot message rejected: user not allowed",
			zap.String("bot", bot.ID), zap.String("user_id", msg.UserID))
		return BotFlowResult{
			Status: "rejected", Code: "unauthorized",
			Reply: botReplyUnauthorized, Error: botReplyUnauthorized,
			Action: &BotErrorAction{Label: "查看员工配置", Route: "/employees"},
		}
	}

	// 停用员工不建任务（39bcf023 F4.1 启停）。
	if bot.Disabled {
		msgText := "该员工已停用：请到员工管理台启用后再试。"
		return BotFlowResult{
			Status: "rejected", Code: "bot_disabled", Reply: msgText, Error: msgText,
			Action: &BotErrorAction{Label: "启用员工", Route: "/employees?tab=config&bot=" + bot.ID},
		}
	}

	cfg := bot.ExecConfig
	if strings.TrimSpace(cfg.Agent) == "" || strings.TrimSpace(cfg.ProjectPath) == "" {
		return BotFlowResult{
			Status: "rejected", Code: "not_configured",
			Reply: botReplyNotConfigured, Error: botReplyNotConfigured,
			Action: &BotErrorAction{Label: "去配置员工", Route: "/employees?tab=config&bot=" + bot.ID},
		}
	}

	absPath, ok := f.resolveProjectPath(bot)
	if !ok {
		return BotFlowResult{
			Status: "rejected", Code: "project_path_invalid",
			Reply: botReplyPathInvalid, Error: botReplyPathInvalid,
			Action: &BotErrorAction{Label: "修改项目路径", Route: "/employees?tab=config&bot=" + bot.ID},
		}
	}

	// 幂等：同一 message_id 重推只建一条任务（AC-2.3）。
	if f.seen.seenBefore(msg.MessageID, time.Now()) {
		f.log().Debug("duplicate bot message ignored",
			zap.String("message_id", msg.MessageID), zap.String("bot", bot.ID))
		return BotFlowResult{Status: "ignored", Code: "duplicate_message"}
	}

	store := f.taskStore()
	if store == nil {
		f.log().Warn("bot flow enabled without pieqi task store")
		f.seen.forget(msg.MessageID)
		errText := "任务系统未启用，无法建任务。"
		return BotFlowResult{Status: "error", Code: "task_store_unavailable", Reply: errText, Error: errText}
	}

	// 会话续接入口：优先会话层 AppendTurn（记 turn + 选 Topic + 幂等），
	// 未接线时回落旧 Turn hook（每条消息新会话）。
	sessionID := ""
	conversationID := ""
	topicID := ""
	turnID := ""
	if f.appendTurn != nil {
		res, err := f.appendTurn(AppendTurnInput{
			BotID: bot.ID, ChatID: msg.ChatID, UserID: msg.UserID,
			MessageID: msg.MessageID, Text: content,
			ConversationEnabled: bot.ExecConfig.ConversationEnabled,
		})
		if err != nil {
			f.log().Warn("bot append turn failed; fallback new session",
				zap.String("bot", bot.ID), zap.Error(err))
		} else {
			if res.Replayed {
				// 会话层幂等：同 message_id 不重复建任务。
				out := BotFlowResult{
					Status: "replayed", Code: "replayed", Replayed: true,
				}
				if res.Conversation != nil {
					out.ConversationID = res.Conversation.ID
				}
				if res.Topic != nil {
					out.TopicID = res.Topic.ID
				}
				if res.Turn != nil {
					out.TurnID = res.Turn.ID
					if res.Turn.TaskID != "" {
						if tk, ok := store.Get(res.Turn.TaskID); ok {
							out.Task = tk
						}
					}
				}
				return out
			}
			sessionID = res.ResumeSessionID
			if res.Conversation != nil {
				conversationID = res.Conversation.ID
			}
			if res.Topic != nil {
				topicID = res.Topic.ID
			}
			if res.Turn != nil {
				turnID = res.Turn.ID
			}
		}
	} else if f.turn != nil {
		sessionID = f.turn(bot.ID, msg.ChatID, msg.UserID)
	}

	// 提示词块注入（L1 全局 + L3 员工 + CTX 发送者 + 记忆数据），与预览 API 同源（AC-4.1 / AC-10.1 / B2）。
	ownerKey := NormalizeOwnerKey(string(msg.Channel), msg.UserID)
	senderCtx := BotSenderContext{
		Channel: string(msg.Channel), ChatType: msg.ChatType,
		SenderID: msg.UserID, At: time.Now(),
	}
	blocks := BotPromptBlocks(f.globalSysPrompt(), bot, senderCtx, BotPromptScope{
		OwnerKey: ownerKey, Identity: msg.UserID, ConversationID: conversationID,
		Channel: string(msg.Channel), ChatType: msg.ChatType,
		Source: "bot_flow", Memory: f.memory,
		MCPServers: f.mcp.BoundServers(bot),
	})

	taskModel := strings.TrimSpace(bot.ExecConfig.Model)
	if modelOverride != "" {
		taskModel = modelOverride
	}
	task := &model.Task{
		Source:          model.SourceIM,
		Agent:           strings.TrimSpace(bot.ExecConfig.Agent),
		Model:           taskModel,
		ProjectID:       ProjectIDFromPath(absPath),
		ProjectPath:     absPath,
		WorktreePath:    absPath, // 在项目内执行：直接 cwd=ProjectPath，不建 worktree（AC-4.1）
		ClaudeSessionID: sessionID,
		Prompt:          AssembleBotPrompt(blocks, content),
		OriginChannel:   string(msg.Channel),
		OriginChatID:    msg.ChatID,
		OriginIdentity:  msg.UserID,
		OriginBotID:     bot.ID,
		OriginMessageID: msg.MessageID,
		SandboxMode:     SandboxModeForBot(bot),
		Events: []model.TaskEvent{{
			Type: model.EventUser, Text: content, Seq: 1, At: time.Now(),
		}},
	}
	// Phase 2：沙箱 bot 任务尝试认领预热池（project_root 布局；lease_id=task_id）；
	// 未命中/失败走原有冷启动链，不阻塞建任务。
	runner := f.taskRunner()
	var claimedLeaseID string
	if task.SandboxMode == model.SandboxModeSandbox && runner != nil {
		if lease, ok := runner.TryClaimPooledSandboxTask(context.Background(), PoolClaimInput{
			ProjectPath: absPath,
			Worktree:    false,
			Agent:       strings.TrimSpace(bot.ExecConfig.Agent),
			Model:       taskModel,
		}); ok {
			claimedLeaseID = lease.LeaseID
			task.ID = lease.LeaseID
			task.LogicalTaskID = lease.LeaseID
			if wp := strings.TrimSpace(lease.WorktreePath); wp != "" {
				task.WorktreePath = wp
			}
		}
	}
	created, err := store.Create(task)
	if err != nil {
		if claimedLeaseID != "" && runner != nil {
			runner.AbortPooledClaim(context.Background(), claimedLeaseID, "task_create_failed")
		}
		f.log().Error("bot task create failed",
			zap.String("bot", bot.ID), zap.Error(err))
		f.seen.forget(msg.MessageID) // 未建成不算「已处理」，允许重试
		msgText := "建任务失败：" + err.Error()
		return BotFlowResult{
			Status: "error", Code: "create_failed", Reply: msgText, Error: msgText,
			Action: &BotErrorAction{Label: "查看员工配置", Route: "/employees?tab=config&bot=" + bot.ID},
		}
	}
	if turnID != "" && f.bindTurnTask != nil {
		if err := f.bindTurnTask(turnID, created.ID); err != nil {
			f.log().Warn("bind turn task failed",
				zap.String("turn", turnID), zap.String("task", created.ID), zap.Error(err))
		}
	}
	if bus := f.eventBus(); bus != nil {
		bus.Publish(Event{Type: "task_created", TaskID: created.ID, Task: created})
	}
	if f.start != nil {
		// 任务生命周期独立于 IM 消息：用 Background 派生（同 TaskRunner.Start 的约定）。
		f.start(context.Background(), created)
	}
	// 异步生成一句话标题（大模型摘要，只概括用户消息）：与手工建任务同入口，不阻塞建任务；
	// 沙箱任务在终态（租约已物化）后由 transition 钩子再触发。
	if r := f.taskRunner(); r != nil {
		r.GenerateTitleAsync(created.ID)
	}
	f.log().Info("bot task created",
		zap.String("task", created.ID), zap.String("bot", bot.ID),
		zap.String("channel", string(msg.Channel)),
		zap.String("project", created.ProjectPath))
	return BotFlowResult{
		Status:         "accepted",
		Code:           "accepted",
		Reply:          botReplyAccepted,
		Task:           created,
		ConversationID: conversationID,
		TopicID:        topicID,
		TurnID:         turnID,
	}
}

// globalSysPrompt 取全局系统提示词（L1 块来源）；未接线时为空。
func (f *BotFlow) globalSysPrompt() string {
	if f.globalFunc != nil {
		return f.globalFunc()
	}
	if r := f.taskRunner(); r != nil {
		return r.GlobalSysPrompt()
	}
	return ""
}

// SandboxModeForBot 按 Bot 沙箱开关写任务快照（D2 默认关；AC-3.1）。
func SandboxModeForBot(bot model.Bot) model.SandboxMode {
	if bot.ExecConfig.Sandbox {
		return model.SandboxModeSandbox
	}
	return ""
}

// authorized 判定发送者是否可用该机器人。
// 管理员绑定豁免：特权归属于绑定的飞书账号（人），管理员不受 allowed_users 限制；
// 其余用户必须落在白名单内。空名单 = 无人可用（默认拒绝，intent U-1）。
func (f *BotFlow) authorized(bot model.Bot, userID string) bool {
	return f.authorizedFor(bot, userID, "")
}

// authorizedFor 在 authorized 基础上加入 Web 管理员身份（Web 对话身份=管理员）。
func (f *BotFlow) authorizedFor(bot model.Bot, userID string, ch model.Channel) bool {
	if userID == "" {
		return false
	}
	if ch == BotWebChannel && userID == BotWebAdminIdentity {
		return true
	}
	if adm := f.adminBinding(); adm != nil && adm.Match(userID) {
		return true
	}
	for _, u := range bot.ExecConfig.AllowedUsers {
		if strings.TrimSpace(u) == userID {
			return true
		}
	}
	return false
}

// resolveProjectPath 把执行配置里的 ProjectPath 解析成绝对目录并确认可用。
// 不存在 / 不是目录一律拒绝 —— 绝不回落服务进程 cwd。
func (f *BotFlow) resolveProjectPath(bot model.Bot) (string, bool) {
	abs, err := filepath.Abs(filepath.Clean(bot.ExecConfig.ProjectPath))
	if err != nil {
		return "", false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		f.log().Warn("bot exec config project path invalid",
			zap.String("bot", bot.ID), zap.String("path", abs), zap.Error(err))
		return "", false
	}
	return abs, true
}

// sendReply 回复到消息来源会话（IM 群聊带 @ 提问者，AC-3.4）。
func (f *BotFlow) sendReply(msg model.Message, text string) {
	if f.send != nil {
		f.send(msg, text)
		return
	}
	if f.bridge == nil {
		return
	}
	target := model.ReplyTarget{ChatID: msg.ChatID}
	if msg.ChatType == "group" && msg.UserID != "" {
		target.MentionUserID = msg.UserID
	}
	f.bridge.replyTo(msg, target, text)
}

// Decide 执行一次审批决策（L2 允许/拒绝；L3 / choice 引导 PWA；
// 重复 approve/deny 幂等成功，不报 no pending）。
func (f *BotFlow) Decide(in BotDecisionInput) BotDecisionResult {
	store := f.taskStore()
	runner := f.taskRunner()
	if store == nil || runner == nil {
		return BotDecisionResult{Code: "error", Error: "任务系统未启用，命令不可用。", Reply: "任务系统未启用，命令不可用。"}
	}
	choice := strings.ToLower(strings.TrimSpace(in.Choice))
	switch choice {
	case "approve", "allow", "allow_once", "approve_once", "批准", "允许":
		choice = "approve"
	case "deny", "reject", "拒绝":
		choice = "deny"
	default:
		msgText := fmt.Sprintf("无效的审批动作 %q（应为 approve 或 deny）", in.Choice)
		return BotDecisionResult{Code: "invalid_choice", Error: msgText, Reply: msgText}
	}
	source := in.Source
	if source == "" {
		source = model.SourceHTTP
	}

	task, lookup := f.findDecisionTask(store, in)
	if task == nil {
		msgText := "本会话当前没有待决审批。"
		if strings.TrimSpace(in.TaskID) != "" {
			msgText = "本会话找不到任务 " + strings.TrimSpace(in.TaskID) + " 的待决审批。"
		}
		return BotDecisionResult{
			Code: "not_found", Error: msgText, Reply: msgText,
			Action: &BotErrorAction{Label: "查看待审批任务", Route: "/dashboard"},
		}
	}
	taskID := task.ID
	out := BotDecisionResult{TaskID: taskID}

	// 显式 decision id 优先；否则用当前待决决策。
	wantDecisionID := strings.TrimSpace(in.DecisionID)
	cd := task.CurrentDecision
	if wantDecisionID == "" && cd != nil {
		wantDecisionID = cd.ID
	}
	out.DecisionID = wantDecisionID

	// 幂等：已 settled（内存 PermissionWire）或已有该决策的干预记录（落盘，重启后仍幂等）。
	if wantDecisionID != "" && (runner.DecisionSettled(taskID, wantDecisionID) || interventionSettled(task, wantDecisionID)) {
		msgText := fmt.Sprintf("任务 #%s 的该决策已处理过，无需重复批准。", shortID(taskID))
		return BotDecisionResult{
			OK: true, Code: "settled", AlreadySettled: true,
			Reply: msgText, TaskID: taskID, DecisionID: wantDecisionID,
		}
	}

	// 指定了与当前卡不同的决策 id：不是这张卡，也不在 settled 表里 → 找不到。
	if cd == nil {
		msgText := fmt.Sprintf("任务 #%s 当前没有待决决策。", shortID(taskID))
		return BotDecisionResult{
			Code: "no_pending", Error: msgText, Reply: msgText,
			TaskID: taskID, DecisionID: wantDecisionID,
			Action: &BotErrorAction{Label: "查看任务", Route: "/tasks/" + taskID},
		}
	}
	if wantDecisionID != "" && cd.ID != wantDecisionID {
		msgText := "找不到决策 " + wantDecisionID + " 的待决审批。"
		return BotDecisionResult{Code: "not_found", Error: msgText, Reply: msgText, TaskID: taskID, DecisionID: wantDecisionID}
	}
	if cd.Kind == model.DecisionKindChoice {
		msgText := fmt.Sprintf("任务 #%s 是选项类决策，文字不可批：请打开 PWA 选择选项。", shortID(taskID))
		return BotDecisionResult{
			Code: "pwa_required", Error: msgText, Reply: msgText,
			TaskID: taskID, DecisionID: cd.ID,
			Action: &BotErrorAction{Label: "打开 PWA 选择选项", Route: "/tasks/" + taskID},
		}
	}
	if cd.Risk == model.RiskL3 {
		msgText := fmt.Sprintf("任务 #%s 是 L3 破坏性操作，文字审批不可豁免：请打开 PWA 人工处理。", shortID(taskID))
		return BotDecisionResult{
			Code: "pwa_required", Error: msgText, Reply: msgText,
			TaskID: taskID, DecisionID: cd.ID,
			Action: &BotErrorAction{Label: "打开 PWA 人工审批", Route: "/tasks/" + taskID},
		}
	}

	// 若显式 task 未处于 waiting_input（例如已经被批/拒后状态已回 running），
	// 上面的 settled 检查已覆盖；走到这里仍调用 Intervene，由它给出权威结论。
	_ = lookup
	iv := model.Intervention{
		TaskID: taskID, Kind: "decision", DecisionID: cd.ID,
		Choice: choice, Source: source,
	}
	if err := runner.Intervene(taskID, iv); err != nil {
		if runner.DecisionSettled(taskID, cd.ID) || interventionSettled(task, cd.ID) ||
			strings.Contains(err.Error(), "已经处理过了") {
			msgText := fmt.Sprintf("任务 #%s 的该决策已处理过，无需重复批准。", shortID(taskID))
			return BotDecisionResult{
				OK: true, Code: "settled", AlreadySettled: true,
				Reply: msgText, TaskID: taskID, DecisionID: cd.ID,
			}
		}
		msgText := fmt.Sprintf("任务 #%s 审批失败：%s", shortID(taskID), err.Error())
		return BotDecisionResult{
			Code: "error", Error: msgText, Reply: msgText,
			TaskID: taskID, DecisionID: cd.ID,
			Action: &BotErrorAction{Label: "查看任务", Route: "/tasks/" + taskID},
		}
	}
	verb, code := "已批准", "approved"
	if choice == "deny" {
		verb, code = "已拒绝", "denied"
	}
	summary := cd.Summary
	if summary == "" {
		summary = cd.ToolName
	}
	msgText := fmt.Sprintf("%s任务 #%s：%s", verb, shortID(taskID), summary)
	if choice == "deny" {
		// F-2：部分 agent（codebuddy）拒绝审批 = 取消整个 prompt，本轮任务会随之结束；
		// 先给预期，免得用户以为拒绝了还能继续跑。
		msgText = fmt.Sprintf("%s任务 #%s：%s（部分 agent 会因此结束本轮，任务转为已取消；需要继续请重新发消息）",
			verb, shortID(taskID), summary)
	}
	return BotDecisionResult{
		OK: true, Code: code, Reply: msgText, TaskID: taskID, DecisionID: cd.ID,
	}
}

// findDecisionTask 按显式 task id（全量或前缀）或同会话最近待决任务定位。
func (f *BotFlow) findDecisionTask(store *TaskStore, in BotDecisionInput) (*model.Task, bool) {
	if store == nil {
		return nil, false
	}
	matchesScope := func(t *model.Task) bool {
		if in.BotID != "" && t.OriginBotID != "" && t.OriginBotID != in.BotID {
			return false
		}
		if in.ChatID != "" && t.OriginChatID != in.ChatID {
			return false
		}
		return true
	}
	want := strings.ToLower(strings.TrimSpace(in.TaskID))
	if want != "" {
		var prefixHit *model.Task
		for _, t := range store.List() {
			if t == nil || !matchesScope(t) {
				continue
			}
			if t.ID == in.TaskID || t.ID == want {
				return t, true
			}
			if strings.HasPrefix(strings.ToLower(t.ID), want) {
				if prefixHit == nil || t.UpdatedAt.After(prefixHit.UpdatedAt) {
					prefixHit = t
				}
			}
		}
		if prefixHit != nil {
			return prefixHit, true
		}
		return nil, false
	}
	pending := func(t *model.Task) bool {
		return t.Status == model.TaskWaitingInput && t.CurrentDecision != nil
	}
	var hit *model.Task
	for _, t := range store.List() {
		if t == nil || !matchesScope(t) || !pending(t) {
			continue
		}
		if hit == nil || t.UpdatedAt.After(hit.UpdatedAt) {
			hit = t
		}
	}
	return hit, hit != nil
}

// interventionSettled 该任务是否已经对同一决策记录过 intervene（落盘幂等判据）。
func interventionSettled(t *model.Task, decisionID string) bool {
	if t == nil || decisionID == "" {
		return false
	}
	for _, iv := range t.Interventions {
		if iv.Kind == "decision" && iv.DecisionID == decisionID && (iv.Choice == "approve" || iv.Choice == "deny" ||
			strings.Contains(iv.Choice, "approve")) {
			return true
		}
	}
	return false
}

// gateConclusion 对**任务完成**的回执执行 trace 闸门（TK-08 / AC-4.2～4.4）。
//
// 输入 text 是 TaskRunner 组装好的终态通知（"✅ 任务完成 #id\n\n<截断后的 output>"）。
// 闸门要看完整回答 —— trace 块通常在末尾，用截断文本会被误判为「未附 trace」，
// 所以这里对 task.Output 判定，前缀（第一行）沿用原通知，正文换成闸门结果。
//
// 非完成态（审批 / 失败通知）不是结论，原样返回。
func (f *BotFlow) gateConclusion(task *model.Task, text string) string {
	if f == nil || f.gate == nil || task == nil || task.Status != model.TaskCompleted {
		return text
	}
	if strings.TrimSpace(task.Output) == "" {
		return text
	}
	head := text
	if i := strings.Index(text, "\n\n"); i >= 0 {
		head = text[:i]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out := f.gate.Apply(ctx, task.ProjectPath, task.Output)
	switch {
	case out.Blocked:
		// 可观测（requirement §4）：拦截要能解释「为什么没回答」。
		f.log().Warn("trace gate blocked conclusion",
			zap.String("task", task.ID),
			zap.String("project", task.ProjectPath),
			zap.String("mode", string(f.gate.Mode)),
			zap.String("reason", out.Reason))
		return out.Text
	case out.Marked:
		f.log().Info("trace gate marked conclusion",
			zap.String("task", task.ID),
			zap.String("mode", string(f.gate.Mode)),
			zap.String("reason", out.Reason))
		return head + "\n\n" + out.Text
	default:
		return text
	}
}

// ProjectIDFromPath 从项目绝对路径派生稳定的 project id（分组与并发限流用）。
// 与 api.deriveProjectID 同口径：取最后一段目录名，空则 "custom"。
//
// 放在 core 是因为 IM 建任务与 HTTP 建任务必须给出**同一个** project id，
// 否则同一项目在侧栏会被分成两组（api 侧改为调用本函数，单一口径）。
func ProjectIDFromPath(absPath string) string {
	base := filepath.Base(absPath)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "custom"
	}
	return base
}
