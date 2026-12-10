package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// V2.0.1 ac1：软完成收紧——有产出≠completed；未决审批 / 悬挂 tool_use → failed。
// 文案前缀钉死；choice 路径 B 不被改写。

func TestToolHungWithoutResult(t *testing.T) {
	cases := []struct {
		name   string
		events []model.TaskEvent
		want   bool
	}{
		{"empty", nil, false},
		{"text only", []model.TaskEvent{{Type: model.EventText, Text: "hi"}}, false},
		{"tool_use then result", []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "c1"},
			{Type: model.EventToolResult, ToolUseID: "c1"},
		}, false},
		{"hung tool_use", []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "c1"},
		}, true},
		{"hung then trailing text", []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "c1"},
			{Type: model.EventText, Text: "still talking"},
			{Type: model.EventThinking, Text: "..."},
		}, true},
		{"matched then new hung", []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "c1"},
			{Type: model.EventToolResult, ToolUseID: "c1"},
			{Type: model.EventToolUse, ToolUseID: "c2"},
		}, true},
		{"last is result", []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "c1"},
			{Type: model.EventText, Text: "x"},
			{Type: model.EventToolResult, ToolUseID: "c1"},
			{Type: model.EventText, Text: "done"},
		}, false},
		{"empty tool use id counts as hung", []model.TaskEvent{
			{Type: model.EventToolUse},
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolHungWithoutResult(tc.events); got != tc.want {
				t.Fatalf("toolHungWithoutResult=%v, want %v", got, tc.want)
			}
		})
	}
}

// TestCompleteAfterTurn_PendingPermissionFails：wire 仍有未 settle pending → failed + approval unresolved。
func TestCompleteAfterTurn_PendingPermissionFails(t *testing.T) {
	tr, store, bus, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-perm", Prompt: "p", Output: "partial"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Events = append(x.Events, model.TaskEvent{Type: model.EventText, Text: "partial", At: time.Now()})
		return true
	})

	fa := newFakePermAdapter()
	ph := WirePermission(fa, bus, store, task.ID, nil, time.Minute, nil, nil)
	defer ph.Unwire()
	registerTestWires(t, tr, task.ID, ph)
	ph.mu.Lock()
	ph.pending["req-hang"] = &permPending{reqID: "req-hang"}
	ph.mu.Unlock()

	tr.completeAfterTurn(task.ID, "partial")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%s, want failed（有 pending 不得 completed）", got.Status)
	}
	if !strings.Contains(got.Error, errApprovalUnresolved) {
		t.Fatalf("Error=%q, want contain %q", got.Error, errApprovalUnresolved)
	}
	if !strings.Contains(got.Error, "req-hang") {
		t.Fatalf("Error=%q, want attach reqID", got.Error)
	}
}

// TestCompleteAfterTurn_HungToolUseFails：末条相关为 tool_use 无匹配 result → failed。
func TestCompleteAfterTurn_HungToolUseFails(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-hung", Prompt: "p", Output: "thinking aloud"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Events = []model.TaskEvent{
			{Type: model.EventToolUse, ToolName: "Bash", ToolUseID: "call-094b", At: time.Now()},
			{Type: model.EventText, Text: "still going", At: time.Now()},
		}
		return true
	})

	tr.completeAfterTurn(task.ID, "thinking aloud")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%s, want failed", got.Status)
	}
	if got.Error != errToolHungWithoutResult {
		t.Fatalf("Error=%q, want exact %q", got.Error, errToolHungWithoutResult)
	}
}

// TestCompleteAfterTurn_TestReportFail：test 票正文声明总评 FAIL → failed，便于 OnTaskFailed 开 Issue。
func TestCompleteAfterTurn_TestReportFail(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{
		ID: "t-soft-test-fail", Prompt: "e2e", Role: model.RoleTest, Output: "partial",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	report := "**总评：FAIL**（隔离实例）\nac4 未通过"
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Events = []model.TaskEvent{{Type: model.EventText, Text: report, At: time.Now()}}
		return true
	})
	tr.completeAfterTurn(task.ID, report)
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%s error=%q, want failed", got.Status, got.Error)
	}
	if got.Error != errTestReportFail {
		t.Fatalf("Error=%q, want %q", got.Error, errTestReportFail)
	}
}

