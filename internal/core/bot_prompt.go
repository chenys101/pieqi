package core

import (
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"
)

// BotPromptBlock 是 bot 任务提示词的一个组装块（39bcf023 AC-4.1）。
//
// **注入与预览同源**：bot_flow / debug 建任务与 GET /api/bots/:id/prompt-preview
// 都经 BotPromptBlocks 构造，逐字一致由构造保证，不允许第二份拼接算法。
type BotPromptBlock struct {
	Layer  string `json:"layer"`  // L1 全局 / L3 员工 / CTX 发送者上下文
	Source string `json:"source"` // 来源说明（展示用）
	Text   string `json:"text"`   // 块正文（注入与预览共用）
	Chars  int    `json:"chars"`  // rune 数（前端直接展示，不重算）
}

// BotSenderContext 是 CTX 块的输入：谁在哪个渠道问的。
type BotSenderContext struct {
	Channel     string // lark / wecom / wechat / debug
	ChatType    string // group / p2p / console
	SenderID    string // 飞书 open_id 或 debug-admin
	SenderLabel string // 显示名（空则只用 id）
	At          time.Time
}

func channelLabelCN(ch string) string {
	switch ch {
	case "lark":
		return "飞书"
	case "wecom":
		return "企业微信"
	case "wechat":
		return "微信"
	case "debug":
		return "控制台调试"
	default:
		return ch
	}
}

func chatLabelCT(ctx BotSenderContext) string {
	switch ctx.ChatType {
	case "group":
		return "群聊"
	case "console":
		return "调试"
	default:
		return "单聊"
	}
}

// BotPromptBlocks 组装 L1 + L3 + CTX 三块（顺序固定）。
// globalSysPrompt 为空 / bot.SysPrompt 为空时给占位说明块（预览不撒谎）。
func BotPromptBlocks(globalSysPrompt string, bot model.Bot, ctx BotSenderContext) []BotPromptBlock {
	l1 := strings.TrimSpace(globalSysPrompt)
	if l1 == "" {
		l1 = "（未配置全局系统提示词）"
	}
	l3 := strings.TrimSpace(bot.SysPrompt)
	if l3 == "" {
		l3 = "（未设置员工提示词——本任务只带全局与发送者上下文）"
	}
	sender := ctx.SenderID
	if ctx.SenderLabel != "" {
		sender = ctx.SenderLabel + "（" + ctx.SenderID + "）"
	}
	at := ctx.At
	if at.IsZero() {
		at = time.Now()
	}
	ctxText := fmt.Sprintf("渠道：%s（%s）\n发送者：%s\n时间：%s",
		channelLabelCN(ctx.Channel), chatLabelCT(ctx), sender, at.Format("2006-01-02 15:04"))
	mk := func(layer, source, text string) BotPromptBlock {
		return BotPromptBlock{Layer: layer, Source: source, Text: text, Chars: len([]rune(text))}
	}
	return []BotPromptBlock{
		mk("L1", "全局 · config.yaml", l1),
		mk("L3", "员工提示词 · "+bot.Name, l3),
		mk("CTX", "发送者上下文 · 自动注入", ctxText),
	}
}

// AssembleBotPrompt 把三块以围栏拼在用户原文之前（bot 任务 Prompt 的唯一拼法）。
func AssembleBotPrompt(blocks []BotPromptBlock, content string) string {
	var b strings.Builder
	for _, blk := range blocks {
		b.WriteString("--- " + blk.Layer + " " + blk.Source + " ---\n")
		b.WriteString(blk.Text)
		b.WriteString("\n\n")
	}
	b.WriteString("--- 用户消息 ---\n")
	b.WriteString(content)
	return b.String()
}