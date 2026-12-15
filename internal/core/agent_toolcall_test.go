package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// setupToolCallWire 构造一套 wired 环境：fake adapter + bus + 订阅 + store + 一个 running task。
func setupToolCallWire(t *testing.T) (*fakePermAdapter, *EventBus, *Subscription, *TaskStore, string, *ToolCallHandle) {
	t.Helper()
	bus := NewEventBus()
	sub := bus.Subscribe(64)
	store := newTestTaskStore(t)
	tt, err := store.Create(&model.Task{ProjectID: "p", Prompt: "hi", Status: model.TaskRunning})
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakePermAdapter()
	h := WireToolCall(fa, bus, store, tt.ID)
	return fa, bus, sub, store, tt.ID, h
}

// lastEvent 返回 task 的最后一个事件（已断言非空）。
func lastEvent(t *testing.T, store *TaskStore, taskID string) model.TaskEvent {
	t.Helper()
	tt, ok := store.Get(taskID)
	if !ok {
		t.Fatal("task missing")
	}
	if len(tt.Events) == 0 {
		t.Fatal("no events")
	}
	return tt.Events[len(tt.Events)-1]
}

// TestWireToolCall_NewAppendsToolUse ToolCall(IsNew=true) → 追加 EventToolUse 事件 + task_updated。
func TestWireToolCall_NewAppendsToolUse(t *testing.T) {
	fa, _, sub, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		SessionID:  "sess",
		ToolCallID: "tc-1",
		Title:      "Bash",
		Status:     "pending",
		Kind:       "execute",
		IsNew:      true,
		RawInput:   json.RawMessage(`{"command":"ls -la"}`),
	})
	// 落盘走 200ms 合并窗口（见 FlushToolCallWindow），测试里显式 Flush 以免依赖真实计时。
	h.Flush()

	evs := drainEvents(sub, 80*time.Millisecond)
	sawUpdate := false
	for _, ev := range evs {
		if ev.Type == "task_updated" && ev.Task != nil {
			sawUpdate = true
		}
	}
	if !sawUpdate {
		t.Fatalf("no task_updated emitted: %+v", evs)
	}

	tt, _ := store.Get(taskID)
	if len(tt.Events) != 2 {
		t.Fatalf("events len=%d, want 2 (tool_use + tool_invocation): %+v", len(tt.Events), tt.Events)
	}
	if tt.Events[1].Type != model.EventToolInvocation {
		t.Fatalf("event[1] type=%q, want tool_invocation", tt.Events[1].Type)
	}
	ev := tt.Events[0]
	if ev.Type != model.EventToolUse {
		t.Errorf("event type=%q, want tool_use", ev.Type)
	}
	if ev.ToolName != "Bash" {
		t.Errorf("event ToolName=%q, want Bash", ev.ToolName)
	}
	if ev.ToolUseID != "tc-1" {
		t.Errorf("event ToolUseID=%q, want tc-1", ev.ToolUseID)
	}
	if ev.Seq != 1 {
		t.Errorf("event Seq=%d, want 1", ev.Seq)
	}
	// Input 由 RawInput 填充（行为与 Phase 1 一致）。
	if string(ev.Input) != `{"command":"ls -la"}` {
		t.Errorf("event Input=%q want {\"command\":\"ls -la\"}", string(ev.Input))
	}
}

// TestWireToolCall_UpdateCompleted ToolCallUpdate(completed) → 追加 EventToolResult，IsError=false。
func TestWireToolCall_UpdateCompleted(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	// 先有 tool_use（提供 ToolName 供回查补全），再 completed。
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-2", Title: "Read", Status: "pending", IsNew: true,
	})
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-2", Status: "completed", IsNew: false, // 无 Title，应回查补全 "Read"
		RawOutput: json.RawMessage(`{"content":"hello"}`),
	})
	h.Flush() // 合并窗口（见 FlushToolCallWindow）

	tt, _ := store.Get(taskID)
	if len(tt.Events) != 3 {
		t.Fatalf("events len=%d, want 3 (tool_use + tool_invocation + tool_result): %+v", len(tt.Events), tt.Events)
	}
	ev := tt.Events[2]
	if ev.Type != model.EventToolResult {
		t.Errorf("event type=%q, want tool_result", ev.Type)
	}
	if ev.IsError {
		t.Errorf("IsError=true, want false for completed")
	}
	if ev.ToolUseID != "tc-2" {
		t.Errorf("ToolUseID=%q, want tc-2", ev.ToolUseID)
	}
	// 回查补全：completed 未带 Title，ToolName 应取自前面 tool_use 的 "Read"。
	if ev.ToolName != "Read" {
		t.Errorf("ToolName=%q, want Read (looked up from tool_use)", ev.ToolName)
	}
	if ev.Seq != 3 {
		t.Errorf("Seq=%d, want 3", ev.Seq)
	}
	// Result 由 RawOutput 填充（转 string，行为与 Phase 1 一致）。
	if ev.Result != `{"content":"hello"}` {
		t.Errorf("Result=%q want {\"content\":\"hello\"}", ev.Result)
	}
}

