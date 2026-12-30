package core

import (
	"fmt"
	"strings"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 员工命令注册表（39bcf023 UC-1/UC-2）。
//
// 优先级：隧道命令 > 员工命令 > botFlow 建任务（bridge.handlePieqiMessage）。
// 两层匹配（AC-1.1）：裸中文别名只做**整条消息精确匹配**（「帮助我写周报」是正常
// 提问，不触发 /help）；斜杠形式按**首词**匹配、其余为参数；大小写不敏感。
// 命令不烧 token、不建任务 —— 修掉「/approve 被当成新任务」的撕裂（AC-1.7）。

var botCommandAliases = map[string]string{
	"approve": "approve", "批准": "approve",
	"deny": "deny", "拒绝": "deny",
	"new": "new", "新话题": "new",
	"topics": "topics", "话题": "topics",
	"status": "status", "状态": "status",
	"stop": "stop", "停止": "stop",
	"help": "help", "帮助": "help",
}

const botCmdHelpText = "可用命令：\n" +
	"/approve [任务号] 批准待决审批（默认本会话最近一条）\n" +
	"/deny [任务号] [理由] 拒绝待决审批\n" +
	"/new 开新话题（下一条消息起新会话）\n" +
	"/topics 列出本会话话题\n" +
	"/status 查看本会话配置与在途任务\n" +
	"/stop 停止本会话正在执行的任务\n" +
	"/help 列出本帮助\n" +
	"中文别名：批准 / 拒绝 / 新话题 / 话题 / 状态 / 停止 / 帮助（整条发送）。\n" +
	"L3 破坏性操作与选项类决策请在 PWA 处理。"

// parseBotCommand 解析员工命令；非命令返回 ("", "")。
func parseBotCommand(content string) (cmd, arg string) {
	c := strings.TrimSpace(content)
	if c == "" {
		return "", ""
	}
	lower := strings.ToLower(c)
	// 第一层：裸别名整条精确匹配。
	if name, ok := botCommandAliases[lower]; ok {
		return name, ""
	}
	// 第二层：斜杠首词匹配 + 参数透传（参数保留原文大小写）。
	if !strings.HasPrefix(lower, "/") {
		return "", ""
	}
	head := strings.SplitN(lower, " ", 2)[0]
	name, ok := botCommandAliases[strings.TrimPrefix(head, "/")]
	if !ok {
		return "", ""
	}
	rest := strings.SplitN(strings.TrimSpace(content), " ", 2)
	if len(rest) > 1 {
		arg = strings.TrimSpace(rest[1])
	}
	return name, arg
}

// handleBotCommand 处理员工命令；cmd 非空时必回复并返回 true（不建任务）。
func (b *Bridge) handleBotCommand(msg model.Message, cmd, arg string) bool {
	if cmd == "" {
		return false
	}
	if cmd == "help" {
		b.reply(msg, botCmdHelpText)
		return true
	}
	bot, ok := b.bots.Get(msg.BotID)
	if !ok {
		b.reply(msg, botReplyLegacyGuide)
		return true
	}
	if b.botFlow == nil || !b.botFlow.authorized(bot, msg.UserID) {
		b.reply(msg, botReplyUnauthorized)
		return true
	}
	if cmd == "new" {
		if b.botFlow.newTopic == nil {
			b.reply(msg, "会话层未启用，无法开新话题。")
			return true
		}
		if err := b.botFlow.newTopic(bot.ID, msg.ChatID, msg.UserID); err != nil {
			b.logger.Warn("bot command new topic failed", zap.String("bot", bot.ID), zap.Error(err))
			b.reply(msg, "开新话题失败："+err.Error())
			return true
		}
		b.reply(msg, "已开新话题：下一条消息将起新会话。")
		return true
	}
	if cmd == "topics" {
		if b.botFlow == nil || b.botFlow.listTopics == nil {
			b.reply(msg, "会话层未启用，无法查看话题。")
			return true
		}
		topics, err := b.botFlow.listTopics(bot.ID, msg.ChatID, msg.UserID)
		if err != nil {
			b.logger.Warn("bot command list topics failed", zap.String("bot", bot.ID), zap.Error(err))
			b.reply(msg, "查看话题失败："+err.Error())
			return true
		}
		b.reply(msg, formatBotTopics(topics))
		return true
	}
	pm := b.pieqi
	if pm == nil || pm.store == nil || pm.runner == nil {
		b.reply(msg, "任务系统未启用，命令不可用。")
		return true
	}

	switch cmd {
	case "status":
		b.reply(msg, b.botStatusText(bot, msg))
		return true
	case "stop":
		t := b.latestChatTask(pm, msg.ChatID, func(t *model.Task) bool { return t.Status == model.TaskRunning })
		if t == nil {
			b.reply(msg, "本会话没有正在执行的任务。")
			return true
		}
		if err := pm.runner.Cancel(t.ID); err != nil {
			b.reply(msg, "停止失败："+err.Error())
			return true
		}
		b.reply(msg, fmt.Sprintf("已停止任务 #%s。", shortID(t.ID)))
		return true
	case "approve", "deny":
		b.handleBotApproval(msg, bot, cmd, arg)
		return true
	}
	return true
}

// formatBotTopics 把话题列表渲染成 IM 文本（AC-19.1：id 摘要 / 状态 / 最近时间）。
// 空态明确；按最近更新时间倒序，最新的排前面。
func formatBotTopics(topics []*model.Topic) string {
	if len(topics) == 0 {
		return "本会话还没有话题。"
	}
	list := make([]*model.Topic, 0, len(topics))
	for _, t := range topics {
		if t != nil {
			list = append(list, t)
		}
	}
	if len(list) == 0 {
		return "本会话还没有话题。"
	}
	// 稳定按 UpdatedAt 降序（同刻保持原顺序）。
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].UpdatedAt.After(list[j-1].UpdatedAt); j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
	var b strings.Builder
	b.WriteString("本会话话题：")
	for i, t := range list {
		fmt.Fprintf(&b, "\n%d. #%s · %s · %s", i+1, shortID(t.ID), t.State, t.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
	return b.String()
}

// handleBotApproval 文字审批闭环（AC-1.2～1.6）。
func (b *Bridge) handleBotApproval(msg model.Message, bot model.Bot, cmd, arg string) {
	pm := b.pieqi
	t := b.targetApprovalTask(pm, msg.ChatID, arg)
	if t == nil {
		if arg != "" {
			b.reply(msg, "本会话找不到任务 "+arg+" 的待决审批。")
		} else {
			b.reply(msg, "本会话当前没有待决审批。")
		}
		return
	}
	cd := t.CurrentDecision
	if cd == nil {
		b.reply(msg, fmt.Sprintf("任务 #%s 当前没有待决决策。", shortID(t.ID)))
		return
	}
	if cd.Kind == model.DecisionKindChoice {
		b.reply(msg, fmt.Sprintf("任务 #%s 是选项类决策，文字不可批：请打开 PWA 选择选项。", shortID(t.ID)))
		return
	}
	if cd.Risk == model.RiskL3 {
		b.reply(msg, fmt.Sprintf("任务 #%s 是 L3 破坏性操作，文字审批不可豁免：请打开 PWA 人工处理。", shortID(t.ID)))
		return
	}
	choice := "approve"
	if cmd == "deny" {
		choice = "deny"
	}
	// AC-1.5：已 settled 的决策重复投递 → 幂等复述「已处理」，不二次驱动 adapter。
	if pm.runner.DecisionSettled(t.ID, cd.ID) {
		b.reply(msg, fmt.Sprintf("任务 #%s 的该决策已处理过，无需重复批准。", shortID(t.ID)))
		return
	}
	in := model.Intervention{
		TaskID: t.ID, Kind: "decision", DecisionID: cd.ID,
		Choice: choice, Source: model.SourceIM,
	}
	if err := pm.runner.Intervene(t.ID, in); err != nil {
		if strings.Contains(err.Error(), "已经处理过了") {
			b.reply(msg, fmt.Sprintf("任务 #%s 的该决策已处理过，无需重复批准。", shortID(t.ID)))
			return
		}
		b.reply(msg, fmt.Sprintf("任务 #%s 审批失败：%s", shortID(t.ID), err.Error()))
		return
	}
	verb := "已批准"
	if cmd == "deny" {
		verb = "已拒绝"
	}
	summary := cd.Summary
	if summary == "" {
		summary = cd.ToolName
	}
	if cmd == "deny" {
		// F-2：部分 agent（codebuddy）拒绝审批 = 取消整个 prompt，本轮任务会随之结束；
		// 先给预期，免得用户以为拒绝了还能继续跑。
		b.reply(msg, fmt.Sprintf("%s任务 #%s：%s（部分 agent 会因此结束本轮，任务转为已取消；需要继续请重新发消息）",
			verb, shortID(t.ID), summary))
		return
	}
	b.reply(msg, fmt.Sprintf("%s任务 #%s：%s", verb, shortID(t.ID), summary))
}

// targetApprovalTask 审批 targeting（AC-1.3）：带号按 id 前缀且限同会话；
// 不带号取同会话最近一条 waiting_input(approval)。
func (b *Bridge) targetApprovalTask(pm *pieqiMode, chatID, arg string) *model.Task {
	pending := func(t *model.Task) bool {
		// 任意待决决策都算 targeting 候选；choice / L3 由 handleBotApproval 的守卫拒绝。
		return t.Status == model.TaskWaitingInput && t.CurrentDecision != nil
	}
	if arg != "" {
		t := b.latestChatTask(pm, chatID, func(t *model.Task) bool {
			return strings.HasPrefix(t.ID, strings.ToLower(arg)) && pending(t)
		})
		return t
	}
	return b.latestChatTask(pm, chatID, pending)
}

// latestChatTask 同会话（OriginChatID）满足谓词的最新任务（按 UpdatedAt 降序）。
// debug 任务不属于任何 IM 会话，天然被 OriginChatID 过滤排除。
func (b *Bridge) latestChatTask(pm *pieqiMode, chatID string, pred func(*model.Task) bool) *model.Task {
	var hit *model.Task
	for _, t := range pm.store.List() {
		if t.OriginChatID != chatID || !pred(t) {
			continue
		}
		if hit == nil || t.UpdatedAt.After(hit.UpdatedAt) {
			hit = t
		}
	}
	return hit
}

func (b *Bridge) botStatusText(bot model.Bot, msg model.Message) string {
	pm := b.pieqi
	running, waiting := 0, 0
	for _, t := range pm.store.List() {
		if t.OriginChatID != msg.ChatID {
			continue
		}
		switch t.Status {
		case model.TaskRunning:
			running++
		case model.TaskWaitingInput:
			waiting++
		}
	}
	agent := bot.ExecConfig.Agent
	if agent == "" {
		agent = "未配置"
	}
	path := bot.ExecConfig.ProjectPath
	if path == "" {
		path = "未配置"
	}
	sandbox := "关"
	if bot.ExecConfig.Sandbox {
		sandbox = "开"
	}
	return fmt.Sprintf("员工：%s\n引擎：%s · 项目：%s\n沙箱：%s · 多轮续接：%v\n本会话在途：running %d / waiting_input %d",
		bot.Name, agent, path, sandbox, bot.ExecConfig.ConversationEnabled, running, waiting)
}
