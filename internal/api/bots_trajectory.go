package api

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// botContextMemoryFile 是上下文检查器展示的记忆文件清单项（只读，不含正文）。
type botContextMemoryFile struct {
	Name      string    `json:"name"`
	Tier      string    `json:"tier"`
	Daily     bool      `json:"daily"`
	Chars     int       `json:"chars"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// botActivityItem 是上下文检查器「最近活动」的一行（来自任务库真实事件/状态）。
type botActivityItem struct {
	ID             string     `json:"id"`
	Status         string     `json:"status"`
	Title          string     `json:"title,omitempty"`
	Summary        string     `json:"summary,omitempty"`
	OriginChannel  string     `json:"origin_channel,omitempty"`
	OriginChatID   string     `json:"origin_chat_id,omitempty"`
	OriginIdentity string     `json:"origin_identity,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

// resolveBotContextScope 把 query 参数归一成与 prompt-preview / 真实注入同源的作用域。
//
// 支持 owner_key / identity / conversationId(conversation_id) / channel / chat_type；
// 无参默认 Web 管理员作用域（不含 debug）。若 conversationId 指向别的员工的会话 → 403。
func (s *Server) resolveBotContextScope(c *gin.Context, bot model.Bot) (core.BotSenderContext, core.BotPromptScope, bool) {
	qOwner := strings.TrimSpace(c.Query("owner_key"))
	qIdentity := strings.TrimSpace(c.Query("identity"))
	convID := strings.TrimSpace(c.Query("conversationId"))
	if convID == "" {
		convID = strings.TrimSpace(c.Query("conversation_id"))
	}
	qChannel := strings.TrimSpace(c.Query("channel"))
	qChatType := strings.TrimSpace(c.Query("chat_type"))
	hasScope := qOwner != "" || qIdentity != "" || convID != "" || qChannel != "" || qChatType != ""

	identity := qIdentity
	if convID != "" && s.store != nil && s.store.Backend() != nil {
		if conv, ok, err := s.store.Backend().GetConversation(convID); err == nil && ok && conv != nil {
			if conv.BotID != "" && conv.BotID != bot.ID {
				return core.BotSenderContext{}, core.BotPromptScope{}, false
			}
			if identity == "" && conv.UserID != "" {
				identity = conv.UserID
			}
		}
	}

	ch := qChannel
	if ch == "" {
		if qOwner != "" && strings.Contains(qOwner, ":") {
			ch = core.OwnerKeyChannel(qOwner)
		}
		if ch == "" {
			if identity == core.BotWebAdminIdentity || identity == "" {
				ch = string(core.BotWebChannel)
			} else {
				ch = string(model.ChannelLark)
			}
		}
	}
	if identity == "" && qOwner != "" {
		identity = core.OwnerKeyIdentity(qOwner)
	}
	if identity == "" {
		identity = core.BotWebAdminIdentity
	}
	ownerKey := qOwner
	if ownerKey != "" {
		if strings.Contains(ownerKey, ":") {
			ownerKey = core.NormalizeOwnerKey("", ownerKey)
		} else {
			ownerKey = core.NormalizeOwnerKey(ch, ownerKey)
		}
	} else {
		ownerKey = core.NormalizeOwnerKey(ch, identity)
	}
	ct := qChatType
	if ct == "" {
		ct = "p2p"
	}
	now := time.Now()
	source := "query"
	if !hasScope {
		source = "default"
	}
	ctx := core.BotSenderContext{Channel: ch, ChatType: ct, SenderID: identity, At: now}
	scope := core.BotPromptScope{
		OwnerKey: ownerKey, Identity: identity, ConversationID: convID,
		Channel: ch, ChatType: ct, Source: source, Memory: s.memoryStore(),
		MCPServers: s.mcpServers.BoundServers(bot), At: now,
	}
	return ctx, scope, true
}

// getBotContext 处理 GET /api/bots/:id/context —— 员工上下文检查器（TK-14 / AC-23.1）。
//
// 只读聚合：注入 prompt 全块 / 生效工具（含 MCP 绑定）/ 沙箱开关 / 渠道绑定状态 /
// 记忆文件清单 / 最近 N 条任务活动。绑定当前员工 + 当前会话 + owner；
// 切换会话（conversationId / owner_key）时 CTX 与个人记忆块随作用域变化，不串台。
func (s *Server) getBotContext(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	senderCtx, scope, ok := s.resolveBotContextScope(c, b)
	if !ok {
		c.JSON(http.StatusForbidden, gin.H{
			"error":  "conversation does not belong to this bot",
			"code":   "forbidden",
			"action": botActionJSON(&core.BotErrorAction{Label: "查看当前员工", Route: "/employees"}),
		})
		return
	}
	global := ""
	if s.runner != nil {
		global = s.runner.GlobalSysPrompt()
	}
	blocks := core.BotPromptBlocks(global, b, senderCtx, scope)
	totalChars := 0
	for _, blk := range blocks {
		totalChars += blk.Chars
	}

	// 生效工具（含 MCP 绑定）：绑定且启用的 server 经注册表解析，secret 脱敏后只读展示。
	readonlyMCP := []string{}
	if s.cfg != nil && s.cfg.Sandbox.MCPReadonlyTools != nil {
		readonlyMCP = append(readonlyMCP, s.cfg.Sandbox.MCPReadonlyTools...)
	}
	mcpBindings := []model.MCPServer{}
	if s.mcpServers != nil {
		for _, srv := range s.mcpServers.BoundServers(b) {
			mcpBindings = append(mcpBindings, core.MaskMCPServer(srv))
			for _, tool := range srv.ReadonlyTools {
				readonlyMCP = append(readonlyMCP, "mcp__"+srv.Name+"__"+tool)
			}
		}
	}
	tools := gin.H{
		"agent":              strings.TrimSpace(b.ExecConfig.Agent),
		"model":              strings.TrimSpace(b.ExecConfig.Model),
		"mcp_bindings":       mcpBindings,
		"readonly_mcp_tools": readonlyMCP,
	}

	sandboxOn := b.ExecConfig.Sandbox
	sandboxMode := "off"
	if sandboxOn {
		sandboxMode = "sandbox"
	}
	sandbox := gin.H{"enabled": sandboxOn, "mode": sandboxMode}

	channelEnabled := false
	if s.cfg != nil {
		switch b.Channel {
		case model.ChannelLark:
			channelEnabled = s.cfg.Channels.Lark.Enabled
		case model.ChannelWeCom:
			channelEnabled = s.cfg.Channels.WeCom.Enabled
		case model.ChannelWeChat:
			channelEnabled = s.cfg.Channels.WeChat.Enabled
		}
	}
	channel := gin.H{
		"channel":         string(b.Channel),
		"name":            b.Name,
		"bound":           strings.TrimSpace(b.AppID) != "",
		"app_id":          b.AppID,
		"disabled":        b.Disabled,
		"role":            string(b.Role),
		"channel_enabled": channelEnabled,
		"ready":           !b.Disabled && strings.TrimSpace(b.ExecConfig.Agent) != "" && strings.TrimSpace(b.ExecConfig.ProjectPath) != "" && strings.TrimSpace(b.AppID) != "",
	}

	files := []botContextMemoryFile{}
	if ms := s.memoryStore(); ms != nil {
		if raw, err := ms.ListFiles(b.ID); err == nil {
			for _, f := range raw {
				files = append(files, botContextMemoryFile{
					Name: f.Name, Tier: string(f.Tier), Daily: f.Daily, Chars: f.Chars, UpdatedAt: f.UpdatedAt,
				})
			}
		}
	}
	memory := gin.H{
		"owner_key": scope.OwnerKey,
		"files":     files,
		"count":     len(files),
	}

	limit := 10
	if raw := firstNonEmpty(c.Query("activity_limit"), c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 50 {
		limit = 50
	}
	activityRecent, activityTotal := s.botActivity(b.ID, limit)
	activity := gin.H{
		"recent": activityRecent,
		"count":  len(activityRecent),
		"total":  activityTotal,
		"limit":  limit,
	}

	c.JSON(http.StatusOK, gin.H{
		"bot_id":      b.ID,
		"read_only":   true,
		"scope":       botContextScopeJSON(scope, senderCtx),
		"prompt":      gin.H{"blocks": blocks, "total_chars": totalChars, "prompt": core.AssembleBotPrompt(blocks, "")},
		"blocks":      blocks,
		"total_chars": totalChars,
		"tools":       tools,
		"sandbox":     sandbox,
		"channel":     channel,
		"memory":      memory,
		"activity":    activity,
	})
}

func botContextScopeJSON(scope core.BotPromptScope, sender core.BotSenderContext) gin.H {
	return gin.H{
		"owner_key":      scope.OwnerKey,
		"identity":       scope.Identity,
		"conversationId": scope.ConversationID,
		"channel":        sender.Channel,
		"chat_type":      sender.ChatType,
		"source":         scope.Source,
	}
}

// botActivity 取某员工最近 N 条任务活动（按 UpdatedAt 倒序）+ 总数，只读。
func (s *Server) botActivity(botID string, limit int) ([]botActivityItem, int) {
	if s.store == nil {
		return []botActivityItem{}, 0
	}
	tasks := s.store.List()
	matched := make([]*model.Task, 0, len(tasks))
	for _, t := range tasks {
		if t == nil || t.OriginBotID != botID {
			continue
		}
		matched = append(matched, t)
	}
	total := len(matched)
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].UpdatedAt.Equal(matched[j].UpdatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].UpdatedAt.After(matched[j].UpdatedAt)
	})
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	out := make([]botActivityItem, 0, len(matched))
	for _, t := range matched {
		item := botActivityItem{
			ID:             t.ID,
			Status:         string(t.Status),
			Title:          t.Title,
			Summary:        taskActivitySummary(t),
			OriginChannel:  t.OriginChannel,
			OriginChatID:   t.OriginChatID,
			OriginIdentity: t.OriginIdentity,
			CreatedAt:      t.CreatedAt,
			UpdatedAt:      t.UpdatedAt,
			FinishedAt:     t.FinishedAt,
		}
		out = append(out, item)
	}
	return out, total
}

