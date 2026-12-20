package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// cleanupOrderRecorder 记录「会话关闭 / 进程退出 / 沙箱清理」等事件顺序，供顺序断言。
type cleanupOrderRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *cleanupOrderRecorder) add(ev string) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *cleanupOrderRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *cleanupOrderRecorder) count(ev string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.events {
		if e == ev {
			n++
		}
	}
	return n
}

func assertEventOrder(t *testing.T, rec *cleanupOrderRecorder, before, after string) {
	t.Helper()
	evs := rec.list()
	bi, ai := -1, -1
	for i, e := range evs {
		if e == before && bi < 0 {
			bi = i
		}
		if e == after && ai < 0 {
			ai = i
		}
	}
	if bi < 0 || ai < 0 || bi >= ai {
		t.Fatalf("event order %q -> %q not satisfied: %v", before, after, evs)
	}
}

// orderRecordingAdapter 在 fakeAgentAdapter.Close 前后记录事件，模拟「进程退出确认」。
type orderRecordingAdapter struct {
	*fakeAgentAdapter
	rec *cleanupOrderRecorder
}

func (a *orderRecordingAdapter) Close(ctx context.Context) error {
	a.rec.add("adapter_close_begin")
	err := a.fakeAgentAdapter.Close(ctx)
	a.rec.add("adapter_close_done")
	return err
}

// orderRecordingRunner 是镜像 AgentManager 语义的最小 fake：
// CloseWithReason 幂等、先关 adapter 再触发 onSessionClosed；支持阻塞 Close 与注入 Close 错误。
type orderRecordingRunner struct {
	mu           sync.Mutex
	rec          *cleanupOrderRecorder
	adapters     map[string]agent.AgentAdapter
	closing      map[string]chan struct{}
	onClosed     func(taskID, reason string)
	cancelN      int
	closeN       int
	closeErr     error
	closeEntered chan struct{}
	closeBlock   chan struct{}
}

func newOrderRecordingRunner(rec *cleanupOrderRecorder) *orderRecordingRunner {
	return &orderRecordingRunner{
		rec:      rec,
		adapters: make(map[string]agent.AgentAdapter),
		closing:  make(map[string]chan struct{}),
	}
}

func (r *orderRecordingRunner) registerAdapter(taskID string, rec *cleanupOrderRecorder) *orderRecordingAdapter {
	a := &orderRecordingAdapter{
		fakeAgentAdapter: &fakeAgentAdapter{
			sessionID:         "sess-order",
			permRelease:       make(chan struct{}),
			sendPromptStarted: make(chan struct{}, 1),
			done:              make(chan struct{}),
			imageCapable:      true,
		},
		rec: rec,
	}
	r.mu.Lock()
	r.adapters[taskID] = a
	r.mu.Unlock()
	return a
}

func (r *orderRecordingRunner) setCloseErr(err error) {
	r.mu.Lock()
	r.closeErr = err
	r.mu.Unlock()
}

func (r *orderRecordingRunner) closeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeN
}

func (r *orderRecordingRunner) Open(context.Context, string, string, agent.SessionConfig) (agent.AgentAdapter, bool, error) {
	return nil, false, errors.New("orderRecordingRunner: Open not used in this test")
}
func (r *orderRecordingRunner) Run(context.Context, string, string, string) error { return nil }
func (r *orderRecordingRunner) RunRich(context.Context, string, string, string, []agent.ImageInput) error {
	return nil
}
func (r *orderRecordingRunner) Cancel(ctx context.Context, taskID string) error {
	r.mu.Lock()
	a := r.adapters[taskID]
	r.mu.Unlock()
	if a == nil {
		return nil
	}
	r.mu.Lock()
	r.cancelN++
	r.mu.Unlock()
	r.rec.add("cancel")
	return a.Cancel(ctx, "")
}
func (r *orderRecordingRunner) Close(taskID string) error {
	return r.CloseWithReason(taskID, agent.SessionCloseOther)
}
func (r *orderRecordingRunner) CloseWithReason(taskID, reason string) error {
	r.mu.Lock()
	if done, ok := r.closing[taskID]; ok {
		// 镜像生产 AgentManager：并发 CloseWithReason 等待在途 Close 完成后返回。
		r.mu.Unlock()
		<-done
		return nil
	}
	a := r.adapters[taskID]
	if a == nil {
		r.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	r.closing[taskID] = done
	r.closeN++
	onClosed := r.onClosed
	entered := r.closeEntered
	block := r.closeBlock
	r.mu.Unlock()

	r.rec.add("close_begin")
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if block != nil {
		<-block
	}
	closeErr := a.Close(context.Background())
	r.rec.add("close_done")
	// 先完成 adapter.Close 再摘表并回调；有并发 Close 等待时在回调/清理后释放。
	r.mu.Lock()
	delete(r.adapters, taskID)
	delete(r.closing, taskID)
	err := r.closeErr
	r.mu.Unlock()
	if onClosed != nil {
		onClosed(taskID, reason)
	}
	close(done)
	if err != nil {
		return err
	}
	return closeErr
}
func (r *orderRecordingRunner) Adapter(taskID string) agent.AgentAdapter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.adapters[taskID]
}
func (r *orderRecordingRunner) SessionID(string) string { return "" }
func (r *orderRecordingRunner) SupportsImagePrompt(string) bool {
	return false
}
func (r *orderRecordingRunner) SetOnSessionClosed(fn func(taskID, reason string)) {
	r.mu.Lock()
	r.onClosed = fn
	r.mu.Unlock()
}