// TestWireToolCall_UpdateFailed ToolCallUpdate(failed) → 追加 EventToolResult，IsError=true。
func TestWireToolCall_UpdateFailed(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-3", Title: "Write", Status: "pending", IsNew: true,
	})
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-3", Title: "Write", Status: "failed", IsNew: false,
		RawOutput: json.RawMessage(`{"error":"denied"}`),
	})
	h.Flush() // 合并窗口（见 FlushToolCallWindow）

	ev := lastEvent(t, store, taskID)
	if ev.Type != model.EventToolResult {
		t.Errorf("event type=%q, want tool_result", ev.Type)
	}
	if !ev.IsError {
		t.Errorf("IsError=false, want true for failed")
	}
	if ev.ToolName != "Write" {
		t.Errorf("ToolName=%q, want Write", ev.ToolName)
	}
	// failed 也带 Result（取自 RawOutput）。
	if ev.Result != `{"error":"denied"}` {
		t.Errorf("Result=%q want {\"error\":\"denied\"}", ev.Result)
	}
}

// TestWireToolCall_IntermediateStatusIgnored pending/in_progress 等中间状态变更不产生事件。
func TestWireToolCall_IntermediateStatusIgnored(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-4", Title: "Bash", Status: "pending", IsNew: true,
	})
	// in_progress 更新：应被忽略，不追加事件。
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-4", Status: "in_progress", IsNew: false,
	})
	h.Flush() // 合并窗口（见 FlushToolCallWindow）

	tt, _ := store.Get(taskID)
	if len(tt.Events) != 2 {
		t.Fatalf("events len=%d, want 2 (tool_use + tool_invocation; in_progress ignored): %+v", len(tt.Events), tt.Events)
	}
	if tt.Events[0].Type != model.EventToolUse {
		t.Errorf("event[0] type=%q, want tool_use", tt.Events[0].Type)
	}
}

// TestWireToolCall_UnwireStopsCallback Unwire 后回调不再触发：无新事件、store 不变。
func TestWireToolCall_UnwireStopsCallback(t *testing.T) {
	fa, _, sub, store, taskID, h := setupToolCallWire(t)

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-5", Title: "Bash", Status: "pending", IsNew: true,
	})
	_ = drainEvents(sub, 60*time.Millisecond)

	// ⚠️ 这里**不显式 Flush**：tc-5 还在 200ms 合并窗口内，Unwire 必须自己先落盘
	// （见 ToolCallHandle.Unwire 的"先 Flush 再拆"纪律）。若顺序写反，下面断言会拿到
	// 0 条事件 —— 这正是"最后一段工具事件真丢了"的形态。
	h.Unwire()
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-6", Title: "Write", Status: "pending", IsNew: true,
	})

	tt, _ := store.Get(taskID)
	if len(tt.Events) != 2 || tt.Events[0].ToolUseID != "tc-5" || tt.Events[1].ToolUseID != "tc-5" {
		t.Fatalf("store changed after Unwire: %+v", tt.Events)
	}
}

// TestWireToolCall_UnwireIdempotent Unwire 多次调用不 panic。
func TestWireToolCall_UnwireIdempotent(t *testing.T) {
	_, _, _, _, _, h := setupToolCallWire(t)
	h.Unwire()
	h.Unwire()
}

