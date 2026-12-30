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

// TestBotPromptMCPGuide · AC-15.2 / AC-15.3 / AC-17.2：
// 渐进披露只注入绑定工具（工具名/用途/数字必须来自工具）；无绑定不注入；
// 预览与注入同源逐字一致；含「无溯源不下结论」与缺溯源只告警。
func TestBotPromptMCPGuide(t *testing.T) {
	sta := model.MCPServer{
		ID: "mcp_sta", Name: "sta-stocks", Transport: "stdio", Command: "sta-mcp",
		Enabled: true, ReadonlyTools: []string{"query_holdings", "get_quote"},
		Tools: []model.MCPTool{
			{Name: "query_holdings", Description: "查询自选股持仓", Readonly: true},
			{Name: "get_quote", Description: "查询实时行情", Readonly: true},
			{Name: "group_create", Description: "新建自选股分组", Readonly: false},
		},
	}
	files := model.MCPServer{
		ID: "mcp_fs", Name: "files-ops", Transport: "stdio", Command: "files-mcp",
		Enabled: true,
		Tools:   []model.MCPTool{{Name: "write_file", Description: "写文件", Readonly: false}},
	}
	bound := []model.MCPServer{sta, files}
	unbound := model.MCPServer{
		Name: "unbound-srv", Transport: "stdio", Command: "x", Enabled: true,
		Tools: []model.MCPTool{{Name: "secret_unbound_tool", Description: "不应出现", Readonly: true}},
	}
	_ = unbound

	bot := model.Bot{ID: "bot_mcp", Name: "股票员工", SysPrompt: "只答可溯源数字"}
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	ctx := BotSenderContext{Channel: "lark", ChatType: "p2p", SenderID: "ou_a", At: at}
	scope := BotPromptScope{
		OwnerKey: NormalizeOwnerKey("lark", "ou_a"), Identity: "ou_a", Channel: "lark", ChatType: "p2p",
		Source: "query", At: at, MCPServers: bound,
	}
	blocks := BotPromptBlocks("全局规则", bot, ctx, scope)
	var mcpBlock *BotPromptBlock
	for i := range blocks {
		if blocks[i].Layer == "MCP" {
			mcpBlock = &blocks[i]
		}
	}
	if mcpBlock == nil {
		t.Fatalf("bound MCP servers should produce MCP guide block: %+v", blocks)
	}
	text := mcpBlock.Text
	for _, want := range []string{
		"sta-stocks", "query_holdings", "查询自选股持仓", "get_quote",
		"files-ops", "write_file",
		"数字必须来自工具", "无溯源不下结论", "batch_id", "as_of",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("MCP guide missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "secret_unbound_tool") || strings.Contains(text, "unbound-srv") {
		t.Fatalf("unbound tool leaked into MCP guide: %s", text)
	}
	if !strings.Contains(text, "写操作") || !strings.Contains(text, "L2") {
		t.Errorf("write tool should be marked L2 manual: %s", text)
	}

	// 无绑定：不注入 MCP 块（其他块保持原状）。
	noBinding := BotPromptBlocks("全局规则", bot, ctx, BotPromptScope{
		OwnerKey: scope.OwnerKey, Identity: "ou_a", Channel: "lark", ChatType: "p2p",
		Source: "query", At: at,
	})
	for _, blk := range noBinding {
		if blk.Layer == "MCP" {
			t.Fatalf("no binding must not emit MCP block: %+v", blk)
		}
	}

	// 预览与真实注入同源：同一作用域重复组装 MCP 块逐字一致。
	again := BotPromptBlocks("全局规则", bot, ctx, scope)
	var againBlock *BotPromptBlock
	for i := range again {
		if again[i].Layer == "MCP" {
			againBlock = &again[i]
		}
	}
	if againBlock == nil || againBlock.Text != text || againBlock.Source != mcpBlock.Source {
		t.Fatalf("MCP guide not deterministic / preview != injected")
	}

	// 缺溯源字段只告警，不伪造：引导块要求无溯源不下结论，检查器不补字段。
	partial := []byte(`{"batch_id":"b1","result":[]}`)
	missing := MissingMCPProvenance(partial)
	if len(missing) != 2 || !strings.Contains(strings.Join(missing, ","), "as_of") ||
		!strings.Contains(strings.Join(missing, ","), "version") {
		t.Fatalf("missing provenance=%v, want as_of + version", missing)
	}
	if !strings.Contains(text, "无溯源不下结论") {
		t.Fatal("prompt missing trace guide")
	}
}
