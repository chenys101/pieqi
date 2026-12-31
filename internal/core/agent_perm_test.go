package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// fakePermAdapter 测试用 AgentAdapter：存储 OnPermissionRequest/OnToolCallUpdate 回调供手动触发，
// 并记录 Approve/Deny 调用。模拟 ACP RequestPermission/SessionUpdate 到达时触发已注册回调。
type fakePermAdapter struct {
	onDelta     agent.ContentDeltaFunc
	onPerm      agent.PermissionRequestFunc
	onPermEnded agent.PermissionEndedFunc
	onToolCall  agent.ToolCallUpdateFunc
	done        chan struct{}

	mu           sync.Mutex
	approveCalls []fakeApproveCall
	denyCalls    []string
}

type fakeApproveCall struct {
	reqID    string
	optionID string
}

func newFakePermAdapter() *fakePermAdapter {
	return &fakePermAdapter{done: make(chan struct{})}
}

func (f *fakePermAdapter) NewSession(context.Context, agent.SessionConfig) (string, error) {
	return "sess", nil
}
func (f *fakePermAdapter) RealSessionID(sessionID string) string              { return sessionID }
func (f *fakePermAdapter) SendPrompt(context.Context, string, string) error   { return nil }
func (f *fakePermAdapter) OnContentDelta(fn agent.ContentDeltaFunc)           { f.onDelta = fn }
func (f *fakePermAdapter) OnPermissionRequest(fn agent.PermissionRequestFunc) { f.onPerm = fn }
func (f *fakePermAdapter) OnPermissionEnded(fn agent.PermissionEndedFunc)     { f.onPermEnded = fn }
func (f *fakePermAdapter) OnToolCallUpdate(fn agent.ToolCallUpdateFunc)       { f.onToolCall = fn }
func (f *fakePermAdapter) Approve(_ context.Context, reqID, optionID string) error {
	f.mu.Lock()
	f.approveCalls = append(f.approveCalls, fakeApproveCall{reqID, optionID})
	f.mu.Unlock()
	return nil
}
func (f *fakePermAdapter) Deny(_ context.Context, reqID string) error {
	f.mu.Lock()
	f.denyCalls = append(f.denyCalls, reqID)
	f.mu.Unlock()
	return nil
}
func (f *fakePermAdapter) RespondPermission(ctx context.Context, reqID string, allow bool, optionID string) error {
	if allow {
		return f.Approve(ctx, reqID, optionID)
	}
	return f.Deny(ctx, reqID)
}
func (f *fakePermAdapter) InjectToolResult(context.Context, string, string, string, bool) error {
	return nil
}
func (f *fakePermAdapter) Cancel(context.Context, string) error { return nil }
func (f *fakePermAdapter) Close(context.Context) error          { return nil }
func (f *fakePermAdapter) Done() <-chan struct{}                { return f.done }

// emitPerm 手动触发已注册的 OnPermissionRequest 回调（模拟 ACP RequestPermission 到达）。
func (f *fakePermAdapter) emitPerm(req agent.PermissionRequest) {
	if f.onPerm != nil {
		f.onPerm(req)
	}
}

// emitToolCall 手动触发已注册的 OnToolCallUpdate 回调（模拟 ACP SessionUpdate 到达）。
func (f *fakePermAdapter) emitToolCall(info agent.ToolCallUpdateInfo) {
	if f.onToolCall != nil {
		f.onToolCall(info)
	}
}

func (f *fakePermAdapter) approveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.approveCalls)
}
func (f *fakePermAdapter) denyCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.denyCalls)
}
func (f *fakePermAdapter) lastApprove() (string, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.approveCalls) == 0 {
		return "", "", false
	}
	c := f.approveCalls[len(f.approveCalls)-1]
	return c.reqID, c.optionID, true
}

// setupPermWire 构造一套 wired 环境：fake adapter + bus + 订阅 + store + 一个 running task。
// task 带 IM 来源渠道，便于验证 notify 回调。免审名单默认关闭（nil）。
func setupPermWire(t *testing.T, timeout time.Duration) (*fakePermAdapter, *EventBus, *Subscription, *TaskStore, string, *PermissionWire, *[]string) {
	t.Helper()
	return setupPermWireAuto(t, timeout, nil)
}

// setupPermWireAuto 同 setupPermWire，但按 autoApprove 名单配置免审。
func setupPermWireAuto(t *testing.T, timeout time.Duration, autoApprove []string) (*fakePermAdapter, *EventBus, *Subscription, *TaskStore, string, *PermissionWire, *[]string) {
	t.Helper()
	bus := NewEventBus()
	sub := bus.Subscribe(64)
	store := newTestTaskStore(t)
	tt, err := store.Create(&model.Task{
		ProjectID:      "p",
		Prompt:         "hi",
		Status:         model.TaskRunning,
		OriginChannel:  "im",
		OriginChatID:   "c1",
		OriginIdentity: "u1",
	})
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakePermAdapter()
	var notifyTexts []string
	var notifyMu sync.Mutex
	notify := func(_ *model.Task, text string) {
		notifyMu.Lock()
		notifyTexts = append(notifyTexts, text)
		notifyMu.Unlock()
	}
	pw := WirePermission(fa, bus, store, tt.ID, notify, timeout, autoApprove, nil)
	return fa, bus, sub, store, tt.ID, pw, &notifyTexts
}

// standardOptions 一组典型的 ACP 权限选项（allow_once/allow_always/reject_once/reject_always）。
func standardOptions() []agent.PermissionOption {
	return []agent.PermissionOption{
		{ID: "o1", Name: "Allow Once", Kind: agent.PermissionOptionAllowOnce},
		{ID: "o2", Name: "Allow Always", Kind: agent.PermissionOptionAllowAlways},
		{ID: "o3", Name: "Reject Once", Kind: agent.PermissionOptionRejectOnce},
		{ID: "o4", Name: "Reject Always", Kind: agent.PermissionOptionRejectAlways},
	}
}

// permReq 构造一个权限请求。
func permReq(reqID, title, kind string, opts []agent.PermissionOption) agent.PermissionRequest {
	return agent.PermissionRequest{
		ReqID:      reqID,
		SessionID:  "sess",
		ToolCallID: reqID,
		ToolTitle:  title,
		ToolKind:   kind,
		Options:    opts,
	}
}

// permReqCmd 带 shell 命令原文（RawInput.command），供配方级会话免审用例使用。
func permReqCmd(reqID, title, kind, command string, opts []agent.PermissionOption) agent.PermissionRequest {
	req := permReq(reqID, title, kind, opts)
	raw, _ := json.Marshal(map[string]any{"command": command})
	req.RawInput = raw
	return req
}

// waitForStatus 轮询 store 直到 task 进入期望状态或超时。
func waitForStatus(t *testing.T, store *TaskStore, taskID string, want model.TaskStatus, wait time.Duration) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if tt, ok := store.Get(taskID); ok && tt.Status == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	tt, _ := store.Get(taskID)
	t.Fatalf("task status=%q, want %q (timed out)", tt.Status, want)
}

// findTaskUpdated 在事件列表中找到第一个 task_updated 事件，返回其 Task。
func findTaskUpdated(t *testing.T, evs []Event) *model.Task {
	t.Helper()
	for _, ev := range evs {
		if ev.Type == "task_updated" && ev.Task != nil {
			return ev.Task
		}
	}
	t.Fatalf("no task_updated event in %+v", evs)
	return nil
}

