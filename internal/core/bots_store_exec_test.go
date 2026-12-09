// bots_store_exec_test.go · TK-01 / N1 · BotStore 对 exec_config 的读写与整体替换（AC-1.1、AC-1.2）。
package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// newTestBotStore（见 bots_store_test.go）返回 (*BotStore, dir)。

// TestBotsStoreExecConfigRoundTrip · 五字段写入 index.json 后重开仍能读回。
func TestBotsStoreExecConfigRoundTrip(t *testing.T) {
	s, dir := newTestBotStore(t)
	proj := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	cfg := model.BotExecConfig{
		Agent:               "claude",
		Model:               "sonnet",
		ProjectPath:         proj,
		ConversationEnabled: true,
		AllowedUsers:        []string{"ou_a", "ou_b"},
	}
	created, err := s.Create(model.Bot{Channel: model.ChannelLark, ExecConfig: cfg})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !reflect.DeepEqual(created.ExecConfig, cfg) {
		t.Fatalf("Create 返回 ExecConfig = %+v, want %+v", created.ExecConfig, cfg)
	}
	if got, _ := s.Get(created.ID); !reflect.DeepEqual(got.ExecConfig, cfg) {
		t.Fatalf("Get ExecConfig = %+v, want %+v", got.ExecConfig, cfg)
	}

	// index.json 里必须是一个含五键的 exec_config 对象，allowed_users 是数组。
	assertIndexExecConfigShape(t, filepath.Join(dir, "index.json"))

	// 重开 store（真正走 load 的 json.Unmarshal）仍读到同一份配置。
	reopened, err := NewBotStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := reopened.List()
	if len(got) != 1 {
		t.Fatalf("reopened List() = %d, want 1", len(got))
	}
	if !reflect.DeepEqual(got[0].ExecConfig, cfg) {
		t.Fatalf("reopened ExecConfig = %+v, want %+v", got[0].ExecConfig, cfg)
	}
}

// TestBotsStoreExecConfigOverallReplacement · BotPatch.ExecConfig 是整体替换：
// nil=不改；非 nil=用整个对象替换（对象里没给的字段归零值，而非保留旧值）。
func TestBotsStoreExecConfigOverallReplacement(t *testing.T) {
	s, _ := newTestBotStore(t)
	bot, err := s.Create(model.Bot{Channel: model.ChannelLark})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	cfg1 := model.BotExecConfig{
		Agent:               "claude",
		Model:               "m1",
		ProjectPath:         "/p1",
		ConversationEnabled: true,
		AllowedUsers:        []string{"u1"},
	}
	if _, err := s.Update(bot.ID, BotPatch{ExecConfig: &cfg1}); err != nil {
		t.Fatalf("Update cfg1: %v", err)
	}
	if got, _ := s.Get(bot.ID); !reflect.DeepEqual(got.ExecConfig, cfg1) {
		t.Fatalf("after cfg1 = %+v, want %+v", got.ExecConfig, cfg1)
	}

	// 只改名（ExecConfig=nil）→ 执行配置原封不动。
	name := "改名"
	if _, err := s.Update(bot.ID, BotPatch{Name: &name}); err != nil {
		t.Fatalf("Update name: %v", err)
	}
	if got, _ := s.Get(bot.ID); !reflect.DeepEqual(got.ExecConfig, cfg1) {
		t.Fatalf("nil ExecConfig 改动了执行配置：%v", got.ExecConfig)
	}

	// 整体替换：只给 Agent，其余字段必须被清空（不是与 cfg1 合并）。
	cfg2 := model.BotExecConfig{Agent: "qoder"}
	if _, err := s.Update(bot.ID, BotPatch{ExecConfig: &cfg2}); err != nil {
		t.Fatalf("Update cfg2: %v", err)
	}
	got, _ := s.Get(bot.ID)
	if !reflect.DeepEqual(got.ExecConfig, cfg2) {
		t.Fatalf("整体替换后 = %+v, want %+v（Model 等应被清空）", got.ExecConfig, cfg2)
	}
	if got.ExecConfig.Model != "" || got.ExecConfig.ProjectPath != "" || got.ExecConfig.ConversationEnabled {
		t.Fatalf("整体替换未清空旧字段：%+v", got.ExecConfig)
	}
}

// TestBotsStoreExecConfigDefaultEmpty · 存量 / 新建 Bot 无 exec_config 时，
// index.json 仍写出一个五键齐全、allowed_users=[]
// 的对象（兼容：缺字段 = 未配置，不省略键、不写 null）。
func TestBotsStoreExecConfigDefaultEmpty(t *testing.T) {
	s, dir := newTestBotStore(t)
	if _, err := s.Create(model.Bot{Channel: model.ChannelLark}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	assertIndexExecConfigShape(t, filepath.Join(dir, "index.json"))

	// 模拟「存量 index.json 无 exec_config」：反序列化为零值后，再序列化仍五键齐全。
	legacy := `[{"id":"bot_old","channel":"lark","name":"old","role":"admin","sys_prompt":"","app_id":"","created_at":"0001-01-01T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy index: %v", err)
	}
	reopened, err := NewBotStore(dir)
	if err != nil {
		t.Fatalf("reopen legacy: %v", err)
	}
	raw, _ := json.Marshal(reopened.List()[0])
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal bot: %v", err)
	}
	ecRaw, ok := m["exec_config"]
	if !ok {
		t.Fatal("存量 Bot 重新序列化后缺 exec_config")
	}
	assertExecConfigRaw(t, ecRaw)
}

// assertIndexExecConfigShape 读 index.json，校验第一台 bot 的 exec_config 形状。
func assertIndexExecConfigShape(t *testing.T, indexPath string) {
	t.Helper()
	data, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var bots []map[string]json.RawMessage
	if err := json.Unmarshal(data, &bots); err != nil {
		t.Fatalf("parse index.json: %v", err)
	}
	if len(bots) != 1 {
		t.Fatalf("index.json 有 %d 台 bot, want 1", len(bots))
	}
	ecRaw, ok := bots[0]["exec_config"]
	if !ok {
		t.Fatal("index.json 缺 exec_config 键")
	}
	assertExecConfigRaw(t, ecRaw)
}

// assertExecConfigRaw 校验 exec_config 对象的五键齐全 + allowed_users 是数组。
func assertExecConfigRaw(t *testing.T, raw json.RawMessage) {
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
		t.Fatalf("exec_config.allowed_users 应为数组，实际 %q", v)
	}
}
