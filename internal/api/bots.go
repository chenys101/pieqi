package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// botDTO 是 Bot 的**响应专用**脱敏形态（39bcf023 AC-4.3，S3 §4.2 缺口 C4 修法本体）。
//
// ⚠️ 不改 model.Bot 的 json tag：它同时是 index.json 落盘格式，加 `json:"-"`
// 会让已存提示词重启后消失。脱敏只在响应层做。
type botDTO struct {
	ID           string              `json:"id"`
	Channel      model.Channel       `json:"channel"`
	Name         string              `json:"name"`
	Role         model.BotRole       `json:"role"`
	AppID        string              `json:"app_id"`
	ExecConfig   model.BotExecConfig `json:"exec_config"`
	Disabled     bool                `json:"disabled"`
	CreatedAt    time.Time           `json:"created_at"`
	HasSysPrompt bool                `json:"has_sys_prompt"`
	SysPromptLen int                 `json:"sys_prompt_len"`
}

func toBotDTO(b model.Bot) botDTO {
	return botDTO{
		ID: b.ID, Channel: b.Channel, Name: b.Name, Role: b.Role, AppID: b.AppID,
		ExecConfig: b.ExecConfig, Disabled: b.Disabled, CreatedAt: b.CreatedAt,
		HasSysPrompt: strings.TrimSpace(b.SysPrompt) != "",
		SysPromptLen: len([]rune(b.SysPrompt)),
	}
}

// sysPromptMaxRunes 员工提示词长度上限（S3 定案；AC-4.5）。
const sysPromptMaxRunes = 2000

func validateSysPrompt(s string) error {
	if len([]rune(s)) > sysPromptMaxRunes {
		return fmt.Errorf("sys_prompt 超长：%d 字 > 上限 %d 字", len([]rune(s)), sysPromptMaxRunes)
	}
	return nil
}

// listBots 处理 GET /api/bots —— **读接口，挂 ExternalAuth**（不是 BindOpGate）。
//
// 理由：机器人列表是手机 / PWA 上的常规视图（设置页「连接与账号」）。
// 若与写接口同挂 BindOpGate（仅内网），外网一律 403，手机端永远看不到列表。
// 只返回元数据（model.Bot 不含 secret），故读放开是安全的。
//
// AC-1.1：s.bots.List() 返回 []model.Bot，内嵌的 ExecConfig 是值类型，
// 序列化后每台 Bot 都带 exec_config 五键（空值亦显式给出），无需在此额外拼字段。
func (s *Server) listBots(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusOK, gin.H{"bots": []botDTO{}, "admin_bot_id": ""})
		return
	}
	adminID := ""
	if b, ok := s.bots.AdminBot(); ok {
		adminID = b.ID
	}
	list := s.bots.List()
	dtos := make([]botDTO, 0, len(list))
	for _, b := range list {
		dtos = append(dtos, toBotDTO(b))
	}
	c.JSON(http.StatusOK, gin.H{
		"bots":         dtos,
		"admin_bot_id": adminID,
	})
}

