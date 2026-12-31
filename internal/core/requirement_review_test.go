package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

func rvTime(base time.Time, h, m, s int) time.Time {
	return base.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
}

func permEvent(kind, reqID, decision string, at time.Time) model.TaskEvent {
	in := map[string]any{"req_id": reqID}
	if decision != "" {
		in["decision"] = decision
	}
	b, _ := json.Marshal(in)
	return model.TaskEvent{Type: model.TaskEventType(kind), Input: b, At: at}
}

func ptrTime(t time.Time) *time.Time { return &t }

// 固定 fixture：覆盖 lead/queue/active/human_wait/timeout_idle/post_cancel_idle/
// attempts/infra 口径与边界（无 finished_at、cancelled 无接替、人工续跑）。
func TestDeriveRequirementReview_Fixture(t *testing.T) {
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	req := &model.Requirement{ID: "r1", Status: model.RequirementTesting, CreatedAt: t0, UpdatedAt: rvTime(t0, 10, 0, 0)}

	t1 := &model.Task{
		ID: "t1", LogicalTaskID: "L1", Attempt: 1, Title: "feat a", Status: model.TaskCompleted,
		CreatedAt: t0, StartedAt: ptrTime(rvTime(t0, 1, 0, 0)), FinishedAt: ptrTime(rvTime(t0, 2, 0, 0)),
	}
	// t2 failed，等待人工 10s + 5s，之后 t3 接替（created t0+4h）。
	t2 := &model.Task{
		ID: "t2", LogicalTaskID: "L2", Attempt: 1, Title: "feat b", Status: model.TaskFailed,
		Error:     "prompt cancelled",
		CreatedAt: t0, StartedAt: ptrTime(rvTime(t0, 1, 0, 0)), FinishedAt: ptrTime(rvTime(t0, 2, 0, 0)),
		Events: []model.TaskEvent{
			permEvent("permission_evaluation", "rq1", "", rvTime(t0, 1, 10, 0)),
			permEvent("permission_decision", "rq1", "manual_allow", rvTime(t0, 1, 10, 10)),
			permEvent("permission_evaluation", "rq2", "", rvTime(t0, 1, 20, 0)),
			permEvent("permission_decision", "rq2", "manual_deny", rvTime(t0, 1, 20, 5)),
		},
	}
	t3 := &model.Task{
		ID: "t3", LogicalTaskID: "L2", Attempt: 2, Title: "feat b", Status: model.TaskCompleted,
		CreatedAt: rvTime(t0, 4, 0, 0), StartedAt: ptrTime(rvTime(t0, 4, 10, 0)), FinishedAt: ptrTime(rvTime(t0, 6, 0, 0)),
		Events: []model.TaskEvent{
			permEvent("permission_evaluation", "rq3", "", rvTime(t0, 4, 20, 0)),
			permEvent("permission_decision", "rq3", "timeout_deny", rvTime(t0, 4, 21, 40)),
		},
	}
	// t4 cancelled，无接替/无人工续跑 → 空档到需求收尾（7h → 10h = 3h）。
	t4 := &model.Task{
		ID: "t4", LogicalTaskID: "L4", Attempt: 1, Title: "feat c", Status: model.TaskCancelled,
		CreatedAt: t0, UpdatedAt: rvTime(t0, 7, 0, 0),
	}
	// t5 没有 finished_at：不进 lead，但 attempts 仍计数。
	t5 := &model.Task{
		ID: "t5", LogicalTaskID: "L5", Attempt: 1, Title: "feat d", Status: model.TaskRunning,
		CreatedAt: t0, StartedAt: ptrTime(rvTime(t0, 8, 0, 0)),
	}
	// t6 failed 但无 infra（test report FAIL）→ 不抬高 infra 占比。
	t6 := &model.Task{
		ID: "t6", LogicalTaskID: "L6", Attempt: 1, Title: "test e", Status: model.TaskFailed,
		Error: "test report: FAIL", CreatedAt: t0, StartedAt: ptrTime(rvTime(t0, 8, 0, 0)), FinishedAt: ptrTime(rvTime(t0, 9, 0, 0)),
	}

	got := DeriveRequirementReview(req, []*model.Task{t1, t2, t3, t4, t5, t6})
	if got == nil {
		t.Fatal("nil review")
	}
	if got.Lead.Samples != 2 || got.Lead.Completed != 2 || got.Lead.Over60Min != 2 {
		t.Fatalf("lead=%+v want samples=2 completed=2 over60=2", got.Lead)
	}
	if got.Queue.Samples != 5 {
		t.Fatalf("queue samples=%d want 5", got.Queue.Samples)
	}
	if got.HumanWait.Count != 2 || got.HumanWait.TotalSec != 15 {
		t.Fatalf("human_wait=%+v want count=2 total=15s", got.HumanWait)
	}
	if got.TimeoutIdle.Count != 1 || got.TimeoutIdle.TotalSec != 100 {
		t.Fatalf("timeout_idle=%+v want count=1 total=100s", got.TimeoutIdle)
	}
	// t2 2h → t3 created 4h = 2h；t4 7h → req end 10h = 3h；t6 9h → 10h = 1h。共 6h。
	if got.PostCancel.TotalSec != 6*3600 {
		t.Fatalf("post_cancel_idle=%+v want 6h", got.PostCancel)
	}
	if len(got.PostCancel.Items) != 3 {
		t.Fatalf("post_cancel items=%d want 3", len(got.PostCancel.Items))
	}
	if got.Attempts.Tickets != 5 || got.Attempts.TotalAttempts != 7 {
		t.Fatalf("attempts=%+v want tickets=5 total_attempts=7", got.Attempts)
	}
	if got.InfraRatio.Failed != 2 || got.InfraRatio.Infra != 1 || got.InfraRatio.Ratio < 0.49 || got.InfraRatio.Ratio > 0.51 {
		t.Fatalf("infra_ratio=%+v want 1/2", got.InfraRatio)
	}
	// active = (t1 1h) + (t2 1h - 15s) + (t3 1h50m - 100s) + (t6 1h) = 17285s
	wantActive := 17285
	if diff := got.ActiveSec - float64(wantActive); diff < -0.01 || diff > 0.01 {
		t.Fatalf("active_sec=%.1f want %d", got.ActiveSec, wantActive)
	}
}

