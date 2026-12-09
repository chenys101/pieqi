package lark

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

// TestAdapter_LongConnMode_StartRequiresAppID 验证 NewLongConn 构造的
// Adapter 处于 longconn 模式:Start 在缺少 app_id 时立即返回错误(说明
// Start 真的进入了长连接分支,而不是 webhook 模式的 no-op)。
func TestAdapter_LongConnMode_StartRequiresAppID(t *testing.T) {
	a := NewLongConn("", "") // 空 app_id → Start 应返回错误
	err := a.Start(context.Background())
	if err == nil {
		t.Fatal("Start with empty app_id should error in longconn mode")
	}
}

// TestAdapter_WebhookMode_StartIsNoop 验证 webhook 模式 Start 保持 no-op
// (回归保护:不能因为加 longconn 把 webhook 模式搞坏)。
func TestAdapter_WebhookMode_StartIsNoop(t *testing.T) {
	a := New("app", "secret", "verify", "encrypt")
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("webhook mode Start should be no-op, got err: %v", err)
	}
}

// TestAdapter_OnMessageRegistered 验证 OnMessage 回调可以注册并被调用。
func TestAdapter_OnMessageRegistered(t *testing.T) {
	a := New("app", "secret", "verify", "encrypt")
	called := false
	a.OnMessage(func(msg model.Message) { called = true })
	if a.onMessage == nil {
		t.Fatal("onMessage callback not set")
	}
	a.onMessage(model.Message{})
	if !called {
		t.Fatal("onMessage callback not invoked")
	}
}

// TestAdapter_SetConfig_UpdatesFieldsAndClearsToken 验证 SetConfig 更新凭据/
// 接入方式并清空缓存的 tenant_access_token（强制下次用新凭据刷新）。
func TestAdapter_SetConfig_UpdatesFieldsAndClearsToken(t *testing.T) {
	a := New("old_app", "old_secret", "old_vt", "old_ek")

	// 预置一个假 token 缓存
	a.tokenMu.Lock()
	a.accessToken = "cached_token"
	a.tokenExpiry = time.Now().Add(time.Hour)
	a.tokenMu.Unlock()

	a.SetConfig("new_app", "new_secret", "new_vt", "new_ek", "longconn")

	appID, appSecret, verifyToken, encryptKey, eventMode := a.configSnapshot()
	if appID != "new_app" || appSecret != "new_secret" ||
		verifyToken != "new_vt" || encryptKey != "new_ek" || eventMode != "longconn" {
		t.Fatalf("fields not updated: app=%s sec=%s vt=%s ek=%s mode=%s",
			appID, appSecret, verifyToken, encryptKey, eventMode)
	}

	a.tokenMu.RLock()
	tok := a.accessToken
	exp := a.tokenExpiry
	a.tokenMu.RUnlock()
	if tok != "" {
		t.Fatalf("accessToken not cleared, got %q", tok)
	}
	if !exp.IsZero() {
		t.Fatalf("tokenExpiry not cleared, got %v", exp)
	}
}

// --- Send 的 @ 片段（AC-3.4） ---

// roundTripFunc 把 http.RoundTripper 做成函数，用于拦截 Send 的 HTTP 请求
// （不真打 open.feishu.cn）。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// newCapturingAdapter 返回一个 token 已缓存、HTTP 请求被捕获的 Adapter。
func newCapturingAdapter() (*Adapter, *[]map[string]any) {
	var bodies []map[string]any
	a := New("app", "secret", "", "")
	a.tokenMu.Lock()
	a.accessToken = "cached_token"
	a.tokenExpiry = time.Now().Add(time.Hour)
	a.tokenMu.Unlock()
	a.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		bodies = append(bodies, body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
		}, nil
	})}
	return a, &bodies
}

func replyTextOf(t *testing.T, body map[string]any) string {
	t.Helper()
	raw, ok := body["content"].(string)
	if !ok {
		t.Fatalf("content is not a string: %#v", body["content"])
	}
	var c struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("content is not valid JSON: %v (%s)", err, raw)
	}
	return c.Text
}

// TestSendMentionsUser 验证群聊回复把 <at user_id="..."> 拼在正文首段；
// 不带 MentionUserID 时不出现 at 片段（普通单聊回复保持原样）。
func TestSendMentionsUser(t *testing.T) {
	a, bodies := newCapturingAdapter()

	err := a.Send(context.Background(), model.ReplyTarget{
		ChatID:        "oc_group",
		MentionUserID: "ou_asker",
	}, "帮你看好了")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	if len(*bodies) != 1 {
		t.Fatalf("requests = %d, want 1", len(*bodies))
	}
	body := (*bodies)[0]
	if body["receive_id"] != "oc_group" {
		t.Errorf("receive_id = %v, want oc_group", body["receive_id"])
	}
	text := replyTextOf(t, body)
	if !strings.HasPrefix(text, `<at user_id="ou_asker"></at> `) {
		t.Errorf("reply should start with the at segment, got %q", text)
	}
	if !strings.Contains(text, "帮你看好了") {
		t.Errorf("reply body lost: %q", text)
	}

	if err := a.Send(context.Background(), model.ReplyTarget{ChatID: "oc_p2p"}, "普通回复"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	plain := replyTextOf(t, (*bodies)[1])
	if strings.Contains(plain, "<at ") {
		t.Errorf("p2p reply must not contain an at segment: %q", plain)
	}
}