// createBot 处理 POST /api/bots —— 写接口，挂 BindOpGate（仅内网）。
//
// 注意这是**非设备流**的创建路径（手动配置 / 企业微信等）。
// 飞书「一键创建」由 /api/larkreg 的设备流在 poll 成功后落记录（带凭据），
// 两者最终都走 BotStore.Create —— 只有一份创建逻辑。
func (s *Server) createBot(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	var body struct {
		Channel      string `json:"channel"`
		Name         string `json:"name"`
		SysPrompt    string `json:"sys_prompt"`
		AppID        string `json:"app_id"`
		RoleTemplate string `json:"role_template"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	ch := model.Channel(body.Channel)
	switch ch {
	case model.ChannelLark, model.ChannelWeCom, model.ChannelWeChat:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "channel must be lark, wecom or wechat"})
		return
	}
	// P1-C / AC-20.1/20.2：按模板一键落到 SysPrompt；未知模板 400 且不落盘。
	if strings.TrimSpace(body.RoleTemplate) != "" {
		tplPrompt, err := core.ApplyBotRoleTemplate(body.RoleTemplate)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if strings.TrimSpace(body.SysPrompt) == "" {
			body.SysPrompt = tplPrompt
		}
	}
	if err := validateSysPrompt(body.SysPrompt); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	bot, err := s.bots.Create(model.Bot{
		Channel:   ch,
		Name:      body.Name,
		SysPrompt: body.SysPrompt,
		AppID:     body.AppID,
	})
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	s.notifyBotChanged()
	c.JSON(http.StatusOK, gin.H{"bot": toBotDTO(bot)})
}

// updateBot 处理 PATCH /api/bots/:id —— 写接口，挂 BindOpGate（仅内网）。
// 补丁语义：未传字段保持不变（姓名 / 提示词 / 角色各自独立可改）。
//
// exec_config 是「整体替换」：未传（nil）= 不改执行配置；传了 = 用整个对象替换，
// 并对 project_path 做校验（AC-1.2：非法路径 400 且不落盘，Bot 配置保持原值）。
func (s *Server) updateBot(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	id := c.Param("id")
	var body struct {
		Name         *string              `json:"name"`
		SysPrompt    *string              `json:"sys_prompt"`
		Role         *string              `json:"role"`
		ExecConfig   *model.BotExecConfig `json:"exec_config"`
		Disabled     *bool                `json:"disabled"`
		RoleTemplate *string              `json:"role_template"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	patch := core.BotPatch{Name: body.Name, SysPrompt: body.SysPrompt, Disabled: body.Disabled}
	// P1-C / AC-20.1/20.2：模板选用落到 SysPrompt；显式 sys_prompt 优先（可继续编辑）。
	// 未知模板 400 且在任何写入之前返回。
	if body.RoleTemplate != nil && strings.TrimSpace(*body.RoleTemplate) != "" {
		tplPrompt, err := core.ApplyBotRoleTemplate(*body.RoleTemplate)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if body.SysPrompt == nil {
			patch.SysPrompt = &tplPrompt
		}
	}
	if patch.SysPrompt != nil {
		if err := validateSysPrompt(*patch.SysPrompt); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	if body.Role != nil {
		r := model.BotRole(*body.Role)
		patch.Role = &r
	}
	if body.ExecConfig != nil {
		cfg := *body.ExecConfig
		// allowedRoot 传空：当前无配置化的工作区根，validateExecConfig 以
		// project_path 自身所在目录为默认允许根，防符号链接把 agent 带到磁盘别处。
		// 日后接入「允许根目录」配置，只需在此传入实际根即可，校验逻辑不用改。
		if err := validateExecConfig(&cfg, ""); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// P1-B / AC-15.1：绑定的 MCP server 必须存在（未知 server 400 不落盘）。
		if err := s.mcpServers.ValidateBindings(cfg.MCPServers); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		patch.ExecConfig = &cfg
	}
	bot, err := s.bots.Update(id, patch)
	if err != nil {
		status := http.StatusBadRequest
		if _, ok := s.bots.Get(id); !ok {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"bot": toBotDTO(bot)})
}

// listBotRoleTemplates 处理 GET /api/bots/role-templates —— 预置 3 个角色模板
// （数据问答 / 代码审查 / 需求助手，各含人设 / 职责 / 工具引导三段；AC-20.1）。
func (s *Server) listBotRoleTemplates(c *gin.Context) {
	templates := core.BotRoleTemplates()
	c.JSON(http.StatusOK, gin.H{
		"templates":      templates,
		"role_templates": templates,
	})
}

// getBotActivity 处理 GET /api/bots/:id/activity —— 最近 N 条任务终态与成功率
// （AC-21.1：Web 对话与飞书同口径计入，无 debug 隔离）。?limit=N 可选（默认 20，上限 100）。
func (s *Server) getBotActivity(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	limit := core.DefaultActivityLimit
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be a positive integer"})
			return
		}
		limit = n
	}
	act := core.BotActivityFromStore(s.store, b.ID, limit)
	c.JSON(http.StatusOK, gin.H{
		"activity":           act,
		"bot_id":             act.BotID,
		"window":             act.Window,
		"total":              act.Total,
		"success":            act.Success,
		"success_rate":       act.SuccessRate,
		"success_rate_ratio": act.SuccessRateRatio,
		"sources":            act.Sources,
		"source_badges":      act.SourceBadges,
		"no_debug_isolation": act.NoDebugIsolation,
		"debug_isolated":     act.DebugIsolated,
	})
}

