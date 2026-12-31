package core

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"
)

// S2c 审批超时语义回归（先写测试证明现状，再改实现）。
//
// 旧语义：到点即 Deny → agent 对端取消整轮（prompt cancelled）→ 夜间空转。
// 新语义：到点只发提醒/通知（timeout_notice），保持 waiting_input（进程活）；
// 到总上限（approval_max_wait）才以显式 approval timeout 错误终止任务。
func TestApprovalTimeout_ReminderDoesNotDeny(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWire(t, 40*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(time.Minute)

	fa.emitPerm(permReq("req-remind", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	// 等第一次提醒触发（40ms），但远未到 1m 总上限。
	deadline := time.Now().Add(time.Second)
	sawReminder := false
	for time.Now().Before(deadline) {
		for _, txt := range *notifyTexts {
			if strings.Contains(txt, "已等待") {
				sawReminder = true
			}
		}
		if sawReminder {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !sawReminder {
		t.Fatalf("到点未发提醒通知: %v", *notifyTexts)
	}

	// 超时触发后不得 Deny、不得把任务推回 running / failed。
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d after timeout notice, want 0", got)
	}
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Fatalf("status=%q after timeout notice, want waiting_input", tt.Status)
	}
	if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-remind" {
		t.Fatalf("CurrentDecision=%+v, want req-remind kept", tt.CurrentDecision)
	}
	if tt.Error != "" {
		t.Fatalf("Error=%q, want empty (not failed at reminder)", tt.Error)
	}

	// 必须留下 timeout_notice 事件（等价事件）。
	found := false
	for _, ev := range tt.Events {
		if ev.Type == model.EventApprovalTimeoutNotice {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("no timeout_notice event in %d events", len(tt.Events))
	}
	// 提醒文案不能再说"自动拒绝"。
	for _, txt := range *notifyTexts {
		if strings.Contains(txt, "自动拒绝") {
			t.Fatalf("reminder text still claims auto-deny: %q", txt)
		}
	}
}

func TestApprovalTimeout_MaxWaitFailsInfra(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWire(t, 30*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(120 * time.Millisecond)

	fa.emitPerm(permReq("req-max", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	waitForStatus(t, store, taskID, model.TaskFailed, 2*time.Second)

	tt, _ := store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Fatalf("CurrentDecision not cleared on approval timeout: %+v", tt.CurrentDecision)
	}
	if !strings.HasPrefix(tt.Error, "approval timeout") {
		t.Fatalf("Error=%q, want prefix 'approval timeout'", tt.Error)
	}
	if !isInfraFailure(tt.Error) {
		t.Fatalf("Error=%q not classified as infra failure", tt.Error)
	}
	if strings.Contains(strings.ToLower(tt.Error), "prompt cancelled") {
		t.Fatalf("Error=%q must not masquerade as prompt cancelled", tt.Error)
	}
	if got := fa.denyCount(); got != 1 {
		t.Fatalf("deny calls=%d at max wait, want 1 (unblock agent)", got)
	}
	sawExpired := false
	for _, txt := range *notifyTexts {
		if strings.Contains(txt, "approval timeout") || strings.Contains(txt, "已终止") {
			sawExpired = true
		}
	}
	if !sawExpired {
		t.Fatalf("no expired notify text in %v", *notifyTexts)
	}
}

// --- fake 时钟/定时器（S2c 测试：不依赖真实 sleep，确定性覆盖提醒/到期） ---

type fakePermClock struct {
	mu     sync.Mutex
	cur    time.Time
	timers []*fakePermTimer
}

type fakePermTimer struct {
	clock   *fakePermClock
	due     time.Time
	fn      func()
	stopped bool
	fired   bool
}

func (t *fakePermTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}

func (c *fakePermClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakePermClock) schedule(d time.Duration, fn func()) permTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakePermTimer{clock: c, due: c.cur.Add(d), fn: fn}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakePermClock) advance(d time.Duration) {
	c.mu.Lock()
	c.cur = c.cur.Add(d)
	now := c.cur
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *fakePermTimer
		for _, t := range c.timers {
			if t.stopped || t.fired || t.due.After(now) {
				continue
			}
			if next == nil || t.due.Before(next.due) {
				next = t
			}
		}
		if next == nil {
			c.mu.Unlock()
			return
		}
		next.fired = true
		fn := next.fn
		c.mu.Unlock()
		fn()
	}
}

func installFakePermClock(pw *PermissionWire) *fakePermClock {
	c := &fakePermClock{cur: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)}
	pw.mu.Lock()
	pw.now = c.now
	pw.schedule = c.schedule
	pw.mu.Unlock()
	return c
}

// TestApprovalTimeout_FakeClockReminderThenExpire 用 fake 时钟覆盖：
// 2h 提醒不拒绝 → 4h 再次提醒 → 6h 达上限 failed + approval timeout + infra。
func TestApprovalTimeout_FakeClockReminderThenExpire(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWire(t, 2*time.Hour)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(6 * time.Hour)
	clock := installFakePermClock(pw)

	fa.emitPerm(permReq("req-fc", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	countNotice := func(kind string) int {
		tt, _ := store.Get(taskID)
		n := 0
		for _, ev := range tt.Events {
			if ev.Type != model.EventApprovalTimeoutNotice {
				continue
			}
			var p model.ApprovalTimeoutNoticePayload
			if json.Unmarshal(ev.Input, &p) == nil && p.Kind == kind {
				n++
			}
		}
		return n
	}

	clock.advance(2*time.Hour - time.Second)
	if got := countNotice("reminder"); got != 0 {
		t.Fatalf("reminder fired too early: %d", got)
	}
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d before reminder, want 0", got)
	}

	clock.advance(time.Second) // t=2h
	if got := countNotice("reminder"); got != 1 {
		t.Fatalf("reminder events=%d at 2h, want 1", got)
	}
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d at reminder, want 0", got)
	}
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput || tt.CurrentDecision == nil || tt.Error != "" {
		t.Fatalf("after reminder status=%q decision=%+v err=%q, want waiting_input kept", tt.Status, tt.CurrentDecision, tt.Error)
	}
	// 提醒后应重排下一次提醒（间隔仍为 2h）。
	clock.advance(2 * time.Hour) // t=4h
	if got := countNotice("reminder"); got != 2 {
		t.Fatalf("reminder events=%d at 4h, want 2", got)
	}
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d at 4h, want 0", got)
	}

	clock.advance(2 * time.Hour) // t=6h 达总上限
	waitForStatus(t, store, taskID, model.TaskFailed, time.Second)
	tt, _ = store.Get(taskID)
	if !strings.HasPrefix(tt.Error, "approval timeout") || !isInfraFailure(tt.Error) {
		t.Fatalf("Error=%q, want approval timeout + infra", tt.Error)
	}
	if tt.CurrentDecision != nil {
		t.Fatalf("CurrentDecision not cleared: %+v", tt.CurrentDecision)
	}
	if got := fa.denyCount(); got != 1 {
		t.Fatalf("deny calls=%d at max wait, want 1", got)
	}
	if got := countNotice("expired"); got != 1 {
		t.Fatalf("expired events=%d, want 1", got)
	}
	sawExpiredText := false
	for _, txt := range *notifyTexts {
		if strings.Contains(txt, "approval timeout") {
			sawExpiredText = true
		}
	}
	if !sawExpiredText {
		t.Fatalf("expired notify missing: %v", *notifyTexts)
	}
}

// TestApprovalTimeout_HookServiceConsistent HookService 超时路径与 PermissionWire 一致：
// 到提醒间隔只通知不 Deny；达总上限返回 deny + "approval timeout" 并触发 expired 通知。
func TestApprovalTimeout_HookServiceConsistent(t *testing.T) {
	h := NewHookService(2 * time.Hour)
	h.SetApprovalMaxWait(6 * time.Hour)
	clock := &fakePermClock{cur: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)}
	h.mu.Lock()
	h.now = clock.now
	h.schedule = clock.schedule
	h.mu.Unlock()

	var mu sync.Mutex
	var notices []string
	h.SetOnTimeoutNotice(func(taskID, decisionID, toolName, summary, kind string, waited, maxWait time.Duration) {
		mu.Lock()
		notices = append(notices, kind)
		mu.Unlock()
	})
	var decisions []string
	h.SetOnDecision(func(taskID, decisionID, toolName, decision, reason string) {
		mu.Lock()
		decisions = append(decisions, decision+":"+reason)
		mu.Unlock()
	})
	noticeCount := func(kind string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, k := range notices {
			if k == kind {
				n++
			}
		}
		return n
	}

	resultCh := make(chan HookResult, 1)
	go func() {
		resultCh <- h.RegisterPending(HookPayload{TaskID: "t-hook", ToolName: "Bash", ToolUseID: "c-hook", Summary: "rm -rf x"})
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !h.HasPending("t-hook") {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.HasPending("t-hook") {
		t.Fatal("pending not registered")
	}

	clock.advance(2 * time.Hour)
	waitFor(t, time.Second, "hook reminder", func() bool { return noticeCount("reminder") == 1 })
	if !h.HasPending("t-hook") {
		t.Fatal("reminder must keep pending")
	}
	select {
	case r := <-resultCh:
		t.Fatalf("reminder must not deny/return: %+v", r)
	default:
	}
	mu.Lock()
	if len(decisions) != 0 {
		t.Fatalf("reminder must not emit decision: %v", decisions)
	}
	mu.Unlock()

	clock.advance(2 * time.Hour)
	waitFor(t, time.Second, "second hook reminder", func() bool { return noticeCount("reminder") == 2 })
	if !h.HasPending("t-hook") {
		t.Fatal("second reminder must keep pending")
	}

	clock.advance(2 * time.Hour) // t=6h 达上限
	select {
	case r := <-resultCh:
		if r.PermissionDecision != "deny" || r.Reason != "approval timeout" {
			t.Fatalf("expired result=%+v, want deny/approval timeout", r)
		}
	case <-time.After(time.Second):
		t.Fatal("HookService did not return at max wait")
	}
	if h.HasPending("t-hook") {
		t.Fatal("pending should clear at max wait")
	}
	waitFor(t, time.Second, "hook expired notice", func() bool { return noticeCount("expired") == 1 })
	mu.Lock()
	found := false
	for _, d := range decisions {
		if d == "deny:approval timeout" {
			found = true
		}
	}
	mu.Unlock()
	if !found {
		t.Fatalf("expired decision missing: %v", decisions)
	}
}
