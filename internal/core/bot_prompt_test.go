package core

import (
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

// AC-2.1 / AC-2.4 / AC-10.1：BotPromptBlocks(scope) 支持 owner_key / identity / conversationId；
// 同员工两会话可区分且预览=注入；无参调用保持三块向后兼容。
func TestBotPromptScope(t *testing.T) {
	ms, _ := newTestMemoryStore(t)
	bot := model.Bot{ID: "bot_scope", Name: "小派", SysPrompt: "员工人设"}
	ownerA := NormalizeOwnerKey("lark", "ou_a")
	ownerB := NormalizeOwnerKey("web", "admin")
	_ = ms.AddEntry(bot.ID, "", MemoryTierTeam, "团队记忆条目")
	_ = ms.AddEntry(bot.ID, ownerA, MemoryTierPersonal, "A 的私有记忆")
	_ = ms.AddEntry(bot.ID, ownerB, MemoryTierPersonal, "B 的私有记忆")

	at := time.Date(2026, 12, 29, 9, 30, 0, 0, time.UTC)
	baseCtx := BotSenderContext{Channel: "lark", ChatType: "p2p", SenderID: "ou_a", At: at}

	// 无参（无作用域）向后兼容：仍只有 L1/L3/CTX 三块。
	legacy := BotPromptBlocks("全局规则", bot, baseCtx)
	if len(legacy) != 3 {
		t.Fatalf("no-scope blocks = %d, want 3", len(legacy))
	}
	if legacy[0].Layer != "L1" || legacy[1].Layer != "L3" || legacy[2].Layer != "CTX" {
		t.Errorf("no-scope layer order = %s/%s/%s", legacy[0].Layer, legacy[1].Layer, legacy[2].Layer)
	}

	scopeC1 := BotPromptScope{
		OwnerKey: ownerA, Identity: "ou_a", ConversationID: "conv-1",
		Channel: "lark", ChatType: "p2p", Source: "query", Memory: ms, At: at,
	}
	scopeC2 := scopeC1
	scopeC2.ConversationID = "conv-2"
	scopeBOwner := BotPromptScope{
		OwnerKey: ownerB, Identity: "admin", ConversationID: "conv-1",
		Channel: "web", ChatType: "p2p", Source: "query", Memory: ms, At: at,
	}
	ctxB := BotSenderContext{Channel: "web", ChatType: "p2p", SenderID: "admin", At: at}

	b1 := BotPromptBlocks("全局规则", bot, baseCtx, scopeC1)
	b2 := BotPromptBlocks("全局规则", bot, baseCtx, scopeC2)
	bOwnerB := BotPromptBlocks("全局规则", bot, ctxB, scopeBOwner)

	ctxText := func(blocks []BotPromptBlock) string {
		for _, b := range blocks {
			if b.Layer == "CTX" {
				return b.Text
			}
		}
		return ""
	}
	personalText := func(blocks []BotPromptBlock) string {
		var out []string
		for _, b := range blocks {
			if b.Layer == "MEM" && strings.Contains(b.Source, "个人记忆") {
				out = append(out, b.Text)
			}
		}
		return strings.Join(out, "\n")
	}
	if ctxText(b1) == ctxText(b2) {
		t.Errorf("two conversations should differ in CTX: %q", ctxText(b1))
	}
	if !strings.Contains(ctxText(b1), "会话：conv-1") || !strings.Contains(ctxText(b2), "会话：conv-2") {
		t.Errorf("CTX missing conversation id: %q / %q", ctxText(b1), ctxText(b2))
	}
	if !strings.Contains(personalText(b1), "A 的私有记忆") || strings.Contains(personalText(b1), "B 的私有记忆") {
		t.Errorf("owner A personal wrong: %q", personalText(b1))
	}
	if !strings.Contains(personalText(bOwnerB), "B 的私有记忆") || strings.Contains(personalText(bOwnerB), "A 的私有记忆") {
		t.Errorf("owner B personal wrong: %q", personalText(bOwnerB))
	}
	// 切换回会话 1 与第一次逐字一致（不回退为另一会话）。
	b1Again := BotPromptBlocks("全局规则", bot, baseCtx, scopeC1)
	if len(b1Again) != len(b1) {
		t.Fatalf("switch back block count differs")
	}
	for i := range b1 {
		if b1[i].Text != b1Again[i].Text || b1[i].Source != b1Again[i].Source {
			t.Errorf("switch back block %d differs", i)
		}
	}
	// 预览 = 注入：同一作用域重复组装逐字一致（含记忆块）。
	for _, blocks := range [][]BotPromptBlock{b1, b2, bOwnerB} {
		if len(blocks) < 5 {
			t.Errorf("scoped blocks = %d, want >=5 (L1/L3/CTX/MEM/MEM-personal)", len(blocks))
		}
		// 记忆块必须是数据语义，且不污染系统提示层。
		for _, b := range blocks {
			if b.Layer == "MEM" && !b.Data {
				t.Errorf("MEM block not marked Data: %+v", b)
			}
			if (b.Layer == "L1" || b.Layer == "L3") && strings.Contains(b.Text, "私有记忆") {
				t.Errorf("memory leaked into system layer: %q", b.Text)
			}
		}
	}
}