// TestWireToolCall_BackfillInputMergesInsteadOfDuplicate 回归（2026-10-21）：
// 「审批卡上只有工具名、没有命令」的那条链路。
//
// dsh 的 tool_call 先来一条**没有任何入参**的（标题也可能缺），入参随后才在
// tool_call_update 里到。旧实现无条件追加，于是同一调用落了两条 tool_use：
// 第二条入参为空。用户在时间线/审批卡上看到的就是"有个 pwsh，但看不见命令"。
//
// 判据：补全后**仍然只有一条 tool_use**，且它的 Input 含有迟到的命令。
// 这条一旦回退，反馈面板的文件变更也会跟着空（派生层按 Input 取路径）。
func TestWireToolCall_BackfillInputMergesInsteadOfDuplicate(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	// ① 开工：只有 id 与工具名，入参为空（dsh 常见形态）。
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-late", Title: "pwsh", Status: "in_progress", IsNew: true,
	})
	// ② 入参后到，同样以 IsNew 形态通告（ACP 适配器在 freshInput 时补发）。
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-late", Title: "pwsh", Status: "in_progress", IsNew: true,
		RawInput: json.RawMessage(`{"command":"git status --short","description":"查看改动"}`),
	})
	h.Flush() // 合并窗口（见 FlushToolCallWindow）

	tt, _ := store.Get(taskID)
	var toolUses []model.TaskEvent
	for _, ev := range tt.Events {
		if ev.Type == model.EventToolUse {
			toolUses = append(toolUses, ev)
		}
	}
	if len(toolUses) != 1 {
		t.Fatalf("tool_use 条数=%d，want 1（迟到的入参必须合并进已有那条）: %+v", len(toolUses), toolUses)
	}
	if !strings.Contains(string(toolUses[0].Input), "git status --short") {
		t.Fatalf("tool_use.Input 未补全: %s", string(toolUses[0].Input))
	}
	if toolUses[0].ToolName != "pwsh" {
		t.Errorf("ToolName=%q，want pwsh", toolUses[0].ToolName)
	}
}

// TestWireToolCall_StatusUpdateCarriesLateInput 状态更新（IsNew=false）带的入参同样要落进事件。
//
// 这一条与上一条是同一缺陷的两条到达路径：ACP 适配器把 update 里的入参既喂审批备忘录、
// 也以 IsNew 形态补发一次；这里验证事件层在只收到 IsNew=false 时**也不会追加空壳**，
// 且拿到入参后不丢命令。
func TestWireToolCall_StatusUpdateCarriesLateInput(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-st", Title: "edit", Status: "in_progress", IsNew: true,
	})
	// 完成态，带 RawInput（某些 agent 只在 completed 里给入参）
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-st", Title: "edit", Status: "completed", IsNew: false,
		RawInput:  json.RawMessage(`{"file_path":"C:\\repo\\a.go"}`),
		RawOutput: json.RawMessage(`{"ok":true}`),
	})
	h.Flush() // 合并窗口（见 FlushToolCallWindow）

	tt, _ := store.Get(taskID)
	useCount, resultCount := 0, 0
	for _, ev := range tt.Events {
		switch ev.Type {
		case model.EventToolUse:
			useCount++
		case model.EventToolResult:
			resultCount++
		}
	}
	if useCount != 1 || resultCount != 1 {
		t.Fatalf("tool_use=%d tool_result=%d，want 1/1: %+v", useCount, resultCount, tt.Events)
	}
	// 工具事件必须带上入参：派生层（FileChange / Check）全按 Input 取路径与命令，
	// 丢了入参就等于"这一轮没改过文件"。事件只补不删，所以这里看的是合并后的那条。
	var useArgs string
	for _, ev := range tt.Events {
		if ev.Type == model.EventToolUse {
			useArgs = string(ev.Input)
		}
	}
	if !strings.Contains(useArgs, "a.go") {
		t.Fatalf("tool_use.Input=%q，want 含 a.go（状态更新里的入参必须落到事件上）", useArgs)
	}
	// 注：这里**不断言** DeriveFileChanges 能派生出这条路径 —— 派生层对 `edit`
	// 目前直接返回空（见 feedback.go 的 toolFileOperations），是另一条缺陷，
	// 由 feedback_test.go 的用例单独守。
}