// getBotChannelHealth 处理 GET /api/bots/:id/channel-health（别名 /health）——
// 长连接 / webhook 状态与最近重连窗口；断线明确状态；无渠道显示未绑定（AC-21.1）。
func (s *Server) getBotChannelHealth(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	h := core.BotChannelHealthFor(b, s.channelHealth, time.Now())
	c.JSON(http.StatusOK, gin.H{
		"health":         h,
		"channel_health": h,
		"bot_id":         h.BotID,
		"channel":        h.Channel,
		"bound":          h.Bound,
		"mode":           h.Mode,
		"status":         h.Status,
		"connected":      h.Connected,
		"message":        h.Message,
	})
}

// getBotPrompt 处理 GET /api/bots/:id/prompt —— 内网明文回显（BindOpGate；AC-4.4）。
// 外网列表只给 has/len（botDTO），明文仅本端点。
func (s *Server) getBotPrompt(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"sys_prompt": b.SysPrompt})
}

// getBotPromptPreview 处理 GET /api/bots/:id/prompt-preview —— 提示词组装预览
// （内网；AC-4.1/5.2；B2 AC-2.1/2.4/10.1）。块构造与建任务注入同源（core.BotPromptBlocks）。
//
// 作用域参数（均可选）：
//   - owner_key：已归一 owner（如 lark:ou_x / web:admin）；
//   - identity：原始身份（缺 owner_key 时按 channel 归一为 owner_key）；
//   - conversationId（或 conversation_id）：当前会话 id（同员工两会话可区分）；
//   - channel / chat_type：CTX 渠道与类型（带作用域参数时默认 lark / p2p）。
//
// 无参调用保持向后兼容（默认 debug-admin 作用域），响应显式给出 scope.source=default。
func (s *Server) getBotPromptPreview(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	global := ""
	if s.runner != nil {
		global = s.runner.GlobalSysPrompt()
	}
	ms := s.memoryStore()
	qOwner := strings.TrimSpace(c.Query("owner_key"))
	qIdentity := strings.TrimSpace(c.Query("identity"))
	convID := strings.TrimSpace(c.Query("conversationId"))
	if convID == "" {
		convID = strings.TrimSpace(c.Query("conversation_id"))
	}
	qChannel := strings.TrimSpace(c.Query("channel"))
	qChatType := strings.TrimSpace(c.Query("chat_type"))
	hasScope := qOwner != "" || qIdentity != "" || convID != "" || qChannel != "" || qChatType != ""

	var ctx core.BotSenderContext
	var scope core.BotPromptScope
	if !hasScope {
		now := time.Now()
		ctx = core.BotSenderContext{
			Channel: "debug", ChatType: "console",
			SenderID: "debug-admin", SenderLabel: "管理员", At: now,
		}
		scope = core.BotPromptScope{
			OwnerKey: "web:debug-admin", Identity: "debug-admin",
			Source: "default", Memory: ms, At: now,
		}
	} else {
		ch := qChannel
		if ch == "" {
			ch = "lark"
		}
		ct := qChatType
		if ct == "" {
			ct = "p2p"
		}
		ownerKey := qOwner
		if ownerKey != "" {
			if strings.Contains(ownerKey, ":") {
				ownerKey = core.NormalizeOwnerKey("", ownerKey)
			} else {
				ownerKey = core.NormalizeOwnerKey(ch, ownerKey)
			}
		}
		identity := qIdentity
		if identity == "" {
			identity = core.OwnerKeyIdentity(ownerKey)
		}
		if ownerKey == "" && identity != "" {
			ownerKey = core.NormalizeOwnerKey(ch, identity)
		}
		now := time.Now()
		ctx = core.BotSenderContext{Channel: ch, ChatType: ct, SenderID: identity, At: now}
		scope = core.BotPromptScope{
			OwnerKey: ownerKey, Identity: identity, ConversationID: convID,
			Channel: ch, ChatType: ct, Source: "query", Memory: ms, At: now,
		}
	}
	scope.MCPServers = s.mcpServers.BoundServers(b)
	blocks := core.BotPromptBlocks(global, b, ctx, scope)
	total := 0
	for _, blk := range blocks {
		total += blk.Chars
	}
	c.JSON(http.StatusOK, gin.H{
		"blocks":       blocks,
		"total_chars":  total,
		"prompt":       core.AssembleBotPrompt(blocks, ""),
		"scope_source": scope.Source,
		"scope": gin.H{
			"owner_key":      scope.OwnerKey,
			"identity":       scope.Identity,
			"conversationId": scope.ConversationID,
			"channel":        ctx.Channel,
			"chat_type":      ctx.ChatType,
			"source":         scope.Source,
		},
	})
}