// TestWirePermission_RequestTriggersWaitingInput 收到权限请求 → task 进 waiting_input +
// CurrentDecision 正确 + task_updated 发出 + IM notify 调用。
func TestWirePermission_RequestTriggersWaitingInput(t *testing.T) {
	fa, _, sub, store, taskID, pw, notifyTexts := setupPermWire(t, 30*time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-1", "Bash", "execute", standardOptions()))

	evs := drainEvents(sub, 80*time.Millisecond)
	tt := findTaskUpdated(t, evs)

	if tt.Status != model.TaskWaitingInput {
		t.Fatalf("status=%q, want waiting_input", tt.Status)
	}
	if tt.CurrentDecision == nil {
		t.Fatal("CurrentDecision nil")
	}
	cd := tt.CurrentDecision
	if cd.ID != "req-1" {
		t.Errorf("decision.ID=%q, want req-1", cd.ID)
	}
	if cd.Kind != model.DecisionKindApproval {
		t.Errorf("decision.Kind=%q, want approval", cd.Kind)
	}
	// 标题是"一屏读得完的一句话"：这条请求的 title 本来就短（"Bash"），原样保留。
	if cd.ToolName != "Bash" {
		t.Errorf("decision.ToolName=%q, want Bash", cd.ToolName)
	}
	// 摘要是要人批的正文：**全文原样**，不再拼 " (execute)"（kind 语义已由标题/风险承载）。
	if cd.Summary != "Bash" {
		t.Errorf("decision.Summary=%q, want 原样 title", cd.Summary)
	}
	// approve_session / approve_turn 出现在 Options 里 = 告诉前端"这条路径支持同类免审"。
	wantOpts := []string{"approve", "deny", "approve_session", "approve_turn"}
	if len(cd.Options) != len(wantOpts) {
		t.Fatalf("decision.Options=%v, want %v", cd.Options, wantOpts)
	}
	for i, w := range wantOpts {
		if cd.Options[i] != w {
			t.Errorf("decision.Options[%d]=%q, want %q", i, cd.Options[i], w)
		}
	}

	// IM notify 应被调用一次，文案含任务号、风险等级与摘要。
	// 文案刻意不再写"需要决策"——IM 那条要能一眼看完"什么任务、什么操作、多重"，
	// 而任务的等待状态由卡片/PWA 呈现，重复一遍只是占屏。
	if len(*notifyTexts) == 0 {
		t.Fatal("IM notify not called")
	}
	if !strings.Contains((*notifyTexts)[0], taskID[:8]) {
		t.Errorf("notify text=%q, want contain task id %q", (*notifyTexts)[0], taskID[:8])
	}
	// kind=execute → L2，文案必须标出档位（手机上据此决定要不要细看）。
	if !strings.Contains((*notifyTexts)[0], "L2") {
		t.Errorf("notify text=%q, want contain risk level 'L2'", (*notifyTexts)[0])
	}

	// store 持久化的状态与事件一致。
	persisted, ok := store.Get(taskID)
	if !ok || persisted.Status != model.TaskWaitingInput || persisted.CurrentDecision == nil {
		t.Fatalf("store not persisted to waiting_input: %+v", persisted)
	}
}

// TestWirePermission_ResolveApprove 批准 → adapter.Approve 被调（带首个 allow optionID=o1）+
// task 回 running + 定时器停止（之后不再触发 Deny）。
func TestWirePermission_ResolveApprove(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, 80*time.Millisecond)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-2", "Write", "edit", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if err := pw.Resolve("req-2", "approve"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	// Approve 应被调，optionID 为首个 allow_once（o1）。
	if got := fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1", got)
	}
	if _, opt, ok := fa.lastApprove(); !ok || opt != "o1" {
		t.Fatalf("approve optionID=%q, want o1", opt)
	}
	// task 回 running，CurrentDecision 清空。
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Errorf("CurrentDecision not cleared: %+v", tt.CurrentDecision)
	}

	// 等待超过原超时阈值，确认定时器已停止（未触发 Deny）。
	time.Sleep(180 * time.Millisecond)
	if got := fa.denyCount(); got != 0 {
		t.Errorf("deny calls=%d after Resolve, want 0 (timer should be stopped)", got)
	}
}