// TestLastStandaloneVerdict：只认行首总评；行内提及 / 模板不算。
func TestLastStandaloneVerdict(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		found bool
		fail  bool
	}{
		{"plain pass", "总评：PASS", true, false},
		{"plain fail", "总评：FAIL", true, true},
		{"bold fail", "**总评：FAIL**", true, true},
		{"halfwidth colon", "总评: FAIL（AC-4.4 未通过）", true, true},
		{"heading", "### 总评：FAIL", true, true},
		{"quote", "> **总评：PASS**", true, false},
		{"inline mention only", "脚本正确输出 `总评：FAIL`、exit 1，随后还原并重跑 PASS。", false, false},
		{"template", "总评：PASS / FAIL", false, false},
		{"pass with fail aside", "总评：PASS（负向对照时曾输出 FAIL）", true, false},
		{"last line wins", "总评：FAIL\n修复后重跑\n总评：PASS", true, false},
		{"last line wins reverse", "总评：PASS\n负向对照输出 `总评：FAIL`", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found, fail := lastStandaloneVerdict(tc.text)
			if found != tc.found || fail != tc.fail {
				t.Fatalf("lastStandaloneVerdict=%v/%v, want %v/%v", found, fail, tc.found, tc.fail)
			}
		})
	}
}

func writeTestReport(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir report dir: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
}

func newReportTask(t *testing.T, store *TaskStore, id, root, rel, narrative string) *model.Task {
	t.Helper()
	task, err := store.Create(&model.Task{
		ID:           id,
		Prompt:       "### TK-07 · 回归\n- 涉及面：`web/e2e/no-artifact-regression.mjs`；`" + rel + "`\n",
		Role:         model.RoleTest,
		Output:       narrative,
		WorktreePath: root,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Events = []model.TaskEvent{{Type: model.EventText, Text: narrative, At: time.Now()}}
		return true
	})
	return task
}

// TestCompleteAfterTurn_ReportPassWinsOverNarrativeMention：N7 回归——叙述里如实写
// 「脚本输出 `总评：FAIL`」，但报告末行是「总评：PASS」→ 必须 completed。
func TestCompleteAfterTurn_ReportPassWinsOverNarrativeMention(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	root := t.TempDir()
	rel := "docs/changes/20261210/baf501b9/report-ac44.md"
	writeTestReport(t, root, rel, "# 报告\n\n| AC | 结论 |\n|---|---|\n| AC-4.4 | PASS |\n\n总评：PASS\n")

	narrative := "**实测结果**\n```\n总评：PASS\n```\n" +
		"已做负向对照：临时改坏后脚本正确输出 `总评：FAIL`、exit 1，随后还原并重跑 PASS。"
	task := newReportTask(t, store, "t-soft-report-pass", root, rel, narrative)

	tr.completeAfterTurn(task.ID, narrative)

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q, want completed（报告 PASS，不得被叙述里的 FAIL 误杀）", got.Status, got.Error)
	}
}

// TestCompleteAfterTurn_ReportPassWinsOverStandaloneNarrativeFail：报告存在时以报告为准，
// 即使最后一条 EventText 独立写了一行「总评：FAIL」也不改判。
func TestCompleteAfterTurn_ReportPassWinsOverStandaloneNarrativeFail(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	root := t.TempDir()
	rel := "docs/changes/20261210/baf501b9/report-ac44.md"
	writeTestReport(t, root, rel, "总评：PASS\n")

	narrative := "总评：FAIL\n（这段只是复述旧结论，报告已更新为 PASS）"
	task := newReportTask(t, store, "t-soft-report-authority", root, rel, narrative)

	tr.completeAfterTurn(task.ID, narrative)

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q, want completed（报告为准）", got.Status, got.Error)
	}
}

// TestCompleteAfterTurn_ReportLastVerdictFail：报告末行是「总评：FAIL」→ 必须 failed。
func TestCompleteAfterTurn_ReportLastVerdictFail(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	root := t.TempDir()
	rel := "docs/changes/20261210/baf501b9/report-test.md"
	writeTestReport(t, root, rel, "| AC | 结论 |\n|---|---|\n| AC-3.1 | FAIL |\n\n总评：FAIL\n")

	task := newReportTask(t, store, "t-soft-report-fail", root, rel, "done")

	tr.completeAfterTurn(task.ID, "done")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%s, want failed", got.Status)
	}
	if got.Error != errTestReportFail {
		t.Fatalf("Error=%q, want %q", got.Error, errTestReportFail)
	}
}