// SetBotFlow 注入与 IM 共用的会话入口（main.go 传 Bridge.BotFlow()）。
// nil 时 handler 会从 s.bots / s.store / s.runner 组装一个等价入口。
func (s *Server) SetBotFlow(f *core.BotFlow) {
	s.botFlowMu.Lock()
	s.botFlow = f
	s.botFlowMu.Unlock()
}

// ensureBotFlow 取对话入口：优先注入实例；否则按当前 store/runner 组装。
func (s *Server) ensureBotFlow() *core.BotFlow {
	s.botFlowMu.Lock()
	defer s.botFlowMu.Unlock()
	if s.botFlow != nil {
		return s.botFlow
	}
	if s.bots == nil {
		return nil
	}
	cfg := core.BotFlowConfig{
		Bots:   s.bots,
		Store:  s.store,
		Runner: s.runner,
		Bus:    s.bus,
		Memory: s.memoryStore(),
		MCP:    s.mcpServers,
	}
	if s.runner != nil {
		cfg.StartTask = s.runner.Start
		cfg.GlobalSysPrompt = s.runner.GlobalSysPrompt
	}
	if s.store != nil && s.store.Backend() != nil {
		conv := core.NewConversationService(s.store.Backend())
		cfg.AppendTurn = conv.AppendTurn
		cfg.NewTopic = conv.NewTopic
		cfg.BindTurnTask = conv.BindTurnTask
	}
	s.botFlow = core.NewBotFlow(cfg)
	if s.botFlow == nil {
		return nil
	}
	return s.botFlow
}

func botActionJSON(a *core.BotErrorAction) gin.H {
	if a == nil {
		return nil
	}
	return gin.H{"label": a.Label, "route": a.Route}
}

func writeBotErrorCard(c *gin.Context, status int, code, msg string, action *core.BotErrorAction) {
	payload := gin.H{"status": "rejected", "error": msg, "code": code}
	if action != nil {
		payload["action"] = botActionJSON(action)
	}
	c.JSON(status, payload)
}

func botFlowHTTPStatus(code string) int {
	switch code {
	case "empty_message", "invalid_choice":
		return http.StatusBadRequest
	case "unauthorized":
		return http.StatusForbidden
	case "bot_not_found":
		return http.StatusNotFound
	case "not_configured", "bot_disabled", "project_path_invalid":
		return http.StatusConflict
	case "task_store_unavailable", "bot_flow_unavailable":
		return http.StatusServiceUnavailable
	case "create_failed":
		return http.StatusInternalServerError
	default:
		return http.StatusConflict
	}
}