func newCleanupOrderRunner(t *testing.T, rec *cleanupOrderRecorder) (*TaskRunner, *TaskStore, *orderRecordingRunner) {
	t.Helper()
	store := newTestTaskStore(t)
	wm := NewWorktreeManager(zap.NewNop(), t.TempDir())
	bus := NewEventBus()
	hooks := NewHookService(5 * time.Second)
	tr := NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	mgr := newOrderRecordingRunner(rec)
	tr.SetAgentManager(mgr, true, 0)
	tr.SetSandboxTaskCleanup(func(task *model.Task) error {
		rec.add("cleanup")
		return nil
	})
	return tr, store, mgr
}

func newCleanupOrderTask(t *testing.T, store *TaskStore, sandbox bool, status model.TaskStatus) *model.Task {
	t.Helper()
	work := t.TempDir()
	mode := model.SandboxModeOff
	if sandbox {
		mode = model.SandboxModeSandbox
	}
	task, err := store.Create(&model.Task{
		ProjectID: "p-cleanup-order", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: mode,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if status != "" {
		updated, err := store.Update(task.ID, func(x *model.Task) bool {
			x.Status = status
			return true
		})
		if err != nil {
			t.Fatalf("Update status: %v", err)
		}
		task = updated
	}
	return task
}

func TestSandboxCleanupOrder_CancelACPPath(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)

	// 2.4：取消只取消当前轮并回 idle；不关闭会话、不清理资源。
	if err := tr.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskCancelled {
		t.Fatalf("task=%+v, want cancelled", got)
	}
	if mgr.closeCount() != 0 || mgr.Adapter(task.ID) == nil {
		t.Fatalf("cancel closed sandbox session: close=%d adapter=%v", mgr.closeCount(), mgr.Adapter(task.ID))
	}
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("cancel cleaned resources: calls=%d events=%v", n, rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("cancel phase=%q want idle", ph)
	}

	// 显式销毁才走 0.1 顺序：Close/确认退出 -> 清理。
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	assertEventOrder(t, rec, "adapter_close_done", "close_done")
	assertEventOrder(t, rec, "close_done", "cleanup")
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("destroy cleanup calls=%d want 1, events=%v", n, rec.list())
	}
	// 销毁幂等：重复触发不再有效清理。
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask repeat: %v", err)
	}
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("repeat destroy cleanup calls=%d want 1, events=%v", n, rec.list())
	}
}

func TestSandboxCleanupOrder_CompletedPath(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)

	tr.completeAfterTurn(task.ID, "done")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskCompleted {
		t.Fatalf("task=%+v, want completed", got)
	}
	if mgr.closeCount() != 0 || mgr.Adapter(task.ID) == nil {
		t.Fatalf("completed round closed sandbox session: close=%d adapter=%v", mgr.closeCount(), mgr.Adapter(task.ID))
	}
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("completed round cleaned resources: calls=%d events=%v", n, rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("completed phase=%q want idle", ph)
	}
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	assertEventOrder(t, rec, "adapter_close_done", "close_done")
	assertEventOrder(t, rec, "close_done", "cleanup")
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1, events=%v", n, rec.list())
	}
}

func TestSandboxCleanupOrder_FailPath(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)

	tr.failTask(task.ID, "boom")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskFailed {
		t.Fatalf("task=%+v, want failed", got)
	}
	if mgr.closeCount() != 0 || rec.count("cleanup") != 0 {
		t.Fatalf("failed round closed/cleaned sandbox: close=%d events=%v", mgr.closeCount(), rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("failed phase=%q want idle", ph)
	}
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	assertEventOrder(t, rec, "adapter_close_done", "close_done")
	assertEventOrder(t, rec, "close_done", "cleanup")
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1, events=%v", n, rec.list())
	}
}

