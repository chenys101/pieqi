package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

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
	// TraceGate 结论闸门（TK-08）；nil = 不校验（默认 off）。
	// 只在**任务完成**的回执上生效：受理回执 / 审批通知不是结论，不经过闸门。
	TraceGate *TraceGate
	// Memory 记忆存储（P1-A）；nil = 不注入记忆（占位说明）。
	Memory *BotMemoryStore
	// MCP MCP 注册表（P1-B）；nil = 不注入 MCP 引导块。
	MCP *MCPRegistry
}

// botFlow 是 IM「一句话建任务」的唯一新增入口。
//
// 只做编排：准入 → 预检 → 幂等 → 建任务 → 启动。它**不**解析隧道命令
// （那一步在 Bridge.handlePieqiMessage 里先做，隧道命令优先级不变）。
type botFlow struct {
	bridge     *Bridge
	bots       BotResolver
	start      func(ctx context.Context, task *model.Task)
	turn       BotTurnHook
	appendTurn func(AppendTurnInput) (AppendTurnResult, error)
	newTopic   func(botID, chatID, userID string) error
	listTopics func(botID, chatID, userID string) ([]*model.Topic, error)
	gate       *TraceGate
	memory     *BotMemoryStore
	mcp        *MCPRegistry
	seen       *botMessageSeen
}