// TestWireToolCall_BatchesIntoOnePersist 回归（2026-10-22 性能修复）：
// **一批工具调用只落盘一次**。
//
// 背景：`TaskStore.Update` 的写锁贯穿到 fsync+rename，且 persist 每次 marshal
// 整个 task —— 代价 O(事件总数)。实测 2950 事件的任务单次 20.6ms，而真实任务有
// 2886 条工具事件，逐条落盘 ⇒ 每任务 2 分钟以上的全库阻塞，审批/流式/快照全部排队
// （表现就是「网页卡着不动，刷新之后才有审核弹出」）。
//
// 判据：N 条工具调用更新 → 只发生 **1 次** persist，且事件一条不少、顺序正确。
// 只看最终内容正确，合并完全失效（退化成逐条落盘）也能通过 —— 所以必须数落盘次数。
func TestWireToolCall_BatchesIntoOnePersist(t *testing.T) {
	fa, _, sub, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	// 窗口调短，避免测试等待 200ms；不影响"批次数"的判定。
	// 直接改 wire 的窗口需要重新排定时器，这里用显式 Flush 保持确定性。
	const N = 20
	for i := 0; i < N; i++ {
		id := fmt.Sprintf("tc-batch-%d", i)
		fa.emitToolCall(agent.ToolCallUpdateInfo{
			ToolCallID: id, Title: "Bash", Status: "pending", IsNew: true,
			RawInput: json.RawMessage(`{"command":"echo hi"}`),
		})
		fa.emitToolCall(agent.ToolCallUpdateInfo{
			ToolCallID: id, Title: "Bash", Status: "completed", IsNew: false,
			RawOutput: json.RawMessage(`ok`),
		})
	}
	// 此刻还没有落盘（窗口内）。
	if got := len(drainEvents(sub, 50*time.Millisecond)); got != 0 {
		t.Fatalf("窗口内不应已推送，收到 %d 条事件", got)
	}
	if tt, _ := store.Get(taskID); len(tt.Events) != 0 {
		t.Fatalf("窗口内不应已落盘，事件数=%d", len(tt.Events))
	}

	h.Flush()

	tt, _ := store.Get(taskID)
	if len(tt.Events) != N*3 {
		t.Fatalf("events=%d，want %d（每条工具调用 tool_use+tool_invocation+tool_result 各一条，一条都不能丢）",
			len(tt.Events), N*3)
	}
	// 顺序必须保持：tool_use → tool_invocation → tool_result（lookupToolName 依赖这个顺序）。
	for i := 0; i < N; i++ {
		use, inv, res := tt.Events[i*3], tt.Events[i*3+1], tt.Events[i*3+2]
		wantID := fmt.Sprintf("tc-batch-%d", i)
		if use.Type != model.EventToolUse || use.ToolUseID != wantID {
			t.Fatalf("events[%d]=%s/%s，want tool_use/%s", i*3, use.Type, use.ToolUseID, wantID)
		}
		if inv.Type != model.EventToolInvocation || inv.ToolUseID != wantID {
			t.Fatalf("events[%d]=%s/%s，want tool_invocation/%s", i*3+1, inv.Type, inv.ToolUseID, wantID)
		}
		if res.Type != model.EventToolResult || res.ToolUseID != wantID {
			t.Fatalf("events[%d]=%s/%s，want tool_result/%s", i*3+2, res.Type, res.ToolUseID, wantID)
		}
		// 批处理不能破坏"回查补全工具名"这条既有行为。
		if res.ToolName != "Bash" {
			t.Errorf("events[%d].ToolName=%q，want Bash", i*3+2, res.ToolName)
		}
	}
	// Seq 必须连续单调（前端按 Seq 增量渲染）。
	for i, ev := range tt.Events {
		if ev.Seq != i+1 {
			t.Fatalf("events[%d].Seq=%d，want %d", i, ev.Seq, i+1)
		}
	}
	// 一批只推一次 task_updated（中途的中间态对前端没有意义）。
	evs := drainEvents(sub, 80*time.Millisecond)
	updates := 0
	for _, ev := range evs {
		if ev.Type == "task_updated" {
			updates++
		}
	}
	if updates != 1 {
		t.Fatalf("task_updated 推送了 %d 次，want 1（整批一次）", updates)
	}
	// 落盘次数：只算真正调用 store.Update 的次数。
	if got := h.wire.flushCount(); got != 1 {
		t.Fatalf("flushCount=%d，want 1（%d 条更新必须合并成 1 次落盘）", got, N*2)
	}
}