// postBotChat 处理 POST /api/bots/:id/chat —— Web 员工对话入口（TK-13 / AC-22.2）。
//
// 与飞书同走 bot_flow：OriginChannel=web、身份=管理员、项目锁 / 沙箱 / L3 审批
// 同规则、按 Conversation/Topic/Turn 续接；无 debug 来源与统计隔离。
// 失败返回可操作错误卡：error（原因）+ code + action{label,route}（修复入口）。
func (s *Server) postBotChat(c *gin.Context) {
	if s.bots == nil {
		writeBotErrorCard(c, http.StatusServiceUnavailable, "bots_unavailable", "bot store not configured", nil)
		return
	}
	id := c.Param("id")
	if _, ok := s.bots.Get(id); !ok {
		writeBotErrorCard(c, http.StatusNotFound, "bot_not_found", "bot not found",
			&core.BotErrorAction{Label: "查看员工列表", Route: "/employees"})
		return
	}
	flow := s.ensureBotFlow()
	if flow == nil {
		writeBotErrorCard(c, http.StatusServiceUnavailable, "bot_flow_unavailable", "bot 对话入口未启用", nil)
		return
	}
	var body struct {
		Message            string `json:"message"`
		Content            string `json:"content"`
		ConversationID     string `json:"conversation_id"`
		ConversationIDCame string `json:"conversationId"`
		ChatID             string `json:"chat_id"`
		ChatIDCamel        string `json:"chatId"`
		MessageID          string `json:"message_id"`
		MessageIDCamel     string `json:"messageId"`
		Model              string `json:"model"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeBotErrorCard(c, http.StatusBadRequest, "invalid_body", "invalid body: "+err.Error(), nil)
		return
	}
	text := strings.TrimSpace(body.Message)
	if text == "" {
		text = strings.TrimSpace(body.Content)
	}
	chatID := firstNonEmpty(body.ConversationID, body.ConversationIDCame, body.ChatID, body.ChatIDCamel)
	// 调用方可能回传 Conversation 记录 id（响应里的 conversation_id）或 chat_id；
	// 若命中已有会话则解析回其 chat_id，保证续接同一 Conversation/Topic/Turn。
	if chatID != "" && s.store != nil && s.store.Backend() != nil {
		if conv, ok, err := s.store.Backend().GetConversation(chatID); err == nil && ok && conv != nil {
			if conv.BotID != "" && conv.BotID != id {
				writeBotErrorCard(c, http.StatusForbidden, "forbidden", "conversation does not belong to this bot",
					&core.BotErrorAction{Label: "查看当前员工", Route: "/employees"})
				return
			}
			chatID = conv.ChatID
		}
	}
	msgID := firstNonEmpty(body.MessageID, body.MessageIDCamel)
	res := flow.HandleWebChat(core.BotChatInput{
		BotID:     id,
		ChatID:    chatID,
		UserID:    core.BotWebAdminIdentity,
		MessageID: msgID,
		Content:   text,
		Model:     strings.TrimSpace(body.Model),
	})
	switch res.Status {
	case "accepted":
		c.JSON(http.StatusCreated, gin.H{
			"status":          res.Status,
			"code":            res.Code,
			"reply":           res.Reply,
			"task":            res.Task,
			"chat_id":         res.ChatID,
			"conversation_id": res.ConversationID,
			"topic_id":        res.TopicID,
			"turn_id":         res.TurnID,
		})
	case "replayed":
		payload := gin.H{
			"status":          res.Status,
			"code":            res.Code,
			"replayed":        true,
			"chat_id":         res.ChatID,
			"conversation_id": res.ConversationID,
			"topic_id":        res.TopicID,
			"turn_id":         res.TurnID,
		}
		if res.Task != nil {
			payload["task"] = res.Task
		}
		c.JSON(http.StatusOK, payload)
	case "ignored":
		c.JSON(http.StatusOK, gin.H{"status": res.Status, "code": res.Code})
	default:
		msg := res.Error
		if msg == "" {
			msg = res.Reply
		}
		writeBotErrorCard(c, botFlowHTTPStatus(res.Code), res.Code, msg, res.Action)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// postBotChatDecision 处理 POST /api/bots/:id/chat/decision（别名 /chat/approval）——
// Web 对话内嵌审批：L2 允许一次 / 拒绝；重复 approve 幂等（不报 no pending）；
// L3 硬边界 403 pwa_required，引导去 PWA 人工审（Web 不可豁免）。
func (s *Server) postBotChatDecision(c *gin.Context) {
	if s.bots == nil {
		writeBotErrorCard(c, http.StatusServiceUnavailable, "bots_unavailable", "bot store not configured", nil)
		return
	}
	id := c.Param("id")
	if _, ok := s.bots.Get(id); !ok {
		writeBotErrorCard(c, http.StatusNotFound, "bot_not_found", "bot not found", nil)
		return
	}
	flow := s.ensureBotFlow()
	if flow == nil {
		writeBotErrorCard(c, http.StatusServiceUnavailable, "bot_flow_unavailable", "bot 对话入口未启用", nil)
		return
	}
	var body struct {
		TaskID              string `json:"task_id"`
		TaskIDCamel         string `json:"taskId"`
		DecisionID          string `json:"decision_id"`
		DecisionIDCamel     string `json:"decisionId"`
		Choice              string `json:"choice"`
		Action              string `json:"action"`
		Approve             *bool  `json:"approve"`
		ConversationID      string `json:"conversation_id"`
		ConversationIDCamel string `json:"conversationId"`
		ChatID              string `json:"chat_id"`
		ChatIDCamel         string `json:"chatId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeBotErrorCard(c, http.StatusBadRequest, "invalid_body", "invalid body: "+err.Error(), nil)
		return
	}
	choice := firstNonEmpty(body.Choice, body.Action)
	if choice == "" && body.Approve != nil {
		if *body.Approve {
			choice = "approve"
		} else {
			choice = "deny"
		}
	}
	chatID := firstNonEmpty(body.ConversationID, body.ConversationIDCamel, body.ChatID, body.ChatIDCamel)
	if chatID != "" && s.store != nil && s.store.Backend() != nil {
		if conv, ok, err := s.store.Backend().GetConversation(chatID); err == nil && ok && conv != nil {
			if conv.BotID != "" && conv.BotID != id {
				writeBotErrorCard(c, http.StatusForbidden, "forbidden", "conversation does not belong to this bot", nil)
				return
			}
			chatID = conv.ChatID
		}
	}
	res := flow.Decide(core.BotDecisionInput{
		BotID:      id,
		ChatID:     chatID,
		UserID:     core.BotWebAdminIdentity,
		TaskID:     firstNonEmpty(body.TaskID, body.TaskIDCamel),
		DecisionID: firstNonEmpty(body.DecisionID, body.DecisionIDCamel),
		Choice:     choice,
		Source:     model.SourceHTTP,
	})
	if res.OK {
		c.JSON(http.StatusOK, gin.H{
			"ok":              true,
			"code":            res.Code,
			"reply":           res.Reply,
			"task_id":         res.TaskID,
			"decision_id":     res.DecisionID,
			"already_settled": res.AlreadySettled,
		})
		return
	}
	status := http.StatusConflict
	switch res.Code {
	case "pwa_required":
		status = http.StatusForbidden
	case "not_found":
		status = http.StatusNotFound
	case "invalid_choice":
		status = http.StatusBadRequest
	case "error":
		status = http.StatusConflict
	}
	msg := res.Error
	if msg == "" {
		msg = res.Reply
	}
	payload := gin.H{
		"ok":          false,
		"status":      "rejected",
		"error":       msg,
		"code":        res.Code,
		"task_id":     res.TaskID,
		"decision_id": res.DecisionID,
	}
	if res.Action != nil {
		payload["action"] = botActionJSON(res.Action)
	}
	c.JSON(status, payload)
}

