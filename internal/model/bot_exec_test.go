// bot_exec_test.go · TK-01 / N1 · BotExecConfig 的 JSON 契约（AC-1.1 五键齐全）。
package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBotExecConfigJSONShape · 值类型 + MarshalJSON 必须保证：
// 五键即使为空也显式给出、allowed_users 是 [] 而非 null、Bot 内嵌同样生效。
func TestBotExecConfigJSONShape(t *testing.T) {
	raw, err := json.Marshal(BotExecConfig{})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	assertFiveKeysRaw(t, raw)

	// Bot 内嵌 exec_config（GET /api/bots 就是序列化 []Bot）。
	botRaw, err := json.Marshal(Bot{ID: "bot_1", Channel: ChannelLark})
	if err != nil {
		t.Fatalf("Marshal Bot: %v", err)
	}
	var b map[string]json.RawMessage
	if err := json.Unmarshal(botRaw, &b); err != nil {
		t.Fatalf("Unmarshal Bot: %v", err)
	}
	ecRaw, ok := b["exec_config"]
	if !ok {
		t.Fatal("Bot 缺 exec_config 键：" + string(botRaw))
	}
	assertFiveKeysRaw(t, ecRaw)
}

// TestBotExecConfigJSONLegacyCompat · 存量 index.json 没有 exec_config 时按未配置处理，
// 重新序列化仍补齐五键（无迁移脚本）。
func TestBotExecConfigJSONLegacyCompat(t *testing.T) {
	var b Bot
	if err := json.Unmarshal([]byte(`{"id":"bot_old","channel":"lark","role":"admin"}`), &b); err != nil {
		t.Fatalf("Unmarshal legacy: %v", err)
	}
	if b.ExecConfig.Agent != "" || b.ExecConfig.ProjectPath != "" || b.ExecConfig.ConversationEnabled {
		t.Fatalf("存量 Bot 应读到零值 ExecConfig，实际 %+v", b.ExecConfig)
	}
	raw, _ := json.Marshal(b)
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	assertFiveKeysRaw(t, m["exec_config"])
}

func assertFiveKeysRaw(t *testing.T, raw json.RawMessage) {
	t.Helper()
	var ec map[string]json.RawMessage
	if err := json.Unmarshal(raw, &ec); err != nil {
		t.Fatalf("exec_config 不是对象 %q: %v", string(raw), err)
	}
	for _, k := range []string{"agent", "model", "project_path", "conversation_enabled", "allowed_users"} {
		if _, ok := ec[k]; !ok {
			t.Fatalf("exec_config 缺键 %q：%s", k, string(raw))
		}
	}
	if v := strings.TrimSpace(string(ec["allowed_users"])); !strings.HasPrefix(v, "[") {
		t.Fatalf("exec_config.allowed_users 应为数组 []，实际 %q", v)
	}
}