// EnableBotFlow 打开 bot 对话入口。
// 由 main.go 在 BotStore 创建后调用；未调用时 IM 非命令消息保持原引导行为。
func (b *Bridge) EnableBotFlow(cfg BotFlowConfig) {
	if cfg.Bots == nil {
		return
	}
	b.bots = cfg.Bots
	b.botFlow = &botFlow{
		bridge:     b,
		bots:       cfg.Bots,
		start:      cfg.StartTask,
		turn:       cfg.Turn,
		appendTurn: cfg.AppendTurn,
		newTopic:   cfg.NewTopic,
		listTopics: cfg.ListTopics,
		gate:       cfg.TraceGate,
		memory:     cfg.Memory,
		mcp:        cfg.MCP,
		seen:       newBotMessageSeen(),
	}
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

// handle 处理一条非隧道命令的 IM 消息。
//
// 顺序固定（UC-3 主流程）：空文本忽略 → 群聊需 @ → 白名单（管理员绑定豁免）
// → 执行配置预检 → message_id 幂等 → 建任务 → 启动。
func (f *botFlow) handle(msg model.Message, content string) {
	if content == "" {
		return // 空文本 / 纯 @：忽略，不回复
	}
	// 群聊未 @ 机器人不响应（避免群内噪音；AC-3.3）。
	if msg.ChatType == "group" && !msg.MentionBot {
		return
	}

	bot, ok := f.bots.Get(msg.BotID)
	if msg.BotID == "" || !ok {
		if msg.BotID != "" {
			f.bridge.logger.Warn("bot not found for message; fall back to guide",
				zap.String("bot_id", msg.BotID), zap.String("chat_id", msg.ChatID))
		}
		f.bridge.reply(msg, botReplyLegacyGuide)
		return
	}

	if !f.authorized(bot, msg.UserID) {
		f.bridge.logger.Info("bot message rejected: user not allowed",
			zap.String("bot", bot.ID), zap.String("user_id", msg.UserID))
		f.reply(msg, botReplyUnauthorized)
		return
	}

	// 停用员工不建任务（39bcf023 F4.1 启停）。
	if bot.Disabled {
		f.reply(msg, "该员工已停用：请到员工管理台启用后再试。")
		return
	}

	cfg := bot.ExecConfig
	if strings.TrimSpace(cfg.Agent) == "" || strings.TrimSpace(cfg.ProjectPath) == "" {
		f.reply(msg, botReplyNotConfigured)
		return
	}

	absPath, ok := f.resolveProjectPath(bot)
	if !ok {
		f.reply(msg, botReplyPathInvalid)
		return
	}

	// 幂等：同一 message_id 重推只建一条任务（AC-2.3）。
	if f.seen.seenBefore(msg.MessageID, time.Now()) {
		f.bridge.logger.Debug("duplicate bot message ignored",
			zap.String("message_id", msg.MessageID), zap.String("bot", bot.ID))
		return
	}

	pm := f.bridge.pieqi
	if pm == nil || pm.store == nil {
		f.bridge.logger.Warn("bot flow enabled without pieqi task store")
		f.seen.forget(msg.MessageID)
		return
	}

	// 会话续接入口：优先会话层 AppendTurn（记 turn + 选 Topic + 幂等），
	// 未接线时回落旧 Turn hook（每条消息新会话）。
	sessionID := ""
	conversationID := ""
	if f.appendTurn != nil {
		res, err := f.appendTurn(AppendTurnInput{
			BotID: bot.ID, ChatID: msg.ChatID, UserID: msg.UserID,
			MessageID: msg.MessageID, Text: content,
			ConversationEnabled: bot.ExecConfig.ConversationEnabled,
		})
		if err != nil {
			f.bridge.logger.Warn("bot append turn failed; fallback new session",
				zap.String("bot", bot.ID), zap.Error(err))
		} else {
			if res.Replayed {
				return // 会话层幂等：同 message_id 不重复建任务
			}
			sessionID = res.ResumeSessionID
			if res.Conversation != nil {
				conversationID = res.Conversation.ID
			}
		}
	} else if f.turn != nil {
		sessionID = f.turn(bot.ID, msg.ChatID, msg.UserID)
	}

	// 提示词块注入（L1 全局 + L3 员工 + CTX 发送者 + 记忆数据），与预览 API 同源（AC-4.1 / AC-10.1 / B2）。
	ownerKey := NormalizeOwnerKey(string(msg.Channel), msg.UserID)
	blocks := BotPromptBlocks(f.globalSysPrompt(), bot, BotSenderContext{
		Channel: string(msg.Channel), ChatType: msg.ChatType,
		SenderID: msg.UserID, At: time.Now(),
	}, BotPromptScope{
		OwnerKey: ownerKey, Identity: msg.UserID, ConversationID: conversationID,
		Channel: string(msg.Channel), ChatType: msg.ChatType,
		Source: "bot_flow", Memory: f.memory,
		MCPServers: f.mcp.BoundServers(bot),
	})

	task := &model.Task{
		Source:          model.SourceIM,
		Agent:           strings.TrimSpace(bot.ExecConfig.Agent),
		Model:           strings.TrimSpace(bot.ExecConfig.Model),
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
	var claimedLeaseID string
	if task.SandboxMode == model.SandboxModeSandbox && pm.runner != nil {
		if lease, ok := pm.runner.TryClaimPooledSandboxTask(context.Background(), PoolClaimInput{
			ProjectPath: absPath,
			Worktree:    false,
			Agent:       strings.TrimSpace(bot.ExecConfig.Agent),
			Model:       strings.TrimSpace(bot.ExecConfig.Model),
		}); ok {
			claimedLeaseID = lease.LeaseID
			task.ID = lease.LeaseID
			task.LogicalTaskID = lease.LeaseID
			if wp := strings.TrimSpace(lease.WorktreePath); wp != "" {
				task.WorktreePath = wp
			}
		}
	}
	created, err := pm.store.Create(task)
	if err != nil {
		if claimedLeaseID != "" && pm.runner != nil {
			pm.runner.AbortPooledClaim(context.Background(), claimedLeaseID, "task_create_failed")
		}
		f.bridge.logger.Error("bot task create failed",
			zap.String("bot", bot.ID), zap.Error(err))
		f.seen.forget(msg.MessageID) // 未建成不算「已处理」，允许重试
		f.reply(msg, "建任务失败："+err.Error())
		return
	}
	if pm.bus != nil {
		pm.bus.Publish(Event{Type: "task_created", TaskID: created.ID, Task: created})
	}
	if f.start != nil {
		// 任务生命周期独立于 IM 消息：用 Background 派生（同 TaskRunner.Start 的约定）。
		f.start(context.Background(), created)
	}
	f.bridge.logger.Info("bot task created",
		zap.String("task", created.ID), zap.String("bot", bot.ID),
		zap.String("project", created.ProjectPath))
	f.reply(msg, botReplyAccepted)
}

// globalSysPrompt 取全局系统提示词（L1 块来源）；pieqi 未接线时为空。
func (f *botFlow) globalSysPrompt() string {
	if f.bridge == nil || f.bridge.pieqi == nil || f.bridge.pieqi.runner == nil {
		return ""
	}
	return f.bridge.pieqi.runner.GlobalSysPrompt()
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
func (f *botFlow) authorized(bot model.Bot, userID string) bool {
	if userID == "" {
		return false
	}
	if f.bridge.adminBinding != nil && f.bridge.adminBinding.Match(userID) {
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
func (f *botFlow) resolveProjectPath(bot model.Bot) (string, bool) {
	abs, err := filepath.Abs(filepath.Clean(bot.ExecConfig.ProjectPath))
	if err != nil {
		return "", false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		f.bridge.logger.Warn("bot exec config project path invalid",
			zap.String("bot", bot.ID), zap.String("path", abs), zap.Error(err))
		return "", false
	}
	return abs, true
}

// reply 回复到消息来源会话；群聊带 @ 提问者（AC-3.4）。
func (f *botFlow) reply(msg model.Message, text string) {
	target := model.ReplyTarget{ChatID: msg.ChatID}
	if msg.ChatType == "group" && msg.UserID != "" {
		target.MentionUserID = msg.UserID
	}
	f.bridge.replyTo(msg, target, text)
}

// gateConclusion 对**任务完成**的回执执行 trace 闸门（TK-08 / AC-4.2～4.4）。
//
// 输入 text 是 TaskRunner 组装好的终态通知（"✅ 任务完成 #id\n\n<截断后的 output>"）。
// 闸门要看完整回答 —— trace 块通常在末尾，用截断文本会被误判为「未附 trace」，
// 所以这里对 task.Output 判定，前缀（第一行）沿用原通知，正文换成闸门结果。
//
// 非完成态（审批 / 失败通知）不是结论，原样返回。
func (f *botFlow) gateConclusion(task *model.Task, text string) string {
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
		f.bridge.logger.Warn("trace gate blocked conclusion",
			zap.String("task", task.ID),
			zap.String("project", task.ProjectPath),
			zap.String("mode", string(f.gate.Mode)),
			zap.String("reason", out.Reason))
		return out.Text
	case out.Marked:
		f.bridge.logger.Info("trace gate marked conclusion",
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