// deprecatedBotDebug 处理已废弃的 POST /api/bots/:id/debug —— 返回 410 Gone。
// 独立「调试消息」入口不再存在：Web 对话与飞书统一走 /api/bots/:id/chat（bot_flow）。
func (s *Server) deprecatedBotDebug(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{
		"error":  "旧调试入口已废弃：Web 对话与飞书统一走 POST /api/bots/:id/chat（bot_flow，OriginChannel=web）",
		"code":   "debug_deprecated",
		"action": gin.H{"label": "使用 Web 对话", "route": "/employees"},
	})
}

// postBotDebug 处理 POST /api/bots/:id/debug —— 页面调试台真跑（D7；AC-5.1）。
//
// 走真实建任务链路（Source=IM、OriginChannel=debug），**不**进 Conversation/Topic
// （对话统计天然隔离）；项目锁 / 沙箱 / L3 审批与真实任务同规则。内网 BindOpGate。
func (s *Server) postBotDebug(c *gin.Context) {
	if s.bots == nil || s.runner == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store or runner not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	var body struct {
		Message string `json:"message"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	msg := strings.TrimSpace(body.Message)
	if msg == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "message 不能为空"})
		return
	}
	if strings.TrimSpace(b.ExecConfig.Agent) == "" || strings.TrimSpace(b.ExecConfig.ProjectPath) == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "员工未配置引擎 / 项目路径，真实入口会拒绝建任务"})
		return
	}
	global := s.runner.GlobalSysPrompt()
	now := time.Now()
	blocks := core.BotPromptBlocks(global, b, core.BotSenderContext{
		Channel: "debug", ChatType: "console",
		SenderID: "debug-admin", SenderLabel: "管理员", At: now,
	}, core.BotPromptScope{
		OwnerKey: "web:debug-admin", Identity: "debug-admin",
		Source: "debug", Memory: s.memoryStore(), At: now,
		MCPServers: s.mcpServers.BoundServers(b),
	})
	task := &model.Task{
		Source:         model.SourceIM,
		Agent:          strings.TrimSpace(b.ExecConfig.Agent),
		Model:          strings.TrimSpace(b.ExecConfig.Model),
		ProjectID:      core.ProjectIDFromPath(b.ExecConfig.ProjectPath),
		ProjectPath:    b.ExecConfig.ProjectPath,
		WorktreePath:   b.ExecConfig.ProjectPath,
		Prompt:         core.AssembleBotPrompt(blocks, msg),
		OriginChannel:  "debug",
		OriginIdentity: "debug-admin",
		OriginBotID:    b.ID,
		SandboxMode:    core.SandboxModeForBot(b),
		Events: []model.TaskEvent{{
			Type: model.EventUser, Text: msg, Seq: 1, At: time.Now(),
		}},
	}
	created, err := s.store.Create(task)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if s.bus != nil {
		s.bus.Publish(core.Event{Type: "task_created", TaskID: created.ID, Task: created})
	}
	s.runner.Start(c.Request.Context(), created)
	c.JSON(http.StatusCreated, gin.H{"task": created})
}

// deleteBot 处理 DELETE /api/bots/:id —— 写接口，挂 BindOpGate（仅内网）。
// 解绑：移除索引并尽力删除该机器人的凭据文件，随后触发实例重建 ——
// 否则被删的机器人**仍在收发消息**（它只是从列表里消失了，这最容易被误认为"已下线"）。
func (s *Server) deleteBot(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	id := c.Param("id")
	if err := s.bots.Delete(id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	s.notifyBotChanged()
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// notifyBotChanged 通知渠道侧重建实例。nil-safe。
func (s *Server) notifyBotChanged() {
	if s.botChanged != nil {
		s.botChanged()
	}
}

// validateExecConfig 校验并规范化 PATCH 上来的执行配置（AC-1.2）。
//
// project_path 为空 = 未配置（合法，用于清空配置），不做路径校验；
// 非空时必须是「绝对路径、存在、是目录、不越出允许根目录」：
//   - 相对路径一律拒绝，避免回落到服务进程 cwd（intent U-4「不回落进程 cwd」）；
//   - 含 `..` 段一律拒绝（遍历越界）；
//   - 不存在 / 是文件 → 拒绝；
//   - 符号链接解析后越出允许根目录 → 拒绝。allowedRoot 非空时以其为根；
//     为空时以 project_path 自身所在目录为默认允许根（防符号链接把 agent 带到磁盘别处）。
//
// 调用方在返回 error 时不得落盘 —— Bot 配置保持原值（AC-1.2 assert）。
// 同时对 AllowedUsers 去空白 / 去空项 / 去重（requirement UC-1「重复项去除」）。
func validateExecConfig(cfg *model.BotExecConfig, allowedRoot string) error {
	cfg.AllowedUsers = dedupUsers(cfg.AllowedUsers)
	if len(cfg.MCPServers) > 0 {
		cfg.MCPServers = dedupUsers(cfg.MCPServers)
	}
	if len(cfg.MCPServers) == 0 {
		cfg.MCPServers = nil
	}

	p := cfg.ProjectPath
	if strings.TrimSpace(p) == "" {
		return nil // 未配置：可保存、可清空
	}
	if !filepath.IsAbs(p) {
		return fmt.Errorf("exec_config.project_path 必须是绝对路径")
	}
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return fmt.Errorf("exec_config.project_path 含 .. 越界：%q", p)
		}
	}
	clean := filepath.Clean(p)
	info, err := os.Stat(clean)
	if err != nil {
		return fmt.Errorf("exec_config.project_path 不存在或不可访问：%w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("exec_config.project_path 不是目录：%q", clean)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return fmt.Errorf("exec_config.project_path 符号链接无法解析：%w", err)
	}
	if allowedRoot == "" {
		allowedRoot = filepath.Dir(clean)
	}
	rootResolved, err := filepath.EvalSymlinks(allowedRoot)
	if err != nil {
		return fmt.Errorf("允许根目录无法解析：%w", err)
	}
	rel, err := filepath.Rel(rootResolved, resolved)
	if err != nil {
		return fmt.Errorf("exec_config.project_path 越界判定失败：%w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("exec_config.project_path 越出允许根目录：%q", clean)
	}
	return nil
}

// dedupUsers 去空白、去空项、去重（保序）。返回非 nil 切片，便于 JSON 稳定下发。
func dedupUsers(users []string) []string {
	out := make([]string, 0, len(users))
	seen := make(map[string]struct{}, len(users))
	for _, u := range users {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}