func TestFilterReworkCommits(t *testing.T) {
	commits := []ReworkCommit{
		{SHA: "a", Author: "pieqi", Message: "feat: x\n\nTask: T1"},
		{SHA: "b", Author: "pieqi", Message: "feat: y"},
		{SHA: "c", Author: "chenys101", Message: "fix: manual\n\nTask: T2"},
		{SHA: "d", Author: "chenys101", Message: "fix: manual"},
		{SHA: "e", Author: "chenys101", Message: "fix(merge): 保留两侧新增测试并清除冲突标记"},
	}
	got := FilterReworkCommits(commits)
	if strings.Join(got, ",") != "b,c,d" {
		t.Fatalf("rework=%v want b,c,d", got)
	}
}

func TestCountParityEscapes(t *testing.T) {
	md := "# r\n\n## 1. 逐屏差异清单\n\n| # | 屏 | 判定 |\n|---|---|---|\n| 1 | 列表 | **偏差** |\n| 2 | 配置 | 一致 |\n| 3 | 抽屉 | **偏差** + 实现超集 |\n\n## 2. 其他\n| x | 偏差 |\n"
	if got := CountParityEscapes(md); got != 2 {
		t.Fatalf("escapes=%d want 2", got)
	}
}

// 边界：没有 finished_at 不污染 lead；manual resume 用 append_prompt 作为空档终点。
func TestDeriveRequirementReview_ManualResumeStopsIdle(t *testing.T) {
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	req := &model.Requirement{ID: "r2", Status: model.RequirementActive, CreatedAt: t0, UpdatedAt: rvTime(t0, 20, 0, 0)}
	t1 := &model.Task{
		ID: "x", LogicalTaskID: "LX", Attempt: 1, Title: "fix", Status: model.TaskFailed,
		CreatedAt: t0, StartedAt: ptrTime(rvTime(t0, 1, 0, 0)), FinishedAt: ptrTime(rvTime(t0, 2, 0, 0)),
		Interventions: []model.Intervention{{Kind: "append_prompt", CreatedAt: rvTime(t0, 3, 0, 0)}},
	}
	got := DeriveRequirementReview(req, []*model.Task{t1})
	if got.PostCancel.TotalSec != 3600 {
		t.Fatalf("post_cancel_idle=%.0f want 3600 (manual resume 1h)", got.PostCancel.TotalSec)
	}
	if len(got.PostCancel.Items) != 1 || got.PostCancel.Items[0].NextKind != "manual_resume" {
		t.Fatalf("items=%+v", got.PostCancel.Items)
	}
}

func TestReworkCommitsGit_NoMergeIsNA(t *testing.T) {
	repo := t.TempDir()
	commits, note := ReworkCommits(context.Background(), repo, "main", "feature/x")
	if len(commits) != 0 || note == "" {
		t.Fatalf("non-git repo should return n/a note, got commits=%v note=%q", commits, note)
	}
}
