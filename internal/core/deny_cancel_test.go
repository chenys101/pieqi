package core

import (
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// F-2（39bcf023 smoke）：/deny 在 codebuddy 上会取消整个 prompt；用户拒绝导致的对端
// 取消应落 cancelled（不是 failed + prompt cancelled），且不触发 OnTaskFailed。
func TestLastDecisionDenied(t *testing.T) {
	cases := []struct {
		name string
		ivs  []model.Intervention
		want bool
	}{
		{"nil", nil, false},
		{"no decision", []model.Intervention{{Kind: "text", Choice: "deny"}}, false},
		{"approve only", []model.Intervention{{Kind: "decision", Choice: "approve"}}, false},
		{"deny", []model.Intervention{{Kind: "decision", Choice: "deny"}}, true},
		{"approve then deny", []model.Intervention{
			{Kind: "decision", Choice: "approve"},
			{Kind: "decision", Choice: "deny"},
		}, true},
		{"deny then approve", []model.Intervention{
			{Kind: "decision", Choice: "deny"},
			{Kind: "decision", Choice: "approve"},
		}, false},
		{"deny then non-decision ignored", []model.Intervention{
			{Kind: "decision", Choice: "deny"},
			{Kind: "append_prompt", Text: "继续"},
		}, true},
	}
	for _, c := range cases {
		if got := lastDecisionDenied(&model.Task{Interventions: c.ivs}); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if lastDecisionDenied(nil) {
		t.Error("nil task must be false")
	}
}

func TestCancelAfterDeny_CancelledNotFailed(t *testing.T) {
	store := newTestTaskStore(t)
	bus := NewEventBus()
	tr := NewTaskRunner(zap.NewNop(), store, nil, bus, nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	task, err := store.Create(&model.Task{ProjectID: "p", Prompt: "hi", Status: model.TaskRunning})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	tr.cancelAfterDeny(task.ID)

	got, ok := store.Get(task.ID)
	if !ok || got == nil {
		t.Fatalf("task gone")
	}
	if got.Status != model.TaskCancelled {
		t.Fatalf("status=%q, want cancelled", got.Status)
	}
	if got.Error != "" {
		t.Errorf("cancelled-after-deny must not set Error, got %q", got.Error)
	}
	if got.FinishedAt == nil || got.FinishedAt.Before(time.Now().Add(-time.Minute)) {
		t.Errorf("FinishedAt not set: %v", got.FinishedAt)
	}
	found := false
	for _, ev := range got.Events {
		if ev.Type == model.EventStatus && ev.Text == "任务已取消：已拒绝审批，任务已取消" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing cancel event: %+v", got.Events)
	}
}
