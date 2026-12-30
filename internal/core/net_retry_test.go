package core

import (
	"errors"
	"testing"
	"time"
)

// 网络瞬断判据：-32001 + 连接类标记才重试；配额/鉴权/普通错误不重试。
func TestIsTransientNetworkError(t *testing.T) {
	yes := []string{
		// a49fbad3/065392ec 实际落盘错误（magpie 3425 拒连）
		"acp: prompt: code -32001: Network error: 502 连接被拒绝：可能是代理未启动或端口被拦截（connect ECONNREFUSED 127.0.0.1:3425）",
		"code -32001: Network error: socket hang up",
		"code -32001: read ECONNRESET",
		"code -32001: connect ETIMEDOUT 10.0.0.1:443",
		"code -32001: 503 Service Unavailable",
	}
	for _, s := range yes {
		if !isTransientNetworkError(errors.New(s)) {
			t.Errorf("want transient: %s", s)
		}
	}
	no := []string{
		"",
		"acp: prompt: code -32003: Quota exceeded: 429",
		"status=401, unauthorized",
		"prompt cancelled",
		"context length exceeded",
		"502 bad gateway", // 无 -32001 不认（避免误伤其他层文本）
		"code -32001: invalid request", // 无连接类标记不认
	}
	for _, s := range no {
		if isTransientNetworkError(errors.New(s)) {
			t.Errorf("must not be transient: %s", s)
		}
	}
	if isTransientNetworkError(nil) {
		t.Fatal("nil must be safe")
	}
}

// 重试预算：每 Attempt 限额，Attempt+1 重置；退避递增。
func TestNoteNetRetry(t *testing.T) {
	tr := &TaskRunner{}
	for i := 1; i <= maxNetRetry; i++ {
		allowed, n := tr.noteNetRetry("t1", 1)
		if !allowed || n != i {
			t.Fatalf("retry #%d: allowed=%v n=%d", i, allowed, n)
		}
	}
	if allowed, _ := tr.noteNetRetry("t1", 1); allowed {
		t.Fatal("budget must exhaust within same attempt")
	}
	if allowed, n := tr.noteNetRetry("t1", 2); !allowed || n != 1 {
		t.Fatalf("new attempt must reset: allowed=%v n=%d", allowed, n)
	}
	if netRetryDelay(1) != 20*time.Second || netRetryDelay(2) != 40*time.Second || netRetryDelay(3) != 60*time.Second {
		t.Fatal("delays must be 20s/40s/60s")
	}
}