// TestCompleteAfterTurn_ReportMissingDoesNotFail：声明了报告路径但文件不存在 →
// 不因「读不到报告」判失败；最后一条 EventText 只有行内提及也不算。
func TestCompleteAfterTurn_ReportMissingDoesNotFail(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	root := t.TempDir()
	rel := "docs/changes/20261210/baf501b9/report-ac44.md"
	narrative := "报告已提交。负向对照时脚本输出 `总评：FAIL`，随后还原并重跑 PASS。"
	task := newReportTask(t, store, "t-soft-report-missing", root, rel, narrative)

	tr.completeAfterTurn(task.ID, narrative)

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q, want completed（报告缺失不判失败）", got.Status, got.Error)
	}
}

// TestCompleteAfterTurn_ReportMissingStandaloneFail：报告缺失时退回最后一条 EventText，
// 独立成行的「总评：FAIL」仍要判失败（保留原有拦截能力）。
func TestCompleteAfterTurn_ReportMissingStandaloneFail(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	root := t.TempDir()
	rel := "docs/changes/20261210/baf501b9/report-test.md"
	narrative := "执行完毕。\n总评：FAIL\nAC-3.2 未通过。"
	task := newReportTask(t, store, "t-soft-report-missing-fail", root, rel, narrative)

	tr.completeAfterTurn(task.ID, narrative)

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%s error=%q, want failed", got.Status, got.Error)
	}
	if got.Error != errTestReportFail {
		t.Fatalf("Error=%q, want %q", got.Error, errTestReportFail)
	}
}

// TestCompleteAfterTurn_NormalCompletes：无悬挂、无 pending → 仍 completed。
func TestCompleteAfterTurn_NormalCompletes(t *testing.T) {
	tr, store, bus, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-ok", Prompt: "p", Output: "done"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Events = []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "c1", At: time.Now()},
			{Type: model.EventToolResult, ToolUseID: "c1", Result: "ok", At: time.Now()},
			{Type: model.EventText, Text: "done", At: time.Now()},
		}
		return true
	})

	// wire 存在但 pending 空 —— 不得误伤正常完成。
	fa := newFakePermAdapter()
	ph := WirePermission(fa, bus, store, task.ID, nil, time.Minute, nil, nil)
	defer ph.Unwire()
	registerTestWires(t, tr, task.ID, ph)

	tr.completeAfterTurn(task.ID, "done")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q, want completed", got.Status, got.Error)
	}
}

// TestCompleteAfterTurn_PendingTakesPriorityOverHung：两者同时存在时优先 approval unresolved。
func TestCompleteAfterTurn_PendingTakesPriorityOverHung(t *testing.T) {
	tr, store, bus, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-both", Prompt: "p", Output: "x"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Events = []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "hung", At: time.Now()},
		}
		return true
	})
	fa := newFakePermAdapter()
	ph := WirePermission(fa, bus, store, task.ID, nil, time.Minute, nil, nil)
	defer ph.Unwire()
	registerTestWires(t, tr, task.ID, ph)
	ph.mu.Lock()
	ph.pending["req-first"] = &permPending{reqID: "req-first"}
	ph.mu.Unlock()

	tr.completeAfterTurn(task.ID, "x")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%s, want failed", got.Status)
	}
	if !strings.Contains(got.Error, errApprovalUnresolved) {
		t.Fatalf("Error=%q, want approval unresolved（优先于 hung tool）", got.Error)
	}
}

// TestCompleteAfterTurn_ChoicePathBUnchanged：已 waiting_input(choice) 时轮末入口不得改写。
func TestCompleteAfterTurn_ChoicePathBUnchanged(t *testing.T) {
	tr, store, bus, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-choice", Prompt: "p", Output: "ask"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskWaitingInput
		x.CurrentDecision = &model.Decision{
			ID: "c1", Kind: model.DecisionKindChoice,
			Summary: "用哪种？", Options: []string{"A", "B"},
			CreatedAt: time.Now(),
		}
		// 故意塞一条悬挂 tool_use + 挂 pending，验证 choice 守卫优先、不被软完成收紧改写。
		x.Events = []model.TaskEvent{
			{Type: model.EventToolUse, ToolUseID: "should-not-matter", At: time.Now()},
		}
		return true
	})
	fa := newFakePermAdapter()
	ph := WirePermission(fa, bus, store, task.ID, nil, time.Minute, nil, nil)
	defer ph.Unwire()
	registerTestWires(t, tr, task.ID, ph)
	ph.mu.Lock()
	ph.pending["req-ignored"] = &permPending{reqID: "req-ignored"}
	ph.mu.Unlock()

	tr.completeAfterTurn(task.ID, "ask")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskWaitingInput {
		t.Fatalf("status=%s, want waiting_input（choice 路径 B 不变）", got.Status)
	}
	if got.CurrentDecision == nil || got.CurrentDecision.Kind != model.DecisionKindChoice {
		t.Fatalf("decision=%+v, want kind=choice", got.CurrentDecision)
	}
	if got.Error != "" {
		t.Fatalf("Error=%q, choice 不得被 failTask 写 Error", got.Error)
	}
}

