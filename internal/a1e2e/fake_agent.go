package a1e2e

import (
	"context"
	"errors"
	"sync"

	"pieqi/internal/agent"
)

// fakeAdapter 是隔离 e2e harness 的 fake AgentAdapter：不启动任何真实 agent 进程，
// 只把权限请求回调接到真实的 PermissionWire；Approve/Deny 仅记录调用。
type fakeAdapter struct {
	taskID string

	mu           sync.Mutex
	onDelta      agent.ContentDeltaFunc
	onPerm       agent.PermissionRequestFunc
	onPermEnded  agent.PermissionEndedFunc
	onToolCall   agent.ToolCallUpdateFunc
	approveCalls []ApproveCall
	denyCalls    []string

	wired       chan struct{}
	wiredOnce   sync.Once
	started     chan struct{}
	startedOnce sync.Once
	release     chan struct{}
	releaseOnce sync.Once
	runDone     chan struct{}
	runDoneOnce sync.Once
	done        chan struct{}
	doneOnce    sync.Once
}

func newFakeAdapter(taskID string) *fakeAdapter {
	return &fakeAdapter{
		taskID:  taskID,
		wired:   make(chan struct{}),
		started: make(chan struct{}),
		release: make(chan struct{}),
		runDone: make(chan struct{}),
		done:    make(chan struct{}),
	}
}

func (f *fakeAdapter) NewSession(context.Context, agent.SessionConfig) (string, error) {
	return "sess-" + f.taskID, nil
}
func (f *fakeAdapter) RealSessionID(sessionID string) string { return sessionID }
func (f *fakeAdapter) SendPrompt(ctx context.Context, _ string, _ string) error {
	return f.waitTurn(ctx)
}
func (f *fakeAdapter) OnContentDelta(fn agent.ContentDeltaFunc) {
	f.mu.Lock()
	f.onDelta = fn
	f.mu.Unlock()
}
func (f *fakeAdapter) OnPermissionRequest(fn agent.PermissionRequestFunc) {
	f.mu.Lock()
	f.onPerm = fn
	f.mu.Unlock()
	f.wiredOnce.Do(func() { close(f.wired) })
}
func (f *fakeAdapter) OnPermissionEnded(fn agent.PermissionEndedFunc) {
	f.mu.Lock()
	f.onPermEnded = fn
	f.mu.Unlock()
}
func (f *fakeAdapter) OnToolCallUpdate(fn agent.ToolCallUpdateFunc) {
	f.mu.Lock()
	f.onToolCall = fn
	f.mu.Unlock()
}
func (f *fakeAdapter) Approve(_ context.Context, reqID, optionID string) error {
	f.mu.Lock()
	f.approveCalls = append(f.approveCalls, ApproveCall{ReqID: reqID, OptionID: optionID})
	f.mu.Unlock()
	return nil
}
func (f *fakeAdapter) Deny(_ context.Context, reqID string) error {
	f.mu.Lock()
	f.denyCalls = append(f.denyCalls, reqID)
	f.mu.Unlock()
	return nil
}
func (f *fakeAdapter) RespondPermission(ctx context.Context, reqID string, allow bool, optionID string) error {
	if allow {
		return f.Approve(ctx, reqID, optionID)
	}
	return f.Deny(ctx, reqID)
}
func (f *fakeAdapter) InjectToolResult(context.Context, string, string, string, bool) error {
	return nil
}
func (f *fakeAdapter) Cancel(context.Context, string) error {
	f.releaseOnce.Do(func() { close(f.release) })
	return nil
}
func (f *fakeAdapter) Close(context.Context) error {
	f.releaseOnce.Do(func() { close(f.release) })
	f.doneOnce.Do(func() { close(f.done) })
	return nil
}
func (f *fakeAdapter) Done() <-chan struct{} { return f.done }

// waitTurn 模拟一轮运行：阻塞直到 release / Close / ctx 取消，避免任务被立刻标 completed。
func (f *fakeAdapter) waitTurn(ctx context.Context) error {
	f.startedOnce.Do(func() { close(f.started) })
	defer f.runDoneOnce.Do(func() { close(f.runDone) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.release:
		return nil
	case <-f.done:
		return nil
	}
}

func (f *fakeAdapter) emitPerm(req agent.PermissionRequest) error {
	f.mu.Lock()
	fn := f.onPerm
	f.mu.Unlock()
	if fn == nil {
		return errors.New("fake adapter: OnPermissionRequest not wired")
	}
	fn(req)
	return nil
}

func (f *fakeAdapter) snapshotCalls() ([]ApproveCall, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ApproveCall(nil), f.approveCalls...), append([]string(nil), f.denyCalls...)
}

// fakeAgentManager 实现 TaskRunner 需要的 agentRunner（不依赖真实 AgentManager / 进程）。
type fakeAgentManager struct {
	mu       sync.Mutex
	adapters map[string]*fakeAdapter
	sessions map[string]string
	onClosed func(taskID, reason string)
}

func newFakeAgentManager() *fakeAgentManager {
	return &fakeAgentManager{
		adapters: make(map[string]*fakeAdapter),
		sessions: make(map[string]string),
	}
}

func (m *fakeAgentManager) Open(_ context.Context, taskID, _ string, _ agent.SessionConfig) (agent.AgentAdapter, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.adapters[taskID]; ok {
		return a, false, nil
	}
	a := newFakeAdapter(taskID)
	m.adapters[taskID] = a
	m.sessions[taskID] = "sess-" + taskID
	return a, false, nil
}

func (m *fakeAgentManager) Run(ctx context.Context, taskID, prompt, turnModel string) error {
	return m.RunRich(ctx, taskID, prompt, turnModel, nil)
}

func (m *fakeAgentManager) RunRich(ctx context.Context, taskID, _ string, _ string, _ []agent.ImageInput) error {
	m.mu.Lock()
	a := m.adapters[taskID]
	m.mu.Unlock()
	if a == nil {
		return errors.New("fake agent manager: no session")
	}
	return a.waitTurn(ctx)
}

func (m *fakeAgentManager) Cancel(ctx context.Context, taskID string) error {
	m.mu.Lock()
	a := m.adapters[taskID]
	m.mu.Unlock()
	if a == nil {
		return nil
	}
	return a.Cancel(ctx, "sess-"+taskID)
}

func (m *fakeAgentManager) Close(taskID string) error {
	return m.CloseWithReason(taskID, agent.SessionCloseOther)
}

func (m *fakeAgentManager) CloseWithReason(taskID, reason string) error {
	m.mu.Lock()
	a := m.adapters[taskID]
	delete(m.adapters, taskID)
	delete(m.sessions, taskID)
	onClosed := m.onClosed
	m.mu.Unlock()
	if a != nil {
		_ = a.Close(context.Background())
	}
	if onClosed != nil {
		onClosed(taskID, reason)
	}
	return nil
}

func (m *fakeAgentManager) Adapter(taskID string) agent.AgentAdapter {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.adapters[taskID]
	if a == nil {
		return nil
	}
	return a
}

func (m *fakeAgentManager) SessionID(taskID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[taskID]
}

func (m *fakeAgentManager) SupportsImagePrompt(string) bool { return false }

func (m *fakeAgentManager) SetOnSessionClosed(fn func(taskID, reason string)) {
	m.mu.Lock()
	m.onClosed = fn
	m.mu.Unlock()
}

func (m *fakeAgentManager) adapterFor(taskID string) *fakeAdapter {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.adapters[taskID]
}
