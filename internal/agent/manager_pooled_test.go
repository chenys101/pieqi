package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// bootstrapAdapter 在 fakeAdapter 上补 BootstrapModeSetter（模拟 ACP 系适配器）。
type bootstrapAdapter struct {
	*fakeAdapter
	mu        sync.Mutex
	bootstrap bool
}

func newBootstrapAdapter(sessionID string) *bootstrapAdapter {
	return &bootstrapAdapter{fakeAdapter: newFakeAdapter(sessionID)}
}

func (a *bootstrapAdapter) SetBootstrapMode(on bool) bool {
	a.mu.Lock()
	a.bootstrap = on
	a.mu.Unlock()
	return true
}

func (a *bootstrapAdapter) bootstrapOn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bootstrap
}

func semLen(s *semaphore) int {
	if s == nil {
		return 0
	}
	return len(s.ch)
}

// 池预置不占项目并发槽、CloseIdle 跳过、只能认领一次（认领时才取槽，Close 释放槽）。
func TestAgentManager_OpenPooled_NoSlotSkipsIdleSingleClaim(t *testing.T) {
	m := NewAgentManager(ManagerConfig{MaxConcurrent: 1, IdleTimeout: time.Second}, nil)
	ad := newBootstrapAdapter("sess-pool")
	var factoryCalls int
	m.primary = func() (AgentAdapter, AgentKind, error) {
		factoryCalls++
		return ad, AgentKindACP, nil
	}
	ctx := context.Background()

	got, fellBack, err := m.OpenPooled(ctx, "lease-1", "proj", SessionConfig{})
	if err != nil || fellBack || got == nil {
		t.Fatalf("OpenPooled adapter=%v fellBack=%v err=%v", got, fellBack, err)
	}
	if factoryCalls != 1 || ad.newSessionN != 1 {
		t.Fatalf("factoryCalls=%d newSessionN=%d, want 1/1", factoryCalls, ad.newSessionN)
	}
	if !ad.bootstrapOn() {
		t.Fatal("OpenPooled must enable bootstrap mode before NewSession")
	}
	// 不占并发槽。
	if n := semLen(m.projectSem("proj")); n != 0 {
		t.Fatalf("pooled open consumed project slot: %d", n)
	}
	// CloseIdle 跳过池化待命会话（即使空闲超过 IdleTimeout）。
	m.CloseIdle(time.Now().Add(time.Hour))
	if m.Adapter("lease-1") == nil {
		t.Fatal("CloseIdle must skip pooled session")
	}

	// 认领：取项目并发槽；二次认领拒绝。
	if err := m.ClaimPooledSession(ctx, "lease-1", "proj"); err != nil {
		t.Fatalf("ClaimPooledSession: %v", err)
	}
	if n := semLen(m.projectSem("proj")); n != 1 {
		t.Fatalf("claim did not take project slot: %d", n)
	}
	if err := m.ClaimPooledSession(ctx, "lease-1", "proj"); !errors.Is(err, ErrSessionNotPooled) {
		t.Fatalf("second claim err=%v, want ErrSessionNotPooled", err)
	}
	if n := semLen(m.projectSem("proj")); n != 1 {
		t.Fatalf("rejected claim leaked slot: %d", n)
	}

	// 关闭释放槽并摘除会话。
	if err := m.CloseWithReason("lease-1", SessionClosePooled); err != nil {
		t.Fatalf("CloseWithReason: %v", err)
	}
	if m.Adapter("lease-1") != nil {
		t.Fatal("session still registered after close")
	}
	if n := semLen(m.projectSem("proj")); n != 0 {
		t.Fatalf("close did not release claimed slot: %d", n)
	}
	if err := m.ClaimPooledSession(ctx, "lease-1", "proj"); !errors.Is(err, ErrSessionNotPooled) {
		t.Fatalf("claim after close err=%v, want ErrSessionNotPooled", err)
	}
}