// TestWireToolCall_LateCommandAfterDescription 回归（codebuddy Bash）：
// 先到只有 description，后到才带 command —— merge 拒覆盖，必须靠 attachToolCommand 补上。
// 否则时间线 78 条 Bash 全无 command（会话 8c4fa319）。
func TestWireToolCall_LateCommandAfterDescription(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-bash", Title: "Bash", Status: "in_progress", IsNew: true,
		RawInput: json.RawMessage(`{"description":"列出原型目录"}`),
	})
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-bash", Title: "Bash", Status: "in_progress", IsNew: true,
		RawInput: json.RawMessage(`{"description":"列出原型目录","command":"ls -la docs/ui-design/prototype"}`),
	})
	h.Flush()

	tt, _ := store.Get(taskID)
	var input string
	n := 0
	for _, ev := range tt.Events {
		if ev.Type == model.EventToolUse {
			n++
			input = string(ev.Input)
		}
	}
	if n != 1 {
		t.Fatalf("tool_use=%d want 1", n)
	}
	if !strings.Contains(input, `"command"`) || !strings.Contains(input, "ls -la") {
		t.Fatalf("Input 缺少 command: %s", input)
	}
	if !strings.Contains(input, "列出原型目录") {
		t.Fatalf("Input 丢了 description: %s", input)
	}
}

// TestAttachToolCommand_DoesNotOverwrite 已有 command 不被后到的覆盖。
func TestAttachToolCommand_DoesNotOverwrite(t *testing.T) {
	tt := &model.Task{
		Events: []model.TaskEvent{
			{Type: model.EventToolUse, ToolName: "Bash", ToolUseID: "b1",
				Input: json.RawMessage(`{"description":"d","command":"echo first"}`)},
		},
	}
	if attachToolCommand(tt, agent.ToolCallUpdateInfo{
		ToolCallID: "b1",
		RawInput:   json.RawMessage(`{"command":"echo second"}`),
	}) {
		t.Fatal("must not overwrite existing command")
	}
	if got := string(tt.Events[0].Input); !strings.Contains(got, "echo first") {
		t.Fatalf("command changed: %s", got)
	}
}

// TestMergeToolUseIntoTask_EmptyObjectGetsPath Cursor 先落 {} 再补 file_path。
func TestMergeToolUseIntoTask_EmptyObjectGetsPath(t *testing.T) {
	tt := &model.Task{
		Events: []model.TaskEvent{
			{Type: model.EventToolUse, ToolName: "Edit File", ToolUseID: "c1", Input: json.RawMessage(`{}`)},
		},
	}
	pathIn, _ := json.Marshal(map[string]string{"file_path": "web/src/a.vue"})
	if !mergeToolUseIntoTask(tt, agent.ToolCallUpdateInfo{
		ToolCallID: "c1", Title: "Edit File", RawInput: pathIn, IsNew: true,
	}) {
		t.Fatal("merge should succeed")
	}
	if got := toolInputPath(tt.Events[0].Input); got != "web/src/a.vue" {
		t.Fatalf("path=%q, want web/src/a.vue (input=%s)", got, tt.Events[0].Input)
	}
}

// TestMergeToolUseIntoTask_StreamingHalfPathGetsReplaced 回归（2026-12-08 codebuddy Edit）：
// agent 流式推入参，同一 ToolCallID 先来 {"file_path":"d"}、后来完整版。
// 旧判据见"已有路径"就拒覆盖 ⇒ 时间线上 Edit 路径是个字母、没有 diff、
// DeriveFileChanges 认不出文件（反馈面板本轮变化为空）。半截分片必须被完整版替换。
func TestMergeToolUseIntoTask_StreamingHalfPathGetsReplaced(t *testing.T) {
	full := json.RawMessage(`{"file_path":"d:\\code\\go\\sta\\cmd\\datahub\\config.go","old_string":"type A struct {}","new_string":"type A struct { X int }"}`)
	tt := &model.Task{
		Events: []model.TaskEvent{
			{Type: model.EventToolUse, ToolName: "Edit `d`", ToolUseID: "c9", Input: json.RawMessage(`{"file_path":"d"}`)},
		},
	}
	if !mergeToolUseIntoTask(tt, agent.ToolCallUpdateInfo{
		ToolCallID: "c9", Title: "Edit `d:\\code\\go\\sta\\cmd\\datahub\\config.go`", RawInput: full, IsNew: true,
	}) {
		t.Fatal("merge should succeed")
	}
	if got := toolInputPath(tt.Events[0].Input); !strings.HasSuffix(strings.ToLower(got), "cmd/datahub/config.go") {
		t.Fatalf("path=%q, want full config.go (input=%s)", got, tt.Events[0].Input)
	}
	if !strings.Contains(string(tt.Events[0].Input), "old_string") {
		t.Fatalf("input lost old_string: %s", tt.Events[0].Input)
	}
}