func TestSandboxCleanupOrder_ForceFailPath(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)

	tr.forceFailTask(task.ID, "force boom")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskFailed {
		t.Fatalf("task=%+v, want failed", got)
	}
	if mgr.closeCount() != 0 || rec.count("cleanup") != 0 {
		t.Fatalf("forceFail closed/cleaned sandbox: close=%d events=%v", mgr.closeCount(), rec.list())
	}
	tr.forceFailTask(task.ID, "force boom again")
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("repeated forceFail cleaned before destroy: calls=%d events=%v", n, rec.list())
	}
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	assertEventOrder(t, rec, "adapter_close_done", "close_done")
	assertEventOrder(t, rec, "close_done", "cleanup")
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1, events=%v", n, rec.list())
	}
	// 重复销毁不重复有效清理。
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonIdleTTL); err != nil {
		t.Fatalf("repeat destroy: %v", err)
	}
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls after repeat destroy=%d want 1, events=%v", n, rec.list())
	}
}

func TestSandboxCleanupOrder_CloseBlocksUntilProcessExitThenCleanup(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskCompleted)
	mgr.registerAdapter(task.ID, rec)
	mgr.closeEntered = make(chan struct{}, 1)
	mgr.closeBlock = make(chan struct{})

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete)
	}()

	select {
	case <-mgr.closeEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sandbox session close to start")
	}
	// 会话 Close 尚未返回/进程未确认退出：清理不得抢先执行。
	time.Sleep(50 * time.Millisecond)
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("cleanup ran before close completed: events=%v", rec.list())
	}
	close(mgr.closeBlock)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DestroySandboxTask")
	}
	assertEventOrder(t, rec, "close_done", "cleanup")
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1, events=%v", n, rec.list())
	}
}

func TestSandboxCleanupOrder_CloseErrorStillCleansUpOnce(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskCompleted)
	mgr.registerAdapter(task.ID, rec)
	mgr.setCloseErr(errors.New("close failed"))

	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1 despite close error, events=%v", n, rec.list())
	}
	assertEventOrder(t, rec, "close_done", "cleanup")
}

func TestSandboxCleanupOrder_NonSandboxDoesNotForceClose(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, false, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)

	tr.completeTask(task.ID, "done")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskCompleted {
		t.Fatalf("task=%+v, want completed", got)
	}
	if mgr.closeCount() != 0 {
		t.Fatalf("non-sandbox close calls=%d want 0 (keepAlive unchanged)", mgr.closeCount())
	}
	if mgr.Adapter(task.ID) == nil {
		t.Fatal("non-sandbox session was closed; behavior must remain unchanged")
	}
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("non-sandbox cleanup calls=%d want 0", n)
	}

	task2 := newCleanupOrderTask(t, store, false, model.TaskRunning)
	mgr.registerAdapter(task2.ID, rec)
	tr.failTask(task2.ID, "boom")
	if mgr.closeCount() != 0 || mgr.Adapter(task2.ID) == nil {
		t.Fatalf("non-sandbox fail closed session unexpectedly: close=%d adapter=%v", mgr.closeCount(), mgr.Adapter(task2.ID))
	}
}

func TestSandboxCleanupOrder_WaitingInputDoesNotCloseOrCleanup(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	mgr.registerAdapter(task.ID, rec)

	tr.transition(task.ID, model.TaskWaitingInput, func(t *model.Task) {
		t.CurrentDecision = &model.Decision{ID: "c1", Kind: model.DecisionKindApproval}
	})
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskWaitingInput {
		t.Fatalf("task=%+v, want waiting_input", got)
	}
	if mgr.closeCount() != 0 || mgr.Adapter(task.ID) == nil {
		t.Fatalf("waiting_input closed session unexpectedly: close=%d adapter=%v", mgr.closeCount(), mgr.Adapter(task.ID))
	}
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("waiting_input cleanup calls=%d want 0", n)
	}
	// 非销毁路径的会话关闭回调也不触发沙箱清理（资源保留供复用）。
	tr.onAgentSessionClosed(task.ID, agent.SessionCloseOther)
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("non-destroy onAgentSessionClosed cleanup calls=%d want 0", n)
	}
}