// TestCompleteAfterTurn_ParseStreamNormalStillCompletes：print result 路径经 completeAfterTurn 仍 completed。
func TestCompleteAfterTurn_ParseStreamNormalStillCompletes(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	task, _ := store.Create(&model.Task{ProjectID: "soft-stream", Prompt: "p"})

	stream := strings.Join([]string{
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"hello world","session_id":"s1","num_turns":1}`,
	}, "\n")
	tr.parseStream(task.ID, strings.NewReader(stream))

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if t2, _ := store.Get(task.ID); t2 != nil && t2.Status == model.TaskCompleted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q, want completed", got.Status, got.Error)
	}
}

// TestCompleteAfterTurn_PlanDoesNotGate：plan 未完成不得阻止正常 completed（硬否决项）。
func TestCompleteAfterTurn_PlanDoesNotGate(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-plan", Prompt: "p", Output: "round done"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Plan = &model.PlanPayload{
			Entries: []model.PlanEntry{
				{Content: "still open", Status: model.PlanInProgress},
			},
		}
		x.Events = []model.TaskEvent{
			{Type: model.EventText, Text: "round done", At: time.Now()},
		}
		return true
	})

	tr.completeAfterTurn(task.ID, "round done")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q: plan 不作闸，应 completed", got.Status, got.Error)
	}
}

// TestCompleteAfterTurn_ACPClosesHungBeforeSoftComplete：有 tool wire 时轮末先合成闭合，
// 不得再报纯 tool hung 且事件仍悬挂；任务可 completed（合成 error result 已入账）。
func TestCompleteAfterTurn_ACPClosesHungBeforeSoftComplete(t *testing.T) {
	tr, store, bus, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-acp-close", Prompt: "p", Output: "partial"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	})

	fa := newFakePermAdapter()
	th := WireToolCall(fa, bus, store, task.ID)
	defer th.Unwire()
	tr.setWires(task.ID, nil, nil, th, nil, nil, nil, nil)

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "call-hung", Title: "Shell", Status: "pending", IsNew: true,
	})
	th.Flush()
	// 故意不发 completed —— 模拟 Cursor 冲掉 tool_call_update。

	tr.completeAfterTurn(task.ID, "partial")

	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("status=%s error=%q, want completed（合成闭合后不得 tool hung）", got.Status, got.Error)
	}
	var found bool
	for _, ev := range got.Events {
		if ev.Type == model.EventToolResult && ev.ToolUseID == "call-hung" {
			found = true
			if !ev.IsError {
				t.Fatalf("synthetic result IsError=false, want true")
			}
			if ev.Result != errToolResultMissingAtTurnEnd {
				t.Fatalf("Result=%q, want %q", ev.Result, errToolResultMissingAtTurnEnd)
			}
		}
	}
	if !found {
		t.Fatalf("events 缺合成 tool_result: %+v", got.Events)
	}
	if toolHungWithoutResult(got.Events) {
		t.Fatal("合成后 toolHungWithoutResult 仍为 true")
	}
}

// TestCompleteAfterTurn_ACPClosedHungAllowsSecondTurn：历史合成闭合的 id 不得让下一轮
// soft-complete 永久失败（Resume 场景）。
func TestCompleteAfterTurn_ACPClosedHungAllowsSecondTurn(t *testing.T) {
	tr, store, bus, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{ID: "t-soft-resume", Prompt: "p", Output: "r1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	})
	fa := newFakePermAdapter()
	th := WireToolCall(fa, bus, store, task.ID)
	defer th.Unwire()
	tr.setWires(task.ID, nil, nil, th, nil, nil, nil, nil)

	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "old-hung", Title: "Shell", Status: "pending", IsNew: true,
	})
	th.Flush()
	tr.completeAfterTurn(task.ID, "r1")
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("round1 status=%s error=%q", got.Status, got.Error)
	}

	// Resume：回 running，再跑一轮无悬挂工具。
	_, _ = store.Update(task.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		x.Error = ""
		x.Events = append(x.Events, model.TaskEvent{Type: model.EventText, Text: "round2", At: time.Now()})
		return true
	})
	tr.completeAfterTurn(task.ID, "round2")
	got, _ = store.Get(task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("round2 status=%s error=%q：历史悬挂 id 不得永久拒绝", got.Status, got.Error)
	}
}
