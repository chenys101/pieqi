package core

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

// TestBotTrajectory：轨迹导出纯文本 —— 按执行顺序含用户消息、思考、工具调用、观察、
// 最终回答；superseded 保留并标记；每段耗时；只读不改任务；长会话分页/流式。
func TestBotTrajectory(t *testing.T) {
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	finished := t0.Add(12 * time.Second)
	task := &model.Task{
		ID:         "task-traj-1",
		Status:     model.TaskCompleted,
		CreatedAt:  t0,
		UpdatedAt:  finished,
		FinishedAt: &finished,
		Events: []model.TaskEvent{
			{Seq: 1, Type: model.EventUser, Text: "帮我看看目录", At: t0},
			{Seq: 2, Type: model.EventThinking, Text: "先列目录", At: t0.Add(2 * time.Second)},
			{Seq: 3, Type: model.EventToolUse, ToolName: "Bash", ToolUseID: "tu1",
				Input: json.RawMessage(`{"command":"ls"}`), At: t0.Add(5 * time.Second)},
			{Seq: 4, Type: model.EventToolResult, ToolName: "Bash", ToolUseID: "tu1",
				Result: "a.txt", At: t0.Add(7 * time.Second)},
			{Seq: 5, Type: model.EventText, Text: "最终答案：只有 a.txt", At: t0.Add(10 * time.Second)},
		},
	}
	before, _ := json.Marshal(task)

	exp := BuildTrajectory([]*model.Task{task}, TrajectoryOptions{TaskID: task.ID})
	if !exp.ReadOnly {
		t.Fatal("trajectory export must be read-only")
	}
	if exp.Total != 5 || len(exp.Segments) != 5 {
		t.Fatalf("segments=%d total=%d, want 5", len(exp.Segments), exp.Total)
	}
	wantKinds := []string{"user", "thinking", "tool_call", "observation", "final"}
	for i, want := range wantKinds {
		if exp.Segments[i].Kind != want {
			t.Errorf("segment[%d].Kind=%q, want %q", i, exp.Segments[i].Kind, want)
		}
		if exp.Segments[i].Index != i+1 {
			t.Errorf("segment[%d].Index=%d, want %d", i, exp.Segments[i].Index, i+1)
		}
	}
	if exp.Segments[0].DurationMs != 2000 || exp.Segments[2].DurationMs != 2000 ||
		exp.Segments[4].DurationMs != 2000 {
		t.Errorf("durations = %d/%d/%d, want 2000 each",
			exp.Segments[0].DurationMs, exp.Segments[2].DurationMs, exp.Segments[4].DurationMs)
	}
	text := RenderTrajectoryText(exp)
	for _, want := range []string{
		"用户消息", "帮我看看目录", "思考", "先列目录",
		"工具调用 · Bash", `"command":"ls"`, "观察 · Bash", "a.txt",
		"最终回答", "最终答案：只有 a.txt", "耗时=", "只读",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("trajectory text missing %q:\n%s", want, text)
		}
	}
	// 顺序：用户消息在思考前，思考在工具调用前，观察在最终回答前。
	order := []string{"用户消息", "思考", "工具调用", "观察", "最终回答"}
	last := -1
	for _, marker := range order {
		idx := strings.Index(text, marker)
		if idx <= last {
			t.Errorf("order broken at %q (idx=%d last=%d):\n%s", marker, idx, last, text)
		}
		last = idx
	}

	// 只读：导出不改任务状态 / 事件 / 更新时间。
	after, _ := json.Marshal(task)
	if !bytes.Equal(before, after) {
		t.Errorf("export mutated task:\nbefore=%s\nafter=%s", before, after)
	}
	if task.Status != model.TaskCompleted {
		t.Errorf("task status changed: %q", task.Status)
	}

	// superseded：旧 Attempt 叙述保留并标记。
	oldTask := &model.Task{
		ID:                 "task-old",
		Attempt:            1,
		Status:             model.TaskFailed,
		SupersededByTaskID: "task-new",
		CreatedAt:          t0,
		UpdatedAt:          t0.Add(3 * time.Second),
		Events: []model.TaskEvent{
			{Seq: 1, Type: model.EventUser, Text: "旧问题", At: t0},
			{Seq: 2, Type: model.EventText, Text: "旧叙述不应丢失", At: t0.Add(time.Second)},
			{Seq: 3, Type: model.EventStatus, Text: "已被 Attempt 2 接替（task task-new）", At: t0.Add(2 * time.Second)},
		},
	}
	newTask := &model.Task{
		ID:        "task-new",
		Attempt:   2,
		Status:    model.TaskCompleted,
		CreatedAt: t0.Add(4 * time.Second),
		UpdatedAt: t0.Add(6 * time.Second),
		Events: []model.TaskEvent{
			{Seq: 1, Type: model.EventUser, Text: "新问题", At: t0.Add(4 * time.Second)},
			{Seq: 2, Type: model.EventText, Text: "新答案", At: t0.Add(5 * time.Second)},
		},
	}
	sexp := BuildTrajectory([]*model.Task{oldTask, newTask}, TrajectoryOptions{TaskID: "task-new"})
	supersededCount := 0
	for _, seg := range sexp.Segments {
		if seg.TaskID == "task-old" {
			if !seg.Superseded || seg.SupersededByTaskID != "task-new" {
				t.Errorf("old attempt segment not marked superseded: %+v", seg)
			}
			supersededCount++
		}
	}
	if supersededCount != 3 {
		t.Fatalf("superseded segments=%d, want 3", supersededCount)
	}
	stext := RenderTrajectoryText(sexp)
	for _, want := range []string{"superseded", "旧叙述不应丢失", "新答案", "task-new"} {
		if !strings.Contains(stext, want) {
			t.Errorf("superseded export missing %q:\n%s", want, stext)
		}
	}
	// 旧任务在前（先执行），新任务在后。
	if strings.Index(stext, "旧叙述不应丢失") > strings.Index(stext, "新答案") {
		t.Errorf("superseded task should appear before replacing task:\n%s", stext)
	}

	// 长会话分页 + 流式。
	long := &model.Task{ID: "long", Status: model.TaskCompleted, CreatedAt: t0, UpdatedAt: t0.Add(time.Second)}
	for i := 0; i < 10; i++ {
		kind := model.EventText
		if i%2 == 0 {
			kind = model.EventUser
		}
		long.Events = append(long.Events, model.TaskEvent{
			Seq: i + 1, Type: kind, Text: "段", At: t0.Add(time.Duration(i) * time.Millisecond),
		})
	}
	p1 := BuildTrajectory([]*model.Task{long}, TrajectoryOptions{Offset: 0, Limit: 3})
	if p1.Total != 10 || len(p1.Segments) != 3 || !p1.HasMore || p1.NextOffset != 3 {
		t.Fatalf("page1 = total=%d len=%d hasMore=%v next=%d", p1.Total, len(p1.Segments), p1.HasMore, p1.NextOffset)
	}
	if p1.Segments[0].Index != 1 || p1.Segments[2].Index != 3 {
		t.Errorf("page1 indexes = %d..%d", p1.Segments[0].Index, p1.Segments[2].Index)
	}
	p2 := BuildTrajectory([]*model.Task{long}, TrajectoryOptions{Offset: p1.NextOffset, Limit: 3})
	if len(p2.Segments) != 3 || p2.Segments[0].Index != 4 || !p2.HasMore || p2.NextOffset != 6 {
		t.Errorf("page2 = len=%d first=%d hasMore=%v next=%d", len(p2.Segments), p2.Segments[0].Index, p2.HasMore, p2.NextOffset)
	}
	pLast := BuildTrajectory([]*model.Task{long}, TrajectoryOptions{Offset: 9, Limit: 3})
	if len(pLast.Segments) != 1 || pLast.HasMore || pLast.NextOffset != 0 || pLast.Segments[0].Index != 10 {
		t.Errorf("last page = %+v", pLast)
	}
	// 流式写出与一次性渲染一致，且按段 flush。
	var buf bytes.Buffer
	flushes := 0
	if err := WriteTrajectoryStream(&buf, func() { flushes++ }, p1); err != nil {
		t.Fatalf("stream: %v", err)
	}
	if buf.String() != RenderTrajectoryText(p1) {
		t.Errorf("stream output differs from render:\nstream=%q\nrender=%q", buf.String(), RenderTrajectoryText(p1))
	}
	if flushes < len(p1.Segments)+1 {
		t.Errorf("flushes=%d, want >= %d (header + each segment)", flushes, len(p1.Segments)+1)
	}
}