// TestWirePermission_ResolveApprovePicksAllowAlways 无 allow_once 时 approve 选 allow_always。
func TestWirePermission_ResolveApprovePicksAllowAlways(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	opts := []agent.PermissionOption{
		{ID: "oA", Name: "Allow Always", Kind: agent.PermissionOptionAllowAlways},
		{ID: "oR", Name: "Reject Once", Kind: agent.PermissionOptionRejectOnce},
	}
	fa.emitPerm(permReq("req-A", "Edit", "", opts))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if err := pw.Resolve("req-A", "approve"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, opt, ok := fa.lastApprove(); !ok || opt != "oA" {
		t.Fatalf("approve optionID=%q, want oA (allow_always)", opt)
	}
}

// TestWirePermission_ResolveDenyWithRejectOption deny 且有 reject 选项 → 用 Approve 选中 reject_once。
func TestWirePermission_ResolveDenyWithRejectOption(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-D", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if err := pw.Resolve("req-D", "deny"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	// 选 reject_once（o3）经 Approve 投递，Deny 不应被调。
	if got := fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1 (deny via selecting reject option)", got)
	}
	if _, opt, ok := fa.lastApprove(); !ok || opt != "o3" {
		t.Fatalf("approve optionID=%q, want o3 (reject_once)", opt)
	}
	if got := fa.denyCount(); got != 0 {
		t.Errorf("deny calls=%d, want 0 (reject option selected, not Deny)", got)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
}

// TestWirePermission_ResolveDenyNoRejectOption deny 且无 reject 选项 → adapter.Deny 被调（→ Cancelled）。
func TestWirePermission_ResolveDenyNoRejectOption(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	opts := []agent.PermissionOption{
		{ID: "o1", Name: "Allow Once", Kind: agent.PermissionOptionAllowOnce},
	} // 无 reject 选项
	fa.emitPerm(permReq("req-D2", "Bash", "execute", opts))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if err := pw.Resolve("req-D2", "deny"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := fa.denyCount(); got != 1 {
		t.Fatalf("deny calls=%d, want 1", got)
	}
	if fa.approveCount() != 0 {
		t.Errorf("approve calls=%d, want 0", fa.approveCount())
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
}

// TestWirePermission_Timeout 到提醒间隔只提醒不拒绝（保持 waiting_input）；
// 达总上限才以 approval timeout 终止任务并 Deny 一次释放 agent。
func TestWirePermission_Timeout(t *testing.T) {
	fa, _, sub, store, taskID, pw, notifyTexts := setupPermWire(t, 50*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(200 * time.Millisecond)

	fa.emitPerm(permReq("req-T", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	// 到提醒间隔：仍 waiting_input、不 Deny、不 failed。
	waitFor(t, time.Second, "reminder notify", func() bool {
		for _, txt := range *notifyTexts {
			if strings.Contains(txt, "已等待") || strings.Contains(txt, "保持等待") {
				return true
			}
		}
		return false
	})
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d after reminder, want 0", got)
	}
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput || tt.CurrentDecision == nil {
		t.Fatalf("after reminder status=%q decision=%+v, want waiting_input kept", tt.Status, tt.CurrentDecision)
	}

	// 达总上限：failed + approval timeout + 清卡 + Deny 一次。
	waitForStatus(t, store, taskID, model.TaskFailed, 2*time.Second)
	tt, _ = store.Get(taskID)
	if !strings.HasPrefix(tt.Error, "approval timeout") {
		t.Fatalf("Error=%q, want prefix approval timeout", tt.Error)
	}
	if tt.CurrentDecision != nil {
		t.Fatalf("CurrentDecision not cleared after max wait: %+v", tt.CurrentDecision)
	}
	if got := fa.denyCount(); got != 1 {
		t.Errorf("deny calls=%d after max wait, want 1", got)
	}

	// 应再发一次 task_updated（failed）。
	evs := drainEvents(sub, 80*time.Millisecond)
	sawFailedUpdate := false
	for _, ev := range evs {
		if ev.Type == "task_updated" && ev.Task != nil && ev.Task.Status == model.TaskFailed {
			sawFailedUpdate = true
		}
	}
	if !sawFailedUpdate {
		t.Errorf("no task_updated(failed) after max wait: %+v", evs)
	}

	// IM notify 应含终止文案。
	found := false
	for _, txt := range *notifyTexts {
		if strings.Contains(txt, "approval timeout") || strings.Contains(txt, "已终止") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("no expired notify text in %v", *notifyTexts)
	}
}

// TestPermReminderDelay 提醒延时：提醒间隔即 hook_timeout；间隔不短于总上限则不排提醒。
func TestPermReminderDelay(t *testing.T) {
	cases := []struct {
		interval, maxWait, want time.Duration
	}{
		{0, time.Hour, 0},
		{-time.Minute, time.Hour, 0},
		{2 * time.Hour, 24 * time.Hour, 2 * time.Hour},
		{2 * time.Hour, 2 * time.Hour, 0},
		{3 * time.Hour, 2 * time.Hour, 0},
		{120 * time.Millisecond, time.Minute, 120 * time.Millisecond},
	}
	for _, c := range cases {
		if got := permReminderDelay(c.interval, c.maxWait); got != c.want {
			t.Errorf("permReminderDelay(%v,%v)=%v want %v", c.interval, c.maxWait, got, c.want)
		}
	}
}

// TestWirePermission_ReminderBeforeTimeout 到提醒间隔只发 IM 提醒，不推进状态：
// 提醒到达后任务必须仍在 waiting_input，随后仍可正常批准。
func TestWirePermission_ReminderBeforeTimeout(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWire(t, 120*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(time.Minute)

	fa.emitPerm(permReq("req-R", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	waitFor(t, time.Second, "reminder notify", func() bool {
		for _, txt := range *notifyTexts {
			if strings.Contains(txt, "已等待") && strings.Contains(txt, "保持等待") {
				return true
			}
		}
		return false
	})
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Fatalf("status=%q after reminder, want 仍 waiting_input", tt.Status)
	}
	if tt.CurrentDecision == nil {
		t.Fatalf("reminder 清掉了 CurrentDecision（应只在达上限时清）")
	}
	// 提醒不碰 adapter：Deny 仍未发生。
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d after reminder, want 0", got)
	}

	// 提醒后仍可正常批准。
	if err := pw.Resolve("req-R", "approve"); err != nil {
		t.Fatalf("Resolve after reminder: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	if got := fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1", got)
	}
}

// TestWirePermission_ResolveAfterTimeout 达总上限后再 Resolve：**幂等**（不报错、不驱动 adapter）。
//
// 达上限时已 Deny 一次并落 settled，用户事后点那张卡得到"已超时终止"，不再报 no pending。
func TestWirePermission_ResolveAfterTimeout(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, 50*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(50 * time.Millisecond)

	fa.emitPerm(permReq("req-RT", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskFailed, time.Second)

	if err := pw.Resolve("req-RT", "approve"); err != nil {
		t.Fatalf("达上限后的重复投递应当幂等成功，实际: %v", err)
	}
	// 达上限已 Deny 一次，Resolve 不应再驱动 adapter。
	if got := fa.denyCount(); got != 1 {
		t.Errorf("deny calls=%d, want 1 (only at max wait)", got)
	}
	if got := fa.approveCount(); got != 0 {
		t.Errorf("approve calls=%d, want 0", got)
	}
}

// TestWirePermission_UnwireDeniesPending Unwire 时挂起的请求被 Deny，回调注销。
func TestWirePermission_UnwireDeniesPending(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)

	fa.emitPerm(permReq("req-U", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	pw.Unwire()

	if got := fa.denyCount(); got != 1 {
		t.Errorf("deny calls=%d on Unwire, want 1 (unblock pending)", got)
	}
	// Unwire 后回调应注销：再 emit 不应进入 wire（不会触发新的 waiting_input）。
	fa.emitPerm(permReq("req-U2", "Bash", "execute", standardOptions()))
	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput && tt.CurrentDecision != nil && tt.CurrentDecision.ID == "req-U2" {
		t.Fatal("wire still active after Unwire (req-U2 created a new decision)")
	}
}

// TestWirePermission_UnwireIdempotent Unwire 多次调用不 panic。
func TestWirePermission_UnwireIdempotent(t *testing.T) {
	_, _, _, _, _, pw, _ := setupPermWire(t, time.Minute)
	pw.Unwire()
	pw.Unwire()
}

// TestWirePermission_NotifySkippedForNoChannel 无 IM 渠道的任务不触发 notify（仿 notifyWaitingInput 守卫）。
func TestWirePermission_NotifySkippedForNoChannel(t *testing.T) {
	bus := NewEventBus()
	store := newTestTaskStore(t)
	tt, err := store.Create(&model.Task{ProjectID: "p", Prompt: "hi", Status: model.TaskRunning})
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakePermAdapter()
	var notifyTexts []string
	pw := WirePermission(fa, bus, store, tt.ID, func(_ *model.Task, text string) {
		notifyTexts = append(notifyTexts, text)
	}, time.Minute, nil, nil)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-NC", "Bash", "execute", standardOptions()))

	// 无 OriginChannel：notify 不应被调用；但 task 仍进 waiting_input（PWA 路径）。
	if len(notifyTexts) != 0 {
		t.Errorf("notify called %d times, want 0 (no IM channel)", len(notifyTexts))
	}
	got, _ := store.Get(tt.ID)
	if got.Status != model.TaskWaitingInput {
		t.Errorf("status=%q, want waiting_input (PWA path still works)", got.Status)
	}
}

// TestWirePermission_AutoApproveHit 免审名单命中（ToolKind=edit）→ 直接自动放行：
// adapter.Approve 被调（选中 allow_once）+ task 保持 running（不置 waiting_input、不建
// CurrentDecision）+ 无 waiting_input 的 task_updated + 无 IM 通知。
func TestWirePermission_AutoApproveHit(t *testing.T) {
	fa, _, sub, store, taskID, pw, notifyTexts := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()

	fa.emitPerm(permReq("req-AA", "Edit", "edit", standardOptions()))

	// adapter.Approve 应被调一次，选中 allow_once（o1）。
	if got := fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1 (auto-approve)", got)
	}
	if _, opt, ok := fa.lastApprove(); !ok || opt != "o1" {
		t.Fatalf("approve optionID=%q, want o1 (allow_once)", opt)
	}
	if got := fa.denyCount(); got != 0 {
		t.Errorf("deny calls=%d, want 0", got)
	}

	// task 全程不被置 waiting_input（wire 不拥有状态迁移：harness 里任务初始为 pending，
	// 关键断言是自动放行不把它打断成 waiting_input）、不建 CurrentDecision。
	tt, ok := store.Get(taskID)
	if !ok || tt.Status == model.TaskWaitingInput {
		t.Fatalf("status=%q, want not waiting_input (auto-approve must not pause)", tt.Status)
	}
	if tt.CurrentDecision != nil {
		t.Errorf("CurrentDecision set: %+v (should not pause)", tt.CurrentDecision)
	}

	// 无 waiting_input 的 task_updated 事件。
	for _, ev := range drainEvents(sub, 80*time.Millisecond) {
		if ev.Type == "task_updated" && ev.Task != nil && ev.Task.Status == model.TaskWaitingInput {
			t.Errorf("unexpected task_updated(waiting_input): %+v", ev)
		}
	}

	// 无 IM 通知（自动放行不打扰用户）。
	if len(*notifyTexts) != 0 {
		t.Errorf("notify called %d times, want 0 (auto-approved)", len(*notifyTexts))
	}
}

// TestWirePermission_AutoApprovePicksAllowAlways 无 allow_once 时自动放行选 allow_always。
func TestWirePermission_AutoApprovePicksAllowAlways(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()

	opts := []agent.PermissionOption{
		{ID: "oA", Name: "Allow Always", Kind: agent.PermissionOptionAllowAlways},
		{ID: "oR", Name: "Reject Once", Kind: agent.PermissionOptionRejectOnce},
	}
	fa.emitPerm(permReq("req-AB", "Edit", "edit", opts))

	if _, opt, ok := fa.lastApprove(); !ok || opt != "oA" {
		t.Fatalf("approve optionID=%q, want oA (allow_always)", opt)
	}
	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput {
		t.Errorf("status=%q, want not waiting_input (auto-approve must not pause)", tt.Status)
	}
	if tt.CurrentDecision != nil {
		t.Errorf("CurrentDecision set: %+v", tt.CurrentDecision)
	}
}

// TestWirePermission_AutoApproveMiss 名单未命中（execute）→ 走正常人工审批（waiting_input + IM 通知）。
func TestWirePermission_AutoApproveMiss(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()

	fa.emitPerm(permReq("req-M", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if got := fa.approveCount(); got != 0 {
		t.Errorf("approve calls=%d, want 0 (not auto-approved)", got)
	}
	if len(*notifyTexts) == 0 {
		t.Error("IM notify not called (should go through manual review)")
	}
}

// TestWirePermission_AutoApproveNoAllowOption 名单命中但只有 reject 选项 → 无法自动放行，
// 回退人工审批（卡上可看到 reject 选项）。
func TestWirePermission_AutoApproveNoAllowOption(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()

	opts := []agent.PermissionOption{
		{ID: "r1", Name: "Reject Once", Kind: agent.PermissionOptionRejectOnce},
	}
	fa.emitPerm(permReq("req-NA", "Edit", "edit", opts))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if got := fa.approveCount(); got != 0 {
		t.Errorf("approve calls=%d, want 0 (no allow option)", got)
	}
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-NA" {
		t.Errorf("CurrentDecision=%+v, want req-NA", tt.CurrentDecision)
	}
}

// TestWirePermission_AutoApproveEmptyList 免审名单为空 → 编辑类也走人工审批（向后兼容）。
func TestWirePermission_AutoApproveEmptyList(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute) // autoApprove=nil
	defer pw.Unwire()

	fa.emitPerm(permReq("req-E", "Edit", "edit", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if got := fa.approveCount(); got != 0 {
		t.Errorf("approve calls=%d, want 0 (empty allowlist)", got)
	}
}

// TestWirePermission_AutoApproveKeepsQueueClean 自动放行的请求不进 pending/queue：
// 其后的非免审请求仍正常成为当前决策展示，拒绝后任务正常回 running，无残留。
func TestWirePermission_AutoApproveKeepsQueueClean(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()

	// 先自动放行一个 edit 请求（early return，不应污染 displayed/queue）。
	fa.emitPerm(permReq("req-A1", "Edit", "edit", standardOptions()))
	if got := fa.approveCount(); got != 1 {
		t.Fatalf("approve calls=%d, want 1", got)
	}

	// 再发一个 execute 请求：应正常成为当前决策。
	fa.emitPerm(permReq("req-A2", "Bash", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-A2" {
		t.Fatalf("CurrentDecision=%+v, want req-A2", tt.CurrentDecision)
	}

	// 拒绝 req-A2 后 task 回 running，无残留决策。
	if err := pw.Resolve("req-A2", "deny"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	tt, _ = store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Errorf("CurrentDecision not cleared: %+v", tt.CurrentDecision)
	}
}

// TestWirePermission_BuildPermSummary 验证摘要构造的各分支。
func TestWirePermission_BuildPermSummary(t *testing.T) {
	cases := []struct {
		name string
		req  agent.PermissionRequest
		want string
	}{
		{"title 原样全文", permReq("r", "Bash", "execute", nil), "Bash"},
		{"长命令不截断", agent.PermissionRequest{ReqID: "r", ToolTitle: strings.Repeat("a", 500)}, strings.Repeat("a", 500)},
		{"title only", agent.PermissionRequest{ReqID: "r", ToolTitle: "Write"}, "Write"},

		// ---- title 与命令**必须同时出现**（2026-10-21 移动端"审批卡没有具体命令"） ----
		// 根因：旧实现 title 非空就 return，而 dsh 的 title 恒为工具名，命令被抢掉。
		{
			"title + 单行 command → 同行",
			agent.PermissionRequest{ReqID: "r", ToolTitle: "pwsh", RawInput: json.RawMessage(`{"command":"git status"}`)},
			"pwsh：git status",
		},
		{
			"title + 多行 command → 换行接（不用全角冒号）",
			agent.PermissionRequest{ReqID: "r", ToolTitle: "pwsh", RawInput: json.RawMessage(
				`{"command":"Set-Location 'D:\\code\\go\\pieqi'\ngit status -sb"}`)},
			"pwsh\nSet-Location 'D:\\code\\go\\pieqi'\ngit status -sb",
		},
		{
			"description 与 command 都在时两者都留",
			agent.PermissionRequest{ReqID: "r", ToolTitle: "pwsh", RawInput: json.RawMessage(
				`{"command":"Get-ChildItem $p","description":"Check if task file exists"}`)},
			"pwsh：Check if task file exists：Get-ChildItem $p",
		},
		{
			"编辑类带 justification/sandbox_permissions 一并露出",
			agent.PermissionRequest{ReqID: "r", ToolTitle: "edit", RawInput: json.RawMessage(
				`{"file_path":"C:\\Users\\x\\.dsh\\AGENTS.md","justification":"工作区外需提权","sandbox_permissions":"danger-full-access"}`)},
			"edit\nC:\\Users\\x\\.dsh\\AGENTS.md\njustification: 工作区外需提权\nsandbox_permissions: danger-full-access",
		},
		{
			"编辑类只有路径 → 单行",
			agent.PermissionRequest{ReqID: "r", ToolTitle: "edit", RawInput: json.RawMessage(`{"file_path":"a.go"}`)},
			"edit：a.go",
		},

		{"kind only → 人读标签", agent.PermissionRequest{ReqID: "r", ToolKind: "execute"}, "执行命令"},
		// 不认识的字段（没有 command/description/...）才退到原始 JSON。
		{"raw input fallback", agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"cmd":"ls"}`)}, `{"cmd":"ls"}`},
		{"raw input truncated", agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(strings.Repeat("a", 300))}, strings.Repeat("a", 200) + "…"},
		{"fallback id", agent.PermissionRequest{ReqID: "r", ToolCallID: "call-9"}, "call-9"},

		// ---- dsh 的现实：title 与 kind 都是空的，只有 RawInput ----
		// 此前会把这串 JSON 原样倒到卡片上（用户看到的是一堆转义符和字段名）。
		{
			"dsh：command + description → 说明前缀 + 命令",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(
				`{"command":"Get-ChildItem $p","description":"Check if task file exists"}`)},
			"Check if task file exists：Get-ChildItem $p",
		},
		{
			"dsh：只有 command（不发 description）",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"command":"ls -la /tmp"}`)},
			"ls -la /tmp",
		},
		{
			"dsh：description 与 command 相同不重复拼",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"command":"ls","description":"ls"}`)},
			"ls",
		},
		{
			"dsh：编辑类工具按路径",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"file_path":"internal/core/a.go"}`)},
			"internal/core/a.go",
		},
		{
			"dsh：搜索类工具按 pattern",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"pattern":"func main"}`)},
			"func main",
		},
		{
			// 编辑类按路径优先：description（这里恰好是路径）不再抢位。
			"dsh：file_path 优先于 description",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(
				`{"description":"config.yaml","file_path":"config.yaml"}`)},
			"config.yaml",
		},
		{
			"dsh：没有 file_path 时 description 兜底",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"description":"读取配置"}`)},
			"读取配置",
		},
		{
			"dsh：字段值不是字符串时忽略（不打印 [object]）",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"command":[1,2],"path":"a.go"}`)},
			"a.go",
		},
		{
			"dsh：空白字符串视作没有",
			agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(`{"command":"   ","path":"b.go"}`)},
			"b.go",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := buildPermSummary(c.req)
			if got != c.want {
				t.Errorf("buildPermSummary=%q, want %q", got, c.want)
			}
		})
	}
}

// TestBuildPermSummary_DshRealPayload 用 dsh 实际发出的 rawInput 做回归。
//
// 取自会话 498eb8de 的 pwsh 工具调用：dsh 的 ACP 实现**不发 title、不发 kind**，
// 于是 buildPermSummary 一路走到最后的兜底分支。此前卡片上显示的就是这段 JSON
// （转义符 + 字段名 + 英文说明混在一起，用户根本看不出"要执行什么"）。
func TestBuildPermSummary_DshRealPayload(t *testing.T) {
	// 注意：这里刻意保留 PowerShell 的转义原文，模拟真实 payload。
	raw := `{"command":"$p=\"$env:USERPROFILE\\.pieqi\\tasks\"; Test-Path $p; Get-ChildItem $p -Filter \"*6164e2a2*\" | Select-Object FullName","description":"Check if task file exists","justification":"沙箱两次拒绝授权工作区 ACL","sandbox_permissions":"danger-full-access"}`

	got := buildPermSummary(agent.PermissionRequest{ReqID: "r", RawInput: json.RawMessage(raw)})

	// 必须露出"要执行什么"，而不是 JSON 结构。
	if !strings.Contains(got, "Check if task file exists") {
		t.Errorf("摘要丢了 description：%q", got)
	}
	if !strings.Contains(got, "Test-Path $p") {
		t.Errorf("摘要丢了 command：%q", got)
	}
	// 不该出现 JSON 的字段名与结构噪声（`sandbox_permissions:` 这种人读带上是允许的，
	// 所以只禁带引号的 JSON 形态）。
	for _, bad := range []string{`"command"`, `"sandbox_permissions"`, `\"`, "{\""} {
		if strings.Contains(got, bad) {
			t.Errorf("摘要里仍有 JSON 噪声 %q：%q", bad, got)
		}
	}
	// justification 是给审计看的理由，不该顶替正文（它没有 command 具体）。
	if strings.HasPrefix(got, "沙箱两次拒绝") {
		t.Errorf("摘要不该以 justification 开头：%q", got)
	}
}

// TestBuildPermSummary_DshTitleIsToolName 是 2026-10-21 移动端事故的回归。
//
// 现场（日志 acp.go:1658 → core/agent_perm.go:291）：
//
//	acp permission backfilled from tool call {"title": true, "raw_input": true, "command": "git push origin main\n..."}
//	approval shown {"tool_kind": "execute", "tool": "pwsh", ...}
//
// 命令确实回填进了 rawInput，但 buildPermSummary 的第一道 `if ToolTitle != "" { return ToolTitle }`
// 直接把它挡掉了 —— dsh 的 title 恒为工具名（toolCallUpdate 里 `title: event.data.name`），
// 于是移动端卡片上一片只有 "pwsh"，用户不知道批的是什么。
//
// 判据不是"包含 pwsh"（那旧版也过），而是**命令原文必须在摘要里**。
func TestBuildPermSummary_DshTitleIsToolName(t *testing.T) {
	raw := `{"command":"$OutputEncoding=[Text.Encoding]::UTF8; [Console]::OutputEncoding=[Text.Encoding]::UTF8\ngit push origin main\nWrite-Output \"exit=$LASTEXITCODE\"","description":"Push commits"}`
	got := buildPermSummary(agent.PermissionRequest{
		ReqID: "call_00_x", ToolTitle: "pwsh", ToolKind: "execute", RawInput: json.RawMessage(raw),
	})

	if !strings.Contains(got, "git push origin main") {
		t.Fatalf("摘要里没有命令原文（这就是「审批卡没有具体命令」）：%q", got)
	}
	if !strings.HasPrefix(got, "pwsh") {
		t.Errorf("摘要丢了工具名：%q", got)
	}
	// 多行命令不能用 `pwsh：` 同行接（冒号后面直接换行看起来像被截断）。
	if strings.HasPrefix(got, "pwsh：\n") {
		t.Errorf("多行命令应用换行接：%q", got)
	}
}

// TestWirePermission_CardCarriesCommand 端到端守到 CurrentDecision：卡上必须同时有
// 工具名和命令。头两道门（applyToolKindFix / DowngradeReadonlyPermission）不参与判断，
// 这里只问"用户点批准前能不能看到要执行什么"。
func TestWirePermission_CardCarriesCommand(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	req := permReq("req-cmd", "pwsh", "execute", standardOptions())
	req.RawInput = json.RawMessage(`{"command":"git push origin main","description":"Push commits"}`)
	fa.emitPerm(req)
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	tt, _ := store.Get(taskID)
	if tt.CurrentDecision == nil {
		t.Fatal("CurrentDecision nil")
	}
	if !strings.Contains(tt.CurrentDecision.Summary, "git push origin main") {
		t.Errorf("decision.Summary 没有命令原文：%q", tt.CurrentDecision.Summary)
	}
}

// TestPermLabel 验证审批卡标题：短 title 原样用，长/多行 title 退化成 kind 人读标签。
// 后者是 qodercli 的现实（title = 整条命令，实测最长 1109 字符），塞进标题栏会让卡片
// 标题与摘要重复渲染同一串文本。
func TestPermLabel(t *testing.T) {
	cases := []struct {
		name        string
		title, kind string
		want        string
	}{
		{"短 title 原样", "Bash", "execute", "Bash"},
		{"带路径的短 title", "Edit src/a.go", "edit", "Edit src/a.go"},
		{"空 title 用 kind 标签", "", "execute", "执行命令"},
		{"未知 kind 兜底", "", "brand_new_kind", "工具调用"},
		{"整条长命令退化成类别", strings.Repeat("git ", 20), "execute", "执行命令"},
		{"多行退化成类别（首行本身也长）", "python -c \"\n" + strings.Repeat("a", 100) + "\nprint(1)\"", "execute", "执行命令"},
		{"多行且首行短也退化（首行没有信息量）", "git status\n第二行无关", "execute", "执行命令"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := permLabel(c.title, c.kind); got != c.want {
				t.Errorf("permLabel=%q, want %q", got, c.want)
			}
		})
	}
}

// TestWirePermission_ApproveSessionPassesSameRecipeLater 用户点「同类免审」后：
// 按命令配方（而非整档 execute）记住；同配方免审，不同配方 / 删除类仍弹卡。
func TestWirePermission_ApproveSessionPassesSameRecipeLater(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReqCmd("req-1", "pwsh", "execute", "curl -s http://127.0.0.1:3000/api/tasks", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if err := pw.Resolve("req-1", "approve_session"); err != nil {
		t.Fatalf("resolve approve_session: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	// 放行的必须是 allow_once —— 把 allow_always 透给 agent 会让它自己记住，
	// 之后连 RequestPermission 都不发，pieqi 的 L2 硬边界就形同虚设。
	if _, optionID, ok := fa.lastApprove(); !ok || optionID != "o1" {
		t.Fatalf("lastApprove option=%q ok=%v, want o1(allow_once)", optionID, ok)
	}
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1", fa.approveCount())
	}

	// 同配方（curl，参数不同）第二次：不再弹卡。
	fa.emitPerm(permReqCmd("req-2", "pwsh", "execute", "curl -s -o NUL http://127.0.0.1:3000/ready", standardOptions()))
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（同配方应免审）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status != model.TaskRunning {
		t.Fatalf("status=%q, want running（同配方不该再弹卡）", tt.Status)
	}

	// 不同配方（仍是 execute）仍要人批 —— 证明没有把整档 execute 放行。
	fa.emitPerm(permReqCmd("req-3", "pwsh", "execute", "netstat -ano", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if tt, _ := store.Get(taskID); tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-3" {
		t.Fatalf("decision=%+v, want req-3 展示", tt.CurrentDecision)
	}
	if err := pw.Resolve("req-3", "deny"); err != nil {
		t.Fatalf("deny req-3: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	// 不同 kind（delete = L3）仍要人批。
	fa.emitPerm(permReq("req-4", "drop table", "delete", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if tt, _ := store.Get(taskID); tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-4" {
		t.Fatalf("decision=%+v, want req-4 展示", tt.CurrentDecision)
	}
}

// TestWirePermission_ApproveSessionDoesNotRememberExecuteKind
// 对 execute 点「同类免审」但命令是删除类：配方不可记，且不得把 execute 整档放行。
func TestWirePermission_ApproveSessionDoesNotRememberExecuteKind(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReqCmd("req-rm", "pwsh", "execute", "Remove-Item -Recurse -Force build", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-rm", "approve_session"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	fa.emitPerm(permReqCmd("req-curl", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（删除类同类免审不得放行其它 execute）", fa.approveCount())
	}
}

// TestWirePermission_ApproveSessionRemembersEditKind 非宽泛 kind（edit）仍按 ToolKind 记。
func TestWirePermission_ApproveSessionRemembersEditKind(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-e1", "Write", "edit", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-e1", "approve_session"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	fa.emitPerm(permReq("req-e2", "Write", "edit", standardOptions()))
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（edit 同类免审）", fa.approveCount())
	}
}

// TestWirePermission_LocalExecuteAutoApproves 打开本机回环开关后，curl localhost 免审。
func TestWirePermission_LocalExecuteAutoApproves(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	pw.SetLocalExecuteAutoApprove(true)

	fa.emitPerm(permReqCmd("req-local", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（回环探活应免审）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status == model.TaskWaitingInput {
		t.Fatal("local execute must not enter waiting_input")
	}

	fa.emitPerm(permReqCmd("req-ext", "pwsh", "execute", "curl -s https://example.com/", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
}

// TestWirePermission_TrustedRecipeAutoApproves 设置页可信配方跨会话免审同配方命令。
func TestWirePermission_TrustedRecipeAutoApproves(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	pw.SetTrustedRecipes([]string{"curl"})

	fa.emitPerm(permReqCmd("req-t1", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（可信配方应免审）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status == model.TaskWaitingInput {
		t.Fatal("trusted recipe must not enter waiting_input")
	}

	// 未信任的配方仍弹卡
	fa.emitPerm(permReqCmd("req-t2", "pwsh", "execute", "netstat -ano", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
}

// TestWirePermission_TrustedMCPRecipeAutoApproves MCP 工具名进可信配方后跨会话免审。
// agentmemory 等 other(L2) 工具没有 shell 命令段，以前 recipesFromPermission 恒空，
// 设置页加了 memory_recall 也不生效。
func TestWirePermission_TrustedMCPRecipeAutoApproves(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	pw.SetTrustedRecipes([]string{"memory_recall"})

	fa.emitPerm(permReq("req-mcp1", "mcp__agentmemory__memory_recall", "other", standardOptions()))
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（可信 MCP 配方应免审）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status == model.TaskWaitingInput {
		t.Fatal("trusted MCP recipe must not enter waiting_input")
	}

	// 同工具裸名也应命中（规范化后同为 memory_recall）
	fa.emitPerm(permReq("req-mcp2", "memory_recall", "other", standardOptions()))
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（裸名也应免审）", fa.approveCount())
	}

	// 未信任的 MCP 工具仍弹卡
	fa.emitPerm(permReq("req-mcp3", "memory_governance_delete", "other", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
}

// TestWirePermission_ApproveSessionRemembersMCPTool other 整类不进 sessionAlways，
// 但应记住具体 MCP 工具配方，本会话同工具免审。
func TestWirePermission_ApproveSessionRemembersMCPTool(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-m1", "memory_smart_search", "other", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-m1", "approve_session"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	fa.emitPerm(permReq("req-m2", "mcp__agentmemory__memory_smart_search", "other", standardOptions()))
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（会话应记住 MCP 工具配方）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status == model.TaskWaitingInput {
		t.Fatal("remembered MCP recipe must not enter waiting_input")
	}

	// 不同 MCP 工具不该被误放行
	fa.emitPerm(permReq("req-m3", "memory_save", "other", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
}

// TestWirePermission_CompoundCommandCarriesSegments 复合 shell 审批卡带分段风险。
func TestWirePermission_CompoundCommandCarriesSegments(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	cmd := `Remove-Item -Recurse -Force build; npx vitest run`
	fa.emitPerm(permReqCmd("req-seg", "pwsh", "execute", cmd, standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision == nil {
		t.Fatal("CurrentDecision nil")
	}
	segs := tt.CurrentDecision.Segments
	if len(segs) < 2 {
		t.Fatalf("segments=%d want >=2: %+v", len(segs), segs)
	}
	if segs[0].Kind != "delete" || segs[0].Risk != model.RiskL3 {
		t.Errorf("seg0 = %+v, want delete/L3", segs[0])
	}
	if segs[1].Kind != "read" || segs[1].Risk != model.RiskL0 {
		t.Errorf("seg1 = %+v, want read/L0", segs[1])
	}
}

// TestWirePermission_ApproveSessionEmptyKindNotRemembered 空 kind 不记账：
// 记下它等于给以后所有"叫不出名字的操作"发通行证，白名单会悄悄变成通配符。
func TestWirePermission_ApproveSessionEmptyKindNotRemembered(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-E1", "mystery tool", "", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-E1", "approve_session"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	fa.emitPerm(permReq("req-E2", "another mystery", "", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（空 kind 不该被记住）", fa.approveCount())
	}
}

// TestWirePermission_ApproveSessionNotSharedAcrossWires 免审记账是**会话级**的：
// 新任务（新 wire）从零开始，不会被上一个任务的"同类免审"带过去。
func TestWirePermission_ApproveSessionNotSharedAcrossWires(t *testing.T) {
	fa1, _, _, store1, id1, pw1, _ := setupPermWire(t, time.Minute)
	defer pw1.Unwire()
	fa1.emitPerm(permReqCmd("r1", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	waitForStatus(t, store1, id1, model.TaskWaitingInput, time.Second)
	if err := pw1.Resolve("r1", "approve_session"); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	fa2, _, _, store2, id2, pw2, _ := setupPermWire(t, time.Minute)
	defer pw2.Unwire()
	fa2.emitPerm(permReqCmd("r2", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	waitForStatus(t, store2, id2, model.TaskWaitingInput, time.Second)
	if fa2.approveCount() != 0 {
		t.Fatalf("第二个任务的 approveCount=%d, want 0（记账不跨任务）", fa2.approveCount())
	}
}

// waitForDecision 轮询 store 直到 task 的 CurrentDecision.ID 变为 wantID 或超时。
func waitForDecision(t *testing.T, store *TaskStore, taskID, wantID string, wait time.Duration) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if tt, ok := store.Get(taskID); ok && tt.CurrentDecision != nil && tt.CurrentDecision.ID == wantID {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Fatalf("task decision=%q, want %q (timed out)", tt.CurrentDecision.ID, wantID)
	}
	t.Fatalf("task decision=nil, want %q (timed out)", wantID)
}

// TestWirePermission_ConcurrentQueuePromotes 并发两个审批请求：只展示第一个（CurrentDecision=req-A），
// 第二个进队；Resolve A 后自动提升 B 继续展示（task 仍 waiting_input）；Resolve B 后 task 回 running。
// 验证"无不可见悬置"——每个请求最终都会被依次展示并可批。
func TestWirePermission_ConcurrentQueuePromotes(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-A", "Bash", "execute", standardOptions()))
	fa.emitPerm(permReq("req-B", "Edit", "edit", standardOptions()))

	waitForDecision(t, store, taskID, "req-A", time.Second)
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Fatalf("status=%q, want waiting_input (req-A shown)", tt.Status)
	}
	if cd := tt.CurrentDecision; cd == nil || cd.ID != "req-A" || cd.ToolName != "Bash" {
		t.Fatalf("CurrentDecision=%+v, want req-A/Bash", cd)
	}

	// Resolve A → 提升 B 继续展示，task 不应回到 running（避免不可见窗口）。
	if err := pw.Resolve("req-A", "approve"); err != nil {
		t.Fatalf("Resolve A: %v", err)
	}
	waitForDecision(t, store, taskID, "req-B", time.Second)
	tt, _ = store.Get(taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Fatalf("status after resolving A=%q, want waiting_input (req-B promoted)", tt.Status)
	}
	if cd := tt.CurrentDecision; cd == nil || cd.ID != "req-B" || cd.ToolName != "Edit" {
		t.Fatalf("CurrentDecision=%+v, want req-B/Edit", cd)
	}

	// Resolve B → 队列空 → task 回 running，CurrentDecision 清空。
	if err := pw.Resolve("req-B", "approve"); err != nil {
		t.Fatalf("Resolve B: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	tt, _ = store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Fatalf("CurrentDecision not cleared: %+v", tt.CurrentDecision)
	}

	// adapter.Approve 依次收到 A、B（各一次）。
	if got := fa.approveCount(); got != 2 {
		t.Fatalf("approve calls=%d, want 2", got)
	}
	if rid, _, ok := fa.lastApprove(); !ok || rid != "req-B" {
		t.Fatalf("last approve reqID=%q, want req-B", rid)
	}

	// IM 通知应为每张卡一次（A 展示 + B 提升），即 2 条审批提醒。
	needDecisions := 0
	for _, txt := range *notifyTexts {
		if strings.Contains(txt, "⚠️") {
			needDecisions++
		}
	}
	if needDecisions != 2 {
		t.Errorf("IM approval notify count=%d, want 2", needDecisions)
	}
}

// TestWirePermission_QueueTimeoutPromotesNext 展示中的请求到提醒间隔仍保留（不拒绝、不提升）；
// 达总上限则任务显式 failed（approval timeout）并清理/Deny 全部挂起请求（含排队项）。
func TestWirePermission_QueueTimeoutPromotesNext(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, 50*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(150 * time.Millisecond)

	fa.emitPerm(permReq("req-A", "Bash", "execute", standardOptions()))
	fa.emitPerm(permReq("req-B", "Write", "edit", standardOptions()))
	waitForDecision(t, store, taskID, "req-A", time.Second)

	// 到提醒间隔：A 仍在展示，不 Deny、不提升 B、任务仍 waiting_input。
	time.Sleep(80 * time.Millisecond)
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d after reminder, want 0", got)
	}
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput {
		t.Fatalf("status=%q after reminder, want waiting_input", tt.Status)
	}
	if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-A" {
		t.Fatalf("CurrentDecision=%+v after reminder, want req-A kept", tt.CurrentDecision)
	}

	// 达总上限：任务 failed，A/B 都被 Deny 释放，卡片清空。
	waitForStatus(t, store, taskID, model.TaskFailed, 2*time.Second)
	if got := fa.denyCount(); got != 2 {
		t.Fatalf("deny calls=%d after max wait, want 2 (A+B)", got)
	}
	tt, _ = store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Fatalf("CurrentDecision not cleared: %+v", tt.CurrentDecision)
	}
	if !strings.HasPrefix(tt.Error, "approval timeout") {
		t.Fatalf("Error=%q, want prefix approval timeout", tt.Error)
	}
}

// TestWirePermission_QueueDenyPromotesNext 拒绝展示中的请求 → 提升队首下一个；拒绝下一个后 task 回 running。
// 无 reject 选项时走 adapter.Deny（→ Cancelled），验证 deny 路径在排队语义下同样正确推进。
func TestWirePermission_QueueDenyPromotesNext(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	opts := []agent.PermissionOption{
		{ID: "o1", Name: "Allow Once", Kind: agent.PermissionOptionAllowOnce},
	} // 无 reject 选项 → deny 走 adapter.Deny
	fa.emitPerm(permReq("req-A", "Bash", "execute", opts))
	fa.emitPerm(permReq("req-B", "Edit", "edit", opts))
	waitForDecision(t, store, taskID, "req-A", time.Second)

	if err := pw.Resolve("req-A", "deny"); err != nil {
		t.Fatalf("Resolve A deny: %v", err)
	}
	waitForDecision(t, store, taskID, "req-B", time.Second)
	if got := fa.denyCount(); got != 1 {
		t.Fatalf("deny calls=%d after denying A, want 1", got)
	}
	if got := fa.approveCount(); got != 0 {
		t.Fatalf("approve calls=%d, want 0 (deny path)", got)
	}

	if err := pw.Resolve("req-B", "deny"); err != nil {
		t.Fatalf("Resolve B deny: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision != nil {
		t.Fatalf("CurrentDecision not cleared: %+v", tt.CurrentDecision)
	}
	if got := fa.denyCount(); got != 2 {
		t.Fatalf("deny calls=%d, want 2 (A and B)", got)
	}
}

// TestWirePermission_PersistFailureStillShowsCard 落盘失败**不得**退化成静默 Deny。
//
// 回归对象：setWaitingApproval 原本写的是 `if err != nil || !applied { return nil, false }`，
// 把「落盘失败」和「任务不存在/已终态」混成同一件事。于是 show() 返回 false，
// onPermissionRequest 走它那条「task 不存在或已终态」的兜底分支：
// 用户看不到审批卡、工具被静默 Deny，而且此时**内存改动其实已经生效**，
// 留下一个永远没人能 Resolve 的 waiting_input。
//
// 这里的落盘失败是构造出来的：关掉底层 SQLite，随后 Upsert 必然失败（ADR-0022）。
func TestWirePermission_PersistFailureStillShowsCard(t *testing.T) {
	fa, _, sub, store, taskID, pw, _ := setupPermWire(t, time.Hour)
	defer pw.Unwire()

	// 让落盘必然失败：关闭后端连接；内存索引仍在，Update 的 mutator 会生效但 persist 失败。
	if err := store.Backend().Close(); err != nil {
		t.Fatal(err)
	}

	// 自检：确认「落盘失败」这个前提真的成立了，否则下面的断言全是空转；
	// 顺带钉住 Update 的返回契约 —— 落盘失败也必须连同已生效的快照一起返回，
	// 返回 nil 正是当初被误判成「任务不存在」的起因。
	snap, err := store.Update(taskID, func(t *model.Task) bool { t.Title = "probe"; return true })
	if err == nil {
		t.Fatal("注入失败：落盘本该失败却成功了")
	}
	if snap == nil {
		t.Fatal("落盘失败时 Update 仍须返回已生效的快照（返回 nil 会被误判成任务不存在）")
	}
	if snap.Title != "probe" {
		t.Fatalf("快照应包含已生效的改动，Title = %q", snap.Title)
	}

	fa.emitPerm(permReq("req-persist-fail", "Bash", "execute", standardOptions()))

	// 卡片必须照常展示：任务进 waiting_input 且带着这条决策。
	waitForStatus(t, store, taskID, model.TaskWaitingInput, 3*time.Second)
	got, _ := store.Get(taskID)
	if got.CurrentDecision == nil || got.CurrentDecision.ID != "req-persist-fail" {
		t.Fatalf("CurrentDecision = %+v, want id req-persist-fail", got.CurrentDecision)
	}

	// 前端要收到带卡片的 task_updated（否则 PWA 上根本没有审批入口）。
	tt := findTaskUpdated(t, drainEvents(sub, 200*time.Millisecond))
	if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-persist-fail" {
		t.Fatalf("task_updated 未携带审批卡: %+v", tt.CurrentDecision)
	}

	// 核心断言：绝不能被静默拒绝。
	if n := fa.denyCount(); n != 0 {
		t.Errorf("adapter.Deny 被调用了 %d 次；落盘失败不得当成「不该展示」而静默拒绝", n)
	}

	// 而且这张卡是真能用的（用户点批准 → 正常放行），证明不是个死状态。
	if err := pw.Resolve("req-persist-fail", "approve"); err != nil {
		t.Fatalf("Resolve approve: %v", err)
	}
	if n := fa.approveCount(); n != 1 {
		t.Errorf("approve calls = %d, want 1", n)
	}
}

// --- 2026-10-23：no pending 刷屏的根因与幂等语义 ---

// TestWirePermission_RepeatedApproveIsIdempotent 同一张卡连点两次「批准」：
// 第二次**不得**报 no pending，也不得再驱动一次 adapter。
//
// 现场（f74bcb09，2026-10-23）：用户批了一条命令后 agent 紧接着发下一条请求，
// 前端的 stale 卡片与重复点击被投回来，服务端刷出 16 条
// "approval resolve FAILED: no pending permission" —— 而这些卡其实**都已经批过了**。
func TestWirePermission_RepeatedApproveIsIdempotent(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-dup", "pwsh", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-dup", "approve"); err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	if err := pw.Resolve("req-dup", "approve"); err != nil {
		t.Fatalf("重复批准应当幂等成功（不许再报 no pending），实际: %v", err)
	}
	if n := fa.approveCount(); n != 1 {
		t.Fatalf("adapter.Approve 被调用 %d 次，want 1（重复投递不该再驱动一次）", n)
	}
	if tt, _ := store.Get(taskID); tt.Status != model.TaskRunning {
		t.Fatalf("status = %q, want running", tt.Status)
	}
}

// TestWirePermission_ApproveSameAfterSettledMakesRecipeAutoPermitted
// 「已批过」的卡被改投 approve_same：不再报错，且该命令配方在本会话内免审。
//
// 这条是前端 2026-10-23 的补偿动作的服务端契约：审批请求一旦返回就没有载体，
// 用户"再批一次"能兑现的唯一效果就是"以后同类直接过"。
func TestWirePermission_ApproveSameAfterSettledMakesRecipeAutoPermitted(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReqCmd("req-a", "pwsh", "execute", "curl -s http://127.0.0.1:3000/api/tasks", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-a", "approve"); err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	// 同一张卡改投 approve_same（模拟前端收到"已结算"后的补偿）
	if _, err := pw.ResolveRepeated("req-a", "approve_same"); err != nil {
		t.Fatalf("approve_same 应当幂等成功，实际: %v", err)
	}
	// 之后同配方的请求不再弹卡，直接放行
	fa.emitPerm(permReqCmd("req-b", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	if reqID, optionID, ok := fa.lastApprove(); !ok || reqID != "req-b" || optionID != "o1" {
		t.Fatalf("approveCount = %d，want 2（同配方应免审）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status != model.TaskRunning {
		t.Fatalf("status = %q, want running（同配方不该再弹卡）", tt.Status)
	}
}

// TestWirePermission_UnknownDecisionStillFails 真正不该糊弄的那一类：
// 从来不存在（或属于别的任务）的 decisionID 必须继续报错 ——
// 幂等不能把"串任务"这种真 bug 一起吞掉。
func TestWirePermission_UnknownDecisionStillFails(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	fa.emitPerm(permReq("req-real", "pwsh", "execute", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	err := pw.Resolve("req-from-another-task", "approve")
	if err == nil {
		t.Fatal("未知 decisionID 必须报错（幂等只针对已结算的 id）")
	}
	if !strings.Contains(err.Error(), "no pending permission") {
		t.Fatalf("错误文案应指出 no pending，实际: %v", err)
	}
	if n := fa.approveCount(); n != 0 {
		t.Fatalf("approveCount = %d，want 0", n)
	}
}

// TestWirePermission_AutoApprovedIsRemembered 自动放行（免审名单）也记 settled：
// 否则"这条 id 怎么查不到"里会混进一批其实已经被自动放行的请求，排查方向直接跑偏。
func TestWirePermission_AutoApprovedIsRemembered(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"read"})

	fa.emitPerm(permReq("req-auto", "ls", "read", standardOptions()))
	if n := fa.approveCount(); n != 1 {
		t.Fatalf("approveCount = %d，want 1（免审应自动放行）", n)
	}
	if !pw.hasSettled("req-auto") {
		t.Fatal("自动放行的 reqID 必须记进 settled")
	}
	// store.Create 恒把新任务置 pending（见 task_store.go），本用例没有真的跑一轮，
	// 所以判据是"免审**没有**把它推进 waiting_input"，而不是"等于 running"。
	if tt, _ := store.Get(taskID); tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
		t.Fatalf("status = %q decision=%+v，want 免审不进 waiting_input、不产生决策卡", tt.Status, tt.CurrentDecision)
	}
	// 事后那张（从未展示过的）卡被点：得到"已处理"，不是 no pending。
	if err := pw.Resolve("req-auto", "approve"); err != nil {
		t.Fatalf("已自动放行的 reqID 重复投递应当幂等成功，实际: %v", err)
	}
	if n := fa.approveCount(); n != 1 {
		t.Fatalf("approveCount = %d，want 1（不该重复驱动 adapter）", n)
	}
}

// TestWirePermission_TimeoutReminderDoesNotDenySameFingerprint 到提醒间隔不 Deny，
// 也不应开超时冷却（旧语义的"同指纹短时再来直接 deny"随"超时不 Deny"一并退出）。
func TestWirePermission_TimeoutReminderDoesNotDenySameFingerprint(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, 40*time.Millisecond)
	defer pw.Unwire()
	pw.SetApprovalMaxWait(time.Minute)

	fa.emitPerm(permReqCmd("req-cd1", "Bash", "execute", "go test ./internal/core -count=1", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	time.Sleep(120 * time.Millisecond) // 越过提醒间隔
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("deny calls=%d after reminder, want 0", got)
	}

	fa.emitPerm(permReqCmd("req-cd2", "Bash", "execute", "go test ./internal/agent -run Foo", standardOptions()))
	time.Sleep(120 * time.Millisecond)
	if got := fa.denyCount(); got != 0 {
		t.Fatalf("same fingerprint must not be denied after reminder, deny=%d", got)
	}
	tt, _ := store.Get(taskID)
	if tt.Status != model.TaskWaitingInput || tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-cd1" {
		t.Fatalf("first card must stay displayed: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
	}
}

// TestForceClearDecision_ClearsStaleCard advance 失败路径用的强制清卡。
func TestForceClearDecision_ClearsStaleCard(t *testing.T) {
	_, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()

	_, err := store.Update(taskID, func(tk *model.Task) bool {
		tk.Status = model.TaskWaitingInput
		tk.CurrentDecision = &model.Decision{ID: "stale-req", Kind: model.DecisionKindApproval, ToolName: "Bash"}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	cleared, ok := pw.forceClearDecision("stale-req")
	if !ok || cleared == nil {
		t.Fatal("forceClearDecision want applied")
	}
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision != nil || tt.Status != model.TaskRunning {
		t.Fatalf("after clear: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
	}
}

// seedTurnEvent 往任务事件流追加一条 EventUser，使 CurrentTurnCount >= 1（approve_turn 日志用）。
func seedTurnEvent(t *testing.T, store *TaskStore, taskID string) {
	t.Helper()
	_, err := store.Update(taskID, func(tk *model.Task) bool {
		store.AppendEvent(tk, model.TaskEvent{Type: model.EventUser, Text: "seed turn"})
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestWirePermission_ApproveTurnSameTurnHit 本轮同类免审后，同 turn 内同类自动放行。
func TestWirePermission_ApproveTurnSameTurnHit(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	seedTurnEvent(t, store, taskID)

	fa.emitPerm(permReqCmd("req-t1", "pwsh", "execute", "curl -s http://127.0.0.1:3000/api/tasks", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-t1", "approve_turn"); err != nil {
		t.Fatalf("resolve approve_turn: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1", fa.approveCount())
	}

	// 同配方第二次：本 turn 内免审。
	fa.emitPerm(permReqCmd("req-t2", "pwsh", "execute", "curl -s -o NUL http://127.0.0.1:3000/ready", standardOptions()))
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（同 turn 同配方应免审）", fa.approveCount())
	}
	if tt, _ := store.Get(taskID); tt.Status != model.TaskRunning {
		t.Fatalf("status=%q, want running", tt.Status)
	}
}

// TestWirePermission_ApproveTurnClearCrossTurnMiss ClearTurnMemory 后不再免审（模拟新 turn）。
func TestWirePermission_ApproveTurnClearCrossTurnMiss(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	seedTurnEvent(t, store, taskID)

	fa.emitPerm(permReqCmd("req-c1", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-c1", "approve_turn"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	pw.ClearTurnMemory()

	fa.emitPerm(permReqCmd("req-c2", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（ClearTurnMemory 后不得免审）", fa.approveCount())
	}
}

// TestWirePermission_ApproveTurnHardBoundaryDelete 硬边界删除类不得记入 turn 记忆。
func TestWirePermission_ApproveTurnHardBoundaryDelete(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	seedTurnEvent(t, store, taskID)

	fa.emitPerm(permReqCmd("req-rm", "pwsh", "execute", "Remove-Item -Recurse -Force build", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-rm", "approve_turn"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	fa.emitPerm(permReqCmd("req-curl", "pwsh", "execute", "curl -s http://127.0.0.1:3000/ready", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（删除类 turn 免审不得放行其它 execute）", fa.approveCount())
	}
}

// TestWirePermission_ApproveTurnNoLeakToSession approve_turn 不得写入 session 记忆。
func TestWirePermission_ApproveTurnNoLeakToSession(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	seedTurnEvent(t, store, taskID)

	fa.emitPerm(permReq("req-e1", "Write", "edit", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if err := pw.Resolve("req-e1", "approve_turn"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	waitForStatus(t, store, taskID, model.TaskRunning, time.Second)

	// 同 turn：edit 应免审（turnAlways）。
	fa.emitPerm(permReq("req-e2", "Write", "edit", standardOptions()))
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（同 turn edit 应免审）", fa.approveCount())
	}

	// 清 turn 记忆后：不得因误写 sessionAlways 而继续免审。
	pw.ClearTurnMemory()
	fa.emitPerm(permReq("req-e3", "Write", "edit", standardOptions()))
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if fa.approveCount() != 2 {
		t.Fatalf("approveCount=%d, want 2（turn 记忆不得泄漏到 session）", fa.approveCount())
	}
}