func TestSandboxCleanupOrder_RunSandboxTaskCleanupIdempotentAndConcurrent(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, _ := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskCompleted)

	tr.runSandboxTaskCleanup(task)
	tr.runSandboxTaskCleanup(task)
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("sequential cleanup calls=%d want 1, events=%v", n, rec.list())
	}

	// 销毁清理与重复触发并发：只执行一次、不 panic。
	rec2 := &cleanupOrderRecorder{}
	tr2, store2, _ := newCleanupOrderRunner(t, rec2)
	task2 := newCleanupOrderTask(t, store2, true, model.TaskCompleted)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			tr2.runSandboxTaskCleanup(task2)
		}()
		go func() {
			defer wg.Done()
			_ = tr2.DestroySandboxTask(task2.ID, SandboxDestroyReasonDelete)
		}()
	}
	wg.Wait()
	if n := rec2.count("cleanup"); n != 1 {
		t.Fatalf("concurrent cleanup calls=%d want 1, events=%v", n, rec2.list())
	}
}

func TestSandboxCleanupOrder_PrintCancelWaitsForProcessExit(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, _ := newCleanupOrderRunner(t, rec)
	tr.useACP = false // print 路径取消（liveProc）语义
	tr.ConfigureSandboxLifecycle(time.Minute, 300*time.Millisecond)
	task := newCleanupOrderTask(t, store, true, model.TaskRunning)
	canceled := make(chan struct{}, 1)
	lp := &liveProc{taskID: task.ID, done: make(chan struct{}), cancel: func() {
		select {
		case canceled <- struct{}{}:
		default:
		}
	}}
	tr.mu.Lock()
	tr.running[task.ID] = lp
	tr.mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- tr.Cancel(task.ID) }()

	waitFor(t, 2*time.Second, "task cancelled status", func() bool {
		got, ok := store.Get(task.ID)
		return ok && got != nil && got.Status == model.TaskCancelled
	})
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("Cancel did not cancel live process")
	}
	// 进程未确认退出：取消应停留 settling，清理不得发生。
	time.Sleep(50 * time.Millisecond)
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("cleanup ran while cancelling: events=%v", rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseSettling) {
		t.Fatalf("phase while waiting process exit=%q want settling", ph)
	}
	close(lp.done)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Cancel")
	}
	// 2.4：取消后资源保留（idle），不清理；销毁时才清理。
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("cleanup calls=%d want 0 after cancel (resources retained), events=%v", n, rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("phase after cancel=%q want idle", ph)
	}
	if err := tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1 after destroy, events=%v", n, rec.list())
	}
}

func TestSandboxCleanupOrder_ConcurrentCloseWaitsBeforeCleanup(t *testing.T) {
	rec := &cleanupOrderRecorder{}
	tr, store, mgr := newCleanupOrderRunner(t, rec)
	task := newCleanupOrderTask(t, store, true, model.TaskCompleted)
	mgr.registerAdapter(task.ID, rec)
	mgr.closeEntered = make(chan struct{}, 1)
	mgr.closeBlock = make(chan struct{})

	// 外部（ACP idle reaper）已摘除/正在关闭会话但 adapter.Close 未返回。
	externalDone := make(chan struct{})
	go func() {
		_ = mgr.CloseWithReason(task.ID, agent.SessionCloseReaper)
		close(externalDone)
	}()
	select {
	case <-mgr.closeEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("external close did not enter adapter.Close")
	}
	// 并发 Destroy 必须等待在途 Close 确认退出完成，不能抢先 cleanup。
	destroyDone := make(chan error, 1)
	go func() { destroyDone <- tr.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete) }()
	time.Sleep(60 * time.Millisecond)
	if n := rec.count("cleanup"); n != 0 {
		t.Fatalf("cleanup ran while adapter.Close still in flight: events=%v", rec.list())
	}
	close(mgr.closeBlock)
	select {
	case <-externalDone:
	case <-time.After(2 * time.Second):
		t.Fatal("external close did not finish")
	}
	select {
	case err := <-destroyDone:
		if err != nil {
			t.Fatalf("DestroySandboxTask: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("DestroySandboxTask did not finish after close")
	}
	assertEventOrder(t, rec, "adapter_close_done", "close_done")
	assertEventOrder(t, rec, "close_done", "cleanup")
	if n := rec.count("cleanup"); n != 1 {
		t.Fatalf("cleanup calls=%d want 1, events=%v", n, rec.list())
	}
	if ph := tr.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseDestroyed) {
		t.Fatalf("phase=%q want destroyed", ph)
	}
}