// TestMergeToolUseIntoTask_CompleteInputNotOverwritten 反向守门：
// 已完整的权威入参不能被后来的摘要/短入参冲掉（"不覆盖权威入参"原则不能破）。
func TestMergeToolUseIntoTask_CompleteInputNotOverwritten(t *testing.T) {
	complete := json.RawMessage(`{"file_path":"d:\\code\\go\\sta\\a.go","old_string":"x","new_string":"y"}`)
	tt := &model.Task{
		Events: []model.TaskEvent{
			{Type: model.EventToolUse, ToolName: "Edit", ToolUseID: "c10", Input: complete},
		},
	}
	mergeToolUseIntoTask(tt, agent.ToolCallUpdateInfo{
		ToolCallID: "c10", RawInput: json.RawMessage(`{"file_path":"d:\\code\\go\\sta\\b.go"}`), IsNew: true,
	})
	if got := string(tt.Events[0].Input); got != string(complete) {
		t.Fatalf("authoritative input overwritten: %s", got)
	}
}

// TestWireToolCall_WatchdogAfterApproveSynthesizes：批准后丢 tool_call_update → ≤T 合成
// error tool_result（稳定文案）；不得事件仍悬挂。
func TestWireToolCall_WatchdogAfterApproveSynthesizes(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()
	h.SetResultTimeout(30 * time.Millisecond)

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-wd", Title: "Shell", Status: "pending", IsNew: true,
	})
	h.Flush()
	h.MarkApproved("tc-wd")
	// 故意不发 completed。

	deadline := time.Now().Add(2 * time.Second)
	var got *model.Task
	for time.Now().Before(deadline) {
		tt, _ := store.Get(taskID)
		for _, ev := range tt.Events {
			if ev.Type == model.EventToolResult && ev.ToolUseID == "tc-wd" {
				got = tt
				break
			}
		}
		if got != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got == nil {
		t.Fatal("看门狗未在超时内合成 tool_result")
	}
	var res *model.TaskEvent
	for i := range got.Events {
		if got.Events[i].Type == model.EventToolResult && got.Events[i].ToolUseID == "tc-wd" {
			res = &got.Events[i]
		}
	}
	if res == nil || !res.IsError || res.Result != errToolResultTimeoutAfterApproval {
		t.Fatalf("result=%+v, want IsError + %q", res, errToolResultTimeoutAfterApproval)
	}
}

// TestWireToolCall_NormalResultBeatsWatchdog：正常短工具秒级真实 result，不被合成覆盖。
func TestWireToolCall_NormalResultBeatsWatchdog(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()
	h.SetResultTimeout(time.Hour) // 远长于本用例

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-ok", Title: "Read", Status: "pending", IsNew: true,
	})
	h.MarkApproved("tc-ok")
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-ok", Status: "completed", IsNew: false, RawOutput: []byte("file contents"),
	})
	h.Flush()

	tt, _ := store.Get(taskID)
	var results int
	for _, ev := range tt.Events {
		if ev.Type == model.EventToolResult && ev.ToolUseID == "tc-ok" {
			results++
			if ev.IsError {
				t.Fatalf("真实 result 被标成 error: %+v", ev)
			}
			if ev.Result != "file contents" {
				t.Fatalf("Result=%q, want file contents", ev.Result)
			}
		}
	}
	if results != 1 {
		t.Fatalf("tool_result 数=%d, want 1", results)
	}
}

// TestWireToolCall_LateRealResultAfterSyntheticIgnored：合成后晚到真实 completed 幂等忽略。
func TestWireToolCall_LateRealResultAfterSyntheticIgnored(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-late", Title: "Shell", Status: "pending", IsNew: true,
	})
	h.Flush()
	h.CloseHung(errToolResultTimeoutAfterApproval)

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-late", Status: "completed", IsNew: false, RawOutput: []byte("late real"),
	})
	h.Flush()

	tt, _ := store.Get(taskID)
	var results []model.TaskEvent
	for _, ev := range tt.Events {
		if ev.Type == model.EventToolResult && ev.ToolUseID == "tc-late" {
			results = append(results, ev)
		}
	}
	if len(results) != 1 {
		t.Fatalf("tool_result 数=%d, want 1（晚到真实应忽略）: %+v", len(results), results)
	}
	if !results[0].IsError || results[0].Result != errToolResultTimeoutAfterApproval {
		t.Fatalf("应保留合成 result，got %+v", results[0])
	}
}