// 认领时才取并发槽：槽满时认领排队；槽释放后成功；会话在等待期间被关 → 失败且不泄漏槽。
func TestAgentManager_ClaimPooledSession_WaitsForSlotAndHandlesClose(t *testing.T) {
	m := NewAgentManager(ManagerConfig{MaxConcurrent: 1}, nil)
	m.primary = func() (AgentAdapter, AgentKind, error) { return newBootstrapAdapter("sess"), AgentKindACP, nil }
	ctx := context.Background()

	// 先由一个普通会话占满唯一的项目并发槽。
	if _, _, err := m.Open(ctx, "holder", "proj", SessionConfig{}); err != nil {
		t.Fatalf("Open holder: %v", err)
	}
	if _, _, err := m.OpenPooled(ctx, "lease-wait", "proj", SessionConfig{}); err != nil {
		t.Fatalf("OpenPooled: %v", err)
	}
	claimed := make(chan error, 1)
	go func() { claimed <- m.ClaimPooledSession(ctx, "lease-wait", "proj") }()
	select {
	case err := <-claimed:
		t.Fatalf("ClaimPooledSession returned while slot occupied: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	// 释放占槽会话 → 认领拿到槽。
	if err := m.CloseWithReason("holder", SessionCloseOther); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-claimed:
		if err != nil {
			t.Fatalf("ClaimPooledSession after slot free: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ClaimPooledSession did not return after slot released")
	}
	if n := semLen(m.projectSem("proj")); n != 1 {
		t.Fatalf("slot not held by claimed session: %d", n)
	}
	_ = m.CloseWithReason("lease-wait", SessionClosePooled)

	// 等待槽期间会话被关闭：认领失败且不泄漏槽。
	if _, _, err := m.Open(ctx, "holder2", "proj", SessionConfig{}); err != nil {
		t.Fatalf("Open holder2: %v", err)
	}
	if _, _, err := m.OpenPooled(ctx, "lease-closed", "proj", SessionConfig{}); err != nil {
		t.Fatalf("OpenPooled lease-closed: %v", err)
	}
	closedErr := make(chan error, 1)
	go func() { closedErr <- m.ClaimPooledSession(ctx, "lease-closed", "proj") }()
	time.Sleep(30 * time.Millisecond)
	// 关闭等待中的池会话（无槽可释放，sem=nil），再释放占槽会话让认领继续。
	_ = m.CloseWithReason("lease-closed", SessionClosePooled)
	_ = m.CloseWithReason("holder2", SessionCloseOther)
	select {
	case err := <-closedErr:
		if !errors.Is(err, ErrSessionNotPooled) {
			t.Fatalf("claim of closed pooled session err=%v, want ErrSessionNotPooled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("claim of closed pooled session did not return")
	}
	if n := semLen(m.projectSem("proj")); n != 0 {
		t.Fatalf("closed-during-claim leaked project slot: %d", n)
	}
}

// 适配器不支持 Bootstrap 隔离 → OpenPooled fail-closed（关闭适配器、不登记会话、不占槽、不回退）。
func TestAgentManager_OpenPooled_RequiresBootstrapSupportNoFallback(t *testing.T) {
	m := NewAgentManager(ManagerConfig{MaxConcurrent: 1}, nil)
	plain := newFakeAdapter("sess-plain")
	m.primary = func() (AgentAdapter, AgentKind, error) { return plain, AgentKindACP, nil }
	fb := newFakeAdapter("sess-fallback")
	m.fallback = func() (AgentAdapter, AgentKind, error) { return fb, AgentKindPrint, nil }

	a, _, err := m.OpenPooled(context.Background(), "lease-plain", "proj", SessionConfig{})
	if !errors.Is(err, ErrBootstrapMode) || a != nil {
		t.Fatalf("OpenPooled with non-bootstrap adapter adapter=%v err=%v, want ErrBootstrapMode", a, err)
	}
	if plain.closeCount() != 1 {
		t.Fatalf("unsupported adapter closeCount=%d, want 1", plain.closeCount())
	}
	if fb.newSessionN != 0 {
		t.Fatalf("pooled open must not fall back to print adapter: newSessionN=%d", fb.newSessionN)
	}
	if len(m.sessions) != 0 {
		t.Fatalf("failed OpenPooled left session registered: %d", len(m.sessions))
	}
	if n := semLen(m.projectSem("proj")); n != 0 {
		t.Fatalf("failed OpenPooled consumed project slot: %d", n)
	}
}