func taskActivitySummary(t *model.Task) string {
	if t == nil {
		return ""
	}
	text := ""
	for _, ev := range t.Events {
		if ev.Type == model.EventUser && strings.TrimSpace(ev.Text) != "" {
			text = ev.Text
			break
		}
	}
	if text == "" {
		text = t.Prompt
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > 80 {
		text = string(r[:80]) + "…"
	}
	return text
}

// trajectoryRequestOptions 解析分页 / 输出格式 / 流式开关。
func trajectoryRequestOptions(c *gin.Context) (core.TrajectoryOptions, bool, bool) {
	opts := core.TrajectoryOptions{}
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			opts.Offset = n
		}
	}
	if raw := firstNonEmpty(c.Query("limit"), c.Query("page_size")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			opts.Limit = n
		}
	}
	format := strings.ToLower(strings.TrimSpace(c.Query("format")))
	jsonOut := format == "json"
	stream := false
	switch strings.ToLower(strings.TrimSpace(c.Query("stream"))) {
	case "1", "true", "yes":
		stream = true
	}
	return opts, jsonOut, stream
}

// serveTrajectory 按 format/stream 输出轨迹导出（默认纯文本）。
func serveTrajectory(c *gin.Context, exp core.TrajectoryExport, jsonOut, stream bool) {
	c.Header("X-Trajectory-Total", strconv.Itoa(exp.Total))
	c.Header("X-Trajectory-Offset", strconv.Itoa(exp.Offset))
	c.Header("X-Trajectory-Limit", strconv.Itoa(exp.Limit))
	c.Header("X-Trajectory-Has-More", strconv.FormatBool(exp.HasMore))
	if exp.HasMore {
		c.Header("X-Trajectory-Next-Offset", strconv.Itoa(exp.NextOffset))
	}
	c.Header("X-Trajectory-Read-Only", "true")
	if jsonOut {
		c.JSON(http.StatusOK, exp)
		return
	}
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="trajectory-`+trajectoryFileID(exp)+`.txt"`)
	c.Status(http.StatusOK)
	if stream {
		_ = core.WriteTrajectoryStream(c.Writer, c.Writer.Flush, exp)
		return
	}
	_, _ = c.Writer.WriteString(core.RenderTrajectoryText(exp))
}

func trajectoryFileID(exp core.TrajectoryExport) string {
	for _, v := range []string{exp.TaskID, exp.ConversationID, exp.BotID} {
		if v != "" {
			return safeTrajectoryName(v)
		}
	}
	return "session"
}

func safeTrajectoryName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "session"
	}
	return b.String()
}

// getBotTrajectory 处理 GET /api/bots/:id/trajectory（别名 /chat/trajectory）——
// 任务 / 会话轨迹导出：纯文本、顺序段、superseded 标记、只读、越权 403、分页/流式。
//
// 选择器：?task_id=<task> 或 ?conversation_id=<conv|chat>（也接受 conversationId/chat_id）。
// ?offset=&limit= 分页；?format=json 输出结构化段；?stream=1 逐段流式写出。
func (s *Server) getBotTrajectory(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	if s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	botID := c.Param("id")
	if _, ok := s.bots.Get(botID); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	taskID := firstNonEmpty(c.Query("task_id"), c.Query("taskId"))
	convID := firstNonEmpty(c.Query("conversation_id"), c.Query("conversationId"), c.Query("chat_id"), c.Query("chatId"))
	opts, jsonOut, stream := trajectoryRequestOptions(c)
	opts.BotID = botID

	var tasks []*model.Task
	switch {
	case taskID != "":
		t, ok := s.store.Get(taskID)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
			return
		}
		if t.OriginBotID != botID {
			c.JSON(http.StatusForbidden, gin.H{
				"error":  "forbidden: task does not belong to this bot",
				"code":   "forbidden",
				"action": botActionJSON(&core.BotErrorAction{Label: "查看当前员工", Route: "/employees"}),
			})
			return
		}
		tasks = []*model.Task{t}
		opts.TaskID = t.ID
	case convID != "":
		opts.ConversationID = convID
		chatID := convID
		userID := ""
		if s.store.Backend() != nil {
			if conv, ok, err := s.store.Backend().GetConversation(convID); err == nil && ok && conv != nil {
				if conv.BotID != "" && conv.BotID != botID {
					c.JSON(http.StatusForbidden, gin.H{
						"error": "forbidden: conversation does not belong to this bot",
						"code":  "forbidden",
					})
					return
				}
				chatID = conv.ChatID
				userID = conv.UserID
				opts.ConversationID = conv.ID
			}
		}
		for _, t := range s.store.List() {
			if t == nil || t.OriginBotID != botID || t.OriginChatID != chatID {
				continue
			}
			if userID != "" && t.OriginIdentity != "" && t.OriginIdentity != userID {
				continue
			}
			tasks = append(tasks, t)
		}
		if len(tasks) == 0 {
			// 没有对应任务：若会话记录也不存在，视为找不到；否则返回空轨迹。
			foundConv := false
			if s.store.Backend() != nil {
				_, ok, _ := s.store.Backend().GetConversation(convID)
				foundConv = ok
			}
			if !foundConv {
				c.JSON(http.StatusNotFound, gin.H{"error": "conversation not found"})
				return
			}
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "task_id 或 conversation_id 至少传一个"})
		return
	}

	exp := core.BuildTrajectory(tasks, opts)
	serveTrajectory(c, exp, jsonOut, stream)
}

// getTaskTrajectory 处理 GET /api/tasks/:id/trajectory —— 单任务轨迹导出（只读）。
func (s *Server) getTaskTrajectory(c *gin.Context) {
	if s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	t, ok := s.store.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	opts, jsonOut, stream := trajectoryRequestOptions(c)
	opts.TaskID = t.ID
	opts.BotID = t.OriginBotID
	exp := core.BuildTrajectory([]*model.Task{t}, opts)
	serveTrajectory(c, exp, jsonOut, stream)
}
